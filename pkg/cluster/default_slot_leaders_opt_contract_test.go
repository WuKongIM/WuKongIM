package cluster

import (
	"reflect"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/slots"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

type stubSlotSummaryReader struct {
	summaries map[multiraft.SlotID]multiraft.LeaderSummary
}

func (r *stubSlotSummaryReader) Status(id multiraft.SlotID) (multiraft.Status, error) {
	s, ok := r.summaries[id]
	if !ok {
		return multiraft.Status{}, multiraft.ErrSlotNotFound
	}
	return multiraft.Status{SlotID: s.SlotID, LeaderID: s.LeaderID, Term: s.Term}, nil
}

func (r *stubSlotSummaryReader) LeaderSummary(id multiraft.SlotID) (multiraft.LeaderSummary, error) {
	s, ok := r.summaries[id]
	if !ok {
		return multiraft.LeaderSummary{}, multiraft.ErrSlotNotFound
	}
	return s, nil
}

func TestDefaultSlotLeaderRefreshScratchParityAndZeroAlloc(t *testing.T) {
	assignmentsFull := []control.SlotAssignment{
		{SlotID: 0, DesiredPeers: []uint64{1}},
		{SlotID: 1, DesiredPeers: []uint64{1, 2, 3}},
		{SlotID: 2, DesiredPeers: []uint64{2, 3}},
		{SlotID: 3, DesiredPeers: []uint64{1, 3}},
	}
	assignmentsShrunk := []control.SlotAssignment{
		{SlotID: 1, DesiredPeers: []uint64{1, 2}},
	}

	var scratch defaultSlotLeaderRefreshScratch
	slotIDs, localIDs := defaultSlotReadinessInputsInto(scratch.slotIDs[:0], scratch.localAssignedSlotIDs[:0], assignmentsFull, 1)
	scratch.slotIDs, scratch.localAssignedSlotIDs = slotIDs, localIDs
	wantSlotIDs, wantLocalIDs := defaultSlotReadinessInputs(assignmentsFull, 1)
	if !reflect.DeepEqual(slotIDs, wantSlotIDs) || !reflect.DeepEqual(localIDs, wantLocalIDs) {
		t.Fatalf("full inputs = (%v, %v), want (%v, %v)", slotIDs, localIDs, wantSlotIDs, wantLocalIDs)
	}

	// Shrinking assignments must not leak stale tail elements.
	slotIDs, localIDs = defaultSlotReadinessInputsInto(scratch.slotIDs[:0], scratch.localAssignedSlotIDs[:0], assignmentsShrunk, 1)
	scratch.slotIDs, scratch.localAssignedSlotIDs = slotIDs, localIDs
	if !reflect.DeepEqual(slotIDs, []uint32{1}) || !reflect.DeepEqual(localIDs, []uint32{1}) {
		t.Fatalf("shrunk inputs = (%v, %v), want ([1], [1])", slotIDs, localIDs)
	}

	// Node-level steady-state refresh must publish transitions and allocate 0 times when unchanged.
	reader := &stubSlotSummaryReader{
		summaries: map[multiraft.SlotID]multiraft.LeaderSummary{
			1: {SlotID: 1, LeaderID: 1, Term: 2},
			2: {SlotID: 2, LeaderID: 2, Term: 2},
			3: {SlotID: 3, LeaderID: 3, Term: 2},
		},
	}
	router := routing.NewRouter()
	if err := router.UpdateControlSnapshot(control.Snapshot{
		Revision: 10,
		Nodes: []control.Node{
			{NodeID: 1, Addr: "127.0.0.1:1", Roles: []control.Role{control.RoleData}},
			{NodeID: 2, Addr: "127.0.0.1:2", Roles: []control.Role{control.RoleData}},
			{NodeID: 3, Addr: "127.0.0.1:3", Roles: []control.Role{control.RoleData}},
		},
		Slots: assignmentsFull[1:],
		HashSlots: control.HashSlotTable{
			Count: 256,
			Ranges: []control.HashSlotRange{
				{From: 0, To: 84, SlotID: 1},
				{From: 85, To: 169, SlotID: 2},
				{From: 170, To: 255, SlotID: 3},
			},
		},
	}); err != nil {
		t.Fatalf("UpdateControlSnapshot() error = %v", err)
	}
	node := &Node{
		cfg:    Config{NodeID: 1},
		router: router,
		controlSnapshot: control.Snapshot{
			Revision: 10,
			Slots:    assignmentsFull[1:],
		},
		snapshot: Snapshot{StateRevision: 10},
	}

	runTick := func() {
		scratch.slotIDs, scratch.localAssignedSlotIDs = defaultSlotReadinessInputsInto(
			scratch.slotIDs[:0], scratch.localAssignedSlotIDs[:0], node.controlSnapshot.Slots, node.cfg.NodeID,
		)
		scratch.statuses = defaultSlotStatusesInto(scratch.statuses[:0], reader, scratch.slotIDs)
		node.updateDefaultSlotsReady(node.controlSnapshot.Revision, localAssignedSlotsReady(scratch.localAssignedSlotIDs, scratch.statuses))
		scratch.routingStatuses = routingSlotStatusesInto(scratch.routingStatuses[:0], scratch.statuses)
		node.updateRouteAuthoritySlotLeaders(scratch.routingStatuses)
	}

	// Initial refresh publishes leaders and marks SlotsReady.
	runTick()
	if !node.snapshot.SlotsReady {
		t.Fatal("expected SlotsReady=true after initial refresh")
	}
	table := node.router.Table()
	if table.SlotLeaders[1] != 1 || table.SlotLeaders[2] != 2 || table.SlotLeaders[3] != 3 {
		t.Fatalf("unexpected SlotLeaders after initial refresh: %+v", table.SlotLeaders)
	}

	// Steady-state unchanged refresh must allocate 0 times.
	allocs := testing.AllocsPerRun(100, runTick)
	if allocs != 0 {
		t.Fatalf("steady-state slot leader refresh allocs = %.1f, want 0", allocs)
	}

	// Leader change must still publish immediately.
	reader.summaries[2] = multiraft.LeaderSummary{SlotID: 2, LeaderID: 3, Term: 3}
	runTick()
	table = node.router.Table()
	if table.SlotLeaders[2] != 3 || table.SlotLeaderTerms[2] != 3 {
		t.Fatalf("leader change not published: leader=%d term=%d", table.SlotLeaders[2], table.SlotLeaderTerms[2])
	}
	_ = slots.Status{}
}
