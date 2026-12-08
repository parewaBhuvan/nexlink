package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/parewaBhuvan/nexlink/internal/otp"
	"github.com/redis/go-redis/v9"
)

type Service struct {
	redis     *redis.Client
	otpSender otp.Sender
	db        *pgxpool.Pool
}

func NewService(db *pgxpool.Pool, redisClient *redis.Client, sender otp.Sender) *Service {
	return &Service{
		db:        db,
		redis:     redisClient,
		otpSender: sender,
	}
}

var (
	ErrCooldownActive = errors.New("please wait before requesting another OTP")
	ErrSendFailed     = errors.New("something went wrong, please try again later")
	ErrInvalidMobile  = errors.New("invalid mobile number")
)

func isValidMobile(mobile string) bool {
	if len(mobile) < 10 || len(mobile) > 15 {
		return false
	}
	for _, c := range mobile {
		if c < '0' || c > '9' {
			if c != '+' {
				return false
			}
		}
	}
	return true
}

func generateOTP() (string, error) {
	max := big.NewInt(1000000)
	n, err := rand.Int(rand.Reader, max)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func hashOTP(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

func (s *Service) RequestOTP(ctx context.Context, mobile string) error {
	if !isValidMobile(mobile) {
		return ErrInvalidMobile
	}

	cooldownKey := fmt.Sprintf("otp_cooldown:%s", mobile)
	exists, err := s.redis.Exists(ctx, cooldownKey).Result()
	if err != nil {
		return err
	}
	if exists == 1 {
		return ErrCooldownActive
	}

	code, err := generateOTP()
	if err != nil {
		return err
	}

	if err := s.otpSender.Send(mobile, code); err != nil {
		return ErrSendFailed
	}

	otpKey := fmt.Sprintf("otp:%s", mobile)
	hashedCode := hashOTP(code)

	if err := s.redis.Set(ctx, otpKey, hashedCode, 5*time.Minute).Err(); err != nil {
		return err
	}
	if err := s.redis.Set(ctx, cooldownKey, "1", 30*time.Second).Err(); err != nil {
		return err
	}

	return nil
}

func (s *Service) GetOrCreateUser(ctx context.Context, mobile string) (string, error) {
	_, err := s.db.Exec(ctx,
		`INSERT INTO users (user_mobile) VALUES ($1) ON CONFLICT (user_mobile) DO NOTHING`,
		mobile,
	)
	if err != nil {
		return "", err
	}

	var userID string
	err = s.db.QueryRow(ctx,
		`SELECT user_id FROM users WHERE user_mobile = $1`,
		mobile,
	).Scan(&userID)
	if err != nil {
		return "", err
	}

	return userID, nil
}

type UserProfile struct {
	UserID     string    `json:"user_id"`
	UserName   *string   `json:"user_name"`
	UserMobile string    `json:"user_mobile"`
	UserEmail  *string   `json:"user_email"`
	CreatedAt  time.Time `json:"created_at"`
}

func (s *Service) GetUserProfile(ctx context.Context, userID string) (*UserProfile, error) {
	var u UserProfile
	err := s.db.QueryRow(ctx,
		`SELECT user_id, user_name, user_mobile, user_email, created_at FROM users WHERE user_id = $1`,
		userID,
	).Scan(&u.UserID, &u.UserName, &u.UserMobile, &u.UserEmail, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &u, nil
}


const sessionTTL = 3 * 24 * time.Hour

var ErrSessionNotFound = errors.New("session not found or expired")

func generateCSRFToken() (string, error) {
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(tokenBytes), nil
}
func (s *Service) CreateSession(ctx context.Context, userID string) (string, error) {
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", err
	}
	token := hex.EncodeToString(tokenBytes)

	sessionKey := fmt.Sprintf("session:%s", token)
	if err := s.redis.Set(ctx, sessionKey, userID, sessionTTL).Err(); err != nil {
		return "", err
	}

	return token, nil
}

func (s *Service) GetSession(ctx context.Context, token string) (string, error) {
	sessionKey := fmt.Sprintf("session:%s", token)

	userID, err := s.redis.GetEx(ctx, sessionKey, sessionTTL).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return "", ErrSessionNotFound
		}
		return "", err
	}

	return userID, nil
}

