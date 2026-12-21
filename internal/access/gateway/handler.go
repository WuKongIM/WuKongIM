package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/observability/presencelog"
	"github.com/WuKongIM/WuKongIM/internal/runtime/delivery"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/benchterminal"
	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	coregateway "github.com/WuKongIM/WuKongIM/pkg/gateway"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

var (
	// ErrUnsupportedFrame reports a gateway frame that internal does not handle.
	ErrUnsupportedFrame = errors.New("internal/access/gateway: unsupported frame")
	// ErrUnauthenticatedSession reports a SEND without an authenticated session uid.
	ErrUnauthenticatedSession = errors.New("internal/access/gateway: unauthenticated session")
	// ErrMissingRequestContext reports a gateway event without a request context.
	ErrMissingRequestContext = errors.New("internal/access/gateway: missing request context")
	// ErrSendBatchResultCountMismatch reports non-aligned batch usecase results.
	ErrSendBatchResultCountMismatch = errors.New("internal/access/gateway: send batch result count mismatch")
	// ErrPresenceRequired reports an activation request without a presence usecase.
	ErrPresenceRequired = errors.New("internal/access/gateway: presence usecase required")
	// ErrTerminalSessionSealed reports ordinary inbound work received after the
	// exact terminal marker was admitted for this session.
	ErrTerminalSessionSealed = errors.New("internal/access/gateway: terminal session is sealed")
	// ErrTerminalFenceRequired reports a reserved terminal EVENT without the
	// benchmark-only controller wired by the composition root.
	ErrTerminalFenceRequired = errors.New("internal/access/gateway: terminal fence controller required")
)

// DefaultSendTimeout is the SEND request budget used when no positive override is configured.
const DefaultSendTimeout = 5 * time.Second

const defaultSendTimeout = DefaultSendTimeout

var fallbackTraceIDCounter uint64

// sharedPongPacket is an immutable zero-value PONG frame reused across PING replies.
var sharedPongPacket = &frame.PongPacket{}

// TraceIDGenerator creates one diagnostics trace id for a gateway SEND.
type TraceIDGenerator func() string

// MessageUsecase is the batch SEND entry used by the gateway adapter.
type MessageUsecase interface {
	SendBatchEach([]message.SendBatchItem, func(int, message.SendBatchItemResult) error) error
}

// PresenceUsecase is the session lifecycle entry used by the gateway adapter.
type PresenceUsecase interface {
	Activate(context.Context, presence.ActivateCommand) error
	Deactivate(context.Context, presence.DeactivateCommand) error
	Touch(context.Context, presence.TouchCommand) error
}

// TerminalFenceUsecase authenticates and admits one exact owner-local session
// marker after the target-side product drains have completed.
type TerminalFenceUsecase interface {
	SealAndEnqueue(context.Context, benchterminal.Proof, benchterminal.SessionFence, benchterminal.SessionSealer) (benchterminal.SealResult, error)
	FailProtocolViolation()
}

// Options configures the internal gateway handler.
type Options struct {
	// MessageUpdateCapabilities enables edit hints for opted-in sessions.
	MessageUpdateCapabilities MessageUpdateCapabilities
	// Messages processes gateway SEND batches.
	Messages MessageUsecase
	// Presence activates and deactivates authenticated gateway sessions.
	Presence PresenceUsecase
	// Delivery receives client recvacks and session close cleanup events.
	Delivery delivery.FeedbackHandler
	// BenchTerminalFence owns the benchmark-only terminal epoch. Production
	// composition may bind it once after the gateway runtime is constructed.
	BenchTerminalFence TerminalFenceUsecase
	// OwnerNodeID is the local gateway owner node id stamped on SEND commands.
	OwnerNodeID uint64
	// SendTimeout bounds each gateway SEND request.
	SendTimeout time.Duration
	// SendackObserver receives low-cardinality SEND acknowledgement diagnostics.
	SendackObserver SendackObserver
	// TraceIDGenerator creates sendtrace trace ids when diagnostics tracing is enabled.
	TraceIDGenerator TraceIDGenerator
	// Logger records gateway boundary errors that otherwise terminate in adapter callbacks.
	Logger wklog.Logger
}

