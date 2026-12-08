package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Failure inventory:
//  1. Any benchmark, shakeout, or smoke script that invokes awk or printf '%.3f'
//     without setting `export LC_ALL=C` silently corrupts dot-decimal floats
//     (e.g., parsing 0.008 as 0 and emitting 5,000000) under comma-decimal
//     locales such as de_DE.UTF-8 or fr_FR.UTF-8.
//  2. Process substitution `--header @<(...)` in shakeout curl calls leaves a
//     Bash 5 parser-time TERM trap hazard (fixed elsewhere by piping `--header @-`).
func TestBenchAndShakeoutScriptsEnforceCLocale(t *testing.T) {
	root := repoRoot(t)
	scripts := []string{
		"scripts/bench-wukongim-delivery.sh",
		"scripts/bench-wukongim-single-node-1000ch.sh",
		"scripts/bench-wukongim-single-node-real-qps.sh",
		"scripts/bench-wukongim-three-nodes-1000ch.sh",
		"scripts/bench-wukongim-three-nodes-10kch.sh",
		"scripts/bench-wukongim-three-nodes-message-event.sh",
		"scripts/bench-wukongim-three-nodes-presence.sh",
		"scripts/bench-wukongim-three-nodes-real-qps.sh",
		"scripts/run-wukongim-three-node-chat-lifecycle-shakeout.sh",
		"scripts/run-wukongim-three-node-chat-lifecycle-local-baseline.sh",
		"scripts/run-500qps-seam.sh",
		"scripts/smoke-wkcli-sim-wukongim-three-nodes.sh",
	}

	for _, rel := range scripts {
		t.Run(filepath.Base(rel), func(t *testing.T) {
			content := readFile(t, filepath.Join(root, filepath.FromSlash(rel)))
			lines := strings.Split(content, "\n")
			limit := len(lines)
			if limit > 15 {
				limit = 15
			}
			header := strings.Join(lines[:limit], "\n")
			if !strings.Contains(header, "export LC_ALL=C") {
				t.Fatalf("%s must declare `export LC_ALL=C` near the top of the script so awk and printf never depend on caller locale:\n%s", rel, header)
			}
		})
	}

	shakeout := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	if strings.Contains(shakeout, "@<(") {
		t.Fatal("shakeout script must pipe authorization headers into curl `--header @-` instead of using `@<(...)` process substitution")
	}
}

func TestCommaDecimalLocaleDoesNotCorruptScriptAwkOrPrintf(t *testing.T) {
	commaLocale := findCommaDecimalLocale(t)
	if commaLocale == "" {
		t.Skip("no comma-decimal locale (de_DE.UTF-8 / fr_FR.UTF-8 / es_ES.UTF-8) installed on host")
	}

	root := repoRoot(t)
	dir := t.TempDir()
	hostMetrics := filepath.Join(dir, "host-io.prom")
	if err := os.WriteFile(hostMetrics, []byte(
		`wkbench_host_block_io_schema_info{physical_device="disk0",version="v1"} 1`+"\n"+
			`wkbench_host_block_io_available{field="iops",physical_device="disk0"} 1`+"\n"+
			`wkbench_host_block_io_available{field="bytes_per_second",physical_device="disk0"} 1`+"\n"+
			`wkbench_host_block_io_available{field="utilization",physical_device="disk0"} 0`+"\n"+
			`wkbench_host_block_io_available{field="service_time",physical_device="disk0"} 0`+"\n"+
			`wkbench_host_block_io_available{field="read_write_split",physical_device="disk0"} 0`+"\n"+
			`wkbench_host_block_io_iops{operation="total",physical_device="disk0"} 208`+"\n"+
			`wkbench_host_block_io_bytes_per_second{operation="total",physical_device="disk0"} 1593835.52`+"\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	// Verify a script's preamble (lines 1-4 including `export LC_ALL=C`)
	// overrides an inherited comma-decimal LC_ALL for both bash printf and awk.
	shakeout := readFile(t, filepath.Join(root, "scripts", "run-wukongim-three-node-chat-lifecycle-shakeout.sh"))
	preamble := strings.Join(strings.Split(shakeout, "\n")[:4], "\n")
	harness := preamble + "\n" +
		`printf '%.3f\n' 12.5` + "\n" +
		`awk -v tag=rate-100 -v host=service-host -f "$1" "$2"` + "\n"

	cmd := exec.Command("bash", "-c", harness, "--", filepath.Join(root, "scripts", "host-io-summary.awk"), hostMetrics)
	cmd.Env = envWithLocale(os.Environ(), commaLocale)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("locale harness failed under %s: %v\n%s", commaLocale, err, output)
	}
	want := "12.500\nrate-100\tservice-host\tcomplete\tdisk0\t1\t208.000000\t1\t1593835.520000\t0\tunavailable\t0\tunavailable\t0\n"
	if string(output) != want {
		t.Fatalf("output under %s = %q, want %q", commaLocale, string(output), want)
	}
}

func findCommaDecimalLocale(t *testing.T) string {
	t.Helper()
	output, err := exec.Command("locale", "-a").Output()
	if err != nil {
		return ""
	}
	available := make(map[string]bool)
	for _, line := range strings.Split(string(output), "\n") {
		available[strings.TrimSpace(line)] = true
	}
	for _, candidate := range []string{"de_DE.UTF-8", "fr_FR.UTF-8", "es_ES.UTF-8", "de_DE.utf8", "fr_FR.utf8"} {
		if available[candidate] {
			return candidate
		}
	}
	return ""
}

func envWithLocale(base []string, loc string) []string {
	filtered := make([]string, 0, len(base)+1)
	for _, entry := range base {
		if strings.HasPrefix(entry, "LC_ALL=") || strings.HasPrefix(entry, "LC_NUMERIC=") || strings.HasPrefix(entry, "LANG=") {
			continue
		}
		filtered = append(filtered, entry)
	}
	return append(filtered, "LC_ALL="+loc)
}

func execCommandCLocale(name string, arg ...string) *exec.Cmd {
	cmd := exec.Command(name, arg...)
	cmd.Env = envWithLocale(os.Environ(), "C")
	return cmd
}
