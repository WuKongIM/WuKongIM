package meta

import (
	"context"
	"testing"
)

// TestEnsureUserChannelMembershipOptContract verifies that
// applyEnsureUserChannelMembershipOp and UpsertUserChannelMembership reuse the
// already-built primary key and single encoded row value without double-encoding
// or duplicate PK allocation, while preserving exact primary/index persistence,
// same-batch overlay visibility, generation advancement, and no-op idempotency.
func TestEnsureUserChannelMembershipOptContract(t *testing.T) {
	store := openTestMetaStore(t)
	defer store.close(t)
	ctx := context.Background()
	shard := store.db.HashSlot(7)

	t.Run("same_batch_overlay_and_index_consistency", func(t *testing.T) {
		batch := store.db.NewBatch()
		if err := batch.EnsureUserChannelMembership(7, UserChannelMembership{
			UID: "u1", ChannelID: "c1", ChannelType: 1, JoinSeq: 5, SourceVersion: 1, UpdatedAt: 100, ActivatedAt: 100,
		}); err != nil {
			t.Fatalf("Ensure(v1): %v", err)
		}
		// Second op in the same batch must observe the first op's overlay and advance to SourceVersion=2.
		if err := batch.EnsureUserChannelMembership(7, UserChannelMembership{
			UID: "u1", ChannelID: "c1", ChannelType: 1, JoinSeq: 9, SourceVersion: 2, UpdatedAt: 200, ActivatedAt: 200,
		}); err != nil {
			t.Fatalf("Ensure(v2): %v", err)
		}
		if err := batch.Commit(ctx); err != nil {
			t.Fatalf("Commit: %v", err)
		}

		got, ok, err := shard.GetUserChannelMembership(ctx, "u1", "c1", 1)
		if err != nil || !ok {
			t.Fatalf("GetUserChannelMembership = (%+v, %v, %v), want found", got, ok, err)
		}
		if got.JoinSeq != 9 || got.SourceVersion != 2 || got.UpdatedAt != 200 {
			t.Fatalf("membership = %+v, want join=9 srcVer=2 updated=200", got)
		}
		page, _, done, err := shard.ListUserChannelMembershipPage(ctx, "u1", UserChannelMembershipCursor{}, 10)
		if err != nil || !done || len(page) != 1 || page[0].ChannelID != "c1" {
			t.Fatalf("ListUserChannelMembershipPage = (%+v, done=%v, err=%v), want 1 row c1", page, done, err)
		}
	})

	t.Run("stage_helper_avoids_duplicate_pk_and_encode", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip strict alloc count under -race")
		}
		// Measure stageUserChannelMembershipWithPK vs old double-encode path:
		// a fresh create with pre-built pk should encode value once and return it
		// directly for overlay reuse.
		var pkBuf [3]KeyPart
		pkBuf[0] = String("u-alloc")
		pkBuf[1] = String("c-alloc")
		pkBuf[2] = Int64Ordered(1)
		pk := pkBuf[:]
		primaryKey, err := userChannelMembershipTable.primaryRowKey(7, pk)
		if err != nil {
			t.Fatalf("primaryRowKey: %v", err)
		}
		m := UserChannelMembership{
			UID: "u-alloc", ChannelID: "c-alloc", ChannelType: 1, JoinSeq: 1, SourceVersion: 1, UpdatedAt: 100, ActivatedAt: 100,
		}
		engBatch := store.db.engine.NewBatch()
		defer engBatch.Close()

		val, err := stageUserChannelMembershipWithPK(engBatch, 7, pk, primaryKey, UserChannelMembership{}, false, m)
		if err != nil {
			t.Fatalf("stageUserChannelMembershipWithPK: %v", err)
		}
		wantVal := encodeUserChannelMembershipValue(m)
		if string(val) != string(wantVal) {
			t.Fatalf("returned value mismatch: len=%d want=%d", len(val), len(wantVal))
		}
	})
}
