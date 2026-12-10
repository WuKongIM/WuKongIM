package meta

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
	"github.com/WuKongIM/WuKongIM/pkg/db/internal/rowcodec"
)

func TestPermissionSnapshotPersonFenceAndMetadataHotPaths(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	const hs HashSlot = 5
	shard := db.meta.HashSlot(hs)

	// 1. Ready person channel with valid runtime meta -> populates PersonDirectoryFence.
	if err := shard.CreateChannel(ctx, Channel{
		ChannelID:                     "u1@u2",
		ChannelType:                   1,
		DirectoryProjectionState:      DirectoryProjectionReady,
		DirectoryProjectionGeneration: 7,
	}); err != nil {
		t.Fatalf("CreateChannel(ready): %v", err)
	}
	if _, err := shard.UpsertChannelRuntimeMeta(ctx, ChannelRuntimeMeta{
		ChannelID:           "u1@u2",
		ChannelType:         1,
		ChannelEpoch:        11,
		LeaderEpoch:         12,
		RouteGeneration:     13,
		DirectoryGeneration: 7,
		Replicas:            []uint64{1, 2, 3},
		ISR:                 []uint64{1, 2, 3},
		Leader:              1,
		MinISR:              2,
		Status:              1,
	}); err != nil {
		t.Fatalf("UpsertChannelRuntimeMeta(ready): %v", err)
	}

	// 2. Ready person channel with active WriteFenceToken -> zero PersonDirectoryFence.
	if err := shard.CreateChannel(ctx, Channel{
		ChannelID:                     "u1@u3",
		ChannelType:                   1,
		DirectoryProjectionState:      DirectoryProjectionReady,
		DirectoryProjectionGeneration: 4,
	}); err != nil {
		t.Fatalf("CreateChannel(fenced): %v", err)
	}
	if _, err := shard.UpsertChannelRuntimeMeta(ctx, ChannelRuntimeMeta{
		ChannelID:           "u1@u3",
		ChannelType:         1,
		ChannelEpoch:        21,
		LeaderEpoch:         22,
		RouteGeneration:     23,
		DirectoryGeneration: 4,
		WriteFenceToken:     "fence-active",
		WriteFenceVersion:   1,
		WriteFenceReason:    1,
		WriteFenceUntilMS:   9999999,
		Replicas:            []uint64{1, 2, 3},
		ISR:                 []uint64{1, 2},
		Leader:              1,
		MinISR:              2,
	}); err != nil {
		t.Fatalf("UpsertChannelRuntimeMeta(fenced): %v", err)
	}

	// 3. Ready person channel with mismatched DirectoryGeneration -> zero PersonDirectoryFence.
	if err := shard.CreateChannel(ctx, Channel{
		ChannelID:                     "u1@u4",
		ChannelType:                   1,
		DirectoryProjectionState:      DirectoryProjectionReady,
		DirectoryProjectionGeneration: 9,
	}); err != nil {
		t.Fatalf("CreateChannel(mismatch): %v", err)
	}
	if _, err := shard.UpsertChannelRuntimeMeta(ctx, ChannelRuntimeMeta{
		ChannelID:           "u1@u4",
		ChannelType:         1,
		ChannelEpoch:        31,
		LeaderEpoch:         32,
		RouteGeneration:     33,
		DirectoryGeneration: 8,
		Replicas:            []uint64{1},
		ISR:                 []uint64{1},
		Leader:              1,
		MinISR:              1,
	}); err != nil {
		t.Fatalf("UpsertChannelRuntimeMeta(mismatch): %v", err)
	}

	facts, err := db.ReadPermissionSnapshot(ctx, []PermissionFactRead{
		{Kind: PermissionFactChannel, HashSlot: uint16(hs), ChannelID: "u1@u2", ChannelType: 1},
		{Kind: PermissionFactChannel, HashSlot: uint16(hs), ChannelID: "u1@u3", ChannelType: 1},
		{Kind: PermissionFactChannel, HashSlot: uint16(hs), ChannelID: "u1@u4", ChannelType: 1},
	})
	if err != nil {
		t.Fatalf("ReadPermissionSnapshot(): %v", err)
	}
	wantFence := PersonDirectoryAppendFence{
		ChannelEpoch:        11,
		LeaderEpoch:         12,
		RouteGeneration:     13,
		DirectoryGeneration: 7,
	}
	if facts[0].PersonDirectoryFence != wantFence {
		t.Fatalf("ready fence = %+v, want %+v", facts[0].PersonDirectoryFence, wantFence)
	}
	if facts[1].PersonDirectoryFence != (PersonDirectoryAppendFence{}) {
		t.Fatalf("fenced channel must not return fence: %+v", facts[1].PersonDirectoryFence)
	}
	if facts[2].PersonDirectoryFence != (PersonDirectoryAppendFence{}) {
		t.Fatalf("mismatched generation must not return fence: %+v", facts[2].PersonDirectoryFence)
	}

	// 4. Corrupt runtime meta (bad checksum and corrupt Replicas payload) must fail closed!
	if err := shard.CreateChannel(ctx, Channel{
		ChannelID:                     "u1@corrupt",
		ChannelType:                   1,
		DirectoryProjectionState:      DirectoryProjectionReady,
		DirectoryProjectionGeneration: 2,
	}); err != nil {
		t.Fatalf("CreateChannel(corrupt): %v", err)
	}
	corruptKey := encodeChannelRuntimeMetaRowKey(hs, "u1@corrupt", 1, channelRuntimeMetaPrimaryFamilyID)
	// Valid envelope checksum, corrupt Replicas column (declares count=5 with 0 trailing bytes).
	var w rowcodec.Writer
	_ = w.Uint64(runtimeMetaColumnChannelEpoch, 1)
	_ = w.Uint64(runtimeMetaColumnLeaderEpoch, 1)
	_ = w.RawBytes(runtimeMetaColumnReplicas, []byte{5})
	_ = w.Uint64(runtimeMetaColumnRouteGeneration, 1)
	_ = w.Uint64(runtimeMetaColumnDirectoryGeneration, 2)
	corruptVal := rowcodec.Wrap(corruptKey, runtimeMetaValueVersion, rowcodec.CodecColumns, rowcodec.FlagChecksum, w.Bytes())
	eb := db.engine.NewBatch()
	if err := eb.Set(corruptKey, corruptVal); err != nil {
		t.Fatalf("eb.Set: %v", err)
	}
	if err := eb.Commit(false); err != nil {
		t.Fatalf("eb.Commit: %v", err)
	}
	if _, err := db.ReadPermissionSnapshot(ctx, []PermissionFactRead{
		{Kind: PermissionFactChannel, HashSlot: uint16(hs), ChannelID: "u1@corrupt", ChannelType: 1},
	}); !errors.Is(err, dberrors.ErrCorruptValue) {
		t.Fatalf("corrupt runtime meta err = %v, want ErrCorruptValue", err)
	}

	// 5. SlotAppliedIndex contract: absent, present, and pending restore marker.
	idx, err := db.meta.SlotAppliedIndex(ctx, 42)
	if err != nil || idx != 0 {
		t.Fatalf("absent SlotAppliedIndex = (%d, %v), want (0, nil)", idx, err)
	}
	b := db.meta.NewBatch()
	if err := b.SetSlotAppliedIndex(42, 987654); err != nil {
		t.Fatalf("SetSlotAppliedIndex: %v", err)
	}
	if err := b.Commit(ctx); err != nil {
		t.Fatalf("batch.Commit: %v", err)
	}
	idx, err = db.meta.SlotAppliedIndex(ctx, 42)
	if err != nil || idx != 987654 {
		t.Fatalf("present SlotAppliedIndex = (%d, %v), want (987654, nil)", idx, err)
	}
	eb2 := db.engine.NewBatch()
	if err := eb2.Set(encodeSlotRestorePendingKey(42), slotIndexValue(987654)); err != nil {
		t.Fatalf("set pending: %v", err)
	}
	if err := eb2.Commit(false); err != nil {
		t.Fatalf("commit pending: %v", err)
	}
	if _, err := db.meta.SlotAppliedIndex(ctx, 42); !errors.Is(err, ErrRestoreIncomplete) {
		t.Fatalf("pending SlotAppliedIndex err = %v, want ErrRestoreIncomplete", err)
	}

	// 6. encodeUint64Slice / decodeUint64Slice round-trip parity.
	for _, in := range [][]uint64{nil, {}, {1}, {1, 2, 3}, {10, 20, 30, 40, 50, 60, 70, 80, 90, 100}} {
		raw := encodeUint64Slice(in)
		got, err := decodeUint64Slice(raw)
		if err != nil {
			t.Fatalf("decodeUint64Slice(%v) error = %v", in, err)
		}
		if len(in) == 0 {
			if len(got) != 0 {
				t.Fatalf("decodeUint64Slice(%v) = %v, want empty", in, got)
			}
			continue
		}
		if !reflect.DeepEqual(got, in) {
			t.Fatalf("decodeUint64Slice(%v) = %v", in, got)
		}
	}
}

