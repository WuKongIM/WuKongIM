package cluster

import (
	"context"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// UpsertAgentGroup atomically upserts an AgentGroup (12) channel, guardrail policy, and members through Slot Raft.
func (n *Node) UpsertAgentGroup(ctx context.Context, q metadb.AgentGroupUpsertMutation) (metadb.AgentGroupMutationResult, error) {
	if err := n.ensureForeground(); err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	if n.defaultSlotProxy == nil {
		return metadb.AgentGroupMutationResult{}, ErrNotStarted
	}
	return n.defaultSlotProxy.UpsertAgentGroup(ctx, q)
}

// UpdateAgentGroupPolicy atomically updates an AgentGroup (12) channel's flags and guardrail policy through Slot Raft.
func (n *Node) UpdateAgentGroupPolicy(ctx context.Context, q metadb.AgentGroupPolicyMutation) (metadb.AgentGroupMutationResult, error) {
	if err := n.ensureForeground(); err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	if n.defaultSlotProxy == nil {
		return metadb.AgentGroupMutationResult{}, ErrNotStarted
	}
	return n.defaultSlotProxy.UpdateAgentGroupPolicy(ctx, q)
}

// AddAgentGroupMembers atomically adds or resets AgentGroup (12) members through Slot Raft.
func (n *Node) AddAgentGroupMembers(ctx context.Context, q metadb.AgentGroupMembersMutation) (metadb.AgentGroupMutationResult, error) {
	if err := n.ensureForeground(); err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	if n.defaultSlotProxy == nil {
		return metadb.AgentGroupMutationResult{}, ErrNotStarted
	}
	return n.defaultSlotProxy.AddAgentGroupMembers(ctx, q)
}

// RemoveAgentGroupMembers atomically removes specific or all AgentGroup (12) members through Slot Raft.
func (n *Node) RemoveAgentGroupMembers(ctx context.Context, q metadb.AgentGroupRemoveMembersMutation) (metadb.AgentGroupMutationResult, error) {
	if err := n.ensureForeground(); err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	if n.defaultSlotProxy == nil {
		return metadb.AgentGroupMutationResult{}, ErrNotStarted
	}
	return n.defaultSlotProxy.RemoveAgentGroupMembers(ctx, q)
}

// UpdateAgentGroupMemberAttributes atomically updates wake_mode/read_only for existing AgentGroup (12) members.
func (n *Node) UpdateAgentGroupMemberAttributes(ctx context.Context, q metadb.AgentGroupMemberAttrMutation) (metadb.AgentGroupMutationResult, error) {
	if err := n.ensureForeground(); err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	if n.defaultSlotProxy == nil {
		return metadb.AgentGroupMutationResult{}, ErrNotStarted
	}
	return n.defaultSlotProxy.UpdateAgentGroupMemberAttributes(ctx, q)
}

// GetAgentGroupStateAuthoritative reads the complete bounded policy and member state of an AgentGroup (12) channel
// from its authoritative Slot Leader after a fresh ReadIndex barrier.
func (n *Node) GetAgentGroupStateAuthoritative(ctx context.Context, channelID string, channelType int64) (metadb.AgentGroupState, error) {
	if err := n.ensureForeground(); err != nil {
		return metadb.AgentGroupState{}, err
	}
	if n.defaultSlotProxy == nil {
		return metadb.AgentGroupState{}, ErrNotStarted
	}
	return n.defaultSlotProxy.GetAgentGroupStateAuthoritative(ctx, channelID, channelType)
}

// GetAgentGroupMemberAuthoritative reads one member's orthogonal attributes from the authoritative Slot Leader.
func (n *Node) GetAgentGroupMemberAuthoritative(ctx context.Context, channelID string, channelType int64, uid string) (metadb.AgentGroupMember, bool, error) {
	if err := n.ensureForeground(); err != nil {
		return metadb.AgentGroupMember{}, false, err
	}
	if n.defaultSlotProxy == nil {
		return metadb.AgentGroupMember{}, false, ErrNotStarted
	}
	return n.defaultSlotProxy.GetAgentGroupMemberAuthoritative(ctx, channelID, channelType, uid)
}

// ListAgentGroupMembersPageAuthoritative reads one UID-cursor page of AgentGroup (12) members from the Slot Leader.
func (n *Node) ListAgentGroupMembersPageAuthoritative(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) (metadb.AgentGroupPolicy, bool, []metadb.AgentGroupMember, string, bool, error) {
	if err := n.ensureForeground(); err != nil {
		return metadb.AgentGroupPolicy{}, false, nil, "", false, err
	}
	if n.defaultSlotProxy == nil {
		return metadb.AgentGroupPolicy{}, false, nil, "", false, ErrNotStarted
	}
	return n.defaultSlotProxy.ListAgentGroupMembersPageAuthoritative(ctx, channelID, channelType, afterUID, limit)
}
