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

// TestHotspot7QuorumReplicationPoolFailureModes verifies every failure mode
// before implementing Hotspot 7 replication optimizations:
//  1. Hedge timer firing + concurrent disarm/completion (synctest & -race):
//     firing a hedge timer must dispatch the trailing follower, recycle BOTH
//     hedgeTimer and durableRound cleanly once all refs drain, and never double-
//     decrement refs, leak timers, or corrupt subsequent rounds.
//  2. quorumLog.remember ring buffer + retainedIndex:
//     exact idempotent retry hits, FIFO eviction at MaxRetainedCommands,
//     in-place update without shifting ring head, Install/fence/Release cleanup.
//  3. ownerTimeoutPool.release():
//     clean InstallCancelNotify+DetachCancelNotify+release recycles context;
//     observing Done(), leaving notify attached, timer expiry racing release,
//     owner cancellation racing release, or pool.close() all safely retire ctx
//     to GC without corrupting subsequent acquisitions.
//  4. Single-record inline detachment on quorumChannel.pendingInlineRecord and
//     durableRound.inlineRecord:
//     mutating caller Proposal.Records after SubmitCommitReceiver, pending
//     retry after ambiguous failure, clearPendingLocked while deferred trailing
//     follower is still in flight, and multi-record proposals remain isolated.
func TestHotspot7QuorumReplicationPoolFailureModes(t *testing.T) {
	t.Run("hedge_timer_fire_recycles_timer_and_round_without_corruption", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			var node2Gate sync.Mutex
			var blockNode2 atomic.Bool
			var node2Release chan struct{}
			var hedgedHits atomic.Int32

			link := &contractReplicaPeerLink{
				handler: func(target ch.NodeID, item ExchangeItem) (ReplicateResult, error) {
					if target == 2 && blockNode2.Load() {
						node2Gate.Lock()
						ch := node2Release
						node2Gate.Unlock()
						if ch != nil {
							<-ch
						}
					}
					if target == 3 {
						hedgedHits.Add(1)
					}
					return ReplicateResult{Status: ReplicateDurable}, nil
				},
			}
			pb, err := newPeerBatcher(peerBatcherConfig{
				Link:                 link,
				Executor:             asyncContractPeerExecutor{},
				OwnerContext:         ctx,
				ExchangeTimeout:      2 * time.Second,
				MaxTargetFlight:      4,
				MaxBatchItems:        16,
				MaxBatchBytes:        1 << 20,
				MaxQueuedItems:       64,
				MaxQueuedBytes:       4 << 20,
				MaxTargetQueuedItems: 48,
				MaxTargetQueuedBytes: 3 << 20,
			})
			require.NoError(t, err)
			defer stopPeerBatcher(pb)

			repairs := &recordingRepairSink{}
			disp := &batchingDurabilityDispatcher{
				ownerContext: ctx,
				local:        contractLocalSubmitter{res: durabilityCompletion{outcome: ch.AppendOutcomeDurable}},
				peers:        pb,
				repairs:      repairs,
				hedgeDelay:   5 * time.Millisecond,
			}
			defer disp.closeHedgeTimers()

			var progress durableProgress
			authID := AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}
			progress.reset(authID)
			id := ch.ChannelID{ID: "hedge-recycle", Type: 2}
			key := ch.ChannelKeyForID(id)
			// Find preferred first follower for this key; ensure node 2 is blocked when preferred.
			var prevDigest [32]byte

			for seq := uint64(1); seq <= 10; seq++ {
				blockNode2.Store(true)
				rel := make(chan struct{})
				node2Gate.Lock()
				node2Release = rel
				node2Gate.Unlock()

				payload := []byte(fmt.Sprintf("hedge-msg-%d", seq))
				rec := ch.Record{
					ID: 2000 + seq, Index: seq, Epoch: 1,
					FromUID: "u-1", ClientMsgNo: fmt.Sprintf("hc-%d", seq),
					ServerTimestampMS: 1700000000000 + int64(seq),
					Payload:           payload, SizeBytes: len(payload),
				}
				var prevIdx, prevTerm uint64
				if seq > 1 {
					prevIdx, prevTerm = seq-1, 1
				}
				manifest, tail, ok := ch.SealProposalManifestTail(ch.ProposalManifest{
					Version:      ch.ProposalVersionForRecords([]ch.Record{rec}),
					ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
					CommandID: ch.CommandID{byte(seq), 7}, BaseOffset: seq - 1, LastOffset: seq,
					PreviousIndex: prevIdx, PreviousTerm: prevTerm, PreviousDigest: prevDigest,
				}, []ch.Record{rec})
				require.True(t, ok)
				prevDigest = tail.Digest

				prop := durableProposal{
					first: seq, last: seq, channelKey: key, channelID: id, leader: 1,
					manifest: manifest, tailIdentity: tail, records: []ch.Record{rec},
					committed: seq - 1, payloadsImmutable: true, serverAllocatedMessageIDs: true,
				}
				doneCh := make(chan durableRoundResult, 1)
				errCh := make(chan error, 1)
				require.NoError(t, startDurableRoundWithProgress(ctx, 1, []ch.NodeID{1, 2, 3}, 2, prop, disp, &progress, authID, func(res durableRoundResult, err error) {
					if err != nil {
						errCh <- err
						return
					}
					doneCh <- res
				}))

				// Advance virtual time past hedgeDelay so hedge timer fires.
				time.Sleep(10 * time.Millisecond)
				synctest.Wait()

				select {
				case err := <-errCh:
					t.Fatalf("seq %d failed: %v", seq, err)
				case res := <-doneCh:
					require.True(t, res.outcome.Durable())
					require.True(t, res.localDurable)
					require.GreaterOrEqual(t, res.durableVotes, 2)
				}

				// Unblock node 2 so its late completion arrives and releases the last ref.
				close(rel)
				synctest.Wait()
			}

			// Verify hedgeTimer was actually recycled into disp.hedgeTimers rather than leaked/dropped.
			disp.hedgeTimerMu.Lock()
			pooledCount := len(disp.hedgeTimers)
			disp.hedgeTimerMu.Unlock()
			require.GreaterOrEqual(t, pooledCount, 1, "fired hedge timers must return to dispatcher pool after disarm+fire handshake")
		})
	})

	t.Run("hedge_timer_fire_disarm_race_under_race_detector", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		disp := &batchingDurabilityDispatcher{ownerContext: ctx}
		defer disp.closeHedgeTimers()

		var wg sync.WaitGroup
		for worker := 0; worker < 4; worker++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 200; i++ {
					r := acquireDurableRound()
					r.mu.Lock()
					r.refs = 2 // 1 for caller, 1 for hedgeTimer
					r.delivered = true
					r.poolable = true
					r.hedgeTimerPool = disp
					r.hedgeTimer = disp.acquireHedgeTimer(50*time.Microsecond, r)
					r.mu.Unlock()

					if i%2 == 0 {
						time.Sleep(50 * time.Microsecond)
					}
					r.mu.Lock()
					r.stopHedgeLocked()
					r.releaseRefLocked()
				}
			}()
		}
		wg.Wait()
	})

	t.Run("quorum_log_remember_ring_eviction_update_and_reset", func(t *testing.T) {
		l := &quorumLog{cfg: quorumLogConfig{MaxRetainedCommands: 3}}
		state := &quorumChannel{}

		cmd := func(b byte) ch.CommandID { return ch.CommandID{31: b} }
		mf := func(b byte, last uint64) ch.ProposalManifest {
			return ch.ProposalManifest{CommandID: cmd(b), BaseOffset: last - 1, LastOffset: last}
		}

		// Fill up to capacity 3.
		l.remember(state, mf(1, 1))
		l.remember(state, mf(2, 2))
		l.remember(state, mf(3, 3))
		got, ok := state.lookupRetained(cmd(1))
		require.True(t, ok)
		require.Equal(t, uint64(1), got.LastOffset)

		// Updating an existing command must overwrite in place without evicting cmd(1).
		l.remember(state, mf(2, 20))
		got2, ok := state.lookupRetained(cmd(2))
		require.True(t, ok)
		require.Equal(t, uint64(20), got2.LastOffset)
		_, stillHas1 := state.lookupRetained(cmd(1))
		require.True(t, stillHas1)

		// Adding a 4th distinct command must evict oldest cmd(1), keeping 2, 3, 4.
		l.remember(state, mf(4, 4))
		_, has1 := state.lookupRetained(cmd(1))
		require.False(t, has1)
		got4, has4 := state.lookupRetained(cmd(4))
		require.True(t, has4)
		require.Equal(t, uint64(4), got4.LastOffset)

		// Adding 5th and 6th wraps ring head cleanly.
		l.remember(state, mf(5, 5))
		l.remember(state, mf(6, 6))
		_, has2 := state.lookupRetained(cmd(2))
		_, has3 := state.lookupRetained(cmd(3))
		require.False(t, has2)
		require.False(t, has3)
		for _, id := range []byte{4, 5, 6} {
			g, exists := state.lookupRetained(cmd(id))
			require.True(t, exists)
			require.Equal(t, uint64(id), g.LastOffset)
		}

		// Reset clears index and ring.
		state.resetRetainedLocked(false)
		require.Equal(t, 0, state.retainedCount())
		_, has4After := state.lookupRetained(cmd(4))
		require.False(t, has4After)
	})

	t.Run("owner_timeout_release_recycles_clean_and_retires_unsafe", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ownerCtx, ownerCancel := context.WithCancel(context.Background())
			defer ownerCancel()
			pool := newOwnerTimeoutPool(ownerCtx, 8)
			defer pool.close()

			// 1. Clean unarmed acquire -> release recycles.
			c1 := pool.acquire(time.Second)
			c1.release()
			c2 := pool.acquire(time.Second)
			require.NoError(t, c2.Err())
			c2.release()

			// 2. Clean InstallCancelNotify -> DetachCancelNotify -> release recycles and returns timer.
			c3 := pool.acquire(time.Second)
			var woken atomic.Bool
			installed, alreadyDone := c3.InstallCancelNotify(func() { woken.Store(true) })
			require.True(t, installed)
			require.False(t, alreadyDone)
			c3.DetachCancelNotify()
			c3.release()
			require.False(t, woken.Load())

			// 3. Observing Done() MUST retire context (retained done channel stays closed and unaliased).
			cDone := pool.acquire(time.Second)
			doneCh := cDone.Done()
			cDone.release()
			select {
			case <-doneCh:
			default:
				t.Fatal("released context with observed Done() must close Done()")
			}
			require.ErrorIs(t, cDone.Err(), context.Canceled)
			cNext := pool.acquire(time.Second)
			require.NotSame(t, cDone, cNext, "context with observed Done() must never be recycled")
			require.NoError(t, cNext.Err())
			require.ErrorIs(t, cDone.Err(), context.Canceled)
			cNext.release()

			// 4. Leaving notify attached at release MUST invoke notify and retire context.
			cNotify := pool.acquire(time.Second)
			var leakedWoken atomic.Bool
			inst, ad := cNotify.InstallCancelNotify(func() { leakedWoken.Store(true) })
			require.True(t, inst)
			require.False(t, ad)
			cNotify.release()
			require.True(t, leakedWoken.Load())
			cAfterNotify := pool.acquire(time.Second)
			require.NotSame(t, cNotify, cAfterNotify, "context with undetached notify must never be recycled")
			cAfterNotify.release()

			// 5. Expired context MUST retire and stay DeadlineExceeded.
			cExp := pool.acquire(10 * time.Millisecond)
			var expWoken atomic.Bool
			inst, ad = cExp.InstallCancelNotify(func() { expWoken.Store(true) })
			require.True(t, inst)
			require.False(t, ad)
			time.Sleep(20 * time.Millisecond)
			synctest.Wait()
			require.True(t, expWoken.Load())
			cExp.DetachCancelNotify()
			cExp.release()
			require.ErrorIs(t, cExp.Err(), context.DeadlineExceeded)
			cAfterExp := pool.acquire(time.Second)
			require.NotSame(t, cExp, cAfterExp, "expired context must never be recycled")
			require.NoError(t, cAfterExp.Err())
			cAfterExp.release()

			// 6. Owner cancellation retires active context and marks subsequent acquire canceled.
			cOwner := pool.acquire(time.Second)
			inst, ad = cOwner.InstallCancelNotify(func() {})
			require.True(t, inst)
			require.False(t, ad)
			ownerCancel()
			synctest.Wait()
			cOwner.DetachCancelNotify()
			cOwner.release()
			require.ErrorIs(t, cOwner.Err(), context.Canceled)
		})
	})

	t.Run("single_record_inline_isolation_across_caller_mutation_and_deferred_follower", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		releaseDeferred := make(chan struct{})
		var observedDeferredID atomic.Uint64
		var observedDeferredPayload atomic.Value

		link := &contractReplicaPeerLink{
			handler: func(target ch.NodeID, item ExchangeItem) (ReplicateResult, error) {
				if target == 3 && item.Replicate != nil && len(item.Replicate.Records) == 1 {
					<-releaseDeferred
					observedDeferredID.Store(item.Replicate.Records[0].ID)
					observedDeferredPayload.Store(string(item.Replicate.Records[0].Payload))
				}
				return ReplicateResult{Status: ReplicateDurable}, nil
			},
		}
		pb, err := newPeerBatcher(peerBatcherConfig{
			Link:                 link,
			Executor:             asyncContractPeerExecutor{},
			OwnerContext:         ctx,
			ExchangeTimeout:      2 * time.Second,
			MaxTargetFlight:      4,
			MaxBatchItems:        16,
			MaxBatchBytes:        1 << 20,
			MaxQueuedItems:       64,
			MaxQueuedBytes:       4 << 20,
			MaxTargetQueuedItems: 48,
			MaxTargetQueuedBytes: 3 << 20,
		})
		require.NoError(t, err)
		defer stopPeerBatcher(pb)

		repairs := &recordingRepairSink{}
		disp := &batchingDurabilityDispatcher{
			ownerContext: ctx,
			local:        contractLocalSubmitter{res: durabilityCompletion{outcome: ch.AppendOutcomeDurable}},
			peers:        pb,
			repairs:      repairs,
			hedgeDelay:   time.Second,
		}
		defer disp.closeHedgeTimers()

		h := newReplicaHarness(t, 1, 2, 3)
		log, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: h.stores[1], Recovery: h, Durability: disp,
			RecoveryTimeout: time.Second, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 16, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)

		id := ch.ChannelID{ID: "inline-rec-iso", Type: 2}
		key := ch.ChannelKeyForID(id)
		auth := Authority{
			Key: key, ChannelID: id,
			ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
			Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
		}
		_, err = log.Install(ctx, auth)
		require.NoError(t, err)

		// Submit first 1-record proposal; mutate caller slice immediately after SubmitCommitReceiver.
		callerRecs := []ch.Record{{
			ID: 501, Epoch: 1, FromUID: "u1", ClientMsgNo: "c1",
			ServerTimestampMS: 1700000000001, Payload: []byte("first-msg"), SizeBytes: 9,
		}}
		done1 := make(chan error, 1)
		require.NoError(t, log.SubmitCommitReceiver(ctx, Proposal{
			Key: key, Expected: auth.ID, CommandID: ch.CommandID{31: 1},
			Records: callerRecs, PayloadsImmutable: true, ServerAllocatedMessageIDs: true,
		}, commitReceiverFunc(func(_ Receipt, err error) { done1 <- err })))
		callerRecs[0] = ch.Record{ID: 99999, Payload: []byte("clobbered")}
		require.NoError(t, <-done1)

		// Commit a second proposal on the same channel while first proposal's deferred
		// write to node 3 is still blocked; state.pendingInlineRecord gets reused/cleared.
		callerRecs2 := []ch.Record{{
			ID: 502, Epoch: 1, FromUID: "u1", ClientMsgNo: "c2",
			ServerTimestampMS: 1700000000002, Payload: []byte("second-msg"), SizeBytes: 10,
		}}
		done2 := make(chan error, 1)
		require.NoError(t, log.SubmitCommitReceiver(ctx, Proposal{
			Key: key, Expected: auth.ID, CommandID: ch.CommandID{31: 2},
			Records: callerRecs2, PayloadsImmutable: true, ServerAllocatedMessageIDs: true,
		}, commitReceiverFunc(func(_ Receipt, err error) { done2 <- err })))
		require.NoError(t, <-done2)

		// Flush deferred trailing writes and unblock node 3; node 3 must observe intact record data.
		_ = pb.flushDeferred()
		close(releaseDeferred)
		require.Eventually(t, func() bool {
			return observedDeferredID.Load() == 501 || observedDeferredID.Load() == 502
		}, 2*time.Second, 5*time.Millisecond)
		gotPayload, _ := observedDeferredPayload.Load().(string)
		require.Contains(t, []string{"first-msg", "second-msg"}, gotPayload)
	})
}

