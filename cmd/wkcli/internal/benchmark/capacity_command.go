package benchmark

import (
	"io"

	"github.com/WuKongIM/WuKongIM/internal/bench/agentgroup"
	"github.com/WuKongIM/WuKongIM/internal/bench/capacity"
	"github.com/WuKongIM/WuKongIM/internal/bench/connladder"
	"github.com/WuKongIM/WuKongIM/internal/bench/loginstorm"
	"github.com/WuKongIM/WuKongIM/internal/bench/messageevent"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func newCapacityCommand(stderr io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "capacity",
		Short: "Run targeted capacity searches against an existing cluster",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := cmd.Help(); err != nil {
				return commandExit{code: exitInternal, message: err.Error()}
			}
			return commandExit{code: exitConfig}
		},
	}
	cmd.AddCommand(
		newCapacityChatLifecycleCommand(stderr),
		newCapacitySendCommand(stderr),
		newCapacityHotChannelCommand(stderr),
		newCapacityActivateChannelsCommand(stderr),
		newCapacityMessageEventCommand(stderr),
		newCapacityAgentGroupCommand(stderr),
		newCapacityLoginStormCommand(stderr),
		newCapacityConnLadderCommand(stderr),
	)
	return cmd
}

func newCapacitySendCommand(stderr io.Writer) *cobra.Command {
	cfg := capacity.DefaultConfig()
	var apiCSV string
	var gatewayCSV string
	cmd := &cobra.Command{
		Use:   "send",
		Short: "Search maximum stable ingress send QPS",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := finalizeCapacitySendConfig(&cfg, apiCSV, gatewayCSV); err != nil {
				return exitConfigError(err)
			}
			return exitCodeError(runCapacitySendConfig(cfg, stderr))
		},
	}
	bindCapacitySendFlags(cmd.Flags(), &cfg, &apiCSV, &gatewayCSV)
	return cmd
}

func newCapacityHotChannelCommand(stderr io.Writer) *cobra.Command {
	cfg := capacity.DefaultHotChannelConfig()
	var apiCSV string
	var gatewayCSV string
	cmd := &cobra.Command{
		Use:   "hot-channel",
		Short: "Search send capacity for one hot group channel",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := finalizeCapacityHotChannelConfig(&cfg, apiCSV, gatewayCSV); err != nil {
				return exitConfigError(err)
			}
			return exitCodeError(runCapacityHotChannelConfig(cfg, stderr))
		},
	}
	bindCapacityHotChannelFlags(cmd.Flags(), &cfg, &apiCSV, &gatewayCSV)
	return cmd
}

func newCapacityActivateChannelsCommand(stderr io.Writer) *cobra.Command {
	cfg := capacity.DefaultActivateChannelsConfig()
	var apiCSV string
	var gatewayCSV string
	cmd := &cobra.Command{
		Use:   "activate-channels",
		Short: "Activate and hold a fixed number of group channels",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := finalizeCapacityActivateChannelsConfig(&cfg, apiCSV, gatewayCSV); err != nil {
				return exitConfigError(err)
			}
			return exitCodeError(runCapacityActivateChannelsConfig(cfg, stderr))
		},
	}
	bindCapacityActivateChannelsFlags(cmd.Flags(), &cfg, &apiCSV, &gatewayCSV)
	return cmd
}

func newCapacityMessageEventCommand(stderr io.Writer) *cobra.Command {
	cfg := messageevent.DefaultConfig()
	var apiCSV string
	cmd := &cobra.Command{
		Use:   "message-event",
		Short: "Run fixed message event stream pressure against an existing cluster",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := finalizeCapacityMessageEventConfig(&cfg, apiCSV); err != nil {
				return exitConfigError(err)
			}
			return exitCodeError(runCapacityMessageEventConfig(cfg, stderr))
		},
	}
	bindCapacityMessageEventFlags(cmd.Flags(), &cfg, &apiCSV)
	return cmd
}

func newCapacityAgentGroupCommand(stderr io.Writer) *cobra.Command {
	cfg := agentgroup.DefaultConfig()
	var apiCSV string
	var wsCSV string
	var metricsCSV string
	cmd := &cobra.Command{
		Use:   "agent-group",
		Short: "Benchmark AgentGroup (type 12) Selective Wakeup vs Broadcast over JSON-RPC WebSocket",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := finalizeCapacityAgentGroupConfig(&cfg, apiCSV, wsCSV, metricsCSV); err != nil {
				return exitConfigError(err)
			}
			return exitCodeError(runCapacityAgentGroupConfig(cfg, stderr))
		},
	}
	bindCapacityAgentGroupFlags(cmd.Flags(), &cfg, &apiCSV, &wsCSV, &metricsCSV)
	return cmd
}

