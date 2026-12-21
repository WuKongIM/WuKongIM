package goroutine

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

// TestRegistryCollectNoSnapshotOptContract defines all failure modes for
// emitting Prometheus metrics directly from Registry's immutable catalog and
// lock-free atomics without calling Registry.Snapshot() per scrape:
//  1. Direct Collect and CollectorWithConstLabels emit exact metric values
//     matching Registry.Snapshot(), including live pools AND retiredReject
//     counters preserved after pool unregistration.
//  2. Collect + Write across the entire catalog incurs <= 3 heap allocations
//     per scrape (eliminating Snapshot's moduleMap/taskIDs/ModuleSnapshot/TaskSnapshot
//     allocations).
//  3. Concurrent scrapes + RegisterPool/unregister passes cleanly under -race.
func TestRegistryCollectNoSnapshotOptContract(t *testing.T) {
	reg := New()
	unreg1, err := reg.RegisterPool(TaskAppDetachedWorkqueue, func() PoolStats {
		return PoolStats{
			Goroutines:    4,
			BusyTasks:     3,
			Capacity:      16,
			QueueCapacity: 64,
			QueueDepth:    2,
			RejectedTotal: 5,
		}
	})
	require.NoError(t, err)
	unreg2, err := reg.RegisterPool(TaskGatewayAsyncDispatch, func() PoolStats {
		return PoolStats{
			Goroutines:    2,
			BusyTasks:     1,
			Capacity:      8,
			QueueCapacity: 32,
			QueueDepth:    1,
			RejectedTotal: 11,
		}
	})
	require.NoError(t, err)
	// Unregister pool 2 so its RejectedTotal moves into retiredReject and MUST
	// still appear in Collect metrics!
	unreg2()
	defer unreg1()

	promReg := prometheus.NewRegistry()
	require.NoError(t, promReg.Register(reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "7"})))
	families, err := promReg.Gather()
	require.NoError(t, err)

	findVal := func(famName, taskName string) float64 {
		for _, fam := range families {
			if fam.GetName() != famName {
				continue
			}
			for _, m := range fam.GetMetric() {
				for _, lp := range m.GetLabel() {
					if lp.GetName() == "task" && lp.GetValue() == taskName {
						if m.Counter != nil {
							return m.Counter.GetValue()
						}
						if m.Gauge != nil {
							return m.Gauge.GetValue()
						}
					}
				}
			}
		}
		t.Fatalf("missing metric %s for task %s", famName, taskName)
		return 0
	}
	require.Equal(t, 4.0, findVal("wukongim_goroutines_active", "detached_workqueue"))
	require.Equal(t, 3.0, findVal("wukongim_goroutine_pool_busy_tasks", "detached_workqueue"))
	require.Equal(t, 5.0, findVal("wukongim_goroutine_pool_rejected_total", "detached_workqueue"))
	require.Equal(t, 11.0, findVal("wukongim_goroutine_pool_rejected_total", "async_dispatch"))

	// Allocation budget: direct catalog emit without Snapshot() must stay <= 3 allocs/scrape!
	if !raceEnabled {
		col := reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "7"})
		ch := make(chan prometheus.Metric, 1024)
		var out dto.Metric
		allocs := testing.AllocsPerRun(50, func() {
			col.Collect(ch)
			for len(ch) > 0 {
				m := <-ch
				out = dto.Metric{}
				_ = m.Write(&out)
			}
		})
		if allocs > 3 {
			t.Fatalf("direct Collect+Write allocs = %.1f/scrape, want <= 3 (Snapshot() must not run on scrape)", allocs)
		}
	}

	// Concurrent scrape + pool register/unregister under -race.
	var wg sync.WaitGroup
	col := reg.CollectorWithConstLabels(prometheus.Labels{"node_id": "7"})
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ch := make(chan prometheus.Metric, 1024)
			var out dto.Metric
			for range 20 {
				col.Collect(ch)
				for len(ch) > 0 {
					m := <-ch
					out = dto.Metric{}
					_ = m.Write(&out)
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 20 {
			u, rerr := reg.RegisterPool(TaskGatewayAsyncAuth, func() PoolStats { return PoolStats{Goroutines: 1} })
			if rerr == nil {
				u()
			}
		}
	}()
	wg.Wait()
}
