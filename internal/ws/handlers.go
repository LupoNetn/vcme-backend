package ws

import (
	"encoding/json"
	"errors"
	"log"

	"github.com/google/uuid"
)

// handleJoinRoom seats the host (creating the room on first join, preserving
// it on reconnect) or places a guest in the waiting room. A guest who is
// already a participant is treated as a reconnect and resent the roster; a
// guest already waiting is resent waiting_room without re-notifying the host.
func (m *Manager) handleJoinRoom(c *Client, event Event) error {
	var payload JoinRoomPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		log.Printf("invalid join room payload from %s: %v", c.id, err)
		sendError(c, "", "invalid join_room payload")
		return nil
	}
	callID, err := uuid.Parse(payload.CallID)
	if err != nil {
		sendError(c, payload.CallID, "invalid call id")
		return nil
	}

	ctx, cancel := dbContext()
	defer cancel()

	hostID, err := m.lookupHostID(ctx, callID)
	if err != nil {
		log.Printf("error getting host id for call %s: %v", payload.CallID, err)
		sendError(c, payload.CallID, "call not found")
		return nil
	}
	c.setName(m.lookupName(ctx, c.id))

	// Joining a different room first leaves the previous one cleanly.
	if current := c.getRoomID(); current != "" && current != payload.CallID {
		m.leaveRoom(c, current)
	}

	if c.id == hostID.String() {
		m.mu.Lock()
		room, ok := m.rooms[payload.CallID]
		if !ok {
			room = NewRoom(payload.CallID, hostID.String(), c)
			m.rooms[payload.CallID] = room
		}
		m.mu.Unlock()

		// Rejoin/reconnect preserves participants and the waiting room;
		// only the host socket and roster entry are refreshed.
		ids, details := room.upsertHost(c)
		c.setRoomID(payload.CallID)
		log.Printf("host %s joined room %s (%d participants)", c.id, payload.CallID, len(ids))
		sendEvent(c, EventTypeHostJoinedRoom, HostJoinedRoomPayload{
			Message:            "host has joined call",
			CallID:             payload.CallID,
			HostID:             hostID.String(),
			Participants:       ids,
			ParticipantDetails: details,
			MaxParticipants:    MaxParticipants,
		})
		return nil
	}

	room, ok := m.getRoom(payload.CallID)
	if !ok {
		sendError(c, payload.CallID, "host not yet connected")
		return nil
	}

	status, ids, details := room.joinGuest(c)
	c.setRoomID(payload.CallID)

	switch status {
	case guestAlreadyParticipant:
		log.Printf("participant %s reconnected to room %s", c.id, payload.CallID)
		sendEvent(c, EventTypeAcceptedIntoRoom, AcceptedIntoRoomPayload{
			Message:            "accepted into room",
			CallID:             payload.CallID,
			ParticipantID:      c.id,
			HostID:             room.HostID,
			Participants:       ids,
			ParticipantDetails: details,
			MaxParticipants:    MaxParticipants,
		})
	case guestAlreadyWaiting:
		sendEvent(c, EventTypeWaitingRoom, WaitingRoomPayload{
			Message: "added to waiting room",
			CallID:  payload.CallID,
		})
	default:
		log.Printf("client %s added to waiting room for room %s", c.id, payload.CallID)
		sendEvent(c, EventTypeWaitingRoom, WaitingRoomPayload{
			Message: "added to waiting room",
			CallID:  payload.CallID,
		})
		sendEvent(room.hostClient(), EventTypeNewParticipantRequest, NewParticipantRequestPayload{
			Message:    c.getName() + " wants to join the call",
			CallID:     payload.CallID,
			ClientID:   c.id,
			ClientName: c.getName(),
		})
	}
	return nil
}

