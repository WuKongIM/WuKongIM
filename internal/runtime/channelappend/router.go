package channelappend

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	contract "github.com/WuKongIM/WuKongIM/internal/contracts/channelappend"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
	runtimechannelid "github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

const (
	defaultRouterRetryBackoff                  = time.Millisecond
	defaultRouterForwardTimeout                = 5 * time.Second
	defaultRouterMaxRouteAttempts              = 3
	defaultRouterMaxConcurrentResolvesPerBatch = 16
	// Bound aggregate group submissions across concurrent SendBatch calls. Five
	// batch-local waves plus bounded spillover preserve recovery throughput when
	// checkpoint work briefly delays append completion without allowing every
	// active session to multiply the append wave.
	defaultRouterMaxConcurrentGroups = 512
	// Keep most of the bounded Cloud Medium gateway candidate in one submit
	// wave while reserving downstream RPC and store-worker headroom.
	defaultRouterMaxConcurrentGroupsPerBatch = 96
)

// errRouterSubmissionUnknown is process-local; it never supplies wire proof.
var errRouterSubmissionUnknown = errors.New("channelappend: prior submission not disproved")

// routerSubmissionError carries uncertainty between internal route attempts.
// Terminal results unwrap it so existing error identity remains unchanged.
type routerSubmissionError struct{ cause error }

func (e *routerSubmissionError) Error() string        { return e.cause.Error() }
func (e *routerSubmissionError) Unwrap() error        { return e.cause }
func (e *routerSubmissionError) Is(target error) bool { return target == errRouterSubmissionUnknown }

var errRouterForwardTimeout = errors.New("channelappend: remote forwarding attempt timed out")

// AuthorityResolver resolves the append authority for a canonical channel.
// Implementations must be safe for concurrent calls from one or more Router instances.
type AuthorityResolver interface {
	// ResolveAppendAuthority returns the current fenced channel authority target.
	ResolveAppendAuthority(context.Context, ChannelID) (AuthorityTarget, error)
}

// metadataAuthorityResolver is an optional fast path that reuses fresh
// request-scoped mutable channel metadata already read during permission checks
// on the initial route attempt, avoiding a redundant Slot channel-metadata RPC.
type metadataAuthorityResolver interface {
	ResolveAppendAuthorityWithMetadata(context.Context, ChannelID, AuthoritativeChannelMetadata) (AuthorityTarget, error)
}

// AuthorityInvalidator optionally invalidates the exact failed fenced route
// before a bounded retry resolves authority metadata again.
type AuthorityInvalidator interface {
	InvalidateAppendAuthority(ChannelID, AuthorityTarget)
}

// LocalSubmitter submits sends to the local channel authority runtime.
// Implementations must be safe for concurrent calls from SendBatch.
type LocalSubmitter interface {
	// SubmitLocal admits a batch to the local channel authority.
	SubmitLocal(context.Context, AuthorityTarget, []SendBatchItem) (*Future, error)
}

// singleLocalSubmitter is an optional fast path for single-item local
// admission that avoids temporary []SendBatchItem slice allocations.
type singleLocalSubmitter interface {
	SubmitLocalOne(context.Context, AuthorityTarget, SendBatchItem) (*Future, error)
}

// RemoteForwarder forwards sends to a remote channel authority.
// Implementations must be safe for concurrent calls from SendBatch.
type RemoteForwarder interface {
	// ForwardSendBatch forwards items to the resolved remote channel authority.
	ForwardSendBatch(context.Context, AuthorityTarget, []SendBatchItem) []SendBatchItemResult
}

// singleRemoteForwarder is an optional fast path for single-item remote
// forwarding that avoids temporary request/result slice allocations.
type singleRemoteForwarder interface {
	ForwardSendOne(context.Context, AuthorityTarget, SendBatchItem) SendBatchItemResult
}

// RouterOptions configures channel authority routing.
type RouterOptions struct {
	// CommandChannelSuffix selects command IDs; empty retains the legacy default.
	CommandChannelSuffix string
	// LocalNodeID is this node's cluster identity.
	LocalNodeID uint64
	// Resolver resolves canonical channel append authority.
	Resolver AuthorityResolver
	// Local handles sends when this node is the resolved channel authority.
	Local LocalSubmitter
	// Remote forwards sends when another node is the resolved channel authority.
	Remote RemoteForwarder
	// RetryBackoff is the bounded pause between route refresh attempts.
	RetryBackoff time.Duration
	// MaxRouteAttempts bounds retries for items that do not carry deadlines.
	MaxRouteAttempts int
	// ForwardTimeout bounds each remote attempt independently of caller lifetime. Zero uses five seconds.
	ForwardTimeout time.Duration
	// MaxOutboundPerNode bounds concurrent remote forwards per leader node. Values <= 0 disable this limit.
	MaxOutboundPerNode int
	// MaxConcurrentResolvesPerBatch bounds concurrent authority lookups for independent canonical channels. Values <= 0 use the default.
	MaxConcurrentResolvesPerBatch int
	// MaxConcurrentGroupsPerBatch bounds concurrently submitted independent canonical-channel groups within one SendBatch. Values <= 0 use the default.
	MaxConcurrentGroupsPerBatch int
	// MaxConcurrentGroups bounds concurrently submitted canonical-channel groups across all SendBatch calls. Values <= 0 use the default.
	MaxConcurrentGroups int
	// Observer receives foreground routing observations.
	Observer RouterObserver
	// PressureObserver receives shared cross-batch group pressure observations.
	PressureObserver RouterGroupPressureObserver
}

// Router sends commands to the current channel authority.
type Router struct {
	// commandChannels applies the deployment suffix without process-global state.
	commandChannels runtimechannelid.CommandCodec
	localNodeID     uint64
	resolver        AuthorityResolver
	local           LocalSubmitter
	remote          RemoteForwarder

	forwardTimeout                time.Duration
	forwardDeadlines              *forwardDeadlinePool
	retryBackoff                  time.Duration
	maxRouteAttempts              int
	maxConcurrentResolvesPerBatch int
	maxConcurrentGroupsPerBatch   int
	maxConcurrentGroups           int
	groupSlots                    chan struct{}
	groupPressureMu               sync.Mutex
	groupInflight                 int
	maxOutbound                   int
	outbound                      map[uint64]int
	outboundMu                    sync.Mutex
	observer                      RouterObserver
	pressureObserver              RouterGroupPressureObserver
}

// NewRouter creates a channel authority router.
func NewRouter(opts RouterOptions) *Router {
	retryBackoff := opts.RetryBackoff
	if retryBackoff <= 0 {
		retryBackoff = defaultRouterRetryBackoff
	}
	forwardTimeout := opts.ForwardTimeout
	if forwardTimeout <= 0 {
		forwardTimeout = defaultRouterForwardTimeout
	}
	maxRouteAttempts := opts.MaxRouteAttempts
	if maxRouteAttempts <= 0 {
		maxRouteAttempts = defaultRouterMaxRouteAttempts
	}
	maxConcurrentGroupsPerBatch := opts.MaxConcurrentGroupsPerBatch
	if maxConcurrentGroupsPerBatch <= 0 {
		maxConcurrentGroupsPerBatch = defaultRouterMaxConcurrentGroupsPerBatch
	}
	maxConcurrentGroups := opts.MaxConcurrentGroups
	if maxConcurrentGroups <= 0 {
		maxConcurrentGroups = defaultRouterMaxConcurrentGroups
	}
	maxConcurrentResolvesPerBatch := opts.MaxConcurrentResolvesPerBatch
	if maxConcurrentResolvesPerBatch <= 0 {
		maxConcurrentResolvesPerBatch = defaultRouterMaxConcurrentResolvesPerBatch
	}
	router := &Router{
		commandChannels:               runtimechannelid.CommandCodec{Suffix: opts.CommandChannelSuffix},
		localNodeID:                   opts.LocalNodeID,
		resolver:                      opts.Resolver,
		local:                         opts.Local,
		remote:                        opts.Remote,
		retryBackoff:                  retryBackoff,
		forwardTimeout:                forwardTimeout,
		forwardDeadlines:              &forwardDeadlinePool{},
		maxRouteAttempts:              maxRouteAttempts,
		maxConcurrentResolvesPerBatch: maxConcurrentResolvesPerBatch,
		maxConcurrentGroupsPerBatch:   maxConcurrentGroupsPerBatch,
		maxConcurrentGroups:           maxConcurrentGroups,
		groupSlots:                    make(chan struct{}, maxConcurrentGroups),
		maxOutbound:                   opts.MaxOutboundPerNode,
		outbound:                      make(map[uint64]int),
		observer:                      opts.Observer,
		pressureObserver:              opts.PressureObserver,
	}
	router.observeGroupPressure()
	return router
}

