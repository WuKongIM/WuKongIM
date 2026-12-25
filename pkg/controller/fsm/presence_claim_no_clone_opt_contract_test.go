package fsm

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller/command"
	"github.com/WuKongIM/WuKongIM/pkg/controller/state"
	"github.com/stretchr/testify/require"
)

// TestApplyClaimPresenceGenerationNoFullCloneOptContract enforces the Round 22
// contract for applyClaimPresenceGeneration:
//  1. Updating an existing HashSlot in a normalized 256-slot ClusterState
//     preserves exact Revision, UpdatedAt, PresenceGeneration, and IsNormalized()
//     without performing a full ClusterState.Clone() (~20 KiB/call).
//  2. Inserting a missing HashSlot maintains strictly sorted Generations order
//     and IsNormalized() == true.
//  3. Validation failure rolls back Revision, UpdatedAt, and Presence.Generations
//     identically for both replace and insert paths without leaking stale data.
//  4. Unnormalized ClusterState input falls back cleanly and normalizes identically.
func TestApplyClaimPresenceGenerationNoFullCloneOptContract(t *testing.T) {
	buildNormalizedState := func(t *testing.T, skipSlot int) (*StateMachine, state.ClusterState, []state.PresenceCapabilities) {
		t.Helper()
		ctx := context.Background()
		sm, _ := newTestStateMachine(t)
		initCmd := initCommand()
		initCmd.Init.Config.HashSlotCount = 256
		applyOK(t, sm, 1, initCmd)
		applyOK(t, sm, 2, semanticEnsure(sm.Snapshot(ctx)))
		st := sm.Snapshot(ctx)
		require.NotNil(t, st.Presence)
		require.True(t, st.IsNormalized())

		caps := make([]state.PresenceCapabilities, 0, len(st.Nodes))
		for _, n := range st.Nodes {
			if n.JoinState != state.NodeJoinStateRemoved {
				caps = append(caps, state.PresenceCapabilities{
					NodeID:                   n.NodeID,
					BootID:                   100 + n.NodeID,
					ControllerStateVersion:   2,
					ControllerCommandVersion: 2,
					PresenceProtocolVersion:  1,
				})
			}
		}

		// Ensure every SlotID referenced by HashSlots.Ranges has a SlotAssignment.
		if len(st.Slots) == 0 {
			seenSlot := make(map[uint32]struct{}, len(st.HashSlots.Ranges))
			peers := make([]uint64, 0, len(st.Nodes))
			for _, n := range st.Nodes {
				if len(peers) < int(st.Config.ReplicaCount) {
					peers = append(peers, n.NodeID)
				}
			}
			for _, r := range st.HashSlots.Ranges {
				if _, ok := seenSlot[r.SlotID]; ok {
					continue
				}
				seenSlot[r.SlotID] = struct{}{}
				st.Slots = append(st.Slots, state.SlotAssignment{
					SlotID:       r.SlotID,
					DesiredPeers: append([]uint64(nil), peers...),
					ConfigEpoch:  1,
				})
			}
		}

		// Populate 256 (or 255) generations matching existing HashSlots ranges.
		slotFor := func(hs uint16) (uint32, uint64, uint64) {
			for _, r := range st.HashSlots.Ranges {
				if hs >= r.From && hs <= r.To {
					for _, s := range st.Slots {
						if s.SlotID == r.SlotID {
							return s.SlotID, s.DesiredPeers[0], s.ConfigEpoch
						}
					}
				}
			}
			t.Fatalf("hash slot %d not mapped", hs)
			return 0, 0, 0
		}

		gens := make([]state.PresenceGeneration, 0, 256)
		for i := 0; i < int(st.Config.HashSlotCount); i++ {
			if i == skipSlot {
				continue
			}
			slotID, leaderID, cfgEpoch := slotFor(uint16(i))
			gens = append(gens, state.PresenceGeneration{
				Fence: state.PresenceFence{
					HashSlot:     uint16(i),
					SlotID:       slotID,
					LeaderNodeID: leaderID,
					LeaderTerm:   2,
					ConfigEpoch:  cfgEpoch,
				},
				OwnerSetEpoch:      st.Presence.OwnerSet.Epoch,
				ServingBoot:        100 + leaderID,
				Generation:         uint64(10 + i),
				PreviousGeneration: 0,
				AppliedRaftIndex:   uint64(10 + i),
			})
		}
		st.Presence.Generations = gens
		st.Normalize()
		require.NoError(t, st.Validate())
		require.True(t, st.IsNormalized())
		return sm, st, caps
	}

	makeClaimCmd := func(st state.ClusterState, caps []state.PresenceCapabilities, hs uint16, expectedGen uint64, issuedAt time.Time) command.Command {
		var slotID uint32
		var leaderID, cfgEpoch uint64
		for _, r := range st.HashSlots.Ranges {
			if hs >= r.From && hs <= r.To {
				for _, s := range st.Slots {
					if s.SlotID == r.SlotID {
						slotID, leaderID, cfgEpoch = s.SlotID, s.DesiredPeers[0], s.ConfigEpoch
					}
				}
			}
		}
		rev := st.Revision
		return command.Command{
			Kind:                 command.KindClaimPresenceGeneration,
			ExpectedRevision:     &rev,
			IssuedAt:             issuedAt,
			PresenceCapabilities: caps,
			PresenceClaim: &command.ClaimPresenceGeneration{
				Fence: state.PresenceFence{
					HashSlot:     hs,
					SlotID:       slotID,
					LeaderNodeID: leaderID,
					LeaderTerm:   3,
					ConfigEpoch:  cfgEpoch,
				},
				OwnerSetEpoch:      st.Presence.OwnerSet.Epoch,
				ServingBoot:        100 + leaderID,
				ExpectedGeneration: expectedGen,
			},
		}
	}

	t.Run("replace_existing_skips_full_clone", func(t *testing.T) {
		sm, base, caps := buildNormalizedState(t, -1)
		issued := time.Date(2026, 12, 25, 2, 0, 0, 0, time.FixedZone("CST", 8*3600))
		targetHS := uint16(123)
		origGen := base.Presence.Generations[targetHS].Generation

		next := base.Clone()
		cmd := makeClaimCmd(next, caps, targetHS, origGen, issued)
		res := sm.applyClaimPresenceGeneration(&next, 1000, cmd)
		require.True(t, res.Changed)
		require.False(t, res.Rejected)
		require.NotNil(t, res.PresenceGeneration)
		require.Equal(t, uint64(1000), res.PresenceGeneration.Generation)
		require.Equal(t, origGen, res.PresenceGeneration.PreviousGeneration)
		require.Equal(t, base.Revision+1, next.Revision)
		require.Equal(t, issued.UTC(), next.UpdatedAt)
		require.True(t, next.IsNormalized())
		require.NoError(t, next.Validate())

		// Allocation check: updating 1 slot out of 256 must NOT allocate a full ~20 KiB ClusterState/Generations clone.
		work := base.Clone()
		idx := uint64(2000)
		expected := work.Presence.Generations[targetHS].Generation
		runtime.GC()
		var mBefore, mAfter runtime.MemStats
		runtime.ReadMemStats(&mBefore)
		const iters = 100
		for i := 0; i < iters; i++ {
			c := makeClaimCmd(work, caps, targetHS, expected, issued)
			r := sm.applyClaimPresenceGeneration(&work, idx, c)
			if !r.Changed || r.Rejected {
				t.Fatalf("iteration %d failed: %+v", i, r)
			}
			expected = idx
			idx++
		}
		runtime.ReadMemStats(&mAfter)
		bytesPerOp := (mAfter.TotalAlloc - mBefore.TotalAlloc) / iters
		require.Less(t, bytesPerOp, uint64(4096), "applyClaimPresenceGeneration must avoid cloning all 256 Generations (~20 KiB/op), got %d B/op", bytesPerOp)
	})

	t.Run("insert_missing_keeps_sorted_order", func(t *testing.T) {
		sm, base, caps := buildNormalizedState(t, 100)
		require.Len(t, base.Presence.Generations, 255)
		issued := time.Date(2026, 12, 25, 2, 1, 0, 0, time.UTC)

		next := base.Clone()
		cmd := makeClaimCmd(next, caps, 100, 0, issued)
		res := sm.applyClaimPresenceGeneration(&next, 500, cmd)
		require.True(t, res.Changed)
		require.False(t, res.Rejected)
		require.Len(t, next.Presence.Generations, 256)
		require.Equal(t, uint16(100), next.Presence.Generations[100].Fence.HashSlot)
		require.Equal(t, uint64(500), next.Presence.Generations[100].Generation)
		require.True(t, next.IsNormalized())
		require.NoError(t, next.Validate())
	})

	t.Run("rollback_on_validate_failure_replace_and_insert", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			skipSlot int
			targetHS uint16
		}{
			{name: "replace", skipSlot: -1, targetHS: 42},
			{name: "insert", skipSlot: 42, targetHS: 42},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sm, base, caps := buildNormalizedState(t, tc.skipSlot)
				// Corrupt ClusterID (which IsNormalized does not reject, but Validate rejects)
				// to force next.Validate() failure after mutation.
				base.ClusterID = ""
				require.True(t, base.IsNormalized())
				require.Error(t, base.Validate())

				beforeSnap := base.Clone()
				var expectedGen uint64
				if tc.skipSlot < 0 {
					expectedGen = base.Presence.Generations[tc.targetHS].Generation
				}
				cmd := makeClaimCmd(base, caps, tc.targetHS, expectedGen, time.Now().UTC())
				res := sm.applyClaimPresenceGeneration(&base, 900, cmd)
				require.True(t, res.Rejected)
				require.Equal(t, ReasonInvalidState, res.Reason)
				require.Equal(t, beforeSnap.Revision, base.Revision)
				require.Equal(t, beforeSnap.UpdatedAt, base.UpdatedAt)
				require.Equal(t, beforeSnap.Presence.Generations, base.Presence.Generations)
			})
		}
	})

	t.Run("unnormalized_state_fallback_normalizes", func(t *testing.T) {
		sm, base, caps := buildNormalizedState(t, -1)
		// Reverse Generations order so IsNormalized() is false.
		gens := base.Presence.Generations
		gens[0], gens[len(gens)-1] = gens[len(gens)-1], gens[0]
		require.False(t, base.IsNormalized())

		var expectedGen uint64
		for _, g := range base.Presence.Generations {
			if g.Fence.HashSlot == 7 {
				expectedGen = g.Generation
				break
			}
		}
		cmd := makeClaimCmd(base, caps, 7, expectedGen, time.Now().UTC())
		res := sm.applyClaimPresenceGeneration(&base, 700, cmd)
		require.True(t, res.Changed)
		require.False(t, res.Rejected)
		require.True(t, base.IsNormalized())
		require.NoError(t, base.Validate())
	})
}
