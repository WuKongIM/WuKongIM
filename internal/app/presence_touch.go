package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/runtime/online"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/WuKongIM/WuKongIM/pkg/cluster"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

// presenceTouchLocalRegistry drains owner-local routes with pending activity updates.
type presenceTouchLocalRegistry interface {
	DrainTouched(limit int) []online.OwnerRoute
	RequeueTouched([]online.OwnerRoute)
}

// presenceOwnerLocalRegistry exposes owner-local sessions for conflict actions.
type presenceOwnerLocalRegistry interface {
	LocalSession(sessionID uint64) (online.LocalSession, bool)
	MarkClosingAndUnregister(sessionID uint64) (online.OwnerRoute, bool)
}

// presenceTouchAuthority routes batched activity refreshes to UID authorities.
type presenceTouchAuthority interface {
	ResolveRouteTargets(context.Context, []string) []presence.RouteTargetResult
	TouchRoutesTo(context.Context, presence.RouteTarget, []presence.Route) error
}

type presenceTouchAuthorityInto interface {
	ResolveRouteTargetsInto(context.Context, []string, []presence.RouteTargetResult) []presence.RouteTargetResult
}

const maxPresenceTouchFlushScratchCap = 2048

// presenceTouchDirectory owns local authority state and TTL expiry.
type presenceTouchDirectory interface {
	BecomeAuthority(presence.RouteTarget)
	LoseAuthority(uint16)
	ExpireRoutesDetailed(time.Time, time.Duration) authoritypresence.ExpireResult
}

// presenceTouchObserver receives bounded expiry and owner touch-flush observations.
type presenceTouchObserver interface {
	ObservePresenceExpiry(authoritypresence.ExpireResult, time.Duration)
	ObservePresenceTouchFlush(presenceTouchFlushObservation)
}

const (
	presenceTouchResultSuccess     = "success"
	presenceTouchResultPartial     = "partial"
	presenceTouchResultCanceled    = "canceled"
	presenceTouchResultEmpty       = "empty"
	presenceTouchResultUnavailable = "unavailable"
)

// presenceTouchFlushObservation summarizes one bounded owner touch flush.
type presenceTouchFlushObservation struct {
	// Result is one fixed, low-cardinality flush outcome.
	Result string
	// Duration measures touch work separately from the expiry pass.
	Duration time.Duration
	// Drained counts owner-local routes removed from the dirty queue.
	Drained int
	// Resolved counts drained routes with a successfully resolved target.
	Resolved int
	// Sent counts routes in successful authority touch RPCs.
	Sent int
	// Requeued counts unresolved, failed, or canceled-unsent routes restored dirty.
	Requeued int
	// Chunks counts non-empty bounded drains.
	Chunks int
	// TargetGroups counts resolved fenced-target groups built for dispatch.
	TargetGroups int
	// BudgetReached reports whether drained work reached the per-flush route cap.
	BudgetReached bool
}

type presenceTouchWorkerOptions struct {
	// NodeID identifies the local node so authority events can update only local state.
	NodeID uint64
	// Events provides an already-created route authority stream for tests.
	Events <-chan cluster.RouteAuthorityEvent
	// Watch creates the route authority stream during Start.
	Watch func() <-chan cluster.RouteAuthorityEvent
	// Initial returns visible authorities to seed local state after startup.
	Initial func() []cluster.RouteAuthority
	// InitialInto populates visible authorities into dst[:0] so periodic
	// tick reconciliations reuse a caller-owned buffer without allocating.
	InitialInto func(dst []cluster.RouteAuthority) []cluster.RouteAuthority
	// Local stores owner-local active sessions with pending touch updates.
	Local presenceTouchLocalRegistry
	// Authority sends grouped touches to the observed authority target.
	Authority presenceTouchAuthority
	// Directory installs or clears local authority state and expires stale routes.
	Directory presenceTouchDirectory
	// Observer receives bounded expiry and touch-flush work summaries.
	Observer presenceTouchObserver
	// FlushInterval controls periodic dirty route flushes.
	FlushInterval time.Duration
	// BatchSize bounds routes drained in one chunk.
	BatchSize int
	// MaxRoutesPerFlush bounds routes drained across all chunks in one flush.
	MaxRoutesPerFlush int
	// RouteTTL bounds authority-side route liveness since the latest touch.
	RouteTTL time.Duration
	// Logger records background touch failures that are retried by requeueing.
	Logger wklog.Logger
}

