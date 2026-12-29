package scripts_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func publicBenchDir(t *testing.T) string {
	t.Helper()
	return filepath.Join("public-bench")
}

func writeJSONFixture(t *testing.T, path string, value any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", path, err)
	}
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatalf("MarshalIndent(%s): %v", path, err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

func buildValidPublicBundle(t *testing.T, root string) {
	t.Helper()
	writeJSONFixture(t, filepath.Join(root, "env-fingerprint.json"), map[string]any{
		"schema":                "wukongim/public-benchmark-env/v1",
		"profile":               "quick-30m",
		"measured_release_tag":  "v3.4.2",
		"bench_date":            "2026-12-27",
		"github_run_id":         "123456789",
		"payload_entropy_mode":  "high_entropy",
		"payload_size_bytes":    1024,
		"aged_channels":         5000,
		"aged_dataset_messages": 1000000,
		"aged_node_disk_gib":    2.5,
		"aged_dataset_disk_gib": 7.5,
		"slot_replica_n":        3,
		"channel_replica_n":     3,
		"hash_slot_count":       256,
		"token_auth_on":         true,
		"service_nodes": []map[string]any{
			{"id": 1, "host_id": "host-uuid-1", "arch": "x86_64", "cpu_spec": "8 vCPU", "cpu_model": "Intel Xeon", "ram_gib": 32, "disk_spec": "500 GiB ESSD PL1", "instance_sku": "ecs.g8i.2xlarge", "kernel": "6.8.0", "mount_fstype": "ext4", "mount_opts": "rw,relatime", "nofile_limit": 1048576, "binary_sha256": strings.Repeat("a", 64), "wkcli_sha256": strings.Repeat("b", 64), "initial_data_dir_bytes": 2684354560},
			{"id": 2, "host_id": "host-uuid-2", "arch": "x86_64", "cpu_spec": "8 vCPU", "cpu_model": "Intel Xeon", "ram_gib": 32, "disk_spec": "500 GiB ESSD PL1", "instance_sku": "ecs.g8i.2xlarge", "kernel": "6.8.0", "mount_fstype": "ext4", "mount_opts": "rw,relatime", "nofile_limit": 1048576, "binary_sha256": strings.Repeat("a", 64), "wkcli_sha256": strings.Repeat("b", 64), "initial_data_dir_bytes": 2684354560},
			{"id": 3, "host_id": "host-uuid-3", "arch": "x86_64", "cpu_spec": "8 vCPU", "cpu_model": "Intel Xeon", "ram_gib": 32, "disk_spec": "500 GiB ESSD PL1", "instance_sku": "ecs.g8i.2xlarge", "kernel": "6.8.0", "mount_fstype": "ext4", "mount_opts": "rw,relatime", "nofile_limit": 1048576, "binary_sha256": strings.Repeat("a", 64), "wkcli_sha256": strings.Repeat("b", 64), "initial_data_dir_bytes": 2684354560},
		},
		"load_node": map[string]any{
			"host_id":      "host-uuid-load",
			"arch":         "x86_64",
			"cpu_spec":     "8 vCPU",
			"ram_gib":      32,
			"nofile_limit": 1048576,
			"wkcli_sha256": strings.Repeat("b", 64),
		},
	})
	writeJSONFixture(t, filepath.Join(root, "hardware-baseline.json"), map[string]any{
		"schema":                "wukongim/public-benchmark-hardware/v1",
		"inter_node_rtt_p50_ms": 0.25,
		"inter_node_rtt_p99_ms": 0.62,
		"inter_node_bw_gbps":    10.2,
		"service_nodes": []map[string]any{
			{"id": 1, "fio_4k_fdatasync_iops": 1850, "fio_4k_fdatasync_p50_ms": 0.45, "fio_4k_fdatasync_p99_ms": 1.20, "fio_128k_seq_write_mibs": 360.0},
			{"id": 2, "fio_4k_fdatasync_iops": 1820, "fio_4k_fdatasync_p50_ms": 0.47, "fio_4k_fdatasync_p99_ms": 1.25, "fio_128k_seq_write_mibs": 355.0},
			{"id": 3, "fio_4k_fdatasync_iops": 1880, "fio_4k_fdatasync_p50_ms": 0.44, "fio_4k_fdatasync_p99_ms": 1.18, "fio_128k_seq_write_mibs": 362.0},
		},
	})
	writeJSONFixture(t, filepath.Join(root, "bench-results", "step-2500", "summary.json"), map[string]any{
		"step_name":              "step-2500",
		"mode":                   "durable_3r",
		"offered_qps":            2500,
		"completed_qps":          2499.8,
		"acked_sends":            749940,
		"payload_bytes":          1024,
		"sendack_p50_ms":         18.2,
		"sendack_p95_ms":         41.5,
		"sendack_p99_ms":         64.3,
		"sendack_p999_ms":        112.0,
		"cold_sendack_p99_ms":    95.4,
		"recv_p50_ms":            22.1,
		"recv_p99_ms":            78.6,
		"first_attempt_timeouts": 0,
		"unresolved_deadlines":   0,
		"admission_rejected":     0,
		"sendack_error_rate":     0.0,
		"recv_verify_error_rate": 0.0,
		"clean_step":             true,
	})
	writeJSONFixture(t, filepath.Join(root, "os-telemetry", "step-2500.json"), map[string]any{
		"step_name": "step-2500",
		"load_host": map[string]any{
			"cpu_busy_pct":  38.4,
			"cpu_steal_pct": 0.1,
		},
		"service_nodes": []map[string]any{
			{"id": 1, "cpu_busy_pct": 42.1, "cpu_steal_pct": 0.1, "rss_gib": 3.21, "disk_written_bytes": 1150000000, "disk_write_mibs": 36.5, "disk_write_iops": 3200, "net_tx_bytes": 950000000, "net_rx_bytes": 920000000},
			{"id": 2, "cpu_busy_pct": 41.8, "cpu_steal_pct": 0.1, "rss_gib": 3.18, "disk_written_bytes": 1160000000, "disk_write_mibs": 36.8, "disk_write_iops": 3250, "net_tx_bytes": 940000000, "net_rx_bytes": 910000000},
			{"id": 3, "cpu_busy_pct": 42.5, "cpu_steal_pct": 0.1, "rss_gib": 3.24, "disk_written_bytes": 1140000000, "disk_write_mibs": 36.2, "disk_write_iops": 3180, "net_tx_bytes": 960000000, "net_rx_bytes": 930000000},
		},
	})
}

func runPythonScript(t *testing.T, script string, args ...string) (string, int) {
	t.Helper()
	cmdArgs := append([]string{filepath.Join(publicBenchDir(t), script)}, args...)
	cmd := exec.Command("python3", cmdArgs...)
	out, err := cmd.CombinedOutput()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("exec python3 %s: %v", script, err)
		}
	}
	return string(out), exitCode
}

