package message

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

const (
	channelTypePerson          uint8 = 1
	channelTypeGroup           uint8 = 2
	channelTypeCustomerService uint8 = 3
	channelTypeInfo            uint8 = 6
	channelTypeVisitors        uint8 = 10
	channelTypeAgent           uint8 = 11
	channelTypeAgentGroup      uint8 = 12
	channelTypeThread          uint8 = 13

	// sendBatchPermissionWorkers bounds concurrent authoritative metadata reads
	// without changing the original item order used by hooks and append admission.
	sendBatchPermissionWorkers = 16

	sendBatchStagePermission = "permission"
	sendBatchStagePreAppend  = "pre_append"
	sendBatchStageSubmitter  = "submitter"
	sendBatchStageResultOK   = "ok"
	sendBatchStageResultErr  = "error"
)

// sendPermissionScope contains only fields that can change send authorization.
// Payload and per-message identity deliberately stay outside the key so a
// session batch can share one permission snapshot without merging commands.
type sendPermissionScope struct {
	fromUID                string
	deviceID               string
	channelID              string
	channelType            uint8
	normalizePersonChannel bool
	entryTrust             SendEntryTrust
	hasAgentRouting        bool
	wakeAll                bool
}

// sendBatchPermissionGroupKey prevents one item's deadline from becoming the
// representative context for otherwise coalescible items with another budget.
type sendBatchPermissionGroupKey struct {
	done        <-chan struct{}
	scope       sendPermissionScope
	deadline    time.Time
	hasDeadline bool
}

type sendBatchPermissionGroup struct {
	representative int
	indexes        []int
}

type sendBatchPermissionOutcome struct {
	channelID              string
	reason                 Reason
	err                    error
	personDirectoryFactVal PersonDirectoryChannelFact
	hasPersonDirectoryFact bool
	channelMetadata        AuthoritativeChannelMetadata
}

type sendBatchPermissionDeadlineCohort struct {
	ctx          context.Context
	deadline     time.Time
	hasDeadline  bool
	groupIndexes []int
}

type sendBatchDirectoryGroup struct {
	representative int
	indexes        []int
}

type sendBatchDirectoryOutcome struct {
	fence      metadb.PersonDirectoryAppendFence
	groupIndex int
	err        error
}

// sendBatchOrderKey groups only items that share an ordered submission lane.
type sendBatchOrderKey struct {
	channel   ChannelID
	nodeID    uint64
	sessionID uint64
	isolated  int
}

func sendBatchOrderKeyFor(index int, item SendBatchItem) sendBatchOrderKey {
	cmd := item.Command
	if cmd.SenderNodeID != 0 && cmd.SenderSessionID != 0 {
		return sendBatchOrderKey{channel: item.OrderChannel, nodeID: cmd.SenderNodeID, sessionID: cmd.SenderSessionID}
	}
	return sendBatchOrderKey{isolated: index + 1}
}

// sendBatchEachSubmitter optionally publishes terminal channel-group results
// before unrelated groups in the same batch complete. Implementations must
// serialize emit calls and join all admitted work before returning.
type sendBatchEachSubmitter interface {
	SendBatchEach([]SendBatchItem, func(int, SendBatchItemResult))
}

// singleBatchSubmitter optionally submits one item directly without requiring
// callers to allocate a one-element batch slice or emitter closure.
type singleBatchSubmitter interface {
	SendOne(SendBatchItem) SendBatchItemResult
}

// Send checks send permissions and delegates one allowed command to the configured channel append submitter.
func (a *App) Send(ctx context.Context, cmd SendCommand) (SendResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	outcome := a.resolveSingleSendPermission(ctx, SendBatchItem{Context: ctx, Command: cmd})
	cmd.ChannelID = outcome.channelID
	reason, err := outcome.reason, outcome.err
	if err != nil {
		return SendResult{Reason: reason}, err
	}
	if reason != ReasonSuccess {
		return SendResult{Reason: reason}, nil
	}
	if cmd.ChannelType == channelTypeThread {
		if rootReason, rootErr := a.validateThreadRootForSend(ctx, cmd); rootErr != nil || rootReason != ReasonSuccess {
			return SendResult{Reason: rootReason}, rootErr
		}
	}
	permissionChannelID, permissionChannelType := cmd.ChannelID, cmd.ChannelType
	cmd, reason, err = a.beforeSendHook(ctx, cmd)
	if err != nil {
		return SendResult{Reason: reason}, err
	}
	if reason != ReasonSuccess {
		return SendResult{Reason: reason}, nil
	}
	var fact *PersonDirectoryChannelFact
	if outcome.hasPersonDirectoryFact && cmd.ChannelID == permissionChannelID && cmd.ChannelType == permissionChannelType {
		fact = &outcome.personDirectoryFactVal
	}
	if directoryErr, invariantErr := a.admitSinglePersonDirectory(ctx, &cmd, fact); directoryErr != nil || invariantErr != nil {
		return SendResult{Reason: ReasonSystemError}, errors.Join(directoryErr, invariantErr)
	}
	if cmd.NoPersist {
		cmd.PayloadLease = nil
	}
	if a == nil || a.submitter == nil {
		return SendResult{}, ErrRouteNotReady
	}
	return a.submitter.Send(ctx, cmd)
}

// SendBatch checks send permissions and returns one result aligned with each
// input. Latency-sensitive adapters should use SendBatchEach so an already
// completed hot result is not held behind unrelated cold preparation.
func (a *App) SendBatch(items []SendBatchItem) []SendBatchItemResult {
	results := make([]SendBatchItemResult, len(items))
	_ = a.SendBatchEach(items, func(index int, result SendBatchItemResult) error {
		results[index] = result
		return nil
	})
	return results
}

// SendBatchEach synchronously emits each item result as soon as it becomes
// final. Indexes may arrive out of input order, emit is never called
// concurrently, and the method does not return until all internal work has
// joined. The first emitter error stops later emissions but not internal joins.
func (a *App) SendBatchEach(items []SendBatchItem, emit func(int, SendBatchItemResult) error) error {
	if emit == nil {
		return ErrSendBatchEmitterRequired
	}
	if len(items) == 1 {
		return a.sendBatchEachOne(items[0], emit)
	}
	return a.sendBatchEach(items, emit, nil, nil)
}

