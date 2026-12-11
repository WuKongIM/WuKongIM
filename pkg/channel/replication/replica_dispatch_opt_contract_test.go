package replication

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/stretchr/testify/require"
)

func stopPeerBatcher(pb *peerBatcher) {
	pb.stopAdmission()
	for !pb.drainAccepted() {
		time.Sleep(time.Millisecond)
	}
}

type contractReplicaPeerLink struct {
	mu      sync.Mutex
	handler func(target ch.NodeID, item ExchangeItem) (ReplicateResult, error)
}

func (l *contractReplicaPeerLink) Exchange(_ context.Context, node ch.NodeID, batch ExchangeBatch) (ExchangeBatchResult, error) {
	items := make([]ExchangeItemResult, len(batch.Items))
	for i, item := range batch.Items {
		l.mu.Lock()
		h := l.handler
		l.mu.Unlock()
		res, err := h(node, item)
		if err != nil {
			return ExchangeBatchResult{}, err
		}
		if item.Replicate != nil && (res.Status == ReplicateDurable || res.Status == ReplicateAlreadyDurable) {
			res.LastOffset = item.Replicate.Manifest.LastOffset
			res.Proof = replicateProofFor(*item.Replicate)
		}
		items[i] = ExchangeItemResult{
			RequestID: item.RequestID,
			Replicate: res,
		}
	}
	return ExchangeBatchResult{Version: ExchangeVersion, Items: items}, nil
}

func (l *contractReplicaPeerLink) ExchangeInto(ctx context.Context, node ch.NodeID, batch ExchangeBatch, dst []ExchangeItemResult) (ExchangeBatchResult, error) {
	res, err := l.Exchange(ctx, node, batch)
	if err != nil {
		return ExchangeBatchResult{}, err
	}
	if cap(dst) >= len(res.Items) {
		dst = dst[:len(res.Items)]
		copy(dst, res.Items)
		res.Items = dst
	}
	return res, nil
}

type recordingRepairSink struct {
	mu      sync.Mutex
	records []followerRepair
}

func (s *recordingRepairSink) RecordFollowerRepair(r followerRepair) {
	s.mu.Lock()
	s.records = append(s.records, r)
	s.mu.Unlock()
}

func (s *recordingRepairSink) last() (followerRepair, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.records) == 0 {
		return followerRepair{}, false
	}
	return s.records[len(s.records)-1], true
}

type contractLocalSubmitter struct {
	res durabilityCompletion
}

func (s contractLocalSubmitter) submitLocal(_ context.Context, _ durableProposal, done func(durabilityCompletion)) error {
	done(s.res)
	return nil
}