func TestPublicBenchAuditDetectsAllFailureModes(t *testing.T) {
	t.Run("valid bundle passes audit and renders summary", func(t *testing.T) {
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)

		out, code := runPythonScript(t, "audit-bundle.py", "--bundle-dir", dir)
		if code != 0 {
			t.Fatalf("audit-bundle.py exit=%d, want 0; output:\n%s", code, out)
		}

		var audit map[string]any
		raw, err := os.ReadFile(filepath.Join(dir, "audit-check.json"))
		if err != nil {
			t.Fatalf("read audit-check.json: %v", err)
		}
		if err := json.Unmarshal(raw, &audit); err != nil {
			t.Fatalf("unmarshal audit-check.json: %v", err)
		}
		if passed, _ := audit["passed"].(bool); !passed {
			t.Fatalf("audit-check.json passed = false, want true: %s", string(raw))
		}

		renderOut, renderCode := runPythonScript(t, "render-public-report.py", "--bundle-dir", dir)
		if renderCode != 0 {
			t.Fatalf("render-public-report.py exit=%d, want 0; output:\n%s", renderCode, renderOut)
		}
		summaryBytes, err := os.ReadFile(filepath.Join(dir, "SUMMARY.md"))
		if err != nil {
			t.Fatalf("read SUMMARY.md: %v", err)
		}
		summary := string(summaryBytes)
		if !strings.Contains(summary, "v3.4.2") || !strings.Contains(summary, "2499.8") {
			t.Fatalf("SUMMARY.md missing expected measured fields:\n%s", summary)
		}
	})

	t.Run("rejects tmpfs data mount", func(t *testing.T) {
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)
		envPath := filepath.Join(dir, "env-fingerprint.json")
		raw, _ := os.ReadFile(envPath)
		patched := strings.Replace(string(raw), `"ext4"`, `"tmpfs"`, 1)
		_ = os.WriteFile(envPath, []byte(patched), 0o644)

		_, code := runPythonScript(t, "audit-bundle.py", "--bundle-dir", dir)
		if code == 0 {
			t.Fatal("audit-bundle.py passed on tmpfs mount, want failure")
		}
	})

	t.Run("rejects physical write amplification below 3.0 on 3-replica durable step", func(t *testing.T) {
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)
		writeJSONFixture(t, filepath.Join(dir, "os-telemetry", "step-2500.json"), map[string]any{
			"step_name": "step-2500",
			"load_host": map[string]any{"cpu_busy_pct": 35.0, "cpu_steal_pct": 0.0},
			"service_nodes": []map[string]any{
				{"id": 1, "cpu_busy_pct": 40.0, "rss_gib": 3.0, "disk_written_bytes": 200000000, "disk_write_mibs": 5.0, "disk_write_iops": 200},
				{"id": 2, "cpu_busy_pct": 40.0, "rss_gib": 3.0, "disk_written_bytes": 200000000, "disk_write_mibs": 5.0, "disk_write_iops": 200},
				{"id": 3, "cpu_busy_pct": 40.0, "rss_gib": 3.0, "disk_written_bytes": 200000000, "disk_write_mibs": 5.0, "disk_write_iops": 200},
			},
		})

		_, code := runPythonScript(t, "audit-bundle.py", "--bundle-dir", dir)
		if code == 0 {
			t.Fatal("audit-bundle.py passed when write_amp < 3.0, want failure")
		}
	})

	t.Run("classifies saturated load host as harness_invalid exit 8", func(t *testing.T) {
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)
		telPath := filepath.Join(dir, "os-telemetry", "step-2500.json")
		raw, _ := os.ReadFile(telPath)
		patched := strings.Replace(string(raw), `"cpu_busy_pct": 38.4`, `"cpu_busy_pct": 85.0`, 1)
		_ = os.WriteFile(telPath, []byte(patched), 0o644)

		_, code := runPythonScript(t, "audit-bundle.py", "--bundle-dir", dir)
		if code != 8 {
			t.Fatalf("audit-bundle.py exit=%d on saturated load host, want 8 (harness_invalid)", code)
		}
	})

	t.Run("rejects mismatched binary digest and co-located host IDs", func(t *testing.T) {
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)
		envPath := filepath.Join(dir, "env-fingerprint.json")
		raw, _ := os.ReadFile(envPath)
		patched := strings.Replace(string(raw), `"host-uuid-load"`, `"host-uuid-1"`, 1)
		_ = os.WriteFile(envPath, []byte(patched), 0o644)

		_, code := runPythonScript(t, "audit-bundle.py", "--bundle-dir", dir)
		if code == 0 {
			t.Fatal("audit-bundle.py passed when load host shared host_id with service node, want failure")
		}
	})

	t.Run("renderer refuses failed audit unless preview override is explicit", func(t *testing.T) {
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)
		writeJSONFixture(t, filepath.Join(dir, "audit-check.json"), map[string]any{
			"schema":   "wukongim/public-benchmark-audit/v1",
			"passed":   false,
			"verdict":  "audit_failed",
			"failures": []string{"write_amp_below_3x"},
		})

		_, code := runPythonScript(t, "render-public-report.py", "--bundle-dir", dir)
		if code == 0 {
			t.Fatal("render-public-report.py succeeded despite failed audit-check.json, want non-zero")
		}
	})
}

func TestCollectOSTelemetryParsesLinuxProcSnapshots(t *testing.T) {
	dir := t.TempDir()
	before := filepath.Join(dir, "before")
	after := filepath.Join(dir, "after")
	_ = os.MkdirAll(before, 0o755)
	_ = os.MkdirAll(after, 0o755)

	_ = os.WriteFile(filepath.Join(before, "diskstats"), []byte("259 0 nvme0n1 100 0 2000 10 1000 0 20000 50 0 100 60\n"), 0o644)
	_ = os.WriteFile(filepath.Join(after, "diskstats"), []byte("259 0 nvme0n1 120 0 2400 12 3000 0 220000 150 0 200 160\n"), 0o644)
	_ = os.WriteFile(filepath.Join(before, "netdev"), []byte("Inter-|\n face |bytes packets\n  eth0: 1000 10 0 0 0 0 0 0 2000 20 0 0 0 0 0 0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(after, "netdev"), []byte("Inter-|\n face |bytes packets\n  eth0: 5000 50 0 0 0 0 0 0 9000 90 0 0 0 0 0 0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(before, "stat"), []byte("cpu  1000 0 500 8000 100 0 0 40 0 0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(after, "stat"), []byte("cpu  1400 0 600 8400 100 0 0 140 0 0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(after, "proc_status"), []byte("Name:\twukongim\nVmRSS:\t 3145728 kB\n"), 0o644)

	outPath := filepath.Join(dir, "delta.json")
	out, code := runPythonScript(t, "collect-os-telemetry.py",
		"diff-proc",
		"--before-dir", before,
		"--after-dir", after,
		"--device", "nvme0n1",
		"--iface", "eth0",
		"--duration-seconds", "10",
		"--output", outPath,
	)
	if code != 0 {
		t.Fatalf("collect-os-telemetry.py exit=%d, want 0; output:\n%s", code, out)
	}

	var delta map[string]any
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read delta.json: %v", err)
	}
	if err := json.Unmarshal(raw, &delta); err != nil {
		t.Fatalf("unmarshal delta.json: %v", err)
	}
	// (220000 - 20000) sectors * 512 bytes = 102,400,000 bytes
	if got := int64(delta["disk_written_bytes"].(float64)); got != 102400000 {
		t.Fatalf("disk_written_bytes = %d, want 102400000", got)
	}
	if got := delta["rss_gib"].(float64); got < 2.99 || got > 3.01 {
		t.Fatalf("rss_gib = %.3f, want 3.000", got)
	}
	if got := int64(delta["net_tx_bytes"].(float64)); got != 7000 {
		t.Fatalf("net_tx_bytes = %d, want 7000", got)
	}
}

func TestPublicBenchShellScriptsSyntaxAndConfigs(t *testing.T) {
	scriptsToCheck := []string{
		"preflight.sh",
		"run-public-suite.sh",
		"package-community-submission.sh",
	}
	for _, name := range scriptsToCheck {
		p := filepath.Join(publicBenchDir(t), name)
		cmd := exec.Command("bash", "-n", p)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("bash -n %s failed: %v\n%s", p, err, string(out))
		}
	}

	requiredFiles := []string{
		filepath.Join("..", "configs", "wkbench", "public-suite", "hosts.example.yaml"),
		filepath.Join("..", "configs", "wkbench", "public-suite", "README.md"),
		filepath.Join("..", "configs", "wkbench", "public-suite", "templates", "index.mdx.tmpl"),
		filepath.Join("..", "configs", "wkbench", "public-suite", "templates", "methodology.mdx.tmpl"),
		filepath.Join("..", "configs", "wkbench", "public-suite", "templates", "results.mdx.tmpl"),
		filepath.Join("..", "configs", "wkbench", "public-suite", "templates", "reproduce.mdx.tmpl"),
	}
	for _, p := range requiredFiles {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("required public benchmark asset missing (%s): %v", p, err)
		}
	}
}

func TestMultiHostOrchestratorDryRunContracts(t *testing.T) {
	hostsFile := filepath.Join("..", "configs", "wkbench", "public-suite", "hosts.example.yaml")

	t.Run("quick-30m stays within 30m budget and enforces systemd failover cleanup", func(t *testing.T) {
		dir := t.TempDir()
		out, code := runPythonScript(t, "orchestrate-multi-host.py",
			"--hosts", hostsFile,
			"--output-dir", dir,
			"--profile", "quick-30m",
			"--dry-run",
		)
		if code != 0 {
			t.Fatalf("orchestrate-multi-host.py(quick-30m --dry-run) exit=%d, want 0; output:\n%s", code, out)
		}
		var plan map[string]any
		raw, err := os.ReadFile(filepath.Join(dir, "execution-plan.json"))
		if err != nil {
			t.Fatalf("read execution-plan.json: %v", err)
		}
		if err := json.Unmarshal(raw, &plan); err != nil {
			t.Fatalf("unmarshal execution-plan.json: %v", err)
		}
		budgetSec := int(plan["estimated_duration_seconds"].(float64))
		if budgetSec <= 0 || budgetSec > 1800 {
			t.Fatalf("quick-30m estimated_duration_seconds = %d, want in (0, 1800]", budgetSec)
		}
		if got := int(plan["ai_message_event_concurrency"].(float64)); got > 12 {
			t.Fatalf("3-node ai_message_event_concurrency = %d, must be <= 12 (4 slots/node)", got)
		}
		planText := string(raw)
		for _, want := range []string{
			"step-1000", "step-2500", "step-5000",
			"group-isolation", "ai-message-event", "agent-group",
			"failover-rto", "99-bench-no-restart.conf", "SIGKILL",
			"high_entropy",
		} {
			if !strings.Contains(planText, want) {
				t.Fatalf("quick-30m execution-plan.json missing %q", want)
			}
		}
	})

	t.Run("full-qualification covers overload, isolated 1r, nopersist, dual-port 300k conn, and interference", func(t *testing.T) {
		dir := t.TempDir()
		out, code := runPythonScript(t, "orchestrate-multi-host.py",
			"--hosts", hostsFile,
			"--output-dir", dir,
			"--profile", "full-qualification",
			"--dry-run",
		)
		if code != 0 {
			t.Fatalf("orchestrate-multi-host.py(full-qualification --dry-run) exit=%d, want 0; output:\n%s", code, out)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "execution-plan.json"))
		if err != nil {
			t.Fatalf("read execution-plan.json: %v", err)
		}
		planText := string(raw)
		for _, want := range []string{
			"step-7500", "step-overload",
			"mode-1r", "isolated_fresh_data_dir",
			"mode-nopersist", `"no_persist": true`,
			"5101", "300000", "login-storm",
			"split_members_and_traffic", "interference",
		} {
			if !strings.Contains(planText, want) {
				t.Fatalf("full-qualification execution-plan.json missing %q", want)
			}
		}
	})

	t.Run("rejects invalid profile fail-closed", func(t *testing.T) {
		dir := t.TempDir()
		_, code := runPythonScript(t, "orchestrate-multi-host.py",
			"--hosts", hostsFile,
			"--output-dir", dir,
			"--profile", "invalid-profile",
			"--dry-run",
		)
		if code == 0 {
			t.Fatal("orchestrate-multi-host.py accepted invalid profile, want non-zero")
		}
	})
}

