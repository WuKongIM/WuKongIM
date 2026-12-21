package replication

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
)

type roundWriteMode uint8

const (
	roundWriteDirect roundWriteMode = iota
	roundWriteHedge
	roundWriteDeferred
)

type roundWrite struct {
	voter ch.NodeID
	mode  roundWriteMode
}

const (
	inlineRoundVoters    = 8
	inlineRoundFollowers = 4
)

func noopDurabilityCompletion(durabilityCompletion) {}

var durableRoundPool sync.Pool

func acquireDurableRound() *durableRound {
	if raw := durableRoundPool.Get(); raw != nil {
		return raw.(*durableRound)
	}
	r := &durableRound{}
	r.cancelFn = r.cancel
	return r
}

func recycleDurableRound(r *durableRound) {
	cancelFn := r.cancelFn
	*r = durableRound{cancelFn: cancelFn}
	durableRoundPool.Put(r)
}

// detachedRoundContext mirrors context.WithoutCancel using a pointer receiver
// embedded inside durableRound so Value(key) lookups (such as rpctrace.Copy)
// forward directly to parent without boxing a 16-byte withoutCancelCtx value on
// every lookup. Because Done() is nil, derived child contexts never attach to
// parent cancellation.
type detachedRoundContext struct {
	parent context.Context
}

func (c *detachedRoundContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *detachedRoundContext) Done() <-chan struct{}       { return nil }
func (c *detachedRoundContext) Err() error                  { return nil }
func (c *detachedRoundContext) Value(key any) any           { return c.parent.Value(key) }

// durableRound advances only on completion, cancellation or its single hedge
// timer. Callers must retain bounded admission until the terminal callback returns.
// It creates no goroutine that waits for an individual proposal's durability.
type durableRound struct {
	// mu protects protocol progress, callback ownership, refcount and cancellation fences.
	mu sync.Mutex
	// ctx controls the caller result; workCtx keeps admitted writes independent.
	ctx, workCtx context.Context
	detachedCtx  detachedRoundContext
	local        ch.NodeID
	quorum       int
	proposal     durableProposal
	// inlineRecord detaches single-record proposals from sequencer scratch so
	// trailing followers and late proofs never alias channel state.
	inlineRecord          [1]ch.Record
	dispatcher            durabilityDispatcher
	followers             []ch.NodeID
	followersBuf          [inlineRoundFollowers]ch.NodeID
	nextFollower, pending int
	// votersBuf + completedMask admit at most one proof per voter without
	// allocating a map for typical clusters (<= 8 voters); completed handles
	// larger voter sets or synthetic out-of-set voter callbacks.
	votersBuf             [inlineRoundVoters]ch.NodeID
	voterCount            uint8
	completedMask         uint8
	completed             map[ch.NodeID]bool
	result                durableRoundResult
	conflict, localFailed bool
	// stale records a definitely-unwritten vote refused for a newer authority
	// (a follower's stale fence or this replica's own authority promise).
	stale bool
	// dispatching fences callbacks against submissions that have been planned but
	// have not yet transferred ownership to the local/peer dispatcher.
	dispatching                   int
	starting, terminal, delivered bool
	terminalErr                   error
	// refs counts live owners of this round (startDurableRoundInternal + every
	// dispatched write). A poolable round is recycled only once refs reaches 0
	// after terminal delivery and clean timer/cancel disarm.
	refs     int32
	poolable bool
	// complete is published outside mu after every planned dispatch returns.
	complete func(durableRoundResult, error)
	// commitLog, commitState, commitAuthority, commitComplete, commitReceiver
	// avoid allocating a per-commit closure capturing durableProposal on
	// quorumLog.SubmitCommit / SubmitCommitReceiver.
	commitLog              *quorumLog
	commitState            *quorumChannel
	commitAuthority        AuthorityID
	commitClearOnUnwritten bool
	commitComplete         func(Receipt, error)
	commitReceiver         CommitReceiver
	// proofs or (progress, proofAuthority), when set, receives every voter's
	// exact durable proof, including late and trailing (deferred) writes that no
	// longer affect the result.
	proofs         durableProofSink
	progress       *durableProgress
	proofAuthority AuthorityID
	// Terminal publication stops both bounded asynchronous wakeup sources.
	hedgeStopped   bool
	hedge          *time.Timer
	hedgeTimer     *hedgeTimer
	hedgeTimerPool hedgeTimerProvider
	stopCancel     func() bool
	// cancelHub/cancelPrev/cancelNext/cancelLinked register this round on a
	// long-lived *cancelHubContext intrusively without per-round AfterFunc allocs.
	cancelHub    *cancelHubContext
	cancelPrev   *durableRound
	cancelNext   *durableRound
	cancelLinked bool
	// cancelFn is pre-bound once per pooled durableRound (to r.cancel) so
	// context.AfterFunc never allocates a per-round method value closure.
	// Recycling is disabled whenever !stopCancel() or cancel() runs.
	cancelFn func()
	// leasedPayloads records whether startDurableRoundInternal retained a
	// PayloadLease reference on one or more records in proposal.records.
	leasedPayloads bool
	// durableResolved records whether the round reached a durable terminal
	// outcome (AppendOutcomeDurable with nil error). Retained PayloadLeases are
	// released when refs reaches 0 only on durable resolution so non-durable
	// pending rounds can never race with slab reuse.
	durableResolved bool
}

