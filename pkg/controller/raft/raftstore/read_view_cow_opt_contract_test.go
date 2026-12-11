package raftstore

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

// TestStoreReadViewCOWIsolationContracts verifies that copy-on-write storageReadView
// publication never allows conflict truncation, snapshot installation, compaction,
// or ConfChange updates to mutate a previously published storageReadView under -race.
func TestStoreReadViewCOWIsolationContracts(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, Config{
		Dir:         filepath.Join(t.TempDir(), "raft"),
		NodeID:      1,
		SegmentSize: 1 << 20,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	// 1. Seed initial entries via tail appends.
	for idx := uint64(1); idx <= 16; idx++ {
		err := store.SaveReady(ctx,
			raftpb.HardState{Term: 1, Vote: 1, Commit: idx},
			[]raftpb.Entry{{Index: idx, Term: 1, Data: []byte{byte(idx)}}},
			raftpb.Snapshot{},
		)
		require.NoError(t, err)
	}
	viewBeforeConflict := store.currentReadView()
	require.Len(t, viewBeforeConflict.entries, 16)
	require.Equal(t, uint64(16), viewBeforeConflict.entries[15].Index)
	require.Equal(t, uint64(1), viewBeforeConflict.entries[15].Term)

	// 2. Conflict truncation at index 10 must NOT overwrite viewBeforeConflict.entries.
	require.NoError(t, store.SaveReady(ctx,
		raftpb.HardState{Term: 2, Vote: 1, Commit: 10},
		[]raftpb.Entry{
			{Index: 10, Term: 2, Data: []byte("conflict-10")},
			{Index: 11, Term: 2, Data: []byte("conflict-11")},
		},
		raftpb.Snapshot{},
	))
	require.Len(t, viewBeforeConflict.entries, 16)
	require.Equal(t, uint64(1), viewBeforeConflict.entries[9].Term)
	require.Equal(t, []byte{10}, viewBeforeConflict.entries[9].Data)
	require.Equal(t, uint64(16), viewBeforeConflict.entries[15].Index)

	term10, err := store.Term(10)
	require.NoError(t, err)
	require.Equal(t, uint64(2), term10)
	_, err = store.Term(12)
	require.ErrorIs(t, err, raft.ErrUnavailable)

	// 3. ConfChange must NOT mutate previously captured view ConfState.
	viewBeforeConf := store.currentReadView()
	cc := raftpb.ConfChange{Type: raftpb.ConfChangeAddNode, NodeID: 2}
	ccData, err := cc.Marshal()
	require.NoError(t, err)
	require.NoError(t, store.SaveReady(ctx,
		raftpb.HardState{Term: 2, Vote: 1, Commit: 12},
		[]raftpb.Entry{{Index: 12, Term: 2, Type: raftpb.EntryConfChange, Data: ccData}},
		raftpb.Snapshot{},
	))
	require.NotContains(t, viewBeforeConf.confState.Voters, uint64(2))
	_, curCS, err := store.InitialState()
	require.NoError(t, err)
	require.Contains(t, curCS.Voters, uint64(2))

	// 4. SaveSnapshot + Compact must NOT overwrite previously captured view entries.
	viewBeforeSnap := store.currentReadView()
	require.Len(t, viewBeforeSnap.entries, 12)
	snap := raftpb.Snapshot{
		Data: []byte("snap-8"),
		Metadata: raftpb.SnapshotMetadata{
			Index:     8,
			Term:      1,
			ConfState: raftpb.ConfState{Voters: []uint64{1, 2}},
		},
	}
	require.NoError(t, store.SaveSnapshot(ctx, snap))
	require.NoError(t, store.Compact(ctx, 8))
	require.Len(t, viewBeforeSnap.entries, 12)
	require.Equal(t, uint64(1), viewBeforeSnap.entries[0].Index)
	require.Equal(t, uint64(12), viewBeforeSnap.entries[11].Index)

	// 5. Concurrent readers vs tail-appends, conflict truncations, and MarkAppliedBatch under -race.
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					last, err := store.LastIndex()
					if err == nil && last > 8 {
						_, _ = store.Term(last)
						_, _ = store.Entries(9, last+1, 4096)
					}
					_, _, _ = store.InitialState()
					_ = store.AppliedIndex()
				}
			}
		}()
	}

	for idx := uint64(13); idx <= 64; idx++ {
		require.NoError(t, store.SaveReady(ctx,
			raftpb.HardState{Term: 2, Vote: 1, Commit: idx},
			[]raftpb.Entry{{Index: idx, Term: 2, Data: []byte("steady")}},
			raftpb.Snapshot{},
		))
		if idx%8 == 0 {
			require.NoError(t, store.MarkAppliedBatch(ctx, idx))
		}
	}
	// Inject one conflict truncation while readers are active.
	require.NoError(t, store.SaveReady(ctx,
		raftpb.HardState{Term: 3, Vote: 1, Commit: 50},
		[]raftpb.Entry{{Index: 50, Term: 3, Data: []byte("rebranch")}},
		raftpb.Snapshot{},
	))
	close(stop)
	wg.Wait()

	last, err := store.LastIndex()
	require.NoError(t, err)
	require.Equal(t, uint64(50), last)
	term50, err := store.Term(50)
	require.NoError(t, err)
	require.Equal(t, uint64(3), term50)
}

