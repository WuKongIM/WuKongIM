package app

import (
	"context"
	"fmt"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	runtimewebhook "github.com/WuKongIM/WuKongIM/internal/runtime/webhook"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
)

type webhookEventRuntime interface {
	Notify(context.Context, runtimewebhook.Message)
	Offline(context.Context, runtimewebhook.OfflineMessage)
	OnlineStatus(context.Context, runtimewebhook.OnlineStatus)
	SessionStatus(context.Context, runtimewebhook.SessionStatus)
}

type webhookNotifyEnqueuer struct {
	runtime webhookEventRuntime
}

type webhookOfflineObserver struct {
	runtime      webhookEventRuntime
	uidBatchSize int
}

type webhookPresenceObserver struct {
	runtime webhookEventRuntime
}

type agentLoopLimitWebhookRuntime interface {
	AgentLoopLimit(context.Context, runtimewebhook.AgentLoopLimit)
}

type agentLoopLimitWebhookObserver struct {
	runtime agentLoopLimitWebhookRuntime
}

// ObserveAgentLoopLimitAlert forwards a rate-limited AgentGroup anti-loop soft-freeze alert
// into the opt-in webhook runtime.
func (o agentLoopLimitWebhookObserver) ObserveAgentLoopLimitAlert(ctx context.Context, alert channelappend.AgentLoopLimitAlert) {
	if o.runtime == nil {
		return
	}
	o.runtime.AgentLoopLimit(ctx, runtimewebhook.AgentLoopLimit{
		ChannelID:                alert.ChannelID,
		ChannelType:              alert.ChannelType,
		ParentChannelID:          alert.ParentChannelID,
		ParentChannelType:        alert.ParentChannelType,
		FromUID:                  alert.FromUID,
		ConsecutiveAgentTurns:    alert.ConsecutiveAgentTurns,
		EffectiveHop:             alert.EffectiveHop,
		MaxConsecutiveAgentTurns: alert.MaxConsecutiveAgentTurns,
		MaxHopDepth:              alert.MaxHopDepth,
		TraceID:                  alert.TraceID,
		OccurredAtMS:             alert.OccurredAtMS,
	})
}

type composedPersistAfterEnqueuer struct {
	left  channelappend.PersistAfterEnqueuer
	right channelappend.PersistAfterEnqueuer
}

type composedOfflineRecipientsObserver struct {
	pluginSingle channelappend.OfflineRecipientObserver
	pluginBatch  channelappend.OfflineRecipientsObserver
	webhookBatch channelappend.OfflineRecipientsObserver
}

type singleOfflineRecipientsObserver struct {
	// next receives one compatibility callback per UID in a canonical batch.
	next channelappend.OfflineRecipientObserver
}

func (a *App) wireWebhook() error {
	if err := a.wireBeforeSendWebhook(); err != nil {
		return err
	}
	if !a.cfg.Webhook.Enabled || a.webhook != nil {
		return nil
	}
	sender := runtimewebhook.NewHTTPSender(runtimewebhook.HTTPSenderOptions{
		Addr:    a.cfg.Webhook.HTTPAddr,
		Secret:  a.cfg.Webhook.Secret,
		Timeout: a.cfg.Webhook.RequestTimeout,
	})
	runtime, err := runtimewebhook.New(runtimewebhook.RuntimeOptions{
		Sender:              sender,
		QueueSize:           a.cfg.Webhook.QueueSize,
		Workers:             a.cfg.Webhook.Workers,
		NotifyBatchMaxItems: a.cfg.Webhook.NotifyBatchMaxItems,
		NotifyBatchMaxWait:  a.cfg.Webhook.NotifyBatchMaxWait,
		OnlineBatchMaxItems: a.cfg.Webhook.OnlineBatchMaxItems,
		OnlineBatchMaxWait:  a.cfg.Webhook.OnlineBatchMaxWait,
		OfflineUIDBatchSize: a.cfg.Webhook.OfflineUIDBatchSize,
		RequestTimeout:      a.cfg.Webhook.RequestTimeout,
		RetryMaxAttempts:    a.cfg.Webhook.RetryMaxAttempts,
		FocusEvents:         a.cfg.Webhook.FocusEvents,
		Goroutines:          a.goroutines,
	})
	if err != nil {
		return fmt.Errorf("internal/app: create webhook runtime: %w", err)
	}
	a.webhook = runtime
	a.webhookNotify = webhookNotifyEnqueuer{runtime: runtime}
	a.webhookOffline = webhookOfflineObserver{runtime: runtime, uidBatchSize: a.cfg.Webhook.OfflineUIDBatchSize}
	a.webhookPresence = webhookPresenceObserver{runtime: runtime}
	a.webhookAgentLoop = agentLoopLimitWebhookObserver{runtime: runtime}
	return nil
}