// presenceTouchWorker watches authority changes and periodically flushes owner touches.
type presenceTouchWorker struct {
	opts presenceTouchWorkerOptions

	mu     sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
	latest map[uint16]presence.RouteTarget

	// Serial flushOnce scratch buffers owned exclusively by the worker goroutine,
	// cleared immediately after each chunk so no UID/route strings stay pinned.
	flushUIDs           []string
	flushResolveResults []presence.RouteTargetResult
	flushRouteBacking   []presence.Route
	flushOwnerBacking   []online.OwnerRoute
}

func presenceTouchPow2Cap(want int) int {
	if want <= 0 {
		return 0
	}
	if want > maxPresenceTouchFlushScratchCap {
		return want
	}
	n := 32
	for n < want {
		n *= 2
	}
	if n > maxPresenceTouchFlushScratchCap {
		return maxPresenceTouchFlushScratchCap
	}
	return n
}

func (w *presenceTouchWorker) clearFlushScratch() {
	if cap(w.flushUIDs) > maxPresenceTouchFlushScratchCap {
		w.flushUIDs = nil
	} else {
		clear(w.flushUIDs[:cap(w.flushUIDs)])
		w.flushUIDs = w.flushUIDs[:0]
	}
	if cap(w.flushResolveResults) > maxPresenceTouchFlushScratchCap {
		w.flushResolveResults = nil
	} else {
		clear(w.flushResolveResults[:cap(w.flushResolveResults)])
		w.flushResolveResults = w.flushResolveResults[:0]
	}
	if cap(w.flushRouteBacking) > maxPresenceTouchFlushScratchCap {
		w.flushRouteBacking = nil
	} else {
		clear(w.flushRouteBacking[:cap(w.flushRouteBacking)])
		w.flushRouteBacking = w.flushRouteBacking[:0]
	}
	if cap(w.flushOwnerBacking) > maxPresenceTouchFlushScratchCap {
		w.flushOwnerBacking = nil
	} else {
		clear(w.flushOwnerBacking[:cap(w.flushOwnerBacking)])
		w.flushOwnerBacking = w.flushOwnerBacking[:0]
	}
}

func newPresenceTouchWorker(opts presenceTouchWorkerOptions) *presenceTouchWorker {
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = time.Second
	}
	if opts.BatchSize <= 0 {
		opts.BatchSize = 512
	}
	if opts.MaxRoutesPerFlush <= 0 {
		opts.MaxRoutesPerFlush = 65536
	}
	if opts.Logger == nil {
		opts.Logger = wklog.NewNop()
	}
	return &presenceTouchWorker{
		opts:   opts,
		latest: make(map[uint16]presence.RouteTarget),
	}
}

// Start begins authority watching and periodic touch flushing.
func (w *presenceTouchWorker) Start(ctx context.Context) error {
	if w == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	w.mu.Lock()
	if w.cancel != nil {
		w.mu.Unlock()
		return nil
	}
	events := w.opts.Events
	if events == nil && w.opts.Watch != nil {
		events = w.opts.Watch()
	}
	runCtx, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.wg.Add(2)
	w.mu.Unlock()

	goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskAppPresenceTouch, func() { w.watch(runCtx, events) })
	goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskAppPresenceTouch, func() { w.tick(runCtx) })
	w.reconcileAuthorities()
	return nil
}

// Stop cancels authority watching and touch flushing.
func (w *presenceTouchWorker) Stop(context.Context) error {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	cancel := w.cancel
	w.cancel = nil
	w.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	w.wg.Wait()
	return nil
}

