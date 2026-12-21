package multiraft

import (
	"context"
	"io"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
	"go.etcd.io/raft/v3/raftpb"
)

type SlotID uint64
type NodeID uint64

type Options struct {
	NodeID       NodeID
	TickInterval time.Duration
	Workers      int
	Transport    Transport
	Logger       wklog.Logger
	Raft         RaftOptions
	// Observer receives low-cardinality scheduler pressure observations.
	// The same observer can implement ApplyPipelineObserver for async apply queue observations.
	Observer SchedulerObserver
	// ReadBarrierTracing enables fixed local phase bookkeeping for sampled RPC
	// contexts. It is immutable for the Runtime lifetime; false keeps Ready
	// processing free of optional timing clocks, locks and registry scans.
	ReadBarrierTracing bool
	// Goroutines is the optional goroutine registry for lifecycle tracking.
	Goroutines *goroutine.Registry
}

// SchedulerObserver receives low-cardinality Slot scheduler pressure observations.
// Implementations are called synchronously from scheduler and worker paths and should be concurrency-safe and non-blocking.
type SchedulerObserver interface {
	SetSchedulerWorkers(workers int)
	SetSchedulerInflight(inflight int)
	SetSchedulerState(event SchedulerStateEvent)
	ObserveSchedulerAdmission(result string)
	ObserveSchedulerTask(task string, d time.Duration)
}

// ApplyPipelineObserver receives async apply pipeline observations.
// ObserveSlotApplyQueue reports enqueue-time queue depth, while ObserveSlotApplyTask reports task completion latency.
// Implementations should not expose slotID as a high-cardinality metrics label.
// Implementations are called from slot and apply worker paths and should be concurrency-safe and non-blocking.
type ApplyPipelineObserver interface {
	ObserveSlotApplyQueue(slotID SlotID, queueDepth int)
	ObserveSlotApplyTask(slotID SlotID, d time.Duration)
}

// ProposalObserver receives completed Slot proposal latency observations.
type ProposalObserver interface {
	ObserveSlotProposal(slotID SlotID, d time.Duration)
}

// LeaderChangeObserver receives observed Slot leader changes.
type LeaderChangeObserver interface {
	ObserveSlotLeaderChange(slotID SlotID, from, to NodeID)
}

// LeaderChangeCause identifies why a non-zero Slot leader changed.
type LeaderChangeCause string

const (
	// LeaderChangeCauseElection is used when a change cannot be matched to a planned transfer.
	LeaderChangeCauseElection LeaderChangeCause = "election"
	// LeaderChangeCausePlannedTransfer is used for changes matching an expected leadership transfer.
	LeaderChangeCausePlannedTransfer LeaderChangeCause = "planned_transfer"
)

// LeaderChangeCauseObserver receives observed Slot leader changes with cause metadata.
type LeaderChangeCauseObserver interface {
	ObserveSlotLeaderChangeWithCause(slotID SlotID, from, to NodeID, cause LeaderChangeCause)
}

// ApplyStateObserver receives committed/applied index snapshots for Slot Raft groups.
type ApplyStateObserver interface {
	SetSlotApplyState(slotID SlotID, commitIndex, appliedIndex uint64)
}

// ProposalClass identifies the admission priority of a Slot proposal.
type ProposalClass string

const (
	// ProposalClassForeground is the default class for user-facing metadata writes.
	ProposalClassForeground ProposalClass = "foreground"
	// ProposalClassBackground is used for retryable projection and maintenance writes.
	ProposalClassBackground ProposalClass = "background"
)

// ProposalAdmissionObserver receives low-cardinality proposal admission decisions.
type ProposalAdmissionObserver interface {
	ObserveSlotProposalAdmission(slotID SlotID, class ProposalClass, result string)
}

