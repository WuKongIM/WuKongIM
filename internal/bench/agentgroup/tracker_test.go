package agentgroup

import (
	"testing"
	"time"
)

func TestIsTargetedAgentWrapAround(t *testing.T) {
	// 5 agents, waking 2 per message:
	// msg 0 -> agents 0, 1
	// msg 1 -> agents 2, 3
	// msg 2 -> agents 4, 0 (wrap around)
	want := [][]bool{
		{true, true, false, false, false},
		{false, false, true, true, false},
		{true, false, false, false, true},
	}
	for msgIdx, row := range want {
		for agentIdx, expected := range row {
			if got := isTargetedAgent(msgIdx, agentIdx, 5, 2); got != expected {
				t.Fatalf("isTargetedAgent(msg=%d, agent=%d, A=5, K=2) = %v, want %v", msgIdx, agentIdx, got, expected)
			}
		}
	}
}

func TestPhaseTrackerDetectsUntargetedLeakAndFailsGate(t *testing.T) {
	tracker := newPhaseTracker(ModeSelective, "m-sel-", 3, 5, 1, 2)
	now := time.Now()
	tracker.recordSent(0, now)
	tracker.recordSent(1, now)

	// Message 0: sender is human 0; expected recipients are human 1, human 2, agent 0.
	tracker.observeRecv(memberRoleHuman, 1, "m-sel-0", now.Add(time.Millisecond))
	tracker.observeRecv(memberRoleHuman, 2, "m-sel-0", now.Add(2*time.Millisecond))
	tracker.observeRecv(memberRoleAgent, 0, "m-sel-0", now.Add(3*time.Millisecond))
	// Untargeted leak: agent 3 should NOT receive message 0.
	tracker.observeRecv(memberRoleAgent, 3, "m-sel-0", now.Add(4*time.Millisecond))

	// Warmup frame must be ignored by measured counters.
	tracker.observeRecv(memberRoleAgent, 4, "warm-sel-0", now.Add(5*time.Millisecond))

	// Message 1: sender is human 1; expected recipients are human 0, human 2, agent 1.
	tracker.observeRecv(memberRoleHuman, 0, "m-sel-1", now.Add(time.Millisecond))
	tracker.observeRecv(memberRoleHuman, 2, "m-sel-1", now.Add(2*time.Millisecond))
	tracker.observeRecv(memberRoleAgent, 1, "m-sel-1", now.Add(3*time.Millisecond))

	snap := tracker.snapshot()
	if snap.DeliveredRecv != 6 {
		t.Fatalf("DeliveredRecv = %d, want 6", snap.DeliveredRecv)
	}
	if snap.ExpectedRecv != 6 {
		t.Fatalf("ExpectedRecv = %d, want 6", snap.ExpectedRecv)
	}
	if snap.UntargetedLeaks != 1 {
		t.Fatalf("UntargetedLeaks = %d, want 1", snap.UntargetedLeaks)
	}

	phase := PhaseResult{
		Mode:            ModeSelective,
		MessagesSent:    2,
		SendOK:          2,
		ExpectedRecv:    snap.ExpectedRecv,
		DeliveredRecv:   snap.DeliveredRecv,
		UntargetedLeaks: snap.UntargetedLeaks,
	}
	gates := evaluatePhaseGates(phase, Shape{
		Humans:      3,
		Agents:      5,
		WakeTargets: 1,
		Messages:    2,
	})
	if gatesPassed(gates) {
		t.Fatalf("expected gates to fail when untargeted_leaks > 0, gates=%+v", gates)
	}
	var leakGate *GateResult
	for i := range gates {
		if gates[i].Name == "untargeted_leaks_zero" {
			leakGate = &gates[i]
			break
		}
	}
	if leakGate == nil || leakGate.Passed {
		t.Fatalf("expected untargeted_leaks_zero gate to fail, got %+v", leakGate)
	}
}

func TestPhaseTrackerDetectsDuplicatesAndMissingDelivery(t *testing.T) {
	tracker := newPhaseTracker(ModeBroadcast, "m-bcast-", 2, 3, 1, 1)
	now := time.Now()
	tracker.recordSent(0, now)

	// Expected: human 1 + agents 0, 1, 2 (4 total). Deliver agent 0 twice and omit agent 2.
	tracker.observeRecv(memberRoleHuman, 1, "m-bcast-0", now.Add(time.Millisecond))
	tracker.observeRecv(memberRoleAgent, 0, "m-bcast-0", now.Add(2*time.Millisecond))
	tracker.observeRecv(memberRoleAgent, 0, "m-bcast-0", now.Add(3*time.Millisecond))
	tracker.observeRecv(memberRoleAgent, 1, "m-bcast-0", now.Add(4*time.Millisecond))

	snap := tracker.snapshot()
	if snap.ExpectedRecv != 4 {
		t.Fatalf("ExpectedRecv = %d, want 4", snap.ExpectedRecv)
	}
	if snap.DeliveredRecv != 3 {
		t.Fatalf("DeliveredRecv = %d, want 3 unique deliveries", snap.DeliveredRecv)
	}
	if snap.DuplicateRecv != 1 {
		t.Fatalf("DuplicateRecv = %d, want 1", snap.DuplicateRecv)
	}

	phase := PhaseResult{
		Mode:          ModeBroadcast,
		MessagesSent:  1,
		SendOK:        1,
		ExpectedRecv:  snap.ExpectedRecv,
		DeliveredRecv: snap.DeliveredRecv,
		DuplicateRecv: snap.DuplicateRecv,
	}
	gates := evaluatePhaseGates(phase, Shape{
		Humans:      2,
		Agents:      3,
		WakeTargets: 1,
		Messages:    1,
	})
	if gatesPassed(gates) {
		t.Fatalf("expected delivery_complete gate to fail when delivered < expected, gates=%+v", gates)
	}
}