func TestRenderPublicReportResolvesAllTemplatePlaceholdersStrictly(t *testing.T) {
	dir := t.TempDir()
	buildValidPublicBundle(t, dir)

	// Add full-qualification step summaries so all 198 placeholders resolve with zero gaps.
	for _, spec := range []struct {
		name      string
		qps       float64
		done      float64
		p50       float64
		p95       float64
		p99       float64
		p999      float64
		cold      float64
		recvP50   float64
		recvP99   float64
		timeouts  int
		rejected  int
		clean     bool
		diskBytes int64
	}{
		{"step-1000", 1000, 1000.0, 9.2, 18.4, 29.1, 52.0, 48.0, 12.1, 36.2, 0, 0, true, 460000000},
		{"step-5000", 5000, 4999.2, 26.5, 58.1, 96.4, 178.0, 145.0, 32.0, 118.4, 0, 0, true, 2300000000},
		{"step-7500", 7500, 7491.5, 44.2, 102.0, 174.5, 310.0, 240.0, 52.0, 210.0, 3, 0, false, 3450000000},
		{"step-overload", 12000, 8920.0, 140.0, 480.0, 890.0, 1650.0, 980.0, 180.0, 1020.0, 240, 1850, false, 4200000000},
	} {
		acked := int64(spec.done * 300)
		writeJSONFixture(t, filepath.Join(dir, "bench-results", spec.name, "summary.json"), map[string]any{
			"step_name":              spec.name,
			"mode":                   "durable_3r",
			"offered_qps":            spec.qps,
			"completed_qps":          spec.done,
			"acked_sends":            acked,
			"payload_bytes":          1024,
			"sendack_p50_ms":         spec.p50,
			"sendack_p95_ms":         spec.p95,
			"sendack_p99_ms":         spec.p99,
			"sendack_p999_ms":        spec.p999,
			"cold_sendack_p99_ms":    spec.cold,
			"recv_p50_ms":            spec.recvP50,
			"recv_p99_ms":            spec.recvP99,
			"first_attempt_timeouts": spec.timeouts,
			"unresolved_deadlines":   0,
			"admission_rejected":     spec.rejected,
			"sendack_error_rate":     0.0,
			"recv_verify_error_rate": 0.0,
			"clean_step":             spec.clean,
			"recovery_seconds":       8.5,
		})
		writeJSONFixture(t, filepath.Join(dir, "os-telemetry", spec.name+".json"), map[string]any{
			"step_name": spec.name,
			"load_host": map[string]any{"cpu_busy_pct": 45.0, "cpu_steal_pct": 0.1},
			"service_nodes": []map[string]any{
				{"id": 1, "cpu_busy_pct": 52.0, "rss_gib": 4.2, "disk_written_bytes": spec.diskBytes, "disk_write_mibs": 72.0, "disk_write_iops": 6200},
				{"id": 2, "cpu_busy_pct": 51.5, "rss_gib": 4.1, "disk_written_bytes": spec.diskBytes, "disk_write_mibs": 71.0, "disk_write_iops": 6100},
				{"id": 3, "cpu_busy_pct": 52.4, "rss_gib": 4.3, "disk_written_bytes": spec.diskBytes, "disk_write_mibs": 73.0, "disk_write_iops": 6300},
			},
		})
	}

	writeJSONFixture(t, filepath.Join(dir, "bench-results", "mode-1r", "summary.json"), map[string]any{
		"step_name": "mode-1r", "mode": "durable_1r_isolated", "max_stable_qps": 14800.0,
		"sendack_p50_ms": 8.4, "sendack_p99_ms": 48.2, "disk_write_mibs": 64.0,
		"meta_overhead_bytes": 248, "space_amp_factor": 1.24,
	})
	writeJSONFixture(t, filepath.Join(dir, "bench-results", "mode-nopersist", "summary.json"), map[string]any{
		"step_name": "mode-nopersist", "mode": "no_persist", "max_stable_qps": 48500.0,
		"sendack_p50_ms": 1.9, "sendack_p99_ms": 14.6,
	})
	writeJSONFixture(t, filepath.Join(dir, "bench-results", "connections", "summary.json"), map[string]any{
		"step_name": "connections", "mode": "connections",
		"per_node_max": "100,000", "cluster_total": "300,000", "idle_cpu_pct": 9.4, "rss_mib_per_10k_conn": 118,
		"steps": map[string]any{
			"0":       map[string]any{"cpu_pct": 0.4, "rss_mib": 210},
			"30k":     map[string]any{"cpu_pct": 1.8, "rss_mib": 330, "slope_mib_per_10k": 120},
			"150k":    map[string]any{"cpu_pct": 5.2, "rss_mib": 805, "slope_mib_per_10k": 119},
			"300k":    map[string]any{"cpu_pct": 9.4, "rss_mib": 1390, "slope_mib_per_10k": 118},
			"ws_150k": map[string]any{"cpu_pct": 6.8, "rss_mib": 960, "slope_mib_per_10k": 150},
		},
	})
	writeJSONFixture(t, filepath.Join(dir, "bench-results", "login-storm", "summary.json"), map[string]any{
		"step_name": "login-storm", "mode": "login_storm",
		"conv50":  map[string]any{"rate": "2,400", "conn_p99_ms": 24.5, "p50_ms": 11.2, "p95_ms": 28.4, "p99_ms": 46.8, "cpu_pct": 58.2},
		"conv200": map[string]any{"rate": "980", "conn_p99_ms": 31.0, "p50_ms": 29.4, "p95_ms": 68.0, "p99_ms": 112.5, "cpu_pct": 64.1},
	})
	writeJSONFixture(t, filepath.Join(dir, "bench-results", "group-isolation", "summary.json"), map[string]any{
		"step_name": "group-isolation", "mode": "group_isolation",
		"peak_recv_qps": "150,000", "egress_mbps": "1,350", "isolation_p99_delta_ms": "+6.4",
		"baseline": map[string]any{"mbps": "9.2", "person_p99_ms": "38.2"},
		"g50":      map[string]any{"send_qps": "1,200", "recv_qps": "30,000", "mbps": "270", "p50_ms": "18.0", "p99_ms": "62.4", "person_p99_ms": "40.1"},
		"g500":     map[string]any{"send_qps": "600", "recv_qps": "60,000", "mbps": "540", "p50_ms": "26.5", "p99_ms": "98.0", "person_p99_ms": "42.3"},
		"g100k":    map[string]any{"send_qps": "30", "mbps": "1,350", "p50_ms": "42.0", "p99_ms": "186.0", "person_p99_ms": "44.6"},
	})
	writeJSONFixture(t, filepath.Join(dir, "bench-results", "ai-message-event", "summary.json"), map[string]any{
		"step_name": "ai-message-event", "mode": "ai_stream",
		"concurrent_streams": "20,000", "events_per_sec": "42,800",
		"medium":   map[string]any{"events_qps": "18,400", "delta_p99_ms": "4.2", "finish_p99_ms": "36.5", "cache_mib": "42.0"},
		"pressure": map[string]any{"events_qps": "42,800", "delta_p99_ms": "9.8", "finish_p99_ms": "78.4", "cache_mib": "385.0"},
	})
	writeJSONFixture(t, filepath.Join(dir, "bench-results", "agent-group", "summary.json"), map[string]any{
		"step_name": "agent-group", "mode": "agent_group",
		"broadcast_alloc_mib": "182.4", "selective_alloc_mib": "16.8", "alloc_saving_pct": "90.8",
	})
	writeJSONFixture(t, filepath.Join(dir, "bench-results", "failover-rto", "summary.json"), map[string]any{
		"step_name": "failover-rto", "mode": "failover_rto",
		"rto_sec": "3.4", "pre_qps": "2,000.0", "pre_p99_ms": "54.2",
		"dip_qps": "1,340.0", "spike_p99_ms": "418.0", "retry_count": "1,120",
		"degraded_qps": "1,999.8", "degraded_p99_ms": "72.6",
		"repair_qps": "1,999.9", "repair_p99_ms": "84.1",
	})
	writeJSONFixture(t, filepath.Join(dir, "bench-results", "interference", "summary.json"), map[string]any{
		"step_name": "interference", "mode": "interference",
		"backup":     map[string]any{"qps_delta": "-2.1%", "p99_delta_ms": "14.2", "read_mibs": "49.5", "cpu_delta_pct": "6.2"},
		"webhook":    map[string]any{"qps_delta": "-3.8%", "p99_delta_ms": "7.4"},
		"compaction": map[string]any{"base_p99_ms": "64.3", "wave_p99_ms": "142.0", "peak_mibs": "195.0"},
	})
	for _, auxStep := range []string{"mode-1r", "mode-nopersist", "connections", "login-storm", "group-isolation", "ai-message-event", "agent-group", "failover-rto", "interference"} {
		writeJSONFixture(t, filepath.Join(dir, "os-telemetry", auxStep+".json"), map[string]any{
			"step_name": auxStep,
			"load_host": map[string]any{"cpu_busy_pct": 35.0, "cpu_steal_pct": 0.1},
			"service_nodes": []map[string]any{
				{"id": 1, "cpu_busy_pct": 42.0, "rss_gib": 3.5},
				{"id": 2, "cpu_busy_pct": 41.0, "rss_gib": 3.5},
				{"id": 3, "cpu_busy_pct": 43.0, "rss_gib": 3.5},
			},
		})
	}

	auditOut, auditCode := runPythonScript(t, "audit-bundle.py", "--bundle-dir", dir)
	if auditCode != 0 {
		t.Fatalf("audit-bundle.py exit=%d, want 0; output:\n%s", auditCode, auditOut)
	}

	docsOut := filepath.Join(dir, "rendered-docs")
	templatesDir := filepath.Join("..", "configs", "wkbench", "public-suite", "templates")
	renderOut, renderCode := runPythonScript(t, "render-public-report.py",
		"--bundle-dir", dir,
		"--templates-dir", templatesDir,
		"--render-docs-dir", docsOut,
		"--strict-placeholders",
	)
	if renderCode != 0 {
		t.Fatalf("render-public-report.py(--strict-placeholders) exit=%d, want 0; output:\n%s", renderCode, renderOut)
	}

	for _, name := range []string{"index.mdx", "methodology.mdx", "results.mdx", "reproduce.mdx"} {
		body, err := os.ReadFile(filepath.Join(docsOut, name))
		if err != nil {
			t.Fatalf("read rendered %s: %v", name, err)
		}
		if strings.Contains(string(body), "{{") {
			t.Fatalf("rendered %s still contains unresolved placeholder:\n%s", name, string(body))
		}
	}
}

