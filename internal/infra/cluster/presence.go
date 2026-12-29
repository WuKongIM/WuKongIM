package cluster

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	accessnode "github.com/WuKongIM/WuKongIM/internal/access/node"
	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	"github.com/WuKongIM/WuKongIM/pkg/cluster"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

// PresenceNode is the cluster surface required by the presence authority adapter.
type PresenceNode interface {
	NodeID() uint64
	RouteKey(string) (cluster.Route, error)
	RouteKeysPartial([]string) ([]cluster.RouteKeyResult, error)
	RouteHashSlot(uint16) (cluster.Route, error)
	CallRPC(context.Context, uint64, uint8, []byte) ([]byte, error)
	RegisterRPC(uint8, cluster.NodeRPCHandler)
	WatchRouteAuthorities() <-chan cluster.RouteAuthorityEvent
}

// PresenceAuthorityClient routes UID authority operations to the current slot leader.
type PresenceAuthorityClient struct {
	// node resolves UID routes and carries remote node RPC calls.
	node PresenceNode
	// local handles authority calls when this node is the current leader.
	local accessnode.PresenceAuthority
	// fullGeneration is fixed before serving; localGeneration preserves final activation receipts.
	fullGeneration  bool
	localGeneration accessnode.PresenceGenerationAuthority
	// localOwner handles conflict actions owned by this node.
	localOwner accessnode.PresenceOwner
	// remote adapts authority calls to access/node RPC for non-local leaders.
	remote *accessnode.Client

	mu      sync.Mutex
	pending map[presence.PendingRouteToken]pendingRouteRef

	routeRetryBackoff time.Duration
	routeRetrySleep   func(context.Context, time.Duration) error
	endpointObserver  PresenceEndpointLookupObserver

	// Bounded warm worker pool for multi-remote-leader presence fan-out,
	// avoiding per-SEND goroutine/pprof-label allocations while expiring idle
	// workers cleanly after presenceBucketWorkerIdleTTL or Close().
	bucketPoolMu       sync.Mutex
	bucketPoolClosed   bool
	bucketStopCh       chan struct{}
	bucketTaskCh       chan presenceBucketTask
	bucketWorkerActive atomic.Int32
	bucketWorkerSpawns atomic.Int64
	bucketWorkerWG     sync.WaitGroup

	// Per-peer adaptive remote micro-coalescing state.
	remotePeersMu            sync.Mutex
	remotePeers              map[uint64]*presenceRemotePeerCoalescer
	remoteBatchCtxFree       []*presenceRemoteBatchContext
	remoteCoalesceClosed     bool
	remoteCoalesceWindow     time.Duration
	remoteCoalesceMaxGroups  int
	remoteCoalesceMaxUIDs    int
	remoteCoalesceMaxWaiters int

	// Bounded GC-surviving freelist for multi-leader endpoint lookup scratch.
	leaderScratchMu   sync.Mutex
	leaderScratchFree []*presenceLeaderBatchScratch

	// Bounded best-effort async unregister queue and warm self-expiring worker
	// pool so mass session disconnects never block gateway actor shards, idle
	// monitors, or server shutdown on remote RPCs or stale-generation retries.
	unregisterMu         sync.Mutex
	unregisterClosed     bool
	unregisterQueue      chan presenceUnregisterTask
	unregisterCtx        context.Context
	unregisterCancel     context.CancelFunc
	unregisterWorkers    int
	unregisterWG         sync.WaitGroup
	unregisterQueueSize  int
	unregisterMaxWorkers int
	unregisterWorkerIdle time.Duration
	unregisterDropped    atomic.Int64
}

const (
	defaultPresenceUnregisterTimeout         = 3 * time.Second
	defaultPresenceAsyncUnregisterTimeout    = time.Second
	defaultPresenceAsyncUnregisterAttempts   = 3
	defaultPresenceUnregisterQueueSize       = 65536
	maxPresenceUnregisterWorkers             = 32
	presenceUnregisterWorkerIdleTTL          = 2 * time.Second
	defaultPresenceRouteRetryAttempts        = 100
	defaultPresenceRouteRetryBackoff         = 5 * time.Millisecond
	defaultPresenceEndpointRetryAttempts     = 50
	defaultPresenceEndpointRetryMaxBackoff   = 100 * time.Millisecond
	defaultPresenceEndpointLeaderConcurrency = 4
	maxPresenceBucketPoolWorkers             = 64
	presenceBucketWorkerIdleTTL              = 2 * time.Second
)

type presenceUnregisterTask struct {
	identity presence.RouteIdentity
	ownerSeq uint64
}

type presenceBucketTask struct {
	ctx         context.Context
	scratch     *presenceLeaderBatchScratch
	remoteIdxs  *[defaultPresenceEndpointLeaderConcurrency]int
	remoteSlice []int
	remoteCount int
	singleIdx   int
	staleRetry  bool
	remoteBatch *presenceRemoteCoalesceBatch
}

var errPresenceEndpointLookupPanic = errors.New("internal/infra/cluster: presence endpoint lookup panicked")

const (
	// PresenceEndpointLookupPathLocalBulk identifies one local target-group batch call.
	PresenceEndpointLookupPathLocalBulk = "local_bulk"
	// PresenceEndpointLookupPathRemoteBulk identifies one remote leader envelope call.
	PresenceEndpointLookupPathRemoteBulk = "remote_bulk"
	// PresenceEndpointLookupPathLegacyFallback identifies local authorities without the target-group batch contract.
	PresenceEndpointLookupPathLegacyFallback = "legacy_fallback"

	// PresenceEndpointLookupOutcomeOK reports that every target group succeeded.
	PresenceEndpointLookupOutcomeOK = "ok"
	// PresenceEndpointLookupOutcomePartial reports mixed successful and failed target groups.
	PresenceEndpointLookupOutcomePartial = "partial"
	// PresenceEndpointLookupOutcomeRouteNotReady reports only route-not-ready failures.
	PresenceEndpointLookupOutcomeRouteNotReady = "route_not_ready"
	// PresenceEndpointLookupOutcomeStaleRoute reports only stale-route failures.
	PresenceEndpointLookupOutcomeStaleRoute = "stale_route"
	// PresenceEndpointLookupOutcomeNotLeader reports only not-leader failures.
	PresenceEndpointLookupOutcomeNotLeader = "not_leader"
	// PresenceEndpointLookupOutcomeCanceled reports only canceled failures.
	PresenceEndpointLookupOutcomeCanceled = "canceled"
	// PresenceEndpointLookupOutcomeDeadline reports only deadline failures.
	PresenceEndpointLookupOutcomeDeadline = "deadline"
	// PresenceEndpointLookupOutcomePanic reports a recovered leader execution panic.
	PresenceEndpointLookupOutcomePanic = "panic"
	// PresenceEndpointLookupOutcomeError reports an unclassified or mixed all-error result.
	PresenceEndpointLookupOutcomeError = "error"
)

// PresenceEndpointLookupObservation describes one exact-target leader execution stage.
type PresenceEndpointLookupObservation struct {
	// Path is local_bulk, remote_bulk, or legacy_fallback; it is empty only when
	// selecting the path itself panicked and the stage was contained.
	Path string
	// Outcome is a bounded aggregate result for the leader batch.
	Outcome string
	// StaleRetry reports whether this stage followed a stale target refresh.
	StaleRetry bool
	// Items is the number of non-empty UIDs handled by the stage.
	Items int
	// Groups is the number of exact target groups handled by the stage.
	Groups int
	// Duration is the complete leader execution latency.
	Duration time.Duration
}

// PresenceEndpointLookupObserver receives one aggregate event per leader execution stage.
type PresenceEndpointLookupObserver interface {
	ObservePresenceEndpointLookup(PresenceEndpointLookupObservation)
}

type pendingRouteRef struct {
	uid      string
	rawToken string
	claim    *presence.GenerationClaim
	route    presence.Route
}

// NewPresenceAuthorityClient creates an internal presence authority client.
func NewPresenceAuthorityClient(node PresenceNode, local accessnode.PresenceAuthority) *PresenceAuthorityClient {
	return &PresenceAuthorityClient{
		node:    node,
		local:   local,
		remote:  accessnode.NewClient(node),
		pending: make(map[presence.PendingRouteToken]pendingRouteRef),

		routeRetryBackoff: defaultPresenceRouteRetryBackoff,
	}
}

// SetLocalOwner installs the owner-local action handler used for route conflicts.
func (c *PresenceAuthorityClient) SetLocalOwner(owner accessnode.PresenceOwner) {
	if c == nil {
		return
	}
	c.localOwner = owner
}

// SetEndpointLookupObserver installs the aggregate exact-target lookup observer.
// It must be called before concurrent endpoint lookups begin.
func (c *PresenceAuthorityClient) SetEndpointLookupObserver(observer PresenceEndpointLookupObserver) {
	if c == nil {
		return
	}
	c.endpointObserver = observer
}

