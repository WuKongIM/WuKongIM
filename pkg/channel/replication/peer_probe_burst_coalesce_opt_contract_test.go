package replication

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestPeerProbeBurstCoalesceOptContract defines failure modes for adaptive
// ExchangeProbe burst coalescing in peerBatcher before implementation:
//  1. When no ExchangeProbe batch is currently in flight to a peer
//     (probeInflight == 0), a new ExchangeProbe dispatches immediately (0ms)
//     even if an ExchangeReplicate batch is in flight.
//  2. When an ExchangeProbe batch IS already in flight (probeInflight > 0),
//     concurrent ExchangeProbe arrivals coalesce across UrgentCoalesceWindow
//     into one shared ExchangeBatch instead of fanning out into per-item RPCs.
//  3. Coalesced probes flush early once UrgentCoalesceFlushItems is reached,
//     flush immediately when the in-flight probe batch completes (probeInflight
//     returns to 0), and flush immediately on stopAdmission().
//  4. Panic or transport error in an in-flight probe batch still decrements
//     probeInflight back to 0 so later probes never deadlock, and shutdown
//     under testing/synctest leaves zero leaked timers or goroutines.
func TestPeerProbeBurstCoalesceOptContract(t *testing.T) {
	makeProbe := func(i int) ProbeRequest {
		id := fmt.Sprintf("probe-ch-%d", i)
		return ProbeRequest{
			ChannelKey: ch.ChannelKey(fmt.Sprintf("1:%s", id)),
			ChannelID:  ch.ChannelID{ID: id, Type: 1},
			Leader:     1,
			Follower:   2,
			Indexes:    []uint64{1},
		}
	}
	okProbeBatch := func(batch ExchangeBatch) ExchangeBatchResult {
		items := make([]ExchangeItemResult, len(batch.Items))
		for i, item := range batch.Items {
			req := *item.Probe
			items[i] = ExchangeItemResult{
				RequestID: item.RequestID,
				Probe: ProbeResult{
					Proof:   probeProofFor(req),
					Entries: []EntryProbe{{Index: 1}},
				},
			}
		}
		return ExchangeBatchResult{Version: ExchangeVersion, Items: items}
	}

	t.Run("burst_probes_coalesce_while_probe_inflight", func(t *testing.T) {
		link := &gatedRecordingPeerLink{}
		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var releaseOnce sync.Once
		closeRelease := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
		defer closeRelease()

		var seq atomic.Int32
		link.setHook(func(ctx context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, bool, error) {
			if seq.Add(1) == 1 {
				close(firstStarted)
				select {
				case <-releaseFirst:
				case <-ctx.Done():
					return ExchangeBatchResult{}, true, ctx.Err()
				}
			}
			return okProbeBatch(batch), true, nil
		})

		b, cleanup := newAsyncTestPeerBatcher(t, link, func(cfg *peerBatcherConfig) {
			cfg.UrgentCoalesceWindow = 60 * time.Millisecond
			cfg.MaxTargetFlight = 4
		})
		defer cleanup()

		done0 := make(chan error, 1)
		require.NoError(t, b.submitProbe(context.Background(), 2, makeProbe(0), func(_ ProbeResult, err error) {
			done0 <- err
		}))
		<-firstStarted

		// Submit staggered probes (every 2ms) while the 1st probe RPC is still
		// in flight. Without probe burst coalescing, each staggered arrival
		// launches its own 1-item RPC; with coalescing, they batch together.
		const burst = 6
		var wg sync.WaitGroup
		wg.Add(burst)
		errs := make([]error, burst)
		for i := 1; i <= burst; i++ {
			if i > 1 {
				time.Sleep(2 * time.Millisecond)
			}
			idx := i - 1
			req := makeProbe(i)
			require.NoError(t, b.submitProbe(context.Background(), 2, req, func(res ProbeResult, err error) {
				if err == nil && res.Proof.ChannelKey != req.ChannelKey {
					err = fmt.Errorf("probe proof mismatch: got %q want %q", res.Proof.ChannelKey, req.ChannelKey)
				}
				errs[idx] = err
				wg.Done()
			}))
		}

		// Wait past UrgentCoalesceWindow while the first probe RPC is still held.
		doneWait := make(chan struct{})
		go func() {
			wg.Wait()
			close(doneWait)
		}()
		select {
		case <-doneWait:
		case <-time.After(2 * time.Second):
			t.Fatal("coalesced probe burst did not complete while first probe RPC was held")
		}
		for i, err := range errs {
			require.NoError(t, err, "probe %d failed", i+1)
		}

		closeRelease()
		require.NoError(t, <-done0)

		batches := link.snapshotBatches()
		require.Len(t, batches, 2, "expected 1st held probe + 1 coalesced 8-probe batch, got %d batches", len(batches))
		require.Len(t, batches[0].Items, 1)
		require.Len(t, batches[1].Items, burst)
	})

	t.Run("early_flush_completion_flush_and_stop_flush", func(t *testing.T) {
		// Part A: early flush when UrgentCoalesceFlushItems is reached.
		linkA := &gatedRecordingPeerLink{}
		firstStartedA := make(chan struct{})
		releaseFirstA := make(chan struct{})
		var releaseOnceA sync.Once
		closeA := func() { releaseOnceA.Do(func() { close(releaseFirstA) }) }
		defer closeA()

		var seqA atomic.Int32
		linkA.setHook(func(ctx context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, bool, error) {
			if seqA.Add(1) == 1 {
				close(firstStartedA)
				select {
				case <-releaseFirstA:
				case <-ctx.Done():
					return ExchangeBatchResult{}, true, ctx.Err()
				}
			}
			return okProbeBatch(batch), true, nil
		})

		bA, cleanupA := newAsyncTestPeerBatcher(t, linkA, func(cfg *peerBatcherConfig) {
			cfg.UrgentCoalesceWindow = 500 * time.Millisecond
			cfg.UrgentCoalesceFlushItems = 4
			cfg.MaxTargetFlight = 4
		})
		defer cleanupA()

		done0A := make(chan error, 1)
		require.NoError(t, bA.submitProbe(context.Background(), 2, makeProbe(100), func(_ ProbeResult, err error) {
			done0A <- err
		}))
		<-firstStartedA

		var wgA sync.WaitGroup
		wgA.Add(4)
		startA := time.Now()
		for i := 1; i <= 4; i++ {
			require.NoError(t, bA.submitProbe(context.Background(), 2, makeProbe(100+i), func(_ ProbeResult, err error) {
				if err != nil {
					t.Errorf("early flush probe err = %v", err)
				}
				wgA.Done()
			}))
		}
		wgA.Wait()
		require.Less(t, time.Since(startA), 150*time.Millisecond,
			"reaching UrgentCoalesceFlushItems must flush probe burst immediately")
		closeA()
		require.NoError(t, <-done0A)
		batchesA := linkA.snapshotBatches()
		require.Len(t, batchesA, 2)
		require.Len(t, batchesA[1].Items, 4)

		// Part B: releasing the in-flight probe drops probeInflight to 0 and
		// flushes queued probes immediately without waiting 500ms.
		linkB := &gatedRecordingPeerLink{}
		firstStartedB := make(chan struct{})
		releaseFirstB := make(chan struct{})
		var releaseOnceB sync.Once
		closeB := func() { releaseOnceB.Do(func() { close(releaseFirstB) }) }
		defer closeB()

		var seqB atomic.Int32
		linkB.setHook(func(ctx context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, bool, error) {
			if seqB.Add(1) == 1 {
				close(firstStartedB)
				select {
				case <-releaseFirstB:
				case <-ctx.Done():
					return ExchangeBatchResult{}, true, ctx.Err()
				}
			}
			return okProbeBatch(batch), true, nil
		})

		bB, cleanupB := newAsyncTestPeerBatcher(t, linkB, func(cfg *peerBatcherConfig) {
			cfg.UrgentCoalesceWindow = 500 * time.Millisecond
			cfg.UrgentCoalesceFlushItems = 24
			cfg.MaxTargetFlight = 4
		})
		defer cleanupB()

		done0B := make(chan error, 1)
		require.NoError(t, bB.submitProbe(context.Background(), 2, makeProbe(200), func(_ ProbeResult, err error) {
			done0B <- err
		}))
		<-firstStartedB

		var wgB sync.WaitGroup
		wgB.Add(2)
		for i := 1; i <= 2; i++ {
			require.NoError(t, bB.submitProbe(context.Background(), 2, makeProbe(200+i), func(_ ProbeResult, err error) {
				if err != nil {
					t.Errorf("completion flush probe err = %v", err)
				}
				wgB.Done()
			}))
		}
		releaseStartB := time.Now()
		closeB()
		require.NoError(t, <-done0B)
		wgB.Wait()
		require.Less(t, time.Since(releaseStartB), 150*time.Millisecond,
			"completing the in-flight probe must flush queued probes immediately")
		batchesB := linkB.snapshotBatches()
		require.Len(t, batchesB, 2)
		require.Len(t, batchesB[1].Items, 2)

		// Part C: stopAdmission flushes paced probes immediately.
		linkC := &gatedRecordingPeerLink{}
		firstStartedC := make(chan struct{})
		releaseFirstC := make(chan struct{})
		var releaseOnceC sync.Once
		closeC := func() { releaseOnceC.Do(func() { close(releaseFirstC) }) }
		defer closeC()

		var seqC atomic.Int32
		linkC.setHook(func(ctx context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, bool, error) {
			if seqC.Add(1) == 1 {
				close(firstStartedC)
				select {
				case <-releaseFirstC:
				case <-ctx.Done():
					return ExchangeBatchResult{}, true, ctx.Err()
				}
			}
			return okProbeBatch(batch), true, nil
		})

		bC, cleanupC := newAsyncTestPeerBatcher(t, linkC, func(cfg *peerBatcherConfig) {
			cfg.UrgentCoalesceWindow = 500 * time.Millisecond
			cfg.UrgentCoalesceFlushItems = 24
			cfg.MaxTargetFlight = 4
		})
		defer cleanupC()

		done0C := make(chan error, 1)
		require.NoError(t, bC.submitProbe(context.Background(), 2, makeProbe(300), func(_ ProbeResult, err error) {
			done0C <- err
		}))
		<-firstStartedC

		queuedDoneC := make(chan error, 1)
		require.NoError(t, bC.submitProbe(context.Background(), 2, makeProbe(301), func(_ ProbeResult, err error) {
			queuedDoneC <- err
		}))
		stopStartC := time.Now()
		bC.stopAdmission()
		select {
		case err := <-queuedDoneC:
			require.NoError(t, err)
			require.Less(t, time.Since(stopStartC), 150*time.Millisecond,
				"stopAdmission must flush paced probe immediately")
		case <-time.After(time.Second):
			t.Fatal("paced probe did not flush on stopAdmission")
		}
		closeC()
		require.NoError(t, <-done0C)
	})

	t.Run("panic_recovers_probe_inflight_and_synctest_zero_leaks", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			link := &gatedRecordingPeerLink{}
			var seq atomic.Int32
			link.setHook(func(_ context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, bool, error) {
				if seq.Add(1) == 1 {
					panic("simulated peer probe exchange panic")
				}
				return okProbeBatch(batch), true, nil
			})

			b, cleanup := newAsyncTestPeerBatcher(t, link, func(cfg *peerBatcherConfig) {
				cfg.UrgentCoalesceWindow = 500 * time.Millisecond
				cfg.MaxTargetFlight = 4
			})

			done1 := make(chan error, 1)
			require.NoError(t, b.submitProbe(context.Background(), 2, makeProbe(400), func(_ ProbeResult, err error) {
				done1 <- err
			}))
			err1 := <-done1
			require.ErrorIs(t, err1, errPeerExchangePanic)

			// After the panicking probe retires, probeInflight MUST be 0 so the
			// next probe dispatches immediately without waiting 500ms.
			start2 := time.Now()
			done2 := make(chan error, 1)
			require.NoError(t, b.submitProbe(context.Background(), 2, makeProbe(401), func(_ ProbeResult, err error) {
				done2 <- err
			}))
			require.NoError(t, <-done2)
			require.Less(t, time.Since(start2), 50*time.Millisecond,
				"probe after recovered panic must dispatch at 0ms (probeInflight == 0)")

			cleanup()
			synctest.Wait()
		})
	})
}
