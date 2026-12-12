package control

import "fmt"

const (
	snapshotValidateInlineNodeCap = 16
	snapshotValidateInlineSlotCap = 32
	snapshotValidateInlinePeerCap = 8
)

type snapshotNodeSet struct {
	inlineIDs    [snapshotValidateInlineNodeCap]uint64
	inlineLen    int
	dataMask     uint16
	useMap       bool
	seenNodesMap map[uint64]struct{}
	dataNodesMap map[uint64]struct{}
}

func (n *snapshotNodeSet) hasNode(id uint64) bool {
	if n.useMap {
		_, ok := n.seenNodesMap[id]
		return ok
	}
	for i := 0; i < n.inlineLen; i++ {
		if n.inlineIDs[i] == id {
			return true
		}
	}
	return false
}

func (n *snapshotNodeSet) isDataNode(id uint64) bool {
	if n.useMap {
		_, ok := n.dataNodesMap[id]
		return ok
	}
	for i := 0; i < n.inlineLen; i++ {
		if n.inlineIDs[i] == id {
			return (n.dataMask & (uint16(1) << i)) != 0
		}
	}
	return false
}

type snapshotSlotSet struct {
	inlineIDs    [snapshotValidateInlineSlotCap]uint32
	inlineLen    int
	useMap       bool
	seenSlotsMap map[uint32]struct{}
}

func (s *snapshotSlotSet) hasSlot(id uint32) bool {
	if s.useMap {
		_, ok := s.seenSlotsMap[id]
		return ok
	}
	for i := 0; i < s.inlineLen; i++ {
		if s.inlineIDs[i] == id {
			return true
		}
	}
	return false
}

// Validate checks structural invariants required by cluster consumers.
func (s Snapshot) Validate() error {
	if s.HashSlots.Count == 0 {
		return fmt.Errorf("control snapshot: hash slot count must be > 0")
	}
	var nodeSet snapshotNodeSet
	if len(s.Nodes) > snapshotValidateInlineNodeCap {
		nodeSet.useMap = true
		nodeSet.seenNodesMap = make(map[uint64]struct{}, len(s.Nodes))
		nodeSet.dataNodesMap = make(map[uint64]struct{}, len(s.Nodes))
	}
	for i := range s.Nodes {
		node := &s.Nodes[i]
		if node.NodeID == 0 {
			return fmt.Errorf("control snapshot: node id must be > 0")
		}
		if nodeSet.hasNode(node.NodeID) {
			return fmt.Errorf("control snapshot: duplicate node %d", node.NodeID)
		}
		if !validJoinState(node.JoinState) {
			return fmt.Errorf("control snapshot: unknown node join_state")
		}
		isData := hasRole(node.Roles, RoleData) && desiredPeerJoinStateAllowed(effectiveJoinState(node.JoinState))
		if nodeSet.useMap {
			nodeSet.seenNodesMap[node.NodeID] = struct{}{}
			if isData {
				nodeSet.dataNodesMap[node.NodeID] = struct{}{}
			}
		} else {
			idx := nodeSet.inlineLen
			nodeSet.inlineIDs[idx] = node.NodeID
			if isData {
				nodeSet.dataMask |= uint16(1) << idx
			}
			nodeSet.inlineLen++
		}
	}

	var slotSet snapshotSlotSet
	if len(s.Slots) > snapshotValidateInlineSlotCap {
		slotSet.useMap = true
		slotSet.seenSlotsMap = make(map[uint32]struct{}, len(s.Slots))
	}
	for i := range s.Slots {
		slot := &s.Slots[i]
		if slot.SlotID == 0 {
			return fmt.Errorf("control snapshot: slot id must be > 0")
		}
		if slotSet.hasSlot(slot.SlotID) {
			return fmt.Errorf("control snapshot: duplicate slot %d", slot.SlotID)
		}
		if slotSet.useMap {
			slotSet.seenSlotsMap[slot.SlotID] = struct{}{}
		} else {
			slotSet.inlineIDs[slotSet.inlineLen] = slot.SlotID
			slotSet.inlineLen++
		}
		if len(slot.DesiredPeers) == 0 {
			return fmt.Errorf("control snapshot: slot %d has no desired peers", slot.SlotID)
		}
		if len(slot.DesiredPeers) <= snapshotValidateInlinePeerCap {
			preferredFound := slot.PreferredLeader == 0
			for j, peer := range slot.DesiredPeers {
				if !nodeSet.isDataNode(peer) {
					return fmt.Errorf("control snapshot: slot %d peer %d is not a data node", slot.SlotID, peer)
				}
				for k := 0; k < j; k++ {
					if slot.DesiredPeers[k] == peer {
						return fmt.Errorf("control snapshot: slot %d duplicate peer %d", slot.SlotID, peer)
					}
				}
				if peer == slot.PreferredLeader {
					preferredFound = true
				}
			}
			if !preferredFound {
				return fmt.Errorf("control snapshot: slot %d preferred leader %d is not a desired peer", slot.SlotID, slot.PreferredLeader)
			}
		} else {
			seenPeers := make(map[uint64]struct{}, len(slot.DesiredPeers))
			for _, peer := range slot.DesiredPeers {
				if !nodeSet.isDataNode(peer) {
					return fmt.Errorf("control snapshot: slot %d peer %d is not a data node", slot.SlotID, peer)
				}
				if _, ok := seenPeers[peer]; ok {
					return fmt.Errorf("control snapshot: slot %d duplicate peer %d", slot.SlotID, peer)
				}
				seenPeers[peer] = struct{}{}
			}
			if slot.PreferredLeader != 0 {
				if _, ok := seenPeers[slot.PreferredLeader]; !ok {
					return fmt.Errorf("control snapshot: slot %d preferred leader %d is not a desired peer", slot.SlotID, slot.PreferredLeader)
				}
			}
		}
	}
	if err := validateHashSlotRanges(s.HashSlots, &slotSet); err != nil {
		return err
	}
	for i := range s.Tasks {
		task := &s.Tasks[i]
		if task.TaskID == "" || task.SlotID == 0 || task.Kind == "" || task.Step == "" || task.Status == "" {
			return fmt.Errorf("control snapshot: invalid task")
		}
		if !slotSet.hasSlot(task.SlotID) {
			return fmt.Errorf("control snapshot: task %q references unknown slot %d", task.TaskID, task.SlotID)
		}
		if task.CompletionPolicy == TaskCompletionPolicyAllTargetPeers && len(task.ParticipantProgress) != len(task.TargetPeers) {
			return fmt.Errorf("control snapshot: task %q progress does not match target peers", task.TaskID)
		}
	}
	if s.OpsMCP != nil {
		if s.OpsMCP.Enabled && (s.OpsMCP.OwnerNodeID == 0 || len(s.OpsMCP.Credentials) == 0) {
			return fmt.Errorf("control snapshot: enabled ops MCP requires owner and credential")
		}
		if s.OpsMCP.OwnerNodeID != 0 {
			if !nodeSet.hasNode(s.OpsMCP.OwnerNodeID) {
				return fmt.Errorf("control snapshot: ops MCP owner %d is unknown", s.OpsMCP.OwnerNodeID)
			}
		}
	}
	return nil
}

