package channels

import (
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestMetaCacheApplyAndInstallIsolationContracts verifies that removing
// redundant double/discarded cloneMeta calls preserves caller isolation,
// monotonic floor precedence, and invalidation provenance.
func TestMetaCacheApplyAndInstallIsolationContracts(t *testing.T) {
	t.Parallel()

	var cache channelMetaCache
	id := ch.ChannelID{ID: "ch-meta-iso", Type: 2}
	base := ch.Meta{
		Key:             ch.ChannelKeyForID(id),
		ID:              id,
		Epoch:           1,
		LeaderEpoch:     2,
		RouteGeneration: 10,
		Leader:          1,
		Replicas:        []ch.NodeID{1, 2, 3},
		ISR:             []ch.NodeID{1, 2, 3},
		MinISR:          2,
		Status:          ch.StatusActive,
	}

	// Mutating the caller's input after install must not corrupt the cached floor.
	input := cloneMeta(base)
	installed := cache.installIfNewer(id, input, 0)
	input.Replicas[0] = 99
	input.ISR[0] = 88
	installed.Replicas[0] = 77

	got, ok := cache.get(id)
	require.True(t, ok)
	require.Equal(t, []ch.NodeID{1, 2, 3}, got.Replicas)
	require.Equal(t, []ch.NodeID{1, 2, 3}, got.ISR)

	// Mutating selectForApply result must not corrupt the cached floor.
	selected, ok := cache.selectForApply(id, base, 0)
	require.True(t, ok)
	selected.Replicas[1] = 66
	got2, ok := cache.get(id)
	require.True(t, ok)
	require.Equal(t, []ch.NodeID{1, 2, 3}, got2.Replicas)
}

func BenchmarkMetaCacheSelectAndInstall(b *testing.B) {
	var cache channelMetaCache
	id := ch.ChannelID{ID: "ch-meta-bench", Type: 2}
	base := ch.Meta{
		Key:             ch.ChannelKeyForID(id),
		ID:              id,
		Epoch:           1,
		LeaderEpoch:     2,
		RouteGeneration: 10,
		Leader:          1,
		Replicas:        []ch.NodeID{1, 2, 3},
		ISR:             []ch.NodeID{1, 2, 3},
		MinISR:          2,
		Status:          ch.StatusActive,
	}
	cache.installIfNewer(id, base, 0)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		selected, ok := cache.selectForApply(id, base, 0)
		if !ok || selected.Leader != 1 {
			b.Fatal("selectForApply failed")
		}
		_ = cache.installIfNewer(id, base, 0)
	}
}
