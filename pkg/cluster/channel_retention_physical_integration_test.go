//go:build integration

package cluster

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	channelruntime "github.com/WuKongIM/WuKongIM/pkg/channel"
	channelstore "github.com/WuKongIM/WuKongIM/pkg/channel/store"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/wklog"
)

func TestChannelRetentionGCOnceSkipsChannelsWithoutBoundary(t *testing.T) {
	node, runtime := newChannelRetentionGCNode(t)
	id := channelruntime.ChannelID{ID: "retention-skip", Type: 1}
	seedChannelRetentionCatalogAndMeta(t, node, id, 1, 3, 0)

	result, err := node.RunChannelRetentionGCOnce(context.Background())
	if err != nil {
		t.Fatalf("RunChannelRetentionGCOnce() error = %v", err)
	}
	if result.ScannedChannels != 1 || result.AppliedChannels != 0 || result.TrimmedChannels != 0 || result.Errors != 0 {
		t.Fatalf("result = %#v, want one scanned channel and no apply", result)
	}
	if runtime.applyCalls != 0 {
		t.Fatalf("apply calls = %d, want 0", runtime.applyCalls)
	}
}

func TestChannelRetentionGCOnceAppliesCommittedBoundary(t *testing.T) {
	node, runtime := newChannelRetentionGCNode(t)
	id := channelruntime.ChannelID{ID: "retention-apply", Type: 1}
	seedChannelRetentionCatalogAndMeta(t, node, id, 1, 4, 2)
	runtime.results = map[channelruntime.ChannelID]channelruntime.RetentionApplyResult{
		id: {ChannelID: id, ThroughSeq: 2, LocalRetentionThroughSeq: 2, PhysicalRetentionThroughSeq: 2, DeletedThroughSeq: 2, Deleted: 2},
	}

	result, err := node.RunChannelRetentionGCOnce(context.Background())
	if err != nil {
		t.Fatalf("RunChannelRetentionGCOnce() error = %v", err)
	}
	if result.ScannedChannels != 1 || result.AppliedChannels != 1 || result.TrimmedChannels != 1 || result.DeletedMessages != 2 || result.Errors != 0 {
		t.Fatalf("result = %#v, want one applied trim deleting two messages", result)
	}
	if runtime.applyCalls != 1 {
		t.Fatalf("apply calls = %d, want 1", runtime.applyCalls)
	}
	got := runtime.lastApply
	if got.ChannelID != id || got.ThroughSeq != 2 || got.Options.MaxTrimMessages != 1000 || got.Options.MaxTrimBytes != 0 {
		t.Fatalf("last apply = %#v, want default bounded trim request", got)
	}
}

func TestChannelRetentionGCOnceContinuesAfterChannelError(t *testing.T) {
	node, runtime := newChannelRetentionGCNode(t)
	first := channelruntime.ChannelID{ID: "retention-error-a", Type: 1}
	second := channelruntime.ChannelID{ID: "retention-error-b", Type: 1}
	seedChannelRetentionCatalogAndMeta(t, node, first, 1, 2, 1)
	seedChannelRetentionCatalogAndMeta(t, node, second, 3, 2, 1)
	boom := errors.New("apply failed")
	runtime.applyErrs = map[channelruntime.ChannelID]error{first: boom}
	runtime.results = map[channelruntime.ChannelID]channelruntime.RetentionApplyResult{
		second: {ChannelID: second, ThroughSeq: 1, LocalRetentionThroughSeq: 1, PhysicalRetentionThroughSeq: 1, DeletedThroughSeq: 1, Deleted: 1},
	}

	result, err := node.RunChannelRetentionGCOnce(context.Background())
	if err != nil {
		t.Fatalf("RunChannelRetentionGCOnce() error = %v", err)
	}
	if result.ScannedChannels != 2 || result.AppliedChannels != 1 || result.TrimmedChannels != 1 || result.Errors != 1 {
		t.Fatalf("result = %#v, want one error and one successful trim", result)
	}
	if runtime.applyCalls != 2 {
		t.Fatalf("apply calls = %d, want both channels attempted", runtime.applyCalls)
	}
}