// Send routes one send command through channel authority.
func (r *Router) Send(ctx context.Context, cmd SendCommand) (SendResult, error) {
	result := r.SendOne(SendBatchItem{Context: ctx, Command: cmd})
	return result.Result, result.Err
}

// SendOne routes a single send item through channel authority without
// allocating batch scheduling slices.
func (r *Router) SendOne(item SendBatchItem) SendBatchItemResult {
	startedAt := time.Now()
	result := r.sendSingle(item)
	observeRouterGroup(r.observer, RouterObservation{
		Path:     "batch",
		Result:   resultClass(result),
		Items:    1,
		Duration: time.Since(startedAt),
	})
	return result
}

// SendBatch routes sends and returns item-aligned results.
func (r *Router) SendBatch(items []SendBatchItem) []SendBatchItemResult {
	results := make([]SendBatchItemResult, len(items))
	r.SendBatchEach(items, func(index int, result SendBatchItemResult) {
		results[index] = result
	})
	return results
}

// SendBatchEach publishes each terminal item result as soon as its canonical
// channel group finishes. Emit calls are serialized, and the method joins all
// admitted group work before returning.
func (r *Router) SendBatchEach(items []SendBatchItem, emit func(int, SendBatchItemResult)) {
	startedAt := time.Now()
	if len(items) == 1 {
		result := r.sendSingle(items[0])
		if emit != nil {
			emit(0, result)
		}
		observeRouterGroup(r.observer, RouterObservation{
			Path:     "batch",
			Result:   resultClass(result),
			Items:    1,
			Duration: time.Since(startedAt),
		})
		return
	}
	results := make([]SendBatchItemResult, len(items))
	finalized := make([]bool, len(items))
	submissionUnknown := make([]bool, len(items))
	touchedLocal := make([]bool, len(items))
	finalize := func(index int, result SendBatchItemResult) {
		if index < 0 || index >= len(results) || finalized[index] {
			return
		}
		if submissionUnknown[index] {
			result.Err = suppressNonSubmission(result.Err)
		}
		if touchedLocal[index] {
			result.PayloadNotRetained = false
		}
		results[index] = result
		finalized[index] = true
		if emit != nil {
			emit(index, result)
		}
	}
	defer func() {
		observeRouterGroup(r.observer, RouterObservation{
			Path:     "batch",
			Result:   routerResultsClass(results),
			Items:    len(items),
			Duration: time.Since(startedAt),
		})
	}()
	pending := make([]int, 0, len(items))
	attempts := make([]int, len(items))
	routeChannels := make([]ChannelID, len(items))
	for i, item := range items {
		prepared, routeChannel, result, done := prepareRouterItem(item, time.Now(), r.commandChannels)
		if done {
			result.PayloadNotRetained = true
			finalize(i, result)
			continue
		}
		items[i] = prepared
		routeChannels[i] = routeChannel
		pending = append(pending, i)
	}

	for len(pending) > 0 {
		groups, nextPending := r.resolvePending(items, routeChannels, results, pending, attempts)
		deferred := make([]bool, len(items))
		for _, group := range groups {
			for _, index := range group.indexes {
				deferred[index] = true
			}
		}
		for _, index := range nextPending {
			deferred[index] = true
		}
		for _, index := range pending {
			if !deferred[index] {
				results[index].PayloadNotRetained = true
				finalize(index, results[index])
			}
		}
		r.submitResolvedGroupsEach(groups, func(groupIndex int, groupResults []SendBatchItemResult) {
			group := groups[groupIndex]
			invalidate := false
			for i, result := range normalizeRouterGroupResults(len(group.indexes), groupResults) {
				index := group.indexes[i]
				if !result.PayloadNotRetained {
					touchedLocal[index] = true
				}
				submissionUnknown[index] = submissionUnknown[index] || errors.Is(result.Err, errRouterSubmissionUnknown)
				invalidate = invalidate || shouldInvalidateRouterAuthority(result.Err)
				if shouldRetryRouterError(result.Err) && canRetryRouterItem(items[index], attempts[index], r.maxRouteAttempts, time.Now()) {
					nextPending = append(nextPending, index)
					continue
				}
				finalize(index, result)
			}
			if invalidate {
				r.invalidateAppendAuthority(group.target.ChannelID, group.target)
			}
		})
		if len(nextPending) == 0 {
			break
		}
		r.waitBeforeRetry(items, nextPending)
		pending = nextPending
	}
	for index := range results {
		if !finalized[index] {
			finalize(index, SendBatchItemResult{Err: ErrAppendResultMissing, PayloadNotRetained: !touchedLocal[index]})
		}
	}
}

// sendSingle keeps one invocation-local stage ledger across existing retries.
// Only its final timeout publishes a value copy; multi-item routing stays absent.
func (r *Router) sendSingle(item SendBatchItem) (out SendBatchItemResult) {
	var timing contract.RoutingFailureDiagnostics
	var touchedLocal bool
	defer func() {
		if errors.Is(out.Err, context.DeadlineExceeded) {
			out.Err = &routingFailureError{cause: out.Err, timing: timing}
		}
		if touchedLocal {
			out.PayloadNotRetained = false
		}
	}()
	prepared, routeChannel, result, done := prepareRouterItem(item, time.Now(), r.commandChannels)
	if done {
		result.PayloadNotRetained = true
		return result
	}
	attempts := 0
	submissionUnknown := false
	for {
		attempts++
		if err := routerItemError(prepared, time.Now()); err != nil {
			return SendBatchItemResult{Err: err, PayloadNotRetained: !touchedLocal}
		}
		if r.resolver == nil {
			return SendBatchItemResult{Err: ErrRouteNotReady, PayloadNotRetained: !touchedLocal}
		}
		started := time.Now()
		timing.Attempts++
		target, err := r.resolveAppendAuthorityForItem(routerItemContext(prepared), routeChannel, prepared, attempts)
		timing.Resolve += time.Since(started)
		if err != nil {
			if shouldRetryRouterError(err) && canRetryRouterItem(prepared, attempts, r.maxRouteAttempts, time.Now()) {
				started := time.Now()
				r.waitBeforeRetry([]SendBatchItem{prepared}, []int{0})
				timing.RetryDelay += time.Since(started)
				continue
			}
			return SendBatchItemResult{Err: err, PayloadNotRetained: !touchedLocal}
		}
		target, err = normalizeRouterTarget(routeChannel, target)
		if err != nil {
			return SendBatchItemResult{Err: err, PayloadNotRetained: !touchedLocal}
		}
		// A refreshed route cannot renew the invocation's directory preparation.
		if prepared.Command.PersonDirectoryFence.Valid() && !preparedCommandMatchesTarget(target, prepared.Command) {
			if directoryRouteBehindProof(target, prepared.Command) && canRetryRouterItem(prepared, attempts, r.maxRouteAttempts, time.Now()) {
				r.invalidateAppendAuthority(routeChannel, target)
				started = time.Now()
				r.waitBeforeRetry([]SendBatchItem{prepared}, []int{0})
				timing.RetryDelay += time.Since(started)
				continue
			}
			return SendBatchItemResult{Result: SendResult{Reason: ReasonNodeNotMatch}, Err: ErrStaleRoute, PayloadNotRetained: !touchedLocal}
		}
		result = r.submitSingleTarget(target, prepared, &timing, &touchedLocal)
		submissionUnknown = submissionUnknown || errors.Is(result.Err, errRouterSubmissionUnknown)
		if shouldInvalidateRouterAuthority(result.Err) {
			r.invalidateAppendAuthority(routeChannel, target)
		}
		if shouldRetryRouterError(result.Err) && canRetryRouterItem(prepared, attempts, r.maxRouteAttempts, time.Now()) {
			started := time.Now()
			r.waitBeforeRetry([]SendBatchItem{prepared}, []int{0})
			timing.RetryDelay += time.Since(started)
			continue
		}
		if submissionUnknown {
			result.Err = suppressNonSubmission(result.Err)
		}
		if !touchedLocal {
			result.PayloadNotRetained = true
		} else {
			result.PayloadNotRetained = false
		}
		return result
	}
}

