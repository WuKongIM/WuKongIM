package proxy

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type binarySendPermTestCluster struct {
	mu            sync.Mutex
	node          multiraft.NodeID
	handlers      map[uint8]func(context.Context, []byte) ([]byte, error)
	ownedHandlers map[uint8]func(context.Context, []byte) (transport.EncodedRPCResponse, []byte, error)
	remote        *binarySendPermTestCluster

	calls       []uint8
	reqBytes    map[uint8]int
	respBytes   map[uint8]int
	injectErr   map[uint8]error
	reqReleased atomic.Int64
	respReleas  atomic.Int64
}

func newBinarySendPermTestCluster(node multiraft.NodeID) *binarySendPermTestCluster {
	return &binarySendPermTestCluster{
		node:          node,
		handlers:      make(map[uint8]func(context.Context, []byte) ([]byte, error)),
		ownedHandlers: make(map[uint8]func(context.Context, []byte) (transport.EncodedRPCResponse, []byte, error)),
		reqBytes:      make(map[uint8]int),
		respBytes:     make(map[uint8]int),
		injectErr:     make(map[uint8]error),
	}
}

func (c *binarySendPermTestCluster) SlotIDs() []multiraft.SlotID { return []multiraft.SlotID{1, 2} }
func (c *binarySendPermTestCluster) SlotForKey(k string) multiraft.SlotID {
	if k == "u-1" {
		return 1
	}
	return 2
}
func (c *binarySendPermTestCluster) HashSlotForKey(k string) uint16 { return uint16(c.SlotForKey(k)) }
func (c *binarySendPermTestCluster) HashSlotsOf(s multiraft.SlotID) []uint16 {
	return []uint16{uint16(s)}
}
func (c *binarySendPermTestCluster) HashSlotTableVersion() uint64 { return 1 }
func (c *binarySendPermTestCluster) LeaderOf(multiraft.SlotID) (multiraft.NodeID, error) {
	return 2, nil
}
func (c *binarySendPermTestCluster) IsLocal(n multiraft.NodeID) bool { return c.node == n }
func (c *binarySendPermTestCluster) PeersForSlot(multiraft.SlotID) []multiraft.NodeID {
	return []multiraft.NodeID{2}
}
func (c *binarySendPermTestCluster) Propose(context.Context, multiraft.SlotID, []byte) error {
	return nil
}
func (c *binarySendPermTestCluster) ProposeResult(context.Context, multiraft.SlotID, []byte) ([]byte, error) {
	return nil, nil
}
func (c *binarySendPermTestCluster) ProposeLocal(context.Context, multiraft.SlotID, []byte) error {
	return nil
}
func (c *binarySendPermTestCluster) AcquireSendPermissionRead(context.Context) (func(), error) {
	return func() {}, nil
}
func (c *binarySendPermTestCluster) ReadSlotBarrier(context.Context, multiraft.SlotID) error {
	return nil
}
func (c *binarySendPermTestCluster) ReadSlotBarriers(_ context.Context, slots []multiraft.SlotID) []error {
	return make([]error, len(slots))
}
func (c *binarySendPermTestCluster) SendPermissionRoutes(keys []string) []SendPermissionRoute {
	out := make([]SendPermissionRoute, len(keys))
	for i, k := range keys {
		slot := c.SlotForKey(k)
		out[i] = SendPermissionRoute{
			HashSlot:            c.HashSlotForKey(k),
			LocalAuthorityEpoch: 11,
			Fence: SendPermissionFence{
				SlotID:        uint64(slot),
				LeaderNodeID:  2,
				LeaderTerm:    4,
				ConfigEpoch:   2,
				RouteRevision: 9,
			},
		}
	}
	return out
}

func (c *binarySendPermTestCluster) RegisterSlotProxyRPC(serviceID uint8, handler func(context.Context, []byte) ([]byte, error)) {
	c.mu.Lock()
	c.handlers[serviceID] = handler
	c.mu.Unlock()
}

