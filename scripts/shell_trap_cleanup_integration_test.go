//go:build integration

package scripts_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Failure inventory: a no-bridge return, a no-op close, or a successful close
// must not inherit the EXIT trap's failure and skip the remaining cleanup.
// A failed close still needs a warning and local cleanup; the original command
// status must survive every branch. These are real shell traps, not cloud calls.
func TestCloudSimulationAnalyzeExitTrapCompletesCleanupAndPreservesStatus(t *testing.T) {
	root := repoRoot(t)
	production := readFile(t, filepath.Join(root, "scripts", "cloud-sim", "analyze.sh"))
	functions := ""
	for _, name := range []string{"dispatch_close_best_effort", "stop_analysis_bridge", "cleanup"} {
		functions += extractBashFunction(t, production, name) + "\n"
	}
	for _, status := range []int{17, 143} {
		for _, tc := range []struct {
			name, open, attempted string
			closeStatus           int
			wantClose             bool
		}{
			{name: "live_close", open: "true", wantClose: true},
			{name: "no_open_window", open: "false"},
			{name: "close_already_attempted", open: "true", attempted: "fixture-request"},
			{name: "close_failed", open: "true", closeStatus: 29, wantClose: true},
		} {
			t.Run(fmt.Sprintf("%s/status_%d", tc.name, status), func(t *testing.T) {
				dir := t.TempDir()
				owned := filepath.Join(dir, "owned")
				resultTemp := filepath.Join(dir, "result.tmp")
				trace := filepath.Join(dir, "cleanup.trace")
				if err := os.Mkdir(owned, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(resultTemp, []byte("fixture"), 0o600); err != nil {
					t.Fatal(err)
				}
				harness := `set -euo pipefail
analysis_bridge_pid=""; analysis_bridge_url=""; analysis_token="fixture"
session_open="$TEST_SESSION_OPEN"; repository="fixture/project"; request_id="fixture-request"; run_id="fixture-run"
close_attempted_request_id="$TEST_ATTEMPTED"
analysis_temp="$TEST_OWNED"; result_temp="$TEST_RESULT_TEMP"
analysis_worktree_added=true; analysis_worktree="fixture-worktree"; REPO_ROOT="fixture-root"
dispatch_close_once() { printf 'close\n' >>"$TEST_TRACE"; return "$TEST_CLOSE_STATUS"; }
run_git_checkout_bounded() { printf 'worktree\n' >>"$TEST_TRACE"; }
wk_cleanup_local_cloud_tools() { printf 'tools\n' >>"$TEST_TRACE"; }
` + functions + "\ntrap cleanup EXIT\nexit \"$TEST_ORIGINAL_STATUS\"\n"
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "bash", "-c", harness)
				cmd.Env = append(os.Environ(), "LC_ALL=C", "TEST_SESSION_OPEN="+tc.open,
					"TEST_ATTEMPTED="+tc.attempted, fmt.Sprintf("TEST_CLOSE_STATUS=%d", tc.closeStatus),
					fmt.Sprintf("TEST_ORIGINAL_STATUS=%d", status), "TEST_OWNED="+owned,
					"TEST_RESULT_TEMP="+resultTemp, "TEST_TRACE="+trace)
				output, err := cmd.CombinedOutput()
				requireLocalBaselineExitCode(t, err, output, status)
				wantTrace := "worktree\ntools\n"
				if tc.wantClose {
					wantTrace = "close\n" + wantTrace
				}
				got, readErr := os.ReadFile(trace)
				if readErr != nil || string(got) != wantTrace {
					t.Fatalf("EXIT cleanup trace = %q, read error %v, want %q; output:\n%s", got, readErr, wantTrace, output)
				}
				for _, path := range []string{owned, resultTemp} {
					if _, err := os.Stat(path); !os.IsNotExist(err) {
						t.Errorf("EXIT cleanup retained %s: %v", path, err)
					}
				}
				if tc.closeStatus != 0 && !strings.Contains(string(output), "could not be confirmed (status 29)") {
					t.Errorf("failed close warning missing: %s", output)
				}
			})
		}
	}
}

