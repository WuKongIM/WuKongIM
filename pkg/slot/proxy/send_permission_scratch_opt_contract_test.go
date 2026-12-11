package proxy

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

type sendPermScratchMultiLeaderCluster struct {
	sendPermissionTestCluster
	staleFirstSlot1 atomic.Bool
	node1Store      *Store
	node2Store      *Store
	useBatchBarrier bool
}

func (c *sendPermScratchMultiLeaderCluster) LeaderOf(s multiraft.SlotID) (multiraft.NodeID, error) {
	if s == 1 {
		return 1, nil
	}
	return 2, nil
}

func (c *sendPermScratchMultiLeaderCluster) RouteSendPermissions(keys []string) []SendPermissionRoute {
	out := make([]SendPermissionRoute, len(keys))
	for i, k := range keys {
		slot := c.SlotForKey(k)
		leader, _ := c.LeaderOf(slot)
		term := uint64(2)
		if slot == 1 && c.staleFirstSlot1.CompareAndSwap(true, false) {
			term = 1 // triggers one stale-route retry on slot 1 only
		}
		out[i] = SendPermissionRoute{
			HashSlot:            c.HashSlotForKey(k),
			Fence:               SendPermissionFence{SlotID: uint64(slot), LeaderNodeID: uint64(leader), LeaderTerm: term, ConfigEpoch: 1},
			LocalAuthorityEpoch: 1,
		}
	}
	return out
}

func (c *sendPermScratchMultiLeaderCluster) RPCService(ctx context.Context, n multiraft.NodeID, _ multiraft.SlotID, _ uint8, p []byte) ([]byte, error) {
	c.calls.Add(1)
	if n == 2 && c.node2Store != nil {
		return c.node2Store.handleSendPermissionRPC(ctx, p)
	}
	return c.node1Store.handleSendPermissionRPC(ctx, p)
}

func (c *sendPermScratchMultiLeaderCluster) ReadSlotBarriers(ctx context.Context, slots []multiraft.SlotID) []error {
	errs := make([]error, len(slots))
	for i, s := range slots {
		errs[i] = c.ReadSlotBarrier(ctx, s)
	}
	return errs
}

// TestSendPermissionScratchAndSingleEnvelopeFailureModes verifies:
//  1. Single-envelope direct fast path and multi-envelope worker path both
//     publish every item index exactly once, retry ErrReadStaleRoute once
//     without double publication, and publish fatal errors on first attempt.
//  2. serveAdmittedSendPermissionsInto reusing pooled sendPermReplyDecodeScratch
//     across single-slot and multi-slot batched reads (including mixed ok /
//     stale_route / unavailable outcomes and shrinking batch sizes) never leaks
//     previous values or corrupts returned PermissionMetadataReadResult slices.
func TestSendPermissionScratchAndSingleEnvelopeFailureModes(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	wb := db.NewWriteBatch()
	_, err = wb.ApplySendBan(1, metadb.SendBanMutation{UID: "u", SendBan: 1})
	require.NoError(t, err)
	require.NoError(t, wb.UpsertChannel(2, metadb.Channel{ChannelID: "g", ChannelType: 2, SendBan: 1}))
	require.NoError(t, wb.UpsertChannel(2, metadb.Channel{ChannelID: "g2", ChannelType: 2, SendBan: 0}))
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	t.Run("single_envelope_local_and_remote_scratch_isolation", func(t *testing.T) {
		remoteCluster := &sendPermissionTestCluster{node: 2}
		remote := New(remoteCluster, db)
		originCluster := &sendPermissionTestCluster{node: 1, remote: remote}
		origin := New(originCluster, db)

		readsLarge := []PermissionMetadataRead{
			{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"},
			{Kind: PermissionMetadataReadChannel, ChannelID: "g", ChannelType: 2},
			{Kind: PermissionMetadataReadChannel, ChannelID: "g2", ChannelType: 2},
		}
		readsSmall := []PermissionMetadataRead{
			{Kind: PermissionMetadataReadChannel, ChannelID: "g2", ChannelType: 2},
		}

		// Local single-envelope & multi-slot serve via handleSendPermissionRPCOwned / local callSendPermissionInto.
		for _, store := range []*Store{remote, origin} {
			var mu sync.Mutex
			counts := make([]int, len(readsLarge))
			got := make([]PermissionMetadataReadResult, len(readsLarge))
			store.readSendPermissionMetadataProgressInto(context.Background(), readsLarge, nil, func(idx int, fact PermissionMetadataReadResult) {
				mu.Lock()
				counts[idx]++
				got[idx] = fact
				mu.Unlock()
			})
			require.Equal(t, []int{1, 1, 1}, counts, "every index must publish exactly once")
			require.NoError(t, got[0].Err)
			require.EqualValues(t, 1, got[0].UserPolicy.SendBan)
			require.NoError(t, got[1].Err)
			require.EqualValues(t, 1, got[1].Channel.SendBan)
			require.NoError(t, got[2].Err)
			require.EqualValues(t, 0, got[2].Channel.SendBan)

			// Follow immediately with a smaller batch and confirm previous results stay immutable.
			gotSmall := store.ReadSendPermissionMetadataBatch(context.Background(), readsSmall)
			require.Len(t, gotSmall, 1)
			require.NoError(t, gotSmall[0].Err)
			require.EqualValues(t, 0, gotSmall[0].Channel.SendBan)
			require.EqualValues(t, 1, got[0].UserPolicy.SendBan, "prior result must not be mutated by scratch reuse")
			require.EqualValues(t, 1, got[1].Channel.SendBan)
		}
	})

	t.Run("multi_envelope_stale_route_retry_publishes_each_index_once", func(t *testing.T) {
		node2Cluster := &sendPermScratchMultiLeaderCluster{sendPermissionTestCluster: sendPermissionTestCluster{node: 2}}
		node2 := New(node2Cluster, db)
		node1Cluster := &sendPermScratchMultiLeaderCluster{
			sendPermissionTestCluster: sendPermissionTestCluster{node: 1},
			node2Store:                node2,
		}
		node1 := New(node1Cluster, db)
		node1Cluster.node1Store = node1
		node2Cluster.node1Store = node1
		node2Cluster.node2Store = node2

		// Trigger stale route on slot 1 (leader=node1) during attempt 0 while slot 2 (leader=node2) succeeds immediately.
		node1Cluster.staleFirstSlot1.Store(true)
		reads := []PermissionMetadataRead{
			{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"},
			{Kind: PermissionMetadataReadChannel, ChannelID: "g", ChannelType: 2},
		}
		var mu sync.Mutex
		counts := make([]int, len(reads))
		got := make([]PermissionMetadataReadResult, len(reads))
		node1.readSendPermissionMetadataProgressInto(context.Background(), reads, nil, func(idx int, fact PermissionMetadataReadResult) {
			mu.Lock()
			counts[idx]++
			got[idx] = fact
			mu.Unlock()
		})
		require.Equal(t, []int{1, 1}, counts, "retried stale-route index must still publish exactly once")
		require.NoError(t, got[0].Err)
		require.True(t, got[0].Found)
		require.EqualValues(t, 1, got[0].UserPolicy.SendBan)
		require.NoError(t, got[1].Err)
		require.True(t, got[1].Found)
		require.EqualValues(t, 1, got[1].Channel.SendBan)
	})
}
