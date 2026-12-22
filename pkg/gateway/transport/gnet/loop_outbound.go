package gnet

import (
	"net"
	"sync"
	"sync/atomic"
	"time"

	gnetv2 "github.com/panjf2000/gnet/v2"
)

const (
	// maxLoopOutboundDrainPerTurn bounds how many coalesced TCP writes a single
	// event-loop callback turn drains before yielding via a fresh AsyncWrite
	// anchor, keeping inbound I/O and Close tasks responsive under floods.
	maxLoopOutboundDrainPerTurn = 256
	// maxRetainedLoopOutboundCap caps idle backing capacity on per-EventLoop
	// outbound batch slices after burst traffic subsides.
	maxRetainedLoopOutboundCap = 1024
	// loopOutboundBurstGap is the max inter-drain gap considered sustained
	// outbound traffic on an EventLoop (covering multi-EventLoop deployments
	// where per-loop inter-write intervals are several milliseconds); sparser
	// traffic uses the 0us fast path.
	loopOutboundBurstGap = 10 * time.Millisecond
	// loopOutboundBurstWindow bounds micro-coalescing wait during sustained
	// bursts when neither OnTraffic piggyback nor flush threshold fires first.
	loopOutboundBurstWindow = 1 * time.Millisecond
	// loopOutboundBurstFlushCount triggers an immediate anchor flush once this
	// many burst-queued writes accumulate without waiting out the timer window.
	loopOutboundBurstFlushCount = 16
	// loopOutboundBurstMinStreak requires consecutive active drains before
	// arming the burst timer so idle/single-shot callers see 0us delay.
	loopOutboundBurstMinStreak = 2
)

type loopOutboundItem struct {
	state   *connState
	data    []byte
	tracked bool
}

// loopOutboundQueue coalesces concurrent TCP outbound submissions targeting
// connections owned by the same gnet EventLoop onto a single HighPriority
// AsyncWrite trigger (or zero-AsyncWrite OnTraffic piggyback drains during
// sustained bursts) while preserving strict per-connection FIFO order.
type loopOutboundQueue struct {
	mu                    sync.Mutex
	enableBurstCoalescing bool
	scheduled             bool
	anchorInFlight        bool
	timerArmed            bool
	closed                bool
	burstStreak           uint8
	lastDrainAt           time.Time
	flushTimer            *time.Timer
	hasTimerPending       atomic.Bool
	pending               []loopOutboundItem
	drain                 []loopOutboundItem
}

func (q *loopOutboundQueue) enqueueOrClaimAnchor(state *connState, data []byte, tracked bool) bool {
	_, trigger := q.submit(state, data, tracked)
	return trigger
}

// submit enqueues one TCP outbound write into the EventLoop batch queue.
// When trigger is true, the caller MUST invoke anchor.state.triggerLoopOutboundAnchor
// (outside any foreign connection's outboundSubmitMu if anchor.state != state).
func (q *loopOutboundQueue) submit(state *connState, data []byte, tracked bool) (loopOutboundItem, bool) {
	q.mu.Lock()
	if q.scheduled {
		q.pending = append(q.pending, loopOutboundItem{
			state:   state,
			data:    data,
			tracked: tracked,
		})
		if q.timerArmed && len(q.pending) >= loopOutboundBurstFlushCount {
			if q.flushTimer != nil {
				q.flushTimer.Stop()
			}
			q.timerArmed = false
			q.hasTimerPending.Store(false)
			anchor, ok := q.popHeadLocked()
			if ok {
				q.anchorInFlight = true
				q.mu.Unlock()
				return anchor, true
			}
			q.clearScheduledLocked()
		}
		q.mu.Unlock()
		return loopOutboundItem{}, false
	}
	if q.enableBurstCoalescing &&
		!q.closed &&
		q.burstStreak >= loopOutboundBurstMinStreak &&
		!q.lastDrainAt.IsZero() &&
		time.Since(q.lastDrainAt) <= loopOutboundBurstGap {
		q.pending = append(q.pending, loopOutboundItem{
			state:   state,
			data:    data,
			tracked: tracked,
		})
		q.scheduled = true
		q.timerArmed = true
		q.hasTimerPending.Store(true)
		if q.flushTimer == nil {
			q.flushTimer = time.AfterFunc(loopOutboundBurstWindow, q.flushFromTimer)
		} else {
			q.flushTimer.Reset(loopOutboundBurstWindow)
		}
		q.mu.Unlock()
		return loopOutboundItem{}, false
	}
	q.scheduled = true
	q.anchorInFlight = true
	q.mu.Unlock()
	return loopOutboundItem{
		state:   state,
		data:    data,
		tracked: tracked,
	}, true
}

