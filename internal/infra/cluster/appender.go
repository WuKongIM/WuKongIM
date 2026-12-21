package cluster

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	pkgcluster "github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

const (
	channelAppendDefaultAttempt = 1
	maxPooledChannelMessagesCap = 64

	channelAppendTraceErrorCodeRouteNotReady   = "route_not_ready"
	channelAppendTraceErrorCodeStaleRoute      = "stale_route"
	channelAppendTraceErrorCodeNotLeader       = "not_leader"
	channelAppendTraceErrorCodeChannelNotFound = "channel_not_found"
	channelAppendTraceErrorCodeBackpressured   = "backpressured"
	channelAppendTraceErrorCodeAppendFailed    = "append_failed"
	channelAppendTraceErrorCodeCanceled        = "canceled"
	channelAppendTraceErrorCodeTimeout         = "timeout"
	channelAppendTraceErrorCodeOther           = "other"
)

var errChannelAppendResultMissing = errors.New("internal/infra/cluster: append result missing")

type pooledChannelMessages struct {
	msgs     []channelruntime.Message
	resItems []channelruntime.AppendBatchItemResult
}

var channelMessagesPool = sync.Pool{
	New: func() any {
		return &pooledChannelMessages{
			msgs:     make([]channelruntime.Message, 0, 4),
			resItems: make([]channelruntime.AppendBatchItemResult, 0, 4),
		}
	},
}

func borrowChannelMessages(n int) *pooledChannelMessages {
	if n > maxPooledChannelMessagesCap {
		return nil
	}
	buf := channelMessagesPool.Get().(*pooledChannelMessages)
	if cap(buf.msgs) < n {
		buf.msgs = make([]channelruntime.Message, 0, n)
	} else {
		buf.msgs = buf.msgs[:0]
	}
	if cap(buf.resItems) < n {
		buf.resItems = make([]channelruntime.AppendBatchItemResult, 0, n)
	} else {
		buf.resItems = buf.resItems[:0]
	}
	return buf
}

func releaseChannelMessages(buf *pooledChannelMessages) {
	if buf == nil {
		return
	}
	if cap(buf.msgs) > maxPooledChannelMessagesCap || cap(buf.resItems) > maxPooledChannelMessagesCap {
		buf.msgs = nil
		buf.resItems = nil
		return
	}
	clear(buf.msgs)
	buf.msgs = buf.msgs[:0]
	clear(buf.resItems)
	buf.resItems = buf.resItems[:0]
	channelMessagesPool.Put(buf)
}

type channelBatchAppenderInto interface {
	AppendChannelBatchInto(context.Context, channelruntime.AppendBatchRequest, []channelruntime.AppendBatchItemResult) (channelruntime.AppendBatchResult, error)
}

// ChannelAppendNode is the cluster append surface used by internal.
type ChannelAppendNode interface {
	AppendChannelBatch(context.Context, channelruntime.AppendBatchRequest) (channelruntime.AppendBatchResult, error)
}

// ChannelAppender adapts cluster channel append to the channelappend append port.
type ChannelAppender struct {
	node             ChannelAppendNode
	logger           wklog.Logger
	nonRetainingNode bool
}

// NewChannelAppender creates a ChannelAppender.
func NewChannelAppender(node ChannelAppendNode, logger ...wklog.Logger) *ChannelAppender {
	_, isConcreteNode := node.(*pkgcluster.Node)
	appender := &ChannelAppender{
		node:             node,
		nonRetainingNode: isConcreteNode,
	}
	if len(logger) > 0 {
		appender.logger = logger[0]
	}
	return appender
}

// SupportsPayloadLease reports whether the underlying cluster node honors
// ch.Message.PayloadLease across durable quorum and trailing-follower writes.
func (a *ChannelAppender) SupportsPayloadLease() bool {
	if a == nil || a.node == nil {
		return false
	}
	sup, ok := a.node.(interface{ SupportsPayloadLease() bool })
	return ok && sup.SupportsPayloadLease()
}

// AppendBatch appends a channelappend message batch through cluster.
func (a *ChannelAppender) AppendBatch(ctx context.Context, req channelappend.AppendBatchRequest) (channelappend.AppendBatchResult, error) {
	return a.AppendBatchInto(ctx, req, nil)
}

