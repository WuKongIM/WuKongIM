package cluster

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/raftlog"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

var noopReadBarrierWake = func() {}

type readBarrierTestCtxKey struct{}

// mockTokenParentCtx models *slotproxy.cohortExecContext (multi-token local timer notifier).
type mockTokenParentCtx struct {
	mu           sync.Mutex
	deadline     time.Time
	hasDeadline  bool
	val          any
	err          error
	done         chan struct{}
	doneCalls    atomic.Int64
	installCalls atomic.Int64
	detachCalls  atomic.Int64
	activeTokens map[uint64]func()
	nextToken    uint64
	reject       bool
	gpDone       <-chan struct{}
}

func newMockTokenParentCtx(d time.Duration, val any) *mockTokenParentCtx {
	p := &mockTokenParentCtx{
		val:          val,
		activeTokens: make(map[uint64]func()),
	}
	if d > 0 {
		p.deadline = time.Now().Add(d)
		p.hasDeadline = true
	}
	return p
}

func (p *mockTokenParentCtx) Deadline() (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.deadline, p.hasDeadline
}

func (p *mockTokenParentCtx) Done() <-chan struct{} {
	p.doneCalls.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done == nil {
		p.done = make(chan struct{})
		if p.err != nil {
			close(p.done)
		}
	}
	return p.done
}

func (p *mockTokenParentCtx) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *mockTokenParentCtx) Value(key any) any {
	if key == (readBarrierTestCtxKey{}) {
		return p.val
	}
	return nil
}

func (p *mockTokenParentCtx) InstallLocalTimerNotifyToken(notify func()) (<-chan struct{}, uint64, bool, bool) {
	p.installCalls.Add(1)
	if notify == nil {
		return nil, 0, false, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return nil, 0, false, true
	}
	if p.reject {
		return nil, 0, false, false
	}
	p.nextToken++
	tok := p.nextToken
	p.activeTokens[tok] = notify
	return p.gpDone, tok, true, false
}

func (p *mockTokenParentCtx) DetachLocalTimerNotifyToken(token uint64) {
	p.detachCalls.Add(1)
	p.mu.Lock()
	delete(p.activeTokens, token)
	p.mu.Unlock()
}

func (p *mockTokenParentCtx) cancel(err error) {
	if err == nil {
		err = context.Canceled
	}
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return
	}
	p.err = err
	var fns []func()
	for k, fn := range p.activeTokens {
		fns = append(fns, fn)
		delete(p.activeTokens, k)
	}
	done := p.done
	if done != nil {
		close(done)
	}
	p.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}

func (p *mockTokenParentCtx) activeCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.activeTokens)
}

// mockLocalTimerParentCtx models single-slot local timer notifier (e.g. *forwardDeadlineContext).
type mockLocalTimerParentCtx struct {
	mu           sync.Mutex
	deadline     time.Time
	hasDeadline  bool
	val          any
	err          error
	done         chan struct{}
	doneCalls    atomic.Int64
	installCalls atomic.Int64
	detachCalls  atomic.Int64
	notify       func()
	reject       bool
	gpDone       <-chan struct{}
}

func newMockLocalTimerParentCtx(d time.Duration, val any) *mockLocalTimerParentCtx {
	p := &mockLocalTimerParentCtx{val: val}
	if d > 0 {
		p.deadline = time.Now().Add(d)
		p.hasDeadline = true
	}
	return p
}

func (p *mockLocalTimerParentCtx) Deadline() (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.deadline, p.hasDeadline
}

func (p *mockLocalTimerParentCtx) Done() <-chan struct{} {
	p.doneCalls.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done == nil {
		p.done = make(chan struct{})
		if p.err != nil {
			close(p.done)
		}
	}
	return p.done
}

func (p *mockLocalTimerParentCtx) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *mockLocalTimerParentCtx) Value(key any) any {
	if key == (readBarrierTestCtxKey{}) {
		return p.val
	}
	return nil
}

func (p *mockLocalTimerParentCtx) InstallLocalTimerNotify(notify func()) (<-chan struct{}, bool, bool) {
	p.installCalls.Add(1)
	if notify == nil {
		return nil, false, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return nil, false, true
	}
	if p.reject || p.notify != nil {
		return nil, false, false
	}
	p.notify = notify
	return p.gpDone, true, false
}

