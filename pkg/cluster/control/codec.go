package control

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strconv"

	clusternet "github.com/WuKongIM/WuKongIM/pkg/cluster/net"
	controller "github.com/WuKongIM/WuKongIM/pkg/controller"
	"github.com/WuKongIM/WuKongIM/pkg/transport"
	"go.etcd.io/raft/v3/raftpb"
)

const (
	controlRPCVersion uint8 = 1

	controlKindRaftBatch uint8 = 1 + iota
	controlKindStateSyncRequest
	controlKindStateSyncResponse
	controlKindTaskRequest
	controlKindWriteRequest
	controlKindWriteResponse
)

// EncodeRaftBatch encodes Controller Raft messages for cluster RPC.
func EncodeRaftBatch(messages []raftpb.Message) ([]byte, error) {
	if messages == nil {
		out := make([]byte, 0, 6)
		out = clusternet.PutHeader(out, controlRPCVersion, controlKindRaftBatch)
		return append(out, "null"...), nil
	}
	if len(messages) == 0 {
		out := make([]byte, 0, 4)
		out = clusternet.PutHeader(out, controlRPCVersion, controlKindRaftBatch)
		return append(out, "[]"...), nil
	}
	if canFastEncodeScalarRaftBatch(messages) {
		out := make([]byte, 0, estimateScalarRaftBatchSize(messages))
		return appendScalarRaftBatch(out, messages), nil
	}
	payload, err := json.Marshal(messages)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, 2+len(payload))
	out = clusternet.PutHeader(out, controlRPCVersion, controlKindRaftBatch)
	return append(out, payload...), nil
}

// encodeRaftBatchBuffer encodes Controller Raft messages into a pooled
// RPCRequestBuffer for zero-copy SendOwnedBuffer transmission.
func encodeRaftBatchBuffer(messages []raftpb.Message) (transport.OwnedBuffer, error) {
	if messages == nil {
		rb, dst := transport.AcquireRPCRequestBuffer(6)
		dst = clusternet.PutHeader(dst, controlRPCVersion, controlKindRaftBatch)
		dst = append(dst, "null"...)
		return rb.Finalize(dst), nil
	}
	if len(messages) == 0 {
		rb, dst := transport.AcquireRPCRequestBuffer(4)
		dst = clusternet.PutHeader(dst, controlRPCVersion, controlKindRaftBatch)
		dst = append(dst, "[]"...)
		return rb.Finalize(dst), nil
	}
	if canFastEncodeScalarRaftBatch(messages) {
		rb, dst := transport.AcquireRPCRequestBuffer(estimateScalarRaftBatchSize(messages))
		dst = appendScalarRaftBatch(dst, messages)
		return rb.Finalize(dst), nil
	}
	payload, err := json.Marshal(messages)
	if err != nil {
		return transport.OwnedBuffer{}, err
	}
	rb, dst := transport.AcquireRPCRequestBuffer(2 + len(payload))
	dst = clusternet.PutHeader(dst, controlRPCVersion, controlKindRaftBatch)
	dst = append(dst, payload...)
	return rb.Finalize(dst), nil
}

// DecodeRaftBatch decodes Controller Raft messages from cluster RPC.
func DecodeRaftBatch(data []byte) ([]raftpb.Message, error) {
	return DecodeRaftBatchInto(data, nil)
}

// DecodeRaftBatchInto decodes Controller Raft messages from cluster RPC into
// dst when the wire payload uses the scalar fast path, preserving DecodeRaftBatch
// semantics while letting serial handlers reuse backing storage across calls.
func DecodeRaftBatchInto(data []byte, dst []raftpb.Message) ([]raftpb.Message, error) {
	payload, err := clusternet.CheckHeader(data, controlRPCVersion, controlKindRaftBatch)
	if err != nil {
		return nil, err
	}
	if messages, ok := decodeScalarRaftBatchJSONInto(payload, dst); ok {
		return messages, nil
	}
	var messages []raftpb.Message
	if err := json.Unmarshal(payload, &messages); err != nil {
		return nil, err
	}
	return messages, nil
}

