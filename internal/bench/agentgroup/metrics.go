package agentgroup

import (
	"math"

	benchmetrics "github.com/WuKongIM/WuKongIM/internal/bench/metrics"
)

// AgentGroupMetricsDelta summarizes server-side AgentGroup and Go allocator deltas across one phase.
type AgentGroupMetricsDelta struct {
	// DeliveryRecipientsDelivered is the delta of wukongim_agent_group_delivery_recipients_total{scope="group",outcome="delivered"}.
	DeliveryRecipientsDelivered float64 `json:"delivery_recipients_delivered"`
	// DeliveryRecipientsSkippedTargeted is the delta of wukongim_agent_group_delivery_recipients_total{scope="group",outcome="skipped_targeted"}.
	DeliveryRecipientsSkippedTargeted float64 `json:"delivery_recipients_skipped_targeted"`
	// DeliveryRecipientsSkippedSelfAgent is the delta of outcome="skipped_self_agent".
	DeliveryRecipientsSkippedSelfAgent float64 `json:"delivery_recipients_skipped_self_agent"`
	// DeliveryRecipientsSkippedNonMember is the delta of outcome="skipped_non_member".
	DeliveryRecipientsSkippedNonMember float64 `json:"delivery_recipients_skipped_non_member"`
	// LoopRejections is the delta of wukongim_agent_group_loop_rejections_total across all reasons.
	LoopRejections float64 `json:"loop_rejections"`
	// StreamFinishWakeups is the delta of wukongim_agent_group_stream_finish_wakeups_total.
	StreamFinishWakeups float64 `json:"stream_finish_wakeups"`
	// GoAllocBytesTotal is the aggregated server go_memstats_alloc_bytes_total delta across target nodes.
	GoAllocBytesTotal float64 `json:"go_alloc_bytes_total"`
	// AllocBytesPerMsg is GoAllocBytesTotal divided by the number of messages sent.
	AllocBytesPerMsg float64 `json:"alloc_bytes_per_msg"`
	// GoMallocsTotal is the aggregated server go_memstats_mallocs_total delta across target nodes.
	GoMallocsTotal float64 `json:"go_mallocs_total"`
	// MallocsPerMsg is GoMallocsTotal divided by the number of messages sent.
	MallocsPerMsg float64 `json:"mallocs_per_msg"`
	// GoGCCompleted is the aggregated delta of go_gc_duration_seconds_count across target nodes.
	GoGCCompleted float64 `json:"go_gc_completed"`
	// GoHeapAllocBytesAfter is the sum of go_memstats_heap_alloc_bytes across target nodes after the phase.
	GoHeapAllocBytesAfter float64 `json:"go_heap_alloc_bytes_after"`
}

// ComparisonSummary quantifies Selective Wakeup savings relative to Broadcast.
type ComparisonSummary struct {
	// RecvPerMessageSelective is observed client recv frames per message in selective mode.
	RecvPerMessageSelective float64 `json:"recv_per_message_selective"`
	// RecvPerMessageBroadcast is observed client recv frames per message in broadcast mode.
	RecvPerMessageBroadcast float64 `json:"recv_per_message_broadcast"`
	// FanoutReductionPct is percentage reduction in client recv fanout from broadcast to selective.
	FanoutReductionPct float64 `json:"fanout_reduction_pct"`
	// DeliveredRecvReductionRatio is broadcast recv/msg divided by selective recv/msg.
	DeliveredRecvReductionRatio float64 `json:"delivered_recv_reduction_ratio"`
	// SendP99ReductionPct is percentage reduction in send ACK p99 latency from broadcast to selective.
	SendP99ReductionPct float64 `json:"send_p99_reduction_pct"`
	// RecvP99ReductionPct is percentage reduction in end-to-end delivery p99 latency from broadcast to selective.
	RecvP99ReductionPct float64 `json:"recv_p99_reduction_pct"`
	// ThroughputSpeedup is selective achieved QPS divided by broadcast achieved QPS.
	ThroughputSpeedup float64 `json:"throughput_speedup"`
	// ServerDeliveredReductionPct is percentage reduction in server delivered recipients.
	ServerDeliveredReductionPct float64 `json:"server_delivered_reduction_pct"`
	// ServerAllocBytesPerMsgReductionPct is percentage reduction in server Go allocated bytes per message.
	ServerAllocBytesPerMsgReductionPct float64 `json:"server_alloc_bytes_per_msg_reduction_pct"`
	// ServerMallocsPerMsgReductionPct is percentage reduction in server Go mallocs per message.
	ServerMallocsPerMsgReductionPct float64 `json:"server_mallocs_per_msg_reduction_pct"`
}

