package rpc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

func TestServiceExecContextFailureModes(t *testing.T) {
	t.Run("service timeout expires handler", func(t *testing.T) {
		svc := NewService(1, func(ctx context.Context, _ []byte) ([]byte, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}, core.ServiceOptions{
			Concurrency:   1,
			QueueSize:     4,
			MaxQueueBytes: 1024,
			Timeout:       20 * time.Millisecond,
		}, nil)
		defer svc.Stop()

		replyCh := make(chan Response, 1)
		if err := svc.Enqueue(Request{
			Context: context.Background(),
			Payload: core.NewOwnedBuffer([]byte("x"), nil),
			Reply:   replyCh,
		}); err != nil {
			t.Fatalf("Enqueue() error = %v", err)
		}
		resp := <-replyCh
		if !errors.Is(resp.Err, core.ErrTimeout) {
			t.Fatalf("response err = %v, want ErrTimeout", resp.Err)
		}
	})

	t.Run("cancel running honors tighter caller deadline and caller cancel", func(t *testing.T) {
		var (
			mu       sync.Mutex
			seenDead time.Time
			hasDead  bool
		)
		svc := NewService(2, func(ctx context.Context, _ []byte) ([]byte, error) {
			d, ok := ctx.Deadline()
			mu.Lock()
			seenDead = d
			hasDead = ok
			mu.Unlock()
			<-ctx.Done()
			return nil, ctx.Err()
		}, core.ServiceOptions{
			Concurrency:   2,
			QueueSize:     4,
			MaxQueueBytes: 1024,
			Timeout:       5 * time.Second,
			CancelRunning: true,
		}, nil)
		defer svc.Stop()

		callerCtx, callerCancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
		defer callerCancel()
		wantDeadline, _ := callerCtx.Deadline()

		replyCh := make(chan Response, 1)
		if err := svc.Enqueue(Request{
			Context: callerCtx,
			Payload: core.NewOwnedBuffer([]byte("x"), nil),
			Reply:   replyCh,
		}); err != nil {
			t.Fatalf("Enqueue() error = %v", err)
		}
		resp := <-replyCh
		if !errors.Is(resp.Err, core.ErrTimeout) {
			t.Fatalf("caller deadline err = %v, want ErrTimeout", resp.Err)
		}
		mu.Lock()
		gotDead, gotHas := seenDead, hasDead
		mu.Unlock()
		if !gotHas || gotDead.After(wantDeadline.Add(time.Millisecond)) {
			t.Fatalf("handler deadline = (%v, %v), want <= %v", gotDead, gotHas, wantDeadline)
		}

		cCtx, cCancel := context.WithCancel(context.Background())
		replyCh2 := make(chan Response, 1)
		if err := svc.Enqueue(Request{
			Context: cCtx,
			Payload: core.NewOwnedBuffer([]byte("y"), nil),
			Reply:   replyCh2,
		}); err != nil {
			t.Fatalf("Enqueue(cancel) error = %v", err)
		}
		time.Sleep(10 * time.Millisecond)
		cCancel()
		resp2 := <-replyCh2
		if !errors.Is(resp2.Err, core.ErrCanceled) {
			t.Fatalf("caller cancel err = %v, want ErrCanceled", resp2.Err)
		}
	})

	t.Run("cancel running detached from caller when disabled and cancels on Stop", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		svc := NewService(3, func(ctx context.Context, _ []byte) ([]byte, error) {
			close(entered)
			select {
			case <-release:
				return []byte("ok"), ctx.Err()
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}, core.ServiceOptions{
			Concurrency:   1,
			QueueSize:     4,
			MaxQueueBytes: 1024,
			Timeout:       time.Second,
			CancelRunning: false,
		}, nil)
		defer svc.Stop()

		callerCtx, callerCancel := context.WithCancel(context.Background())
		replyCh := make(chan Response, 1)
		if err := svc.Enqueue(Request{
			Context: callerCtx,
			Payload: core.NewOwnedBuffer([]byte("x"), nil),
			Reply:   replyCh,
		}); err != nil {
			t.Fatalf("Enqueue() error = %v", err)
		}
		<-entered
		callerCancel()
		time.Sleep(10 * time.Millisecond)
		close(release)
		resp := <-replyCh
		if resp.Err != nil || string(resp.Payload) != "ok" {
			t.Fatalf("detached handler got (%q, %v), want (ok, nil)", resp.Payload, resp.Err)
		}
	})

	t.Run("service Stop cancels running CancelRunning handler", func(t *testing.T) {
		entered := make(chan struct{})
		svc := NewService(4, func(ctx context.Context, _ []byte) ([]byte, error) {
			close(entered)
			<-ctx.Done()
			return nil, ctx.Err()
		}, core.ServiceOptions{
			Concurrency:   1,
			QueueSize:     4,
			MaxQueueBytes: 1024,
			Timeout:       time.Hour,
			CancelRunning: true,
		}, nil)

		replyCh := make(chan Response, 1)
		if err := svc.Enqueue(Request{
			Context: context.Background(),
			Payload: core.NewOwnedBuffer([]byte("x"), nil),
			Reply:   replyCh,
		}); err != nil {
			t.Fatalf("Enqueue() error = %v", err)
		}
		<-entered
		svc.Stop()
		resp := <-replyCh
		if !errors.Is(resp.Err, core.ErrCanceled) {
			t.Fatalf("Stop cancel err = %v, want ErrCanceled", resp.Err)
		}
	})

	t.Run("context retained after return observes closed Done and Canceled plus trace value propagation", func(t *testing.T) {
		type ctxKey struct{}
		var retained context.Context
		var seenTrace *rpctrace.Trace
		var seenCustom any

		svc := NewService(5, func(ctx context.Context, _ []byte) ([]byte, error) {
			retained = ctx
			seenTrace = rpctrace.From(ctx)
			seenCustom = ctx.Value(ctxKey{})
			// Deliberately do NOT call ctx.Done() inside handler.
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return []byte("done"), nil
		}, core.ServiceOptions{
			Concurrency:   1,
			QueueSize:     4,
			MaxQueueBytes: 1024,
			Timeout:       time.Hour,
			CancelRunning: true,
		}, nil)
		defer svc.Stop()

		tr := &rpctrace.Trace{}
		reqCtx := rpctrace.With(context.WithValue(context.Background(), ctxKey{}, "val"), tr)
		replyCh := make(chan Response, 1)
		if err := svc.Enqueue(Request{
			Context: reqCtx,
			Payload: core.NewOwnedBuffer([]byte("x"), nil),
			Reply:   replyCh,
		}); err != nil {
			t.Fatalf("Enqueue() error = %v", err)
		}
		resp := <-replyCh
		if resp.Err != nil || string(resp.Payload) != "done" {
			t.Fatalf("resp = (%q, %v), want (done, nil)", resp.Payload, resp.Err)
		}
		if seenTrace != tr {
			t.Fatalf("trace did not propagate: got %v, want %v", seenTrace, tr)
		}
		if seenCustom != "val" {
			t.Fatalf("custom context value = %v, want val", seenCustom)
		}
		select {
		case <-retained.Done():
		case <-time.After(time.Second):
			t.Fatal("retained context Done() did not close after handler return")
		}
		if !errors.Is(retained.Err(), context.Canceled) {
			t.Fatalf("retained context Err() = %v, want Canceled", retained.Err())
		}
	})
}