func canFastEncodeScalarRaftBatch(messages []raftpb.Message) bool {
	for i := range messages {
		if len(messages[i].Entries) != 0 || messages[i].Snapshot != nil || len(messages[i].Responses) != 0 {
			return false
		}
	}
	return true
}

func estimateScalarRaftBatchSize(messages []raftpb.Message) int {
	est := 4 + len(messages)*160
	for i := range messages {
		if len(messages[i].Context) > 0 {
			est += 14 + base64.StdEncoding.EncodedLen(len(messages[i].Context))
		}
	}
	return est
}

func appendScalarRaftBatch(out []byte, messages []raftpb.Message) []byte {
	out = clusternet.PutHeader(out, controlRPCVersion, controlKindRaftBatch)
	out = append(out, '[')
	for i := range messages {
		if i > 0 {
			out = append(out, ',')
		}
		msg := &messages[i]
		out = append(out, `{"type":`...)
		out = strconv.AppendInt(out, int64(msg.Type), 10)
		out = append(out, `,"to":`...)
		out = strconv.AppendUint(out, msg.To, 10)
		out = append(out, `,"from":`...)
		out = strconv.AppendUint(out, msg.From, 10)
		out = append(out, `,"term":`...)
		out = strconv.AppendUint(out, msg.Term, 10)
		out = append(out, `,"logTerm":`...)
		out = strconv.AppendUint(out, msg.LogTerm, 10)
		out = append(out, `,"index":`...)
		out = strconv.AppendUint(out, msg.Index, 10)
		if msg.Entries == nil {
			out = append(out, `,"entries":null`...)
		} else {
			out = append(out, `,"entries":[]`...)
		}
		out = append(out, `,"commit":`...)
		out = strconv.AppendUint(out, msg.Commit, 10)
		out = append(out, `,"vote":`...)
		out = strconv.AppendUint(out, msg.Vote, 10)
		if msg.Reject {
			out = append(out, `,"reject":true`...)
		} else {
			out = append(out, `,"reject":false`...)
		}
		out = append(out, `,"rejectHint":`...)
		out = strconv.AppendUint(out, msg.RejectHint, 10)
		if len(msg.Context) > 0 {
			out = append(out, `,"context":"`...)
			out = base64.StdEncoding.AppendEncode(out, msg.Context)
			out = append(out, '"')
		}
		if msg.Responses == nil {
			out = append(out, `,"responses":null}`...)
		} else {
			out = append(out, `,"responses":[]}`...)
		}
	}
	out = append(out, ']')
	return out
}

func decodeScalarRaftBatchJSON(payload []byte) ([]raftpb.Message, bool) {
	return decodeScalarRaftBatchJSONInto(payload, nil)
}

