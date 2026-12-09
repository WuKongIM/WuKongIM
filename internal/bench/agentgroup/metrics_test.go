package agentgroup

import (
	"math"
	"strings"
	"testing"
	"time"

	benchmetrics "github.com/WuKongIM/WuKongIM/internal/bench/metrics"
)

func TestAnalyzeAgentGroupPrometheusMultiNodeAggregation(t *testing.T) {
	beforeText := `
wukongim_agent_group_delivery_recipients_total{node="1",scope="group",outcome="delivered"} 10
wukongim_agent_group_delivery_recipients_total{node="2",scope="group",outcome="delivered"} 5
wukongim_agent_group_delivery_recipients_total{node="1",scope="group",outcome="skipped_targeted"} 20
wukongim_agent_group_delivery_recipients_total{node="1",scope="group",outcome="skipped_self_agent"} 1
wukongim_agent_group_delivery_recipients_total{node="1",scope="group",outcome="skipped_non_member"} 2
wukongim_agent_group_loop_rejections_total{node="1",scope="group",reason="consecutive_turns"} 0
go_memstats_alloc_bytes_total{node="1"} 1000000
go_memstats_alloc_bytes_total{node="2"} 2000000
go_memstats_mallocs_total{node="1"} 10000
go_memstats_mallocs_total{node="2"} 20000
go_gc_duration_seconds_count{node="1"} 3
go_memstats_heap_alloc_bytes{node="1"} 500000
`
	afterText := `
wukongim_agent_group_delivery_recipients_total{node="1",scope="group",outcome="delivered"} 110
wukongim_agent_group_delivery_recipients_total{node="2",scope="group",outcome="delivered"} 25
wukongim_agent_group_delivery_recipients_total{node="1",scope="group",outcome="skipped_targeted"} 920
wukongim_agent_group_delivery_recipients_total{node="1",scope="group",outcome="skipped_self_agent"} 1
wukongim_agent_group_delivery_recipients_total{node="1",scope="group",outcome="skipped_non_member"} 2
wukongim_agent_group_loop_rejections_total{node="1",scope="group",reason="consecutive_turns"} 0
go_memstats_alloc_bytes_total{node="1"} 2000000
go_memstats_alloc_bytes_total{node="2"} 2500000
go_memstats_mallocs_total{node="1"} 15000
go_memstats_mallocs_total{node="2"} 25000
go_gc_duration_seconds_count{node="1"} 5
go_memstats_heap_alloc_bytes{node="1"} 750000
`
	before, err := benchmetrics.ParsePrometheusText(strings.NewReader(beforeText))
	if err != nil {
		t.Fatalf("parse before: %v", err)
	}
	after, err := benchmetrics.ParsePrometheusText(strings.NewReader(afterText))
	if err != nil {
		t.Fatalf("parse after: %v", err)
	}

	delta := AnalyzePrometheusDelta(before, after, 10)
	if delta.DeliveryRecipientsDelivered != 120 {
		t.Fatalf("Delivered = %.0f, want 120", delta.DeliveryRecipientsDelivered)
	}
	if delta.DeliveryRecipientsSkippedTargeted != 900 {
		t.Fatalf("SkippedTargeted = %.0f, want 900", delta.DeliveryRecipientsSkippedTargeted)
	}
	if delta.GoAllocBytesTotal != 1500000 {
		t.Fatalf("GoAllocBytesTotal = %.0f, want 1500000", delta.GoAllocBytesTotal)
	}
	if delta.AllocBytesPerMsg != 150000 {
		t.Fatalf("AllocBytesPerMsg = %.0f, want 150000", delta.AllocBytesPerMsg)
	}
	if delta.GoMallocsTotal != 10000 {
		t.Fatalf("GoMallocsTotal = %.0f, want 10000", delta.GoMallocsTotal)
	}
	if delta.MallocsPerMsg != 1000 {
		t.Fatalf("MallocsPerMsg = %.0f, want 1000", delta.MallocsPerMsg)
	}
	if delta.GoGCCompleted != 2 {
		t.Fatalf("GoGCCompleted = %.0f, want 2", delta.GoGCCompleted)
	}
	if delta.GoHeapAllocBytesAfter != 750000 {
		t.Fatalf("GoHeapAllocBytesAfter = %.0f, want 750000", delta.GoHeapAllocBytesAfter)
	}
}

func TestComputeComparisonSummaryAndZeroGuards(t *testing.T) {
	sel := PhaseResult{
		Mode:             ModeSelective,
		AchievedQPS:      400,
		RecvPerMessage:   10,
		SendP99:          2 * time.Millisecond,
		RecvP99:          4 * time.Millisecond,
		MetricsAvailable: true,
		ServerMetrics: AgentGroupMetricsDelta{
			DeliveryRecipientsDelivered: 1100,
			AllocBytesPerMsg:            25000,
			MallocsPerMsg:               200,
		},
	}
	bcast := PhaseResult{
		Mode:             ModeBroadcast,
		AchievedQPS:      100,
		RecvPerMessage:   100,
		SendP99:          8 * time.Millisecond,
		RecvP99:          40 * time.Millisecond,
		MetricsAvailable: true,
		ServerMetrics: AgentGroupMetricsDelta{
			DeliveryRecipientsDelivered: 10000,
			AllocBytesPerMsg:            250000,
			MallocsPerMsg:               2000,
		},
	}

	cmp := ComputeComparison(sel, bcast)
	if math.Abs(cmp.FanoutReductionPct-90.0) > 0.01 {
		t.Fatalf("FanoutReductionPct = %.2f, want 90.0", cmp.FanoutReductionPct)
	}
	if math.Abs(cmp.DeliveredRecvReductionRatio-10.0) > 0.01 {
		t.Fatalf("DeliveredRecvReductionRatio = %.2f, want 10.0", cmp.DeliveredRecvReductionRatio)
	}
	if math.Abs(cmp.ThroughputSpeedup-4.0) > 0.01 {
		t.Fatalf("ThroughputSpeedup = %.2f, want 4.0", cmp.ThroughputSpeedup)
	}
	if math.Abs(cmp.RecvP99ReductionPct-90.0) > 0.01 {
		t.Fatalf("RecvP99ReductionPct = %.2f, want 90.0", cmp.RecvP99ReductionPct)
	}
	if math.Abs(cmp.ServerAllocBytesPerMsgReductionPct-90.0) > 0.01 {
		t.Fatalf("ServerAllocBytesPerMsgReductionPct = %.2f, want 90.0", cmp.ServerAllocBytesPerMsgReductionPct)
	}

	// Zero-value broadcast must never produce NaN or Inf.
	zeroCmp := ComputeComparison(PhaseResult{}, PhaseResult{})
	if math.IsNaN(zeroCmp.FanoutReductionPct) || math.IsInf(zeroCmp.FanoutReductionPct, 0) {
		t.Fatalf("zero comparison produced non-finite FanoutReductionPct: %v", zeroCmp.FanoutReductionPct)
	}
	if math.IsNaN(zeroCmp.ThroughputSpeedup) || math.IsInf(zeroCmp.ThroughputSpeedup, 0) {
		t.Fatalf("zero comparison produced non-finite ThroughputSpeedup: %v", zeroCmp.ThroughputSpeedup)
	}
}
