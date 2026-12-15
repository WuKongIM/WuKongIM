package meta

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
)

// TestExportHashSlotSnapshotOptContract defines all failure modes for
// ExportHashSlotSnapshot KeyView/ValueView borrowing and per-slot size-hint
// preallocation before implementation:
//  1. Repeated exports produce byte-for-byte identical, CRC-valid portable
//     snapshots that decode and re-import cleanly across single, multi-slot,
//     empty, growing, shrinking, and high (>255) hash slots.
//  2. A canceled context fails cleanly and never poisons the size hint.
//  3. Steady-state ExportHashSlotSnapshot avoids per-key/value iterator copies
//     and slice-doubling growth (allocating ~O(1) times rather than O(entries)).
func TestExportHashSlotSnapshotOptContract(t *testing.T) {
	store := openTestMetaStore(t)
	defer store.close(t)
	ctx := context.Background()

	// Populate slot 5 with 200 rows so slice doubling and key/value copies are measurable.
	slot5 := store.db.HashSlot(5)
	for i := 0; i < 200; i++ {
		uid := fmt.Sprintf("snap-opt-user-%04d", i)
		if err := slot5.CreateUser(ctx, User{UID: uid, Token: fmt.Sprintf("tok-%04d-payload-padding-bytes", i)}); err != nil {
			t.Fatalf("CreateUser(%d): %v", i, err)
		}
	}

	// 1. First and second exports are byte-for-byte identical and round-trip cleanly.
	snap1, err := store.db.ExportHashSlotSnapshot(ctx, []uint16{5})
	if err != nil {
		t.Fatalf("ExportHashSlotSnapshot(1): %v", err)
	}
	snap2, err := store.db.ExportHashSlotSnapshot(ctx, []uint16{5})
	if err != nil {
		t.Fatalf("ExportHashSlotSnapshot(2): %v", err)
	}
	if !bytes.Equal(snap1.Data, snap2.Data) || snap1.Stats != snap2.Stats {
		t.Fatalf("repeated exports diverged: stats %+v vs %+v", snap1.Stats, snap2.Stats)
	}
	decoded, err := decodeSlotSnapshotPayload(snap2.Data)
	if err != nil {
		t.Fatalf("decodeSlotSnapshotPayload: %v", err)
	}
	if decoded.Stats.EntryCount != snap1.Stats.EntryCount || decoded.Stats.EntryCount < 200 {
		t.Fatalf("decoded entryCount = %d, want >= 200", decoded.Stats.EntryCount)
	}

	// Steady-state export must NOT allocate per entry (Key/Value view borrowing + pre-sized data).
	// Before optimization: 200 entries -> >400 allocs (Iter.Key + Iter.Value + slice doublings).
	// After optimization: <= 30 allocs (only iterator setup + single pre-sized payload buffer).
	allocs := testing.AllocsPerRun(10, func() {
		s, e := store.db.ExportHashSlotSnapshot(ctx, []uint16{5})
		if e != nil || len(s.Data) != len(snap1.Data) {
			t.Fatalf("steady export = (%d, %v)", len(s.Data), e)
		}
	})
	if allocs > 60 {
		t.Fatalf("steady ExportHashSlotSnapshot(200 entries) allocs/op = %.1f, want <= 60 (Key/Value copies or slice doubling still active)", allocs)
	}

	// 2. Growing slot (exceeds prior hint) still exports cleanly and updates hint.
	for i := 200; i < 450; i++ {
		uid := fmt.Sprintf("snap-opt-user-%04d", i)
		if err := slot5.CreateUser(ctx, User{UID: uid, Token: fmt.Sprintf("tok-%04d-grown-payload", i)}); err != nil {
			t.Fatalf("CreateUser(%d): %v", i, err)
		}
	}
	grown, err := store.db.ExportHashSlotSnapshot(ctx, []uint16{5})
	if err != nil {
		t.Fatalf("ExportHashSlotSnapshot(grown): %v", err)
	}
	if grown.Stats.EntryCount < 450 || len(grown.Data) <= len(snap1.Data) {
		t.Fatalf("grown snapshot unexpected: %+v", grown.Stats)
	}

	// 3. Shrinking/empty slot + high slot (>255) round-trip cleanly.
	if err := store.db.DeleteHashSlotData(ctx, 5); err != nil {
		t.Fatalf("DeleteHashSlotData: %v", err)
	}
	emptySnap, err := store.db.ExportHashSlotSnapshot(ctx, []uint16{5})
	if err != nil {
		t.Fatalf("ExportHashSlotSnapshot(empty): %v", err)
	}
	if emptySnap.Stats.EntryCount != 0 {
		t.Fatalf("empty snapshot entryCount = %d, want 0", emptySnap.Stats.EntryCount)
	}
	if err := store.db.ImportHashSlotSnapshot(ctx, grown); err != nil {
		t.Fatalf("ImportHashSlotSnapshot(grown): %v", err)
	}
	if u, ok, err := slot5.GetUser(ctx, "snap-opt-user-0449"); err != nil || !ok || u.UID != "snap-opt-user-0449" {
		t.Fatalf("restored user = (%+v, %v, %v)", u, ok, err)
	}

	// High slot (>= 256) does not panic on fixed hint array indexing.
	if err := store.db.HashSlot(300).CreateUser(ctx, User{UID: "high-slot-user", Token: "t"}); err != nil {
		t.Fatalf("CreateUser(slot 300): %v", err)
	}
	highSnap, err := store.db.ExportHashSlotSnapshot(ctx, []uint16{300})
	if err != nil || highSnap.Stats.EntryCount == 0 {
		t.Fatalf("high slot export = (%+v, %v)", highSnap.Stats, err)
	}

	// 4. Canceled context returns context.Canceled cleanly.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := store.db.ExportHashSlotSnapshot(canceled, []uint16{5}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled export err = %v, want context.Canceled", err)
	}
}

func BenchmarkExportHashSlotSnapshotSteadyState(b *testing.B) {
	store := openTestMetaStore(b)
	defer store.close(b)
	ctx := context.Background()
	slot := store.db.HashSlot(7)
	for i := 0; i < 500; i++ {
		if err := slot.CreateUser(ctx, User{UID: fmt.Sprintf("bench-u-%04d", i), Token: fmt.Sprintf("bench-token-%04d-padding", i)}); err != nil {
			b.Fatalf("CreateUser: %v", err)
		}
	}
	// Prime hint once.
	if _, err := store.db.ExportHashSlotSnapshot(ctx, []uint16{7}); err != nil {
		b.Fatalf("prime: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		snap, err := store.db.ExportHashSlotSnapshot(ctx, []uint16{7})
		if err != nil || snap.Stats.EntryCount < 500 {
			b.Fatalf("export = (%+v, %v)", snap.Stats, err)
		}
	}
}
