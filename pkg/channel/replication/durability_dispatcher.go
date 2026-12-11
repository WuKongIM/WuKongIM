package replication

import (
	"context"
	"errors"
	"sync"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
)

const maxPooledHedgeTimers = 64

// hedgeTimer reuses one dispatcher-scoped AfterFunc timer across durable
// quorum rounds without allocating a timer or callback closure per round.
// Keeping timers scoped to batchingDurabilityDispatcher preserves
// testing/synctest bubbles.
type hedgeTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *durableRound
}

func (ht *hedgeTimer) arm(target *durableRound, d time.Duration) {
	ht.mu.Lock()
	ht.target = target
	if ht.t == nil {
		ht.t = time.AfterFunc(d, ht.fire)
	} else {
		ht.t.Reset(d)
	}
	ht.mu.Unlock()
}

func (ht *hedgeTimer) disarm() bool {
	ht.mu.Lock()
	stopped := ht.t != nil && ht.t.Stop()
	ht.target = nil
	ht.mu.Unlock()
	return stopped
}

func (ht *hedgeTimer) fire() {
	ht.mu.Lock()
	target := ht.target
	ht.target = nil
	ht.mu.Unlock()
	if target != nil {
		target.onHedge()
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
	ht.arm(target, delay)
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

func (d *batchingDurabilityDispatcher) submitReplicaWithMode(ctx context.Context, follower ch.NodeID, proposal durableProposal, complete func(durabilityCompletion), deferred bool, repairOnFailure bool) error {
	if d == nil || d.peers == nil || d.repairs == nil || complete == nil {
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
	finish := func(result ReplicateResult, err error) {
		if err != nil {
			if repairOnFailure {
				d.repairs.RecordFollowerRepair(followerRepairFor(proposal, follower, proposal.first))
			}
			completeObservedPeer(peerPhase, complete, durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: err})
			return
		}
		switch result.Status {
		case ReplicateDurable:
			completeObservedPeer(peerPhase, complete, durabilityCompletion{outcome: ch.AppendOutcomeDurable})
		case ReplicateAlreadyDurable:
			completeObservedPeer(peerPhase, complete, durabilityCompletion{outcome: ch.AppendOutcomeAlreadyDurable})
		case ReplicateNeedFrom:
			d.repairs.RecordFollowerRepair(followerRepairFor(proposal, follower, result.NeedFrom))
			completeObservedPeer(peerPhase, complete, durabilityCompletion{
				outcome: ch.AppendOutcomeDefinitelyNotWritten, err: errReplicaNeedsRepair,
				follower: follower, needFrom: result.NeedFrom,
			})
		case ReplicateStaleFence:
			if repairOnFailure {
				d.repairs.RecordFollowerRepair(followerRepairFor(proposal, follower, proposal.first))
			}
			completeObservedPeer(peerPhase, complete, durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: ch.ErrStaleMeta})
		case ReplicateConflict:
			if repairOnFailure {
				d.repairs.RecordFollowerRepair(followerRepairFor(proposal, follower, proposal.first))
			}
			completeObservedPeer(peerPhase, complete, durabilityCompletion{outcome: ch.AppendOutcomeConflict, err: ch.ErrLogConflict})
		case ReplicateBackpressured:
			if repairOnFailure {
				d.repairs.RecordFollowerRepair(followerRepairFor(proposal, follower, proposal.first))
			}
			completeObservedPeer(peerPhase, complete, durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: ch.ErrBackpressured})
		default:
			if repairOnFailure {
				d.repairs.RecordFollowerRepair(followerRepairFor(proposal, follower, proposal.first))
			}
			completeObservedPeer(peerPhase, complete, durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errPeerOutcomeUnknown})
		}
	}
	var err error
	if deferred {
		err = d.peers.submitDeferred(ctx, follower, request, finish)
	} else {
		err = d.peers.submit(ctx, follower, request, finish)
	}
	if err != nil {
		peerPhase.End(rpctrace.ResultFor(err))
	}
	if err != nil && repairOnFailure {
		d.repairs.RecordFollowerRepair(followerRepairFor(proposal, follower, proposal.first))
	}
	return err
}

// completeObservedPeer ends this original foreground peer interval before
// invoking downstream ownership callbacks. It never changes their outcome.
func completeObservedPeer(phase rpctrace.AppendPhaseEnd, complete func(durabilityCompletion), result durabilityCompletion) {
	phase.End(rpctrace.ResultFor(result.err))
	complete(result)
}
