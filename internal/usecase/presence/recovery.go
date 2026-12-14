package presence

import (
	"context"
	"errors"
	"sync"

	authority "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
)

// RecoveryDirectory owns reconstructed UID proofs under exact authority fences.
type RecoveryDirectory interface {
	RecoveryUIDs(RouteTarget, []string) ([]string, error)
	InstallRecoveredRoutes(RouteTarget, []string, []Route) error
	EndpointsByUIDs(RouteTarget, []string) ([]Route, error)
}

// RecoveryOwners returns a complete bounded read from all current gateway owners.
// Partial/unavailable owner evidence must be returned as an error.
type RecoveryOwners interface {
	RecoverRoutes(context.Context, RouteTarget, []string) ([]Route, error)
}

// RecoveryOptions controls optional diagnostic accounting without changing
// proof, deadlines or publication behavior.
type RecoveryOptions struct {
	// ResultCensus scans decoded result/page structure. Enable only with the
	// existing opt-in RPC diagnostics; cheap scheduler counts are always retained.
	ResultCensus bool
}

// NewAuthorityRecoveryWithOptions fixes diagnostic accounting at construction.
func NewAuthorityRecoveryWithOptions(directory RecoveryDirectory, owners RecoveryOwners, options RecoveryOptions) *AuthorityRecovery {
	// A typed-nil built-in Directory is missing support, not a usable port.
	if builtin, ok := directory.(*authority.Directory); ok && builtin == nil {
		directory = nil
	}
	r := &AuthorityRecovery{directory: directory, owners: owners, resultCensus: options.ResultCensus,
		inFlight: make(map[recoveryUIDKey]*recoveryUIDFlight), members: make(map[*recoveryMember]struct{}),
		active: make(map[*recoveryExecution]struct{}), drained: make(chan struct{})}
	if bounded, ok := owners.(RecoveryCallBatchOwnersBounded); ok && bounded.SupportsBoundedRecoveryResults() {
		r.boundedOwners = bounded
		r.resultBudget = NewRecoveryResultBudget(RecoveryResultMaxRows, RecoveryResultMaxBytes)
		if shared, ok := owners.(interface{ RecoveryResultBudget() *RecoveryResultBudget }); ok {
			if budget := shared.RecoveryResultBudget(); budget != nil {
				r.resultBudget = budget
			}
		}
	}
	if slots, ok := owners.(*SlotRecovery); ok && directory == slots {
		slots.admission = r
		r.fullSlots = slots
	}
	return r
}

// AuthorityRecovery reconstructs requested UIDs with bounded owner queries.
// Bounded UID flights coalesce overlapping proofs without per-UID goroutines.
// Directory ownership fences every completion.
type AuthorityRecovery struct {
	// fullSlots enables page-sized physical turns while preserving UID admission.
	fullSlots *SlotRecovery
	directory RecoveryDirectory
	owners    RecoveryOwners
	// boundedOwners is fixed at construction only after all provider paths opt in.
	boundedOwners RecoveryCallBatchOwnersBounded
	resultBudget  *RecoveryResultBudget
	// resultCensus is fixed before admission; disabled operation never scans
	// decoded pages/results or selects the observed provider capability.
	resultCensus bool
	// mu protects the joint FIFO, identity and ownership budgets; never owner I/O.
	mu sync.Mutex
	// inFlight owns fenced UID clones until their provider and installation join.
	inFlight map[recoveryUIDKey]*recoveryUIDFlight
	// preparationKeys shares the existing key ceiling without fabricating UIDs.
	preparationKeys int
	// ownedUIDBytes covers UID clones and conservative caller/index metadata.
	ownedUIDBytes int
	// members charges waiting and active callers together, including canceled
	// creators whose actual provider still owns their work.
	members map[*recoveryMember]struct{}
	// queue is FIFO and contains only accepted, unfinished work.
	queue []*recoveryWork
	// active bounds actual batches independently of original-call result credits.
	active map[*recoveryExecution]struct{}
	// resultCalls counts original calls through provider completion and install.
	// Legacy ports cap this at 16; bounded ports separately charge actual results.
	resultCalls int
	// census stores fixed aggregate dispatch/result observations under mu.
	census RecoveryStats
	// dispatchPending gives ready admissions/completions one temporary dispatcher.
	dispatchPending bool
	// closed fences admission; drained closes only after callers and real work join.
	closed      bool
	drained     chan struct{}
	drainClosed bool
}

