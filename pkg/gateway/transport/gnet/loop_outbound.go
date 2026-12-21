package gnet

import (
	"net"
	"sync"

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
)

type loopOutboundItem struct {
	state   *connState
	data    []byte
	tracked bool
}

// loopOutboundQueue coalesces concurrent TCP outbound submissions targeting
// connections owned by the same gnet EventLoop onto a single HighPriority
// AsyncWrite trigger while a drain is already scheduled.
type loopOutboundQueue struct {
	mu        sync.Mutex
	scheduled bool
	pending   []loopOutboundItem
	drain     []loopOutboundItem
}

func (q *loopOutboundQueue) enqueueOrClaimAnchor(state *connState, data []byte, tracked bool) bool {
	q.mu.Lock()
	if q.scheduled {
		q.pending = append(q.pending, loopOutboundItem{
			state:   state,
			data:    data,
			tracked: tracked,
		})
		q.mu.Unlock()
		return false
	}
	q.scheduled = true
	q.mu.Unlock()
	return true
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
		q.mu.Unlock()
		if err := item.state.triggerLoopOutboundAnchor(item.data, item.tracked); err != nil {
			item.state.recordAsyncSubmitError(err)
			continue
		}
		return
	}
}

// drainLoop runs exclusively on the gnet EventLoop goroutine inside the anchor
// AsyncWrite callback, writing coalesced payloads directly via conn.Write.
func (q *loopOutboundQueue) drainLoop() {
	processed := 0
	for {
		q.mu.Lock()
		if len(q.pending) == 0 {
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
		q.drain = batch[:0]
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
