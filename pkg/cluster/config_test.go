package cluster

import (
	"errors"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/slot/multiraft"
)

func TestConfigDefaultsSingleNodeControl(t *testing.T) {
	cfg := Config{NodeID: 1, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()}
	cfg.applyDefaults()

	if cfg.Control.StateDir != filepath.Join(cfg.DataDir, "controller") {
		t.Fatalf("Control.StateDir = %q", cfg.Control.StateDir)
	}
	if cfg.Control.Role != ControlRoleVoter {
		t.Fatalf("Control.Role = %q, want voter", cfg.Control.Role)
	}
	if cfg.Control.ClusterID != "wk-cluster-single-node-1" {
		t.Fatalf("Control.ClusterID = %q", cfg.Control.ClusterID)
	}
	if len(cfg.Control.Voters) != 1 || cfg.Control.Voters[0].NodeID != 1 || cfg.Control.Voters[0].Addr != cfg.ListenAddr {
		t.Fatalf("Control.Voters = %#v, want local single voter", cfg.Control.Voters)
	}
	if !cfg.Control.AllowBootstrap {
		t.Fatal("Control.AllowBootstrap = false, want true for implicit single-node cluster")
	}
	if cfg.Slots.InitialSlotCount != 1 || cfg.Slots.HashSlotCount != 256 || cfg.Slots.ReplicaCount != 1 {
		t.Fatalf("Slots defaults = %#v, want 1 logical Slot Group, 256 physical hash slots, and one replica", cfg.Slots)
	}
	if cfg.Slots.TickInterval != defaultSlotTickInterval || cfg.Slots.ElectionTick != defaultSlotElectionTick || cfg.Slots.HeartbeatTick != defaultSlotHeartbeatTick {
		t.Fatalf("Slot Raft timing defaults = %s/%d/%d, want %s/%d/%d",
			cfg.Slots.TickInterval,
			cfg.Slots.ElectionTick,
			cfg.Slots.HeartbeatTick,
			defaultSlotTickInterval,
			defaultSlotElectionTick,
			defaultSlotHeartbeatTick,
		)
	}
	if cfg.Channel.TickInterval != 50*time.Millisecond {
		t.Fatalf("Channel.TickInterval default = %s, want 50ms", cfg.Channel.TickInterval)
	}
	if cfg.Channel.RPCWorkers != 96 || cfg.Channel.RPCBatchMaxItems != 8 {
		t.Fatalf("Channel RPC defaults = %d/%d, want 96/8", cfg.Channel.RPCWorkers, cfg.Channel.RPCBatchMaxItems)
	}
	if cfg.Storage.CommitShards != 1 {
		t.Fatalf("Storage.CommitShards default = %d, want 1", cfg.Storage.CommitShards)
	}
	if cfg.Storage.DiskSlowThreshold != time.Second {
		t.Fatalf("Storage.DiskSlowThreshold default = %s, want 1s", cfg.Storage.DiskSlowThreshold)
	}
}

func TestConfigDefaultSlotRaftTimingUsesResilientCloudProfile(t *testing.T) {
	cfg := Config{NodeID: 1, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()}
	cfg.applyDefaults()

	if cfg.Slots.TickInterval != 50*time.Millisecond || cfg.Slots.ElectionTick != 40 || cfg.Slots.HeartbeatTick != 2 {
		t.Fatalf("Slot Raft timing defaults = %s/%d/%d, want 50ms/40/2", cfg.Slots.TickInterval, cfg.Slots.ElectionTick, cfg.Slots.HeartbeatTick)
	}
	if electionFloor := cfg.Slots.TickInterval * time.Duration(cfg.Slots.ElectionTick); electionFloor != 2*time.Second {
		t.Fatalf("Slot Raft election floor = %s, want 2s", electionFloor)
	}
	if heartbeatInterval := cfg.Slots.TickInterval * time.Duration(cfg.Slots.HeartbeatTick); heartbeatInterval != 100*time.Millisecond {
		t.Fatalf("Slot Raft heartbeat interval = %s, want 100ms", heartbeatInterval)
	}
}

func TestConfigAppliesHealthReportDefaults(t *testing.T) {
	cfg := Config{NodeID: 1, ListenAddr: "127.0.0.1:7001", DataDir: t.TempDir()}
	cfg.applyDefaults()
	if cfg.HealthReport.Interval != 5*time.Second || cfg.HealthReport.TTL != 30*time.Second {
		t.Fatalf("HealthReport defaults = %s/%s, want 5s/30s", cfg.HealthReport.Interval, cfg.HealthReport.TTL)
	}
}

