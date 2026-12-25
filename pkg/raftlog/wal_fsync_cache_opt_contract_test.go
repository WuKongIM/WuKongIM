package raftlog

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

// TestRaftLogMetricsSnapshotWALFsyncCacheOptContract defines all failure modes
// for caching Pebble's LogWriter.FsyncLatency Prometheus DTO summary inside
// raftlog.DB.MetricsSnapshot:
//  1. Repeated MetricsSnapshot scrapes when no new Raft WAL sync has occurred
//     reuse the cached WAL fsync summary instead of re-serializing ~40
//     Prometheus histogram bucket protobuf structs on every scrape.
//  2. Any synced write (Save or SetGroupState) invalidates the cache so the
//     next MetricsSnapshot immediately reflects updated WAL fsync counts/bytes.
func TestRaftLogMetricsSnapshotWALFsyncCacheOptContract(t *testing.T) {
	db, err := Open(t.TempDir(), Options{})
	require.NoError(t, err)
	defer func() {
		require.NoError(t, db.Close())
	}()

	store := db.ForSlot(1)
	err = store.Save(context.Background(), multiraft.PersistentState{
		HardState: &raftpb.HardState{Term: 1, Vote: 1, Commit: 1},
		Entries: []raftpb.Entry{
			{Term: 1, Index: 1, Type: raftpb.EntryNormal, Data: []byte("entry-1")},
		},
	})
	require.NoError(t, err)

	snap1 := db.MetricsSnapshot()
	require.True(t, snap1.Available)
	require.Greater(t, snap1.WALFsyncCount, uint64(0))
	refreshes1 := db.walFsyncCache.refreshes.Load()
	require.Equal(t, int64(1), refreshes1)

	// Warm scrape allocations: without FsyncLatency.Write(&dto.Metric) bucket
	// allocations on unchanged scrapes, refreshes stay strictly unchanged (0
	// histogram serializations) and 10 scrapes drop ~10x from ~3,370 objects
	// down to ~320 Pebble-native metrics objects.
	allocsPer10 := testing.AllocsPerRun(10, func() {
		for range 10 {
			s := db.MetricsSnapshot()
			if !s.Available || s.WALFsyncCount != snap1.WALFsyncCount {
				t.Fatalf("unexpected cached snapshot: %+v, want fsync=%d", s, snap1.WALFsyncCount)
			}
		}
	})
	require.Equal(t, refreshes1, db.walFsyncCache.refreshes.Load(),
		"unchanged scrapes must not re-serialize Pebble FsyncLatency histogram")
	require.LessOrEqual(t, allocsPer10, 450.0,
		"10 unchanged raftlog.MetricsSnapshot calls allocated %.1f objects; expected cached WAL fsync summary to skip dto.Histogram bucket allocations", allocsPer10)

	// New synced Save must advance WALFsyncCount and WALBytesIn immediately.
	err = store.Save(context.Background(), multiraft.PersistentState{
		HardState: &raftpb.HardState{Term: 1, Vote: 1, Commit: 2},
		Entries: []raftpb.Entry{
			{Term: 1, Index: 2, Type: raftpb.EntryNormal, Data: []byte("entry-2")},
		},
	})
	require.NoError(t, err)

	snap2 := db.MetricsSnapshot()
	require.Equal(t, refreshes1+1, db.walFsyncCache.refreshes.Load(),
		"synced Save must trigger exactly one FsyncLatency cache refresh")
	require.Greater(t, snap2.WALFsyncCount, snap1.WALFsyncCount,
		"synced Save must invalidate cached WAL fsync summary")
	require.Greater(t, snap2.WALBytesIn, snap1.WALBytesIn)
}
