package proxy

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type ownedRegistrationProbeCluster struct {
	promotedRPCRegistrationCluster
	ownedHandlers map[uint8]func(context.Context, []byte) (transport.EncodedRPCResponse, []byte, error)
}

func (c *ownedRegistrationProbeCluster) RegisterSlotProxyOwnedRPC(
	serviceID uint8,
	fallback func(context.Context, []byte) ([]byte, error),
	owned func(context.Context, []byte) (transport.EncodedRPCResponse, []byte, error),
) {
	c.RegisterSlotProxyRPC(serviceID, fallback)
	if c.ownedHandlers == nil {
		c.ownedHandlers = make(map[uint8]func(context.Context, []byte) (transport.EncodedRPCResponse, []byte, error))
	}
	c.ownedHandlers[serviceID] = owned
}

// TestNewChannelMetadataStoreRegistersOwnedReadHandlersContract guards against
// accidentally omitting ownedHandler wiring on production NewChannelMetadataStore,
// which would silently fall back to heap-allocated response buffers on every RPC.
func TestNewChannelMetadataStoreRegistersOwnedReadHandlersContract(t *testing.T) {
	cluster := &ownedRegistrationProbeCluster{}
	NewChannelMetadataStore(cluster, nil)

	wantOwned := []uint8{
		sendPermissionBinaryRPCServiceID,
		sendPermissionRPCServiceID,
		membershipRPCServiceID,
		nodeMessageUpdateRPCServiceID,
		nodePermissionBatchRPCServiceID,
		nodeRuntimeMetaBatchRPCServiceID,
	}
	for _, svc := range wantOwned {
		if cluster.ownedHandlers[svc] == nil {
			t.Fatalf("NewChannelMetadataStore did not register ownedHandler for service %d", svc)
		}
	}
}

func TestValidateMembershipBatchRowsContracts(t *testing.T) {
	keys := make([]metadb.ChannelKey, MembershipReadBatchMaxKeys)
	rows := make([]metadb.UserChannelMembership, MembershipReadBatchMaxKeys)
	for i := range keys {
		cid := fmt.Sprintf("ch-%03d", i)
		keys[i] = metadb.ChannelKey{ChannelID: cid, ChannelType: 2}
		rows[i] = metadb.UserChannelMembership{UID: "u1", ChannelID: cid, ChannelType: 2}
	}

	if err := validateMembershipBatchRows("u1", keys, rows); err != nil {
		t.Fatalf("full valid batch rejected: %v", err)
	}
	// Sparse subset in reversed order must pass.
	sparse := []metadb.UserChannelMembership{rows[199], rows[0], rows[73]}
	if err := validateMembershipBatchRows("u1", keys, sparse); err != nil {
		t.Fatalf("sparse valid batch rejected: %v", err)
	}
	// Duplicate keys in request with one matching row must pass (and second dup row must fail).
	dupKeys := []metadb.ChannelKey{keys[0], keys[1], keys[0]}
	if err := validateMembershipBatchRows("u1", dupKeys, []metadb.UserChannelMembership{rows[0], rows[1]}); err != nil {
		t.Fatalf("duplicate keys with unique row rejected: %v", err)
	}
	if err := validateMembershipBatchRows("u1", dupKeys, []metadb.UserChannelMembership{rows[0], rows[0]}); err == nil {
		t.Fatal("duplicate row must be rejected even when key was duplicated in input")
	}
	// Wrong UID must fail.
	badUID := rows[0]
	badUID.UID = "u2"
	if err := validateMembershipBatchRows("u1", keys[:2], []metadb.UserChannelMembership{badUID}); err == nil {
		t.Fatal("wrong UID row must be rejected")
	}
	// Unknown channel ID must fail.
	unknownCh := metadb.UserChannelMembership{UID: "u1", ChannelID: "ch-unknown", ChannelType: 2}
	if err := validateMembershipBatchRows("u1", keys[:2], []metadb.UserChannelMembership{unknownCh}); err == nil {
		t.Fatal("unknown channel row must be rejected")
	}
	// Wrong channel type must fail.
	wrongType := rows[0]
	wrongType.ChannelType = 1
	if err := validateMembershipBatchRows("u1", keys[:2], []metadb.UserChannelMembership{wrongType}); err == nil {
		t.Fatal("wrong channel type row must be rejected")
	}
}

