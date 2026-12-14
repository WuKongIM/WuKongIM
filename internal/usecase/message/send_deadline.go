package message

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	sendDeadlineActive   uint32 = 0
	sendDeadlineCanceled uint32 = 1
	sendDeadlineExpired  uint32 = 2

	sendDeadlineUnarmed uint32 = 0
	sendDeadlineArming  uint32 = 1
	sendDeadlineReady   uint32 = 2

	maxSendDeadlineTimers = 64
)

var closedSendDeadlineDone = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

type sendDeadlineLocalTimerNotifier interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

// sendDeadlineTimer wraps one reusable time.AfterFunc timer owned by a
// sendDeadlinePool. It is recycled only when timer.Stop() returns true so no
// concurrent timer firing can observe a reassigned target.
type sendDeadlineTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *sendDeadlineContext
}

func (pt *sendDeadlineTimer) arm(target *sendDeadlineContext, d time.Duration) {
	pt.mu.Lock()
	pt.target = target
	if pt.t == nil {
		pt.t = time.AfterFunc(d, pt.fire)
	} else {
		pt.t.Reset(d)
	}
	pt.mu.Unlock()
}

func (pt *sendDeadlineTimer) disarm() bool {
	pt.mu.Lock()
	stopped := pt.t != nil && pt.t.Stop()
	pt.target = nil
	pt.mu.Unlock()
	return stopped
}

func (pt *sendDeadlineTimer) stopForClose() {
	pt.mu.Lock()
	if pt.t != nil {
		pt.t.Stop()
	}
	pt.target = nil
	pt.mu.Unlock()
}

func (pt *sendDeadlineTimer) fire() {
	pt.mu.Lock()
	target := pt.target
	pt.target = nil
	pt.mu.Unlock()
	if target != nil {
		target.terminate(sendDeadlineExpired, false)
	}
}

// sendDeadlinePool is an instance-scoped timer pool embedded in message.App so
// per-SEND deadline contexts avoid context.WithDeadline, time.AfterFunc,
// Done() channel, and CancelFunc closure allocations while remaining isolated
// per App instance (including inside testing/synctest bubbles).
type sendDeadlinePool struct {
	mu     sync.Mutex
	closed bool
	timers []*sendDeadlineTimer
}

func (p *sendDeadlinePool) acquire(parent context.Context, deadline time.Time) *sendDeadlineContext {
	if parent == nil {
		parent = context.Background()
	}
	dc := &sendDeadlineContext{
		pool:     p,
		parent:   parent,
		deadline: deadline,
	}
	if parent.Err() != nil {
		dc.state.Store(sendDeadlineCanceled)
	} else if !time.Now().Before(deadline) {
		dc.state.Store(sendDeadlineExpired)
	}
	return dc
}

func (p *sendDeadlinePool) getTimer() *sendDeadlineTimer {
	if p == nil {
		return &sendDeadlineTimer{}
	}
	p.mu.Lock()
	if n := len(p.timers); n > 0 {
		pt := p.timers[n-1]
		p.timers[n-1] = nil
		p.timers = p.timers[:n-1]
		p.mu.Unlock()
		return pt
	}
	p.mu.Unlock()
	return &sendDeadlineTimer{}
}

func (p *sendDeadlinePool) releaseTimer(pt *sendDeadlineTimer) {
	if pt == nil {
		return
	}
	if !pt.disarm() || p == nil {
		return
	}
	p.mu.Lock()
	if !p.closed && len(p.timers) < maxSendDeadlineTimers {
		p.timers = append(p.timers, pt)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	pt.stopForClose()
}

func (p *sendDeadlinePool) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	timers := p.timers
	p.timers = nil
	p.mu.Unlock()
	for _, pt := range timers {
		pt.stopForClose()
	}
}

// sendDeadlineContext implements context.Context with lazy Done() allocation
// and zero-allocation InstallLocalTimerNotify / InstallCancelNotify wake hooks.
// Instances remain unpooled so retained contexts stay memory-safe after cancel.
type sendDeadlineContext struct {
	pool       *sendDeadlinePool
	parent     context.Context
	deadline   time.Time
	state      atomic.Uint32
	armedState atomic.Uint32

	mu                 sync.Mutex
	done               chan struct{}
	closed             bool
	timer              *sendDeadlineTimer
	stopParent         func() bool
	parentLCN          sendDeadlineLocalTimerNotifier
	cancelFromParentFn func()
	notify             func()
}

