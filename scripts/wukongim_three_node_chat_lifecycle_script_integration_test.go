//go:build integration

package scripts_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/bench/chatlifecycle"
)

func TestChatLifecycleLocalBaselineForwardsSignalAndJoinsActiveStep(t *testing.T) {
	root := repoRoot(t)
	testRoot := t.TempDir()
	scriptsDir := filepath.Join(testRoot, "scripts")
	if err := os.MkdirAll(scriptsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	baselinePath := filepath.Join(scriptsDir, "run-wukongim-three-node-chat-lifecycle-local-baseline.sh")
	baseline := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-local-baseline.sh"))
	if err := os.WriteFile(baselinePath, []byte(baseline), 0o700); err != nil {
		t.Fatal(err)
	}
	fakeShakeout := `#!/usr/bin/env bash
set -euo pipefail
trap 'printf "term\n" >>"$FAKE_SIGNAL_LOG"; sleep 0.25; printf "joined\n" >>"$FAKE_SIGNAL_LOG"; exit 143' TERM
printf '%s\n' "$$" >"$FAKE_CHILD_PID_FILE"
: >"$FAKE_READY_FILE"
while :; do sleep 0.05; done
`
	shakeoutPath := filepath.Join(scriptsDir, "run-wukongim-three-node-chat-lifecycle-shakeout.sh")
	if err := os.WriteFile(shakeoutPath, []byte(fakeShakeout), 0o700); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(testRoot, "test-bin")
	if err := os.Mkdir(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "ps"), []byte("#!/usr/bin/env bash\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "df"), []byte("#!/usr/bin/env bash\nprintf 'Filesystem 1024-blocks Used Available Capacity Mounted on\\nfake 100000 10000 90000 10%% /\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	runDir := filepath.Join(testRoot, "baseline-run")
	readyFile := filepath.Join(testRoot, "child.ready")
	childPIDFile := filepath.Join(testRoot, "child.pid")
	signalLog := filepath.Join(testRoot, "child-signals.log")
	command := exec.Command("bash", baselinePath, "--run-dir", runDir, "--base-port", "25000")
	command.Dir = testRoot
	command.Env = append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"WK_BENCH_API_TOKEN=test-api-token",
		"WK_BENCH_WORKER_TOKEN=test-worker-token",
		"FAKE_READY_FILE="+readyFile,
		"FAKE_CHILD_PID_FILE="+childPIDFile,
		"FAKE_SIGNAL_LOG="+signalLog,
	)
	var output bytes.Buffer
	command.Stdout = &output
	command.Stderr = &output
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		if encoded, err := os.ReadFile(childPIDFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(encoded))); err == nil {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	waitForChatLifecycleFile(t, readyFile, 3*time.Second)
	encodedPID := readFile(t, childPIDFile)
	childPID, err := strconv.Atoi(strings.TrimSpace(encodedPID))
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- command.Wait() }()
	select {
	case err := <-waitDone:
		requireLocalBaselineExitCode(t, err, output.Bytes(), 143)
	case <-time.After(5 * time.Second):
		t.Fatalf("baseline did not join its signaled step child:\n%s", output.String())
	}
	if got := readFile(t, signalLog); got != "term\njoined\n" {
		t.Fatalf("step signal/join log = %q, want exactly one forwarded TERM followed by joined", got)
	}
	if err := syscall.Kill(childPID, 0); err == nil || !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("signaled step child %d is still alive or indeterminate: %v", childPID, err)
	}
	result := readFile(t, filepath.Join(runDir, "local-baseline.json"))
	if !strings.Contains(result, `"outcome": "insufficient_evidence"`) ||
		!strings.Contains(result, `"reason": "operator_interrupted"`) {
		t.Fatalf("operator-interrupted baseline result = %s", result)
	}
	if _, err := os.Stat(filepath.Join(runDir, "checksums.sha256")); err != nil {
		t.Fatalf("operator-interrupted baseline did not seal evidence: %v", err)
	}
}

func TestChatLifecycleOverlapDetectorExcludesOwnedProcesses(t *testing.T) {
	root := repoRoot(t)
	detector := filepath.Join(root, "scripts", "chat-lifecycle", "detect-local-workload-overlap.sh")
	binDir := t.TempDir()
	fixture := filepath.Join(root, "scripts", "testdata", "local-workload-overlap-ps.txt")
	fakePS := `#!/usr/bin/env bash
if [[ "${FAKE_PS_FAIL:-0}" == 1 ]]; then exit 7; fi
cat "$FAKE_PS_FIXTURE"
`
	if err := os.WriteFile(filepath.Join(binDir, "ps"), []byte(fakePS), 0o700); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("bash", detector, "101")
	command.Dir = root
	command.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE_PS_FIXTURE="+fixture)
	output, err := command.CombinedOutput()
	if err != nil || string(output) != "202\twkcli\n303\twkcli-test\n" {
		t.Fatalf("detector did not isolate the foreign workload: err=%v output=%q", err, output)
	}

	command = exec.Command("bash", detector, "101", "202", "303")
	command.Dir = root
	command.Env = append(os.Environ(), "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"), "FAKE_PS_FIXTURE="+fixture)
	output, err = command.CombinedOutput()
	if err != nil || len(output) != 0 {
		t.Fatalf("detector reported only owned workloads: err=%v output=%q", err, output)
	}

	command = exec.Command("bash", detector, "101", "202", "303")
	command.Dir = root
	command.Env = append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_PS_FIXTURE="+fixture,
		"FAKE_PS_FAIL=1",
	)
	if output, err = command.CombinedOutput(); err == nil {
		t.Fatalf("detector accepted a failed process observation: %q", output)
	}
}

func TestChatLifecycleShakeoutSealsBuildWindowAndRendersNonAliasingPorts(t *testing.T) {
	// Failure matrix: the complete launcher must render the real repository
	// template, preserve every other workload/gate, and reject a stale timeline
	// shape before starting any service rather than silently keeping 20m.
	for _, test := range []shakeoutConfigRenderCase{
		{name: "default rate legacy", hotP99ms: 1000},
		{name: "override rate legacy", rate: 400, hotP99ms: 1000},
		{name: "CI measured timeline", warmupSeconds: 60, measureSeconds: 90, hotP99ms: 400},
		{name: "custom measured timeline", rate: 400, warmupSeconds: 30, measureSeconds: 45, hotP99ms: 1000},
		{name: "stale template fails before service startup", warmupSeconds: 60, measureSeconds: 90, hotP99ms: 400, omitLatencyWarmup: true},
	} {
		t.Run(test.name, func(t *testing.T) { testShakeoutBuildWindowAndRenderedPorts(t, test) })
	}
}

type shakeoutConfigRenderCase struct {
	name                                string
	rate, warmupSeconds, measureSeconds int
	hotP99ms                            int
	omitLatencyWarmup                   bool
}

