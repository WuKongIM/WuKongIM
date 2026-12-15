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

// TestSnapshotForRuntimePresenceSeqReuseOptContract verifies failure modes for
// StateMachine.SnapshotForRuntime before implementation:
//  1. lastPresenceSeq == 0 always returns full detached Presence and non-zero presenceSeq.
//  2. Health-only ApplyBatch preserves presenceSeq so SnapshotForRuntime(ctx, seq)
//     returns reused == true with Presence == nil and updated NodeHealthReports.
//  3. Non-health mutations (or Restore/Reset/Load) advance presenceSeq so callers
//     passing the old seq receive reused == false and the updated detached Presence.
//  4. Failed checkpoint/save rollbacks do not corrupt presenceSeq.
//  5. Reused SnapshotForRuntime allocates < half the bytes of full Snapshot on 256-slot Presence.
func TestSnapshotForRuntimePresenceSeqReuseOptContract(t *testing.T) {
	ctx := context.Background()
	backing := statefile.New(filepath.Join(t.TempDir(), "cluster-state.json"))
	store := &failingSaveStore{inner: backing}
	sm, err := New(store)
	require.NoError(t, err)

	initCmd := initCommand()
	initCmd.Init.Config.HashSlotCount = 256
	_, err = sm.Apply(ctx, 1, initCmd)
	require.NoError(t, err)

	seedPresence256ForTest(sm)
	// Force a non-health sync via Restore so presenceSeq reflects the seeded 256-slot presence.
	seeded := sm.Snapshot(ctx)
	require.NoError(t, sm.Restore(ctx, seeded))

	// 1. Initial call with lastPresenceSeq == 0 returns full detached Presence.
	st1, seq1, reused1 := sm.SnapshotForRuntime(ctx, 0)
	require.False(t, reused1)
	require.NotZero(t, seq1)
	require.NotNil(t, st1.Presence)
	require.Len(t, st1.Presence.Generations, 256)

	// Mutating returned Presence must never alias sm.state.
	st1.Presence.Generations[0].Generation = 999999
	require.NotEqual(t, uint64(999999), sm.Snapshot(ctx).Presence.Generations[0].Generation)

	// 2. Health-only ApplyBatch keeps presenceSeq unchanged.
	now := time.Now().UTC().UnixMilli()
	_, err = sm.ApplyBatchNoFinalState(ctx, []AppliedCommand{
		{
			Index: 2,
			Term:  1,
			Command: command.Command{
				Kind: command.KindReportNodeHealth,
				NodeHealth: &state.NodeHealthReport{
					NodeID:              1,
					Status:              state.NodeStatusAlive,
					RuntimeReady:        true,
					ReportSeq:           10,
					ReportedAtUnixMilli: now,
				},
			},
		},
	})
	require.NoError(t, err)

	st2, seq2, reused2 := sm.SnapshotForRuntime(ctx, seq1)
	require.True(t, reused2)
	require.Equal(t, seq1, seq2)
	require.Nil(t, st2.Presence)
	require.Len(t, st2.NodeHealthReports, 1)
	require.Equal(t, uint64(10), st2.NodeHealthReports[0].ReportSeq)

	// 3. Save failure rollback leaves presenceSeq intact.
	store.failNext = true
	_, err = sm.ApplyBatchNoFinalState(ctx, []AppliedCommand{
		{
			Index: 3,
			Term:  1,
			Command: command.Command{
				Kind: command.KindReportNodeHealth,
				NodeHealth: &state.NodeHealthReport{
					NodeID:              1,
					Status:              state.NodeStatusSuspect,
					ReportSeq:           11,
					ReportedAtUnixMilli: now + 1,
				},
			},
		},
	})
	require.Error(t, err)
	stAfterFail, seqAfterFail, reusedAfterFail := sm.SnapshotForRuntime(ctx, seq1)
	require.True(t, reusedAfterFail)
	require.Equal(t, seq1, seqAfterFail)
	require.Equal(t, uint64(10), stAfterFail.NodeHealthReports[0].ReportSeq)

	// 4. Non-health mutation (Restore with updated Presence) advances presenceSeq.
	updated := sm.Snapshot(ctx)
	updated.Revision++
	updated.AppliedRaftIndex = 4
	updated.Presence.Generations[0].Generation++
	updated.Presence.Generations[0].AppliedRaftIndex = updated.Presence.Generations[0].Generation
	require.NoError(t, sm.Restore(ctx, updated))

	st3, seq3, reused3 := sm.SnapshotForRuntime(ctx, seq1)
	require.False(t, reused3)
	require.NotEqual(t, seq1, seq3)
	require.NotNil(t, st3.Presence)
	require.Equal(t, updated.Presence.Generations[0].Generation, st3.Presence.Generations[0].Generation)

	// 5. Reset advances presenceSeq too.
	sm.Reset()
	st4, seq4, reused4 := sm.SnapshotForRuntime(ctx, seq3)
	require.False(t, reused4)
	require.NotEqual(t, seq3, seq4)
	require.Zero(t, st4.Revision)

	// 6. Allocation budget check on 256-slot presence state.
	require.NoError(t, sm.Restore(ctx, updated))
	_, hotSeq, _ := sm.SnapshotForRuntime(ctx, 0)
	fullBench := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_ = sm.Snapshot(ctx)
		}
	})
	reuseBench := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			_, _, _ = sm.SnapshotForRuntime(ctx, hotSeq)
		}
	})
	require.Less(t, reuseBench.AllocedBytesPerOp(), fullBench.AllocedBytesPerOp()/2,
		"reused SnapshotForRuntime should skip PresenceState.Clone")
}
