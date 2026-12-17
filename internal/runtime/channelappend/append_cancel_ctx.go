package channelappend

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxCoalesceTimers    = 512
	maxAppendCancelCtxs  = 512
	appendCancelActive   = uint32(0)
	appendCancelCanceled = uint32(1)
	appendCancelUnarmed  = uint32(0)
	appendCancelArming   = uint32(1)
	appendCancelReady    = uint32(2)
)

var closedAppendCancelDone = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

// coalesceTimerPool is a Group-scoped pool of stopped, drained *time.Timer
// instances shared across churning channelWriter goroutines so each writer does
// not allocate its own timer when coalescing inbox arrivals. Instance scoping
// keeps timers isolated across testing/synctest bubbles.
type coalesceTimerPool struct {
	mu     sync.Mutex
	closed bool
	timers []*time.Timer
}

func (p *coalesceTimerPool) acquire(d time.Duration) *time.Timer {
	if p != nil {
		p.mu.Lock()
		if !p.closed {
			if n := len(p.timers); n > 0 {
				t := p.timers[n-1]
				p.timers[n-1] = nil
				p.timers = p.timers[:n-1]
				p.mu.Unlock()
				t.Reset(d)
				return t
			}
		}
		p.mu.Unlock()
	}
	return time.NewTimer(d)
}

func (p *coalesceTimerPool) release(t *time.Timer) {
	if t == nil {
		return
	}
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	if p == nil {
		return
	}
	p.mu.Lock()
	if !p.closed && len(p.timers) < maxCoalesceTimers {
		p.timers = append(p.timers, t)
	}
	p.mu.Unlock()
}

func (p *coalesceTimerPool) drain() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	timers := p.timers
	p.timers = nil
	p.mu.Unlock()
	for _, t := range timers {
		if t != nil {
			t.Stop()
		}
	}
}

type appendLocalTimerCancelNotifier interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

type appendCancelNotifier interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

// appendCancelPool is a Group-scoped freelist of clean appendCancelContext
// instances, avoiding per-append context.WithCancel and downstream cancelCtx.Done()
// channel allocations while retiring any context that experienced an error,
// panic, cancellation, or Done() observation.
type appendCancelPool struct {
	mu     sync.Mutex
	closed bool
	ctxs   []*appendCancelContext
}

func (p *appendCancelPool) acquire(parent context.Context) *appendCancelContext {
	if parent == nil {
		parent = context.Background()
	}
	var c *appendCancelContext
	if p != nil {
		p.mu.Lock()
		if !p.closed {
			if n := len(p.ctxs); n > 0 {
				c = p.ctxs[n-1]
				p.ctxs[n-1] = nil
				p.ctxs = p.ctxs[:n-1]
			}
		}
		p.mu.Unlock()
	}
	if c == nil {
		c = &appendCancelContext{}
		c.cancelFromParentFn = c.cancelFromParent
	}
	c.pool = p
	c.parent = parent
	c.clean = false
	c.armedState.Store(appendCancelUnarmed)
	c.doneObserved.Store(false)
	if parent.Err() != nil {
		c.state.Store(appendCancelCanceled)
	} else {
		c.state.Store(appendCancelActive)
	}
	return c
}

func (p *appendCancelPool) putContext(c *appendCancelContext) {
	if p == nil || c == nil {
		return
	}
	p.mu.Lock()
	if !p.closed && len(p.ctxs) < maxAppendCancelCtxs {
		p.ctxs = append(p.ctxs, c)
	}
	p.mu.Unlock()
}

func (p *appendCancelPool) drain() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	clear(p.ctxs)
	p.ctxs = nil
	p.mu.Unlock()
}

// appendCancelContext implements context.Context plus zero-allocation
// InstallLocalTimerNotify / InstallCancelNotify chaining for appendBatchContext.
type appendCancelContext struct {
	pool         *appendCancelPool
	parent       context.Context
	clean        bool
	state        atomic.Uint32
	armedState   atomic.Uint32
	doneObserved atomic.Bool

	mu                 sync.Mutex
	done               chan struct{}
	closed             bool
	stopParent         func() bool
	parentLCN          appendLocalTimerCancelNotifier
	parentCN           appendCancelNotifier
	cancelFromParentFn func()
	notify             func()
}

