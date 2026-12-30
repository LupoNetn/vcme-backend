package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
)

// newTestManager builds a Manager with the DB seams stubbed: testHostID is
// the host of every call, names come from a fixed table, and persisting a
// participant always succeeds.
func newTestManager() *Manager {
	names := map[string]string{
		testHostID: "Hosty",
		guestID(1): "Ada",
		guestID(2): "Bola",
		guestID(3): "Chidi",
	}
	m := &Manager{
		clients:     make(clientList),
		clientsByID: make(clientsByID),
		handlers:    make(map[string]eventHandler),
		rooms:       make(map[string]*Room),
		hostIDLookup: func(ctx context.Context, callID uuid.UUID) (uuid.UUID, error) {
			return uuid.Parse(testHostID)
		},
		nameLookup: func(ctx context.Context, userID string) (string, error) {
			if name, ok := names[userID]; ok {
				return name, nil
			}
			return "", fmt.Errorf("no such user")
		},
		persistParticipantFn: func(ctx context.Context, callID, userID uuid.UUID) error {
			return nil
		},
	}
	m.RegisterEventHandler()
	return m
}

func makeEvent(t *testing.T, eventType string, payload any) Event {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return Event{EventType: eventType, Payload: data}
}

func route(t *testing.T, m *Manager, c *Client, eventType string, payload any) {
	t.Helper()
	if err := m.RouteEvent(c, makeEvent(t, eventType, payload)); err != nil {
		t.Fatalf("RouteEvent(%s): %v", eventType, err)
	}
}

// joinHostAndGuest runs the full join/accept flow and returns the clients.
func joinHostAndGuest(t *testing.T, m *Manager) (host, guest *Client) {
	t.Helper()
	host = fakeClient(testHostID, "")
	guest = fakeClient(guestID(1), "")
	route(t, m, host, EventTypeJoinRoom, JoinRoomPayload{CallID: testCallID})
	route(t, m, guest, EventTypeJoinRoom, JoinRoomPayload{CallID: testCallID})
	route(t, m, host, EventTypeAcceptParticipant, AcceptParticipantPayload{
		CallID: testCallID, ParticipantID: guest.id,
	})
	drainEvents(host)
	drainEvents(guest)
	return host, guest
}

