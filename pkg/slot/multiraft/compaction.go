package multiraft

import (
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

const (
	// LogCompactionSkippedDisabled reports that local Slot Raft compaction is disabled.
	LogCompactionSkippedDisabled = "disabled"
	// LogCompactionSkippedNoAppliedIndex reports that no local applied entry can be snapshotted yet.
	LogCompactionSkippedNoAppliedIndex = "no_applied_index"
	// LogCompactionSkippedUpToDate reports that the latest local snapshot already covers applied entries.
	LogCompactionSkippedUpToDate = "up_to_date"

	// minStaggeredCompactionTriggerEntries keeps small unit-test thresholds
	// exact while deterministically staggering production/soak Slots.
	minStaggeredCompactionTriggerEntries = uint64(64)
	// maxAutoCompactionCooldown bounds the inter-Slot quiet gap between
	// consecutive automatic compactions on one Runtime.
	maxAutoCompactionCooldown = 2 * time.Second
)

// LogCompactionResult describes one manual Slot Raft log compaction attempt.
type LogCompactionResult struct {
	// NodeID is the local Slot Raft node ID that handled the attempt.
	NodeID NodeID
	// SlotID is the local Raft group that handled the attempt.
	SlotID SlotID
	// AppliedIndex is the applied index used as the manual compaction target.
	AppliedIndex uint64
	// BeforeSnapshotIndex is the persisted snapshot index before the attempt.
	BeforeSnapshotIndex uint64
	// AfterSnapshotIndex is the persisted snapshot index after the attempt.
	AfterSnapshotIndex uint64
	// Compacted reports whether the recovery snapshot advanced.
	Compacted bool
	// SkippedReason explains why no new snapshot was created when Compacted is false.
	SkippedReason string
}

type deferredCompaction struct {
	slotID  SlotID
	refresh bool
}

type asyncCompactionResult struct {
	epoch              uint64
	applied            uint64
	snapMeta           raftpb.SnapshotMetadata
	configAppliedIndex uint64
	snapshotDigest     [32]byte
	hasCheckpoint      bool
	checkpointState    CheckpointState
	err                error
}

type logCompactor struct {
	cfg             LogCompactionConfig
	lastCheck       time.Time
	lastSnapshotIdx uint64
	initialStagger  uint64
	now             func() time.Time
}

func newLogCompactor(cfg LogCompactionConfig, lastSnapshotIdx uint64) *logCompactor {
	return newLogCompactorForSlot(cfg, lastSnapshotIdx, 0, 0)
}

func newLogCompactorForSlot(cfg LogCompactionConfig, lastSnapshotIdx uint64, nodeID NodeID, slotID SlotID) *logCompactor {
	var stagger uint64
	if cfg.TriggerEntries >= minStaggeredCompactionTriggerEntries && (nodeID != 0 || slotID != 0) {
		span := cfg.TriggerEntries / 4
		if span > 0 {
			// Deterministic per-(NodeID, SlotID) spread across [0, TriggerEntries/4)
			// so Slots on one node and replicas of one Slot across nodes do not
			// cross TriggerEntries on the exact same Raft index.
			mix := uint64(nodeID)*2654435761 ^ uint64(slotID)*40503
			stagger = mix % span
		}
	}
	return &logCompactor{
		cfg:             cfg,
		lastSnapshotIdx: lastSnapshotIdx,
		initialStagger:  stagger,
		now:             time.Now,
	}
}

func (c *logCompactor) triggerThreshold() uint64 {
	if c.lastSnapshotIdx == 0 {
		return c.cfg.TriggerEntries + c.initialStagger
	}
	return c.cfg.TriggerEntries
}

func (c *logCompactor) isDue(target uint64) (bool, time.Time) {
	if c == nil || !c.cfg.Enabled || target == 0 {
		return false, time.Time{}
	}
	if target < c.lastSnapshotIdx || target-c.lastSnapshotIdx < c.triggerThreshold() {
		return false, time.Time{}
	}
	now := c.now()
	if !c.lastCheck.IsZero() && now.Sub(c.lastCheck) < c.cfg.CheckInterval {
		return false, time.Time{}
	}
	return true, now
}

func (c *logCompactor) markChecked(now time.Time) {
	if c != nil && !now.IsZero() {
		c.lastCheck = now
	}
}

func (c *logCompactor) shouldCompact(target uint64) bool {
	due, now := c.isDue(target)
	if !due {
		return false
	}
	c.lastCheck = now
	return true
}

func (c *logCompactor) shouldRefreshAfterConfigChange(applied uint64) bool {
	if c == nil || applied == 0 {
		return false
	}
	return c.lastSnapshotIdx > 0 && applied > c.lastSnapshotIdx
}

func (c *logCompactor) recordSnapshot(index uint64) {
	if c == nil {
		return
	}
	c.lastSnapshotIdx = index
}

func (r *Runtime) autoCompactionCooldown() time.Duration {
	if r == nil {
		return 0
	}
	interval := r.opts.Raft.LogCompaction.CheckInterval
	if interval <= 0 {
		return 0
	}
	cooldown := interval / 2
	if cooldown > maxAutoCompactionCooldown {
		cooldown = maxAutoCompactionCooldown
	}
	return cooldown
}

func (r *Runtime) tryAcquireAutoCompaction(slotID SlotID, refresh bool) bool {
	if r == nil {
		return true
	}
	now := time.Now()
	r.compactionMu.Lock()
	defer r.compactionMu.Unlock()
	if r.compactionInFlight || (!r.compactionNextAt.IsZero() && now.Before(r.compactionNextAt)) {
		r.deferAutoCompactionLocked(slotID, refresh)
		return false
	}
	r.compactionInFlight = true
	r.removeDeferredCompactionLocked(slotID)
	return true
}

func (r *Runtime) releaseAutoCompaction(succeeded bool) {
	if r == nil {
		return
	}
	r.compactionMu.Lock()
	r.compactionInFlight = false
	if succeeded {
		if cooldown := r.autoCompactionCooldown(); cooldown > 0 {
			r.compactionNextAt = time.Now().Add(cooldown)
		} else {
			r.compactionNextAt = time.Time{}
		}
	}
	r.compactionMu.Unlock()
	r.dispatchDeferredCompaction()
}

func (r *Runtime) deferAutoCompactionLocked(slotID SlotID, refresh bool) {
	if r.compactionDeferredSet == nil {
		r.compactionDeferredSet = make(map[SlotID]int)
	}
	if idx, exists := r.compactionDeferredSet[slotID]; exists {
		r.compactionDeferred[idx].refresh = r.compactionDeferred[idx].refresh || refresh
	} else {
		r.compactionDeferredSet[slotID] = len(r.compactionDeferred)
		r.compactionDeferred = append(r.compactionDeferred, deferredCompaction{
			slotID:  slotID,
			refresh: refresh,
		})
	}
	r.hasDeferredCompaction.Store(true)
}

func (r *Runtime) removeDeferredCompaction(slotID SlotID) {
	if r == nil {
		return
	}
	r.compactionMu.Lock()
	r.removeDeferredCompactionLocked(slotID)
	r.compactionMu.Unlock()
}

func (r *Runtime) removeDeferredCompactionLocked(slotID SlotID) {
	idx, exists := r.compactionDeferredSet[slotID]
	if !exists {
		return
	}
	delete(r.compactionDeferredSet, slotID)
	copy(r.compactionDeferred[idx:], r.compactionDeferred[idx+1:])
	r.compactionDeferred[len(r.compactionDeferred)-1] = deferredCompaction{}
	r.compactionDeferred = r.compactionDeferred[:len(r.compactionDeferred)-1]
	for i := idx; i < len(r.compactionDeferred); i++ {
		r.compactionDeferredSet[r.compactionDeferred[i].slotID] = i
	}
	r.hasDeferredCompaction.Store(len(r.compactionDeferred) > 0)
}

// dispatchDeferredCompaction wakes at most one deferred Slot when the Runtime
// compaction gate and inter-Slot cooldown permit the next automatic compaction.
func (r *Runtime) dispatchDeferredCompaction() {
	if r == nil || !r.hasDeferredCompaction.Load() {
		return
	}
	for {
		now := time.Now()
		r.compactionMu.Lock()
		if r.compactionInFlight || len(r.compactionDeferred) == 0 || (!r.compactionNextAt.IsZero() && now.Before(r.compactionNextAt)) {
			r.hasDeferredCompaction.Store(len(r.compactionDeferred) > 0)
			r.compactionMu.Unlock()
			return
		}
		item := r.compactionDeferred[0]
		r.removeDeferredCompactionLocked(item.slotID)
		r.compactionMu.Unlock()

		r.mu.RLock()
		closed := r.closed
		g := r.slots[item.slotID]
		r.mu.RUnlock()
		if closed {
			return
		}
		if g == nil {
			continue
		}
		g.mu.Lock()
		active := !g.closed && g.fatalErr == nil
		if active {
			g.compactionPending = true
			g.compactionRefresh = g.compactionRefresh || item.refresh
		}
		g.mu.Unlock()
		if active {
			r.scheduler.enqueue(item.slotID)
			return
		}
	}
}

func (g *slot) persistCompactionSnapshot(
	ctx context.Context,
	snap raftpb.Snapshot,
	applied uint64,
	replaceExternal bool,
) error {
	_, isDurable := g.stateMachine.(DurableAppliedStateMachine)
	if replacer, ok := g.storage.(ExternalSnapshotStorage); replaceExternal && ok {
		if isDurable {
			if err := g.storage.MarkApplied(ctx, applied); err != nil {
				return err
			}
		}
		return replacer.ReplaceSnapshot(ctx, snap)
	}
	if atomicStore, ok := g.storage.(AtomicSnapshotAppliedStorage); ok && !replaceExternal {
		var minApplied uint64
		if isDurable {
			minApplied = applied
		}
		return atomicStore.SaveSnapshotWithApplied(ctx, snap, minApplied)
	}
	if isDurable {
		if err := g.storage.MarkApplied(ctx, applied); err != nil {
			return err
		}
	}
	return g.storage.Save(ctx, PersistentState{Snapshot: &snap})
}

func (g *slot) compactLog(ctx context.Context, applied uint64) (bool, error) {
	if g == nil || applied == 0 {
		return false, nil
	}
	err := g.compactLogAt(ctx, applied, false)
	return err == nil, err
}

func (g *slot) compactLogAt(
	ctx context.Context,
	applied uint64,
	replaceExternal bool,
) error {
	if g == nil || applied == 0 {
		return nil
	}
	// Capture proof continuity before reading business rows; an intervening
	// uncertified commit must not certify a different post-snapshot state.
	var checkpointState []CheckpointState
	if fsm, ok := g.stateMachine.(CheckpointStateMachine); ok && g.clusterID != "" {
		state, err := fsm.RecoveryState(ctx)
		if err != nil {
			return err
		}
		checkpointState = append(checkpointState, state)
	}
	var (
		stateSnap Snapshot
		prefixed  bool
		err       error
	)
	if psm, ok := g.stateMachine.(PrefixSnapshotStateMachine); ok {
		stateSnap, err = psm.SnapshotWithPrefix(ctx, slotSnapshotDataHeaderSize)
		prefixed = true
	} else {
		stateSnap, err = g.stateMachine.Snapshot(ctx)
	}
	if err != nil {
		return err
	}
	term, err := g.storageView.memory.Term(applied)
	if err != nil {
		return err
	}
	confState := cloneConfState(g.storageView.memory.confState)
	var snapshotData []byte
	if prefixed {
		snapshotData = stampSlotSnapshotDataHeader(stateSnap.Data, g.configAppliedIndexForSnapshot(applied))
	} else {
		snapshotData = encodeSlotSnapshotData(stateSnap.Data, g.configAppliedIndexForSnapshot(applied))
	}
	snap := raftpb.Snapshot{
		Data: snapshotData,
		Metadata: raftpb.SnapshotMetadata{
			Index:     applied,
			Term:      term,
			ConfState: confState,
		},
	}
	acquired, err := g.acquireSave(ctx, nil)
	if err != nil {
		return err
	}
	persistErr := g.persistCompactionSnapshot(ctx, snap, applied, replaceExternal)
	if acquired {
		g.releaseSave()
	}
	if persistErr != nil {
		return persistErr
	}
	if _, err := g.storageView.memory.CreateSnapshot(applied, &snap.Metadata.ConfState, snap.Data); err != nil && !errors.Is(err, raft.ErrSnapOutOfDate) {
		return err
	}
	g.storageView.memory.confState = cloneConfState(snap.Metadata.ConfState)
	if err := g.storageView.memory.Compact(applied); err != nil && !errors.Is(err, raft.ErrCompacted) {
		return err
	}
	return g.resetCheckpointAnchor(ctx, snap, g.configAppliedIndexForSnapshot(applied), checkpointState...)
}

func (g *slot) compactLogManually(ctx context.Context, applied uint64) (LogCompactionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	result := LogCompactionResult{
		NodeID:       g.nodeID(),
		SlotID:       g.id,
		AppliedIndex: applied,
	}
	snapshotIndex := g.compactor.lastSnapshotIdx
	if snapshotIndex > 0 {
		result.BeforeSnapshotIndex = snapshotIndex
		result.AfterSnapshotIndex = snapshotIndex
	}
	if g.compactor == nil || !g.compactor.cfg.Enabled {
		result.SkippedReason = LogCompactionSkippedDisabled
		return result, nil
	}
	if applied == 0 {
		result.SkippedReason = LogCompactionSkippedNoAppliedIndex
		return result, nil
	}
	firstIndex, err := g.storage.FirstIndex(ctx)
	if err != nil {
		return result, err
	}
	snapshotUpToDate := applied <= result.BeforeSnapshotIndex
	logUpToDate := firstIndex > applied
	if snapshotUpToDate && logUpToDate {
		result.SkippedReason = LogCompactionSkippedUpToDate
		return result, nil
	}
	if err := g.compactLogAt(ctx, applied, false); err != nil {
		return result, err
	}
	result.AfterSnapshotIndex = applied
	result.Compacted = true
	g.compactor.recordSnapshot(applied)
	return result, nil
}

func (g *slot) cancelAsyncCompactionLocked() {
	g.compactionEpoch++
	g.compactionDone = nil
	g.compactionFinalizeDeferrals = 0
	if g.compactionCtxCancel != nil {
		g.compactionCtxCancel()
	}
}

// fenceAsyncCompaction cancels any in-flight automatic compaction for this
// Slot, invalidates its epoch so stale completions are discarded, and waits
// until the background goroutine exits and releases its pinned view.
func (g *slot) fenceAsyncCompaction(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	g.mu.Lock()
	g.cancelAsyncCompactionLocked()
	if !g.compactionInFlight {
		g.mu.Unlock()
		return ctx.Err()
	}
	g.mu.Unlock()

	var stop chan struct{}
	if done := ctx.Done(); done != nil {
		stop = make(chan struct{})
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskSlotConditionWaiter, func() {
			select {
			case <-done:
				g.mu.Lock()
				if g.cond != nil {
					g.cond.Broadcast()
				}
				g.mu.Unlock()
			case <-stop:
			}
		})
		defer close(stop)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	for g.compactionInFlight {
		if err := ctx.Err(); err != nil {
			return err
		}
		g.cond.Wait()
	}
	return ctx.Err()
}

// finalizeAsyncCompactionIfIdle consumes a completed background compaction
// early in the owner pass when no apply task is currently running, avoiding
// any waitApplyIdle even under continuous sustained writes.
func (g *slot) finalizeAsyncCompactionIfIdle() {
	g.mu.Lock()
	ready := g.compactionDone != nil && g.applying == 0
	g.mu.Unlock()
	if ready {
		_ = g.finalizeAsyncCompaction()
	}
}

func (g *slot) finalizeAsyncCompaction() bool {
	g.mu.Lock()
	res := g.compactionDone
	if res == nil {
		g.mu.Unlock()
		return true
	}
	if g.closed || g.fatalErr != nil || res.epoch != g.compactionEpoch {
		g.compactionDone = nil
		g.compactionFinalizeDeferrals = 0
		g.mu.Unlock()
		return true
	}
	if res.err != nil {
		g.compactionDone = nil
		g.compactionFinalizeDeferrals = 0
		g.mu.Unlock()
		g.logCompactionWarning(res.err, res.applied)
		return true
	}
	// Re-anchoring g.checkpoint requires exclusive ownership against the
	// serialized apply worker (g.applying == 0).
	if res.hasCheckpoint && g.applying > 0 {
		if g.compactionFinalizeDeferrals < 2 {
			g.compactionFinalizeDeferrals++
			g.mu.Unlock()
			return false
		}
		g.mu.Unlock()
		if err := g.waitApplyIdle(context.Background()); err != nil || !g.shouldProcess() {
			return false
		}
		g.mu.Lock()
		if g.compactionDone != res || g.closed || g.fatalErr != nil || res.epoch != g.compactionEpoch {
			g.compactionDone = nil
			g.compactionFinalizeDeferrals = 0
			g.mu.Unlock()
			return true
		}
	}
	g.compactionDone = nil
	g.compactionFinalizeDeferrals = 0
	g.mu.Unlock()

	// Re-anchor RecoveryCheckpoint BEFORE memory.Compact(res.applied) trims entries.
	if res.hasCheckpoint {
		if fsm, ok := g.stateMachine.(CheckpointStateMachine); ok && g.clusterID != "" {
			base := newCheckpointProof(
				g.clusterID,
				g.nodeID(),
				g.id,
				res.checkpointState.OwnershipDigest,
				res.snapMeta,
				res.snapshotDigest,
				res.configAppliedIndex,
			)
			base.LiveEpoch = res.checkpointState.LiveEpoch
			currentApplied := g.appliedIndex()
			var persistProof *RecoveryCheckpoint
			if currentApplied == res.applied {
				p := base
				g.checkpoint = &p
				persistProof = &p
			} else if currentApplied > res.applied {
				entries, err := g.storageView.memory.Entries(res.applied+1, currentApplied+1, math.MaxUint64)
				if err == nil {
					if advanced, ok := advanceCheckpointOverEntries(base, entries); ok &&
						advanced.AppliedIndex == currentApplied &&
						sameConfState(advanced.ConfState, g.storageView.memory.confState) {
						p := advanced
						g.checkpoint = &p
						persistProof = &p
					} else {
						g.checkpoint = nil
					}
				} else {
					g.checkpoint = nil
				}
			}
			// Persist the re-anchored proof on the serialized per-Slot apply lane
			// so the Slot owner never blocks on a MetaDB fsync.
			if persistProof != nil {
				if g.apply != nil {
					proofCopy := *persistProof
					if err := g.apply.enqueue(applyTask{
						slot:              g,
						checkpointPersist: &proofCopy,
					}); err != nil {
						g.logCompactionWarning(err, proofCopy.AppliedIndex)
					}
				} else if err := fsm.PersistRecoveryCheckpoint(context.Background(), *persistProof); err != nil {
					g.logCompactionWarning(err, persistProof.AppliedIndex)
				}
			}
		}
	}

	if _, err := g.storageView.memory.CreateSnapshot(res.applied, &res.snapMeta.ConfState, nil); err != nil && !errors.Is(err, raft.ErrSnapOutOfDate) {
		g.logCompactionWarning(err, res.applied)
		return true
	}
	if err := g.storageView.memory.Compact(res.applied); err != nil && !errors.Is(err, raft.ErrCompacted) {
		g.logCompactionWarning(err, res.applied)
		return true
	}
	g.compactor.recordSnapshot(res.applied)
	if g.appliedIndex() > res.applied {
		g.mu.Lock()
		if !g.closed && g.fatalErr == nil {
			g.compactionPending = true
		}
		g.mu.Unlock()
	}
	return true
}

// compactAfterStorage is a bounded owner scheduling point. Supporting
// PinnedSnapshotStateMachines pin their MetaDB view on the owner in sub-ms time
// and materialize/persist the snapshot asynchronously off-owner while the
// Runtime pacer caps automatic compaction to one Slot at a time per node.
func (g *slot) compactAfterStorage() {
	if !g.finalizeAsyncCompaction() {
		return
	}

	g.mu.Lock()
	inFlight := g.compactionInFlight
	hasDone := g.compactionDone != nil
	pending, refresh := g.compactionPending, g.compactionRefresh
	if inFlight || hasDone {
		if !refresh {
			// Preserve compactionRefresh while an in-flight/completed compaction is
			// pending finalization; finalizeAsyncCompaction re-arms pending when
			// applied advanced past the compacted index.
			g.compactionPending = false
			g.mu.Unlock()
			return
		}
		// A membership change (refresh=true) MUST synchronously update
		// MemoryStorage.Snapshot() with the new ConfState before Raft can send
		// a stale pre-ConfChange snapshot to a newly added learner.
		g.compactionPending = false
		g.compactionRefresh = false
		g.mu.Unlock()
		if err := g.fenceAsyncCompaction(context.Background()); err != nil || !g.shouldProcess() {
			return
		}
	} else {
		g.compactionPending = false
		g.compactionRefresh = false
		applying := g.applying
		g.mu.Unlock()
		if !pending {
			return
		}
		if !refresh {
			applied := g.appliedIndex()
			due, checkedAt := g.compactor.isDue(applied)
			if !due {
				return
			}
			pinnedSM, supportsPinned := g.stateMachine.(PinnedSnapshotStateMachine)
			if supportsPinned && applying > 0 {
				if g.compactionPinDeferrals < 2 {
					g.mu.Lock()
					stillApplying := g.applying > 0
					if stillApplying {
						g.compactionPinDeferrals++
						g.compactionPending = true
						g.mu.Unlock()
						// publishStorageCompletion is guaranteed to wake the owner when
						// the in-flight apply decrements g.applying under g.mu.
						return
					}
					g.mu.Unlock()
					applied = g.appliedIndex()
					due, checkedAt = g.compactor.isDue(applied)
					if !due {
						return
					}
				} else {
					if err := g.waitApplyIdle(context.Background()); err != nil || !g.shouldProcess() {
						return
					}
					applied = g.appliedIndex()
					due, checkedAt = g.compactor.isDue(applied)
					if !due {
						return
					}
				}
			}
			g.compactionPinDeferrals = 0

			if !g.runtime.tryAcquireAutoCompaction(g.id, false) {
				return
			}
			g.compactor.markChecked(checkedAt)

			if supportsPinned {
				g.startAsyncPinnedCompaction(pinnedSM, applied)
				return
			}

			succeeded := false
			defer func() {
				g.runtime.releaseAutoCompaction(succeeded)
			}()
			owner := g.beginOwnerStorage(0, ownerOtherCompaction)
			defer owner.end()
			if err := g.waitStorageIdle(context.Background(), owner); err != nil {
				return
			}
			if !g.shouldProcess() {
				return
			}
			applied = g.appliedIndex()
			compacted, err := g.compactLog(context.Background(), applied)
			if err != nil {
				g.logCompactionWarning(err, applied)
			} else if compacted {
				g.compactor.recordSnapshot(applied)
				succeeded = true
			}
			return
		}
	}

	// Membership-change snapshot refresh path: always runs synchronously so
	// etcd/raft never transmits a pre-ConfChange snapshot to a new learner.
	applied := g.appliedIndex()
	due, checkedAt := g.compactor.isDue(applied)
	refreshDue := g.compactor.shouldRefreshAfterConfigChange(applied)
	if !refreshDue && applied > 0 {
		// If an earlier async compaction committed to durable storage right
		// before being fenced, durable FirstIndex > 1 reveals the compacted
		// prefix even before compactor.lastSnapshotIdx updated.
		if firstIdx, err := g.storage.FirstIndex(context.Background()); err == nil && firstIdx > 1 && applied >= firstIdx {
			refreshDue = true
		}
	}
	if !due && !refreshDue {
		return
	}
	g.compactor.markChecked(checkedAt)
	owner := g.beginOwnerStorage(0, ownerOtherCompaction)
	defer owner.end()
	if err := g.waitStorageIdle(context.Background(), owner); err != nil {
		return
	}
	if !g.shouldProcess() {
		return
	}
	applied = g.appliedIndex()
	compacted, err := g.compactLog(context.Background(), applied)
	if err != nil {
		g.logCompactionWarning(err, applied)
	} else if compacted {
		g.compactor.recordSnapshot(applied)
	}
}

func (g *slot) startAsyncPinnedCompaction(pinnedSM PinnedSnapshotStateMachine, applied uint64) {
	ctx := context.Background()
	r := g.runtime

	// Capture proof continuity BEFORE pinning business rows; an intervening
	// uncertified commit must not certify a different post-snapshot state.
	var (
		hasCheckpoint   bool
		checkpointState CheckpointState
	)
	if fsm, ok := g.stateMachine.(CheckpointStateMachine); ok && g.clusterID != "" {
		state, err := fsm.RecoveryState(ctx)
		if err != nil {
			g.logCompactionWarning(err, applied)
			r.releaseAutoCompaction(false)
			return
		}
		checkpointState = state
		hasCheckpoint = state.Enabled
	}

	term, err := g.storageView.memory.Term(applied)
	if err != nil {
		g.logCompactionWarning(err, applied)
		r.releaseAutoCompaction(false)
		return
	}
	confState := cloneConfState(g.storageView.memory.confState)
	configAppliedIndex := g.configAppliedIndexForSnapshot(applied)

	pinned, err := pinnedSM.PinSnapshot(ctx)
	if err != nil {
		g.logCompactionWarning(err, applied)
		r.releaseAutoCompaction(false)
		return
	}

	bgCtx, bgCancel := context.WithCancel(context.Background())
	g.mu.Lock()
	if g.closed || g.fatalErr != nil {
		g.mu.Unlock()
		bgCancel()
		_ = pinned.Close()
		r.releaseAutoCompaction(false)
		return
	}
	g.compactionInFlight = true
	g.compactionCtxCancel = bgCancel
	epoch := g.compactionEpoch
	g.mu.Unlock()

	var goroutines *goruntimeregistry.Registry
	if r != nil {
		goroutines = r.opts.Goroutines
		r.compactionWG.Add(1)
	}
	goruntimeregistry.SafeGo(goroutines, goruntimeregistry.TaskSlotRaftWorker, func() {
		succeeded := false
		pinnedClosed := false
		closePinned := func() {
			if !pinnedClosed {
				pinnedClosed = true
				_ = pinned.Close()
			}
		}
		defer func() {
			closePinned()
			bgCancel()
			r.releaseAutoCompaction(succeeded)
			if r != nil {
				r.compactionWG.Done()
			}
		}()

		res := &asyncCompactionResult{
			epoch:   epoch,
			applied: applied,
			snapMeta: raftpb.SnapshotMetadata{
				Index:     applied,
				Term:      term,
				ConfState: confState,
			},
			configAppliedIndex: configAppliedIndex,
			hasCheckpoint:      hasCheckpoint,
			checkpointState:    checkpointState,
		}

		reusablePinned, rpOk := pinned.(ReusablePinnedSnapshot)
		nr, nrOk := g.storage.(NonRetainingSnapshotStorage)
		useReusableBuf := r != nil && rpOk && nrOk && nr.DoesNotRetainSnapshotData()
		var (
			stateSnap Snapshot
			runErr    error
		)
		if useReusableBuf {
			buf := r.acquireCompactionSnapshotBuf()
			recycleBuf := buf
			// Registered AFTER the outer releaseAutoCompaction/compactionWG.Done
			// defer so LIFO returns recycleBuf to the Runtime pool BEFORE the
			// next Slot compaction starts or Runtime.Close() finishes waiting.
			defer func() {
				r.releaseCompactionSnapshotBuf(recycleBuf)
			}()
			stateSnap, runErr = reusablePinned.MaterializeWithPrefixInto(bgCtx, slotSnapshotDataHeaderSize, buf)
			if runErr == nil && cap(stateSnap.Data) > 0 {
				recycleBuf = stateSnap.Data
			}
			// Release the pinned engine view immediately after materialization so
			// Pebble compactions and CloseSlot/ReloadSlot fences never wait past IO.
			closePinned()
			if runErr == nil {
				snapshotData := stampSlotSnapshotDataHeader(stateSnap.Data, configAppliedIndex)
				if cap(snapshotData) > 0 {
					recycleBuf = snapshotData
				}
				snap := raftpb.Snapshot{
					Data:     snapshotData,
					Metadata: res.snapMeta,
				}
				if hasCheckpoint {
					res.snapshotDigest = sha256.Sum256(snap.Data)
				}
				acquired, acqErr := g.acquireSave(bgCtx, nil)
				if acqErr != nil {
					runErr = acqErr
				} else {
					if acquired {
						defer g.releaseSave()
					}
					if bgCtx.Err() != nil {
						runErr = bgCtx.Err()
					} else {
						runErr = g.persistCompactionSnapshot(bgCtx, snap, applied, false)
					}
				}
			}
		} else {
			stateSnap, runErr = pinned.MaterializeWithPrefix(bgCtx, slotSnapshotDataHeaderSize)
			// Release the pinned engine view immediately after materialization so
			// Pebble compactions and CloseSlot/ReloadSlot fences never wait past IO.
			closePinned()
			if runErr == nil {
				snapshotData := stampSlotSnapshotDataHeader(stateSnap.Data, configAppliedIndex)
				snap := raftpb.Snapshot{
					Data:     snapshotData,
					Metadata: res.snapMeta,
				}
				if hasCheckpoint {
					res.snapshotDigest = sha256.Sum256(snap.Data)
				}
				acquired, acqErr := g.acquireSave(bgCtx, nil)
				if acqErr != nil {
					runErr = acqErr
				} else {
					if acquired {
						defer g.releaseSave()
					}
					if bgCtx.Err() != nil {
						runErr = bgCtx.Err()
					} else {
						runErr = g.persistCompactionSnapshot(bgCtx, snap, applied, false)
					}
				}
			}
		}
		res.err = runErr

		g.mu.Lock()
		g.compactionInFlight = false
		g.compactionCtxCancel = nil
		staleOrClosed := g.closed || g.fatalErr != nil || g.compactionEpoch != epoch
		if !staleOrClosed {
			g.compactionDone = res
		}
		if g.cond != nil {
			g.cond.Broadcast()
		}
		g.mu.Unlock()

		if staleOrClosed {
			return
		}
		succeeded = runErr == nil
		if r != nil {
			r.scheduler.enqueue(g.id)
		}
	})
}

const (
	maxCompactionSnapshotBufPool = 2
	maxCompactionSnapshotBufCap  = 16 << 20
)

func (r *Runtime) acquireCompactionSnapshotBuf() []byte {
	if r == nil {
		return nil
	}
	r.compactionSnapBufMu.Lock()
	n := len(r.compactionSnapBufs)
	if n == 0 {
		r.compactionSnapBufMu.Unlock()
		return nil
	}
	buf := r.compactionSnapBufs[n-1]
	r.compactionSnapBufs[n-1] = nil
	r.compactionSnapBufs = r.compactionSnapBufs[:n-1]
	r.compactionSnapBufMu.Unlock()
	return buf[:0]
}

func (r *Runtime) releaseCompactionSnapshotBuf(buf []byte) {
	if r == nil || cap(buf) == 0 || cap(buf) > maxCompactionSnapshotBufCap {
		return
	}
	r.compactionSnapBufMu.Lock()
	if len(r.compactionSnapBufs) < maxCompactionSnapshotBufPool {
		r.compactionSnapBufs = append(r.compactionSnapBufs, buf[:0])
	}
	r.compactionSnapBufMu.Unlock()
}

func (r *Runtime) drainCompactionSnapshotBufs() {
	if r == nil {
		return
	}
	r.compactionSnapBufMu.Lock()
	clear(r.compactionSnapBufs)
	r.compactionSnapBufs = nil
	r.compactionSnapBufMu.Unlock()
}
