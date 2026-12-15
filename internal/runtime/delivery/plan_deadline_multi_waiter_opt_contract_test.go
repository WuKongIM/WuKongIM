package delivery

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type tokenNotifyIface interface {
	InstallLocalTimerNotifyToken(notify func()) (parentDone <-chan struct{}, token uint64, installed bool, alreadyDone bool)
	DetachLocalTimerNotifyToken(token uint64)
}

// TestPlanDeadlineMultiWaiterTokenOptContract defines all failure modes for
// concurrent multi-waiter InstallLocalTimerNotifyToken on planDeadlineContext
// before implementation:
//  1. Up to 4 concurrent waiters install and detach independently without
//     triggering Done() or falling back.
//  2. A 5th concurrent waiter cleanly returns installed=false (not alreadyDone)
//     so callers fall back safely; detaching one slot frees it for reuse.
//  3. Duplicate or stale DetachLocalTimerNotifyToken(oldToken) never detaches a
//     newer waiter occupying the recycled slot.
//  4. Timer expiry and parent cancellation wake EVERY currently installed waiter
//     exactly once, and never wake already-detached waiters.
//  5. Concurrent install/detach/cancel stress is race-free and recycles timers.
func TestPlanDeadlineMultiWaiterTokenOptContract(t *testing.T) {
	var pool planDeadlinePool
	defer pool.drain()

	// 1 & 2. 4 concurrent waiters succeed; 5th rejects; freeing 1 allows reuse; stale token ignored.
	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()
	dc := pool.acquire(parent, time.Minute)
	defer dc.cancel()

	var iface any = dc
	tn, ok := iface.(tokenNotifyIface)
	if !ok {
		t.Fatal("planDeadlineContext must implement InstallLocalTimerNotifyToken / DetachLocalTimerNotifyToken")
	}

	var fired [5]atomic.Int32
	var tokens [4]uint64
	for i := 0; i < 4; i++ {
		idx := i
		pd, tok, inst, alreadyDone := tn.InstallLocalTimerNotifyToken(func() { fired[idx].Add(1) })
		if !inst || alreadyDone || tok == 0 || pd != parent.Done() {
			t.Fatalf("slot %d install = (pd=%v, tok=%d, inst=%v, done=%v)", i, pd, tok, inst, alreadyDone)
		}
		tokens[i] = tok
	}
	// 5th must reject cleanly without mutating state.
	if _, tok, inst, alreadyDone := tn.InstallLocalTimerNotifyToken(func() { fired[4].Add(1) }); inst || alreadyDone || tok != 0 {
		t.Fatalf("5th waiter should reject cleanly, got tok=%d inst=%v done=%v", tok, inst, alreadyDone)
	}

	// Detach slot 1, install waiter 4 into freed slot, then detach STALE tokens[1] again.
	tn.DetachLocalTimerNotifyToken(tokens[1])
	_, tok4, inst4, done4 := tn.InstallLocalTimerNotifyToken(func() { fired[4].Add(1) })
	if !inst4 || done4 || tok4 == 0 || tok4 == tokens[1] {
		t.Fatalf("reused slot install = (tok=%d prev=%d inst=%v done=%v)", tok4, tokens[1], inst4, done4)
	}
	// Stale detach must NOT remove waiter 4!
	tn.DetachLocalTimerNotifyToken(tokens[1])

	// Cancel dc: waiters 0, 2, 3, 4 must all fire; detached waiter 1 must NOT fire.
	dc.cancel()
	if fired[0].Load() != 1 || fired[2].Load() != 1 || fired[3].Load() != 1 || fired[4].Load() != 1 {
		t.Fatalf("active waiters fired = [%d,%d,%d,%d], want [1,1,1,1]", fired[0].Load(), fired[2].Load(), fired[3].Load(), fired[4].Load())
	}
	if fired[1].Load() != 0 {
		t.Fatalf("detached waiter 1 fired %d times, want 0", fired[1].Load())
	}

	// 3. Timer expiry wakes all 3 installed waiters simultaneously without Done().
	dcExp := pool.acquire(context.Background(), 20*time.Millisecond)
	defer dcExp.cancel()
	var expTN tokenNotifyIface = dcExp
	var wg sync.WaitGroup
	wg.Add(3)
	var expFired [3]atomic.Int32
	for i := 0; i < 3; i++ {
		idx := i
		_, tok, inst, alreadyDone := expTN.InstallLocalTimerNotifyToken(func() {
			if expFired[idx].Add(1) == 1 {
				wg.Done()
			}
		})
		if !inst || alreadyDone || tok == 0 {
			t.Fatalf("expiry slot %d failed to install", i)
		}
	}
	doneCh := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneCh)
	}()
	select {
	case <-doneCh:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for all 3 multi-waiters to wake on timer expiry")
	}
	if dcExp.Err() != context.DeadlineExceeded {
		t.Fatalf("dcExp.Err() = %v, want DeadlineExceeded", dcExp.Err())
	}

	// 4. Parent localTimerNotifier chaining wakes all waiters and detaches parent only once last waiter detaches.
	outer := pool.acquire(context.Background(), time.Minute)
	inner := pool.acquire(outer, time.Minute)
	var innerTN tokenNotifyIface = inner
	var pFired [2]atomic.Int32
	_, tA, instA, _ := innerTN.InstallLocalTimerNotifyToken(func() { pFired[0].Add(1) })
	_, tB, instB, _ := innerTN.InstallLocalTimerNotifyToken(func() { pFired[1].Add(1) })
	if !instA || !instB {
		t.Fatalf("chained install failed: %v %v", instA, instB)
	}
	innerTN.DetachLocalTimerNotifyToken(tA)
	// Outer cancel must still wake remaining waiter tB!
	outer.cancel()
	if pFired[0].Load() != 0 || pFired[1].Load() != 1 {
		t.Fatalf("chained parent cancel fired = [%d,%d], want [0,1]", pFired[0].Load(), pFired[1].Load())
	}
	innerTN.DetachLocalTimerNotifyToken(tB)
	inner.cancel()

	// 5. Concurrent race stress across multiple waiters + cancel.
	for round := 0; round < 32; round++ {
		c := pool.acquire(context.Background(), 50*time.Millisecond)
		var cTN tokenNotifyIface = c
		var rwg sync.WaitGroup
		for w := 0; w < 6; w++ {
			rwg.Add(1)
			go func() {
				defer rwg.Done()
				_, tok, inst, _ := cTN.InstallLocalTimerNotifyToken(func() {})
				if inst {
					time.Sleep(time.Microsecond)
					cTN.DetachLocalTimerNotifyToken(tok)
				}
			}()
		}
		if round%2 == 0 {
			c.cancel()
		}
		rwg.Wait()
		c.cancel()
	}
}

func BenchmarkPlanDeadlineMultiWaiterInstallDetach(b *testing.B) {
	var pool planDeadlinePool
	defer pool.drain()
	dc := pool.acquire(context.Background(), time.Minute)
	defer dc.cancel()
	var tn tokenNotifyIface = dc
	fn := func() {}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, t1, ok1, _ := tn.InstallLocalTimerNotifyToken(fn)
		_, t2, ok2, _ := tn.InstallLocalTimerNotifyToken(fn)
		if !ok1 || !ok2 {
			b.Fatal("install failed")
		}
		tn.DetachLocalTimerNotifyToken(t1)
		tn.DetachLocalTimerNotifyToken(t2)
	}
}
