package message

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
)

// BatchAdmission atomically accepts prepared items or returns an error without
// invoking complete. On success complete runs exactly once, possibly before
// Submit returns. Implementations copy descriptors, retain immutable payloads,
// bound all accepted ownership and preserve overlapping canonical Channel order.
type BatchAdmission interface {
	Submit([]SendBatchItem, func([]SendBatchItemResult)) error
}

// SubmitBatchEach joins permission, directory and hooks before returning, while
// accepted append work completes asynchronously. Callers serialize preparation
// and order publication across batches by OrderChannel, or by session when
// absent. They retain payloads and capacity until complete returns. Within this
// batch emit follows the same grouping and is serialized. Its first error
// suppresses further emits but never skips completion.
// Nil error transfers exactly one complete call, which may run before return.
// Item rejections are results; a returned error transfers no ownership.
func (a *App) SubmitBatchEach(items []SendBatchItem, emit func(int, SendBatchItemResult) error, complete func(error)) error {
	if emit == nil || complete == nil {
		return ErrSendBatchEmitterRequired
	}
	if a == nil || a.batchAdmission == nil {
		return ErrRouteNotReady
	}
	if len(items) == 1 {
		a.submitBatchEachOne(items[0], emit, a.batchAdmission, complete)
		return nil
	}
	_ = a.sendBatchEach(items, emit, a.batchAdmission, complete)
	return nil
}

type singleSubmitCallback struct {
	app                     *App
	emit                    func(int, SendBatchItemResult) error
	deadlineCtx             *sendDeadlineContext
	complete                func(error)
	invariantErr            error
	deadline                time.Time
	permissionDuration      time.Duration
	preAppendDuration       time.Duration
	startedAt               time.Time
	traceEnabled            bool
	recycleDeadline         bool
	allowPayloadNotRetained bool
	trace                   sendBatchPublicationTrace
	// cb and cbOne cache the bound method values once per pooled object so
	// single-item SubmitBatchEach incurs zero closure allocation on the hot path.
	cb    func([]SendBatchItemResult)
	cbOne func(SendBatchItemResult)
	done  atomic.Bool
}

type singleBatchAdmission interface {
	SubmitOne(SendBatchItem, func(SendBatchItemResult)) error
}

// ephemeralContextBatchAdmission optionally signals that a BatchAdmission
// implementation joins all routing/storage uses of admitted item contexts and
// drops its item.Context references before invoking the completion callback.
type ephemeralContextBatchAdmission interface {
	ReleasesItemContextsBeforeCallback() bool
}

var singleSubmitCallbackPool sync.Pool

var singleSendBatchItemBufPool = sync.Pool{
	New: func() any {
		return new([1]SendBatchItem)
	},
}

func acquireSingleSubmitCallback() *singleSubmitCallback {
	s, _ := singleSubmitCallbackPool.Get().(*singleSubmitCallback)
	if s == nil {
		s = &singleSubmitCallback{}
		s.cb = s.finish
		s.cbOne = s.finishOne
	}
	s.done.Store(false)
	return s
}

func (s *singleSubmitCallback) finish(results []SendBatchItemResult) {
	var result SendBatchItemResult
	if len(results) != 1 {
		result = SendBatchItemResult{Result: SendResult{Reason: ReasonSystemError}, Err: ErrSendBatchEmissionMismatch}
	} else {
		result = results[0]
	}
	s.finishOne(result)
}

