package reactor

import (
	"context"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/machine"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	"github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/WuKongIM/WuKongIM/pkg/channel/worker"
	"github.com/stretchr/testify/require"
)

// Under durable quorum the reactor never sees follower ACKs, so ISR safety
// must come from the quorum log's per-voter proofs. Failure cases:
//   - an unproven ISR member reported as covered (data could be trimmed early);
//   - proofs from another authority trusted;
//   - legacy ACK progress ignored when it is ahead.
func TestMinISRMatchUsesQuorumDurableProofs(t *testing.T) {
	state := &machine.ChannelState{LocalNode: 1, LEO: 10, HW: 10, CheckpointHW: 10, Role: ch.RoleLeader,
		ISR: []ch.NodeID{1, 2, 3}, Progress: map[ch.NodeID]machine.ReplicaProgress{1: {Match: 10}}}
	require.Zero(t, minISRMatchOffset(state, nil), "no proofs: followers are unknown")
	require.Zero(t, minISRMatchOffset(state, map[ch.NodeID]uint64{2: 8}), "voter 3 is still unproven")
	require.Equal(t, uint64(5), minISRMatchOffset(state, map[ch.NodeID]uint64{2: 8, 3: 5}))
	state.Progress[3] = machine.ReplicaProgress{Match: 7}
	require.Equal(t, uint64(7), minISRMatchOffset(state, map[ch.NodeID]uint64{2: 8, 3: 5}), "the higher of ACK and proof wins")

	allowed, reason := retentionTrimDecision(state, 6, map[ch.NodeID]uint64{2: 8, 3: 5}, nil, false)
	require.True(t, allowed, reason)
	allowed, reason = retentionTrimDecision(state, 8, map[ch.NodeID]uint64{2: 8}, nil, false)
	require.False(t, allowed)
	require.Equal(t, ch.RetentionBlockedMinISRLag, reason)
}

func TestQuorumDurableMatchesRequiresInstalledAuthority(t *testing.T) {
	installed := replication.AuthorityID{ChannelEpoch: 1, LeaderTerm: 4, FenceVersion: 2}
	reader := &fakeDurableProgress{authority: installed, through: map[ch.NodeID]uint64{2: 9, 3: 9}, ok: true}
	r := &Reactor{cfg: ReactorConfig{LocalNode: 1, QuorumLog: reader}}
	rc := &runtimeChannel{state: &machine.ChannelState{Key: "1:q"}}

	require.Nil(t, r.quorumDurableMatches(rc), "an uninstalled runtime must not borrow proofs")
	rc.quorumAuthority = replication.Authority{ID: installed}
	require.Equal(t, map[ch.NodeID]uint64{2: 9, 3: 9}, r.quorumDurableMatches(rc))
	rc.quorumAuthority = replication.Authority{ID: replication.AuthorityID{ChannelEpoch: 1, LeaderTerm: 5, FenceVersion: 2}}
	require.Nil(t, r.quorumDurableMatches(rc), "proofs from another authority are not evidence")

	r.cfg.QuorumLog = nil
	require.Nil(t, r.quorumDurableMatches(rc), "legacy replication has no proof source")
}

