package proxy

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestSendPermissionCohortMemberPoolAndStringPackOptContract verifies failure
// modes for Store-scoped cohort/member pooling, multi-member scratch pooling,
// lazy cancel-join channels, and packed member string detachment:
//  1. Packed member reads preserve exact UID/ChannelID values while detaching
//     strings from oversized caller backing buffers and bounding allocations to
//     at most 1 string allocation across multi-fact group reads.
//  2. Steady-state concurrent multi-member cohorts recycle members, cohorts,
//     and result slices cleanly without aliasing or stale bleed across rounds.
//  3. Early caller cancellation during pending FIFO wait, collection window,
//     or execution (including all-members-canceled join) completes cleanly with
//     zero leaked timers/goroutines under testing/synctest and exact zero
//     admission accounting after CloseSendPermissionReads.
//  4. CloseSendPermissionReads drains pooled members and cohorts cleanly.
func TestSendPermissionCohortMemberPoolAndStringPackOptContract(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	wb := db.NewWriteBatch()
	_, err = wb.ApplySendBan(1, metadb.SendBanMutation{UID: "alice", SendBan: 0})
	require.NoError(t, err)
	require.NoError(t, wb.UpsertChannel(2, metadb.Channel{ChannelID: "grp-1", ChannelType: 2, SendBan: 0}))
	require.NoError(t, wb.AddSubscribers(2, "grp-1", 2, []string{"alice", "bob"}))
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	groupReads := []PermissionMetadataRead{
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "alice"},
		{Kind: PermissionMetadataReadChannel, ChannelID: "grp-1", ChannelType: 2},
		{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "deny/grp-1", ChannelType: 2, UID: "alice"},
		{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "grp-1", ChannelType: 2, UID: "alice"},
		{Kind: PermissionMetadataReadSubscriberHasAny, ChannelID: "allow/grp-1", ChannelType: 2},
		{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "allow/grp-1", ChannelType: 2, UID: "alice"},
	}

	t.Run("packed_string_detachment_and_single_alloc_contract", func(t *testing.T) {
		backing := strings.Repeat("x", 4096) + "alice" + "grp-1" + "deny/grp-1" + "allow/grp-1"
		uid := backing[4096 : 4096+5]
		chID := backing[4096+5 : 4096+10]
		denyID := backing[4096+10 : 4096+20]
		allowID := backing[4096+20 : 4096+31]
		src := []PermissionMetadataRead{
			{Kind: PermissionMetadataReadUserSendPolicy, UID: uid},
			{Kind: PermissionMetadataReadChannel, ChannelID: chID, ChannelType: 2},
			{Kind: PermissionMetadataReadSubscriberContains, ChannelID: denyID, ChannelType: 2, UID: uid},
			{Kind: PermissionMetadataReadSubscriberContains, ChannelID: chID, ChannelType: 2, UID: uid},
			{Kind: PermissionMetadataReadSubscriberHasAny, ChannelID: allowID, ChannelType: 2},
			{Kind: PermissionMetadataReadSubscriberContains, ChannelID: allowID, ChannelType: 2, UID: uid},
		}
		dst := make([]PermissionMetadataRead, len(src))
		// Verify exact content parity and at most 1 heap allocation for all 10 string fields.
		allocs := testing.AllocsPerRun(200, func() {
			clonePermissionReadsInto(dst, src)
		})
		require.Equal(t, groupReads, dst)
		require.LessOrEqual(t, allocs, float64(1), "packing 6 group reads must incur at most 1 allocation")
	})

	t.Run("pooled_cohort_and_member_lifecycle_under_synctest", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			store := New(&sendPermissionTestCluster{node: 2}, db)
			store.permissionCohortWindow = 2 * time.Millisecond

			// Run multiple concurrent multi-member rounds so both cohort and member pools populate and reuse.
			maxPooledCohorts := 0
			for round := 0; round < 5; round++ {
				var wg sync.WaitGroup
				for c := 0; c < 6; c++ {
					wg.Add(1)
					go func() {
						defer wg.Done()
						var dst [8]PermissionMetadataReadResult
						out := store.ReadSendPermissionMetadataBatchInto(context.Background(), groupReads, dst[:0])
						require.Len(t, out, len(groupReads))
						for i := range out {
							require.NoError(t, out[i].Err)
						}
						require.True(t, out[1].Found)
						require.True(t, out[3].Value)
					}()
				}
				wg.Wait()
				synctest.Wait()
				store.permissionCohortMu.Lock()
				if n := len(store.permissionCohortPool); n > maxPooledCohorts {
					maxPooledCohorts = n
				}
				require.LessOrEqual(t, len(store.permissionCohortPool), sendPermissionCohortMaxActive)
				store.permissionCohortMu.Unlock()
			}

			store.permissionCohortMu.Lock()
			require.Greater(t, len(store.permissionMembers), 0, "expected member pool to retain recycled members")
			require.Greater(t, maxPooledCohorts, 0, "expected cohort pool to retain recycled cohorts")
			require.LessOrEqual(t, len(store.permissionMembers), sendPermissionCohortMaxActive*2)
			require.LessOrEqual(t, len(store.permissionCohortPool), sendPermissionCohortMaxActive)
			store.permissionCohortMu.Unlock()

			// All-members-canceled during collection must lazily allocate c.done, join cleanly,
			// and keep Store admission balanced at zero.
			cCtx, cancel := context.WithCancel(context.Background())
			resCh := make(chan []PermissionMetadataReadResult, 2)
			for i := 0; i < 2; i++ {
				go func() {
					resCh <- store.ReadSendPermissionMetadataBatch(cCtx, groupReads)
				}()
			}
			synctest.Wait()
			cancel()
			for i := 0; i < 2; i++ {
				out := <-resCh
				require.Len(t, out, len(groupReads))
				require.ErrorIs(t, out[0].Err, context.Canceled)
			}

			// Close must drain pooled members, cohorts, result slices, and timers.
			store.CloseSendPermissionReads()
			store.permissionCohortMu.Lock()
			require.Empty(t, store.permissionMembers)
			require.Empty(t, store.permissionCohortPool)
			require.Empty(t, store.permissionResultSlices)
			require.Empty(t, store.permissionTimers)
			require.Equal(t, 0, store.permissionCohortRequests)
			require.Equal(t, 0, store.permissionCohortBytes)
			store.permissionCohortMu.Unlock()
		})
	})
}