func (s *singleSubmitCallback) finishOne(result SendBatchItemResult) {
	if !s.done.CompareAndSwap(false, true) {
		return
	}
	var readyAt time.Time
	if s.traceEnabled {
		readyAt = time.Now()
	}
	app := s.app
	emit := s.emit
	deadlineCtx := s.deadlineCtx
	complete := s.complete
	invariantErr := s.invariantErr
	deadline := s.deadline
	permissionDuration := s.permissionDuration
	preAppendDuration := s.preAppendDuration
	startedAt := s.startedAt
	traceEnabled := s.traceEnabled
	recycleDeadline := s.recycleDeadline
	allowPayloadNotRetained := s.allowPayloadNotRetained
	trace := s.trace

	s.resetAndRelease()

	if !allowPayloadNotRetained {
		result.PayloadNotRetained = false
	}

	duration := time.Since(startedAt)
	stageResult := sendBatchStageResultOK
	if result.Err != nil {
		stageResult = sendBatchStageResultErr
	}
	result.Err = annotateSendBatchTimeout(result.Err, SendBatchFailureDiagnostics{
		FailedStage:                sendBatchStageSubmitter,
		Permission:                 permissionDuration,
		PreAppend:                  preAppendDuration,
		Submitter:                  duration,
		DeadlineBudgetBeforeSubmit: sendBatchDeadlineBudget(deadline, startedAt),
	})
	app.observeSendBatchStage(sendBatchStageSubmitter, stageResult, 1, duration)
	if traceEnabled {
		recordSinglePublicationWait(trace, readyAt)
	}
	emitErr := emit(0, result)
	if recycleDeadline && result.Err == nil && emitErr == nil && invariantErr == nil {
		deadlineCtx.release()
	} else {
		deadlineCtx.cancel()
	}
	if invariantErr != nil {
		emitErr = errors.Join(emitErr, invariantErr)
	}
	complete(emitErr)
}

func (s *singleSubmitCallback) finishRejected(rejectErr error) {
	if !s.done.CompareAndSwap(false, true) {
		return
	}
	var readyAt time.Time
	if s.traceEnabled {
		readyAt = time.Now()
	}
	app := s.app
	emit := s.emit
	deadlineCtx := s.deadlineCtx
	complete := s.complete
	invariantErr := s.invariantErr
	deadline := s.deadline
	permissionDuration := s.permissionDuration
	preAppendDuration := s.preAppendDuration
	startedAt := s.startedAt
	traceEnabled := s.traceEnabled
	allowPayloadNotRetained := s.allowPayloadNotRetained
	trace := s.trace

	s.resetAndRelease()

	duration := time.Since(startedAt)
	result := SendBatchItemResult{
		PayloadNotRetained: allowPayloadNotRetained,
		Err: annotateSendBatchTimeout(rejectErr, SendBatchFailureDiagnostics{
			FailedStage:                sendBatchStageSubmitter,
			Permission:                 permissionDuration,
			PreAppend:                  preAppendDuration,
			Submitter:                  duration,
			DeadlineBudgetBeforeSubmit: sendBatchDeadlineBudget(deadline, startedAt),
		}),
	}
	app.observeSendBatchStage(sendBatchStageSubmitter, sendBatchStageResultErr, 1, duration)
	if traceEnabled {
		recordSinglePublicationWait(trace, readyAt)
	}
	emitErr := emit(0, result)
	deadlineCtx.cancel()
	if invariantErr != nil {
		emitErr = errors.Join(emitErr, invariantErr)
	}
	complete(emitErr)
}

func (s *singleSubmitCallback) resetAndRelease() {
	s.app = nil
	s.emit = nil
	s.deadlineCtx = nil
	s.complete = nil
	s.invariantErr = nil
	s.deadline = time.Time{}
	s.permissionDuration = 0
	s.preAppendDuration = 0
	s.startedAt = time.Time{}
	s.traceEnabled = false
	s.recycleDeadline = false
	s.allowPayloadNotRetained = false
	s.trace = sendBatchPublicationTrace{}
	singleSubmitCallbackPool.Put(s)
}

func recordSinglePublicationWait(trace sendBatchPublicationTrace, readyAt time.Time) {
	startedAt := time.Now()
	if readyAt.IsZero() || startedAt.Before(readyAt) {
		return
	}
	sendtrace.Record(sendtrace.Event{
		Stage:       sendtrace.StageMessageResultPublicationWait,
		At:          readyAt,
		Duration:    startedAt.Sub(readyAt),
		TraceID:     trace.traceID,
		ClientMsgNo: trace.clientMsgNo,
		NodeID:      trace.nodeID,
		Result:      sendtrace.ResultOK,
	})
}