func decodeScalarRaftBatchJSONInto(payload []byte, dst []raftpb.Message) ([]raftpb.Message, bool) {
	if bytes.Equal(payload, []byte("null")) {
		return nil, true
	}
	if bytes.Equal(payload, []byte("[]")) {
		return []raftpb.Message{}, true
	}
	if len(payload) < 4 || payload[0] != '[' || payload[len(payload)-1] != ']' {
		return nil, false
	}
	count := bytes.Count(payload, []byte{'{'})
	if count == 0 {
		return nil, false
	}
	var out []raftpb.Message
	if cap(dst) >= count {
		out = dst[:0]
	} else {
		out = make([]raftpb.Message, 0, count)
	}
	fail := func() ([]raftpb.Message, bool) {
		clear(out)
		return nil, false
	}
	pos := 1
	for {
		if pos >= len(payload) || payload[pos] != '{' {
			return fail()
		}
		pos++
		var msg raftpb.Message
		if pos < len(payload) && payload[pos] == '}' {
			pos++
		} else {
			for {
				if pos >= len(payload) || payload[pos] != '"' {
					return fail()
				}
				pos++
				kStart := pos
				for pos < len(payload) && payload[pos] != '"' {
					if payload[pos] == '\\' {
						return fail()
					}
					pos++
				}
				if pos >= len(payload) {
					return fail()
				}
				key := payload[kStart:pos]
				pos++ // skip '"'
				if pos >= len(payload) || payload[pos] != ':' {
					return fail()
				}
				pos++ // skip ':'

				switch string(key) {
				case "type":
					v, next, ok := parseFastJSONUint64(payload, pos)
					if !ok || v > math.MaxInt32 {
						return fail()
					}
					if _, valid := raftpb.MessageType_name[int32(v)]; !valid {
						return fail()
					}
					msg.Type = raftpb.MessageType(v)
					pos = next
				case "to":
					v, next, ok := parseFastJSONUint64(payload, pos)
					if !ok {
						return fail()
					}
					msg.To = v
					pos = next
				case "from":
					v, next, ok := parseFastJSONUint64(payload, pos)
					if !ok {
						return fail()
					}
					msg.From = v
					pos = next
				case "term":
					v, next, ok := parseFastJSONUint64(payload, pos)
					if !ok {
						return fail()
					}
					msg.Term = v
					pos = next
				case "logTerm":
					v, next, ok := parseFastJSONUint64(payload, pos)
					if !ok {
						return fail()
					}
					msg.LogTerm = v
					pos = next
				case "index":
					v, next, ok := parseFastJSONUint64(payload, pos)
					if !ok {
						return fail()
					}
					msg.Index = v
					pos = next
				case "commit":
					v, next, ok := parseFastJSONUint64(payload, pos)
					if !ok {
						return fail()
					}
					msg.Commit = v
					pos = next
				case "vote":
					v, next, ok := parseFastJSONUint64(payload, pos)
					if !ok {
						return fail()
					}
					msg.Vote = v
					pos = next
				case "rejectHint":
					v, next, ok := parseFastJSONUint64(payload, pos)
					if !ok {
						return fail()
					}
					msg.RejectHint = v
					pos = next
				case "reject":
					if hasPrefixAt(payload, pos, "false") {
						msg.Reject = false
						pos += 5
					} else if hasPrefixAt(payload, pos, "true") {
						msg.Reject = true
						pos += 4
					} else {
						return fail()
					}
				case "entries":
					if hasPrefixAt(payload, pos, "null") {
						msg.Entries = nil
						pos += 4
					} else if hasPrefixAt(payload, pos, "[]") {
						msg.Entries = []raftpb.Entry{}
						pos += 2
					} else {
						return fail()
					}
				case "responses":
					if hasPrefixAt(payload, pos, "null") {
						msg.Responses = nil
						pos += 4
					} else if hasPrefixAt(payload, pos, "[]") {
						msg.Responses = []raftpb.Message{}
						pos += 2
					} else {
						return fail()
					}
				case "snapshot":
					if hasPrefixAt(payload, pos, "null") {
						msg.Snapshot = nil
						pos += 4
					} else {
						return fail()
					}
				case "context":
					if hasPrefixAt(payload, pos, "null") {
						msg.Context = nil
						pos += 4
					} else if pos < len(payload) && payload[pos] == '"' {
						pos++
						vStart := pos
						for pos < len(payload) && payload[pos] != '"' {
							if payload[pos] == '\\' {
								return fail()
							}
							pos++
						}
						if pos >= len(payload) {
							return fail()
						}
						rawB64 := payload[vStart:pos]
						pos++ // skip '"'
						if len(rawB64) == 0 {
							msg.Context = []byte{}
						} else {
							decoded := make([]byte, base64.StdEncoding.DecodedLen(len(rawB64)))
							n, err := base64.StdEncoding.Decode(decoded, rawB64)
							if err != nil {
								return fail()
							}
							msg.Context = decoded[:n]
						}
					} else {
						return fail()
					}
				default:
					return fail()
				}

				if pos >= len(payload) {
					return fail()
				}
				if payload[pos] == ',' {
					pos++
					continue
				}
				if payload[pos] == '}' {
					pos++
					break
				}
				return fail()
			}
		}
		out = append(out, msg)
		if pos >= len(payload) {
			return fail()
		}
		if payload[pos] == ',' {
			pos++
			continue
		}
		if payload[pos] == ']' {
			pos++
			break
		}
		return fail()
	}
	if pos != len(payload) {
		return fail()
	}
	return out, true
}