func (w *presenceTouchWorker) watch(ctx context.Context, events <-chan cluster.RouteAuthorityEvent) {
	defer w.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case event, ok := <-events:
			if !ok {
				if ctx.Err() == nil {
					w.logger().Warn("presence authority watch closed",
						wklog.Event("internal.app.presence_authority_watch_closed"),
					)
				}
				return
			}
			for _, authority := range event.Authorities {
				w.handleAuthority(authority)
			}
		}
	}
}

func (w *presenceTouchWorker) tick(ctx context.Context) {
	defer w.wg.Done()
	ticker := time.NewTicker(w.opts.FlushInterval)
	defer ticker.Stop()
	var reconcileBuf []cluster.RouteAuthority
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			reconcileBuf = w.reconcileAuthoritiesInto(reconcileBuf)
			w.flushOnce(ctx, now)
		}
	}
}

func (w *presenceTouchWorker) initialAuthoritiesInto(dst []cluster.RouteAuthority) []cluster.RouteAuthority {
	if w.opts.InitialInto != nil {
		return w.opts.InitialInto(dst)
	}
	if w.opts.Initial == nil {
		return nil
	}
	return w.opts.Initial()
}

func (w *presenceTouchWorker) reconcileAuthorities() {
	_ = w.reconcileAuthoritiesInto(nil)
}

func (w *presenceTouchWorker) reconcileAuthoritiesInto(dst []cluster.RouteAuthority) []cluster.RouteAuthority {
	authorities := w.initialAuthoritiesInto(dst)
	for _, authority := range authorities {
		w.handleAuthority(authority)
	}
	return authorities
}

func (w *presenceTouchWorker) handleAuthority(authority cluster.RouteAuthority) {
	if w.opts.Directory == nil {
		return
	}
	target := presence.RouteTarget{
		HashSlot:       authority.HashSlot,
		SlotID:         authority.SlotID,
		LeaderNodeID:   authority.LeaderNodeID,
		LeaderTerm:     authority.LeaderTerm,
		ConfigEpoch:    authority.ConfigEpoch,
		RouteRevision:  authority.RouteRevision,
		AuthorityEpoch: authority.AuthorityEpoch,
	}
	if !w.acceptAuthority(target) {
		return
	}
	if authority.LeaderNodeID == 0 {
		w.opts.Directory.LoseAuthority(authority.HashSlot)
		return
	}
	if authority.LeaderNodeID == w.opts.NodeID {
		w.opts.Directory.BecomeAuthority(target)
		return
	}
	w.opts.Directory.LoseAuthority(authority.HashSlot)
}

func (w *presenceTouchWorker) acceptAuthority(target presence.RouteTarget) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.latest == nil {
		w.latest = make(map[uint16]presence.RouteTarget)
	}
	current, ok := w.latest[target.HashSlot]
	if ok && !authorityTargetNewer(target, current) {
		return false
	}
	w.latest[target.HashSlot] = target
	return true
}

func authorityTargetNewer(next, current presence.RouteTarget) bool {
	if next.RouteRevision != current.RouteRevision {
		return next.RouteRevision > current.RouteRevision
	}
	if next.ConfigEpoch != current.ConfigEpoch {
		return next.ConfigEpoch > current.ConfigEpoch
	}
	if next.LeaderTerm != current.LeaderTerm {
		return next.LeaderTerm > current.LeaderTerm
	}
	return next.AuthorityEpoch > current.AuthorityEpoch
}

