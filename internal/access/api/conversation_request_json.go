package api

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"sync"

	"github.com/gin-gonic/gin"
)

const (
	conversationReqFastBufInitCap = 512
	conversationReqFastBufMaxCap  = 64 << 10
)

var conversationReqBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 0, conversationReqFastBufInitCap)
		return &buf
	},
}

func readConversationReqBody(c *gin.Context) (bp *[]byte, body []byte, overflow bool, err error) {
	if c.Request == nil || c.Request.Body == nil {
		return nil, nil, true, nil
	}
	bp = conversationReqBufPool.Get().(*[]byte)
	buf := (*bp)[:0]
	for {
		if len(buf) == cap(buf) {
			if cap(buf) >= conversationReqFastBufMaxCap {
				// Restore unread prefix so caller can fall back to streaming bindJSON.
				restored := append([]byte(nil), buf...)
				c.Request.Body = io.NopCloser(io.MultiReader(bytes.NewReader(restored), c.Request.Body))
				releaseConversationReqBuf(bp)
				return nil, nil, true, nil
			}
			nextCap := cap(buf) * 2
			if nextCap < conversationReqFastBufInitCap {
				nextCap = conversationReqFastBufInitCap
			}
			if nextCap > conversationReqFastBufMaxCap {
				nextCap = conversationReqFastBufMaxCap
			}
			grown := make([]byte, len(buf), nextCap)
			copy(grown, buf)
			buf = grown
		}
		n, readErr := c.Request.Body.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if readErr == io.EOF {
			*bp = buf
			return bp, buf, false, nil
		}
		if readErr != nil {
			*bp = buf
			releaseConversationReqBuf(bp)
			return nil, nil, false, readErr
		}
	}
}

func releaseConversationReqBuf(bp *[]byte) {
	if bp == nil {
		return
	}
	if cap(*bp) > conversationReqFastBufMaxCap {
		return
	}
	*bp = (*bp)[:0]
	conversationReqBufPool.Put(bp)
}

// bindConversationListRequest parses /conversation/list request bodies without
// json.NewDecoder or reflection overhead on standard ASCII payloads, falling
// back to encoding/json on escapes, unknown keys, nulls, or bodies > 64 KiB.
func bindConversationListRequest(c *gin.Context, req *conversationListRequest) bool {
	bp, body, overflow, err := readConversationReqBody(c)
	if err != nil {
		writeJSONError(c, "数据格式有误！")
		return false
	}
	if overflow {
		return bindJSON(c, req)
	}
	defer releaseConversationReqBuf(bp)
	if len(body) == 0 {
		writeJSONError(c, "数据格式有误！")
		return false
	}
	if parseConversationListJSONFast(body, req) {
		return true
	}
	*req = conversationListRequest{}
	if err := json.Unmarshal(body, req); err != nil {
		writeJSONError(c, "数据格式有误！")
		return false
	}
	return true
}

// bindConversationSyncLegacyRequest parses /conversation/sync request bodies
// with the same ASCII fast path and exact encoding/json fallback.
func bindConversationSyncLegacyRequest(c *gin.Context, req *conversationSyncLegacyRequest) bool {
	bp, body, overflow, err := readConversationReqBody(c)
	if err != nil {
		writeJSONError(c, "数据格式有误！")
		return false
	}
	if overflow {
		return bindJSON(c, req)
	}
	defer releaseConversationReqBuf(bp)
	if len(body) == 0 {
		writeJSONError(c, "数据格式有误！")
		return false
	}
	if parseConversationSyncLegacyJSONFast(body, req) {
		return true
	}
	*req = conversationSyncLegacyRequest{}
	if err := json.Unmarshal(body, req); err != nil {
		writeJSONError(c, "数据格式有误！")
		return false
	}
	return true
}

func skipJSONSpaces(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\n', '\r':
			i++
		default:
			return i
		}
	}
	return i
}

// parsePlainJSONString scans a JSON string containing no escape sequences or
// control bytes. Any escape or invalid token returns ok=false for stdlib fallback.
func parsePlainJSONString(b []byte, i int) (raw []byte, next int, ok bool) {
	if i >= len(b) || b[i] != '"' {
		return nil, i, false
	}
	i++
	start := i
	for i < len(b) {
		c := b[i]
		if c == '"' {
			return b[start:i], i + 1, true
		}
		if c == '\\' || c < 0x20 || c >= 0x80 {
			return nil, i, false
		}
		i++
	}
	return nil, i, false
}

