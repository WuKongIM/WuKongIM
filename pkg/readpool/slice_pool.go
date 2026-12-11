package readpool

import "sync"

var sliceClassSizes = [...]int{
	16,
	64,
	256,
	1024,
	2048,
}

func sliceClassIndex(minCap int, maxCap int) int {
	if minCap <= 0 || minCap > maxCap {
		return -1
	}
	for i, sz := range sliceClassSizes {
		if sz > maxCap {
			return -1
		}
		if minCap <= sz {
			return i
		}
	}
	return -1
}

func sliceClassIndexExact(exactCap int, maxCap int) int {
	if exactCap <= 0 || exactCap > maxCap {
		return -1
	}
	for i, sz := range sliceClassSizes {
		if sz > maxCap {
			return -1
		}
		if exactCap == sz {
			return i
		}
	}
	return -1
}

// SlicePool manages tiered, request-scoped pooled slices of T bound to a
// readpool.Lease. Every returned backing array is completely cleared via
// clear(buf[:cap(buf)]) on Lease.Release before recycling, guaranteeing zero
// pointer retention or cross-request data leakage. Callers without an active
// Lease (or requests exceeding maxCap) transparently fall back to ordinary
// heap make([]T, ...).
type SlicePool[T any] struct {
	maxCap int
	pools  [len(sliceClassSizes)]sync.Pool
}

// NewSlicePool constructs a SlicePool[T] supporting tiered capacities up to
// maxCap (clamped to the largest built-in size class, 2048).
func NewSlicePool[T any](maxCap int) *SlicePool[T] {
	if maxCap <= 0 {
		maxCap = 256
	}
	if top := sliceClassSizes[len(sliceClassSizes)-1]; maxCap > top {
		maxCap = top
	}
	p := &SlicePool[T]{maxCap: maxCap}
	for i, sz := range sliceClassSizes {
		if sz > maxCap {
			break
		}
		size := sz
		p.pools[i].New = func() any {
			buf := make([]T, size)
			return &buf
		}
	}
	return p
}

// MakeLen returns a zero-initialized slice of exact length n and capacity n
// (using a 3-index full-slice expression so caller appends cannot alias any
// trailing pooled capacity). When lease is nil, released, or n > maxCap, it
// falls back cleanly to make([]T, n).
func (p *SlicePool[T]) MakeLen(lease *Lease, n int) []T {
	if n <= 0 {
		return []T{}
	}
	if lease == nil || p == nil || n > p.maxCap {
		return make([]T, n)
	}
	idx := sliceClassIndex(n, p.maxCap)
	if idx < 0 {
		return make([]T, n)
	}
	bp := p.pools[idx].Get().(*[]T)
	buf := *bp
	wantCap := sliceClassSizes[idx]
	if cap(buf) != wantCap {
		buf = make([]T, wantCap)
		*bp = buf
	} else {
		buf = buf[:wantCap]
		*bp = buf
	}
	if !lease.registerExtra(p, bp) {
		// Lease was already released; return untouched zeroed slab and allocate on heap.
		p.pools[idx].Put(bp)
		return make([]T, n)
	}
	return buf[:n:n]
}

// MakeCap returns an empty slice (len 0) with capacity at least capHint. When
// backed by lease, appending within the pooled class capacity incurs zero heap
// allocations; appending beyond capacity detaches cleanly to heap while the
// original pooled slab is still cleared and returned on Lease.Release.
func (p *SlicePool[T]) MakeCap(lease *Lease, capHint int) []T {
	if capHint <= 0 {
		return []T{}
	}
	if lease == nil || p == nil || capHint > p.maxCap {
		return make([]T, 0, capHint)
	}
	idx := sliceClassIndex(capHint, p.maxCap)
	if idx < 0 {
		return make([]T, 0, capHint)
	}
	bp := p.pools[idx].Get().(*[]T)
	buf := *bp
	wantCap := sliceClassSizes[idx]
	if cap(buf) != wantCap {
		buf = make([]T, wantCap)
		*bp = buf
	} else {
		buf = buf[:wantCap]
		*bp = buf
	}
	if !lease.registerExtra(p, bp) {
		p.pools[idx].Put(bp)
		return make([]T, 0, capHint)
	}
	return buf[:0:wantCap]
}

func (p *SlicePool[T]) releaseAny(item any) {
	bp, ok := item.(*[]T)
	if !ok || bp == nil {
		return
	}
	buf := *bp
	idx := sliceClassIndexExact(cap(buf), p.maxCap)
	if idx < 0 {
		return
	}
	full := buf[:cap(buf)]
	clear(full)
	*bp = full
	p.pools[idx].Put(bp)
}
