package scripts_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestPublishedPublicBenchmarkArchiveAndDocsContract(t *testing.T) {
	root := repoRoot(t)
	pubDir := filepath.Join(root, "docs-site", "public", "benchmarks")
	archives, err := filepath.Glob(filepath.Join(pubDir, "public-bench-*.tar.zst"))
	if err != nil {
		t.Fatalf("glob public benchmark archives: %v", err)
	}
	sort.Strings(archives)
	if len(archives) == 0 {
		t.Fatalf("expected at least one published public-bench-*.tar.zst archive in %s", pubDir)
	}

	tagRe := regexp.MustCompile(`^public-bench-(v\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)\.tar\.zst$`)
	hex64Re := regexp.MustCompile(`^[0-9a-f]{64}$`)
	unredactedSecretRe := regexp.MustCompile(`(?m)^\s*(join_token|jwt_secret|api_token)\s*=\s*"([^"]+)"`)

	reproZH := readFile(t, filepath.Join(root, "docs-site", "content", "docs", "server", "benchmarks", "reproduce.mdx"))
	reproEN := readFile(t, filepath.Join(root, "docs-site", "content", "docs", "server", "benchmarks", "reproduce.en.mdx"))
	indexZH := readFile(t, filepath.Join(root, "docs-site", "content", "docs", "server", "benchmarks", "index.mdx"))
	indexEN := readFile(t, filepath.Join(root, "docs-site", "content", "docs", "server", "benchmarks", "index.en.mdx"))

	type archivedMeta struct {
		tag           string
		binarySHA256  string
		auditSHA256   string
		archiveName   string
	}
	var allArchived []archivedMeta

	for _, archivePath := range archives {
		base := filepath.Base(archivePath)
		matches := tagRe.FindStringSubmatch(base)
		if len(matches) != 2 {
			t.Fatalf("unexpected archive filename %q (expected public-bench-vX.Y.Z.tar.zst)", base)
		}
		tag := matches[1]

		// 1. Verify .sha256 sidecar matches exact archive bytes.
		sidecarPath := archivePath + ".sha256"
		sidecarText := strings.TrimSpace(readFile(t, sidecarPath))
		fields := strings.Fields(sidecarText)
		if len(fields) < 2 {
			t.Fatalf("%s malformed: %q", sidecarPath, sidecarText)
		}
		wantArchiveSHA := strings.ToLower(fields[0])
		if !hex64Re.MatchString(wantArchiveSHA) {
			t.Fatalf("%s has invalid sha256 %q", sidecarPath, wantArchiveSHA)
		}
		if filepath.Base(fields[1]) != base {
			t.Fatalf("%s references %q, want %q", sidecarPath, fields[1], base)
		}
		archiveBytes, err := os.ReadFile(archivePath)
		if err != nil {
			t.Fatalf("read %s: %v", archivePath, err)
		}
		gotSum := sha256.Sum256(archiveBytes)
		gotArchiveSHA := hex.EncodeToString(gotSum[:])
		if gotArchiveSHA != wantArchiveSHA {
			t.Fatalf("%s sha256 = %s, sidecar wants %s", base, gotArchiveSHA, wantArchiveSHA)
		}

		// 2. Decompress .tar.zst in pure Go and inspect core audit artifacts.
		zr, err := zstd.NewReader(bytes.NewReader(archiveBytes))
		if err != nil {
			t.Fatalf("zstd.NewReader(%s): %v", base, err)
		}
		tr := tar.NewReader(zr)

		var envBytes, auditBytes, hwBytes []byte
		redactedConfigs := map[string]string{}
		for {
			hdr, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				zr.Close()
				t.Fatalf("tar.Next(%s): %v", base, err)
			}
			if hdr.Typeflag != tar.TypeReg {
				continue
			}
			clean := filepath.ToSlash(filepath.Clean(hdr.Name))
			switch {
			case strings.HasSuffix(clean, "/env-fingerprint.json") || clean == "env-fingerprint.json":
				envBytes, err = io.ReadAll(tr)
			case strings.HasSuffix(clean, "/audit-check.json") || clean == "audit-check.json":
				auditBytes, err = io.ReadAll(tr)
			case strings.HasSuffix(clean, "/hardware-baseline.json") || clean == "hardware-baseline.json":
				hwBytes, err = io.ReadAll(tr)
			case strings.HasSuffix(clean, ".redacted.toml"):
				var raw []byte
				raw, err = io.ReadAll(tr)
				redactedConfigs[clean] = string(raw)
			}
			if err != nil {
				zr.Close()
				t.Fatalf("read tar entry %s in %s: %v", hdr.Name, base, err)
			}
		}
		zr.Close()

		if len(envBytes) == 0 || len(auditBytes) == 0 || len(hwBytes) == 0 {
			t.Fatalf("%s missing required files (env=%d audit=%d hw=%d)", base, len(envBytes), len(auditBytes), len(hwBytes))
		}
		if len(redactedConfigs) == 0 {
			t.Fatalf("%s missing configs/*.redacted.toml", base)
		}

		// 3. Verify no unredacted secrets in configs/*.redacted.toml.
		for name, body := range redactedConfigs {
			for _, m := range unredactedSecretRe.FindAllStringSubmatch(body, -1) {
				if m[2] != "<redacted>" {
					t.Fatalf("%s:%s leaked unredacted %s", base, name, m[1])
				}
			}
			if strings.Contains(body, "password = ") && !strings.Contains(body, `password = "<redacted>"`) {
				t.Fatalf("%s:%s leaked unredacted password", base, name)
			}
		}

		// 4. Verify audit-check.json passed cleanly.
		var auditDoc struct {
			Schema   string   `json:"schema"`
			Passed   bool     `json:"passed"`
			Verdict  string   `json:"verdict"`
			Failures []string `json:"failures"`
		}
		if err := json.Unmarshal(auditBytes, &auditDoc); err != nil {
			t.Fatalf("%s audit-check.json decode: %v", base, err)
		}
		if auditDoc.Schema != "wukongim/public-benchmark-audit/v1" || !auditDoc.Passed || auditDoc.Verdict != "passed" || len(auditDoc.Failures) != 0 {
			t.Fatalf("%s audit-check.json not clean passed: %+v", base, auditDoc)
		}
		auditSum := sha256.Sum256(auditBytes)
		auditSHA := hex.EncodeToString(auditSum[:])

		// 5. Verify env-fingerprint.json invariants.
		var envDoc struct {
			Schema             string `json:"schema"`
			Profile            string `json:"profile"`
			MeasuredReleaseTag string `json:"measured_release_tag"`
			SlotReplicaN       int    `json:"slot_replica_n"`
			ChannelReplicaN    int    `json:"channel_replica_n"`
			HashSlotCount      int    `json:"hash_slot_count"`
			TokenAuthOn        bool   `json:"token_auth_on"`
			PayloadEntropyMode string `json:"payload_entropy_mode"`
			ServiceNodes       []struct {
				BinarySHA256 string `json:"binary_sha256"`
			} `json:"service_nodes"`
		}
		if err := json.Unmarshal(envBytes, &envDoc); err != nil {
			t.Fatalf("%s env-fingerprint.json decode: %v", base, err)
		}
		if envDoc.Schema != "wukongim/public-benchmark-env/v1" ||
			envDoc.Profile != "full-qualification" ||
			envDoc.MeasuredReleaseTag != tag ||
			envDoc.SlotReplicaN != 3 ||
			envDoc.ChannelReplicaN != 3 ||
			envDoc.HashSlotCount != 256 ||
			!envDoc.TokenAuthOn ||
			envDoc.PayloadEntropyMode != "high_entropy" ||
			len(envDoc.ServiceNodes) < 3 {
			t.Fatalf("%s env-fingerprint.json violates anti-cheat contract: %+v", base, envDoc)
		}
		binSHA := strings.ToLower(envDoc.ServiceNodes[0].BinarySHA256)
		if !hex64Re.MatchString(binSHA) {
			t.Fatalf("%s invalid binary_sha256 %q", base, binSHA)
		}
		for i, n := range envDoc.ServiceNodes {
			if strings.ToLower(n.BinarySHA256) != binSHA {
				t.Fatalf("%s node %d binary_sha256=%q mismatches node 1 %q", base, i+1, n.BinarySHA256, binSHA)
			}
		}

		// 6. Every archived release must stay listed in reproduce.{mdx,en.mdx}.
		for label, doc := range map[string]string{"reproduce.mdx": reproZH, "reproduce.en.mdx": reproEN} {
			for _, needle := range []string{tag, "/benchmarks/" + base, "/benchmarks/" + base + ".sha256", auditSHA} {
				if !strings.Contains(doc, needle) {
					t.Fatalf("%s missing %q for archived bundle %s", label, needle, base)
				}
			}
		}

		allArchived = append(allArchived, archivedMeta{
			tag:          tag,
			binarySHA256: binSHA,
			auditSHA256:  auditSHA,
			archiveName:  base,
		})
	}

	// 7. At least one archived release must match the currently published index.{mdx,en.mdx}.
	matchedCurrent := false
	for _, m := range allArchived {
		if strings.Contains(indexZH, m.tag) &&
			strings.Contains(indexZH, m.binarySHA256) &&
			strings.Contains(indexZH, m.auditSHA256) &&
			strings.Contains(indexEN, m.tag) &&
			strings.Contains(indexEN, m.binarySHA256) &&
			strings.Contains(indexEN, m.auditSHA256) {
			matchedCurrent = true
			break
		}
	}
	if !matchedCurrent {
		t.Fatalf("docs-site/content/docs/server/benchmarks/index.{mdx,en.mdx} does not match any verified published archive in %s", pubDir)
	}
}

