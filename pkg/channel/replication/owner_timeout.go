package replication

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	ownerTimeoutActive   uint32 = 0
	ownerTimeoutCanceled uint32 = 1
	ownerTimeoutExpired  uint32 = 2
)

var closedOwnerTimeoutDone = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// ownerTimeoutTimer wraps a reusable AfterFunc timer owned by an
// ownerTimeoutPool. It is recycled only when timer.Stop() returns true,
// ensuring no concurrent callback can observe a reassigned target.
type ownerTimeoutTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *ownerTimeoutContext
}

func (pt *ownerTimeoutTimer) arm(target *ownerTimeoutContext, d time.Duration) {
	pt.mu.Lock()
	pt.target = target
	if pt.t == nil {
		pt.t = time.AfterFunc(d, pt.fire)
	} else {
		pt.t.Reset(d)
	}
	pt.mu.Unlock()
}

func (pt *ownerTimeoutTimer) disarm() bool {
	pt.mu.Lock()
	stopped := pt.t != nil && pt.t.Stop()
	pt.target = nil
	pt.mu.Unlock()
	return stopped
}

func (pt *ownerTimeoutTimer) stopForClose() {
	pt.mu.Lock()
	if pt.t != nil {
		pt.t.Stop()
	}
	pt.target = nil
	pt.mu.Unlock()
}

func (pt *ownerTimeoutTimer) fire() {
	pt.mu.Lock()
	target := pt.target
	pt.target = nil
	pt.mu.Unlock()
	if target != nil {
		target.terminate(ownerTimeoutExpired)
	}
}

// ownerTimeoutArmed holds the lazily allocated Done() channel, timer handle,
// and intrusive owner-cancel list pointers for an ownerTimeoutContext whose
// Done() channel was observed.
type ownerTimeoutArmed struct {
	ownerCtx *ownerTimeoutContext

	// inList, prev, and next are protected by pool.mu.
	inList bool
	prev   *ownerTimeoutArmed
	next   *ownerTimeoutArmed

	mu     sync.Mutex
	done   chan struct{}
	closed bool
	timer  *ownerTimeoutTimer
}

// ownerTimeoutContext implements context.Context for one bounded peer-exchange
// or local-durability batch under a shared long-lived owner context. Instances
// are never pooled so retained contexts remain memory-safe after cancel.
type ownerTimeoutContext struct {
	pool     *ownerTimeoutPool
	deadline time.Time
	armed    atomic.Pointer[ownerTimeoutArmed]
	state    atomic.Uint32
}

// ownerTimeoutPool amortizes timer allocations and avoids parent cancelCtx
// children-map contention across high-rate timeout contexts derived from one
// long-lived owner context. close() stops and drops all pooled timers so
// testing/synctest bubbles never retain cross-test timers.
type ownerTimeoutPool struct {
	ownerCtx      context.Context
	stopOwnerFunc func() bool
	maxTimers     int

	ownerCanceledAtomic atomic.Bool

	mu            sync.Mutex
	ownerCanceled bool
	closed        bool
	timers        []*ownerTimeoutTimer
	head          *ownerTimeoutArmed
	tail          *ownerTimeoutArmed
}

func newOwnerTimeoutPool(ownerCtx context.Context, maxTimers int) *ownerTimeoutPool {
	if ownerCtx == nil {
		ownerCtx = context.Background()
	}
	if maxTimers <= 0 {
		maxTimers = 16
	}
	p := &ownerTimeoutPool{
		ownerCtx:  ownerCtx,
		maxTimers: maxTimers,
	}
	if ownerCtx.Err() != nil {
		p.ownerCanceled = true
		p.ownerCanceledAtomic.Store(true)
	} else {
		p.stopOwnerFunc = context.AfterFunc(ownerCtx, p.cancelOwner)
	}
	return p
}

func (p *ownerTimeoutPool) cancelOwner() {
	p.ownerCanceledAtomic.Store(true)
	p.mu.Lock()
	if p.ownerCanceled {
		p.mu.Unlock()
		return
	}
	p.ownerCanceled = true
	head := p.head
	p.head = nil
	p.tail = nil
	for cur := head; cur != nil; cur = cur.next {
		cur.inList = false
		cur.prev = nil
	}
	p.mu.Unlock()
	for cur := head; cur != nil; {
		next := cur.next
		cur.next = nil
		cur.ownerCtx.terminate(ownerTimeoutCanceled)
		cur = next
	}
}

func (p *ownerTimeoutPool) close() {
	if p == nil {
		return
	}
	if p.stopOwnerFunc != nil {
		p.stopOwnerFunc()
	}
	p.mu.Lock()
	p.closed = true
	timers := p.timers
	p.timers = nil
	p.mu.Unlock()
	for _, pt := range timers {
		if pt != nil {
			pt.stopForClose()
		}
	}
}

