package webhook

import (
	"encoding/json"
	"strconv"
	"time"
)

type messageResp struct {
	Header       messageHeader `json:"header"`
	Setting      uint8         `json:"setting"`
	Topic        string        `json:"topic,omitempty"`
	Expire       uint32        `json:"expire"`
	MessageID    uint64        `json:"message_id"`
	MessageIDStr string        `json:"message_idstr"`
	ClientMsgNo  string        `json:"client_msg_no"`
	MessageSeq   uint64        `json:"message_seq"`
	FromUID      string        `json:"from_uid"`
	ChannelID    string        `json:"channel_id"`
	ChannelType  uint8         `json:"channel_type"`
	Timestamp    int32         `json:"timestamp"`
	Payload      []byte        `json:"payload"`
}

type messageHeader struct {
	NoPersist uint8 `json:"no_persist"`
	RedDot    uint8 `json:"red_dot"`
	SyncOnce  uint8 `json:"sync_once"`
}

type offlineResp struct {
	MessageResp
	ToUIDs         []string `json:"to_uids,omitempty"`
	Compress       string   `json:"compress,omitempty"`
	CompressToUIDs string   `json:"compress_to_uids,omitempty"`
	SourceID       int64    `json:"source_id,omitempty"`
}

type sessionStatusResp struct {
	UID               string `json:"uid"`
	DeviceFlag        uint8  `json:"device_flag"`
	DeviceID          string `json:"device_id"`
	SessionID         uint64 `json:"session_id"`
	NodeID            uint64 `json:"node_id"`
	Online            bool   `json:"online"`
	DeviceOnlineCount int    `json:"device_online_count"`
	TotalOnlineCount  int    `json:"total_online_count"`
	CloseReason       string `json:"close_reason,omitempty"`
	ReasonCode        uint8  `json:"reason_code,omitempty"`
	Reason            string `json:"reason,omitempty"`
	TimestampMS       int64  `json:"timestamp_ms"`
}

// MessageResp exposes the legacy-compatible encoded message shape for app adapters.
type MessageResp = messageResp

// SessionStatusResp exposes the encoded structured session-status shape for callers and tests.
type SessionStatusResp = sessionStatusResp

type agentLoopLimitResp struct {
	Event                    string `json:"event"`
	ChannelID                string `json:"channel_id"`
	ChannelType              uint8  `json:"channel_type"`
	ParentChannelID          string `json:"parent_channel_id"`
	ParentChannelType        uint8  `json:"parent_channel_type"`
	FromUID                  string `json:"from_uid"`
	ConsecutiveAgentTurns    uint16 `json:"consecutive_agent_turns"`
	EffectiveHop             uint16 `json:"effective_hop"`
	MaxConsecutiveAgentTurns uint16 `json:"max_consecutive_agent_turns"`
	MaxHopDepth              uint16 `json:"max_hop_depth"`
	TraceID                  string `json:"trace_id,omitempty"`
	OccurredAtMS             int64  `json:"occurred_at_ms"`
}

// AgentLoopLimitResp exposes the encoded agent.loop_limit JSON shape for callers and tests.
type AgentLoopLimitResp = agentLoopLimitResp

func buildNotifyBody(messages []Message) ([]byte, error) {
	return appendNotifyBody(messages), nil
}

func buildOfflineBody(message OfflineMessage, compressThreshold int) ([]byte, error) {
	return appendOfflineBody(message, compressThreshold)
}

func buildOnlineStatusBody(statuses []OnlineStatus) ([]byte, error) {
	return appendOnlineStatusBody(statuses), nil
}

func buildSessionStatusBody(statuses []SessionStatus) ([]byte, error) {
	return appendSessionStatusBody(statuses), nil
}

func buildAgentLoopLimitBody(alert AgentLoopLimit) ([]byte, error) {
	return json.Marshal(agentLoopLimitResp{
		Event:                    EventAgentLoopLimit,
		ChannelID:                alert.ChannelID,
		ChannelType:              alert.ChannelType,
		ParentChannelID:          alert.ParentChannelID,
		ParentChannelType:        alert.ParentChannelType,
		FromUID:                  alert.FromUID,
		ConsecutiveAgentTurns:    alert.ConsecutiveAgentTurns,
		EffectiveHop:             alert.EffectiveHop,
		MaxConsecutiveAgentTurns: alert.MaxConsecutiveAgentTurns,
		MaxHopDepth:              alert.MaxHopDepth,
		TraceID:                  alert.TraceID,
		OccurredAtMS:             alert.OccurredAtMS,
	})
}

func messageRespFromMessage(msg Message) messageResp {
	return messageResp{
		Header: messageHeader{
			NoPersist: 0,
			RedDot:    boolToUint8(msg.RedDot),
			SyncOnce:  boolToUint8(msg.SyncOnce),
		},
		Setting:      msg.Setting,
		Topic:        msg.Topic,
		Expire:       msg.Expire,
		MessageID:    msg.MessageID,
		MessageIDStr: uint64String(msg.MessageID),
		ClientMsgNo:  msg.ClientMsgNo,
		MessageSeq:   msg.MessageSeq,
		FromUID:      msg.FromUID,
		ChannelID:    msg.ChannelID,
		ChannelType:  msg.ChannelType,
		Timestamp:    int32(time.UnixMilli(msg.ServerTimestampMS).Unix()),
		Payload:      append([]byte(nil), msg.Payload...),
	}
}

func gzipJSONStringSlice(values []string) ([]byte, error) {
	return gzipJSONStringSlicePooled(values)
}

func boolToUint8(v bool) uint8 {
	if v {
		return 1
	}
	return 0
}

func uint64String(v uint64) string {
	return strconv.FormatUint(v, 10)
}