type presenceAuthoritySingleRouter interface {
	RouteAuthority(string) (cluster.RouteAuthority, error)
}

// ResolveRouteTarget returns the current authority target for uid.
func (c *PresenceAuthorityClient) ResolveRouteTarget(uid string) (presence.RouteTarget, error) {
	if c == nil || c.node == nil {
		return presence.RouteTarget{}, authoritypresence.ErrRouteNotReady
	}
	if ar, ok := c.node.(presenceAuthoritySingleRouter); ok {
		auth, err := ar.RouteAuthority(uid)
		if err != nil {
			return presence.RouteTarget{}, mapPresenceRouteError(err)
		}
		if auth.LeaderNodeID == 0 {
			return presence.RouteTarget{}, fmt.Errorf("%w: route leader is unknown", authoritypresence.ErrRouteNotReady)
		}
		return routeTargetFromClusterAuthority(auth), nil
	}
	route, err := c.node.RouteKey(uid)
	if err != nil {
		return presence.RouteTarget{}, mapPresenceRouteError(err)
	}
	if route.Leader == 0 {
		return presence.RouteTarget{}, fmt.Errorf("%w: route leader is unknown", authoritypresence.ErrRouteNotReady)
	}
	return routeTargetFromClusterRoute(route), nil
}

type presenceAuthorityBatchRouterInto interface {
	RouteAuthoritiesPartialInto([]string, []cluster.RouteAuthorityResult) ([]cluster.RouteAuthorityResult, error)
}

const (
	presenceRouteAuthFreelistSlots = 16
	maxPooledPresenceRouteAuthCap  = 1024
)

var presenceRouteAuthFreelist struct {
	mu    sync.Mutex
	items [presenceRouteAuthFreelistSlots]*[]cluster.RouteAuthorityResult
	count int
}

func acquirePresenceRouteAuthBuf(n int) *[]cluster.RouteAuthorityResult {
	presenceRouteAuthFreelist.mu.Lock()
	if presenceRouteAuthFreelist.count > 0 {
		presenceRouteAuthFreelist.count--
		p := presenceRouteAuthFreelist.items[presenceRouteAuthFreelist.count]
		presenceRouteAuthFreelist.items[presenceRouteAuthFreelist.count] = nil
		presenceRouteAuthFreelist.mu.Unlock()
		return p
	}
	presenceRouteAuthFreelist.mu.Unlock()
	buf := make([]cluster.RouteAuthorityResult, 0, n)
	return &buf
}

func releasePresenceRouteAuthBuf(p *[]cluster.RouteAuthorityResult) {
	if p == nil {
		return
	}
	s := *p
	clear(s)
	if cap(s) > maxPooledPresenceRouteAuthCap {
		return
	}
	*p = s[:0]
	presenceRouteAuthFreelist.mu.Lock()
	if presenceRouteAuthFreelist.count < presenceRouteAuthFreelistSlots {
		presenceRouteAuthFreelist.items[presenceRouteAuthFreelist.count] = p
		presenceRouteAuthFreelist.count++
	}
	presenceRouteAuthFreelist.mu.Unlock()
}

// ResolveRouteTargets returns one aligned authority target result per input UID.
func (c *PresenceAuthorityClient) ResolveRouteTargets(ctx context.Context, uids []string) []presence.RouteTargetResult {
	return c.ResolveRouteTargetsInto(ctx, uids, nil)
}

// ResolveRouteTargetsInto returns one aligned authority target result per input
// UID, reusing dst capacity when large enough.
func (c *PresenceAuthorityClient) ResolveRouteTargetsInto(ctx context.Context, uids []string, dst []presence.RouteTargetResult) []presence.RouteTargetResult {
	var results []presence.RouteTargetResult
	if cap(dst) >= len(uids) {
		results = dst[:len(uids)]
		clear(results)
	} else {
		results = make([]presence.RouteTargetResult, len(uids))
	}
	if len(uids) == 0 {
		return results
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return fillPresenceRouteTargetErrors(results, err)
	}
	if c == nil || c.node == nil {
		return fillPresenceRouteTargetErrors(results, authoritypresence.ErrRouteNotReady)
	}

	if ar, ok := c.node.(presenceAuthorityBatchRouterInto); ok {
		pooled := acquirePresenceRouteAuthBuf(len(uids))
		auths, err := ar.RouteAuthoritiesPartialInto(uids, (*pooled)[:0])
		*pooled = auths
		defer releasePresenceRouteAuthBuf(pooled)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return fillPresenceRouteTargetErrors(results, ctxErr)
		}
		if err != nil {
			return fillPresenceRouteTargetErrors(results, mapPresenceRouteError(err))
		}
		if len(auths) != len(uids) {
			return fillPresenceRouteTargetErrors(results, fmt.Errorf("%w: aligned route result count %d does not match uid count %d", authoritypresence.ErrRouteNotReady, len(auths), len(uids)))
		}
		for i, authResult := range auths {
			if authResult.Err != nil {
				results[i].Err = mapPresenceRouteError(authResult.Err)
				continue
			}
			if authResult.Authority.LeaderNodeID == 0 {
				results[i].Err = fmt.Errorf("%w: route leader is unknown", authoritypresence.ErrRouteNotReady)
				continue
			}
			results[i].Target = routeTargetFromClusterAuthority(authResult.Authority)
		}
		return results
	}

	routes, err := c.node.RouteKeysPartial(uids)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fillPresenceRouteTargetErrors(results, ctxErr)
	}
	if err != nil {
		return fillPresenceRouteTargetErrors(results, mapPresenceRouteError(err))
	}
	if len(routes) != len(uids) {
		return fillPresenceRouteTargetErrors(results, fmt.Errorf("%w: aligned route result count %d does not match uid count %d", authoritypresence.ErrRouteNotReady, len(routes), len(uids)))
	}

	for i, routeResult := range routes {
		if routeResult.Err != nil {
			results[i].Err = mapPresenceRouteError(routeResult.Err)
			continue
		}
		if routeResult.Route.Leader == 0 {
			results[i].Err = fmt.Errorf("%w: route leader is unknown", authoritypresence.ErrRouteNotReady)
			continue
		}
		results[i].Target = routeTargetFromClusterRoute(routeResult.Route)
	}
	return results
}

// RegisterRoute registers one owner route on the UID authority leader.
func (c *PresenceAuthorityClient) RegisterRoute(ctx context.Context, route presence.Route) (presence.RegisterResult, error) {
	if c.fullGeneration {
		return c.registerGeneration(ctx, route)
	}
	var result presence.RegisterResult
	err := c.withFreshTarget(ctx, route.UID, func(target presence.RouteTarget) error {
		authority, err := c.authorityForTarget(target)
		if err != nil {
			return err
		}
		result, err = authority.RegisterRoute(ctx, target, route)
		return err
	})
	if err != nil {
		return presence.RegisterResult{}, err
	}
	if result.PendingToken != "" {
		rawToken := string(result.PendingToken)
		result.PendingToken = wrapPendingToken(result.PendingToken, route.UID, c)
		c.rememberPending(result.PendingToken, pendingRouteRef{uid: route.UID, rawToken: rawToken})
	}
	return result, nil
}

// CommitRoute commits one pending route token against a freshly resolved target.
func (c *PresenceAuthorityClient) CommitRoute(ctx context.Context, token presence.PendingRouteToken) error {
	if c.fullGeneration {
		return authoritypresence.ErrSlotIncomplete
	}
	ref, ok := c.pendingRef(token)
	if !ok {
		return authoritypresence.ErrRouteNotReady
	}
	err := c.withFreshTarget(ctx, ref.uid, func(target presence.RouteTarget) error {
		authority, err := c.authorityForTarget(target)
		if err != nil {
			return err
		}
		return authority.CommitRoute(ctx, target, ref.rawToken)
	})
	if err == nil {
		c.forgetPending(token)
	}
	return err
}

// AbortRoute aborts one pending route token against a freshly resolved target.
func (c *PresenceAuthorityClient) AbortRoute(ctx context.Context, token presence.PendingRouteToken) error {
	if c.fullGeneration {
		return c.abortGeneration(ctx, token)
	}
	ref, ok := c.pendingRef(token)
	if !ok {
		return authoritypresence.ErrRouteNotReady
	}
	fromAuthority, err := c.withFreshTargetSource(ctx, ref.uid, func(target presence.RouteTarget) error {
		authority, err := c.authorityForTarget(target)
		if err != nil {
			return err
		}
		return authority.AbortRoute(ctx, target, ref.rawToken)
	})
	if err == nil || (fromAuthority && errors.Is(err, authoritypresence.ErrRouteNotReady)) {
		c.forgetPending(token)
	}
	return err
}

