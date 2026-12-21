package wkproto

import (
	"runtime"
	"sync"
	"testing"
)

// TestEncodeFreelistOptContract defines all failure modes for bounded
// GC-surviving freelists on pooledEncodeBuffer and pooledSealedRecv:
//  1. Buffers <= 4096 bytes survive multiple runtime.GC() cycles in the
//     bounded freelist so steady-state acquire+release incurs 0 allocations.
//  2. Buffers > 4096 bytes (and > 64 KiB) never enter the GC-surviving freelist.
//  3. Releasing more entries than freelist capacity stays strictly bounded.
//  4. Concurrent acquire/release passes cleanly under -race.
func TestEncodeFreelistOptContract(t *testing.T) {
	// Warm one small encode buffer and one small sealedRecv entry.
	eb := acquireEncodeBuffer()
	eb.buf = make([]byte, 0, 512)
	eb.ReleasePayload()

	sr := acquireSealedRecv()
	sr.payload = make([]byte, 0, 512)
	sr.release()

	runtime.GC()
	runtime.GC()

	allocsEB := testing.AllocsPerRun(50, func() {
		e := acquireEncodeBuffer()
		if cap(e.buf) < 512 {
			t.Fatalf("encode buffer lost capacity across GC: cap=%d", cap(e.buf))
		}
		e.ReleasePayload()
		runtime.GC()
	})
	if allocsEB != 0 {
		t.Fatalf("acquireEncodeBuffer across GC allocs/op = %.2f, want 0", allocsEB)
	}

	allocsSR := testing.AllocsPerRun(50, func() {
		s := acquireSealedRecv()
		if cap(s.payload) < 512 {
			t.Fatalf("sealedRecv lost capacity across GC: cap=%d", cap(s.payload))
		}
		s.release()
		runtime.GC()
	})
	if allocsSR != 0 {
		t.Fatalf("acquireSealedRecv across GC allocs/op = %.2f, want 0", allocsSR)
	}

	// Oversized buffer (> maxFreelistEncodeBufferCap) must not enter GC-surviving freelist.
	drainEncodeFreelist := func() {
		encodeBufferFreelist.mu.Lock()
		for i := 0; i < encodeBufferFreelist.count; i++ {
			encodeBufferFreelist.items[i] = nil
		}
		encodeBufferFreelist.count = 0
		encodeBufferFreelist.mu.Unlock()
	}
	drainEncodeFreelist()
	big := &pooledEncodeBuffer{buf: make([]byte, 0, maxFreelistEncodeBufferCap+512)}
	big.ReleasePayload()
	encodeBufferFreelist.mu.Lock()
	if encodeBufferFreelist.count != 0 {
		encodeBufferFreelist.mu.Unlock()
		t.Fatalf("oversized encode buffer entered GC-surviving freelist: count=%d", encodeBufferFreelist.count)
	}
	encodeBufferFreelist.mu.Unlock()

	// Strict cap bound when releasing > encodeBufferFreelistCap entries.
	for i := 0; i < encodeBufferFreelistCap*2; i++ {
		e := &pooledEncodeBuffer{buf: make([]byte, 0, 256)}
		e.ReleasePayload()
	}
	encodeBufferFreelist.mu.Lock()
	if encodeBufferFreelist.count != encodeBufferFreelistCap {
		encodeBufferFreelist.mu.Unlock()
		t.Fatalf("encodeBufferFreelist.count = %d, want %d", encodeBufferFreelist.count, encodeBufferFreelistCap)
	}
	encodeBufferFreelist.mu.Unlock()

	// Concurrent race safety.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				e := acquireEncodeBuffer()
				if cap(e.buf) < 256 {
					e.buf = make([]byte, 0, 256)
				}
				e.buf = append(e.buf[:0], "hello"...)
				e.ReleasePayload()

				s := acquireSealedRecv()
				if cap(s.payload) < 256 {
					s.payload = make([]byte, 0, 256)
				}
				s.payload = append(s.payload[:0], "world"...)
				s.release()
			}
		}()
	}
	wg.Wait()
}