func TestConfigDefaultStartTimeoutAllowsMultipleScaledWriteProbeAttempts(t *testing.T) {
	cfg := Config{NodeID: 1, ListenAddr: "127.0.0.1:7001", DataDir: t.TempDir()}
	cfg.applyDefaults()
	scaledProbeBudget := 10 * 500 * time.Millisecond
	minimum := 3 * scaledProbeBudget

	if got := cfg.Timeouts.Start; got < minimum {
		t.Fatalf("Timeouts.Start default = %s, want at least %s for multiple scaled write-probe attempts", got, minimum)
	}
}

func TestConfigRejectsInvalidHealthReportTTL(t *testing.T) {
	cfg := validConfig(t)
	cfg.HealthReport.Interval = 5 * time.Second
	cfg.HealthReport.TTL = time.Second
	if err := cfg.validate(); err == nil {
		t.Fatal("validate() error = nil, want TTL below interval rejected")
	}
}

func TestConfigJoinTokenOnlyDoesNotEnableSeedJoinMode(t *testing.T) {
	cfg := Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:7011",
		DataDir:    t.TempDir(),
		Join:       JoinConfig{Token: "join-secret"},
	}
	cfg.applyDefaults()

	if cfg.Control.Role != ControlRoleVoter {
		t.Fatalf("Control.Role = %q, want voter", cfg.Control.Role)
	}
	if !cfg.Control.AllowBootstrap {
		t.Fatal("Control.AllowBootstrap = false, want true for token-only static seed config")
	}
	if len(cfg.Control.Voters) != 1 || cfg.Control.Voters[0].NodeID != 1 {
		t.Fatalf("Control.Voters = %#v, want implicit local voter", cfg.Control.Voters)
	}
	if err := cfg.validate(); err != nil {
		t.Fatalf("validate() error = %v", err)
	}
}

func TestConfigSeedJoinModeUsesMirrorAndDisablesBootstrap(t *testing.T) {
	cfg := Config{
		NodeID:     4,
		ListenAddr: "127.0.0.1:7014",
		DataDir:    t.TempDir(),
		Control: ControlConfig{
			ClusterID: "dev-three",
		},
		Join: JoinConfig{
			Seeds:         []string{"127.0.0.1:7011", "127.0.0.1:7012"},
			AdvertiseAddr: "127.0.0.1:7014",
			Token:         "join-secret",
		},
		Slots: SlotConfig{ReplicaCount: 3},
	}
	cfg.applyDefaults()

	if cfg.Control.Role != ControlRoleMirror {
		t.Fatalf("Control.Role = %q, want mirror", cfg.Control.Role)
	}
	if cfg.Control.AllowBootstrap {
		t.Fatal("Control.AllowBootstrap = true, want false for seed-join mode")
	}
	if len(cfg.Control.Voters) != 0 {
		t.Fatalf("Control.Voters = %#v, want no implicit voters in seed-join mode", cfg.Control.Voters)
	}
	if err := cfg.validate(); err != nil {
		t.Fatalf("validate() error = %v", err)
	}
}

func TestConfigRejectsSeedJoinMissingAdvertiseAddr(t *testing.T) {
	cfg := Config{
		NodeID:     4,
		ListenAddr: "127.0.0.1:7014",
		DataDir:    t.TempDir(),
		Control:    ControlConfig{ClusterID: "dev-three"},
		Join:       JoinConfig{Seeds: []string{"127.0.0.1:7011"}, Token: "join-secret"},
	}
	cfg.applyDefaults()
	if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
	}
}

func validConfig(t *testing.T) Config {
	t.Helper()
	cfg := Config{NodeID: 1, ListenAddr: "127.0.0.1:7001", DataDir: t.TempDir()}
	cfg.applyDefaults()
	return cfg
}

func TestConfigRejectsSeedJoinWhitespaceValues(t *testing.T) {
	base := Config{
		NodeID:     4,
		ListenAddr: "127.0.0.1:7014",
		DataDir:    t.TempDir(),
		Control:    ControlConfig{ClusterID: "dev-three"},
		Join: JoinConfig{
			Seeds:         []string{"127.0.0.1:7011"},
			AdvertiseAddr: "127.0.0.1:7014",
			Token:         "join-secret",
		},
	}
	for _, tt := range []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "advertise addr", mutate: func(cfg *Config) { cfg.Join.AdvertiseAddr = " \t " }},
		{name: "token", mutate: func(cfg *Config) { cfg.Join.Token = " \t " }},
		{name: "seed", mutate: func(cfg *Config) { cfg.Join.Seeds = []string{" \t "} }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := base
			cfg.DataDir = t.TempDir()
			tt.mutate(&cfg)
			cfg.applyDefaults()
			if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func TestConfigRejectsSeedJoinEmptySeedsIntentDoesNotBootstrap(t *testing.T) {
	cfg := Config{
		NodeID:     4,
		ListenAddr: "127.0.0.1:7014",
		DataDir:    t.TempDir(),
		Control:    ControlConfig{ClusterID: "dev-three"},
		Join:       JoinConfig{AdvertiseAddr: "127.0.0.1:7014", Token: "join-secret"},
	}
	cfg.applyDefaults()

	if cfg.Control.Role != ControlRoleMirror {
		t.Fatalf("Control.Role = %q, want mirror for explicit seed-join intent", cfg.Control.Role)
	}
	if cfg.Control.AllowBootstrap {
		t.Fatal("Control.AllowBootstrap = true, want false for invalid seed-join intent")
	}
	if len(cfg.Control.Voters) != 0 {
		t.Fatalf("Control.Voters = %#v, want no implicit voters for invalid seed-join intent", cfg.Control.Voters)
	}
	if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
	}
}

