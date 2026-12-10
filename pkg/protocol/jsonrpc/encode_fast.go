package jsonrpc

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

const hexDigits = "0123456789abcdef"

// AppendEncoded appends the JSON-RPC wire encoding of msg to dst.
// Output is byte-for-byte identical to encoding/json.Marshal(msg) for all supported types.
func AppendEncoded(dst []byte, msg any) ([]byte, error) {
	switch m := msg.(type) {
	case RecvNotification:
		return appendRecvNotification(dst, &m), nil
	case *RecvNotification:
		if m == nil {
			return append(dst, "null"...), nil
		}
		return appendRecvNotification(dst, m), nil
	case SendResponse:
		if out, ok := appendSendResponse(dst, &m); ok {
			return out, nil
		}
	case *SendResponse:
		if m == nil {
			return append(dst, "null"...), nil
		}
		if out, ok := appendSendResponse(dst, m); ok {
			return out, nil
		}
	case PongResponse:
		if out, ok := appendPongResponse(dst, &m); ok {
			return out, nil
		}
	case *PongResponse:
		if m == nil {
			return append(dst, "null"...), nil
		}
		if out, ok := appendPongResponse(dst, m); ok {
			return out, nil
		}
	case ConnectResponse:
		if out, ok := appendConnectResponse(dst, &m); ok {
			return out, nil
		}
	case *ConnectResponse:
		if m == nil {
			return append(dst, "null"...), nil
		}
		if out, ok := appendConnectResponse(dst, m); ok {
			return out, nil
		}
	case EventNotification:
		return appendEventNotification(dst, &m), nil
	case *EventNotification:
		if m == nil {
			return append(dst, "null"...), nil
		}
		return appendEventNotification(dst, m), nil
	case DisconnectNotification:
		return appendDisconnectNotification(dst, &m), nil
	case *DisconnectNotification:
		if m == nil {
			return append(dst, "null"...), nil
		}
		return appendDisconnectNotification(dst, m), nil
	case SubscriptionResponse:
		if out, ok := appendSubscriptionResponse(dst, &m); ok {
			return out, nil
		}
	case *SubscriptionResponse:
		if m == nil {
			return append(dst, "null"...), nil
		}
		if out, ok := appendSubscriptionResponse(dst, m); ok {
			return out, nil
		}
	case GenericResponse:
		if out, ok := appendGenericResponse(dst, &m); ok {
			return out, nil
		}
	case *GenericResponse:
		if m == nil {
			return append(dst, "null"...), nil
		}
		if out, ok := appendGenericResponse(dst, m); ok {
			return out, nil
		}
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("jsonrpc encode: failed to marshal message: %w", err)
	}
	return append(dst, raw...), nil
}

// EstimateEncodedSize returns a conservative byte-capacity hint for Encode(msg).
func EstimateEncodedSize(msg any) int {
	switch m := msg.(type) {
	case RecvNotification:
		return 256 + len(m.Params.Payload)*4/3 + len(m.Params.ChannelID) + len(m.Params.FromUID) + len(m.Params.ClientMsgNo)
	case *RecvNotification:
		if m != nil {
			return 256 + len(m.Params.Payload)*4/3 + len(m.Params.ChannelID) + len(m.Params.FromUID) + len(m.Params.ClientMsgNo)
		}
	case SendResponse, *SendResponse:
		return 192
	case PongResponse, *PongResponse:
		return 64
	case ConnectResponse, *ConnectResponse:
		return 256
	case EventNotification:
		return 160 + len(m.Params.Data)
	case *EventNotification:
		if m != nil {
			return 160 + len(m.Params.Data)
		}
	case DisconnectNotification, *DisconnectNotification:
		return 128
	case SubscriptionResponse, *SubscriptionResponse:
		return 192
	}
	return 128
}

// EstimateEncodedFrameSize returns a conservative byte-capacity hint for AppendEncodedFrame.
func EstimateEncodedFrameSize(f frame.Frame, reqID string) int {
	if f == nil {
		return 64
	}
	switch pkt := f.(type) {
	case *frame.RecvPacket:
		return 256 + len(pkt.Payload)*4/3 + len(pkt.ChannelID) + len(pkt.FromUID) + len(pkt.ClientMsgNo) + len(pkt.PublicationMetadata)
	case *frame.SendackPacket:
		return 192 + len(reqID)
	case *frame.PongPacket:
		return 48 + len(reqID)
	case *frame.ConnackPacket:
		return 256 + len(reqID) + len(pkt.ServerKey) + len(pkt.Salt)
	case *frame.EventPacket:
		return 160 + len(pkt.Id) + len(pkt.Type) + len(pkt.Data)
	case *frame.SubackPacket:
		return 192 + len(reqID) + len(pkt.ChannelID) + len(pkt.SubNo)
	case *frame.DisconnectPacket:
		return 128 + len(pkt.Reason)
	default:
		return 128
	}
}

