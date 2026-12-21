package multiraft

import (
	"testing"
	"time"
)

// TestReadBarrierWaveHysteresisOptContract defines all failure modes for
// synchronized cross-Slot ReadBarrier wave hysteresis:
//  1. Once sustained concurrency achieves a coalesced wave (readWaveLastCoalesced=true),
//     a single Poisson 1-envelope wave dip MUST NOT drop phase-locking so the
//     next arrival within readWaveWindow stays paced instead of firing an
//     uncoalesced immediate ReadIndex round.
//  2. Two consecutive non-coalesced waves MUST drop readWaveLastCoalesced back
//     to false so idle / sequential callers return to the 0ms immediate fast path.
//  3. A subsequent coalesced wave resets the quiet streak back to zero.
func TestReadBarrierWaveHysteresisOptContract(t *testing.T) {
	rt := &Runtime{
		readWaveWindow: 6 * time.Millisecond,
	}

	now := time.Now()
	// Enter coalesced mode.
	rt.recordReadWaveFlushOutcome(true, now)
	if !rt.shouldParkIntoReadWave(now.Add(2 * time.Millisecond)) {
		t.Fatalf("after coalesced flush, shouldParkIntoReadWave = false, want true")
	}

	// Single non-coalesced wave dip (e.g., Poisson 1-envelope wave) must keep
	// phase-locking warm across one quiet flush.
	dipAt := now.Add(6 * time.Millisecond)
	rt.recordReadWaveFlushOutcome(false, dipAt)
	if !rt.shouldParkIntoReadWave(dipAt.Add(2 * time.Millisecond)) {
		t.Fatalf("after 1 non-coalesced dip, shouldParkIntoReadWave = false, want true (hysteresis)")
	}

	// A coalesced flush resets the quiet streak so another single dip stays warm.
	reCoalesceAt := dipAt.Add(6 * time.Millisecond)
	rt.recordReadWaveFlushOutcome(true, reCoalesceAt)
	dip2At := reCoalesceAt.Add(6 * time.Millisecond)
	rt.recordReadWaveFlushOutcome(false, dip2At)
	if !rt.shouldParkIntoReadWave(dip2At.Add(2 * time.Millisecond)) {
		t.Fatalf("after reset + 1 dip, shouldParkIntoReadWave = false, want true")
	}

	// Two consecutive non-coalesced flushes MUST exit paced mode back to 0ms fast path.
	dip3At := dip2At.Add(6 * time.Millisecond)
	rt.recordReadWaveFlushOutcome(false, dip3At)
	if rt.shouldParkIntoReadWave(dip3At.Add(2 * time.Millisecond)) {
		t.Fatalf("after 2 consecutive non-coalesced flushes, shouldParkIntoReadWave = true, want false")
	}
}