func newCapacityLoginStormCommand(stderr io.Writer) *cobra.Command {
	cfg := loginstorm.DefaultConfig()
	var apiCSV string
	var gatewayCSV string
	cmd := &cobra.Command{
		Use:   "login-storm",
		Short: "Benchmark concurrent WKProto CONNECT plus zero-coverage /conversation/list full sync",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := finalizeCapacityLoginStormConfig(&cfg, apiCSV, gatewayCSV); err != nil {
				return exitConfigError(err)
			}
			return exitCodeError(runCapacityLoginStormConfig(cfg, stderr))
		},
	}
	bindCapacityLoginStormFlags(cmd.Flags(), &cfg, &apiCSV, &gatewayCSV)
	return cmd
}

func newCapacityConnLadderCommand(stderr io.Writer) *cobra.Command {
	cfg := connladder.DefaultConfig()
	var apiCSV string
	var gatewayCSV string
	cmd := &cobra.Command{
		Use:   "conn-ladder",
		Short: "Hold high-scale WKProto TCP or WebSocket JSON-RPC connection ladders with paced teardown",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := finalizeCapacityConnLadderConfig(&cfg, apiCSV, gatewayCSV); err != nil {
				return exitConfigError(err)
			}
			return exitCodeError(runCapacityConnLadderConfig(cfg, stderr))
		},
	}
	bindCapacityConnLadderFlags(cmd.Flags(), &cfg, &apiCSV, &gatewayCSV)
	return cmd
}

func bindCapacitySendFlags(flags *pflag.FlagSet, cfg *capacity.Config, apiCSV *string, gatewayCSV *string) {
	flags.StringVar(apiCSV, "api", "", "comma-separated target HTTP API base addresses")
	flags.StringVar(gatewayCSV, "gateway", "", "optional comma-separated WKProto TCP gateway addresses")
	flags.StringVar(&cfg.BenchToken, "bench-token", cfg.BenchToken, "optional bearer token for bench API routes")
	flags.StringVar(&cfg.Profile, "profile", cfg.Profile, "traffic profile: person, group, or mixed")
	flags.Float64Var(&cfg.StartQPS, "start-qps", cfg.StartQPS, "first offered ingress QPS")
	flags.Float64Var(&cfg.MaxQPS, "max-qps", cfg.MaxQPS, "maximum offered ingress QPS")
	flags.Float64Var(&cfg.StepFactor, "step-factor", cfg.StepFactor, "ramp multiplier after passing attempts")
	flags.DurationVar(&cfg.Duration, "duration", cfg.Duration, "measured run duration per attempt")
	flags.DurationVar(&cfg.Warmup, "warmup", cfg.Warmup, "warmup duration per attempt")
	flags.DurationVar(&cfg.Cooldown, "cooldown", cfg.Cooldown, "cooldown duration per attempt")
	flags.DurationVar(&cfg.StableP99, "stable-p99", cfg.StableP99, "maximum stable sendack p99 latency")
	flags.Float64Var(&cfg.MinActualRatio, "min-actual-ratio", cfg.MinActualRatio, "minimum actual/offered QPS ratio")
	flags.Float64Var(&cfg.MaxSendackErrorRate, "max-sendack-error-rate", cfg.MaxSendackErrorRate, "maximum allowed sendack error rate")
	flags.Float64Var(&cfg.MaxConnectErrorRate, "max-connect-error-rate", cfg.MaxConnectErrorRate, "maximum allowed connect error rate")
	flags.BoolVar(&cfg.BinarySearch, "binary-search", cfg.BinarySearch, "enable binary search after first failed ramp attempt")
	flags.Float64Var(&cfg.BinarySearchMinDeltaRatio, "binary-search-min-delta-ratio", cfg.BinarySearchMinDeltaRatio, "binary search stop ratio")
	flags.IntVar(&cfg.GroupMembers, "group-members", cfg.GroupMembers, "members per generated group channel")
	flags.StringVar(&cfg.ReportDir, "report-dir", cfg.ReportDir, "capacity report output directory")
}