// AppendEncodedFrame encodes a protocol frame directly into JSON-RPC wire bytes
// without constructing intermediate JSON-RPC structs. Output is byte-for-byte
// identical to FromFrame(reqID, f) followed by Encode(msg).
func AppendEncodedFrame(dst []byte, reqID string, f frame.Frame) ([]byte, error) {
	if f == nil {
		return nil, fmt.Errorf("jsonrpc: nil frame")
	}
	switch f.GetFrameType() {
	case frame.RECV:
		pkt := f.(*frame.RecvPacket)
		return appendRecvFrame(dst, pkt), nil
	case frame.SENDACK:
		pkt := f.(*frame.SendackPacket)
		return appendSendAckFrame(dst, reqID, pkt), nil
	case frame.PONG:
		return appendPongFrame(dst, reqID), nil
	case frame.CONNACK:
		pkt := f.(*frame.ConnackPacket)
		return appendConnAckFrame(dst, reqID, pkt), nil
	case frame.EVENT:
		pkt := f.(*frame.EventPacket)
		return appendEventFrame(dst, pkt), nil
	case frame.DISCONNECT:
		pkt := f.(*frame.DisconnectPacket)
		return appendDisconnectFrame(dst, pkt), nil
	case frame.SUBACK:
		pkt := f.(*frame.SubackPacket)
		return appendSubAckFrame(dst, reqID, pkt), nil
	default:
		return nil, fmt.Errorf("jsonrpc: unknown frame type: %d", f.GetFrameType())
	}
}

func appendRecvFrame(dst []byte, pkt *frame.RecvPacket) []byte {
	dst = append(dst, `{"jsonrpc":"2.0","method":"recv","params":{"header":`...)
	dst = appendFramerHeader(dst, pkt.Framer)
	if pkt.Setting != 0 {
		dst = append(dst, `,"setting":`...)
		dst = appendFrameSetting(dst, pkt.Setting)
	}
	if pkt.MsgKey != "" {
		dst = append(dst, `,"msgKey":`...)
		dst = appendJSONString(dst, pkt.MsgKey)
	}
	if pkt.Expire != 0 {
		dst = append(dst, `,"expire":`...)
		dst = strconv.AppendUint(dst, uint64(pkt.Expire), 10)
	}
	dst = append(dst, `,"messageId":"`...)
	dst = strconv.AppendInt(dst, pkt.MessageID, 10)
	dst = append(dst, `","messageSeq":`...)
	dst = strconv.AppendUint(dst, pkt.MessageSeq, 10)
	if pkt.ClientMsgNo != "" {
		dst = append(dst, `,"clientMsgNo":`...)
		dst = appendJSONString(dst, pkt.ClientMsgNo)
	}
	if pkt.StreamNo != "" {
		dst = append(dst, `,"streamNo":`...)
		dst = appendJSONString(dst, pkt.StreamNo)
	}
	// FromProtoRecvPacket always formats StreamId (including "0").
	dst = append(dst, `,"streamId":"`...)
	dst = strconv.AppendUint(dst, pkt.StreamId, 10)
	dst = append(dst, '"')
	if pkt.StreamFlag != 0 {
		dst = append(dst, `,"streamFlag":`...)
		dst = strconv.AppendInt(dst, int64(pkt.StreamFlag), 10)
	}
	dst = append(dst, `,"timestamp":`...)
	dst = strconv.AppendInt(dst, int64(pkt.Timestamp), 10)
	dst = append(dst, `,"channelId":`...)
	dst = appendJSONString(dst, pkt.ChannelID)
	dst = append(dst, `,"channelType":`...)
	dst = strconv.AppendInt(dst, int64(pkt.ChannelType), 10)
	if pkt.Topic != "" {
		dst = append(dst, `,"topic":`...)
		dst = appendJSONString(dst, pkt.Topic)
	}
	dst = append(dst, `,"fromUid":`...)
	dst = appendJSONString(dst, pkt.FromUID)
	dst = append(dst, `,"payload":`...)
	dst = appendRecvPayload(dst, pkt.Payload)
	if len(pkt.PublicationMetadata) > 0 {
		if routing, ok, err := publication.DecodeAgentRouting(pkt.PublicationMetadata); err == nil && ok {
			dst = append(dst, `,"agentRouting":`...)
			dst = appendPublicationAgentRouting(dst, &routing)
		}
	}
	dst = append(dst, "}}"...)
	return dst
}