func hasPrefixAt(data []byte, pos int, literal string) bool {
	if pos+len(literal) > len(data) {
		return false
	}
	for i := 0; i < len(literal); i++ {
		if data[pos+i] != literal[i] {
			return false
		}
	}
	return true
}

func parseFastJSONUint64(data []byte, pos int) (uint64, int, bool) {
	if pos >= len(data) {
		return 0, pos, false
	}
	c := data[pos]
	if c < '0' || c > '9' {
		return 0, pos, false
	}
	if c == '0' {
		pos++
		if pos < len(data) && (data[pos] == ',' || data[pos] == '}') {
			return 0, pos, true
		}
		return 0, pos, false
	}
	const maxDiv10 = math.MaxUint64 / 10
	const maxMod10 = math.MaxUint64 % 10
	var v uint64
	for pos < len(data) {
		ch := data[pos]
		if ch < '0' || ch > '9' {
			break
		}
		d := uint64(ch - '0')
		if v > maxDiv10 || (v == maxDiv10 && d > maxMod10) {
			return 0, pos, false
		}
		v = v*10 + d
		pos++
	}
	if pos >= len(data) || (data[pos] != ',' && data[pos] != '}') {
		return 0, pos, false
	}
	return v, pos, true
}

// EncodeStateSyncRequest encodes a Controller full-file sync request.
func EncodeStateSyncRequest(req controller.GetStateRequest) ([]byte, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	out := clusternet.PutHeader(nil, controlRPCVersion, controlKindStateSyncRequest)
	return append(out, payload...), nil
}

// DecodeStateSyncRequest decodes a Controller full-file sync request.
func DecodeStateSyncRequest(data []byte) (controller.GetStateRequest, error) {
	payload, err := clusternet.CheckHeader(data, controlRPCVersion, controlKindStateSyncRequest)
	if err != nil {
		return controller.GetStateRequest{}, err
	}
	var req controller.GetStateRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return controller.GetStateRequest{}, err
	}
	return req, nil
}

// EncodeStateSyncResponse encodes a Controller full-file sync response.
func EncodeStateSyncResponse(resp controller.GetStateResponse) ([]byte, error) {
	payload, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	out := clusternet.PutHeader(nil, controlRPCVersion, controlKindStateSyncResponse)
	return append(out, payload...), nil
}

// DecodeStateSyncResponse decodes a Controller full-file sync response.
func DecodeStateSyncResponse(data []byte) (controller.GetStateResponse, error) {
	payload, err := clusternet.CheckHeader(data, controlRPCVersion, controlKindStateSyncResponse)
	if err != nil {
		return controller.GetStateResponse{}, err
	}
	var resp controller.GetStateResponse
	if err := json.Unmarshal(payload, &resp); err != nil {
		return controller.GetStateResponse{}, err
	}
	return resp, nil
}

// TaskAction selects which task write the remote Controller should apply.
type TaskAction string

const (
	// TaskActionComplete submits a global task completion.
	TaskActionComplete TaskAction = "complete"
	// TaskActionFail submits a global task failure.
	TaskActionFail TaskAction = "fail"
	// TaskActionProgress submits one participant progress report.
	TaskActionProgress TaskAction = "progress"
	// TaskActionLeaderTransfer submits a Slot leader transfer intent.
	TaskActionLeaderTransfer TaskAction = "leader_transfer"
	// TaskActionReplicaMovePhase advances a staged Slot replica move phase.
	TaskActionReplicaMovePhase TaskAction = "replica_move_phase"
	// TaskActionReplicaMoveCommit commits a staged Slot replica move assignment.
	TaskActionReplicaMoveCommit TaskAction = "replica_move_commit"
)

// TaskRequest carries one Controller task result or progress write.
type TaskRequest struct {
	// Action selects which payload should be applied.
	Action TaskAction `json:"action"`
	// Result carries complete/fail task result payloads.
	Result controller.TaskResult `json:"result,omitempty"`
	// Progress carries participant progress payloads.
	Progress controller.TaskProgress `json:"progress,omitempty"`
	// LeaderTransfer carries a Slot leader transfer intent.
	LeaderTransfer SlotLeaderTransferRequest `json:"leader_transfer,omitempty"`
	// ReplicaMovePhase carries a fenced Slot replica move phase update.
	ReplicaMovePhase controller.SlotReplicaMovePhaseAdvance `json:"replica_move_phase,omitempty"`
	// ReplicaMoveCommit carries a fenced Slot replica move commit.
	ReplicaMoveCommit controller.SlotReplicaMoveCommit `json:"replica_move_commit,omitempty"`
}

