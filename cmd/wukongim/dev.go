package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/WuKongIM/WuKongIM/internal/app"
	productconfig "github.com/WuKongIM/WuKongIM/internal/config"
)

const devDefaultHashSlotCount = 256

// devReadinessBanner describes the ready endpoints of a `wukongim dev`
// 256-hash-slot single-node cluster sandbox.
type devReadinessBanner struct {
	Status        string `json:"status"`
	Topology      string `json:"topology"`
	HashSlotCount int    `json:"hash_slot_count"`
	NodeID        uint64 `json:"node_id"`
	DataDir       string `json:"data_dir"`
	Ephemeral     bool   `json:"ephemeral"`
	APIURL        string `json:"api_url"`
	ReadyzURL     string `json:"readyz_url"`
	WSURL         string `json:"ws_url"`
	TCPAddr       string `json:"tcp_addr"`
}

func runDevCommand(ctx context.Context, args []string, streams commandIO, newApp appFactory) error {
	fs := flag.NewFlagSet("wukongim dev", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	host := fs.String("host", "127.0.0.1", "bind host for API and client Gateway listeners")
	apiPort := fs.Int("api-port", 5001, "listen port for the WuKongIM HTTP API (trusted backend only)")
	tcpPort := fs.Int("tcp-port", 5100, "listen port for the WKProto TCP Gateway")
	wsPort := fs.Int("ws-port", 5200, "listen port for the WebSocket WKProto/JSON-RPC Gateway")
	clusterPort := fs.Int("cluster-port", 7001, "loopback listen port for Raft cluster RPC")
	dataDirFlag := fs.String("data-dir", "", "optional persistent data directory (defaults to an ephemeral temp directory)")
	output := fs.String("output", "text", "readiness output format: text or json")
	if err := fs.Parse(args); err != nil {
		return newCommandError(exitUsage, fmt.Errorf("dev: %w", err))
	}
	if fs.NArg() != 0 {
		return newCommandError(exitUsage, fmt.Errorf("dev: unexpected arguments: %s", strings.Join(fs.Args(), " ")))
	}

	bindHost := strings.TrimSpace(*host)
	if bindHost == "" {
		return newCommandError(exitUsage, fmt.Errorf("dev: --host must not be empty"))
	}
	outputMode := strings.ToLower(strings.TrimSpace(*output))
	if outputMode != "text" && outputMode != "json" {
		return newCommandError(exitUsage, fmt.Errorf("dev: --output must be text or json"))
	}
	if err := validateDevPorts(*apiPort, *tcpPort, *wsPort, *clusterPort); err != nil {
		return newCommandError(exitUsage, err)
	}

	ws, err := prepareDevWorkspace(*dataDirFlag)
	if err != nil {
		return newCommandError(exitConfig, err)
	}
	cleanupWorkspace := func() {
		if ws.cleanupDir != "" {
			_ = os.RemoveAll(ws.cleanupDir)
		}
	}

	devTOML := renderDevClusterTOML(bindHost, ws.dataDir, ws.logDir, *apiPort, *tcpPort, *wsPort, *clusterPort)
	if err := os.WriteFile(ws.configPath, []byte(devTOML), 0o600); err != nil {
		cleanupWorkspace()
		return newCommandError(exitConfig, fmt.Errorf("dev: write sandbox config: %w", err))
	}

	cfg, err := loadDevConfig(ws.configPath)
	if err != nil {
		cleanupWorkspace()
		return newCommandError(exitConfig, err)
	}
	application, err := newApp(cfg)
	if err != nil {
		cleanupWorkspace()
		return err
	}
	if err := application.Start(ctx); err != nil {
		cleanupWorkspace()
		return err
	}

	connectHost := connectableDevHost(bindHost)
	apiAddr := net.JoinHostPort(connectHost, strconv.Itoa(*apiPort))
	wsAddr := net.JoinHostPort(connectHost, strconv.Itoa(*wsPort))
	tcpAddr := net.JoinHostPort(connectHost, strconv.Itoa(*tcpPort))
	banner := devReadinessBanner{
		Status:        "ready",
		Topology:      "single-node cluster",
		HashSlotCount: devDefaultHashSlotCount,
		NodeID:        cfg.NodeID,
		DataDir:       cfg.DataDir,
		Ephemeral:     ws.ephemeral,
		APIURL:        "http://" + apiAddr,
		ReadyzURL:     "http://" + apiAddr + "/readyz",
		WSURL:         "ws://" + wsAddr,
		TCPAddr:       tcpAddr,
	}
	if err := writeDevReadinessBanner(streams.stdout, outputMode, banner); err != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), stopTimeout(cfg))
		_ = application.Stop(stopCtx)
		cancel()
		cleanupWorkspace()
		return err
	}

	<-ctx.Done()
	stopCtx, cancel := context.WithTimeout(context.Background(), stopTimeout(cfg))
	defer cancel()
	if stopErr := application.Stop(stopCtx); stopErr != nil {
		// Retain ephemeral workspace when Stop fails so logs and WAL state remain inspectable.
		return stopErr
	}
	cleanupWorkspace()
	return nil
}

