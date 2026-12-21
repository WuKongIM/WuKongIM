package gateway

import (
	"errors"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/usecase/message"
	coregateway "github.com/WuKongIM/WuKongIM/pkg/gateway"
	"github.com/WuKongIM/WuKongIM/pkg/gateway/session"
	gatewaytypes "github.com/WuKongIM/WuKongIM/pkg/gateway/types"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

// DeferredMessageUsecase joins preparation and transfers serialized emissions
// followed by one completion. A returned error transfers no callbacks.
type DeferredMessageUsecase interface {
	SubmitBatchEach([]message.SendBatchItem, func(int, message.SendBatchItemResult) error, func(error)) error
}

// WithDeferredSends shares this handler's session lifecycle and terminal binding,
// exposing deferred SEND only when composition supplies its owned message port.
func (h *Handler) WithDeferredSends(messages DeferredMessageUsecase) coregateway.Handler {
	if messages == nil {
		return h
	}
	return &deferredHandler{Handler: h, messages: messages}
}

type deferredHandler struct {
	*Handler
	messages     DeferredMessageUsecase
	orderChannel func(uid, id string, kind uint8) message.ChannelID
}

// WithChannelOrderedDeferredSends binds canonical Channel ordering for the
// product gateway. Its Send hook must preserve the target.
func (h *Handler) WithChannelOrderedDeferredSends(messages *message.App) coregateway.Handler {
	if messages == nil {
		return h
	}
	return &deferredHandler{
		Handler: h, messages: messages, orderChannel: messages.GatewaySendOrderKey,
	}
}

// SendOrderKey enables per-Channel ordering only for negotiated WKProto.
func (h *deferredHandler) SendOrderKey(s session.Session, channelID string, channelType uint8) coregateway.SendOrderKey {
	if h.orderChannel == nil || s == nil || s.Value(gatewaytypes.SessionValueProtocolName) != "wkproto" {
		return coregateway.SendOrderKey{}
	}
	uid, _ := s.Value(coregateway.SessionValueUID).(string)
	key := h.orderChannel(uid, channelID, channelType)
	return coregateway.SendOrderKey{ID: key.ID, Type: key.Type}
}

type preparedGatewayBatch struct {
	contexts                         []coregateway.Context
	prechecked                       []bool
	precheckResults                  []message.SendResult
	precheckSources, precheckClasses []string
	validIndexes                     []int
	validItems                       []message.SendBatchItem
	traceFields                      []sendTraceFields
}

// deferredSendackWriter owns the value copy of one deferred SENDACK write so
// core may retain its publication callback beyond handler completion without
// allocating a closure or escaping a Context per message.
type deferredSendackWriter struct {
	handler *Handler
	ctx     coregateway.Context
	pkt     *frame.SendPacket
	result  message.SendResult
	source  string
	class   string
	trace   sendTraceFields
	writeFn func() error
}

var deferredSendackWriterPool sync.Pool

func acquireDeferredSendackWriter(
	h *Handler,
	ctx coregateway.Context,
	pkt *frame.SendPacket,
	result message.SendResult,
	source string,
	class string,
	trace sendTraceFields,
) *deferredSendackWriter {
	w, _ := deferredSendackWriterPool.Get().(*deferredSendackWriter)
	if w == nil {
		w = &deferredSendackWriter{}
		w.writeFn = w.write
	}
	w.handler = h
	w.ctx = ctx
	w.pkt = pkt
	w.result = result
	w.source = source
	w.class = class
	w.trace = trace
	return w
}

func (w *deferredSendackWriter) write() error {
	defer w.resetAndRelease()
	return w.handler.writeSendack(&w.ctx, w.pkt, w.result, w.source, w.class, w.trace)
}

func (w *deferredSendackWriter) resetAndRelease() {
	w.handler = nil
	w.ctx = coregateway.Context{}
	w.pkt = nil
	w.result = message.SendResult{}
	w.source = ""
	w.class = ""
	w.trace = sendTraceFields{}
	deferredSendackWriterPool.Put(w)
}

// singleDeferredGatewayState pools the per-call callback state for the common
// single-item OnSendBatchDeferred path, caching bound emitFn/doneFn closures.
type singleDeferredGatewayState struct {
	handler       *deferredHandler
	ctx           coregateway.Context
	pkt           *frame.SendPacket
	frameRelease  *coregateway.FrameReleaseControl
	traceEnabled  bool
	trace         sendTraceFields
	started       time.Time
	publish       func(int, func() error) error
	done          func(error)
	emitted       bool
	emissionCount int
	itemBuf       [1]message.SendBatchItem
	emitFn        func(int, message.SendBatchItemResult) error
	doneFn        func(error)
}

var singleDeferredGatewayStatePool sync.Pool

func acquireSingleDeferredGatewayState() *singleDeferredGatewayState {
	s, _ := singleDeferredGatewayStatePool.Get().(*singleDeferredGatewayState)
	if s == nil {
		s = &singleDeferredGatewayState{}
		s.emitFn = s.onEmit
		s.doneFn = s.onDone
	}
	return s
}

func (s *singleDeferredGatewayState) onEmit(index int, result message.SendBatchItemResult) error {
	s.emissionCount++
	if index != 0 || s.emitted {
		return ErrSendBatchResultCountMismatch
	}
	s.emitted = true
	if result.PayloadNotRetained {
		s.frameRelease.AllowRelease()
	}
	sendResult := result.Result
	source := sendackSourceBatchResult
	class := sendackErrorClassNone
	if result.Err != nil {
		sendResult.Reason = reasonForError(result.Err)
		source = sendackSourceBatchResultError
		class = sendackErrorClassForError(result.Err)
		s.handler.logSendFailure(s.itemBuf[0].Command, source, class, result.Err)
	}
	var trace sendTraceFields
	if s.traceEnabled {
		duration := sendtraceElapsedSince(s.started)
		recordGatewayMessagesSend(s.itemBuf[0].Command, sendResult, class, duration)
		recordAttemptMessagesSend(s.itemBuf[0].Context, s.started, duration, sendResult, class)
		trace = s.trace
	}
	writer := acquireDeferredSendackWriter(s.handler.Handler, s.ctx, s.pkt, sendResult, source, class, trace)
	if err := s.publish(0, writer.writeFn); err != nil {
		writer.resetAndRelease()
		return err
	}
	return nil
}

func (s *singleDeferredGatewayState) onDone(err error) {
	if err == nil && !s.emitted {
		err = ErrSendBatchResultCountMismatch
	}
	if errors.Is(err, ErrSendBatchResultCountMismatch) {
		s.handler.logSendBatchResultCountMismatch(1, 1, s.emissionCount)
	}
	done := s.done
	s.resetAndRelease()
	done(err)
}

func (s *singleDeferredGatewayState) resetAndRelease() {
	s.handler = nil
	s.ctx = coregateway.Context{}
	s.pkt = nil
	s.frameRelease = nil
	s.traceEnabled = false
	s.trace = sendTraceFields{}
	s.started = time.Time{}
	s.publish = nil
	s.done = nil
	s.emitted = false
	s.emissionCount = 0
	s.itemBuf[0] = message.SendBatchItem{}
	singleDeferredGatewayStatePool.Put(s)
}

var _ coregateway.SingleDeferredSendHandler = (*deferredHandler)(nil)

// OnSendBatchDeferredOne handles a single deferred SEND frame passed by value
// so gateway core avoids allocating a temporary []SendBatchItem slice.
func (h *deferredHandler) OnSendBatchDeferredOne(item coregateway.SendBatchItem, publish func(int, func() error) error, done func(error)) error {
	if publish == nil || done == nil {
		return ErrSendBatchResultCountMismatch
	}
	return h.onSendBatchDeferredOne(item, publish, done)
}

func (h *deferredHandler) onSendBatchDeferredOne(item coregateway.SendBatchItem, publish func(int, func() error) error, done func(error)) error {
	ctx := item.Context
	if item.ReplyToken != "" {
		ctx.ReplyToken = item.ReplyToken
	}
	traceEnabled := sendtrace.Enabled()
	var traceIDGenerator TraceIDGenerator
	if traceEnabled {
		traceIDGenerator = h.traceIDGenerator
	}
	cmd, err := mapSendCommandWithPayload(&ctx, item.Frame, h.ownerNodeID, traceIDGenerator)
	if err != nil {
		if errors.Is(err, ErrUnauthenticatedSession) {
			item.FrameRelease.AllowRelease()
			writer := acquireDeferredSendackWriter(h.Handler, ctx, item.Frame, message.SendResult{Reason: message.ReasonAuthFail}, sendackSourceBatchPrecheck, sendackErrorClassUnauthenticated, sendTraceFields{})
			if pubErr := publish(0, writer.writeFn); pubErr != nil {
				writer.resetAndRelease()
				return pubErr
			}
			done(nil)
			return nil
		}
		item.FrameRelease.AllowRelease()
		h.logSendMappingFailure(&ctx, item.Frame, err)
		return err
	}
	var trace sendTraceFields
	if traceEnabled {
		trace = sendTraceFieldsFromContext(cmd, &ctx)
	}
	if ctx.RequestContext == nil {
		item.FrameRelease.AllowRelease()
		h.logMissingRequestContext(&ctx, item.Frame, sendackSourceBatchMissingRequestContext)
		writer := acquireDeferredSendackWriter(h.Handler, ctx, item.Frame, message.SendResult{Reason: message.ReasonSystemError}, sendackSourceBatchMissingRequestContext, sendackErrorClassMissingRequestContext, trace)
		if pubErr := publish(0, writer.writeFn); pubErr != nil {
			writer.resetAndRelease()
			return pubErr
		}
		done(nil)
		return nil
	}

	now := time.Now()
	state := acquireSingleDeferredGatewayState()
	state.handler = h
	state.ctx = ctx
	state.pkt = item.Frame
	state.frameRelease = item.FrameRelease
	state.traceEnabled = traceEnabled
	state.trace = trace
	if traceEnabled {
		state.started = now
	}
	state.publish = publish
	state.done = done
	state.emitted = false
	state.emissionCount = 0
	if cmd.PayloadOwned && !cmd.NoPersist {
		if lease, ok := item.FrameRelease.PayloadLease().(message.PayloadLease); ok {
			cmd.PayloadLease = lease
		}
	}
	state.itemBuf[0] = message.SendBatchItem{
		Context:      ctx.RequestContext,
		Deadline:     now.Add(h.sendTimeout),
		Command:      cmd,
		OrderChannel: message.ChannelID{ID: item.OrderKey.ID, Type: item.OrderKey.Type},
	}
	if err := h.messages.SubmitBatchEach(state.itemBuf[:1], state.emitFn, state.doneFn); err != nil {
		item.FrameRelease.AllowRelease()
		state.resetAndRelease()
		return err
	}
	return nil
}

func (h *deferredHandler) OnSendBatchDeferred(items []coregateway.SendBatchItem, publish func(int, func() error) error, done func(error)) error {
	if publish == nil || done == nil {
		return ErrSendBatchResultCountMismatch
	}
	if len(items) == 1 {
		return h.onSendBatchDeferredOne(items[0], publish, done)
	}
	batch, err := h.prepareSendBatch(items)
	if err != nil {
		return err
	}
	// Core may retain the published writer after preparation and result callbacks
	// return, and remains the sole cross-batch publication owner.
	queue := func(index int, result gatewayBatchSendack) error {
		writer := acquireDeferredSendackWriter(h.Handler, batch.contexts[index], items[index].Frame, result.result, result.source, result.class, result.trace)
		if err := publish(index, writer.writeFn); err != nil {
			writer.resetAndRelease()
			return err
		}
		return nil
	}
	if len(batch.prechecked) > 0 {
		for i := range items {
			if !batch.prechecked[i] {
				continue
			}
			items[i].FrameRelease.AllowRelease()
			result := gatewayBatchSendack{result: batch.precheckResults[i], source: batch.precheckSources[i], class: batch.precheckClasses[i]}
			if batch.traceFields != nil {
				result.trace = batch.traceFields[i]
			}
			if err := queue(i, result); err != nil {
				return err
			}
		}
	}
	if len(batch.validItems) == 0 {
		done(nil)
		return nil
	}
	var started time.Time
	if batch.traceFields != nil {
		started = time.Now()
	}
	emitted := make([]bool, len(batch.validItems))
	emittedCount, emissionCount := 0, 0
	return h.messages.SubmitBatchEach(batch.validItems, func(index int, result message.SendBatchItemResult) error {
		emissionCount++
		if index < 0 || index >= len(emitted) || emitted[index] {
			return ErrSendBatchResultCountMismatch
		}
		emitted[index] = true
		emittedCount++
		if result.PayloadNotRetained {
			items[batch.validIndexes[index]].FrameRelease.AllowRelease()
		}
		return queue(batch.validIndexes[index], h.sendBatchCompletion(batch, index, result, started))
	}, func(err error) {
		if err == nil && emittedCount != len(emitted) {
			err = ErrSendBatchResultCountMismatch
		}
		if errors.Is(err, ErrSendBatchResultCountMismatch) {
			h.logSendBatchResultCountMismatch(len(items), len(emitted), emissionCount)
		}
		done(err)
	})
}

func (h *Handler) sendBatchCompletion(batch *preparedGatewayBatch, index int, result message.SendBatchItemResult, started time.Time) gatewayBatchSendack {
	completion := gatewayBatchSendack{result: result.Result, source: sendackSourceBatchResult, class: sendackErrorClassNone}
	if result.Err != nil {
		completion.result.Reason = reasonForError(result.Err)
		completion.source = sendackSourceBatchResultError
		completion.class = sendackErrorClassForError(result.Err)
		h.logSendFailure(batch.validItems[index].Command, completion.source, completion.class, result.Err)
	}
	if batch.traceFields != nil {
		duration := sendtraceElapsedSince(started)
		recordGatewayMessagesSend(batch.validItems[index].Command, completion.result, completion.class, duration)
		recordAttemptMessagesSend(batch.validItems[index].Context, started, duration, completion.result, completion.class)
		completion.trace = batch.traceFields[batch.validIndexes[index]]
	}
	return completion
}

// prepareSendBatch shares protocol mapping and prechecks between joined and deferred entries.
func (h *Handler) prepareSendBatch(items []coregateway.SendBatchItem) (*preparedGatewayBatch, error) {
	contexts := make([]coregateway.Context, len(items))
	var (
		prechecked      []bool
		precheckResults []message.SendResult
		precheckSources []string
		precheckClasses []string
	)
	ensurePrecheck := func() {
		if prechecked == nil {
			prechecked = make([]bool, len(items))
			precheckResults = make([]message.SendResult, len(items))
			precheckSources = make([]string, len(items))
			precheckClasses = make([]string, len(items))
		}
	}
	validIndexes := make([]int, 0, len(items))
	validItems := make([]message.SendBatchItem, 0, len(items))
	deadline := time.Now().Add(h.sendTimeout)
	var traceIDGenerator TraceIDGenerator
	var traceFields []sendTraceFields
	if sendtrace.Enabled() {
		traceIDGenerator = h.traceIDGenerator
		traceFields = make([]sendTraceFields, len(items))
	}

	for i := range items {
		item := items[i]
		contexts[i] = item.Context
		if item.ReplyToken != "" {
			contexts[i].ReplyToken = item.ReplyToken
		}
		ctx := &contexts[i]
		cmd, err := mapSendCommandWithPayload(ctx, item.Frame, h.ownerNodeID, traceIDGenerator)
		if err != nil {
			if errors.Is(err, ErrUnauthenticatedSession) {
				ensurePrecheck()
				prechecked[i] = true
				precheckResults[i].Reason = message.ReasonAuthFail
				precheckSources[i] = sendackSourceBatchPrecheck
				precheckClasses[i] = sendackErrorClassUnauthenticated
				continue
			}
			h.logSendMappingFailure(ctx, item.Frame, err)
			return nil, err
		}
		if traceFields != nil {
			traceFields[i] = sendTraceFieldsFromContext(cmd, ctx)
		}
		if ctx.RequestContext == nil {
			ensurePrecheck()
			prechecked[i] = true
			precheckResults[i].Reason = message.ReasonSystemError
			precheckSources[i] = sendackSourceBatchMissingRequestContext
			precheckClasses[i] = sendackErrorClassMissingRequestContext
			h.logMissingRequestContext(ctx, item.Frame, sendackSourceBatchMissingRequestContext)
			continue
		}
		if cmd.PayloadOwned && !cmd.NoPersist {
			if lease, ok := item.FrameRelease.PayloadLease().(message.PayloadLease); ok {
				cmd.PayloadLease = lease
			}
		}
		validIndexes = append(validIndexes, i)
		validItems = append(validItems, message.SendBatchItem{
			Context: ctx.RequestContext, Deadline: deadline, Command: cmd,
			OrderChannel: message.ChannelID{ID: item.OrderKey.ID, Type: item.OrderKey.Type},
		})
	}
	return &preparedGatewayBatch{contexts: contexts, prechecked: prechecked, precheckResults: precheckResults, precheckSources: precheckSources, precheckClasses: precheckClasses, validIndexes: validIndexes, validItems: validItems, traceFields: traceFields}, nil
}
