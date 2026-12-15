package controller

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller/command"
	"github.com/WuKongIM/WuKongIM/pkg/controller/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/controller/statefile"
	"github.com/stretchr/testify/require"
)

// TestRuntimeHashSlotsSeqTracksOnlyHashSlotChanges defines failure modes for
// Runtime.LocalStateWithSeqs and LocalStateWithoutPresenceWithHashSlotsSeq:
//  1. Unrelated Controller revisions (OpsMCP, Presence activation, health)
//     must NOT advance hashSlotsSeq even as ClusterState.Revision advances.
//  2. Actual HashSlots table replacement MUST advance hashSlotsSeq, including
//     an A -> B -> A round-trip across two commits before the runtime refreshes.
//  3. Mirror/direct publishOwnedState preserves hashSlotsSeq when HashSlots is
//     unchanged and advances it when HashSlots changes.
func TestRuntimeHashSlotsSeqTracksOnlyHashSlotChanges(t *testing.T) {
	ctx := context.Background()
	store := statefile.New(filepath.Join(t.TempDir(), "cluster-state.json"))
	sm, err := fsm.New(store)
	require.NoError(t, err)

	rt, err := NewRuntime(RuntimeConfig{
		NodeID:        1,
		Addr:          "127.0.0.1:7001",
		StateDir:      t.TempDir(),
		ClusterID:     "cluster-hs-seq",
		Voters:        []Voter{{NodeID: 1, Addr: "127.0.0.1:7001"}},
		HashSlotCount: 4,
	})
	require.NoError(t, err)
	rt.sm = sm

	_, err = sm.Apply(ctx, 1, command.Command{
		Kind: command.KindInitClusterState,
		Init: &command.InitClusterState{
			ClusterID: "cluster-hs-seq",
			Config:    ClusterConfig{SlotCount: 2, HashSlotCount: 4, ReplicaCount: 1},
			Controllers: []ControllerVoter{
				{NodeID: 1, Addr: "127.0.0.1:7001", Role: ControllerRoleVoter},
			},
			Nodes: []Node{
				{NodeID: 1, Addr: "127.0.0.1:7001", Roles: []NodeRole{NodeRoleControllerVoter, NodeRoleData}, JoinState: NodeJoinStateActive, Status: NodeStatusAlive, CapacityWeight: 1},
			},
		},
	})
	require.NoError(t, err)
	require.NoError(t, rt.publishFromState(ctx))

	st1, _, hsSeq1, _, err := rt.LocalStateWithSeqs(ctx, 0)
	require.NoError(t, err)
	require.NotZero(t, hsSeq1)
	_, hsSeqNoPres1, err := rt.LocalStateWithoutPresenceWithHashSlotsSeq(ctx)
	require.NoError(t, err)
	require.Equal(t, hsSeq1, hsSeqNoPres1)

	// 1. Unrelated Controller revisions (OpsMCP + health + Presence activation)
	// must NOT advance hashSlotsSeq.
	rev := st1.Revision
	_, err = sm.Apply(ctx, 2, command.Command{
		Kind:             command.KindReplaceOpsMCPState,
		ExpectedRevision: &rev,
		OpsMCP:           &OpsMCPState{Enabled: false, OwnerNodeID: 1},
	})
	require.NoError(t, err)
	require.NoError(t, rt.publishFromState(ctx))

	st2, _, hsSeq2, _, err := rt.LocalStateWithSeqs(ctx, 0)
	require.NoError(t, err)
	require.Greater(t, st2.Revision, st1.Revision)
	require.Equal(t, hsSeq1, hsSeq2, "unrelated OpsMCP commit must not advance hashSlotsSeq")

	_, err = sm.Apply(ctx, 3, command.Command{
		Kind: command.KindReportNodeHealth,
		NodeHealth: &NodeHealthReport{
			NodeID:              1,
			Status:              NodeStatusAlive,
			RuntimeReady:        true,
			ReportSeq:           1,
			ReportedAtUnixMilli: time.Now().UTC().UnixMilli(),
		},
	})
	require.NoError(t, err)
	require.NoError(t, rt.publishFromState(ctx))
	_, _, hsSeqHealth, _, err := rt.LocalStateWithSeqs(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, hsSeq1, hsSeqHealth, "health commit must not advance hashSlotsSeq")

	rev = st2.Revision
	_, err = sm.Apply(ctx, 4, command.Command{
		Kind:             command.KindEnsurePresenceOwnerSet,
		ExpectedRevision: &rev,
		PresenceCapabilities: []PresenceCapabilities{{
			NodeID:                   1,
			BootID:                   101,
			ControllerStateVersion:   2,
			ControllerCommandVersion: 2,
			PresenceProtocolVersion:  1,
		}},
		PresenceBasis: st2.PresenceAdmissionBasis(),
	})
	require.NoError(t, err)
	require.NoError(t, rt.publishFromState(ctx))
	st3, _, hsSeq3, _, err := rt.LocalStateWithSeqs(ctx, 0)
	require.NoError(t, err)
	require.Greater(t, st3.Revision, st2.Revision)
	require.Equal(t, hsSeq1, hsSeq3, "presence owner activation must not advance hashSlotsSeq")

	// 2. A -> B -> A hash-slot round-trip in FSM before refresh still advances hashSlotsSeq.
	tableA := st1.HashSlots
	tableB := HashSlotTable{
		Version:   CurrentHashSlotTableVersion,
		SlotCount: 4,
		Ranges: []HashSlotRange{
			{From: 0, To: 2, SlotID: 1},
			{From: 3, To: 3, SlotID: 2},
		},
	}
	_, err = sm.Apply(ctx, 5, command.Command{Kind: command.KindReplaceHashSlotTable, HashSlots: &tableB})
	require.NoError(t, err)
	_, err = sm.Apply(ctx, 6, command.Command{Kind: command.KindReplaceHashSlotTable, HashSlots: &tableA})
	require.NoError(t, err)
	require.NoError(t, rt.publishFromState(ctx))

	_, _, hsSeqAfterABA, _, err := rt.LocalStateWithSeqs(ctx, 0)
	require.NoError(t, err)
	require.Greater(t, hsSeqAfterABA, hsSeq1, "A->B->A hash-slot change must advance hashSlotsSeq")

	// 3. Mirror/direct publishOwnedState preserves hashSlotsSeq on unchanged HashSlots
	// and advances it when HashSlots changes.
	stUnchanged := st3.Clone()
	stUnchanged.Revision = 20
	require.NoError(t, rt.publishState(stUnchanged))
	_, _, hsSeqMirrorSame, _, err := rt.LocalStateWithSeqs(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, hsSeqAfterABA, hsSeqMirrorSame, "mirror publish with identical HashSlots must preserve hashSlotsSeq")

	stChanged := stUnchanged.Clone()
	stChanged.Revision = 21
	stChanged.HashSlots = tableB
	require.NoError(t, rt.publishState(stChanged))
	_, _, hsSeqMirrorChanged, _, err := rt.LocalStateWithSeqs(ctx, 0)
	require.NoError(t, err)
	require.Greater(t, hsSeqMirrorChanged, hsSeqMirrorSame, "mirror publish with changed HashSlots must advance hashSlotsSeq")
}
