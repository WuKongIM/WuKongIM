package api

import (
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"strconv"
	"sync"
	"unicode/utf8"

	conversationusecase "github.com/WuKongIM/WuKongIM/internal/usecase/conversation"
	messageusecase "github.com/WuKongIM/WuKongIM/internal/usecase/message"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/gin-gonic/gin"
)

const (
	conversationJSONSmallCap = 128 << 10
	conversationJSONLargeCap = 2 << 20
	jsonContentType          = "application/json; charset=utf-8"
)

// conversationJSONBufClassCaps defines exact power-of-two pooled response buffer
// capacities up to 2 MiB so mixed page sizes (25/100/200 list and sync) never
// thrash or poison a shared bucket.
var conversationJSONBufClassCaps = [...]int{
	32 << 10,
	64 << 10,
	128 << 10,
	256 << 10,
	512 << 10,
	1 << 20,
	2 << 20,
}

var conversationJSONBufPools [len(conversationJSONBufClassCaps)]sync.Pool

func init() {
	for i, capSize := range conversationJSONBufClassCaps {
		size := capSize
		conversationJSONBufPools[i].New = func() any {
			buf := make([]byte, 0, size)
			return &buf
		}
	}
}

func borrowConversationJSONBuf(hint int) *[]byte {
	for i, capSize := range conversationJSONBufClassCaps {
		if hint <= capSize {
			bp := conversationJSONBufPools[i].Get().(*[]byte)
			buf := (*bp)[:0]
			if cap(buf) < capSize {
				buf = make([]byte, 0, capSize)
			}
			*bp = buf
			return bp
		}
	}
	buf := make([]byte, 0, hint)
	return &buf
}

func releaseConversationJSONBuf(bp *[]byte) {
	if bp == nil {
		return
	}
	c := cap(*bp)
	if c > conversationJSONLargeCap {
		return
	}
	for i, capSize := range conversationJSONBufClassCaps {
		if c == capSize {
			*bp = (*bp)[:0]
			conversationJSONBufPools[i].Put(bp)
			return
		}
	}
}

func estimateConversationListJSONSize(result conversationusecase.ListResult) int {
	size := 224 + len(result.Items)*300 + len(result.Deletes)*72
	if result.NextCursor.ChannelID != "" {
		size += base64.RawURLEncoding.EncodedLen(19 + len(result.NextCursor.ChannelID))
	}
	for i := range result.Items {
		item := &result.Items[i]
		size += len(item.ChannelID)
		if m := item.LastMessage; m != nil {
			size += len(m.FromUID) + len(m.ClientMsgNo) + base64.StdEncoding.EncodedLen(len(m.Payload))
			if m.Version != 0 {
				size += 36
			}
			if m.UpdatedAtMS != 0 {
				size += 36
			}
		}
	}
	return size
}

func estimateConversationSyncLegacyJSONSize(result conversationusecase.LegacySyncResult) int {
	size := 64 + len(result.Items)*280
	for i := range result.Items {
		item := &result.Items[i]
		size += len(item.ChannelID) + len(item.LastClientMsgNo)
		for j := range item.Recents {
			msg := &item.Recents[j]
			size += 384 + len(msg.ChannelID) + len(msg.FromUID) + len(msg.ClientMsgNo) + len(msg.Topic) + len(msg.Error) +
				base64.StdEncoding.EncodedLen(len(msg.Payload)) + base64.StdEncoding.EncodedLen(len(msg.StreamData))
			if msg.Version != 0 {
				size += 36
			}
			if msg.UpdatedAtMS != 0 {
				size += 36
			}
		}
	}
	return size
}

// writeConversationJSON writes an already-encoded JSON payload synchronously so
// contentEpochWriter's restore fence executes before the first byte and the
// pooled buffer is never retained beyond Write.
func writeConversationJSON(c *gin.Context, data []byte) {
	header := c.Writer.Header()
	if val := header["Content-Type"]; len(val) == 0 {
		header["Content-Type"] = []string{jsonContentType}
	}
	c.Status(http.StatusOK)
	if _, err := c.Writer.Write(data); err != nil {
		_ = c.Error(err)
	}
}