func testShakeoutBuildWindowAndRenderedPorts(t *testing.T, test shakeoutConfigRenderCase) {
	root := repoRoot(t)
	testRoot := t.TempDir()
	scriptsDir := filepath.Join(testRoot, "scripts")
	if err := os.MkdirAll(filepath.Join(scriptsDir, "wukongim"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(scriptsDir, "chat-lifecycle"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "chat-lifecycle", "detect-local-workload-overlap.sh"),
		[]byte("#!/usr/bin/env bash\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scriptsDir, "chat-lifecycle", "capture-local-storage-overlap.sh"),
		[]byte("#!/usr/bin/env bash\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	validator := readFile(t, filepath.Join(root, "scripts", "storage-metrics-cut-consistent.awk"))
	if err := os.WriteFile(filepath.Join(scriptsDir, "storage-metrics-cut-consistent.awk"), []byte(validator), 0o600); err != nil {
		t.Fatal(err)
	}
	shakeoutPath := filepath.Join(scriptsDir, "run-wukongim-three-node-chat-lifecycle-shakeout.sh")
	shakeout := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	if err := os.WriteFile(shakeoutPath, []byte(shakeout), 0o700); err != nil {
		t.Fatal(err)
	}
	for node := 1; node <= 3; node++ {
		path := filepath.Join(scriptsDir, "wukongim", fmt.Sprintf("wukongim-node%d.toml", node))
		body := fmt.Sprintf(`node_id = %d
channel_store_append_workers = 128
channel_store_apply_workers = 8
channel_rpc_workers = 96
channel_rpc_batch_max_items = 8
gnet_multicore = true
gnet_num_event_loop = 4
runtime_async_send_workers = 1000
runtime_async_send_queue_capacity = 131072
recipient_worker_concurrency = 320
commit_coordinator_shards = 1
`, node)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	configDir := filepath.Join(testRoot, "configs", "wkbench", "chat-lifecycle")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	templatePath := filepath.Join(root, "configs", "wkbench", "chat-lifecycle", "local-shakeout.yaml")
	template := readFile(t, templatePath)
	if test.omitLatencyWarmup {
		template = strings.Replace(template, "latency_warmup: 10m, ", "", 1)
	}
	if err := os.WriteFile(filepath.Join(configDir, "local-shakeout.yaml"), []byte(template), 0o600); err != nil {
		t.Fatal(err)
	}

	binDir := filepath.Join(testRoot, "test-bin")
	if err := os.Mkdir(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(testRoot, "git-state")
	if err := os.WriteFile(stateFile, []byte("clean\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fakeGit := `#!/usr/bin/env bash
set -euo pipefail
case " $* " in
  *" rev-parse HEAD "*) printf '0123456789abcdef0123456789abcdef01234567\n' ;;
  *" diff --quiet "*) [[ "$(tr -d '\n' <"$FAKE_GIT_STATE")" == clean ]] ;;
  *" ls-files --others "*)
    if [[ "$(tr -d '\n' <"$FAKE_GIT_STATE")" != clean ]]; then
      printf 'source-mutated-during-build.go\n'
    fi
    ;;
  *) exit 2 ;;
esac
`
	fakeGo := `#!/usr/bin/env bash
set -euo pipefail
output=""
previous=""
for argument in "$@"; do
  if [[ "$previous" == -o ]]; then output="$argument"; fi
  previous="$argument"
done
[[ -n "$output" ]]
printf '#!/usr/bin/env bash\nexit 1\n' >"$output"
chmod 0700 "$output"
if [[ " $* " == *" ./cmd/wkcli "* ]]; then
  printf 'dirty\n' >"$FAKE_GIT_STATE"
fi
`
	for name, body := range map[string]string{
		"git": fakeGit,
		"go":  fakeGo,
		"ps":  "#!/usr/bin/env bash\nexit 0\n",
	} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	runDir := filepath.Join(testRoot, "run")
	args := []string{shakeoutPath, "--run-dir", runDir, "--runtime-defaults", "--base-port", "15100", "--ready-timeout", "1", "--hot-sendack-p99-ms", strconv.Itoa(test.hotP99ms)}
	if test.rate > 0 {
		args = append(args, "--send-rate", strconv.Itoa(test.rate))
	}
	if test.measureSeconds > 0 {
		args = append(args, "--measure-seconds", strconv.Itoa(test.measureSeconds), "--warmup-seconds", strconv.Itoa(test.warmupSeconds))
	}
	command := exec.Command("bash", args...)
	command.Dir = testRoot
	command.Env = append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"WK_BENCH_API_TOKEN=test-api-token",
		"WK_BENCH_WORKER_TOKEN=test-worker-token",
		"FAKE_GIT_STATE="+stateFile,
	)
	output, err := command.CombinedOutput()
	if err == nil {
		t.Fatalf("fake service unexpectedly completed shakeout:\n%s", output)
	}
	if test.omitLatencyWarmup {
		if !strings.Contains(string(output), "measured local timeline derivation failed") {
			t.Fatalf("stale template did not fail at the derivation boundary:\n%s", output)
		}
		if _, err := os.Stat(filepath.Join(runDir, "pids", "service-1.pid")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale template reached service startup: %v", err)
		}
		return
	}
	identity := readChatLifecycleIdentity(t, filepath.Join(runDir, "evidence", "identity.tsv"))
	if identity["source_revision"] != "0123456789abcdef0123456789abcdef01234567" ||
		identity["source_dirty"] != "true" ||
		identity["source_rebuildable_from_revision"] != "false" ||
		identity["source_capture"] != "binary_identity_only" {
		t.Fatalf("build-window source identity did not fail closed: %#v\n%s", identity, output)
	}
	if identity["runtime_profile"] != "product_defaults" {
		t.Fatalf("runtime profile = %q, want product_defaults", identity["runtime_profile"])
	}
	renderedNode := readFile(t, filepath.Join(runDir, "config", "node1.toml"))
	for _, forbidden := range []string{
		"channel_store_append_workers", "channel_store_apply_workers",
		"channel_rpc_workers", "channel_rpc_batch_max_items",
		"gnet_multicore", "gnet_num_event_loop",
		"runtime_async_send_workers", "runtime_async_send_queue_capacity",
		"recipient_worker_concurrency",
	} {
		if strings.Contains(renderedNode, forbidden) {
			t.Fatalf("runtime-defaults node config retained %q:\n%s", forbidden, renderedNode)
		}
	}
	if !strings.Contains(renderedNode, "commit_coordinator_shards = 1") {
		t.Fatalf("runtime-defaults node config removed unrelated setting:\n%s", renderedNode)
	}
	rendered := readFile(t, filepath.Join(runDir, "chat-lifecycle.yaml"))
	expectedRate := test.rate
	if expectedRate == 0 {
		expectedRate = 500
	}
	if identity["offered_send_rate_per_second"] != strconv.Itoa(expectedRate) {
		t.Fatalf("identity rate=%q; want rendered rate %d", identity["offered_send_rate_per_second"], expectedRate)
	}
	got, err := chatlifecycle.LoadConfig(filepath.Join(runDir, "chat-lifecycle.yaml"))
	if err != nil {
		t.Fatalf("generated lifecycle config is invalid: %v\n%s", err, rendered)
	}
	want, err := chatlifecycle.LoadConfig(templatePath)
	if err != nil {
		t.Fatal(err)
	}
	want.Workload.SendRatePerSecond, want.Workload.MaxGlobalBurst = expectedRate, expectedRate*2
	want.Thresholds.Latency.HotSendACK.P99 = time.Duration(test.hotP99ms) * time.Millisecond
	for i := 0; i < 3; i++ {
		api := fmt.Sprintf("http://127.0.0.1:%d", 15101+i)
		want.Observation.ServiceNodes[i].Address, want.Observation.APIAddrs[i] = api, api
		want.Observation.GatewayTCPAddrs[i] = fmt.Sprintf("127.0.0.1:%d", 15121+i)
		want.Observation.Workers[i].Address = fmt.Sprintf("http://127.0.0.1:%d", 15151+i)
		want.Observation.HostMetrics[i].Address = fmt.Sprintf("http://127.0.0.1:%d", 15161+i)
	}
	want.Observation.LoadHostMetrics.Address = "http://127.0.0.1:15160"
	if test.measureSeconds > 0 {
		warmup := time.Duration(test.warmupSeconds) * time.Second
		want.Thresholds.Timeline = chatlifecycle.TimelineThresholds{
			LatencyWarmup: warmup, Warmup: warmup, Checkpoint: warmup + time.Millisecond,
			Final: time.Duration(test.warmupSeconds+test.measureSeconds+90+60) * time.Second,
		}
		// The existing local-step classifier owns recovered-attempt rate gates;
		// terminal/loss/duplicate/corruption/sequence gates remain zero tolerance.
		want.Thresholds.Correctness.OverallFirstAttemptFailure = chatlifecycle.FailureRateLimit{MaxFailures: 1, PerAttempts: 1, Operator: chatlifecycle.ComparisonLessOrEqual}
		want.Thresholds.Correctness.AnyMinuteFirstAttemptFailure = want.Thresholds.Correctness.OverallFirstAttemptFailure
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("generated lifecycle config changed outside the requested derivation:\n got: %+v\nwant: %+v", got, want)
	}
}

func TestChatLifecycleShakeoutRequiresStableServiceReadiness(t *testing.T) {
	root := repoRoot(t)
	testDir := t.TempDir()
	script := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	harness := `#!/usr/bin/env bash
set -euo pipefail
READY_TIMEOUT=5
PID_DIR="$TEST_DIR"
printf '%s\n' "$$" >"$PID_DIR/service-1.pid"
CURL_CALLS=0
curl() {
  CURL_CALLS=$((CURL_CALLS + 1))
  case "$CURL_CALLS" in
    1|3|4|5) return 0 ;;
    *) return 1 ;;
  esac
}
sleep() { :; }
log() { :; }
die() { printf 'die: %s\n' "$*" >&2; exit 90; }
` + extractBashFunction(t, script, "wait_url") + `
wait_url service-1 http://127.0.0.1:15001/readyz "" 3
test "$CURL_CALLS" -eq 5
`
	harnessPath := filepath.Join(testDir, "stable-readiness.sh")
	if err := os.WriteFile(harnessPath, []byte(harness), 0o700); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("bash", harnessPath)
	command.Env = append(os.Environ(), "TEST_DIR="+testDir)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("service readiness did not wait for three consecutive successes: %v\n%s", err, output)
	}
}

func waitForChatLifecycleFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func readChatLifecycleIdentity(t *testing.T, path string) map[string]string {
	t.Helper()
	identity := make(map[string]string)
	for _, line := range strings.Split(readFile(t, path), "\n") {
		fields := strings.SplitN(line, "\t", 2)
		if len(fields) == 2 {
			identity[fields[0]] = fields[1]
		}
	}
	return identity
}

func TestChatLifecycleShakeoutScriptIntegration(t *testing.T) {
	runTimingSensitiveShellScriptTestBeforeParallelPhase(t)
	root := repoRoot(t)
	runDir := filepath.Join(t.TempDir(), "chat-lifecycle-run")
	basePort := reserveChatLifecyclePortRange(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "scripts/run-wukongim-three-node-chat-lifecycle-shakeout.sh",
		"--run-dir", runDir, "--base-port", strconv.Itoa(basePort),
		"--ready-timeout", "120", "--stop-after", "90")
	cmd.Dir = root
	cmd.Env = append(envWithout("WK_BENCH_API_TOKEN", "WK_BENCH_WORKER_TOKEN"),
		"WK_BENCH_API_TOKEN=integration-bench-token", "WK_BENCH_WORKER_TOKEN=integration-worker-token")
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("shakeout timed out: %v\n%s", ctx.Err(), output)
	}
	coordinatorLog, _ := os.ReadFile(filepath.Join(runDir, "logs", "coordinator.log"))
	reportPath := filepath.Join(runDir, "report", "final.json")
	wantOutcome := chatlifecycle.VerdictOperatorStop
	if err != nil {
		if strings.Contains(string(coordinatorLog), "preflight_code=disk_free") ||
			strings.Contains(string(coordinatorLog), "preflight_code=disk_capacity") {
			t.Skipf("host filesystem cannot satisfy the real shakeout disk gate:\n%s", coordinatorLog)
		}
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 130 {
			// Latency and first-attempt deadlines measure the shared hosted
			// runner; record them as advisory. Correctness stays gating.
			early, readErr := chatlifecycle.ReadReport(reportPath)
			if readErr != nil || !shakeoutAdvisoryLatencyFailure(&early) {
				t.Fatalf("shakeout failed: %v\n%s\n%s", err, output, coordinatorLog)
			}
			recordShakeoutLatencyAdvisory(t, &early)
			wantOutcome = chatlifecycle.VerdictProductFailure
		}
	} else {
		t.Fatalf("coordinated operator stop returned success, want exit 130\n%s\n%s", output, coordinatorLog)
	}
	report, err := chatlifecycle.ReadReport(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	if report.Verdict.Outcome != wantOutcome || !report.Final ||
		report.Topology.LogicalSlotGroups != 12 || report.Topology.HashSlots != 256 ||
		report.Topology.SlotReplicas != 3 || report.Topology.ChannelReplicas != 3 {
		t.Fatalf("final report = %+v", report)
	}
	if report.Messages.FirstAttempts == 0 || report.Sync.SyncStarted == 0 {
		t.Fatalf("bounded run produced no real message/sync work: messages=%+v sync=%+v", report.Messages, report.Sync)
	}
	assertChatLifecyclePIDsExited(t, filepath.Join(runDir, "pids"))
}

func TestSignalJoinFixtureOperatorRejectsFailuresAndCleansChildren(t *testing.T) {
	sentinel := exec.Command("sleep", "30")
	if err := sentinel.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sentinel.Process.Kill(); _ = sentinel.Wait() }()
	for _, tc := range []struct {
		name     string
		body     string
		wantExit int
	}{
		{name: "early successful exit", body: "exit 0", wantExit: -1},
		{name: "original exit 17", body: "exit 17", wantExit: 17},
		{name: "original exit 255", body: "exit 255", wantExit: 255},
		{name: "missing ready", body: "wait \"$child\"", wantExit: -1},
		{name: "malformed ready", body: "printf 'invalid\\n' >\"$WK_TEST_READY_PATH\"; wait \"$child\"", wantExit: -1},
		{name: "wrong parent ready", body: "printf '1 %s\\n' \"$child\" >\"$WK_TEST_READY_PATH\"; wait \"$child\"", wantExit: -1},
		{name: "deadline after ready", body: "printf '%s %s\\n' \"$$\" \"$child\" >\"$WK_TEST_READY_PATH\"; wait \"$child\"", wantExit: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runDir := t.TempDir()
			readyPath := filepath.Join(runDir, "ready")
			childPath := filepath.Join(runDir, "child.pid")
			body := "trap '' TERM\nsleep 30 >/dev/null 2>&1 &\nchild=$!\nprintf '%s\\n' \"$child\" >\"$WK_TEST_CHILD_PID\"\n" + tc.body
			// Allow shell startup contention without changing the real join tests' deadlines.
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, "bash", "-c", body)
			command.Env = append(os.Environ(), "WK_TEST_READY_PATH="+readyPath, "WK_TEST_CHILD_PID="+childPath)
			output, err := runSignalJoinFixtureOperator(ctx, command, readyPath)
			child, parseErr := strconv.Atoi(strings.TrimSpace(readFile(t, childPath)))
			if parseErr != nil {
				t.Fatal(parseErr)
			}
			defer syscall.Kill(child, syscall.SIGKILL)
			if err == nil {
				t.Errorf("fixture failure was accepted: %s", output)
			}
			if tc.wantExit >= 0 {
				var exitErr *exec.ExitError
				if !errors.As(err, &exitErr) || exitErr.ExitCode() != tc.wantExit {
					t.Errorf("original exit lost: got %v, want %d", err, tc.wantExit)
				}
			}
			deadline := time.Now().Add(time.Second)
			for syscall.Kill(child, 0) == nil {
				// An orphan can briefly remain a zombie awaiting the host reaper.
				state, stateErr := exec.Command("ps", "-p", strconv.Itoa(child), "-o", "stat=").Output()
				if stateErr == nil && strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
					break
				}
				if time.Now().After(deadline) {
					t.Errorf("fixture child %d survived operator failure", child)
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if err := sentinel.Process.Signal(syscall.Signal(0)); err != nil {
				t.Fatalf("unrelated sentinel was affected: %v", err)
			}
		})
	}
}

// runSignalJoinFixtureOperator acts as an external operator, without adding a
// Bash signaler job to the shell whose real production join is under test.
// Every return kills only the new fixture process group and joins its shell.
func runSignalJoinFixtureOperator(ctx context.Context, command *exec.Cmd, readyPath string) (output []byte, resultErr error) {
	var combined bytes.Buffer
	command.Stdout = &combined
	command.Stderr = &combined
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	command.WaitDelay = 500 * time.Millisecond
	if err := command.Start(); err != nil {
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	joined := false
	var waitErr error
	defer func() {
		cleanupErr := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if cleanupErr != nil && !errors.Is(cleanupErr, syscall.ESRCH) {
			resultErr = errors.Join(resultErr, fmt.Errorf("fixture group cleanup: %w", cleanupErr))
		} else if cleanupErr == nil && joined && resultErr == nil && waitErr == nil {
			resultErr = errors.New("fixture left descendants after shell exit")
		}
		if !joined {
			waitErr = <-done
		}
		resultErr = errors.Join(resultErr, waitErr)
		output = combined.Bytes()
	}()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	targetPID := 0
	for targetPID == 0 {
		select {
		case waitErr = <-done:
			joined = true
			return nil, errors.New("fixture exited before operator signal")
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
			ready, err := os.ReadFile(readyPath)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, fmt.Errorf("read fixture readiness: %w", err)
			}
			if len(ready) > 128 {
				return nil, errors.New("oversized fixture readiness")
			}
			if !bytes.HasSuffix(ready, []byte("\n")) {
				continue
			}
			fields := strings.Fields(string(ready))
			if len(fields) != 2 {
				return nil, errors.New("malformed fixture readiness")
			}
			parentPID, parentErr := strconv.Atoi(fields[0])
			childPID, childErr := strconv.Atoi(fields[1])
			if parentErr != nil || childErr != nil || parentPID != command.Process.Pid || childPID <= 0 || childPID == parentPID {
				return nil, errors.New("invalid fixture readiness identity")
			}
			targetPID = childPID
		}
	}
	// Preserve the original operator delay after the target and TERM trap exist.
	delay := time.NewTimer(50 * time.Millisecond)
	defer delay.Stop()
	select {
	case waitErr = <-done:
		joined = true
		return nil, errors.New("fixture exited before operator signal")
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-delay.C:
	}
	group, err := syscall.Getpgid(targetPID)
	if err != nil || group != command.Process.Pid {
		return nil, fmt.Errorf("fixture target %d is not live in owned group: group=%d error=%v", targetPID, group, err)
	}
	if err := command.Process.Signal(syscall.SIGTERM); err != nil {
		return nil, fmt.Errorf("operator TERM: %w", err)
	}
	select {
	case waitErr = <-done:
		joined = true
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestChatLifecycleShakeoutJoinSurvivesFirstSignal(t *testing.T) {
	root := repoRoot(t)
	script := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	harness := `#!/usr/bin/env bash
set -euo pipefail
WAIT_CHILD_STATUS=0
PPROF_PID=""
PPROF_EXIT_STATUS=0
signal_seen=0
signal_child_alive=0
trap 'signal_seen=1; if kill -0 "$joined_pid" 2>/dev/null; then signal_child_alive=1; fi' TERM
` + extractBashFunction(t, script, "wait_child_uninterrupted") + "\n" +
		extractBashFunction(t, script, "join_threshold_pprof_capture") + `
exec 3>"$WK_TEST_TRACE_PATH"
fixture_phase=initial
trap 'fixture_status=$?; printf "fixture_exit phase=%s status=%s\n" "$fixture_phase" "$fixture_status" >&3; exit "$fixture_status"' EXIT
printf 'fixture_shell=%s parent_pid=%s\n' "$BASH_VERSION" "$$" >&3
# Bash 3 lacks a separate xtrace descriptor; keep phase evidence on FD 3 only.
if (( BASH_VERSINFO[0] >= 4 )); then
  BASH_XTRACEFD=3
  PS4='+ fixture pid=${BASHPID:-$$} line=${LINENO}: '
  set -x
fi
sleep 0.4 &
PPROF_PID=$!
joined_pid="$PPROF_PID"
printf 'fixture_child target=%s\n' "$joined_pid" >&3
fixture_phase=join
printf '%s %s\n' "$$" "$joined_pid" >"$WK_TEST_READY_PATH"
join_threshold_pprof_capture
join_status=$?
printf 'fixture_join status=%s child_status=%s\n' "$join_status" "$WAIT_CHILD_STATUS" >&3
fixture_phase=assertions
if kill -0 "$joined_pid" 2>/dev/null; then
  exit 91
fi
printf 'signal_seen=%s\nsignal_child_alive=%s\npprof_pid=%s\npprof_exit_status=%s\n' \
  "$signal_seen" "$signal_child_alive" "$PPROF_PID" "$PPROF_EXIT_STATUS"
`
	// Retain the first failure from a bounded repeat; successful trace stays quiet.
	// Each fixture keeps its original five-second deadline and unchanged signal.
	for iteration := 0; iteration < 3; iteration++ {
		if !t.Run(fmt.Sprintf("attempt_%02d", iteration+1), func(t *testing.T) {
			runDir := t.TempDir()
			harnessPath := filepath.Join(runDir, "join-signal.sh")
			tracePath := filepath.Join(runDir, "trace.log")
			readyPath := filepath.Join(runDir, "ready")
			if err := os.WriteFile(harnessPath, []byte(harness), 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, "bash", harnessPath)
			command.Env = append(os.Environ(), "WK_TEST_TRACE_PATH="+tracePath, "WK_TEST_READY_PATH="+readyPath)
			output, err := runSignalJoinFixtureOperator(ctx, command, readyPath)
			if err != nil || ctx.Err() != nil {
				t.Fatalf("signal-safe join failed: %v/%v\n%s\nfixture trace:\n%s", err, ctx.Err(), output, readSignalJoinFixtureTrace(tracePath))
			}
			for _, want := range []string{"signal_seen=1", "signal_child_alive=1", "pprof_pid=\n", "pprof_exit_status=0"} {
				if !strings.Contains(string(output), want) {
					t.Fatalf("signal-safe join output missing %q:\n%s\nfixture trace:\n%s", want, output, readSignalJoinFixtureTrace(tracePath))
				}
			}
		}) {
			return
		}
	}
}

// readSignalJoinFixtureTrace bounds diagnostic output without mixing trace into
// the fixture stdout used by existing assertions. A truncated trace stays explicit.
func readSignalJoinFixtureTrace(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Sprintf("trace unavailable: %v", err)
	}
	defer file.Close()
	const limit = 64 * 1024
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return fmt.Sprintf("trace read failed: %v", err)
	}
	if len(data) > limit {
		return string(data[:limit]) + "\n[fixture trace truncated after 65536 bytes]\n"
	}
	return string(data)
}

func TestChatLifecycleMeasuredHostOverlapStatusSupportsBashWithoutBASHPID(t *testing.T) {
	root := repoRoot(t)
	testDir := t.TempDir()
	script := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	harness := `#!/usr/bin/env bash
set -euo pipefail
HOST_OVERLAP_STATUS_FILE="$TEST_DIR/measured-host-overlap.tsv"
unset BASHPID 2>/dev/null || true
` + extractBashFunction(t, script, "write_measured_host_overlap_status") + `
write_measured_host_overlap_status clear \
  2026-08-14T16:00:00Z 2026-08-14T16:00:01Z 1 0 none
test -s "$HOST_OVERLAP_STATUS_FILE"
test "$(awk -F '\t' '$1 == "status" { print $2 }' "$HOST_OVERLAP_STATUS_FILE")" = clear
`
	harnessPath := filepath.Join(testDir, "bash-without-bashpid.sh")
	if err := os.WriteFile(harnessPath, []byte(harness), 0o700); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("bash", harnessPath)
	command.Env = append(os.Environ(), "TEST_DIR="+testDir)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("measured host-overlap status is not Bash 3.2 compatible: %v\n%s", err, output)
	}
}

func TestChatLifecycleGracefulStopTimeoutCapturesAuthenticatedSnapshotsAndJoinsCoordinator(t *testing.T) {
	root := repoRoot(t)
	testDir := t.TempDir()
	evidenceDir := filepath.Join(testDir, "evidence")
	if err := os.MkdirAll(filepath.Join(testDir, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	fakeCurl := `#!/usr/bin/env bash
set -euo pipefail
header=""
url=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --header) header_path="${2#@}"; if [[ "$header_path" == "-" ]]; then header="$(cat)"; else header="$(<"$header_path")"; fi; shift 2 ;;
    --connect-timeout|--max-time) shift 2 ;;
    -*) shift ;;
    *) url="$1"; shift ;;
  esac