func (p *mockLocalTimerParentCtx) DetachLocalTimerNotify() {
	p.detachCalls.Add(1)
	p.mu.Lock()
	p.notify = nil
	p.mu.Unlock()
}

func (p *mockLocalTimerParentCtx) cancel(err error) {
	if err == nil {
		err = context.Canceled
	}
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return
	}
	p.err = err
	fn := p.notify
	p.notify = nil
	if p.done != nil {
		close(p.done)
	}
	p.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (p *mockLocalTimerParentCtx) hasNotify() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.notify != nil
}

// mockCancelNotifyParentCtx models *rpc.serviceExecContext (single-slot InstallCancelNotify).
type mockCancelNotifyParentCtx struct {
	mu           sync.Mutex
	deadline     time.Time
	hasDeadline  bool
	val          any
	err          error
	done         chan struct{}
	doneCalls    atomic.Int64
	installCalls atomic.Int64
	detachCalls  atomic.Int64
	notify       func()
	reject       bool
}

func newMockCancelNotifyParentCtx(d time.Duration, val any) *mockCancelNotifyParentCtx {
	p := &mockCancelNotifyParentCtx{val: val}
	if d > 0 {
		p.deadline = time.Now().Add(d)
		p.hasDeadline = true
	}
	return p
}

func (p *mockCancelNotifyParentCtx) Deadline() (time.Time, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.deadline, p.hasDeadline
}

func (p *mockCancelNotifyParentCtx) Done() <-chan struct{} {
	p.doneCalls.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done == nil {
		p.done = make(chan struct{})
		if p.err != nil {
			close(p.done)
		}
	}
	return p.done
}

func (p *mockCancelNotifyParentCtx) Err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.err
}

func (p *mockCancelNotifyParentCtx) Value(key any) any {
	if key == (readBarrierTestCtxKey{}) {
		return p.val
	}
	return nil
}

func (p *mockCancelNotifyParentCtx) InstallCancelNotify(notify func()) (bool, bool) {
	p.installCalls.Add(1)
	if notify == nil {
		return false, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return false, true
	}
	if p.reject || p.notify != nil {
		return false, false
	}
	p.notify = notify
	return true, false
}

func (p *mockCancelNotifyParentCtx) DetachCancelNotify() {
	p.detachCalls.Add(1)
	p.mu.Lock()
	p.notify = nil
	p.mu.Unlock()
}

func (p *mockCancelNotifyParentCtx) cancel(err error) {
	if err == nil {
		err = context.Canceled
	}
	p.mu.Lock()
	if p.err != nil {
		p.mu.Unlock()
		return
	}
	p.err = err
	fn := p.notify
	p.notify = nil
	if p.done != nil {
		close(p.done)
	}
	p.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (p *mockCancelNotifyParentCtx) hasNotify() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.notify != nil
}