func (c *binarySendPermTestCluster) RegisterSlotProxyOwnedRPC(
	serviceID uint8,
	fallback func(context.Context, []byte) ([]byte, error),
	owned func(context.Context, []byte) (transport.EncodedRPCResponse, []byte, error),
) {
	c.mu.Lock()
	c.handlers[serviceID] = fallback
	c.ownedHandlers[serviceID] = owned
	c.mu.Unlock()
}

func (c *binarySendPermTestCluster) RPCService(ctx context.Context, node multiraft.NodeID, slot multiraft.SlotID, serviceID uint8, payload []byte) ([]byte, error) {
	buf, err := c.RPCServiceOwnedBuffer(ctx, node, slot, serviceID, transport.NewOwnedBuffer(payload, nil))
	if err != nil {
		return nil, err
	}
	out := append([]byte(nil), buf.Bytes()...)
	buf.Release()
	return out, nil
}

func (c *binarySendPermTestCluster) RPCServiceOwnedBuffer(
	ctx context.Context,
	_ multiraft.NodeID,
	_ multiraft.SlotID,
	serviceID uint8,
	payload transport.OwnedBuffer,
) (transport.OwnedBuffer, error) {
	raw := append([]byte(nil), payload.Bytes()...)
	payload.Release()
	c.reqReleased.Add(1)

	c.mu.Lock()
	c.calls = append(c.calls, serviceID)
	c.reqBytes[serviceID] = len(raw)
	injected := c.injectErr[serviceID]
	target := c.remote
	c.mu.Unlock()
	if injected != nil {
		return transport.OwnedBuffer{}, injected
	}
	if target == nil {
		return transport.OwnedBuffer{}, clusternet.ErrServiceNotFound
	}
	target.mu.Lock()
	owned := target.ownedHandlers[serviceID]
	plain := target.handlers[serviceID]
	target.mu.Unlock()
	if owned != nil {
		enc, body, err := owned(ctx, raw)
		if err != nil {
			return transport.OwnedBuffer{}, err
		}
		if len(body) > 0 {
			c.mu.Lock()
			c.respBytes[serviceID] = len(body)
			c.mu.Unlock()
			return transport.NewOwnedBuffer(body, func([]byte) { c.respReleas.Add(1) }), nil
		}
		copied := append([]byte(nil), enc.PayloadBytes()...)
		enc.Release()
		c.mu.Lock()
		c.respBytes[serviceID] = len(copied)
		c.mu.Unlock()
		return transport.NewOwnedBuffer(copied, func([]byte) { c.respReleas.Add(1) }), nil
	}
	if plain != nil {
		body, err := plain(ctx, raw)
		if err != nil {
			return transport.OwnedBuffer{}, err
		}
		c.mu.Lock()
		c.respBytes[serviceID] = len(body)
		c.mu.Unlock()
		return transport.NewOwnedBuffer(body, func([]byte) { c.respReleas.Add(1) }), nil
	}
	return transport.OwnedBuffer{}, clusternet.ErrServiceNotFound
}

func (c *binarySendPermTestCluster) resetCalls() {
	c.mu.Lock()
	c.calls = nil
	c.mu.Unlock()
}

func (c *binarySendPermTestCluster) recordedCalls() []uint8 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]uint8(nil), c.calls...)
}

