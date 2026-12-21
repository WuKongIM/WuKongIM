package multiraft

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type multiTokenBarrierCtx struct {
	mu                 sync.Mutex
	err                error
	nextToken          uint64
	callbacks          map[uint64]func()
	tokenInstallCalls  atomic.Int32
	tokenDetachCalls   atomic.Int32
	legacyInstallCalls atomic.Int32
	doneCalls          atomic.Int32
}

func newMultiTokenBarrierCtx() *multiTokenBarrierCtx {
	return &multiTokenBarrierCtx{callbacks: make(map[uint64]func())}
}

func (c *multiTokenBarrierCtx) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *multiTokenBarrierCtx) Value(any) any               { return nil }
func (c *multiTokenBarrierCtx) Done() <-chan struct{} {
	c.doneCalls.Add(1)
	ch := make(chan struct{})
	close(ch)
	return ch
}
func (c *multiTokenBarrierCtx) Err() error {
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	return err
}
func (c *multiTokenBarrierCtx) InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool) {
	c.tokenInstallCalls.Add(1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return nil, 0, false, true
	}
	c.nextToken++
	tok := c.nextToken
	c.callbacks[tok] = notify
	c.mu.Unlock()
	return nil, tok, true, false
}
func (c *multiTokenBarrierCtx) DetachLocalTimerNotifyToken(token uint64) {
	c.tokenDetachCalls.Add(1)
	c.mu.Lock()
	delete(c.callbacks, token)
	c.mu.Unlock()
}
func (c *multiTokenBarrierCtx) InstallCancelNotify(func()) (bool, bool) {
	c.legacyInstallCalls.Add(1)
	return false, false
}
func (c *multiTokenBarrierCtx) DetachCancelNotify() {}

func (c *multiTokenBarrierCtx) cancel(err error) {
	if err == nil {
		err = context.Canceled
	}
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	fns := make([]func(), 0, len(c.callbacks))
	for _, fn := range c.callbacks {
		fns = append(fns, fn)
	}
	clear(c.callbacks)
	c.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

// TestReadBarrierTokenNotifyOptContract verifies that ReadBarrier and
// ReadBarriersInto prefer InstallLocalTimerNotifyToken/DetachLocalTimerNotifyToken
// over single-slot InstallCancelNotify/Done(), allowing concurrent callers sharing
// one multi-token context to attach, cancel, and detach cleanly without Done() allocs.
func TestReadBarrierTokenNotifyOptContract(t *testing.T) {
	// Create a 3-node cluster with 2 leader slots on node 1, then drop quorum so
	// both ReadBarrier and ReadBarriers stay in-flight awaiting ReadIndex acks.
	c := newMultiSlotBatchTestCluster(t, []NodeID{1, 2, 3})
	c.bootstrapSlot(t, 301, 1, []NodeID{1, 2, 3})
	c.bootstrapSlot(t, 302, 1, []NodeID{1, 2, 3})

	// Drop node 1 -> followers 2 and 3 so ReadIndex stays pending until canceled.
	c.mu.Lock()
	c.dropped[[2]NodeID{1, 2}] = true
	c.dropped[[2]NodeID{1, 3}] = true
	c.mu.Unlock()

	sharedCtx := newMultiTokenBarrierCtx()
	var wg sync.WaitGroup
	var singleErr error
	var batchErrs []error

	wg.Add(2)
	go func() {
		defer wg.Done()
		singleErr = c.runtimes[1].ReadBarrier(sharedCtx, 301)
	}()
	go func() {
		defer wg.Done()
		batchErrs = c.runtimes[1].ReadBarriers(sharedCtx, []SlotID{301, 302})
	}()

	deadline := time.Now().Add(2 * time.Second)
	for sharedCtx.tokenInstallCalls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if got := sharedCtx.tokenInstallCalls.Load(); got < 2 {
		t.Fatalf("tokenInstallCalls = %d, want >= 2 (legacy=%d done=%d)",
			got, sharedCtx.legacyInstallCalls.Load(), sharedCtx.doneCalls.Load())
	}
	if sharedCtx.doneCalls.Load() != 0 {
		t.Fatalf("doneCalls = %d, want 0", sharedCtx.doneCalls.Load())
	}

	sharedCtx.cancel(context.Canceled)
	wg.Wait()

	if !errors.Is(singleErr, context.Canceled) {
		t.Fatalf("singleErr = %v, want context.Canceled", singleErr)
	}
	for i, e := range batchErrs {
		if !errors.Is(e, context.Canceled) {
			t.Fatalf("batchErrs[%d] = %v, want context.Canceled", i, e)
		}
	}
	if sharedCtx.tokenDetachCalls.Load() != sharedCtx.tokenInstallCalls.Load() {
		t.Fatalf("tokenDetachCalls = %d != tokenInstallCalls = %d",
			sharedCtx.tokenDetachCalls.Load(), sharedCtx.tokenInstallCalls.Load())
	}
	if sharedCtx.doneCalls.Load() != 0 {
		t.Fatalf("doneCalls after cancel = %d, want 0", sharedCtx.doneCalls.Load())
	}
}
