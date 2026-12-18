package metrics

import (
	"sync"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

// TestStoragePebbleMetricsSeriesOptContract defines all failure modes for
// pre-resolving per-store Pebble gauge series in StorageMetrics.SetPebbleMetrics:
//  1. Empty store name maps to "unknown", known stores ("meta", "message", "raft")
//     and arbitrary dynamic store names all update the exact same Prometheus series.
//  2. Concurrent updates across multiple stores remain race-free.
//  3. Warm SetPebbleMetrics allocates 0 objects/op (down from 44+ WithLabelValues allocs).
func TestStoragePebbleMetricsSeriesOptContract(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := newStorageMetrics(reg, prometheus.Labels{"node_id": "1", "node_name": "node-1"})

	obs := StoragePebbleObservation{
		DiskSpaceUsageBytes:            12345,
		ReadAmplification:              3,
		BlockCacheSizeBytes:            4096,
		BlockCacheHits:                 99,
		BlockCacheMisses:               11,
		MemTableReservedSizeBytes:      2048,
		MemTableSizeBytes:              1024,
		MemTableCount:                  2,
		WALFiles:                       4,
		WALSizeBytes:                   8192,
		WALPhysicalSizeBytes:           8192,
		WALBytesIn:                     4000,
		WALBytesWritten:                4100,
		SSTableSizeBytes:               16384,
		FlushBytesWritten:              512,
		CompactionBytesRead:            600,
		CompactionBytesWritten:         550,
		FlushCount:                     7,
		FlushesInProgress:              1,
		CompactionCount:                8,
		CompactionEstimatedDebtBytes:   128,
		CompactionInProgressBytes:      64,
		CompactionsInProgress:          1,
		WriteStallMemTableCount:        2,
		WriteStallL0Count:              3,
		WriteStallOtherCount:           4,
		WriteStallTotalNanos:           2_000_000_000,
		WriteStallMaxNanos:             500_000_000,
		WriteStallActive:               true,
		WALFsyncCount:                  100,
		WALFsyncSumNanos:               1_500_000_000,
		WALFsyncOver100ms:              5,
		WALFsyncOver1s:                 2,
		WALFsyncOver5s:                 1,
		DiskSlowWALEvents:              6,
		DiskSlowOtherEvents:            7,
		DiskSlowWALMaxNanos:            300_000_000,
		DiskSlowOtherMaxNanos:          400_000_000,
		SequencedExactFreshAppends:     50,
		DurablePredecessorCacheHits:    40,
		DurablePredecessorValidations:  10,
		IdempotencyNegativeFilterSkips: 30,
		IdempotencyPointReads:          20,
	}

	m.SetPebbleMetrics("meta", obs)
	m.SetPebbleMetrics("", obs)
	m.SetPebbleMetrics("custom-store", obs)

	require.Equal(t, float64(12345), testutil.ToFloat64(m.pebbleDiskUsageBytes.WithLabelValues("meta")))
	require.Equal(t, float64(12345), testutil.ToFloat64(m.pebbleDiskUsageBytes.WithLabelValues("unknown")))
	require.Equal(t, float64(12345), testutil.ToFloat64(m.pebbleDiskUsageBytes.WithLabelValues("custom-store")))
	require.Equal(t, float64(3), testutil.ToFloat64(m.pebbleWriteStalls.WithLabelValues("meta", "l0")))
	require.Equal(t, float64(1), testutil.ToFloat64(m.pebbleWriteStallActive.WithLabelValues("meta")))
	require.Equal(t, float64(5), testutil.ToFloat64(m.pebbleWALFsyncSlow.WithLabelValues("meta", "100ms")))
	require.Equal(t, float64(6), testutil.ToFloat64(m.pebbleDiskSlowEvents.WithLabelValues("meta", "wal")))
	require.Equal(t, float64(20), testutil.ToFloat64(m.messageIdempotencyPointReads.WithLabelValues("meta")))

	obs.WriteStallActive = false
	m.SetPebbleMetrics("meta", obs)
	require.Equal(t, float64(0), testutil.ToFloat64(m.pebbleWriteStallActive.WithLabelValues("meta")))

	// Concurrent updates across stores.
	var wg sync.WaitGroup
	for _, store := range []string{"meta", "message", "raft", "custom-store", ""} {
		wg.Add(1)
		go func(st string) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				m.SetPebbleMetrics(st, obs)
			}
		}(store)
	}
	wg.Wait()

	// Warm allocation contract: 0 allocs/op.
	if !raceEnabled {
		for _, store := range []string{"meta", "message", "raft", "custom-store"} {
			m.SetPebbleMetrics(store, obs)
			allocs := testing.AllocsPerRun(100, func() {
				m.SetPebbleMetrics(store, obs)
			})
			if allocs != 0 {
				t.Fatalf("warm SetPebbleMetrics(%q) allocs = %.1f/op, want 0", store, allocs)
			}
		}
	}
}
