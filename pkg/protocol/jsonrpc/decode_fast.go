package jsonrpc

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
)

// DecodeFrameBytes decodes one JSON-RPC message from the start of in directly into a
// protocol frame and optional reply token, returning the number of consumed bytes.
// When in contains a partial JSON value, it returns io.ErrUnexpectedEOF (or io.EOF if
// empty/whitespace-only) matching json.NewDecoder semantics.
// Decoded frames never alias in.
func DecodeFrameBytes(in []byte) (frame.Frame, string, int, error) {
	if f, token, consumed, ok := decodeFrameBytesFast(in); ok {
		return f, token, consumed, nil
	}

	reader := bytes.NewReader(in)
	decoder := json.NewDecoder(reader)
	msg, _, err := Decode(decoder)
	if err != nil {
		return nil, "", 0, err
	}
	f, replyToken, err := ToFrame(msg)
	if err != nil {
		if sendReq, ok := msg.(SendRequest); ok && sendReq.Params.AgentRouting != nil {
			f = sendReq.Params.ToProto()
			replyToken = sendReq.ID
			err = nil
		} else {
			return nil, "", 0, err
		}
	}
	return f, replyToken, int(decoder.InputOffset()), nil
}

func decodeFrameBytesFast(in []byte) (frame.Frame, string, int, bool) {
	start, end, ok := scanFirstJSONObject(in)
	if !ok {
		return nil, "", 0, false
	}
	obj := in[start:end]
	if !json.Valid(obj) {
		return nil, "", 0, false
	}

	var (
		rawVersion []byte
		rawID      []byte
		rawMethod  []byte
		rawParams  []byte
		seenMask   uint8
	)
	const (
		seenVersion uint8 = 1 << iota
		seenID
		seenMethod
		seenParams
	)

	if !iterJSONObject(obj, func(key, val []byte) bool {
		switch string(key) {
		case "jsonrpc":
			if seenMask&seenVersion != 0 {
				return false
			}
			seenMask |= seenVersion
			rawVersion = val
		case "id":
			if seenMask&seenID != 0 {
				return false
			}
			seenMask |= seenID
			rawID = val
		case "method":
			if seenMask&seenMethod != 0 {
				return false
			}
			seenMask |= seenMethod
			rawMethod = val
		case "params":
			if seenMask&seenParams != 0 {
				return false
			}
			seenMask |= seenParams
			rawParams = val
		default:
			return false
		}
		return true
	}) {
		return nil, "", 0, false
	}

	if seenMask&seenVersion != 0 && !bytes.Equal(rawVersion, []byte(`"2.0"`)) {
		return nil, "", 0, false
	}
	if seenMask&seenMethod == 0 {
		return nil, "", 0, false
	}
	methodBytes, ok := simpleJSONStringBytes(rawMethod)
	if !ok || len(methodBytes) == 0 {
		return nil, "", 0, false
	}

	// Notification path: recvack (no id or empty id).
	if seenMask&seenID == 0 {
		if bytes.Equal(methodBytes, []byte(MethodRecvAck)) {
			if seenMask&seenParams == 0 {
				return nil, "", 0, false
			}
			params, ok := parseRecvAckParamsFast(rawParams)
			if !ok {
				return nil, "", 0, false
			}
			return params.ToProto(), "", end, true
		}
		return nil, "", 0, false
	}

	// Request path requires a non-null string id.
	idBytes, ok := simpleJSONStringBytes(rawID)
	if !ok {
		return nil, "", 0, false
	}

	switch string(methodBytes) {
	case MethodSend:
		if seenMask&seenParams == 0 {
			return nil, "", 0, false
		}
		params, ok := parseSendParamsFast(rawParams, true)
		if !ok || params.AgentRouting != nil {
			return nil, "", 0, false
		}
		return buildSendPacket(params, nil), string(idBytes), end, true

	case MethodPing:
		if seenMask&seenParams != 0 && !bytes.Equal(rawParams, []byte("null")) && !isEmptyJSONObject(rawParams) {
			return nil, "", 0, false
		}
		return &frame.PingPacket{}, string(idBytes), end, true
	}

	return nil, "", 0, false
}

