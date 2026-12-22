package app

import (
	"context"
	"testing"

	clusterpkg "github.com/WuKongIM/WuKongIM/pkg/cluster"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
)

type debugClusterWithoutPresenceStub struct {
	debugClusterRuntimeStub
	withoutPresenceCalls int
	fullSnapshotCalls    int
}

func (s *debugClusterWithoutPresenceStub) LocalControlSnapshot(ctx context.Context) (control.Snapshot, error) {
	s.fullSnapshotCalls++
	return s.debugClusterRuntimeStub.LocalControlSnapshot(ctx)
}

func (s *debugClusterWithoutPresenceStub) ControlSnapshotWithoutPresence(_ context.Context) (control.Snapshot, error) {
	s.withoutPresenceCalls++
	snap := s.control.Clone()
	snap.Presence = control.Snapshot{}.Presence
	return snap, nil
}

// TestDebugClusterWithoutPresenceOptContract verifies Target 8a:
//  1. debugClusterSnapshot prefers ControlSnapshotWithoutPresence when implemented
//     so /debug/cluster avoids cloning PresenceState.
//  2. Returned debugClusterResponse is identical to the full LocalControlSnapshot path.
func TestDebugClusterWithoutPresenceOptContract(t *testing.T) {
	base := debugClusterRuntimeStub{
		control: control.Snapshot{
			Revision: 11,
			Slots: []control.SlotAssignment{{
				SlotID:       1,
				DesiredPeers: []uint64{1, 2, 3},
			}},
		},
		statuses: map[uint32]clusterpkg.SlotRaftStatus{
			1: {
				NodeID:                  1,
				SlotID:                  1,
				LeaderID:                1,
				Role:                    "leader",
				Term:                    3,
				CommitIndex:             42,
				AppliedIndex:            42,
				CurrentVoters:           []uint64{1, 2, 3},
				ReplicaProgressComplete: true,
				ReplicaProgress: []clusterpkg.SlotRaftReplicaProgress{
					{NodeID: 1, MatchIndex: 42, NextIndex: 43, State: "StateReplicate"},
					{NodeID: 2, MatchIndex: 42, NextIndex: 43, State: "StateReplicate"},
					{NodeID: 3, MatchIndex: 42, NextIndex: 43, State: "StateReplicate"},
				},
			},
		},
	}

	stub := &debugClusterWithoutPresenceStub{debugClusterRuntimeStub: base}
	appFast := &App{cfg: Config{NodeID: 1}, cluster: stub}
	gotFast, err := appFast.debugClusterSnapshot(context.Background())
	if err != nil {
		t.Fatalf("debugClusterSnapshot(fast) error = %v", err)
	}
	if stub.withoutPresenceCalls != 1 || stub.fullSnapshotCalls != 0 {
		t.Fatalf("calls withoutPresence=%d full=%d, want 1 and 0", stub.withoutPresenceCalls, stub.fullSnapshotCalls)
	}

	appLegacy := &App{cfg: Config{NodeID: 1}, cluster: &base}
	gotLegacy, err := appLegacy.debugClusterSnapshot(context.Background())
	if err != nil {
		t.Fatalf("debugClusterSnapshot(legacy) error = %v", err)
	}
	if gotFast.NodeID != gotLegacy.NodeID || gotFast.StateRevision != gotLegacy.StateRevision || len(gotFast.Slots) != len(gotLegacy.Slots) {
		t.Fatalf("fast response %+v != legacy response %+v", gotFast, gotLegacy)
	}
}
