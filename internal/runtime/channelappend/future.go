package channelappend

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/WuKongIM/WuKongIM/pkg/observability/sendtrace"
)

const (
	futureItemCompleted uint8 = 1 << iota
	futurePostCommitReservationAcquired
	futurePostCommitReservationReleased
)

// Future represents the eventual item-aligned result of an admitted send batch.
type Future struct {
	done chan struct{}
	// wakeCh is pre-allocated once per pooled single-item Future so WaitOne
	// avoids per-SEND chan struct{} allocations when Wait() is never called.
	wakeCh       chan struct{}
	finished     atomic.Bool
	closedAtomic atomic.Bool
	// pooled marks single-item Futures acquired from singleFuturePool.
	// refs tracks all 3 potential owners: writer (1) + caller via Release (1) +
	// optional postCommitReservation (1).
	pooled         bool
	refs           atomic.Int32
	callerReleased atomic.Bool
	retired        atomic.Bool
	// rpcTrace is optional observation ownership, fixed before enqueue. It never
	// owns cancellation, admission or post-commit reservations.
	rpcTrace *submissionTrace
	// rpcReference is an immutable explicit entry declaration, never a context
	// or a guess from nil trace ownership. It stays with this original Future.
	rpcReference    sendtrace.RPCReference
	hasRPCReference bool

	mu           sync.Mutex
	results      []SendBatchItemResult
	inlineResult [1]SendBatchItemResult
	// itemState keeps completion and post-commit reservation ownership aligned
	// with the corresponding result without another per-item allocation.
	itemState   []uint8
	inlineState [1]uint8
	remain      int
	closed      bool
	onDone      func()
}

var singleFuturePool = sync.Pool{
	New: func() any {
		return &Future{
			wakeCh: make(chan struct{}, 1),
		}
	},
}

func acquireSingleFuture() *Future {
	f := singleFuturePool.Get().(*Future)
	select {
	case <-f.wakeCh:
	default:
	}
	f.done = nil
	f.finished.Store(false)
	f.closedAtomic.Store(false)
	f.pooled = true
	f.refs.Store(2) // writer + caller (via Release)
	f.callerReleased.Store(false)
	f.retired.Store(false)
	f.rpcTrace = nil
	f.rpcReference = sendtrace.RPCReference{}
	f.hasRPCReference = false
	f.inlineResult[0] = SendBatchItemResult{}
	f.inlineState[0] = 0
	f.results = f.inlineResult[:]
	f.itemState = f.inlineState[:]
	f.remain = 1
	f.closed = false
	f.onDone = nil
	return f
}

// Release drops the caller's ownership reference on a pooled single-item Future.
// It is idempotent and a safe no-op for nil or unpooled Futures.
func (f *Future) Release() {
	if f == nil || !f.pooled {
		return
	}
	if f.callerReleased.CompareAndSwap(false, true) {
		f.releaseRef()
	}
}

func (f *Future) releaseRef() {
	if f == nil || !f.pooled {
		return
	}
	if f.refs.Add(-1) != 0 {
		return
	}
	if f.retired.Load() {
		return
	}
	f.mu.Lock()
	if f.done != nil {
		f.mu.Unlock()
		return
	}
	f.rpcTrace = nil
	f.rpcReference = sendtrace.RPCReference{}
	f.hasRPCReference = false
	f.inlineResult[0] = SendBatchItemResult{}
	f.inlineState[0] = 0
	f.results = nil
	f.itemState = nil
	f.remain = 0
	f.closed = false
	f.onDone = nil
	f.mu.Unlock()
	f.closedAtomic.Store(false)
	f.finished.Store(false)
	f.callerReleased.Store(false)
	select {
	case <-f.wakeCh:
	default:
	}
	singleFuturePool.Put(f)
}

func newFuture(itemCount int) *Future {
	if itemCount < 0 {
		itemCount = 0
	}
	// The result buffers are owned by the Future for its full lifetime. Wait may
	// be called more than once, so returned results are snapshots rather than
	// aliases into these buffers.
	future := &Future{
		done:   make(chan struct{}),
		remain: itemCount,
	}
	switch itemCount {
	case 0:
		future.finished.Store(true)
		future.closed = true
		future.closedAtomic.Store(true)
		close(future.done)
	case 1:
		future.results = future.inlineResult[:]
		future.itemState = future.inlineState[:]
	default:
		future.results = make([]SendBatchItemResult, itemCount)
		future.itemState = make([]uint8, itemCount)
	}
	return future
}

func (f *Future) doneChan() <-chan struct{} {
	if !f.pooled {
		return f.done
	}
	f.retired.Store(true)
	f.mu.Lock()
	if f.done == nil {
		f.done = make(chan struct{})
		if f.closed {
			close(f.done)
		}
	}
	ch := f.done
	f.mu.Unlock()
	return ch
}