// UnregisterRoute removes or tombstones one exact owner route on its UID authority.
func (c *PresenceAuthorityClient) UnregisterRoute(ctx context.Context, identity presence.RouteIdentity, ownerSeq uint64) error {
	return c.unregisterRouteWithAttempts(ctx, identity, ownerSeq, defaultPresenceRouteRetryAttempts)
}

func (c *PresenceAuthorityClient) unregisterRouteWithAttempts(ctx context.Context, identity presence.RouteIdentity, ownerSeq uint64, maxAttempts int) error {
	if c.fullGeneration {
		return c.unregisterGenerationWithAttempts(ctx, identity, ownerSeq, maxAttempts)
	}
	_, err := c.withFreshTargetSourceAttempts(ctx, identity.UID, maxAttempts, func(target presence.RouteTarget) error {
		authority, err := c.authorityForTarget(target)
		if err != nil {
			return err
		}
		return authority.UnregisterRoute(ctx, target, identity, ownerSeq)
	})
	return err
}

func (c *PresenceAuthorityClient) unregisterAtTargetOnce(ctx context.Context, target presence.RouteTarget, identity presence.RouteIdentity, ownerSeq uint64) error {
	if c.fullGeneration {
		return c.unregisterGenerationAtTarget(ctx, target, identity, ownerSeq)
	}
	authority, err := c.authorityForTarget(target)
	if err != nil {
		return err
	}
	return authority.UnregisterRoute(ctx, target, identity, ownerSeq)
}

// EnqueueUnregister performs a non-blocking, bounded best-effort unregister for
// the presence usecase port. Local-leader fast paths execute one zero-sleep
// in-memory unregister inline; remote leaders and retryable handoffs enqueue
// onto bounded warm workers so mass disconnects never stall gateway actors.
func (c *PresenceAuthorityClient) EnqueueUnregister(ctx context.Context, identity presence.RouteIdentity, ownerSeq uint64) {
	if c == nil || c.node == nil {
		return
	}
	if ctx != nil && ctx.Err() != nil {
		return
	}
	if target, err := c.ResolveRouteTarget(identity.UID); err == nil && target.LeaderNodeID == c.node.NodeID() {
		localCtx := ctx
		if localCtx == nil {
			localCtx = context.Background()
		}
		localErr := c.unregisterAtTargetOnce(localCtx, target, identity, ownerSeq)
		if localErr == nil || !shouldRetryPresenceRouteLookup(localErr) {
			return
		}
	}
	c.enqueueAsyncUnregister(presenceUnregisterTask{
		identity: identity,
		ownerSeq: ownerSeq,
	})
}

func (c *PresenceAuthorityClient) enqueueAsyncUnregister(task presenceUnregisterTask) {
	c.unregisterMu.Lock()
	if c.unregisterClosed {
		c.unregisterMu.Unlock()
		return
	}
	if c.unregisterQueue == nil {
		size := c.unregisterQueueSize
		if size <= 0 {
			size = defaultPresenceUnregisterQueueSize
		}
		c.unregisterQueue = make(chan presenceUnregisterTask, size)
		c.unregisterCtx, c.unregisterCancel = context.WithCancel(context.Background())
	}
	select {
	case c.unregisterQueue <- task:
	default:
		c.unregisterMu.Unlock()
		c.unregisterDropped.Add(1)
		return
	}
	maxWorkers := c.unregisterMaxWorkers
	if maxWorkers <= 0 {
		maxWorkers = maxPresenceUnregisterWorkers
	}
	queueDepth := len(c.unregisterQueue)
	if c.unregisterWorkers < maxWorkers && (c.unregisterWorkers == 0 || queueDepth > c.unregisterWorkers) {
		c.unregisterWorkers++
		c.unregisterWG.Add(1)
		queue := c.unregisterQueue
		runCtx := c.unregisterCtx
		idleTTL := c.unregisterWorkerIdle
		if idleTTL <= 0 {
			idleTTL = presenceUnregisterWorkerIdleTTL
		}
		c.unregisterMu.Unlock()
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskPresenceUnregister, func() {
			c.runPresenceUnregisterWorker(runCtx, queue, idleTTL)
		})
		return
	}
	c.unregisterMu.Unlock()
}

func (c *PresenceAuthorityClient) runPresenceUnregisterWorker(ctx context.Context, queue <-chan presenceUnregisterTask, idleTTL time.Duration) {
	defer c.unregisterWG.Done()
	timer := time.NewTimer(idleTTL)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			c.unregisterMu.Lock()
			c.unregisterWorkers--
			c.unregisterMu.Unlock()
			return
		case task := <-queue:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			c.executeAsyncUnregister(ctx, task)
			timer.Reset(idleTTL)
		case <-timer.C:
			c.unregisterMu.Lock()
			if ctx.Err() != nil || len(queue) == 0 {
				c.unregisterWorkers--
				c.unregisterMu.Unlock()
				return
			}
			c.unregisterMu.Unlock()
			timer.Reset(idleTTL)
		}
	}
}

func (c *PresenceAuthorityClient) executeAsyncUnregister(ctx context.Context, task presenceUnregisterTask) {
	if ctx.Err() != nil {
		return
	}
	unregisterCtx, cancel := context.WithTimeout(ctx, defaultPresenceAsyncUnregisterTimeout)
	defer cancel()
	_ = c.unregisterRouteWithAttempts(unregisterCtx, task.identity, task.ownerSeq, defaultPresenceAsyncUnregisterAttempts)
}

func (c *PresenceAuthorityClient) closeUnregisterWorkers() {
	c.unregisterMu.Lock()
	c.unregisterClosed = true
	cancel := c.unregisterCancel
	c.unregisterMu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.unregisterWG.Wait()
}

// EndpointsByUID reads active authority routes for one UID.
func (c *PresenceAuthorityClient) EndpointsByUID(ctx context.Context, uid string) ([]presence.Route, error) {
	var routes []presence.Route
	err := c.withFreshTarget(ctx, uid, func(target presence.RouteTarget) error {
		authority, err := c.authorityForTarget(target)
		if err != nil {
			return err
		}
		routes, err = authority.EndpointsByUID(ctx, target, uid)
		return err
	})
	if err != nil {
		return nil, err
	}
	return routes, nil
}

// EndpointsByUIDs resolves bounded UID pages, then reuses the fenced target/leader
// batch path. Duplicate input UIDs retain the legacy result multiplicity.
func (c *PresenceAuthorityClient) EndpointsByUIDs(ctx context.Context, uids []string) (map[string][]presence.Route, error) {
	out := make(map[string][]presence.Route, len(uids))
	// At most 256 distinct targets fit the existing target-batch RPC contract.
	for offset := 0; offset < len(uids); offset += 256 {
		page := uids[offset:min(offset+256, len(uids))]
		unique := make([]string, 0, len(page))
		counts := make(map[string]int, len(page))
		for _, uid := range page {
			if uid == "" {
				continue
			}
			if counts[uid] == 0 {
				unique = append(unique, uid)
			}
			counts[uid]++
		}
		if len(unique) == 0 {
			continue
		}
		targets := c.ResolveRouteTargets(ctx, unique)
		groups := make([]presence.EndpointLookupGroup, 0, len(unique))
		byTarget := make(map[presence.RouteTarget]int)
		for i, result := range targets {
			if result.Err != nil {
				return nil, result.Err
			}
			index, found := byTarget[result.Target]
			if !found {
				index = len(groups)
				byTarget[result.Target] = index
				groups = append(groups, presence.EndpointLookupGroup{Target: result.Target})
			}
			groups[index].UIDs = append(groups[index].UIDs, unique[i])
		}
		results := c.EndpointsByTargets(ctx, groups)
		for i, result := range results {
			if result.Err != nil {
				return nil, result.Err
			}
			allowed := make(map[string]bool, len(groups[i].UIDs))
			for _, uid := range groups[i].UIDs {
				allowed[uid] = true
				if _, ok := out[uid]; !ok {
					out[uid] = nil
				}
			}
			for _, route := range result.Routes {
				if !allowed[route.UID] {
					return nil, fmt.Errorf("%w: unexpected endpoint UID", authoritypresence.ErrRouteNotReady)
				}
				for n := 0; n < counts[route.UID]; n++ {
					out[route.UID] = append(out[route.UID], route)
				}
			}
		}
	}
	return out, nil
}

type presenceLocalTargetBatchBufferAuthority interface {
	EndpointsByTargetsInto(context.Context, []presence.EndpointLookupGroup, []presence.EndpointLookupResult, []presence.Route) ([]presence.EndpointLookupResult, []presence.Route)
}

const (
	inlinePresenceLeaderBuckets      = 8
	maxPooledPresenceLeaderGroups    = 512
	maxPooledPresenceLeaderTmpRoutes = 1024
)

type presenceLeaderBucket struct {
	leaderNodeID uint64
	groupCount   int
	items        int
	offset       int
	next         int
	tmpResults   []presence.EndpointLookupResult
	tmpRoutes    []presence.Route
}

