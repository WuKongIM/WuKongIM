package workqueue

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestBoundedPoolOverloadRetryTimerReuseContract(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var count atomic.Int64
	var doneWG sync.WaitGroup
	const total = 12
	doneWG.Add(total)

	pool, err := NewBoundedPool[int](BoundedPoolConfig{
		Name:      "retry-timer-contract",
		Workers:   1,
		QueueSize: total,
	}, func(_ context.Context, item int) error {
		if item == 0 {
			started <- struct{}{}
			<-release
		}
		count.Add(1)
		doneWG.Done()
		return nil
	})
	if err != nil {
		t.Fatalf("NewBoundedPool() error = %v", err)
	}
	defer func() { _ = pool.Close(context.Background()) }()

	for i := 0; i < total; i++ {
		if err := pool.Submit(context.Background(), i); err != nil {
			t.Fatalf("Submit(%d) error = %v", i, err)
		}
	}
	<-started
	// Allow dispatch to spin on ErrPoolOverload several times with the single worker occupied.
	time.Sleep(2 * time.Millisecond)
	close(release)

	doneCh := make(chan struct{})
	go func() {
		doneWG.Wait()
		close(doneCh)
	}()
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for pool items: completed=%d/%d", count.Load(), total)
	}
	if pool.QueueDepth() != 0 {
		t.Fatalf("QueueDepth() = %d, want 0", pool.QueueDepth())
	}
}

func TestBoundedBatchPoolTimerReuseWaitAndRetryContract(t *testing.T) {
	var (
		mu      sync.Mutex
		batches [][]int
		doneWG  sync.WaitGroup
	)
	const total = 8
	doneWG.Add(total)

	blockFirst := make(chan struct{})
	firstEntered := make(chan struct{}, 1)
	pool, err := NewBoundedBatchPool[int](BoundedBatchPoolConfig[int]{
		Name:      "batch-timer-contract",
		Workers:   1,
		QueueSize: total,
		Policy: func(int) BatchOptions {
			return BatchOptions{MaxItems: 4, MaxWait: 2 * time.Millisecond}
		},
	}, func(_ context.Context, items []int) error {
		mu.Lock()
		first := len(batches) == 0
		cp := append([]int(nil), items...)
		batches = append(batches, cp)
		mu.Unlock()
		if first {
			firstEntered <- struct{}{}
			<-blockFirst
		}
		for range items {
			doneWG.Done()
		}
		return nil
	})
	if err != nil {
		t.Fatalf("NewBoundedBatchPool() error = %v", err)
	}
	defer func() { _ = pool.Close(context.Background()) }()

	// First single item exercises MaxWait timer expiry before execution.
	if err := pool.Submit(context.Background(), 1); err != nil {
		t.Fatalf("Submit(1) error = %v", err)
	}
	<-firstEntered

	// Remaining items trigger overload retryTimer while worker 1 is blocked.
	for i := 2; i <= total; i++ {
		if err := pool.Submit(context.Background(), i); err != nil {
			t.Fatalf("Submit(%d) error = %v", i, err)
		}
	}
	time.Sleep(3 * time.Millisecond)
	close(blockFirst)

	doneCh := make(chan struct{})
	go func() {
		doneWG.Wait()
		close(doneCh)
	}()
	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for BoundedBatchPool items")
	}
	if pool.QueueDepth() != 0 {
		t.Fatalf("QueueDepth() = %d, want 0", pool.QueueDepth())
	}
}