// appendConversationListJSON encodes /conversation/list directly from usecase
// results without intermediate DTO structs or encoding/json reflection,
// matching json.Marshal(newConversationListResponse(...)) byte-for-byte.
func appendConversationListJSON(dst []byte, uid string, result conversationusecase.ListResult) []byte {
	dst = append(dst, `{"conversations":[`...)
	for i := range result.Items {
		if i > 0 {
			dst = append(dst, ',')
		}
		item := &result.Items[i]
		dst = append(dst, `{"channel_id":`...)
		dst = appendJSONString(dst, legacyMessageChannelID(uid, item.ChannelID, uint8(item.ChannelType)))
		dst = append(dst, `,"channel_type":`...)
		dst = strconv.AppendInt(dst, item.ChannelType, 10)
		dst = append(dst, `,"active_at":`...)
		dst = strconv.AppendInt(dst, item.ActiveAt, 10)
		dst = append(dst, `,"read_seq":`...)
		dst = strconv.AppendUint(dst, item.ReadSeq, 10)
		dst = append(dst, `,"deleted_to_seq":`...)
		dst = strconv.AppendUint(dst, item.DeletedToSeq, 10)
		dst = append(dst, `,"unread":`...)
		dst = strconv.AppendUint(dst, item.Unread, 10)
		if item.LastMessage == nil {
			dst = append(dst, `,"last_message":null}`...)
			continue
		}
		m := item.LastMessage
		dst = append(dst, `,"last_message":{`...)
		if m.Version != 0 {
			dst = append(dst, `"version":"`...)
			dst = strconv.AppendUint(dst, m.Version, 10)
			dst = append(dst, `",`...)
		}
		if m.UpdatedAtMS != 0 {
			dst = append(dst, `"updated_at_ms":`...)
			dst = strconv.AppendInt(dst, m.UpdatedAtMS, 10)
			dst = append(dst, ',')
		}
		dst = append(dst, `"message_id":`...)
		dst = strconv.AppendUint(dst, m.MessageID, 10)
		dst = append(dst, `,"message_idstr":"`...)
		dst = strconv.AppendUint(dst, m.MessageID, 10)
		dst = append(dst, `","message_seq":`...)
		dst = strconv.AppendUint(dst, m.MessageSeq, 10)
		dst = append(dst, `,"from_uid":`...)
		dst = appendJSONString(dst, m.FromUID)
		dst = append(dst, `,"client_msg_no":`...)
		dst = appendJSONString(dst, m.ClientMsgNo)
		dst = append(dst, `,"server_timestamp_ms":`...)
		dst = strconv.AppendInt(dst, m.ServerTimestampMS, 10)
		dst = append(dst, `,"payload":`...)
		dst = appendJSONBase64Bytes(dst, m.Payload)
		dst = append(dst, `}}`...)
	}
	dst = append(dst, `],"deletes":[`...)
	for i := range result.Deletes {
		if i > 0 {
			dst = append(dst, ',')
		}
		key := result.Deletes[i]
		dst = append(dst, `{"channel_id":`...)
		dst = appendJSONString(dst, legacyMessageChannelID(uid, key.ChannelID, uint8(key.ChannelType)))
		dst = append(dst, `,"channel_type":`...)
		dst = strconv.AppendInt(dst, key.ChannelType, 10)
		dst = append(dst, '}')
	}
	dst = append(dst, ']')
	if (!result.Done || result.NextCursor.ChannelID != "") && result.NextCursor.ChannelID != "" && len(result.NextCursor.ChannelID) <= int(^uint16(0)) {
		dst = append(dst, `,"next_cursor":"`...)
		dst = appendEncodedConversationListCursor(dst, conversationListCursor{
			ActiveAt:    result.NextCursor.ActiveAt,
			ChannelID:   result.NextCursor.ChannelID,
			ChannelType: result.NextCursor.ChannelType,
		})
		dst = append(dst, '"')
	}
	dst = append(dst, `,"done":`...)
	dst = strconv.AppendBool(dst, result.Done)
	dst = append(dst, `,"coverage":`...)
	dst = strconv.AppendInt(dst, result.Coverage, 10)
	dst = append(dst, `,"tombstones_retained_since":`...)
	dst = strconv.AppendInt(dst, result.TombstonesRetainedSince, 10)
	dst = append(dst, `,"reset_required":`...)
	dst = strconv.AppendBool(dst, result.ResetRequired)
	dst = append(dst, '}')
	return dst
}

func appendEncodedConversationListCursor(dst []byte, cursor conversationListCursor) []byte {
	rawLen := 19 + len(cursor.ChannelID)
	var stackBuf [256]byte
	var raw []byte
	if rawLen <= len(stackBuf) {
		raw = stackBuf[:rawLen]
	} else {
		raw = make([]byte, rawLen)
	}
	raw[0] = conversationListCursorVersion
	binary.BigEndian.PutUint64(raw[1:9], uint64(cursor.ActiveAt))
	binary.BigEndian.PutUint64(raw[9:17], uint64(cursor.ChannelType))
	binary.BigEndian.PutUint16(raw[17:19], uint16(len(cursor.ChannelID)))
	copy(raw[19:], cursor.ChannelID)

	encLen := base64.RawURLEncoding.EncodedLen(rawLen)
	start := len(dst)
	dst = growBytes(dst, encLen)
	base64.RawURLEncoding.Encode(dst[start:start+encLen], raw)
	return dst
}