func finishSingleBatchEmit(
	emit func(int, SendBatchItemResult) error,
	deadlineCtx *sendDeadlineContext,
	complete func(error),
	invariantErr error,
	res SendBatchItemResult,
	traceEnabled bool,
	trace sendBatchPublicationTrace,
) {
	if traceEnabled {
		recordSinglePublicationWait(trace, time.Now())
	}
	emitErr := emit(0, res)
	deadlineCtx.cancel()
	if invariantErr != nil {
		emitErr = errors.Join(emitErr, invariantErr)
	}
	complete(emitErr)
}

// submitBatchEachOne executes a single-item SubmitBatchEach with identical
// permission, thread-root, person-directory, beforeSendHook, deadline, trace,
// and async admission contracts while bypassing multi-session scheduling tables.
func (a *App) submitBatchEachOne(item SendBatchItem, emit func(int, SendBatchItemResult) error, admission BatchAdmission, complete func(error)) {
	item, deadlineCtx := a.bindSendBatchItemDeadlineCtx(item)
	ctx := item.Context
	if ctx == nil {
		ctx = context.Background()
	}
	traceEnabled := sendtrace.Enabled()
	var trace sendBatchPublicationTrace
	if traceEnabled {
		trace = sendBatchPublicationTrace{
			traceID:     item.Command.TraceID,
			clientMsgNo: item.Command.ClientMsgNo,
			nodeID:      item.Command.SenderNodeID,
		}
	}

	permissionStartedAt := time.Now()
	outcome := a.resolveSingleSendPermission(ctx, item)
	permissionResult := sendBatchStageResultOK
	if outcome.err != nil {
		permissionResult = sendBatchStageResultErr
	}
	permissionDuration := time.Since(permissionStartedAt)
	a.observeSendBatchStage(sendBatchStagePermission, permissionResult, 1, permissionDuration)
	recordPreparationAttempt(ctx, sendtrace.StageMessagePermissionBatch, permissionStartedAt, permissionDuration, permissionResult)
	if outcome.err != nil || outcome.reason != ReasonSuccess {
		finishSingleBatchEmit(emit, deadlineCtx, complete, nil, SendBatchItemResult{
			Result:             SendResult{Reason: outcome.reason},
			Err:                outcome.err,
			PayloadNotRetained: true,
		}, traceEnabled, trace)
		return
	}
	item.Command.ChannelID = outcome.channelID
	if item.Command.ChannelType == channelTypeThread {
		if rootReason, rootErr := a.validateThreadRootForSend(ctx, item.Command); rootErr != nil || rootReason != ReasonSuccess {
			finishSingleBatchEmit(emit, deadlineCtx, complete, nil, SendBatchItemResult{
				Result:             SendResult{Reason: rootReason},
				Err:                rootErr,
				PayloadNotRetained: true,
			}, traceEnabled, trace)
			return
		}
	}

	preAppendStartedAt := time.Now()
	var fact *PersonDirectoryChannelFact
	if outcome.hasPersonDirectoryFact {
		fact = &outcome.personDirectoryFactVal
	}
	directoryErr, invariantErr := a.admitSinglePersonDirectory(ctx, &item.Command, fact)
	if directoryErr != nil {
		finishSingleBatchEmit(emit, deadlineCtx, complete, invariantErr, SendBatchItemResult{
			Result:             SendResult{Reason: ReasonSystemError},
			Err:                directoryErr,
			PayloadNotRetained: true,
		}, traceEnabled, trace)
		return
	}
	cmd, reason, hookErr, hookInvoked := a.beforeSendHookWithStatus(ctx, item.Command)
	preAppendResult := sendBatchStageResultOK
	if hookErr != nil {
		preAppendResult = sendBatchStageResultErr
	}
	preAppendDuration := time.Since(preAppendStartedAt)
	a.observeSendBatchStage(sendBatchStagePreAppend, preAppendResult, 1, preAppendDuration)
	recordPreparationAttempt(ctx, sendtrace.StageMessagePreAppend, preAppendStartedAt, preAppendDuration, preAppendResult)
	if hookErr != nil || reason != ReasonSuccess {
		finishSingleBatchEmit(emit, deadlineCtx, complete, invariantErr, SendBatchItemResult{
			Result:             SendResult{Reason: reason},
			Err:                hookErr,
			PayloadNotRetained: !hookInvoked && !item.Command.NoPersist,
		}, traceEnabled, trace)
		return
	}
	if hookInvoked || cmd.NoPersist {
		cmd.PayloadLease = nil
	}
	item.Command = cmd
	if outcome.channelMetadata.Valid && outcome.channelMetadata.ChannelID.ID == cmd.ChannelID && outcome.channelMetadata.ChannelID.Type == cmd.ChannelType && !cmd.RequestScoped && len(cmd.MessageScopedUIDs) == 0 {
		item.ChannelMetadata = outcome.channelMetadata
	} else {
		item.ChannelMetadata = AuthoritativeChannelMetadata{}
	}

	submitterStartedAt := time.Now()
	state := acquireSingleSubmitCallback()
	state.app = a
	state.emit = emit
	state.deadlineCtx = deadlineCtx
	state.complete = complete
	state.invariantErr = invariantErr
	state.deadline = item.Deadline
	state.permissionDuration = permissionDuration
	state.preAppendDuration = preAppendDuration
	state.startedAt = submitterStartedAt
	state.traceEnabled = traceEnabled
	state.recycleDeadline = a != nil && a.batchAdmissionReleasesContexts
	state.allowPayloadNotRetained = !hookInvoked && !cmd.NoPersist
	state.trace = trace

	var err error
	if oneAdm, ok := admission.(singleBatchAdmission); ok {
		err = oneAdm.SubmitOne(item, state.cbOne)
	} else {
		// BatchAdmission copies descriptors synchronously before returning, so a
		// caller-owned pooled buffer avoids heap-allocating []SendBatchItem without
		// racing against inline or asynchronous state.cb completion.
		itemBuf := singleSendBatchItemBufPool.Get().(*[1]SendBatchItem)
		itemBuf[0] = item
		err = admission.Submit(itemBuf[:1], state.cb)
		itemBuf[0] = SendBatchItem{}
		singleSendBatchItemBufPool.Put(itemBuf)
	}
	if err != nil {
		state.finishRejected(err)
	}
}

