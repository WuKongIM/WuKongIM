package pluginhook

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/pluginevents"
	"github.com/stretchr/testify/require"
)

// TestWorkerLazyQueueAndOnDemandGoroutinesOptContract enforces the Round 25
// pluginhook.Worker contract:
//  1. Start() with 16 configured workers and QueueSize=1024 allocates no
//     buffered hookEvent channel and spawns 0 background goroutines while no
//     plugin hooks enter slow-path admission, and Stop() completes cleanly.
//  2. When plugin candidates become active, sequential events spawn only the
//     needed worker(s) rather than all 16 eagerly, while concurrent bursts
//     scale up to Workers (bounded strictly by Workers) and drain cleanly.
func TestWorkerLazyQueueAndOnDemandGoroutinesOptContract(t *testing.T) {
	t.Run("idle_start_and_no_candidate_fast_path_spawn_zero_goroutines_and_no_eager_queue", func(t *testing.T) {
		usecase := &probedPluginUsecase{}
		obs := &atomicCountingObserver{}
		w := NewWorker(Options{
			Usecase:        usecase,
			ReceiveUsecase: usecase,
			QueueSize:      1024,
			Workers:        16,
			Timeout:        time.Second,
			Observer:       obs,
		})
		require.NoError(t, w.Start(context.Background()))

		w.mu.Lock()
		require.NotNil(t, w.run)
		require.Nil(t, w.run.queue, "Start must not eagerly allocate 1024-slot hookEvent channel before slow-path admission")
		require.Equal(t, 0, w.run.spawnedWorkers, "Start must spawn 0 eager worker goroutines")
		w.mu.Unlock()

		for i := 0; i < 32; i++ {
			w.EnqueuePersistAfter(context.Background(), pluginevents.PersistAfterCommitted{
				MessageID: uint64(i + 1),
				Payload:   []byte("no-plugin"),
			})
			w.EnqueueReceiveBatch(context.Background(), pluginevents.ReceiveOfflineBatch{
				MessageID: uint64(i + 1),
				UIDs:      []string{"u1", "u2"},
				Payload:   []byte("no-plugin"),
			})
		}

		w.mu.Lock()
		require.Nil(t, w.run.queue, "no-candidate fast path must keep queue unallocated")
		require.Equal(t, 0, w.run.spawnedWorkers, "no-candidate fast path must spawn 0 workers")
		w.mu.Unlock()

		require.NoError(t, w.Stop(context.Background()))
	})

	t.Run("on_demand_scaling_bounded_by_max_workers_and_restart_safe", func(t *testing.T) {
		var activeNow atomic.Int32
		var peakActive atomic.Int32
		var completed atomic.Int32
		releaseGate := make(chan struct{})
		allEightStarted := make(chan struct{})

		usecase := persistAfterUsecaseFunc(func(_ context.Context, ev pluginevents.PersistAfterCommitted) error {
			cur := activeNow.Add(1)
			for {
				prev := peakActive.Load()
				if cur <= prev || peakActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			if ev.MessageID >= 100 {
				if cur == 4 {
					select {
					case <-allEightStarted:
					default:
						close(allEightStarted)
					}
				}
				<-releaseGate
			}
			activeNow.Add(-1)
			completed.Add(1)
			return nil
		})

		w := NewWorker(Options{
			Usecase:   usecase,
			QueueSize: 32,
			Workers:   4,
			Timeout:   2 * time.Second,
		})
		require.NoError(t, w.Start(context.Background()))

		// Single event should spawn only 1 worker (not all 4).
		w.EnqueuePersistAfter(context.Background(), pluginevents.PersistAfterCommitted{MessageID: 1})
		require.Eventually(t, func() bool { return completed.Load() == 1 }, time.Second, time.Millisecond)

		w.mu.Lock()
		require.LessOrEqual(t, w.run.spawnedWorkers, 2, "single sequential event should not spawn all configured workers")
		w.mu.Unlock()

		// Burst of 12 blocking events must scale up to all 4 workers (and never exceed 4).
		for i := 0; i < 12; i++ {
			w.EnqueuePersistAfter(context.Background(), pluginevents.PersistAfterCommitted{MessageID: uint64(100 + i)})
		}
		select {
		case <-allEightStarted:
		case <-time.After(time.Second):
			t.Fatal("burst did not scale up to 4 concurrent workers")
		}
		w.mu.Lock()
		require.Equal(t, 4, w.run.spawnedWorkers, "spawnedWorkers must cap at Options.Workers")
		w.mu.Unlock()

		close(releaseGate)
		require.Eventually(t, func() bool { return completed.Load() == 13 }, 2*time.Second, time.Millisecond)
		require.LessOrEqual(t, peakActive.Load(), int32(4))

		require.NoError(t, w.Stop(context.Background()))

		// Restart after Stop must work with a fresh lazy generation.
		require.NoError(t, w.Start(context.Background()))
		w.EnqueuePersistAfter(context.Background(), pluginevents.PersistAfterCommitted{MessageID: 2})
		require.Eventually(t, func() bool { return completed.Load() == 14 }, time.Second, time.Millisecond)
		require.NoError(t, w.Stop(context.Background()))
	})
}
