package webhook

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"io"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	webhookHexDigits        = "0123456789abcdef"
	maxPooledGzipScratchCap = 256 << 10
)

var (
	gzipWriterPool = sync.Pool{
		New: func() any {
			return gzip.NewWriter(io.Discard)
		},
	}
	gzipScratchBufPool = sync.Pool{
		New: func() any {
			return bytes.NewBuffer(make([]byte, 0, 8<<10))
		},
	}
)

func borrowGzipScratchBuf(hint int) *bytes.Buffer {
	buf := gzipScratchBufPool.Get().(*bytes.Buffer)
	buf.Reset()
	if hint > 0 && buf.Cap() < hint {
		buf.Grow(hint)
	}
	return buf
}

func releaseGzipScratchBuf(buf *bytes.Buffer) {
	if buf == nil || buf.Cap() > maxPooledGzipScratchCap {
		return
	}
	buf.Reset()
	gzipScratchBufPool.Put(buf)
}

func appendNotifyBody(messages []Message) []byte {
	capHint := 16 + len(messages)*288
	for i := range messages {
		m := &messages[i]
		capHint += len(m.Topic) + len(m.ClientMsgNo) + len(m.FromUID) + len(m.ChannelID) + base64.StdEncoding.EncodedLen(len(m.Payload))
	}
	dst := make([]byte, 0, capHint)
	dst = append(dst, '[')
	for i := range messages {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = append(dst, '{')
		dst = appendMessageFields(dst, &messages[i])
		dst = append(dst, '}')
	}
	dst = append(dst, ']')
	return dst
}

func appendOfflineBody(message OfflineMessage, compressThreshold int) ([]byte, error) {
	compress := compressThreshold > 0 && len(message.ToUIDs) >= compressThreshold
	capHint := 256 + len(message.Message.Topic) + len(message.Message.ClientMsgNo) +
		len(message.Message.FromUID) + len(message.Message.ChannelID) +
		base64.StdEncoding.EncodedLen(len(message.Message.Payload))
	if compress {
		capHint += 1024 + len(message.ToUIDs)*4
	} else {
		for _, uid := range message.ToUIDs {
			capHint += len(uid) + 3
		}
	}
	dst := make([]byte, 0, capHint)
	dst = append(dst, '{')
	dst = appendMessageFields(dst, &message.Message)
	if compress {
		var err error
		dst, err = appendCompressedToUIDs(dst, message.ToUIDs)
		if err != nil {
			return nil, err
		}
	} else if len(message.ToUIDs) > 0 {
		dst = append(dst, `,"to_uids":[`...)
		for i, uid := range message.ToUIDs {
			if i > 0 {
				dst = append(dst, ',')
			}
			dst = appendJSONString(dst, uid)
		}
		dst = append(dst, ']')
	}
	if sourceID := int64(message.Message.SourceID); sourceID != 0 {
		dst = append(dst, `,"source_id":`...)
		dst = strconv.AppendInt(dst, sourceID, 10)
	}
	dst = append(dst, '}')
	return dst, nil
}

func appendOnlineStatusBody(statuses []OnlineStatus) []byte {
	capHint := 16
	for i := range statuses {
		if statuses[i].Value != "" {
			capHint += len(statuses[i].Value) + 3
		}
	}
	dst := make([]byte, 0, capHint)
	dst = append(dst, '[')
	first := true
	for i := range statuses {
		if statuses[i].Value == "" {
			continue
		}
		if !first {
			dst = append(dst, ',')
		}
		first = false
		dst = appendJSONString(dst, statuses[i].Value)
	}
	dst = append(dst, ']')
	return dst
}