func bindCapacityHotChannelFlags(flags *pflag.FlagSet, cfg *capacity.HotChannelConfig, apiCSV *string, gatewayCSV *string) {
	flags.StringVar(apiCSV, "api", "", "comma-separated target HTTP API base addresses")
	flags.StringVar(gatewayCSV, "gateway", "", "optional comma-separated WKProto TCP gateway addresses")
	flags.StringVar(&cfg.BenchToken, "bench-token", cfg.BenchToken, "optional bearer token for bench API routes")
	flags.IntVar(&cfg.Senders, "senders", cfg.Senders, "number of online senders fanning into the one hot group channel")
	flags.Float64Var(&cfg.StartQPS, "start-qps", cfg.StartQPS, "first offered ingress QPS")
	flags.Float64Var(&cfg.MaxQPS, "max-qps", cfg.MaxQPS, "maximum offered ingress QPS")
	flags.Float64Var(&cfg.StepFactor, "step-factor", cfg.StepFactor, "ramp multiplier after passing attempts")
	flags.DurationVar(&cfg.Duration, "duration", cfg.Duration, "measured run duration per attempt")
	flags.DurationVar(&cfg.Warmup, "warmup", cfg.Warmup, "warmup duration per attempt")
	flags.DurationVar(&cfg.Cooldown, "cooldown", cfg.Cooldown, "cooldown duration per attempt")
	flags.DurationVar(&cfg.StableP99, "stable-p99", cfg.StableP99, "maximum stable sendack p99 latency")
	flags.Float64Var(&cfg.MinActualRatio, "min-actual-ratio", cfg.MinActualRatio, "minimum actual/offered QPS ratio")
	flags.Float64Var(&cfg.MaxSendackErrorRate, "max-sendack-error-rate", cfg.MaxSendackErrorRate, "maximum allowed sendack error rate")
	flags.Float64Var(&cfg.MaxConnectErrorRate, "max-connect-error-rate", cfg.MaxConnectErrorRate, "maximum allowed connect error rate")
	flags.BoolVar(&cfg.BinarySearch, "binary-search", cfg.BinarySearch, "enable binary search after first failed ramp attempt")
	flags.Float64Var(&cfg.BinarySearchMinDeltaRatio, "binary-search-min-delta-ratio", cfg.BinarySearchMinDeltaRatio, "binary search stop ratio")
	flags.StringVar(&cfg.ReportDir, "report-dir", cfg.ReportDir, "capacity report output directory")
}

func bindCapacityActivateChannelsFlags(flags *pflag.FlagSet, cfg *capacity.ActivateChannelsConfig, apiCSV *string, gatewayCSV *string) {
	flags.StringVar(apiCSV, "api", "", "comma-separated target HTTP API base addresses")
	flags.StringVar(gatewayCSV, "gateway", "", "optional comma-separated WKProto TCP gateway addresses")
	flags.StringVar(&cfg.BenchToken, "bench-token", cfg.BenchToken, "optional bearer token for bench API routes")
	flags.StringVar(&cfg.RunID, "run-id", cfg.RunID, "stable benchmark run identifier")
	flags.IntVar(&cfg.Channels, "channels", cfg.Channels, "number of group channels to activate")
	flags.IntVar(&cfg.Users, "users", cfg.Users, "number of online users prepared for activation")
	flags.IntVar(&cfg.GroupMembers, "group-members", cfg.GroupMembers, "members per generated group channel")
	flags.Float64Var(&cfg.PrepareRatePerSecond, "prepare-rate", cfg.PrepareRatePerSecond, "bench API preparation rate limit per second; 0 means unlimited")
	flags.Float64Var(&cfg.ConnectRatePerSecond, "connect-rate", cfg.ConnectRatePerSecond, "gateway connect attempt rate limit per second; 0 means unlimited")
	flags.IntVar(&cfg.ActivationConcurrency, "activation-concurrency", cfg.ActivationConcurrency, "maximum in-flight SEND operations during activation")
	flags.DurationVar(&cfg.ActivationWindow, "activation-window", cfg.ActivationWindow, "active window used to schedule one SEND per channel")
	flags.DurationVar(&cfg.Hold, "hold", cfg.Hold, "post-activation observation duration")
	flags.DurationVar(&cfg.HoldProbeInterval, "hold-probe-interval", cfg.HoldProbeInterval, "interval between hold runtime snapshots")
	flags.IntVar(&cfg.ProbeBatchSize, "probe-batch-size", cfg.ProbeBatchSize, "generated channels checked per runtime probe batch")
	flags.DurationVar(&cfg.StableP99, "stable-p99", cfg.StableP99, "maximum stable sendack p99 latency")
	flags.Float64Var(&cfg.MaxSendackErrorRate, "max-sendack-error-rate", cfg.MaxSendackErrorRate, "maximum allowed sendack error rate")
	flags.Float64Var(&cfg.MaxConnectErrorRate, "max-connect-error-rate", cfg.MaxConnectErrorRate, "maximum allowed connect error rate")
	flags.BoolVar(&cfg.EvictAfter, "evict-after", cfg.EvictAfter, "evict generated channel runtime state after probing")
	flags.StringVar(&cfg.ReportDir, "report-dir", cfg.ReportDir, "activation report output directory")
}

