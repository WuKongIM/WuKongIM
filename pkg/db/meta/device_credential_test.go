package meta

import (
	"context"
	"fmt"
	"testing"
)

func TestDeviceCredentialUpsertGetAndIsolation(t *testing.T) {
	store := openTestMetaStore(t)
	defer store.close(t)
	ctx := context.Background()
	left := store.db.HashSlot(1)
	right := store.db.HashSlot(2)

	c1 := DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "web-1", Token: "tok-1", DeviceLevel: 0, UpdatedAt: 100}
	c2 := DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "web-2", Token: "tok-2", DeviceLevel: 0, UpdatedAt: 200}
	if err := left.UpsertDeviceCredential(ctx, c1); err != nil {
		t.Fatalf("UpsertDeviceCredential(c1): %v", err)
	}
	if err := left.UpsertDeviceCredential(ctx, c2); err != nil {
		t.Fatalf("UpsertDeviceCredential(c2): %v", err)
	}

	got1, ok, err := left.GetDeviceCredential(ctx, "u1", 1, "web-1")
	if err != nil || !ok || got1 != c1 {
		t.Fatalf("GetDeviceCredential(web-1) = (%+v, %v, %v), want %+v", got1, ok, err, c1)
	}
	got2, ok, err := left.GetDeviceCredential(ctx, "u1", 1, "web-2")
	if err != nil || !ok || got2 != c2 {
		t.Fatalf("GetDeviceCredential(web-2) = (%+v, %v, %v), want %+v", got2, ok, err, c2)
	}
	if _, ok, err := right.GetDeviceCredential(ctx, "u1", 1, "web-1"); err != nil || ok {
		t.Fatalf("right GetDeviceCredential() = (ok=%v, err=%v), want missing", ok, err)
	}

	// Revoking web-1 (empty token) keeps row present with empty token and leaves web-2 untouched.
	revoked := DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "web-1", Token: "", DeviceLevel: 0, UpdatedAt: 300}
	if err := left.UpsertDeviceCredential(ctx, revoked); err != nil {
		t.Fatalf("UpsertDeviceCredential(revoke): %v", err)
	}
	got1, ok, err = left.GetDeviceCredential(ctx, "u1", 1, "web-1")
	if err != nil || !ok || got1 != revoked {
		t.Fatalf("revoked GetDeviceCredential(web-1) = (%+v, %v, %v), want %+v", got1, ok, err, revoked)
	}
	got2, ok, err = left.GetDeviceCredential(ctx, "u1", 1, "web-2")
	if err != nil || !ok || got2 != c2 {
		t.Fatalf("sibling GetDeviceCredential(web-2) = (%+v, %v, %v), want %+v", got2, ok, err, c2)
	}
}

func TestDeviceCredentialValidationRejectsEmptyKeys(t *testing.T) {
	store := openTestMetaStore(t)
	defer store.close(t)
	ctx := context.Background()
	shard := store.db.HashSlot(1)

	if err := shard.UpsertDeviceCredential(ctx, DeviceCredential{UID: "", DeviceFlag: 1, DeviceID: "d1", Token: "t"}); err == nil {
		t.Fatal("expected error for empty UID")
	}
	if err := shard.UpsertDeviceCredential(ctx, DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "", Token: "t"}); err == nil {
		t.Fatal("expected error for empty DeviceID")
	}
}

