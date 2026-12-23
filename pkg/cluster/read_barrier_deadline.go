package cluster

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	readBarrierDeadlineActive   uint32 = 0
	readBarrierDeadlineCanceled uint32 = 1
	readBarrierDeadlineExpired  uint32 = 2

	readBarrierDeadlineUnarmed uint32 = 0
	readBarrierDeadlineArming  uint32 = 1
	readBarrierDeadlineReady   uint32 = 2

	parentWatchNone         uint8 = 0
	parentWatchToken        uint8 = 1
	parentWatchLocalTimer   uint8 = 2
	parentWatchCancelNotify uint8 = 3
	parentWatchFallbackDone uint8 = 4
	parentWatchBackground   uint8 = 5

	maxReadBarrierDeadlineTimers   = 512
	maxReadBarrierDeadlineContexts = 1024
)

var closedReadBarrierDeadlineDone = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

type readBarrierLocalTimerTokenNotifier interface {
	InstallLocalTimerNotifyToken(notify func()) (parentDone <-chan struct{}, token uint64, installed bool, alreadyDone bool)
	DetachLocalTimerNotifyToken(token uint64)
}

type readBarrierLocalTimerNotifier interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

type readBarrierCancelNotifier interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

type readBarrierNotifySlot struct {
	token uint64
	fn    func()
}

// readBarrierDeadlineTimer wraps one reusable time.AfterFunc timer owned by a
// readBarrierDeadlinePool. It is recycled only when timer.Stop() returns true
// so no concurrent firing can observe a reassigned context.
type readBarrierDeadlineTimer struct {
	mu     sync.Mutex
	t      *time.Timer
	target *readBarrierDeadlineContext
}

func (pt *readBarrierDeadlineTimer) arm(target *readBarrierDeadlineContext, d time.Duration) {
	pt.mu.Lock()
	pt.target = target
	if pt.t == nil {
		pt.t = time.AfterFunc(d, pt.fire)
	} else {
		pt.t.Reset(d)
	}
	pt.mu.Unlock()
}

func (pt *readBarrierDeadlineTimer) disarm() bool {
	pt.mu.Lock()
	stopped := pt.t != nil && pt.t.Stop()
	pt.target = nil
	pt.mu.Unlock()
	return stopped
}

func (pt *readBarrierDeadlineTimer) stopForClose() {
	pt.mu.Lock()
	if pt.t != nil {
		pt.t.Stop()
	}
	pt.target = nil
	pt.mu.Unlock()
}

func (pt *readBarrierDeadlineTimer) fire() {
	pt.mu.Lock()
	target := pt.target
	pt.target = nil
	pt.mu.Unlock()
	if target != nil {
		target.terminate(readBarrierDeadlineExpired, false)
	}
}

// readBarrierDeadlinePool is a Node-scoped pool of readBarrierDeadlineContext
// and timer instances so ReadSlotBarrier and ReadSlotBarriersInto avoid
// context.WithTimeout, context.propagateCancel goroutines, and Done() channel
// allocations while preserving per-Node isolation (including inside
// testing/synctest bubbles).
type readBarrierDeadlinePool struct {
	mu     sync.Mutex
	closed bool
	timers []*readBarrierDeadlineTimer
	ctxs   []*readBarrierDeadlineContext
}

func (p *readBarrierDeadlinePool) open() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = false
	p.mu.Unlock()
}

func (p *readBarrierDeadlinePool) close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.closed = true
	timers := p.timers
	p.timers = nil
	p.ctxs = nil
	p.mu.Unlock()
	for _, pt := range timers {
		if pt != nil {
			pt.stopForClose()
		}
	}
}

