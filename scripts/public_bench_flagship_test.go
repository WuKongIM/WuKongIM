package scripts_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPublicBenchFlagshipTierAndRendererContracts(t *testing.T) {
	t.Run("rejects unknown hardware_tier fail-closed", func(t *testing.T) {
		dir := t.TempDir()
		hostsPath := filepath.Join(dir, "hosts.yaml")
		hostsBody := "cluster_id: wk-flagship\nrelease_tag: v3.4.5\nssh_user: wkdeploy\nhardware_tier: invalid-tier\nservice_nodes:\n  - id: 1\n    host: 10.0.0.11\n  - id: 2\n    host: 10.0.0.12\n  - id: 3\n    host: 10.0.0.13\nload_node:\n  host: 10.0.0.14\n  workers: 4\n"
		if err := os.WriteFile(hostsPath, []byte(hostsBody), 0o644); err != nil {
			t.Fatal(err)
		}
		_, code := runPythonScript(t, "orchestrate-multi-host.py",
			"--hosts", hostsPath,
			"--output-dir", filepath.Join(dir, "out"),
			"--profile", "full-qualification",
			"--dry-run",
		)
		if code == 0 {
			t.Fatal("expected non-zero exit code for unsupported hardware_tier")
		}
	})

	t.Run("flagship dry-run plan scales to 1M connections, 50k durable, and 100k no-persist", func(t *testing.T) {
		dir := t.TempDir()
		hostsPath := filepath.Join(dir, "hosts.yaml")
		hostsBody := "cluster_id: wk-flagship\nrelease_tag: v3.4.5\nssh_user: wkdeploy\nhardware_tier: flagship\nservice_nodes:\n  - id: 1\n    host: 10.0.0.11\n  - id: 2\n    host: 10.0.0.12\n  - id: 3\n    host: 10.0.0.13\nload_node:\n  host: 10.0.0.14\n  workers: 4\n"
		if err := os.WriteFile(hostsPath, []byte(hostsBody), 0o644); err != nil {
			t.Fatal(err)
		}
		outDir := filepath.Join(dir, "out")
		out, code := runPythonScript(t, "orchestrate-multi-host.py",
			"--hosts", hostsPath,
			"--output-dir", outDir,
			"--profile", "full-qualification",
			"--dry-run",
		)
		if code != 0 {
			t.Fatalf("flagship dry-run failed (exit=%d):\n%s", code, out)
		}

		var plan struct {
			HardwareTier string           `json:"hardware_tier"`
			Phases       []map[string]any `json:"phases"`
		}
		raw, err := os.ReadFile(filepath.Join(outDir, "execution-plan.json"))
		if err != nil {
			t.Fatalf("read execution-plan.json: %v", err)
		}
		if err := json.Unmarshal(raw, &plan); err != nil {
			t.Fatalf("unmarshal execution-plan.json: %v", err)
		}
		if plan.HardwareTier != "flagship" {
			t.Fatalf("hardware_tier = %q, want flagship", plan.HardwareTier)
		}

		byName := map[string]map[string]any{}
		for _, p := range plan.Phases {
			if n, ok := p["name"].(string); ok {
				byName[n] = p
			}
		}

		if got := int(byName["step-overload"]["offered_qps"].(float64)); got != 50000 {
			t.Fatalf("flagship step-overload offered_qps = %d, want 50000", got)
		}
		if got := int(byName["mode-nopersist"]["offered_qps"].(float64)); got != 100000 {
			t.Fatalf("flagship mode-nopersist offered_qps = %d, want 100000", got)
		}
		if got := int(byName["mode-1r"]["offered_qps"].(float64)); got <= 50000 {
			t.Fatalf("flagship mode-1r offered_qps = %d, want > 50000", got)
		}

		connPhase := byName["connections"]
		tcpPorts := connPhase["tcp_ports"].([]any)
		if len(tcpPorts) < 6 {
			t.Fatalf("flagship tcp_ports count = %d, want >= 6 ports for 1M 4-tuple headroom", len(tcpPorts))
		}
		tcpSteps := connPhase["tcp_steps"].([]any)
		if len(tcpSteps) != 3 || int(tcpSteps[2].(float64)) != 1000000 {
			t.Fatalf("flagship tcp_steps = %#v, want [100000, 500000, 1000000]", tcpSteps)
		}
		wsSteps := connPhase["ws_steps"].([]any)
		if len(wsSteps) != 1 || int(wsSteps[0].(float64)) != 300000 {
			t.Fatalf("flagship ws_steps = %#v, want [300000]", wsSteps)
		}
	})

	t.Run("orchestrator dynamically uses configured tcp_ports and pre-created group failover probes", func(t *testing.T) {
		orchPath := filepath.Join(publicBenchDir(t), "orchestrate-multi-host.py")
		raw, err := os.ReadFile(orchPath)
		if err != nil {
			t.Fatalf("read orchestrate-multi-host.py: %v", err)
		}
		text := string(raw)
		for _, want := range []string{
			`phase.get("tcp_ports")`,
			`target-failover.yaml`,
			`/channel`,
			`rto-probe-grp-`,
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("orchestrate-multi-host.py missing contract token %q", want)
			}
		}
	})

	t.Run("renderer populates positional connection and offered QPS variables for flagship 1M bundle", func(t *testing.T) {
		bundle := t.TempDir()
		buildValidPublicBundle(t, bundle)

		// Patch connections summary + matching OS telemetry to flagship 100k / 500k / 1000k / ws_300k steps.
		connSumPath := filepath.Join(bundle, "bench-results", "connections", "summary.json")
		writeJSONFixture(t, connSumPath, map[string]any{
			"step_name":            "connections",
			"mode":                 "connections",
			"per_node_max":         "333,333",
			"cluster_total":        "1,000,000",
			"idle_cpu_pct":         "14.2",
			"rss_mib_per_10k_conn": "215.0",
			"steps": map[string]any{
				"0":       map[string]any{"cpu_pct": 0.4, "rss_mib": 910},
				"100k":    map[string]any{"cpu_pct": 3.1, "rss_mib": 1620, "slope_mib_per_10k": 213.0},
				"500k":    map[string]any{"cpu_pct": 8.4, "rss_mib": 4490, "slope_mib_per_10k": 214.8},
				"1000k":   map[string]any{"cpu_pct": 14.2, "rss_mib": 8080, "slope_mib_per_10k": 215.0},
				"ws_300k": map[string]any{"cpu_pct": 5.8, "rss_mib": 3250, "slope_mib_per_10k": 234.0},
			},
		})
		writeJSONFixture(t, filepath.Join(bundle, "os-telemetry", "connections.json"), map[string]any{
			"step_name": "connections",
			"load_host": map[string]any{"cpu_busy_pct": 28.0},
			"service_nodes": []map[string]any{
				{"id": 1, "cpu_busy_pct": 14.2, "rss_gib": 7.89},
				{"id": 2, "cpu_busy_pct": 14.1, "rss_gib": 7.88},
				{"id": 3, "cpu_busy_pct": 14.3, "rss_gib": 7.90},
			},
		})

		if out, code := runPythonScript(t, "audit-bundle.py", "--bundle-dir", bundle); code != 0 {
			t.Fatalf("audit-bundle.py failed: %d\n%s", code, out)
		}

		out, code := runPythonScript(t, "render-public-report.py",
			"--bundle-dir", bundle,
		)
		if code != 0 {
			t.Fatalf("render-public-report.py failed on flagship 1M bundle (exit=%d):\n%s", code, out)
		}

		rawVals, err := os.ReadFile(filepath.Join(bundle, "bundle-values.json"))
		if err != nil {
			t.Fatalf("read bundle-values.json: %v", err)
		}
		var vals map[string]string
		if err := json.Unmarshal(rawVals, &vals); err != nil {
			t.Fatalf("unmarshal bundle-values.json: %v", err)
		}
		if vals["CONN_300K_RSS_MIB"] != "8080" || vals["CONN_STEP3_TOTAL"] != "1,000,000" || vals["CONN_WS_TOTAL"] != "300,000" {
			t.Fatalf("unexpected flagship connection values: %#v", vals)
		}
		if vals["S1_2K5_OFFERED"] != "2,500" {
			t.Fatalf("S1_2K5_OFFERED = %q, want 2,500", vals["S1_2K5_OFFERED"])
		}
	})

	t.Run("multi-load-worker fleet shards 1M conn-ladder across 4 load hosts and audits unique host_ids", func(t *testing.T) {
		dir := t.TempDir()
		hostsPath := filepath.Join(dir, "hosts.yaml")
		hostsBody := strings.Join([]string{
			"cluster_id: wk-flagship-7vm",
			"release_tag: v3.4.5",
			"ssh_user: wkdeploy",
			"hardware_tier: flagship",
			"service_nodes:",
			"  - id: 1",
			"    host: 10.0.0.11",
			"  - id: 2",
			"    host: 10.0.0.12",
			"  - id: 3",
			"    host: 10.0.0.13",
			"load_node:",
			"  host: 10.0.0.14",
			"  workers: 2",
			"load_workers:",
			"  - id: 1",
			"    host: 10.0.0.15",
			"    workers: 2",
			"  - id: 2",
			"    host: 10.0.0.16",
			"    workers: 2",
			"  - id: 3",
			"    host: 10.0.0.17",
			"    workers: 2",
			"",
		}, "\n")
		if err := os.WriteFile(hostsPath, []byte(hostsBody), 0o644); err != nil {
			t.Fatal(err)
		}

		// 1. Dry-run must expose all 3 load_workers in execution-plan.json.
		dryDir := filepath.Join(dir, "dry")
		out, code := runPythonScript(t, "orchestrate-multi-host.py",
			"--hosts", hostsPath,
			"--output-dir", dryDir,
			"--profile", "full-qualification",
			"--dry-run",
		)
		if code != 0 {
			t.Fatalf("dry-run failed (exit=%d):\n%s", code, out)
		}
		var planDoc struct {
			LoadWorkers []map[string]any `json:"load_workers"`
		}
		rawPlan, err := os.ReadFile(filepath.Join(dryDir, "execution-plan.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(rawPlan, &planDoc); err != nil {
			t.Fatal(err)
		}
		if len(planDoc.LoadWorkers) != 3 {
			t.Fatalf("load_workers len = %d, want 3; plan=%s", len(planDoc.LoadWorkers), string(rawPlan))
		}

		// 2. Audit must reject colocated load_workers host_id.
		auditDir := filepath.Join(dir, "audit-colocated")
		buildValidPublicBundle(t, auditDir)
		envPath := filepath.Join(auditDir, "env-fingerprint.json")
		rawEnv, _ := os.ReadFile(envPath)
		var envDoc map[string]any
		_ = json.Unmarshal(rawEnv, &envDoc)
		envDoc["load_workers"] = []map[string]any{
			{"id": 1, "host_id": "host-uuid-lw1"},
			{"id": 2, "host_id": "host-uuid-1"}, // collides with service_node 1!
		}
		writeJSONFixture(t, envPath, envDoc)
		if _, auditCode := runPythonScript(t, "audit-bundle.py", "--bundle-dir", auditDir); auditCode == 0 {
			t.Fatal("audit-bundle.py passed despite load_worker sharing host_id with service_node")
		}

		// 3. Live execution with fake SSH + fake wkcli must register 8 workers and shard 1,000,000 connections into 4 x 250,000.
		liveDir := filepath.Join(dir, "live")
		buildValidPublicBundle(t, liveDir)
		// Pre-populate all steps EXCEPT connections so --skip-completed runs ONLY connections + audit + render!
		rawEnv2, _ := os.ReadFile(filepath.Join(liveDir, "env-fingerprint.json"))
		var envDoc2 map[string]any
		_ = json.Unmarshal(rawEnv2, &envDoc2)
		envDoc2["load_workers"] = []map[string]any{
			{"id": 1, "host_id": "host-uuid-lw1", "nofile_limit": 1048576},
			{"id": 2, "host_id": "host-uuid-lw2", "nofile_limit": 1048576},
			{"id": 3, "host_id": "host-uuid-lw3", "nofile_limit": 1048576},
		}
		writeJSONFixture(t, filepath.Join(liveDir, "env-fingerprint.json"), envDoc2)
		writeJSONFixture(t, filepath.Join(liveDir, "bench-results", "pre-age", "report.json"), map[string]any{"status": "passed"})
		for _, s := range []string{"step-1000", "step-2500", "step-5000", "step-7500", "step-overload", "mode-nopersist", "mode-1r", "login-storm", "group-isolation", "ai-message-event", "agent-group", "failover-rto", "interference"} {
			if s != "step-2500" {
				writeJSONFixture(t, filepath.Join(liveDir, "bench-results", s, "summary.json"), map[string]any{
					"step_name": s, "mode": "aux", "offered_qps": 1000, "completed_qps": 1000,
					"acked_sends": 10000, "payload_bytes": 1024, "max_stable_qps": 50000,
					"sendack_p50_ms": 5.0, "sendack_p95_ms": 10.0, "sendack_p99_ms": 15.0, "sendack_p999_ms": 25.0,
					"cold_sendack_p99_ms": 20.0, "recv_p50_ms": 3.0, "recv_p99_ms": 8.0,
					"first_attempt_timeouts": 0, "unresolved_deadlines": 0, "admission_rejected": 0,
					"sendack_error_rate": 0.0, "recv_verify_error_rate": 0.0, "clean_step": false,
					"recovery_seconds": 1.0, "disk_write_mibs": 50.0, "meta_overhead_bytes": 120, "space_amp_factor": 1.2,
					"conv50":        map[string]any{"rate": "1,000", "conn_p99_ms": "10", "p50_ms": "10", "p95_ms": "20", "p99_ms": "30", "cpu_pct": "20"},
					"conv200":       map[string]any{"rate": "500", "conn_p99_ms": "15", "p50_ms": "20", "p95_ms": "40", "p99_ms": "60", "cpu_pct": "30"},
					"peak_recv_qps": "100,000", "egress_mbps": "800", "isolation_p99_delta_ms": "+1.0",
					"baseline":           map[string]any{"mbps": "10", "person_p99_ms": "8"},
					"g50":                map[string]any{"send_qps": "50", "recv_qps": "2,500", "mbps": "20", "p50_ms": "5", "p99_ms": "10", "person_p99_ms": "8"},
					"g500":               map[string]any{"send_qps": "20", "recv_qps": "10,000", "mbps": "80", "p50_ms": "8", "p99_ms": "15", "person_p99_ms": "8"},
					"g100k":              map[string]any{"send_qps": "5", "mbps": "200", "p50_ms": "12", "p99_ms": "25", "person_p99_ms": "9"},
					"concurrent_streams": "2,000", "events_per_sec": "40,000",
					"medium":              map[string]any{"events_qps": "20,000", "delta_p99_ms": "2", "finish_p99_ms": "10", "cache_mib": "20"},
					"pressure":            map[string]any{"events_qps": "40,000", "delta_p99_ms": "4", "finish_p99_ms": "20", "cache_mib": "40"},
					"broadcast_alloc_mib": "100", "selective_alloc_mib": "5", "alloc_saving_pct": "95.0",
					"rto_sec": "1.2", "pre_qps": "2,500", "pre_p99_ms": "15", "dip_qps": "1,800", "spike_p99_ms": "90",
					"retry_count": "10", "degraded_qps": "2,500", "degraded_p99_ms": "18", "repair_qps": "2,500", "repair_p99_ms": "20",
					"backup":     map[string]any{"qps_delta": "-1%", "p99_delta_ms": "2", "read_mibs": "48", "cpu_delta_pct": "3"},
					"webhook":    map[string]any{"qps_delta": "-2%", "p99_delta_ms": "5"},
					"compaction": map[string]any{"base_p99_ms": "15", "wave_p99_ms": "25", "peak_mibs": "150"},
				})
				writeJSONFixture(t, filepath.Join(liveDir, "os-telemetry", s+".json"), map[string]any{
					"step_name": s, "load_host": map[string]any{"cpu_busy_pct": 20.0},
					"service_nodes": []map[string]any{{"id": 1, "cpu_busy_pct": 25.0, "rss_gib": 3.0}},
				})
			}
		}

		connCallsLog := filepath.Join(dir, "conn-calls.log")
		fakeSSH := filepath.Join(dir, "fake-ssh.sh")
		fakeSSHBody := `#!/usr/bin/env bash
set -euo pipefail
host="${@: -2:1}"
cmd="${@: -1}"
if [[ "$cmd" == *"SNAPSHOT_PROC"* ]]; then
  echo "DISKSTATS:259 0 nvme0n1 100 0 2000 10 5000 0 500000 50 0 100 60"
  echo "NETDEV:  eth0: 5000000 50 0 0 0 0 0 0 6000000 60 0 0 0 0 0 0"
  echo "STAT:cpu  1400 0 500 8800 100 0 0 20 0 0"
  echo "VMRSS:VmRSS: 6291456 kB"
  echo "DATA_BYTES:2684354560"
  exit 0
fi
if [[ "$cmd" == *"conn-ladder"* ]]; then
  echo "REMOTE $host | $cmd" >> "` + connCallsLog + `"
  cnt=$(echo "$cmd" | sed -n 's/.*--count \([0-9]*\).*/\1/p')
  cat <<JSON
{"status":"passed","target_connections":${cnt},"connected":${cnt},"connect_errors":0,"dropped_during_hold":0}
JSON
  exit 0
fi
exit 0
`
		if err := os.WriteFile(fakeSSH, []byte(fakeSSHBody), 0o755); err != nil {
			t.Fatal(err)
		}

		fakeWKCLI := filepath.Join(dir, "fake-wkcli.sh")
		fakeWKCLIBody := `#!/usr/bin/env bash
set -euo pipefail
if [[ "$1" == "bench" && "$2" == "worker" ]]; then
  sleep 30
  exit 0
fi
if [[ "$1" == "bench" && "$2" == "capacity" && "$3" == "conn-ladder" ]]; then
  echo "LOCAL | $*" >> "` + connCallsLog + `"
  cnt=0
  rdir=""
  while [[ $# -gt 0 ]]; do
    [[ "$1" == "--count" ]] && cnt="$2"
    [[ "$1" == "--report-dir" ]] && rdir="$2"
    shift
  done
  mkdir -p "$rdir"
  cat >"$rdir/conn_ladder_report.json" <<JSON
{"status":"passed","target_connections":${cnt},"connected":${cnt},"connect_errors":0,"dropped_during_hold":0}
JSON
  exit 0
fi
exit 0
`
		if err := os.WriteFile(fakeWKCLI, []byte(fakeWKCLIBody), 0o755); err != nil {
			t.Fatal(err)
		}

		runCmd := runPythonScriptWithEnv(t, "orchestrate-multi-host.py",
			[]string{
				"WK_PUBLIC_BENCH_SSH_BIN=" + fakeSSH,
				"WK_PUBLIC_BENCH_WKCLI_BIN=" + fakeWKCLI,
				"WK_PUBLIC_BENCH_FAST_TEST=1",
			},
			"--hosts", hostsPath,
			"--output-dir", liveDir,
			"--profile", "full-qualification",
			"--skip-completed",
		)
		if runCmd.code != 0 {
			t.Fatalf("multi-load-worker live orchestrator failed (exit=%d):\n%s", runCmd.code, runCmd.out)
		}

		// Verify workers.yaml registered 8 workers (2 local + 3*2 remote).
		workersBytes, err := os.ReadFile(filepath.Join(liveDir, "scenarios", "workers.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(string(workersBytes), "- id: worker-"); got != 8 {
			t.Fatalf("workers.yaml worker count = %d, want 8:\n%s", got, string(workersBytes))
		}

		// Verify 1,000,000 step sharded into 4 x 250,000 with pb-tcp-h1..h4 and aggregated to 1,000,000.
		callsRaw, _ := os.ReadFile(connCallsLog)
		callsText := string(callsRaw)
		for _, want := range []string{
			"--count 250000",
			"pb-tcp-h1",
			"pb-tcp-h2",
			"pb-tcp-h3",
			"pb-tcp-h4",
		} {
			if !strings.Contains(callsText, want) {
				t.Fatalf("conn-calls.log missing %q:\n%s", want, callsText)
			}
		}

		aggBytes, err := os.ReadFile(filepath.Join(liveDir, "bench-results", "connections", "tcp-1000000", "conn_ladder_report.json"))
		if err != nil {
			t.Fatalf("missing aggregated tcp-1000000 conn_ladder_report.json: %v", err)
		}
		var aggDoc map[string]any
		_ = json.Unmarshal(aggBytes, &aggDoc)
		if int(aggDoc["connected"].(float64)) != 1000000 || int(aggDoc["connect_errors"].(float64)) != 0 {
			t.Fatalf("unexpected aggregated 1M conn_ladder_report.json: %s", string(aggBytes))
		}
	})
}

type scriptRes struct {
	out  string
	code int
}

func runPythonScriptWithEnv(t *testing.T, script string, extraEnv []string, args ...string) scriptRes {
	t.Helper()
	out, code := func() (string, int) {
		cmdArgs := append([]string{filepath.Join(publicBenchDir(t), script)}, args...)
		cmd := execCommandWithEnv(cmdArgs, extraEnv)
		b, err := cmd.CombinedOutput()
		if err != nil {
			return string(b), 1
		}
		return string(b), 0
	}()
	return scriptRes{out: out, code: code}
}

func execCommandWithEnv(pyArgs []string, extraEnv []string) *exec.Cmd {
	cmd := exec.Command("python3", pyArgs...)
	cmd.Env = append(os.Environ(), extraEnv...)
	return cmd
}
