package channelappend

import (
	"context"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

const (
	channelTypeAgentGroup        uint8 = 12
	legacySettingStreamBit       uint8 = 1 << 1
	agentLoopAlertCooldownSec    int64 = 10
	agentLoopGuardMaxRebuildCap  int   = 64
	agentLoopGuardMaxRawScanCap  int   = 256
	agentLoopGuardMaxRebuildPage int   = 4
)

// AgentGroupStateReader reads one bounded single-page authoritative AgentGroup (12) state.
type AgentGroupStateReader interface {
	GetAgentGroupStateAuthoritative(ctx context.Context, channelID string, channelType int64) (metadb.AgentGroupState, error)
}

// AgentGroupTailRecord carries minimal immutable fields needed to rebuild the O(1) loop guard
// on cold activation or 256-Slot Leader failover without scanning full payloads.
type AgentGroupTailRecord struct {
	// MessageSeq is the committed channel sequence.
	MessageSeq uint64
	// FromUID is the original sender UID.
	FromUID string
	// SyncOnce reports whether this record was a one-shot sync command.
	SyncOnce bool
	// NoPersist reports whether this record was transient.
	NoPersist bool
	// PublicationMetadata carries optional SourceAgentGroup routing bytes (including persisted hop_depth).
	PublicationMetadata []byte
}

// AgentGroupTailReader reads up to limit recent committed records in reverse sequence order
// at or below beforeSeq (0 starts at the latest committed sequence).
type AgentGroupTailReader interface {
	ReadAgentGroupCommittedTail(ctx context.Context, channelID ChannelID, beforeSeq uint64, limit int) ([]AgentGroupTailRecord, error)
}

// AgentGroupSystemChecker identifies internal system UIDs that are neutral to the anti-loop guard.
type AgentGroupSystemChecker interface {
	IsSystemUID(uid string) bool
}

// AgentLoopLimitAlert is the rate-limited alert payload emitted when an AgentGroup or Thread soft-freezes.
type AgentLoopLimitAlert struct {
	// ChannelID is the frozen channel or thread ID.
	ChannelID string
	// ChannelType is 12 (AgentGroup) or 13 (Thread).
	ChannelType uint8
	// ParentChannelID is the enclosing AgentGroup (12) channel ID (equals ChannelID for main group).
	ParentChannelID string
	// ParentChannelType is 12.
	ParentChannelType uint8
	// FromUID is the rejected agent sender UID.
	FromUID string
	// ConsecutiveAgentTurns is the current frozen consecutive agent turn counter.
	ConsecutiveAgentTurns uint16
	// EffectiveHop is the computed effective hop depth that exceeded the limit.
	EffectiveHop uint16
	// MaxConsecutiveAgentTurns is the channel policy turn limit.
	MaxConsecutiveAgentTurns uint16
	// MaxHopDepth is the channel policy hop limit.
	MaxHopDepth uint16
	// TraceID is the optional caller trace_id from agent_routing.
	TraceID string
	// OccurredAtMS is the Unix millisecond timestamp when rejection occurred.
	OccurredAtMS int64
}

// AgentLoopAlertObserver receives rate-limited soft-freeze alerts (best-effort, non-blocking).
type AgentLoopAlertObserver interface {
	ObserveAgentLoopLimitAlert(ctx context.Context, alert AgentLoopLimitAlert)
}

// AgentGroupMetricsObserver records low-cardinality Prometheus metrics for AgentGroup runtime paths.
type AgentGroupMetricsObserver interface {
	ObserveAgentGroupDeliveryRecipients(scope, outcome string, count int)
	ObserveAgentGroupLoopRejection(scope, reason string)
	ObserveAgentGroupLoopGuardRebuild(result string)
}

// agentLoopGuard holds O(1) in-memory anti-loop state inside one 256-Slot Leader channelWriter.
type agentLoopGuard struct {
	initialized           bool
	consecutiveAgentTurns uint16
	lastHumanSeq          uint64
	lastAlertUnixSec      int64
}

// agentGroupStateCache caches the bounded <=1,024-member AgentGroup (12) snapshot
// fenced by SubscriberMutationVersion inside one channelWriter.
type agentGroupStateCache struct {
	ready           bool
	mutationVersion uint64
	state           metadb.AgentGroupState
}

func (c agentGroupStateCache) matches(target AuthorityTarget) bool {
	return c.ready && c.mutationVersion == target.SubscriberMutationVersion
}

func isAgentGroupChannelID(id ChannelID) bool {
	if id.Type == channelTypeAgentGroup {
		return true
	}
	if id.Type == channelTypeThread {
		parsed, err := runtimechannelid.DecodeThreadChannel(id.ID)
		return err == nil && parsed.ParentChannelType == channelTypeAgentGroup
	}
	return false
}

func agentGroupScopeForAppend(id ChannelID, commandChannels runtimechannelid.CommandCodec) (parentID string, isThread bool, ok bool) {
	if id.Type == channelTypeAgentGroup {
		if _, isCmd := commandChannels.FromCommandChannel(id.ID); isCmd {
			return "", false, false
		}
		return id.ID, false, true
	}
	if id.Type == channelTypeThread {
		parsed, err := runtimechannelid.DecodeThreadChannel(id.ID)
		if err != nil || parsed.ParentChannelType != channelTypeAgentGroup {
			return "", true, false
		}
		return parsed.ParentChannelID, true, true
	}
	return "", false, false
}

func (p appendPorts) isAgentGroupSystemSender(cmd SendCommand) bool {
	if p.systemUIDs != nil && p.systemUIDs.IsSystemUID(cmd.FromUID) {
		return true
	}
	if p.systemDeviceID != "" && cmd.DeviceID == p.systemDeviceID {
		return true
	}
	return false
}

func (p appendPorts) nowTime() time.Time {
	if p.clock != nil {
		return p.clock.Now()
	}
	return time.Now()
}

func (p appendPorts) observeLoopRejection(isThread bool, reason string) {
	if p.agentGroupMetrics == nil {
		return
	}
	scope := "group"
	if isThread {
		scope = "thread"
	}
	p.agentGroupMetrics.ObserveAgentGroupLoopRejection(scope, reason)
}

func (p appendPorts) observeLoopGuardRebuild(result string) {
	if p.agentGroupMetrics == nil {
		return
	}
	p.agentGroupMetrics.ObserveAgentGroupLoopGuardRebuild(result)
}

func emitAgentLoopAlertsBestEffort(ctx context.Context, observer AgentLoopAlertObserver, alerts []AgentLoopLimitAlert) {
	if observer == nil || len(alerts) == 0 {
		return
	}
	for _, alert := range alerts {
		func(a AgentLoopLimitAlert) {
			defer func() { _ = recover() }()
			observer.ObserveAgentLoopLimitAlert(ctx, a)
		}(alert)
	}
}

func agentGroupActorMap(members []metadb.AgentGroupMember) map[string]uint8 {
	out := make(map[string]uint8, len(members))
	for _, m := range members {
		out[m.UID] = m.ActorKind
	}
	return out
}

func effectiveAgentGroupPolicy(parentID string, state metadb.AgentGroupState) metadb.AgentGroupPolicy {
	pol := state.Policy
	if pol.MaxConsecutiveAgentTurns == 0 || pol.MaxHopDepth == 0 {
		def := metadb.DefaultAgentGroupPolicy(parentID)
		if pol.MaxConsecutiveAgentTurns == 0 {
			pol.MaxConsecutiveAgentTurns = def.MaxConsecutiveAgentTurns
		}
		if pol.MaxHopDepth == 0 {
			pol.MaxHopDepth = def.MaxHopDepth
		}
	}
	return pol
}

func (e appendEffect) loadAgentGroupStateForAppend(ctx context.Context, parentID string, isThread bool, ports appendPorts) (metadb.AgentGroupState, agentGroupStateCache, error) {
	if !isThread && e.agentGroupCache.matches(e.target) {
		return e.agentGroupCache.state, e.agentGroupCache, nil
	}
	state, err := ports.agentGroupStates.GetAgentGroupStateAuthoritative(ctx, parentID, metadb.ChannelTypeAgentGroup)
	if err != nil {
		return metadb.AgentGroupState{}, agentGroupStateCache{}, err
	}
	var nextCache agentGroupStateCache
	if !isThread {
		nextCache = agentGroupStateCache{
			ready:           true,
			mutationVersion: e.target.SubscriberMutationVersion,
			state:           state,
		}
	}
	return state, nextCache, nil
}

// AgentLoopGuardInspection reports the non-activating tail-reconstructed anti-loop state
// for an AgentGroup (12) or derived Thread (t1/12/...).
type AgentLoopGuardInspection struct {
	// ConsecutiveAgentTurns counts consecutive committed agent messages since the latest human message.
	ConsecutiveAgentTurns uint16
	// LastHumanSeq is the committed message sequence of the latest human message terminating the tail scan (0 if none in scanned window).
	LastHumanSeq uint64
	// SoftFrozen reports whether ConsecutiveAgentTurns has reached or exceeded policy.MaxConsecutiveAgentTurns.
	SoftFrozen bool
	// RemainingAgentTurns is the remaining consecutive agent turn budget before soft-freeze.
	RemainingAgentTurns uint16
	// ScannedRecords counts raw committed tail records inspected across bounded pages.
	ScannedRecords int
	// Truncated reports whether the bounded raw scan cap was reached before hitting a human message or channel start.
	Truncated bool
}

// InspectAgentLoopGuardFromTail deterministically computes the current anti-loop Chain Guard
// state for channelID using the exact bounded reverse committed tail scan used by Leader rebuilds.
func InspectAgentLoopGuardFromTail(
	ctx context.Context,
	channelID ChannelID,
	policy metadb.AgentGroupPolicy,
	actorByUID map[string]uint8,
	tailReader AgentGroupTailReader,
	systemUIDs AgentGroupSystemChecker,
) (AgentLoopGuardInspection, error) {
	limit := int(policy.MaxConsecutiveAgentTurns)
	if limit <= 0 {
		limit = int(metadb.AgentGroupDefaultMaxAgentTurns)
	}
	if limit > agentLoopGuardMaxRebuildCap {
		limit = agentLoopGuardMaxRebuildCap
	}
	var (
		turns        uint16
		lastHumanSeq uint64
		scannedRaw   int
		truncated    bool
	)
	if tailReader != nil {
		var beforeSeq uint64
		stopped := false
		for page := 0; page < agentLoopGuardMaxRebuildPage && !stopped && int(turns) < limit && scannedRaw < agentLoopGuardMaxRawScanCap; page++ {
			pageLimit := limit - int(turns)
			if page > 0 && pageLimit < agentLoopGuardMaxRebuildCap {
				pageLimit = agentLoopGuardMaxRebuildCap
			}
			if remRaw := agentLoopGuardMaxRawScanCap - scannedRaw; pageLimit > remRaw {
				pageLimit = remRaw
			}
			records, err := tailReader.ReadAgentGroupCommittedTail(ctx, channelID, beforeSeq, pageLimit)
			if err != nil {
				return AgentLoopGuardInspection{}, err
			}
			if len(records) == 0 {
				break
			}
			var lowestSeq uint64
			for _, rec := range records {
				scannedRaw++
				if lowestSeq == 0 || (rec.MessageSeq > 0 && rec.MessageSeq < lowestSeq) {
					lowestSeq = rec.MessageSeq
				}
				if rec.SyncOnce || rec.NoPersist {
					continue
				}
				if systemUIDs != nil && systemUIDs.IsSystemUID(rec.FromUID) {
					continue
				}
				if actorKind, ok := actorByUID[rec.FromUID]; ok {
					if actorKind == metadb.AgentActorKindHuman {
						lastHumanSeq = rec.MessageSeq
						stopped = true
						break
					}
					turns++
				} else {
					routing, hasRouting, decErr := publication.DecodeAgentRouting(rec.PublicationMetadata)
					if decErr == nil && hasRouting && routing.HopDepth > 0 {
						turns++
					} else {
						lastHumanSeq = rec.MessageSeq
						stopped = true
						break
					}
				}
				if int(turns) >= limit {
					stopped = true
					break
				}
			}
			if stopped || int(turns) >= limit || len(records) < pageLimit || lowestSeq <= 1 {
				break
			}
			beforeSeq = lowestSeq - 1
		}
		if !stopped && int(turns) < limit && scannedRaw >= agentLoopGuardMaxRawScanCap {
			truncated = true
		}
	}
	var remaining uint16
	if int(turns) < limit {
		remaining = uint16(limit - int(turns))
	}
	return AgentLoopGuardInspection{
		ConsecutiveAgentTurns: turns,
		LastHumanSeq:          lastHumanSeq,
		SoftFrozen:            int(turns) >= limit,
		RemainingAgentTurns:   remaining,
		ScannedRecords:        scannedRaw,
		Truncated:             truncated,
	}, nil
}

func rebuildAgentLoopGuardFromTail(
	ctx context.Context,
	channelID ChannelID,
	policy metadb.AgentGroupPolicy,
	actorByUID map[string]uint8,
	guard agentLoopGuard,
	ports appendPorts,
) (agentLoopGuard, error) {
	inspected, err := InspectAgentLoopGuardFromTail(ctx, channelID, policy, actorByUID, ports.agentGroupTail, ports.systemUIDs)
	if err != nil {
		ports.observeLoopGuardRebuild("error")
		return guard, err
	}
	guard.consecutiveAgentTurns = inspected.ConsecutiveAgentTurns
	guard.lastHumanSeq = inspected.LastHumanSeq
	guard.initialized = true
	ports.observeLoopGuardRebuild("ok")
	return guard, nil
}

// runAgentGroupAppend applies the Leader-local O(1) anti-loop guard after same-batch
// idempotency coalescing, rewrites authoritative hop_depth on admitted items, appends
// only admitted items, and commits guard turns strictly when every admitted item commits.
func (e appendEffect) runAgentGroupAppend(
	runtimeCtx context.Context,
	ports appendPorts,
	batch idempotentAppendBatch,
	parentID string,
	isThread bool,
	completion *appendCompletedEvent,
) string {
	loadCtx := ports.cancelPool.acquire(runtimeCtx)
	state, nextCache, err := e.loadAgentGroupStateForAppend(loadCtx, parentID, isThread, ports)
	if err == nil {
		loadCtx.markClean()
	}
	loadCtx.releaseIfClean()
	if err != nil {
		completion.agentGuardReset = true
		unique := appendBatchErrorCompletions(batch.items, err)
		completion.items = append(completion.items, batch.expandCompletions(unique)...)
		return appendCompletionsResultClass(completion.items)
	}
	completion.agentGroupCache = nextCache

	policy := effectiveAgentGroupPolicy(parentID, state)
	actorByUID := agentGroupActorMap(state.Members)

	// Rebuild from committed tail if uninitialized and any non-system agent send appears before a human reset.
	guard := e.agentGuard
	if !guard.initialized {
		needsRebuild := false
		for _, item := range batch.items {
			cmd := item.Command
			if cmd.NoPersist || ports.isAgentGroupSystemSender(cmd) {
				continue
			}
			actorKind, found := actorByUID[cmd.FromUID]
			if found && actorKind == metadb.AgentActorKindAgent {
				needsRebuild = true
				break
			}
			// A leading human message resets consecutiveAgentTurns to 0 deterministically.
			break
		}
		if needsRebuild {
			rebuildCtx := ports.cancelPool.acquire(runtimeCtx)
			rebuilt, rebuildErr := rebuildAgentLoopGuardFromTail(rebuildCtx, e.target.ChannelID, policy, actorByUID, guard, ports)
			if rebuildErr == nil {
				rebuildCtx.markClean()
			}
			rebuildCtx.releaseIfClean()
			if rebuildErr != nil {
				completion.agentGuardReset = true
				unique := appendBatchErrorCompletions(batch.items, rebuildErr)
				completion.items = append(completion.items, batch.expandCompletions(unique)...)
				return appendCompletionsResultClass(completion.items)
			}
			guard = rebuilt
		}
	}

	simGuard := guard
	uniqueCompletions := make([]appendItemCompletion, len(batch.items))
	admitted := make([]preparedSend, 0, len(batch.items))
	admittedIdx := make([]int, 0, len(batch.items))
	admittedHuman := make([]bool, 0, len(batch.items))
	var pendingAlerts []AgentLoopLimitAlert
	now := ports.nowTime()

	for i, item := range batch.items {
		cmd := item.Command
		if cmd.NoPersist || ports.isAgentGroupSystemSender(cmd) {
			admitted = append(admitted, item)
			admittedIdx = append(admittedIdx, i)
			admittedHuman = append(admittedHuman, false)
			continue
		}
		actorKind, found := actorByUID[cmd.FromUID]
		if found && actorKind == metadb.AgentActorKindAgent {
			routing, _, _ := publication.DecodeAgentRouting(cmd.PublicationMetadata)
			nextTurn := simGuard.consecutiveAgentTurns + 1
			effectiveHop := nextTurn
			if routing.HopDepth > effectiveHop {
				effectiveHop = routing.HopDepth
			}
			if nextTurn > policy.MaxConsecutiveAgentTurns || effectiveHop > policy.MaxHopDepth {
				reasonLabel := "hop_depth"
				if nextTurn > policy.MaxConsecutiveAgentTurns {
					reasonLabel = "consecutive_turns"
				}
				ports.observeLoopRejection(isThread, reasonLabel)
				uniqueCompletions[i] = appendItemCompletion{
					item:      item,
					result:    SendBatchItemResult{Result: SendResult{Reason: ReasonAgentLoopLimitExceeded}},
					committed: false,
				}
				nowSec := now.Unix()
				if nowSec-simGuard.lastAlertUnixSec >= agentLoopAlertCooldownSec {
					simGuard.lastAlertUnixSec = nowSec
					pendingAlerts = append(pendingAlerts, AgentLoopLimitAlert{
						ChannelID:                e.target.ChannelID.ID,
						ChannelType:              e.target.ChannelID.Type,
						ParentChannelID:          parentID,
						ParentChannelType:        channelTypeAgentGroup,
						FromUID:                  cmd.FromUID,
						ConsecutiveAgentTurns:    simGuard.consecutiveAgentTurns,
						EffectiveHop:             effectiveHop,
						MaxConsecutiveAgentTurns: policy.MaxConsecutiveAgentTurns,
						MaxHopDepth:              policy.MaxHopDepth,
						TraceID:                  routing.TraceID,
						OccurredAtMS:             now.UnixMilli(),
					})
				}
				continue
			}
			nextMeta, metaErr := publication.WithAgentRoutingHopDepth(cmd.PublicationMetadata, effectiveHop)
			if metaErr != nil {
				uniqueCompletions[i] = appendItemCompletion{
					item:      item,
					result:    SendBatchItemResult{Result: SendResult{Reason: ReasonInvalidRequest}},
					committed: false,
				}
				continue
			}
			item.Command.PublicationMetadata = nextMeta
			batch.items[i].Command.PublicationMetadata = nextMeta
			simGuard.consecutiveAgentTurns = nextTurn
			simGuard.initialized = true
			admitted = append(admitted, item)
			admittedIdx = append(admittedIdx, i)
			admittedHuman = append(admittedHuman, false)
			continue
		}

		// Human durable message: force hop_depth = 0 if SourceAgentGroup metadata is present and reset turns.
		if len(cmd.PublicationMetadata) > 0 {
			if _, hasRouting, decErr := publication.DecodeAgentRouting(cmd.PublicationMetadata); decErr == nil && hasRouting {
				if nextMeta, metaErr := publication.WithAgentRoutingHopDepth(cmd.PublicationMetadata, 0); metaErr == nil {
					item.Command.PublicationMetadata = nextMeta
					batch.items[i].Command.PublicationMetadata = nextMeta
				}
			}
		}
		simGuard.consecutiveAgentTurns = 0
		simGuard.initialized = true
		admitted = append(admitted, item)
		admittedIdx = append(admittedIdx, i)
		admittedHuman = append(admittedHuman, true)
	}

	emitAgentLoopAlertsBestEffort(runtimeCtx, ports.agentLoopAlerts, pendingAlerts)

	if len(admitted) == 0 {
		completion.agentGuard = simGuard
		completion.hasAgentGuard = true
		completion.items = append(completion.items, batch.expandCompletions(uniqueCompletions)...)
		return appendCompletionsResultClass(completion.items)
	}

	admittedBatch := idempotentAppendBatch{items: admitted}
	phaseObserver := newAppendPhaseObserver(e.seq, admittedBatch)
	req := appendRequest(e.target, admitted, appendInitialAttempt)
	appendCancelCtx := ports.cancelPool.acquire(phaseObserver.withContext(runtimeCtx))
	startedAt := time.Now()
	res, appendErr := ports.appender.AppendBatch(appendCancelCtx, req)
	appendDur := time.Since(startedAt)
	if appendErr == nil {
		appendCancelCtx.markClean()
	}
	appendCancelCtx.releaseIfClean()
	completion.duration = appendDur

	if appendErr != nil {
		admittedCompletions, retryDur, recovery := appendBatchErrorCompletionsOrRecoveriesAndRetry(runtimeCtx, e.target, admitted, appendErr, ports, phaseObserver)
		completion.duration += retryDur
		for j, c := range admittedCompletions {
			uniqueCompletions[admittedIdx[j]] = c
		}
		observeIdempotencyRecovery(ports.observer, recovery)
		// Uncertain or recovered append outcome: force fresh tail rebuild on next write.
		completion.agentGuard = simGuard
		completion.agentGuardReset = true
		completion.items = append(completion.items, batch.expandCompletions(uniqueCompletions)...)
		return appendCompletionsResultClass(completion.items)
	}

	admittedCompletions := appendResultCompletions(admitted, res)
	allCommitted := len(admittedCompletions) == len(admitted)
	for j, c := range admittedCompletions {
		uniqueCompletions[admittedIdx[j]] = c
		if !c.committed || c.result.Err != nil || c.result.Result.Reason != ReasonSuccess {
			allCommitted = false
			continue
		}
		if admittedHuman[j] && c.appended.MessageSeq > simGuard.lastHumanSeq {
			simGuard.lastHumanSeq = c.appended.MessageSeq
		}
	}
	if allCommitted {
		completion.agentGuard = simGuard
		completion.hasAgentGuard = true
	} else {
		completion.agentGuard = simGuard
		completion.agentGuardReset = true
	}
	completion.items = append(completion.items, batch.expandCompletions(uniqueCompletions)...)
	return appendCompletionsResultClass(completion.items)
}
