package cluster

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
	"github.com/WuKongIM/WuKongIM/pkg/controller"
	"github.com/WuKongIM/WuKongIM/pkg/controller/state"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

type trackingSlotSummaryRuntime struct {
	summary      multiraft.LeaderSummary
	summaryErr   error
	status       multiraft.Status
	statusErr    error
	summaryCalls atomic.Int64
	statusCalls  atomic.Int64
}

func (r *trackingSlotSummaryRuntime) LeaderSummary(multiraft.SlotID) (multiraft.LeaderSummary, error) {
	r.summaryCalls.Add(1)
	return r.summary, r.summaryErr
}

func (r *trackingSlotSummaryRuntime) Status(multiraft.SlotID) (multiraft.Status, error) {
	r.statusCalls.Add(1)
	return r.status, r.statusErr
}

func newPresenceFenceTestNode(t testing.TB, runtime slotStatusRuntime) (*Node, controller.PresenceGeneration) {
	t.Helper()
	n := &Node{cfg: Config{NodeID: 1}, router: routing.NewRouter(), presenceBoot: 123}
	n.started.Store(true)
	if err := n.EnablePresenceProtocol(1); err != nil {
		t.Fatal(err)
	}
	snap := nodeControlSnapshot()
	snap.HashSlots.Count = 256
	snap.HashSlots.Ranges[0].To = 255
	if err := n.router.UpdateControlSnapshot(snap); err != nil {
		t.Fatal(err)
	}
	n.router.UpdateSlotLeaders([]routing.SlotStatus{{SlotID: 1, Leader: 1, LeaderTerm: 7}})
	route, err := n.RouteHashSlot(10)
	if err != nil {
		t.Fatal(err)
	}
	claim := controller.PresenceGeneration{
		Fence: controller.PresenceFence{
			HashSlot:     10,
			SlotID:       route.SlotID,
			LeaderNodeID: 1,
			LeaderTerm:   7,
			ConfigEpoch:  route.ConfigEpoch,
		},
		OwnerSetEpoch:    10,
		ServingBoot:      123,
		Generation:       12,
		AppliedRaftIndex: 12,
	}
	n.slotStatusRuntime = runtime
	snap.Presence = &state.PresenceState{
		RosterRevision: 10,
		OwnerSet: controller.PresenceOwnerSet{
			Epoch:  10,
			Owners: []controller.PresenceOwner{{NodeID: 1, Addr: "node-1", JoinState: controller.NodeJoinStateActive, CapabilityGeneration: 123}},
		},
		Generations: []controller.PresenceGeneration{claim},
	}
	snap.PresenceRosterCurrent = true
	n.publishPresenceSnapshot(snap)
	return n, claim
}

func TestCheckPresenceGenerationPrefersLeaderSummaryAndEnforcesAllFenceFailures(t *testing.T) {
	rt := &trackingSlotSummaryRuntime{
		summary: multiraft.LeaderSummary{
			SlotID:   1,
			NodeID:   1,
			LeaderID: 1,
			Term:     7,
			Role:     multiraft.RoleLeader,
		},
	}
	n, claim := newPresenceFenceTestNode(t, rt)

	if err := n.CheckPresenceGeneration(claim); err != nil {
		t.Fatalf("CheckPresenceGeneration(valid) err = %v", err)
	}
	if rt.summaryCalls.Load() != 1 || rt.statusCalls.Load() != 0 {
		t.Fatalf("calls = (summary:%d, status:%d), want (1, 0)", rt.summaryCalls.Load(), rt.statusCalls.Load())
	}

	// Failure mode 1: mismatched local NodeID in summary must fail closed.
	rt.summary.NodeID = 2
	if err := n.CheckPresenceGeneration(claim); !errors.Is(err, controller.ErrPresenceGenerationNotReady) {
		t.Fatalf("wrong NodeID err = %v, want ErrPresenceGenerationNotReady", err)
	}
	rt.summary.NodeID = 1

	// Failure mode 2: LeaderID != NodeID must fail closed.
	rt.summary.LeaderID = 2
	if err := n.CheckPresenceGeneration(claim); !errors.Is(err, controller.ErrPresenceGenerationNotReady) {
		t.Fatalf("wrong LeaderID err = %v, want ErrPresenceGenerationNotReady", err)
	}
	rt.summary.LeaderID = 1

	// Failure mode 3: mismatched Term must fail closed.
	rt.summary.Term = 8
	if err := n.CheckPresenceGeneration(claim); !errors.Is(err, controller.ErrPresenceGenerationNotReady) {
		t.Fatalf("wrong Term err = %v, want ErrPresenceGenerationNotReady", err)
	}
	rt.summary.Term = 7

	// Failure mode 4: non-leader Role must fail closed.
	rt.summary.Role = multiraft.RoleFollower
	if err := n.CheckPresenceGeneration(claim); !errors.Is(err, controller.ErrPresenceGenerationNotReady) {
		t.Fatalf("wrong Role err = %v, want ErrPresenceGenerationNotReady", err)
	}
	rt.summary.Role = multiraft.RoleLeader

	// Failure mode 5: LeaderSummary error must propagate without calling Status.
	rt.summaryErr = multiraft.ErrSlotNotFound
	if err := n.CheckPresenceGeneration(claim); !errors.Is(err, multiraft.ErrSlotNotFound) {
		t.Fatalf("summary err = %v, want ErrSlotNotFound", err)
	}
	if rt.statusCalls.Load() != 0 {
		t.Fatalf("statusCalls = %d, want 0", rt.statusCalls.Load())
	}
}