func (w *presenceTouchWorker) flushOnce(ctx context.Context, now time.Time) {
	if w == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	started := time.Now()
	observation := presenceTouchFlushObservation{Result: presenceTouchResultSuccess}
	hadFailures := false
	var requeue []online.OwnerRoute
	defer func() {
		if len(requeue) > 0 && w.opts.Local != nil {
			w.opts.Local.RequeueTouched(requeue)
		}
		observation.Duration = time.Since(started)
		observation.Requeued = len(requeue)
		observation.BudgetReached = observation.Drained == w.opts.MaxRoutesPerFlush
		if ctx.Err() != nil {
			observation.Result = presenceTouchResultCanceled
		} else if observation.Requeued > 0 || hadFailures {
			observation.Result = presenceTouchResultPartial
		}
		if w.opts.Observer != nil {
			w.opts.Observer.ObservePresenceTouchFlush(observation)
		}
	}()
	if err := ctx.Err(); err != nil {
		return
	}
	if w.opts.Directory != nil && w.opts.RouteTTL > 0 {
		expiryStarted := time.Now()
		result := w.opts.Directory.ExpireRoutesDetailed(now, w.opts.RouteTTL)
		if w.opts.Observer != nil {
			w.opts.Observer.ObservePresenceExpiry(result, time.Since(expiryStarted))
		}
		started = time.Now()
	}
	if w.opts.Local == nil || w.opts.Authority == nil {
		observation.Result = presenceTouchResultUnavailable
		return
	}
	remaining := w.opts.MaxRoutesPerFlush
	defer w.clearFlushScratch()
	authorityInto, hasAuthorityInto := w.opts.Authority.(presenceTouchAuthorityInto)

	for remaining > 0 {
		if ctx.Err() != nil {
			return
		}
		request := min(w.opts.BatchSize, remaining)
		touched := w.opts.Local.DrainTouched(request)
		if len(touched) == 0 {
			if observation.Drained == 0 {
				observation.Result = presenceTouchResultEmpty
			}
			return
		}
		observation.Chunks++
		observation.Drained += len(touched)
		remaining -= len(touched)
		if ctx.Err() != nil {
			requeue = append(requeue, touched...)
			return
		}

		var uidIdxStack [512]int
		var uidIdx []int
		if len(touched) <= len(uidIdxStack) {
			uidIdx = uidIdxStack[:len(touched)]
		} else {
			uidIdx = make([]int, len(touched))
		}
		uids := uniqueOwnerRouteUIDsInto(touched, uidIdx, w.flushUIDs[:0])
		w.flushUIDs = uids
		var results []presence.RouteTargetResult
		if hasAuthorityInto {
			if cap(w.flushResolveResults) < len(uids) {
				w.flushResolveResults = make([]presence.RouteTargetResult, 0, presenceTouchPow2Cap(len(uids)))
			}
			results = authorityInto.ResolveRouteTargetsInto(ctx, uids, w.flushResolveResults[:0])
			w.flushResolveResults = results
		} else {
			results = w.opts.Authority.ResolveRouteTargets(ctx, uids)
		}
		if ctx.Err() != nil {
			requeue = append(requeue, touched...)
			return
		}

		failedUIDCount := 0
		resolveErrorClass := ""
		for i := range uids {
			var err error
			if i >= len(results) {
				err = fmt.Errorf("presence touch route target result missing at index %d", i)
			} else {
				err = results[i].Err
			}
			if err != nil {
				failedUIDCount++
				resolveErrorClass = mergePresenceTouchResolveErrorClass(resolveErrorClass, presenceTouchResolveErrorClass(err))
			}
		}

		var groupsStack [256]presenceTouchRouteGroup
		groups := groupsStack[:0]
		// slotToGroup maps standard hash slots (< 256) to groupIndex+1 in O(1);
		// distinct targets sharing a hash slot or overflow slots fall back lazily.
		var slotToGroup [256]int32
		var overflowGroups map[presence.RouteTarget]int
		var routeGroupStack [512]int
		var routeGroupIdx []int
		if len(touched) <= len(routeGroupStack) {
			routeGroupIdx = routeGroupStack[:len(touched)]
		} else {
			routeGroupIdx = make([]int, len(touched))
		}
		failedRoutes := 0
		for k, conn := range touched {
			ri := uidIdx[k]
			if ri >= len(results) || results[ri].Err != nil {
				routeGroupIdx[k] = -1
				requeue = append(requeue, conn)
				failedRoutes++
				continue
			}
			target := results[ri].Target
			groupIdx := -1
			if target.HashSlot < uint16(len(slotToGroup)) {
				if encoded := slotToGroup[target.HashSlot]; encoded > 0 {
					candidate := int(encoded - 1)
					if groups[candidate].target == target {
						groupIdx = candidate
					} else if overflowGroups != nil {
						if existing, ok := overflowGroups[target]; ok {
							groupIdx = existing
						}
					}
				}
			} else if overflowGroups != nil {
				if existing, ok := overflowGroups[target]; ok {
					groupIdx = existing
				}
			}
			if groupIdx < 0 {
				groupIdx = len(groups)
				groups = append(groups, presenceTouchRouteGroup{target: target})
				if target.HashSlot < uint16(len(slotToGroup)) && slotToGroup[target.HashSlot] == 0 {
					slotToGroup[target.HashSlot] = int32(groupIdx + 1)
				} else {
					if overflowGroups == nil {
						overflowGroups = make(map[presence.RouteTarget]int, 4)
					}
					overflowGroups[target] = groupIdx
				}
			}
			groups[groupIdx].count++
			routeGroupIdx[k] = groupIdx
		}

		resolvedRoutes := len(touched) - failedRoutes
		if resolvedRoutes > 0 {
			if cap(w.flushRouteBacking) < resolvedRoutes {
				w.flushRouteBacking = make([]presence.Route, resolvedRoutes, presenceTouchPow2Cap(resolvedRoutes))
			} else {
				w.flushRouteBacking = w.flushRouteBacking[:resolvedRoutes]
			}
			if cap(w.flushOwnerBacking) < resolvedRoutes {
				w.flushOwnerBacking = make([]online.OwnerRoute, resolvedRoutes, presenceTouchPow2Cap(resolvedRoutes))
			} else {
				w.flushOwnerBacking = w.flushOwnerBacking[:resolvedRoutes]
			}
			routeBacking := w.flushRouteBacking
			ownerBacking := w.flushOwnerBacking
			offset := 0
			for i := range groups {
				end := offset + groups[i].count
				groups[i].routes = routeBacking[offset:offset:end]
				groups[i].ownerRoutes = ownerBacking[offset:offset:end]
				offset = end
			}
			for k, conn := range touched {
				groupIdx := routeGroupIdx[k]
				if groupIdx < 0 {
					continue
				}
				groups[groupIdx].ownerRoutes = append(groups[groupIdx].ownerRoutes, conn)
				groups[groupIdx].routes = append(groups[groupIdx].routes, routeFromOwnerRoute(conn))
			}
		}

		observation.Resolved += resolvedRoutes
		observation.TargetGroups += len(groups)
		if failedUIDCount > 0 {
			hadFailures = true
			w.logger().Warn("presence touch route target resolve failed",
				wklog.Event("internal.app.presence_touch_resolve_failed"),
				wklog.String("errorClass", resolveErrorClass),
				wklog.Int("failedUIDs", failedUIDCount),
				wklog.Int("failedRoutes", failedRoutes),
				wklog.Int("chunkRoutes", len(touched)),
			)
		}

		for i, group := range groups {
			if ctx.Err() != nil {
				for _, unsent := range groups[i:] {
					requeue = append(requeue, unsent.ownerRoutes...)
				}
				return
			}
			if err := w.opts.Authority.TouchRoutesTo(ctx, group.target, group.routes); err != nil {
				hadFailures = true
				requeueGroup := shouldRequeuePresenceTouchError(err)
				if requeueGroup {
					requeue = append(requeue, group.ownerRoutes...)
				}
				w.logger().Warn("presence touch flush failed",
					wklog.Event("internal.app.presence_touch_failed"),
					wklog.Int("hashSlot", int(group.target.HashSlot)),
					wklog.Uint64("slotID", uint64(group.target.SlotID)),
					wklog.LeaderNodeID(group.target.LeaderNodeID),
					wklog.Uint64("routeRevision", group.target.RouteRevision),
					wklog.Uint64("authorityEpoch", group.target.AuthorityEpoch),
					wklog.Int("routes", len(group.routes)),
					wklog.Bool("requeued", requeueGroup),
					wklog.Error(err),
				)
			} else {
				observation.Sent += len(group.routes)
			}
		}
		w.clearFlushScratch()
		if len(touched) < request {
			return
		}
	}
}

