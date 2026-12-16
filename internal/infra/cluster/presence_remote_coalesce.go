package cluster

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	authoritypresence "github.com/WuKongIM/WuKongIM/internal/runtime/presence"
	"github.com/WuKongIM/WuKongIM/internal/usecase/presence"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
)

const (
	// defaultPresenceRemoteCoalesceWindow bounds the adaptive per-peer
	// collection window for concurrent remote EndpointsByTargetsInto RPCs.
	// Idle or single-goroutine sequential callers bypass this window at 0 ms.
	defaultPresenceRemoteCoalesceWindow = 4 * time.Millisecond
	// presenceRemoteBatchMaxGroups bounds coalesced groups well below the
	// presence RPC pooled scratch (512) and wire collection cap (4096).
	presenceRemoteBatchMaxGroups = 128
	// presenceRemoteBatchMaxUIDs bounds coalesced UIDs well below the
	// presence RPC pooled scratch (1024) and wire collection cap (4096).
	presenceRemoteBatchMaxUIDs = 256
	// presenceRemoteBatchMaxWaiters caps concurrent callers sharing one wave.
	presenceRemoteBatchMaxWaiters = 32

	maxPooledRemoteBatchGroups = 256
	maxPooledRemoteBatchUIDs   = 512
	maxPooledRemoteBatchRoutes = 1024
)

type presenceRemotePeerCoalescer struct {
	leaderNodeID uint64

	mu                 sync.Mutex
	closed             bool
	inflight           int
	lastBatchCoalesced bool
	nextEligibleAt     time.Time
	collecting         *presenceRemoteCoalesceBatch
}

type presenceRemoteCoalesceMember struct {
	ctx        context.Context
	groups     []presence.EndpointLookupGroup
	items      int
	groupStart int
	groupEnd   int
	canceled   bool
}

type presenceRemoteBatchScratch struct {
	groups  []presence.EndpointLookupGroup
	uids    []string
	results []presence.EndpointLookupResult
	routes  []presence.Route
}

var presenceRemoteBatchScratchPool = sync.Pool{
	New: func() any {
		return &presenceRemoteBatchScratch{
			groups:  make([]presence.EndpointLookupGroup, 0, 32),
			uids:    make([]string, 0, 64),
			results: make([]presence.EndpointLookupResult, 0, 32),
			routes:  make([]presence.Route, 0, 64),
		}
	},
}

func getPresenceRemoteBatchScratch() *presenceRemoteBatchScratch {
	return presenceRemoteBatchScratchPool.Get().(*presenceRemoteBatchScratch)
}

func putPresenceRemoteBatchScratch(s *presenceRemoteBatchScratch) {
	if s == nil {
		return
	}
	clear(s.groups[:cap(s.groups)])
	if cap(s.groups) > maxPooledRemoteBatchGroups {
		s.groups = nil
	} else {
		s.groups = s.groups[:0]
	}
	clear(s.uids[:cap(s.uids)])
	if cap(s.uids) > maxPooledRemoteBatchUIDs {
		s.uids = nil
	} else {
		s.uids = s.uids[:0]
	}
	clear(s.results[:cap(s.results)])
	if cap(s.results) > maxPooledRemoteBatchGroups {
		s.results = nil
	} else {
		s.results = s.results[:0]
	}
	clear(s.routes[:cap(s.routes)])
	if cap(s.routes) > maxPooledRemoteBatchRoutes {
		s.routes = nil
	} else {
		s.routes = s.routes[:0]
	}
	presenceRemoteBatchScratchPool.Put(s)
}

type presenceRemoteCoalesceBatch struct {
	peer         *presenceRemotePeerCoalescer
	leaderNodeID uint64
	done         chan struct{}

	// Guarded by peer.mu.
	members     []*presenceRemoteCoalesceMember
	liveMembers int
	totalGroups int
	totalUIDs   int
	sealed      bool
	finished    bool
	timer       *time.Timer

	// Written strictly before close(done) / dispatch; read-only afterward.
	inlineOwner *presenceRemoteCoalesceMember
	batchCtx    context.Context
	cancelBatch context.CancelFunc
	scratch     *presenceRemoteBatchScratch
	batchGroups []presence.EndpointLookupGroup
	results     []presence.EndpointLookupResult
	err         error
	panicked    bool

	// Reference count across the worker and live members for scratch return.
	refs atomic.Int32
}

