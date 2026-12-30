package ws

import (
	"errors"
	"sync"
)

var (
	errRoomFull        = errors.New("room is full")
	errNotWaiting      = errors.New("participant not in waiting room")
	errNotParticipant  = errors.New("not a participant in this room")
	errTargetNotInRoom = errors.New("target not in room")
)

// participantEntry is one person's seat in a room: the live socket plus the
// roster state (name, media flags) that survives a reconnect.
type participantEntry struct {
	client          *Client
	name            string
	isMuted         bool
	isVideoOff      bool
	isScreenSharing bool
}

// Room is one live call. All fields are guarded by mu; methods snapshot what
// they need under the lock and callers send events after it is released, so
// a slow client can never stall the room.
type Room struct {
	ID         string
	HostID     string
	HostClient *Client

	mu           sync.Mutex
	participants map[string]*participantEntry
	order        []string // participant ids in join order, host first
	waiting      map[string]*Client
}

// NewRoom creates a room with the host already seated as first participant.
func NewRoom(id, hostID string, hostClient *Client) *Room {
	r := &Room{
		ID:           id,
		HostID:       hostID,
		HostClient:   hostClient,
		participants: make(map[string]*participantEntry),
		waiting:      make(map[string]*Client),
	}
	r.participants[hostID] = &participantEntry{client: hostClient, name: hostClient.getName()}
	r.order = append(r.order, hostID)
	return r
}

func (r *Room) detailLocked(id string, e *participantEntry) ParticipantDetail {
	return ParticipantDetail{
		ID:              id,
		Name:            e.name,
		IsHost:          id == r.HostID,
		IsMuted:         e.isMuted,
		IsVideoOff:      e.isVideoOff,
		IsScreenSharing: e.isScreenSharing,
	}
}

// rosterLocked returns participant ids and details in join order.
// Callers must hold r.mu. Slices are always non-nil so they marshal as [].
func (r *Room) rosterLocked() ([]string, []ParticipantDetail) {
	ids := make([]string, 0, len(r.order))
	details := make([]ParticipantDetail, 0, len(r.order))
	for _, id := range r.order {
		e, ok := r.participants[id]
		if !ok {
			continue
		}
		ids = append(ids, id)
		details = append(details, r.detailLocked(id, e))
	}
	return ids, details
}

// roster returns the current participant ids and details in join order.
func (r *Room) roster() ([]string, []ParticipantDetail) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rosterLocked()
}

func (r *Room) participantClientsLocked(excludeID string) []*Client {
	clients := make([]*Client, 0, len(r.order))
	for _, id := range r.order {
		if id == excludeID {
			continue
		}
		if e, ok := r.participants[id]; ok && e.client != nil {
			clients = append(clients, e.client)
		}
	}
	return clients
}

// participantClients snapshots the sockets of all participants, optionally
// excluding one id ("" excludes nobody).
func (r *Room) participantClients(excludeID string) []*Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.participantClientsLocked(excludeID)
}

func (r *Room) isParticipant(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.participants[id]
	return ok
}

func (r *Room) isFull() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.participants) >= MaxParticipants
}

func (r *Room) hostClient() *Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.HostClient
}

// isCurrentHostSocket reports whether c is the socket currently seated as
// host. A stale duplicate login for the host must not tear the room down
// when it disconnects after the host rejoined on a newer socket.
func (r *Room) isCurrentHostSocket(c *Client) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.HostClient == c {
		return true
	}
	if e, ok := r.participants[r.HostID]; ok && e.client == c {
		return true
	}
	return false
}

// upsertHost seats (or re-seats, on reconnect) the host without touching the
// other participants or the waiting room, and returns the full roster.
func (r *Room) upsertHost(c *Client) ([]string, []ParticipantDetail) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.HostClient = c
	delete(r.waiting, c.id)
	if e, ok := r.participants[c.id]; ok {
		e.client = c
		e.name = c.getName()
	} else {
		r.participants[c.id] = &participantEntry{client: c, name: c.getName()}
		r.order = append([]string{c.id}, r.order...)
	}
	return r.rosterLocked()
}

// guestJoinStatus describes where a joining guest landed.
type guestJoinStatus int

const (
	guestAddedToWaiting guestJoinStatus = iota
	guestAlreadyWaiting
	guestAlreadyParticipant
)

