package wklog

import (
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

type disabledDebugRecordingLogger struct {
	*recordingRaftLogger
	debugCalls *atomic.Int64
}

func (l *disabledDebugRecordingLogger) DebugEnabled() bool { return false }

func (l *disabledDebugRecordingLogger) Debug(msg string, fields ...Field) {
	l.debugCalls.Add(1)
}

func (l *disabledDebugRecordingLogger) Named(name string) Logger {
	return &disabledDebugRecordingLogger{
		recordingRaftLogger: l.recordingRaftLogger.Named(name).(*recordingRaftLogger),
		debugCalls:          l.debugCalls,
	}
}

func (l *disabledDebugRecordingLogger) With(fields ...Field) Logger {
	return &disabledDebugRecordingLogger{
		recordingRaftLogger: l.recordingRaftLogger.With(fields...).(*recordingRaftLogger),
		debugCalls:          l.debugCalls,
	}
}

type countingStringer struct {
	calls *atomic.Int64
}

func (c countingStringer) String() string {
	c.calls.Add(1)
	return "expensive-raft-arg"
}

// TestRaftLoggerDisabledDebugZeroAllocOptContract verifies all failure modes for
// Round 26 zero-allocation RaftLogger debug filtering and pre-bound Field values:
//  1. When DebugEnabled(logger) is false (NewNop or production INFO+ logger),
//     Debug and Debugf short-circuit before formatting arguments or constructing
//     Field slices (0 allocs/op, 0 Stringer evaluations, 0 logger.Debug calls).
//  2. Info/Infof messages demoted to debug (heartbeat, read_index, probe,
//     campaign, config_change, general) do not allocate Field slices or invoke
//     logger.Debug when DebugEnabled(logger) is false.
//  3. Non-demoted Info/Infof (leader_change, snapshot, proposal), Warning/Warningf,
//     and Error/Errorf still emit exact structured event="raft.log" and raftEvent
//     fields on both debug-disabled and debug-enabled loggers.
func TestRaftLoggerDisabledDebugZeroAllocOptContract(t *testing.T) {
	t.Run("disabled_debug_skips_arg_formatting_and_allocations", func(t *testing.T) {
		var debugCalls atomic.Int64
		base := &disabledDebugRecordingLogger{
			recordingRaftLogger: newRecordingRaftLogger("cluster.slot"),
			debugCalls:          &debugCalls,
		}
		logger := NewRaftLogger(base, RaftScope("slot"), NodeID(1), SlotID(5))

		var fmtCalls atomic.Int64
		arg := countingStringer{calls: &fmtCalls}

		logger.Debug("heartbeat debug", arg)
		logger.Debugf("4 [term: %d] sent MsgHeartbeat to %v", 3, arg)
		require.Equal(t, int64(0), fmtCalls.Load(), "disabled Debug/Debugf must not evaluate fmt arguments")
		require.Equal(t, int64(0), base.debugCalls.Load(), "disabled Debug/Debugf must not invoke logger.Debug")

		// Demoted Info/Infof noise must also skip logger.Debug when debug is disabled.
		logger.Infof("4 [logterm: 1, index: 10] sent MsgHeartbeat to 5")
		logger.Infof("4 received MsgReadIndex from 2")
		logger.Infof("4 probing peer 5")
		logger.Infof("4 starting a new election at term 8")
		logger.Infof("switched to configuration voters=(1 2 3)")
		logger.Info("unclassified routine info")
		require.Equal(t, int64(0), base.debugCalls.Load(), "demoted Info/Infof must not invoke logger.Debug when DebugEnabled is false")
		require.Empty(t, base.entries())

		// Non-demoted Info, Warn, and Error must still record with exact event & raftEvent fields.
		logger.Infof("4 became leader at term 9")
		logger.Infof("4 applying snapshot at index 100")
		logger.Infof("4 dropped MsgProp from 2")
		logger.Warningf("4 heartbeat warning %d", 1)
		logger.Errorf("4 proposal error %d", 2)

		entries := base.entries()
		require.Len(t, entries, 5)
		expected := []struct {
			level     string
			raftEvent string
		}{
			{level: "INFO", raftEvent: "leader_change"},
			{level: "INFO", raftEvent: "snapshot"},
			{level: "INFO", raftEvent: "proposal"},
			{level: "WARN", raftEvent: "heartbeat"},
			{level: "ERROR", raftEvent: "proposal"},
		}
		for i, exp := range expected {
			require.Equal(t, exp.level, entries[i].level)
			ev, ok := entries[i].field("event")
			require.True(t, ok)
			require.Equal(t, "raft.log", ev.Value)
			re, ok := entries[i].field("raftEvent")
			require.True(t, ok)
			require.Equal(t, exp.raftEvent, re.Value)
		}

		nopLogger := NewRaftLogger(NewNop(), RaftScope("slot"), NodeID(1), SlotID(5))
		allocsDebugf := testing.AllocsPerRun(200, func() {
			nopLogger.Debugf("%x [logterm: %d, index: %d] sent MsgHeartbeat to %x", 1, 2, 100, 3)
			nopLogger.Debug("raft debug step", 1, 2)
		})
		require.Equal(t, 0.0, allocsDebugf, "Debug/Debugf on disabled debug logger must allocate 0 objects/op")
	})

	t.Run("enabled_debug_preserves_all_classifications", func(t *testing.T) {
		rec := newRecordingRaftLogger("cluster.slot")
		logger := NewRaftLogger(rec, RaftScope("slot"))

		cases := []struct {
			fn        func()
			wantLevel string
			wantEvent string
		}{
			{fn: func() { logger.Debugf("1 sent MsgReadIndex") }, wantLevel: "DEBUG", wantEvent: "read_index"},
			{fn: func() { logger.Infof("1 sent MsgReadIndex") }, wantLevel: "DEBUG", wantEvent: "read_index"},
			{fn: func() { logger.Infof("1 probe peer 2") }, wantLevel: "DEBUG", wantEvent: "probe"},
			{fn: func() { logger.Infof("1 snapshot applied") }, wantLevel: "INFO", wantEvent: "snapshot"},
			{fn: func() { logger.Infof("1 proposal dropped") }, wantLevel: "INFO", wantEvent: "proposal"},
		}
		for i, tc := range cases {
			tc.fn()
			entries := rec.entries()
			require.Len(t, entries, i+1)
			require.Equal(t, tc.wantLevel, entries[i].level)
			re, ok := entries[i].field("raftEvent")
			require.True(t, ok)
			require.Equal(t, tc.wantEvent, re.Value)
		}
	})
}
