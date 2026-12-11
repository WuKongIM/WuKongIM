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

// TestApplyBatchCloneIsolationContracts verifies that removing redundant
// internal clones in StateMachine.ApplyBatch preserves strict mutation
// isolation between returned BatchApplyResult.FinalState, Snapshot(), and
// internal StateMachine state across health reports and presence mutations.
func TestApplyBatchCloneIsolationContracts(t *testing.T) {
	ctx := context.Background()
	sm, _ := initializedStateMachine(t, 1)

	now := time.Now().UTC().UnixMilli()
	batch, err := sm.ApplyBatch(ctx, []AppliedCommand{
		{
			Index: 2,
			Term:  1,
			Command: command.Command{
				Kind: command.KindReportNodeHealth,
				NodeHealth: &state.NodeHealthReport{
					NodeID:                  1,
					Status:                  state.NodeStatusAlive,
					RuntimeReady:            true,
					ObservedControlRevision: 1,
					ObservedSlotRevision:    1,
					ReportSeq:               1,
					ReportedAtUnixMilli:     now,
				},
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, batch.Results, 1)
	require.Equal(t, uint64(2), batch.FinalState.AppliedRaftIndex)

	// Mutating FinalState slices must NOT corrupt sm.Snapshot().
	batch.FinalState.Nodes[0].Addr = "mutated-addr"
	if len(batch.FinalState.Slots) > 0 && len(batch.FinalState.Slots[0].DesiredPeers) > 0 {
		batch.FinalState.Slots[0].DesiredPeers[0] = 999
	}
	if len(batch.FinalState.NodeHealthReports) > 0 {
		batch.FinalState.NodeHealthReports[0].ReportSeq = 999999
	}

	snap := sm.Snapshot(ctx)
	require.NotEqual(t, "mutated-addr", snap.Nodes[0].Addr)
	if len(snap.Slots) > 0 && len(snap.Slots[0].DesiredPeers) > 0 {
		require.NotEqual(t, uint64(999), snap.Slots[0].DesiredPeers[0])
	}
	require.Equal(t, uint64(1), snap.NodeHealthReports[0].ReportSeq)

	// Replaying an already-applied index must return Noop/ReasonAlreadyApplied.
	replay, err := sm.ApplyBatch(ctx, []AppliedCommand{
		{Index: 2, Term: 1, Command: command.Command{Kind: command.KindReportNodeHealth}},
	})
	require.NoError(t, err)
	require.True(t, replay.Results[0].Noop)
	require.Equal(t, ReasonAlreadyApplied, replay.Results[0].Reason)
}

func BenchmarkControllerApplyBatchHealthWith256Presence(b *testing.B) {
	ctx := context.Background()
	store := statefile.New(filepath.Join(b.TempDir(), "cluster-state.json"))
	sm, err := New(store)
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	initCmd := initCommand()
	initCmd.Init.Config.HashSlotCount = 256
	if _, err := sm.Apply(ctx, 1, initCmd); err != nil {
		b.Fatalf("Apply(init): %v", err)
	}

	// Seed 256 presence generations directly on FSM state to reflect steady-state
	// 256-hash-slot clusters where PresenceState is ~20 KiB.
	sm.mu.Lock()
	gens := make([]state.PresenceGeneration, sm.state.HashSlots.SlotCount)
	for i := range gens {
		slotID := uint32(1)
		for _, r := range sm.state.HashSlots.Ranges {
			if uint16(i) >= r.From && uint16(i) <= r.To {
				slotID = r.SlotID
				break
			}
		}
		gens[i] = state.PresenceGeneration{
			Fence: state.PresenceFence{
				HashSlot:     uint16(i),
				SlotID:       slotID,
				LeaderNodeID: 1,
				LeaderTerm:   2,
				ConfigEpoch:  1,
			},
			OwnerSetEpoch:    1,
			ServingBoot:      100,
			Generation:       uint64(i + 10),
			AppliedRaftIndex: uint64(i + 10),
		}
	}
	owners := make([]state.PresenceOwner, len(sm.state.Nodes))
	for i, n := range sm.state.Nodes {
		owners[i] = state.PresenceOwner{
			NodeID:               n.NodeID,
			Addr:                 n.Addr,
			JoinState:            n.JoinState,
			CapabilityGeneration: 100 + n.NodeID,
		}
	}
	sm.state.Presence = &state.PresenceState{
		RosterRevision: 1,
		OwnerSet: state.PresenceOwnerSet{
			Epoch:  1,
			Owners: owners,
		},
		Generations: gens,
	}
	sm.mu.Unlock()

	now := time.Now().UTC().UnixMilli()
	idx := uint64(1000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		idx++
		res, err := sm.ApplyBatch(ctx, []AppliedCommand{
			{
				Index: idx,
				Term:  1,
				Command: command.Command{
					Kind: command.KindReportNodeHealth,
					NodeHealth: &state.NodeHealthReport{
						NodeID:                  1,
						Status:                  state.NodeStatusAlive,
						RuntimeReady:            true,
						ObservedControlRevision: 1,
						ObservedSlotRevision:    1,
						ReportSeq:               uint64(i + 1),
						ReportedAtUnixMilli:     now + int64(i),
					},
				},
			},
		})
		if err != nil || len(res.Results) != 1 {
			b.Fatalf("ApplyBatch: err=%v results=%d", err, len(res.Results))
		}
	}
}