func appendSessionStatusBody(statuses []SessionStatus) []byte {
	capHint := 16 + len(statuses)*200
	for i := range statuses {
		s := &statuses[i]
		if s.UID != "" {
			capHint += len(s.UID) + len(s.DeviceID) + len(s.CloseReason) + len(s.Reason)
		}
	}
	dst := make([]byte, 0, capHint)
	dst = append(dst, '[')
	first := true
	for i := range statuses {
		s := &statuses[i]
		if s.UID == "" {
			continue
		}
		if !first {
			dst = append(dst, ',')
		}
		first = false
		dst = append(dst, `{"uid":`...)
		dst = appendJSONString(dst, s.UID)
		dst = append(dst, `,"device_flag":`...)
		dst = strconv.AppendUint(dst, uint64(s.DeviceFlag), 10)
		dst = append(dst, `,"device_id":`...)
		dst = appendJSONString(dst, s.DeviceID)
		dst = append(dst, `,"session_id":`...)
		dst = strconv.AppendUint(dst, s.SessionID, 10)
		dst = append(dst, `,"node_id":`...)
		dst = strconv.AppendUint(dst, s.NodeID, 10)
		dst = append(dst, `,"online":`...)
		dst = strconv.AppendBool(dst, s.Online)
		dst = append(dst, `,"device_online_count":`...)
		dst = strconv.AppendInt(dst, int64(s.DeviceOnlineCount), 10)
		dst = append(dst, `,"total_online_count":`...)
		dst = strconv.AppendInt(dst, int64(s.TotalOnlineCount), 10)
		if !s.Online {
			if s.CloseReason != "" {
				dst = append(dst, `,"close_reason":`...)
				dst = appendJSONString(dst, s.CloseReason)
			}
			if s.ReasonCode != 0 {
				dst = append(dst, `,"reason_code":`...)
				dst = strconv.AppendUint(dst, uint64(s.ReasonCode), 10)
			}
			if s.Reason != "" {
				dst = append(dst, `,"reason":`...)
				dst = appendJSONString(dst, s.Reason)
			}
		}
		dst = append(dst, `,"timestamp_ms":`...)
		dst = strconv.AppendInt(dst, s.TimestampMS, 10)
		dst = append(dst, '}')
	}
	dst = append(dst, ']')
	return dst
}

func appendMessageFields(dst []byte, msg *Message) []byte {
	dst = append(dst, `"header":{"no_persist":0,"red_dot":`...)
	if msg.RedDot {
		dst = append(dst, '1')
	} else {
		dst = append(dst, '0')
	}
	dst = append(dst, `,"sync_once":`...)
	if msg.SyncOnce {
		dst = append(dst, '1')
	} else {
		dst = append(dst, '0')
	}
	dst = append(dst, `},"setting":`...)
	dst = strconv.AppendUint(dst, uint64(msg.Setting), 10)
	if msg.Topic != "" {
		dst = append(dst, `,"topic":`...)
		dst = appendJSONString(dst, msg.Topic)
	}
	dst = append(dst, `,"expire":`...)
	dst = strconv.AppendUint(dst, uint64(msg.Expire), 10)
	dst = append(dst, `,"message_id":`...)
	dst = strconv.AppendUint(dst, msg.MessageID, 10)
	dst = append(dst, `,"message_idstr":"`...)
	dst = strconv.AppendUint(dst, msg.MessageID, 10)
	dst = append(dst, `","client_msg_no":`...)
	dst = appendJSONString(dst, msg.ClientMsgNo)
	dst = append(dst, `,"message_seq":`...)
	dst = strconv.AppendUint(dst, msg.MessageSeq, 10)
	dst = append(dst, `,"from_uid":`...)
	dst = appendJSONString(dst, msg.FromUID)
	dst = append(dst, `,"channel_id":`...)
	dst = appendJSONString(dst, msg.ChannelID)
	dst = append(dst, `,"channel_type":`...)
	dst = strconv.AppendUint(dst, uint64(msg.ChannelType), 10)
	dst = append(dst, `,"timestamp":`...)
	dst = strconv.AppendInt(dst, int64(int32(time.UnixMilli(msg.ServerTimestampMS).Unix())), 10)
	dst = append(dst, `,"payload":`...)
	if len(msg.Payload) == 0 {
		dst = append(dst, "null"...)
	} else {
		dst = appendBase64JSONString(dst, msg.Payload)
	}
	return dst
}

func appendCompressedToUIDs(dst []byte, values []string) ([]byte, error) {
	jsonHint := 4
	for _, v := range values {
		jsonHint += len(v) + 3
	}
	jsonBuf := borrowGzipScratchBuf(jsonHint)
	rawJSON := appendJSONStringSliceLine(jsonBuf.AvailableBuffer(), values)

	gzBuf := borrowGzipScratchBuf(1024)
	zw := gzipWriterPool.Get().(*gzip.Writer)
	zw.Reset(gzBuf)
	_, writeErr := zw.Write(rawJSON)
	closeErr := zw.Close()
	zw.Reset(io.Discard)
	gzipWriterPool.Put(zw)
	releaseGzipScratchBuf(jsonBuf)
	if writeErr != nil {
		releaseGzipScratchBuf(gzBuf)
		return nil, writeErr
	}
	if closeErr != nil {
		releaseGzipScratchBuf(gzBuf)
		return nil, closeErr
	}

	dst = append(dst, `,"compress":"gzip","compress_to_uids":`...)
	dst = appendBase64JSONString(dst, gzBuf.Bytes())
	releaseGzipScratchBuf(gzBuf)
	return dst, nil
}

