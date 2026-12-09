package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

type countingNodeBatchCluster struct {
	*proxyTestCluster
	mu    sync.Mutex
	calls map[rpcCallKey]int
}

type rpcCallKey struct {
	nodeID    multiraft.NodeID
	serviceID uint8
}

func (c *countingNodeBatchCluster) RPCService(ctx context.Context, nodeID multiraft.NodeID, slotID multiraft.SlotID, serviceID uint8, payload []byte) ([]byte, error) {
	c.mu.Lock()
	if c.calls == nil {
		c.calls = make(map[rpcCallKey]int)
	}
	c.calls[rpcCallKey{nodeID: nodeID, serviceID: serviceID}]++
	c.mu.Unlock()
	return c.proxyTestCluster.RPCService(ctx, nodeID, slotID, serviceID, payload)
}

func (c *countingNodeBatchCluster) resetCalls() {
	c.mu.Lock()
	c.calls = make(map[rpcCallKey]int)
	c.mu.Unlock()
}

func (c *countingNodeBatchCluster) count(nodeID multiraft.NodeID, serviceID uint8) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls[rpcCallKey{nodeID: nodeID, serviceID: serviceID}]
}

func (c *countingNodeBatchCluster) totalCalls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := 0
	for _, n := range c.calls {
		total += n
	}
	return total
}

// startThreeNodeTwelveSlotStores mirrors the 3-node 12-physical-slot / 256-hash-slot
// topology used by conversation QPS verification (4 physical Slots per Leader Node).
func startThreeNodeTwelveSlotStores(t testing.TB) []*testStoreNode {
	t.Helper()

	layout := newProxyTestLayout(12, 256)
	leaders := make(map[multiraft.SlotID]multiraft.NodeID, 12)
	peers := make(map[multiraft.SlotID][]multiraft.NodeID, 12)
	for slot := uint64(1); slot <= 12; slot++ {
		slotID := multiraft.SlotID(slot)
		leader := multiraft.NodeID(((slot - 1) % 3) + 1)
		leaders[slotID] = leader
		peers[slotID] = []multiraft.NodeID{1, 2, 3}
	}
	registry := make(map[multiraft.NodeID]*proxyTestCluster, 3)
	out := make([]*testStoreNode, 3)
	for i := range 3 {
		dir := filepath.Join(t.TempDir(), fmt.Sprintf("n%d", i+1))
		db := openTestDBAt(t, filepath.Join(dir, "biz"))
		nodeID := multiraft.NodeID(i + 1)
		cluster := newProxyTestCluster(t, db, nodeID, layout, leaders, peers, registry)
		registry[nodeID] = cluster
		out[i] = &testStoreNode{
			cluster: cluster,
			store:   newProxyTestStore(cluster, db),
			db:      db,
			nodeID:  nodeID,
		}
	}
	return out
}

func TestReadMessageUpdatesBatchCoalescesSameLeaderSlotsIntoOneBinaryRPC(t *testing.T) {
	ctx := context.Background()
	nodes := startThreeNodeTwelveSlotStores(t)
	counter := &countingNodeBatchCluster{proxyTestCluster: nodes[0].cluster}
	nodes[0].store.cluster = counter

	reads := make([]metadb.MessageUpdateRead, 0, 24)
	expectedPayload := make([]string, 0, 24)
	for slot := uint64(1); slot <= 12; slot++ {
		editedID := findChannelIDForSlot(t, nodes[0].cluster, slot, fmt.Sprintf("edited-s%d", slot))
		uneditedID := findChannelIDForSlot(t, nodes[0].cluster, slot, fmt.Sprintf("plain-s%d", slot))
		leaderNode := int(((slot - 1) % 3))

		require.NoError(t, nodes[0].store.UpsertChannel(ctx, metadb.Channel{ChannelID: editedID, ChannelType: 2}))
		require.NoError(t, nodes[0].store.UpsertChannelRuntimeMeta(ctx, metadb.ChannelRuntimeMeta{
			ChannelID: editedID, ChannelType: 2, ChannelEpoch: 1, LeaderEpoch: 1,
			Leader: uint64(leaderNode + 1), MinISR: 1, Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3},
		}))
		out, err := nodes[0].store.ApplyMessageUpdate(ctx, metadb.MessageUpdateMutation{
			Op: "init", ChannelID: editedID, ChannelType: 2, Generation: "g1",
		})
		require.NoError(t, err)
		require.Equal(t, "ok", out.Status)
		body := fmt.Sprintf("updated-slot-%d", slot)
		out, err = nodes[0].store.ApplyMessageUpdate(ctx, metadb.MessageUpdateMutation{
			Op: "update", ChannelID: editedID, ChannelType: 2, Generation: "g1",
			MessageID: 100 + slot, MessageSeq: 1, ExpectedChannelEpoch: 1, ExpectedRouteGeneration: 1,
			RequestID: fmt.Sprintf("req-%d", slot), Digest: strings.Repeat("a", 64),
			Payload: []byte(body), UpdatedAtMS: int64(1000 + slot),
		})
		require.NoError(t, err)
		require.Equal(t, "ok", out.Status)

		reads = append(reads,
			metadb.MessageUpdateRead{ChannelID: editedID, ChannelType: 2, IDs: []uint64{100 + slot}},
			metadb.MessageUpdateRead{ChannelID: uneditedID, ChannelType: 2, IDs: []uint64{200 + slot}},
		)
		expectedPayload = append(expectedPayload, body, "")
	}

	counter.resetCalls()
	pages, err := nodes[0].store.ReadMessageUpdatesBatch(ctx, reads)
	require.NoError(t, err)
	require.Len(t, pages, len(reads))
	// 4 remote Slots on Node 2 -> 1 RPC, 4 remote Slots on Node 3 -> 1 RPC, 4 local Slots -> 0 RPCs.
	require.Equal(t, 2, counter.totalCalls(), "must coalesce all remote Slots per Leader Node")
	require.Equal(t, 1, counter.count(2, nodeMessageUpdateRPCServiceID))
	require.Equal(t, 1, counter.count(3, nodeMessageUpdateRPCServiceID))
	require.Equal(t, 0, counter.count(1, nodeMessageUpdateRPCServiceID))
	require.Equal(t, 0, counter.count(2, messageUpdateRPCServiceID))
	require.Equal(t, 0, counter.count(3, messageUpdateRPCServiceID))

	for i, want := range expectedPayload {
		if want == "" {
			require.Empty(t, pages[i].Updates, "unedited index %d", i)
		} else {
			require.Len(t, pages[i].Updates, 1, "edited index %d", i)
			require.Equal(t, want, string(pages[i].Updates[0].Payload))
		}
	}
}

