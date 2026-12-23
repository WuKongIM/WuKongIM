package app

import (
	"context"
	"testing"

	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	clusterinfra "github.com/WuKongIM/WuKongIM/internal/infra/cluster"
	runtimechannelappend "github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	clusterpkg "github.com/WuKongIM/WuKongIM/pkg/cluster"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
)

// TestPresenceAndDeliveryOwnedRPCWiringContract verifies that App composition
// wires OwnedResponseHandler for both PresenceAuthority and DeliveryPush RPC
// services while preserving trusted opcode cancellation/trace policies on
// PresenceAuthority and enabling Hotspot 8's opt-in zero-copy/count seams.
func TestPresenceAndDeliveryOwnedRPCWiringContract(t *testing.T) {
	cluster := &recoveryWiringCluster{newFakePresenceCluster(1, nil)}
	app, err := newTestApp(t,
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
	deliveryBatchHandler := cluster.registeredHandlers[accessnode.DeliveryPushBatchRPCServiceID]
	if _, ok := deliveryBatchHandler.(clusternet.OwnedResponseHandler); !ok {
		t.Fatalf("DeliveryPushBatchRPCServiceID handler %T does not implement OwnedResponseHandler", deliveryBatchHandler)
	}
	if app.deliveryRemoteClient == nil {
		t.Fatal("app.deliveryRemoteClient must be wired when cluster implements PresenceNode")
	}
	if !app.deliveryRemoteClient.DoesNotRetainDeliveryPayload() {
		t.Fatal("app.deliveryRemoteClient must report DoesNotRetainDeliveryPayload() == true")
	}
	nrDelivery, ok := any(app.onlineDelivery).(runtimechannelappend.NonRetainingDeliveryPayloadEnqueuer)
	if !ok || !nrDelivery.ReleasesDeliveryPayloads() {
		t.Fatal("app.onlineDelivery wired with DeliveryPushBatchClient must preserve ReleasesDeliveryPayloads() == true")
	}

	intoPusher, ok := any(app.onlineDelivery).(accessnode.OnlineDeliveryOwnerPushInto)
	if !ok {
		t.Fatalf("app.onlineDelivery (%T) does not implement accessnode.OnlineDeliveryOwnerPushInto", app.onlineDelivery)
	}
	if !intoPusher.SupportsBorrowedPayload() {
		t.Fatal("app.onlineDelivery wired with LocalSessionWriter must report SupportsBorrowedPayload() == true")
	}
	var _ runtimedelivery.RemoteOwnerCountPusher = accessnode.NewClient(cluster)
	var _ runtimedelivery.RemoteOwnerCountPusher = app.deliveryRemoteClient
	var _ accessnode.PresenceTargetBatchByteBufferAuthority = (*clusterinfra.PresenceDirectoryAuthority)(nil)

	if err := app.deliveryWorker.Start(context.Background()); err != nil {
		t.Fatalf("app.deliveryWorker.Start() error = %v", err)
	}
	stopApp := &App{
		started:              true,
		deliveryStarted:      true,
		deliveryWorker:       app.deliveryWorker,
		deliveryRemoteClient: app.deliveryRemoteClient,
		logger:               app.logger,
	}
	if err := stopApp.Stop(context.Background()); err != nil {
		t.Fatalf("stopApp.Stop() error = %v", err)
	}
	if stopApp.deliveryStarted {
		t.Fatal("App.Stop must clear deliveryStarted and close deliveryRemoteClient")
	}
	// Closing again is idempotent after App.Stop already closed deliveryRemoteClient.
	app.deliveryRemoteClient.Close()
}
