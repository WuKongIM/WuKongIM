package control

import (
	"testing"

	controller "github.com/WuKongIM/WuKongIM/pkg/controller"
)

func TestSnapshotCloneSliceCapacityIsolation(t *testing.T) {
	t.Parallel()

	orig := Snapshot{
		ClusterID: "c1",
		Revision:  5,
		Nodes: []Node{
			{NodeID: 1, Addr: "127.0.0.1:7001", Roles: []Role{RoleController, RoleData}},
			{NodeID: 2, Addr: "127.0.0.1:7002", Roles: []Role{RoleData}},
		},
		Slots: []SlotAssignment{
			{SlotID: 1, DesiredPeers: []uint64{1, 2, 3}},
			{SlotID: 2, DesiredPeers: []uint64{2, 3, 1}},
		},
		Presence: &controller.PresenceState{
			RosterRevision: 5,
			OwnerSet:       controller.PresenceOwnerSet{Epoch: 5, Owners: []controller.PresenceOwner{{NodeID: 1, Addr: "127.0.0.1:7001"}}},
			Generations:    []controller.PresenceGeneration{{Generation: 10}},
		},
	}

	cloned := orig.Clone()
	cloned.Slots[0].DesiredPeers = append(cloned.Slots[0].DesiredPeers, 99)
	if len(cloned.Slots[1].DesiredPeers) != 3 || cloned.Slots[1].DesiredPeers[0] != 2 {
		t.Fatalf("Slots[0].DesiredPeers append clobbered Slots[1]: %v", cloned.Slots[1].DesiredPeers)
	}
	cloned.Nodes[0].Roles = append(cloned.Nodes[0].Roles, Role("extra"))
	if len(cloned.Nodes[1].Roles) != 1 || cloned.Nodes[1].Roles[0] != RoleData {
		t.Fatalf("Nodes[0].Roles append clobbered Nodes[1]: %v", cloned.Nodes[1].Roles)
	}
	cloned.Presence.Generations[0].Generation = 999
	if orig.Presence.Generations[0].Generation != 10 {
		t.Fatalf("Presence mutation leaked to original")
	}
}

func BenchmarkSnapshotClone256Slots(b *testing.B) {
	snap := Snapshot{
		ClusterID: "bench",
		Revision:  100,
		Nodes: []Node{
			{NodeID: 1, Addr: "127.0.0.1:7001", Roles: []Role{RoleController, RoleData}},
			{NodeID: 2, Addr: "127.0.0.1:7002", Roles: []Role{RoleController, RoleData}},
			{NodeID: 3, Addr: "127.0.0.1:7003", Roles: []Role{RoleController, RoleData}},
		},
		Slots: make([]SlotAssignment, 256),
		Presence: &controller.PresenceState{
			RosterRevision: 10,
			OwnerSet: controller.PresenceOwnerSet{
				Epoch: 10,
				Owners: []controller.PresenceOwner{
					{NodeID: 1, Addr: "127.0.0.1:7001"},
					{NodeID: 2, Addr: "127.0.0.1:7002"},
					{NodeID: 3, Addr: "127.0.0.1:7003"},
				},
			},
			Generations: make([]controller.PresenceGeneration, 256),
		},
	}
	for i := range snap.Slots {
		snap.Slots[i] = SlotAssignment{
			SlotID:       uint32(i + 1),
			DesiredPeers: []uint64{1, 2, 3},
			ConfigEpoch:  1,
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = snap.Clone()
	}
}