func TestConfigDefaultsChannelReactorCountFromGOMAXPROCS(t *testing.T) {
	old := runtime.GOMAXPROCS(6)
	t.Cleanup(func() { runtime.GOMAXPROCS(old) })

	cfg := Config{NodeID: 1, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()}
	cfg.applyDefaults()

	if cfg.Channel.ReactorCount != 6 {
		t.Fatalf("Channel.ReactorCount = %d, want 6", cfg.Channel.ReactorCount)
	}
}

func TestConfigDefaultsChannelReactorCountHasFloor(t *testing.T) {
	old := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(old) })

	cfg := Config{NodeID: 1, ListenAddr: "127.0.0.1:0", DataDir: t.TempDir()}
	cfg.applyDefaults()

	if cfg.Channel.ReactorCount != 4 {
		t.Fatalf("Channel.ReactorCount = %d, want 4", cfg.Channel.ReactorCount)
	}
}

func TestConfigPreservesExplicitChannelReactorCount(t *testing.T) {
	old := runtime.GOMAXPROCS(8)
	t.Cleanup(func() { runtime.GOMAXPROCS(old) })

	cfg := Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:0",
		DataDir:    t.TempDir(),
		Channel:    ChannelConfig{ReactorCount: 2},
	}
	cfg.applyDefaults()

	if cfg.Channel.ReactorCount != 2 {
		t.Fatalf("Channel.ReactorCount = %d, want explicit 2", cfg.Channel.ReactorCount)
	}
}

func TestConfigRejectsNegativeChannelReactorCount(t *testing.T) {
	cfg := Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:0",
		DataDir:    t.TempDir(),
		Channel:    ChannelConfig{ReactorCount: -1},
	}
	cfg.applyDefaults()
	if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
	}
}

func TestConfigRejectsNegativeChannelStoreWorkers(t *testing.T) {
	for _, tt := range []struct {
		name   string
		config ChannelConfig
	}{
		{name: "append", config: ChannelConfig{StoreAppendWorkers: -1}},
		{name: "apply", config: ChannelConfig{StoreApplyWorkers: -1}},
		{name: "rpc", config: ChannelConfig{RPCWorkers: -1}},
		{name: "rpc batch max items", config: ChannelConfig{RPCBatchMaxItems: -1}},
		{name: "append batch wait", config: ChannelConfig{StoreAppendBatchMaxWait: -1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				NodeID:     1,
				ListenAddr: "127.0.0.1:0",
				DataDir:    t.TempDir(),
				Channel:    tt.config,
			}
			cfg.applyDefaults()
			if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func TestConfigRejectsNegativeChannelAppendBatchTuning(t *testing.T) {
	for _, tt := range []struct {
		name   string
		config ChannelConfig
	}{
		{name: "records", config: ChannelConfig{AppendBatchMaxRecords: -1}},
		{name: "wait", config: ChannelConfig{AppendBatchMaxWait: -1}},
		{name: "cold wait", config: ChannelConfig{AppendBatchColdMaxWait: -1}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				NodeID:     1,
				ListenAddr: "127.0.0.1:0",
				DataDir:    t.TempDir(),
				Channel:    tt.config,
			}
			cfg.applyDefaults()
			if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func TestConfigRejectsNegativeStorageCommitShards(t *testing.T) {
	cfg := Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:0",
		DataDir:    t.TempDir(),
		Storage:    StorageConfig{CommitShards: -1},
	}
	cfg.applyDefaults()
	if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
	}
}

func TestConfigRejectsNegativeStorageDiskSlowThreshold(t *testing.T) {
	cfg := Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:0",
		DataDir:    t.TempDir(),
		Storage:    StorageConfig{DiskSlowThreshold: -time.Second},
	}
	cfg.applyDefaults()
	if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
	}
}

func TestConfigPreservesSlotLogCompactionConfig(t *testing.T) {
	cfg := Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:0",
		DataDir:    t.TempDir(),
		Slots: SlotConfig{
			LogCompaction: multiraft.LogCompactionConfig{
				Enabled:        true,
				EnabledSet:     true,
				TriggerEntries: 1000,
				CheckInterval:  5 * time.Second,
			},
		},
	}
	cfg.applyDefaults()
	if err := cfg.validate(); err != nil {
		t.Fatalf("validate() error = %v", err)
	}
	if cfg.Slots.LogCompaction.TriggerEntries != 1000 || cfg.Slots.LogCompaction.CheckInterval != 5*time.Second {
		t.Fatalf("Slots.LogCompaction = %#v, want explicit tuning preserved", cfg.Slots.LogCompaction)
	}
}