func validateDevPorts(apiPort, tcpPort, wsPort, clusterPort int) error {
	named := []struct {
		flag string
		port int
	}{
		{flag: "--api-port", port: apiPort},
		{flag: "--tcp-port", port: tcpPort},
		{flag: "--ws-port", port: wsPort},
		{flag: "--cluster-port", port: clusterPort},
	}
	seen := make(map[int]string, len(named))
	for _, item := range named {
		if item.port < 1 || item.port > 65535 {
			return fmt.Errorf("dev: %s must be between 1 and 65535", item.flag)
		}
		if prev, exists := seen[item.port]; exists {
			return fmt.Errorf("dev: %s and %s cannot share port %d", prev, item.flag, item.port)
		}
		seen[item.port] = item.flag
	}
	return nil
}

type devWorkspace struct {
	dataDir    string
	logDir     string
	configPath string
	cleanupDir string
	ephemeral  bool
}

func prepareDevWorkspace(raw string) (devWorkspace, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		root, err := os.MkdirTemp("", "wukongim-dev-*")
		if err != nil {
			return devWorkspace{}, fmt.Errorf("dev: create ephemeral sandbox directory: %w", err)
		}
		return devWorkspace{
			dataDir:    filepath.Join(root, "data"),
			logDir:     filepath.Join(root, "logs"),
			configPath: filepath.Join(root, "wukongim.dev.toml"),
			cleanupDir: root,
			ephemeral:  true,
		}, nil
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return devWorkspace{}, fmt.Errorf("dev: resolve --data-dir: %w", err)
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return devWorkspace{}, fmt.Errorf("dev: create --data-dir: %w", err)
	}
	runtimeRoot, err := os.MkdirTemp("", "wukongim-dev-runtime-*")
	if err != nil {
		return devWorkspace{}, fmt.Errorf("dev: create sandbox runtime directory: %w", err)
	}
	return devWorkspace{
		dataDir:    abs,
		logDir:     filepath.Join(runtimeRoot, "logs"),
		configPath: filepath.Join(runtimeRoot, "wukongim.dev.toml"),
		cleanupDir: runtimeRoot,
		ephemeral:  false,
	}, nil
}

// devProtectedEnvKeys lists structural config keys owned by `wukongim dev` flags
// and single-node 256-slot sandbox topology so ambient shell variables never
// hijack listener ports, data_dir cleanup, or cluster membership.
var devProtectedEnvKeys = map[string]struct{}{
	"WK_NODE_ID":                    {},
	"WK_NODE_DATA_DIR":              {},
	"WK_LOG_DIR":                    {},
	"WK_CLUSTER_LISTEN_ADDR":        {},
	"WK_CLUSTER_NODES":              {},
	"WK_CLUSTER_SEED":               {},
	"WK_CLUSTER_INITIAL_SLOT_COUNT": {},
	"WK_CLUSTER_HASH_SLOT_COUNT":    {},
	"WK_CLUSTER_SLOT_REPLICA_N":     {},
	"WK_CLUSTER_CHANNEL_REPLICA_N":  {},
	"WK_API_LISTEN_ADDR":            {},
	"WK_GATEWAY_LISTENERS":          {},
}