func TestJoinAcceptFlowAndReconnects(t *testing.T) {
	m := newTestManager()
	host := fakeClient(testHostID, "")

	route(t, m, host, EventTypeJoinRoom, JoinRoomPayload{CallID: testCallID})
	payload, ok := findEvent(drainEvents(host), EventTypeHostJoinedRoom)
	if !ok {
		t.Fatal("host did not receive host_joined_room")
	}
	var hostJoined HostJoinedRoomPayload
	if err := json.Unmarshal(payload, &hostJoined); err != nil {
		t.Fatal(err)
	}
	if hostJoined.MaxParticipants != MaxParticipants || hostJoined.HostID != testHostID {
		t.Errorf("host_joined_room = %+v", hostJoined)
	}
	if fmt.Sprint(hostJoined.Participants) != fmt.Sprint([]string{testHostID}) {
		t.Errorf("host_joined_room participants = %v", hostJoined.Participants)
	}
	if len(hostJoined.ParticipantDetails) != 1 || hostJoined.ParticipantDetails[0].Name != "Hosty" {
		t.Errorf("host_joined_room details = %+v", hostJoined.ParticipantDetails)
	}

	guest := fakeClient(guestID(1), "")
	route(t, m, guest, EventTypeJoinRoom, JoinRoomPayload{CallID: testCallID})
	if _, ok := findEvent(drainEvents(guest), EventTypeWaitingRoom); !ok {
		t.Fatal("guest did not receive waiting_room")
	}
	reqPayload, ok := findEvent(drainEvents(host), EventTypeNewParticipantRequest)
	if !ok {
		t.Fatal("host did not receive new_participant_request")
	}
	var req NewParticipantRequestPayload
	if err := json.Unmarshal(reqPayload, &req); err != nil {
		t.Fatal(err)
	}
	if req.ClientID != guest.id || req.ClientName != "Ada" || req.CallID != testCallID {
		t.Errorf("new_participant_request = %+v", req)
	}

	// Rejoining while waiting resends waiting_room, no second host request.
	route(t, m, guest, EventTypeJoinRoom, JoinRoomPayload{CallID: testCallID})
	if _, ok := findEvent(drainEvents(guest), EventTypeWaitingRoom); !ok {
		t.Fatal("waiting guest rejoin did not resend waiting_room")
	}
	if events := drainEvents(host); len(events) != 0 {
		t.Errorf("host got %d events on waiting rejoin, want 0", len(events))
	}

	// A second guest waits too; host reconnect must preserve both.
	second := fakeClient(guestID(2), "")
	route(t, m, second, EventTypeJoinRoom, JoinRoomPayload{CallID: testCallID})
	drainEvents(second)
	drainEvents(host)

	route(t, m, host, EventTypeAcceptParticipant, AcceptParticipantPayload{
		CallID: testCallID, ParticipantID: guest.id,
	})
	acceptedPayload, ok := findEvent(drainEvents(guest), EventTypeAcceptedIntoRoom)
	if !ok {
		t.Fatal("guest did not receive accepted_into_room")
	}
	var accepted AcceptedIntoRoomPayload
	if err := json.Unmarshal(acceptedPayload, &accepted); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(accepted.Participants) != fmt.Sprint([]string{testHostID, guestID(1)}) {
		t.Errorf("accepted participants = %v, want host and self", accepted.Participants)
	}
	if accepted.HostID != testHostID || accepted.MaxParticipants != MaxParticipants ||
		len(accepted.ParticipantDetails) != 2 {
		t.Errorf("accepted_into_room = %+v", accepted)
	}
	newPayload, ok := findEvent(drainEvents(host), EventTypeNewParticipant)
	if !ok {
		t.Fatal("host did not receive new_participant")
	}
	var newPart NewParticipantPayload
	if err := json.Unmarshal(newPayload, &newPart); err != nil {
		t.Fatal(err)
	}
	if newPart.NewParticipantID != guest.id || newPart.Participant.Name != "Ada" ||
		len(newPart.Participants) != 2 || len(newPart.ParticipantDetails) != 2 {
		t.Errorf("new_participant = %+v", newPart)
	}

	// Guest reconnect on a fresh socket: roster resent, no duplicate seat.
	guest2 := fakeClient(guestID(1), "")
	route(t, m, guest2, EventTypeJoinRoom, JoinRoomPayload{CallID: testCallID})
	rePayload, ok := findEvent(drainEvents(guest2), EventTypeAcceptedIntoRoom)
	if !ok {
		t.Fatal("reconnecting guest did not receive accepted_into_room")
	}
	var rejoined AcceptedIntoRoomPayload
	if err := json.Unmarshal(rePayload, &rejoined); err != nil {
		t.Fatal(err)
	}
	if len(rejoined.Participants) != 2 {
		t.Errorf("rejoined participants = %v, want 2 (no duplicate)", rejoined.Participants)
	}
	drainEvents(host)

	// Host reconnect on a fresh socket: room, participants, and the waiting
	// guest are all preserved.
	host2 := fakeClient(testHostID, "")
	route(t, m, host2, EventTypeJoinRoom, JoinRoomPayload{CallID: testCallID})
	hostPayload, ok := findEvent(drainEvents(host2), EventTypeHostJoinedRoom)
	if !ok {
		t.Fatal("reconnecting host did not receive host_joined_room")
	}
	var hostRejoined HostJoinedRoomPayload
	if err := json.Unmarshal(hostPayload, &hostRejoined); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(hostRejoined.Participants) != fmt.Sprint([]string{testHostID, guestID(1)}) {
		t.Errorf("host rejoin participants = %v, want preserved roster", hostRejoined.Participants)
	}
	route(t, m, host2, EventTypeAcceptParticipant, AcceptParticipantPayload{
		CallID: testCallID, ParticipantID: second.id,
	})
	if _, ok := findEvent(drainEvents(second), EventTypeAcceptedIntoRoom); !ok {
		t.Error("waiting guest was lost across host reconnect")
	}
}