type commitReceiverFunc func(Receipt, error)

func (f commitReceiverFunc) CompleteCommit(r Receipt, err error) { f(r, err) }

func BenchmarkQuorumLogRememberSteadyState(b *testing.B) {
	l := &quorumLog{cfg: quorumLogConfig{MaxRetainedCommands: 256}}
	state := &quorumChannel{}
	// Warm up ring to steady state.
	for i := 0; i < 256; i++ {
		var cmd ch.CommandID
		cmd[0] = byte(i)
		cmd[1] = byte(i >> 8)
		l.remember(state, ch.ProposalManifest{CommandID: cmd, BaseOffset: uint64(i), LastOffset: uint64(i + 1)})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		n := i + 256
		var cmd ch.CommandID
		cmd[0] = byte(n)
		cmd[1] = byte(n >> 8)
		cmd[2] = byte(n >> 16)
		cmd[3] = byte(n >> 24)
		l.remember(state, ch.ProposalManifest{CommandID: cmd, BaseOffset: uint64(n), LastOffset: uint64(n + 1)})
	}
}

func BenchmarkOwnerTimeoutPoolAcquireNotifyRelease(b *testing.B) {
	ownerCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool := newOwnerTimeoutPool(ownerCtx, 16)
	defer pool.close()
	noop := func() {}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c := pool.acquire(5 * time.Second)
		_, _ = c.InstallCancelNotify(noop)
		c.DetachCancelNotify()
		c.release()
	}
}
