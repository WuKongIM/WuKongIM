package metrics

import "github.com/prometheus/client_golang/prometheus"

// AgentGroupMetrics records bounded low-cardinality metrics for ChannelTypeAgentGroup (12)
// and its derived Thread channels (t1/12/...). Never attach channel_id, uid, or trace_id labels.
type AgentGroupMetrics struct {
	deliveryRecipients  *prometheus.CounterVec
	loopRejections      *prometheus.CounterVec
	loopGuardRebuilds   *prometheus.CounterVec
	streamFinishWakeups *prometheus.CounterVec
}

func newAgentGroupMetrics(registry prometheus.Registerer, labels prometheus.Labels) *AgentGroupMetrics {
	m := &AgentGroupMetrics{
		deliveryRecipients: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_agent_group_delivery_recipients_total",
			Help:        "AgentGroup selective wakeup recipient outcomes by scope and outcome.",
			ConstLabels: labels,
		}, []string{"scope", "outcome"}),
		loopRejections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_agent_group_loop_rejections_total",
			Help:        "AgentGroup anti-loop soft-freeze rejections by scope and reason.",
			ConstLabels: labels,
		}, []string{"scope", "reason"}),
		loopGuardRebuilds: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_agent_group_loop_guard_rebuilds_total",
			Help:        "AgentGroup cold/failover anti-loop tail rebuild attempts by result.",
			ConstLabels: labels,
		}, []string{"result"}),
		streamFinishWakeups: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name:        "wukongim_agent_group_stream_finish_wakeups_total",
			Help:        "AgentGroup stream.finish deferred handoff wakeup outcomes.",
			ConstLabels: labels,
		}, []string{"outcome"}),
	}
	registry.MustRegister(
		m.deliveryRecipients,
		m.loopRejections,
		m.loopGuardRebuilds,
		m.streamFinishWakeups,
	)
	return m
}

// ObserveAgentGroupDeliveryRecipients increments wukongim_agent_group_delivery_recipients_total.
func (m *AgentGroupMetrics) ObserveAgentGroupDeliveryRecipients(scope, outcome string, count int) {
	if m == nil || count <= 0 {
		return
	}
	switch scope {
	case "group", "thread":
	default:
		scope = "group"
	}
	switch outcome {
	case "delivered", "skipped_targeted", "skipped_self_agent", "skipped_non_member":
	default:
		return
	}
	m.deliveryRecipients.WithLabelValues(scope, outcome).Add(float64(count))
}

// ObserveAgentGroupLoopRejection increments wukongim_agent_group_loop_rejections_total.
func (m *AgentGroupMetrics) ObserveAgentGroupLoopRejection(scope, reason string) {
	if m == nil {
		return
	}
	switch scope {
	case "group", "thread":
	default:
		scope = "group"
	}
	switch reason {
	case "consecutive_turns", "hop_depth":
	default:
		reason = "consecutive_turns"
	}
	m.loopRejections.WithLabelValues(scope, reason).Inc()
}

// ObserveAgentGroupLoopGuardRebuild increments wukongim_agent_group_loop_guard_rebuilds_total.
func (m *AgentGroupMetrics) ObserveAgentGroupLoopGuardRebuild(result string) {
	if m == nil {
		return
	}
	if result != "ok" {
		result = "error"
	}
	m.loopGuardRebuilds.WithLabelValues(result).Inc()
}

// ObserveStreamFinishWakeup increments wukongim_agent_group_stream_finish_wakeups_total.
func (m *AgentGroupMetrics) ObserveStreamFinishWakeup(outcome string, count int) {
	if m == nil || count <= 0 {
		return
	}
	switch outcome {
	case "online", "offline", "skipped_error_cancel":
	default:
		return
	}
	m.streamFinishWakeups.WithLabelValues(outcome).Add(float64(count))
}