// EncodeTaskRequest encodes one task write request.
func EncodeTaskRequest(req TaskRequest) ([]byte, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	out := clusternet.PutHeader(nil, controlRPCVersion, controlKindTaskRequest)
	return append(out, payload...), nil
}

// DecodeTaskRequest decodes one task write request.
func DecodeTaskRequest(data []byte) (TaskRequest, error) {
	payload, err := clusternet.CheckHeader(data, controlRPCVersion, controlKindTaskRequest)
	if err != nil {
		return TaskRequest{}, err
	}
	var req TaskRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return TaskRequest{}, err
	}
	return req, nil
}

// ControlWriteAction selects which generic control write the remote Controller should apply.
type ControlWriteAction string

const (
	// ControlWriteActionJoinNode submits a data-node join intent.
	ControlWriteActionJoinNode ControlWriteAction = "join_node"
	// ControlWriteActionActivateNode submits a node activation intent.
	ControlWriteActionActivateNode ControlWriteAction = "activate_node"
	// ControlWriteActionMarkNodeLeaving submits a node leaving intent.
	ControlWriteActionMarkNodeLeaving ControlWriteAction = "mark_node_leaving"
	// ControlWriteActionMarkNodeRemoved submits a node removed intent.
	ControlWriteActionMarkNodeRemoved ControlWriteAction = "mark_node_removed"
	// ControlWriteActionSlotLeaderTransfer submits a Slot leader transfer intent.
	ControlWriteActionSlotLeaderTransfer ControlWriteAction = "slot_leader_transfer"
	// ControlWriteActionSlotReplicaMove submits a staged Slot replica move intent.
	ControlWriteActionSlotReplicaMove ControlWriteAction = "slot_replica_move"
	// ControlWriteActionPromoteControllerVoter promotes one active node into Controller Raft voting membership.
	ControlWriteActionPromoteControllerVoter ControlWriteAction = "promote_controller_voter"
	// ControlWriteActionReportNodeHealth submits a low-frequency runtime health report.
	ControlWriteActionReportNodeHealth ControlWriteAction = "report_node_health"
	// ControlWriteActionReplaceScheduledBackup submits the complete simplified
	// backup and restore control state.
	ControlWriteActionReplaceScheduledBackup ControlWriteAction = "replace_scheduled_backup"
	// ControlWriteActionReplaceOpsMCP replaces embedded operations MCP desired state.
	ControlWriteActionReplaceOpsMCP ControlWriteAction = "replace_ops_mcp"
)

// ReplaceScheduledBackupRequest carries one bounded backup-state CAS.
type ReplaceScheduledBackupRequest struct {
	// ExpectedRevision fences the replacement to one exact Controller revision.
	ExpectedRevision uint64 `json:"expected_revision"`
	// Replacement is the complete bounded subsystem state.
	Replacement controller.ScheduledBackupState `json:"replacement"`
}

// ReplaceOpsMCPRequest carries one revision-fenced MCP desired-state replacement.
type ReplaceOpsMCPRequest struct {
	// ExpectedRevision is the global Controller compare-and-set fence.
	ExpectedRevision uint64 `json:"expected_revision"`
	// State is the complete bounded replacement.
	State controller.OpsMCPState `json:"state"`
}

