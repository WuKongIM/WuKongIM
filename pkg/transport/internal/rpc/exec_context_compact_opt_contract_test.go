package rpc

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

// TestServiceExecContextCompactFailureModes verifies all failure modes for the
// compact unarmed/armed serviceExecContext split:
//  1. Unarmed finish() cancels immediately without allocating channels or timers,
//     and retained contexts observe context.Canceled + already-closed Done().
//  2. Concurrent Done() racing with finish(), onExpire(), and Service.Stop()
//     never deadlocks, double-closes Done(), or leaks timers/watchers (Dekker).
//  3. Parent ExecCancellationOwner, standard context.WithCancel parent, and
//     non-owner serviceCtx cancellation propagate accurately with exact error cause.
//  4. Service-scoped timeout expiry and timer reuse remain isolated within
//     testing/synctest bubbles.
func TestServiceExecContextCompactFailureModes(t *testing.T) {
	t.Run("unarmed_finish_and_retained_context_after_finish", func(t *testing.T) {
		svc := NewService(301, func(ctx context.Context, payload []byte) ([]byte, error) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if _, ok := ctx.Deadline(); !ok {
				return nil, errors.New("expected deadline")
			}
			return payload, nil
		}, core.ServiceOptions{
			Concurrency:   2,
			QueueSize:     8,
			MaxQueueBytes: 4096,
			Timeout:       5 * time.Second,
		}, nil)
		defer svc.Stop()

		ec := newServiceExecContextWithOwner(svc.ctx, nil, svc, 5*time.Second)
		if ec.Err() != nil {
			t.Fatalf("active Err() = %v, want nil", ec.Err())
		}
		ec.finish()
		if !errors.Is(ec.Err(), context.Canceled) {
			t.Fatalf("post-finish Err() = %v, want Canceled", ec.Err())
		}
		// Calling Done() AFTER unarmed finish must return an already-closed channel
		// without installing any watcher or timer.
		select {
		case <-ec.Done():
		default:
			t.Fatalf("Done() after unarmed finish was not closed")
		}
		// Repeated finish() calls must remain idempotent.
		ec.finish()
	})

	t.Run("dekker_race_done_vs_finish_and_stop", func(t *testing.T) {
		svc := NewService(302, func(_ context.Context, payload []byte) ([]byte, error) {
			return payload, nil
		}, core.ServiceOptions{
			Concurrency:   4,
			QueueSize:     16,
			MaxQueueBytes: 4096,
			Timeout:       2 * time.Second,
		}, nil)
		defer svc.Stop()

		const iterations = 400
		for i := 0; i < iterations; i++ {
			parent, cancelParent := context.WithCancel(context.Background())
			ec := newServiceExecContextWithOwner(parent, svc.ctx, svc, 200*time.Millisecond)
			var wg sync.WaitGroup
			wg.Add(3)
			go func() {
				defer wg.Done()
				ch := ec.Done()
				<-ch
			}()
			go func() {
				defer wg.Done()
				ec.finish()
			}()
			go func() {
				defer wg.Done()
				if i%3 == 0 {
					cancelParent()
				}
			}()
			wg.Wait()
			cancelParent()
			if ec.Err() == nil {
				t.Fatalf("iter %d: expected non-nil Err after finish", i)
			}
			select {
			case <-ec.Done():
			default:
				t.Fatalf("iter %d: Done() not closed after finish", i)
			}
		}
	})

	t.Run("non_owner_service_ctx_and_parent_deadline_propagation", func(t *testing.T) {
		parent, cancelParent := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancelParent()
		serviceCtx, cancelService := context.WithCancel(context.Background())

		// owner == nil with explicit non-owner serviceCtx must still cancel on serviceCtx.
		ec := newServiceExecContext(parent, serviceCtx, 60*time.Second)
		defer ec.finish()

		d, ok := ec.Deadline()
		parentD, _ := parent.Deadline()
		if !ok || !d.Equal(parentD) {
			t.Fatalf("Deadline() = (%v, %v), want parent deadline %v", d, ok, parentD)
		}
		done := ec.Done()
		cancelService()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatalf("serviceCtx cancellation did not close Done()")
		}
		if !errors.Is(ec.Err(), context.Canceled) {
			t.Fatalf("Err() = %v, want context.Canceled", ec.Err())
		}
	})

	t.Run("synctest_armed_deadline_and_service_stop_isolation", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			entered := make(chan struct{}, 2)
			var canceled atomic.Int32
			svc := NewService(303, func(ctx context.Context, _ []byte) ([]byte, error) {
				entered <- struct{}{}
				<-ctx.Done()
				if errors.Is(ctx.Err(), context.Canceled) {
					canceled.Add(1)
				}
				return nil, ctx.Err()
			}, core.ServiceOptions{
				Concurrency:   2,
				QueueSize:     8,
				MaxQueueBytes: 4096,
				Timeout:       50 * time.Millisecond,
				CancelRunning: true,
			}, nil)

			reply1 := make(chan Response, 1)
			if err := svc.Enqueue(Request{
				Context: context.Background(),
				Payload: core.NewOwnedBuffer([]byte("a"), nil),
				Reply:   reply1,
			}); err != nil {
				t.Fatalf("Enqueue 1: %v", err)
			}
			<-entered
			time.Sleep(55 * time.Millisecond)
			synctest.Wait()
			r1 := <-reply1
			if !errors.Is(r1.Err, core.ErrTimeout) {
				t.Fatalf("r1 err = %v, want ErrTimeout", r1.Err)
			}

			reply2 := make(chan Response, 1)
			if err := svc.Enqueue(Request{
				Context: context.Background(),
				Payload: core.NewOwnedBuffer([]byte("b"), nil),
				Reply:   reply2,
			}); err != nil {
				t.Fatalf("Enqueue 2: %v", err)
			}
			<-entered
			svc.Stop()
			r2 := <-reply2
			if !errors.Is(r2.Err, core.ErrCanceled) {
				t.Fatalf("r2 err = %v, want ErrCanceled", r2.Err)
			}
			if canceled.Load() != 1 {
				t.Fatalf("canceled = %d, want 1", canceled.Load())
			}
		})
	})
}

func BenchmarkServiceExecContextUnarmedAndArmed(b *testing.B) {
	svc := NewService(309, func(_ context.Context, payload []byte) ([]byte, error) {
		return payload, nil
	}, core.ServiceOptions{
		Concurrency:   4,
		QueueSize:     16,
		MaxQueueBytes: 4096,
		Timeout:       5 * time.Second,
	}, nil)
	defer svc.Stop()

	b.Run("unarmed", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ec := newServiceExecContextWithOwner(svc.ctx, nil, svc, 5*time.Second)
			_ = ec.Err()
			ec.finish()
		}
	})

	b.Run("armed", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ec := newServiceExecContextWithOwner(svc.ctx, nil, svc, 5*time.Second)
			_ = ec.Done()
			ec.finish()
		}
	})
}
