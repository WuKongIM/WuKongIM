package clusternet

import (
	"context"
	"testing"
)

// TestServiceShardKeyTrafficClassIsolationOptContract verifies that hot
// steady-state foreground RPCs coalesce onto one shared PriorityRPC socket per
// peer while keeping Raft consensus, bulk pulls, control/propose traffic, and
// large admin/backup/history RPCs strictly isolated on disjoint pool slots.
func TestServiceShardKeyTrafficClassIsolationOptContract(t *testing.T) {
	pool := uint64(defaultTransportPoolSize)

	raftServices := []uint8{MsgSlotRaft, MsgSlotRaftBatch, RPCControlRaft}
	for _, id := range raftServices {
		if got := serviceShardKey(id) % pool; got != 0 {
			t.Fatalf("raft service %d mapped to slot %d, want 0", id, got)
		}
	}

	bulkServices := []uint8{RPCChannelPull, RPCChannelPullBatch}
	for _, id := range bulkServices {
		if got := serviceShardKey(id) % pool; got != 1 {
			t.Fatalf("bulk service %d mapped to slot %d, want 1", id, got)
		}
	}

	controlServices := []uint8{
		RPCChannelAck, RPCChannelPullHint, RPCChannelPullHintBatch, RPCChannelNotify,
		RPCSlotForwardPropose, RPCControlStateSync, RPCControlReportNode,
		RPCControlReportSlots, RPCControlTaskResult, RPCControlWrite,
		RPCSlotStatus, RPCNodeLifecycle,
	}
	for _, id := range controlServices {
		if got := serviceShardKey(id) % pool; got != 2 {
			t.Fatalf("control service %d mapped to slot %d, want 2", id, got)
		}
	}

	hotRPCServices := []uint8{
		RPCChannelAppend, RPCChannelAppendBatch,
		RPCChannelAuthoritySend, RPCChannelQuorumExchange, RPCChannelQuorumExchangeCompact,
		RPCDeliveryPush, RPCDeliveryPushBatch, RPCPresenceAuthority, RPCPresenceOwner,
		RPCNodeSendPermissions, RPCNodeSendPermissionsBinary, RPCSlotPermissionMetadataBatch,
		RPCSlotChannelMetadata, RPCSlotRuntimeMetadata,
		RPCSlotUserMembership, RPCSlotIdentityMetadata,
		RPCSlotSubscriberMetadata, RPCMessageUpdateHint,
		RPCMessageEventDelivery,
	}
	for _, id := range hotRPCServices {
		if got := serviceShardKey(id) % pool; got != 3 {
			t.Fatalf("hot RPC service %d mapped to slot %d, want 3", id, got)
		}
	}

	heavyOrAdminServices := []uint8{
		RPCScheduledBackupSlot, RPCScheduledBackupMessages, RPCScheduledBackupRestore,
		RPCOpsMCP, RPCManagerLogs, RPCManagerChannels, RPCChannelCommittedReads,
	}
	for _, id := range heavyOrAdminServices {
		if got := serviceShardKey(id) % pool; got < 4 {
			t.Fatalf("heavy/admin service %d collided with reserved slot %d (want >= 4)", id, got)
		}
	}

	// End-to-end verification: calling all five steady-state hot RPCs opens
	// exactly 1 outbound connection per peer under default PoolSize = 16.
	server := NewTransportServer(TransportServerConfig{NodeID: 2})
	for _, id := range []uint8{
		RPCDeliveryPush, RPCChannelAuthoritySend, RPCPresenceAuthority,
		RPCChannelQuorumExchange, RPCNodeSendPermissions,
	} {
		server.Register(id, HandlerFunc(func(_ context.Context, payload []byte) ([]byte, error) {
			return payload, nil
		}))
	}
	if err := server.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("server.Start: %v", err)
	}
	defer server.Stop()

	discovery := NewDiscovery()
	discovery.Update([]NodeAddress{{NodeID: 2, Addr: server.Addr()}})
	client := NewTransportClient(TransportClientConfig{NodeID: 1, Discovery: discovery})
	defer client.Stop()

	for _, id := range []uint8{
		RPCDeliveryPush, RPCChannelAuthoritySend, RPCPresenceAuthority,
		RPCChannelQuorumExchange, RPCNodeSendPermissions,
	} {
		got, err := client.Call(context.Background(), 2, id, []byte("ok"))
		if err != nil || string(got) != "ok" {
			t.Fatalf("Call(service=%d) = (%q, %v), want (\"ok\", nil)", id, got, err)
		}
	}
	if conns := client.Stats().Connections; conns != 1 {
		t.Fatalf("outbound peer connections for 5 hot RPC services = %d, want 1", conns)
	}
}
