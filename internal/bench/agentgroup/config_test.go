package agentgroup

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestConfigValidateFailureModes(t *testing.T) {
	base := func() Config {
		cfg := DefaultConfig()
		cfg.APIAddrs = []string{"http://127.0.0.1:5001"}
		return cfg
	}

	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr string
	}{
		{
			name:    "missing api addrs",
			mutate:  func(c *Config) { c.APIAddrs = nil },
			wantErr: "--api is required",
		},
		{
			name:    "empty api addr entry",
			mutate:  func(c *Config) { c.APIAddrs = []string{"http://127.0.0.1:5001", "  "} },
			wantErr: "api addrs[1]",
		},
		{
			name:    "invalid ws addr entry",
			mutate:  func(c *Config) { c.WSAddrs = []string{" "} },
			wantErr: "ws addrs[0]",
		},
		{
			name:    "invalid metrics addr entry",
			mutate:  func(c *Config) { c.MetricsAddrs = []string{""} },
			wantErr: "metrics addrs[0]",
		},
		{
			name:    "invalid mode",
			mutate:  func(c *Config) { c.Mode = "fanout" },
			wantErr: "mode must be",
		},
		{
			name:    "zero humans",
			mutate:  func(c *Config) { c.Humans = 0 },
			wantErr: "humans must be greater than zero",
		},
		{
			name:    "zero agents",
			mutate:  func(c *Config) { c.Agents = 0 },
			wantErr: "agents must be greater than zero",
		},
		{
			name: "exceeds 1024 member ceiling",
			mutate: func(c *Config) {
				c.Humans = 100
				c.Agents = 925
			},
			wantErr: "exceeds AgentGroup limit 1024",
		},
		{
			name:    "zero wake targets",
			mutate:  func(c *Config) { c.WakeTargets = 0 },
			wantErr: "wake-targets must be between 1 and agents",
		},
		{
			name: "wake targets exceeds agents",
			mutate: func(c *Config) {
				c.Agents = 5
				c.WakeTargets = 6
			},
			wantErr: "wake-targets must be between 1 and agents",
		},
		{
			name:    "zero messages",
			mutate:  func(c *Config) { c.Messages = 0 },
			wantErr: "messages must be greater than zero",
		},
		{
			name:    "negative rate",
			mutate:  func(c *Config) { c.Rate = -1 },
			wantErr: "rate must be greater than or equal to zero",
		},
		{
			name:    "non-finite rate",
			mutate:  func(c *Config) { c.Rate = math.NaN() },
			wantErr: "rate must be finite",
		},
		{
			name:    "zero concurrency",
			mutate:  func(c *Config) { c.Concurrency = 0 },
			wantErr: "concurrency must be greater than zero",
		},
		{
			name:    "zero connect concurrency",
			mutate:  func(c *Config) { c.ConnectConcurrency = 0 },
			wantErr: "connect-concurrency must be greater than zero",
		},
		{
			name:    "negative payload bytes",
			mutate:  func(c *Config) { c.PayloadBytes = -1 },
			wantErr: "payload-bytes must be greater than or equal to zero",
		},
		{
			name:    "non-positive request timeout",
			mutate:  func(c *Config) { c.RequestTimeout = 0 },
			wantErr: "request-timeout must be greater than zero",
		},
		{
			name:    "non-positive drain timeout",
			mutate:  func(c *Config) { c.DrainTimeout = -time.Second },
			wantErr: "drain-timeout must be greater than zero",
		},
		{
			name:    "empty report dir",
			mutate:  func(c *Config) { c.ReportDir = "  " },
			wantErr: "report-dir is required",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("expected validation error containing %q, got nil", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validation error = %q, want substring %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestConfigValidateAndShapeAtMaxCeiling(t *testing.T) {
	cfg := DefaultConfig()
	cfg.APIAddrs = []string{"http://127.0.0.1:5001"}
	cfg.Humans = 24
	cfg.Agents = 1000
	cfg.WakeTargets = 1
	cfg.Messages = 50
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid 1024-member config, got %v", err)
	}

	shape := cfg.Shape()
	if shape.TotalMembers != 1024 {
		t.Fatalf("TotalMembers = %d, want 1024", shape.TotalMembers)
	}
	if shape.ExpectedSelectiveClientRecvPerMsg != 24 {
		t.Fatalf("ExpectedSelectiveClientRecvPerMsg = %d, want 24", shape.ExpectedSelectiveClientRecvPerMsg)
	}
	if shape.ExpectedBroadcastClientRecvPerMsg != 1023 {
		t.Fatalf("ExpectedBroadcastClientRecvPerMsg = %d, want 1023", shape.ExpectedBroadcastClientRecvPerMsg)
	}
	if shape.ExpectedSelectiveServerDelivered != 50*25 {
		t.Fatalf("ExpectedSelectiveServerDelivered = %d, want %d", shape.ExpectedSelectiveServerDelivered, 50*25)
	}
	if shape.ExpectedSelectiveServerSkippedTargeted != 50*999 {
		t.Fatalf("ExpectedSelectiveServerSkippedTargeted = %d, want %d", shape.ExpectedSelectiveServerSkippedTargeted, 50*999)
	}
	if shape.ExpectedBroadcastServerDelivered != 50*1024 {
		t.Fatalf("ExpectedBroadcastServerDelivered = %d, want %d", shape.ExpectedBroadcastServerDelivered, 50*1024)
	}
	if shape.ExpectedBroadcastServerSkippedTargeted != 0 {
		t.Fatalf("ExpectedBroadcastServerSkippedTargeted = %d, want 0", shape.ExpectedBroadcastServerSkippedTargeted)
	}
	if shape.TheoreticalFanoutReductionPct < 97.5 || shape.TheoreticalFanoutReductionPct > 97.7 {
		t.Fatalf("TheoreticalFanoutReductionPct = %.2f, want ~97.65", shape.TheoreticalFanoutReductionPct)
	}
}
