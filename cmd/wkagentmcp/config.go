package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAPIURL         = "http://127.0.0.1:5001"
	defaultListenAddr     = "127.0.0.1:8787"
	defaultTransport      = "stdio"
	defaultDeviceFlag     = 1
	defaultInboxSize      = 256
	maxInboxSize          = 4096
	defaultPingInterval   = 25 * time.Second
	defaultRequestTimeout = 15 * time.Second
	defaultExecTimeout    = 5 * time.Minute
	defaultMaxConcurrency = 4
	maxWatchConcurrency   = 32
)

// Config defines runtime settings for the wkagentmcp bridge process.
type Config struct {
	// APIURL is the base URL of the WuKongIM Product HTTP API (e.g. http://127.0.0.1:5001).
	APIURL string
	// WSURL is the optional explicit JSON-RPC WebSocket URL (auto-discovered via GET /route when empty).
	WSURL string
	// APIToken is an optional Bearer token sent to a reverse-proxied Product HTTP API.
	APIToken string
	// UID is the authenticated WuKongIM user/agent identity used by this MCP server.
	UID string
	// Token is the WuKongIM WebSocket authentication token for UID.
	Token string
	// DeviceID identifies the WebSocket client device (defaults to "wkagentmcp-<uid>").
	DeviceID string
	// DeviceFlag selects the WuKongIM device flag (0=App, 1=Web, 2=System).
	DeviceFlag int
	// RegisterToken calls POST /user/token on startup when true (for local dev/demo bootstrap).
	RegisterToken bool
	// EnableAdminTools registers channel-management tools (create/add/remove/member_attributes) when true.
	EnableAdminTools bool
	// EnableClaudeChannel advertises experimental "claude/channel" capability over stdio and pushes
	// inbound Selective Wakeups as notifications/claude/channel frames.
	EnableClaudeChannel bool
	// ChannelID optionally filters active wakeups (watch mode and Claude Channel push) to one
	// AgentGroup (including its derived Threads) or one exact Thread ID.
	ChannelID string
	// IncludeSelf allows self-sent messages (from_uid == UID) to trigger active wakeups when true.
	IncludeSelf bool
	// Transport selects the MCP transport: "stdio" or "http" (Streamable HTTP).
	Transport string
	// ListenAddr sets the loopback listen address for Streamable HTTP transport.
	ListenAddr string
	// InboxSize caps retained unread WebSocket messages/events in memory.
	InboxSize int
	// PingInterval sets the JSON-RPC WebSocket keep-alive ping interval.
	PingInterval time.Duration
	// RequestTimeout bounds individual HTTP API and WebSocket RPC calls.
	RequestTimeout time.Duration

	// WatchMode runs the event-driven watcher subcommand instead of the default MCP server.
	WatchMode bool
	// ExecCommand is the executable run per wakeup in watch mode (empty prints JSONL to stdout).
	ExecCommand string
	// ExecArgs are argument templates passed directly to ExecCommand (single-pass {{...}} expansion, no shell).
	ExecArgs []string
	// ExecTimeout bounds each watch handler invocation.
	ExecTimeout time.Duration
	// MaxConcurrency caps concurrent watch handler executions across distinct channels.
	MaxConcurrency int
	// WatchMCPListen optionally binds a loopback Streamable HTTP /mcp server sharing the watcher's WS session.
	WatchMCPListen string
}

