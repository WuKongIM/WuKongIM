package agentgroup

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type memberRole uint8

const (
	memberRoleHuman memberRole = 1
	memberRoleAgent memberRole = 2

	maxBitsetBits       = 16_000_000
	maxLatencyReservoir = 200_000
)

// isTargetedAgent reports in O(1) whether agentIdx is selected for msgIdx when
// rotating wakeTargets targets across totalAgents agents.
func isTargetedAgent(msgIdx, agentIdx, totalAgents, wakeTargets int) bool {
	if totalAgents <= 0 || wakeTargets <= 0 || agentIdx < 0 || agentIdx >= totalAgents {
		return false
	}
	if wakeTargets >= totalAgents {
		return true
	}
	start := (msgIdx * wakeTargets) % totalAgents
	dist := (agentIdx - start + totalAgents) % totalAgents
	return dist < wakeTargets
}

// targetAgentIndices returns the exact ordered agent indices woken for msgIdx.
func targetAgentIndices(msgIdx, totalAgents, wakeTargets int) []int {
	if wakeTargets > totalAgents {
		wakeTargets = totalAgents
	}
	out := make([]int, 0, wakeTargets)
	start := (msgIdx * wakeTargets) % totalAgents
	for i := 0; i < wakeTargets; i++ {
		out = append(out, (start+i)%totalAgents)
	}
	return out
}

// senderHumanIndex returns the deterministic human sender index for msgIdx.
func senderHumanIndex(msgIdx, humans int) int {
	if humans <= 1 {
		return 0
	}
	return msgIdx % humans
}

type trackerSnapshot struct {
	ExpectedRecv    int
	DeliveredRecv   int
	DuplicateRecv   int
	UntargetedLeaks int
	RecvP50         time.Duration
	RecvP95         time.Duration
	RecvP99         time.Duration
	RecvMax         time.Duration
}

type phaseTracker struct {
	mode        string
	prefix      string
	humans      int
	agents      int
	wakeTargets int
	messages    int
	totalMember int

	expectedRecv int
	sentAtUnixNS []atomic.Int64
	seenBits     []atomic.Uint64

	delivered atomic.Int64
	duplicate atomic.Int64
	leaks     atomic.Int64

	doneOnce sync.Once
	doneCh   chan struct{}

	latMu     sync.Mutex
	latencies []time.Duration
	latSeen   int64
	latMax    time.Duration
}

func newPhaseTracker(mode, prefix string, humans, agents, wakeTargets, messages int) *phaseTracker {
	recvPerMsg := (humans - 1) + agents
	if mode == ModeSelective {
		recvPerMsg = (humans - 1) + wakeTargets
	}
	totalMembers := humans + agents
	t := &phaseTracker{
		mode:         mode,
		prefix:       prefix,
		humans:       humans,
		agents:       agents,
		wakeTargets:  wakeTargets,
		messages:     messages,
		totalMember:  totalMembers,
		expectedRecv: messages * recvPerMsg,
		sentAtUnixNS: make([]atomic.Int64, messages),
		doneCh:       make(chan struct{}),
		latencies:    make([]time.Duration, 0, min(messages*recvPerMsg, maxLatencyReservoir)),
	}
	if totalBits := int64(messages) * int64(totalMembers); totalBits > 0 && totalBits <= maxBitsetBits {
		t.seenBits = make([]atomic.Uint64, (totalBits+63)/64)
	}
	if t.expectedRecv == 0 {
		t.doneOnce.Do(func() { close(t.doneCh) })
	}
	return t
}

func (t *phaseTracker) recordSent(msgIdx int, ts time.Time) {
	if msgIdx < 0 || msgIdx >= len(t.sentAtUnixNS) {
		return
	}
	t.sentAtUnixNS[msgIdx].Store(ts.UnixNano())
}

func (t *phaseTracker) observeRecv(role memberRole, memberIdx int, clientMsgNo string, recvAt time.Time) {
	if !strings.HasPrefix(clientMsgNo, t.prefix) {
		return
	}
	msgIdx, err := strconv.Atoi(strings.TrimPrefix(clientMsgNo, t.prefix))
	if err != nil || msgIdx < 0 || msgIdx >= t.messages {
		return
	}

	// Sender self-echo check (unexpected on same device; ignore or count as leak if agent).
	if role == memberRoleHuman && memberIdx == senderHumanIndex(msgIdx, t.humans) {
		return
	}
	if role == memberRoleAgent && t.mode == ModeSelective {
		if !isTargetedAgent(msgIdx, memberIdx, t.agents, t.wakeTargets) {
			t.leaks.Add(1)
			return
		}
	}

	globalMemberIdx := memberIdx
	if role == memberRoleAgent {
		globalMemberIdx = t.humans + memberIdx
	}
	if len(t.seenBits) > 0 && globalMemberIdx >= 0 && globalMemberIdx < t.totalMember {
		bit := int64(msgIdx)*int64(t.totalMember) + int64(globalMemberIdx)
		word := bit / 64
		mask := uint64(1) << (uint(bit) % 64)
		for {
			cur := t.seenBits[word].Load()
			if (cur & mask) != 0 {
				t.duplicate.Add(1)
				return
			}
			if t.seenBits[word].CompareAndSwap(cur, cur|mask) {
				break
			}
		}
	}

	if sentNS := t.sentAtUnixNS[msgIdx].Load(); sentNS > 0 {
		dur := time.Duration(recvAt.UnixNano() - sentNS)
		if dur < 0 {
			dur = 0
		}
		t.recordLatency(dur)
	}

	if int(t.delivered.Add(1)) >= t.expectedRecv {
		t.doneOnce.Do(func() { close(t.doneCh) })
	}
}