// ControlWriteRequest carries one generic Controller write.
type ControlWriteRequest struct {
	// Action selects which payload should be applied.
	Action ControlWriteAction `json:"action"`
	// JoinNode carries a data-node join intent.
	JoinNode JoinNodeRequest `json:"join_node,omitempty"`
	// ActivateNode carries a node activation intent.
	ActivateNode ActivateNodeRequest `json:"activate_node,omitempty"`
	// MarkNodeLeaving carries a node leaving intent.
	MarkNodeLeaving MarkNodeLeavingRequest `json:"mark_node_leaving,omitempty"`
	// MarkNodeRemoved carries a node removed intent.
	MarkNodeRemoved MarkNodeRemovedRequest `json:"mark_node_removed,omitempty"`
	// SlotLeaderTransfer carries a Slot leader transfer intent.
	SlotLeaderTransfer SlotLeaderTransferRequest `json:"slot_leader_transfer,omitempty"`
	// SlotReplicaMove carries a staged Slot replica move intent.
	SlotReplicaMove SlotReplicaMoveRequest `json:"slot_replica_move,omitempty"`
	// PromoteControllerVoter carries a Controller voter promotion intent.
	PromoteControllerVoter PromoteControllerVoterRequest `json:"promote_controller_voter,omitempty"`
	// ReportNodeHealth carries a low-frequency runtime health report.
	ReportNodeHealth NodeReport `json:"report_node_health,omitempty"`
	// ReplaceScheduledBackup carries the simplified subsystem CAS.
	ReplaceScheduledBackup ReplaceScheduledBackupRequest `json:"replace_scheduled_backup,omitempty"`
	// ReplaceOpsMCP carries an embedded operations MCP desired-state replacement.
	ReplaceOpsMCP ReplaceOpsMCPRequest `json:"replace_ops_mcp,omitempty"`
}

type controlWriteRequestJSON struct {
	Action                 ControlWriteAction             `json:"action"`
	JoinNode               *JoinNodeRequest               `json:"join_node,omitempty"`
	ActivateNode           *ActivateNodeRequest           `json:"activate_node,omitempty"`
	MarkNodeLeaving        *MarkNodeLeavingRequest        `json:"mark_node_leaving,omitempty"`
	MarkNodeRemoved        *MarkNodeRemovedRequest        `json:"mark_node_removed,omitempty"`
	SlotLeaderTransfer     *SlotLeaderTransferRequest     `json:"slot_leader_transfer,omitempty"`
	SlotReplicaMove        *SlotReplicaMoveRequest        `json:"slot_replica_move,omitempty"`
	PromoteControllerVoter *PromoteControllerVoterRequest `json:"promote_controller_voter,omitempty"`
	ReportNodeHealth       *NodeReport                    `json:"report_node_health,omitempty"`
	ReplaceScheduledBackup *ReplaceScheduledBackupRequest `json:"replace_scheduled_backup,omitempty"`
	ReplaceOpsMCP          *ReplaceOpsMCPRequest          `json:"replace_ops_mcp,omitempty"`
}

// MarshalJSON encodes only the payload branch selected by Action.
func (req ControlWriteRequest) MarshalJSON() ([]byte, error) {
	wire := controlWriteRequestJSON{Action: req.Action}
	switch req.Action {
	case ControlWriteActionJoinNode:
		wire.JoinNode = &req.JoinNode
	case ControlWriteActionActivateNode:
		wire.ActivateNode = &req.ActivateNode
	case ControlWriteActionMarkNodeLeaving:
		wire.MarkNodeLeaving = &req.MarkNodeLeaving
	case ControlWriteActionMarkNodeRemoved:
		wire.MarkNodeRemoved = &req.MarkNodeRemoved
	case ControlWriteActionSlotLeaderTransfer:
		wire.SlotLeaderTransfer = &req.SlotLeaderTransfer
	case ControlWriteActionSlotReplicaMove:
		wire.SlotReplicaMove = &req.SlotReplicaMove
	case ControlWriteActionPromoteControllerVoter:
		wire.PromoteControllerVoter = &req.PromoteControllerVoter
	case ControlWriteActionReportNodeHealth:
		wire.ReportNodeHealth = &req.ReportNodeHealth
	case ControlWriteActionReplaceScheduledBackup:
		wire.ReplaceScheduledBackup = &req.ReplaceScheduledBackup
	case ControlWriteActionReplaceOpsMCP:
		wire.ReplaceOpsMCP = &req.ReplaceOpsMCP
	}
	return json.Marshal(wire)
}

