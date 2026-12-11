package replication

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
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

// durableRound advances only on completion, cancellation or its single hedge
// timer. Callers must retain bounded admission until the terminal callback returns.
// It creates no goroutine that waits for an individual proposal's durability.
type durableRound struct {
	// mu protects protocol progress, callback ownership and cancellation fences.
	mu sync.Mutex
	// ctx controls the caller result; workCtx keeps admitted writes independent.
	ctx, workCtx          context.Context
	local                 ch.NodeID
	quorum                int
	proposal              durableProposal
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
	// complete is published outside mu after every planned dispatch returns.
	complete func(durableRoundResult, error)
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
}

// startDurableRound returns after initial dispatch, transferring exactly one
// terminal callback on nil error. Admission rejection invokes no callback.
func startDurableRound(ctx context.Context, local ch.NodeID, voters []ch.NodeID, quorum int, proposal durableProposal, dispatcher durabilityDispatcher, proofs durableProofSink, complete func(durableRoundResult, error)) error {
	return startDurableRoundInternal(ctx, local, voters, quorum, proposal, dispatcher, proofs, nil, AuthorityID{}, complete)
}

func startDurableRoundWithProgress(ctx context.Context, local ch.NodeID, voters []ch.NodeID, quorum int, proposal durableProposal, dispatcher durabilityDispatcher, progress *durableProgress, authority AuthorityID, complete func(durableRoundResult, error)) error {
	return startDurableRoundInternal(ctx, local, voters, quorum, proposal, dispatcher, nil, progress, authority, complete)
}

func startDurableRoundInternal(ctx context.Context, local ch.NodeID, voters []ch.NodeID, quorum int, proposal durableProposal, dispatcher durabilityDispatcher, proofs durableProofSink, progress *durableProgress, proofAuthority AuthorityID, complete func(durableRoundResult, error)) error {
	if ctx == nil || dispatcher == nil || complete == nil || local == 0 || quorum <= 0 || len(voters) == 0 || quorum > len(voters) {
		return ch.ErrInvalidConfig
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var (
		votersBuf    [inlineRoundVoters]ch.NodeID
		voterCount   uint8
		followersBuf [inlineRoundFollowers]ch.NodeID
		followers    []ch.NodeID
		completed    map[ch.NodeID]bool
		seenLocal    bool
	)
	if len(voters) <= inlineRoundVoters {
		if len(voters)-1 <= inlineRoundFollowers {
			followers = followersBuf[:0]
		} else {
			followers = make([]ch.NodeID, 0, len(voters)-1)
		}
		for i, v := range voters {
			if v == 0 {
				return ch.ErrInvalidConfig
			}
			for j := 0; j < i; j++ {
				if votersBuf[j] == v {
					return ch.ErrInvalidConfig
				}
			}
			votersBuf[i] = v
			if v == local {
				seenLocal = true
			} else {
				followers = append(followers, v)
			}
		}
		voterCount = uint8(len(voters))
	} else {
		seen := make(map[ch.NodeID]bool, len(voters))
		followers = make([]ch.NodeID, 0, len(voters)-1)
		for _, v := range voters {
			if v == 0 || seen[v] {
				return ch.ErrInvalidConfig
			}
			seen[v] = true
			if v == local {
				seenLocal = true
			} else {
				followers = append(followers, v)
			}
		}
		completed = make(map[ch.NodeID]bool, len(voters))
	}
	if !seenLocal {
		return ch.ErrInvalidConfig
	}
	if len(followers) > 1 {
		start := preferredFollowerIndex(proposal.channelKey, len(followers))
		if start > 0 {
			if len(followers) == 2 {
				followers[0], followers[1] = followers[1], followers[0]
			} else {
				slices.Reverse(followers[:start])
				slices.Reverse(followers[start:])
				slices.Reverse(followers)
			}
		}
	}
	workCtx := ctx
	if ctx.Done() != nil {
		workCtx = context.WithoutCancel(ctx)
	}
	r := &durableRound{
		ctx:            ctx,
		workCtx:        workCtx,
		local:          local,
		quorum:         quorum,
		proposal:       proposal.freeze(),
		dispatcher:     dispatcher,
		votersBuf:      votersBuf,
		voterCount:     voterCount,
		completed:      completed,
		result:         durableRoundResult{outcome: ch.AppendOutcomeDefinitelyNotWritten},
		starting:       true,
		complete:       complete,
		proofs:         proofs,
		progress:       progress,
		proofAuthority: proofAuthority,
	}
	if len(followers) <= inlineRoundFollowers {
		copy(r.followersBuf[:], followers)
		r.followers = r.followersBuf[:len(followers)]
	} else {
		r.followers = followers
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
			r.stopCancel = context.AfterFunc(ctx, r.cancel)
		}
		if h, ok := dispatcher.(hedgedReplicaDispatcher); ok && !r.hedgeStopped && r.nextFollower < len(r.followers) {
			if delay := h.replicaHedgeDelay(); delay > 0 {
				if tp, ok := dispatcher.(hedgeTimerProvider); ok {
					r.hedgeTimerPool = tp
					r.hedgeTimer = tp.acquireHedgeTimer(delay, r)
				} else {
					r.hedge = time.AfterFunc(delay, r.onHedge)
				}
			} else {
				hedgeNow = true
			}
		}
	}
	r.starting = false
	finish, res, finishErr := r.finishLocked()
	r.mu.Unlock()
	if finish != nil {
		finish(res, finishErr)
	}
	if hedgeNow {
		r.onHedge()
	}
	return nil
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
	return roundWrite{voter: voter, mode: mode}
}
func (r *durableRound) stopHedgeLocked() {
	r.hedgeStopped = true
	if r.hedge != nil {
		r.hedge.Stop()
		r.hedge = nil
	}
	if r.hedgeTimer != nil {
		ht := r.hedgeTimer
		pool := r.hedgeTimerPool
		r.hedgeTimer = nil
		r.hedgeTimerPool = nil
		if ht.disarm() && pool != nil {
			pool.releaseHedgeTimer(ht)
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
		if write.voter != r.local && hasPtrDisp {
			if err := r.submitReplicaRound(ptrDisp, write); err != nil {
				r.onResult(write.voter, durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: err})
			}
			r.mu.Lock()
			r.dispatching--
			finish, res, finishErr := r.finishLocked()
			r.mu.Unlock()
			if finish != nil {
				finish(res, finishErr)
			}
			continue
		}
		if write.mode == roundWriteDeferred {
			if d, ok := r.dispatcher.(deferredReplicaDispatcher); ok {
				if err := r.submitDeferred(d, write); err != nil {
					r.onResult(write.voter, durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: err})
				}
				r.mu.Lock()
				r.dispatching--
				finish, res, finishErr := r.finishLocked()
				r.mu.Unlock()
				if finish != nil {
					finish(res, finishErr)
				}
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
		finish, res, finishErr := r.finishLocked()
		r.mu.Unlock()
		if finish != nil {
			finish(res, finishErr)
		}
	}
}

func (r *durableRound) submitReplicaRound(d proposalPtrDurabilityDispatcher, write roundWrite) (err error) {
	defer func() {
		if recover() != nil {
			err = nil
			r.onResult(write.voter, durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errPeerOutcomeUnknown})
		}
	}()
	return d.submitReplicaRound(r.workCtx, write.voter, &r.proposal, r, write.mode)
}

