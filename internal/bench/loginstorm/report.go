package loginstorm

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// WriteResult persists login_storm_report.json and summary.md under reportDir.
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
	if err := os.WriteFile(filepath.Join(reportDir, "login_storm_report.json"), raw, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(reportDir, "summary.md"), []byte(ConsoleSummary(res)), 0o644)
}

// ConsoleSummary formats a concise Markdown summary for terminal and file output.
func ConsoleSummary(res Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# wkcli bench capacity login-storm (%s)\n\n", res.RunID)
	fmt.Fprintf(&b, "- status: %s\n", res.Status)
	fmt.Fprintf(&b, "- shape: users=%d conversations=%d hidden=%d page_size=%d concurrency=%d\n",
		res.Users, res.ConversationsPerUser, res.HiddenConversations, res.PageSize, res.Concurrency)
	fmt.Fprintf(&b, "- completed_logins: %d (%.2f logins/s), pages_fetched: %d, errors: %d (%.4f)\n",
		res.CompletedLogins, res.LoginsPerSecond, res.PagesFetched, res.Errors, res.ErrorRate)
	fmt.Fprintf(&b, "- connect_latency: p50=%s p95=%s p99=%s\n", res.ConnectP50, res.ConnectP95, res.ConnectP99)
	fmt.Fprintf(&b, "- conversation_list_latency: p50=%s p95=%s p99=%s\n", res.SyncP50, res.SyncP95, res.SyncP99)
	return b.String()
}