func desiredPeerJoinStateAllowed(state NodeJoinState) bool {
	return state == NodeJoinStateActive || state == NodeJoinStateLeaving
}

func effectiveJoinState(state NodeJoinState) NodeJoinState {
	if state == "" {
		return NodeJoinStateActive
	}
	return state
}

func validJoinState(state NodeJoinState) bool {
	switch effectiveJoinState(state) {
	case NodeJoinStateActive, NodeJoinStateJoining, NodeJoinStateLeaving, NodeJoinStateRemoved:
		return true
	default:
		return false
	}
}

func validateHashSlotRanges(table HashSlotTable, slots *snapshotSlotSet) error {
	if len(table.Ranges) == 0 {
		return fmt.Errorf("control snapshot: hash slot ranges must not be empty")
	}
	expectedFrom := uint16(0)
	for i, r := range table.Ranges {
		if r.SlotID == 0 {
			return fmt.Errorf("control snapshot: hash slot range %d has zero slot", i)
		}
		if !slots.hasSlot(r.SlotID) {
			return fmt.Errorf("control snapshot: hash slot range %d references unknown slot %d", i, r.SlotID)
		}
		if r.From != expectedFrom || r.To < r.From {
			return fmt.Errorf("control snapshot: hash slot range %d is not contiguous", i)
		}
		if r.To == ^uint16(0) {
			expectedFrom = r.To
		} else {
			expectedFrom = r.To + 1
		}
	}
	if expectedFrom != table.Count {
		return fmt.Errorf("control snapshot: hash slot ranges cover %d slots, want %d", expectedFrom, table.Count)
	}
	return nil
}

func hasRole(roles []Role, role Role) bool {
	for _, candidate := range roles {
		if candidate == role {
			return true
		}
	}
	return false
}