func (q *loopOutboundQueue) flushFromTimer() {
	q.mu.Lock()
	if !q.timerArmed || q.closed {
		q.mu.Unlock()
		return
	}
	q.timerArmed = false
	q.hasTimerPending.Store(false)
	item, ok := q.popHeadLocked()
	if !ok {
		q.clearScheduledLocked()
		q.mu.Unlock()
		return
	}
	q.anchorInFlight = true
	q.mu.Unlock()

	if err := item.state.triggerLoopOutboundAnchor(item.data, item.tracked); err != nil {
		item.state.recordAsyncSubmitError(err)
		q.recoverAfterAnchorError()
	}
}

// drainTimerPendingOnLoop runs exclusively on the owning gnet EventLoop
// goroutine (e.g. at the end of OnTraffic) to drain burst-queued writes with
// zero AsyncWrite allocations whenever no anchor AsyncWrite is in flight.
func (q *loopOutboundQueue) drainTimerPendingOnLoop() {
	if q == nil || !q.hasTimerPending.Load() {
		return
	}
	q.mu.Lock()
	if !q.timerArmed || q.anchorInFlight || q.closed {
		q.mu.Unlock()
		return
	}
	if q.flushTimer != nil {
		q.flushTimer.Stop()
	}
	q.timerArmed = false
	q.hasTimerPending.Store(false)
	q.anchorInFlight = true
	q.mu.Unlock()

	q.drainLoop()
}

func (q *loopOutboundQueue) close() {
	if q == nil {
		return
	}
	q.mu.Lock()
	q.closed = true
	if q.flushTimer != nil {
		q.flushTimer.Stop()
		q.flushTimer = nil
	}
	q.timerArmed = false
	q.hasTimerPending.Store(false)
	clear(q.pending)
	q.pending = nil
	clear(q.drain)
	q.drain = nil
	q.mu.Unlock()
}

func (q *loopOutboundQueue) popHeadLocked() (loopOutboundItem, bool) {
	if len(q.pending) == 0 {
		return loopOutboundItem{}, false
	}
	item := q.pending[0]
	if len(q.pending) == 1 {
		q.pending[0] = loopOutboundItem{}
		q.pending = q.pending[:0]
		return item, true
	}
	copy(q.pending, q.pending[1:])
	q.pending[len(q.pending)-1] = loopOutboundItem{}
	q.pending = q.pending[:len(q.pending)-1]
	return item, true
}

func (q *loopOutboundQueue) clearScheduledLocked() {
	if cap(q.drain) > maxRetainedLoopOutboundCap {
		q.drain = nil
	}
	if cap(q.pending) > maxRetainedLoopOutboundCap {
		q.pending = nil
	}
	q.scheduled = false
	q.anchorInFlight = false
	q.timerArmed = false
	q.hasTimerPending.Store(false)
}