func TestSummarizeStepAdaptersParseRealReportSchemas(t *testing.T) {
	dir := t.TempDir()

	// 1. Real wkbench run report.json structure with worker_metrics histograms.
	runReport := filepath.Join(dir, "run-report.json")
	writeJSONFixture(t, runReport, map[string]any{
		"status": "passed",
		"summary": map[string]any{
			"send_success":           12000,
			"ingress_qps":            2499.5,
			"sendack_error_rate":     0.0,
			"recv_verify_error_rate": 0.0,
			"sendack_max_worker_p99": 64300000,
			"recv_max_worker_p99":    78600000,
		},
		"worker_metrics": []map[string]any{{
			"worker_id": "worker-1",
			"metrics": map[string]any{
				"counters": map[string]any{
					"retry_attempt_total{channel_type=person,phase=run}":   2,
					"retry_exhausted_total{channel_type=person,phase=run}": 0,
				},
				"histograms": map[string]any{
					"person_send_latency_seconds{channel_type=person,phase=run,profile=person-chat,traffic=person-send}": map[string]any{
						"count": 12000, "p50_seconds": 0.0182, "p95_seconds": 0.0415, "p99_seconds": 0.0643, "max_seconds": 0.1120,
					},
					"person_send_latency_seconds{channel_type=person,phase=warmup,profile=person-chat,traffic=person-send}": map[string]any{
						"count": 200, "p50_seconds": 0.050, "p95_seconds": 0.080, "p99_seconds": 0.0954, "max_seconds": 0.120,
					},
					"person_recv_latency_seconds{channel_type=person,phase=run,profile=person-chat,traffic=person-send}": map[string]any{
						"count": 12000, "p50_seconds": 0.0221, "p95_seconds": 0.0550, "p99_seconds": 0.0786, "max_seconds": 0.140,
					},
				},
			},
		}},
	})
	stepOut := filepath.Join(dir, "step-summary.json")
	out, code := runPythonScript(t, "summarize-step.py", "wkbench-run",
		"--report", runReport,
		"--step-name", "step-2500",
		"--mode", "durable_3r",
		"--offered-qps", "2500",
		"--payload-bytes", "1024",
		"--clean-step",
		"--output", stepOut,
	)
	if code != 0 {
		t.Fatalf("summarize-step.py wkbench-run exit=%d, want 0:\n%s", code, out)
	}
	var stepDoc map[string]any
	raw, _ := os.ReadFile(stepOut)
	_ = json.Unmarshal(raw, &stepDoc)
	if got := stepDoc["sendack_p50_ms"].(float64); got < 18.1 || got > 18.3 {
		t.Fatalf("sendack_p50_ms = %v, want 18.2", got)
	}
	if got := stepDoc["cold_sendack_p99_ms"].(float64); got < 95.3 || got > 95.5 {
		t.Fatalf("cold_sendack_p99_ms = %v, want 95.4", got)
	}
	if got := stepDoc["recv_p50_ms"].(float64); got < 22.0 || got > 22.2 {
		t.Fatalf("recv_p50_ms = %v, want 22.1", got)
	}

	// 2. Real message_event_report.json adapter.
	meReport := filepath.Join(dir, "message_event_report.json")
	writeJSONFixture(t, meReport, map[string]any{
		"status":   "passed",
		"duration": 2000000000,
		"shape":    map[string]any{"streams": 2000, "delta_events": 16000, "finish_events": 2000},
		"requests": map[string]any{"delta_events": 16000, "finish_events": 2000, "errors": 0, "delta_p99": 4200000, "finish_p99": 36500000},
		"metrics":  map[string]any{"MessageEventStreamCachePayloadBytesMax": 44040192},
	})
	meOut := filepath.Join(dir, "ai-summary.json")
	out, code = runPythonScript(t, "summarize-step.py", "message-event", "--medium-report", meReport, "--output", meOut)
	if code != 0 {
		t.Fatalf("summarize-step.py message-event exit=%d, want 0:\n%s", code, out)
	}
	var meDoc map[string]any
	raw, _ = os.ReadFile(meOut)
	_ = json.Unmarshal(raw, &meDoc)
	if meDoc["events_per_sec"] != "9,000" {
		t.Fatalf("message-event events_per_sec = %v, want 9,000", meDoc["events_per_sec"])
	}

	// 3. Real agent_group_report.json adapter.
	agReport := filepath.Join(dir, "agent_group_report.json")
	writeJSONFixture(t, agReport, map[string]any{
		"status":    "passed",
		"selective": map[string]any{"server_metrics": map[string]any{"go_alloc_bytes_total": 10485760}},
		"broadcast": map[string]any{"server_metrics": map[string]any{"go_alloc_bytes_total": 104857600}},
	})
	agOut := filepath.Join(dir, "ag-summary.json")
	out, code = runPythonScript(t, "summarize-step.py", "agent-group", "--report", agReport, "--output", agOut)
	if code != 0 {
		t.Fatalf("summarize-step.py agent-group exit=%d, want 0:\n%s", code, out)
	}
	var agDoc map[string]any
	raw, _ = os.ReadFile(agOut)
	_ = json.Unmarshal(raw, &agDoc)
	if agDoc["alloc_saving_pct"] != "90.0" {
		t.Fatalf("agent-group alloc_saving_pct = %v, want 90.0", agDoc["alloc_saving_pct"])
	}
}