type presenceLeaderBatchScratch struct {
	inlineBuckets [inlinePresenceLeaderBuckets]presenceLeaderBucket
	extraBuckets  []presenceLeaderBucket
	indexes       []int
	groups        []presence.EndpointLookupGroup
	nextBucket    atomic.Int64
	wg            sync.WaitGroup
}

const (
	maxPooledPresenceLeaderScratchFree = 256
	minPooledPresenceLeaderCap         = 16
	minPooledPresenceLeaderScratchCap  = 32
)

func nextPresenceLeaderCap(want, minCap, maxCap int) int {
	if want > maxCap {
		return want
	}
	n := minCap
	for n < want {
		n *= 2
	}
	if n > maxCap {
		return maxCap
	}
	return n
}

func (s *presenceLeaderBatchScratch) ensureGroupCapacity(n int) {
	if cap(s.indexes) < n {
		allocCap := nextPresenceLeaderCap(n, minPooledPresenceLeaderScratchCap, maxPooledPresenceLeaderGroups)
		s.indexes = make([]int, n, allocCap)
	} else {
		s.indexes = s.indexes[:n]
	}
	if cap(s.groups) < n {
		allocCap := nextPresenceLeaderCap(n, minPooledPresenceLeaderScratchCap, maxPooledPresenceLeaderGroups)
		s.groups = make([]presence.EndpointLookupGroup, n, allocCap)
	} else {
		s.groups = s.groups[:n]
	}
}

func (c *PresenceAuthorityClient) borrowPresenceLeaderBatchScratch() *presenceLeaderBatchScratch {
	if c != nil {
		c.leaderScratchMu.Lock()
		if n := len(c.leaderScratchFree); n > 0 {
			s := c.leaderScratchFree[n-1]
			c.leaderScratchFree[n-1] = nil
			c.leaderScratchFree = c.leaderScratchFree[:n-1]
			c.leaderScratchMu.Unlock()
			return s
		}
		c.leaderScratchMu.Unlock()
	}
	return &presenceLeaderBatchScratch{
		indexes: make([]int, 0, minPooledPresenceLeaderScratchCap),
		groups:  make([]presence.EndpointLookupGroup, 0, minPooledPresenceLeaderScratchCap),
	}
}

func resetPresenceLeaderBucket(b *presenceLeaderBucket) {
	b.leaderNodeID = 0
	b.groupCount = 0
	b.items = 0
	b.offset = 0
	b.next = 0
	if cap(b.tmpResults) > maxPooledPresenceLeaderGroups {
		b.tmpResults = nil
	} else {
		clear(b.tmpResults)
		b.tmpResults = b.tmpResults[:0]
	}
	if cap(b.tmpRoutes) > maxPooledPresenceLeaderTmpRoutes {
		b.tmpRoutes = nil
	} else {
		clear(b.tmpRoutes)
		b.tmpRoutes = b.tmpRoutes[:0]
	}
}

func (c *PresenceAuthorityClient) releasePresenceLeaderBatchScratch(s *presenceLeaderBatchScratch, leaderCount int) {
	if s == nil {
		return
	}
	inlineLimit := min(leaderCount, inlinePresenceLeaderBuckets)
	for i := 0; i < inlineLimit; i++ {
		resetPresenceLeaderBucket(&s.inlineBuckets[i])
	}
	s.extraBuckets = nil
	if cap(s.groups) > maxPooledPresenceLeaderGroups {
		s.groups = nil
	} else {
		clear(s.groups)
		s.groups = s.groups[:0]
	}
	if cap(s.indexes) > maxPooledPresenceLeaderGroups {
		s.indexes = nil
	} else {
		s.indexes = s.indexes[:0]
	}
	if c == nil {
		return
	}
	c.leaderScratchMu.Lock()
	if len(c.leaderScratchFree) < maxPooledPresenceLeaderScratchFree {
		c.leaderScratchFree = append(c.leaderScratchFree, s)
	}
	c.leaderScratchMu.Unlock()
}

func (s *presenceLeaderBatchScratch) bucketAt(i int) *presenceLeaderBucket {
	if i < inlinePresenceLeaderBuckets {
		return &s.inlineBuckets[i]
	}
	return &s.extraBuckets[i-inlinePresenceLeaderBuckets]
}

func (s *presenceLeaderBatchScratch) findOrAddBucket(leaderNodeID uint64, leaderCount *int) *presenceLeaderBucket {
	n := *leaderCount
	inlineLimit := min(n, inlinePresenceLeaderBuckets)
	for i := 0; i < inlineLimit; i++ {
		if s.inlineBuckets[i].leaderNodeID == leaderNodeID {
			return &s.inlineBuckets[i]
		}
	}
	for i := range s.extraBuckets {
		if s.extraBuckets[i].leaderNodeID == leaderNodeID {
			return &s.extraBuckets[i]
		}
	}
	*leaderCount = n + 1
	if n < inlinePresenceLeaderBuckets {
		b := &s.inlineBuckets[n]
		b.leaderNodeID = leaderNodeID
		b.groupCount = 0
		b.items = 0
		return b
	}
	s.extraBuckets = append(s.extraBuckets, presenceLeaderBucket{leaderNodeID: leaderNodeID})
	return &s.extraBuckets[len(s.extraBuckets)-1]
}

func (s *presenceLeaderBatchScratch) findBucket(leaderNodeID uint64, leaderCount int) *presenceLeaderBucket {
	inlineLimit := min(leaderCount, inlinePresenceLeaderBuckets)
	for i := 0; i < inlineLimit; i++ {
		if s.inlineBuckets[i].leaderNodeID == leaderNodeID {
			return &s.inlineBuckets[i]
		}
	}
	for i := range s.extraBuckets {
		if s.extraBuckets[i].leaderNodeID == leaderNodeID {
			return &s.extraBuckets[i]
		}
	}
	return nil
}

func reusePresenceResultsSlice(dst []presence.EndpointLookupResult, n int) []presence.EndpointLookupResult {
	if cap(dst) >= n {
		out := dst[:n]
		clear(out)
		return out
	}
	allocCap := n
	if dst != nil {
		allocCap = nextPresenceLeaderCap(n, minPooledPresenceLeaderCap, maxPooledPresenceLeaderGroups)
	}
	return make([]presence.EndpointLookupResult, n, allocCap)
}

// EndpointsByTargets reads aligned endpoint groups through their exact observed targets.
func (c *PresenceAuthorityClient) EndpointsByTargets(ctx context.Context, groups []presence.EndpointLookupGroup) []presence.EndpointLookupResult {
	if len(groups) == 0 {
		return make([]presence.EndpointLookupResult, 0)
	}
	results, _ := c.EndpointsByTargetsInto(ctx, groups, nil, nil)
	return results
}

// EndpointsByTargetsInto reads aligned endpoint groups while reusing caller-provided
// result and route backing buffers across single-leader and multi-leader lookups.
func (c *PresenceAuthorityClient) EndpointsByTargetsInto(
	ctx context.Context,
	groups []presence.EndpointLookupGroup,
	dstResults []presence.EndpointLookupResult,
	dstRoutes []presence.Route,
) ([]presence.EndpointLookupResult, []presence.Route) {
	if len(groups) == 0 {
		return dstResults[:0], dstRoutes[:0]
	}
	if ctx == nil {
		ctx = context.Background()
	}
	results, routes := c.endpointsByTargetsOnceInto(ctx, groups, false, dstResults, dstRoutes)
	for attempt := 1; attempt < defaultPresenceEndpointRetryAttempts && hasRetryablePresenceEndpointLookup(results); attempt++ {
		if err := c.sleepBeforeEndpointRetry(ctx, attempt); err != nil {
			return replaceRetryablePresenceEndpointErrors(results, err), routes
		}
		results = c.retryStaleEndpointLookupGroups(ctx, groups, results)
	}
	return results, routes
}

func (c *PresenceAuthorityClient) endpointsByTargetsOnce(ctx context.Context, groups []presence.EndpointLookupGroup, staleRetry bool) []presence.EndpointLookupResult {
	if len(groups) == 0 {
		return make([]presence.EndpointLookupResult, 0)
	}
	results, _ := c.endpointsByTargetsOnceInto(ctx, groups, staleRetry, nil, nil)
	return results
}

