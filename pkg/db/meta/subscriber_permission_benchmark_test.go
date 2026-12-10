package meta

import (
	"context"
	"fmt"
	"testing"
)

func TestSubscriberAndPermissionSnapshotHotPathContracts(t *testing.T) {
	db, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Fatalf("Close(): %v", err)
		}
	}()
	ctx := context.Background()
	shard := db.meta.HashSlot(7)

	ch := Channel{ChannelID: "group-contract-7", ChannelType: 2}
	if err := shard.CreateChannel(ctx, ch); err != nil {
		t.Fatalf("CreateChannel(): %v", err)
	}
	if err := shard.UpsertUser(ctx, User{UID: "u-001", SendBan: 1, SendBanVersion: 9}); err != nil {
		t.Fatalf("UpsertUser(): %v", err)
	}

	has, err := shard.HasSubscribers(ctx, ch.ChannelID, ch.ChannelType)
	if err != nil || has {
		t.Fatalf("empty HasSubscribers() = (%v, %v), want (false, nil)", has, err)
	}

	uids := make([]string, 300)
	for i := range uids {
		uids[i] = fmt.Sprintf("u-%04d", i)
	}
	wb := db.NewWriteBatch()
	defer wb.Close()
	res, err := wb.AddSubscribersCounted(7, ch.ChannelID, ch.ChannelType, uids, 1)
	if err != nil {
		t.Fatalf("AddSubscribersCounted(): %v", err)
	}
	if err := wb.Commit(); err != nil {
		t.Fatalf("Commit(): %v", err)
	}
	if res.RequestedCount != 300 || res.ChangedCount != 300 {
		t.Fatalf("AddSubscribersCounted result = %+v, want 300/300", res)
	}

	// Re-adding existing subscribers must report ChangedCount == 0.
	wb2 := db.NewWriteBatch()
	defer wb2.Close()
	res2, err := wb2.AddSubscribersCounted(7, ch.ChannelID, ch.ChannelType, uids[:10], 2)
	if err != nil {
		t.Fatalf("re-add AddSubscribersCounted(): %v", err)
	}
	if err := wb2.Commit(); err != nil {
		t.Fatalf("re-add Commit(): %v", err)
	}
	if res2.ChangedCount != 0 {
		t.Fatalf("re-add ChangedCount = %d, want 0", res2.ChangedCount)
	}

	// Paginate across all 300 subscribers and verify exact ordering and count.
	var all []string
	cursor := ""
	for {
		page, next, done, err := shard.ListSubscribersPage(ctx, ch.ChannelID, ch.ChannelType, cursor, 128)
		if err != nil {
			t.Fatalf("ListSubscribersPage(%q): %v", cursor, err)
		}
		all = append(all, page...)
		if done {
			break
		}
		cursor = next
	}
	if len(all) != 300 || all[0] != "u-0000" || all[299] != "u-0299" {
		t.Fatalf("paginated count=%d first=%q last=%q", len(all), all[0], all[len(all)-1])
	}

	// ContainsSubscriber and HasSubscribers contracts.
	ok, err := shard.ContainsSubscriber(ctx, ch.ChannelID, ch.ChannelType, "u-0150")
	if err != nil || !ok {
		t.Fatalf("ContainsSubscriber(present) = (%v, %v), want (true, nil)", ok, err)
	}
	ok, err = shard.ContainsSubscriber(ctx, ch.ChannelID, ch.ChannelType, "u-missing")
	if err != nil || ok {
		t.Fatalf("ContainsSubscriber(absent) = (%v, %v), want (false, nil)", ok, err)
	}
	has, err = shard.HasSubscribers(ctx, ch.ChannelID, ch.ChannelType)
	if err != nil || !has {
		t.Fatalf("HasSubscribers(non-empty) = (%v, %v), want (true, nil)", has, err)
	}

	// ReadPermissionSnapshot batch with alternating non-empty/empty HasSubscribers to stress-test SetBounds ping-pong reuse.
	facts, err := db.ReadPermissionSnapshot(ctx, []PermissionFactRead{
		{Kind: PermissionFactUser, HashSlot: 7, UID: "u-001"},
		{Kind: PermissionFactChannel, HashSlot: 7, ChannelID: ch.ChannelID, ChannelType: ch.ChannelType},
		{Kind: PermissionFactSubscriber, HashSlot: 7, ChannelID: ch.ChannelID, ChannelType: ch.ChannelType, UID: "u-0150"},
		{Kind: PermissionFactSubscriber, HashSlot: 7, ChannelID: ch.ChannelID, ChannelType: ch.ChannelType, UID: "u-missing"},
		{Kind: PermissionFactHasSubscribers, HashSlot: 7, ChannelID: ch.ChannelID, ChannelType: ch.ChannelType},
		{Kind: PermissionFactHasSubscribers, HashSlot: 7, ChannelID: "empty-channel-a", ChannelType: 2},
		{Kind: PermissionFactHasSubscribers, HashSlot: 7, ChannelID: ch.ChannelID, ChannelType: ch.ChannelType},
		{Kind: PermissionFactHasSubscribers, HashSlot: 7, ChannelID: "empty-channel-b", ChannelType: 2},
		{Kind: PermissionFactUser, HashSlot: 7, UID: "u-missing"},
	})
	if err != nil {
		t.Fatalf("ReadPermissionSnapshot(): %v", err)
	}
	if !facts[0].Found || facts[0].UserPolicy.SendBan != 1 || facts[0].UserPolicy.Version != 9 {
		t.Fatalf("fact[0] user = %+v", facts[0])
	}
	if !facts[1].Found || facts[1].Channel.SubscriberCount != 300 {
		t.Fatalf("fact[1] channel = %+v", facts[1])
	}
	if !facts[2].Value || facts[3].Value {
		t.Fatalf("subscriber contains facts = (%v, %v), want (true, false)", facts[2].Value, facts[3].Value)
	}
	if !facts[4].Value || facts[5].Value || !facts[6].Value || facts[7].Value {
		t.Fatalf("hasSubscribers alternating facts = (%v, %v, %v, %v), want (true, false, true, false)",
			facts[4].Value, facts[5].Value, facts[6].Value, facts[7].Value)
	}
	if facts[8].Found || facts[8].UserPolicy.Status != "ok" || facts[8].UserPolicy.SendBan != 0 {
		t.Fatalf("fact[8] missing user = %+v", facts[8])
	}

	// Corrupt subscriber value must fail closed in ContainsSubscriber, ListSubscribersPage, and ReadPermissionSnapshot.
	badKey, _ := subscriberRowKey(7, ch.ChannelID, ch.ChannelType, "u-0000")
	b := db.engine.NewBatch()
	if err := b.Set(badKey, []byte{0x01}); err != nil {
		t.Fatalf("Set corrupt: %v", err)
	}
	if err := b.Commit(true); err != nil {
		t.Fatalf("Commit corrupt: %v", err)
	}
	b.Close()
	if _, err := shard.ContainsSubscriber(ctx, ch.ChannelID, ch.ChannelType, "u-0000"); err == nil {
		t.Fatal("ContainsSubscriber accepted corrupt subscriber value")
	}
	if _, _, _, err := shard.ListSubscribersPage(ctx, ch.ChannelID, ch.ChannelType, "", 10); err == nil {
		t.Fatal("ListSubscribersPage accepted corrupt subscriber value")
	}
	if _, err := db.ReadPermissionSnapshot(ctx, []PermissionFactRead{
		{Kind: PermissionFactSubscriber, HashSlot: 7, ChannelID: ch.ChannelID, ChannelType: ch.ChannelType, UID: "u-0000"},
	}); err == nil {
		t.Fatal("ReadPermissionSnapshot accepted corrupt subscriber value")
	}
}