func TestAcceptBeyondCapacityKeepsGuestWaiting(t *testing.T) {
	m := newTestManager()
	persistCalls := 0
	m.persistParticipantFn = func(ctx context.Context, callID, userID uuid.UUID) error {
		persistCalls++
		return nil
	}
	host := fakeClient(testHostID, "Hosty")
	room := NewRoom(testCallID, testHostID, host)
	host.setRoomID(testCallID)
	for i := 1; i < MaxParticipants; i++ {
		seatGuest(t, room, fakeClient(guestID(i), fmt.Sprintf("Guest %d", i)))
	}
	extra := fakeClient(guestID(99), "Extra")
	room.joinGuest(extra)
	extra.setRoomID(testCallID)
	m.rooms[testCallID] = room

	route(t, m, host, EventTypeAcceptParticipant, AcceptParticipantPayload{
		CallID: testCallID, ParticipantID: extra.id,
	})
	payload, ok := findEvent(drainEvents(host), EventTypeError)
	if !ok {
		t.Fatal("host did not receive error when accepting into a full room")
	}
	var errPayload ErrorPayload
	if err := json.Unmarshal(payload, &errPayload); err != nil {
		t.Fatal(err)
	}
	if errPayload.Message != "Room is full (8 participants max)" {
		t.Errorf("error message = %q", errPayload.Message)
	}
	if _, waiting := room.waitingClient(extra.id); !waiting {
		t.Error("guest should remain in the waiting room")
	}
	if persistCalls != 0 {
		t.Errorf("persist called %d times for a full room, want 0", persistCalls)
	}
}

func TestMediaStateMembershipAndBroadcast(t *testing.T) {
	m := newTestManager()
	host, guest := joinHostAndGuest(t, m)

	outsider := fakeClient(guestID(3), "Chidi")
	route(t, m, outsider, EventTypeMediaState, MediaStatePayload{
		CallID: testCallID, IsMuted: true,
	})
	if _, ok := findEvent(drainEvents(outsider), EventTypeError); !ok {
		t.Error("non-member media_state should be rejected with error")
	}
	if events := drainEvents(host); len(events) != 0 {
		t.Errorf("host received %d events from non-member media_state, want 0", len(events))
	}

	route(t, m, guest, EventTypeMediaState, MediaStatePayload{
		CallID: testCallID, IsMuted: true, IsVideoOff: true, IsScreenSharing: true,
	})
	for _, c := range []*Client{host, guest} {
		payload, ok := findEvent(drainEvents(c), EventTypeMediaStateChanged)
		if !ok {
			t.Fatalf("client %s did not receive media_state_changed", c.id)
		}
		var changed MediaStateChangedPayload
		if err := json.Unmarshal(payload, &changed); err != nil {
			t.Fatal(err)
		}
		if changed.ParticipantID != guest.id || !changed.IsMuted || !changed.IsVideoOff ||
			!changed.IsScreenSharing || changed.Participant.Name != "Ada" {
			t.Errorf("media_state_changed = %+v", changed)
		}
	}

	room, _ := m.getRoom(testCallID)
	_, details := room.roster()
	for _, d := range details {
		if d.ID == guest.id && (!d.IsMuted || !d.IsScreenSharing) {
			t.Errorf("roster detail not updated: %+v", d)
		}
	}
}