func (t *phaseTracker) recordLatency(dur time.Duration) {
	t.latMu.Lock()
	defer t.latMu.Unlock()
	t.latSeen++
	if dur > t.latMax {
		t.latMax = dur
	}
	if len(t.latencies) < maxLatencyReservoir {
		t.latencies = append(t.latencies, dur)
		return
	}
	// Deterministic stride overwrite keeps memory strictly bounded on huge fanout runs.
	idx := int(t.latSeen % maxLatencyReservoir)
	t.latencies[idx] = dur
}

func (t *phaseTracker) waitDone(done <-chan struct{}, timeout time.Duration) bool {
	if int(t.delivered.Load()) >= t.expectedRecv {
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-t.doneCh:
		return true
	case <-done:
		return int(t.delivered.Load()) >= t.expectedRecv
	case <-timer.C:
		return int(t.delivered.Load()) >= t.expectedRecv
	}
}

func (t *phaseTracker) snapshot() trackerSnapshot {
	t.latMu.Lock()
	samples := append([]time.Duration(nil), t.latencies...)
	latMax := t.latMax
	t.latMu.Unlock()

	return trackerSnapshot{
		ExpectedRecv:    t.expectedRecv,
		DeliveredRecv:   int(t.delivered.Load()),
		DuplicateRecv:   int(t.duplicate.Load()),
		UntargetedLeaks: int(t.leaks.Load()),
		RecvP50:         percentileDuration(samples, 0.50),
		RecvP95:         percentileDuration(samples, 0.95),
		RecvP99:         percentileDuration(samples, 0.99),
		RecvMax:         latMax,
	}
}

func percentileDuration(samples []time.Duration, p float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}
	cp := append([]time.Duration(nil), samples...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	if p <= 0 {
		return cp[0]
	}
	if p >= 1 {
		return cp[len(cp)-1]
	}
	idx := int(float64(len(cp)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

// GateResult records one hard correctness invariant for a benchmark phase or run.
type GateResult struct {
	// Name is the stable machine-readable gate identifier.
	Name string `json:"name"`
	// Passed reports whether observed satisfies the gate contract.
	Passed bool `json:"passed"`
	// Expected is the target value for this invariant.
	Expected float64 `json:"expected"`
	// Observed is the measured value.
	Observed float64 `json:"observed"`
	// Detail briefly explains the invariant.
	Detail string `json:"detail"`
}

func evaluatePhaseGates(phase PhaseResult, shape Shape) []GateResult {
	gates := []GateResult{
		newGate("send_errors_zero", 0, float64(phase.SendErrors), "all JSON-RPC sends must succeed with reason_code=1"),
		newGate("delivery_complete", float64(phase.ExpectedRecv), float64(phase.DeliveredRecv), "every expected subscriber must receive every measured message"),
		newGate("duplicate_recv_zero", 0, float64(phase.DuplicateRecv), "subscribers must not receive duplicate deliveries"),
	}
	if phase.Mode == ModeSelective {
		gates = append(gates, newGate("untargeted_leaks_zero", 0, float64(phase.UntargetedLeaks), "untargeted agents must receive zero messages in selective mode"))
	}
	if phase.MetricsAvailable {
		wantDelivered := float64(shape.ExpectedBroadcastServerDelivered)
		wantSkipped := float64(shape.ExpectedBroadcastServerSkippedTargeted)
		if phase.Mode == ModeSelective {
			wantDelivered = float64(shape.ExpectedSelectiveServerDelivered)
			wantSkipped = float64(shape.ExpectedSelectiveServerSkippedTargeted)
		}
		gates = append(gates,
			newGate("server_delivered_matches", wantDelivered, phase.ServerMetrics.DeliveryRecipientsDelivered, "Prometheus delivered recipient delta must match theoretical phase fanout"),
			newGate("server_skipped_targeted_matches", wantSkipped, phase.ServerMetrics.DeliveryRecipientsSkippedTargeted, "Prometheus skipped_targeted delta must match untargeted agent count"),
			newGate("server_loop_rejections_zero", 0, phase.ServerMetrics.LoopRejections, "human-driven benchmark sends must trigger zero anti-loop rejections"),
		)
	}
	return gates
}

func newGate(name string, expected, observed float64, detail string) GateResult {
	return GateResult{
		Name:     name,
		Passed:   expected == observed,
		Expected: expected,
		Observed: observed,
		Detail:   detail,
	}
}

func gatesPassed(gates []GateResult) bool {
	for _, g := range gates {
		if !g.Passed {
			return false
		}
	}
	return true
}

func prefixGates(prefix string, gates []GateResult) []GateResult {
	out := make([]GateResult, 0, len(gates))
	for _, g := range gates {
		g.Name = fmt.Sprintf("%s.%s", prefix, g.Name)
		out = append(out, g)
	}
	return out
}