func (c *PresenceAuthorityClient) endpointsByTargetsOnceInto(
	ctx context.Context,
	groups []presence.EndpointLookupGroup,
	staleRetry bool,
	dstResults []presence.EndpointLookupResult,
	dstRoutes []presence.Route,
) ([]presence.EndpointLookupResult, []presence.Route) {
	if len(groups) == 0 {
		return dstResults[:0], dstRoutes[:0]
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if c == nil || c.node == nil {
		return fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(dstResults, len(groups)), nil, authoritypresence.ErrRouteNotReady), dstRoutes[:0]
	}

	if leaderNodeID, items, ok := singlePresenceEndpointLeader(groups); ok {
		return c.processSinglePresenceEndpointLeaderInto(ctx, leaderNodeID, groups, items, staleRetry, dstResults, dstRoutes)
	}

	results := reusePresenceResultsSlice(dstResults, len(groups))
	scratch := c.borrowPresenceLeaderBatchScratch()
	leaderCount := 0
	panicked := true
	defer func() {
		if !panicked {
			c.releasePresenceLeaderBatchScratch(scratch, leaderCount)
		}
	}()

	totalActiveGroups := 0
	for i, group := range groups {
		if len(group.UIDs) == 0 {
			continue
		}
		if group.Target.LeaderNodeID == 0 {
			results[i].Err = fmt.Errorf("%w: endpoint lookup target leader is unknown", authoritypresence.ErrRouteNotReady)
			continue
		}
		b := scratch.findOrAddBucket(group.Target.LeaderNodeID, &leaderCount)
		b.groupCount++
		b.items += countNonEmptyPresenceUIDs(group.UIDs)
		totalActiveGroups++
	}
	if leaderCount == 0 {
		panicked = false
		return results, dstRoutes[:0]
	}

	scratch.ensureGroupCapacity(totalActiveGroups)
	offset := 0
	for k := 0; k < leaderCount; k++ {
		b := scratch.bucketAt(k)
		b.offset = offset
		b.next = offset
		offset += b.groupCount
	}
	for i, group := range groups {
		if len(group.UIDs) == 0 || group.Target.LeaderNodeID == 0 {
			continue
		}
		b := scratch.findBucket(group.Target.LeaderNodeID, leaderCount)
		pos := b.next
		scratch.indexes[pos] = i
		scratch.groups[pos] = group
		b.next = pos + 1
	}

	c.runBoundedPresenceLeaderBuckets(ctx, scratch, leaderCount, staleRetry)

	totalRoutes := 0
	for k := 0; k < leaderCount; k++ {
		b := scratch.bucketAt(k)
		for _, r := range b.tmpResults {
			if r.Err == nil {
				totalRoutes += len(r.Routes)
			}
		}
	}
	var routes []presence.Route
	if totalRoutes > 0 {
		if cap(dstRoutes) >= totalRoutes {
			routes = dstRoutes[:0]
		} else {
			routes = make([]presence.Route, 0, totalRoutes)
		}
	} else {
		routes = dstRoutes[:0]
	}
	for k := 0; k < leaderCount; k++ {
		b := scratch.bucketAt(k)
		bucketIndexes := scratch.indexes[b.offset : b.offset+b.groupCount]
		for j, r := range b.tmpResults {
			outIdx := bucketIndexes[j]
			if r.Err != nil {
				results[outIdx] = presence.EndpointLookupResult{Err: r.Err}
				continue
			}
			if len(r.Routes) == 0 {
				results[outIdx] = presence.EndpointLookupResult{}
				continue
			}
			start := len(routes)
			routes = append(routes, r.Routes...)
			end := len(routes)
			results[outIdx] = presence.EndpointLookupResult{Routes: routes[start:end:end]}
		}
	}
	panicked = false
	return results, routes
}

// Close stops any warm presence fan-out workers, async unregister workers, and
// active remote coalescing timers and waits for them to exit. Callers that do
// not invoke Close still remain leak-free because idle workers self-expire.
func (c *PresenceAuthorityClient) Close() {
	if c == nil {
		return
	}
	c.closeUnregisterWorkers()
	c.closeRemoteCoalescers()
	c.bucketPoolMu.Lock()
	if c.bucketPoolClosed {
		c.bucketPoolMu.Unlock()
		c.bucketWorkerWG.Wait()
		return
	}
	c.bucketPoolClosed = true
	stopCh := c.bucketStopCh
	c.bucketPoolMu.Unlock()
	if stopCh != nil {
		close(stopCh)
	}
	c.bucketWorkerWG.Wait()
	c.leaderScratchMu.Lock()
	clear(c.leaderScratchFree)
	c.leaderScratchFree = nil
	c.leaderScratchMu.Unlock()
}

func (c *PresenceAuthorityClient) executeBucketTask(task presenceBucketTask) {
	if task.remoteBatch != nil {
		c.executeRemoteCoalesceBatch(task.remoteBatch)
		return
	}
	defer task.scratch.wg.Done()
	if task.singleIdx >= 0 {
		b := task.scratch.bucketAt(task.singleIdx)
		c.processPresenceLeaderBucket(task.ctx, b, task.scratch.groups[b.offset:b.offset+b.groupCount], task.staleRetry)
		return
	}
	for {
		pos := int(task.scratch.nextBucket.Add(1) - 1)
		if pos >= task.remoteCount {
			return
		}
		var idx int
		if task.remoteIdxs != nil {
			idx = task.remoteIdxs[pos]
		} else {
			idx = task.remoteSlice[pos]
		}
		b := task.scratch.bucketAt(idx)
		c.processPresenceLeaderBucket(task.ctx, b, task.scratch.groups[b.offset:b.offset+b.groupCount], task.staleRetry)
	}
}

func (c *PresenceAuthorityClient) runPresenceBucketWorker(taskCh <-chan presenceBucketTask, stopCh <-chan struct{}, first presenceBucketTask) {
	defer func() {
		c.bucketWorkerActive.Add(-1)
		c.bucketWorkerWG.Done()
	}()
	c.executeBucketTask(first)
	timer := time.NewTimer(presenceBucketWorkerIdleTTL)
	defer timer.Stop()
	for {
		select {
		case task := <-taskCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			c.executeBucketTask(task)
			timer.Reset(presenceBucketWorkerIdleTTL)
		case <-stopCh:
			return
		case <-timer.C:
			return
		}
	}
}

func (c *PresenceAuthorityClient) dispatchPresenceBucketTask(task presenceBucketTask) {
	c.bucketPoolMu.Lock()
	if c.bucketPoolClosed {
		c.bucketPoolMu.Unlock()
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskPresenceBatchResolve, func() {
			c.executeBucketTask(task)
		})
		return
	}
	if c.bucketTaskCh == nil {
		c.bucketTaskCh = make(chan presenceBucketTask)
		c.bucketStopCh = make(chan struct{})
	}
	taskCh := c.bucketTaskCh
	stopCh := c.bucketStopCh
	c.bucketPoolMu.Unlock()

	// Hand off immediately to an already-idle warm worker if available.
	select {
	case taskCh <- task:
		return
	default:
	}

	// Otherwise grow the warm pool up to maxPresenceBucketPoolWorkers.
	for {
		cur := c.bucketWorkerActive.Load()
		if cur >= maxPresenceBucketPoolWorkers {
			break
		}
		if c.bucketWorkerActive.CompareAndSwap(cur, cur+1) {
			c.bucketPoolMu.Lock()
			closed := c.bucketPoolClosed
			if !closed {
				c.bucketWorkerWG.Add(1)
			}
			c.bucketPoolMu.Unlock()
			if closed {
				c.bucketWorkerActive.Add(-1)
				break
			}
			c.bucketWorkerSpawns.Add(1)
			goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskPresenceBatchResolve, func() {
				c.runPresenceBucketWorker(taskCh, stopCh, task)
			})
			return
		}
	}

	// Pool saturated: preserve bounded-call parallelism via one-off SafeGo.
	goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskPresenceBatchResolve, func() {
		c.executeBucketTask(task)
	})
}

