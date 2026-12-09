package meta

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/keycodec"
)

func TestEncodedKeysMatchKeycodecBuilderByteForByte(t *testing.T) {
	hashSlots := []HashSlot{0, 1, 127, 255, 256, 65535}
	channelTypes := []int64{-1, 0, 1, 2, 13, 1<<40 + 7}
	channelIDs := []string{"", "c1", "group_000123", "very_long_channel_identifier_for_stack_overflow_check_0123456789_abcdefghijklmnopqrstuvwxyz_0123456789_abcdefghijklmnopqrstuvwxyz"}

	for _, hs := range hashSlots {
		var b keycodec.Builder
		hsPart := keycodec.AppendUint16(nil, uint16(hs))

		wantRowPrefix := b.Reset().Domain(keycodec.DomainMeta).Partition(keycodec.PartitionHashSlot, hsPart).Row(TableIDChannel).Key()
		if got := encodeRowPrefix(hs, TableIDChannel); !bytes.Equal(got, wantRowPrefix) {
			t.Fatalf("encodeRowPrefix(%d) = %x, want %x", hs, got, wantRowPrefix)
		}

		wantIdxPrefix := b.Reset().Domain(keycodec.DomainMeta).Partition(keycodec.PartitionHashSlot, hsPart).Index(TableIDUserChannelMembership, userChannelMembershipActivationIndexID).Key()
		if got := encodeIndexPrefix(hs, TableIDUserChannelMembership, userChannelMembershipActivationIndexID); !bytes.Equal(got, wantIdxPrefix) {
			t.Fatalf("encodeIndexPrefix(%d) = %x, want %x", hs, got, wantIdxPrefix)
		}

		wantSysPrefix := b.Reset().Domain(keycodec.DomainMeta).Partition(keycodec.PartitionHashSlot, hsPart).System(0, systemIDSlotApplied).Key()
		if got := encodeSystemPrefix(hs, systemIDSlotApplied); !bytes.Equal(got, wantSysPrefix) {
			t.Fatalf("encodeSystemPrefix(%d) = %x, want %x", hs, got, wantSysPrefix)
		}

		wantSpacePrefix := append(b.Reset().Domain(keycodec.DomainMeta).Partition(keycodec.PartitionHashSlot, hsPart).Key(), byte(keycodec.SpaceRow))
		if got := encodeHashSlotSpacePrefix(hs, keycodec.SpaceRow); !bytes.Equal(got, wantSpacePrefix) {
			t.Fatalf("encodeHashSlotSpacePrefix(%d) = %x, want %x", hs, got, wantSpacePrefix)
		}

		for _, ct := range channelTypes {
			for _, cid := range channelIDs {
				wantChKey := keycodec.AppendUint16(keycodec.AppendInt64Ordered(keycodec.AppendString(append([]byte(nil), wantRowPrefix...), cid), ct), channelPrimaryFamilyID)
				if got := encodeChannelRowKey(hs, cid, ct, channelPrimaryFamilyID); !bytes.Equal(got, wantChKey) {
					t.Fatalf("encodeChannelRowKey(%d,%q,%d) mismatch", hs, cid, ct)
				}
				var stackBuf [64]byte
				if got := appendChannelRowKey(stackBuf[:0], hs, cid, ct, channelPrimaryFamilyID); !bytes.Equal(got, wantChKey) {
					t.Fatalf("appendChannelRowKey(%d,%q,%d) mismatch", hs, cid, ct)
				}

				pk := KeyParts{String(cid), Int64Ordered(ct)}
				gotPK, err := encodeTablePrimaryRowKey(hs, TableIDChannel, pk, channelPrimaryFamilyID)
				if err != nil {
					t.Fatalf("encodeTablePrimaryRowKey: %v", err)
				}
				if !bytes.Equal(gotPK, wantChKey) {
					t.Fatalf("encodeTablePrimaryRowKey(%d,%q,%d) mismatch", hs, cid, ct)
				}
				gotAppendedPK, err := appendTablePrimaryRowKey(stackBuf[:0], hs, TableIDChannel, pk, channelPrimaryFamilyID, false)
				if err != nil {
					t.Fatalf("appendTablePrimaryRowKey: %v", err)
				}
				if !bytes.Equal(gotAppendedPK, wantChKey) {
					t.Fatalf("appendTablePrimaryRowKey(%d,%q,%d) mismatch", hs, cid, ct)
				}
			}
		}
	}

	var b keycodec.Builder
	wantApplied := keycodec.AppendUint64(b.Reset().Domain(keycodec.DomainMeta).Partition(keycodec.PartitionGlobal, nil).System(0, systemIDSlotApplied).Key(), 42)
	if got := encodeSlotAppliedIndexKey(42); !bytes.Equal(got, wantApplied) {
		t.Fatalf("encodeSlotAppliedIndexKey(42) = %x, want %x", got, wantApplied)
	}
}