// Handler maps gateway frames and session events to usecases and runtime ports.
type Handler struct {
	messageUpdateCapabilities MessageUpdateCapabilities
	messages                  MessageUsecase
	presence                  PresenceUsecase
	delivery                  delivery.FeedbackHandler
	terminalFence             atomic.Pointer[terminalFenceBinding]
	ownerNodeID               uint64
	sendTimeout               time.Duration
	sendackObserver           SendackObserver
	traceIDGenerator          TraceIDGenerator
	logger                    wklog.Logger
	plannedShutdown           atomic.Bool
	// One shared sampling window bounds rejection logging across all listeners;
	// never allocate per-peer or per-path state for untrusted requests.
	rejectionMu    sync.Mutex
	rejectionNext  time.Time
	rejectionTotal uint64
}

type terminalFenceBinding struct {
	usecase TerminalFenceUsecase
}

// New creates a gateway Handler.
func New(opts Options) *Handler {
	if opts.SendTimeout <= 0 {
		opts.SendTimeout = defaultSendTimeout
	}
	if opts.Logger == nil {
		opts.Logger = wklog.NewNop()
	}
	if opts.TraceIDGenerator == nil {
		opts.TraceIDGenerator = defaultTraceIDGenerator
	}
	h := &Handler{
		messageUpdateCapabilities: opts.MessageUpdateCapabilities,
		messages:                  opts.Messages,
		presence:                  opts.Presence,
		delivery:                  opts.Delivery,
		ownerNodeID:               opts.OwnerNodeID,
		sendTimeout:               opts.SendTimeout,
		sendackObserver:           opts.SendackObserver,
		traceIDGenerator:          opts.TraceIDGenerator,
		logger:                    opts.Logger,
	}
	h.BindBenchTerminalFence(opts.BenchTerminalFence)
	return h
}

// BindBenchTerminalFence installs the benchmark terminal controller exactly
// once. App construction calls this before any listener starts because the
// concrete gateway runtime must exist before its drain port can be composed.
// It returns false for nil or a repeated binding.
func (h *Handler) BindBenchTerminalFence(usecase TerminalFenceUsecase) bool {
	if h == nil || usecase == nil {
		return false
	}
	return h.terminalFence.CompareAndSwap(nil, &terminalFenceBinding{usecase: usecase})
}

// BeginPlannedShutdown fences cancellation logging before the gateway closes
// its listeners and in-flight sessions. Runtime cancellations observed before
// this boundary remain warning-worthy evidence.
func (h *Handler) BeginPlannedShutdown() {
	if h == nil {
		return
	}
	h.plannedShutdown.Store(true)
}

// IsPlannedShutdown reports whether the app lifecycle crossed the explicit
// shutdown fence. It is read-only so gateway runtimes cannot move the fence.
func (h *Handler) IsPlannedShutdown() bool {
	return h != nil && h.plannedShutdown.Load()
}

const (
	traceIDRawBytes         = 16
	traceIDHexBytes         = traceIDRawBytes * 2
	traceIDBatchCount       = 64
	traceIDBatchRawBytes    = traceIDRawBytes * traceIDBatchCount
	traceIDBatchHexBytes    = traceIDHexBytes * traceIDBatchCount
	maxTraceIDGeneratorFree = 32
)

var (
	traceIDRandRead    = rand.Read
	defaultTraceIDMu   sync.Mutex
	defaultTraceIDFree []*traceIDBatchGenerator
)

// traceIDBatchGenerator amortizes crypto/rand syscalls and 32-byte hex string
// allocations across a 64-ID (2 KiB) immutable string slab while keeping its
// raw and hex scratch arrays inline so crypto/rand never heap-escapes them.
type traceIDBatchGenerator struct {
	slab   string
	pos    int
	raw    [traceIDBatchRawBytes]byte
	hexBuf [traceIDBatchHexBytes]byte
}

func (g *traceIDBatchGenerator) next() string {
	if g.pos+traceIDHexBytes <= len(g.slab) {
		id := g.slab[g.pos : g.pos+traceIDHexBytes]
		g.pos += traceIDHexBytes
		return id
	}
	if _, err := traceIDRandRead(g.raw[:]); err == nil {
		hex.Encode(g.hexBuf[:], g.raw[:])
		g.slab = string(g.hexBuf[:])
		g.pos = traceIDHexBytes
		return g.slab[:traceIDHexBytes]
	}
	next := atomic.AddUint64(&fallbackTraceIDCounter, 1)
	return strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + strconv.FormatUint(next, 36)
}