// TestReadBarrierDeadlinePoolZeroAllocAndNoParentDoneOptContract locks down
// zero-allocation recycling and zero parent.Done() touches across every parent
// context contract encountered on ReadSlotBarrier / ReadSlotBarriersInto.
func TestReadBarrierDeadlinePoolZeroAllocAndNoParentDoneOptContract(t *testing.T) {
	t.Run("multi_token_parent_zero_alloc_no_done", func(t *testing.T) {
		var pool readBarrierDeadlinePool
		defer pool.close()
		parent := newMockTokenParentCtx(30*time.Second, "trace-token")

		// Warm one context + timer into pool.
		dc := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))
		gpDone, tok, installed, alreadyDone := dc.InstallLocalTimerNotifyToken(noopReadBarrierWake)
		require.True(t, installed)
		require.False(t, alreadyDone)
		require.Nil(t, gpDone)
		require.NotZero(t, tok)
		dc.DetachLocalTimerNotifyToken(tok)
		dc.release()

		require.Equal(t, int64(0), parent.doneCalls.Load())
		require.Equal(t, 0, parent.activeCount())

		allocs := testing.AllocsPerRun(200, func() {
			c := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))
			pDone, token, ok, done := c.InstallLocalTimerNotifyToken(noopReadBarrierWake)
			if !ok || done || pDone != nil || token == 0 {
				t.Fatalf("unexpected install result: pDone=%v token=%d ok=%v done=%v", pDone, token, ok, done)
			}
			c.DetachLocalTimerNotifyToken(token)
			c.release()
		})
		require.Zero(t, allocs, "multi-token parent reuse must allocate 0 allocs/op")
		require.Equal(t, int64(0), parent.doneCalls.Load(), "must never call parent.Done()")
		require.Equal(t, 0, parent.activeCount(), "must detach all parent tokens")
		require.Equal(t, parent.installCalls.Load(), parent.detachCalls.Load())
	})

	t.Run("single_slot_local_timer_parent_zero_alloc_no_done", func(t *testing.T) {
		var pool readBarrierDeadlinePool
		defer pool.close()
		parent := newMockLocalTimerParentCtx(30*time.Second, "trace-lt")

		dc := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))
		gpDone, tok, installed, alreadyDone := dc.InstallLocalTimerNotifyToken(noopReadBarrierWake)
		require.True(t, installed)
		require.False(t, alreadyDone)
		require.Nil(t, gpDone)
		dc.DetachLocalTimerNotifyToken(tok)
		dc.release()

		allocs := testing.AllocsPerRun(200, func() {
			c := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))
			pDone, token, ok, done := c.InstallLocalTimerNotifyToken(noopReadBarrierWake)
			if !ok || done || pDone != nil || token == 0 {
				t.Fatalf("unexpected install result: pDone=%v token=%d ok=%v done=%v", pDone, token, ok, done)
			}
			c.DetachLocalTimerNotifyToken(token)
			c.release()
		})
		require.Zero(t, allocs, "local-timer parent reuse must allocate 0 allocs/op")
		require.Equal(t, int64(0), parent.doneCalls.Load(), "must never call parent.Done()")
		require.False(t, parent.hasNotify())
		require.Equal(t, parent.installCalls.Load(), parent.detachCalls.Load())
	})

	t.Run("cancel_notify_parent_zero_alloc_no_done_and_reject_fallback", func(t *testing.T) {
		var pool readBarrierDeadlinePool
		defer pool.close()
		parent := newMockCancelNotifyParentCtx(30*time.Second, "trace-rpc")

		dc := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))
		gpDone, tok, installed, alreadyDone := dc.InstallLocalTimerNotifyToken(noopReadBarrierWake)
		require.True(t, installed)
		require.False(t, alreadyDone)
		require.Nil(t, gpDone, "cancel-notify parent must not fall back to parent.Done()")
		dc.DetachLocalTimerNotifyToken(tok)
		dc.release()

		allocs := testing.AllocsPerRun(200, func() {
			c := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))
			pDone, token, ok, done := c.InstallLocalTimerNotifyToken(noopReadBarrierWake)
			if !ok || done || pDone != nil || token == 0 {
				t.Fatalf("unexpected install result: pDone=%v token=%d ok=%v done=%v", pDone, token, ok, done)
			}
			c.DetachLocalTimerNotifyToken(token)
			c.release()
		})
		require.Zero(t, allocs, "cancel-notify parent (serviceExecContext) reuse must allocate 0 allocs/op")
		require.Equal(t, int64(0), parent.doneCalls.Load(), "must never poison serviceExecContext.Done()")
		require.False(t, parent.hasNotify())
		require.Equal(t, parent.installCalls.Load(), parent.detachCalls.Load())

		// When parent rejects InstallCancelNotify (busy single slot), fall back cleanly to parent.Done().
		busyParent := newMockCancelNotifyParentCtx(30*time.Second, "busy")
		busyParent.reject = true
		dc2 := pool.acquire(busyParent, time.Now().Add(readSlotBarrierTimeout))
		pDone, tok2, ok2, alreadyDone2 := dc2.InstallLocalTimerNotifyToken(noopReadBarrierWake)
		require.True(t, ok2)
		require.False(t, alreadyDone2)
		require.NotNil(t, pDone, "rejected cancel-notify must fall back to parent.Done()")
		require.Equal(t, int64(1), busyParent.doneCalls.Load())
		dc2.DetachLocalTimerNotifyToken(tok2)
		dc2.release()
	})

	t.Run("background_and_plain_with_cancel_parents_zero_alloc", func(t *testing.T) {
		var pool readBarrierDeadlinePool
		defer pool.close()

		// Background parent.
		dc := pool.acquire(context.Background(), time.Now().Add(readSlotBarrierTimeout))
		pDone, tok, ok, done := dc.InstallLocalTimerNotifyToken(noopReadBarrierWake)
		require.True(t, ok)
		require.False(t, done)
		require.Nil(t, pDone)
		dc.DetachLocalTimerNotifyToken(tok)
		dc.release()

		bgAllocs := testing.AllocsPerRun(200, func() {
			c := pool.acquire(context.Background(), time.Now().Add(readSlotBarrierTimeout))
			dCh, tID, inst, already := c.InstallLocalTimerNotifyToken(noopReadBarrierWake)
			if !inst || already || dCh != nil || tID == 0 {
				t.Fatalf("unexpected bg install result")
			}
			c.DetachLocalTimerNotifyToken(tID)
			c.release()
		})
		require.Zero(t, bgAllocs, "context.Background() reuse must allocate 0 allocs/op")

		// Plain context.WithCancel parent: returns parent.Done() directly without context.AfterFunc!
		plainParent, plainCancel := context.WithCancel(context.Background())
		defer plainCancel()

		dc2 := pool.acquire(plainParent, time.Now().Add(readSlotBarrierTimeout))
		pDone2, tok2, ok2, done2 := dc2.InstallLocalTimerNotifyToken(noopReadBarrierWake)
		require.True(t, ok2)
		require.False(t, done2)
		require.Equal(t, plainParent.Done(), pDone2)
		dc2.DetachLocalTimerNotifyToken(tok2)
		dc2.release()

		plainAllocs := testing.AllocsPerRun(200, func() {
			c := pool.acquire(plainParent, time.Now().Add(readSlotBarrierTimeout))
			dCh, tID, inst, already := c.InstallLocalTimerNotifyToken(noopReadBarrierWake)
			if !inst || already || dCh != plainParent.Done() || tID == 0 {
				t.Fatalf("unexpected plain WithCancel install result")
			}
			c.DetachLocalTimerNotifyToken(tID)
			c.release()
		})
		require.Zero(t, plainAllocs, "plain WithCancel parent via token notify must allocate 0 allocs/op (no context.AfterFunc)")
	})
}