func appendSendAckFrame(dst []byte, reqID string, pkt *frame.SendackPacket) []byte {
	dst = append(dst, `{"jsonrpc":"2.0"`...)
	if reqID != "" {
		dst = append(dst, `,"id":`...)
		dst = appendJSONString(dst, reqID)
	}
	if pkt.ReasonCode != frame.ReasonSuccess {
		dst = append(dst, `,"error":{"code":`...)
		dst = strconv.AppendInt(dst, int64(pkt.ReasonCode), 10)
		dst = append(dst, `,"message":`...)
		dst = appendJSONString(dst, pkt.ReasonCode.String())
		dst = append(dst, "}}"...)
		return dst
	}
	dst = append(dst, `,"result":{`...)
	first := true
	if framerHasHeader(pkt.Framer) {
		dst = append(dst, `"header":`...)
		dst = appendFramerHeader(dst, pkt.Framer)
		first = false
	}
	if !first {
		dst = append(dst, ',')
	}
	dst = append(dst, `"messageId":"`...)
	dst = strconv.AppendInt(dst, pkt.MessageID, 10)
	dst = append(dst, `","message_id":"`...)
	dst = strconv.AppendInt(dst, pkt.MessageID, 10)
	dst = append(dst, `","messageSeq":`...)
	dst = strconv.AppendUint(dst, pkt.MessageSeq, 10)
	dst = append(dst, `,"message_seq":`...)
	dst = strconv.AppendUint(dst, pkt.MessageSeq, 10)
	dst = append(dst, `,"reasonCode":`...)
	dst = strconv.AppendInt(dst, int64(pkt.ReasonCode), 10)
	dst = append(dst, `,"reason_code":`...)
	dst = strconv.AppendInt(dst, int64(pkt.ReasonCode), 10)
	dst = append(dst, "}}"...)
	return dst
}

func appendPongFrame(dst []byte, reqID string) []byte {
	dst = append(dst, `{"jsonrpc":"2.0"`...)
	if reqID != "" {
		dst = append(dst, `,"id":`...)
		dst = appendJSONString(dst, reqID)
	}
	dst = append(dst, `,"result":null}`...)
	return dst
}

func appendConnAckFrame(dst []byte, reqID string, pkt *frame.ConnackPacket) []byte {
	dst = append(dst, `{"jsonrpc":"2.0"`...)
	if reqID != "" {
		dst = append(dst, `,"id":`...)
		dst = appendJSONString(dst, reqID)
	}
	if pkt.ReasonCode != frame.ReasonSuccess {
		dst = append(dst, `,"error":{"code":`...)
		dst = strconv.AppendInt(dst, int64(pkt.ReasonCode), 10)
		dst = append(dst, `,"message":`...)
		dst = appendJSONString(dst, pkt.ReasonCode.String())
		dst = append(dst, "}}"...)
		return dst
	}
	dst = append(dst, `,"result":{`...)
	if framerHasHeader(pkt.Framer) {
		dst = append(dst, `"header":`...)
		dst = appendFramerHeader(dst, pkt.Framer)
		dst = append(dst, ',')
	}
	dst = append(dst, `"serverVersion":`...)
	dst = strconv.AppendInt(dst, int64(pkt.ServerVersion), 10)
	dst = append(dst, `,"server_version":`...)
	dst = strconv.AppendInt(dst, int64(pkt.ServerVersion), 10)
	dst = append(dst, `,"serverKey":`...)
	dst = appendJSONString(dst, pkt.ServerKey)
	dst = append(dst, `,"server_key":`...)
	dst = appendJSONString(dst, pkt.ServerKey)
	dst = append(dst, `,"salt":`...)
	dst = appendJSONString(dst, pkt.Salt)
	dst = append(dst, `,"timeDiff":`...)
	dst = strconv.AppendInt(dst, pkt.TimeDiff, 10)
	dst = append(dst, `,"time_diff":`...)
	dst = strconv.AppendInt(dst, pkt.TimeDiff, 10)
	dst = append(dst, `,"reasonCode":`...)
	dst = strconv.AppendInt(dst, int64(pkt.ReasonCode), 10)
	dst = append(dst, `,"reason_code":`...)
	dst = strconv.AppendInt(dst, int64(pkt.ReasonCode), 10)
	dst = append(dst, `,"nodeId":`...)
	dst = strconv.AppendUint(dst, pkt.NodeId, 10)
	dst = append(dst, `,"node_id":`...)
	dst = strconv.AppendUint(dst, pkt.NodeId, 10)
	dst = append(dst, "}}"...)
	return dst
}

func appendEventFrame(dst []byte, pkt *frame.EventPacket) []byte {
	dst = append(dst, `{"jsonrpc":"2.0","method":"event","params":{`...)
	if framerHasHeader(pkt.Framer) {
		dst = append(dst, `"header":`...)
		dst = appendFramerHeader(dst, pkt.Framer)
		dst = append(dst, ',')
	}
	dst = append(dst, `"id":`...)
	dst = appendJSONString(dst, pkt.Id)
	dst = append(dst, `,"type":`...)
	dst = appendJSONString(dst, pkt.Type)
	dst = append(dst, `,"timestamp":`...)
	dst = strconv.AppendInt(dst, pkt.Timestamp, 10)
	dst = append(dst, `,"data":`...)
	dst = appendJSONStringBytes(dst, pkt.Data)
	dst = append(dst, "}}"...)
	return dst
}