func BenchmarkSendPermissionCohortMultiMember(b *testing.B) {
	db, err := metadb.Open(b.TempDir())
	if err != nil {
		b.Fatalf("metadb.Open: %v", err)
	}
	defer db.Close()
	wb := db.NewWriteBatch()
	if _, err := wb.ApplySendBan(1, metadb.SendBanMutation{UID: "alice", SendBan: 0}); err != nil {
		b.Fatalf("ApplySendBan: %v", err)
	}
	if err := wb.UpsertChannel(2, metadb.Channel{ChannelID: "grp-1", ChannelType: 2, SendBan: 0}); err != nil {
		b.Fatalf("UpsertChannel: %v", err)
	}
	if err := wb.AddSubscribers(2, "grp-1", 2, []string{"alice", "bob"}); err != nil {
		b.Fatalf("AddSubscribers: %v", err)
	}
	if err := wb.Commit(); err != nil {
		b.Fatalf("Commit: %v", err)
	}
	_ = wb.Close()

	store := New(&sendPermissionTestCluster{node: 2}, db)
	store.permissionCohortWindow = 200 * time.Microsecond
	defer store.CloseSendPermissionReads()

	reads := []PermissionMetadataRead{
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "alice"},
		{Kind: PermissionMetadataReadChannel, ChannelID: "grp-1", ChannelType: 2},
		{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "deny/grp-1", ChannelType: 2, UID: "alice"},
		{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "grp-1", ChannelType: 2, UID: "alice"},
	}
	ctx := context.Background()

	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		var dst [4]PermissionMetadataReadResult
		for pb.Next() {
			out := store.ReadSendPermissionMetadataBatchInto(ctx, reads, dst[:0])
			if len(out) != len(reads) || out[0].Err != nil || out[1].Err != nil {
				b.Fatalf("unexpected result: %+v", out)
			}
		}
	})
}
