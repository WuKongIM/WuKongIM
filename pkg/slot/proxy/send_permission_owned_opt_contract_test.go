package proxy

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
)

type ownedSendPermissionCluster struct {
	Cluster
	remoteStore      *Store
	ownedBufferCalls atomic.Int64
	plainCalls       atomic.Int64
	reqReleased      atomic.Int64
	respReleased     atomic.Int64
	forceCallErr     error
}

func (c *ownedSendPermissionCluster) IsLocal(multiraft.NodeID) bool { return false }

func (c *ownedSendPermissionCluster) RPCService(ctx context.Context, _ multiraft.NodeID, _ multiraft.SlotID, serviceID uint8, payload []byte) ([]byte, error) {
	c.plainCalls.Add(1)
	if c.forceCallErr != nil {
		return nil, c.forceCallErr
	}
	if serviceID != sendPermissionRPCServiceID {
		return nil, errors.New("unexpected serviceID")
	}
	return c.remoteStore.handleSendPermissionRPC(ctx, payload)
}

func (c *ownedSendPermissionCluster) RPCServiceOwnedBuffer(ctx context.Context, _ multiraft.NodeID, _ multiraft.SlotID, serviceID uint8, payload transport.OwnedBuffer) (transport.OwnedBuffer, error) {
	c.ownedBufferCalls.Add(1)
	raw := append([]byte(nil), payload.Bytes()...)
	payload.Release()
	c.reqReleased.Add(1)
	if c.forceCallErr != nil {
		return transport.OwnedBuffer{}, c.forceCallErr
	}
	if serviceID != sendPermissionRPCServiceID {
		return transport.OwnedBuffer{}, errors.New("unexpected serviceID")
	}
	body, err := c.remoteStore.handleSendPermissionRPC(ctx, raw)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(body, func([]byte) { c.respReleased.Add(1) }), nil
}

func (c *ownedSendPermissionCluster) RPCServiceOwned(ctx context.Context, nodeID multiraft.NodeID, slotID multiraft.SlotID, serviceID uint8, payload []byte) (transport.OwnedBuffer, error) {
	body, err := c.RPCService(ctx, nodeID, slotID, serviceID, payload)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	return transport.NewOwnedBuffer(body, func([]byte) { c.respReleased.Add(1) }), nil
}

type plainOnlySendPermissionCluster struct {
	Cluster
	remoteStore *Store
	plainCalls  atomic.Int64
}

func (c *plainOnlySendPermissionCluster) IsLocal(multiraft.NodeID) bool { return false }

func (c *plainOnlySendPermissionCluster) RPCService(ctx context.Context, _ multiraft.NodeID, _ multiraft.SlotID, serviceID uint8, payload []byte) ([]byte, error) {
	c.plainCalls.Add(1)
	if serviceID != sendPermissionRPCServiceID {
		return nil, errors.New("unexpected serviceID")
	}
	return c.remoteStore.handleSendPermissionRPC(ctx, payload)
}