// scanFirstJSONObject locates the exact [start:end] slice of the first top-level JSON
// object in in. It returns ok=false for whitespace-only, truncated, non-object, or
// malformed inputs so the caller falls back to json.NewDecoder for exact error semantics.
func scanFirstJSONObject(in []byte) (int, int, bool) {
	pos := skipJSONSpaces(in, 0)
	if pos >= len(in) || in[pos] != '{' {
		return 0, 0, false
	}
	start := pos
	depth := 0
	inString := false
	for i := pos; i < len(in); i++ {
		b := in[i]
		if inString {
			if b == '\\' {
				i++
				if i >= len(in) {
					return 0, 0, false
				}
				continue
			}
			if b == '"' {
				inString = false
			}
			continue
		}
		switch b {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return start, i + 1, true
			}
		}
	}
	return 0, 0, false
}

// iterJSONObject iterates top-level key/value pairs of a validated JSON object.
// Keys containing backslash escapes return false so callers fall back to encoding/json.
func iterJSONObject(obj []byte, fn func(key, val []byte) bool) bool {
	pos := skipJSONSpaces(obj, 0)
	if pos >= len(obj) || obj[pos] != '{' {
		return false
	}
	pos = skipJSONSpaces(obj, pos+1)
	if pos < len(obj) && obj[pos] == '}' {
		return skipJSONSpaces(obj, pos+1) == len(obj)
	}
	for {
		if pos >= len(obj) || obj[pos] != '"' {
			return false
		}
		keyStart := pos + 1
		pos++
		for pos < len(obj) && obj[pos] != '"' {
			if obj[pos] == '\\' {
				return false
			}
			pos++
		}
		if pos >= len(obj) {
			return false
		}
		key := obj[keyStart:pos]
		pos = skipJSONSpaces(obj, pos+1)
		if pos >= len(obj) || obj[pos] != ':' {
			return false
		}
		pos = skipJSONSpaces(obj, pos+1)
		valStart := pos
		valEnd, ok := scanJSONValueEnd(obj, pos)
		if !ok {
			return false
		}
		if !fn(key, obj[valStart:valEnd]) {
			return false
		}
		pos = skipJSONSpaces(obj, valEnd)
		if pos >= len(obj) {
			return false
		}
		if obj[pos] == '}' {
			return skipJSONSpaces(obj, pos+1) == len(obj)
		}
		if obj[pos] != ',' {
			return false
		}
		pos = skipJSONSpaces(obj, pos+1)
	}
}

func scanJSONValueEnd(b []byte, pos int) (int, bool) {
	if pos >= len(b) {
		return 0, false
	}
	switch b[pos] {
	case '"':
		pos++
		for pos < len(b) {
			if b[pos] == '\\' {
				pos += 2
				continue
			}
			if b[pos] == '"' {
				return pos + 1, true
			}
			pos++
		}
		return 0, false
	case '{', '[':
		depth := 0
		inString := false
		for i := pos; i < len(b); i++ {
			c := b[i]
			if inString {
				if c == '\\' {
					i++
					continue
				}
				if c == '"' {
					inString = false
				}
				continue
			}
			switch c {
			case '"':
				inString = true
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, true
				}
			}
		}
		return 0, false
	default:
		start := pos
		for pos < len(b) {
			switch b[pos] {
			case ' ', '\t', '\n', '\r', ',', '}', ']':
				return pos, pos > start
			}
			pos++
		}
		return pos, pos > start
	}
}

func skipJSONSpaces(b []byte, pos int) int {
	for pos < len(b) {
		switch b[pos] {
		case ' ', '\t', '\n', '\r':
			pos++
		default:
			return pos
		}
	}
	return pos
}

func simpleJSONStringBytes(raw []byte) ([]byte, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return nil, false
	}
	inner := raw[1 : len(raw)-1]
	for i := 0; i < len(inner); i++ {
		if inner[i] == '\\' || inner[i] < 0x20 {
			return nil, false
		}
	}
	return inner, true
}

