package message

import (
	"context"
	"strings"
	"sync"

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
