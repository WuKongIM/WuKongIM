package cluster

import (
	"fmt"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
	"github.com/WuKongIM/WuKongIM/pkg/cluster/tasks"
	controller "github.com/WuKongIM/WuKongIM/pkg/controller"
)

func buildLargeControlSnapshot(slotCount int) control.Snapshot {
	reportedAt := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	slots := make([]control.SlotAssignment, slotCount)
	ranges := make([]control.HashSlotRange, slotCount)
	gens := make([]controller.PresenceGeneration, slotCount)
	for i := range slotCount {
		slotID := uint32(i + 1)
		slots[i] = control.SlotAssignment{
			SlotID:          slotID,
			DesiredPeers:    []uint64{1, 2, 3},
			ConfigEpoch:     7,
			PreferredLeader: uint64(i%3 + 1),
		}
		ranges[i] = control.HashSlotRange{
			From:   uint16(i),
			To:     uint16(i),
			SlotID: slotID,
		}
		gens[i] = controller.PresenceGeneration{
			Fence: controller.PresenceFence{
				HashSlot:     uint16(i),
				SlotID:       slotID,
				LeaderNodeID: uint64(i%3 + 1),
				LeaderTerm:   4,
				ConfigEpoch:  7,
			},
			OwnerSetEpoch:      10,
			ServingBoot:        1000 + uint64(i),
			Generation:         200 + uint64(i),
			PreviousGeneration: 100 + uint64(i),
			AppliedRaftIndex:   300 + uint64(i),
		}
	}
	return control.Snapshot{
		ClusterID:    "wk-snapshot-opt-contract",
		Revision:     42,
		ControllerID: 1,
		Nodes: []control.Node{
			{
				NodeID:         1,
				Addr:           "127.0.0.1:7001",
				Roles:          []control.Role{control.RoleController, control.RoleData},
				Status:         control.NodeAlive,
				JoinState:      control.NodeJoinStateActive,
				CapacityWeight: 100,
				Health: control.NodeHealth{
					Status:                  control.NodeAlive,
					Freshness:               control.NodeHealthFresh,
					RuntimeReady:            true,
					ObservedControlRevision: 42,
					ObservedSlotRevision:    42,
					ReportSeq:               99,
					ReportedAt:              reportedAt,
					ReportAge:               time.Second,
					ReportTTL:               15 * time.Second,
				},
			},
			{
				NodeID:         2,
				Addr:           "127.0.0.1:7002",
				Roles:          []control.Role{control.RoleData},
				Status:         control.NodeAlive,
				JoinState:      control.NodeJoinStateActive,
				CapacityWeight: 100,
				Health: control.NodeHealth{
					Status:                  control.NodeAlive,
					Freshness:               control.NodeHealthFresh,
					RuntimeReady:            true,
					ObservedControlRevision: 42,
					ObservedSlotRevision:    42,
					ReportSeq:               98,
					ReportedAt:              reportedAt,
					ReportAge:               time.Second,
					ReportTTL:               15 * time.Second,
				},
			},
		},
		Slots: slots,
		HashSlots: control.HashSlotTable{
			Revision: 42,
			Count:    uint16(slotCount),
			Ranges:   ranges,
		},
		Tasks: []control.ReconcileTask{
			{
				TaskID:           "task-1",
				SlotID:           1,
				Kind:             control.TaskKindLeaderTransfer,
				Step:             control.TaskStepTransferLeader,
				SourceNode:       1,
				TargetNode:       2,
				TargetPeers:      []uint64{1, 2, 3},
				CompletionPolicy: controller.TaskCompletionPolicySingleObserver,
				ParticipantProgress: []controller.TaskParticipantProgress{
					{NodeID: 1, Attempt: 1, Status: controller.TaskParticipantStatusPending},
				},
				ConfigEpoch:         7,
				Attempt:             1,
				Status:              controller.TaskStatusRunning,
				PhaseIndex:          1,
				ObservedConfigIndex: 55,
				ObservedVoters:      []uint64{1, 2, 3},
				ObservedLearners:    nil,
			},
		},
		Presence: &controller.PresenceState{
			RosterRevision: 10,
			OwnerSet: controller.PresenceOwnerSet{
				Epoch: 10,
				Owners: []controller.PresenceOwner{
					{NodeID: 1, Addr: "127.0.0.1:7001", JoinState: controller.NodeJoinStateActive, CapabilityGeneration: 1},
					{NodeID: 2, Addr: "127.0.0.1:7002", JoinState: controller.NodeJoinStateActive, CapabilityGeneration: 2},
				},
			},
			Generations: gens,
		},
	}
}

