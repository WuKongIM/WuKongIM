package agentgroup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WriteResult persists machine-readable JSON and Markdown benchmark reports to reportDir.
func WriteResult(reportDir string, result Result) error {
	if strings.TrimSpace(reportDir) == "" {
		reportDir = result.ReportDir
	}
	if err := os.MkdirAll(reportDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(reportDir, "agent_group_report.json"), append(data, '\n'), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(reportDir, "summary.md"), []byte(SummaryMarkdown(result)), 0o644)
}

// ConsoleSummary formats a concise operator-facing terminal summary.
func ConsoleSummary(result Result) string {
	var b strings.Builder
	fmt.Fprintf(
		&b,
		"wkcli bench capacity agent-group: %s mode=%s members=%d (humans=%d agents=%d wake=%d) messages=%d duration=%s report=%s\n",
		result.Status,
		result.Mode,
		result.Shape.TotalMembers,
		result.Shape.Humans,
		result.Shape.Agents,
		result.Shape.WakeTargets,
		result.Shape.Messages,
		result.Duration,
		result.ReportDir,
	)
	if result.Selective != nil {
		fmt.Fprintf(
			&b,
			"  selective: send_ok=%d/%d qps=%.1f recv=%d (%.1f/msg) leaks=%d send_p99=%s recv_p99=%s alloc=%.0f B/msg\n",
			result.Selective.SendOK,
			result.Selective.MessagesSent,
			result.Selective.AchievedQPS,
			result.Selective.DeliveredRecv,
			result.Selective.RecvPerMessage,
			result.Selective.UntargetedLeaks,
			result.Selective.SendP99,
			result.Selective.RecvP99,
			result.Selective.ServerMetrics.AllocBytesPerMsg,
		)
	}
	if result.Broadcast != nil {
		fmt.Fprintf(
			&b,
			"  broadcast: send_ok=%d/%d qps=%.1f recv=%d (%.1f/msg) send_p99=%s recv_p99=%s alloc=%.0f B/msg\n",
			result.Broadcast.SendOK,
			result.Broadcast.MessagesSent,
			result.Broadcast.AchievedQPS,
			result.Broadcast.DeliveredRecv,
			result.Broadcast.RecvPerMessage,
			result.Broadcast.SendP99,
			result.Broadcast.RecvP99,
			result.Broadcast.ServerMetrics.AllocBytesPerMsg,
		)
	}
	if result.Comparison != nil {
		fmt.Fprintf(
			&b,
			"  compare:   fanout_reduction=%.2f%% (%.2fx fewer recv) recv_p99_reduction=%.2f%% qps_speedup=%.2fx server_alloc_reduction=%.2f%%\n",
			result.Comparison.FanoutReductionPct,
			result.Comparison.DeliveredRecvReductionRatio,
			result.Comparison.RecvP99ReductionPct,
			result.Comparison.ThroughputSpeedup,
			result.Comparison.ServerAllocBytesPerMsgReductionPct,
		)
	}
	return b.String()
}