// AppendBatchInto appends a channelappend message batch through cluster,
// reusing dst for returned item results when capacity permits.
func (a *ChannelAppender) AppendBatchInto(ctx context.Context, req channelappend.AppendBatchRequest, dst []channelappend.AppendBatchItemResult) (channelappend.AppendBatchResult, error) {
	if a == nil || a.node == nil {
		return channelappend.AppendBatchResult{}, channelappend.ErrAppenderRequired
	}
	traceEnabled := appendRequestHasTrace(req) && sendtrace.Enabled()
	var startedAt time.Time
	if traceEnabled {
		startedAt = time.Now()
	}
	attempt := req.Attempt
	if attempt <= 0 {
		attempt = channelAppendDefaultAttempt
	}
	var (
		pooledMsgs *pooledChannelMessages
		msgs       []channelruntime.Message
	)
	if a.nonRetainingNode {
		pooledMsgs = borrowChannelMessages(len(req.Messages))
	}
	if pooledMsgs != nil {
		msgs = toChannelMessagesInto(pooledMsgs.msgs[:0], req.Messages, req.PayloadsImmutable)
		pooledMsgs.msgs = msgs
	} else {
		msgs = toChannelMessagesInto(nil, req.Messages, req.PayloadsImmutable)
	}
	channelReq := channelruntime.AppendBatchRequest{
		ChannelID:                 channelruntime.ChannelID{ID: req.ChannelID.ID, Type: req.ChannelID.Type},
		ExpectedChannelEpoch:      req.ExpectedEpoch,
		ExpectedLeaderEpoch:       req.ExpectedLeaderEpoch,
		ExpectedRouteGeneration:   req.ExpectedRouteGeneration,
		Messages:                  msgs,
		PayloadsImmutable:         true,
		TraceID:                   req.TraceID,
		ChannelKey:                req.ChannelKey,
		Attempt:                   attempt,
		CommitMode:                toChannelCommitMode(req.CommitMode),
		OmitResultPayload:         req.OmitResultPayload,
		ServerAllocatedMessageIDs: req.ServerAllocatedMessageIDs,
	}
	var (
		res channelruntime.AppendBatchResult
		err error
	)
	if pooledMsgs != nil {
		if into, ok := a.node.(channelBatchAppenderInto); ok {
			res, err = into.AppendChannelBatchInto(ctx, channelReq, pooledMsgs.resItems[:0])
			if err == nil && cap(res.Items) <= maxPooledChannelMessagesCap && cap(res.Items) > cap(pooledMsgs.resItems) {
				pooledMsgs.resItems = res.Items
			}
		} else {
			res, err = a.node.AppendChannelBatch(ctx, channelReq)
		}
	} else {
		res, err = a.node.AppendChannelBatch(ctx, channelReq)
	}
	if err != nil {
		// Retire pooledMsgs on error (e.g. caller context canceled while an
		// admitted reactor append op may still read req.Messages asynchronously).
		mappedErr := mapAppendError(err)
		// A generic append failure can still be recovered by the channelappend
		// runtime through a durable idempotency lookup. That runtime owns the
		// final recovered/unresolved outcome, so logging ERROR here would report
		// successful retries as failures.
		if !errors.Is(mappedErr, channelappend.ErrAppendFailed) {
			a.logAppendChannelBatchError(req, err, mappedErr)
		}
		if traceEnabled {
			recordChannelAppendTrace(req, nil, mappedErr, sendtrace.Elapsed(startedAt, time.Now()))
		}
		return channelappend.AppendBatchResult{}, mappedErr
	}
	if traceEnabled {
		recordChannelAppendTrace(req, res.Items, nil, sendtrace.Elapsed(startedAt, time.Now()))
	}
	out := fromChannelAppendResultInto(dst, res)
	releaseChannelMessages(pooledMsgs)
	return out, nil
}

func (a *ChannelAppender) logAppendChannelBatchError(req channelappend.AppendBatchRequest, rawErr error, mappedErr error) {
	logger := a.loggerOrNop()
	traceResult, errorCode := channelAppendTraceOutcome(mappedErr)
	logger.Error("channel append batch failed",
		wklog.Event("internal.infra.cluster.channel_append_batch_failed"),
		wklog.ChannelID(req.ChannelID.ID),
		wklog.ChannelType(int64(req.ChannelID.Type)),
		wklog.String("channelKey", req.ChannelKey),
		wklog.TraceID(req.TraceID),
		wklog.Uint64("expectedEpoch", req.ExpectedEpoch),
		wklog.Uint64("expectedLeaderEpoch", req.ExpectedLeaderEpoch),
		wklog.Attempt(normalizedChannelAppendAttempt(req.Attempt)),
		wklog.Int("records", len(req.Messages)),
		wklog.Result(errorCode),
		wklog.String("traceResult", string(traceResult)),
		wklog.String("errorCode", errorCode),
		wklog.Error(rawErr),
	)
}

