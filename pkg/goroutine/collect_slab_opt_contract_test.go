package goroutine

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

// TestRegistryCollectSlabOptContract defines all failure modes for emitting
// Prometheus metrics from a single contiguous per-scrape []goroutineFrozenMetric
// slab in Registry.collectWithDescriptors before implementation:
//  1. Gathering both Registry and CollectorWithConstLabels through a real
//     prometheus.Registry produces exact metric families, labels, types, and
//     values (including TaskKindPool metrics).
//  2. Concurrent scrapes under -race never race or alias slab elements.
//  3. Collect + Write across all catalog tasks allocates dramatically fewer
//     objects than per-metric interface boxing + per-metric Write allocations.
func TestRegistryCollectSlabOptContract(t *testing.T) {
	reg := New()
	unregisterPool, err := reg.RegisterPool(TaskAppDetachedWorkqueue, func() PoolStats {
		return PoolStats{
			Goroutines:    3,
			BusyTasks:     2,
			Capacity:      16,
			QueueCapacity: 64,
			QueueDepth:    5,
			RejectedTotal: 7,
		}
	})
	require.NoError(t, err)
	defer unregisterPool()

	// 1. Gather via real prometheus.Registry for both direct Registry and CollectorWithConstLabels.
	for _, tc := range []struct {
		name      string
		collector prometheus.Collector
		wantConst string
	}{
		{name: "direct", collector: reg},
		{name: "const_labels", collector: reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "1"}), wantConst: "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			promReg := prometheus.NewRegistry()
			require.NoError(t, promReg.Register(tc.collector))
			families, err := promReg.Gather()
			require.NoError(t, err)
			require.NotEmpty(t, families)

			byName := make(map[string]*dto.MetricFamily, len(families))
			for _, fam := range families {
				byName[fam.GetName()] = fam
			}
			for _, expected := range []string{
				"wukongim_goroutines_active",
				"wukongim_goroutines_started_total",
				"wukongim_goroutines_panics_total",
				"wukongim_goroutine_pool_busy_tasks",
				"wukongim_goroutine_pool_capacity",
				"wukongim_goroutine_pool_queue_capacity",
				"wukongim_goroutine_pool_queue_depth",
				"wukongim_goroutine_pool_rejected_total",
			} {
				fam, ok := byName[expected]
				require.True(t, ok, "missing metric family %s", expected)
				require.NotEmpty(t, fam.GetMetric())
				if tc.wantConst != "" {
					found := false
					for _, lp := range fam.GetMetric()[0].GetLabel() {
						if lp.GetName() == "node_id" && lp.GetValue() == tc.wantConst {
							found = true
							break
						}
					}
					require.True(t, found, "family %s missing const label node_id=%s", expected, tc.wantConst)
				}
			}

			// Verify pool metric values match registered snapshot.
			findPoolValue := func(famName string) float64 {
				for _, m := range byName[famName].GetMetric() {
					for _, lp := range m.GetLabel() {
						if lp.GetName() == "task" && lp.GetValue() == "detached_workqueue" {
							if m.Counter != nil {
								return m.Counter.GetValue()
							}
							if m.Gauge != nil {
								return m.Gauge.GetValue()
							}
						}
					}
				}
				t.Fatalf("task detached_workqueue not found in family %s", famName)
				return 0
			}
			require.Equal(t, 2.0, findPoolValue("wukongim_goroutine_pool_busy_tasks"))
			require.Equal(t, 16.0, findPoolValue("wukongim_goroutine_pool_capacity"))
			require.Equal(t, 64.0, findPoolValue("wukongim_goroutine_pool_queue_capacity"))
			require.Equal(t, 5.0, findPoolValue("wukongim_goroutine_pool_queue_depth"))
			require.Equal(t, 7.0, findPoolValue("wukongim_goroutine_pool_rejected_total"))
		})
	}

	// 2. Concurrent scrapes under -race must not race or corrupt DTOs.
	t.Run("concurrent_scrapes_under_race", func(t *testing.T) {
		col := reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "2"})
		var wg sync.WaitGroup
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ch := make(chan prometheus.Metric, 512)
				for range 20 {
					col.Collect(ch)
					var out dto.Metric
					for len(ch) > 0 {
						m := <-ch
						out = dto.Metric{}
						if err := m.Write(&out); err != nil {
							t.Errorf("Write error: %v", err)
						}
					}
				}
			}()
		}
		wg.Wait()
	})

	// 3. Collect + Write allocation budget: slab eliminates per-metric boxing + Write allocs.
	t.Run("slab_eliminates_per_metric_boxing_and_write_allocs", func(t *testing.T) {
		if raceEnabled {
			t.Skip("alloc count check disabled under -race")
		}
		col := reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "1"})
		ch := make(chan prometheus.Metric, 1024)
		// Count total emitted metrics first.
		col.Collect(ch)
		metricCount := len(ch)
		for len(ch) > 0 {
			<-ch
		}
		require.Greater(t, metricCount, 50, "expected catalog to emit >50 metrics")

		var out dto.Metric
		allocs := testing.AllocsPerRun(50, func() {
			col.Collect(ch)
			for len(ch) > 0 {
				m := <-ch
				out = dto.Metric{}
				_ = m.Write(&out)
			}
		})
		// Before optimization: 2 allocs per metric (1 value boxing + 1 dto wrapper)
		// = >2*metricCount allocs/scrape (>200+ allocs). With a single per-scrape
		// slab, Collect + Write stays strictly below metricCount/2 (only Snapshot
		// slices + 1 metric slab).
		maxAllowed := float64(metricCount) / 2.0
		if allocs >= maxAllowed {
			t.Fatalf("Collect+Write across %d metrics allocs = %.1f/scrape, want < %.1f (single slab)", metricCount, allocs, maxAllowed)
		}
	})
}
