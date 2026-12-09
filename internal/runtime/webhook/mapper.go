package webhook

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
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
	out := make([]messageResp, 0, len(messages))
	for _, msg := range messages {
		out = append(out, messageRespFromMessage(msg))
	}
	return json.Marshal(out)
}

func buildOfflineBody(message OfflineMessage, compressThreshold int) ([]byte, error) {
	resp := offlineResp{MessageResp: messageRespFromMessage(message.Message)}
	if message.Message.SourceID != 0 {
		resp.SourceID = int64(message.Message.SourceID)
	}
	if compressThreshold > 0 && len(message.ToUIDs) >= compressThreshold {
		compressed, err := gzipJSONStringSlice(message.ToUIDs)
		if err != nil {
			return nil, err
		}
		resp.Compress = "gzip"
		resp.CompressToUIDs = base64.StdEncoding.EncodeToString(compressed)
	} else {
		resp.ToUIDs = append([]string(nil), message.ToUIDs...)
	}
	return json.Marshal(resp)
}

func buildOnlineStatusBody(statuses []OnlineStatus) ([]byte, error) {
	values := make([]string, 0, len(statuses))
	for _, status := range statuses {
		if status.Value != "" {
			values = append(values, status.Value)
		}
	}
	return json.Marshal(values)
}

func buildSessionStatusBody(statuses []SessionStatus) ([]byte, error) {
	out := make([]sessionStatusResp, 0, len(statuses))
	for _, status := range statuses {
		if status.UID == "" {
			continue
		}
		item := sessionStatusResp{
			UID:               status.UID,
			DeviceFlag:        status.DeviceFlag,
			DeviceID:          status.DeviceID,
			SessionID:         status.SessionID,
			NodeID:            status.NodeID,
			Online:            status.Online,
			DeviceOnlineCount: status.DeviceOnlineCount,
			TotalOnlineCount:  status.TotalOnlineCount,
			TimestampMS:       status.TimestampMS,
		}
		if !status.Online {
			item.CloseReason = status.CloseReason
			item.ReasonCode = status.ReasonCode
			item.Reason = status.Reason
		}
		out = append(out, item)
	}
	return json.Marshal(out)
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
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if err := json.NewEncoder(zw).Encode(values); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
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