// NewAuthorityRecovery creates bounded UID proof admission for owner reconstruction.
func NewAuthorityRecovery(directory RecoveryDirectory, owners RecoveryOwners) *AuthorityRecovery {
	return NewAuthorityRecoveryWithOptions(directory, owners, RecoveryOptions{})
}

// RecoveryBatchOwners returns aligned proofs while sharing each owner read
// across every target in one bounded recipient page.
type RecoveryBatchOwners interface {
	RecoverRoutesByTargets(context.Context, []EndpointLookupGroup) []EndpointLookupResult
}

// Endpoints resolves a single target through the same bounded batch path.
func (r *AuthorityRecovery) Endpoints(ctx context.Context, target RouteTarget, uids []string) ([]Route, error) {
	result := r.EndpointsByTargets(ctx, []EndpointLookupGroup{{Target: target, UIDs: uids}})[0]
	return result.Routes, result.Err
}

// EndpointsByTargets packs at most 512 UIDs and 256 targets per owner round.
// Newly owned proofs share one bounded owner round; matching UIDs coalesce.
// Proven lookups stay outside recovery admission; failed groups remain aligned.
func (r *AuthorityRecovery) EndpointsByTargets(ctx context.Context, groups []EndpointLookupGroup) []EndpointLookupResult {
	results, _ := r.EndpointsByTargetsInto(ctx, groups, nil, nil)
	return results
}

// EndpointsByTargetsInto resolves aligned target groups while reusing
// caller-provided result and route backing buffers on steady-state proven lookups.
func (r *AuthorityRecovery) EndpointsByTargetsInto(
	ctx context.Context,
	groups []EndpointLookupGroup,
	dstResults []EndpointLookupResult,
	dstRoutes []Route,
) ([]EndpointLookupResult, []Route) {
	if len(groups) == 0 {
		return dstResults[:0], dstRoutes[:0]
	}
	// Common case: the entire lookup fits inside one bounded owner round
	// (<= 256 targets and <= 512 total UIDs), avoiding page/index buffers.
	if len(groups) <= 256 {
		totalUIDs := 0
		singlePage := true
		for _, group := range groups {
			totalUIDs += len(group.UIDs)
			if totalUIDs > authority.RecoveryBatchSize {
				singlePage = false
				break
			}
		}
		if singlePage {
			return r.recoverPageInto(ctx, groups, dstResults, dstRoutes)
		}
	}

	var results []EndpointLookupResult
	if cap(dstResults) >= len(groups) {
		results = dstResults[:len(groups)]
		clear(results)
	} else {
		results = make([]EndpointLookupResult, len(groups))
	}
	page := make([]EndpointLookupGroup, 0, min(len(groups), 256))
	indexes := make([]int, 0, cap(page))
	var pageResults []EndpointLookupResult
	routes := dstRoutes[:0]
	count := 0
	flush := func() {
		var got []EndpointLookupResult
		got, routes = r.recoverPageInto(ctx, page, pageResults[:0], routes)
		pageResults = got
		for j, result := range got {
			i := indexes[j]
			if results[i].Err != nil {
				continue
			}
			if result.Err != nil {
				results[i] = result
			} else if len(result.Routes) > 0 {
				if len(results[i].Routes) == 0 {
					results[i].Routes = result.Routes
				} else {
					results[i].Routes = append(results[i].Routes, result.Routes...)
				}
			}
		}
		page = page[:0]
		indexes = indexes[:0]
		count = 0
	}
	for i, group := range groups {
		for start := 0; start < len(group.UIDs) || start == 0; {
			if count == authority.RecoveryBatchSize || len(page) == 256 {
				flush()
			}
			end := min(start+authority.RecoveryBatchSize-count, len(group.UIDs))
			page = append(page, EndpointLookupGroup{Target: group.Target, UIDs: group.UIDs[start:end]})
			indexes = append(indexes, i)
			count += end - start
			if end == len(group.UIDs) {
				break
			}
			start = end
		}
	}
	if len(page) != 0 {
		flush()
	}
	return results, routes
}