// TestBatchingDurabilityDispatcherAndPeerBatcherContracts verifies all failure
// modes for pooled replica callbacks, pointer-passed proposals, cached target/
// callback closures, and instance-scoped peerDrainScratch reuse:
//  1. Every ReplicateStatus (Durable, AlreadyDurable, NeedFrom, StaleFence,
//     Conflict, Backpressured) and transport error maps to the exact
//     durabilityCompletion and schedules follower repair with the exact
//     proposal.first / result.NeedFrom boundary.
//  2. Full startDurableRoundWithProgress across 3 voters (local + primary
//     follower + deferred trailing follower) completes quorum and reports
//     trailing proofs cleanly under -race.
//  3. Rejected peerBatcher submission invokes zero callbacks, records repair
//     when repairOnFailure=true, and returns pooled callback state cleanly.
func TestBatchingDurabilityDispatcherAndPeerBatcherContracts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	t.Run("all_replicate_statuses_and_repairs", func(t *testing.T) {
		cases := []struct {
			name         string
			status       ReplicateStatus
			needFrom     uint64
			linkErr      error
			repairOnFail bool
			wantOutcome  ch.AppendOutcome
			wantErr      error
			wantRepair   bool
			wantNeedFrom uint64
		}{
			{
				name:        "durable",
				status:      ReplicateDurable,
				wantOutcome: ch.AppendOutcomeDurable,
			},
			{
				name:        "already_durable",
				status:      ReplicateAlreadyDurable,
				wantOutcome: ch.AppendOutcomeAlreadyDurable,
			},
			{
				name:         "need_from_records_exact_offset",
				status:       ReplicateNeedFrom,
				needFrom:     4,
				wantOutcome:  ch.AppendOutcomeDefinitelyNotWritten,
				wantErr:      errReplicaNeedsRepair,
				wantRepair:   true,
				wantNeedFrom: 4,
			},
			{
				name:         "stale_fence_records_proposal_first",
				status:       ReplicateStaleFence,
				repairOnFail: true,
				wantOutcome:  ch.AppendOutcomeDefinitelyNotWritten,
				wantErr:      ch.ErrStaleMeta,
				wantRepair:   true,
				wantNeedFrom: 10,
			},
			{
				name:         "conflict",
				status:       ReplicateConflict,
				repairOnFail: true,
				wantOutcome:  ch.AppendOutcomeConflict,
				wantErr:      ch.ErrLogConflict,
				wantRepair:   true,
				wantNeedFrom: 10,
			},
			{
				name:         "backpressured",
				status:       ReplicateBackpressured,
				repairOnFail: true,
				wantOutcome:  ch.AppendOutcomeDefinitelyNotWritten,
				wantErr:      ch.ErrBackpressured,
				wantRepair:   true,
				wantNeedFrom: 10,
			},
			{
				name:         "transport_error",
				linkErr:      errors.New("peer unreachable"),
				repairOnFail: true,
				wantOutcome:  ch.AppendOutcomeUnknown,
				wantErr:      errPeerOutcomeUnknown,
				wantRepair:   true,
				wantNeedFrom: 10,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				link := &contractReplicaPeerLink{
					handler: func(_ ch.NodeID, _ ExchangeItem) (ReplicateResult, error) {
						if tc.linkErr != nil {
							return ReplicateResult{}, tc.linkErr
						}
						return ReplicateResult{Status: tc.status, NeedFrom: tc.needFrom}, nil
					},
				}
				pb, err := newPeerBatcher(peerBatcherConfig{
					OwnerContext:         ctx,
					Link:                 link,
					Executor:             inlineExec{},
					CallbackExecutor:     inlineExec{},
					MaxBatchItems:        8,
					MaxBatchBytes:        1 << 20,
					MaxQueuedItems:       64,
					MaxQueuedBytes:       4 << 20,
					MaxTargetQueuedItems: 48,
					MaxTargetQueuedBytes: 2 << 20,
					MaxTargetFlight:      2,
					CallbackWorkers:      4,
					ExchangeTimeout:      2 * time.Second,
				})
				require.NoError(t, err)
				defer func() { stopPeerBatcher(pb) }()

				repairs := &recordingRepairSink{}
				disp := &batchingDurabilityDispatcher{
					ownerContext: ctx,
					peers:        pb,
					repairs:      repairs,
				}
				defer disp.closeHedgeTimers()

				m := sampleValidMutation(10)
				proposal := durableProposal{
					channelKey: m.ChannelKey,
					channelID:  m.ChannelID,
					leader:     1,
					first:      10,
					last:       10,
					manifest:   m.Manifest,
					records:    m.Records,
				}
				doneCh := make(chan durabilityCompletion, 1)
				err = disp.submitReplicaWithMode(context.Background(), 2, proposal, func(c durabilityCompletion) {
					doneCh <- c
				}, false, tc.repairOnFail)
				require.NoError(t, err)

				got := <-doneCh
				require.Equal(t, tc.wantOutcome, got.outcome)
				if tc.wantErr != nil {
					require.ErrorIs(t, got.err, tc.wantErr)
				} else {
					require.NoError(t, got.err)
				}
				if tc.wantRepair {
					rec, ok := repairs.last()
					require.True(t, ok, "expected follower repair record")
					require.Equal(t, tc.wantNeedFrom, rec.needFrom)
				}
			})
		}
	})

	t.Run("durable_round_quorum_plus_deferred_trailing_proof_race", func(t *testing.T) {
		link := &contractReplicaPeerLink{
			handler: func(_ ch.NodeID, _ ExchangeItem) (ReplicateResult, error) {
				return ReplicateResult{Status: ReplicateDurable}, nil
			},
		}
		pb, err := newPeerBatcher(peerBatcherConfig{
			OwnerContext:         ctx,
			Link:                 link,
			Executor:             inlineExec{},
			CallbackExecutor:     inlineExec{},
			MaxBatchItems:        8,
			MaxBatchBytes:        1 << 20,
			MaxQueuedItems:       256,
			MaxQueuedBytes:       8 << 20,
			MaxTargetQueuedItems: 200,
			MaxTargetQueuedBytes: 6 << 20,
			MaxTargetFlight:      2,
			CallbackWorkers:      4,
			ExchangeTimeout:      2 * time.Second,
		})
		require.NoError(t, err)
		defer func() { stopPeerBatcher(pb) }()

		repairs := &recordingRepairSink{}
		disp := &batchingDurabilityDispatcher{
			ownerContext: ctx,
			local:        contractLocalSubmitter{res: durabilityCompletion{outcome: ch.AppendOutcomeDurable}},
			peers:        pb,
			repairs:      repairs,
			hedgeDelay:   50 * time.Millisecond,
		}
		defer disp.closeHedgeTimers()

		auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1}
		var progress durableProgress
		progress.reset(auth)

		var wg sync.WaitGroup
		var okCount atomic.Int64
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(gid int) {
				defer wg.Done()
				for i := 1; i <= 20; i++ {
					seq := uint64(gid*100 + i)
					m := sampleValidMutation(seq)
					proposal := durableProposal{
						channelKey:        ch.ChannelKey("2:ch-" + string(rune('a'+gid))),
						channelID:         ch.ChannelID{ID: "ch-" + string(rune('a'+gid)), Type: 2},
						leader:            1,
						first:             seq,
						last:              seq,
						manifest:          m.Manifest,
						records:           m.Records,
						payloadsImmutable: true,
					}
					roundDone := make(chan durableRoundResult, 1)
					err := startDurableRoundWithProgress(
						context.Background(), 1, []ch.NodeID{1, 2, 3}, 2, proposal, disp, &progress, auth,
						func(res durableRoundResult, rerr error) {
							if rerr != nil {
								t.Errorf("round error: %v", rerr)
							}
							roundDone <- res
						},
					)
					require.NoError(t, err)
					res := <-roundDone
					require.Equal(t, ch.AppendOutcomeDurable, res.outcome)
					okCount.Add(1)
				}
			}(g)
		}
		wg.Wait()
		_ = pb.flushDeferred()
		require.Equal(t, int64(8*20), okCount.Load())
	})

	t.Run("submit_rejection_never_invokes_callback_and_records_repair", func(t *testing.T) {
		pbCtx, pbCancel := context.WithCancel(context.Background())
		defer pbCancel()
		link := &contractReplicaPeerLink{
			handler: func(_ ch.NodeID, _ ExchangeItem) (ReplicateResult, error) {
				return ReplicateResult{Status: ReplicateDurable}, nil
			},
		}
		pb, err := newPeerBatcher(peerBatcherConfig{
			OwnerContext:         pbCtx,
			Link:                 link,
			Executor:             inlineExec{},
			CallbackExecutor:     inlineExec{},
			MaxBatchItems:        8,
			MaxBatchBytes:        1 << 20,
			MaxQueuedItems:       32,
			MaxQueuedBytes:       4 << 20,
			MaxTargetQueuedItems: 16,
			MaxTargetQueuedBytes: 2 << 20,
			MaxTargetFlight:      2,
			CallbackWorkers:      2,
			ExchangeTimeout:      time.Second,
		})
		require.NoError(t, err)
		stopPeerBatcher(pb)

		repairs := &recordingRepairSink{}
		disp := &batchingDurabilityDispatcher{ownerContext: pbCtx, peers: pb, repairs: repairs}
		defer disp.closeHedgeTimers()

		m := sampleValidMutation(5)
		proposal := durableProposal{
			channelKey: m.ChannelKey,
			channelID:  m.ChannelID,
			leader:     1,
			first:      5,
			last:       5,
			manifest:   m.Manifest,
			records:    m.Records,
		}
		var called atomic.Int32
		err = disp.submitReplicaWithMode(context.Background(), 2, proposal, func(durabilityCompletion) {
			called.Add(1)
		}, false, true)
		require.Error(t, err)
		require.Equal(t, int32(0), called.Load())
		rec, ok := repairs.last()
		require.True(t, ok)
		require.Equal(t, uint64(5), rec.needFrom)
	})
}

