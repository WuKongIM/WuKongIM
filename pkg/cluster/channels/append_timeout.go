package channels

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	appendTimeoutActive   uint32 = 0
	appendTimeoutCanceled uint32 = 1
	appendTimeoutExpired  uint32 = 2

	appendTimeoutUnarmed uint32 = 0
	appendTimeoutArming  uint32 = 1
	appendTimeoutReady   uint32 = 2

	maxAppendTimeoutTimers = 32
)

var closedAppendTimeoutDone = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

// appendTimeoutTimer wraps one reusable time.AfterFunc timer owned by an
// appendTimeoutPool. It is recycled only when timer.Stop() returns true so no
// concurrent timer firing can observe a reassigned target.
type appendTimeoutTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *appendTimeoutContext
}

func (pt *appendTimeoutTimer) arm(target *appendTimeoutContext, d time.Duration) {
	pt.mu.Lock()
	pt.target = target
	if pt.t == nil {
		pt.t = time.AfterFunc(d, pt.fire)
	} else {
		pt.t.Reset(d)
	}
	pt.mu.Unlock()
}

func (pt *appendTimeoutTimer) disarm() bool {
	pt.mu.Lock()
	stopped := pt.t != nil && pt.t.Stop()
	pt.target = nil
	pt.mu.Unlock()
	return stopped
}

func (pt *appendTimeoutTimer) stopForClose() {
	pt.mu.Lock()
	if pt.t != nil {
		pt.t.Stop()
	}
	pt.target = nil
	pt.mu.Unlock()
}

func (pt *appendTimeoutTimer) fire() {
	pt.mu.Lock()
	target := pt.target
	pt.target = nil
	pt.mu.Unlock()
	if target != nil {
		target.terminate(appendTimeoutExpired, false)
	}
}

// appendTimeoutPool is an instance-scoped timer pool embedded in channels.Service
// to avoid per-append context.WithTimeout / time.AfterFunc / Done() allocations.
// Its zero value is ready for use and close() stops and drops all pooled timers.
type appendTimeoutPool struct {
	mu     sync.Mutex
	closed bool
	timers []*appendTimeoutTimer
}

// acquire returns an appendTimeoutContext bounding parent to timeout, or nil
// when parent is already canceled or already carries an equal/tighter deadline.
func (p *appendTimeoutPool) acquire(parent context.Context, timeout time.Duration) *appendTimeoutContext {
	if parent == nil {
		parent = context.Background()
	}
	if parent.Err() != nil {
		return nil
	}
	deadline := time.Now().Add(timeout)
	if parentDeadline, ok := parent.Deadline(); ok && !parentDeadline.After(deadline) {
		return nil
	}
	return &appendTimeoutContext{
		pool:     p,
		parent:   parent,
		deadline: deadline,
	}
}