func (c *PresenceAuthorityClient) runBoundedPresenceLeaderBuckets(
	ctx context.Context,
	scratch *presenceLeaderBatchScratch,
	leaderCount int,
	staleRetry bool,
) {
	if leaderCount <= 1 || defaultPresenceEndpointLeaderConcurrency <= 1 {
		for k := 0; k < leaderCount; k++ {
			b := scratch.bucketAt(k)
			c.processPresenceLeaderBucket(ctx, b, scratch.groups[b.offset:b.offset+b.groupCount], staleRetry)
		}
		return
	}
	localNodeID := c.node.NodeID()
	var (
		localIdx    = -1
		remoteStack [defaultPresenceEndpointLeaderConcurrency]int
		remoteSlice []int
		remoteCount int
	)
	for k := 0; k < leaderCount; k++ {
		if scratch.bucketAt(k).leaderNodeID == localNodeID && localIdx < 0 {
			localIdx = k
			continue
		}
		if remoteSlice == nil {
			if remoteCount < len(remoteStack) {
				remoteStack[remoteCount] = k
				remoteCount++
				continue
			}
			remoteSlice = make([]int, remoteCount, leaderCount)
			copy(remoteSlice, remoteStack[:remoteCount])
		}
		remoteSlice = append(remoteSlice, k)
		remoteCount++
	}
	// Local lookup is a pure in-memory map read (~us); when at most one remote
	// leader is involved, execute local then remote inline with zero goroutines.
	if remoteCount <= 1 {
		if localIdx >= 0 {
			b := scratch.bucketAt(localIdx)
			c.processPresenceLeaderBucket(ctx, b, scratch.groups[b.offset:b.offset+b.groupCount], staleRetry)
		}
		if remoteCount == 1 {
			idx := remoteStack[0]
			if remoteSlice != nil {
				idx = remoteSlice[0]
			}
			b := scratch.bucketAt(idx)
			c.processPresenceLeaderBucket(ctx, b, scratch.groups[b.offset:b.offset+b.groupCount], staleRetry)
		}
		return
	}

	// Multiple remote leaders: dispatch extra remote buckets to warm pooled
	// workers first so remote RPCs start immediately while the caller handles
	// any local bucket and its own remote bucket(s) in parallel.
	if remoteCount <= defaultPresenceEndpointLeaderConcurrency {
		scratch.wg.Add(remoteCount - 1)
		for i := 1; i < remoteCount; i++ {
			idx := remoteStack[i]
			if remoteSlice != nil {
				idx = remoteSlice[i]
			}
			c.dispatchPresenceBucketTask(presenceBucketTask{
				ctx:        ctx,
				scratch:    scratch,
				singleIdx:  idx,
				staleRetry: staleRetry,
			})
		}
		if localIdx >= 0 {
			b := scratch.bucketAt(localIdx)
			c.processPresenceLeaderBucket(ctx, b, scratch.groups[b.offset:b.offset+b.groupCount], staleRetry)
		}
		firstRemote := remoteStack[0]
		if remoteSlice != nil {
			firstRemote = remoteSlice[0]
		}
		b := scratch.bucketAt(firstRemote)
		c.processPresenceLeaderBucket(ctx, b, scratch.groups[b.offset:b.offset+b.groupCount], staleRetry)
		scratch.wg.Wait()
		return
	}

	concurrency := defaultPresenceEndpointLeaderConcurrency
	scratch.nextBucket.Store(0)
	task := presenceBucketTask{
		ctx:         ctx,
		scratch:     scratch,
		remoteSlice: remoteSlice,
		remoteCount: remoteCount,
		singleIdx:   -1,
		staleRetry:  staleRetry,
	}
	scratch.wg.Add(concurrency - 1)
	for i := 1; i < concurrency; i++ {
		c.dispatchPresenceBucketTask(task)
	}
	if localIdx >= 0 {
		b := scratch.bucketAt(localIdx)
		c.processPresenceLeaderBucket(ctx, b, scratch.groups[b.offset:b.offset+b.groupCount], staleRetry)
	}
	for {
		pos := int(scratch.nextBucket.Add(1) - 1)
		if pos >= remoteCount {
			break
		}
		idx := remoteSlice[pos]
		b := scratch.bucketAt(idx)
		c.processPresenceLeaderBucket(ctx, b, scratch.groups[b.offset:b.offset+b.groupCount], staleRetry)
	}
	scratch.wg.Wait()
}

func (c *PresenceAuthorityClient) processSinglePresenceEndpointLeaderInto(
	ctx context.Context,
	leaderNodeID uint64,
	groups []presence.EndpointLookupGroup,
	items int,
	staleRetry bool,
	dstResults []presence.EndpointLookupResult,
	dstRoutes []presence.Route,
) (results []presence.EndpointLookupResult, routes []presence.Route) {
	routes = dstRoutes[:0]
	path := ""
	observer := c.endpointObserver
	var started time.Time
	if observer != nil {
		started = time.Now()
	}
	defer func() {
		if recover() != nil {
			clear(dstResults[:cap(dstResults)])
			clear(dstRoutes[:cap(dstRoutes)])
			results = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(dstResults, len(groups)), nil, errPresenceEndpointLookupPanic)
			routes = dstRoutes[:0]
		}
		if observer != nil {
			if results == nil {
				results = reusePresenceResultsSlice(dstResults, len(groups))
			}
			observePresenceEndpointLookupSafely(observer, PresenceEndpointLookupObservation{
				Path:       path,
				Outcome:    presenceEndpointLookupOutcome(results, nil),
				StaleRetry: staleRetry,
				Items:      items,
				Groups:     len(groups),
				Duration:   time.Since(started),
			})
		}
	}()
	localNodeID := c.node.NodeID()
	path = PresenceEndpointLookupPathRemoteBulk
	if leaderNodeID == localNodeID {
		path = PresenceEndpointLookupPathLegacyFallback
		if _, ok := c.local.(accessnode.PresenceTargetBatchAuthority); ok {
			path = PresenceEndpointLookupPathLocalBulk
		}
	}
	if err := ctx.Err(); err != nil {
		results = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(dstResults, len(groups)), nil, err)
		return results, routes
	}
	if leaderNodeID == localNodeID {
		if buffered, ok := c.local.(presenceLocalTargetBatchBufferAuthority); ok {
			localResults, localRoutes := buffered.EndpointsByTargetsInto(ctx, groups, dstResults, dstRoutes)
			if len(localResults) != len(groups) {
				clear(localResults)
				clear(localRoutes)
				err := fmt.Errorf("%w: aligned local endpoint result count %d does not match group count %d", authoritypresence.ErrRouteNotReady, len(localResults), len(groups))
				results = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(dstResults, len(groups)), nil, err)
				return results, localRoutes[:0]
			}
			return localResults, localRoutes
		}
		if targetBatch, ok := c.local.(accessnode.PresenceTargetBatchAuthority); ok {
			localResults := targetBatch.EndpointsByTargets(ctx, groups)
			if len(localResults) != len(groups) {
				err := fmt.Errorf("%w: aligned local endpoint result count %d does not match group count %d", authoritypresence.ErrRouteNotReady, len(localResults), len(groups))
				results = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(dstResults, len(groups)), nil, err)
				return results, routes
			}
			return localResults, routes
		}
		results = reusePresenceResultsSlice(dstResults, len(groups))
		for i, group := range groups {
			results[i] = c.endpointsByExactTarget(ctx, group)
		}
		return results, routes
	}
	if c.remote == nil {
		results = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(dstResults, len(groups)), nil, authoritypresence.ErrRouteNotReady)
		return results, routes
	}
	remoteResults, remoteRoutes, err := c.callRemoteEndpointsByTargetsInto(ctx, leaderNodeID, groups, items, dstResults, dstRoutes)
	if err != nil {
		clear(dstResults[:cap(dstResults)])
		clear(dstRoutes[:cap(dstRoutes)])
		clear(remoteResults)
		clear(remoteRoutes)
		results = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(dstResults, len(groups)), nil, err)
		return results, routes
	}
	if len(remoteResults) != len(groups) {
		clear(remoteResults)
		clear(remoteRoutes)
		err := fmt.Errorf("%w: aligned endpoint result count %d does not match group count %d", authoritypresence.ErrRouteNotReady, len(remoteResults), len(groups))
		results = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(dstResults, len(groups)), nil, err)
		return results, remoteRoutes[:0]
	}
	return remoteResults, remoteRoutes
}