// Fail-closed retention trim tests:
//  1. Advancing req.ThroughSeq updates state.RetentionThroughSeq BEFORE trim decision;
//     an unproven remote ISR voter must NOT inherit state.RetentionThroughSeq and bypass ISR checks.
//  2. A multi-replica durable-quorum leader must allow logical RetentionView when Durable >= throughSeq,
//     but block physical deletion (RetentionBlockedMinISRLag) until Committed >= throughSeq for all ISR voters.
func TestHandleApplyRetentionBoundaryFailClosedForUnprovenAndUncommittedISR(t *testing.T) {
	factory := store.NewMemoryFactory()
	meta := testMeta("retention-quorum-dual-guard", 1, 1)
	meta.RouteGeneration = 1
	meta.Replicas = []ch.NodeID{1, 2, 3}
	meta.ISR = []ch.NodeID{1, 2, 3}
	meta.MinISR = 2
	seedRetentionRecords(t, factory, meta, 5, 5)

	installed := replication.AuthorityID{ChannelEpoch: meta.Epoch, LeaderTerm: meta.LeaderEpoch, FenceVersion: 1}
	reader := &fakeDurableProgress{
		authority: installed,
		through:   map[ch.NodeID]uint64{1: 5, 2: 5}, // voter 3 unproven!
		committed: map[ch.NodeID]uint64{1: 5, 2: 5},
		ok:        true,
	}
	sink := captureCompletionSink{results: make(chan worker.Result, 8)}
	pools, err := worker.NewPools(worker.PoolsConfig{
		StoreAppend: worker.PoolConfig{Name: "append", Workers: 1, QueueSize: 8},
		StoreRead:   worker.PoolConfig{Name: "read", Workers: 1, QueueSize: 8},
		StoreApply:  worker.PoolConfig{Name: "apply", Workers: 1, QueueSize: 8},
		RPC:         worker.PoolConfig{Name: "rpc", Workers: 1, QueueSize: 8},
	}, worker.Deps{LocalNode: 1, Stores: factory, QuorumLog: reader}, sink)
	require.NoError(t, err)
	defer pools.Close()

	r := NewReactor(ReactorConfig{ID: 0, LocalNode: 1, Store: factory, Pools: pools, MailboxSize: 16, QuorumLog: reader})
	initFuture := NewFuture()
	r.handleApplyMeta(Event{Kind: EventApplyMeta, Key: meta.Key, Meta: meta, Future: initFuture})
	r.handleQuorumInstallResult(sink.awaitResultKind(t, worker.TaskQuorumInstall))
	require.NoError(t, awaitFutureResult(t, initFuture).Err)
	r.channels[meta.Key].state.LEO = 5
	r.channels[meta.Key].state.HW = 5
	r.channels[meta.Key].state.CheckpointHW = 5

	// Case 1: voter 3 unproven -> handleApplyRetentionBoundary must block physical trim despite updating RetentionThroughSeq.
	f1 := NewFuture()
	r.handleApplyRetentionBoundary(Event{
		Kind:   EventApplyRetentionBoundary,
		Key:    meta.Key,
		Future: f1,
		RetentionApply: ch.RetentionApplyRequest{
			ChannelID:  meta.ID,
			ThroughSeq: 4,
		},
	})
	res1 := sink.awaitResultKind(t, worker.TaskStoreRetention)
	r.handleWorkerResult(Event{Kind: EventWorkerResult, Worker: res1})
	applied1 := awaitFutureResult(t, f1).RetentionApply
	require.Equal(t, ch.RetentionBlockedMinISRLag, applied1.BlockedReason)
	require.Equal(t, uint64(0), applied1.PhysicalRetentionThroughSeq)
	require.Zero(t, applied1.Deleted)

	// Case 2: voter 3 has Durable=5 but Committed=0 -> RetentionView reports MinISRMatchOffset=5,
	// while physical trim must still block with RetentionBlockedMinISRLag.
	reader.through[3] = 5
	reader.committed[3] = 0
	viewFuture := NewFuture()
	r.handleRetentionView(Event{Kind: EventRetentionView, Key: meta.Key, Future: viewFuture})
	view := awaitFutureResult(t, viewFuture).RetentionView
	require.Equal(t, uint64(5), view.MinISRMatchOffset)

	f2 := NewFuture()
	r.handleApplyRetentionBoundary(Event{
		Kind:   EventApplyRetentionBoundary,
		Key:    meta.Key,
		Future: f2,
		RetentionApply: ch.RetentionApplyRequest{
			ChannelID:  meta.ID,
			ThroughSeq: 5,
		},
	})
	res2 := sink.awaitResultKind(t, worker.TaskStoreRetention)
	r.handleWorkerResult(Event{Kind: EventWorkerResult, Worker: res2})
	applied2 := awaitFutureResult(t, f2).RetentionApply
	require.Equal(t, ch.RetentionBlockedMinISRLag, applied2.BlockedReason)
	require.Equal(t, uint64(0), applied2.PhysicalRetentionThroughSeq)
	require.Zero(t, applied2.Deleted)

	// Case 3: once voter 3 commits >= 5, physical trim succeeds.
	reader.committed[3] = 5
	f3 := NewFuture()
	r.handleApplyRetentionBoundary(Event{
		Kind:   EventApplyRetentionBoundary,
		Key:    meta.Key,
		Future: f3,
		RetentionApply: ch.RetentionApplyRequest{
			ChannelID:  meta.ID,
			ThroughSeq: 5,
		},
	})
	res3 := sink.awaitResultKind(t, worker.TaskStoreRetention)
	r.handleWorkerResult(Event{Kind: EventWorkerResult, Worker: res3})
	applied3 := awaitFutureResult(t, f3).RetentionApply
	require.Empty(t, applied3.BlockedReason)
	require.Equal(t, uint64(5), applied3.PhysicalRetentionThroughSeq)
	require.Equal(t, 5, applied3.Deleted)
}

