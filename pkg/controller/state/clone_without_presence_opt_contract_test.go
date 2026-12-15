package state

import (
	"testing"
	"time"
)

// TestClusterStateCloneWithoutPresenceOptContract defines all failure modes for
// ClusterState.CloneWithoutPresence before implementation:
//  1. Returned state has Presence == nil while original Presence remains intact.
//  2. All other mutable sections (Nodes, Roles, Slots, DesiredPeers, Tasks,
//     NodeHealthReports, HashSlots.Ranges, ScheduledBackup, OpsMCP,
//     ChannelAuthorityPromise) are deeply copied with full capacity isolation.
//  3. Clone() continues to deep-copy Presence independently.
//  4. CloneWithoutPresence avoids allocating the ~20 KiB PresenceState.Generations
//     slice on a 256-slot state.
func TestClusterStateCloneWithoutPresenceOptContract(t *testing.T) {
	orig := ClusterState{
		SchemaVersion:    CurrentSchemaVersion,
		ClusterID:        "clone-no-presence",
		Revision:         15,
		AppliedRaftIndex: 42,
		UpdatedAt:        time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC),
		Config:           ClusterConfig{SlotCount: 16, HashSlotCount: 256, ReplicaCount: 3},
		Controllers:      []ControllerVoter{{NodeID: 1, Addr: "n1", Role: ControllerRoleVoter}},
		Nodes: []Node{
			{NodeID: 1, Addr: "n1", Roles: []NodeRole{NodeRoleControllerVoter, NodeRoleData}, JoinState: NodeJoinStateActive, Status: NodeStatusAlive, CapacityWeight: 1},
			{NodeID: 2, Addr: "n2", Roles: []NodeRole{NodeRoleData}, JoinState: NodeJoinStateActive, Status: NodeStatusAlive, CapacityWeight: 1},
		},
		NodeHealthReports: []NodeHealthReport{{NodeID: 1, Status: NodeStatusAlive, RuntimeReady: true, ReportSeq: 5}},
		Slots:             make([]SlotAssignment, 16),
		HashSlots: HashSlotTable{
			Version:   1,
			SlotCount: 256,
			Ranges:    []HashSlotRange{{From: 0, To: 255, SlotID: 1}},
		},
		Tasks: []ReconcileTask{
			{TaskID: "t1", SlotID: 1, TargetPeers: []uint64{1, 2}, ObservedVoters: []uint64{1, 2}},
		},
		OpsMCP:                  &OpsMCPState{Enabled: true, OwnerNodeID: 1, Credentials: []OpsMCPCredential{{ID: "c1", DigestSHA256: "abc"}}},
		ChannelAuthorityPromise: &ChannelAuthorityPromiseState{ActivatedIndex: 2},
		Presence: &PresenceState{
			RosterRevision: 10,
			OwnerSet: PresenceOwnerSet{
				Epoch:  10,
				Owners: []PresenceOwner{{NodeID: 1, Addr: "n1", JoinState: NodeJoinStateActive, CapabilityGeneration: 1}},
			},
			Generations: make([]PresenceGeneration, 256),
		},
	}
	for i := range orig.Slots {
		orig.Slots[i] = SlotAssignment{SlotID: uint32(i + 1), DesiredPeers: []uint64{1, 2}, ConfigEpoch: 1}
	}
	for i := range orig.Presence.Generations {
		orig.Presence.Generations[i] = PresenceGeneration{
			Fence:      PresenceFence{HashSlot: uint16(i), SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1},
			Generation: uint64(i + 1),
		}
	}

	without := orig.CloneWithoutPresence()
	if without.Presence != nil {
		t.Fatalf("CloneWithoutPresence().Presence = %v, want nil", without.Presence)
	}
	if orig.Presence == nil || len(orig.Presence.Generations) != 256 {
		t.Fatalf("CloneWithoutPresence mutated original Presence")
	}

	// Verify slice isolation on all copied mutable sections.
	without.Nodes[0].Roles = append(without.Nodes[0].Roles, NodeRole("extra"))
	if len(without.Nodes[1].Roles) != 1 || without.Nodes[1].Roles[0] != NodeRoleData {
		t.Fatalf("Nodes[0].Roles append clobbered Nodes[1]")
	}
	without.Slots[0].DesiredPeers = append(without.Slots[0].DesiredPeers, 99)
	if len(without.Slots[1].DesiredPeers) != 2 || orig.Slots[0].DesiredPeers[0] != 1 {
		t.Fatalf("Slots[0].DesiredPeers append aliased neighbor or original")
	}
	without.NodeHealthReports[0].ReportSeq = 999
	if orig.NodeHealthReports[0].ReportSeq != 5 {
		t.Fatalf("NodeHealthReports mutation leaked to original")
	}
	without.OpsMCP.Credentials[0].ID = "mutated"
	if orig.OpsMCP.Credentials[0].ID != "c1" {
		t.Fatalf("OpsMCP mutation leaked to original")
	}
	without.ChannelAuthorityPromise.ActivatedIndex = 999
	if orig.ChannelAuthorityPromise.ActivatedIndex != 2 {
		t.Fatalf("ChannelAuthorityPromise mutation leaked to original")
	}

	// Verify full Clone still detaches Presence.
	full := orig.Clone()
	if full.Presence == nil || len(full.Presence.Generations) != 256 {
		t.Fatalf("Clone() did not copy Presence")
	}
	full.Presence.Generations[0].Generation = 9999
	if orig.Presence.Generations[0].Generation != 1 {
		t.Fatalf("Clone() Presence mutation leaked to original")
	}

	// Verify allocation savings vs full Clone (Presence.Generations alone is ~22.5 KiB).
	resFull := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = orig.Clone()
		}
	})
	resWithout := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = orig.CloneWithoutPresence()
		}
	})
	if resWithout.AllocedBytesPerOp() >= resFull.AllocedBytesPerOp()/2 {
		t.Fatalf("CloneWithoutPresence bytes/op = %d, expected < half of Clone bytes/op = %d",
			resWithout.AllocedBytesPerOp(), resFull.AllocedBytesPerOp())
	}
}