func TestReadPermissionMetadataBatchCoalescesSameLeaderSlotsIntoOneRPC(t *testing.T) {
	ctx := context.Background()
	nodes := startThreeNodeTwelveSlotStores(t)
	counter := &countingNodeBatchCluster{proxyTestCluster: nodes[0].cluster}
	nodes[0].store.cluster = counter

	reads := make([]PermissionMetadataRead, 0, 24)
	for slot := uint64(1); slot <= 12; slot++ {
		chID := findChannelIDForSlot(t, nodes[0].cluster, slot, fmt.Sprintf("perm-s%d", slot))
		leaderIdx := int((slot - 1) % 3)
		shard := nodes[leaderIdx].db.ForHashSlot(mustHashSlotForKey(t, nodes[leaderIdx].cluster, chID))
		require.NoError(t, shard.UpsertChannel(ctx, metadb.Channel{ChannelID: chID, ChannelType: 2, Ban: int64(slot % 2)}))
		require.NoError(t, shard.UpsertChannelRuntimeMeta(ctx, metadb.ChannelRuntimeMeta{
			ChannelID: chID, ChannelType: 2, Leader: uint64(leaderIdx + 1),
			ChannelEpoch: slot, LeaderEpoch: slot + 1, RouteGeneration: slot + 2,
			Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, MinISR: 2, Status: 2,
			RetentionThroughSeq: slot * 10,
		}))
		require.NoError(t, shard.AddSubscribers(ctx, chID, 2, []string{"u-member"}))

		reads = append(reads,
			PermissionMetadataRead{Kind: PermissionMetadataReadConversation, ChannelID: chID, ChannelType: 2},
			PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: chID, ChannelType: 2, UID: "u-member"},
		)
	}

	counter.resetCalls()
	results := nodes[0].store.ReadPermissionMetadataBatch(ctx, reads)
	require.Len(t, results, len(reads))
	require.Equal(t, 2, counter.totalCalls(), "must coalesce 8 remote Slots across 2 Leader Nodes into 2 RPCs")
	require.Equal(t, 1, counter.count(2, nodePermissionBatchRPCServiceID))
	require.Equal(t, 1, counter.count(3, nodePermissionBatchRPCServiceID))
	require.Equal(t, 0, counter.count(1, nodePermissionBatchRPCServiceID))

	for slot := uint64(1); slot <= 12; slot++ {
		convRes := results[(slot-1)*2]
		subRes := results[(slot-1)*2+1]
		require.NoError(t, convRes.Err)
		require.True(t, convRes.Found)
		require.Equal(t, int64(slot%2), convRes.Channel.Ban)
		require.NotNil(t, convRes.Runtime)
		require.Equal(t, slot, convRes.Runtime.ChannelEpoch)
		require.Equal(t, slot+2, convRes.Runtime.RouteGeneration)
		require.NoError(t, subRes.Err)
		require.True(t, subRes.Value)
	}
}