// routingFailureError carries no identities and retains the exact final cause,
// including existing uncertainty/non-submission transformations before wrapping.
type routingFailureError struct {
	cause  error
	timing contract.RoutingFailureDiagnostics
}

func (e *routingFailureError) Error() string { return e.cause.Error() }
func (e *routingFailureError) Unwrap() error { return e.cause }
func (e *routingFailureError) RoutingFailureDiagnostics() contract.RoutingFailureDiagnostics {
	return e.timing
}

type routerBatchGroup struct {
	target  AuthorityTarget
	indexes []int
	items   []SendBatchItem
}

// routerBatchLane serializes resolved groups that share one batch-local outbound lane.
type routerBatchLane struct {
	groupIndexes []int
}

type routerResolvedChannel struct {
	target AuthorityTarget
	err    error
}

func (r *Router) resolvePendingSingleChannel(channelID ChannelID, items []SendBatchItem, results []SendBatchItemResult, pending []int, attempts []int) ([]routerBatchGroup, []int) {
	var validStack [32]int
	var validIndexes []int
	if len(pending) <= len(validStack) {
		validIndexes = validStack[:0]
	} else {
		validIndexes = make([]int, 0, len(pending))
	}
	for _, index := range pending {
		attempts[index]++
		item := items[index]
		if err := routerItemError(item, time.Now()); err != nil {
			results[index] = SendBatchItemResult{Err: err}
			continue
		}
		if r.resolver == nil {
			results[index] = SendBatchItemResult{Err: ErrRouteNotReady}
			continue
		}
		validIndexes = append(validIndexes, index)
	}
	if len(validIndexes) == 0 {
		return nil, nil
	}
	ctx := routerItemContext(items[validIndexes[0]])
	if len(validIndexes) > 1 {
		// Shared authority lookup survives until every grouped item ends.
		var cancel context.CancelFunc
		ctx, cancel = routerAllItemsContextForIndexes(items, validIndexes)
		defer cancel()
	}
	target, err := r.resolveAppendAuthorityForGroup(ctx, channelID, items, validIndexes, attempts)
	if err == nil {
		target, err = normalizeRouterTarget(channelID, target)
	}
	if err != nil {
		var nextPending []int
		for _, index := range validIndexes {
			item := items[index]
			result := rewriteTerminalRouterError(item, SendBatchItemResult{Err: err}, time.Now())
			if errors.Is(err, ErrAppendNotSubmitted) && !errors.Is(result.Err, ErrAppendNotSubmitted) {
				result.Err = errors.Join(ErrAppendNotSubmitted, result.Err)
			}
			if shouldRetryRouterError(result.Err) && canRetryRouterItem(item, attempts[index], r.maxRouteAttempts, time.Now()) {
				nextPending = append(nextPending, index)
				continue
			}
			results[index] = result
		}
		return nil, nextPending
	}
	group := routerBatchGroup{
		target:  target,
		indexes: make([]int, 0, len(validIndexes)),
		items:   make([]SendBatchItem, 0, len(validIndexes)),
	}
	var nextPending []int
	for _, index := range validIndexes {
		if items[index].Command.PersonDirectoryFence.Valid() && !preparedCommandMatchesTarget(target, items[index].Command) {
			if directoryRouteBehindProof(target, items[index].Command) && canRetryRouterItem(items[index], attempts[index], r.maxRouteAttempts, time.Now()) {
				r.invalidateAppendAuthority(channelID, target)
				nextPending = append(nextPending, index)
				continue
			}
			results[index] = SendBatchItemResult{Result: SendResult{Reason: ReasonNodeNotMatch}, Err: ErrStaleRoute}
			continue
		}
		group.indexes = append(group.indexes, index)
		group.items = append(group.items, items[index])
	}
	return []routerBatchGroup{group}, nextPending
}

func (r *Router) resolvePending(items []SendBatchItem, routeChannels []ChannelID, results []SendBatchItemResult, pending []int, attempts []int) ([]routerBatchGroup, []int) {
	if len(pending) > 0 {
		var (
			firstChannel ChannelID
			haveChannel  bool
			singleCh     = true
		)
		for _, index := range pending {
			ch := routeChannels[index]
			if !haveChannel {
				firstChannel = ch
				haveChannel = true
			} else if ch != firstChannel {
				singleCh = false
				break
			}
		}
		if singleCh {
			return r.resolvePendingSingleChannel(firstChannel, items, results, pending, attempts)
		}
	}
	groups := make([]routerBatchGroup, 0, len(pending))
	indexesByChannel := make(map[ChannelID][]int, len(pending))
	channelOrder := make([]ChannelID, 0, len(pending))
	nextPending := make([]int, 0)
	for _, index := range pending {
		attempts[index]++
		item := items[index]
		if err := routerItemError(item, time.Now()); err != nil {
			results[index] = SendBatchItemResult{Err: err}
			continue
		}
		if r.resolver == nil {
			results[index] = SendBatchItemResult{Err: ErrRouteNotReady}
			continue
		}
		channelID := routeChannels[index]
		if _, ok := indexesByChannel[channelID]; !ok {
			channelOrder = append(channelOrder, channelID)
		}
		indexesByChannel[channelID] = append(indexesByChannel[channelID], index)
	}
	resolved := make([]routerResolvedChannel, len(channelOrder))
	runRouterBatchWorkers(len(channelOrder), r.maxConcurrentResolvesPerBatch, func(channelIndex int) {
		channelID := channelOrder[channelIndex]
		indexes := indexesByChannel[channelID]
		if len(indexes) == 0 {
			return
		}
		ctx := routerItemContext(items[indexes[0]])
		if len(indexes) > 1 {
			// Shared authority lookup survives until every grouped item ends.
			var cancel context.CancelFunc
			ctx, cancel = routerAllItemsContextForIndexes(items, indexes)
			defer cancel()
		}
		target, err := r.resolveAppendAuthorityForGroup(ctx, channelID, items, indexes, attempts)
		if err == nil {
			target, err = normalizeRouterTarget(channelID, target)
		}
		resolved[channelIndex] = routerResolvedChannel{target: target, err: err}
	})
	for channelIndex, channelID := range channelOrder {
		indexes := indexesByChannel[channelID]
		if len(indexes) == 0 {
			continue
		}
		target, err := resolved[channelIndex].target, resolved[channelIndex].err
		if err != nil {
			for _, index := range indexes {
				item := items[index]
				// The shared context is canceled when all items end; retain each
				// item's deadline error instead of leaking that aggregate cause.
				result := rewriteTerminalRouterError(item, SendBatchItemResult{Err: err}, time.Now())
				if errors.Is(err, ErrAppendNotSubmitted) && !errors.Is(result.Err, ErrAppendNotSubmitted) {
					// Preserve supplied proof through deadline conversion; the
					// invocation finalizer still removes it after uncertain submission.
					result.Err = errors.Join(ErrAppendNotSubmitted, result.Err)
				}
				if shouldRetryRouterError(result.Err) && canRetryRouterItem(item, attempts[index], r.maxRouteAttempts, time.Now()) {
					nextPending = append(nextPending, index)
					continue
				}
				results[index] = result
			}
			continue
		}
		group := routerBatchGroup{target: target}
		for _, index := range indexes {
			if items[index].Command.PersonDirectoryFence.Valid() && !preparedCommandMatchesTarget(target, items[index].Command) {
				if directoryRouteBehindProof(target, items[index].Command) && canRetryRouterItem(items[index], attempts[index], r.maxRouteAttempts, time.Now()) {
					r.invalidateAppendAuthority(channelID, target)
					nextPending = append(nextPending, index)
					continue
				}
				results[index] = SendBatchItemResult{Result: SendResult{Reason: ReasonNodeNotMatch}, Err: ErrStaleRoute}
				continue
			}
			group.indexes = append(group.indexes, index)
			group.items = append(group.items, items[index])
		}
		groups = append(groups, group)
	}
	return groups, nextPending
}

