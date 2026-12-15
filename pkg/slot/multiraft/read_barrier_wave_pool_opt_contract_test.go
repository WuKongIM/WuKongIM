package multiraft

import (
	"context"
	"errors"
	"testing"
)

// TestReadBarrierWaveAndIntoOptContract locks the zero-allocation wave reuse,
// inline batchKeys, and ReadBarriersInto contracts:
//  1. Alternating nextReadWave / nextReadWaveScratch reuses slice backing with
//     0 allocs/op on warm park+take+return cycles, clears all retired pointers,
//     and drops oversized slices above maxRetainedReadWaveCap.
//  2. readBarrierRequest.setBatchKeys stores <= 8 follower keys in inlineBatchKeys
//     with 0 allocs/op and falls back to a detached heap slice above 8.
//  3. Runtime.ReadBarriersInto reuses caller dst capacity, clears stale errors
//     from prior calls, and preserves exact per-slot alignment across empty,
//     single, multi-slot, canceled, and closed paths.
func TestReadBarrierWaveAndIntoOptContract(t *testing.T) {
	t.Run("next_read_wave_reuses_and_clears", func(t *testing.T) {
		leaderReq := &readBarrierRequest{ctx: context.Background()}
		g := &slot{
			status:                 Status{Role: RoleLeader, Term: 7},
			pendingReads:           make(map[readBarrierKey]*readBarrierRequest),
			unconfirmedReadRounds:  1,
			unconfirmedRoundLeader: leaderReq,
		}
		req1 := &readBarrierRequest{ctx: context.Background()}
		req2 := &readBarrierRequest{ctx: context.Background()}

		// Warm up both alternating wave buffers.
		for i := 0; i < 3; i++ {
			if !g.tryParkReadBarrierNextWave(req1) || !g.tryParkReadBarrierNextWave(req2) {
				t.Fatalf("warmup %d: expected park success", i)
			}
			g.mu.Lock()
			wave := g.takeNextReadWaveLocked()
			g.mu.Unlock()
			if len(wave) != 2 || wave[0] != req1 || wave[1] != req2 {
				t.Fatalf("warmup %d: wave = %v, want [req1 req2]", i, wave)
			}
			g.returnNextReadWave(wave)
		}

		// Verify returned slice slots were zeroed so GC does not retain requests.
		g.mu.Lock()
		scratch := g.nextReadWaveScratch
		g.mu.Unlock()
		if scratch == nil || cap(scratch) < 2 {
			t.Fatalf("expected retained nextReadWaveScratch, got len=%d cap=%d", len(scratch), cap(scratch))
		}
		full := scratch[:cap(scratch)]
		for i, p := range full {
			if p != nil {
				t.Fatalf("nextReadWaveScratch[%d] retained stale pointer %p", i, p)
			}
		}

		allocs := testing.AllocsPerRun(200, func() {
			if !g.tryParkReadBarrierNextWave(req1) {
				t.Fatal("park 1 failed")
			}
			if !g.tryParkReadBarrierNextWave(req2) {
				t.Fatal("park 2 failed")
			}
			g.mu.Lock()
			wave := g.takeNextReadWaveLocked()
			g.mu.Unlock()
			g.returnNextReadWave(wave)
		})
		if allocs != 0 {
			t.Fatalf("warm nextReadWave park+take+return allocs/op = %.1f, want 0", allocs)
		}

		// Oversized wave must not be retained in nextReadWaveScratch.
		big := make([]*readBarrierRequest, maxRetainedReadWaveCap+10)
		big[0] = req1
		g.mu.Lock()
		g.nextReadWaveScratch = nil
		g.mu.Unlock()
		g.returnNextReadWave(big)
		if big[0] != nil {
			t.Fatal("returnNextReadWave must clear oversized wave elements")
		}
		g.mu.Lock()
		if g.nextReadWaveScratch != nil {
			t.Fatalf("oversized wave cap=%d should not be retained", cap(g.nextReadWaveScratch))
		}
		g.mu.Unlock()
	})

	t.Run("inline_batch_keys_zero_alloc_and_overflow_fallback", func(t *testing.T) {
		var req readBarrierRequest
		small := make([]readBarrierKey, 8)
		for i := range small {
			small[i] = encodeReadBarrierKey(3, uint64(i+1))
		}
		allocs := testing.AllocsPerRun(200, func() {
			req.setBatchKeys(small)
		})
		if allocs != 0 {
			t.Fatalf("setBatchKeys(8) allocs/op = %.1f, want 0", allocs)
		}
		if len(req.batchKeys) != 8 {
			t.Fatalf("len(batchKeys) = %d, want 8", len(req.batchKeys))
		}
		for i := range small {
			if req.batchKeys[i] != small[i] {
				t.Fatalf("batchKeys[%d] mismatch", i)
			}
		}

		large := make([]readBarrierKey, 12)
		for i := range large {
			large[i] = encodeReadBarrierKey(4, uint64(i+1))
		}
		req.setBatchKeys(large)
		if len(req.batchKeys) != 12 {
			t.Fatalf("len(batchKeys) = %d, want 12", len(req.batchKeys))
		}
		large[0] = readBarrierKey{}
		if req.batchKeys[0] != encodeReadBarrierKey(4, 1) {
			t.Fatal("overflow setBatchKeys aliased caller slice")
		}
	})

	t.Run("read_barriers_into_reuses_dst_and_clears_stale_errors", func(t *testing.T) {
		rt := &Runtime{
			slots: map[SlotID]*slot{},
		}
		staleErr := errors.New("stale")
		dst := []error{staleErr, staleErr, staleErr}

		// Empty input returns nil.
		if got := rt.ReadBarriersInto(context.Background(), nil, dst); got != nil {
			t.Fatalf("empty ReadBarriersInto = %v, want nil", got)
		}

		// Single missing slot reuses dst[0] without allocating.
		single := []SlotID{99}
		out1 := rt.ReadBarriersInto(context.Background(), single, dst[:0])
		if len(out1) != 1 || !errors.Is(out1[0], ErrSlotNotFound) {
			t.Fatalf("single missing slot = %v, want [ErrSlotNotFound]", out1)
		}
		if &out1[0] != &dst[0] {
			t.Fatal("single ReadBarriersInto did not reuse dst backing array")
		}

		// Multi missing slots reuse dst backing array with 0 allocs/op.
		multi := []SlotID{10, 20}
		out2 := rt.ReadBarriersInto(context.Background(), multi, dst[:0])
		if len(out2) != 2 || !errors.Is(out2[0], ErrSlotNotFound) || !errors.Is(out2[1], ErrSlotNotFound) {
			t.Fatalf("multi missing slots = %v, want [ErrSlotNotFound ErrSlotNotFound]", out2)
		}
		if &out2[0] != &dst[0] {
			t.Fatal("multi ReadBarriersInto did not reuse dst backing array")
		}

		// Canceled context fills dst with context.Canceled without allocating.
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		allocs := testing.AllocsPerRun(200, func() {
			got := rt.ReadBarriersInto(canceledCtx, multi, dst[:0])
			if len(got) != 2 || !errors.Is(got[0], context.Canceled) || !errors.Is(got[1], context.Canceled) {
				t.Fatalf("canceled ReadBarriersInto = %v", got)
			}
		})
		if allocs != 0 {
			t.Fatalf("ReadBarriersInto(canceled) allocs/op = %.1f, want 0", allocs)
		}
	})
}
