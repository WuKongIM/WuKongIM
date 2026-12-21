package meta

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// TestColdMultiSlotSnapshotExportOptContract defines all failure modes for
// cold multi-hashSlot snapshot growth refinement in exportHashSlotSnapshot:
//  1. A cold multi-hashSlot export (21 populated hash slots, ~60 KiB each,
//     zero prior hints) produces a byte-for-byte valid, CRC-verified WKDB
//     snapshot identical to a warm export.
//  2. After learning the first populated hashSlot's size, exportHashSlotSnapshot
//     pre-grows once for the remaining unhinted slots rather than doubling 5-6
//     times across multi-hundred-KiB buffers (TotalAlloc <= 2.0x final payload).
func TestColdMultiSlotSnapshotExportOptContract(t *testing.T) {
	store := openTestMetaStore(t)
	defer store.close(t)
	ctx := context.Background()

	pad := strings.Repeat("x", 480)
	hashSlots := make([]uint16, 21)
	for i := range hashSlots {
		hs := uint16(i + 1)
		hashSlots[i] = hs
		slot := store.db.HashSlot(hs)
		for u := 0; u < 100; u++ {
			uid := fmt.Sprintf("cold-snap-s%02d-u%03d", hs, u)
			tok := fmt.Sprintf("tok-%02d-%03d-%s", hs, u, pad)
			if err := slot.CreateUser(ctx, User{UID: uid, Token: tok}); err != nil {
				t.Fatalf("CreateUser(hs=%d u=%d): %v", hs, u, err)
			}
		}
	}

	// Ensure completely cold hints (all 0).
	for i := range store.db.slotSnapshotSizeHints {
		store.db.slotSnapshotSizeHints[i].Store(0)
	}
	store.db.slotSnapshotAvgBytes.Store(0)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	coldSnap, err := store.db.ExportHashSlotSnapshot(ctx, hashSlots)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatalf("cold ExportHashSlotSnapshot: %v", err)
	}
	warmSnap, err := store.db.ExportHashSlotSnapshot(ctx, hashSlots)
	if err != nil {
		t.Fatalf("warm ExportHashSlotSnapshot: %v", err)
	}
	if !bytes.Equal(coldSnap.Data, warmSnap.Data) || coldSnap.Stats != warmSnap.Stats {
		t.Fatalf("cold vs warm snapshot mismatch: %+v vs %+v", coldSnap.Stats, warmSnap.Stats)
	}
	decoded, err := decodeSlotSnapshotPayload(coldSnap.Data)
	if err != nil {
		t.Fatalf("decodeSlotSnapshotPayload: %v", err)
	}
	if decoded.Stats.EntryCount < 21*100 {
		t.Fatalf("entry count = %d, want >= %d", decoded.Stats.EntryCount, 21*100)
	}

	if !raceEnabled {
		allocDelta := after.TotalAlloc - before.TotalAlloc
		finalBytes := uint64(len(coldSnap.Data))
		// Without post-first-slot growth refinement, 84 KiB -> 168K -> 336K -> 672K -> 1.3M -> 2.6M
		// allocates >2.8x final snapshot bytes in intermediate doublings.
		maxAllowed := finalBytes*20/10 + 192<<10
		if allocDelta > maxAllowed {
			t.Fatalf("cold 21-slot ExportHashSlotSnapshot allocated %d bytes for %d-byte snapshot (ratio %.2fx, want <= %.2fx)",
				allocDelta, finalBytes, float64(allocDelta)/float64(finalBytes), float64(maxAllowed)/float64(finalBytes))
		}
	}
}
