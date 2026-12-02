package replication

import (
	"context"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	goruntimeregistry "github.com/WuKongIM/WuKongIM/pkg/goroutine"
	"github.com/stretchr/testify/require"
)

type recordingRepairAuthoritySink struct {
	repairs []followerRepair
}

func (s *recordingRepairAuthoritySink) RecordFollowerRepair(r followerRepair) {
	s.repairs = append(s.repairs, r)
}
func (s *recordingRepairAuthoritySink) InstallAuthority(Authority)                  {}
func (s *recordingRepairAuthoritySink) ReleaseAuthority(ch.ChannelKey, AuthorityID) {}

type probeControlDispatcher struct {
	harness     *replicaHarness
	calls       map[ch.NodeID]int
	hangVoters  map[ch.NodeID]bool
	delayVoters map[ch.NodeID]time.Duration
	fetchHang   bool
}

func (d *probeControlDispatcher) submitRecoveryProbe(ctx context.Context, query recoveryProbeQuery, complete func(ProbeResult, error)) error {
	if d.calls == nil {
		d.calls = make(map[ch.NodeID]int)
	}
	d.calls[query.Voter]++
	if d.hangVoters[query.Voter] {
		return nil
	}
	if delay := d.delayVoters[query.Voter]; delay > 0 {
		go func() {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				complete(ProbeResult{}, ctx.Err())
				return
			case <-timer.C:
			}
			if err := d.harness.submitRecoveryProbe(ctx, query, complete); err != nil {
				complete(ProbeResult{}, err)
			}
		}()
		return nil
	}
	return d.harness.submitRecoveryProbe(ctx, query, complete)
}

func (d *probeControlDispatcher) submitRecoveryFetch(ctx context.Context, query recoveryFetchQuery, complete func(FetchResult, error)) error {
	if d.fetchHang {
		return nil
	}
	return d.harness.submitRecoveryFetch(ctx, query, complete)
}

func seedReplicaStoreProposal(t *testing.T, harness *replicaHarness, voter ch.NodeID, key ch.ChannelKey, id ch.ChannelID, auth AuthorityID, prev ReplicaState, msgID uint64, committed uint64) ReplicaState {
	t.Helper()
	rec := ch.Record{
		ID: msgID, Epoch: auth.ChannelEpoch, FromUID: "u", ClientMsgNo: string(key) + string(rune('0'+msgID)),
		Payload: []byte("payload"), SizeBytes: 7, ServerTimestampMS: int64(msgID),
	}
	manifest, entries, ok := ch.SealProposalManifest(ch.ProposalManifest{
		Version:      ch.ProposalVersionForRecords([]ch.Record{rec}),
		ChannelEpoch: auth.ChannelEpoch, LeaderTerm: auth.LeaderTerm, FenceVersion: auth.FenceVersion,
		CommandID: ch.CommandID{byte(msgID), 1}, BaseOffset: prev.LEO, LastOffset: prev.LEO + 1,
		PreviousTerm: prev.TailIdentity.LeaderTerm, PreviousIndex: prev.LEO, PreviousDigest: prev.TailIdentity.Digest,
	}, []ch.Record{rec})
	require.True(t, ok)
	res := harness.stores[voter].Sync(context.Background(), []Mutation{{
		ChannelKey: key, ChannelID: id,
		Manifest: manifest, Records: []ch.Record{rec}, Committed: committed,
		Class: MutationClassFollowerQuorum,
	}})
	require.Len(t, res, 1)
	require.NoError(t, res[0].Err)
	require.True(t, res[0].Outcome.Durable())
	return ReplicaState{LEO: manifest.LastOffset, Committed: committed, Manifest: manifest, TailIdentity: entries[len(entries)-1]}
}