func appendDisconnectFrame(dst []byte, pkt *frame.DisconnectPacket) []byte {
	dst = append(dst, `{"jsonrpc":"2.0","method":"disconnect","params":{"reasonCode":`...)
	dst = strconv.AppendInt(dst, int64(pkt.ReasonCode), 10)
	if pkt.Reason != "" {
		dst = append(dst, `,"reason":`...)
		dst = appendJSONString(dst, pkt.Reason)
	}
	dst = append(dst, "}}"...)
	return dst
}

func appendSubAckFrame(dst []byte, reqID string, pkt *frame.SubackPacket) []byte {
	dst = append(dst, `{"jsonrpc":"2.0"`...)
	if reqID != "" {
		dst = append(dst, `,"id":`...)
		dst = appendJSONString(dst, reqID)
	}
	if pkt.ReasonCode != frame.ReasonSuccess {
		dst = append(dst, `,"error":{"code":`...)
		dst = strconv.AppendInt(dst, int64(pkt.ReasonCode), 10)
		dst = append(dst, `,"message":`...)
		dst = appendJSONString(dst, pkt.ReasonCode.String())
		dst = append(dst, "}}"...)
		return dst
	}
	dst = append(dst, `,"result":{`...)
	if framerHasHeader(pkt.Framer) {
		dst = append(dst, `"header":`...)
		dst = appendFramerHeader(dst, pkt.Framer)
		dst = append(dst, ',')
	}
	dst = append(dst, `"subNo":`...)
	dst = appendJSONString(dst, pkt.SubNo)
	dst = append(dst, `,"channelId":`...)
	dst = appendJSONString(dst, pkt.ChannelID)
	dst = append(dst, `,"channelType":`...)
	dst = strconv.AppendInt(dst, int64(pkt.ChannelType), 10)
	dst = append(dst, `,"action":`...)
	dst = strconv.AppendInt(dst, int64(pkt.Action), 10)
	dst = append(dst, `,"reasonCode":`...)
	dst = strconv.AppendInt(dst, int64(pkt.ReasonCode), 10)
	dst = append(dst, "}}"...)
	return dst
}

func appendRecvNotification(dst []byte, n *RecvNotification) []byte {
	dst = append(dst, '{')
	if n.Jsonrpc != "" {
		dst = append(dst, `"jsonrpc":`...)
		dst = appendJSONString(dst, n.Jsonrpc)
		dst = append(dst, ',')
	}
	dst = append(dst, `"method":`...)
	dst = appendJSONString(dst, n.Method)
	dst = append(dst, `,"params":`...)
	dst = appendRecvNotificationParams(dst, &n.Params)
	dst = append(dst, '}')
	return dst
}

func appendRecvNotificationParams(dst []byte, p *RecvNotificationParams) []byte {
	dst = append(dst, `{"header":`...)
	if p.Header != nil {
		dst = appendHeader(dst, *p.Header)
	} else {
		dst = append(dst, "{}"...)
	}
	if p.Setting != nil {
		dst = append(dst, `,"setting":`...)
		dst = appendSettingFlags(dst, *p.Setting)
	}
	if p.MsgKey != "" {
		dst = append(dst, `,"msgKey":`...)
		dst = appendJSONString(dst, p.MsgKey)
	}
	if p.Expire != 0 {
		dst = append(dst, `,"expire":`...)
		dst = strconv.AppendUint(dst, uint64(p.Expire), 10)
	}
	dst = append(dst, `,"messageId":`...)
	dst = appendJSONString(dst, p.MessageID)
	dst = append(dst, `,"messageSeq":`...)
	dst = strconv.AppendUint(dst, p.MessageSeq, 10)
	if p.ClientMsgNo != "" {
		dst = append(dst, `,"clientMsgNo":`...)
		dst = appendJSONString(dst, p.ClientMsgNo)
	}
	if p.StreamNo != "" {
		dst = append(dst, `,"streamNo":`...)
		dst = appendJSONString(dst, p.StreamNo)
	}
	if p.StreamID != "" {
		dst = append(dst, `,"streamId":`...)
		dst = appendJSONString(dst, p.StreamID)
	}
	if p.StreamFlag != 0 {
		dst = append(dst, `,"streamFlag":`...)
		dst = strconv.AppendInt(dst, int64(p.StreamFlag), 10)
	}
	dst = append(dst, `,"timestamp":`...)
	dst = strconv.AppendInt(dst, int64(p.Timestamp), 10)
	dst = append(dst, `,"channelId":`...)
	dst = appendJSONString(dst, p.ChannelID)
	dst = append(dst, `,"channelType":`...)
	dst = strconv.AppendInt(dst, int64(p.ChannelType), 10)
	if p.Topic != "" {
		dst = append(dst, `,"topic":`...)
		dst = appendJSONString(dst, p.Topic)
	}
	dst = append(dst, `,"fromUid":`...)
	dst = appendJSONString(dst, p.FromUID)
	dst = append(dst, `,"payload":`...)
	dst = appendRecvPayload(dst, p.Payload)
	if p.AgentRouting != nil {
		dst = append(dst, `,"agentRouting":`...)
		dst = appendAgentRoutingParams(dst, p.AgentRouting)
	}
	dst = append(dst, '}')
	return dst
}