// SummaryMarkdown renders a deterministic Markdown report for CI artifacts and reviews.
func SummaryMarkdown(result Result) string {
	var b strings.Builder
	fmt.Fprintln(&b, "# wkcli bench capacity agent-group")
	fmt.Fprintf(&b, "- status: %s\n", result.Status)
	fmt.Fprintf(&b, "- run_id: %s\n", result.RunID)
	fmt.Fprintf(&b, "- mode: %s\n", result.Mode)
	fmt.Fprintf(&b, "- members: %d (humans=%d, agents=%d, wake_targets=%d)\n",
		result.Shape.TotalMembers, result.Shape.Humans, result.Shape.Agents, result.Shape.WakeTargets)
	fmt.Fprintf(&b, "- messages_per_phase: %d\n", result.Shape.Messages)
	fmt.Fprintf(&b, "- provision_duration: %s\n", result.ProvisionDuration)
	fmt.Fprintf(&b, "- total_duration: %s\n", result.Duration)

	if result.Comparison != nil && result.Selective != nil && result.Broadcast != nil {
		fmt.Fprintln(&b, "\n## Selective vs Broadcast")
		fmt.Fprintln(&b, "| Metric | Selective Wakeup | Broadcast (`wake_all`) | Delta |")
		fmt.Fprintln(&b, "| --- | ---: | ---: | ---: |")
		fmt.Fprintf(&b, "| Client recv / msg | %.2f | %.2f | -%.2f%% (%.2fx) |\n",
			result.Selective.RecvPerMessage,
			result.Broadcast.RecvPerMessage,
			result.Comparison.FanoutReductionPct,
			result.Comparison.DeliveredRecvReductionRatio,
		)
		fmt.Fprintf(&b, "| Total client recv | %d | %d | -%.2f%% |\n",
			result.Selective.DeliveredRecv,
			result.Broadcast.DeliveredRecv,
			result.Comparison.FanoutReductionPct,
		)
		fmt.Fprintf(&b, "| Achieved send QPS | %.1f | %.1f | %.2fx |\n",
			result.Selective.AchievedQPS,
			result.Broadcast.AchievedQPS,
			result.Comparison.ThroughputSpeedup,
		)
		fmt.Fprintf(&b, "| Send ACK p50 / p95 / p99 | %s / %s / %s | %s / %s / %s | -%.2f%% p99 |\n",
			result.Selective.SendP50, result.Selective.SendP95, result.Selective.SendP99,
			result.Broadcast.SendP50, result.Broadcast.SendP95, result.Broadcast.SendP99,
			result.Comparison.SendP99ReductionPct,
		)
		fmt.Fprintf(&b, "| Delivery recv p50 / p95 / p99 | %s / %s / %s | %s / %s / %s | -%.2f%% p99 |\n",
			result.Selective.RecvP50, result.Selective.RecvP95, result.Selective.RecvP99,
			result.Broadcast.RecvP50, result.Broadcast.RecvP95, result.Broadcast.RecvP99,
			result.Comparison.RecvP99ReductionPct,
		)
		if result.Selective.MetricsAvailable && result.Broadcast.MetricsAvailable {
			fmt.Fprintf(&b, "| Server delivered recipients | %.0f | %.0f | -%.2f%% |\n",
				result.Selective.ServerMetrics.DeliveryRecipientsDelivered,
				result.Broadcast.ServerMetrics.DeliveryRecipientsDelivered,
				result.Comparison.ServerDeliveredReductionPct,
			)
			fmt.Fprintf(&b, "| Server skipped_targeted | %.0f | %.0f | - |\n",
				result.Selective.ServerMetrics.DeliveryRecipientsSkippedTargeted,
				result.Broadcast.ServerMetrics.DeliveryRecipientsSkippedTargeted,
			)
			fmt.Fprintf(&b, "| Server Go alloc B / msg | %.0f | %.0f | -%.2f%% |\n",
				result.Selective.ServerMetrics.AllocBytesPerMsg,
				result.Broadcast.ServerMetrics.AllocBytesPerMsg,
				result.Comparison.ServerAllocBytesPerMsgReductionPct,
			)
			fmt.Fprintf(&b, "| Server Go mallocs / msg | %.1f | %.1f | -%.2f%% |\n",
				result.Selective.ServerMetrics.MallocsPerMsg,
				result.Broadcast.ServerMetrics.MallocsPerMsg,
				result.Comparison.ServerMallocsPerMsgReductionPct,
			)
		}
	}

	writePhaseSection(&b, "Selective Phase", result.Selective)
	writePhaseSection(&b, "Broadcast Phase", result.Broadcast)

	if len(result.Gates) > 0 {
		fmt.Fprintln(&b, "\n## Gates")
		for _, gate := range result.Gates {
			status := "failed"
			if gate.Passed {
				status = "passed"
			}
			fmt.Fprintf(&b, "- %s: %s observed=%.0f expected=%.0f (%s)\n", gate.Name, status, gate.Observed, gate.Expected, gate.Detail)
		}
	}
	if len(result.Errors) > 0 {
		fmt.Fprintln(&b, "\n## Errors")
		for _, err := range result.Errors {
			fmt.Fprintf(&b, "- %s\n", err)
		}
	}
	return b.String()
}

func writePhaseSection(b *strings.Builder, title string, phase *PhaseResult) {
	if phase == nil {
		return
	}
	fmt.Fprintf(b, "\n## %s\n", title)
	fmt.Fprintf(b, "- send_ok: %d / %d (errors=%d)\n", phase.SendOK, phase.MessagesSent, phase.SendErrors)
	fmt.Fprintf(b, "- achieved_qps: %.2f\n", phase.AchievedQPS)
	fmt.Fprintf(b, "- send_duration: %s (drain=%s)\n", phase.SendDuration, phase.DrainDuration)
	fmt.Fprintf(b, "- delivered_recv: %d / %d (duplicates=%d, untargeted_leaks=%d, recv_per_msg=%.2f)\n",
		phase.DeliveredRecv, phase.ExpectedRecv, phase.DuplicateRecv, phase.UntargetedLeaks, phase.RecvPerMessage)
	fmt.Fprintf(b, "- send_latency: p50=%s p95=%s p99=%s max=%s\n", phase.SendP50, phase.SendP95, phase.SendP99, phase.SendMax)
	fmt.Fprintf(b, "- recv_latency: p50=%s p95=%s p99=%s max=%s\n", phase.RecvP50, phase.RecvP95, phase.RecvP99, phase.RecvMax)
	if phase.MetricsAvailable {
		fmt.Fprintf(b, "- server_delivered: %.0f\n", phase.ServerMetrics.DeliveryRecipientsDelivered)
		fmt.Fprintf(b, "- server_skipped_targeted: %.0f\n", phase.ServerMetrics.DeliveryRecipientsSkippedTargeted)
		fmt.Fprintf(b, "- server_alloc_bytes_per_msg: %.0f (mallocs_per_msg=%.1f, gc_completed=%.0f)\n",
			phase.ServerMetrics.AllocBytesPerMsg, phase.ServerMetrics.MallocsPerMsg, phase.ServerMetrics.GoGCCompleted)
	}
}
