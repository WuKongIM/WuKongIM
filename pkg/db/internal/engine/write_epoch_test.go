package engine

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestQuiescentWriteEpoch(t *testing.T) {
	var nilDB *DB
	if _, ok := nilDB.QuiescentWriteEpoch(); ok {
		t.Fatal("nil DB must not report quiescent")
	}

	db, err := Open(t.TempDir(), Options{DisableSync: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	e0, ok := db.QuiescentWriteEpoch()
	if !ok || e0 != 0 {
		t.Fatalf("initial QuiescentWriteEpoch = (%d, %v), want (0, true)", e0, ok)
	}

	b := db.NewBatch()
	if err := b.Set([]byte("k1"), []byte("v1")); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if err := b.Commit(false); err != nil {
		t.Fatalf("Commit: %v", err)
	}
	_ = b.Close()

	e1, ok := db.QuiescentWriteEpoch()
	if !ok || e1 != e0+2 {
		t.Fatalf("post-commit QuiescentWriteEpoch = (%d, %v), want (%d, true)", e1, ok, e0+2)
	}

	// Simulate concurrent writers and verify quiescent samples are monotonic
	// and never panic or race under -race.
	var stop atomic.Bool
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			wb := db.NewBatch()
			_ = wb.Set([]byte("k-conc"), []byte{byte(i)})
			_ = wb.Commit(false)
			_ = wb.Close()
		}
		stop.Store(true)
	}()
	var prev uint64
	for !stop.Load() {
		if e, q := db.QuiescentWriteEpoch(); q {
			if e < prev {
				t.Fatalf("QuiescentWriteEpoch regressed: %d < %d", e, prev)
			}
			prev = e
		}
	}
	wg.Wait()

	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, ok := db.QuiescentWriteEpoch(); ok {
		t.Fatal("closed DB must not report quiescent")
	}
}
