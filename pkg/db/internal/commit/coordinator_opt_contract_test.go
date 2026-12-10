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

func TestCoordinatorStateConsolidationAndTimerReuseContract(t *testing.T) {
	db := openTestDB(t)
	c := commit.NewCoordinator(db, commit.Config{
		FlushWindow: 200 * time.Microsecond,
		QueueSize:   16,
		MaxRequests: 8,
	})
	defer c.Close()

	c.SetCommitFunc(func(batch *engine.Batch) error {
		return batch.Commit(false)
	})

	// Multiple waves verify collectBuf and flushTimer reuse without stale references.
	for wave := 0; wave < 5; wave++ {
		var wg sync.WaitGroup
		var finalized atomic.Int64
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func(w, idx int) {
				defer wg.Done()
				res := c.SubmitWithOutcome(context.Background(), commit.Request{
					Records: 1,
					Bytes:   16,
					Build: func(batch *engine.Batch) error {
						return batch.Set([]byte{byte(w), byte(idx)}, []byte("val"))
					},
					Finalize: func() {
						finalized.Add(1)
					},
				})
				if res.Err != nil || res.Outcome != commit.OutcomeCommitted {
					t.Errorf("wave %d item %d got (%v, %v), want committed", w, idx, res.Outcome, res.Err)
				}
			}(wave, i)
		}
		wg.Wait()
		if finalized.Load() != 6 {
			t.Fatalf("wave %d finalized = %d, want 6", wave, finalized.Load())
		}
	}

	// Pre-canceled context must fail before commit and run Finalize exactly once.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	var cancelFin atomic.Int32
	res := c.SubmitWithOutcome(canceledCtx, commit.Request{
		Build: func(batch *engine.Batch) error {
			return batch.Set([]byte("never"), []byte("1"))
		},
		Finalize: func() { cancelFin.Add(1) },
	})
	if !errors.Is(res.Err, context.Canceled) && res.Outcome != commit.OutcomeCommitted {
		t.Fatalf("canceled submit got (%v, %v)", res.Outcome, res.Err)
	}
	// If the select raced and admitted the request before observing cancellation,
	// Finalize runs when the coordinator completes it; Close() joins all admitted work.
	c.Close()
	if cancelFin.Load() != 1 {
		t.Fatalf("canceled Finalize count = %d, want 1", cancelFin.Load())
	}
}

func BenchmarkCoordinatorSubmitNoSyncFlushWindowZero(b *testing.B) {
	db, err := engine.Open(b.TempDir(), engine.Options{})
	if err != nil {
		b.Fatalf("engine.Open(): %v", err)
	}
	defer func() { _ = db.Close() }()

	c := commit.NewCoordinator(db, commit.Config{
		FlushWindow: 0,
		QueueSize:   16,
		MaxRequests: 8,
	})
	defer c.Close()
	c.SetCommitFunc(func(batch *engine.Batch) error {
		return batch.Commit(false)
	})

	key := []byte("bench-commit-key")
	val := []byte("bench-commit-val")
	req := commit.Request{
		Records: 1,
		Bytes:   len(key) + len(val),
		Build: func(batch *engine.Batch) error {
			return batch.Set(key, val)
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := c.Submit(context.Background(), req); err != nil {
			b.Fatalf("Submit(): %v", err)
		}
	}
}
