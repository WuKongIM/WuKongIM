package replication

import (
	"context"
	"errors"
	"sync"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
)

const maxPooledHedgeTimers = 256

// hedgeTimer reuses one dispatcher-scoped AfterFunc timer across durable
// quorum rounds without allocating a timer or callback closure per round.
// Keeping timers scoped to batchingDurabilityDispatcher preserves
// testing/synctest bubbles. A two-party fired/disarmed handshake under mu
// guarantees ht returns to its pool exactly once even when fire() races or
// completes before disarm().
type hedgeTimer struct {
	mu       sync.Mutex
	t        *time.Timer
	target   *durableRound
	pool     hedgeTimerProvider
	fired    bool
	disarmed bool
}

func (ht *hedgeTimer) arm(target *durableRound, d time.Duration, pool hedgeTimerProvider) {
	ht.mu.Lock()
	ht.target = target
	ht.pool = pool
	ht.fired = false
	ht.disarmed = false
	if ht.t == nil {
		ht.t = time.AfterFunc(d, ht.fire)
	} else {
		ht.t.Reset(d)
	}
	ht.mu.Unlock()
}

// disarm returns true iff it prevented fire() from running (so the caller now
// owns and must release the round's hedge reference). When it returns false,
// fire() owns (or already released) that reference.
func (ht *hedgeTimer) disarm() bool {
	ht.mu.Lock()
	ht.disarmed = true
	if ht.fired {
		pool := ht.pool
		ht.pool = nil
		ht.mu.Unlock()
		if pool != nil {
			pool.releaseHedgeTimer(ht)
		}
		return false
	}
	if ht.t != nil && ht.t.Stop() {
		ht.target = nil
		pool := ht.pool
		ht.pool = nil
		ht.mu.Unlock()
		if pool != nil {
			pool.releaseHedgeTimer(ht)
		}
		return true
	}
	// Stop() returned false and fire() has not yet acquired mu; fire() will
	// observe disarmed==true, release ht to pool, and release target's ref.
	ht.mu.Unlock()
	return false
}

func (ht *hedgeTimer) fire() {
	ht.mu.Lock()
	ht.fired = true
	target := ht.target
	ht.target = nil
	disarmed := ht.disarmed
	var pool hedgeTimerProvider
	if disarmed {
		pool = ht.pool
		ht.pool = nil
	}
	ht.mu.Unlock()
	if pool != nil {
		pool.releaseHedgeTimer(ht)
	}
	if target != nil {
		if disarmed {
			target.releaseRef()
		} else {
			target.onHedgeFromTimer()
		}
	}
}

type hedgeTimerProvider interface {
	acquireHedgeTimer(time.Duration, *durableRound) *hedgeTimer
	releaseHedgeTimer(*hedgeTimer)
}

var errReplicaNeedsRepair = errors.New("channel replication: follower needs repair")

type localDurabilitySubmitter interface {
	submitLocal(context.Context, durableProposal, func(durabilityCompletion)) error
}

type localRoundSubmitter interface {
	submitLocalRound(context.Context, *durableProposal, *durableRound) error
}

// followerRepairSink synchronously transfers one exact gap to a lifecycle
// owner. Implementations must coalesce by Channel/follower within fixed
// membership bounds and must not block the peer completion owner.
type followerRepairSink interface {
	RecordFollowerRepair(followerRepair)
}

// batchingDurabilityDispatcher keeps local durability and peer transport as
// separate adapters while presenting one commit-round admission surface.
type batchingDurabilityDispatcher struct {
	ownerContext      context.Context
	local             localDurabilitySubmitter
	peers             *peerBatcher
	repairs           followerRepairSink
	hedgeDelay        time.Duration
	hedgeTimerMu      sync.Mutex
	hedgeTimersClosed bool
	hedgeTimers       []*hedgeTimer
}

func (d *batchingDurabilityDispatcher) acquireHedgeTimer(delay time.Duration, target *durableRound) *hedgeTimer {
	var ht *hedgeTimer
	d.hedgeTimerMu.Lock()
	if n := len(d.hedgeTimers); n > 0 {
		ht = d.hedgeTimers[n-1]
		d.hedgeTimers[n-1] = nil
		d.hedgeTimers = d.hedgeTimers[:n-1]
	}
	d.hedgeTimerMu.Unlock()
	if ht == nil {
		ht = &hedgeTimer{}
	}
	ht.arm(target, delay, d)
	return ht
}

func (d *batchingDurabilityDispatcher) releaseHedgeTimer(ht *hedgeTimer) {
	if d == nil || ht == nil {
		return
	}
	d.hedgeTimerMu.Lock()
	if !d.hedgeTimersClosed && len(d.hedgeTimers) < maxPooledHedgeTimers {
		d.hedgeTimers = append(d.hedgeTimers, ht)
	}
	d.hedgeTimerMu.Unlock()
}

func (d *batchingDurabilityDispatcher) closeHedgeTimers() {
	if d == nil {
		return
	}
	d.hedgeTimerMu.Lock()
	d.hedgeTimersClosed = true
	d.hedgeTimers = nil
	d.hedgeTimerMu.Unlock()
}