// AnalyzePrometheusDelta computes aggregated multi-node deltas between before and after scrapes.
func AnalyzePrometheusDelta(before, after benchmetrics.PrometheusSnapshot, messages int) AgentGroupMetricsDelta {
	delta := AgentGroupMetricsDelta{
		DeliveryRecipientsDelivered:        counterDelta(before, after, "wukongim_agent_group_delivery_recipients_total", map[string]string{"scope": "group", "outcome": "delivered"}),
		DeliveryRecipientsSkippedTargeted:  counterDelta(before, after, "wukongim_agent_group_delivery_recipients_total", map[string]string{"scope": "group", "outcome": "skipped_targeted"}),
		DeliveryRecipientsSkippedSelfAgent: counterDelta(before, after, "wukongim_agent_group_delivery_recipients_total", map[string]string{"scope": "group", "outcome": "skipped_self_agent"}),
		DeliveryRecipientsSkippedNonMember: counterDelta(before, after, "wukongim_agent_group_delivery_recipients_total", map[string]string{"scope": "group", "outcome": "skipped_non_member"}),
		LoopRejections:                     counterDelta(before, after, "wukongim_agent_group_loop_rejections_total", nil),
		StreamFinishWakeups:                counterDelta(before, after, "wukongim_agent_group_stream_finish_wakeups_total", nil),
		GoAllocBytesTotal:                  counterDelta(before, after, "go_memstats_alloc_bytes_total", nil),
		GoMallocsTotal:                     counterDelta(before, after, "go_memstats_mallocs_total", nil),
		GoGCCompleted:                      counterDelta(before, after, "go_gc_duration_seconds_count", nil),
		GoHeapAllocBytesAfter:              sumMatchingSamples(after, "go_memstats_heap_alloc_bytes", nil),
	}
	if messages > 0 {
		delta.AllocBytesPerMsg = delta.GoAllocBytesTotal / float64(messages)
		delta.MallocsPerMsg = delta.GoMallocsTotal / float64(messages)
	}
	return delta
}

// ComputeComparison builds side-by-side reduction and speedup figures from selective and broadcast phases.
func ComputeComparison(selective, broadcast PhaseResult) ComparisonSummary {
	cmp := ComparisonSummary{
		RecvPerMessageSelective: selective.RecvPerMessage,
		RecvPerMessageBroadcast: broadcast.RecvPerMessage,
		FanoutReductionPct:      reductionPct(selective.RecvPerMessage, broadcast.RecvPerMessage),
		SendP99ReductionPct:     reductionPct(float64(selective.SendP99), float64(broadcast.SendP99)),
		RecvP99ReductionPct:     reductionPct(float64(selective.RecvP99), float64(broadcast.RecvP99)),
	}
	if selective.RecvPerMessage > 0 && broadcast.RecvPerMessage > 0 {
		cmp.DeliveredRecvReductionRatio = broadcast.RecvPerMessage / selective.RecvPerMessage
	}
	if broadcast.AchievedQPS > 0 && selective.AchievedQPS > 0 {
		cmp.ThroughputSpeedup = selective.AchievedQPS / broadcast.AchievedQPS
	}
	if selective.MetricsAvailable && broadcast.MetricsAvailable {
		cmp.ServerDeliveredReductionPct = reductionPct(
			selective.ServerMetrics.DeliveryRecipientsDelivered,
			broadcast.ServerMetrics.DeliveryRecipientsDelivered,
		)
		cmp.ServerAllocBytesPerMsgReductionPct = reductionPct(
			selective.ServerMetrics.AllocBytesPerMsg,
			broadcast.ServerMetrics.AllocBytesPerMsg,
		)
		cmp.ServerMallocsPerMsgReductionPct = reductionPct(
			selective.ServerMetrics.MallocsPerMsg,
			broadcast.ServerMetrics.MallocsPerMsg,
		)
	}
	return cmp
}

func reductionPct(selectiveVal, broadcastVal float64) float64 {
	if broadcastVal <= 0 || math.IsNaN(broadcastVal) || math.IsInf(broadcastVal, 0) {
		return 0
	}
	if math.IsNaN(selectiveVal) || math.IsInf(selectiveVal, 0) {
		return 0
	}
	return (1.0 - selectiveVal/broadcastVal) * 100.0
}

func counterDelta(before, after benchmetrics.PrometheusSnapshot, name string, labels map[string]string) float64 {
	delta := sumMatchingSamples(after, name, labels) - sumMatchingSamples(before, name, labels)
	if delta < 0 || math.IsNaN(delta) || math.IsInf(delta, 0) {
		return 0
	}
	return delta
}

func sumMatchingSamples(snap benchmetrics.PrometheusSnapshot, name string, labels map[string]string) float64 {
	total := 0.0
	for _, sample := range snap.Samples {
		if sample.Name != name {
			continue
		}
		if !labelsMatch(sample.Labels, labels) {
			continue
		}
		if math.IsNaN(sample.Value) || math.IsInf(sample.Value, 0) {
			continue
		}
		total += sample.Value
	}
	return total
}

func labelsMatch(got map[string]string, want map[string]string) bool {
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}