func BenchmarkMetaSubscriberAndPermissionHotPaths(b *testing.B) {
	db, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			b.Fatal(err)
		}
	}()
	ctx := context.Background()
	shard := db.meta.HashSlot(5)
	ch := Channel{ChannelID: "bench-group-5", ChannelType: 2}
	if err := shard.CreateChannel(ctx, ch); err != nil {
		b.Fatal(err)
	}
	if err := shard.UpsertUser(ctx, User{UID: "u-0001"}); err != nil {
		b.Fatal(err)
	}
	uids := make([]string, 1000)
	for i := range uids {
		uids[i] = fmt.Sprintf("u-%04d", i)
	}
	if err := shard.AddSubscribers(ctx, ch.ChannelID, ch.ChannelType, uids, 1); err != nil {
		b.Fatal(err)
	}

	b.Run("ListSubscribersPage_256", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			page, _, done, err := shard.ListSubscribersPage(ctx, ch.ChannelID, ch.ChannelType, "", 256)
			if err != nil || len(page) != 256 || done {
				b.Fatalf("ListSubscribersPage() = (%d, %v, %v)", len(page), done, err)
			}
		}
	})

	b.Run("HasSubscribers", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ok, err := shard.HasSubscribers(ctx, ch.ChannelID, ch.ChannelType)
			if err != nil || !ok {
				b.Fatalf("HasSubscribers() = (%v, %v)", ok, err)
			}
		}
	})

	b.Run("ContainsSubscriber", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			ok, err := shard.ContainsSubscriber(ctx, ch.ChannelID, ch.ChannelType, uids[i%len(uids)])
			if err != nil || !ok {
				b.Fatalf("ContainsSubscriber() = (%v, %v)", ok, err)
			}
		}
	})

	b.Run("ReadPermissionSnapshot_32", func(b *testing.B) {
		reads := make([]PermissionFactRead, 0, 32)
		for i := 0; i < 8; i++ {
			reads = append(reads,
				PermissionFactRead{Kind: PermissionFactUser, HashSlot: 5, UID: "u-0001"},
				PermissionFactRead{Kind: PermissionFactChannel, HashSlot: 5, ChannelID: ch.ChannelID, ChannelType: ch.ChannelType},
				PermissionFactRead{Kind: PermissionFactSubscriber, HashSlot: 5, ChannelID: ch.ChannelID, ChannelType: ch.ChannelType, UID: uids[i]},
				PermissionFactRead{Kind: PermissionFactHasSubscribers, HashSlot: 5, ChannelID: ch.ChannelID, ChannelType: ch.ChannelType},
			)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			facts, err := db.ReadPermissionSnapshot(ctx, reads)
			if err != nil || len(facts) != len(reads) {
				b.Fatalf("ReadPermissionSnapshot() = (%d, %v)", len(facts), err)
			}
		}
	})

	var nextVersion uint64 = 1
	b.Run("WriteBatchAddSubscribers_128_existing", func(b *testing.B) {
		subset := uids[:128]
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			nextVersion++
			wb := db.NewWriteBatch()
			if _, err := wb.AddSubscribersCounted(5, ch.ChannelID, ch.ChannelType, subset, nextVersion); err != nil {
				wb.Close()
				b.Fatal(err)
			}
			if err := wb.Commit(); err != nil {
				wb.Close()
				b.Fatal(err)
			}
			wb.Close()
		}
	})
}
