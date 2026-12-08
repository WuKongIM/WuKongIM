package docker_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/internal/app"
	productconfig "github.com/WuKongIM/WuKongIM/internal/config"
	"gopkg.in/yaml.v3"
)

func TestDockerComposeNodeConfigsLoadWithCurrentConfigSurface(t *testing.T) {
	for _, node := range []string{"node1.toml", "node2.toml", "node3.toml"} {
		t.Run(node, func(t *testing.T) {
			_ = loadDockerNodeConfig(t, node)
		})
	}
}

func TestComposeNodeConfigsUseHotPathTuning(t *testing.T) {
	for _, node := range []string{"node1.toml", "node2.toml", "node3.toml"} {
		t.Run(node, func(t *testing.T) {
			cfg := loadDockerNodeConfig(t, node)
			if cfg.Cluster.Slots.HashSlotCount != 256 {
				t.Fatalf("%s HashSlotCount = %d, want 256", node, cfg.Cluster.Slots.HashSlotCount)
			}
			if cfg.Cluster.Channel.AppendBatchMaxRecords != 128 {
				t.Fatalf("%s AppendBatchMaxRecords = %d, want 128", node, cfg.Cluster.Channel.AppendBatchMaxRecords)
			}
			if cfg.Cluster.Channel.AppendBatchMaxWait != 250*time.Microsecond {
				t.Fatalf("%s AppendBatchMaxWait = %s, want 250us", node, cfg.Cluster.Channel.AppendBatchMaxWait)
			}
			if cfg.Cluster.Storage.CommitFlushWindow != time.Millisecond {
				t.Fatalf("%s CommitFlushWindow = %s, want 1ms", node, cfg.Cluster.Storage.CommitFlushWindow)
			}
			if cfg.Cluster.Storage.CommitMaxBytes != 131072 {
				t.Fatalf("%s CommitMaxBytes = %d, want 131072", node, cfg.Cluster.Storage.CommitMaxBytes)
			}
			if cfg.Cluster.Storage.CommitShards != 1 {
				t.Fatalf("%s CommitShards = %d, want 1", node, cfg.Cluster.Storage.CommitShards)
			}
			if cfg.Gateway.Runtime.AsyncSendWorkers != 1000 {
				t.Fatalf("%s AsyncSendWorkers = %d, want 1000", node, cfg.Gateway.Runtime.AsyncSendWorkers)
			}
			if cfg.Gateway.Transport.Gnet.NumEventLoop != 4 || !cfg.Gateway.Transport.Gnet.Multicore {
				t.Fatalf("%s gnet = %#v, want multicore with 4 event loops", node, cfg.Gateway.Transport.Gnet)
			}
			if !cfg.Observability.MetricsEnabled || !cfg.Observability.DebugAPIEnabled || !cfg.Observability.Diagnostics.Enabled {
				t.Fatalf("%s observability = %#v", node, cfg.Observability)
			}
		})
	}
}

