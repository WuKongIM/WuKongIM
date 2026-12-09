package delivery

import (
	"context"
	"errors"
	"time"

	channelappendcontract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	"github.com/WuKongIM/WuKongIM/internal/contracts/onlinedelivery"
	runtimedelivery "github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	gatewaysession "github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	gatewaytransport "github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

var errOnlineDeliveryMessageIDOverflow = errors.New("internal/infra/delivery: delivery message id overflows recv packet")

// LocalSessionWriterOptions configures the narrow owner-local session adapter.
type LocalSessionWriterOptions struct {
	// CommandChannelSuffix selects the reserved suffix removed from client-facing channel IDs.
	CommandChannelSuffix string
	// Online resolves exact active owner-local sessions.
	Online *online.Registry
	// Now supplies packet timestamps.
	Now func() time.Time
	// Logger records bounded physical write failures.
	Logger wklog.Logger
}

// LocalSessionWriter validates, builds, and writes one exact local route.
// Pending-ACK state belongs to runtime/delivery and is deliberately absent.
type LocalSessionWriter struct {
	// commandChannels applies the deployment suffix without process-global state.
	commandChannels runtimechannelid.CommandCodec
	// online is the owner-local exact-session registry.
	online *online.Registry
	// now supplies protocol packet timestamps.
	now func() time.Time
	// logger records bounded packet-build and write diagnostics.
	logger wklog.Logger
}

var _ runtimedelivery.LocalSessionWriter = (*LocalSessionWriter)(nil)
var _ runtimedelivery.PreparedSessionWriter = (*LocalSessionWriter)(nil)

// NewLocalSessionWriter creates the owner-local physical write adapter.
func NewLocalSessionWriter(opts LocalSessionWriterOptions) *LocalSessionWriter {
	return &LocalSessionWriter{commandChannels: runtimechannelid.CommandCodec{Suffix: opts.CommandChannelSuffix}, online: opts.Online, now: opts.Now, logger: opts.Logger}
}

// preparedOnlineDeliveryWriter caches immutable per-envelope RecvPacket state
// for one multi-route owner-local push batch. Embedding packet avoids a second
// heap allocation for recipient-independent channels (group, community, etc.).
type preparedOnlineDeliveryWriter struct {
	writer        *LocalSessionWriter
	event         channelappendcontract.CommittedEnvelope
	baseChannelID string
	buildErr      error
	sharedPacket  bool
	packet        frame.RecvPacket
}

// PrepareEvent constructs immutable per-envelope state once for a batch of local
// session writes. Channels whose client-facing ChannelID does not vary by
// recipient share one immutable *frame.RecvPacket across every route in the batch.
func (w *LocalSessionWriter) PrepareEvent(event channelappendcontract.CommittedEnvelope) runtimedelivery.PreparedEventSessionWriter {
	prepared := &preparedOnlineDeliveryWriter{
		writer: w,
		event:  event,
	}
	if w == nil {
		return prepared
	}
	if event.MessageID > uint64(1<<63-1) {
		prepared.buildErr = errOnlineDeliveryMessageIDOverflow
		return prepared
	}
	channelID, _ := w.commandChannels.FromCommandChannel(event.ChannelID)
	prepared.baseChannelID = channelID
	prepared.packet = frame.RecvPacket{
		// Transient envelopes have no durable Channel sequence.
		Framer:              frame.Framer{NoPersist: event.MessageSeq == 0, RedDot: event.RedDot, SyncOnce: event.SyncOnce},
		Setting:             frame.Setting(event.Setting),
		Topic:               event.Topic,
		Expire:              event.Expire,
		MessageID:           int64(event.MessageID),
		MessageSeq:          event.MessageSeq,
		ClientMsgNo:         event.ClientMsgNo,
		Timestamp:           int32(w.nowTime().Unix()),
		ChannelID:           channelID,
		ChannelType:         event.ChannelType,
		FromUID:             event.FromUID,
		Payload:             event.Payload,
		PublicationMetadata: event.PublicationMetadata,
	}
	prepared.sharedPacket = event.ChannelType != frame.ChannelTypePerson && event.ChannelType != frame.ChannelTypeThread
	return prepared
}

// WriteRoute performs exact-session validation and writes the prepared packet.
func (p *preparedOnlineDeliveryWriter) WriteRoute(ctx context.Context, route onlinedelivery.Route) runtimedelivery.SessionWriteResult {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return runtimedelivery.SessionWriteResult{Disposition: runtimedelivery.SessionWriteRetryable, Err: err}
		}
	}
	w := p.writer
	if w == nil || w.online == nil {
		return runtimedelivery.SessionWriteResult{
			Disposition: runtimedelivery.SessionWriteRetryable,
			Err:         runtimedelivery.ErrSessionWriterUnavailable,
		}
	}
	session, ok := exactLocalSession(w.online, route)
	if !ok {
		return runtimedelivery.SessionWriteResult{Disposition: runtimedelivery.SessionWriteDropped}
	}
	if p.buildErr != nil {
		w.loggerOrNop().Warn("delivery recv packet build failed",
			wklog.Event("internal.infra.delivery.recv_packet_build_failed"),
			wklog.UID(route.UID),
			wklog.SessionID(route.SessionID),
			wklog.Uint64("messageID", p.event.MessageID),
			wklog.Error(p.buildErr),
		)
		return runtimedelivery.SessionWriteResult{Disposition: runtimedelivery.SessionWriteDropped, Err: p.buildErr}
	}
	var packet *frame.RecvPacket
	if p.sharedPacket {
		packet = &p.packet
	} else {
		projected := p.packet
		if p.event.ChannelType == frame.ChannelTypePerson {
			source := p.event
			source.ChannelID = p.baseChannelID
			projected.ChannelID = onlineDeliveryPersonChannelView(source, route.UID)
		} else if p.event.ChannelType == frame.ChannelTypeThread {
			projected.ChannelID = runtimechannelid.ProjectThreadChannelForUser(route.UID, p.baseChannelID)
		}
		packet = &projected
	}
	return w.writePreparedPacket(session, route, p.event.MessageID, packet)
}

