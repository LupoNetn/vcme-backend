package ws

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/luponetn/vcme/internal/db"
	"github.com/luponetn/vcme/internal/util"
)

// sendEvent marshals payload and queues it for one client using the
// existing EventType/Payload envelope. It never blocks: a full egress
// buffer drops the event for that client (see SendToClientEgress).
func sendEvent(c *Client, eventType string, payload any) {
	if c == nil {
		return
	}
	data, err := json.Marshal(payload)
	if err != nil {
		log.Printf("error marshaling %s payload: %v", eventType, err)
		return
	}
	util.SendEventToClient(c, eventType, data)
}

// broadcastEvent sends the same event to a snapshotted recipient list.
// Callers snapshot recipients under the room lock, release it, then call
// this, so no lock is ever held while sending.
func broadcastEvent(clients []*Client, eventType string, payload any) {
	data, err := json.Marshal(payload)
	if err != nil {
		log.Printf("error marshaling %s payload: %v", eventType, err)
		return
	}
	for _, c := range clients {
		if c != nil {
			util.SendEventToClient(c, eventType, data)
		}
	}
}

func sendError(c *Client, callID, message string) {
	sendEvent(c, EventTypeError, ErrorPayload{Message: message, CallID: callID})
}

// getRoom looks up a live room without holding the manager lock afterwards.
func (m *Manager) getRoom(callID string) (*Room, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	room, ok := m.rooms[callID]
	return room, ok
}

// lookupHostID resolves the host of a call from the database.
func (m *Manager) lookupHostID(ctx context.Context, callID uuid.UUID) (uuid.UUID, error) {
	if m.hostIDLookup != nil {
		return m.hostIDLookup(ctx, callID)
	}
	return m.queries.GetHostIDByCallID(ctx, callID)
}

// lookupName resolves a user's display name, falling back to "Anonymous".
func (m *Manager) lookupName(ctx context.Context, userID string) string {
	if m.nameLookup != nil {
		if name, err := m.nameLookup(ctx, userID); err == nil && name != "" {
			return name
		}
		return "Anonymous"
	}
	uid, err := uuid.Parse(userID)
	if err != nil {
		return "Anonymous"
	}
	user, err := m.queries.GetUserById(ctx, uid)
	if err != nil || user.Name == "" {
		return "Anonymous"
	}
	return user.Name
}

// persistParticipant records an accepted participant in call_participants,
// inserting only if no row exists yet. Called with no locks held.
func (m *Manager) persistParticipant(ctx context.Context, callID, userID uuid.UUID) error {
	if m.persistParticipantFn != nil {
		return m.persistParticipantFn(ctx, callID, userID)
	}
	if _, err := m.queries.GetCallParticipant(ctx, db.GetCallParticipantParams{
		CallID: callID,
		UserID: userID,
	}); err == nil {
		return nil
	}
	_, err := m.queries.AddUserToCallParticipants(ctx, db.AddUserToCallParticipantsParams{
		CallID: callID,
		UserID: userID,
	})
	return err
}

func dbContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 10*time.Second)
}

// checkOrigin allows the configured client origin and non-browser clients
// (no Origin header). When the configured origin is itself a localhost
// origin (local dev), any http://localhost:* / http://127.0.0.1:* origin is
// allowed so Vite port changes do not break the socket.
func checkOrigin(clientOrigin string, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if origin == clientOrigin {
		return true
	}
	if isLocalhostOrigin(clientOrigin) {
		return isLocalhostOrigin(origin) && hasHTTPScheme(origin)
	}
	return false
}

func hasHTTPScheme(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "http"
}

func isLocalhostOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return host == "localhost" || host == "127.0.0.1"
}