// sendBatchPublication owns only result publication. Preparation must never read
// its concurrently changing terminal flags to decide subsequent admission.
type sendBatchPublication struct {
	mu       sync.Mutex
	results  []SendBatchItemResult
	terminal []bool
	next     []int
	keys     []sendBatchOrderKey
	heads    map[sendBatchOrderKey]int
	pending  int
	prepared bool
	finished bool
	err      error
	emit     func(int, SendBatchItemResult) error
	cancel   func()
	complete func(error)
	// traces contains no payload or context and is absent when tracing is disabled.
	traces []sendBatchPublicationTrace
}

type sendBatchPublicationTrace struct {
	readyAt     time.Time
	traceID     string
	clientMsgNo string
	nodeID      uint64
}

func newSendBatchPublication(items []SendBatchItem, emit func(int, SendBatchItemResult) error, cancel func(), complete func(error)) *sendBatchPublication {
	p := &sendBatchPublication{results: make([]SendBatchItemResult, len(items)), terminal: make([]bool, len(items)), next: make([]int, len(items)), keys: make([]sendBatchOrderKey, len(items)), heads: make(map[sendBatchOrderKey]int), pending: len(items), emit: emit, cancel: cancel, complete: complete}
	if sendtrace.Enabled() {
		p.traces = make([]sendBatchPublicationTrace, len(items))
	}
	tails := make(map[sendBatchOrderKey]int)
	for i, item := range items {
		if p.traces != nil {
			p.traces[i] = sendBatchPublicationTrace{traceID: item.Command.TraceID, clientMsgNo: item.Command.ClientMsgNo, nodeID: item.Command.SenderNodeID}
		}
		p.next[i] = -1
		key := sendBatchOrderKeyFor(i, item)
		p.keys[i] = key
		if tail, ok := tails[key]; ok {
			p.next[tail] = i
		} else {
			p.heads[key] = i
		}
		tails[key] = i
	}
	return p
}