func (w *LocalSessionWriter) writePreparedPacket(
	session online.LocalSession,
	route onlinedelivery.Route,
	messageID uint64,
	packet *frame.RecvPacket,
) runtimedelivery.SessionWriteResult {
	if err := session.Session.WriteDelivery(packet); err != nil {
		disposition := runtimedelivery.SessionWriteRetryable
		if terminalOnlineDeliveryWriteError(err) {
			disposition = runtimedelivery.SessionWriteDropped
		}
		w.loggerOrNop().Warn("delivery write failed",
			wklog.Event("internal.infra.delivery.write_failed"),
			wklog.UID(route.UID),
			wklog.SessionID(route.SessionID),
			wklog.Uint64("messageID", messageID),
			wklog.Bool("terminal", disposition == runtimedelivery.SessionWriteDropped),
			wklog.Error(err),
		)
		return runtimedelivery.SessionWriteResult{Disposition: disposition, Err: err}
	}
	return runtimedelivery.SessionWriteResult{Disposition: runtimedelivery.SessionWriteAccepted}
}

// WriteSession performs final exact-session validation and one physical write.
func (w *LocalSessionWriter) WriteSession(ctx context.Context, write runtimedelivery.LocalSessionWrite) runtimedelivery.SessionWriteResult {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return runtimedelivery.SessionWriteResult{Disposition: runtimedelivery.SessionWriteRetryable, Err: err}
		}
	}
	if w == nil || w.online == nil {
		return runtimedelivery.SessionWriteResult{
			Disposition: runtimedelivery.SessionWriteRetryable,
			Err:         runtimedelivery.ErrSessionWriterUnavailable,
		}
	}
	session, ok := exactLocalSession(w.online, write.Route)
	if !ok {
		return runtimedelivery.SessionWriteResult{Disposition: runtimedelivery.SessionWriteDropped}
	}
	packet, err := w.buildOnlineDeliveryRecvPacket(write.Event, write.Route.UID, int32(w.nowTime().Unix()))
	if err != nil {
		w.loggerOrNop().Warn("delivery recv packet build failed",
			wklog.Event("internal.infra.delivery.recv_packet_build_failed"),
			wklog.UID(write.Route.UID),
			wklog.SessionID(write.Route.SessionID),
			wklog.Uint64("messageID", write.Event.MessageID),
			wklog.Error(err),
		)
		return runtimedelivery.SessionWriteResult{Disposition: runtimedelivery.SessionWriteDropped, Err: err}
	}
	return w.writePreparedPacket(session, write.Route, write.Event.MessageID, packet)
}

