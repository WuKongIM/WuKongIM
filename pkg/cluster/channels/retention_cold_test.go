package channels

import (
	"context"
	"sync"
	"testing"
	"time"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	"github.com/WuKongIM/WuKongIM/pkg/channel/replication"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	"github.com/stretchr/testify/require"
)

type retentionColdTestRuntime struct {
	fakeRuntime
	probe            ch.RuntimeProbeResult
	probeErr         error
	view             ch.RetentionView
	viewErr          error
	applyResult      ch.RetentionApplyResult
	applyBoundaryErr error
	onApplyMeta      func(ch.Meta)
	applyMetaCalls   int
	probeCalls       int
	viewCalls        int
	boundaryCalls    int
}

func (r *retentionColdTestRuntime) ApplyMetaContext(ctx context.Context, meta ch.Meta) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.applyMetaCalls++
	r.lastApplied = cloneMeta(meta)
	if r.onApplyMeta != nil {
		r.onApplyMeta(meta)
	}
	return r.applyErr
}

func (r *retentionColdTestRuntime) RuntimeProbe(_ context.Context, _ ch.RuntimeSelector) (ch.RuntimeProbeResult, error) {
	r.probeCalls++
	if r.probeErr != nil {
		return ch.RuntimeProbeResult{}, r.probeErr
	}
	return r.probe, nil
}

func (r *retentionColdTestRuntime) RuntimeSnapshot(context.Context) (ch.RuntimeSnapshot, error) {
	return ch.RuntimeSnapshot{}, nil
}

func (r *retentionColdTestRuntime) RuntimeEvict(context.Context, ch.RuntimeSelector) (ch.RuntimeEvictResult, error) {
	return ch.RuntimeEvictResult{}, nil
}

func (r *retentionColdTestRuntime) RetentionView(_ context.Context, _ ch.ChannelID) (ch.RetentionView, error) {
	r.viewCalls++
	return r.view, r.viewErr
}

func (r *retentionColdTestRuntime) ApplyRetentionBoundary(_ context.Context, req ch.RetentionApplyRequest) (ch.RetentionApplyResult, error) {
	r.boundaryCalls++
	if r.applyBoundaryErr != nil {
		return ch.RetentionApplyResult{}, r.applyBoundaryErr
	}
	return r.applyResult, nil
}

type retentionColdTestProber struct {
	mu               sync.Mutex
	installedCalls   int
	installedAuth    []replication.Authority
	installedReqComm []bool
	installedSched   []bool
	installedResult  replication.RetentionProbeResult
	installedErr     error
	onInstalled      func()

	coldCalls  int
	coldAuth   []replication.Authority
	coldResult replication.RetentionProbeResult
	coldErr    error
}

func (p *retentionColdTestProber) ProbeInstalledISRProgress(_ context.Context, a replication.Authority, _ uint64, requireCommitted bool, scheduleRepair bool) (replication.RetentionProbeResult, error) {
	p.mu.Lock()
	p.installedCalls++
	p.installedAuth = append(p.installedAuth, a)
	p.installedReqComm = append(p.installedReqComm, requireCommitted)
	p.installedSched = append(p.installedSched, scheduleRepair)
	onInstalled := p.onInstalled
	res, err := p.installedResult, p.installedErr
	p.mu.Unlock()
	if onInstalled != nil {
		onInstalled()
	}
	return res, err
}

func (p *retentionColdTestProber) ProbeColdRetentionProgress(_ context.Context, a replication.Authority, _ uint64) (replication.RetentionProbeResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.coldCalls++
	p.coldAuth = append(p.coldAuth, a)
	return p.coldResult, p.coldErr
}

type retentionColdMetaSource struct {
	mu   sync.Mutex
	meta ch.Meta
	err  error
}

func (m *retentionColdMetaSource) ResolveChannelMeta(_ context.Context, _ ch.ChannelID) (ch.Meta, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return ch.Meta{}, m.err
	}
	return cloneMeta(m.meta), nil
}