func BenchmarkServiceHandleNoDoneFastPath(b *testing.B) {
	svc := NewService(10, func(ctx context.Context, payload []byte) ([]byte, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return payload, nil
	}, core.ServiceOptions{
		Concurrency:   1,
		QueueSize:     4,
		MaxQueueBytes: 1024,
		Timeout:       30 * time.Second,
		CancelRunning: false,
	}, nil)
	defer svc.Stop()

	payload := []byte("hello")
	responder := noopBorrowedResponder{}
	req := Request{
		Context:   svc.ctx,
		Payload:   core.NewOwnedBuffer(payload, nil),
		Responder: responder,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := svc.handle(req); err != nil {
			b.Fatalf("handle() error = %v", err)
		}
	}
}

func BenchmarkServiceHandleCancelRunningNoDone(b *testing.B) {
	svc := NewService(11, func(ctx context.Context, payload []byte) ([]byte, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return payload, nil
	}, core.ServiceOptions{
		Concurrency:   1,
		QueueSize:     4,
		MaxQueueBytes: 1024,
		Timeout:       30 * time.Second,
		CancelRunning: true,
	}, nil)
	defer svc.Stop()

	callerCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	payload := []byte("hello")
	req := Request{
		Context:   callerCtx,
		Payload:   core.NewOwnedBuffer(payload, nil),
		Responder: noopBorrowedResponder{},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := svc.handle(req); err != nil {
			b.Fatalf("handle() error = %v", err)
		}
	}
}

type noopBorrowedResponder struct{}

func (noopBorrowedResponder) RespondBorrowed(Response) {}