func TestReadLocalLatestMessagesExcludesRowsAboveCommittedHW(t *testing.T) {
	node, runtime := newChannelRetentionGCNode(t)
	id := channelruntime.ChannelID{ID: "latest-committed", Type: 1}
	seedChannelRetentionCatalogAndMeta(t, node, id, 1, 2, 0)
	runtime.probe = channelruntime.RuntimeProbeResult{Channels: []channelruntime.RuntimeProbeChannel{{ChannelID: id, HW: 1}}}

	items, hasMore, _, err := node.ReadLocalLatestMessages(context.Background(), 0, 10)
	if err != nil {
		t.Fatalf("ReadLocalLatestMessages() error = %v", err)
	}
	if hasMore || len(items) != 1 || items[0].MessageID != 1 || items[0].MessageSeq != 1 {
		t.Fatalf("items = %#v hasMore=%v, want only committed message 1", items, hasMore)
	}
}

func TestReadLocalLatestMessagesRecoversSingleReplicaCommittedLEO(t *testing.T) {
	node, _ := newChannelRetentionGCNode(t)
	id := channelruntime.ChannelID{ID: "latest-single-replica", Type: 1}
	seedChannelRetentionCatalogAndMeta(t, node, id, 1, 2, 0)

	items, hasMore, _, err := node.ReadLocalLatestMessages(context.Background(), 0, 10)
	if err != nil {
		t.Fatalf("ReadLocalLatestMessages() error = %v", err)
	}
	if hasMore || len(items) != 2 || items[0].MessageID != 2 || items[1].MessageID != 1 {
		t.Fatalf("items = %#v hasMore=%v, want recovered committed 2,1", items, hasMore)
	}
}

func TestReadLocalLatestMessagesRecoversMinISROneLeaderLEO(t *testing.T) {
	node, _ := newChannelRetentionGCNode(t)
	id := channelruntime.ChannelID{ID: "latest-min-isr-one", Type: 1}
	seedChannelRetentionCatalogAndMeta(t, node, id, 1, 2, 0)
	route := waitRouteKeyLeaderReady(t, node, id.ID)
	shard := node.defaultSlotMetaDB.ForHashSlot(route.HashSlot)
	// Widen the replica set in place: a deleted runtime row keeps its
	// authority high water and rejects plain recreation (see metadb).
	err := shard.UpsertChannelRuntimeMeta(context.Background(), metadb.ChannelRuntimeMeta{
		ChannelID: id.ID, ChannelType: int64(id.Type), ChannelEpoch: 1, LeaderEpoch: 1,
		RouteGeneration: 1, Replicas: []uint64{node.NodeID(), 2}, ISR: []uint64{node.NodeID(), 2},
		Leader: node.NodeID(), MinISR: 1, Status: uint8(channelruntime.StatusActive),
	})
	if err != nil {
		t.Fatalf("UpsertChannelRuntimeMeta(): %v", err)
	}

	items, hasMore, _, err := node.ReadLocalLatestMessages(context.Background(), 0, 10)
	if err != nil {
		t.Fatalf("ReadLocalLatestMessages() error = %v", err)
	}
	if hasMore || len(items) != 2 || items[0].MessageID != 2 || items[1].MessageID != 1 {
		t.Fatalf("items = %#v hasMore=%v, want recovered committed 2,1", items, hasMore)
	}
}

func TestReadLocalLatestMessagesBoundsHiddenRetentionScan(t *testing.T) {
	node, runtime := newChannelRetentionGCNode(t)
	id := channelruntime.ChannelID{ID: "latest-retained", Type: 1}
	const messages = latestMessageScanMinBudget + 1
	seedChannelRetentionCatalogAndMeta(t, node, id, 1, messages, messages)
	runtime.probe = channelruntime.RuntimeProbeResult{Channels: []channelruntime.RuntimeProbeChannel{{ChannelID: id, HW: messages}}}

	for attempt := 1; attempt <= 2; attempt++ {
		_, _, _, err := node.ReadLocalLatestMessages(context.Background(), 0, 1)
		if !errors.Is(err, channelruntime.ErrBackpressured) {
			t.Fatalf("ReadLocalLatestMessages(attempt %d) error = %v, want bounded scan backpressure", attempt, err)
		}
	}
}

