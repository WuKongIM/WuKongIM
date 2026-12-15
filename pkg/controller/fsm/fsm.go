package fsm

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller/command"
	"github.com/WuKongIM/WuKongIM/pkg/controller/state"
)

// ApplyResult describes the deterministic outcome of applying one committed command.
type ApplyResult struct {
	// Changed is true when the command advanced the logical state revision.
	Changed bool
	// Updated is true when the command changed durable state without advancing the logical cluster-state revision.
	Updated bool
	// Noop is true when the command was idempotent or obsolete.
	Noop bool
	// Rejected is true when the command is semantically invalid for the current state.
	Rejected bool
	// Reason describes a no-op or semantic reject outcome.
	Reason string
	// Revision is the resulting logical cluster-state revision.
	Revision uint64
	// AppliedRaftIndex is the resulting durable Raft applied index.
	AppliedRaftIndex uint64
	// TaskTransitions lists active task state edges produced by this command.
	TaskTransitions []TaskTransition
	// PresenceOwnerSet is the exact owner-set result of this applied command.
	PresenceOwnerSet *state.PresenceOwnerSet
	// PresenceGeneration is the exact claim result, never a later state reread.
	PresenceGeneration *state.PresenceGeneration
}

// AppliedCommand binds a decoded Controller command to its committed Raft position.
type AppliedCommand struct {
	// Index is the committed Raft log index for Command.
	Index uint64
	// Term is the committed Raft term for Command.
	Term uint64
	// Command is the deterministic Controller mutation to apply.
	Command command.Command
}

// BatchApplyResult describes the deterministic outcome of applying a command batch.
type BatchApplyResult struct {
	// Results contains one result per input command in the same order.
	Results []ApplyResult
	// FinalState is the state published after durable save, or the current state when no state exists yet.
	FinalState state.ClusterState
}

// Store persists and loads Controller cluster state snapshots.
type Store interface {
	Load(context.Context) (state.ClusterState, error)
	Save(context.Context, state.ClusterState) error
}

// StateMachine applies committed Controller commands to a durable state file.
type StateMachine struct {
	mu       sync.Mutex
	store    Store
	state    state.ClusterState
	degraded bool
	// presenceSeq advances whenever sm.state changes outside the health-only
	// fast path, allowing controller.Runtime to reuse its detached Presence
	// across health heartbeats without cloning PresenceState.Generations.
	presenceSeq uint64
	// hashSlotsSeq advances only when sm.state.HashSlots changes (or on
	// Load/Restore/Reset), allowing cluster control snapshots to keep
	// HashSlots.Revision stable across unrelated Controller revisions while
	// still detecting A -> B -> A hash-slot transitions.
	hashSlotsSeq uint64

	// checkpointEntries and checkpointInterval enable checkpoint mode when
	// non-zero: the state file is then a bounded-lag checkpoint of state the
	// Controller Raft WAL can replay, not a per-batch durability step (#1098).
	checkpointEntries  uint64
	checkpointInterval time.Duration
	now                func() time.Time
	// savedIndex and savedAt describe the last state file actually written or
	// loaded; they are the checkpoint baseline.
	savedIndex uint64
	savedAt    time.Time
}

// Option configures a StateMachine.
type Option func(*StateMachine)

// WithCheckpointPolicy makes the state file a checkpoint: it is written for the
// first materialized state, then once every entries applied Raft indexes or
// interval elapsed, whichever comes first, and on explicit Checkpoint calls.
// Callers must checkpoint before releasing any Raft WAL prefix.
func WithCheckpointPolicy(entries uint64, interval time.Duration) Option {
	return func(sm *StateMachine) {
		sm.checkpointEntries, sm.checkpointInterval = entries, interval
	}
}

// WithCheckpointClock overrides the clock used by the checkpoint interval.
func WithCheckpointClock(now func() time.Time) Option {
	return func(sm *StateMachine) {
		if now != nil {
			sm.now = now
		}
	}
}

// New creates a state machine backed by store. Without WithCheckpointPolicy
// every applied batch is saved before it is published.
func New(store Store, opts ...Option) (*StateMachine, error) {
	if store == nil {
		return nil, fmt.Errorf("controller/fsm: store is required")
	}
	sm := &StateMachine{store: store, now: time.Now}
	for _, opt := range opts {
		opt(sm)
	}
	return sm, nil
}