func acquireTraceIDBatchGenerator() *traceIDBatchGenerator {
	defaultTraceIDMu.Lock()
	if n := len(defaultTraceIDFree); n > 0 {
		g := defaultTraceIDFree[n-1]
		defaultTraceIDFree[n-1] = nil
		defaultTraceIDFree = defaultTraceIDFree[:n-1]
		defaultTraceIDMu.Unlock()
		return g
	}
	defaultTraceIDMu.Unlock()
	return &traceIDBatchGenerator{}
}

func releaseTraceIDBatchGenerator(g *traceIDBatchGenerator) {
	if g == nil {
		return
	}
	defaultTraceIDMu.Lock()
	if len(defaultTraceIDFree) < maxTraceIDGeneratorFree {
		defaultTraceIDFree = append(defaultTraceIDFree, g)
	}
	defaultTraceIDMu.Unlock()
}

// defaultTraceIDGenerator returns a random trace id with a monotonic time fallback.
func defaultTraceIDGenerator() string {
	g := acquireTraceIDBatchGenerator()
	id := g.next()
	releaseTraceIDBatchGenerator(g)
	return id
}

func (h *Handler) OnListenerError(listener string, err error) {
	if err == nil {
		return
	}
	var rejection *transport.HandshakeRejectionError
	if errors.As(err, &rejection) && rejection != nil {
		h.logHandshakeRejection(listener, err, rejection.StatusCode, time.Now())
		return
	}
	h.connLogger().Error("gateway listener error",
		wklog.Event("internal.access.gateway.listener_error"),
		wklog.String("listener", listener),
		wklog.Error(err),
	)
}

// logHandshakeRejection retains a diagnostic sample and cumulative count at
// most once per ten seconds. Real listener faults bypass this sampling window.
func (h *Handler) logHandshakeRejection(listener string, err error, status int, now time.Time) {
	h.rejectionMu.Lock()
	h.rejectionTotal++
	total := h.rejectionTotal
	if now.Before(h.rejectionNext) {
		h.rejectionMu.Unlock()
		return
	}
	h.rejectionNext = now.Add(10 * time.Second)
	h.rejectionMu.Unlock()
	h.connLogger().Info("gateway handshake rejected",
		wklog.Event("internal.access.gateway.handshake_rejected"),
		wklog.String("listener", listener),
		wklog.Int("http_status", status),
		wklog.Uint64("rejected_total", total),
		wklog.Error(err),
	)
}

func (h *Handler) OnSessionActivate(ctx *coregateway.Context) (*frame.ConnackPacket, error) {
	if h.presence == nil {
		return nil, ErrPresenceRequired
	}
	cmd, err := activateCommandFromContext(ctx, time.Now())
	if err != nil {
		return nil, err
	}
	if err := h.presence.Activate(requestContextFromContext(ctx), cmd); err != nil {
		return nil, classifyActivationError(err)
	}
	return nil, nil
}

func (h *Handler) OnSessionOpen(coregateway.Context) error { return nil }

func (h *Handler) OnSessionClose(ctx coregateway.Context) error {
	reqCtx := requestContextFromContext(&ctx)
	var presenceErr error
	if h.presence != nil {
		presenceErr = h.presence.Deactivate(reqCtx, deactivateCommandFromContext(&ctx))
		if presenceErr != nil {
			fields := append([]wklog.Field{
				wklog.Event("internal.access.gateway.session_close_presence_failed"),
				wklog.SourceModule("presence.deactivate"),
			}, gatewayContextFields(&ctx)...)
			fields = append(fields, wklog.Error(presenceErr))
			h.connLogger().Warn("gateway session presence cleanup failed", fields...)
		}
	}
	var deliveryErr error
	if h.delivery != nil && ctx.Session != nil {
		uid, _ := ctx.Session.Value(coregateway.SessionValueUID).(string)
		if uid != "" && ctx.Session.ID() != 0 {
			deliveryErr = h.delivery.SessionClosed(reqCtx, delivery.SessionClosed{UID: uid, SessionID: ctx.Session.ID()})
			if deliveryErr != nil {
				fields := append([]wklog.Field{
					wklog.Event("internal.access.gateway.session_close_delivery_failed"),
					wklog.SourceModule("delivery.session_closed"),
				}, gatewayContextFields(&ctx)...)
				fields = append(fields, wklog.Error(deliveryErr))
				h.connLogger().Warn("gateway session delivery cleanup failed", fields...)
			}
		}
	}
	return errors.Join(presenceErr, deliveryErr)
}