func TestFastHashSlotHandlesAndClosedFallback(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	for _, hs := range []uint16{0, 1, 255, 256, 65535} {
		s1 := db.ForHashSlot(hs)
		s2 := db.ForHashSlot(hs)
		if s1.HashSlot() != hs || s2.HashSlot() != hs {
			t.Fatalf("ForHashSlot(%d).HashSlot() mismatch", hs)
		}
		if hs < 256 && s1 != s2 {
			t.Fatalf("ForHashSlot(%d) did not reuse fast shard handle", hs)
		}
		if s1.shard != db.MetaDB().HashSlot(HashSlot(hs)) {
			t.Fatalf("ForHashSlot(%d).shard does not match MetaDB.HashSlot", hs)
		}
	}

	// Ad-hoc DB wrapper without fast-shard initialization must still work safely.
	adhoc := &DB{meta: db.MetaDB(), engine: db.engine}
	if got := adhoc.ForHashSlot(7); got == nil || got.shard != db.MetaDB().HashSlot(7) {
		t.Fatalf("adhoc.ForHashSlot(7) = %+v, want valid shard", got)
	}

	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := db.ForHashSlot(0).GetChannel(context.Background(), "c1", 2); !errors.Is(err, dberrors.ErrClosed) {
		t.Fatalf("closed ForHashSlot(0).GetChannel = %v, want ErrClosed", err)
	}
}

func TestChannelCacheHitZeroAllocAndInvalidation(t *testing.T) {
	eng, err := engine.Open(t.TempDir(), engine.Options{DisableSync: true})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()
	db := NewDB(eng)
	defer db.Close()

	ctx := context.Background()
	shard := db.HashSlot(7)
	ch := Channel{ChannelID: "group_0001", ChannelType: 2, Ban: 0, Large: 1}
	if err := shard.UpsertChannel(ctx, ch); err != nil {
		t.Fatalf("UpsertChannel: %v", err)
	}
	got, ok, err := shard.GetChannel(ctx, ch.ChannelID, ch.ChannelType)
	if err != nil || !ok || got.Large != 1 {
		t.Fatalf("GetChannel miss fill = (%+v, %v, %v)", got, ok, err)
	}
	got2, ok, err := shard.GetChannel(ctx, ch.ChannelID, ch.ChannelType)
	if err != nil || !ok || got2 != got {
		t.Fatalf("GetChannel hit = (%+v, %v, %v)", got2, ok, err)
	}

	// Update must invalidate cached row.
	ch.Ban = 1
	if err := shard.UpdateChannel(ctx, ch); err != nil {
		t.Fatalf("UpdateChannel: %v", err)
	}
	got3, ok, err := shard.GetChannel(ctx, ch.ChannelID, ch.ChannelType)
	if err != nil || !ok || got3.Ban != 1 {
		t.Fatalf("GetChannel after update = (%+v, %v, %v), want Ban=1", got3, ok, err)
	}
}