// SchedulerStateEvent reports aggregate Slot scheduler queue state.
type SchedulerStateEvent struct {
	// Depth is the number of runnable Slot IDs queued in the dispatch channel.
	Depth int
	// Capacity is the dispatch channel capacity.
	Capacity int
	// Pending is the number of Slot IDs waiting behind a full dispatch channel.
	Pending int
	// Queued is the number of Slot IDs marked queued.
	Queued int
	// Processing is the number of Slot IDs currently being processed.
	Processing int
	// Dirty is the number of processing Slot IDs marked for another pass.
	Dirty int
}

type RaftOptions struct {
	ElectionTick  int
	HeartbeatTick int
	PreVote       bool
	CheckQuorum   bool
	MaxSizePerMsg uint64
	MaxInflight   int
	// MaxQueuedRequests bounds inbound Raft messages buffered per Slot before
	// scheduler processing catches up. Zero uses a conservative default.
	MaxQueuedRequests int
	// MaxQueuedControls bounds locally submitted control actions per Slot,
	// including proposals and membership changes. Zero uses a conservative default.
	MaxQueuedControls int
	// MaxQueuedBackgroundControls bounds queued background proposals per Slot.
	// Zero uses a conservative default derived from MaxQueuedControls.
	MaxQueuedBackgroundControls int
	// MaxApplyingTasks bounds async apply tasks accepted per Slot. When the
	// limit is reached, the Slot applies the current Ready synchronously to
	// convert overload into backpressure instead of unbounded heap growth.
	MaxApplyingTasks int
	// LogCompaction controls local Slot Raft snapshot compaction.
	LogCompaction LogCompactionConfig
}

type SlotOptions struct {
	// ClusterID binds optional durable recovery proofs to this cluster. Empty
	// keeps compatibility adapters on their existing recovery protocol.
	ClusterID string
	// StartupRecovery permits bounded non-atomic snapshot installation only
	// while the caller fences all business readers/writers on the node. Default
	// false preserves atomic installation for live opens and maintenance reloads.
	StartupRecovery bool
	ID              SlotID
	Storage         Storage
	StateMachine    StateMachine
}

type BootstrapSlotRequest struct {
	Slot SlotOptions
	// Voters is the initial Raft voter set installed on every replica.
	Voters []NodeID
	// Campaign asks this local voter to campaign after the initial membership is durably applied.
	Campaign bool
}

type Envelope struct {
	SlotID  SlotID
	Message raftpb.Message
}

// Future exposes a caller-cancelable wait for the terminal result. Runtime
// dispatch closes the wait channel before invoking the completion observer, so
// Wait may return before that observer finishes.
type Future interface {
	Wait(ctx context.Context) (Result, error)
}

// FutureCompletionObserver receives the runtime-owned terminal result of an
// accepted proposal. Implementations must not block the Slot worker.
type FutureCompletionObserver interface {
	ObserveFutureCompletion(Result, error)
}

// CompletionFuture supports one bounded observer that follows the accepted
// proposal to terminal runtime resolution independently of caller cancellation.
type CompletionFuture interface {
	Future
	ObserveCompletion(FutureCompletionObserver) bool
}

type Result struct {
	Index uint64
	Term  uint64
	Data  []byte
}

type Status struct {
	SlotID   SlotID
	NodeID   NodeID
	LeaderID NodeID
	// CurrentVoters is the Raft voter set currently observed by this runtime.
	CurrentVoters []NodeID
	// CurrentLearners is the Raft learner set currently observed by this runtime.
	CurrentLearners []NodeID
	// ConfState is the full Raft membership state currently observed by this runtime.
	ConfState raftpb.ConfState
	// ConfigAppliedIndex is the latest applied Raft entry index that changed membership.
	ConfigAppliedIndex uint64
	// Progress is the leader's per-peer replication progress, keyed by node ID.
	Progress     map[NodeID]PeerProgress
	Term         uint64
	CommitIndex  uint64
	AppliedIndex uint64
	Role         Role
}

// PeerProgress exposes the replication state tracked by the current Slot leader.
type PeerProgress struct {
	// Match is the highest log index known to be replicated on the peer.
	Match uint64
	// Next is the next log index the leader will send to the peer.
	Next uint64
	// State is the Raft tracker state used for peer replication.
	State string
}