func (h *Handler) OnSessionActivateRollback(ctx coregateway.Context, _ error) {
	if h.presence == nil {
		return
	}
	if err := h.presence.Deactivate(requestContextFromContext(&ctx), deactivateCommandFromContext(&ctx)); err != nil {
		fields := append([]wklog.Field{
			wklog.Event("internal.access.gateway.activation_rollback_failed"),
			wklog.SourceModule("presence.deactivate"),
		}, gatewayContextFields(&ctx)...)
		fields = append(fields, wklog.Error(err))
		h.connLogger().Warn("gateway activation rollback failed", fields...)
	}
}

func (h *Handler) OnSessionError(ctx coregateway.Context, err error) {
	if err == nil {
		return
	}
	fields := append([]wklog.Field{
		wklog.Event("internal.access.gateway.session_error"),
	}, gatewayContextFields(&ctx)...)
	fields = append(fields, wklog.Error(err))
	h.connLogger().Warn("gateway session error", fields...)
}

func (h *Handler) OnFrame(ctx coregateway.Context, f frame.Frame) error {
	if ctx.OutboundSealed() {
		h.failTerminalProtocol()
		return ErrTerminalSessionSealed
	}
	switch pkt := f.(type) {
	case *frame.PingPacket:
		h.touchPresence(&ctx, time.Now())
		return ctx.WriteFrame(sharedPongPacket)
	case *frame.SendPacket:
		return h.handleSend(&ctx, pkt)
	case *frame.RecvackPacket:
		return h.handleRecvack(&ctx, pkt)
	case *frame.EventPacket:
		if pkt != nil && pkt.Type == "message_updates.enable" {
			return h.handleMessageUpdateCapability(&ctx, pkt)
		}
		return h.handleTerminalFence(&ctx, pkt)
	default:
		return ErrUnsupportedFrame
	}
}

func (h *Handler) handleTerminalFence(ctx *coregateway.Context, pkt *frame.EventPacket) error {
	if pkt == nil || pkt.Type != frame.TerminalFenceEventType {
		return ErrUnsupportedFrame
	}
	binding := h.terminalFence.Load()
	if binding == nil || binding.usecase == nil {
		return ErrTerminalFenceRequired
	}
	request, err := frame.ParseTerminalFenceRequest(pkt)
	if err != nil {
		h.failTerminalProtocol()
		return err
	}
	proof, err := request.Proof()
	if err != nil {
		h.failTerminalProtocol()
		return err
	}
	var nonce frame.TerminalFenceNonce
	if err := request.CopyNonce(&nonce); err != nil {
		h.failTerminalProtocol()
		return err
	}
	ack, err := request.AckEvent()
	if err != nil {
		h.failTerminalProtocol()
		return err
	}
	if ctx == nil || ctx.Session == nil || ctx.Session.ID() == 0 {
		h.failTerminalProtocol()
		return benchterminal.ErrInvalidSessionFence
	}
	_, err = binding.usecase.SealAndEnqueue(requestContextFromContext(ctx), benchterminal.Proof{
		Epoch:            proof.Epoch,
		CapabilitySHA256: proof.CapabilitySHA256,
	}, benchterminal.SessionFence{
		SessionID: ctx.Session.ID(),
		Epoch:     request.Epoch,
		Nonce:     [frame.TerminalFenceNonceBytes]byte(nonce),
	}, terminalSessionSealer{gatewayContext: *ctx, ack: ack})
	return err
}

func (h *Handler) failTerminalProtocol() {
	binding := h.terminalFence.Load()
	if binding != nil && binding.usecase != nil {
		binding.usecase.FailProtocolViolation()
	}
}

type terminalSessionSealer struct {
	gatewayContext coregateway.Context
	ack            *frame.EventPacket
}

func (s terminalSessionSealer) SealAndEnqueue(ctx context.Context, fence benchterminal.SessionFence) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.gatewayContext.Session == nil || fence.SessionID == 0 || fence.SessionID != s.gatewayContext.Session.ID() {
		return benchterminal.ErrInvalidSessionFence
	}
	return s.gatewayContext.SealOutboundAndWrite(s.ack)
}