// ControlWriteResponse carries the result of one generic Controller write.
type ControlWriteResponse struct {
	// JoinNode carries the result of a data-node join intent.
	JoinNode JoinNodeResult `json:"join_node,omitempty"`
	// ActivateNode carries the result of a node activation intent.
	ActivateNode ActivateNodeResult `json:"activate_node,omitempty"`
	// MarkNodeLeaving carries the result of a node leaving intent.
	MarkNodeLeaving MarkNodeLeavingResult `json:"mark_node_leaving,omitempty"`
	// MarkNodeRemoved carries the result of a node removed intent.
	MarkNodeRemoved MarkNodeRemovedResult `json:"mark_node_removed,omitempty"`
	// SlotLeaderTransfer carries the result of a Slot leader transfer intent.
	SlotLeaderTransfer SlotLeaderTransferResult `json:"slot_leader_transfer,omitempty"`
	// SlotReplicaMove carries the result of a staged Slot replica move intent.
	SlotReplicaMove SlotReplicaMoveResult `json:"slot_replica_move,omitempty"`
	// PromoteControllerVoter carries the result of a Controller voter promotion intent.
	PromoteControllerVoter PromoteControllerVoterResult `json:"promote_controller_voter,omitempty"`
}

type controlWriteResponseJSON struct {
	JoinNode               *JoinNodeResult               `json:"join_node,omitempty"`
	ActivateNode           *ActivateNodeResult           `json:"activate_node,omitempty"`
	MarkNodeLeaving        *MarkNodeLeavingResult        `json:"mark_node_leaving,omitempty"`
	MarkNodeRemoved        *MarkNodeRemovedResult        `json:"mark_node_removed,omitempty"`
	SlotLeaderTransfer     *SlotLeaderTransferResult     `json:"slot_leader_transfer,omitempty"`
	SlotReplicaMove        *SlotReplicaMoveResult        `json:"slot_replica_move,omitempty"`
	PromoteControllerVoter *PromoteControllerVoterResult `json:"promote_controller_voter,omitempty"`
}

// MarshalJSON encodes only response branches that carry a result.
func (resp ControlWriteResponse) MarshalJSON() ([]byte, error) {
	var wire controlWriteResponseJSON
	if !reflect.DeepEqual(resp.JoinNode, JoinNodeResult{}) {
		wire.JoinNode = &resp.JoinNode
	}
	if !reflect.DeepEqual(resp.ActivateNode, ActivateNodeResult{}) {
		wire.ActivateNode = &resp.ActivateNode
	}
	if !reflect.DeepEqual(resp.MarkNodeLeaving, MarkNodeLeavingResult{}) {
		wire.MarkNodeLeaving = &resp.MarkNodeLeaving
	}
	if !reflect.DeepEqual(resp.MarkNodeRemoved, MarkNodeRemovedResult{}) {
		wire.MarkNodeRemoved = &resp.MarkNodeRemoved
	}
	if !reflect.DeepEqual(resp.SlotLeaderTransfer, SlotLeaderTransferResult{}) {
		wire.SlotLeaderTransfer = &resp.SlotLeaderTransfer
	}
	if !reflect.DeepEqual(resp.SlotReplicaMove, SlotReplicaMoveResult{}) {
		wire.SlotReplicaMove = &resp.SlotReplicaMove
	}
	if !reflect.DeepEqual(resp.PromoteControllerVoter, PromoteControllerVoterResult{}) {
		wire.PromoteControllerVoter = &resp.PromoteControllerVoter
	}
	return json.Marshal(wire)
}

type controlWriteResponseEnvelope struct {
	Response  ControlWriteResponse `json:"response,omitempty"`
	Error     string               `json:"error,omitempty"`
	ErrorCode string               `json:"error_code,omitempty"`
}

const (
	controlWriteErrorCodeNotLeader         = "controller_not_leader"
	controlWriteErrorCodeNotStarted        = "controller_not_started"
	controlWriteErrorCodeStopped           = "controller_stopped"
	controlWriteErrorCodeRevisionMismatch  = "controller_expected_revision_mismatch"
	controlWriteErrorCodeProposalRejected  = "controller_proposal_rejected"
	controlWriteErrorCodeLifecycleConflict = "controller_node_lifecycle_conflict"
	controlWriteErrorCodeLifecycleNotFound = "controller_node_lifecycle_not_found"
)

