package cluster

import (
	"context"

	"github.com/WuKongIM/WuKongIM/internal/runtime/channelappend"
	channelusecase "github.com/WuKongIM/WuKongIM/internal/usecase/channel"
	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	clusterpkg "github.com/WuKongIM/WuKongIM/pkg/cluster"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

// AgentGroupNode exposes atomic AgentGroup (12) Slot Raft operations on cluster.Node.
type AgentGroupNode interface {
	UpsertAgentGroup(ctx context.Context, q metadb.AgentGroupUpsertMutation) (metadb.AgentGroupMutationResult, error)
	UpdateAgentGroupPolicy(ctx context.Context, q metadb.AgentGroupPolicyMutation) (metadb.AgentGroupMutationResult, error)
	AddAgentGroupMembers(ctx context.Context, q metadb.AgentGroupMembersMutation) (metadb.AgentGroupMutationResult, error)
	RemoveAgentGroupMembers(ctx context.Context, q metadb.AgentGroupRemoveMembersMutation) (metadb.AgentGroupMutationResult, error)
	UpdateAgentGroupMemberAttributes(ctx context.Context, q metadb.AgentGroupMemberAttrMutation) (metadb.AgentGroupMutationResult, error)
	GetAgentGroupStateAuthoritative(ctx context.Context, channelID string, channelType int64) (metadb.AgentGroupState, error)
	GetAgentGroupMemberAuthoritative(ctx context.Context, channelID string, channelType int64, uid string) (metadb.AgentGroupMember, bool, error)
	ListAgentGroupMembersPageAuthoritative(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) (metadb.AgentGroupPolicy, bool, []metadb.AgentGroupMember, string, bool, error)
}

var (
	_ channelusecase.AgentGroupStore  = (*ChannelMetadataStore)(nil)
	_ messageusecase.AgentGroupReader = (*ChannelMetadataStore)(nil)
)

func (s *ChannelMetadataStore) agentGroupWriteNode() (AgentGroupNode, error) {
	if s == nil || s.node == nil {
		return nil, metadb.ErrNotFound
	}
	node, ok := s.node.(AgentGroupNode)
	if !ok {
		return nil, metadb.ErrInvalidArgument
	}
	return node, nil
}

func (s *ChannelMetadataStore) agentGroupReadNode() (AgentGroupNode, error) {
	if s == nil || s.node == nil {
		return nil, mapChannelPermissionReadError(clusterpkg.ErrRouteNotReady)
	}
	node, ok := s.node.(AgentGroupNode)
	if !ok {
		return nil, mapChannelPermissionReadError(clusterpkg.ErrRouteNotReady)
	}
	return node, nil
}

func (s *ChannelMetadataStore) invalidateAgentGroupAppendCache(channelID string, res metadb.AgentGroupMutationResult, err error) {
	if err == nil && res.Status == metadb.AgentGroupStatusOK {
		s.appendMetadataCache.Delete(channelappend.ChannelID{ID: channelID, Type: uint8(metadb.ChannelTypeAgentGroup)})
	}
}

// UpsertAgentGroup atomically upserts an AgentGroup (12) channel, policy, and members.
func (s *ChannelMetadataStore) UpsertAgentGroup(ctx context.Context, q metadb.AgentGroupUpsertMutation) (metadb.AgentGroupMutationResult, error) {
	node, err := s.agentGroupWriteNode()
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	res, err := node.UpsertAgentGroup(ctx, q)
	s.invalidateAgentGroupAppendCache(q.Channel.ChannelID, res, err)
	return res, err
}

// UpdateAgentGroupPolicy atomically updates an AgentGroup (12) channel's flags and policy.
func (s *ChannelMetadataStore) UpdateAgentGroupPolicy(ctx context.Context, q metadb.AgentGroupPolicyMutation) (metadb.AgentGroupMutationResult, error) {
	node, err := s.agentGroupWriteNode()
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	res, err := node.UpdateAgentGroupPolicy(ctx, q)
	s.invalidateAgentGroupAppendCache(q.Channel.ChannelID, res, err)
	return res, err
}

// AddAgentGroupMembers atomically adds or resets AgentGroup (12) members.
func (s *ChannelMetadataStore) AddAgentGroupMembers(ctx context.Context, q metadb.AgentGroupMembersMutation) (metadb.AgentGroupMutationResult, error) {
	node, err := s.agentGroupWriteNode()
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	res, err := node.AddAgentGroupMembers(ctx, q)
	s.invalidateAgentGroupAppendCache(q.ChannelID, res, err)
	return res, err
}

// RemoveAgentGroupMembers atomically removes specific or all AgentGroup (12) members.
func (s *ChannelMetadataStore) RemoveAgentGroupMembers(ctx context.Context, q metadb.AgentGroupRemoveMembersMutation) (metadb.AgentGroupMutationResult, error) {
	node, err := s.agentGroupWriteNode()
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	res, err := node.RemoveAgentGroupMembers(ctx, q)
	s.invalidateAgentGroupAppendCache(q.ChannelID, res, err)
	return res, err
}

// UpdateAgentGroupMemberAttributes atomically updates wake_mode/read_only for existing AgentGroup (12) members.
func (s *ChannelMetadataStore) UpdateAgentGroupMemberAttributes(ctx context.Context, q metadb.AgentGroupMemberAttrMutation) (metadb.AgentGroupMutationResult, error) {
	node, err := s.agentGroupWriteNode()
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	res, err := node.UpdateAgentGroupMemberAttributes(ctx, q)
	s.invalidateAgentGroupAppendCache(q.ChannelID, res, err)
	return res, err
}

// GetAgentGroupStateAuthoritative reads bounded AgentGroup (12) policy and members from the Slot Leader.
func (s *ChannelMetadataStore) GetAgentGroupStateAuthoritative(ctx context.Context, channelID string, channelType int64) (metadb.AgentGroupState, error) {
	node, err := s.agentGroupReadNode()
	if err != nil {
		return metadb.AgentGroupState{}, err
	}
	state, err := node.GetAgentGroupStateAuthoritative(ctx, channelID, channelType)
	return state, mapChannelPermissionReadError(err)
}

// GetAgentGroupMemberAuthoritative reads one member's orthogonal attributes from the Slot Leader.
func (s *ChannelMetadataStore) GetAgentGroupMemberAuthoritative(ctx context.Context, channelID string, channelType int64, uid string) (metadb.AgentGroupMember, bool, error) {
	node, err := s.agentGroupReadNode()
	if err != nil {
		return metadb.AgentGroupMember{}, false, err
	}
	member, found, err := node.GetAgentGroupMemberAuthoritative(ctx, channelID, channelType, uid)
	return member, found, mapChannelPermissionReadError(err)
}

// ListAgentGroupMembersPageAuthoritative reads one UID-cursor page of AgentGroup (12) members from the Slot Leader.
func (s *ChannelMetadataStore) ListAgentGroupMembersPageAuthoritative(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) (metadb.AgentGroupPolicy, bool, []metadb.AgentGroupMember, string, bool, error) {
	node, err := s.agentGroupReadNode()
	if err != nil {
		return metadb.AgentGroupPolicy{}, false, nil, "", false, err
	}
	pol, found, members, cursor, done, err := node.ListAgentGroupMembersPageAuthoritative(ctx, channelID, channelType, afterUID, limit)
	return pol, found, members, cursor, done, mapChannelPermissionReadError(err)
}