func (h *Handler) touchPresence(ctx *coregateway.Context, now time.Time) {
	if h.presence == nil || ctx == nil || ctx.Session == nil {
		return
	}
	sessionID := ctx.Session.ID()
	if sessionID == 0 {
		return
	}
	if err := h.presence.Touch(requestContextFromContext(ctx), presence.TouchCommand{
		SessionID:    sessionID,
		ActivityUnix: now.Unix(),
	}); err != nil {
		fields := append([]wklog.Field{
			wklog.Event("internal.access.gateway.presence_touch_failed"),
			wklog.SourceModule("presence.touch"),
		}, gatewayContextFields(ctx)...)
		fields = append(fields, wklog.Error(err))
		h.frameLogger().Warn("gateway presence touch failed", fields...)
	}
}

func (h *Handler) handleSend(ctx *coregateway.Context, pkt *frame.SendPacket) error {
	cmd, err := mapSendCommandWithPayload(ctx, pkt, h.ownerNodeID, h.traceIDGenerator)
	if err != nil {
		if errors.Is(err, ErrUnauthenticatedSession) {
			return h.writeSendack(ctx, pkt, message.SendResult{Reason: message.ReasonAuthFail}, sendackSourceSingleResult, sendackErrorClassUnauthenticated, sendTraceFields{})
		}
		h.logSendMappingFailure(ctx, pkt, err)
		return err
	}
	if ctx == nil || ctx.RequestContext == nil {
		h.logMissingRequestContext(ctx, pkt, sendackSourceSingleMissingRequestContext)
		return h.writeSendack(ctx, pkt, message.SendResult{Reason: message.ReasonSystemError}, sendackSourceSingleMissingRequestContext, sendackErrorClassMissingRequestContext, sendTraceFieldsFromContext(cmd, ctx))
	}

	result, source, class, err := h.sendBatchOne(message.SendBatchItem{
		Context:  ctx.RequestContext,
		Deadline: time.Now().Add(h.sendTimeout),
		Command:  cmd,
	})
	if err != nil {
		return err
	}
	return h.writeSendack(ctx, pkt, result, source, class, sendTraceFieldsFromContext(cmd, ctx))
}

// DoesNotRetainRecvack declares that Handler processes *frame.RecvackPacket
// synchronously inside handleRecvack without retaining the packet pointer,
// allowing gateway core to recycle pooled RECVACK frames safely.
func (h *Handler) DoesNotRetainRecvack() bool {
	return true
}

func (h *Handler) handleRecvack(ctx *coregateway.Context, pkt *frame.RecvackPacket) error {
	if h.delivery == nil || ctx == nil || ctx.Session == nil || pkt == nil {
		return nil
	}
	uid, _ := ctx.Session.Value(coregateway.SessionValueUID).(string)
	if uid == "" || ctx.Session.ID() == 0 || pkt.MessageID <= 0 {
		return nil
	}
	err := h.delivery.Recvack(requestContextFromContext(ctx), delivery.Recvack{
		UID:        uid,
		SessionID:  ctx.Session.ID(),
		MessageID:  uint64(pkt.MessageID),
		MessageSeq: pkt.MessageSeq,
	})
	if err != nil {
		fields := append([]wklog.Field{
			wklog.Event("internal.access.gateway.recvack_failed"),
			wklog.SourceModule("delivery.recvack"),
			wklog.MessageID(pkt.MessageID),
			wklog.MessageSeq(uint64(pkt.MessageSeq)),
		}, gatewayContextFields(ctx)...)
		fields = append(fields, wklog.Error(err))
		h.frameLogger().Warn("gateway recvack failed", fields...)
	}
	return err
}