func TestOfferForwardingMembership(t *testing.T) {
	m := newTestManager()
	host, guest := joinHostAndGuest(t, m)
	offerData := json.RawMessage(`{"type":"offer","sdp":"v=0"}`)

	// Non-member sender is rejected; target gets nothing.
	outsider := fakeClient(guestID(3), "Chidi")
	route(t, m, outsider, EventTypeOffer, SignalPayload{
		CallID: testCallID, TargetID: host.id, Data: offerData,
	})
	if _, ok := findEvent(drainEvents(outsider), EventTypeError); !ok {
		t.Error("non-member offer sender should get an error")
	}
	if events := drainEvents(host); len(events) != 0 {
		t.Errorf("host received %d events from non-member offer, want 0", len(events))
	}

	// Non-member target is rejected.
	route(t, m, guest, EventTypeOffer, SignalPayload{
		CallID: testCallID, TargetID: outsider.id, Data: offerData,
	})
	if _, ok := findEvent(drainEvents(guest), EventTypeError); !ok {
		t.Error("offer to non-member target should get an error")
	}

	// Valid offer is forwarded with the authenticated sender id.
	route(t, m, guest, EventTypeOffer, SignalPayload{
		CallID: testCallID, TargetID: host.id, Data: offerData,
	})
	payload, ok := findEvent(drainEvents(host), EventTypeOffer)
	if !ok {
		t.Fatal("host did not receive forwarded offer")
	}
	var forwarded SignalForwardPayload
	if err := json.Unmarshal(payload, &forwarded); err != nil {
		t.Fatal(err)
	}
	if forwarded.SenderID != guest.id || forwarded.TargetID != host.id ||
		forwarded.CallID != testCallID || string(forwarded.Data) != string(offerData) {
		t.Errorf("forwarded offer = %+v", forwarded)
	}
}

func TestGetInitiatorUsesAuthenticatedClient(t *testing.T) {
	m := newTestManager()
	host, guest := joinHostAndGuest(t, m)
	_ = host

	// Payload claims to be the host; the response must still be computed
	// for the guest, so existing_participants contains the host.
	route(t, m, guest, EventTypeGetInitiator, GetInitiatorPayload{
		CallID: testCallID, ParticipantID: testHostID,
	})
	payload, ok := findEvent(drainEvents(guest), EventTypeInitiatorRes)
	if !ok {
		t.Fatal("guest did not receive initiator_res")
	}
	var res InitiatorResPayload
	if err := json.Unmarshal(payload, &res); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(res.ExistingParticipants) != fmt.Sprint([]string{testHostID}) {
		t.Errorf("existing_participants = %v, want [host]", res.ExistingParticipants)
	}
	if len(res.ParticipantDetails) != 2 {
		t.Errorf("participant_details len = %d, want 2", len(res.ParticipantDetails))
	}
}

func TestChatAndEmojiMembershipAndIdentity(t *testing.T) {
	m := newTestManager()
	host, guest := joinHostAndGuest(t, m)

	outsider := fakeClient(guestID(3), "Chidi")
	route(t, m, outsider, EventTypeSendChatMessage, SendChatMessagePayload{
		CallID: testCallID, Message: "let me in",
	})
	if _, ok := findEvent(drainEvents(outsider), EventTypeError); !ok {
		t.Error("non-member chat should be rejected")
	}
	if events := drainEvents(host); len(events) != 0 {
		t.Errorf("host received %d events from non-member chat, want 0", len(events))
	}

	// Emoji payload impersonating the host must be re-attributed to guest.
	route(t, m, guest, EventTypeSendEmoji, SendEmojiPayload{
		CallID: testCallID, ParticipantID: testHostID, Emoji: "🔥",
	})
	for _, c := range []*Client{host, guest} {
		payload, ok := findEvent(drainEvents(c), EventTypeEmojiReceived)
		if !ok {
			t.Fatalf("client %s did not receive emoji_received", c.id)
		}
		var emoji EmojiReceivedPayload
		if err := json.Unmarshal(payload, &emoji); err != nil {
			t.Fatal(err)
		}
		if emoji.SenderID != guest.id || emoji.SenderName != "Ada" || emoji.Emoji != "🔥" {
			t.Errorf("emoji_received = %+v", emoji)
		}
	}

	route(t, m, guest, EventTypeSendChatMessage, SendChatMessagePayload{
		CallID: testCallID, ParticipantID: testHostID, Message: "hello all",
	})
	payload, ok := findEvent(drainEvents(host), EventTypeChatMessageReceived)
	if !ok {
		t.Fatal("host did not receive chat_message_received")
	}
	var chat ChatMessageReceivedPayload
	if err := json.Unmarshal(payload, &chat); err != nil {
		t.Fatal(err)
	}
	if chat.SenderID != guest.id || chat.SenderName != "Ada" || chat.Message != "hello all" || chat.SentAt == "" {
		t.Errorf("chat_message_received = %+v", chat)
	}
}