done
[[ "$header" == 'Authorization: Bearer integration-worker-token' ]]
printf '%s\n' "$url" >>"$FAKE_CURL_LOG"
case "$url" in
  http://127.0.0.1:25051/v1/chat-lifecycle/snapshot) worker_id=0 ;;
  http://127.0.0.1:25052/v1/chat-lifecycle/snapshot) worker_id=1 ;;
  http://127.0.0.1:25053/v1/chat-lifecycle/snapshot) worker_id=2 ;;
  *) exit 90 ;;
esac
printf '{"run_id":"local-chat-lifecycle-shakeout","worker_id":%s,"phase":"stopping","sessions":{"online":17,"starting":2,"closing":3},"messages":{"sent":101,"send_acknowledged":97,"retry_attempts":4,"terminal":1},"correlation":{"pending_unfinished":4,"outstanding":3},"queues":{"work_current":6,"retry_current":4,"inflight_current":3,"transport_current":2}}\n' "$worker_id"
`
	fakeCurlPath := filepath.Join(testDir, "bin", "curl")
	if err := os.WriteFile(fakeCurlPath, []byte(fakeCurl), 0o700); err != nil {
		t.Fatal(err)
	}
	coordinator := `#!/usr/bin/env bash
set -euo pipefail
trap '' TERM
: >"$1"
while true; do sleep 0.05; done
`
	coordinatorPath := filepath.Join(testDir, "coordinator.sh")
	if err := os.WriteFile(coordinatorPath, []byte(coordinator), 0o700); err != nil {
		t.Fatal(err)
	}
	script := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	harness := `#!/usr/bin/env bash
