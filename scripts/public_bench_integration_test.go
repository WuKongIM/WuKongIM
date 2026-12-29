//go:build integration

package scripts_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func signWebhookBody(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestBeforeSendResponderLiveHTTPDelayAndSIGTERMStats(t *testing.T) {
	dir := t.TempDir()
	readyFile := filepath.Join(dir, "ready.json")
	statsFile := filepath.Join(dir, "stats.json")
	secret := "bench-before-send-secret"

	cmd := exec.Command("python3", filepath.Join(publicBenchDir(t), "before-send-responder.py"),
		"--listen", "127.0.0.1:0",
		"--delay-ms", "8",
		"--secret", secret,
		"--ready-file", readyFile,
		"--stats-file", statsFile,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start before-send-responder.py: %v", err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}()

	var ready struct {
		URL string `json:"url"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(readyFile); err == nil && len(raw) > 0 {
			if json.Unmarshal(raw, &ready) == nil && ready.URL != "" {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if ready.URL == "" {
		t.Fatalf("responder did not become ready; stderr=%s", stderr.String())
	}

	payload := []byte(`{"from_uid":"u1","channel_id":"u2","channel_type":1,"client_msg_no":"m1","payload":"aGk="}`)
	ts := strconv.FormatInt(time.Now().Unix(), 10)

	// 1. Forged signature must be rejected with 401.
	forgedReq, _ := http.NewRequest(http.MethodPost, ready.URL+"?event=msg.before_send", bytes.NewReader(payload))
	forgedReq.Header.Set("Content-Type", "application/json")
	forgedReq.Header.Set("X-WK-Timestamp", ts)
	forgedReq.Header.Set("X-WK-Signature", "sha256="+strings.Repeat("0", 64))
	resp, err := http.DefaultClient.Do(forgedReq)
	if err != nil {
		t.Fatalf("forged request error: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged signature status = %d, want 401", resp.StatusCode)
	}

	// 2. Valid HMAC-signed request must honor delay and return {"allow": true}.
	validReq, _ := http.NewRequest(http.MethodPost, ready.URL+"?event=msg.before_send", bytes.NewReader(payload))
	validReq.Header.Set("Content-Type", "application/json")
	validReq.Header.Set("X-WK-Timestamp", ts)
	validReq.Header.Set("X-WK-Signature", signWebhookBody(secret, ts, payload))
	start := time.Now()
	resp, err = http.DefaultClient.Do(validReq)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("valid request error: %v", err)
	}
	var body struct {
		Allow bool `json:"allow"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode allow response: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !body.Allow {
		t.Fatalf("valid response status=%d allow=%v, want 200 true", resp.StatusCode, body.Allow)
	}
	if elapsed < 6*time.Millisecond {
		t.Fatalf("expected >=6ms simulated callback delay, got %v", elapsed)
	}

	// 3. SIGTERM flushes final stats cleanly.
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM: %v", err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("responder exit after SIGTERM: %v (stderr=%s)", err, stderr.String())
	}
	rawStats, err := os.ReadFile(statsFile)
	if err != nil {
		t.Fatalf("read stats file: %v", err)
	}
	var stats struct {
		Requests           int `json:"requests"`
		VerifiedSignatures int `json:"verified_signatures"`
		RejectedSignatures int `json:"rejected_signatures"`
	}
	if err := json.Unmarshal(rawStats, &stats); err != nil {
		t.Fatalf("decode stats: %v", err)
	}
	if stats.Requests != 2 || stats.VerifiedSignatures != 1 || stats.RejectedSignatures != 1 {
		t.Fatalf("unexpected responder stats: %+v", stats)
	}
}

func TestOrchestrateMultiHostFullQualificationStrictRenderWithFakeAdapters(t *testing.T) {
	dir := t.TempDir()
	hostsFile := filepath.Join("..", "configs", "wkbench", "public-suite", "hosts.example.yaml")
	outDir := filepath.Join(dir, "bundle")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	buildValidPublicBundle(t, outDir)
	_ = os.RemoveAll(filepath.Join(outDir, "bench-results"))
	_ = os.RemoveAll(filepath.Join(outDir, "os-telemetry"))

	// Real local Manager backup API test server verifying login -> plan(50 MiB/s, 1 worker) -> start job.
	var (
		mgrMu          sync.Mutex
		mgrLoggedIn    bool
		mgrRepoTested  bool
		mgrPlanUpdated bool
		mgrJobStarted  bool
	)
	mgrSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/manager/login":
			mgrMu.Lock()
			mgrLoggedIn = true
			mgrMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "mgr-jwt-test"})
		case r.Method == http.MethodGet && r.URL.Path == "/manager/backups":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": map[string]any{"plan": map[string]any{"revision": 1}}})
		case r.Method == http.MethodPut && r.URL.Path == "/manager/backups/plan":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			if r.Header.Get("Authorization") != "Bearer mgr-jwt-test" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			mgrMu.Lock()
			mgrPlanUpdated = req["rate_mib_per_second"] == float64(50) && req["workers_per_node"] == float64(1)
			mgrMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"plan": map[string]any{"revision": 2}})
		case r.Method == http.MethodPost && r.URL.Path == "/manager/backups/repository/test":
			if r.Header.Get("Authorization") != "Bearer mgr-jwt-test" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			mgrMu.Lock()
			mgrRepoTested = req["expected_plan_revision"] == float64(2)
			mgrMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "passed"})
		case r.Method == http.MethodPost && r.URL.Path == "/manager/backups/jobs":
			if r.Header.Get("Authorization") != "Bearer mgr-jwt-test" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			mgrMu.Lock()
			mgrJobStarted = true
			mgrMu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "job-1", "status": "running"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mgrSrv.Close()

	sshLog := filepath.Join(dir, "ssh.log")
	wkcliLog := filepath.Join(dir, "wkcli.log")
	fakeSSH := filepath.Join(dir, "fake-ssh.sh")
	fakeSSHScript := `#!/usr/bin/env bash
set -euo pipefail
host="$5"
cmd="$6"
printf '%s | %s\n' "$host" "$cmd" >> "` + sshLog + `"
if [[ "$cmd" == *"SNAPSHOT_PROC"* ]]; then
  seq_file="` + dir + `/snap_${host//[^a-zA-Z0-9]/_}.seq"
  n=0
  [[ -f "$seq_file" ]] && n=$(cat "$seq_file")
  n=$((n + 1))
  echo "$n" > "$seq_file"
  read_sectors=$((2000 + n * 400000))
  reads=$((100 + n * 4000))
  sectors=$((100000 + n * 4000000))
  writes=$((1000 + n * 40000))
  cpu_user=$((1000 + n * 400))
  cpu_idle=$((8000 + n * 800))
  rss_kb=$((2097152 + n * 32768))
  echo "DISKSTATS:259 0 nvme0n1 ${reads} 0 ${read_sectors} 10 ${writes} 0 ${sectors} 50 0 100 60"
  echo "NETDEV:  eth0: $((n * 500000000)) 50 0 0 0 0 0 0 $((n * 600000000)) 60 0 0 0 0 0 0"
  echo "STAT:cpu  ${cpu_user} 0 500 ${cpu_idle} 100 0 0 20 0 0"
  echo "VMRSS:VmRSS: ${rss_kb} kB"
  echo "DATA_BYTES:$((2684354560 + n * 104857600))"
  exit 0
fi
if [[ "$cmd" == *"READY_CHECK"* ]]; then
  echo '{"ready":true}'
  exit 0
fi
exit 0
`
	if err := os.WriteFile(fakeSSH, []byte(fakeSSHScript), 0o755); err != nil {
		t.Fatal(err)
	}

	fakeWKCLI := filepath.Join(dir, "fake-wkcli.sh")
	fakeWKCLIScript := `#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "` + wkcliLog + `"
if [[ "$1" == "bench" && "$2" == "worker" ]]; then
  sleep 60
  exit 0
fi
if [[ "$1" == "bench" && "$2" == "run" ]]; then
  scen=""
  while [[ $# -gt 0 ]]; do
    [[ "$1" == "--scenario" ]] && scen="$2"
    shift
  done
  rdir="$(awk '/report_dir:/{print $2; exit}' "$scen")"
  mkdir -p "$rdir"
  cat >"$rdir/report.json" <<'JSON'
{
  "status": "passed",
  "summary": {
    "send_success": 300000,
    "ingress_qps": 2500.0,
    "sendack_error_rate": 0.0,
    "recv_verify_error_rate": 0.0,
    "sendack_max_worker_p99": 58000000,
    "recv_max_worker_p99": 71000000
  },
  "worker_metrics": [{
    "worker_id": "worker-1",
    "metrics": {
      "counters": {"retry_attempt_total{phase=run}": 0, "retry_exhausted_total{phase=run}": 0},
      "histograms": {
        "person_send_latency_seconds{phase=run}": {"count": 300000, "p50_seconds": 0.015, "p95_seconds": 0.038, "p99_seconds": 0.058, "max_seconds": 0.095},
        "person_send_latency_seconds{phase=warmup}": {"count": 100, "p50_seconds": 0.04, "p95_seconds": 0.07, "p99_seconds": 0.088, "max_seconds": 0.11},
        "person_recv_latency_seconds{phase=run}": {"count": 300000, "p50_seconds": 0.020, "p95_seconds": 0.050, "p99_seconds": 0.071, "max_seconds": 0.120},
        "group_recv_latency_seconds{phase=run}": {"count": 300000, "p50_seconds": 0.024, "p95_seconds": 0.060, "p99_seconds": 0.089, "max_seconds": 0.140}
      }
    }
  }]
}
JSON
  exit 0
fi
if [[ "$1" == "bench" && "$2" == "capacity" && "$3" == "conn-ladder" ]]; then
  rdir=""
  proto="tcp"
  count="30000"
  while [[ $# -gt 0 ]]; do
    [[ "$1" == "--report-dir" ]] && rdir="$2"
    [[ "$1" == "--protocol" ]] && proto="$2"
    [[ "$1" == "--count" ]] && count="$2"
    shift
  done
  mkdir -p "$rdir"
  cat >"$rdir/conn_ladder_report.json" <<JSON
{"status":"passed","protocol":"${proto}","target_count":${count},"connected":${count},"errors":0,"error_rate":0.0,"closed":${count}}
JSON
  exit 0
fi
if [[ "$1" == "bench" && "$2" == "capacity" && "$3" == "login-storm" ]]; then
  rdir=""
  convs="50"
  while [[ $# -gt 0 ]]; do
    [[ "$1" == "--report-dir" ]] && rdir="$2"
    [[ "$1" == "--conversations" ]] && convs="$2"
    shift
  done
  mkdir -p "$rdir"
  cat >"$rdir/login_storm_report.json" <<JSON
{"status":"passed","conversations_per_user":${convs},"completed_logins":1000,"errors":0,"error_rate":0.0,"logins_per_second":410.5,"connect_p99":14200000,"sync_p50":12000000,"sync_p95":28000000,"sync_p99":42500000}
JSON
  exit 0
fi
if [[ "$1" == "bench" && "$2" == "capacity" && "$3" == "message-event" ]]; then
  rdir=""
  while [[ $# -gt 0 ]]; do [[ "$1" == "--report-dir" ]] && rdir="$2"; shift; done
  mkdir -p "$rdir"
  cat >"$rdir/message_event_report.json" <<'JSON'
{"status":"passed","duration":1000000000,"shape":{"streams":20000},"requests":{"delta_events":160000,"finish_events":20000,"errors":0,"delta_p99":4200000,"finish_p99":36000000},"metrics":{"MessageEventStreamCachePayloadBytesMax":44040192}}
JSON
  exit 0
fi
if [[ "$1" == "bench" && "$2" == "capacity" && "$3" == "agent-group" ]]; then
  rdir=""
  while [[ $# -gt 0 ]]; do [[ "$1" == "--report-dir" ]] && rdir="$2"; shift; done
  mkdir -p "$rdir"
  cat >"$rdir/agent_group_report.json" <<'JSON'
{"status":"passed","selective":{"server_metrics":{"go_alloc_bytes_total":10485760}},"broadcast":{"server_metrics":{"go_alloc_bytes_total":104857600}}}
JSON
  exit 0
fi
exit 0
`
	if err := os.WriteFile(fakeWKCLI, []byte(fakeWKCLIScript), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("python3", filepath.Join(publicBenchDir(t), "orchestrate-multi-host.py"),
		"--hosts", hostsFile,
		"--output-dir", outDir,
		"--profile", "full-qualification",
	)
	cmd.Env = append(os.Environ(),
		"WK_PUBLIC_BENCH_SSH_BIN="+fakeSSH,
		"WK_PUBLIC_BENCH_WKCLI_BIN="+fakeWKCLI,
		"WK_PUBLIC_BENCH_FAST_TEST=1",
		"WK_BENCH_MANAGER_ADDR="+mgrSrv.URL,
		"WK_BENCH_MANAGER_USER=admin",
		"WK_BENCH_MANAGER_PASSWORD=test-secret",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("full-qualification live orchestrator failed: %v\n%s", err, string(out))
	}

	// 1. Verify Manager backup trigger actually executed login + save plan + repo test + enable plan + job start.
	mgrMu.Lock()
	loggedIn, repoTested, planUpdated, jobStarted := mgrLoggedIn, mgrRepoTested, mgrPlanUpdated, mgrJobStarted
	mgrMu.Unlock()
	if !loggedIn || !repoTested || !planUpdated || !jobStarted {
		t.Fatalf("expected Manager backup API calls (login=%v repo_test=%v plan=%v job=%v)", loggedIn, repoTested, planUpdated, jobStarted)
	}

	// 2. Verify conn-ladder (TCP + WS) and login-storm (conv50 + conv200) invocations.
	wkcliHistory, _ := os.ReadFile(wkcliLog)
	wkcliText := string(wkcliHistory)
	if !strings.Contains(wkcliText, "capacity conn-ladder") || !strings.Contains(wkcliText, "--protocol tcp") || !strings.Contains(wkcliText, "--protocol ws") || !strings.Contains(wkcliText, "--close-rate") {
		t.Fatalf("expected conn-ladder tcp & ws invocations with paced close-rate in wkcli log:\n%s", wkcliText)
	}
	if !strings.Contains(wkcliText, "capacity login-storm") || !strings.Contains(wkcliText, "--conversations 50") || !strings.Contains(wkcliText, "--conversations 200") || !strings.Contains(wkcliText, "--hidden-conversations") {
		t.Fatalf("expected login-storm conv50 & conv200 invocations in wkcli log:\n%s", wkcliText)
	}

	// 3. Verify before-send systemd drop-in was installed AND unconditionally removed across service nodes.
	sshHistory, _ := os.ReadFile(sshLog)
	sshText := string(sshHistory)
	if !strings.Contains(sshText, "99-bench-before-send.conf") || !strings.Contains(sshText, "WK_WEBHOOK_BEFORE_SEND_ENABLED=true") || !strings.Contains(sshText, "rm -f /run/systemd/system/wukongim.service.d/99-bench-before-send.conf") {
		t.Fatalf("expected before-send systemd drop-in lifecycle in ssh log:\n%s", sshText)
	}

	// 4. Verify strict rendering of ALL 4 MDX templates leaves ZERO unresolved {{...}} placeholders!
	strictOutDir := filepath.Join(dir, "strict-docs")
	renderOut, renderCode := runPythonScript(t, "render-public-report.py",
		"--bundle-dir", outDir,
		"--templates-dir", filepath.Join("..", "configs", "wkbench", "public-suite", "templates"),
		"--render-docs-dir", strictOutDir,
		"--strict-placeholders",
	)
	if renderCode != 0 {
		t.Fatalf("strict placeholder render failed (exit=%d):\n%s", renderCode, renderOut)
	}
	// Verify bundle-values.json contains zero empty string values across all populated keys.
	bvRaw, err := os.ReadFile(filepath.Join(outDir, "bundle-values.json"))
	if err != nil {
		t.Fatalf("read bundle-values.json: %v", err)
	}
	var bundleValues map[string]string
	if err := json.Unmarshal(bvRaw, &bundleValues); err != nil {
		t.Fatalf("unmarshal bundle-values.json: %v", err)
	}
	for k, v := range bundleValues {
		if strings.TrimSpace(v) == "" {
			t.Fatalf("bundle-values.json has empty value for key %q", k)
		}
	}

	placeholderRE := regexp.MustCompile(`\{\{[A-Z0-9_]+\}\}`)
	for _, docName := range []string{
		"index.mdx", "index.en.mdx",
		"methodology.mdx", "methodology.en.mdx",
		"results.mdx", "results.en.mdx",
		"reproduce.mdx", "reproduce.en.mdx",
	} {
		raw, err := os.ReadFile(filepath.Join(strictOutDir, docName))
		if err != nil {
			t.Fatalf("read rendered %s: %v", docName, err)
		}
		if m := placeholderRE.FindString(string(raw)); m != "" {
			t.Fatalf("rendered %s still contains unresolved placeholder %s", docName, m)
		}
	}
	_ = fmt.Sprintf("verified %d populated template values", len(bundleValues))
}
