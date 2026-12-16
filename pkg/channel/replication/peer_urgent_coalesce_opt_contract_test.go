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
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/WuKongIM/WuKongIM/pkg/workqueue"
	"github.com/stretchr/testify/require"
)

type gatedRecordingPeerLink struct {
	mu      sync.Mutex
	batches []ExchangeBatch
	onCall  func(ctx context.Context, node ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, bool, error)
}

func (l *gatedRecordingPeerLink) setHook(fn func(ctx context.Context, node ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, bool, error)) {
	l.mu.Lock()
	l.onCall = fn
	l.mu.Unlock()
}

func (l *gatedRecordingPeerLink) snapshotBatches() []ExchangeBatch {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]ExchangeBatch, len(l.batches))
	copy(out, l.batches)
	return out
}

func (l *gatedRecordingPeerLink) Exchange(ctx context.Context, node ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, error) {
	itemsCopy := append([]ExchangeItem(nil), batch.Items...)
	l.mu.Lock()
	l.batches = append(l.batches, ExchangeBatch{Version: batch.Version, Items: itemsCopy})
	hook := l.onCall
	l.mu.Unlock()
	if hook != nil {
		if res, handled, err := hook(ctx, node, batch); handled {
			return res, err
		}
	}
	out := ExchangeBatchResult{Version: ExchangeVersion, Items: make([]ExchangeItemResult, len(batch.Items))}
	for i, item := range batch.Items {
		out.Items[i] = durableExchangeResult(item)
	}
	return out, nil
}

func newAsyncTestPeerBatcher(t *testing.T, link PeerLink, cfgMod func(*peerBatcherConfig)) (*peerBatcher, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	pool, err := workqueue.NewBoundedPool(workqueue.BoundedPoolConfig{
		Name: "test_peer_urgent_coalesce", Workers: 8, QueueSize: 256, ReleaseTimeout: 2 * time.Second,
	}, func(_ context.Context, task func()) error {
		task()
		return nil
	})
	require.NoError(t, err)
	cfg := peerBatcherConfig{
		Link:                 link,
		Executor:             runtimePeerExecutor{pool: pool},
		CallbackExecutor:     runtimePeerExecutor{pool: pool},
		CallbackWorkers:      8,
		OwnerContext:         ctx,
		ExchangeTimeout:      5 * time.Second,
		MaxTargetFlight:      16,
		MaxBatchItems:        64,
		MaxBatchBytes:        1 << 20,
		MaxQueuedItems:       512,
		MaxQueuedBytes:       4 << 20,
		MaxTargetQueuedItems: 256,
		MaxTargetQueuedBytes: 2 << 20,
	}
	if cfgMod != nil {
		cfgMod(&cfg)
	}
	b, err := newPeerBatcher(cfg)
	require.NoError(t, err)
	cleanup := func() {
		b.stopAdmission()
		for !b.drainAccepted() {
			time.Sleep(time.Millisecond)
		}
		cancel()
		_ = pool.Close(context.Background())
	}
	return b, cleanup
}

