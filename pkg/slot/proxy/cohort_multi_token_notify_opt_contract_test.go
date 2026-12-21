package proxy

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type cohortMultiTokenNotifyIface interface {
	InstallLocalTimerNotifyToken(notify func()) (parentDone <-chan struct{}, token uint64, installed bool, alreadyDone bool)
	DetachLocalTimerNotifyToken(token uint64)
}

// TestCohortMultiTokenNotifyOptContract defines all failure modes for
// multi-token cancel notification on cohortExecContext:
//  1. cohortExecContext implements InstallLocalTimerNotifyToken / DetachLocalTimerNotifyToken.
//  2. Installing 2..12 concurrent tokens (plus legacy InstallCancelNotify)
//     succeeds with distinct tokens, nil parentDone, doneObserved == false,
//     and 0 Done() channel allocations.
//  3. terminate() invokes every attached callback outside c.mu (callbacks may
//     safely query Err()/Detach), skips detached tokens, and subsequent installs
//     report alreadyDone == true.
//  4. After detaching all tokens and canceling normally, canRecycle() returns
//     true and steady-state Install+Detach allocates 0.
//  5. Concurrent InstallLocalTimerNotifyToken / DetachLocalTimerNotifyToken /
//     InstallCancelNotify / terminate / Done passes cleanly under -race.
func TestCohortMultiTokenNotifyOptContract(t *testing.T) {
	store := &Store{}

	t.Run("multi_token_install_detach_and_recycle", func(t *testing.T) {
		ec := &cohortExecContext{store: store}
		ec.setDeadline(time.Now().Add(5 * time.Second))

		var iface any = ec
		tn, ok := iface.(cohortMultiTokenNotifyIface)
		if !ok {
			t.Fatalf("*cohortExecContext does not implement InstallLocalTimerNotifyToken/DetachLocalTimerNotifyToken")
		}

		var woke [10]atomic.Int32
		tokens := make([]uint64, 10)
		seen := make(map[uint64]struct{}, 10)
		for i := 0; i < 10; i++ {
			idx := i
			parentDone, tok, installed, alreadyDone := tn.InstallLocalTimerNotifyToken(func() {
				woke[idx].Add(1)
				// Calling Err() and Detach from callback must not deadlock.
				_ = ec.Err()
				tn.DetachLocalTimerNotifyToken(tokens[idx])
			})
			if parentDone != nil || !installed || alreadyDone || tok == 0 {
				t.Fatalf("install[%d] = (parent=%v tok=%d installed=%v alreadyDone=%v), want (nil, >0, true, false)",
					i, parentDone, tok, installed, alreadyDone)
			}
			if _, dup := seen[tok]; dup {
				t.Fatalf("duplicate token %d", tok)
			}
			seen[tok] = struct{}{}
			tokens[i] = tok
		}

		// Legacy single-slot InstallCancelNotify can coexist with token subscribers.
		var legacyWoke atomic.Int32
		if inst, done := ec.InstallCancelNotify(func() { legacyWoke.Add(1) }); !inst || done {
			t.Fatalf("InstallCancelNotify = (%v, %v), want (true, false)", inst, done)
		}
		if inst2, done2 := ec.InstallCancelNotify(func() {}); inst2 || done2 {
			t.Fatalf("second InstallCancelNotify = (%v, %v), want (false, false)", inst2, done2)
		}

		// Detach even-indexed tokens before cancel; they must not be woken.
		for i := 0; i < 10; i += 2 {
			tn.DetachLocalTimerNotifyToken(tokens[i])
		}
		if ec.doneObserved.Load() {
			t.Fatal("doneObserved must stay false when only token/cancel notify is used")
		}

		ec.cancel()
		for i := 0; i < 10; i++ {
			want := int32(0)
			if i%2 == 1 {
				want = 1
			}
			if got := woke[i].Load(); got != want {
				t.Fatalf("woke[%d] = %d, want %d", i, got, want)
			}
		}
		if legacyWoke.Load() != 1 {
			t.Fatalf("legacyWoke = %d, want 1", legacyWoke.Load())
		}
		if !ec.canRecycle() {
			t.Fatal("canRecycle() = false after clean multi-token notify cancel, want true")
		}

		// Post-cancel install reports alreadyDone=true.
		if _, _, inst, done := tn.InstallLocalTimerNotifyToken(func() {}); inst || !done {
			t.Fatalf("post-cancel install = (inst=%v done=%v), want (false, true)", inst, done)
		}
	})

	t.Run("zero_alloc_steady_token_install_detach", func(t *testing.T) {
		ec := &cohortExecContext{store: store}
		ec.setDeadline(time.Now().Add(30 * time.Second))
		defer ec.cancel()

		tn := any(ec).(cohortMultiTokenNotifyIface)
		noop := func() {}
		// Warm timer arming once.
		_, tok0, _, _ := tn.InstallLocalTimerNotifyToken(noop)
		tn.DetachLocalTimerNotifyToken(tok0)

		allocs := testing.AllocsPerRun(1000, func() {
			_, t1, ok1, _ := tn.InstallLocalTimerNotifyToken(noop)
			_, t2, ok2, _ := tn.InstallLocalTimerNotifyToken(noop)
			_, t3, ok3, _ := tn.InstallLocalTimerNotifyToken(noop)
			if !ok1 || !ok2 || !ok3 {
				t.Fatalf("install failed: %v %v %v", ok1, ok2, ok3)
			}
			tn.DetachLocalTimerNotifyToken(t2)
			tn.DetachLocalTimerNotifyToken(t1)
			tn.DetachLocalTimerNotifyToken(t3)
		})
		if allocs != 0 {
			t.Fatalf("3-way token install/detach allocs/op = %.2f, want 0", allocs)
		}
	})

	t.Run("concurrent_race_safety", func(t *testing.T) {
		for round := 0; round < 20; round++ {
			ec := &cohortExecContext{store: store}
			ec.setDeadline(time.Now().Add(5 * time.Second))
			tn := any(ec).(cohortMultiTokenNotifyIface)
			var wg sync.WaitGroup
			for g := 0; g < 8; g++ {
				wg.Add(1)
				go func(id int) {
					defer wg.Done()
					_, tok, inst, _ := tn.InstallLocalTimerNotifyToken(func() {
						_ = ec.Err()
					})
					if id%3 == 0 {
						_, _ = ec.InstallCancelNotify(func() {})
						ec.DetachCancelNotify()
					}
					if inst {
						tn.DetachLocalTimerNotifyToken(tok)
					}
					_ = context.Cause(ec)
				}(g)
			}
			ec.cancel()
			wg.Wait()
		}
	})
}