func baseConfigFromEnv(getenv func(string) string) (Config, error) {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	deviceFlag, err := envIntOrDefault(getenv, "WK_AGENT_MCP_DEVICE_FLAG", defaultDeviceFlag)
	if err != nil {
		return Config{}, err
	}
	registerToken, err := envBoolOrDefault(getenv, "WK_AGENT_MCP_REGISTER_TOKEN", false)
	if err != nil {
		return Config{}, err
	}
	enableAdminTools, err := envBoolOrDefault(getenv, "WK_AGENT_MCP_ENABLE_ADMIN_TOOLS", false)
	if err != nil {
		return Config{}, err
	}
	enableClaudeChannel, err := envBoolOrDefault(getenv, "WK_AGENT_MCP_ENABLE_CLAUDE_CHANNEL", false)
	if err != nil {
		return Config{}, err
	}
	includeSelf, err := envBoolOrDefault(getenv, "WK_AGENT_MCP_INCLUDE_SELF", false)
	if err != nil {
		return Config{}, err
	}
	inboxSize, err := envIntOrDefault(getenv, "WK_AGENT_MCP_INBOX_SIZE", defaultInboxSize)
	if err != nil {
		return Config{}, err
	}
	pingInterval, err := envDurationOrDefault(getenv, "WK_AGENT_MCP_PING_INTERVAL", defaultPingInterval)
	if err != nil {
		return Config{}, err
	}
	requestTimeout, err := envDurationOrDefault(getenv, "WK_AGENT_MCP_REQUEST_TIMEOUT", defaultRequestTimeout)
	if err != nil {
		return Config{}, err
	}
	execTimeout, err := envDurationOrDefault(getenv, "WK_AGENT_MCP_EXEC_TIMEOUT", defaultExecTimeout)
	if err != nil {
		return Config{}, err
	}
	maxConcurrency, err := envIntOrDefault(getenv, "WK_AGENT_MCP_MAX_CONCURRENCY", defaultMaxConcurrency)
	if err != nil {
		return Config{}, err
	}
	return Config{
		APIURL:              envOrDefault(getenv, "WK_AGENT_MCP_API_URL", defaultAPIURL),
		WSURL:               strings.TrimSpace(getenv("WK_AGENT_MCP_WS_URL")),
		APIToken:            strings.TrimSpace(getenv("WK_AGENT_MCP_API_TOKEN")),
		UID:                 strings.TrimSpace(getenv("WK_AGENT_MCP_UID")),
		Token:               strings.TrimSpace(getenv("WK_AGENT_MCP_TOKEN")),
		DeviceID:            strings.TrimSpace(getenv("WK_AGENT_MCP_DEVICE_ID")),
		DeviceFlag:          deviceFlag,
		RegisterToken:       registerToken,
		EnableAdminTools:    enableAdminTools,
		EnableClaudeChannel: enableClaudeChannel,
		ChannelID:           strings.TrimSpace(getenv("WK_AGENT_MCP_CHANNEL_ID")),
		IncludeSelf:         includeSelf,
		Transport:           envOrDefault(getenv, "WK_AGENT_MCP_TRANSPORT", defaultTransport),
		ListenAddr:          envOrDefault(getenv, "WK_AGENT_MCP_LISTEN", defaultListenAddr),
		InboxSize:           inboxSize,
		PingInterval:        pingInterval,
		RequestTimeout:      requestTimeout,
		ExecCommand:         strings.TrimSpace(getenv("WK_AGENT_MCP_EXEC")),
		ExecTimeout:         execTimeout,
		MaxConcurrency:      maxConcurrency,
		WatchMCPListen:      strings.TrimSpace(getenv("WK_AGENT_MCP_WATCH_MCP_LISTEN")),
	}, nil
}

func registerCommonFlags(fs *flag.FlagSet, cfg *Config) {
	fs.StringVar(&cfg.APIURL, "api-url", cfg.APIURL, "WuKongIM Product HTTP API base URL (env: WK_AGENT_MCP_API_URL)")
	fs.StringVar(&cfg.WSURL, "ws-url", cfg.WSURL, "Optional explicit WuKongIM JSON-RPC WebSocket URL (env: WK_AGENT_MCP_WS_URL)")
	fs.StringVar(&cfg.APIToken, "api-token", cfg.APIToken, "Optional Bearer token for proxied Product HTTP API (env: WK_AGENT_MCP_API_TOKEN)")
	fs.StringVar(&cfg.UID, "uid", cfg.UID, "Authenticated WuKongIM agent UID (required, env: WK_AGENT_MCP_UID)")
	fs.StringVar(&cfg.Token, "token", cfg.Token, "WuKongIM gateway token for UID (env: WK_AGENT_MCP_TOKEN)")
	fs.StringVar(&cfg.DeviceID, "device-id", cfg.DeviceID, "Gateway device ID (default: wkagentmcp-<uid>, env: WK_AGENT_MCP_DEVICE_ID)")
	fs.IntVar(&cfg.DeviceFlag, "device-flag", cfg.DeviceFlag, "Gateway device flag: 0=app, 1=web, 2=sys (env: WK_AGENT_MCP_DEVICE_FLAG)")
	fs.BoolVar(&cfg.RegisterToken, "register-token", cfg.RegisterToken, "Register UID/token via POST /user/token on startup (env: WK_AGENT_MCP_REGISTER_TOKEN)")
	fs.BoolVar(&cfg.EnableAdminTools, "enable-admin-tools", cfg.EnableAdminTools, "Expose AgentGroup admin management tools (env: WK_AGENT_MCP_ENABLE_ADMIN_TOOLS)")
	fs.StringVar(&cfg.ChannelID, "channel-id", cfg.ChannelID, "Optional channel_id filter for active wakeups (matches group + derived threads; env: WK_AGENT_MCP_CHANNEL_ID)")
	fs.BoolVar(&cfg.IncludeSelf, "include-self", cfg.IncludeSelf, "Allow self-sent messages to trigger active wakeups (env: WK_AGENT_MCP_INCLUDE_SELF)")
	fs.IntVar(&cfg.InboxSize, "inbox-size", cfg.InboxSize, "Bounded in-memory WebSocket inbox capacity (env: WK_AGENT_MCP_INBOX_SIZE)")
	fs.DurationVar(&cfg.PingInterval, "ping-interval", cfg.PingInterval, "WebSocket keep-alive ping interval (env: WK_AGENT_MCP_PING_INTERVAL)")
	fs.DurationVar(&cfg.RequestTimeout, "request-timeout", cfg.RequestTimeout, "Per-request HTTP/WebSocket timeout (env: WK_AGENT_MCP_REQUEST_TIMEOUT)")
}