func (c *PresenceAuthorityClient) processPresenceLeaderBucket(
	ctx context.Context,
	b *presenceLeaderBucket,
	batchGroups []presence.EndpointLookupGroup,
	staleRetry bool,
) {
	path := ""
	observer := c.endpointObserver
	var started time.Time
	if observer != nil {
		started = time.Now()
	}
	defer func() {
		if recover() != nil {
			clear(b.tmpResults[:cap(b.tmpResults)])
			clear(b.tmpRoutes[:cap(b.tmpRoutes)])
			b.tmpRoutes = b.tmpRoutes[:0]
			b.tmpResults = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(b.tmpResults, len(batchGroups)), nil, errPresenceEndpointLookupPanic)
		}
		if observer != nil {
			if len(b.tmpResults) != len(batchGroups) {
				b.tmpResults = reusePresenceResultsSlice(b.tmpResults, len(batchGroups))
			}
			observePresenceEndpointLookupSafely(observer, PresenceEndpointLookupObservation{
				Path:       path,
				Outcome:    presenceEndpointLookupOutcome(b.tmpResults, nil),
				StaleRetry: staleRetry,
				Items:      b.items,
				Groups:     len(batchGroups),
				Duration:   time.Since(started),
			})
		}
	}()
	localNodeID := c.node.NodeID()
	path = PresenceEndpointLookupPathRemoteBulk
	if b.leaderNodeID == localNodeID {
		path = PresenceEndpointLookupPathLegacyFallback
		if _, ok := c.local.(accessnode.PresenceTargetBatchAuthority); ok {
			path = PresenceEndpointLookupPathLocalBulk
		}
	}
	if err := ctx.Err(); err != nil {
		b.tmpResults = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(b.tmpResults, len(batchGroups)), nil, err)
		return
	}
	if b.leaderNodeID == localNodeID {
		if buffered, ok := c.local.(presenceLocalTargetBatchBufferAuthority); ok {
			localResults, localRoutes := buffered.EndpointsByTargetsInto(ctx, batchGroups, b.tmpResults[:0], b.tmpRoutes[:0])
			b.tmpRoutes = localRoutes
			if len(localResults) != len(batchGroups) {
				clear(localResults)
				err := fmt.Errorf("%w: aligned local endpoint result count %d does not match group count %d", authoritypresence.ErrRouteNotReady, len(localResults), len(batchGroups))
				b.tmpResults = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(b.tmpResults, len(batchGroups)), nil, err)
				return
			}
			b.tmpResults = localResults
			return
		}
		if targetBatch, ok := c.local.(accessnode.PresenceTargetBatchAuthority); ok {
			localResults := targetBatch.EndpointsByTargets(ctx, batchGroups)
			if len(localResults) != len(batchGroups) {
				err := fmt.Errorf("%w: aligned local endpoint result count %d does not match group count %d", authoritypresence.ErrRouteNotReady, len(localResults), len(batchGroups))
				b.tmpResults = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(b.tmpResults, len(batchGroups)), nil, err)
				return
			}
			b.tmpResults = localResults
			return
		}
		b.tmpResults = reusePresenceResultsSlice(b.tmpResults, len(batchGroups))
		for i, group := range batchGroups {
			b.tmpResults[i] = c.endpointsByExactTarget(ctx, group)
		}
		return
	}
	if c.remote == nil {
		b.tmpResults = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(b.tmpResults, len(batchGroups)), nil, authoritypresence.ErrRouteNotReady)
		return
	}
	remoteResults, remoteRoutes, err := c.callRemoteEndpointsByTargetsInto(ctx, b.leaderNodeID, batchGroups, b.items, b.tmpResults[:0], b.tmpRoutes[:0])
	if err != nil {
		clear(b.tmpResults[:cap(b.tmpResults)])
		clear(b.tmpRoutes[:cap(b.tmpRoutes)])
		clear(remoteResults)
		clear(remoteRoutes)
		b.tmpRoutes = b.tmpRoutes[:0]
		b.tmpResults = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(b.tmpResults, len(batchGroups)), nil, err)
		return
	}
	b.tmpRoutes = remoteRoutes
	if len(remoteResults) != len(batchGroups) {
		clear(remoteResults)
		err := fmt.Errorf("%w: aligned endpoint result count %d does not match group count %d", authoritypresence.ErrRouteNotReady, len(remoteResults), len(batchGroups))
		b.tmpResults = fillPresenceEndpointLookupErrors(reusePresenceResultsSlice(b.tmpResults, len(batchGroups)), nil, err)
		return
	}
	b.tmpResults = remoteResults
}

func singlePresenceEndpointLeader(groups []presence.EndpointLookupGroup) (uint64, int, bool) {
	if len(groups) == 0 {
		return 0, 0, false
	}
	var leaderNodeID uint64
	items := 0
	for _, group := range groups {
		if len(group.UIDs) == 0 {
			return 0, 0, false
		}
		if group.Target.LeaderNodeID == 0 {
			return 0, 0, false
		}
		if leaderNodeID == 0 {
			leaderNodeID = group.Target.LeaderNodeID
		} else if group.Target.LeaderNodeID != leaderNodeID {
			return 0, 0, false
		}
		items += countNonEmptyPresenceUIDs(group.UIDs)
	}
	return leaderNodeID, items, leaderNodeID != 0
}

func observePresenceEndpointLookupSafely(observer PresenceEndpointLookupObserver, event PresenceEndpointLookupObservation) {
	if observer == nil {
		return
	}
	defer func() {
		_ = recover()
	}()
	observer.ObservePresenceEndpointLookup(event)
}

func (c *PresenceAuthorityClient) retryStaleEndpointLookupGroups(
	ctx context.Context,
	groups []presence.EndpointLookupGroup,
	results []presence.EndpointLookupResult,
) []presence.EndpointLookupResult {
	retryIndexes := make([]int, 0)
	retryUIDs := make([]string, 0)
	retryUIDCounts := make([]int, 0)
	for i, result := range results {
		if !shouldRetryPresenceRouteLookup(result.Err) || i >= len(groups) {
			continue
		}
		groupUIDs := nonEmptyPresenceUIDs(groups[i].UIDs)
		if len(groupUIDs) == 0 {
			results[i] = presence.EndpointLookupResult{}
			continue
		}
		retryIndexes = append(retryIndexes, i)
		retryUIDCounts = append(retryUIDCounts, len(groupUIDs))
		retryUIDs = append(retryUIDs, groupUIDs...)
	}
	if len(retryIndexes) == 0 {
		return results
	}

	refreshedTargets := c.ResolveRouteTargets(ctx, retryUIDs)
	refreshedGroups := make([]presence.EndpointLookupGroup, 0, len(retryIndexes))
	refreshedIndexes := make([]int, 0, len(retryIndexes))
	offset := 0
	for retryIndex, resultIndex := range retryIndexes {
		uidCount := retryUIDCounts[retryIndex]
		next := offset + uidCount
		if next > len(refreshedTargets) {
			results[resultIndex] = presence.EndpointLookupResult{Err: fmt.Errorf("%w: refreshed target result count is not aligned", authoritypresence.ErrRouteNotReady)}
			offset = next
			continue
		}
		target, err := onePresenceRouteTarget(refreshedTargets[offset:next])
		offset = next
		if err != nil {
			results[resultIndex] = presence.EndpointLookupResult{Err: err}
			continue
		}
		refreshedGroups = append(refreshedGroups, presence.EndpointLookupGroup{
			Target: target,
			UIDs:   nonEmptyPresenceUIDs(groups[resultIndex].UIDs),
		})
		refreshedIndexes = append(refreshedIndexes, resultIndex)
	}
	if len(refreshedGroups) == 0 {
		return results
	}

	retried := c.endpointsByTargetsOnce(ctx, refreshedGroups, true)
	for i, resultIndex := range refreshedIndexes {
		if i >= len(retried) {
			results[resultIndex] = presence.EndpointLookupResult{Err: fmt.Errorf("%w: retried endpoint result count is not aligned", authoritypresence.ErrRouteNotReady)}
			continue
		}
		results[resultIndex] = retried[i]
	}
	return results
}

func hasRetryablePresenceEndpointLookup(results []presence.EndpointLookupResult) bool {
	for _, result := range results {
		if shouldRetryPresenceRouteLookup(result.Err) {
			return true
		}
	}
	return false
}

func replaceRetryablePresenceEndpointErrors(results []presence.EndpointLookupResult, err error) []presence.EndpointLookupResult {
	for i, result := range results {
		if shouldRetryPresenceRouteLookup(result.Err) {
			results[i] = presence.EndpointLookupResult{Err: err}
		}
	}
	return results
}

func (c *PresenceAuthorityClient) sleepBeforeEndpointRetry(ctx context.Context, attempt int) error {
	backoff := boundedAuthorityHandoffBackoff(
		c.routeRetryBackoff,
		defaultPresenceEndpointRetryMaxBackoff,
		attempt,
	)
	return c.sleepBeforeRouteRetryFor(ctx, backoff)
}

func nonEmptyPresenceUIDs(uids []string) []string {
	out := make([]string, 0, len(uids))
	for _, uid := range uids {
		if uid != "" {
			out = append(out, uid)
		}
	}
	return out
}

func countNonEmptyPresenceUIDs(uids []string) int {
	count := 0
	for _, uid := range uids {
		if uid != "" {
			count++
		}
	}
	return count
}

func presenceEndpointLookupOutcome(results []presence.EndpointLookupResult, indexes []int) string {
	succeeded := 0
	failed := 0
	commonFailure := ""
	record := func(index int) {
		if index < 0 || index >= len(results) {
			failed++
			commonFailure = PresenceEndpointLookupOutcomeError
			return
		}
		if results[index].Err == nil {
			succeeded++
			return
		}
		failed++
		outcome := presenceEndpointLookupErrorOutcome(results[index].Err)
		if commonFailure == "" {
			commonFailure = outcome
		} else if commonFailure != outcome {
			commonFailure = PresenceEndpointLookupOutcomeError
		}
	}
	if indexes == nil {
		for index := range results {
			record(index)
		}
	} else {
		for _, index := range indexes {
			record(index)
		}
	}
	if failed == 0 {
		return PresenceEndpointLookupOutcomeOK
	}
	if succeeded > 0 {
		return PresenceEndpointLookupOutcomePartial
	}
	if commonFailure == "" {
		return PresenceEndpointLookupOutcomeError
	}
	return commonFailure
}

