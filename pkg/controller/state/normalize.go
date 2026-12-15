package state

import (
	"cmp"
	"slices"
	"time"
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

// IsNormalized reports whether s already satisfies every deterministic default
// and ordering applied by Normalize without allocating or mutating s.
func (s ClusterState) IsNormalized() bool {
	if s.UpdatedAt.Location() != time.UTC {
		return false
	}
	if s.Controllers == nil || s.Nodes == nil || s.Slots == nil || s.HashSlots.Ranges == nil || s.Tasks == nil {
		return false
	}
	for i := range s.Nodes {
		if s.Nodes[i].CapacityWeight == 0 || !slices.IsSorted(s.Nodes[i].Roles) {
			return false
		}
		if i > 0 && s.Nodes[i-1].NodeID > s.Nodes[i].NodeID {
			return false
		}
	}
	for i := range s.Controllers {
		if i > 0 && s.Controllers[i-1].NodeID > s.Controllers[i].NodeID {
			return false
		}
	}
	for i := range s.Slots {
		if !slices.IsSorted(s.Slots[i].DesiredPeers) {
			return false
		}
		if i > 0 && s.Slots[i-1].SlotID > s.Slots[i].SlotID {
			return false
		}
	}
	for i := 1; i < len(s.NodeHealthReports); i++ {
		if s.NodeHealthReports[i-1].NodeID > s.NodeHealthReports[i].NodeID {
			return false
		}
	}
	for i := 1; i < len(s.HashSlots.Ranges); i++ {
		prev, cur := s.HashSlots.Ranges[i-1], s.HashSlots.Ranges[i]
		if prev.From > cur.From || (prev.From == cur.From && prev.To > cur.To) {
			return false
		}
	}
	for i := range s.Tasks {
		task := &s.Tasks[i]
		if !slices.IsSorted(task.TargetPeers) || !slices.IsSorted(task.ObservedVoters) || !slices.IsSorted(task.ObservedLearners) {
			return false
		}
		if !taskProgressIsNormalized(task) {
			return false
		}
		if i > 0 {
			prev := &s.Tasks[i-1]
			if prev.SlotID > task.SlotID || (prev.SlotID == task.SlotID && prev.TaskID > task.TaskID) {
				return false
			}
		}
	}
	if s.ScheduledBackup != nil {
		if s.ScheduledBackup.History == nil {
			return false
		}
		if s.ScheduledBackup.ActiveBackup != nil {
			if s.ScheduledBackup.ActiveBackup.Slots == nil {
				return false
			}
			for i := 1; i < len(s.ScheduledBackup.ActiveBackup.Slots); i++ {
				if s.ScheduledBackup.ActiveBackup.Slots[i-1].HashSlot > s.ScheduledBackup.ActiveBackup.Slots[i].HashSlot {
					return false
				}
			}
		}
		if s.ScheduledBackup.ActiveRestore != nil {
			if s.ScheduledBackup.ActiveRestore.Slots == nil {
				return false
			}
			for i := range s.ScheduledBackup.ActiveRestore.Slots {
				if !slices.IsSorted(s.ScheduledBackup.ActiveRestore.Slots[i].ReplicaNodeIDs) {
					return false
				}
				if i > 0 && s.ScheduledBackup.ActiveRestore.Slots[i-1].HashSlot > s.ScheduledBackup.ActiveRestore.Slots[i].HashSlot {
					return false
				}
			}
		}
	}
	if s.OpsMCP != nil {
		if s.OpsMCP.Credentials == nil {
			return false
		}
		for i := 1; i < len(s.OpsMCP.Credentials); i++ {
			if s.OpsMCP.Credentials[i-1].ID > s.OpsMCP.Credentials[i].ID {
				return false
			}
		}
	}
	if s.Presence != nil {
		for i := 1; i < len(s.Presence.OwnerSet.Owners); i++ {
			if s.Presence.OwnerSet.Owners[i-1].NodeID > s.Presence.OwnerSet.Owners[i].NodeID {
				return false
			}
		}
		for i := 1; i < len(s.Presence.Generations); i++ {
			if s.Presence.Generations[i-1].Fence.HashSlot > s.Presence.Generations[i].Fence.HashSlot {
				return false
			}
		}
	}
	return true
}

func taskProgressIsNormalized(task *ReconcileTask) bool {
	if task.CompletionPolicy == "" && (task.Kind == TaskKindBootstrap || task.Kind == TaskKindLeaderTransfer || task.Kind == TaskKindSlotReplicaMove) {
		return false
	}
	if task.CompletionPolicy == TaskCompletionPolicyAllTargetPeers && len(task.ParticipantProgress) == 0 && len(task.TargetPeers) > 0 {
		return false
	}
	for i := 1; i < len(task.ParticipantProgress); i++ {
		if task.ParticipantProgress[i-1].NodeID > task.ParticipantProgress[i].NodeID {
			return false
		}
	}
	return true
}

// Clone returns a deep copy of the cluster state.
func (s ClusterState) Clone() ClusterState {
	return s.clone(true)
}

// CloneWithoutPresence returns a deep copy of the cluster state with Presence
// cleared, avoiding cloning PresenceState.Generations for callers that do not
// read presence state or carry forward an existing detached Presence snapshot.
func (s ClusterState) CloneWithoutPresence() ClusterState {
	return s.clone(false)
}

func (s ClusterState) clone(includePresence bool) ClusterState {
	out := s
	out.Controllers = cloneSlice(s.Controllers)
	out.Nodes = cloneSlice(s.Nodes)
	if len(out.Nodes) > 0 {
		totalRoles := 0
		for i := range s.Nodes {
			totalRoles += len(s.Nodes[i].Roles)
		}
		var rolesSlab []NodeRole
		if totalRoles > 0 {
			rolesSlab = make([]NodeRole, totalRoles)
		}
		off := 0
		for i := range out.Nodes {
			src := s.Nodes[i].Roles
			if src == nil {
				out.Nodes[i].Roles = nil
			} else if len(src) == 0 {
				out.Nodes[i].Roles = []NodeRole{}
			} else {
				n := copy(rolesSlab[off:], src)
				out.Nodes[i].Roles = rolesSlab[off : off+n : off+n]
				off += n
			}
		}
	}
	out.Slots = cloneSlice(s.Slots)
	if len(out.Slots) > 0 {
		totalPeers := 0
		for i := range s.Slots {
			totalPeers += len(s.Slots[i].DesiredPeers)
		}
		var peersSlab []uint64
		if totalPeers > 0 {
			peersSlab = make([]uint64, totalPeers)
		}
		off := 0
		for i := range out.Slots {
			src := s.Slots[i].DesiredPeers
			if src == nil {
				out.Slots[i].DesiredPeers = nil
			} else if len(src) == 0 {
				out.Slots[i].DesiredPeers = []uint64{}
			} else {
				n := copy(peersSlab[off:], src)
				out.Slots[i].DesiredPeers = peersSlab[off : off+n : off+n]
				off += n
			}
		}
	}
	out.NodeHealthReports = cloneNodeHealthReports(s.NodeHealthReports)
	out.HashSlots.Ranges = cloneSlice(s.HashSlots.Ranges)
	out.Tasks = cloneSlice(s.Tasks)
	if len(out.Tasks) > 0 {
		totalTaskUint64s := 0
		for i := range s.Tasks {
			totalTaskUint64s += len(s.Tasks[i].TargetPeers) + len(s.Tasks[i].ObservedVoters) + len(s.Tasks[i].ObservedLearners)
		}
		var u64Slab []uint64
		if totalTaskUint64s > 0 {
			u64Slab = make([]uint64, totalTaskUint64s)
		}
		off := 0
		copyU64 := func(src []uint64) []uint64 {
			if src == nil {
				return nil
			}
			if len(src) == 0 {
				return []uint64{}
			}
			n := copy(u64Slab[off:], src)
			dst := u64Slab[off : off+n : off+n]
			off += n
			return dst
		}
		for i := range out.Tasks {
			out.Tasks[i].TargetPeers = copyU64(s.Tasks[i].TargetPeers)
			out.Tasks[i].ParticipantProgress = cloneSlice(s.Tasks[i].ParticipantProgress)
			out.Tasks[i].ObservedVoters = copyU64(s.Tasks[i].ObservedVoters)
			out.Tasks[i].ObservedLearners = copyU64(s.Tasks[i].ObservedLearners)
		}
	}
	if s.ScheduledBackup != nil {
		scheduledBackup := s.ScheduledBackup.Clone()
		out.ScheduledBackup = &scheduledBackup
	}
	if s.OpsMCP != nil {
		opsMCP := s.OpsMCP.Clone()
		out.OpsMCP = &opsMCP
	}
	if includePresence && s.Presence != nil {
		presence := s.Presence.Clone()
		out.Presence = &presence
	} else {
		out.Presence = nil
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
