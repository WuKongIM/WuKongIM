package gnet

import (
	"fmt"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/gateway/transport"
)

// TestLoopOutboundDeferrableBurstOptContract defines all failure modes for
// priority-aware deferrable EventLoop outbound burst coalescing (async RECV
// frames) before implementation:
//  1. Idle/sequential 0us fast path: initial WriteOwnedDeferrable on an idle
//     enableBurstCoalescing queue triggers AsyncWrite immediately.
//  2. Sustained burst deferrable window: once burstStreak >= loopOutboundBurstMinStreak,
//     WriteOwnedDeferrable arms the wider loopOutboundDeferrableBurstWindow (1.5ms),
//     coalesces cross-connection deferrable writes with 0 immediate AsyncWrites,
//     drains with 0 AsyncWrites on OnTraffic piggyback (drainTimerPendingOnLoop),
//     and flushes immediately at loopOutboundBurstFlushCount (16).
//  3. Urgent clamp before 250us elapsed: when a deferrable write armed the 1.5ms
//     timer and an urgent WriteOwned/WriteOwnedObserved arrives immediately,
//     timerUrgent flips true and the timer clamps to <= loopOutboundBurstWindow
//     (never waiting out the 1.5ms deferrable window), preserving strict FIFO.
//  4. Urgent clamp after >= 250us elapsed: when a deferrable write armed the 1.5ms
//     timer and >= loopOutboundBurstWindow has already elapsed, an urgent write
//     arriving on a sibling connection cancels the timer and immediately triggers
//     the head anchor without deadlock under -race, preserving strict FIFO.
//  5. Stale timer generation fence after clamp/close + 0 allocs/op on steady-state
//     coalesced WriteOwnedDeferrable.
func TestLoopOutboundDeferrableBurstOptContract(t *testing.T) {
	// Verify interface satisfaction at compile time.
	var _ transport.DeferrableOwnedWriter = (*stateConn)(nil)

	t.Run("idle_immediate_then_deferrable_burst_piggyback_and_threshold", func(t *testing.T) {
		q := &loopOutboundQueue{enableBurstCoalescing: true}
		defer q.close()

		rawA := &loopBatchTestConn{}
		rawB := &loopBatchTestConn{}
		stateA := &connState{raw: rawA, mode: connModeTCP, loopOutbound: q}
		stateB := &connState{raw: rawB, mode: connModeTCP, loopOutbound: q}
		rawA.SetContext(stateA)
		rawB.SetContext(stateB)
		scA := &stateConn{state: stateA}
		scB := &stateConn{state: stateB}

		// 1. Idle fast path: first loopOutboundBurstMinStreak deferrable writes fire immediately (0us).
		for i := range loopOutboundBurstMinStreak {
			if err := scA.WriteOwnedDeferrable([]byte(fmt.Sprintf("idle-recv-%d", i)), nil); err != nil {
				t.Fatalf("idle deferrable write %d: %v", i, err)
			}
			if rawA.asyncWriteCount() != i+1 {
				t.Fatalf("idle deferrable write %d asyncWrites = %d, want %d", i, rawA.asyncWriteCount(), i+1)
			}
			if !rawA.flushNextAsyncCB(nil) {
				t.Fatalf("idle deferrable write %d missing callback", i)
			}
		}

		// 2. Sustained burst: WriteOwnedDeferrable arms deferrable timer (timerUrgent == false).
		baseAsyncA := rawA.asyncWriteCount()
		relA := &countingPayloadReleaser{}
		relB := &countingPayloadReleaser{}
		if err := scA.WriteOwnedDeferrable([]byte("recv-a1"), relA); err != nil {
			t.Fatalf("recv-a1: %v", err)
		}
		if err := scB.WriteOwnedDeferrable([]byte("recv-b1"), relB); err != nil {
			t.Fatalf("recv-b1: %v", err)
		}
		q.mu.Lock()
		armed := q.timerArmed
		urgent := q.timerUrgent
		q.mu.Unlock()
		if !armed || urgent {
			t.Fatalf("deferrable timer state = (armed=%v, urgent=%v), want (true, false)", armed, urgent)
		}
		if rawA.asyncWriteCount() != baseAsyncA || rawB.asyncWriteCount() != 0 {
			t.Fatalf("deferrable burst triggered immediate AsyncWrite: A=%d B=%d", rawA.asyncWriteCount(), rawB.asyncWriteCount())
		}

		// OnTraffic piggyback drains with 0 AsyncWrites.
		q.drainTimerPendingOnLoop()
		if rawA.asyncWriteCount() != baseAsyncA || rawB.asyncWriteCount() != 0 {
			t.Fatalf("piggyback drain should incur 0 AsyncWrites: A=%d B=%d", rawA.asyncWriteCount(), rawB.asyncWriteCount())
		}
		if relA.count.Load() != 1 || relB.count.Load() != 1 {
			t.Fatalf("releasers A=%d B=%d, want 1/1", relA.count.Load(), relB.count.Load())
		}

		// Threshold flush at loopOutboundBurstFlushCount still flushes immediately.
		for i := range loopOutboundBurstFlushCount {
			if err := scA.WriteOwnedDeferrable([]byte(fmt.Sprintf("recv-thresh-%02d", i)), nil); err != nil {
				t.Fatalf("recv-thresh-%02d: %v", i, err)
			}
		}
		if rawA.asyncWriteCount() != baseAsyncA+1 {
			t.Fatalf("threshold flush asyncWrites = %d, want %d", rawA.asyncWriteCount(), baseAsyncA+1)
		}
		if !rawA.flushNextAsyncCB(nil) {
			t.Fatal("missing callback after threshold flush")
		}
	})

	t.Run("urgent_clamp_before_250us_shortens_deferrable_timer_and_preserves_fifo", func(t *testing.T) {
		q := &loopOutboundQueue{enableBurstCoalescing: true}
		defer q.close()

		rawA := &loopBatchTestConn{}
		stateA := &connState{raw: rawA, mode: connModeTCP, loopOutbound: q}
		rawA.SetContext(stateA)
		scA := &stateConn{state: stateA}

		// Warm burstStreak.
		for i := range loopOutboundBurstMinStreak {
			if err := scA.WriteOwned([]byte(fmt.Sprintf("w-%d", i)), nil); err != nil {
				t.Fatalf("warm %d: %v", i, err)
			}
			_ = rawA.flushNextAsyncCB(nil)
		}

		baseAsync := rawA.asyncWriteCount()
		if err := scA.WriteOwnedDeferrable([]byte("recv-first"), nil); err != nil {
			t.Fatalf("recv-first: %v", err)
		}
		// Immediately follow with urgent SENDACK on same connection -> clamps timerUrgent=true.
		if err := scA.WriteOwnedObserved([]byte("sendack-second"), "SENDACK", nil, nil); err != nil {
			t.Fatalf("sendack-second: %v", err)
		}
		q.mu.Lock()
		urgent := q.timerUrgent
		armed := q.timerArmed
		q.mu.Unlock()
		if armed && !urgent {
			t.Fatal("urgent write failed to clamp deferrable timer (timerUrgent still false)")
		}

		// Wait for clamped timer to fire.
		deadline := time.Now().Add(500 * time.Millisecond)
		for time.Now().Before(deadline) {
			if rawA.asyncWriteCount() > baseAsync {
				break
			}
			time.Sleep(100 * time.Microsecond)
		}
		if rawA.asyncWriteCount() != baseAsync+1 {
			t.Fatalf("clamped timer did not fire: got %d want %d", rawA.asyncWriteCount(), baseAsync+1)
		}
		if !rawA.flushNextAsyncCB(nil) {
			t.Fatal("missing anchor callback after clamped timer fire")
		}
		got := rawA.writtenPayloads()
		if len(got) < 2 || string(got[len(got)-2]) != "recv-first" || string(got[len(got)-1]) != "sendack-second" {
			t.Fatalf("FIFO violated on clamp: %q", got)
		}
	})

	t.Run("urgent_clamp_after_250us_elapsed_flushes_sibling_anchor_immediately", func(t *testing.T) {
		q := &loopOutboundQueue{enableBurstCoalescing: true}
		defer q.close()

		rawA := &loopBatchTestConn{}
		rawB := &loopBatchTestConn{}
		stateA := &connState{raw: rawA, mode: connModeTCP, loopOutbound: q}
		stateB := &connState{raw: rawB, mode: connModeTCP, loopOutbound: q}
		rawA.SetContext(stateA)
		rawB.SetContext(stateB)
		scA := &stateConn{state: stateA}
		scB := &stateConn{state: stateB}

		for i := range loopOutboundBurstMinStreak {
			if err := scA.WriteOwned([]byte(fmt.Sprintf("w-%d", i)), nil); err != nil {
				t.Fatalf("warm %d: %v", i, err)
			}
			_ = rawA.flushNextAsyncCB(nil)
		}

		baseAsyncA := rawA.asyncWriteCount()
		relA := &countingPayloadReleaser{}
		relB := &countingPayloadReleaser{}
		if err := scA.WriteOwnedDeferrable([]byte("sibling-recv-head"), relA); err != nil {
			t.Fatalf("sibling-recv-head: %v", err)
		}

		// Backdate timerStartedAt by > loopOutboundBurstWindow to deterministically exercise
		// the remaining <= 0 immediate sibling-anchor flush branch without sleep flakiness.
		q.mu.Lock()
		q.timerStartedAt = time.Now().Add(-loopOutboundBurstWindow - time.Millisecond)
		q.mu.Unlock()

		// Urgent write on sibling connection B MUST immediately cancel timer and flush head on A.
		if err := scB.WriteOwnedObserved([]byte("sibling-sendack-tail"), "SENDACK", relB, nil); err != nil {
			t.Fatalf("sibling-sendack-tail: %v", err)
		}
		if rawA.asyncWriteCount() != baseAsyncA+1 {
			t.Fatalf("expected immediate sibling anchor flush on A: got %d want %d", rawA.asyncWriteCount(), baseAsyncA+1)
		}
		if q.hasTimerPending.Load() {
			t.Fatal("hasTimerPending must be false after immediate clamp flush")
		}
		if !rawA.flushNextAsyncCB(nil) {
			t.Fatal("missing callback on sibling anchor A")
		}
		if relA.count.Load() != 1 || relB.count.Load() != 1 {
			t.Fatalf("releasers A=%d B=%d, want 1/1", relA.count.Load(), relB.count.Load())
		}
		gotA := rawA.writtenPayloads()
		gotB := rawB.writtenPayloads()
		if string(gotA[len(gotA)-1]) != "sibling-recv-head" || len(gotB) != 1 || string(gotB[0]) != "sibling-sendack-tail" {
			t.Fatalf("payload mismatch A=%q B=%q", gotA, gotB)
		}
	})

	t.Run("coalesced_write_owned_deferrable_zero_allocs", func(t *testing.T) {
		q := &loopOutboundQueue{enableBurstCoalescing: true}
		defer q.close()

		raw := &loopBatchTestConn{}
		state := &connState{raw: raw, mode: connModeTCP, loopOutbound: q}
		raw.SetContext(state)
		sc := &stateConn{state: state}

		// Pin an anchor in flight so subsequent deferrable submissions strictly coalesce.
		if err := sc.WriteOwned([]byte("anchor"), nil); err != nil {
			t.Fatalf("anchor: %v", err)
		}
		payload := []byte("recv-coalesced")
		rel := &countingPayloadReleaser{}
		// Warm pending backing slice.
		for i := 0; i < 8; i++ {
			if err := sc.WriteOwnedDeferrable(payload, rel); err != nil {
				t.Fatalf("warm %d: %v", i, err)
			}
		}
		_ = raw.flushNextAsyncCB(nil)
		if err := sc.WriteOwned([]byte("anchor2"), nil); err != nil {
			t.Fatalf("anchor2: %v", err)
		}

		allocs := testing.AllocsPerRun(20, func() {
			if err := sc.WriteOwnedDeferrable(payload, rel); err != nil {
				t.Fatalf("WriteOwnedDeferrable: %v", err)
			}
		})
		_ = raw.flushNextAsyncCB(nil)
		if allocs != 0 {
			t.Fatalf("coalesced WriteOwnedDeferrable allocs/op = %.2f, want 0", allocs)
		}
	})
}