func bindCapacityMessageEventFlags(flags *pflag.FlagSet, cfg *messageevent.Config, apiCSV *string) {
	flags.StringVar(apiCSV, "api", "", "comma-separated target HTTP API base addresses")
	flags.StringVar(&cfg.RunID, "run-id", cfg.RunID, "stable benchmark run identifier")
	flags.IntVar(&cfg.Channels, "channels", cfg.Channels, "number of generated group channels")
	flags.IntVar(&cfg.StreamsPerChannel, "streams-per-channel", cfg.StreamsPerChannel, "stream base messages generated per channel")
	flags.IntVar(&cfg.LanesPerStream, "lanes-per-stream", cfg.LanesPerStream, "event keys updated before each stream finish")
	flags.IntVar(&cfg.DeltasPerLane, "deltas-per-lane", cfg.DeltasPerLane, "stream.delta updates sent to each event key")
	flags.IntVar(&cfg.PayloadBytes, "payload-bytes", cfg.PayloadBytes, "approximate stream.delta payload bytes")
	flags.IntVar(&cfg.Concurrency, "concurrency", cfg.Concurrency, "maximum in-flight stream workflows")
	flags.DurationVar(&cfg.RequestTimeout, "request-timeout", cfg.RequestTimeout, "timeout for each public HTTP API request")
	flags.BoolVar(&cfg.WarmChannels, "warm-channels", cfg.WarmChannels, "create generated channels before measured message-event metrics snapshots")
	flags.BoolVar(&cfg.WarmRuntime, "warm-runtime", cfg.WarmRuntime, "send one normal message per generated channel before measured message-event metrics snapshots")
	flags.StringVar(&cfg.ReportDir, "report-dir", cfg.ReportDir, "message event report output directory")
}

func bindCapacityAgentGroupFlags(flags *pflag.FlagSet, cfg *agentgroup.Config, apiCSV *string, wsCSV *string, metricsCSV *string) {
	flags.StringVar(apiCSV, "api", "", "comma-separated target Product HTTP API base addresses")
	flags.StringVar(wsCSV, "ws", "", "optional comma-separated JSON-RPC WebSocket URLs (auto-discovered via GET /route when empty)")
	flags.StringVar(metricsCSV, "metrics", "", "optional comma-separated Prometheus /metrics URLs (defaults to <api>/metrics)")
	flags.StringVar(&cfg.APIToken, "api-token", cfg.APIToken, "optional Bearer token for Product HTTP API calls")
	flags.StringVar(&cfg.RunID, "run-id", cfg.RunID, "stable benchmark run identifier")
	flags.StringVar(&cfg.Mode, "mode", cfg.Mode, "benchmark mode: compare, selective, or broadcast")
	flags.IntVar(&cfg.Humans, "humans", cfg.Humans, "number of wake_mode=always human members (>= 1)")
	flags.IntVar(&cfg.Agents, "agents", cfg.Agents, "number of wake_mode=targeted agent members (humans+agents <= 1024)")
	flags.IntVar(&cfg.WakeTargets, "wake-targets", cfg.WakeTargets, "number of targeted agents woken per message in selective mode")
	flags.IntVar(&cfg.Messages, "messages", cfg.Messages, "number of measured messages sent per phase")
	flags.Float64Var(&cfg.Rate, "rate", cfg.Rate, "offered send QPS cap per phase; 0 means unthrottled")
	flags.IntVar(&cfg.Concurrency, "concurrency", cfg.Concurrency, "maximum concurrent in-flight JSON-RPC send calls")
	flags.IntVar(&cfg.ConnectConcurrency, "connect-concurrency", cfg.ConnectConcurrency, "maximum parallel token registrations and WebSocket connects")
	flags.IntVar(&cfg.PayloadBytes, "payload-bytes", cfg.PayloadBytes, "approximate message content size in bytes")
	flags.BoolVar(&cfg.WarmChannels, "warm-channels", cfg.WarmChannels, "send and drain one warmup broadcast per room before measuring")
	flags.BoolVar(&cfg.SkipMetrics, "skip-metrics", cfg.SkipMetrics, "skip Prometheus /metrics scraping")
	flags.DurationVar(&cfg.RequestTimeout, "request-timeout", cfg.RequestTimeout, "timeout for individual HTTP API and JSON-RPC calls")
	flags.DurationVar(&cfg.DrainTimeout, "drain-timeout", cfg.DrainTimeout, "maximum wait for expected recv notifications after final SENDACK")
	flags.StringVar(&cfg.ReportDir, "report-dir", cfg.ReportDir, "agent-group benchmark report output directory")
}

