package channelappend

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const (
	routerAllCtxActive   uint32 = 0
	routerAllCtxCanceled uint32 = 1

	routerAllCtxUnarmed uint32 = 0
	routerAllCtxArming  uint32 = 1
	routerAllCtxReady   uint32 = 2
)

var closedRouterAllCtxDone = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

var preCanceledRouterAllCtx = func() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}()

type routerLocalTimerParentAccessor interface {
	LocalTimerParent() context.Context
}

type routerWatchedItem struct {
	ctx      context.Context
	deadline time.Time
}

// routerAllItemsCtx implements context.Context for a multi-item router batch
// that remains live until either explicit cancel() or every grouped item has
// terminated. Watchers are armed lazily only when Done(), InstallCancelNotify,
// or InstallLocalTimerNotify is called, avoiding per-call channel/timer/closure
// allocations on synchronous authority-cache hits and preserving item-level
// sendDeadlineContext pool recycling.
type routerAllItemsCtx struct {
	state        atomic.Uint32
	armedState   atomic.Uint32
	doneObserved atomic.Bool
	dirtyCleanup atomic.Bool

	noAutoCancel bool
	items        []routerWatchedItem
	inlineItems  [8]routerWatchedItem

	onItemWakeFn func()
	cancelFn     context.CancelFunc

	mu           sync.Mutex
	arming       bool
	done         chan struct{}
	closed       bool
	notify       func()
	attachedLCNs []appendLocalTimerCancelNotifier
	stops        []func() bool
	timers       []*time.Timer
	inlineLCNs   [8]appendLocalTimerCancelNotifier
	inlineStops  [8]func() bool
	inlineTimers [8]*time.Timer
}

var routerAllItemsCtxPool sync.Pool

func getRouterAllItemsCtx() *routerAllItemsCtx {
	if raw := routerAllItemsCtxPool.Get(); raw != nil {
		return raw.(*routerAllItemsCtx)
	}
	c := &routerAllItemsCtx{}
	c.onItemWakeFn = c.onItemWake
	c.cancelFn = c.cancel
	return c
}

func acquireRouterAllItemsCtx(items []SendBatchItem) (*routerAllItemsCtx, context.CancelFunc) {
	c := getRouterAllItemsCtx()
	if len(items) <= len(c.inlineItems) {
		c.items = c.inlineItems[:len(items)]
	} else {
		c.items = make([]routerWatchedItem, len(items))
	}
	for i := range items {
		ctx := items[i].Context
		if ctx == nil {
			ctx = context.Background()
		}
		c.items[i] = routerWatchedItem{ctx: ctx, deadline: items[i].Deadline}
	}
	c.initScannedState()
	return c, c.cancelFn
}

func acquireRouterAllItemsCtxForIndexes(items []SendBatchItem, indexes []int) (*routerAllItemsCtx, context.CancelFunc) {
	c := getRouterAllItemsCtx()
	if len(indexes) <= len(c.inlineItems) {
		c.items = c.inlineItems[:len(indexes)]
	} else {
		c.items = make([]routerWatchedItem, len(indexes))
	}
	for i, index := range indexes {
		ctx := items[index].Context
		if ctx == nil {
			ctx = context.Background()
		}
		c.items[i] = routerWatchedItem{ctx: ctx, deadline: items[index].Deadline}
	}
	c.initScannedState()
	return c, c.cancelFn
}

func (c *routerAllItemsCtx) initScannedState() {
	c.armedState.Store(routerAllCtxUnarmed)
	c.doneObserved.Store(false)
	c.dirtyCleanup.Store(false)
	c.noAutoCancel = false

	now := time.Time{}
	allTerminal := true
	for i := range c.items {
		w := c.items[i]
		if !routerWatchedItemHasTerminalSignal(w) {
			c.noAutoCancel = true
			allTerminal = false
			break
		}
		if allTerminal {
			if now.IsZero() && !w.deadline.IsZero() {
				now = time.Now()
			}
			if routerWatchedItemErr(w, now) == nil {
				allTerminal = false
			}
		}
	}
	if !c.noAutoCancel && allTerminal {
		c.state.Store(routerAllCtxCanceled)
	} else {
		c.state.Store(routerAllCtxActive)
	}
}

func routerWatchedItemHasTerminalSignal(w routerWatchedItem) bool {
	if !w.deadline.IsZero() {
		return true
	}
	if w.ctx != nil {
		if _, ok := w.ctx.Deadline(); ok {
			return true
		}
		return w.ctx.Done() != nil
	}
	return false
}

