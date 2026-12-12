package channelappend

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

type ctxInspectRemote struct {
	mu      sync.Mutex
	seenCtx context.Context
	wait    bool
}

func (r *ctxInspectRemote) ForwardSendBatch(ctx context.Context, _ AuthorityTarget, items []SendBatchItem) []SendBatchItemResult {
	r.mu.Lock()
	r.seenCtx = ctx
	wait := r.wait
	r.mu.Unlock()
	if wait {
		<-ctx.Done()
		out := make([]SendBatchItemResult, len(items))
		for i := range out {
			out[i].Err = ctx.Err()
		}
		return out
	}
	out := make([]SendBatchItemResult, len(items))
	for i := range out {
		out[i].Result = SendResult{MessageID: uint64(i + 1), MessageSeq: uint64(i + 1), Reason: ReasonSuccess}
	}
	return out
}

// TestForwardDeadlineReuseAndShardAdmissionOptContract verifies:
//  1. When caller ctx already has a deadline sooner than or equal to ForwardTimeout,
//     forwardBatch passes caller ctx directly without allocating a redundant
//     context.WithCancel wrapper, and caller timeout still invalidates the route
//     without retrying.
//  2. When caller ctx has no deadline or a later deadline than ForwardTimeout,
//     forwardBatch wraps it with a tighter ForwardTimeout context so an
//     unresponsive leader triggers errRouterForwardTimeout without canceling caller ctx.
//  3. Pre-bound shard.releaseAdmissionFn releases shard admission capacity
//     exactly once across burst saturation, completion, and re-admission.
func TestForwardDeadlineReuseAndShardAdmissionOptContract(t *testing.T) {
	t.Run("sooner_caller_deadline_reuses_caller_ctx_directly", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			old := routerTarget("ch-sooner", 2, 8)
			resolver := &routerResolverForTest{targets: []AuthorityTarget{old}}
			remote := &ctxInspectRemote{}
			router := NewRouter(RouterOptions{
				LocalNodeID: 7, ForwardTimeout: 5 * time.Second,
				Resolver: resolver, Remote: remote,
			})
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()

			item := routerItem("sender", "ch-sooner", 2)
			item.Context = ctx
			got := router.SendBatch([]SendBatchItem{item})
			if len(got) != 1 || got[0].Err != nil || got[0].Result.Reason != ReasonSuccess {
				t.Fatalf("got = %+v, want success", got)
			}
			if remote.seenCtx != ctx {
				t.Fatalf("expected forwardBatch to pass caller ctx directly when caller deadline is sooner than ForwardTimeout")
			}
		})
	})

	t.Run("sooner_caller_deadline_expiry_still_invalidates_without_retry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			old := routerTarget("ch-sooner-expire", 2, 8)
			resolver := &routerResolverForTest{targets: []AuthorityTarget{old}}
			remote := &ctxInspectRemote{wait: true}
			router := NewRouter(RouterOptions{
				LocalNodeID: 7, ForwardTimeout: 5 * time.Second,
				Resolver: resolver, Remote: remote,
			})
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()

			item := routerItem("sender", "ch-sooner-expire", 2)
			item.Context = ctx
			got := router.SendBatch([]SendBatchItem{item})
			if len(got) != 1 || !errors.Is(got[0].Err, context.DeadlineExceeded) {
				t.Fatalf("got = %+v, want DeadlineExceeded", got)
			}
			if len(resolver.invalidated) != 1 {
				t.Fatalf("invalidations = %d, want 1", len(resolver.invalidated))
			}
		})
	})

	t.Run("later_or_absent_caller_deadline_applies_independent_forward_timeout", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			old := routerTarget("ch-later", 2, 8)
			current := routerTarget("ch-later", 2, 7)
			resolver := &routerResolverForTest{targets: []AuthorityTarget{old, current}}
			remote := &ctxInspectRemote{wait: true}
			local := &routerLocalSubmitterForTest{results: []SendBatchItemResult{{Result: SendResult{MessageID: 9, MessageSeq: 1, Reason: ReasonSuccess}}}}
			router := NewRouter(RouterOptions{
				LocalNodeID: 7, ForwardTimeout: 100 * time.Millisecond,
				Resolver: resolver, Local: local, Remote: remote,
			})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			item := routerItem("sender", "ch-later", 2)
			item.Context = ctx
			item.Command.ClientMsgNo = "k1"
			got := router.SendBatch([]SendBatchItem{item})
			if len(got) != 1 || got[0].Err != nil || got[0].Result.MessageID != 9 {
				t.Fatalf("got = %+v, want retry success on local", got)
			}
			if ctx.Err() != nil {
				t.Fatalf("caller ctx should remain active, got %v", ctx.Err())
			}
			if remote.seenCtx == ctx {
				t.Fatalf("expected forwardBatch to wrap ctx with independent ForwardTimeout")
			}
		})
	})

	t.Run("shard_prebound_release_admission_exact_once_under_saturation", func(t *testing.T) {
		s := newShard(channelStateLimits{}, 1, 0)
		if !s.tryAcquireAdmission() {
			t.Fatal("first admission failed")
		}
		if s.tryAcquireAdmission() {
			t.Fatal("second admission should be backpressured")
		}
		f := newFuture(1)
		f.setOnDone(s.releaseAdmissionCallback())
		f.complete([]SendBatchItemResult{{Result: SendResult{Reason: ReasonSuccess}}})
		// Second complete must be a no-op (never underflow admissionUsed).
		f.complete([]SendBatchItemResult{{Result: SendResult{Reason: ReasonSuccess}}})
		if got := s.admissionUsed.Load(); got != 0 {
			t.Fatalf("admissionUsed = %d, want 0", got)
		}
		if !s.tryAcquireAdmission() {
			t.Fatal("re-admission after release failed")
		}
		s.releaseAdmission()
	})

	t.Run("worker_pool_generic_task_accounting_nonblocking_overload_and_prebound_advance", func(t *testing.T) {
		// Blocking pool: preserves busy/onDone accounting.
		bp := newWorkerPool(2)
		defer func() { _ = bp.stop(context.Background()) }()
		var doneCh = make(chan struct{}, 2)
		if err := bp.submitWithCompletion(func() {}, func() { doneCh <- struct{}{} }); err != nil {
			t.Fatalf("blocking submitWithCompletion: %v", err)
		}
		<-doneCh
		deadline := time.Now().Add(time.Second)
		for bp.running() != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if got := bp.running(); got != 0 {
			t.Fatalf("blocking running = %d, want 0", got)
		}

		// Nonblocking pool: rejects overload when full and recovers capacity after release.
		nbp := newNonblockingWorkerPool(1)
		defer func() { _ = nbp.stop(context.Background()) }()
		entered := make(chan struct{})
		release := make(chan struct{})
		onDone := make(chan struct{}, 1)
		if err := nbp.submitWithCompletion(func() {
			close(entered)
			<-release
		}, func() {
			onDone <- struct{}{}
		}); err != nil {
			t.Fatalf("nonblocking submit 1: %v", err)
		}
		<-entered
		if err := nbp.submitWithCompletion(func() {}, nil); err == nil {
			t.Fatal("expected overload error when nonblocking pool is full")
		}
		close(release)
		<-onDone
		if got := nbp.logicalInflight.Load(); got != 0 {
			t.Fatalf("logicalInflight = %d, want 0", got)
		}

		// channelWriter.advanceCallback returns a pre-bound closure with 0 allocs.
		w := newChannelWriter(routerTarget("prebound-adv", 2, 1), channelStateLimits{})
		allocs := testing.AllocsPerRun(100, func() {
			if w.advanceCallback() == nil {
				t.Fatal("nil advanceCallback")
			}
		})
		if allocs != 0 {
			t.Fatalf("advanceCallback allocs = %v, want 0", allocs)
		}
	})
}
