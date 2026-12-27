package loginstorm

import (
	"fmt"
	"strings"
	"time"
)

const (
	// StatusPassed indicates all measured login + conversation sync passes succeeded cleanly.
	StatusPassed = "passed"
	// StatusFailed indicates provisioning failed, zero logins completed, or at least one login/sync failed.
	StatusFailed = "failed"

	maxPageSize = 500
)

// Config describes one black-box login and zero-coverage conversation-list storm benchmark.
type Config struct {
	// APIAddrs are target Product HTTP API base addresses used for provisioning and /conversation/list.
	APIAddrs []string
	// GatewayTCPAddrs are optional WKProto TCP gateway addresses; auto-discovered via GET /route when empty.
	GatewayTCPAddrs []string
	// APIToken is an optional Bearer token for Product HTTP API routes.
	APIToken string
	// RunID is embedded in generated UIDs and peer channel IDs.
	RunID string
	// Users is the number of seeded users cycled during the login storm.
	Users int
	// ConversationsPerUser is the number of person conversations seeded per user.
	ConversationsPerUser int
	// HiddenConversations is the number of seeded conversations per user hidden via /conversations/delete
	// so /conversation/list exercises hidden-candidate replenishment.
	HiddenConversations int
	// PageSize is the limit sent on each POST /conversation/list page.
	PageSize int
	// Concurrency is the number of parallel login + full-sync workers.
	Concurrency int
	// ProvisionConcurrency bounds parallel token/message/delete seeding calls.
	ProvisionConcurrency int
	// Duration is the measured login-storm window duration.
	Duration time.Duration
	// RequestTimeout bounds individual CONNECT handshakes and HTTP API requests.
	RequestTimeout time.Duration
	// ReportDir is the directory where login_storm_report.json and summary.md are written.
	ReportDir string
}

// DefaultConfig returns balanced defaults suitable for local smoke or multi-node runs.
func DefaultConfig() Config {
	return Config{
		RunID:                "login-storm",
		Users:                200,
		ConversationsPerUser: 50,
		HiddenConversations:  0,
		PageSize:             50,
		Concurrency:          16,
		ProvisionConcurrency: 32,
		Duration:             60 * time.Second,
		RequestTimeout:       10 * time.Second,
		ReportDir:            "reports/login-storm",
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
	for i, addr := range c.GatewayTCPAddrs {
		if strings.TrimSpace(addr) == "" {
			return fmt.Errorf("gateway addrs[%d] must not be empty", i)
		}
	}
	if c.Users <= 0 {
		return fmt.Errorf("users must be greater than zero")
	}
	if c.ConversationsPerUser <= 0 {
		return fmt.Errorf("conversations must be greater than zero")
	}
	if c.HiddenConversations < 0 || c.HiddenConversations >= c.ConversationsPerUser {
		return fmt.Errorf("hidden-conversations must be in [0, conversations-1]")
	}
	if c.PageSize <= 0 || c.PageSize > maxPageSize {
		return fmt.Errorf("page-size must be in [1, %d]", maxPageSize)
	}
	if c.Concurrency <= 0 {
		return fmt.Errorf("concurrency must be greater than zero")
	}
	if c.Duration <= 0 {
		return fmt.Errorf("duration must be greater than zero")
	}
	if c.RequestTimeout <= 0 {
		return fmt.Errorf("request-timeout must be greater than zero")
	}
	return nil
}