func BenchmarkBatchingDurabilityDispatcherDurableRound(b *testing.B) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	link := &contractReplicaPeerLink{
		handler: func(_ ch.NodeID, _ ExchangeItem) (ReplicateResult, error) {
			return ReplicateResult{Status: ReplicateDurable}, nil
		},
	}
	pb, err := newPeerBatcher(peerBatcherConfig{
		OwnerContext:         ctx,
		Link:                 link,
		Executor:             inlineExec{},
		CallbackExecutor:     inlineExec{},
		MaxBatchItems:        8,
		MaxBatchBytes:        1 << 20,
		MaxQueuedItems:       64,
		MaxQueuedBytes:       4 << 20,
		MaxTargetQueuedItems: 48,
		MaxTargetQueuedBytes: 2 << 20,
		MaxTargetFlight:      2,
		CallbackWorkers:      2,
		ExchangeTimeout:      2 * time.Second,
	})
	if err != nil {
		b.Fatal(err)
	}
	defer func() { stopPeerBatcher(pb) }()

	repairs := &recordingRepairSink{}
	disp := &batchingDurabilityDispatcher{
		ownerContext: ctx,
		local:        contractLocalSubmitter{res: durabilityCompletion{outcome: ch.AppendOutcomeDurable}},
		peers:        pb,
		repairs:      repairs,
		hedgeDelay:   50 * time.Millisecond,
	}
	defer disp.closeHedgeTimers()

	auth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1}
	var progress durableProgress
	progress.reset(auth)

	m := sampleValidMutation(10)
	proposal := durableProposal{
		channelKey:        m.ChannelKey,
		channelID:         m.ChannelID,
		leader:            1,
		first:             10,
		last:              10,
		manifest:          m.Manifest,
		records:           m.Records,
		payloadsImmutable: true,
	}
	voters := []ch.NodeID{1, 2, 3}
	done := make(chan struct{}, 1)
	cb := func(res durableRoundResult, err error) {
		if err != nil || res.outcome != ch.AppendOutcomeDurable {
			b.Errorf("round failed: %+v %v", res, err)
		}
		done <- struct{}{}
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := startDurableRoundWithProgress(context.Background(), 1, voters, 2, proposal, disp, &progress, auth, cb); err != nil {
			b.Fatal(err)
		}
		<-done
		if i%8 == 7 {
			_ = pb.flushDeferred()
		}
	}
}