func TestStoreTermAndEntriesLookupContracts(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, Config{
		Dir:         filepath.Join(t.TempDir(), "raft"),
		NodeID:      1,
		SegmentSize: 1 << 20,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	entries := make([]raftpb.Entry, 64)
	for i := range entries {
		entries[i] = raftpb.Entry{
			Index: uint64(i + 1),
			Term:  uint64(1 + i/16),
			Data:  []byte("entry-payload-data"),
		}
	}
	require.NoError(t, store.SaveReady(ctx, raftpb.HardState{Term: 4, Vote: 1, Commit: 64}, entries, raftpb.Snapshot{}))
	require.NoError(t, store.SaveSnapshot(ctx, raftpb.Snapshot{
		Data: []byte("snap"),
		Metadata: raftpb.SnapshotMetadata{
			Index:     10,
			Term:      1,
			ConfState: raftpb.ConfState{Voters: []uint64{1}},
		},
	}))

	// Compacted & snapshot boundary checks.
	_, err = store.Term(9)
	require.ErrorIs(t, err, raft.ErrCompacted)
	term, err := store.Term(10)
	require.NoError(t, err)
	require.Equal(t, uint64(1), term)
	term, err = store.Term(64)
	require.NoError(t, err)
	require.Equal(t, uint64(4), term)
	_, err = store.Term(65)
	require.ErrorIs(t, err, raft.ErrUnavailable)

	// Entries boundary, maxSize, and empty range checks.
	_, err = store.Entries(10, 12, 0)
	require.ErrorIs(t, err, raft.ErrCompacted)
	got, err := store.Entries(11, 11, 0)
	require.NoError(t, err)
	require.Nil(t, got)
	got, err = store.Entries(11, 20, 1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, uint64(11), got[0].Index)
	got, err = store.Entries(60, 65, 0)
	require.NoError(t, err)
	require.Len(t, got, 5)
	require.Equal(t, uint64(64), got[4].Index)
	_, err = store.Entries(65, 66, 0)
	require.ErrorIs(t, err, raft.ErrUnavailable)
}

func BenchmarkRaftStorePublishReadViewAndLookup4096(b *testing.B) {
	ctx := context.Background()
	store, err := Open(ctx, Config{
		Dir:         filepath.Join(b.TempDir(), "raft"),
		NodeID:      1,
		SegmentSize: 16 << 20,
	})
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	b.Cleanup(func() { _ = store.Close() })

	seed := make([]raftpb.Entry, 4096)
	for i := range seed {
		seed[i] = raftpb.Entry{Index: uint64(i + 1), Term: 1, Data: []byte("health-report")}
	}
	if err := store.SaveReady(ctx, raftpb.HardState{Term: 1, Vote: 1, Commit: 4096}, seed, raftpb.Snapshot{}); err != nil {
		b.Fatalf("SaveReady(seed): %v", err)
	}

	b.Run("publishReadViewLocked_tail_append", func(b *testing.B) {
		nextIdx := uint64(4097)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			store.mu.Lock()
			store.entries = append(store.entries, raftpb.Entry{Index: nextIdx, Term: 1, Data: []byte("h")})
			store.entriesDirty = true
			store.publishReadViewLocked()
			store.mu.Unlock()
			nextIdx++
		}
	})

	b.Run("Term_last_of_4096", func(b *testing.B) {
		last, _ := store.LastIndex()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := store.Term(last); err != nil {
				b.Fatalf("Term: %v", err)
			}
		}
	})

	b.Run("Entries_tail_1_of_4096", func(b *testing.B) {
		last, _ := store.LastIndex()
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := store.Entries(last, last+1, 0); err != nil {
				b.Fatalf("Entries: %v", err)
			}
		}
	})
}
