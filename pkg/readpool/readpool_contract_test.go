package readpool

import (
	"bytes"
	"context"
	"sync"
	"testing"
)

// TestReadPoolLeaseSafetyAndIsolationContracts verifies every failure mode of
// request-scoped pooled byte arenas: nil/absent leases, 3-index slice capacity
// isolation across adjacent small and large payloads, oversized heap fallback,
// double-release idempotency, post-release heap fallback under -race, nested
// context isolation, and concurrent fanout goroutines sharing one Lease.
func TestReadPoolLeaseSafetyAndIsolationContracts(t *testing.T) {
	t.Run("nil_and_absent_lease_safety", func(t *testing.T) {
		if FromContext(context.Background()) != nil {
			t.Fatal("expected nil lease from plain context")
		}
		var nilLease *Lease
		if chunk := nilLease.BorrowChunk(128); chunk != nil {
			t.Fatalf("nil lease BorrowChunk returned %d bytes", len(chunk))
		}
		nilLease.Release() // must not panic

		var arena Arena
		out := arena.CopyBytes([]byte("hello"))
		if string(out) != "hello" || cap(out) != len(out) {
			t.Fatalf("unleased CopyBytes = %q (cap=%d), want hello (cap=5)", out, cap(out))
		}
		if arena.CopyBytes(nil) != nil || arena.CopyBytes([]byte{}) != nil {
			t.Fatal("empty CopyBytes must return nil")
		}
	})

	t.Run("capacity_isolation_and_oversized_fallback", func(t *testing.T) {
		lease, ctx := WithContext(context.Background())
		defer lease.Release()
		if FromContext(ctx) != lease {
			t.Fatal("FromContext did not return attached lease")
		}

		arena := NewArena(lease, 4096)
		sizes := []int{1, 17, 256, 1024, 4096, 8192, 32768, 65536, MaxPooledChunkSize, MaxPooledChunkSize + 1024}
		copies := make([][]byte, len(sizes))
		wants := make([][]byte, len(sizes))
		for i, sz := range sizes {
			src := bytes.Repeat([]byte{byte('A' + (i % 26))}, sz)
			wants[i] = src
			got := arena.CopyBytes(src)
			if !bytes.Equal(got, src) {
				t.Fatalf("size %d mismatch", sz)
			}
			if cap(got) != len(got) {
				t.Fatalf("size %d cap=%d != len=%d (3-index isolation violated)", sz, cap(got), len(got))
			}
			copies[i] = got
		}
		// Mutating via append on every slice must never corrupt adjacent slices.
		for i := range copies {
			_ = append(copies[i], 0xFF, 0xFE, 0xFD)
		}
		for i := range copies {
			if !bytes.Equal(copies[i], wants[i]) {
				t.Fatalf("slice %d corrupted by sibling append", i)
			}
		}
	})

	t.Run("double_release_and_post_release_fallback", func(t *testing.T) {
		lease, _ := WithContext(context.Background())
		arena := NewArena(lease, 4096)
		first := arena.CopyBytes(bytes.Repeat([]byte("a"), 8192))
		if len(first) != 8192 {
			t.Fatalf("unexpected len %d", len(first))
		}
		lease.Release()
		lease.Release() // idempotent

		if chunk := lease.BorrowChunk(4096); chunk != nil {
			t.Fatalf("BorrowChunk after Release returned %d bytes, want nil", len(chunk))
		}
		// Arena created on a released lease must fall back safely to heap allocation.
		lateArena := NewArena(lease, 4096)
		lateSmall := lateArena.CopyBytes([]byte("post-release-small"))
		lateLarge := lateArena.CopyBytes(bytes.Repeat([]byte("z"), 12*1024))
		if string(lateSmall) != "post-release-small" || len(lateLarge) != 12*1024 {
			t.Fatal("post-release heap fallback failed")
		}
	})

	t.Run("nested_context_isolation", func(t *testing.T) {
		parent, parentCtx := WithContext(context.Background())
		defer parent.Release()
		child, childCtx := WithContext(parentCtx)
		if FromContext(childCtx) != child {
			t.Fatal("child context did not shadow parent lease")
		}
		if FromContext(parentCtx) != parent {
			t.Fatal("parent context lease changed")
		}
		child.Release()
		// Parent lease must still borrow pooled chunks cleanly after child release.
		if chunk := parent.BorrowChunk(4096); len(chunk) < 4096 {
			t.Fatalf("parent lease broken by child release: len=%d", len(chunk))
		}
	})

	t.Run("concurrent_fanout_and_release_race", func(t *testing.T) {
		for range 16 {
			lease, _ := WithContext(context.Background())
			var wg sync.WaitGroup
			wg.Add(8)
			for g := range 8 {
				go func(worker int) {
					defer wg.Done()
					arena := NewArena(lease, 4096)
					tag := byte('a' + worker)
					saved := make([][]byte, 0, 24)
					for j := range 24 {
						sz := 256 + (j%4)*2048
						src := bytes.Repeat([]byte{tag}, sz)
						got := arena.CopyBytes(src)
						saved = append(saved, got)
					}
					for idx, s := range saved {
						if len(s) == 0 || s[0] != tag || s[len(s)-1] != tag {
							t.Errorf("worker %d slice %d corrupted", worker, idx)
							return
						}
					}
				}(g)
			}
			wg.Wait()
			lease.Release()
		}

		// Explicitly race concurrent BorrowChunk against Release under -race.
		lease, _ := WithContext(context.Background())
		var wg sync.WaitGroup
		wg.Add(4)
		for range 4 {
			go func() {
				defer wg.Done()
				for range 64 {
					_ = lease.BorrowChunk(4096)
				}
			}()
		}
		lease.Release()
		wg.Wait()
	})
}

func BenchmarkReadPoolCopy8KiBx100(b *testing.B) {
	src := bytes.Repeat([]byte("x"), 8*1024)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		lease, _ := WithContext(context.Background())
		arena := NewArena(lease, 16*1024)
		for range 100 {
			out := arena.CopyBytes(src)
			if len(out) != len(src) {
				b.Fatal("short copy")
			}
		}
		lease.Release()
	}
}

func BenchmarkReadPoolCopy256Bx600(b *testing.B) {
	src := bytes.Repeat([]byte("y"), 256)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		lease, _ := WithContext(context.Background())
		arena := NewArena(lease, 4096)
		for range 600 {
			out := arena.CopyBytes(src)
			if len(out) != len(src) {
				b.Fatal("short copy")
			}
		}
		lease.Release()
	}
}