func (p *readBarrierDeadlinePool) acquire(parent context.Context, deadline time.Time) *readBarrierDeadlineContext {
	if parent == nil {
		parent = context.Background()
	}
	var (
		dc   *readBarrierDeadlineContext
		pool *readBarrierDeadlinePool
	)
	if p != nil {
		p.mu.Lock()
		if !p.closed {
			pool = p
			if n := len(p.ctxs); n > 0 {
				dc = p.ctxs[n-1]
				p.ctxs[n-1] = nil
				p.ctxs = p.ctxs[:n-1]
			}
		}
		p.mu.Unlock()
	}
	if dc == nil {
		dc = &readBarrierDeadlineContext{}
		dc.cancelFromParentFn = dc.cancelFromParent
	}
	dc.pool = pool
	dc.parent = parent
	dc.deadline = deadline
	dc.armedState.Store(readBarrierDeadlineUnarmed)
	dc.doneObserved.Store(false)
	if parent.Err() != nil {
		dc.state.Store(readBarrierDeadlineCanceled)
	} else if !time.Now().Before(deadline) {
		dc.state.Store(readBarrierDeadlineExpired)
	} else {
		dc.state.Store(readBarrierDeadlineActive)
	}
	return dc
}

func (p *readBarrierDeadlinePool) putContext(c *readBarrierDeadlineContext) {
	if p == nil || c == nil {
		return
	}
	p.mu.Lock()
	if !p.closed && len(p.ctxs) < maxReadBarrierDeadlineContexts {
		p.ctxs = append(p.ctxs, c)
	}
	p.mu.Unlock()
}

func (p *readBarrierDeadlinePool) getTimer() *readBarrierDeadlineTimer {
	if p == nil {
		return &readBarrierDeadlineTimer{}
	}
	p.mu.Lock()
	if !p.closed {
		if n := len(p.timers); n > 0 {
			pt := p.timers[n-1]
			p.timers[n-1] = nil
			p.timers = p.timers[:n-1]
			p.mu.Unlock()
			return pt
		}
	}
	p.mu.Unlock()
	return &readBarrierDeadlineTimer{}
}

func (p *readBarrierDeadlinePool) releaseTimer(pt *readBarrierDeadlineTimer) {
	_ = p.releaseTimerAndReport(pt)
}

func (p *readBarrierDeadlinePool) releaseTimerAndReport(pt *readBarrierDeadlineTimer) bool {
	if pt == nil {
		return true
	}
	if !pt.disarm() {
		return false
	}
	if p == nil {
		pt.stopForClose()
		return true
	}
	p.mu.Lock()
	if !p.closed && len(p.timers) < maxReadBarrierDeadlineTimers {
		p.timers = append(p.timers, pt)
		p.mu.Unlock()
		return true
	}
	p.mu.Unlock()
	pt.stopForClose()
	return true
}

// readBarrierDeadlineContext bounds one local Slot ReadBarrier(s) call to
// readSlotBarrierTimeout independently of a longer caller deadline while
// chaining parent cancellation through InstallLocalTimerNotifyToken,
// InstallLocalTimerNotify, or InstallCancelNotify without materializing
// parent.Done() or breaking upstream context recycling.
type readBarrierDeadlineContext struct {
	pool         *readBarrierDeadlinePool
	parent       context.Context
	deadline     time.Time
	state        atomic.Uint32
	armedState   atomic.Uint32
	doneObserved atomic.Bool

	// parentAttachMu serializes attaching and detaching the single parent watch
	// outside c.mu. Lock order is strictly parentAttachMu -> {c.mu, parent.mu}.
	parentAttachMu sync.Mutex

	mu                    sync.Mutex
	done                  chan struct{}
	closed                bool
	timer                 *readBarrierDeadlineTimer
	stopParent            func() bool
	parentWatchKind       uint8
	parentDone            <-chan struct{}
	parentTTN             readBarrierLocalTimerTokenNotifier
	parentToken           uint64
	parentLTN             readBarrierLocalTimerNotifier
	parentCN              readBarrierCancelNotifier
	cancelFromParentFn    func()
	nextToken             uint64
	legacyLocalTimerToken uint64
	legacyCancelToken     uint64
	notifiesInline        [4]readBarrierNotifySlot
	notifiesCount         int
	notifiesOverflow      []readBarrierNotifySlot
}

type detachedParentWatch struct {
	kind  uint8
	ttn   readBarrierLocalTimerTokenNotifier
	token uint64
	ltn   readBarrierLocalTimerNotifier
	cn    readBarrierCancelNotifier
}