func (w *presenceTouchWorker) logger() wklog.Logger {
	if w == nil || w.opts.Logger == nil {
		return wklog.NewNop()
	}
	return w.opts.Logger
}

type presenceTouchRouteGroup struct {
	target      presence.RouteTarget
	routes      []presence.Route
	ownerRoutes []online.OwnerRoute
	count       int
}

func uniqueOwnerRouteUIDsInto(routes []online.OwnerRoute, uidIdx []int, dst []string) []string {
	seen := make(map[string]int, len(routes))
	var uids []string
	if cap(dst) >= len(routes) {
		uids = dst[:0]
	} else {
		uids = make([]string, 0, presenceTouchPow2Cap(len(routes)))
	}
	for i, route := range routes {
		if idx, ok := seen[route.UID]; ok {
			uidIdx[i] = idx
			continue
		}
		idx := len(uids)
		seen[route.UID] = idx
		uidIdx[i] = idx
		uids = append(uids, route.UID)
	}
	return uids
}

func presenceTouchResolveErrorClass(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, authoritypresence.ErrRouteNotReady), errors.Is(err, cluster.ErrRouteNotReady), errors.Is(err, cluster.ErrNoSlotLeader):
		return "route_not_ready"
	case errors.Is(err, authoritypresence.ErrNotLeader), errors.Is(err, cluster.ErrNotLeader):
		return "not_leader"
	default:
		return "other"
	}
}

