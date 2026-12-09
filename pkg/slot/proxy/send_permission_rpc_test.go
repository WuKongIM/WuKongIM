package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/observability/rpctrace"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
	"github.com/stretchr/testify/require"
)

// Failure cases: distinct remote Slots on one node must share an envelope;
// origin replicas must not supply facts, each Slot needs a fresh barrier, and
// a failed barrier must not become an allow or poison another Slot's result.
// Malformed/oversized/duplicate replies must fail closed, not shorten alignment.
func TestSendPermissionNodeBatchAndFreshBarriers(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()
	remoteCluster := &sendPermissionTestCluster{node: 2}
	remote := New(remoteCluster, db)
	originCluster := &sendPermissionTestCluster{node: 1, remote: remote}
	origin := New(originCluster, db)
	wb := db.NewWriteBatch()
	_, err = wb.ApplySendBan(1, metadb.SendBanMutation{UID: "u", SendBan: 1})
	require.NoError(t, err)
	require.NoError(t, wb.UpsertChannel(2, metadb.Channel{ChannelID: "g", ChannelType: 2, SendBan: 1}))
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())
	reads := []PermissionMetadataRead{{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"}, {Kind: PermissionMetadataReadChannel, ChannelID: "g", ChannelType: 2}}
	for i := 1; i <= 2; i++ {
		out := origin.ReadSendPermissionMetadataBatch(context.Background(), reads)
		require.Len(t, out, 2)
		require.NoError(t, out[0].Err)
		require.NoError(t, out[1].Err)
		require.True(t, out[0].Found)
		require.EqualValues(t, 1, out[0].UserPolicy.SendBan)
		require.True(t, out[1].Found)
		require.EqualValues(t, 1, out[1].Channel.SendBan)
		require.EqualValues(t, i, originCluster.calls.Load())
		require.EqualValues(t, i*2, remoteCluster.barriers.Load())
	}
	remoteCluster.failSlot = 1
	out := origin.ReadSendPermissionMetadataBatch(context.Background(), reads)
	require.Error(t, out[0].Err)
	require.NoError(t, out[1].Err)
	require.EqualValues(t, 1, out[1].Channel.SendBan)
	remoteCluster.failSlot = 0
	out = remote.ReadSendPermissionMetadataBatch(context.Background(), reads)
	require.NoError(t, out[0].Err)
	require.EqualValues(t, 0, remoteCluster.calls.Load())
	originCluster.truncate = true
	out = origin.ReadSendPermissionMetadataBatch(context.Background(), reads)
	require.Len(t, out, 2)
	require.Error(t, out[0].Err)
	require.Error(t, out[1].Err)
}

func TestSendPermissionRPCRejectsUnboundedInput(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()
	s := New(&sendPermissionTestCluster{node: 2}, db)
	for _, raw := range []string{`{}`, `{"format":2,"groups":[]}`, strings.Repeat("x", (1<<20)+1)} {
		_, err := s.handleSendPermissionRPC(context.Background(), []byte(raw))
		require.Error(t, err)
	}
	out := s.ReadSendPermissionMetadataBatch(context.Background(), make([]PermissionMetadataRead, 4097))
	require.Len(t, out, 4097)
	require.Error(t, out[0].Err)
}

type sendPermissionTestCluster struct {
	admitted        atomic.Int64
	checkAdmission  bool
	admissionErr    error
	node            multiraft.NodeID
	remote          *Store
	calls, barriers atomic.Int64
	failSlot        multiraft.SlotID
	truncate        bool
}

func (c *sendPermissionTestCluster) SlotIDs() []multiraft.SlotID { return []multiraft.SlotID{1, 2} }
func (c *sendPermissionTestCluster) SlotForKey(k string) multiraft.SlotID {
	if k == "u" {
		return 1
	}
	return 2
}
func (c *sendPermissionTestCluster) HashSlotForKey(k string) uint16 { return uint16(c.SlotForKey(k)) }
func (c *sendPermissionTestCluster) HashSlotsOf(s multiraft.SlotID) []uint16 {
	return []uint16{uint16(s)}
}
func (c *sendPermissionTestCluster) HashSlotTableVersion() uint64 { return 1 }
func (c *sendPermissionTestCluster) LeaderOf(multiraft.SlotID) (multiraft.NodeID, error) {
	return 2, nil
}
func (c *sendPermissionTestCluster) IsLocal(n multiraft.NodeID) bool { return c.node == n }
func (c *sendPermissionTestCluster) PeersForSlot(multiraft.SlotID) []multiraft.NodeID {
	return []multiraft.NodeID{2}
}
func (c *sendPermissionTestCluster) RPCService(ctx context.Context, n multiraft.NodeID, s multiraft.SlotID, id uint8, p []byte) ([]byte, error) {
	c.calls.Add(1)
	if c.truncate {
		return []byte(`{"format":1,"groups":[]}`), nil
	}
	return c.remote.handleSendPermissionRPC(ctx, p)
}
func (c *sendPermissionTestCluster) ReadSlotBarrier(_ context.Context, s multiraft.SlotID) error {
	if c.checkAdmission && c.admitted.Load() == 0 {
		return errors.New("unfenced read")
	}
	c.barriers.Add(1)
	if c.failSlot == s {
		return errors.New("no quorum")
	}
	return nil
}

func (c *sendPermissionTestCluster) SendPermissionRoutes(keys []string) []SendPermissionRoute {
	out := make([]SendPermissionRoute, len(keys))
	for i, k := range keys {
		out[i] = SendPermissionRoute{HashSlot: c.HashSlotForKey(k), LocalAuthorityEpoch: 1, Fence: SendPermissionFence{SlotID: uint64(c.SlotForKey(k)), LeaderNodeID: 2, LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1}}
	}
	return out
}

func TestSendPermissionReplyRequiresFactTypeAndIdentity(t *testing.T) {
	fence := SendPermissionFence{SlotID: 1, LeaderNodeID: 2}
	q := sendPermissionRequest{Format: 1, Groups: []sendPermissionGroup{{Fence: fence, Reads: []sendPermissionRead{{Index: 0, Read: PermissionMetadataRead{Kind: PermissionMetadataReadChannel, ChannelID: "g", ChannelType: 2}}}}}}
	r := sendPermissionReply{Format: 1, Groups: []sendPermissionGroupReply{{Fence: fence, Status: "ok", Results: []sendPermissionValue{{Index: 0, Kind: PermissionMetadataReadChannel, Fact: metadb.PermissionFact{Found: true, Channel: metadb.Channel{ChannelID: "wrong", ChannelType: 2}}}}}}}
	require.Error(t, validateSendPermissionReply(q, r))
	r.Groups[0].Results[0].Fact.Channel.ChannelID = "g"
	require.NoError(t, validateSendPermissionReply(q, r))
	r.Groups[0].Results[0].Kind = PermissionMetadataReadUserSendPolicy
	require.Error(t, validateSendPermissionReply(q, r))
}

func TestSendPermissionMaintenanceAdmissionIsHeldAndReleased(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()
	c := &sendPermissionTestCluster{node: 2, checkAdmission: true}
	s := New(c, db)
	reads := []PermissionMetadataRead{{Kind: PermissionMetadataReadUserSendPolicy, UID: "u"}}
	out := s.ReadSendPermissionMetadataBatch(context.Background(), reads)
	require.NoError(t, out[0].Err)
	require.Zero(t, c.admitted.Load())
	require.EqualValues(t, 1, c.barriers.Load())
	c.admissionErr = errors.New("maintenance")
	out = s.ReadSendPermissionMetadataBatch(context.Background(), reads)
	require.Error(t, out[0].Err)
	require.EqualValues(t, 1, c.barriers.Load())
	require.Zero(t, c.admitted.Load())
}

func (c *sendPermissionTestCluster) AcquireSendPermissionRead(context.Context) (func(), error) {
	if c.admissionErr != nil {
		return nil, c.admissionErr
	}
	c.admitted.Add(1)
	return func() { c.admitted.Add(-1) }, nil
}

// Malformed envelopes below capacity must release their execution permit.
// Real saturation and rejection before decoding are covered by the bounded-wait
// integration test, which fills the queue with actual concurrent callers.
func TestSendPermissionMalformedEnvelopeReleasesPermit(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()
	s := New(&sendPermissionTestCluster{node: 2}, db)
	_, err = s.handleSendPermissionRPC(context.Background(), []byte("invalid JSON"))
	require.Error(t, err)
	require.Zero(t, s.permissionInflight.Load())
}

type sendPermissionBatchCluster struct {
	mu             sync.Mutex
	node           multiraft.NodeID
	remote         *Store
	admitted       atomic.Int64
	admissionCalls atomic.Int64
	routeCalls     atomic.Int64
	singleBarriers atomic.Int64
	batchBarriers  atomic.Int64
	lastBatchSlots []multiraft.SlotID
	slotEpochs     map[multiraft.SlotID]uint64
	failSlots      map[multiraft.SlotID]error
	onBatchBarrier func()
}

func (c *sendPermissionBatchCluster) SlotIDs() []multiraft.SlotID {
	return []multiraft.SlotID{1, 2, 3, 4}
}
func (c *sendPermissionBatchCluster) SlotForKey(k string) multiraft.SlotID {
	switch {
	case strings.HasPrefix(k, "s1-"):
		return 1
	case strings.HasPrefix(k, "s2-"):
		return 2
	case strings.HasPrefix(k, "s3-"):
		return 3
	default:
		return 4
	}
}
func (c *sendPermissionBatchCluster) HashSlotForKey(k string) uint16 {
	return uint16(c.SlotForKey(k))
}
func (c *sendPermissionBatchCluster) HashSlotsOf(s multiraft.SlotID) []uint16 {
	return []uint16{uint16(s)}
}
func (c *sendPermissionBatchCluster) HashSlotTableVersion() uint64 { return 1 }
func (c *sendPermissionBatchCluster) LeaderOf(multiraft.SlotID) (multiraft.NodeID, error) {
	return 2, nil
}
func (c *sendPermissionBatchCluster) IsLocal(n multiraft.NodeID) bool { return c.node == n }
func (c *sendPermissionBatchCluster) PeersForSlot(multiraft.SlotID) []multiraft.NodeID {
	return []multiraft.NodeID{2}
}
func (c *sendPermissionBatchCluster) RPCService(ctx context.Context, _ multiraft.NodeID, _ multiraft.SlotID, _ uint8, p []byte) ([]byte, error) {
	return c.remote.handleSendPermissionRPC(ctx, p)
}
func (c *sendPermissionBatchCluster) AcquireSendPermissionRead(context.Context) (func(), error) {
	c.admissionCalls.Add(1)
	c.admitted.Add(1)
	return func() { c.admitted.Add(-1) }, nil
}
func (c *sendPermissionBatchCluster) SendPermissionRoutes(keys []string) []SendPermissionRoute {
	c.routeCalls.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]SendPermissionRoute, len(keys))
	for i, k := range keys {
		slot := c.SlotForKey(k)
		epoch := uint64(1)
		if c.slotEpochs != nil && c.slotEpochs[slot] != 0 {
			epoch = c.slotEpochs[slot]
		}
		out[i] = SendPermissionRoute{
			HashSlot:            uint16(slot),
			LocalAuthorityEpoch: epoch,
			Fence: SendPermissionFence{
				SlotID:        uint64(slot),
				LeaderNodeID:  2,
				LeaderTerm:    1,
				ConfigEpoch:   1,
				RouteRevision: 1,
			},
		}
	}
	return out
}
func (c *sendPermissionBatchCluster) ReadSlotBarrier(_ context.Context, slot multiraft.SlotID) error {
	c.singleBarriers.Add(1)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.failSlots[slot]
}
func (c *sendPermissionBatchCluster) ReadSlotBarriers(_ context.Context, slots []multiraft.SlotID) []error {
	if c.admitted.Load() == 0 {
		errs := make([]error, len(slots))
		for i := range errs {
			errs[i] = errors.New("unfenced batch read")
		}
		return errs
	}
	c.batchBarriers.Add(1)
	c.mu.Lock()
	c.lastBatchSlots = append([]multiraft.SlotID(nil), slots...)
	after := c.onBatchBarrier
	errs := make([]error, len(slots))
	for i, s := range slots {
		errs[i] = c.failSlots[s]
	}
	c.mu.Unlock()
	if after != nil {
		after()
	}
	return errs
}

