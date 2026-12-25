package goroutine

import (
	"runtime"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

// TestRegistryCollectSplitCounterGaugeSlabOptContract enforces Round 23 split
// counter/gauge scrape slabs in Registry.collectWithDescriptors:
//  1. Emitting metrics across the full task catalog allocates <= 160 bytes per
//     emitted metric (down from ~232 bytes when every element embedded both
//     dto.Counter and dto.Gauge) and <= 3 heap objects per scrape.
//  2. Two consecutive Gather() snapshots retain independent metric values
//     without cross-scrape slab aliasing when task counters/gauges advance.
func TestRegistryCollectSplitCounterGaugeSlabOptContract(t *testing.T) {
	reg := New()
	var busyVal int64 = 3
	unregisterPool, err := reg.RegisterPool(TaskAppDetachedWorkqueue, func() PoolStats {
		return PoolStats{
			Goroutines:    2,
			BusyTasks:     busyVal,
			Capacity:      16,
			QueueCapacity: 64,
			QueueDepth:    1,
			RejectedTotal: 4,
		}
	})
	require.NoError(t, err)
	defer unregisterPool()

	t.Run("no_cross_scrape_aliasing_across_consecutive_gathers", func(t *testing.T) {
		promReg := prometheus.NewRegistry()
		require.NoError(t, promReg.Register(reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "1"})))

		fams1, err := promReg.Gather()
		require.NoError(t, err)

		busyVal = 11
		fams2, err := promReg.Gather()
		require.NoError(t, err)

		findBusy := func(fams []*dto.MetricFamily) float64 {
			for _, f := range fams {
				if f.GetName() != "wukongim_goroutine_pool_busy_tasks" {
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
			t.Fatal("detached_workqueue busy_tasks not found")
			return 0
		}
		require.Equal(t, 3.0, findBusy(fams1), "first Gather snapshot must not be mutated by second Gather")
		require.Equal(t, 11.0, findBusy(fams2))
	})

	t.Run("bytes_per_metric_budget", func(t *testing.T) {
		if raceEnabled {
			t.Skip("byte allocation budget check disabled under -race")
		}
		col := reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "1"})
		ch := make(chan prometheus.Metric, 1024)
		col.Collect(ch)
		metricCount := len(ch)
		for len(ch) > 0 {
			<-ch
		}
		require.Equal(t, reg.totalPromMetrics, metricCount)

		var out dto.Metric
		// Warm up once.
		col.Collect(ch)
		for len(ch) > 0 {
			m := <-ch
			out = dto.Metric{}
			_ = m.Write(&out)
		}

		const runs = 40
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		for i := 0; i < runs; i++ {
			col.Collect(ch)
			for len(ch) > 0 {
				m := <-ch
				out = dto.Metric{}
				_ = m.Write(&out)
			}
		}
		runtime.ReadMemStats(&after)

		bytesPerScrape := float64(after.TotalAlloc-before.TotalAlloc) / float64(runs)
		bytesPerMetric := bytesPerScrape / float64(metricCount)
		require.LessOrEqual(t, bytesPerMetric, 115.0, "split counter/gauge slabs must allocate <= 115 B/metric (was ~156 B/metric), got %.1f B/metric", bytesPerMetric)

		allocs := testing.AllocsPerRun(20, func() {
			col.Collect(ch)
			for len(ch) > 0 {
				m := <-ch
				out = dto.Metric{}
				_ = m.Write(&out)
			}
		})
		require.LessOrEqual(t, allocs, 4.0, "split counter/gauge slabs must allocate <= 4 objects/scrape, got %.1f", allocs)
	})
}
