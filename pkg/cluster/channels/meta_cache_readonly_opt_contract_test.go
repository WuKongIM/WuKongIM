package channels

import (
	"context"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

func TestMetaCacheReadOnlyApplyOptContract(t *testing.T) {
	id := ch.ChannelID{ID: "meta-readonly-opt", Type: 1}
	key := ch.ChannelKeyForID(id)
	base := ch.Meta{
		ID:              id,
		Key:             key,
		Epoch:           3,
		LeaderEpoch:     2,
		RouteGeneration: 1,
		Leader:          1,
		Replicas:        []ch.NodeID{1, 2, 3},
		ISR:             []ch.NodeID{1, 2, 3},
		MinISR:          2,
		Status:          ch.StatusActive,
	}

	t.Run("public_get_isolates_caller_mutations_from_cached_floor", func(t *testing.T) {
		cache := &channelMetaCache{}
		_ = cache.installIfNewer(id, base, 0)

		got, ok := cache.get(id)
		require.True(t, ok)
		got.Replicas[0] = 99
		got.ISR[0] = 88

		again, ok := cache.getReadOnly(id)
		require.True(t, ok)
		require.Equal(t, []ch.NodeID{1, 2, 3}, again.Replicas)
		require.Equal(t, []ch.NodeID{1, 2, 3}, again.ISR)
	})

	t.Run("select_for_apply_readonly_preserves_stale_rejection_and_newer_cloning", func(t *testing.T) {
		cache := &channelMetaCache{}
		_ = cache.installIfNewer(id, base, 0)

		// Equal version hits cached immutable floor without cloning.
		selected, usedFloor, ok := cache.selectForApplyReadOnly(id, base, 0)
		require.True(t, ok)
		require.True(t, usedFloor)
		require.Equal(t, []ch.NodeID{1, 2, 3}, selected.Replicas)

		// Invalidate and ensure stale pre-invalidation read is rejected.
		require.True(t, cache.invalidateAuthority(id, base.Leader, base.Epoch, base.LeaderEpoch, base.RouteGeneration))
		_, _, ok = cache.selectForApplyReadOnly(id, base, 0)
		require.False(t, ok)

		// Newer candidate does not report usedFloor and clones cleanly.
		newer := base
		newer.Epoch = 4
		newer.Replicas = []ch.NodeID{1, 2, 4}
		newer.ISR = []ch.NodeID{1, 2, 4}
		_, readStarted, pinned := cache.pin(id)
		require.True(t, pinned)
		defer cache.unpin(id)
		selectedNew, usedFloorNew, ok := cache.selectForApplyReadOnly(id, newer, readStarted)
		require.True(t, ok)
		require.False(t, usedFloorNew)
		// Mutating caller's slice must not affect selectedNew.
		newer.Replicas[2] = 77
		require.Equal(t, []ch.NodeID{1, 2, 4}, selectedNew.Replicas)
	})
}

func BenchmarkSelectForApplyHotCached(b *testing.B) {
	id := ch.ChannelID{ID: "meta-readonly-bench", Type: 1}
	meta := ch.Meta{
		ID:              id,
		Key:             ch.ChannelKeyForID(id),
		Epoch:           3,
		LeaderEpoch:     2,
		RouteGeneration: 1,
		Leader:          1,
		Replicas:        []ch.NodeID{1, 2, 3},
		ISR:             []ch.NodeID{1, 2, 3},
		MinISR:          2,
		Status:          ch.StatusActive,
	}
	cache := &channelMetaCache{}
	_ = cache.installIfNewer(id, meta, 0)

	b.Run("get_and_select_readonly", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			m, hit := cache.getReadOnly(id)
			if !hit {
				b.Fatal("miss")
			}
			_, _, ok := cache.selectForApplyReadOnly(id, m, 0)
			if !ok {
				b.Fatal("rejected")
			}
		}
	})

	b.Run("get_and_select_cloned", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			m, hit := cache.get(id)
			if !hit {
				b.Fatal("miss")
			}
			cand := cloneMeta(m)
			_, ok := cache.selectForApplyOwned(id, cand, 0)
			if !ok {
				b.Fatal("rejected")
			}
		}
	})
	_ = context.Background()
}
