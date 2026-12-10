package api

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"unicode/utf8"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

func estimateChannelMessageSyncJSONSize(messages []messageusecase.SyncedMessage) int {
	size := 96 + len(messages)*360
	for i := range messages {
		msg := &messages[i]
		size += len(msg.ChannelID) + len(msg.FromUID) + len(msg.ClientMsgNo) + len(msg.Topic) + len(msg.Error) +
			len(msg.PublicationMetadata) + base64.StdEncoding.EncodedLen(len(msg.Payload)) +
			base64.StdEncoding.EncodedLen(len(msg.StreamData))
	}
	return size
}

func estimateChannelMessageSyncBatchJSONSize(result messageusecase.SyncChannelMessagesBatchResult) int {
	size := 32 + len(result.Items)*128
	for i := range result.Items {
		item := &result.Items[i]
		size += len(item.ChannelID)
		if item.Err != nil {
			size += len(item.Err.Error())
			continue
		}
		size += estimateChannelMessageSyncJSONSize(item.Result.Messages)
	}
	return size
}

// appendChannelMessageSyncJSON encodes /channel/messagesync directly from usecase
// results without intermediate DTO slices or encoding/json reflection, matching
// json.Marshal(syncChannelMessagesResponse{...}) byte-for-byte.
func appendChannelMessageSyncJSON(dst []byte, loginUID string, startSeq, endSeq uint64, result messageusecase.SyncChannelMessagesResult) ([]byte, error) {
	dst = append(dst, `{"start_message_seq":`...)
	dst = strconv.AppendUint(dst, startSeq, 10)
	dst = append(dst, `,"end_message_seq":`...)
	dst = strconv.AppendUint(dst, endSeq, 10)
	dst = append(dst, `,"more":`...)
	dst = append(dst, boolDigit(result.More))
	dst = append(dst, `,"messages":[`...)
	var err error
	for i := range result.Messages {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst, err = appendLegacySyncedMessageJSON(dst, loginUID, &result.Messages[i])
		if err != nil {
			return nil, err
		}
	}
	dst = append(dst, `]}`...)
	return dst, nil
}

// appendChannelMessageSyncBatchJSON encodes /channel/messagesyncbatch directly from
// usecase results without intermediate DTO slices or encoding/json reflection,
// matching json.Marshal(syncChannelMessagesBatchResponse{...}) byte-for-byte.
func appendChannelMessageSyncBatchJSON(dst []byte, loginUID string, reqItems []syncChannelMessagesRequest, result messageusecase.SyncChannelMessagesBatchResult) ([]byte, error) {
	dst = append(dst, `{"items":[`...)
	var err error
	for i := range result.Items {
		if i > 0 {
			dst = append(dst, ',')
		}
		item := &result.Items[i]
		reqItem := &reqItems[i]
		dst = append(dst, `{"channel_id":`...)
		dst = appendJSONString(dst, item.ChannelID)
		dst = append(dst, `,"channel_type":`...)
		dst = strconv.AppendUint(dst, uint64(item.ChannelType), 10)
		dst = append(dst, `,"start_message_seq":`...)
		dst = strconv.AppendUint(dst, reqItem.StartMessageSeq, 10)
		dst = append(dst, `,"end_message_seq":`...)
		dst = strconv.AppendUint(dst, reqItem.EndMessageSeq, 10)
		dst = append(dst, `,"more":`...)
		dst = append(dst, boolDigit(item.Result.More))
		dst = append(dst, `,"messages":[`...)
		if item.Err == nil {
			for j := range item.Result.Messages {
				if j > 0 {
					dst = append(dst, ',')
				}
				dst, err = appendLegacySyncedMessageJSON(dst, loginUID, &item.Result.Messages[j])
				if err != nil {
					return nil, err
				}
			}
		}
		dst = append(dst, ']')
		if item.Err != nil {
			if msg := item.Err.Error(); msg != "" {
				dst = append(dst, `,"error":`...)
				dst = appendJSONString(dst, msg)
			}
		}
		dst = append(dst, '}')
	}
	dst = append(dst, `]}`...)
	return dst, nil
}

