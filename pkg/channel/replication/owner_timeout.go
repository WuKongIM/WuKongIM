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

	ownerTimeoutUnarmed uint32 = 0
	ownerTimeoutArming  uint32 = 1
	ownerTimeoutReady   uint32 = 2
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

// ownerTimeoutContext implements context.Context for one bounded peer-exchange
// or local-durability batch under a shared long-lived owner context. Armed
// synchronization, channel, timer, and intrusive list fields are embedded
// inline because every hot peer-exchange and local-durability call observes
// Done(), eliminating a second heap allocation per call. Instances remain
// unpooled so retained contexts stay memory-safe after cancel.
type ownerTimeoutContext struct {
	pool     *ownerTimeoutPool
	deadline time.Time
	state    atomic.Uint32
	// armedState pairs with state via Dekker ordering so cancel()/terminate()
	// avoids locking mu or pool.mu when Done() was never observed.
	armedState atomic.Uint32

	// inList, prev, and next are protected by pool.mu.
	inList bool
	prev   *ownerTimeoutContext
	next   *ownerTimeoutContext

	mu     sync.Mutex
	done   chan struct{}
	closed bool
	timer  *ownerTimeoutTimer
	notify func()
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

	// ctxPool recycles clean, non-observed ownerTimeoutContext structs for
	// audited synchronous callers via release(). Recycled structs carry no
	// live timer, channel, or list pointers so testing/synctest bubbles stay isolated.
	ctxPool sync.Pool

	mu            sync.Mutex
	ownerCanceled bool
	closed        bool
	timers        []*ownerTimeoutTimer
	head          *ownerTimeoutContext
	tail          *ownerTimeoutContext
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
		cur.terminate(ownerTimeoutCanceled)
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
	var c *ownerTimeoutContext
	if raw := p.ctxPool.Get(); raw != nil {
		c = raw.(*ownerTimeoutContext)
		c.pool = p
		c.deadline = deadline
		c.state.Store(ownerTimeoutActive)
		c.armedState.Store(ownerTimeoutUnarmed)
	} else {
		c = &ownerTimeoutContext{
			pool:     p,
			deadline: deadline,
		}
	}
	if p.ownerCanceledAtomic.Load() || p.ownerCtx.Err() != nil {
		c.state.Store(ownerTimeoutCanceled)
	} else if timeout <= 0 {
		c.state.Store(ownerTimeoutExpired)
	}
	return c
}

