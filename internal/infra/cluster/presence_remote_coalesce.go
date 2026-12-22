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
	maxPresenceBatchCtxFree    = 64
)

type presenceLocalTimerTokenNotifier interface {
	InstallLocalTimerNotifyToken(notify func()) (parentDone <-chan struct{}, token uint64, installed bool, alreadyDone bool)
	DetachLocalTimerNotifyToken(token uint64)
}

type presenceLocalTimerNotifier interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

type presenceCancelNotifier interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

type presenceCancelWaiter struct {
	ch     chan struct{}
	wakeFn func()
}

var presenceCancelWaiterPool = sync.Pool{
	New: func() any {
		w := &presenceCancelWaiter{ch: make(chan struct{}, 1)}
		w.wakeFn = func() {
			select {
			case w.ch <- struct{}{}:
			default:
			}
		}
		return w
	},
}

func acquirePresenceCancelWaiter() *presenceCancelWaiter {
	w := presenceCancelWaiterPool.Get().(*presenceCancelWaiter)
	select {
	case <-w.ch:
	default:
	}
	return w
}

func releasePresenceCancelWaiter(w *presenceCancelWaiter) {
	if w == nil {
		return
	}
	select {
	case <-w.ch:
	default:
	}
	presenceCancelWaiterPool.Put(w)
}

// waitRemoteCoalesceDone blocks until done closes or ctx expires/cancels.
// When ctx supports zero-allocation local-timer or cancel notification hooks
// (such as delivery's planDeadlineContext), it avoids calling ctx.Done() so
// caller contexts remain unmaterialized and recyclable.
func waitRemoteCoalesceDone(ctx context.Context, done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	default:
	}
	if lttn, ok := ctx.(presenceLocalTimerTokenNotifier); ok {
		w := acquirePresenceCancelWaiter()
		parentDone, tok, installed, alreadyDone := lttn.InstallLocalTimerNotifyToken(w.wakeFn)
		if alreadyDone {
			releasePresenceCancelWaiter(w)
			return false
		}
		if installed {
			select {
			case <-done:
				lttn.DetachLocalTimerNotifyToken(tok)
				releasePresenceCancelWaiter(w)
				return true
			case <-w.ch:
				lttn.DetachLocalTimerNotifyToken(tok)
				releasePresenceCancelWaiter(w)
				return false
			case <-parentDone:
				lttn.DetachLocalTimerNotifyToken(tok)
				releasePresenceCancelWaiter(w)
				return false
			}
		}
		releasePresenceCancelWaiter(w)
	}
	if ltn, ok := ctx.(presenceLocalTimerNotifier); ok {
		w := acquirePresenceCancelWaiter()
		parentDone, installed, alreadyDone := ltn.InstallLocalTimerNotify(w.wakeFn)
		if alreadyDone {
			releasePresenceCancelWaiter(w)
			return false
		}
		if installed {
			select {
			case <-done:
				ltn.DetachLocalTimerNotify()
				releasePresenceCancelWaiter(w)
				return true
			case <-w.ch:
				ltn.DetachLocalTimerNotify()
				releasePresenceCancelWaiter(w)
				return false
			case <-parentDone:
				ltn.DetachLocalTimerNotify()
				releasePresenceCancelWaiter(w)
				return false
			}
		}
		releasePresenceCancelWaiter(w)
	}
	if cn, ok := ctx.(presenceCancelNotifier); ok {
		w := acquirePresenceCancelWaiter()
		installed, alreadyDone := cn.InstallCancelNotify(w.wakeFn)
		if alreadyDone {
			releasePresenceCancelWaiter(w)
			return false
		}
		if installed {
			select {
			case <-done:
				cn.DetachCancelNotify()
				releasePresenceCancelWaiter(w)
				return true
			case <-w.ch:
				cn.DetachCancelNotify()
				releasePresenceCancelWaiter(w)
				return false
			}
		}
		releasePresenceCancelWaiter(w)
	}
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