func TestReadChannelRuntimeMetadataBatchCoalescesSameLeaderSlotsIntoOneRPC(t *testing.T) {
	ctx := context.Background()
	nodes := startThreeNodeTwelveSlotStores(t)
	counter := &countingNodeBatchCluster{proxyTestCluster: nodes[0].cluster}
	nodes[0].store.cluster = counter

	keys := make([]metadb.ChannelKey, 0, 25)
	for slot := uint64(1); slot <= 12; slot++ {
		presentID := findChannelIDForSlot(t, nodes[0].cluster, slot, fmt.Sprintf("rt-s%d", slot))
		missingID := findChannelIDForSlot(t, nodes[0].cluster, slot, fmt.Sprintf("rt-miss-s%d", slot))
		leaderIdx := int((slot - 1) % 3)
		shard := nodes[leaderIdx].db.ForHashSlot(mustHashSlotForKey(t, nodes[leaderIdx].cluster, presentID))
		require.NoError(t, shard.UpsertChannelRuntimeMeta(ctx, metadb.ChannelRuntimeMeta{
			ChannelID: presentID, ChannelType: 2, Leader: uint64(leaderIdx + 1),
			ChannelEpoch: slot * 3, LeaderEpoch: slot * 5, RouteGeneration: slot * 7,
			Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, MinISR: 2, Status: 2,
		}))
		keys = append(keys,
			metadb.ChannelKey{ChannelID: presentID, ChannelType: 2},
			metadb.ChannelKey{ChannelID: missingID, ChannelType: 2},
		)
	}
	keys = append(keys, metadb.ChannelKey{ChannelID: "", ChannelType: 2})

	counter.resetCalls()
	results, err := nodes[0].store.ReadChannelRuntimeMetadataBatch(ctx, keys)
	require.NoError(t, err)
	require.Len(t, results, len(keys))
	require.Equal(t, 2, counter.totalCalls(), "must coalesce 8 remote Slots across 2 Leader Nodes into 2 RPCs")
	require.Equal(t, 1, counter.count(2, nodeRuntimeMetaBatchRPCServiceID))
	require.Equal(t, 1, counter.count(3, nodeRuntimeMetaBatchRPCServiceID))
	require.Equal(t, 0, counter.count(1, nodeRuntimeMetaBatchRPCServiceID))

	for slot := uint64(1); slot <= 12; slot++ {
		present := results[(slot-1)*2]
		missing := results[(slot-1)*2+1]
		require.NoError(t, present.Err)
		require.Equal(t, slot*3, present.Meta.ChannelEpoch)
		require.Equal(t, slot*7, present.Meta.RouteGeneration)
		require.ErrorIs(t, missing.Err, metadb.ErrNotFound)
	}
	require.ErrorIs(t, results[len(results)-1].Err, metadb.ErrInvalidArgument)
}

func TestNodeBatchedRPCsFallBackToLegacyPerSlotWhenPeerLacksService(t *testing.T) {
	ctx := context.Background()
	nodes := startThreeNodeTwelveSlotStores(t)
	counter := &countingNodeBatchCluster{proxyTestCluster: nodes[0].cluster}
	nodes[0].store.cluster = counter

	// Simulate rolling upgrade: Node 2 runs older binary without node-batched services,
	// while Node 1 and Node 3 have the new services registered.
	delete(nodes[1].cluster.handlers, nodeMessageUpdateRPCServiceID)
	delete(nodes[1].cluster.handlers, nodePermissionBatchRPCServiceID)
	delete(nodes[1].cluster.handlers, nodeRuntimeMetaBatchRPCServiceID)

	msgReads := make([]metadb.MessageUpdateRead, 0, 12)
	permReads := make([]PermissionMetadataRead, 0, 12)
	rtKeys := make([]metadb.ChannelKey, 0, 12)
	for slot := uint64(1); slot <= 12; slot++ {
		chID := findChannelIDForSlot(t, nodes[0].cluster, slot, fmt.Sprintf("compat-s%d", slot))
		leaderIdx := int((slot - 1) % 3)
		shard := nodes[leaderIdx].db.ForHashSlot(mustHashSlotForKey(t, nodes[leaderIdx].cluster, chID))
		require.NoError(t, shard.UpsertChannel(ctx, metadb.Channel{ChannelID: chID, ChannelType: 2}))
		require.NoError(t, shard.UpsertChannelRuntimeMeta(ctx, metadb.ChannelRuntimeMeta{
			ChannelID: chID, ChannelType: 2, Leader: uint64(leaderIdx + 1),
			ChannelEpoch: slot, LeaderEpoch: 1, RouteGeneration: 1,
			Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, MinISR: 1, Status: 2,
		}))
		msgReads = append(msgReads, metadb.MessageUpdateRead{ChannelID: chID, ChannelType: 2, IDs: []uint64{1}})
		permReads = append(permReads, PermissionMetadataRead{Kind: PermissionMetadataReadConversation, ChannelID: chID, ChannelType: 2})
		rtKeys = append(rtKeys, metadb.ChannelKey{ChannelID: chID, ChannelType: 2})
	}

	// 1. Message updates: Node 3 uses 1 node RPC; Node 2 falls back cleanly to 4 legacy per-Slot RPCs.
	counter.resetCalls()
	pages, err := nodes[0].store.ReadMessageUpdatesBatch(ctx, msgReads)
	require.NoError(t, err)
	require.Len(t, pages, 12)
	require.Equal(t, 1, counter.count(3, nodeMessageUpdateRPCServiceID))
	require.Equal(t, 1, counter.count(2, nodeMessageUpdateRPCServiceID))
	require.Equal(t, 4, counter.count(2, messageUpdateRPCServiceID))

	// 2. Permission batch: Node 3 uses 1 node RPC; Node 2 falls back cleanly to 4 legacy per-Slot RPCs.
	counter.resetCalls()
	permRes := nodes[0].store.ReadPermissionMetadataBatch(ctx, permReads)
	require.Len(t, permRes, 12)
	for i, r := range permRes {
		require.NoError(t, r.Err, "slot index %d", i)
		require.True(t, r.Found)
		require.NotNil(t, r.Runtime)
	}
	require.Equal(t, 1, counter.count(3, nodePermissionBatchRPCServiceID))
	require.Equal(t, 1, counter.count(2, nodePermissionBatchRPCServiceID))
	require.Equal(t, 4, counter.count(2, permissionBatchRPCServiceID))

	// 3. Runtime metadata batch: Node 3 uses 1 node RPC; Node 2 falls back cleanly to 4 legacy per-Slot RPCs.
	counter.resetCalls()
	rtRes, err := nodes[0].store.ReadChannelRuntimeMetadataBatch(ctx, rtKeys)
	require.NoError(t, err)
	require.Len(t, rtRes, 12)
	for i, r := range rtRes {
		require.NoError(t, r.Err, "slot index %d", i)
		require.Equal(t, uint64(i+1), r.Meta.ChannelEpoch)
	}
	require.Equal(t, 1, counter.count(3, nodeRuntimeMetaBatchRPCServiceID))
	require.Equal(t, 1, counter.count(2, nodeRuntimeMetaBatchRPCServiceID))
	require.Equal(t, 4, counter.count(2, runtimeMetaRPCServiceID))
}