func (a *ChannelAppender) loggerOrNop() wklog.Logger {
	if a == nil || a.logger == nil {
		return wklog.NewNop()
	}
	return a.logger
}

func normalizedChannelAppendAttempt(attempt int) int {
	if attempt <= 0 {
		return channelAppendDefaultAttempt
	}
	return attempt
}

func toChannelMessages(in []channelappend.Message) []channelruntime.Message {
	return toChannelMessagesInto(nil, in, false)
}

func toChannelMessagesInto(dst []channelruntime.Message, in []channelappend.Message, payloadsImmutable bool) []channelruntime.Message {
	var out []channelruntime.Message
	if cap(dst) >= len(in) {
		out = dst[:0]
	} else {
		out = make([]channelruntime.Message, 0, len(in))
	}
	for _, msg := range in {
		payload := msg.Payload
		meta := msg.PublicationMetadata
		if !payloadsImmutable {
			payload = append([]byte(nil), payload...)
			meta = append([]byte(nil), meta...)
		}
		var payloadLease channelruntime.PayloadLease
		if payloadsImmutable {
			payloadLease = msg.PayloadLease
		}
		out = append(out, channelruntime.Message{
			MessageID:           msg.MessageID,
			MessageSeq:          msg.MessageSeq,
			ChannelID:           msg.ChannelID,
			ChannelType:         msg.ChannelType,
			Setting:             msg.Setting,
			FromUID:             msg.FromUID,
			ClientMsgNo:         msg.ClientMsgNo,
			TraceID:             msg.TraceID,
			ChannelKey:          msg.ChannelKey,
			Payload:             payload,
			PayloadLease:        payloadLease,
			PublicationMetadata: meta,
			SyncOnce:            msg.SyncOnce,
			RedDot:              msg.RedDot,
			Expire:              msg.Expire,
			ServerTimestampMS:   msg.ServerTimestampMS,
		})
	}
	return out
}

func toChannelCommitMode(mode channelappend.CommitMode) channelruntime.CommitMode {
	if mode == channelappend.CommitModeLocal {
		return channelruntime.CommitModeLocal
	}
	return channelruntime.CommitModeQuorum
}

func fromChannelAppendResult(res channelruntime.AppendBatchResult) channelappend.AppendBatchResult {
	return fromChannelAppendResultInto(nil, res)
}

func fromChannelAppendResultInto(dst []channelappend.AppendBatchItemResult, res channelruntime.AppendBatchResult) channelappend.AppendBatchResult {
	var items []channelappend.AppendBatchItemResult
	if cap(dst) >= len(res.Items) {
		items = dst[:0]
	} else {
		items = make([]channelappend.AppendBatchItemResult, 0, len(res.Items))
	}
	for _, item := range res.Items {
		items = append(items, channelappend.AppendBatchItemResult{
			MessageID:  item.MessageID,
			MessageSeq: item.MessageSeq,
			Message:    fromChannelMessage(item.Message),
			Err:        mapAppendError(item.Err),
		})
	}
	return channelappend.AppendBatchResult{Items: items}
}

func fromChannelMessage(msg channelruntime.Message) channelappend.Message {
	return channelappend.Message{
		MessageID:           msg.MessageID,
		MessageSeq:          msg.MessageSeq,
		ChannelID:           msg.ChannelID,
		ChannelType:         msg.ChannelType,
		Setting:             msg.Setting,
		FromUID:             msg.FromUID,
		ClientMsgNo:         msg.ClientMsgNo,
		TraceID:             msg.TraceID,
		ChannelKey:          msg.ChannelKey,
		Payload:             append([]byte(nil), msg.Payload...),
		PublicationMetadata: append([]byte(nil), msg.PublicationMetadata...),
		SyncOnce:            msg.SyncOnce,
		RedDot:              msg.RedDot,
		Expire:              msg.Expire,
		ServerTimestampMS:   msg.ServerTimestampMS,
	}
}

