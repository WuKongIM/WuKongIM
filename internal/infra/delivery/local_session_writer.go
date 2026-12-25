package delivery

import (
	"context"
	"errors"
	"sync"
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

// recvPacketDeliveryWriter is an optional typed fast path implemented by
// synchronous gateway sessions that encode *frame.RecvPacket immediately
// without retaining the pointer after return.
type recvPacketDeliveryWriter interface {
	WriteRecvPacket(*frame.RecvPacket) error
	CanReuseRecvPacket() bool
}

var deliveryRecvPacketPool = sync.Pool{
	New: func() any {
		return &frame.RecvPacket{}
	},
}

func borrowDeliveryRecvPacket() *frame.RecvPacket {
	return deliveryRecvPacketPool.Get().(*frame.RecvPacket)
}

func releaseDeliveryRecvPacket(packet *frame.RecvPacket) {
	if packet == nil {
		return
	}
	packet.Reset()
	deliveryRecvPacketPool.Put(packet)
}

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
var _ runtimedelivery.BorrowedPayloadSessionWriter = (*LocalSessionWriter)(nil)
var _ runtimedelivery.ReleasablePreparedEventSessionWriter = (*preparedOnlineDeliveryWriter)(nil)

// SupportsBorrowedPayload reports that LocalSessionWriter synchronously encodes
// packets on reusable gateway sessions and clones Payload/PublicationMetadata
// before calling any non-reusable fallback session handle.
func (w *LocalSessionWriter) SupportsBorrowedPayload() bool {
	return w != nil
}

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
	pooled        bool
	packet        frame.RecvPacket
}

var preparedOnlineDeliveryWriterPool = sync.Pool{
	New: func() any {
		return &preparedOnlineDeliveryWriter{}
	},
}