func TestComposeNodesUseEphemeralPluginSocketRuntime(t *testing.T) {
	const pluginSocketPath = "/run/wukongim/plugin.sock"

	for _, node := range []string{"node1.toml", "node2.toml", "node3.toml"} {
		t.Run(node, func(t *testing.T) {
			cfg := loadDockerNodeConfig(t, node)
			if cfg.Plugin.SocketPath != pluginSocketPath {
				t.Fatalf("%s Plugin.SocketPath = %q, want %q", node, cfg.Plugin.SocketPath, pluginSocketPath)
			}
			if pathIsWithin(cfg.DataDir, cfg.Plugin.SocketPath) {
				t.Fatalf("%s Plugin.SocketPath = %q, must not be inside DataDir %q", node, cfg.Plugin.SocketPath, cfg.DataDir)
			}
		})
	}

	composePath := filepath.Join(dockerRepoRoot(t), "docker-compose.yml")
	data, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatalf("read %s: %v", composePath, err)
	}
	var compose struct {
		Services map[string]struct {
			Tmpfs []string `yaml:"tmpfs"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &compose); err != nil {
		t.Fatalf("decode %s: %v", composePath, err)
	}
	for _, service := range []string{"wk-node1", "wk-node2", "wk-node3"} {
		t.Run(service, func(t *testing.T) {
			for _, mount := range compose.Services[service].Tmpfs {
				if mount == "/run/wukongim" {
					return
				}
			}
			t.Fatalf("%s tmpfs = %v, want /run/wukongim", service, compose.Services[service].Tmpfs)
		})
	}
}

func TestComposeNodeDataMountsCanTargetIndependentBackingStores(t *testing.T) {
	composePath := filepath.Join(dockerRepoRoot(t), "docker-compose.yml")
	data, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatalf("read %s: %v", composePath, err)
	}
	compose := string(data)
	for node := 1; node <= 3; node++ {
		want := "${WK_NODE" + fmt.Sprint(node) + "_DATA_MOUNT:-./docker/dev-cluster/node" + fmt.Sprint(node) + "}:/var/lib/wukongim"
		if !strings.Contains(compose, want) {
			t.Fatalf("docker-compose.yml missing configurable node%d data mount %q", node, want)
		}
	}
}

func TestComposeDevelopmentBindMountsExplicitlyOverridePublishedImageUser(t *testing.T) {
	composePath := filepath.Join(dockerRepoRoot(t), "docker-compose.yml")
	data, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatalf("read %s: %v", composePath, err)
	}
	var compose struct {
		Services map[string]struct {
			User string `yaml:"user"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &compose); err != nil {
		t.Fatalf("decode %s: %v", composePath, err)
	}
	for _, service := range []string{"wk-node1", "wk-node2", "wk-node3", "wk-sim"} {
		if got := compose.Services[service].User; got != "0:0" {
			t.Fatalf("%s user = %q, want explicit development-only root override", service, got)
		}
	}
}

