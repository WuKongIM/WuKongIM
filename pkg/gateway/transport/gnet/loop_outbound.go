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
	// loopOutboundBurstWindow bounds micro-coalescing wait for urgent frames
	// during sustained bursts when neither OnTraffic piggyback nor flush threshold fires first.
	loopOutboundBurstWindow = 250 * time.Microsecond
	// loopOutboundDeferrableBurstWindow bounds micro-coalescing wait for
	// asynchronous deferrable frames (such as RECV pushes) during sustained
	// bursts; any arriving urgent frame immediately clamps it to loopOutboundBurstWindow.
	loopOutboundDeferrableBurstWindow = 1500 * time.Microsecond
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
	timerUrgent           bool
	closed                bool
	burstStreak           uint8
	lastDrainAt           time.Time
	timerStartedAt        time.Time
	// timerGen fences stale flushFromTimer goroutines that raced with a failed
	// flushTimer.Stop() so they cannot steal a subsequent burst cycle's anchor.
	timerGen        uint64
	flushTimer      *time.Timer
	hasTimerPending atomic.Bool
	pending         []loopOutboundItem
	drain           []loopOutboundItem
}

func (q *loopOutboundQueue) enqueueOrClaimAnchor(state *connState, data []byte, tracked bool) bool {
	_, trigger := q.submit(state, data, tracked)
	return trigger
}

// submit enqueues one urgent TCP outbound write into the EventLoop batch queue.
// When trigger is true, the caller MUST invoke anchor.state.triggerLoopOutboundAnchor
// (outside any foreign connection's outboundSubmitMu if anchor.state != state).
func (q *loopOutboundQueue) submit(state *connState, data []byte, tracked bool) (loopOutboundItem, bool) {
	return q.submitWithClass(state, data, tracked, false)
}

// submitWithClass enqueues one TCP outbound write into the EventLoop batch queue.
// Deferrable writes (e.g. async RECV pushes) use loopOutboundDeferrableBurstWindow
// during sustained bursts; any urgent write arriving while a deferrable timer is
// armed clamps the remaining wait to <= loopOutboundBurstWindow (or flushes
// immediately if >= loopOutboundBurstWindow already elapsed).
func (q *loopOutboundQueue) submitWithClass(state *connState, data []byte, tracked bool, deferrable bool) (loopOutboundItem, bool) {
	q.mu.Lock()
	if q.scheduled {
		state.loopPending++
		q.pending = append(q.pending, loopOutboundItem{
			state:   state,
			data:    data,
			tracked: tracked,
		})
		if q.timerArmed && len(q.pending) >= loopOutboundBurstFlushCount {
			q.cancelTimerLocked()
			anchor, ok := q.popHeadLocked()
			if ok {
				q.anchorInFlight = true
				q.mu.Unlock()
				return anchor, true
			}
			q.clearScheduledLocked()
		} else if q.timerArmed && !deferrable && !q.timerUrgent {
			q.timerUrgent = true
			remaining := loopOutboundBurstWindow - time.Since(q.timerStartedAt)
			if remaining <= 0 {
				q.cancelTimerLocked()
				anchor, ok := q.popHeadLocked()
				if ok {
					q.anchorInFlight = true
					q.mu.Unlock()
					return anchor, true
				}
				q.clearScheduledLocked()
			} else if q.flushTimer != nil && q.flushTimer.Stop() {
				q.flushTimer.Reset(remaining)
			} else {
				q.timerGen++
				gen := q.timerGen
				q.flushTimer = time.AfterFunc(remaining, func() {
					q.flushFromTimer(gen)
				})
			}
		}
		q.mu.Unlock()
		return loopOutboundItem{}, false
	}
	if q.enableBurstCoalescing &&
		!q.closed &&
		q.burstStreak >= loopOutboundBurstMinStreak &&
		!q.lastDrainAt.IsZero() &&
		time.Since(q.lastDrainAt) <= loopOutboundBurstGap {
		window := loopOutboundBurstWindow
		if deferrable {
			window = loopOutboundDeferrableBurstWindow
		}
		state.loopPending++
		q.pending = append(q.pending, loopOutboundItem{
			state:   state,
			data:    data,
			tracked: tracked,
		})
		q.scheduled = true
		q.timerArmed = true
		q.timerUrgent = !deferrable
		q.timerStartedAt = time.Now()
		q.hasTimerPending.Store(true)
		if q.flushTimer == nil {
			q.timerGen++
			gen := q.timerGen
			q.flushTimer = time.AfterFunc(window, func() {
				q.flushFromTimer(gen)
			})
		} else {
			q.flushTimer.Reset(window)
		}
		q.mu.Unlock()
		return loopOutboundItem{}, false
	}
	state.loopPending++
	q.scheduled = true
	q.anchorInFlight = true
	q.mu.Unlock()
	return loopOutboundItem{
		state:   state,
		data:    data,
		tracked: tracked,
	}, true
}

