package readpool

import (
	"context"
	"sync"
)

const (
	// MinPooledChunkSize is the smallest pooled read-payload slab class (4 KiB).
	MinPooledChunkSize = 4 << 10
	// MaxPooledChunkSize is the largest pooled read-payload slab class (256 KiB).
	// Single items larger than this limit allocate directly on the heap so
	// pools never retain multi-megabyte outliers.
	MaxPooledChunkSize = 256 << 10

	unleasedSlabInitSize = 256
	unleasedSlabMaxSize  = 4096
	unleasedSlabMaxItem  = 1024

	leaseInlineSlabs  = 4
	leaseInlineExtras = 8
	maxExtraOverflow  = 256
)

var chunkClassSizes = [...]int{
	4 << 10,
	16 << 10,
	64 << 10,
	256 << 10,
}

var chunkClassPools [len(chunkClassSizes)]sync.Pool

func init() {
	for i, sz := range chunkClassSizes {
		size := sz
		chunkClassPools[i].New = func() any {
			buf := make([]byte, size)
			return &buf
		}
	}
}

func chunkClassIndex(minCap int) int {
	for i, sz := range chunkClassSizes {
		if minCap <= sz {
			return i
		}
	}
	return -1
}

type leaseContextKey struct{}

type pooledSlab struct {
	classIdx uint8
	bp       *[]byte
}

type sliceReleaser interface {
	releaseAny(any)
}

type pooledExtra struct {
	releaser sliceReleaser
	item     any
}

var extraOverflowPool = sync.Pool{
	New: func() any {
		s := make([]pooledExtra, 0, 64)
		return &s
	},
}

// Lease owns a bounded set of pooled read-payload byte slabs and request-scoped
// result slices scoped to one synchronous request (such as an HTTP read
// response or an inter-node RPC read reply). Callers must invoke Release only
// after all synchronous serialization and worker goroutines using borrowed
// slices have completed.
//
// Lease instances are never recycled themselves, so released stays permanently
// true after Release; any late BorrowChunk or SlicePool borrow falls back
// cleanly to plain heap allocation without racing recycled slabs.
type Lease struct {
	mu              sync.Mutex
	released        bool
	inlineCount     int
	inlineSlabs     [leaseInlineSlabs]pooledSlab
	overflow        []pooledSlab
	extraCount      int
	inlineExtras    [leaseInlineExtras]pooledExtra
	extraOverflowBp *[]pooledExtra
	extraOverflow   []pooledExtra
}

type leaseContext struct {
	context.Context
	lease Lease
}

func (c *leaseContext) Value(key any) any {
	if key == (leaseContextKey{}) {
		return &c.lease
	}
	return c.Context.Value(key)
}

// WithContext creates a fresh request-scoped Lease and attaches it to a
// derived context in a single allocation. Callers must always pair WithContext
// with defer lease.Release().
func WithContext(ctx context.Context) (*Lease, context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	lc := &leaseContext{Context: ctx}
	return &lc.lease, lc
}

// FromContext returns the active request-scoped Lease attached to ctx, or nil.
func FromContext(ctx context.Context) *Lease {
	if ctx == nil {
		return nil
	}
	if lc, ok := ctx.(*leaseContext); ok {
		return &lc.lease
	}
	lease, _ := ctx.Value(leaseContextKey{}).(*Lease)
	return lease
}

// BorrowChunk acquires a pooled byte slab of at least minCap bytes (up to
// MaxPooledChunkSize) owned by this Lease until Release. Returns nil when the
// lease is nil, already released, or minCap is out of range.
func (l *Lease) BorrowChunk(minCap int) []byte {
	if l == nil || minCap <= 0 || minCap > MaxPooledChunkSize {
		return nil
	}
	classIdx := chunkClassIndex(minCap)
	if classIdx < 0 {
		return nil
	}
	bp := chunkClassPools[classIdx].Get().(*[]byte)
	buf := *bp
	if len(buf) != chunkClassSizes[classIdx] {
		buf = make([]byte, chunkClassSizes[classIdx])
		*bp = buf
	}
	l.mu.Lock()
	if l.released {
		l.mu.Unlock()
		chunkClassPools[classIdx].Put(bp)
		return nil
	}
	entry := pooledSlab{classIdx: uint8(classIdx), bp: bp}
	if l.inlineCount < len(l.inlineSlabs) {
		l.inlineSlabs[l.inlineCount] = entry
		l.inlineCount++
	} else {
		l.overflow = append(l.overflow, entry)
	}
	l.mu.Unlock()
	return buf
}