// PrepareEvent constructs immutable per-envelope state once for a batch of local
// session writes. Channels whose client-facing ChannelID does not vary by
// recipient share one immutable *frame.RecvPacket across every route in the batch.
func (w *LocalSessionWriter) PrepareEvent(event channelappendcontract.CommittedEnvelope) runtimedelivery.PreparedEventSessionWriter {
	if w == nil {
		return &preparedOnlineDeliveryWriter{
			event: event,
		}
	}
	prepared := preparedOnlineDeliveryWriterPool.Get().(*preparedOnlineDeliveryWriter)
	prepared.writer = w
	prepared.event = event
	prepared.baseChannelID = ""
	prepared.buildErr = nil
	prepared.sharedPacket = false
	prepared.pooled = true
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

// Release clears per-envelope references and returns a pooled prepared writer
// to the pool. Calling Release more than once or on a non-pooled writer is safe.
func (p *preparedOnlineDeliveryWriter) Release() {
	if p == nil || !p.pooled {
		return
	}
	*p = preparedOnlineDeliveryWriter{}
	preparedOnlineDeliveryWriterPool.Put(p)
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
	redDot := onlineDeliveryRecvRedDot(p.event, route.UID)
	if p.sharedPacket && redDot == p.packet.RedDot {
		if typed, ok := session.Session.(recvPacketDeliveryWriter); ok && typed.CanReuseRecvPacket() {
			return w.writeTypedRecvPacket(typed, route, p.event.MessageID, &p.packet)
		}
		detached := detachRecvPacket(p.packet)
		return w.writePreparedPacket(session, route, p.event.MessageID, &detached)
	}
	if typed, ok := session.Session.(recvPacketDeliveryWriter); ok && typed.CanReuseRecvPacket() {
		packet := borrowDeliveryRecvPacket()
		*packet = p.packet
		packet.RedDot = redDot
		if p.event.ChannelType == frame.ChannelTypePerson {
			source := p.event
			source.ChannelID = p.baseChannelID
			packet.ChannelID = onlineDeliveryPersonChannelView(source, route.UID)
		} else if p.event.ChannelType == frame.ChannelTypeThread {
			packet.ChannelID = runtimechannelid.ProjectThreadChannelForUser(route.UID, p.baseChannelID)
		}
		result := w.writeTypedRecvPacket(typed, route, p.event.MessageID, packet)
		releaseDeliveryRecvPacket(packet)
		return result
	}
	projected := detachRecvPacket(p.packet)
	projected.RedDot = redDot
	if p.event.ChannelType == frame.ChannelTypePerson {
		source := p.event
		source.ChannelID = p.baseChannelID
		projected.ChannelID = onlineDeliveryPersonChannelView(source, route.UID)
	} else if p.event.ChannelType == frame.ChannelTypeThread {
		projected.ChannelID = runtimechannelid.ProjectThreadChannelForUser(route.UID, p.baseChannelID)
	}
	return w.writePreparedPacket(session, route, p.event.MessageID, &projected)
}

func (w *LocalSessionWriter) writeTypedRecvPacket(
	typed recvPacketDeliveryWriter,
	route onlinedelivery.Route,
	messageID uint64,
	packet *frame.RecvPacket,
) runtimedelivery.SessionWriteResult {
	if err := typed.WriteRecvPacket(packet); err != nil {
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
	timestamp := int32(w.nowTime().Unix())
	if typed, ok := session.Session.(recvPacketDeliveryWriter); ok && typed.CanReuseRecvPacket() {
		packet := borrowDeliveryRecvPacket()
		if err := w.fillOnlineDeliveryRecvPacket(packet, write.Event, write.Route.UID, timestamp); err != nil {
			releaseDeliveryRecvPacket(packet)
			w.loggerOrNop().Warn("delivery recv packet build failed",
				wklog.Event("internal.infra.delivery.recv_packet_build_failed"),
				wklog.UID(write.Route.UID),
				wklog.SessionID(write.Route.SessionID),
				wklog.Uint64("messageID", write.Event.MessageID),
				wklog.Error(err),
			)
			return runtimedelivery.SessionWriteResult{Disposition: runtimedelivery.SessionWriteDropped, Err: err}
		}
		result := w.writeTypedRecvPacket(typed, write.Route, write.Event.MessageID, packet)
		releaseDeliveryRecvPacket(packet)
		return result
	}
	packet, err := w.buildOnlineDeliveryRecvPacket(write.Event, write.Route.UID, timestamp)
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
	packet.Payload = cloneBytesPreservingNil(packet.Payload)
	packet.PublicationMetadata = cloneBytesPreservingNil(packet.PublicationMetadata)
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

func (w *LocalSessionWriter) fillOnlineDeliveryRecvPacket(dst *frame.RecvPacket, event channelappendcontract.CommittedEnvelope, uid string, timestamp int32) error {
	if event.MessageID > uint64(1<<63-1) {
		return errOnlineDeliveryMessageIDOverflow
	}
	channelID, _ := w.commandChannels.FromCommandChannel(event.ChannelID)
	if event.ChannelType == frame.ChannelTypePerson {
		source := event
		source.ChannelID = channelID
		channelID = onlineDeliveryPersonChannelView(source, uid)
	} else if event.ChannelType == frame.ChannelTypeThread {
		channelID = runtimechannelid.ProjectThreadChannelForUser(uid, channelID)
	}
	*dst = frame.RecvPacket{
		// Transient envelopes have no durable Channel sequence.
		Framer:              frame.Framer{NoPersist: event.MessageSeq == 0, RedDot: onlineDeliveryRecvRedDot(event, uid), SyncOnce: event.SyncOnce},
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
	}
	return nil
}

// onlineDeliveryRecvRedDot clears the client unread-badge flag when delivering
// an echo RECV packet to the sender's own online sessions (HTTP /message/send
// self-echo or multi-device client SEND echo), matching v2 setRedDotDisplay and
// server-side conversation unread semantics without altering other recipients.
func onlineDeliveryRecvRedDot(event channelappendcontract.CommittedEnvelope, recipientUID string) bool {
	return event.RedDot && (recipientUID == "" || recipientUID != event.FromUID)
}

func (w *LocalSessionWriter) buildOnlineDeliveryRecvPacket(event channelappendcontract.CommittedEnvelope, uid string, timestamp int32) (*frame.RecvPacket, error) {
	packet := &frame.RecvPacket{}
	if err := w.fillOnlineDeliveryRecvPacket(packet, event, uid, timestamp); err != nil {
		return nil, err
	}
	return packet, nil
}

func detachRecvPacket(src frame.RecvPacket) frame.RecvPacket {
	src.Payload = cloneBytesPreservingNil(src.Payload)
	src.PublicationMetadata = cloneBytesPreservingNil(src.PublicationMetadata)
	return src
}

func cloneBytesPreservingNil(src []byte) []byte {
	if src == nil {
		return nil
	}
	if len(src) == 0 {
		return []byte{}
	}
	dst := make([]byte, len(src))
	copy(dst, src)
	return dst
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
