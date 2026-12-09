package agentgroup

import (
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	// ModeCompare runs Selective Wakeup followed by Broadcast on identical member shapes.
	ModeCompare = "compare"
	// ModeSelective runs only the Selective Wakeup phase (wakeUids).
	ModeSelective = "selective"
	// ModeBroadcast runs only the Broadcast phase (wakeAll=true).
	ModeBroadcast = "broadcast"

	// MaxMembers is the protocol ceiling for ChannelTypeAgentGroup (12).
	MaxMembers = 1024
)

// Config describes one black-box AgentGroup Selective Wakeup vs Broadcast benchmark run.
type Config struct {
	// APIAddrs are target Product HTTP API base addresses used for provisioning and /metrics reads.
	APIAddrs []string
	// WSAddrs are optional JSON-RPC 2.0 WebSocket gateway URLs; auto-discovered via GET /route when empty.
	WSAddrs []string
	// MetricsAddrs are optional Prometheus /metrics URLs; defaults to <api>/metrics when empty.
	MetricsAddrs []string
	// APIToken is an optional Bearer token for Product HTTP API routes.
	APIToken string
	// RunID is embedded in generated channel, UID, and client_msg_no identifiers.
	RunID string
	// Mode selects compare, selective, or broadcast execution.
	Mode string
	// Humans is the number of human members (actor_kind=human, wake_mode=always).
	Humans int
	// Agents is the number of targeted agent members (actor_kind=agent, wake_mode=targeted).
	Agents int
	// WakeTargets is the number of targeted agents woken per message in selective mode.
	WakeTargets int
	// Messages is the number of measured messages sent per phase.
	Messages int
	// Rate caps offered send QPS per phase; 0 means unthrottled (bounded by Concurrency).
	Rate float64
	// Concurrency is the maximum number of concurrent in-flight JSON-RPC send calls.
	Concurrency int
	// ConnectConcurrency bounds parallel WebSocket dials and token registrations.
	ConnectConcurrency int
	// PayloadBytes is the approximate content text size per measured message.
	PayloadBytes int
	// WarmChannels sends and drains one broadcast warmup message per room before cutting metrics.
	WarmChannels bool
	// SkipMetrics disables Prometheus /metrics scraping when the target does not expose it.
	SkipMetrics bool
	// RequestTimeout bounds individual HTTP API calls and JSON-RPC send/connect round-trips.
	RequestTimeout time.Duration
	// DrainTimeout bounds post-send waiting for all expected recv notifications to arrive.
	DrainTimeout time.Duration
	// ReportDir is the directory where machine and human-readable reports are written.
	ReportDir string
}

// Shape holds derived deterministic member and delivery counts for one AgentGroup benchmark.
type Shape struct {
	// TotalMembers is Humans + Agents.
	TotalMembers int `json:"total_members"`
	// Humans is the number of wake_mode=always human members.
	Humans int `json:"humans"`
	// Agents is the number of wake_mode=targeted agent members.
	Agents int `json:"agents"`
	// WakeTargets is the number of targeted agents woken per message in selective mode.
	WakeTargets int `json:"wake_targets"`
	// Messages is the number of measured messages sent per phase.
	Messages int `json:"messages"`
	// ExpectedSelectiveClientRecvPerMsg is (Humans-1) + WakeTargets client recv frames per message.
	ExpectedSelectiveClientRecvPerMsg int `json:"expected_selective_client_recv_per_msg"`
	// ExpectedBroadcastClientRecvPerMsg is (Humans-1) + Agents client recv frames per message.
	ExpectedBroadcastClientRecvPerMsg int `json:"expected_broadcast_client_recv_per_msg"`
	// ExpectedSelectiveServerDelivered is Messages * (Humans + WakeTargets) server recipient outcomes.
	ExpectedSelectiveServerDelivered int `json:"expected_selective_server_delivered"`
	// ExpectedSelectiveServerSkippedTargeted is Messages * (Agents - WakeTargets) skipped recipients.
	ExpectedSelectiveServerSkippedTargeted int `json:"expected_selective_server_skipped_targeted"`
	// ExpectedBroadcastServerDelivered is Messages * (Humans + Agents) server recipient outcomes.
	ExpectedBroadcastServerDelivered int `json:"expected_broadcast_server_delivered"`
	// ExpectedBroadcastServerSkippedTargeted is always 0 for wakeAll=true broadcast messages.
	ExpectedBroadcastServerSkippedTargeted int `json:"expected_broadcast_server_skipped_targeted"`
	// TheoreticalFanoutReductionPct is the expected client recv reduction from broadcast to selective.
	TheoreticalFanoutReductionPct float64 `json:"theoretical_fanout_reduction_pct"`
}

