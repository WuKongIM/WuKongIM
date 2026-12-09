package engine

import (
	"bytes"
	"errors"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
)

func TestDBViewAndViewLastKey(t *testing.T) {
	db, err := Open(t.TempDir(), Options{DisableSync: true})
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	defer db.Close()

	var called bool
	found, err := db.View([]byte("missing"), func([]byte) error {
		called = true
		return nil
	})
	if err != nil || found || called {
		t.Fatalf("View(missing) = (%v, %v, called=%v), want (false, nil, false)", found, err, called)
	}

	batch := db.NewBatch()
	if err := batch.Set([]byte("k:01"), []byte("v1")); err != nil {
		t.Fatal(err)
	}
	if err := batch.Set([]byte("k:02"), []byte("v2")); err != nil {
		t.Fatal(err)
	}
	if err := batch.Set([]byte("k:05"), []byte("v5")); err != nil {
		t.Fatal(err)
	}
	if err := batch.Set([]byte("l:01"), []byte("vl")); err != nil {
		t.Fatal(err)
	}
	if err := batch.Commit(false); err != nil {
		t.Fatal(err)
	}
	if err := batch.Close(); err != nil {
		t.Fatal(err)
	}

	var gotVal []byte
	found, err = db.View([]byte("k:02"), func(v []byte) error {
		gotVal = append(gotVal[:0], v...)
		return nil
	})
	if err != nil || !found || !bytes.Equal(gotVal, []byte("v2")) {
		t.Fatalf("View(k:02) = (%v, %v, %q), want (true, nil, v2)", found, err, gotVal)
	}

	wantErr := errors.New("decode boom")
	found, err = db.View([]byte("k:02"), func([]byte) error { return wantErr })
	if !found || !errors.Is(err, wantErr) {
		t.Fatalf("View(err) = (%v, %v), want (true, %v)", found, err, wantErr)
	}

	// ViewLastKey honors [start, end) exclusive upper bound.
	var lastKey []byte
	found, err = db.ViewLastKey([]byte("k:"), []byte("k:05"), func(k []byte) error {
		lastKey = append(lastKey[:0], k...)
		return nil
	})
	if err != nil || !found || !bytes.Equal(lastKey, []byte("k:02")) {
		t.Fatalf("ViewLastKey([k:, k:05)) = (%v, %v, %q), want (true, nil, k:02)", found, err, lastKey)
	}

	found, err = db.ViewLastKey([]byte("k:"), []byte("k:06"), func(k []byte) error {
		lastKey = append(lastKey[:0], k...)
		return nil
	})
	if err != nil || !found || !bytes.Equal(lastKey, []byte("k:05")) {
		t.Fatalf("ViewLastKey([k:, k:06)) = (%v, %v, %q), want (true, nil, k:05)", found, err, lastKey)
	}

	found, err = db.ViewLastKey([]byte("z:"), []byte("z:\xff"), func([]byte) error {
		t.Fatal("callback invoked for empty range")
		return nil
	})
	if err != nil || found {
		t.Fatalf("ViewLastKey(empty) = (%v, %v), want (false, nil)", found, err)
	}

	found, err = db.ViewLastKey([]byte("k:"), []byte("k:06"), func([]byte) error { return wantErr })
	if !found || !errors.Is(err, wantErr) {
		t.Fatalf("ViewLastKey(err) = (%v, %v), want (true, %v)", found, err, wantErr)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.View([]byte("k:02"), func([]byte) error { return nil }); !errors.Is(err, dberrors.ErrClosed) {
		t.Fatalf("View(closed) = %v, want ErrClosed", err)
	}
	if _, err := db.ViewLastKey([]byte("k:"), []byte("k:06"), func([]byte) error { return nil }); !errors.Is(err, dberrors.ErrClosed) {
		t.Fatalf("ViewLastKey(closed) = %v, want ErrClosed", err)
	}
}

func TestSnapshotViewAndIterViews(t *testing.T) {
	db, err := Open(t.TempDir(), Options{DisableSync: true})
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	defer db.Close()

	batch := db.NewBatch()
	if err := batch.Set([]byte("k:01"), []byte("v1")); err != nil {
		t.Fatal(err)
	}
	if err := batch.Set([]byte("k:02"), []byte("v2")); err != nil {
		t.Fatal(err)
	}
	if err := batch.Commit(false); err != nil {
		t.Fatal(err)
	}
	if err := batch.Close(); err != nil {
		t.Fatal(err)
	}

	snap, err := db.NewSnapshot()
	if err != nil {
		t.Fatalf("NewSnapshot(): %v", err)
	}

	// Mutate DB after snapshot to verify Snapshot.View reads the pinned view.
	later := db.NewBatch()
	if err := later.Set([]byte("k:02"), []byte("v2-new")); err != nil {
		t.Fatal(err)
	}
	if err := later.Set([]byte("k:03"), []byte("v3")); err != nil {
		t.Fatal(err)
	}
	if err := later.Commit(false); err != nil {
		t.Fatal(err)
	}
	if err := later.Close(); err != nil {
		t.Fatal(err)
	}

	var got []byte
	found, err := snap.View([]byte("k:02"), func(v []byte) error {
		got = append(got[:0], v...)
		return nil
	})
	if err != nil || !found || !bytes.Equal(got, []byte("v2")) {
		t.Fatalf("snap.View(k:02) = (%v, %v, %q), want (true, nil, v2)", found, err, got)
	}

	called := false
	found, err = snap.View([]byte("k:03"), func([]byte) error {
		called = true
		return nil
	})
	if err != nil || found || called {
		t.Fatalf("snap.View(k:03) = (%v, %v, called=%v), want (false, nil, false)", found, err, called)
	}

	wantErr := errors.New("snap callback boom")
	found, err = snap.View([]byte("k:01"), func([]byte) error { return wantErr })
	if !found || !errors.Is(err, wantErr) {
		t.Fatalf("snap.View(err) = (%v, %v), want (true, %v)", found, err, wantErr)
	}

	iter, err := snap.NewIter(Span{Start: []byte("k:"), End: []byte("k:\xff")}, IterOptions{})
	if err != nil {
		t.Fatalf("snap.NewIter(): %v", err)
	}
	var keys, vals []string
	for ok := iter.First(); ok; ok = iter.Next() {
		kv := iter.KeyView()
		vv, err := iter.ValueView()
		if err != nil {
			t.Fatalf("ValueView(): %v", err)
		}
		keys = append(keys, string(kv))
		vals = append(vals, string(vv))
	}
	if err := iter.Error(); err != nil {
		t.Fatalf("iter.Error(): %v", err)
	}
	if err := iter.Close(); err != nil {
		t.Fatalf("iter.Close(): %v", err)
	}
	if len(keys) != 2 || keys[0] != "k:01" || keys[1] != "k:02" || vals[0] != "v1" || vals[1] != "v2" {
		t.Fatalf("iter views = keys %v vals %v, want [k:01 k:02] [v1 v2]", keys, vals)
	}
	if iter.KeyView() != nil {
		t.Fatalf("closed iter.KeyView() = %v, want nil", iter.KeyView())
	}
	if vv, err := iter.ValueView(); err != nil || vv != nil {
		t.Fatalf("closed iter.ValueView() = (%v, %v), want (nil, nil)", vv, err)
	}

	if err := snap.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := snap.View([]byte("k:01"), func([]byte) error { return nil }); !errors.Is(err, dberrors.ErrClosed) {
		t.Fatalf("closed snap.View() = %v, want ErrClosed", err)
	}
	var nilSnap *Snapshot
	if _, err := nilSnap.View([]byte("k:01"), func([]byte) error { return nil }); !errors.Is(err, dberrors.ErrClosed) {
		t.Fatalf("nil snap.View() = %v, want ErrClosed", err)
	}
}
