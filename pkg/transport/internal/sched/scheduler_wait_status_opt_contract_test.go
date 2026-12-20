package sched

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

// TestTypedSchedulerWaitBatchIntoStatusOptContract verifies WaitBatchIntoStatus
// accurately reports remaining queued work, stays zero-allocation when reusing
// caller scratch, and never misses a wakeup under concurrent producers with
// waiter-gated cond.Signal().
func TestTypedSchedulerWaitBatchIntoStatusOptContract(t *testing.T) {
	t.Run("hasMore_and_zero_allocs", func(t *testing.T) {
		s := NewTyped[int](Config{MaxBatchFrames: 2, MaxBatchBytes: 1024})
		for i := range 3 {
			if err := s.Enqueue(context.Background(), TypedItem[int]{Priority: core.PriorityRPC, Bytes: 16, Value: i}); err != nil {
				t.Fatalf("Enqueue(%d): %v", i, err)
			}
		}

		dst := make([]TypedItem[int], 0, 4)
		batch, hasMore, err := s.WaitBatchIntoStatus(dst)
		if err != nil || len(batch) != 2 || !hasMore {
			t.Fatalf("first WaitBatchIntoStatus = (len=%d, hasMore=%v, err=%v), want (2, true, nil)", len(batch), hasMore, err)
		}
		batch, hasMore, err = s.WaitBatchIntoStatus(batch)
		if err != nil || len(batch) != 1 || hasMore {
			t.Fatalf("second WaitBatchIntoStatus = (len=%d, hasMore=%v, err=%v), want (1, false, nil)", len(batch), hasMore, err)
		}

		allocs := testing.AllocsPerRun(200, func() {
			if err := s.Enqueue(context.Background(), TypedItem[int]{Priority: core.PriorityRPC, Bytes: 16, Value: 7}); err != nil {
				t.Fatalf("Enqueue: %v", err)
			}
			var more bool
			batch, more, err = s.WaitBatchIntoStatus(batch)
			if err != nil || len(batch) != 1 || more {
				t.Fatalf("WaitBatchIntoStatus = (len=%d, more=%v, err=%v)", len(batch), more, err)
			}
		})
		if allocs != 0 {
			t.Fatalf("Enqueue + WaitBatchIntoStatus allocs/op = %.1f, want 0", allocs)
		}
	})

	t.Run("concurrent_waiter_gated_wakeup_no_lost_signals", func(t *testing.T) {
		const (
			producers     = 8
			itemsPerProd  = 200
			totalExpected = producers * itemsPerProd
		)
		s := NewTyped[int](Config{MaxBatchFrames: 16, MaxBatchBytes: 64 << 10})

		done := make(chan int, 1)
		go func() {
			var dst []TypedItem[int]
			got := 0
			for got < totalExpected {
				batch, _, err := s.WaitBatchIntoStatus(dst)
				if err != nil {
					done <- got
					return
				}
				got += len(batch)
				dst = batch[:0]
			}
			done <- got
		}()

		var wg sync.WaitGroup
		for p := range producers {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := range itemsPerProd {
					if err := s.Enqueue(context.Background(), TypedItem[int]{Priority: core.PriorityRPC, Bytes: 8, Value: id*itemsPerProd + i}); err != nil {
						t.Errorf("Enqueue: %v", err)
						return
					}
				}
			}(p)
		}
		wg.Wait()

		select {
		case got := <-done:
			if got != totalExpected {
				t.Fatalf("consumed = %d, want %d", got, totalExpected)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("consumer stalled (missed cond wakeup)")
		}

		// Blocked waiter must wake promptly on Stop.
		stopped := make(chan error, 1)
		go func() {
			_, _, err := s.WaitBatchIntoStatus(nil)
			stopped <- err
		}()
		time.Sleep(10 * time.Millisecond)
		s.Stop(core.ErrStopped)
		select {
		case err := <-stopped:
			if err != core.ErrStopped {
				t.Fatalf("WaitBatchIntoStatus after Stop err = %v, want ErrStopped", err)
			}
		case <-time.After(time.Second):
			t.Fatal("blocked WaitBatchIntoStatus did not wake on Stop")
		}
	})
}
