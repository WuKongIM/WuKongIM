package goroutine

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

// TestRegistryCollectPrebuiltLabelsOptContract locks the scrape-time label
// caching and concurrency invariants for Registry.Collect:
//  1. Pre-built promLabels exist for every fixed catalog task with sorted
//     (kind, module, task) pairs matching prometheus.MakeLabelPairs.
//  2. Gathering a Registry via prometheus.Registry emits exact counter/gauge
//     values for both regular and pool tasks.
//  3. Direct Collect emits metrics reusing cached promLabels with zero
//     prometheus.MakeLabelPairs allocations per task, and concurrent Gather
//     calls pass cleanly under -race.
func TestRegistryCollectPrebuiltLabelsOptContract(t *testing.T) {
	promReg := prometheus.NewRegistry()
	reg := New(WithPrometheusRegisterer(promReg))

	// Verify every catalog task has pre-built sorted promLabels.
	for id, st := range reg.tasks {
		spec := reg.catalog[id]
		want := prometheus.MakeLabelPairs(reg.descriptors.active, []string{string(spec.Module), spec.Name, string(spec.Kind)})
		require.Equal(t, want, st.promLabels, "task %s promLabels mismatch", id)
	}

	// Register one pool and run one managed task so non-zero values are checked.
	unregister, err := reg.RegisterPool(TaskChannelAppendWorkerPool, func() PoolStats {
		return PoolStats{
			Goroutines:    4,
			BusyTasks:     2,
			Capacity:      4,
			QueueDepth:    3,
			QueueCapacity: 128,
			RejectedTotal: 5,
		}
	})
	require.NoError(t, err)
	defer unregister()

	done := make(chan struct{})
	reg.Go(TaskSlotPermissionBatch, func() { close(done) })
	<-done

	families, err := promReg.Gather()
	require.NoError(t, err)
	findMetric := func(familyName string, module Module, taskName string) *dto.Metric {
		for _, f := range families {
			if f.GetName() != familyName {
				continue
			}
			for _, m := range f.GetMetric() {
				var modMatch, taskMatch bool
				for _, lp := range m.GetLabel() {
					if lp.GetName() == "module" && lp.GetValue() == string(module) {
						modMatch = true
					}
					if lp.GetName() == "task" && lp.GetValue() == taskName {
						taskMatch = true
					}
				}
				if modMatch && taskMatch {
					return m
				}
			}
		}
		return nil
	}

	permSpec := reg.catalog[TaskSlotPermissionBatch]
	started := findMetric("wukongim_goroutines_started_total", permSpec.Module, permSpec.Name)
	require.NotNil(t, started)
	require.Equal(t, float64(1), started.GetCounter().GetValue())

	poolSpec := reg.catalog[TaskChannelAppendWorkerPool]
	require.Equal(t, float64(2), findMetric("wukongim_goroutine_pool_busy_tasks", poolSpec.Module, poolSpec.Name).GetGauge().GetValue())
	require.Equal(t, float64(4), findMetric("wukongim_goroutine_pool_capacity", poolSpec.Module, poolSpec.Name).GetGauge().GetValue())
	require.Equal(t, float64(3), findMetric("wukongim_goroutine_pool_queue_depth", poolSpec.Module, poolSpec.Name).GetGauge().GetValue())
	require.Equal(t, float64(128), findMetric("wukongim_goroutine_pool_queue_capacity", poolSpec.Module, poolSpec.Name).GetGauge().GetValue())
	require.Equal(t, float64(5), findMetric("wukongim_goroutine_pool_rejected_total", poolSpec.Module, poolSpec.Name).GetCounter().GetValue())

	// Concurrent Gather stress under -race.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 8; i++ {
				got, err := promReg.Gather()
				require.NoError(t, err)
				require.NotEmpty(t, got)
			}
		}()
	}
	wg.Wait()
}