// Failure inventory:
//  1. A forked subshell (synchronous or background) whose inherited EXIT trap
//     invokes cleanup() must not execute any resource teardown and must preserve
//     the subshell's exit status.
//  2. The owning top-level shell exiting must still execute cleanup() once and
//     preserve its original exit status on both Bash 3.2 (no BASHPID) and Bash 4+.
func TestBenchAndSmokeExitTrapCleanupRunsOnlyInOwningShell(t *testing.T) {
	root := repoRoot(t)
	scripts := []struct {
		path      string
		wantTrace string
	}{
		{path: "scripts/bench-wukongim-single-node-1000ch.sh", wantTrace: "stop_cluster_writer"},
		{path: "scripts/bench-wukongim-three-nodes-1000ch.sh", wantTrace: "kill:cluster-pid"},
		{path: "scripts/bench-wukongim-three-nodes-10kch.sh", wantTrace: "kill:cluster-pid"},
		{path: "scripts/bench-wukongim-three-nodes-message-event.sh", wantTrace: "kill:cluster-pid"},
		{path: "scripts/bench-wukongim-three-nodes-presence.sh", wantTrace: "kill:cluster-pid"},
		{path: "scripts/bench-wukongim-delivery.sh", wantTrace: "kill:cluster-pid"},
		{path: "scripts/smoke-wkcli-sim-wukongim-three-nodes.sh", wantTrace: "stop_cluster"},
		{path: "scripts/smoke-wkcli-sim-wukongim.sh", wantTrace: "stop_node"},
	}

	for _, tc := range scripts {
		t.Run(filepath.Base(tc.path), func(t *testing.T) {
			production := readFile(t, filepath.Join(root, filepath.FromSlash(tc.path)))
			cleanupFn := extractBashFunction(t, production, "cleanup")
			dir := t.TempDir()
			tracePath := filepath.Join(dir, "cleanup.trace")

			harness := `set -euo pipefail
CLUSTER_PID="cluster-pid"
WORKER_PID=""
RUNTIME_POOL_SAMPLER_STOP_FILE=""
RUNTIME_POOL_SAMPLER_PID=""
RUN_PPROF_STOP_FILE=""
RUN_PPROF_PID=""
OPERATOR_SIGNAL_STATUS=0
log() { :; }
kill() { printf 'kill:%s\n' "$*" >>"$TEST_TRACE"; }
wait() { :; }
stop_server_resource_sampler() { printf 'stop_server_resource_sampler\n' >>"$TEST_TRACE"; }
stop_live_metrics_sampler() { printf 'stop_live_metrics_sampler\n' >>"$TEST_TRACE"; }
stop_worker_writer() { printf 'stop_worker_writer\n' >>"$TEST_TRACE"; }
stop_worker_exact_from_status() { printf 'stop_worker_exact_from_status\n' >>"$TEST_TRACE"; }
stop_host_metrics_writer() { printf 'stop_host_metrics_writer\n' >>"$TEST_TRACE"; }
stop_cluster_writer() { printf 'stop_cluster_writer\n' >>"$TEST_TRACE"; }
stop_fault_timer() { printf 'stop_fault_timer\n' >>"$TEST_TRACE"; }
stop_auto_join_node() { printf 'stop_auto_join_node\n' >>"$TEST_TRACE"; }
stop_cluster() { printf 'stop_cluster\n' >>"$TEST_TRACE"; }
stop_node() { printf 'stop_node\n' >>"$TEST_TRACE"; }
` + cleanupFn + `
trap cleanup EXIT

sub_status=0
(
  trap cleanup EXIT
  exit 19
) || sub_status=$?
if [[ "$sub_status" -ne 19 ]]; then
  printf 'sync subshell status=%s want=19\n' "$sub_status" >&2
  exit 91
fi

bg_status=0
(
  trap cleanup EXIT
  exit 21
) &
bg_pid=$!
builtin wait "$bg_pid" || bg_status=$?
if [[ "$bg_status" -ne 21 ]]; then
  printf 'bg subshell status=%s want=21\n' "$bg_status" >&2
  exit 92
fi

if [[ -s "$TEST_TRACE" ]]; then
  printf 'subshell executed teardown:\n' >&2
  cat "$TEST_TRACE" >&2
  exit 93
fi

exit 23
`
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", "-c", harness)
			cmd.Env = append(os.Environ(), "LC_ALL=C", "TEST_TRACE="+tracePath)
			output, err := cmd.CombinedOutput()
			requireLocalBaselineExitCode(t, err, output, 23)

			traceBytes, readErr := os.ReadFile(tracePath)
			if readErr != nil {
				t.Fatalf("expected owning-shell cleanup trace: %v; output:\n%s", readErr, output)
			}
			trace := string(traceBytes)
			if !strings.Contains(trace, tc.wantTrace) {
				t.Fatalf("owning-shell cleanup trace missing %q:\n%s", tc.wantTrace, trace)
			}
			if gotCount := strings.Count(trace, tc.wantTrace); gotCount != 1 {
				t.Fatalf("owning-shell cleanup ran %d times for %q, want 1:\n%s", gotCount, tc.wantTrace, trace)
			}
		})
	}
}