// sendBatchEach joins preparation in the caller. Only the injected admission
// transfers append completion; preparation and publication own separate state.
func (a *App) sendBatchEach(items []SendBatchItem, emit func(int, SendBatchItemResult) error, admission BatchAdmission, complete func(error)) error {
	items, cancelItemDeadlines := a.bindSendBatchItemDeadlines(items)
	publication := newSendBatchPublication(items, emit, cancelItemDeadlines, complete)
	permissionStartedAt := time.Now()
	results := make([]SendBatchItemResult, len(items))
	nextInOrder := publication.next
	submissionHeads := make(map[sendBatchOrderKey]int, len(publication.heads))
	for key, head := range publication.heads {
		submissionHeads[key] = head
	}
	var invariantErr error
	finalize := publication.finishItem
	prepared := make([]SendBatchItem, len(items))
	contexts := make([]context.Context, len(items))
	allowedItems := make([]bool, len(items))
	directoryFacts := make([]*PersonDirectoryChannelFact, len(items))
	permissionGroups := make([]sendBatchPermissionGroup, 0, len(items))
	permissionGroupByScope := make(map[sendBatchPermissionGroupKey]int, len(items))
	for i := range items {
		scope, coalescible := permissionScopeForBatch(items[i].Command)
		if !coalescible {
			permissionGroups = append(permissionGroups, sendBatchPermissionGroup{representative: i, indexes: []int{i}})
			continue
		}
		key := sendBatchPermissionGroupKey{scope: scope}
		itemCtx := items[i].Context
		if itemCtx == nil {
			itemCtx = context.Background()
		}
		key.done = itemCtx.Done()
		if deadline, ok := itemCtx.Deadline(); ok {
			key.deadline = deadline.Round(0).UTC()
			key.hasDeadline = true
		}
		groupIndex, ok := permissionGroupByScope[key]
		if !ok {
			groupIndex = len(permissionGroups)
			permissionGroupByScope[key] = groupIndex
			permissionGroups = append(permissionGroups, sendBatchPermissionGroup{representative: i})
		}
		permissionGroups[groupIndex].indexes = append(permissionGroups[groupIndex].indexes, i)
	}
	permissionWorkers := sendBatchPermissionWorkers
	if a == nil || a.permissions == nil {
		permissionWorkers = 1
	}
	permissionOutcomes := a.resolveSendBatchPermissions(items, permissionGroups, permissionWorkers)
	for groupIndex, group := range permissionGroups {
		outcome := permissionOutcomes[groupIndex]
		for _, i := range group.indexes {
			item := items[i]
			itemCtx := item.Context
			if itemCtx == nil {
				itemCtx = context.Background()
			}
			if outcome.err != nil {
				results[i] = SendBatchItemResult{Result: SendResult{Reason: outcome.reason}, Err: outcome.err}
				continue
			}
			if outcome.reason != ReasonSuccess {
				results[i] = SendBatchItemResult{Result: SendResult{Reason: outcome.reason}}
				continue
			}
			// Permission normalization currently changes only ChannelID. Preserve
			// each item's payload, identity, deadline, and hook metadata.
			item.Command.ChannelID = outcome.channelID
			if outcome.channelMetadata.Valid && outcome.channelMetadata.ChannelID.ID == item.Command.ChannelID && outcome.channelMetadata.ChannelID.Type == item.Command.ChannelType {
				item.ChannelMetadata = outcome.channelMetadata
			} else {
				item.ChannelMetadata = AuthoritativeChannelMetadata{}
			}
			prepared[i] = item
			contexts[i] = itemCtx
			allowedItems[i] = true
			if outcome.hasPersonDirectoryFact {
				directoryFacts[i] = &permissionOutcomes[groupIndex].personDirectoryFactVal
			}
		}
	}
	permissionResult := sendBatchStageResultOK
	for _, outcome := range permissionOutcomes {
		if outcome.err != nil {
			permissionResult = sendBatchStageResultErr
			break
		}
	}
	permissionDuration := time.Since(permissionStartedAt)
	a.observeSendBatchStage(sendBatchStagePermission, permissionResult, len(items), permissionDuration)
	for _, item := range items {
		recordPreparationAttempt(item.Context, sendtrace.StageMessagePermissionBatch, permissionStartedAt, permissionDuration, permissionResult)
	}
	a.validateThreadRootsForBatch(items, prepared, contexts, allowedItems, results)
	for i := range items {
		if !allowedItems[i] {
			finalize(i, results[i])
		}
	}

	preAppendStartedAt := time.Now()
	readyForSubmit := make([]bool, len(items))
	submitted := make([]bool, len(items))
	drainReady := func(preAppendResult string) {
		for {
			indexes := make([]int, 0, len(submissionHeads))
			for key, head := range submissionHeads {
				for head >= 0 && (submitted[head] || !allowedItems[head]) {
					head = nextInOrder[head]
					submissionHeads[key] = head
				}
				// Admit the contiguous ready prefix in input order. Waiting for
				// each item's durable result here would destroy gateway batching.
				// A cold directory still fences later items in its order group.
				// Finalization independently keeps terminal publication in order.
				for index := head; index >= 0; index = nextInOrder[index] {
					if submitted[index] || !allowedItems[index] {
						continue
					}
					if !readyForSubmit[index] {
						break
					}
					indexes = append(indexes, index)
				}
			}
			if len(indexes) == 0 {
				return
			}
			sort.Ints(indexes)
			for _, index := range indexes {
				submitted[index] = true
			}
			a.submitSendBatchLane(prepared, contexts, allowedItems, indexes, results, permissionDuration, preAppendStartedAt, preAppendResult, admission, finalize)
		}
	}
	var (
		directoryGroups         []sendBatchDirectoryGroup
		directoryGroupByChannel map[string]int
	)
	if a != nil && a.personDirectory != nil {
		for i := range prepared {
			prepared[i].Command.PersonDirectoryFence = metadb.PersonDirectoryAppendFence{}
			if !allowedItems[i] || !sendNeedsPersonDirectory(prepared[i].Command) {
				continue
			}
			if personDirectoryReady(prepared[i].Command, directoryFacts[i]) {
				prepared[i].Command.PersonDirectoryFence = directoryFacts[i].PersonDirectoryFence
				continue
			}
			if directoryGroupByChannel == nil {
				directoryGroups = make([]sendBatchDirectoryGroup, 0, len(items))
				directoryGroupByChannel = make(map[string]int, len(items))
			}
			channelID := prepared[i].Command.ChannelID
			groupIndex, ok := directoryGroupByChannel[channelID]
			if !ok {
				groupIndex = len(directoryGroups)
				directoryGroupByChannel[channelID] = groupIndex
				directoryGroups = append(directoryGroups, sendBatchDirectoryGroup{representative: i})
			}
			directoryGroups[groupIndex].indexes = append(directoryGroups[groupIndex].indexes, i)
		}
	}
	var coldDirectoryGroups []sendBatchDirectoryGroup
	if len(directoryGroups) == 0 {
		for i := range items {
			if allowedItems[i] {
				readyForSubmit[i] = true
			}
		}
	} else {
		coldItems := make([]bool, len(items))
		coldDirectoryGroups = make([]sendBatchDirectoryGroup, 0, len(directoryGroups))
		for _, group := range directoryGroups {
			coldDirectoryGroups = append(coldDirectoryGroups, group)
			for _, index := range group.indexes {
				coldItems[index] = true
			}
		}
		for i := range items {
			if allowedItems[i] && !coldItems[i] {
				readyForSubmit[i] = true
			}
		}
	}
	drainReady(sendBatchStageResultOK)
	if len(coldDirectoryGroups) > 0 {
		submitDirectoryWave := func(wave []sendBatchDirectoryOutcome) {
			wavePreAppendResult := sendBatchStageResultOK
			for _, outcome := range wave {
				group := coldDirectoryGroups[outcome.groupIndex]
				if outcome.err == nil {
					for _, index := range group.indexes {
						readyForSubmit[index] = true
						prepared[index].Command.PersonDirectoryFence = outcome.fence
					}
					continue
				}
				wavePreAppendResult = sendBatchStageResultErr
				for _, index := range group.indexes {
					results[index] = SendBatchItemResult{Result: SendResult{Reason: ReasonSystemError}, Err: outcome.err}
					allowedItems[index] = false
					finalize(index, results[index])
				}
			}
			drainReady(wavePreAppendResult)
		}
		if waves, ok := a.personDirectory.(PersonDirectoryWaveEnsurer); ok {
			admissions := personDirectoryAdmissions(prepared, contexts, directoryFacts, coldDirectoryGroups)
			completed := make([]bool, len(admissions))
			waves.AdmitPersonChannelDirectoryWaves(admissions, func(admissionWave []PersonDirectoryAdmissionOutcome) {
				wave := make([]sendBatchDirectoryOutcome, 0, len(admissionWave))
				for _, outcome := range admissionWave {
					if outcome.Index < 0 || outcome.Index >= len(completed) || completed[outcome.Index] {
						invariantErr = ErrSendBatchEmissionMismatch
						continue
					}
					completed[outcome.Index] = true
					wave = append(wave, sendBatchDirectoryOutcome{groupIndex: outcome.Index, err: outcome.Err, fence: outcome.PersonDirectoryFence})
				}
				if len(wave) > 0 {
					submitDirectoryWave(wave)
				}
			})
			missing := make([]sendBatchDirectoryOutcome, 0)
			for groupIndex, done := range completed {
				if !done {
					invariantErr = ErrSendBatchEmissionMismatch
					missing = append(missing, sendBatchDirectoryOutcome{groupIndex: groupIndex, err: ErrRouteNotReady})
				}
			}
			if len(missing) > 0 {
				submitDirectoryWave(missing)
			}
		} else {
			submitDirectoryWave(a.admitPersonDirectoryGroups(prepared, contexts, directoryFacts, coldDirectoryGroups))
		}
	}
	for i := range items {
		if allowedItems[i] && !submitted[i] {
			invariantErr = ErrSendBatchEmissionMismatch
			break
		}
	}
	return publication.finishPreparation(invariantErr)
}

