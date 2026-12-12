package machine

import (
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// TaskKind identifies side effects requested by the pure channel state machine.
type TaskKind uint8

const (
	TaskKindStoreAppend TaskKind = iota + 1
	TaskKindStoreReadLog
	TaskKindStoreApply
	TaskKindRPCPull
	TaskKindRPCAck
)

// Task is a pure description of work the reactor should run elsewhere.
type Task struct {
	Kind        TaskKind
	Fence       ch.Fence
	StoreAppend *StoreAppendTask
	ReadLog     *ReadLogTask
	StoreApply  *StoreApplyTask
	Ack         *AckTask
}

// StoreAppendTask asks a worker to durably append leader records.
type StoreAppendTask struct {
	Records []ch.Record
	// ServerAllocatedMessageIDs permits storage to skip only duplicate message-ID reads.
	ServerAllocatedMessageIDs bool
}

// ReadLogTask asks a worker to read raw records for replication.
type ReadLogTask struct {
	FromOffset uint64
	MaxOffset  uint64
	MaxBytes   int
}

// StoreApplyTask asks a worker to apply records on a follower.
type StoreApplyTask struct {
	Records  []ch.Record
	LeaderHW uint64
}

// AckTask asks transport to report follower progress to a leader.
type AckTask struct {
	Follower    ch.NodeID
	MatchOffset uint64
}

// ReplyKind identifies a synchronous caller reply produced by the machine.
type ReplyKind uint8

const (
	ReplyKindAppend ReplyKind = iota + 1
)

// Reply completes a waiting caller future.
type Reply struct {
	Kind        ReplyKind
	OpID        ch.OpID
	Err         error
	Append      ch.AppendBatchItemResult
	AppendItems []ch.AppendBatchItemResult
}

// SignalKind identifies non-blocking notifications requested by the machine.
type SignalKind uint8

const (
	SignalKindReplicate SignalKind = iota + 1
)

// Signal requests follow-up scheduling after a state transition.
type Signal struct {
	Kind SignalKind
}

// Decision is the output of one pure state-machine transition.
type Decision struct {
	Err     error
	Tasks   []Task
	Replies []Reply
	Signals []Signal
}

// ReplicaProgress tracks how far a replica has copied this channel log.
type ReplicaProgress struct {
	Match uint64
}

// AppendBatchWaiter describes one client append request inside a durable batch.
type AppendBatchWaiter struct {
	// OpID identifies the client append request that will receive a reply.
	OpID ch.OpID
	// CommitMode controls whether this waiter completes after local or quorum commit.
	CommitMode ch.CommitMode
	// OmitResultPayload skips payload cloning in successful append replies.
	OmitResultPayload bool
	// Records are the client records contributed by this waiter.
	Records []ch.Record
	// PayloadsImmutable promises that Records payload buffers have an owner that
	// will never mutate them, so state-machine record copies may share the bytes.
	PayloadsImmutable bool
	// ServerAllocatedMessageIDs proves every record ID in this waiter came from the server allocator.
	ServerAllocatedMessageIDs bool
}

// AppendBatchCommand asks the leader to append multiple client requests as one durable batch.
type AppendBatchCommand struct {
	// BatchOpID fences the durable store append for the whole batch.
	BatchOpID ch.OpID
	// Waiters preserves client request order inside the durable batch.
	Waiters []AppendBatchWaiter
}

// AppendWaiter tracks one append request waiting for local or quorum commit.
type AppendWaiter struct {
	OpID              ch.OpID
	Target            uint64
	CommitMode        ch.CommitMode
	OmitResultPayload bool
	Records           []ch.Record
}

// AppendOp is the currently durable in-flight append batch for one channel.
type AppendOp struct {
	// OpID is the batch operation id copied into the store append fence.
	OpID ch.OpID
	// Records is the flattened durable record order for all waiters.
	Records []ch.Record
	// WaiterOpIDs preserves deterministic reply order for the batch.
	WaiterOpIDs []ch.OpID
	// WaiterRecordCounts preserves flattened record segment sizes even if a waiter is canceled while storage is in flight.
	WaiterRecordCounts []int
	// Inline backing arrays avoid two slice allocations on the single-waiter fast path.
	inlineWaiterOpID        [1]ch.OpID
	inlineWaiterRecordCount [1]int
}

// ChannelState is the single-writer aggregate for one channel.
type ChannelState struct {
	Key         ch.ChannelKey
	LocalNode   ch.NodeID
	Generation  uint64
	ID          ch.ChannelID
	Epoch       uint64
	LeaderEpoch uint64
	Role        ch.Role
	Status      ch.Status
	Leader      ch.NodeID
	Replicas    []ch.NodeID
	ISR         []ch.NodeID
	MinISR      int
	// LeaseUntil is the authoritative leader lease deadline for this metadata fence.
	LeaseUntil   time.Time
	LEO          uint64
	HW           uint64
	CheckpointHW uint64
	// RetentionThroughSeq is the authoritative logical compaction boundary.
	RetentionThroughSeq uint64
	// WriteFence is the durable control-plane write fence applied to this channel.
	WriteFence ch.WriteFence
	// LocalRetentionThroughSeq is the local store-adopted logical boundary.
	LocalRetentionThroughSeq uint64
	// PhysicalRetentionThroughSeq is the highest locally deleted message sequence.
	PhysicalRetentionThroughSeq uint64
	CommitReady                 bool
	Progress                    map[ch.NodeID]ReplicaProgress

	PendingAppends map[ch.OpID]*AppendWaiter
	// PendingAppendOrder preserves proposal order for append waiters that may complete after later quorum ACKs.
	PendingAppendOrder       []ch.OpID
	inlinePendingAppendOrder [2]ch.OpID
	// InflightAppend is the durable append batch currently waiting for a fenced store result.
	InflightAppend *AppendOp
}

// NewChannelState creates an empty local state owned by one reactor.
func NewChannelState(key ch.ChannelKey, local ch.NodeID, generation uint64) *ChannelState {
	s := &ChannelState{
		Key:            key,
		LocalNode:      local,
		Generation:     generation,
		Progress:       make(map[ch.NodeID]ReplicaProgress),
		PendingAppends: make(map[ch.OpID]*AppendWaiter),
	}
	s.PendingAppendOrder = s.inlinePendingAppendOrder[:0]
	return s
}

func copyNodeIDs(in []ch.NodeID) []ch.NodeID {
	if len(in) == 0 {
		return nil
	}
	out := make([]ch.NodeID, len(in))
	copy(out, in)
	return out
}

func copyNodeIDPair(a, b []ch.NodeID) ([]ch.NodeID, []ch.NodeID) {
	if len(a) == 0 {
		return nil, copyNodeIDs(b)
	}
	if len(b) == 0 {
		return copyNodeIDs(a), nil
	}
	buf := make([]ch.NodeID, len(a)+len(b))
	copy(buf, a)
	copy(buf[len(a):], b)
	return buf[:len(a):len(a)], buf[len(a):]
}