type Transport interface {
	Send(ctx context.Context, batch []Envelope) error
}

// ReadyMessagePayloadOwner marks transports that consume or encode Ready
// message payload bytes before Send returns.
type ReadyMessagePayloadOwner interface {
	// OwnsReadyMessagePayloads reports whether Send synchronously owns payload bytes.
	OwnsReadyMessagePayloads() bool
}

type Storage interface {
	InitialState(ctx context.Context) (BootstrapState, error)
	Entries(ctx context.Context, lo, hi, maxSize uint64) ([]raftpb.Entry, error)
	Term(ctx context.Context, index uint64) (uint64, error)
	FirstIndex(ctx context.Context) (uint64, error)
	LastIndex(ctx context.Context) (uint64, error)
	Snapshot(ctx context.Context) (raftpb.Snapshot, error)

	Save(ctx context.Context, st PersistentState) error
	MarkApplied(ctx context.Context, index uint64) error
}

// ExternalSnapshotStorage supports controlled replacement of a recovery
// snapshot at the exact already-applied index. Maintenance restore uses this
// after replacing FSM state outside the proposal path. Ordinary Save must keep
// rejecting a different same-index snapshot.
type ExternalSnapshotStorage interface {
	ReplaceSnapshot(context.Context, raftpb.Snapshot) error
}

// LogRangeSizer estimates retained bytes for a half-open Raft entry interval.
// Implementations may conservatively include overlapping storage blocks.
type LogRangeSizer interface {
	LogRangeBytes(context.Context, uint64, uint64) (uint64, error)
}

// ConfigAppliedIndexStorage persists the latest applied Raft membership entry index.
// Storage implementations that compact applied log entries should implement this
// so Status.ConfigAppliedIndex can be restored after the original entry is gone.
type ConfigAppliedIndexStorage interface {
	MarkConfigApplied(ctx context.Context, index uint64) error
}

// AtomicSnapshotAppliedStorage optionally mirrors a monotonic applied watermark
// in the same durable write batch as local compaction snapshot publication,
// eliminating an extra synchronous MarkApplied write and keeping external chunk
// staging off the per-scope mutation lock.
type AtomicSnapshotAppliedStorage interface {
	SaveSnapshotWithApplied(ctx context.Context, snapshot raftpb.Snapshot, appliedIndex uint64) error
}

// NonRetainingSnapshotStorage marks durable Storage implementations that
// synchronously persist snapshot payload bytes and never retain references
// to Snapshot.Data after Save or SaveSnapshotWithApplied returns.
type NonRetainingSnapshotStorage interface {
	DoesNotRetainSnapshotData() bool
}

type BootstrapState struct {
	HardState raftpb.HardState
	ConfState raftpb.ConfState
	// AppliedIndex is the latest entry durably applied to the state machine.
	AppliedIndex uint64
	// ConfigAppliedIndex is the latest applied Raft entry index that changed membership.
	ConfigAppliedIndex uint64
}

type PersistentState struct {
	HardState *raftpb.HardState
	Entries   []raftpb.Entry
	Snapshot  *raftpb.Snapshot
}

type StateMachine interface {
	Apply(ctx context.Context, cmd Command) ([]byte, error)
	Restore(ctx context.Context, snap Snapshot) error
	Snapshot(ctx context.Context) (Snapshot, error)
}

// HashSlotSnapshotter opens one pinned logical hash-slot snapshot without blocking later applies.
type HashSlotSnapshotter interface {
	// OpenHashSlotSnapshot must pin the state visible at the call before returning.
	OpenHashSlotSnapshot(ctx context.Context, hashSlot uint16) (io.ReadCloser, error)
}

