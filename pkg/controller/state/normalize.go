package state

import (
	"cmp"
	"slices"
)

// Normalize applies deterministic defaults and ordering to a cluster state.
func (s *ClusterState) Normalize() {
	if s == nil {
		return
	}
	s.UpdatedAt = s.UpdatedAt.UTC()
	if s.Controllers == nil {
		s.Controllers = []ControllerVoter{}
	}
	if s.Nodes == nil {
		s.Nodes = []Node{}
	}
	if s.Slots == nil {
		s.Slots = []SlotAssignment{}
	}
	if s.HashSlots.Ranges == nil {
		s.HashSlots.Ranges = []HashSlotRange{}
	}
	if s.Tasks == nil {
		s.Tasks = []ReconcileTask{}
	}
	for i := range s.Nodes {
		if s.Nodes[i].CapacityWeight == 0 {
			s.Nodes[i].CapacityWeight = 1
		}
		slices.Sort(s.Nodes[i].Roles)
	}
	for i := range s.Slots {
		slices.Sort(s.Slots[i].DesiredPeers)
	}
	slices.SortFunc(s.NodeHealthReports, func(a, b NodeHealthReport) int { return cmp.Compare(a.NodeID, b.NodeID) })
	for i := range s.Tasks {
		slices.Sort(s.Tasks[i].TargetPeers)
		slices.Sort(s.Tasks[i].ObservedVoters)
		slices.Sort(s.Tasks[i].ObservedLearners)
		normalizeTaskProgress(&s.Tasks[i])
	}
	if s.ScheduledBackup != nil {
		if s.ScheduledBackup.History == nil {
			s.ScheduledBackup.History = []BackupTaskRecord{}
		}
		if s.ScheduledBackup.ActiveBackup != nil {
			if s.ScheduledBackup.ActiveBackup.Slots == nil {
				s.ScheduledBackup.ActiveBackup.Slots = []BackupSlotProgress{}
			}
			slices.SortFunc(s.ScheduledBackup.ActiveBackup.Slots, func(a, b BackupSlotProgress) int {
				return cmp.Compare(a.HashSlot, b.HashSlot)
			})
		}
		if s.ScheduledBackup.ActiveRestore != nil {
			if s.ScheduledBackup.ActiveRestore.Slots == nil {
				s.ScheduledBackup.ActiveRestore.Slots = []RestoreSlotProgress{}
			}
			for i := range s.ScheduledBackup.ActiveRestore.Slots {
				slices.Sort(s.ScheduledBackup.ActiveRestore.Slots[i].ReplicaNodeIDs)
			}
			slices.SortFunc(s.ScheduledBackup.ActiveRestore.Slots, func(a, b RestoreSlotProgress) int {
				return cmp.Compare(a.HashSlot, b.HashSlot)
			})
		}
	}
	if s.OpsMCP != nil {
		if s.OpsMCP.Credentials == nil {
			s.OpsMCP.Credentials = []OpsMCPCredential{}
		}
		slices.SortFunc(s.OpsMCP.Credentials, func(a, b OpsMCPCredential) int {
			return cmp.Compare(a.ID, b.ID)
		})
	}
	if s.Presence != nil {
		slices.SortFunc(s.Presence.OwnerSet.Owners, func(a, b PresenceOwner) int {
			return cmp.Compare(a.NodeID, b.NodeID)
		})
		slices.SortFunc(s.Presence.Generations, func(a, b PresenceGeneration) int {
			return cmp.Compare(a.Fence.HashSlot, b.Fence.HashSlot)
		})
	}
	slices.SortFunc(s.Controllers, func(a, b ControllerVoter) int { return cmp.Compare(a.NodeID, b.NodeID) })
	slices.SortFunc(s.Nodes, func(a, b Node) int { return cmp.Compare(a.NodeID, b.NodeID) })
	slices.SortFunc(s.Slots, func(a, b SlotAssignment) int { return cmp.Compare(a.SlotID, b.SlotID) })
	slices.SortFunc(s.HashSlots.Ranges, func(a, b HashSlotRange) int {
		if c := cmp.Compare(a.From, b.From); c != 0 {
			return c
		}
		return cmp.Compare(a.To, b.To)
	})
	slices.SortFunc(s.Tasks, func(a, b ReconcileTask) int {
		if c := cmp.Compare(a.SlotID, b.SlotID); c != 0 {
			return c
		}
		return cmp.Compare(a.TaskID, b.TaskID)
	})
}

