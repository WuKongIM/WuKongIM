package message

import (
	"strings"
	"sync"
)

const (
	// messageReadByteSlabInitSize starts small so short scans (1-10 small rows)
	// never over-allocate while growing geometrically up to 4 KiB on wide pages.
	messageReadByteSlabInitSize = 256
	// messageReadByteSlabSize caps each shared payload slab so retaining one
	// small message from a large page never pins more than 4 KiB of slack.
	messageReadByteSlabSize    = 4096
	messageReadByteSlabMaxItem = 1024

	// messageReadStringChunkSize caps each safe pure-Go string chunk.
	messageReadStringChunkSize    = 4096
	messageReadStringChunkMaxItem = 1024

	persistedBatchResolvedPoolMaxCap = 256
)

// readByteArena amortizes small owned byte-slice copies across a scan or batch
// using geometrically growing slabs capped at 4 KiB and 3-index full-slice
// expressions so append on any returned slice never mutates adjacent messages.
type readByteArena struct {
	buf     []byte
	pos     int
	nextCap int
}

func (a *readByteArena) copyBytes(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	if len(src) > messageReadByteSlabMaxItem {
		out := make([]byte, len(src))
		copy(out, src)
		return out
	}
	if len(a.buf)-a.pos < len(src) {
		capSize := a.nextCap
		if capSize < messageReadByteSlabInitSize {
			capSize = messageReadByteSlabInitSize
		}
		if capSize < len(src) {
			capSize = len(src)
		}
		if capSize > messageReadByteSlabSize {
			capSize = messageReadByteSlabSize
		}
		a.buf = make([]byte, capSize)
		a.pos = 0
		a.nextCap = min(capSize*2, messageReadByteSlabSize)
	}
	start := a.pos
	end := start + len(src)
	copy(a.buf[start:end], src)
	a.pos = end
	return a.buf[start:end:end]
}

// senderCache is a stack-allocated 4-slot ring of recent FromUID values that
// avoids per-message string allocations in 1-on-1 chats and active small groups.
type senderCache struct {
	slots [4]string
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
	c.slots[c.next&3] = uid
	c.next++
}

type stringChunkRef struct {
	idx int
	off int
	end int
}

// stringChunkPool packs small immutable strings into bounded 4 KiB pure-Go
// string chunks without unsafe, invoking assign(idx, s) on chunk flush so it
// remains safe even when destination slices grow via append.
type stringChunkPool struct {
	sb      strings.Builder
	refs    []stringChunkRef
	initCap int
}

func (p *stringChunkPool) add(idx int, raw []byte, assign func(idx int, s string)) {
	if len(raw) == 0 {
		return
	}
	if len(raw) > messageReadStringChunkMaxItem {
		assign(idx, string(raw))
		return
	}
	if p.sb.Len()+len(raw) > messageReadStringChunkSize && len(p.refs) > 0 {
		p.flush(assign)
	}
	if p.sb.Len() == 0 {
		growCap := p.initCap
		if growCap < 256 {
			growCap = 256
		}
		if growCap > messageReadStringChunkSize {
			growCap = messageReadStringChunkSize
		}
		p.sb.Grow(growCap)
	}
	if p.refs == nil {
		p.refs = make([]stringChunkRef, 0, 32)
	}
	off := p.sb.Len()
	p.sb.Write(raw)
	p.refs = append(p.refs, stringChunkRef{idx: idx, off: off, end: p.sb.Len()})
}

func (p *stringChunkPool) flush(assign func(idx int, s string)) {
	if len(p.refs) == 0 {
		return
	}
	pool := p.sb.String()
	for _, ref := range p.refs {
		assign(ref.idx, pool[ref.off:ref.end])
	}
	p.refs = p.refs[:0]
	p.sb.Reset()
}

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