// presenceRemoteBatchContext is a lightweight, instance-pooled context for
// coalesced remote presence RPCs. It supports zero-allocation
// InstallLocalTimerNotifyToken (consumed by pkg/transport Conn.callInternal)
// with lazy Done() materialization and a single reusable deadline timer that
// stays instance-scoped to PresenceAuthorityClient for testing/synctest safety.
type presenceRemoteBatchContext struct {
	mu           sync.Mutex
	deadline     time.Time
	hasDeadline  bool
	err          error
	done         chan struct{}
	doneObserved bool
	timer        *time.Timer
	timerArmed   bool
	nextTok      uint64
	slots        [2]struct {
		tok uint64
		fn  func()
	}
}

func (c *presenceRemoteBatchContext) Deadline() (time.Time, bool) {
	if !c.hasDeadline {
		return time.Time{}, false
	}
	return c.deadline, true
}

func (c *presenceRemoteBatchContext) Done() <-chan struct{} {
	c.mu.Lock()
	c.doneObserved = true
	if c.done == nil {
		c.done = make(chan struct{})
		if c.err != nil {
			close(c.done)
		} else if c.hasDeadline {
			c.ensureTimerLocked()
		}
	}
	ch := c.done
	c.mu.Unlock()
	return ch
}

func (c *presenceRemoteBatchContext) Err() error {
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	if c.hasDeadline && !time.Now().Before(c.deadline) {
		fns, n := c.finishLocked(context.DeadlineExceeded)
		c.mu.Unlock()
		for i := 0; i < n; i++ {
			fns[i]()
		}
		return context.DeadlineExceeded
	}
	c.mu.Unlock()
	return nil
}

func (c *presenceRemoteBatchContext) Value(any) any { return nil }

func (c *presenceRemoteBatchContext) InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool) {
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return nil, 0, false, true
	}
	if c.hasDeadline && !time.Now().Before(c.deadline) {
		fns, n := c.finishLocked(context.DeadlineExceeded)
		c.mu.Unlock()
		for i := 0; i < n; i++ {
			fns[i]()
		}
		return nil, 0, false, true
	}
	for i := range c.slots {
		if c.slots[i].tok == 0 {
			c.nextTok++
			tok := c.nextTok
			c.slots[i].tok = tok
			c.slots[i].fn = notify
			if c.hasDeadline {
				c.ensureTimerLocked()
			}
			// ensureTimerLocked may have synchronously expired if deadline <= now.
			if c.err != nil {
				c.slots[i].tok = 0
				c.slots[i].fn = nil
				c.mu.Unlock()
				return nil, 0, false, true
			}
			c.mu.Unlock()
			return nil, tok, true, false
		}
	}
	c.mu.Unlock()
	return nil, 0, false, false
}

func (c *presenceRemoteBatchContext) DetachLocalTimerNotifyToken(tok uint64) {
	if tok == 0 {
		return
	}
	c.mu.Lock()
	for i := range c.slots {
		if c.slots[i].tok == tok {
			c.slots[i].tok = 0
			c.slots[i].fn = nil
			break
		}
	}
	c.mu.Unlock()
}

func (c *presenceRemoteBatchContext) ensureTimerLocked() {
	if c.timerArmed || !c.hasDeadline || c.err != nil {
		return
	}
	rem := time.Until(c.deadline)
	if rem <= 0 {
		c.finishLocked(context.DeadlineExceeded)
		return
	}
	c.timerArmed = true
	if c.timer == nil {
		c.timer = time.AfterFunc(rem, c.onTimer)
	} else {
		c.timer.Reset(rem)
	}
}

func (c *presenceRemoteBatchContext) onTimer() {
	c.mu.Lock()
	if c.err != nil || !c.timerArmed || !c.hasDeadline {
		c.mu.Unlock()
		return
	}
	if rem := time.Until(c.deadline); rem > 0 {
		c.timer.Reset(rem)
		c.mu.Unlock()
		return
	}
	c.timerArmed = false
	fns, n := c.finishLocked(context.DeadlineExceeded)
	c.mu.Unlock()
	for i := 0; i < n; i++ {
		fns[i]()
	}
}

func (c *presenceRemoteBatchContext) finishLocked(err error) ([2]func(), int) {
	var fns [2]func()
	if c.err != nil {
		return fns, 0
	}
	c.err = err
	if c.timerArmed && c.timer != nil {
		c.timer.Stop()
		c.timerArmed = false
	}
	n := 0
	for i := range c.slots {
		if c.slots[i].fn != nil {
			fns[n] = c.slots[i].fn
			n++
			c.slots[i].fn = nil
			c.slots[i].tok = 0
		}
	}
	if c.done != nil {
		close(c.done)
	}
	return fns, n
}

