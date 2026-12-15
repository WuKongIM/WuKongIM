package engine

import (
	"testing"
)

// TestWALFsyncCacheOptContract locks the caching and invalidation contracts for
// DB.MetricsSnapshot's WAL fsync summary:
//  1. Repeated MetricsSnapshot calls on an unchanged DB hit the cached
//     WALFsyncSnapshot without calling walFsyncSummary again.
//  2. Any synced Commit(true) immediately invalidates the cache and refreshes
//     WALFsync.Count on the next MetricsSnapshot call.
func TestWALFsyncCacheOptContract(t *testing.T) {
	db, err := Open(t.TempDir(), Options{})
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	defer func() { _ = db.Close() }()

	// Initial synced write so WALFsync.Count > 0.
	commitOne := func(k, v string) {
		b := db.NewBatch()
		if err := b.Set([]byte(k), []byte(v)); err != nil {
			t.Fatalf("Set: %v", err)
		}
		if err := b.Commit(true); err != nil {
			t.Fatalf("Commit(true): %v", err)
		}
		_ = b.Close()
	}

	commitOne("k1", "v1")
	snap1 := db.MetricsSnapshot()
	if snap1.WALFsync.Count == 0 {
		t.Fatalf("expected WALFsync.Count > 0 after first synced commit")
	}
	refreshesAfter1 := db.walFsyncCache.refreshes.Load()
	if refreshesAfter1 != 1 {
		t.Fatalf("refreshes after 1st snapshot = %d, want 1", refreshesAfter1)
	}

	// Repeated snapshot without any intervening writes must hit cache.
	for i := 0; i < 10; i++ {
		snap := db.MetricsSnapshot()
		if snap.WALFsync != snap1.WALFsync {
			t.Fatalf("cached WALFsync mismatch on idle poll %d: got %+v, want %+v", i, snap.WALFsync, snap1.WALFsync)
		}
	}
	if got := db.walFsyncCache.refreshes.Load(); got != refreshesAfter1 {
		t.Fatalf("idle MetricsSnapshot calls triggered %d extra walFsyncSummary refreshes", got-refreshesAfter1)
	}

	// Another synced commit must invalidate cache and observe higher WALFsync.Count.
	commitOne("k2", "v2")
	snap2 := db.MetricsSnapshot()
	if snap2.WALFsync.Count <= snap1.WALFsync.Count {
		t.Fatalf("expected WALFsync.Count to grow after 2nd synced commit: %d <= %d", snap2.WALFsync.Count, snap1.WALFsync.Count)
	}
	if got := db.walFsyncCache.refreshes.Load(); got != refreshesAfter1+1 {
		t.Fatalf("refreshes after 2nd synced commit = %d, want %d", got, refreshesAfter1+1)
	}
}