func newPresenceRemoteCoalesceBatch(peer *presenceRemotePeerCoalescer, leaderNodeID uint64) *presenceRemoteCoalesceBatch {
	return &presenceRemoteCoalesceBatch{
		peer:         peer,
		leaderNodeID: leaderNodeID,
		done:         make(chan struct{}),
		members:      make([]*presenceRemoteCoalesceMember, 0, 8),
	}
}

func (b *presenceRemoteCoalesceBatch) releaseRef() {
	if b.refs.Add(-1) == 0 {
		s := b.scratch
		b.scratch = nil
		putPresenceRemoteBatchScratch(s)
	}
}

func (c *PresenceAuthorityClient) effectiveRemoteCoalesceWindow() time.Duration {
	if c.remoteCoalesceWindow < 0 {
		return 0
	}
	if c.remoteCoalesceWindow > 0 {
		return c.remoteCoalesceWindow
	}
	return defaultPresenceRemoteCoalesceWindow
}

func (c *PresenceAuthorityClient) effectiveRemoteCoalesceLimits() (maxGroups, maxUIDs, maxWaiters int) {
	maxGroups = c.remoteCoalesceMaxGroups
	if maxGroups <= 0 {
		maxGroups = presenceRemoteBatchMaxGroups
	}
	maxUIDs = c.remoteCoalesceMaxUIDs
	if maxUIDs <= 0 {
		maxUIDs = presenceRemoteBatchMaxUIDs
	}
	maxWaiters = c.remoteCoalesceMaxWaiters
	if maxWaiters <= 0 {
		maxWaiters = presenceRemoteBatchMaxWaiters
	}
	return maxGroups, maxUIDs, maxWaiters
}

func (c *PresenceAuthorityClient) remotePeerCoalescer(leaderNodeID uint64) (*presenceRemotePeerCoalescer, bool) {
	c.remotePeersMu.Lock()
	defer c.remotePeersMu.Unlock()
	if c.remoteCoalesceClosed {
		return nil, true
	}
	if c.remotePeers == nil {
		c.remotePeers = make(map[uint64]*presenceRemotePeerCoalescer, 4)
	}
	peer := c.remotePeers[leaderNodeID]
	if peer == nil {
		peer = &presenceRemotePeerCoalescer{leaderNodeID: leaderNodeID}
		c.remotePeers[leaderNodeID] = peer
	}
	return peer, false
}

func (c *PresenceAuthorityClient) closeRemoteCoalescers() {
	c.remotePeersMu.Lock()
	if c.remoteCoalesceClosed {
		c.remotePeersMu.Unlock()
		return
	}
	c.remoteCoalesceClosed = true
	peers := make([]*presenceRemotePeerCoalescer, 0, len(c.remotePeers))
	for _, peer := range c.remotePeers {
		peers = append(peers, peer)
	}
	c.remotePeersMu.Unlock()

	now := time.Now()
	for _, peer := range peers {
		peer.mu.Lock()
		peer.closed = true
		b := peer.collecting
		var dispatch *presenceRemoteCoalesceBatch
		var stopTimer *time.Timer
		if b != nil && !b.sealed {
			dispatch, stopTimer = c.sealRemoteCoalesceBatchLocked(peer, b, now, 0)
		}
		peer.mu.Unlock()
		if stopTimer != nil {
			stopTimer.Stop()
		}
		if dispatch != nil {
			c.dispatchRemoteCoalesceBatch(dispatch)
		}
	}
}

func (c *PresenceAuthorityClient) finishRemotePeerInflight(peer *presenceRemotePeerCoalescer) {
	if peer == nil {
		return
	}
	peer.mu.Lock()
	if peer.inflight > 0 {
		peer.inflight--
	}
	peer.mu.Unlock()
}

