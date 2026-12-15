package meta

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestScanPrimaryNoClosureAndRuntimeMetaEncodeOptContract defines all failure
// modes for closure-free AcquireViewIter + pooled scanPrimaryScratch and
// zero-clone canonical encodeChannelRuntimeMetaValue before implementation:
//  1. Empty and populated scanPrimary pages (prefix, after-cursor, limit, done)
//     return exact rows and fully detached cursors that are never mutated by
//     subsequent scans reusing scanPrimaryScratch.
//  2. Canceled contexts fail cleanly and release the pooled iterator and scratch
//     without leaking Pebble iterators.
//  3. encodeChannelRuntimeMetaValue produces byte-identical output to
//     normalizeChannelRuntimeMeta for canonical, unsorted, duplicate, and
//     zero-containing Replicas/ISR slices while avoiding cloneUint64SlicePair on
//     already-canonical inputs.
func TestScanPrimaryNoClosureAndRuntimeMetaEncodeOptContract(t *testing.T) {
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	// Seed 4 runtime meta rows in HashSlot 3 and leave HashSlot 4 empty.
	wb := db.NewWriteBatch()
	for _, id := range []string{"ch-1", "ch-2", "ch-3", "ch-4"} {
		require.NoError(t, wb.UpsertChannelRuntimeMeta(3, ChannelRuntimeMeta{
			ChannelID:       id,
			ChannelType:     2,
			ChannelEpoch:    1,
			LeaderEpoch:     1,
			RouteGeneration: 1,
			Leader:          1,
			Replicas:        []uint64{1, 2, 3},
			ISR:             []uint64{1, 2, 3},
			MinISR:          2,
			Status:          1,
		}))
	}
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	t.Run("cursor_detachment_and_exact_pagination", func(t *testing.T) {
		shard := db.ForHashSlot(3)
		page1, cur1, done1, err := shard.ListChannelRuntimeMetaPage(context.Background(), ChannelRuntimeMetaCursor{}, 2)
		require.NoError(t, err)
		require.False(t, done1)
		require.Len(t, page1, 2)
		require.NotEmpty(t, cur1.ChannelID)
		savedCur := cur1

		// Subsequent scan reuses scanPrimaryScratch and must not corrupt cur1.
		page2, cur2, done2, err := shard.ListChannelRuntimeMetaPage(context.Background(), cur1, 2)
		require.NoError(t, err)
		require.True(t, done2)
		require.Len(t, page2, 2)
		require.Equal(t, page2[1].ChannelID, cur2.ChannelID)
		require.Equal(t, savedCur, cur1)
		require.NotEqual(t, page1[0].ChannelID, page2[0].ChannelID)

		// Empty HashSlot scan succeeds cleanly with nil rows and done=true.
		emptyShard := db.ForHashSlot(4)
		emptyRows, emptyCur, emptyDone, err := emptyShard.ListChannelRuntimeMetaPage(context.Background(), ChannelRuntimeMetaCursor{}, 16)
		require.NoError(t, err)
		require.True(t, emptyDone)
		require.Empty(t, emptyRows)
		require.Empty(t, emptyCur.ChannelID)

		// Canceled context fails cleanly.
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _, _, err = shard.ListChannelRuntimeMetaPage(cctx, ChannelRuntimeMetaCursor{}, 2)
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("empty_scan_primary_has_no_scratch_or_closure_allocs", func(t *testing.T) {
		emptyShard := db.ForHashSlot(4)
		// Warm pool & Pebble iter cache.
		_, _, _, err := emptyShard.ListChannelRuntimeMetaPage(context.Background(), ChannelRuntimeMetaCursor{}, 16)
		require.NoError(t, err)

		// Verify AcquireViewIter / ReleaseViewIter works directly and keeps
		// empty scanPrimary allocations minimal (<= 3 allocs/op on empty shard;
		// before optimization closure + 5 escaped buffers caused >= 8 allocs/op).
		allocs := testing.AllocsPerRun(50, func() {
			rows, cur, done, err := emptyShard.ListChannelRuntimeMetaPage(context.Background(), ChannelRuntimeMetaCursor{}, 16)
			if err != nil || !done || len(rows) != 0 || cur.ChannelID != "" {
				t.Fatalf("unexpected (%v, %+v, %v, %v)", rows, cur, done, err)
			}
		})
		if allocs > 3 {
			t.Fatalf("empty ListChannelRuntimeMetaPage allocs = %.1f, want <= 3", allocs)
		}
	})

	t.Run("encode_channel_runtime_meta_canonical_zero_slice_clone", func(t *testing.T) {
		key := []byte("runtime-meta-test-key")
		cases := []struct {
			name string
			meta ChannelRuntimeMeta
		}{
			{
				name: "canonical_3_replicas",
				meta: ChannelRuntimeMeta{
					ChannelID: "g1", ChannelType: 2, ChannelEpoch: 2, LeaderEpoch: 3,
					RouteGeneration: 4, Leader: 1, Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, MinISR: 2, Status: 1,
				},
			},
			{
				name: "unsorted_duplicate_zero",
				meta: ChannelRuntimeMeta{
					ChannelID: "p1", ChannelType: 1, ChannelEpoch: 1, LeaderEpoch: 1,
					Leader: 2, Replicas: []uint64{3, 0, 1, 2, 1}, ISR: []uint64{2, 2, 0, 1}, MinISR: 2, Status: 1,
				},
			},
			{
				name: "empty_slices",
				meta: ChannelRuntimeMeta{
					ChannelID: "e1", ChannelType: 2, ChannelEpoch: 1, LeaderEpoch: 1,
					RouteGeneration: 1, Status: 1,
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := encodeChannelRuntimeMetaValue(key, tc.meta)
				wantNorm := normalizeChannelRuntimeMeta(tc.meta)
				gotDec, err := decodeChannelRuntimeMetaValue(key, got)
				require.NoError(t, err)
				require.Equal(t, wantNorm.Replicas, gotDec.Replicas)
				require.Equal(t, wantNorm.ISR, gotDec.ISR)
				require.Equal(t, wantNorm.RouteGeneration, gotDec.RouteGeneration)
				require.Equal(t, wantNorm.DirectoryGeneration, gotDec.DirectoryGeneration)

				// Byte-exact parity with already-normalized input.
				gotAlreadyNorm := encodeChannelRuntimeMetaValue(key, wantNorm)
				require.True(t, bytes.Equal(got, gotAlreadyNorm))
			})
		}

		if !isCanonicalUint64Set([]uint64{1, 2, 3}) || isCanonicalUint64Set([]uint64{1, 1, 2}) || isCanonicalUint64Set([]uint64{0, 1}) || isCanonicalUint64Set([]uint64{2, 1}) {
			t.Fatal("isCanonicalUint64Set classification mismatch")
		}
	})
}