func newChannelRetentionGCNode(t *testing.T) (*Node, *recordingRetentionChannelService) {
	t.Helper()
	node := newDefaultSingleNode(t)
	t.Cleanup(func() { stopNodes(t, node) })
	createdDefaultChannels, err := node.ensureDefaultRuntime()
	if err != nil {
		t.Fatalf("ensureDefaultRuntime() error = %v", err)
	}
	if !createdDefaultChannels || node.channels == nil {
		t.Fatal("ensureDefaultRuntime() did not create the default Channel service")
	}
	defaultChannels := node.channels
	runtime := &recordingRetentionChannelService{}
	node.channels = runtime
	if err := defaultChannels.Close(); err != nil {
		t.Fatalf("close default Channel service before test override: %v", err)
	}
	startNode(t, node)
	return node, runtime
}

func seedChannelRetentionCatalogAndMeta(t *testing.T, node *Node, id channelruntime.ChannelID, firstMessageID uint64, messages int, retentionThroughSeq uint64) {
	t.Helper()
	if node.defaultChannelStore == nil || node.defaultSlotMetaDB == nil {
		t.Fatal("node default stores are not initialized")
	}
	cs, err := node.defaultChannelStore.ChannelStore(channelruntime.ChannelKeyForID(id), id)
	if err != nil {
		t.Fatalf("ChannelStore() error = %v", err)
	}
	records := make([]channelruntime.Record, 0, messages)
	for i := 1; i <= messages; i++ {
		records = append(records, channelruntime.Record{ID: firstMessageID + uint64(i-1), Payload: []byte{byte(i)}, SizeBytes: 1})
	}
	if _, err := cs.AppendLeader(context.Background(), channelstore.AppendLeaderRequest{Records: records}); err != nil {
		t.Fatalf("AppendLeader() error = %v", err)
	}
	route := waitRouteKeyLeaderReady(t, node, id.ID)
	err = node.defaultSlotMetaDB.ForHashSlot(route.HashSlot).UpsertChannelRuntimeMeta(context.Background(), metadb.ChannelRuntimeMeta{
		ChannelID:           id.ID,
		ChannelType:         int64(id.Type),
		ChannelEpoch:        1,
		LeaderEpoch:         1,
		RouteGeneration:     1,
		Replicas:            []uint64{node.NodeID()},
		ISR:                 []uint64{node.NodeID()},
		Leader:              node.NodeID(),
		MinISR:              1,
		Status:              uint8(channelruntime.StatusActive),
		RetentionThroughSeq: retentionThroughSeq,
	})
	if err != nil {
		t.Fatalf("UpsertChannelRuntimeMeta() error = %v", err)
	}
}

type recordingRetentionChannelService struct {
	results   map[channelruntime.ChannelID]channelruntime.RetentionApplyResult
	applyErrs map[channelruntime.ChannelID]error
	views     map[channelruntime.ChannelID]channelruntime.RetentionView
	viewErrs  map[channelruntime.ChannelID]error
	probe     channelruntime.RuntimeProbeResult

	lastApply  channelruntime.RetentionApplyRequest
	applyCalls int
}

func (s *recordingRetentionChannelService) Append(context.Context, channelruntime.AppendRequest) (channelruntime.AppendResult, error) {
	return channelruntime.AppendResult{}, nil
}

func (s *recordingRetentionChannelService) AppendBatch(context.Context, channelruntime.AppendBatchRequest) (channelruntime.AppendBatchResult, error) {
	return channelruntime.AppendBatchResult{}, nil
}

func (s *recordingRetentionChannelService) ResolveAppendAuthority(context.Context, channelruntime.ChannelID) (channelruntime.Meta, error) {
	return channelruntime.Meta{}, nil
}

func (s *recordingRetentionChannelService) ReadChannelLastVisible(context.Context, channelruntime.ChannelID, uint64) (channelruntime.Message, bool, error) {
	return channelruntime.Message{}, false, nil
}

func (s *recordingRetentionChannelService) RuntimeSnapshot(context.Context) (channelruntime.RuntimeSnapshot, error) {
	return channelruntime.RuntimeSnapshot{}, nil
}

