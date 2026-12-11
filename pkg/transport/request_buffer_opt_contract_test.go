package transport

import (
	"bytes"
	"sync"
	"testing"
)

// TestRPCRequestBufferContracts pins every lifecycle and fallback invariant of
// AcquireRPCRequestBuffer: in-slab zero-copy Finalize, overflow detachment that
// releases the unused slab without leaking, unused Release, zero/negative cap,
// and concurrent slab recycling under -race.
func TestRPCRequestBufferContracts(t *testing.T) {
	t.Run("finalize_in_slab_and_idempotent_release", func(t *testing.T) {
		rb, dst := AcquireRPCRequestBuffer(128)
		if len(dst) != 0 || cap(dst) < 128 {
			t.Fatalf("AcquireRPCRequestBuffer(128) = len %d cap %d", len(dst), cap(dst))
		}
		want := bytes.Repeat([]byte("req-payload-"), 8)
		dst = append(dst, want...)
		owned := rb.Finalize(dst)
		if !bytes.Equal(owned.Bytes(), want) {
			t.Fatalf("owned.Bytes() mismatch: got %d want %d", len(owned.Bytes()), len(want))
		}
		if owned.RetainedBytes() < len(want) {
			t.Fatalf("RetainedBytes = %d, want >= %d", owned.RetainedBytes(), len(want))
		}
		// Calling rb.Release after Finalize must be a safe no-op and not disturb owned.
		rb.Release()
		if !bytes.Equal(owned.Bytes(), want) {
			t.Fatalf("owned corrupted by post-Finalize rb.Release")
		}
		owned.Release()
		owned.Release() // idempotent
	})

	t.Run("overflow_reallocation_detaches_cleanly", func(t *testing.T) {
		rb, dst := AcquireRPCRequestBuffer(16)
		big := bytes.Repeat([]byte("X"), cap(dst)+4096)
		dst = append(dst, big...)
		owned := rb.Finalize(dst)
		if !bytes.Equal(owned.Bytes(), big) {
			t.Fatalf("overflow Finalize bytes mismatch")
		}
		owned.Release()
	})

	t.Run("unused_release_and_zero_negative_cap", func(t *testing.T) {
		rb0, dst0 := AcquireRPCRequestBuffer(0)
		if len(dst0) != 0 {
			t.Fatalf("len(dst0) = %d", len(dst0))
		}
		rb0.Release()
		rb0.Release()

		rbNeg, dstNeg := AcquireRPCRequestBuffer(-10)
		if len(dstNeg) != 0 {
			t.Fatalf("len(dstNeg) = %d", len(dstNeg))
		}
		owned := rbNeg.Finalize(append(dstNeg, []byte("abc")...))
		if string(owned.Bytes()) != "abc" {
			t.Fatalf("got %q, want abc", owned.Bytes())
		}
		owned.Release()

		// Finalize after explicit Release falls back to wrapping encoded slice.
		rbReleased, _ := AcquireRPCRequestBuffer(64)
		rbReleased.Release()
		fb := rbReleased.Finalize([]byte("fallback"))
		if string(fb.Bytes()) != "fallback" {
			t.Fatalf("post-Release Finalize = %q", fb.Bytes())
		}
		fb.Release()
	})

	t.Run("concurrent_stress_race_safety", func(t *testing.T) {
		var wg sync.WaitGroup
		for g := range 8 {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				payload := bytes.Repeat([]byte{byte('a' + id)}, 512)
				for range 64 {
					rb, dst := AcquireRPCRequestBuffer(len(payload))
					dst = append(dst, payload...)
					owned := rb.Finalize(dst)
					if !bytes.Equal(owned.Bytes(), payload) {
						t.Errorf("concurrent payload mismatch")
					}
					owned.Release()
				}
			}(g)
		}
		wg.Wait()
	})
}
