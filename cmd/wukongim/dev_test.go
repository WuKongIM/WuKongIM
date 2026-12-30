package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/app"
)

type failingWriter struct {
	err error
}

func (w failingWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func assertCleanPreStartDirs(t *testing.T, cfg app.Config) {
	t.Helper()
	entries, readErr := os.ReadDir(cfg.DataDir)
	if readErr == nil && len(entries) > 0 {
		t.Fatalf("cfg.DataDir %q must be empty or absent before Start so dataformat.Check succeeds, found %d entries", cfg.DataDir, len(entries))
	}
	cleanData := filepath.Clean(cfg.DataDir) + string(os.PathSeparator)
	cleanLog := filepath.Clean(cfg.Log.Dir) + string(os.PathSeparator)
	if strings.HasPrefix(cleanLog, cleanData) {
		t.Fatalf("cfg.Log.Dir %q must not live inside cfg.DataDir %q", cfg.Log.Dir, cfg.DataDir)
	}
}

func TestDevCommandStartsLoopbackSingleNodeClusterIgnoresCwdTOMLAndCleansEphemeralDir(t *testing.T) {
	unsetLoadConfigEnv(t)
	cwd := t.TempDir()
	// Seed an intentionally invalid ./wukongim.toml in cwd to prove `wukongim dev`
	// isolates its single-node cluster sandbox configuration from working-directory files.
	if err := os.WriteFile(filepath.Join(cwd, "wukongim.toml"), []byte("broken = [toml\n"), 0o600); err != nil {
		t.Fatalf("WriteFile(broken toml): %v", err)
	}
	chdir(t, cwd)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var capturedCfg app.Config
	fake := &fakeRuntimeApp{
		onStart: func() { cancel() },
	}
	var stdout bytes.Buffer
	err := execute(ctx, []string{
		"dev",
		"--output", "json",
		"--api-port", "15001",
		"--tcp-port", "15100",
		"--ws-port", "15200",
		"--cluster-port", "17001",
	}, commandIO{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &bytes.Buffer{},
	}, func(cfg app.Config) (runtimeApp, error) {
		capturedCfg = cfg
		assertCleanPreStartDirs(t, cfg)
		return fake, nil
	})
	if err != nil {
		t.Fatalf("execute(dev) error = %v", err)
	}

	normalized, normErr := app.NormalizeConfig(capturedCfg)
	if normErr != nil {
		t.Fatalf("NormalizeConfig(dev cfg) error = %v", normErr)
	}
	if normalized.NodeID != 1 || normalized.Cluster.Slots.HashSlotCount != 256 {
		t.Fatalf("dev single-node cluster identity = node %d slots %d, want node 1 slots 256",
			normalized.NodeID, normalized.Cluster.Slots.HashSlotCount)
	}
	if !normalized.Gateway.TokenAuthOn {
		t.Fatal("Gateway.TokenAuthOn = false, want true")
	}
	if normalized.Plugin.Enable {
		t.Fatal("Plugin.Enable = true, want false in dev sandbox")
	}
	if normalized.API.ListenAddr != "127.0.0.1:15001" {
		t.Fatalf("API.ListenAddr = %q, want 127.0.0.1:15001", normalized.API.ListenAddr)
	}
	if len(normalized.Gateway.Listeners) != 2 {
		t.Fatalf("len(Gateway.Listeners) = %d, want 2", len(normalized.Gateway.Listeners))
	}
	if normalized.Gateway.Listeners[0].Address != "127.0.0.1:15100" || normalized.Gateway.Listeners[0].Network != "tcp" || normalized.Gateway.Listeners[0].Transport != "gnet" {
		t.Fatalf("unexpected TCP gateway listener: %+v", normalized.Gateway.Listeners[0])
	}
	if normalized.Gateway.Listeners[1].Address != "127.0.0.1:15200" || normalized.Gateway.Listeners[1].Network != "websocket" || normalized.Gateway.Listeners[1].Protocol != "wsmux" {
		t.Fatalf("unexpected WS gateway listener: %+v", normalized.Gateway.Listeners[1])
	}

	var banner devReadinessBanner
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &banner); err != nil {
		t.Fatalf("Unmarshal(dev JSON stdout) error = %v: %q", err, stdout.String())
	}
	if banner.Status != "ready" || banner.Topology != "single-node cluster" || banner.HashSlotCount != 256 || banner.NodeID != 1 || !banner.Ephemeral {
		t.Fatalf("unexpected dev readiness banner: %+v", banner)
	}
	if banner.APIURL != "http://127.0.0.1:15001" || banner.ReadyzURL != "http://127.0.0.1:15001/readyz" ||
		banner.WSURL != "ws://127.0.0.1:15200" || banner.TCPAddr != "127.0.0.1:15100" {
		t.Fatalf("unexpected dev endpoints: %+v", banner)
	}
	if banner.DataDir == "" {
		t.Fatal("banner.DataDir is empty")
	}
	if _, statErr := os.Stat(banner.DataDir); !os.IsNotExist(statErr) {
		t.Fatalf("ephemeral data_dir %q still exists after clean Stop: %v", banner.DataDir, statErr)
	}
	if _, statCfgErr := os.Stat(capturedCfg.ConfigPath); !os.IsNotExist(statCfgErr) {
		t.Fatalf("ephemeral config %q still exists after clean Stop: %v", capturedCfg.ConfigPath, statCfgErr)
	}
}