func (c *sendDeadlineContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

func (c *sendDeadlineContext) Value(key any) any {
	return c.parent.Value(key)
}

func (c *sendDeadlineContext) Err() error {
	switch c.state.Load() {
	case sendDeadlineExpired:
		return context.DeadlineExceeded
	case sendDeadlineCanceled:
		if err := c.parent.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	if err := c.parent.Err(); err != nil {
		c.state.CompareAndSwap(sendDeadlineActive, sendDeadlineCanceled)
		return err
	}
	if !time.Now().Before(c.deadline) {
		c.state.CompareAndSwap(sendDeadlineActive, sendDeadlineExpired)
		return context.DeadlineExceeded
	}
	return nil
}

func (c *sendDeadlineContext) Done() <-chan struct{} {
	if c.state.Load() != sendDeadlineActive {
		return closedSendDeadlineDone
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(sendDeadlineActive, sendDeadlineCanceled)
		return closedSendDeadlineDone
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(sendDeadlineActive, sendDeadlineExpired)
		return closedSendDeadlineDone
	}
	c.mu.Lock()
	if c.done != nil {
		done := c.done
		c.mu.Unlock()
		return done
	}
	if c.armedState.Load() == sendDeadlineUnarmed {
		c.armedState.Store(sendDeadlineArming)
	}
	if c.state.Load() != sendDeadlineActive {
		c.done = closedSendDeadlineDone
		c.closed = true
		c.armedState.Store(sendDeadlineReady)
		c.mu.Unlock()
		return closedSendDeadlineDone
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	if c.stopParent == nil && c.parent.Done() != nil {
		c.stopParent = context.AfterFunc(c.parent, c.cancelFromParent)
	}
	done := make(chan struct{})
	c.done = done
	c.armedState.Store(sendDeadlineReady)
	c.mu.Unlock()
	return done
}

// InstallLocalTimerNotify arms only the pooled deadline timer and returns
// parent.Done() directly (or chains into parent.InstallLocalTimerNotify when
// supported) so downstream single-waiter selects avoid allocating a child Done()
// channel or context.AfterFunc watcher.
func (c *sendDeadlineContext) InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool) {
	if notify == nil {
		return nil, false, false
	}
	if c.state.Load() != sendDeadlineActive {
		return nil, false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(sendDeadlineActive, sendDeadlineCanceled)
		return nil, false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(sendDeadlineActive, sendDeadlineExpired)
		return nil, false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return nil, false, false
	}
	if c.armedState.Load() == sendDeadlineUnarmed {
		c.armedState.Store(sendDeadlineArming)
	}
	if c.state.Load() != sendDeadlineActive {
		c.mu.Unlock()
		return nil, false, true
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	c.notify = notify
	var (
		lcn      sendDeadlineLocalTimerNotifier
		cancelFn func()
	)
	if p, ok := c.parent.(sendDeadlineLocalTimerNotifier); ok {
		lcn = p
		if c.cancelFromParentFn == nil {
			c.cancelFromParentFn = c.cancelFromParent
		}
		cancelFn = c.cancelFromParentFn
	}
	c.armedState.Store(sendDeadlineReady)
	c.mu.Unlock()

	if lcn != nil {
		gpDone, parentInstalled, parentAlreadyDone := lcn.InstallLocalTimerNotify(cancelFn)
		if parentAlreadyDone {
			c.terminate(sendDeadlineCanceled, true)
			return nil, false, true
		}
		if parentInstalled {
			c.mu.Lock()
			if c.state.Load() != sendDeadlineActive || c.notify == nil {
				wasDone := c.state.Load() != sendDeadlineActive
				c.notify = nil
				c.mu.Unlock()
				lcn.DetachLocalTimerNotify()
				return nil, false, wasDone
			}
			c.parentLCN = lcn
			c.mu.Unlock()
			return gpDone, true, false
		}
	}
	return c.parent.Done(), true, false
}

// DetachLocalTimerNotify clears the wake callback under c.mu and detaches any
// chained parent local-timer notifier outside c.mu.
func (c *sendDeadlineContext) DetachLocalTimerNotify() {
	c.mu.Lock()
	c.notify = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
	c.mu.Unlock()
	if parentLCN != nil {
		parentLCN.DetachLocalTimerNotify()
	}
}

// InstallCancelNotify registers one non-blocking wake callback for both
// deadline expiry and parent cancellation without allocating a Done() channel.
func (c *sendDeadlineContext) InstallCancelNotify(notify func()) (installed bool, alreadyDone bool) {
	if notify == nil {
		return false, false
	}
	if c.state.Load() != sendDeadlineActive {
		return false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(sendDeadlineActive, sendDeadlineCanceled)
		return false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(sendDeadlineActive, sendDeadlineExpired)
		return false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return false, false
	}
	if c.armedState.Load() == sendDeadlineUnarmed {
		c.armedState.Store(sendDeadlineArming)
	}
	if c.state.Load() != sendDeadlineActive {
		c.mu.Unlock()
		return false, true
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	if c.stopParent == nil && c.parent.Done() != nil {
		c.stopParent = context.AfterFunc(c.parent, c.cancelFromParent)
	}
	c.notify = notify
	c.armedState.Store(sendDeadlineReady)
	c.mu.Unlock()
	return true, false
}

// DetachCancelNotify clears the installed wake callback under c.mu.
func (c *sendDeadlineContext) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}

func (c *sendDeadlineContext) cancel() {
	if c == nil {
		return
	}
	c.terminate(sendDeadlineCanceled, false)
}

func (c *sendDeadlineContext) cancelFromParent() {
	c.terminate(sendDeadlineCanceled, true)
}

func (c *sendDeadlineContext) terminate(next uint32, fromParent bool) {
	c.state.CompareAndSwap(sendDeadlineActive, next)
	if c.armedState.Load() == sendDeadlineUnarmed {
		return
	}
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	stopParent := c.stopParent
	c.stopParent = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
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

	if !fromParent && parentLCN != nil {
		parentLCN.DetachLocalTimerNotify()
	}
	if stopParent != nil {
		stopParent()
	}
	if pt != nil {
		c.pool.releaseTimer(pt)
	}
}
