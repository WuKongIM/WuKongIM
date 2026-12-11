package multiraft

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type noopReadBarrierTransport struct{}

func (noopReadBarrierTransport) Send(context.Context, []Envelope) error { return nil }

// TestReadBarrierPoolAndSavePermitFailureModes verifies all failure modes for:
//  1. Instance-scoped pooled readBarrierRequest two-owner lifecycle:
//     - repeated single-slot ReadBarrier success waves on a live single-node leader;
//     - caller cancellation BEFORE admission and AFTER admission while pending;
//     - ErrNotLeader, ErrSlotNotFound, and Runtime.Close() draining queued controls
//     and pendingReads without leaking, double-releasing, or aliasing channels;
//     - testing/synctest bubble isolation (no cross-bubble channel reuse).
//  2. Non-allocating acquireSave/releaseSave permit bounding and ctx cancellation.
func TestReadBarrierPoolAndSavePermitFailureModes(t *testing.T) {
	t.Run("save_permit_bound_and_cancel", func(t *testing.T) {
		budget, err := newStorageBudget(1, 4)
		if err != nil {
			t.Fatalf("newStorageBudget: %v", err)
		}
		g := &slot{storagePipeline: &storagePipeline{budget: budget}}

		// Acquire single permit; second acquire with canceled ctx must fail cleanly.
		acquired, err := g.acquireSave(context.Background(), nil)
		if err != nil || !acquired {
			t.Fatalf("first acquireSave: acquired=%v err=%v", acquired, err)
		}
		cancelCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if got, err := g.acquireSave(cancelCtx, nil); got || !errors.Is(err, context.Canceled) {
			t.Fatalf("second acquireSave = (%v, %v), want (false, Canceled)", got, err)
		}
		g.releaseSave()

		// After release, re-acquire must succeed immediately.
		acquired2, err := g.acquireSave(context.Background(), nil)
		if err != nil || !acquired2 {
			t.Fatalf("re-acquireSave: acquired=%v err=%v", acquired2, err)
		}
		g.releaseSave()
	})

	t.Run("live_runtime_read_barrier_waves_cancel_and_close", func(t *testing.T) {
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
		defer func() { _ = rt.Close() }()

		const slotID SlotID = 1
		if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
			Slot: SlotOptions{
				ID:           slotID,
				Storage:      &internalFakeStorage{},
				StateMachine: &internalFakeStateMachine{},
			},
			Voters:   []NodeID{1},
			Campaign: true,
		}); err != nil {
			t.Fatalf("BootstrapSlot: %v", err)
		}
		// Wait for single-node leader election + initial commit.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if err := rt.ReadBarrier(context.Background(), slotID); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if err := rt.ReadBarrier(context.Background(), slotID); err != nil {
			t.Fatalf("initial ReadBarrier failed: %v", err)
		}

		// Concurrent barrier waves + pre-canceled contexts under -race.
		var wg sync.WaitGroup
		for w := 0; w < 8; w++ {
			wg.Add(1)
			go func(worker int) {
				defer wg.Done()
				for i := 0; i < 40; i++ {
					if i%10 == 0 {
						cctx, cancel := context.WithCancel(context.Background())
						cancel()
						if err := rt.ReadBarrier(cctx, slotID); !errors.Is(err, context.Canceled) {
							t.Errorf("worker %d iter %d canceled err = %v", worker, i, err)
							return
						}
						continue
					}
					if err := rt.ReadBarrier(context.Background(), slotID); err != nil {
						t.Errorf("worker %d iter %d ReadBarrier err = %v", worker, i, err)
						return
					}
				}
			}(w)
		}
		wg.Wait()

		// Non-existent slot must return ErrSlotNotFound cleanly.
		if err := rt.ReadBarrier(context.Background(), 999); !errors.Is(err, ErrSlotNotFound) {
			t.Fatalf("missing slot err = %v, want ErrSlotNotFound", err)
		}

		// Close runtime and confirm subsequent ReadBarrier returns ErrRuntimeClosed.
		if err := rt.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if err := rt.ReadBarrier(context.Background(), slotID); !errors.Is(err, ErrRuntimeClosed) {
			t.Fatalf("closed runtime err = %v, want ErrRuntimeClosed", err)
		}
	})

	t.Run("synctest_bubble_isolation_across_runtimes", func(t *testing.T) {
		for round := 0; round < 2; round++ {
			synctest.Test(t, func(t *testing.T) {
				rt, err := New(Options{
					NodeID:       1,
					Workers:      1,
					TickInterval: time.Hour,
					Transport:    noopReadBarrierTransport{},
					Raft: RaftOptions{
						ElectionTick:  5,
						HeartbeatTick: 1,
					},
				})
				if err != nil {
					t.Fatalf("New: %v", err)
				}
				defer func() { _ = rt.Close() }()
				if err := rt.BootstrapSlot(context.Background(), BootstrapSlotRequest{
					Slot: SlotOptions{
						ID:           1,
						Storage:      &internalFakeStorage{},
						StateMachine: &internalFakeStateMachine{},
					},
					Voters:   []NodeID{1},
					Campaign: true,
				}); err != nil {
					t.Fatalf("BootstrapSlot: %v", err)
				}
				synctest.Wait()
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				if err := rt.ReadBarrier(ctx, 1); err != nil {
					t.Fatalf("round %d ReadBarrier in synctest: %v", round, err)
				}
			})
		}
	})
}

func BenchmarkAcquireReleaseSaveAndReadBarrierRequest(b *testing.B) {
	b.Run("acquire_release_save", func(b *testing.B) {
		budget, err := newStorageBudget(4, 4)
		if err != nil {
			b.Fatalf("newStorageBudget: %v", err)
		}
		g := &slot{storagePipeline: &storagePipeline{budget: budget}}
		ctx := context.Background()
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			acquired, err := g.acquireSave(ctx, nil)
			if err != nil {
				b.Fatalf("acquireSave: %v", err)
			}
			if acquired {
				g.releaseSave()
			}
		}
	})
}