func exactLocalSession(registry *online.Registry, route onlinedelivery.Route) (online.LocalSession, bool) {
	if registry == nil || route.UID == "" || route.SessionID == 0 || route.OwnerNodeID == 0 || route.OwnerBootID == 0 || route.OwnerSeq == 0 {
		return online.LocalSession{}, false
	}
	session, ok := registry.LocalSession(route.SessionID)
	if !ok || session.State != online.RouteStateActive || session.Session == nil {
		return online.LocalSession{}, false
	}
	local := session.Route
	if local.UID != route.UID ||
		local.SessionID != route.SessionID ||
		local.OwnerNodeID != route.OwnerNodeID ||
		local.OwnerBootID != route.OwnerBootID ||
		local.OwnerSeq != route.OwnerSeq ||
		local.DeviceID != route.DeviceID ||
		local.DeviceFlag != route.DeviceFlag ||
		local.DeviceLevel != route.DeviceLevel {
		return online.LocalSession{}, false
	}
	return session, true
}

func terminalOnlineDeliveryWriteError(err error) bool {
	return errors.Is(err, gatewaysession.ErrSessionClosed) ||
		errors.Is(err, gatewaytransport.ErrOutboundBytesExceeded)
}

func (w *LocalSessionWriter) buildOnlineDeliveryRecvPacket(event channelappendcontract.CommittedEnvelope, uid string, timestamp int32) (*frame.RecvPacket, error) {
	if event.MessageID > uint64(1<<63-1) {
		return nil, errOnlineDeliveryMessageIDOverflow
	}
	channelID, _ := w.commandChannels.FromCommandChannel(event.ChannelID)
	if event.ChannelType == frame.ChannelTypePerson {
		source := event
		source.ChannelID = channelID
		channelID = onlineDeliveryPersonChannelView(source, uid)
	} else if event.ChannelType == frame.ChannelTypeThread {
		channelID = runtimechannelid.ProjectThreadChannelForUser(uid, channelID)
	}
	return &frame.RecvPacket{
		// Transient envelopes have no durable Channel sequence.
		Framer:              frame.Framer{NoPersist: event.MessageSeq == 0, RedDot: event.RedDot, SyncOnce: event.SyncOnce},
		Setting:             frame.Setting(event.Setting),
		Topic:               event.Topic,
		Expire:              event.Expire,
		MessageID:           int64(event.MessageID),
		MessageSeq:          event.MessageSeq,
		ClientMsgNo:         event.ClientMsgNo,
		Timestamp:           timestamp,
		ChannelID:           channelID,
		ChannelType:         event.ChannelType,
		FromUID:             event.FromUID,
		Payload:             event.Payload,
		PublicationMetadata: event.PublicationMetadata,
	}, nil
}

func onlineDeliveryPersonChannelView(event channelappendcontract.CommittedEnvelope, recipientUID string) string {
	if recipientUID == "" {
		return event.ChannelID
	}
	left, right, err := runtimechannelid.DecodePersonChannel(event.ChannelID)
	if err != nil {
		return event.FromUID
	}
	switch recipientUID {
	case left:
		return right
	case right:
		return left
	default:
		return event.FromUID
	}
}

func (w *LocalSessionWriter) nowTime() time.Time {
	if w != nil && w.now != nil {
		return w.now()
	}
	return time.Now()
}

func (w *LocalSessionWriter) loggerOrNop() wklog.Logger {
	if w == nil || w.logger == nil {
		return wklog.NewNop()
	}
	return w.logger
}