func (p *ownerTimeoutPool) acquire(timeout time.Duration) *ownerTimeoutContext {
	now := time.Now()
	deadline := now.Add(timeout)
	c := &ownerTimeoutContext{
		pool:     p,
		deadline: deadline,
	}
	if p.ownerCanceledAtomic.Load() || p.ownerCtx.Err() != nil {
		c.state.Store(ownerTimeoutCanceled)
	} else if timeout <= 0 {
		c.state.Store(ownerTimeoutExpired)
	}
	return c
}

func (p *ownerTimeoutPool) attachAndPopTimerLocked(arm *ownerTimeoutArmed) (*ownerTimeoutTimer, bool) {
	if p.ownerCanceled {
		return nil, false
	}
	arm.prev = p.tail
	arm.next = nil
	if p.tail != nil {
		p.tail.next = arm
	} else {
		p.head = arm
	}
	p.tail = arm
	arm.inList = true
	var pt *ownerTimeoutTimer
	if n := len(p.timers); n > 0 {
		pt = p.timers[n-1]
		p.timers[n-1] = nil
		p.timers = p.timers[:n-1]
	}
	return pt, true
}

func (p *ownerTimeoutPool) detachLocked(arm *ownerTimeoutArmed) {
	if !arm.inList {
		return
	}
	if arm.prev != nil {
		arm.prev.next = arm.next
	} else {
		p.head = arm.next
	}
	if arm.next != nil {
		arm.next.prev = arm.prev
	} else {
		p.tail = arm.prev
	}
	arm.prev = nil
	arm.next = nil
	arm.inList = false
}

func (p *ownerTimeoutPool) releaseTimer(pt *ownerTimeoutTimer) {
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

func (c *ownerTimeoutContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

func (c *ownerTimeoutContext) Value(key any) any {
	return c.pool.ownerCtx.Value(key)
}

func (c *ownerTimeoutContext) Err() error {
	switch c.state.Load() {
	case ownerTimeoutCanceled:
		return context.Canceled
	case ownerTimeoutExpired:
		return context.DeadlineExceeded
	}
	if c.pool.ownerCanceledAtomic.Load() {
		return context.Canceled
	}
	if err := c.pool.ownerCtx.Err(); err != nil {
		return err
	}
	if !time.Now().Before(c.deadline) {
		c.terminate(ownerTimeoutExpired)
		return c.errFromState()
	}
	return nil
}

func (c *ownerTimeoutContext) errFromState() error {
	switch c.state.Load() {
	case ownerTimeoutCanceled:
		return context.Canceled
	case ownerTimeoutExpired:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

func (c *ownerTimeoutContext) Done() <-chan struct{} {
	if c.state.Load() != ownerTimeoutActive {
		return closedOwnerTimeoutDone
	}
	if arm := c.armed.Load(); arm != nil {
		return arm.done
	}
	if c.pool.ownerCanceledAtomic.Load() || c.pool.ownerCtx.Err() != nil {
		c.state.CompareAndSwap(ownerTimeoutActive, ownerTimeoutCanceled)
		return closedOwnerTimeoutDone
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(ownerTimeoutActive, ownerTimeoutExpired)
		return closedOwnerTimeoutDone
	}
	arm := &ownerTimeoutArmed{
		ownerCtx: c,
		done:     make(chan struct{}),
	}
	if !c.armed.CompareAndSwap(nil, arm) {
		return c.armed.Load().done
	}
	// Dekker check: if cancel()/terminate() ran before storing arm, close now
	// without touching pool list or timer.
	if c.state.Load() != ownerTimeoutActive {
		arm.mu.Lock()
		if !arm.closed {
			arm.closed = true
			close(arm.done)
		}
		arm.mu.Unlock()
		return arm.done
	}

	p := c.pool
	arm.mu.Lock()
	if arm.closed || c.state.Load() != ownerTimeoutActive {
		if !arm.closed {
			arm.closed = true
			close(arm.done)
		}
		arm.mu.Unlock()
		return arm.done
	}
	p.mu.Lock()
	pt, ok := p.attachAndPopTimerLocked(arm)
	p.mu.Unlock()
	if !ok {
		c.state.CompareAndSwap(ownerTimeoutActive, ownerTimeoutCanceled)
		arm.closed = true
		close(arm.done)
		arm.mu.Unlock()
		return arm.done
	}
	if pt == nil {
		pt = &ownerTimeoutTimer{}
	}
	arm.timer = pt
	pt.arm(c, remaining)
	arm.mu.Unlock()
	return arm.done
}

func (c *ownerTimeoutContext) cancel() {
	c.terminate(ownerTimeoutCanceled)
}

func (c *ownerTimeoutContext) terminate(next uint32) {
	c.state.CompareAndSwap(ownerTimeoutActive, next)
	arm := c.armed.Load()
	if arm == nil {
		return
	}
	arm.mu.Lock()
	pt := arm.timer
	arm.timer = nil
	if !arm.closed {
		arm.closed = true
		close(arm.done)
	}
	arm.mu.Unlock()

	p := c.pool
	p.mu.Lock()
	p.detachLocked(arm)
	p.mu.Unlock()

	if pt != nil {
		p.releaseTimer(pt)
	}
}