// Clone returns a deep copy of the cluster state.
func (s ClusterState) Clone() ClusterState {
	out := s
	out.Controllers = cloneSlice(s.Controllers)
	out.Nodes = cloneSlice(s.Nodes)
	for i := range out.Nodes {
		out.Nodes[i].Roles = cloneSlice(s.Nodes[i].Roles)
	}
	out.Slots = cloneSlice(s.Slots)
	for i := range out.Slots {
		out.Slots[i].DesiredPeers = cloneUint64s(s.Slots[i].DesiredPeers)
	}
	out.NodeHealthReports = cloneNodeHealthReports(s.NodeHealthReports)
	out.HashSlots.Ranges = cloneSlice(s.HashSlots.Ranges)
	out.Tasks = cloneSlice(s.Tasks)
	for i := range out.Tasks {
		out.Tasks[i].TargetPeers = cloneUint64s(s.Tasks[i].TargetPeers)
		out.Tasks[i].ParticipantProgress = cloneSlice(s.Tasks[i].ParticipantProgress)
		out.Tasks[i].ObservedVoters = cloneUint64s(s.Tasks[i].ObservedVoters)
		out.Tasks[i].ObservedLearners = cloneUint64s(s.Tasks[i].ObservedLearners)
	}
	if s.ScheduledBackup != nil {
		scheduledBackup := s.ScheduledBackup.Clone()
		out.ScheduledBackup = &scheduledBackup
	}
	if s.OpsMCP != nil {
		opsMCP := s.OpsMCP.Clone()
		out.OpsMCP = &opsMCP
	}
	if s.Presence != nil {
		presence := s.Presence.Clone()
		out.Presence = &presence
	}
	if s.ChannelAuthorityPromise != nil {
		promise := *s.ChannelAuthorityPromise
		out.ChannelAuthorityPromise = &promise
	}
	return out
}

func normalizeTaskProgress(task *ReconcileTask) {
	if task == nil {
		return
	}
	if task.Kind == TaskKindBootstrap && task.CompletionPolicy == "" {
		task.CompletionPolicy = TaskCompletionPolicyAllTargetPeers
	}
	if task.Kind == TaskKindLeaderTransfer && task.CompletionPolicy == "" {
		task.CompletionPolicy = TaskCompletionPolicySingleObserver
	}
	if task.Kind == TaskKindSlotReplicaMove && task.CompletionPolicy == "" {
		task.CompletionPolicy = TaskCompletionPolicySingleObserver
	}
	if task.CompletionPolicy == TaskCompletionPolicyAllTargetPeers && len(task.ParticipantProgress) == 0 {
		task.ParticipantProgress = make([]TaskParticipantProgress, 0, len(task.TargetPeers))
		for _, peerID := range task.TargetPeers {
			task.ParticipantProgress = append(task.ParticipantProgress, TaskParticipantProgress{NodeID: peerID, Status: TaskParticipantStatusPending})
		}
	}
	slices.SortFunc(task.ParticipantProgress, func(a, b TaskParticipantProgress) int {
		return cmp.Compare(a.NodeID, b.NodeID)
	})
}

// HasRole reports whether the node has the requested durable capability.
func (n Node) HasRole(role NodeRole) bool {
	for _, candidate := range n.Roles {
		if candidate == role {
			return true
		}
	}
	return false
}

func cloneUint64s(in []uint64) []uint64 {
	return cloneSlice(in)
}

func cloneNodeHealthReports(in []NodeHealthReport) []NodeHealthReport {
	if len(in) == 0 {
		return nil
	}
	out := make([]NodeHealthReport, len(in))
	copy(out, in)
	return out
}

func cloneSlice[T any](in []T) []T {
	if in == nil {
		return nil
	}
	out := make([]T, len(in))
	copy(out, in)
	return out
}