func TestDevCommandPreservesExplicitDataDirAndMapsWildcardHostURLsToLoopback(t *testing.T) {
	unsetLoadConfigEnv(t)
	explicitDir := filepath.Join(t.TempDir(), "custom-dev-data")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var capturedCfg app.Config
	fake := &fakeRuntimeApp{onStart: func() { cancel() }}
	var stdout bytes.Buffer
	err := execute(ctx, []string{
		"dev",
		"--host", "0.0.0.0",
		"--data-dir", explicitDir,
		"--output", "text",
	}, commandIO{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &bytes.Buffer{},
	}, func(cfg app.Config) (runtimeApp, error) {
		capturedCfg = cfg
		assertCleanPreStartDirs(t, cfg)
		return fake, nil
	})
	if err != nil {
		t.Fatalf("execute(dev --data-dir) error = %v", err)
	}
	if capturedCfg.API.ListenAddr != "0.0.0.0:5001" {
		t.Fatalf("API.ListenAddr = %q, want 0.0.0.0:5001", capturedCfg.API.ListenAddr)
	}
	out := stdout.String()
	for _, want := range []string{
		"single-node cluster",
		"http://127.0.0.1:5001/readyz",
		"ws://127.0.0.1:5200",
		"127.0.0.1:5100",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("text output %q missing %q", out, want)
		}
	}
	if _, statErr := os.Stat(explicitDir); statErr != nil {
		t.Fatalf("explicit --data-dir %q was removed or missing: %v", explicitDir, statErr)
	}
}

func TestDevCommandRejectsInvalidFlagsAndRetainsWorkspaceOnStopFailures(t *testing.T) {
	unsetLoadConfigEnv(t)

	badCases := [][]string{
		{"dev", "--output", "yaml"},
		{"dev", "--host", "[]"},
		{"dev", "--host", "127.0.0.1:5001"},
		{"dev", "--host", "127.0.0.1 extra"},
		{"dev", "--api-port", "0"},
		{"dev", "--ws-port", "70000"},
		{"dev", "--api-port", "5001", "--ws-port", "5001"},
		{"dev", "extra-arg"},
	}
	for _, args := range badCases {
		err := execute(context.Background(), args, commandIO{stdout: &bytes.Buffer{}, stderr: &bytes.Buffer{}}, func(app.Config) (runtimeApp, error) {
			t.Fatalf("unexpected app creation for invalid args %v", args)
			return &fakeRuntimeApp{}, nil
		})
		if commandExitCode(err) != exitUsage {
			t.Fatalf("args %v: exitCode = %d, want %d (err=%v)", args, commandExitCode(err), exitUsage, err)
		}
	}

	// Case A: normal shutdown fails -> retain workspace.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopBoom := errors.New("stop drain timed out")
	var capturedCfg app.Config
	fake := &fakeRuntimeApp{
		onStart: func() { cancel() },
		stopErr: stopBoom,
	}
	err := execute(ctx, []string{"dev", "--output", "json"}, commandIO{
		stdout: &bytes.Buffer{},
		stderr: &bytes.Buffer{},
	}, func(cfg app.Config) (runtimeApp, error) {
		capturedCfg = cfg
		return fake, nil
	})
	if !errors.Is(err, stopBoom) {
		t.Fatalf("execute(dev stop failure) err = %v, want %v", err, stopBoom)
	}
	sandboxRoot := filepath.Dir(capturedCfg.ConfigPath)
	t.Cleanup(func() { _ = os.RemoveAll(sandboxRoot) })
	if _, statErr := os.Stat(capturedCfg.ConfigPath); statErr != nil {
		t.Fatalf("ephemeral sandbox config %q was deleted despite Stop failure: %v", capturedCfg.ConfigPath, statErr)
	}

	// Case B: banner stdout write fails AND Stop fails -> retain workspace.
	writeBoom := errors.New("broken pipe")
	var bannerFailCfg app.Config
	fakeBannerStopFail := &fakeRuntimeApp{stopErr: stopBoom}
	errBanner := execute(context.Background(), []string{"dev", "--output", "json"}, commandIO{
		stdout: failingWriter{err: writeBoom},
		stderr: &bytes.Buffer{},
	}, func(cfg app.Config) (runtimeApp, error) {
		bannerFailCfg = cfg
		return fakeBannerStopFail, nil
	})
	if !errors.Is(errBanner, writeBoom) || !errors.Is(errBanner, stopBoom) {
		t.Fatalf("execute(dev banner+stop failure) err = %v, want both %v and %v", errBanner, writeBoom, stopBoom)
	}
	bannerSandboxRoot := filepath.Dir(bannerFailCfg.ConfigPath)
	t.Cleanup(func() { _ = os.RemoveAll(bannerSandboxRoot) })
	if _, statErr := os.Stat(bannerFailCfg.ConfigPath); statErr != nil {
		t.Fatalf("ephemeral sandbox config %q was deleted despite Stop failure after banner error: %v", bannerFailCfg.ConfigPath, statErr)
	}
}