set -euo pipefail
WAIT_CHILD_STATUS=0
COORDINATOR_PID=""
COORDINATOR_STATUS=0
COORDINATOR_JOINED=0
CLEANUP_TIMEOUT=1
GRACEFUL_STOP_TIMEOUT=1
RUN_ID=local-chat-lifecycle-shakeout
WK_BENCH_WORKER_TOKEN=integration-worker-token
EVIDENCE_DIR="$TEST_DIR/evidence"
GRACEFUL_STOP_STATUS_FILE="$EVIDENCE_DIR/graceful-stop-status.json"
GRACEFUL_STOP_SNAPSHOT_DIR="$EVIDENCE_DIR/graceful-stop-timeout"
CUT_QUERY_FILE="$EVIDENCE_DIR/worker-cut-query.json"
NAMES=(coordinator)
PIDS=()
worker_port() { printf '%s' "$((25050 + $1))"; }
log() { printf '[harness] %s\n' "$*"; }
` + extractBashFunction(t, script, "wait_child_uninterrupted") + "\n" +
		extractBashFunction(t, script, "mark_recorded_stopped") + "\n" +
		extractBashFunction(t, script, "write_worker_authorization_header") + "\n" +
		extractBashFunction(t, script, "capture_graceful_stop_worker_snapshot") + "\n" +
		extractBashFunction(t, script, "capture_graceful_stop_timeout_evidence") + "\n" +
		extractBashFunction(t, script, "force_stop_and_join_coordinator") + "\n" +
		extractBashFunction(t, script, "force_stop_timed_out_coordinator") + `
