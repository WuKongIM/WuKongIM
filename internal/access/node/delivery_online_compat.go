package node

import (
	"context"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
)

// OnlineDeliveryOwnerPush accepts canonical owner pushes through the versioned
// wire codec, retaining the original layout for version-one envelopes.
type OnlineDeliveryOwnerPush interface {
	PushOwner(context.Context, onlinedelivery.OwnerPush) (onlinedelivery.OwnerPushResult, error)
}

// OnlineDeliveryOwnerPushInto is an optional extension of
// OnlineDeliveryOwnerPush that reuses caller-provided result slices and never
// retains push.Routes after returning. When SupportsBorrowedPayload returns
// true, Event.Payload and Event.PublicationMetadata may borrow read-only slices
// from the inbound RPC payload for the duration of the synchronous call.
type OnlineDeliveryOwnerPushInto interface {
	OnlineDeliveryOwnerPush
	PushOwnerInto(context.Context, onlinedelivery.OwnerPush, *onlinedelivery.OwnerPushResult) error
	SupportsBorrowedPayload() bool
}

type onlineDeliveryOwnerPushAdapter struct {
	push OnlineDeliveryOwnerPush
}

// AdaptOnlineDeliveryOwnerPush exposes a canonical owner pusher through the
// existing server-side port without losing extended publication content.
func AdaptOnlineDeliveryOwnerPush(push OnlineDeliveryOwnerPush) DeliveryOwnerPush {
	if push == nil {
		return nil
	}
	return &onlineDeliveryOwnerPushAdapter{push: push}
}

func (a *onlineDeliveryOwnerPushAdapter) Push(
	ctx context.Context,
	cmd runtimedelivery.PushCommand,
) (runtimedelivery.PushResult, error) {
	result, err := a.push.PushOwner(ctx, onlineDeliveryPushFromLegacy(cmd))
	return legacyDeliveryResultFromOnline(result), err
}

func (a *onlineDeliveryOwnerPushAdapter) onlineDeliveryOwnerPush() OnlineDeliveryOwnerPush {
	return a.push
}

func onlineDeliveryPushFromLegacy(cmd runtimedelivery.PushCommand) onlinedelivery.OwnerPush {
	return onlinedelivery.OwnerPush{
		OwnerNodeID: cmd.OwnerNodeID,
		Event:       onlineDeliveryEnvelopeFromLegacy(cmd.Envelope),
		Routes:      onlineDeliveryRoutesFromLegacy(cmd.Routes),
	}
}

func legacyDeliveryPushFromOnline(push onlinedelivery.OwnerPush) runtimedelivery.PushCommand {
	return runtimedelivery.PushCommand{
		OwnerNodeID: push.OwnerNodeID,
		Envelope:    legacyDeliveryEnvelopeFromOnline(push.Event),
		Routes:      legacyDeliveryRoutesFromOnline(push.Routes),
	}
}

func onlineDeliveryEnvelopeFromLegacy(env runtimedelivery.Envelope) channelappendcontract.CommittedEnvelope {
	return channelappendcontract.CommittedEnvelope{
		MessageID:           env.MessageID,
		MessageSeq:          env.MessageSeq,
		ChannelID:           env.ChannelID,
		ChannelType:         env.ChannelType,
		FromUID:             env.FromUID,
		SenderNodeID:        env.SenderNodeID,
		SenderSessionID:     env.SenderSessionID,
		ClientMsgNo:         env.ClientMsgNo,
		Setting:             env.Setting,
		Topic:               env.Topic,
		Expire:              env.Expire,
		ServerTimestampMS:   env.ServerTimestampMS,
		SyncOnce:            env.SyncOnce,
		PublicationMetadata: append([]byte(nil), env.PublicationMetadata...),
		RedDot:              env.RedDot,
		Payload:             append([]byte(nil), env.Payload...),
		MessageScopedUIDs:   append([]string(nil), env.MessageScopedUIDs...),
	}
}

func legacyDeliveryEnvelopeFromOnline(event channelappendcontract.CommittedEnvelope) runtimedelivery.Envelope {
	return runtimedelivery.Envelope{
		MessageID:           event.MessageID,
		MessageSeq:          event.MessageSeq,
		ChannelID:           event.ChannelID,
		ChannelType:         event.ChannelType,
		FromUID:             event.FromUID,
		SenderNodeID:        event.SenderNodeID,
		SenderSessionID:     event.SenderSessionID,
		ClientMsgNo:         event.ClientMsgNo,
		Setting:             event.Setting,
		Topic:               event.Topic,
		Expire:              event.Expire,
		ServerTimestampMS:   event.ServerTimestampMS,
		SyncOnce:            event.SyncOnce,
		PublicationMetadata: append([]byte(nil), event.PublicationMetadata...),
		RedDot:              event.RedDot,
		Payload:             append([]byte(nil), event.Payload...),
		MessageScopedUIDs:   append([]string(nil), event.MessageScopedUIDs...),
	}
}

func onlineDeliveryRoutesFromLegacy(routes []runtimedelivery.Route) []onlinedelivery.Route {
	if routes == nil {
		return nil
	}
	out := make([]onlinedelivery.Route, 0, len(routes))
	for _, route := range routes {
		out = append(out, onlinedelivery.Route{
			UID: route.UID, OwnerNodeID: route.OwnerNodeID, OwnerBootID: route.OwnerBootID,
			OwnerSeq: route.OwnerSeq, SessionID: route.SessionID, DeviceID: route.DeviceID,
			DeviceFlag: route.DeviceFlag, DeviceLevel: route.DeviceLevel,
		})
	}
	return out
}

func legacyDeliveryRoutesFromOnline(routes []onlinedelivery.Route) []runtimedelivery.Route {
	if routes == nil {
		return nil
	}
	out := make([]runtimedelivery.Route, 0, len(routes))
	for _, route := range routes {
		out = append(out, runtimedelivery.Route{
			UID: route.UID, OwnerNodeID: route.OwnerNodeID, OwnerBootID: route.OwnerBootID,
			OwnerSeq: route.OwnerSeq, SessionID: route.SessionID, DeviceID: route.DeviceID,
			DeviceFlag: route.DeviceFlag, DeviceLevel: route.DeviceLevel,
		})
	}
	return out
}

func onlineDeliveryResultFromLegacy(result runtimedelivery.PushResult) onlinedelivery.OwnerPushResult {
	return onlinedelivery.OwnerPushResult{
		Accepted:  onlineDeliveryRoutesFromLegacy(result.Accepted),
		Retryable: onlineDeliveryRoutesFromLegacy(result.Retryable),
		Dropped:   onlineDeliveryRoutesFromLegacy(result.Dropped),
	}
}

func legacyDeliveryResultFromOnline(result onlinedelivery.OwnerPushResult) runtimedelivery.PushResult {
	return runtimedelivery.PushResult{
		Accepted:  legacyDeliveryRoutesFromOnline(result.Accepted),
		Retryable: legacyDeliveryRoutesFromOnline(result.Retryable),
		Dropped:   legacyDeliveryRoutesFromOnline(result.Dropped),
	}
}
