package channelappend

import (
	"bytes"
	"context"
	"errors"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

const appendMetricPathChannelPlane = "channelplane"

const appendInitialAttempt = 1
const appendIdempotencyRecoveryAttempt = appendInitialAttempt + 1

const (
	appendIdempotencyStackItemLimit = 128
	appendIdempotencyStackTableSize = 256
)

const (
	sendTraceErrorCodeRouteNotReady       = "route_not_ready"
	sendTraceErrorCodeStaleRoute          = "stale_route"
	sendTraceErrorCodeNotLeader           = "not_leader"
	sendTraceErrorCodeChannelNotFound     = "channel_not_found"
	sendTraceErrorCodeBackpressured       = "backpressured"
	sendTraceErrorCodeAppendResultMissing = "append_result_missing"
	sendTraceErrorCodeAppendFailed        = "append_failed"
	sendTraceErrorCodeCanceled            = "canceled"
	sendTraceErrorCodeTimeout             = "timeout"
	sendTraceErrorCodeOther               = "other"
)

type batchAppenderInto interface {
	AppendBatchInto(context.Context, AppendBatchRequest, []AppendBatchItemResult) (AppendBatchResult, error)
}

type appendPorts struct {
	commandChannels      runtimechannelid.CommandCodec
	appender             Appender
	idempotency          IdempotencyStore
	observer             AppendObserver
	clock                Clock
	agentGroupStates     AgentGroupStateReader
	agentGroupTail       AgentGroupTailReader
	systemUIDs           AgentGroupSystemChecker
	systemDeviceID       string
	agentLoopAlerts      AgentLoopAlertObserver
	agentGroupMetrics    AgentGroupMetricsObserver
	cancelPool           *appendCancelPool
	payloadLeaseAppender PayloadLeaseAppender
}

func (p appendPorts) supportsPayloadLease() bool {
	return p.payloadLeaseAppender != nil && p.payloadLeaseAppender.SupportsPayloadLease()
}

type appendEffect struct {
	target          AuthorityTarget
	key             string
	seq             uint64
	items           []preparedSend
	agentGuard      agentLoopGuard
	agentGroupCache agentGroupStateCache
}

type appendCompletedEvent struct {
	key             string
	seq             uint64
	duration        time.Duration
	items           []appendItemCompletion
	itemsBuf        *appendCompletionBuf
	agentGuard      agentLoopGuard
	hasAgentGuard   bool
	agentGuardReset bool
	agentGroupCache agentGroupStateCache
}

type appendItemCompletion struct {
	item      preparedSend
	result    SendBatchItemResult
	appended  AppendBatchItemResult
	committed bool
	traceErr  error
}

// idempotentAppendBatch owns one storage append item per canonical logical
// send while retaining every accepted caller for aligned completion.
type idempotentAppendBatch struct {
	// items contains the unique storage appends. It aliases the input unless a
	// duplicate is found, after which original and ownerByItem retain alignment.
	items []preparedSend
	// original retains every accepted caller only when coalescing is active.
	original []preparedSend
	// ownerByItem maps each original caller to its unique completion. A nil map
	// is the zero-allocation fast path and means items already has final alignment.
	ownerByItem []int
}

const maxPooledAppendBatchScratchCap = 64

// appendBatchScratch holds reusable per-task Message and AppendBatchItemResult
// slices for batchAppenderInto calls. Because these slices cross an interface
// boundary, pooling them on appendTask avoids per-batch heap escapes without
// risking reuse after an error or panic.
type appendBatchScratch struct {
	reqMsgs  []Message
	resItems []AppendBatchItemResult
}

func (s *appendBatchScratch) reset() {
	if s == nil {
		return
	}
	if len(s.reqMsgs) > 0 {
		clear(s.reqMsgs)
	}
	if cap(s.reqMsgs) > maxPooledAppendBatchScratchCap {
		s.reqMsgs = nil
	} else if s.reqMsgs != nil {
		s.reqMsgs = s.reqMsgs[:0]
	}
	if len(s.resItems) > 0 {
		clear(s.resItems)
	}
	if cap(s.resItems) > maxPooledAppendBatchScratchCap {
		s.resItems = nil
	} else if s.resItems != nil {
		s.resItems = s.resItems[:0]
	}
}

func (s *appendBatchScratch) detach() {
	if s == nil {
		return
	}
	s.reqMsgs = nil
	s.resItems = nil
}

func (e appendEffect) run(runtimeCtx context.Context, ports appendPorts) appendCompletedEvent {
	return e.runWithScratch(runtimeCtx, ports, nil)
}

func (e appendEffect) runWithScratch(runtimeCtx context.Context, ports appendPorts, scratch *appendBatchScratch) appendCompletedEvent {
	effectStartedAt := time.Now()
	effectResult := channelAppendResultOK
	completion := appendCompletedEvent{
		key: e.key,
		seq: e.seq,
	}
	defer func() {
		observeEffect(ports.observer, EffectObservation{Stage: "append", Result: effectResult, Items: len(e.items), Duration: elapsedSince(effectStartedAt)})
	}()
	if len(e.items) == 0 {
		return completion
	}
	if ports.appender == nil {
		effectResult = channelAppendResultAppendFailed
		completion.items = appendBatchErrorCompletions(e.items, ErrAppenderRequired)
		return completion
	}

	active, inactive := activeAppendItems(e.items)
	active, stale := activeDirectoryAppendItems(e.target, active)
	if len(stale) > 0 {
		inactive = append(inactive, stale...)
	}
	if len(inactive) > 0 {
		completion.items = inactive
	}
	if len(active) == 0 {
		return completion
	}

	batch := newIdempotentAppendBatch(active)
	if parentID, isThread, isAgentGroup := agentGroupScopeForAppend(e.target.ChannelID, ports.commandChannels); isAgentGroup && ports.agentGroupStates != nil {
		effectResult = e.runAgentGroupAppend(runtimeCtx, ports, batch, parentID, isThread, &completion)
		return completion
	}
	phaseObserver := newAppendPhaseObserver(e.seq, batch)
	into, hasInto := ports.appender.(batchAppenderInto)
	var req AppendBatchRequest
	if hasInto && scratch != nil {
		req = appendRequestInto(scratch.reqMsgs[:0], e.target, batch.items, appendInitialAttempt)
	} else {
		req = appendRequest(e.target, batch.items, appendInitialAttempt)
	}
	// gofail: var wkMQTTWillAcceptedAppendDelay int
	// if wkMQTTWillAcceptedAppendDelay > 0 {
	//     for _, item := range batch.items {
	//         md, err := publication.Decode(item.Command.PublicationMetadata)
	//         if err == nil && md.Source == publication.SourceWill {
	//             time.Sleep(time.Duration(wkMQTTWillAcceptedAppendDelay) * time.Millisecond)
	//             break
	//         }
	//     }
	// }
	cancelCtx := ports.cancelPool.acquire(phaseObserver.withContext(runtimeCtx))
	startedAt := time.Now()
	var (
		res AppendBatchResult
		err error
	)
	if hasInto {
		var resDst []AppendBatchItemResult
		if scratch != nil {
			resDst = scratch.resItems[:0]
		}
		res, err = into.AppendBatchInto(cancelCtx, req, resDst)
	} else {
		res, err = ports.appender.AppendBatch(cancelCtx, req)
	}
	appendDur := sendtrace.Elapsed(startedAt, time.Now())
	if err == nil {
		cancelCtx.markClean()
	}
	cancelCtx.releaseIfClean()
	completion.duration = appendDur
	if err != nil {
		if hasInto {
			// Retire scratch slices on error so a canceled in-flight appender
			// cannot race with pooled slice reuse.
			scratch.detach()
		}
		unique, retryDur, recovery := appendBatchErrorCompletionsOrRecoveriesAndRetry(runtimeCtx, e.target, batch.items, err, ports, phaseObserver)
		completion.duration += retryDur
		expanded := batch.expandCompletions(unique)
		if len(completion.items) == 0 {
			completion.items = expanded
		} else {
			completion.items = append(completion.items, expanded...)
		}
		observeIdempotencyRecovery(ports.observer, recovery)
		effectResult = appendCompletionsResultClass(completion.items)
		return completion
	}
	if hasInto && scratch != nil {
		if cap(req.Messages) <= maxPooledAppendBatchScratchCap {
			scratch.reqMsgs = req.Messages
		} else {
			scratch.reqMsgs = nil
		}
		if cap(res.Items) <= maxPooledAppendBatchScratchCap {
			scratch.resItems = res.Items
		} else {
			scratch.resItems = nil
		}
	}
	if len(completion.items) == 0 && batch.ownerByItem == nil {
		if buf := acquireAppendCompletionBuf(len(batch.items)); buf != nil {
			buf.items = appendResultCompletionsInto(buf.items[:0], batch.items, res)
			completion.items = buf.items
			completion.itemsBuf = buf
		} else {
			completion.items = appendResultCompletions(batch.items, res)
		}
	} else {
		expanded := batch.expandCompletions(appendResultCompletions(batch.items, res))
		if len(completion.items) == 0 {
			completion.items = expanded
		} else {
			completion.items = append(completion.items, expanded...)
		}
	}
	effectResult = appendCompletionsResultClass(completion.items)
	return completion
}

func newIdempotentAppendBatch(items []preparedSend) idempotentAppendBatch {
	batch := idempotentAppendBatch{items: items}
	if len(items) < 2 {
		return batch
	}
	if len(items) <= appendIdempotencyStackItemLimit && !hasCoalescibleIdempotentItems(items) {
		return batch
	}
	type idempotencyKey struct {
		fromUID     string
		clientMsgNo string
		contentHash uint64
	}
	seen := make(map[idempotencyKey]int, len(items))
	for index, item := range items {
		cmd := item.Command
		if cmd.FromUID == "" || cmd.ClientMsgNo == "" {
			if batch.ownerByItem != nil {
				batch.ownerByItem[index] = len(batch.items)
				batch.items = append(batch.items, item)
			}
			continue
		}
		key := idempotencyKey{
			fromUID:     cmd.FromUID,
			clientMsgNo: cmd.ClientMsgNo,
			contentHash: logicalSendFingerprint(cmd),
		}
		owner, exists := seen[key]
		if exists && sameLogicalSend(batch.items[owner].Command, cmd) {
			if batch.ownerByItem == nil {
				batch.original = items
				batch.items = append(make([]preparedSend, 0, len(items)), items[:index]...)
				batch.ownerByItem = make([]int, len(items))
				for prior := 0; prior < index; prior++ {
					batch.ownerByItem[prior] = prior
				}
			}
			batch.ownerByItem[index] = owner
			continue
		}
		if !exists {
			if batch.ownerByItem == nil {
				seen[key] = index
			} else {
				seen[key] = len(batch.items)
			}
		}
		if batch.ownerByItem != nil {
			batch.ownerByItem[index] = len(batch.items)
			batch.items = append(batch.items, item)
		}
	}
	return batch
}

// hasCoalescibleIdempotentItems uses a half-full stack table for the bounded
// common batch. Callers must pass at most appendIdempotencyStackItemLimit items.
func hasCoalescibleIdempotentItems(items []preparedSend) bool {
	var fingerprints [appendIdempotencyStackTableSize]uint64
	var owners [appendIdempotencyStackTableSize]uint16
	for index, item := range items {
		cmd := item.Command
		if cmd.FromUID == "" || cmd.ClientMsgNo == "" {
			continue
		}
		fingerprint := logicalSendFingerprint(cmd)
		slot := int(fingerprint & (appendIdempotencyStackTableSize - 1))
		for {
			owner := owners[slot]
			if owner == 0 {
				fingerprints[slot] = fingerprint
				owners[slot] = uint16(index + 1)
				break
			}
			if fingerprints[slot] == fingerprint && sameLogicalSend(items[int(owner)-1].Command, cmd) {
				return true
			}
			slot = (slot + 1) & (appendIdempotencyStackTableSize - 1)
		}
	}
	return false
}

func logicalSendFingerprint(cmd SendCommand) uint64 {
	hash := uint64(idempotencyFNV64aOffset)
	for index := 0; index < len(cmd.FromUID); index++ {
		hash ^= uint64(cmd.FromUID[index])
		hash *= idempotencyFNV64aPrime
	}
	hash ^= 0
	hash *= idempotencyFNV64aPrime
	for index := 0; index < len(cmd.ClientMsgNo); index++ {
		hash ^= uint64(cmd.ClientMsgNo[index])
		hash *= idempotencyFNV64aPrime
	}
	hash ^= 0
	hash *= idempotencyFNV64aPrime
	for _, value := range cmd.Payload {
		hash ^= uint64(value)
		hash *= idempotencyFNV64aPrime
	}
	if len(cmd.PublicationMetadata) != 0 {
		// Admission validates metadata; SameContent still rejects invalid values
		// and confirms every candidate, including any fingerprint collision.
		// Only mix non-zero fingerprints so default SourceAgentGroup matches nil.
		if content, _ := publication.ContentFingerprint(cmd.PublicationMetadata); content != 0 {
			hash ^= content
			hash *= idempotencyFNV64aPrime
		}
	}
	return hash
}

func sameLogicalSend(left, right SendCommand) bool {
	if left.FromUID != right.FromUID || left.ClientMsgNo != right.ClientMsgNo || !bytes.Equal(left.Payload, right.Payload) {
		return false
	}
	same, err := publication.SameContent(left.PublicationMetadata, right.PublicationMetadata)
	return err == nil && same
}

// expandCompletions restores one completion per accepted caller. Only the
// canonical owner remains committed so post-commit work runs exactly once.
func (b idempotentAppendBatch) expandCompletions(unique []appendItemCompletion) []appendItemCompletion {
	if b.ownerByItem == nil {
		return unique
	}
	out := make([]appendItemCompletion, len(b.original))
	emitted := make([]bool, len(unique))
	for index, owner := range b.ownerByItem {
		completion := unique[owner]
		authoritativeMeta := completion.item.Command.PublicationMetadata
		completion.item = b.original[index]
		completion.item.Command.PublicationMetadata = authoritativeMeta
		if emitted[owner] {
			completion.committed = false
		}
		emitted[owner] = true
		out[index] = completion
	}
	return out
}

func appendPanicCompletion(effect appendEffect, recovered any) appendCompletedEvent {
	return appendErrorCompletion(effect, effectPanicError(effectStageAppend, recovered))
}

func appendScheduleErrorCompletion(effect appendEffect, scheduleErr error) appendCompletedEvent {
	return appendErrorCompletion(effect, effectScheduleError(effectStageAppend, scheduleErr))
}

func appendErrorCompletion(effect appendEffect, err error) appendCompletedEvent {
	return appendCompletedEvent{
		key:   effect.key,
		seq:   effect.seq,
		items: appendBatchErrorCompletions(effect.items, err),
	}
}

func appendRequest(target AuthorityTarget, active []preparedSend, attempt int) AppendBatchRequest {
	return appendRequestInto(nil, target, active, attempt)
}

func appendRequestInto(dst []Message, target AuthorityTarget, active []preparedSend, attempt int) AppendBatchRequest {
	if attempt <= 0 {
		attempt = appendInitialAttempt
	}
	var messages []Message
	if cap(dst) >= len(active) {
		messages = dst[:0]
	} else {
		messages = make([]Message, 0, len(active))
	}
	allPayloadOwned := len(active) > 0
	req := AppendBatchRequest{
		ChannelID:                 target.ChannelID,
		ExpectedEpoch:             target.Epoch,
		ExpectedLeaderEpoch:       target.LeaderEpoch,
		Messages:                  messages,
		Attempt:                   attempt,
		CommitMode:                CommitModeQuorum,
		OmitResultPayload:         true,
		ServerAllocatedMessageIDs: len(active) > 0,
	}
	for _, item := range active {
		req.ServerAllocatedMessageIDs = req.ServerAllocatedMessageIDs && item.serverAllocatedMessageID
		cmd := item.Command
		allPayloadOwned = allPayloadOwned && cmd.PayloadOwned
		if cmd.PersonDirectoryFence.Valid() {
			req.ExpectedRouteGeneration = cmd.PersonDirectoryFence.RouteGeneration
		}
		if req.TraceID == "" && cmd.TraceID != "" {
			req.TraceID = cmd.TraceID
		}
		if req.ChannelKey == "" && cmd.ChannelKey != "" {
			req.ChannelKey = cmd.ChannelKey
		}
		serverTimestampMS := item.ServerTimestampMS
		if serverTimestampMS == 0 {
			serverTimestampMS = time.Now().UnixMilli()
		}
		var payloadLease PayloadLease
		if cmd.PayloadOwned && !cmd.NoPersist {
			payloadLease = cmd.PayloadLease
		}
		req.Messages = append(req.Messages, Message{
			MessageID:           cmd.MessageID,
			ChannelID:           cmd.ChannelID,
			ChannelType:         cmd.ChannelType,
			Setting:             cmd.Setting,
			Topic:               cmd.Topic,
			Expire:              cmd.Expire,
			FromUID:             cmd.FromUID,
			ClientMsgNo:         cmd.ClientMsgNo,
			TraceID:             cmd.TraceID,
			ChannelKey:          cmd.ChannelKey,
			Payload:             cmd.Payload,
			PayloadLease:        payloadLease,
			PublicationMetadata: cmd.PublicationMetadata,
			SyncOnce:            cmd.SyncOnce,
			RedDot:              cmd.RedDot,
			ServerTimestampMS:   serverTimestampMS,
		})
	}
	req.PayloadsImmutable = allPayloadOwned
	return req
}

func activeAppendItems(items []preparedSend) ([]preparedSend, []appendItemCompletion) {
	var active []preparedSend
	var inactive []appendItemCompletion
	filtered := false
	for i, item := range items {
		if err := appendItemError(item); err != nil {
			if !filtered {
				// A filtered first item leaves an empty prefix nil; filtered
				// alone records that the original prefix was already copied.
				active = append([]preparedSend(nil), items[:i]...)
				filtered = true
			}
			inactive = append(inactive, appendItemErrorCompletion(item, err))
			continue
		}
		if filtered {
			active = append(active, item)
		}
	}
	if !filtered {
		return items, inactive
	}
	return active, inactive
}

func appendItemErrorCompletion(item preparedSend, err error) appendItemCompletion {
	return appendItemCompletion{
		item:     item,
		result:   SendBatchItemResult{Err: err},
		traceErr: err,
	}
}

func appendBatchErrorCompletions(items []preparedSend, err error) []appendItemCompletion {
	out := make([]appendItemCompletion, 0, len(items))
	for _, item := range items {
		out = append(out, appendItemCompletion{
			item:     item,
			result:   SendBatchItemResult{Err: err},
			traceErr: err,
		})
	}
	return out
}

func appendResultCompletions(items []preparedSend, res AppendBatchResult) []appendItemCompletion {
	return appendResultCompletionsInto(make([]appendItemCompletion, 0, len(items)), items, res)
}

func appendResultCompletionsInto(out []appendItemCompletion, items []preparedSend, res AppendBatchResult) []appendItemCompletion {
	for i, item := range items {
		if i >= len(res.Items) {
			out = append(out, appendItemCompletion{
				item:     item,
				result:   SendBatchItemResult{Err: ErrAppendResultMissing},
				traceErr: ErrAppendResultMissing,
			})
			continue
		}
		appended := res.Items[i]
		if appended.Err != nil {
			out = append(out, appendItemCompletion{
				item:     item,
				result:   SendBatchItemResult{Result: SendResult{Reason: reasonForAppendError(appended.Err)}},
				appended: appended,
				traceErr: appended.Err,
			})
			continue
		}
		out = append(out, appendItemCompletion{
			item: item,
			result: SendBatchItemResult{Result: SendResult{
				MessageID:  appended.MessageID,
				MessageSeq: appended.MessageSeq,
				Reason:     ReasonSuccess,
			}},
			appended:  appended,
			committed: true,
		})
	}
	return out
}

func appendBatchErrorCompletionsOrRecoveries(ctx context.Context, items []preparedSend, err error, ports appendPorts) ([]appendItemCompletion, IdempotencyRecoveryObservation) {
	if ports.idempotency == nil {
		return appendBatchErrorCompletions(items, err), IdempotencyRecoveryObservation{}
	}
	if !errors.Is(err, ErrAppendFailed) && !errors.Is(err, ErrAppendNotSubmitted) {
		return appendBatchErrorCompletions(items, err), IdempotencyRecoveryObservation{UnresolvedItems: len(items)}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out := make([]appendItemCompletion, 0, len(items))
	recovery := IdempotencyRecoveryObservation{}
	for _, item := range items {
		result, ok, lookupErr := lookupIdempotentSend(ctx, item.Command, preparePorts{idempotency: ports.idempotency})
		switch {
		case lookupErr != nil:
			recovery.LookupErrorItems++
			out = append(out, appendItemErrorCompletion(item, lookupErr))
		case ok:
			recovery.RecoveredItems++
			out = append(out, appendItemCompletion{
				item:   item,
				result: SendBatchItemResult{Result: result},
			})
		default:
			recovery.UnresolvedItems++
			out = append(out, appendItemErrorCompletion(item, err))
		}
	}
	return out, recovery
}

// appendBatchErrorCompletionsOrRecoveriesAndRetry retries only durable lookup
// misses when at least one sibling proves that the failed batch contained an
// already committed send. A retryable, unresolved predecessor fences later
// misses in this same-Channel batch; positive committed receipts remain final.
// The retry is bounded to one storage attempt.
func appendBatchErrorCompletionsOrRecoveriesAndRetry(
	ctx context.Context,
	target AuthorityTarget,
	items []preparedSend,
	err error,
	ports appendPorts,
	phaseObserver *appendPhaseObserver,
) ([]appendItemCompletion, time.Duration, IdempotencyRecoveryObservation) {
	if (!errors.Is(err, ErrAppendFailed) && !errors.Is(err, ErrAppendNotSubmitted)) || ports.idempotency == nil {
		return appendBatchErrorCompletions(items, err), 0, IdempotencyRecoveryObservation{}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	out := make([]appendItemCompletion, len(items))
	misses := make([]preparedSend, 0, len(items))
	missIndexes := make([]int, 0, len(items))
	recovered := false
	var replayFence error
	recovery := IdempotencyRecoveryObservation{}
	for index, item := range items {
		result, ok, lookupErr := lookupIdempotentSend(ctx, item.Command, preparePorts{idempotency: ports.idempotency})
		switch {
		case lookupErr != nil:
			recovery.LookupErrorItems++
			out[index] = appendItemErrorCompletion(item, lookupErr)
			if replayFence == nil && shouldRetryRouterError(lookupErr) && appendItemError(item) == nil {
				// The lookup did not settle this send. Replaying a later miss
				// would overtake the predecessor when Router refreshes authority.
				replayFence = suppressNonSubmission(lookupErr)
			}
		case ok:
			recovered = true
			recovery.RecoveredItems++
			out[index] = appendItemCompletion{
				item:   item,
				result: SendBatchItemResult{Result: result},
			}
		default:
			if replayFence != nil {
				itemErr := appendItemError(item)
				if itemErr == nil {
					// A miss is not proof that the original proposal was never
					// submitted. Keep the suffix retryable without that claim.
					itemErr = replayFence
				}
				out[index] = appendItemErrorCompletion(item, itemErr)
				recovery.UnresolvedItems++
				continue
			}
			misses = append(misses, item)
			missIndexes = append(missIndexes, index)
		}
	}

	if !recovered {
		for offset, item := range misses {
			out[missIndexes[offset]] = appendItemErrorCompletion(item, err)
		}
		recovery.UnresolvedItems += len(misses)
		return out, 0, recovery
	}

	retryItems := misses[:0]
	retryIndexes := missIndexes[:0]
	for offset, item := range misses {
		if itemErr := appendItemError(item); itemErr != nil {
			out[missIndexes[offset]] = appendItemErrorCompletion(item, itemErr)
			recovery.UnresolvedItems++
			continue
		}
		retryItems = append(retryItems, item)
		retryIndexes = append(retryIndexes, missIndexes[offset])
	}
	if len(retryItems) == 0 {
		return out, 0, recovery
	}

	req := appendRequest(target, retryItems, appendIdempotencyRecoveryAttempt)
	retryCancelCtx := ports.cancelPool.acquire(phaseObserver.project(retryIndexes).withContext(ctx))
	startedAt := time.Now()
	res, retryErr := ports.appender.AppendBatch(retryCancelCtx, req)
	retryDur := sendtrace.Elapsed(startedAt, time.Now())
	if retryErr == nil {
		retryCancelCtx.markClean()
	}
	retryCancelCtx.releaseIfClean()

	var retryCompletions []appendItemCompletion
	if retryErr != nil {
		var retryRecovery IdempotencyRecoveryObservation
		retryCompletions, retryRecovery = appendBatchErrorCompletionsOrRecoveries(ctx, retryItems, retryErr, ports)
		recovery.RecoveredItems += retryRecovery.RecoveredItems
		recovery.UnresolvedItems += retryRecovery.UnresolvedItems
		recovery.LookupErrorItems += retryRecovery.LookupErrorItems
	} else {
		retryCompletions = appendResultCompletions(retryItems, res)
		// A nil batch error does not prove every retried item committed: the
		// appender may return an item-local error or a short result vector. Both
		// are final, unresolved recovery outcomes and must remain visible in the
		// low-cardinality recovery accounting.
		for _, completion := range retryCompletions {
			if !completion.committed {
				recovery.UnresolvedItems++
			}
		}
	}
	for offset, index := range retryIndexes {
		retryCompletions[offset].result.Err = suppressNonSubmission(retryCompletions[offset].result.Err)
		out[index] = retryCompletions[offset]
	}
	return out, retryDur, recovery
}

func appendCompletionsResultClass(items []appendItemCompletion) string {
	if len(items) == 0 {
		return channelAppendResultOK
	}
	class := ""
	for _, item := range items {
		next := resultClass(item.result)
		if class == "" {
			class = next
			continue
		}
		if class != next {
			return channelAppendResultMixed
		}
	}
	return class
}

func appendBatchContext(runtimeCtx context.Context) (context.Context, context.CancelFunc) {
	base := context.Background()
	if runtimeCtx != nil {
		base = runtimeCtx
	}
	return context.WithCancel(base)
}

func appendItemError(item preparedSend) error {
	if item.Context != nil {
		if err := item.Context.Err(); err != nil {
			return err
		}
	}
	if !item.Deadline.IsZero() && !item.Deadline.After(time.Now()) {
		return context.DeadlineExceeded
	}
	return nil
}

func reasonForAppendError(err error) Reason {
	switch {
	case errors.Is(err, ErrChannelNotFound):
		return ReasonChannelNotExist
	case errors.Is(err, ErrNotLeader), errors.Is(err, ErrStaleRoute), errors.Is(err, ErrRouteNotReady):
		return ReasonNodeNotMatch
	default:
		return ReasonSystemError
	}
}

func committedEnvelopeForAppend(item preparedSend, appended AppendBatchItemResult) CommittedEnvelope {
	cmd := item.Command
	serverTimestampMS := item.ServerTimestampMS
	if appended.Message.ServerTimestampMS != 0 {
		serverTimestampMS = appended.Message.ServerTimestampMS
	}
	metadata := appended.Message.PublicationMetadata
	metadataOwned := false
	if len(metadata) == 0 {
		metadata = cmd.PublicationMetadata
		metadataOwned = cmd.PayloadOwned
	}
	payload := appended.Message.Payload
	payloadOwned := false
	if len(payload) == 0 {
		payload = cmd.Payload
		payloadOwned = cmd.PayloadOwned
	}
	if !payloadOwned {
		payload = cloneBytes(payload)
	}
	if !metadataOwned {
		metadata = cloneBytes(metadata)
	}
	return CommittedEnvelope{
		MessageID:           appended.MessageID,
		MessageSeq:          appended.MessageSeq,
		ChannelID:           cmd.ChannelID,
		ChannelType:         cmd.ChannelType,
		FromUID:             cmd.FromUID,
		SenderNodeID:        cmd.SenderNodeID,
		SenderSessionID:     cmd.SenderSessionID,
		Setting:             cmd.Setting,
		Topic:               cmd.Topic,
		Expire:              cmd.Expire,
		ClientMsgNo:         cmd.ClientMsgNo,
		ServerTimestampMS:   serverTimestampMS,
		Payload:             payload,
		PublicationMetadata: metadata,
		RedDot:              cmd.RedDot,
		SyncOnce:            cmd.SyncOnce,
		MessageScopedUIDs:   append([]string(nil), cmd.MessageScopedUIDs...),
	}
}

func observeAppendCompletion(observer AppendObserver, completion appendItemCompletion, dur time.Duration) {
	if observer == nil {
		return
	}
	observer.AppendFinished(appendMetricPathChannelPlane, completion.traceErr, dur)
}

func appendTraceMessageSeq(completion appendItemCompletion) uint64 {
	if completion.appended.MessageSeq != 0 {
		return completion.appended.MessageSeq
	}
	return completion.result.Result.MessageSeq
}

func recordAppendDurableTrace(item preparedSend, messageSeq uint64, err error, duration time.Duration) {
	cmd := item.Command
	if cmd.TraceID == "" || !sendtrace.Enabled() {
		return
	}
	result, errorCode := sendTraceResultForError(err)
	event := sendtrace.Event{
		Stage:       sendtrace.StageMessageSendDurable,
		TraceID:     cmd.TraceID,
		Duration:    duration,
		NodeID:      cmd.SenderNodeID,
		ChannelKey:  cmd.ChannelKey,
		ClientMsgNo: cmd.ClientMsgNo,
		MessageSeq:  messageSeq,
		FromUID:     cmd.FromUID,
		Result:      result,
		ErrorCode:   errorCode,
	}
	var (
		ref    sendtrace.RPCReference
		hasRef bool
	)
	if item.future != nil && item.future.hasRPCReference {
		ref = item.future.rpcReference
		hasRef = true
	}
	if err != nil {
		event.Error = err.Error()
	}
	sendtrace.RecordWithRPCReference(event, ref, hasRef)
}

func sendTraceResultForError(err error) (sendtrace.Result, string) {
	switch {
	case err == nil:
		return sendtrace.ResultOK, ""
	case errors.Is(err, context.Canceled):
		return sendtrace.ResultCanceled, sendTraceErrorCodeCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return sendtrace.ResultTimeout, sendTraceErrorCodeTimeout
	default:
		return sendtrace.ResultError, sendTraceErrorCodeForAppendError(err)
	}
}

func sendTraceErrorCodeForAppendError(err error) string {
	switch {
	case errors.Is(err, ErrRouteNotReady):
		return sendTraceErrorCodeRouteNotReady
	case errors.Is(err, ErrStaleRoute):
		return sendTraceErrorCodeStaleRoute
	case errors.Is(err, ErrNotLeader):
		return sendTraceErrorCodeNotLeader
	case errors.Is(err, ErrChannelNotFound):
		return sendTraceErrorCodeChannelNotFound
	case errors.Is(err, ErrBackpressured):
		return sendTraceErrorCodeBackpressured
	case errors.Is(err, ErrAppendResultMissing):
		return sendTraceErrorCodeAppendResultMissing
	case errors.Is(err, ErrAppendFailed):
		return sendTraceErrorCodeAppendFailed
	default:
		return sendTraceErrorCodeOther
	}
}

func cloneBytes(in []byte) []byte {
	if len(in) == 0 {
		return nil
	}
	out := make([]byte, len(in))
	copy(out, in)
	return out
}

// activeDirectoryAppendItems prevents a newer queued item from lending its
// preparation to an older item after the writer refreshes its authority.
func activeDirectoryAppendItems(target AuthorityTarget, items []preparedSend) ([]preparedSend, []appendItemCompletion) {
	var active []preparedSend
	var rejected []appendItemCompletion
	for i, item := range items {
		if item.Command.PersonDirectoryFence != (metadb.PersonDirectoryAppendFence{}) && !preparedCommandMatchesTarget(target, item.Command) {
			if rejected == nil {
				active = append([]preparedSend(nil), items[:i]...)
			}
			rejected = append(rejected, appendItemErrorCompletion(item, ErrStaleRoute))
		} else if rejected != nil {
			active = append(active, item)
		}
	}
	if rejected == nil {
		return items, nil
	}
	return active, rejected
}
