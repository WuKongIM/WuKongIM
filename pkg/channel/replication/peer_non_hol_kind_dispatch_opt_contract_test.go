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

// TestPeerNonHoLKindDispatchOptContract defines failure modes for eliminating
// ExchangeProbe <-> ExchangeReplicate head-of-line pacing blockage and mixed-kind
// early-flush interference in peerBatcher:
//  1. A paced ExchangeReplicate at target.urgent[0] MUST NOT head-of-line block
//     an independent-channel ExchangeProbe behind it when probeInflight == 0.
//  2. A paced ExchangeProbe at target.urgent[0] MUST NOT head-of-line block
//     ready ExchangeReplicate items behind it, nor be falsely flushed as a
//     1-item probe RPC when ExchangeReplicate reaches UrgentCoalesceFlushItems.
//  3. Same-Channel FIFO ordering across kinds MUST remain strictly preserved:
//     an ExchangeProbe for channel C queued behind a paced ExchangeReplicate
//     for the SAME channel C MUST NOT overtake it.
//  4. Staggered concurrent pacing of both kinds leaves zero leaked timers under
//     testing/synctest.
func TestPeerNonHoLKindDispatchOptContract(t *testing.T) {
	makeProbe := func(name string) ProbeRequest {
		return ProbeRequest{
			ChannelKey: ch.ChannelKey("1:" + name),
			ChannelID:  ch.ChannelID{ID: name, Type: 1},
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

	t.Run("paced_replicate_at_head_does_not_block_independent_probe", func(t *testing.T) {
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
			if len(batch.Items) > 0 && batch.Items[0].Kind == ExchangeProbe {
				return okProbeBatch(batch), true, nil
			}
			return ExchangeBatchResult{}, false, nil
		})

		b, cleanup := newAsyncTestPeerBatcher(t, link, func(cfg *peerBatcherConfig) {
			cfg.UrgentCoalesceWindow = 500 * time.Millisecond
			cfg.UrgentCoalesceFlushItems = 24
			cfg.MaxTargetFlight = 4
		})
		defer cleanup()

		// Hold Replicate #0 in flight (len(inflight)==1, probeInflight==0).
		done0 := make(chan struct{})
		require.NoError(t, b.submit(context.Background(), 2, testReplicateRequest(t, "1:rep-0", "rep-0", 1, []byte("0")), func(ReplicateResult, error) {
			close(done0)
		}))
		<-firstStarted

		// Enqueue Replicate #1 at target.urgent[0] (paced for 500ms).
		done1 := make(chan struct{})
		require.NoError(t, b.submit(context.Background(), 2, testReplicateRequest(t, "1:rep-1", "rep-1", 1, []byte("1")), func(ReplicateResult, error) {
			close(done1)
		}))

		// Now enqueue an independent-channel ExchangeProbe behind Replicate #1.
		// Because probeInflight == 0, it MUST dispatch immediately (0ms) without waiting 500ms!
		probeStart := time.Now()
		probeDone := make(chan error, 1)
		require.NoError(t, b.submitProbe(context.Background(), 2, makeProbe("probe-indep"), func(_ ProbeResult, err error) {
			probeDone <- err
		}))
		select {
		case err := <-probeDone:
			require.NoError(t, err)
			require.Less(t, time.Since(probeStart), 150*time.Millisecond,
				"paced ExchangeReplicate at target.urgent[0] head-of-line blocked independent ExchangeProbe")
		case <-time.After(time.Second):
			t.Fatal("independent ExchangeProbe timed out behind paced ExchangeReplicate")
		}

		closeRelease()
		<-done0
		<-done1
	})

	t.Run("paced_probe_at_head_does_not_block_or_falsely_flush_on_replicate_threshold", func(t *testing.T) {
		link := &gatedRecordingPeerLink{}
		probe0Started := make(chan struct{})
		rep0Started := make(chan struct{})
		releaseHeld := make(chan struct{})
		var releaseOnce sync.Once
		closeRelease := func() { releaseOnce.Do(func() { close(releaseHeld) }) }
		defer closeRelease()

		var probe0Once, rep0Once sync.Once
		link.setHook(func(ctx context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, bool, error) {
			if len(batch.Items) == 1 && batch.Items[0].Kind == ExchangeProbe && batch.Items[0].Probe.ChannelKey == "1:probe-0" {
				probe0Once.Do(func() { close(probe0Started) })
				select {
				case <-releaseHeld:
				case <-ctx.Done():
					return ExchangeBatchResult{}, true, ctx.Err()
				}
				return okProbeBatch(batch), true, nil
			}
			if len(batch.Items) == 1 && batch.Items[0].Kind == ExchangeReplicate && batch.Items[0].Replicate.ChannelKey == "1:rep-0" {
				rep0Once.Do(func() { close(rep0Started) })
				select {
				case <-releaseHeld:
				case <-ctx.Done():
					return ExchangeBatchResult{}, true, ctx.Err()
				}
				return ExchangeBatchResult{}, false, nil
			}
			if len(batch.Items) > 0 && batch.Items[0].Kind == ExchangeProbe {
				return okProbeBatch(batch), true, nil
			}
			return ExchangeBatchResult{}, false, nil
		})

		b, cleanup := newAsyncTestPeerBatcher(t, link, func(cfg *peerBatcherConfig) {
			cfg.UrgentCoalesceWindow = 500 * time.Millisecond
			cfg.UrgentCoalesceFlushItems = 4
			cfg.MaxTargetFlight = 4
		})
		defer cleanup()

		// Hold BOTH Probe #0 and Replicate #0 in flight so both kinds have an
		// active 500ms coalesce deadline (deterministic under -race).
		doneProbe0 := make(chan error, 1)
		require.NoError(t, b.submitProbe(context.Background(), 2, makeProbe("probe-0"), func(_ ProbeResult, err error) {
			doneProbe0 <- err
		}))
		<-probe0Started

		doneRep0 := make(chan struct{})
		require.NoError(t, b.submit(context.Background(), 2, testReplicateRequest(t, "1:rep-0", "rep-0", 1, []byte("0")), func(ReplicateResult, error) {
			close(doneRep0)
		}))
		<-rep0Started

		// Queue Probe #1 at target.urgent[0] (paced for 500ms, urgentProbeCount == 1 < 4).
		doneProbe1 := make(chan error, 1)
		require.NoError(t, b.submitProbe(context.Background(), 2, makeProbe("probe-1"), func(_ ProbeResult, err error) {
			doneProbe1 <- err
		}))

		// Submit 4 independent ExchangeReplicate items behind Probe #1 (reaching
		// urgentReplicateCount == 4 == UrgentCoalesceFlushItems).
		// Contract: the 4 replicates MUST flush immediately as batch #3, while
		// Probe #1 MUST stay queued (NOT prematurely flushed as a 1-item probe)!
		repStart := time.Now()
		var repWG sync.WaitGroup
		repWG.Add(4)
		for i := 0; i < 4; i++ {
			id := fmt.Sprintf("rep-burst-%d", i)
			require.NoError(t, b.submit(context.Background(), 2, testReplicateRequest(t, ch.ChannelKey("1:"+id), id, 1, []byte("x")), func(_ ReplicateResult, err error) {
				if err != nil {
					t.Errorf("replicate %s err = %v", id, err)
				}
				repWG.Done()
			}))
		}
		repWG.Wait()
		require.Less(t, time.Since(repStart), 150*time.Millisecond,
			"4 ready ExchangeReplicates were blocked by paced ExchangeProbe at head")

		// Verify Probe #1 has NOT been prematurely dispatched while Probe #0 is still held.
		select {
		case err := <-doneProbe1:
			t.Fatalf("Probe #1 was prematurely flushed by replicate threshold (err=%v)", err)
		default:
		}
		batchesMid := link.snapshotBatches()
		require.Len(t, batchesMid, 3, "expected Probe #0 + Replicate #0 + 4-item Replicate batch only, got %d batches", len(batchesMid))
		require.Equal(t, ExchangeReplicate, batchesMid[2].Items[0].Kind)
		require.Len(t, batchesMid[2].Items, 4)

		// Now release Probe #0 and Replicate #0; Probe #1 flushes immediately on probeInflight==0.
		closeRelease()
		require.NoError(t, <-doneProbe0)
		<-doneRep0
		require.NoError(t, <-doneProbe1)
	})

	t.Run("same_channel_probe_behind_paced_replicate_never_overtakes", func(t *testing.T) {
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
			if len(batch.Items) > 0 && batch.Items[0].Kind == ExchangeProbe {
				return okProbeBatch(batch), true, nil
			}
			return ExchangeBatchResult{}, false, nil
		})

		b, cleanup := newAsyncTestPeerBatcher(t, link, func(cfg *peerBatcherConfig) {
			cfg.UrgentCoalesceWindow = 40 * time.Millisecond
			cfg.UrgentCoalesceFlushItems = 24
			cfg.MaxTargetFlight = 4
		})
		defer cleanup()

		// Hold an unrelated Replicate in flight so the next Replicate is paced.
		doneHold := make(chan struct{})
		require.NoError(t, b.submit(context.Background(), 2, testReplicateRequest(t, "1:hold", "hold", 1, []byte("h")), func(ReplicateResult, error) {
			close(doneHold)
		}))
		<-firstStarted

		// Same channel "1:same": Replicate first, then Probe.
		// Even though probeInflight == 0, Probe("1:same") MUST NOT overtake Replicate("1:same")!
		doneRep := make(chan struct{})
		doneProbe := make(chan error, 1)
		require.NoError(t, b.submit(context.Background(), 2, testReplicateRequest(t, "1:same", "same", 1, []byte("s")), func(ReplicateResult, error) {
			close(doneRep)
		}))
		require.NoError(t, b.submitProbe(context.Background(), 2, makeProbe("same"), func(_ ProbeResult, err error) {
			doneProbe <- err
		}))

		<-doneRep
		require.NoError(t, <-doneProbe)
		closeRelease()
		<-doneHold

		batches := link.snapshotBatches()
		var sameKinds []ExchangeKind
		for _, batch := range batches {
			for _, item := range batch.Items {
				if item.Kind == ExchangeReplicate && item.Replicate.ChannelKey == "1:same" {
					sameKinds = append(sameKinds, ExchangeReplicate)
				}
				if item.Kind == ExchangeProbe && item.Probe.ChannelKey == "1:same" {
					sameKinds = append(sameKinds, ExchangeProbe)
				}
			}
		}
		require.Equal(t, []ExchangeKind{ExchangeReplicate, ExchangeProbe}, sameKinds,
			"same-channel Probe overtook earlier Replicate")
	})

	t.Run("staggered_dual_kind_pacing_zero_timer_leaks_synctest", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			link := &gatedRecordingPeerLink{}
			releaseAll := make(chan struct{})
			var seq atomic.Int32
			link.setHook(func(ctx context.Context, _ ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, bool, error) {
				n := seq.Add(1)
				if n <= 2 {
					select {
					case <-releaseAll:
					case <-ctx.Done():
						return ExchangeBatchResult{}, true, ctx.Err()
					}
				}
				if len(batch.Items) > 0 && batch.Items[0].Kind == ExchangeProbe {
					return okProbeBatch(batch), true, nil
				}
				return ExchangeBatchResult{}, false, nil
			})

			b, cleanup := newAsyncTestPeerBatcher(t, link, func(cfg *peerBatcherConfig) {
				cfg.UrgentCoalesceWindow = 10 * time.Millisecond
				cfg.MaxTargetFlight = 4
			})

			done0 := make(chan struct{})
			done1 := make(chan error, 1)
			done2 := make(chan struct{})
			done3 := make(chan error, 1)

			require.NoError(t, b.submit(context.Background(), 2, testReplicateRequest(t, "1:st-r0", "st-r0", 1, []byte("r")), func(ReplicateResult, error) { close(done0) }))
			synctest.Wait()
			require.NoError(t, b.submitProbe(context.Background(), 2, makeProbe("st-p0"), func(_ ProbeResult, err error) { done1 <- err }))
			synctest.Wait()

			// Both kinds are now in flight; submit one paced item of each kind.
			require.NoError(t, b.submit(context.Background(), 2, testReplicateRequest(t, "1:st-r1", "st-r1", 1, []byte("r")), func(ReplicateResult, error) { close(done2) }))
			require.NoError(t, b.submitProbe(context.Background(), 2, makeProbe("st-p1"), func(_ ProbeResult, err error) { done3 <- err }))

			time.Sleep(15 * time.Millisecond)
			synctest.Wait()
			<-done2
			require.NoError(t, <-done3)

			close(releaseAll)
			<-done0
			require.NoError(t, <-done1)
			cleanup()
			synctest.Wait()
		})
	})
}
