package ws

import "encoding/json"

// MaxParticipants is the hard cap on a mesh room, host included. In a full
// mesh every participant uploads their media to every other participant, so
// upload bandwidth grows linearly with room size; 8 keeps that survivable on
// typical home connections.
const MaxParticipants = 8

// Client -> server event types.
const (
	EventTypeJoinRoom           = "join_room"
	EventTypeLeaveRoom          = "leave_room"
	EventTypeOffer              = "offer"
	EventTypeAnswer             = "answer"
	EventTypeICECandidate       = "ice_candidate"
	EventTypeAcceptParticipant  = "accept_participant"
	EventTypeDeclineParticipant = "decline_participant"
	EventTypeGetInitiator       = "get_initiator"
	EventTypeSendEmoji          = "send_emoji"
	EventTypeSendChatMessage    = "send_chat_message"
	EventTypeMediaState         = "media_state"
)

// Server -> client event types.
const (
	EventTypeHostJoinedRoom        = "host_joined_room"
	EventTypeWaitingRoom           = "waiting_room"
	EventTypeNewParticipantRequest = "new_participant_request"
	EventTypeAcceptedIntoRoom      = "accepted_into_room"
	EventTypeDeclinedFromRoom      = "declined_from_room"
	EventTypeNewParticipant        = "new_participant"
	EventTypeParticipantLeft       = "participant_left"
	EventTypeCallTerminated        = "call_terminated"
	EventTypeLeftRoom              = "left_room"
	EventTypeInitiatorRes          = "initiator_res"
	EventTypeMediaStateChanged     = "media_state_changed"
	EventTypeChatMessageReceived   = "chat_message_received"
	EventTypeEmojiReceived         = "emoji_received"
	EventTypeError                 = "error"
)

// ParticipantDetail is the roster entry sent to clients for every person in
// a room. Field names are part of the frontend contract; do not rename.
type ParticipantDetail struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	IsHost          bool   `json:"is_host"`
	IsMuted         bool   `json:"is_muted"`
	IsVideoOff      bool   `json:"is_video_off"`
	IsScreenSharing bool   `json:"is_screen_sharing"`
}

// --- Inbound payloads (client -> server) ---

type JoinRoomPayload struct {
	CallID   string `json:"call_id"`
	CallLink string `json:"call_link"`
}

// AcceptParticipantPayload is used for both accept_participant and
// decline_participant.
type AcceptParticipantPayload struct {
	CallID        string `json:"call_id"`
	ParticipantID string `json:"participant_id"`
}

type LeaveRoomPayload struct {
	CallID        string `json:"call_id"`
	ParticipantID string `json:"participant_id"`
}

type SignalPayload struct {
	CallID   string          `json:"call_id"`
	TargetID string          `json:"target_id"`
	Data     json.RawMessage `json:"data"`
}

// GetInitiatorPayload: ParticipantID is accepted for backward compatibility
// but ignored; the requester is always the authenticated client.
type GetInitiatorPayload struct {
	CallID        string `json:"call_id"`
	ParticipantID string `json:"participant_id"`
}

// SendEmojiPayload: ParticipantID is ignored; sender identity always comes
// from the authenticated client.
type SendEmojiPayload struct {
	CallID        string `json:"call_id"`
	ParticipantID string `json:"participant_id"`
	Emoji         string `json:"emoji"`
}

// SendChatMessagePayload: ParticipantID is ignored for the same reason.
type SendChatMessagePayload struct {
	CallID        string `json:"call_id"`
	ParticipantID string `json:"participant_id"`
	Message       string `json:"message"`
}

type MediaStatePayload struct {
	CallID          string `json:"call_id"`
	IsMuted         bool   `json:"is_muted"`
	IsVideoOff      bool   `json:"is_video_off"`
	IsScreenSharing bool   `json:"is_screen_sharing"`
}

// --- Outbound payloads (server -> client) ---

type HostJoinedRoomPayload struct {
	Message            string              `json:"message"`
	CallID             string              `json:"call_id"`
	HostID             string              `json:"host_id"`
	Participants       []string            `json:"participants"`
	ParticipantDetails []ParticipantDetail `json:"participant_details"`
	MaxParticipants    int                 `json:"max_participants"`
}

type AcceptedIntoRoomPayload struct {
	Message            string              `json:"message"`
	CallID             string              `json:"call_id"`
	ParticipantID      string              `json:"participant_id"`
	HostID             string              `json:"host_id"`
	Participants       []string            `json:"participants"`
	ParticipantDetails []ParticipantDetail `json:"participant_details"`
	MaxParticipants    int                 `json:"max_participants"`
}

type NewParticipantPayload struct {
	Message            string              `json:"message"`
	CallID             string              `json:"call_id"`
	NewParticipantID   string              `json:"new_participant_id"`
	Participant        ParticipantDetail   `json:"participant"`
	Participants       []string            `json:"participants"`
	ParticipantDetails []ParticipantDetail `json:"participant_details"`
}

type ParticipantLeftPayload struct {
	Message            string              `json:"message"`
	CallID             string              `json:"call_id"`
	ParticipantID      string              `json:"participant_id"`
	Participants       []string            `json:"participants"`
	ParticipantDetails []ParticipantDetail `json:"participant_details"`
}

type CallTerminatedPayload struct {
	Message string `json:"message"`
	CallID  string `json:"call_id"`
	HostID  string `json:"host_id"`
}

type MediaStateChangedPayload struct {
	CallID          string            `json:"call_id"`
	ParticipantID   string            `json:"participant_id"`
	IsMuted         bool              `json:"is_muted"`
	IsVideoOff      bool              `json:"is_video_off"`
	IsScreenSharing bool              `json:"is_screen_sharing"`
	Participant     ParticipantDetail `json:"participant"`
}

type InitiatorResPayload struct {
	CallID               string              `json:"call_id"`
	ExistingParticipants []string            `json:"existing_participants"`
	ParticipantDetails   []ParticipantDetail `json:"participant_details"`
}

type WaitingRoomPayload struct {
	Message string `json:"message"`
	CallID  string `json:"call_id"`
}

type NewParticipantRequestPayload struct {
	Message    string `json:"message"`
	CallID     string `json:"call_id"`
	ClientID   string `json:"client_id"`
	ClientName string `json:"client_name"`
}

type DeclinedFromRoomPayload struct {
	Message string `json:"message"`
	CallID  string `json:"call_id"`
}

type LeftRoomPayload struct {
	Message string `json:"message"`
	CallID  string `json:"call_id"`
}

type ErrorPayload struct {
	Message string `json:"message"`
	CallID  string `json:"call_id,omitempty"`
}

type SignalForwardPayload struct {
	CallID   string          `json:"call_id"`
	TargetID string          `json:"target_id"`
	SenderID string          `json:"sender_id"`
	Data     json.RawMessage `json:"data"`
}

type ChatMessageReceivedPayload struct {
	CallID     string `json:"call_id"`
	SenderID   string `json:"sender_id"`
	SenderName string `json:"sender_name"`
	Message    string `json:"message"`
	SentAt     string `json:"sent_at"`
}

type EmojiReceivedPayload struct {
	CallID     string `json:"call_id"`
	SenderID   string `json:"sender_id"`
	SenderName string `json:"sender_name"`
	Emoji      string `json:"emoji"`
}
