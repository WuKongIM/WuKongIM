package metrics

import (
	"sync/atomic"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/require"
)

// TestPresenceRecoveryCachedScrapeOptContract defines all failure modes for
// cached immutable metric reuse in presenceRecoveryCollector:
//  1. Unchanged PresenceRecoverySnapshot scrapes reuse cached prometheus.Metric
//     instances with 0 heap allocations per Collect call (down from 29
//     MustNewConstMetric allocations per scrape).
//  2. Any field mutation on PresenceRecoverySnapshot or SetRecoverySnapshot(nil)
//     immediately refreshes the emitted metric values without stale reads.
//  3. Pointer-backed runtimePressureQueueSeries entries preserve exact scrape
//     values across lazy series registration and updates.
func TestPresenceRecoveryCachedScrapeOptContract(t *testing.T) {
	reg := New(1, "node-1")

	var current atomic.Value
	snap1 := PresenceRecoverySnapshot{
		ResultCensusEnabled:         true,
		QueuedCalls:                 3,
		ActiveBatches:               2,
		ResultCalls:                 5,
		Members:                     7,
		FencedUIDs:                  11,
		OwnedUIDBytes:               256,
		ResultLimited:               true,
		ExecutionLimited:            false,
		BatchesTotal:                13,
		BatchCallsTotal:             17,
		BatchUIDsTotal:              19,
		BatchCallsHighWater:         4,
		BatchUIDsHighWater:          8,
		ResultRows:                  23,
		ResultDecodedBytes:          1024,
		PageRows:                    29,
		PageDecodedBytes:            2048,
		ResultRowsHighWater:         31,
		ResultDecodedBytesHighWater: 4096,
		PageRowsHighWater:           37,
		PageDecodedBytesHighWater:   8192,
		DecodedBytesHighWater:       12288,
		ResultBudgetEnabled:         true,
		OwnedResultRows:             41,
		OwnedResultBytes:            16384,
		OwnedResultRowsHighWater:    43,
		OwnedResultBytesHighWater:   32768,
		ResultBudgetRejected:        2,
	}
	current.Store(snap1)
	reg.Presence.SetRecoverySnapshot(func() PresenceRecoverySnapshot {
		return current.Load().(PresenceRecoverySnapshot)
	})

	ch := make(chan prometheus.Metric, 32)
	drainValues := func() map[string]float64 {
		reg.Presence.recovery.Collect(ch)
		out := make(map[string]float64, 29)
		for len(ch) > 0 {
			m := <-ch
			var pb dto.Metric
			require.NoError(t, m.Write(&pb))
			desc := m.Desc().String()
			if pb.Gauge != nil {
				out[desc] = pb.Gauge.GetValue()
			} else if pb.Counter != nil {
				out[desc] = pb.Counter.GetValue()
			}
		}
		return out
	}

	first := drainValues()
	require.Len(t, first, 29)

	// Batched Collect calls on unchanged snapshot must allocate 0 heap objects.
	const batchRuns = 10
	totalAllocs := testing.AllocsPerRun(25, func() {
		for i := 0; i < batchRuns; i++ {
			reg.Presence.recovery.Collect(ch)
			for len(ch) > 0 {
				<-ch
			}
		}
	})
	require.Equal(t, float64(0), totalAllocs,
		"unchanged PresenceRecoverySnapshot Collect must reuse cached ConstMetrics with 0 allocations")

	// Mutating snapshot fields immediately updates emitted metrics.
	snap2 := snap1
	snap2.QueuedCalls = 99
	snap2.BatchesTotal = 101
	snap2.ResultBudgetRejected = 7
	current.Store(snap2)

	second := drainValues()
	require.NotEqual(t, first, second, "mutated snapshot must refresh emitted metrics")

	// Resetting snapshot provider to nil must emit all-zero metrics.
	reg.Presence.SetRecoverySnapshot(nil)
	zeros := drainValues()
	for desc, v := range zeros {
		require.Zero(t, v, "nil snapshot provider must emit 0 for %s", desc)
	}

	// Verify RuntimePressureMetrics lazy queue registration and updates preserve exact values.
	reg.RuntimePressure.SetQueue("channel", "peer", "urgent", "high", RuntimePressureQueueObservation{
		Depth: 5, Capacity: 64, Bytes: 512, BytesCapacity: 4096,
	})
	reg.RuntimePressure.SetQueue("channel", "peer", "trailing", "low", RuntimePressureQueueObservation{
		Depth: 2, Capacity: 128, Bytes: 256, BytesCapacity: 8192,
	})
	reg.RuntimePressure.SetQueueDepth("channel", "peer", "urgent", "high", 9)

	families, err := reg.Gather()
	require.NoError(t, err)
	foundDepth9 := false
	for _, fam := range families {
		if fam.GetName() == "wukongim_runtime_pool_queue_depth" {
			for _, m := range fam.Metric {
				if m.GetGauge().GetValue() == 9 {
					foundDepth9 = true
				}
			}
		}
	}
	require.True(t, foundDepth9, "updated queue depth must be visible in Gather()")
}
