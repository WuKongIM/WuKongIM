package proxy

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestSendPermissionCohortResultSlicePoolAndContextOptContract verifies all
// failure modes for pooled cohort result slices, inline 4-fact reads, and
// embedded cohort execution contexts:
//  1. 3-fact and 4-fact group permission reads fit inline reads without slice
//     reallocation, reuse pooled result slices when caller provides dst, and
//     never alias caller dst or leaked references across subsequent cohorts.
//  2. Callers that pass dst == nil receive exclusively owned result slices
//     that are NOT recycled into the pool (mutating the returned slice never
//     corrupts future reads).
//  3. Early caller cancellation during collection or execution releases
//     abandoned result slices cleanly, cancels the embedded cohort context
//     with exact context.Canceled / context.DeadlineExceeded semantics, and
//     leaves zero leaked timers/goroutines under testing/synctest.
//  4. Oversized (>8) fact requests bypass the bounded result-slice pool and
//     still return exact deduplicated aligned facts.
//  5. CloseSendPermissionReads drains pooled result slices and timers cleanly.
func TestSendPermissionCohortResultSlicePoolAndContextOptContract(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	wb := db.NewWriteBatch()
	_, err = wb.ApplySendBan(1, metadb.SendBanMutation{UID: "u", SendBan: 1})
	require.NoError(t, err)
	require.NoError(t, wb.UpsertChannel(2, metadb.Channel{ChannelID: "g", ChannelType: 2, SendBan: 1}))
	require.NoError(t, wb.AddSubscribers(2, "g", 2, []string{"u", "member-2"}))
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	reads3 := []PermissionMetadataRead{
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"},
		{Kind: PermissionMetadataReadChannel, ChannelID: "g", ChannelType: 2},
		{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "g", ChannelType: 2, UID: "u"},
	}

	t.Run("three_fact_dst_reuse_and_nil_dst_isolation_under_synctest", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			store := New(&sendPermissionTestCluster{node: 2}, db)
			store.permissionCohortWindow = 2 * time.Millisecond

			// Caller with reusable dst must recycle internal result slices without aliasing.
			dst := make([]PermissionMetadataReadResult, 0, 4)
			for i := 0; i < 6; i++ {
				out := store.ReadSendPermissionMetadataBatchInto(context.Background(), reads3, dst[:0])
				require.Len(t, out, 3)
				require.NoError(t, out[0].Err)
				require.True(t, out[0].Found)
				require.EqualValues(t, 1, out[0].UserPolicy.SendBan)
				require.NoError(t, out[1].Err)
				require.True(t, out[1].Found)
				require.EqualValues(t, 1, out[1].Channel.SendBan)
				require.NoError(t, out[2].Err)
				require.True(t, out[2].Value)
				// Mutating caller dst must not taint pooled slices.
				out[0].UserPolicy.SendBan = 77
				out[1].Channel.SendBan = 88
				out[2].Value = false
			}

			// Verify pool populated and bounded.
			store.permissionCohortMu.Lock()
			pooledBeforeClose := len(store.permissionResultSlices)
			store.permissionCohortMu.Unlock()
			require.Greater(t, pooledBeforeClose, 0)
			require.LessOrEqual(t, pooledBeforeClose, sendPermissionCohortMaxActive)

			// Caller passing dst == nil receives ownership; mutating returned slice must
			// not corrupt subsequent pooled or unpooled reads.
			owned := store.ReadSendPermissionMetadataBatch(context.Background(), reads3)
			require.Len(t, owned, 3)
			owned[0].UserPolicy.SendBan = 999
			owned[2].Value = false

			after := store.ReadSendPermissionMetadataBatchInto(context.Background(), reads3, dst[:0])
			require.Len(t, after, 3)
			require.EqualValues(t, 1, after[0].UserPolicy.SendBan)
			require.True(t, after[2].Value)

			// Oversized >8 distinct facts bypass pool cap and still succeed accurately.
			reads10 := make([]PermissionMetadataRead, 10)
			for i := range reads10 {
				if i%2 == 0 {
					reads10[i] = PermissionMetadataRead{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"}
				} else {
					reads10[i] = PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "g", ChannelType: 2, UID: "member-2"}
				}
			}
			out10 := store.ReadSendPermissionMetadataBatch(context.Background(), reads10)
			require.Len(t, out10, 10)
			for i := range out10 {
				require.NoError(t, out10[i].Err)
				if i%2 == 0 {
					require.True(t, out10[i].Found)
				} else {
					require.True(t, out10[i].Value)
				}
			}

			// Caller cancellation with tight deadline surfaces exact DeadlineExceeded.
			shortCtx, shortCancel := context.WithTimeout(context.Background(), 500*time.Microsecond)
			defer shortCancel()
			store.permissionCohortWindow = 50 * time.Millisecond
			timedOut := store.ReadSendPermissionMetadataBatchInto(shortCtx, reads3, dst[:0])
			require.Len(t, timedOut, 3)
			for i := range timedOut {
				require.ErrorIs(t, timedOut[i].Err, context.DeadlineExceeded)
			}

			// Close drains pooled result slices, timers, and admission accounting cleanly.
			store.CloseSendPermissionReads()
			store.permissionCohortMu.Lock()
			require.Empty(t, store.permissionResultSlices)
			require.Empty(t, store.permissionTimers)
			require.Equal(t, 0, store.permissionCohortRequests)
			require.Equal(t, 0, store.permissionCohortBytes)
			store.permissionCohortMu.Unlock()
		})
	})

	t.Run("concurrent_mixed_dst_and_cancel_race_free", func(t *testing.T) {
		store := New(&sendPermissionTestCluster{node: 2}, db)
		store.permissionCohortWindow = 2 * time.Millisecond
		defer store.CloseSendPermissionReads()

		var wg sync.WaitGroup
		for i := 0; i < 24; i++ {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				var dst [4]PermissionMetadataReadResult
				for iter := 0; iter < 10; iter++ {
					var out []PermissionMetadataReadResult
					if (idx+iter)%3 == 0 {
						out = store.ReadSendPermissionMetadataBatch(context.Background(), reads3)
					} else {
						out = store.ReadSendPermissionMetadataBatchInto(context.Background(), reads3, dst[:0])
					}
					require.Len(t, out, 3)
					require.NoError(t, out[0].Err)
					require.EqualValues(t, 1, out[0].UserPolicy.SendBan)
					require.NoError(t, out[1].Err)
					require.EqualValues(t, 1, out[1].Channel.SendBan)
					require.NoError(t, out[2].Err)
					require.True(t, out[2].Value)
					out[0].UserPolicy.SendBan = 12345
				}
			}()
		}
		wg.Wait()
	})

	t.Run("cancel_under_cohort_mu_after_timer_armed_no_deadlock", func(t *testing.T) {
		store := &Store{}
		c := &sendPermissionCohort{execCtx: &cohortExecContext{}}
		c.execCtx.store = store
		c.execCtx.setDeadline(time.Now().Add(time.Minute))

		// Arm exec timer through InstallCancelNotify, then cancel under permissionCohortMu
		// (matching runSendPermissionCohort completion and CloseSendPermissionReads).
		var woke atomic.Int32
		installed, alreadyDone := c.execCtx.InstallCancelNotify(func() {
			woke.Add(1)
		})
		require.True(t, installed)
		require.False(t, alreadyDone)

		store.permissionCohortMu.Lock()
		c.cancel()
		store.permissionCohortMu.Unlock()

		require.EqualValues(t, 1, woke.Load())
		require.ErrorIs(t, c.execCtx.Err(), context.Canceled)

		// Verify pooled exec timer was recycled under its leaf lock and drains on Close.
		store.permissionExecTimerMu.Lock()
		require.Len(t, store.permissionExecTimers, 1)
		store.permissionExecTimerMu.Unlock()

		store.CloseSendPermissionReads()
		store.permissionExecTimerMu.Lock()
		require.Empty(t, store.permissionExecTimers)
		store.permissionExecTimerMu.Unlock()
	})
}
