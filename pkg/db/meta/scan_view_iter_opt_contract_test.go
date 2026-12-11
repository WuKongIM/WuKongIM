package meta

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScanPrimaryAndIndexViewIterOptContract(t *testing.T) {
	store := openTestMetaStore(t)
	defer store.close(t)

	ctx := context.Background()

	t.Run("empty_primary_and_index_scans_live_and_snapshot", func(t *testing.T) {
		shard := store.db.HashSlot(7)

		rows, cursor, done, err := personDirectoryTaskTable.ScanPrimary(ctx, shard, nil, 64)
		require.NoError(t, err)
		require.Empty(t, rows)
		require.Nil(t, cursor)
		require.True(t, done)

		idxTable := newRuntimeTestTable(t)
		idxRows, idxCursor, idxDone, err := idxTable.ScanIndex(ctx, shard, 2, KeyParts{String("no-such-owner")}, nil, 64)
		require.NoError(t, err)
		require.Empty(t, idxRows)
		require.Nil(t, idxCursor)
		require.True(t, idxDone)

		snap, err := store.engine.NewSnapshot()
		require.NoError(t, err)
		defer func() { _ = snap.Close() }()

		snapShard := &Shard{db: store.db, hashSlot: 7, readSnapshot: snap}
		sRows, sCursor, sDone, err := personDirectoryTaskTable.ScanPrimary(ctx, snapShard, nil, 64)
		require.NoError(t, err)
		require.Empty(t, sRows)
		require.Nil(t, sCursor)
		require.True(t, sDone)

		sIdxRows, sIdxCursor, sIdxDone, err := idxTable.ScanIndex(ctx, snapShard, 2, KeyParts{String("no-such-owner")}, nil, 64)
		require.NoError(t, err)
		require.Empty(t, sIdxRows)
		require.Nil(t, sIdxCursor)
		require.True(t, sIdxDone)
	})

	t.Run("non_empty_primary_pagination_snapshot_parity_and_cancel", func(t *testing.T) {
		slot := HashSlot(11)
		batch := store.db.NewBatch()
		for i, chID := range []string{"ch-a", "ch-b", "ch-c"} {
			require.NoError(t, batch.EnsurePersonDirectoryTask(slot, PersonDirectoryTask{
				ChannelID:     chID,
				ChannelType:   1,
				Generation:    uint64(i + 1),
				CommittedTail: uint64(i + 10),
				CreatedAt:     int64(100 + i),
			}))
		}
		require.NoError(t, batch.Commit(ctx))

		shard := store.db.HashSlot(slot)
		page1, cur1, done1, err := personDirectoryTaskTable.ScanPrimary(ctx, shard, nil, 2)
		require.NoError(t, err)
		require.Len(t, page1, 2)
		require.Equal(t, "ch-a", page1[0].ChannelID)
		require.Equal(t, "ch-b", page1[1].ChannelID)
		require.False(t, done1)
		require.NotEmpty(t, cur1)

		page2, cur2, done2, err := personDirectoryTaskTable.ScanPrimary(ctx, shard, cur1, 2)
		require.NoError(t, err)
		require.Len(t, page2, 1)
		require.Equal(t, "ch-c", page2[0].ChannelID)
		require.True(t, done2)
		require.Nil(t, cur2)

		snap, err := store.engine.NewSnapshot()
		require.NoError(t, err)
		defer func() { _ = snap.Close() }()
		snapShard := &Shard{db: store.db, hashSlot: slot, readSnapshot: snap}
		snapPage1, snapCur1, snapDone1, err := personDirectoryTaskTable.ScanPrimary(ctx, snapShard, nil, 2)
		require.NoError(t, err)
		require.Equal(t, page1, snapPage1)
		require.Equal(t, cur1, snapCur1)
		require.Equal(t, done1, snapDone1)

		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		_, _, _, err = personDirectoryTaskTable.ScanPrimary(canceledCtx, shard, nil, 2)
		require.ErrorIs(t, err, context.Canceled)
	})
}

func BenchmarkScanPrimaryEmptyTable(b *testing.B) {
	store := openTestMetaStore(b)
	defer store.close(b)

	ctx := context.Background()
	shard := store.db.HashSlot(3)

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		rows, _, done, scanErr := personDirectoryTaskTable.ScanPrimary(ctx, shard, nil, 64)
		if scanErr != nil || !done || len(rows) != 0 {
			b.Fatalf("unexpected scan result: rows=%d done=%v err=%v", len(rows), done, scanErr)
		}
	}
}