func gzipJSONStringSlicePooled(values []string) ([]byte, error) {
	jsonHint := 4
	for _, v := range values {
		jsonHint += len(v) + 3
	}
	jsonBuf := borrowGzipScratchBuf(jsonHint)
	rawJSON := appendJSONStringSliceLine(jsonBuf.AvailableBuffer(), values)

	gzBuf := borrowGzipScratchBuf(1024)
	zw := gzipWriterPool.Get().(*gzip.Writer)
	zw.Reset(gzBuf)
	_, writeErr := zw.Write(rawJSON)
	closeErr := zw.Close()
	zw.Reset(io.Discard)
	gzipWriterPool.Put(zw)
	releaseGzipScratchBuf(jsonBuf)
	if writeErr != nil {
		releaseGzipScratchBuf(gzBuf)
		return nil, writeErr
	}
	if closeErr != nil {
		releaseGzipScratchBuf(gzBuf)
		return nil, closeErr
	}
	out := append([]byte(nil), gzBuf.Bytes()...)
	releaseGzipScratchBuf(gzBuf)
	return out, nil
}

func appendJSONStringSliceLine(dst []byte, values []string) []byte {
	if values == nil {
		return append(dst, "null\n"...)
	}
	dst = append(dst, '[')
	for i, v := range values {
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = appendJSONString(dst, v)
	}
	return append(dst, "]\n"...)
}

func appendBase64JSONString(dst []byte, src []byte) []byte {
	encLen := base64.StdEncoding.EncodedLen(len(src))
	start := len(dst)
	need := start + encLen + 2
	if cap(dst) < need {
		newCap := cap(dst) * 2
		if newCap < need {
			newCap = need
		}
		grown := make([]byte, need, newCap)
		copy(grown, dst)
		dst = grown
	} else {
		dst = dst[:need]
	}
	dst[start] = '"'
	base64.StdEncoding.Encode(dst[start+1:start+1+encLen], src)
	dst[start+1+encLen] = '"'
	return dst
}

var safeJSONByte = [256]bool{
	' ': true, '!': true, '#': true, '$': true, '%': true, '\'': true, '(': true, ')': true,
	'*': true, '+': true, ',': true, '-': true, '.': true, '/': true, '0': true, '1': true,
	'2': true, '3': true, '4': true, '5': true, '6': true, '7': true, '8': true, '9': true,
	':': true, ';': true, '=': true, '?': true, '@': true, 'A': true, 'B': true, 'C': true,
	'D': true, 'E': true, 'F': true, 'G': true, 'H': true, 'I': true, 'J': true, 'K': true,
	'L': true, 'M': true, 'N': true, 'O': true, 'P': true, 'Q': true, 'R': true, 'S': true,
	'T': true, 'U': true, 'V': true, 'W': true, 'X': true, 'Y': true, 'Z': true, '[': true,
	']': true, '^': true, '_': true, '`': true, 'a': true, 'b': true, 'c': true, 'd': true,
	'e': true, 'f': true, 'g': true, 'h': true, 'i': true, 'j': true, 'k': true, 'l': true,
	'm': true, 'n': true, 'o': true, 'p': true, 'q': true, 'r': true, 's': true, 't': true,
	'u': true, 'v': true, 'w': true, 'x': true, 'y': true, 'z': true, '{': true, '|': true,
	'}': true, '~': true, 0x7f: true,
}

// appendJSONString matches Go's encoding/json default HTML-safe string encoding byte-for-byte.
func appendJSONString(dst []byte, s string) []byte {
	dst = append(dst, '"')
	start := 0
	for i := 0; i < len(s); {
		b := s[i]
		if safeJSONByte[b] {
			i++
			continue
		}
		if b < utf8.RuneSelf {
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
				dst = append(dst, '\\', 'u', '0', '0', webhookHexDigits[b>>4], webhookHexDigits[b&0x0f])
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
			dst = append(dst, '\\', 'u', '2', '0', '2', webhookHexDigits[c&0x0f])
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
