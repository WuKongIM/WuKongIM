package conn

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
	"github.com/WuKongIM/WuKongIM/pkg/transport/wire"
)

type strictMultiTokenLocalTimerContext struct {
	parent          context.Context
	mu              sync.Mutex
	err             error
	slots           [4]func()
	gens            [4]uint32
	rejectToken     bool
	panicOnDone     bool
	doneCalled      atomic.Int32
	tokenInstalled  atomic.Int32
	tokenDetached   atomic.Int32
	singleInstalled atomic.Int32
	singleDetached  atomic.Int32
}

func (c *strictMultiTokenLocalTimerContext) Deadline() (time.Time, bool) {
	return time.Now().Add(time.Minute), true
}

func (c *strictMultiTokenLocalTimerContext) Value(key any) any {
	if c.parent == nil {
		return nil
	}
	return c.parent.Value(key)
}

func (c *strictMultiTokenLocalTimerContext) Err() error {
	c.mu.Lock()
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return err
	}
	if c.parent != nil {
		return c.parent.Err()
	}
	return nil
}

func (c *strictMultiTokenLocalTimerContext) Done() <-chan struct{} {
	c.doneCalled.Add(1)
	if c.panicOnDone {
		panic("unexpected Done() call on strictMultiTokenLocalTimerContext")
	}
	if c.parent != nil {
		return c.parent.Done()
	}
	return nil
}

func (c *strictMultiTokenLocalTimerContext) InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil || (c.parent != nil && c.parent.Err() != nil) {
		return nil, 0, false, true
	}
	if c.rejectToken {
		return nil, 0, false, false
	}
	for i := range c.slots {
		if c.slots[i] == nil {
			c.slots[i] = notify
			c.gens[i]++
			tok := (uint64(c.gens[i]) << 8) | uint64(i+1)
			c.tokenInstalled.Add(1)
			var pd <-chan struct{}
			if c.parent != nil {
				pd = c.parent.Done()
			}
			return pd, tok, true, false
		}
	}
	return nil, 0, false, false
}

func (c *strictMultiTokenLocalTimerContext) DetachLocalTimerNotifyToken(token uint64) {
	slot := int(token&0xff) - 1
	gen := uint32(token >> 8)
	if slot < 0 || slot >= len(c.slots) {
		return
	}
	c.mu.Lock()
	if c.gens[slot] == gen && c.slots[slot] != nil {
		c.slots[slot] = nil
		c.tokenDetached.Add(1)
	}
	c.mu.Unlock()
}

func (c *strictMultiTokenLocalTimerContext) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil || (c.parent != nil && c.parent.Err() != nil) {
		return nil, false, true
	}
	if c.slots[0] != nil {
		return nil, false, false
	}
	c.slots[0] = notify
	c.singleInstalled.Add(1)
	var pd <-chan struct{}
	if c.parent != nil {
		pd = c.parent.Done()
	}
	return pd, true, false
}

func (c *strictMultiTokenLocalTimerContext) DetachLocalTimerNotify() {
	c.mu.Lock()
	if c.slots[0] != nil {
		c.slots[0] = nil
		c.singleDetached.Add(1)
	}
	c.mu.Unlock()
}

func (c *strictMultiTokenLocalTimerContext) expire(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	var fns [4]func()
	copy(fns[:], c.slots[:])
	c.slots = [4]func(){}
	c.mu.Unlock()
	for _, fn := range fns {
		if fn != nil {
			fn()
		}
	}
}

// TestConnCallLocalTimerTokenNotifyOptContract defines all failure modes for
// preferring InstallLocalTimerNotifyToken in Conn.callInternal before
// implementation:
//  1. Concurrent RPCs sharing one multi-token context both install/detach via
//     InstallLocalTimerNotifyToken with 0 Done() calls.
//  2. Mid-flight timer expiry wakes ALL concurrent calls sharing the context.
//  3. Rejected token install falls back cleanly to InstallLocalTimerNotify.
func TestConnCallLocalTimerTokenNotifyOptContract(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	var blockReply atomic.Bool
	releaseReply := make(chan struct{})
	var serverConn *Conn
	serverDispatcher := notifyTestDispatch(func(_ context.Context, in Inbound) {
		defer in.Payload.Release()
		if in.Kind != core.FrameKindRPCRequest && in.Kind != core.FrameKindRPCBudgetRequest {
			return
		}
		if blockReply.Load() {
			<-releaseReply
		}
		body := append([]byte{wire.ResponseOK}, in.Payload.Bytes()...)
		_ = serverConn.Send(context.Background(), Outbound{
			Kind:      core.FrameKindRPCResponse,
			Priority:  core.PriorityRPC,
			ServiceID: in.ServiceID,
			RequestID: in.RequestID,
			Payload:   core.NewOwnedBuffer(body, nil),
		})
	})

	clientConn := New(c1, Config{Limits: testLimits()}, nil)
	serverConn = New(c2, Config{Limits: testLimits()}, serverDispatcher)
	clientConn.Start()
	serverConn.Start()
	defer clientConn.Close(nil)
	defer serverConn.Close(nil)

	// 1 & 2. Two concurrent blocked RPCs share one multi-token context and both wake on expiry with 0 Done() calls.
	blockReply.Store(true)
	sharedCtx := &strictMultiTokenLocalTimerContext{parent: context.Background(), panicOnDone: true}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[idx] = clientConn.Call(sharedCtx, Outbound{
				Priority:  core.PriorityRPC,
				ServiceID: 7,
				Payload:   core.NewOwnedBuffer([]byte("concurrent"), nil),
			})
		}()
	}
	deadline := time.Now().Add(time.Second)
	for sharedCtx.tokenInstalled.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if sharedCtx.tokenInstalled.Load() != 2 {
		t.Fatalf("tokenInstalled = %d, want 2 (Conn.callInternal must prefer InstallLocalTimerNotifyToken)", sharedCtx.tokenInstalled.Load())
	}
	sharedCtx.expire(context.DeadlineExceeded)
	wg.Wait()
	for i, err := range errs {
		if !errors.Is(err, core.ErrTimeout) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("concurrent call %d err = %v, want timeout", i, err)
		}
	}
	if sharedCtx.doneCalled.Load() != 0 || sharedCtx.singleInstalled.Load() != 0 {
		t.Fatalf("unexpected fallback: doneCalled=%d singleInstalled=%d", sharedCtx.doneCalled.Load(), sharedCtx.singleInstalled.Load())
	}

	// 3. Rejected token install falls back cleanly to single InstallLocalTimerNotify.
	blockReply.Store(false)
	close(releaseReply)
	fallbackCtx := &strictMultiTokenLocalTimerContext{parent: context.Background(), rejectToken: true, panicOnDone: true}
	resp, err := clientConn.Call(fallbackCtx, Outbound{
		Priority:  core.PriorityRPC,
		ServiceID: 7,
		Payload:   core.NewOwnedBuffer([]byte("fallback"), nil),
	})
	if err != nil || string(resp) != "fallback" {
		t.Fatalf("fallback Call = (%q, %v), want (fallback, nil)", string(resp), err)
	}
	if fallbackCtx.singleInstalled.Load() != 1 || fallbackCtx.singleDetached.Load() != 1 || fallbackCtx.doneCalled.Load() != 0 {
		t.Fatalf("fallback counts single=%d/%d done=%d", fallbackCtx.singleInstalled.Load(), fallbackCtx.singleDetached.Load(), fallbackCtx.doneCalled.Load())
	}
}