// startDurableRound returns after initial dispatch, transferring exactly one
// terminal callback on nil error. Admission rejection invokes no callback.
func startDurableRound(ctx context.Context, local ch.NodeID, voters []ch.NodeID, quorum int, proposal durableProposal, dispatcher durabilityDispatcher, proofs durableProofSink, complete func(durableRoundResult, error)) error {
	return startDurableRoundInternal(nil, ctx, local, voters, quorum, proposal, dispatcher, proofs, nil, AuthorityID{}, complete, nil, nil, false, nil, nil)
}

func startDurableRoundWithProgress(ctx context.Context, local ch.NodeID, voters []ch.NodeID, quorum int, proposal durableProposal, dispatcher durabilityDispatcher, progress *durableProgress, authority AuthorityID, complete func(durableRoundResult, error)) error {
	return startDurableRoundInternal(nil, ctx, local, voters, quorum, proposal, dispatcher, nil, progress, authority, complete, nil, nil, false, nil, nil)
}

func startDurableRoundForCommit(preacquired *durableRound, ctx context.Context, log *quorumLog, state *quorumChannel, authority AuthorityID, voters []ch.NodeID, quorum int, proposal durableProposal, clearOnUnwritten bool, complete func(Receipt, error), receiver CommitReceiver) error {
	return startDurableRoundInternal(preacquired, ctx, log.cfg.Local, voters, quorum, proposal, log.cfg.Durability, nil, &state.progress, authority, nil, log, state, clearOnUnwritten, complete, receiver)
}

