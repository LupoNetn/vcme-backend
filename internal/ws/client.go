package ws

import (
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// egressBuffer bounds how many outbound events queue per client before
	// events start being dropped for that slow client.
	egressBuffer = 64
	// maxMessageSize caps inbound frames; SDP/ICE payloads are far smaller.
	maxMessageSize = 64 * 1024
	pongWait       = 60 * time.Second
	pingPeriod     = 30 * time.Second
	writeWait      = 10 * time.Second
)

// Client is one authenticated WebSocket connection. Name and roomID are
// guarded by mu because other goroutines (host accepting, room teardown)
// read and clear them.
type Client struct {
	id         string
	connection *websocket.Conn
	manager    *Manager
	egress     chan []byte

	mu     sync.RWMutex
	name   string
	roomID string

	cleanupOnce sync.Once
}

type Event struct {
	EventType string          `json:"event_type"`
	Payload   json.RawMessage `json:"payload"`
}

func NewClient(id string, conn *websocket.Conn, manager *Manager) *Client {
	return &Client{
		id:         id,
		connection: conn,
		manager:    manager,
		egress:     make(chan []byte, egressBuffer),
	}
}

func (c *Client) getName() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.name == "" {
		return "Anonymous"
	}
	return c.name
}

func (c *Client) setName(name string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.name = name
}

func (c *Client) getRoomID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.roomID
}

func (c *Client) setRoomID(roomID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.roomID = roomID
}

// clearRoomID clears the room assignment only if it still points at roomID,
// so teardown of an old room cannot clobber a newer join.
func (c *Client) clearRoomID(roomID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.roomID == roomID {
		c.roomID = ""
	}
}

// Listen reads events until the socket dies. A malformed frame or an
// unknown event type is logged and skipped, never fatal to the connection.
func (c *Client) Listen() {
	defer c.manager.disconnectClient(c)

	c.connection.SetReadLimit(maxMessageSize)
	_ = c.connection.SetReadDeadline(time.Now().Add(pongWait))
	c.connection.SetPongHandler(func(string) error {
		return c.connection.SetReadDeadline(time.Now().Add(pongWait))
	})

	for {
		_, payload, err := c.connection.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Printf("websocket read error for client %s: %v", c.id, err)
			}
			return
		}

		var event Event
		if err := json.Unmarshal(payload, &event); err != nil {
			log.Printf("invalid JSON event from client %s: %v", c.id, err)
			continue
		}

		if err := c.manager.RouteEvent(c, event); err != nil {
			log.Printf("error routing %q event from client %s: %v", event.EventType, c.id, err)
			continue
		}
	}
}

// SendToClientEgress queues an outbound event without ever blocking the
// caller: if this client is too slow to drain its buffer, the event is
// dropped for this client only instead of stalling the whole room.
func (c *Client) SendToClientEgress(data []byte) {
	select {
	case c.egress <- data:
	default:
		log.Printf("dropping event for slow client %s: egress buffer full", c.id)
	}
}

// Send drains the egress queue to the socket and sends periodic pings.
func (c *Client) Send() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.manager.disconnectClient(c)
	}()

	for {
		select {
		case message := <-c.egress:
			_ = c.connection.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.connection.WriteMessage(websocket.TextMessage, message); err != nil {
				log.Printf("error writing websocket message to client %s: %v", c.id, err)
				return
			}
		case <-ticker.C:
			_ = c.connection.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.connection.WriteMessage(websocket.PingMessage, nil); err != nil {
				log.Printf("error pinging client %s: %v", c.id, err)
				return
			}
		}
	}
}
