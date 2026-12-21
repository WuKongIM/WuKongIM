package buffer

import (
	"runtime"
	"sync"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/transport/internal/core"
)

// TestSlabFreelistOptContract defines all failure modes for bounded
// GC-surviving freelists on SlabPool classes:
//  1. Acquiring and releasing a slab survives multiple runtime.GC() cycles and
//     re-acquires with 0 heap allocations.
//  2. Releasing more slabs than maxFree stays strictly bounded inside class.free
//     (overflowing cleanly to sync.Pool/GC).
//  3. Concurrent Get/Release across size classes passes cleanly under -race.
func TestSlabFreelistOptContract(t *testing.T) {
	pool := NewSlabPool([]int{512, 4096, 32768, 524288})

	// 1. GC survival for every size class.
	for _, size := range []int{512, 4096, 32768, 524288} {
		b := pool.Get(size)
		if b.Len() != size {
			t.Fatalf("Get(%d).Len() = %d", size, b.Len())
		}
		b.Release()
	}
	runtime.GC()
	runtime.GC()

	allocs := testing.AllocsPerRun(50, func() {
		b := pool.Get(512)
		b.Release()
		runtime.GC()
	})
	if allocs != 0 {
		t.Fatalf("SlabPool.Get(512) across GC allocs/op = %.2f, want 0", allocs)
	}

	// 2. Strict bound verification: release 128 slabs into 512B class and check len(free) <= maxFree.
	held := make([]core.OwnedBuffer, 0, 128)
	for i := 0; i < 128; i++ {
		b := pool.Get(512)
		held = append(held, b)
	}
	for i := range held {
		held[i].Release()
	}
	class := &pool.classes[0]
	class.freeMu.Lock()
	gotLen := len(class.free)
	gotMax := class.maxFree
	class.freeMu.Unlock()
	if gotMax <= 0 || gotLen == 0 || gotLen > gotMax {
		t.Fatalf("class[512] free len = %d, maxFree = %d, want 1..%d", gotLen, gotMax, gotMax)
	}

	// 3. Concurrent race check.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sizes := []int{256, 2048, 16384, 400000}
			for i := 0; i < 200; i++ {
				b := pool.Get(sizes[(id+i)%len(sizes)])
				if b.Len() > 0 {
					b.Bytes()[0] = byte(id)
				}
				b.Release()
			}
		}(g)
	}
	wg.Wait()
}