// checkpointDueLocked reports whether next must be written to the state file.
func (sm *StateMachine) checkpointDueLocked(next state.ClusterState) bool {
	if sm.checkpointEntries == 0 && sm.checkpointInterval == 0 {
		return true
	}
	if sm.savedIndex == 0 {
		return true
	}
	if sm.checkpointEntries != 0 && next.AppliedRaftIndex >= sm.savedIndex+sm.checkpointEntries {
		return true
	}
	return sm.checkpointInterval != 0 && sm.now().Sub(sm.savedAt) >= sm.checkpointInterval
}

// saveLocked writes st and records it as the checkpoint baseline.
func (sm *StateMachine) saveLocked(ctx context.Context, st state.ClusterState) error {
	if err := sm.store.Save(ctx, st); err != nil {
		return err
	}
	sm.savedIndex, sm.savedAt = st.AppliedRaftIndex, sm.now()
	return nil
}

// Checkpoint writes the current applied state when it is newer than the last
// state file. Controller Raft calls it before WAL compaction and on shutdown.
func (sm *StateMachine) Checkpoint(ctx context.Context) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.state.Revision == 0 || sm.state.AppliedRaftIndex <= sm.savedIndex {
		return nil
	}
	if err := sm.saveLocked(ctx, sm.state.Clone()); err != nil {
		sm.degraded = true
		return err
	}
	return nil
}

// Load loads the current durable cluster state into memory.
func (sm *StateMachine) Load(ctx context.Context) error {
	st, err := sm.store.Load(ctx)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			sm.mu.Lock()
			sm.state = state.ClusterState{}
			sm.degraded = false
			sm.presenceSeq++
			sm.hashSlotsSeq++
			sm.mu.Unlock()
			return nil
		}
		sm.mu.Lock()
		sm.degraded = true
		sm.mu.Unlock()
		return err
	}
	sm.mu.Lock()
	sm.state = st.Clone()
	sm.degraded = false
	sm.presenceSeq++
	sm.hashSlotsSeq++
	sm.savedIndex, sm.savedAt = st.AppliedRaftIndex, sm.now()
	sm.mu.Unlock()
	return nil
}

// Reset clears warm in-memory state before Controller Raft startup recovery replays history.
//
// The caller must ensure no Service run loop, Apply, or Load call is active concurrently.
func (sm *StateMachine) Reset() {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.state = state.ClusterState{}
	sm.degraded = false
	sm.presenceSeq++
	sm.hashSlotsSeq++
}

// Restore saves and publishes a recovered Controller state snapshot.
func (sm *StateMachine) Restore(ctx context.Context, st state.ClusterState) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	next := st.Clone()
	if err := preservePresenceHighWater(sm.state, next); err != nil {
		return err
	}
	if next.Revision != 0 {
		checksum, err := state.Checksum(next)
		if err != nil {
			sm.degraded = true
			return err
		}
		next.Checksum = checksum
		if err := sm.saveLocked(ctx, next); err != nil {
			sm.degraded = true
			return err
		}
	}
	sm.state = next.Clone()
	sm.degraded = false
	sm.presenceSeq++
	sm.hashSlotsSeq++
	return nil
}

// StateMetadata summarizes the latest published Controller state without
// cloning ClusterState slices or Presence state.
type StateMetadata struct {
	// Revision is the latest published logical cluster-state revision.
	Revision uint64
	// AppliedRaftIndex is the latest published durable Raft applied index.
	AppliedRaftIndex uint64
	// SlotCount is the number of materialized physical slots in the state.
	SlotCount int
	// Checksum is the canonical CRC32C checksum of the latest published state.
	Checksum string
}

// Metadata returns lightweight summary metadata for the latest published state.
func (sm *StateMachine) Metadata() StateMetadata {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	return StateMetadata{
		Revision:         sm.state.Revision,
		AppliedRaftIndex: sm.state.AppliedRaftIndex,
		SlotCount:        len(sm.state.Slots),
		Checksum:         sm.state.Checksum,
	}
}

// PresenceReadStatus classifies a targeted StateMachine.ReadPresenceGeneration lookup.
type PresenceReadStatus uint8

const (
	// PresenceReadOK indicates PresenceGenerationRead contains a current committed cut.
	PresenceReadOK PresenceReadStatus = iota
	// PresenceReadRejectStateEmpty indicates Controller state Revision is zero.
	PresenceReadRejectStateEmpty
	// PresenceReadRejectNoPresence indicates Presence state is absent.
	PresenceReadRejectNoPresence
	// PresenceReadRejectHashSlotOutOfRange indicates the requested HashSlot >= HashSlotCount.
	PresenceReadRejectHashSlotOutOfRange
	// PresenceReadRejectRosterNotCurrent indicates Presence owner obligations are stale.
	PresenceReadRejectRosterNotCurrent
)

