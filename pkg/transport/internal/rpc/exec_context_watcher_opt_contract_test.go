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

func TestServiceExecContextLifecycleAndTimerReuseFailureModes(t *testing.T) {
	t.Run("repeated_service_timeouts_and_early_completions_no_aba_expiry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var blockNext atomic.Bool
			svc := NewService(201, func(ctx context.Context, _ []byte) ([]byte, error) {
				done := ctx.Done()
				if blockNext.Load() {
					select {
					case <-done:
						return nil, ctx.Err()
					case <-time.After(2 * time.Second):
						return nil, errors.New("handler did not observe timeout")
					}
				}
				return []byte("ok"), nil
			}, core.ServiceOptions{
				Concurrency:   2,
				QueueSize:     8,
				MaxQueueBytes: 4096,
				Timeout:       40 * time.Millisecond,
				CancelRunning: false,
			}, nil)
			defer svc.Stop()

			// Run several fast requests that call Done() and finish before timeout,
			// exercising timer stop and reuse without leaking premature expiry.
			for i := 0; i < 8; i++ {
				replyCh := make(chan Response, 1)
				if err := svc.Enqueue(Request{
					Context: context.Background(),
					Payload: core.NewOwnedBuffer([]byte("fast"), nil),
					Reply:   replyCh,
				}); err != nil {
					t.Fatalf("fast Enqueue(%d) error = %v", i, err)
				}
				resp := <-replyCh
				if resp.Err != nil || string(resp.Payload) != "ok" {
					t.Fatalf("fast resp(%d) = (%q, %v), want (ok, nil)", i, resp.Payload, resp.Err)
				}
			}

			// Now block a request and verify its 40ms timeout fires accurately.
			blockNext.Store(true)
			started := time.Now()
			replyCh := make(chan Response, 1)
			if err := svc.Enqueue(Request{
				Context: context.Background(),
				Payload: core.NewOwnedBuffer([]byte("slow"), nil),
				Reply:   replyCh,
			}); err != nil {
				t.Fatalf("slow Enqueue error = %v", err)
			}
			time.Sleep(35 * time.Millisecond)
			synctest.Wait()
			select {
			case resp := <-replyCh:
				t.Fatalf("expired prematurely at %v: %+v", time.Since(started), resp)
			default:
			}
			time.Sleep(10 * time.Millisecond)
			synctest.Wait()
			resp := <-replyCh
			if !errors.Is(resp.Err, core.ErrTimeout) {
				t.Fatalf("slow resp err = %v, want ErrTimeout", resp.Err)
			}
		})
	})

	t.Run("stop_cancels_multiple_armed_handlers_both_cancel_modes", func(t *testing.T) {
		for _, cancelRunning := range []bool{false, true} {
			name := "detached"
			if cancelRunning {
				name = "cancel_running"
			}
			t.Run(name, func(t *testing.T) {
				entered := make(chan struct{}, 2)
				svc := NewService(202, func(ctx context.Context, _ []byte) ([]byte, error) {
					done := ctx.Done()
					entered <- struct{}{}
					<-done
					return nil, ctx.Err()
				}, core.ServiceOptions{
					Concurrency:   2,
					QueueSize:     4,
					MaxQueueBytes: 4096,
					Timeout:       time.Hour,
					CancelRunning: cancelRunning,
				}, nil)

				replies := make([]chan Response, 2)
				for i := range replies {
					replies[i] = make(chan Response, 1)
					parent, cancel := context.WithTimeout(context.Background(), time.Hour)
					defer cancel()
					if err := svc.Enqueue(Request{
						Context: parent,
						Payload: core.NewOwnedBuffer([]byte("x"), nil),
						Reply:   replies[i],
					}); err != nil {
						t.Fatalf("Enqueue(%d) error = %v", i, err)
					}
				}
				<-entered
				<-entered
				svc.Stop()
				for i, ch := range replies {
					resp := <-ch
					if !errors.Is(resp.Err, core.ErrCanceled) {
						t.Fatalf("reply[%d] err = %v, want ErrCanceled", i, resp.Err)
					}
				}
			})
		}
	})

	t.Run("concurrent_done_and_finish_race_safety", func(t *testing.T) {
		svc := NewService(203, func(ctx context.Context, _ []byte) ([]byte, error) {
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				_ = ctx.Done()
			}()
			go func() {
				defer wg.Done()
				_ = ctx.Err()
			}()
			wg.Wait()
			return []byte("ok"), nil
		}, core.ServiceOptions{
			Concurrency:   4,
			QueueSize:     128,
			MaxQueueBytes: 1 << 20,
			Timeout:       5 * time.Second,
			CancelRunning: true,
		}, nil)
		defer svc.Stop()

		var wg sync.WaitGroup
		for i := 0; i < 64; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				parent, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				replyCh := make(chan Response, 1)
				if err := svc.Enqueue(Request{
					Context: parent,
					Payload: core.NewOwnedBuffer([]byte("x"), nil),
					Reply:   replyCh,
				}); err != nil {
					t.Errorf("Enqueue error = %v", err)
					return
				}
				resp := <-replyCh
				if resp.Err != nil {
					t.Errorf("resp err = %v", resp.Err)
				}
			}()
		}
		wg.Wait()
	})
}

func BenchmarkServiceHandleWithDoneDetachedTimeout(b *testing.B) {
	svc := NewService(210, func(ctx context.Context, payload []byte) ([]byte, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		return payload, nil
	}, core.ServiceOptions{
		Concurrency:   4,
		QueueSize:     8,
		MaxQueueBytes: 4096,
		Timeout:       30 * time.Second,
		CancelRunning: false,
	}, nil)
	defer svc.Stop()

	payload := []byte("hello")
	req := Request{
		Context:   svc.ctx,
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
