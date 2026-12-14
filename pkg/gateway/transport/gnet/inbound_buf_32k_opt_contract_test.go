package gnet

import (
	"bytes"
	"sync"
	"testing"
)

// TestInboundReadBuf32KBucketOptContract defines all failure modes for adding a
// 32 KiB inbound read buffer bucket to pkg/gateway/transport/gnet before implementation:
//  1. Payloads in (8 KiB, 32 KiB] (such as 16 KiB encrypted base64 SEND frames
//     ~22 KiB and coalesced TCP reads) acquire a pooled buffer with exact len==cap
//     (3-index slice) and allocate 0 B/op after warm-up.
//  2. Payloads > 32 KiB still return (nil, nil) and fall back cleanly to heap copy.
//  3. Buffer bytes remain isolated across release/reacquire and concurrent -race use.
func TestInboundReadBuf32KBucketOptContract(t *testing.T) {
	for _, size := range []int{8<<10 + 1, 16 << 10, 22 << 10, 32 << 10} {
		tok, buf := acquireInboundReadBuf(size)
		if tok == nil {
			t.Fatalf("acquireInboundReadBuf(%d) returned nil token, want pooled 32 KiB bucket", size)
		}
		if len(buf) != size || cap(buf) != size {
			t.Fatalf("acquireInboundReadBuf(%d) len=%d cap=%d, want %d/%d", size, len(buf), cap(buf), size, size)
		}
		buf[0] = 0xAB
		buf[size-1] = 0xCD
		releaseInboundReadBuf(tok)
	}

	// Above 32 KiB must not pool.
	if tok, buf := acquireInboundReadBuf(32<<10 + 1); tok != nil || buf != nil {
		t.Fatalf("acquireInboundReadBuf(32KiB+1) = (%T, len=%d), want (nil, nil)", tok, len(buf))
	}

	// Warm steady-state acquire+copy+release for 24 KiB allocates 0 B/op.
	src := bytes.Repeat([]byte("A"), 24<<10)
	tok, _ := acquireInboundReadBuf(len(src))
	releaseInboundReadBuf(tok)
	if !raceEnabled {
		allocs := testing.AllocsPerRun(100, func() {
			t0, d0 := acquireInboundReadBuf(len(src))
			copy(d0, src)
			releaseInboundReadBuf(t0)
		})
		if allocs != 0 {
			t.Fatalf("acquireInboundReadBuf(24KiB) steady-state allocs = %.1f, want 0", allocs)
		}
	}

	// Concurrent -race stress across bucket boundaries.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sizes := []int{64, 256, 2048, 8192, 16384, 24576, 32768}
			for iter := 0; iter < 50; iter++ {
				sz := sizes[(id+iter)%len(sizes)]
				tok, b := acquireInboundReadBuf(sz)
				if tok == nil || len(b) != sz || cap(b) != sz {
					t.Errorf("unexpected acquire(%d): tok=%T len=%d cap=%d", sz, tok, len(b), cap(b))
					return
				}
				fill := byte(id + iter)
				b[0] = fill
				b[sz-1] = fill
				if b[0] != fill || b[sz-1] != fill {
					t.Errorf("buffer corrupted during ownership")
					return
				}
				releaseInboundReadBuf(tok)
			}
		}(g)
	}
	wg.Wait()
}

func BenchmarkGnetAcquireInboundReadBuf24K(b *testing.B) {
	src := bytes.Repeat([]byte("P"), 24<<10)
	tok, _ := acquireInboundReadBuf(len(src))
	releaseInboundReadBuf(tok)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		t0, d0 := acquireInboundReadBuf(len(src))
		copy(d0, src)
		releaseInboundReadBuf(t0)
	}
}
