package meta

import (
	"context"
	"fmt"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

// TestListUserChannelMembershipPageLeaseContracts pins bit-exact paging,
// large-limit small-result behavior (e.g. limit=1000 for 32 memberships),
// cross-round zeroing after readpool.Lease.Release, and unleased detachment.
func TestListUserChannelMembershipPageLeaseContracts(t *testing.T) {
	ctx := context.Background()
	eng, err := engine.Open(t.TempDir(), engine.Options{DisableSync: true})
	if err != nil {
		t.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()
	db := NewDB(eng)

	shard := db.HashSlot(7)
	const uid = "lease-uid-1"
	const count = 32
	for i := range count {
		err := shard.UpsertUserChannelMembership(ctx, UserChannelMembership{
			UID:           uid,
			ChannelID:     fmt.Sprintf("conv-%03d", i),
			ChannelType:   2,
			JoinSeq:       1,
			ReadSeq:       uint64(i),
			ActivatedAt:   int64(1000 + i),
			SourceVersion: 1,
			UpdatedAt:     int64(2000 + i),
		})
		if err != nil {
			t.Fatalf("Upsert %d: %v", i, err)
		}
	}

	wantRows, wantCursor, wantDone, err := shard.ListUserChannelMembershipPage(ctx, uid, UserChannelMembershipCursor{}, 1000)
	if err != nil || !wantDone || len(wantRows) != count {
		t.Fatalf("unleased baseline: len=%d done=%v err=%v", len(wantRows), wantDone, err)
	}

	// Leased calls with large limit (1000) and small limit (10) across rounds.
	for round := range 10 {
		lease, reqCtx := readpool.WithContext(ctx)
		got, cur, done, err := shard.ListUserChannelMembershipPage(reqCtx, uid, UserChannelMembershipCursor{}, 1000)
		if err != nil || done != wantDone || cur != wantCursor || len(got) != len(wantRows) {
			lease.Release()
			t.Fatalf("round %d leased(1000): len=%d cur=%+v done=%v err=%v", round, len(got), cur, done, err)
		}
		for i := range wantRows {
			if got[i] != wantRows[i] {
				lease.Release()
				t.Fatalf("round %d row %d mismatch: got %+v want %+v", round, i, got[i], wantRows[i])
			}
		}
		// Paginated 10-row page
		page1, cur1, done1, err := shard.ListUserChannelMembershipPage(reqCtx, uid, UserChannelMembershipCursor{}, 10)
		if err != nil || done1 || len(page1) != 10 || cur1.ChannelID != page1[9].ChannelID {
			lease.Release()
			t.Fatalf("round %d page1: len=%d done=%v cur=%+v err=%v", round, len(page1), done1, cur1, err)
		}
		lease.Release()
	}

	// Unleased baseline slice captured before leased rounds must remain untouched.
	for i := range wantRows {
		if wantRows[i].UID != uid || wantRows[i].ChannelID == "" {
			t.Fatalf("unleased row %d mutated: %+v", i, wantRows[i])
		}
	}
}

func BenchmarkListUserChannelMembershipPage32Limit1000Leased(b *testing.B) {
	ctx := context.Background()
	eng, err := engine.Open(b.TempDir(), engine.Options{DisableSync: true})
	if err != nil {
		b.Fatalf("engine.Open: %v", err)
	}
	defer eng.Close()
	db := NewDB(eng)

	shard := db.HashSlot(7)
	const uid = "bench-uid-32"
	for i := range 32 {
		if err := shard.UpsertUserChannelMembership(ctx, UserChannelMembership{
			UID:           uid,
			ChannelID:     fmt.Sprintf("conv-%03d", i),
			ChannelType:   2,
			JoinSeq:       1,
			ActivatedAt:   int64(1000 + i),
			SourceVersion: 1,
			UpdatedAt:     int64(2000 + i),
		}); err != nil {
			b.Fatalf("Upsert: %v", err)
		}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lease, reqCtx := readpool.WithContext(ctx)
		rows, _, _, err := shard.ListUserChannelMembershipPage(reqCtx, uid, UserChannelMembershipCursor{}, 1000)
		if err != nil || len(rows) != 32 {
			lease.Release()
			b.Fatalf("ListUserChannelMembershipPage: len=%d err=%v", len(rows), err)
		}
		lease.Release()
	}
}