func (s *Service) DeleteSession(ctx context.Context, token string) error {
	sessionKey := fmt.Sprintf("session:%s", token)
	return s.redis.Del(ctx, sessionKey).Err()
}

var (
	ErrOTPExpiredOrNotFound = errors.New("OTP expired or not found, please request a new one")
	ErrOTPMismatch          = errors.New("incorrect OTP")
	ErrTooManyAttempts      = errors.New("too many incorrect attempts, please request a new OTP")
)

const maxOTPAttempts = 5

func (s *Service) VerifyOTP(ctx context.Context, mobile string, submittedCode string) error {
	otpKey := fmt.Sprintf("otp:%s", mobile)
	attemptsKey := fmt.Sprintf("otp_attempts:%s", mobile)

	storedHash, err := s.redis.Get(ctx, otpKey).Result()
	if err == redis.Nil {
		return ErrOTPExpiredOrNotFound
	}
	if err != nil {
		return err
	}

	submittedHash := hashOTP(submittedCode)
	if submittedHash != storedHash {
		attempts, err := s.redis.Incr(ctx, attemptsKey).Result()
		if err != nil {
			return err
		}
		if attempts == 1 {
			s.redis.Expire(ctx, attemptsKey, 5*time.Minute)
		}
		if attempts >= maxOTPAttempts {
			s.redis.Del(ctx, otpKey, attemptsKey)
			return ErrTooManyAttempts
		}
		return ErrOTPMismatch
	}

	s.redis.Del(ctx, otpKey, attemptsKey)

	return nil
}

var (
	ErrUsernameTooShort = errors.New("username must be longer than 3 characters")
	ErrUsernameTaken    = errors.New("username is already taken")
)

func (s *Service) UpdateUsername(ctx context.Context, userID, newName string) error {
	if len(newName) <= 3 {
		return ErrUsernameTooShort
	}

	_, err := s.db.Exec(ctx,
		`UPDATE users SET user_name = $1 WHERE user_id = $2`,
		newName, userID,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrUsernameTaken
		}
		return err
	}

	return nil
}

const wsTicketTTL = 30 * time.Second

var ErrTicketNotFound = errors.New("ticket not found or already used")

func (s *Service) CreateWSTicket(ctx context.Context, userID string) (string, error) {
	ticketBytes := make([]byte, 32)
	if _, err := rand.Read(ticketBytes); err != nil {
		return "", err
	}
	ticket := hex.EncodeToString(ticketBytes)

	ticketKey := fmt.Sprintf("ws_ticket:%s", ticket)
	if err := s.redis.Set(ctx, ticketKey, userID, wsTicketTTL).Err(); err != nil {
		return "", err
	}

	return ticket, nil
}

func (s *Service) ConsumeWSTicket(ctx context.Context, ticket string) (string, error) {
	ticketKey := fmt.Sprintf("ws_ticket:%s", ticket)

	userID, err := s.redis.GetDel(ctx, ticketKey).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return "", ErrTicketNotFound
		}
		return "", err
	}

	return userID, nil
}


type SearchedUser struct {
	UserID     string  `json:"user_id"`
	UserName   *string `json:"user_name"`
	UserMobile string  `json:"user_mobile"`
}

const (
	defaultSearchLimit = 20
	maxSearchLimit      = 50
)

func (s *Service) SearchUsers(ctx context.Context, requesterID, query string, limit int) ([]SearchedUser, error) {
	if limit <= 0 || limit > maxSearchLimit {
		limit = defaultSearchLimit
	}

	rows, err := s.db.Query(ctx,
		`SELECT user_id, user_name, user_mobile FROM users
		 WHERE user_id != $1
		   AND (user_name ILIKE '%' || $2 || '%' OR user_mobile LIKE $2 || '%')
		 LIMIT $3`,
		requesterID, query, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	users := []SearchedUser{}
	for rows.Next() {
		var u SearchedUser
		if err := rows.Scan(&u.UserID, &u.UserName, &u.UserMobile); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return users, nil
}