func (s *recordingRetentionChannelService) RuntimeProbe(context.Context, channelruntime.RuntimeSelector) (channelruntime.RuntimeProbeResult, error) {
	return s.probe, nil
}

func (s *recordingRetentionChannelService) RuntimeEvict(context.Context, channelruntime.RuntimeSelector) (channelruntime.RuntimeEvictResult, error) {
	return channelruntime.RuntimeEvictResult{}, nil
}

func (s *recordingRetentionChannelService) DrainChannel(context.Context, channelruntime.DrainChannelRequest) (channelruntime.DrainChannelResult, error) {
	return channelruntime.DrainChannelResult{}, nil
}

func (s *recordingRetentionChannelService) RetentionView(_ context.Context, id channelruntime.ChannelID) (channelruntime.RetentionView, error) {
	if err := s.viewErrs[id]; err != nil {
		return channelruntime.RetentionView{}, err
	}
	if view, ok := s.views[id]; ok {
		return view, nil
	}
	return channelruntime.RetentionView{}, nil
}

func (s *recordingRetentionChannelService) ApplyRetentionBoundary(_ context.Context, req channelruntime.RetentionApplyRequest) (channelruntime.RetentionApplyResult, error) {
	s.applyCalls++
	s.lastApply = req
	if err := s.applyErrs[req.ChannelID]; err != nil {
		return channelruntime.RetentionApplyResult{}, err
	}
	if result, ok := s.results[req.ChannelID]; ok {
		return result, nil
	}
	return channelruntime.RetentionApplyResult{ChannelID: req.ChannelID, ThroughSeq: req.ThroughSeq, LocalRetentionThroughSeq: req.ThroughSeq}, nil
}

func (s *recordingRetentionChannelService) Tick(context.Context) error { return nil }

func (s *recordingRetentionChannelService) Close() error { return nil }

func TestChannelRetentionGCOnceMaxAgeAdvancesLogicalOnlyWhenPhysicalGCDisabled(t *testing.T) {
	now := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	node, runtime := newChannelRetentionGCNodeWithConfig(t, func(cfg *Config) {
		cfg.ChannelRetention.MaxAge = 24 * time.Hour
		cfg.ChannelRetention.PhysicalGCEnabled = false
	})
	node.channelRetentionNow = func() time.Time { return now }

	id := channelruntime.ChannelID{ID: "retention-max-age-logical-only", Type: 1}
	seedChannelRetentionWithTimes(t, node, id, 1, []int64{
		now.Add(-48 * time.Hour).UnixMilli(),
		now.Add(-36 * time.Hour).UnixMilli(),
		now.Add(-1 * time.Hour).UnixMilli(),
	}, nil)
	runtime.views = map[channelruntime.ChannelID]channelruntime.RetentionView{
		id: {ChannelID: id, Role: channelruntime.RoleLeader, Leader: channelruntime.NodeID(node.NodeID()), HW: 3, MinISRMatchOffset: 3},
	}

	result, err := node.RunChannelRetentionGCOnce(context.Background())
	if err != nil {
		t.Fatalf("RunChannelRetentionGCOnce(first) error = %v", err)
	}
	if result.ScannedChannels != 1 || result.AdvancedChannels != 1 || result.AppliedChannels != 0 || result.Errors != 0 {
		t.Fatalf("result(first) = %#v, want Scanned=1 Advanced=1 Applied=0 Errors=0", result)
	}
	if runtime.applyCalls != 0 {
		t.Fatalf("applyCalls = %d, want 0 when physical GC is disabled", runtime.applyCalls)
	}
	meta, err := node.GetChannelRuntimeMeta(context.Background(), id.ID, int64(id.Type))
	if err != nil || meta.RetentionThroughSeq != 2 {
		t.Fatalf("GetChannelRuntimeMeta() = %#v, %v; want RetentionThroughSeq=2", meta, err)
	}

	// Second pass at same clock must be an idempotent no-op.
	second, err := node.RunChannelRetentionGCOnce(context.Background())
	if err != nil {
		t.Fatalf("RunChannelRetentionGCOnce(second) error = %v", err)
	}
	if second.AdvancedChannels != 0 || second.AppliedChannels != 0 || second.Errors != 0 {
		t.Fatalf("result(second) = %#v, want no advancement", second)
	}

	// Advance time past msg 3 expiry to verify full-channel expiration (2A).
	now = now.Add(24 * time.Hour)
	third, err := node.RunChannelRetentionGCOnce(context.Background())
	if err != nil {
		t.Fatalf("RunChannelRetentionGCOnce(third) error = %v", err)
	}
	if third.AdvancedChannels != 1 || third.AppliedChannels != 0 || third.Errors != 0 {
		t.Fatalf("result(third) = %#v, want full-channel logical advance without physical GC", third)
	}
	meta, err = node.GetChannelRuntimeMeta(context.Background(), id.ID, int64(id.Type))
	if err != nil || meta.RetentionThroughSeq != 3 {
		t.Fatalf("GetChannelRuntimeMeta(full expiry) = %#v, %v; want RetentionThroughSeq=3", meta, err)
	}
}

