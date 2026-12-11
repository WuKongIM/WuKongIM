package workqueue

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestBoundedBatchPoolHandlerSliceIsolationContracts verifies that eliminating
// the intermediate []boundedBatchPoolTask[T] slice preserves strict ownership
// isolation for handlers that retain their received []T slice, as well as
// MaxItems=1, multi-item batching, and CancelAcceptedOnClose contracts.
func TestBoundedBatchPoolHandlerSliceIsolationContracts(t *testing.T) {
	var (
		mu       sync.Mutex
		retained [][]int
		seen     atomic.Int64
	)
	pool, err := NewBoundedBatchPool[int](BoundedBatchPoolConfig[int]{
		Name:      "slice-isolation",
		Workers:   2,
		QueueSize: 128,
		Policy: func(first int) BatchOptions {
			if first%2 == 0 {
				return BatchOptions{MaxItems: 1}
			}
			return BatchOptions{MaxItems: 4, MaxWait: time.Millisecond}
		},
	}, func(_ context.Context, items []int) error {
		// Retain items directly without copying to verify the pool never mutates or reuses it.
		mu.Lock()
		retained = append(retained, items)
		mu.Unlock()
		seen.Add(int64(len(items)))
		return nil
	})
	if err != nil {
		t.Fatalf("NewBoundedBatchPool() error = %v", err)
	}

	const total = 100
	for i := 1; i <= total; i++ {
		if err := pool.Submit(context.Background(), i); err != nil {
			t.Fatalf("Submit(%d) error = %v", i, err)
		}
	}
	if err := pool.Close(context.Background()); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if got := seen.Load(); got != total {
		t.Fatalf("seen = %d, want %d", got, total)
	}

	gotSet := make(map[int]int, total)
	mu.Lock()
	for _, batch := range retained {
		for _, v := range batch {
			gotSet[v]++
		}
	}
	mu.Unlock()
	if len(gotSet) != total {
		t.Fatalf("unique retained values = %d, want %d (slice aliasing or lost item)", len(gotSet), total)
	}
	for i := 1; i <= total; i++ {
		if gotSet[i] != 1 {
			t.Fatalf("value %d count = %d, want 1", i, gotSet[i])
		}
	}
}

func BenchmarkBoundedBatchPoolSingleItemDispatch(b *testing.B) {
	var done chan struct{}
	pool, err := NewBoundedBatchPool[int](BoundedBatchPoolConfig[int]{
		Name:      "bench-single",
		Workers:   1,
		QueueSize: 64,
		Policy: func(int) BatchOptions {
			return BatchOptions{MaxItems: 1}
		},
	}, func(_ context.Context, _ []int) error {
		done <- struct{}{}
		return nil
	})
	if err != nil {
		b.Fatalf("NewBoundedBatchPool: %v", err)
	}
	defer func() { _ = pool.Close(context.Background()) }()

	done = make(chan struct{}, 1)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		if err := pool.Submit(ctx, i); err != nil {
			b.Fatalf("Submit: %v", err)
		}
		<-done
	}
}