// SendOne executes a single SendBatchItem through the same permission,
// directory, hook, and submitter contracts as SendBatchEach without allocating
// the multi-session scheduling tables or emitter closures used by a batch.
func (a *App) SendOne(item SendBatchItem) (SendBatchItemResult, error) {
	item, deadlineCtx := a.bindSendBatchItemDeadlineCtx(item)
	if deadlineCtx != nil {
		defer deadlineCtx.cancel()
	}
	ctx := item.Context
	if ctx == nil {
		ctx = context.Background()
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
		return SendBatchItemResult{
			Result: SendResult{Reason: outcome.reason},
			Err:    outcome.err,
		}, nil
	}
	item.Command.ChannelID = outcome.channelID
	if item.Command.ChannelType == channelTypeThread {
		if rootReason, rootErr := a.validateThreadRootForSend(ctx, item.Command); rootErr != nil || rootReason != ReasonSuccess {
			return SendBatchItemResult{
				Result: SendResult{Reason: rootReason},
				Err:    rootErr,
			}, nil
		}
	}

	preAppendStartedAt := time.Now()
	var fact *PersonDirectoryChannelFact
	if outcome.hasPersonDirectoryFact {
		fact = &outcome.personDirectoryFactVal
	}
	directoryErr, invariantErr := a.admitSinglePersonDirectory(ctx, &item.Command, fact)
	if directoryErr != nil {
		return SendBatchItemResult{Result: SendResult{Reason: ReasonSystemError}, Err: directoryErr}, invariantErr
	}
	cmd, reason, err := a.beforeSendHook(ctx, item.Command)
	if err != nil || reason != ReasonSuccess {
		preAppendResult := sendBatchStageResultOK
		if err != nil {
			preAppendResult = sendBatchStageResultErr
		}
		preAppendDuration := time.Since(preAppendStartedAt)
		a.observeSendBatchStage(sendBatchStagePreAppend, preAppendResult, 1, preAppendDuration)
		recordPreparationAttempt(ctx, sendtrace.StageMessagePreAppend, preAppendStartedAt, preAppendDuration, preAppendResult)
		return SendBatchItemResult{Result: SendResult{Reason: reason}, Err: err}, invariantErr
	}
	if cmd.NoPersist {
		cmd.PayloadLease = nil
	}
	item.Command = cmd
	if outcome.channelMetadata.Valid && outcome.channelMetadata.ChannelID.ID == cmd.ChannelID && outcome.channelMetadata.ChannelID.Type == cmd.ChannelType && !cmd.RequestScoped && len(cmd.MessageScopedUIDs) == 0 {
		item.ChannelMetadata = outcome.channelMetadata
	} else {
		item.ChannelMetadata = AuthoritativeChannelMetadata{}
	}
	preAppendDuration := time.Since(preAppendStartedAt)
	a.observeSendBatchStage(sendBatchStagePreAppend, sendBatchStageResultOK, 1, preAppendDuration)
	recordPreparationAttempt(ctx, sendtrace.StageMessagePreAppend, preAppendStartedAt, preAppendDuration, sendBatchStageResultOK)

	submitterStartedAt := time.Now()
	result, invalidSubmission := a.submitSingleBatchItem(item)
	result.Err = annotateSendBatchTimeout(result.Err, SendBatchFailureDiagnostics{
		FailedStage:                sendBatchStageSubmitter,
		Permission:                 permissionDuration,
		PreAppend:                  preAppendDuration,
		Submitter:                  time.Since(submitterStartedAt),
		DeadlineBudgetBeforeSubmit: sendBatchDeadlineBudget(item.Deadline, submitterStartedAt),
	})
	submitterResult := sendBatchStageResultOK
	if result.Err != nil || invalidSubmission {
		submitterResult = sendBatchStageResultErr
	}
	a.observeSendBatchStage(sendBatchStageSubmitter, submitterResult, 1, time.Since(submitterStartedAt))
	return result, invariantErr
}

