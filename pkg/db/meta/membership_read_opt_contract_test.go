package meta

import (
	"context"
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/dberrors"
)

func TestGetUserChannelMembershipDirectReadContracts(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	ctx := context.Background()
	shard := db.MetaDB().HashSlot(7)
	uid := "meta-read-uid"
	longChID := "meta-long-ch-" + strings.Repeat("k", 280)

	rows := []UserChannelMembership{
		{UID: uid, ChannelID: "ch-1", ChannelType: 2, JoinSeq: 3, ReadSeq: 2, DeletedToSeq: 1, ActivatedAt: 100, SourceVersion: 1, UpdatedAt: 101},
		{UID: uid, ChannelID: longChID, ChannelType: 1, JoinSeq: 9, ReadSeq: 8, DeletedToSeq: 4, ConversationHiddenThroughSeq: 6, ActivatedAt: 0, SourceVersion: 2, UpdatedAt: 202},
		{UID: uid, ChannelID: "ch-tomb", ChannelType: 2, JoinSeq: 1, Tombstone: true, TombstoneAt: 500, SourceVersion: 3, UpdatedAt: 500},
	}
	for _, r := range rows {
		if err := shard.UpsertUserChannelMembership(ctx, r); err != nil {
			t.Fatalf("Upsert(%s): %v", r.ChannelID, err)
		}
	}

	// Exact parity on all seeded rows including long key (>256B stack buffer).
	for _, want := range rows {
		got, found, err := shard.GetUserChannelMembership(ctx, want.UID, want.ChannelID, want.ChannelType)
		if err != nil || !found || got != want {
			t.Fatalf("Get(%s) = (%+v, %v, %v), want (%+v, true, nil)", want.ChannelID, got, found, err, want)
		}
	}

	// Missing key returns (zero, false, nil).
	got, found, err := shard.GetUserChannelMembership(ctx, uid, "does-not-exist", 2)
	if err != nil || found || got != (UserChannelMembership{}) {
		t.Fatalf("Get(missing) = (%+v, %v, %v)", got, found, err)
	}

	// Invalid arguments fail closed.
	if _, _, err := shard.GetUserChannelMembership(ctx, "", "ch-1", 2); err == nil {
		t.Fatalf("expected error for empty uid")
	}
	if _, _, err := shard.GetUserChannelMembership(ctx, uid, "", 2); err == nil {
		t.Fatalf("expected error for empty channelID")
	}
	if _, _, err := shard.GetUserChannelMembership(ctx, uid, "ch-1", channelTypeThread); err == nil {
		t.Fatalf("expected error for thread channelType")
	}

	// Canceled context fails closed.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := shard.GetUserChannelMembership(canceled, uid, "ch-1", 2); err == nil {
		t.Fatalf("expected error for canceled context")
	}

	// Batch point-read parity: found, missing, duplicates, long key, tombstoned.
	batchKeys := []ChannelKey{
		{ChannelID: "ch-1", ChannelType: 2},
		{ChannelID: "does-not-exist", ChannelType: 2},
		{ChannelID: longChID, ChannelType: 1},
		{ChannelID: "ch-1", ChannelType: 2},
		{ChannelID: "ch-tomb", ChannelType: 2},
	}
	batchRows, err := shard.GetUserChannelMemberships(ctx, uid, batchKeys)
	if err != nil {
		t.Fatalf("GetUserChannelMemberships: %v", err)
	}
	if len(batchRows) != len(rows) {
		t.Fatalf("GetUserChannelMemberships len = %d, want %d", len(batchRows), len(rows))
	}
	for i, want := range rows {
		if batchRows[i] != want {
			t.Fatalf("batchRows[%d] = %+v, want %+v", i, batchRows[i], want)
		}
	}
	// Batch rejects thread channelType and empty UID cleanly.
	if _, err := shard.GetUserChannelMemberships(ctx, uid, []ChannelKey{{ChannelID: "t1", ChannelType: channelTypeThread}}); err == nil {
		t.Fatalf("expected error for thread channelType in batch")
	}
	if _, err := shard.GetUserChannelMemberships(ctx, "", batchKeys); err == nil {
		t.Fatalf("expected error for empty uid in batch")
	}
	if _, err := shard.GetUserChannelMemberships(canceled, uid, batchKeys); err == nil {
		t.Fatalf("expected error for canceled context in batch")
	}

	// Closed DB fails with ErrClosed.
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, _, err := shard.GetUserChannelMembership(ctx, uid, "ch-1", 2); err != dberrors.ErrClosed {
		t.Fatalf("closed Get err = %v, want ErrClosed", err)
	}
}