func (c *presenceRemoteBatchContext) cancel(err error) {
	c.mu.Lock()
	fns, n := c.finishLocked(err)
	c.mu.Unlock()
	for i := 0; i < n; i++ {
		fns[i]()
	}
}

func (c *PresenceAuthorityClient) acquireRemoteBatchCtx(hasDeadline bool, deadline time.Time) *presenceRemoteBatchContext {
	var bc *presenceRemoteBatchContext
	c.remotePeersMu.Lock()
	if n := len(c.remoteBatchCtxFree); n > 0 {
		bc = c.remoteBatchCtxFree[n-1]
		c.remoteBatchCtxFree[n-1] = nil
		c.remoteBatchCtxFree = c.remoteBatchCtxFree[:n-1]
	}
	c.remotePeersMu.Unlock()
	if bc == nil {
		bc = &presenceRemoteBatchContext{}
	}
	bc.hasDeadline = hasDeadline
	bc.deadline = deadline
	bc.err = nil
	bc.doneObserved = false
	bc.timerArmed = false
	return bc
}

func (c *PresenceAuthorityClient) releaseRemoteBatchCtx(bc *presenceRemoteBatchContext, retired bool) {
	if bc == nil {
		return
	}
	bc.mu.Lock()
	timerStoppedCleanly := true
	if bc.timerArmed && bc.timer != nil {
		timerStoppedCleanly = bc.timer.Stop()
		bc.timerArmed = false
	}
	recyclable := !retired &&
		timerStoppedCleanly &&
		!bc.doneObserved &&
		bc.err == nil &&
		bc.slots[0].tok == 0 &&
		bc.slots[1].tok == 0
	if recyclable {
		bc.hasDeadline = false
		bc.deadline = time.Time{}
	}
	bc.mu.Unlock()
	if !recyclable {
		return
	}
	c.remotePeersMu.Lock()
	if !c.remoteCoalesceClosed && len(c.remoteBatchCtxFree) < maxPresenceBatchCtxFree {
		c.remoteBatchCtxFree = append(c.remoteBatchCtxFree, bc)
	}
	c.remotePeersMu.Unlock()
}

type presenceRemotePeerCoalescer struct {
	leaderNodeID uint64

	// batchPool is instance-scoped per peer so pooled per-member signal channels
	// stay inside the owning PresenceAuthorityClient / testing/synctest bubble.
	batchPool sync.Pool

	mu                 sync.Mutex
	closed             bool
	inflight           int
	lastBatchCoalesced bool
	nextEligibleAt     time.Time
	collecting         *presenceRemoteCoalesceBatch
	flushTimer         *time.Timer
	flushTimerArmed    bool
	collectDeadline    time.Time
}