// PresenceGenerationRead holds a detached single-HashSlot presence read without
// cloning the full ClusterState or all 256 PresenceState.Generations.
type PresenceGenerationRead struct {
	Revision       uint64
	RosterRevision uint64
	OwnerSet       state.PresenceOwnerSet
	Generation     state.PresenceGeneration
}

// ReadPresenceGeneration reads one HashSlot's PresenceGeneration and detached
// OwnerSet directly under sm.mu without cloning full ClusterState or all 256
// PresenceState.Generations.
func (sm *StateMachine) ReadPresenceGeneration(hashSlot uint16) (PresenceGenerationRead, PresenceReadStatus) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.state.Revision == 0 {
		return PresenceGenerationRead{}, PresenceReadRejectStateEmpty
	}
	if sm.state.Presence == nil {
		return PresenceGenerationRead{}, PresenceReadRejectNoPresence
	}
	if hashSlot >= sm.state.Config.HashSlotCount {
		return PresenceGenerationRead{}, PresenceReadRejectHashSlotOutOfRange
	}
	if !sm.state.PresenceRosterCurrent(sm.state.Presence.OwnerSet.Owners) {
		return PresenceGenerationRead{}, PresenceReadRejectRosterNotCurrent
	}
	out := PresenceGenerationRead{
		Revision:       sm.state.Revision,
		RosterRevision: sm.state.Presence.RosterRevision,
		OwnerSet:       sm.state.Presence.OwnerSet.Clone(),
	}
	for _, generation := range sm.state.Presence.Generations {
		if generation.Fence.HashSlot == hashSlot {
			out.Generation = generation
			break
		}
	}
	return out, PresenceReadOK
}

// Snapshot returns a deep copy of the latest published state.
func (sm *StateMachine) Snapshot(ctx context.Context) state.ClusterState {
	_ = ctx
	sm.mu.Lock()
	defer sm.mu.Unlock()
	return sm.state.Clone()
}

// SnapshotForRuntime returns a deep copy of the latest published state along
// with its monotonic presence sequence. When lastPresenceSeq != 0 and matches
// the current sequence (for example after health-only heartbeats), Presence is
// omitted and presenceReused is true so the caller can carry forward its own
// detached Presence without cloning PresenceState.Generations.
func (sm *StateMachine) SnapshotForRuntime(ctx context.Context, lastPresenceSeq uint64) (state.ClusterState, uint64, bool) {
	st, presenceSeq, _, reused := sm.SnapshotForRuntimeSeqs(ctx, lastPresenceSeq)
	return st, presenceSeq, reused
}

// SnapshotForRuntimeSeqs returns a deep copy of the latest published state
// alongside its monotonic presence and hash-slot table sequences.
func (sm *StateMachine) SnapshotForRuntimeSeqs(ctx context.Context, lastPresenceSeq uint64) (state.ClusterState, uint64, uint64, bool) {
	_ = ctx
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if lastPresenceSeq != 0 && sm.presenceSeq == lastPresenceSeq {
		return sm.state.CloneWithoutPresence(), sm.presenceSeq, sm.hashSlotsSeq, true
	}
	return sm.state.Clone(), sm.presenceSeq, sm.hashSlotsSeq, false
}

// IsDegraded reports whether the last local durable operation failed.
func (sm *StateMachine) IsDegraded() bool {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	return sm.degraded
}

// Apply applies one committed Raft command and saves the resulting state before publishing it.
//
// Use ApplyBatch when the caller needs task transition audit facts.
func (sm *StateMachine) Apply(ctx context.Context, raftIndex uint64, cmd command.Command) (ApplyResult, error) {
	results, err := sm.ApplyBatchNoFinalState(ctx, []AppliedCommand{{Index: raftIndex, Command: cmd}})
	if err != nil {
		if len(results) > 0 {
			return results[0], err
		}
		return ApplyResult{}, err
	}
	if len(results) == 0 {
		return ApplyResult{}, nil
	}
	single := results[0]
	single.TaskTransitions = nil
	return single, nil
}

// ApplyBatch applies committed Raft commands and saves the final state once before publishing it.
func (sm *StateMachine) ApplyBatch(ctx context.Context, entries []AppliedCommand) (BatchApplyResult, error) {
	return sm.applyBatch(ctx, entries, true)
}