func recordChannelAppendTrace(req channelappend.AppendBatchRequest, items []channelruntime.AppendBatchItemResult, batchErr error, duration time.Duration) {
	if !appendRequestHasTrace(req) || !sendtrace.Enabled() {
		return
	}
	recorded := false
	for i, msg := range req.Messages {
		if msg.TraceID == "" {
			continue
		}
		recordChannelAppendTraceForMessage(req, msg, itemMessageSeq(items, i), itemAppendError(items, i, batchErr), duration)
		recorded = true
	}
	if recorded {
		return
	}
	var first channelappend.Message
	if len(req.Messages) > 0 {
		first = req.Messages[0]
	}
	err := batchErr
	if len(req.Messages) > 0 {
		err = itemAppendError(items, 0, batchErr)
	}
	recordChannelAppendTraceForMessage(req, first, itemMessageSeq(items, 0), err, duration)
}

func recordChannelAppendTraceForMessage(req channelappend.AppendBatchRequest, msg channelappend.Message, messageSeq uint64, err error, duration time.Duration) {
	traceID := msg.TraceID
	if traceID == "" {
		traceID = req.TraceID
	}
	if traceID == "" {
		return
	}
	channelKey := msg.ChannelKey
	if channelKey == "" {
		channelKey = req.ChannelKey
	}
	if channelKey == "" {
		channelKey = sendtrace.ChannelKeyFromID(req.ChannelID.ID, req.ChannelID.Type)
	}
	attempt := req.Attempt
	attempt = normalizedChannelAppendAttempt(attempt)
	result, errorCode := channelAppendTraceOutcome(err)
	event := sendtrace.Event{
		Stage:       sendtrace.StageChannelAppendLocal,
		TraceID:     traceID,
		Duration:    duration,
		ChannelKey:  channelKey,
		ClientMsgNo: msg.ClientMsgNo,
		MessageSeq:  messageSeq,
		FromUID:     msg.FromUID,
		Result:      result,
		ErrorCode:   errorCode,
		Attempt:     attempt,
		RecordCount: len(req.Messages),
	}
	if err != nil {
		event.Error = err.Error()
	}
	sendtrace.Record(event)
}

func appendRequestHasTrace(req channelappend.AppendBatchRequest) bool {
	if req.TraceID != "" {
		return true
	}
	for _, msg := range req.Messages {
		if msg.TraceID != "" {
			return true
		}
	}
	return false
}

func itemMessageSeq(items []channelruntime.AppendBatchItemResult, index int) uint64 {
	if index < 0 || index >= len(items) {
		return 0
	}
	if items[index].MessageSeq != 0 {
		return items[index].MessageSeq
	}
	return items[index].Message.MessageSeq
}

func itemAppendError(items []channelruntime.AppendBatchItemResult, index int, batchErr error) error {
	if batchErr != nil {
		return batchErr
	}
	if index < 0 || index >= len(items) {
		return mapAppendError(errChannelAppendResultMissing)
	}
	return mapAppendError(items[index].Err)
}

func channelAppendTraceOutcome(err error) (sendtrace.Result, string) {
	switch {
	case err == nil:
		return sendtrace.ResultOK, ""
	case errors.Is(err, context.Canceled):
		return sendtrace.ResultCanceled, channelAppendTraceErrorCodeCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return sendtrace.ResultTimeout, channelAppendTraceErrorCodeTimeout
	case errors.Is(err, channelappend.ErrRouteNotReady):
		return sendtrace.ResultError, channelAppendTraceErrorCodeRouteNotReady
	case errors.Is(err, channelappend.ErrStaleRoute):
		return sendtrace.ResultError, channelAppendTraceErrorCodeStaleRoute
	case errors.Is(err, channelappend.ErrNotLeader):
		return sendtrace.ResultError, channelAppendTraceErrorCodeNotLeader
	case errors.Is(err, channelappend.ErrChannelNotFound):
		return sendtrace.ResultError, channelAppendTraceErrorCodeChannelNotFound
	case errors.Is(err, channelappend.ErrBackpressured):
		return sendtrace.ResultError, channelAppendTraceErrorCodeBackpressured
	case errors.Is(err, channelappend.ErrAppendFailed):
		return sendtrace.ResultError, channelAppendTraceErrorCodeAppendFailed
	default:
		return sendtrace.ResultError, channelAppendTraceErrorCodeOther
	}
}
