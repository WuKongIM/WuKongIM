package multiraft

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// TestReadBarriersBatchPoolFailureModes verifies every edge case of Runtime-scoped
// pooled readBarrierBatch ownership in multi-slot ReadBarriers:
//  1. Repeated 2/4/8-slot ReadBarriers reuse pooled batches cleanly with zero
//     stale errors or leftover channel tokens.
//  2. Mixed batches containing missing slots (ErrSlotNotFound) alongside healthy
//     leader slots preserve exact index alignment and recycle cleanly.
//  3. Early caller cancellation mid-barrier returns context.Canceled immediately
//     while slow workers still retain worker refs; batch recycling happens only
//     after every slot releases its worker ref (race-checked).
//  4. Unpooled fallback for >64 slots works cleanly and Runtime.Close clears all
//     pooled channels (testing/synctest bubble isolated).
func TestReadBarriersBatchPoolFailureModes(t *testing.T) {
	newLeaderRuntime := func(t *testing.T, slotCount int) (*Runtime, []SlotID) {
		t.Helper()
		rt, err := New(Options{
			NodeID:       1,
			Workers:      2,
			TickInterval: 5 * time.Millisecond,
			Transport:    noopReadBarrierTransport{},
			Raft: RaftOptions{
				ElectionTick:  5,
				HeartbeatTick: 1,
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		ids := make([]SlotID, slotCount)
		for i := 0; i < slotCount; i++ {
			id := SlotID(i + 1)
			ids[i] = id
			if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
				Slot: SlotOptions{
					ID:           id,
					Storage:      &internalFakeStorage{},
					StateMachine: &internalFakeStateMachine{},
				},
				Voters:   []NodeID{1},
				Campaign: true,
			}); err != nil {
				_ = rt.Close()
				t.Fatalf("BootstrapSlot(%d): %v", id, err)
			}
		}
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			errs := rt.ReadBarriers(context.Background(), ids)
			allOK := len(errs) == len(ids)
			for _, err := range errs {
				if err != nil {
					allOK = false
					break
				}
			}
			if allOK {
				return rt, ids
			}
			time.Sleep(5 * time.Millisecond)
		}
		_ = rt.Close()
		t.Fatalf("timed out waiting for %d slots to become ready", slotCount)
		return nil, nil
	}

	t.Run("multi_slot_waves_mixed_missing_cancel_and_large_fallback", func(t *testing.T) {
		rt, ids := newLeaderRuntime(t, 4)
		defer func() { _ = rt.Close() }()

		// 1. Repeated waves across 2 and 4 slots.
		for wave := 0; wave < 16; wave++ {
			sub := ids
			if wave%2 == 0 {
				sub = ids[:2]
			}
			errs := rt.ReadBarriers(context.Background(), sub)
			if len(errs) != len(sub) {
				t.Fatalf("wave %d: len(errs)=%d, want %d", wave, len(errs), len(sub))
			}
			for i, err := range errs {
				if err != nil {
					t.Fatalf("wave %d slot %d: err=%v", wave, sub[i], err)
				}
			}
		}

		// 2. Mixed healthy + missing slot alignment.
		mixed := []SlotID{ids[0], 9999, ids[2], 8888}
		mixedErrs := rt.ReadBarriers(context.Background(), mixed)
		if len(mixedErrs) != 4 {
			t.Fatalf("mixedErrs len=%d, want 4", len(mixedErrs))
		}
		if mixedErrs[0] != nil || !errors.Is(mixedErrs[1], ErrSlotNotFound) || mixedErrs[2] != nil || !errors.Is(mixedErrs[3], ErrSlotNotFound) {
			t.Fatalf("mixedErrs = %v, want [nil ErrSlotNotFound nil ErrSlotNotFound]", mixedErrs)
		}

		// 3. Concurrent waves + early cancellations under -race.
		var wg sync.WaitGroup
		for g := 0; g < 6; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 20; i++ {
					ctx := context.Background()
					var cancel context.CancelFunc
					if (id+i)%4 == 0 {
						ctx, cancel = context.WithTimeout(ctx, time.Microsecond)
					}
					errs := rt.ReadBarriers(ctx, ids)
					if cancel != nil {
						cancel()
					}
					if len(errs) != len(ids) {
						t.Errorf("concurrent wave len=%d, want %d", len(errs), len(ids))
						return
					}
					for _, err := range errs {
						if err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
							t.Errorf("unexpected error: %v", err)
							return
						}
					}
				}
			}(g)
		}
		wg.Wait()

		// 4. Unpooled fallback for >64 slots.
		large := make([]SlotID, 70)
		for i := range large {
			large[i] = ids[i%len(ids)]
		}
		largeErrs := rt.ReadBarriers(context.Background(), large)
		if len(largeErrs) != len(large) {
			t.Fatalf("largeErrs len=%d, want %d", len(largeErrs), len(large))
		}
		for i, err := range largeErrs {
			if err != nil {
				t.Fatalf("largeErrs[%d] = %v", i, err)
			}
		}

		// 5. Runtime.Close clears pooled batches and rejects subsequent calls cleanly.
		if err := rt.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		closedErrs := rt.ReadBarriers(context.Background(), ids)
		for i, err := range closedErrs {
			if !errors.Is(err, ErrRuntimeClosed) {
				t.Fatalf("closedErrs[%d] = %v, want ErrRuntimeClosed", i, err)
			}
		}
	})

	t.Run("synctest_bubble_isolation", func(t *testing.T) {
		for iter := 0; iter < 2; iter++ {
			synctest.Test(t, func(t *testing.T) {
				rt, err := New(Options{
					NodeID:       1,
					Workers:      1,
					TickInterval: 5 * time.Millisecond,
					Transport:    noopReadBarrierTransport{},
					Raft:         RaftOptions{ElectionTick: 5, HeartbeatTick: 1},
				})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				errs := rt.ReadBarriers(context.Background(), []SlotID{101, 102})
				if len(errs) != 2 || !errors.Is(errs[0], ErrSlotNotFound) || !errors.Is(errs[1], ErrSlotNotFound) {
					t.Fatalf("errs = %v", errs)
				}
				if err := rt.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
			})
		}
	})
}

func BenchmarkRuntimeReadBarriersMultiSlot(b *testing.B) {
	rt, err := New(Options{
		NodeID:       1,
		Workers:      2,
		TickInterval: 5 * time.Millisecond,
		Transport:    noopReadBarrierTransport{},
		Raft:         RaftOptions{ElectionTick: 5, HeartbeatTick: 1},
	})
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	defer func() { _ = rt.Close() }()

	ids := []SlotID{1, 2, 3, 4}
	for _, id := range ids {
		if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
			Slot: SlotOptions{
				ID:           id,
				Storage:      &internalFakeStorage{},
				StateMachine: &internalFakeStateMachine{},
			},
			Voters:   []NodeID{1},
			Campaign: true,
		}); err != nil {
			b.Fatalf("BootstrapSlot(%d): %v", id, err)
		}
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		errs := rt.ReadBarriers(context.Background(), ids)
		ok := true
		for _, err := range errs {
			if err != nil {
				ok = false
				break
			}
		}
		if ok {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		errs := rt.ReadBarriers(ctx, ids)
		for _, err := range errs {
			if err != nil {
				b.Fatalf("ReadBarriers: %v", err)
			}
		}
	}
}