func (d *batchingDurabilityDispatcher) submitLocal(ctx context.Context, proposal durableProposal, complete func(durabilityCompletion)) error {
	if d == nil || d.ownerContext == nil || d.local == nil {
		return ch.ErrInvalidConfig
	}
	if err := d.ownerContext.Err(); err != nil {
		return err
	}
	return d.local.submitLocal(rpctrace.Copy(d.ownerContext, ctx), proposal, complete)
}

func (d *batchingDurabilityDispatcher) submitReplica(ctx context.Context, follower ch.NodeID, proposal durableProposal, complete func(durabilityCompletion)) error {
	return d.submitReplicaWithMode(ctx, follower, proposal, complete, false, true)
}

func (d *batchingDurabilityDispatcher) replicaHedgeDelay() time.Duration {
	if d == nil || d.hedgeDelay <= 0 {
		return defaultRuntimeReplicaHedge
	}
	return d.hedgeDelay
}

func (d *batchingDurabilityDispatcher) submitReplicaHedged(ctx context.Context, follower ch.NodeID, proposal durableProposal, complete func(durabilityCompletion)) error {
	return d.submitReplicaWithMode(ctx, follower, proposal, complete, false, true)
}

func (d *batchingDurabilityDispatcher) submitReplicaDeferred(ctx context.Context, follower ch.NodeID, proposal durableProposal, complete func(durabilityCompletion)) error {
	return d.submitReplicaWithMode(ctx, follower, proposal, complete, true, true)
}

type proposalPtrDurabilityDispatcher interface {
	submitLocalRound(ctx context.Context, proposal *durableProposal, round *durableRound) error
	submitReplicaRound(ctx context.Context, follower ch.NodeID, proposal *durableProposal, round *durableRound, mode roundWriteMode) error
	canRecycleRound() bool
}

// canRecycleRound reports whether peer exchange synchronously encodes and does
// not retain ReplicateRequest.Records pointers after completion, making pooled
// durableRound reuse (and its inlineRecord backing) safe.
func (d *batchingDurabilityDispatcher) canRecycleRound() bool {
	if d == nil || d.peers == nil {
		return false
	}
	_, nonRetainingLink := d.peers.cfg.Link.(peerExchangeIntoLink)
	return nonRetainingLink
}

func (d *batchingDurabilityDispatcher) submitLocalRound(ctx context.Context, proposal *durableProposal, round *durableRound) error {
	if d == nil || d.ownerContext == nil || d.local == nil || proposal == nil || round == nil {
		return ch.ErrInvalidConfig
	}
	if err := d.ownerContext.Err(); err != nil {
		return err
	}
	localCtx := rpctrace.Copy(d.ownerContext, ctx)
	if lr, ok := d.local.(localRoundSubmitter); ok {
		return lr.submitLocalRound(localCtx, proposal, round)
	}
	return d.local.submitLocal(localCtx, *proposal, func(c durabilityCompletion) { round.onResult(round.local, c) })
}

// replicaFinishCallback pools the ReplicateResult callback closure passed to
// peerBatcher, eliminating per-follower durableProposal value copies and closure
// allocations on the hot quorum write path.
type replicaFinishCallback struct {
	d               *batchingDurabilityDispatcher
	proposal        *durableProposal
	follower        ch.NodeID
	peerPhase       rpctrace.AppendPhaseEnd
	repairOnFailure bool
	round           *durableRound
	deferred        bool
	complete        func(durabilityCompletion)
	fn              func(ReplicateResult, error)
}

var replicaFinishPool sync.Pool

func acquireReplicaFinishCallback(
	d *batchingDurabilityDispatcher,
	proposal *durableProposal,
	follower ch.NodeID,
	peerPhase rpctrace.AppendPhaseEnd,
	repairOnFailure bool,
	round *durableRound,
	deferred bool,
	complete func(durabilityCompletion),
) *replicaFinishCallback {
	var cb *replicaFinishCallback
	if raw := replicaFinishPool.Get(); raw != nil {
		cb = raw.(*replicaFinishCallback)
	} else {
		cb = &replicaFinishCallback{}
		cb.fn = cb.handle
	}
	cb.d = d
	cb.proposal = proposal
	cb.follower = follower
	cb.peerPhase = peerPhase
	cb.repairOnFailure = repairOnFailure
	cb.round = round
	cb.deferred = deferred
	cb.complete = complete
	return cb
}

func releaseReplicaFinishCallback(cb *replicaFinishCallback) {
	if cb == nil {
		return
	}
	var zeroPhase rpctrace.AppendPhaseEnd
	cb.d = nil
	cb.proposal = nil
	cb.follower = 0
	cb.peerPhase = zeroPhase
	cb.repairOnFailure = false
	cb.round = nil
	cb.deferred = false
	cb.complete = nil
	replicaFinishPool.Put(cb)
}