// recoverAfterAnchorError re-anchors any sibling connections' queued writes
// after an anchor AsyncWrite returned a non-nil trigger error. Callers MUST NOT
// hold any connState.outboundSubmitMu when invoking this method.
func (q *loopOutboundQueue) recoverAfterAnchorError() {
	for {
		q.mu.Lock()
		item, ok := q.popHeadLocked()
		if !ok {
			q.clearScheduledLocked()
			q.mu.Unlock()
			return
		}
		q.anchorInFlight = true
		q.mu.Unlock()
		if err := item.state.triggerLoopOutboundAnchor(item.data, item.tracked); err != nil {
			item.state.recordAsyncSubmitError(err)
			continue
		}
		return
	}
}

// drainLoop runs exclusively on the gnet EventLoop goroutine inside the anchor
// AsyncWrite callback or OnTraffic piggyback, writing coalesced payloads
// directly via conn.Write.
func (q *loopOutboundQueue) drainLoop() {
	processed := 0
	for {
		q.mu.Lock()
		if len(q.pending) == 0 {
			if q.enableBurstCoalescing {
				now := time.Now()
				if !q.lastDrainAt.IsZero() && now.Sub(q.lastDrainAt) <= loopOutboundBurstGap {
					if q.burstStreak < 4 {
						q.burstStreak++
					}
				} else {
					q.burstStreak = 1
				}
				q.lastDrainAt = now
			}
			q.clearScheduledLocked()
			q.mu.Unlock()
			return
		}
		if processed >= maxLoopOutboundDrainPerTurn {
			next, ok := q.popHeadLocked()
			if !ok {
				q.clearScheduledLocked()
				q.mu.Unlock()
				return
			}
			q.anchorInFlight = true
			q.mu.Unlock()
			if err := next.state.triggerLoopOutboundAnchor(next.data, next.tracked); err != nil {
				next.state.recordAsyncSubmitError(err)
				q.recoverAfterAnchorError()
			}
			return
		}
		budget := maxLoopOutboundDrainPerTurn - processed
		var batch []loopOutboundItem
		if len(q.pending) <= budget {
			batch = q.pending
			q.pending = q.drain[:0]
			q.drain = batch
		} else {
			batch = append(q.drain[:0], q.pending[:budget]...)
			remaining := len(q.pending) - budget
			copy(q.pending[:remaining], q.pending[budget:])
			clear(q.pending[remaining:])
			q.pending = q.pending[:remaining]
			q.drain = batch
		}
		q.mu.Unlock()

		for i := range batch {
			item := batch[i]
			batch[i] = loopOutboundItem{}
			var writeErr error
			if item.state.loopClosed {
				writeErr = net.ErrClosed
			} else {
				_, writeErr = item.state.raw.Write(item.data)
			}
			if item.tracked {
				item.state.finishNextOutboundWrite(item.state.raw, writeErr)
			}
			processed++
		}
	}
}

func (s *connState) triggerLoopOutboundAnchor(data []byte, tracked bool) error {
	if tracked {
		return s.raw.AsyncWrite(data, drainLoopOutboundTrackedCallback)
	}
	return s.raw.AsyncWrite(data, drainLoopOutboundUntrackedCallback)
}

func (s *connState) recordAsyncSubmitError(err error) {
	if s == nil || err == nil {
		return
	}
	s.outboundSubmitMu.Lock()
	if s.outboundSubmitErr == nil {
		s.outboundSubmitErr = err
	}
	s.outboundSubmitMu.Unlock()
}

func drainLoopOutboundTrackedCallback(conn gnetv2.Conn, err error) error {
	if conn == nil {
		return nil
	}
	if state, ok := conn.Context().(*connState); ok && state != nil {
		state.finishNextOutboundWrite(conn, err)
		if state.loopOutbound != nil {
			state.loopOutbound.drainLoop()
		}
	}
	return nil
}

func drainLoopOutboundUntrackedCallback(conn gnetv2.Conn, _ error) error {
	if conn == nil {
		return nil
	}
	if state, ok := conn.Context().(*connState); ok && state != nil && state.loopOutbound != nil {
		state.loopOutbound.drainLoop()
	}
	return nil
}
