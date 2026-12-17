package message

import (
	"context"
	"testing"
	"time"
)

type localTimerParentAccessor interface {
	LocalTimerParent() context.Context
}

// TestSendDeadlineBatchRecycleOptContract locks the high-concurrency pool
// retention bounds and LocalTimerParent accessor contract required for 6k+ QPS
// merged multi-item batches:
//  1. sendDeadlinePool retains >= 256 concurrent contexts AND >= 256 concurrent
//     timers with 0 allocs/op after warmup (no overflow thrash at 6k QPS).
//  2. sendDeadlineContext exposes LocalTimerParent() returning its parent
//     context without observing Done() or breaking recycling.
func TestSendDeadlineBatchRecycleOptContract(t *testing.T) {
	t.Run("high_concurrency_send_deadline_pool_retains_256_contexts_and_timers", func(t *testing.T) {
		var pool sendDeadlinePool
		defer pool.close()

		const concurrency = 256
		parent := context.Background()
		deadline := time.Now().Add(time.Minute)
		noop := func() {}
		held := make([]*sendDeadlineContext, concurrency)

		// Warm up 256 concurrent contexts + timers.
		for i := range held {
			held[i] = pool.acquire(parent, deadline)
			if _, inst, already := held[i].InstallLocalTimerNotify(noop); !inst || already {
				t.Fatalf("warmup InstallLocalTimerNotify[%d] = (%v, %v)", i, inst, already)
			}
		}
		for _, dc := range held {
			dc.DetachLocalTimerNotify()
			dc.release()
		}

		allocs := testing.AllocsPerRun(10, func() {
			for i := range held {
				held[i] = pool.acquire(parent, deadline)
				_, _, _ = held[i].InstallLocalTimerNotify(noop)
			}
			for _, dc := range held {
				dc.DetachLocalTimerNotify()
				dc.release()
			}
		})
		if allocs != 0 {
			t.Fatalf("256-concurrent sendDeadlinePool acquire+arm+release allocs = %.1f, want 0", allocs)
		}
	})

	t.Run("local_timer_parent_accessor_preserves_recycling", func(t *testing.T) {
		var pool sendDeadlinePool
		defer pool.close()

		parent, cancel := context.WithCancel(context.Background())
		defer cancel()

		dc := pool.acquire(parent, time.Now().Add(time.Minute))
		accessor, ok := any(dc).(localTimerParentAccessor)
		if !ok {
			dc.release()
			t.Fatalf("*sendDeadlineContext does not implement LocalTimerParent() context.Context")
		}
		if got := accessor.LocalTimerParent(); got != parent {
			dc.release()
			t.Fatalf("LocalTimerParent() = %v, want %v", got, parent)
		}
		dc.release()

		// Confirm dc was recycled (not retired by reading LocalTimerParent).
		dc2 := pool.acquire(parent, time.Now().Add(time.Minute))
		defer dc2.release()
		if dc2 != dc {
			t.Fatal("reading LocalTimerParent() prevented sendDeadlineContext recycling")
		}
	})
}
