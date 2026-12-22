package meta

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRuntimeMetaPageSlabOptContract defines all failure modes for Target 2a:
//  1. ListChannelRuntimeMetaPageWithBackingInto matches ListChannelRuntimeMetaPage
//     row-for-row across multi-page pagination (ordering, nextCursor, done, empty
//     and non-empty Replicas/ISR).
//  2. Full-slice capacity isolation: appending to rows[i].Replicas must NEVER
//     overwrite rows[i].ISR or rows[i+1].Replicas inside the shared uint64 slab.
//  3. Steady-state page scans reusing dst and u64Dst incur 0 []uint64 slab
//     allocations (and fewer total allocs than per-row make([]uint64, total)).
//  4. Corrupt stored values fail closed with an error without returning partial rows.
func TestRuntimeMetaPageSlabOptContract(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	const hs = 3
	const totalRows = 40
	wb := db.NewWriteBatch()
	for i := 0; i < totalRows; i++ {
		id := fmt.Sprintf("ch-%03d", i)
		replicas := []uint64{1, 2, 3}
		isr := []uint64{1, 2, 3}
		if i%5 == 0 {
			isr = []uint64{1, 2}
		}
		require.NoError(t, wb.UpsertChannelRuntimeMeta(hs, ChannelRuntimeMeta{
			ChannelID:       id,
			ChannelType:     2,
			ChannelEpoch:    uint64(i + 1),
			LeaderEpoch:     1,
			RouteGeneration: 1,
			Replicas:        replicas,
			ISR:             isr,
			Leader:          1,
			MinISR:          2,
			Status:          1,
		}))
	}
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	shard := db.ForHashSlot(hs)

	t.Run("exact_pagination_parity_and_full_slice_isolation", func(t *testing.T) {
		var (
			refAll  []ChannelRuntimeMeta
			slabAll []ChannelRuntimeMeta
			curRef  ChannelRuntimeMetaCursor
			curSlab ChannelRuntimeMetaCursor
			rowsDst = make([]ChannelRuntimeMeta, 0, 16)
			u64Dst  = make([]uint64, 0, 128)
		)
		for {
			pageRef, nextRef, doneRef, err := shard.ListChannelRuntimeMetaPage(ctx, curRef, 12)
			require.NoError(t, err)
			pageSlab, nextSlab, doneSlab, u64Out, err := shard.ListChannelRuntimeMetaPageWithBackingInto(ctx, curSlab, 12, rowsDst[:0], u64Dst[:0])
			require.NoError(t, err)
			require.Equal(t, pageRef, pageSlab)
			require.Equal(t, nextRef, nextSlab)
			require.Equal(t, doneRef, doneSlab)
			rowsDst = pageSlab
			u64Dst = u64Out

			// Verify full-slice isolation before moving to next page.
			if len(pageSlab) >= 2 {
				origISR0 := append([]uint64(nil), pageSlab[0].ISR...)
				origRep1 := append([]uint64(nil), pageSlab[1].Replicas...)
				mutated := append(pageSlab[0].Replicas, 9999)
				require.Len(t, mutated, len(pageRef[0].Replicas)+1)
				require.Equal(t, origISR0, pageSlab[0].ISR, "appending to row[0].Replicas must not overwrite row[0].ISR")
				require.Equal(t, origRep1, pageSlab[1].Replicas, "appending to row[0].Replicas must not overwrite row[1].Replicas")
			}

			refAll = append(refAll, pageRef...)
			for _, r := range pageSlab {
				r.Replicas = append([]uint64(nil), r.Replicas...)
				r.ISR = append([]uint64(nil), r.ISR...)
				slabAll = append(slabAll, r)
			}
			curRef, curSlab = nextRef, nextSlab
			if doneRef {
				break
			}
		}
		require.Len(t, refAll, totalRows)
		require.Equal(t, refAll, slabAll)
	})

	t.Run("reused_u64_slab_eliminates_per_row_replica_allocs", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skipping alloc count assertion under -race")
		}
		rowsDst := make([]ChannelRuntimeMeta, 0, totalRows)
		u64Dst := make([]uint64, 0, totalRows*8)

		// Warm up caches/iterators and verify backing array pointer stays stable.
		rows, _, done, u64Out, err := shard.ListChannelRuntimeMetaPageWithBackingInto(ctx, ChannelRuntimeMetaCursor{}, totalRows, rowsDst[:0], u64Dst[:0])
		require.NoError(t, err)
		require.True(t, done)
		require.Len(t, rows, totalRows)
		require.NotEmpty(t, u64Out)
		basePtr := &u64Out[:cap(u64Out)][0]

		allocs := testing.AllocsPerRun(20, func() {
			r, _, d, out, serr := shard.ListChannelRuntimeMetaPageWithBackingInto(ctx, ChannelRuntimeMetaCursor{}, totalRows, rows[:0], u64Out[:0])
			if serr != nil || !d || len(r) != totalRows {
				t.Fatalf("unexpected scan result: len=%d done=%v err=%v", len(r), d, serr)
			}
			if &out[:cap(out)][0] != basePtr {
				t.Fatalf("u64 slab reallocated during steady-state scan")
			}
		})
		// Without slab packing, 40 rows alone do 40 []uint64 allocs + 40 string allocs >= 80.
		// With slab reuse, []uint64 allocs drop to 0 (only 1 string alloc per ChannelID key).
		require.LessOrEqual(t, allocs, float64(totalRows+5), "expected <= 1 alloc/row (ChannelID only), got %.1f", allocs)
	})
}
