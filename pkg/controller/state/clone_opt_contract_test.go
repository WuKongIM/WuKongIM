package state

import (
	"fmt"
	"testing"
)

func TestClusterStateCloneSliceCapacityIsolation(t *testing.T) {
	t.Parallel()

	orig := ClusterState{
		ClusterID: "test-cluster",
		Revision:  10,
		Nodes: []Node{
			{NodeID: 1, Addr: "127.0.0.1:7001", Roles: []NodeRole{NodeRoleControllerVoter, NodeRoleData}, JoinState: NodeJoinStateActive},
			{NodeID: 2, Addr: "127.0.0.1:7002", Roles: []NodeRole{NodeRoleData}, JoinState: NodeJoinStateActive},
		},
		Slots: make([]SlotAssignment, 8),
		Tasks: []ReconcileTask{
			{TaskID: "t1", SlotID: 1, TargetPeers: []uint64{1, 2}, ObservedVoters: []uint64{1, 2}, ObservedLearners: []uint64{3}},
			{TaskID: "t2", SlotID: 2, TargetPeers: []uint64{2, 3}, ObservedVoters: []uint64{2, 3}, ObservedLearners: []uint64{1}},
		},
	}
	for i := range orig.Slots {
		orig.Slots[i] = SlotAssignment{
			SlotID:       uint32(i + 1),
			DesiredPeers: []uint64{1, 2, 3},
			ConfigEpoch:  1,
		}
	}

	cloned := orig.Clone()

	// Append into every cloned sub-slice to verify 3-index full-slice capacity
	// isolation prevents overwriting neighboring slots/nodes/tasks.
	cloned.Slots[0].DesiredPeers = append(cloned.Slots[0].DesiredPeers, 999)
	if len(cloned.Slots[1].DesiredPeers) != 3 || cloned.Slots[1].DesiredPeers[0] != 1 {
		t.Fatalf("Slot[0].DesiredPeers append clobbered Slot[1]: %v", cloned.Slots[1].DesiredPeers)
	}
	cloned.Slots[0].DesiredPeers[0] = 888
	if orig.Slots[0].DesiredPeers[0] != 1 {
		t.Fatalf("Slot[0].DesiredPeers mutation leaked to original: %v", orig.Slots[0].DesiredPeers)
	}

	cloned.Nodes[0].Roles = append(cloned.Nodes[0].Roles, NodeRole("extra"))
	if len(cloned.Nodes[1].Roles) != 1 || cloned.Nodes[1].Roles[0] != NodeRoleData {
		t.Fatalf("Nodes[0].Roles append clobbered Nodes[1]: %v", cloned.Nodes[1].Roles)
	}

	cloned.Tasks[0].TargetPeers = append(cloned.Tasks[0].TargetPeers, 777)
	if cloned.Tasks[1].TargetPeers[0] != 2 {
		t.Fatalf("Tasks[0].TargetPeers append clobbered Tasks[1]: %v", cloned.Tasks[1].TargetPeers)
	}
}

func BenchmarkClusterStateClone256Slots(b *testing.B) {
	st := ClusterState{
		ClusterID: "bench",
		Revision:  100,
		Nodes: []Node{
			{NodeID: 1, Addr: "127.0.0.1:7001", Roles: []NodeRole{NodeRoleControllerVoter, NodeRoleData}},
			{NodeID: 2, Addr: "127.0.0.1:7002", Roles: []NodeRole{NodeRoleControllerVoter, NodeRoleData}},
			{NodeID: 3, Addr: "127.0.0.1:7003", Roles: []NodeRole{NodeRoleControllerVoter, NodeRoleData}},
		},
		Slots: make([]SlotAssignment, 256),
		Presence: &PresenceState{
			RosterRevision: 10,
			OwnerSet: PresenceOwnerSet{
				Epoch: 10,
				Owners: []PresenceOwner{
					{NodeID: 1, Addr: "127.0.0.1:7001"},
					{NodeID: 2, Addr: "127.0.0.1:7002"},
					{NodeID: 3, Addr: "127.0.0.1:7003"},
				},
			},
			Generations: make([]PresenceGeneration, 256),
		},
	}
	for i := range st.Slots {
		st.Slots[i] = SlotAssignment{
			SlotID:       uint32(i + 1),
			DesiredPeers: []uint64{1, 2, 3},
			ConfigEpoch:  1,
		}
		st.Presence.Generations[i] = PresenceGeneration{
			Fence:      PresenceFence{HashSlot: uint16(i), SlotID: uint32(i + 1)},
			Generation: uint64(i + 1),
		}
	}
	_ = fmt.Sprintf("")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = st.Clone()
	}
}