func (w detachedParentWatch) detach() {
	switch w.kind {
	case parentWatchToken:
		if w.ttn != nil {
			w.ttn.DetachLocalTimerNotifyToken(w.token)
		}
	case parentWatchLocalTimer:
		if w.ltn != nil {
			w.ltn.DetachLocalTimerNotify()
		}
	case parentWatchCancelNotify:
		if w.cn != nil {
			w.cn.DetachCancelNotify()
		}
	}
}

func (c *readBarrierDeadlineContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

func (c *readBarrierDeadlineContext) Value(key any) any {
	return c.parent.Value(key)
}

// LocalTimerParent exposes the parent context so downstream layers can inspect
// parent ownership without materializing Done().
func (c *readBarrierDeadlineContext) LocalTimerParent() context.Context {
	return c.parent
}

func (c *readBarrierDeadlineContext) Err() error {
	switch c.state.Load() {
	case readBarrierDeadlineExpired:
		return context.DeadlineExceeded
	case readBarrierDeadlineCanceled:
		if err := c.parent.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	if err := c.parent.Err(); err != nil {
		c.state.CompareAndSwap(readBarrierDeadlineActive, readBarrierDeadlineCanceled)
		return err
	}
	if !time.Now().Before(c.deadline) {
		c.state.CompareAndSwap(readBarrierDeadlineActive, readBarrierDeadlineExpired)
		return context.DeadlineExceeded
	}
	return nil
}

func (c *readBarrierDeadlineContext) insertNotifyLocked(notify func()) uint64 {
	c.nextToken++
	tok := c.nextToken
	entry := readBarrierNotifySlot{token: tok, fn: notify}
	if c.notifiesCount < len(c.notifiesInline) {
		c.notifiesInline[c.notifiesCount] = entry
		c.notifiesCount++
		return tok
	}
	c.notifiesOverflow = append(c.notifiesOverflow, entry)
	return tok
}

func (c *readBarrierDeadlineContext) removeNotifyLocked(token uint64) {
	if token == 0 {
		return
	}
	for i := 0; i < c.notifiesCount; i++ {
		if c.notifiesInline[i].token == token {
			last := c.notifiesCount - 1
			c.notifiesInline[i] = c.notifiesInline[last]
			c.notifiesInline[last] = readBarrierNotifySlot{}
			c.notifiesCount = last
			return
		}
	}
	for i := range c.notifiesOverflow {
		if c.notifiesOverflow[i].token == token {
			last := len(c.notifiesOverflow) - 1
			c.notifiesOverflow[i] = c.notifiesOverflow[last]
			c.notifiesOverflow[last] = readBarrierNotifySlot{}
			c.notifiesOverflow = c.notifiesOverflow[:last]
			return
		}
	}
}

func (c *readBarrierDeadlineContext) totalNotifiesLocked() int {
	return c.notifiesCount + len(c.notifiesOverflow)
}

func (c *readBarrierDeadlineContext) popParentWatchLocked() detachedParentWatch {
	w := detachedParentWatch{
		kind:  c.parentWatchKind,
		ttn:   c.parentTTN,
		token: c.parentToken,
		ltn:   c.parentLTN,
		cn:    c.parentCN,
	}
	c.parentWatchKind = parentWatchNone
	c.parentDone = nil
	c.parentTTN = nil
	c.parentToken = 0
	c.parentLTN = nil
	c.parentCN = nil
	return w
}

// ensureParentWatch attaches at most one parent cancellation subscription in
// strict priority order without holding c.mu while calling c.parent methods:
//  1. InstallLocalTimerNotifyToken (e.g. *slotproxy.cohortExecContext)
//  2. InstallLocalTimerNotify      (e.g. *forwardDeadlineContext)
//  3. InstallCancelNotify          (e.g. *rpc.serviceExecContext)
//  4. parent.Done() fallback (no context.AfterFunc unless needCallback is true)
func (c *readBarrierDeadlineContext) ensureParentWatch(needCallback bool) (parentDone <-chan struct{}, alreadyDone bool) {
	c.parentAttachMu.Lock()
	defer c.parentAttachMu.Unlock()

	c.mu.Lock()
	if c.state.Load() != readBarrierDeadlineActive {
		c.mu.Unlock()
		return nil, true
	}
	if c.parentWatchKind != parentWatchNone {
		pDone := c.parentDone
		needAfter := needCallback && pDone != nil && c.stopParent == nil
		c.mu.Unlock()
		if needAfter {
			c.installAfterFuncLockedAttach()
		}
		return pDone, false
	}
	cancelFn := c.cancelFromParentFn
	parent := c.parent
	c.mu.Unlock()

	var (
		watchKind uint8
		pDone     <-chan struct{}
		pTTN      readBarrierLocalTimerTokenNotifier
		pTok      uint64
		pLTN      readBarrierLocalTimerNotifier
		pCN       readBarrierCancelNotifier
	)

	if ttn, ok := parent.(readBarrierLocalTimerTokenNotifier); ok {
		gpDone, tok, installed, pAlreadyDone := ttn.InstallLocalTimerNotifyToken(cancelFn)
		if pAlreadyDone {
			c.terminate(readBarrierDeadlineCanceled, true)
			return nil, true
		}
		if installed {
			watchKind = parentWatchToken
			pDone = gpDone
			pTTN = ttn
			pTok = tok
		}
	}
	if watchKind == parentWatchNone {
		if ltn, ok := parent.(readBarrierLocalTimerNotifier); ok {
			gpDone, installed, pAlreadyDone := ltn.InstallLocalTimerNotify(cancelFn)
			if pAlreadyDone {
				c.terminate(readBarrierDeadlineCanceled, true)
				return nil, true
			}
			if installed {
				watchKind = parentWatchLocalTimer
				pDone = gpDone
				pLTN = ltn
			}
		}
	}
	if watchKind == parentWatchNone {
		if cn, ok := parent.(readBarrierCancelNotifier); ok {
			installed, pAlreadyDone := cn.InstallCancelNotify(cancelFn)
			if pAlreadyDone {
				c.terminate(readBarrierDeadlineCanceled, true)
				return nil, true
			}
			if installed {
				watchKind = parentWatchCancelNotify
				pDone = nil
				pCN = cn
			}
		}
	}
	if watchKind == parentWatchNone {
		pDone = parent.Done()
		if pDone == nil {
			watchKind = parentWatchBackground
		} else {
			watchKind = parentWatchFallbackDone
		}
	}

	c.mu.Lock()
	if c.state.Load() != readBarrierDeadlineActive || (c.totalNotifiesLocked() == 0 && c.done == nil) {
		wasDone := c.state.Load() != readBarrierDeadlineActive
		c.mu.Unlock()
		detachedParentWatch{
			kind:  watchKind,
			ttn:   pTTN,
			token: pTok,
			ltn:   pLTN,
			cn:    pCN,
		}.detach()
		return nil, wasDone
	}
	c.parentWatchKind = watchKind
	c.parentDone = pDone
	c.parentTTN = pTTN
	c.parentToken = pTok
	c.parentLTN = pLTN
	c.parentCN = pCN
	needAfter := needCallback && pDone != nil && c.stopParent == nil
	c.mu.Unlock()

	if needAfter {
		c.installAfterFuncLockedAttach()
	}
	return pDone, false
}

// installAfterFuncLockedAttach must be called while holding c.parentAttachMu
// and NOT holding c.mu.
func (c *readBarrierDeadlineContext) installAfterFuncLockedAttach() {
	stop := context.AfterFunc(c.parent, c.cancelFromParentFn)
	c.mu.Lock()
	if c.state.Load() != readBarrierDeadlineActive || c.stopParent != nil || (c.totalNotifiesLocked() == 0 && c.done == nil) {
		c.mu.Unlock()
		stop()
		return
	}
	c.stopParent = stop
	c.mu.Unlock()
}

func (c *readBarrierDeadlineContext) detachParentWatchIfIdle() {
	c.parentAttachMu.Lock()
	c.mu.Lock()
	var w detachedParentWatch
	if c.totalNotifiesLocked() == 0 && c.done == nil && c.parentWatchKind != parentWatchNone {
		w = c.popParentWatchLocked()
	}
	c.mu.Unlock()
	w.detach()
	c.parentAttachMu.Unlock()
}

func (c *readBarrierDeadlineContext) Done() <-chan struct{} {
	c.doneObserved.Store(true)
	if c.state.Load() != readBarrierDeadlineActive {
		return closedReadBarrierDeadlineDone
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(readBarrierDeadlineActive, readBarrierDeadlineCanceled)
		return closedReadBarrierDeadlineDone
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(readBarrierDeadlineActive, readBarrierDeadlineExpired)
		return closedReadBarrierDeadlineDone
	}
	c.mu.Lock()
	if c.done != nil {
		done := c.done
		c.mu.Unlock()
		return done
	}
	if c.armedState.Load() == readBarrierDeadlineUnarmed {
		c.armedState.Store(readBarrierDeadlineArming)
	}
	if c.state.Load() != readBarrierDeadlineActive {
		c.done = closedReadBarrierDeadlineDone
		c.closed = true
		c.armedState.Store(readBarrierDeadlineReady)
		c.mu.Unlock()
		return closedReadBarrierDeadlineDone
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	done := make(chan struct{})
	c.done = done
	c.armedState.Store(readBarrierDeadlineReady)
	needParentAttach := c.parentWatchKind == parentWatchNone || (c.parentDone != nil && c.stopParent == nil)
	c.mu.Unlock()

	if needParentAttach {
		_, _ = c.ensureParentWatch(true)
	}
	return done
}

// InstallLocalTimerNotifyToken registers one independent non-blocking wake
// callback without allocating a Done() channel or calling parent.Done() when
// parent supports InstallLocalTimerNotifyToken, InstallLocalTimerNotify, or
// InstallCancelNotify.
func (c *readBarrierDeadlineContext) InstallLocalTimerNotifyToken(notify func()) (parentDone <-chan struct{}, token uint64, installed bool, alreadyDone bool) {
	if notify == nil {
		return nil, 0, false, false
	}
	if c.state.Load() != readBarrierDeadlineActive {
		return nil, 0, false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(readBarrierDeadlineActive, readBarrierDeadlineCanceled)
		return nil, 0, false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(readBarrierDeadlineActive, readBarrierDeadlineExpired)
		return nil, 0, false, true
	}
	c.mu.Lock()
	if c.armedState.Load() == readBarrierDeadlineUnarmed {
		c.armedState.Store(readBarrierDeadlineArming)
	}
	if c.state.Load() != readBarrierDeadlineActive {
		c.mu.Unlock()
		return nil, 0, false, true
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	tok := c.insertNotifyLocked(notify)
	hasWatch := c.parentWatchKind != parentWatchNone
	pDone := c.parentDone
	c.armedState.Store(readBarrierDeadlineReady)
	c.mu.Unlock()

	if hasWatch {
		return pDone, tok, true, false
	}
	pDone, parentAlreadyDone := c.ensureParentWatch(false)
	if parentAlreadyDone {
		c.mu.Lock()
		c.removeNotifyLocked(tok)
		c.mu.Unlock()
		return nil, 0, false, true
	}
	return pDone, tok, true, false
}

// DetachLocalTimerNotifyToken unregisters one token wake callback under c.mu
// and detaches the shared parent watch once no active waiters remain.
func (c *readBarrierDeadlineContext) DetachLocalTimerNotifyToken(token uint64) {
	if token == 0 {
		return
	}
	c.mu.Lock()
	c.removeNotifyLocked(token)
	shouldDetachParent := c.totalNotifiesLocked() == 0 && c.done == nil && c.parentWatchKind != parentWatchNone
	c.mu.Unlock()
	if shouldDetachParent {
		c.detachParentWatchIfIdle()
	}
}

// InstallLocalTimerNotify provides single-slot local-timer notification backed
// by InstallLocalTimerNotifyToken.
func (c *readBarrierDeadlineContext) InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool) {
	if notify == nil {
		return nil, false, false
	}
	if c.state.Load() != readBarrierDeadlineActive {
		return nil, false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(readBarrierDeadlineActive, readBarrierDeadlineCanceled)
		return nil, false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(readBarrierDeadlineActive, readBarrierDeadlineExpired)
		return nil, false, true
	}
	c.mu.Lock()
	if c.legacyLocalTimerToken != 0 {
		c.mu.Unlock()
		return nil, false, false
	}
	if c.armedState.Load() == readBarrierDeadlineUnarmed {
		c.armedState.Store(readBarrierDeadlineArming)
	}
	if c.state.Load() != readBarrierDeadlineActive {
		c.mu.Unlock()
		return nil, false, true
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	tok := c.insertNotifyLocked(notify)
	c.legacyLocalTimerToken = tok
	hasWatch := c.parentWatchKind != parentWatchNone
	pDone := c.parentDone
	c.armedState.Store(readBarrierDeadlineReady)
	c.mu.Unlock()

	if hasWatch {
		return pDone, true, false
	}
	pDone, parentAlreadyDone := c.ensureParentWatch(false)
	if parentAlreadyDone {
		c.mu.Lock()
		if c.legacyLocalTimerToken == tok {
			c.legacyLocalTimerToken = 0
		}
		c.removeNotifyLocked(tok)
		c.mu.Unlock()
		return nil, false, true
	}
	return pDone, true, false
}

// DetachLocalTimerNotify unregisters the legacy single-slot local-timer wake
// callback and detaches the parent watch when idle.
func (c *readBarrierDeadlineContext) DetachLocalTimerNotify() {
	c.mu.Lock()
	tok := c.legacyLocalTimerToken
	c.legacyLocalTimerToken = 0
	c.removeNotifyLocked(tok)
	shouldDetachParent := c.totalNotifiesLocked() == 0 && c.done == nil && c.parentWatchKind != parentWatchNone
	c.mu.Unlock()
	if shouldDetachParent {
		c.detachParentWatchIfIdle()
	}
}

// InstallCancelNotify registers one non-blocking wake callback for both local
// deadline expiry and parent cancellation without allocating a Done() channel.
func (c *readBarrierDeadlineContext) InstallCancelNotify(notify func()) (installed bool, alreadyDone bool) {
	if notify == nil {
		return false, false
	}
	if c.state.Load() != readBarrierDeadlineActive {
		return false, true
	}
	if c.parent.Err() != nil {
		c.state.CompareAndSwap(readBarrierDeadlineActive, readBarrierDeadlineCanceled)
		return false, true
	}
	remaining := time.Until(c.deadline)
	if remaining <= 0 {
		c.state.CompareAndSwap(readBarrierDeadlineActive, readBarrierDeadlineExpired)
		return false, true
	}
	c.mu.Lock()
	if c.legacyCancelToken != 0 {
		c.mu.Unlock()
		return false, false
	}
	if c.armedState.Load() == readBarrierDeadlineUnarmed {
		c.armedState.Store(readBarrierDeadlineArming)
	}
	if c.state.Load() != readBarrierDeadlineActive {
		c.mu.Unlock()
		return false, true
	}
	if c.timer == nil {
		pt := c.pool.getTimer()
		c.timer = pt
		pt.arm(c, remaining)
	}
	tok := c.insertNotifyLocked(notify)
	c.legacyCancelToken = tok
	needParentAttach := c.parentWatchKind == parentWatchNone || (c.parentDone != nil && c.stopParent == nil)
	c.armedState.Store(readBarrierDeadlineReady)
	c.mu.Unlock()

	if needParentAttach {
		_, parentAlreadyDone := c.ensureParentWatch(true)
		if parentAlreadyDone {
			c.mu.Lock()
			if c.legacyCancelToken == tok {
				c.legacyCancelToken = 0
			}
			c.removeNotifyLocked(tok)
			c.mu.Unlock()
			return false, true
		}
	}
	return true, false
}

// DetachCancelNotify unregisters the single-slot cancel-notify wake callback
// and detaches the parent watch when idle.
func (c *readBarrierDeadlineContext) DetachCancelNotify() {
	c.mu.Lock()
	tok := c.legacyCancelToken
	c.legacyCancelToken = 0
	c.removeNotifyLocked(tok)
	shouldDetachParent := c.totalNotifiesLocked() == 0 && c.done == nil && c.parentWatchKind != parentWatchNone
	c.mu.Unlock()
	if shouldDetachParent {
		c.detachParentWatchIfIdle()
	}
}

// release cancels c and returns it to its readBarrierDeadlinePool only when it
// finished cleanly with no Done() observation, live non-canceled parent before
// deadline, no remaining hooks, and clean timer disarming. Any other state
// retires c permanently so late readers continue observing a terminal Context.
func (c *readBarrierDeadlineContext) release() {
	if c == nil {
		return
	}
	if c.pool == nil || c.doneObserved.Load() || c.parent.Err() != nil || !time.Now().Before(c.deadline) {
		c.terminate(readBarrierDeadlineCanceled, false)
		return
	}
	if !c.state.CompareAndSwap(readBarrierDeadlineActive, readBarrierDeadlineCanceled) {
		c.terminate(readBarrierDeadlineCanceled, false)
		return
	}
	if c.armedState.Load() == readBarrierDeadlineUnarmed {
		if c.doneObserved.Load() || c.parent.Err() != nil || !time.Now().Before(c.deadline) {
			return
		}
		pool := c.pool
		c.pool = nil
		c.parent = nil
		c.deadline = time.Time{}
		c.state.Store(readBarrierDeadlineActive)
		pool.putContext(c)
		return
	}
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	stopParent := c.stopParent
	c.stopParent = nil
	parentWatch := c.popParentWatchLocked()
	var inlineNotifies [4]readBarrierNotifySlot
	nInline := c.notifiesCount
	for i := 0; i < nInline; i++ {
		inlineNotifies[i] = c.notifiesInline[i]
		c.notifiesInline[i] = readBarrierNotifySlot{}
	}
	c.notifiesCount = 0
	overflow := c.notifiesOverflow
	c.notifiesOverflow = nil
	c.legacyLocalTimerToken = 0
	c.legacyCancelToken = 0
	canRecycle := !c.doneObserved.Load() &&
		c.done == nil &&
		!c.closed &&
		stopParent == nil &&
		parentWatch.kind == parentWatchNone &&
		nInline == 0 &&
		len(overflow) == 0 &&
		c.parent.Err() == nil &&
		time.Now().Before(c.deadline)
	for i := 0; i < nInline; i++ {
		if inlineNotifies[i].fn != nil {
			inlineNotifies[i].fn()
		}
	}
	for i := range overflow {
		if overflow[i].fn != nil {
			overflow[i].fn()
		}
	}
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()

	parentWatch.detach()
	if stopParent != nil {
		stopParent()
	}
	timerClean := c.pool.releaseTimerAndReport(pt)
	if canRecycle && timerClean && !c.doneObserved.Load() && c.parent.Err() == nil {
		pool := c.pool
		c.pool = nil
		c.parent = nil
		c.deadline = time.Time{}
		c.nextToken = 0
		c.armedState.Store(readBarrierDeadlineUnarmed)
		c.state.Store(readBarrierDeadlineActive)
		pool.putContext(c)
	}
}

func (c *readBarrierDeadlineContext) cancelFromParent() {
	c.terminate(readBarrierDeadlineCanceled, true)
}

func (c *readBarrierDeadlineContext) terminate(next uint32, fromParent bool) {
	c.state.CompareAndSwap(readBarrierDeadlineActive, next)
	if c.armedState.Load() == readBarrierDeadlineUnarmed {
		return
	}
	c.mu.Lock()
	pt := c.timer
	c.timer = nil
	stopParent := c.stopParent
	c.stopParent = nil
	parentWatch := c.popParentWatchLocked()
	var inlineNotifies [4]readBarrierNotifySlot
	nInline := c.notifiesCount
	for i := 0; i < nInline; i++ {
		inlineNotifies[i] = c.notifiesInline[i]
		c.notifiesInline[i] = readBarrierNotifySlot{}
	}
	c.notifiesCount = 0
	overflow := c.notifiesOverflow
	c.notifiesOverflow = nil
	c.legacyLocalTimerToken = 0
	c.legacyCancelToken = 0
	for i := 0; i < nInline; i++ {
		if inlineNotifies[i].fn != nil {
			inlineNotifies[i].fn()
		}
	}
	for i := range overflow {
		if overflow[i].fn != nil {
			overflow[i].fn()
		}
	}
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	c.mu.Unlock()

	if !fromParent {
		parentWatch.detach()
	}
	if stopParent != nil {
		stopParent()
	}
	if pt != nil {
		c.pool.releaseTimer(pt)
	}
}
