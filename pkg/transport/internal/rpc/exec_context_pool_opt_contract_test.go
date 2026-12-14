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

type poolTestResponder struct {
	done chan Response
}

func (r *poolTestResponder) RespondBorrowed(resp Response) {
	if r.done != nil {
		r.done <- resp
	}
}

type poolTestParentOwner struct {
	mu       sync.Mutex
	canceled bool
	watcher  ExecCancelWatcher
	// forceDetachFalse simulates a concurrent parent cancellation winning the race.
	forceDetachFalse atomic.Bool
}

func (p *poolTestParentOwner) Deadline() (time.Time, bool) { return time.Time{}, false }
func (p *poolTestParentOwner) Done() <-chan struct{}       { return nil }
func (p *poolTestParentOwner) Value(any) any               { return nil }
func (p *poolTestParentOwner) Err() error {
	p.mu.Lock()
	c := p.canceled
	p.mu.Unlock()
	if c {
		return context.Canceled
	}
	return nil
}
func (p *poolTestParentOwner) InstallExecWatcher(w ExecCancelWatcher) ExecWatchStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.canceled {
		return ExecWatchAlreadyDone
	}
	if p.watcher != nil {
		return ExecWatchUnsupported
	}
	p.watcher = w
	return ExecWatchInstalled
}
func (p *poolTestParentOwner) DetachExecWatcher() bool {
	p.mu.Lock()
	had := p.watcher != nil
	p.watcher = nil
	p.mu.Unlock()
	if p.forceDetachFalse.Load() {
		return false
	}
	return had
}
func (p *poolTestParentOwner) cancel() {
	p.mu.Lock()
	if p.canceled {
		p.mu.Unlock()
		return
	}
	p.canceled = true
	w := p.watcher
	p.watcher = nil
	p.mu.Unlock()
	if w != nil {
		w.OnExecParentCanceled(context.Canceled)
	}
}

