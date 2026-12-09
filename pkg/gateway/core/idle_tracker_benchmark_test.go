package core

import (
	"testing"
	"time"
)

func TestIdleTrackerZeroValueUntrackedAndRetrack(t *testing.T) {
	tracker := newIdleTracker(10 * time.Millisecond)
	now := time.Unix(500, 0)

	// Removing an untracked zero-value sessionState must be a safe no-op.
	untracked := &sessionState{}
	tracker.remove(untracked)
	if tracker.len() != 0 {
		t.Fatalf("tracker len = %d, want 0", tracker.len())
	}

	states := make([]*sessionState, 256)
	for i := range states {
		states[i] = testIdleSessionState()
		tracker.touch(states[i], now.Add(time.Duration(256-i)*time.Millisecond))
	}
	if tracker.len() != len(states) {
		t.Fatalf("tracker len = %d, want %d", tracker.len(), len(states))
	}

	// Remove odd entries, re-touch half of them, and verify exact expiration ordering.
	for i := 1; i < len(states); i += 2 {
		tracker.remove(states[i])
	}
	if tracker.len() != len(states)/2 {
		t.Fatalf("tracker len after odd removals = %d, want %d", tracker.len(), len(states)/2)
	}
	for i := 1; i < len(states); i += 4 {
		tracker.touch(states[i], now)
	}
	expectedRemaining := len(states)/2 + len(states)/4
	if tracker.len() != expectedRemaining {
		t.Fatalf("tracker len after re-touch = %d, want %d", tracker.len(), expectedRemaining)
	}

	expired := tracker.popExpired(now.Add(10 * time.Millisecond))
	if len(expired) != len(states)/4 {
		t.Fatalf("popExpired() = %d, want %d", len(expired), len(states)/4)
	}
	if tracker.len() != len(states)/2 {
		t.Fatalf("tracker len after popExpired = %d, want %d", tracker.len(), len(states)/2)
	}
}

func BenchmarkIdleTrackerTouch(b *testing.B) {
	const count = 10_000
	tracker := newIdleTracker(3 * time.Minute)
	base := time.Unix(1_000, 0)
	states := make([]*sessionState, count)
	for i := range states {
		states[i] = testIdleSessionState()
		tracker.touch(states[i], base.Add(time.Duration(i)*time.Microsecond))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tracker.touch(states[i%count], base.Add(time.Duration(count+i)*time.Microsecond))
	}
}
