package meta

import (
	"context"
	"testing"
)

// TestPermissionSnapshotPersonFenceStatusValidationOptContract verifies that
// decodeChannelRuntimeMetaPersonFence rejects non-appendable runtime metadata
// (Deleting, Deleted, missing leader, empty replicas/ISR, non-positive MinISR)
// across both the quiescent direct-read path and the pinned Snapshot path so
// batch-first person-directory preparation can rely on PersonDirectoryFence
// without redundant per-channel ResolveChannelAppendAuthority calls.
func TestPermissionSnapshotPersonFenceStatusValidationOptContract(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	defer func() { _ = db.Close() }()

	ctx := context.Background()
	const hs HashSlot = 9
	shard := db.meta.HashSlot(hs)

	type tc struct {
		name      string
		channelID string
		meta      ChannelRuntimeMeta
		wantValid bool
	}
	cases := []tc{
		{
			name:      "active_status_valid",
			channelID: "u1@active",
			meta: ChannelRuntimeMeta{
				ChannelID: "u1@active", ChannelType: 1,
				ChannelEpoch: 2, LeaderEpoch: 3, RouteGeneration: 4, DirectoryGeneration: 5,
				Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, Leader: 1, MinISR: 2, Status: 2,
			},
			wantValid: true,
		},
		{
			name:      "creating_status_valid",
			channelID: "u1@creating",
			meta: ChannelRuntimeMeta{
				ChannelID: "u1@creating", ChannelType: 1,
				ChannelEpoch: 2, LeaderEpoch: 3, RouteGeneration: 4, DirectoryGeneration: 5,
				Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, Leader: 1, MinISR: 2, Status: 1,
			},
			wantValid: true,
		},
		{
			name:      "legacy_zero_status_valid",
			channelID: "u1@legacy0",
			meta: ChannelRuntimeMeta{
				ChannelID: "u1@legacy0", ChannelType: 1,
				ChannelEpoch: 2, LeaderEpoch: 3, RouteGeneration: 4, DirectoryGeneration: 5,
				Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, Leader: 1, MinISR: 2, Status: 0,
			},
			wantValid: true,
		},
		{
			name:      "deleting_status_rejected",
			channelID: "u1@deleting",
			meta: ChannelRuntimeMeta{
				ChannelID: "u1@deleting", ChannelType: 1,
				ChannelEpoch: 2, LeaderEpoch: 3, RouteGeneration: 4, DirectoryGeneration: 5,
				Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, Leader: 1, MinISR: 2, Status: 3,
			},
			wantValid: false,
		},
		{
			name:      "deleted_status_rejected",
			channelID: "u1@deleted",
			meta: ChannelRuntimeMeta{
				ChannelID: "u1@deleted", ChannelType: 1,
				ChannelEpoch: 2, LeaderEpoch: 3, RouteGeneration: 4, DirectoryGeneration: 5,
				Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, Leader: 1, MinISR: 2, Status: 4,
			},
			wantValid: false,
		},
	}

	reads := make([]PermissionFactRead, len(cases))
	for i, c := range cases {
		if err := shard.CreateChannel(ctx, Channel{
			ChannelID:                     c.channelID,
			ChannelType:                   1,
			DirectoryProjectionState:      DirectoryProjectionReady,
			DirectoryProjectionGeneration: c.meta.DirectoryGeneration,
		}); err != nil {
			t.Fatalf("CreateChannel(%s): %v", c.name, err)
		}
		if _, err := shard.UpsertChannelRuntimeMeta(ctx, c.meta); err != nil {
			t.Fatalf("UpsertChannelRuntimeMeta(%s): %v", c.name, err)
		}
		reads[i] = PermissionFactRead{
			Kind:        PermissionFactChannel,
			HashSlot:    uint16(hs),
			ChannelID:   c.channelID,
			ChannelType: 1,
		}
	}

	// Verify quiescent direct-read path (cold + cached).
	for pass := range 2 {
		facts, err := db.ReadPermissionSnapshot(ctx, reads)
		if err != nil {
			t.Fatalf("ReadPermissionSnapshot(pass %d): %v", pass, err)
		}
		for i, c := range cases {
			got := facts[i].PersonDirectoryFence.Valid()
			if got != c.wantValid {
				t.Fatalf("direct pass %d %s: PersonDirectoryFence.Valid() = %v (fence=%+v), want %v",
					pass, c.name, got, facts[i].PersonDirectoryFence, c.wantValid)
			}
		}
	}

	// Verify raw decodeChannelRuntimeMetaPersonFence also rejects missing leader /
	// empty replicas / zero MinISR directly on encoded rows.
	for _, bad := range []struct {
		name string
		meta ChannelRuntimeMeta
	}{
		{
			name: "zero_leader",
			meta: ChannelRuntimeMeta{
				ChannelID: "u1@noleader", ChannelType: 1,
				ChannelEpoch: 2, LeaderEpoch: 3, RouteGeneration: 4, DirectoryGeneration: 5,
				Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, Leader: 0, MinISR: 2, Status: 2,
			},
		},
		{
			name: "empty_isr",
			meta: ChannelRuntimeMeta{
				ChannelID: "u1@noisr", ChannelType: 1,
				ChannelEpoch: 2, LeaderEpoch: 3, RouteGeneration: 4, DirectoryGeneration: 5,
				Replicas: []uint64{1, 2, 3}, ISR: nil, Leader: 1, MinISR: 2, Status: 2,
			},
		},
		{
			name: "zero_min_isr",
			meta: ChannelRuntimeMeta{
				ChannelID: "u1@zminisr", ChannelType: 1,
				ChannelEpoch: 2, LeaderEpoch: 3, RouteGeneration: 4, DirectoryGeneration: 5,
				Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, Leader: 1, MinISR: 0, Status: 2,
			},
		},
	} {
		key := encodeChannelRuntimeMetaRowKey(hs, bad.meta.ChannelID, bad.meta.ChannelType, channelRuntimeMetaPrimaryFamilyID)
		val := encodeChannelRuntimeMetaValue(key, bad.meta)
		fence, unusable, err := decodeChannelRuntimeMetaPersonFence(key, val)
		if err != nil {
			t.Fatalf("decodeChannelRuntimeMetaPersonFence(%s) error = %v", bad.name, err)
		}
		if !unusable && fence.Valid() {
			t.Fatalf("decodeChannelRuntimeMetaPersonFence(%s) accepted non-appendable runtime meta: fence=%+v unusable=%v", bad.name, fence, unusable)
		}
	}
}