func BenchmarkReadPermissionSnapshotPersonReady(b *testing.B) {
	db, err := Open(b.TempDir())
	if err != nil {
		b.Fatalf("Open(): %v", err)
	}
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	const hs HashSlot = 3
	shard := db.meta.HashSlot(hs)
	if err := shard.UpsertUser(ctx, User{UID: "u-sender", SendBan: 0, SendBanVersion: 1}); err != nil {
		b.Fatalf("UpsertUser: %v", err)
	}
	if err := shard.CreateChannel(ctx, Channel{
		ChannelID:                     "u-sender@u-peer",
		ChannelType:                   1,
		DirectoryProjectionState:      DirectoryProjectionReady,
		DirectoryProjectionGeneration: 3,
	}); err != nil {
		b.Fatalf("CreateChannel: %v", err)
	}
	if _, err := shard.UpsertChannelRuntimeMeta(ctx, ChannelRuntimeMeta{
		ChannelID:           "u-sender@u-peer",
		ChannelType:         1,
		ChannelEpoch:        5,
		LeaderEpoch:         6,
		RouteGeneration:     7,
		DirectoryGeneration: 3,
		Replicas:            []uint64{1, 2, 3},
		ISR:                 []uint64{1, 2, 3},
		Leader:              1,
		MinISR:              2,
	}); err != nil {
		b.Fatalf("UpsertChannelRuntimeMeta: %v", err)
	}
	reads := []PermissionFactRead{
		{Kind: PermissionFactUser, HashSlot: uint16(hs), UID: "u-sender"},
		{Kind: PermissionFactChannel, HashSlot: uint16(hs), ChannelID: "u-sender@u-peer", ChannelType: 1},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		facts, err := db.ReadPermissionSnapshot(ctx, reads)
		if err != nil || len(facts) != 2 || !facts[1].PersonDirectoryFence.Valid() {
			b.Fatalf("ReadPermissionSnapshot() = (%+v, %v)", facts, err)
		}
	}
}

func BenchmarkEncodeUint64Slice(b *testing.B) {
	vals := []uint64{1, 2, 3}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if out := encodeUint64Slice(vals); len(out) == 0 {
			b.Fatal("empty")
		}
	}
}