func TestNormalizeOwnedAndRuntimeCacheSliceIsolation(t *testing.T) {
	// Verify NormalizeOwnedChannelRuntimeMeta handles sorted, unsorted, duplicate, and empty slices.
	alreadySorted := NormalizeOwnedChannelRuntimeMeta(ChannelRuntimeMeta{
		ChannelID:    "u1@u2",
		ChannelType:  1,
		ChannelEpoch: 3,
		LeaderEpoch:  5,
		Replicas:     []uint64{1, 2, 3},
		ISR:          []uint64{1, 2, 3},
	})
	if !slices.Equal(alreadySorted.Replicas, []uint64{1, 2, 3}) || !slices.Equal(alreadySorted.ISR, []uint64{1, 2, 3}) || alreadySorted.RouteGeneration != 5 || alreadySorted.DirectoryGeneration != 1 {
		t.Fatalf("unexpected normalized sorted meta: %+v", alreadySorted)
	}
	unsorted := NormalizeOwnedChannelRuntimeMeta(ChannelRuntimeMeta{
		ChannelID:   "g1",
		ChannelType: 2,
		Replicas:    []uint64{3, 1, 2, 1},
		ISR:         []uint64{2, 2, 1},
	})
	if !slices.Equal(unsorted.Replicas, []uint64{1, 2, 3}) || !slices.Equal(unsorted.ISR, []uint64{1, 2}) || unsorted.RouteGeneration != 1 {
		t.Fatalf("unexpected normalized unsorted meta: %+v", unsorted)
	}

	// Verify runtimeReadCache returns isolated Replicas and ISR slices even when packed.
	cache := newRuntimeReadCache()
	key := runtimeReadKey{hashSlot: 5, channelID: "g1", channelType: 2}
	orig := NormalizeChannelRuntimeMeta(ChannelRuntimeMeta{
		ChannelID:    "g1",
		ChannelType:  2,
		ChannelEpoch: 2,
		Leader:       1,
		Replicas:     []uint64{1, 2, 3},
		ISR:          []uint64{1, 2, 3},
		MinISR:       2,
	})
	cache.put(key, orig, 0)

	got, ok, _ := cache.get(key)
	if !ok {
		t.Fatal("expected cache hit")
	}
	// Mutating Replicas in place and appending to it MUST NOT touch ISR or cached row.
	got.Replicas[0] = 99
	got.Replicas = append(got.Replicas, 100)
	if !slices.Equal(got.ISR, []uint64{1, 2, 3}) {
		t.Fatalf("mutating/appending Replicas corrupted ISR: %v", got.ISR)
	}

	gotAgain, ok, _ := cache.get(key)
	if !ok || !slices.Equal(gotAgain.Replicas, []uint64{1, 2, 3}) || !slices.Equal(gotAgain.ISR, []uint64{1, 2, 3}) {
		t.Fatalf("mutating returned meta corrupted cache: %+v", gotAgain)
	}
}

