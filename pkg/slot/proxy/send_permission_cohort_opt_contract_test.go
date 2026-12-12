package proxy

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestSendPermissionCohortTimerAndInlineResultOptContract verifies failure modes
// for the pooled collection timer and single-member inline result optimization
// in runSendPermissionCohort:
//  1. Pooled collection timers expire accurately across repeated cohorts, wake
//     early on seal/cancel, and drain cleanly on CloseSendPermissionReads with
//     zero leaked timers/goroutines under testing/synctest.
//  2. Single-member cohorts (1-2 facts without duplicates) publish exact facts
//     via inline member result buffers without aliasing caller dst slices.
//  3. Single-member cohorts with duplicate reads or >2 reads still deduplicate
//     and align results accurately.
//  4. Early caller cancellation during collection or execution joins cleanly
//     and leaves Store admission counts at zero.
func TestSendPermissionCohortTimerAndInlineResultOptContract(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	wb := db.NewWriteBatch()
	_, err = wb.ApplySendBan(1, metadb.SendBanMutation{UID: "u", SendBan: 1})
	require.NoError(t, err)
	require.NoError(t, wb.UpsertChannel(2, metadb.Channel{ChannelID: "g", ChannelType: 2, SendBan: 1}))
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	t.Run("timer_pool_lifecycle_and_synctest_clean_close", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			store := New(&sendPermissionTestCluster{node: 2}, db)
			store.permissionCohortWindow = 5 * time.Millisecond

			reads := []PermissionMetadataRead{
				{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"},
				{Kind: PermissionMetadataReadChannel, ChannelID: "g", ChannelType: 2},
			}
			// Run several sequential single-member cohorts so timer pool acquires and releases.
			var dst [2]PermissionMetadataReadResult
			for i := 0; i < 4; i++ {
				out := store.ReadSendPermissionMetadataBatchInto(context.Background(), reads, dst[:0])
				require.Len(t, out, 2)
				require.NoError(t, out[0].Err)
				require.True(t, out[0].Found)
				require.EqualValues(t, 1, out[0].UserPolicy.SendBan)
				require.NoError(t, out[1].Err)
				require.True(t, out[1].Found)
				require.EqualValues(t, 1, out[1].Channel.SendBan)
				// Mutating dst must not affect subsequent cohorts.
				out[0].UserPolicy.SendBan = 99
			}

			// Single-member with duplicate reads (>2 inputs) must still deduplicate accurately.
			dupReads := []PermissionMetadataRead{reads[0], reads[1], reads[0]}
			dupOut := store.ReadSendPermissionMetadataBatch(context.Background(), dupReads)
			require.Len(t, dupOut, 3)
			require.Equal(t, dupOut[0], dupOut[2])
			require.EqualValues(t, 1, dupOut[0].UserPolicy.SendBan)
			require.EqualValues(t, 1, dupOut[1].Channel.SendBan)

			// Caller cancellation during collection window must cancel cohort and join cleanly.
			cancelCtx, cancel := context.WithCancel(context.Background())
			done := make(chan []PermissionMetadataReadResult, 1)
			go func() {
				done <- store.ReadSendPermissionMetadataBatch(cancelCtx, reads)
			}()
			synctest.Wait()
			cancel()
			canceledOut := <-done
			require.Len(t, canceledOut, 2)
			require.ErrorIs(t, canceledOut[0].Err, context.Canceled)
			require.ErrorIs(t, canceledOut[1].Err, context.Canceled)

			// Close must drain pooled timers cleanly without leaking timers/goroutines.
			store.CloseSendPermissionReads()
			store.permissionCohortMu.Lock()
			require.Empty(t, store.permissionTimers)
			require.Equal(t, 0, store.permissionCohortRequests)
			require.Equal(t, 0, store.permissionCohortBytes)
			store.permissionCohortMu.Unlock()
		})
	})

	t.Run("concurrent_multi_member_cohorts_stay_exact_and_race_free", func(t *testing.T) {
		store := New(&sendPermissionTestCluster{node: 2}, db)
		store.permissionCohortWindow = 2 * time.Millisecond
		defer store.CloseSendPermissionReads()

		reads := []PermissionMetadataRead{
			{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"},
			{Kind: PermissionMetadataReadChannel, ChannelID: "g", ChannelType: 2},
		}
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				var dst [2]PermissionMetadataReadResult
				out := store.ReadSendPermissionMetadataBatchInto(context.Background(), reads, dst[:0])
				require.Len(t, out, 2)
				require.NoError(t, out[0].Err)
				require.EqualValues(t, 1, out[0].UserPolicy.SendBan)
				require.NoError(t, out[1].Err)
				require.EqualValues(t, 1, out[1].Channel.SendBan)
			}()
		}
		wg.Wait()
	})
}
