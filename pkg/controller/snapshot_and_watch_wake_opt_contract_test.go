package controller

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller/command"
	"github.com/WuKongIM/WuKongIM/pkg/controller/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/controller/state"
	"github.com/WuKongIM/WuKongIM/pkg/controller/statefile"
	"github.com/stretchr/testify/require"
)

func seedControllerState256Presence(t *testing.T, rev uint64) ClusterState {
	t.Helper()
	st := runtimeContractState(t, rev)
	st.Config.HashSlotCount = 256
	st.HashSlots.SlotCount = 256
	st.HashSlots.Ranges = []HashSlotRange{{From: 0, To: 255, SlotID: 1}}
	gens := make([]PresenceGeneration, 256)
	for i := range gens {
		gens[i] = PresenceGeneration{
			Fence:            PresenceFence{HashSlot: uint16(i), SlotID: 1, LeaderNodeID: 1, LeaderTerm: 1, ConfigEpoch: 1},
			OwnerSetEpoch:    1,
			ServingBoot:      100,
			Generation:       uint64(i + 1),
			AppliedRaftIndex: uint64(i + 1),
		}
	}
	st.Presence = &PresenceState{
		RosterRevision: 1,
		OwnerSet: PresenceOwnerSet{
			Epoch:  1,
			Owners: []PresenceOwner{{NodeID: 1, Addr: "n1", JoinState: NodeJoinStateActive, CapabilityGeneration: 100}},
		},
		Generations: gens,
	}
	st.Normalize()
	chk, err := state.Checksum(st)
	require.NoError(t, err)
	st.Checksum = chk
	return st
}