// loadDevConfig loads the generated sandbox TOML while ignoring downstream
// application `WK_*` variables (such as `WK_API_URL` or `WK_AGENT_TOKEN`) and
// structural overrides, while still honoring valid feature `WK_*` settings
// (such as `WK_LOG_LEVEL` or `WK_WEBHOOK_*`).
func loadDevConfig(devConfigPath string) (app.Config, error) {
	known := make(map[string]struct{}, len(productconfig.SchemaFields()))
	for _, field := range productconfig.SchemaFields() {
		if field.EnvKey != "" {
			known[field.EnvKey] = struct{}{}
		}
	}
	rawEnv := os.Environ()
	filtered := make([]string, 0, len(rawEnv))
	for _, entry := range rawEnv {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(key, "WK_") {
			continue
		}
		if _, protected := devProtectedEnvKeys[key]; protected {
			continue
		}
		if _, valid := known[key]; !valid {
			continue
		}
		filtered = append(filtered, entry)
	}
	return productconfig.Load(productconfig.Options{
		Args:    []string{"-config", devConfigPath},
		Environ: filtered,
	})
}

func connectableDevHost(bindHost string) string {
	switch bindHost {
	case "0.0.0.0", "::", "[::]":
		return "127.0.0.1"
	default:
		return bindHost
	}
}

func renderDevClusterTOML(host, dataDir, logDir string, apiPort, tcpPort, wsPort, clusterPort int) string {
	apiListen := net.JoinHostPort(host, strconv.Itoa(apiPort))
	tcpListen := net.JoinHostPort(host, strconv.Itoa(tcpPort))
	wsListen := net.JoinHostPort(host, strconv.Itoa(wsPort))
	clusterListen := net.JoinHostPort("127.0.0.1", strconv.Itoa(clusterPort))

	return fmt.Sprintf(`[node]
id = 1
data_dir = %s

[log]
dir = %s
console = false

[cluster]
listen_addr = %s
initial_slot_count = 1
hash_slot_count = %d
slot_replica_n = 1
channel_replica_n = 1

[api]
listen_addr = %s

[gateway]
token_auth_on = true

[[gateway.listeners]]
name = "tcp-wkproto"
network = "tcp"
address = %s
transport = "gnet"
protocol = "wkproto"

[[gateway.listeners]]
name = "ws-gateway"
network = "websocket"
address = %s
transport = "gnet"
protocol = "wsmux"

[plugin]
enable = false
`,
		strconv.Quote(dataDir),
		strconv.Quote(logDir),
		strconv.Quote(clusterListen),
		devDefaultHashSlotCount,
		strconv.Quote(apiListen),
		strconv.Quote(tcpListen),
		strconv.Quote(wsListen),
	)
}

func writeDevReadinessBanner(stdout io.Writer, outputMode string, banner devReadinessBanner) error {
	if stdout == nil {
		return nil
	}
	if outputMode == "json" {
		return json.NewEncoder(stdout).Encode(banner)
	}
	_, err := fmt.Fprintf(
		stdout,
		"wukongim dev ready (%s, %d hash slots, node_id=%d)\n  api_url:    %s\n  readyz_url: %s\n  ws_url:     %s\n  tcp_addr:   %s\n  data_dir:   %s (ephemeral=%t)\n",
		banner.Topology,
		banner.HashSlotCount,
		banner.NodeID,
		banner.APIURL,
		banner.ReadyzURL,
		banner.WSURL,
		banner.TCPAddr,
		banner.DataDir,
		banner.Ephemeral,
	)
	return err
}
