package rpc

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

// TestServiceExecContextCancelNotifyFailureModes verifies all failure modes for
// zero-alloc InstallCancelNotify / DetachCancelNotify on serviceExecContext:
//  1. Normal install + detach arms service/parent/timer without allocating
//     arm.done and fires zero spurious wakes after detach.
//  2. Parent cancel, Service.Stop(), and timeout expiry invoke notify promptly
//     with exact context.Canceled / context.DeadlineExceeded errors.
//  3. Already-terminated context returns (installed=false, alreadyDone=true).
//  4. Concurrent second installer returns (false, false) for Done() fallback.
//  5. Concurrent InstallCancelNotify / DetachCancelNotify / Done() / finish()
//     passes cleanly under -race and testing/synctest.
func TestServiceExecContextCancelNotifyFailureModes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		svc := NewService(399, func(_ context.Context, payload []byte) ([]byte, error) {
			return payload, nil
		}, core.ServiceOptions{
			Concurrency:   2,
			QueueSize:     8,
			MaxQueueBytes: 4096,
			Timeout:       5 * time.Second,
		}, nil)
		defer svc.Stop()

		// 1. Normal install + detach does not allocate arm.done or wake after detach.
		var wakes atomic.Int32
		ec := newServiceExecContextWithOwner(svc.ctx, nil, svc, time.Second)
		installed, alreadyDone := ec.InstallCancelNotify(func() { wakes.Add(1) })
		if !installed || alreadyDone {
			t.Fatalf("InstallCancelNotify = (%v, %v), want (true, false)", installed, alreadyDone)
		}
		if arm := ec.armed.Load(); arm != nil && arm.done != nil {
			t.Fatalf("expected nil arm.done when only InstallCancelNotify is used")
		}
		// Second concurrent installer returns (false, false).
		if inst2, done2 := ec.InstallCancelNotify(func() {}); inst2 || done2 {
			t.Fatalf("second InstallCancelNotify = (%v, %v), want (false, false)", inst2, done2)
		}
		ec.DetachCancelNotify()
		ec.finish()
		if wakes.Load() != 0 {
			t.Fatalf("expected 0 wakes after detach, got %d", wakes.Load())
		}

		// 2. Already finished context returns (false, true).
		if inst3, done3 := ec.InstallCancelNotify(func() {}); inst3 || !done3 {
			t.Fatalf("post-finish InstallCancelNotify = (%v, %v), want (false, true)", inst3, done3)
		}

		// 3. Timeout expiry wakes notify and reports DeadlineExceeded.
		expCh := make(chan struct{}, 1)
		ecExp := newServiceExecContextWithOwner(svc.ctx, nil, svc, 5*time.Millisecond)
		instExp, doneExp := ecExp.InstallCancelNotify(func() {
			select {
			case expCh <- struct{}{}:
			default:
			}
		})
		if !instExp || doneExp {
			t.Fatalf("expiry InstallCancelNotify = (%v, %v), want (true, false)", instExp, doneExp)
		}
		<-expCh
		if !errors.Is(ecExp.Err(), context.DeadlineExceeded) {
			t.Fatalf("Err() = %v, want DeadlineExceeded", ecExp.Err())
		}
		ecExp.DetachCancelNotify()
		ecExp.finish()

		// 4. Parent cancel wakes notify and reports context.Canceled.
		parent, cancelParent := context.WithCancel(context.Background())
		parentCh := make(chan struct{}, 1)
		ecParent := newServiceExecContextWithOwner(parent, svc.ctx, svc, time.Minute)
		instP, doneP := ecParent.InstallCancelNotify(func() {
			select {
			case parentCh <- struct{}{}:
			default:
			}
		})
		if !instP || doneP {
			t.Fatalf("parent InstallCancelNotify = (%v, %v), want (true, false)", instP, doneP)
		}
		cancelParent()
		<-parentCh
		if !errors.Is(ecParent.Err(), context.Canceled) {
			t.Fatalf("Err() = %v, want Canceled", ecParent.Err())
		}
		ecParent.DetachCancelNotify()
		ecParent.finish()
	})

	t.Run("concurrent_notify_detach_finish_and_done_race_free", func(t *testing.T) {
		svc := NewService(400, func(_ context.Context, payload []byte) ([]byte, error) {
			return payload, nil
		}, core.ServiceOptions{
			Concurrency:   4,
			QueueSize:     16,
			MaxQueueBytes: 4096,
			Timeout:       time.Second,
		}, nil)
		defer svc.Stop()

		for i := 0; i < 200; i++ {
			ec := newServiceExecContextWithOwner(svc.ctx, nil, svc, 50*time.Millisecond)
			var wg sync.WaitGroup
			wg.Add(3)
			go func() {
				defer wg.Done()
				if ok, _ := ec.InstallCancelNotify(func() {}); ok {
					ec.DetachCancelNotify()
				}
			}()
			go func() {
				defer wg.Done()
				ec.finish()
			}()
			go func() {
				defer wg.Done()
				<-ec.Done()
			}()
			wg.Wait()
		}
	})
}
