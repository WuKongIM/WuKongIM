package meta

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPersonDirectoryTaskScanIntoOptContract defines failure modes for
// Shard.ListPersonDirectoryTaskPageInto and ShardStore.ListPersonDirectoryTaskPageInto
// before implementation:
//  1. Empty shards (before and after witness proof) return empty results with
//     done=true, preserve cursor=after, and allocate 0 objects when witness is clean.
//  2. Multi-page pagination with reused dst produces identical rows, cursors,
//     and done flags as ListPersonDirectoryTaskPage across limit=1, 7, and 64.
//  3. Caller-provided dst backing array is reused across consecutive pages
//     without per-page slice allocation when cap(dst) >= page length.
//  4. Invalid cursors, invalid limits, and canceled contexts return exact errors
//     without leaving stale rows visible in dst.
func TestPersonDirectoryTaskScanIntoOptContract(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	const hs uint16 = 14
	store := db.ForHashSlot(hs)
	shard := store.shard

	t.Run("empty_witness_and_zero_alloc_clean_scan", func(t *testing.T) {
		buf := make([]PersonDirectoryTask, 0, 64)
		rows, next, done, err := shard.ListPersonDirectoryTaskPageInto(ctx, PersonDirectoryTaskCursor{}, 64, buf)
		require.NoError(t, err)
		require.Empty(t, rows)
		require.Equal(t, PersonDirectoryTaskCursor{}, next)
		require.True(t, done)

		// Second call hits the proven empty witness with 0 allocs/op.
		if !raceEnabled {
			allocs := testing.AllocsPerRun(100, func() {
				r, cur, d, e := store.ListPersonDirectoryTaskPageInto(ctx, PersonDirectoryTaskCursor{}, 64, buf[:0])
				if e != nil || len(r) != 0 || cur != (PersonDirectoryTaskCursor{}) || !d {
					t.Fatalf("clean ListPersonDirectoryTaskPageInto = (%d, %+v, %v, %v)", len(r), cur, d, e)
				}
			})
			require.Zero(t, allocs, "clean empty witness ListPersonDirectoryTaskPageInto must allocate 0")
		}
	})

	t.Run("validation_errors_match_page_contract", func(t *testing.T) {
		buf := make([]PersonDirectoryTask, 0, 16)
		_, _, _, err := shard.ListPersonDirectoryTaskPageInto(ctx, PersonDirectoryTaskCursor{ChannelID: "group", ChannelType: 2}, 8, buf)
		require.ErrorIs(t, err, ErrInvalidArgument)

		_, _, _, err = shard.ListPersonDirectoryTaskPageInto(ctx, PersonDirectoryTaskCursor{}, 0, buf)
		require.ErrorIs(t, err, ErrInvalidArgument)

		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, _, _, err = shard.ListPersonDirectoryTaskPageInto(canceled, PersonDirectoryTaskCursor{}, 8, buf)
		require.True(t, errors.Is(err, context.Canceled))
	})

	t.Run("pagination_parity_and_backing_array_reuse", func(t *testing.T) {
		wb := db.NewWriteBatch()
		for i := 0; i < 25; i++ {
			require.NoError(t, wb.EnsurePersonDirectoryTask(hs, PersonDirectoryTask{
				ChannelID:     fmt.Sprintf("u%02d@u%02d", i, i+100),
				ChannelType:   1,
				CommittedTail: uint64(i + 1),
				CreatedAt:     int64(1000 + i),
				Generation:    uint64(i + 1),
			}))
		}
		require.NoError(t, wb.Commit())
		require.NoError(t, wb.Close())

		for _, limit := range []int{1, 7, 25, 64} {
			var want []PersonDirectoryTask
			var wantCursors []PersonDirectoryTaskCursor
			var cur PersonDirectoryTaskCursor
			for {
				page, next, done, err := shard.ListPersonDirectoryTaskPage(ctx, cur, limit)
				require.NoError(t, err)
				want = append(want, page...)
				wantCursors = append(wantCursors, next)
				cur = next
				if done {
					break
				}
			}

			reused := make([]PersonDirectoryTask, 0, 64)
			origBacking := &reused[:1][0]
			var got []PersonDirectoryTask
			var gotCursors []PersonDirectoryTaskCursor
			cur = PersonDirectoryTaskCursor{}
			for {
				page, next, done, err := store.ListPersonDirectoryTaskPageInto(ctx, cur, limit, reused[:0])
				require.NoError(t, err)
				if len(page) > 0 {
					require.Same(t, origBacking, &page[0], "limit=%d must reuse caller dst backing array", limit)
				}
				got = append(got, page...)
				gotCursors = append(gotCursors, next)
				clear(page)
				reused = page[:0]
				cur = next
				if done {
					break
				}
			}
			require.Equal(t, want, got, "limit=%d rows mismatch", limit)
			require.Equal(t, wantCursors, gotCursors, "limit=%d cursors mismatch", limit)
		}

		// Reusing dst must allocate strictly fewer allocations than unbuffered ListPersonDirectoryTaskPage.
		if !raceEnabled {
			dst := make([]PersonDirectoryTask, 0, 64)
			unbufAllocs := testing.AllocsPerRun(50, func() {
				rows, _, _, err := shard.ListPersonDirectoryTaskPage(ctx, PersonDirectoryTaskCursor{}, 25)
				if err != nil || len(rows) != 25 {
					t.Fatalf("unbuffered = (%d, %v)", len(rows), err)
				}
			})
			bufAllocs := testing.AllocsPerRun(50, func() {
				rows, _, _, err := shard.ListPersonDirectoryTaskPageInto(ctx, PersonDirectoryTaskCursor{}, 25, dst[:0])
				if err != nil || len(rows) != 25 {
					t.Fatalf("buffered = (%d, %v)", len(rows), err)
				}
				clear(rows)
				dst = rows[:0]
			})
			require.Less(t, bufAllocs, unbufAllocs,
				"ListPersonDirectoryTaskPageInto allocs (%.1f) must be strictly less than ListPersonDirectoryTaskPage (%.1f)",
				bufAllocs, unbufAllocs)
		}
	})
}