func TestPublicBenchAuditReleaseIdentityFlags(t *testing.T) {
	wantBin := strings.Repeat("a", 64)

	t.Run("fails closed on release tag mismatch", func(t *testing.T) {
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)
		out, code := runPythonScript(t, "audit-bundle.py",
			"--bundle-dir", dir,
			"--expected-release-tag", "v3.4.3",
		)
		if code != 3 || !strings.Contains(out, "unexpected_release_tag") {
			t.Fatalf("exit=%d want 3 with unexpected_release_tag; out:\n%s", code, out)
		}
	})

	t.Run("fails closed on binary sha256 mismatch", func(t *testing.T) {
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)
		out, code := runPythonScript(t, "audit-bundle.py",
			"--bundle-dir", dir,
			"--expected-binary-sha256", strings.Repeat("f", 64),
		)
		if code != 3 || !strings.Contains(out, "unexpected_binary_sha256") {
			t.Fatalf("exit=%d want 3 with unexpected_binary_sha256; out:\n%s", code, out)
		}
	})

	t.Run("fails closed on malformed expected binary sha256", func(t *testing.T) {
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)
		out, code := runPythonScript(t, "audit-bundle.py",
			"--bundle-dir", dir,
			"--expected-binary-sha256", "not-a-hex-digest",
		)
		if code != 3 || !strings.Contains(out, "invalid_expected_binary_sha256") {
			t.Fatalf("exit=%d want 3 with invalid_expected_binary_sha256; out:\n%s", code, out)
		}
	})

	t.Run("fails closed on profile mismatch", func(t *testing.T) {
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)
		out, code := runPythonScript(t, "audit-bundle.py",
			"--bundle-dir", dir,
			"--expected-profile", "full-qualification",
		)
		if code != 3 || !strings.Contains(out, "unexpected_profile") {
			t.Fatalf("exit=%d want 3 with unexpected_profile; out:\n%s", code, out)
		}
	})

	t.Run("passes when tag, profile, and binary sha256 match exactly", func(t *testing.T) {
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)
		out, code := runPythonScript(t, "audit-bundle.py",
			"--bundle-dir", dir,
			"--expected-release-tag", "v3.4.2",
			"--expected-profile", "quick-30m",
			"--expected-binary-sha256", strings.ToUpper(wantBin),
		)
		if code != 0 {
			t.Fatalf("exit=%d want 0; out:\n%s", code, out)
		}
		var doc map[string]any
		raw, err := os.ReadFile(filepath.Join(dir, "audit-check.json"))
		if err != nil {
			t.Fatalf("read audit-check.json: %v", err)
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("unmarshal audit-check.json: %v", err)
		}
		checks, ok := doc["identity_checks"].(map[string]any)
		if !ok {
			t.Fatalf("expected identity_checks object in audit-check.json: %s", string(raw))
		}
		if checks["expected_release_tag"] != "v3.4.2" ||
			checks["expected_profile"] != "quick-30m" ||
			checks["expected_binary_sha256"] != wantBin {
			t.Fatalf("unexpected identity_checks: %+v", checks)
		}
	})
}