func (p *ownerTimeoutPool) attachAndPopTimerLocked(c *ownerTimeoutContext) (*ownerTimeoutTimer, bool) {
	if p.ownerCanceled {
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
	var pt *ownerTimeoutTimer
	if n := len(p.timers); n > 0 {
		pt = p.timers[n-1]
		p.timers[n-1] = nil
		p.timers = p.timers[:n-1]
	}
	return pt, true
}

func (p *ownerTimeoutPool) detachLocked(c *ownerTimeoutContext) {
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
	if c.armedState.Load() == ownerTimeoutReady {
		return c.done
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
	c.mu.Lock()
	if c.done != nil {
		ch := c.done
		c.mu.Unlock()
		return ch
	}
	// Dekker check: publish arming before reading state, while terminate()
	// updates state before reading armedState.
	c.armedState.Store(ownerTimeoutArming)
	if c.state.Load() != ownerTimeoutActive {
		c.done = closedOwnerTimeoutDone
		c.closed = true
		c.armedState.Store(ownerTimeoutReady)
		c.mu.Unlock()
		return closedOwnerTimeoutDone
	}
	if c.timer == nil {
		p := c.pool
		p.mu.Lock()
		pt, ok := p.attachAndPopTimerLocked(c)
		p.mu.Unlock()
		if !ok {
			c.state.CompareAndSwap(ownerTimeoutActive, ownerTimeoutCanceled)
			c.done = closedOwnerTimeoutDone
			c.closed = true
			c.armedState.Store(ownerTimeoutReady)
			c.mu.Unlock()
			return closedOwnerTimeoutDone
		}
		if pt == nil {
			pt = &ownerTimeoutTimer{}
		}
		c.timer = pt
		pt.arm(c, remaining)
	}
	done := make(chan struct{})
	c.done = done
	c.armedState.Store(ownerTimeoutReady)
	c.mu.Unlock()
	return done
}

// InstallCancelNotify registers a single non-blocking wake callback for
// termination without allocating a Done() channel. Callers must call
// DetachCancelNotify before releasing or recycling the target wake receiver.
func (c *ownerTimeoutContext) InstallCancelNotify(notify func()) (installed bool, alreadyDone bool) {
	if notify == nil {
		return false, false
	}
	if c.state.Load() != ownerTimeoutActive {
		return false, true
	}
	if c.pool.ownerCanceledAtomic.Load() || c.pool.ownerCtx.Err() != nil {
		c.state.CompareAndSwap(ownerTimeoutActive, ownerTimeoutCanceled)
		return false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(ownerTimeoutActive, ownerTimeoutExpired)
		return false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return false, false
	}
	// Dekker check: mark arming before rechecking state, while terminate()
	// updates state before reading armedState.
	if c.armedState.Load() == ownerTimeoutUnarmed {
		c.armedState.Store(ownerTimeoutArming)
	}
	if c.state.Load() != ownerTimeoutActive {
		c.mu.Unlock()
		return false, true
	}
	if c.timer == nil {
		p := c.pool
		p.mu.Lock()
		pt, ok := p.attachAndPopTimerLocked(c)
		p.mu.Unlock()
		if !ok {
			c.state.CompareAndSwap(ownerTimeoutActive, ownerTimeoutCanceled)
			c.mu.Unlock()
			return false, true
		}
		if pt == nil {
			pt = &ownerTimeoutTimer{}
		}
		c.timer = pt
		pt.arm(c, remaining)
	}
	c.notify = notify
	c.mu.Unlock()
	return true, false
}

// DetachCancelNotify clears the installed wake callback while holding c.mu so
// terminate() cannot invoke it after DetachCancelNotify returns.
func (c *ownerTimeoutContext) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}

func (c *ownerTimeoutContext) cancel() {
	c.terminate(ownerTimeoutCanceled)
}

// release cancels c and returns it to p.ctxPool ONLY when the caller is an
// audited synchronous non-retaining owner and c remained cleanly active with
// no observed Done() channel, no leaked notify callback, a cleanly disarmed
// (or unarmed) timer, and an uncanceled open pool. Any other state retires c
// to GC so retained contexts remain permanently memory-safe.
func (c *ownerTimeoutContext) release() {
	if !c.state.CompareAndSwap(ownerTimeoutActive, ownerTimeoutCanceled) {
		// Already expired or canceled; finish standard cleanup and retire to GC.
		c.terminate(ownerTimeoutCanceled)
		return
	}
	p := c.pool
	if c.armedState.Load() == ownerTimeoutUnarmed {
		if !p.ownerCanceledAtomic.Load() {
			p.mu.Lock()
			canRecycle := !p.closed && !p.ownerCanceled
			p.mu.Unlock()
			if canRecycle {
				c.deadline = time.Time{}
				c.state.Store(ownerTimeoutActive)
				c.armedState.Store(ownerTimeoutUnarmed)
				p.ctxPool.Put(c)
			}
		}
		return
	}
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	doneUsed := c.done != nil
	notifyStillSet := c.notify != nil
	notify := c.notify
	c.notify = nil
	if notify != nil {
		notify()
	}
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
	inListBefore := c.inList
	p.detachLocked(c)
	if pt != nil && timerStopped {
		if !p.closed && len(p.timers) < p.maxTimers {
			p.timers = append(p.timers, pt)
		} else {
			stopDroppedTimer = true
		}
	}
	canRecycle := !doneUsed && !notifyStillSet && timerStopped &&
		!p.closed && !p.ownerCanceled && (pt == nil || inListBefore)
	p.mu.Unlock()

	if stopDroppedTimer {
		pt.stopForClose()
	}
	if canRecycle {
		c.deadline = time.Time{}
		c.closed = false
		c.state.Store(ownerTimeoutActive)
		c.armedState.Store(ownerTimeoutUnarmed)
		p.ctxPool.Put(c)
	}
}

func (c *ownerTimeoutContext) terminate(next uint32) {
	c.state.CompareAndSwap(ownerTimeoutActive, next)
	if c.armedState.Load() == ownerTimeoutUnarmed {
		return
	}
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	notify := c.notify
	c.notify = nil
	if notify != nil {
		notify()
	}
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
