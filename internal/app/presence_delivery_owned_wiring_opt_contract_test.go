package app

import (
	"testing"

	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	clusterpkg "github.com/WuKongIM/WuKongIM/pkg/cluster"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
)

// TestPresenceAndDeliveryOwnedRPCWiringContract verifies that App composition
// wires OwnedResponseHandler for both PresenceAuthority and DeliveryPush RPC
// services while preserving trusted opcode cancellation/trace policies on
// PresenceAuthority.
func TestPresenceAndDeliveryOwnedRPCWiringContract(t *testing.T) {
	cluster := &recoveryWiringCluster{newFakePresenceCluster(1, nil)}
	_, err := newTestApp(t,
		Config{
			Cluster:  clusterpkg.Config{NodeID: 1},
			Delivery: DeliveryConfig{Enabled: true},
		},
		WithCluster(cluster),
		WithGateway(&fakeGateway{calls: &[]string{}}),
	)
	if err != nil {
		t.Fatalf("newTestApp() error = %v", err)
	}

	presenceHandler := cluster.registeredHandlers[accessnode.PresenceAuthorityRPCServiceID]
	if _, ok := presenceHandler.(clusternet.OwnedResponseHandler); !ok {
		t.Fatalf("PresenceAuthorityRPCServiceID handler %T does not implement OwnedResponseHandler", presenceHandler)
	}
	policy, ok := presenceHandler.(interface{ CancelRunningFor([]byte) bool })
	if !ok {
		t.Fatalf("PresenceAuthorityRPCServiceID handler %T lost CancelRunningFor policy", presenceHandler)
	}
	if !policy.CancelRunningFor([]byte{'W', 'K', 'V', 'P', 2, 8}) || policy.CancelRunningFor([]byte{'W', 'K', 'V', 'P', 2, 1}) {
		t.Fatal("PresenceAuthorityRPCServiceID CancelRunningFor policy mismatch")
	}
	if _, ok := presenceHandler.(interface{ TraceOperationFor([]byte) uint8 }); !ok {
		t.Fatalf("PresenceAuthorityRPCServiceID handler %T lost TraceOperationFor declaration", presenceHandler)
	}

	deliveryHandler := cluster.registeredHandlers[accessnode.DeliveryPushRPCServiceID]
	if _, ok := deliveryHandler.(clusternet.OwnedResponseHandler); !ok {
		t.Fatalf("DeliveryPushRPCServiceID handler %T does not implement OwnedResponseHandler", deliveryHandler)
	}
}
