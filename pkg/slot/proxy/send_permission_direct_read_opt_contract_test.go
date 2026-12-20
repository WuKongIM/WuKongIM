package proxy

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

type blockingDirectBarrierCluster struct {
	*sendPermissionTestCluster
	barrierCalls atomic.Int32
	blockBarrier bool
	entered      chan struct{}
	release      chan struct{}
}

func (c *blockingDirectBarrierCluster) ReadSlotBarrier(ctx context.Context, slot multiraft.SlotID) error {
	c.barrierCalls.Add(1)
	if c.blockBarrier {
		select {
		case c.entered <- struct{}{}:
		default:
		}
		select {
		case <-c.release:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return c.sendPermissionTestCluster.ReadSlotBarrier(ctx, slot)
}

// TestReadSendPermissionMetadataBatchDirectOptContract locks every failure mode
// of Store.ReadSendPermissionMetadataBatchDirect:
//  1. Executes immediately without waiting for sendPermissionCohortWindow (even
//     when cohort collection is configured long) and without consuming or being
//     blocked by gateway cohort capacity.
//  2. Still performs real fresh Slot ReadIndex barriers and returns exact
//     authoritative Channel + PersonDirectoryFence facts.
//  3. Validates empty, invalid, oversized, nil-store, and canceled inputs.
//  4. CloseSendPermissionReads cancels in-flight direct reads, joins them before
//     returning, and rejects subsequent direct reads with context.Canceled.
func TestReadSendPermissionMetadataBatchDirectOptContract(t *testing.T) {
	t.Run("bypasses_cohort_window_with_real_fresh_barrier", func(t *testing.T) {
		db, err := metadb.Open(t.TempDir())
		require.NoError(t, err)
		defer db.Close()
		base := &sendPermissionTestCluster{node: 2}
		cl := &blockingDirectBarrierCluster{sendPermissionTestCluster: base}
		store := New(cl, db)
		defer store.CloseSendPermissionReads()

		// Configure an exaggerated cohort window so any caller accidentally entering
		// send_permission_cohort would stall 500ms.
		store.permissionCohortWindow = 500 * time.Millisecond

		channelID := "direct-a@direct-b"
		hs := cl.HashSlotForKey(channelID)
		wb := db.NewWriteBatch()
		require.NoError(t, wb.UpsertChannel(hs, metadb.Channel{
			ChannelID:                     channelID,
			ChannelType:                   1,
			DirectoryProjectionState:      metadb.DirectoryProjectionReady,
			DirectoryProjectionGeneration: 3,
		}))
		require.NoError(t, wb.UpsertChannelRuntimeMeta(hs, metadb.ChannelRuntimeMeta{
			ChannelID: channelID, ChannelType: 1,
			ChannelEpoch: 2, LeaderEpoch: 4, RouteGeneration: 5, DirectoryGeneration: 3,
			Replicas: []uint64{2}, ISR: []uint64{2}, Leader: 2, MinISR: 1, Status: 1,
		}))
		require.NoError(t, wb.Commit())
		require.NoError(t, wb.Close())

		reads := []PermissionMetadataRead{
			{Kind: PermissionMetadataReadChannel, ChannelID: channelID, ChannelType: 1},
			{Kind: PermissionMetadataReadChannel, ChannelID: "direct-missing@x", ChannelType: 1},
			{Kind: PermissionMetadataReadChannel, ChannelID: channelID, ChannelType: 1},
		}
		start := time.Now()
		results := store.ReadSendPermissionMetadataBatchDirect(context.Background(), reads)
		elapsed := time.Since(start)

		require.Less(t, elapsed, 100*time.Millisecond, "direct read must bypass 500ms cohort collection window")
		require.GreaterOrEqual(t, cl.barrierCalls.Load(), int32(1), "direct read must execute fresh Slot barrier")
		require.Len(t, results, 3)
		require.NoError(t, results[0].Err)
		require.True(t, results[0].Found)
		require.Equal(t, metadb.DirectoryProjectionReady, results[0].Channel.DirectoryProjectionState)
		require.Equal(t, metadb.PersonDirectoryAppendFence{
			ChannelEpoch: 2, LeaderEpoch: 4, RouteGeneration: 5, DirectoryGeneration: 3,
		}, results[0].PersonDirectoryFence)
		require.NoError(t, results[1].Err)
		require.False(t, results[1].Found)
		require.Equal(t, results[0], results[2])

		// Must leave gateway cohort counters untouched.
		store.permissionCohortMu.Lock()
		require.Empty(t, store.permissionCohorts)
		require.Zero(t, store.permissionCohortRequests)
		require.Zero(t, store.permissionCohortBytes)
		store.permissionCohortMu.Unlock()
	})

	t.Run("input_validation_and_cancellation", func(t *testing.T) {
		var nilStore *Store
		got := nilStore.ReadSendPermissionMetadataBatchDirect(context.Background(), []PermissionMetadataRead{
			{Kind: PermissionMetadataReadChannel, ChannelID: "a@b", ChannelType: 1},
		})
		require.Len(t, got, 1)
		require.ErrorIs(t, got[0].Err, metadb.ErrInvalidArgument)

		db, err := metadb.Open(t.TempDir())
		require.NoError(t, err)
		defer db.Close()
		store := New(&sendPermissionTestCluster{node: 2}, db)
		defer store.CloseSendPermissionReads()

		require.Nil(t, store.ReadSendPermissionMetadataBatchDirect(context.Background(), nil))

		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		got = store.ReadSendPermissionMetadataBatchDirect(canceled, []PermissionMetadataRead{
			{Kind: PermissionMetadataReadChannel, ChannelID: "a@b", ChannelType: 1},
		})
		require.Len(t, got, 1)
		require.ErrorIs(t, got[0].Err, context.Canceled)

		oversized := make([]PermissionMetadataRead, permissionBatchMaxReads+1)
		for i := range oversized {
			oversized[i] = PermissionMetadataRead{Kind: PermissionMetadataReadChannel, ChannelID: "a@b", ChannelType: 1}
		}
		got = store.ReadSendPermissionMetadataBatchDirect(context.Background(), oversized)
		require.Len(t, got, len(oversized))
		require.ErrorIs(t, got[0].Err, metadb.ErrInvalidArgument)
	})

	t.Run("close_cancels_and_joins_inflight_direct_read", func(t *testing.T) {
		db, err := metadb.Open(t.TempDir())
		require.NoError(t, err)
		defer db.Close()
		base := &sendPermissionTestCluster{node: 2}
		cl := &blockingDirectBarrierCluster{
			sendPermissionTestCluster: base,
			blockBarrier:              true,
			entered:                   make(chan struct{}, 1),
			release:                   make(chan struct{}),
		}
		store := New(cl, db)

		readDone := make(chan []PermissionMetadataReadResult, 1)
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			readDone <- store.ReadSendPermissionMetadataBatchDirect(context.Background(), []PermissionMetadataRead{
				{Kind: PermissionMetadataReadChannel, ChannelID: "close@direct", ChannelType: 1},
			})
		}()
		<-cl.entered

		closeDone := make(chan struct{})
		go func() {
			store.CloseSendPermissionReads()
			close(closeDone)
		}()

		select {
		case res := <-readDone:
			require.Len(t, res, 1)
			require.Error(t, res[0].Err)
		case <-time.After(2 * time.Second):
			close(cl.release)
			t.Fatal("CloseSendPermissionReads did not cancel in-flight direct read")
		}
		select {
		case <-closeDone:
		case <-time.After(2 * time.Second):
			t.Fatal("CloseSendPermissionReads did not join finished direct read")
		}
		wg.Wait()

		after := store.ReadSendPermissionMetadataBatchDirect(context.Background(), []PermissionMetadataRead{
			{Kind: PermissionMetadataReadChannel, ChannelID: "after@close", ChannelType: 1},
		})
		require.Len(t, after, 1)
		require.ErrorIs(t, after[0].Err, context.Canceled)
	})
}
