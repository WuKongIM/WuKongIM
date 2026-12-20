package raftlog

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	raft "go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

// TestPebbleSaveSnapshotWithAppliedOptContract defines all failure modes for
// atomic snapshot+applied persistence and non-blocking external chunk staging:
//  1. SaveSnapshotWithApplied advances AppliedIndex atomically with snapshot
//     publication in one Pebble write, and never regresses an already-higher
//     AppliedIndex across reopens.
//  2. Staging external snapshot chunks runs outside lockScopeMutation so
//     concurrent Save(Entries) on the same Scope completes immediately without
//     blocking, and retains post-snapshot entries intact.
//  3. When a newer snapshot commits while an older SaveSnapshotWithApplied is
//     staging chunks, the older call returns ErrSnapOutOfDate, cleans up its
//     temporary directory, and preserves the newer snapshot.
//  4. Narrowed snapshotLifecycleMu lets concurrent runSnapshotGC complete
//     without blocking on publish/commit while activeSnapshotPaths protects
//     in-flight finalDir from premature deletion.
func TestPebbleSaveSnapshotWithAppliedOptContract(t *testing.T) {
	t.Run("atomic_applied_and_monotonic_no_regression", func(t *testing.T) {
		raftPath := filepath.Join(t.TempDir(), "raft")
		snapPath := filepath.Join(t.TempDir(), "snapshots")
		db, err := Open(raftPath, Options{SnapshotPath: snapPath, SnapshotChunkSize: 8, SnapshotGCGrace: 0})
		if err != nil {
			t.Fatalf("Open() error = %v", err)
		}
		store := db.ForSlot(1)
		atomicStore, ok := store.(multiraft.AtomicSnapshotAppliedStorage)
		if !ok {
			_ = db.Close()
			t.Fatal("pebbleStore does not implement multiraft.AtomicSnapshotAppliedStorage")
		}

		ctx := context.Background()
		entries := make([]raftpb.Entry, 0, 12)
		for idx := uint64(1); idx <= 12; idx++ {
			entries = append(entries, raftpb.Entry{Index: idx, Term: 1, Type: raftpb.EntryNormal, Data: []byte("entry")})
		}
		hs := raftpb.HardState{Term: 1, Commit: 12}
		if err := store.Save(ctx, multiraft.PersistentState{HardState: &hs, Entries: entries}); err != nil {
			_ = db.Close()
			t.Fatalf("Save(entries) error = %v", err)
		}

		snap5 := raftpb.Snapshot{
			Data:     []byte("snapshot-at-5"),
			Metadata: raftpb.SnapshotMetadata{Index: 5, Term: 1, ConfState: raftpb.ConfState{Voters: []uint64{1}}},
		}
		if err := atomicStore.SaveSnapshotWithApplied(ctx, snap5, 5); err != nil {
			_ = db.Close()
			t.Fatalf("SaveSnapshotWithApplied(5) error = %v", err)
		}
		state, err := store.InitialState(ctx)
		if err != nil {
			_ = db.Close()
			t.Fatalf("InitialState() error = %v", err)
		}
		if state.AppliedIndex != 5 {
			_ = db.Close()
			t.Fatalf("AppliedIndex = %d, want 5", state.AppliedIndex)
		}

		// Advance AppliedIndex beyond next snapshot index to verify monotonic non-regression.
		if err := store.MarkApplied(ctx, 10); err != nil {
			_ = db.Close()
			t.Fatalf("MarkApplied(10) error = %v", err)
		}
		snap8 := raftpb.Snapshot{
			Data:     []byte("snapshot-at-8-payload"),
			Metadata: raftpb.SnapshotMetadata{Index: 8, Term: 1, ConfState: raftpb.ConfState{Voters: []uint64{1}}},
		}
		if err := atomicStore.SaveSnapshotWithApplied(ctx, snap8, 8); err != nil {
			_ = db.Close()
			t.Fatalf("SaveSnapshotWithApplied(8) error = %v", err)
		}
		state, err = store.InitialState(ctx)
		if err != nil {
			_ = db.Close()
			t.Fatalf("InitialState() after snap8 error = %v", err)
		}
		if state.AppliedIndex != 10 {
			_ = db.Close()
			t.Fatalf("AppliedIndex regressed to %d, want 10", state.AppliedIndex)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}

		reopened, err := Open(raftPath, Options{SnapshotPath: snapPath, SnapshotChunkSize: 8, SnapshotGCGrace: 0})
		if err != nil {
			t.Fatalf("reopen error = %v", err)
		}
		defer func() { _ = reopened.Close() }()
		rs := reopened.ForSlot(1)
		reopenedState, err := rs.InitialState(ctx)
		if err != nil {
			t.Fatalf("reopened InitialState() error = %v", err)
		}
		if reopenedState.AppliedIndex != 10 {
			t.Fatalf("reopened AppliedIndex = %d, want 10", reopenedState.AppliedIndex)
		}
		first, err := rs.FirstIndex(ctx)
		if err != nil || first != 9 {
			t.Fatalf("reopened FirstIndex() = %d, %v; want 9", first, err)
		}
		gotSnap, err := rs.Snapshot(ctx)
		if err != nil || gotSnap.Metadata.Index != 8 || !bytes.Equal(gotSnap.Data, snap8.Data) {
			t.Fatalf("reopened Snapshot() = idx:%d data:%q err:%v", gotSnap.Metadata.Index, gotSnap.Data, err)
		}
		tail, err := rs.Entries(ctx, 9, 13, 0)
		if err != nil || len(tail) != 4 || tail[0].Index != 9 || tail[3].Index != 12 {
			t.Fatalf("reopened tail entries = %d err=%v, want [9..12]", len(tail), err)
		}
	})

	t.Run("chunk_staging_does_not_block_same_scope_entries_save", func(t *testing.T) {
		raftPath := filepath.Join(t.TempDir(), "raft")
		snapPath := filepath.Join(t.TempDir(), "snapshots")
		db, err := Open(raftPath, Options{SnapshotPath: snapPath, SnapshotChunkSize: 8, SnapshotGCGrace: 0})
		if err != nil {
			t.Fatalf("Open() error = %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })

		store := db.ForSlot(2)
		atomicStore, ok := store.(multiraft.AtomicSnapshotAppliedStorage)
		if !ok {
			t.Fatal("pebbleStore does not implement multiraft.AtomicSnapshotAppliedStorage")
		}

		ctx := context.Background()
		initEntries := make([]raftpb.Entry, 0, 5)
		for idx := uint64(1); idx <= 5; idx++ {
			initEntries = append(initEntries, raftpb.Entry{Index: idx, Term: 1, Type: raftpb.EntryNormal, Data: []byte("init")})
		}
		hs := raftpb.HardState{Term: 1, Commit: 5}
		if err := store.Save(ctx, multiraft.PersistentState{HardState: &hs, Entries: initEntries}); err != nil {
			t.Fatalf("Save(init) error = %v", err)
		}

		writeStarted := make(chan struct{})
		releaseWrite := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseWrite) }) }
		// Registered AFTER db.Close cleanup so LIFO unblocks write before Close.
		t.Cleanup(release)

		origWrite := snapshotWriteFile
		var hooked atomic.Bool
		snapshotWriteFile = func(path string, data []byte) error {
			if hooked.CompareAndSwap(false, true) {
				close(writeStarted)
				<-releaseWrite
			}
			return origWrite(path, data)
		}
		t.Cleanup(func() { snapshotWriteFile = origWrite })

		snap5 := raftpb.Snapshot{
			Data:     []byte("staged-snapshot-5"),
			Metadata: raftpb.SnapshotMetadata{Index: 5, Term: 1, ConfState: raftpb.ConfState{Voters: []uint64{1}}},
		}
		snapErrCh := make(chan error, 1)
		go func() {
			snapErrCh <- atomicStore.SaveSnapshotWithApplied(ctx, snap5, 5)
		}()

		select {
		case <-writeStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("SaveSnapshotWithApplied did not enter chunk write")
		}

		// Concurrent normal Save on the SAME Scope must complete immediately while
		// snapshot chunks are still blocked in snapshotWriteFile.
		hs2 := raftpb.HardState{Term: 1, Commit: 7}
		saveDone := make(chan error, 1)
		go func() {
			saveDone <- store.Save(ctx, multiraft.PersistentState{
				HardState: &hs2,
				Entries: []raftpb.Entry{
					{Index: 6, Term: 1, Type: raftpb.EntryNormal, Data: []byte("six")},
					{Index: 7, Term: 1, Type: raftpb.EntryNormal, Data: []byte("seven")},
				},
			})
		}()
		select {
		case err := <-saveDone:
			if err != nil {
				t.Fatalf("concurrent Save(entries) error = %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("concurrent Save(entries) on same Scope blocked on snapshot chunk staging")
		}

		release()
		select {
		case err := <-snapErrCh:
			if err != nil {
				t.Fatalf("SaveSnapshotWithApplied error = %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("SaveSnapshotWithApplied did not finish after release")
		}

		first, err := store.FirstIndex(ctx)
		if err != nil || first != 6 {
			t.Fatalf("FirstIndex() = %d, %v; want 6", first, err)
		}
		tail, err := store.Entries(ctx, 6, 8, 0)
		if err != nil || len(tail) != 2 || tail[0].Index != 6 || tail[1].Index != 7 {
			t.Fatalf("tail entries = %+v err=%v, want [6, 7]", tail, err)
		}
	})

	t.Run("stale_snapshot_cleans_tmp_when_newer_snapshot_wins", func(t *testing.T) {
		raftPath := filepath.Join(t.TempDir(), "raft")
		snapPath := filepath.Join(t.TempDir(), "snapshots")
		db, err := Open(raftPath, Options{SnapshotPath: snapPath, SnapshotChunkSize: 8, SnapshotGCGrace: 0})
		if err != nil {
			t.Fatalf("Open() error = %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })

		store := db.ForSlot(3)
		atomicStore, ok := store.(multiraft.AtomicSnapshotAppliedStorage)
		if !ok {
			t.Fatal("pebbleStore does not implement multiraft.AtomicSnapshotAppliedStorage")
		}

		ctx := context.Background()
		writeStarted := make(chan struct{})
		releaseWrite := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releaseWrite) }) }
		t.Cleanup(release)

		origWrite := snapshotWriteFile
		var hooked atomic.Bool
		snapshotWriteFile = func(path string, data []byte) error {
			if hooked.CompareAndSwap(false, true) {
				close(writeStarted)
				<-releaseWrite
			}
			return origWrite(path, data)
		}
		t.Cleanup(func() { snapshotWriteFile = origWrite })

		snap5 := raftpb.Snapshot{
			Data:     []byte("older-snap-5"),
			Metadata: raftpb.SnapshotMetadata{Index: 5, Term: 1, ConfState: raftpb.ConfState{Voters: []uint64{1}}},
		}
		staleErrCh := make(chan error, 1)
		go func() {
			staleErrCh <- atomicStore.SaveSnapshotWithApplied(ctx, snap5, 5)
		}()

		select {
		case <-writeStarted:
		case <-time.After(2 * time.Second):
			t.Fatal("older SaveSnapshotWithApplied did not start chunk write")
		}

		// Commit a newer snapshot while older snapshot is paused in chunk staging.
		snap9 := raftpb.Snapshot{
			Data:     []byte("newer-snap-9"),
			Metadata: raftpb.SnapshotMetadata{Index: 9, Term: 1, ConfState: raftpb.ConfState{Voters: []uint64{1}}},
		}
		if err := store.Save(ctx, multiraft.PersistentState{Snapshot: &snap9}); err != nil {
			t.Fatalf("Save(snap9) error = %v", err)
		}

		release()
		select {
		case err := <-staleErrCh:
			if !errors.Is(err, raft.ErrSnapOutOfDate) {
				t.Fatalf("stale SaveSnapshotWithApplied error = %v, want ErrSnapOutOfDate", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("stale SaveSnapshotWithApplied did not finish")
		}

		// Verify no .tmp- directory was leaked and snap9 remains authoritative.
		entries, err := os.ReadDir(db.snapshotStore.scopeDir(SlotScope(3)))
		if err != nil {
			t.Fatalf("ReadDir(scopeDir) error = %v", err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".tmp-") {
				t.Fatalf("leaked temporary snapshot directory %q", e.Name())
			}
		}
		got, err := store.Snapshot(ctx)
		if err != nil || got.Metadata.Index != 9 || !bytes.Equal(got.Data, snap9.Data) {
			t.Fatalf("Snapshot() = idx:%d data:%q err:%v, want snap9", got.Metadata.Index, got.Data, err)
		}
	})

	t.Run("narrowed_snapshot_lifecycle_mu_allows_concurrent_gc_without_deleting_active", func(t *testing.T) {
		raftPath := filepath.Join(t.TempDir(), "raft")
		snapPath := filepath.Join(t.TempDir(), "snapshots")
		db, err := Open(raftPath, Options{SnapshotPath: snapPath, SnapshotChunkSize: 8, SnapshotGCGrace: 0})
		if err != nil {
			t.Fatalf("Open() error = %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })

		published := make(chan string, 1)
		releasePublish := make(chan struct{})
		var releaseOnce sync.Once
		release := func() { releaseOnce.Do(func() { close(releasePublish) }) }
		t.Cleanup(release)

		db.snapshotAfterPublishTestHook = func(staged *stagedSnapshot) error {
			published <- staged.finalDir
			<-releasePublish
			return nil
		}

		snap := raftpb.Snapshot{
			Data:     []byte("active-published-payload"),
			Metadata: raftpb.SnapshotMetadata{Index: 5, Term: 1, ConfState: raftpb.ConfState{Voters: []uint64{1}}},
		}
		saveErrCh := make(chan error, 1)
		go func() {
			saveErrCh <- db.ForSlot(4).Save(context.Background(), multiraft.PersistentState{Snapshot: &snap})
		}()

		var finalDir string
		select {
		case finalDir = <-published:
		case <-time.After(2 * time.Second):
			t.Fatal("publish hook did not fire")
		}

		// GC must complete promptly without waiting on publishSnapshotAndCommit
		// and MUST NOT remove finalDir while it is protected in activeSnapshotPaths.
		gcErrCh := make(chan error, 1)
		go func() {
			gcErrCh <- db.runSnapshotGC(context.Background())
		}()
		select {
		case err := <-gcErrCh:
			if err != nil {
				t.Fatalf("concurrent runSnapshotGC error = %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("runSnapshotGC blocked on snapshotLifecycleMu during publishSnapshotAndCommit")
		}
		if _, err := os.Stat(finalDir); err != nil {
			t.Fatalf("active published finalDir removed prematurely by GC: %v", err)
		}

		release()
		select {
		case err := <-saveErrCh:
			if err != nil {
				t.Fatalf("Save(snap) error = %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Save(snap) did not finish")
		}
	})
}