func bindCapacityLoginStormFlags(flags *pflag.FlagSet, cfg *loginstorm.Config, apiCSV *string, gatewayCSV *string) {
	flags.StringVar(apiCSV, "api", "", "comma-separated target Product HTTP API base addresses")
	flags.StringVar(gatewayCSV, "gateway", "", "optional comma-separated WKProto TCP gateway addresses (auto-discovered via GET /route when empty)")
	flags.StringVar(&cfg.APIToken, "api-token", cfg.APIToken, "optional Bearer token for Product HTTP API calls")
	flags.StringVar(&cfg.RunID, "run-id", cfg.RunID, "stable benchmark run identifier")
	flags.IntVar(&cfg.Users, "users", cfg.Users, "number of seeded users cycled during the login storm")
	flags.IntVar(&cfg.ConversationsPerUser, "conversations", cfg.ConversationsPerUser, "number of person conversations seeded per user")
	flags.IntVar(&cfg.HiddenConversations, "hidden-conversations", cfg.HiddenConversations, "number of seeded conversations hidden via /conversations/delete per user")
	flags.IntVar(&cfg.PageSize, "page-size", cfg.PageSize, "page limit sent to POST /conversation/list")
	flags.IntVar(&cfg.Concurrency, "concurrency", cfg.Concurrency, "number of concurrent login and sync workers")
	flags.IntVar(&cfg.ProvisionConcurrency, "provision-concurrency", cfg.ProvisionConcurrency, "maximum parallel user/conversation seeding requests")
	flags.DurationVar(&cfg.Duration, "duration", cfg.Duration, "measured login storm duration")
	flags.DurationVar(&cfg.RequestTimeout, "request-timeout", cfg.RequestTimeout, "timeout for individual CONNECT handshakes and HTTP API calls")
	flags.StringVar(&cfg.ReportDir, "report-dir", cfg.ReportDir, "login-storm benchmark report output directory")
}

func bindCapacityConnLadderFlags(flags *pflag.FlagSet, cfg *connladder.Config, apiCSV *string, gatewayCSV *string) {
	flags.StringVar(apiCSV, "api", "", "comma-separated target HTTP API base addresses for /bench/v1/users/tokens")
	flags.StringVar(gatewayCSV, "gateway", "", "comma-separated WKProto TCP host:port or WebSocket ws:// gateway addresses")
	flags.StringVar(&cfg.BenchToken, "bench-token", cfg.BenchToken, "optional Bearer token for /bench/v1/users/tokens")
	flags.StringVar(&cfg.Protocol, "protocol", cfg.Protocol, "connection protocol: tcp or ws")
	flags.StringVar(&cfg.RunID, "run-id", cfg.RunID, "stable benchmark run identifier")
	flags.StringVar(&cfg.Prefix, "prefix", cfg.Prefix, "generated UID prefix for connection identities")
	flags.IntVar(&cfg.Count, "count", cfg.Count, "target number of concurrent authenticated connections")
	flags.IntVar(&cfg.Rate, "rate", cfg.Rate, "connection establishment rate in connections per second")
	flags.DurationVar(&cfg.Hold, "hold", cfg.Hold, "duration to hold all established connections open")
	flags.DurationVar(&cfg.Heartbeat, "heartbeat", cfg.Heartbeat, "periodic keepalive PING interval during hold (0 disables)")
	flags.IntVar(&cfg.CloseRate, "close-rate", cfg.CloseRate, "paced graceful close rate in connections per second")
	flags.IntVar(&cfg.Concurrency, "concurrency", cfg.Concurrency, "parallel dial workers during ramp")
	flags.Float64Var(&cfg.MaxErrorRate, "max-error-rate", cfg.MaxErrorRate, "maximum allowed connect error ratio in [0, 1]")
	flags.DurationVar(&cfg.RequestTimeout, "request-timeout", cfg.RequestTimeout, "timeout for individual token batches and handshakes")
	flags.StringVar(&cfg.ReportDir, "report-dir", cfg.ReportDir, "conn-ladder benchmark report output directory")
}