func routerWatchedItemErr(w routerWatchedItem, now time.Time) error {
	if w.ctx != nil {
		if err := w.ctx.Err(); err != nil {
			return err
		}
	}
	if !w.deadline.IsZero() {
		if now.IsZero() {
			now = time.Now()
		}
		if !now.Before(w.deadline) {
			return context.DeadlineExceeded
		}
	}
	return nil
}

func (c *routerAllItemsCtx) allItemsTerminal(now time.Time) bool {
	for i := range c.items {
		if routerWatchedItemErr(c.items[i], now) == nil {
			return false
		}
	}
	return true
}

func (c *routerAllItemsCtx) Deadline() (time.Time, bool) {
	return time.Time{}, false
}

func (c *routerAllItemsCtx) Value(any) any {
	return nil
}

func (c *routerAllItemsCtx) Err() error {
	if c.state.Load() != routerAllCtxActive {
		return context.Canceled
	}
	if !c.noAutoCancel && c.allItemsTerminal(time.Time{}) {
		c.state.CompareAndSwap(routerAllCtxActive, routerAllCtxCanceled)
		return context.Canceled
	}
	return nil
}

func (c *routerAllItemsCtx) Done() <-chan struct{} {
	c.doneObserved.Store(true)
	if c.Err() != nil {
		return closedRouterAllCtxDone
	}
	c.mu.Lock()
	if c.done != nil {
		done := c.done
		c.mu.Unlock()
		return done
	}
	if c.state.Load() != routerAllCtxActive {
		c.done = closedRouterAllCtxDone
		c.closed = true
		c.armedState.Store(routerAllCtxReady)
		c.mu.Unlock()
		return closedRouterAllCtxDone
	}
	done := make(chan struct{})
	c.done = done
	if c.noAutoCancel {
		c.armedState.Store(routerAllCtxReady)
		c.mu.Unlock()
		return done
	}
	needAttach := !c.arming && len(c.attachedLCNs) == 0 && len(c.stops) == 0 && len(c.timers) == 0
	if needAttach {
		c.arming = true
		c.armedState.Store(routerAllCtxArming)
	}
	c.mu.Unlock()
	if !needAttach {
		return done
	}

	lcns, stops, timers, allDone := c.attachWatchersOutsideLock()
	if allDone {
		c.terminate()
		return done
	}
	c.mu.Lock()
	c.arming = false
	if c.state.Load() != routerAllCtxActive {
		c.armedState.Store(routerAllCtxReady)
		c.mu.Unlock()
		c.detachResourcesOutsideLock(lcns, stops, timers)
		return done
	}
	c.storeResourcesLocked(lcns, stops, timers)
	c.armedState.Store(routerAllCtxReady)
	c.mu.Unlock()
	return done
}