func (r *durableRound) submitDeferred(d deferredReplicaDispatcher, write roundWrite) (err error) {
	defer func() {
		if recover() != nil {
			err = nil
			r.onResult(write.voter, durabilityCompletion{outcome: ch.AppendOutcomeUnknown, err: errPeerOutcomeUnknown})
		}
	}()
	cb := noopDurabilityCompletion
	if r.progress != nil || r.proofs != nil {
		voter := write.voter
		cb = func(c durabilityCompletion) { r.reportProof(voter, c) }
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
func (r *durableRound) cancel() {
	r.mu.Lock()
	if r.terminal {
		r.mu.Unlock()
		return
	}
	var writesBuf [4]roundWrite
	writes := r.remainingLocked(roundWriteDirect, writesBuf[:0])
	r.result.outcome = ch.AppendOutcomeUnknown
	r.terminal = true
	r.terminalErr = r.ctx.Err()
	finish, res, finishErr := r.finishLocked()
	r.mu.Unlock()
	r.dispatch(writes)
	if finish != nil {
		finish(res, finishErr)
	}
}

// onResult validates each distinct voter proof before advancing quorum. Late or
// repeated callbacks cannot increase the vote count or publish another result.
func (r *durableRound) onResult(voter ch.NodeID, c durabilityCompletion) {
	r.reportProof(voter, c)
	r.mu.Lock()
	if r.terminal || r.markCompletedLocked(voter) {
		r.mu.Unlock()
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
	finish, res, finishErr := r.finishLocked()
	r.mu.Unlock()
	r.dispatch(writes)
	if finish != nil {
		finish(res, finishErr)
	}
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
func (r *durableRound) finishLocked() (func(durableRoundResult, error), durableRoundResult, error) {
	if !r.terminal || r.delivered || r.starting || r.dispatching != 0 {
		return nil, durableRoundResult{}, nil
	}
	r.delivered = true
	r.stopHedgeLocked()
	if r.stopCancel != nil {
		r.stopCancel()
	}
	return r.complete, r.result, r.terminalErr
}