func TestInstallRecordsSupporterDurableAndCommittedProofsBothModes(t *testing.T) {
	for _, promiseMode := range []bool{false, true} {
		name := "barrier"
		if promiseMode {
			name = "promise"
		}
		t.Run(name, func(t *testing.T) {
			harness := newReplicaHarness(t, 1, 2, 3)
			key := ch.ChannelKey("1:install-proofs-" + name)
			id := ch.ChannelID{ID: "install-proofs-" + name, Type: 1}
			oldAuth := AuthorityID{ChannelEpoch: 1, LeaderTerm: 1, FenceVersion: 1}
			for _, v := range []ch.NodeID{1, 2, 3} {
				committed := uint64(1)
				if v == 3 {
					committed = 0
				}
				seedReplicaStoreProposal(t, harness, v, key, id, oldAuth, ReplicaState{}, 1, committed)
			}
			cfg := quorumLogConfig{
				Local: 1, Store: harness.stores[1], Recovery: harness, Durability: harness,
				RecoveryTimeout: time.Second, RecoveryPageBytes: 64 << 10,
				MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
			}
			if promiseMode {
				cfg.PromiseActive = func() bool { return true }
			}
			log, err := newQuorumLog(cfg)
			require.NoError(t, err)
			var _ DurableCommittedProgressReader = log
			var _ RetentionProber = log

			nextAuth := Authority{
				Key: key, ChannelID: id,
				ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1},
				Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
			}
			installed, err := log.Install(context.Background(), nextAuth)
			require.NoError(t, err)

			wantThrough := uint64(1)
			if !promiseMode {
				wantThrough = 2
				require.Equal(t, uint64(2), installed.LEO)
			} else {
				require.Equal(t, uint64(1), installed.LEO)
			}
			authID, durable, ok := log.DurableProgress(key)
			require.True(t, ok)
			require.Equal(t, nextAuth.ID, authID)
			require.GreaterOrEqual(t, durable[1], wantThrough)
			require.GreaterOrEqual(t, durable[2], wantThrough)

			authID2, committed, ok := log.DurableCommittedProgress(key)
			require.True(t, ok)
			require.Equal(t, nextAuth.ID, authID2)
			if !promiseMode {
				// Barrier writes committed=1; voter 1 and voter 2 should have committed >= 1.
				require.GreaterOrEqual(t, committed[1], uint64(1))
				require.GreaterOrEqual(t, committed[2], uint64(1))
			} else {
				require.Equal(t, uint64(1), committed[1])
				require.Equal(t, uint64(1), committed[2])
			}

			// Release must immediately clear both Durable and Committed progress and reject late proofs.
			require.True(t, log.Release(key, nextAuth.ID))
			_, _, ok = log.DurableProgress(key)
			require.False(t, ok)
			_, _, ok = log.DurableCommittedProgress(key)
			require.False(t, ok)
			log.recordDurableProof(key, nextAuth.ID, 3, 5, 5)
			_, _, ok = log.DurableProgress(key)
			require.False(t, ok)
		})
	}
}

func TestRepairOwnerRecordsDurableAndCommittedProofs(t *testing.T) {
	key := ch.ChannelKey("1:repair-proof")
	id := ch.ChannelID{ID: "repair-proof", Type: 1}
	auth1 := Authority{
		Key: key, ChannelID: id,
		ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1},
		Leader: 1, Voters: []ch.NodeID{1, 2}, WriteQuorum: 2,
	}

	router := &runtimeTestRouter{servers: make(map[ch.NodeID]*ExchangeServer)}
	runtimes := make(map[ch.NodeID]*Runtime, 2)
	for _, node := range []ch.NodeID{1, 2} {
		store, err := NewStoreAdapter(StoreAdapterConfig{
			Factory: channelstore.NewMemoryFactory(), MaxBatchItems: MaxExchangeBatchItems, MaxBatchBytes: MaxExchangeBatchBytes,
		})
		require.NoError(t, err)
		rt, err := NewRuntime(RuntimeConfig{
			LocalNode: node, Store: store, Link: runtimeTestLink{from: node, router: router}, Goroutines: goruntimeregistry.New(),
			TrailingFlushInterval: 20 * time.Millisecond, RecoveryTimeout: 2 * time.Second,
		})
		require.NoError(t, err)
		runtimes[node] = rt
		router.register(node, rt.ExchangeServer())
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		for _, rt := range runtimes {
			_ = rt.Close(ctx)
		}
	})

	_, err := runtimes[1].Log().Install(context.Background(), auth1)
	require.NoError(t, err)
	receipt, err := runtimes[1].Log().Commit(context.Background(), Proposal{
		Key: key, Expected: auth1.ID, CommandID: ch.CommandID{11: 1},
		Records: []ch.Record{{ID: 1, Epoch: 1, Payload: []byte("m1"), SizeBytes: 2, ServerTimestampMS: 1}},
	})
	require.NoError(t, err)
	require.Equal(t, uint64(1), receipt.Last)

	// Follower 2 persisted Committed=0 during Commit round; refresh must push Committed=1 and record proof.
	require.NoError(t, runtimes[1].Log().(CommittedReplicaRefresher).RequestCommittedReplicaRefresh(context.Background(), auth1))
	require.Eventually(t, func() bool {
		_, committed, ok := runtimes[1].log.DurableCommittedProgress(key)
		return ok && committed[2] >= 1
	}, 2*time.Second, 10*time.Millisecond)

	// Old authority proofs must be ignored after authority advance.
	auth2 := auth1
	auth2.ID.LeaderTerm = 3
	_, err = runtimes[1].Log().Install(context.Background(), auth2)
	require.NoError(t, err)
	runtimes[1].log.recordDurableProof(key, auth1.ID, 2, 99, 99)
	gotAuth, committed, ok := runtimes[1].log.DurableCommittedProgress(key)
	require.True(t, ok)
	require.Equal(t, auth2.ID, gotAuth)
	require.Less(t, committed[2], uint64(99))
}