func TestDisconnectCleanupAndDuplicateLogin(t *testing.T) {
	m := newTestManager()
	host, guest := joinHostAndGuest(t, m)
	m.AddClient(host)
	m.AddClient(guest)

	// Guest socket dies: host is told, mappings cleaned, idempotent.
	m.disconnectClient(guest)
	m.disconnectClient(guest)
	if _, ok := findEvent(drainEvents(host), EventTypeParticipantLeft); !ok {
		t.Fatal("host did not receive participant_left on guest disconnect")
	}
	m.mu.Lock()
	_, stillMapped := m.clientsByID[guest.id]
	m.mu.Unlock()
	if stillMapped {
		t.Error("disconnected guest still in clientsByID")
	}

	// Duplicate login: new socket takes the seat, old socket dying must not
	// evict it or delete the id mapping.
	oldGuest := fakeClient(guestID(1), "")
	route(t, m, oldGuest, EventTypeJoinRoom, JoinRoomPayload{CallID: testCallID})
	drainEvents(oldGuest)
	drainEvents(host)
	route(t, m, host, EventTypeAcceptParticipant, AcceptParticipantPayload{
		CallID: testCallID, ParticipantID: oldGuest.id,
	})
	drainEvents(oldGuest)
	drainEvents(host)
	m.AddClient(oldGuest)

	newGuest := fakeClient(guestID(1), "")
	m.AddClient(newGuest)
	route(t, m, newGuest, EventTypeJoinRoom, JoinRoomPayload{CallID: testCallID})
	drainEvents(newGuest)
	drainEvents(host)

	m.disconnectClient(oldGuest)
	m.mu.Lock()
	mapped := m.clientsByID[guestID(1)]
	m.mu.Unlock()
	if mapped != newGuest {
		t.Error("old socket cleanup deleted the new socket's id mapping")
	}
	if events := drainEvents(host); len(events) != 0 {
		t.Errorf("host got %d events when stale socket disconnected, want 0", len(events))
	}
	room, _ := m.getRoom(testCallID)
	if !room.isParticipant(guestID(1)) {
		t.Error("guest seat lost when stale socket disconnected")
	}

	// The live socket disconnecting does clean up.
	m.disconnectClient(newGuest)
	if _, ok := findEvent(drainEvents(host), EventTypeParticipantLeft); !ok {
		t.Error("host did not receive participant_left when live guest socket disconnected")
	}
}

func TestCheckOrigin(t *testing.T) {
	cases := []struct {
		name         string
		clientOrigin string
		origin       string
		want         bool
	}{
		{"no origin header", "https://vcme.example.com", "", true},
		{"exact match", "https://vcme.example.com", "https://vcme.example.com", true},
		{"other site", "https://vcme.example.com", "https://evil.example.com", false},
		{"localhost not allowed in prod", "https://vcme.example.com", "http://localhost:5173", false},
		{"dev exact", "http://localhost:5173", "http://localhost:5173", true},
		{"dev other port", "http://localhost:5173", "http://localhost:3000", true},
		{"dev 127 other port", "http://localhost:5173", "http://127.0.0.1:8080", true},
		{"dev https localhost rejected", "http://localhost:5173", "https://localhost:5173", false},
		{"dev other site rejected", "http://localhost:5173", "https://evil.example.com", false},
		{"127 configured, localhost origin", "http://127.0.0.1:5173", "http://localhost:9999", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, "/ws/", nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if got := checkOrigin(tc.clientOrigin, req); got != tc.want {
				t.Errorf("checkOrigin(%q, origin %q) = %v, want %v", tc.clientOrigin, tc.origin, got, tc.want)
			}
		})
	}
}