func TestNodeBatchedRPCsPartialNotLeaderReroutesOnlyMovedSlot(t *testing.T) {
	ctx := context.Background()
	nodes := startThreeNodeTwelveSlotStores(t)
	counter := &countingNodeBatchCluster{proxyTestCluster: nodes[0].cluster}
	nodes[0].store.cluster = counter

	// Slot 5 actually moved to Node 3 on Nodes 2 & 3, while Node 1 still has stale
	// routing believing Node 2 leads Slots 2, 5, 8, 11.
	nodes[1].cluster.mu.Lock()
	nodes[1].cluster.leaders[5] = 3
	nodes[1].cluster.mu.Unlock()
	nodes[2].cluster.mu.Lock()
	nodes[2].cluster.leaders[5] = 3
	nodes[2].cluster.mu.Unlock()

	msgReads := make([]metadb.MessageUpdateRead, 0, 4)
	permReads := make([]PermissionMetadataRead, 0, 4)
	rtKeys := make([]metadb.ChannelKey, 0, 4)
	for _, slot := range []uint64{2, 5, 8, 11} {
		chID := findChannelIDForSlot(t, nodes[0].cluster, slot, fmt.Sprintf("moved-s%d", slot))
		actualLeader := nodes[1]
		actualLeaderID := uint64(2)
		if slot == 5 {
			actualLeader = nodes[2]
			actualLeaderID = 3
		}
		shard := actualLeader.db.ForHashSlot(mustHashSlotForKey(t, actualLeader.cluster, chID))
		require.NoError(t, shard.UpsertChannel(ctx, metadb.Channel{ChannelID: chID, ChannelType: 2}))
		require.NoError(t, shard.UpsertChannelRuntimeMeta(ctx, metadb.ChannelRuntimeMeta{
			ChannelID: chID, ChannelType: 2, Leader: actualLeaderID,
			ChannelEpoch: slot, LeaderEpoch: 1, RouteGeneration: 1,
			Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, MinISR: 1, Status: 2,
		}))
		msgReads = append(msgReads, metadb.MessageUpdateRead{ChannelID: chID, ChannelType: 2, IDs: []uint64{1}})
		permReads = append(permReads, PermissionMetadataRead{Kind: PermissionMetadataReadConversation, ChannelID: chID, ChannelType: 2})
		rtKeys = append(rtKeys, metadb.ChannelKey{ChannelID: chID, ChannelType: 2})
	}

	// Message updates: Node 2 serves Slots 2, 8, 11 and hints leader=3 for Slot 5;
	// Node 1 reroutes ONLY Slot 5 to Node 3 without re-calling Node 2.
	counter.resetCalls()
	pages, err := nodes[0].store.ReadMessageUpdatesBatch(ctx, msgReads)
	require.NoError(t, err)
	require.Len(t, pages, 4)
	require.Equal(t, 1, counter.count(2, nodeMessageUpdateRPCServiceID))
	require.Equal(t, 0, counter.count(2, messageUpdateRPCServiceID))
	require.Equal(t, 1, counter.count(3, nodeMessageUpdateRPCServiceID)+counter.count(3, messageUpdateRPCServiceID))

	// Permission batch: Node 2 serves Slots 2, 8, 11; ONLY Slot 5 reroutes to Node 3.
	counter.resetCalls()
	permRes := nodes[0].store.ReadPermissionMetadataBatch(ctx, permReads)
	require.Len(t, permRes, 4)
	for i, slot := range []uint64{2, 5, 8, 11} {
		require.NoError(t, permRes[i].Err)
		require.True(t, permRes[i].Found)
		require.NotNil(t, permRes[i].Runtime)
		require.Equal(t, slot, permRes[i].Runtime.ChannelEpoch)
	}
	require.Equal(t, 1, counter.count(2, nodePermissionBatchRPCServiceID))
	require.Equal(t, 0, counter.count(2, permissionBatchRPCServiceID))
	require.Equal(t, 1, counter.count(3, permissionBatchRPCServiceID)+counter.count(3, nodePermissionBatchRPCServiceID))

	// Runtime metadata batch: Node 2 serves Slots 2, 8, 11; ONLY Slot 5 reroutes to Node 3.
	counter.resetCalls()
	rtRes, err := nodes[0].store.ReadChannelRuntimeMetadataBatch(ctx, rtKeys)
	require.NoError(t, err)
	require.Len(t, rtRes, 4)
	for i, slot := range []uint64{2, 5, 8, 11} {
		require.NoError(t, rtRes[i].Err)
		require.Equal(t, slot, rtRes[i].Meta.ChannelEpoch)
	}
	require.Equal(t, 1, counter.count(2, nodeRuntimeMetaBatchRPCServiceID))
	require.Equal(t, 0, counter.count(2, runtimeMetaRPCServiceID))
	require.Equal(t, 1, counter.count(3, runtimeMetaRPCServiceID)+counter.count(3, nodeRuntimeMetaBatchRPCServiceID))
}

