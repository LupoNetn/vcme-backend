package ws

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

const (
	testCallID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	testHostID = "11111111-1111-4111-8111-111111111111"
)

func guestID(n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
}

func fakeClient(id, name string) *Client {
	c := &Client{id: id, egress: make(chan []byte, egressBuffer)}
	c.setName(name)
	return c
}

type receivedEvent struct {
	EventType string
	Payload   json.RawMessage
}

// drainEvents empties a fake client's egress queue without blocking.
func drainEvents(c *Client) []receivedEvent {
	var events []receivedEvent
	for {
		select {
		case data := <-c.egress:
			var e receivedEvent
			if err := json.Unmarshal(data, &e); err == nil {
				events = append(events, e)
			}
		default:
			return events
		}
	}
}

func findEvent(events []receivedEvent, eventType string) (json.RawMessage, bool) {
	for _, e := range events {
		if e.EventType == eventType {
			return e.Payload, true
		}
	}
	return nil, false
}

// seatGuest puts a guest straight into the room via the waiting room.
func seatGuest(t *testing.T, room *Room, c *Client) {
	t.Helper()
	room.joinGuest(c)
	if _, _, _, _, _, err := room.acceptWaiting(c.id); err != nil {
		t.Fatalf("acceptWaiting(%s): %v", c.id, err)
	}
	c.setRoomID(room.ID)
}

func TestRosterAndDetails(t *testing.T) {
	host := fakeClient(testHostID, "Hosty")
	room := NewRoom(testCallID, testHostID, host)
	host.setRoomID(testCallID)
	seatGuest(t, room, fakeClient(guestID(1), "Ada"))
	seatGuest(t, room, fakeClient(guestID(2), "Bola"))

	ids, details := room.roster()
	wantIDs := []string{testHostID, guestID(1), guestID(2)}
	if fmt.Sprint(ids) != fmt.Sprint(wantIDs) {
		t.Fatalf("roster ids = %v, want %v", ids, wantIDs)
	}
	if len(details) != 3 {
		t.Fatalf("details len = %d, want 3", len(details))
	}
	if !details[0].IsHost || details[0].Name != "Hosty" {
		t.Errorf("host detail = %+v, want is_host with name Hosty", details[0])
	}
	if details[1].IsHost || details[1].Name != "Ada" || details[2].Name != "Bola" {
		t.Errorf("guest details = %+v / %+v", details[1], details[2])
	}
	for _, d := range details {
		if d.IsMuted || d.IsVideoOff || d.IsScreenSharing {
			t.Errorf("detail %+v should start with media flags off", d)
		}
	}

	// Detail JSON field names are the frontend contract.
	data, err := json.Marshal(details[0])
	if err != nil {
		t.Fatal(err)
	}
	var asMap map[string]any
	if err := json.Unmarshal(data, &asMap); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "name", "is_host", "is_muted", "is_video_off", "is_screen_sharing"} {
		if _, ok := asMap[key]; !ok {
			t.Errorf("participant detail JSON missing %q: %s", key, data)
		}
	}
}

func TestCapacityEnforcement(t *testing.T) {
	host := fakeClient(testHostID, "Hosty")
	room := NewRoom(testCallID, testHostID, host)
	for i := 1; i < MaxParticipants; i++ {
		seatGuest(t, room, fakeClient(guestID(i), fmt.Sprintf("Guest %d", i)))
	}
	if !room.isFull() {
		t.Fatalf("room with %d participants should be full", MaxParticipants)
	}

	extra := fakeClient(guestID(99), "Extra")
	room.joinGuest(extra)
	if _, _, _, _, _, err := room.acceptWaiting(extra.id); err != errRoomFull {
		t.Fatalf("acceptWaiting beyond cap err = %v, want errRoomFull", err)
	}
	if _, ok := room.waitingClient(extra.id); !ok {
		t.Error("guest beyond cap should stay in the waiting room")
	}
	ids, _ := room.roster()
	if len(ids) != MaxParticipants {
		t.Errorf("roster len = %d, want %d", len(ids), MaxParticipants)
	}
}