// registerExtra attaches one pooled typed slice to this Lease until Release.
// Returns false if the lease is nil or already released.
func (l *Lease) registerExtra(releaser sliceReleaser, item any) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	if l.released {
		l.mu.Unlock()
		return false
	}
	entry := pooledExtra{releaser: releaser, item: item}
	if l.extraCount < len(l.inlineExtras) {
		l.inlineExtras[l.extraCount] = entry
		l.extraCount++
	} else {
		if l.extraOverflowBp == nil {
			bp := extraOverflowPool.Get().(*[]pooledExtra)
			l.extraOverflowBp = bp
			l.extraOverflow = (*bp)[:0]
		}
		l.extraOverflow = append(l.extraOverflow, entry)
	}
	l.mu.Unlock()
	return true
}

// Release returns all slabs and typed slices borrowed under this Lease to their
// size-class pools. Release is safe to call multiple times and safe to race
// with concurrent borrows.
func (l *Lease) Release() {
	if l == nil {
		return
	}
	l.mu.Lock()
	if l.released {
		l.mu.Unlock()
		return
	}
	l.released = true
	inlineCount := l.inlineCount
	inline := l.inlineSlabs
	overflow := l.overflow
	extraCount := l.extraCount
	inlineExtras := l.inlineExtras
	extraOverflowBp := l.extraOverflowBp
	extraOverflow := l.extraOverflow
	l.inlineCount = 0
	l.inlineSlabs = [leaseInlineSlabs]pooledSlab{}
	l.overflow = nil
	l.extraCount = 0
	l.inlineExtras = [leaseInlineExtras]pooledExtra{}
	l.extraOverflowBp = nil
	l.extraOverflow = nil
	l.mu.Unlock()

	for i := range inlineCount {
		entry := inline[i]
		chunkClassPools[entry.classIdx].Put(entry.bp)
	}
	for _, entry := range overflow {
		chunkClassPools[entry.classIdx].Put(entry.bp)
	}
	for i := range extraCount {
		entry := inlineExtras[i]
		entry.releaser.releaseAny(entry.item)
	}
	for _, entry := range extraOverflow {
		entry.releaser.releaseAny(entry.item)
	}
	if extraOverflowBp != nil {
		clear(extraOverflow)
		if cap(extraOverflow) <= maxExtraOverflow {
			*extraOverflowBp = extraOverflow[:0]
			extraOverflowPool.Put(extraOverflowBp)
		}
	}
}

// Arena is a single-goroutine bump allocator for read-only byte payloads.
// When constructed with a non-nil Lease, slabs up to MaxPooledChunkSize are
// borrowed from the request lease; without a Lease, it uses bounded local heap
// slabs with identical 3-index full-slice capacity isolation.
type Arena struct {
	lease   *Lease
	buf     []byte
	pos     int
	nextCap int
}

// NewArena constructs an Arena backed by lease (which may be nil) with an
// optional initial slab capacity hint.
func NewArena(lease *Lease, initCap int) Arena {
	return Arena{
		lease:   lease,
		nextCap: initCap,
	}
}

// CopyBytes copies src into an isolated slice (cap == len) and returns it.
// Empty inputs return nil.
func (a *Arena) CopyBytes(src []byte) []byte {
	if len(src) == 0 {
		return nil
	}
	if a.lease != nil {
		return a.copyPooled(src)
	}
	return a.copyHeap(src)
}

func (a *Arena) copyPooled(src []byte) []byte {
	if len(src) > MaxPooledChunkSize {
		out := make([]byte, len(src))
		copy(out, src)
		return out
	}
	if len(a.buf)-a.pos < len(src) {
		wantCap := a.nextCap
		if wantCap < MinPooledChunkSize {
			wantCap = MinPooledChunkSize
		}
		if wantCap < len(src) {
			wantCap = len(src)
		}
		if wantCap > MaxPooledChunkSize {
			wantCap = MaxPooledChunkSize
		}
		chunk := a.lease.BorrowChunk(wantCap)
		if chunk == nil {
			// Lease was released; detach cleanly to heap without touching any pool.
			a.lease = nil
			a.buf = nil
			a.pos = 0
			return a.copyHeap(src)
		}
		a.buf = chunk
		a.pos = 0
		a.nextCap = min(len(chunk)*4, MaxPooledChunkSize)
	}
	start := a.pos
	end := start + len(src)
	copy(a.buf[start:end], src)
	a.pos = end
	return a.buf[start:end:end]
}

func (a *Arena) copyHeap(src []byte) []byte {
	if len(src) > unleasedSlabMaxItem {
		out := make([]byte, len(src))
		copy(out, src)
		return out
	}
	if len(a.buf)-a.pos < len(src) {
		capSize := a.nextCap
		if capSize < unleasedSlabInitSize {
			capSize = unleasedSlabInitSize
		}
		if capSize < len(src) {
			capSize = len(src)
		}
		if capSize > unleasedSlabMaxSize {
			capSize = unleasedSlabMaxSize
		}
		a.buf = make([]byte, capSize)
		a.pos = 0
		a.nextCap = min(capSize*2, unleasedSlabMaxSize)
	}
	start := a.pos
	end := start + len(src)
	copy(a.buf[start:end], src)
	a.pos = end
	return a.buf[start:end:end]
}