func seedColdChannelStore(t *testing.T, factory channelstore.Factory, id ch.ChannelID, count int, hw uint64) channelstore.ChannelStore {
	t.Helper()
	cs, err := factory.ChannelStore(ch.ChannelKeyForID(id), id)
	require.NoError(t, err)
	records := make([]ch.Record, 0, count)
	for i := 1; i <= count; i++ {
		records = append(records, ch.Record{ID: uint64(100 + i), Payload: []byte("msg"), SizeBytes: 3})
	}
	_, err = cs.AppendLeader(context.Background(), channelstore.AppendLeaderRequest{Records: records})
	require.NoError(t, err)
	if hw > 0 {
		require.NoError(t, cs.StoreCheckpoint(context.Background(), ch.Checkpoint{HW: hw}))
	}
	return cs
}

func TestEvaluateRetentionSingleReplicaColdAndGuardedLatestSeq(t *testing.T) {
	factory := channelstore.NewMemoryFactory()
	id := ch.ChannelID{ID: "single-cold", Type: 2}
	cs := seedColdChannelStore(t, factory, id, 2, 0) // CheckpointHW=0, LEO=2 (typical post-restart idle single-node cluster)
	require.NoError(t, cs.Close())

	meta := ch.Meta{
		Key: ch.ChannelKeyForID(id), ID: id, Epoch: 1, LeaderEpoch: 1, RouteGeneration: 1,
		Leader: 1, Replicas: []ch.NodeID{1}, ISR: []ch.NodeID{1}, MinISR: 1, Status: ch.StatusActive,
	}
	rt := &retentionColdTestRuntime{
		viewErr: ch.ErrChannelNotFound,
		probe:   ch.RuntimeProbeResult{Missing: []ch.ChannelID{id}},
	}
	metaSrc := &retentionColdMetaSource{meta: meta}
	svc, err := NewService(Config{LocalNode: 1, Runtime: rt, MetaSource: metaSrc, Store: factory})
	require.NoError(t, err)

	// Cold dry_run must work with 0 reactor activations.
	view, latestSeq, err := svc.EvaluateRetention(context.Background(), meta, 2, true)
	require.NoError(t, err)
	require.Equal(t, uint64(2), view.HW)
	require.Equal(t, uint64(2), view.LEO)
	require.Equal(t, uint64(2), view.MinISRMatchOffset)
	require.Equal(t, uint64(2), latestSeq)
	require.Zero(t, rt.applyMetaCalls)

	// Guard against HW==0 / minSeq > HW (must never issue unbounded MaxSeq=0 read).
	seqZero, err := svc.readLocalLatestCommittedSeq(context.Background(), id, 0, 0)
	require.NoError(t, err)
	require.Zero(t, seqZero)
	seqAbove, err := svc.readLocalLatestCommittedSeq(context.Background(), id, 2, 2)
	require.NoError(t, err)
	require.Zero(t, seqAbove)

	// Scale-out Learner (len(Replicas)==2, len(ISR)==1, MinISR==1) must NOT take single-replica shortcut!
	learnerMeta := meta
	learnerMeta.Replicas = []ch.NodeID{1, 2}
	_, _, err = svc.EvaluateRetention(context.Background(), learnerMeta, 2, true)
	require.ErrorIs(t, err, ch.ErrNotReady) // retentionProber nil -> refuses single-replica shortcut!
}

