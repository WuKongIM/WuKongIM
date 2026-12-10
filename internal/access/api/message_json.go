package api

import (
	"encoding/base64"
	"encoding/json"
	"strconv"

	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/publication"
)

func estimateChannelMessageSyncJSONSize(messages []messageusecase.SyncedMessage) int {
	size := 96 + len(messages)*280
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
		if routing, ok, err := publication.DecodeAgentRouting(msg.PublicationMetadata); err == nil && ok {
			dst = append(dst, `,"agent_routing":`...)
			dst = appendLegacyAgentRoutingJSON(dst, &routing)
		}
	}
	dst = append(dst, '}')
	return dst, nil
}

func appendLegacyAgentRoutingJSON(dst []byte, routing *publication.AgentRouting) []byte {
	dst = append(dst, '{')
	first := true
	if len(routing.WakeUIDs) > 0 {
		dst = append(dst, `"wake_uids":[`...)
		for i, uid := range routing.WakeUIDs {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendJSONString(dst, uid)
		}
		dst = append(dst, ']')
		first = false
	}
	if routing.WakeAll {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"wake_all":true`...)
		first = false
	}
	if routing.TraceID != "" {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"trace_id":`...)
		dst = appendJSONString(dst, routing.TraceID)
		first = false
	}
	if routing.CausationMsgID != 0 {
		if !first {
			dst = append(dst, ',')
		}
		dst = append(dst, `"causation_msg_id":"`...)
		dst = strconv.AppendUint(dst, routing.CausationMsgID, 10)
		dst = append(dst, '"')
		first = false
	}
	if !first {
		dst = append(dst, ',')
	}
	dst = append(dst, `"hop_depth":`...)
	dst = strconv.AppendUint(dst, uint64(routing.HopDepth), 10)
	dst = append(dst, '}')
	return dst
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
				raw, err := json.Marshal(ev.Snapshot)
				if err != nil {
					return nil, err
				}
				dst = append(dst, `,"snapshot":`...)
				dst = append(dst, raw...)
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
