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
