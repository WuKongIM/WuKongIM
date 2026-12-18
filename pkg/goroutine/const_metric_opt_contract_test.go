package goroutine

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

// TestGoroutineConstMetricWriteFusedOptContract defines the failure modes for
// fusing dto.Counter/dto.Gauge + float64 value allocation in goroutineConstMetric.Write:
//  1. CounterValue and GaugeValue populate exact dto.Metric values and labels.
//  2. Repeated calls produce independent value pointers (mutating one dto.Metric
//     does not mutate a sibling metric).
//  3. Write incurs <= 1 alloc/op (down from 2 allocs/op: separate float64 + dto struct).
func TestGoroutineConstMetricWriteFusedOptContract(t *testing.T) {
	labels := []*dto.LabelPair{{}}
	cm := goroutineConstMetric{labels: labels, valType: prometheus.CounterValue, value: 42.5}
	gm := goroutineConstMetric{labels: labels, valType: prometheus.GaugeValue, value: 17.25}

	var outC1, outC2, outG1, outG2 dto.Metric
	require.NoError(t, cm.Write(&outC1))
	require.NoError(t, cm.Write(&outC2))
	require.NotNil(t, outC1.Counter)
	require.Equal(t, 42.5, outC1.Counter.GetValue())
	*outC1.Counter.Value = 999
	require.Equal(t, 42.5, outC2.Counter.GetValue(), "separate Write calls must not alias value pointers")

	require.NoError(t, gm.Write(&outG1))
	require.NoError(t, gm.Write(&outG2))
	require.NotNil(t, outG1.Gauge)
	require.Equal(t, 17.25, outG1.Gauge.GetValue())
	*outG1.Gauge.Value = -1
	require.Equal(t, 17.25, outG2.Gauge.GetValue(), "separate Write calls must not alias value pointers")

	if !raceEnabled {
		var out dto.Metric
		cAllocs := testing.AllocsPerRun(100, func() {
			out = dto.Metric{}
			_ = cm.Write(&out)
		})
		if cAllocs > 1 {
			t.Fatalf("goroutineConstMetric.Write(Counter) allocs = %.1f/op, want <= 1", cAllocs)
		}
		gAllocs := testing.AllocsPerRun(100, func() {
			out = dto.Metric{}
			_ = gm.Write(&out)
		})
		if gAllocs > 1 {
			t.Fatalf("goroutineConstMetric.Write(Gauge) allocs = %.1f/op, want <= 1", gAllocs)
		}
	}
}
