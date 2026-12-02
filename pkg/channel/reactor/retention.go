package reactor

import (
	"context"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/machine"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/channel/worker"
)

type retentionWaiter struct {
	// future completes the retention request after the store result is fenced.
	future *Future
	// throughSeq is the requested inclusive compaction boundary.
	throughSeq uint64
	// blockedReason explains why physical deletion was skipped after adoption.
	blockedReason string
}

func (g *Group) RetentionView(ctx context.Context, id ch.ChannelID) (ch.RetentionView, error) {
	if g == nil || g.closed.Load() {
		return ch.RetentionView{}, ch.ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	key := ch.ChannelKeyForID(id)
	future, err := g.Submit(ctx, key, Event{Kind: EventRetentionView, Key: key})
	if err != nil {
		return ch.RetentionView{}, err
	}
	result, err := future.Await(ctx)
	if err != nil {
		return ch.RetentionView{}, err
	}
	return result.RetentionView, nil
}

func (g *Group) ApplyRetentionBoundary(ctx context.Context, req ch.RetentionApplyRequest) (ch.RetentionApplyResult, error) {
	if g == nil || g.closed.Load() {
		return ch.RetentionApplyResult{}, ch.ErrClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.ChannelID == (ch.ChannelID{}) || req.ThroughSeq == 0 {
		return ch.RetentionApplyResult{}, ch.ErrInvalidConfig
	}
	key := ch.ChannelKeyForID(req.ChannelID)
	future, err := g.Submit(ctx, key, Event{Kind: EventApplyRetentionBoundary, Key: key, Context: ctx, RetentionApply: req})
	if err != nil {
		return ch.RetentionApplyResult{}, err
	}
	result, err := future.Await(ctx)
	if err != nil {
		return ch.RetentionApplyResult{}, err
	}
	return result.RetentionApply, nil
}

func (r *Reactor) handleRetentionView(event Event) {
	rc, err := r.lookupLoadedChannel(event.Key)
	if err != nil {
		event.Future.Complete(Result{Err: err})
		return
	}
	event.Future.Complete(Result{RetentionView: retentionViewFromChannel(rc, r.quorumDurableMatches(rc))})
}

func (r *Reactor) handleApplyRetentionBoundary(event Event) {
	if event.Future == nil {
		event.Future = NewFuture()
	}
	req := event.RetentionApply
	if req.ChannelID == (ch.ChannelID{}) || req.ThroughSeq == 0 {
		event.Future.Complete(Result{Err: ch.ErrInvalidConfig})
		return
	}
	rc, err := r.lookupLoadedChannel(event.Key)
	if err != nil {
		event.Future.Complete(Result{Err: err})
		return
	}
	if rc == nil || rc.state == nil || rc.store == nil {
		event.Future.Complete(Result{Err: ch.ErrChannelNotFound})
		return
	}
	if rc.state.ID != req.ChannelID {
		event.Future.Complete(Result{Err: ch.ErrStaleMeta})
		return
	}
	if req.ThroughSeq > rc.state.RetentionThroughSeq {
		rc.state.RetentionThroughSeq = req.ThroughSeq
	}
	if req.ThroughSeq <= rc.state.LocalRetentionThroughSeq && req.ThroughSeq <= rc.state.PhysicalRetentionThroughSeq {
		event.Future.Complete(Result{RetentionApply: retentionNoopResult(rc.state, req)})
		return
	}
	enforceCommitted := r.cfg.QuorumLog != nil && rc.quorumAuthority.ID != (replication.AuthorityID{})
	trimAllowed, blockedReason := retentionTrimDecision(rc.state, req.ThroughSeq, r.quorumDurableMatches(rc), r.quorumCommittedMatches(rc), enforceCommitted)
	verifyStoreCheckpoint := r.cfg.QuorumLog != nil &&
		rc.state.Role == ch.RoleFollower &&
		!trimAllowed &&
		(blockedReason == ch.RetentionBlockedHWLag ||
			blockedReason == ch.RetentionBlockedCheckpointLag ||
			blockedReason == ch.RetentionBlockedLEOLag)
	opID := event.OpID
	if opID == 0 {
		opID = r.nextOpID()
	}
	if err := r.registerRetentionWaiter(rc, opID, req.ThroughSeq, blockedReason, event.Future); err != nil {
		event.Future.Complete(Result{Err: err})
		return
	}
	ctx := event.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		delete(rc.retentionWaiters, opID)
		event.Future.Complete(Result{Err: err})
		return
	}
	if !verifyStoreCheckpoint && blockedReason == ch.RetentionBlockedCheckpointLag {
		r.trySubmitRetentionCheckpoint(ctx, rc, req.ThroughSeq)
	}
	fence := ch.Fence{ChannelKey: rc.state.Key, Generation: rc.state.Generation, Epoch: rc.state.Epoch, LeaderEpoch: rc.state.LeaderEpoch, OpID: opID}
	if err := r.submitStoreRetention(ctx, rc.state.ID, fence, req, trimAllowed, blockedReason, verifyStoreCheckpoint); err != nil {
		delete(rc.retentionWaiters, opID)
		event.Future.Complete(Result{Err: err})
	}
}

func (r *Reactor) trySubmitRetentionCheckpoint(ctx context.Context, rc *runtimeChannel, throughSeq uint64) {
	if r == nil || rc == nil || rc.state == nil || throughSeq == 0 {
		return
	}
	if rc.retentionCheckpointOp != 0 || rc.lifecycle.checkpoint.inflight {
		return
	}
	if throughSeq <= rc.state.CheckpointHW || throughSeq > rc.state.HW || throughSeq > rc.state.LEO {
		return
	}
	opID := r.nextOpID()
	fence := ch.Fence{ChannelKey: rc.state.Key, Generation: rc.state.Generation, Epoch: rc.state.Epoch, LeaderEpoch: rc.state.LeaderEpoch, OpID: opID}
	if err := r.submitStoreCheckpoint(ctx, rc.state.ID, fence, ch.Checkpoint{HW: throughSeq}); err != nil {
		return
	}
	rc.retentionCheckpointOp = opID
}

func (r *Reactor) registerRetentionWaiter(rc *runtimeChannel, opID ch.OpID, throughSeq uint64, blockedReason string, future *Future) error {
	if rc.retentionWaiters == nil {
		rc.retentionWaiters = make(map[ch.OpID]*retentionWaiter)
	}
	if _, ok := rc.retentionWaiters[opID]; ok {
		return ch.ErrInvalidConfig
	}
	rc.retentionWaiters[opID] = &retentionWaiter{future: future, throughSeq: throughSeq, blockedReason: blockedReason}
	return nil
}

func (r *Reactor) handleStoreRetentionResult(result worker.Result) {
	rc, err := r.lookupLoadedChannel(result.Fence.ChannelKey)
	if err != nil {
		return
	}
	waiter := rc.retentionWaiters[result.Fence.OpID]
	if waiter == nil {
		return
	}
	delete(rc.retentionWaiters, result.Fence.OpID)
	future := waiter.future
	if future == nil {
		return
	}
	if result.Fence.Generation != rc.state.Generation || result.Fence.Epoch != rc.state.Epoch || result.Fence.LeaderEpoch != rc.state.LeaderEpoch {
		future.Complete(Result{Err: ch.ErrStaleMeta})
		return
	}
	if result.Err != nil {
		future.Complete(Result{Err: result.Err})
		return
	}
	if result.StoreRetention == nil {
		future.Complete(Result{Err: ch.ErrInvalidConfig})
		return
	}
	stored := result.StoreRetention
	if stored.LocalRetentionThroughSeq > rc.state.LocalRetentionThroughSeq {
		rc.state.LocalRetentionThroughSeq = stored.LocalRetentionThroughSeq
	}
	if stored.PhysicalRetentionThroughSeq > rc.state.PhysicalRetentionThroughSeq {
		rc.state.PhysicalRetentionThroughSeq = stored.PhysicalRetentionThroughSeq
	}
	if stored.RetainedMaxSeq > rc.state.LEO {
		rc.state.LEO = stored.RetainedMaxSeq
	}
	if stored.StoreLEO > rc.state.LEO {
		rc.state.LEO = stored.StoreLEO
	}
	if stored.StoreCheckpointHW > rc.state.CheckpointHW {
		rc.state.CheckpointHW = stored.StoreCheckpointHW
	}
	if stored.StoreCheckpointHW > rc.state.HW {
		rc.state.HW = stored.StoreCheckpointHW
	}
	apply := ch.RetentionApplyResult{
		ChannelID:                   rc.state.ID,
		ThroughSeq:                  stored.ThroughSeq,
		LocalRetentionThroughSeq:    rc.state.LocalRetentionThroughSeq,
		PhysicalRetentionThroughSeq: rc.state.PhysicalRetentionThroughSeq,
		DeletedThroughSeq:           stored.DeletedThroughSeq,
		Deleted:                     stored.Deleted,
		More:                        stored.More,
		BlockedReason:               stored.BlockedReason,
	}
	if apply.ThroughSeq == 0 {
		apply.ThroughSeq = waiter.throughSeq
	}
	if apply.BlockedReason == "" && !stored.TrimAllowed {
		apply.BlockedReason = waiter.blockedReason
	}
	future.Complete(Result{RetentionApply: apply})
}

func applyLoadedRetentionState(state *machine.ChannelState, retention store.RetentionState) {
	if state == nil {
		return
	}
	state.LocalRetentionThroughSeq = retention.LocalRetentionThroughSeq
	state.PhysicalRetentionThroughSeq = retention.PhysicalRetentionThroughSeq
	if retention.RetainedMaxSeq > state.LEO {
		state.LEO = retention.RetainedMaxSeq
	}
}

func retentionViewFromChannel(rc *runtimeChannel, proofs map[ch.NodeID]uint64) ch.RetentionView {
	if rc == nil || rc.state == nil {
		return ch.RetentionView{}
	}
	state := rc.state
	return ch.RetentionView{
		Key:                         state.Key,
		ChannelID:                   state.ID,
		Role:                        state.Role,
		Leader:                      state.Leader,
		Replicas:                    copyNodeIDs(state.Replicas),
		ISR:                         copyNodeIDs(state.ISR),
		RetentionThroughSeq:         state.RetentionThroughSeq,
		LocalRetentionThroughSeq:    state.LocalRetentionThroughSeq,
		PhysicalRetentionThroughSeq: state.PhysicalRetentionThroughSeq,
		LEO:                         state.LEO,
		HW:                          state.HW,
		CheckpointHW:                state.CheckpointHW,
		MinISRMatchOffset:           minISRMatchOffset(state, proofs),
	}
}

func retentionTrimDecision(
	state *machine.ChannelState,
	throughSeq uint64,
	proofs map[ch.NodeID]uint64,
	committedProofs map[ch.NodeID]uint64,
	enforceCommitted bool,
) (bool, string) {
	if state == nil || throughSeq == 0 {
		return false, ch.RetentionBlockedLEOLag
	}
	if throughSeq <= state.PhysicalRetentionThroughSeq {
		return false, ""
	}
	if throughSeq > state.HW {
		return false, ch.RetentionBlockedHWLag
	}
	if throughSeq > state.CheckpointHW {
		return false, ch.RetentionBlockedCheckpointLag
	}
	if throughSeq > state.LEO {
		return false, ch.RetentionBlockedLEOLag
	}
	if state.Role == ch.RoleLeader && throughSeq > minISRMatchOffset(state, proofs) {
		return false, ch.RetentionBlockedMinISRLag
	}
	if state.Role == ch.RoleLeader && enforceCommitted && len(state.ISR) > 1 && throughSeq > minISRCommittedOffset(state, committedProofs) {
		return false, ch.RetentionBlockedMinISRLag
	}
	return true, ""
}

// minISRMatchOffset is the lowest position every ISR member is known to hold.
// Legacy replication learns followers from ACKs; durable quorum learns them
// only from proofs (a round reaches a write quorum in the foreground), so a
// follower counts as the higher of the two and is unknown (0) without either.
func minISRMatchOffset(state *machine.ChannelState, proofs map[ch.NodeID]uint64) uint64 {
	if state == nil || len(state.ISR) == 0 {
		return 0
	}
	var min uint64
	for i, node := range state.ISR {
		var match uint64
		if node == state.LocalNode {
			match = state.LEO
		} else if progress, ok := state.Progress[node]; ok {
			match = progress.Match
		}
		if node != state.LocalNode {
			if proven, ok := proofs[node]; ok && proven > match {
				match = proven
			}
		}
		if i == 0 || match < min {
			min = match
		}
	}
	return min
}

// minISRCommittedOffset is the lowest checkpointed committed position proven
// across every ISR member for multi-replica durable-quorum leader trim safety.
func minISRCommittedOffset(state *machine.ChannelState, committedProofs map[ch.NodeID]uint64) uint64 {
	if state == nil || len(state.ISR) == 0 {
		return 0
	}
	var min uint64
	for i, node := range state.ISR {
		var committed uint64
		if node == state.LocalNode {
			committed = state.CheckpointHW
		} else if proven, ok := committedProofs[node]; ok {
			committed = proven
		}
		if i == 0 || committed < min {
			min = committed
		}
	}
	return min
}

func retentionNoopResult(state *machine.ChannelState, req ch.RetentionApplyRequest) ch.RetentionApplyResult {
	return ch.RetentionApplyResult{
		ChannelID:                   req.ChannelID,
		ThroughSeq:                  req.ThroughSeq,
		LocalRetentionThroughSeq:    state.LocalRetentionThroughSeq,
		PhysicalRetentionThroughSeq: state.PhysicalRetentionThroughSeq,
	}
}

func (rc *runtimeChannel) failPendingRetentionWaiters(err error) {
	if rc == nil || len(rc.retentionWaiters) == 0 {
		return
	}
	for opID, waiter := range rc.retentionWaiters {
		delete(rc.retentionWaiters, opID)
		if waiter != nil && waiter.future != nil {
			waiter.future.Complete(Result{Err: err})
		}
	}
}

func copyNodeIDs(in []ch.NodeID) []ch.NodeID {
	if len(in) == 0 {
		return nil
	}
	out := make([]ch.NodeID, len(in))
	copy(out, in)
	return out
}

// quorumDurableMatches returns per-voter durable proofs for rc's installed
// authority, or nil when replication is legacy, rc is not installed, or the
// proofs belong to another authority. It is a bounded in-memory copy.
func (r *Reactor) quorumDurableMatches(rc *runtimeChannel) map[ch.NodeID]uint64 {
	if r == nil || rc == nil || rc.state == nil || rc.quorumAuthority.ID == (replication.AuthorityID{}) {
		return nil
	}
	reader, ok := r.cfg.QuorumLog.(replication.DurableProgressReader)
	if !ok {
		return nil
	}
	authority, through, loaded := reader.DurableProgress(rc.state.Key)
	if !loaded || authority != rc.quorumAuthority.ID {
		return nil
	}
	return through
}

// quorumCommittedMatches returns per-voter committed checkpoint proofs for rc's
// installed authority, or nil when unsupported, uninstalled, or stale.
func (r *Reactor) quorumCommittedMatches(rc *runtimeChannel) map[ch.NodeID]uint64 {
	if r == nil || rc == nil || rc.state == nil || rc.quorumAuthority.ID == (replication.AuthorityID{}) {
		return nil
	}
	reader, ok := r.cfg.QuorumLog.(replication.DurableCommittedProgressReader)
	if !ok {
		return nil
	}
	authority, committed, loaded := reader.DurableCommittedProgress(rc.state.Key)
	if !loaded || authority != rc.quorumAuthority.ID {
		return nil
	}
	return committed
}
