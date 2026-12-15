package control

// Clone returns a deep copy that callers may mutate independently.
func (s Snapshot) Clone() Snapshot {
	return s.clone(true)
}

// CloneWithoutPresence returns a deep copy with Presence omitted, avoiding
// cloning PresenceState.Generations for callers that do not read presence
// state or carry forward an existing detached Presence snapshot.
func (s Snapshot) CloneWithoutPresence() Snapshot {
	return s.clone(false)
}

func (s Snapshot) clone(includePresence bool) Snapshot {
	out := s
	out.Nodes = append([]Node(nil), s.Nodes...)
	if len(out.Nodes) > 0 {
		totalRoles := 0
		for i := range s.Nodes {
			totalRoles += len(s.Nodes[i].Roles)
		}
		var rolesSlab []Role
		if totalRoles > 0 {
			rolesSlab = make([]Role, totalRoles)
		}
		off := 0
		for i := range out.Nodes {
			src := s.Nodes[i].Roles
			if len(src) == 0 {
				out.Nodes[i].Roles = nil
				continue
			}
			n := copy(rolesSlab[off:], src)
			out.Nodes[i].Roles = rolesSlab[off : off+n : off+n]
			off += n
		}
	}
	out.Slots = append([]SlotAssignment(nil), s.Slots...)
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
			if len(src) == 0 {
				out.Slots[i].DesiredPeers = nil
				continue
			}
			n := copy(peersSlab[off:], src)
			out.Slots[i].DesiredPeers = peersSlab[off : off+n : off+n]
			off += n
		}
	}
	out.HashSlots.Ranges = append([]HashSlotRange(nil), s.HashSlots.Ranges...)
	out.Tasks = append([]ReconcileTask(nil), s.Tasks...)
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
			if len(src) == 0 {
				return nil
			}
			n := copy(u64Slab[off:], src)
			dst := u64Slab[off : off+n : off+n]
			off += n
			return dst
		}
		for i := range out.Tasks {
			out.Tasks[i].TargetPeers = copyU64(s.Tasks[i].TargetPeers)
			out.Tasks[i].ParticipantProgress = append([]TaskParticipantProgress(nil), s.Tasks[i].ParticipantProgress...)
			out.Tasks[i].ObservedVoters = copyU64(s.Tasks[i].ObservedVoters)
			out.Tasks[i].ObservedLearners = copyU64(s.Tasks[i].ObservedLearners)
		}
	}
	if s.OpsMCP != nil {
		opsMCP := *s.OpsMCP
		opsMCP.Credentials = append([]OpsMCPCredential(nil), s.OpsMCP.Credentials...)
		out.OpsMCP = &opsMCP
	}
	if includePresence && s.Presence != nil {
		presence := s.Presence.Clone()
		out.Presence = &presence
	} else {
		out.Presence = nil
		out.PresenceRosterCurrent = false
	}
	return out
}
