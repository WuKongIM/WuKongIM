package cluster

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// TestPersonDirectoryBatcherAdaptiveBurstCoalescingOptContract locks the
// adaptive burst collection behavior of personDirectoryBatcher:
//  1. When idle (no active batch in flight), a single cold channel still uses
//     the 1ms collectWait without paying the burst collection window.
//  2. While another batch is already active, staggered arrivals spaced wider
//     than 1ms (e.g., 3ms apart) coalesce into ONE batch under the adaptive
//     burst window instead of spawning 1-item waves every 1ms.
//  3. Reaching targetItems while a batch is active still seals immediately
//     without waiting for the burst window timer.
//  4. Canceled waiters detach cleanly and Stop unblocks immediately during an
//     active burst collection window without leaking goroutines.
func TestPersonDirectoryBatcherAdaptiveBurstCoalescingOptContract(t *testing.T) {
	t.Run("idle_single_channel_uses_base_1ms_window", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			node := &recordingPersonDirectoryBatchNode{}
			batcher := newPersonDirectoryBatcher(node, nil)
			defer func() { _ = batcher.Stop(context.Background()) }()

			start := time.Now()
			if err := batcher.ensure(context.Background(), testPersonDirectoryMutation(0)); err != nil {
				t.Fatalf("ensure(idle) error = %v", err)
			}
			elapsed := time.Since(start)
			if elapsed != personDirectoryBatchCollectWait {
				t.Fatalf("idle collect duration = %v, want base %v", elapsed, personDirectoryBatchCollectWait)
			}
		})
	})

	t.Run("staggered_arrivals_while_active_coalesce_within_burst_window", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			releaseFirst := make(chan struct{})
			startedFirst := make(chan struct{}, 1)
			var muNode recordingPersonDirectoryBatchNode
			node := &gatedRecordingPersonDirectoryBatchNode{
				rec:          &muNode,
				firstStarted: startedFirst,
				firstRelease: releaseFirst,
			}
			batcher := newPersonDirectoryBatcher(node, nil)
			defer func() {
				select {
				case <-releaseFirst:
				default:
					close(releaseFirst)
				}
				_ = batcher.Stop(context.Background())
			}()

			// Launch 1 idle cold channel so it acquires active slot #1 and holds it.
			firstErr := make(chan error, 1)
			go func() {
				firstErr <- batcher.ensure(context.Background(), testPersonDirectoryMutation(0))
			}()
			synctest.Wait()
			<-startedFirst

			// Now active == 1. Admit 4 staggered channels 1.5ms apart (each wider than
			// the 1ms base collectWait, all inside the 5ms adaptive burst window).
			const burstCount = 4
			errs := make(chan error, burstCount)
			for i := 1; i <= burstCount; i++ {
				idx := i
				go func() {
					errs <- batcher.ensure(context.Background(), testPersonDirectoryMutation(idx))
				}()
				synctest.Wait()
				if i < burstCount {
					time.Sleep(1500 * time.Microsecond)
				}
			}

			// Let the burst batch expire and finish without blocking on the first wave.
			for range burstCount {
				if err := <-errs; err != nil {
					t.Fatalf("burst ensure() error = %v", err)
				}
			}
			close(releaseFirst)
			if err := <-firstErr; err != nil {
				t.Fatalf("first ensure() error = %v", err)
			}

			muNode.mu.Lock()
			sizes := append([]int(nil), muNode.batchSizes...)
			muNode.mu.Unlock()
			// Expect exactly 2 waves total: one of size 1 (held) and one of size 4
			// (the 4 staggered arrivals coalesced under the burst window; recorded
			// before the held wave finishes so order is [4 1]).
			if !equalInts(sizes, []int{1, burstCount}) {
				t.Fatalf("batch sizes = %v, want multiset [1 %d] (staggered burst arrivals must coalesce while active > 0)", sizes, burstCount)
			}
		})
	})

	t.Run("target_items_still_seals_immediately_during_burst_window", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			releaseFirst := make(chan struct{})
			startedFirst := make(chan struct{}, 1)
			var muNode recordingPersonDirectoryBatchNode
			node := &gatedRecordingPersonDirectoryBatchNode{
				rec:          &muNode,
				firstStarted: startedFirst,
				firstRelease: releaseFirst,
			}
			batcher := newPersonDirectoryBatcher(node, nil)
			batcher.targetItems = 4
			defer func() {
				select {
				case <-releaseFirst:
				default:
					close(releaseFirst)
				}
				_ = batcher.Stop(context.Background())
			}()

			firstErr := make(chan error, 1)
			go func() {
				firstErr <- batcher.ensure(context.Background(), testPersonDirectoryMutation(0))
			}()
			synctest.Wait()
			<-startedFirst

			start := time.Now()
			admissions := make([]personDirectoryBatchAdmission, 4)
			for i := range admissions {
				admissions[i] = personDirectoryBatchAdmission{
					ctx:      context.Background(),
					mutation: testPersonDirectoryMutation(i + 1),
				}
			}
			for i, err := range batcher.ensureBatch(admissions) {
				if err != nil {
					t.Fatalf("ensureBatch[%d] error = %v", i, err)
				}
			}
			if elapsed := time.Since(start); elapsed >= 5*time.Millisecond {
				t.Fatalf("full targetItems batch during active burst waited %v, want immediate seal (<5ms)", elapsed)
			}
			close(releaseFirst)
			if err := <-firstErr; err != nil {
				t.Fatalf("first ensure() error = %v", err)
			}
		})
	})

	t.Run("stop_unblocks_immediately_during_burst_window", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			releaseFirst := make(chan struct{})
			startedFirst := make(chan struct{}, 1)
			var muNode recordingPersonDirectoryBatchNode
			node := &gatedRecordingPersonDirectoryBatchNode{
				rec:          &muNode,
				firstStarted: startedFirst,
				firstRelease: releaseFirst,
			}
			batcher := newPersonDirectoryBatcher(node, nil)

			firstErr := make(chan error, 1)
			go func() {
				firstErr <- batcher.ensure(context.Background(), testPersonDirectoryMutation(0))
			}()
			synctest.Wait()
			<-startedFirst

			secondErr := make(chan error, 1)
			go func() {
				secondErr <- batcher.ensure(context.Background(), testPersonDirectoryMutation(1))
			}()
			synctest.Wait()

			stopStart := time.Now()
			close(releaseFirst)
			if err := batcher.Stop(context.Background()); err != nil {
				t.Fatalf("Stop() error = %v", err)
			}
			if elapsed := time.Since(stopStart); elapsed >= 5*time.Millisecond {
				t.Fatalf("Stop() during burst collect waited %v, want immediate shutdown", elapsed)
			}
			<-firstErr
			if err := <-secondErr; err == nil {
				t.Fatalf("second ensure() after Stop() = nil, want canceled error")
			}
		})
	})
}

type gatedRecordingPersonDirectoryBatchNode struct {
	rec          *recordingPersonDirectoryBatchNode
	firstHeld    atomic.Bool
	firstStarted chan struct{}
	firstRelease <-chan struct{}
}

func (n *gatedRecordingPersonDirectoryBatchNode) PreparePersonDirectoryTaskWaves(ctx context.Context, tasks []metadb.PersonDirectoryTask, emit func(int, metadb.PersonDirectoryAppendFence, error)) {
	if n.firstHeld.CompareAndSwap(false, true) {
		select {
		case n.firstStarted <- struct{}{}:
		default:
		}
		select {
		case <-n.firstRelease:
		case <-ctx.Done():
			for i := range tasks {
				emit(i, metadb.PersonDirectoryAppendFence{}, ctx.Err())
			}
			return
		}
	}
	n.rec.PreparePersonDirectoryTaskWaves(ctx, tasks, emit)
}
