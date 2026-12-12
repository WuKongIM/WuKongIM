package state

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestValidateSmallSliceOptContract(t *testing.T) {
	makeValidState := func(nodeCount, slotCount, replicaCount int) ClusterState {
		nodes := make([]Node, nodeCount)
		controllers := make([]ControllerVoter, nodeCount)
		reports := make([]NodeHealthReport, nodeCount)
		for i := 0; i < nodeCount; i++ {
			id := uint64(i + 1)
			addr := fmt.Sprintf("127.0.0.1:%d", 7000+i)
			nodes[i] = Node{
				NodeID:    id,
				Addr:      addr,
				Roles:     []NodeRole{NodeRoleControllerVoter, NodeRoleData},
				JoinState: NodeJoinStateActive,
				Status:    NodeStatusAlive,
			}
			controllers[i] = ControllerVoter{
				NodeID: id,
				Addr:   addr,
				Role:   ControllerRoleVoter,
			}
			reports[i] = NodeHealthReport{
				NodeID:              id,
				Status:              NodeStatusAlive,
				ReportedAtUnixMilli: 1000,
			}
		}
		slots := make([]SlotAssignment, slotCount)
		ranges := make([]HashSlotRange, 0, slotCount)
		const totalHashSlots = 256
		perSlot := totalHashSlots / slotCount
		rem := totalHashSlots % slotCount
		cur := uint16(0)
		for i := 0; i < slotCount; i++ {
			peers := make([]uint64, replicaCount)
			for j := 0; j < replicaCount; j++ {
				peers[j] = uint64(j + 1)
			}
			slots[i] = SlotAssignment{
				SlotID:          uint32(i + 1),
				ConfigEpoch:     1,
				DesiredPeers:    peers,
				PreferredLeader: peers[0],
			}
			width := perSlot
			if i < rem {
				width++
			}
			ranges = append(ranges, HashSlotRange{
				From:   cur,
				To:     cur + uint16(width) - 1,
				SlotID: uint32(i + 1),
			})
			cur += uint16(width)
		}
		s := ClusterState{
			SchemaVersion: CurrentSchemaVersion,
			ClusterID:     "test-cluster",
			Revision:      1,
			Config: ClusterConfig{
				SlotCount:     uint32(slotCount),
				HashSlotCount: totalHashSlots,
				ReplicaCount:  uint16(replicaCount),
			},
			Nodes:             nodes,
			Controllers:       controllers,
			NodeHealthReports: reports,
			Slots:             slots,
			HashSlots: HashSlotTable{
				Version:   CurrentHashSlotTableVersion,
				SlotCount: totalHashSlots,
				Ranges:    ranges,
			},
		}
		s.Normalize()
		return s
	}

	t.Run("small_and_large_valid_states", func(t *testing.T) {
		small := makeValidState(3, 12, 3)
		require.NoError(t, small.Validate())

		large := makeValidState(20, 40, 9)
		require.NoError(t, large.Validate())
	})

	t.Run("failure_modes_small_fast_path", func(t *testing.T) {
		mutate := func(fn func(*ClusterState)) error {
			s := makeValidState(3, 12, 3)
			fn(&s)
			return s.Validate()
		}

		// Roles: unknown, duplicate voter, duplicate data, empty.
		require.Error(t, mutate(func(s *ClusterState) { s.Nodes[0].Roles = []NodeRole{"unknown"} }))
		require.Error(t, mutate(func(s *ClusterState) { s.Nodes[0].Roles = []NodeRole{NodeRoleData, NodeRoleData} }))
		require.Error(t, mutate(func(s *ClusterState) { s.Nodes[0].Roles = []NodeRole{NodeRoleControllerVoter, NodeRoleControllerVoter} }))
		require.Error(t, mutate(func(s *ClusterState) { s.Nodes[0].Roles = nil }))

		// Nodes: zero, duplicate.
		require.Error(t, mutate(func(s *ClusterState) { s.Nodes[0].NodeID = 0 }))
		require.Error(t, mutate(func(s *ClusterState) { s.Nodes = append(s.Nodes, s.Nodes[0]) }))

		// Controllers: duplicate, non-active voter.
		require.Error(t, mutate(func(s *ClusterState) { s.Controllers = append(s.Controllers, s.Controllers[0]) }))
		require.Error(t, mutate(func(s *ClusterState) { s.Nodes[2].JoinState = NodeJoinStateLeaving }))

		// Health reports: duplicate, unknown node.
		require.Error(t, mutate(func(s *ClusterState) { s.NodeHealthReports = append(s.NodeHealthReports, s.NodeHealthReports[0]) }))
		require.Error(t, mutate(func(s *ClusterState) { s.NodeHealthReports[0].NodeID = 999 }))

		// Slots: duplicate slot, duplicate peer, zero peer, non-data peer, invalid preferred leader.
		require.Error(t, mutate(func(s *ClusterState) { s.Slots = append(s.Slots, s.Slots[0]) }))
		require.Error(t, mutate(func(s *ClusterState) { s.Slots[0].DesiredPeers = []uint64{1, 1, 2} }))
		require.Error(t, mutate(func(s *ClusterState) { s.Slots[0].DesiredPeers = []uint64{0, 1, 2} }))
		require.Error(t, mutate(func(s *ClusterState) { s.Nodes[0].Roles = []NodeRole{NodeRoleControllerVoter} }))
		require.Error(t, mutate(func(s *ClusterState) { s.Slots[0].PreferredLeader = 99 }))
	})

	t.Run("failure_modes_large_map_fallback", func(t *testing.T) {
		mutate := func(fn func(*ClusterState)) error {
			s := makeValidState(20, 40, 9)
			fn(&s)
			return s.Validate()
		}

		require.Error(t, mutate(func(s *ClusterState) { s.Nodes = append(s.Nodes, s.Nodes[19]) }))
		require.Error(t, mutate(func(s *ClusterState) { s.Controllers = append(s.Controllers, s.Controllers[19]) }))
		require.Error(t, mutate(func(s *ClusterState) { s.NodeHealthReports = append(s.NodeHealthReports, s.NodeHealthReports[19]) }))
		require.Error(t, mutate(func(s *ClusterState) { s.Slots = append(s.Slots, s.Slots[39]) }))
		require.Error(t, mutate(func(s *ClusterState) { s.Slots[0].DesiredPeers[8] = s.Slots[0].DesiredPeers[0] }))
		require.Error(t, mutate(func(s *ClusterState) { s.Slots[0].PreferredLeader = 19 }))
	})
}