// DoesNotRetainPersistAfterPayload reports that webhookNotifyEnqueuer copies
// event.Payload synchronously in webhookMessageFromCommitted before enqueueing.
func (e webhookNotifyEnqueuer) DoesNotRetainPersistAfterPayload() bool {
	return true
}

func (e webhookNotifyEnqueuer) EnqueuePersistAfter(ctx context.Context, event channelappend.CommittedEnvelope) {
	if e.runtime == nil {
		return
	}
	e.runtime.Notify(ctx, webhookMessageFromCommitted(event))
}

// ClonesOfflineRecipientUIDs reports that webhookOfflineObserver copies each
// ToUIDs sub-batch before enqueueing to the webhook runtime.
func (o webhookOfflineObserver) ClonesOfflineRecipientUIDs() bool {
	return true
}

// ClonesOfflinePayload reports that webhookOfflineObserver copies event.Event.Payload
// synchronously in webhookMessageFromCommitted before enqueueing.
func (o webhookOfflineObserver) ClonesOfflinePayload() bool {
	return true
}

func (o webhookOfflineObserver) ObserveOfflineRecipients(ctx context.Context, event channelappend.OfflineRecipientsEvent) {
	if o.runtime == nil || len(event.UIDs) == 0 {
		return
	}
	batchSize := o.uidBatchSize
	if batchSize <= 0 || batchSize > len(event.UIDs) {
		batchSize = len(event.UIDs)
	}
	message := webhookMessageFromCommitted(event.Event)
	for start := 0; start < len(event.UIDs); start += batchSize {
		end := start + batchSize
		if end > len(event.UIDs) {
			end = len(event.UIDs)
		}
		o.runtime.Offline(ctx, runtimewebhook.OfflineMessage{
			Message: message,
			ToUIDs:  append([]string(nil), event.UIDs[start:end]...),
		})
	}
}

func (o webhookOfflineObserver) ObserveOfflineRecipient(ctx context.Context, event channelappend.OfflineRecipientEvent) {
	if event.UID == "" {
		return
	}
	o.ObserveOfflineRecipients(ctx, channelappend.OfflineRecipientsEvent{
		Event: event.Event,
		UIDs:  []string{event.UID},
	})
}

func (o webhookPresenceObserver) ObserveOnlineStatus(ctx context.Context, event presence.OnlineStatusEvent) error {
	if o.runtime == nil {
		return nil
	}
	o.runtime.OnlineStatus(ctx, runtimewebhook.OnlineStatus{Value: event.Value})
	o.runtime.SessionStatus(ctx, runtimewebhook.SessionStatus{
		UID:               event.UID,
		DeviceFlag:        event.DeviceFlag,
		DeviceID:          event.DeviceID,
		SessionID:         event.SessionID,
		NodeID:            event.OwnerNodeID,
		Online:            event.Online,
		DeviceOnlineCount: event.DeviceOnlineCount,
		TotalOnlineCount:  event.TotalOnlineCount,
		CloseReason:       event.CloseReason,
		ReasonCode:        event.ReasonCode,
		Reason:            event.Reason,
		TimestampMS:       event.TimestampUnixMS,
	})
	return nil
}

func composePersistAfterEnqueuers(left, right channelappend.PersistAfterEnqueuer) channelappend.PersistAfterEnqueuer {
	if left == nil {
		return right
	}
	if right == nil {
		return left
	}
	return composedPersistAfterEnqueuer{left: left, right: right}
}

type nonRetainingPersistAfterPayload interface {
	DoesNotRetainPersistAfterPayload() bool
}

func (e composedPersistAfterEnqueuer) DoesNotRetainPersistAfterPayload() bool {
	l, okL := e.left.(nonRetainingPersistAfterPayload)
	r, okR := e.right.(nonRetainingPersistAfterPayload)
	return okL && okR && l.DoesNotRetainPersistAfterPayload() && r.DoesNotRetainPersistAfterPayload()
}