type recordingSendPermissionObserver struct {
	mu     sync.Mutex
	stages map[string]int
}

func (o *recordingSendPermissionObserver) ObserveSendPermissionStage(stage, _ string, _ time.Duration) {
	o.mu.Lock()
	if o.stages == nil {
		o.stages = make(map[string]int)
	}
	o.stages[stage]++
	o.mu.Unlock()
}
func (*recordingSendPermissionObserver) ObserveSendPermissionCount(string, int) {}
func (*recordingSendPermissionObserver) ObserveSendPermissionInflight(int)      {}

func TestSendPermissionServeAdmittedBatchesReadSlotBarriersAndSnapshot(t *testing.T) {
	db, err := metadb.Open(t.TempDir())
	require.NoError(t, err)
	defer db.Close()

	wb := db.NewWriteBatch()
	for slot := 1; slot <= 4; slot++ {
		uid := fmt.Sprintf("s%d-u", slot)
		_, err = wb.ApplySendBan(metadb.HashSlot(slot), metadb.SendBanMutation{UID: uid, SendBan: 1})
		require.NoError(t, err)
	}
	require.NoError(t, wb.Commit())
	require.NoError(t, wb.Close())

	observer := &recordingSendPermissionObserver{}
	servingCluster := &sendPermissionBatchCluster{node: 2}
	serving := New(servingCluster, db)
	serving.SetSendPermissionObserver(observer)
	originCluster := &sendPermissionBatchCluster{node: 1, remote: serving}
	origin := New(originCluster, db)
	t.Cleanup(origin.CloseSendPermissionReads)
	t.Cleanup(serving.CloseSendPermissionReads)

	reads := []PermissionMetadataRead{
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "s1-u"},
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "s2-u"},
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "s3-u"},
		{Kind: PermissionMetadataReadUserSendPolicy, UID: "s4-u"},
	}

	// 1. Happy path across 4 Slots: 1 ReadSlotBarriers call (0 single calls),
	// 1 admission, 2 receiver SendPermissionRoutes calls (pre + post), 4 barrier
	// and 4 snapshot stage observations.
	out := origin.ReadSendPermissionMetadataBatch(context.Background(), reads)
	require.Len(t, out, 4)
	for i, r := range out {
		require.NoError(t, r.Err, "slot %d", i+1)
		require.True(t, r.Found)
		require.EqualValues(t, 1, r.UserPolicy.SendBan)
	}
	require.EqualValues(t, 0, servingCluster.singleBarriers.Load(), "multi-Slot envelope must use ReadSlotBarriers, not per-Slot ReadSlotBarrier")
	require.EqualValues(t, 1, servingCluster.batchBarriers.Load(), "multi-Slot envelope must issue one ReadSlotBarriers call")
	require.EqualValues(t, 1, servingCluster.admissionCalls.Load(), "multi-Slot envelope must share one maintenance admission")
	require.EqualValues(t, 2, servingCluster.routeCalls.Load(), "multi-Slot envelope must pre/post validate routes in two batched calls")
	require.Zero(t, servingCluster.admitted.Load())
	observer.mu.Lock()
	require.Equal(t, 4, observer.stages["barrier"])
	require.Equal(t, 4, observer.stages["snapshot"])
	observer.mu.Unlock()

	// 2. Partial barrier failure on Slot 2 must fail only Slot 2 while Slots 1, 3, 4 succeed.
	servingCluster.mu.Lock()
	servingCluster.failSlots = map[multiraft.SlotID]error{2: errors.New("no quorum")}
	servingCluster.mu.Unlock()
	out = origin.ReadSendPermissionMetadataBatch(context.Background(), reads)
	require.NoError(t, out[0].Err)
	require.Error(t, out[1].Err)
	require.NoError(t, out[2].Err)
	require.NoError(t, out[3].Err)

	// 3. Partial ABA local epoch bump on Slot 3 between pre- and post-validation
	// must reject ONLY Slot 3 as stale_route (triggering retry only for Slot 3).
	servingCluster.mu.Lock()
	servingCluster.failSlots = nil
	servingCluster.slotEpochs = map[multiraft.SlotID]uint64{1: 1, 2: 1, 3: 1, 4: 1}
	bumped := false
	servingCluster.onBatchBarrier = func() {
		servingCluster.mu.Lock()
		if !bumped {
			bumped = true
			servingCluster.slotEpochs[3] = 2
		}
		servingCluster.mu.Unlock()
	}
	servingCluster.mu.Unlock()
	servingCluster.batchBarriers.Store(0)
	servingCluster.singleBarriers.Store(0)
	out = origin.ReadSendPermissionMetadataBatch(context.Background(), reads)
	for i, r := range out {
		require.NoError(t, r.Err, "after single retry of slot 3, index %d must succeed", i)
		require.EqualValues(t, 1, r.UserPolicy.SendBan)
	}
	require.EqualValues(t, 1, servingCluster.batchBarriers.Load(), "initial 4-slot attempt uses ReadSlotBarriers")
	require.EqualValues(t, 1, servingCluster.singleBarriers.Load(), "retry must re-read ONLY stale Slot 3")

	// 4. All-groups barrier failure must never reach StagePermissionSnapshot.
	servingCluster.mu.Lock()
	servingCluster.onBatchBarrier = nil
	servingCluster.failSlots = map[multiraft.SlotID]error{
		1: context.Canceled, 2: context.Canceled, 3: context.Canceled, 4: context.Canceled,
	}
	servingCluster.mu.Unlock()
	recorder, err := rpctrace.NewRecorder(1)
	require.NoError(t, err)
	trace := recorder.Start(context.Background(), rpctrace.SideServer, uint16(sendPermissionRPCServiceID))
	req := sendPermissionRequest{Format: 1}
	for slot := 1; slot <= 4; slot++ {
		req.Groups = append(req.Groups, sendPermissionGroup{
			Fence: SendPermissionFence{SlotID: uint64(slot), LeaderNodeID: 2, LeaderTerm: 1, ConfigEpoch: 1, RouteRevision: 1},
			Reads: []sendPermissionRead{{Index: slot - 1, HashSlot: uint16(slot), Read: reads[slot-1]}},
		})
	}
	reply, err := serving.serveAdmittedSendPermissions(rpctrace.With(context.Background(), trace), req)
	require.NoError(t, err)
	for _, g := range reply.Groups {
		require.Equal(t, "unavailable", g.Status)
	}
	sample := trace.Finish(rpctrace.ResultError)
	for _, sp := range sample.Spans {
		require.NotEqual(t, rpctrace.StagePermissionSnapshot, sp.Stage, "failed barriers must never reach snapshot stage")
	}
}