// EndpointsByByteTargetsInto resolves aligned target groups with read-only
// byte-slice UIDs directly against proven builtin Directory or SlotRecovery
// state without allocating Go string arenas. Cold/unrecovered groups,
// multi-page requests, and custom RecoveryDirectory wrappers materialize
// independent string copies and delegate to EndpointsByTargetsInto.
func (r *AuthorityRecovery) EndpointsByByteTargetsInto(
	ctx context.Context,
	groups []EndpointLookupByteGroup,
	dstResults []EndpointLookupResult,
	dstRoutes []Route,
) ([]EndpointLookupResult, []Route) {
	if len(groups) == 0 {
		return dstResults[:0], dstRoutes[:0]
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var results []EndpointLookupResult
	if cap(dstResults) >= len(groups) {
		results = dstResults[:len(groups)]
		clear(results)
	} else {
		results = make([]EndpointLookupResult, len(groups))
	}
	if r == nil || r.directory == nil || r.owners == nil {
		for i := range results {
			results[i].Err = WrapActivationPhase(ActivationPhaseRecoveryAdmission, authority.ErrRouteNotReady)
		}
		return results, dstRoutes[:0]
	}

	singlePage := len(groups) <= 256
	if singlePage {
		totalUIDs := 0
		for _, group := range groups {
			totalUIDs += len(group.UIDs)
			if totalUIDs > authority.RecoveryBatchSize {
				singlePage = false
				break
			}
		}
	}
	builtin, isBuiltin := r.directory.(*authority.Directory)
	slotRec, isSlotRec := r.directory.(*SlotRecovery)
	if !singlePage || (!((isBuiltin && builtin != nil) || (isSlotRec && slotRec != nil))) {
		return r.EndpointsByTargetsInto(ctx, materializeByteLookupGroups(groups), results, dstRoutes)
	}

	routes := dstRoutes[:0]
	if err := ctx.Err(); err != nil {
		r.mu.Lock()
		closed := r.closed
		r.mu.Unlock()
		if closed {
			wrapped := WrapActivationPhase(ActivationPhaseRecoveryAdmission, authority.ErrRouteNotReady)
			for i := range results {
				results[i].Err = wrapped
			}
		} else {
			wrapped := WrapActivationPhase(ActivationPhaseRecoveryAdmission, err)
			for i := range results {
				results[i].Err = wrapped
			}
		}
		return results, routes
	}

	needsRecovery := false
	if isBuiltin && builtin != nil {
		results, routes = builtin.EndpointsByByteTargetsInto(groups, results, routes)
		for i := range results {
			if results[i].Err == nil {
				continue
			}
			if errors.Is(results[i].Err, authority.ErrRouteNotReady) {
				needsRecovery = true
				break
			}
			results[i].Err = WrapActivationPhase(ActivationPhaseRecoveryReadback, results[i].Err)
		}
	} else {
		for i, g := range groups {
			if err := ctx.Err(); err != nil {
				results[i].Err = WrapActivationPhase(ActivationPhaseRecoveryAdmission, err)
				continue
			}
			results[i].Routes, routes, results[i].Err = slotRec.EndpointsByUIDBytesInto(g.Target, g.UIDs, routes)
			if results[i].Err == nil {
				continue
			}
			if errors.Is(results[i].Err, authority.ErrRouteNotReady) {
				needsRecovery = true
				break
			}
			results[i].Err = WrapActivationPhase(ActivationPhaseRecoveryReadback, results[i].Err)
		}
	}
	if needsRecovery {
		return r.recoverPageInto(ctx, materializeByteLookupGroups(groups), results[:0], routes[:0])
	}
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		wrapped := WrapActivationPhase(ActivationPhaseRecoveryAdmission, authority.ErrRouteNotReady)
		for i := range results {
			results[i] = EndpointLookupResult{Err: wrapped}
		}
		return results, routes[:0]
	}
	return results, routes
}

func materializeByteLookupGroups(groups []EndpointLookupByteGroup) []EndpointLookupGroup {
	totalUIDs := 0
	totalBytes := 0
	for _, g := range groups {
		totalUIDs += len(g.UIDs)
		for _, u := range g.UIDs {
			totalBytes += len(u)
		}
	}
	out := make([]EndpointLookupGroup, len(groups))
	var uidBuf []string
	var arena string
	if totalUIDs > 0 {
		uidBuf = make([]string, totalUIDs)
		if totalBytes > 0 {
			raw := make([]byte, 0, totalBytes)
			for _, g := range groups {
				for _, u := range g.UIDs {
					raw = append(raw, u...)
				}
			}
			arena = string(raw)
		}
	}
	uidPos := 0
	bytePos := 0
	for i, g := range groups {
		n := len(g.UIDs)
		if n == 0 {
			out[i] = EndpointLookupGroup{Target: g.Target}
			continue
		}
		start := uidPos
		for _, u := range g.UIDs {
			if len(u) == 0 {
				uidBuf[uidPos] = ""
			} else {
				uidBuf[uidPos] = arena[bytePos : bytePos+len(u)]
				bytePos += len(u)
			}
			uidPos++
		}
		out[i] = EndpointLookupGroup{Target: g.Target, UIDs: uidBuf[start:uidPos:uidPos]}
	}
	return out
}
