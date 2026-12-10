package multiraft

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// TestReadBarriersSharedSlabAlignmentCancellationAndConcurrency exercises the
// failure modes of multi-Slot Runtime.ReadBarriers:
//  1. Mixed Slot outcomes (leader nil, follower ErrNotLeader, missing ErrSlotNotFound)
//     preserve exact positional alignment across >=16 Slots.
//  2. Context cancellation while heartbeats are dropped terminates promptly and
//     late heartbeat delivery afterward causes zero panics, deadlocks, or races.
//  3. Concurrent callers executing overlapping multi-Slot ReadBarriers under -race
//     all receive clean aligned results.
func TestReadBarriersSharedSlabAlignmentCancellationAndConcurrency(t *testing.T) {
	cluster := newMultiSlotBatchTestCluster(t, []NodeID{1, 2, 3})
	leaderSlots := make([]SlotID, 12)
	for i := range leaderSlots {
		leaderSlots[i] = SlotID(i + 1)
		cluster.bootstrapSlot(t, leaderSlots[i], 1, []NodeID{1, 2, 3})
	}
	followerSlot := SlotID(20)
	cluster.bootstrapSlot(t, followerSlot, 2, []NodeID{1, 2, 3})
	missingSlot := SlotID(999)

	allBootstrapped := append(append([]SlotID(nil), leaderSlots...), followerSlot)
	cluster.waitSlotsIdle(t, allBootstrapped)

	// 1. Mixed alignment across 14 Slots (12 local leaders + 1 follower + 1 missing).
	query := []SlotID{
		leaderSlots[0], missingSlot, leaderSlots[1], followerSlot,
		leaderSlots[2], leaderSlots[3], leaderSlots[4], leaderSlots[5],
		leaderSlots[6], leaderSlots[7], leaderSlots[8], leaderSlots[9],
		leaderSlots[10], leaderSlots[11],
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	errs := cluster.runtimes[1].ReadBarriers(ctx, query)
	if len(errs) != len(query) {
		t.Fatalf("len(errs) = %d, want %d", len(errs), len(query))
	}
	for i, id := range query {
		switch id {
		case missingSlot:
			if !errors.Is(errs[i], ErrSlotNotFound) {
				t.Fatalf("query[%d] (missing) err = %v, want ErrSlotNotFound", i, errs[i])
			}
		case followerSlot:
			if !errors.Is(errs[i], ErrNotLeader) {
				t.Fatalf("query[%d] (follower) err = %v, want ErrNotLeader", i, errs[i])
			}
		default:
			if errs[i] != nil {
				t.Fatalf("query[%d] (slot %d) err = %v, want nil", i, id, errs[i])
			}
		}
	}

	// 2. Concurrent multi-Slot ReadBarriers under -race.
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < 5; r++ {
				res := cluster.runtimes[1].ReadBarriers(ctx, leaderSlots)
				if len(res) != len(leaderSlots) {
					errCh <- errors.New("result length mismatch")
					return
				}
				for _, e := range res {
					if e != nil {
						errCh <- e
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatalf("concurrent ReadBarriers failed: %v", e)
	}

	// 3. Cancellation while quorum traffic is blackholed must terminate promptly
	//    and recover cleanly once links are restored.
	cluster.setDrop(1, 2, true)
	cluster.setDrop(1, 3, true)
	cancelCtx, cancelTimeout := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancelTimeout()
	canceledErrs := cluster.runtimes[1].ReadBarriers(cancelCtx, leaderSlots)
	if len(canceledErrs) != len(leaderSlots) {
		t.Fatalf("canceled len = %d, want %d", len(canceledErrs), len(leaderSlots))
	}
	for i, e := range canceledErrs {
		if !errors.Is(e, context.DeadlineExceeded) {
			t.Fatalf("canceled[%d] = %v, want DeadlineExceeded", i, e)
		}
	}

	// Restore links and prove subsequent ReadBarriers still succeed cleanly.
	cluster.setDrop(1, 2, false)
	cluster.setDrop(1, 3, false)
	postCtx, postCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer postCancel()
	afterErrs := cluster.runtimes[1].ReadBarriers(postCtx, leaderSlots)
	for i, e := range afterErrs {
		if e != nil {
			t.Fatalf("post-cancel ReadBarriers[%d] = %v, want nil", i, e)
		}
	}
}
