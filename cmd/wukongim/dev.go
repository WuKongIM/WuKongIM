package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/WuKongIM/WuKongIM/internal/app"
	productconfig "github.com/WuKongIM/WuKongIM/internal/config"
)

const devDefaultHashSlotCount = 256

// devReadinessBanner describes the ready endpoints of a `wukongim dev`
// 256-hash-slot single-node cluster sandbox.
type devReadinessBanner struct {
	// Status is "ready" once all cluster slots and public listeners are serving.
	Status string `json:"status"`
	// Topology is always "single-node cluster" to reflect real Raft cluster execution.
	Topology string `json:"topology"`
	// HashSlotCount reports the logical hash-slot ring size (always 256).
	HashSlotCount int `json:"hash_slot_count"`
	// NodeID reports the single-node cluster voter ID (always 1).
	NodeID uint64 `json:"node_id"`
	// DataDir is the absolute Pebble and Raft data directory for this run.
	DataDir string `json:"data_dir"`
	// Ephemeral is true when DataDir is owned by the sandbox and deleted on clean exit.
	Ephemeral bool `json:"ephemeral"`
	// APIURL is the connectable HTTP base URL for trusted-backend calls.
	APIURL string `json:"api_url"`
	// ReadyzURL is the connectable readiness probe URL (`GET /readyz`).
	ReadyzURL string `json:"readyz_url"`
	// WSURL is the connectable WebSocket WKProto/JSON-RPC Gateway URL.
	WSURL string `json:"ws_url"`
	// TCPAddr is the connectable `host:port` for the WKProto TCP Gateway.
	TCPAddr string `json:"tcp_addr"`
}

// devPorts bundles the four distinct TCP listener ports owned by one `wukongim dev` sandbox.
type devPorts struct {
	api     int
	tcp     int
	ws      int
	cluster int
}

// devWorkspace holds the isolated filesystem layout for one `wukongim dev` process.
type devWorkspace struct {
	// dataDir is passed as `node.data_dir` and remains empty before first startup.
	dataDir string
	// logDir lives outside dataDir so `dataformat.Check` sees an empty root on first boot.
	logDir string
	// configPath points to the generated sandbox `wukongim.dev.toml` outside dataDir.
	configPath string
	// cleanupDir is removed on clean shutdown (either the ephemeral root or runtime temp dir).
	cleanupDir string
	// ephemeral indicates whether dataDir itself is temporary and deleted on clean exit.
	ephemeral bool
}

// runDevCommand starts an isolated 256-hash-slot single-node cluster sandbox,
// emits a text or JSON readiness banner, blocks until ctx is cancelled, and
// removes ephemeral state only after a clean `application.Stop`.
func runDevCommand(ctx context.Context, args []string, streams commandIO, newApp appFactory) error {
	fs := flag.NewFlagSet("wukongim dev", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	hostFlag := fs.String("host", "127.0.0.1", "bind host for API and client Gateway listeners")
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

	bindHost, err := normalizeDevHost(*hostFlag)
	if err != nil {
		return newCommandError(exitUsage, err)
	}
	outputMode := strings.ToLower(strings.TrimSpace(*output))
	if outputMode != "text" && outputMode != "json" {
		return newCommandError(exitUsage, fmt.Errorf("dev: --output must be text or json"))
	}
	ports := devPorts{
		api:     *apiPort,
		tcp:     *tcpPort,
		ws:      *wsPort,
		cluster: *clusterPort,
	}
	if err := validateDevPorts(ports); err != nil {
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

	devTOML := renderDevClusterTOML(bindHost, ws, ports)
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
	apiAddr := net.JoinHostPort(connectHost, strconv.Itoa(ports.api))
	wsAddr := net.JoinHostPort(connectHost, strconv.Itoa(ports.ws))
	tcpAddr := net.JoinHostPort(connectHost, strconv.Itoa(ports.tcp))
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
		stopErr := application.Stop(stopCtx)
		cancel()
		if stopErr != nil {
			return errors.Join(err, stopErr)
		}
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

func normalizeDevHost(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.IndexFunc(trimmed, unicode.IsSpace) >= 0 {
		return "", fmt.Errorf("dev: --host must be a valid host or IP literal")
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		inner := trimmed[1 : len(trimmed)-1]
		ip := net.ParseIP(inner)
		if ip == nil || ip.To4() != nil {
			return "", fmt.Errorf("dev: bracketed --host %q must be a valid IPv6 literal", raw)
		}
		return inner, nil
	}
	if strings.ContainsAny(trimmed, "[]") {
		return "", fmt.Errorf("dev: --host must be a valid host or IP literal")
	}
	if net.ParseIP(trimmed) == nil && strings.Contains(trimmed, ":") {
		return "", fmt.Errorf("dev: --host %q must not include a port (use --api-port / --tcp-port / --ws-port)", raw)
	}
	return trimmed, nil
}

func validateDevPorts(ports devPorts) error {
	named := []struct {
		flag string
		port int
	}{
		{flag: "--api-port", port: ports.api},
		{flag: "--tcp-port", port: ports.tcp},
		{flag: "--ws-port", port: ports.ws},
		{flag: "--cluster-port", port: ports.cluster},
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

// prepareDevWorkspace allocates an isolated directory layout where `wukongim.dev.toml`
// and `logs` never pollute `dataDir` before `dataformat.Check` inspects it.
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

// loadDevConfig loads the generated single-node cluster TOML with an empty
// environment slice so ambient `WK_*` variables never hijack sandbox topology,
// route discovery, or startup validation.
func loadDevConfig(devConfigPath string) (app.Config, error) {
	return productconfig.Load(productconfig.Options{
		Args:    []string{"-config", devConfigPath},
		Environ: []string{},
	})
}

func isIPv6Literal(host string) bool {
	ip := net.ParseIP(host)
	return ip != nil && ip.To4() == nil
}

func connectableDevHost(bindHost string) string {
	if ip := net.ParseIP(bindHost); ip != nil && ip.IsUnspecified() {
		if ip.To4() == nil {
			return "::1"
		}
		return "127.0.0.1"
	}
	return bindHost
}

func clusterLoopbackHost(bindHost string) string {
	if isIPv6Literal(bindHost) {
		return "::1"
	}
	return "127.0.0.1"
}

func renderDevClusterTOML(bindHost string, ws devWorkspace, ports devPorts) string {
	apiListen := net.JoinHostPort(bindHost, strconv.Itoa(ports.api))
	tcpListen := net.JoinHostPort(bindHost, strconv.Itoa(ports.tcp))
	wsListen := net.JoinHostPort(bindHost, strconv.Itoa(ports.ws))
	clusterListen := net.JoinHostPort(clusterLoopbackHost(bindHost), strconv.Itoa(ports.cluster))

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
		strconv.Quote(ws.dataDir),
		strconv.Quote(ws.logDir),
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