type slotSpecificStaleRouteCluster struct {
	*proxyTestCluster
	staleSlot multiraft.SlotID
	bumped    atomic.Bool
}

func (c *slotSpecificStaleRouteCluster) ReadSlotBarrier(_ context.Context, slot multiraft.SlotID) error {
	if slot == c.staleSlot {
		c.bumped.Store(true)
	}
	return nil
}

func (c *slotSpecificStaleRouteCluster) HashSlotTableVersion() uint64 {
	v := c.proxyTestCluster.HashSlotTableVersion()
	if c.bumped.Load() {
		return v + 1
	}
	return v
}

func TestNodeMessageUpdatesStaleRoutePreservesRetryableSentinel(t *testing.T) {
	ctx := context.Background()
	nodes := startThreeNodeTwelveSlotStores(t)
	staleNode2 := &slotSpecificStaleRouteCluster{proxyTestCluster: nodes[1].cluster, staleSlot: 5}
	nodes[1].store = newProxyTestStore(nodes[1].cluster, nodes[1].db)
	nodes[1].store.cluster = staleNode2

	ch2 := findChannelIDForSlot(t, nodes[0].cluster, 2, "stale-s2")
	ch5 := findChannelIDForSlot(t, nodes[0].cluster, 5, "stale-s5")

	pages, err := nodes[0].store.ReadMessageUpdatesBatch(ctx, []metadb.MessageUpdateRead{
		{ChannelID: ch2, ChannelType: 2, IDs: []uint64{1}},
		{ChannelID: ch5, ChannelType: 2, IDs: []uint64{1}},
	})
	require.ErrorIs(t, err, ErrReadStaleRoute)
	require.False(t, errors.Is(err, metadb.ErrStaleMeta))
	require.Nil(t, pages)
}

type slotSpecificPermTransitionCluster struct {
	*proxyTestCluster
	staleSlot multiraft.SlotID
	calls     atomic.Int32
}

func (c *slotSpecificPermTransitionCluster) LeaderOf(slot multiraft.SlotID) (multiraft.NodeID, error) {
	if slot == c.staleSlot && c.calls.Add(1) > 1 {
		return 3, nil
	}
	return c.proxyTestCluster.LeaderOf(slot)
}

func TestNodePermissionMetadataBatchIsolatesStaleRoutePerSlot(t *testing.T) {
	ctx := context.Background()
	nodes := startThreeNodeTwelveSlotStores(t)
	transition := &slotSpecificPermTransitionCluster{proxyTestCluster: nodes[1].cluster, staleSlot: 5}
	nodes[1].store.cluster = transition

	ch2 := findChannelIDForSlot(t, nodes[0].cluster, 2, "iso-s2")
	ch5 := findChannelIDForSlot(t, nodes[0].cluster, 5, "iso-s5")
	for _, pair := range []struct {
		id   string
		slot uint64
	}{{ch2, 2}, {ch5, 5}} {
		shard := nodes[1].db.ForHashSlot(mustHashSlotForKey(t, nodes[1].cluster, pair.id))
		require.NoError(t, shard.UpsertChannel(ctx, metadb.Channel{ChannelID: pair.id, ChannelType: 2}))
		require.NoError(t, shard.UpsertChannelRuntimeMeta(ctx, metadb.ChannelRuntimeMeta{
			ChannelID: pair.id, ChannelType: 2, Leader: 2, ChannelEpoch: pair.slot,
			LeaderEpoch: 1, RouteGeneration: 1, Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, MinISR: 1, Status: 2,
		}))
	}

	results := nodes[0].store.ReadPermissionMetadataBatch(ctx, []PermissionMetadataRead{
		{Kind: PermissionMetadataReadConversation, ChannelID: ch2, ChannelType: 2},
		{Kind: PermissionMetadataReadConversation, ChannelID: ch5, ChannelType: 2},
	})
	require.Len(t, results, 2)
	// Slot 2 succeeds cleanly while Slot 5 fails closed with ErrReadStaleRoute and zeroed fields.
	require.NoError(t, results[0].Err)
	require.True(t, results[0].Found)
	require.NotNil(t, results[0].Runtime)
	require.Equal(t, uint64(2), results[0].Runtime.ChannelEpoch)

	require.ErrorIs(t, results[1].Err, ErrReadStaleRoute)
	require.False(t, results[1].Found)
	require.Nil(t, results[1].Runtime)
}