// appendConversationSyncLegacyJSON encodes /conversation/sync directly from
// usecase results without intermediate DTO slices, payload copies, or
// encoding/json reflection, matching json.Marshal(buildConversationSyncLegacyResponse(...))
// byte-for-byte.
func appendConversationSyncLegacyJSON(dst []byte, uid, systemUID string, result conversationusecase.LegacySyncResult) ([]byte, error) {
	dst = append(dst, '[')
	written := 0
	for i := range result.Items {
		item := &result.Items[i]
		channelID := legacyMessageChannelID(uid, item.ChannelID, item.ChannelType)
		if item.ChannelType == frame.ChannelTypePerson && channelID == systemUID {
			continue
		}
		if written > 0 {
			dst = append(dst, ',')
		}
		written++

		lastClientMsgNo := item.LastClientMsgNo
		if lastClientMsgNo == "" {
			for j := range item.Recents {
				msg := &item.Recents[j]
				if msg.MessageSeq == item.LastMessageSeq {
					lastClientMsgNo = messageusecase.LegacyReadClientMsgNo(msg.MessageID, msg.ClientMsgNo)
					break
				}
			}
		}

		dst = append(dst, `{"channel_id":`...)
		dst = appendJSONString(dst, channelID)
		dst = append(dst, `,"channel_type":`...)
		dst = strconv.AppendUint(dst, uint64(item.ChannelType), 10)
		dst = append(dst, `,"unread":`...)
		dst = strconv.AppendUint(dst, item.Unread, 10)
		dst = append(dst, `,"timestamp":`...)
		dst = strconv.AppendInt(dst, item.Timestamp, 10)
		dst = append(dst, `,"last_msg_seq":`...)
		dst = strconv.AppendUint(dst, item.LastMessageSeq, 10)
		dst = append(dst, `,"last_client_msg_no":`...)
		dst = appendJSONString(dst, lastClientMsgNo)
		dst = append(dst, `,"offset_msg_seq":`...)
		dst = strconv.AppendInt(dst, item.OffsetMessageSeq, 10)
		dst = append(dst, `,"readed_to_msg_seq":`...)
		dst = strconv.AppendUint(dst, item.ReadToMessageSeq, 10)
		dst = append(dst, `,"version":`...)
		dst = strconv.AppendInt(dst, item.Version, 10)
		dst = append(dst, `,"recents":[`...)

		for j := range item.Recents {
			if j > 0 {
				dst = append(dst, ',')
			}
			var err error
			dst, err = appendLegacyRecentMessageJSON(dst, uid, systemUID, &item.Recents[j])
			if err != nil {
				return nil, err
			}
		}
		dst = append(dst, `]}`...)
	}
	dst = append(dst, ']')
	return dst, nil
}

func appendLegacyRecentMessageJSON(dst []byte, uid, systemUID string, msg *conversationusecase.LegacyRecentMessage) ([]byte, error) {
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
	dst = appendJSONString(dst, messageusecase.LegacyReadClientMsgNo(msg.MessageID, msg.ClientMsgNo))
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
		dst, err = appendLegacyMessageEventMetaJSON(dst, legacyMessageEventMetaToSynced(msg.EventMeta))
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
	fromUID := msg.FromUID
	if fromUID == systemUID {
		fromUID = ""
	}
	dst = append(dst, `,"message_seq":`...)
	dst = strconv.AppendUint(dst, msg.MessageSeq, 10)
	dst = append(dst, `,"from_uid":`...)
	dst = appendJSONString(dst, fromUID)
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
	dst = append(dst, '}')
	return dst, nil
}

func boolDigit(v bool) byte {
	if v {
		return '1'
	}
	return '0'
}

func growBytes(dst []byte, n int) []byte {
	need := len(dst) + n
	if need <= cap(dst) {
		return dst[:need]
	}
	newCap := cap(dst) * 2
	if newCap < need {
		newCap = need
	}
	grown := make([]byte, need, newCap)
	copy(grown, dst)
	return grown
}

func appendJSONBase64Bytes(dst []byte, b []byte) []byte {
	if b == nil {
		return append(dst, "null"...)
	}
	if len(b) == 0 {
		return append(dst, `""`...)
	}
	encLen := base64.StdEncoding.EncodedLen(len(b))
	start := len(dst)
	dst = growBytes(dst, encLen+2)
	dst[start] = '"'
	base64.StdEncoding.Encode(dst[start+1:start+1+encLen], b)
	dst[start+1+encLen] = '"'
	return dst
}

const jsonHexDigits = "0123456789abcdef"

// appendJSONString matches Go's encoding/json default HTML-safe string encoding
// byte-for-byte, copying safe ASCII runs directly without reflection.
func appendJSONString(dst []byte, s string) []byte {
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
			dst = append(dst, '\\', 'u', '2', '0', '2', jsonHexDigits[c&0x0f])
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