// DefaultConfig returns a balanced default benchmark shape suitable for local or cluster runs.
func DefaultConfig() Config {
	return Config{
		RunID:              "agent-group",
		Mode:               ModeCompare,
		Humans:             10,
		Agents:             90,
		WakeTargets:        1,
		Messages:           200,
		Rate:               0,
		Concurrency:        8,
		ConnectConcurrency: 32,
		PayloadBytes:       128,
		WarmChannels:       true,
		SkipMetrics:        false,
		RequestTimeout:     10 * time.Second,
		DrainTimeout:       15 * time.Second,
		ReportDir:          "reports/agent-group",
	}
}

// Validate checks static config without contacting the target cluster.
func (c Config) Validate() error {
	if len(c.APIAddrs) == 0 {
		return fmt.Errorf("api addrs: --api is required")
	}
	for i, addr := range c.APIAddrs {
		if strings.TrimSpace(addr) == "" {
			return fmt.Errorf("api addrs[%d] must not be empty", i)
		}
	}
	for i, addr := range c.WSAddrs {
		if strings.TrimSpace(addr) == "" {
			return fmt.Errorf("ws addrs[%d] must not be empty", i)
		}
	}
	for i, addr := range c.MetricsAddrs {
		if strings.TrimSpace(addr) == "" {
			return fmt.Errorf("metrics addrs[%d] must not be empty", i)
		}
	}
	switch strings.TrimSpace(c.Mode) {
	case ModeCompare, ModeSelective, ModeBroadcast:
	default:
		return fmt.Errorf("mode must be %q, %q, or %q", ModeCompare, ModeSelective, ModeBroadcast)
	}
	if c.Humans <= 0 {
		return fmt.Errorf("humans must be greater than zero")
	}
	if c.Agents <= 0 {
		return fmt.Errorf("agents must be greater than zero")
	}
	if c.Humans+c.Agents > MaxMembers {
		return fmt.Errorf("total members (%d) exceeds AgentGroup limit %d", c.Humans+c.Agents, MaxMembers)
	}
	if c.WakeTargets <= 0 || c.WakeTargets > c.Agents {
		return fmt.Errorf("wake-targets must be between 1 and agents (%d)", c.Agents)
	}
	if c.Messages <= 0 {
		return fmt.Errorf("messages must be greater than zero")
	}
	if math.IsNaN(c.Rate) || math.IsInf(c.Rate, 0) {
		return fmt.Errorf("rate must be finite")
	}
	if c.Rate < 0 {
		return fmt.Errorf("rate must be greater than or equal to zero")
	}
	if c.Concurrency <= 0 {
		return fmt.Errorf("concurrency must be greater than zero")
	}
	if c.ConnectConcurrency <= 0 {
		return fmt.Errorf("connect-concurrency must be greater than zero")
	}
	if c.PayloadBytes < 0 {
		return fmt.Errorf("payload-bytes must be greater than or equal to zero")
	}
	if c.RequestTimeout <= 0 {
		return fmt.Errorf("request-timeout must be greater than zero")
	}
	if c.DrainTimeout <= 0 {
		return fmt.Errorf("drain-timeout must be greater than zero")
	}
	if strings.TrimSpace(c.ReportDir) == "" {
		return fmt.Errorf("report-dir is required")
	}
	return nil
}

// Shape computes the derived deterministic counts for the configured benchmark.
func (c Config) Shape() Shape {
	selRecvPerMsg := (c.Humans - 1) + c.WakeTargets
	bcastRecvPerMsg := (c.Humans - 1) + c.Agents
	reductionPct := 0.0
	if bcastRecvPerMsg > 0 {
		reductionPct = (1.0 - float64(selRecvPerMsg)/float64(bcastRecvPerMsg)) * 100.0
	}
	return Shape{
		TotalMembers:                           c.Humans + c.Agents,
		Humans:                                 c.Humans,
		Agents:                                 c.Agents,
		WakeTargets:                            c.WakeTargets,
		Messages:                               c.Messages,
		ExpectedSelectiveClientRecvPerMsg:      selRecvPerMsg,
		ExpectedBroadcastClientRecvPerMsg:      bcastRecvPerMsg,
		ExpectedSelectiveServerDelivered:       c.Messages * (c.Humans + c.WakeTargets),
		ExpectedSelectiveServerSkippedTargeted: c.Messages * (c.Agents - c.WakeTargets),
		ExpectedBroadcastServerDelivered:       c.Messages * (c.Humans + c.Agents),
		ExpectedBroadcastServerSkippedTargeted: 0,
		TheoreticalFanoutReductionPct:          reductionPct,
	}
}
