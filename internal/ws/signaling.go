package ws

import (
	"encoding/json"
	"errors"
	"log"
)

// forwardSignal relays an offer/answer/ICE candidate to its addressed
// participant after checking both sender and target are in the room. The
// sender id attached is always the authenticated client's.
func (m *Manager) forwardSignal(c *Client, event Event, eventType string) error {
	var payload SignalPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		log.Printf("invalid %s payload from %s: %v", eventType, c.id, err)
		sendError(c, "", "invalid "+eventType+" payload")
		return nil
	}

	room, ok := m.getRoom(payload.CallID)
	if !ok {
		sendError(c, payload.CallID, "room not found")
		return nil
	}

	target, err := room.signalTarget(c.id, payload.TargetID)
	if errors.Is(err, errNotParticipant) {
		sendError(c, payload.CallID, "sender not in room")
		return nil
	}
	if err != nil {
		sendError(c, payload.CallID, "target client not found in room")
		return nil
	}

	sendEvent(target, eventType, SignalForwardPayload{
		CallID:   payload.CallID,
		TargetID: payload.TargetID,
		SenderID: c.id,
		Data:     payload.Data,
	})
	return nil
}

func (m *Manager) handleOffer(c *Client, event Event) error {
	return m.forwardSignal(c, event, EventTypeOffer)
}

func (m *Manager) handleAnswer(c *Client, event Event) error {
	return m.forwardSignal(c, event, EventTypeAnswer)
}

func (m *Manager) handleICECandidate(c *Client, event Event) error {
	return m.forwardSignal(c, event, EventTypeICECandidate)
}

// handleGetInitiator tells a participant which existing peers to create
// offers to. The requester is the authenticated client; any participant_id
// in the payload is ignored.
func (m *Manager) handleGetInitiator(c *Client, event Event) error {
	var payload GetInitiatorPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		log.Printf("invalid get initiator payload from %s: %v", c.id, err)
		sendError(c, "", "invalid get_initiator payload")
		return nil
	}

	room, ok := m.getRoom(payload.CallID)
	if !ok {
		sendError(c, payload.CallID, "room not found")
		return nil
	}

	others, details, err := room.initiatorInfo(c.id)
	if err != nil {
		sendError(c, payload.CallID, "sender not in room")
		return nil
	}

	sendEvent(c, EventTypeInitiatorRes, InitiatorResPayload{
		CallID:               payload.CallID,
		ExistingParticipants: others,
		ParticipantDetails:   details,
	})
	return nil
}
