package cluster

import (
	"context"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/routing"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// TestScalarLeaderMigrationAndWriteProbeOptContract defines all failure modes
// for scalar hash-slot leader checks, stack-backed migration hash-slot listing,
// and zero-clone write-probe status plans before implementation:
//  1. IsLocalLeaderHashSlot returns exact leader ownership and allocates 0/op
//     (no Route.Peers slice clone via RouteHashSlot).
//  2. captureWriteProbeStatusPlan shares immutable table.HashToSlot directly
//     and stores <=256 routeAuthorityEpochs inline (and >256 in overflow),
//     detecting ABA epoch mutations accurately in sameWriteProbeAuthority.
func TestScalarLeaderMigrationAndWriteProbeOptContract(t *testing.T) {
	t.Run("is_local_leader_hash_slot_zero_alloc", func(t *testing.T) {
		node := newStartedSlotProxyPortNode(t, &recordingProposer{})
		node.defaultSlotProposer = fixedUnitChannelMigrationSlotRuntime{localLeader: true}
		// Build a 256-slot table with multi-node peers so RouteHashSlot would
		// allocate a Peers slice clone while RouteAuthorityHashSlot stays 0 allocs.
		ctrlSnap := control.Snapshot{
			Revision:     12,
			ControllerID: 1,
			Nodes: []control.Node{
				{NodeID: 1, Addr: "127.0.0.1:1001", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
				{NodeID: 2, Addr: "127.0.0.1:1002", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
				{NodeID: 3, Addr: "127.0.0.1:1003", Roles: []control.Role{control.RoleData}, Status: control.NodeAlive},
			},
			Slots: []control.SlotAssignment{
				{SlotID: 1, DesiredPeers: []uint64{1, 2, 3}, ConfigEpoch: 2, PreferredLeader: 1},
				{SlotID: 2, DesiredPeers: []uint64{1, 2, 3}, ConfigEpoch: 2, PreferredLeader: 2},
			},
			HashSlots: control.HashSlotTable{
				Revision: 12,
				Count:    256,
				Ranges: []control.HashSlotRange{
					{From: 0, To: 127, SlotID: 1},
					{From: 128, To: 255, SlotID: 2},
				},
			},
		}
		if err := node.router.UpdateControlSnapshot(ctrlSnap); err != nil {
			t.Fatalf("UpdateControlSnapshot: %v", err)
		}
		node.router.UpdateSlotLeaders([]routing.SlotStatus{
			{SlotID: 1, Leader: 1, LeaderTerm: 4},
			{SlotID: 2, Leader: 2, LeaderTerm: 4},
		})
		node.mu.Lock()
		node.controlSnapshot = ctrlSnap
		node.snapshot.RoutesReady = true
		node.snapshot.SlotsReady = true
		node.snapshot.HashSlotCount = 256
		node.snapshot.StateRevision = ctrlSnap.Revision
		node.routeAuthorityEpochs = make(map[uint16]uint64, 256)
		for hs := uint16(0); hs < 256; hs++ {
			node.routeAuthorityEpochs[hs] = uint64(hs + 1)
		}
		node.mu.Unlock()

		ctx := context.Background()
		ok0, err := node.IsLocalLeaderHashSlot(ctx, metadb.HashSlot(0))
		if err != nil {
			t.Fatalf("IsLocalLeaderHashSlot(0): %v", err)
		}
		route0, err := node.RouteHashSlot(0)
		if err != nil {
			t.Fatalf("RouteHashSlot(0): %v", err)
		}
		if ok0 != node.defaultSlotProposer.IsLocalLeader(route0.SlotID) {
			t.Fatalf("IsLocalLeaderHashSlot(0) = %v, want %v", ok0, node.defaultSlotProposer.IsLocalLeader(route0.SlotID))
		}

		if !raceEnabled {
			allocs := testing.AllocsPerRun(200, func() {
				if _, err := node.IsLocalLeaderHashSlot(ctx, metadb.HashSlot(5)); err != nil {
					t.Fatalf("IsLocalLeaderHashSlot(5): %v", err)
				}
			})
			if allocs != 0 {
				t.Fatalf("IsLocalLeaderHashSlot allocs = %.1f/op, want 0", allocs)
			}
		}

		// captureWriteProbeStatusPlan must share immutable table.HashToSlot directly
		// and detect ABA epoch flips via inlineAuthorityEpochs without cloning.
		table := node.router.Table()
		plan1, err := node.captureWriteProbeStatusPlan()
		if err != nil {
			t.Fatalf("captureWriteProbeStatusPlan 1: %v", err)
		}
		if len(plan1.hashToSlot) != 256 || &plan1.hashToSlot[0] != &table.HashToSlot[0] {
			t.Fatal("captureWriteProbeStatusPlan cloned table.HashToSlot instead of sharing immutable slice")
		}
		if plan1.authorityEpochCount != 256 || len(plan1.overflowAuthorityEpochs) != 0 {
			t.Fatalf("expected inline authorityEpochs for 256 slots, got count=%d overflow=%d", plan1.authorityEpochCount, len(plan1.overflowAuthorityEpochs))
		}
		plan2, err := node.captureWriteProbeStatusPlan()
		if err != nil {
			t.Fatalf("captureWriteProbeStatusPlan 2: %v", err)
		}
		if !sameWriteProbeAuthority(&plan1, &plan2) {
			t.Fatal("sameWriteProbeAuthority returned false for identical plans")
		}
		// Mutate one ABA epoch and confirm sameWriteProbeAuthority detects it.
		node.mu.Lock()
		node.routeAuthorityEpochs[200]++
		node.mu.Unlock()
		plan3, err := node.captureWriteProbeStatusPlan()
		if err != nil {
			t.Fatalf("captureWriteProbeStatusPlan 3: %v", err)
		}
		if sameWriteProbeAuthority(&plan1, &plan3) {
			t.Fatal("sameWriteProbeAuthority failed to detect routeAuthorityEpochs ABA change")
		}
	})
}