func startDurableRoundInternal(
	preacquired *durableRound,
	ctx context.Context,
	local ch.NodeID,
	voters []ch.NodeID,
	quorum int,
	proposal durableProposal,
	dispatcher durabilityDispatcher,
	proofs durableProofSink,
	progress *durableProgress,
	proofAuthority AuthorityID,
	complete func(durableRoundResult, error),
	commitLog *quorumLog,
	commitState *quorumChannel,
	commitClearOnUnwritten bool,
	commitComplete func(Receipt, error),
	commitReceiver CommitReceiver,
) error {
	recyclePreacquired := func() {
		if preacquired != nil {
			recycleDurableRound(preacquired)
		}
	}
	hasCommitTarget := commitLog != nil && commitState != nil && (commitComplete != nil || commitReceiver != nil)
	if ctx == nil || dispatcher == nil || (complete == nil && !hasCommitTarget) || local == 0 || quorum <= 0 || len(voters) == 0 || quorum > len(voters) {
		recyclePreacquired()
		return ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		recyclePreacquired()
		return err
	}
	var (
		votersBuf     [inlineRoundVoters]ch.NodeID
		voterCount    uint8
		followersBuf  [inlineRoundFollowers]ch.NodeID
		followerCount int
		heapFollowers []ch.NodeID
		completed     map[ch.NodeID]bool
		seenLocal     bool
	)
	if len(voters) <= inlineRoundVoters {
		useInlineFollowers := len(voters)-1 <= inlineRoundFollowers
		if !useInlineFollowers {
			heapFollowers = make([]ch.NodeID, 0, len(voters)-1)
		}
		for i, v := range voters {
			if v == 0 {
				recyclePreacquired()
				return ch.ErrInvalidConfig
			}
			for j := 0; j < i; j++ {
				if votersBuf[j] == v {
					recyclePreacquired()
					return ch.ErrInvalidConfig
				}
			}
			votersBuf[i] = v
			if v == local {
				seenLocal = true
			} else if useInlineFollowers {
				followersBuf[followerCount] = v
				followerCount++
			} else {
				heapFollowers = append(heapFollowers, v)
			}
		}
		voterCount = uint8(len(voters))
	} else {
		seen := make(map[ch.NodeID]bool, len(voters))
		heapFollowers = make([]ch.NodeID, 0, len(voters)-1)
		for _, v := range voters {
			if v == 0 || seen[v] {
				recyclePreacquired()
				return ch.ErrInvalidConfig
			}
			seen[v] = true
			if v == local {
				seenLocal = true
			} else {
				heapFollowers = append(heapFollowers, v)
			}
		}
		completed = make(map[ch.NodeID]bool, len(voters))
	}
	if !seenLocal {
		recyclePreacquired()
		return ch.ErrInvalidConfig
	}
	if heapFollowers == nil {
		if followerCount > 1 {
			start := preferredFollowerIndex(proposal.channelKey, followerCount)
			if start > 0 {
				if followerCount == 2 {
					followersBuf[0], followersBuf[1] = followersBuf[1], followersBuf[0]
				} else {
					s := followersBuf[:followerCount]
					slices.Reverse(s[:start])
					slices.Reverse(s[start:])
					slices.Reverse(s)
				}
			}
		}
	} else if len(heapFollowers) > 1 {
		start := preferredFollowerIndex(proposal.channelKey, len(heapFollowers))
		if start > 0 {
			if len(heapFollowers) == 2 {
				heapFollowers[0], heapFollowers[1] = heapFollowers[1], heapFollowers[0]
			} else {
				slices.Reverse(heapFollowers[:start])
				slices.Reverse(heapFollowers[start:])
				slices.Reverse(heapFollowers)
			}
		}
	}
	ptrDisp, hasPtrDisp := dispatcher.(proposalPtrDurabilityDispatcher)
	r := preacquired
	if r == nil {
		r = acquireDurableRound()
	}
	r.ctx = ctx
	if ctx.Done() != nil {
		r.detachedCtx.parent = ctx
		r.workCtx = &r.detachedCtx
	} else {
		r.workCtx = ctx
	}
	r.local = local
	r.quorum = quorum
	r.proposal = proposal.freeze()
	if len(r.proposal.records) == 1 && (preacquired == nil || &r.proposal.records[0] != &r.inlineRecord[0]) {
		r.inlineRecord[0] = r.proposal.records[0]
		r.proposal.records = r.inlineRecord[:1]
	}
	for i := range r.proposal.records {
		if lease := r.proposal.records[i].PayloadLease; lease != nil {
			if lease.RetainPayload() {
				r.leasedPayloads = true
			} else {
				r.proposal.records[i].PayloadLease = nil
			}
		}
	}
	r.dispatcher = dispatcher
	r.votersBuf = votersBuf
	r.voterCount = voterCount
	r.completed = completed
	r.result = durableRoundResult{outcome: ch.AppendOutcomeDefinitelyNotWritten}
	r.starting = true
	r.refs = 1
	r.poolable = hasPtrDisp && ptrDisp.canRecycleRound()
	r.complete = complete
	r.commitLog = commitLog
	r.commitState = commitState
	r.commitAuthority = proofAuthority
	r.commitClearOnUnwritten = commitClearOnUnwritten
	r.commitComplete = commitComplete
	r.commitReceiver = commitReceiver
	r.proofs = proofs
	r.progress = progress
	r.proofAuthority = proofAuthority
	if heapFollowers == nil {
		r.followersBuf = followersBuf
		r.followers = r.followersBuf[:followerCount]
	} else {
		r.followers = heapFollowers
	}
	var initialWritesBuf [4]roundWrite
	writes := initialWritesBuf[:0]
	writes = append(writes, r.reserveLocked(local, roundWriteDirect))
	for r.nextFollower < len(r.followers) && r.nextFollower < quorum-1 {
		writes = append(writes, r.reserveLocked(r.followers[r.nextFollower], roundWriteDirect))
		r.nextFollower++
	}
	r.dispatch(writes)
	r.mu.Lock()
	var hedgeNow bool
	if !r.terminal {
		if ctx.Done() != nil {
			if hub, ok := ctx.(*cancelHubContext); ok {
				if !hub.registerRound(r) {
					r.poolable = false
					r.result.outcome = ch.AppendOutcomeUnknown
					r.terminal = true
					r.terminalErr = ctx.Err()
					if r.terminalErr == nil {
						r.terminalErr = context.Canceled
					}
					r.stopHedgeLocked()
				}
			} else {
				r.stopCancel = context.AfterFunc(ctx, r.cancelFn)
			}
		}
		if !r.terminal {
			if h, ok := dispatcher.(hedgedReplicaDispatcher); ok && !r.hedgeStopped && r.nextFollower < len(r.followers) {
				if delay := h.replicaHedgeDelay(); delay > 0 {
					if tp, ok := dispatcher.(hedgeTimerProvider); ok {
						// Reserve a round reference owned by the armed hedgeTimer;
						// released either by stopHedgeLocked (when Stop() prevents
						// fire) or by hedgeTimer.fire().
						r.refs++
						r.hedgeTimerPool = tp
						r.hedgeTimer = tp.acquireHedgeTimer(delay, r)
					} else {
						r.poolable = false
						r.hedge = time.AfterFunc(delay, r.onHedge)
					}
				} else {
					hedgeNow = true
				}
			}
		}
	}
	r.starting = false
	deliver, finish, res, finishErr := r.finishLocked()
	r.mu.Unlock()
	r.deliverTerminal(deliver, finish, res, finishErr)
	if hedgeNow {
		r.onHedge()
	}
	r.releaseRef()
	return nil
}