func parseJSONInt64Fast(b []byte, i int) (val int64, next int, ok bool) {
	if i >= len(b) {
		return 0, i, false
	}
	neg := false
	if b[i] == '-' {
		neg = true
		i++
		if i >= len(b) {
			return 0, i, false
		}
	}
	c := b[i]
	if c < '0' || c > '9' {
		return 0, i, false
	}
	if c == '0' {
		i++
		if i < len(b) {
			nc := b[i]
			if (nc >= '0' && nc <= '9') || nc == '.' || nc == 'e' || nc == 'E' {
				return 0, i, false
			}
		}
		return 0, i, true
	}
	var u uint64
	for i < len(b) {
		c = b[i]
		if c < '0' || c > '9' {
			break
		}
		d := uint64(c - '0')
		if u > (math.MaxUint64-d)/10 {
			return 0, i, false
		}
		u = u*10 + d
		i++
	}
	if i < len(b) && (b[i] == '.' || b[i] == 'e' || b[i] == 'E') {
		return 0, i, false
	}
	if neg {
		if u > uint64(math.MaxInt64)+1 {
			return 0, i, false
		}
		if u == uint64(math.MaxInt64)+1 {
			return math.MinInt64, i, true
		}
		return -int64(u), i, true
	}
	if u > math.MaxInt64 {
		return 0, i, false
	}
	return int64(u), i, true
}

func parseConversationListJSONFast(b []byte, req *conversationListRequest) bool {
	i := skipJSONSpaces(b, 0)
	if i >= len(b) || b[i] != '{' {
		return false
	}
	i = skipJSONSpaces(b, i+1)
	if i < len(b) && b[i] == '}' {
		return skipJSONSpaces(b, i+1) == len(b)
	}
	for {
		key, next, ok := parsePlainJSONString(b, i)
		if !ok {
			return false
		}
		i = skipJSONSpaces(b, next)
		if i >= len(b) || b[i] != ':' {
			return false
		}
		i = skipJSONSpaces(b, i+1)
		switch string(key) {
		case "uid":
			raw, n, ok := parsePlainJSONString(b, i)
			if !ok {
				return false
			}
			req.UID = string(raw)
			i = n
		case "cursor":
			raw, n, ok := parsePlainJSONString(b, i)
			if !ok {
				return false
			}
			if len(raw) > 0 {
				req.Cursor = string(raw)
			} else {
				req.Cursor = ""
			}
			i = n
		case "limit":
			v, n, ok := parseJSONInt64Fast(b, i)
			if !ok || v < math.MinInt || v > math.MaxInt {
				return false
			}
			req.Limit = int(v)
			i = n
		case "completed_coverage":
			v, n, ok := parseJSONInt64Fast(b, i)
			if !ok {
				return false
			}
			req.CompletedCoverage = v
			i = n
		default:
			return false
		}
		i = skipJSONSpaces(b, i)
		if i >= len(b) {
			return false
		}
		if b[i] == '}' {
			return skipJSONSpaces(b, i+1) == len(b)
		}
		if b[i] != ',' {
			return false
		}
		i = skipJSONSpaces(b, i+1)
	}
}

func parseConversationSyncLegacyJSONFast(b []byte, req *conversationSyncLegacyRequest) bool {
	i := skipJSONSpaces(b, 0)
	if i >= len(b) || b[i] != '{' {
		return false
	}
	i = skipJSONSpaces(b, i+1)
	if i < len(b) && b[i] == '}' {
		return skipJSONSpaces(b, i+1) == len(b)
	}
	for {
		key, next, ok := parsePlainJSONString(b, i)
		if !ok {
			return false
		}
		i = skipJSONSpaces(b, next)
		if i >= len(b) || b[i] != ':' {
			return false
		}
		i = skipJSONSpaces(b, i+1)
		switch string(key) {
		case "uid":
			raw, n, ok := parsePlainJSONString(b, i)
			if !ok {
				return false
			}
			req.UID = string(raw)
			i = n
		case "version":
			v, n, ok := parseJSONInt64Fast(b, i)
			if !ok {
				return false
			}
			req.Version = v
			i = n
		case "last_msg_seqs":
			raw, n, ok := parsePlainJSONString(b, i)
			if !ok {
				return false
			}
			if len(raw) > 0 {
				req.LastMessageSeqs = string(raw)
			} else {
				req.LastMessageSeqs = ""
			}
			i = n
		case "msg_count":
			v, n, ok := parseJSONInt64Fast(b, i)
			if !ok || v < math.MinInt || v > math.MaxInt {
				return false
			}
			req.MessageCount = int(v)
			i = n
		case "only_unread":
			v, n, ok := parseJSONInt64Fast(b, i)
			if !ok || v < 0 || v > math.MaxUint8 {
				return false
			}
			req.OnlyUnread = uint8(v)
			i = n
		case "page":
			v, n, ok := parseJSONInt64Fast(b, i)
			if !ok || v < math.MinInt || v > math.MaxInt {
				return false
			}
			req.Page = int(v)
			i = n
		case "page_size":
			v, n, ok := parseJSONInt64Fast(b, i)
			if !ok || v < math.MinInt || v > math.MaxInt {
				return false
			}
			req.PageSize = int(v)
			i = n
		default:
			return false
		}
		i = skipJSONSpaces(b, i)
		if i >= len(b) {
			return false
		}
		if b[i] == '}' {
			return skipJSONSpaces(b, i+1) == len(b)
		}
		if b[i] != ',' {
			return false
		}
		i = skipJSONSpaces(b, i+1)
	}
}