func appendSendResponse(dst []byte, r *SendResponse) ([]byte, bool) {
	if r.Error != nil && r.Error.Data != nil {
		return nil, false
	}
	dst = append(dst, '{')
	first := true
	if r.Jsonrpc != "" {
		dst = append(dst, `"jsonrpc":`...)
		dst = appendJSONString(dst, r.Jsonrpc)
		first = false
	}
	if r.ID != "" {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"id":`...)
		dst = appendJSONString(dst, r.ID)
		first = false
	}
	if r.Result != nil {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"result":`...)
		dst = appendSendResult(dst, r.Result)
		first = false
	}
	if r.Error != nil {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"error":`...)
		dst = appendErrorObjectNoData(dst, r.Error)
	}
	dst = append(dst, '}')
	return dst, true
}

func appendSendResult(dst []byte, r *SendResult) []byte {
	dst = append(dst, '{')
	if r.Header != nil {
		dst = append(dst, `"header":`...)
		dst = appendHeader(dst, *r.Header)
		dst = append(dst, ',')
	}
	dst = append(dst, `"messageId":`...)
	dst = appendJSONString(dst, r.MessageID)
	dst = append(dst, `,"message_id":`...)
	dst = appendJSONString(dst, r.MessageID)
	dst = append(dst, `,"messageSeq":`...)
	dst = strconv.AppendUint(dst, r.MessageSeq, 10)
	dst = append(dst, `,"message_seq":`...)
	dst = strconv.AppendUint(dst, r.MessageSeq, 10)
	dst = append(dst, `,"reasonCode":`...)
	dst = strconv.AppendInt(dst, int64(r.ReasonCode), 10)
	dst = append(dst, `,"reason_code":`...)
	dst = strconv.AppendInt(dst, int64(r.ReasonCode), 10)
	dst = append(dst, '}')
	return dst
}

func appendConnectResponse(dst []byte, r *ConnectResponse) ([]byte, bool) {
	if r.Error != nil && r.Error.Data != nil {
		return nil, false
	}
	dst = append(dst, '{')
	first := true
	if r.Jsonrpc != "" {
		dst = append(dst, `"jsonrpc":`...)
		dst = appendJSONString(dst, r.Jsonrpc)
		first = false
	}
	if r.ID != "" {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"id":`...)
		dst = appendJSONString(dst, r.ID)
		first = false
	}
	if r.Result != nil {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"result":`...)
		dst = appendConnectResult(dst, r.Result)
		first = false
	}
	if r.Error != nil {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"error":`...)
		dst = appendErrorObjectNoData(dst, r.Error)
	}
	dst = append(dst, '}')
	return dst, true
}

func appendConnectResult(dst []byte, r *ConnectResult) []byte {
	dst = append(dst, '{')
	if r.Header != nil {
		dst = append(dst, `"header":`...)
		dst = appendHeader(dst, *r.Header)
		dst = append(dst, ',')
	}
	dst = append(dst, `"serverVersion":`...)
	dst = strconv.AppendInt(dst, int64(r.ServerVersion), 10)
	dst = append(dst, `,"server_version":`...)
	dst = strconv.AppendInt(dst, int64(r.ServerVersion), 10)
	dst = append(dst, `,"serverKey":`...)
	dst = appendJSONString(dst, r.ServerKey)
	dst = append(dst, `,"server_key":`...)
	dst = appendJSONString(dst, r.ServerKey)
	dst = append(dst, `,"salt":`...)
	dst = appendJSONString(dst, r.Salt)
	dst = append(dst, `,"timeDiff":`...)
	dst = strconv.AppendInt(dst, r.TimeDiff, 10)
	dst = append(dst, `,"time_diff":`...)
	dst = strconv.AppendInt(dst, r.TimeDiff, 10)
	dst = append(dst, `,"reasonCode":`...)
	dst = strconv.AppendInt(dst, int64(r.ReasonCode), 10)
	dst = append(dst, `,"reason_code":`...)
	dst = strconv.AppendInt(dst, int64(r.ReasonCode), 10)
	dst = append(dst, `,"nodeId":`...)
	dst = strconv.AppendUint(dst, r.NodeID, 10)
	dst = append(dst, `,"node_id":`...)
	dst = strconv.AppendUint(dst, r.NodeID, 10)
	dst = append(dst, '}')
	return dst
}

