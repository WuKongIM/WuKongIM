package message

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type ephemeralTestAdmission struct {
	fn func(SendBatchItem, func(SendBatchItemResult)) error
}

func (a *ephemeralTestAdmission) Submit(items []SendBatchItem, complete func([]SendBatchItemResult)) error {
	if len(items) != 1 {
		return errors.New("expected 1 item")
	}
	return a.SubmitOne(items[0], func(res SendBatchItemResult) {
		complete([]SendBatchItemResult{res})
	})
}

func (a *ephemeralTestAdmission) SubmitOne(item SendBatchItem, complete func(SendBatchItemResult)) error {
	return a.fn(item, complete)
}

func (a *ephemeralTestAdmission) ReleasesItemContextsBeforeCallback() bool {
	return true
}

type retainingTestAdmission struct {
	mu       sync.Mutex
	captured []context.Context
}

func (a *retainingTestAdmission) Submit(items []SendBatchItem, complete func([]SendBatchItemResult)) error {
	a.mu.Lock()
	for _, item := range items {
		a.captured = append(a.captured, item.Context)
	}
	a.mu.Unlock()
	complete([]SendBatchItemResult{{Result: SendResult{Reason: ReasonSuccess, MessageID: 1, MessageSeq: 1}}})
	return nil
}