func appendLegacySyncedMessageJSON(dst []byte, uid string, msg *messageusecase.SyncedMessage) ([]byte, error) {
	dst = append(dst, '{')
	if msg.Version != 0 {
		dst = append(dst, `"version":"`...)
		dst = strconv.AppendUint(dst, msg.Version, 10)
		dst = append(dst, `",`...)
	}
	if msg.UpdatedAtMS != 0 {
		dst = append(dst, `"updated_at_ms":`...)
		dst = strconv.AppendInt(dst, msg.UpdatedAtMS, 10)
		dst = append(dst, ',')
	}
	dst = append(dst, `"header":{"no_persist":`...)
	dst = append(dst, boolDigit(msg.Flags.NoPersist))
	dst = append(dst, `,"red_dot":`...)
	dst = append(dst, boolDigit(msg.Flags.RedDot))
	dst = append(dst, `,"sync_once":`...)
	dst = append(dst, boolDigit(msg.Flags.SyncOnce))
	dst = append(dst, `},"setting":`...)
	dst = strconv.AppendUint(dst, uint64(msg.Setting), 10)
	dst = append(dst, `,"message_id":`...)
	dst = strconv.AppendInt(dst, int64(msg.MessageID), 10)
	dst = append(dst, `,"message_idstr":"`...)
	dst = strconv.AppendUint(dst, msg.MessageID, 10)
	dst = append(dst, `","client_msg_no":`...)
	if msg.ClientMsgNo != "" {
		dst = appendJSONString(dst, msg.ClientMsgNo)
	} else if msg.MessageID != 0 {
		dst = append(dst, '"')
		dst = messageusecase.AppendLegacyReadClientMsgNo(dst, msg.MessageID, "")
		dst = append(dst, '"')
	} else {
		dst = append(dst, `""`...)
	}
	if msg.End != 0 {
		dst = append(dst, `,"end":`...)
		dst = strconv.AppendUint(dst, uint64(msg.End), 10)
	}
	if msg.EndReason != 0 {
		dst = append(dst, `,"end_reason":`...)
		dst = strconv.AppendUint(dst, uint64(msg.EndReason), 10)
	}
	if msg.Error != "" {
		dst = append(dst, `,"error":`...)
		dst = appendJSONString(dst, msg.Error)
	}
	if len(msg.StreamData) != 0 {
		dst = append(dst, `,"stream_data":`...)
		dst = appendJSONBase64Bytes(dst, msg.StreamData)
	}
	if msg.EventMeta != nil {
		dst = append(dst, `,"event_meta":`...)
		var err error
		dst, err = appendLegacyMessageEventMetaJSON(dst, msg.EventMeta)
		if err != nil {
			return nil, err
		}
	}
	if msg.EventHint != nil {
		dst = append(dst, `,"event_sync_hint":{"client_msg_no":`...)
		dst = appendJSONString(dst, msg.EventHint.ClientMsgNo)
		dst = append(dst, `,"from_msg_event_seq":`...)
		dst = strconv.AppendUint(dst, msg.EventHint.FromMsgEventSeq, 10)
		dst = append(dst, '}')
	}
	dst = append(dst, `,"message_seq":`...)
	dst = strconv.AppendUint(dst, msg.MessageSeq, 10)
	dst = append(dst, `,"from_uid":`...)
	dst = appendJSONString(dst, msg.FromUID)
	dst = append(dst, `,"channel_id":`...)
	dst = appendJSONString(dst, legacyMessageChannelID(uid, msg.ChannelID, msg.ChannelType))
	dst = append(dst, `,"channel_type":`...)
	dst = strconv.AppendUint(dst, uint64(msg.ChannelType), 10)
	if msg.Topic != "" {
		dst = append(dst, `,"topic":`...)
		dst = appendJSONString(dst, msg.Topic)
	}
	dst = append(dst, `,"expire":`...)
	dst = strconv.AppendUint(dst, uint64(msg.Expire), 10)
	dst = append(dst, `,"timestamp":`...)
	dst = strconv.AppendInt(dst, int64(msg.Timestamp), 10)
	dst = append(dst, `,"payload":`...)
	if len(msg.Payload) == 0 {
		dst = append(dst, "null"...)
	} else {
		dst = appendJSONBase64Bytes(dst, msg.Payload)
	}
	if len(msg.PublicationMetadata) != 0 {
		var view publication.AgentRoutingView
		if ok, err := publication.ParseAgentRoutingView(msg.PublicationMetadata, &view); err == nil && ok {
			dst = append(dst, `,"agent_routing":`...)
			dst = appendLegacyAgentRoutingBytesJSON(dst, view.HopDepth, view.CausationMsgID, view.WakeAll, view.TraceID, view.WakeUIDs[:view.WakeUIDCount])
		}
	}
	dst = append(dst, '}')
	return dst, nil
}