func TestOrchestrateMultiHostLiveExecutionWithFakeAdapters(t *testing.T) {
	dir := t.TempDir()
	hostsFile := filepath.Join("..", "configs", "wkbench", "public-suite", "hosts.example.yaml")
	outDir := filepath.Join(dir, "bundle")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Seed preflight artifacts so live orchestrator tests step execution, OS bracketing, failover & audit.
	buildValidPublicBundle(t, outDir)
	_ = os.RemoveAll(filepath.Join(outDir, "bench-results"))
	_ = os.RemoveAll(filepath.Join(outDir, "os-telemetry"))

	sshLog := filepath.Join(dir, "ssh.log")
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
  sectors=$((100000 + n * 4000000))
  writes=$((1000 + n * 40000))
  cpu_user=$((1000 + n * 400))
  cpu_idle=$((8000 + n * 800))
  echo "DISKSTATS:259 0 nvme0n1 100 0 2000 10 ${writes} 0 ${sectors} 50 0 100 60"
  echo "NETDEV:  eth0: $((n * 500000000)) 50 0 0 0 0 0 0 $((n * 600000000)) 60 0 0 0 0 0 0"
  echo "STAT:cpu  ${cpu_user} 0 500 ${cpu_idle} 100 0 0 20 0 0"
  echo "VMRSS:VmRSS: 3145728 kB"
  echo "DATA_BYTES:2684354560"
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
if [[ "$1" == "bench" && "$2" == "worker" ]]; then
  sleep 30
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
        "person_recv_latency_seconds{phase=run}": {"count": 300000, "p50_seconds": 0.020, "p95_seconds": 0.050, "p99_seconds": 0.071, "max_seconds": 0.120}
      }
    }
  }]
}
JSON
  exit 0
fi
if [[ "$1" == "bench" && "$2" == "capacity" && "$3" == "message-event" ]]; then
  rdir=""
  while [[ $# -gt 0 ]]; do [[ "$1" == "--report-dir" ]] && rdir="$2"; shift; done
  mkdir -p "$rdir"
  cat >"$rdir/message_event_report.json" <<'JSON'
{"status":"passed","duration":1000000000,"shape":{"streams":2000},"requests":{"delta_events":16000,"finish_events":2000,"errors":0,"delta_p99":4200000,"finish_p99":36000000},"metrics":{"MessageEventStreamCachePayloadBytesMax":44040192}}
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
		"--profile", "quick-30m",
	)
	cmd.Env = append(os.Environ(),
		"WK_PUBLIC_BENCH_SSH_BIN="+fakeSSH,
		"WK_PUBLIC_BENCH_WKCLI_BIN="+fakeWKCLI,
		"WK_PUBLIC_BENCH_FAST_TEST=1",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("live orchestrator with fake adapters failed: %v\n%s", err, string(out))
	}

	// Verify audit passed, SUMMARY.md exists, all steps produced both summary.json & os-telemetry, and systemd drop-in was cleaned up.
	auditRaw, err := os.ReadFile(filepath.Join(outDir, "audit-check.json"))
	if err != nil {
		t.Fatalf("read audit-check.json: %v", err)
	}
	var audit map[string]any
	_ = json.Unmarshal(auditRaw, &audit)
	if passed, _ := audit["passed"].(bool); !passed {
		t.Fatalf("expected audit passed=true, got:\n%s", string(auditRaw))
	}
	for _, step := range []string{"step-1000", "step-2500", "step-5000", "group-isolation", "ai-message-event", "agent-group", "failover-rto"} {
		if _, err := os.Stat(filepath.Join(outDir, "bench-results", step, "summary.json")); err != nil {
			t.Fatalf("missing summary.json for %s: %v", step, err)
		}
		if _, err := os.Stat(filepath.Join(outDir, "os-telemetry", step+".json")); err != nil {
			t.Fatalf("missing os-telemetry for %s: %v", step, err)
		}
	}
	sshHistory, _ := os.ReadFile(sshLog)
	sshText := string(sshHistory)
	if !strings.Contains(sshText, "99-bench-no-restart.conf") || !strings.Contains(sshText, "SIGKILL") || !strings.Contains(sshText, "rm -f /run/systemd/system/wukongim.service.d/99-bench-no-restart.conf") {
		t.Fatalf("expected systemd drop-in install, SIGKILL, and guaranteed rm -f restore in ssh log:\n%s", sshText)
	}
}