// TestPeerBatcherUrgentCoalesceOptContract defines every failure mode for
// adaptive per-peer urgent ExchangeReplicate micro-coalescing in peerBatcher
// before implementation:
//  1. Idle / sequential traffic (inflight == 0) dispatches at 0 ms without
//     waiting for UrgentCoalesceWindow.
//  2. While an urgent RPC is already in flight, subsequent urgent replicates
//     coalesce across UrgentCoalesceWindow into one shared ExchangeBatch instead
//     of spawning one tiny RPC per item, while hitting UrgentCoalesceFlushItems
//     flushes immediately.
//  3. Non-replicate urgent work (ExchangeProbe) and graceful shutdown
//     (stopAdmission) bypass pacing immediately at 0 ms.
//  4. Default NewRuntime enables UrgentCoalesceWindow and leaves zero leaked
//     timers or goroutines under testing/synctest on idle and Close().
func TestPeerBatcherUrgentCoalesceOptContract(t *testing.T) {
	t.Run("idle_fast_path_dispatches_immediately_without_waiting_for_window", func(t *testing.T) {
		link := &gatedRecordingPeerLink{}
		b, cleanup := newAsyncTestPeerBatcher(t, link, func(cfg *peerBatcherConfig) {
			cfg.UrgentCoalesceWindow = 250 * time.Millisecond
		})
		defer cleanup()

		start := time.Now()
		for i := 0; i < 8; i++ {
			done := make(chan error, 1)
			key := ch.ChannelKey(fmt.Sprintf("1:idle-%d", i))
			req := testReplicateRequest(t, key, string(key), byte(i+1), []byte("idle"))
			require.NoError(t, b.submit(context.Background(), 2, req, func(res ReplicateResult, err error) {
				if err != nil {
					done <- err
					return
				}
				if res.Status != ReplicateDurable {
					done <- fmt.Errorf("unexpected status %v", res.Status)
					return
				}
				done <- nil
			}))
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(time.Second):
				t.Fatalf("idle item %d timed out", i)
			}
		}
		elapsed := time.Since(start)
		require.Less(t, elapsed, 80*time.Millisecond,
			"sequential idle submits waited on UrgentCoalesceWindow: elapsed=%v", elapsed)
	})

	t.Run("concurrent_inflight_coalesces_urgent_replicates_and_respects_early_flush", func(t *testing.T) {
		link := &gatedRecordingPeerLink{}
		firstStarted := make(chan struct{})
		releaseFirst := make(chan struct{})
		var releaseOnce sync.Once
		closeRelease := func() { releaseOnce.Do(func() { close(releaseFirst) }) }
		defer closeRelease()

		var seq atomic.Int32
		link.setHook(func(ctx context.Context, _ ch.NodeID, _ ExchangeBatch) (ExchangeBatchResult, bool, error) {
			if seq.Add(1) == 1 {
				close(firstStarted)
				select {
				case <-releaseFirst:
				case <-ctx.Done():
					return ExchangeBatchResult{}, true, ctx.Err()
				}
			}
			return ExchangeBatchResult{}, false, nil
		})

		b, cleanup := newAsyncTestPeerBatcher(t, link, func(cfg *peerBatcherConfig) {
			cfg.UrgentCoalesceWindow = 20 * time.Millisecond
			cfg.UrgentCoalesceFlushItems = 24
		})
		defer cleanup()

		var wg sync.WaitGroup
		wg.Add(1)
		req0 := testReplicateRequest(t, "1:ch-0", "ch-0", 1, []byte("first"))
		require.NoError(t, b.submit(context.Background(), 2, req0, func(res ReplicateResult, err error) {
			defer wg.Done()
			require.NoError(t, err)
			require.Equal(t, ReplicateDurable, res.Status)
		}))
		<-firstStarted

		// Submit 6 independent urgent channels while ch-0 is in flight; they must
		// coalesce into 1 shared batch on the 20ms pacing timer (not 6 separate RPCs).
		const followers = 6
		wg.Add(followers)
		for i := 1; i <= followers; i++ {
			key := ch.ChannelKey(fmt.Sprintf("1:ch-%d", i))
			req := testReplicateRequest(t, key, string(key), byte(i+1), []byte("payload"))
			require.NoError(t, b.submit(context.Background(), 2, req, func(res ReplicateResult, err error) {
				defer wg.Done()
				require.NoError(t, err)
				require.Equal(t, ReplicateDurable, res.Status)
			}))
		}

		// Wait slightly past UrgentCoalesceWindow while first RPC is STILL held,
		// proving the paced batch dispatches independently and coalesces all 6.
		time.Sleep(45 * time.Millisecond)
		batches := link.snapshotBatches()
		require.Equal(t, 2, len(batches), "expected 1 first RPC + 1 coalesced 6-item RPC, got %d batches", len(batches))
		require.Len(t, batches[1].Items, followers, "expected all 6 concurrent urgent replicates in one batch")

		closeRelease()
		wg.Wait()

		// Sub-check: hitting UrgentCoalesceFlushItems flushes immediately without waiting 500ms.
		link2 := &gatedRecordingPeerLink{}
		first2Started := make(chan struct{})
		release2 := make(chan struct{})
		var rel2Once sync.Once
		closeRel2 := func() { rel2Once.Do(func() { close(release2) }) }
		defer closeRel2()
		var seq2 atomic.Int32
		link2.setHook(func(ctx context.Context, _ ch.NodeID, _ ExchangeBatch) (ExchangeBatchResult, bool, error) {
			if seq2.Add(1) == 1 {
				close(first2Started)
				select {
				case <-release2:
				case <-ctx.Done():
					return ExchangeBatchResult{}, true, ctx.Err()
				}
			}
			return ExchangeBatchResult{}, false, nil
		})
		b2, cleanup2 := newAsyncTestPeerBatcher(t, link2, func(cfg *peerBatcherConfig) {
			cfg.UrgentCoalesceWindow = 500 * time.Millisecond
			cfg.UrgentCoalesceFlushItems = 4
		})
		defer cleanup2()

		done0 := make(chan struct{})
		require.NoError(t, b2.submit(context.Background(), 2, req0, func(ReplicateResult, error) { close(done0) }))
		<-first2Started

		earlyStart := time.Now()
		var earlyWG sync.WaitGroup
		earlyWG.Add(4)
		for i := 1; i <= 4; i++ {
			key := ch.ChannelKey(fmt.Sprintf("1:early-%d", i))
			req := testReplicateRequest(t, key, string(key), byte(i+10), []byte("early"))
			require.NoError(t, b2.submit(context.Background(), 2, req, func(res ReplicateResult, err error) {
				defer earlyWG.Done()
				require.NoError(t, err)
				require.Equal(t, ReplicateDurable, res.Status)
			}))
		}
		earlyWG.Wait()
		require.Less(t, time.Since(earlyStart), 150*time.Millisecond,
			"reaching UrgentCoalesceFlushItems must flush immediately without waiting 500ms")
		batches2 := link2.snapshotBatches()
		require.Equal(t, 2, len(batches2))
		require.Len(t, batches2[1].Items, 4)

		closeRel2()
		<-done0
	})

	t.Run("non_replicate_items_and_shutdown_bypass_pacing_immediately", func(t *testing.T) {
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
			if len(batch.Items) == 1 && batch.Items[0].Kind == ExchangeProbe {
				probeReq := *batch.Items[0].Probe
				return ExchangeBatchResult{
					Version: ExchangeVersion,
					Items: []ExchangeItemResult{{
						RequestID: batch.Items[0].RequestID,
						Probe: ProbeResult{
							Proof:   probeProofFor(probeReq),
							Entries: []EntryProbe{{Index: 1}},
						},
					}},
				}, true, nil
			}
			return ExchangeBatchResult{}, false, nil
		})

		b, cleanup := newAsyncTestPeerBatcher(t, link, func(cfg *peerBatcherConfig) {
			cfg.UrgentCoalesceWindow = 500 * time.Millisecond
		})
		defer cleanup()

		done0 := make(chan struct{})
		req0 := testReplicateRequest(t, "1:hold", "hold", 1, []byte("hold"))
		require.NoError(t, b.submit(context.Background(), 2, req0, func(ReplicateResult, error) { close(done0) }))
		<-firstStarted

		// ExchangeProbe must dispatch immediately without waiting 500ms.
		probeStart := time.Now()
		probeDone := make(chan error, 1)
		require.NoError(t, b.submitProbe(context.Background(), 2, ProbeRequest{
			ChannelKey: "1:probe", ChannelID: ch.ChannelID{ID: "probe", Type: 1},
			Leader: 1, Follower: 2, Indexes: []uint64{1},
		}, func(res ProbeResult, err error) {
			if err != nil {
				probeDone <- err
				return
			}
			if res.Proof.ChannelKey != "1:probe" {
				probeDone <- fmt.Errorf("probe proof = %+v", res.Proof)
				return
			}
			probeDone <- nil
		}))
		select {
		case err := <-probeDone:
			require.NoError(t, err)
			require.Less(t, time.Since(probeStart), 150*time.Millisecond, "ExchangeProbe must bypass urgent replicate pacing")
		case <-time.After(time.Second):
			t.Fatal("probe timed out")
		}

		// Queued urgent replicate must flush immediately when stopAdmission is called.
		queuedDone := make(chan struct{})
		reqQueued := testReplicateRequest(t, "1:shutdown-flush", "shutdown-flush", 2, []byte("flush"))
		require.NoError(t, b.submit(context.Background(), 2, reqQueued, func(ReplicateResult, error) { close(queuedDone) }))
		stopStart := time.Now()
		b.stopAdmission()
		select {
		case <-queuedDone:
			require.Less(t, time.Since(stopStart), 150*time.Millisecond, "stopAdmission must flush paced urgent work immediately")
		case <-time.After(time.Second):
			t.Fatal("paced urgent item did not flush on stopAdmission")
		}

		closeRelease()
		<-done0
	})

	t.Run("runtime_defaults_and_synctest_zero_timer_leaks", func(t *testing.T) {
		cfg := normalizeRuntimeConfig(RuntimeConfig{})
		require.Greater(t, cfg.UrgentCoalesceWindow, time.Duration(0),
			"normalizeRuntimeConfig must default UrgentCoalesceWindow > 0")

		synctest.Test(t, func(t *testing.T) {
			link := &gatedRecordingPeerLink{}
			firstStarted := make(chan struct{})
			releaseFirst := make(chan struct{})
			var seq atomic.Int32
			link.setHook(func(ctx context.Context, _ ch.NodeID, _ ExchangeBatch) (ExchangeBatchResult, bool, error) {
				if seq.Add(1) == 1 {
					close(firstStarted)
					<-releaseFirst
				}
				return ExchangeBatchResult{}, false, nil
			})

			store, err := NewStoreAdapter(StoreAdapterConfig{
				Factory: channelstore.NewMemoryFactory(), MaxBatchItems: MaxExchangeBatchItems, MaxBatchBytes: MaxExchangeBatchBytes,
			})
			require.NoError(t, err)
			rt, err := NewRuntime(RuntimeConfig{
				LocalNode: 1, Store: store, Link: link, Goroutines: goruntimeregistry.New(),
				LocalWorkers: 2, PeerWorkers: 4, PeerTargetFlight: 4, RepairWorkers: 1,
				UrgentCoalesceWindow: 4 * time.Millisecond,
			})
			require.NoError(t, err)

			var wg sync.WaitGroup
			wg.Add(3)
			req0 := testReplicateRequest(t, "1:st-0", "st-0", 1, []byte("st0"))
			require.NoError(t, rt.peers.submit(context.Background(), 2, req0, func(ReplicateResult, error) { wg.Done() }))
			<-firstStarted

			req1 := testReplicateRequest(t, "1:st-1", "st-1", 2, []byte("st1"))
			req2 := testReplicateRequest(t, "1:st-2", "st-2", 3, []byte("st2"))
			require.NoError(t, rt.peers.submit(context.Background(), 2, req1, func(ReplicateResult, error) { wg.Done() }))
			require.NoError(t, rt.peers.submit(context.Background(), 2, req2, func(ReplicateResult, error) { wg.Done() }))

			synctest.Wait()
			time.Sleep(10 * time.Millisecond)
			synctest.Wait()
			close(releaseFirst)
			wg.Wait()

			require.NoError(t, rt.Close(context.Background()))
		})
	})
}