func TestProbeInstalledISRProgressProofsAndRepairBounds(t *testing.T) {
	key := ch.ChannelKey("1:probe-installed")
	id := ch.ChannelID{ID: "probe-installed", Type: 1}
	auth := Authority{
		Key: key, ChannelID: id,
		ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1},
		Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
	}

	t.Run("zero_rpc_when_satisfied_and_proves_third_voter", func(t *testing.T) {
		harness := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{1, 2, 3} {
			s1 := seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, ReplicaState{}, 1, 1)
			seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, s1, 2, 2)
		}
		ctrl := &probeControlDispatcher{harness: harness}
		sink := &recordingRepairAuthoritySink{}
		log, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: harness.stores[1], Recovery: ctrl, Durability: harness, RepairAuthorities: sink,
			RecoveryTimeout: time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)
		_, err = log.Install(context.Background(), auth)
		require.NoError(t, err)

		// Force progress map to only know voters 1 and 2 (simulating early-quorum Install).
		state := log.existingChannel(key)
		state.progress.reset(auth.ID)
		state.progress.record(auth.ID, 1, 2, 2)
		state.progress.record(auth.ID, 2, 2, 2)
		ctrl.calls = make(map[ch.NodeID]int)

		res, err := log.ProbeInstalledISRProgress(context.Background(), auth, 2, true, true)
		require.NoError(t, err)
		require.Equal(t, uint64(2), res.MinISRMatchOffset)
		require.Equal(t, uint64(2), res.MinISRCommittedOffset)
		require.Empty(t, sink.repairs)
		// Only voter 3 should have been probed!
		require.Equal(t, 0, ctrl.calls[1])
		require.Equal(t, 0, ctrl.calls[2])
		require.Equal(t, 1, ctrl.calls[3])

		// Second call with satisfied proofs must do 0 RPCs.
		res2, err := log.ProbeInstalledISRProgress(context.Background(), auth, 2, true, true)
		require.NoError(t, err)
		require.Equal(t, uint64(2), res2.MinISRCommittedOffset)
		require.Equal(t, 1, ctrl.calls[3])
	})

	t.Run("committed_lag_aligned_lag_and_divergent_lag", func(t *testing.T) {
		harness := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{1, 2} {
			s1 := seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, ReplicaState{}, 1, 1)
			s2 := seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, s1, 2, 2)
			seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, s2, 3, 3)
		}
		// Case A: voter 3 has durable 3, committed 2 (missing committed on tail proposal 3).
		s1 := seedReplicaStoreProposal(t, harness, 3, key, id, auth.ID, ReplicaState{}, 1, 1)
		s2 := seedReplicaStoreProposal(t, harness, 3, key, id, auth.ID, s1, 2, 2)
		seedReplicaStoreProposal(t, harness, 3, key, id, auth.ID, s2, 3, 2)

		ctrl := &probeControlDispatcher{harness: harness}
		sink := &recordingRepairAuthoritySink{}
		log, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: harness.stores[1], Recovery: ctrl, Durability: harness, RepairAuthorities: sink,
			RecoveryTimeout: time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)
		_, err = log.Install(context.Background(), auth)
		require.NoError(t, err)

		res, err := log.ProbeInstalledISRProgress(context.Background(), auth, 3, true, true)
		require.NoError(t, err)
		require.Equal(t, uint64(3), res.MinISRMatchOffset)
		require.Equal(t, uint64(2), res.MinISRCommittedOffset)
		require.True(t, res.NeedsFollowerCommitRefresh)
		require.Len(t, sink.repairs, 1)
		require.Equal(t, uint64(3), sink.repairs[0].needFrom) // BaseOffset(2)+1 = 3

		// Case B: divergent voter 3 at LEO=1 with wrong Term -> must NOT schedule append-only repair.
		h2 := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{1, 2} {
			sv := seedReplicaStoreProposal(t, h2, v, key, id, auth.ID, ReplicaState{}, 1, 1)
			seedReplicaStoreProposal(t, h2, v, key, id, auth.ID, sv, 2, 2)
		}
		// Forked term on voter 3 at seq=1.
		seedReplicaStoreProposal(t, h2, 3, key, id, AuthorityID{ChannelEpoch: 1, LeaderTerm: 99, FenceVersion: 1}, ReplicaState{}, 1, 0)
		sink2 := &recordingRepairAuthoritySink{}
		log2, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: h2.stores[1], Recovery: h2, Durability: h2, RepairAuthorities: sink2,
			RecoveryTimeout: time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)
		_, err = log2.Install(context.Background(), auth)
		require.NoError(t, err)
		resDiv, err := log2.ProbeInstalledISRProgress(context.Background(), auth, 2, true, true)
		require.NoError(t, err)
		require.Equal(t, uint64(0), resDiv.MinISRMatchOffset)
		require.True(t, resDiv.NeedsFollowerRepair)
		require.Empty(t, sink2.repairs)

		// Case C: voter 3 has LEO == 0 -> scheduleAlignedRetentionRepair uses needFrom = 1.
		hZero := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{1, 2} {
			sv := seedReplicaStoreProposal(t, hZero, v, key, id, auth.ID, ReplicaState{}, 1, 1)
			seedReplicaStoreProposal(t, hZero, v, key, id, auth.ID, sv, 2, 2)
		}
		sinkZero := &recordingRepairAuthoritySink{}
		logZero, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: hZero.stores[1], Recovery: hZero, Durability: hZero, RepairAuthorities: sinkZero,
			RecoveryTimeout: time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)
		_, err = logZero.Install(context.Background(), auth)
		require.NoError(t, err)
		resZero, err := logZero.ProbeInstalledISRProgress(context.Background(), auth, 2, true, true)
		require.NoError(t, err)
		require.True(t, resZero.NeedsFollowerRepair)
		require.Len(t, sinkZero.repairs, 1)
		require.Equal(t, uint64(1), sinkZero.repairs[0].needFrom)

		// Case D: aligned multi-entry lag (0 < LEO < frontier.Manifest.BaseOffset) -> needFrom = LEO + 1.
		hMulti := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{1, 2} {
			s1 := seedReplicaStoreProposal(t, hMulti, v, key, id, auth.ID, ReplicaState{}, 1, 1)
			s2 := seedReplicaStoreProposal(t, hMulti, v, key, id, auth.ID, s1, 2, 2)
			seedReplicaStoreProposal(t, hMulti, v, key, id, auth.ID, s2, 3, 3)
		}
		seedReplicaStoreProposal(t, hMulti, 3, key, id, auth.ID, ReplicaState{}, 1, 1) // LEO=1 < BaseOffset=2
		sinkMulti := &recordingRepairAuthoritySink{}
		logMulti, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: hMulti.stores[1], Recovery: hMulti, Durability: hMulti, RepairAuthorities: sinkMulti,
			RecoveryTimeout: time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)
		_, err = logMulti.Install(context.Background(), auth)
		require.NoError(t, err)
		resMulti, err := logMulti.ProbeInstalledISRProgress(context.Background(), auth, 3, true, true)
		require.NoError(t, err)
		require.True(t, resMulti.NeedsFollowerRepair)
		require.Len(t, sinkMulti.repairs, 1)
		require.Equal(t, uint64(2), sinkMulti.repairs[0].needFrom) // LEO(1) + 1

		// Case E: aligned at frontier.Manifest.BaseOffset -> needFrom = BaseOffset + 1.
		hBase := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{1, 2} {
			s1 := seedReplicaStoreProposal(t, hBase, v, key, id, auth.ID, ReplicaState{}, 1, 1)
			seedReplicaStoreProposal(t, hBase, v, key, id, auth.ID, s1, 2, 2)
		}
		seedReplicaStoreProposal(t, hBase, 3, key, id, auth.ID, ReplicaState{}, 1, 1) // LEO=1 == BaseOffset
		sinkBase := &recordingRepairAuthoritySink{}
		logBase, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: hBase.stores[1], Recovery: hBase, Durability: hBase, RepairAuthorities: sinkBase,
			RecoveryTimeout: time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)
		_, err = logBase.Install(context.Background(), auth)
		require.NoError(t, err)
		resBase, err := logBase.ProbeInstalledISRProgress(context.Background(), auth, 2, true, true)
		require.NoError(t, err)
		require.True(t, resBase.NeedsFollowerRepair)
		require.Len(t, sinkBase.repairs, 1)
		require.Equal(t, uint64(2), sinkBase.repairs[0].needFrom) // BaseOffset(1) + 1

		// Case F: longer tail on follower (LEO > LastOffset) -> must NOT schedule repair.
		hLong2 := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{1, 2} {
			seedReplicaStoreProposal(t, hLong2, v, key, id, auth.ID, ReplicaState{}, 1, 1)
		}
		s3Diverged := seedReplicaStoreProposal(t, hLong2, 3, key, id, AuthorityID{ChannelEpoch: 1, LeaderTerm: 99, FenceVersion: 1}, ReplicaState{}, 1, 0)
		seedReplicaStoreProposal(t, hLong2, 3, key, id, AuthorityID{ChannelEpoch: 1, LeaderTerm: 99, FenceVersion: 1}, s3Diverged, 2, 0)
		ctrlLong2 := &probeControlDispatcher{harness: hLong2, hangVoters: map[ch.NodeID]bool{3: true}}
		sinkLong2 := &recordingRepairAuthoritySink{}
		logLong2, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: hLong2.stores[1], Recovery: ctrlLong2, Durability: hLong2, RepairAuthorities: sinkLong2,
			RecoveryTimeout: time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)
		_, err = logLong2.Install(context.Background(), auth)
		require.NoError(t, err)
		ctrlLong2.hangVoters[3] = false
		resLong2, err := logLong2.ProbeInstalledISRProgress(context.Background(), auth, 1, true, true)
		require.NoError(t, err)
		require.True(t, resLong2.NeedsFollowerRepair)
		require.Empty(t, sinkLong2.repairs)
	})

	t.Run("stale_not_ready_quorum_gated_and_tail_grace", func(t *testing.T) {
		harness := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{1, 2, 3} {
			seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, ReplicaState{}, 1, 1)
		}
		ctrl := &probeControlDispatcher{harness: harness}
		log, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: harness.stores[1], Recovery: ctrl, Durability: harness,
			RecoveryTimeout: 500 * time.Millisecond, RetentionTailVoterGrace: 25 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)
		_, err = log.ProbeInstalledISRProgress(context.Background(), auth, 1, false, false)
		require.ErrorIs(t, err, ch.ErrNotReady)

		_, err = log.Install(context.Background(), auth)
		require.NoError(t, err)

		stale := auth
		stale.ID.LeaderTerm++
		_, err = log.ProbeInstalledISRProgress(context.Background(), stale, 1, false, false)
		require.ErrorIs(t, err, ch.ErrStaleMeta)

		// Quorum-gated grace: state.progress has only voter 1; missing=[2,3].
		// Voter 2 replies after 60ms (> 25ms grace) and voter 3 hangs: grace must NOT start until voter 2 reaches WriteQuorum=2.
		state := log.existingChannel(key)
		state.progress.reset(auth.ID)
		state.progress.record(auth.ID, 1, 1, 1)
		ctrl.delayVoters = map[ch.NodeID]time.Duration{2: 60 * time.Millisecond}
		ctrl.hangVoters = map[ch.NodeID]bool{3: true}
		start := time.Now()
		res, err := log.ProbeInstalledISRProgress(context.Background(), auth, 1, true, false)
		elapsed := time.Since(start)
		require.NoError(t, err)
		require.GreaterOrEqual(t, elapsed, 75*time.Millisecond) // waited for voter 2 (60ms) + 25ms tail grace for voter 3
		require.Less(t, elapsed, 450*time.Millisecond)
		require.True(t, res.HasUnreachableVoter)
		require.Equal(t, uint64(0), res.MinISRMatchOffset)
		require.True(t, res.NeedsFollowerRepair)
		_, durableMap, ok := log.DurableProgress(key)
		require.True(t, ok)
		require.Equal(t, uint64(1), durableMap[2])
		_, committedMap, ok := log.DurableCommittedProgress(key)
		require.True(t, ok)
		require.Equal(t, uint64(1), committedMap[2])
	})
}