// CapturedHashSlotSnapshot is a portable stream paired with its exact local applied boundary.
type CapturedHashSlotSnapshot struct {
	// SlotID is the physical Raft group that produced the snapshot.
	SlotID SlotID
	// HashSlot is the logical partition carried by Reader.
	HashSlot uint16
	// AppliedIndex is the durable Slot Raft boundary visible in Reader.
	AppliedIndex uint64
	// CommitIndex is the Raft commit boundary observed atomically before Reader was opened.
	CommitIndex uint64
	// AppliedTerm is the Raft log term at AppliedIndex.
	AppliedTerm uint64
	// LeaderTerm is the current Raft leader term that authorized the capture.
	LeaderTerm uint64
	// CapturedAtUnixMillis is the UTC watermark observed only after commit and apply matched.
	CapturedAtUnixMillis int64
	// Reader streams the pinned snapshot and must be closed by the caller.
	Reader io.ReadCloser
}

// BatchStateMachine extends StateMachine with batched apply support.
// When implemented, contiguous normal entries can share one durable call.
// The async pipeline may combine up to four already-queued Ready records of
// one generation and term; later arrivals never extend the running batch.
type BatchStateMachine interface {
	StateMachine
	ApplyBatch(ctx context.Context, cmds []Command) ([][]byte, error)
}

// DurableAppliedStateMachine atomically persists each successful command's
// applied index with the state-machine mutation. Multi-Raft may use this
// watermark instead of issuing a second durable Storage.MarkApplied write.
type DurableAppliedStateMachine interface {
	StateMachine
	DurableAppliedIndex(ctx context.Context) (uint64, error)
}

// PrefixSnapshotStateMachine optionally reserves prefixLen leading zero bytes
// at the start of Snapshot.Data so Multi-Raft can stamp its outer snapshot
// envelope header in place without allocating and copying the full payload.
type PrefixSnapshotStateMachine interface {
	StateMachine
	SnapshotWithPrefix(ctx context.Context, prefixLen int) (Snapshot, error)
}

// PinnedSnapshot is an immutable point-in-time state-machine view captured at
// a specific applied boundary. MaterializeWithPrefix may execute concurrently
// with subsequent applies; callers must always call Close to release pins.
type PinnedSnapshot interface {
	MaterializeWithPrefix(ctx context.Context, prefixLen int) (Snapshot, error)
	Close() error
}

// ReusablePinnedSnapshot is an optional extension of PinnedSnapshot that
// writes the prefixed snapshot payload into caller-supplied dst[:0]
// (growing if necessary) and returns a caller-owned Snapshot.Data slice.
type ReusablePinnedSnapshot interface {
	MaterializeWithPrefixInto(ctx context.Context, prefixLen int, dst []byte) (Snapshot, error)
}

// PinnedSnapshotStateMachine optionally separates fast point-in-time snapshot
// pinning from heavy payload materialization so automatic log compaction can
// serialize and persist snapshots off the Slot owner loop.
type PinnedSnapshotStateMachine interface {
	StateMachine
	PinSnapshot(ctx context.Context) (PinnedSnapshot, error)
}

// BorrowedApplyCommandStateMachine optionally advertises that Apply and
// ApplyBatch decode or persist Command.Data synchronously and never retain raw
// Command.Data slices after returning, allowing pooled storageWork apply slabs.
type BorrowedApplyCommandStateMachine interface {
	StateMachine
	SupportsBorrowedApplyCommandData() bool
}

type Command struct {
	SlotID   SlotID
	HashSlot uint16
	Index    uint64
	Term     uint64
	// Data is read-only and valid until Apply or ApplyBatch returns. State
	// machines that retain command bytes beyond the call must copy them.
	Data []byte
	// Checkpoint is immutable, local apply evidence, never a client wire field.
	// Supporting FSMs persist its final batch boundary with business mutations.
	Checkpoint *RecoveryCheckpoint
}

type Snapshot struct {
	Index uint64
	Term  uint64
	Data  []byte
}

type ConfigChange struct {
	Type    ChangeType
	NodeID  NodeID
	Context []byte
}

type ChangeType uint8

const (
	AddVoter ChangeType = iota + 1
	RemoveVoter
	AddLearner
	PromoteLearner
)

type Role uint8

const (
	RoleFollower Role = iota + 1
	RoleCandidate
	RoleLeader
)