func parseConfig(args []string, getenv func(string) string, stderr io.Writer) (Config, error) {
	cfg, err := baseConfigFromEnv(getenv)
	if err != nil {
		return Config{}, err
	}
	fs := flag.NewFlagSet("wkagentmcp", flag.ContinueOnError)
	if stderr != nil {
		fs.SetOutput(stderr)
	}
	registerCommonFlags(fs, &cfg)
	fs.BoolVar(&cfg.EnableClaudeChannel, "enable-claude-channel", cfg.EnableClaudeChannel, "Advertise experimental claude/channel capability and push inbound wakeups over stdio (env: WK_AGENT_MCP_ENABLE_CLAUDE_CHANNEL)")
	fs.StringVar(&cfg.Transport, "transport", cfg.Transport, "MCP transport: stdio or http (env: WK_AGENT_MCP_TRANSPORT)")
	fs.StringVar(&cfg.ListenAddr, "listen", cfg.ListenAddr, "Listen address when --transport=http (env: WK_AGENT_MCP_LISTEN)")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected positional arguments: %v (hint: use `wkagentmcp watch ...` for event-driven command execution)", fs.Args())
	}
	if err := cfg.normalizeAndValidate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func parseWatchConfig(args []string, getenv func(string) string, stderr io.Writer) (Config, error) {
	cfg, err := baseConfigFromEnv(getenv)
	if err != nil {
		return Config{}, err
	}
	cfg.WatchMode = true
	fs := flag.NewFlagSet("wkagentmcp watch", flag.ContinueOnError)
	if stderr != nil {
		fs.SetOutput(stderr)
	}
	registerCommonFlags(fs, &cfg)
	fs.StringVar(&cfg.ExecCommand, "exec", cfg.ExecCommand, "Executable to run on each active wakeup; omit to stream JSONL to stdout (env: WK_AGENT_MCP_EXEC)")
	fs.DurationVar(&cfg.ExecTimeout, "exec-timeout", cfg.ExecTimeout, "Timeout per watch command invocation (env: WK_AGENT_MCP_EXEC_TIMEOUT)")
	fs.IntVar(&cfg.MaxConcurrency, "max-concurrency", cfg.MaxConcurrency, "Max concurrent watch executions across channels (1..32, same channel is always serialized; env: WK_AGENT_MCP_MAX_CONCURRENCY)")
	fs.StringVar(&cfg.WatchMCPListen, "mcp-listen", cfg.WatchMCPListen, "Optional loopback address for shared Streamable HTTP /mcp server (e.g. 127.0.0.1:8787; env: WK_AGENT_MCP_WATCH_MCP_LISTEN)")

	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	pos := fs.Args()
	cfg.ExecCommand = strings.TrimSpace(cfg.ExecCommand)
	if cfg.ExecCommand != "" {
		cfg.ExecArgs = append([]string(nil), pos...)
	} else if len(pos) > 0 {
		cfg.ExecCommand = strings.TrimSpace(pos[0])
		cfg.ExecArgs = append([]string(nil), pos[1:]...)
	}
	if err := cfg.normalizeAndValidate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c *Config) normalizeAndValidate() error {
	c.APIURL = strings.TrimRight(strings.TrimSpace(c.APIURL), "/")
	c.WSURL = strings.TrimSpace(c.WSURL)
	c.UID = strings.TrimSpace(c.UID)
	c.Token = strings.TrimSpace(c.Token)
	c.DeviceID = strings.TrimSpace(c.DeviceID)
	c.ChannelID = strings.TrimSpace(c.ChannelID)
	c.Transport = strings.ToLower(strings.TrimSpace(c.Transport))
	c.ListenAddr = strings.TrimSpace(c.ListenAddr)
	c.WatchMCPListen = strings.TrimSpace(c.WatchMCPListen)
	c.ExecCommand = strings.TrimSpace(c.ExecCommand)

	if c.UID == "" {
		return errors.New("uid is required (--uid or WK_AGENT_MCP_UID)")
	}
	if c.DeviceID == "" {
		c.DeviceID = "wkagentmcp-" + c.UID
	}
	if c.DeviceFlag < 0 || c.DeviceFlag > 2 {
		return fmt.Errorf("device-flag must be 0, 1, or 2 (got %d)", c.DeviceFlag)
	}
	parsedAPI, err := url.Parse(c.APIURL)
	if err != nil || (parsedAPI.Scheme != "http" && parsedAPI.Scheme != "https") || parsedAPI.Host == "" {
		return fmt.Errorf("invalid api-url %q: must be http(s)://host[:port]", c.APIURL)
	}
	if c.WSURL != "" {
		parsedWS, wsErr := url.Parse(c.WSURL)
		if wsErr != nil || (parsedWS.Scheme != "ws" && parsedWS.Scheme != "wss") || parsedWS.Host == "" {
			return fmt.Errorf("invalid ws-url %q: must be ws(s)://host[:port][/path]", c.WSURL)
		}
	}
	if c.WatchMode {
		if c.WatchMCPListen != "" {
			if err := validateLoopbackListenAddr(c.WatchMCPListen); err != nil {
				return err
			}
		}
		if c.MaxConcurrency < 1 || c.MaxConcurrency > maxWatchConcurrency {
			return fmt.Errorf("max-concurrency must be in [1, %d] (got %d)", maxWatchConcurrency, c.MaxConcurrency)
		}
		if c.ExecTimeout <= 0 {
			return errors.New("exec-timeout must be positive")
		}
	} else {
		switch c.Transport {
		case "stdio", "http":
		default:
			return fmt.Errorf("unsupported transport %q: must be stdio or http", c.Transport)
		}
		if c.EnableClaudeChannel && c.Transport != "stdio" {
			return errors.New("--enable-claude-channel is only supported with --transport stdio")
		}
		if c.Transport == "http" {
			if c.ListenAddr == "" {
				return errors.New("listen address is required when transport=http")
			}
			if err := validateLoopbackListenAddr(c.ListenAddr); err != nil {
				return err
			}
		}
	}
	if c.InboxSize < 1 || c.InboxSize > maxInboxSize {
		return fmt.Errorf("inbox-size must be in [1, %d] (got %d)", maxInboxSize, c.InboxSize)
	}
	if c.PingInterval <= 0 {
		return errors.New("ping-interval must be positive")
	}
	if c.RequestTimeout <= 0 {
		return errors.New("request-timeout must be positive")
	}
	return nil
}

func validateLoopbackListenAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("listen address %q must bind a loopback host (127.0.0.1, ::1, or localhost) because /mcp has no built-in bearer auth", addr)
	}
	return nil
}

func envOrDefault(getenv func(string) string, key, fallback string) string {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envIntOrDefault(getenv func(string) string, key string, fallback int) (int, error) {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return 0, fmt.Errorf("invalid integer for %s=%q: %w", key, v, err)
		}
		return n, nil
	}
	return fallback, nil
}

func envBoolOrDefault(getenv func(string) string, key string, fallback bool) (bool, error) {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, fmt.Errorf("invalid boolean for %s=%q: %w", key, v, err)
		}
		return b, nil
	}
	return fallback, nil
}

func envDurationOrDefault(getenv func(string) string, key string, fallback time.Duration) (time.Duration, error) {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return 0, fmt.Errorf("invalid duration for %s=%q: %w", key, v, err)
		}
		return d, nil
	}
	return fallback, nil
}