func TestEvaluateRetentionMultiReplicaColdAndReentersLoadedThirdVoter(t *testing.T) {
	factory := channelstore.NewMemoryFactory()
	id := ch.ChannelID{ID: "multi-cold", Type: 2}
	cs := seedColdChannelStore(t, factory, id, 3, 3)
	require.NoError(t, cs.Close())

	meta := ch.Meta{
		Key: ch.ChannelKeyForID(id), ID: id, Epoch: 1, LeaderEpoch: 2, RouteGeneration: 5,
		Leader: 1, Replicas: []ch.NodeID{1, 2, 3}, ISR: []ch.NodeID{1, 2, 3}, MinISR: 2, Status: ch.StatusActive,
	}
	prober := &retentionColdTestProber{}
	rt := &retentionColdTestRuntime{}
	svc, err := NewService(Config{LocalNode: 1, Runtime: rt, MetaSource: &retentionColdMetaSource{meta: meta}, Store: factory})
	require.NoError(t, err)
	svc.retentionProber = prober

	// Case 1: Cold dry_run=true when healthy -> zero residency, returns HW & latestSeq.
	rt.viewErr = ch.ErrChannelNotFound
	rt.probe = ch.RuntimeProbeResult{Missing: []ch.ChannelID{id}}
	prober.coldResult = replication.RetentionProbeResult{HW: 3, LocalLEO: 3, LocalCheckpointHW: 3, MinISRMatchOffset: 3, MinISRCommittedOffset: 3}
	view, latestSeq, err := svc.EvaluateRetention(context.Background(), meta, 2, true)
	require.NoError(t, err)
	require.Equal(t, uint64(3), view.HW)
	require.Equal(t, uint64(3), view.MinISRMatchOffset)
	require.Equal(t, uint64(3), latestSeq)
	require.Zero(t, rt.applyMetaCalls)

	// Case 2: dry_run=true with NeedsRecovery or LocalLEO < HW && LocalLEO <= current -> ErrNotReady (no false no_committed_message).
	prober.coldResult = replication.RetentionProbeResult{HW: 3, LocalLEO: 1, NeedsRecovery: true}
	_, _, err = svc.EvaluateRetention(context.Background(), meta, 2, true)
	require.ErrorIs(t, err, ch.ErrNotReady)

	metaWithCur := meta
	metaWithCur.RetentionThroughSeq = 1
	prober.coldResult = replication.RetentionProbeResult{HW: 3, LocalLEO: 1}
	svc.metaSource = &retentionColdMetaSource{meta: metaWithCur}
	_, _, err = svc.EvaluateRetention(context.Background(), metaWithCur, 2, true)
	require.ErrorIs(t, err, ch.ErrNotReady)

	// Case 3: dry_run=false when Install covers only 2/3 voters -> activates runtime, refreshes committed,
	// re-enters evaluateLoadedRetention, and probes the 3rd voter!
	svc.metaSource = &retentionColdMetaSource{meta: meta}
	prober.coldResult = replication.RetentionProbeResult{HW: 3, LocalLEO: 3, LocalCheckpointHW: 2, MinISRMatchOffset: 0, NeedsFollowerRepair: true}
	rt.onApplyMeta = func(m ch.Meta) {
		rt.viewErr = nil
		rt.view = ch.RetentionView{ChannelID: id, Role: ch.RoleLeader, Leader: 1, HW: 3, LEO: 3, CheckpointHW: 3, MinISRMatchOffset: 0}
		rt.probe = ch.RuntimeProbeResult{Channels: []ch.RuntimeProbeChannel{{
			ChannelID: id, ChannelEpoch: m.Epoch, LeaderEpoch: m.LeaderEpoch, RouteGeneration: m.RouteGeneration,
			Role: ch.RoleLeader, Status: ch.StatusActive, HW: 3, LEO: 3, CheckpointHW: 3,
		}}}
	}
	prober.onInstalled = func() {
		rt.view.MinISRMatchOffset = 3
	}
	view3, latest3, err := svc.EvaluateRetention(context.Background(), meta, 3, false)
	require.NoError(t, err)
	require.Equal(t, 1, rt.applyMetaCalls)
	require.Equal(t, 1, prober.installedCalls)
	require.Equal(t, uint64(3), view3.MinISRMatchOffset)
	require.Equal(t, uint64(3), latest3)

	// Case 4: dry_run=false when an ISR voter is unreachable must fail closed on cold path
	// WITHOUT activating the channel into the reactor (no ApplyMetaContext call).
	rt.applyMetaCalls = 0
	rt.probeCalls = 0
	rt.viewErr = ch.ErrChannelNotFound
	rt.probe = ch.RuntimeProbeResult{Missing: []ch.ChannelID{id}}
	prober.installedCalls = 0
	prober.coldResult = replication.RetentionProbeResult{
		HW: 3, LocalLEO: 3, LocalCheckpointHW: 3,
		MinISRMatchOffset: 0, NeedsFollowerRepair: true, HasUnreachableVoter: true,
	}
	view4, latest4, err := svc.EvaluateRetention(context.Background(), meta, 3, false)
	require.NoError(t, err)
	require.Zero(t, rt.applyMetaCalls)
	require.Zero(t, prober.installedCalls)
	require.Zero(t, view4.MinISRMatchOffset)
	require.Equal(t, uint64(3), latest4)
}

