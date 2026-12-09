package metrics

import (
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type SlotMetrics struct {
	proposalsTotal            *prometheus.CounterVec
	proposalAdmission         *prometheus.CounterVec
	applyDuration             *prometheus.HistogramVec
	applyGap                  *prometheus.GaugeVec
	leaderElections           prometheus.Counter
	leaderChanges             *prometheus.CounterVec
	replicaLag                *prometheus.GaugeVec
	preferredLeaderDecisions  *prometheus.CounterVec
	preferredLeaderStrictWait *prometheus.HistogramVec
	// readBarrierDuration records caller-visible ReadIndex/apply waits by a
	// fixed result label only; per-Slot series would not scale to 256 Slots.
	readBarrierDuration *prometheus.HistogramVec

	seriesMu          sync.RWMutex
	applyGapSeries    map[uint32]prometheus.Gauge
	readBarrierSeries map[string]prometheus.Observer
}

func newSlotMetrics(registry prometheus.Registerer, labels prometheus.Labels) *SlotMetrics {
	m := &SlotMetrics{
		proposalsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_slot_proposals_total",
			Help:        "Total number of slot proposal operations.",
			ConstLabels: labels,
		}, []string{"slot_id"}),
		proposalAdmission: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_slot_proposal_admission_total",
			Help:        "Total Slot proposal admission decisions by class and result.",
			ConstLabels: labels,
		}, []string{"class", "result"}),
		applyDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_slot_apply_duration_seconds",
			Help:        "Slot proposal apply latency in seconds.",
			ConstLabels: labels,
			Buckets:     gatewayFrameDurationBuckets,
		}, []string{"slot_id"}),
		applyGap: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_slot_apply_gap",
			Help:        "Slot committed-to-applied Raft log gap.",
			ConstLabels: labels,
		}, []string{"slot_id"}),
		leaderElections: prometheus.NewCounter(prometheus.CounterOpts{
			Name:        "wukongim_slot_leader_elections_total",
			Help:        "Total number of observed slot leader changes.",
			ConstLabels: labels,
		}),
		leaderChanges: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_slot_leader_changes_total",
			Help:        "Total number of observed slot leader changes grouped by physical slot and cause.",
			ConstLabels: labels,
		}, []string{"slot_id", "cause"}),
		replicaLag: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name:        "wukongim_slot_replica_lag_seconds",
			Help:        "Current Slot replica lag in seconds grouped by physical slot and replica node.",
			ConstLabels: labels,
		}, []string{"slot_id", "replica_node"}),
		preferredLeaderDecisions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_slot_preferred_leader_reconcile_total",
			Help:        "Total steady-state preferred-leader reconciliation decisions.",
			ConstLabels: labels,
		}, []string{"decision"}),
		preferredLeaderStrictWait: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_slot_preferred_leader_strict_wait_duration_seconds",
			Help:        "Strict Slot Raft worker wait duration for preferred-leader reconciliation.",
			ConstLabels: labels,
			Buckets:     gatewayFrameDurationBuckets,
		}, []string{"decision"}),
		readBarrierDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:        "wukongim_slot_read_barrier_duration_seconds",
			Help:        "Slot linearizable read barrier wait (ReadIndex plus durable apply) in seconds by fixed result.",
			ConstLabels: labels,
			Buckets:     gatewayFrameDurationBuckets,
		}, []string{"result"}),
	}

	registry.MustRegister(
		m.proposalsTotal,
		m.proposalAdmission,
		m.applyDuration,
		m.applyGap,
		m.leaderElections,
		m.leaderChanges,
		m.replicaLag,
		m.preferredLeaderDecisions,
		m.preferredLeaderStrictWait,
		m.readBarrierDuration,
	)

	return m
}

// ObservePreferredLeaderDecision records one bounded steady-state placement decision.
func (m *SlotMetrics) ObservePreferredLeaderDecision(decision string) {
	if m == nil {
		return
	}
	m.preferredLeaderDecisions.WithLabelValues(normalizePreferredLeaderDecision(decision)).Inc()
}