func (r *durableRound) releaseRef() {
	r.mu.Lock()
	r.releaseRefLocked()
}

func (r *durableRound) releaseRefLocked() {
	r.refs--
	releaseLeases := r.refs == 0 && r.delivered && r.leasedPayloads
	durable := r.durableResolved
	if releaseLeases {
		r.leasedPayloads = false
	}
	recycle := r.refs == 0 && r.poolable && r.delivered
	r.mu.Unlock()
	if releaseLeases && durable {
		for i := range r.proposal.records {
			if lease := r.proposal.records[i].PayloadLease; lease != nil {
				lease.ReleasePayload()
			}
		}
	}
	if recycle {
		recycleDurableRound(r)
	}
}

func (r *durableRound) deliverTerminal(deliver bool, completeFn func(durableRoundResult, error), res durableRoundResult, finishErr error) {
	if !deliver {
		return
	}
	defer r.releaseRef()
	if completeFn != nil {
		completeFn(res, finishErr)
		return
	}
	if r.commitLog != nil {
		decisionPhase := rpctrace.BeginAppendPhase(r.ctx, rpctrace.StageChannelQuorumDecision)
		r.commitState.mu.Lock()
		var receipt Receipt
		err := finishErr
		if r.commitState.authority.ID != r.commitAuthority {
			err = ch.ErrStaleMeta
		} else {
			receipt, err = r.commitLog.resolveRoundLocked(r.workCtx, r.commitState, r.proposal, res, err, r.commitClearOnUnwritten)
		}
		r.commitState.inflight = false
		r.commitState.mu.Unlock()
		if err != nil {
			r.mu.Lock()
			r.durableResolved = false
			r.mu.Unlock()
		}
		decisionPhase.End(rpctrace.ResultFor(err))
		if r.commitReceiver != nil {
			r.commitReceiver.CompleteCommit(receipt, err)
		} else {
			r.commitComplete(receipt, err)
		}
	}
}

func (r *durableRound) markCompletedLocked(voter ch.NodeID) bool {
	if r.voterCount > 0 {
		for i := uint8(0); i < r.voterCount; i++ {
			if r.votersBuf[i] == voter {
				bit := uint8(1) << i
				if r.completedMask&bit != 0 {
					return true
				}
				r.completedMask |= bit
				return false
			}
		}
	}
	if r.completed == nil {
		r.completed = make(map[ch.NodeID]bool, 1)
	}
	if r.completed[voter] {
		return true
	}
	r.completed[voter] = true
	return false
}