// submitResolvedGroups submits independent channel groups while retaining group-index result alignment.
func (r *Router) submitResolvedGroups(groups []routerBatchGroup) [][]SendBatchItemResult {
	results := make([][]SendBatchItemResult, len(groups))
	r.submitResolvedGroupsEach(groups, func(groupIndex int, groupResults []SendBatchItemResult) {
		results[groupIndex] = groupResults
	})
	return results
}

type routerBatchGroupOutcome struct {
	groupIndex int
	results    []SendBatchItemResult
}

// submitResolvedGroupsEach publishes completed independent channel groups on
// the caller goroutine while retaining the configured worker and leader-lane
// bounds. A worker panic cannot strand the join: any missing group is
// normalized by the caller after this helper returns.
func (r *Router) submitResolvedGroupsEach(groups []routerBatchGroup, emit func(int, []SendBatchItemResult)) {
	if len(groups) == 0 {
		return
	}
	lanes := make([]routerBatchLane, len(groups))
	for groupIndex := range groups {
		lanes[groupIndex] = routerBatchLane{groupIndexes: []int{groupIndex}}
	}
	if r.requiresResolvedGroupLanes(groups) {
		lanes = r.resolvedGroupLanes(groups)
	}
	workers := r.maxConcurrentGroupsPerBatch
	if workers > len(lanes) {
		workers = len(lanes)
	}
	if workers <= 1 {
		for _, lane := range lanes {
			for _, groupIndex := range lane.groupIndexes {
				emit(groupIndex, r.submitGroup(groups[groupIndex]))
			}
		}
		return
	}

	outcomes := make(chan routerBatchGroupOutcome, len(groups))
	workerDone := make(chan struct{}, workers)
	var next atomic.Uint64
	for range workers {
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskChannelAppendRouter, func() {
			defer func() { workerDone <- struct{}{} }()
			for {
				laneIndex := int(next.Add(1) - 1)
				if laneIndex >= len(lanes) {
					return
				}
				for _, groupIndex := range lanes[laneIndex].groupIndexes {
					outcomes <- routerBatchGroupOutcome{
						groupIndex: groupIndex,
						results:    r.submitGroup(groups[groupIndex]),
					}
				}
			}
		})
	}
	completedWorkers := 0
	for completedWorkers < workers {
		select {
		case outcome := <-outcomes:
			emit(outcome.groupIndex, outcome.results)
		case <-workerDone:
			completedWorkers++
		}
	}
	for {
		select {
		case outcome := <-outcomes:
			emit(outcome.groupIndex, outcome.results)
		default:
			return
		}
	}
}

// runRouterBatchWorkers executes indexed work with the caller participating in the fixed worker bound.
func runRouterBatchWorkers(workItems int, maxWorkers int, submit func(int)) {
	workers := maxWorkers
	if workers > workItems {
		workers = workItems
	}
	if workers <= 1 {
		for index := 0; index < workItems; index++ {
			submit(index)
		}
		return
	}

	var next atomic.Uint64
	run := func() {
		for {
			index := int(next.Add(1) - 1)
			if index >= workItems {
				return
			}
			submit(index)
		}
	}
	var wg sync.WaitGroup
	wg.Add(workers - 1)
	for worker := 1; worker < workers; worker++ {
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskChannelAppendRouter, func() {
			defer wg.Done()
			run()
		})
	}
	run()
	wg.Wait()
}

// requiresResolvedGroupLanes reports whether one remote leader exceeds its batch-local outbound concurrency limit.
func (r *Router) requiresResolvedGroupLanes(groups []routerBatchGroup) bool {
	if r.maxOutbound <= 0 || r.maxOutbound >= len(groups) {
		return false
	}
	for groupIndex, group := range groups {
		leaderNodeID := group.target.LeaderNodeID
		if leaderNodeID == r.localNodeID {
			continue
		}
		leaderGroups := 1
		for candidateIndex := groupIndex + 1; candidateIndex < len(groups); candidateIndex++ {
			if groups[candidateIndex].target.LeaderNodeID != leaderNodeID {
				continue
			}
			leaderGroups++
			if leaderGroups > r.maxOutbound {
				return true
			}
		}
	}
	return false
}

// resolvedGroupLanes keeps one batch from consuming more concurrent remote slots per leader than the configured outbound limit.
func (r *Router) resolvedGroupLanes(groups []routerBatchGroup) []routerBatchLane {
	lanes := make([]routerBatchLane, 0, len(groups))
	if r.maxOutbound <= 0 {
		for groupIndex := range groups {
			lanes = append(lanes, routerBatchLane{groupIndexes: []int{groupIndex}})
		}
		return lanes
	}

	remoteLanes := make(map[uint64][]int)
	remoteLaneCursor := make(map[uint64]int)
	for groupIndex, group := range groups {
		leaderNodeID := group.target.LeaderNodeID
		if leaderNodeID == r.localNodeID {
			lanes = append(lanes, routerBatchLane{groupIndexes: []int{groupIndex}})
			continue
		}
		leaderLanes := remoteLanes[leaderNodeID]
		if len(leaderLanes) < r.maxOutbound {
			laneIndex := len(lanes)
			lanes = append(lanes, routerBatchLane{groupIndexes: []int{groupIndex}})
			remoteLanes[leaderNodeID] = append(leaderLanes, laneIndex)
			continue
		}
		cursor := remoteLaneCursor[leaderNodeID]
		laneIndex := leaderLanes[cursor%len(leaderLanes)]
		remoteLaneCursor[leaderNodeID] = cursor + 1
		lanes[laneIndex].groupIndexes = append(lanes[laneIndex].groupIndexes, groupIndex)
	}
	return lanes
}