// InstallLocalTimerNotify attaches zero-allocation item deadline watchers when
// every grouped item exposes InstallLocalTimerNotify without an earlier explicit
// item.Deadline and shares one parent Done() channel (or when auto-cancel is
// disabled). Callers must pair a true installed return with DetachLocalTimerNotify.
func (c *routerAllItemsCtx) InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool) {
	if notify == nil {
		return nil, false, false
	}
	if c.Err() != nil {
		return nil, false, true
	}
	if c.noAutoCancel {
		c.mu.Lock()
		if c.notify != nil || c.arming {
			c.mu.Unlock()
			return nil, false, false
		}
		if c.armedState.Load() == routerAllCtxUnarmed {
			c.armedState.Store(routerAllCtxArming)
		}
		if c.state.Load() != routerAllCtxActive {
			c.armedState.Store(routerAllCtxReady)
			c.mu.Unlock()
			return nil, false, true
		}
		c.notify = notify
		c.armedState.Store(routerAllCtxReady)
		c.mu.Unlock()
		return nil, true, false
	}

	// Pre-validate that every item supports InstallLocalTimerNotify without an
	// earlier explicit item.Deadline before mutating any state.
	for i := range c.items {
		w := c.items[i]
		if _, ok := w.ctx.(appendLocalTimerCancelNotifier); !ok {
			return nil, false, false
		}
		if !w.deadline.IsZero() {
			if ctxD, hasD := w.ctx.Deadline(); !hasD || w.deadline.Before(ctxD) {
				return nil, false, false
			}
		}
	}

	c.mu.Lock()
	if c.notify != nil || c.arming || c.done != nil || len(c.attachedLCNs) > 0 || len(c.stops) > 0 || len(c.timers) > 0 {
		c.mu.Unlock()
		return nil, false, false
	}
	c.arming = true
	c.notify = notify
	c.armedState.Store(routerAllCtxArming)
	if c.state.Load() != routerAllCtxActive {
		c.arming = false
		c.notify = nil
		c.armedState.Store(routerAllCtxReady)
		c.mu.Unlock()
		return nil, false, true
	}
	c.mu.Unlock()

	var attachedBuf [8]appendLocalTimerCancelNotifier
	attached := attachedBuf[:0]
	var commonParent <-chan struct{}
	hasCommonParent := false
	liveCount := 0
	compatible := true

	for i := range c.items {
		lcn := c.items[i].ctx.(appendLocalTimerCancelNotifier)
		pDone, ok, done := lcn.InstallLocalTimerNotify(c.onItemWakeFn)
		if done {
			continue
		}
		if !ok {
			compatible = false
			break
		}
		attached = append(attached, lcn)
		liveCount++
		if !hasCommonParent {
			commonParent = pDone
			hasCommonParent = true
		} else if pDone != commonParent {
			compatible = false
			break
		}
	}

	if !compatible {
		c.detachResourcesOutsideLock(attached, nil, nil)
		c.mu.Lock()
		c.arming = false
		c.notify = nil
		wasCanceled := c.state.Load() != routerAllCtxActive
		c.armedState.Store(routerAllCtxReady)
		c.mu.Unlock()
		if wasCanceled {
			return nil, false, true
		}
		return nil, false, false
	}
	if liveCount == 0 {
		c.detachResourcesOutsideLock(attached, nil, nil)
		c.mu.Lock()
		c.arming = false
		c.notify = nil
		c.mu.Unlock()
		c.terminate()
		return nil, false, true
	}

	c.mu.Lock()
	c.arming = false
	if c.state.Load() != routerAllCtxActive || c.notify == nil {
		wasCanceled := c.state.Load() != routerAllCtxActive
		c.notify = nil
		c.armedState.Store(routerAllCtxReady)
		c.mu.Unlock()
		c.detachResourcesOutsideLock(attached, nil, nil)
		return nil, false, wasCanceled
	}
	c.storeResourcesLocked(attached, nil, nil)
	c.armedState.Store(routerAllCtxReady)
	c.mu.Unlock()
	return commonParent, true, false
}

// DetachLocalTimerNotify clears the installed wake callback and detaches item
// watchers outside c.mu so clean batches recycle both routerAllItemsCtx and
// item-level sendDeadlineContext instances.
func (c *routerAllItemsCtx) DetachLocalTimerNotify() {
	c.detachNotifyAndResources()
}

// InstallCancelNotify registers one non-blocking wake callback for all-items
// termination or explicit cancel without allocating a Done() channel.
func (c *routerAllItemsCtx) InstallCancelNotify(notify func()) (installed bool, alreadyDone bool) {
	if notify == nil {
		return false, false
	}
	if c.Err() != nil {
		return false, true
	}
	if c.noAutoCancel {
		c.mu.Lock()
		if c.notify != nil || c.arming {
			c.mu.Unlock()
			return false, false
		}
		if c.armedState.Load() == routerAllCtxUnarmed {
			c.armedState.Store(routerAllCtxArming)
		}
		if c.state.Load() != routerAllCtxActive {
			c.armedState.Store(routerAllCtxReady)
			c.mu.Unlock()
			return false, true
		}
		c.notify = notify
		c.armedState.Store(routerAllCtxReady)
		c.mu.Unlock()
		return true, false
	}

	c.mu.Lock()
	if c.notify != nil || c.arming || c.done != nil || len(c.attachedLCNs) > 0 || len(c.stops) > 0 || len(c.timers) > 0 {
		c.mu.Unlock()
		return false, false
	}
	c.arming = true
	c.notify = notify
	c.armedState.Store(routerAllCtxArming)
	if c.state.Load() != routerAllCtxActive {
		c.arming = false
		c.notify = nil
		c.armedState.Store(routerAllCtxReady)
		c.mu.Unlock()
		return false, true
	}
	c.mu.Unlock()

	lcns, stops, timers, allDone := c.attachWatchersOutsideLock()
	if allDone {
		c.mu.Lock()
		c.arming = false
		c.notify = nil
		c.mu.Unlock()
		c.terminate()
		return false, true
	}
	c.mu.Lock()
	c.arming = false
	if c.state.Load() != routerAllCtxActive || c.notify == nil {
		wasCanceled := c.state.Load() != routerAllCtxActive
		c.notify = nil
		c.armedState.Store(routerAllCtxReady)
		c.mu.Unlock()
		c.detachResourcesOutsideLock(lcns, stops, timers)
		return false, wasCanceled
	}
	c.storeResourcesLocked(lcns, stops, timers)
	c.armedState.Store(routerAllCtxReady)
	c.mu.Unlock()
	return true, false
}