// sealRemoteCoalesceBatchLocked seals b under peer.mu.
// Caller must stop the returned timer (if non-nil) and dispatch the returned
// batch (if non-nil) after releasing peer.mu.
func (c *PresenceAuthorityClient) sealRemoteCoalesceBatchLocked(
	peer *presenceRemotePeerCoalescer,
	b *presenceRemoteCoalesceBatch,
	now time.Time,
	window time.Duration,
) (*presenceRemoteCoalesceBatch, *time.Timer) {
	if b.sealed {
		return nil, nil
	}
	b.sealed = true
	if peer.collecting == b {
		peer.collecting = nil
	}
	timer := b.timer
	b.timer = nil

	liveCount := 0
	var soleLive *presenceRemoteCoalesceMember
	totalGroups := 0
	totalUIDs := 0
	for _, m := range b.members {
		if m.canceled {
			continue
		}
		liveCount++
		soleLive = m
		totalGroups += len(m.groups)
		for _, g := range m.groups {
			totalUIDs += len(g.UIDs)
		}
	}
	if liveCount == 0 {
		b.finished = true
		close(b.done)
		return nil, timer
	}
	if liveCount == 1 {
		b.inlineOwner = soleLive
		peer.inflight++
		peer.lastBatchCoalesced = false
		close(b.done)
		return nil, timer
	}

	// Build a detached scratch copy of all live groups and UID slices while
	// peer.mu is held so a subsequent mid-flight caller cancellation cannot
	// race on recycled caller buffers.
	scratch := getPresenceRemoteBatchScratch()
	if cap(scratch.groups) < totalGroups {
		scratch.groups = make([]presence.EndpointLookupGroup, 0, totalGroups)
	} else {
		scratch.groups = scratch.groups[:0]
	}
	if cap(scratch.uids) < totalUIDs {
		scratch.uids = make([]string, 0, totalUIDs)
	} else {
		scratch.uids = scratch.uids[:0]
	}

	var (
		hasDeadline bool
		noDeadline  bool
		maxDeadline time.Time
	)
	for _, m := range b.members {
		if m.canceled {
			continue
		}
		m.groupStart = len(scratch.groups)
		for _, g := range m.groups {
			uidStart := len(scratch.uids)
			scratch.uids = append(scratch.uids, g.UIDs...)
			uidEnd := len(scratch.uids)
			scratch.groups = append(scratch.groups, presence.EndpointLookupGroup{
				Target: g.Target,
				UIDs:   scratch.uids[uidStart:uidEnd:uidEnd],
			})
		}
		m.groupEnd = len(scratch.groups)

		if dl, ok := m.ctx.Deadline(); ok {
			if !hasDeadline || dl.After(maxDeadline) {
				maxDeadline = dl
				hasDeadline = true
			}
		} else {
			noDeadline = true
		}
	}

	var (
		batchCtx    context.Context
		cancelBatch context.CancelFunc
	)
	if !noDeadline && hasDeadline {
		batchCtx, cancelBatch = context.WithDeadline(context.Background(), maxDeadline)
	} else {
		batchCtx, cancelBatch = context.WithCancel(context.Background())
	}

	b.scratch = scratch
	b.batchGroups = scratch.groups
	b.batchCtx = batchCtx
	b.cancelBatch = cancelBatch
	b.refs.Store(int32(liveCount + 1))

	peer.inflight++
	peer.lastBatchCoalesced = true
	if window > 0 {
		peer.nextEligibleAt = now.Add(window)
	}
	return b, timer
}

func (c *PresenceAuthorityClient) flushRemoteCoalesceBatch(peer *presenceRemotePeerCoalescer, b *presenceRemoteCoalesceBatch) {
	window := c.effectiveRemoteCoalesceWindow()
	peer.mu.Lock()
	if peer.collecting != b || b.sealed {
		peer.mu.Unlock()
		return
	}
	dispatch, timer := c.sealRemoteCoalesceBatchLocked(peer, b, time.Now(), window)
	peer.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	if dispatch != nil {
		c.dispatchRemoteCoalesceBatch(dispatch)
	}
}