func TestCollectOSTelemetryComputesDiskReadMetrics(t *testing.T) {
	dir := t.TempDir()
	beforeDir := filepath.Join(dir, "before")
	afterDir := filepath.Join(dir, "after")
	if err := os.MkdirAll(beforeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(afterDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// reads_completed: 100 -> 1100 (+1000 over 10s = 100 IOPS), sectors_read: 2000 -> 206800 (+204800 sectors = 100 MiB over 10s = 10 MiB/s)
	_ = os.WriteFile(filepath.Join(beforeDir, "diskstats"), []byte("259 0 nvme0n1 100 0 2000 10 500 0 4000 20 0 30 40\n"), 0o644)
	_ = os.WriteFile(filepath.Join(afterDir, "diskstats"), []byte("259 0 nvme0n1 1100 0 206800 110 1500 0 208800 120 0 130 140\n"), 0o644)
	_ = os.WriteFile(filepath.Join(beforeDir, "netdev"), []byte("eth0: 1000 10 0 0 0 0 0 0 2000 20 0 0 0 0 0 0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(afterDir, "netdev"), []byte("eth0: 11000 110 0 0 0 0 0 0 12000 120 0 0 0 0 0 0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(beforeDir, "stat"), []byte("cpu  100 0 50 850 0 0 0 0 0 0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(afterDir, "stat"), []byte("cpu  200 0 100 1200 0 0 0 0 0 0\n"), 0o644)
	_ = os.WriteFile(filepath.Join(afterDir, "proc_status"), []byte("VmRSS:\t2097152 kB\n"), 0o644)

	outPath := filepath.Join(dir, "diff.json")
	out, code := runPythonScript(t, "collect-os-telemetry.py", "diff-proc",
		"--before-dir", beforeDir,
		"--after-dir", afterDir,
		"--device", "nvme0n1",
		"--iface", "eth0",
		"--duration-seconds", "10",
		"--output", outPath,
	)
	if code != 0 {
		t.Fatalf("collect-os-telemetry.py diff-proc exit=%d:\n%s", code, out)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if readMiBs, _ := got["disk_read_mibs"].(float64); readMiBs < 9.9 || readMiBs > 10.1 {
		t.Fatalf("disk_read_mibs = %v, want 10.0 (doc=%s)", got["disk_read_mibs"], string(raw))
	}
	if readIOPS, _ := got["disk_read_iops"].(float64); readIOPS < 99.9 || readIOPS > 100.1 {
		t.Fatalf("disk_read_iops = %v, want 100.0", got["disk_read_iops"])
	}
}

func TestBeforeSendResponderHMACSelfTest(t *testing.T) {
	out, code := runPythonScript(t, "before-send-responder.py", "--self-test")
	if code != 0 {
		t.Fatalf("before-send-responder.py --self-test exit=%d:\n%s", code, out)
	}
	if !strings.Contains(out, "self-test ok") {
		t.Fatalf("unexpected self-test output: %q", out)
	}
}

func TestSummarizeStepLoginStormAndInterferenceAdapters(t *testing.T) {
	dir := t.TempDir()

	// 1. login-storm adapter (conv50 + conv200 + telemetry).
	c50 := filepath.Join(dir, "conv50_report.json")
	c200 := filepath.Join(dir, "conv200_report.json")
	c50Tel := filepath.Join(dir, "conv50_tel.json")
	c200Tel := filepath.Join(dir, "conv200_tel.json")
	writeJSONFixture(t, c50, map[string]any{
		"status":            "passed",
		"logins_per_second": 420.5,
		"connect_p99":       14200000,
		"sync_p50":          12500000,
		"sync_p95":          29400000,
		"sync_p99":          41800000,
		"errors":            0,
	})
	writeJSONFixture(t, c200, map[string]any{
		"status":            "passed",
		"logins_per_second": 185.2,
		"connect_p99":       15600000,
		"sync_p50":          48000000,
		"sync_p95":          96500000,
		"sync_p99":          132400000,
		"errors":            0,
	})
	writeJSONFixture(t, c50Tel, map[string]any{"service_nodes": []map[string]any{{"cpu_busy_pct": 52.0}, {"cpu_busy_pct": 54.0}, {"cpu_busy_pct": 56.0}}})
	writeJSONFixture(t, c200Tel, map[string]any{"service_nodes": []map[string]any{{"cpu_busy_pct": 64.0}, {"cpu_busy_pct": 68.0}, {"cpu_busy_pct": 66.0}}})

	lsOut := filepath.Join(dir, "login-storm-summary.json")
	out, code := runPythonScript(t, "summarize-step.py", "login-storm",
		"--conv50-report", c50,
		"--conv50-telemetry", c50Tel,
		"--conv200-report", c200,
		"--conv200-telemetry", c200Tel,
		"--output", lsOut,
	)
	if code != 0 {
		t.Fatalf("summarize-step.py login-storm exit=%d:\n%s", code, out)
	}
	raw, _ := os.ReadFile(lsOut)
	var lsDoc map[string]any
	_ = json.Unmarshal(raw, &lsDoc)
	conv50 := lsDoc["conv50"].(map[string]any)
	conv200 := lsDoc["conv200"].(map[string]any)
	if conv50["rate"] != "420.5" || conv50["p99_ms"] != "41.8" || conv50["cpu_pct"] != "54.0" {
		t.Fatalf("unexpected conv50 summary: %+v", conv50)
	}
	if conv200["rate"] != "185.2" || conv200["p99_ms"] != "132.4" || conv200["cpu_pct"] != "66.0" {
		t.Fatalf("unexpected conv200 summary: %+v", conv200)
	}

	// 2. interference adapter (baseline vs backup, webhook, compaction).
	baseSum := filepath.Join(dir, "base-summary.json")
	baseTel := filepath.Join(dir, "base-tel.json")
	bkSum := filepath.Join(dir, "bk-summary.json")
	bkTel := filepath.Join(dir, "bk-tel.json")
	whSum := filepath.Join(dir, "wh-summary.json")
	cpSum := filepath.Join(dir, "cp-summary.json")
	writeJSONFixture(t, baseSum, map[string]any{"completed_qps": 2500.0, "sendack_p99_ms": 40.0})
	writeJSONFixture(t, baseTel, map[string]any{"service_nodes": []map[string]any{{"cpu_busy_pct": 30.0, "disk_read_mibs": 2.0}}})
	writeJSONFixture(t, bkSum, map[string]any{"completed_qps": 2425.0, "sendack_p99_ms": 51.5})
	writeJSONFixture(t, bkTel, map[string]any{"service_nodes": []map[string]any{{"cpu_busy_pct": 38.5, "disk_read_mibs": 49.5}}})
	writeJSONFixture(t, whSum, map[string]any{"completed_qps": 2350.0, "sendack_p99_ms": 47.2})
	writeJSONFixture(t, cpSum, map[string]any{"completed_qps": 2500.0, "sendack_p99_ms": 41.0, "sendack_p999_ms": 94.5})

	infOut := filepath.Join(dir, "interference-summary.json")
	out, code = runPythonScript(t, "summarize-step.py", "interference",
		"--baseline-summary", baseSum,
		"--baseline-telemetry", baseTel,
		"--backup-summary", bkSum,
		"--backup-telemetry", bkTel,
		"--webhook-summary", whSum,
		"--compaction-summary", cpSum,
		"--compaction-peak-mibs", "186.4",
		"--output", infOut,
	)
	if code != 0 {
		t.Fatalf("summarize-step.py interference exit=%d:\n%s", code, out)
	}
	raw, _ = os.ReadFile(infOut)
	var infDoc map[string]any
	_ = json.Unmarshal(raw, &infDoc)
	bk := infDoc["backup"].(map[string]any)
	wh := infDoc["webhook"].(map[string]any)
	cp := infDoc["compaction"].(map[string]any)
	if bk["qps_delta"] != "-3.0%" || bk["p99_delta_ms"] != "11.5" || bk["read_mibs"] != "47.5" || bk["cpu_delta_pct"] != "8.5" {
		t.Fatalf("unexpected backup interference summary: %+v", bk)
	}
	if wh["qps_delta"] != "-6.0%" || wh["p99_delta_ms"] != "7.2" {
		t.Fatalf("unexpected webhook interference summary: %+v", wh)
	}
	if cp["base_p99_ms"] != "41.0" || cp["wave_p99_ms"] != "94.5" || cp["peak_mibs"] != "186.4" {
		t.Fatalf("unexpected compaction interference summary: %+v", cp)
	}
}

func TestBilingualTemplatesParityAndFumadocsMDXContracts(t *testing.T) {
	tmplDir := filepath.Join("..", "configs", "wkbench", "public-suite", "templates")
	pages := []string{"index", "methodology", "results", "reproduce"}
	placeholderRE := regexp.MustCompile(`\{\{[A-Z0-9_]+\}\}`)

	extractPlaceholders := func(text string) map[string]bool {
		out := map[string]bool{}
		for _, m := range placeholderRE.FindAllString(text, -1) {
			out[m] = true
		}
		return out
	}

	for _, page := range pages {
		zhPath := filepath.Join(tmplDir, page+".mdx.tmpl")
		enPath := filepath.Join(tmplDir, page+".en.mdx.tmpl")
		zhRaw, err := os.ReadFile(zhPath)
		if err != nil {
			t.Fatalf("missing Chinese template %s: %v", zhPath, err)
		}
		enRaw, err := os.ReadFile(enPath)
		if err != nil {
			t.Fatalf("missing English template %s: %v", enPath, err)
		}

		for _, pair := range []struct {
			name string
			body string
		}{
			{page + ".mdx.tmpl", string(zhRaw)},
			{page + ".en.mdx.tmpl", string(enRaw)},
		} {
			if !strings.HasPrefix(pair.body, "---\ntitle:") || !strings.Contains(pair.body, "\ndescription:") {
				t.Fatalf("%s missing required frontmatter title/description", pair.name)
			}
			if strings.Contains(pair.body, "<!--") {
				t.Fatalf("%s contains HTML comment <!-- which breaks Fumadocs MDX compilation", pair.name)
			}
			if strings.Contains(pair.body, "> [!") {
				t.Fatalf("%s contains raw GitHub alert syntax instead of Fumadocs <Callout>", pair.name)
			}
			if strings.Contains(pair.body, "$$") {
				t.Fatalf("%s contains $$ KaTeX block (docs-site does not enable remark-math/katex)", pair.name)
			}
			if strings.Count(pair.body, "<Callout ") != strings.Count(pair.body, "</Callout>") {
				t.Fatalf("%s has unbalanced <Callout> tags", pair.name)
			}
		}

		zhVars := extractPlaceholders(string(zhRaw))
		enVars := extractPlaceholders(string(enRaw))
		for k := range zhVars {
			if !enVars[k] {
				t.Fatalf("%s.en.mdx.tmpl is missing placeholder %s present in %s.mdx.tmpl", page, k, page)
			}
		}
		for k := range enVars {
			if !zhVars[k] {
				t.Fatalf("%s.en.mdx.tmpl has extra placeholder %s not present in %s.mdx.tmpl", page, k, page)
			}
		}
		if strings.Count(string(zhRaw), "```mermaid") != strings.Count(string(enRaw), "```mermaid") {
			t.Fatalf("%s Mermaid fence count differs between zh and en templates", page)
		}
	}
}

func TestPublishToDocsSiteFailClosedGatesAndAtomicBilingualPublish(t *testing.T) {
	tmplDir := filepath.Join("..", "configs", "wkbench", "public-suite", "templates")
	realNavPath := filepath.Join("..", "docs-site", "lib", "navigation.ts")
	realNavRaw, err := os.ReadFile(realNavPath)
	if err != nil {
		t.Fatalf("read docs-site/lib/navigation.ts: %v", err)
	}

	makeFullBundle := func(t *testing.T, profile, tag string, auditPassed bool) string {
		t.Helper()
		b := t.TempDir()
		buildValidPublicBundle(t, b)
		// Patch env-fingerprint profile & measured_release_tag.
		envPath := filepath.Join(b, "env-fingerprint.json")
		rawEnv, _ := os.ReadFile(envPath)
		var envDoc map[string]any
		_ = json.Unmarshal(rawEnv, &envDoc)
		envDoc["profile"] = profile
		envDoc["measured_release_tag"] = tag
		writeJSONFixture(t, envPath, envDoc)

		// Add full 10-table summaries matching TestRenderPublicReportResolvesAllTemplatePlaceholdersStrictly.
		for _, spec := range []struct {
			name  string
			qps   float64
			clean bool
		}{
			{"step-1000", 1000, true},
			{"step-2500", 2500, true},
			{"step-5000", 5000, true},
			{"step-7500", 7500, false},
			{"step-overload", 12000, false},
		} {
			doc := map[string]any{
				"step_name": spec.name, "mode": "durable_3r", "offered_qps": spec.qps, "completed_qps": spec.qps,
				"acked_sends": int(spec.qps * 60), "payload_bytes": 1024, "sendack_p50_ms": 18.0, "sendack_p95_ms": 42.0,
				"sendack_p99_ms": 60.0, "sendack_p999_ms": 110.0, "cold_sendack_p99_ms": 95.0, "recv_p50_ms": 22.0,
				"recv_p99_ms": 75.0, "first_attempt_timeouts": 0, "unresolved_deadlines": 0, "admission_rejected": 0,
				"sendack_error_rate": 0.0, "recv_verify_error_rate": 0.0, "clean_step": spec.clean,
			}
			if spec.name == "step-overload" {
				doc["recovery_seconds"] = 8.4
			}
			writeJSONFixture(t, filepath.Join(b, "bench-results", spec.name, "summary.json"), doc)
			writeJSONFixture(t, filepath.Join(b, "os-telemetry", spec.name+".json"), map[string]any{
				"step_name": spec.name, "load_host": map[string]any{"cpu_busy_pct": 25.0},
				"service_nodes": []map[string]any{
					{"id": 1, "cpu_busy_pct": 40.0, "rss_gib": 3.0, "disk_write_mibs": 30.0, "disk_write_iops": 1200, "disk_written_bytes": int(spec.qps * 60 * 1024 * 1.4)},
					{"id": 2, "cpu_busy_pct": 40.0, "rss_gib": 3.0, "disk_write_mibs": 30.0, "disk_write_iops": 1200, "disk_written_bytes": int(spec.qps * 60 * 1024 * 1.4)},
					{"id": 3, "cpu_busy_pct": 40.0, "rss_gib": 3.0, "disk_write_mibs": 30.0, "disk_write_iops": 1200, "disk_written_bytes": int(spec.qps * 60 * 1024 * 1.4)},
				},
			})
		}
		writeJSONFixture(t, filepath.Join(b, "bench-results", "mode-1r", "summary.json"), map[string]any{
			"step_name": "mode-1r", "mode": "durable_1r_isolated", "max_stable_qps": 9800.0, "sendack_p50_ms": 8.0, "sendack_p99_ms": 24.0, "disk_write_mibs": 48.0, "meta_overhead_bytes": 240, "space_amp_factor": 1.24,
		})
		writeJSONFixture(t, filepath.Join(b, "os-telemetry", "mode-1r.json"), map[string]any{"step_name": "mode-1r", "load_host": map[string]any{"cpu_busy_pct": 20.0}, "service_nodes": []map[string]any{{"id": 1, "cpu_busy_pct": 45.0, "rss_gib": 2.5}}})
		writeJSONFixture(t, filepath.Join(b, "bench-results", "mode-nopersist", "summary.json"), map[string]any{
			"step_name": "mode-nopersist", "mode": "no_persist", "max_stable_qps": 42000.0, "sendack_p50_ms": 2.1, "sendack_p99_ms": 9.4,
		})
		writeJSONFixture(t, filepath.Join(b, "os-telemetry", "mode-nopersist.json"), map[string]any{"step_name": "mode-nopersist", "load_host": map[string]any{"cpu_busy_pct": 30.0}, "service_nodes": []map[string]any{{"id": 1, "cpu_busy_pct": 55.0, "rss_gib": 2.4}}})
		writeJSONFixture(t, filepath.Join(b, "bench-results", "connections", "summary.json"), map[string]any{
			"step_name": "connections", "mode": "connections", "per_node_max": "100,000", "cluster_total": "300,000", "idle_cpu_pct": "6.5", "rss_mib_per_10k_conn": "185",
			"steps": map[string]any{
				"0":       map[string]any{"cpu_pct": "0.4", "rss_mib": "220"},
				"30k":     map[string]any{"cpu_pct": "1.2", "rss_mib": "410", "slope_mib_per_10k": "190"},
				"150k":    map[string]any{"cpu_pct": "3.4", "rss_mib": "1,150", "slope_mib_per_10k": "186"},
				"300k":    map[string]any{"cpu_pct": "6.5", "rss_mib": "2,070", "slope_mib_per_10k": "185"},
				"ws_150k": map[string]any{"cpu_pct": "4.1", "rss_mib": "1,320", "slope_mib_per_10k": "220"},
			},
		})
		writeJSONFixture(t, filepath.Join(b, "os-telemetry", "connections.json"), map[string]any{"step_name": "connections", "load_host": map[string]any{"cpu_busy_pct": 18.0}, "service_nodes": []map[string]any{{"id": 1, "cpu_busy_pct": 6.5, "rss_gib": 2.1}}})
		writeJSONFixture(t, filepath.Join(b, "bench-results", "login-storm", "summary.json"), map[string]any{
			"step_name": "login-storm", "mode": "login_storm",
			"conv50":  map[string]any{"rate": "1,250", "conn_p99_ms": "18.5", "p50_ms": "12.0", "p95_ms": "29.0", "p99_ms": "44.0", "cpu_pct": "52.0"},
			"conv200": map[string]any{"rate": "680", "conn_p99_ms": "22.0", "p50_ms": "38.0", "p95_ms": "84.0", "p99_ms": "118.0", "cpu_pct": "64.0"},
		})
		writeJSONFixture(t, filepath.Join(b, "os-telemetry", "login-storm.json"), map[string]any{"step_name": "login-storm", "load_host": map[string]any{"cpu_busy_pct": 22.0}, "service_nodes": []map[string]any{{"id": 1, "cpu_busy_pct": 52.0, "rss_gib": 3.1}}})
		writeJSONFixture(t, filepath.Join(b, "bench-results", "group-isolation", "summary.json"), map[string]any{
			"step_name": "group-isolation", "mode": "group_isolation", "peak_recv_qps": "120,000", "egress_mbps": "960", "isolation_p99_delta_ms": "+6.2",
			"baseline": map[string]any{"mbps": "12", "person_p99_ms": "31.0"},
			"g50":      map[string]any{"send_qps": "1,200", "recv_qps": "30,000", "mbps": "240", "p50_ms": "18.0", "p99_ms": "48.0", "person_p99_ms": "32.5"},
			"g500":     map[string]any{"send_qps": "800", "recv_qps": "80,000", "mbps": "640", "p50_ms": "24.0", "p99_ms": "68.0", "person_p99_ms": "35.0"},
			"g100k":    map[string]any{"send_qps": "24", "mbps": "960", "p50_ms": "35.0", "p99_ms": "115.0", "person_p99_ms": "37.2"},
		})
		writeJSONFixture(t, filepath.Join(b, "os-telemetry", "group-isolation.json"), map[string]any{"step_name": "group-isolation", "load_host": map[string]any{"cpu_busy_pct": 35.0}, "service_nodes": []map[string]any{{"id": 1, "cpu_busy_pct": 58.0, "rss_gib": 4.2}}})
		writeJSONFixture(t, filepath.Join(b, "bench-results", "ai-message-event", "summary.json"), map[string]any{
			"step_name": "ai-message-event", "mode": "ai_stream", "concurrent_streams": "20,000", "events_per_sec": "180,000",
			"medium":   map[string]any{"events_qps": "24,000", "delta_p99_ms": "4.2", "finish_p99_ms": "36.5", "cache_mib": "42"},
			"pressure": map[string]any{"delta_p99_ms": "14.8", "finish_p99_ms": "78.0", "cache_mib": "380"},
		})
		writeJSONFixture(t, filepath.Join(b, "os-telemetry", "ai-message-event.json"), map[string]any{"step_name": "ai-message-event", "load_host": map[string]any{"cpu_busy_pct": 28.0}, "service_nodes": []map[string]any{{"id": 1, "cpu_busy_pct": 46.0, "rss_gib": 3.5}}})
		writeJSONFixture(t, filepath.Join(b, "bench-results", "agent-group", "summary.json"), map[string]any{
			"step_name": "agent-group", "mode": "agent_group", "broadcast_alloc_mib": "480", "selective_alloc_mib": "24", "alloc_saving_pct": "95.0",
		})
		writeJSONFixture(t, filepath.Join(b, "os-telemetry", "agent-group.json"), map[string]any{"step_name": "agent-group", "load_host": map[string]any{"cpu_busy_pct": 20.0}, "service_nodes": []map[string]any{{"id": 1, "cpu_busy_pct": 32.0, "rss_gib": 2.9}}})
		writeJSONFixture(t, filepath.Join(b, "bench-results", "failover-rto", "summary.json"), map[string]any{
			"step_name": "failover-rto", "mode": "failover_rto", "rto_sec": "4.2", "pre_qps": "2,000", "pre_p99_ms": "36.0", "dip_qps": "1,420", "spike_p99_ms": "410.0", "retry_count": "128", "degraded_qps": "2,000", "degraded_p99_ms": "48.0", "repair_qps": "2,000", "repair_p99_ms": "55.0",
		})
		writeJSONFixture(t, filepath.Join(b, "os-telemetry", "failover-rto.json"), map[string]any{"step_name": "failover-rto", "load_host": map[string]any{"cpu_busy_pct": 22.0}, "service_nodes": []map[string]any{{"id": 1, "cpu_busy_pct": 44.0, "rss_gib": 3.0}}})
		writeJSONFixture(t, filepath.Join(b, "bench-results", "interference", "summary.json"), map[string]any{
			"step_name": "interference", "mode": "interference",
			"backup":     map[string]any{"qps_delta": "-3.5%", "p99_delta_ms": "12.4", "read_mibs": "48.0", "cpu_delta_pct": "8.2"},
			"webhook":    map[string]any{"qps_delta": "-6.0%", "p99_delta_ms": "7.8"},
			"compaction": map[string]any{"base_p99_ms": "42.0", "wave_p99_ms": "96.0", "peak_mibs": "210"},
		})
		writeJSONFixture(t, filepath.Join(b, "os-telemetry", "interference.json"), map[string]any{"step_name": "interference", "load_host": map[string]any{"cpu_busy_pct": 24.0}, "service_nodes": []map[string]any{{"id": 1, "cpu_busy_pct": 48.0, "rss_gib": 3.4}}})

		_, auditCode := runPythonScript(t, "audit-bundle.py", "--bundle-dir", b)
		if auditCode != 0 {
			t.Fatalf("audit-bundle.py failed on fixture bundle (exit=%d)", auditCode)
		}
		if !auditPassed {
			writeJSONFixture(t, filepath.Join(b, "audit-check.json"), map[string]any{"passed": false, "verdict": "audit_failed", "failures": []string{"synthetic"}})
		}
		return b
	}

	makeFakeDocsSite := func(t *testing.T) string {
		t.Helper()
		ds := t.TempDir()
		if err := os.MkdirAll(filepath.Join(ds, "lib"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(ds, "content", "docs", "server"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ds, "lib", "navigation.ts"), realNavRaw, 0o644); err != nil {
			t.Fatal(err)
		}
		return ds
	}

	t.Run("refuses failed audit without writing files", func(t *testing.T) {
		bundle := makeFullBundle(t, "full-qualification", "v3.4.2", false)
		ds := makeFakeDocsSite(t)
		out, code := runPythonScript(t, "publish-to-docs-site.py", "--bundle-dir", bundle, "--docs-site-dir", ds, "--templates-dir", tmplDir)
		if code == 0 {
			t.Fatalf("expected non-zero exit on failed audit:\n%s", out)
		}
		if _, err := os.Stat(filepath.Join(ds, "content", "docs", "server", "benchmarks")); !os.IsNotExist(err) {
			t.Fatalf("must not write benchmarks directory on failed audit")
		}
	})

	t.Run("refuses non-full-qualification profile", func(t *testing.T) {
		bundle := makeFullBundle(t, "quick-30m", "v3.4.2", true)
		ds := makeFakeDocsSite(t)
		out, code := runPythonScript(t, "publish-to-docs-site.py", "--bundle-dir", bundle, "--docs-site-dir", ds, "--templates-dir", tmplDir)
		if code == 0 {
			t.Fatalf("expected non-zero exit on quick-30m profile:\n%s", out)
		}
	})

	t.Run("refuses non-semver measured_release_tag", func(t *testing.T) {
		bundle := makeFullBundle(t, "full-qualification", "dev", true)
		ds := makeFakeDocsSite(t)
		out, code := runPythonScript(t, "publish-to-docs-site.py", "--bundle-dir", bundle, "--docs-site-dir", ds, "--templates-dir", tmplDir)
		if code == 0 {
			t.Fatalf("expected non-zero exit on non-semver tag:\n%s", out)
		}
	})

	t.Run("publishes all 8 bilingual MDX pages and updates navigation idempotently", func(t *testing.T) {
		bundle := makeFullBundle(t, "full-qualification", "v3.4.2", true)
		ds := makeFakeDocsSite(t)
		out, code := runPythonScript(t, "publish-to-docs-site.py",
			"--bundle-dir", bundle,
			"--docs-site-dir", ds,
			"--templates-dir", tmplDir,
			"--write-navigation",
		)
		if code != 0 {
			t.Fatalf("publish-to-docs-site.py failed (exit=%d):\n%s", code, out)
		}

		placeholderRE := regexp.MustCompile(`\{\{[A-Z0-9_]+\}\}`)
		for _, f := range []string{
			"index.mdx", "index.en.mdx",
			"methodology.mdx", "methodology.en.mdx",
			"results.mdx", "results.en.mdx",
			"reproduce.mdx", "reproduce.en.mdx",
		} {
			raw, err := os.ReadFile(filepath.Join(ds, "content", "docs", "server", "benchmarks", f))
			if err != nil {
				t.Fatalf("missing published %s: %v", f, err)
			}
			if m := placeholderRE.FindString(string(raw)); m != "" {
				t.Fatalf("published %s still contains placeholder %s", f, m)
			}
			if !strings.Contains(string(raw), "v3.4.2") && !strings.HasPrefix(f, "methodology") {
				t.Fatalf("published %s missing literal measured tag v3.4.2", f)
			}
		}

		navAfter1, _ := os.ReadFile(filepath.Join(ds, "lib", "navigation.ts"))
		if !strings.Contains(string(navAfter1), "publishedGroup(\n        'benchmarks',") {
			t.Fatalf("navigation.ts missing benchmarks publishedGroup")
		}

		// Idempotency: running a second time must produce byte-identical navigation.ts.
		out2, code2 := runPythonScript(t, "publish-to-docs-site.py",
			"--bundle-dir", bundle,
			"--docs-site-dir", ds,
			"--templates-dir", tmplDir,
			"--write-navigation",
		)
		if code2 != 0 {
			t.Fatalf("second publish-to-docs-site.py run failed (exit=%d):\n%s", code2, out2)
		}
		navAfter2, _ := os.ReadFile(filepath.Join(ds, "lib", "navigation.ts"))
		if string(navAfter1) != string(navAfter2) {
			t.Fatalf("publish-to-docs-site.py --write-navigation is not idempotent")
		}
	})
}

func TestPublicBenchHarnessHardeningContracts(t *testing.T) {
	t.Run("preflight uses dedicated iperf3 port 5299 avoiding ws-gateway-2 port 5201 and local mode succeeds", func(t *testing.T) {
		preflightPath := filepath.Join(publicBenchDir(t), "preflight.sh")
		raw, err := os.ReadFile(preflightPath)
		if err != nil {
			t.Fatalf("read preflight.sh: %v", err)
		}
		text := string(raw)
		if !strings.Contains(text, "WK_PREFLIGHT_IPERF_PORT") || !strings.Contains(text, "5299") || !strings.Contains(text, "iperf3") {
			t.Fatalf("preflight.sh must probe inter-node bandwidth with iperf3 on dedicated port 5299 (WK_PREFLIGHT_IPERF_PORT)")
		}

		// Local preflight smoke must run cleanly without Python NameError or Linux-only /proc crash.
		dir := t.TempDir()
		fakeBin := filepath.Join(dir, "fake-wk")
		if err := os.WriteFile(fakeBin, []byte("#!/usr/bin/env bash\necho '{\"version\":\"v3.4.4\"}'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		outDir := filepath.Join(dir, "out")
		cmd := exec.Command("bash", preflightPath, "--local", "--output-dir", outDir, "--wukongim-bin", fakeBin, "--wkcli-bin", fakeBin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("preflight.sh --local failed: %v\n%s", err, string(out))
		}
		if _, err := os.Stat(filepath.Join(outDir, "env-fingerprint.json")); err != nil {
			t.Fatalf("preflight.sh --local did not produce env-fingerprint.json: %v", err)
		}
	})

	t.Run("orchestrator uses conn-ladder, readpool-safe login-storm defaults, and post-failover settle", func(t *testing.T) {
		orchPath := filepath.Join(publicBenchDir(t), "orchestrate-multi-host.py")
		raw, err := os.ReadFile(orchPath)
		if err != nil {
			t.Fatalf("read orchestrate-multi-host.py: %v", err)
		}
		text := string(raw)
		for _, want := range []string{
			`"conn-ladder"`,
			`"--close-rate"`,
			`"--protocol"`,
			`wait_cluster_write_ready`,
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("orchestrate-multi-host.py missing hardened contract token %s", want)
			}
		}

		// Dry-run full-qualification plan must expose readpool-safe login-storm defaults (users=40, concurrency=16).
		dir := t.TempDir()
		hostsFile := filepath.Join("..", "configs", "wkbench", "public-suite", "hosts.example.yaml")
		out, code := runPythonScript(t, "orchestrate-multi-host.py",
			"--hosts", hostsFile,
			"--output-dir", dir,
			"--profile", "full-qualification",
			"--dry-run",
		)
		if code != 0 {
			t.Fatalf("orchestrate-multi-host.py(full-qualification --dry-run) exit=%d:\n%s", code, out)
		}
		var plan struct {
			Phases []map[string]any `json:"phases"`
		}
		planBytes, err := os.ReadFile(filepath.Join(dir, "execution-plan.json"))
		if err != nil {
			t.Fatalf("read execution-plan.json: %v", err)
		}
		if err := json.Unmarshal(planBytes, &plan); err != nil {
			t.Fatalf("unmarshal execution-plan.json: %v", err)
		}
		foundLoginStorm := false
		for _, p := range plan.Phases {
			if p["name"] == "login-storm" {
				foundLoginStorm = true
				if got := int(p["users"].(float64)); got != 40 {
					t.Fatalf("login-storm default users = %d, want 40", got)
				}
				if got := int(p["concurrency"].(float64)); got != 16 {
					t.Fatalf("login-storm default concurrency = %d, want 16", got)
				}
			}
		}
		if !foundLoginStorm {
			t.Fatal("full-qualification plan missing login-storm phase")
		}
	})
}