// sendBatchEachOne preserves the batch permission, directory, and submitter
// contracts without allocating the multi-session scheduling tables used by a
// real batch.
func (a *App) sendBatchEachOne(item SendBatchItem, emit func(int, SendBatchItemResult) error) error {
	result, invariantErr := a.SendOne(item)
	emitErr := emit(0, result)
	if invariantErr == nil {
		return emitErr
	}
	return errors.Join(emitErr, invariantErr)
}

func (a *App) bindSendBatchItemDeadlineCtx(item SendBatchItem) (SendBatchItem, *sendDeadlineContext) {
	if item.Deadline.IsZero() {
		return item, nil
	}
	parent := item.Context
	if parent == nil {
		parent = context.Background()
	}
	if current, ok := parent.Deadline(); ok && !item.Deadline.Before(current) {
		return item, nil
	}
	var pool *sendDeadlinePool
	if a != nil {
		pool = a.deadlinePool
	}
	bounded := pool.acquire(parent, item.Deadline)
	item.Context = bounded
	return item, bounded
}

func bindSendBatchItemDeadline(item SendBatchItem) (SendBatchItem, context.CancelFunc) {
	var nilApp *App
	boundedItem, dc := nilApp.bindSendBatchItemDeadlineCtx(item)
	if dc == nil {
		return boundedItem, noopContextCancel
	}
	return boundedItem, dc.cancel
}

func noopContextCancel() {}

func (a *App) resolveSingleSendPermission(ctx context.Context, item SendBatchItem) sendBatchPermissionOutcome {
	if a != nil && a.permissionBatch != nil {
		var (
			singleItem  = [1]SendBatchItem{item}
			singleGroup = [1]sendBatchPermissionGroup{{representative: 0}}
			singleIndex = [1]int{0}
			singleOut   [1]sendBatchPermissionOutcome
		)
		a.checkSendPermissionsBatchInto(ctx, singleItem[:], singleGroup[:], singleIndex[:], singleOut[:])
		return singleOut[0]
	}
	cmd, reason, err := a.checkSendPermission(ctx, item.Command)
	return sendBatchPermissionOutcome{channelID: cmd.ChannelID, reason: reason, err: err}
}

// personDirectoryReady reuses only this request's authoritative permission fact.
// No readiness survives into another SEND or across a runtime generation change.
func personDirectoryReady(cmd SendCommand, fact *PersonDirectoryChannelFact) bool {
	return fact != nil && fact.Found && fact.Channel.ChannelID == cmd.ChannelID && fact.Channel.ChannelType == int64(cmd.ChannelType) && fact.Channel.DirectoryProjectionState == metadb.DirectoryProjectionReady && fact.PersonDirectoryFence.Valid() && fact.PersonDirectoryFence.DirectoryGeneration == fact.Channel.DirectoryProjectionGeneration
}

func (a *App) admitSinglePersonDirectory(ctx context.Context, cmd *SendCommand, fact *PersonDirectoryChannelFact) (error, error) {
	cmd.PersonDirectoryFence = metadb.PersonDirectoryAppendFence{}
	if a == nil || a.personDirectory == nil || !sendNeedsPersonDirectory(*cmd) {
		return nil, nil
	}
	if personDirectoryReady(*cmd, fact) {
		cmd.PersonDirectoryFence = fact.PersonDirectoryFence
		return nil, nil
	}
	var hasFact bool
	var factVal PersonDirectoryChannelFact
	if fact != nil {
		hasFact = true
		factVal = *fact
	}
	fence, err, invariantErr := a.admitSinglePersonDirectoryCold(ctx, cmd.ChannelID, int64(cmd.ChannelType), hasFact, factVal)
	cmd.PersonDirectoryFence = fence
	return err, invariantErr
}

// admitSinglePersonDirectoryCold runs the rare cold person-directory preparation
// path out-of-line so hot-path SendOne callers never heap-escape SendBatchItem
// or permission outcomes through interface/closure captures.
func (a *App) admitSinglePersonDirectoryCold(ctx context.Context, channelID string, channelType int64, hasFact bool, factVal PersonDirectoryChannelFact) (metadb.PersonDirectoryAppendFence, error, error) {
	if single, ok := a.personDirectory.(PersonDirectorySingleEnsurer); ok {
		fence, err := single.AdmitSinglePersonChannelDirectory(ctx, channelID, channelType, hasFact, factVal)
		return fence, err, nil
	}
	var fact *PersonDirectoryChannelFact
	if hasFact {
		factCopy := factVal
		fact = &factCopy
	}
	admission := PersonDirectoryAdmission{Context: ctx, ChannelID: channelID, ChannelType: channelType, ChannelFact: fact}
	if waves, ok := a.personDirectory.(PersonDirectoryWaveEnsurer); ok {
		var fence metadb.PersonDirectoryAppendFence
		var result error
		emitted := false
		var invariantErr error
		waves.AdmitPersonChannelDirectoryWaves([]PersonDirectoryAdmission{admission}, func(outcomes []PersonDirectoryAdmissionOutcome) {
			for _, outcome := range outcomes {
				if outcome.Index != 0 || emitted {
					invariantErr = ErrSendBatchEmissionMismatch
					continue
				}
				emitted = true
				result = outcome.Err
				fence = outcome.PersonDirectoryFence
			}
		})
		if !emitted {
			invariantErr = ErrSendBatchEmissionMismatch
			result = ErrRouteNotReady
		}
		return fence, result, invariantErr
	}
	if batch, ok := a.personDirectory.(PersonDirectoryBatchEnsurer); ok {
		results := batch.AdmitPersonChannelDirectories([]PersonDirectoryAdmission{admission})
		if len(results) != 1 {
			return metadb.PersonDirectoryAppendFence{}, ErrRouteNotReady, nil
		}
		return metadb.PersonDirectoryAppendFence{}, results[0], nil
	}
	return metadb.PersonDirectoryAppendFence{}, a.personDirectory.AdmitPersonChannelDirectory(ctx, channelID, channelType), nil
}

