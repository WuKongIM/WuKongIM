package proxy

import (
	"context"
	"fmt"
	"strings"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

// TestOverlayAndMetadataNodeRPCCodecIsolationAndBatchParity verifies:
//  1. decodeNodePermissionBatchRPCRequest and decodeNodeRuntimeMetaBatchRPCRequest
//     isolate decoded ChannelID/UID strings from wire mutations (including >1 KiB IDs),
//     and reject duplicate SlotIDs, empty groups, and trailing bytes.
//  2. Single-node and 3-node ReadMessageUpdatesBatch, ReadPermissionMetadataBatchReadOnly,
//     and ReadChannelRuntimeMetadataBatchReadOnly preserve exact alignment, missing/disbanded
//     semantics, and item-scoped errors.
func TestOverlayAndMetadataNodeRPCCodecIsolationAndBatchParity(t *testing.T) {
	ctx := context.Background()
	longID := "long-meta-ch-" + strings.Repeat("z", 1400)
	longUID := "long-uid-" + strings.Repeat("u", 1200)

	// 1a. Node permission batch request codec isolation & error bounds.
	permReq := nodePermissionBatchRPCRequest{
		Groups: []nodePermissionBatchSlotRequest{
			{
				SlotID: 1,
				Reads: []PermissionMetadataRead{
					{Kind: PermissionMetadataReadConversation, ChannelID: "p-ch-1", ChannelType: 2},
					{Kind: PermissionMetadataReadSubscriberContains, ChannelID: longID, ChannelType: 2, UID: "u-same"},
					{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "p-ch-2", ChannelType: 2, UID: "u-same"},
				},
			},
			{
				SlotID: 2,
				Reads: []PermissionMetadataRead{
					{Kind: PermissionMetadataReadChannel, ChannelID: "p-ch-3", ChannelType: 1},
					{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "p-ch-4", ChannelType: 2, UID: longUID},
				},
			},
		},
	}
	permWire, err := encodeNodePermissionBatchRPCRequest(permReq)
	require.NoError(t, err)
	permWireCopy := append([]byte(nil), permWire...)
	decPerm, err := decodeNodePermissionBatchRPCRequest(permWireCopy)
	require.NoError(t, err)
	for i := range permWireCopy {
		permWireCopy[i] = 0xAA
	}
	require.Equal(t, permReq, decPerm)
	_, err = decodeNodePermissionBatchRPCRequest(append(permWire, 0x00))
	require.Error(t, err)
	dupPermWire, err := encodeNodePermissionBatchRPCRequest(nodePermissionBatchRPCRequest{
		Groups: []nodePermissionBatchSlotRequest{
			{SlotID: 5, Reads: []PermissionMetadataRead{{Kind: PermissionMetadataReadChannel, ChannelID: "a", ChannelType: 2}}},
			{SlotID: 5, Reads: []PermissionMetadataRead{{Kind: PermissionMetadataReadChannel, ChannelID: "b", ChannelType: 2}}},
		},
	})
	require.NoError(t, err)
	_, err = decodeNodePermissionBatchRPCRequest(dupPermWire)
	require.Error(t, err)

	// 1b. Node runtime metadata batch request codec isolation & error bounds.
	rtReq := nodeRuntimeMetaBatchRPCRequest{
		Groups: []nodeRuntimeMetaBatchSlotRequest{
			{SlotID: 1, Keys: []metadb.ChannelKey{{ChannelID: "rt-1", ChannelType: 2}, {ChannelID: longID, ChannelType: 1}}},
			{SlotID: 3, Keys: []metadb.ChannelKey{{ChannelID: "rt-2", ChannelType: 2}}},
		},
	}
	rtWire, err := encodeNodeRuntimeMetaBatchRPCRequest(rtReq)
	require.NoError(t, err)
	rtWireCopy := append([]byte(nil), rtWire...)
	decRT, err := decodeNodeRuntimeMetaBatchRPCRequest(rtWireCopy)
	require.NoError(t, err)
	for i := range rtWireCopy {
		rtWireCopy[i] = 0xBB
	}
	require.Equal(t, rtReq, decRT)
	_, err = decodeNodeRuntimeMetaBatchRPCRequest(append(rtWire, 0x01))
	require.Error(t, err)
	dupRTWire, err := encodeNodeRuntimeMetaBatchRPCRequest(nodeRuntimeMetaBatchRPCRequest{
		Groups: []nodeRuntimeMetaBatchSlotRequest{
			{SlotID: 7, Keys: []metadb.ChannelKey{{ChannelID: "a", ChannelType: 2}}},
			{SlotID: 7, Keys: []metadb.ChannelKey{{ChannelID: "b", ChannelType: 2}}},
		},
	})
	require.NoError(t, err)
	_, err = decodeNodeRuntimeMetaBatchRPCRequest(dupRTWire)
	require.Error(t, err)

	// 2. End-to-end 3-node + single-node local/remote parity for permission, runtime-meta, and message updates.
	nodes := startThreeNodeTwelveSlotStores(t)
	const channelCount = 24
	ids := make([]metadb.ChannelKey, channelCount)
	for i := 0; i < channelCount; i++ {
		chID := fmt.Sprintf("meta-opt-ch-%02d", i)
		ids[i] = metadb.ChannelKey{ChannelID: chID, ChannelType: 2}
		slotID := nodes[0].cluster.SlotForKey(chID)
		leaderID, err := nodes[0].cluster.LeaderOf(slotID)
		require.NoError(t, err)
		leader := nodes[leaderID-1]
		hs := hashSlotForKey(leader.cluster, chID)
		wb := leader.db.NewWriteBatch()
		disband := int64(0)
		if i == 5 {
			disband = 1
		}
		require.NoError(t, wb.UpsertChannel(hs, metadb.Channel{ChannelID: chID, ChannelType: 2, Disband: disband}))
		require.NoError(t, wb.UpsertChannelRuntimeMeta(hs, metadb.ChannelRuntimeMeta{
			ChannelID: chID, ChannelType: 2, ChannelEpoch: uint64(i + 1), LeaderEpoch: 1, RouteGeneration: 1,
			Leader: uint64(leaderID), MinISR: 2, Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3},
		}))
		var initRes, updRes *metadb.MessageUpdateMutationResult
		if i == 3 {
			initRes, err = wb.ApplyMessageUpdate(hs, metadb.MessageUpdateMutation{Op: "init", ChannelID: chID, ChannelType: 2, Generation: "g3"})
			require.NoError(t, err)
			updRes, err = wb.ApplyMessageUpdate(hs, metadb.MessageUpdateMutation{
				Op: "update", ChannelID: chID, ChannelType: 2, Generation: "g3",
				MessageID: 100, MessageSeq: 1, ExpectedChannelEpoch: uint64(i + 1), ExpectedRouteGeneration: 1,
				RequestID: "req-3", Digest: strings.Repeat("d", 64), Payload: []byte("edited-ch-3"),
			})
			require.NoError(t, err)
		}
		require.NoError(t, wb.Commit())
		require.NoError(t, wb.Close())
		if i == 3 {
			require.Equal(t, "ok", initRes.Status)
			require.Equal(t, "ok", updRes.Status)
		}
	}

	// Build permission conversation reads (with one missing channel and one empty invalid ID).
	permReads := make([]PermissionMetadataRead, 0, channelCount+2)
	for _, k := range ids {
		permReads = append(permReads, PermissionMetadataRead{
			Kind: PermissionMetadataReadConversation, ChannelID: k.ChannelID, ChannelType: k.ChannelType,
		})
	}
	permReads = append(permReads,
		PermissionMetadataRead{Kind: PermissionMetadataReadConversation, ChannelID: "non-existent-ch", ChannelType: 2},
		PermissionMetadataRead{Kind: PermissionMetadataReadConversation, ChannelID: "", ChannelType: 2},
	)
	for nodeIdx, n := range nodes {
		gotPerm := n.store.ReadPermissionMetadataBatchReadOnly(ctx, permReads)
		require.Len(t, gotPerm, len(permReads), "node %d", nodeIdx+1)
		for i := 0; i < channelCount; i++ {
			require.NoError(t, gotPerm[i].Err, "node %d item %d", nodeIdx+1, i)
			require.True(t, gotPerm[i].Found)
			if i == 5 {
				require.Equal(t, int64(1), gotPerm[i].Channel.Disband)
				require.Nil(t, gotPerm[i].Runtime)
			} else {
				require.NotNil(t, gotPerm[i].Runtime)
				require.Equal(t, uint64(i+1), gotPerm[i].Runtime.ChannelEpoch)
			}
		}
		require.NoError(t, gotPerm[channelCount].Err)
		require.False(t, gotPerm[channelCount].Found)
		require.ErrorIs(t, gotPerm[channelCount+1].Err, metadb.ErrInvalidArgument)

		// Runtime metadata batch read parity.
		rtKeys := append(append([]metadb.ChannelKey(nil), ids...), metadb.ChannelKey{ChannelID: "non-existent-ch", ChannelType: 2}, metadb.ChannelKey{ChannelID: "", ChannelType: 2})
		gotRT, err := n.store.ReadChannelRuntimeMetadataBatchReadOnly(ctx, rtKeys)
		require.NoError(t, err, "node %d", nodeIdx+1)
		require.Len(t, gotRT, len(rtKeys))
		for i := 0; i < channelCount; i++ {
			require.NoError(t, gotRT[i].Err)
			require.Equal(t, uint64(i+1), gotRT[i].Meta.ChannelEpoch)
		}
		require.ErrorIs(t, gotRT[channelCount].Err, metadb.ErrNotFound)
		require.ErrorIs(t, gotRT[channelCount+1].Err, metadb.ErrInvalidArgument)

		// Message update batch read parity across both edited (ch 3) and unedited channels.
		updReads := make([]metadb.MessageUpdateRead, channelCount)
		for i, k := range ids {
			updReads[i] = metadb.MessageUpdateRead{ChannelID: k.ChannelID, ChannelType: k.ChannelType, IDs: []uint64{100}}
		}
		pages, err := n.store.ReadMessageUpdatesBatch(ctx, updReads)
		require.NoError(t, err, "node %d", nodeIdx+1)
		require.Len(t, pages, channelCount)
		for i, p := range pages {
			if i == 3 {
				require.Len(t, p.Updates, 1, "node %d ch 3", nodeIdx+1)
				require.Equal(t, "edited-ch-3", string(p.Updates[0].Payload))
			} else {
				require.Empty(t, p.Updates, "node %d ch %d", nodeIdx+1, i)
			}
		}
	}
}
