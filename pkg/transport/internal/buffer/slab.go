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
	e.class.pool.Put(e)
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
	size int
	pool sync.Pool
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
		entry, ok := class.pool.Get().(*slabEntry)
		if !ok || entry == nil || cap(entry.slab) < class.size {
			entry = newSlabEntry(class)
		}
		payload := entry.slab[:n:n]
		return entry.state.Acquire(payload)
	}
	return core.NewOwnedBuffer(make([]byte, n), nil)
}