type presenceRemoteCoalesceMember struct {
	ctx        context.Context
	groups     []presence.EndpointLookupGroup
	items      int
	groupStart int
	groupEnd   int
	canceled   bool
	// done is a buffered capacity-1 wake channel preallocated once for inline
	// members and drained/reused across pooled presenceRemoteCoalesceBatch lifecycles.
	done chan struct{}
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

const presenceRemoteBatchScratchFreelistSlots = 32

var presenceRemoteBatchScratchFreelist struct {
	mu    sync.Mutex
	items [presenceRemoteBatchScratchFreelistSlots]*presenceRemoteBatchScratch
	count int
}

func presenceRemoteScratchCap(want, minCap, maxCap int) int {
	if want <= 0 {
		return 0
	}
	if want > maxCap {
		return want
	}
	n := minCap
	if n < 1 {
		n = 1
	}
	for n < want {
		n *= 2
	}
	if n > maxCap {
		return maxCap
	}
	return n
}

func getPresenceRemoteBatchScratch() *presenceRemoteBatchScratch {
	presenceRemoteBatchScratchFreelist.mu.Lock()
	if presenceRemoteBatchScratchFreelist.count > 0 {
		presenceRemoteBatchScratchFreelist.count--
		s := presenceRemoteBatchScratchFreelist.items[presenceRemoteBatchScratchFreelist.count]
		presenceRemoteBatchScratchFreelist.items[presenceRemoteBatchScratchFreelist.count] = nil
		presenceRemoteBatchScratchFreelist.mu.Unlock()
		return s
	}
	presenceRemoteBatchScratchFreelist.mu.Unlock()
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
	presenceRemoteBatchScratchFreelist.mu.Lock()
	if presenceRemoteBatchScratchFreelist.count < presenceRemoteBatchScratchFreelistSlots {
		presenceRemoteBatchScratchFreelist.items[presenceRemoteBatchScratchFreelist.count] = s
		presenceRemoteBatchScratchFreelist.count++
		presenceRemoteBatchScratchFreelist.mu.Unlock()
		return
	}
	presenceRemoteBatchScratchFreelist.mu.Unlock()
	presenceRemoteBatchScratchPool.Put(s)
}

type presenceRemoteCoalesceBatch struct {
	peer         *presenceRemotePeerCoalescer
	leaderNodeID uint64

	// Guarded by peer.mu.
	membersInline    [presenceRemoteBatchMaxWaiters]presenceRemoteCoalesceMember
	membersPtrInline [presenceRemoteBatchMaxWaiters]*presenceRemoteCoalesceMember
	members          []*presenceRemoteCoalesceMember
	liveMembers      int
	totalGroups      int
	totalUIDs        int
	sealed           bool
	finished         bool
	allCanceled      bool

	// Written strictly before signaling member done / dispatch; read-only afterward.
	inlineOwner *presenceRemoteCoalesceMember
	batchCtx    *presenceRemoteBatchContext
	scratch     *presenceRemoteBatchScratch
	batchGroups []presence.EndpointLookupGroup
	results     []presence.EndpointLookupResult
	err         error
	panicked    bool

	// Reference count across the worker and live members for scratch & batch return.
	refs atomic.Int32
}

func acquirePresenceRemoteCoalesceBatch(peer *presenceRemotePeerCoalescer, leaderNodeID uint64) *presenceRemoteCoalesceBatch {
	var b *presenceRemoteCoalesceBatch
	if peer != nil {
		if v := peer.batchPool.Get(); v != nil {
			b = v.(*presenceRemoteCoalesceBatch)
		}
	}
	if b == nil {
		b = &presenceRemoteCoalesceBatch{}
		for i := range b.membersInline {
			b.membersInline[i].done = make(chan struct{}, 1)
		}
	}
	b.peer = peer
	b.leaderNodeID = leaderNodeID
	b.members = b.membersPtrInline[:0]
	b.liveMembers = 0
	b.totalGroups = 0
	b.totalUIDs = 0
	b.sealed = false
	b.finished = false
	b.allCanceled = false
	b.inlineOwner = nil
	b.batchCtx = nil
	b.scratch = nil
	b.batchGroups = nil
	b.results = nil
	b.err = nil
	b.panicked = false
	b.refs.Store(0)
	return b
}

// signalMembers wakes every member registered on this sealed batch. Each member's
// done channel is buffered with capacity 1 and drained in releaseRef once the
// final reference drops to zero, so signaling is non-blocking and race-free.
func (b *presenceRemoteCoalesceBatch) signalMembers() {
	for _, m := range b.members {
		select {
		case m.done <- struct{}{}:
		default:
		}
	}
}

func (b *presenceRemoteCoalesceBatch) releaseRef() {
	if b.refs.Add(-1) == 0 {
		peer := b.peer
		s := b.scratch
		b.scratch = nil
		putPresenceRemoteBatchScratch(s)
		usedInline := len(b.members)
		if usedInline > len(b.membersInline) {
			usedInline = len(b.membersInline)
		}
		for i := 0; i < usedInline; i++ {
			ch := b.membersInline[i].done
			if ch != nil {
				select {
				case <-ch:
				default:
				}
			}
			b.membersInline[i] = presenceRemoteCoalesceMember{done: ch}
		}
		clear(b.membersPtrInline[:usedInline])
		b.members = nil
		b.peer = nil
		b.inlineOwner = nil
		b.batchCtx = nil
		b.batchGroups = nil
		b.results = nil
		b.err = nil
		b.panicked = false
		if peer != nil {
			peer.batchPool.Put(b)
		}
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
	freeCtxs := c.remoteBatchCtxFree
	c.remoteBatchCtxFree = nil
	c.remotePeersMu.Unlock()

	for _, bc := range freeCtxs {
		if bc == nil {
			continue
		}
		bc.mu.Lock()
		if bc.timer != nil {
			bc.timer.Stop()
			bc.timerArmed = false
		}
		bc.mu.Unlock()
	}

	now := time.Now()
	for _, peer := range peers {
		peer.mu.Lock()
		peer.closed = true
		if peer.flushTimer != nil {
			peer.flushTimer.Stop()
			peer.flushTimerArmed = false
		}
		b := peer.collecting
		var dispatch *presenceRemoteCoalesceBatch
		if b != nil && !b.sealed {
			dispatch = c.sealRemoteCoalesceBatchLocked(peer, b, now, 0)
		}
		peer.mu.Unlock()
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

func (c *PresenceAuthorityClient) armPeerFlushTimerLocked(peer *presenceRemotePeerCoalescer, now time.Time, delay time.Duration) {
	if delay <= 0 {
		delay = time.Nanosecond
	}
	peer.collectDeadline = now.Add(delay)
	peer.flushTimerArmed = true
	if peer.flushTimer == nil {
		peer.flushTimer = time.AfterFunc(delay, func() {
			c.onPeerFlushTimer(peer)
		})
	} else {
		peer.flushTimer.Reset(delay)
	}
}

func (c *PresenceAuthorityClient) stopPeerFlushTimerLocked(peer *presenceRemotePeerCoalescer) {
	if peer.flushTimerArmed && peer.flushTimer != nil {
		peer.flushTimer.Stop()
		peer.flushTimerArmed = false
	}
}

func (c *PresenceAuthorityClient) onPeerFlushTimer(peer *presenceRemotePeerCoalescer) {
	window := c.effectiveRemoteCoalesceWindow()
	peer.mu.Lock()
	if peer.closed || !peer.flushTimerArmed || peer.collecting == nil || peer.collecting.sealed {
		peer.mu.Unlock()
		return
	}
	now := time.Now()
	if rem := peer.collectDeadline.Sub(now); rem > 0 {
		peer.flushTimer.Reset(rem)
		peer.mu.Unlock()
		return
	}
	peer.flushTimerArmed = false
	dispatch := c.sealRemoteCoalesceBatchLocked(peer, peer.collecting, now, window)
	peer.mu.Unlock()
	if dispatch != nil {
		c.dispatchRemoteCoalesceBatch(dispatch)
	}
}

// sealRemoteCoalesceBatchLocked seals b under peer.mu.
// Caller must dispatch the returned batch (if non-nil) after releasing peer.mu.
func (c *PresenceAuthorityClient) sealRemoteCoalesceBatchLocked(
	peer *presenceRemotePeerCoalescer,
	b *presenceRemoteCoalesceBatch,
	now time.Time,
	window time.Duration,
) *presenceRemoteCoalesceBatch {
	if b.sealed {
		return nil
	}
	b.sealed = true
	if peer.collecting == b {
		peer.collecting = nil
		c.stopPeerFlushTimerLocked(peer)
	}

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
		b.refs.Store(1)
		b.releaseRef()
		return nil
	}
	if liveCount == 1 {
		b.inlineOwner = soleLive
		b.refs.Store(1)
		peer.inflight++
		peer.lastBatchCoalesced = false
		select {
		case soleLive.done <- struct{}{}:
		default:
		}
		return nil
	}

	// Build a detached scratch copy of all live groups and UID slices while
	// peer.mu is held so a subsequent mid-flight caller cancellation cannot
	// race on recycled caller buffers.
	scratch := getPresenceRemoteBatchScratch()
	if cap(scratch.groups) < totalGroups {
		scratch.groups = make([]presence.EndpointLookupGroup, 0, presenceRemoteScratchCap(totalGroups, 32, maxPooledRemoteBatchGroups))
	} else {
		scratch.groups = scratch.groups[:0]
	}
	if cap(scratch.uids) < totalUIDs {
		scratch.uids = make([]string, 0, presenceRemoteScratchCap(totalUIDs, 64, maxPooledRemoteBatchUIDs))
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

	batchHasDeadline := !noDeadline && hasDeadline
	if !batchHasDeadline {
		maxDeadline = time.Time{}
	}
	b.batchCtx = c.acquireRemoteBatchCtx(batchHasDeadline, maxDeadline)
	b.scratch = scratch
	b.batchGroups = scratch.groups
	b.refs.Store(int32(liveCount + 1))

	peer.inflight++
	peer.lastBatchCoalesced = true
	if window > 0 {
		peer.nextEligibleAt = now.Add(window)
	}
	return b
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
		b.peer.mu.Lock()
		b.finished = true
		retired := b.allCanceled
		bc := b.batchCtx
		b.batchCtx = nil
		if b.peer.inflight > 0 {
			b.peer.inflight--
		}
		b.peer.mu.Unlock()
		c.releaseRemoteBatchCtx(bc, retired)
		b.signalMembers()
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
	if ctxErr == nil {
		ctxErr = context.Canceled
	}
	var (
		cancelBatchCtx *presenceRemoteBatchContext
		releaseRef     bool
	)
	peer.mu.Lock()
	if !b.sealed {
		member.canceled = true
		b.liveMembers--
		b.totalGroups -= len(member.groups)
		b.totalUIDs -= member.items
		if b.liveMembers == 0 && peer.collecting == b {
			peer.collecting = nil
			c.stopPeerFlushTimerLocked(peer)
			b.sealed = true
			b.finished = true
			b.refs.Store(1)
			releaseRef = true
		}
	} else if b.inlineOwner == member {
		member.canceled = true
		if peer.inflight > 0 {
			peer.inflight--
		}
		releaseRef = true
	} else {
		member.canceled = true
		b.liveMembers--
		if b.liveMembers == 0 && !b.finished {
			b.allCanceled = true
			cancelBatchCtx = b.batchCtx
		}
		releaseRef = true
	}
	peer.mu.Unlock()

	if cancelBatchCtx != nil {
		cancelBatchCtx.cancel(context.Canceled)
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
		dispatchCurrent  *presenceRemoteCoalesceBatch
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
		dispatchExisting = c.sealRemoteCoalesceBatchLocked(peer, b, now, window)
		b = nil
	}
	openedNew := false
	if b == nil {
		b = acquirePresenceRemoteCoalesceBatch(peer, leaderNodeID)
		peer.collecting = b
		openedNew = true
	}
	var member *presenceRemoteCoalesceMember
	var doneCh chan struct{}
	if idx := len(b.members); idx < len(b.membersInline) {
		member = &b.membersInline[idx]
		doneCh = member.done
		if doneCh == nil {
			doneCh = make(chan struct{}, 1)
		}
		*member = presenceRemoteCoalesceMember{
			ctx:    ctx,
			groups: groups,
			items:  items,
			done:   doneCh,
		}
	} else {
		doneCh = make(chan struct{}, 1)
		member = &presenceRemoteCoalesceMember{
			ctx:    ctx,
			groups: groups,
			items:  items,
			done:   doneCh,
		}
	}
	b.members = append(b.members, member)
	b.liveMembers++
	b.totalGroups += len(groups)
	b.totalUIDs += items

	if len(b.members) >= maxWaiters || b.totalGroups >= maxGroups || b.totalUIDs >= maxUIDs {
		dispatchCurrent = c.sealRemoteCoalesceBatchLocked(peer, b, now, window)
	} else if openedNew || !peer.flushTimerArmed {
		delay := window
		if peer.lastBatchCoalesced && now.Before(peer.nextEligibleAt) {
			if rem := peer.nextEligibleAt.Sub(now); rem < delay {
				delay = rem
			}
		}
		c.armPeerFlushTimerLocked(peer, now, delay)
	}
	peer.mu.Unlock()

	if dispatchExisting != nil {
		c.dispatchRemoteCoalesceBatch(dispatchExisting)
	}
	if dispatchCurrent != nil {
		c.dispatchRemoteCoalesceBatch(dispatchCurrent)
	}

	if !waitRemoteCoalesceDone(ctx, doneCh) {
		return c.cancelRemoteCoalesceMember(peer, b, member, dstRoutes, ctx.Err())
	}

	if b.inlineOwner == member {
		b.releaseRef()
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
