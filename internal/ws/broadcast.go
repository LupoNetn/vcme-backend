package ws

import (
	"encoding/json"
	"log"
	"time"
)

// handleSendChatMessage broadcasts a chat message to all participants,
// sender included. Membership is required and sender identity comes from
// the authenticated client, never the payload.
func (m *Manager) handleSendChatMessage(c *Client, event Event) error {
	var payload SendChatMessagePayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		log.Printf("invalid chat message payload from %s: %v", c.id, err)
		sendError(c, "", "invalid send_chat_message payload")
		return nil
	}
	if payload.Message == "" {
		return nil
	}

	room, ok := m.getRoom(payload.CallID)
	if !ok {
		sendError(c, payload.CallID, "room not found")
		return nil
	}
	if !room.isParticipant(c.id) {
		sendError(c, payload.CallID, "sender not in room")
		return nil
	}

	broadcastEvent(room.participantClients(""), EventTypeChatMessageReceived, ChatMessageReceivedPayload{
		CallID:     payload.CallID,
		SenderID:   c.id,
		SenderName: c.getName(),
		Message:    payload.Message,
		SentAt:     time.Now().Format("15:04"),
	})
	return nil
}

// handleSendEmoji broadcasts an emoji reaction to all participants, sender
// included, with the same membership and identity rules as chat.
func (m *Manager) handleSendEmoji(c *Client, event Event) error {
	var payload SendEmojiPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		log.Printf("invalid emoji payload from %s: %v", c.id, err)
		sendError(c, "", "invalid send_emoji payload")
		return nil
	}
	if payload.Emoji == "" {
		return nil
	}

	room, ok := m.getRoom(payload.CallID)
	if !ok {
		sendError(c, payload.CallID, "room not found")
		return nil
	}
	if !room.isParticipant(c.id) {
		sendError(c, payload.CallID, "sender not in room")
		return nil
	}

	broadcastEvent(room.participantClients(""), EventTypeEmojiReceived, EmojiReceivedPayload{
		CallID:     payload.CallID,
		SenderID:   c.id,
		SenderName: c.getName(),
		Emoji:      payload.Emoji,
	})
	return nil
}

// handleMediaState stores a participant's mute/video/screen-share flags on
// the roster and broadcasts the change to everyone, sender included, so all
// tiles stay in sync.
func (m *Manager) handleMediaState(c *Client, event Event) error {
	var payload MediaStatePayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		log.Printf("invalid media state payload from %s: %v", c.id, err)
		sendError(c, "", "invalid media_state payload")
		return nil
	}

	room, ok := m.getRoom(payload.CallID)
	if !ok {
		sendError(c, payload.CallID, "room not found")
		return nil
	}

	detail, recipients, err := room.setMediaState(c.id, payload.IsMuted, payload.IsVideoOff, payload.IsScreenSharing)
	if err != nil {
		sendError(c, payload.CallID, "sender not in room")
		return nil
	}

	broadcastEvent(recipients, EventTypeMediaStateChanged, MediaStateChangedPayload{
		CallID:          payload.CallID,
		ParticipantID:   c.id,
		IsMuted:         detail.IsMuted,
		IsVideoOff:      detail.IsVideoOff,
		IsScreenSharing: detail.IsScreenSharing,
		Participant:     detail,
	})
	return nil
}
