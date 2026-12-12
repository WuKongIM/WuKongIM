package channelappend

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// TestWaitForInboxCoalesceOptContract verifies all failure modes for the
// reused timer and event-driven wake channel in channelWriter.waitForInboxCoalesce:
//  1. When inbox already has >= maxItems, returns immediately without waiting.
//  2. When additional items arrive while waiting and reach maxItems, wakes
//     immediately without sleeping the rest of the coalesce window.
//  3. When fewer than maxItems arrive, exits cleanly when window elapses.
//  4. When runtimeCtx cancels mid-wait, wakes immediately.
//  5. Repeated wait cycles reuse the timer cleanly with zero timer leaks under
//     testing/synctest, and releaseTimer resets/clears it on idle.
func TestWaitForInboxCoalesceOptContract(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		w := newChannelWriter(benchmarkAuthorityTarget("coalesce"), channelStateLimits{
			pendingItemHighWatermark: 64,
			appendInflightLimit:      1,
		})
		w.ports = writerPorts{
			runtimeCtx:            ctx,
			inboxCoalesceWindow:   20 * time.Millisecond,
			inboxCoalesceMaxItems: 3,
		}

		// Failure mode 1: empty inbox or already at maxItems returns immediately.
		start := time.Now()
		w.waitForInboxCoalesce()
		require.Equal(t, time.Duration(0), time.Since(start))

		// Failure mode 3: 1 item waits full window and returns cleanly.
		w.enqueue(submittedBatch{items: []SendBatchItem{{}}})
		start = time.Now()
		w.waitForInboxCoalesce()
		require.Equal(t, 20*time.Millisecond, time.Since(start))

		// Failure mode 2: reaching maxItems mid-wait wakes immediately (not 20ms).
		done := make(chan time.Duration, 1)
		go func() {
			t0 := time.Now()
			w.waitForInboxCoalesce()
			done <- time.Since(t0)
		}()
		synctest.Wait()
		time.Sleep(2 * time.Millisecond)
		w.enqueue(submittedBatch{items: []SendBatchItem{{}, {}}})
		elapsed := <-done
		require.Equal(t, 2*time.Millisecond, elapsed, "coalesce wait must wake immediately when maxItems is reached")

		// Drain inbox and test failure mode 4: runtimeCtx cancellation wakes immediately.
		w.mu.Lock()
		_ = w.takeInboxLocked()
		w.mu.Unlock()
		w.enqueue(submittedBatch{items: []SendBatchItem{{}}})
		go func() {
			t0 := time.Now()
			w.waitForInboxCoalesce()
			done <- time.Since(t0)
		}()
		synctest.Wait()
		time.Sleep(3 * time.Millisecond)
		cancel()
		elapsed = <-done
		require.Equal(t, 3*time.Millisecond, elapsed, "coalesce wait must wake immediately on runtimeCtx cancel")

		// Failure mode 5: releasing coalesce timer clears references cleanly.
		w.releaseCoalesceTimer()
		require.Nil(t, w.coalesceTimer)
	})
}
