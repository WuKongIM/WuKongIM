package channels

import (
	"strings"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

const (
	rpcDecodeByteSlabInitSize = 512
	rpcDecodeByteSlabSize     = 4096
	rpcDecodeByteSlabMaxItem  = 1024

	rpcDecodeStringChunkSize    = 4096
	rpcDecodeStringChunkMaxItem = 1024

	rpcDecodeMsgSlabSize = 32
)

type rpcStringRef struct {
	dst *string
	off int
	end int
}

// rpcDecodeArena amortizes per-message byte, string, sender, and slice
// allocations across a single decoded RPC response using bounded pure-Go slabs
// and 3-index full-slice expressions so caller mutations and appends stay
// completely isolated.
type rpcDecodeArena struct {
	byteBuf     []byte
	bytePos     int
	byteNextCap int

	msgSlab []ch.Message
	msgPos  int

	senders    [4]string
	senderNext int

	sb        strings.Builder
	strRefs   []rpcStringRef
	lastKey   []byte
	lastKeySt int
	lastKeyEd int
	hasLastK  bool
}

func (a *rpcDecodeArena) assignDedupString(dst *string, raw []byte) {
	if len(raw) == 0 {
		*dst = ""
		return
	}
	if a.hasLastK && len(raw) == len(a.lastKey) && string(raw) == string(a.lastKey) {
		a.strRefs = append(a.strRefs, rpcStringRef{dst: dst, off: a.lastKeySt, end: a.lastKeyEd})
		return
	}
	if len(raw) > rpcDecodeStringChunkMaxItem {
		*dst = string(raw)
		a.hasLastK = false
		return
	}
	if a.sb.Len()+len(raw) > rpcDecodeStringChunkSize && len(a.strRefs) > 0 {
		a.flushStrings()
	}
	if a.sb.Len() == 0 {
		a.sb.Grow(1024)
	}
	if a.strRefs == nil {
		a.strRefs = make([]rpcStringRef, 0, 32)
	}
	off := a.sb.Len()
	a.sb.Write(raw)
	end := a.sb.Len()
	a.strRefs = append(a.strRefs, rpcStringRef{dst: dst, off: off, end: end})
	a.lastKey = raw
	a.lastKeySt = off
	a.lastKeyEd = end
	a.hasLastK = true
}

func (a *rpcDecodeArena) allocMessages(count int) []ch.Message {
	if count == 0 {
		return []ch.Message{}
	}
	if count > rpcDecodeMsgSlabSize {
		return make([]ch.Message, count)
	}
	if len(a.msgSlab)-a.msgPos < count {
		a.msgSlab = make([]ch.Message, rpcDecodeMsgSlabSize)
		a.msgPos = 0
	}
	start := a.msgPos
	end := start + count
	a.msgPos = end
	return a.msgSlab[start:end:end]
}

func (a *rpcDecodeArena) copyBytes(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	if len(src) > rpcDecodeByteSlabMaxItem {
		out := make([]byte, len(src))
		copy(out, src)
		return out
	}
	if len(a.byteBuf)-a.bytePos < len(src) {
		capSize := a.byteNextCap
		if capSize < rpcDecodeByteSlabInitSize {
			capSize = rpcDecodeByteSlabInitSize
		}
		if capSize < len(src) {
			capSize = len(src)
		}
		if capSize > rpcDecodeByteSlabSize {
			capSize = rpcDecodeByteSlabSize
		}
		a.byteBuf = make([]byte, capSize)
		a.bytePos = 0
		a.byteNextCap = min(capSize*2, rpcDecodeByteSlabSize)
	}
	start := a.bytePos
	end := start + len(src)
	copy(a.byteBuf[start:end], src)
	a.bytePos = end
	return a.byteBuf[start:end:end]
}

func (a *rpcDecodeArena) matchSender(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	for i := range a.senders {
		s := a.senders[i]
		if len(s) == len(raw) && string(raw) == s {
			return s
		}
	}
	s := string(raw)
	a.senders[a.senderNext&3] = s
	a.senderNext++
	return s
}

func (a *rpcDecodeArena) prepareStrings(strCount, estBytes int) {
	if strCount > 0 && a.strRefs == nil {
		if strCount > 256 {
			strCount = 256
		}
		a.strRefs = make([]rpcStringRef, 0, strCount)
	}
	if estBytes > 0 && a.sb.Len() == 0 {
		if estBytes > rpcDecodeStringChunkSize {
			estBytes = rpcDecodeStringChunkSize
		}
		a.sb.Grow(estBytes)
	}
}

func (a *rpcDecodeArena) assignString(dst *string, raw []byte) {
	if len(raw) == 0 {
		*dst = ""
		return
	}
	if len(raw) > rpcDecodeStringChunkMaxItem {
		*dst = string(raw)
		return
	}
	if a.sb.Len()+len(raw) > rpcDecodeStringChunkSize && len(a.strRefs) > 0 {
		a.flushStrings()
	}
	if a.sb.Len() == 0 {
		a.sb.Grow(1024)
	}
	if a.strRefs == nil {
		a.strRefs = make([]rpcStringRef, 0, 32)
	}
	off := a.sb.Len()
	a.sb.Write(raw)
	a.strRefs = append(a.strRefs, rpcStringRef{dst: dst, off: off, end: a.sb.Len()})
}

func (a *rpcDecodeArena) flushStrings() {
	if len(a.strRefs) == 0 {
		return
	}
	pool := a.sb.String()
	for _, ref := range a.strRefs {
		*ref.dst = pool[ref.off:ref.end]
	}
	a.strRefs = a.strRefs[:0]
	a.sb.Reset()
	a.hasLastK = false
	a.lastKey = nil
}