func appendPongResponse(dst []byte, r *PongResponse) ([]byte, bool) {
	if r.Error != nil && r.Error.Data != nil {
		return nil, false
	}
	if len(r.Result) > 0 && !bytes.Equal(r.Result, []byte("null")) {
		if !json.Valid(r.Result) {
			return nil, false
		}
	}
	dst = append(dst, '{')
	first := true
	if r.Jsonrpc != "" {
		dst = append(dst, `"jsonrpc":`...)
		dst = appendJSONString(dst, r.Jsonrpc)
		first = false
	}
	if r.ID != "" {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"id":`...)
		dst = appendJSONString(dst, r.ID)
		first = false
	}
	if r.Error != nil {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"error":`...)
		dst = appendErrorObjectNoData(dst, r.Error)
		first = false
	}
	if !first {
		dst = append(dst, ',')
	}
	dst = append(dst, `"result":`...)
	if len(r.Result) == 0 || bytes.Equal(r.Result, []byte("null")) {
		dst = append(dst, "null"...)
	} else {
		dst = appendCompactJSON(dst, r.Result)
	}
	dst = append(dst, '}')
	return dst, true
}

func appendEventNotification(dst []byte, n *EventNotification) []byte {
	dst = append(dst, '{')
	if n.Jsonrpc != "" {
		dst = append(dst, `"jsonrpc":`...)
		dst = appendJSONString(dst, n.Jsonrpc)
		dst = append(dst, ',')
	}
	dst = append(dst, `"method":`...)
	dst = appendJSONString(dst, n.Method)
	dst = append(dst, `,"params":{`...)
	if n.Params.Header != nil {
		dst = append(dst, `"header":`...)
		dst = appendHeader(dst, *n.Params.Header)
		dst = append(dst, ',')
	}
	dst = append(dst, `"id":`...)
	dst = appendJSONString(dst, n.Params.ID)
	dst = append(dst, `,"type":`...)
	dst = appendJSONString(dst, n.Params.Type)
	dst = append(dst, `,"timestamp":`...)
	dst = strconv.AppendInt(dst, n.Params.Timestamp, 10)
	dst = append(dst, `,"data":`...)
	dst = appendJSONString(dst, n.Params.Data)
	dst = append(dst, "}}"...)
	return dst
}

func appendDisconnectNotification(dst []byte, n *DisconnectNotification) []byte {
	dst = append(dst, '{')
	if n.Jsonrpc != "" {
		dst = append(dst, `"jsonrpc":`...)
		dst = appendJSONString(dst, n.Jsonrpc)
		dst = append(dst, ',')
	}
	dst = append(dst, `"method":`...)
	dst = appendJSONString(dst, n.Method)
	dst = append(dst, `,"params":{"reasonCode":`...)
	dst = strconv.AppendInt(dst, int64(n.Params.ReasonCode), 10)
	if n.Params.Reason != "" {
		dst = append(dst, `,"reason":`...)
		dst = appendJSONString(dst, n.Params.Reason)
	}
	dst = append(dst, "}}"...)
	return dst
}

func appendSubscriptionResponse(dst []byte, r *SubscriptionResponse) ([]byte, bool) {
	if r.Error != nil && r.Error.Data != nil {
		return nil, false
	}
	dst = append(dst, '{')
	first := true
	if r.Jsonrpc != "" {
		dst = append(dst, `"jsonrpc":`...)
		dst = appendJSONString(dst, r.Jsonrpc)
		first = false
	}
	if r.ID != "" {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"id":`...)
		dst = appendJSONString(dst, r.ID)
		first = false
	}
	if r.Result != nil {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"result":{`...)
		if r.Result.Header != nil {
			dst = append(dst, `"header":`...)
			dst = appendHeader(dst, *r.Result.Header)
			dst = append(dst, ',')
		}
		dst = append(dst, `"subNo":`...)
		dst = appendJSONString(dst, r.Result.SubNo)
		dst = append(dst, `,"channelId":`...)
		dst = appendJSONString(dst, r.Result.ChannelID)
		dst = append(dst, `,"channelType":`...)
		dst = strconv.AppendInt(dst, int64(r.Result.ChannelType), 10)
		dst = append(dst, `,"action":`...)
		dst = strconv.AppendInt(dst, int64(r.Result.Action), 10)
		dst = append(dst, `,"reasonCode":`...)
		dst = strconv.AppendInt(dst, int64(r.Result.ReasonCode), 10)
		dst = append(dst, '}')
		first = false
	}
	if r.Error != nil {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"error":`...)
		dst = appendErrorObjectNoData(dst, r.Error)
	}
	dst = append(dst, '}')
	return dst, true
}

func appendGenericResponse(dst []byte, r *GenericResponse) ([]byte, bool) {
	if r.Error != nil && r.Error.Data != nil {
		return nil, false
	}
	if len(r.Result) > 0 && !json.Valid(r.Result) {
		return nil, false
	}
	dst = append(dst, '{')
	first := true
	if r.Jsonrpc != "" {
		dst = append(dst, `"jsonrpc":`...)
		dst = appendJSONString(dst, r.Jsonrpc)
		first = false
	}
	if r.ID != "" {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"id":`...)
		dst = appendJSONString(dst, r.ID)
		first = false
	}
	if r.Error != nil {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"error":`...)
		dst = appendErrorObjectNoData(dst, r.Error)
		first = false
	}
	if len(r.Result) > 0 {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"result":`...)
		dst = appendCompactJSON(dst, r.Result)
	}
	dst = append(dst, '}')
	return dst, true
}