func makeTarGzFromDir(t *testing.T, srcDir, topName, outPath string) {
	t.Helper()
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatalf("create %s: %v", outPath, err)
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	defer gw.Close()
	tw := tar.NewWriter(gw)
	defer tw.Close()

	err = filepath.Walk(srcDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(filepath.Join(topName, rel))
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	})
	if err != nil {
		t.Fatalf("pack tar.gz %s: %v", outPath, err)
	}
}

func TestPublicBenchCompareBundlesFailureModesAndDiff(t *testing.T) {
	makeAuditedBundle := func(t *testing.T, tag string, qps, p99, diskBytes float64, rtoSec, sku string, fioIOPS int) string {
		t.Helper()
		dir := t.TempDir()
		buildValidPublicBundle(t, dir)

		// Patch env tag & SKU.
		envPath := filepath.Join(dir, "env-fingerprint.json")
		rawEnv, _ := os.ReadFile(envPath)
		var env map[string]any
		_ = json.Unmarshal(rawEnv, &env)
		env["measured_release_tag"] = tag
		for _, n := range env["service_nodes"].([]any) {
			n.(map[string]any)["instance_sku"] = sku
		}
		writeJSONFixture(t, envPath, env)

		// Patch hardware baseline fio IOPS.
		hwPath := filepath.Join(dir, "hardware-baseline.json")
		rawHW, _ := os.ReadFile(hwPath)
		var hw map[string]any
		_ = json.Unmarshal(rawHW, &hw)
		for _, n := range hw["service_nodes"].([]any) {
			n.(map[string]any)["fio_4k_fdatasync_iops"] = fioIOPS
		}
		writeJSONFixture(t, hwPath, hw)

		// Patch step-2500 summary and telemetry.
		stepPath := filepath.Join(dir, "bench-results", "step-2500", "summary.json")
		rawStep, _ := os.ReadFile(stepPath)
		var step map[string]any
		_ = json.Unmarshal(rawStep, &step)
		step["completed_qps"] = qps
		step["sendack_p99_ms"] = p99
		writeJSONFixture(t, stepPath, step)

		telPath := filepath.Join(dir, "os-telemetry", "step-2500.json")
		rawTel, _ := os.ReadFile(telPath)
		var tel map[string]any
		_ = json.Unmarshal(rawTel, &tel)
		for _, n := range tel["service_nodes"].([]any) {
			n.(map[string]any)["disk_written_bytes"] = int64(diskBytes)
		}
		writeJSONFixture(t, telPath, tel)

		// Add failover-rto step.
		writeJSONFixture(t, filepath.Join(dir, "bench-results", "failover-rto", "summary.json"), map[string]any{
			"step_name": "failover-rto",
			"mode":      "failover_rto",
			"rto_sec":   rtoSec,
		})
		writeJSONFixture(t, filepath.Join(dir, "os-telemetry", "failover-rto.json"), map[string]any{
			"step_name": "failover-rto",
			"load_host": map[string]any{"cpu_busy_pct": 12.0},
			"service_nodes": []map[string]any{
				{"id": 1, "cpu_busy_pct": 30.0, "rss_gib": 2.0},
				{"id": 2, "cpu_busy_pct": 30.0, "rss_gib": 2.0},
				{"id": 3, "cpu_busy_pct": 30.0, "rss_gib": 2.0},
			},
		})

		if out, code := runPythonScript(t, "audit-bundle.py", "--bundle-dir", dir); code != 0 {
			t.Fatalf("audit-bundle.py failed on fixture: code=%d out:\n%s", code, out)
		}
		return dir
	}

	t.Run("refuses unverified baseline or candidate", func(t *testing.T) {
		base := makeAuditedBundle(t, "v3.4.2", 2500, 64.0, 2.5e9, "10.0", "ecs.g8i.2xlarge", 1850)
		cand := t.TempDir()
		buildValidPublicBundle(t, cand) // No audit-check.json yet.

		out, code := runPythonScript(t, "compare-bundles.py", "--baseline", base, "--candidate", cand)
		if code != 3 {
			t.Fatalf("missing candidate audit exit=%d, want 3; out:\n%s", code, out)
		}

		writeJSONFixture(t, filepath.Join(base, "audit-check.json"), map[string]any{"passed": false, "verdict": "audit_failed", "failures": []string{"tampered"}})
		_, _ = runPythonScript(t, "audit-bundle.py", "--bundle-dir", cand)
		out2, code2 := runPythonScript(t, "compare-bundles.py", "--baseline", base, "--candidate", cand)
		if code2 != 3 {
			t.Fatalf("failed baseline audit exit=%d, want 3; out:\n%s", code2, out2)
		}
	})

	t.Run("detects QPS, P99, write-amp, and RTO regressions with exit 4", func(t *testing.T) {
		base := makeAuditedBundle(t, "v3.4.2", 2500.0, 64.0, 2.5e9, "10.0", "ecs.g8i.2xlarge", 1850)
		cand := makeAuditedBundle(t, "v3.4.3-rc.1", 2100.0, 105.0, 4.0e9, "25.0", "ecs.g8i.2xlarge", 1850)

		outDir := t.TempDir()
		out, code := runPythonScript(t, "compare-bundles.py",
			"--baseline", base,
			"--candidate", cand,
			"--output-json", filepath.Join(outDir, "comparison.json"),
			"--output-md", filepath.Join(outDir, "comparison.md"),
			"--fail-on-regression",
		)
		if code != 4 {
			t.Fatalf("expected exit 4 on regression, got %d; out:\n%s", code, out)
		}
		var doc struct {
			Schema      string   `json:"schema"`
			Verdict     string   `json:"verdict"`
			Regressions []string `json:"regressions"`
		}
		raw, err := os.ReadFile(filepath.Join(outDir, "comparison.json"))
		if err != nil {
			t.Fatalf("read comparison.json: %v", err)
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("decode comparison.json: %v", err)
		}
		if doc.Schema != "wukongim/public-benchmark-compare/v1" || doc.Verdict != "regression_detected" {
			t.Fatalf("unexpected comparison verdict: %+v", doc)
		}
		joined := strings.Join(doc.Regressions, "\n")
		for _, want := range []string{"step-2500:completed_qps", "step-2500:sendack_p99_ms", "step-2500:physical_write_amp", "failover-rto:rto_sec"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("expected regression %q in:\n%s", want, joined)
			}
		}
	})

	t.Run("ignores sub-5ms latency jitter and flags hardware drift cleanly", func(t *testing.T) {
		base := makeAuditedBundle(t, "v3.4.2", 2500.0, 8.0, 2.5e9, "10.0", "ecs.g8i.2xlarge", 1850)
		cand := makeAuditedBundle(t, "v3.4.3-rc.1", 2500.0, 11.5, 1.5e9, "11.0", "ecs.u2a-c1m4.2xlarge", 900)

		outDir := t.TempDir()
		out, code := runPythonScript(t, "compare-bundles.py",
			"--baseline", base,
			"--candidate", cand,
			"--output-json", filepath.Join(outDir, "comparison.json"),
			"--fail-on-regression",
		)
		if code != 0 {
			t.Fatalf("expected exit 0 on sub-floor jitter + improved write amp, got %d; out:\n%s", code, out)
		}
		var doc struct {
			Verdict            string   `json:"verdict"`
			HardwareComparable bool     `json:"hardware_comparable"`
			HardwareWarnings   []string `json:"hardware_warnings"`
			Regressions        []string `json:"regressions"`
		}
		raw, _ := os.ReadFile(filepath.Join(outDir, "comparison.json"))
		_ = json.Unmarshal(raw, &doc)
		if doc.Verdict != "warn_hardware_drift" || doc.HardwareComparable || len(doc.HardwareWarnings) == 0 || len(doc.Regressions) != 0 {
			t.Fatalf("unexpected hardware drift doc: %+v", doc)
		}
	})

	t.Run("reads tar.gz baseline archive transparently and passes improved candidate", func(t *testing.T) {
		baseDir := makeAuditedBundle(t, "v3.4.2", 2500.0, 64.0, 4.0e9, "12.0", "ecs.g8i.2xlarge", 1850)
		candDir := makeAuditedBundle(t, "v3.4.3", 2500.0, 32.0, 1.5e9, "9.5", "ecs.g8i.2xlarge", 1850)

		archivePath := filepath.Join(t.TempDir(), "baseline-v3.4.2.tar.gz")
		makeTarGzFromDir(t, baseDir, "public-bench-v3.4.2", archivePath)

		outDir := t.TempDir()
		out, code := runPythonScript(t, "compare-bundles.py",
			"--baseline", archivePath,
			"--candidate", candDir,
			"--output-json", filepath.Join(outDir, "comparison.json"),
			"--output-md", filepath.Join(outDir, "comparison.md"),
			"--fail-on-regression",
		)
		if code != 0 {
			t.Fatalf("expected exit 0 on improved candidate, got %d; out:\n%s", code, out)
		}
		md := readFile(t, filepath.Join(outDir, "comparison.md"))
		for _, want := range []string{"v3.4.2", "v3.4.3", "step-2500", "failover-rto", "physical_write_amp"} {
			if !strings.Contains(md, want) {
				t.Fatalf("comparison.md missing %q:\n%s", want, md)
			}
		}
	})

	t.Run("compares real published v3.4.2 tar.zst against itself when zstd is installed", func(t *testing.T) {
		if _, err := exec.LookPath("zstd"); err != nil {
			t.Skip("zstd binary not in PATH")
		}
		archive := filepath.Join(repoRoot(t), "docs-site", "public", "benchmarks", "public-bench-v3.4.2.tar.zst")
		outDir := t.TempDir()
		out, code := runPythonScript(t, "compare-bundles.py",
			"--baseline", archive,
			"--candidate", archive,
			"--output-json", filepath.Join(outDir, "self.json"),
			"--fail-on-regression",
		)
		if code != 0 {
			t.Fatalf("self-compare v3.4.2 archive failed (exit=%d):\n%s", code, out)
		}
		var doc struct {
			Verdict            string `json:"verdict"`
			HardwareComparable bool   `json:"hardware_comparable"`
		}
		raw, _ := os.ReadFile(filepath.Join(outDir, "self.json"))
		_ = json.Unmarshal(raw, &doc)
		if doc.Verdict != "pass" || !doc.HardwareComparable {
			t.Fatalf("unexpected self-compare result: %+v", doc)
		}
	})
}

