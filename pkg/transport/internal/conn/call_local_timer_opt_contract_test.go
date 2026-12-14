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

type strictLocalTimerNotifyContext struct {
	parent             context.Context
	mu                 sync.Mutex
	err                error
	notify             func()
	rejectLocalTimer   bool
	rejectCancelNotify bool
	panicOnDone        bool
	doneCalled         atomic.Int32
	localInstalled     atomic.Int32
	localDetached      atomic.Int32
	cancelInstalled    atomic.Int32
	cancelDetached     atomic.Int32
}

func (c *strictLocalTimerNotifyContext) Deadline() (time.Time, bool) {
	return time.Now().Add(time.Minute), true
}
func (c *strictLocalTimerNotifyContext) Value(key any) any {
	if c.parent == nil {
		return nil
	}
	return c.parent.Value(key)
}
func (c *strictLocalTimerNotifyContext) Err() error {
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
func (c *strictLocalTimerNotifyContext) Done() <-chan struct{} {
	c.doneCalled.Add(1)
	if c.panicOnDone {
		panic("unexpected Done() call on localTimerCancelNotifyContext")
	}
	if c.parent != nil {
		return c.parent.Done()
	}
	return nil
}
func (c *strictLocalTimerNotifyContext) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil || (c.parent != nil && c.parent.Err() != nil) {
		return nil, false, true
	}
	if c.rejectLocalTimer || c.notify != nil {
		return nil, false, false
	}
	c.notify = notify
	c.localInstalled.Add(1)
	var parentDone <-chan struct{}
	if c.parent != nil {
		parentDone = c.parent.Done()
	}
	return parentDone, true, false
}
func (c *strictLocalTimerNotifyContext) DetachLocalTimerNotify() {
	c.mu.Lock()
	c.notify = nil
	c.localDetached.Add(1)
	c.mu.Unlock()
}
func (c *strictLocalTimerNotifyContext) InstallCancelNotify(notify func()) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil || (c.parent != nil && c.parent.Err() != nil) {
		return false, true
	}
	if c.rejectCancelNotify || c.notify != nil {
		return false, false
	}
	c.notify = notify
	c.cancelInstalled.Add(1)
	return true, false
}
func (c *strictLocalTimerNotifyContext) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
	c.cancelDetached.Add(1)
	c.mu.Unlock()
}
func (c *strictLocalTimerNotifyContext) expire(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	fn := c.notify
	c.notify = nil
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// TestConnCallLocalTimerNotifyOptContract defines all failure modes for preferring
// InstallLocalTimerNotify in Conn.callInternal before implementation:
//  1. Normal RPC uses InstallLocalTimerNotify / DetachLocalTimerNotify and NEVER
//     calls InstallCancelNotify or ctx.Done().
//  2. Mid-flight local timer expiry wakes callInternal promptly without calling Done().
//  3. Mid-flight parent cancellation (via returned parentDone) wakes callInternal
//     promptly without calling ctx.Done().
//  4. Rejected InstallLocalTimerNotify falls back cleanly to InstallCancelNotify.
func TestConnCallLocalTimerNotifyOptContract(t *testing.T) {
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

	// 1. Normal RPC prefers InstallLocalTimerNotify and skips InstallCancelNotify / Done().
	p1, p1Cancel := context.WithCancel(context.Background())
	defer p1Cancel()
	ctx1 := &strictLocalTimerNotifyContext{parent: p1, panicOnDone: true}
	resp, err := clientConn.Call(ctx1, Outbound{
		Priority:  core.PriorityRPC,
		ServiceID: 7,
		Payload:   core.NewOwnedBuffer([]byte("ok"), nil),
	})
	if err != nil || string(resp) != "ok" {
		t.Fatalf("Call() = (%q, %v), want (ok, nil)", string(resp), err)
	}
	if ctx1.localInstalled.Load() != 1 || ctx1.localDetached.Load() != 1 {
		t.Fatalf("local install=%d detach=%d, want 1/1", ctx1.localInstalled.Load(), ctx1.localDetached.Load())
	}
	if ctx1.cancelInstalled.Load() != 0 || ctx1.doneCalled.Load() != 0 {
		t.Fatalf("unexpected cancelInstalled=%d doneCalled=%d", ctx1.cancelInstalled.Load(), ctx1.doneCalled.Load())
	}

	// 2. Mid-flight local timer expiry wakes promptly without Done().
	blockReply.Store(true)
	ctx2 := &strictLocalTimerNotifyContext{parent: context.Background(), panicOnDone: true}
	go func() {
		time.Sleep(10 * time.Millisecond)
		ctx2.expire(context.DeadlineExceeded)
	}()
	_, err = clientConn.Call(ctx2, Outbound{
		Priority:  core.PriorityRPC,
		ServiceID: 7,
		Payload:   core.NewOwnedBuffer([]byte("slow-local"), nil),
	})
	if !errors.Is(err, core.ErrTimeout) && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("local expiry err = %v, want timeout", err)
	}
	if ctx2.localDetached.Load() != 1 || ctx2.cancelInstalled.Load() != 0 || ctx2.doneCalled.Load() != 0 {
		t.Fatalf("local expiry detach=%d cancelInst=%d done=%d", ctx2.localDetached.Load(), ctx2.cancelInstalled.Load(), ctx2.doneCalled.Load())
	}

	// 3. Mid-flight parentDone cancel wakes promptly without calling ctx.Done().
	p3, p3Cancel := context.WithCancel(context.Background())
	ctx3 := &strictLocalTimerNotifyContext{parent: p3, panicOnDone: true}
	go func() {
		time.Sleep(10 * time.Millisecond)
		p3Cancel()
	}()
	_, err = clientConn.Call(ctx3, Outbound{
		Priority:  core.PriorityRPC,
		ServiceID: 7,
		Payload:   core.NewOwnedBuffer([]byte("slow-parent"), nil),
	})
	if !errors.Is(err, core.ErrCanceled) && !errors.Is(err, context.Canceled) {
		t.Fatalf("parent cancel err = %v, want canceled", err)
	}
	if ctx3.localDetached.Load() != 1 || ctx3.doneCalled.Load() != 0 {
		t.Fatalf("parent cancel detach=%d done=%d", ctx3.localDetached.Load(), ctx3.doneCalled.Load())
	}

	// 4. Rejected InstallLocalTimerNotify falls back to InstallCancelNotify.
	ctx4 := &strictLocalTimerNotifyContext{parent: context.Background(), rejectLocalTimer: true, panicOnDone: true}
	go func() {
		time.Sleep(10 * time.Millisecond)
		ctx4.expire(context.DeadlineExceeded)
	}()
	_, err = clientConn.Call(ctx4, Outbound{
		Priority:  core.PriorityRPC,
		ServiceID: 7,
		Payload:   core.NewOwnedBuffer([]byte("fallback-cn"), nil),
	})
	if !errors.Is(err, core.ErrTimeout) && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("fallback cancelNotify err = %v, want timeout", err)
	}
	if ctx4.cancelInstalled.Load() != 1 || ctx4.cancelDetached.Load() != 1 || ctx4.doneCalled.Load() != 0 {
		t.Fatalf("fallback counts cancel=%d/%d done=%d", ctx4.cancelInstalled.Load(), ctx4.cancelDetached.Load(), ctx4.doneCalled.Load())
	}

	close(releaseReply)
}