func (a *App) submitSingleBatchItem(item SendBatchItem) (SendBatchItemResult, bool) {
	if a == nil || a.submitter == nil {
		return SendBatchItemResult{Err: ErrRouteNotReady}, false
	}
	if single, ok := a.submitter.(singleBatchSubmitter); ok {
		return single.SendOne(item), false
	}
	items := []SendBatchItem{item}
	if streaming, ok := a.submitter.(sendBatchEachSubmitter); ok {
		var result SendBatchItemResult
		emitted := false
		invalid := false
		streaming.SendBatchEach(items, func(index int, itemResult SendBatchItemResult) {
			if index != 0 || emitted {
				invalid = true
				return
			}
			emitted = true
			result = itemResult
		})
		if !emitted {
			return SendBatchItemResult{Err: ErrSendBatchEmissionMismatch}, true
		}
		return result, invalid
	}
	results := a.submitter.SendBatch(items)
	if len(results) != 1 {
		return SendBatchItemResult{Result: SendResult{Reason: ReasonSystemError}, Err: ErrSendBatchEmissionMismatch}, true
	}
	return results[0], false
}

// bindSendBatchItemDeadlines keeps entry contexts unchanged at the adapter
// boundary, then derives only the shorter child contexts needed to bound the
// complete message pipeline. The copied slice prevents the usecase from
// replacing contexts in caller-owned batch storage.
func (a *App) bindSendBatchItemDeadlines(items []SendBatchItem) ([]SendBatchItem, func()) {
	boundCount := 0
	for i := range items {
		deadline := items[i].Deadline
		if deadline.IsZero() {
			continue
		}
		parent := items[i].Context
		if parent == nil {
			parent = context.Background()
		}
		if current, ok := parent.Deadline(); !ok || deadline.Before(current) {
			boundCount++
		}
	}
	if boundCount == 0 {
		return items, noopContextCancel
	}
	var pool *sendDeadlinePool
	if a != nil {
		pool = a.deadlinePool
	}
	bounded := append([]SendBatchItem(nil), items...)
	deadlines := make([]*sendDeadlineContext, 0, boundCount)
	for i := range bounded {
		deadline := bounded[i].Deadline
		if deadline.IsZero() {
			continue
		}
		parent := bounded[i].Context
		if parent == nil {
			parent = context.Background()
		}
		if current, ok := parent.Deadline(); ok && !deadline.Before(current) {
			continue
		}
		dc := pool.acquire(parent, deadline)
		bounded[i].Context = dc
		deadlines = append(deadlines, dc)
	}
	return bounded, func() {
		for i := len(deadlines) - 1; i >= 0; i-- {
			deadlines[i].cancel()
		}
	}
}

func (a *App) admitPersonDirectoryGroups(items []SendBatchItem, contexts []context.Context, directoryFacts []*PersonDirectoryChannelFact, groups []sendBatchDirectoryGroup) []sendBatchDirectoryOutcome {
	outcomes := make([]sendBatchDirectoryOutcome, len(groups))
	if batch, ok := a.personDirectory.(PersonDirectoryBatchEnsurer); ok {
		admissions := personDirectoryAdmissions(items, contexts, directoryFacts, groups)
		results := batch.AdmitPersonChannelDirectories(admissions)
		for i := range outcomes {
			outcomes[i].groupIndex = i
			if len(results) != len(admissions) {
				outcomes[i].err = ErrRouteNotReady
			} else {
				outcomes[i].err = results[i]
			}
		}
		return outcomes
	}
	for i, group := range groups {
		item := items[group.representative]
		outcomes[i] = sendBatchDirectoryOutcome{
			groupIndex: i,
			err:        a.ensurePersonDirectory(contexts[group.representative], item.Command),
		}
	}
	return outcomes
}

func personDirectoryAdmissions(items []SendBatchItem, contexts []context.Context, directoryFacts []*PersonDirectoryChannelFact, groups []sendBatchDirectoryGroup) []PersonDirectoryAdmission {
	admissions := make([]PersonDirectoryAdmission, len(groups))
	for i, group := range groups {
		item := items[group.representative]
		admissions[i] = PersonDirectoryAdmission{
			Context: contexts[group.representative], ChannelID: item.Command.ChannelID, ChannelType: int64(item.Command.ChannelType),
			ChannelFact: directoryFacts[group.representative],
		}
	}
	return admissions
}