func (r *durableRound) reserveLocked(voter ch.NodeID, mode roundWriteMode) roundWrite {
	r.pending++
	r.dispatching++
	r.refs++
	return roundWrite{voter: voter, mode: mode}
}

func (r *durableRound) stopHedgeLocked() {
	r.hedgeStopped = true
	if r.hedge != nil {
		r.poolable = false
		r.hedge.Stop()
		r.hedge = nil
	}
	if r.hedgeTimer != nil {
		ht := r.hedgeTimer
		r.hedgeTimer = nil
		r.hedgeTimerPool = nil
		if ht.disarm() {
			// Stop() prevented fire(); reclaim the hedge timer's reference.
			// Callers holding their own ref (or non-poolable cancel) will
			// handle final release.
			r.refs--
		}
	}
}

func (r *durableRound) remainingLocked(mode roundWriteMode, dst []roundWrite) []roundWrite {
	r.stopHedgeLocked()
	rem := len(r.followers) - r.nextFollower
	if rem <= 0 {
		return nil
	}
	writes := dst[:0]
	if cap(writes) < rem {
		writes = make([]roundWrite, 0, rem)
	}
	for r.nextFollower < len(r.followers) {
		writes = append(writes, r.reserveLocked(r.followers[r.nextFollower], mode))
		r.nextFollower++
	}
	return writes
}

// dispatch never holds the round mutex across dependency or terminal callbacks;
// inline completions can therefore advance the same state machine safely.
func (r *durableRound) dispatch(writes []roundWrite) {
	ptrDisp, hasPtrDisp := r.dispatcher.(proposalPtrDurabilityDispatcher)
	for _, write := range writes {
		if hasPtrDisp {
			if write.voter == r.local {
				if err := r.submitLocalRound(ptrDisp); err != nil {
					r.onResult(write.voter, durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: err})
				}
			} else if err := r.submitReplicaRound(ptrDisp, write); err != nil {
				if write.mode == roundWriteDeferred {
					r.onDeferredResult(write.voter, durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: err})
				} else {
					r.onResult(write.voter, durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: err})
				}
			}
			r.mu.Lock()
			r.dispatching--
			deliver, finish, res, finishErr := r.finishLocked()
			r.mu.Unlock()
			r.deliverTerminal(deliver, finish, res, finishErr)
			continue
		}
		if write.mode == roundWriteDeferred {
			if d, ok := r.dispatcher.(deferredReplicaDispatcher); ok {
				if err := r.submitDeferred(d, write); err != nil {
					r.onDeferredResult(write.voter, durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: err})
				}
				r.mu.Lock()
				r.dispatching--
				deliver, finish, res, finishErr := r.finishLocked()
				r.mu.Unlock()
				r.deliverTerminal(deliver, finish, res, finishErr)
				continue
			}
		}
		done := func(c durabilityCompletion) { r.onResult(write.voter, c) }
		err := r.submit(write, done)
		if err != nil {
			done(durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: err})
		}
		r.mu.Lock()
		r.dispatching--
		deliver, finish, res, finishErr := r.finishLocked()
		r.mu.Unlock()
		r.deliverTerminal(deliver, finish, res, finishErr)
	}
}

func (r *durableRound) submitLocalRound(d proposalPtrDurabilityDispatcher) (err error) {
	defer func() {
		if recover() != nil {
			err = nil
			r.onResult(r.local, durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errPeerOutcomeUnknown})
		}
	}()
	return d.submitLocalRound(r.workCtx, &r.proposal, r)
}

func (r *durableRound) submitReplicaRound(d proposalPtrDurabilityDispatcher, write roundWrite) (err error) {
	defer func() {
		if recover() != nil {
			err = nil
			if write.mode == roundWriteDeferred {
				r.onDeferredResult(write.voter, durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errPeerOutcomeUnknown})
			} else {
				r.onResult(write.voter, durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errPeerOutcomeUnknown})
			}
		}
	}()
	return d.submitReplicaRound(r.workCtx, write.voter, &r.proposal, r, write.mode)
}