func TestChannelRetentionGCOnceMaxAgeAdvancesAndAppliesPhysicalWhenEnabled(t *testing.T) {
	now := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	node, runtime := newChannelRetentionGCNodeWithConfig(t, func(cfg *Config) {
		cfg.ChannelRetention.MaxAge = 24 * time.Hour
		cfg.ChannelRetention.PhysicalGCEnabled = true
	})
	node.channelRetentionNow = func() time.Time { return now }

	id := channelruntime.ChannelID{ID: "retention-max-age-physical", Type: 1}
	seedChannelRetentionWithTimes(t, node, id, 1, []int64{
		now.Add(-48 * time.Hour).UnixMilli(),
		now.Add(-36 * time.Hour).UnixMilli(),
		now.Add(-1 * time.Hour).UnixMilli(),
	}, nil)
	runtime.views = map[channelruntime.ChannelID]channelruntime.RetentionView{
		id: {ChannelID: id, Role: channelruntime.RoleLeader, Leader: channelruntime.NodeID(node.NodeID()), HW: 3, MinISRMatchOffset: 3},
	}
	runtime.results = map[channelruntime.ChannelID]channelruntime.RetentionApplyResult{
		id: {ChannelID: id, ThroughSeq: 2, LocalRetentionThroughSeq: 2, PhysicalRetentionThroughSeq: 2, DeletedThroughSeq: 2, Deleted: 2},
	}

	result, err := node.RunChannelRetentionGCOnce(context.Background())
	if err != nil {
		t.Fatalf("RunChannelRetentionGCOnce() error = %v", err)
	}
	if result.AdvancedChannels != 1 || result.AppliedChannels != 1 || result.TrimmedChannels != 1 || result.DeletedMessages != 2 || result.Errors != 0 {
		t.Fatalf("result = %#v, want Advanced=1 Applied=1 Trimmed=1 Deleted=2 Errors=0", result)
	}
	if runtime.applyCalls != 1 || runtime.lastApply.ThroughSeq != 2 {
		t.Fatalf("applyCalls=%d lastApply=%#v, want 1 call with ThroughSeq=2", runtime.applyCalls, runtime.lastApply)
	}
	meta, err := node.GetChannelRuntimeMeta(context.Background(), id.ID, int64(id.Type))
	if err != nil || meta.RetentionThroughSeq != 2 {
		t.Fatalf("GetChannelRuntimeMeta() = %#v, %v; want RetentionThroughSeq=2", meta, err)
	}
}

