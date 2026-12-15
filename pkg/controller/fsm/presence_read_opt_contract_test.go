package fsm

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/controller/state"
	"github.com/stretchr/testify/require"
)

// TestStateMachineReadPresenceGenerationOptContract defines all failure modes
// for reading a single HashSlot's PresenceGeneration without cloning all 256
// PresenceState.Generations before implementation:
//  1. Empty state (Revision==0), absent Presence, out-of-range HashSlot, and
//     non-current roster each return exact distinct rejection codes.
//  2. Valid HashSlot returns exact Revision, RosterRevision, OwnerSet (detached
//     from internal state), and matching PresenceGeneration (or zero value if
//     unclaimed).
//  3. Steady-state lookup with 256 PresenceGenerations avoids cloning the 256-
//     element Generations slice (allocs/bytes remain tiny and independent of 256).
func TestStateMachineReadPresenceGenerationOptContract(t *testing.T) {
	sm := &StateMachine{}

	// 1. Empty revision fails closed.
	_, code := sm.ReadPresenceGeneration(0)
	require.Equal(t, PresenceReadRejectStateEmpty, code)

	// 2. Absent presence fails closed.
	sm.state = state.ClusterState{
		Revision: 10,
		Config:   state.ClusterConfig{HashSlotCount: 256},
	}
	_, code = sm.ReadPresenceGeneration(0)
	require.Equal(t, PresenceReadRejectNoPresence, code)

	// 3. Out-of-range hashSlot fails closed.
	gens := make([]state.PresenceGeneration, 256)
	for i := range gens {
		gens[i] = state.PresenceGeneration{
			Fence: state.PresenceFence{
				HashSlot:     uint16(i),
				SlotID:       uint32(i%24 + 1),
				LeaderNodeID: 1,
				LeaderTerm:   2,
				ConfigEpoch:  3,
			},
			OwnerSetEpoch:      5,
			ServingBoot:        100,
			Generation:         uint64(50 + i),
			PreviousGeneration: uint64(49 + i),
			AppliedRaftIndex:   uint64(50 + i),
		}
	}
	sm.state = state.ClusterState{
		Revision: 42,
		Config:   state.ClusterConfig{HashSlotCount: 256},
		Nodes: []state.Node{
			{NodeID: 1, Addr: "127.0.0.1:7001", JoinState: state.NodeJoinStateActive, Roles: []state.NodeRole{state.NodeRoleData}},
			{NodeID: 2, Addr: "127.0.0.1:7002", JoinState: state.NodeJoinStateActive, Roles: []state.NodeRole{state.NodeRoleData}},
			{NodeID: 3, Addr: "127.0.0.1:7003", JoinState: state.NodeJoinStateActive, Roles: []state.NodeRole{state.NodeRoleData}},
		},
		Controllers: []state.ControllerVoter{
			{NodeID: 1, Addr: "127.0.0.1:7001", Role: state.ControllerRoleVoter},
		},
		Presence: &state.PresenceState{
			RosterRevision: 5,
			OwnerSet: state.PresenceOwnerSet{
				Epoch: 5,
				Owners: []state.PresenceOwner{
					{NodeID: 1, Addr: "127.0.0.1:7001", JoinState: state.NodeJoinStateActive, CapabilityGeneration: 101},
					{NodeID: 2, Addr: "127.0.0.1:7002", JoinState: state.NodeJoinStateActive, CapabilityGeneration: 102},
					{NodeID: 3, Addr: "127.0.0.1:7003", JoinState: state.NodeJoinStateActive, CapabilityGeneration: 103},
				},
			},
			Generations: gens,
		},
	}

	_, code = sm.ReadPresenceGeneration(256)
	require.Equal(t, PresenceReadRejectHashSlotOutOfRange, code)

	// 4. Stale roster fails closed.
	sm.state.Presence.RosterRevision = 6
	_, code = sm.ReadPresenceGeneration(7)
	require.Equal(t, PresenceReadRejectRosterNotCurrent, code)
	sm.state.Presence.RosterRevision = 5

	// 5. Valid lookup returns exact generation and detached OwnerSet.
	snap, code := sm.ReadPresenceGeneration(123)
	require.Equal(t, PresenceReadOK, code)
	require.Equal(t, uint64(42), snap.Revision)
	require.Equal(t, uint64(5), snap.RosterRevision)
	require.Equal(t, uint64(173), snap.Generation.Generation)
	require.Equal(t, uint16(123), snap.Generation.Fence.HashSlot)
	require.Len(t, snap.OwnerSet.Owners, 3)

	// Mutating returned OwnerSet must not alias StateMachine state.
	snap.OwnerSet.Owners[0].Addr = "mutated"
	require.Equal(t, "127.0.0.1:7001", sm.state.Presence.OwnerSet.Owners[0].Addr)

	// 6. Allocation check: reading 1 generation out of 256 must NOT allocate a 20 KiB slice.
	allocs := testing.AllocsPerRun(50, func() {
		got, gotCode := sm.ReadPresenceGeneration(123)
		if gotCode != PresenceReadOK || got.Generation.Generation != 173 {
			t.Fatalf("unexpected (%+v, %v)", got, gotCode)
		}
	})
	// Expected: at most small OwnerSet clone (plus PresenceRosterCurrent participant check),
	// far below full ClusterState.Clone() which clones all 256 Generations + Nodes + Slots.
	require.LessOrEqual(t, allocs, float64(5))
}
