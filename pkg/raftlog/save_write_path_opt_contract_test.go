package raftlog

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"go.etcd.io/raft/v3/raftpb"
)

func TestSaveWritePathConfStateDerivationFailureModes(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Fatalf("Close() error = %v", closeErr)
		}
	}()

	scope := SlotScope(71)
	store := db.ForSlot(71)

	cc1 := mustMarshalConfChange(t, raftpb.ConfChange{Type: raftpb.ConfChangeAddNode, NodeID: 1})
	cc2 := mustMarshalConfChange(t, raftpb.ConfChange{Type: raftpb.ConfChangeAddNode, NodeID: 2})
	cc3 := mustMarshalConfChange(t, raftpb.ConfChange{Type: raftpb.ConfChangeAddNode, NodeID: 3})

	// Bootstrap 3 voters committed at index 3.
	if err := store.Save(ctx, multiraft.PersistentState{
		Entries: []raftpb.Entry{
			{Index: 1, Term: 1, Type: raftpb.EntryConfChange, Data: cc1},
			{Index: 2, Term: 1, Type: raftpb.EntryConfChange, Data: cc2},
			{Index: 3, Term: 1, Type: raftpb.EntryConfChange, Data: cc3},
		},
		HardState: &raftpb.HardState{Term: 1, Vote: 1, Commit: 3},
	}); err != nil {
		t.Fatalf("Save(bootstrap) error = %v", err)
	}
	assertScopeMetaMatchesDerived(t, store, []uint64{1, 2, 3}, nil)

	// Pure normal tail appends and commit advances must keep exact ConfState.
	for i := uint64(4); i <= 8; i++ {
		if err := store.Save(ctx, multiraft.PersistentState{
			Entries:   []raftpb.Entry{{Index: i, Term: 1, Type: raftpb.EntryNormal, Data: []byte("normal-entry")}},
			HardState: &raftpb.HardState{Term: 1, Vote: 1, Commit: i},
		}); err != nil {
			t.Fatalf("Save(normal %d) error = %v", i, err)
		}
		assertScopeMetaMatchesDerived(t, store, []uint64{1, 2, 3}, nil)
	}

	// Uncommitted ConfChangeV2 adding learner 4 at index 9 must NOT appear while Commit=8.
	cc4 := mustMarshalConfChangeV2(t, raftpb.ConfChangeV2{
		Changes: []raftpb.ConfChangeSingle{{Type: raftpb.ConfChangeAddLearnerNode, NodeID: 4}},
	})
	if err := store.Save(ctx, multiraft.PersistentState{
		Entries:   []raftpb.Entry{{Index: 9, Term: 1, Type: raftpb.EntryConfChangeV2, Data: cc4}},
		HardState: &raftpb.HardState{Term: 1, Vote: 1, Commit: 8},
	}); err != nil {
		t.Fatalf("Save(uncommitted learner 4) error = %v", err)
	}
	assertScopeMetaMatchesDerived(t, store, []uint64{1, 2, 3}, nil)

	// Truncating uncommitted index 9 with a normal entry must prevent learner 4 from ever taking effect.
	if err := store.Save(ctx, multiraft.PersistentState{
		Entries:   []raftpb.Entry{{Index: 9, Term: 2, Type: raftpb.EntryNormal, Data: []byte("replace-tail")}},
		HardState: &raftpb.HardState{Term: 2, Vote: 1, Commit: 9},
	}); err != nil {
		t.Fatalf("Save(truncate uncommitted confchange) error = %v", err)
	}
	assertScopeMetaMatchesDerived(t, store, []uint64{1, 2, 3}, nil)

	// Append uncommitted learner 5 at index 10 (Commit=9), then fail commit at index 10.
	cc5 := mustMarshalConfChangeV2(t, raftpb.ConfChangeV2{
		Changes: []raftpb.ConfChangeSingle{{Type: raftpb.ConfChangeAddLearnerNode, NodeID: 5}},
	})
	if err := store.Save(ctx, multiraft.PersistentState{
		Entries:   []raftpb.Entry{{Index: 10, Term: 2, Type: raftpb.EntryConfChangeV2, Data: cc5}},
		HardState: &raftpb.HardState{Term: 2, Vote: 1, Commit: 9},
	}); err != nil {
		t.Fatalf("Save(uncommitted learner 5) error = %v", err)
	}
	assertScopeMetaMatchesDerived(t, store, []uint64{1, 2, 3}, nil)

	injected := errors.New("injected write commit error")
	db.writeCommitTestHook = func() error { return injected }
	err = store.Save(ctx, multiraft.PersistentState{
		HardState: &raftpb.HardState{Term: 2, Vote: 1, Commit: 10},
	})
	db.writeCommitTestHook = nil
	if !errors.Is(err, injected) {
		t.Fatalf("Save(failed commit advance) error = %v, want %v", err, injected)
	}
	// Failed commit must NOT poison cached ConfState or prevent subsequent commit from applying learner 5.
	assertScopeMetaMatchesDerived(t, store, []uint64{1, 2, 3}, nil)

	if err := store.Save(ctx, multiraft.PersistentState{
		HardState: &raftpb.HardState{Term: 2, Vote: 1, Commit: 10},
	}); err != nil {
		t.Fatalf("Save(commit learner 5) error = %v", err)
	}
	assertScopeMetaMatchesDerived(t, store, []uint64{1, 2, 3}, []uint64{5})

	// Commit moving backward must recompute accurately instead of keeping stale ConfState.
	if err := store.Save(ctx, multiraft.PersistentState{
		HardState: &raftpb.HardState{Term: 2, Vote: 1, Commit: 9},
	}); err != nil {
		t.Fatalf("Save(commit rollback) error = %v", err)
	}
	assertScopeMetaMatchesDerived(t, store, []uint64{1, 2, 3}, nil)

	// Re-commit index 10 then apply snapshot changing ConfState.
	if err := store.Save(ctx, multiraft.PersistentState{
		HardState: &raftpb.HardState{Term: 2, Vote: 1, Commit: 10},
	}); err != nil {
		t.Fatalf("Save(recommit 10) error = %v", err)
	}
	assertScopeMetaMatchesDerived(t, store, []uint64{1, 2, 3}, []uint64{5})

	snap := raftpb.Snapshot{
		Data: []byte("snapshot-payload"),
		Metadata: raftpb.SnapshotMetadata{
			Index: 12,
			Term:  3,
			ConfState: raftpb.ConfState{
				Voters:   []uint64{1, 2, 5},
				Learners: []uint64{6},
			},
		},
	}
	if err := store.Save(ctx, multiraft.PersistentState{
		Snapshot:  &snap,
		HardState: &raftpb.HardState{Term: 3, Vote: 1, Commit: 12},
	}); err != nil {
		t.Fatalf("Save(snapshot) error = %v", err)
	}
	assertScopeMetaMatchesDerived(t, store, []uint64{1, 2, 5}, []uint64{6})

	// Follow-up normal write after snapshot must keep snapshot ConfState intact.
	if err := store.Save(ctx, multiraft.PersistentState{
		Entries:   []raftpb.Entry{{Index: 13, Term: 3, Type: raftpb.EntryNormal, Data: []byte("post-snap")}},
		HardState: &raftpb.HardState{Term: 3, Vote: 1, Commit: 13},
	}); err != nil {
		t.Fatalf("Save(post-snapshot normal) error = %v", err)
	}
	assertScopeMetaMatchesDerived(t, store, []uint64{1, 2, 5}, []uint64{6})
	_ = scope
}