func (r *Router) submitGroup(group routerBatchGroup) []SendBatchItemResult {
	startedAt := time.Now()
	submitted := false
	path := "remote"
	results := make([]SendBatchItemResult, len(group.items))
	activeItems, activePositions := activeRouterGroupItems(group.items, results, time.Now())
	localSubmitted := false
	finish := func() []SendBatchItemResult {
		if !localSubmitted {
			for i := range results {
				results[i].PayloadNotRetained = true
			}
		} else {
			for i := range results {
				if group.items[i].Command.PayloadLease == nil || !results[i].PayloadNotRetained {
					results[i].PayloadNotRetained = false
				}
			}
		}
		observeRouterGroup(r.observer, RouterObservation{Path: path, Result: routerResultsClass(results), Items: len(group.items), Duration: time.Since(startedAt)})
		return results
	}
	finishActive := func(activeResults []SendBatchItemResult) []SendBatchItemResult {
		if submitted {
			activeResults = normalizeRouterGroupResults(len(activeItems), activeResults)
			for i := range activeResults {
				if activeResults[i].Err != nil && !errors.Is(activeResults[i].Err, ErrAppendNotSubmitted) {
					activeResults[i].Err = &routerSubmissionError{cause: activeResults[i].Err}
				}
			}
		}
		results = mergeActiveRouterResults(activePositions, activeResults, results)
		return finish()
	}
	if len(activeItems) == 0 {
		path = "pre_route"
		return finish()
	}
	ctx, cancel := routerAllItemsContext(activeItems)
	defer cancel()
	if !r.acquireGroup(ctx) {
		return finishActive(routerErrorResults(len(activeItems), ctx.Err()))
	}
	defer r.releaseGroup()
	local := group.target.LeaderNodeID == r.localNodeID
	if local {
		path = "local"
		if r.local == nil {
			return finishActive(routerErrorResults(len(activeItems), ErrRouteNotReady))
		}
	} else {
		if r.remote == nil {
			return finishActive(routerErrorResults(len(activeItems), ErrRouteNotReady))
		}
		if !r.acquireOutbound(group.target.LeaderNodeID) {
			return finishActive(routerErrorResults(len(activeItems), ErrBackpressured))
		}
		defer r.releaseOutbound(group.target.LeaderNodeID)
	}
	beforeAdmission := len(activeItems)
	activeItems, activePositions = admitRouterGroupItems(activeItems, activePositions, results)
	if len(activeItems) == 0 {
		return finish()
	}
	if len(activeItems) != beforeAdmission {
		cancel()
		ctx, cancel = routerAllItemsContext(activeItems)
		defer cancel()
	}
	submitted = true
	if local {
		localSubmitted = true
		submitCtx := ctx
		var refScope sendtrace.AppendRPCReferenceScope
		if sendtrace.Enabled() {
			submitCtx, refScope = sendtrace.AcquireAppendRPCReference(ctx, sendtrace.RPCReference{State: "local_untraced"})
		}
		future, err := r.local.SubmitLocal(submitCtx, group.target, activeItems)
		refScope.Release()
		if err != nil {
			return finishActive(routerErrorResults(len(activeItems), err))
		}
		if future == nil {
			return finishActive(routerErrorResults(len(activeItems), ErrAppendResultMissing))
		}
		activeResults, err := future.Wait(ctx)
		if err != nil {
			activeResults = routerErrorResults(len(activeItems), err)
		}
		activeResults = rewriteTerminalRouterErrors(activeItems, activeResults, time.Now())
		return finishActive(activeResults)
	}
	activeResults := r.forwardBatch(ctx, group.target, activeItems)
	activeResults = rewriteTerminalRouterErrors(activeItems, activeResults, time.Now())
	return finishActive(activeResults)
}

func (r *Router) submitSingleTarget(target AuthorityTarget, item SendBatchItem, timing *contract.RoutingFailureDiagnostics, touchedLocal *bool) SendBatchItemResult {
	startedAt := time.Now()
	submitted := false
	path := "remote"
	finish := func(result SendBatchItemResult) SendBatchItemResult {
		if submitted && result.Err != nil && !errors.Is(result.Err, ErrAppendNotSubmitted) {
			result.Err = &routerSubmissionError{cause: result.Err}
		}
		observeRouterGroup(r.observer, RouterObservation{Path: path, Result: resultClass(result), Items: 1, Duration: time.Since(startedAt)})
		return result
	}
	if err := routerItemError(item, time.Now()); err != nil {
		path = "pre_route"
		return finish(SendBatchItemResult{Err: err})
	}
	ctx, cancel := routerSingleItemContext(item)
	defer cancel()
	admissionStarted := time.Now()
	acquired := r.acquireGroup(ctx)
	timing.GroupAdmission += time.Since(admissionStarted)
	if !acquired {
		return finish(rewriteTerminalRouterError(item, SendBatchItemResult{Err: ctx.Err()}, time.Now()))
	}
	defer r.releaseGroup()
	local := target.LeaderNodeID == r.localNodeID
	if local {
		path = "local"
		if r.local == nil {
			return finish(SendBatchItemResult{Err: ErrRouteNotReady})
		}
	} else {
		if r.remote == nil {
			return finish(SendBatchItemResult{Err: ErrRouteNotReady})
		}
		if !r.acquireOutbound(target.LeaderNodeID) {
			return finish(SendBatchItemResult{Err: ErrBackpressured})
		}
		defer r.releaseOutbound(target.LeaderNodeID)
	}
	{
		// gofail: var wkMQTTWillBeforeAppendAdmission bool
		// if wkMQTTWillBeforeAppendAdmission {
		//     return finish(SendBatchItemResult{Err: context.DeadlineExceeded})
		// }
	}
	if item.AppendAdmission != nil {
		var admissionErr error
		started := time.Now()
		item, admissionErr = admitRouterAppend(item)
		timing.AppendAdmission += time.Since(started)
		if admissionErr != nil {
			return finish(SendBatchItemResult{Err: admissionErr})
		}
	}
	{
		// gofail: var wkMQTTWillAfterAppendAdmission bool
		// if wkMQTTWillAfterAppendAdmission {
		//     return finish(SendBatchItemResult{Err: context.DeadlineExceeded})
		// }
	}
	submitted = true
	if local {
		started := time.Now()
		timing.LocalAttempts++
		submitCtx := ctx
		var refScope sendtrace.AppendRPCReferenceScope
		if sendtrace.Enabled() {
			submitCtx, refScope = sendtrace.AcquireAppendRPCReference(ctx, sendtrace.RPCReference{State: "local_untraced"})
		}
		var (
			future *Future
			err    error
		)
		if single, ok := r.local.(singleLocalSubmitter); ok {
			future, err = single.SubmitLocalOne(submitCtx, target, item)
		} else {
			future, err = r.local.SubmitLocal(submitCtx, target, []SendBatchItem{item})
		}
		refScope.Release()
		timing.LocalSubmit += time.Since(started)
		if err != nil {
			if touchedLocal != nil {
				*touchedLocal = true
			}
			return finish(SendBatchItemResult{Err: err})
		}
		if future == nil {
			if touchedLocal != nil {
				*touchedLocal = true
			}
			return finish(SendBatchItemResult{Err: ErrAppendResultMissing})
		}
		defer future.Release()
		started = time.Now()
		activeResult, err := future.WaitOne(ctx)
		timing.LocalWait += time.Since(started)
		if err != nil {
			if touchedLocal != nil {
				*touchedLocal = true
			}
			if errors.Is(err, ErrAppendResultMissing) {
				return finish(SendBatchItemResult{Err: ErrAppendResultMissing})
			}
			return finish(rewriteTerminalRouterError(item, SendBatchItemResult{Err: err}, time.Now()))
		}
		if item.Command.PayloadLease == nil || !activeResult.PayloadNotRetained {
			if touchedLocal != nil {
				*touchedLocal = true
			}
			activeResult.PayloadNotRetained = false
		}
		result := rewriteTerminalRouterError(item, activeResult, time.Now())
		return finish(result)
	}
	started := time.Now()
	timing.RemoteAttempts++
	activeResult := r.forwardOne(ctx, target, item)
	timing.Forward += time.Since(started)
	result := rewriteTerminalRouterError(item, activeResult, time.Now())
	return finish(result)
}