func (h *Handler) sendBatchOne(item message.SendBatchItem) (message.SendResult, string, string, error) {
	cmd := item.Command
	var startedAt time.Time
	if cmd.TraceID != "" {
		startedAt = time.Now()
	}
	if h.messages == nil {
		h.logMessageUsecaseMissing()
		result := message.SendResult{Reason: message.ReasonSystemError}
		if cmd.TraceID != "" {
			duration := sendtraceElapsedSince(startedAt)
			recordGatewayMessagesSend(cmd, result, sendackErrorClassOther, duration)
			recordAttemptMessagesSend(item.Context, startedAt, duration, result, sendackErrorClassOther)
		}
		return result, sendackSourceSingleResult, sendackErrorClassOther, nil
	}
	var (
		resultItem message.SendBatchItemResult
		emitted    int
		err        error
	)
	if single, ok := h.messages.(interface {
		SendOne(message.SendBatchItem) (message.SendBatchItemResult, error)
	}); ok {
		resultItem, err = single.SendOne(item)
		emitted = 1
	} else {
		err = h.messages.SendBatchEach([]message.SendBatchItem{item}, func(index int, result message.SendBatchItemResult) error {
			if index != 0 || emitted != 0 {
				return ErrSendBatchResultCountMismatch
			}
			resultItem = result
			emitted++
			return nil
		})
	}
	duration := time.Duration(0)
	if cmd.TraceID != "" {
		duration = sendtraceElapsedSince(startedAt)
	}
	if err != nil {
		return message.SendResult{}, "", "", err
	}
	if emitted != 1 {
		h.logSendBatchResultCountMismatch(1, 1, emitted)
		return message.SendResult{}, "", "", ErrSendBatchResultCountMismatch
	}
	result := resultItem.Result
	if resultItem.Err != nil {
		result.Reason = reasonForError(resultItem.Err)
		class := sendackErrorClassForError(resultItem.Err)
		h.logSendFailure(cmd, sendackSourceSingleError, class, resultItem.Err)
		if cmd.TraceID != "" {
			recordGatewayMessagesSend(cmd, result, class, duration)
			recordAttemptMessagesSend(item.Context, startedAt, duration, result, class)
		}
		return result, sendackSourceSingleError, class, nil
	}
	if cmd.TraceID != "" {
		recordGatewayMessagesSend(cmd, result, sendackErrorClassNone, duration)
		recordAttemptMessagesSend(item.Context, startedAt, duration, result, sendackErrorClassNone)
	}
	return result, sendackSourceSingleResult, sendackErrorClassNone, nil
}

func (h *Handler) writeSendack(ctx *coregateway.Context, pkt *frame.SendPacket, result message.SendResult, source string, class string, trace sendTraceFields) error {
	var startedAt time.Time
	if trace.traceID != "" {
		startedAt = time.Now()
	}
	if err := writeSendack(ctx, pkt, result); err != nil {
		if trace.traceID != "" {
			recordGatewayWriteSendack(trace, result, err, sendtraceElapsedSince(startedAt), startedAt)
		}
		fields := append([]wklog.Field{
			wklog.Event("internal.access.gateway.sendack_write_failed"),
			wklog.SourceModule("gateway.write_sendack"),
			wklog.String("source", source),
			wklog.String("errorClass", class),
		}, gatewaySendFields(ctx, pkt)...)
		fields = append(fields, wklog.Error(err))
		h.frameLogger().Warn("gateway sendack write failed", fields...)
		return err
	}
	if trace.traceID != "" {
		recordGatewayWriteSendack(trace, result, nil, sendtraceElapsedSince(startedAt), startedAt)
	}
	if h.sendackObserver != nil {
		h.sendackObserver.SendackWritten(SendackEvent{Reason: result.Reason, Source: source, ErrorClass: class})
	}
	return nil
}

