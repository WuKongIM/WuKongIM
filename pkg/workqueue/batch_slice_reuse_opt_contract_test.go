package workqueue

import (
	"context"
	"sync"
	"testing"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

func TestBoundedBatchPoolReuseBatchSliceFailureModes(t *testing.T) {
	t.Run("default false preserves handler-retained slices without clearing", func(t *testing.T) {
		var mu sync.Mutex
		var retained [][]*int
		done := make(chan struct{}, 4)

		pool, err := NewBoundedBatchPool[*int](BoundedBatchPoolConfig[*int]{
			Name:      "no_reuse",
			Workers:   1,
			QueueSize: 8,
			Policy:    func(*int) BatchOptions { return BatchOptions{MaxItems: 1} },
		}, func(_ context.Context, items []*int) error {
			mu.Lock()
			retained = append(retained, items)
			mu.Unlock()
			done <- struct{}{}
			return nil
		})
		if err != nil {
			t.Fatalf("NewBoundedBatchPool() error = %v", err)
		}
		defer func() { _ = pool.Close(context.Background()) }()

		vals := [3]int{11, 22, 33}
		for i := range vals {
			v := vals[i]
			if err := pool.Submit(context.Background(), &v); err != nil {
				t.Fatalf("Submit(%d) error = %v", i, err)
			}
			<-done
		}

		mu.Lock()
		defer mu.Unlock()
		if len(retained) != 3 {
			t.Fatalf("retained len = %d, want 3", len(retained))
		}
		for i, want := range vals {
			if len(retained[i]) != 1 || retained[i][0] == nil || *retained[i][0] != want {
				t.Fatalf("retained[%d] = %+v, want *%d", i, retained[i], want)
			}
		}
	})

	t.Run("ReuseBatchSlice true clears element references on normal return and panic", func(t *testing.T) {
		done := make(chan struct{}, 4)
		panicOnce := true
		reg := goruntimeregistry.New()

		pool, err := NewBoundedBatchPool[*int](BoundedBatchPoolConfig[*int]{
			Name:            "reuse_clear_panic",
			Goroutines:      reg,
			Task:            goruntimeregistry.TaskWebhookNotify,
			Workers:         1,
			QueueSize:       8,
			ReuseBatchSlice: true,
			Policy:          func(*int) BatchOptions { return BatchOptions{MaxItems: 4} },
		}, func(_ context.Context, items []*int) error {
			defer func() { done <- struct{}{} }()
			if panicOnce {
				panicOnce = false
				panic("boom")
			}
			return nil
		})
		if err != nil {
			t.Fatalf("NewBoundedBatchPool() error = %v", err)
		}
		defer func() { _ = pool.Close(context.Background()) }()

		v1 := 101
		if err := pool.Submit(context.Background(), &v1); err != nil {
			t.Fatalf("Submit(panic) error = %v", err)
		}
		<-done

		v2 := 202
		if err := pool.Submit(context.Background(), &v2); err != nil {
			t.Fatalf("Submit(normal) error = %v", err)
		}
		<-done

		// Wait briefly for runBatch defer releaseBatchSlice to complete.
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			pool.batchSliceMu.Lock()
			n := len(pool.batchSlices)
			if n > 0 {
				s := pool.batchSlices[n-1]
				full := s[:cap(s)]
				for idx, elem := range full {
					if elem != nil {
						pool.batchSliceMu.Unlock()
						t.Fatalf("pooled batch slice retained non-nil pointer at index %d", idx)
					}
				}
				pool.batchSliceMu.Unlock()
				return
			}
			pool.batchSliceMu.Unlock()
			time.Sleep(time.Millisecond)
		}
		t.Fatal("expected pooled batch slice after normal and panic completions")
	})

	t.Run("ReuseBatchSlice true passes intact items to CancelAccepted before clearing", func(t *testing.T) {
		block := make(chan struct{})
		entered := make(chan struct{}, 1)
		var mu sync.Mutex
		var canceled []int

		pool, err := NewBoundedBatchPool[*int](BoundedBatchPoolConfig[*int]{
			Name:                  "reuse_cancel_close",
			Workers:               1,
			QueueSize:             8,
			ReuseBatchSlice:       true,
			CancelAcceptedOnClose: true,
			CancelAccepted: func(v *int, _ error) {
				mu.Lock()
				if v != nil {
					canceled = append(canceled, *v)
				} else {
					canceled = append(canceled, -1)
				}
				mu.Unlock()
			},
			Policy: func(*int) BatchOptions { return BatchOptions{MaxItems: 1} },
		}, func(_ context.Context, _ []*int) error {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-block
			return nil
		})
		if err != nil {
			t.Fatalf("NewBoundedBatchPool() error = %v", err)
		}

		v0, v1, v2 := 1, 2, 3
		if err := pool.Submit(context.Background(), &v0); err != nil {
			t.Fatalf("Submit(v0) error = %v", err)
		}
		<-entered
		if err := pool.Submit(context.Background(), &v1); err != nil {
			t.Fatalf("Submit(v1) error = %v", err)
		}
		if err := pool.Submit(context.Background(), &v2); err != nil {
			t.Fatalf("Submit(v2) error = %v", err)
		}

		closeDone := make(chan error, 1)
		go func() {
			closeDone <- pool.Close(context.Background())
		}()
		time.Sleep(20 * time.Millisecond)
		close(block)
		if err := <-closeDone; err != nil {
			t.Fatalf("Close() error = %v", err)
		}

		mu.Lock()
		defer mu.Unlock()
		if len(canceled) == 0 {
			t.Fatal("expected at least one queued item canceled on Close")
		}
		for i, val := range canceled {
			if val <= 0 {
				t.Fatalf("canceled[%d] = %d, item was cleared before CancelAccepted", i, val)
			}
		}
	})

	t.Run("ReuseBatchSlice true drops oversized slices above cap limit", func(t *testing.T) {
		pool := &BoundedBatchPool[int]{
			cfg: BoundedBatchPoolConfig[int]{Workers: 1, ReuseBatchSlice: true},
		}
		big := make([]int, maxPooledBatchSliceCap+10)
		pool.releaseBatchSlice(big)
		pool.batchSliceMu.Lock()
		n := len(pool.batchSlices)
		pool.batchSliceMu.Unlock()
		if n != 0 {
			t.Fatalf("oversized slice was retained in pool: len=%d", n)
		}
	})
}
