package scripts_test

import (
	"encoding/json"
	"os"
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
}