func (p *sendBatchPublication) finishItem(index int, result SendBatchItemResult) {
	var readyAt time.Time
	if p.traces != nil {
		readyAt = time.Now()
	}
	p.mu.Lock()
	if index < 0 || index >= len(p.results) || p.terminal[index] {
		p.err = errors.Join(p.err, ErrSendBatchEmissionMismatch)
		p.mu.Unlock()
		return
	}
	p.results[index] = result
	if p.traces != nil {
		p.traces[index].readyAt = readyAt
	}
	p.terminal[index] = true
	p.pending--
	key := p.keys[index]
	for head := p.heads[key]; head >= 0 && p.terminal[head]; head = p.heads[key] {
		if p.err == nil {
			p.observePublicationWait(head)
			p.err = p.emit(head, p.results[head])
		}
		p.heads[key] = p.next[head]
	}
	complete, err := p.finishLocked()
	p.mu.Unlock()
	if complete != nil {
		complete(err)
	}
}

// observePublicationWait runs only for an actual emit attempt. Its ready
// boundary precedes the publication mutex, so contention is not hidden as zero.
func (p *sendBatchPublication) observePublicationWait(index int) {
	if p.traces == nil {
		return
	}
	trace := p.traces[index]
	startedAt := time.Now()
	if trace.readyAt.IsZero() || startedAt.Before(trace.readyAt) {
		return
	}
	sendtrace.Record(sendtrace.Event{
		Stage:       sendtrace.StageMessageResultPublicationWait,
		At:          trace.readyAt,
		Duration:    startedAt.Sub(trace.readyAt),
		TraceID:     trace.traceID,
		ClientMsgNo: trace.clientMsgNo,
		NodeID:      trace.nodeID,
		Result:      sendtrace.ResultOK,
	})
}

// finishPreparation is the second half of the join: even inline results may not
// cancel contexts or notify the caller while directory/hook preparation is active.
func (p *sendBatchPublication) finishPreparation(preparationErr error) error {
	p.mu.Lock()
	p.prepared = true
	p.err = errors.Join(p.err, preparationErr)
	complete, err := p.finishLocked()
	p.mu.Unlock()
	if complete != nil {
		complete(err)
	}
	return err
}

func (p *sendBatchPublication) finishLocked() (func(error), error) {
	if !p.prepared || p.pending != 0 || p.finished {
		return nil, p.err
	}
	p.finished = true
	p.cancel()
	return p.complete, p.err
}

func (a *App) admitSendBatchLane(admission BatchAdmission, items []SendBatchItem, indexes []int, hookInvoked []bool, permission, preAppend time.Duration, started time.Time, finalize func(int, SendBatchItemResult)) {
	complete := func(results []SendBatchItemResult) {
		duration := time.Since(started)
		stageResult := sendBatchStageResultOK
		if len(results) != len(items) {
			results = make([]SendBatchItemResult, len(items))
			for i := range results {
				results[i] = SendBatchItemResult{Result: SendResult{Reason: ReasonSystemError}, Err: ErrSendBatchEmissionMismatch}
			}
		}
		for i := range results {
			if results[i].Err != nil {
				stageResult = sendBatchStageResultErr
			}
			results[i].Err = annotateSendBatchTimeout(results[i].Err, SendBatchFailureDiagnostics{FailedStage: sendBatchStageSubmitter, Permission: permission, PreAppend: preAppend, Submitter: duration, DeadlineBudgetBeforeSubmit: sendBatchDeadlineBudget(items[i].Deadline, started)})
		}
		// Observe before final publication so complete joins this lane's diagnostics.
		a.observeSendBatchStage(sendBatchStageSubmitter, stageResult, len(items), duration)
		for i, result := range results {
			cmd := items[i].Command
			if cmd.NoPersist || (hookInvoked != nil && i < len(hookInvoked) && hookInvoked[i]) {
				result.PayloadNotRetained = false
			}
			finalize(indexes[i], result)
		}
	}
	if err := admission.Submit(items, complete); err != nil {
		results := make([]SendBatchItemResult, len(items))
		for i := range results {
			results[i].Err = err
		}
		complete(results)
	}
}