func isEmptyJSONObject(raw []byte) bool {
	pos := skipJSONSpaces(raw, 0)
	if pos >= len(raw) || raw[pos] != '{' {
		return false
	}
	pos = skipJSONSpaces(raw, pos+1)
	if pos >= len(raw) || raw[pos] != '}' {
		return false
	}
	return skipJSONSpaces(raw, pos+1) == len(raw)
}

func parseJSONBool(raw []byte) (bool, bool) {
	if bytes.Equal(raw, []byte("true")) {
		return true, true
	}
	if bytes.Equal(raw, []byte("false")) {
		return false, true
	}
	return false, false
}

func parseJSONUint64(raw []byte) (uint64, bool) {
	if len(raw) == 0 || (len(raw) > 1 && raw[0] == '0') {
		return 0, false
	}
	var v uint64
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		d := uint64(c - '0')
		if v > (math.MaxUint64-d)/10 {
			return 0, false
		}
		v = v*10 + d
	}
	return v, true
}

func parseJSONInt(raw []byte) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	neg := false
	s := raw
	if s[0] == '-' {
		neg = true
		s = s[1:]
		if len(s) == 0 {
			return 0, false
		}
	}
	u, ok := parseJSONUint64(s)
	if !ok {
		return 0, false
	}
	if neg {
		if u > uint64(math.MaxInt)+1 {
			return 0, false
		}
		return int(-int64(u)), true
	}
	if u > uint64(math.MaxInt) {
		return 0, false
	}
	return int(u), true
}

func parseHeaderFast(raw []byte) (Header, bool) {
	var (
		h     Header
		camel uint8
		seen  uint16
	)
	const (
		cNoPersist uint8 = 1 << iota
		cRedDot
		cSyncOnce
		cDup
	)
	const (
		sNoPersist uint16 = 1 << iota
		sNoPersistSnake
		sRedDot
		sRedDotSnake
		sSyncOnce
		sSyncOnceSnake
		sDup
		sDupUpper
		sEnd
	)
	if !iterJSONObject(raw, func(key, val []byte) bool {
		v, ok := parseJSONBool(val)
		if !ok {
			return false
		}
		switch string(key) {
		case "noPersist":
			if seen&sNoPersist != 0 {
				return false
			}
			seen |= sNoPersist
			camel |= cNoPersist
			h.NoPersist = v
		case "no_persist":
			if seen&sNoPersistSnake != 0 {
				return false
			}
			seen |= sNoPersistSnake
			if camel&cNoPersist == 0 {
				h.NoPersist = v
			}
		case "redDot":
			if seen&sRedDot != 0 {
				return false
			}
			seen |= sRedDot
			camel |= cRedDot
			h.RedDot = v
		case "red_dot":
			if seen&sRedDotSnake != 0 {
				return false
			}
			seen |= sRedDotSnake
			if camel&cRedDot == 0 {
				h.RedDot = v
			}
		case "syncOnce":
			if seen&sSyncOnce != 0 {
				return false
			}
			seen |= sSyncOnce
			camel |= cSyncOnce
			h.SyncOnce = v
		case "sync_once":
			if seen&sSyncOnceSnake != 0 {
				return false
			}
			seen |= sSyncOnceSnake
			if camel&cSyncOnce == 0 {
				h.SyncOnce = v
			}
		case "dup":
			if seen&sDup != 0 {
				return false
			}
			seen |= sDup
			camel |= cDup
			h.Dup = v
		case "DUP":
			if seen&sDupUpper != 0 {
				return false
			}
			seen |= sDupUpper
			if camel&cDup == 0 {
				h.Dup = v
			}
		case "end":
			if seen&sEnd != 0 {
				return false
			}
			seen |= sEnd
			h.End = v
		default:
			return false
		}
		return true
	}) {
		return Header{}, false
	}
	return h, true
}