func (r *durableRound) submitDeferred(d deferredReplicaDispatcher, write roundWrite) (err error) {
	defer func() {
		if recover() != nil {
			err = nil
			r.onDeferredResult(write.voter, durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errPeerOutcomeUnknown})
		}
	}()
	cb := noopDurabilityCompletion
	if r.progress != nil || r.proofs != nil || r.leasedPayloads {
		voter := write.voter
		cb = func(c durabilityCompletion) { r.onDeferredResult(voter, c) }
	}
	return d.submitReplicaDeferred(r.workCtx, write.voter, r.proposal, cb)
}

// submit transfers one write to its dispatcher. A dispatcher panic leaves
// ownership ambiguous, so it becomes an unknown voter result, never a proof.
func (r *durableRound) submit(write roundWrite, done func(durabilityCompletion)) (err error) {
	defer func() {
		if recover() != nil {
			err = nil
			done(durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errPeerOutcomeUnknown})
		}
	}()
	{
		switch {
		case write.voter == r.local:
			err = r.dispatcher.submitLocal(r.workCtx, r.proposal, done)
		case write.mode == roundWriteHedge:
			err = r.dispatcher.(hedgedReplicaDispatcher).submitReplicaHedged(r.workCtx, write.voter, r.proposal, done)
		default:
			err = r.dispatcher.submitReplica(r.workCtx, write.voter, r.proposal, done)
		}
	}
	return err
}

func (r *durableRound) onHedge() {
	r.mu.Lock()
	r.poolable = false
	if r.terminal || r.hedgeStopped || r.nextFollower >= len(r.followers) {
		r.mu.Unlock()
		return
	}
	r.stopHedgeLocked()
	var writeBuf [1]roundWrite
	writeBuf[0] = r.reserveLocked(r.followers[r.nextFollower], roundWriteHedge)
	r.nextFollower++
	r.mu.Unlock()
	r.dispatch(writeBuf[:])
}

// onHedgeFromTimer runs on the pooled hedgeTimer callback, which owns +1 ref
// on r. Because ref-counting fences recycling until after dispatch returns,
// firing a hedge timer keeps r eligible for pooling.
func (r *durableRound) onHedgeFromTimer() {
	r.mu.Lock()
	if r.terminal || r.hedgeStopped || r.nextFollower >= len(r.followers) {
		r.stopHedgeLocked()
		r.releaseRefLocked()
		return
	}
	r.stopHedgeLocked()
	var writeBuf [1]roundWrite
	writeBuf[0] = r.reserveLocked(r.followers[r.nextFollower], roundWriteHedge)
	r.nextFollower++
	r.mu.Unlock()
	r.dispatch(writeBuf[:])
	r.releaseRef()
}

func (r *durableRound) cancel() {
	r.mu.Lock()
	r.poolable = false
	if r.terminal {
		r.mu.Unlock()
		return
	}
	var writesBuf [4]roundWrite
	writes := r.remainingLocked(roundWriteDirect, writesBuf[:0])
	r.result.outcome = ch.AppendOutcomeUnknown
	r.terminal = true
	r.terminalErr = r.ctx.Err()
	deliver, finish, res, finishErr := r.finishLocked()
	r.mu.Unlock()
	r.dispatch(writes)
	r.deliverTerminal(deliver, finish, res, finishErr)
}

// onDeferredResult records a trailing follower's exact proof and releases its
// write reference on the pooled durableRound.
func (r *durableRound) onDeferredResult(voter ch.NodeID, c durabilityCompletion) {
	r.reportProof(voter, c)
	r.mu.Lock()
	if r.markCompletedLocked(voter) {
		r.mu.Unlock()
		return
	}
	r.releaseRefLocked()
}