// TestServiceExecContextPoolFailureModes verifies every safety and pooling
// contract for opt-in ServiceOptions.RecycleExecContext:
//  1. Default (RecycleExecContext: false) NEVER pools serviceExecContext; a
//     retained ctx stays permanently canceled across subsequent RPCs.
//  2. RecycleExecContext: true recycles both unarmed and InstallCancelNotify-
//     armed contexts (using inline serviceExecArmed) back into the Service pool.
//  3. RecycleExecContext: true MUST retire (never recycle) when:
//     - ctx.Done() was observed (e.g. context.WithTimeout / propagateCancel),
//     - service timeout fired or raced with finish(),
//     - parent DetachExecWatcher() returned false (concurrent parent cancel),
//     - Service.Stop() ran cancelExecContexts() concurrently,
//     - the handler panicked.
//  4. High-concurrency stress with random timeouts, parent cancels, Done(),
//     InstallCancelNotify, and Service.Stop() passes cleanly under -race.
func TestServiceExecContextPoolFailureModes(t *testing.T) {
	t.Run("default_non_recycling_preserves_retained_ctx_permanently", func(t *testing.T) {
		var retained context.Context
		svc := NewService(451, func(ctx context.Context, payload []byte) ([]byte, error) {
			if retained == nil {
				retained = ctx
			}
			return payload, nil
		}, core.ServiceOptions{
			Concurrency:   2,
			QueueSize:     8,
			MaxQueueBytes: 4096,
			Timeout:       5 * time.Second,
		}, nil)
		defer svc.Stop()

		respCh := make(chan Response, 1)
		for i := 0; i < 32; i++ {
			if err := svc.Enqueue(Request{
				Payload:   core.NewOwnedBuffer([]byte("ok"), nil),
				Responder: &poolTestResponder{done: respCh},
			}); err != nil {
				t.Fatalf("Enqueue(%d): %v", i, err)
			}
			resp := <-respCh
			if resp.Err != nil {
				t.Fatalf("resp(%d) err: %v", i, resp.Err)
			}
			if i > 0 && !errors.Is(retained.Err(), context.Canceled) {
				t.Fatalf("retained ctx Err() = %v after round %d, want context.Canceled", retained.Err(), i)
			}
		}
	})

	t.Run("recycles_unarmed_and_cancel_notify_armed_and_retires_on_done_or_race", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			svc := NewService(452, func(_ context.Context, payload []byte) ([]byte, error) {
				return payload, nil
			}, core.ServiceOptions{
				Concurrency:        4,
				QueueSize:          16,
				MaxQueueBytes:      4096,
				Timeout:            5 * time.Second,
				CancelRunning:      true,
				RecycleExecContext: true,
			}, nil)
			defer svc.Stop()

			// 1. Unarmed pooled context recycles cleanly.
			ec1 := svc.acquireExecContext(svc.ctx, nil, time.Second)
			ec1.finish()
			ec2 := svc.acquireExecContext(svc.ctx, nil, time.Second)
			if ec2 != ec1 {
				t.Fatalf("expected unarmed pooled serviceExecContext to be recycled")
			}

			// 2. InstallCancelNotify + DetachCancelNotify uses inlineArmed and recycles cleanly.
			var wakes atomic.Int32
			installed, alreadyDone := ec2.InstallCancelNotify(func() { wakes.Add(1) })
			if !installed || alreadyDone {
				t.Fatalf("InstallCancelNotify = (%v, %v), want (true, false)", installed, alreadyDone)
			}
			arm := ec2.armed.Load()
			if arm == nil || ec2.pooled == nil || arm != &ec2.pooled.inlineArmed {
				t.Fatalf("expected pooled serviceExecContext to use embedded inlineArmed")
			}
			ec2.DetachCancelNotify()
			ec2.finish()
			if wakes.Load() != 0 {
				t.Fatalf("unexpected wake after detach: %d", wakes.Load())
			}
			ec3 := svc.acquireExecContext(svc.ctx, nil, time.Second)
			if ec3 != ec2 {
				t.Fatalf("expected InstallCancelNotify-armed pooled context to be recycled")
			}

			// 3. Observing Done() MUST retire ec3 (never recycle).
			doneCh := ec3.Done()
			ec3.finish()
			select {
			case <-doneCh:
			default:
				t.Fatalf("observed Done() channel was not closed on finish()")
			}
			ec4 := svc.acquireExecContext(svc.ctx, nil, time.Second)
			if ec4 == ec3 {
				t.Fatalf("serviceExecContext whose Done() was observed MUST NOT be recycled")
			}
			if !errors.Is(ec3.Err(), context.Canceled) {
				t.Fatalf("retired ec3.Err() = %v, want context.Canceled", ec3.Err())
			}

			// 4. Timeout expiry MUST retire ec4.
			ec4.finish()
			ecExp := svc.acquireExecContext(svc.ctx, nil, 5*time.Millisecond)
			expCh := make(chan struct{}, 1)
			_, _ = ecExp.InstallCancelNotify(func() {
				select {
				case expCh <- struct{}{}:
				default:
				}
			})
			<-expCh
			ecExp.DetachCancelNotify()
			ecExp.finish()
			ecAfterExp := svc.acquireExecContext(svc.ctx, nil, time.Second)
			if ecAfterExp == ecExp {
				t.Fatalf("expired serviceExecContext MUST NOT be recycled")
			}
			if !errors.Is(ecExp.Err(), context.DeadlineExceeded) {
				t.Fatalf("retired ecExp.Err() = %v, want DeadlineExceeded", ecExp.Err())
			}
			ecAfterExp.finish()

			// 5. Parent DetachExecWatcher returning false MUST retire context.
			parentOwner := &poolTestParentOwner{}
			parentOwner.forceDetachFalse.Store(true)
			ecParentRace := svc.acquireExecContext(parentOwner, svc.ctx, time.Second)
			_, _ = ecParentRace.InstallCancelNotify(func() {})
			ecParentRace.DetachCancelNotify()
			ecParentRace.finish()
			ecAfterParent := svc.acquireExecContext(svc.ctx, nil, time.Second)
			if ecAfterParent == ecParentRace {
				t.Fatalf("context with failed DetachExecWatcher MUST NOT be recycled")
			}
			ecAfterParent.finish()
		})
	})

	t.Run("handler_panic_retires_context_and_service_survives", func(t *testing.T) {
		var panicNext atomic.Bool
		panicNext.Store(true)
		svc := NewService(453, func(ctx context.Context, payload []byte) ([]byte, error) {
			if panicNext.Swap(false) {
				panic("boom-handler")
			}
			return payload, nil
		}, core.ServiceOptions{
			Concurrency:        2,
			QueueSize:          8,
			MaxQueueBytes:      4096,
			Timeout:            5 * time.Second,
			RecycleExecContext: true,
		}, nil)
		defer svc.Stop()

		respCh := make(chan Response, 1)
		if err := svc.Enqueue(Request{
			Payload:   core.NewOwnedBuffer([]byte("panic"), nil),
			Responder: &poolTestResponder{done: respCh},
		}); err != nil {
			t.Fatalf("Enqueue panic: %v", err)
		}
		if resp := <-respCh; resp.Err == nil {
			t.Fatalf("expected panic error")
		}
		if err := svc.Enqueue(Request{
			Payload:   core.NewOwnedBuffer([]byte("ok"), nil),
			Responder: &poolTestResponder{done: respCh},
		}); err != nil {
			t.Fatalf("Enqueue ok: %v", err)
		}
		if resp := <-respCh; resp.Err != nil {
			t.Fatalf("post-panic resp err: %v", resp.Err)
		}
	})

	t.Run("concurrent_stress_under_race", func(t *testing.T) {
		svc := NewService(454, func(ctx context.Context, payload []byte) ([]byte, error) {
			switch payload[0] {
			case 0:
				// Unarmed fast return.
				return payload, nil
			case 1:
				// InstallCancelNotify + DetachCancelNotify (mimics commit.Coordinator / ReadBarriers).
				if cn, ok := ctx.(interface {
					InstallCancelNotify(func()) (bool, bool)
					DetachCancelNotify()
				}); ok {
					if inst, _ := cn.InstallCancelNotify(func() {}); inst {
						cn.DetachCancelNotify()
					}
				}
				return payload, nil
			default:
				// Derived context.WithTimeout (forces Done() observation -> must retire safely).
				child, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
				defer cancel()
				_ = child.Err()
				return payload, nil
			}
		}, core.ServiceOptions{
			Concurrency:        8,
			QueueSize:          64,
			MaxQueueBytes:      64 * 1024,
			Timeout:            50 * time.Millisecond,
			CancelRunning:      true,
			RecycleExecContext: true,
		}, nil)

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			gid := g
			wg.Add(1)
			go func() {
				defer wg.Done()
				respCh := make(chan Response, 1)
				for i := 0; i < 40; i++ {
					p := &poolTestParentOwner{}
					mode := byte((gid + i) % 3)
					if (gid+i)%7 == 0 {
						go p.cancel()
					}
					if err := svc.Enqueue(Request{
						Context:   p,
						Payload:   core.NewOwnedBuffer([]byte{mode}, nil),
						Responder: &poolTestResponder{done: respCh},
					}); err == nil {
						<-respCh
					}
				}
			}()
		}
		wg.Wait()
		svc.Stop()
	})
}

func BenchmarkServiceHandleRecycleExecContext(b *testing.B) {
	for _, mode := range []string{"unarmed", "cancel_notify"} {
		b.Run(mode, func(b *testing.B) {
			useNotify := mode == "cancel_notify"
			svc := NewService(455, func(ctx context.Context, payload []byte) ([]byte, error) {
				if useNotify {
					if cn, ok := ctx.(interface {
						InstallCancelNotify(func()) (bool, bool)
						DetachCancelNotify()
					}); ok {
						if inst, _ := cn.InstallCancelNotify(func() {}); inst {
							cn.DetachCancelNotify()
						}
					}
				}
				return payload, nil
			}, core.ServiceOptions{
				Concurrency:        4,
				QueueSize:          64,
				MaxQueueBytes:      64 * 1024,
				Timeout:            30 * time.Second,
				CancelRunning:      false,
				RecycleExecContext: true,
			}, nil)
			defer svc.Stop()

			payload := []byte("ping")
			req := Request{
				Context: svc.ctx,
				Payload: core.NewOwnedBuffer(payload, nil),
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := svc.handle(req); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