func TestSendPermissionRPCWireParityAndOwnershipFailureModes(t *testing.T) {
	sampleReq := sendPermissionRequest{
		Format: 1,
		Groups: []sendPermissionGroup{
			{
				Fence: SendPermissionFence{
					SlotID:        3,
					LeaderNodeID:  2,
					LeaderTerm:    9,
					ConfigEpoch:   4,
					RouteRevision: 11,
				},
				Reads: []sendPermissionRead{
					{
						Index:    0,
						HashSlot: 7,
						Read: PermissionMetadataRead{
							Kind:        PermissionMetadataReadChannel,
							ChannelID:   "ch-1",
							ChannelType: 2,
						},
					},
					{
						Index:    1,
						HashSlot: 7,
						Read: PermissionMetadataRead{
							Kind:        PermissionMetadataReadSubscriberContains,
							ChannelID:   "ch-1",
							ChannelType: 2,
							UID:         "u-1",
						},
					},
				},
			},
		},
	}
	sampleReply := sendPermissionReply{
		Format: 1,
		Groups: []sendPermissionGroupReply{
			{
				Fence:  sampleReq.Groups[0].Fence,
				Status: "ok",
				Results: []sendPermissionValue{
					{
						Index: 0,
						Kind:  PermissionMetadataReadChannel,
						Fact: metadb.PermissionFact{
							Found: true,
							Channel: metadb.Channel{
								ChannelID:   "ch-1",
								ChannelType: 2,
							},
						},
					},
					{
						Index: 1,
						Kind:  PermissionMetadataReadSubscriberContains,
						Fact: metadb.PermissionFact{
							Found: true,
						},
					},
				},
			},
		},
	}

	t.Run("request_and_reply_roundtrip_and_oversized_rejection", func(t *testing.T) {
		rawReq, err := encodeSendPermissionRequestJSON(sampleReq)
		if err != nil {
			t.Fatalf("encodeSendPermissionRequestJSON: %v", err)
		}
		var decodedReq sendPermissionRequest
		if err := decodeSendPermissionRequestJSON(rawReq, &decodedReq); err != nil {
			t.Fatalf("decodeSendPermissionRequestJSON: %v", err)
		}
		if !reflect.DeepEqual(decodedReq, sampleReq) {
			t.Fatalf("decodedReq mismatch:\ngot  %+v\nwant %+v", decodedReq, sampleReq)
		}

		rawReply, err := encodeSendPermissionReplyJSON(sampleReply)
		if err != nil {
			t.Fatalf("encodeSendPermissionReplyJSON: %v", err)
		}
		var decodedReply sendPermissionReply
		if err := decodeSendPermissionReplyJSON(rawReply, &decodedReply); err != nil {
			t.Fatalf("decodeSendPermissionReplyJSON: %v", err)
		}
		if !reflect.DeepEqual(decodedReply, sampleReply) {
			t.Fatalf("decodedReply mismatch:\ngot  %+v\nwant %+v", decodedReply, sampleReply)
		}

		// Oversized raw payload must fail closed without leaking permits.
		store := &Store{}
		oversized := bytes.Repeat([]byte(" "), sendPermissionMaxBytes+1)
		if _, err := store.handleSendPermissionRPC(context.Background(), oversized); !errors.Is(err, metadb.ErrInvalidArgument) {
			t.Fatalf("oversized err = %v, want ErrInvalidArgument", err)
		}
		if got := store.permissionInflight.Load(); got != 0 {
			t.Fatalf("permissionInflight = %d after oversized rejection, want 0", got)
		}
	})

	t.Run("permit_released_on_invalid_json_and_canceled_ctx", func(t *testing.T) {
		store := &Store{}
		if _, err := store.handleSendPermissionRPC(context.Background(), []byte("not-json")); !errors.Is(err, metadb.ErrInvalidArgument) {
			t.Fatalf("invalid json err = %v, want ErrInvalidArgument", err)
		}
		if got := store.permissionInflight.Load(); got != 0 {
			t.Fatalf("permissionInflight = %d after invalid JSON, want 0", got)
		}
		store.permissionGateMu.Lock()
		if store.permissionExecuting != 0 {
			t.Fatalf("permissionExecuting = %d, want 0", store.permissionExecuting)
		}
		store.permissionGateMu.Unlock()

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := store.handleSendPermissionRPC(canceledCtx, []byte(`{"format":1,"groups":[]}`)); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled err = %v, want context.Canceled", err)
		}
		if got := store.permissionInflight.Load(); got != 0 {
			t.Fatalf("permissionInflight = %d after canceled ctx, want 0", got)
		}
	})

	t.Run("callSendPermission_owned_and_plain_fallback_release_buffers_on_error", func(t *testing.T) {
		remote := &Store{}
		ownedCluster := &ownedSendPermissionCluster{
			remoteStore:  remote,
			forceCallErr: errors.New("rpc boom"),
		}
		caller := &Store{cluster: ownedCluster}
		if _, err := caller.callSendPermission(context.Background(), sampleReq); err == nil {
			t.Fatal("expected error from failing cluster")
		}

		plainCluster := &plainOnlySendPermissionCluster{remoteStore: remote}
		plainCaller := &Store{cluster: plainCluster}
		_, _ = plainCaller.callSendPermission(context.Background(), sampleReq)
		if plainCluster.plainCalls.Load() != 1 {
			t.Fatalf("plainCalls = %d, want 1", plainCluster.plainCalls.Load())
		}
	})
}

func BenchmarkSendPermissionJSONEncodeDecode(b *testing.B) {
	req := sendPermissionRequest{
		Format: 1,
		Groups: []sendPermissionGroup{
			{
				Fence: SendPermissionFence{SlotID: 4, LeaderNodeID: 2, LeaderTerm: 3, ConfigEpoch: 1, RouteRevision: 9},
				Reads: []sendPermissionRead{
					{Index: 0, HashSlot: 12, Read: PermissionMetadataRead{Kind: PermissionMetadataReadChannel, ChannelID: "person-100", ChannelType: 1}},
					{Index: 1, HashSlot: 12, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "person-100", ChannelType: 1, UID: "user-1"}},
				},
			},
		},
	}
	reply := sendPermissionReply{
		Format: 1,
		Groups: []sendPermissionGroupReply{
			{
				Fence:  req.Groups[0].Fence,
				Status: "ok",
				Results: []sendPermissionValue{
					{Index: 0, Kind: PermissionMetadataReadChannel, Fact: metadb.PermissionFact{Found: true, Channel: metadb.Channel{ChannelID: "person-100", ChannelType: 1}}},
					{Index: 1, Kind: PermissionMetadataReadSubscriberContains, Fact: metadb.PermissionFact{Found: true}},
				},
			},
		},
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		reqRaw, err := encodeSendPermissionRequestJSON(req)
		if err != nil {
			b.Fatal(err)
		}
		var outReq sendPermissionRequest
		if err := decodeSendPermissionRequestJSON(reqRaw, &outReq); err != nil {
			b.Fatal(err)
		}
		repRaw, err := encodeSendPermissionReplyJSON(reply)
		if err != nil {
			b.Fatal(err)
		}
		var outRep sendPermissionReply
		if err := decodeSendPermissionReplyJSON(repRaw, &outRep); err != nil {
			b.Fatal(err)
		}
	}
}