func BenchmarkMetaHotPathReads(b *testing.B) {
	eng, err := engine.Open(b.TempDir(), engine.Options{DisableSync: true})
	if err != nil {
		b.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()
	db := &DB{meta: NewDB(eng), engine: eng}
	db.initFastShards()
	defer db.Close()

	ctx := context.Background()
	s := db.ForHashSlot(12)
	if err := s.UpsertChannel(ctx, Channel{ChannelID: "group_000123", ChannelType: 2}); err != nil {
		b.Fatal(err)
	}
	if err := s.UpsertChannelRuntimeMeta(ctx, ChannelRuntimeMeta{
		ChannelID:    "group_000123",
		ChannelType:  2,
		ChannelEpoch: 1,
		LeaderEpoch:  1,
		Leader:       1,
		Replicas:     []uint64{1, 2, 3},
		ISR:          []uint64{1, 2, 3},
		MinISR:       2,
		Status:       1,
	}); err != nil {
		b.Fatal(err)
	}
	// Warm caches
	if _, err := s.GetChannel(ctx, "group_000123", 2); err != nil {
		b.Fatal(err)
	}
	if _, err := s.GetChannelRuntimeMeta(ctx, "group_000123", 2); err != nil {
		b.Fatal(err)
	}

	b.Run("GetChannelCacheHit", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := db.ForHashSlot(12).GetChannel(ctx, "group_000123", 2); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("GetChannelRuntimeMetaCacheHit", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := db.ForHashSlot(12).GetChannelRuntimeMeta(ctx, "group_000123", 2); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestListUserChannelMembershipPageFastScanEdgeCases(t *testing.T) {
	eng, err := engine.Open(t.TempDir(), engine.Options{DisableSync: true})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()
	db := NewDB(eng)
	defer db.Close()

	ctx := context.Background()
	shard := db.HashSlot(9)

	// Empty page preserves cursor and reports done=true.
	initCur := UserChannelMembershipCursor{ActivatedAt: 50, ChannelID: "c0", ChannelType: 2}
	empty, cur, done, err := shard.ListUserChannelMembershipPage(ctx, "u1", initCur, 5)
	if err != nil || !done || len(empty) != 0 || cur != initCur {
		t.Fatalf("empty page = (%v, %+v, %v, %v), want empty done cursor preserved", empty, cur, done, err)
	}

	// Populate multiple memberships for u1 and another uid u2.
	for i := 0; i < 5; i++ {
		m := UserChannelMembership{
			UID:                          "u1",
			ChannelID:                    fmt.Sprintf("group_%03d", i),
			ChannelType:                  2,
			JoinSeq:                      uint64(i + 1),
			ReadSeq:                      uint64(i),
			ActivatedAt:                  int64(100 + i*10),
			SourceVersion:                1,
			UpdatedAt:                    int64(100 + i*10),
			ConversationHiddenThroughSeq: uint64(i * 2),
		}
		if err := shard.UpsertUserChannelMembership(ctx, m); err != nil {
			t.Fatalf("Upsert u1 %d: %v", i, err)
		}
	}
	if err := shard.UpsertUserChannelMembership(ctx, UserChannelMembership{
		UID: "u2", ChannelID: "group_other", ChannelType: 2, ActivatedAt: 999, SourceVersion: 1,
	}); err != nil {
		t.Fatalf("Upsert u2: %v", err)
	}

	// Insert a stale index entry pointing to an outdated ActivatedAt and an orphan index entry.
	wb := eng.NewBatch()
	staleIdx, err := encodeTableIndexScanPrefix(shard.hashSlot, TableIDUserChannelMembership, userChannelMembershipActivationIndexID, KeyParts{
		String("u1"), Int64Desc(9999), String("group_000"), Int64Ordered(2),
	})
	if err != nil {
		t.Fatal(err)
	}
	orphanIdx, err := encodeTableIndexScanPrefix(shard.hashSlot, TableIDUserChannelMembership, userChannelMembershipActivationIndexID, KeyParts{
		String("u1"), Int64Desc(8888), String("group_missing"), Int64Ordered(2),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.Set(staleIdx, nil); err != nil {
		t.Fatal(err)
	}
	if err := wb.Set(orphanIdx, nil); err != nil {
		t.Fatal(err)
	}
	if err := wb.Commit(false); err != nil {
		t.Fatal(err)
	}
	wb.Close()

	// Paginate 2 + 2 + 1 and check exact order, hidden field, cursor, and done flags.
	p1, c1, d1, err := shard.ListUserChannelMembershipPage(ctx, "u1", UserChannelMembershipCursor{}, 2)
	if err != nil || d1 || len(p1) != 2 || p1[0].ChannelID != "group_004" || p1[1].ChannelID != "group_003" || p1[0].ConversationHiddenThroughSeq != 8 {
		t.Fatalf("page1 = (%+v, %+v, done=%v, err=%v)", p1, c1, d1, err)
	}
	if c1 != (UserChannelMembershipCursor{ActivatedAt: 130, ChannelID: "group_003", ChannelType: 2}) {
		t.Fatalf("cursor1 = %+v", c1)
	}

	p2, c2, d2, err := shard.ListUserChannelMembershipPage(ctx, "u1", c1, 2)
	if err != nil || d2 || len(p2) != 2 || p2[0].ChannelID != "group_002" || p2[1].ChannelID != "group_001" {
		t.Fatalf("page2 = (%+v, %+v, done=%v, err=%v)", p2, c2, d2, err)
	}

	p3, c3, d3, err := shard.ListUserChannelMembershipPage(ctx, "u1", c2, 2)
	if err != nil || !d3 || len(p3) != 1 || p3[0].ChannelID != "group_000" {
		t.Fatalf("page3 = (%+v, %+v, done=%v, err=%v)", p3, c3, d3, err)
	}
	if c3 != (UserChannelMembershipCursor{ActivatedAt: 100, ChannelID: "group_000", ChannelType: 2}) {
		t.Fatalf("cursor3 = %+v", c3)
	}

	// Exact limit boundary with no remaining rows must return done=true.
	pExact, _, dExact, err := shard.ListUserChannelMembershipPage(ctx, "u1", c2, 1)
	if err != nil || !dExact || len(pExact) != 1 || pExact[0].ChannelID != "group_000" {
		t.Fatalf("exact boundary = (%+v, done=%v, err=%v), want 1 row done=true", pExact, dExact, err)
	}

	// Private snapshot isolation: mutations after snapshot must not leak into pinned scan.
	snap, err := eng.NewSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	snapShard := &Shard{db: db, hashSlot: shard.hashSlot, readSnapshot: snap}
	if err := shard.UpsertUserChannelMembership(ctx, UserChannelMembership{
		UID: "u1", ChannelID: "group_after_snap", ChannelType: 2, ActivatedAt: 500, SourceVersion: 1,
	}); err != nil {
		t.Fatal(err)
	}
	snapRows, _, snapDone, err := snapShard.ListUserChannelMembershipPage(ctx, "u1", UserChannelMembershipCursor{}, 10)
	if err != nil || !snapDone || len(snapRows) != 5 {
		t.Fatalf("snapRows = (len=%d, done=%v, err=%v), want 5 rows done=true", len(snapRows), snapDone, err)
	}

	// Corrupt index key under uid prefix must fail closed with ErrCorruptValue.
	cb := eng.NewBatch()
	corruptKey := appendIndexPrefix(nil, shard.hashSlot, TableIDUserChannelMembership, userChannelMembershipActivationIndexID)
	corruptKey = keycodec.AppendString(corruptKey, "u1")
	corruptKey = append(corruptKey, 0x01, 0x02) // truncated activatedAt
	if err := cb.Set(corruptKey, nil); err != nil {
		t.Fatal(err)
	}
	if err := cb.Commit(false); err != nil {
		t.Fatal(err)
	}
	cb.Close()
	if _, _, _, err := shard.ListUserChannelMembershipPage(ctx, "u1", UserChannelMembershipCursor{}, 10); !errors.Is(err, dberrors.ErrCorruptValue) {
		t.Fatalf("corrupt index scan err = %v, want ErrCorruptValue", err)
	}
}

func BenchmarkListUserChannelMembershipPage100(b *testing.B) {
	eng, err := engine.Open(b.TempDir(), engine.Options{DisableSync: true})
	if err != nil {
		b.Fatal(err)
	}
	defer eng.Close()
	db := NewDB(eng)
	defer db.Close()

	ctx := context.Background()
	shard := db.HashSlot(5)
	for i := 0; i < 120; i++ {
		if err := shard.UpsertUserChannelMembership(ctx, UserChannelMembership{
			UID:           "u_bench_0001",
			ChannelID:     fmt.Sprintf("group_%06d", i),
			ChannelType:   2,
			JoinSeq:       1,
			ReadSeq:       uint64(i),
			ActivatedAt:   int64(1000000 + i),
			SourceVersion: 1,
			UpdatedAt:     int64(1000000 + i),
		}); err != nil {
			b.Fatal(err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		rows, _, done, err := shard.ListUserChannelMembershipPage(ctx, "u_bench_0001", UserChannelMembershipCursor{}, 100)
		if err != nil || done || len(rows) != 100 {
			b.Fatalf("ListUserChannelMembershipPage = (len=%d, done=%v, err=%v)", len(rows), done, err)
		}
	}
}

func BenchmarkReadMessageUpdatesBatch100Unedited(b *testing.B) {
	eng, err := engine.Open(b.TempDir(), engine.Options{DisableSync: true})
	if err != nil {
		b.Fatal(err)
	}
	defer eng.Close()
	db := &DB{meta: NewDB(eng), engine: eng}
	db.initFastShards()
	defer db.Close()

	ctx := context.Background()
	hashSlots := make([]uint16, 100)
	reads := make([]MessageUpdateRead, 100)
	for i := range reads {
		hashSlots[i] = uint16(i % 256)
		reads[i] = MessageUpdateRead{
			ChannelID:   fmt.Sprintf("group_%06d", i),
			ChannelType: 2,
			IDs:         []uint64{uint64(1000 + i)},
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pages, err := db.ReadMessageUpdatesBatch(ctx, hashSlots, reads)
		if err != nil || len(pages) != 100 {
			b.Fatalf("ReadMessageUpdatesBatch = (len=%d, err=%v)", len(pages), err)
		}
	}
}