func TestNodeMessageUpdatesRejectsOversizedRemoteBudgetWithInvalidArgument(t *testing.T) {
	ctx := context.Background()
	nodes := startThreeNodeTwelveSlotStores(t)
	bigPayload := bytes.Repeat([]byte("x"), metadb.MaxMessageUpdatePayload)
	reads := make([]metadb.MessageUpdateRead, 0, 8)
	// Put 8 channels with 1 MiB edited payloads across Slots 2, 5, 8, 11 (all on Node 2):
	// 8 * (1 MiB + metadata) > 8 MiB -> remote server must return ErrInvalidArgument sentinel!
	for i := 0; i < 8; i++ {
		slot := []uint64{2, 5, 8, 11}[i%4]
		chID := findChannelIDForSlot(t, nodes[0].cluster, slot, fmt.Sprintf("big-%d-s%d", i, slot))
		require.NoError(t, nodes[0].store.UpsertChannel(ctx, metadb.Channel{ChannelID: chID, ChannelType: 2}))
		require.NoError(t, nodes[0].store.UpsertChannelRuntimeMeta(ctx, metadb.ChannelRuntimeMeta{
			ChannelID: chID, ChannelType: 2, ChannelEpoch: 1, LeaderEpoch: 1,
			Leader: 2, MinISR: 1, Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3},
		}))
		out, err := nodes[0].store.ApplyMessageUpdate(ctx, metadb.MessageUpdateMutation{
			Op: "init", ChannelID: chID, ChannelType: 2, Generation: "g1",
		})
		require.NoError(t, err)
		require.Equal(t, "ok", out.Status)
		out, err = nodes[0].store.ApplyMessageUpdate(ctx, metadb.MessageUpdateMutation{
			Op: "update", ChannelID: chID, ChannelType: 2, Generation: "g1",
			MessageID: uint64(i + 1), MessageSeq: 1, ExpectedChannelEpoch: 1, ExpectedRouteGeneration: 1,
			RequestID: fmt.Sprintf("req-big-%d", i), Digest: strings.Repeat("b", 64),
			Payload: bigPayload, UpdatedAtMS: 123,
		})
		require.NoError(t, err)
		require.Equal(t, "ok", out.Status)
		reads = append(reads, metadb.MessageUpdateRead{ChannelID: chID, ChannelType: 2, IDs: []uint64{uint64(i + 1)}})
	}

	pages, err := nodes[0].store.ReadMessageUpdatesBatch(ctx, reads)
	require.ErrorIs(t, err, metadb.ErrInvalidArgument)
	require.Nil(t, pages)
}

func TestNodePermissionMetadataBatchRejectsMissingRuntimeWhenConversationRequested(t *testing.T) {
	cluster := &proxyTestMigrationCluster{
		localNodeID: 1,
		leaders:     map[multiraft.SlotID]multiraft.NodeID{2: 2, 5: 2},
		peers:       map[multiraft.SlotID][]multiraft.NodeID{2: {2}, 5: {2}},
	}
	chMap := map[string]multiraft.SlotID{"ch-a": 2, "ch-b": 5}
	wrapped := &customSlotMapCluster{proxyTestMigrationCluster: cluster, slots: chMap}
	cluster.rpcService = func(_ context.Context, _ multiraft.NodeID, _ multiraft.SlotID, service uint8, _ []byte) ([]byte, error) {
		require.Equal(t, nodePermissionBatchRPCServiceID, service)
		return encodeNodePermissionBatchRPCResponse(nodePermissionBatchRPCResponse{
			Groups: []nodePermissionBatchSlotReply{
				{SlotID: 2, Status: rpcStatusOK, RuntimeIncluded: false, Results: []PermissionMetadataReadResult{{}}},
				{SlotID: 5, Status: rpcStatusOK, RuntimeIncluded: true, Results: []PermissionMetadataReadResult{{}}},
			},
		})
	}
	store := &Store{cluster: wrapped, db: new(metadb.DB)}
	got := store.ReadPermissionMetadataBatch(context.Background(), []PermissionMetadataRead{
		{Kind: PermissionMetadataReadConversation, ChannelID: "ch-a", ChannelType: 2},
		{Kind: PermissionMetadataReadConversation, ChannelID: "ch-b", ChannelType: 2},
	})
	require.ErrorIs(t, got[0].Err, metadb.ErrCorruptValue)
	require.NoError(t, got[1].Err)
}

type customSlotMapCluster struct {
	*proxyTestMigrationCluster
	slots map[string]multiraft.SlotID
}

func (c *customSlotMapCluster) SlotForKey(key string) multiraft.SlotID {
	return c.slots[key]
}

func TestNodeRuntimeMetadataBatchIsolatesNoLeaderSlotFromHealthySiblings(t *testing.T) {
	ctx := context.Background()
	nodes := startThreeNodeTwelveSlotStores(t)

	// Node 2 loses leader for Slot 5 while still leading Slot 2.
	nodes[1].cluster.mu.Lock()
	delete(nodes[1].cluster.leaders, 5)
	nodes[1].cluster.mu.Unlock()
	nodes[2].cluster.mu.Lock()
	delete(nodes[2].cluster.leaders, 5)
	nodes[2].cluster.mu.Unlock()
	nodes[0].cluster.mu.Lock()
	nodes[0].cluster.peers[5] = []multiraft.NodeID{2, 3}
	nodes[0].cluster.mu.Unlock()

	ch2 := findChannelIDForSlot(t, nodes[0].cluster, 2, "rt-ok-s2")
	ch5 := findChannelIDForSlot(t, nodes[0].cluster, 5, "rt-nol-s5")
	shard2 := nodes[1].db.ForHashSlot(mustHashSlotForKey(t, nodes[1].cluster, ch2))
	require.NoError(t, shard2.UpsertChannelRuntimeMeta(ctx, metadb.ChannelRuntimeMeta{
		ChannelID: ch2, ChannelType: 2, Leader: 2, ChannelEpoch: 9,
		LeaderEpoch: 1, RouteGeneration: 1, Replicas: []uint64{1, 2, 3}, ISR: []uint64{1, 2, 3}, MinISR: 1, Status: 2,
	}))

	results, err := nodes[0].store.ReadChannelRuntimeMetadataBatch(ctx, []metadb.ChannelKey{
		{ChannelID: ch2, ChannelType: 2},
		{ChannelID: ch5, ChannelType: 2},
	})
	require.NoError(t, err)
	require.Len(t, results, 2)
	require.NoError(t, results[0].Err)
	require.Equal(t, uint64(9), results[0].Meta.ChannelEpoch)
	require.ErrorIs(t, results[1].Err, ErrNoLeader)
}

