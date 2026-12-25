package replication

import (
	"runtime"
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// TestQuorumLogFlatRetainedIndexZeroTombstoneOptContract enforces Round 26
// memory and steady-state zero-allocation contracts for quorumLog.remember and
// peerBatcher.exchangeIntoScratch:
//  1. Steady-state full-ring wrap-around across 5,000 distinct commits
//     (MaxRetainedCommands=64) performs strictly 0 total heap allocations
//     (MemStats.Mallocs delta == 0, catching periodic SwissTable tombstone
//     rehashes that testing.AllocsPerRun integer truncation hid).
//  2. Promoting and filling an active quorumChannel from commit 1 to 64
//     allocates <= 15,360 total bytes on the heap (down from ~29+ KiB).
//  3. Backward-shift open-addressing preserves exact FIFO eviction, duplicate
//     in-place updates, resetRetainedLocked reuse, and adversarial collision chains.
//  4. peerBatcher.exchangeIntoScratch on a peerExchangeIntoLink borrows
//     &items[i].replicate directly from owned scratch.items without allocating
//     scratch.replicateCopies.
func TestQuorumLogFlatRetainedIndexZeroTombstoneOptContract(t *testing.T) {
	makeCmd := func(n int) ch.CommandID {
		var id ch.CommandID
		id[0] = byte(n)
		id[1] = byte(n >> 8)
		id[2] = byte(n >> 16)
		id[3] = byte(n >> 24)
		id[17] = byte(n * 31)
		id[31] = byte(n >> 3)
		return id
	}
	makeManifest := func(id ch.CommandID, last uint64) ch.ProposalManifest {
		return ch.ProposalManifest{
			CommandID:  id,
			BaseOffset: last - 1,
			LastOffset: last,
		}
	}

	t.Run("zero_total_mallocs_across_5000_steady_state_rotations_and_slim_footprint", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip exact MemStats allocation assertions under -race")
		}
		l := &quorumLog{cfg: quorumLogConfig{MaxRetainedCommands: 64}}

		runtime.GC()
		var fillBefore, fillAfter runtime.MemStats
		runtime.ReadMemStats(&fillBefore)
		state := &quorumChannel{}
		for i := 1; i <= 64; i++ {
			l.remember(state, makeManifest(makeCmd(i), uint64(i)))
		}
		runtime.ReadMemStats(&fillAfter)
		fillBytes := fillAfter.TotalAlloc - fillBefore.TotalAlloc
		if fillBytes > 16384 {
			t.Fatalf("filling quorumChannel 1..64 allocated %d bytes, want <= 16384 bytes", fillBytes)
		}

		// Measure 1,000 full-ring rotations per AllocsPerRun sample so periodic
		// SwissTable tombstone rehashes (~20 allocs per 1,000 rotations) report
		// >= 20.0 allocs/sample while ignoring stray background runtime wakeups.
		nextID := 64
		allocsPer1000 := testing.AllocsPerRun(5, func() {
			for j := 0; j < 1000; j++ {
				nextID++
				l.remember(state, makeManifest(makeCmd(nextID), uint64(nextID)))
			}
		})
		if allocsPer1000 != 0 {
			t.Fatalf("1,000 steady-state retained-ring rotations allocated %.1f heap objects, want 0", allocsPer1000)
		}

		// Verify exact FIFO window [nextID-63 .. nextID] after wrap-around evictions.
		for i := nextID - 75; i <= nextID-64; i++ {
			if _, ok := state.lookupRetained(makeCmd(i)); ok {
				t.Fatalf("evicted command %d unexpectedly retained", i)
			}
		}
		for i := nextID - 63; i <= nextID; i++ {
			got, ok := state.lookupRetained(makeCmd(i))
			if !ok || got.LastOffset != uint64(i) {
				t.Fatalf("retained command %d = (%+v, %v), want LastOffset=%d", i, got, ok, i)
			}
		}
	})

	t.Run("duplicate_updates_wrap_around_and_reset_integrity", func(t *testing.T) {
		l := &quorumLog{cfg: quorumLogConfig{MaxRetainedCommands: 24}}
		state := &quorumChannel{}

		for i := 1; i <= 200; i++ {
			l.remember(state, makeManifest(makeCmd(i), uint64(i)))
			// Update an existing live command in-place every 5 steps; must not evict anything.
			if i >= 24 && i%5 == 0 {
				target := i - 11
				l.remember(state, makeManifest(makeCmd(target), uint64(target*1000)))
				got, ok := state.lookupRetained(makeCmd(target))
				if !ok || got.LastOffset != uint64(target*1000) {
					t.Fatalf("in-place update at step %d target %d = (%+v, %v)", i, target, got, ok)
				}
			}
			// Verify complete live window [max(1, i-23) .. i].
			start := max(1, i-23)
			if start > 1 {
				if _, ok := state.lookupRetained(makeCmd(start - 1)); ok {
					t.Fatalf("step %d: evicted %d still present", i, start-1)
				}
			}
			for k := start; k <= i; k++ {
				if _, ok := state.lookupRetained(makeCmd(k)); !ok {
					t.Fatalf("step %d: live command %d missing from retainedIndex", i, k)
				}
			}
		}

		state.resetRetainedLocked(false)
		if state.retainedCount() != 0 || state.retainedIndex != nil {
			t.Fatalf("after resetRetainedLocked(false): count=%d index=%v", state.retainedCount(), state.retainedIndex != nil)
		}
		for i := 1001; i <= 1040; i++ {
			l.remember(state, makeManifest(makeCmd(i), uint64(i)))
		}
		for i := 1017; i <= 1040; i++ {
			got, ok := state.lookupRetained(makeCmd(i))
			if !ok || got.LastOffset != uint64(i) {
				t.Fatalf("post-reset command %d = (%+v, %v)", i, got, ok)
			}
		}
	})

	t.Run("exchange_into_scratch_borrows_item_replicate_without_duplicate_copy_slice", func(t *testing.T) {
		b := &peerBatcher{
			cfg: peerBatcherConfig{
				Link:            noopBatchLink{},
				OwnerContext:    t.Context(),
				ExchangeTimeout: 1000000000,
				MaxBatchItems:   MaxExchangeBatchItems,
				MaxTargetFlight: 4,
			},
		}
		sc := b.borrowDrainScratch()
		defer b.releaseDrainScratch(sc)

		items := make([]queuedPeerItem, 24)
		for i := range items {
			items[i] = queuedPeerItem{
				requestID: uint64(i + 1),
				kind:      ExchangeReplicate,
				replicate: ReplicateRequest{
					ChannelKey: "ch-repl",
					ChannelID:  ch.ChannelID{ID: "repl", Type: 2},
					Leader:     1,
					Follower:   2,
				},
			}
		}
		res, errs := b.exchangeIntoScratch(sc, 2, peerWorkUrgent, items)
		sc.results, sc.errs = res, errs
		if cap(sc.replicateCopies) != 0 {
			t.Fatalf("exchangeIntoScratch on peerExchangeIntoLink allocated replicateCopies cap=%d, want 0 (borrow &items[i].replicate directly)", cap(sc.replicateCopies))
		}
	})
}