func TestDeviceCredentialEvictsOldestBeyondCapAndTieBreaksDeterministically(t *testing.T) {
	store := openTestMetaStore(t)
	defer store.close(t)
	ctx := context.Background()
	shard := store.db.HashSlot(3)

	// Fill to exact cap (64). Two oldest rows share UpdatedAt=10 to test deterministic tie-break on DeviceID.
	if err := shard.UpsertDeviceCredential(ctx, DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "dev-b", Token: "tb", UpdatedAt: 10}); err != nil {
		t.Fatalf("UpsertDeviceCredential(dev-b): %v", err)
	}
	if err := shard.UpsertDeviceCredential(ctx, DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "dev-a", Token: "ta", UpdatedAt: 10}); err != nil {
		t.Fatalf("UpsertDeviceCredential(dev-a): %v", err)
	}
	for i := 2; i < MaxDeviceCredentialsPerFlag; i++ {
		if err := shard.UpsertDeviceCredential(ctx, DeviceCredential{
			UID:        "u1",
			DeviceFlag: 1,
			DeviceID:   fmt.Sprintf("dev-%03d", i),
			Token:      fmt.Sprintf("tok-%03d", i),
			UpdatedAt:  int64(100 + i),
		}); err != nil {
			t.Fatalf("UpsertDeviceCredential(%d): %v", i, err)
		}
	}

	// Updating an existing key at cap must not evict anything.
	if err := shard.UpsertDeviceCredential(ctx, DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "dev-002", Token: "tok-002-new", UpdatedAt: 500}); err != nil {
		t.Fatalf("UpsertDeviceCredential(existing): %v", err)
	}
	if _, ok, err := shard.GetDeviceCredential(ctx, "u1", 1, "dev-a"); err != nil || !ok {
		t.Fatalf("existing update unexpectedly evicted dev-a: ok=%v err=%v", ok, err)
	}

	// 65th distinct device must evict "dev-a" (UpdatedAt=10, lexicographically smallest).
	if err := shard.UpsertDeviceCredential(ctx, DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "dev-064", Token: "tok-064", UpdatedAt: 600}); err != nil {
		t.Fatalf("UpsertDeviceCredential(65th): %v", err)
	}
	if _, ok, err := shard.GetDeviceCredential(ctx, "u1", 1, "dev-a"); err != nil || ok {
		t.Fatalf("dev-a should have been evicted: ok=%v err=%v", ok, err)
	}
	if _, ok, err := shard.GetDeviceCredential(ctx, "u1", 1, "dev-b"); err != nil || !ok {
		t.Fatalf("dev-b should still exist: ok=%v err=%v", ok, err)
	}

	// 66th distinct device must evict "dev-b".
	if err := shard.UpsertDeviceCredential(ctx, DeviceCredential{UID: "u1", DeviceFlag: 1, DeviceID: "dev-065", Token: "tok-065", UpdatedAt: 700}); err != nil {
		t.Fatalf("UpsertDeviceCredential(66th): %v", err)
	}
	if _, ok, err := shard.GetDeviceCredential(ctx, "u1", 1, "dev-b"); err != nil || ok {
		t.Fatalf("dev-b should have been evicted: ok=%v err=%v", ok, err)
	}

	rows, err := shard.ListDeviceCredentials(ctx, "u1", 1)
	if err != nil {
		t.Fatalf("ListDeviceCredentials(): %v", err)
	}
	if len(rows) != MaxDeviceCredentialsPerFlag {
		t.Fatalf("len(rows) = %d, want %d", len(rows), MaxDeviceCredentialsPerFlag)
	}
}

