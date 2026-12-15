package message

import (
	"fmt"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
)

// TestChannelRegistryEntryPoolOptContract defines all failure modes for
// recycling non-log-exposed channelEntry structs in channelRegistry before
// implementation:
//  1. Warm acquireEntry + releaseLease cycles recycle channelEntry via bounded
//     entryFree with 0 allocs/op.
//  2. Entries exposed via acquire() (*ChannelLog) are NEVER recycled, so a
//     closed ChannelLog forever observes detached==true without racing against
//     subsequent acquisitions of the same or different channel keys.
//  3. Concurrent acquireEntry + acquire on the same active key marks the entry
//     log-exposed under r.mu so it is never recycled upon final release.
//  4. Recycled entries clear ALL mutable fields (including authorityPromise,
//     leo, loaded, retentionRead, ordinaryIndexProofEpoch) so a subsequent
//     different channel key never inherits stale state.
//  5. Free list respects maxEntryFree bound, retainPin/releasePin lifecycle,
//     and detachEntries() cleanup on DB close.
func TestChannelRegistryEntryPoolOptContract(t *testing.T) {
	eng, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()
	db := eng.db

	reg := db.registry
	keyA := ChannelKey("2:pool-ch-a")
	idA := ChannelID{ID: "pool-ch-a", Type: 2}
	keyB := ChannelKey("2:pool-ch-b")
	idB := ChannelID{ID: "pool-ch-b", Type: 2}

	// 1. Acquire+release via acquireEntry populates entryFree and reuses the pointer.
	e1, err := reg.acquireEntry(db, keyA, idA)
	if err != nil {
		t.Fatalf("acquireEntry(A): %v", err)
	}
	e1.leo.Store(42)
	e1.loaded.Store(true)
	e1.ordinaryIndexProofEpoch.Store(99)
	e1.authorityPromise = authorityPromiseCache{
		loaded:     true,
		generation: 7,
		present:    true,
		promise:    AuthorityPromise{ChannelEpoch: 3, LeaderTerm: 4, FenceVersion: 5},
	}
	reg.releaseLease(e1)

	reg.mu.Lock()
	freeAfterA := reg.entryFreeCount
	reg.mu.Unlock()
	if freeAfterA != 1 {
		t.Fatalf("entryFreeCount after non-log release = %d, want 1", freeAfterA)
	}

	// 4. Acquiring a DIFFERENT key reuses e1 with ALL mutable fields scrubbed!
	e2, err := reg.acquireEntry(db, keyB, idB)
	if err != nil {
		t.Fatalf("acquireEntry(B): %v", err)
	}
	if e2 != e1 {
		t.Fatalf("expected recycled channelEntry pointer reuse, got %p vs %p", e2, e1)
	}
	if e2.key != keyB || e2.id != idB {
		t.Fatalf("reused entry identity = (%q, %+v), want (%q, %+v)", e2.key, e2.id, keyB, idB)
	}
	if e2.leo.Load() != 0 || e2.loaded.Load() || e2.ordinaryIndexProofEpoch.Load() != 0 || e2.detached.Load() {
		t.Fatalf("stale atomic fields leaked onto reused entry: leo=%d loaded=%v epoch=%d detached=%v",
			e2.leo.Load(), e2.loaded.Load(), e2.ordinaryIndexProofEpoch.Load(), e2.detached.Load())
	}
	if e2.authorityPromise != (authorityPromiseCache{}) {
		t.Fatalf("stale authorityPromise leaked onto reused entry: %+v", e2.authorityPromise)
	}
	reg.releaseLease(e2)

	// 2. Entry exposed via acquire() (*ChannelLog) is NEVER recycled and stays detached forever.
	logHandle, err := reg.acquire(db, keyA, idA)
	if err != nil {
		t.Fatalf("acquire(A): %v", err)
	}
	logEntry := logHandle.channelEntry
	if err := logHandle.Close(); err != nil {
		t.Fatalf("ChannelLog.Close: %v", err)
	}
	if !logEntry.detached.Load() {
		t.Fatal("closed ChannelLog's entry must remain detached")
	}
	e3, err := reg.acquireEntry(db, keyA, idA)
	if err != nil {
		t.Fatalf("acquireEntry(A) after log close: %v", err)
	}
	if e3 == logEntry {
		t.Fatal("log-exposed channelEntry MUST NOT be recycled")
	}
	reg.releaseLease(e3)

	// 3. Shared active entry: acquireEntry first, then acquire() joins while active -> MUST NOT recycle.
	shared1, err := reg.acquireEntry(db, keyA, idA)
	if err != nil {
		t.Fatalf("acquireEntry shared: %v", err)
	}
	sharedLog, err := reg.acquire(db, keyA, idA)
	if err != nil {
		t.Fatalf("acquire shared: %v", err)
	}
	if sharedLog.channelEntry != shared1 {
		t.Fatal("expected shared canonical entry")
	}
	reg.releaseLease(shared1)
	if err := sharedLog.Close(); err != nil {
		t.Fatalf("sharedLog.Close: %v", err)
	}
	if !shared1.detached.Load() {
		t.Fatal("shared log-exposed entry must stay detached after final release")
	}
	afterShared, err := reg.acquireEntry(db, keyB, idB)
	if err != nil {
		t.Fatalf("acquireEntry after shared: %v", err)
	}
	if afterShared == shared1 {
		t.Fatal("entry joined by ChannelLog while active MUST NOT be recycled")
	}
	reg.releaseLease(afterShared)

	// 5. Pin lifetime: entry with background pin is not recycled until releasePin drops refs to 0.
	pinned, err := reg.acquireEntry(db, keyA, idA)
	if err != nil {
		t.Fatalf("acquireEntry pinned: %v", err)
	}
	if err := reg.retainPin(pinned); err != nil {
		t.Fatalf("retainPin: %v", err)
	}
	reg.releaseLease(pinned)
	if pinned.detached.Load() {
		t.Fatal("entry with active background pin must not detach on releaseLease")
	}
	reg.releasePin(pinned)

	// 6. Bounded freelist cap (never exceeds maxEntryFree).
	const overCap = maxEntryFree + 32
	held := make([]*channelEntry, 0, overCap)
	for i := 0; i < overCap; i++ {
		k := ChannelKey(fmt.Sprintf("2:cap-ch-%d", i))
		e, aerr := reg.acquireEntry(db, k, ChannelID{ID: fmt.Sprintf("cap-ch-%d", i), Type: 2})
		if aerr != nil {
			t.Fatalf("acquireEntry(%d): %v", i, aerr)
		}
		held = append(held, e)
	}
	for _, e := range held {
		reg.releaseLease(e)
	}
	reg.mu.Lock()
	capped := reg.entryFreeCount
	reg.mu.Unlock()
	if capped != maxEntryFree {
		t.Fatalf("entryFreeCount = %d, want capped at %d", capped, maxEntryFree)
	}

	// 7. Concurrent mixed acquireEntry + acquire + close stress under -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				k := ChannelKey(fmt.Sprintf("2:race-ch-%d", i%16))
				id := ChannelID{ID: fmt.Sprintf("race-ch-%d", i%16), Type: 2}
				if (worker+i)%5 == 0 {
					l, lerr := reg.acquire(db, k, id)
					if lerr == nil {
						_ = l.Close()
					}
				} else {
					e, aerr := reg.acquireEntry(db, k, id)
					if aerr == nil {
						reg.releaseLease(e)
					}
				}
			}
		}(g)
	}
	wg.Wait()

	// 8. Steady-state acquireEntry + releaseLease on warm key allocates 0.
	warmKey := ChannelKey("2:zero-alloc-warm")
	warmID := ChannelID{ID: "zero-alloc-warm", Type: 2}
	eWarm, err := reg.acquireEntry(db, warmKey, warmID)
	if err != nil {
		t.Fatalf("warm prime: %v", err)
	}
	reg.releaseLease(eWarm)
	allocs := testing.AllocsPerRun(200, func() {
		e, aerr := reg.acquireEntry(db, warmKey, warmID)
		if aerr != nil {
			t.Fatalf("acquireEntry: %v", aerr)
		}
		reg.releaseLease(e)
	})
	if allocs != 0 {
		t.Fatalf("warm acquireEntry+releaseLease allocs/op = %.1f, want 0", allocs)
	}

	// 9. detachEntries on DB close clears entryFree and rejects new acquisitions.
	if err := eng.Close(); err != nil {
		t.Fatalf("eng.Close: %v", err)
	}
	reg.mu.Lock()
	afterCloseFree := reg.entryFreeCount
	reg.mu.Unlock()
	if afterCloseFree != 0 {
		t.Fatalf("entryFreeCount after close = %d, want 0", afterCloseFree)
	}
	if _, err := reg.acquireEntry(db, warmKey, warmID); err != dberrors.ErrClosed {
		t.Fatalf("acquireEntry after close = %v, want ErrClosed", err)
	}
}

func BenchmarkChannelRegistryAcquireReleaseEntry(b *testing.B) {
	eng, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open: %v", err)
	}
	defer func() { _ = eng.Close() }()
	db := eng.db
	key := ChannelKey("2:bench-entry-pool")
	id := ChannelID{ID: "bench-entry-pool", Type: 2}
	e, err := db.registry.acquireEntry(db, key, id)
	if err != nil {
		b.Fatalf("prime: %v", err)
	}
	db.registry.releaseLease(e)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ent, aerr := db.registry.acquireEntry(db, key, id)
		if aerr != nil {
			b.Fatalf("acquireEntry: %v", aerr)
		}
		db.registry.releaseLease(ent)
	}
}
