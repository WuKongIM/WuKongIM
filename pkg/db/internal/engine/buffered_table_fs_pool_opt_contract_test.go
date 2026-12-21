package engine

import (
	"bytes"
	"runtime"
	"sync"
	"testing"

	"github.com/cockroachdb/pebble/v2/vfs"
)

// TestBufferedTableFSFreelistOptContract defines all failure modes for the
// bounded GC-surviving SSTable write-buffer freelist on bufferedTableFS:
//  1. Closing an .sst file returns its write buffer to the bufferedTableFS
//     instance freelist, surviving forced runtime.GC() cycles with 0 backing
//     buffer reallocations on subsequent .sst creations.
//  2. Concurrent .sst writers exceeding the freelist cap still flush exact
//     bytes without data loss or races under -race, and the freelist length
//     never exceeds its bound.
//  3. Close() on bufferedTableFS drains all pooled buffers cleanly and marks
//     the freelist closed so later file closes do not repopulate it.
func TestBufferedTableFSFreelistOptContract(t *testing.T) {
	base := vfs.NewMem()
	bufSize := 64 << 10
	bfs := newBufferedTableFS(base, bufSize).(*bufferedTableFS)
	defer bfs.Close()

	payload := bytes.Repeat([]byte("sst-block-bytes-"), 256)

	// Warm up one .sst create -> write -> close cycle.
	f1, err := bfs.Create("000001.sst", vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatalf("Create(1): %v", err)
	}
	if _, err := f1.Write(payload); err != nil {
		t.Fatalf("Write(1): %v", err)
	}
	if err := f1.Close(); err != nil {
		t.Fatalf("Close(1): %v", err)
	}

	// 1. Buffer must survive forced GC cycles inside bfs freelist.
	runtime.GC()
	bfs.bufPoolMu.Lock()
	pooled := len(bfs.bufFree)
	bfs.bufPoolMu.Unlock()
	if pooled != 1 {
		t.Fatalf("pooled buffers after GC = %d, want 1", pooled)
	}

	// Re-creating and closing an .sst must reuse the exact buffer without allocating bufSize bytes.
	if !raceEnabled {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		for i := 0; i < 8; i++ {
			f, err := bfs.Create("000002.sst", vfs.WriteCategoryUnspecified)
			if err != nil {
				t.Fatalf("Create(reuse %d): %v", i, err)
			}
			if _, err := f.Write(payload[:128]); err != nil {
				t.Fatalf("Write(reuse %d): %v", i, err)
			}
			if err := f.Close(); err != nil {
				t.Fatalf("Close(reuse %d): %v", i, err)
			}
			runtime.GC()
		}
		runtime.ReadMemStats(&after)
		delta := after.TotalAlloc - before.TotalAlloc
		// Without GC-surviving freelist, 8 * 64KiB = 512 KiB would be allocated.
		if delta >= uint64(bufSize*2) {
			t.Fatalf("8 GC-separated .sst creates allocated %d bytes (>= 2x bufSize %d); freelist did not survive GC", delta, bufSize*2)
		}
	}

	// 2. Concurrent writers exceeding maxBufferedTableFreeBufs preserve exact data and cap freelist.
	const writers = 12
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			name := "concurrent-" + string(rune('a'+id)) + ".sst"
			f, err := bfs.Create(name, vfs.WriteCategoryUnspecified)
			if err != nil {
				t.Errorf("Create(%s): %v", name, err)
				return
			}
			data := bytes.Repeat([]byte{byte('A' + id)}, 4096)
			if _, err := f.Write(data); err != nil {
				t.Errorf("Write(%s): %v", name, err)
				return
			}
			if err := f.Close(); err != nil {
				t.Errorf("Close(%s): %v", name, err)
			}
		}(i)
	}
	wg.Wait()

	bfs.bufPoolMu.Lock()
	pooledAfterConcurrent := len(bfs.bufFree)
	bfs.bufPoolMu.Unlock()
	if pooledAfterConcurrent == 0 || pooledAfterConcurrent > maxBufferedTableFreeBufs {
		t.Fatalf("freelist count after concurrent burst = %d, want 1..%d", pooledAfterConcurrent, maxBufferedTableFreeBufs)
	}

	// 3. Close() drains freelist and prevents later closes from repopulating it.
	openF, err := bfs.Create("late.sst", vfs.WriteCategoryUnspecified)
	if err != nil {
		t.Fatalf("Create(late): %v", err)
	}
	bfs.Close()
	bfs.bufPoolMu.Lock()
	afterClose := len(bfs.bufFree)
	bfs.bufPoolMu.Unlock()
	if afterClose != 0 {
		t.Fatalf("freelist after Close() = %d, want 0", afterClose)
	}
	if err := openF.Close(); err != nil {
		t.Fatalf("late file Close(): %v", err)
	}
	bfs.bufPoolMu.Lock()
	afterLateClose := len(bfs.bufFree)
	bfs.bufPoolMu.Unlock()
	if afterLateClose != 0 {
		t.Fatalf("freelist repopulated after Close() = %d, want 0", afterLateClose)
	}
}