func TestDeviceCredentialWriteBatchEvictionAndClear(t *testing.T) {
	metaStore, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	defer metaStore.Close()
	ctx := context.Background()

	// Unrelated flag and user must survive ClearDeviceCredentials("u1", 1).
	if err := metaStore.ForHashSlot(5).UpsertDeviceCredential(ctx, DeviceCredential{UID: "u1", DeviceFlag: 0, DeviceID: "app-1", Token: "t-app", UpdatedAt: 1}); err != nil {
		t.Fatalf("seed other flag: %v", err)
	}
	if err := metaStore.ForHashSlot(5).UpsertDeviceCredential(ctx, DeviceCredential{UID: "u2", DeviceFlag: 1, DeviceID: "web-1", Token: "t-u2", UpdatedAt: 1}); err != nil {
		t.Fatalf("seed other user: %v", err)
	}

	// Stage 70 credentials in a single WriteBatch -> only newest 64 survive.
	wb := metaStore.NewWriteBatch()
	for i := 0; i < MaxDeviceCredentialsPerFlag+6; i++ {
		if err := wb.UpsertDeviceCredential(5, DeviceCredential{
			UID:        "u1",
			DeviceFlag: 1,
			DeviceID:   fmt.Sprintf("batch-%03d", i),
			Token:      fmt.Sprintf("tok-%03d", i),
			UpdatedAt:  int64(1000 + i),
		}); err != nil {
			t.Fatalf("wb.UpsertDeviceCredential(%d): %v", i, err)
		}
	}
	if err := wb.Commit(); err != nil {
		t.Fatalf("wb.Commit(): %v", err)
	}

	shard := metaStore.ForHashSlot(5)
	rows, err := shard.ListDeviceCredentials(ctx, "u1", 1)
	if err != nil {
		t.Fatalf("ListDeviceCredentials(): %v", err)
	}
	if len(rows) != MaxDeviceCredentialsPerFlag {
		t.Fatalf("batch len(rows) = %d, want %d", len(rows), MaxDeviceCredentialsPerFlag)
	}
	if _, err := shard.GetDeviceCredential(ctx, "u1", 1, "batch-000"); err == nil {
		t.Fatal("batch-000 should be evicted")
	}
	if _, err := shard.GetDeviceCredential(ctx, "u1", 1, "batch-005"); err == nil {
		t.Fatal("batch-005 should be evicted")
	}
	if _, err := shard.GetDeviceCredential(ctx, "u1", 1, "batch-006"); err != nil {
		t.Fatalf("batch-006 should survive: err=%v", err)
	}

	// ClearDeviceCredentials removes all rows for (u1, 1) and preserves (u1, 0) and (u2, 1).
	wb2 := metaStore.NewWriteBatch()
	if err := wb2.ClearDeviceCredentials(5, "u1", 1); err != nil {
		t.Fatalf("wb2.ClearDeviceCredentials(): %v", err)
	}
	if err := wb2.Commit(); err != nil {
		t.Fatalf("wb2.Commit(): %v", err)
	}
	rows, err = shard.ListDeviceCredentials(ctx, "u1", 1)
	if err != nil {
		t.Fatalf("ListDeviceCredentials(after clear): %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows after clear) = %d, want 0", len(rows))
	}
	if _, err := shard.GetDeviceCredential(ctx, "u1", 0, "app-1"); err != nil {
		t.Fatalf("other flag app-1 should survive: err=%v", err)
	}
	if _, err := shard.GetDeviceCredential(ctx, "u2", 1, "web-1"); err != nil {
		t.Fatalf("other user u2 should survive: err=%v", err)
	}
}

func TestDeviceCredentialSnapshotTokenInvalidationAndInspect(t *testing.T) {
	store := openTestMetaStore(t)
	defer store.close(t)
	ctx := context.Background()
	shard := store.db.HashSlot(5)

	cred := DeviceCredential{UID: "user", DeviceFlag: 1, DeviceID: "web-1", Token: "secret-tok", DeviceLevel: 0, UpdatedAt: 12345}
	if err := shard.UpsertDeviceCredential(ctx, cred); err != nil {
		t.Fatalf("UpsertDeviceCredential(): %v", err)
	}

	// Inspect scan exposes row.
	res, err := InspectScan(ctx, store.db, InspectScanRequest{Table: "device_credential", HashSlot: 5, HashSlotSet: true, Limit: 10})
	if err != nil {
		t.Fatalf("InspectScan(device_credential): %v", err)
	}
	if len(res.Rows) != 1 || res.Rows[0]["device_id"] != "web-1" {
		t.Fatalf("InspectScan rows = %+v, want 1 row for web-1", res.Rows)
	}

	// Snapshot token invalidation blanks Token while keeping DeviceLevel and UpdatedAt.
	pk, err := deviceCredentialTable.primaryRowKey(5, KeyParts{String("user"), Int64Ordered(1), String("web-1")})
	if err != nil {
		t.Fatalf("primaryRowKey(): %v", err)
	}
	rawVal := encodeDeviceCredentialValue(cred)
	invalidated, err := invalidateSnapshotAuthenticationToken(pk, rawVal, []HashSlot{5})
	if err != nil {
		t.Fatalf("invalidateSnapshotAuthenticationToken(): %v", err)
	}
	decoded, err := decodeDeviceCredentialValue("user", 1, "web-1", invalidated)
	if err != nil {
		t.Fatalf("decodeDeviceCredentialValue(): %v", err)
	}
	if decoded.Token != "" || decoded.DeviceLevel != cred.DeviceLevel || decoded.UpdatedAt != cred.UpdatedAt {
		t.Fatalf("decoded after invalidation = %+v, want empty token with preserved level/updatedAt", decoded)
	}
}
