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
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/rpc"
	"github.com/WuKongIM/WuKongIM/pkg/transport/wire"
)

type strictCancelNotifyContext struct {
	mu          sync.Mutex
	err         error
	notify      func()
	doneCalled  atomic.Int32
	installed   atomic.Int32
	detached    atomic.Int32
	rejectInst  bool
	doneCh      chan struct{}
	panicOnDone bool
}

func (c *strictCancelNotifyContext) Deadline() (time.Time, bool) { return time.Time{}, false }
func (c *strictCancelNotifyContext) Value(any) any               { return nil }
func (c *strictCancelNotifyContext) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}
func (c *strictCancelNotifyContext) Done() <-chan struct{} {
	c.doneCalled.Add(1)
	if c.panicOnDone {
		panic("unexpected Done() call on cancelNotifyContext")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.doneCh == nil {
		c.doneCh = make(chan struct{})
		if c.err != nil {
			close(c.doneCh)
		}
	}
	return c.doneCh
}
func (c *strictCancelNotifyContext) InstallCancelNotify(notify func()) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return false, true
	}
	if c.rejectInst || c.notify != nil {
		return false, false
	}
	c.notify = notify
	c.installed.Add(1)
	return true, false
}
func (c *strictCancelNotifyContext) DetachCancelNotify() {
	c.mu.Lock()
	c.notify = nil
	c.detached.Add(1)
	c.mu.Unlock()
}
func (c *strictCancelNotifyContext) cancel(err error) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return
	}
	c.err = err
	if c.notify != nil {
		c.notify()
		c.notify = nil
	}
	if c.doneCh != nil {
		close(c.doneCh)
	}
	c.mu.Unlock()
}

type notifyTestDispatch func(context.Context, Inbound)

func (f notifyTestDispatch) Dispatch(ctx context.Context, in Inbound) { f(ctx, in) }

// TestConnCallCancelNotifyOptContract verifies failure modes for cancelNotifyContext
// integration in Conn.callInternal:
//  1. Normal RPC completes without calling ctx.Done() and always detaches before return.
//  2. Mid-flight cancellation through InstallCancelNotify wakes callInternal promptly
//     with exact context error without calling ctx.Done().
//  3. Already-canceled context resolves immediately without calling ctx.Done().
//  4. Rejected InstallCancelNotify falls back cleanly to ctx.Done().
func TestConnCallCancelNotifyOptContract(t *testing.T) {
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

	// 1. Normal RPC never calls Done(), installs and detaches cleanly.
	ctx1 := &strictCancelNotifyContext{panicOnDone: true}
	resp, err := clientConn.Call(ctx1, Outbound{
		Priority:  core.PriorityRPC,
		ServiceID: 7,
		Payload:   core.NewOwnedBuffer([]byte("ping"), nil),
	})
	if err != nil || string(resp) != "ping" {
		t.Fatalf("Call() = (%q, %v), want (ping, nil)", string(resp), err)
	}
	if ctx1.doneCalled.Load() != 0 {
		t.Fatalf("expected 0 Done() calls, got %d", ctx1.doneCalled.Load())
	}
	if ctx1.installed.Load() != 1 || ctx1.detached.Load() != 1 {
		t.Fatalf("expected installed=1 detached=1, got %d / %d", ctx1.installed.Load(), ctx1.detached.Load())
	}

	// 2. Mid-flight cancel wakes callInternal without calling Done().
	blockReply.Store(true)
	ctx2 := &strictCancelNotifyContext{panicOnDone: true}
	go func() {
		time.Sleep(10 * time.Millisecond)
		ctx2.cancel(context.DeadlineExceeded)
	}()
	_, err = clientConn.Call(ctx2, Outbound{
		Priority:  core.PriorityRPC,
		ServiceID: 7,
		Payload:   core.NewOwnedBuffer([]byte("slow"), nil),
	})
	if !errors.Is(err, core.ErrTimeout) && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("mid-flight cancel err = %v, want timeout", err)
	}
	if ctx2.doneCalled.Load() != 0 {
		t.Fatalf("expected 0 Done() calls on cancel notify, got %d", ctx2.doneCalled.Load())
	}
	if ctx2.detached.Load() != 1 {
		t.Fatalf("expected detach on cancel, got %d", ctx2.detached.Load())
	}

	// 3. Fallback to Done() when InstallCancelNotify returns (false, false).
	ctx3 := &strictCancelNotifyContext{rejectInst: true}
	go func() {
		time.Sleep(10 * time.Millisecond)
		ctx3.cancel(context.Canceled)
	}()
	_, err = clientConn.Call(ctx3, Outbound{
		Priority:  core.PriorityRPC,
		ServiceID: 7,
		Payload:   core.NewOwnedBuffer([]byte("fallback"), nil),
	})
	if !errors.Is(err, core.ErrCanceled) && !errors.Is(err, context.Canceled) {
		t.Fatalf("fallback cancel err = %v, want canceled", err)
	}
	if ctx3.doneCalled.Load() == 0 {
		t.Fatalf("expected Done() fallback when InstallCancelNotify rejected")
	}

	// 4. Already canceled context returns immediately without Done().
	ctx4 := &strictCancelNotifyContext{panicOnDone: true, err: context.Canceled}
	_, err = clientConn.Call(ctx4, Outbound{
		Priority:  core.PriorityRPC,
		ServiceID: 7,
		Payload:   core.NewOwnedBuffer([]byte("precanceled"), nil),
	})
	if err == nil {
		t.Fatalf("expected error on pre-canceled context")
	}
	if ctx4.doneCalled.Load() != 0 {
		t.Fatalf("expected 0 Done() calls on pre-canceled context, got %d", ctx4.doneCalled.Load())
	}
	close(releaseReply)
	_ = rpc.Response{}
}
