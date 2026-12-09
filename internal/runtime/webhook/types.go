package webhook

import (
	"context"
	"time"
)

const (
	// EventMsgNotify reports committed durable messages.
	EventMsgNotify = "msg.notify"
	// EventMsgOffline reports offline recipients for one committed message chunk.
	EventMsgOffline = "msg.offline"
	// EventUserOnlineStatus reports online/offline route status strings.
	EventUserOnlineStatus = "user.onlinestatus"
	// EventUserSessionStatus reports opt-in structured JSON session online/offline events with disconnect reasons.
	EventUserSessionStatus = "user.session.status"
	// EventAgentLoopLimit reports opt-in rate-limited AgentGroup (12) / Thread (t1/12/...) anti-loop soft-freeze alerts.
	EventAgentLoopLimit = "agent.loop_limit"
)

// Message is the event-neutral committed message shape accepted by the webhook runtime.
type Message struct {
	// MessageID is the globally unique durable message identifier.
	MessageID uint64
	// MessageSeq is the channel-local sequence assigned to the committed message.
	MessageSeq uint64
	// ChannelID identifies the channel that produced the committed message.
	ChannelID string
	// ChannelType is the WuKong channel type for ChannelID.
	ChannelType uint8
	// Setting carries legacy message setting bits when available from the append path.
	Setting uint8
	// Topic is the optional legacy message topic.
	Topic string
	// Expire is the legacy message expiration value.
	Expire uint32
	// SourceID is the node-local source identifier used by offline notifications.
	SourceID uint64
	// FromUID is the sender user ID.
	FromUID string
	// ClientMsgNo is the client idempotency key associated with the send request.
	ClientMsgNo string
	// ServerTimestampMS is the server timestamp in Unix milliseconds.
	ServerTimestampMS int64
	// Payload is the committed message payload.
	Payload []byte
	// RedDot carries the client red-dot flag.
	RedDot bool
	// SyncOnce carries the client sync-once flag.
	SyncOnce bool
}

// OfflineMessage carries one committed message plus one bounded recipient UID chunk.
type OfflineMessage struct {
	// Message is the committed message being reported offline.
	Message Message
	// ToUIDs is one bounded recipient UID batch for the offline message.
	ToUIDs []string
}

// OnlineStatus records one legacy-compatible user online status string.
type OnlineStatus struct {
	// Value is the preformatted legacy online-status string.
	Value string
}

// SessionStatus records one structured session online/offline transition for opt-in delivery.
type SessionStatus struct {
	// UID is the authenticated user ID whose local session transitioned.
	UID string
	// DeviceFlag is the protocol device category for the session.
	DeviceFlag uint8
	// DeviceID is the client device identifier for the session.
	DeviceID string
	// SessionID is the owner-local gateway session identifier.
	SessionID uint64
	// NodeID is the cluster node ID that owned the session.
	NodeID uint64
	// Online reports whether the session came online (true) or went offline (false).
	Online bool
	// DeviceOnlineCount is the remaining active local session count for (UID, DeviceFlag) on NodeID.
	DeviceOnlineCount int
	// TotalOnlineCount is the remaining active local session count for UID on NodeID.
	TotalOnlineCount int
	// CloseReason is the bounded low-cardinality disconnect category when Online is false.
	CloseReason string
	// ReasonCode carries the protocol DISCONNECT reason code when CloseReason is kicked.
	ReasonCode uint8
	// Reason carries optional kick or conflict detail text when present.
	Reason string
	// TimestampMS is the owner-local Unix timestamp in milliseconds when the transition was observed.
	TimestampMS int64
}

// AgentLoopLimit records one opt-in soft-freeze alert emitted by an AgentGroup (12) or Thread (t1/12/...) anti-loop guard.
type AgentLoopLimit struct {
	// ChannelID is the frozen channel or thread identifier.
	ChannelID string
	// ChannelType is 12 (AgentGroup) or 13 (Thread).
	ChannelType uint8
	// ParentChannelID is the enclosing AgentGroup (12) channel identifier.
	ParentChannelID string
	// ParentChannelType is 12.
	ParentChannelType uint8
	// FromUID is the rejected agent UID.
	FromUID string
	// ConsecutiveAgentTurns is the current frozen consecutive agent turn counter.
	ConsecutiveAgentTurns uint16
	// EffectiveHop is the effective causal hop depth that tripped the guard.
	EffectiveHop uint16
	// MaxConsecutiveAgentTurns is the channel policy consecutive-turn ceiling.
	MaxConsecutiveAgentTurns uint16
	// MaxHopDepth is the channel policy hop-depth ceiling.
	MaxHopDepth uint16
	// TraceID is the optional caller trace identifier.
	TraceID string
	// OccurredAtMS is the Unix millisecond timestamp when rejection occurred.
	OccurredAtMS int64
}

// SendRequest is one encoded webhook request.
type SendRequest struct {
	// Event is the webhook event name sent as the event query parameter.
	Event string
	// Body is the already encoded JSON request body.
	Body []byte
}

// Sender delivers one encoded webhook request to an external endpoint.
type Sender interface {
	Send(context.Context, SendRequest) error
}

// Observer receives low-cardinality webhook runtime observations.
type Observer interface {
	ObserveWebhook(Observation)
}

// Observation describes one webhook admission, send, retry, or drop event.
type Observation struct {
	// Queue identifies the runtime queue that produced the observation.
	Queue string
	// Event is the webhook event name.
	Event string
	// Result is a bounded outcome label.
	Result string
	// Items reports the number of logical items in this observation.
	Items int
	// QueueDepth is the queue depth observed after the operation.
	QueueDepth int
	// QueueSize is the configured queue capacity.
	QueueSize int
	// Attempt is the one-based send attempt number when applicable.
	Attempt int
	// Duration is the measured send or admission duration when applicable.
	Duration time.Duration
	// Err carries the original error for logs while metrics use Result.
	Err error
}