func TestAuthoritativeRPCRetryAndFallbackOwnershipContract(t *testing.T) {
	// Multi-peer retry where peer 1 returns not_leader hinting peer 2, and a
	// legacy non-owned Cluster captures payload slices to verify no aliasing.
	type capturedCluster struct {
		promotedRPCRegistrationCluster
		peers      []multiraft.NodeID
		seenByPeer map[multiraft.NodeID][]byte
		calls      int
	}
	cc := &capturedCluster{
		peers:      []multiraft.NodeID{1, 2, 3},
		seenByPeer: make(map[multiraft.NodeID][]byte),
	}
	cc.leaderID = 1

	// Use custom mock wrapping RPCService to capture raw slice references.
	mock := &legacyPayloadCaptureCluster{
		peers:  []multiraft.NodeID{1, 2, 3},
		leader: 1,
		onCall: func(nodeID multiraft.NodeID, payload []byte) ([]byte, error) {
			cc.calls++
			cc.seenByPeer[nodeID] = payload
			if nodeID == 1 {
				return encodeMembershipRPCResponse(membershipRPCResponse{
					Status:   rpcStatusNotLeader,
					LeaderID: 2,
				})
			}
			return encodeMembershipRPCResponse(membershipRPCResponse{
				Status: rpcStatusOK,
				Memberships: []metadb.UserChannelMembership{
					{UID: "u1", ChannelID: "ch-1", ChannelType: 2, JoinSeq: 7},
				},
				Done: true,
			})
		},
	}

	store := &Store{cluster: mock}
	lease, ctx := readpool.WithContext(context.Background())
	defer lease.Release()
	rows, _, done, err := store.ListUserChannelMembershipPage(ctx, "u1", metadb.UserChannelMembershipCursor{}, 25)
	if err != nil {
		t.Fatalf("ListUserChannelMembershipPage retry failed: %v", err)
	}
	if !done || len(rows) != 1 || rows[0].ChannelID != "ch-1" || rows[0].JoinSeq != 7 {
		t.Fatalf("unexpected rows: %+v done=%v", rows, done)
	}
	if cc.calls != 2 {
		t.Fatalf("calls = %d, want 2", cc.calls)
	}
	// Verify both captured request slices still equal the expected wire encoding
	// (no pooled buffer mutation/aliasing after release).
	wantWire, err := encodeMembershipRPCRequest(membershipRPCRequest{
		Op:     membershipRPCListOrdinary,
		SlotID: uint64(mock.SlotForKey("u1")),
		UID:    "u1",
		Limit:  25,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Exercise pooled request buffers to flush any aliasing bug.
	for i := 0; i < 16; i++ {
		rb, dst := transport.AcquireRPCRequestBuffer(len(wantWire))
		dst = append(dst, bytes.Repeat([]byte{0xEE}, len(wantWire))...)
		owned := rb.Finalize(dst)
		owned.Release()
	}
	for peer, got := range cc.seenByPeer {
		if !bytes.Equal(got, wantWire) {
			t.Fatalf("peer %d captured payload corrupted after pool reuse: got %x want %x", peer, got, wantWire)
		}
	}
}

type legacyPayloadCaptureCluster struct {
	peers  []multiraft.NodeID
	leader multiraft.NodeID
	onCall func(multiraft.NodeID, []byte) ([]byte, error)
}

func (c *legacyPayloadCaptureCluster) SlotIDs() []multiraft.SlotID           { return []multiraft.SlotID{1} }
func (c *legacyPayloadCaptureCluster) SlotForKey(string) multiraft.SlotID    { return 1 }
func (c *legacyPayloadCaptureCluster) HashSlotForKey(string) uint16          { return 1 }
func (c *legacyPayloadCaptureCluster) HashSlotsOf(multiraft.SlotID) []uint16 { return []uint16{1} }
func (c *legacyPayloadCaptureCluster) HashSlotTableVersion() uint64          { return 1 }
func (c *legacyPayloadCaptureCluster) LeaderOf(multiraft.SlotID) (multiraft.NodeID, error) {
	return c.leader, nil
}
func (c *legacyPayloadCaptureCluster) IsLocal(multiraft.NodeID) bool { return false }
func (c *legacyPayloadCaptureCluster) PeersForSlot(multiraft.SlotID) []multiraft.NodeID {
	return c.peers
}
func (c *legacyPayloadCaptureCluster) RPCService(_ context.Context, nodeID multiraft.NodeID, _ multiraft.SlotID, _ uint8, payload []byte) ([]byte, error) {
	return c.onCall(nodeID, payload)
}

func TestRuntimeMetaBatchResponseDecodeIsolationAndParity(t *testing.T) {
	const groups = 8
	const perGroup = 10
	keys := make([]metadb.ChannelKey, 0, groups*perGroup)
	slots := make([]runtimeMetaSlotSlice, groups)
	resp := nodeRuntimeMetaBatchRPCResponse{Groups: make([]nodeRuntimeMetaBatchSlotReply, groups)}
	for g := 0; g < groups; g++ {
		idxs := make([]int, perGroup)
		metas := make([]*metadb.ChannelRuntimeMeta, perGroup)
		for j := 0; j < perGroup; j++ {
			cid := fmt.Sprintf("rt_%02d_%02d", g, j)
			idx := len(keys)
			keys = append(keys, metadb.ChannelKey{ChannelID: cid, ChannelType: 2})
			idxs[j] = idx
			if j == perGroup-1 {
				// Leave one nil (ErrNotFound) item per group.
				continue
			}
			rm := metadb.NormalizeChannelRuntimeMeta(metadb.ChannelRuntimeMeta{
				ChannelID:       cid,
				ChannelType:     2,
				ChannelEpoch:    uint64(g + 1),
				LeaderEpoch:     uint64(j + 1),
				RouteGeneration: 9,
				Leader:          1,
				Replicas:        []uint64{1, 2, 3},
				ISR:             []uint64{1, 2, 3},
				MinISR:          2,
				Status:          1,
				WriteFenceToken: fmt.Sprintf("fence-%d", g),
			})
			metas[j] = &rm
		}
		slots[g] = runtimeMetaSlotSlice{slotID: multiraft.SlotID(g + 1), indices: idxs}
		resp.Groups[g] = nodeRuntimeMetaBatchSlotReply{
			SlotID: uint64(g + 1),
			Status: rpcStatusOK,
			Metas:  metas,
		}
	}

	wire, err := encodeNodeRuntimeMetaBatchRPCResponse(resp)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := decodeNodeRuntimeMetaBatchRPCResponse(wire)
	if err != nil {
		t.Fatal(err)
	}
	hinted, err := decodeNodeRuntimeMetaBatchRPCResponseWithHints(wire, keys, slots)
	if err != nil {
		t.Fatal(err)
	}
	if len(plain.Groups) != len(hinted.Groups) {
		t.Fatalf("groups len mismatch: %d vs %d", len(plain.Groups), len(hinted.Groups))
	}
	for g := range plain.Groups {
		for j := range plain.Groups[g].Metas {
			a, b := plain.Groups[g].Metas[j], hinted.Groups[g].Metas[j]
			if (a == nil) != (b == nil) {
				t.Fatalf("group %d item %d nil mismatch", g, j)
			}
			if a == nil {
				continue
			}
			if a.ChannelID != b.ChannelID || a.ChannelType != b.ChannelType ||
				a.WriteFenceToken != b.WriteFenceToken ||
				!slices.Equal(a.Replicas, b.Replicas) || !slices.Equal(a.ISR, b.ISR) {
				t.Fatalf("group %d item %d mismatch: %+v vs %+v", g, j, *a, *b)
			}
		}
	}
	// Verify 3-index isolation on Replicas/ISR in hinted result.
	m0 := hinted.Groups[0].Metas[0]
	m0.Replicas = append(m0.Replicas, 999)
	if !slices.Equal(m0.ISR, []uint64{1, 2, 3}) {
		t.Fatalf("appending Replicas corrupted ISR: %v", m0.ISR)
	}
	if !slices.Equal(hinted.Groups[0].Metas[1].Replicas, []uint64{1, 2, 3}) {
		t.Fatalf("appending Replicas corrupted next channel Replicas: %v", hinted.Groups[0].Metas[1].Replicas)
	}

	// Verify leased decode matches standalone and isolates Replicas/ISR, then clears cleanly on Release.
	lease, _ := readpool.WithContext(context.Background())
	leased, err := decodeNodeRuntimeMetaBatchRPCResponseWithHintsLease(wire, keys, slots, lease)
	if err != nil {
		t.Fatalf("decodeNodeRuntimeMetaBatchRPCResponseWithHintsLease: %v", err)
	}
	for g := range plain.Groups {
		for j := range plain.Groups[g].Metas {
			a, b := plain.Groups[g].Metas[j], leased.Groups[g].Metas[j]
			if (a == nil) != (b == nil) {
				t.Fatalf("leased group %d item %d nil mismatch", g, j)
			}
			if a == nil {
				continue
			}
			if a.ChannelID != b.ChannelID || a.ChannelType != b.ChannelType ||
				a.WriteFenceToken != b.WriteFenceToken ||
				!slices.Equal(a.Replicas, b.Replicas) || !slices.Equal(a.ISR, b.ISR) {
				t.Fatalf("leased group %d item %d mismatch: %+v vs %+v", g, j, *a, *b)
			}
		}
	}
	lm0 := leased.Groups[0].Metas[0]
	lm0.Replicas = append(lm0.Replicas, 777)
	if !slices.Equal(lm0.ISR, []uint64{1, 2, 3}) || !slices.Equal(leased.Groups[0].Metas[1].Replicas, []uint64{1, 2, 3}) {
		t.Fatalf("leased Replicas append corrupted neighbor slice")
	}
	lease.Release()
}

func TestOwnedRequestEncodersAndLeasedDecodersParityContracts(t *testing.T) {
	t.Run("permission batch request owned encode and leased decode", func(t *testing.T) {
		req := nodePermissionBatchRPCRequest{
			Groups: []nodePermissionBatchSlotRequest{
				{
					SlotID: 1,
					Reads: []PermissionMetadataRead{
						{Kind: PermissionMetadataReadConversation, ChannelID: "g-1", ChannelType: 2, UID: "u-1"},
						{Kind: PermissionMetadataReadChannel, ChannelID: "g-2", ChannelType: 2, UID: "u-1"},
					},
				},
				{
					SlotID: 2,
					Reads: []PermissionMetadataRead{
						{Kind: PermissionMetadataReadConversation, ChannelID: "g-3", ChannelType: 1},
					},
				},
			},
		}
		plain, err := encodeNodePermissionBatchRPCRequest(req)
		if err != nil {
			t.Fatal(err)
		}
		owned, err := encodeNodePermissionBatchRPCRequestOwned(req)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(plain, owned.Bytes()) {
			t.Fatalf("owned permission request wire mismatch")
		}
		lease, _ := readpool.WithContext(context.Background())
		dec, err := decodeNodePermissionBatchRPCRequestWithLease(owned.Bytes(), lease)
		owned.Release()
		if err != nil {
			t.Fatal(err)
		}
		if len(dec.Groups) != 2 || len(dec.Groups[0].Reads) != 2 || dec.Groups[0].Reads[0].ChannelID != "g-1" || dec.Groups[1].Reads[0].ChannelID != "g-3" {
			t.Fatalf("unexpected decoded permission request: %+v", dec)
		}
		lease.Release()
	})

	t.Run("runtime meta batch request owned encode and leased decode", func(t *testing.T) {
		req := nodeRuntimeMetaBatchRPCRequest{
			Groups: []nodeRuntimeMetaBatchSlotRequest{
				{SlotID: 3, Keys: []metadb.ChannelKey{{ChannelID: "c-1", ChannelType: 2}, {ChannelID: "c-2", ChannelType: 1}}},
				{SlotID: 4, Keys: []metadb.ChannelKey{{ChannelID: "c-3", ChannelType: 2}}},
			},
		}
		plain, err := encodeNodeRuntimeMetaBatchRPCRequest(req)
		if err != nil {
			t.Fatal(err)
		}
		owned, err := encodeNodeRuntimeMetaBatchRPCRequestOwned(req)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(plain, owned.Bytes()) {
			t.Fatalf("owned runtime meta request wire mismatch")
		}
		lease, _ := readpool.WithContext(context.Background())
		dec, err := decodeNodeRuntimeMetaBatchRPCRequestWithLease(owned.Bytes(), lease)
		owned.Release()
		if err != nil {
			t.Fatal(err)
		}
		if len(dec.Groups) != 2 || dec.Groups[0].Keys[1].ChannelID != "c-2" || dec.Groups[1].Keys[0].ChannelID != "c-3" {
			t.Fatalf("unexpected decoded runtime meta request: %+v", dec)
		}
		lease.Release()
	})

	t.Run("message update request/response owned encode and leased decode", func(t *testing.T) {
		req := nodeMessageUpdateRPCRequest{
			Groups: []nodeMessageUpdateSlotRequest{
				{SlotID: 5, Reads: []metadb.MessageUpdateRead{
					{ChannelID: "u-ch-1", ChannelType: 2, IDs: []uint64{10, 20}},
					{ChannelID: "u-ch-2", ChannelType: 1, IDs: []uint64{30}},
				}},
			},
		}
		plain, err := encodeNodeMessageUpdateRPCRequest(req)
		if err != nil {
			t.Fatal(err)
		}
		owned, err := encodeNodeMessageUpdateRPCRequestOwned(req)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(plain, owned.Bytes()) {
			t.Fatalf("owned message update request wire mismatch")
		}
		lease, _ := readpool.WithContext(context.Background())
		decReq, err := decodeNodeMessageUpdateRPCRequestWithLease(owned.Bytes(), lease)
		owned.Release()
		if err != nil {
			t.Fatal(err)
		}
		if len(decReq.Groups) != 1 || len(decReq.Groups[0].Reads) != 2 || !slices.Equal(decReq.Groups[0].Reads[0].IDs, []uint64{10, 20}) {
			t.Fatalf("unexpected decoded message update request: %+v", decReq)
		}
		resp := nodeMessageUpdateRPCResponse{
			Groups: []nodeMessageUpdateSlotReply{
				{
					SlotID: 5,
					Status: rpcStatusOK,
					Pages: []metadb.MessageUpdatePage{
						{
							Updates: []metadb.MessageUpdate{
								{ChannelID: "u-ch-1", ChannelType: 2, MessageID: 10, MessageSeq: 1, Version: 2, UpdateSeq: 5, Payload: []byte("edited-body")},
							},
						},
						{},
					},
				},
			},
		}
		respWire, err := encodeNodeMessageUpdateRPCResponse(resp)
		if err != nil {
			t.Fatal(err)
		}
		decResp, err := decodeNodeMessageUpdateRPCResponseWithHintsLease(respWire, req.Groups, lease)
		if err != nil {
			t.Fatal(err)
		}
		if len(decResp.Groups) != 1 || len(decResp.Groups[0].Pages) != 2 || string(decResp.Groups[0].Pages[0].Updates[0].Payload) != "edited-body" {
			t.Fatalf("unexpected decoded message update response: %+v", decResp)
		}
		lease.Release()
	})
}

func BenchmarkDecodeNodeRuntimeMetaBatchRPCResponse80(b *testing.B) {
	const groups = 8
	const perGroup = 10
	keys := make([]metadb.ChannelKey, 0, groups*perGroup)
	slots := make([]runtimeMetaSlotSlice, groups)
	resp := nodeRuntimeMetaBatchRPCResponse{Groups: make([]nodeRuntimeMetaBatchSlotReply, groups)}
	for g := 0; g < groups; g++ {
		idxs := make([]int, perGroup)
		metas := make([]*metadb.ChannelRuntimeMeta, perGroup)
		for j := 0; j < perGroup; j++ {
			cid := fmt.Sprintf("rt_%02d_%02d", g, j)
			idx := len(keys)
			keys = append(keys, metadb.ChannelKey{ChannelID: cid, ChannelType: 2})
			idxs[j] = idx
			rm := metadb.NormalizeChannelRuntimeMeta(metadb.ChannelRuntimeMeta{
				ChannelID:       cid,
				ChannelType:     2,
				ChannelEpoch:    1,
				LeaderEpoch:     2,
				RouteGeneration: 3,
				Leader:          1,
				Replicas:        []uint64{1, 2, 3},
				ISR:             []uint64{1, 2, 3},
				MinISR:          2,
				Status:          1,
			})
			metas[j] = &rm
		}
		slots[g] = runtimeMetaSlotSlice{slotID: multiraft.SlotID(g + 1), indices: idxs}
		resp.Groups[g] = nodeRuntimeMetaBatchSlotReply{
			SlotID: uint64(g + 1),
			Status: rpcStatusOK,
			Metas:  metas,
		}
	}
	wire, err := encodeNodeRuntimeMetaBatchRPCResponse(resp)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("WithHints", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := decodeNodeRuntimeMetaBatchRPCResponseWithHints(wire, keys, slots); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("WithHintsLeased", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			lease, _ := readpool.WithContext(context.Background())
			if _, err := decodeNodeRuntimeMetaBatchRPCResponseWithHintsLease(wire, keys, slots, lease); err != nil {
				b.Fatal(err)
			}
			lease.Release()
		}
	})
}

func BenchmarkDecodeNodeMessageUpdateRPC60(b *testing.B) {
	const groups = 6
	const perGroup = 10
	req := nodeMessageUpdateRPCRequest{Groups: make([]nodeMessageUpdateSlotRequest, groups)}
	resp := nodeMessageUpdateRPCResponse{Groups: make([]nodeMessageUpdateSlotReply, groups)}
	for g := 0; g < groups; g++ {
		reads := make([]metadb.MessageUpdateRead, perGroup)
		pages := make([]metadb.MessageUpdatePage, perGroup)
		for j := 0; j < perGroup; j++ {
			cid := fmt.Sprintf("upd_%02d_%02d", g, j)
			reads[j] = metadb.MessageUpdateRead{
				ChannelID:   cid,
				ChannelType: 2,
				IDs:         []uint64{uint64(g*100 + j*3 + 1), uint64(g*100 + j*3 + 2), uint64(g*100 + j*3 + 3)},
			}
			pages[j] = metadb.MessageUpdatePage{}
		}
		req.Groups[g] = nodeMessageUpdateSlotRequest{SlotID: uint64(g + 1), Reads: reads}
		resp.Groups[g] = nodeMessageUpdateSlotReply{SlotID: uint64(g + 1), Status: rpcStatusOK, Pages: pages}
	}
	reqWire, err := encodeNodeMessageUpdateRPCRequest(req)
	if err != nil {
		b.Fatal(err)
	}
	respWire, err := encodeNodeMessageUpdateRPCResponse(resp)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("DecodeReq", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := decodeNodeMessageUpdateRPCRequest(reqWire); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("DecodeReqLeased", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			lease, _ := readpool.WithContext(context.Background())
			if _, err := decodeNodeMessageUpdateRPCRequestWithLease(reqWire, lease); err != nil {
				b.Fatal(err)
			}
			lease.Release()
		}
	})
	b.Run("DecodeRespWithHints", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := decodeNodeMessageUpdateRPCResponseWithHints(respWire, req.Groups); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("DecodeRespWithHintsLeased", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			lease, _ := readpool.WithContext(context.Background())
			if _, err := decodeNodeMessageUpdateRPCResponseWithHintsLease(respWire, req.Groups, lease); err != nil {
				b.Fatal(err)
			}
			lease.Release()
		}
	})
}

func BenchmarkValidateMembershipBatchRows200(b *testing.B) {
	keys := make([]metadb.ChannelKey, MembershipReadBatchMaxKeys)
	rows := make([]metadb.UserChannelMembership, MembershipReadBatchMaxKeys)
	for i := range keys {
		cid := fmt.Sprintf("ch-%03d", i)
		keys[i] = metadb.ChannelKey{ChannelID: cid, ChannelType: 2}
		rows[i] = metadb.UserChannelMembership{UID: "u1", ChannelID: cid, ChannelType: 2}
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if err := validateMembershipBatchRows("u1", keys, rows); err != nil {
			b.Fatal(err)
		}
	}
}
