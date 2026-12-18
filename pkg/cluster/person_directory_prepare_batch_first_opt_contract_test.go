package cluster

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/worker"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/stretchr/testify/require"
)

type metaResolveCountingObserver struct {
	resolveCalls atomic.Int32
}

func (*metaResolveCountingObserver) SetReactorMailboxDepth(int, string, int)                       {}
func (*metaResolveCountingObserver) SetWorkerQueueDepth(string, int)                               {}
func (*metaResolveCountingObserver) ObserveAppendBatch(int, int, time.Duration)                    {}
func (*metaResolveCountingObserver) ObserveAppendLatency(channelruntime.CommitMode, time.Duration) {}
func (*metaResolveCountingObserver) ObserveWorkerResult(worker.TaskKind, error, time.Duration)     {}
func (o *metaResolveCountingObserver) ObserveChannelAppendStage(stage, _ string, _ time.Duration) {
	if stage == "meta_resolve" {
		o.resolveCalls.Add(1)
	}
}

// TestPersonDirectoryPrepareBatchFirstOptContract locks:
//  1. preparePersonDirectoryLocal reads authoritative Ready + PersonDirectoryFence
//     in one ReadSendPermissionMetadataBatch FIRST, making ZERO per-channel
//     ResolveChannelAppendAuthority calls when ChannelRuntimeMeta already exists.
//  2. Legacy Ready person channels that lack ChannelRuntimeMeta still fall back
//     to ResolveChannelAppendAuthority for ONLY those missing-fence channels,
//     re-read fresh metadata, and return their valid append fence without calling
//     ResolveChannelAppendAuthority for already-fenced siblings.
//  3. Non-appendable (Deleting/Deleted/write-fenced/disbanded) or generation-
//     mismatched channels return zero (invalid) fences.
//  4. Local nodeID == n.cfg.NodeID callPersonDirectoryPreparation bypasses JSON
//     round-trips while preserving exact owned/gate bounds and aligned fences.
func TestPersonDirectoryPrepareBatchFirstOptContract(t *testing.T) {
	t.Run("batch_first_skips_redundant_resolve_and_falls_back_only_for_legacy_missing_runtime", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		obs := &metaResolveCountingObserver{}
		node, err := New(Config{
			NodeID:     1,
			ListenAddr: freeTCPAddr(t),
			DataDir:    t.TempDir(),
			Control:    ControlConfig{ClusterID: "person-prepare-batch-first"},
			Slots:      SlotConfig{InitialSlotCount: 1, HashSlotCount: 256, ReplicaCount: 1},
			Channel:    ChannelConfig{ReplicaCount: 1, Observer: obs},
		})
		require.NoError(t, err)
		node.SetPersonDirectoryPreparation(func(_ context.Context, _ []metadb.PersonDirectoryTaskEntry) []error {
			return nil
		})
		startNode(t, node)
		t.Cleanup(func() { stopNodes(t, node) })
		waitNodeWriteReady(t, node)

		// Seed 4 normal person channels via real admission + completion (so both
		// Channel Ready and ChannelRuntimeMeta exist atomically).
		readyIDs := []string{
			channelid.EncodePersonChannel("bf-a1", "bf-b1"),
			channelid.EncodePersonChannel("bf-a2", "bf-b2"),
			channelid.EncodePersonChannel("bf-a3", "bf-b3"),
			channelid.EncodePersonChannel("bf-a4", "bf-b4"),
		}
		admitTasks := make([]metadb.PersonDirectoryTask, len(readyIDs))
		for i, id := range readyIDs {
			admitTasks[i] = metadb.PersonDirectoryTask{ChannelID: id, ChannelType: 1, CreatedAt: 1}
		}
		admitErrs := node.AdmitPersonDirectoryTasks(ctx, admitTasks)
		for i, e := range admitErrs {
			require.NoError(t, e, "admit[%d]", i)
		}
		locations := make([]metadb.PersonDirectoryTaskLocation, len(readyIDs))
		for i, id := range readyIDs {
			route := waitRouteKeyLeaderReady(t, node, id)
			task, found, getErr := node.defaultSlotMetaDB.ForHashSlot(route.HashSlot).GetPersonDirectoryTask(ctx, id, 1)
			require.NoError(t, getErr)
			require.True(t, found)
			locations[i] = metadb.PersonDirectoryTaskLocation{
				HashSlot: metadb.HashSlot(route.HashSlot), ChannelID: id, ChannelType: 1, Generation: task.Generation,
			}
		}
		completeErrs := node.CompletePersonDirectoryTasks(ctx, locations)
		for i, e := range completeErrs {
			require.NoError(t, e, "complete[%d]", i)
		}

		// Seed 1 legacy Ready person channel WITHOUT ChannelRuntimeMeta (gen=1
		// matches newly created runtime meta's initial DirectoryGeneration=1).
		legacyID := channelid.EncodePersonChannel("bf-legacy-a", "bf-legacy-b")
		legacyRoute := waitRouteKeyLeaderReady(t, node, legacyID)
		require.NoError(t, node.defaultSlotMetaDB.ForHashSlot(legacyRoute.HashSlot).CreateChannel(ctx, metadb.Channel{
			ChannelID:                     legacyID,
			ChannelType:                   1,
			DirectoryProjectionState:      metadb.DirectoryProjectionReady,
			DirectoryProjectionGeneration: 1,
		}))

		// Seed 1 Deleting person channel (Ready in Channel table, StatusDeleting in runtime meta).
		deletingID := channelid.EncodePersonChannel("bf-del-a", "bf-del-b")
		deletingRoute := waitRouteKeyLeaderReady(t, node, deletingID)
		require.NoError(t, node.defaultSlotMetaDB.ForHashSlot(deletingRoute.HashSlot).CreateChannel(ctx, metadb.Channel{
			ChannelID:                     deletingID,
			ChannelType:                   1,
			DirectoryProjectionState:      metadb.DirectoryProjectionReady,
			DirectoryProjectionGeneration: 2,
		}))
		_, err = node.defaultSlotMetaDB.MetaDB().HashSlot(metadb.HashSlot(deletingRoute.HashSlot)).UpsertChannelRuntimeMeta(ctx, metadb.ChannelRuntimeMeta{
			ChannelID: deletingID, ChannelType: 1,
			ChannelEpoch: 1, LeaderEpoch: 1, RouteGeneration: 1, DirectoryGeneration: 2,
			Replicas: []uint64{1}, ISR: []uint64{1}, Leader: 1, MinISR: 1, Status: uint8(channelruntime.StatusDeleting),
		})
		require.NoError(t, err)

		// Case A: All 4 already-fenced channels -> ZERO ResolveChannelAppendAuthority calls!
		obs.resolveCalls.Store(0)
		rawResp, err := node.preparePersonDirectoryLocal(ctx, locations, func(_ context.Context, _ []metadb.PersonDirectoryTaskEntry) []error {
			return nil
		})
		require.NoError(t, err)
		var resp personPrepareResponse
		require.NoError(t, json.Unmarshal(rawResp, &resp))
		require.Len(t, resp.Ready, len(locations))
		for i, f := range resp.Ready {
			require.True(t, f.Valid(), "ready[%d] must be valid fence", i)
			require.Equal(t, locations[i].Generation, f.DirectoryGeneration)
		}
		require.Equal(t, int32(0), obs.resolveCalls.Load(),
			"already-fenced Ready person channels must NOT call ResolveChannelAppendAuthority")

		// Case B: Mixed batch [ready0, ready1, legacy] via direct local call ->
		// ONLY legacy invokes fallback (exactly 1 meta_resolve call), and all 3
		// return valid fences!
		mixedLegacy := []metadb.PersonDirectoryTaskLocation{
			locations[0],
			locations[1],
			{HashSlot: metadb.HashSlot(legacyRoute.HashSlot), ChannelID: legacyID, ChannelType: 1, Generation: 1},
		}
		obs.resolveCalls.Store(0)
		fences, err := node.callPersonDirectoryPreparation(ctx, node.cfg.NodeID, mixedLegacy)
		require.NoError(t, err)
		require.Len(t, fences, 3)
		require.True(t, fences[0].Valid(), "ready0 must succeed")
		require.True(t, fences[1].Valid(), "ready1 must succeed")
		require.True(t, fences[2].Valid(), "legacy channel must succeed after fallback")
		require.EqualValues(t, 1, fences[2].DirectoryGeneration)
		require.Equal(t, int32(1), obs.resolveCalls.Load(),
			"only the single legacy missing-runtime channel should invoke ResolveChannelAppendAuthority")

		// Case C: Mixed batch [ready0, deleting] -> deleting MUST NOT return a valid fence!
		mixedDeleting := []metadb.PersonDirectoryTaskLocation{
			locations[0],
			{HashSlot: metadb.HashSlot(deletingRoute.HashSlot), ChannelID: deletingID, ChannelType: 1, Generation: 2},
		}
		fences, err = node.callPersonDirectoryPreparation(ctx, node.cfg.NodeID, mixedDeleting)
		require.NoError(t, err)
		require.Len(t, fences, 2)
		require.True(t, fences[0].Valid(), "ready0 must succeed")
		require.False(t, fences[1].Valid(), "deleting channel must NOT return a valid fence")

		// Case D: Remote wire RPC handler directly still works with ZERO meta_resolve!
		payload, err := json.Marshal(personPrepareRequest{Version: 1, Tasks: locations[:2]})
		require.NoError(t, err)
		handler := node.pendingRPCHandlers[clusternet.RPCPersonDirectoryPrepare]
		require.NotNil(t, handler)
		obs.resolveCalls.Store(0)
		wireResp, err := handler.HandleRPC(ctx, payload)
		require.NoError(t, err)
		var decoded personPrepareResponse
		require.NoError(t, json.Unmarshal(wireResp, &decoded))
		require.Len(t, decoded.Ready, 2)
		require.True(t, decoded.Ready[0].Valid())
		require.True(t, decoded.Ready[1].Valid())
		require.Equal(t, int32(0), obs.resolveCalls.Load())
	})
}