func (h *Handler) logSendFailure(cmd message.SendCommand, source, class string, err error) {
	if err == nil || !shouldLogSendErrorClass(class) ||
		(class == sendackErrorClassCanceled && h.plannedShutdown.Load()) {
		return
	}
	fields := []wklog.Field{
		wklog.Event("internal.access.gateway.send_failed"),
		wklog.SourceModule("message.send"),
		wklog.String("source", source),
		wklog.String("errorClass", class),
		wklog.UID(cmd.FromUID),
		wklog.ChannelID(cmd.ChannelID),
		wklog.ChannelType(int64(cmd.ChannelType)),
		wklog.Error(err),
	}
	if cmd.ClientMsgNo != "" {
		fields = append(fields, wklog.ClientMsgNo(cmd.ClientMsgNo))
	}
	if snapshot, ok := message.PermissionAdmissionRejectionFromError(err); ok {
		fields = append(fields,
			wklog.Bool("permissionAdmissionPresent", true),
			wklog.Int64("permissionAdmissionReasons", int64(snapshot.Reasons)),
			wklog.Int64("permissionAdmissionActiveCohorts", int64(snapshot.ActiveCohorts)),
			wklog.Int64("permissionAdmissionOwnedCalls", int64(snapshot.OwnedCalls)),
			wklog.Int64("permissionAdmissionOwnedBytes", int64(snapshot.OwnedBytes)),
			wklog.Int64("permissionAdmissionRequestBytes", int64(snapshot.RequestBytes)),
		)
	}
	if diagnostics, ok := message.SendBatchFailureDiagnosticsFromError(err); ok {
		fields = append(fields,
			wklog.String("failedStage", diagnostics.FailedStage),
			wklog.Duration("permissionDuration", diagnostics.Permission),
			wklog.Duration("preAppendDuration", diagnostics.PreAppend),
			wklog.Duration("submitterDuration", diagnostics.Submitter),
			wklog.Duration("deadlineBudgetBeforeSubmit", diagnostics.DeadlineBudgetBeforeSubmit),
		)
		if diagnostics.HasSubmission {
			fields = append(fields,
				wklog.Bool("submissionTimingsPresent", true),
				wklog.Duration("submissionQueueDuration", diagnostics.Submission.Queue),
				wklog.Duration("submissionDependencyDuration", diagnostics.Submission.Dependency),
				wklog.Duration("submissionReadyDuration", diagnostics.Submission.Ready),
				wklog.Duration("submissionRouteDuration", diagnostics.Submission.Route),
				wklog.Duration("submissionPreCallbackDuration", diagnostics.Submission.PreCallback),
			)
		}
		if diagnostics.HasRouting {
			fields = append(fields,
				wklog.Bool("routingTimingsPresent", true),
				wklog.Duration("routingResolveDuration", diagnostics.Routing.Resolve),
				wklog.Duration("routingGroupAdmissionDuration", diagnostics.Routing.GroupAdmission),
				wklog.Duration("routingAppendAdmissionDuration", diagnostics.Routing.AppendAdmission),
				wklog.Duration("routingLocalSubmitDuration", diagnostics.Routing.LocalSubmit),
				wklog.Duration("routingLocalWaitDuration", diagnostics.Routing.LocalWait),
				wklog.Duration("routingForwardDuration", diagnostics.Routing.Forward),
				wklog.Duration("routingRetryDelayDuration", diagnostics.Routing.RetryDelay),
				wklog.Int64("routingAttempts", int64(diagnostics.Routing.Attempts)),
				wklog.Int64("routingLocalAttempts", int64(diagnostics.Routing.LocalAttempts)),
				wklog.Int64("routingRemoteAttempts", int64(diagnostics.Routing.RemoteAttempts)),
			)
		}
	}
	h.frameLogger().Warn("gateway send failed", fields...)
}

func (h *Handler) logSendMappingFailure(ctx *coregateway.Context, pkt *frame.SendPacket, err error) {
	if err == nil {
		return
	}
	fields := append([]wklog.Field{
		wklog.Event("internal.access.gateway.send_rejected"),
		wklog.SourceModule("gateway.map_send"),
	}, gatewaySendFields(ctx, pkt)...)
	fields = append(fields, wklog.Error(err))
	h.frameLogger().Warn("gateway send rejected", fields...)
}

func (h *Handler) logMissingRequestContext(ctx *coregateway.Context, pkt *frame.SendPacket, source string) {
	fields := append([]wklog.Field{
		wklog.Event("internal.access.gateway.missing_request_context"),
		wklog.SourceModule("gateway.request_context"),
		wklog.String("source", source),
		wklog.String("errorClass", sendackErrorClassMissingRequestContext),
		wklog.Error(ErrMissingRequestContext),
	}, gatewaySendFields(ctx, pkt)...)
	h.frameLogger().Warn("gateway request context missing", fields...)
}

func (h *Handler) logMessageUsecaseMissing() {
	h.frameLogger().Error("gateway message usecase missing",
		wklog.Event("internal.access.gateway.message_usecase_missing"),
		wklog.SourceModule("message.send"),
	)
}

func (h *Handler) logSendBatchResultCountMismatch(items, validItems, results int) {
	h.frameLogger().Error("gateway send batch result count mismatch",
		wklog.Event("internal.access.gateway.send_batch_result_count_mismatch"),
		wklog.Int("items", items),
		wklog.Int("validItems", validItems),
		wklog.Int("results", results),
		wklog.Error(ErrSendBatchResultCountMismatch),
	)
}