// EncodeControlWriteRequest encodes one generic control write request.
func EncodeControlWriteRequest(req ControlWriteRequest) ([]byte, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	out := clusternet.PutHeader(nil, controlRPCVersion, controlKindWriteRequest)
	return append(out, payload...), nil
}

// DecodeControlWriteRequest decodes one generic control write request.
func DecodeControlWriteRequest(data []byte) (ControlWriteRequest, error) {
	payload, err := clusternet.CheckHeader(data, controlRPCVersion, controlKindWriteRequest)
	if err != nil {
		return ControlWriteRequest{}, err
	}
	var req ControlWriteRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return ControlWriteRequest{}, err
	}
	return req, nil
}

// EncodeControlWriteResponse encodes one generic control write response.
func EncodeControlWriteResponse(resp ControlWriteResponse) ([]byte, error) {
	return encodeControlWriteResponseEnvelope(controlWriteResponseEnvelope{Response: resp})
}

func encodeControlWriteErrorResponse(err error) ([]byte, error) {
	if err == nil {
		return EncodeControlWriteResponse(ControlWriteResponse{})
	}
	return encodeControlWriteResponseEnvelope(controlWriteResponseEnvelope{
		Error:     err.Error(),
		ErrorCode: controlWriteErrorCode(err),
	})
}

func encodeControlWriteResponseEnvelope(env controlWriteResponseEnvelope) ([]byte, error) {
	payload, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	out := clusternet.PutHeader(nil, controlRPCVersion, controlKindWriteResponse)
	return append(out, payload...), nil
}

// DecodeControlWriteResponse decodes one generic control write response.
func DecodeControlWriteResponse(data []byte) (ControlWriteResponse, error) {
	payload, err := clusternet.CheckHeader(data, controlRPCVersion, controlKindWriteResponse)
	if err != nil {
		return ControlWriteResponse{}, err
	}
	var env controlWriteResponseEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return ControlWriteResponse{}, err
	}
	if env.Error != "" {
		if semantic := controlWriteSemanticError(env.ErrorCode, env.Error); semantic != nil {
			return env.Response, semantic
		}
		return env.Response, errors.New(env.Error)
	}
	return env.Response, nil
}

func controlWriteErrorCode(err error) string {
	switch {
	case errors.Is(err, controller.ErrNotLeader):
		return controlWriteErrorCodeNotLeader
	case errors.Is(err, controller.ErrNotStarted):
		return controlWriteErrorCodeNotStarted
	case errors.Is(err, controller.ErrStopped):
		return controlWriteErrorCodeStopped
	case controller.IsExpectedRevisionMismatch(err):
		return controlWriteErrorCodeRevisionMismatch
	case errors.Is(err, controller.ErrProposalRejected):
		return controlWriteErrorCodeProposalRejected
	case errors.Is(err, controller.ErrNodeLifecycleConflict):
		return controlWriteErrorCodeLifecycleConflict
	case errors.Is(err, controller.ErrNodeLifecycleNotFound):
		return controlWriteErrorCodeLifecycleNotFound
	default:
		return ""
	}
}

func controlWriteSemanticError(code, text string) error {
	var target error
	switch code {
	case controlWriteErrorCodeNotLeader:
		target = controller.ErrNotLeader
	case controlWriteErrorCodeNotStarted:
		target = controller.ErrNotStarted
	case controlWriteErrorCodeStopped:
		target = controller.ErrStopped
	case controlWriteErrorCodeRevisionMismatch:
		target = controller.ErrExpectedRevisionMismatch
	case controlWriteErrorCodeProposalRejected:
		target = controller.ErrProposalRejected
	case controlWriteErrorCodeLifecycleConflict:
		target = controller.ErrNodeLifecycleConflict
	case controlWriteErrorCodeLifecycleNotFound:
		target = controller.ErrNodeLifecycleNotFound
	default:
		return nil
	}
	if text == "" || text == target.Error() {
		return target
	}
	return fmt.Errorf("%w: %s", target, text)
}
