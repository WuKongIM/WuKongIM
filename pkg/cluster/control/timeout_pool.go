package control

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	controlTimeoutActive   uint32 = 0
	controlTimeoutCanceled uint32 = 1
	controlTimeoutExpired  uint32 = 2

	controlTimeoutUnarmed uint32 = 0
	controlTimeoutArming  uint32 = 1
	controlTimeoutReady   uint32 = 2
)

var closedControlTimeoutDone = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// controlTimeoutTimer wraps a reusable AfterFunc timer owned by a
// controlTimeoutPool. It is recycled only when timer.Stop() returns true so no
// concurrent callback can observe a reassigned target.
type controlTimeoutTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *controlTimeoutContext
}

func (pt *controlTimeoutTimer) arm(target *controlTimeoutContext, d time.Duration) {
	pt.mu.Lock()
	pt.target = target
	if pt.t == nil {
		pt.t = time.AfterFunc(d, pt.fire)
	} else {
		pt.t.Reset(d)
	}
	pt.mu.Unlock()
}

func (pt *controlTimeoutTimer) disarm() bool {
	pt.mu.Lock()
	stopped := pt.t != nil && pt.t.Stop()
	pt.target = nil
	pt.mu.Unlock()
	return stopped
}

func (pt *controlTimeoutTimer) stopForClose() {
	pt.mu.Lock()
	if pt.t != nil {
		pt.t.Stop()
	}
	pt.target = nil
	pt.mu.Unlock()
}

func (pt *controlTimeoutTimer) fire() {
	pt.mu.Lock()
	target := pt.target
	pt.target = nil
	pt.mu.Unlock()
	if target != nil {
		target.terminate(controlTimeoutExpired)
	}
}

// controlTimeoutContext implements context.Context for one bounded Controller
// Raft send. Done() and timer arming are lazy so non-blocking sends incur zero
// timer or channel allocations.
type controlTimeoutContext struct {
	pool       *controlTimeoutPool
	deadline   time.Time
	state      atomic.Uint32
	armedState atomic.Uint32

	// inList, prev, and next are protected by pool.mu.
	inList bool
	prev   *controlTimeoutContext
	next   *controlTimeoutContext

	mu     sync.Mutex
	done   chan struct{}
	closed bool
	timer  *controlTimeoutTimer
}

// controlTimeoutPool amortizes timer and context allocations across Controller
// Raft sends owned by one RaftTransport. close() cancels all active contexts
// and stops/drops pooled timers so testing/synctest bubbles never retain timers.
type controlTimeoutPool struct {
	maxTimers    int
	closedAtomic atomic.Bool
	ctxPool      sync.Pool

	mu     sync.Mutex
	closed bool
	timers []*controlTimeoutTimer
	head   *controlTimeoutContext
	tail   *controlTimeoutContext
}

func newControlTimeoutPool(maxTimers int) *controlTimeoutPool {
	if maxTimers <= 0 {
		maxTimers = 8
	}
	return &controlTimeoutPool{maxTimers: maxTimers}
}

func (p *controlTimeoutPool) close() {
	if p == nil {
		return
	}
	p.closedAtomic.Store(true)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	head := p.head
	p.head = nil
	p.tail = nil
	for cur := head; cur != nil; cur = cur.next {
		cur.inList = false
		cur.prev = nil
	}
	timers := p.timers
	p.timers = nil
	p.mu.Unlock()

	for cur := head; cur != nil; {
		next := cur.next
		cur.next = nil
		cur.terminate(controlTimeoutCanceled)
		cur = next
	}
	for _, pt := range timers {
		if pt != nil {
			pt.stopForClose()
		}
	}
}

func (p *controlTimeoutPool) acquire(timeout time.Duration) *controlTimeoutContext {
	deadline := time.Now().Add(timeout)
	var c *controlTimeoutContext
	if raw := p.ctxPool.Get(); raw != nil {
		c = raw.(*controlTimeoutContext)
		c.pool = p
		c.deadline = deadline
		c.state.Store(controlTimeoutActive)
		c.armedState.Store(controlTimeoutUnarmed)
	} else {
		c = &controlTimeoutContext{
			pool:     p,
			deadline: deadline,
		}
	}
	if p.closedAtomic.Load() {
		c.state.Store(controlTimeoutCanceled)
	} else if timeout <= 0 {
		c.state.Store(controlTimeoutExpired)
	}
	return c
}

func (p *controlTimeoutPool) attachAndPopTimerLocked(c *controlTimeoutContext) (*controlTimeoutTimer, bool) {
	if p.closed {
		return nil, false
	}
	c.prev = p.tail
	c.next = nil
	if p.tail != nil {
		p.tail.next = c
	} else {
		p.head = c
	}
	p.tail = c
	c.inList = true
	var pt *controlTimeoutTimer
	if n := len(p.timers); n > 0 {
		pt = p.timers[n-1]
		p.timers[n-1] = nil
		p.timers = p.timers[:n-1]
	}
	return pt, true
}

