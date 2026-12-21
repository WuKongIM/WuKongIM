package meta

import (
	"bytes"
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// TestSnapshotColdGrowthOptContract defines all failure modes for skewed cold
// multi-hashSlot snapshot exports where the first populated hash slot is much
// smaller than subsequent hash slots:
//  1. Exported WKDB bytes and CRC32 are byte-for-byte identical between cold
//     and warm exports.
//  2. Adaptive rolling-average boundary pre-growth avoids chained multi-MiB
//     slice doublings inside appendSlotSnapshotEntry (TotalAlloc <= 2.3x final
//     snapshot size even when hash slot 0 is 50x smaller than hash slots 1..15).
func TestSnapshotColdGrowthOptContract(t *testing.T) {
	store := openTestMetaStore(t)
	defer store.close(t)
	ctx := context.Background()

	pad := strings.Repeat("z", 1900)
	hashSlots := make([]uint16, 16)
	for i := range hashSlots {
		hs := uint16(i + 1)
		hashSlots[i] = hs
		slot := store.db.HashSlot(hs)
		rows := 50
		if i == 0 {
			// Deliberately tiny first hash slot to expose single-shot idx==0 under-projection.
			rows = 1
		}
		for u := 0; u < rows; u++ {
			uid := fmt.Sprintf("skew-s%02d-u%03d", hs, u)
			tok := fmt.Sprintf("tok-%02d-%03d-%s", hs, u, pad)
			if err := slot.CreateUser(ctx, User{UID: uid, Token: tok}); err != nil {
				t.Fatalf("CreateUser(hs=%d u=%d): %v", hs, u, err)
			}
		}
	}

	// Ensure completely cold hints.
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
		t.Fatalf("cold vs warm mismatch: %+v vs %+v", coldSnap.Stats, warmSnap.Stats)
	}
	decoded, err := decodeSlotSnapshotPayload(coldSnap.Data)
	if err != nil {
		t.Fatalf("decodeSlotSnapshotPayload: %v", err)
	}
	if decoded.Stats.EntryCount < 1+15*50 {
		t.Fatalf("entry count = %d, want >= %d", decoded.Stats.EntryCount, 1+15*50)
	}
	if cap(coldSnap.Data) > maxSlotSnapshotPreallocBytes+64 {
		t.Fatalf("coldSnap cap %d exceeded maxSlotSnapshotPreallocBytes", cap(coldSnap.Data))
	}

	if !raceEnabled {
		allocDelta := after.TotalAlloc - before.TotalAlloc
		finalBytes := uint64(len(coldSnap.Data))
		// Without rolling-average boundary re-projection, idx==0 only allocates ~64 KiB
		// and then appendSlotSnapshotEntry doubles 64K->128K->256K->512K->1M->2M->4M
		// (> 3.0x finalBytes). With rolling boundary re-projection at slot 1, it grows
		// cleanly once to ~1.5x remaining, keeping TotalAlloc <= 2.3x finalBytes.
		maxAllowed := finalBytes*23/10 + 192<<10
		if allocDelta > maxAllowed {
			t.Fatalf("skewed cold 16-slot ExportHashSlotSnapshot allocated %d bytes for %d-byte snapshot (ratio %.2fx, want <= %.2fx)",
				allocDelta, finalBytes, float64(allocDelta)/float64(finalBytes), float64(maxAllowed)/float64(finalBytes))
		}
	}
}
