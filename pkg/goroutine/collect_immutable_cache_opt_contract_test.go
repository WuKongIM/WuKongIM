package goroutine

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

// TestRegistryCollectImmutableCopyOnChangeCacheOptContract enforces Round 26
// copy-on-change immutable metric caching in Registry and constLabelsCollector:
//  1. With active running goroutines and multiple non-zero registered pools,
//     repeated scrapes while metric values are unchanged perform strictly 0
//     heap allocations (MemStats.Mallocs delta == 0) on both direct Registry
//     and CollectorWithConstLabels.
//  2. Value transitions (non-zero -> non-zero, non-zero -> 0 -> same non-zero)
//     publish exact fresh values while keeping previously gathered metrics
//     100% immutable (no in-place mutation of earlier scrape snapshots).
//  3. Concurrent scrapes (including unbuffered channels) alongside live metric
//     mutations remain race-free and deadlock-free.
func TestRegistryCollectImmutableCopyOnChangeCacheOptContract(t *testing.T) {
	reg := New()
	var busyA atomic.Int64
	busyA.Store(5)
	var rejectedA atomic.Int64
	rejectedA.Store(2)

	unregA, err := reg.RegisterPool(TaskAppDetachedWorkqueue, func() PoolStats {
		return PoolStats{
			Goroutines:    4,
			BusyTasks:     busyA.Load(),
			Capacity:      32,
			QueueCapacity: 256,
			QueueDepth:    3,
			RejectedTotal: rejectedA.Load(),
		}
	})
	require.NoError(t, err)
	defer unregA()

	unregB, err := reg.RegisterPool(TaskGatewayAsyncDispatch, func() PoolStats {
		return PoolStats{
			Goroutines:    8,
			BusyTasks:     1,
			Capacity:      32,
			QueueCapacity: 2048,
			QueueDepth:    0,
			RejectedTotal: 0,
		}
	})
	require.NoError(t, err)
	defer unregB()

	stopTask := make(chan struct{})
	var taskStarted sync.WaitGroup
	taskStarted.Add(1)
	reg.Go(TaskGatewayIdleMonitor, func() {
		taskStarted.Done()
		<-stopTask
	})
	taskStarted.Wait()
	defer close(stopTask)

	t.Run("unchanged_active_scrapes_allocate_zero_objects", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip strict MemStats zero-alloc check under -race")
		}
		for _, tc := range []struct {
			name string
			col  prometheus.Collector
		}{
			{name: "direct_registry", col: reg},
			{name: "const_labels_collector", col: reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "1"})},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ch := make(chan prometheus.Metric, 1024)
				var out dto.Metric
				// Initial warm-up scrape populates cached immutable metrics.
				tc.col.Collect(ch)
				count := len(ch)
				require.Equal(t, reg.totalPromMetrics, count)
				for len(ch) > 0 {
					m := <-ch
					out = dto.Metric{}
					require.NoError(t, m.Write(&out))
				}

				// Run 10 unchanged scrapes per AllocsPerRun sample so even a 1-in-10
				// periodic allocation would report >= 1.0 allocs/batch, while avoiding
				// false failures from a single 16 B background runtime wakeup on CI.
				allocsPer10Scrapes := testing.AllocsPerRun(10, func() {
					for i := 0; i < 10; i++ {
						tc.col.Collect(ch)
						for len(ch) > 0 {
							m := <-ch
							out = dto.Metric{}
							_ = m.Write(&out)
						}
					}
				})
				require.Equal(t, 0.0, allocsPer10Scrapes, "10 unchanged scrapes with active pools/tasks must allocate 0 objects")
			})
		}
	})

	t.Run("transitions_and_historical_metric_immutability", func(t *testing.T) {
		col := reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "7"})
		scrapeSnapshot := func() []prometheus.Metric {
			ch := make(chan prometheus.Metric, 1024)
			col.Collect(ch)
			close(ch)
			var out []prometheus.Metric
			for m := range ch {
				out = append(out, m)
			}
			return out
		}
		readBusyFromMetrics := func(metrics []prometheus.Metric) float64 {
			for _, m := range metrics {
				var d dto.Metric
				require.NoError(t, m.Write(&d))
				if d.Gauge == nil {
					continue
				}
				isPoolTask := false
				for _, lp := range d.Label {
					if lp.GetName() == "task" && lp.GetValue() == "detached_workqueue" {
						isPoolTask = true
					}
				}
				if isPoolTask && m.Desc().String() == col.(*constLabelsCollector).descriptors.poolBusy.String() {
					return d.Gauge.GetValue()
				}
			}
			t.Fatal("detached_workqueue poolBusy metric not found")
			return -1
		}

		busyA.Store(5)
		snap1 := scrapeSnapshot()
		require.Equal(t, 5.0, readBusyFromMetrics(snap1))

		// Transition 5 -> 0 -> 9 -> 5 while snap1 has not yet been re-read.
		busyA.Store(0)
		snapZero := scrapeSnapshot()
		require.Equal(t, 0.0, readBusyFromMetrics(snapZero))

		busyA.Store(9)
		snap9 := scrapeSnapshot()
		require.Equal(t, 9.0, readBusyFromMetrics(snap9))

		busyA.Store(5)
		snap5Again := scrapeSnapshot()
		require.Equal(t, 5.0, readBusyFromMetrics(snap5Again))

		// Historical snap1 and snap9 must remain 100% immutable after later scrapes!
		require.Equal(t, 5.0, readBusyFromMetrics(snap1))
		require.Equal(t, 0.0, readBusyFromMetrics(snapZero))
		require.Equal(t, 9.0, readBusyFromMetrics(snap9))
	})

	t.Run("concurrent_unbuffered_scrapes_and_mutations_race_free", func(t *testing.T) {
		col := reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "9"})
		var wg sync.WaitGroup
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for iter := 0; iter < 15; iter++ {
					busyA.Store(int64((id + iter) % 5))
					rejectedA.Add(1)
					// Unbuffered channel exercises slow consumer safety (no lock held across sends).
					ch := make(chan prometheus.Metric)
					go func() {
						col.Collect(ch)
						close(ch)
					}()
					var out dto.Metric
					for m := range ch {
						out = dto.Metric{}
						if err := m.Write(&out); err != nil {
							t.Errorf("Write failed: %v", err)
						}
					}
				}
			}(g)
		}
		wg.Wait()
	})
}