func (e composedPersistAfterEnqueuer) EnqueuePersistAfter(ctx context.Context, event channelappend.CommittedEnvelope) {
	e.left.EnqueuePersistAfter(ctx, event)
	e.right.EnqueuePersistAfter(ctx, event)
}

func composeOfflineRecipientObservers(
	pluginSingle channelappend.OfflineRecipientObserver,
	webhookBatch channelappend.OfflineRecipientsObserver,
) channelappend.OfflineRecipientsObserver {
	if pluginSingle == nil {
		return webhookBatch
	}
	pluginBatch, _ := pluginSingle.(channelappend.OfflineRecipientsObserver)
	if webhookBatch == nil {
		if pluginBatch != nil {
			return pluginBatch
		}
		return singleOfflineRecipientsObserver{next: pluginSingle}
	}
	return composedOfflineRecipientsObserver{
		pluginSingle: pluginSingle,
		pluginBatch:  pluginBatch,
		webhookBatch: webhookBatch,
	}
}

func (o singleOfflineRecipientsObserver) ClonesOfflineRecipientUIDs() bool {
	return true
}

func (o singleOfflineRecipientsObserver) ClonesOfflinePayload() bool {
	nr, ok := o.next.(nonRetainingOfflinePayload)
	return ok && nr.ClonesOfflinePayload()
}

func (o singleOfflineRecipientsObserver) ObserveOfflineRecipients(ctx context.Context, event channelappend.OfflineRecipientsEvent) {
	for _, uid := range event.UIDs {
		o.next.ObserveOfflineRecipient(ctx, channelappend.OfflineRecipientEvent{Event: event.Event, UID: uid})
	}
}

func (o composedOfflineRecipientsObserver) ClonesOfflineRecipientUIDs() bool {
	webhookNR, ok := o.webhookBatch.(nonRetainingOfflineRecipientUIDs)
	if !ok || !webhookNR.ClonesOfflineRecipientUIDs() {
		return false
	}
	if o.pluginBatch != nil {
		pluginNR, ok := o.pluginBatch.(nonRetainingOfflineRecipientUIDs)
		return ok && pluginNR.ClonesOfflineRecipientUIDs()
	}
	// Per-UID loop passes scalar strings only and never retains event.UIDs.
	return true
}

func (o composedOfflineRecipientsObserver) ClonesOfflinePayload() bool {
	webhookNR, ok := o.webhookBatch.(nonRetainingOfflinePayload)
	if !ok || !webhookNR.ClonesOfflinePayload() {
		return false
	}
	if o.pluginBatch != nil {
		pluginNR, ok := o.pluginBatch.(nonRetainingOfflinePayload)
		return ok && pluginNR.ClonesOfflinePayload()
	}
	pluginNR, ok := o.pluginSingle.(nonRetainingOfflinePayload)
	return ok && pluginNR.ClonesOfflinePayload()
}

func (o composedOfflineRecipientsObserver) ObserveOfflineRecipients(ctx context.Context, event channelappend.OfflineRecipientsEvent) {
	o.webhookBatch.ObserveOfflineRecipients(ctx, event)
	if o.pluginBatch != nil {
		o.pluginBatch.ObserveOfflineRecipients(ctx, event)
		return
	}
	for _, uid := range event.UIDs {
		o.pluginSingle.ObserveOfflineRecipient(ctx, channelappend.OfflineRecipientEvent{
			Event: event.Event,
			UID:   uid,
		})
	}
}

func webhookMessageFromCommitted(event channelappend.CommittedEnvelope) runtimewebhook.Message {
	return runtimewebhook.Message{
		MessageID:         event.MessageID,
		MessageSeq:        event.MessageSeq,
		ChannelID:         event.ChannelID,
		ChannelType:       event.ChannelType,
		Setting:           event.Setting,
		Topic:             event.Topic,
		Expire:            event.Expire,
		SourceID:          event.SenderNodeID,
		FromUID:           event.FromUID,
		ClientMsgNo:       event.ClientMsgNo,
		ServerTimestampMS: event.ServerTimestampMS,
		Payload:           append([]byte(nil), event.Payload...),
		RedDot:            event.RedDot,
		SyncOnce:          event.SyncOnce,
	}
}