// onResult validates each distinct voter proof before advancing quorum. Late or
// repeated callbacks cannot increase the vote count or publish another result.
func (r *durableRound) onResult(voter ch.NodeID, c durabilityCompletion) {
	r.reportProof(voter, c)
	r.mu.Lock()
	if r.markCompletedLocked(voter) {
		r.mu.Unlock()
		return
	}
	if r.terminal {
		r.releaseRefLocked()
		return
	}
	r.pending--
	local := voter == r.local
	repair := c.follower != 0 || c.needFrom != 0
	validRepair := repair && !local && c.follower == voter && c.needFrom > 0 && c.outcome == ch.AppendOutcomeDefinitelyNotWritten && errors.Is(c.err, errReplicaNeedsRepair)
	if !c.outcome.Valid() || (c.outcome.Durable() && c.err != nil) || (!c.outcome.Durable() && c.err == nil) || (repair && !validRepair) {
		c = durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errPeerOutcomeUnknown}
	} else if validRepair {
		r.result.repairs = append(r.result.repairs, followerRepairFor(r.proposal, c.follower, c.needFrom))
	}
	var writesBuf [4]roundWrite
	var writes []roundWrite
	if local && c.outcome == ch.AppendOutcomeConflict {
		r.result.outcome = ch.AppendOutcomeConflict
		r.terminal = true
		r.terminalErr = ch.ErrLogConflict
	} else {
		switch {
		case c.outcome.Durable():
			r.result.durableVotes++
			if local {
				r.result.localDurable = true
			} else {
				r.stopHedgeLocked()
			}
			r.result.outcome = ch.AppendOutcomeUnknown
		case c.outcome == ch.AppendOutcomeUnknown:
			r.result.outcome = ch.AppendOutcomeUnknown
		case c.outcome == ch.AppendOutcomeConflict:
			r.conflict = true
		case c.outcome == ch.AppendOutcomeDefinitelyNotWritten && errors.Is(c.err, ch.ErrStaleMeta):
			r.stale = true
		}
		switch {
		case r.result.localDurable && r.result.durableVotes >= r.quorum:
			writes = r.remainingLocked(roundWriteDeferred, writesBuf[:0])
			r.result.outcome = ch.AppendOutcomeDurable
			r.terminal = true
		case local && !c.outcome.Durable():
			r.localFailed = true
			writes = r.remainingLocked(roundWriteDirect, writesBuf[:0])
		case !r.localFailed && !local && !c.outcome.Durable() && r.nextFollower < len(r.followers):
			r.stopHedgeLocked()
			writesBuf[0] = r.reserveLocked(r.followers[r.nextFollower], roundWriteDirect)
			writes = writesBuf[:1]
			r.nextFollower++
		}
		if !r.terminal && r.pending == 0 {
			if r.result.outcome != ch.AppendOutcomeUnknown && r.conflict {
				r.result.outcome = ch.AppendOutcomeConflict
			}
			r.terminal = true
			r.terminalErr = errDurableQuorumUnavailable
			if r.stale {
				// A replica already refused this authority: the owner is stale,
				// which callers retry after a route refresh.
				r.terminalErr = errors.Join(ch.ErrStaleMeta, errDurableQuorumUnavailable)
			}
		}
	}
	deliver, finish, res, finishErr := r.finishLocked()
	r.mu.Unlock()
	r.dispatch(writes)
	r.deliverTerminal(deliver, finish, res, finishErr)
	r.releaseRef()
}

// reportProof forwards only exact durable completions. Unknown, conflicting,
// repair-needed or error-carrying results are never proofs. It runs outside mu.
func (r *durableRound) reportProof(voter ch.NodeID, c durabilityCompletion) {
	if (r.progress == nil && r.proofs == nil) || !c.outcome.Durable() || c.err != nil || c.follower != 0 || c.needFrom != 0 {
		return
	}
	if r.progress != nil {
		r.progress.record(r.proofAuthority, voter, r.proposal.last, r.proposal.committed)
		return
	}
	r.proofs(voter, r.proposal.last, r.proposal.committed)
}

// finishLocked transfers terminal publication once every planned submission has
// crossed the dispatcher boundary. Dependency completions may still arrive late.
func (r *durableRound) finishLocked() (bool, func(durableRoundResult, error), durableRoundResult, error) {
	if !r.terminal || r.delivered || r.starting || r.dispatching != 0 {
		return false, nil, durableRoundResult{}, nil
	}
	r.delivered = true
	r.durableResolved = r.result.outcome == ch.AppendOutcomeDurable && r.terminalErr == nil
	// Hold a reference until deliverTerminal returns so finishCommit /
	// clearPendingLocked and CompleteCommit finish before leases or the round
	// are released.
	r.refs++
	r.stopHedgeLocked()
	if r.cancelHub != nil {
		if !r.cancelHub.unregisterRound(r) {
			r.poolable = false
		}
		r.cancelHub = nil
	}
	if r.stopCancel != nil {
		if !r.stopCancel() {
			r.poolable = false
		}
		r.stopCancel = nil
	}
	return true, r.complete, r.result, r.terminalErr
}