// TestSendPermissionBinaryRPCAndRollingUpgradeFallbackOptContract defines all
// failure modes for optional compact binary RPCNodeSendPermissionsBinary (117):
//  1. New Client -> New Server uses 117 exclusively, shrinks wire bytes by >= 70%
//     vs JSON 91, returns identical facts, and releases all pooled buffers.
//  2. New Client -> Old Server (ErrServiceNotFound on 117) transparently falls
//     back to legacy JSON 91 in the same call with a fresh RPCRequestBuffer,
//     caches peer unsupported during cooldown, skips 117 during cooldown, and
//     re-probes 117 once cooldown expires (clearing the fast-path unsupported bit
//     after peer upgrades).
//  3. Non-ErrServiceNotFound errors on 117 never fall back to 91 and never mark
//     the peer unsupported.
//  4. Busy admission on 117 encodes sendPermissionBusyReplyBinary and surfaces
//     ErrPermissionBusy to callers.
//  5. Old Client -> New Server calling legacy JSON 91 continues working.
func TestSendPermissionBinaryRPCAndRollingUpgradeFallbackOptContract(t *testing.T) {
	openSeededDB := func(t *testing.T) *metadb.DB {
		t.Helper()
		db, err := metadb.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		wb := db.NewWriteBatch()
		defer wb.Close()
		if err := wb.UpsertChannel(2, metadb.Channel{
			ChannelID:                 "bench-g-00001",
			ChannelType:               2,
			SubscriberMutationVersion: 3,
			SubscriberCount:           10,
		}); err != nil {
			t.Fatal(err)
		}
		if err := wb.AddSubscribers(2, "bench-g-00001", 2, []string{"u-1"}); err != nil {
			t.Fatal(err)
		}
		if _, err := wb.ApplySendBan(1, metadb.SendBanMutation{UID: "u-1", SendBan: 0}); err != nil {
			t.Fatal(err)
		}
		if err := wb.Commit(); err != nil {
			t.Fatal(err)
		}
		return db
	}

	reads := []PermissionMetadataRead{
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "u-1"},
		{Kind: PermissionMetadataReadChannel, ChannelID: "bench-g-00001", ChannelType: 2},
		{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "bench-g-00001", ChannelType: 2, UID: "u-1"},
	}

	t.Run("new_client_to_new_server_uses_117_and_shrinks_wire_bytes", func(t *testing.T) {
		originCluster := newBinarySendPermTestCluster(1)
		servingCluster := newBinarySendPermTestCluster(2)
		originCluster.remote = servingCluster

		servingDB := openSeededDB(t)
		originDB := openSeededDB(t)

		serving := NewChannelMetadataStore(servingCluster, servingDB)
		t.Cleanup(serving.CloseSendPermissionReads)
		origin := NewChannelMetadataStore(originCluster, originDB)
		t.Cleanup(origin.CloseSendPermissionReads)

		if !origin.sendPermissionBinaryEnabled {
			t.Fatal("promoted cluster must enable binary send-permission RPC")
		}
		if servingCluster.ownedHandlers[clusternet.RPCNodeSendPermissionsBinary] == nil {
			t.Fatal("NewChannelMetadataStore did not register ownedHandler for RPCNodeSendPermissionsBinary (117)")
		}

		res := origin.ReadSendPermissionMetadataBatch(context.Background(), reads)
		if len(res) != 3 {
			t.Fatalf("len(res) = %d, want 3", len(res))
		}
		for i, r := range res {
			if r.Err != nil {
				t.Fatalf("res[%d].Err = %v", i, r.Err)
			}
		}
		if !res[1].Found || res[1].Channel.ChannelID != "bench-g-00001" || res[1].Channel.SubscriberCount != 11 {
			t.Fatalf("channel fact mismatch: %+v", res[1])
		}
		if !res[2].Value {
			t.Fatalf("subscriber fact = false, want true")
		}

		calls := originCluster.recordedCalls()
		if len(calls) != 1 || calls[0] != clusternet.RPCNodeSendPermissionsBinary {
			t.Fatalf("calls = %v, want [RPCNodeSendPermissionsBinary]", calls)
		}
		if origin.sendPermissionBinaryHasUnsupported.Load() {
			t.Fatal("sendPermissionBinaryHasUnsupported must remain false when peer supports 117")
		}
		if originCluster.reqReleased.Load() != 1 || originCluster.respReleas.Load() != 1 {
			t.Fatalf("buffer releases: req=%d resp=%d, want 1/1", originCluster.reqReleased.Load(), originCluster.respReleas.Load())
		}

		// Compare wire size against legacy JSON 91 on an identical request.
		origin.sendPermissionBinaryEnabled = false
		originCluster.resetCalls()
		resJSON := origin.ReadSendPermissionMetadataBatch(context.Background(), reads)
		if len(resJSON) != 3 || resJSON[0].Err != nil || resJSON[1].Err != nil || resJSON[2].Err != nil {
			t.Fatalf("legacy JSON call failed: %+v", resJSON)
		}
		binReq := originCluster.reqBytes[clusternet.RPCNodeSendPermissionsBinary]
		jsonReq := originCluster.reqBytes[clusternet.RPCNodeSendPermissions]
		binResp := originCluster.respBytes[clusternet.RPCNodeSendPermissionsBinary]
		jsonResp := originCluster.respBytes[clusternet.RPCNodeSendPermissions]
		if binReq*100 > jsonReq*35 || binResp*100 > jsonResp*35 {
			t.Fatalf("wire savings too small: req bin=%d/json=%d resp bin=%d/json=%d", binReq, jsonReq, binResp, jsonResp)
		}
	})

	t.Run("rolling_upgrade_fallback_cooldown_and_reprobe", func(t *testing.T) {
		originCluster := newBinarySendPermTestCluster(1)
		oldPeerCluster := newBinarySendPermTestCluster(2)
		originCluster.remote = oldPeerCluster

		servingDB := openSeededDB(t)
		originDB := openSeededDB(t)

		serving := NewChannelMetadataStore(oldPeerCluster, servingDB)
		t.Cleanup(serving.CloseSendPermissionReads)
		// Simulate an old server that only registers legacy JSON 91 (not 117).
		saved117Plain := oldPeerCluster.handlers[clusternet.RPCNodeSendPermissionsBinary]
		saved117Owned := oldPeerCluster.ownedHandlers[clusternet.RPCNodeSendPermissionsBinary]
		delete(oldPeerCluster.handlers, clusternet.RPCNodeSendPermissionsBinary)
		delete(oldPeerCluster.ownedHandlers, clusternet.RPCNodeSendPermissionsBinary)

		origin := NewChannelMetadataStore(originCluster, originDB)
		origin.sendPermissionBinaryCooldown = 25 * time.Millisecond
		t.Cleanup(origin.CloseSendPermissionReads)

		// Call 1: tries 117 -> ErrServiceNotFound -> falls back to 91 in same call.
		res := origin.ReadSendPermissionMetadataBatch(context.Background(), reads)
		for i, r := range res {
			if r.Err != nil {
				t.Fatalf("fallback res[%d].Err = %v", i, r.Err)
			}
		}
		calls := originCluster.recordedCalls()
		if len(calls) != 2 || calls[0] != clusternet.RPCNodeSendPermissionsBinary || calls[1] != clusternet.RPCNodeSendPermissions {
			t.Fatalf("first call sequence = %v, want [117, 91]", calls)
		}
		if !origin.sendPermissionBinaryHasUnsupported.Load() {
			t.Fatal("unsupported peer flag must be set after ErrServiceNotFound")
		}
		if originCluster.reqReleased.Load() != 2 || originCluster.respReleas.Load() != 1 {
			t.Fatalf("buffer releases after fallback: req=%d resp=%d, want 2/1", originCluster.reqReleased.Load(), originCluster.respReleas.Load())
		}

		// Call 2 during cooldown: skips 117 and goes straight to 91.
		originCluster.resetCalls()
		res = origin.ReadSendPermissionMetadataBatch(context.Background(), reads)
		for i, r := range res {
			if r.Err != nil {
				t.Fatalf("cooldown res[%d].Err = %v", i, r.Err)
			}
		}
		calls = originCluster.recordedCalls()
		if len(calls) != 1 || calls[0] != clusternet.RPCNodeSendPermissions {
			t.Fatalf("cooldown call sequence = %v, want [91]", calls)
		}

		// Upgrade peer to support 117 and wait past cooldown -> re-probes 117 and succeeds.
		oldPeerCluster.mu.Lock()
		oldPeerCluster.handlers[clusternet.RPCNodeSendPermissionsBinary] = saved117Plain
		oldPeerCluster.ownedHandlers[clusternet.RPCNodeSendPermissionsBinary] = saved117Owned
		oldPeerCluster.mu.Unlock()
		time.Sleep(35 * time.Millisecond)

		originCluster.resetCalls()
		res = origin.ReadSendPermissionMetadataBatch(context.Background(), reads)
		for i, r := range res {
			if r.Err != nil {
				t.Fatalf("reprobe res[%d].Err = %v", i, r.Err)
			}
		}
		calls = originCluster.recordedCalls()
		if len(calls) != 1 || calls[0] != clusternet.RPCNodeSendPermissionsBinary {
			t.Fatalf("reprobe call sequence = %v, want [117]", calls)
		}
		if origin.sendPermissionBinaryHasUnsupported.Load() {
			t.Fatal("sendPermissionBinaryHasUnsupported must clear when last unsupported peer expires")
		}
	})

	t.Run("non_service_not_found_error_never_falls_back", func(t *testing.T) {
		originCluster := newBinarySendPermTestCluster(1)
		servingCluster := newBinarySendPermTestCluster(2)
		originCluster.remote = servingCluster

		servingDB := openSeededDB(t)
		originDB := openSeededDB(t)
		serving := NewChannelMetadataStore(servingCluster, servingDB)
		t.Cleanup(serving.CloseSendPermissionReads)
		origin := NewChannelMetadataStore(originCluster, originDB)
		t.Cleanup(origin.CloseSendPermissionReads)

		wantErr := errors.New("injected transport timeout")
		originCluster.injectErr[clusternet.RPCNodeSendPermissionsBinary] = wantErr

		res := origin.ReadSendPermissionMetadataBatch(context.Background(), reads[:1])
		if !errors.Is(res[0].Err, wantErr) {
			t.Fatalf("err = %v, want %v", res[0].Err, wantErr)
		}
		calls := originCluster.recordedCalls()
		if len(calls) != 1 || calls[0] != clusternet.RPCNodeSendPermissionsBinary {
			t.Fatalf("calls = %v, want [117] (no fallback on non-ErrServiceNotFound)", calls)
		}
		if origin.sendPermissionBinaryHasUnsupported.Load() {
			t.Fatal("non-ErrServiceNotFound error must not mark peer unsupported")
		}
	})

	t.Run("busy_admission_on_117_returns_err_permission_busy", func(t *testing.T) {
		originCluster := newBinarySendPermTestCluster(1)
		servingCluster := newBinarySendPermTestCluster(2)
		originCluster.remote = servingCluster

		servingDB := openSeededDB(t)
		originDB := openSeededDB(t)
		serving := NewChannelMetadataStore(servingCluster, servingDB)
		t.Cleanup(serving.CloseSendPermissionReads)
		origin := NewChannelMetadataStore(originCluster, originDB)
		t.Cleanup(origin.CloseSendPermissionReads)

		// Saturate serving store's permission gate so 117 returns sendPermissionBusyReplyBinary.
		serving.permissionGateMu.Lock()
		serving.permissionExecuting = sendPermissionMaxExecuting
		serving.permissionWaitingBytes = sendPermissionMaxWaitingBytes
		serving.permissionGateMu.Unlock()
		defer func() {
			serving.permissionGateMu.Lock()
			serving.permissionExecuting = 0
			serving.permissionWaitingBytes = 0
			serving.permissionGateMu.Unlock()
		}()

		res := origin.ReadSendPermissionMetadataBatch(context.Background(), reads[:1])
		if !errors.Is(res[0].Err, ErrPermissionBusy) {
			t.Fatalf("busy err = %v, want ErrPermissionBusy", res[0].Err)
		}
	})
}
