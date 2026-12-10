package conn

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/rpc"
)

type contractQueueWatcher struct {
	calls atomic.Int32
	onHit func()
}

func (w *contractQueueWatcher) OnQueueContextCanceled() {
	w.calls.Add(1)
	if w.onHit != nil {
		w.onHit()
	}
}

func TestTrackInboundRequestBudgetLifecycleFailureModes(t *testing.T) {
	t.Run("deadline_expires_and_fires_queue_watcher_or_afterfunc", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := &Conn{ctx: parent}
			ctx, finisher, err := c.TrackInboundRequest(10, 50*time.Millisecond)
			if err != nil {
				t.Fatalf("TrackInboundRequest: %v", err)
			}
			defer finisher.Finish()
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("expected deadline on budgeted inbound context")
			}

			var fired atomic.Int32
			if owner, ok := ctx.(rpc.QueueCancellationOwner); ok {
				w := &contractQueueWatcher{onHit: func() {
					if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
						t.Errorf("watcher saw err=%v want DeadlineExceeded", ctx.Err())
					}
					fired.Add(1)
				}}
				if !owner.InstallQueueWatcher(w) {
					t.Fatal("InstallQueueWatcher returned false")
				}
			} else {
				stop := context.AfterFunc(ctx, func() { fired.Add(1) })
				defer stop()
			}

			time.Sleep(60 * time.Millisecond)
			synctest.Wait()
			if fired.Load() != 1 {
				t.Fatalf("fired=%d want 1", fired.Load())
			}
			if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
				t.Fatalf("Err()=%v want DeadlineExceeded", ctx.Err())
			}
			if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
				t.Fatalf("Cause()=%v want DeadlineExceeded", context.Cause(ctx))
			}
		})
	})

	t.Run("explicit_cancel_before_deadline_yields_canceled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := &Conn{ctx: parent}
			ctx, finisher, err := c.TrackInboundRequest(11, time.Second)
			if err != nil {
				t.Fatalf("TrackInboundRequest: %v", err)
			}
			var fired atomic.Int32
			if owner, ok := ctx.(rpc.QueueCancellationOwner); ok {
				w := &contractQueueWatcher{onHit: func() { fired.Add(1) }}
				if !owner.InstallQueueWatcher(w) {
					t.Fatal("InstallQueueWatcher failed")
				}
			} else {
				stop := context.AfterFunc(ctx, func() { fired.Add(1) })
				defer stop()
			}
			c.CancelInbound(11)
			synctest.Wait()
			if fired.Load() != 1 {
				t.Fatalf("fired=%d want 1", fired.Load())
			}
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("Err()=%v want Canceled", ctx.Err())
			}
			finisher.Finish()
			// Advancing past original deadline must not change err or re-fire.
			time.Sleep(2 * time.Second)
			synctest.Wait()
			if fired.Load() != 1 || !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("post-deadline state drifted: fired=%d err=%v", fired.Load(), ctx.Err())
			}
		})
	})

	t.Run("finish_before_deadline_detaches_cleanly", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			c := &Conn{ctx: parent}
			ctx, finisher, err := c.TrackInboundRequest(12, time.Second)
			if err != nil {
				t.Fatalf("TrackInboundRequest: %v", err)
			}
			if owner, ok := ctx.(rpc.QueueCancellationOwner); ok {
				w := &contractQueueWatcher{}
				if !owner.InstallQueueWatcher(w) {
					t.Fatal("InstallQueueWatcher failed")
				}
				if !owner.DetachQueueWatcher() {
					t.Fatal("DetachQueueWatcher should return true before finish")
				}
				finisher.Finish()
				time.Sleep(2 * time.Second)
				synctest.Wait()
				if w.calls.Load() != 0 {
					t.Fatalf("detached watcher fired %d times", w.calls.Load())
				}
			} else {
				finisher.Finish()
			}
			if len(c.inboundRequests) != 0 {
				t.Fatalf("retained %d requests after Finish", len(c.inboundRequests))
			}
		})
	})

	t.Run("duplicate_id_rejected_and_conn_close_cancels", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			parent, cancel := context.WithCancel(context.Background())
			c := &Conn{ctx: parent}
			ctx, finisher, err := c.TrackInboundRequest(13, time.Second)
			if err != nil {
				t.Fatalf("TrackInboundRequest: %v", err)
			}
			defer finisher.Finish()
			if _, _, err := c.TrackInboundRequest(13, time.Second); !errors.Is(err, core.ErrInvalidFrame) {
				t.Fatalf("expected ErrInvalidFrame on duplicate id, got %v", err)
			}
			done := ctx.Done()
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-done
			}()
			cancel()
			c.cancelInboundRequests()
			wg.Wait()
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("expected Canceled after conn close, got %v", ctx.Err())
			}
		})
	})
}
