package reactor

import (
	"context"
	"errors"
	"sync"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestGroupFuturePoolFailureModes verifies all failure modes for bounded
// single-waiter Future pooling in Group and Future:
//  1. Normal AcquireFuture -> CompleteAppendBatch -> AwaitAppendBatch -> ReleaseFuture
//     transfers exact payloads/errors and clears all retained references before reuse.
//  2. CompleteErr -> Await (ApplyMeta path) delivers nil and non-nil errors and recycles.
//  3. Context cancellation before completion leaves the future unpooled; a late
//     Complete* never blocks, panics, or corrupts subsequent pooled futures.
//  4. Calling Done() on a pooled future marks doneUsed and permanently opts it
//     out of recycling so any retained Done() channel stays closed and unaliased.
//  5. Duplicate Complete* calls are ignored idempotently; beforeComplete disables reuse.
//  6. High-concurrency Acquire/Complete/Await/Cancel/Release passes cleanly under -race.
func TestGroupFuturePoolFailureModes(t *testing.T) {
	g := &Group{reactors: make([]*Reactor, 4)}

	t.Run("append_batch_reuse_clears_state_and_bounds_pool", func(t *testing.T) {
		f := g.AcquireFuture()
		require.NotNil(t, f)

		errBoom := errors.New("boom")
		f.CompleteAppendBatch(ch.AppendBatchResult{
			Items: []ch.AppendBatchItemResult{{MessageID: 42, MessageSeq: 7}},
		}, errBoom)
		// Duplicate completion must be ignored.
		f.CompleteAppendBatch(ch.AppendBatchResult{
			Items: []ch.AppendBatchItemResult{{MessageID: 99, MessageSeq: 9}},
		}, nil)

		got, err, completed := f.AwaitAppendBatch(context.Background())
		require.True(t, completed)
		require.ErrorIs(t, err, errBoom)
		require.Len(t, got.Items, 1)
		require.EqualValues(t, 42, got.Items[0].MessageID)

		g.ReleaseFuture(f)

		// Reacquired future must carry zero stale error or items.
		f2 := g.AcquireFuture()
		f2.CompleteAppendBatch(ch.AppendBatchResult{
			Items: []ch.AppendBatchItemResult{{MessageID: 100, MessageSeq: 1}},
		}, nil)
		got2, err2, completed2 := f2.AwaitAppendBatch(context.Background())
		require.True(t, completed2)
		require.NoError(t, err2)
		require.Len(t, got2.Items, 1)
		require.EqualValues(t, 100, got2.Items[0].MessageID)
		g.ReleaseFuture(f2)

		// Pool size stays bounded even if many futures are released.
		capLimit := g.futurePoolCap()
		extras := make([]*Future, capLimit+16)
		for i := range extras {
			extras[i] = g.AcquireFuture()
		}
		for _, ef := range extras {
			ef.CompleteErr(nil)
			_, _, ok := ef.AwaitAppendBatch(context.Background())
			require.True(t, ok)
			g.ReleaseFuture(ef)
		}
		g.futureMu.Lock()
		pooled := len(g.futureFree)
		g.futureMu.Unlock()
		require.LessOrEqual(t, pooled, capLimit)
	})

	t.Run("await_and_done_fallback_opt_out_of_recycling", func(t *testing.T) {
		// Pooled Await path (used by ApplyMeta).
		f := g.AcquireFuture()
		go func() {
			f.CompleteErr(ch.ErrNotLeader)
		}()
		res, err := f.Await(context.Background())
		require.ErrorIs(t, err, ch.ErrNotLeader)
		require.ErrorIs(t, res.Err, ch.ErrNotLeader)
		g.ReleaseFuture(f)

		// Calling Done() must opt out of recycling.
		fDone := g.AcquireFuture()
		doneCh := fDone.Done()
		require.NotNil(t, doneCh)
		fDone.CompleteErr(nil)
		<-doneCh
		g.futureMu.Lock()
		before := len(g.futureFree)
		g.futureMu.Unlock()
		g.ReleaseFuture(fDone)
		g.futureMu.Lock()
		after := len(g.futureFree)
		g.futureMu.Unlock()
		require.Equal(t, before, after)

		// beforeComplete hook also opts out of recycling.
		fHook := g.AcquireFuture()
		g.futureMu.Lock()
		beforeHook := len(g.futureFree)
		g.futureMu.Unlock()
		called := false
		fHook.beforeComplete = func(Result) { called = true }
		fHook.CompleteErr(nil)
		require.True(t, called)
		_, _, ok := fHook.AwaitAppendBatch(context.Background())
		require.True(t, ok)
		g.ReleaseFuture(fHook)
		g.futureMu.Lock()
		afterHook := len(g.futureFree)
		g.futureMu.Unlock()
		require.Equal(t, beforeHook, afterHook)
	})

	t.Run("canceled_wait_and_late_complete_stay_safe", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		f := g.AcquireFuture()
		_, err, completed := f.AwaitAppendBatch(ctx)
		require.False(t, completed)
		require.ErrorIs(t, err, context.Canceled)
		// Do NOT release on cancel; late Complete must not block or panic.
		f.CompleteAppendBatch(ch.AppendBatchResult{
			Items: []ch.AppendBatchItemResult{{MessageID: 777}},
		}, nil)
		got, resErr := f.AppendBatchResult()
		require.NoError(t, resErr)
		require.Len(t, got.Items, 1)
		require.EqualValues(t, 777, got.Items[0].MessageID)
	})

	t.Run("concurrent_stress_race_free", func(t *testing.T) {
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			base := uint64(i * 1000)
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := uint64(1); j <= 100; j++ {
					f := g.AcquireFuture()
					id := base + j
					go func(target *Future, msgID uint64) {
						target.CompleteAppendBatch(ch.AppendBatchResult{
							Items: []ch.AppendBatchItemResult{{MessageID: msgID, MessageSeq: msgID}},
						}, nil)
					}(f, id)
					got, err, ok := f.AwaitAppendBatch(context.Background())
					require.True(t, ok)
					require.NoError(t, err)
					require.Len(t, got.Items, 1)
					require.Equal(t, id, got.Items[0].MessageID)
					g.ReleaseFuture(f)
				}
			}()
		}
		wg.Wait()
	})
}
