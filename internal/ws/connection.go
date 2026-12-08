package ws

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const sendBufferSize = 256

type Connection struct {
	UserID string
	Hub    *Hub
	Send   chan []byte
	WS     *websocket.Conn
	Svc    *Service
}
type IncomingMessage struct {
	ConversationID string `json:"conversation_id"`
	Content        string `json:"content"`
}

func NewConnection(hub *Hub, ws *websocket.Conn, userId string, svc *Service) *Connection {
	return &Connection{
		UserID: userId,
		Hub:    hub,
		Send:   make(chan []byte, sendBufferSize),
		WS:     ws,
		Svc:    svc,
	}
}

const maxMessageContentLength = 4000

func (c *Connection) ReadPump() {
	defer func() {
		c.Hub.unregister <- c
		c.WS.Close()
	}()

	for {
		_, data, err := c.WS.ReadMessage()
		if err != nil {
			log.Printf("read error for user %s: %v", c.UserID, err)
			break
		}

		var msg IncomingMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			log.Printf("invalid message from user %s: %v", c.UserID, err)
			continue
		}

		trimmedContent := strings.TrimSpace(msg.Content)
		if trimmedContent == "" {
			log.Printf("empty message from user %s, dropping", c.UserID)
			continue
		}
		if len(trimmedContent) > maxMessageContentLength {
			log.Printf("message from user %s exceeds max length, dropping", c.UserID)
			continue
		}
		msg.Content = trimmedContent

		ctx := context.Background()

		isParticipant, err := c.Svc.IsParticipant(ctx, msg.ConversationID, c.UserID)
		if err != nil {
			log.Printf("failed to check participant status for user %s: %v", c.UserID, err)
			continue
		}
		if !isParticipant {
			log.Printf("user %s attempted to send to conversation %s without being a participant", c.UserID, msg.ConversationID)
			continue
		}

		participantIDs, err := c.Svc.GetParticipants(ctx, msg.ConversationID)
		if err != nil {
			log.Printf("failed to get participants for conversation %s: %v", msg.ConversationID, err)
			continue
		}

		messageID, createdAt, err := c.Svc.SaveMessage(ctx, msg.ConversationID, c.UserID, msg.Content)
		if err != nil {
			log.Printf("failed to save message: %v", err)
			continue
		}

		outbound := OutboundChatMessage{
			MessageID:      messageID,
			ConversationID: msg.ConversationID,
			SenderID:       c.UserID,
			Content:        msg.Content,
			CreatedAt:      createdAt.Format(time.RFC3339),
		}

		outboundPayload, err := json.Marshal(outbound)
		if err != nil {
			log.Printf("failed to marshal outbound message: %v", err)
			continue
		}

		c.Hub.broadcast <- &OutboundMessage{
			RecipientIDs: participantIDs,
			Payload:      outboundPayload,
		}
	}
}

func (c *Connection) WritePump() {
	defer c.WS.Close()

	for msg := range c.Send {
		if err := c.WS.WriteMessage(websocket.TextMessage, msg); err != nil {
			log.Printf("write error for user %s: %v", c.UserID, err)
			return
		}
	}
}

type OutboundChatMessage struct {
	MessageID      string `json:"message_id"`
	ConversationID string `json:"conversation_id"`
	SenderID       string `json:"sender_id"`
	Content        string `json:"content"`
	CreatedAt      string `json:"created_at"`
}
