package meta

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestScanPrimarySnapshotAvgAndSubscriberOverlayOptContract defines all failure
// modes for Hotspot 11 pkg/db/meta optimizations before implementation:
//  1. ListPersonDirectoryTaskPage and ListChannelRuntimeMetaPage with large
//     page limits (e.g. 1024) on small/empty shards must NOT pre-allocate
//     limit-sized row slices, while returning exact rows, cursors, done flags,
//     and mutation-isolated copies across multi-page scans.
//  2. ExportHashSlotSnapshot rolling cold-slot size estimation preallocates
//     subsequent cold HashSlots accurately without violating snapshot framing,
//     CRC32 integrity, or maxSlotSnapshotPreallocBytes bounds.
//  3. WriteBatch subscriber staging skips redundant subscriberRows overlay
//     allocations on single-op / last-op batches while preserving exact
//     same-batch overlay visibility across multi-op batches (Add+Remove,
//     Add+Add duplicate, Add+DeleteChannel, and conflict rebuilds).
func TestScanPrimarySnapshotAvgAndSubscriberOverlayOptContract(t *testing.T) {
	ctx := context.Background()

	t.Run("scan_primary_bounded_prealloc_views_and_exact_pagination", func(t *testing.T) {
		db, err := Open(t.TempDir())
		require.NoError(t, err)
		defer db.Close()

		const hs HashSlot = 3
		shard := db.ForHashSlot(uint16(hs))

		// Empty shard with large limit=1024 returns empty done=true.
		emptyTasks, emptyTaskCur, emptyDone, err := shard.ListPersonDirectoryTaskPage(ctx, PersonDirectoryTaskCursor{}, 1024)
		require.NoError(t, err)
		require.Empty(t, emptyTasks)
		require.Equal(t, PersonDirectoryTaskCursor{}, emptyTaskCur)
		require.True(t, emptyDone)

		// Populate 20 tasks and 20 runtime metas so we test both small-limit
		// multi-page continuation AND huge-limit (1024) bounded initial capacity.
		wb := db.NewWriteBatch()
		for i := 0; i < 20; i++ {
			chID := fmt.Sprintf("p-ch-%02d", i)
			require.NoError(t, wb.EnsurePersonDirectoryTask(uint16(hs), PersonDirectoryTask{
				ChannelID:     chID,
				ChannelType:   1,
				CommittedTail: uint64(i + 1),
				CreatedAt:     int64(1000 + i),
				Generation:    uint64(i + 10),
			}))
			require.NoError(t, wb.UpsertChannelRuntimeMeta(uint16(hs), ChannelRuntimeMeta{
				ChannelID:       chID,
				ChannelType:     1,
				ChannelEpoch:    uint64(i + 1),
				LeaderEpoch:     1,
				RouteGeneration: uint64(i + 1),
				Replicas:        []uint64{1, 2, 3},
				ISR:             []uint64{1, 2, 3},
				Leader:          1,
				MinISR:          2,
				Status:          1,
			}))
		}
		require.NoError(t, wb.Commit())
		require.NoError(t, wb.Close())

		// Multi-page pagination parity with limit=7 across all 20 rows.
		var gotTasks []PersonDirectoryTask
		var taskCur PersonDirectoryTaskCursor
		for {
			page, nextCur, done, err := shard.ListPersonDirectoryTaskPage(ctx, taskCur, 7)
			require.NoError(t, err)
			gotTasks = append(gotTasks, page...)
			taskCur = nextCur
			if done {
				break
			}
		}
		require.Len(t, gotTasks, 20)
		for i, task := range gotTasks {
			require.Equal(t, fmt.Sprintf("p-ch-%02d", i), task.ChannelID)
			require.Equal(t, uint64(i+10), task.Generation)
		}

		var gotMetas []ChannelRuntimeMeta
		var metaCur ChannelRuntimeMetaCursor
		for {
			page, nextCur, done, err := shard.ListChannelRuntimeMetaPage(ctx, metaCur, 7)
			require.NoError(t, err)
			gotMetas = append(gotMetas, page...)
			metaCur = nextCur
			if done {
				break
			}
		}
		require.Len(t, gotMetas, 20)
		for i, m := range gotMetas {
			require.Equal(t, fmt.Sprintf("p-ch-%02d", i), m.ChannelID)
			require.Equal(t, []uint64{1, 2, 3}, m.Replicas)
		}

		// Single-row shard scanned with limit=4096 must NOT pre-allocate 4096 rows
		// (would allocate > 200 KiB for PersonDirectoryTask / > 700 KiB for RuntimeMeta).
		const smallHS HashSlot = 4
		smallShard := db.ForHashSlot(uint16(smallHS))
		wb2 := db.NewWriteBatch()
		require.NoError(t, wb2.EnsurePersonDirectoryTask(uint16(smallHS), PersonDirectoryTask{
			ChannelID:     "only-one",
			ChannelType:   1,
			CommittedTail: 1,
			CreatedAt:     100,
			Generation:    1,
		}))
		require.NoError(t, wb2.Commit())
		require.NoError(t, wb2.Close())

		page, _, done, err := smallShard.ListPersonDirectoryTaskPage(ctx, PersonDirectoryTaskCursor{}, 4096)
		require.NoError(t, err)
		require.True(t, done)
		require.Len(t, page, 1)
		require.Equal(t, "only-one", page[0].ChannelID)
		require.LessOrEqual(t, cap(page), 64, "scanPrimary must not preallocate limit=4096 backing slice for 1 row")

		// Verify returned strings/slices are completely detached from iterator views
		// even after subsequent mutations on the same shard.
		wb3 := db.NewWriteBatch()
		require.NoError(t, wb3.EnsurePersonDirectoryTask(uint16(smallHS), PersonDirectoryTask{
			ChannelID:     "second-task",
			ChannelType:   1,
			CommittedTail: 2,
			CreatedAt:     200,
			Generation:    2,
		}))
		require.NoError(t, wb3.Commit())
		require.NoError(t, wb3.Close())
		require.Equal(t, "only-one", page[0].ChannelID)
	})

	t.Run("cold_snapshot_rolling_avg_cap_and_roundtrip_integrity", func(t *testing.T) {
		db, err := Open(t.TempDir())
		require.NoError(t, err)
		defer db.Close()

		wb := db.NewWriteBatch()
		for _, hs := range []uint16{1, 2, 3, 4} {
			for i := 0; i < 40; i++ {
				require.NoError(t, wb.UpsertChannel(hs, Channel{
					ChannelID:   fmt.Sprintf("snap-ch-%d-%03d", hs, i),
					ChannelType: 2,
				}))
			}
		}
		require.NoError(t, wb.Commit())
		require.NoError(t, wb.Close())

		// First cold export populates per-slot hints and rolling average.
		snap1, err := db.ExportHashSlotSnapshot(ctx, []uint16{1, 2})
		require.NoError(t, err)
		require.Greater(t, snap1.Stats.EntryCount, 0)
		require.Greater(t, db.meta.slotSnapshotAvgBytes.Load(), int64(0), "export must record rolling per-slot average")

		// Cold export of never-before-exported slots {3, 4} must preallocate using
		// the rolling average (well above the 32B fallback).
		coldEst := db.meta.estimateSlotSnapshotPayloadCap([]HashSlot{3, 4})
		require.Greater(t, coldEst, 1024, "cold hash slots must estimate capacity from rolling average")
		require.LessOrEqual(t, coldEst, maxSlotSnapshotPreallocBytes)

		snap2, err := db.ExportHashSlotSnapshot(ctx, []uint16{3, 4})
		require.NoError(t, err)
		require.Equal(t, snap1.Stats.EntryCount, snap2.Stats.EntryCount)

		// Verify round-trip install into a fresh DB preserves exact contents.
		dst, err := Open(t.TempDir())
		require.NoError(t, err)
		defer dst.Close()
		require.NoError(t, dst.ImportHashSlotSnapshot(ctx, snap2))
		dstShard := dst.ForHashSlot(3)
		ch, err := dstShard.GetChannel(ctx, "snap-ch-3-000", 2)
		require.NoError(t, err)
		require.Equal(t, "snap-ch-3-000", ch.ChannelID)
	})

	t.Run("subscriber_batch_overlay_last_op_skip_and_multi_op_visibility", func(t *testing.T) {
		db, err := Open(t.TempDir())
		require.NoError(t, err)
		defer db.Close()

		const hs uint16 = 5
		uids := make([]string, 64)
		for i := range uids {
			uids[i] = fmt.Sprintf("sub-u-%03d", i)
		}

		// 1. Single-op AddSubscribers batch: exact count, skips overlay map allocation.
		wb1 := db.NewWriteBatch()
		res1, err := wb1.AddSubscribersCounted(hs, "grp-single", 2, uids, 1)
		require.NoError(t, err)
		require.NoError(t, wb1.Commit())
		require.Nil(t, wb1.batch.commitState.subscriberRows, "single-op subscriber batch must not allocate subscriberRows overlay map")
		require.NoError(t, wb1.Close())
		require.Equal(t, 64, res1.ChangedCount)

		// 2. Multi-op batch: Add then Remove subset then Add overlapping + DeleteChannel
		// MUST still see same-batch overlays accurately across ops.
		wb2 := db.NewWriteBatch()
		addRes, err := wb2.AddSubscribersCounted(hs, "grp-multi", 2, []string{"u1", "u2", "u3"}, 1)
		require.NoError(t, err)
		dupRes, err := wb2.AddSubscribersCounted(hs, "grp-multi", 2, []string{"u2", "u4"}, 2)
		require.NoError(t, err)
		remRes, err := wb2.RemoveSubscribersCounted(hs, "grp-multi", 2, []string{"u1", "u4", "u-missing"}, 3)
		require.NoError(t, err)
		require.NoError(t, wb2.Commit())
		require.NoError(t, wb2.Close())

		require.Equal(t, 3, addRes.ChangedCount)
		require.Equal(t, 1, dupRes.ChangedCount, "u2 was added by op 0 in same batch so only u4 is new")
		require.Equal(t, 2, remRes.ChangedCount, "u1 and u4 existed in same batch overlay")

		shard := db.ForHashSlot(hs)
		ch, err := shard.GetChannel(ctx, "grp-multi", 2)
		require.NoError(t, err)
		require.Equal(t, uint64(2), ch.SubscriberCount)
		require.Equal(t, uint64(3), ch.SubscriberMutationVersion)

		// 3. Multi-op Add followed by DeleteChannel followed by Add in same batch.
		wb3 := db.NewWriteBatch()
		_, err = wb3.AddSubscribersCounted(hs, "grp-del", 2, []string{"a", "b"}, 1)
		require.NoError(t, err)
		require.NoError(t, wb3.DeleteChannel(hs, "grp-del", 2))
		reAdd, err := wb3.AddSubscribersCounted(hs, "grp-del", 2, []string{"a"}, 2)
		require.NoError(t, err)
		require.NoError(t, wb3.Commit())
		require.NoError(t, wb3.Close())
		require.Equal(t, 1, reAdd.ChangedCount)
	})
}
