package proxy

import (
	"context"
	"fmt"
	"strings"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

func TestMembershipBatchAndRPCRoundTripEdgeCases(t *testing.T) {
	ctx := context.Background()
	nodes := startThreeNodeTwelveSlotStores(t)
	uid := "batch-member-user"
	longChID := "long-membership-ch-" + strings.Repeat("m", 280)

	// Seed memberships on the authoritative UID Slot leader.
	uidSlot := nodes[0].cluster.SlotForKey(uid)
	leaderID, err := nodes[0].cluster.LeaderOf(uidSlot)
	require.NoError(t, err)
	leaderNode := nodes[leaderID-1]
	hs := metadb.HashSlot(hashSlotForKey(leaderNode.cluster, uid))
	shard := leaderNode.db.MetaDB().HashSlot(hs)

	seeded := []metadb.UserChannelMembership{
		{UID: uid, ChannelID: "ch-a", ChannelType: 2, JoinSeq: 2, ReadSeq: 1, ActivatedAt: 100, SourceVersion: 1, UpdatedAt: 100},
		{UID: uid, ChannelID: longChID, ChannelType: 2, JoinSeq: 5, ReadSeq: 4, DeletedToSeq: 2, ConversationHiddenThroughSeq: 3, ActivatedAt: 200, SourceVersion: 2, UpdatedAt: 200},
		{UID: uid, ChannelID: "ch-tomb", ChannelType: 1, JoinSeq: 1, Tombstone: true, TombstoneAt: 300, SourceVersion: 3, UpdatedAt: 300},
	}
	for _, row := range seeded {
		require.NoError(t, shard.UpsertUserChannelMembership(ctx, row))
	}

	keys := []metadb.ChannelKey{
		{ChannelID: "ch-a", ChannelType: 2},
		{ChannelID: "ch-missing", ChannelType: 2},
		{ChannelID: longChID, ChannelType: 2},
		{ChannelID: "ch-a", ChannelType: 2}, // duplicate key must appear once
		{ChannelID: "ch-tomb", ChannelType: 1},
	}

	// Verify both local leader read and remote follower forwarded RPC read produce identical rows.
	for nodeIdx, n := range nodes {
		rows, err := n.store.GetUserChannelMemberships(ctx, uid, keys)
		require.NoError(t, err, "node %d", nodeIdx+1)
		require.Len(t, rows, 3, "node %d", nodeIdx+1)
		byKey := make(map[metadb.ChannelKey]metadb.UserChannelMembership, len(rows))
		for _, r := range rows {
			byKey[metadb.ChannelKey{ChannelID: r.ChannelID, ChannelType: r.ChannelType}] = r
		}
		for _, want := range seeded {
			got, ok := byKey[metadb.ChannelKey{ChannelID: want.ChannelID, ChannelType: want.ChannelType}]
			require.True(t, ok, "node %d missing %s", nodeIdx+1, want.ChannelID)
			require.Equal(t, want, got, "node %d mismatch %s", nodeIdx+1, want.ChannelID)
		}
	}

	// Verify membership RPC decode isolates strings from wire buffer mutations.
	req := membershipRPCRequest{Op: membershipRPCGetBatch, SlotID: uint64(uidSlot), UID: uid, Keys: keys}
	reqWire, err := encodeMembershipRPCRequest(req)
	require.NoError(t, err)
	reqWireCopy := append([]byte(nil), reqWire...)
	decReq, err := decodeMembershipRPCRequest(reqWireCopy)
	require.NoError(t, err)
	for i := range reqWireCopy {
		reqWireCopy[i] = 0xCC
	}
	require.Equal(t, req.UID, decReq.UID)
	require.Equal(t, req.Keys, decReq.Keys)

	resp := membershipRPCResponse{Status: rpcStatusOK, Memberships: seeded}
	respWire, err := encodeMembershipRPCResponse(resp)
	require.NoError(t, err)
	respWireCopy := append([]byte(nil), respWire...)
	decResp, err := decodeMembershipRPCResponseWithHint(respWireCopy, uid)
	require.NoError(t, err)
	for i := range respWireCopy {
		respWireCopy[i] = 0xDD
	}
	require.Equal(t, seeded, decResp.Memberships)
}

func TestNodeMessageUpdateRequestCodecIsolationAndSingleNodeReadParity(t *testing.T) {
	longCh := "long-upd-ch-" + strings.Repeat("u", 260)
	req := nodeMessageUpdateRPCRequest{
		Groups: []nodeMessageUpdateSlotRequest{
			{
				SlotID: 1,
				Reads: []metadb.MessageUpdateRead{
					{ChannelID: "u-ch-1", ChannelType: 2, IDs: []uint64{101, 102}},
					{ChannelID: longCh, ChannelType: 1, IDs: []uint64{201, 202, 203}, IncludePending: true},
				},
			},
			{
				SlotID: 2,
				Reads: []metadb.MessageUpdateRead{
					{ChannelID: "u-ch-3", ChannelType: 2, IDs: []uint64{301}},
					{ChannelID: "u-ch-4", ChannelType: 2, After: 5, Through: 10, Limit: 20},
				},
			},
		},
	}
	wire, err := encodeNodeMessageUpdateRPCRequest(req)
	require.NoError(t, err)
	wireCopy := append([]byte(nil), wire...)
	decoded, err := decodeNodeMessageUpdateRPCRequest(wireCopy)
	require.NoError(t, err)
	for i := range wireCopy {
		wireCopy[i] = 0xEE
	}
	require.Equal(t, req, decoded)

	// Prove 3-index ID slice isolation across reads in the same request.
	decoded.Groups[0].Reads[0].IDs = append(decoded.Groups[0].Reads[0].IDs, 999999)
	require.Equal(t, []uint64{201, 202, 203}, decoded.Groups[0].Reads[1].IDs)

	// Trailing bytes must still fail.
	_, err = decodeNodeMessageUpdateRPCRequest(append(wire, 0x00))
	require.ErrorIs(t, err, metadb.ErrInvalidArgument)

	// Single-node / single-task local ReadMessageUpdatesBatch parity (len(tasks)==1 path).
	nodes := startThreeNodeTwelveSlotStores(t)
	localReads := make([]metadb.MessageUpdateRead, 0, 8)
	for i := 0; i < 64 && len(localReads) < 8; i++ {
		chID := fmt.Sprintf("single-task-ch-%d", i)
		slot := nodes[0].cluster.SlotForKey(chID)
		leader, lErr := nodes[0].cluster.LeaderOf(slot)
		require.NoError(t, lErr)
		if leader == 1 {
			localReads = append(localReads, metadb.MessageUpdateRead{ChannelID: chID, ChannelType: 2, IDs: []uint64{uint64(i + 1)}})
		}
	}
	require.NotEmpty(t, localReads)
	pages, err := nodes[0].store.ReadMessageUpdatesBatch(context.Background(), localReads)
	require.NoError(t, err)
	require.Len(t, pages, len(localReads))
	for _, p := range pages {
		require.Empty(t, p.Updates)
	}
}