func TestBroadcastExcludesSenderAndDoesNotBlockOnFullEgress(t *testing.T) {
	host := fakeClient(testHostID, "Hosty")
	room := NewRoom(testCallID, testHostID, host)
	ada := fakeClient(guestID(1), "Ada")
	bola := fakeClient(guestID(2), "Bola")
	seatGuest(t, room, ada)
	seatGuest(t, room, bola)

	// Broadcast to everyone except the sender.
	broadcastEvent(room.participantClients(ada.id), EventTypeEmojiReceived, EmojiReceivedPayload{
		CallID: testCallID, SenderID: ada.id, SenderName: "Ada", Emoji: "🔥",
	})
	if events := drainEvents(ada); len(events) != 0 {
		t.Errorf("sender received %d events, want 0", len(events))
	}
	for _, c := range []*Client{host, bola} {
		events := drainEvents(c)
		if _, ok := findEvent(events, EventTypeEmojiReceived); !ok {
			t.Errorf("client %s did not receive emoji broadcast: %v", c.id, events)
		}
	}

	// A client whose egress buffer is completely full must not block the
	// broadcaster, and other recipients must still get the event.
	slow := &Client{id: guestID(3), egress: make(chan []byte, 1)}
	slow.egress <- []byte("already full")
	done := make(chan struct{})
	go func() {
		defer close(done)
		broadcastEvent([]*Client{slow, bola}, EventTypeEmojiReceived, EmojiReceivedPayload{
			CallID: testCallID, SenderID: ada.id, SenderName: "Ada", Emoji: "🎉",
		})
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("broadcast blocked on a full egress buffer")
	}
	if events := drainEvents(bola); len(events) != 1 {
		t.Errorf("bola received %d events after slow-client broadcast, want 1", len(events))
	}
}

func TestParticipantRemovalRecipients(t *testing.T) {
	m := newTestManager()
	host := fakeClient(testHostID, "Hosty")
	room := NewRoom(testCallID, testHostID, host)
	host.setRoomID(testCallID)
	ada := fakeClient(guestID(1), "Ada")
	bola := fakeClient(guestID(2), "Bola")
	seatGuest(t, room, ada)
	seatGuest(t, room, bola)
	m.rooms[testCallID] = room

	m.leaveRoom(ada, testCallID)

	if ada.getRoomID() != "" {
		t.Errorf("leaver roomID = %q, want cleared", ada.getRoomID())
	}
	if events := drainEvents(ada); len(events) != 0 {
		t.Errorf("leaver received %d events, want 0", len(events))
	}
	for _, c := range []*Client{host, bola} {
		payload, ok := findEvent(drainEvents(c), EventTypeParticipantLeft)
		if !ok {
			t.Fatalf("client %s did not receive participant_left", c.id)
		}
		var left ParticipantLeftPayload
		if err := json.Unmarshal(payload, &left); err != nil {
			t.Fatal(err)
		}
		if left.ParticipantID != ada.id || left.CallID != testCallID {
			t.Errorf("participant_left = %+v", left)
		}
		if fmt.Sprint(left.Participants) != fmt.Sprint([]string{testHostID, guestID(2)}) {
			t.Errorf("remaining participants = %v", left.Participants)
		}
		if len(left.ParticipantDetails) != 2 {
			t.Errorf("remaining details len = %d, want 2", len(left.ParticipantDetails))
		}
	}
	if _, ok := m.getRoom(testCallID); !ok {
		t.Error("room should survive a guest leaving")
	}
}

func TestHostLeaveTeardownRecipients(t *testing.T) {
	m := newTestManager()
	host := fakeClient(testHostID, "Hosty")
	room := NewRoom(testCallID, testHostID, host)
	host.setRoomID(testCallID)
	ada := fakeClient(guestID(1), "Ada")
	seatGuest(t, room, ada)
	waiting := fakeClient(guestID(2), "Wale")
	room.joinGuest(waiting)
	waiting.setRoomID(testCallID)
	m.rooms[testCallID] = room

	m.leaveRoom(host, testCallID)

	if _, ok := m.getRoom(testCallID); ok {
		t.Error("room should be deleted after host leaves")
	}
	for _, c := range []*Client{host, ada, waiting} {
		payload, ok := findEvent(drainEvents(c), EventTypeCallTerminated)
		if !ok {
			t.Fatalf("client %s did not receive call_terminated", c.id)
		}
		var terminated CallTerminatedPayload
		if err := json.Unmarshal(payload, &terminated); err != nil {
			t.Fatal(err)
		}
		if terminated.CallID != testCallID || terminated.HostID != testHostID {
			t.Errorf("call_terminated = %+v", terminated)
		}
		if c.getRoomID() != "" {
			t.Errorf("client %s roomID = %q, want cleared", c.id, c.getRoomID())
		}
	}
}