func TestDevCommandIsolatesAllAmbientWKEnvAndHandlesIPv6Hosts(t *testing.T) {
	unsetLoadConfigEnv(t)
	t.Setenv("WK_API_URL", "http://127.0.0.1:5001")
	t.Setenv("WK_AGENT_TOKEN", "downstream-app-token")
	t.Setenv("WK_NODE_ID", "9")
	t.Setenv("WK_CLUSTER_SEEDS", "127.0.0.1:19999")
	t.Setenv("WK_CLUSTER_ADVERTISE_ADDR", "10.0.0.9:7001")
	t.Setenv("WK_EXTERNAL_WSADDR", "ws://hijacked.example:9999")
	t.Setenv("WK_LOG_LEVEL", "debug")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var capturedCfg app.Config
	var stdout bytes.Buffer
	fake := &fakeRuntimeApp{onStart: func() { cancel() }}
	err := execute(ctx, []string{
		"dev",
		"--host", "::0",
		"--output", "json",
		"--api-port", "15001",
		"--tcp-port", "15100",
		"--ws-port", "15200",
		"--cluster-port", "17001",
	}, commandIO{
		stdin:  strings.NewReader(""),
		stdout: &stdout,
		stderr: &bytes.Buffer{},
	}, func(cfg app.Config) (runtimeApp, error) {
		capturedCfg = cfg
		assertCleanPreStartDirs(t, cfg)
		return fake, nil
	})
	if err != nil {
		t.Fatalf("execute(dev with ambient WK_* env and IPv6 host) error = %v", err)
	}
	if capturedCfg.NodeID != 1 {
		t.Fatalf("NodeID = %d, want 1", capturedCfg.NodeID)
	}
	if capturedCfg.API.ListenAddr != "[::0]:15001" {
		t.Fatalf("API.ListenAddr = %q, want [::0]:15001", capturedCfg.API.ListenAddr)
	}
	if capturedCfg.Cluster.ListenAddr != "[::1]:17001" {
		t.Fatalf("Cluster.ListenAddr = %q, want [::1]:17001 for IPv6 --host", capturedCfg.Cluster.ListenAddr)
	}
	if capturedCfg.API.ExternalWSAddr != "" {
		t.Fatalf("API.ExternalWSAddr = %q, want empty (isolated from ambient WK_EXTERNAL_WSADDR)", capturedCfg.API.ExternalWSAddr)
	}
	if capturedCfg.Log.Level == "debug" {
		t.Fatalf("Log.Level = %q, want isolated sandbox default rather than ambient WK_LOG_LEVEL", capturedCfg.Log.Level)
	}

	var banner devReadinessBanner
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &banner); err != nil {
		t.Fatalf("Unmarshal(IPv6 dev JSON) error = %v: %q", err, stdout.String())
	}
	if banner.APIURL != "http://[::1]:15001" || banner.ReadyzURL != "http://[::1]:15001/readyz" ||
		banner.WSURL != "ws://[::1]:15200" || banner.TCPAddr != "[::1]:15100" {
		t.Fatalf("unexpected IPv6 banner endpoints: %+v", banner)
	}
}