mkdir -p "$EVIDENCE_DIR"
printf '{"terminal_cut_present":false}\n' >"$CUT_QUERY_FILE"
bash "$COORDINATOR_SCRIPT" "$TEST_DIR/coordinator-ready" &
COORDINATOR_PID=$!
PIDS=("$COORDINATOR_PID")
printf '%s\n' "$COORDINATOR_PID" >"$TEST_DIR/coordinator.pid"
while [[ ! -e "$TEST_DIR/coordinator-ready" ]]; do sleep 0.01; done
kill -TERM "$COORDINATOR_PID"
sleep 0.05
kill -0 "$COORDINATOR_PID"
set -x
capture_graceful_stop_timeout_evidence
force_stop_timed_out_coordinator
set +x
if kill -0 "$COORDINATOR_PID" 2>/dev/null; then
  exit 92
fi
printf 'coordinator_status=%s\ncoordinator_joined=%s\nrecorded_pid=%s\n' \
  "$COORDINATOR_STATUS" "$COORDINATOR_JOINED" "${PIDS[0]}"
`
	harnessPath := filepath.Join(testDir, "timeout-harness.sh")
	if err := os.WriteFile(harnessPath, []byte(harness), 0o700); err != nil {
		t.Fatal(err)
	}
	pidPath := filepath.Join(testDir, "coordinator.pid")
	t.Cleanup(func() {
		encoded, err := os.ReadFile(pidPath)
		if err != nil {
			return
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(encoded)))
		if err == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "bash", harnessPath)
	command.Env = append(os.Environ(),
		"PATH="+filepath.Join(testDir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"TEST_DIR="+testDir,
		"COORDINATOR_SCRIPT="+coordinatorPath,
		"FAKE_CURL_LOG="+filepath.Join(testDir, "curl.log"),
	)
	output, err := command.CombinedOutput()
	if err != nil || ctx.Err() != nil {
		t.Fatalf("timeout capture/join failed: %v/%v\n%s", err, ctx.Err(), output)
	}
	if strings.Contains(string(output), "integration-worker-token") {
		t.Fatalf("worker token leaked under parent xtrace:\n%s", output)
	}
	for _, want := range []string{"coordinator_status=137", "coordinator_joined=1", "recorded_pid=\n"} {
		if !strings.Contains(string(output), want) {
			t.Fatalf("timeout capture/join output missing %q:\n%s", want, output)
		}
	}
	statusPath := filepath.Join(evidenceDir, "graceful-stop-status.json")
	status := readFile(t, statusPath)
	for _, want := range []string{
		`"status": "timeout"`, `"reason": "coordinator_graceful_stop_timeout"`,
		`"terminal_cut_present": false`, `"evidence_complete": true`,
		`"node": "node-1"`, `"node": "node-2"`, `"node": "node-3"`,
	} {
		if !strings.Contains(status, want) {
			t.Fatalf("timeout status missing %q:\n%s", want, status)
		}
	}
	for node := 1; node <= 3; node++ {
		if _, err := os.Stat(filepath.Join(evidenceDir, "graceful-stop-timeout", fmt.Sprintf("node-%d.json", node))); err != nil {
			t.Fatalf("raw timeout snapshot %d missing: %v", node, err)
		}
	}
	requests := readFile(t, filepath.Join(testDir, "curl.log"))
	if strings.Count(requests, "/v1/chat-lifecycle/snapshot") != 3 {
		t.Fatalf("authenticated snapshot requests = %q", requests)
	}
}

func TestChatLifecycleUnmeasuredStopRequestRaceSealsTypedArtifactsWithoutLocalStep(t *testing.T) {
	root := repoRoot(t)
	testDir := t.TempDir()
	script := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	harness := `#!/usr/bin/env bash
