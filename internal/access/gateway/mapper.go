package gateway

import (
	"sync"

	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	coregateway "github.com/WuKongIM/WuKongIM/pkg/gateway"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

func mapSendCommand(ctx *coregateway.Context, pkt *frame.SendPacket) (message.SendCommand, error) {
	return mapSendCommandWithPayload(ctx, pkt, 0, nil)
}

func mapSendCommandForBatch(ctx *coregateway.Context, pkt *frame.SendPacket) (message.SendCommand, error) {
	return mapSendCommandWithPayload(ctx, pkt, 0, nil)
}

func mapSendCommandWithPayload(ctx *coregateway.Context, pkt *frame.SendPacket, ownerNodeID uint64, traceIDGenerator TraceIDGenerator) (message.SendCommand, error) {
	if ctx == nil || ctx.Session == nil {
		return message.SendCommand{}, ErrUnauthenticatedSession
	}
	fromUID, _ := ctx.Session.Value(coregateway.SessionValueUID).(string)
	if fromUID == "" {
		return message.SendCommand{}, ErrUnauthenticatedSession
	}

	protocolVersion := uint8(frame.LatestVersion)
	if value, ok := ctx.Session.Value(coregateway.SessionValueProtocolVersion).(uint8); ok && value != 0 {
		protocolVersion = value
	}

	cmd := message.SendCommand{
		FromUID:         fromUID,
		DeviceID:        deviceIDFromValue(ctx.Session.Value(coregateway.SessionValueDeviceID)),
		DeviceFlag:      deviceFlagFromValue(ctx.Session.Value(coregateway.SessionValueDeviceFlag)),
		SenderNodeID:    ownerNodeID,
		SenderSessionID: ctx.Session.ID(),
		ProtocolVersion: protocolVersion,
	}
	if pkt == nil {
		return cmd, nil
	}
	cmd.ClientSeq = pkt.ClientSeq
	cmd.ClientMsgNo = pkt.ClientMsgNo
	cmd.ChannelID = pkt.ChannelID
	cmd.ChannelType = pkt.ChannelType
	cmd.Setting = pkt.Setting.Uint8()
	cmd.Topic = pkt.Topic
	cmd.Expire = pkt.Expire
	cmd.NormalizePersonChannel = pkt.ChannelType == frame.ChannelTypePerson || pkt.ChannelType == frame.ChannelTypeThread
	cmd.Payload = pkt.Payload
	cmd.PublicationMetadata = pkt.PublicationMetadata
	if hint, ok := ctx.Session.(session.OutboundFrameReuseHint); ok && hint.CanReuseOutboundFrame() {
		// Real pkg/gateway/core sessions decode via WKProto (which detaches or
		// freshly decrypts SendPacket.Payload) and never mutate pkt after dispatch.
		cmd.PayloadOwned = true
	}
	cmd.EntryTrust = message.EntryTrustClient
	cmd.NoPersist = pkt.Framer.NoPersist
	cmd.SyncOnce = pkt.Framer.SyncOnce
	cmd.RedDot = pkt.Framer.RedDot
	cmd.MessageID = 0
	applySendTraceMetadata(&cmd, pkt, traceIDGenerator)
	if ctx != nil {
		sendtrace.BindGatewayAttemptTrace(sendtrace.GatewayAttemptFromContext(ctx.RequestContext), cmd.TraceID)
	}
	return cmd, nil
}

func applySendTraceMetadata(cmd *message.SendCommand, pkt *frame.SendPacket, traceIDGenerator TraceIDGenerator) {
	if cmd == nil || pkt == nil || traceIDGenerator == nil || pkt.ChannelID == "" || pkt.ChannelType == 0 || !sendtrace.Enabled() {
		return
	}
	traceID := traceIDGenerator()
	if traceID == "" {
		return
	}
	cmd.TraceID = traceID
	cmd.ChannelKey = sendtrace.ChannelKeyFromID(pkt.ChannelID, pkt.ChannelType)
}

// sendackPacketPool recycles *frame.SendackPacket instances strictly on
// sessions whose OutboundFrameReuseHint guarantees synchronous frame encoding
// before WriteFrame returns.
var sendackPacketPool = sync.Pool{
	New: func() any {
		return new(frame.SendackPacket)
	},
}

func writeSendack(ctx *coregateway.Context, pkt *frame.SendPacket, result message.SendResult) error {
	if ctx == nil || ctx.Session == nil {
		return ErrUnauthenticatedSession
	}
	var clientSeq uint64
	var clientMsgNo string
	if pkt != nil {
		clientSeq = pkt.ClientSeq
		clientMsgNo = pkt.ClientMsgNo
	}
	if hint, ok := ctx.Session.(session.OutboundFrameReuseHint); ok && hint.CanReuseOutboundFrame() {
		ack := sendackPacketPool.Get().(*frame.SendackPacket)
		*ack = frame.SendackPacket{
			MessageID:   int64(result.MessageID),
			MessageSeq:  result.MessageSeq,
			ClientSeq:   clientSeq,
			ClientMsgNo: clientMsgNo,
			ReasonCode:  mapReason(result.Reason),
		}
		err := ctx.WriteFrame(ack)
		*ack = frame.SendackPacket{}
		sendackPacketPool.Put(ack)
		return err
	}
	return ctx.WriteFrame(&frame.SendackPacket{
		MessageID:   int64(result.MessageID),
		MessageSeq:  result.MessageSeq,
		ClientSeq:   clientSeq,
		ClientMsgNo: clientMsgNo,
		ReasonCode:  mapReason(result.Reason),
	})
}