func (a *App) submitSendBatchLane(
	prepared []SendBatchItem,
	contexts []context.Context,
	allowedItems []bool,
	indexes []int,
	results []SendBatchItemResult,
	permissionDuration time.Duration,
	preAppendStartedAt time.Time,
	preAppendResult string,
	admission BatchAdmission,
	finalize func(int, SendBatchItemResult),
) {
	allowed := make([]SendBatchItem, 0, len(indexes))
	allowedIndexes := make([]int, 0, len(indexes))
	var allowedHookInvoked []bool
	for _, i := range indexes {
		if !allowedItems[i] {
			finalize(i, results[i])
			continue
		}
		item := prepared[i]
		ctx := contexts[i]
		cmd := item.Command
		cmd, reason, err, hookInvoked := a.beforeSendHookWithStatus(ctx, cmd)
		if err != nil {
			results[i] = SendBatchItemResult{Result: SendResult{Reason: reason}, Err: err, PayloadNotRetained: !hookInvoked && !item.Command.NoPersist}
			preAppendResult = sendBatchStageResultErr
			finalize(i, results[i])
			continue
		}
		if reason != ReasonSuccess {
			results[i] = SendBatchItemResult{Result: SendResult{Reason: reason}, PayloadNotRetained: !hookInvoked && !item.Command.NoPersist}
			finalize(i, results[i])
			continue
		}
		if hookInvoked || cmd.NoPersist {
			cmd.PayloadLease = nil
		}
		item.Command = cmd
		if item.ChannelMetadata.Valid && (item.ChannelMetadata.ChannelID.ID != cmd.ChannelID || item.ChannelMetadata.ChannelID.Type != cmd.ChannelType || cmd.RequestScoped || len(cmd.MessageScopedUIDs) > 0) {
			item.ChannelMetadata = AuthoritativeChannelMetadata{}
		}
		if hookInvoked && allowedHookInvoked == nil {
			allowedHookInvoked = make([]bool, len(allowed), len(indexes))
		}
		allowed = append(allowed, item)
		allowedIndexes = append(allowedIndexes, i)
		if allowedHookInvoked != nil {
			allowedHookInvoked = append(allowedHookInvoked, hookInvoked)
		}
	}
	preAppendDuration := time.Since(preAppendStartedAt)
	a.observeSendBatchStage(sendBatchStagePreAppend, preAppendResult, len(indexes), preAppendDuration)
	for _, index := range indexes {
		recordPreparationAttempt(contexts[index], sendtrace.StageMessagePreAppend, preAppendStartedAt, preAppendDuration, preAppendResult)
	}
	if len(allowed) == 0 {
		return
	}
	submitterStartedAt := time.Now()
	if admission != nil {
		a.admitSendBatchLane(admission, allowed, allowedIndexes, allowedHookInvoked, permissionDuration, preAppendDuration, submitterStartedAt, finalize)
		return
	}
	if a == nil || a.submitter == nil {
		for allowedIndex, index := range allowedIndexes {
			results[index].Err = annotateSendBatchTimeout(ErrRouteNotReady, SendBatchFailureDiagnostics{
				FailedStage: sendBatchStageSubmitter, Permission: permissionDuration, PreAppend: preAppendDuration,
				DeadlineBudgetBeforeSubmit: sendBatchDeadlineBudget(allowed[allowedIndex].Deadline, submitterStartedAt),
			})
		}
		a.observeSendBatchStage(sendBatchStageSubmitter, sendBatchStageResultErr, len(allowed), time.Since(submitterStartedAt))
		for _, index := range allowedIndexes {
			finalize(index, results[index])
		}
		return
	}
	if streaming, ok := a.submitter.(sendBatchEachSubmitter); ok {
		emitted := make([]bool, len(allowed))
		submitterResult := sendBatchStageResultOK
		streaming.SendBatchEach(allowed, func(index int, result SendBatchItemResult) {
			if index < 0 || index >= len(allowed) || emitted[index] {
				submitterResult = sendBatchStageResultErr
				return
			}
			emitted[index] = true
			itemDuration := time.Since(submitterStartedAt)
			if result.Err != nil {
				submitterResult = sendBatchStageResultErr
			}
			result.Err = annotateSendBatchTimeout(result.Err, SendBatchFailureDiagnostics{
				FailedStage: sendBatchStageSubmitter, Permission: permissionDuration, PreAppend: preAppendDuration,
				Submitter:                  itemDuration,
				DeadlineBudgetBeforeSubmit: sendBatchDeadlineBudget(allowed[index].Deadline, submitterStartedAt),
			})
			originalIndex := allowedIndexes[index]
			results[originalIndex] = result
			finalize(originalIndex, results[originalIndex])
		})
		submitterDuration := time.Since(submitterStartedAt)
		for index, wasEmitted := range emitted {
			if wasEmitted {
				continue
			}
			submitterResult = sendBatchStageResultErr
			originalIndex := allowedIndexes[index]
			results[originalIndex].Err = annotateSendBatchTimeout(ErrSendBatchEmissionMismatch, SendBatchFailureDiagnostics{
				FailedStage: sendBatchStageSubmitter, Permission: permissionDuration, PreAppend: preAppendDuration,
				Submitter:                  submitterDuration,
				DeadlineBudgetBeforeSubmit: sendBatchDeadlineBudget(allowed[index].Deadline, submitterStartedAt),
			})
			finalize(originalIndex, results[originalIndex])
		}
		a.observeSendBatchStage(sendBatchStageSubmitter, submitterResult, len(allowed), submitterDuration)
		return
	}
	delegated := a.submitter.SendBatch(allowed)
	submitterDuration := time.Since(submitterStartedAt)
	submitterResult := sendBatchStageResultOK
	if len(delegated) != len(allowed) {
		submitterResult = sendBatchStageResultErr
		for allowedIndex, originalIndex := range allowedIndexes {
			results[originalIndex] = SendBatchItemResult{
				Result: SendResult{Reason: ReasonSystemError},
				Err: annotateSendBatchTimeout(ErrSendBatchEmissionMismatch, SendBatchFailureDiagnostics{
					FailedStage: sendBatchStageSubmitter, Permission: permissionDuration, PreAppend: preAppendDuration,
					Submitter:                  submitterDuration,
					DeadlineBudgetBeforeSubmit: sendBatchDeadlineBudget(allowed[allowedIndex].Deadline, submitterStartedAt),
				}),
			}
		}
	} else {
		for _, result := range delegated {
			if result.Err != nil {
				submitterResult = sendBatchStageResultErr
				break
			}
		}
	}
	a.observeSendBatchStage(sendBatchStageSubmitter, submitterResult, len(allowed), submitterDuration)
	if len(delegated) == len(allowed) {
		for i, result := range delegated {
			result.Err = annotateSendBatchTimeout(result.Err, SendBatchFailureDiagnostics{
				FailedStage: sendBatchStageSubmitter, Permission: permissionDuration, PreAppend: preAppendDuration,
				Submitter:                  submitterDuration,
				DeadlineBudgetBeforeSubmit: sendBatchDeadlineBudget(allowed[i].Deadline, submitterStartedAt),
			})
			results[allowedIndexes[i]] = result
		}
	}
	for _, index := range allowedIndexes {
		finalize(index, results[index])
	}
}