func (p *appendTimeoutPool) getTimer() *appendTimeoutTimer {
	if p == nil {
		return &appendTimeoutTimer{}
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
	return &appendTimeoutTimer{}
}

func (p *appendTimeoutPool) releaseTimer(pt *appendTimeoutTimer) {
	if pt == nil {
		return
	}
	if !pt.disarm() || p == nil {
		return
	}
	p.mu.Lock()
	if !p.closed && len(p.timers) < maxAppendTimeoutTimers {
		p.timers = append(p.timers, pt)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	pt.stopForClose()
}

func (p *appendTimeoutPool) close() {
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

// localTimerCancelNotifyContext is the optional zero-allocation chaining hook
// shared across internal deadline/timeout contexts.
type localTimerCancelNotifyContext interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

// appendTimeoutContext implements context.Context with lazy Done() creation and
// zero-allocation timer wake hooks. Instances remain unpooled so retained
// contexts stay memory-safe after cancel.
type appendTimeoutContext struct {
	pool       *appendTimeoutPool
	parent     context.Context
	deadline   time.Time
	state      atomic.Uint32
	armedState atomic.Uint32

	mu                 sync.Mutex
	done               chan struct{}
	closed             bool
	timer              *appendTimeoutTimer
	stopParent         func() bool
	parentLCN          localTimerCancelNotifyContext
	cancelFromParentFn func()
	notify             func()
}

func (c *appendTimeoutContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

func (c *appendTimeoutContext) Value(key any) any {
	return c.parent.Value(key)
}

func (c *appendTimeoutContext) Err() error {
	switch c.state.Load() {
	case appendTimeoutExpired:
		return context.DeadlineExceeded
	case appendTimeoutCanceled:
		if err := c.parent.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	if err := c.parent.Err(); err != nil {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutCanceled)
		return err
	}
	if !time.Now().Before(c.deadline) {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutExpired)
		return context.DeadlineExceeded
	}
	return nil
}

func (c *appendTimeoutContext) Done() <-chan struct{} {
	if c.state.Load() != appendTimeoutActive {
		return closedAppendTimeoutDone
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutCanceled)
		return closedAppendTimeoutDone
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutExpired)
		return closedAppendTimeoutDone
	}
	c.mu.Lock()
	if c.done != nil {
		done := c.done
		c.mu.Unlock()
		return done
	}
	if c.armedState.Load() == appendTimeoutUnarmed {
		c.armedState.Store(appendTimeoutArming)
	}
	if c.state.Load() != appendTimeoutActive {
		c.done = closedAppendTimeoutDone
		c.closed = true
		c.armedState.Store(appendTimeoutReady)
		c.mu.Unlock()
		return closedAppendTimeoutDone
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
	c.armedState.Store(appendTimeoutReady)
	c.mu.Unlock()
	return done
}

// InstallLocalTimerNotify arms only the pooled timeout timer and returns
// parent.Done() directly (or chains into parent.InstallLocalTimerNotify when
// supported) so single-waiter selects observe both timer expiry and parent
// cancellation without allocating a child Done() channel or context.AfterFunc.
func (c *appendTimeoutContext) InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool) {
	if notify == nil {
		return nil, false, false
	}
	if c.state.Load() != appendTimeoutActive {
		return nil, false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutCanceled)
		return nil, false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutExpired)
		return nil, false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return nil, false, false
	}
	if c.armedState.Load() == appendTimeoutUnarmed {
		c.armedState.Store(appendTimeoutArming)
	}
	if c.state.Load() != appendTimeoutActive {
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
		lcn      localTimerCancelNotifyContext
		cancelFn func()
	)
	if p, ok := c.parent.(localTimerCancelNotifyContext); ok {
		lcn = p
		if c.cancelFromParentFn == nil {
			c.cancelFromParentFn = c.cancelFromParent
		}
		cancelFn = c.cancelFromParentFn
	}
	c.armedState.Store(appendTimeoutReady)
	c.mu.Unlock()

	if lcn != nil {
		gpDone, parentInstalled, parentAlreadyDone := lcn.InstallLocalTimerNotify(cancelFn)
		if parentAlreadyDone {
			c.terminate(appendTimeoutCanceled, true)
			return nil, false, true
		}
		if parentInstalled {
			c.mu.Lock()
			if c.state.Load() != appendTimeoutActive || c.notify == nil {
				wasDone := c.state.Load() != appendTimeoutActive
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
// chained parent local-timer notifier outside c.mu so terminate cannot invoke
// notify after DetachLocalTimerNotify returns and lock order stays acyclic.
func (c *appendTimeoutContext) DetachLocalTimerNotify() {
	c.mu.Lock()
	c.notify = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
	c.mu.Unlock()
	if parentLCN != nil {
		parentLCN.DetachLocalTimerNotify()
	}
}

// InstallCancelNotify registers a single non-blocking wake callback for both
// timeout expiry and parent cancellation without allocating a Done() channel.
func (c *appendTimeoutContext) InstallCancelNotify(notify func()) (installed bool, alreadyDone bool) {
	if notify == nil {
		return false, false
	}
	if c.state.Load() != appendTimeoutActive {
		return false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutCanceled)
		return false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(appendTimeoutActive, appendTimeoutExpired)
		return false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return false, false
	}
	if c.armedState.Load() == appendTimeoutUnarmed {
		c.armedState.Store(appendTimeoutArming)
	}
	if c.state.Load() != appendTimeoutActive {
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
	c.armedState.Store(appendTimeoutReady)
	c.mu.Unlock()
	return true, false
}

// DetachCancelNotify clears the installed wake callback under c.mu.
func (c *appendTimeoutContext) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}

func (c *appendTimeoutContext) cancel() {
	c.terminate(appendTimeoutCanceled, false)
}

func (c *appendTimeoutContext) cancelFromParent() {
	c.terminate(appendTimeoutCanceled, true)
}

func (c *appendTimeoutContext) terminate(next uint32, fromParent bool) {
	c.state.CompareAndSwap(appendTimeoutActive, next)
	if c.armedState.Load() == appendTimeoutUnarmed {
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
