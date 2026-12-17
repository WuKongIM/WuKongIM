package proxy

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSendPermissionScalePoolOptContract defines failure modes for scaling the
// send-permission string intern table and result-slice pool under 6,000+ QPS
// high-cardinality workloads (14,000+ active UIDs/channels and >64 concurrent
// cohort members):
//  1. Warming 14,000 distinct UID + ChannelID identities must sustain >= 95%
//     intern cache hit rate (no direct-mapped 8192-slot thrashing).
//  2. Acquiring and releasing 256 simultaneous PermissionMetadataReadResult
//     slices must retain all 256 slices in the Store pool (not drop past 64)
//     and drain completely to 0 on CloseSendPermissionReads.
func TestSendPermissionScalePoolOptContract(t *testing.T) {
	t.Run("high_cardinality_14k_intern_avoids_thrashing", func(t *testing.T) {
		const uidCount = 4000
		const chCount = 10000
		uids := make([]string, uidCount)
		for i := range uids {
			uids[i] = fmt.Sprintf("u-scale-intern-%05d", i)
		}
		channels := make([]string, chCount)
		for i := range channels {
			channels[i] = fmt.Sprintf("g-scale-intern-%05d", i)
		}

		// Two-hit admission warmup across all 14,000 distinct identities.
		for pass := 0; pass < 2; pass++ {
			for _, u := range uids {
				_, _ = internPermissionReadString(u)
			}
			for _, c := range channels {
				_, _ = internPermissionReadString(c)
			}
		}

		// Measure steady-state cache hit rate across all 14,000 warmed strings.
		hits := 0
		total := uidCount + chCount
		for _, u := range uids {
			if got, ok := internPermissionReadString(u); ok && got == u {
				hits++
			}
		}
		for _, c := range channels {
			if got, ok := internPermissionReadString(c); ok && got == c {
				hits++
			}
		}
		hitRate := float64(hits) / float64(total)
		require.GreaterOrEqual(t, hitRate, 0.95,
			"14,000-key intern hit rate = %.2f%% (%d/%d), want >= 95%%", hitRate*100, hits, total)
	})

	t.Run("result_slice_pool_retains_256_concurrent_members_and_drains", func(t *testing.T) {
		store := &Store{}
		const concurrent = 256
		held := make([][]PermissionMetadataReadResult, concurrent)
		for i := 0; i < concurrent; i++ {
			held[i] = store.acquirePermissionResultSlice(4)
			require.Len(t, held[i], 4)
		}
		for i := 0; i < concurrent; i++ {
			store.releasePermissionResultSlice(held[i])
			held[i] = nil
		}
		store.permissionCohortMu.Lock()
		pooled := len(store.permissionResultSlices)
		store.permissionCohortMu.Unlock()
		require.GreaterOrEqual(t, pooled, concurrent,
			"permissionResultSlices dropped slices below 256 concurrent members (got %d)", pooled)

		store.CloseSendPermissionReads()
		store.permissionCohortMu.Lock()
		afterClose := len(store.permissionResultSlices)
		store.permissionCohortMu.Unlock()
		require.Equal(t, 0, afterClose)
	})
}