func presenceEndpointLookupErrorOutcome(err error) string {
	switch {
	case errors.Is(err, errPresenceEndpointLookupPanic):
		return PresenceEndpointLookupOutcomePanic
	case errors.Is(err, context.Canceled):
		return PresenceEndpointLookupOutcomeCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return PresenceEndpointLookupOutcomeDeadline
	case errors.Is(err, authoritypresence.ErrRouteNotReady):
		return PresenceEndpointLookupOutcomeRouteNotReady
	case errors.Is(err, authoritypresence.ErrStaleRoute):
		return PresenceEndpointLookupOutcomeStaleRoute
	case errors.Is(err, authoritypresence.ErrNotLeader):
		return PresenceEndpointLookupOutcomeNotLeader
	default:
		return PresenceEndpointLookupOutcomeError
	}
}

func onePresenceRouteTarget(results []presence.RouteTargetResult) (presence.RouteTarget, error) {
	if len(results) == 0 {
		return presence.RouteTarget{}, authoritypresence.ErrRouteNotReady
	}
	target := results[0].Target
	for _, result := range results {
		if result.Err != nil {
			return presence.RouteTarget{}, result.Err
		}
		if result.Target != target {
			return presence.RouteTarget{}, fmt.Errorf("%w: refreshed UIDs no longer share one exact target", authoritypresence.ErrRouteNotReady)
		}
	}
	return target, nil
}

func (c *PresenceAuthorityClient) endpointsByExactTarget(ctx context.Context, group presence.EndpointLookupGroup) presence.EndpointLookupResult {
	if c.local == nil {
		return presence.EndpointLookupResult{Err: authoritypresence.ErrRouteNotReady}
	}
	if batch, ok := c.local.(accessnode.PresenceBatchAuthority); ok {
		routes, err := batch.EndpointsByUIDs(ctx, group.Target, group.UIDs)
		return presence.EndpointLookupResult{Routes: routes, Err: err}
	}
	var routes []presence.Route
	for _, uid := range group.UIDs {
		if uid == "" {
			continue
		}
		uidRoutes, err := c.local.EndpointsByUID(ctx, group.Target, uid)
		if err != nil {
			return presence.EndpointLookupResult{Routes: routes, Err: err}
		}
		routes = append(routes, uidRoutes...)
	}
	return presence.EndpointLookupResult{Routes: routes}
}

// TouchRoutesTo refreshes owner routes in a specific observed authority epoch.
func (c *PresenceAuthorityClient) TouchRoutesTo(ctx context.Context, target presence.RouteTarget, routes []presence.Route) error {
	if c.fullGeneration {
		return c.touchGeneration(ctx, target, routes)
	}
	authority, err := c.authorityForTarget(target)
	if err != nil {
		return err
	}
	return authority.TouchRoutes(ctx, target, routes)
}

// ApplyRouteAction applies a conflict action on the node that owns the real session.
func (c *PresenceAuthorityClient) ApplyRouteAction(ctx context.Context, action presence.RouteAction) error {
	if c == nil || c.node == nil || action.OwnerNodeID == 0 {
		return authoritypresence.ErrRouteNotReady
	}
	if action.OwnerNodeID == c.node.NodeID() {
		if c.localOwner == nil {
			return authoritypresence.ErrRouteNotReady
		}
		return c.localOwner.ApplyRouteAction(ctx, action)
	}
	if c.remote == nil {
		return authoritypresence.ErrRouteNotReady
	}
	return c.remote.ApplyRouteAction(ctx, action.OwnerNodeID, action)
}

func (c *PresenceAuthorityClient) withFreshTarget(ctx context.Context, uid string, call func(presence.RouteTarget) error) error {
	_, err := c.withFreshTargetSource(ctx, uid, call)
	return err
}

func (c *PresenceAuthorityClient) withFreshTargetSource(ctx context.Context, uid string, call func(presence.RouteTarget) error) (bool, error) {
	return c.withFreshTargetSourceAttempts(ctx, uid, defaultPresenceRouteRetryAttempts, call)
}

func (c *PresenceAuthorityClient) withFreshTargetSourceAttempts(ctx context.Context, uid string, maxAttempts int, call func(presence.RouteTarget) error) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	fromAuthority := false
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return fromAuthority, err
		}
		target, err := c.ResolveRouteTarget(uid)
		if err != nil {
			if attempt+1 < maxAttempts && shouldRetryPresenceRouteLookup(err) {
				if sleepErr := c.sleepBeforeRouteRetry(ctx); sleepErr != nil {
					return fromAuthority, sleepErr
				}
				continue
			}
			return fromAuthority, err
		}
		err = call(target)
		fromAuthority = true
		if err == nil {
			return true, nil
		}
		if attempt+1 < maxAttempts && shouldRetryPresenceRoute(err) {
			if sleepErr := c.sleepBeforeRouteRetry(ctx); sleepErr != nil {
				return true, sleepErr
			}
			continue
		}
		return true, err
	}
	return fromAuthority, authoritypresence.ErrRouteNotReady
}

func (c *PresenceAuthorityClient) sleepBeforeRouteRetry(ctx context.Context) error {
	if c == nil {
		return nil
	}
	return c.sleepBeforeRouteRetryFor(ctx, c.routeRetryBackoff)
}

func (c *PresenceAuthorityClient) sleepBeforeRouteRetryFor(ctx context.Context, backoff time.Duration) error {
	if c == nil || backoff <= 0 {
		return nil
	}
	if c.routeRetrySleep != nil {
		return c.routeRetrySleep(ctx, backoff)
	}
	timer := time.NewTimer(backoff)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *PresenceAuthorityClient) authorityForTarget(target presence.RouteTarget) (accessnode.PresenceAuthority, error) {
	if c == nil {
		return nil, authoritypresence.ErrRouteNotReady
	}
	if c.node != nil && target.LeaderNodeID == c.node.NodeID() {
		if c.local == nil {
			return nil, authoritypresence.ErrRouteNotReady
		}
		return c.local, nil
	}
	if c.remote == nil {
		return nil, authoritypresence.ErrRouteNotReady
	}
	return c.remote, nil
}

func (c *PresenceAuthorityClient) rememberPending(token presence.PendingRouteToken, ref pendingRouteRef) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending == nil {
		c.pending = make(map[presence.PendingRouteToken]pendingRouteRef)
	}
	c.pending[token] = ref
}

func (c *PresenceAuthorityClient) pendingRef(token presence.PendingRouteToken) (pendingRouteRef, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ref, ok := c.pending[token]
	return ref, ok
}

func (c *PresenceAuthorityClient) forgetPending(token presence.PendingRouteToken) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.pending, token)
}

func routeTargetFromClusterRoute(route cluster.Route) presence.RouteTarget {
	return presence.RouteTarget{
		HashSlot:       route.HashSlot,
		SlotID:         route.SlotID,
		LeaderNodeID:   route.Leader,
		LeaderTerm:     route.LeaderTerm,
		ConfigEpoch:    route.ConfigEpoch,
		RouteRevision:  route.Revision,
		AuthorityEpoch: route.AuthorityEpoch,
	}
}

func routeTargetFromClusterAuthority(authority cluster.RouteAuthority) presence.RouteTarget {
	return presence.RouteTarget{
		HashSlot:       authority.HashSlot,
		SlotID:         authority.SlotID,
		LeaderNodeID:   authority.LeaderNodeID,
		LeaderTerm:     authority.LeaderTerm,
		ConfigEpoch:    authority.ConfigEpoch,
		RouteRevision:  authority.RouteRevision,
		AuthorityEpoch: authority.AuthorityEpoch,
	}
}

func fillPresenceRouteTargetErrors(results []presence.RouteTargetResult, err error) []presence.RouteTargetResult {
	for i := range results {
		results[i].Err = err
	}
	return results
}

func fillPresenceEndpointLookupErrors(results []presence.EndpointLookupResult, indexes []int, err error) []presence.EndpointLookupResult {
	if indexes == nil {
		for i := range results {
			results[i].Err = err
		}
		return results
	}
	for _, index := range indexes {
		results[index].Err = err
	}
	return results
}

func wrapPendingToken(token presence.PendingRouteToken, uid string, c *PresenceAuthorityClient) presence.PendingRouteToken {
	return presence.PendingRouteToken(fmt.Sprintf("%p/%s/%s", c, uid, string(token)))
}

func shouldRetryPresenceRoute(err error) bool {
	if isGenerationRetryable(err) {
		return true
	}
	return errors.Is(err, authoritypresence.ErrStaleRoute) ||
		errors.Is(err, authoritypresence.ErrNotLeader)
}

func shouldRetryPresenceRouteLookup(err error) bool {
	return shouldRetryPresenceRoute(err) || errors.Is(err, authoritypresence.ErrRouteNotReady)
}

func mapPresenceRouteError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, cluster.ErrRouteNotReady), errors.Is(err, cluster.ErrNoSlotLeader):
		return fmt.Errorf("%w: %w", authoritypresence.ErrRouteNotReady, err)
	case errors.Is(err, cluster.ErrNotLeader):
		return fmt.Errorf("%w: %w", authoritypresence.ErrNotLeader, err)
	default:
		return err
	}
}