// TestSendDeadlineRecycleOptContract locks the safety and allocation invariants
// for clean-only sendDeadlineContext recycling:
//  1. Clean submitBatchEachOne with an ephemeralContextBatchAdmission reuses
//     pooled *sendDeadlineContext instances with 0 allocs/op on both unarmed
//     and InstallLocalTimerNotify+DetachLocalTimerNotify paths.
//  2. Non-ephemeral BatchAdmission mocks NEVER recycle *sendDeadlineContext so
//     retained item.Context continues reporting context.Canceled after return.
//  3. Done() observation, parent cancellation, expiry, submit/emit errors, and
//     undetached notify hooks always retire the context rather than recycling.
//  4. Pool capacity stays bounded and pool.close() drains timers/contexts cleanly
//     inside testing/synctest.
//  5. Concurrent clean/cancel/timeout/Done() traffic passes cleanly under -race.
func TestSendDeadlineRecycleOptContract(t *testing.T) {
	t.Run("clean_ephemeral_recycles_zero_allocs", func(t *testing.T) {
		var sawCtxPtr atomic.Pointer[sendDeadlineContext]
		var useNotify atomic.Bool
		var noopWake = func() {}
		adm := &ephemeralTestAdmission{
			fn: func(item SendBatchItem, complete func(SendBatchItemResult)) error {
				dc, ok := item.Context.(*sendDeadlineContext)
				if !ok {
					t.Errorf("expected *sendDeadlineContext, got %T", item.Context)
				} else {
					sawCtxPtr.Store(dc)
					if useNotify.Load() {
						_, inst, already := dc.InstallLocalTimerNotify(noopWake)
						if !inst || already {
							t.Errorf("InstallLocalTimerNotify = (%v, %v), want (true, false)", inst, already)
						}
						dc.DetachLocalTimerNotify()
					}
				}
				// Clear local copy before callback (mirrors OrderedSubmitter contract).
				item.Context = nil
				complete(SendBatchItemResult{Result: SendResult{Reason: ReasonSuccess, MessageID: 7, MessageSeq: 1}})
				return nil
			},
		}
		app := New(Options{BatchAdmission: adm})
		defer app.deadlinePool.close()

		emit := func(int, SendBatchItemResult) error { return nil }
		complete := func(error) {}
		deadline := time.Now().Add(time.Minute)
		item := [1]SendBatchItem{{
			Context:  context.Background(),
			Deadline: deadline,
			Command:  SendCommand{FromUID: "u1", ChannelID: "g1", ChannelType: 2},
		}}

		// Warm up singleSubmitCallbackPool and sendDeadlinePool.
		if err := app.SubmitBatchEach(item[:], emit, complete); err != nil {
			t.Fatalf("warmup 1: %v", err)
		}
		firstPtr := sawCtxPtr.Load()
		if firstPtr == nil {
			t.Fatal("expected *sendDeadlineContext on first call")
		}
		if err := app.SubmitBatchEach(item[:], emit, complete); err != nil {
			t.Fatalf("warmup 2: %v", err)
		}
		if got := sawCtxPtr.Load(); got != firstPtr {
			t.Fatalf("expected pooled *sendDeadlineContext reuse (%p != %p)", got, firstPtr)
		}

		// Also verify InstallLocalTimerNotify + DetachLocalTimerNotify recycles.
		useNotify.Store(true)
		if err := app.SubmitBatchEach(item[:], emit, complete); err != nil {
			t.Fatalf("notify warmup 1: %v", err)
		}
		notifyPtr := sawCtxPtr.Load()
		if err := app.SubmitBatchEach(item[:], emit, complete); err != nil {
			t.Fatalf("notify warmup 2: %v", err)
		}
		if got := sawCtxPtr.Load(); got != notifyPtr {
			t.Fatalf("expected InstallLocalTimerNotify *sendDeadlineContext reuse (%p != %p)", got, notifyPtr)
		}

		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				if err := app.SubmitBatchEach(item[:], emit, complete); err != nil {
					t.Fatalf("SubmitBatchEach: %v", err)
				}
			})
			if allocs != 0 {
				t.Fatalf("warm SubmitBatchEach(1) with ephemeral admission + local-timer notify allocs/op = %.1f, want 0", allocs)
			}
		}
	})

	t.Run("non_ephemeral_admission_never_recycles", func(t *testing.T) {
		adm := &retainingTestAdmission{}
		app := New(Options{BatchAdmission: adm})
		defer app.deadlinePool.close()

		emit := func(int, SendBatchItemResult) error { return nil }
		complete := func(error) {}
		for i := 0; i < 4; i++ {
			item := [1]SendBatchItem{{
				Context:  context.Background(),
				Deadline: time.Now().Add(time.Minute),
				Command:  SendCommand{FromUID: "u1", ChannelID: "g1", ChannelType: 2},
			}}
			if err := app.SubmitBatchEach(item[:], emit, complete); err != nil {
				t.Fatalf("SubmitBatchEach(%d): %v", i, err)
			}
		}
		if len(adm.captured) != 4 {
			t.Fatalf("captured = %d, want 4", len(adm.captured))
		}
		for i, ctx := range adm.captured {
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatalf("captured[%d].Err() = %v, want context.Canceled", i, ctx.Err())
			}
			for j := i + 1; j < len(adm.captured); j++ {
				if adm.captured[i] == adm.captured[j] {
					t.Fatalf("non-ephemeral admission reused context pointer across calls %d and %d", i, j)
				}
			}
		}
	})

	t.Run("dirty_and_error_paths_retire_without_recycling", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var pool sendDeadlinePool
			defer pool.close()

			// 1. Done() observed -> must retire and remain closed/canceled forever.
			dcDone := pool.acquire(context.Background(), time.Now().Add(time.Minute))
			doneCh := dcDone.Done()
			dcDone.release()
			select {
			case <-doneCh:
			default:
				t.Fatal("Done() channel not closed after release")
			}
			if !errors.Is(dcDone.Err(), context.Canceled) {
				t.Fatalf("dcDone.Err() = %v, want Canceled", dcDone.Err())
			}
			dcNext := pool.acquire(context.Background(), time.Now().Add(time.Minute))
			if dcNext == dcDone {
				t.Fatal("Done()-observed sendDeadlineContext was erroneously recycled")
			}
			dcNext.release()

			// 2. Timer fired -> must retire and remain DeadlineExceeded.
			dcExp := pool.acquire(context.Background(), time.Now().Add(10*time.Millisecond))
			woken := false
			_, inst, already := dcExp.InstallLocalTimerNotify(func() { woken = true })
			if !inst || already {
				t.Fatalf("InstallLocalTimerNotify = (%v, %v)", inst, already)
			}
			time.Sleep(10 * time.Millisecond)
			synctest.Wait()
			if !woken {
				t.Fatal("expected timer wake before release")
			}
			dcExp.DetachLocalTimerNotify()
			dcExp.release()
			if !errors.Is(dcExp.Err(), context.DeadlineExceeded) {
				t.Fatalf("dcExp.Err() = %v, want DeadlineExceeded", dcExp.Err())
			}
			dcAfterExp := pool.acquire(context.Background(), time.Now().Add(time.Minute))
			if dcAfterExp == dcExp {
				t.Fatal("expired sendDeadlineContext was erroneously recycled")
			}
			dcAfterExp.release()

			// 3. Parent canceled -> must retire and remain Canceled.
			pCtx, pCancel := context.WithCancel(context.Background())
			dcParent := pool.acquire(pCtx, time.Now().Add(time.Minute))
			pCancel()
			dcParent.release()
			if !errors.Is(dcParent.Err(), context.Canceled) {
				t.Fatalf("dcParent.Err() = %v, want Canceled", dcParent.Err())
			}
			dcAfterParent := pool.acquire(context.Background(), time.Now().Add(time.Minute))
			if dcAfterParent == dcParent {
				t.Fatal("parent-canceled sendDeadlineContext was erroneously recycled")
			}
			dcAfterParent.release()

			// 4. Undetached InstallLocalTimerNotify -> must wake and retire.
			dcUndetached := pool.acquire(context.Background(), time.Now().Add(time.Minute))
			undetachedWoken := false
			_, inst, already = dcUndetached.InstallLocalTimerNotify(func() { undetachedWoken = true })
			if !inst || already {
				t.Fatalf("InstallLocalTimerNotify = (%v, %v)", inst, already)
			}
			dcUndetached.release()
			if !undetachedWoken {
				t.Fatal("undetached notify was not woken on release")
			}
			dcAfterUndetached := pool.acquire(context.Background(), time.Now().Add(time.Minute))
			if dcAfterUndetached == dcUndetached {
				t.Fatal("undetached sendDeadlineContext was erroneously recycled")
			}
			dcAfterUndetached.release()

			// 5. Pool capacity stays bounded by maxSendDeadlineContexts.
			held := make([]*sendDeadlineContext, maxSendDeadlineContexts+16)
			for i := range held {
				held[i] = pool.acquire(context.Background(), time.Now().Add(time.Minute))
			}
			for _, dc := range held {
				dc.release()
			}
			pool.mu.Lock()
			pooledCount := len(pool.ctxs)
			pool.mu.Unlock()
			if pooledCount > maxSendDeadlineContexts {
				t.Fatalf("pooled contexts = %d, want <= %d", pooledCount, maxSendDeadlineContexts)
			}
		})
	})

	t.Run("submit_error_retires_context", func(t *testing.T) {
		var saw []*sendDeadlineContext
		adm := &ephemeralTestAdmission{
			fn: func(item SendBatchItem, complete func(SendBatchItemResult)) error {
				dc := item.Context.(*sendDeadlineContext)
				saw = append(saw, dc)
				item.Context = nil
				complete(SendBatchItemResult{Err: errors.New("boom")})
				return nil
			},
		}
		app := New(Options{BatchAdmission: adm})
		defer app.deadlinePool.close()

		item := [1]SendBatchItem{{
			Context:  context.Background(),
			Deadline: time.Now().Add(time.Minute),
			Command:  SendCommand{FromUID: "u1", ChannelID: "g1", ChannelType: 2},
		}}
		_ = app.SubmitBatchEach(item[:], func(int, SendBatchItemResult) error { return nil }, func(error) {})
		_ = app.SubmitBatchEach(item[:], func(int, SendBatchItemResult) error { return nil }, func(error) {})
		if len(saw) != 2 || saw[0] == saw[1] {
			t.Fatalf("error result must not recycle context: saw=%v", saw)
		}
		if !errors.Is(saw[0].Err(), context.Canceled) {
			t.Fatalf("saw[0].Err() = %v, want Canceled", saw[0].Err())
		}
	})

	t.Run("concurrent_race_stress", func(t *testing.T) {
		var mode atomic.Uint64
		adm := &ephemeralTestAdmission{
			fn: func(item SendBatchItem, complete func(SendBatchItemResult)) error {
				m := mode.Add(1) % 4
				ctx := item.Context
				switch m {
				case 0:
					// Unarmed clean completion.
				case 1:
					if ltn, ok := ctx.(sendDeadlineLocalTimerNotifier); ok {
						if _, inst, _ := ltn.InstallLocalTimerNotify(func() {}); inst {
							ltn.DetachLocalTimerNotify()
						}
					}
				case 2:
					_ = ctx.Done()
				case 3:
					item.Context = nil
					complete(SendBatchItemResult{Err: errors.New("transient")})
					return nil
				}
				item.Context = nil
				complete(SendBatchItemResult{Result: SendResult{Reason: ReasonSuccess, MessageID: 1, MessageSeq: 1}})
				return nil
			},
		}
		app := New(Options{BatchAdmission: adm})
		defer app.deadlinePool.close()

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 64; i++ {
					parent, cancel := context.WithCancel(context.Background())
					if i%7 == 0 {
						cancel()
					}
					item := [1]SendBatchItem{{
						Context:  parent,
						Deadline: time.Now().Add(50 * time.Millisecond),
						Command:  SendCommand{FromUID: "u1", ChannelID: "g1", ChannelType: 2},
					}}
					_ = app.SubmitBatchEach(item[:], func(int, SendBatchItemResult) error { return nil }, func(error) {})
					cancel()
				}
			}()
		}
		wg.Wait()
	})
}
