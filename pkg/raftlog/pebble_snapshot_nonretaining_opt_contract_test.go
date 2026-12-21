package raftlog

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"go.etcd.io/raft/v3/raftpb"
)

// TestPebbleNonRetainingSnapshotDataOptContract defines the failure modes for
// pebbleStore's multiraft.NonRetainingSnapshotStorage contract before
// implementation:
//  1. pebbleStore implements multiraft.NonRetainingSnapshotStorage and reports
//     DoesNotRetainSnapshotData() == true.
//  2. After SaveSnapshotWithApplied returns, mutating or zeroing the caller's
//     snap.Data slice in-place MUST NOT corrupt subsequent Snapshot() reads or
//     reopened snapshots on disk.
func TestPebbleNonRetainingSnapshotDataOptContract(t *testing.T) {
	raftPath := filepath.Join(t.TempDir(), "raft")
	snapPath := filepath.Join(t.TempDir(), "snapshots")
	db, err := Open(raftPath, Options{SnapshotPath: snapPath, SnapshotChunkSize: 16, SnapshotGCGrace: 0})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer func() { _ = db.Close() }()

	store := db.ForSlot(1)
	nr, ok := store.(multiraft.NonRetainingSnapshotStorage)
	if !ok {
		t.Fatal("pebbleStore must implement multiraft.NonRetainingSnapshotStorage")
	}
	if !nr.DoesNotRetainSnapshotData() {
		t.Fatal("pebbleStore.DoesNotRetainSnapshotData() = false, want true")
	}
	atomicStore, ok := store.(multiraft.AtomicSnapshotAppliedStorage)
	if !ok {
		t.Fatal("pebbleStore must implement multiraft.AtomicSnapshotAppliedStorage")
	}

	ctx := context.Background()
	hs := raftpb.HardState{Term: 1, Commit: 6}
	entries := make([]raftpb.Entry, 0, 6)
	for i := uint64(1); i <= 6; i++ {
		entries = append(entries, raftpb.Entry{Index: i, Term: 1, Type: raftpb.EntryNormal, Data: []byte("e")})
	}
	if err := store.Save(ctx, multiraft.PersistentState{HardState: &hs, Entries: entries}); err != nil {
		t.Fatalf("Save(entries) error = %v", err)
	}

	payload := bytes.Repeat([]byte("snapshot-payload-data-"), 64)
	want := append([]byte(nil), payload...)
	snap := raftpb.Snapshot{
		Data: payload,
		Metadata: raftpb.SnapshotMetadata{
			Index:     5,
			Term:      1,
			ConfState: raftpb.ConfState{Voters: []uint64{1}},
		},
	}
	if err := atomicStore.SaveSnapshotWithApplied(ctx, snap, 5); err != nil {
		t.Fatalf("SaveSnapshotWithApplied() error = %v", err)
	}

	// Mutate caller's slice in-place immediately after return to prove
	// pebbleStore does not retain any alias to snap.Data.
	for i := range payload {
		payload[i] = 0xFF
	}

	got, err := store.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot() error = %v", err)
	}
	if !bytes.Equal(got.Data, want) {
		t.Fatalf("Snapshot().Data corrupted after caller mutated snap.Data in place")
	}
}