// TestSnapshotChangesExactFieldEqualityContracts verifies every failure mode
// before eliminating double Snapshot.Clone() and reflect.DeepEqual inside
// snapshotChanges: every sub-field of Nodes/Slots/Tasks/HashSlots must trigger
// the exact change flag, nil-vs-empty slice semantics must match reflect.DeepEqual,
// Presence-only mutations must report zero changes, and inputs must never mutate.
func TestSnapshotChangesExactFieldEqualityContracts(t *testing.T) {
	base := buildLargeControlSnapshot(16)

	if got := snapshotChanges(base, base.Clone()); got != (controlSnapshotChanges{}) {
		t.Fatalf("identical snapshots reported changes: %+v", got)
	}

	// Presence-only change must NOT trigger nodes/slots/tasks/hashSlots.
	presenceOnly := base.Clone()
	presenceOnly.Presence.Generations[0].Generation++
	if got := snapshotChanges(base, presenceOnly); got != (controlSnapshotChanges{}) {
		t.Fatalf("presence-only change reported %+v, want all false", got)
	}

	cases := []struct {
		name   string
		mutate func(*control.Snapshot)
		want   controlSnapshotChanges
	}{
		{
			name:   "node_addr_change",
			mutate: func(s *control.Snapshot) { s.Nodes[1].Addr = "127.0.0.1:9999" },
			want:   controlSnapshotChanges{nodes: true},
		},
		{
			name:   "node_role_change",
			mutate: func(s *control.Snapshot) { s.Nodes[1].Roles = []control.Role{control.RoleController} },
			want:   controlSnapshotChanges{nodes: true},
		},
		{
			name:   "node_health_report_seq_change",
			mutate: func(s *control.Snapshot) { s.Nodes[0].Health.ReportSeq++ },
			want:   controlSnapshotChanges{nodes: true},
		},
		{
			name: "node_health_reported_at_change",
			mutate: func(s *control.Snapshot) {
				s.Nodes[0].Health.ReportedAt = s.Nodes[0].Health.ReportedAt.Add(time.Millisecond)
			},
			want: controlSnapshotChanges{nodes: true},
		},
		{
			name:   "slot_preferred_leader_change",
			mutate: func(s *control.Snapshot) { s.Slots[3].PreferredLeader = 99 },
			want:   controlSnapshotChanges{slots: true},
		},
		{
			name:   "slot_desired_peers_change",
			mutate: func(s *control.Snapshot) { s.Slots[3].DesiredPeers[2] = 4 },
			want:   controlSnapshotChanges{slots: true},
		},
		{
			name:   "task_attempt_change",
			mutate: func(s *control.Snapshot) { s.Tasks[0].Attempt++ },
			want:   controlSnapshotChanges{tasks: true},
		},
		{
			name:   "task_participant_progress_change",
			mutate: func(s *control.Snapshot) { s.Tasks[0].ParticipantProgress[0].LastError = "timeout" },
			want:   controlSnapshotChanges{tasks: true},
		},
		{
			name:   "task_observed_learners_nil_vs_empty_no_change",
			mutate: func(s *control.Snapshot) { s.Tasks[0].ObservedLearners = []uint64{} },
			want:   controlSnapshotChanges{},
		},
		{
			name:   "task_observed_learners_value_change",
			mutate: func(s *control.Snapshot) { s.Tasks[0].ObservedLearners = []uint64{3} },
			want:   controlSnapshotChanges{tasks: true},
		},
		{
			name:   "hash_slots_revision_change",
			mutate: func(s *control.Snapshot) { s.HashSlots.Revision++ },
			want:   controlSnapshotChanges{hashSlots: true},
		},
		{
			name:   "hash_slots_range_change",
			mutate: func(s *control.Snapshot) { s.HashSlots.Ranges[0].SlotID = 2 },
			want:   controlSnapshotChanges{hashSlots: true},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			next := base.Clone()
			tc.mutate(&next)
			if got := snapshotChanges(base, next); got != tc.want {
				t.Fatalf("snapshotChanges(%s) = %+v, want %+v", tc.name, got, tc.want)
			}
		})
	}
}