func TestSlotStatusHandlerAndWriteProbePreferLeaderSummary(t *testing.T) {
	rt := &trackingSlotSummaryRuntime{
		summary: multiraft.LeaderSummary{
			SlotID:   1,
			NodeID:   1,
			LeaderID: 1,
			Term:     7,
			Role:     multiraft.RoleLeader,
		},
	}
	req, err := encodeSlotStatusRequest([]uint32{1})
	if err != nil {
		t.Fatalf("encodeSlotStatusRequest err = %v", err)
	}
	resp, err := (slotStatusHandler{runtime: rt}).HandleRPC(context.Background(), req)
	if err != nil {
		t.Fatalf("slotStatusHandler.HandleRPC err = %v", err)
	}
	statuses, err := decodeSlotStatusResponse(resp)
	if err != nil || len(statuses) != 1 || statuses[0].SlotID != 1 || statuses[0].Leader != 1 || statuses[0].LeaderTerm != 7 {
		t.Fatalf("decoded statuses = %+v, err = %v", statuses, err)
	}
	if rt.summaryCalls.Load() != 1 || rt.statusCalls.Load() != 0 {
		t.Fatalf("slotStatusHandler calls = (summary:%d, status:%d), want (1, 0)", rt.summaryCalls.Load(), rt.statusCalls.Load())
	}

	n := &Node{cfg: Config{NodeID: 1}}
	plan := writeProbeStatusPlan{
		localAssignedSlotIDs: []uint32{1},
		slotLeaders:          map[uint32]uint64{1: 1},
		slotLeaderTerms:      map[uint32]uint64{1: 7},
		localStatusRuntime:   rt,
	}
	if err := n.validateWriteProbeSlotStatuses(context.Background(), plan); err != nil {
		t.Fatalf("validateWriteProbeSlotStatuses err = %v", err)
	}
	if rt.summaryCalls.Load() != 2 || rt.statusCalls.Load() != 0 {
		t.Fatalf("writeProbe calls = (summary:%d, status:%d), want (2, 0)", rt.summaryCalls.Load(), rt.statusCalls.Load())
	}
}

func BenchmarkCheckPresenceGenerationHotPath(b *testing.B) {
	rt := &trackingSlotSummaryRuntime{
		summary: multiraft.LeaderSummary{
			SlotID:   1,
			NodeID:   1,
			LeaderID: 1,
			Term:     7,
			Role:     multiraft.RoleLeader,
		},
		status: multiraft.Status{
			SlotID:   1,
			NodeID:   1,
			LeaderID: 1,
			Term:     7,
			Role:     multiraft.RoleLeader,
		},
	}
	n, claim := newPresenceFenceTestNode(b, rt)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := n.CheckPresenceGeneration(claim); err != nil {
			b.Fatal(err)
		}
	}
}