// TestReadBarrierDeadlineSynctestSemanticsOptContract verifies deterministic
// timeout expiry, parent cancellation propagation, Value/LocalTimerParent
// delegation, multi-token sharing, safe retirement, and leak-free pool.close()
// inside testing/synctest bubbles.
func TestReadBarrierDeadlineSynctestSemanticsOptContract(t *testing.T) {
	t.Run("local_timeout_expires_without_canceling_longer_parent", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var pool readBarrierDeadlinePool
			defer pool.close()

			parent := newMockCancelNotifyParentCtx(30*time.Second, "val-timeout")
			dc := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))

			require.Equal(t, "val-timeout", dc.Value(readBarrierTestCtxKey{}))
			require.Equal(t, context.Context(parent), dc.LocalTimerParent())
			dl, hasDL := dc.Deadline()
			require.True(t, hasDL)
			require.WithinDuration(t, time.Now().Add(readSlotBarrierTimeout), dl, 10*time.Millisecond)

			woke := make(chan struct{}, 1)
			pDone, tok, ok, already := dc.InstallLocalTimerNotifyToken(func() {
				select {
				case woke <- struct{}{}:
				default:
				}
			})
			require.True(t, ok)
			require.False(t, already)
			require.Nil(t, pDone)

			time.Sleep(readSlotBarrierTimeout - time.Millisecond)
			synctest.Wait()
			select {
			case <-woke:
				t.Fatal("woke before readSlotBarrierTimeout")
			default:
			}

			time.Sleep(2 * time.Millisecond)
			synctest.Wait()
			select {
			case <-woke:
			default:
				t.Fatal("expected wake on readSlotBarrierTimeout expiry")
			}
			require.ErrorIs(t, dc.Err(), context.DeadlineExceeded)
			require.NoError(t, parent.Err(), "local barrier timeout must never cancel parent")
			require.Equal(t, int64(0), parent.doneCalls.Load())

			dc.DetachLocalTimerNotifyToken(tok)
			dc.release()

			// Expired context must retire rather than recycle.
			pool.mu.Lock()
			ctxLen := len(pool.ctxs)
			pool.mu.Unlock()
			require.Equal(t, 0, ctxLen, "expired context must retire from pool")
			require.ErrorIs(t, dc.Err(), context.DeadlineExceeded, "retired context must retain DeadlineExceeded")
		})
	})

	t.Run("parent_cancellation_propagates_for_all_parent_types", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var pool readBarrierDeadlinePool
			defer pool.close()

			// 1. Token parent.
			tp := newMockTokenParentCtx(30*time.Second, nil)
			dc1 := pool.acquire(tp, time.Now().Add(readSlotBarrierTimeout))
			w1 := make(chan struct{}, 1)
			_, tok1, ok1, _ := dc1.InstallLocalTimerNotifyToken(func() {
				select {
				case w1 <- struct{}{}:
				default:
				}
			})
			require.True(t, ok1)
			tp.cancel(context.Canceled)
			<-w1
			require.ErrorIs(t, dc1.Err(), context.Canceled)
			dc1.DetachLocalTimerNotifyToken(tok1)
			dc1.release()

			// 2. Single-slot local-timer parent with DeadlineExceeded.
			lp := newMockLocalTimerParentCtx(30*time.Second, nil)
			dc2 := pool.acquire(lp, time.Now().Add(readSlotBarrierTimeout))
			w2 := make(chan struct{}, 1)
			_, tok2, ok2, _ := dc2.InstallLocalTimerNotifyToken(func() {
				select {
				case w2 <- struct{}{}:
				default:
				}
			})
			require.True(t, ok2)
			lp.cancel(context.DeadlineExceeded)
			<-w2
			require.ErrorIs(t, dc2.Err(), context.DeadlineExceeded)
			dc2.DetachLocalTimerNotifyToken(tok2)
			dc2.release()

			// 3. Cancel-notify parent (serviceExecContext).
			cp := newMockCancelNotifyParentCtx(30*time.Second, nil)
			dc3 := pool.acquire(cp, time.Now().Add(readSlotBarrierTimeout))
			w3 := make(chan struct{}, 1)
			_, tok3, ok3, _ := dc3.InstallLocalTimerNotifyToken(func() {
				select {
				case w3 <- struct{}{}:
				default:
				}
			})
			require.True(t, ok3)
			cp.cancel(context.Canceled)
			<-w3
			require.ErrorIs(t, dc3.Err(), context.Canceled)
			require.Equal(t, int64(0), cp.doneCalls.Load())
			dc3.DetachLocalTimerNotifyToken(tok3)
			dc3.release()

			// 4. Plain context.WithCancel parent.
			pp, pCancel := context.WithCancel(context.Background())
			dc4 := pool.acquire(pp, time.Now().Add(readSlotBarrierTimeout))
			pDone4, tok4, ok4, _ := dc4.InstallLocalTimerNotifyToken(noopReadBarrierWake)
			require.True(t, ok4)
			require.Equal(t, pp.Done(), pDone4)
			pCancel()
			<-pDone4
			require.ErrorIs(t, dc4.Err(), context.Canceled)
			dc4.DetachLocalTimerNotifyToken(tok4)
			dc4.release()

			// 5. Already-canceled parent returns alreadyDone immediately.
			dc5 := pool.acquire(cp, time.Now().Add(readSlotBarrierTimeout))
			_, _, ok5, already5 := dc5.InstallLocalTimerNotifyToken(noopReadBarrierWake)
			require.False(t, ok5)
			require.True(t, already5)
			dc5.release()
		})
	})

	t.Run("multi_token_sharing_and_downstream_fallback_contracts", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var pool readBarrierDeadlinePool
			defer pool.close()

			// Multiple concurrent tokens share a single parent subscription until last detaches.
			parent := newMockCancelNotifyParentCtx(30*time.Second, nil)
			dc := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))

			const nTokens = 6 // exceeds inline [4] to also exercise overflow slice
			tokens := make([]uint64, nTokens)
			var woke atomic.Int32
			for i := 0; i < nTokens; i++ {
				pDone, tok, ok, already := dc.InstallLocalTimerNotifyToken(func() {
					woke.Add(1)
				})
				require.True(t, ok)
				require.False(t, already)
				require.Nil(t, pDone)
				tokens[i] = tok
			}
			require.Equal(t, int64(1), parent.installCalls.Load(), "multiple tokens must share 1 parent watch")
			require.True(t, parent.hasNotify())

			// Detaching first n-1 tokens must keep parent subscription alive.
			for i := 0; i < nTokens-1; i++ {
				dc.DetachLocalTimerNotifyToken(tokens[i])
			}
			require.True(t, parent.hasNotify(), "parent watch must remain active until last token detaches")

			// Detaching the final token detaches parent watch.
			dc.DetachLocalTimerNotifyToken(tokens[nTokens-1])
			require.False(t, parent.hasNotify())
			dc.release()

			// Multi-token wake on parent cancellation wakes every installed token.
			dcWake := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))
			woke.Store(0)
			for i := 0; i < nTokens; i++ {
				_, _, ok, _ := dcWake.InstallLocalTimerNotifyToken(func() {
					woke.Add(1)
				})
				require.True(t, ok)
			}
			parent.cancel(context.Canceled)
			require.Equal(t, int32(nTokens), woke.Load())
			dcWake.release()

			// Downstream InstallLocalTimerNotify / DetachLocalTimerNotify.
			parent2 := newMockTokenParentCtx(30*time.Second, nil)
			dcLT := pool.acquire(parent2, time.Now().Add(readSlotBarrierTimeout))
			ltWoke := make(chan struct{}, 1)
			pDoneLT, okLT, alreadyLT := dcLT.InstallLocalTimerNotify(func() {
				select {
				case ltWoke <- struct{}{}:
				default:
				}
			})
			require.True(t, okLT)
			require.False(t, alreadyLT)
			require.Nil(t, pDoneLT)
			// Second legacy InstallLocalTimerNotify while active rejects cleanly.
			_, okDup, _ := dcLT.InstallLocalTimerNotify(noopReadBarrierWake)
			require.False(t, okDup)
			parent2.cancel(context.Canceled)
			<-ltWoke
			dcLT.DetachLocalTimerNotify()
			dcLT.release()

			// Downstream InstallCancelNotify on plain context.WithCancel wakes via context.AfterFunc.
			plainParent, plainCancel := context.WithCancel(context.Background())
			dcCN := pool.acquire(plainParent, time.Now().Add(readSlotBarrierTimeout))
			cnWoke := make(chan struct{}, 1)
			okCN, alreadyCN := dcCN.InstallCancelNotify(func() {
				select {
				case cnWoke <- struct{}{}:
				default:
				}
			})
			require.True(t, okCN)
			require.False(t, alreadyCN)
			plainCancel()
			synctest.Wait()
			<-cnWoke
			require.ErrorIs(t, dcCN.Err(), context.Canceled)
			dcCN.DetachCancelNotify()
			dcCN.release()
		})
	})

	t.Run("safe_retirement_on_done_and_clean_pool_close", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var pool readBarrierDeadlinePool
			parent := newMockTokenParentCtx(30*time.Second, nil)

			// Observing Done() before release retires dc permanently and preserves Err().
			dc1 := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))
			doneCh1 := dc1.Done()
			require.NotNil(t, doneCh1)
			dc1.release()
			<-doneCh1
			require.ErrorIs(t, dc1.Err(), context.Canceled)
			pool.mu.Lock()
			require.Equal(t, 0, len(pool.ctxs), "Done()-observed context must retire")
			pool.mu.Unlock()

			// Warm a clean context + timer into pool, then close() must drain & stop all timers.
			dc2 := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))
			_, tok2, ok2, _ := dc2.InstallLocalTimerNotifyToken(noopReadBarrierWake)
			require.True(t, ok2)
			dc2.DetachLocalTimerNotifyToken(tok2)
			dc2.release()
			pool.mu.Lock()
			require.Equal(t, 1, len(pool.ctxs))
			require.Equal(t, 1, len(pool.timers))
			pool.mu.Unlock()

			pool.close()
			pool.mu.Lock()
			require.True(t, pool.closed)
			require.Empty(t, pool.ctxs)
			require.Empty(t, pool.timers)
			pool.mu.Unlock()

			// Post-close acquire stays functional and stops its timer on release without leaking.
			dc3 := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))
			_, tok3, ok3, _ := dc3.InstallLocalTimerNotifyToken(noopReadBarrierWake)
			require.True(t, ok3)
			dc3.DetachLocalTimerNotifyToken(tok3)
			dc3.release()
			pool.mu.Lock()
			require.Empty(t, pool.ctxs)
			require.Empty(t, pool.timers)
			pool.mu.Unlock()

			// open() re-enables pooling cleanly, then final close() leaves zero active timers for synctest.
			pool.open()
			dc4 := pool.acquire(parent, time.Now().Add(readSlotBarrierTimeout))
			_, tok4, ok4, _ := dc4.InstallLocalTimerNotifyToken(noopReadBarrierWake)
			require.True(t, ok4)
			dc4.DetachLocalTimerNotifyToken(tok4)
			dc4.release()
			pool.mu.Lock()
			require.Equal(t, 1, len(pool.ctxs))
			require.Equal(t, 1, len(pool.timers))
			pool.mu.Unlock()

			pool.close()
		})
	})
}

