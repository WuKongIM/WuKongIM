package clusternet

import (
	"testing"
)

// TestTransportServerRecycleExecContextPolicyContract verifies that
// TransportServer enables RecycleExecContext only for explicitly audited
// synchronous non-retaining services and keeps it disabled by default for
// non-audited or potentially context-retaining mutation services.
func TestTransportServerRecycleExecContextPolicyContract(t *testing.T) {
	srv := NewTransportServer(TransportServerConfig{NodeID: 1})
	defer srv.Stop()

	audited := []uint8{
		MsgSlotRaft,
		MsgSlotRaftBatch,
		RPCControlRaft,
		RPCChannelAuthoritySend,
		RPCChannelQuorumExchange,
		RPCChannelQuorumExchangeCompact,
		RPCNodeSendPermissions,
		RPCNodeSendPermissionsBinary,
		RPCNodeMessageUpdates,
		RPCNodePermissionMetadataBatch,
		RPCNodeRuntimeMetadataBatch,
		RPCSlotChannelMetadata,
		RPCSlotRuntimeMetadata,
		RPCSlotStatus,
		RPCPresenceAuthority,
		RPCDeliveryPush,
		RPCDeliveryPushBatch,
		RPCChannelLastVisible,
		RPCChannelConversationHeads,
		RPCChannelCommittedReads,
	}
	for _, id := range audited {
		opts := srv.serviceOptions(id)
		if !opts.RecycleExecContext {
			t.Fatalf("audited service %d (%s) RecycleExecContext = false, want true", id, opts.Alias)
		}
	}

	conservative := []uint8{
		RPCChannelAppend,
		RPCChannelAppendBatch,
		RPCSlotForwardPropose,
		RPCControlWrite,
		250, // unknown service ID
	}
	for _, id := range conservative {
		opts := srv.serviceOptions(id)
		if opts.RecycleExecContext {
			t.Fatalf("non-audited service %d (%s) RecycleExecContext = true, want false", id, opts.Alias)
		}
	}
}
