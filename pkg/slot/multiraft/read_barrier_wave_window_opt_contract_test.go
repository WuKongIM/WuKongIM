package multiraft

import (
	"testing"
	"time"
)

// TestReadBarrierWaveWindowOptContract defines the failure modes for keeping
// defaultReadBarrierWaveWindow bounded at 4ms for low-latency synchronized
// cross-Slot ReadBarrier coalescing:
//  1. defaultReadBarrierWaveWindow MUST be 4ms and NewRuntime MUST inherit it
//     so sustained multi-Slot traffic coalesces concurrent readers without
//     inflating steady-state SENDACK P50 latency.
//  2. Idle / sequential single-caller traffic MUST still bypass wave parking
//     (shouldParkIntoReadWave == false) for 0ms immediate dispatch.
//  3. After a coalesced flush, phase-locked parking MUST remain active across
//     the 4ms window (e.g., at +2ms) and expire cleanly after 4ms.
func TestReadBarrierWaveWindowOptContract(t *testing.T) {
	const wantWindow = 4 * time.Millisecond
	if defaultReadBarrierWaveWindow != wantWindow {
		t.Fatalf("defaultReadBarrierWaveWindow = %s, want %s", defaultReadBarrierWaveWindow, wantWindow)
	}
	rt := &Runtime{readWaveWindow: defaultReadBarrierWaveWindow}

	now := time.Now()
	if rt.shouldParkIntoReadWave(now) {
		t.Fatal("idle Runtime must not park initial caller into read wave (0ms fast path)")
	}

	rt.recordReadWaveFlushOutcome(true, now)
	if !rt.shouldParkIntoReadWave(now.Add(2 * time.Millisecond)) {
		t.Fatal("coalesced Runtime must remain phase-locked at +2ms within 4ms wave window")
	}
	if rt.shouldParkIntoReadWave(now.Add(wantWindow + time.Millisecond)) {
		t.Fatal("coalesced Runtime must not park after 4ms wave window expires")
	}
}
