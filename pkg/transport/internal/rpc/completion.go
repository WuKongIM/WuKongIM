package rpc

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

// CompletionPool caches Conn-scoped Completion owners and their buffered wakeup
// channels so steady-state inter-node RPC calls avoid per-call struct and channel
// allocations. Callers must call Close during connection teardown so no channels
// outlive a connection or testing/synctest bubble.
type CompletionPool struct {
	mu     sync.Mutex
	free   []*Completion
	maxCap int
	closed bool
}

// NewCompletionPool creates a bounded connection-scoped Completion pool.
func NewCompletionPool(maxCap int) *CompletionPool {
	if maxCap <= 0 {
		maxCap = 64
	}
	return &CompletionPool{maxCap: maxCap}
}

// Acquire returns a Completion owned by the caller (initial refcount 1). When
// the pool is closed, it falls back to an unpooled Completion.
func (p *CompletionPool) Acquire(ctx context.Context, wantOwned bool) *Completion {
	if p == nil {
		return newCompletion(ctx, wantOwned)
	}
	deadline, hasDeadline := ctx.Deadline()
	if hasDeadline {
		deadline = normalizeCompletionDeadline(deadline, time.Now())
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return &Completion{ctx: ctx, deadline: deadline, hasDeadline: hasDeadline, done: make(chan struct{}), wantOwned: wantOwned}
	}
	var c *Completion
	if n := len(p.free); n > 0 {
		c = p.free[n-1]
		p.free[n-1] = nil
		p.free = p.free[:n-1]
	}
	p.mu.Unlock()
	if c == nil {
		c = &Completion{
			done: make(chan struct{}, 1),
			pool: p,
		}
		c.wakeFn = c.Wake
	}
	c.ctx = ctx
	c.deadline = deadline
	c.hasDeadline = hasDeadline
	c.wantOwned = wantOwned
	c.decided = false
	c.sendKnown = false
	c.notified = false
	c.result = CompletionResult{}
	c.refs.Store(1)
	return c
}

// Close seals the pool and drops all cached completions and channels.
func (p *CompletionPool) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	clear(p.free)
	p.free = nil
	p.mu.Unlock()
}

func (p *CompletionPool) release(c *Completion) {
	if p == nil || c == nil {
		return
	}
	c.ctx = nil
	c.deadline = time.Time{}
	c.hasDeadline = false
	c.wantOwned = false
	c.decided = false
	c.sendKnown = false
	c.notified = false
	c.result = CompletionResult{}
	select {
	case <-c.done:
	default:
	}
	p.mu.Lock()
	if !p.closed && len(p.free) < p.maxCap {
		p.free = append(p.free, c)
	}
	p.mu.Unlock()
}

// Completion owns one RPC's terminal decision independently of waiter scheduling.
// Payload copying and context methods run outside mu; locked decisions only assign
// bounded scalar state. A response remains provisional until Send succeeds.
type Completion struct {
	// mu serializes candidate, cancellation, shutdown, and the Send prerequisite.
	mu sync.Mutex
	// ctx is consulted only outside mu; deadline retains a monotonic reference.
	ctx         context.Context
	deadline    time.Time
	hasDeadline bool
	// done closes once (unpooled) or receives one token (pooled) when ready.
	done      chan struct{}
	wantOwned bool
	decided   bool
	sendKnown bool
	notified  bool
	// result remains provisional until sendKnown, then immutable once decided.
	result CompletionResult
	// pool, refs, and wakeFn manage multi-owner recycling and zero-alloc cancel
	// wakeups for Conn-pooled completions.
	pool   *CompletionPool
	refs   atomic.Int32
	wakeFn func()
}

// Wake non-blockingly signals a pooled Completion's buffered wakeup channel so
// a caller waiting on Done() rechecks Resolve() without needing ctx.Done().
func (c *Completion) Wake() {
	if c == nil || c.pool == nil {
		return
	}
	select {
	case c.done <- struct{}{}:
	default:
	}
}

// PoolWakeFunc returns the pre-bound Wake callback for pooled completions, or
// nil for unpooled completions.
func (c *Completion) PoolWakeFunc() func() {
	if c == nil || c.pool == nil {
		return nil
	}
	return c.wakeFn
}

func (c *Completion) retain() {
	if c == nil || c.pool == nil {
		return
	}
	c.refs.Add(1)
}

// Release drops one ownership reference on a pooled Completion and recycles it
// once the caller, PendingTable entry, and any concurrent response reader have
// all finished touching it. It is a no-op for unpooled completions.
func (c *Completion) Release() {
	if c == nil || c.pool == nil {
		return
	}
	if c.refs.Add(-1) == 0 {
		c.pool.release(c)
	}
}