func TestRefreshCommittedReplicasForRetentionHotAndColdRouteGeneration(t *testing.T) {
	id := ch.ChannelID{ID: "refresh-gen", Type: 2}
	postCASMeta := ch.Meta{
		Key: ch.ChannelKeyForID(id), ID: id, Epoch: 1, LeaderEpoch: 2, RouteGeneration: 11, // bumped by CAS
		Leader: 1, Replicas: []ch.NodeID{1, 2, 3}, ISR: []ch.NodeID{1, 2, 3}, MinISR: 2,
		RetentionThroughSeq: 5, Status: ch.StatusActive,
	}
	refresh := &mqttReadinessRefresh{}
	rt := &retentionColdTestRuntime{}
	metaSrc := &retentionColdMetaSource{meta: postCASMeta}
	svc, err := NewService(Config{LocalNode: 1, Runtime: rt, MetaSource: metaSrc})
	require.NoError(t, err)
	svc.replicaCommitRefresh = refresh

	// Hot loaded leader uses its installed RouteGeneration (10), NOT bumped Slot RouteGeneration (11).
	rt.probe = ch.RuntimeProbeResult{Channels: []ch.RuntimeProbeChannel{{
		ChannelID: id, ChannelEpoch: 1, LeaderEpoch: 2, RouteGeneration: 10,
		Role: ch.RoleLeader, Status: ch.StatusActive, HW: 5, LEO: 5,
	}}}
	svc.RefreshCommittedReplicasForRetention(context.Background(), id, 5)
	require.Len(t, refresh.calls, 1)
	require.Equal(t, uint64(10), refresh.calls[0].ID.FenceVersion)
	require.Zero(t, rt.applyMetaCalls)

	// Cold leader re-reads fresh Slot meta (RouteGeneration=11) before ApplyMetaContext + refresh.
	rt.probe = ch.RuntimeProbeResult{Missing: []ch.ChannelID{id}}
	svc.RefreshCommittedReplicasForRetention(context.Background(), id, 5)
	require.Equal(t, 1, rt.applyMetaCalls)
	require.Len(t, refresh.calls, 2)
	require.Equal(t, uint64(11), refresh.calls[1].ID.FenceVersion)
}