// TestRuntimeWatchWakeAndPresenceReuseOptContract verifies failure modes for
// Runtime.WatchWake, HasLocalTasks, LocalStateWithoutPresence,
// LocalStateIfPresenceUnchanged, and publishFromState presence reuse:
//  1. When WatchWake() is called and Watch() is NOT called, publishFromState
//     signals WatchWake without cloning StateEvent into r.watch.
//  2. When Watch() IS called (or WatchWake() was never called), r.watch receives
//     detached StateEvents identically to existing semantics.
//  3. Across health-only FSM updates, publishFromState and
//     LocalStateIfPresenceUnchanged preserve presenceSeq and skip PresenceState.Clone(),
//     while LocalState() still returns a full detached ClusterState.
//  4. Non-health FSM changes advance presenceSeq so LocalStateIfPresenceUnchanged
//     returns reused == false with the updated detached Presence.
//  5. HasLocalTasks returns (false, true, nil) with 0 allocs when idle and
//     (true, true, nil) when tasks are present.
func TestRuntimeWatchWakeAndPresenceReuseOptContract(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store := statefile.New(filepath.Join(dir, "cluster-state.json"))
	sm, err := fsm.New(store)
	require.NoError(t, err)

	base := seedControllerState256Presence(t, 10)
	require.NoError(t, sm.Restore(ctx, base))

	rt, err := NewRuntime(RuntimeConfig{
		NodeID:    1,
		Addr:      "n1",
		StateDir:  dir,
		ClusterID: base.ClusterID,
		Role:      RuntimeRoleVoter,
		Voters:    []Voter{{NodeID: 1, Addr: "n1"}},
	})
	require.NoError(t, err)
	rt.sm = sm

	// Subscribe to WatchWake ONLY (no Watch() caller).
	wake := rt.WatchWake()
	require.NoError(t, rt.publishFromState(ctx))
	select {
	case <-wake:
	default:
		t.Fatal("expected WatchWake signal after publishFromState")
	}
	require.Empty(t, rt.watch, "wake-only mode must not populate legacy r.watch channel")

	// Initial LocalStateIfPresenceUnchanged with seq 0 returns full Presence.
	st1, seq1, reused1, err := rt.LocalStateIfPresenceUnchanged(ctx, 0)
	require.NoError(t, err)
	require.False(t, reused1)
	require.NotZero(t, seq1)
	require.NotNil(t, st1.Presence)
	require.Len(t, st1.Presence.Generations, 256)

	// Apply a health-only update in sm, then publishFromState.
	now := time.Now().UTC().UnixMilli()
	_, err = sm.ApplyBatchNoFinalState(ctx, []fsm.AppliedCommand{
		{
			Index: base.AppliedRaftIndex + 1,
			Term:  1,
			Command: command.Command{
				Kind: command.KindReportNodeHealth,
				NodeHealth: &state.NodeHealthReport{
					NodeID:              1,
					Status:              state.NodeStatusAlive,
					RuntimeReady:        true,
					ReportSeq:           7,
					ReportedAtUnixMilli: now,
				},
			},
		},
	})
	require.NoError(t, err)
	require.NoError(t, rt.publishFromState(ctx))
	select {
	case <-wake:
	default:
		t.Fatal("expected WatchWake signal after health publish")
	}
	require.Empty(t, rt.watch)

	// Health-only publish must keep presenceSeq unchanged and return reused == true.
	st2, seq2, reused2, err := rt.LocalStateIfPresenceUnchanged(ctx, seq1)
	require.NoError(t, err)
	require.True(t, reused2)
	require.Equal(t, seq1, seq2)
	require.Nil(t, st2.Presence)
	require.Len(t, st2.NodeHealthReports, 1)
	require.Equal(t, uint64(7), st2.NodeHealthReports[0].ReportSeq)

	// Full LocalState must STILL return complete detached Presence + updated health.
	full, err := rt.LocalState(ctx)
	require.NoError(t, err)
	require.NotNil(t, full.Presence)
	require.Len(t, full.Presence.Generations, 256)
	require.Equal(t, uint64(7), full.NodeHealthReports[0].ReportSeq)
	full.Presence.Generations[0].Generation = 888888
	fullAgain, err := rt.LocalState(ctx)
	require.NoError(t, err)
	require.Equal(t, uint64(1), fullAgain.Presence.Generations[0].Generation)

	// LocalStateWithoutPresence omits Presence while copying updated health.
	noPres, err := rt.LocalStateWithoutPresence(ctx)
	require.NoError(t, err)
	require.Nil(t, noPres.Presence)
	require.Equal(t, uint64(7), noPres.NodeHealthReports[0].ReportSeq)

	// HasLocalTasks must be 0 allocs when idle and true when a task exists.
	hasTasks, ready, err := rt.HasLocalTasks(ctx)
	require.NoError(t, err)
	require.True(t, ready)
	require.False(t, hasTasks)
	allocs := testing.AllocsPerRun(20, func() {
		_, _, _ = rt.HasLocalTasks(ctx)
	})
	require.Equal(t, float64(0), allocs, "HasLocalTasks must not allocate")

	// Non-health publish advances presenceSeq and exposes tasks.
	next := fullAgain.Clone()
	next.Revision++
	next.AppliedRaftIndex++
	next.Presence.Generations[0].Generation = 999
	next.Presence.Generations[0].AppliedRaftIndex = 999
	next.Tasks = []ReconcileTask{{
		TaskID:           "t-1",
		SlotID:           1,
		Kind:             TaskKindBootstrap,
		Step:             TaskStepCreateSlot,
		TargetNode:       next.Slots[0].PreferredLeader,
		TargetPeers:      []uint64{1},
		ConfigEpoch:      next.Slots[0].ConfigEpoch,
		CompletionPolicy: TaskCompletionPolicyAllTargetPeers,
		Status:           TaskStatusPending,
	}}
	next.Normalize()
	require.NoError(t, sm.Restore(ctx, next))

	// Calling Watch() re-enables full StateEvent delivery.
	watchCh := rt.Watch()
	require.NoError(t, rt.publishFromState(ctx))
	select {
	case ev := <-watchCh:
		require.Equal(t, next.Revision, ev.State.Revision)
		require.Equal(t, uint64(999), ev.State.Presence.Generations[0].Generation)
	default:
		t.Fatal("expected StateEvent on Watch() once Watch() was observed")
	}

	st3, seq3, reused3, err := rt.LocalStateIfPresenceUnchanged(ctx, seq1)
	require.NoError(t, err)
	require.False(t, reused3)
	require.NotEqual(t, seq1, seq3)
	require.NotNil(t, st3.Presence)
	require.Equal(t, uint64(999), st3.Presence.Generations[0].Generation)

	hasTasks2, ready2, err := rt.HasLocalTasks(ctx)
	require.NoError(t, err)
	require.True(t, ready2)
	require.True(t, hasTasks2)

	// Allocation check: publishFromState on health-only state must avoid 20 KiB Presence clone.
	healthOnlyBench := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		// Switch a fresh runtime into wake-only mode for clean measurement.
		rt2, err := NewRuntime(RuntimeConfig{
			NodeID: 1, Addr: "n1", StateDir: dir, ClusterID: base.ClusterID, Role: RuntimeRoleVoter, Voters: []Voter{{NodeID: 1, Addr: "n1"}},
		})
		if err != nil {
			b.Fatal(err)
		}
		rt2.sm = sm
		wake2 := rt2.WatchWake()
		if err := rt2.publishFromState(ctx); err != nil {
			b.Fatal(err)
		}
		<-wake2
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := rt2.publishFromState(ctx); err != nil {
				b.Fatal(err)
			}
			select {
			case <-wake2:
			default:
			}
		}
	})
	require.Less(t, healthOnlyBench.AllocedBytesPerOp(), int64(10*1024),
		"wake-only publishFromState with unchanged Presence should not clone 20 KiB PresenceState")
}
