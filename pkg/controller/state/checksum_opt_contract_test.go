package state

import (
	"encoding/json"
	"fmt"
	"hash/crc32"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func benchmarkClusterState256Presence() ClusterState {
	gens := make([]PresenceGeneration, 256)
	for i := range gens {
		gens[i] = PresenceGeneration{
			Fence: PresenceFence{
				HashSlot:     uint16(i),
				SlotID:       uint32(1 + i/64),
				LeaderNodeID: uint64(1 + (i % 3)),
				LeaderTerm:   4,
				ConfigEpoch:  2,
			},
			OwnerSetEpoch:    3,
			ServingBoot:      100,
			Generation:       uint64(i + 100),
			AppliedRaftIndex: uint64(i + 100),
		}
	}
	st := ClusterState{
		SchemaVersion:    CurrentSchemaVersion,
		ClusterID:        "wk-checksum-<prod>&v3",
		Revision:         12,
		AppliedRaftIndex: 1024,
		UpdatedAt:        time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		Config: ClusterConfig{
			SlotCount:             4,
			HashSlotCount:         256,
			ReplicaCount:          3,
			DefaultCapacityWeight: 1,
		},
		Controllers: []ControllerVoter{
			{NodeID: 1, Addr: "n1:7000", Role: ControllerRoleVoter},
			{NodeID: 2, Addr: "n2:7000", Role: ControllerRoleVoter},
			{NodeID: 3, Addr: "n3:7000", Role: ControllerRoleVoter},
		},
		Nodes: []Node{
			{NodeID: 1, Name: "node<1>", Addr: "n1:7000", Roles: []NodeRole{NodeRoleControllerVoter, NodeRoleData}, JoinState: NodeJoinStateActive, Status: NodeStatusAlive, CapacityWeight: 1},
			{NodeID: 2, Name: "node&2", Addr: "n2:7000", Roles: []NodeRole{NodeRoleControllerVoter, NodeRoleData}, JoinState: NodeJoinStateActive, Status: NodeStatusAlive, CapacityWeight: 1},
			{NodeID: 3, Name: "node>3", Addr: "n3:7000", Roles: []NodeRole{NodeRoleControllerVoter, NodeRoleData}, JoinState: NodeJoinStateActive, Status: NodeStatusAlive, CapacityWeight: 1},
		},
		Slots: []SlotAssignment{
			{SlotID: 1, ConfigEpoch: 1, DesiredPeers: []uint64{1, 2, 3}, PreferredLeader: 1},
			{SlotID: 2, ConfigEpoch: 1, DesiredPeers: []uint64{1, 2, 3}, PreferredLeader: 2},
			{SlotID: 3, ConfigEpoch: 1, DesiredPeers: []uint64{1, 2, 3}, PreferredLeader: 3},
			{SlotID: 4, ConfigEpoch: 1, DesiredPeers: []uint64{1, 2, 3}, PreferredLeader: 1},
		},
		NodeHealthReports: []NodeHealthReport{
			{NodeID: 1, Status: NodeStatusAlive, RuntimeReady: true, ReportSeq: 10, ReportedAtUnixMilli: 1700000000001, ErrorCode: "ok<>&"},
			{NodeID: 2, Status: NodeStatusAlive, RuntimeReady: true, ReportSeq: 11, ReportedAtUnixMilli: 1700000000002},
			{NodeID: 3, Status: NodeStatusAlive, RuntimeReady: true, ReportSeq: 12, ReportedAtUnixMilli: 1700000000003},
		},
		HashSlots: HashSlotTable{
			Version:   CurrentHashSlotTableVersion,
			SlotCount: 256,
			Ranges: []HashSlotRange{
				{From: 0, To: 63, SlotID: 1},
				{From: 64, To: 127, SlotID: 2},
				{From: 128, To: 191, SlotID: 3},
				{From: 192, To: 255, SlotID: 4},
			},
		},
		Tasks: []ReconcileTask{},
		Presence: &PresenceState{
			RosterRevision: 1,
			OwnerSet: PresenceOwnerSet{
				Epoch: 3,
				Owners: []PresenceOwner{
					{NodeID: 1, Addr: "n1:7000", JoinState: NodeJoinStateActive, CapabilityGeneration: 101},
					{NodeID: 2, Addr: "n2:7000", JoinState: NodeJoinStateActive, CapabilityGeneration: 102},
					{NodeID: 3, Addr: "n3:7000", JoinState: NodeJoinStateActive, CapabilityGeneration: 103},
				},
			},
			Generations: gens,
		},
		ChannelAuthorityPromise: &ChannelAuthorityPromiseState{ActivatedIndex: 55},
	}
	st.Normalize()
	return st
}

// TestChecksumCanonicalParityContracts verifies bit-for-bit CRC32C parity with
// canonical json.Marshal across HTML-escaped characters, unnormalized inputs,
// and round-trip Encode/Decode.
func TestChecksumCanonicalParityContracts(t *testing.T) {
	t.Parallel()

	st := benchmarkClusterState256Presence()
	refBytes, err := json.Marshal(checksumView(st))
	require.NoError(t, err)
	want := fmt.Sprintf("crc32c:%08x", crc32.Checksum(refBytes, castagnoliTable))

	got, err := Checksum(st)
	require.NoError(t, err)
	require.Equal(t, want, got)

	// Unnormalized state (non-UTC location and reversed health reports) must produce the same checksum.
	unnorm := st.Clone()
	unnorm.UpdatedAt = st.UpdatedAt.In(time.FixedZone("CST", 8*3600))
	unnorm.NodeHealthReports[0], unnorm.NodeHealthReports[2] = unnorm.NodeHealthReports[2], unnorm.NodeHealthReports[0]
	unnorm.Checksum = "crc32c:deadbeef"
	gotUnnorm, err := Checksum(unnorm)
	require.NoError(t, err)
	require.Equal(t, want, gotUnnorm)

	// Round-trip Encode/Decode must validate the checksum cleanly.
	encoded, err := Encode(st)
	require.NoError(t, err)
	decoded, err := Decode(encoded)
	require.NoError(t, err)
	require.Equal(t, want, decoded.Checksum)
}

func BenchmarkClusterStateChecksum256Presence(b *testing.B) {
	st := benchmarkClusterState256Presence()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		sum, err := Checksum(st)
		if err != nil || sum == "" {
			b.Fatalf("Checksum: sum=%q err=%v", sum, err)
		}
	}
}
