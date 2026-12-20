package replication

import (
	"testing"

	ch "github.com/WuKongIM/WuKongIM/pkg/channel"
)

// TestQuorumLogRetainedLazyIndexOptContract locks down all failure modes of the
// lazy retainedIndex + stepped retainedRing optimization in quorumLog.remember:
//  1. Empty installed quorumChannel retains nil ring and nil map (0 extra bytes).
//  2. Channels with <= 16 distinct commits stay in linear-scan mode (nil map),
//     preserve exact lookup, in-place duplicate update, retainedCount, and FIFO
//     eviction when MaxRetainedCommands <= 16.
//  3. Crossing past 16 distinct commits promotes retainedIndex without losing any
//     earlier manifest and enforces exact FIFO eviction at MaxRetainedCommands.
//  4. resetRetainedLocked clears state cleanly and returns to lazy linear mode.
//  5. Allocation contract: 1..8 commits take <= 1 alloc, 1..16 commits take <= 2
//     allocs, and steady-state full-ring rotation takes 0 allocs/op.
func TestQuorumLogRetainedLazyIndexOptContract(t *testing.T) {
	cmd := func(n int) ch.CommandID {
		var id ch.CommandID
		id[0] = byte(n)
		id[1] = byte(n >> 8)
		id[2] = byte(n >> 16)
		id[3] = byte(n >> 24)
		return id
	}
	mf := func(n int, last uint64) ch.ProposalManifest {
		return ch.ProposalManifest{
			CommandID:  cmd(n),
			BaseOffset: last - 1,
			LastOffset: last,
		}
	}

	t.Run("empty_channel_has_nil_ring_and_index", func(t *testing.T) {
		state := &quorumChannel{}
		if state.retainedRing != nil || state.retainedIndex != nil || state.retainedCount() != 0 {
			t.Fatalf("empty channel retained state = (ring=%v, index=%v, count=%d), want all empty",
				state.retainedRing != nil, state.retainedIndex != nil, state.retainedCount())
		}
		if _, ok := state.lookupRetained(cmd(1)); ok {
			t.Fatal("lookupRetained on empty channel succeeded unexpectedly")
		}
	})

	t.Run("linear_mode_up_to_16_commits_avoids_map_and_preserves_semantics", func(t *testing.T) {
		l := &quorumLog{cfg: quorumLogConfig{MaxRetainedCommands: 64}}
		state := &quorumChannel{}

		for i := 1; i <= 16; i++ {
			l.remember(state, mf(i, uint64(i)))
		}
		if state.retainedIndex != nil {
			t.Fatalf("retainedIndex allocated for 16 commits (len=%d), want nil in linear mode", len(state.retainedIndex))
		}
		if got := state.retainedCount(); got != 16 {
			t.Fatalf("retainedCount() = %d, want 16", got)
		}
		for i := 1; i <= 16; i++ {
			got, ok := state.lookupRetained(cmd(i))
			if !ok || got.LastOffset != uint64(i) {
				t.Fatalf("lookupRetained(%d) = (%+v, %v), want LastOffset=%d", i, got, ok, i)
			}
		}

		// In-place update must not grow count or allocate the map.
		l.remember(state, mf(7, 777))
		if state.retainedIndex != nil {
			t.Fatal("in-place update unexpectedly allocated retainedIndex")
		}
		if got := state.retainedCount(); got != 16 {
			t.Fatalf("retainedCount() after in-place update = %d, want 16", got)
		}
		got7, ok := state.lookupRetained(cmd(7))
		if !ok || got7.LastOffset != 777 {
			t.Fatalf("lookupRetained(7) after update = (%+v, %v), want LastOffset=777", got7, ok)
		}
	})

	t.Run("linear_mode_fifo_eviction_when_max_retained_le_16", func(t *testing.T) {
		l := &quorumLog{cfg: quorumLogConfig{MaxRetainedCommands: 6}}
		state := &quorumChannel{}

		for i := 1; i <= 10; i++ {
			l.remember(state, mf(i, uint64(i)))
		}
		if state.retainedIndex != nil {
			t.Fatal("retainedIndex allocated when MaxRetainedCommands=6 <= 16")
		}
		if got := state.retainedCount(); got != 6 {
			t.Fatalf("retainedCount() = %d, want 6", got)
		}
		for i := 1; i <= 4; i++ {
			if _, ok := state.lookupRetained(cmd(i)); ok {
				t.Fatalf("evicted command %d still found", i)
			}
		}
		for i := 5; i <= 10; i++ {
			got, ok := state.lookupRetained(cmd(i))
			if !ok || got.LastOffset != uint64(i) {
				t.Fatalf("retained command %d = (%+v, %v), want LastOffset=%d", i, got, ok, i)
			}
		}
	})

	t.Run("promotion_past_16_preserves_entries_fifo_and_reset", func(t *testing.T) {
		l := &quorumLog{cfg: quorumLogConfig{MaxRetainedCommands: 64}}
		state := &quorumChannel{}

		for i := 1; i <= 70; i++ {
			l.remember(state, mf(i, uint64(i)))
		}
		if state.retainedIndex == nil {
			t.Fatal("retainedIndex still nil after 70 distinct commits")
		}
		if got := state.retainedCount(); got != 64 {
			t.Fatalf("retainedCount() = %d, want 64", got)
		}
		for i := 1; i <= 6; i++ {
			if _, ok := state.lookupRetained(cmd(i)); ok {
				t.Fatalf("evicted command %d still found after promotion", i)
			}
		}
		for i := 7; i <= 70; i++ {
			got, ok := state.lookupRetained(cmd(i))
			if !ok || got.LastOffset != uint64(i) {
				t.Fatalf("command %d = (%+v, %v), want LastOffset=%d", i, got, ok, i)
			}
		}

		// Reset preserving ring backing returns to lazy linear mode cleanly.
		state.resetRetainedLocked(false)
		if state.retainedCount() != 0 || state.retainedIndex != nil {
			t.Fatalf("after reset: count=%d index=%v, want 0/nil", state.retainedCount(), state.retainedIndex != nil)
		}
		l.remember(state, mf(999, 999))
		if state.retainedIndex != nil || state.retainedCount() != 1 {
			t.Fatalf("after post-reset remember: count=%d index=%v, want 1/nil", state.retainedCount(), state.retainedIndex != nil)
		}
		got, ok := state.lookupRetained(cmd(999))
		if !ok || got.LastOffset != 999 {
			t.Fatalf("post-reset lookup(999) = (%+v, %v), want 999", got, ok)
		}
	})

	t.Run("allocation_contract_small_and_steady", func(t *testing.T) {
		if raceEnabled {
			t.Skip("skip strict alloc count under -race")
		}
		l := &quorumLog{cfg: quorumLogConfig{MaxRetainedCommands: 64}}

		allocs4 := testing.AllocsPerRun(50, func() {
			var state quorumChannel
			for i := 1; i <= 4; i++ {
				l.remember(&state, mf(i, uint64(i)))
			}
		})
		if allocs4 > 1.0 {
			t.Fatalf("4 distinct commits allocated %.1f objects, want <= 1", allocs4)
		}

		allocs8 := testing.AllocsPerRun(50, func() {
			var state quorumChannel
			for i := 1; i <= 8; i++ {
				l.remember(&state, mf(i, uint64(i)))
			}
		})
		if allocs8 > 2.0 {
			t.Fatalf("8 distinct commits allocated %.1f objects, want <= 2", allocs8)
		}

		allocs16 := testing.AllocsPerRun(50, func() {
			var state quorumChannel
			for i := 1; i <= 16; i++ {
				l.remember(&state, mf(i, uint64(i)))
			}
		})
		if allocs16 > 3.0 {
			t.Fatalf("16 distinct commits allocated %.1f objects, want <= 3", allocs16)
		}

		// Steady-state full ring rotation must remain 0 allocs/op.
		state := &quorumChannel{}
		for i := 1; i <= 64; i++ {
			l.remember(state, mf(i, uint64(i)))
		}
		nextID := 65
		steadyAllocs := testing.AllocsPerRun(200, func() {
			nextID++
			l.remember(state, mf(nextID, uint64(nextID)))
		})
		if steadyAllocs != 0 {
			t.Fatalf("steady-state full ring rotation allocated %.1f allocs/op, want 0", steadyAllocs)
		}
	})
}