// DetachCancelNotify clears the installed wake callback and detaches item
// watchers outside c.mu.
func (c *routerAllItemsCtx) DetachCancelNotify() {
	c.detachNotifyAndResources()
}

func (c *routerAllItemsCtx) detachNotifyAndResources() {
	var (
		lcnsBuf   [8]appendLocalTimerCancelNotifier
		stopsBuf  [8]func() bool
		timersBuf [8]*time.Timer
	)
	c.mu.Lock()
	c.notify = nil
	if c.done != nil || c.arming {
		// Retain watchers while Done() has been observed or arming is active;
		// cancel() will detach them when the batch ends.
		c.mu.Unlock()
		return
	}
	lcns, stops, timers := c.takeResourcesIntoLocked(lcnsBuf[:0], stopsBuf[:0], timersBuf[:0])
	c.mu.Unlock()
	if !c.detachResourcesOutsideLock(lcns, stops, timers) {
		c.dirtyCleanup.Store(true)
	}
}

func (c *routerAllItemsCtx) attachWatchersOutsideLock() ([]appendLocalTimerCancelNotifier, []func() bool, []*time.Timer, bool) {
	var (
		lcnsBuf           [8]appendLocalTimerCancelNotifier
		stopsBuf          [8]func() bool
		timersBuf         [8]*time.Timer
		watchedParentsBuf [8]context.Context
	)
	lcns := lcnsBuf[:0]
	stops := stopsBuf[:0]
	timers := timersBuf[:0]
	watchedParents := watchedParentsBuf[:0]

	watchContextOnce := func(target context.Context) {
		if target == nil || target.Done() == nil {
			return
		}
		for _, seen := range watchedParents {
			if seen == target {
				return
			}
		}
		watchedParents = append(watchedParents, target)
		stops = append(stops, context.AfterFunc(target, c.onItemWakeFn))
	}

	now := time.Now()
	liveCount := 0
	for i := range c.items {
		w := c.items[i]
		if routerWatchedItemErr(w, now) != nil {
			continue
		}
		liveCount++
		ctxDeadline, ctxHasDeadline := w.ctx.Deadline()
		if lcn, ok := w.ctx.(appendLocalTimerCancelNotifier); ok {
			pDone, installed, alreadyDone := lcn.InstallLocalTimerNotify(c.onItemWakeFn)
			if alreadyDone {
				liveCount--
				continue
			}
			if installed {
				lcns = append(lcns, lcn)
				if pDone != nil {
					if pa, ok := w.ctx.(routerLocalTimerParentAccessor); ok {
						watchContextOnce(pa.LocalTimerParent())
					} else {
						watchContextOnce(w.ctx)
					}
				}
			} else {
				watchContextOnce(w.ctx)
			}
		} else {
			watchContextOnce(w.ctx)
		}
		if !w.deadline.IsZero() && (!ctxHasDeadline || w.deadline.Before(ctxDeadline)) {
			delay := time.Until(w.deadline)
			if delay <= 0 {
				liveCount--
				continue
			}
			timers = append(timers, time.AfterFunc(delay, c.onItemWakeFn))
		}
	}
	if liveCount == 0 || c.allItemsTerminal(time.Time{}) {
		c.detachResourcesOutsideLock(lcns, stops, timers)
		return nil, nil, nil, true
	}
	return lcns, stops, timers, false
}

func (c *routerAllItemsCtx) storeResourcesLocked(lcns []appendLocalTimerCancelNotifier, stops []func() bool, timers []*time.Timer) {
	if len(lcns) > 0 {
		if len(lcns) <= len(c.inlineLCNs) {
			c.attachedLCNs = append(c.inlineLCNs[:0], lcns...)
		} else {
			c.attachedLCNs = append([]appendLocalTimerCancelNotifier(nil), lcns...)
		}
	}
	if len(stops) > 0 {
		if len(stops) <= len(c.inlineStops) {
			c.stops = append(c.inlineStops[:0], stops...)
		} else {
			c.stops = append([]func() bool(nil), stops...)
		}
	}
	if len(timers) > 0 {
		if len(timers) <= len(c.inlineTimers) {
			c.timers = append(c.inlineTimers[:0], timers...)
		} else {
			c.timers = append([]*time.Timer(nil), timers...)
		}
	}
}

