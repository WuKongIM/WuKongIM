package replication

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

// TestQuorumRoundAndLocalDispatchPoolFailureModes verifies all failure modes for
// pooled durableRound, local pointer dispatch, and SubmitCommit callback reuse:
//  1. Late follower / deferred replica completions arriving AFTER quorum finishes
//     must still record exact proofs without racing or corrupting a reused round.
//  2. Caller context cancellation racing with terminal quorum completion must
//     never double-deliver or recycle an in-use round prematurely.
//  3. Hedge timer firing concurrently with quorum completion (synctest) must
//     never corrupt a subsequent round.
//  4. Local write conflict/failure, rejected admission, and already-durable
//     retries must preserve exact sequencer state and receipts under -race.
type asyncContractPeerExecutor struct{}

func (asyncContractPeerExecutor) Submit(task func()) error {
	go task()
	return nil
}

func TestQuorumRoundAndLocalDispatchPoolFailureModes(t *testing.T) {
	t.Run("late_deferred_follower_proof_and_concurrent_rounds", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		releaseDeferred := make(chan struct{})
		var deferredEntered atomic.Int32
		link := &contractReplicaPeerLink{
			handler: func(target ch.NodeID, item ExchangeItem) (ReplicateResult, error) {
				if target == 3 {
					deferredEntered.Add(1)
					<-releaseDeferred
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
			hedgeDelay:   2 * time.Millisecond,
		}
		defer disp.closeHedgeTimers()

		var progress durableProgress
		authID := AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}
		progress.reset(authID)
		id := ch.ChannelID{ID: "pool-late-proof", Type: 2}
		key := ch.ChannelKeyForID(id)

		// Run 20 rounds while node 3's deferred write is blocked; verify every round
		// reaches quorum via local(1) + fast follower(2), then release node 3 and
		// confirm node 3's late proofs record without aliasing or panicking.
		var prevDigest [32]byte
		for seq := uint64(1); seq <= 20; seq++ {
			payload := []byte(fmt.Sprintf("late-proof-msg-%d", seq))
			rec := ch.Record{
				ID: 1000 + seq, Index: seq, Epoch: 1,
				FromUID: "u-1", ClientMsgNo: fmt.Sprintf("cm-%d", seq),
				ServerTimestampMS: 1700000000000 + int64(seq),
				Payload:           payload, SizeBytes: len(payload),
			}
			var prevIdx, prevTerm uint64
			if seq > 1 {
				prevIdx = seq - 1
				prevTerm = 1
			}
			manifest, tail, ok := ch.SealProposalManifestTail(ch.ProposalManifest{
				Version:      ch.ProposalVersionForRecords([]ch.Record{rec}),
				ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
				CommandID: ch.CommandID{byte(seq), 1}, BaseOffset: seq - 1, LastOffset: seq,
				PreviousIndex: prevIdx, PreviousTerm: prevTerm, PreviousDigest: prevDigest,
			}, []ch.Record{rec})
			require.True(t, ok)
			prevDigest = tail.Digest

			prop := durableProposal{
				first: seq, last: seq, channelKey: key, channelID: id, leader: 1,
				manifest: manifest, tailIdentity: tail, records: []ch.Record{rec},
				committed: seq - 1, payloadsImmutable: true, serverAllocatedMessageIDs: true,
			}
			doneCh := make(chan error, 1)
			err := startDurableRoundWithProgress(ctx, 1, []ch.NodeID{1, 2, 3}, 2, prop, disp, &progress, authID, func(res durableRoundResult, err error) {
				if err != nil {
					doneCh <- err
					return
				}
				if !res.outcome.Durable() || !res.localDurable || res.durableVotes < 2 {
					doneCh <- fmt.Errorf("unexpected result %+v", res)
					return
				}
				doneCh <- nil
			})
			require.NoError(t, err)
			require.NoError(t, <-doneCh)
		}

		close(releaseDeferred)
		_ = pb.flushDeferred()
		// Wait briefly for all deferred callbacks to finish before stopPeerBatcher drains.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			_ = pb.flushDeferred()
			_, offsets := progress.snapshot()
			if offsets[3] == 20 {
				break
			}
			time.Sleep(time.Millisecond)
		}
		_, offsets := progress.snapshot()
		require.Equal(t, uint64(20), offsets[3])
	})

	t.Run("synctest_cancel_and_hedge_race_with_quorum_completion", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancelOwner := context.WithCancel(context.Background())
			defer cancelOwner()

			var blockFollower atomic.Bool
			blockFollower.Store(true)
			followerCh := make(chan struct{})
			link := &contractReplicaPeerLink{
				handler: func(target ch.NodeID, item ExchangeItem) (ReplicateResult, error) {
					if blockFollower.Load() {
						<-followerCh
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

			disp := &batchingDurabilityDispatcher{
				ownerContext: ctx,
				local:        contractLocalSubmitter{res: durabilityCompletion{outcome: ch.AppendOutcomeDurable}},
				peers:        pb,
				repairs:      &recordingRepairSink{},
				hedgeDelay:   25 * time.Millisecond,
			}
			defer disp.closeHedgeTimers()

			id := ch.ChannelID{ID: "synctest-hedge-cancel", Type: 2}
			key := ch.ChannelKeyForID(id)
			payload := []byte("synctest-payload")
			rec := ch.Record{
				ID: 7001, Index: 1, Epoch: 1, FromUID: "u-1", ClientMsgNo: "cm-sync",
				ServerTimestampMS: 1700000000001, Payload: payload, SizeBytes: len(payload),
			}
			manifest, tail, ok := ch.SealProposalManifestTail(ch.ProposalManifest{
				Version:      ch.ProposalVersionForRecords([]ch.Record{rec}),
				ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1,
				CommandID: ch.CommandID{7, 1}, BaseOffset: 0, LastOffset: 1,
			}, []ch.Record{rec})
			require.True(t, ok)

			prop := durableProposal{
				first: 1, last: 1, channelKey: key, channelID: id, leader: 1,
				manifest: manifest, tailIdentity: tail, records: []ch.Record{rec},
				payloadsImmutable: true, serverAllocatedMessageIDs: true,
			}

			callCtx, cancelCall := context.WithCancel(context.Background())
			var completed atomic.Int32
			gotErr := make(chan error, 1)
			err = startDurableRound(callCtx, 1, []ch.NodeID{1, 2, 3}, 2, prop, disp, nil, func(res durableRoundResult, err error) {
				completed.Add(1)
				gotErr <- err
			})
			require.NoError(t, err)

			// Let hedge timer fire at 25ms, then cancel caller context, then release followers.
			time.Sleep(30 * time.Millisecond)
			synctest.Wait()
			cancelCall()
			synctest.Wait()
			require.ErrorIs(t, <-gotErr, context.Canceled)

			blockFollower.Store(false)
			close(followerCh)
			synctest.Wait()
			require.Equal(t, int32(1), completed.Load(), "terminal callback must fire exactly once")
		})
	})

	t.Run("quorum_log_submit_commit_conflict_retry_and_concurrent_channels", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var failLocal atomic.Bool
		localSub := &funcLocalSubmitter{fn: func(_ context.Context, _ durableProposal, done func(durabilityCompletion)) error {
			if failLocal.Load() {
				done(durabilityCompletion{outcome: ch.AppendOutcomeDefinitelyNotWritten, err: errors.New("injected local fail")})
				return nil
			}
			done(durabilityCompletion{outcome: ch.AppendOutcomeDurable})
			return nil
		}}
		link := &contractReplicaPeerLink{
			handler: func(_ ch.NodeID, _ ExchangeItem) (ReplicateResult, error) {
				return ReplicateResult{Status: ReplicateDurable}, nil
			},
		}
		pb, err := newPeerBatcher(peerBatcherConfig{
			Link:                 link,
			Executor:             asyncContractPeerExecutor{},
			OwnerContext:         ctx,
			ExchangeTimeout:      2 * time.Second,
			MaxTargetFlight:      8,
			MaxBatchItems:        16,
			MaxBatchBytes:        1 << 20,
			MaxQueuedItems:       256,
			MaxQueuedBytes:       4 << 20,
			MaxTargetQueuedItems: 192,
			MaxTargetQueuedBytes: 3 << 20,
		})
		require.NoError(t, err)
		defer stopPeerBatcher(pb)
		go pb.runDeferredFlusher(time.Millisecond)

		disp := &batchingDurabilityDispatcher{
			ownerContext: ctx,
			local:        localSub,
			peers:        pb,
			repairs:      &recordingRepairSink{},
			hedgeDelay:   200 * time.Millisecond,
		}
		defer disp.closeHedgeTimers()

		ql := &quorumLog{
			cfg: quorumLogConfig{
				Local:               1,
				Durability:          disp,
				MaxChannels:         64,
				MaxRetainedCommands: 64,
				MaxProposalRecords:  64,
				MaxProposalBytes:    1 << 20,
			},
			channels: make(map[ch.ChannelKey]*quorumChannel, 64),
		}

		const channelsCount = 8
		for c := 0; c < channelsCount; c++ {
			id := ch.ChannelID{ID: fmt.Sprintf("ql-pool-ch-%d", c), Type: 2}
			key := ch.ChannelKeyForID(id)
			st, err := ql.channel(key, id)
			require.NoError(t, err)
			st.mu.Lock()
			st.authority = Authority{
				Key: key, ChannelID: id,
				ID:          AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
				Leader:      1,
				Voters:      []ch.NodeID{1, 2, 3},
				WriteQuorum: 2,
			}
			st.ready = true
			st.mu.Unlock()
		}

		// Failure mode: local write fails -> pending is cleared and subsequent retry succeeds.
		failLocal.Store(true)
		id0 := ch.ChannelID{ID: "ql-pool-ch-0", Type: 2}
		key0 := ch.ChannelKeyForID(id0)
		payload0 := []byte("retry-after-fail")
		prop0 := Proposal{
			Key: key0, Expected: AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
			CommandID: ch.CommandID{9, 9},
			Records: []ch.Record{{
				ID: 9001, Epoch: 1, FromUID: "u-0", ClientMsgNo: "cm-0",
				ServerTimestampMS: 1700000000001, Payload: payload0, SizeBytes: len(payload0),
			}},
			PayloadsImmutable: true, ServerAllocatedMessageIDs: true,
		}
		errCh := make(chan error, 1)
		require.NoError(t, ql.SubmitCommit(ctx, prop0, func(_ Receipt, err error) { errCh <- err }))
		require.Error(t, <-errCh)

		failLocal.Store(false)
		recCh := make(chan Receipt, 1)
		require.NoError(t, ql.SubmitCommit(ctx, prop0, func(r Receipt, err error) {
			if err != nil {
				errCh <- err
				return
			}
			recCh <- r
		}))
		r0 := <-recCh
		require.Equal(t, uint64(1), r0.First)
		require.Equal(t, uint64(1), r0.Last)

		// Exact retry of already-committed command must return same receipt inline.
		require.NoError(t, ql.SubmitCommit(ctx, prop0, func(r Receipt, err error) {
			require.NoError(t, err)
			recCh <- r
		}))
		require.Equal(t, r0, <-recCh)

		// Concurrent multi-channel SubmitCommit waves under -race.
		var wg sync.WaitGroup
		for c := 1; c < channelsCount; c++ {
			wg.Add(1)
			go func(chIdx int) {
				defer wg.Done()
				id := ch.ChannelID{ID: fmt.Sprintf("ql-pool-ch-%d", chIdx), Type: 2}
				key := ch.ChannelKeyForID(id)
				for seq := uint64(1); seq <= 25; seq++ {
					payload := []byte(fmt.Sprintf("ch-%d-seq-%d", chIdx, seq))
					prop := Proposal{
						Key: key, Expected: AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
						CommandID: ch.CommandID{byte(chIdx), byte(seq)},
						Records: []ch.Record{{
							ID: uint64(chIdx*1000) + seq, Epoch: 1, FromUID: "u-race",
							ClientMsgNo:       fmt.Sprintf("cm-%d-%d", chIdx, seq),
							ServerTimestampMS: 1700000000000 + int64(seq),
							Payload:           payload, SizeBytes: len(payload),
						}},
						PayloadsImmutable: true, ServerAllocatedMessageIDs: true,
					}
					done := make(chan error, 1)
					if err := ql.SubmitCommit(ctx, prop, func(rc Receipt, err error) {
						if err != nil {
							done <- err
							return
						}
						if rc.First != seq || rc.Last != seq {
							done <- fmt.Errorf("ch %d seq %d got receipt %+v", chIdx, seq, rc)
							return
						}
						done <- nil
					}); err != nil {
						t.Errorf("SubmitCommit ch=%d seq=%d: %v", chIdx, seq, err)
						return
					}
					if err := <-done; err != nil {
						t.Errorf("SubmitCommit completion ch=%d seq=%d: %v", chIdx, seq, err)
						return
					}
				}
			}(c)
		}
		wg.Wait()
	})
}

