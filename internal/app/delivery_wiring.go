package app

import (
	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	clusterinfra "github.com/WuKongIM/WuKongIM/internal/infra/cluster"
	deliveryinfra "github.com/WuKongIM/WuKongIM/internal/infra/delivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
)

func (a *App) wireDelivery() {
	if !a.cfg.Delivery.Enabled || a.onlineDelivery != nil {
		return
	}
	localNodeID := a.cfg.Cluster.NodeID
	if localNodeID == 0 {
		localNodeID = a.cfg.NodeID
	}
	var remote runtimedelivery.RemoteOwnerPusher
	if presenceNode, ok := a.cluster.(clusterinfra.PresenceNode); ok {
		localNodeID = presenceNode.NodeID()
		deliveryRemote := accessnode.NewDeliveryPushBatchClient(presenceNode, accessnode.DeliveryPushBatchOptions{
			Goroutines: a.goroutines,
		})
		a.deliveryRemoteClient = deliveryRemote
		remote = deliveryRemote
	}
	offlineBatch := composeOfflineRecipientObservers(a.pluginReceive, a.webhookOffline)
	var offlineObserver runtimedelivery.OfflineRecipientsObserver
	if offlineBatch != nil {
		offlineObserver = onlineDeliveryOfflineObserver{next: offlineBatch}
	}
	observer := a.onlineDeliveryObserver()
	runtime := runtimedelivery.NewRuntime(runtimedelivery.RuntimeOptions{
		LocalNodeID:               localNodeID,
		Presence:                  deliveryinfra.NewPresenceResolver(a.presence),
		RemoteOwnerPusher:         remote,
		SessionWriter:             deliveryinfra.NewLocalSessionWriter(deliveryinfra.LocalSessionWriterOptions{CommandChannelSuffix: a.cfg.Message.CMDChannelSuffix, Online: a.online, Logger: a.logger.Named("delivery.owner")}),
		OfflineRecipientsObserver: offlineObserver,
		QueueSize:                 a.cfg.Delivery.EventQueueSize,
		Workers:                   a.cfg.Delivery.RecipientWorkerConcurrency,
		MaxPlanRecipients:         a.cfg.Delivery.PushBatchSize,
		OwnerPushBatchSize:        a.cfg.Delivery.PushBatchSize,
		RetryMaxAttempts:          defaultDeliveryRetryMaxAttempts,
		RetryInitialBackoff:       defaultDeliveryRetryBackoff,
		RetryMaxBackoff:           defaultDeliveryRetryBackoff,
		PendingAckTTL:             a.cfg.Delivery.PendingAckTTL,
		Observer:                  observer,
		AckObserver:               observer,
		AckBatchObserver:          observer,
		Goroutines:                a.goroutines,
		Acks: runtimedelivery.NewAckTracker(runtimedelivery.AckTrackerOptions{
			MaxPendingPerSession: a.cfg.Delivery.PendingAckMaxPerSession,
		}),
	})
	a.onlineDelivery = runtime
	a.deliveryWorker = runtime
	if presenceNode, ok := a.cluster.(clusterinfra.PresenceNode); ok {
		adapter := accessnode.New(accessnode.Options{
			Delivery: accessnode.AdaptOnlineDeliveryOwnerPush(runtime),
			Logger:   a.logger.Named("node"),
		})
		presenceNode.RegisterRPC(accessnode.DeliveryPushRPCServiceID, clusternet.OwnedHandler{
			Fallback: adapter.HandleDeliveryPushRPC,
			Owned:    adapter.HandleDeliveryPushRPCOwned,
		})
		presenceNode.RegisterRPC(accessnode.DeliveryPushBatchRPCServiceID, clusternet.OwnedHandler{
			Fallback: adapter.HandleDeliveryPushBatchRPC,
			Owned:    adapter.HandleDeliveryPushBatchRPCOwned,
		})
	}
}