func TestChannelRetentionGCOnceMaxAgeClampsToMinISRAndSkipsFollowerOrFenced(t *testing.T) {
	now := time.Date(2026, 6, 2, 12, 0, 0, 0, time.UTC)
	node, runtime := newChannelRetentionGCNodeWithConfig(t, func(cfg *Config) {
		cfg.ChannelRetention.MaxAge = 24 * time.Hour
		cfg.ChannelRetention.PhysicalGCEnabled = false
	})
	node.channelRetentionNow = func() time.Time { return now }

	clampedID := channelruntime.ChannelID{ID: "retention-clamped", Type: 1}
	seedChannelRetentionWithTimes(t, node, clampedID, 1, []int64{
		now.Add(-48 * time.Hour).UnixMilli(),
		now.Add(-36 * time.Hour).UnixMilli(),
		now.Add(-25 * time.Hour).UnixMilli(),
	}, nil)

	followerID := channelruntime.ChannelID{ID: "retention-follower", Type: 1}
	seedChannelRetentionWithTimes(t, node, followerID, 10, []int64{
		now.Add(-48 * time.Hour).UnixMilli(),
	}, func(m *metadb.ChannelRuntimeMeta) {
		m.Replicas = []uint64{node.NodeID(), 2}
		m.ISR = []uint64{node.NodeID(), 2}
		m.Leader = 2
	})

	fencedID := channelruntime.ChannelID{ID: "retention-fenced", Type: 1}
	seedChannelRetentionWithTimes(t, node, fencedID, 20, []int64{
		now.Add(-48 * time.Hour).UnixMilli(),
	}, func(m *metadb.ChannelRuntimeMeta) {
		m.WriteFenceToken = "migration-fence"
		m.WriteFenceVersion = 1
		m.WriteFenceReason = 1
		m.WriteFenceUntilMS = now.Add(time.Hour).UnixMilli()
	})

	runtime.views = map[channelruntime.ChannelID]channelruntime.RetentionView{
		clampedID:  {ChannelID: clampedID, Role: channelruntime.RoleLeader, Leader: channelruntime.NodeID(node.NodeID()), HW: 3, MinISRMatchOffset: 1},
		followerID: {ChannelID: followerID, Role: channelruntime.RoleFollower, Leader: 2, HW: 1, MinISRMatchOffset: 1},
		fencedID:   {ChannelID: fencedID, Role: channelruntime.RoleLeader, Leader: channelruntime.NodeID(node.NodeID()), HW: 1, MinISRMatchOffset: 1},
	}

	result, err := node.RunChannelRetentionGCOnce(context.Background())
	if err != nil {
		t.Fatalf("RunChannelRetentionGCOnce() error = %v", err)
	}
	if result.ScannedChannels != 3 || result.AdvancedChannels != 1 || result.AppliedChannels != 0 || result.Errors != 0 {
		t.Fatalf("result = %#v, want Scanned=3 Advanced=1 Applied=0 Errors=0", result)
	}

	clampedMeta, err := node.GetChannelRuntimeMeta(context.Background(), clampedID.ID, int64(clampedID.Type))
	if err != nil || clampedMeta.RetentionThroughSeq != 1 {
		t.Fatalf("clamped meta = %#v, %v; want RetentionThroughSeq=1", clampedMeta, err)
	}
	followerMeta, err := node.GetChannelRuntimeMeta(context.Background(), followerID.ID, int64(followerID.Type))
	if err != nil || followerMeta.RetentionThroughSeq != 0 {
		t.Fatalf("follower meta = %#v, %v; want RetentionThroughSeq=0", followerMeta, err)
	}
	fencedMeta, err := node.GetChannelRuntimeMeta(context.Background(), fencedID.ID, int64(fencedID.Type))
	if err != nil || fencedMeta.RetentionThroughSeq != 0 {
		t.Fatalf("fenced meta = %#v, %v; want RetentionThroughSeq=0", fencedMeta, err)
	}
}

func TestChannelRetentionLoopLogsWarningWhenMaxAgeEnabledWithoutPhysicalGC(t *testing.T) {
	logger := &capturingRetentionLogger{}
	_, _ = newChannelRetentionGCNodeWithConfig(t, func(cfg *Config) {
		cfg.Logger = logger
		cfg.ChannelRetention.MaxAge = time.Hour
		cfg.ChannelRetention.PhysicalGCEnabled = false
		cfg.ChannelRetention.ScanInterval = time.Hour
	})

	if !logger.hasWarnEvent("pkg.cluster.channel_retention.physical_gc_disabled") {
		t.Fatalf("expected WARN log with event pkg.cluster.channel_retention.physical_gc_disabled, got entries=%#v", logger.snapshot())
	}
}