func TestIsRPCServiceNotFoundMatchesClusterNetSentinel(t *testing.T) {
	wrapped := fmt.Errorf("%w: node 2 service %d", clusternet.ErrServiceNotFound, nodeMessageUpdateRPCServiceID)
	require.True(t, isRPCServiceNotFound(wrapped))
	require.False(t, isRPCServiceNotFound(errors.New("other error")))
}

type batchBarrierTrackingCluster struct {
	*proxyTestCluster
	mu           sync.Mutex
	singleCalls  int
	batchCalls   int
	batchInputs  [][]multiraft.SlotID
	failSlot     multiraft.SlotID
	failSlotErr  error
	onBatchAfter func()
}

func (c *batchBarrierTrackingCluster) ReadSlotBarrier(_ context.Context, slot multiraft.SlotID) error {
	c.mu.Lock()
	c.singleCalls++
	failSlot, failErr := c.failSlot, c.failSlotErr
	c.mu.Unlock()
	if slot == failSlot && failErr != nil {
		return failErr
	}
	return nil
}

func (c *batchBarrierTrackingCluster) ReadSlotBarriers(_ context.Context, slots []multiraft.SlotID) []error {
	c.mu.Lock()
	c.batchCalls++
	c.batchInputs = append(c.batchInputs, append([]multiraft.SlotID(nil), slots...))
	failSlot, failErr, after := c.failSlot, c.failSlotErr, c.onBatchAfter
	c.mu.Unlock()
	if after != nil {
		after()
	}
	errs := make([]error, len(slots))
	for i, s := range slots {
		if s == failSlot && failErr != nil {
			errs[i] = failErr
		}
	}
	return errs
}

type recordingMessageUpdateObserver struct {
	mu     sync.Mutex
	stages map[string]int
}

func (o *recordingMessageUpdateObserver) MessageUpdateReadObservationEnabled() bool { return true }

func (o *recordingMessageUpdateObserver) ObserveMessageUpdateReadStage(stage string, _ string, _ time.Duration) {
	o.mu.Lock()
	if o.stages == nil {
		o.stages = make(map[string]int)
	}
	o.stages[stage]++
	o.mu.Unlock()
}

func TestNodeMessageUpdatesUsesReadSlotBarriersBatchOncePerNode(t *testing.T) {
	ctx := context.Background()
	nodes := startThreeNodeTwelveSlotStores(t)
	observer := &recordingMessageUpdateObserver{}
	tracked := &batchBarrierTrackingCluster{proxyTestCluster: nodes[1].cluster}
	nodes[1].store = newProxyTestStore(nodes[1].cluster, nodes[1].db)
	nodes[1].store.messageUpdateObserver = observer
	nodes[1].store.cluster = tracked

	// All 4 Slots (2, 5, 8, 11) are led by Node 2.
	var reads []metadb.MessageUpdateRead
	for _, slot := range []uint64{2, 5, 8, 11} {
		chID := findChannelIDForSlot(t, nodes[0].cluster, slot, fmt.Sprintf("batch-barrier-s%d", slot))
		reads = append(reads, metadb.MessageUpdateRead{ChannelID: chID, ChannelType: 2, IDs: []uint64{1}})
	}

	pages, err := nodes[0].store.ReadMessageUpdatesBatch(ctx, reads)
	require.NoError(t, err)
	require.Len(t, pages, 4)

	tracked.mu.Lock()
	singleCalls := tracked.singleCalls
	batchCalls := tracked.batchCalls
	batchInputs := tracked.batchInputs
	tracked.mu.Unlock()

	require.Equal(t, 0, singleCalls, "multi-Slot local batch must not invoke per-Slot ReadSlotBarrier")
	require.Equal(t, 1, batchCalls, "multi-Slot local batch must invoke ReadSlotBarriers exactly once")
	require.Len(t, batchInputs, 1)
	require.ElementsMatch(t, []multiraft.SlotID{2, 5, 8, 11}, batchInputs[0])

	observer.mu.Lock()
	barrierStageCount := observer.stages["barrier"]
	observer.mu.Unlock()
	require.Equal(t, 4, barrierStageCount, "per-Slot barrier observer count must remain preserved")

	// Partial ErrNotLeader on Slot 5 during ReadSlotBarriers must isolate only
	// Slot 5 and redirect it to Node 3 while keeping Slots 2, 8, 11 served.
	tracked.mu.Lock()
	tracked.batchCalls = 0
	tracked.failSlot = 5
	tracked.failSlotErr = ErrNotLeader
	tracked.mu.Unlock()
	// Node 3 actually leads Slot 5; Node 2 discovers leadership loss inside
	// ReadSlotBarriers and returns a leader hint to Node 3 for Slot 5 only.
	nodes[2].cluster.mu.Lock()
	nodes[2].cluster.leaders[5] = 3
	nodes[2].cluster.mu.Unlock()
	tracked.onBatchAfter = func() {
		nodes[1].cluster.mu.Lock()
		nodes[1].cluster.leaders[5] = 3
		nodes[1].cluster.mu.Unlock()
	}
	pages, err = nodes[0].store.ReadMessageUpdatesBatch(ctx, reads)
	require.NoError(t, err)
	require.Len(t, pages, 4)

	// Partial ErrReadStaleRoute on Slot 5 must surface ErrReadStaleRoute cleanly.
	nodes[0].cluster.mu.Lock()
	nodes[0].cluster.leaders[5] = 2
	nodes[0].cluster.mu.Unlock()
	nodes[1].cluster.mu.Lock()
	nodes[1].cluster.leaders[5] = 2
	nodes[1].cluster.mu.Unlock()
	tracked.mu.Lock()
	tracked.onBatchAfter = nil
	tracked.failSlot = 5
	tracked.failSlotErr = ErrReadStaleRoute
	tracked.mu.Unlock()
	pages, err = nodes[0].store.ReadMessageUpdatesBatch(ctx, reads)
	require.ErrorIs(t, err, ErrReadStaleRoute)
	require.Nil(t, pages)
}