func appendErrorObjectNoData(dst []byte, e *ErrorObject) []byte {
	dst = append(dst, `{"code":`...)
	dst = strconv.AppendInt(dst, int64(e.Code), 10)
	dst = append(dst, `,"message":`...)
	dst = appendJSONString(dst, e.Message)
	dst = append(dst, '}')
	return dst
}

func framerHasHeader(f frame.Framer) bool {
	return f.NoPersist || f.RedDot || f.SyncOnce || f.DUP || f.End
}

func appendFramerHeader(dst []byte, f frame.Framer) []byte {
	dst = append(dst, '{')
	first := true
	if f.NoPersist {
		dst = append(dst, `"noPersist":true`...)
		first = false
	}
	if f.RedDot {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"redDot":true`...)
		first = false
	}
	if f.SyncOnce {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"syncOnce":true`...)
		first = false
	}
	if f.DUP {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"dup":true`...)
		first = false
	}
	if f.End {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"end":true`...)
	}
	dst = append(dst, '}')
	return dst
}

func appendHeader(dst []byte, h Header) []byte {
	dst = append(dst, '{')
	first := true
	if h.NoPersist {
		dst = append(dst, `"noPersist":true`...)
		first = false
	}
	if h.RedDot {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"redDot":true`...)
		first = false
	}
	if h.SyncOnce {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"syncOnce":true`...)
		first = false
	}
	if h.Dup {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"dup":true`...)
		first = false
	}
	if h.End {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"end":true`...)
	}
	dst = append(dst, '}')
	return dst
}

func appendFrameSetting(dst []byte, s frame.Setting) []byte {
	dst = append(dst, '{')
	first := true
	if (s & frame.SettingReceiptEnabled) != 0 {
		dst = append(dst, `"receipt":true`...)
		first = false
	}
	if (s & frame.SettingSignal) != 0 {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"signal":true`...)
		first = false
	}
	if (s & frame.SettingStream) != 0 {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"stream":true`...)
		first = false
	}
	if (s & frame.SettingTopic) != 0 {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"topic":true`...)
	}
	dst = append(dst, '}')
	return dst
}

func appendSettingFlags(dst []byte, s SettingFlags) []byte {
	dst = append(dst, '{')
	first := true
	if s.Receipt {
		dst = append(dst, `"receipt":true`...)
		first = false
	}
	if s.Signal {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"signal":true`...)
		first = false
	}
	if s.Stream {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"stream":true`...)
		first = false
	}
	if s.Topic {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"topic":true`...)
	}
	dst = append(dst, '}')
	return dst
}

func appendAgentRoutingParams(dst []byte, a *AgentRoutingParams) []byte {
	dst = append(dst, '{')
	first := true
	if len(a.WakeUIDs) > 0 {
		dst = append(dst, `"wakeUids":[`...)
		for i, uid := range a.WakeUIDs {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendJSONString(dst, uid)
		}
		dst = append(dst, ']')
		first = false
	}
	if a.WakeAll {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"wakeAll":true`...)
		first = false
	}
	if a.TraceID != "" {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"traceId":`...)
		dst = appendJSONString(dst, a.TraceID)
		first = false
	}
	if a.CausationMsgID != "" {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"causationMsgId":`...)
		dst = appendJSONString(dst, a.CausationMsgID)
		first = false
	}
	if !first {
		dst = append(dst, ',')
	}
	dst = append(dst, `"hopDepth":`...)
	dst = strconv.AppendUint(dst, uint64(a.HopDepth), 10)
	dst = append(dst, '}')
	return dst
}

func appendPublicationAgentRouting(dst []byte, a *publication.AgentRouting) []byte {
	dst = append(dst, '{')
	first := true
	if len(a.WakeUIDs) > 0 {
		dst = append(dst, `"wakeUids":[`...)
		for i, uid := range a.WakeUIDs {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendJSONString(dst, uid)
		}
		dst = append(dst, ']')
		first = false
	}
	if a.WakeAll {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"wakeAll":true`...)
		first = false
	}
	if a.TraceID != "" {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"traceId":`...)
		dst = appendJSONString(dst, a.TraceID)
		first = false
	}
	if a.CausationMsgID != 0 {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"causationMsgId":"`...)
		dst = strconv.AppendUint(dst, a.CausationMsgID, 10)
		dst = append(dst, '"')
		first = false
	}
	if !first {
		dst = append(dst, ',')
	}
	dst = append(dst, `"hopDepth":`...)
	dst = strconv.AppendUint(dst, uint64(a.HopDepth), 10)
	dst = append(dst, '}')
	return dst
}

