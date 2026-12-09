package app

import (
	"context"
	"sync/atomic"
	"time"

	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	deliveryinfra "github.com/WuKongIM/WuKongIM/internal/infra/delivery"
	runtimewebhook "github.com/WuKongIM/WuKongIM/internal/runtime/webhook"
	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

type agentGroupStreamFinishOfflineAdapter struct {
	runtime      webhookEventRuntime
	uidBatchSize int
}

func (ad agentGroupStreamFinishOfflineAdapter) DispatchStreamFinishOffline(ctx context.Context, msg message.StreamFinishOfflineMessage) {
	if ad.runtime == nil || len(msg.OfflineUIDs) == 0 {
		return
	}
	batchSize := ad.uidBatchSize
	if batchSize <= 0 {
		batchSize = len(msg.OfflineUIDs)
	}
	base := msg.Base
	wm := runtimewebhook.Message{
		MessageID:         base.MessageID,
		MessageSeq:        base.MessageSeq,
		ChannelID:         base.ChannelID,
		ChannelType:       base.ChannelType,
		Setting:           base.Setting,
		Topic:             base.Topic,
		Expire:            base.Expire,
		FromUID:           base.FromUID,
		ClientMsgNo:       base.ClientMsgNo,
		ServerTimestampMS: int64(base.Timestamp) * 1000,
		Payload:           append([]byte(nil), msg.FinishPayload...),
		RedDot:            base.Flags.RedDot,
		SyncOnce:          base.Flags.SyncOnce,
	}
	for start := 0; start < len(msg.OfflineUIDs); start += batchSize {
		end := min(start+batchSize, len(msg.OfflineUIDs))
		ad.runtime.Offline(ctx, runtimewebhook.OfflineMessage{
			Message: wm,
			ToUIDs:  append([]string(nil), msg.OfflineUIDs[start:end]...),
		})
	}
}

// wireMessageEvents uses existing request admission/lifecycle rather than an
// asynchronous token queue. All fanouts finish inside the accepted API request.
func (a *App) wireMessageEvents(opts *message.Options) {
	if rt, ok := a.webhook.(webhookEventRuntime); ok && rt != nil {
		opts.StreamFinishOffline = agentGroupStreamFinishOfflineAdapter{
			runtime:      rt,
			uidBatchSize: a.cfg.Webhook.OfflineUIDBatchSize,
		}
	}
	if a.metrics != nil && a.metrics.AgentGroup != nil {
		opts.AgentGroupStreamFinishObserver = a.metrics.AgentGroup.ObserveStreamFinishWakeup
	}
	if opts.EventStore == nil || opts.LookupReader == nil || a.presence == nil || a.online == nil {
		return
	}
	subscribers, ok := a.cluster.(message.UpdateSubscribers)
	if !ok {
		return
	}
	peers, ok := a.cluster.(deliveryinfra.HintPeerCaller)
	if !ok {
		return
	}
	registrar, ok := a.cluster.(nodeRPCRegistrar)
	if !ok {
		return
	}
	events := &deliveryinfra.MessageEvents{Online: a.online, Presence: a.presence, Peers: peers, NodeID: a.cfg.NodeID}
	opts.EventNotifications = events
	opts.EventSubscribers = subscribers
	var last atomic.Int64
	opts.EventNotificationResult = func(err error) {
		if err != nil && a.logger != nil {
			now := time.Now().Unix()
			prev := last.Load()
			if now-prev >= 60 && last.CompareAndSwap(prev, now) {
				a.logger.Warn("stream online delivery incomplete; history remains authoritative", wklog.Event("internal.app.stream_event_delivery_incomplete"))
			}
		}
	}
	registrar.RegisterRPC(clusternet.RPCMessageEventDelivery, accessnode.MessageEventRPC{Writer: events})
}
