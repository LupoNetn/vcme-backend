package ws

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sync"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/luponetn/vcme/internal/config"
	"github.com/luponetn/vcme/internal/db"
	"github.com/luponetn/vcme/internal/util"
)

type clientList map[*Client]bool
type clientsByID map[string]*Client
type eventHandler func(client *Client, event Event) error

// Manager owns all live connections and rooms. Rooms and connections live
// in this process's memory only, so the service is single-instance.
type Manager struct {
	r           *gin.Engine
	clients     clientList
	clientsByID clientsByID
	handlers    map[string]eventHandler
	rooms       map[string]*Room
	mu          sync.Mutex
	queries     db.Queries
	cfg         *config.Config

	// Injectable DB seams so room logic can be unit-tested without a
	// database. Nil in production, where the sqlc queries are used.
	hostIDLookup         func(ctx context.Context, callID uuid.UUID) (uuid.UUID, error)
	nameLookup           func(ctx context.Context, userID string) (string, error)
	persistParticipantFn func(ctx context.Context, callID, userID uuid.UUID) error
}

func NewManager(r *gin.Engine, querier *db.Queries, cfg *config.Config) *Manager {
	m := &Manager{
		r:           r,
		clients:     make(clientList),
		clientsByID: make(clientsByID),
		handlers:    make(map[string]eventHandler),
		rooms:       make(map[string]*Room),
		cfg:         cfg,
	}
	if querier != nil {
		m.queries = *querier
	}
	m.RegisterEventHandler()
	return m
}

func (m *Manager) clientOrigin() string {
	if m.cfg != nil && m.cfg.ClientOrigin != "" {
		return m.cfg.ClientOrigin
	}
	return "http://localhost:5173"
}

func (m *Manager) ServeWS(c *gin.Context) {
	// Validate the token BEFORE upgrading. Browsers cannot set headers on
	// a WebSocket handshake, so the access token travels as a query param.
	token := c.Query("token")
	if token == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "token is required"})
		return
	}

	claims, err := util.VerifyToken(token, m.cfg.JWTAccessSecret)
	if err != nil {
		log.Printf("invalid websocket token: %v", err)
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid token"})
		return
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin: func(r *http.Request) bool {
			return checkOrigin(m.clientOrigin(), r)
		},
	}
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		log.Printf("error upgrading websocket connection: %v", err)
		return
	}

	client := NewClient(claims.UserID.String(), conn, m)
	m.AddClient(client)

	go client.Listen()
	go client.Send()
}

// RegisterEventHandler wires event types to handlers.
func (m *Manager) RegisterEventHandler() {
	m.handlers[EventTypeAnswer] = m.handleAnswer
	m.handlers[EventTypeOffer] = m.handleOffer
	m.handlers[EventTypeJoinRoom] = m.handleJoinRoom
	m.handlers[EventTypeLeaveRoom] = m.handleLeaveRoom
	m.handlers[EventTypeICECandidate] = m.handleICECandidate
	m.handlers[EventTypeAcceptParticipant] = m.handleAcceptParticipant
	m.handlers[EventTypeDeclineParticipant] = m.handleDeclineParticipant
	m.handlers[EventTypeGetInitiator] = m.handleGetInitiator
	m.handlers[EventTypeSendEmoji] = m.handleSendEmoji
	m.handlers[EventTypeSendChatMessage] = m.handleSendChatMessage
	m.handlers[EventTypeMediaState] = m.handleMediaState
}

// RouteEvent dispatches an event to its handler. Unknown types return an
// error, which Listen logs without killing the connection.
func (m *Manager) RouteEvent(c *Client, event Event) error {
	handler, ok := m.handlers[event.EventType]
	if !ok {
		return fmt.Errorf("no handler for specified event: %v", event.EventType)
	}
	return handler(c, event)
}

func (m *Manager) AddClient(client *Client) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clients[client] = true
	// A duplicate login replaces the id mapping; the old socket's cleanup
	// only deletes the mapping if it still points at the old socket.
	m.clientsByID[client.id] = client
}

// disconnectClient is the single cleanup path for a dead socket, run at
// most once whether Listen or Send exits first: unregister, leave the room
// (broadcasting participant_left, or call_terminated + teardown for the
// host), and close the connection.
func (m *Manager) disconnectClient(c *Client) {
	c.cleanupOnce.Do(func() {
		m.mu.Lock()
		delete(m.clients, c)
		if m.clientsByID[c.id] == c {
			delete(m.clientsByID, c.id)
		}
		m.mu.Unlock()

		if roomID := c.getRoomID(); roomID != "" {
			m.leaveRoom(c, roomID)
		}

		if c.connection != nil {
			_ = c.connection.Close()
		}
	})
}

// leaveRoom removes c from the named room and notifies whoever needs to
// know. It is shared by explicit leave_room and socket disconnect. Removal
// is identity-checked: a stale duplicate socket cannot evict or terminate
// the room its newer replacement is seated in.
func (m *Manager) leaveRoom(c *Client, callID string) {
	room, ok := m.getRoom(callID)
	if !ok {
		c.clearRoomID(callID)
		return
	}

	if c.id == room.HostID && room.isCurrentHostSocket(c) {
		// Host leaving ends the call for everyone, waiting room included.
		m.mu.Lock()
		if m.rooms[callID] == room {
			delete(m.rooms, callID)
		}
		m.mu.Unlock()

		recipients := room.teardown()
		for _, recipient := range recipients {
			recipient.clearRoomID(callID)
		}
		c.clearRoomID(callID)
		broadcastEvent(recipients, EventTypeCallTerminated, CallTerminatedPayload{
			Message: "Host ended the call",
			CallID:  callID,
			HostID:  room.HostID,
		})
		log.Printf("host %s left room %s; call terminated for %d clients", c.id, callID, len(recipients))
		return
	}

	removed, ids, details, remaining := room.removeClient(c)
	c.clearRoomID(callID)
	if !removed {
		// Waiting-room guest, or a stale socket whose seat was taken over
		// by a reconnect: nobody in the call needs a participant_left.
		return
	}
	broadcastEvent(remaining, EventTypeParticipantLeft, ParticipantLeftPayload{
		Message:            "participant left",
		CallID:             callID,
		ParticipantID:      c.id,
		Participants:       ids,
		ParticipantDetails: details,
	})
	log.Printf("participant %s left room %s", c.id, callID)
}