func newTestSingleNodeReadBarrierNode(t *testing.T, slotIDs ...multiraft.SlotID) *Node {
	t.Helper()
	ctx := context.Background()
	db, err := raftlog.Open(t.TempDir(), raftlog.Options{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	rt, err := multiraft.New(multiraft.Options{
		NodeID:       1,
		TickInterval: 5 * time.Millisecond,
		Workers:      1,
		Transport:    noopSlotTransport{},
		Raft: multiraft.RaftOptions{
			ElectionTick:  2,
			HeartbeatTick: 1,
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = rt.Close() })

	for _, id := range slotIDs {
		require.NoError(t, rt.BootstrapSlot(ctx, multiraft.BootstrapSlotRequest{
			Slot: multiraft.SlotOptions{
				ID:           id,
				Storage:      db.ForSlot(uint64(id)),
				StateMachine: noopSlotStateMachine{},
			},
			Voters:   []multiraft.NodeID{1},
			Campaign: true,
		}))
	}

	// Wait until all bootstrapped slots elect node 1 as leader and commit initial term entry.
	deadline := time.Now().Add(5 * time.Second)
	for _, id := range slotIDs {
		for {
			if err := rt.ReadBarrier(ctx, id); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("slot %d did not become ready for ReadBarrier in time", id)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	n := &Node{
		defaultSlotRuntime: rt,
	}
	n.started.Store(true)
	t.Cleanup(func() {
		n.readBarrierDeadlines.close()
	})
	return n
}

// TestNodeReadSlotBarrierDeadlinePoolIntegrationOptContract verifies that
// Node.ReadSlotBarrier and Node.ReadSlotBarriersInto use n.readBarrierDeadlines
// for longer/unbounded parents without calling parent.Done(), pass shorter
// deadlines through directly, and close the pool in Node.Stop().
func TestNodeReadSlotBarrierDeadlinePoolIntegrationOptContract(t *testing.T) {
	n := newTestSingleNodeReadBarrierNode(t, 1, 2)

	// 1. Long-deadline cancel-notify parent (*rpc.serviceExecContext-like):
	// both ReadSlotBarrier and ReadSlotBarriersInto must succeed without calling Done().
	rpcParent := newMockCancelNotifyParentCtx(30*time.Second, "rpc-val")
	require.NoError(t, n.ReadSlotBarrier(rpcParent, 1))
	require.Equal(t, int64(0), rpcParent.doneCalls.Load(), "ReadSlotBarrier must not call parent.Done()")
	require.False(t, rpcParent.hasNotify(), "ReadSlotBarrier must detach parent cancel notify")

	var errBuf [2]error
	errs := n.ReadSlotBarriersInto(rpcParent, []multiraft.SlotID{1, 2}, errBuf[:0])
	require.Len(t, errs, 2)
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	require.Equal(t, int64(0), rpcParent.doneCalls.Load(), "ReadSlotBarriersInto must not call parent.Done()")
	require.False(t, rpcParent.hasNotify(), "ReadSlotBarriersInto must detach parent cancel notify")

	// 2. Long-deadline multi-token parent (*slotproxy.cohortExecContext-like):
	cohortParent := newMockTokenParentCtx(14*time.Second, "cohort-val")
	require.NoError(t, n.ReadSlotBarrier(cohortParent, 1))
	errs = n.ReadSlotBarriersInto(cohortParent, []multiraft.SlotID{1, 2}, errBuf[:0])
	require.Len(t, errs, 2)
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	require.Equal(t, int64(0), cohortParent.doneCalls.Load(), "must not call cohort parent.Done()")
	require.Equal(t, 0, cohortParent.activeCount(), "must detach all cohort parent tokens")

	// Verify pool actually acquired and recycled contexts/timers during the long-deadline calls.
	n.readBarrierDeadlines.mu.Lock()
	pooledCtxs := len(n.readBarrierDeadlines.ctxs)
	n.readBarrierDeadlines.mu.Unlock()
	require.GreaterOrEqual(t, pooledCtxs, 1, "expected ReadSlotBarrier(s) to recycle into n.readBarrierDeadlines")

	// 3. Short-deadline parent (<= readSlotBarrierTimeout) passes straight through without wrapping.
	shortParent := newMockTokenParentCtx(2*time.Second, "short-val")
	ctxOut, dc := n.withReadSlotBarrierDeadline(shortParent)
	require.Nil(t, dc, "parent deadline <= readSlotBarrierTimeout must pass through without wrapper")
	require.Equal(t, context.Context(shortParent), ctxOut)
	require.NoError(t, n.ReadSlotBarrier(shortParent, 1))
	require.Equal(t, int64(0), shortParent.doneCalls.Load())

	// 4. Node.Stop closes n.readBarrierDeadlines and drains timers cleanly.
	require.NoError(t, n.Stop(context.Background()))
	n.readBarrierDeadlines.mu.Lock()
	closed := n.readBarrierDeadlines.closed
	remTimers := len(n.readBarrierDeadlines.timers)
	remCtxs := len(n.readBarrierDeadlines.ctxs)
	n.readBarrierDeadlines.mu.Unlock()
	require.True(t, closed, "Node.Stop must close n.readBarrierDeadlines")
	require.Zero(t, remTimers)
	require.Zero(t, remCtxs)
}

// TestReadBarrierDeadlineConcurrentRaceOptContract stress-tests concurrent
// acquire, multi-token install/detach, cancel-notify, Done(), parent cancel,
// and release under -race.
func TestReadBarrierDeadlineConcurrentRaceOptContract(t *testing.T) {
	var pool readBarrierDeadlinePool
	defer pool.close()

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				switch (id + i) % 3 {
				case 0:
					p := newMockTokenParentCtx(30*time.Second, id)
					dc := pool.acquire(p, time.Now().Add(50*time.Millisecond))
					var inner sync.WaitGroup
					for k := 0; k < 3; k++ {
						inner.Add(1)
						go func(k int) {
							defer inner.Done()
							_, tok, ok, _ := dc.InstallLocalTimerNotifyToken(noopReadBarrierWake)
							if ok {
								if k == 1 && i%4 == 0 {
									p.cancel(context.Canceled)
								}
								dc.DetachLocalTimerNotifyToken(tok)
							}
						}(k)
					}
					if i%5 == 0 {
						_ = dc.Done()
					}
					inner.Wait()
					dc.release()
				case 1:
					p := newMockCancelNotifyParentCtx(30*time.Second, id)
					dc := pool.acquire(p, time.Now().Add(50*time.Millisecond))
					_, tok, ok, _ := dc.InstallLocalTimerNotifyToken(noopReadBarrierWake)
					if i%3 == 0 {
						go p.cancel(context.Canceled)
					}
					if ok {
						dc.DetachLocalTimerNotifyToken(tok)
					}
					dc.release()
				default:
					p, cancel := context.WithCancel(context.Background())
					dc := pool.acquire(p, time.Now().Add(50*time.Millisecond))
					ok, _ := dc.InstallCancelNotify(noopReadBarrierWake)
					if i%2 == 0 {
						go cancel()
					} else {
						cancel()
					}
					if ok {
						dc.DetachCancelNotify()
					}
					dc.release()
				}
			}
		}(g)
	}
	wg.Wait()

	// Sanity check error preservation on canceled parent after stress.
	cp := newMockCancelNotifyParentCtx(30*time.Second, nil)
	cp.cancel(errors.New("boom"))
	dc := pool.acquire(cp, time.Now().Add(readSlotBarrierTimeout))
	require.EqualError(t, dc.Err(), "boom")
	dc.release()
}