func (r *Router) acquireForwardDeadline(ctx context.Context) (context.Context, *forwardDeadlineContext) {
	if ctx == nil {
		ctx = context.Background()
	}
	deadline := time.Now().Add(r.forwardTimeout)
	if cur, ok := ctx.Deadline(); ok && !deadline.Before(cur) {
		return ctx, nil
	}
	dc := r.forwardDeadlines.acquire(ctx, deadline)
	return dc, dc
}

// forwardOne applies the same forwardTimeout and authority-invalidation
// semantics as forwardBatch while avoiding slice allocations on single SENDs.
func (r *Router) forwardOne(ctx context.Context, target AuthorityTarget, item SendBatchItem) SendBatchItemResult {
	attempt, deadlineCtx := r.acquireForwardDeadline(ctx)
	if deadlineCtx != nil {
		defer deadlineCtx.release()
	}
	var result SendBatchItemResult
	if single, ok := r.remote.(singleRemoteForwarder); ok {
		result = single.ForwardSendOne(attempt, target, item)
	} else {
		results := r.remote.ForwardSendBatch(attempt, target, []SendBatchItem{item})
		if len(results) != 1 {
			return SendBatchItemResult{Err: ErrAppendResultMissing}
		}
		result = results[0]
	}
	if attempt.Err() == nil {
		return result
	}
	if ctx.Err() != nil {
		if errors.Is(result.Err, context.DeadlineExceeded) || errors.Is(result.Err, context.Canceled) {
			r.invalidateAppendAuthority(target.ChannelID, target)
		}
		return result
	}
	if !errors.Is(attempt.Err(), context.DeadlineExceeded) {
		return result
	}
	if routerItemError(item, time.Now()) != nil || (!errors.Is(result.Err, context.DeadlineExceeded) && !errors.Is(result.Err, context.Canceled)) {
		return result
	}
	result.Err = errors.Join(errRouterForwardTimeout, context.DeadlineExceeded)
	if !item.Command.NoPersist && item.Command.ClientMsgNo != "" {
		result.Err = errors.Join(ErrRouteNotReady, result.Err)
	}
	return result
}

// forwardBatch releases an unresponsive leader without canceling caller-owned
// work. Only persistent, keyed sends can safely retry an ambiguous RPC outcome.
func (r *Router) forwardBatch(ctx context.Context, target AuthorityTarget, items []SendBatchItem) []SendBatchItemResult {
	attempt, deadlineCtx := r.acquireForwardDeadline(ctx)
	if deadlineCtx != nil {
		defer deadlineCtx.release()
	}
	results := r.remote.ForwardSendBatch(attempt, target, items)
	if len(results) != len(items) || attempt.Err() == nil {
		return results
	}
	if ctx.Err() != nil {
		// The caller keeps its cancellation result. Evict only this failed
		// route so a later send cannot repeatedly spend its entire deadline
		// waiting on the same disconnected authority.
		for _, result := range results {
			if errors.Is(result.Err, context.DeadlineExceeded) || errors.Is(result.Err, context.Canceled) {
				r.invalidateAppendAuthority(target.ChannelID, target)
				break
			}
		}
		return results
	}
	if !errors.Is(attempt.Err(), context.DeadlineExceeded) {
		return results
	}
	for i := range results {
		if routerItemError(items[i], time.Now()) != nil || (!errors.Is(results[i].Err, context.DeadlineExceeded) && !errors.Is(results[i].Err, context.Canceled)) {
			continue
		}
		results[i].Err = errors.Join(errRouterForwardTimeout, context.DeadlineExceeded)
		if !items[i].Command.NoPersist && items[i].Command.ClientMsgNo != "" {
			results[i].Err = errors.Join(ErrRouteNotReady, results[i].Err)
		}
	}
	return results
}

func prepareRouterItem(item SendBatchItem, now time.Time, channels runtimechannelid.CommandCodec) (SendBatchItem, ChannelID, SendBatchItemResult, bool) {
	if item.Context == nil {
		item.Context = context.Background()
	}
	if err := routerItemError(item, now); err != nil {
		return item, ChannelID{}, SendBatchItemResult{Err: err}, true
	}
	routeChannel, result, done := preRouteChannel(item.Command, channels)
	return item, routeChannel, result, done
}

func preRouteChannel(cmd SendCommand, channels runtimechannelid.CommandCodec) (ChannelID, SendBatchItemResult, bool) {
	if cmd.FromUID == "" {
		return ChannelID{}, SendBatchItemResult{Result: SendResult{Reason: ReasonAuthFail}}, true
	}
	if !validSendPublication(cmd.PublicationMetadata) || (len(cmd.Payload) == 0 && !allowsEmptySendPayload(cmd.PublicationMetadata)) {
		return ChannelID{}, SendBatchItemResult{Result: SendResult{Reason: ReasonInvalidRequest}}, true
	}
	if cmd.RequestScoped || (len(cmd.MessageScopedUIDs) > 0 && cmd.ChannelID == "") {
		return preRouteRequestScopedChannel(cmd, channels)
	}
	if cmd.ChannelID == "" || cmd.ChannelType == 0 {
		return ChannelID{}, SendBatchItemResult{Result: SendResult{Reason: ReasonInvalidRequest}}, true
	}
	channelID, isCommand := channels.FromCommandChannel(cmd.ChannelID)
	if cmd.ChannelType == channelTypeThread {
		if cmd.SyncOnce || isCommand {
			return ChannelID{}, SendBatchItemResult{Err: ErrInvalidCommand}, true
		}
		var err error
		var parsed runtimechannelid.ThreadChannel
		channelID, parsed, err = resolveThreadChannelForAppend(cmd.FromUID, channelID, cmd.NormalizePersonChannel, channels)
		if err != nil {
			return ChannelID{}, SendBatchItemResult{Err: err}, true
		}
		if cmd.NoPersist {
			// Route transient thread messages via parent channel authority so they
			// never materialize a phantom TableIDChannelRuntimeMeta row.
			return ChannelID{ID: parsed.ParentChannelID, Type: parsed.ParentChannelType}, SendBatchItemResult{}, false
		}
		return ChannelID{ID: channelID, Type: cmd.ChannelType}, SendBatchItemResult{}, false
	}
	if cmd.NormalizePersonChannel && cmd.ChannelType == channelTypePerson {
		normalizedChannelID, err := runtimechannelid.NormalizePersonChannel(cmd.FromUID, channelID)
		if err != nil {
			return ChannelID{}, SendBatchItemResult{Err: err}, true
		}
		channelID = normalizedChannelID
	}
	if cmd.SyncOnce || isCommand {
		channelID = channels.ToCommandChannel(channelID)
	}
	return ChannelID{ID: channelID, Type: cmd.ChannelType}, SendBatchItemResult{}, false
}

func preRouteRequestScopedChannel(cmd SendCommand, channels runtimechannelid.CommandCodec) (ChannelID, SendBatchItemResult, bool) {
	if !cmd.SyncOnce {
		return ChannelID{}, SendBatchItemResult{Err: ErrRequestSubscribersRequireSyncOnce}, true
	}
	if cmd.ChannelID != "" {
		return ChannelID{}, SendBatchItemResult{Err: ErrRequestSubscribersConflictChannel}, true
	}
	scoped, err := channels.RequestSubscriberChannelFor(cmd.MessageScopedUIDs)
	if err != nil {
		if errors.Is(err, runtimechannelid.ErrRequestSubscribersRequired) {
			return ChannelID{}, SendBatchItemResult{Err: ErrRequestSubscribersRequired}, true
		}
		return ChannelID{}, SendBatchItemResult{Err: err}, true
	}
	if cmd.NoPersist {
		return ChannelID{ID: scoped.CommandChannelID, Type: scoped.ChannelType}, SendBatchItemResult{}, false
	}
	return ChannelID{ID: scoped.CommandChannelID, Type: scoped.ChannelType}, SendBatchItemResult{}, false
}