// joinGuest places a guest in the waiting room, or recognises a reconnect:
// already a participant (socket pointer refreshed, roster returned) or
// already waiting (socket pointer refreshed, no duplicate host request).
func (r *Room) joinGuest(c *Client) (guestJoinStatus, []string, []ParticipantDetail) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.participants[c.id]; ok {
		e.client = c
		e.name = c.getName()
		ids, details := r.rosterLocked()
		return guestAlreadyParticipant, ids, details
	}
	if _, ok := r.waiting[c.id]; ok {
		r.waiting[c.id] = c
		return guestAlreadyWaiting, nil, nil
	}
	r.waiting[c.id] = c
	return guestAddedToWaiting, nil, nil
}

func (r *Room) waitingClient(id string) (*Client, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.waiting[id]
	return c, ok
}

// acceptWaiting atomically moves a waiting guest into the room, enforcing
// the capacity cap. It returns the clients who were already in the room
// (recipients of new_participant), the accepted client, its detail, and the
// roster after the move.
func (r *Room) acceptWaiting(id string) (existing []*Client, accepted *Client, detail ParticipantDetail, ids []string, details []ParticipantDetail, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	guest, ok := r.waiting[id]
	if !ok {
		return nil, nil, ParticipantDetail{}, nil, nil, errNotWaiting
	}
	if len(r.participants) >= MaxParticipants {
		return nil, nil, ParticipantDetail{}, nil, nil, errRoomFull
	}
	existing = r.participantClientsLocked("")
	delete(r.waiting, id)
	entry := &participantEntry{client: guest, name: guest.getName()}
	r.participants[id] = entry
	r.order = append(r.order, id)
	ids, details = r.rosterLocked()
	return existing, guest, r.detailLocked(id, entry), ids, details, nil
}

// declineWaiting removes a guest from the waiting room.
func (r *Room) declineWaiting(id string) (*Client, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.waiting[id]
	if ok {
		delete(r.waiting, id)
	}
	return c, ok
}

// removeClient removes c from the room, but only if the seat still points at
// this exact socket; a stale duplicate socket must not evict its newer
// replacement. Returns whether a participant seat was removed, the remaining
// roster, and the remaining participant sockets.
func (r *Room) removeClient(c *Client) (removedParticipant bool, ids []string, details []ParticipantDetail, remaining []*Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if waiting, ok := r.waiting[c.id]; ok && waiting == c {
		delete(r.waiting, c.id)
	}
	e, ok := r.participants[c.id]
	if !ok || e.client != c {
		ids, details = r.rosterLocked()
		return false, ids, details, nil
	}
	delete(r.participants, c.id)
	for i, id := range r.order {
		if id == c.id {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	ids, details = r.rosterLocked()
	return true, ids, details, r.participantClientsLocked("")
}

// teardown empties the room and returns every socket that was in it —
// participants and waiting room, deduplicated — so the caller can notify
// them and clear their room assignment.
func (r *Room) teardown() []*Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := make(map[*Client]bool)
	clients := make([]*Client, 0, len(r.participants)+len(r.waiting))
	for _, id := range r.order {
		if e, ok := r.participants[id]; ok && e.client != nil && !seen[e.client] {
			seen[e.client] = true
			clients = append(clients, e.client)
		}
	}
	for _, c := range r.waiting {
		if c != nil && !seen[c] {
			seen[c] = true
			clients = append(clients, c)
		}
	}
	r.participants = make(map[string]*participantEntry)
	r.order = nil
	r.waiting = make(map[string]*Client)
	r.HostClient = nil
	return clients
}

// setMediaState updates a participant's stored media flags and returns their
// updated detail plus every participant socket (sender included).
func (r *Room) setMediaState(id string, muted, videoOff, screenSharing bool) (ParticipantDetail, []*Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.participants[id]
	if !ok {
		return ParticipantDetail{}, nil, errNotParticipant
	}
	e.isMuted = muted
	e.isVideoOff = videoOff
	e.isScreenSharing = screenSharing
	return r.detailLocked(id, e), r.participantClientsLocked(""), nil
}

// signalTarget validates that both sender and target are participants and
// returns the target socket.
func (r *Room) signalTarget(senderID, targetID string) (*Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.participants[senderID]; !ok {
		return nil, errNotParticipant
	}
	e, ok := r.participants[targetID]
	if !ok || e.client == nil {
		return nil, errTargetNotInRoom
	}
	return e.client, nil
}

// initiatorInfo returns the other participants a requester should offer to,
// plus the full roster details. The requester must be a participant.
func (r *Room) initiatorInfo(requesterID string) (others []string, details []ParticipantDetail, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.participants[requesterID]; !ok {
		return nil, nil, errNotParticipant
	}
	ids, details := r.rosterLocked()
	others = make([]string, 0, len(ids))
	for _, id := range ids {
		if id != requesterID {
			others = append(others, id)
		}
	}
	return others, details, nil
}