func (c *appendCancelContext) Deadline() (time.Time, bool) {
	return c.parent.Deadline()
}

func (c *appendCancelContext) Value(key any) any {
	return c.parent.Value(key)
}

func (c *appendCancelContext) Err() error {
	if c.state.Load() == appendCancelCanceled {
		if err := c.parent.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	if err := c.parent.Err(); err != nil {
		c.state.CompareAndSwap(appendCancelActive, appendCancelCanceled)
		return err
	}
	return nil
}

func (c *appendCancelContext) Done() <-chan struct{} {
	c.doneObserved.Store(true)
	if c.state.Load() != appendCancelActive {
		return closedAppendCancelDone
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(appendCancelActive, appendCancelCanceled)
		return closedAppendCancelDone
	}
	c.mu.Lock()
	if c.done != nil {
		done := c.done
		c.mu.Unlock()
		return done
	}
	if c.armedState.Load() == appendCancelUnarmed {
		c.armedState.Store(appendCancelArming)
	}
	if c.state.Load() != appendCancelActive {
		c.done = closedAppendCancelDone
		c.closed = true
		c.armedState.Store(appendCancelReady)
		c.mu.Unlock()
		return closedAppendCancelDone
	}
	if c.stopParent == nil && c.parent.Done() != nil {
		c.stopParent = context.AfterFunc(c.parent, c.cancelFromParentFn)
	}
	done := make(chan struct{})
	c.done = done
	c.armedState.Store(appendCancelReady)
	c.mu.Unlock()
	return done
}

// InstallLocalTimerNotify registers a single wake callback for explicit cancel()
// and chains into parent's notifier or returns parent.Done() directly so
// downstream appendTimeoutContext / ReadBarrier waits never materialize a child
// Done() channel.
func (c *appendCancelContext) InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool) {
	if notify == nil {
		return nil, false, false
	}
	if c.state.Load() != appendCancelActive {
		return nil, false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(appendCancelActive, appendCancelCanceled)
		return nil, false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return nil, false, false
	}
	if c.armedState.Load() == appendCancelUnarmed {
		c.armedState.Store(appendCancelArming)
	}
	if c.state.Load() != appendCancelActive {
		c.mu.Unlock()
		return nil, false, true
	}
	c.notify = notify
	var (
		lcn appendLocalTimerCancelNotifier
		cn  appendCancelNotifier
	)
	if p, ok := c.parent.(appendLocalTimerCancelNotifier); ok {
		lcn = p
	} else if p, ok := c.parent.(appendCancelNotifier); ok {
		cn = p
	}
	cancelFn := c.cancelFromParentFn
	c.armedState.Store(appendCancelReady)
	c.mu.Unlock()

	if lcn != nil {
		gpDone, parentInstalled, parentAlreadyDone := lcn.InstallLocalTimerNotify(cancelFn)
		if parentAlreadyDone {
			c.terminate(true)
			return nil, false, true
		}
		if parentInstalled {
			c.mu.Lock()
			if c.state.Load() != appendCancelActive || c.notify == nil {
				wasDone := c.state.Load() != appendCancelActive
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
	if cn != nil {
		parentInstalled, parentAlreadyDone := cn.InstallCancelNotify(cancelFn)
		if parentAlreadyDone {
			c.terminate(true)
			return nil, false, true
		}
		if parentInstalled {
			c.mu.Lock()
			if c.state.Load() != appendCancelActive || c.notify == nil {
				wasDone := c.state.Load() != appendCancelActive
				c.notify = nil
				c.mu.Unlock()
				cn.DetachCancelNotify()
				return nil, false, wasDone
			}
			c.parentCN = cn
			c.mu.Unlock()
			return nil, true, false
		}
	}
	return c.parent.Done(), true, false
}

func (c *appendCancelContext) DetachLocalTimerNotify() {
	c.mu.Lock()
	c.notify = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
	parentCN := c.parentCN
	c.parentCN = nil
	c.mu.Unlock()
	if parentLCN != nil {
		parentLCN.DetachLocalTimerNotify()
	}
	if parentCN != nil {
		parentCN.DetachCancelNotify()
	}
}

func (c *appendCancelContext) InstallCancelNotify(notify func()) (installed bool, alreadyDone bool) {
	if notify == nil {
		return false, false
	}
	if c.state.Load() != appendCancelActive {
		return false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(appendCancelActive, appendCancelCanceled)
		return false, true
	}
	c.mu.Lock()
	if c.notify != nil {
		c.mu.Unlock()
		return false, false
	}
	if c.armedState.Load() == appendCancelUnarmed {
		c.armedState.Store(appendCancelArming)
	}
	if c.state.Load() != appendCancelActive {
		c.mu.Unlock()
		return false, true
	}
	if c.stopParent == nil && c.parent.Done() != nil {
		c.stopParent = context.AfterFunc(c.parent, c.cancelFromParentFn)
	}
	c.notify = notify
	c.armedState.Store(appendCancelReady)
	c.mu.Unlock()
	return true, false
}

func (c *appendCancelContext) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
	c.mu.Unlock()
}

func (c *appendCancelContext) markClean() {
	if c != nil {
		c.clean = true
	}
}

func (c *appendCancelContext) cancel() {
	if c == nil {
		return
	}
	c.terminate(false)
}

// releaseIfClean recycles c into its appendCancelPool ONLY when markClean() was
// called and no Done() observation, parent cancel, or uncleared hook occurred.
func (c *appendCancelContext) releaseIfClean() {
	if c == nil {
		return
	}
	if !c.clean {
		c.terminate(false)
		return
	}
	if c.pool == nil || c.doneObserved.Load() || c.parent.Err() != nil {
		c.terminate(false)
		return
	}
	if !c.state.CompareAndSwap(appendCancelActive, appendCancelCanceled) {
		c.terminate(false)
		return
	}
	if c.armedState.Load() == appendCancelUnarmed {
		if c.doneObserved.Load() || c.parent.Err() != nil {
			return
		}
		pool := c.pool
		c.pool = nil
		c.parent = nil
		c.clean = false
		c.state.Store(appendCancelActive)
		pool.putContext(c)
		return
	}
	c.mu.Lock()
	stopParent := c.stopParent
	c.stopParent = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
	parentCN := c.parentCN
	c.parentCN = nil
	notify := c.notify
	c.notify = nil
	canRecycle := !c.doneObserved.Load() &&
		c.done == nil &&
		!c.closed &&
		stopParent == nil &&
		parentLCN == nil &&
		parentCN == nil &&
		notify == nil &&
		c.parent.Err() == nil
	if notify != nil {
		notify()
	}
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()

	if parentLCN != nil {
		parentLCN.DetachLocalTimerNotify()
	}
	if parentCN != nil {
		parentCN.DetachCancelNotify()
	}
	if stopParent != nil {
		stopParent()
	}
	if canRecycle && !c.doneObserved.Load() && c.parent.Err() == nil {
		pool := c.pool
		c.pool = nil
		c.parent = nil
		c.clean = false
		c.armedState.Store(appendCancelUnarmed)
		c.state.Store(appendCancelActive)
		pool.putContext(c)
	}
}

func (c *appendCancelContext) cancelFromParent() {
	c.terminate(true)
}

func (c *appendCancelContext) terminate(fromParent bool) {
	c.state.CompareAndSwap(appendCancelActive, appendCancelCanceled)
	if c.armedState.Load() == appendCancelUnarmed {
		return
	}
	c.mu.Lock()
	stopParent := c.stopParent
	c.stopParent = nil
	parentLCN := c.parentLCN
	c.parentLCN = nil
	parentCN := c.parentCN
	c.parentCN = nil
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
	if !fromParent && parentCN != nil {
		parentCN.DetachCancelNotify()
	}
	if stopParent != nil {
		stopParent()
	}
}
