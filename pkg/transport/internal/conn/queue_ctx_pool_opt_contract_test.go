package conn

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/rpc"
)

type queuePoolContractWatcher struct {
	fired atomic.Int32
}

func (w *queuePoolContractWatcher) OnQueueContextCanceled() {
	w.fired.Add(1)
}

type execPoolContractWatcher struct {
	fired atomic.Int32
}

func (w *execPoolContractWatcher) OnExecParentCanceled(error) {
	w.fired.Add(1)
}

// TestInboundQueueContextPoolOptContract defines all failure modes for
// Conn-scoped inboundQueueContext pooling via FinishReusable() before
// implementation:
//  1. Standard Finish() NEVER recycles inboundQueueContext (direct callers
//     retaining ctx remain memory-safe).
//  2. FinishReusable() on a clean, unobserved unbudgeted request recycles
//     inboundQueueContext into Conn.queueCtxPool and achieves 0 allocs/op on
//     steady-state TrackInboundRequest(id, 0) + FinishReusable().
//  3. Clean InstallQueueWatcher/DetachQueueWatcher and
//     InstallExecWatcher/DetachExecWatcher cycles recycle cleanly.
//  4. FinishReusable() MUST retire (never recycle) when:
//     - Done() was observed (stdCtx != nil),
//     - WatchQueueCancellation was called (escaped DetachQueueWatcher closure),
//     - CancelInbound(id) claimed the request under inboundMu,
//     - an un-detached queue or exec watcher remained active,
//     - cancelInboundRequests() / Conn close drained and closed the pool.
//  5. Concurrent TrackInboundRequest(id, 0) + FinishReusable + CancelInbound +
//     Done passes cleanly under -race.
func TestInboundQueueContextPoolOptContract(t *testing.T) {
	t.Run("finish_never_recycles_and_reusable_recycles_cleanly", func(t *testing.T) {
		parent, cancel := context.WithCancel(context.Background())
		defer cancel()
		c := &Conn{ctx: parent}

		// 1. Standard Finish() MUST NOT recycle.
		ctx1, fin1, err := c.TrackInboundRequest(1, 0)
		if err != nil {
			t.Fatalf("TrackInboundRequest(1): %v", err)
		}
		fin1.Finish()
		ctx2, fin2, err := c.TrackInboundRequest(2, 0)
		if err != nil {
			t.Fatalf("TrackInboundRequest(2): %v", err)
		}
		if ctx2 == ctx1 {
			t.Fatal("standard Finish() must not recycle inboundQueueContext")
		}
		if !errors.Is(ctx1.Err(), context.Canceled) {
			t.Fatalf("ctx1.Err() = %v, want context.Canceled", ctx1.Err())
		}

		// 2. FinishReusable() on clean unobserved request recycles.
		reusable2, ok := fin2.(rpc.ReusableRequestFinisher)
		if !ok {
			t.Fatal("inboundQueueContext must implement rpc.ReusableRequestFinisher")
		}
		reusable2.FinishReusable()
		ctx3, fin3, err := c.TrackInboundRequest(3, 0)
		if err != nil {
			t.Fatalf("TrackInboundRequest(3): %v", err)
		}
		if ctx3 != ctx2 {
			t.Fatal("expected FinishReusable() to recycle clean inboundQueueContext")
		}
		if ctx3.Err() != nil {
			t.Fatalf("recycled ctx3.Err() = %v, want nil", ctx3.Err())
		}

		// 3. Clean Install+Detach of QueueWatcher & ExecWatcher MUST recycle.
		qw := &queuePoolContractWatcher{}
		ew := &execPoolContractWatcher{}
		if !ctx3.(rpc.QueueCancellationOwner).InstallQueueWatcher(qw) {
			t.Fatal("InstallQueueWatcher failed on recycled context")
		}
		if !ctx3.(rpc.QueueCancellationOwner).DetachQueueWatcher() {
			t.Fatal("DetachQueueWatcher returned false")
		}
		if st := ctx3.(rpc.ExecCancellationOwner).InstallExecWatcher(ew); st != rpc.ExecWatchInstalled {
			t.Fatalf("InstallExecWatcher = %v, want Installed", st)
		}
		if !ctx3.(rpc.ExecCancellationOwner).DetachExecWatcher() {
			t.Fatal("DetachExecWatcher returned false")
		}
		fin3.(rpc.ReusableRequestFinisher).FinishReusable()
		ctx4, fin4, err := c.TrackInboundRequest(4, 0)
		if err != nil {
			t.Fatalf("TrackInboundRequest(4): %v", err)
		}
		if ctx4 != ctx3 {
			t.Fatal("expected clean detached watcher cycle to recycle inboundQueueContext")
		}

		// 4a. Observing Done() MUST retire ctx4.
		doneCh := ctx4.Done()
		fin4.(rpc.ReusableRequestFinisher).FinishReusable()
		select {
		case <-doneCh:
		default:
			t.Fatal("observed Done() channel was not closed")
		}
		ctx5, fin5, err := c.TrackInboundRequest(5, 0)
		if err != nil {
			t.Fatalf("TrackInboundRequest(5): %v", err)
		}
		if ctx5 == ctx4 {
			t.Fatal("inboundQueueContext with observed Done() MUST NOT be recycled")
		}

		// 4b. WatchQueueCancellation (escaping closure) MUST retire ctx5 even if detached.
		stop := ctx5.(*inboundQueueContext).WatchQueueCancellation(func() {})
		stop()
		fin5.(rpc.ReusableRequestFinisher).FinishReusable()
		ctx6, fin6, err := c.TrackInboundRequest(6, 0)
		if err != nil {
			t.Fatalf("TrackInboundRequest(6): %v", err)
		}
		if ctx6 == ctx5 {
			t.Fatal("inboundQueueContext after WatchQueueCancellation MUST NOT be recycled")
		}

		// 4c. CancelInbound claiming id MUST retire ctx6.
		c.CancelInbound(6)
		fin6.(rpc.ReusableRequestFinisher).FinishReusable()
		ctx7, fin7, err := c.TrackInboundRequest(7, 0)
		if err != nil {
			t.Fatalf("TrackInboundRequest(7): %v", err)
		}
		if ctx7 == ctx6 {
			t.Fatal("CancelInbound-claimed inboundQueueContext MUST NOT be recycled")
		}

		// 4d. Un-detached exec watcher firing MUST retire ctx7.
		ewActive := &execPoolContractWatcher{}
		if st := ctx7.(rpc.ExecCancellationOwner).InstallExecWatcher(ewActive); st != rpc.ExecWatchInstalled {
			t.Fatalf("InstallExecWatcher = %v", st)
		}
		fin7.(rpc.ReusableRequestFinisher).FinishReusable()
		if ewActive.fired.Load() != 1 {
			t.Fatalf("active exec watcher fired = %d, want 1", ewActive.fired.Load())
		}
		ctx8, fin8, err := c.TrackInboundRequest(8, 0)
		if err != nil {
			t.Fatalf("TrackInboundRequest(8): %v", err)
		}
		if ctx8 == ctx7 {
			t.Fatal("inboundQueueContext with un-detached watcher MUST NOT be recycled")
		}

		// Steady-state 0 allocs/op check before closing conn.
		fin8.(rpc.ReusableRequestFinisher).FinishReusable()
		if !raceEnabled {
			var seq uint64 = 100
			allocs := testing.AllocsPerRun(200, func() {
				seq++
				_, f, terr := c.TrackInboundRequest(seq, 0)
				if terr != nil {
					t.Fatalf("TrackInboundRequest: %v", terr)
				}
				f.(rpc.ReusableRequestFinisher).FinishReusable()
			})
			if allocs != 0 {
				t.Fatalf("steady TrackInboundRequest(0)+FinishReusable allocs = %.1f/op, want 0", allocs)
			}
		}

		// 4e. cancelInboundRequests clears and closes queueCtxPool.
		_, fin9, err := c.TrackInboundRequest(9, 0)
		if err != nil {
			t.Fatalf("TrackInboundRequest(9): %v", err)
		}
		cancel()
		c.cancelInboundRequests()
		fin9.(rpc.ReusableRequestFinisher).FinishReusable()
		c.inboundMu.Lock()
		poolLen := len(c.queueCtxPool)
		c.inboundMu.Unlock()
		if poolLen != 0 {
			t.Fatalf("queueCtxPool len = %d after cancelInboundRequests, want 0", poolLen)
		}
	})

	t.Run("concurrent_stress_under_race", func(t *testing.T) {
		parent, cancel := context.WithCancel(context.Background())
		c := &Conn{ctx: parent}

		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			base := uint64(g * 1000)
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := uint64(1); i <= 100; i++ {
					id := base + i
					ctx, fin, err := c.TrackInboundRequest(id, 0)
					if err != nil {
						return
					}
					if i%13 == 0 {
						_ = ctx.Done()
					}
					if i%17 == 0 {
						go c.CancelInbound(id)
					}
					if rf, ok := fin.(rpc.ReusableRequestFinisher); ok && i%7 != 0 {
						rf.FinishReusable()
					} else {
						fin.Finish()
					}
				}
			}()
		}
		wg.Wait()
		cancel()
		c.cancelInboundRequests()
	})
}