func BenchmarkMessageUpdateBinaryVsJSONRoundtrip(b *testing.B) {
	for _, edited := range []bool{false, true} {
		nodeReq := nodeMessageUpdateRPCRequest{}
		nodeReply := nodeMessageUpdateRPCResponse{}
		for s := 0; s < 4; s++ {
			gReq := nodeMessageUpdateSlotRequest{SlotID: uint64(s + 1)}
			gReply := nodeMessageUpdateSlotReply{SlotID: uint64(s + 1), Status: rpcStatusOK}
			for i := 0; i < 16; i++ {
				id := fmt.Sprintf("channel-%d-%d", s, i)
				gReq.Reads = append(gReq.Reads, metadb.MessageUpdateRead{ChannelID: id, ChannelType: 2, IDs: []uint64{1, 2, 3}})
				var page metadb.MessageUpdatePage
				if edited {
					page.Head = metadb.MessageUpdateHead{ChannelID: id, ChannelType: 2, Generation: "g", ReplicaSet: "[1,2,3]", UpdateSeq: 1}
					page.Through = 1
					page.Updates = []metadb.MessageUpdate{{ChannelID: id, ChannelType: 2, MessageID: 3, MessageSeq: 3, Version: 1, UpdateSeq: 1, Payload: bytes.Repeat([]byte("e"), 256), UpdatedAtMS: 123}}
				}
				gReply.Pages = append(gReply.Pages, page)
			}
			nodeReq.Groups = append(nodeReq.Groups, gReq)
			nodeReply.Groups = append(nodeReply.Groups, gReply)
		}

		b.Run(fmt.Sprintf("binary/edited=%t", edited), func(b *testing.B) {
			b.ReportAllocs()
			wireBytes := 0
			for i := 0; i < b.N; i++ {
				reqBody, err := encodeNodeMessageUpdateRPCRequest(nodeReq)
				if err != nil {
					b.Fatal(err)
				}
				if _, err = decodeNodeMessageUpdateRPCRequest(reqBody); err != nil {
					b.Fatal(err)
				}
				respBody, err := encodeNodeMessageUpdateRPCResponse(nodeReply)
				if err != nil {
					b.Fatal(err)
				}
				if _, err = decodeNodeMessageUpdateRPCResponse(respBody); err != nil {
					b.Fatal(err)
				}
				wireBytes = len(reqBody) + len(respBody)
			}
			b.ReportMetric(float64(wireBytes), "wire_bytes/op")
		})

		b.Run(fmt.Sprintf("legacy_json_4slots/edited=%t", edited), func(b *testing.B) {
			b.ReportAllocs()
			wireBytes := 0
			for i := 0; i < b.N; i++ {
				total := 0
				for s := range nodeReq.Groups {
					reqBody, err := json.Marshal(messageUpdateReadRPC{Format: 1, SlotID: nodeReq.Groups[s].SlotID, Reads: nodeReq.Groups[s].Reads})
					if err != nil {
						b.Fatal(err)
					}
					var decodedReq messageUpdateReadRPC
					if err = json.Unmarshal(reqBody, &decodedReq); err != nil {
						b.Fatal(err)
					}
					respBody, err := json.Marshal(messageUpdateReadReply{Format: 1, Status: rpcStatusOK, Pages: nodeReply.Groups[s].Pages})
					if err != nil {
						b.Fatal(err)
					}
					if _, err = decodeMessageUpdateReply(respBody); err != nil {
						b.Fatal(err)
					}
					total += len(reqBody) + len(respBody)
				}
				wireBytes = total
			}
			b.ReportMetric(float64(wireBytes), "wire_bytes/op")
		})
	}
}