func TestEstimateSendPermissionReadJSONBytesMatchesMarshalWithZeroAllocs(t *testing.T) {
	cases := []sendPermissionRead{
		{Index: 0, HashSlot: 0, Read: PermissionMetadataRead{Kind: PermissionMetadataReadUserSendPolicy, UID: "u1"}},
		{Index: 4095, HashSlot: 255, Read: PermissionMetadataRead{Kind: PermissionMetadataReadSubscriberContains, ChannelID: "group-abc-123", ChannelType: 2, UID: "user_999"}},
		{Index: 12, HashSlot: 7, Read: PermissionMetadataRead{Kind: PermissionMetadataReadChannel, ChannelID: "ch\"\\<>&\n\t\x00中文\u2028\u2029", ChannelType: 255, UID: "u\"test"}},
	}
	for i, tc := range cases {
		raw, err := json.Marshal(tc)
		require.NoError(t, err)
		est := estimateSendPermissionReadJSONBytes(tc)
		require.GreaterOrEqual(t, est, len(raw), "case %d estimate must never underestimate JSON bytes", i)
		if i < 2 {
			require.Equal(t, len(raw), est, "case %d ASCII estimate must match exact JSON length", i)
		}
	}
	allocs := testing.AllocsPerRun(100, func() {
		_ = estimateSendPermissionReadJSONBytes(cases[1])
	})
	require.Zero(t, allocs, "estimateSendPermissionReadJSONBytes must not allocate")
}