func sendBatchDeadlineBudget(deadline, submitterStartedAt time.Time) time.Duration {
	if deadline.IsZero() {
		return 0
	}
	return deadline.Sub(submitterStartedAt)
}

func (a *App) observeSendBatchStage(stage, result string, items int, duration time.Duration) {
	if a == nil || a.sendBatchObserver == nil {
		return
	}
	a.sendBatchObserver.ObserveMessageSendBatchStage(SendBatchStageObservation{
		Stage: stage, Result: result, Items: items, Duration: duration,
	})
}

func (a *App) resolveSendBatchPermissions(items []SendBatchItem, groups []sendBatchPermissionGroup, permissionWorkers int) []sendBatchPermissionOutcome {
	out := make([]sendBatchPermissionOutcome, len(groups))
	if len(groups) == 0 {
		return out
	}
	if a != nil && a.permissionBatch != nil {
		indexes := make([]int, len(groups))
		for i := range indexes {
			indexes[i] = i
		}
		if ctx, shared := sharedSendBatchPermissionContext(items, groups, indexes); shared {
			return a.checkSendPermissionsBatch(ctx, items, groups, indexes)
		}
		for _, cohort := range sendBatchPermissionDeadlineCohorts(items, groups, indexes) {
			ctx, cancel := permissionCohortContext(items, groups, cohort)
			values := a.checkSendPermissionsBatch(ctx, items, groups, cohort.groupIndexes)
			cancel()
			for i, g := range cohort.groupIndexes {
				out[g] = values[i]
			}
		}
		return out
	}
	runMessageBatchWorkers(goruntimeregistry.TaskMessagePermissionBatch, len(groups), permissionWorkers, func(i int) {
		item := items[groups[i].representative]
		ctx := item.Context
		if ctx == nil {
			ctx = context.Background()
		}
		cmd, reason, err := a.checkSendPermission(ctx, item.Command)
		out[i] = sendBatchPermissionOutcome{channelID: cmd.ChannelID, reason: reason, err: err}
	})
	return out
}

func sharedSendBatchPermissionContext(items []SendBatchItem, groups []sendBatchPermissionGroup, groupIndexes []int) (context.Context, bool) {
	ctx := items[groups[groupIndexes[0]].representative].Context
	if ctx == nil {
		ctx = context.Background()
	}
	deadline, hasDeadline := ctx.Deadline()
	for _, groupIndex := range groupIndexes[1:] {
		candidate := items[groups[groupIndex].representative].Context
		if candidate == nil {
			candidate = context.Background()
		}
		candidateDeadline, candidateHasDeadline := candidate.Deadline()
		if candidate.Done() != ctx.Done() || candidateHasDeadline != hasDeadline || hasDeadline && !candidateDeadline.Equal(deadline) {
			return nil, false
		}
	}
	return ctx, true
}

func sendBatchPermissionDeadlineCohorts(items []SendBatchItem, groups []sendBatchPermissionGroup, groupIndexes []int) []sendBatchPermissionDeadlineCohort {
	cohorts := make([]sendBatchPermissionDeadlineCohort, 0, 1)
	for _, groupIndex := range groupIndexes {
		ctx := items[groups[groupIndex].representative].Context
		if ctx == nil {
			ctx = context.Background()
		}
		deadline, hasDeadline := ctx.Deadline()
		cohortIndex := -1
		for i := range cohorts {
			if cohorts[i].hasDeadline == hasDeadline && (!hasDeadline || cohorts[i].deadline.Equal(deadline)) {
				cohortIndex = i
				break
			}
		}
		if cohortIndex < 0 {
			cohortIndex = len(cohorts)
			cohorts = append(cohorts, sendBatchPermissionDeadlineCohort{
				ctx: ctx, deadline: deadline, hasDeadline: hasDeadline,
			})
		}
		cohorts[cohortIndex].groupIndexes = append(cohorts[cohortIndex].groupIndexes, groupIndex)
	}
	sort.SliceStable(cohorts, func(i, j int) bool {
		if cohorts[i].hasDeadline != cohorts[j].hasDeadline {
			return cohorts[i].hasDeadline
		}
		return cohorts[i].hasDeadline && cohorts[i].deadline.Before(cohorts[j].deadline)
	})
	return cohorts
}

func permissionScopeForBatch(cmd SendCommand) (sendPermissionScope, bool) {
	// Request-scoped delivery can depend on the complete target slice and is
	// independently scoped. Its user fact is still deduplicated in the read plan.
	if cmd.RequestScoped || len(cmd.MessageScopedUIDs) > 0 || (cmd.ChannelType == channelTypeThread && cmd.SyncOnce) {
		return sendPermissionScope{}, false
	}
	var (
		hasAgentRouting bool
		wakeAll         bool
	)
	if len(cmd.PublicationMetadata) > 0 {
		routing, ok, err := publication.DecodeAgentRouting(cmd.PublicationMetadata)
		if err != nil {
			return sendPermissionScope{}, false
		}
		if ok {
			if cmd.SyncOnce {
				return sendPermissionScope{}, false
			}
			hasAgentRouting = true
			wakeAll = routing.WakeAll
		}
	}
	return sendPermissionScope{
		fromUID:                cmd.FromUID,
		deviceID:               cmd.DeviceID,
		channelID:              cmd.ChannelID,
		channelType:            cmd.ChannelType,
		normalizePersonChannel: cmd.NormalizePersonChannel,
		entryTrust:             cmd.EntryTrust,
		hasAgentRouting:        hasAgentRouting,
		wakeAll:                wakeAll,
	}, true
}

// runMessageBatchWorkers bounds concurrent read work and joins every worker before returning.
func runMessageBatchWorkers(taskID goruntimeregistry.TaskID, workItems int, maxWorkers int, run func(int)) {
	workers := min(workItems, maxWorkers)
	if workers <= 1 {
		for index := 0; index < workItems; index++ {
			run(index)
		}
		return
	}
	var next atomic.Uint64
	worker := func() {
		for {
			index := int(next.Add(1) - 1)
			if index >= workItems {
				return
			}
			run(index)
		}
	}
	var wait sync.WaitGroup
	wait.Add(workers - 1)
	for range workers - 1 {
		goruntimeregistry.SafeGo(nil, taskID, func() {
			defer wait.Done()
			worker()
		})
	}
	worker()
	wait.Wait()
}

