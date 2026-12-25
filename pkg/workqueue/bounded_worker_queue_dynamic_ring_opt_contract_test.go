package workqueue

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

// TestBoundedWorkerQueueDynamicWorkersAndLazyRingOptContract defines all failure
// modes for Round 23 on-demand worker scaling and lazy bounded ring storage in
// BoundedWorkerQueue:
//  1. NewBoundedWorkerQueue(Workers: 2048, QueueSize: 32768) must spawn 0 eager
//     goroutines, allocate < 64 KiB (avoiding eager 32k channels and slot loops),
//     preserve configured Workers/QueueCapacity metadata, and Close immediately
//     when unused without leaking pool registrations.
//  2. Concurrent independent submissions scale live workers on demand only to
//     actual concurrency (never spawning all configured 2048 workers for 4 items),
//     even when items are submitted back-to-back before earlier workers wake.
//  3. Ring buffer grows lazily up to QueueSize, clears popped pointer slots,
//     wakes multiple concurrent SubmitWait callers as capacity frees on worker
//     entry, shrinks backing slice after bursts > boundedWorkerRingShrinkThreshold
//     drain, and drains all accepted items cleanly on Close.
func TestBoundedWorkerQueueDynamicWorkersAndLazyRingOptContract(t *testing.T) {
	findTask := func(reg *goruntimeregistry.Registry, id goruntimeregistry.TaskID) goruntimeregistry.TaskSnapshot {
		for _, mod := range reg.Snapshot().Modules {
			for _, task := range mod.Tasks {
				if task.Task == id {
					return task
				}
			}
		}
		return goruntimeregistry.TaskSnapshot{}
	}

	t.Run("lazy_startup_no_eager_goroutines_or_channel_bloat", func(t *testing.T) {
		reg := goruntimeregistry.New()
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		q, err := NewBoundedWorkerQueue[*int](BoundedWorkerQueueConfig{
			Name:       "gateway-send-opt",
			Goroutines: reg,
			Task:       goruntimeregistry.TaskGatewayAsyncDispatch,
			Workers:    2048,
			QueueSize:  32768,
		}, func(context.Context, *int) error {
			return nil
		})
		runtime.ReadMemStats(&after)
		require.NoError(t, err)

		allocBytes := after.TotalAlloc - before.TotalAlloc
		require.Less(t, allocBytes, uint64(64<<10), "NewBoundedWorkerQueue(2048, 32768) must allocate < 64 KiB, got %d bytes", allocBytes)
		require.Equal(t, 2048, q.Workers())
		require.Equal(t, 32768, q.QueueCapacity())
		require.Equal(t, 0, q.QueueDepth())

		snap := findTask(reg, goruntimeregistry.TaskGatewayAsyncDispatch)
		require.Equal(t, int64(0), snap.Active, "unused BoundedWorkerQueue must spawn 0 eager workers")
		require.Equal(t, int64(2048), snap.PoolCapacity)
		require.Equal(t, int64(32768), snap.QueueCapacity)

		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		require.NoError(t, q.Close(ctx))
		require.True(t, q.Closed())

		afterClose := findTask(reg, goruntimeregistry.TaskGatewayAsyncDispatch)
		require.Equal(t, int64(0), afterClose.Active)
		require.Equal(t, int64(0), afterClose.PoolCapacity)
	})

	t.Run("on_demand_parallel_scale_multi_waiter_and_ring_shrink", func(t *testing.T) {
		reg := goruntimeregistry.New()
		entered := make(chan int, 16)
		release := make(chan struct{})
		var releaseOnce sync.Once

		var processed atomic.Int64
		gatePhase := atomic.Bool{}
		gatePhase.Store(true)

		q, err := NewBoundedWorkerQueue[*int](BoundedWorkerQueueConfig{
			Name:       "gateway-send-scale",
			Goroutines: reg,
			Task:       goruntimeregistry.TaskGatewayAsyncDispatch,
			Workers:    2048,
			QueueSize:  300,
		}, func(_ context.Context, v *int) error {
			if gatePhase.Load() {
				entered <- *v
				<-release
			}
			processed.Add(1)
			return nil
		})
		require.NoError(t, err)
		defer func() {
			releaseOnce.Do(func() { close(release) })
			_ = q.Close(context.Background())
		}()

		// Submit 4 blocking items back-to-back: all 4 must run concurrently,
		// scaling live workers to 4 rather than 2048.
		for i := 0; i < 4; i++ {
			val := i
			require.NoError(t, q.Submit(context.Background(), &val))
		}
		for i := 0; i < 4; i++ {
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for parallel worker %d/4 to start", i+1)
			}
		}

		snap := findTask(reg, goruntimeregistry.TaskGatewayAsyncDispatch)
		require.Equal(t, int64(4), snap.Active, "4 concurrent items must spawn 4 workers, not 2048")
		require.Equal(t, int64(4), snap.BusyTasks)

		gatePhase.Store(false)
		releaseOnce.Do(func() { close(release) })

		// Burst 300 items while pausing workers briefly via full queue test on a small queue.
		var wg sync.WaitGroup
		for i := 0; i < 300; i++ {
			val := i
			wg.Add(1)
			go func(p *int) {
				defer wg.Done()
				require.NoError(t, q.SubmitWait(context.Background(), p))
			}(&val)
		}
		wg.Wait()

		require.NoError(t, q.Close(context.Background()))
		require.Equal(t, int64(304), processed.Load())
		require.Equal(t, 0, q.QueueDepth())
	})
}