func (p *controlTimeoutPool) detachLocked(c *controlTimeoutContext) {
	if !c.inList {
		return
	}
	if c.prev != nil {
		c.prev.next = c.next
	} else {
		p.head = c.next
	}
	if c.next != nil {
		c.next.prev = c.prev
	} else {
		p.tail = c.prev
	}
	c.prev = nil
	c.next = nil
	c.inList = false
}

func (p *controlTimeoutPool) releaseTimer(pt *controlTimeoutTimer) {
	if pt == nil {
		return
	}
	if !pt.disarm() {
		return
	}
	p.mu.Lock()
	if !p.closed && len(p.timers) < p.maxTimers {
		p.timers = append(p.timers, pt)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	pt.stopForClose()
}

func (c *controlTimeoutContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

func (c *controlTimeoutContext) Value(any) any {
	return nil
}

func (c *controlTimeoutContext) Err() error {
	switch c.state.Load() {
	case controlTimeoutCanceled:
		return context.Canceled
	case controlTimeoutExpired:
		return context.DeadlineExceeded
	}
	if c.pool.closedAtomic.Load() {
		return context.Canceled
	}
	if !time.Now().Before(c.deadline) {
		c.terminate(controlTimeoutExpired)
		return c.errFromState()
	}
	return nil
}

func (c *controlTimeoutContext) errFromState() error {
	switch c.state.Load() {
	case controlTimeoutCanceled:
		return context.Canceled
	case controlTimeoutExpired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *controlTimeoutContext) Done() <-chan struct{} {
	if c.state.Load() != controlTimeoutActive {
		return closedControlTimeoutDone
	}
	if c.armedState.Load() == controlTimeoutReady {
		return c.done
	}
	if c.pool.closedAtomic.Load() {
		c.state.CompareAndSwap(controlTimeoutActive, controlTimeoutCanceled)
		return closedControlTimeoutDone
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(controlTimeoutActive, controlTimeoutExpired)
		return closedControlTimeoutDone
	}
	c.mu.Lock()
	if c.done != nil {
		ch := c.done
		c.mu.Unlock()
		return ch
	}
	// Dekker check: publish arming before checking state, while terminate()
	// updates state before checking armedState.
	c.armedState.Store(controlTimeoutArming)
	if c.state.Load() != controlTimeoutActive {
		c.done = closedControlTimeoutDone
		c.closed = true
		c.armedState.Store(controlTimeoutReady)
		c.mu.Unlock()
		return closedControlTimeoutDone
	}
	if c.timer == nil {
		p := c.pool
		p.mu.Lock()
		pt, ok := p.attachAndPopTimerLocked(c)
		p.mu.Unlock()
		if !ok {
			c.state.CompareAndSwap(controlTimeoutActive, controlTimeoutCanceled)
			c.done = closedControlTimeoutDone
			c.closed = true
			c.armedState.Store(controlTimeoutReady)
			c.mu.Unlock()
			return closedControlTimeoutDone
		}
		if pt == nil {
			pt = &controlTimeoutTimer{}
		}
		c.timer = pt
		pt.arm(c, remaining)
	}
	done := make(chan struct{})
	c.done = done
	c.armedState.Store(controlTimeoutReady)
	c.mu.Unlock()
	return done
}

// release cancels c and recycles it to p.ctxPool ONLY when Done() was never
// observed and the pool remains open; observed or canceled contexts retire to
// GC so any external reference remains permanently memory-safe.
func (c *controlTimeoutContext) release() {
	if !c.state.CompareAndSwap(controlTimeoutActive, controlTimeoutCanceled) {
		c.terminate(controlTimeoutCanceled)
		return
	}
	p := c.pool
	if c.armedState.Load() == controlTimeoutUnarmed {
		if !p.closedAtomic.Load() {
			p.mu.Lock()
			canRecycle := !p.closed
			p.mu.Unlock()
			if canRecycle {
				c.deadline = time.Time{}
				c.state.Store(controlTimeoutActive)
				c.armedState.Store(controlTimeoutUnarmed)
				p.ctxPool.Put(c)
			}
		}
		return
	}
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()

	timerStopped := true
	if pt != nil {
		timerStopped = pt.disarm()
	}

	var stopDroppedTimer bool
	p.mu.Lock()
	p.detachLocked(c)
	if pt != nil && timerStopped {
		if !p.closed && len(p.timers) < p.maxTimers {
			p.timers = append(p.timers, pt)
		} else {
			stopDroppedTimer = true
		}
	}
	p.mu.Unlock()

	if stopDroppedTimer {
		pt.stopForClose()
	}
}

func (c *controlTimeoutContext) terminate(next uint32) {
	c.state.CompareAndSwap(controlTimeoutActive, next)
	if c.armedState.Load() == controlTimeoutUnarmed {
		return
	}
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()

	p := c.pool
	p.mu.Lock()
	p.detachLocked(c)
	p.mu.Unlock()

	if pt != nil {
		p.releaseTimer(pt)
	}
}