func newChannelRetentionGCNodeWithConfig(t *testing.T, mutate func(*Config)) (*Node, *recordingRetentionChannelService) {
	t.Helper()
	cfg := Config{
		NodeID:     1,
		ListenAddr: freeTCPAddr(t),
		DataDir:    t.TempDir(),
	}
	cfg.Control.ClusterID = "cluster-integration-single"
	cfg.Slots.InitialSlotCount = 1
	cfg.Slots.HashSlotCount = 4
	cfg.Slots.ReplicaCount = 1
	cfg.Channel.TickInterval = time.Millisecond
	if mutate != nil {
		mutate(&cfg)
	}
	node, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	t.Cleanup(func() { stopNodes(t, node) })
	createdDefaultChannels, err := node.ensureDefaultRuntime()
	if err != nil {
		t.Fatalf("ensureDefaultRuntime() error = %v", err)
	}
	if !createdDefaultChannels || node.channels == nil {
		t.Fatal("ensureDefaultRuntime() did not create the default Channel service")
	}
	defaultChannels := node.channels
	runtime := &recordingRetentionChannelService{}
	node.channels = runtime
	if err := defaultChannels.Close(); err != nil {
		t.Fatalf("close default Channel service before test override: %v", err)
	}
	startNode(t, node)
	return node, runtime
}

func seedChannelRetentionWithTimes(t *testing.T, node *Node, id channelruntime.ChannelID, firstMessageID uint64, timestampsMS []int64, mutateMeta func(*metadb.ChannelRuntimeMeta)) {
	t.Helper()
	cs, err := node.defaultChannelStore.ChannelStore(channelruntime.ChannelKeyForID(id), id)
	if err != nil {
		t.Fatalf("ChannelStore() error = %v", err)
	}
	defer func() { _ = cs.Close() }()
	records := make([]channelruntime.Record, 0, len(timestampsMS))
	for i, ts := range timestampsMS {
		records = append(records, channelruntime.Record{
			ID:                firstMessageID + uint64(i),
			ServerTimestampMS: ts,
			Payload:           []byte{byte(i + 1)},
			SizeBytes:         1,
		})
	}
	if _, err := cs.AppendLeader(context.Background(), channelstore.AppendLeaderRequest{Records: records}); err != nil {
		t.Fatalf("AppendLeader() error = %v", err)
	}
	route := waitRouteKeyLeaderReady(t, node, id.ID)
	meta := metadb.ChannelRuntimeMeta{
		ChannelID:       id.ID,
		ChannelType:     int64(id.Type),
		ChannelEpoch:    1,
		LeaderEpoch:     1,
		RouteGeneration: 1,
		Replicas:        []uint64{node.NodeID()},
		ISR:             []uint64{node.NodeID()},
		Leader:          node.NodeID(),
		MinISR:          1,
		Status:          uint8(channelruntime.StatusActive),
	}
	if mutateMeta != nil {
		mutateMeta(&meta)
	}
	if err := node.defaultSlotMetaDB.ForHashSlot(route.HashSlot).UpsertChannelRuntimeMeta(context.Background(), meta); err != nil {
		t.Fatalf("UpsertChannelRuntimeMeta() error = %v", err)
	}
}

type capturingRetentionLogger struct {
	wklog.Logger
	mu      sync.Mutex
	entries []migrationDiagnosticEntry
}

func (l *capturingRetentionLogger) Named(string) wklog.Logger        { return l }
func (l *capturingRetentionLogger) With(...wklog.Field) wklog.Logger { return l }
func (l *capturingRetentionLogger) Debug(string, ...wklog.Field)     {}
func (l *capturingRetentionLogger) Info(string, ...wklog.Field)      {}
func (l *capturingRetentionLogger) Error(string, ...wklog.Field)     {}
func (l *capturingRetentionLogger) Warn(_ string, fields ...wklog.Field) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := migrationDiagnosticEntry{level: "warn", fields: make(map[string]any, len(fields))}
	for _, field := range fields {
		entry.fields[field.Key] = field.Value
	}
	l.entries = append(l.entries, entry)
}

func (l *capturingRetentionLogger) hasWarnEvent(event string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, entry := range l.entries {
		if entry.level == "warn" && entry.fields["event"] == event {
			return true
		}
	}
	return false
}

func (l *capturingRetentionLogger) snapshot() []migrationDiagnosticEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]migrationDiagnosticEntry, len(l.entries))
	copy(out, l.entries)
	return out
}
