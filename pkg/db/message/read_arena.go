package message

import (
	"bytes"
	"context"
	"strings"
	"sync"

	channel "github.com/WuKongIM/WuKongIM/pkg/db/message/channelcompat"
	"github.com/WuKongIM/WuKongIM/pkg/readpool"
)

const (
	// messageReadByteSlabInitSize starts small so short scans (1-10 small rows)
	// never over-allocate while growing geometrically up to 4 KiB on wide pages.
	messageReadByteSlabInitSize = 256
	// messageReadByteSlabSize caps each shared heap payload slab when unleased.
	messageReadByteSlabSize = 4096

	// messageReadStringChunkSize caps each safe pure-Go string chunk.
	messageReadStringChunkSize    = 4096
	messageReadStringChunkMaxItem = 1024

	persistedBatchResolvedPoolMaxCap = 256
)

// readByteArena amortizes owned byte-slice copies across a scan or batch,
// delegating to a request-scoped readpool.Lease when attached to ctx and
// falling back to bounded 4 KiB heap slabs otherwise. Every returned slice
// uses a 3-index full-slice expression so append never mutates adjacent rows.
type readByteArena struct {
	readpool.Arena
}

func newReadByteArena(ctx context.Context, initCap int) readByteArena {
	return readByteArena{
		Arena: readpool.NewArena(readpool.FromContext(ctx), initCap),
	}
}

func (a *readByteArena) copyBytes(src []byte) []byte {
	return a.CopyBytes(src)
}

// senderCache is a stack-allocated 8-slot ring of recent FromUID values that
// avoids per-message string allocations in 1-on-1 chats and active small groups.
type senderCache struct {
	slots [8]string
	next  int
}

func (c *senderCache) match(raw []byte) (string, bool) {
	for i := range c.slots {
		s := c.slots[i]
		if len(s) == len(raw) && string(raw) == s {
			return s, true
		}
	}
	return "", false
}

func (c *senderCache) add(uid string) {
	if uid == "" {
		return
	}
	for i := range c.slots {
		if c.slots[i] == uid {
			return
		}
	}
	c.slots[c.next&7] = uid
	c.next++
}

const (
	stringChunkFieldClientMsgNo uint8 = 0
	stringChunkFieldFromUID     uint8 = 1
)

type stringChunkRef struct {
	idx   int
	field uint8
	off   int
	end   int
}

// stringChunkPool packs small immutable ClientMsgNo and FromUID strings into
// bounded 4 KiB pure-Go string chunks without unsafe, invoking
// assign(idx, field, s) on chunk flush so it remains safe even when
// destination slices grow via append.
type stringChunkPool struct {
	sb          strings.Builder
	refsBuf     [64]stringChunkRef
	refs        []stringChunkRef
	initCap     int
	lastFromBuf [128]byte
	lastFromLen int
	lastFromOff int
	lastFromEnd int
	hasLastFrom bool
}

func (p *stringChunkPool) ensureRefs() {
	if p.refs == nil {
		p.refs = p.refsBuf[:0]
	}
}

func (p *stringChunkPool) ensureBuilderSpace(need int, senders *senderCache, assign func(idx int, field uint8, s string)) {
	if p.sb.Len()+need > messageReadStringChunkSize && len(p.refs) > 0 {
		p.flush(senders, assign)
	}
	if p.sb.Len() == 0 {
		growCap := p.initCap
		if growCap < 256 {
			growCap = 256
		}
		if growCap > messageReadStringChunkSize {
			growCap = messageReadStringChunkSize
		}
		if growCap < need {
			growCap = need
		}
		p.sb.Grow(growCap)
	}
}

func (p *stringChunkPool) addClientMsgNo(idx int, raw []byte, senders *senderCache, assign func(idx int, field uint8, s string)) {
	if len(raw) == 0 {
		return
	}
	if len(raw) > messageReadStringChunkMaxItem {
		assign(idx, stringChunkFieldClientMsgNo, string(raw))
		return
	}
	p.ensureBuilderSpace(len(raw), senders, assign)
	p.ensureRefs()
	off := p.sb.Len()
	p.sb.Write(raw)
	p.refs = append(p.refs, stringChunkRef{idx: idx, field: stringChunkFieldClientMsgNo, off: off, end: p.sb.Len()})
}

func (p *stringChunkPool) addFromUID(idx int, raw []byte, senders *senderCache, assign func(idx int, field uint8, s string)) {
	if len(raw) == 0 {
		return
	}
	if senders != nil {
		if matched, ok := senders.match(raw); ok {
			assign(idx, stringChunkFieldFromUID, matched)
			return
		}
	}
	if p.hasLastFrom && len(raw) == p.lastFromLen && bytes.Equal(raw, p.lastFromBuf[:p.lastFromLen]) {
		p.ensureRefs()
		p.refs = append(p.refs, stringChunkRef{idx: idx, field: stringChunkFieldFromUID, off: p.lastFromOff, end: p.lastFromEnd})
		return
	}
	if len(raw) > messageReadStringChunkMaxItem {
		s := string(raw)
		if senders != nil {
			senders.add(s)
		}
		assign(idx, stringChunkFieldFromUID, s)
		return
	}
	p.ensureBuilderSpace(len(raw), senders, assign)
	p.ensureRefs()
	off := p.sb.Len()
	p.sb.Write(raw)
	end := p.sb.Len()
	p.refs = append(p.refs, stringChunkRef{idx: idx, field: stringChunkFieldFromUID, off: off, end: end})
	if len(raw) <= len(p.lastFromBuf) {
		p.lastFromLen = copy(p.lastFromBuf[:], raw)
		p.lastFromOff = off
		p.lastFromEnd = end
		p.hasLastFrom = true
	} else {
		p.hasLastFrom = false
	}
}

func (p *stringChunkPool) flush(senders *senderCache, assign func(idx int, field uint8, s string)) {
	if len(p.refs) == 0 {
		return
	}
	pool := p.sb.String()
	for _, ref := range p.refs {
		s := pool[ref.off:ref.end]
		assign(ref.idx, ref.field, s)
		if ref.field == stringChunkFieldFromUID && senders != nil {
			senders.add(s)
		}
	}
	p.refs = p.refs[:0]
	p.sb.Reset()
	p.hasLastFrom = false
	p.lastFromLen = 0
}

var channelMessageSlabPool = readpool.NewSlicePool[channel.Message](2048)

var persistedBatchResolvedPool = sync.Pool{
	New: func() any {
		s := make([]persistedBatchResolved, 0, 128)
		return &s
	},
}

func borrowPersistedBatchResolved(n int) (*[]persistedBatchResolved, []persistedBatchResolved) {
	bp := persistedBatchResolvedPool.Get().(*[]persistedBatchResolved)
	buf := *bp
	if cap(buf) < n {
		buf = make([]persistedBatchResolved, n)
	} else {
		buf = buf[:n]
	}
	*bp = buf
	return bp, buf
}

func releasePersistedBatchResolved(bp *[]persistedBatchResolved) {
	if bp == nil {
		return
	}
	buf := *bp
	if cap(buf) > persistedBatchResolvedPoolMaxCap {
		return
	}
	clear(buf)
	*bp = buf[:0]
	persistedBatchResolvedPool.Put(bp)
}