func shouldLogSendErrorClass(class string) bool {
	switch class {
	case sendackErrorClassNotLeader, sendackErrorClassStaleRoute, sendackErrorClassRouteNotReady,
		sendackErrorClassTimeout, sendackErrorClassCanceled, sendackErrorClassOther,
		sendackErrorClassMissingRequestContext:
		return true
	default:
		return false
	}
}

func (h *Handler) connLogger() wklog.Logger {
	if h.logger == nil {
		return wklog.NewNop()
	}
	return h.logger.Named("conn")
}

func (h *Handler) frameLogger() wklog.Logger {
	if h.logger == nil {
		return wklog.NewNop()
	}
	return h.logger.Named("frame")
}

func gatewayContextFields(ctx *coregateway.Context) []wklog.Field {
	if ctx == nil || ctx.Session == nil {
		return nil
	}
	fields := []wklog.Field{wklog.SessionID(ctx.Session.ID())}
	if uid, _ := ctx.Session.Value(coregateway.SessionValueUID).(string); uid != "" {
		fields = append(fields, wklog.UID(uid))
	}
	if ctx.Listener != "" {
		fields = append(fields, wklog.String("listener", ctx.Listener))
	}
	return fields
}

func gatewaySendFields(ctx *coregateway.Context, pkt *frame.SendPacket) []wklog.Field {
	fields := gatewayContextFields(ctx)
	if pkt == nil {
		return fields
	}
	if pkt.ChannelID != "" {
		fields = append(fields, wklog.ChannelID(pkt.ChannelID))
	}
	fields = append(fields,
		wklog.ChannelType(int64(pkt.ChannelType)),
		wklog.Int("clientSeq", int(pkt.ClientSeq)),
	)
	if pkt.ClientMsgNo != "" {
		fields = append(fields, wklog.ClientMsgNo(pkt.ClientMsgNo))
	}
	return fields
}

var _ coregateway.Handler = (*Handler)(nil)
var _ coregateway.SendBatchHandler = (*Handler)(nil)

// activationAuthFailureError preserves the original activation error and exposes a bounded gateway metric class.
type activationAuthFailureError struct {
	class string
	err   error
}

func (e activationAuthFailureError) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e activationAuthFailureError) Unwrap() error {
	return e.err
}

func (e activationAuthFailureError) GatewayAuthFailure() string {
	return e.class
}

// GatewayAuthFailureLogFields projects only immutable physical-round evidence
// carried by this activation failure; a plain remote status remains unknown.
func (e activationAuthFailureError) GatewayAuthFailureLogFields() []wklog.Field {
	fields := presencelog.AppendRecoveryProviderFailure(nil, e.err)
	if hash, ok := presence.ActivationFailureRouteHash(e.err); ok {
		fields = append(fields, wklog.String("activation_route_hash", hex.EncodeToString(hash[:])))
	}
	return fields
}

func classifyActivationError(err error) error {
	if err == nil {
		return nil
	}
	class := ""
	switch {
	case errors.Is(err, authoritypresence.ErrRouteNotReady):
		class = "activation_route_not_ready"
	case errors.Is(err, authoritypresence.ErrNotLeader):
		class = "activation_not_leader"
	case errors.Is(err, authoritypresence.ErrStaleRoute):
		class = "activation_stale_route"
	case errors.Is(err, context.Canceled):
		class = "activation_context_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		class = "activation_context_deadline"
	}
	if class == "" {
		// Unclassified failures (for example stale generation) keep the
		// generic class but still project the recovery evidence they carry,
		// so operators see the failed step and owner coverage (#1097).
		if !hasActivationEvidence(err) {
			return err
		}
		class = "activation_error"
	}
	return activationAuthFailureError{class: class, err: err}
}

// hasActivationEvidence reports whether err carries immutable recovery or
// route evidence worth projecting into the gateway auth-failure log.
func hasActivationEvidence(err error) bool {
	if _, ok := presence.FullRecoveryFailure(err); ok {
		return true
	}
	if _, ok := presence.RecoveryProviderFailure(err); ok {
		return true
	}
	_, ok := presence.ActivationFailureRouteHash(err)
	return ok
}