func routerItemError(item SendBatchItem, now time.Time) error {
	if item.Context != nil {
		if err := item.Context.Err(); err != nil {
			return err
		}
	}
	if !item.Deadline.IsZero() && !item.Deadline.After(now) {
		return context.DeadlineExceeded
	}
	return nil
}

func routerItemContext(item SendBatchItem) context.Context {
	if item.Context != nil {
		return item.Context
	}
	return context.Background()
}

func normalizeRouterTarget(id ChannelID, target AuthorityTarget) (AuthorityTarget, error) {
	if target.ChannelID != id {
		return AuthorityTarget{}, ErrStaleRoute
	}
	if target.ChannelKey == "" {
		target.ChannelKey = channelKey(target.ChannelID)
	}
	if target.LeaderNodeID == 0 {
		return AuthorityTarget{}, ErrRouteNotReady
	}
	return target, nil
}

func shouldRetryRouterError(err error) bool {
	return errors.Is(err, ErrStaleRoute) ||
		errors.Is(err, ErrNotChannelAuthority) ||
		errors.Is(err, ErrNotLeader) ||
		errors.Is(err, ErrRouteNotReady) ||
		errors.Is(err, context.Canceled)
}

func shouldInvalidateRouterAuthority(err error) bool {
	return errors.Is(err, errRouterForwardTimeout) || errors.Is(err, ErrStaleRoute) ||
		errors.Is(err, ErrNotChannelAuthority) ||
		errors.Is(err, ErrNotLeader) ||
		errors.Is(err, ErrRouteNotReady)
}

func (r *Router) invalidateAppendAuthority(id ChannelID, target AuthorityTarget) {
	if r == nil || r.resolver == nil {
		return
	}
	invalidator, ok := r.resolver.(AuthorityInvalidator)
	if !ok {
		return
	}
	invalidator.InvalidateAppendAuthority(id, target)
}

func canRetryRouterItem(item SendBatchItem, attempts int, maxAttempts int, now time.Time) bool {
	if err := routerItemError(item, now); err != nil {
		return false
	}
	if hasRouterDeadline(item) {
		return true
	}
	return attempts < maxAttempts
}

func hasRouterDeadline(item SendBatchItem) bool {
	if !item.Deadline.IsZero() {
		return true
	}
	if item.Context != nil {
		_, ok := item.Context.Deadline()
		return ok
	}
	return false
}

func (r *Router) waitBeforeRetry(items []SendBatchItem, pending []int) {
	delay := retryDelayForRouterItems(items, pending, r.retryBackoff, time.Now())
	if delay <= 0 {
		return
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	wake, cleanup := routerPendingWakeSignal(items, pending)
	defer cleanup()
	select {
	case <-timer.C:
	case <-wake:
	}
}

func retryDelayForRouterItems(items []SendBatchItem, pending []int, base time.Duration, now time.Time) time.Duration {
	if base <= 0 {
		return 0
	}
	delay := base
	for _, index := range pending {
		deadline, ok := routerItemDeadline(items[index])
		if !ok {
			continue
		}
		remaining := deadline.Sub(now)
		if remaining <= 0 {
			return 0
		}
		if remaining < delay {
			delay = remaining
		}
	}
	return delay
}

func routerItemDeadline(item SendBatchItem) (time.Time, bool) {
	deadline := item.Deadline
	ok := !deadline.IsZero()
	if item.Context != nil {
		if ctxDeadline, ctxOK := item.Context.Deadline(); ctxOK && (!ok || ctxDeadline.Before(deadline)) {
			deadline = ctxDeadline
			ok = true
		}
	}
	return deadline, ok
}

// admitRouterAppend consumes trusted origin permission before either submission
// path. The callback is never retained by a writer or transported to another node.
func admitRouterAppend(item SendBatchItem) (SendBatchItem, error) {
	if err := routerItemError(item, time.Now()); err != nil {
		return item, err
	}
	if item.AppendAdmission == nil {
		return item, nil
	}
	ctx := routerItemContext(item)
	if !item.Deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, item.Deadline)
		defer cancel()
	}
	if err := item.AppendAdmission(ctx); err != nil {
		return item, err
	}
	if err := ctx.Err(); err != nil {
		return item, err
	}
	if err := routerItemError(item, time.Now()); err != nil {
		return item, err
	}
	item.AppendAdmission = nil
	return item, nil
}

// admitRouterGroupItems preserves aligned failures while compacting admitted
// items in the router-owned scratch, never in the caller's immutable batch.
func admitRouterGroupItems(items []SendBatchItem, positions []int, results []SendBatchItemResult) ([]SendBatchItem, []int) {
	first := 0
	for first < len(items) && items[first].AppendAdmission == nil {
		first++
	}
	if first == len(items) {
		return items, positions
	}
	admitted, admittedPositions := items[:first], positions[:first]
	for i := first; i < len(items); i++ {
		item := items[i]
		position := positions[i]
		item, err := admitRouterAppend(item)
		if err != nil {
			results[position] = SendBatchItemResult{Err: err}
			continue
		}
		admitted = append(admitted, item)
		admittedPositions = append(admittedPositions, position)
	}
	return admitted, admittedPositions
}

func activeRouterGroupItems(items []SendBatchItem, results []SendBatchItemResult, now time.Time) ([]SendBatchItem, []int) {
	activeItems := make([]SendBatchItem, 0, len(items))
	activePositions := make([]int, 0, len(items))
	for i, item := range items {
		if err := routerItemError(item, now); err != nil {
			results[i] = SendBatchItemResult{Err: err}
			continue
		}
		activePositions = append(activePositions, i)
		activeItems = append(activeItems, item)
	}
	return activeItems, activePositions
}

func mergeActiveRouterResults(activePositions []int, activeResults []SendBatchItemResult, results []SendBatchItemResult) []SendBatchItemResult {
	activeResults = normalizeRouterGroupResults(len(activePositions), activeResults)
	for i, result := range activeResults {
		position := activePositions[i]
		results[position] = result
	}
	return results
}

func routerAllItemsContext(items []SendBatchItem) (context.Context, context.CancelFunc) {
	if len(items) == 0 {
		return preCanceledRouterAllCtx, noopRouterCancel
	}
	if len(items) == 1 {
		return routerSingleItemContext(items[0])
	}
	return acquireRouterAllItemsCtx(items)
}

func routerAllItemsContextForIndexes(items []SendBatchItem, indexes []int) (context.Context, context.CancelFunc) {
	if len(indexes) == 0 {
		return preCanceledRouterAllCtx, noopRouterCancel
	}
	if len(indexes) == 1 {
		return routerSingleItemContext(items[indexes[0]])
	}
	return acquireRouterAllItemsCtxForIndexes(items, indexes)
}

func routerSingleItemContext(item SendBatchItem) (context.Context, context.CancelFunc) {
	base := routerItemContext(item)
	if deadline, ok := routerItemDeadline(item); ok {
		if current, hasDeadline := base.Deadline(); hasDeadline && !deadline.Before(current) {
			return base, noopRouterCancel
		}
		return context.WithDeadline(base, deadline)
	}
	return base, noopRouterCancel
}

func noopRouterCancel() {}