func TestSaveWritePathConcurrentPoolingAndCloseSafety(t *testing.T) {
	ctx := context.Background()
	db, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	const scopes = 8
	const writesPerScope = 25
	var wg sync.WaitGroup
	errCh := make(chan error, scopes)
	for s := 1; s <= scopes; s++ {
		slotID := uint64(100 + s)
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := db.ForSlot(slotID).(*pebbleStore)
			for i := uint64(1); i <= writesPerScope; i++ {
				if err := st.Save(ctx, multiraft.PersistentState{
					Entries:   []raftpb.Entry{{Index: i, Term: 1, Type: raftpb.EntryNormal, Data: []byte("payload")}},
					HardState: &raftpb.HardState{Term: 1, Vote: 1, Commit: i},
				}); err != nil {
					errCh <- err
					return
				}
				if err := st.MarkApplied(ctx, i); err != nil {
					errCh <- err
					return
				}
				if i == 1 {
					if err := st.MarkConfigApplied(ctx, 1); err != nil {
						errCh <- err
						return
					}
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent write error = %v", err)
	}

	for s := 1; s <= scopes; s++ {
		st := db.ForSlot(uint64(100 + s)).(*pebbleStore)
		state, err := st.InitialState(ctx)
		if err != nil {
			t.Fatalf("InitialState(slot=%d) error = %v", 100+s, err)
		}
		if state.AppliedIndex != writesPerScope || state.ConfigAppliedIndex != 1 || state.HardState.Commit != writesPerScope {
			t.Fatalf("InitialState(slot=%d) state mismatch: %+v", 100+s, state)
		}
	}

	if err := db.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	// Writes after Close must fail closed with errWriteNotEnqueued without hanging.
	closedStore := db.ForSlot(101).(*pebbleStore)
	if err := closedStore.Save(ctx, multiraft.PersistentState{HardState: &raftpb.HardState{Term: 2, Commit: writesPerScope}}); !errors.Is(err, errWriteNotEnqueued) {
		t.Fatalf("Save after Close error = %v, want %v", err, errWriteNotEnqueued)
	}
	if err := closedStore.MarkApplied(ctx, writesPerScope+1); !errors.Is(err, errWriteNotEnqueued) {
		t.Fatalf("MarkApplied after Close error = %v, want %v", err, errWriteNotEnqueued)
	}
	if err := closedStore.MarkConfigApplied(ctx, 2); !errors.Is(err, errWriteNotEnqueued) {
		t.Fatalf("MarkConfigApplied after Close error = %v, want %v", err, errWriteNotEnqueued)
	}
}

func TestSaveWritePathFixedEncodersAndLogMetaMarshalParity(t *testing.T) {
	scope := SlotScope(42)
	for _, rt := range []byte{
		recordTypeHardState,
		recordTypeAppliedIndex,
		recordTypeSnapshot,
		recordTypeMeta,
		recordTypeConfigIndex,
		recordTypeEntry,
	} {
		fixed := encodeMetaKeyFixed(scope, rt)
		want := encodeMetaKey(scope, rt)
		if !bytes.Equal(fixed[:], want) {
			t.Fatalf("encodeMetaKeyFixed(rt=%x) = %x, want %x", rt, fixed[:], want)
		}
	}
	entryFixed := encodeEntryKeyFixed(scope, 123456789)
	entryWant := encodeEntryKey(scope, 123456789)
	if !bytes.Equal(entryFixed[:], entryWant) {
		t.Fatalf("encodeEntryKeyFixed = %x, want %x", entryFixed[:], entryWant)
	}

	meta := logMeta{
		FirstIndex:    1,
		LastIndex:     99,
		AppliedIndex:  95,
		SnapshotIndex: 10,
		SnapshotTerm:  2,
		ConfState: raftpb.ConfState{
			Voters:   []uint64{1, 2, 3},
			Learners: []uint64{4},
		},
	}
	wantBytes, err := meta.Marshal()
	if err != nil {
		t.Fatalf("meta.Marshal() error = %v", err)
	}
	gotBytes, err := meta.marshalInto(make([]byte, 0, 256))
	if err != nil {
		t.Fatalf("meta.marshalInto() error = %v", err)
	}
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("meta.marshalInto() = %x, want %x", gotBytes, wantBytes)
	}
}

func assertScopeMetaMatchesDerived(t *testing.T, store multiraft.Storage, wantVoters, wantLearners []uint64) {
	t.Helper()
	ps := store.(*pebbleStore)
	view, err := ps.loadSnapshotMetaView(context.Background())
	if err != nil {
		t.Fatalf("loadSnapshotMetaView() error = %v", err)
	}
	if !reflect.DeepEqual(view.meta.ConfState.Voters, wantVoters) || !reflect.DeepEqual(view.meta.ConfState.Learners, wantLearners) {
		t.Fatalf("persisted meta ConfState = %+v, want voters=%v learners=%v", view.meta.ConfState, wantVoters, wantLearners)
	}
	// Cross-check against fresh deriveConfState from Pebble.
	hs, err := ps.loadHardState()
	if err != nil {
		t.Fatalf("loadHardState() error = %v", err)
	}
	activeFirst := uint64(0)
	if view.hasManifest {
		activeFirst = view.manifest.Index + 1
	}
	entries, err := ps.loadEntries(activeFirst, 0)
	if err != nil {
		t.Fatalf("loadEntries() error = %v", err)
	}
	var snap raftpb.Snapshot
	if view.hasManifest {
		snap = snapshotFromManifest(view.manifest)
	}
	derived, err := deriveConfState(snap, entries, hs.Commit)
	if err != nil {
		t.Fatalf("deriveConfState() error = %v", err)
	}
	if !confStateEqual(view.meta.ConfState, derived) {
		t.Fatalf("persisted ConfState %+v != derived %+v", view.meta.ConfState, derived)
	}
}
