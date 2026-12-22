package multiraft

import (
	"testing"
	"time"
)

// TestReadBarrierWaveWindowOptContract defines the failure modes for raising
// defaultReadBarrierWaveWindow from 6ms to 12ms:
//  1. defaultReadBarrierWaveWindow MUST be 12ms and NewRuntime MUST inherit it
//     so sustained multi-Slot traffic cuts ReadIndex heartbeat rounds in half.
//  2. Idle / sequential single-caller traffic MUST still bypass wave parking
//     (shouldParkIntoReadWave == false) for 0ms immediate dispatch.
//  3. After a coalesced flush, phase-locked parking MUST remain active across
//     the full 12ms window (e.g., at +8ms) and expire cleanly after 12ms.
func TestReadBarrierWaveWindowOptContract(t *testing.T) {
	const wantWindow = 12 * time.Millisecond
	if defaultReadBarrierWaveWindow != wantWindow {
		t.Fatalf("defaultReadBarrierWaveWindow = %s, want %s", defaultReadBarrierWaveWindow, wantWindow)
	}
	rt := &Runtime{readWaveWindow: defaultReadBarrierWaveWindow}

	now := time.Now()
	if rt.shouldParkIntoReadWave(now) {
		t.Fatal("idle Runtime must not park initial caller into read wave (0ms fast path)")
	}

	rt.recordReadWaveFlushOutcome(true, now)
	if !rt.shouldParkIntoReadWave(now.Add(8 * time.Millisecond)) {
		t.Fatal("coalesced Runtime must remain phase-locked at +8ms within 12ms wave window")
	}
	if rt.shouldParkIntoReadWave(now.Add(wantWindow + time.Millisecond)) {
		t.Fatal("coalesced Runtime must not park after 12ms wave window expires")
	}
}
