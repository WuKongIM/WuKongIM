package fsm

import (
	"bytes"
	"encoding/json"
	"io"

	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

const (
	cmdTypeUpsertAgentGroup            uint8 = 85
	cmdTypeUpdateAgentGroupPolicy      uint8 = 86
	cmdTypeAddAgentGroupMembers        uint8 = 87
	cmdTypeRemoveAgentGroupMembers     uint8 = 88
	cmdTypeUpdateAgentGroupMemberAttrs uint8 = 89

	// maxAgentGroupCommandBytes caps a single AgentGroup Slot FSM proposal at 256 KiB.
	maxAgentGroupCommandBytes = 256 << 10
)

func decodeStrictBoundedJSON(data []byte, maxBytes int, dst any) error {
	if len(data) == 0 || len(data) > maxBytes {
		return metadb.ErrInvalidArgument
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return metadb.ErrInvalidArgument
	}
	if d.Decode(new(any)) != io.EOF {
		return metadb.ErrInvalidArgument
	}
	return nil
}

type upsertAgentGroupCmd struct {
	mutation metadb.AgentGroupUpsertMutation
	result   *metadb.AgentGroupMutationResult
}

func (c *upsertAgentGroupCmd) apply(wb *metadb.WriteBatch, hashSlot uint16) error {
	var err error
	c.result, err = wb.UpsertAgentGroupChannel(hashSlot, c.mutation)
	return err
}

func (c *upsertAgentGroupCmd) applyResult() []byte {
	b, _ := json.Marshal(c.result)
	return b
}

// EncodeUpsertAgentGroupCommand encodes one atomic AgentGroup (12) upsert proposal.
func EncodeUpsertAgentGroupCommand(q metadb.AgentGroupUpsertMutation) ([]byte, error) {
	if err := metadb.ValidateAgentGroupUpsertMutation(q); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxAgentGroupCommandBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return append([]byte{commandVersion, cmdTypeUpsertAgentGroup}, raw...), nil
}

func decodeUpsertAgentGroupCommand(data []byte) (command, error) {
	var q metadb.AgentGroupUpsertMutation
	if err := decodeStrictBoundedJSON(data, maxAgentGroupCommandBytes, &q); err != nil {
		return nil, err
	}
	if err := metadb.ValidateAgentGroupUpsertMutation(q); err != nil {
		return nil, err
	}
	return &upsertAgentGroupCmd{mutation: q}, nil
}

type updateAgentGroupPolicyCmd struct {
	mutation metadb.AgentGroupPolicyMutation
	result   *metadb.AgentGroupMutationResult
}

func (c *updateAgentGroupPolicyCmd) apply(wb *metadb.WriteBatch, hashSlot uint16) error {
	var err error
	c.result, err = wb.UpdateAgentGroupPolicy(hashSlot, c.mutation)
	return err
}

func (c *updateAgentGroupPolicyCmd) applyResult() []byte {
	b, _ := json.Marshal(c.result)
	return b
}

// EncodeUpdateAgentGroupPolicyCommand encodes one atomic AgentGroup (12) policy/info proposal.
func EncodeUpdateAgentGroupPolicyCommand(q metadb.AgentGroupPolicyMutation) ([]byte, error) {
	if err := metadb.ValidateAgentGroupPolicyMutation(q); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	if len(raw) > 8192 {
		return nil, metadb.ErrInvalidArgument
	}
	return append([]byte{commandVersion, cmdTypeUpdateAgentGroupPolicy}, raw...), nil
}

func decodeUpdateAgentGroupPolicyCommand(data []byte) (command, error) {
	var q metadb.AgentGroupPolicyMutation
	if err := decodeStrictBoundedJSON(data, 8192, &q); err != nil {
		return nil, err
	}
	if err := metadb.ValidateAgentGroupPolicyMutation(q); err != nil {
		return nil, err
	}
	return &updateAgentGroupPolicyCmd{mutation: q}, nil
}

type addAgentGroupMembersCmd struct {
	mutation metadb.AgentGroupMembersMutation
	result   *metadb.AgentGroupMutationResult
}

func (c *addAgentGroupMembersCmd) apply(wb *metadb.WriteBatch, hashSlot uint16) error {
	var err error
	c.result, err = wb.AddAgentGroupMembers(hashSlot, c.mutation)
	return err
}

func (c *addAgentGroupMembersCmd) applyResult() []byte {
	b, _ := json.Marshal(c.result)
	return b
}

// EncodeAddAgentGroupMembersCommand encodes one atomic AgentGroup (12) member add/reset proposal.
func EncodeAddAgentGroupMembersCommand(q metadb.AgentGroupMembersMutation) ([]byte, error) {
	if err := metadb.ValidateAgentGroupMembersMutation(q); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxAgentGroupCommandBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return append([]byte{commandVersion, cmdTypeAddAgentGroupMembers}, raw...), nil
}

func decodeAddAgentGroupMembersCommand(data []byte) (command, error) {
	var q metadb.AgentGroupMembersMutation
	if err := decodeStrictBoundedJSON(data, maxAgentGroupCommandBytes, &q); err != nil {
		return nil, err
	}
	if err := metadb.ValidateAgentGroupMembersMutation(q); err != nil {
		return nil, err
	}
	return &addAgentGroupMembersCmd{mutation: q}, nil
}

type removeAgentGroupMembersCmd struct {
	mutation metadb.AgentGroupRemoveMembersMutation
	result   *metadb.AgentGroupMutationResult
}

func (c *removeAgentGroupMembersCmd) apply(wb *metadb.WriteBatch, hashSlot uint16) error {
	var err error
	c.result, err = wb.RemoveAgentGroupMembers(hashSlot, c.mutation)
	return err
}

func (c *removeAgentGroupMembersCmd) applyResult() []byte {
	b, _ := json.Marshal(c.result)
	return b
}

// EncodeRemoveAgentGroupMembersCommand encodes one atomic AgentGroup (12) member removal proposal.
func EncodeRemoveAgentGroupMembersCommand(q metadb.AgentGroupRemoveMembersMutation) ([]byte, error) {
	if err := metadb.ValidateAgentGroupRemoveMembersMutation(q); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxAgentGroupCommandBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return append([]byte{commandVersion, cmdTypeRemoveAgentGroupMembers}, raw...), nil
}

func decodeRemoveAgentGroupMembersCommand(data []byte) (command, error) {
	var q metadb.AgentGroupRemoveMembersMutation
	if err := decodeStrictBoundedJSON(data, maxAgentGroupCommandBytes, &q); err != nil {
		return nil, err
	}
	if err := metadb.ValidateAgentGroupRemoveMembersMutation(q); err != nil {
		return nil, err
	}
	return &removeAgentGroupMembersCmd{mutation: q}, nil
}

type updateAgentGroupMemberAttrsCmd struct {
	mutation metadb.AgentGroupMemberAttrMutation
	result   *metadb.AgentGroupMutationResult
}

func (c *updateAgentGroupMemberAttrsCmd) apply(wb *metadb.WriteBatch, hashSlot uint16) error {
	var err error
	c.result, err = wb.UpdateAgentGroupMemberAttributes(hashSlot, c.mutation)
	return err
}

func (c *updateAgentGroupMemberAttrsCmd) applyResult() []byte {
	b, _ := json.Marshal(c.result)
	return b
}

// EncodeUpdateAgentGroupMemberAttrsCommand encodes one atomic in-place member attribute update proposal.
func EncodeUpdateAgentGroupMemberAttrsCommand(q metadb.AgentGroupMemberAttrMutation) ([]byte, error) {
	if err := metadb.ValidateAgentGroupMemberAttrMutation(q); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxAgentGroupCommandBytes {
		return nil, metadb.ErrInvalidArgument
	}
	return append([]byte{commandVersion, cmdTypeUpdateAgentGroupMemberAttrs}, raw...), nil
}

func decodeUpdateAgentGroupMemberAttrsCommand(data []byte) (command, error) {
	var q metadb.AgentGroupMemberAttrMutation
	if err := decodeStrictBoundedJSON(data, maxAgentGroupCommandBytes, &q); err != nil {
		return nil, err
	}
	if err := metadb.ValidateAgentGroupMemberAttrMutation(q); err != nil {
		return nil, err
	}
	return &updateAgentGroupMemberAttrsCmd{mutation: q}, nil
}
