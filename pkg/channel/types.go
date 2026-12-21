package channel

import (
	"context"
	"strconv"
	"time"
)

// NodeID identifies a node in the channel replica set.
type NodeID uint64

// ChannelKey is the stable runtime key used for reactor routing.
type ChannelKey string

// ChannelID is the client-visible channel identity.
type ChannelID struct {
	// ID is the channel identifier without the type suffix.
	ID string
	// Type is the channel category used by the protocol layer.
	Type uint8
}

// Status is the authoritative channel lifecycle state.
type Status uint8

const (
	StatusCreating Status = iota + 1
	StatusActive
	StatusDeleting
	StatusDeleted
)

// Role is the local replica role for a channel.
type Role uint8

const (
	RoleFollower Role = iota + 1
	RoleLeader
)

// CommitMode controls when append calls complete.
type CommitMode uint8

const (
	// CommitModeQuorum waits for the leader HW to cover the appended records.
	CommitModeQuorum CommitMode = iota + 1
	// CommitModeLocal completes after local durable append.
	CommitModeLocal
)

// WriteFenceReason identifies the control-plane operation that is blocking new writes.
type WriteFenceReason uint8

const (
	WriteFenceReasonUnknown WriteFenceReason = iota
	WriteFenceReasonLeaderTransfer
	WriteFenceReasonReplicaReplace
	WriteFenceReasonFailover
)

// WriteFence is durable control-plane metadata that prevents new leader appends.
type WriteFence struct {
	Token   string
	Version uint64
	Reason  WriteFenceReason
	Until   time.Time
}

// Set reports whether the authoritative metadata currently fences writes.
func (f WriteFence) Set() bool {
	return f.Token != "" && f.Version != 0
}

// AppendAdmissionRequest describes a leader append admission decision.
type AppendAdmissionRequest struct {
	// ChannelID is the client-visible channel identity.
	ChannelID ChannelID
	// ChannelKey is the stable runtime key used for reactor routing.
	ChannelKey ChannelKey
	// Epoch is the current channel membership epoch.
	Epoch uint64
	// LeaderEpoch is the current leader epoch within the channel epoch.
	LeaderEpoch uint64
	// Leader is the authoritative channel leader node.
	Leader NodeID
}

// AppendAdmissionGuard can fail closed before a leader append enters the reactor.
type AppendAdmissionGuard interface {
	AllowChannelAppend(context.Context, AppendAdmissionRequest) error
}

// AppendAdmissionGuardFunc adapts a function to AppendAdmissionGuard.
type AppendAdmissionGuardFunc func(context.Context, AppendAdmissionRequest) error

// AllowChannelAppend calls fn for the append admission decision.
func (fn AppendAdmissionGuardFunc) AllowChannelAppend(ctx context.Context, req AppendAdmissionRequest) error {
	if fn == nil {
		return ErrNotReady
	}
	return fn(ctx, req)
}

// Meta is the authoritative control-plane projection for a channel.
type Meta struct {
	// Key is the channel runtime key. If empty, service may derive it from ID.
	Key ChannelKey
	// ID is the client-visible channel identity.
	ID ChannelID
	// Epoch fences channel membership changes.
	Epoch uint64
	// LeaderEpoch fences leader changes within an epoch.
	LeaderEpoch uint64
	// RouteGeneration is the authoritative version of the complete routing record.
	// The reactor also uses it as the durable-quorum fence version; the pure
	// Channel state machine does not own this routing record.
	RouteGeneration uint64
	// Leader is the authoritative leader node.
	Leader NodeID
	// Replicas are nodes that should receive channel log data.
	Replicas []NodeID
	// ISR are replicas that participate in HW quorum calculation.
	ISR []NodeID
	// MinISR is the quorum size used for commit.
	MinISR int
	// LeaseUntil is reserved for later leader lease enforcement.
	LeaseUntil time.Time
	// RetentionThroughSeq is the highest sequence hidden by authoritative compaction.
	RetentionThroughSeq uint64
	// WriteFence blocks new leader appends while control-plane migration is active.
	WriteFence WriteFence
	// Status controls local serving behavior.
	Status Status
}

// PayloadLease is an optional ref-counted lease on an immutable pooled Payload
// byte slice. Leaving it nil preserves standard GC ownership.
type PayloadLease interface {
	RetainPayload() bool
	ReleasePayload()
}

// Message is the v0 client-visible message model.
type Message struct {
	// Version and UpdatedAtMS describe a transient latest-content read; they are not append or replication fields.
	Version     uint64
	UpdatedAtMS int64
	MessageID   uint64
	MessageSeq  uint64
	ChannelID   string
	ChannelType uint8
	// Setting carries legacy message setting bits needed by compatible readers.
	// Expire is the original message lifetime in seconds; zero disables expiry.
	Expire      uint32
	Setting     uint8
	FromUID     string
	ClientMsgNo string
	// ServerTimestampMS is the server append timestamp in Unix milliseconds.
	ServerTimestampMS int64
	// TraceID correlates diagnostics events for this transient append message.
	TraceID string
	// ChannelKey is the diagnostics-safe channel identifier for this transient append message.
	ChannelKey string
	// SyncOnce marks one-shot command-sync messages in the durable channel log.
	SyncOnce bool
	// RedDot preserves the protocol unread-badge flag through storage and replication.
	RedDot  bool
	Payload []byte
	// PayloadLease optionally pins a pooled Payload backing slab across
	// asynchronous quorum and trailing-follower writes.
	PayloadLease PayloadLease
	// PublicationMetadata is optional bounded immutable publication content.
	PublicationMetadata []byte
}