func routerPendingWakeSignal(items []SendBatchItem, pending []int) (<-chan struct{}, func()) {
	wake := make(chan struct{})
	var wakeOnce sync.Once
	signal := func() {
		wakeOnce.Do(func() { close(wake) })
	}
	watched := make([]SendBatchItem, 0, len(pending))
	for _, index := range pending {
		item := items[index]
		if err := routerItemError(item, time.Now()); err != nil {
			signal()
			return wake, func() {}
		}
		if !routerItemHasTerminalSignal(item) {
			continue
		}
		watched = append(watched, item)
	}
	cleanup := watchRouterItemTerminals(watched, signal, false)
	return wake, cleanup
}

func routerItemHasTerminalSignal(item SendBatchItem) bool {
	if _, ok := routerItemDeadline(item); ok {
		return true
	}
	return item.Context != nil && item.Context.Done() != nil
}

func watchRouterItemTerminals(items []SendBatchItem, signal func(), requireAll bool) func() {
	if len(items) == 0 {
		return func() {}
	}
	var mu sync.Mutex
	stopped := false
	remaining := len(items)
	fire := func() {
		shouldSignal := false
		mu.Lock()
		if !stopped {
			if requireAll {
				remaining--
				shouldSignal = remaining == 0
			} else {
				shouldSignal = true
			}
			if shouldSignal {
				stopped = true
			}
		}
		mu.Unlock()
		if shouldSignal {
			signal()
		}
	}
	cleanups := make([]func(), 0, len(items)*2)
	for _, item := range items {
		cleanups = append(cleanups, watchRouterItemTerminal(item, fire)...)
	}
	return func() {
		mu.Lock()
		stopped = true
		mu.Unlock()
		for _, cleanup := range cleanups {
			cleanup()
		}
	}
}

func watchRouterItemTerminal(item SendBatchItem, signal func()) []func() {
	var once sync.Once
	fire := func() { once.Do(signal) }
	if err := routerItemError(item, time.Now()); err != nil {
		fire()
		return nil
	}
	cleanups := make([]func(), 0, 2)
	if item.Context != nil && item.Context.Done() != nil {
		stop := context.AfterFunc(item.Context, fire)
		cleanups = append(cleanups, func() { stop() })
	}
	if !item.Deadline.IsZero() {
		delay := time.Until(item.Deadline)
		if delay <= 0 {
			fire()
			return cleanups
		}
		timer := time.AfterFunc(delay, fire)
		cleanups = append(cleanups, func() { timer.Stop() })
	}
	return cleanups
}

func normalizeRouterGroupResults(want int, got []SendBatchItemResult) []SendBatchItemResult {
	if len(got) != want {
		return routerErrorResults(want, ErrAppendResultMissing)
	}
	return got
}

func routerErrorResults(n int, err error) []SendBatchItemResult {
	results := make([]SendBatchItemResult, n)
	for i := range results {
		results[i].Err = err
	}
	return results
}

func rewriteTerminalRouterErrors(items []SendBatchItem, results []SendBatchItemResult, now time.Time) []SendBatchItemResult {
	if len(items) == 0 || len(items) != len(results) {
		return results
	}
	for i := range results {
		if results[i].Err == nil {
			continue
		}
		results[i] = rewriteTerminalRouterError(items[i], results[i], now)
	}
	return results
}

func rewriteTerminalRouterError(item SendBatchItem, result SendBatchItemResult, now time.Time) SendBatchItemResult {
	if errors.Is(result.Err, context.Canceled) {
		if err := routerItemError(item, now); errors.Is(err, context.DeadlineExceeded) {
			result.Err = err
		}
	}
	return result
}

func (r *Router) acquireOutbound(nodeID uint64) bool {
	if r.maxOutbound <= 0 {
		return true
	}
	r.outboundMu.Lock()
	defer r.outboundMu.Unlock()
	if r.outbound[nodeID] >= r.maxOutbound {
		return false
	}
	r.outbound[nodeID]++
	return true
}

func (r *Router) acquireGroup(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	// Try non-blocking acquisition first so uncontended SENDs do not trigger
	// lazy cancelCtx.Done() channel allocations.
	select {
	case r.groupSlots <- struct{}{}:
		r.recordGroupAcquire()
		return true
	default:
	}
	select {
	case r.groupSlots <- struct{}{}:
		r.recordGroupAcquire()
		return true
	case <-ctx.Done():
		return false
	}
}

func (r *Router) recordGroupAcquire() {
	r.groupPressureMu.Lock()
	r.groupInflight++
	r.observeGroupPressureLocked()
	r.groupPressureMu.Unlock()
}

func (r *Router) releaseGroup() {
	<-r.groupSlots
	r.groupPressureMu.Lock()
	r.groupInflight--
	r.observeGroupPressureLocked()
	r.groupPressureMu.Unlock()
}

func (r *Router) observeGroupPressure() {
	r.groupPressureMu.Lock()
	defer r.groupPressureMu.Unlock()
	r.observeGroupPressureLocked()
}

func (r *Router) observeGroupPressureLocked() {
	if r.pressureObserver == nil {
		return
	}
	r.pressureObserver.SetChannelAppendRouterGroupPressure(RouterGroupPressureObservation{
		Inflight: r.groupInflight,
		Capacity: r.maxConcurrentGroups,
	})
}

func (r *Router) releaseOutbound(nodeID uint64) {
	if r.maxOutbound <= 0 {
		return
	}
	r.outboundMu.Lock()
	defer r.outboundMu.Unlock()
	if r.outbound[nodeID] <= 1 {
		delete(r.outbound, nodeID)
		return
	}
	r.outbound[nodeID]--
}

// resolveAppendAuthorityForItem uses fresh request-scoped permission channel
// metadata on the initial attempt when supported by the resolver, avoiding a
// redundant Slot channel-metadata RPC. Route retries always reread authority.
func (r *Router) resolveAppendAuthorityForItem(ctx context.Context, channelID ChannelID, item SendBatchItem, attempt int) (AuthorityTarget, error) {
	if attempt == 1 && item.ChannelMetadata.Valid && item.ChannelMetadata.ChannelID == channelID {
		if fast, ok := r.resolver.(metadataAuthorityResolver); ok {
			return fast.ResolveAppendAuthorityWithMetadata(ctx, channelID, item.ChannelMetadata)
		}
	}
	return r.resolver.ResolveAppendAuthority(ctx, channelID)
}

// resolveAppendAuthorityForGroup reuses fresh permission channel metadata only
// when every item in the canonical channel group is on its first route attempt
// and carries matching valid metadata for channelID.
func (r *Router) resolveAppendAuthorityForGroup(ctx context.Context, channelID ChannelID, items []SendBatchItem, indexes []int, attempts []int) (AuthorityTarget, error) {
	if fast, ok := r.resolver.(metadataAuthorityResolver); ok && len(indexes) > 0 {
		first := items[indexes[0]].ChannelMetadata
		if attempts[indexes[0]] == 1 && first.Valid && first.ChannelID == channelID {
			consistent := true
			for _, idx := range indexes[1:] {
				meta := items[idx].ChannelMetadata
				if attempts[idx] != 1 || !meta.Valid || meta != first {
					consistent = false
					break
				}
			}
			if consistent {
				return fast.ResolveAppendAuthorityWithMetadata(ctx, channelID, first)
			}
		}
	}
	return r.resolver.ResolveAppendAuthority(ctx, channelID)
}

// suppressNonSubmission preserves uncertainty from any prior submitted call.
// Formatting, rather than wrapping, deliberately removes the negative capability.
func suppressNonSubmission(err error) error {
	if errors.Is(err, ErrAppendNotSubmitted) {
		return fmt.Errorf("%w: earlier submission unresolved; later response: %s", ErrAppendFailed, err)
	}
	if internal, ok := err.(*routerSubmissionError); ok {
		return internal.cause
	}
	return err
}
