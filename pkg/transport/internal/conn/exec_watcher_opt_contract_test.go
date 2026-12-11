package conn

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/rpc"
)

type noopConnResponder struct{}

func (noopConnResponder) RespondBorrowed(rpc.Response) {}

func TestBudgetedInboundContextWithServiceExecDoneFailureModes(t *testing.T) {
	t.Run("budget_expiry_cancels_running_handler_observing_done", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := &Conn{ctx: parent}

			entered := make(chan struct{})
			svc := rpc.NewService(220, func(ctx context.Context, _ []byte) ([]byte, error) {
				done := ctx.Done()
				close(entered)
				<-done
				return nil, ctx.Err()
			}, core.ServiceOptions{
				Concurrency:   2,
				QueueSize:     8,
				MaxQueueBytes: 4096,
				Timeout:       5 * time.Second,
				CancelRunning: true,
			}, nil)
			defer svc.Stop()

			// Run fast requests first so timer reuse is exercised inside the bubble.
			for id := uint64(1); id <= 4; id++ {
				ctx, finisher, err := c.TrackInboundRequest(id, 50*time.Millisecond)
				if err != nil {
					t.Fatalf("TrackInboundRequest(%d): %v", id, err)
				}
				finisher.Finish()
				if !errors.Is(ctx.Err(), context.Canceled) {
					t.Fatalf("finished ctx(%d) err = %v", id, ctx.Err())
				}
			}

			reqCtx, finisher, err := c.TrackInboundRequest(100, 30*time.Millisecond)
			if err != nil {
				t.Fatalf("TrackInboundRequest(100): %v", err)
			}
			replyCh := make(chan rpc.Response, 1)
			if err := svc.Enqueue(rpc.Request{
				Context:  reqCtx,
				Finisher: finisher,
				Payload:  core.NewOwnedBuffer([]byte("x"), nil),
				Reply:    replyCh,
			}); err != nil {
				finisher.Finish()
				t.Fatalf("Enqueue: %v", err)
			}
			<-entered
			time.Sleep(25 * time.Millisecond)
			synctest.Wait()
			select {
			case resp := <-replyCh:
				t.Fatalf("expired too early: %+v", resp)
			default:
			}
			time.Sleep(10 * time.Millisecond)
			synctest.Wait()
			resp := <-replyCh
			if !errors.Is(resp.Err, core.ErrTimeout) {
				t.Fatalf("budget expiry resp err = %v, want ErrTimeout", resp.Err)
			}
		})
	})

	t.Run("explicit_cancel_and_conn_close_cancel_running_handler_observing_done", func(t *testing.T) {
		for _, mode := range []string{"explicit_cancel", "conn_close"} {
			t.Run(mode, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					parent, cancel := context.WithCancel(context.Background())
					defer cancel()
					c := &Conn{ctx: parent}

					entered := make(chan struct{})
					svc := rpc.NewService(221, func(ctx context.Context, _ []byte) ([]byte, error) {
						done := ctx.Done()
						close(entered)
						<-done
						return nil, ctx.Err()
					}, core.ServiceOptions{
						Concurrency:   2,
						QueueSize:     8,
						MaxQueueBytes: 4096,
						Timeout:       time.Hour,
						CancelRunning: true,
					}, nil)
					defer svc.Stop()

					reqCtx, finisher, err := c.TrackInboundRequest(200, time.Hour)
					if err != nil {
						t.Fatalf("TrackInboundRequest: %v", err)
					}
					replyCh := make(chan rpc.Response, 1)
					if err := svc.Enqueue(rpc.Request{
						Context:  reqCtx,
						Finisher: finisher,
						Payload:  core.NewOwnedBuffer([]byte("x"), nil),
						Reply:    replyCh,
					}); err != nil {
						finisher.Finish()
						t.Fatalf("Enqueue: %v", err)
					}
					<-entered
					if mode == "explicit_cancel" {
						c.CancelInbound(200)
					} else {
						cancel()
						c.cancelInboundRequests()
					}
					synctest.Wait()
					resp := <-replyCh
					if !errors.Is(resp.Err, core.ErrCanceled) {
						t.Fatalf("%s resp err = %v, want ErrCanceled", mode, resp.Err)
					}
				})
			})
		}
	})

	t.Run("unbudgeted_inbound_context_cancels_running_handler_observing_done", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := &Conn{ctx: parent}

			entered := make(chan struct{})
			svc := rpc.NewService(222, func(ctx context.Context, _ []byte) ([]byte, error) {
				done := ctx.Done()
				close(entered)
				<-done
				return nil, ctx.Err()
			}, core.ServiceOptions{
				Concurrency:   2,
				QueueSize:     8,
				MaxQueueBytes: 4096,
				Timeout:       time.Hour,
				CancelRunning: true,
			}, nil)
			defer svc.Stop()

			reqCtx, finisher, err := c.TrackInboundRequest(201, 0)
			if err != nil {
				t.Fatalf("TrackInboundRequest: %v", err)
			}
			replyCh := make(chan rpc.Response, 1)
			if err := svc.Enqueue(rpc.Request{
				Context:  reqCtx,
				Finisher: finisher,
				Payload:  core.NewOwnedBuffer([]byte("x"), nil),
				Reply:    replyCh,
			}); err != nil {
				finisher.Finish()
				t.Fatalf("Enqueue: %v", err)
			}
			<-entered
			c.CancelInbound(201)
			synctest.Wait()
			resp := <-replyCh
			if !errors.Is(resp.Err, core.ErrCanceled) {
				t.Fatalf("unbudgeted cancel err = %v, want ErrCanceled", resp.Err)
			}
		})
	})

	t.Run("concurrent_done_cancel_and_finish_no_deadlock_or_race", func(t *testing.T) {
		parent, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := &Conn{ctx: parent}

		svc := rpc.NewService(223, func(ctx context.Context, _ []byte) ([]byte, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}
			return []byte("ok"), nil
		}, core.ServiceOptions{
			Concurrency:   4,
			QueueSize:     64,
			MaxQueueBytes: 1 << 20,
			Timeout:       5 * time.Second,
			CancelRunning: true,
		}, nil)
		defer svc.Stop()

		var wg sync.WaitGroup
		for i := uint64(1); i <= 64; i++ {
			id := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				reqCtx, finisher, err := c.TrackInboundRequest(id, 5*time.Second)
				if err != nil {
					t.Errorf("TrackInboundRequest(%d): %v", id, err)
					return
				}
				replyCh := make(chan rpc.Response, 1)
				if err := svc.Enqueue(rpc.Request{
					Context:  reqCtx,
					Finisher: finisher,
					Payload:  core.NewOwnedBuffer([]byte("x"), nil),
					Reply:    replyCh,
				}); err != nil {
					finisher.Finish()
					t.Errorf("Enqueue(%d): %v", id, err)
					return
				}
				if id%4 == 0 {
					c.CancelInbound(id)
				}
				<-replyCh
			}()
		}
		wg.Wait()
	})
}

func BenchmarkTrackInboundRequestBudgetWithServiceDone(b *testing.B) {
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &Conn{ctx: parent}

	svc := rpc.NewService(224, func(ctx context.Context, payload []byte) ([]byte, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		return payload, nil
	}, core.ServiceOptions{
		Concurrency:   1,
		QueueSize:     8,
		MaxQueueBytes: 1 << 20,
		Timeout:       30 * time.Second,
		CancelRunning: true,
	}, nil)
	defer svc.Stop()

	doneCh := make(chan rpc.Response, 1)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reqCtx, finisher, err := c.TrackInboundRequest(uint64(i+1), 5*time.Second)
		if err != nil {
			b.Fatalf("TrackInboundRequest: %v", err)
		}
		if err := svc.Enqueue(rpc.Request{
			Context:  reqCtx,
			Finisher: finisher,
			Payload:  core.NewOwnedBuffer([]byte("x"), nil),
			Reply:    doneCh,
		}); err != nil {
			finisher.Finish()
			b.Fatalf("Enqueue: %v", err)
		}
		resp := <-doneCh
		if resp.Err != nil {
			b.Fatalf("resp.Err = %v", resp.Err)
		}
	}
}
