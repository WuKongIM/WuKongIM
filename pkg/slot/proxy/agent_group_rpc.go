package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	metafsm "github.com/WuKongIM/WuKongIM/pkg/slot/fsm"
	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

const agentGroupRPCServiceID uint8 = clusternet.RPCSlotAgentGroupRead

const (
	agentGroupRPCGetState        = "get_state"
	agentGroupRPCGetMember       = "get_member"
	agentGroupRPCListMembersPage = "list_members_page"

	maxAgentGroupRPCBytes = 256 << 10
)

type agentGroupRPCRequest struct {
	Op          string `json:"op"`
	SlotID      uint64 `json:"slot_id"`
	HashSlot    uint16 `json:"hash_slot,omitempty"`
	ChannelID   string `json:"channel_id"`
	ChannelType int64  `json:"channel_type"`
	UID         string `json:"uid,omitempty"`
	AfterUID    string `json:"after_uid,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

type agentGroupRPCResponse struct {
	Status     string                    `json:"status"`
	LeaderID   uint64                    `json:"leader_id,omitempty"`
	State      *metadb.AgentGroupState   `json:"state,omitempty"`
	Member     *metadb.AgentGroupMember  `json:"member,omitempty"`
	Policy     *metadb.AgentGroupPolicy  `json:"policy,omitempty"`
	Found      bool                      `json:"found,omitempty"`
	Members    []metadb.AgentGroupMember `json:"members,omitempty"`
	NextCursor string                    `json:"next_cursor,omitempty"`
	Done       bool                      `json:"done,omitempty"`
}

func (r agentGroupRPCResponse) rpcStatus() string { return r.Status }
func (r agentGroupRPCResponse) rpcLeaderID() uint64 {
	return r.LeaderID
}

func decodeAgentGroupMutationResult(data []byte) (metadb.AgentGroupMutationResult, error) {
	var out metadb.AgentGroupMutationResult
	if string(data) == metafsm.ApplyResultHashSlotFenced || string(data) == metafsm.ApplyResultStaleMeta {
		return out, metadb.ErrStaleMeta
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return out, err
	}
	if out.Status == "" {
		return out, metadb.ErrCorruptValue
	}
	return out, nil
}

// UpsertAgentGroup atomically upserts an AgentGroup (12) channel, policy, and members via Slot Raft.
func (s *Store) UpsertAgentGroup(ctx context.Context, q metadb.AgentGroupUpsertMutation) (metadb.AgentGroupMutationResult, error) {
	raw, err := metafsm.EncodeUpsertAgentGroupCommand(q)
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	data, err := proposeWithHashSlotResult(ctx, s.cluster, s.cluster.SlotForKey(q.Channel.ChannelID), hashSlotForKey(s.cluster, q.Channel.ChannelID), raw)
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	return decodeAgentGroupMutationResult(data)
}

// UpdateAgentGroupPolicy atomically updates AgentGroup (12) flags and guardrail policy via Slot Raft.
func (s *Store) UpdateAgentGroupPolicy(ctx context.Context, q metadb.AgentGroupPolicyMutation) (metadb.AgentGroupMutationResult, error) {
	raw, err := metafsm.EncodeUpdateAgentGroupPolicyCommand(q)
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	data, err := proposeWithHashSlotResult(ctx, s.cluster, s.cluster.SlotForKey(q.Channel.ChannelID), hashSlotForKey(s.cluster, q.Channel.ChannelID), raw)
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	return decodeAgentGroupMutationResult(data)
}

// AddAgentGroupMembers atomically adds or resets AgentGroup (12) members via Slot Raft.
func (s *Store) AddAgentGroupMembers(ctx context.Context, q metadb.AgentGroupMembersMutation) (metadb.AgentGroupMutationResult, error) {
	raw, err := metafsm.EncodeAddAgentGroupMembersCommand(q)
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	data, err := proposeWithHashSlotResult(ctx, s.cluster, s.cluster.SlotForKey(q.ChannelID), hashSlotForKey(s.cluster, q.ChannelID), raw)
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	return decodeAgentGroupMutationResult(data)
}

// RemoveAgentGroupMembers atomically removes specific or all AgentGroup (12) members via Slot Raft.
func (s *Store) RemoveAgentGroupMembers(ctx context.Context, q metadb.AgentGroupRemoveMembersMutation) (metadb.AgentGroupMutationResult, error) {
	raw, err := metafsm.EncodeRemoveAgentGroupMembersCommand(q)
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	data, err := proposeWithHashSlotResult(ctx, s.cluster, s.cluster.SlotForKey(q.ChannelID), hashSlotForKey(s.cluster, q.ChannelID), raw)
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	return decodeAgentGroupMutationResult(data)
}

// UpdateAgentGroupMemberAttributes atomically updates wake_mode/read_only for existing AgentGroup (12) members.
func (s *Store) UpdateAgentGroupMemberAttributes(ctx context.Context, q metadb.AgentGroupMemberAttrMutation) (metadb.AgentGroupMutationResult, error) {
	raw, err := metafsm.EncodeUpdateAgentGroupMemberAttrsCommand(q)
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	data, err := proposeWithHashSlotResult(ctx, s.cluster, s.cluster.SlotForKey(q.ChannelID), hashSlotForKey(s.cluster, q.ChannelID), raw)
	if err != nil {
		return metadb.AgentGroupMutationResult{}, err
	}
	return decodeAgentGroupMutationResult(data)
}

// GetAgentGroupStateAuthoritative reads the complete bounded state of one AgentGroup (12) channel
// from its authoritative Slot Leader after a fresh ReadIndex barrier.
func (s *Store) GetAgentGroupStateAuthoritative(ctx context.Context, channelID string, channelType int64) (metadb.AgentGroupState, error) {
	if channelID == "" || channelType != metadb.ChannelTypeAgentGroup {
		return metadb.AgentGroupState{}, metadb.ErrInvalidArgument
	}
	slotID := s.cluster.SlotForKey(channelID)
	hs := hashSlotForKey(s.cluster, channelID)
	if s.shouldServeSlotLocally(slotID) {
		if err := s.runAgentGroupReadBarrier(ctx, slotID); err != nil {
			return metadb.AgentGroupState{}, err
		}
		return s.db.GetAgentGroupState(ctx, hs, channelID, channelType)
	}
	resp, err := s.callAgentGroupRPC(ctx, slotID, agentGroupRPCRequest{
		Op:          agentGroupRPCGetState,
		SlotID:      uint64(slotID),
		HashSlot:    hs,
		ChannelID:   channelID,
		ChannelType: channelType,
	})
	if err != nil {
		return metadb.AgentGroupState{}, err
	}
	if resp.State == nil {
		return metadb.AgentGroupState{}, nil
	}
	return *resp.State, nil
}

// GetAgentGroupMemberAuthoritative reads one member's orthogonal attributes from the Slot Leader.
func (s *Store) GetAgentGroupMemberAuthoritative(ctx context.Context, channelID string, channelType int64, uid string) (metadb.AgentGroupMember, bool, error) {
	if channelID == "" || channelType != metadb.ChannelTypeAgentGroup || uid == "" {
		return metadb.AgentGroupMember{}, false, metadb.ErrInvalidArgument
	}
	slotID := s.cluster.SlotForKey(channelID)
	hs := hashSlotForKey(s.cluster, channelID)
	if s.shouldServeSlotLocally(slotID) {
		if err := s.runAgentGroupReadBarrier(ctx, slotID); err != nil {
			return metadb.AgentGroupMember{}, false, err
		}
		return s.db.GetAgentGroupMember(ctx, hs, channelID, channelType, uid)
	}
	resp, err := s.callAgentGroupRPC(ctx, slotID, agentGroupRPCRequest{
		Op:          agentGroupRPCGetMember,
		SlotID:      uint64(slotID),
		HashSlot:    hs,
		ChannelID:   channelID,
		ChannelType: channelType,
		UID:         uid,
	})
	if err != nil {
		return metadb.AgentGroupMember{}, false, err
	}
	if !resp.Found || resp.Member == nil {
		return metadb.AgentGroupMember{}, false, nil
	}
	return *resp.Member, true, nil
}

// ListAgentGroupMembersPageAuthoritative scans one UID-cursor page of AgentGroup (12) members from the Slot Leader.
func (s *Store) ListAgentGroupMembersPageAuthoritative(ctx context.Context, channelID string, channelType int64, afterUID string, limit int) (metadb.AgentGroupPolicy, bool, []metadb.AgentGroupMember, string, bool, error) {
	if channelID == "" || channelType != metadb.ChannelTypeAgentGroup {
		return metadb.AgentGroupPolicy{}, false, nil, "", false, metadb.ErrInvalidArgument
	}
	slotID := s.cluster.SlotForKey(channelID)
	hs := hashSlotForKey(s.cluster, channelID)
	if s.shouldServeSlotLocally(slotID) {
		if err := s.runAgentGroupReadBarrier(ctx, slotID); err != nil {
			return metadb.AgentGroupPolicy{}, false, nil, "", false, err
		}
		return s.db.ListAgentGroupMembersPage(ctx, hs, channelID, channelType, afterUID, limit)
	}
	resp, err := s.callAgentGroupRPC(ctx, slotID, agentGroupRPCRequest{
		Op:          agentGroupRPCListMembersPage,
		SlotID:      uint64(slotID),
		HashSlot:    hs,
		ChannelID:   channelID,
		ChannelType: channelType,
		AfterUID:    afterUID,
		Limit:       limit,
	})
	if err != nil {
		return metadb.AgentGroupPolicy{}, false, nil, "", false, err
	}
	var pol metadb.AgentGroupPolicy
	if resp.Policy != nil {
		pol = *resp.Policy
	}
	return pol, resp.Found, resp.Members, resp.NextCursor, resp.Done, nil
}

func (s *Store) runAgentGroupReadBarrier(ctx context.Context, slotID multiraft.SlotID) error {
	if barrier, ok := s.cluster.(interface {
		ReadSlotBarrier(context.Context, multiraft.SlotID) error
	}); ok {
		return barrier.ReadSlotBarrier(ctx, slotID)
	}
	return nil
}

func (s *Store) callAgentGroupRPC(ctx context.Context, slotID multiraft.SlotID, req agentGroupRPCRequest) (agentGroupRPCResponse, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return agentGroupRPCResponse{}, err
	}
	return callAuthoritativeRPC(ctx, s, slotID, agentGroupRPCServiceID, payload, decodeAgentGroupRPCResponse)
}

func decodeAgentGroupRPCResponse(body []byte) (agentGroupRPCResponse, error) {
	var resp agentGroupRPCResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return agentGroupRPCResponse{}, err
	}
	return resp, nil
}

func (s *Store) handleAgentGroupRPC(ctx context.Context, body []byte) ([]byte, error) {
	if len(body) == 0 || len(body) > maxAgentGroupRPCBytes {
		return nil, metadb.ErrInvalidArgument
	}
	var req agentGroupRPCRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return nil, metadb.ErrInvalidArgument
	}
	if dec.Decode(new(any)) != io.EOF {
		return nil, metadb.ErrInvalidArgument
	}
	if req.ChannelID == "" || req.ChannelType != metadb.ChannelTypeAgentGroup {
		return nil, metadb.ErrInvalidArgument
	}
	slotID := multiraft.SlotID(req.SlotID)
	if statusBody, handled, err := s.handleAuthoritativeRPC(slotID, func(status string, leaderID uint64) ([]byte, error) {
		return json.Marshal(agentGroupRPCResponse{Status: status, LeaderID: leaderID})
	}); handled || err != nil {
		return statusBody, err
	}
	if err := s.runAgentGroupReadBarrier(ctx, slotID); err != nil {
		return nil, err
	}
	hs := hashSlotForKey(s.cluster, req.ChannelID)
	if s.cluster.SlotForKey(req.ChannelID) != slotID {
		return json.Marshal(agentGroupRPCResponse{Status: rpcStatusNotLeader})
	}

	switch req.Op {
	case agentGroupRPCGetState:
		state, err := s.db.GetAgentGroupState(ctx, hs, req.ChannelID, req.ChannelType)
		if err != nil {
			return nil, err
		}
		return json.Marshal(agentGroupRPCResponse{Status: rpcStatusOK, State: &state})
	case agentGroupRPCGetMember:
		member, found, err := s.db.GetAgentGroupMember(ctx, hs, req.ChannelID, req.ChannelType, req.UID)
		if err != nil {
			return nil, err
		}
		resp := agentGroupRPCResponse{Status: rpcStatusOK, Found: found}
		if found {
			resp.Member = &member
		}
		return json.Marshal(resp)
	case agentGroupRPCListMembersPage:
		pol, found, members, nextCursor, done, err := s.db.ListAgentGroupMembersPage(ctx, hs, req.ChannelID, req.ChannelType, req.AfterUID, req.Limit)
		if err != nil {
			return nil, err
		}
		resp := agentGroupRPCResponse{
			Status:     rpcStatusOK,
			Found:      found,
			Members:    members,
			NextCursor: nextCursor,
			Done:       done,
		}
		if found {
			resp.Policy = &pol
		}
		return json.Marshal(resp)
	default:
		return nil, fmt.Errorf("metastore: unknown agent group rpc op %q", req.Op)
	}
}