func appendLegacyAgentRoutingBytesJSON(dst []byte, hopDepth uint16, causationMsgID uint64, wakeAll bool, traceID []byte, wakeUIDs [][]byte) []byte {
	dst = append(dst, '{')
	first := true
	if len(wakeUIDs) > 0 {
		dst = append(dst, `"wake_uids":[`...)
		for i, uid := range wakeUIDs {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendJSONBytesString(dst, uid)
		}
		dst = append(dst, ']')
		first = false
	}
	if wakeAll {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"wake_all":true`...)
		first = false
	}
	if len(traceID) > 0 {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"trace_id":`...)
		dst = appendJSONBytesString(dst, traceID)
		first = false
	}
	if causationMsgID != 0 {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"causation_msg_id":"`...)
		dst = strconv.AppendUint(dst, causationMsgID, 10)
		dst = append(dst, '"')
		first = false
	}
	if !first {
		dst = append(dst, ',')
	}
	dst = append(dst, `"hop_depth":`...)
	dst = strconv.AppendUint(dst, uint64(hopDepth), 10)
	dst = append(dst, '}')
	return dst
}

func appendJSONBytesString(dst, s []byte) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if b >= 0x20 && b != '\\' && b != '"' && b != '<' && b != '>' && b != '&' {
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
				dst = append(dst, '\\', 'u', '0', '0', jsonHexDigits[b>>4], jsonHexDigits[b&0x0f])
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
			dst = append(dst, `\u202`...)
			dst = append(dst, jsonHexDigits[c&0x0f])
			i += size
			start = i
			continue
		}
		i += size
	}
	if start < len(s) {
		dst = append(dst, s[start:]...)
	}
	return append(dst, '"')
}

// appendJSONAny encodes common decoded JSON snapshot values directly into dst,
// matching encoding/json.Marshal byte-for-byte (including HTML escaping and
// deterministic sorted map keys) and falling back to json.Marshal otherwise.
func appendJSONAny(dst []byte, v any) ([]byte, error) {
	switch x := v.(type) {
	case nil:
		return append(dst, "null"...), nil
	case string:
		return appendJSONString(dst, x), nil
	case bool:
		return strconv.AppendBool(dst, x), nil
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return nil, &json.UnsupportedValueError{Str: strconv.FormatFloat(x, 'g', -1, 64)}
		}
		abs := math.Abs(x)
		fmtByte := byte('f')
		if abs != 0 && (abs < 1e-6 || abs >= 1e21) {
			fmtByte = 'e'
		}
		dst = strconv.AppendFloat(dst, x, fmtByte, -1, 64)
		if fmtByte == 'e' {
			n := len(dst)
			if n >= 4 && dst[n-4] == 'e' && dst[n-3] == '-' && dst[n-2] == '0' {
				dst[n-2] = dst[n-1]
				dst = dst[:n-1]
			}
		}
		return dst, nil
	case int:
		return strconv.AppendInt(dst, int64(x), 10), nil
	case int64:
		return strconv.AppendInt(dst, x, 10), nil
	case uint64:
		return strconv.AppendUint(dst, x, 10), nil
	case []any:
		if x == nil {
			return append(dst, "null"...), nil
		}
		dst = append(dst, '[')
		var err error
		for i, item := range x {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst, err = appendJSONAny(dst, item)
			if err != nil {
				return nil, err
			}
		}
		return append(dst, ']'), nil
	case map[string]any:
		if x == nil {
			return append(dst, "null"...), nil
		}
		if len(x) == 0 {
			return append(dst, "{}"...), nil
		}
		if len(x) == 1 {
			dst = append(dst, '{')
			var err error
			for k, val := range x {
				dst = appendJSONString(dst, k)
				dst = append(dst, ':')
				dst, err = appendJSONAny(dst, val)
				if err != nil {
					return nil, err
				}
			}
			return append(dst, '}'), nil
		}
		var keysBuf [8]string
		var keys []string
		if len(x) <= len(keysBuf) {
			keys = keysBuf[:0]
		} else {
			keys = make([]string, 0, len(x))
		}
		for k := range x {
			keys = append(keys, k)
		}
		if len(keys) <= len(keysBuf) {
			// Insertion sort avoids slices.Sort generic overhead on tiny maps.
			for i := 1; i < len(keys); i++ {
				cur := keys[i]
				j := i - 1
				for j >= 0 && keys[j] > cur {
					keys[j+1] = keys[j]
					j--
				}
				keys[j+1] = cur
			}
		} else {
			slices.Sort(keys)
		}
		dst = append(dst, '{')
		var err error
		for i, k := range keys {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendJSONString(dst, k)
			dst = append(dst, ':')
			dst, err = appendJSONAny(dst, x[k])
			if err != nil {
				return nil, err
			}
		}
		return append(dst, '}'), nil
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		return append(dst, raw...), nil
	}
}