func TestConfigPreservesExplicitSlotRaftTiming(t *testing.T) {
	cfg := Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:0",
		DataDir:    t.TempDir(),
		Slots: SlotConfig{
			TickInterval:  25 * time.Millisecond,
			ElectionTick:  20,
			HeartbeatTick: 2,
		},
	}
	cfg.applyDefaults()
	if err := cfg.validate(); err != nil {
		t.Fatalf("validate() error = %v", err)
	}
	if cfg.Slots.TickInterval != 25*time.Millisecond || cfg.Slots.ElectionTick != 20 || cfg.Slots.HeartbeatTick != 2 {
		t.Fatalf("Slot Raft timing = %s/%d/%d, want 25ms/20/2", cfg.Slots.TickInterval, cfg.Slots.ElectionTick, cfg.Slots.HeartbeatTick)
	}
}

func TestConfigRejectsInvalidSlotRaftTiming(t *testing.T) {
	for _, tt := range []struct {
		name  string
		slots SlotConfig
	}{
		{name: "negative tick interval", slots: SlotConfig{TickInterval: -time.Millisecond}},
		{name: "negative election", slots: SlotConfig{ElectionTick: -1}},
		{name: "negative heartbeat", slots: SlotConfig{HeartbeatTick: -1}},
		{name: "election equals heartbeat", slots: SlotConfig{ElectionTick: 1, HeartbeatTick: 1}},
		{name: "election below heartbeat", slots: SlotConfig{ElectionTick: 1, HeartbeatTick: 2}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := Config{
				NodeID:     1,
				ListenAddr: "127.0.0.1:0",
				DataDir:    t.TempDir(),
				Slots:      tt.slots,
			}
			cfg.applyDefaults()
			if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
			}
		})
	}
}

func TestConfigRejectsInvalidSlotLogCompactionConfig(t *testing.T) {
	cfg := Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:0",
		DataDir:    t.TempDir(),
		Slots: SlotConfig{
			LogCompaction: multiraft.LogCompactionConfig{
				Enabled:        true,
				EnabledSet:     true,
				TriggerEntries: 1000,
				CheckInterval:  -time.Second,
			},
		},
	}
	cfg.applyDefaults()
	if err := cfg.validate(); !errors.Is(err, multiraft.ErrInvalidOptions) {
		t.Fatalf("validate() error = %v, want multiraft.ErrInvalidOptions", err)
	}
}

func TestConfigRejectsExplicitVotersWithoutClusterID(t *testing.T) {
	cfg := Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:0",
		DataDir:    t.TempDir(),
		Control: ControlConfig{
			Voters: []ControlVoter{{NodeID: 1, Addr: "127.0.0.1:10001"}},
		},
	}
	cfg.applyDefaults()
	if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
	}
}

func TestConfigRejectsDuplicateControlVoters(t *testing.T) {
	cfg := Config{
		NodeID:     1,
		ListenAddr: "127.0.0.1:0",
		DataDir:    t.TempDir(),
		Control: ControlConfig{
			ClusterID: "cluster-a",
			Voters: []ControlVoter{
				{NodeID: 1, Addr: "127.0.0.1:10001"},
				{NodeID: 1, Addr: "127.0.0.1:10001"},
			},
		},
	}
	cfg.applyDefaults()
	if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
	}
}

func TestConfigRejectsVoterRoleMissingLocalNode(t *testing.T) {
	cfg := Config{
		NodeID:     2,
		ListenAddr: "127.0.0.1:0",
		DataDir:    t.TempDir(),
		Control: ControlConfig{
			ClusterID: "cluster-a",
			Role:      ControlRoleVoter,
			Voters:    []ControlVoter{{NodeID: 1, Addr: "127.0.0.1:10001"}},
		},
	}
	cfg.applyDefaults()
	if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
	}
}

func TestConfigRejectsNegativeChannelRetentionMaxAge(t *testing.T) {
	cfg := validConfig(t)
	cfg.ChannelRetention.MaxAge = -time.Second
	if err := cfg.validate(); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("validate() error = %v, want ErrInvalidConfig", err)
	}
}