func TestProbeColdRetentionProgressScenarios(t *testing.T) {
	key := ch.ChannelKey("1:cold-probe")
	id := ch.ChannelID{ID: "cold-probe", Type: 1}
	auth := Authority{
		Key: key, ChannelID: id,
		ID:     AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1},
		Leader: 1, Voters: []ch.NodeID{1, 2, 3}, WriteQuorum: 2,
	}

	t.Run("one_rtt_consistent_and_zero_residency", func(t *testing.T) {
		harness := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{1, 2, 3} {
			s1 := seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, ReplicaState{}, 1, 1)
			seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, s1, 2, 2)
		}
		ctrl := &probeControlDispatcher{harness: harness}
		log, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: harness.stores[1], Recovery: ctrl, Durability: harness,
			RecoveryTimeout: time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)

		res, err := log.ProbeColdRetentionProgress(context.Background(), auth, 2)
		require.NoError(t, err)
		require.Equal(t, uint64(2), res.HW)
		require.Equal(t, uint64(2), res.LocalLEO)
		require.Equal(t, uint64(2), res.LocalCheckpointHW)
		require.Equal(t, uint64(2), res.MinISRMatchOffset)
		require.Equal(t, uint64(2), res.MinISRCommittedOffset)
		require.False(t, res.NeedsRecovery)
		require.False(t, res.NeedsFollowerRepair)
		require.False(t, res.NeedsFollowerCommitRefresh)
		// 1 RTT: each remote voter probed once, local 0 remote probes!
		require.Equal(t, 0, ctrl.calls[1])
		require.Equal(t, 1, ctrl.calls[2])
		require.Equal(t, 1, ctrl.calls[3])
		require.Empty(t, log.channels)
	})

	t.Run("lagging_follower_verified_in_one_rtt", func(t *testing.T) {
		harness := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{1, 2} {
			s1 := seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, ReplicaState{}, 1, 1)
			seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, s1, 2, 2)
		}
		seedReplicaStoreProposal(t, harness, 3, key, id, auth.ID, ReplicaState{}, 1, 0)
		ctrl := &probeControlDispatcher{harness: harness}
		log, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: harness.stores[1], Recovery: ctrl, Durability: harness,
			RecoveryTimeout: time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)

		res, err := log.ProbeColdRetentionProgress(context.Background(), auth, 2)
		require.NoError(t, err)
		require.Equal(t, uint64(2), res.HW)
		require.Equal(t, uint64(1), res.MinISRMatchOffset)
		require.Equal(t, uint64(0), res.MinISRCommittedOffset)
		require.True(t, res.NeedsFollowerRepair)
		require.Equal(t, 1, ctrl.calls[2])
		require.Equal(t, 1, ctrl.calls[3])
	})

	t.Run("lagging_local_triggers_round2_and_detects_missing_commit", func(t *testing.T) {
		harness := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{2, 3} {
			s1 := seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, ReplicaState{}, 1, 1)
			seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, s1, 2, 1)
		}
		seedReplicaStoreProposal(t, harness, 1, key, id, auth.ID, ReplicaState{}, 1, 1)
		ctrl := &probeControlDispatcher{harness: harness}
		log, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: harness.stores[1], Recovery: ctrl, Durability: harness,
			RecoveryTimeout: time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)

		res, err := log.ProbeColdRetentionProgress(context.Background(), auth, 2)
		require.NoError(t, err)
		require.Equal(t, uint64(2), res.HW)
		require.Equal(t, uint64(1), res.LocalLEO)
		require.Equal(t, uint64(1), res.MinISRMatchOffset)
		require.Equal(t, uint64(1), res.MinISRCommittedOffset)
		require.False(t, res.NeedsRecovery)
	})

	t.Run("divergent_uncommitted_tail_sets_needs_recovery", func(t *testing.T) {
		harness := newReplicaHarness(t, 1, 2, 3)
		for _, v := range []ch.NodeID{1, 2, 3} {
			seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, ReplicaState{}, 1, 1)
		}
		// At seq=2 all 3 have different LeaderTerm -> quorumLEO=2 with no quorum-identical EntryIdentity.
		seedReplicaStoreProposal(t, harness, 1, key, id, AuthorityID{ChannelEpoch: 1, LeaderTerm: 2, FenceVersion: 1},
			ReplicaState{LEO: 1, Committed: 1, TailIdentity: ch.EntryIdentity{Index: 1, LeaderTerm: 2, Digest: seedDigestForTest(t, harness, 1, key, id, 1)}}, 2, 1)
		seedReplicaStoreProposal(t, harness, 2, key, id, AuthorityID{ChannelEpoch: 1, LeaderTerm: 3, FenceVersion: 1},
			ReplicaState{LEO: 1, Committed: 1, TailIdentity: ch.EntryIdentity{Index: 1, LeaderTerm: 2, Digest: seedDigestForTest(t, harness, 2, key, id, 1)}}, 2, 1)

		log, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: harness.stores[1], Recovery: harness, Durability: harness,
			RecoveryTimeout: time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)
		res, err := log.ProbeColdRetentionProgress(context.Background(), auth, 2)
		require.NoError(t, err)
		require.True(t, res.NeedsRecovery)
	})

	t.Run("offline_hung_and_empty", func(t *testing.T) {
		harness := newReplicaHarness(t, 1, 2, 3)
		log, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: harness.stores[1], Recovery: harness, Durability: harness,
			RecoveryTimeout: 5 * time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)

		// Empty channel.
		resEmpty, err := log.ProbeColdRetentionProgress(context.Background(), auth, 1)
		require.NoError(t, err)
		require.Equal(t, uint64(0), resEmpty.HW)

		// Non-empty channel with voter 3 silently hanging, then voter 2 down (< quorum).
		for _, v := range []ch.NodeID{1, 2, 3} {
			seedReplicaStoreProposal(t, harness, v, key, id, auth.ID, ReplicaState{}, 1, 1)
		}
		ctrl := &probeControlDispatcher{harness: harness, hangVoters: map[ch.NodeID]bool{3: true}}
		log2, err := newQuorumLog(quorumLogConfig{
			Local: 1, Store: harness.stores[1], Recovery: ctrl, Durability: harness,
			RecoveryTimeout: 5 * time.Second, RetentionTailVoterGrace: 30 * time.Millisecond, RecoveryPageBytes: 64 << 10,
			MaxChannels: 8, MaxVoters: 3, MaxProposalRecords: 256, MaxProposalBytes: 64 << 10, MaxRetainedCommands: 16,
		})
		require.NoError(t, err)
		start := time.Now()
		resHung, err := log2.ProbeColdRetentionProgress(context.Background(), auth, 1)
		require.NoError(t, err)
		require.Less(t, time.Since(start), 500*time.Millisecond)
		require.Equal(t, uint64(1), resHung.HW)
		require.Equal(t, uint64(0), resHung.MinISRMatchOffset)
		require.True(t, resHung.NeedsFollowerRepair)
		require.True(t, resHung.HasUnreachableVoter)

		harness.probeDown = map[ch.NodeID]bool{2: true}
		_, err = log2.ProbeColdRetentionProgress(context.Background(), auth, 1)
		require.ErrorIs(t, err, ch.ErrNotReady)
	})
}

func seedDigestForTest(t *testing.T, harness *replicaHarness, voter ch.NodeID, key ch.ChannelKey, id ch.ChannelID, index uint64) ch.EntryDigest {
	t.Helper()
	loaded, err := harness.stores[voter].Load(context.Background(), LoadBatch{Items: []LoadRequest{{
		ChannelKey: key, ChannelID: id, ProbeIndexes: []uint64{index},
	}}})
	require.NoError(t, err)
	require.Len(t, loaded.Items, 1)
	require.Len(t, loaded.Items[0].Entries, 1)
	return loaded.Items[0].Entries[0].Identity.Digest
}