// TestPreferredLeaderIntentGenerationIsolationContracts verifies that
// preferredLeaderIntentGeneration matches exact (Revision, no Tasks, SlotID,
// ConfigEpoch, PreferredLeader, DesiredPeers) and stays isolated from caller
// mutation of the input Snapshot without cloning unrelated sections like Presence.
func TestPreferredLeaderIntentGenerationIsolationContracts(t *testing.T) {
	snap := buildLargeControlSnapshot(8)
	snap.Tasks = nil
	gen := newPreferredLeaderIntentGeneration(snap)
	defer gen.invalidate()

	intent := tasks.PreferredLeaderIntent{
		Revision:        snap.Revision,
		SlotID:          3,
		ConfigEpoch:     7,
		PreferredLeader: snap.Slots[2].PreferredLeader,
		DesiredPeers:    []uint64{1, 2, 3},
	}
	if !gen.matches(intent) {
		t.Fatal("expected exact intent match")
	}

	// Mutating caller's snap after construction must not affect gen.
	snap.Slots[2].DesiredPeers[0] = 999
	snap.Slots[2].PreferredLeader = 999
	snap.Tasks = []control.ReconcileTask{{TaskID: "late"}}
	if !gen.matches(intent) {
		t.Fatal("caller snapshot mutation aliased preferredLeaderIntentGeneration")
	}

	wrongRev := intent
	wrongRev.Revision++
	if gen.matches(wrongRev) {
		t.Fatal("mismatched revision must not match")
	}
	wrongPeers := intent
	wrongPeers.DesiredPeers = []uint64{1, 2, 4}
	if gen.matches(wrongPeers) {
		t.Fatal("mismatched peers must not match")
	}

	// Snapshot with active tasks must reject all intents.
	withTasks := buildLargeControlSnapshot(4)
	genWithTasks := newPreferredLeaderIntentGeneration(withTasks)
	defer genWithTasks.invalidate()
	if genWithTasks.matches(intent) {
		t.Fatal("snapshot with active tasks must not match")
	}

	// Invalidated generation must reject matching intent.
	gen.invalidate()
	if gen.matches(intent) {
		t.Fatal("invalidated generation must not match")
	}
}

func BenchmarkSnapshotChanges256Slots(b *testing.B) {
	prev := buildLargeControlSnapshot(256)
	next := prev.Clone()
	next.Nodes[0].Health.ReportSeq++
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		got := snapshotChanges(prev, next)
		if !got.nodes || got.slots || got.tasks || got.hashSlots {
			b.Fatalf("unexpected changes: %+v", got)
		}
	}
}

func BenchmarkPreferredLeaderIntentGeneration256Slots(b *testing.B) {
	snap := buildLargeControlSnapshot(256)
	snap.Tasks = nil
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		g := newPreferredLeaderIntentGeneration(snap)
		if g == nil {
			b.Fatal("nil generation")
		}
		g.invalidate()
	}
}

var _ = fmt.Sprintf