func TestComposeServesEmbeddedManagerWebWithoutStandaloneContainer(t *testing.T) {
	composePath := filepath.Join(dockerRepoRoot(t), "docker-compose.yml")
	data, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatalf("read %s: %v", composePath, err)
	}
	var compose struct {
		Services map[string]struct {
			Ports []string `yaml:"ports"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(data, &compose); err != nil {
		t.Fatalf("decode %s: %v", composePath, err)
	}
	if _, ok := compose.Services["wk-web"]; ok {
		t.Fatal("docker-compose.yml must not deploy a standalone wk-web service")
	}
	for _, port := range compose.Services["wk-node1"].Ports {
		if port == "18080:5301" {
			return
		}
	}
	t.Fatalf("wk-node1 ports = %v, want 18080:5301 for embedded manager web", compose.Services["wk-node1"].Ports)
}

func pathIsWithin(parent, child string) bool {
	rel, err := filepath.Rel(filepath.Clean(parent), filepath.Clean(child))
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

func loadDockerNodeConfig(t *testing.T, node string) app.Config {
	t.Helper()
	repoRoot := dockerRepoRoot(t)
	cfg, err := productconfig.Load(productconfig.Options{
		Args:    []string{"-config", filepath.Join(repoRoot, "docker", "conf", node)},
		Environ: []string{"PATH=" + os.Getenv("PATH")},
	})
	if err != nil {
		t.Fatalf("load %s: %v", node, err)
	}
	return cfg
}

func dockerRepoRoot(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve test file path")
	}
	return filepath.Dir(filepath.Dir(filename))
}

func TestComposeSimulatorRoutesThroughUnifiedBenchmarkCLI(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(dockerRepoRoot(t), "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var compose struct {
		Services map[string]struct {
			Entrypoint []string `yaml:"entrypoint"`
			Command    []string `yaml:"command"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(body, &compose); err != nil {
		t.Fatal(err)
	}
	sim := compose.Services["wk-sim"]
	invocation := strings.Join(append(sim.Entrypoint, sim.Command...), " ")
	if invocation != "/usr/local/bin/wkcli bench dev-sim --config /etc/wkbench/dev-sim.yaml" {
		t.Fatalf("simulator invocation = %q", invocation)
	}
}

func TestDockerfileProductionStageExcludesInternalToolsAndStripsBinaries(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(dockerRepoRoot(t), "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)

	// Split Dockerfile into FROM stages so we can inspect the final (default) runtime stage.
	var stages []struct {
		header string
		body   string
	}
	var curHeader string
	var curLines []string
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "FROM ") {
			if curHeader != "" {
				stages = append(stages, struct{ header, body string }{curHeader, strings.Join(curLines, "\n")})
			}
			curHeader = strings.TrimSpace(line)
			curLines = nil
			continue
		}
		if curHeader != "" {
			curLines = append(curLines, line)
		}
	}
	if curHeader != "" {
		stages = append(stages, struct{ header, body string }{curHeader, strings.Join(curLines, "\n")})
	}
	if len(stages) < 2 {
		t.Fatalf("expected multi-stage Dockerfile, got %d stage(s)", len(stages))
	}

	// Default build target is the last stage: it must be the lean production runtime image.
	finalStage := stages[len(stages)-1]
	if !strings.HasSuffix(finalStage.header, " AS runtime") {
		t.Fatalf("final Dockerfile stage = %q, want named runtime stage as default target", finalStage.header)
	}
	for _, required := range []string{
		"/usr/local/bin/wukongim",
		"/usr/local/bin/wkcli",
		"/usr/share/licenses/prometheus/",
		"USER 10001:10001",
	} {
		if !strings.Contains(finalStage.body, required) {
			t.Fatalf("final runtime stage missing %q", required)
		}
	}
	for _, forbidden := range []string{"wkanalysis", "wkcloudsim", "19092"} {
		if strings.Contains(finalStage.body, forbidden) {
			t.Fatalf("final production runtime stage must not bundle or expose %q", forbidden)
		}
	}

	// Ensure a dedicated analysis stage exists before the final runtime stage, and wkcloudsim is not built at all.
	foundAnalysis := false
	foundStrippedBuilder := false
	for i, stage := range stages {
		if strings.Contains(stage.body, "wkcloudsim") {
			t.Fatalf("stage %q must not build or ship internal wkcloudsim tool", stage.header)
		}
		if strings.HasSuffix(stage.header, " AS analysis") {
			if i == len(stages)-1 {
				t.Fatal("analysis stage must not be the final default Dockerfile target")
			}
			if !strings.Contains(stage.body, "/usr/local/bin/wkanalysis") {
				t.Fatal("analysis stage must install /usr/local/bin/wkanalysis")
			}
			foundAnalysis = true
		}
		if strings.HasSuffix(stage.header, " AS builder") {
			if !strings.Contains(stage.body, "-trimpath") || !strings.Contains(stage.body, "-s -w -buildid=") {
				t.Fatalf("builder stage must strip debug symbols and trim paths:\n%s", stage.body)
			}
			foundStrippedBuilder = true
		}
	}
	if !foundAnalysis {
		t.Fatal("Dockerfile missing dedicated analysis target stage for docker-compose wk-analysis")
	}
	if !foundStrippedBuilder {
		t.Fatal("Dockerfile missing builder stage with -trimpath and -s -w -buildid=")
	}
}

func TestComposeAnalysisServiceTargetsDedicatedAnalysisStage(t *testing.T) {
	body, err := os.ReadFile(filepath.Join(dockerRepoRoot(t), "docker-compose.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var compose struct {
		Services map[string]struct {
			Image string `yaml:"image"`
			Build struct {
				Target string `yaml:"target"`
			} `yaml:"build"`
		} `yaml:"services"`
	}
	if err := yaml.Unmarshal(body, &compose); err != nil {
		t.Fatal(err)
	}
	node1 := compose.Services["wk-node1"]
	analysis := compose.Services["wk-analysis"]
	if analysis.Build.Target != "analysis" {
		t.Fatalf("wk-analysis build.target = %q, want analysis", analysis.Build.Target)
	}
	if analysis.Image == "" || analysis.Image == node1.Image {
		t.Fatalf("wk-analysis image = %q must be distinct from wk-node1 image %q to avoid local tag collisions", analysis.Image, node1.Image)
	}
}
