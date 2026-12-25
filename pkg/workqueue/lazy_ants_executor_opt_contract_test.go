package workqueue

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

// TestBoundedPoolsLazyAntsExecutorGoroutinesOptContract enforces Round 26 lazy
// inner ants executor construction in BoundedPool and BoundedBatchPool:
//  1. Constructing 24 unused BoundedPools and 24 unused BoundedBatchPools (48
//     pools total) spawns 0 ants ticktock background goroutines until the first
//     item is admitted.
//  2. Unused pools still publish their configured Capacity and QueueCapacity to
//     goruntimeregistry immediately upon construction, and cleanly unregister
//     on Close() without leaking pool registrations.
//  3. Concurrent Submit/SubmitWait bursts alongside concurrent poolStats()
//     Prometheus scrapes initialize the ants executor race-freely and execute
//     all admitted tasks.
func TestBoundedPoolsLazyAntsExecutorGoroutinesOptContract(t *testing.T) {
	reg := goruntimeregistry.New()

	// Let any prior test goroutines settle before sampling process goroutine count.
	runtime.GC()
	time.Sleep(15 * time.Millisecond)
	baseGoroutines := runtime.NumGoroutine()

	const count = 24
	pools := make([]*BoundedPool[int], 0, count)
	batchPools := make([]*BoundedBatchPool[int], 0, count)

	for i := 0; i < count; i++ {
		p, err := NewBoundedPool[int](BoundedPoolConfig{
			Name:       "idle-pool",
			Goroutines: reg,
			Task:       goruntimeregistry.TaskAppDetachedWorkqueue,
			Workers:    4,
			QueueSize:  64,
		}, func(_ context.Context, _ int) error {
			return nil
		})
		require.NoError(t, err)
		pools = append(pools, p)

		bp, err := NewBoundedBatchPool[int](BoundedBatchPoolConfig[int]{
			Name:       "idle-batch-pool",
			Goroutines: reg,
			Task:       goruntimeregistry.TaskAppDetachedWorkqueue,
			Workers:    4,
			QueueSize:  64,
			Policy: func(int) BatchOptions {
				return BatchOptions{MaxItems: 8}
			},
		}, func(_ context.Context, _ []int) error {
			return nil
		})
		require.NoError(t, err)
		batchPools = append(batchPools, bp)
	}

	afterConstructGoroutines := runtime.NumGoroutine()
	delta := afterConstructGoroutines - baseGoroutines
	if delta > 4 {
		for _, p := range pools {
			_ = p.Close(context.Background())
		}
		for _, bp := range batchPools {
			_ = bp.Close(context.Background())
		}
		t.Fatalf("constructing %d unused BoundedPool+BoundedBatchPool instances spawned %d process goroutines (ants ticktock leak), want <= 4",
			count*2, delta)
	}

	// Verify pool capacity registration is visible immediately even before ants pool starts.
	promReg := prometheus.NewRegistry()
	require.NoError(t, promReg.Register(reg))
	readDetachedCap := func() float64 {
		fams, err := promReg.Gather()
		require.NoError(t, err)
		for _, f := range fams {
			if f.GetName() != "wukongim_goroutine_pool_capacity" {
				continue
			}
			for _, m := range f.GetMetric() {
				for _, lp := range m.GetLabel() {
					if lp.GetName() == "task" && lp.GetValue() == "detached_workqueue" {
						return m.GetGauge().GetValue()
					}
				}
			}
		}
		return -1
	}
	require.Equal(t, float64(count*2*4), readDetachedCap(), "unused pools must still report aggregate capacity in goruntimeregistry")

	// Close all unused pools; they must unregister cleanly from goruntimeregistry.
	for _, p := range pools {
		require.NoError(t, p.Close(context.Background()))
	}
	for _, bp := range batchPools {
		require.NoError(t, bp.Close(context.Background()))
	}
	require.Equal(t, 0.0, readDetachedCap(), "closing unused pools must unregister them from goruntimeregistry")

	// Concurrent first-submit + concurrent Collect() race test.
	var sumA, sumB atomic.Int64
	activeP, err := NewBoundedPool[int](BoundedPoolConfig{
		Name:       "concurrent-lazy-p",
		Goroutines: reg,
		Task:       goruntimeregistry.TaskAppDetachedWorkqueue,
		Workers:    4,
		QueueSize:  128,
	}, func(_ context.Context, v int) error {
		sumA.Add(int64(v))
		return nil
	})
	require.NoError(t, err)

	activeBP, err := NewBoundedBatchPool[int](BoundedBatchPoolConfig[int]{
		Name:            "concurrent-lazy-bp",
		Goroutines:      reg,
		Task:            goruntimeregistry.TaskAppDetachedWorkqueue,
		Workers:         4,
		QueueSize:       128,
		ReuseBatchSlice: true,
		Policy: func(int) BatchOptions {
			return BatchOptions{MaxItems: 8}
		},
	}, func(_ context.Context, items []int) error {
		for _, v := range items {
			sumB.Add(int64(v))
		}
		return nil
	})
	require.NoError(t, err)

	stopScrape := make(chan struct{})
	var scrapeWG sync.WaitGroup
	scrapeWG.Add(1)
	go func() {
		defer scrapeWG.Done()
		ch := make(chan prometheus.Metric, 1024)
		var out dto.Metric
		for {
			select {
			case <-stopScrape:
				return
			default:
				reg.Collect(ch)
				for len(ch) > 0 {
					m := <-ch
					out = dto.Metric{}
					_ = m.Write(&out)
				}
			}
		}
	}()

	var submitWG sync.WaitGroup
	for g := 0; g < 8; g++ {
		submitWG.Add(1)
		go func(base int) {
			defer submitWG.Done()
			for i := 1; i <= 10; i++ {
				val := base*10 + i
				require.NoError(t, activeP.SubmitWait(context.Background(), val))
				for {
					if err := activeBP.Submit(context.Background(), val); err == nil {
						break
					}
					runtime.Gosched()
				}
			}
		}(g)
	}
	submitWG.Wait()
	require.NoError(t, activeP.Close(context.Background()))
	require.NoError(t, activeBP.Close(context.Background()))
	close(stopScrape)
	scrapeWG.Wait()

	const wantSum = int64(80 * 81 / 2)
	require.Equal(t, wantSum, sumA.Load())
	require.Equal(t, wantSum, sumB.Load())
}