func (cb *replicaFinishCallback) handle(result ReplicateResult, err error) {
	d := cb.d
	proposal := cb.proposal
	follower := cb.follower
	peerPhase := cb.peerPhase
	repairOnFailure := cb.repairOnFailure
	round := cb.round
	deferred := cb.deferred
	complete := cb.complete
	releaseReplicaFinishCallback(cb)

	var comp durabilityCompletion
	if err != nil {
		if repairOnFailure {
			d.repairs.RecordFollowerRepair(followerRepairFor(*proposal, follower, proposal.first))
		}
		comp = durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: err}
	} else {
		switch result.Status {
		case ReplicateDurable:
			comp = durabilityCompletion{outcome: ch.AppendOutcomeDurable}
		case ReplicateAlreadyDurable:
			comp = durabilityCompletion{outcome: ch.AppendOutcomeAlreadyDurable}
		case ReplicateNeedFrom:
			d.repairs.RecordFollowerRepair(followerRepairFor(*proposal, follower, result.NeedFrom))
			comp = durabilityCompletion{
				outcome: ch.AppendOutcomeDefinitelyNotWritten, err: errReplicaNeedsRepair,
				follower: follower, needFrom: result.NeedFrom,
			}
		case ReplicateStaleFence:
			if repairOnFailure {
				d.repairs.RecordFollowerRepair(followerRepairFor(*proposal, follower, proposal.first))
			}
			comp = durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: ch.ErrStaleMeta}
		case ReplicateConflict:
			if repairOnFailure {
				d.repairs.RecordFollowerRepair(followerRepairFor(*proposal, follower, proposal.first))
			}
			comp = durabilityCompletion{outcome: ch.AppendOutcomeConflict, err: ch.ErrLogConflict}
		case ReplicateBackpressured:
			if repairOnFailure {
				d.repairs.RecordFollowerRepair(followerRepairFor(*proposal, follower, proposal.first))
			}
			comp = durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: ch.ErrBackpressured}
		default:
			if repairOnFailure {
				d.repairs.RecordFollowerRepair(followerRepairFor(*proposal, follower, proposal.first))
			}
			comp = durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errPeerOutcomeUnknown}
		}
	}
	peerPhase.End(rpctrace.ResultFor(comp.err))
	if round != nil {
		if deferred {
			round.onDeferredResult(follower, comp)
		} else {
			round.onResult(follower, comp)
		}
		return
	}
	if complete != nil {
		complete(comp)
	}
}

func (d *batchingDurabilityDispatcher) submitReplicaRound(ctx context.Context, follower ch.NodeID, proposal *durableProposal, round *durableRound, mode roundWriteMode) error {
	if proposal == nil || round == nil {
		return ch.ErrInvalidConfig
	}
	return d.submitReplicaPtr(ctx, follower, proposal, round, nil, mode == roundWriteDeferred, true)
}

func (d *batchingDurabilityDispatcher) submitReplicaWithMode(ctx context.Context, follower ch.NodeID, proposal durableProposal, complete func(durabilityCompletion), deferred bool, repairOnFailure bool) error {
	if complete == nil {
		return ch.ErrInvalidConfig
	}
	return d.submitReplicaPtr(ctx, follower, &proposal, nil, complete, deferred, repairOnFailure)
}

func (d *batchingDurabilityDispatcher) submitReplicaPtr(ctx context.Context, follower ch.NodeID, proposal *durableProposal, round *durableRound, complete func(durabilityCompletion), deferred bool, repairOnFailure bool) error {
	if d == nil || d.peers == nil || d.repairs == nil || proposal == nil || (round == nil && complete == nil) {
		return ch.ErrInvalidConfig
	}
	request := ReplicateRequest{
		ChannelKey:                proposal.channelKey,
		ChannelID:                 proposal.channelID,
		Leader:                    proposal.leader,
		Follower:                  follower,
		Manifest:                  proposal.manifest,
		Records:                   proposal.records,
		Committed:                 proposal.committed,
		ServerAllocatedMessageIDs: proposal.serverAllocatedMessageIDs,
		Writer:                    proposal.writer,
	}
	var peerPhase rpctrace.AppendPhaseEnd
	if !deferred {
		peerPhase = rpctrace.BeginAppendPhase(ctx, rpctrace.StageChannelPeerWait)
	}
	cb := acquireReplicaFinishCallback(d, proposal, follower, peerPhase, repairOnFailure, round, deferred, complete)
	var err error
	if deferred {
		err = d.peers.submitDeferred(ctx, follower, request, cb.fn)
	} else {
		err = d.peers.submit(ctx, follower, request, cb.fn)
	}
	if err != nil {
		releaseReplicaFinishCallback(cb)
		peerPhase.End(rpctrace.ResultFor(err))
	}
	if err != nil && repairOnFailure {
		d.repairs.RecordFollowerRepair(followerRepairFor(*proposal, follower, proposal.first))
	}
	return err
}

// completeObservedPeer ends this original foreground peer interval before
// invoking downstream ownership callbacks. It never changes their outcome.
func completeObservedPeer(phase rpctrace.AppendPhaseEnd, complete func(durabilityCompletion), result durabilityCompletion) {
	phase.End(rpctrace.ResultFor(result.err))
	complete(result)
}