// handleAcceptParticipant admits a waiting guest. Only the host can accept,
// the room is capped at MaxParticipants (host included), and no lock is held
// across the database write or the event sends.
func (m *Manager) handleAcceptParticipant(c *Client, event Event) error {
	var payload AcceptParticipantPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		log.Printf("invalid accept participant payload from %s: %v", c.id, err)
		sendError(c, "", "invalid accept_participant payload")
		return nil
	}

	room, ok := m.getRoom(payload.CallID)
	if !ok {
		sendError(c, payload.CallID, "room not found")
		return nil
	}
	if c.id != room.HostID {
		sendError(c, payload.CallID, "only host can accept participants")
		return nil
	}
	if _, waiting := room.waitingClient(payload.ParticipantID); !waiting {
		sendError(c, payload.CallID, "participant not in waiting room")
		return nil
	}
	if room.isFull() {
		// Guest stays in the waiting room; host may accept later if a
		// seat frees up.
		sendError(c, payload.CallID, "Room is full (8 participants max)")
		return nil
	}

	callUUID, err := uuid.Parse(payload.CallID)
	if err != nil {
		sendError(c, payload.CallID, "invalid call id")
		return nil
	}
	userUUID, err := uuid.Parse(payload.ParticipantID)
	if err != nil {
		sendError(c, payload.CallID, "invalid participant id")
		return nil
	}

	ctx, cancel := dbContext()
	defer cancel()
	if err := m.persistParticipant(ctx, callUUID, userUUID); err != nil {
		log.Printf("error adding participant %s to call %s: %v", payload.ParticipantID, payload.CallID, err)
		sendError(c, payload.CallID, "db insert failed")
		return nil
	}

	// Capacity and waiting state are re-checked atomically here, since
	// another accept may have landed while the DB write was in flight.
	existing, accepted, detail, ids, details, err := room.acceptWaiting(payload.ParticipantID)
	if errors.Is(err, errRoomFull) {
		sendError(c, payload.CallID, "Room is full (8 participants max)")
		return nil
	}
	if err != nil {
		sendError(c, payload.CallID, "participant not in waiting room")
		return nil
	}
	accepted.setRoomID(payload.CallID)
	log.Printf("participant %s accepted into room %s (%d participants)", payload.ParticipantID, payload.CallID, len(ids))

	// Existing participants learn about the newcomer; the newcomer is the
	// one who creates offers to each of them (mesh bootstrap).
	broadcastEvent(existing, EventTypeNewParticipant, NewParticipantPayload{
		Message:            "new participant joined",
		CallID:             payload.CallID,
		NewParticipantID:   payload.ParticipantID,
		Participant:        detail,
		Participants:       ids,
		ParticipantDetails: details,
	})
	sendEvent(accepted, EventTypeAcceptedIntoRoom, AcceptedIntoRoomPayload{
		Message:            "accepted into room",
		CallID:             payload.CallID,
		ParticipantID:      payload.ParticipantID,
		HostID:             room.HostID,
		Participants:       ids,
		ParticipantDetails: details,
		MaxParticipants:    MaxParticipants,
	})
	return nil
}

// handleDeclineParticipant removes a waiting guest at the host's request.
func (m *Manager) handleDeclineParticipant(c *Client, event Event) error {
	var payload AcceptParticipantPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		log.Printf("invalid decline participant payload from %s: %v", c.id, err)
		sendError(c, "", "invalid decline_participant payload")
		return nil
	}

	room, ok := m.getRoom(payload.CallID)
	if !ok {
		sendError(c, payload.CallID, "room not found")
		return nil
	}
	if c.id != room.HostID {
		sendError(c, payload.CallID, "only host can decline participants")
		return nil
	}

	guest, declined := room.declineWaiting(payload.ParticipantID)
	if !declined {
		sendError(c, payload.CallID, "participant not in waiting room")
		return nil
	}
	guest.clearRoomID(payload.CallID)
	log.Printf("participant %s declined from room %s", payload.ParticipantID, payload.CallID)
	sendEvent(guest, EventTypeDeclinedFromRoom, DeclinedFromRoomPayload{
		Message: "your request to join was declined",
		CallID:  payload.CallID,
	})
	return nil
}

// handleLeaveRoom is an explicit leave; it shares the disconnect path, so
// the host leaving terminates the call and a guest leaving broadcasts
// participant_left. Leaving is idempotent: left_room is always sent back.
func (m *Manager) handleLeaveRoom(c *Client, event Event) error {
	var payload LeaveRoomPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		log.Printf("invalid leave room payload from %s: %v", c.id, err)
		sendError(c, "", "invalid leave_room payload")
		return nil
	}
	if payload.CallID == "" {
		payload.CallID = c.getRoomID()
	}
	if payload.CallID != "" {
		m.leaveRoom(c, payload.CallID)
	}
	sendEvent(c, EventTypeLeftRoom, LeftRoomPayload{
		Message: "left room",
		CallID:  payload.CallID,
	})
	return nil
}