func TestApplyRetentionForMetaColdLeaderFollowerSafetyAndBudgets(t *testing.T) {
	t.Run("skips_warm_inactive_nonreplica_and_writefence", func(t *testing.T) {
		factory := channelstore.NewMemoryFactory()
		id := ch.ChannelID{ID: "gc-skip", Type: 2}
		cs := seedColdChannelStore(t, factory, id, 2, 2)
		_, err := cs.AdoptRetentionBoundary(context.Background(), 2, ch.RetentionCursorCommitted)
		require.NoError(t, err)
		_, err = cs.TrimMessagesThrough(context.Background(), 2, channelstore.RetentionTrimOptions{})
		require.NoError(t, err)
		require.NoError(t, cs.Close())

		rt := &retentionColdTestRuntime{viewErr: ch.ErrChannelNotFound, applyBoundaryErr: ch.ErrChannelNotFound}
		meta := ch.Meta{
			Key: ch.ChannelKeyForID(id), ID: id, Epoch: 1, LeaderEpoch: 1, RouteGeneration: 1,
			Leader: 1, Replicas: []ch.NodeID{1}, ISR: []ch.NodeID{1}, MinISR: 1, RetentionThroughSeq: 2, Status: ch.StatusActive,
		}
		svc, err := NewService(Config{LocalNode: 1, Runtime: rt, MetaSource: &retentionColdMetaSource{meta: meta}, Store: factory})
		require.NoError(t, err)

		budget := &ColdRetentionBudget{MaxProbes: 8, MaxActivations: 4, ProbeTimeout: time.Second, Deadline: time.Now().Add(time.Minute)}
		_, skipped, err := svc.ApplyRetentionForMeta(context.Background(), meta, ch.RetentionApplyOptions{}, budget)
		require.NoError(t, err)
		require.True(t, skipped)
		require.Zero(t, rt.boundaryCalls)

		// Un-trimmed channel with WriteFence.Set() must skip on cold path.
		id2 := ch.ChannelID{ID: "gc-fenced", Type: 2}
		cs2 := seedColdChannelStore(t, factory, id2, 2, 2)
		require.NoError(t, cs2.Close())
		fencedMeta := ch.Meta{
			Key: ch.ChannelKeyForID(id2), ID: id2, Epoch: 1, LeaderEpoch: 1, RouteGeneration: 2,
			Leader: 1, Replicas: []ch.NodeID{1}, ISR: []ch.NodeID{1}, MinISR: 1, RetentionThroughSeq: 2, Status: ch.StatusActive,
			WriteFence: ch.WriteFence{Token: "migrating", Version: 2, Reason: ch.WriteFenceReasonLeaderTransfer},
		}
		_, skipped2, err := svc.ApplyRetentionForMeta(context.Background(), fencedMeta, ch.RetentionApplyOptions{}, budget)
		require.NoError(t, err)
		require.True(t, skipped2)
	})

	t.Run("single_replica_cold_trim_advances_zero_checkpoint_and_rejects_learner", func(t *testing.T) {
		factory := channelstore.NewMemoryFactory()
		id := ch.ChannelID{ID: "gc-single-cold", Type: 2}
		cs := seedColdChannelStore(t, factory, id, 2, 0) // CheckpointHW=0, LEO=2
		require.NoError(t, cs.Close())

		meta := ch.Meta{
			Key: ch.ChannelKeyForID(id), ID: id, Epoch: 1, LeaderEpoch: 1, RouteGeneration: 1,
			Leader: 1, Replicas: []ch.NodeID{1}, ISR: []ch.NodeID{1}, MinISR: 1, RetentionThroughSeq: 2, Status: ch.StatusActive,
		}
		rt := &retentionColdTestRuntime{
			viewErr: ch.ErrChannelNotFound, applyBoundaryErr: ch.ErrChannelNotFound,
			probe: ch.RuntimeProbeResult{Missing: []ch.ChannelID{id}},
		}
		svc, err := NewService(Config{LocalNode: 1, Runtime: rt, MetaSource: &retentionColdMetaSource{meta: meta}, Store: factory})
		require.NoError(t, err)
		budget := &ColdRetentionBudget{MaxProbes: 8, MaxActivations: 4, ProbeTimeout: time.Second, Deadline: time.Now().Add(time.Minute)}

		applied, skipped, err := svc.ApplyRetentionForMeta(context.Background(), meta, ch.RetentionApplyOptions{}, budget)
		require.NoError(t, err)
		require.False(t, skipped)
		require.Empty(t, applied.BlockedReason)
		require.Equal(t, 2, applied.Deleted)
		require.Equal(t, uint64(2), applied.PhysicalRetentionThroughSeq)
		require.Zero(t, rt.applyMetaCalls)

		// Verify scale-out Learner does NOT use single-replica shortcut.
		idL := ch.ChannelID{ID: "gc-learner-cold", Type: 2}
		csL := seedColdChannelStore(t, factory, idL, 2, 0)
		require.NoError(t, csL.Close())
		metaL := meta
		metaL.ID = idL
		metaL.Key = ch.ChannelKeyForID(idL)
		metaL.Replicas = []ch.NodeID{1, 2}
		appliedL, skippedL, err := svc.ApplyRetentionForMeta(context.Background(), metaL, ch.RetentionApplyOptions{}, &ColdRetentionBudget{MaxProbes: 8, MaxActivations: 0})
		require.NoError(t, err)
		require.False(t, skippedL)
		require.Equal(t, ch.RetentionBlockedCheckpointLag, appliedL.BlockedReason)
	})

	t.Run("multi_replica_cold_leader_waits_for_follower_committed", func(t *testing.T) {
		factory := channelstore.NewMemoryFactory()
		id := ch.ChannelID{ID: "gc-leader-multi", Type: 2}
		cs := seedColdChannelStore(t, factory, id, 2, 2)
		require.NoError(t, cs.Close())

		meta := ch.Meta{
			Key: ch.ChannelKeyForID(id), ID: id, Epoch: 1, LeaderEpoch: 1, RouteGeneration: 1,
			Leader: 1, Replicas: []ch.NodeID{1, 2, 3}, ISR: []ch.NodeID{1, 2, 3}, MinISR: 2, RetentionThroughSeq: 2, Status: ch.StatusActive,
		}
		prober := &retentionColdTestProber{}
		refresh := &mqttReadinessRefresh{}
		rt := &retentionColdTestRuntime{
			viewErr: ch.ErrChannelNotFound, applyBoundaryErr: ch.ErrChannelNotFound,
			probe: ch.RuntimeProbeResult{Missing: []ch.ChannelID{id}},
		}
		svc, err := NewService(Config{LocalNode: 1, Runtime: rt, MetaSource: &retentionColdMetaSource{meta: meta}, Store: factory})
		require.NoError(t, err)
		svc.retentionProber = prober
		svc.replicaCommitRefresh = refresh

		// Durable >= 2, Committed < 2 -> MUST block Leader trim and trigger refresh.
		prober.coldResult = replication.RetentionProbeResult{HW: 2, LocalLEO: 2, LocalCheckpointHW: 2, MinISRMatchOffset: 2, MinISRCommittedOffset: 0, NeedsFollowerCommitRefresh: true}
		budget := &ColdRetentionBudget{MaxProbes: 8, MaxActivations: 4, ProbeTimeout: time.Second, Deadline: time.Now().Add(time.Minute)}
		applied, skipped, err := svc.ApplyRetentionForMeta(context.Background(), meta, ch.RetentionApplyOptions{}, budget)
		require.NoError(t, err)
		require.False(t, skipped)
		require.Equal(t, ch.RetentionBlockedMinISRLag, applied.BlockedReason)
		require.Zero(t, applied.Deleted)
		require.Equal(t, 1, rt.applyMetaCalls)
		require.Len(t, refresh.calls, 1)

		// Now all voters Committed >= 2 -> Leader trims cleanly WITHOUT loading into reactor.
		prober.coldResult = replication.RetentionProbeResult{HW: 2, LocalLEO: 2, LocalCheckpointHW: 2, MinISRMatchOffset: 2, MinISRCommittedOffset: 2}
		applied2, skipped2, err := svc.ApplyRetentionForMeta(context.Background(), meta, ch.RetentionApplyOptions{}, budget)
		require.NoError(t, err)
		require.False(t, skipped2)
		require.Empty(t, applied2.BlockedReason)
		require.Equal(t, 2, applied2.Deleted)
		require.Equal(t, uint64(2), applied2.PhysicalRetentionThroughSeq)
		require.Equal(t, 1, rt.applyMetaCalls) // unchanged!
	})

	t.Run("multi_replica_cold_follower_never_corrupts_leo_and_trims_without_reactor", func(t *testing.T) {
		factory := channelstore.NewMemoryFactory()
		rt := &retentionColdTestRuntime{viewErr: ch.ErrChannelNotFound, applyBoundaryErr: ch.ErrChannelNotFound}
		svc, err := NewService(Config{LocalNode: 2, Runtime: rt, Store: factory})
		require.NoError(t, err)
		budget := &ColdRetentionBudget{MaxProbes: 8, MaxActivations: 4, ProbeTimeout: time.Second, Deadline: time.Now().Add(time.Minute)}

		// Follower lagging LEO < throughSeq -> blocked leo_lag, MUST NOT AdoptRetentionBoundary.
		idLagLEO := ch.ChannelID{ID: "f-lag-leo", Type: 2}
		cs1 := seedColdChannelStore(t, factory, idLagLEO, 1, 1)
		require.NoError(t, cs1.Close())
		meta1 := ch.Meta{Key: ch.ChannelKeyForID(idLagLEO), ID: idLagLEO, Epoch: 1, LeaderEpoch: 1, RouteGeneration: 1, Leader: 1, Replicas: []ch.NodeID{1, 2}, ISR: []ch.NodeID{1, 2}, MinISR: 2, RetentionThroughSeq: 2, Status: ch.StatusActive}
		res1, _, err := svc.ApplyRetentionForMeta(context.Background(), meta1, ch.RetentionApplyOptions{}, budget)
		require.NoError(t, err)
		require.Equal(t, ch.RetentionBlockedLEOLag, res1.BlockedReason)
		cs1Check, _ := factory.ChannelStore(meta1.Key, idLagLEO)
		ret1, _ := cs1Check.LoadRetentionState(context.Background())
		_ = cs1Check.Close()
		require.Zero(t, ret1.LocalRetentionThroughSeq)
		require.Zero(t, ret1.RetainedMaxSeq)

		// Follower lagging CheckpointHW < throughSeq -> blocked checkpoint_lag, 0 reactor loads.
		idLagCP := ch.ChannelID{ID: "f-lag-cp", Type: 2}
		cs2 := seedColdChannelStore(t, factory, idLagCP, 2, 1)
		require.NoError(t, cs2.Close())
		meta2 := meta1
		meta2.ID = idLagCP
		meta2.Key = ch.ChannelKeyForID(idLagCP)
		res2, _, err := svc.ApplyRetentionForMeta(context.Background(), meta2, ch.RetentionApplyOptions{}, budget)
		require.NoError(t, err)
		require.Equal(t, ch.RetentionBlockedCheckpointLag, res2.BlockedReason)
		require.Zero(t, rt.applyMetaCalls)

		// Follower with LEO>=2 && CheckpointHW>=2 -> trims directly without loading reactor!
		idReady := ch.ChannelID{ID: "f-ready", Type: 2}
		cs3 := seedColdChannelStore(t, factory, idReady, 2, 2)
		require.NoError(t, cs3.Close())
		meta3 := meta1
		meta3.ID = idReady
		meta3.Key = ch.ChannelKeyForID(idReady)
		rt.probe = ch.RuntimeProbeResult{Missing: []ch.ChannelID{idReady}}
		res3, skipped3, err := svc.ApplyRetentionForMeta(context.Background(), meta3, ch.RetentionApplyOptions{}, budget)
		require.NoError(t, err)
		require.False(t, skipped3)
		require.Empty(t, res3.BlockedReason)
		require.Equal(t, 2, res3.Deleted)
		require.Equal(t, uint64(2), res3.PhysicalRetentionThroughSeq)
		require.Zero(t, rt.applyMetaCalls)
	})

	t.Run("lock_contention_and_budget_exhaustion_yield", func(t *testing.T) {
		factory := channelstore.NewMemoryFactory()
		id := ch.ChannelID{ID: "gc-yield", Type: 2}
		cs := seedColdChannelStore(t, factory, id, 2, 2)
		require.NoError(t, cs.Close())
		meta := ch.Meta{
			Key: ch.ChannelKeyForID(id), ID: id, Epoch: 1, LeaderEpoch: 1, RouteGeneration: 1,
			Leader: 1, Replicas: []ch.NodeID{1}, ISR: []ch.NodeID{1}, MinISR: 1, RetentionThroughSeq: 2, Status: ch.StatusActive,
		}
		rt := &retentionColdTestRuntime{viewErr: ch.ErrChannelNotFound, applyBoundaryErr: ch.ErrChannelNotFound, probe: ch.RuntimeProbeResult{Missing: []ch.ChannelID{id}}}
		svc, err := NewService(Config{LocalNode: 1, Runtime: rt, MetaSource: &retentionColdMetaSource{meta: meta}, Store: factory})
		require.NoError(t, err)

		// Hold metaApplyLock for id -> ApplyRetentionForMeta must yield immediately.
		shard := &svc.metaApplyLocks[channelMetaApplyLockIndex(id)]
		require.True(t, shard.acquire(context.Background(), id, false, true))
		_, skipped, err := svc.ApplyRetentionForMeta(context.Background(), meta, ch.RetentionApplyOptions{}, &ColdRetentionBudget{MaxProbes: 1, Deadline: time.Now().Add(time.Minute)})
		shard.release(id)
		require.NoError(t, err)
		require.True(t, skipped)

		// Exhausted deadline yields cleanly.
		_, skippedDead, err := svc.ApplyRetentionForMeta(context.Background(), meta, ch.RetentionApplyOptions{}, &ColdRetentionBudget{Deadline: time.Now().Add(-time.Second)})
		require.NoError(t, err)
		require.True(t, skippedDead)
	})

	t.Run("runtime_probe_error_inside_cold_lock_fails_closed_without_mutation", func(t *testing.T) {
		factory := channelstore.NewMemoryFactory()
		id := ch.ChannelID{ID: "gc-probe-err", Type: 2}
		cs := seedColdChannelStore(t, factory, id, 2, 0) // LEO=2, CheckpointHW=0
		require.NoError(t, cs.Close())
		meta := ch.Meta{
			Key: ch.ChannelKeyForID(id), ID: id, Epoch: 1, LeaderEpoch: 1, RouteGeneration: 1,
			Leader: 1, Replicas: []ch.NodeID{1}, ISR: []ch.NodeID{1}, MinISR: 1, RetentionThroughSeq: 2, Status: ch.StatusActive,
		}
		rt := &retentionColdTestRuntime{
			viewErr:          ch.ErrChannelNotFound,
			applyBoundaryErr: ch.ErrChannelNotFound,
			probeErr:         ch.ErrNotReady,
		}
		svc, err := NewService(Config{LocalNode: 1, Runtime: rt, MetaSource: &retentionColdMetaSource{meta: meta}, Store: factory})
		require.NoError(t, err)

		budget := &ColdRetentionBudget{MaxProbes: 8, MaxActivations: 4, ProbeTimeout: time.Second, Deadline: time.Now().Add(time.Minute)}
		_, skipped, err := svc.ApplyRetentionForMeta(context.Background(), meta, ch.RetentionApplyOptions{}, budget)
		require.ErrorIs(t, err, ch.ErrNotReady)
		require.False(t, skipped)

		csCheck, err := factory.ChannelStore(meta.Key, id)
		require.NoError(t, err)
		defer func() { _ = csCheck.Close() }()
		initState, err := csCheck.Load(context.Background())
		require.NoError(t, err)
		retState, err := csCheck.LoadRetentionState(context.Background())
		require.NoError(t, err)
		require.Zero(t, initState.CheckpointHW)
		require.Zero(t, retState.LocalRetentionThroughSeq)
		require.Zero(t, retState.PhysicalRetentionThroughSeq)
		read, err := csCheck.ReadCommitted(context.Background(), channelstore.ReadCommittedRequest{FromSeq: 1, MaxSeq: 2, Limit: 10, MaxBytes: 1024})
		require.NoError(t, err)
		require.Len(t, read.Messages, 2)
	})
}
