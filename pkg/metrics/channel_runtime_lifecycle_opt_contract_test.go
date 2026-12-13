package metrics

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func gatherGaugeValue(t *testing.T, reg *prometheus.Registry, metricName string, wantLabels map[string]string) (float64, bool) {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, fam := range families {
		if fam.GetName() != metricName {
			continue
		}
		for _, m := range fam.GetMetric() {
			if labelsMatch(m.GetLabel(), wantLabels) {
				return m.GetGauge().GetValue(), true
			}
		}
	}
	return 0, false
}

// TestChannelRuntimeLifecycleMetricsCacheOptContract verifies failure modes for
// cached ObserveRuntimeLoad, ObserveRuntimeEviction, SetChannelRuntimeCount, and
// SetFollowerParkedCount series:
//  1. Zero-observation exposition semantics: no series emitted before first call.
//  2. Known roles ("leader", "follower", "learner") and custom labels update exact
//     Prometheus counters/gauges.
//  3. Concurrent calls across multiple goroutines are race-free and exact.
//  4. Nil receiver is a safe no-op.
//  5. Steady-state hot calls allocate zero objects.
func TestChannelRuntimeLifecycleMetricsCacheOptContract(t *testing.T) {
	var nilCh *ChannelRuntimeMetrics
	nilCh.ObserveRuntimeLoad("leader")
	nilCh.ObserveRuntimeEviction("leader", "idle")
	nilCh.SetChannelRuntimeCount(0, "leader", 1)
	nilCh.SetFollowerParkedCount(0, 1)

	reg := prometheus.NewRegistry()
	chm := newChannelRuntimeMetrics(reg, nil)

	// Failure mode 1: leader/follower runtime_load & idle/bench evictions are
	// pre-materialized at zero; unseen custom/gauge labels remain unmaterialized.
	v0, exists := gatherCounterValue(t, reg, "wukongim_channelv2_runtime_load_total", map[string]string{"role": "leader"})
	require.True(t, exists, "leader runtime_load_total must stay pre-materialized at zero")
	require.Equal(t, 0.0, v0)
	_, exists = gatherCounterValue(t, reg, "wukongim_channelv2_runtime_load_total", map[string]string{"role": "custom_role"})
	require.False(t, exists, "custom_role must not materialize before first observation")
	_, exists = gatherGaugeValue(t, reg, "wukongim_channelv2_active_runtimes", map[string]string{"reactor_id": "0", "role": "leader"})
	require.False(t, exists, "active_runtimes must not materialize before first observation")
	_, exists = gatherGaugeValue(t, reg, "wukongim_channelv2_follower_parked", map[string]string{"reactor_id": "0"})
	require.False(t, exists, "follower_parked must not materialize before first observation")

	// Failure mode 2 & 3: concurrent updates preserve exact totals & values.
	const workers = 8
	const perWorker = 500
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				chm.ObserveRuntimeLoad("leader")
				chm.ObserveRuntimeLoad("follower")
				chm.ObserveRuntimeLoad("learner")
				chm.ObserveRuntimeLoad("custom_role")
				chm.ObserveRuntimeEviction("leader", "idle")
				chm.ObserveRuntimeEviction("follower", "lru")
				chm.SetChannelRuntimeCount(id%2, "leader", j)
				chm.SetFollowerParkedCount(id%2, j)
			}
		}(i)
	}
	wg.Wait()

	want := float64(workers * perWorker)
	for _, role := range []string{"leader", "follower", "learner", "custom_role"} {
		v, ok := gatherCounterValue(t, reg, "wukongim_channelv2_runtime_load_total", map[string]string{"role": role})
		require.True(t, ok, "missing runtime_load_total for role %s", role)
		require.Equal(t, want, v)
	}
	v, ok := gatherCounterValue(t, reg, "wukongim_channelv2_runtime_eviction_total", map[string]string{"role": "leader", "reason": "idle"})
	require.True(t, ok)
	require.Equal(t, want, v)
	v, ok = gatherCounterValue(t, reg, "wukongim_channelv2_runtime_eviction_total", map[string]string{"role": "follower", "reason": "lru"})
	require.True(t, ok)
	require.Equal(t, want, v)

	chm.SetChannelRuntimeCount(0, "leader", 17)
	g, ok := gatherGaugeValue(t, reg, "wukongim_channelv2_active_runtimes", map[string]string{"reactor_id": "0", "role": "leader"})
	require.True(t, ok)
	require.Equal(t, 17.0, g)

	chm.SetFollowerParkedCount(1, 9)
	g, ok = gatherGaugeValue(t, reg, "wukongim_channelv2_follower_parked", map[string]string{"reactor_id": "1"})
	require.True(t, ok)
	require.Equal(t, 9.0, g)

	// Failure mode 5: steady-state calls allocate zero objects.
	require.Equal(t, 0.0, testing.AllocsPerRun(1000, func() {
		chm.ObserveRuntimeLoad("leader")
	}), "ObserveRuntimeLoad(leader) must not allocate")
	require.Equal(t, 0.0, testing.AllocsPerRun(1000, func() {
		chm.ObserveRuntimeLoad("follower")
	}), "ObserveRuntimeLoad(follower) must not allocate")
	require.Equal(t, 0.0, testing.AllocsPerRun(1000, func() {
		chm.ObserveRuntimeLoad("custom_role")
	}), "ObserveRuntimeLoad(custom) must not allocate")
	require.Equal(t, 0.0, testing.AllocsPerRun(1000, func() {
		chm.ObserveRuntimeEviction("leader", "idle")
	}), "ObserveRuntimeEviction must not allocate")
	require.Equal(t, 0.0, testing.AllocsPerRun(1000, func() {
		chm.SetChannelRuntimeCount(0, "leader", 17)
	}), "SetChannelRuntimeCount must not allocate")
	require.Equal(t, 0.0, testing.AllocsPerRun(1000, func() {
		chm.SetFollowerParkedCount(1, 9)
	}), "SetFollowerParkedCount must not allocate")
}

func BenchmarkChannelRuntimeLifecycleMetrics(b *testing.B) {
	reg := prometheus.NewRegistry()
	chm := newChannelRuntimeMetrics(reg, nil)
	chm.ObserveRuntimeLoad("leader")
	chm.ObserveRuntimeEviction("leader", "idle")
	chm.SetChannelRuntimeCount(0, "leader", 1)
	chm.SetFollowerParkedCount(0, 1)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		chm.ObserveRuntimeLoad("leader")
		chm.ObserveRuntimeEviction("leader", "idle")
		chm.SetChannelRuntimeCount(0, "leader", i)
		chm.SetFollowerParkedCount(0, i)
	}
}
