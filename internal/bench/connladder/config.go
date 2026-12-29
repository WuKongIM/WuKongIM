package connladder

import (
	"fmt"
	"strings"
	"time"
)

const (
	// ProtocolTCP drives WKProto binary CONNECT/CONNACK and PING/PONG connections.
	ProtocolTCP = "tcp"
	// ProtocolWS drives RFC 6455 WebSocket upgrades with JSON-RPC 2.0 connect/ping frames.
	ProtocolWS = "ws"

	// StatusPassed indicates the connection ladder met its configured error-rate gate.
	StatusPassed = "passed"
	// StatusFailed indicates token registration failed, zero connections succeeded, or error rate exceeded MaxErrorRate.
	StatusFailed = "failed"
)

// Config describes one lightweight black-box connection-ladder benchmark step.
type Config struct {
	// APIAddrs are target HTTP API base addresses used for /bench/v1/users/tokens batch registration.
	APIAddrs []string
	// GatewayAddrs are target WKProto TCP host:port or WebSocket ws:// URLs.
	GatewayAddrs []string
	// BenchToken is an optional Bearer token for /bench/v1/users/tokens.
	BenchToken string
	// Protocol selects "tcp" (WKProto) or "ws" (WebSocket JSON-RPC 2.0).
	Protocol string
	// RunID is embedded in generated batch identifiers and report metadata.
	RunID string
	// Prefix is the generated UID prefix (never persisted in reports).
	Prefix string
	// Count is the target number of concurrent authenticated connections.
	Count int
	// Rate is the target connection establishment rate in connections per second.
	Rate int
	// Hold is how long all established connections stay open before graceful close.
	Hold time.Duration
	// Heartbeat is the periodic keepalive PING interval during Hold; 0 disables heartbeats.
	Heartbeat time.Duration
	// CloseRate paces graceful teardown in connections per second to avoid exhausting kernel orphan limits.
	CloseRate int
	// Concurrency bounds parallel dial workers during the ramp phase.
	Concurrency int
	// MaxErrorRate is the maximum allowed connect failure ratio in [0, 1].
	MaxErrorRate float64
	// RequestTimeout bounds individual token-batch HTTP calls and connection handshakes.
	RequestTimeout time.Duration
	// ReportDir is where conn_ladder_report.json and summary.md are written.
	ReportDir string
}

// DefaultConfig returns balanced defaults sized for high-scale (30k–300k) connection ladders.
func DefaultConfig() Config {
	return Config{
		Protocol:       ProtocolTCP,
		RunID:          "conn-ladder",
		Prefix:         "pb-conn",
		Count:          30000,
		Rate:           5000,
		Hold:           60 * time.Second,
		Heartbeat:      30 * time.Second,
		CloseRate:      10000,
		Concurrency:    256,
		MaxErrorRate:   0.01,
		RequestTimeout: 15 * time.Second,
		ReportDir:      "reports/conn-ladder",
	}
}

// Validate checks static config invariants without contacting target endpoints.
func (c Config) Validate() error {
	if len(c.APIAddrs) == 0 {
		return fmt.Errorf("api addrs: --api is required")
	}
	for i, addr := range c.APIAddrs {
		if strings.TrimSpace(addr) == "" {
			return fmt.Errorf("api addrs[%d] must not be empty", i)
		}
	}
	if len(c.GatewayAddrs) == 0 {
		return fmt.Errorf("gateway addrs: --gateway is required")
	}
	for i, addr := range c.GatewayAddrs {
		if strings.TrimSpace(addr) == "" {
			return fmt.Errorf("gateway addrs[%d] must not be empty", i)
		}
	}
	switch strings.ToLower(strings.TrimSpace(c.Protocol)) {
	case ProtocolTCP, ProtocolWS:
	default:
		return fmt.Errorf("protocol must be %q or %q", ProtocolTCP, ProtocolWS)
	}
	if c.Count <= 0 {
		return fmt.Errorf("count must be greater than zero")
	}
	if c.Rate <= 0 {
		return fmt.Errorf("rate must be greater than zero")
	}
	if c.Hold < 0 {
		return fmt.Errorf("hold must be non-negative")
	}
	if c.Heartbeat < 0 {
		return fmt.Errorf("heartbeat must be non-negative")
	}
	if c.CloseRate <= 0 {
		return fmt.Errorf("close-rate must be greater than zero")
	}
	if c.Concurrency <= 0 {
		return fmt.Errorf("concurrency must be greater than zero")
	}
	if c.MaxErrorRate < 0 || c.MaxErrorRate > 1 {
		return fmt.Errorf("max-error-rate must be in [0, 1]")
	}
	if c.RequestTimeout <= 0 {
		return fmt.Errorf("request-timeout must be greater than zero")
	}
	return nil
}