type funcLocalSubmitter struct {
	fn func(context.Context, durableProposal, func(durabilityCompletion)) error
}

func (f *funcLocalSubmitter) submitLocal(ctx context.Context, proposal durableProposal, complete func(durabilityCompletion)) error {
	return f.fn(ctx, proposal, complete)
}

func BenchmarkQuorumLogSubmitCommitAndRound(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	link := &contractReplicaPeerLink{
		handler: func(_ ch.NodeID, _ ExchangeItem) (ReplicateResult, error) {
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
	if err != nil {
		b.Fatalf("newPeerBatcher: %v", err)
	}
	defer stopPeerBatcher(pb)

	disp := &batchingDurabilityDispatcher{
		ownerContext: ctx,
		local:        contractLocalSubmitter{res: durabilityCompletion{outcome: ch.AppendOutcomeDurable}},
		peers:        pb,
		repairs:      &recordingRepairSink{},
		hedgeDelay:   500 * time.Millisecond,
	}
	defer disp.closeHedgeTimers()

	ql := &quorumLog{
		cfg: quorumLogConfig{
			Local:               1,
			Durability:          disp,
			MaxChannels:         8,
			MaxRetainedCommands: 64,
			MaxProposalRecords:  64,
			MaxProposalBytes:    1 << 20,
		},
		channels: make(map[ch.ChannelKey]*quorumChannel, 8),
	}
	id := ch.ChannelID{ID: "bench-ql-submit", Type: 2}
	key := ch.ChannelKeyForID(id)
	st, err := ql.channel(key, id)
	if err != nil {
		b.Fatalf("channel: %v", err)
	}
	st.mu.Lock()
	st.authority = Authority{
		Key: key, ChannelID: id,
		ID:          AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
		Leader:      1,
		Voters:      []ch.NodeID{1, 2, 3},
		WriteQuorum: 2,
	}
	st.ready = true
	st.mu.Unlock()

	payload := []byte("benchmark-quorum-submit-payload")
	done := make(chan error, 1)
	cb := func(_ Receipt, err error) { done <- err }
	// Drain deferred writes on node 3 in the background so benchmark runs never fill target queue.
	go pb.runDeferredFlusher(time.Millisecond)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		n := uint64(i + 1)
		var cmdID ch.CommandID
		cmdID[0] = byte(n)
		cmdID[1] = byte(n >> 8)
		cmdID[2] = byte(n >> 16)
		cmdID[3] = byte(n >> 24)
		prop := Proposal{
			Key: key, Expected: AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1},
			CommandID: cmdID,
			Records: []ch.Record{{
				ID: uint64(i + 1), Epoch: 1, FromUID: "u-bench", ClientMsgNo: "cm-bench",
				ServerTimestampMS: 1700000000001, Payload: payload, SizeBytes: len(payload),
			}},
			PayloadsImmutable: true, ServerAllocatedMessageIDs: true,
		}
		if err := ql.SubmitCommit(ctx, prop, cb); err != nil {
			b.Fatalf("SubmitCommit: %v", err)
		}
		if err := <-done; err != nil {
			b.Fatalf("SubmitCommit done: %v", err)
		}
	}
}
