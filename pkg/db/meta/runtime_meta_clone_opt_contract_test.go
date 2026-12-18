package meta

import (
	"context"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRuntimeMetaCloneOptContract defines all failure modes for zero-alloc
// read-only runtime-meta normalization and read-only cache-fill ownership
// transfer before implementation:
//  1. NormalizeReadOnlyChannelRuntimeMeta produces results identical to
//     NormalizeChannelRuntimeMeta for canonical, unsorted/duplicate/zero,
//     missing-RouteGeneration, and person-channel inputs, while incurring
//     0 allocs/op on already-canonical inputs.
//  2. GetChannelRuntimeMetaReadOnly cache-miss fill avoids a redundant second
//     cloneUint64SlicePair while still isolating mutable GetChannelRuntimeMeta
//     callers from the cached entry.
func TestRuntimeMetaCloneOptContract(t *testing.T) {
	cases := []ChannelRuntimeMeta{
		{
			ChannelID:           "g-canon",
			ChannelType:         2,
			ChannelEpoch:        3,
			LeaderEpoch:         4,
			RouteGeneration:     5,
			Replicas:            []uint64{1, 2, 3},
			ISR:                 []uint64{1, 2, 3},
			Leader:              1,
			MinISR:              2,
			Status:              1,
			DirectoryGeneration: 0,
		},
		{
			ChannelID:    "u1@u2",
			ChannelType:  1,
			ChannelEpoch: 2,
			LeaderEpoch:  3,
			Replicas:     []uint64{1, 2},
			ISR:          []uint64{1, 2},
			Leader:       1,
			MinISR:       1,
			Status:       1,
		},
		{
			ChannelID:    "g-unsorted",
			ChannelType:  2,
			ChannelEpoch: 1,
			LeaderEpoch:  1,
			Replicas:     []uint64{3, 0, 1, 3, 2},
			ISR:          []uint64{2, 2, 0, 1},
			Leader:       1,
			MinISR:       2,
			Status:       1,
		},
	}
	for _, tc := range cases {
		want := NormalizeChannelRuntimeMeta(tc)
		got := NormalizeReadOnlyChannelRuntimeMeta(tc)
		require.True(t, reflect.DeepEqual(want, got), "mismatch for %s: got=%+v want=%+v", tc.ChannelID, got, want)
	}

	if !raceEnabled {
		canon := cases[0]
		allocs := testing.AllocsPerRun(100, func() {
			out := NormalizeReadOnlyChannelRuntimeMeta(canon)
			if out.RouteGeneration != 5 {
				t.Fatalf("unexpected RouteGeneration=%d", out.RouteGeneration)
			}
		})
		if allocs != 0 {
			t.Fatalf("NormalizeReadOnlyChannelRuntimeMeta(canonical) allocs=%.1f/op, want 0", allocs)
		}
	}

	// Verify GetChannelRuntimeMetaReadOnly cache miss fills cache cleanly and
	// mutable GetChannelRuntimeMeta still returns isolated copies.
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx := context.Background()

	shard := db.meta.HashSlot(3)
	orig := ChannelRuntimeMeta{
		ChannelID:       "g-ro-fill",
		ChannelType:     2,
		ChannelEpoch:    2,
		LeaderEpoch:     2,
		RouteGeneration: 2,
		Replicas:        []uint64{1, 2, 3},
		ISR:             []uint64{1, 2, 3},
		Leader:          1,
		MinISR:          2,
		Status:          1,
	}
	_, err = shard.UpsertChannelRuntimeMeta(ctx, orig)
	require.NoError(t, err)

	ro, ok, err := shard.GetChannelRuntimeMetaReadOnly(ctx, "g-ro-fill", 2)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []uint64{1, 2, 3}, ro.Replicas)

	mut, ok, err := shard.GetChannelRuntimeMeta(ctx, "g-ro-fill", 2)
	require.NoError(t, err)
	require.True(t, ok)
	mut.Replicas[0] = 999
	mut.ISR[0] = 888

	roAfter, ok, err := shard.GetChannelRuntimeMetaReadOnly(ctx, "g-ro-fill", 2)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []uint64{1, 2, 3}, roAfter.Replicas, "mutable Get must stay isolated from read-only cache entry")
	require.Equal(t, []uint64{1, 2, 3}, roAfter.ISR)
}
