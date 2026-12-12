package metrics

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

func gatherCounterValue(t *testing.T, reg *prometheus.Registry, metricName string, wantLabels map[string]string) (float64, bool) {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)
	for _, fam := range families {
		if fam.GetName() != metricName {
			continue
		}
		for _, m := range fam.GetMetric() {
			if labelsMatch(m.GetLabel(), wantLabels) {
				return m.GetCounter().GetValue(), true
			}
		}
	}
	return 0, false
}

func labelsMatch(got []*dto.LabelPair, want map[string]string) bool {
	matched := 0
	for _, lp := range got {
		if v, ok := want[lp.GetName()]; ok {
			if lp.GetValue() != v {
				return false
			}
			matched++
		}
	}
	return matched == len(want)
}

// TestHotMetricsSeriesCacheOptContract verifies all failure modes for cached
// DiagnosticsMetrics and ChannelRuntimeMetrics.ObserveMetaCache series:
//  1. Zero-observation exposition semantics: no series is emitted before first
//     RecordDropped / RecordEvent / ObserveMetaCache call.
//  2. Both common and arbitrary/unseen label values increment exact counters.
//  3. Concurrent calls across multiple goroutines are race-free and exact.
//  4. Nil receivers are safe no-ops.
//  5. Steady-state hot calls allocate zero objects.
func TestHotMetricsSeriesCacheOptContract(t *testing.T) {
	var nilDiag *DiagnosticsMetrics
	nilDiag.RecordDropped("sampled_out")
	nilDiag.RecordEvent("gateway_messages_send", "ok")
	var nilCh *ChannelRuntimeMetrics
	nilCh.ObserveMetaCache("hit")

	reg := prometheus.NewRegistry()
	diag := newDiagnosticsMetrics(reg, nil)
	chm := newChannelRuntimeMetrics(reg, nil)

	// Failure mode 1: no series before first observation.
	_, exists := gatherCounterValue(t, reg, "wukongim_diagnostics_events_dropped_total", map[string]string{"reason": "sampled_out"})
	require.False(t, exists, "sampled_out series must not materialize before first observation")
	_, exists = gatherCounterValue(t, reg, "wukongim_diagnostics_events_recorded_total", map[string]string{"stage": "send", "result": "ok"})
	require.False(t, exists, "recorded series must not materialize before first observation")
	_, exists = gatherCounterValue(t, reg, "wukongim_channelv2_meta_cache_total", map[string]string{"result": "hit"})
	require.False(t, exists, "meta_cache hit series must not materialize before first observation")

	// Failure mode 2 & 3: concurrent known + custom labels preserve exact totals.
	const workers = 8
	const perWorker = 500
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				diag.RecordDropped("sampled_out")
				diag.RecordDropped("custom_reason")
				diag.RecordEvent("send", "ok")
				chm.ObserveMetaCache("hit")
				chm.ObserveMetaCache("miss")
				chm.ObserveMetaCache("stale")
			}
		}(i)
	}
	wg.Wait()

	want := float64(workers * perWorker)
	v, ok := gatherCounterValue(t, reg, "wukongim_diagnostics_events_dropped_total", map[string]string{"reason": "sampled_out"})
	require.True(t, ok)
	require.Equal(t, want, v)
	v, ok = gatherCounterValue(t, reg, "wukongim_diagnostics_events_dropped_total", map[string]string{"reason": "custom_reason"})
	require.True(t, ok)
	require.Equal(t, want, v)
	v, ok = gatherCounterValue(t, reg, "wukongim_diagnostics_events_recorded_total", map[string]string{"stage": "send", "result": "ok"})
	require.True(t, ok)
	require.Equal(t, want, v)
	for _, res := range []string{"hit", "miss", "stale"} {
		v, ok = gatherCounterValue(t, reg, "wukongim_channelv2_meta_cache_total", map[string]string{"result": res})
		require.True(t, ok)
		require.Equal(t, want, v)
	}

	// Failure mode 5: steady-state calls allocate zero objects.
	allocsDropped := testing.AllocsPerRun(1000, func() {
		diag.RecordDropped("sampled_out")
	})
	require.Equal(t, 0.0, allocsDropped, "RecordDropped steady-state must not allocate")
	allocsRecorded := testing.AllocsPerRun(1000, func() {
		diag.RecordEvent("send", "ok")
	})
	require.Equal(t, 0.0, allocsRecorded, "RecordEvent steady-state must not allocate")
	allocsMeta := testing.AllocsPerRun(1000, func() {
		chm.ObserveMetaCache("hit")
	})
	require.Equal(t, 0.0, allocsMeta, "ObserveMetaCache steady-state must not allocate")
}