// Wait blocks until the batch completes or the context expires. When ctx
// supports zero-allocation InstallLocalTimerNotify or InstallCancelNotify,
// Wait avoids materializing a lazy ctx.Done() channel.
func (f *Future) Wait(ctx context.Context) ([]SendBatchItemResult, error) {
	if f == nil {
		return nil, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if f.closedAtomic.Load() {
		return f.snapshot(), nil
	}
	waitCh := f.doneChan()
	select {
	case <-waitCh:
		return f.snapshot(), nil
	default:
	}
	if ltn, ok := ctx.(futureLocalTimerCancelNotifier); ok {
		w := acquireCancelNotifyWaiter()
		parentDone, installed, alreadyDone := ltn.InstallLocalTimerNotify(w.wakeFn)
		if alreadyDone {
			releaseCancelNotifyWaiter(w)
			return nil, ctx.Err()
		}
		if installed {
			select {
			case <-waitCh:
				ltn.DetachLocalTimerNotify()
				releaseCancelNotifyWaiter(w)
				return f.snapshot(), nil
			case <-w.ch:
				ltn.DetachLocalTimerNotify()
				releaseCancelNotifyWaiter(w)
				return nil, ctx.Err()
			case <-parentDone:
				ltn.DetachLocalTimerNotify()
				releaseCancelNotifyWaiter(w)
				return nil, ctx.Err()
			}
		}
		releaseCancelNotifyWaiter(w)
	}
	if cn, ok := ctx.(futureCancelNotifier); ok {
		w := acquireCancelNotifyWaiter()
		installed, alreadyDone := cn.InstallCancelNotify(w.wakeFn)
		if alreadyDone {
			releaseCancelNotifyWaiter(w)
			return nil, ctx.Err()
		}
		if installed {
			select {
			case <-waitCh:
				cn.DetachCancelNotify()
				releaseCancelNotifyWaiter(w)
				return f.snapshot(), nil
			case <-w.ch:
				cn.DetachCancelNotify()
				releaseCancelNotifyWaiter(w)
				return nil, ctx.Err()
			}
		}
		releaseCancelNotifyWaiter(w)
	}
	select {
	case <-waitCh:
		return f.snapshot(), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type futureLocalTimerCancelNotifier interface {
	InstallLocalTimerNotify(notify func()) (parentDone <-chan struct{}, installed bool, alreadyDone bool)
	DetachLocalTimerNotify()
}

type futureCancelNotifier interface {
	InstallCancelNotify(notify func()) (installed bool, alreadyDone bool)
	DetachCancelNotify()
}

type cancelNotifyWaiter struct {
	ch     chan struct{}
	wakeFn func()
}

var cancelNotifyWaiterPool = sync.Pool{
	New: func() any {
		w := &cancelNotifyWaiter{ch: make(chan struct{}, 1)}
		w.wakeFn = func() {
			select {
			case w.ch <- struct{}{}:
			default:
			}
		}
		return w
	},
}

func acquireCancelNotifyWaiter() *cancelNotifyWaiter {
	w := cancelNotifyWaiterPool.Get().(*cancelNotifyWaiter)
	select {
	case <-w.ch:
	default:
	}
	return w
}

func releaseCancelNotifyWaiter(w *cancelNotifyWaiter) {
	if w == nil {
		return
	}
	select {
	case <-w.ch:
	default:
	}
	cancelNotifyWaiterPool.Put(w)
}

func (f *Future) finishWaitOne() (SendBatchItemResult, error) {
	if f.pooled {
		// Re-signal wakeCh so any concurrent WaitOne waiter also observes completion.
		select {
		case f.wakeCh <- struct{}{}:
		default:
		}
	}
	return f.snapshotOne()
}

// WaitOne blocks until a single-item Future completes or ctx expires, returning
// the single result by value without allocating a snapshot slice. When ctx
// supports zero-allocation InstallLocalTimerNotify or InstallCancelNotify,
// WaitOne avoids materializing a lazy ctx.Done() channel.
func (f *Future) WaitOne(ctx context.Context) (SendBatchItemResult, error) {
	if f == nil {
		return SendBatchItemResult{}, ErrAppendResultMissing
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if f.closedAtomic.Load() {
		return f.snapshotOne()
	}
	waitCh := f.done
	if f.pooled {
		waitCh = f.wakeCh
	}
	select {
	case <-waitCh:
		return f.finishWaitOne()
	default:
	}
	if ltn, ok := ctx.(futureLocalTimerCancelNotifier); ok {
		w := acquireCancelNotifyWaiter()
		parentDone, installed, alreadyDone := ltn.InstallLocalTimerNotify(w.wakeFn)
		if alreadyDone {
			releaseCancelNotifyWaiter(w)
			return SendBatchItemResult{}, ctx.Err()
		}
		if installed {
			select {
			case <-waitCh:
				ltn.DetachLocalTimerNotify()
				releaseCancelNotifyWaiter(w)
				return f.finishWaitOne()
			case <-w.ch:
				ltn.DetachLocalTimerNotify()
				releaseCancelNotifyWaiter(w)
				return SendBatchItemResult{}, ctx.Err()
			case <-parentDone:
				ltn.DetachLocalTimerNotify()
				releaseCancelNotifyWaiter(w)
				return SendBatchItemResult{}, ctx.Err()
			}
		}
		releaseCancelNotifyWaiter(w)
	}
	if cn, ok := ctx.(futureCancelNotifier); ok {
		w := acquireCancelNotifyWaiter()
		installed, alreadyDone := cn.InstallCancelNotify(w.wakeFn)
		if alreadyDone {
			releaseCancelNotifyWaiter(w)
			return SendBatchItemResult{}, ctx.Err()
		}
		if installed {
			select {
			case <-waitCh:
				cn.DetachCancelNotify()
				releaseCancelNotifyWaiter(w)
				return f.finishWaitOne()
			case <-w.ch:
				cn.DetachCancelNotify()
				releaseCancelNotifyWaiter(w)
				return SendBatchItemResult{}, ctx.Err()
			}
		}
		releaseCancelNotifyWaiter(w)
	}
	select {
	case <-waitCh:
		return f.finishWaitOne()
	case <-ctx.Done():
		return SendBatchItemResult{}, ctx.Err()
	}
}

func (f *Future) snapshotOne() (SendBatchItemResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.results) != 1 {
		return SendBatchItemResult{}, ErrAppendResultMissing
	}
	return f.results[0], nil
}

func (f *Future) complete(results []SendBatchItemResult) {
	if f == nil {
		return
	}
	if !f.finished.CompareAndSwap(false, true) {
		return
	}
	if f.pooled {
		f.retired.Store(true)
	}
	f.mu.Lock()
	f.results = append([]SendBatchItemResult(nil), results...)
	priorState := f.itemState
	f.itemState = make([]uint8, len(f.results))
	for i := range f.itemState {
		f.itemState[i] = futureItemCompleted
		if i < len(priorState) {
			f.itemState[i] |= priorState[i] & (futurePostCommitReservationAcquired | futurePostCommitReservationReleased)
		}
	}
	f.remain = 0
	f.closed = true
	done := f.done
	onDone := f.onDone
	f.onDone = nil
	f.mu.Unlock()
	f.closedAtomic.Store(true)
	f.finishRPCTrace()
	if f.pooled {
		select {
		case f.wakeCh <- struct{}{}:
		default:
		}
	}
	if done != nil {
		close(done)
	}
	if onDone != nil {
		onDone()
	}
	if f.pooled {
		f.releaseRef()
	}
}

func (f *Future) completeItem(index int, result SendBatchItemResult) {
	if f == nil || index < 0 {
		return
	}
	closeDone := false
	f.mu.Lock()
	if index < len(f.results) && f.itemState[index]&futureItemCompleted == 0 {
		f.results[index] = result
		f.itemState[index] |= futureItemCompleted
		f.remain--
		closeDone = f.remain == 0
	}
	f.mu.Unlock()
	if closeDone {
		f.finish()
	}
}

func (f *Future) acquirePostCommitReservation(index int) bool {
	if f == nil || index < 0 {
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if index >= len(f.itemState) || f.itemState[index]&futurePostCommitReservationAcquired != 0 {
		return false
	}
	f.itemState[index] |= futurePostCommitReservationAcquired
	if f.pooled {
		f.refs.Add(1)
	}
	return true
}

// claimPostCommitReservationRelease returns true only for the first terminal
// release of one admitted item. The ownership bits remain available after
// SENDACK, so delayed completion never needs a separate heap token.
func (f *Future) claimPostCommitReservationRelease(index int) bool {
	if f == nil || index < 0 {
		return false
	}
	f.mu.Lock()
	if index >= len(f.itemState) ||
		f.itemState[index]&futurePostCommitReservationAcquired == 0 ||
		f.itemState[index]&futurePostCommitReservationReleased != 0 {
		f.mu.Unlock()
		return false
	}
	f.itemState[index] |= futurePostCommitReservationReleased
	pooled := f.pooled
	f.mu.Unlock()
	if pooled {
		f.releaseRef()
	}
	return true
}

func (f *Future) completeItems(results []SendBatchItemResult, terminal func(int) bool) {
	if f == nil {
		return
	}
	for i, result := range results {
		if terminal == nil || terminal(i) {
			f.completeItem(i, result)
		}
	}
}

func (f *Future) setOnDone(fn func()) {
	if f == nil {
		return
	}
	callNow := false
	f.mu.Lock()
	if f.closed {
		callNow = fn != nil
	} else {
		f.onDone = fn
	}
	f.mu.Unlock()
	if callNow {
		fn()
	}
}

func (f *Future) finish() {
	if f == nil {
		return
	}
	if !f.finished.CompareAndSwap(false, true) {
		return
	}
	f.mu.Lock()
	f.closed = true
	done := f.done
	onDone := f.onDone
	f.onDone = nil
	f.mu.Unlock()
	f.closedAtomic.Store(true)
	f.finishRPCTrace()
	if f.pooled {
		select {
		case f.wakeCh <- struct{}{}:
		default:
		}
	}
	if done != nil {
		close(done)
	}
	if onDone != nil {
		onDone()
	}
	if f.pooled {
		f.releaseRef()
	}
}

func (f *Future) snapshot() []SendBatchItemResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SendBatchItemResult(nil), f.results...)
}