func TestHandleApplyRetentionBoundaryQuorumFollowerRefreshesStoreCheckpoint(t *testing.T) {
	t.Run("quorum_follower_blocks_then_trims_when_store_checkpoint_advances", func(t *testing.T) {
		factory := store.NewMemoryFactory()
		meta := testMeta("retention-quorum-follower-refresh", 2, 1)
		meta.RouteGeneration = 1
		meta.Replicas = []ch.NodeID{1, 2, 3}
		meta.ISR = []ch.NodeID{1, 2, 3}
		meta.MinISR = 2
		seedRetentionRecords(t, factory, meta, 1, 0) // LEO=1, HW=0, CheckpointHW=0

		reader := &fakeDurableProgress{ok: false}
		sink := captureCompletionSink{results: make(chan worker.Result, 8)}
		pools, err := worker.NewPools(worker.PoolsConfig{
			StoreAppend: worker.PoolConfig{Name: "append", Workers: 1, QueueSize: 8},
			StoreRead:   worker.PoolConfig{Name: "read", Workers: 1, QueueSize: 8},
			StoreApply:  worker.PoolConfig{Name: "apply", Workers: 1, QueueSize: 8},
			RPC:         worker.PoolConfig{Name: "rpc", Workers: 1, QueueSize: 8},
		}, worker.Deps{LocalNode: 2, Stores: factory, QuorumLog: reader}, sink)
		require.NoError(t, err)
		defer pools.Close()

		r := NewReactor(ReactorConfig{ID: 0, LocalNode: 2, Store: factory, Pools: pools, MailboxSize: 16, QuorumLog: reader})
		require.NoError(t, applyMetaDirect(t, r, meta))
		rc := r.channels[meta.Key]
		require.Equal(t, ch.RoleFollower, rc.state.Role)
		require.Equal(t, uint64(0), rc.state.HW)
		require.Equal(t, uint64(0), rc.state.CheckpointHW)

		// Case A: store still has CheckpointHW=0 -> fails closed with checkpoint_lag and no deletion.
		f1 := NewFuture()
		r.handleApplyRetentionBoundary(Event{
			Kind:           EventApplyRetentionBoundary,
			Key:            meta.Key,
			Future:         f1,
			RetentionApply: ch.RetentionApplyRequest{ChannelID: meta.ID, ThroughSeq: 1},
		})
		res1 := sink.awaitResultKind(t, worker.TaskStoreRetention)
		r.handleWorkerResult(Event{Kind: EventWorkerResult, Worker: res1})
		applied1 := awaitFutureResult(t, f1).RetentionApply
		require.Equal(t, ch.RetentionBlockedCheckpointLag, applied1.BlockedReason)
		require.Equal(t, uint64(1), applied1.LocalRetentionThroughSeq)
		require.Equal(t, uint64(0), applied1.PhysicalRetentionThroughSeq)
		require.Zero(t, applied1.Deleted)

		// Case B: simulate ExchangeServer bypassing Reactor to persist CheckpointHW=1 on disk.
		cs := retentionStore(t, factory, meta)
		require.NoError(t, cs.StoreCheckpoint(context.Background(), ch.Checkpoint{HW: 1}))

		f2 := NewFuture()
		r.handleApplyRetentionBoundary(Event{
			Kind:           EventApplyRetentionBoundary,
			Key:            meta.Key,
			Future:         f2,
			RetentionApply: ch.RetentionApplyRequest{ChannelID: meta.ID, ThroughSeq: 1},
		})
		res2 := sink.awaitResultKind(t, worker.TaskStoreRetention)
		r.handleWorkerResult(Event{Kind: EventWorkerResult, Worker: res2})
		applied2 := awaitFutureResult(t, f2).RetentionApply
		require.Empty(t, applied2.BlockedReason)
		require.Equal(t, uint64(1), applied2.PhysicalRetentionThroughSeq)
		require.Equal(t, 1, applied2.Deleted)
		require.Equal(t, uint64(1), rc.state.CheckpointHW)
		require.Equal(t, uint64(1), rc.state.HW)
	})

	t.Run("legacy_follower_without_quorum_log_keeps_hw_lag_block", func(t *testing.T) {
		factory := store.NewMemoryFactory()
		meta := testMeta("retention-legacy-follower-keep-hw-lag", 2, 1)
		seedRetentionRecords(t, factory, meta, 1, 1)

		sink := captureCompletionSink{results: make(chan worker.Result, 8)}
		pools := newDirectTestPools(t, factory, sink)
		defer pools.Close()

		r := NewReactor(ReactorConfig{ID: 0, LocalNode: 2, Store: factory, Pools: pools, MailboxSize: 16})
		require.NoError(t, applyMetaDirect(t, r, meta))
		r.channels[meta.Key].state.HW = 0

		f := NewFuture()
		r.handleApplyRetentionBoundary(Event{
			Kind:           EventApplyRetentionBoundary,
			Key:            meta.Key,
			Future:         f,
			RetentionApply: ch.RetentionApplyRequest{ChannelID: meta.ID, ThroughSeq: 1},
		})
		res := sink.awaitResultKind(t, worker.TaskStoreRetention)
		r.handleWorkerResult(Event{Kind: EventWorkerResult, Worker: res})
		applied := awaitFutureResult(t, f).RetentionApply
		require.Equal(t, ch.RetentionBlockedHWLag, applied.BlockedReason)
		require.Equal(t, uint64(0), applied.PhysicalRetentionThroughSeq)
		require.Zero(t, applied.Deleted)
	})

	t.Run("quorum_follower_leo_lag_does_not_adopt_or_fabricate_leo", func(t *testing.T) {
		factory := store.NewMemoryFactory()
		meta := testMeta("retention-quorum-follower-leo-lag", 2, 1)
		meta.RouteGeneration = 1
		meta.Replicas = []ch.NodeID{1, 2, 3}
		meta.ISR = []ch.NodeID{1, 2, 3}
		meta.MinISR = 2
		seedRetentionRecords(t, factory, meta, 1, 1) // LEO=1, CheckpointHW=1

		reader := &fakeDurableProgress{ok: false}
		sink := captureCompletionSink{results: make(chan worker.Result, 8)}
		pools, err := worker.NewPools(worker.PoolsConfig{
			StoreAppend: worker.PoolConfig{Name: "append", Workers: 1, QueueSize: 8},
			StoreRead:   worker.PoolConfig{Name: "read", Workers: 1, QueueSize: 8},
			StoreApply:  worker.PoolConfig{Name: "apply", Workers: 1, QueueSize: 8},
			RPC:         worker.PoolConfig{Name: "rpc", Workers: 1, QueueSize: 8},
		}, worker.Deps{LocalNode: 2, Stores: factory, QuorumLog: reader}, sink)
		require.NoError(t, err)
		defer pools.Close()

		r := NewReactor(ReactorConfig{ID: 0, LocalNode: 2, Store: factory, Pools: pools, MailboxSize: 16, QuorumLog: reader})
		require.NoError(t, applyMetaDirect(t, r, meta))
		rc := r.channels[meta.Key]

		f := NewFuture()
		r.handleApplyRetentionBoundary(Event{
			Kind:           EventApplyRetentionBoundary,
			Key:            meta.Key,
			Future:         f,
			RetentionApply: ch.RetentionApplyRequest{ChannelID: meta.ID, ThroughSeq: 3},
		})
		res := sink.awaitResultKind(t, worker.TaskStoreRetention)
		r.handleWorkerResult(Event{Kind: EventWorkerResult, Worker: res})
		applied := awaitFutureResult(t, f).RetentionApply
		require.Equal(t, ch.RetentionBlockedLEOLag, applied.BlockedReason)
		require.Equal(t, uint64(0), applied.LocalRetentionThroughSeq)
		require.Equal(t, uint64(0), applied.PhysicalRetentionThroughSeq)
		require.Zero(t, applied.Deleted)

		cs := retentionStore(t, factory, meta)
		diskInit, err := cs.Load(context.Background())
		require.NoError(t, err)
		diskRet, err := cs.LoadRetentionState(context.Background())
		require.NoError(t, err)
		require.Equal(t, uint64(1), diskInit.LEO)
		require.Equal(t, uint64(0), diskRet.LocalRetentionThroughSeq)
		require.Equal(t, uint64(0), diskRet.RetainedMaxSeq)
		require.Equal(t, uint64(0), diskRet.PhysicalRetentionThroughSeq)
		require.Equal(t, uint64(1), rc.state.LEO)
	})
}

type fakeDurableProgress struct {
	authority replication.AuthorityID
	through   map[ch.NodeID]uint64
	committed map[ch.NodeID]uint64
	ok        bool
}

func (f *fakeDurableProgress) Install(context.Context, replication.Authority) (replication.Installed, error) {
	return replication.Installed{Authority: f.authority, LEO: 5, HW: 5}, nil
}
func (f *fakeDurableProgress) Commit(context.Context, replication.Proposal) (replication.Receipt, error) {
	return replication.Receipt{}, nil
}
func (f *fakeDurableProgress) Release(ch.ChannelKey, replication.AuthorityID) bool { return true }
func (f *fakeDurableProgress) DurableProgress(ch.ChannelKey) (replication.AuthorityID, map[ch.NodeID]uint64, bool) {
	return f.authority, f.through, f.ok
}
func (f *fakeDurableProgress) DurableCommittedProgress(ch.ChannelKey) (replication.AuthorityID, map[ch.NodeID]uint64, bool) {
	return f.authority, f.committed, f.ok
}