func TestPublicBenchPublishReleaseIdentityArchiveAndHistory(t *testing.T) {
	tmplDir := filepath.Join("..", "configs", "wkbench", "public-suite", "templates")
	realNavPath := filepath.Join("..", "docs-site", "lib", "navigation.ts")
	realNavRaw, err := os.ReadFile(realNavPath)
	if err != nil {
		t.Fatalf("read navigation.ts: %v", err)
	}

	makeFullReleaseBundle := func(t *testing.T, tag, binSHA string) string {
		t.Helper()
		b := t.TempDir()
		buildValidPublicBundle(t, b)
		envPath := filepath.Join(b, "env-fingerprint.json")
		rawEnv, _ := os.ReadFile(envPath)
		var env map[string]any
		_ = json.Unmarshal(rawEnv, &env)
		env["profile"] = "full-qualification"
		env["measured_release_tag"] = tag
		for _, n := range env["service_nodes"].([]any) {
			n.(map[string]any)["binary_sha256"] = binSHA
		}
		writeJSONFixture(t, envPath, env)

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
			writeJSONFixture(t, filepath.Join(b, "bench-results", spec.name, "summary.json"), map[string]any{
				"step_name": spec.name, "mode": "durable_3r", "offered_qps": spec.qps, "completed_qps": spec.qps,
				"acked_sends": int(spec.qps * 60), "payload_bytes": 1024,
				"sendack_p50_ms": 12.0, "sendack_p95_ms": 28.0, "sendack_p99_ms": 42.0, "sendack_p999_ms": 80.0,
				"cold_sendack_p99_ms": 60.0, "recv_p50_ms": 15.0, "recv_p99_ms": 50.0,
				"first_attempt_timeouts": 0, "unresolved_deadlines": 0, "admission_rejected": 0,
				"sendack_error_rate": 0.0, "recv_verify_error_rate": 0.0, "clean_step": spec.clean, "recovery_seconds": 18.0,
			})
			writeJSONFixture(t, filepath.Join(b, "os-telemetry", spec.name+".json"), map[string]any{
				"step_name": spec.name,
				"load_host": map[string]any{"cpu_busy_pct": 25.0},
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

		if out, code := runPythonScript(t, "audit-bundle.py", "--bundle-dir", b); code != 0 {
			t.Fatalf("audit-bundle.py failed: %d\n%s", code, out)
		}
		return b
	}

	makeFakeDS := func(t *testing.T) string {
		t.Helper()
		ds := t.TempDir()
		_ = os.MkdirAll(filepath.Join(ds, "lib"), 0o755)
		_ = os.MkdirAll(filepath.Join(ds, "content", "docs", "server"), 0o755)
		_ = os.MkdirAll(filepath.Join(ds, "public", "benchmarks"), 0o755)
		_ = os.WriteFile(filepath.Join(ds, "lib", "navigation.ts"), realNavRaw, 0o644)
		return ds
	}

	t.Run("refuses mismatched expected release tag or binary sha256", func(t *testing.T) {
		b := makeFullReleaseBundle(t, "v3.4.3", strings.Repeat("c", 64))
		ds := makeFakeDS(t)

		out, code := runPythonScript(t, "publish-to-docs-site.py",
			"--bundle-dir", b, "--docs-site-dir", ds, "--templates-dir", tmplDir,
			"--expected-release-tag", "v3.4.4",
		)
		if code != 3 || !strings.Contains(out, "expected_release_tag mismatch") {
			t.Fatalf("expected exit 3 with expected_release_tag mismatch, got %d:\n%s", code, out)
		}

		out2, code2 := runPythonScript(t, "publish-to-docs-site.py",
			"--bundle-dir", b, "--docs-site-dir", ds, "--templates-dir", tmplDir,
			"--expected-binary-sha256", strings.Repeat("d", 64),
		)
		if code2 != 3 || !strings.Contains(out2, "expected_binary_sha256 mismatch") {
			t.Fatalf("expected exit 3 with expected_binary_sha256 mismatch, got %d:\n%s", code2, out2)
		}
	})

	t.Run("refuses verify-archive when archive or sidecar is missing or corrupted", func(t *testing.T) {
		b := makeFullReleaseBundle(t, "v3.4.3", strings.Repeat("c", 64))
		ds := makeFakeDS(t)

		out, code := runPythonScript(t, "publish-to-docs-site.py",
			"--bundle-dir", b, "--docs-site-dir", ds, "--templates-dir", tmplDir,
			"--verify-archive",
		)
		if code != 3 || !strings.Contains(out, "missing published archive") {
			t.Fatalf("expected exit 3 on missing archive, got %d:\n%s", code, out)
		}

		// Corrupt checksum sidecar.
		archPath := filepath.Join(ds, "public", "benchmarks", "public-bench-v3.4.3.tar.zst")
		_ = os.WriteFile(archPath, []byte("not-valid-archive"), 0o644)
		_ = os.WriteFile(archPath+".sha256", []byte(strings.Repeat("0", 64)+"  public-bench-v3.4.3.tar.zst\n"), 0o644)
		out2, code2 := runPythonScript(t, "publish-to-docs-site.py",
			"--bundle-dir", b, "--docs-site-dir", ds, "--templates-dir", tmplDir,
			"--verify-archive",
		)
		if code2 != 3 || !strings.Contains(out2, "archive checksum mismatch") {
			t.Fatalf("expected exit 3 on bad archive checksum, got %d:\n%s", code2, out2)
		}

		// Valid tar.zst archive with matching checksum & audit-check.json passes --verify-archive when zstd is installed.
		if _, err := exec.LookPath("zstd"); err == nil {
			var tarBuf bytes.Buffer
			tw := tar.NewWriter(&tarBuf)
			auditRaw, _ := os.ReadFile(filepath.Join(b, "audit-check.json"))
			_ = tw.WriteHeader(&tar.Header{Name: "wukongim-community-bench/audit-check.json", Mode: 0o644, Size: int64(len(auditRaw))})
			_, _ = tw.Write(auditRaw)
			_ = tw.Close()
			var zstBuf bytes.Buffer
			zw, err := zstd.NewWriter(&zstBuf)
			if err != nil {
				t.Fatalf("zstd.NewWriter: %v", err)
			}
			_, _ = zw.Write(tarBuf.Bytes())
			_ = zw.Close()
			_ = os.WriteFile(archPath, zstBuf.Bytes(), 0o644)
			sum := sha256.Sum256(zstBuf.Bytes())
			_ = os.WriteFile(archPath+".sha256", []byte(hex.EncodeToString(sum[:])+"  public-bench-v3.4.3.tar.zst\n"), 0o644)

			out3, code3 := runPythonScript(t, "publish-to-docs-site.py",
				"--bundle-dir", b, "--docs-site-dir", ds, "--templates-dir", tmplDir,
				"--verify-archive", "--check-only",
			)
			if code3 != 0 {
				t.Fatalf("expected exit 0 with valid archive + sidecar, got %d:\n%s", code3, out3)
			}
		}
	})

	t.Run("preserves prior version archive rows and custom release notes idempotently", func(t *testing.T) {
		ds := makeFakeDS(t)
		b342 := makeFullReleaseBundle(t, "v3.4.2", strings.Repeat("a", 64))
		b343 := makeFullReleaseBundle(t, "v3.4.3", strings.Repeat("c", 64))

		// First publish v3.4.2.
		out1, code1 := runPythonScript(t, "publish-to-docs-site.py",
			"--bundle-dir", b342, "--docs-site-dir", ds, "--templates-dir", tmplDir,
			"--expected-release-tag", "v3.4.2",
			"--expected-binary-sha256", strings.Repeat("a", 64),
			"--release-notes-zh", "v3.4.2 首发标准云公证基线",
			"--release-notes-en", "v3.4.2 initial certified cloud baseline",
		)
		if code1 != 0 {
			t.Fatalf("publish v3.4.2 failed (%d):\n%s", code1, out1)
		}

		// Next publish v3.4.3 with --preserve-archive-history.
		out2, code2 := runPythonScript(t, "publish-to-docs-site.py",
			"--bundle-dir", b343, "--docs-site-dir", ds, "--templates-dir", tmplDir,
			"--expected-release-tag", "v3.4.3",
			"--expected-binary-sha256", strings.Repeat("c", 64),
			"--release-notes-zh", "启用 MessageDB ValueSeparation（写放大下降约 63%）与并发 Token 准备",
			"--release-notes-en", "Enabled MessageDB ValueSeparation (~63% lower write amp) and parallel token prep",
			"--preserve-archive-history",
		)
		if code2 != 0 {
			t.Fatalf("publish v3.4.3 failed (%d):\n%s", code2, out2)
		}

		for _, tc := range []struct {
			file    string
			notes343 string
			notes342 string
		}{
			{"reproduce.mdx", "启用 MessageDB ValueSeparation", "v3.4.2 首发标准云公证基线"},
			{"reproduce.en.mdx", "Enabled MessageDB ValueSeparation", "v3.4.2 initial certified cloud baseline"},
		} {
			text := readFile(t, filepath.Join(ds, "content", "docs", "server", "benchmarks", tc.file))
			pos343 := strings.Index(text, "| **`v3.4.3`** |")
			pos342 := strings.Index(text, "| **`v3.4.2`** |")
			if pos343 < 0 || pos342 < 0 || pos343 >= pos342 {
				t.Fatalf("%s must list v3.4.3 before preserved v3.4.2 row (pos343=%d pos342=%d)", tc.file, pos343, pos342)
			}
			if !strings.Contains(text, tc.notes343) || !strings.Contains(text, tc.notes342) {
				t.Fatalf("%s missing expected release notes (%q / %q)", tc.file, tc.notes343, tc.notes342)
			}
		}

		// Re-publishing v3.4.3 must stay idempotent without duplicating v3.4.3.
		out3, code3 := runPythonScript(t, "publish-to-docs-site.py",
			"--bundle-dir", b343, "--docs-site-dir", ds, "--templates-dir", tmplDir,
			"--expected-release-tag", "v3.4.3",
			"--expected-binary-sha256", strings.Repeat("c", 64),
			"--release-notes-zh", "启用 MessageDB ValueSeparation（写放大下降约 63%）与并发 Token 准备",
			"--release-notes-en", "Enabled MessageDB ValueSeparation (~63% lower write amp) and parallel token prep",
			"--preserve-archive-history",
		)
		if code3 != 0 {
			t.Fatalf("re-publish v3.4.3 failed (%d):\n%s", code3, out3)
		}
		zhAgain := readFile(t, filepath.Join(ds, "content", "docs", "server", "benchmarks", "reproduce.mdx"))
		if strings.Count(zhAgain, "| **`v3.4.3`** |") != 1 || strings.Count(zhAgain, "| **`v3.4.2`** |") != 1 {
			t.Fatalf("re-publish duplicated or dropped archive rows in reproduce.mdx")
		}
	})
}

func TestPublicBenchReleaseStandardizationDocsContract(t *testing.T) {
	root := repoRoot(t)
	runbook := readFile(t, filepath.Join(root, "docs", "development", "PUBLIC_BENCHMARK_RELEASE.md"))
	releasing := readFile(t, filepath.Join(root, "docs", "development", "RELEASING.md"))
	wfReadme := readFile(t, filepath.Join(root, ".github", "workflows", "README.md"))
	suiteReadme := readFile(t, filepath.Join(root, "configs", "wkbench", "public-suite", "README.md"))

	for _, want := range []string{
		"quick-30m",
		"full-qualification",
		"local-smoke",
		"audit-bundle.py",
		"--expected-release-tag",
		"--expected-binary-sha256",
		"compare-bundles.py",
		"publish-to-docs-site.py",
		"--verify-archive",
		"--preserve-archive-history",
		"package-community-submission.sh",
		"zero-inventory",
		"explicit",
		"append-only",
	} {
		if !strings.Contains(runbook, want) {
			t.Fatalf("docs/development/PUBLIC_BENCHMARK_RELEASE.md missing %q", want)
		}
	}

	if !strings.Contains(releasing, "PUBLIC_BENCHMARK_RELEASE.md") {
		t.Fatalf("docs/development/RELEASING.md must link to PUBLIC_BENCHMARK_RELEASE.md")
	}
	if !strings.Contains(wfReadme, "PUBLIC_BENCHMARK_RELEASE.md") {
		t.Fatalf(".github/workflows/README.md must link to PUBLIC_BENCHMARK_RELEASE.md")
	}
	if !strings.Contains(suiteReadme, "PUBLIC_BENCHMARK_RELEASE.md") || !strings.Contains(suiteReadme, "compare-bundles.py") {
		t.Fatalf("configs/wkbench/public-suite/README.md must link PUBLIC_BENCHMARK_RELEASE.md and document compare-bundles.py")
	}
}
