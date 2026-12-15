package fsm

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller/command"
	"github.com/WuKongIM/WuKongIM/pkg/controller/state"
	"github.com/WuKongIM/WuKongIM/pkg/controller/statefile"
	"github.com/stretchr/testify/require"
)

// TestSnapshotForRuntimeHashSlotsSeqContract defines all failure modes for
// StateMachine hash-slot sequence tracking before implementation:
//  1. Initial bootstrap/init produces a non-zero hashSlotsSeq.
//  2. Unrelated Controller mutations (node health heartbeats, Presence owner
//     activation/claims, OpsMCP updates, Slot/Task updates) advance Revision
//     or AppliedRaftIndex without advancing hashSlotsSeq.
//  3. ReplaceHashSlotTable advances hashSlotsSeq when HashSlots actually
//     changes, including an A -> B -> A round-trip inside a single ApplyBatch.
//  4. No-op ReplaceHashSlotTable (identical table) does not advance hashSlotsSeq.
//  5. Failed checkpoint/save rollbacks do not corrupt hashSlotsSeq, while
//     Restore, Load, and Reset advance it monotonically.
func TestSnapshotForRuntimeHashSlotsSeqContract(t *testing.T) {
	ctx := context.Background()
	backing := statefile.New(filepath.Join(t.TempDir(), "cluster-state.json"))
	store := &failingSaveStore{inner: backing}
	sm, err := New(store)
	require.NoError(t, err)

	initCmd := initCommand()
	initCmd.Init.Config.SlotCount = 2
	initCmd.Init.Config.HashSlotCount = 4
	initCmd.Init.Config.ReplicaCount = 1
	res, err := sm.Apply(ctx, 1, initCmd)
	require.NoError(t, err)
	require.True(t, res.Changed)

	st1, _, hsSeq1, _ := sm.SnapshotForRuntimeSeqs(ctx, 0)
	require.NotZero(t, hsSeq1)
	require.Equal(t, uint64(1), st1.Revision)

	// 2a. Health-only update keeps hashSlotsSeq unchanged.
	now := time.Now().UTC().UnixMilli()
	_, err = sm.ApplyBatchNoFinalState(ctx, []AppliedCommand{{
		Index: 2,
		Term:  1,
		Command: command.Command{
			Kind: command.KindReportNodeHealth,
			NodeHealth: &state.NodeHealthReport{
				NodeID:              1,
				Status:              state.NodeStatusAlive,
				RuntimeReady:        true,
				ReportSeq:           1,
				ReportedAtUnixMilli: now,
			},
		},
	}})
	require.NoError(t, err)
	_, _, hsSeqAfterHealth, _ := sm.SnapshotForRuntimeSeqs(ctx, 0)
	require.Equal(t, hsSeq1, hsSeqAfterHealth, "health report must not advance hashSlotsSeq")

	// 2b. Unrelated logical Revision bump (OpsMCP update) keeps hashSlotsSeq unchanged.
	rev := st1.Revision
	res, err = sm.Apply(ctx, 3, command.Command{
		Kind:             command.KindReplaceOpsMCPState,
		ExpectedRevision: &rev,
		OpsMCP: &state.OpsMCPState{
			Enabled:     false,
			OwnerNodeID: 1,
		},
	})
	require.NoError(t, err)
	require.True(t, res.Changed)
	stAfterOps, _, hsSeqAfterOps, _ := sm.SnapshotForRuntimeSeqs(ctx, 0)
	require.Greater(t, stAfterOps.Revision, st1.Revision)
	require.Equal(t, hsSeq1, hsSeqAfterOps, "unrelated logical revision bump must not advance hashSlotsSeq")

	// 2c. Presence owner set activation keeps hashSlotsSeq unchanged.
	rev = stAfterOps.Revision
	caps := make([]state.PresenceCapabilities, 0, len(stAfterOps.Nodes))
	for _, n := range stAfterOps.Nodes {
		caps = append(caps, state.PresenceCapabilities{
			NodeID:                   n.NodeID,
			BootID:                   n.NodeID + 100,
			ControllerStateVersion:   2,
			ControllerCommandVersion: 2,
			PresenceProtocolVersion:  1,
		})
	}
	res, err = sm.Apply(ctx, 4, command.Command{
		Kind:                 command.KindEnsurePresenceOwnerSet,
		ExpectedRevision:     &rev,
		PresenceCapabilities: caps,
		PresenceBasis:        stAfterOps.PresenceAdmissionBasis(),
	})
	require.NoError(t, err)
	require.True(t, res.Changed)
	stAfterPresence, _, hsSeqAfterPresence, _ := sm.SnapshotForRuntimeSeqs(ctx, 0)
	require.Greater(t, stAfterPresence.Revision, stAfterOps.Revision)
	require.Equal(t, hsSeq1, hsSeqAfterPresence, "presence owner activation must not advance hashSlotsSeq")

	// 4. No-op ReplaceHashSlotTable with identical ranges does not advance hashSlotsSeq.
	rev = stAfterPresence.Revision
	sameTable := stAfterPresence.HashSlots
	res, err = sm.Apply(ctx, 5, command.Command{
		Kind:             command.KindReplaceHashSlotTable,
		ExpectedRevision: &rev,
		HashSlots:        &sameTable,
	})
	require.NoError(t, err)
	require.True(t, res.Noop)
	_, _, hsSeqAfterNoop, _ := sm.SnapshotForRuntimeSeqs(ctx, 0)
	require.Equal(t, hsSeq1, hsSeqAfterNoop, "no-op ReplaceHashSlotTable must not advance hashSlotsSeq")

	// 5a. Save failure on ReplaceHashSlotTable rolls back without advancing hashSlotsSeq.
	tableB := state.HashSlotTable{
		Version:   state.CurrentHashSlotTableVersion,
		SlotCount: 4,
		Ranges: []state.HashSlotRange{
			{From: 0, To: 2, SlotID: 1},
			{From: 3, To: 3, SlotID: 2},
		},
	}
	store.failNext = true
	_, err = sm.Apply(ctx, 6, command.Command{
		Kind:      command.KindReplaceHashSlotTable,
		HashSlots: &tableB,
	})
	require.Error(t, err)
	_, _, hsSeqAfterRollback, _ := sm.SnapshotForRuntimeSeqs(ctx, 0)
	require.Equal(t, hsSeq1, hsSeqAfterRollback, "rolled-back save must not advance hashSlotsSeq")

	// 3a. Actual ReplaceHashSlotTable advances hashSlotsSeq.
	res, err = sm.Apply(ctx, 6, command.Command{
		Kind:      command.KindReplaceHashSlotTable,
		HashSlots: &tableB,
	})
	require.NoError(t, err)
	require.True(t, res.Changed)
	_, _, hsSeqAfterB, _ := sm.SnapshotForRuntimeSeqs(ctx, 0)
	require.Greater(t, hsSeqAfterB, hsSeq1, "ReplaceHashSlotTable must advance hashSlotsSeq")

	// 3b. Single-batch A -> B -> A round-trip still advances hashSlotsSeq.
	tableA := st1.HashSlots
	_, err = sm.ApplyBatchNoFinalState(ctx, []AppliedCommand{
		{
			Index: 7,
			Term:  1,
			Command: command.Command{
				Kind:      command.KindReplaceHashSlotTable,
				HashSlots: &tableA,
			},
		},
		{
			Index: 8,
			Term:  1,
			Command: command.Command{
				Kind:      command.KindReplaceHashSlotTable,
				HashSlots: &tableB,
			},
		},
	})
	require.NoError(t, err)
	_, _, hsSeqAfterABA, _ := sm.SnapshotForRuntimeSeqs(ctx, 0)
	require.Greater(t, hsSeqAfterABA, hsSeqAfterB, "single-batch A->B->A hash-slot change must advance hashSlotsSeq")

	// 5b. Restore and Reset advance hashSlotsSeq monotonically.
	cur := sm.Snapshot(ctx)
	require.NoError(t, sm.Restore(ctx, cur))
	_, _, hsSeqAfterRestore, _ := sm.SnapshotForRuntimeSeqs(ctx, 0)
	require.Greater(t, hsSeqAfterRestore, hsSeqAfterABA, "Restore must advance hashSlotsSeq")

	sm.Reset()
	_, _, hsSeqAfterReset, _ := sm.SnapshotForRuntimeSeqs(ctx, 0)
	require.Greater(t, hsSeqAfterReset, hsSeqAfterRestore, "Reset must advance hashSlotsSeq")
}