func (c *routerAllItemsCtx) takeResourcesIntoLocked(
	lcnsDst []appendLocalTimerCancelNotifier,
	stopsDst []func() bool,
	timersDst []*time.Timer,
) ([]appendLocalTimerCancelNotifier, []func() bool, []*time.Timer) {
	if len(c.attachedLCNs) > 0 {
		lcnsDst = append(lcnsDst, c.attachedLCNs...)
		clear(c.attachedLCNs)
		c.attachedLCNs = nil
	}
	if len(c.stops) > 0 {
		stopsDst = append(stopsDst, c.stops...)
		clear(c.stops)
		c.stops = nil
	}
	if len(c.timers) > 0 {
		timersDst = append(timersDst, c.timers...)
		clear(c.timers)
		c.timers = nil
	}
	return lcnsDst, stopsDst, timersDst
}

func (c *routerAllItemsCtx) detachResourcesOutsideLock(lcns []appendLocalTimerCancelNotifier, stops []func() bool, timers []*time.Timer) bool {
	clean := true
	for _, lcn := range lcns {
		if lcn != nil {
			lcn.DetachLocalTimerNotify()
		}
	}
	for _, stop := range stops {
		if stop != nil && !stop() {
			clean = false
		}
	}
	for _, timer := range timers {
		if timer != nil && !timer.Stop() {
			clean = false
		}
	}
	return clean
}

func (c *routerAllItemsCtx) onItemWake() {
	if c.state.Load() != routerAllCtxActive {
		return
	}
	if c.noAutoCancel || !c.allItemsTerminal(time.Time{}) {
		return
	}
	c.terminate()
}

func (c *routerAllItemsCtx) terminate() {
	c.state.CompareAndSwap(routerAllCtxActive, routerAllCtxCanceled)
	if c.armedState.Load() == routerAllCtxUnarmed {
		return
	}
	var (
		lcnsBuf   [8]appendLocalTimerCancelNotifier
		stopsBuf  [8]func() bool
		timersBuf [8]*time.Timer
	)
	c.mu.Lock()
	notify := c.notify
	c.notify = nil
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	lcns, stops, timers := c.takeResourcesIntoLocked(lcnsBuf[:0], stopsBuf[:0], timersBuf[:0])
	c.mu.Unlock()
	if notify != nil {
		notify()
	}
	c.detachResourcesOutsideLock(lcns, stops, timers)
}

func (c *routerAllItemsCtx) cancel() {
	if c == nil {
		return
	}
	wasActive := c.state.CompareAndSwap(routerAllCtxActive, routerAllCtxCanceled)
	if c.armedState.Load() == routerAllCtxUnarmed {
		if wasActive && !c.doneObserved.Load() && !c.dirtyCleanup.Load() {
			c.recycle()
		}
		return
	}
	var (
		lcnsBuf   [8]appendLocalTimerCancelNotifier
		stopsBuf  [8]func() bool
		timersBuf [8]*time.Timer
	)
	c.mu.Lock()
	notify := c.notify
	c.notify = nil
	if !c.closed && c.done != nil {
		c.closed = true
		close(c.done)
	}
	lcns, stops, timers := c.takeResourcesIntoLocked(lcnsBuf[:0], stopsBuf[:0], timersBuf[:0])
	canRecycle := wasActive && !c.doneObserved.Load() && !c.dirtyCleanup.Load() &&
		c.done == nil && !c.closed && notify == nil && !c.arming
	c.mu.Unlock()

	if notify != nil {
		notify()
	}
	clean := c.detachResourcesOutsideLock(lcns, stops, timers)
	if canRecycle && clean && !c.doneObserved.Load() && !c.dirtyCleanup.Load() {
		c.recycle()
	}
}

func (c *routerAllItemsCtx) recycle() {
	clear(c.items)
	c.items = nil
	clear(c.inlineItems[:])
	clear(c.inlineLCNs[:])
	clear(c.inlineStops[:])
	clear(c.inlineTimers[:])
	c.attachedLCNs = nil
	c.stops = nil
	c.timers = nil
	c.noAutoCancel = false
	c.done = nil
	c.closed = false
	c.notify = nil
	c.arming = false
	c.armedState.Store(routerAllCtxUnarmed)
	c.doneObserved.Store(false)
	c.dirtyCleanup.Store(false)
	c.state.Store(routerAllCtxActive)
	routerAllItemsCtxPool.Put(c)
}