func (c *PresenceAuthorityClient) dispatchRemoteCoalesceBatch(b *presenceRemoteCoalesceBatch) {
	task := presenceBucketTask{remoteBatch: b}
	c.bucketPoolMu.Lock()
	if c.bucketPoolClosed {
		c.bucketWorkerWG.Add(1)
		c.bucketPoolMu.Unlock()
		goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskPresenceBatchResolve, func() {
			defer c.bucketWorkerWG.Done()
			c.executeRemoteCoalesceBatch(b)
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

	select {
	case taskCh <- task:
		return
	default:
	}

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

	c.bucketPoolMu.Lock()
	c.bucketWorkerWG.Add(1)
	c.bucketPoolMu.Unlock()
	goruntimeregistry.SafeGo(nil, goruntimeregistry.TaskPresenceBatchResolve, func() {
		defer c.bucketWorkerWG.Done()
		c.executeRemoteCoalesceBatch(b)
	})
}

func (c *PresenceAuthorityClient) executeRemoteCoalesceBatch(b *presenceRemoteCoalesceBatch) {
	defer func() {
		if recover() != nil {
			b.panicked = true
			b.err = errPresenceEndpointLookupPanic
		}
		if b.cancelBatch != nil {
			b.cancelBatch()
		}
		b.peer.mu.Lock()
		b.finished = true
		if b.peer.inflight > 0 {
			b.peer.inflight--
		}
		b.peer.mu.Unlock()
		close(b.done)
		b.releaseRef()
	}()

	remoteResults, remoteRoutes, err := c.remote.EndpointsByTargetsInto(
		b.batchCtx,
		b.leaderNodeID,
		b.batchGroups,
		b.scratch.results[:0],
		b.scratch.routes[:0],
	)
	b.scratch.results = remoteResults
	b.scratch.routes = remoteRoutes
	if err != nil {
		b.err = err
		return
	}
	if len(remoteResults) != len(b.batchGroups) {
		b.err = fmt.Errorf("%w: aligned endpoint result count %d does not match group count %d",
			authoritypresence.ErrRouteNotReady, len(remoteResults), len(b.batchGroups))
		return
	}
	b.results = remoteResults
}

func (c *PresenceAuthorityClient) cancelRemoteCoalesceMember(
	peer *presenceRemotePeerCoalescer,
	b *presenceRemoteCoalesceBatch,
	member *presenceRemoteCoalesceMember,
	dstRoutes []presence.Route,
	ctxErr error,
) ([]presence.EndpointLookupResult, []presence.Route, error) {
	var (
		stopTimer   *time.Timer
		cancelBatch context.CancelFunc
		releaseRef  bool
	)
	peer.mu.Lock()
	if !b.sealed {
		member.canceled = true
		b.liveMembers--
		b.totalGroups -= len(member.groups)
		b.totalUIDs -= member.items
		if b.liveMembers == 0 && peer.collecting == b {
			peer.collecting = nil
			b.sealed = true
			b.finished = true
			stopTimer = b.timer
			b.timer = nil
			close(b.done)
		}
	} else if b.inlineOwner == member {
		member.canceled = true
		if peer.inflight > 0 {
			peer.inflight--
		}
	} else {
		member.canceled = true
		b.liveMembers--
		if b.liveMembers == 0 && !b.finished {
			cancelBatch = b.cancelBatch
		}
		releaseRef = true
	}
	peer.mu.Unlock()

	if stopTimer != nil {
		stopTimer.Stop()
	}
	if cancelBatch != nil {
		cancelBatch()
	}
	if releaseRef {
		b.releaseRef()
	}
	return nil, dstRoutes[:0], ctxErr
}

// callRemoteEndpointsByTargetsInto routes one remote leader's exact-target
// lookup through per-peer adaptive micro-coalescing. Idle and sequential
// callers execute inline at 0 ms with zero extra allocations; concurrent
// callers targeting the same peer share a bounded wire RPC.
func (c *PresenceAuthorityClient) callRemoteEndpointsByTargetsInto(
	ctx context.Context,
	leaderNodeID uint64,
	groups []presence.EndpointLookupGroup,
	items int,
	dstResults []presence.EndpointLookupResult,
	dstRoutes []presence.Route,
) ([]presence.EndpointLookupResult, []presence.Route, error) {
	if err := ctx.Err(); err != nil {
		return nil, dstRoutes[:0], err
	}
	if c.remote == nil {
		return nil, dstRoutes[:0], authoritypresence.ErrRouteNotReady
	}
	window := c.effectiveRemoteCoalesceWindow()
	if window <= 0 {
		return c.remote.EndpointsByTargetsInto(ctx, leaderNodeID, groups, dstResults, dstRoutes)
	}
	peer, closed := c.remotePeerCoalescer(leaderNodeID)
	if closed || peer == nil {
		return c.remote.EndpointsByTargetsInto(ctx, leaderNodeID, groups, dstResults, dstRoutes)
	}

	maxGroups, maxUIDs, maxWaiters := c.effectiveRemoteCoalesceLimits()
	if len(groups) >= maxGroups || items >= maxUIDs {
		peer.mu.Lock()
		peer.inflight++
		peer.mu.Unlock()
		defer c.finishRemotePeerInflight(peer)
		return c.remote.EndpointsByTargetsInto(ctx, leaderNodeID, groups, dstResults, dstRoutes)
	}

	now := time.Now()
	var (
		dispatchExisting *presenceRemoteCoalesceBatch
		stopExisting     *time.Timer
		dispatchCurrent  *presenceRemoteCoalesceBatch
		stopCurrent      *time.Timer
	)

	peer.mu.Lock()
	if peer.closed {
		peer.mu.Unlock()
		return c.remote.EndpointsByTargetsInto(ctx, leaderNodeID, groups, dstResults, dstRoutes)
	}
	if peer.inflight == 0 && peer.collecting == nil && (!peer.lastBatchCoalesced || !now.Before(peer.nextEligibleAt)) {
		peer.inflight++
		peer.lastBatchCoalesced = false
		peer.mu.Unlock()
		defer c.finishRemotePeerInflight(peer)
		return c.remote.EndpointsByTargetsInto(ctx, leaderNodeID, groups, dstResults, dstRoutes)
	}

	b := peer.collecting
	if b != nil && (b.totalGroups+len(groups) > maxGroups || b.totalUIDs+items > maxUIDs || len(b.members)+1 > maxWaiters) {
		dispatchExisting, stopExisting = c.sealRemoteCoalesceBatchLocked(peer, b, now, window)
		b = nil
	}
	if b == nil {
		b = newPresenceRemoteCoalesceBatch(peer, leaderNodeID)
		peer.collecting = b
	}
	member := &presenceRemoteCoalesceMember{
		ctx:    ctx,
		groups: groups,
		items:  items,
	}
	b.members = append(b.members, member)
	b.liveMembers++
	b.totalGroups += len(groups)
	b.totalUIDs += items

	if len(b.members) >= maxWaiters || b.totalGroups >= maxGroups || b.totalUIDs >= maxUIDs {
		dispatchCurrent, stopCurrent = c.sealRemoteCoalesceBatchLocked(peer, b, now, window)
	} else if b.timer == nil {
		delay := window
		if peer.lastBatchCoalesced && now.Before(peer.nextEligibleAt) {
			if rem := peer.nextEligibleAt.Sub(now); rem < delay {
				delay = rem
			}
		}
		if delay <= 0 {
			delay = time.Nanosecond
		}
		batch := b
		b.timer = time.AfterFunc(delay, func() {
			c.flushRemoteCoalesceBatch(peer, batch)
		})
	}
	peer.mu.Unlock()

	if stopExisting != nil {
		stopExisting.Stop()
	}
	if dispatchExisting != nil {
		c.dispatchRemoteCoalesceBatch(dispatchExisting)
	}
	if stopCurrent != nil {
		stopCurrent.Stop()
	}
	if dispatchCurrent != nil {
		c.dispatchRemoteCoalesceBatch(dispatchCurrent)
	}

	select {
	case <-b.done:
	case <-ctx.Done():
		return c.cancelRemoteCoalesceMember(peer, b, member, dstRoutes, ctx.Err())
	}

	if b.inlineOwner == member {
		defer c.finishRemotePeerInflight(peer)
		if err := ctx.Err(); err != nil {
			return nil, dstRoutes[:0], err
		}
		return c.remote.EndpointsByTargetsInto(ctx, leaderNodeID, groups, dstResults, dstRoutes)
	}

	defer b.releaseRef()
	if b.panicked {
		return nil, dstRoutes[:0], errPresenceEndpointLookupPanic
	}
	if b.err != nil {
		return nil, dstRoutes[:0], b.err
	}

	slice := b.results[member.groupStart:member.groupEnd]
	outResults := reusePresenceResultsSlice(dstResults, len(slice))
	totalRoutes := 0
	for i := range slice {
		totalRoutes += len(slice[i].Routes)
	}
	outRoutes := dstRoutes[:0]
	if cap(outRoutes) < totalRoutes {
		outRoutes = make([]presence.Route, 0, totalRoutes)
	}
	for i, r := range slice {
		if r.Err != nil {
			outResults[i] = presence.EndpointLookupResult{Err: r.Err}
			continue
		}
		if len(r.Routes) == 0 {
			outResults[i] = presence.EndpointLookupResult{}
			continue
		}
		start := len(outRoutes)
		outRoutes = append(outRoutes, r.Routes...)
		end := len(outRoutes)
		outResults[i] = presence.EndpointLookupResult{Routes: outRoutes[start:end:end]}
	}
	return outResults, outRoutes, nil
}
