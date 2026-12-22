package wkprotoenc

import (
	"runtime"
	"sync"
	"testing"
)

// TestMsgKeyScratchFreelistOptContract defines all failure modes for the
// bounded GC-surviving msgKeyScratchFreelist and power-of-2 capacity rounding:
//  1. Scratch buffers survive runtime.GC() and reuse at 0 allocs/op across
//     varying sizes (64..512 B) without staircase reallocations.
//  2. putMsgKeyScratch zeroes all used bytes before recycling so plaintext
//     never bleeds across callers.
//  3. Oversized requests (> msgKeyScratchMaxRetained) return nil entry and an
//     exact unpooled slice without corrupting the freelist.
//  4. Concurrent get/put stress passes cleanly under -race.
func TestMsgKeyScratchFreelistOptContract(t *testing.T) {
	// Warm one buffer, scrub, return, force GC, and verify zero allocs across
	// growing sizes within the 512 B minimum power-of-2 bucket.
	entry, buf := getMsgKeyScratch(64)
	if entry == nil || len(buf) != 64 {
		t.Fatalf("getMsgKeyScratch(64) = %v, len=%d", entry, len(buf))
	}
	for i := range buf {
		buf[i] = 0xAB
	}
	putMsgKeyScratch(entry, len(buf))

	// Re-acquire and verify previous sensitive bytes were zeroed.
	entry2, buf2 := getMsgKeyScratch(64)
	for i, b := range buf2 {
		if b != 0 {
			t.Fatalf("recycled scratch byte[%d] = 0x%x, want 0 (cleared)", i, b)
		}
	}
	putMsgKeyScratch(entry2, len(buf2))

	if !raceEnabled {
		sizes := []int{64, 128, 200, 350, 512, 96, 480}
		idx := 0
		allocs := testing.AllocsPerRun(20, func() {
			sz := sizes[idx%len(sizes)]
			idx++
			e, b := getMsgKeyScratch(sz)
			if e == nil || len(b) != sz {
				t.Fatalf("unexpected scratch len=%d want %d", len(b), sz)
			}
			b[0] = 1
			putMsgKeyScratch(e, sz)
			runtime.GC()
		})
		if allocs != 0 {
			t.Fatalf("getMsgKeyScratch/putMsgKeyScratch across GC + varying sizes allocs = %.2f/op, want 0", allocs)
		}
	}

	// Oversized request returns nil entry and exact slice.
	overEntry, overBuf := getMsgKeyScratch(msgKeyScratchMaxRetained + 128)
	if overEntry != nil || len(overBuf) != msgKeyScratchMaxRetained+128 {
		t.Fatalf("oversized scratch = (%v, len=%d), want (nil, %d)", overEntry, len(overBuf), msgKeyScratchMaxRetained+128)
	}
	putMsgKeyScratch(overEntry, len(overBuf))

	// Concurrent stress under -race.
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 200 {
				sz := 64 + ((id*37 + i*19) % 1024)
				e, b := getMsgKeyScratch(sz)
				if len(b) != sz {
					t.Errorf("len=%d want %d", len(b), sz)
					return
				}
				b[0] = byte(id + 1)
				b[sz-1] = byte(i)
				putMsgKeyScratch(e, sz)
			}
		}(g)
	}
	wg.Wait()
}
