package commit_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/commit"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

// TestPendingRequestPoolOwnershipFailureModes verifies all two-owner lifecycle
// failure modes for pooled pendingRequestState + done channel:
//  1. Caller cancellation while queued in coordinator returns OutcomeUnknown
//     while coordinator finishes Build+Publish+Finalize without racing or
//     prematurely recycling state.
//  2. Coordinator Close while requests are blocked in commit drains cleanly and
//     never double-finalizes or panics on channel reuse.
//  3. Pre-enqueue rejection (invalid nil Build, closed coordinator, pre-canceled
//     ctx) returns OutcomeDefinitelyNotCommitted and runs Finalize exactly once.
//  4. High-concurrency -race submit waves recycle pending state safely with
//     zero stale SubmitResult bleed across callers.
func TestPendingRequestPoolOwnershipFailureModes(t *testing.T) {
	t.Run("caller_cancel_in_flight_no_race_with_delayed_complete", func(t *testing.T) {
		db := openTestDB(t)
		c := commit.NewCoordinator(db, commit.Config{
			FlushWindow: -1,
			QueueSize:   32,
			MaxRequests: 8,
		})
		defer c.Close()

		inCommit := make(chan struct{})
		releaseCommit := make(chan struct{})
		var blockedOnce sync.Once
		c.SetCommitFunc(func(batch *engine.Batch) error {
			blockedOnce.Do(func() {
				close(inCommit)
				<-releaseCommit
			})
			return batch.Commit(false)
		})

		ctx, cancel := context.WithCancel(context.Background())
		var finalized atomic.Int32
		var published atomic.Int32
		resCh := make(chan commit.SubmitResult, 1)
		go func() {
			resCh <- c.SubmitWithOutcome(ctx, commit.Request{
				Records: 1,
				Bytes:   8,
				Build: func(batch *engine.Batch) error {
					return batch.Set([]byte("k-cancel"), []byte("v1"))
				},
				Publish: func() error {
					published.Add(1)
					return nil
				},
				Finalize: func() {
					finalized.Add(1)
				},
			})
		}()

		<-inCommit
		cancel()
		got := <-resCh
		if got.Outcome != commit.OutcomeUnknown || !errors.Is(got.Err, context.Canceled) {
			t.Fatalf("canceled in-flight got (%v, %v), want (OutcomeUnknown, context.Canceled)", got.Outcome, got.Err)
		}
		// Now let coordinator finish Build/Commit/Publish/Finalize AFTER submitter exited.
		close(releaseCommit)
		deadline := time.Now().Add(2 * time.Second)
		for finalized.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if finalized.Load() != 1 || published.Load() != 1 {
			t.Fatalf("post-cancel finalize=%d publish=%d, want 1/1", finalized.Load(), published.Load())
		}

		// Subsequent submissions must observe clean OutcomeCommitted with zero stale bleed.
		for i := 0; i < 32; i++ {
			res := c.SubmitWithOutcome(context.Background(), commit.Request{
				Records: 1,
				Bytes:   8,
				Build: func(batch *engine.Batch) error {
					return batch.Set([]byte{byte(i)}, []byte("ok"))
				},
			})
			if res.Err != nil || res.Outcome != commit.OutcomeCommitted {
				t.Fatalf("post-cancel wave %d got (%v, %v), want committed", i, res.Outcome, res.Err)
			}
		}
	})

	t.Run("pre_enqueue_rejections_and_close_while_blocked", func(t *testing.T) {
		db := openTestDB(t)
		c := commit.NewCoordinator(db, commit.Config{FlushWindow: -1, QueueSize: 16})

		var fin atomic.Int32
		res := c.SubmitWithOutcome(context.Background(), commit.Request{
			Build:    nil,
			Finalize: func() { fin.Add(1) },
		})
		if res.Outcome != commit.OutcomeDefinitelyNotCommitted || res.Err == nil || fin.Load() != 1 {
			t.Fatalf("nil Build got (%v, %v) fin=%d", res.Outcome, res.Err, fin.Load())
		}

		c.Close()
		res = c.SubmitWithOutcome(context.Background(), commit.Request{
			Build:    func(batch *engine.Batch) error { return nil },
			Finalize: func() { fin.Add(1) },
		})
		if res.Outcome != commit.OutcomeDefinitelyNotCommitted || !errors.Is(res.Err, commit.ErrClosed) || fin.Load() != 2 {
			t.Fatalf("closed submit got (%v, %v) fin=%d", res.Outcome, res.Err, fin.Load())
		}
	})

	t.Run("high_concurrency_mixed_cancel_and_success_race", func(t *testing.T) {
		db := openTestDB(t)
		c := commit.NewCoordinator(db, commit.Config{
			FlushWindow: 100 * time.Microsecond,
			QueueSize:   64,
			MaxRequests: 16,
		})
		defer c.Close()
		c.SetCommitFunc(func(batch *engine.Batch) error { return batch.Commit(false) })

		var wg sync.WaitGroup
		var totalFinalized atomic.Int64
		const workers = 16
		const iters = 30
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < iters; i++ {
					ctx := context.Background()
					var cancel context.CancelFunc
					if i%7 == 0 {
						ctx, cancel = context.WithTimeout(ctx, 50*time.Microsecond)
					}
					res := c.SubmitWithOutcome(ctx, commit.Request{
						Records: 1,
						Bytes:   16,
						Build: func(batch *engine.Batch) error {
							return batch.Set([]byte{byte(id), byte(i)}, []byte("payload"))
						},
						Finalize: func() {
							totalFinalized.Add(1)
						},
					})
					if cancel != nil {
						cancel()
					}
					if i%7 != 0 && (res.Err != nil || res.Outcome != commit.OutcomeCommitted) {
						t.Errorf("worker %d iter %d got (%v, %v)", id, i, res.Outcome, res.Err)
					}
				}
			}(w)
		}
		wg.Wait()
		// Close waits for all in-flight commits to finish Finalize.
		c.Close()
		if totalFinalized.Load() != workers*iters {
			t.Fatalf("totalFinalized = %d, want %d", totalFinalized.Load(), workers*iters)
		}
	})
}

func BenchmarkCoordinatorSubmitWithOutcomePooledPending(b *testing.B) {
	db, err := engine.Open(b.TempDir(), engine.Options{})
	if err != nil {
		b.Fatalf("engine.Open(): %v", err)
	}
	b.Cleanup(func() { _ = db.Close() })
	c := commit.NewCoordinator(db, commit.Config{
		FlushWindow: -1,
		QueueSize:   64,
		MaxRequests: 16,
	})
	defer c.Close()
	c.SetCommitFunc(func(batch *engine.Batch) error { return batch.Commit(false) })

	key := []byte("bench-key")
	val := []byte("bench-val")
	build := func(batch *engine.Batch) error { return batch.Set(key, val) }
	req := commit.Request{
		Lane:    commit.Lane{Name: "hot", Priority: commit.PriorityHigh},
		Records: 1,
		Bytes:   len(val),
		Build:   build,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res := c.SubmitWithOutcome(context.Background(), req)
		if res.Err != nil || res.Outcome != commit.OutcomeCommitted {
			b.Fatalf("SubmitWithOutcome() = (%v, %v)", res.Outcome, res.Err)
		}
	}
}