// cancelTimerLocked disarms the burst flush timer while q.mu is held.
// When Stop reports the timer already fired (an AfterFunc goroutine is
// racing to acquire q.mu), advancing timerGen and clearing flushTimer
// fences that stale goroutine while keeping Reset 0-alloc in the common path.
func (q *loopOutboundQueue) cancelTimerLocked() {
	if q.flushTimer != nil {
		if !q.flushTimer.Stop() {
			q.timerGen++
			q.flushTimer = nil
		}
	}
	q.timerArmed = false
	q.timerUrgent = false
	q.timerStartedAt = time.Time{}
	q.hasTimerPending.Store(false)
}

func (q *loopOutboundQueue) flushFromTimer(gen uint64) {
	q.mu.Lock()
	if gen != q.timerGen || !q.timerArmed || q.anchorInFlight || q.closed {
		q.mu.Unlock()
		return
	}
	q.timerArmed = false
	q.timerUrgent = false
	q.timerStartedAt = time.Time{}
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
		if q.completeStateWrite(item.state) {
			_ = item.state.raw.Close()
		}
		q.recoverAfterAnchorError()
	}
}

// requestGracefulClose marks state for close once all loopOutbound writes
// already admitted for state complete on the EventLoop. When a burst timer is
// holding queued frames without an in-flight anchor, it cancels the timer and
// returns the head anchor for immediate submission.
func (q *loopOutboundQueue) requestGracefulClose(state *connState) (anchor loopOutboundItem, trigger bool, deferred bool) {
	q.mu.Lock()
	if q.closed || state == nil || state.loopClosed || state.loopPending == 0 {
		q.mu.Unlock()
		return loopOutboundItem{}, false, false
	}
	state.loopCloseRequested = true
	if q.timerArmed && !q.anchorInFlight {
		q.cancelTimerLocked()
		if item, ok := q.popHeadLocked(); ok {
			q.anchorInFlight = true
			q.mu.Unlock()
			return item, true, true
		}
		q.clearScheduledLocked()
	}
	q.mu.Unlock()
	return loopOutboundItem{}, false, true
}

func (q *loopOutboundQueue) completeStateWrite(state *connState) bool {
	if q == nil || state == nil {
		return false
	}
	q.mu.Lock()
	if state.loopPending > 0 {
		state.loopPending--
	}
	closeNow := state.loopCloseRequested && state.loopPending == 0 && !state.loopClosed
	if closeNow {
		state.loopCloseRequested = false
	}
	q.mu.Unlock()
	return closeNow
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
	q.cancelTimerLocked()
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
	q.timerGen++
	if q.flushTimer != nil {
		q.flushTimer.Stop()
		q.flushTimer = nil
	}
	q.timerArmed = false
	q.timerUrgent = false
	q.timerStartedAt = time.Time{}
	q.hasTimerPending.Store(false)
	for i := range q.pending {
		if st := q.pending[i].state; st != nil {
			st.loopPending = 0
			st.loopCloseRequested = false
		}
	}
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
	q.timerUrgent = false
	q.timerStartedAt = time.Time{}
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
			if q.completeStateWrite(item.state) {
				_ = item.state.raw.Close()
			}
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
				if q.completeStateWrite(next.state) {
					_ = next.state.raw.Close()
				}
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
			if q.completeStateWrite(item.state) {
				_ = item.state.raw.Close()
			}
			processed++
		}
	}
}

func (s *connState) loopOutboundAnchorCallback(tracked bool) gnetv2.AsyncCallback {
	s.loopOutboundCBOnce.Do(func() {
		s.loopOutboundTrackedCB = s.onLoopOutboundTrackedAnchor
		s.loopOutboundUntrackedCB = s.onLoopOutboundUntrackedAnchor
	})
	if tracked {
		return s.loopOutboundTrackedCB
	}
	return s.loopOutboundUntrackedCB
}

func (s *connState) triggerLoopOutboundAnchor(data []byte, tracked bool) error {
	return s.raw.AsyncWrite(data, s.loopOutboundAnchorCallback(tracked))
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

func (s *connState) onLoopOutboundTrackedAnchor(conn gnetv2.Conn, err error) error {
	if s == nil {
		return nil
	}
	if conn == nil {
		conn = s.raw
	}
	s.finishNextOutboundWrite(conn, err)
	if q := s.loopOutbound; q != nil {
		closeSelf := q.completeStateWrite(s)
		q.drainLoop()
		if closeSelf {
			_ = s.raw.Close()
		}
	}
	return nil
}

func (s *connState) onLoopOutboundUntrackedAnchor(_ gnetv2.Conn, _ error) error {
	if s != nil && s.loopOutbound != nil {
		q := s.loopOutbound
		closeSelf := q.completeStateWrite(s)
		q.drainLoop()
		if closeSelf {
			_ = s.raw.Close()
		}
	}
	return nil
}
