package channels

import (
	"bytes"
	"strings"
	"sync"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

const (
	rpcDecodeByteSlabInitSize = 512

	rpcDecodeStringChunkSize    = 4096
	rpcDecodeStringChunkMaxItem = 1024

	rpcDecodeMsgSlabSize         = 32
	rpcStringRefPoolMaxCap       = 2048
	rpcDecodeRecentSenderSlots   = 4
	rpcDecodePersistentSenderCap = 8
)

var (
	chMessageSlicePool            = readpool.NewSlicePool[ch.Message](2048)
	chIDSlicePool                 = readpool.NewSlicePool[ch.ChannelID](256)
	metaChannelKeySlicePool       = readpool.NewSlicePool[metadb.ChannelKey](256)
	channelMetaResultSlicePool    = readpool.NewSlicePool[ChannelMetaResult](256)
	convHeadRequestSlicePool      = readpool.NewSlicePool[ConversationHeadRequest](256)
	convHeadResultSlicePool       = readpool.NewSlicePool[ConversationHeadResult](256)
	committedReadRequestSlicePool = readpool.NewSlicePool[CommittedReadRequest](256)
	committedReadResultSlicePool  = readpool.NewSlicePool[CommittedReadResult](256)
	channelIntIndexSlicePool      = readpool.NewSlicePool[int](256)
	rpcStringRefSlicePool         = sync.Pool{
		New: func() any {
			s := make([]rpcStringRef, 0, 256)
			return &s
		},
	}
)

type rpcStringRef struct {
	dst      *string
	off      int
	end      int
	isSender bool
}

type rpcRecentSender struct {
	raw []byte
	off int
	end int
}

// rpcDecodeArena amortizes per-message byte, string, sender, and slice
// allocations across a single decoded RPC response using bounded pure-Go slabs
// and 3-index full-slice expressions so caller mutations and appends stay
// completely isolated. Callers MUST invoke defer arena.release().
type rpcDecodeArena struct {
	lease *readpool.Lease
	bytes readpool.Arena

	msgSlab        []ch.Message
	msgPos         int
	nextMsgSlabCap int

	senders       [rpcDecodePersistentSenderCap]string
	senderNext    int
	recentSenders [rpcDecodeRecentSenderSlots]rpcRecentSender
	recentCount   int

	sb           strings.Builder
	strChunkGrow int
	strRefsBp    *[]rpcStringRef
	strRefs      []rpcStringRef
	lastKey      []byte
	lastKeySt    int
	lastKeyEd    int
	hasLastK     bool
}

func (a *rpcDecodeArena) init(lease *readpool.Lease, itemCount int) {
	a.lease = lease
	a.bytes = readpool.NewArena(lease, rpcDecodeByteSlabInitSize)
	if lease != nil && itemCount > 0 {
		want := itemCount * 4
		if want < 64 {
			want = 64
		}
		if want > 1024 {
			want = 1024
		}
		a.nextMsgSlabCap = want
	}
	if itemCount >= 32 {
		a.strChunkGrow = rpcDecodeStringChunkSize
	} else if itemCount > 0 {
		a.strChunkGrow = min(max(itemCount*48, 256), rpcDecodeStringChunkSize)
	}
}

func (a *rpcDecodeArena) initBytes(lease *readpool.Lease) {
	a.init(lease, 0)
}

func (a *rpcDecodeArena) ensureStrRefs() {
	if a.strRefs != nil {
		return
	}
	bp := rpcStringRefSlicePool.Get().(*[]rpcStringRef)
	a.strRefsBp = bp
	a.strRefs = (*bp)[:0]
}

func (a *rpcDecodeArena) ensureChunkGrow() {
	if a.sb.Len() != 0 {
		return
	}
	grow := a.strChunkGrow
	if grow < 256 {
		grow = 1024
	}
	if grow > rpcDecodeStringChunkSize {
		grow = rpcDecodeStringChunkSize
	}
	a.sb.Grow(grow)
}

func (a *rpcDecodeArena) assignDedupString(dst *string, raw []byte) {
	if len(raw) == 0 {
		*dst = ""
		return
	}
	if a.hasLastK && len(raw) == len(a.lastKey) && bytes.Equal(raw, a.lastKey) {
		a.ensureStrRefs()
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
	a.ensureChunkGrow()
	a.ensureStrRefs()
	off := a.sb.Len()
	a.sb.Write(raw)
	end := a.sb.Len()
	a.strRefs = append(a.strRefs, rpcStringRef{dst: dst, off: off, end: end})
	a.lastKey = raw
	a.lastKeySt = off
	a.lastKeyEd = end
	a.hasLastK = true
}

func (a *rpcDecodeArena) assignSender(dst *string, raw []byte) {
	if len(raw) == 0 {
		*dst = ""
		return
	}
	for i := range a.senders {
		s := a.senders[i]
		if len(s) == len(raw) && string(raw) == s {
			*dst = s
			return
		}
	}
	for i := range a.recentCount {
		rs := a.recentSenders[i]
		if len(rs.raw) == len(raw) && bytes.Equal(raw, rs.raw) {
			a.ensureStrRefs()
			a.strRefs = append(a.strRefs, rpcStringRef{dst: dst, off: rs.off, end: rs.end})
			return
		}
	}
	if len(raw) > rpcDecodeStringChunkMaxItem {
		s := string(raw)
		a.addPersistentSender(s)
		*dst = s
		return
	}
	if a.sb.Len()+len(raw) > rpcDecodeStringChunkSize && len(a.strRefs) > 0 {
		a.flushStrings()
	}
	a.ensureChunkGrow()
	a.ensureStrRefs()
	off := a.sb.Len()
	a.sb.Write(raw)
	end := a.sb.Len()
	a.strRefs = append(a.strRefs, rpcStringRef{dst: dst, off: off, end: end, isSender: true})
	if a.recentCount < len(a.recentSenders) {
		a.recentSenders[a.recentCount] = rpcRecentSender{raw: raw, off: off, end: end}
		a.recentCount++
	} else {
		a.recentSenders[a.senderNext%len(a.recentSenders)] = rpcRecentSender{raw: raw, off: off, end: end}
		a.senderNext++
	}
}

func (a *rpcDecodeArena) addPersistentSender(s string) {
	if s == "" {
		return
	}
	for i := range a.senders {
		if a.senders[i] == s {
			return
		}
	}
	a.senders[a.senderNext&(rpcDecodePersistentSenderCap-1)] = s
	a.senderNext++
}

func (a *rpcDecodeArena) allocMessages(count int) []ch.Message {
	if count == 0 {
		return []ch.Message{}
	}
	if a.lease != nil {
		if len(a.msgSlab)-a.msgPos < count {
			want := a.nextMsgSlabCap
			if want < count {
				want = count
			}
			if want < rpcDecodeMsgSlabSize {
				want = rpcDecodeMsgSlabSize
			}
			if want > 2048 {
				return make([]ch.Message, count)
			}
			a.msgSlab = chMessageSlicePool.MakeLen(a.lease, want)
			a.msgPos = 0
			a.nextMsgSlabCap = min(want*2, 2048)
		}
		start := a.msgPos
		end := start + count
		a.msgPos = end
		return a.msgSlab[start:end:end]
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
	return a.bytes.CopyBytes(src)
}

func (a *rpcDecodeArena) prepareStrings(strCount, estBytes int) {
	if strCount > 0 {
		a.ensureStrRefs()
	}
	if estBytes > 0 {
		if estBytes > rpcDecodeStringChunkSize {
			estBytes = rpcDecodeStringChunkSize
		}
		a.strChunkGrow = estBytes
		if a.sb.Len() == 0 {
			a.sb.Grow(estBytes)
		}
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
	a.ensureChunkGrow()
	a.ensureStrRefs()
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
		s := pool[ref.off:ref.end]
		*ref.dst = s
		if ref.isSender {
			a.addPersistentSender(s)
		}
	}
	a.strRefs = a.strRefs[:0]
	a.sb.Reset()
	a.hasLastK = false
	a.lastKey = nil
	a.recentCount = 0
	// After the first chunk fills, grow subsequent chunks directly to 4 KiB
	// to eliminate 1024 -> 2048 -> 4096 intermediate builder reallocations.
	a.strChunkGrow = rpcDecodeStringChunkSize
}

func (a *rpcDecodeArena) release() {
	if a.strRefsBp != nil {
		buf := a.strRefs
		clear(buf[:cap(buf)])
		if cap(buf) <= rpcStringRefPoolMaxCap {
			*a.strRefsBp = buf[:0]
			rpcStringRefSlicePool.Put(a.strRefsBp)
		}
		a.strRefsBp = nil
		a.strRefs = nil
	}
}