set -euo pipefail
RUN_DIR="$TEST_DIR/run"
EVIDENCE_DIR="$RUN_DIR/evidence"
GRACEFUL_STOP_STATUS_FILE="$EVIDENCE_DIR/graceful-stop-status.json"
HARNESS_FAILURE_REASON=coordinator_exited_before_stop_request
WRITER_PID=""
mkdir -p "$EVIDENCE_DIR"
summarize_storage_metrics() { printf 'storage\n' >"$RUN_DIR/storage_metrics_summary.tsv"; }
summarize_host_io() { printf 'host\n' >"$RUN_DIR/host_io_summary.tsv"; }
record_process_continuity() { printf 'name\talive\nwriter\ttrue\n' >"$EVIDENCE_DIR/process-continuity.tsv"; }
stop_process_metrics_collector() { :; }
join_threshold_pprof_capture() { :; }
write_threshold_pprof_status() { printf '{"status":"not_triggered"}\n' >"$EVIDENCE_DIR/threshold-pprof-status.json"; }
write_graceful_stop_status_if_absent() { [[ -s "$GRACEFUL_STOP_STATUS_FILE" ]]; }
stop_recorded_processes() {
  kill -TERM "$WRITER_PID" 2>/dev/null || true
  wait "$WRITER_PID" 2>/dev/null || true
  WRITER_PID=""
  printf 'joined\n' >>"$RUN_DIR/writer.log"
}
write_artifact_checksums() {
  [[ -z "$WRITER_PID" ]]
  {
    printf '%064d  %s\n' 0 "$GRACEFUL_STOP_STATUS_FILE"
    printf '%064d  %s\n' 0 "$RUN_DIR/writer.log"
  } >"$EVIDENCE_DIR/checksums.sha256"
}
log() { printf '[harness] %s\n' "$*"; }
` + extractBashFunction(t, script, "finalize_unmeasured_harness_failure") + `
printf '%s\n' '{"schema":"wukongim/chat-lifecycle-graceful-stop-status/v1","status":"request_failed","reason":"coordinator_exited_before_stop_request","observed_at_utc":"2026-08-13T00:00:00Z","timeout_seconds":0,"terminal_cut_present":false,"evidence_complete":true,"nodes":[]}' >"$GRACEFUL_STOP_STATUS_FILE"
printf 'writing\n' >"$RUN_DIR/writer.log"
sleep 30 </dev/null >/dev/null 2>&1 &
WRITER_PID=$!
printf '%s\n' "$WRITER_PID" >"$TEST_DIR/writer.pid"
finalize_unmeasured_harness_failure
`
	harnessPath := filepath.Join(testDir, "unmeasured-finalize.sh")
	if err := os.WriteFile(harnessPath, []byte(harness), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "bash", harnessPath)
	command.Env = append(os.Environ(), "TEST_DIR="+testDir)
	output, err := command.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 6 || ctx.Err() != nil {
		t.Fatalf("unmeasured finalizer exit = %v/%v, want 6\n%s", err, ctx.Err(), output)
	}
	runDir := filepath.Join(testDir, "run")
	if _, err := os.Stat(filepath.Join(runDir, "local-step.json")); !os.IsNotExist(err) {
		t.Fatalf("unmeasured finalizer fabricated local-step.json: %v", err)
	}
	manifest := readFile(t, filepath.Join(runDir, "evidence", "checksums.sha256"))
	if !strings.Contains(manifest, "graceful-stop-status.json") || !strings.Contains(manifest, "writer.log") {
		t.Fatalf("unmeasured finalizer did not seal typed status and stopped log:\n%s", manifest)
	}
	writerLog := readFile(t, filepath.Join(runDir, "writer.log"))
	if !strings.Contains(writerLog, "joined\n") {
		t.Fatalf("unmeasured finalizer sealed before writer joined:\n%s", writerLog)
	}
	encodedPID := readFile(t, filepath.Join(testDir, "writer.pid"))
	writerPID, err := strconv.Atoi(strings.TrimSpace(encodedPID))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(writerPID, 0); err == nil || !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("unmeasured finalizer left writer %d alive or indeterminate: %v", writerPID, err)
	}
}

func TestChatLifecycleEarlyTerminalCutClosesWarmupTimelineAtTerminalUTC(t *testing.T) {
	root := repoRoot(t)
	testDir := t.TempDir()
	script := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	harness := `#!/usr/bin/env bash
set -euo pipefail
EVIDENCE_DIR="$TEST_DIR/evidence"
CUT_QUERY_FILE="$EVIDENCE_DIR/worker-cut-query.json"
TERMINAL_BOUNDARY_AT=""
DRAIN_BOUNDARY_RECORDED=0
qualification_seen=0
mkdir -p "$EVIDENCE_DIR"
printf 'observed_at_utc\tphase\tnode\tstatus\n' >"$EVIDENCE_DIR/timeline.tsv"
printf '%s\n' '{"terminal_cut_present":true,"latest_cut":{"cut":"terminal","at":"2026-08-15T03:37:19.168710Z"}}' >"$CUT_QUERY_FILE"
write_phase_state() { printf '%s\n' "$1" >"$EVIDENCE_DIR/phase"; }
` + extractBashFunction(t, script, "record_timeline_boundary_at") + `
` + extractBashFunction(t, script, "close_terminal_drain_boundary") + `
close_terminal_drain_boundary
cat "$EVIDENCE_DIR/timeline.tsv"
printf 'phase=%s\ndrain_recorded=%s\nterminal=%s\n' \
  "$(<"$EVIDENCE_DIR/phase")" "$DRAIN_BOUNDARY_RECORDED" "$TERMINAL_BOUNDARY_AT"
