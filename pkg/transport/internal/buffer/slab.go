package buffer

import (
	"sort"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

// DefaultSlabPool provides shared payload buffers for common transport frame sizes.
var DefaultSlabPool = NewSlabPool([]int{512, 1024, 2048, 4096, 8192, 16384, 32768, 65536, 131072, 262144, 524288, 1048576})

type slabEntry struct {
	class *slabClass
	slab  []byte
	state core.PooledBufferState
}

func (e *slabEntry) ReleasePooledBuffer() {
	c := e.class
	c.freeMu.Lock()
	if len(c.free) < c.maxFree {
		c.free = append(c.free, e)
		c.freeMu.Unlock()
		return
	}
	c.freeMu.Unlock()
	c.pool.Put(e)
}

func newSlabEntry(class *slabClass) *slabEntry {
	entry := &slabEntry{
		class: class,
		slab:  make([]byte, class.size),
	}
	entry.state.Init(class.size, entry)
	return entry
}

type slabClass struct {
	size    int
	maxFree int
	freeMu  sync.Mutex
	free    []*slabEntry
	pool    sync.Pool
}

func slabClassMaxFree(size int) int {
	switch {
	case size <= 4096:
		return 32
	case size <= 16384:
		return 16
	case size <= 65536:
		return 8
	case size <= 262144:
		return 4
	default:
		return 2
	}
}

// SlabPool owns fixed-size payload buffer classes.
type SlabPool struct {
	classes []slabClass
}

// NewSlabPool creates a slab pool from positive unique sizes sorted ascending.
func NewSlabPool(sizes []int) *SlabPool {
	seen := make(map[int]struct{}, len(sizes))
	classes := make([]int, 0, len(sizes))
	for _, size := range sizes {
		if size <= 0 {
			continue
		}
		if _, ok := seen[size]; ok {
			continue
		}
		seen[size] = struct{}{}
		classes = append(classes, size)
	}
	sort.Ints(classes)

	pool := &SlabPool{classes: make([]slabClass, len(classes))}
	for i, size := range classes {
		class := &pool.classes[i]
		class.size = size
		class.maxFree = slabClassMaxFree(size)
		class.free = make([]*slabEntry, 0, class.maxFree)
		class.pool = sync.Pool{
			New: func() any {
				return newSlabEntry(class)
			},
		}
	}
	return pool
}

// Get returns an owned buffer with length n and capacity from the smallest fitting class.
func (p *SlabPool) Get(n int) core.OwnedBuffer {
	if n <= 0 {
		return core.OwnedBuffer{}
	}
	if p == nil {
		return core.NewOwnedBuffer(make([]byte, n), nil)
	}
	for i := range p.classes {
		class := &p.classes[i]
		if n > class.size {
			continue
		}
		var entry *slabEntry
		class.freeMu.Lock()
		if k := len(class.free); k > 0 {
			entry = class.free[k-1]
			class.free[k-1] = nil
			class.free = class.free[:k-1]
		}
		class.freeMu.Unlock()
		if entry == nil {
			var ok bool
			entry, ok = class.pool.Get().(*slabEntry)
			if !ok || entry == nil || cap(entry.slab) < class.size {
				entry = newSlabEntry(class)
			}
		}
		payload := entry.slab[:n:n]
		return entry.state.Acquire(payload)
	}
	return core.NewOwnedBuffer(make([]byte, n), nil)
}