func appendRecvPayload(dst []byte, payload []byte) []byte {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) > 0 && trimmed[0] == '{' && json.Valid(trimmed) {
		return appendCompactJSON(dst, trimmed)
	}
	return appendBase64JSONString(dst, payload)
}

func appendBase64JSONString(dst []byte, src []byte) []byte {
	dst = append(dst, '"')
	encLen := base64.StdEncoding.EncodedLen(len(src))
	if encLen > 0 {
		oldLen := len(dst)
		if cap(dst)-oldLen < encLen+1 {
			grown := make([]byte, oldLen+encLen, oldLen+encLen+64)
			copy(grown, dst)
			dst = grown
		} else {
			dst = dst[:oldLen+encLen]
		}
		base64.StdEncoding.Encode(dst[oldLen:], src)
	}
	dst = append(dst, '"')
	return dst
}

// appendCompactJSON appends validated JSON src to dst with whitespace outside strings
// removed and HTML-unsafe characters (<, >, &, U+2028, U+2029) escaped inside strings,
// matching encoding/json.Marshal(json.RawMessage(src)).
func appendCompactJSON(dst []byte, src []byte) []byte {
	inString := false
	start := 0
	for i := 0; i < len(src); {
		b := src[i]
		if !inString {
			switch b {
			case ' ', '\t', '\n', '\r':
				if start < i {
					dst = append(dst, src[start:i]...)
				}
				i++
				start = i
				continue
			case '"':
				inString = true
				i++
				continue
			default:
				i++
				continue
			}
		}
		switch b {
		case '\\':
			i += 2
			continue
		case '"':
			inString = false
			i++
			continue
		case '<', '>', '&':
			if start < i {
				dst = append(dst, src[start:i]...)
			}
			dst = append(dst, '\\', 'u', '0', '0', hexDigits[b>>4], hexDigits[b&0x0f])
			i++
			start = i
			continue
		case 0xe2:
			if i+2 < len(src) && src[i+1] == 0x80 && (src[i+2] == 0xa8 || src[i+2] == 0xa9) {
				if start < i {
					dst = append(dst, src[start:i]...)
				}
				if src[i+2] == 0xa8 {
					dst = append(dst, `\u2028`...)
				} else {
					dst = append(dst, `\u2029`...)
				}
				i += 3
				start = i
				continue
			}
		}
		i++
	}
	if start < len(src) {
		dst = append(dst, src[start:]...)
	}
	return dst
}

// appendJSONString appends s as a JSON string with HTML escaping identical to encoding/json.
func appendJSONString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			if b >= 0x20 && b != '"' && b != '\\' && b != '<' && b != '>' && b != '&' {
				i++
				continue
			}
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			switch b {
			case '\\', '"':
				dst = append(dst, '\\', b)
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', hexDigits[b>>4], hexDigits[b&0x0f])
			}
			i++
			start = i
			continue
		}
		c, size := utf8.DecodeRuneInString(s[i:])
		if c == utf8.RuneError && size == 1 {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, `\ufffd`...)
			i += size
			start = i
			continue
		}
		if c == '\u2028' || c == '\u2029' {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			if c == '\u2028' {
				dst = append(dst, `\u2028`...)
			} else {
				dst = append(dst, `\u2029`...)
			}
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	dst = append(dst, '"')
	return dst
}

// appendJSONStringBytes appends b as a JSON string with HTML escaping identical to encoding/json.
func appendJSONStringBytes(dst []byte, s []byte) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		if b := s[i]; b < utf8.RuneSelf {
			if b >= 0x20 && b != '"' && b != '\\' && b != '<' && b != '>' && b != '&' {
				i++
				continue
			}
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			switch b {
			case '\\', '"':
				dst = append(dst, '\\', b)
			case '\n':
				dst = append(dst, '\\', 'n')
			case '\r':
				dst = append(dst, '\\', 'r')
			case '\t':
				dst = append(dst, '\\', 't')
			default:
				dst = append(dst, '\\', 'u', '0', '0', hexDigits[b>>4], hexDigits[b&0x0f])
			}
			i++
			start = i
			continue
		}
		c, size := utf8.DecodeRune(s[i:])
		if c == utf8.RuneError && size == 1 {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			dst = append(dst, `\ufffd`...)
			i += size
			start = i
			continue
		}
		if c == '\u2028' || c == '\u2029' {
			if start < i {
				dst = append(dst, s[start:i]...)
			}
			if c == '\u2028' {
				dst = append(dst, `\u2028`...)
			} else {
				dst = append(dst, `\u2029`...)
			}
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	dst = append(dst, '"')
	return dst
}
