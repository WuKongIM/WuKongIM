package cluster

import (
	"slices"

	"github.com/WuKongIM/WuKongIM/pkg/cluster/control"
)

type controlSnapshotChanges struct {
	nodes     bool
	slots     bool
	tasks     bool
	hashSlots bool
}

func snapshotChanges(previous, next control.Snapshot) controlSnapshotChanges {
	return controlSnapshotChanges{
		nodes:     !equalControlNodes(previous.Nodes, next.Nodes),
		slots:     !equalControlSlots(previous.Slots, next.Slots),
		tasks:     !equalControlTasks(previous.Tasks, next.Tasks),
		hashSlots: !equalHashSlotTable(previous.HashSlots, next.HashSlots),
	}
}

func equalControlNodes(a, b []control.Node) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].NodeID != b[i].NodeID ||
			a[i].Addr != b[i].Addr ||
			a[i].Status != b[i].Status ||
			a[i].JoinState != b[i].JoinState ||
			a[i].CapacityWeight != b[i].CapacityWeight ||
			a[i].Health != b[i].Health ||
			!slices.Equal(a[i].Roles, b[i].Roles) {
			return false
		}
	}
	return true
}

func equalControlSlots(a, b []control.SlotAssignment) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].SlotID != b[i].SlotID ||
			a[i].ConfigEpoch != b[i].ConfigEpoch ||
			a[i].PreferredLeader != b[i].PreferredLeader ||
			!slices.Equal(a[i].DesiredPeers, b[i].DesiredPeers) {
			return false
		}
	}
	return true
}

func equalControlTasks(a, b []control.ReconcileTask) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].TaskID != b[i].TaskID ||
			a[i].SlotID != b[i].SlotID ||
			a[i].Kind != b[i].Kind ||
			a[i].Step != b[i].Step ||
			a[i].SourceNode != b[i].SourceNode ||
			a[i].TargetNode != b[i].TargetNode ||
			a[i].CompletionPolicy != b[i].CompletionPolicy ||
			a[i].ConfigEpoch != b[i].ConfigEpoch ||
			a[i].Attempt != b[i].Attempt ||
			a[i].Status != b[i].Status ||
			a[i].LastError != b[i].LastError ||
			a[i].PhaseIndex != b[i].PhaseIndex ||
			a[i].ObservedConfigIndex != b[i].ObservedConfigIndex ||
			!slices.Equal(a[i].TargetPeers, b[i].TargetPeers) ||
			!slices.Equal(a[i].ParticipantProgress, b[i].ParticipantProgress) ||
			!slices.Equal(a[i].ObservedVoters, b[i].ObservedVoters) ||
			!slices.Equal(a[i].ObservedLearners, b[i].ObservedLearners) {
			return false
		}
	}
	return true
}

func equalHashSlotTable(a, b control.HashSlotTable) bool {
	return a.Revision == b.Revision &&
		a.Count == b.Count &&
		slices.Equal(a.Ranges, b.Ranges)
}