func (a *App) ensurePersonDirectory(ctx context.Context, cmd SendCommand) error {
	if a == nil || a.personDirectory == nil || !sendNeedsPersonDirectory(cmd) {
		return nil
	}
	return a.personDirectory.AdmitPersonChannelDirectory(ctx, cmd.ChannelID, int64(cmd.ChannelType))
}

func sendNeedsPersonDirectory(cmd SendCommand) bool {
	return cmd.ChannelType == channelTypePerson && !cmd.NoPersist && !cmd.SyncOnce && !cmd.RequestScoped
}

func (a *App) beforeSendHook(ctx context.Context, cmd SendCommand) (SendCommand, Reason, error) {
	cmd, reason, err, _ := a.beforeSendHookWithStatus(ctx, cmd)
	return cmd, reason, err
}

// beforeSendHookWithStatus runs plugin and webhook pre-send hooks and reports
// whether any external hook actually received cmd (so callers can keep
// fail-safe PayloadNotRetained proofs when no Send hook was invoked).
func (a *App) beforeSendHookWithStatus(ctx context.Context, cmd SendCommand) (SendCommand, Reason, error, bool) {
	cmd, reason, err, pluginInvoked := a.beforePluginSendHookWithStatus(ctx, cmd)
	if !sendNeedsPersonDirectory(cmd) {
		cmd.PersonDirectoryFence = metadb.PersonDirectoryAppendFence{}
	}
	if err != nil || reason != ReasonSuccess || a == nil || a.beforeSendWebhook == nil {
		return cmd, reason, err, pluginInvoked
	}
	cmd.PayloadLease = nil
	cmd, reason, err = a.beforeSendWebhook.check(ctx, cmd, a.commandChannels)
	cmd.PayloadLease = nil
	return cmd, reason, err, true
}

func (a *App) beforePluginSendHook(ctx context.Context, cmd SendCommand) (SendCommand, Reason, error) {
	cmd, reason, err, _ := a.beforePluginSendHookWithStatus(ctx, cmd)
	return cmd, reason, err
}

func (a *App) beforePluginSendHookWithStatus(ctx context.Context, cmd SendCommand) (SendCommand, Reason, error, bool) {
	if cmd.SkipPluginHooks || a == nil || a.sendHook == nil {
		return cmd, ReasonSuccess, nil, false
	}
	if cmd.Origin == "" {
		cmd.Origin = SendOriginClient
	}
	if cmd.Origin == SendOriginPlugin {
		if cmd.HookDepth >= DefaultPluginSendMaxHookDepth {
			return cmd, ReasonSystemError, ErrSendHookDepthExceeded, false
		}
		cmd.HookDepth++
	}
	if activity, ok := a.sendHook.(OptionalSendHookActivity); ok && !activity.HasActiveSendHook() {
		return cmd, ReasonSuccess, nil, false
	}
	originalRecipients := slices.Clone(cmd.MessageScopedUIDs)
	cmd.PayloadLease = nil
	mutated, reason, err := a.sendHook.BeforeSend(ctx, cmd)
	mutated.PayloadLease = nil
	if err != nil {
		if reason != 0 {
			return mutated, reason, err, true
		}
		return mutated, ReasonSystemError, err, true
	}
	if reason != 0 && reason != ReasonSuccess {
		return mutated, reason, nil, true
	}
	mutated.PersonDirectoryFence = cmd.PersonDirectoryFence
	if cmd.FromUID != mutated.FromUID || cmd.DeviceID != mutated.DeviceID || cmd.ChannelID != mutated.ChannelID || cmd.ChannelType != mutated.ChannelType || cmd.NormalizePersonChannel != mutated.NormalizePersonChannel || cmd.RequestScoped != mutated.RequestScoped || (!sendNeedsPersonDirectory(cmd) && sendNeedsPersonDirectory(mutated)) || !slices.Equal(originalRecipients, mutated.MessageScopedUIDs) {
		// A hook cannot carry admission to another sender or source Channel.
		checked, reason, err := a.checkSendPermission(ctx, mutated)
		if err != nil || reason != ReasonSuccess {
			return checked, reason, err, true
		}
		if checked.ChannelType == channelTypeThread {
			if rootReason, rootErr := a.validateThreadRootForSend(ctx, checked); rootErr != nil || rootReason != ReasonSuccess {
				return checked, rootReason, rootErr, true
			}
		}
		if directoryErr, invariantErr := a.admitSinglePersonDirectory(ctx, &checked, nil); directoryErr != nil || invariantErr != nil {
			return checked, ReasonSystemError, errors.Join(directoryErr, invariantErr), true
		}
		mutated = checked
	}
	return mutated, ReasonSuccess, nil, true
}

// permissionCohortContext seals equal-budget reads without making one item's
// cancellation authoritative for its siblings. Results still use each item's
// original context; shared work stops on the common deadline or final cancel.
func permissionCohortContext(items []SendBatchItem, groups []sendBatchPermissionGroup, cohort sendBatchPermissionDeadlineCohort) (context.Context, context.CancelFunc) {
	if ctx, shared := sharedSendBatchPermissionContext(items, groups, cohort.groupIndexes); shared {
		return ctx, func() {}
	}
	base := context.WithoutCancel(cohort.ctx)
	var ctx context.Context
	var cancel context.CancelFunc
	if cohort.hasDeadline {
		ctx, cancel = context.WithDeadline(base, cohort.deadline)
	} else {
		ctx, cancel = context.WithCancel(base)
	}
	unique := make(map[<-chan struct{}]context.Context, len(cohort.groupIndexes))
	for _, i := range cohort.groupIndexes {
		parent := items[groups[i].representative].Context
		if parent == nil || parent.Done() == nil {
			return ctx, cancel
		}
		unique[parent.Done()] = parent
	}
	var remaining atomic.Int64
	remaining.Store(int64(len(unique)))
	stops := make([]func() bool, 0, len(unique))
	for _, parent := range unique {
		stops = append(stops, context.AfterFunc(parent, func() {
			if remaining.Add(-1) == 0 {
				cancel()
			}
		}))
	}
	return ctx, func() {
		for _, stop := range stops {
			stop()
		}
		cancel()
	}
}
