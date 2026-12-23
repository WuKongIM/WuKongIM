package multiraft

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.etcd.io/raft/v3/raftpb"
)

// TestReadBarrierWaveWindowOptContract defines the failure modes for keeping
// defaultReadBarrierWaveWindow bounded at 4ms while retaining sustained
// phase-locked cross-Slot coalescing across upstream 5ms cohort cadences:
//  1. defaultReadBarrierWaveWindow MUST be 4ms and idle/sequential single-caller
//     traffic MUST still bypass wave parking (shouldParkIntoReadWave == false).
//  2. After a coalesced flush, phase-locked parking MUST remain active across
//     upstream 5ms sendPermissionCohortWindow gaps (up to readWaveIdleGraceMultiplier
//     * 4ms = 12ms) and expire cleanly past 12ms.
//  3. Two consecutive non-coalesced flushes MUST immediately exit paced mode
//     and clear readWaveIdleExpireAt.
//  4. Arming a new wave close to readWaveNextEligibleAt via registerReadWaveSlot
//     or shouldHoldReadWave MUST enforce a readWaveWindow/2 (2ms) minimum
//     collection floor instead of arming a sub-millisecond stub wave, while
//     preserving readWaveNextEligibleAt when > readWaveWindow/2 remains and
//     using full readWaveWindow when past readWaveNextEligibleAt.
//  5. Sustained staggered 5ms multi-source ReadBarriers across 4 leader Slots
//     MUST stay coalesced onto synchronized 4ms waves.
func TestReadBarrierWaveWindowOptContract(t *testing.T) {
	const wantWindow = 4 * time.Millisecond
	if defaultReadBarrierWaveWindow != wantWindow {
		t.Fatalf("defaultReadBarrierWaveWindow = %s, want %s", defaultReadBarrierWaveWindow, wantWindow)
	}
	if readWaveIdleGraceMultiplier != 3 {
		t.Fatalf("readWaveIdleGraceMultiplier = %d, want 3", readWaveIdleGraceMultiplier)
	}

	t.Run("phase_lock_spans_5ms_cohort_gap_and_expires_after_idle_grace", func(t *testing.T) {
		rt := &Runtime{readWaveWindow: defaultReadBarrierWaveWindow}

		now := time.Now()
		if rt.shouldParkIntoReadWave(now) {
			t.Fatal("idle Runtime must not park initial caller into read wave (0ms fast path)")
		}

		rt.recordReadWaveFlushOutcome(true, now)
		for _, offset := range []time.Duration{2 * time.Millisecond, 5 * time.Millisecond, 10 * time.Millisecond} {
			if !rt.shouldParkIntoReadWave(now.Add(offset)) {
				t.Fatalf("coalesced Runtime must remain phase-locked at +%v within %v idle grace", offset, readWaveIdleGraceMultiplier*wantWindow)
			}
		}
		if rt.shouldParkIntoReadWave(now.Add(readWaveIdleGraceMultiplier*wantWindow + time.Millisecond)) {
			t.Fatalf("coalesced Runtime must expire past %v idle grace", readWaveIdleGraceMultiplier*wantWindow)
		}
	})

	t.Run("two_non_coalesced_flushes_immediately_exit_and_clear_idle_grace", func(t *testing.T) {
		rt := &Runtime{readWaveWindow: defaultReadBarrierWaveWindow}
		now := time.Now()
		rt.recordReadWaveFlushOutcome(true, now)
		rt.recordReadWaveFlushOutcome(false, now.Add(4*time.Millisecond))
		if !rt.shouldParkIntoReadWave(now.Add(6 * time.Millisecond)) {
			t.Fatal("single non-coalesced dip must remain warm under hysteresis")
		}
		exitAt := now.Add(8 * time.Millisecond)
		rt.recordReadWaveFlushOutcome(false, exitAt)
		if rt.shouldParkIntoReadWave(exitAt.Add(time.Millisecond)) {
			t.Fatal("two consecutive non-coalesced flushes must immediately exit paced mode")
		}
		if !rt.readWaveIdleExpireAt.IsZero() {
			t.Fatalf("readWaveIdleExpireAt = %v after exiting paced mode, want zero", rt.readWaveIdleExpireAt)
		}
	})

	t.Run("minimum_half_window_collection_floor_on_register_and_hold", func(t *testing.T) {
		rt := &Runtime{
			readWaveWindow:  wantWindow,
			readWaveWake:    make(chan struct{}, 1),
			readWaveFlushCh: make(chan struct{}, 1),
		}
		g := &slot{id: 1, runtime: rt}
		flushAt := time.Now()
		rt.recordReadWaveFlushOutcome(true, flushAt)

		// Case A: +3.5ms after flush (only 0.5ms left before nextEligibleAt) -> enforce +2ms floor.
		lateNow := flushAt.Add(3500 * time.Microsecond)
		rt.registerReadWaveSlot(g, lateNow, 1)
		armed, _, dl := rt.readWaveTimerState()
		if !armed {
			t.Fatal("registerReadWaveSlot did not arm wave")
		}
		if wantMin := lateNow.Add(wantWindow / 2); dl.Before(wantMin) {
			t.Fatalf("late arrival deadline = +%v, want >= +%v (half-window floor)", dl.Sub(lateNow), wantWindow/2)
		}

		// Reset armed state for Case B: +1ms after flush (3ms left > 2ms floor) -> keep nextEligibleAt (+3ms).
		rt.readWaveMu.Lock()
		rt.readWaveArmed = false
		rt.readWaveSlots = rt.readWaveSlots[:0]
		rt.readWaveMu.Unlock()
		earlyNow := flushAt.Add(time.Millisecond)
		rt.registerReadWaveSlot(g, earlyNow, 1)
		_, _, dlEarly := rt.readWaveTimerState()
		wantNext := flushAt.Add(wantWindow)
		if !dlEarly.Equal(wantNext) {
			t.Fatalf("early arrival deadline = +%v from flush, want +%v (nextEligibleAt)", dlEarly.Sub(flushAt), wantWindow)
		}

		// Case C: +6ms after flush (past nextEligibleAt, inside 12ms idle grace) -> full 4ms window.
		rt.readWaveMu.Lock()
		rt.readWaveArmed = false
		rt.readWaveSlots = rt.readWaveSlots[:0]
		rt.readWaveMu.Unlock()
		gapNow := flushAt.Add(6 * time.Millisecond)
		rt.registerReadWaveSlot(g, gapNow, 1)
		_, _, dlGap := rt.readWaveTimerState()
		if wantFull := gapNow.Add(wantWindow); !dlGap.Equal(wantFull) {
			t.Fatalf("post-nextEligibleAt arrival deadline = +%v, want +%v (full wave window)", dlGap.Sub(gapNow), wantWindow)
		}

		// Case D: shouldHoldReadWave enforces the same half-window floor when re-arming.
		rt.readWaveMu.Lock()
		rt.readWaveArmed = false
		rt.readWaveSlots = rt.readWaveSlots[:0]
		now2 := time.Now()
		rt.readWaveLastCoalesced = true
		rt.readWaveNextEligibleAt = now2.Add(400 * time.Microsecond)
		rt.readWaveIdleExpireAt = now2.Add(readWaveIdleGraceMultiplier * wantWindow)
		rt.readWaveMu.Unlock()
		if !rt.shouldHoldReadWave(g, 1, time.Time{}) {
			t.Fatal("shouldHoldReadWave = false inside idle grace, want true")
		}
		_, _, dlHold := rt.readWaveTimerState()
		if rem := time.Until(dlHold); rem < time.Millisecond {
			t.Fatalf("shouldHoldReadWave armed stub deadline %v (< 1ms), expected >= half-window floor (2ms)", rem)
		}
	})

	t.Run("coalesces_staggered_5ms_cohort_cadence_across_slots", func(t *testing.T) {
		nodes := []NodeID{1, 2, 3}
		c := newMultiSlotBatchTestCluster(t, nodes)
		slots := []SlotID{1, 2, 3, 4}
		for _, id := range slots {
			c.bootstrapSlot(t, id, 1, nodes)
		}
		c.waitSlotsIdle(t, slots)
		// Scale window and cadence proportionally (5x) to preserve the exact 1.25x
		// cadence-to-window ratio (5ms/4ms) and 3x idle grace while remaining
		// immune to ordinary 2-vCPU CI runner scheduling pauses.
		const testWindow = 20 * time.Millisecond
		c.runtimes[1].setReadBarrierWaveWindowForTest(testWindow)
		c.resetRecordings(true)

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Seed phase-lock via one overlapping pair, then run 3 staggered 1.25x-window
		// multi-Slot callers (mirroring 3 peer sendPermissionCohorts).
		var (
			wg        sync.WaitGroup
			envelopes atomic.Int64
			errCh     = make(chan error, 16)
			stopAt    = time.Now().Add(450 * time.Millisecond)
		)
		const callers = 3
		for i := 0; i < callers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				// Initial simultaneous burst seeds coalesced mode, then stagger across 25ms cycles.
				for iter := 0; time.Now().Before(stopAt); iter++ {
					errs := c.runtimes[1].ReadBarriers(ctx, slots)
					for _, err := range errs {
						if err != nil {
							select {
							case errCh <- err:
							default:
							}
							return
						}
					}
					envelopes.Add(1)
					if iter == 0 && idx > 0 {
						time.Sleep(time.Duration(idx) * 6 * time.Millisecond)
					} else {
						time.Sleep(25 * time.Millisecond)
					}
				}
			}(i)
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Fatalf("staggered ReadBarriers error: %v", err)
		}

		totalEnvelopes := envelopes.Load()
		if totalEnvelopes < 20 {
			t.Fatalf("too few envelopes (%d) to validate staggered coalescing", totalEnvelopes)
		}
		recs := c.sendRecords(1)
		hbRounds := 0
		for _, rec := range recs {
			seenSlots := make(map[SlotID]struct{})
			for _, env := range rec.envelopes {
				if env.Message.Type == raftpb.MsgHeartbeat && len(env.Message.Context) > 0 {
					seenSlots[env.SlotID] = struct{}{}
				}
			}
			hbRounds += len(seenSlots)
		}
		// Without phase-lock across 5ms cohort gaps, hbRounds ~= totalEnvelopes*4.
		// With sustained 4ms phase-lock, hbRounds must stay materially below uncoalesced ops.
		totalSlotOps := int(totalEnvelopes) * len(slots)
		if hbRounds*10 >= totalSlotOps*8 {
			t.Fatalf("hbRounds = %d for %d slot-ops (%d envelopes), expected sustained coalescing across 5ms cohort gaps (< 80%%)", hbRounds, totalSlotOps, totalEnvelopes)
		}
	})
}
