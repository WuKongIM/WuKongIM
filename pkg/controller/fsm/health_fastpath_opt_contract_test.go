package fsm

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/controller/command"
	"github.com/WuKongIM/WuKongIM/pkg/controller/state"
	"github.com/WuKongIM/WuKongIM/pkg/controller/statefile"
	"github.com/stretchr/testify/require"
)

type failingSaveStore struct {
	inner    Store
	failNext bool
}

func (s *failingSaveStore) Load(ctx context.Context) (state.ClusterState, error) {
	return s.inner.Load(ctx)
}

func (s *failingSaveStore) Save(ctx context.Context, st state.ClusterState) error {
	if s.failNext {
		s.failNext = false
		return errors.New("injected save failure")
	}
	return s.inner.Save(ctx, st)
}

// TestApplyBatchHealthFastPathIsolationAndRollbackContracts verifies that
// health-report batches preserve exact transactional rollback on save error,
// exact semantic reject/noop outcomes, and strict slice isolation on sm.state.
func TestApplyBatchHealthFastPathIsolationAndRollbackContracts(t *testing.T) {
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
	beforeSnap := sm.Snapshot(ctx)
	now := time.Now().UTC().UnixMilli()

	// 1. Valid health report advances AppliedRaftIndex and updates NodeHealthReports.
	res, err := sm.ApplyBatch(ctx, []AppliedCommand{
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
	require.Len(t, res.Results, 1)
	require.True(t, res.Results[0].Updated)
	require.False(t, res.Results[0].Changed)
	require.Equal(t, uint64(2), res.FinalState.AppliedRaftIndex)
	require.Equal(t, beforeSnap.Presence, res.FinalState.Presence)

	// 2. Identical health report (same fields except Raft index) must be Noop/ReasonNoChange.
	resNoop, err := sm.ApplyBatch(ctx, []AppliedCommand{
		{
			Index: 3,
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
	require.True(t, resNoop.Results[0].Noop)
	require.Equal(t, ReasonNoChange, resNoop.Results[0].Reason)
	require.Equal(t, uint64(3), resNoop.FinalState.AppliedRaftIndex)

	// 3. Invalid node ID must be rejected without losing existing health reports.
	resReject, err := sm.ApplyBatch(ctx, []AppliedCommand{
		{
			Index: 4,
			Term:  1,
			Command: command.Command{
				Kind: command.KindReportNodeHealth,
				NodeHealth: &state.NodeHealthReport{
					NodeID:              999,
					Status:              state.NodeStatusAlive,
					ReportSeq:           2,
					ReportedAtUnixMilli: now + 1,
				},
			},
		},
	})
	require.NoError(t, err)
	require.True(t, resReject.Results[0].Rejected)
	require.Equal(t, ReasonInvalidState, resReject.Results[0].Reason)
	require.Len(t, sm.Snapshot(ctx).NodeHealthReports, 1)

	// 4. Save failure must roll back in-memory sm.state completely.
	snapBeforeFail := sm.Snapshot(ctx)
	store.failNext = true
	_, err = sm.ApplyBatch(ctx, []AppliedCommand{
		{
			Index: 5,
			Term:  1,
			Command: command.Command{
				Kind: command.KindReportNodeHealth,
				NodeHealth: &state.NodeHealthReport{
					NodeID:              1,
					Status:              state.NodeStatusSuspect,
					ReportSeq:           3,
					ReportedAtUnixMilli: now + 2,
				},
			},
		},
	})
	require.Error(t, err)
	require.True(t, sm.IsDegraded())
	snapAfterFail := sm.Snapshot(ctx)
	require.Equal(t, snapBeforeFail.AppliedRaftIndex, snapAfterFail.AppliedRaftIndex)
	require.Equal(t, snapBeforeFail.NodeHealthReports, snapAfterFail.NodeHealthReports)
	require.Equal(t, snapBeforeFail.Checksum, snapAfterFail.Checksum)

	// 5. Subsequent valid batch recovers degraded state and sorts multiple NodeHealthReports.
	resMulti, err := sm.ApplyBatch(ctx, []AppliedCommand{
		{
			Index: 4, // already applied -> Noop/ReasonAlreadyApplied
			Term:  1,
			Command: command.Command{
				Kind: command.KindReportNodeHealth,
			},
		},
		{
			Index: 5,
			Term:  1,
			Command: command.Command{
				Kind: command.KindReportNodeHealth,
				NodeHealth: &state.NodeHealthReport{
					NodeID:              1,
					Status:              state.NodeStatusAlive,
					RuntimeReady:        true,
					ReportSeq:           4,
					ReportedAtUnixMilli: now + 3,
				},
			},
		},
	})
	require.NoError(t, err)
	require.False(t, sm.IsDegraded())
	require.True(t, resMulti.Results[0].Noop)
	require.Equal(t, ReasonAlreadyApplied, resMulti.Results[0].Reason)
	require.True(t, resMulti.Results[1].Updated)
	require.Equal(t, uint64(4), sm.Snapshot(ctx).NodeHealthReports[0].ReportSeq)

	// 6. Metadata() matches Snapshot() without cloning, and ApplyBatchNoFinalState matches ApplyBatch.
	meta := sm.Metadata()
	snap := sm.Snapshot(ctx)
	require.Equal(t, snap.Revision, meta.Revision)
	require.Equal(t, snap.AppliedRaftIndex, meta.AppliedRaftIndex)
	require.Equal(t, len(snap.Slots), meta.SlotCount)
	require.Equal(t, snap.Checksum, meta.Checksum)

	noFinalResults, err := sm.ApplyBatchNoFinalState(ctx, []AppliedCommand{
		{
			Index: 6,
			Term:  1,
			Command: command.Command{
				Kind: command.KindReportNodeHealth,
				NodeHealth: &state.NodeHealthReport{
					NodeID:              1,
					Status:              state.NodeStatusAlive,
					RuntimeReady:        true,
					ReportSeq:           5,
					ReportedAtUnixMilli: now + 4,
				},
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, noFinalResults, 1)
	require.True(t, noFinalResults[0].Updated)
	require.Equal(t, uint64(6), noFinalResults[0].AppliedRaftIndex)
	require.Equal(t, uint64(6), sm.Metadata().AppliedRaftIndex)
	require.Equal(t, uint64(5), sm.Snapshot(ctx).NodeHealthReports[0].ReportSeq)
}

func seedPresence256ForTest(sm *StateMachine) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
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
	sm.state.Normalize()
}

func BenchmarkControllerApplyBatchHealthCheckpointMode256Presence(b *testing.B) {
	ctx := context.Background()
	store := statefile.New(filepath.Join(b.TempDir(), "cluster-state.json"))
	sm, err := New(store, WithCheckpointPolicy(1<<20, time.Hour))
	if err != nil {
		b.Fatalf("New: %v", err)
	}
	initCmd := initCommand()
	initCmd.Init.Config.HashSlotCount = 256
	if _, err := sm.Apply(ctx, 1, initCmd); err != nil {
		b.Fatalf("Apply(init): %v", err)
	}
	seedPresence256ForTest(sm)

	now := time.Now().UTC().UnixMilli()
	idx := uint64(1000)
	b.Run("ApplyBatch", func(b *testing.B) {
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
	})
	b.Run("ApplyBatchNoFinalState", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := range b.N {
			idx++
			results, err := sm.ApplyBatchNoFinalState(ctx, []AppliedCommand{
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
			if err != nil || len(results) != 1 {
				b.Fatalf("ApplyBatchNoFinalState: err=%v results=%d", err, len(results))
			}
		}
	})
}
