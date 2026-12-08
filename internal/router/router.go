package router

import (
	"net/http"
	"os"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"

	"github.com/parewaBhuvan/nexlink/internal/auth"
	"github.com/parewaBhuvan/nexlink/internal/middleware"
	"github.com/parewaBhuvan/nexlink/internal/ws"
)

func NewRouter(authService *auth.Service, hub *ws.Hub, wsService *ws.Service) *gin.Engine {
	r := gin.Default()

	allowedOrigins := []string{"http://localhost:5173"}
	if prodOrigin := os.Getenv("FRONTEND_ORIGIN"); prodOrigin != "" {
		allowedOrigins = append(allowedOrigins, prodOrigin)
	}

	r.Use(cors.New(cors.Config{
		AllowOrigins:     allowedOrigins,
		AllowMethods:     []string{"GET", "POST", "PATCH", "DELETE"},
		AllowHeaders:     []string{"Content-Type", "X-CSRF-Token"},
		AllowCredentials: true,
	}))

	// Public routes — no auth required
	r.POST("/auth/request-otp", authService.RequestOTPHandler)
	r.POST("/auth/verify-otp", authService.VerifyOTPHandler)

	r.GET("/ws", ws.UpgradeHandler(hub, wsService, authService))

	// Protected routes — require valid bearer token
	protected := r.Group("/api")

	protected.Use(middleware.AuthRequired(authService))
	protected.Use(middleware.CSRFRequired())
	{
		protected.GET("/ping", pingHandler)
		protected.PATCH("/users/me", func(c *gin.Context) {
			userID, ok := middleware.GetUserID(c)
			if !ok {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "user_id missing from context"})
				return
			}
			authService.UpdateUsernameHandler(c, userID)
		})
		protected.POST("/ws/ticket", func(c *gin.Context) {
			userID, ok := middleware.GetUserID(c)
			if !ok {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "user_id missing from context"})
				return
			}
			authService.CreateWSTicketHandler(c, userID)
		})
		protected.GET("/conversations/:conversation_id/messages", func(c *gin.Context) {
			userID, ok := middleware.GetUserID(c)
			if !ok {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "user_id missing from context"})
				return
			}
			wsService.GetMessagesHandler(c, userID)
		})
		protected.POST("/conversations", func(c *gin.Context) {
			userID, ok := middleware.GetUserID(c)
			if !ok {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "user_id missing from context"})
				return
			}
			wsService.CreateConversationHandler(c, userID)
		})
		protected.GET("/conversations", func(c *gin.Context) {
			userID, ok := middleware.GetUserID(c)
			if !ok {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "user_id missing from context"})
				return
			}
			wsService.GetUserConversationsHandler(c, userID)
		})
		protected.GET("/conversations/:conversation_id/participants", func(c *gin.Context) {
			userID, ok := middleware.GetUserID(c)
			if !ok {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "user_id missing from context"})
				return
			}
			wsService.GetConversationParticipantsHandler(c, userID)
		})

		protected.GET("/users/search", func(c *gin.Context) {
			userID, ok := middleware.GetUserID(c)
			if !ok {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "user_id missing from context"})
				return
			}
			authService.SearchUsersHandler(c, userID)
		})

		protected.GET("/users/me", func(c *gin.Context) {
			userID, ok := middleware.GetUserID(c)
			if !ok {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "user_id missing from context"})
				return
			}
			authService.GetProfileHandler(c, userID)
		})
		
		protected.POST("/auth/logout", authService.LogoutHandler)
	}

	return r
}
func pingHandler(c *gin.Context) {
	userID, ok := middleware.GetUserID(c)
	if !ok {
		c.JSON(500, gin.H{"error": "user_id missing from context"})
		return
	}
	c.JSON(200, gin.H{"user_id": userID})
}