func parseSettingFast(raw []byte) (SettingFlags, bool) {
	var (
		s    SettingFlags
		seen uint8
	)
	const (
		sReceipt uint8 = 1 << iota
		sSignal
		sStream
		sTopic
	)
	if !iterJSONObject(raw, func(key, val []byte) bool {
		v, ok := parseJSONBool(val)
		if !ok {
			return false
		}
		switch string(key) {
		case "receipt":
			if seen&sReceipt != 0 {
				return false
			}
			seen |= sReceipt
			s.Receipt = v
		case "signal":
			if seen&sSignal != 0 {
				return false
			}
			seen |= sSignal
			s.Signal = v
		case "stream":
			if seen&sStream != 0 {
				return false
			}
			seen |= sStream
			s.Stream = v
		case "topic":
			if seen&sTopic != 0 {
				return false
			}
			seen |= sTopic
			s.Topic = v
		default:
			return false
		}
		return true
	}) {
		return SettingFlags{}, false
	}
	return s, true
}

func parseSendParamsFast(raw []byte, preValidated bool) (SendParams, bool) {
	var (
		p      SendParams
		camel  uint8
		seen   uint32
		rawPay []byte
		hasPay bool
	)
	const (
		cMsgKey uint8 = 1 << iota
		cClientMsgNo
		cStreamNo
		cChannelID
		cChannelType
	)
	const (
		sHeader uint32 = 1 << iota
		sSetting
		sMsgKey
		sMsgKeySnake
		sExpire
		sClientMsgNo
		sClientMsgNoSnake
		sStreamNo
		sStreamNoSnake
		sChannelID
		sChannelIDSnake
		sChannelType
		sChannelTypeSnake
		sTopic
		sPayload
	)

	if !iterJSONObject(raw, func(key, val []byte) bool {
		switch string(key) {
		case "header":
			if seen&sHeader != 0 {
				return false
			}
			seen |= sHeader
			h, ok := parseHeaderFast(val)
			if !ok {
				return false
			}
			p.Header = h
		case "setting":
			if seen&sSetting != 0 {
				return false
			}
			seen |= sSetting
			s, ok := parseSettingFast(val)
			if !ok {
				return false
			}
			p.Setting = s
		case "msgKey":
			if seen&sMsgKey != 0 {
				return false
			}
			seen |= sMsgKey
			sb, ok := simpleJSONStringBytes(val)
			if !ok {
				return false
			}
			camel |= cMsgKey
			p.MsgKey = string(sb)
		case "msg_key":
			if seen&sMsgKeySnake != 0 {
				return false
			}
			seen |= sMsgKeySnake
			sb, ok := simpleJSONStringBytes(val)
			if !ok {
				return false
			}
			if camel&cMsgKey == 0 {
				p.MsgKey = string(sb)
			}
		case "expire":
			if seen&sExpire != 0 {
				return false
			}
			seen |= sExpire
			u, ok := parseJSONUint64(val)
			if !ok || u > math.MaxUint32 {
				return false
			}
			p.Expire = uint32(u)
		case "clientMsgNo":
			if seen&sClientMsgNo != 0 {
				return false
			}
			seen |= sClientMsgNo
			sb, ok := simpleJSONStringBytes(val)
			if !ok {
				return false
			}
			camel |= cClientMsgNo
			p.ClientMsgNo = string(sb)
		case "client_msg_no":
			if seen&sClientMsgNoSnake != 0 {
				return false
			}
			seen |= sClientMsgNoSnake
			sb, ok := simpleJSONStringBytes(val)
			if !ok {
				return false
			}
			if camel&cClientMsgNo == 0 {
				p.ClientMsgNo = string(sb)
			}
		case "streamNo":
			if seen&sStreamNo != 0 {
				return false
			}
			seen |= sStreamNo
			sb, ok := simpleJSONStringBytes(val)
			if !ok {
				return false
			}
			camel |= cStreamNo
			p.StreamNo = string(sb)
		case "stream_no":
			if seen&sStreamNoSnake != 0 {
				return false
			}
			seen |= sStreamNoSnake
			sb, ok := simpleJSONStringBytes(val)
			if !ok {
				return false
			}
			if camel&cStreamNo == 0 {
				p.StreamNo = string(sb)
			}
		case "channelId":
			if seen&sChannelID != 0 {
				return false
			}
			seen |= sChannelID
			sb, ok := simpleJSONStringBytes(val)
			if !ok {
				return false
			}
			camel |= cChannelID
			p.ChannelID = string(sb)
		case "channel_id":
			if seen&sChannelIDSnake != 0 {
				return false
			}
			seen |= sChannelIDSnake
			sb, ok := simpleJSONStringBytes(val)
			if !ok {
				return false
			}
			if camel&cChannelID == 0 {
				p.ChannelID = string(sb)
			}
		case "channelType":
			if seen&sChannelType != 0 {
				return false
			}
			seen |= sChannelType
			iv, ok := parseJSONInt(val)
			if !ok {
				return false
			}
			camel |= cChannelType
			p.ChannelType = iv
		case "channel_type":
			if seen&sChannelTypeSnake != 0 {
				return false
			}
			seen |= sChannelTypeSnake
			iv, ok := parseJSONInt(val)
			if !ok {
				return false
			}
			if camel&cChannelType == 0 {
				p.ChannelType = iv
			}
		case "topic":
			if seen&sTopic != 0 {
				return false
			}
			seen |= sTopic
			sb, ok := simpleJSONStringBytes(val)
			if !ok {
				return false
			}
			p.Topic = string(sb)
		case "payload":
			if seen&sPayload != 0 {
				return false
			}
			seen |= sPayload
			rawPay = val
			hasPay = true
		default:
			return false
		}
		return true
	}) {
		return SendParams{}, false
	}

	if hasPay {
		payload, ok := decodeEasySDKPayloadFast(rawPay, preValidated)
		if !ok {
			return SendParams{}, false
		}
		p.Payload = payload
	}
	return p, true
}

