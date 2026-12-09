//go:build e2e

package agent_group_e2e

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/bench/agentgroup"
	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/stretchr/testify/require"
)

// TestWKCLIBenchAgentGroupCompareWithRealCluster compiles and executes the real
// `wkcli bench capacity agent-group --mode compare` binary against a live
// single-node WuKongIM cluster (256 hash slots, WebSocket gateway + /metrics),
// proving Selective Wakeup fanout reduction, zero untargeted agent leaks,
// exact Prometheus recipient deltas, and deterministic JSON/Markdown report
// publication.
func TestWKCLIBenchAgentGroupCompareWithRealCluster(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	cluster := suite.New(t).StartStaticCluster(
		1,
		suite.WithWebSocketGateway(),
		suite.WithNodeConfigOverrides(1, map[string]string{
			"WK_CLUSTER_HASH_SLOT_COUNT":    "256",
			"WK_CLUSTER_INITIAL_SLOT_COUNT": "8",
			"WK_CLUSTER_CHANNEL_REPLICA_N":  "1",
		}),
	)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("agent_bench cluster diagnostics:\n%s", cluster.DumpDiagnostics())
		}
	})
	require.NoError(t, cluster.WaitClusterReady(ctx))

	node1 := cluster.MustNode(1)
	repoRoot := findRepoRootForE2E(t)

	binPath := filepath.Join(t.TempDir(), "wkcli")
	buildCmd := exec.CommandContext(ctx, "go", "build", "-o", binPath, "./cmd/wkcli")
	buildCmd.Dir = repoRoot
	buildCmd.Env = append(os.Environ(), "GOWORK=off")
	buildOut, err := buildCmd.CombinedOutput()
	require.NoError(t, err, "build wkcli failed:\n%s", string(buildOut))

	reportDir := filepath.Join(t.TempDir(), "agent-group-report")
	const (
		humans      = 4
		agents      = 20
		wakeTargets = 1
		messages    = 20
	)
	runCmd := exec.CommandContext(
		ctx,
		binPath,
		"bench", "capacity", "agent-group",
		"--api", "http://"+node1.APIAddr(),
		"--mode", "compare",
		"--run-id", "e2e-compare",
		"--humans", "4",
		"--agents", "20",
		"--wake-targets", "1",
		"--messages", "20",
		"--concurrency", "4",
		"--payload-bytes", "96",
		"--report-dir", reportDir,
	)
	runOut, err := runCmd.CombinedOutput()
	require.NoError(t, err, "wkcli bench capacity agent-group failed:\n%s", string(runOut))

	rawJSON, err := os.ReadFile(filepath.Join(reportDir, "agent_group_report.json"))
	require.NoError(t, err)
	var report agentgroup.Result
	require.NoError(t, json.Unmarshal(rawJSON, &report))

	require.Equal(t, agentgroup.StatusPassed, report.Status, "report=%s", string(rawJSON))
	require.NotNil(t, report.Selective)
	require.NotNil(t, report.Broadcast)
	require.NotNil(t, report.Comparison)

	// Client-side Selective Wakeup exactness:
	// Sender is one human (excluded from own delivery) -> (4-1) humans + 1 woken agent = 4 recv/msg.
	require.Equal(t, messages, report.Selective.SendOK)
	require.Zero(t, report.Selective.SendErrors)
	require.Equal(t, messages*(humans-1+wakeTargets), report.Selective.DeliveredRecv)
	require.Zero(t, report.Selective.UntargetedLeaks)
	require.Zero(t, report.Selective.DuplicateRecv)

	// Client-side Broadcast exactness: (4-1) humans + 20 agents = 23 recv/msg.
	require.Equal(t, messages, report.Broadcast.SendOK)
	require.Zero(t, report.Broadcast.SendErrors)
	require.Equal(t, messages*(humans-1+agents), report.Broadcast.DeliveredRecv)
	require.Zero(t, report.Broadcast.DuplicateRecv)

	// Server-side Prometheus counters:
	// Selective: delivered = 20 * (4 + 1) = 100, skipped_targeted = 20 * (20 - 1) = 380.
	// Broadcast: delivered = 20 * (4 + 20) = 480, skipped_targeted = 0.
	require.True(t, report.Selective.MetricsAvailable)
	require.True(t, report.Broadcast.MetricsAvailable)
	require.Equal(t, float64(messages*(humans+wakeTargets)), report.Selective.ServerMetrics.DeliveryRecipientsDelivered)
	require.Equal(t, float64(messages*(agents-wakeTargets)), report.Selective.ServerMetrics.DeliveryRecipientsSkippedTargeted)
	require.Equal(t, float64(messages*(humans+agents)), report.Broadcast.ServerMetrics.DeliveryRecipientsDelivered)
	require.Equal(t, float64(0), report.Broadcast.ServerMetrics.DeliveryRecipientsSkippedTargeted)

	// Comparison: 4 vs 23 recv/msg => ~82.61% fanout reduction.
	require.Greater(t, report.Comparison.FanoutReductionPct, 80.0)
	require.Greater(t, report.Comparison.ServerDeliveredReductionPct, 75.0)

	summaryBytes, err := os.ReadFile(filepath.Join(reportDir, "summary.md"))
	require.NoError(t, err)
	require.Contains(t, string(summaryBytes), "# wkcli bench capacity agent-group")
	require.Contains(t, string(summaryBytes), "Selective vs Broadcast")

	if artifactPath := os.Getenv("AGENT_GROUP_BENCH_ARTIFACT"); artifactPath != "" {
		require.NoError(t, os.MkdirAll(filepath.Dir(artifactPath), 0o755))
		require.NoError(t, os.WriteFile(artifactPath, rawJSON, 0o644))
	}
}

func findRepoRootForE2E(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, dir, parent, "go.mod not found")
		dir = parent
	}
}