// OpID identifies an asynchronous operation inside one channel generation.
type OpID uint64

// Fence is copied into async tasks and results to reject stale completions.
type Fence struct {
	ChannelKey  ChannelKey
	Generation  uint64
	Epoch       uint64
	LeaderEpoch uint64
	OpID        OpID
}

// Record is the durable log representation replicated between nodes.
type Record struct {
	// ID is the message id carried by this log entry.
	ID uint64
	// Index is the 1-based channel log offset and client message sequence.
	Index uint64
	// Epoch is the channel epoch that produced this entry.
	Epoch uint64
	// Setting carries legacy message setting bits for durable compatibility.
	Setting uint8
	// Expire preserves the message lifetime in seconds through durable recovery.
	Expire uint32
	// FromUID is the sender user id preserved for conversation display.
	FromUID string
	// ClientMsgNo is the client idempotency key preserved for conversation display.
	ClientMsgNo string
	// ServerTimestampMS is the server append timestamp in Unix milliseconds.
	ServerTimestampMS int64
	// SyncOnce marks one-shot command-sync records in the durable channel log.
	SyncOnce bool
	// RedDot preserves the protocol unread-badge flag through storage and replication.
	RedDot bool
	// Payload is the encoded message body in v0 memory and store adapters.
	Payload []byte
	// PayloadLease optionally pins a pooled Payload backing slab until quorum
	// and trailing-follower replication complete.
	PayloadLease PayloadLease
	// PublicationMetadata follows Payload through every replica and recovery copy.
	PublicationMetadata []byte
	// SizeBytes counts Payload plus PublicationMetadata for batching/read budgets.
	SizeBytes int
}

// Checkpoint records the durable committed frontier.
type Checkpoint struct {
	HW uint64
}

// AppendRequest appends one message to a channel.
type AppendRequest struct {
	ChannelID            ChannelID
	Message              Message
	CommitMode           CommitMode
	ExpectedChannelEpoch uint64
	ExpectedLeaderEpoch  uint64
	// ExpectedRouteGeneration binds optional preparation to exact durable authority.
	// Nonzero requires both epochs and quorum commit; zero preserves ordinary append.
	ExpectedRouteGeneration uint64
}

// AppendResult is the committed result for one append.
type AppendResult struct {
	MessageID  uint64
	MessageSeq uint64
	Message    Message
}

// AppendBatchRequest appends messages to one channel in request order.
type AppendBatchRequest struct {
	ChannelID ChannelID
	Messages  []Message
	// PayloadsImmutable lets an adapter transfer payload buffers that it owns and
	// promises never to mutate. False keeps the public borrowed-buffer behavior
	// and makes the Channel runtime clone content at admission. This promise
	// includes both payload and publication metadata buffers.
	PayloadsImmutable bool

	// TraceID correlates diagnostics events for this append batch.
	TraceID string
	// ChannelKey is the diagnostics-safe channel identifier for this append batch.
	ChannelKey string
	// Attempt is the one-based append attempt associated with diagnostics metadata.
	Attempt int

	CommitMode           CommitMode
	ExpectedChannelEpoch uint64
	ExpectedLeaderEpoch  uint64
	// ExpectedRouteGeneration has the same exact-authority contract as AppendRequest.
	ExpectedRouteGeneration uint64
	OmitResultPayload       bool
	// ServerAllocatedMessageIDs proves all message IDs came from a node-scoped globally unique allocator.
	// Stores may skip only the existing-message-ID lookup when this is true.
	ServerAllocatedMessageIDs bool
}

// AppendBatchResult aligns per-message append results with the request order.
type AppendBatchResult struct {
	Items []AppendBatchItemResult
}

// AppendBatchItemResult is one result inside an append batch.
type AppendBatchItemResult struct {
	MessageID  uint64
	MessageSeq uint64
	Message    Message
	Err        error
}

var smallChannelTypePrefixes = [...]string{
	"0:", "1:", "2:", "3:", "4:", "5:", "6:", "7:",
	"8:", "9:", "10:", "11:", "12:", "13:", "14:", "15:",
	"16:", "17:", "18:", "19:", "20:", "21:", "22:", "23:",
	"24:", "25:", "26:", "27:", "28:", "29:", "30:", "31:",
}

// ChannelKeyForID derives the default reactor key for a channel id.
func ChannelKeyForID(id ChannelID) ChannelKey {
	if int(id.Type) < len(smallChannelTypePrefixes) {
		return ChannelKey(smallChannelTypePrefixes[id.Type] + id.ID)
	}
	return ChannelKey(strconv.Itoa(int(id.Type)) + ":" + id.ID)
}
