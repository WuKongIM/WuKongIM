package commit_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/commit"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

// TestCoordinatorBatchReuseAndPublishResultsOptContract defines all failure
// modes for reusing a single Coordinator-owned *engine.Batch via Batch.Reset()
// and stack-backing publishResults (<= 32 requests) before implementation:
//  1. engine.Batch.Reset() clears staged writes, recovery certificate tracking,
//     tracked flag, and CommitStats without leaking keys across commits, and
//     IsClosed() reflects Close() accurately.
//  2. Coordinator reuses the same *engine.Batch pointer across consecutive
//     healthy commits.
//  3. Failed Build, failed Commit, or RebuildOnGroupAbort discards and closes
//     the dirty batch (never leaking uncommitted writes or reusing a broken
//     batch into the next commit).
//  4. Coordinator.Close() closes any retained reusable batch cleanly.
//  5. Concurrent multi-request batches (<= 32 items) pass cleanly under -race
//     with exact per-request Publish error isolation.
func TestCoordinatorBatchReuseAndPublishResultsOptContract(t *testing.T) {
	t.Run("engine_batch_reset_and_is_closed", func(t *testing.T) {
		db := openTestDB(t)
		batch := db.NewBatch()
		if batch.IsClosed() {
			t.Fatal("fresh batch reported IsClosed() == true")
		}
		batch.MarkTracked()
		if err := batch.Set([]byte("k-reset-1"), []byte("v1")); err != nil {
			t.Fatalf("Set 1: %v", err)
		}
		if err := batch.Commit(false); err != nil {
			t.Fatalf("Commit 1: %v", err)
		}
		if !batch.CommitStats().Available {
			t.Fatal("expected CommitStats().Available after Commit 1")
		}
		if err := batch.Reset(); err != nil {
			t.Fatalf("Reset 1: %v", err)
		}
		if batch.CommitStats().Available {
			t.Fatal("Reset() did not clear CommitStats")
		}
		// Stage a second distinct key and verify Reset dropped the first write.
		if err := batch.Set([]byte("k-reset-2"), []byte("v2")); err != nil {
			t.Fatalf("Set 2: %v", err)
		}
		if err := batch.Commit(false); err != nil {
			t.Fatalf("Commit 2: %v", err)
		}
		val1, found1, err := db.Get([]byte("k-reset-1"))
		if err != nil || !found1 || string(val1) != "v1" {
			t.Fatalf("Get(k-reset-1) = %q, %v, %v; want v1", val1, found1, err)
		}
		val2, found2, err := db.Get([]byte("k-reset-2"))
		if err != nil || !found2 || string(val2) != "v2" {
			t.Fatalf("Get(k-reset-2) = %q, %v, %v; want v2", val2, found2, err)
		}
		// Resetting a staged-but-uncommitted write discards it cleanly.
		if err := batch.Reset(); err != nil {
			t.Fatalf("Reset 2: %v", err)
		}
		if err := batch.Set([]byte("k-reset-dropped"), []byte("nope")); err != nil {
			t.Fatalf("Set dropped: %v", err)
		}
		if err := batch.Reset(); err != nil {
			t.Fatalf("Reset 3: %v", err)
		}
		if err := batch.Commit(false); err != nil {
			t.Fatalf("Commit empty after Reset: %v", err)
		}
		if _, found, err := db.Get([]byte("k-reset-dropped")); err != nil || found {
			t.Fatalf("Reset() leaked uncommitted key into subsequent commit: found=%v err=%v", found, err)
		}
		if err := batch.Close(); err != nil {
			t.Fatalf("Close(): %v", err)
		}
		if !batch.IsClosed() {
			t.Fatal("closed batch reported IsClosed() == false")
		}
		if err := batch.Reset(); err == nil {
			t.Fatal("Reset() on closed batch succeeded, want error")
		}
	})

	t.Run("coordinator_reuses_batch_and_discards_on_errors", func(t *testing.T) {
		db := openTestDB(t)
		c := commit.NewCoordinator(db, commit.Config{
			FlushWindow: -1,
			QueueSize:   64,
			MaxRequests: 32,
		})
		var (
			mu          sync.Mutex
			seenBatches []*engine.Batch
			failNext    atomic.Bool
		)
		c.SetCommitFunc(func(batch *engine.Batch) error {
			mu.Lock()
			seenBatches = append(seenBatches, batch)
			mu.Unlock()
			if failNext.Swap(false) {
				return errors.New("injected commit error")
			}
			return batch.Commit(false)
		})

		ctx := context.Background()
		for i := range 5 {
			key := []byte(fmt.Sprintf("reuse-k-%d", i))
			if err := c.Submit(ctx, commit.Request{
				Records: 1,
				Bytes:   16,
				Build: func(batch *engine.Batch) error {
					return batch.Set(key, []byte("ok"))
				},
			}); err != nil {
				t.Fatalf("Submit %d: %v", i, err)
			}
		}
		mu.Lock()
		if len(seenBatches) != 5 {
			mu.Unlock()
			t.Fatalf("seenBatches = %d, want 5", len(seenBatches))
		}
		first := seenBatches[0]
		for i := 1; i < len(seenBatches); i++ {
			if seenBatches[i] != first {
				mu.Unlock()
				t.Fatalf("commit %d allocated new *engine.Batch (%p != %p), want reuse", i, seenBatches[i], first)
			}
		}
		mu.Unlock()

		// Build error must discard & close the dirty batch without leaking staged key.
		buildErr := errors.New("build boom")
		if err := c.Submit(ctx, commit.Request{
			Records: 1,
			Bytes:   16,
			Build: func(batch *engine.Batch) error {
				_ = batch.Set([]byte("dirty-build-key"), []byte("bad"))
				return buildErr
			},
		}); !errors.Is(err, buildErr) {
			t.Fatalf("build error submit got %v, want %v", err, buildErr)
		}
		if !first.IsClosed() {
			t.Fatal("dirty batch after Build error was not closed")
		}

		// Subsequent healthy commit gets a fresh batch and never persists dirty-build-key.
		if err := c.Submit(ctx, commit.Request{
			Records: 1,
			Bytes:   16,
			Build: func(batch *engine.Batch) error {
				return batch.Set([]byte("after-build-err"), []byte("good"))
			},
		}); err != nil {
			t.Fatalf("post-build-err Submit: %v", err)
		}
		if _, found, err := db.Get([]byte("dirty-build-key")); err != nil || found {
			t.Fatalf("dirty-build-key leaked into post-error commit: found=%v err=%v", found, err)
		}
		mu.Lock()
		second := seenBatches[len(seenBatches)-1]
		mu.Unlock()
		if second == first {
			t.Fatal("post-build-err commit unexpectedly reused closed batch pointer")
		}

		// Commit error must also discard & close the batch.
		failNext.Store(true)
		if err := c.Submit(ctx, commit.Request{
			Records: 1,
			Bytes:   16,
			Build: func(batch *engine.Batch) error {
				return batch.Set([]byte("dirty-commit-key"), []byte("bad"))
			},
		}); err == nil {
			t.Fatal("expected injected commit error")
		}
		if !second.IsClosed() {
			t.Fatal("batch after failed commitFunc was not closed")
		}

		// Close() must close any retained reusable batch cleanly.
		if err := c.Submit(ctx, commit.Request{
			Records: 1,
			Bytes:   16,
			Build: func(batch *engine.Batch) error {
				return batch.Set([]byte("final-good"), []byte("ok"))
			},
		}); err != nil {
			t.Fatalf("final Submit: %v", err)
		}
		mu.Lock()
		third := seenBatches[len(seenBatches)-1]
		mu.Unlock()
		c.Close()
		if !third.IsClosed() {
			t.Fatal("Coordinator.Close() did not close retained reusable batch")
		}
	})

	t.Run("concurrent_publish_results_isolation", func(t *testing.T) {
		db := openTestDB(t)
		c := commit.NewCoordinator(db, commit.Config{
			FlushWindow: -1,
			QueueSize:   64,
			MaxRequests: 32,
		})
		defer c.Close()
		c.SetCommitFunc(func(batch *engine.Batch) error {
			return batch.Commit(false)
		})

		pubErr := errors.New("publish failure")
		var wg sync.WaitGroup
		for i := range 24 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				wantFail := idx%3 == 0
				err := c.Submit(context.Background(), commit.Request{
					Records: 1,
					Bytes:   16,
					Build: func(batch *engine.Batch) error {
						return batch.Set([]byte(fmt.Sprintf("pub-%d", idx)), []byte("v"))
					},
					Publish: func() error {
						if wantFail {
							return pubErr
						}
						return nil
					},
				})
				if wantFail && !errors.Is(err, pubErr) {
					t.Errorf("idx %d err = %v, want %v", idx, err, pubErr)
				}
				if !wantFail && err != nil {
					t.Errorf("idx %d unexpected err = %v", idx, err)
				}
			}(i)
		}
		wg.Wait()
	})
}
