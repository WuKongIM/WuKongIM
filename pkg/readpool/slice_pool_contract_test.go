package readpool

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

type slicePoolTestRow struct {
	ID      uint64
	Name    string
	Payload []byte
	Ptr     *int
}

// TestSlicePoolZeroingAndIsolationContracts pins every safety invariant of
// TieredSlicePool: full clear() on Release (no stale pointers/strings leaked
// across requests), 3-index full-slice capacity isolation for MakeLen, safe
// growth beyond cap for MakeCap, heap fallback on nil/released/oversized
// requests, overflow beyond inlineExtras, and concurrent goroutine safety.
func TestSlicePoolZeroingAndIsolationContracts(t *testing.T) {
	pool := NewSlicePool[slicePoolTestRow](256)

	t.Run("clear_on_release_prevents_cross_request_leakage", func(t *testing.T) {
		lease1, _ := WithContext(context.Background())
		s1 := pool.MakeLen(lease1, 10)
		if len(s1) != 10 || cap(s1) != 10 {
			t.Fatalf("MakeLen(10) = len %d cap %d, want 10/10", len(s1), cap(s1))
		}
		sentinel := 42
		for i := range s1 {
			s1[i] = slicePoolTestRow{
				ID:      uint64(i + 1),
				Name:    fmt.Sprintf("secret-%d", i),
				Payload: []byte("sensitive"),
				Ptr:     &sentinel,
			}
		}
		lease1.Release()

		// Re-borrowing across multiple rounds must never expose non-zero fields.
		for round := range 16 {
			lease2, _ := WithContext(context.Background())
			s2 := pool.MakeLen(lease2, 16)
			if len(s2) != 16 || cap(s2) != 16 {
				t.Fatalf("round %d MakeLen(16) = len %d cap %d, want 16/16", round, len(s2), cap(s2))
			}
			for i, row := range s2 {
				if row.ID != 0 || row.Name != "" || row.Payload != nil || row.Ptr != nil {
					t.Fatalf("round %d index %d leaked stale row: %+v", round, i, row)
				}
				s2[i].ID = uint64(round*100 + i + 1)
				s2[i].Name = "dirty"
				s2[i].Ptr = &sentinel
			}
			lease2.Release()
		}
	})

	t.Run("make_len_three_index_isolation_and_append_detachment", func(t *testing.T) {
		lease, _ := WithContext(context.Background())
		s := pool.MakeLen(lease, 5)
		if len(s) != 5 || cap(s) != 5 {
			t.Fatalf("MakeLen(5) = len %d cap %d, want 5/5", len(s), cap(s))
		}
		s[0].ID = 11
		s[4].ID = 55
		// Appending must reallocate to heap without corrupting the pooled slab.
		grown := append(s, slicePoolTestRow{ID: 66, Name: "grown"})
		if len(grown) != 6 || grown[0].ID != 11 || grown[5].ID != 66 {
			t.Fatalf("grown = %+v", grown)
		}
		lease.Release()
		// Detached grown slice must remain intact after lease release.
		if grown[0].ID != 11 || grown[5].Name != "grown" {
			t.Fatalf("grown mutated after Release: %+v", grown)
		}
	})

	t.Run("make_cap_within_class_and_growth_past_cap", func(t *testing.T) {
		lease, _ := WithContext(context.Background())
		s := pool.MakeCap(lease, 5)
		if len(s) != 0 || cap(s) < 5 {
			t.Fatalf("MakeCap(5) = len %d cap %d", len(s), cap(s))
		}
		origCap := cap(s)
		for i := range origCap + 10 {
			s = append(s, slicePoolTestRow{ID: uint64(i + 1), Name: "ok"})
		}
		if len(s) != origCap+10 {
			t.Fatalf("len = %d, want %d", len(s), origCap+10)
		}
		lease.Release()
		// Because s grew past origCap onto heap, s remains intact after Release.
		if s[origCap+9].ID != uint64(origCap+10) {
			t.Fatalf("grown slice corrupted after Release")
		}
	})

	t.Run("nil_released_zero_and_oversized_fallbacks", func(t *testing.T) {
		// Nil lease
		if got := pool.MakeLen(nil, 4); len(got) != 4 || cap(got) != 4 {
			t.Fatalf("nil MakeLen(4) = %d/%d", len(got), cap(got))
		}
		if got := pool.MakeCap(nil, 4); len(got) != 0 || cap(got) != 4 {
			t.Fatalf("nil MakeCap(4) = %d/%d", len(got), cap(got))
		}
		// Zero / negative lengths
		lease, _ := WithContext(context.Background())
		if got := pool.MakeLen(lease, 0); got == nil || len(got) != 0 {
			t.Fatalf("MakeLen(0) = %#v", got)
		}
		if got := pool.MakeCap(lease, 0); got == nil || len(got) != 0 {
			t.Fatalf("MakeCap(0) = %#v", got)
		}
		// Oversized (> maxCap 256)
		big := pool.MakeLen(lease, 300)
		if len(big) != 300 || cap(big) != 300 {
			t.Fatalf("MakeLen(300) = %d/%d", len(big), cap(big))
		}
		big[299].ID = 999
		lease.Release()
		if big[299].ID != 999 {
			t.Fatalf("oversized heap slice was cleared on Release!")
		}
		// Late borrow after Release must fall back to plain heap without panicking.
		late := pool.MakeLen(lease, 8)
		if len(late) != 8 || cap(late) != 8 {
			t.Fatalf("post-Release MakeLen(8) = %d/%d", len(late), cap(late))
		}
		late[0].ID = 777
		lease.Release() // idempotent double release must not touch late
		if late[0].ID != 777 {
			t.Fatalf("late heap slice cleared by second Release")
		}
	})

	t.Run("overflow_beyond_inline_extras_recycles_every_slice", func(t *testing.T) {
		intPool := NewSlicePool[int](256)
		lease, _ := WithContext(context.Background())
		for i := range 64 {
			s := pool.MakeLen(lease, 12)
			s[0].ID = uint64(i + 1)
			s[0].Name = "overflow"
			ints := intPool.MakeCap(lease, 20)
			ints = append(ints, i+1)
			_ = ints
		}
		lease.Release()

		lease2, _ := WithContext(context.Background())
		for range 64 {
			s := pool.MakeLen(lease2, 16)
			for j, row := range s {
				if row.ID != 0 || row.Name != "" {
					t.Fatalf("overflow leak at %d: %+v", j, row)
				}
			}
		}
		lease2.Release()
	})

	t.Run("concurrent_fanout_and_release_race_safety", func(t *testing.T) {
		intPool := NewSlicePool[int](1024)
		for range 20 {
			lease, _ := WithContext(context.Background())
			var wg sync.WaitGroup
			for g := range 12 {
				wg.Add(1)
				go func(gid int) {
					defer wg.Done()
					for k := range 8 {
						s := pool.MakeLen(lease, (k%4+1)*16)
						if len(s) > 0 {
							s[0].ID = uint64(gid + 1)
						}
						ints := intPool.MakeCap(lease, 32)
						ints = append(ints, gid)
						_ = ints
					}
				}(g)
			}
			// Wait for all fanout workers before releasing (the documented Lease contract).
			wg.Wait()
			lease.Release()

			// Separately verify racing late Borrow against Release never data-races
			// when callers discard the returned slice after Release.
			leaseRace, _ := WithContext(context.Background())
			var raceWG sync.WaitGroup
			for range 8 {
				raceWG.Add(1)
				go func() {
					defer raceWG.Done()
					_ = pool.MakeLen(leaseRace, 8)
				}()
			}
			leaseRace.Release()
			raceWG.Wait()
		}
	})
}

func BenchmarkSlicePoolMakeLenAndRelease32(b *testing.B) {
	pool := NewSlicePool[slicePoolTestRow](256)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lease, _ := WithContext(context.Background())
		for range 12 {
			s := pool.MakeLen(lease, 32)
			s[0].ID = uint64(i)
		}
		lease.Release()
	}
}