func mergePresenceTouchResolveErrorClass(current, next string) string {
	if current == "" || current == next {
		return next
	}
	return "mixed"
}

// shouldRequeuePresenceTouchError distinguishes transient routing/transport
// failures from terminal generation or owner-vector mismatches. Requeueing a
// closed/superseded generation or mismatched route spins the dirty queue on
// every flush tick; online.Registry retains LastActivityUnix for the next
// generation rebuild or client heartbeat.
func shouldRequeuePresenceTouchError(err error) bool {
	if err == nil {
		return false
	}
	return !errors.Is(err, authoritypresence.ErrStaleGeneration) &&
		!errors.Is(err, authoritypresence.ErrSlotIncomplete) &&
		!errors.Is(err, authoritypresence.ErrStaleRoute)
}

func routeFromOwnerRoute(conn online.OwnerRoute) presence.Route {
	return presence.Route{
		UID:           conn.UID,
		OwnerNodeID:   conn.OwnerNodeID,
		OwnerBootID:   conn.OwnerBootID,
		OwnerSeq:      conn.OwnerSeq,
		SessionID:     conn.SessionID,
		DeviceID:      conn.DeviceID,
		DeviceFlag:    conn.DeviceFlag,
		DeviceLevel:   conn.DeviceLevel,
		Listener:      conn.Listener,
		ConnectedUnix: conn.ConnectedUnix,
		LastSeenUnix:  conn.LastActivityUnix,
	}
}

func ownerRouteFromRoute(route presence.Route) online.OwnerRoute {
	return online.OwnerRoute{
		UID:              route.UID,
		OwnerNodeID:      route.OwnerNodeID,
		OwnerBootID:      route.OwnerBootID,
		OwnerSeq:         route.OwnerSeq,
		SessionID:        route.SessionID,
		DeviceID:         route.DeviceID,
		DeviceFlag:       route.DeviceFlag,
		DeviceLevel:      route.DeviceLevel,
		Listener:         route.Listener,
		ConnectedUnix:    route.ConnectedUnix,
		LastActivityUnix: route.LastSeenUnix,
	}
}