func decodeEasySDKPayloadFast(raw []byte, preValidated bool) ([]byte, bool) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, true
	}
	if raw[0] == '"' {
		inner, ok := simpleJSONStringBytes(raw)
		if !ok {
			return nil, false
		}
		if json.Valid(inner) {
			return append([]byte(nil), inner...), true
		}
		decoded := make([]byte, base64.StdEncoding.DecodedLen(len(inner)))
		n, err := base64.StdEncoding.Decode(decoded, inner)
		if err != nil {
			return nil, false
		}
		return decoded[:n], true
	}
	if !preValidated && !json.Valid(raw) {
		return nil, false
	}
	return append([]byte(nil), raw...), true
}

func parseRecvAckParamsFast(raw []byte) (RecvAckParams, bool) {
	var (
		p     RecvAckParams
		camel uint8
		seen  uint8
	)
	const (
		cMessageID uint8 = 1 << iota
		cMessageSeq
	)
	const (
		sHeader uint8 = 1 << iota
		sMessageID
		sMessageIDSnake
		sMessageSeq
		sMessageSeqSnake
	)

	if !iterJSONObject(raw, func(key, val []byte) bool {
		switch string(key) {
		case "header":
			if seen&sHeader != 0 {
				return false
			}
			seen |= sHeader
			h, ok := parseHeaderFast(val)
			if !ok {
				return false
			}
			p.Header = h
		case "messageId":
			if seen&sMessageID != 0 {
				return false
			}
			seen |= sMessageID
			sb, ok := simpleJSONStringBytes(val)
			if !ok {
				return false
			}
			camel |= cMessageID
			p.MessageID = string(sb)
		case "message_id":
			if seen&sMessageIDSnake != 0 {
				return false
			}
			seen |= sMessageIDSnake
			sb, ok := simpleJSONStringBytes(val)
			if !ok {
				return false
			}
			if camel&cMessageID == 0 {
				p.MessageID = string(sb)
			}
		case "messageSeq":
			if seen&sMessageSeq != 0 {
				return false
			}
			seen |= sMessageSeq
			u, ok := parseJSONUint64(val)
			if !ok {
				return false
			}
			camel |= cMessageSeq
			p.MessageSeq = u
		case "message_seq":
			if seen&sMessageSeqSnake != 0 {
				return false
			}
			seen |= sMessageSeqSnake
			u, ok := parseJSONUint64(val)
			if !ok {
				return false
			}
			if camel&cMessageSeq == 0 {
				p.MessageSeq = u
			}
		default:
			return false
		}
		return true
	}) {
		return RecvAckParams{}, false
	}
	return p, true
}