// ObservePreferredLeaderStrictWait records one bounded strict Raft-worker wait.
func (m *SlotMetrics) ObservePreferredLeaderStrictWait(decision string, d time.Duration) {
	if m == nil {
		return
	}
	m.preferredLeaderStrictWait.WithLabelValues(normalizePreferredLeaderDecision(decision)).Observe(d.Seconds())
}

func normalizePreferredLeaderDecision(decision string) string {
	switch decision {
	case "active_task", "cooldown", "stale_intent", "voter_mismatch", "joint_config",
		"transfer_in_progress", "preferred_inactive", "preferred_lagging", "transfer_started",
		"timeout", "error", "match":
		return decision
	default:
		return "unknown"
	}
}

// ObserveReadBarrier records one read barrier wait. Unknown results fold into
// "error" so callers cannot create unbounded series.
func (m *SlotMetrics) ObserveReadBarrier(result string, d time.Duration) {
	if m == nil {
		return
	}
	switch result {
	case "ok", "not_leader", "busy", "canceled", "deadline":
	default:
		result = "error"
	}
	if d < 0 {
		d = 0
	}
	m.seriesMu.RLock()
	obs := m.readBarrierSeries[result]
	m.seriesMu.RUnlock()
	if obs == nil {
		m.seriesMu.Lock()
		if m.readBarrierSeries == nil {
			m.readBarrierSeries = make(map[string]prometheus.Observer)
		}
		obs = m.readBarrierSeries[result]
		if obs == nil {
			obs = m.readBarrierDuration.WithLabelValues(result)
			m.readBarrierSeries[result] = obs
		}
		m.seriesMu.Unlock()
	}
	obs.Observe(d.Seconds())
}

func (m *SlotMetrics) ObserveProposal(slotID uint32, dur time.Duration) {
	if m == nil {
		return
	}
	slotLabel := strconv.FormatUint(uint64(slotID), 10)
	m.proposalsTotal.WithLabelValues(slotLabel).Inc()
	m.applyDuration.WithLabelValues(slotLabel).Observe(dur.Seconds())
}

// ObserveProposalAdmission records one Slot proposal admission decision.
func (m *SlotMetrics) ObserveProposalAdmission(class string, result string) {
	if m == nil {
		return
	}
	m.proposalAdmission.WithLabelValues(class, result).Inc()
}

func (m *SlotMetrics) ObserveLeaderChange(slotID uint32) {
	if m == nil {
		return
	}
	m.leaderElections.Inc()
	m.ObserveLeaderChangeCause(slotID, "election")
}

// ObserveLeaderChangeCause records a Slot leader change without affecting the
// legacy election-only aggregate used by the stability monitor.
func (m *SlotMetrics) ObserveLeaderChangeCause(slotID uint32, cause string) {
	if m == nil {
		return
	}
	if cause == "" {
		cause = "unknown"
	}
	m.leaderChanges.WithLabelValues(strconv.FormatUint(uint64(slotID), 10), cause).Inc()
}

// SetApplyGap records the committed-to-applied Raft log gap for one Slot.
func (m *SlotMetrics) SetApplyGap(slotID uint32, gap uint64) {
	if m == nil {
		return
	}
	m.seriesMu.RLock()
	gauge := m.applyGapSeries[slotID]
	m.seriesMu.RUnlock()
	if gauge == nil {
		m.seriesMu.Lock()
		if m.applyGapSeries == nil {
			m.applyGapSeries = make(map[uint32]prometheus.Gauge)
		}
		gauge = m.applyGapSeries[slotID]
		if gauge == nil {
			gauge = m.applyGap.WithLabelValues(strconv.FormatUint(uint64(slotID), 10))
			m.applyGapSeries[slotID] = gauge
		}
		m.seriesMu.Unlock()
	}
	gauge.Set(float64(gap))
}

// SetReplicaLag records the current lag for one bounded Slot replica.
func (m *SlotMetrics) SetReplicaLag(slotID uint32, replicaNode uint64, lag time.Duration) {
	if m == nil {
		return
	}
	m.replicaLag.WithLabelValues(
		strconv.FormatUint(uint64(slotID), 10),
		strconv.FormatUint(replicaNode, 10),
	).Set(lag.Seconds())
}