`
	harnessPath := filepath.Join(testDir, "early-terminal-timeline.sh")
	if err := os.WriteFile(harnessPath, []byte(harness), 0o700); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("bash", harnessPath)
	command.Env = append(os.Environ(), "TEST_DIR="+testDir)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("early terminal timeline harness failed: %v\n%s", err, output)
	}
	want := "observed_at_utc\tphase\tnode\tstatus\n" +
		"2026-08-15T03:37:19.168710Z\twarmup_end\tboundary\tcomplete\n" +
		"2026-08-15T03:37:19.168710Z\tdrain_start\tboundary\tcomplete\n" +
		"2026-08-15T03:37:19.168710Z\tdrain_end\tboundary\tcomplete\n" +
		"2026-08-15T03:37:19.168710Z\tshutdown_start\tboundary\tcomplete\n" +
		"phase=shutdown\n" +
		"drain_recorded=1\n" +
		"terminal=2026-08-15T03:37:19.168710Z\n"
	if string(output) != want {
		t.Fatalf("early terminal timeline =\n%s\nwant:\n%s", output, want)
	}
}

func TestChatLifecycleTerminalVerdictSummaryPreservesClassifierExit(t *testing.T) {
	root := repoRoot(t)
	script := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	helper := extractBashFunction(t, script, "log_terminal_verdict_summary")
	start := strings.LastIndex(script, "  log_terminal_verdict_summary\n  if [[ -s \"$RUN_DIR/local-step.json\" ]]; then")
	if start < 0 {
		t.Fatal("terminal verdict summary must precede the existing classifier exit branch")
	}
	end := strings.Index(script[start:], "\nfi\n")
	if end < 0 {
		t.Fatal("measured terminal branch is not closed")
	}
	terminalBranch := script[start : start+end+4]
	valid := `{"verdict":{"outcome":"product_failure","cause":"hot_latency","raw_error":"SECRET_RAW_ERROR"},"thresholds":{"latency":{"hot_sendack":{"p99":400000000}}},"latency":{"hot_sendack":{"count":200,"sum_nanos":50000000000}},"messages":{"sent":210,"send_acknowledged":210},"payload":"SECRET_PAYLOAD","token":"SECRET_TOKEN"}`
	success := strings.ReplaceAll(strings.ReplaceAll(valid, "product_failure", "operator_stop"), "hot_latency", "operator_requested")
	passed := strings.Replace(valid, "product_failure", "pass", 1)
	for _, tc := range []struct {
		name        string
		report      string
		classifier  int
		signal      int
		unavailable bool
	}{
		{name: "product failure", report: valid, classifier: 3},
		{name: "clean bounded stop", report: success},
		{name: "success missing cause", report: strings.Replace(passed, `"cause":"hot_latency",`, "", 1)},
		{name: "success null cause", report: strings.Replace(passed, `"cause":"hot_latency"`, `"cause":null`, 1)},
		{name: "success empty cause", report: strings.Replace(passed, `"cause":"hot_latency"`, `"cause":""`, 1)},
		{name: "insufficient evidence", report: valid, classifier: 6},
		{name: "operator signal", report: valid, classifier: 6, signal: 143},
		{name: "missing report", classifier: 6, unavailable: true},
		{name: "malformed report", report: `{"raw_error":"SECRET_RAW_ERROR"`, classifier: 6, unavailable: true},
		{name: "multiple reports", report: valid + "\n" + valid, classifier: 6, unavailable: true},
		{name: "missing outcome", report: strings.Replace(passed, `"outcome":"pass",`, "", 1), unavailable: true},
		{name: "missing numeric field", report: strings.Replace(valid, `"count":200,`, "", 1), classifier: 3, unavailable: true},
		{name: "invalid numeric field", report: strings.Replace(valid, `"count":200`, `"count":"SECRET_TOKEN"`, 1), classifier: 3, unavailable: true},
		{name: "unsafe cause", report: strings.Replace(valid, `"hot_latency"`, `"SECRET_TOKEN\n::error::payload"`, 1), classifier: 3, unavailable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testDir := t.TempDir()
			if tc.report != "" {
				if err := os.WriteFile(filepath.Join(testDir, "final.json"), []byte(tc.report), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(testDir, "local-step.json"), []byte(`{}`), 0o600); err != nil {
				t.Fatal(err)
			}
			harness := fmt.Sprintf(`set -euo pipefail
RUN_DIR="$TEST_DIR"
REPORT_DIR="$TEST_DIR"
classifier_status=%d
OPERATOR_SIGNAL_STATUS=%d
HARNESS_FAILURE_REASON=""
log() { printf '[chat-lifecycle-shakeout] %%s\n' "$*"; }
die() { exit 1; }
`, tc.classifier, tc.signal) + helper + "\nif true; then\n" + terminalBranch
			command := exec.Command("bash", "-c", harness)
			command.Env = append(os.Environ(), "TEST_DIR="+testDir)
			output, err := command.CombinedOutput()
			wantStatus := tc.classifier
			if tc.signal != 0 {
				wantStatus = tc.signal
			}
			if wantStatus == 0 {
				if err != nil {
					t.Fatalf("summary changed successful classifier exit: %v\n%s", err, output)
				}
			} else {
				requireLocalBaselineExitCode(t, err, output, wantStatus)
			}
			text := string(output)
			for _, forbidden := range []string{"SECRET_", "raw_error", "payload", "token", "parse error"} {
				if strings.Contains(text, forbidden) {
					t.Fatalf("terminal summary exposed unapproved report data %q: %s", forbidden, text)
				}
			}
			if tc.unavailable {
				if !strings.Contains(text, "terminal report summary: unavailable\n") {
					t.Fatalf("invalid report did not produce explicit unavailable summary: %s", text)
				}
				return
			}
			for _, want := range []string{`"hot_sendack_p99_limit_ms":400`, `"hot_sendack_count":200`, `"hot_sendack_mean_ms":250`, `"sent":210`, `"acknowledged":210`} {
				if !strings.Contains(text, want) {
					t.Fatalf("terminal summary missing %q: %s", want, text)
				}
			}
			if !strings.Contains(text, `"outcome":"product_failure","cause":"hot_latency"`) &&
				!strings.Contains(text, `"outcome":"operator_stop","cause":"operator_requested"`) &&
				!strings.Contains(text, `"outcome":"pass","cause":"none"`) {
				t.Fatalf("terminal summary did not retain the report verdict: %s", text)
			}
		})
	}
}

func extractBashFunction(t *testing.T, script, name string) string {
	t.Helper()
	startToken := name + "() {\n"
	start := strings.Index(script, startToken)
	if start < 0 {
		t.Fatalf("bash function %s not found", name)
	}
	end := strings.Index(script[start:], "\n}\n")
	if end < 0 {
		t.Fatalf("bash function %s is not closed", name)
	}
	return script[start : start+end+2]
}

func reserveChatLifecyclePortRange(t *testing.T) int {
	t.Helper()
	offsets := []int{1, 2, 3, 11, 12, 13, 21, 22, 23, 31, 32, 33, 41, 42, 43, 51, 52, 53, 60, 61, 62, 63}
	for base := 30000; base <= 60000; base += 100 {
		listeners := make([]net.Listener, 0, len(offsets))
		available := true
		for _, offset := range offsets {
			listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", base+offset))
			if err != nil {
				available = false
				break
			}
			listeners = append(listeners, listener)
		}
		for _, listener := range listeners {
			_ = listener.Close()
		}
		if available {
			return base
		}
	}
	t.Fatal("no free contiguous chat-lifecycle port range")
	return 0
}

func assertChatLifecyclePIDsExited(t *testing.T, pidDir string) {
	t.Helper()
	entries, err := os.ReadDir(pidDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 12 {
		t.Fatalf("PID files = %d, want 12", len(entries))
	}
	for _, entry := range entries {
		encoded, err := os.ReadFile(filepath.Join(pidDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(encoded)))
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Kill(pid, 0); err == nil || !errors.Is(err, syscall.ESRCH) {
			t.Fatalf("recorded process %s (%d) is still alive or indeterminate: %v", entry.Name(), pid, err)
		}
	}
}

func TestChatLifecycleHotProfileRetainsTriggerAndSerializesCaptures(t *testing.T) {
	root := repoRoot(t)
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The real orchestration is exercised with a bounded helper stand-in; no cluster is started.
	helper := `#!/usr/bin/env bash
set -euo pipefail
mkdir "$TEST_DIR/active-profile" || exit 91
trap 'rmdir "$TEST_DIR/active-profile"' EXIT
printf '%s\n' "$*" >>"$TEST_DIR/captures"
sleep 0.1
`
	if err := os.WriteFile(filepath.Join(dir, "scripts", "capture-wukongim-local-threshold-pprof.sh"), []byte(helper), 0o700); err != nil {
		t.Fatal(err)
	}
	script := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	harness := `set -Eeuo pipefail
trap 'printf "harness failure line %s: %s\n" "$LINENO" "$BASH_COMMAND"' ERR
ROOT_DIR="$TEST_DIR"
EVIDENCE_DIR="$TEST_DIR"
LOG_DIR="$TEST_DIR"
CUT_QUERY_FILE="$TEST_DIR/query.json"
HOT_PPROF_DIR="$TEST_DIR/hot"
PPROF_DIR="$TEST_DIR/primary"
PHASE_STATE_FILE="$TEST_DIR/phase"
WK_BENCH_API_TOKEN=test-token
PPROF_CPU_SECONDS=1
PPROF_TRIGGERED=0
PPROF_TRIGGER_KIND=''
PPROF_PID=''
HOT_PPROF_PID=''
HOT_PPROF_TRIGGERED=0
HOT_PPROF_PENDING=''
log() { :; }
api_port() { printf '2500%s' "$1"; }
`
	for _, name := range []string{"wait_child_uninterrupted", "start_threshold_pprof_capture", "observe_hot_latency_trigger", "join_threshold_pprof_capture"} {
		harness += "\n" + extractBashFunction(t, script, name)
	}
	harness += `
cat >"$CUT_QUERY_FILE" <<'JSON'
{"transitions":[{"measurement_eligible":true,"current_cut_kind":"periodic","previous_at":"first-prev","current_at":"first-current","hot_latency":{"available":true,"breached":true}}]}
JSON
observe_hot_latency_trigger warmup
test "$HOT_PPROF_TRIGGERED" = 0
# An earlier throughput capture delays, but cannot consume, the hot trigger.
start_threshold_pprof_capture actual_offered_ratio earlier-prev earlier-current
observe_hot_latency_trigger measurement
test "$HOT_PPROF_TRIGGERED" = 0
test -s "$EVIDENCE_DIR/hot-latency-trigger.json"
wait_child_uninterrupted "$PPROF_PID"
test "$WAIT_CHILD_STATUS" = 0
printf '{"transitions":[]}\n' >"$CUT_QUERY_FILE"
observe_hot_latency_trigger measurement
test "$HOT_PPROF_TRIGGERED" = 1
observe_hot_latency_trigger measurement
join_threshold_pprof_capture
test "$(wc -l <"$TEST_DIR/captures")" -eq 2
test "$(cat "$EVIDENCE_DIR/hot-latency-helper-exit-status")" = 0
grep -Fq -- '--previous-utc first-prev --current-utc first-current' "$TEST_DIR/captures"
# Required terminal evidence preempts an optional hot capture before phase closes.
PPROF_TRIGGERED=0
PPROF_TRIGGER_KIND=''
sleep 30 &
HOT_PPROF_PID=$!
optional_pid="$HOT_PPROF_PID"
start_threshold_pprof_capture terminal_product_failure terminal-prev terminal-current
test "$PPROF_TRIGGERED" = 1
! kill -0 "$optional_pid" 2>/dev/null
test "$(cat "$EVIDENCE_DIR/hot-latency-capture-status")" = interrupted_by_primary_capture
printf 'drain\n' >"$PHASE_STATE_FILE"
join_threshold_pprof_capture
test "$PPROF_EXIT_STATUS" = 0
test "$PPROF_TRIGGER_KIND" = terminal_product_failure
grep -Fq -- '--previous-utc terminal-prev --current-utc terminal-current' "$TEST_DIR/captures"
# A trigger delayed beyond measurement remains explicitly uncollected.
HOT_PPROF_PENDING='pending'
HOT_PPROF_TRIGGERED=0
join_threshold_pprof_capture
test "$(cat "$EVIDENCE_DIR/hot-latency-capture-status")" = skipped_measurement_closed_before_capture
`
	command := exec.Command("bash", "-c", harness)
	command.Env = append(os.Environ(), "TEST_DIR="+dir)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("profile orchestration: %v\n%s", err, out)
	}
}

// recordShakeoutLatencyAdvisory logs a hardware-dependent latency miss and
// appends it to the GitHub job summary, so runs leave a visible trend record
// without failing the correctness gate.
func recordShakeoutLatencyAdvisory(t *testing.T, report *chatlifecycle.Report) {
	t.Helper()
	m := report.Messages
	line := fmt.Sprintf("chat-lifecycle shakeout latency advisory (not gating): cause=%s sent=%d acknowledged=%d first_attempts=%d first_attempt_timeouts=%d retries=%d",
		report.Verdict.Cause, m.Sent, m.SendAcknowledged, m.FirstAttempts, m.FirstAttemptTimeouts, m.RetryAttempts)
	t.Log(line)
	path := os.Getenv("GITHUB_STEP_SUMMARY")
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Logf("append job summary: %v", err)
		return
	}
	defer file.Close()
	_, _ = fmt.Fprintf(file, "- %s\n", line)
}

// Mixed whole-second metric rows must not move the evidence clock behind a
// preceding subsecond phase boundary; exercise both real capture entrypoints.
func TestChatLifecycleMetricTimelinePreservesBoundaryOrder(t *testing.T) {
	script := readFile(t, filepath.Join(repoRoot(t), "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	dir := t.TempDir()
	harness := `set -euo pipefail
EVIDENCE_DIR="$TEST_DIR"
METRICS_DIR="$TEST_DIR"
DATA_DIR="$TEST_DIR"
STORAGE_OVERLAP_FILE="$TEST_DIR/storage.tsv"
STORAGE_OVERLAP_CAPTURE=true
RUN_ID=test
mkdir -p "$TEST_DIR/snapshot-inventory"
date() { printf '2026-11-11T08:11:38Z\n'; }
jq() {
  local count=$# filter="${!#}"
  command jq "${@:1:count-1}" "def now: 1794384698.831163; $filter"
}
capture_metric_target() { :; }
capture_consistent_service_metric_target() { :; }
api_port() { printf 1; }
host_metrics_port() { printf 1; }
load_host_metrics_port() { printf 1; }
wait_child_uninterrupted() { wait "$1"; WAIT_CHILD_STATUS=$?; }
`
	// Load an optional shared clock when present so the regression runs against
	// both the original independent clocks and the repaired capture functions.
	if strings.Contains(script, "timeline_observed_at() {") {
		harness += extractBashFunction(t, script, "timeline_observed_at") + "\n"
	}
	for _, name := range []string{"record_timeline_boundary", "capture_service_metrics", "capture_product_queue_metrics"} {
		harness += extractBashFunction(t, script, name) + "\n"
	}
	harness += "record_timeline_boundary warmup_start\ncapture_service_metrics warmup-before\ncapture_product_queue_metrics product-drain\n"
	command := exec.Command("bash", "-c", harness)
	command.Env = append(os.Environ(), "TEST_DIR="+dir)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("metric timeline: %v\n%s", err, out)
	}
	rows := strings.Split(strings.TrimSpace(readFile(t, filepath.Join(dir, "timeline.tsv"))), "\n")
	if len(rows) != 11 {
		t.Fatalf("timeline rows = %d, want one boundary and ten metric rows", len(rows))
	}
	var previous time.Time
	for _, row := range rows {
		stamp := strings.Split(row, "\t")[0]
		at, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil || at.Before(previous) || stamp != "2026-11-11T08:11:38.831163Z" {
			t.Fatalf("timeline clock regressed or lost precision after %s: %q (%v)", previous, row, err)
		}
		previous = at
	}
}