// ApplyBatchNoFinalState applies committed Raft commands identically to
// ApplyBatch without cloning the resulting ClusterState for callers that only
// consume per-command ApplyResult records (such as the Controller Raft apply loop).
func (sm *StateMachine) ApplyBatchNoFinalState(ctx context.Context, entries []AppliedCommand) ([]ApplyResult, error) {
	out, err := sm.applyBatch(ctx, entries, false)
	return out.Results, err
}

func (sm *StateMachine) applyBatch(ctx context.Context, entries []AppliedCommand, includeFinalState bool) (BatchApplyResult, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	hadRevision := sm.state.Revision != 0
	healthOnly := hadRevision && sm.state.IsNormalized() && isHealthOnlyBatch(entries, sm.state.AppliedRaftIndex)
	var next state.ClusterState
	if healthOnly {
		// Health reports only mutate NodeHealthReports, AppliedRaftIndex, and
		// Checksum. Copy only NodeHealthReports and keep all other slices/Presence
		// shared read-only so Checksum/save failures leave sm.state untouched.
		next = sm.state
		next.NodeHealthReports = cloneNodeHealthReports(sm.state.NodeHealthReports)
	} else {
		next = sm.state.Clone()
	}
	out := BatchApplyResult{Results: make([]ApplyResult, 0, len(entries))}
	hashSlotsMutated := false

	for _, entry := range entries {
		if hadRevision && entry.Index <= next.AppliedRaftIndex {
			out.Results = append(out.Results, ApplyResult{
				Noop:             true,
				Reason:           ReasonAlreadyApplied,
				Revision:         next.Revision,
				AppliedRaftIndex: next.AppliedRaftIndex,
			})
			continue
		}

		var result ApplyResult
		if healthOnly {
			result = sm.applyReportNodeHealthFast(&next, entry.Index, entry.Command)
		} else {
			result = sm.applyMutation(&next, entry.Index, entry.Term, entry.Command)
			if result.Changed && (entry.Command.Kind == command.KindInitClusterState || entry.Command.Kind == command.KindReplaceHashSlotTable) {
				hashSlotsMutated = true
			}
		}
		if next.Revision != 0 && entry.Index > next.AppliedRaftIndex {
			next.AppliedRaftIndex = entry.Index
		}
		result.Revision = next.Revision
		result.AppliedRaftIndex = next.AppliedRaftIndex
		if next.Revision == 0 && result.Rejected {
			// Before init there is no valid state file to persist; still report the
			// committed index for deterministic semantic rejects so callers can mark
			// the Raft entry handled without publishing an invalid cluster state.
			result.AppliedRaftIndex = entry.Index
		}
		out.Results = append(out.Results, result)
	}

	if next.Revision == 0 {
		if includeFinalState {
			out.FinalState = next
		}
		return out, nil
	}
	checksum, err := state.Checksum(next)
	if err != nil {
		sm.degraded = true
		return out, err
	}
	next.Checksum = checksum
	if sm.checkpointDueLocked(next) {
		if err := sm.saveLocked(ctx, next); err != nil {
			sm.degraded = true
			return out, err
		}
	}
	hashSlotsChanged := hashSlotsMutated || (!healthOnly && !equalHashSlotTable(sm.state.HashSlots, next.HashSlots))
	sm.state = next
	sm.degraded = false
	if !healthOnly {
		sm.presenceSeq++
	}
	if hashSlotsChanged {
		sm.hashSlotsSeq++
	}
	if includeFinalState {
		out.FinalState = next.Clone()
	}
	return out, nil
}

func equalHashSlotTable(a, b state.HashSlotTable) bool {
	return a.Version == b.Version &&
		a.SlotCount == b.SlotCount &&
		slices.Equal(a.Ranges, b.Ranges)
}

func isHealthOnlyBatch(entries []AppliedCommand, appliedIndex uint64) bool {
	if len(entries) == 0 {
		return false
	}
	for i := range entries {
		if entries[i].Index <= appliedIndex {
			continue
		}
		if entries[i].Command.Kind != command.KindReportNodeHealth {
			return false
		}
	}
	return true
}

func cloneNodeHealthReports(in []state.NodeHealthReport) []state.NodeHealthReport {
	if len(in) == 0 {
		return nil
	}
	out := make([]state.NodeHealthReport, len(in))
	copy(out, in)
	return out
}