// CompletionResult distinguishes caller cancellation from a remote typed error.
// LocalContext permits only the winning caller cancellation to send a cancel frame.
type CompletionResult struct {
	Response     Response
	LocalContext bool
}

// NewCompletion captures the caller deadline on a monotonic reference. It does
// not add a timer or goroutine; the caller's existing context provides wakeups.
func NewCompletion(ctx context.Context) *Completion {
	return newCompletion(ctx, false)
}

// NewOwnedCompletion creates a Completion that retains pooled response ownership
// in Response.OwnedPayload instead of copying the inbound response frame.
func NewOwnedCompletion(ctx context.Context) *Completion {
	return newCompletion(ctx, true)
}

func newCompletion(ctx context.Context, wantOwned bool) *Completion {
	deadline, hasDeadline := ctx.Deadline()
	if hasDeadline {
		deadline = normalizeCompletionDeadline(deadline, time.Now())
	}
	return &Completion{ctx: ctx, deadline: deadline, hasDeadline: hasDeadline, done: make(chan struct{}), wantOwned: wantOwned}
}

// WantOwned reports whether the caller owns and releases Response.OwnedPayload.
func (c *Completion) WantOwned() bool { return c.wantOwned }

func normalizeCompletionDeadline(deadline, now time.Time) time.Time {
	return now.Add(deadline.Sub(now))
}

// Done wakes the waiter only after both Send and a terminal decision are known.
func (c *Completion) Done() <-chan struct{} { return c.done }

// Publish commits a fully copied response if it precedes the captured deadline.
// The timestamp is acquired while owning the decision, so lock wait counts toward
// the budget. A trace's Notified boundary is this commit, not a channel send.
func (c *Completion) Publish(response Response) bool {
	contextErr := c.ctx.Err()
	c.mu.Lock()
	defer c.mu.Unlock()
	var at time.Time
	if c.hasDeadline || response.ReceiveTiming != nil {
		at = time.Now()
	}
	return c.publishLocked(response, at, contextErr)
}

func (c *Completion) publishLocked(response Response, at time.Time, contextErr error) bool {
	if c.decided {
		return false
	}
	if contextErr != nil {
		c.decideContextLocked(contextErr)
		return false
	}
	if c.hasDeadline && !at.Before(c.deadline) {
		c.decideContextLocked(context.DeadlineExceeded)
		return false
	}
	if response.ReceiveTiming != nil {
		response.ReceiveTiming.Notified = at
	}
	c.result = CompletionResult{Response: response}
	c.decided = true
	c.notifyLocked()
	return true
}

// SendResult fixes the send prerequisite once. An original send error overrides
// a provisional response or cancellation; a later duplicate cannot revise it.
func (c *Completion) SendResult(err error) {
	var displaced core.OwnedBuffer
	c.mu.Lock()
	if c.sendKnown {
		c.mu.Unlock()
		return
	}
	c.sendKnown = true
	if err != nil {
		displaced = c.result.Response.OwnedPayload
		c.result = CompletionResult{Response: Response{Err: err}}
		c.decided = true
	}
	c.notifyLocked()
	c.mu.Unlock()
	displaced.Release()
}

// Resolve arbitrates every wakeup against the same immutable owner decision.
// Context methods are deliberately evaluated before acquiring the owner lock.
func (c *Completion) Resolve(connectionErr error) (CompletionResult, bool) {
	contextErr := c.ctx.Err()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.resolveLocked(contextErr, connectionErr)
}

func (c *Completion) resolveLocked(contextErr, connectionErr error) (CompletionResult, bool) {
	if !c.decided {
		if contextErr != nil {
			c.decideContextLocked(contextErr)
		} else if connectionErr != nil {
			c.result = CompletionResult{Response: Response{Err: connectionErr}}
			c.decided = true
			c.notifyLocked()
		}
	}
	return c.result, c.sendKnown && c.decided
}

// Fail settles an undecided owner after it has been detached from index locks.
// A response already committed before connection shutdown retains precedence.
func (c *Completion) Fail(err error) {
	if err == nil {
		err = core.ErrStopped
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.decided {
		return
	}
	c.result = CompletionResult{Response: Response{Err: err}}
	c.decided = true
	c.notifyLocked()
}

func (c *Completion) decideContextLocked(err error) {
	if err == context.Canceled {
		err = core.ErrCanceled
	}
	c.result = CompletionResult{Response: Response{Err: err}, LocalContext: true}
	c.decided = true
	c.notifyLocked()
}

func (c *Completion) notifyLocked() {
	if c.sendKnown && c.decided && !c.notified {
		c.notified = true
		if c.pool != nil {
			select {
			case c.done <- struct{}{}:
			default:
			}
			return
		}
		close(c.done)
	}
}