func appendLegacyMessageEventMetaJSON(dst []byte, meta *messageusecase.MessageEventMeta) ([]byte, error) {
	dst = append(dst, `{"has_events":`...)
	dst = strconv.AppendBool(dst, meta.HasEvents)
	dst = append(dst, `,"completed":`...)
	dst = strconv.AppendBool(dst, meta.Completed)
	if meta.EventVersion != 0 {
		dst = append(dst, `,"event_version":`...)
		dst = strconv.AppendUint(dst, meta.EventVersion, 10)
	}
	if meta.LastMsgEventSeq != 0 {
		dst = append(dst, `,"last_msg_event_seq":`...)
		dst = strconv.AppendUint(dst, meta.LastMsgEventSeq, 10)
	}
	if meta.EventCount != 0 {
		dst = append(dst, `,"event_count":`...)
		dst = strconv.AppendInt(dst, int64(meta.EventCount), 10)
	}
	if meta.OpenEventCount != 0 {
		dst = append(dst, `,"open_event_count":`...)
		dst = strconv.AppendInt(dst, int64(meta.OpenEventCount), 10)
	}
	if len(meta.FinishWakeUIDs) > 0 {
		dst = append(dst, `,"finish_wake_uids":[`...)
		for i, uid := range meta.FinishWakeUIDs {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendJSONString(dst, uid)
		}
		dst = append(dst, ']')
	}
	if meta.FinishWakeAll {
		dst = append(dst, `,"finish_wake_all":true`...)
	}
	if len(meta.Events) > 0 {
		dst = append(dst, `,"events":[`...)
		for i := range meta.Events {
			if i > 0 {
				dst = append(dst, ',')
			}
			ev := &meta.Events[i]
			dst = append(dst, `{"event_key":`...)
			dst = appendJSONString(dst, ev.EventKey)
			dst = append(dst, `,"status":`...)
			dst = appendJSONString(dst, ev.Status)
			if ev.LastMsgEventSeq != 0 {
				dst = append(dst, `,"last_msg_event_seq":`...)
				dst = strconv.AppendUint(dst, ev.LastMsgEventSeq, 10)
			}
			if ev.Snapshot != nil {
				dst = append(dst, `,"snapshot":`...)
				var err error
				dst, err = appendJSONAny(dst, ev.Snapshot)
				if err != nil {
					return nil, err
				}
			}
			if ev.EndReason != 0 {
				dst = append(dst, `,"end_reason":`...)
				dst = strconv.AppendUint(dst, uint64(ev.EndReason), 10)
			}
			if ev.Error != "" {
				dst = append(dst, `,"error":`...)
				dst = appendJSONString(dst, ev.Error)
			}
			dst = append(dst, '}')
		}
		dst = append(dst, ']')
	}
	dst = append(dst, '}')
	return dst, nil
}

func appendSendMessageResponseJSON(dst []byte, resp *sendMessageResponse) []byte {
	dst = append(dst, `{"client_msg_no":`...)
	dst = appendJSONString(dst, resp.ClientMsgNo)
	dst = append(dst, `,"message_id":`...)
	dst = strconv.AppendInt(dst, resp.MessageID, 10)
	dst = append(dst, `,"message_seq":`...)
	dst = strconv.AppendUint(dst, resp.MessageSeq, 10)
	dst = append(dst, `,"reason":`...)
	dst = strconv.AppendUint(dst, uint64(resp.Reason), 10)
	if resp.ThreadChannelID != "" {
		dst = append(dst, `,"thread_channel_id":`...)
		dst = appendJSONString(dst, resp.ThreadChannelID)
	}
	if resp.ThreadChannelType != 0 {
		dst = append(dst, `,"thread_channel_type":`...)
		dst = strconv.AppendUint(dst, uint64(resp.ThreadChannelType), 10)
	}
	dst = append(dst, '}')
	return dst
}
