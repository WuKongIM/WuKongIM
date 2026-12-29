package connladder

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Result captures redacted aggregate counters and timings for one connection-ladder step.
type Result struct {
	// Status is StatusPassed or StatusFailed.
	Status string `json:"status"`
	// RunID is the caller-supplied benchmark run identifier.
	RunID string `json:"run_id"`
	// Protocol is "tcp" or "ws".
	Protocol string `json:"protocol"`
	// TargetCount is the requested concurrent connection count.
	TargetCount int `json:"target_count"`
	// TokensRegistered counts user tokens prepared via /bench/v1/users/tokens.
	TokensRegistered int64 `json:"tokens_registered"`
	// Connected counts sessions that completed authentication cleanly.
	Connected int64 `json:"connected"`
	// Errors counts failed connection establishment attempts.
	Errors int64 `json:"errors"`
	// ErrorRate is Errors / TargetCount.
	ErrorRate float64 `json:"error_rate"`
	// HeartbeatsSent counts keepalive PING frames emitted during Hold.
	HeartbeatsSent int64 `json:"heartbeats_sent"`
	// Closed counts established sockets closed during paced teardown.
	Closed int64 `json:"closed"`
	// PrepDuration is wall time spent registering tokens.
	PrepDuration time.Duration `json:"prep_duration"`
	// RampDuration is wall time spent establishing connections.
	RampDuration time.Duration `json:"ramp_duration"`
	// HoldDuration is wall time spent holding connections open.
	HoldDuration time.Duration `json:"hold_duration"`
	// CloseDuration is wall time spent in paced graceful teardown.
	CloseDuration time.Duration `json:"close_duration"`
	// TotalDuration is end-to-end step wall time.
	TotalDuration time.Duration `json:"total_duration"`
	// ErrorClasses records bounded anonymous failure categories (never raw UIDs or arbitrary text).
	ErrorClasses map[string]int64 `json:"error_classes,omitempty"`
	// ReportDir is the target directory for written artifacts.
	ReportDir string `json:"-"`
}

// WriteResult persists conn_ladder_report.json and summary.md under reportDir.
func WriteResult(reportDir string, res Result) error {
	if strings.TrimSpace(reportDir) == "" {
		reportDir = res.ReportDir
	}
	if err := os.MkdirAll(reportDir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(filepath.Join(reportDir, "conn_ladder_report.json"), raw, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(reportDir, "summary.md"), []byte(ConsoleSummary(res)), 0o644)
}

// ConsoleSummary formats a concise redacted Markdown summary for terminal and file output.
func ConsoleSummary(res Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# wkcli bench capacity conn-ladder (%s)\n\n", res.RunID)
	fmt.Fprintf(&b, "- status: %s\n", res.Status)
	fmt.Fprintf(&b, "- protocol: %s, target: %d, connected: %d, errors: %d (%.4f), closed: %d\n",
		res.Protocol, res.TargetCount, res.Connected, res.Errors, res.ErrorRate, res.Closed)
	fmt.Fprintf(&b, "- timings: prep=%s ramp=%s hold=%s close=%s total=%s\n",
		res.PrepDuration.Round(time.Millisecond),
		res.RampDuration.Round(time.Millisecond),
		res.HoldDuration.Round(time.Millisecond),
		res.CloseDuration.Round(time.Millisecond),
		res.TotalDuration.Round(time.Millisecond),
	)
	if len(res.ErrorClasses) > 0 {
		keys := make([]string, 0, len(res.ErrorClasses))
		for k := range res.ErrorClasses {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%d", k, res.ErrorClasses[k]))
		}
		fmt.Fprintf(&b, "- error_classes: %s\n", strings.Join(parts, ", "))
	}
	return b.String()
}
