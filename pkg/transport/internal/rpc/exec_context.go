package rpc

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const (
	execContextActive   uint32 = 0
	execContextCanceled uint32 = 1
	execContextExpired  uint32 = 2
)

var closedServiceExecDone = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// serviceExecContext implements context.Context for a single RPC handler
// invocation with lazy Done() channel, timer, and parent cancellation hooks.
// When handlers complete without calling Done(), zero timers, channels, or
// shared parent mutex acquisitions occur. Instances are never pooled.
type serviceExecContext struct {
	parent             context.Context
	serviceCtx         context.Context
	deadline           time.Time
	hasDeadline        bool
	deadlineFromParent bool

	// state and armed use a Dekker pattern so finish() avoids mu on the common
	// path where Done() was never invoked.
	state atomic.Uint32
	armed atomic.Bool

	mu          sync.Mutex
	done        chan struct{}
	timer       *time.Timer
	stopParent  func() bool
	stopService func() bool
}

func newServiceExecContext(parent, serviceCtx context.Context, timeout time.Duration) *serviceExecContext {
	var (
		deadline           time.Time
		hasDeadline        bool
		deadlineFromParent bool
	)
	if parentDeadline, ok := parent.Deadline(); ok {
		deadline = parentDeadline
		hasDeadline = true
		deadlineFromParent = true
	}
	if timeout > 0 {
		d := time.Now().Add(timeout)
		if !hasDeadline || d.Before(deadline) {
			deadline = d
			hasDeadline = true
			deadlineFromParent = false
		}
	}
	return &serviceExecContext{
		parent:             parent,
		serviceCtx:         serviceCtx,
		deadline:           deadline,
		hasDeadline:        hasDeadline,
		deadlineFromParent: deadlineFromParent,
	}
}

func (c *serviceExecContext) Deadline() (time.Time, bool) {
	return c.deadline, c.hasDeadline
}

func (c *serviceExecContext) Value(key any) any {
	return c.parent.Value(key)
}

func (c *serviceExecContext) Err() error {
	switch c.state.Load() {
	case execContextCanceled:
		return context.Canceled
	case execContextExpired:
		return context.DeadlineExceeded
	}
	if err := c.parent.Err(); err != nil {
		return err
	}
	if c.serviceCtx != nil {
		if err := c.serviceCtx.Err(); err != nil {
			return err
		}
	}
	if c.hasDeadline && !time.Now().Before(c.deadline) {
		c.terminate(execContextExpired)
		return context.DeadlineExceeded
	}
	return nil
}

func (c *serviceExecContext) Done() <-chan struct{} {
	if c.Err() != nil {
		return closedServiceExecDone
	}
	c.mu.Lock()
	c.armed.Store(true)
	if c.state.Load() != execContextActive {
		c.mu.Unlock()
		return closedServiceExecDone
	}
	if err := c.parent.Err(); err != nil {
		c.mu.Unlock()
		c.terminateWithError(err)
		return closedServiceExecDone
	}
	if c.serviceCtx != nil {
		if err := c.serviceCtx.Err(); err != nil {
			c.mu.Unlock()
			c.terminateWithError(err)
			return closedServiceExecDone
		}
	}
	var remaining time.Duration
	if c.hasDeadline {
		remaining = time.Until(c.deadline)
		if remaining <= 0 {
			c.mu.Unlock()
			c.terminate(execContextExpired)
			return closedServiceExecDone
		}
	}
	if c.done == nil {
		c.done = make(chan struct{})
		if c.parent.Done() != nil {
			c.stopParent = context.AfterFunc(c.parent, c.onParentDone)
		}
		if c.serviceCtx != nil && c.serviceCtx != c.parent && c.serviceCtx.Done() != nil {
			c.stopService = context.AfterFunc(c.serviceCtx, c.onServiceDone)
		}
		if c.hasDeadline && !c.deadlineFromParent {
			c.timer = time.AfterFunc(remaining, c.onExpire)
		}
	}
	ch := c.done
	c.mu.Unlock()
	return ch
}

func (c *serviceExecContext) finish() {
	c.terminate(execContextCanceled)
}

func (c *serviceExecContext) onExpire() {
	c.terminate(execContextExpired)
}

func (c *serviceExecContext) onParentDone() {
	c.terminateWithError(c.parent.Err())
}

func (c *serviceExecContext) onServiceDone() {
	c.terminateWithError(c.serviceCtx.Err())
}

func (c *serviceExecContext) terminateWithError(err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		c.terminate(execContextExpired)
		return
	}
	c.terminate(execContextCanceled)
}

func (c *serviceExecContext) terminate(target uint32) {
	if !c.state.CompareAndSwap(execContextActive, target) {
		return
	}
	if !c.armed.Load() {
		return
	}
	c.mu.Lock()
	done := c.done
	timer := c.timer
	stopParent := c.stopParent
	stopService := c.stopService
	c.timer = nil
	c.stopParent = nil
	c.stopService = nil
	c.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	if stopParent != nil {
		stopParent()
	}
	if stopService != nil {
		stopService()
	}
	if done != nil {
		close(done)
	}
}
