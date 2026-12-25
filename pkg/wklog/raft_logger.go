package wklog

import (
	"fmt"
	"strings"
)

type raftLogLevel uint8

const (
	raftLogLevelDebug raftLogLevel = iota + 1
	raftLogLevelInfo
	raftLogLevelWarn
	raftLogLevelError
)

var (
	raftBaseEventField    = Event("raft.log")
	raftEventLeaderChange = RaftEvent("leader_change")
	raftEventCampaign     = RaftEvent("campaign")
	raftEventHeartbeat    = RaftEvent("heartbeat")
	raftEventConfigChange = RaftEvent("config_change")
	raftEventSnapshot     = RaftEvent("snapshot")
	raftEventProposal     = RaftEvent("proposal")
	raftEventReadIndex    = RaftEvent("read_index")
	raftEventProbe        = RaftEvent("probe")
	raftEventGeneral      = RaftEvent("general")
)

type RaftLogger struct {
	logger Logger
}

func NewRaftLogger(logger Logger, fields ...Field) *RaftLogger {
	if logger == nil {
		logger = NewNop()
	}
	if len(fields) > 0 {
		logger = logger.With(fields...)
	}
	return &RaftLogger{logger: logger}
}

func (l *RaftLogger) Debug(v ...interface{}) {
	if !DebugEnabled(l.logger) {
		return
	}
	l.log(renderRaftArgs(v...), raftLogLevelDebug)
}

func (l *RaftLogger) Debugf(format string, v ...interface{}) {
	if !DebugEnabled(l.logger) {
		return
	}
	l.log(fmt.Sprintf(format, v...), raftLogLevelDebug)
}

func (l *RaftLogger) Error(v ...interface{}) {
	l.log(renderRaftArgs(v...), raftLogLevelError)
}

func (l *RaftLogger) Errorf(format string, v ...interface{}) {
	l.log(fmt.Sprintf(format, v...), raftLogLevelError)
}

func (l *RaftLogger) Info(v ...interface{}) {
	l.log(renderRaftArgs(v...), raftLogLevelInfo)
}

func (l *RaftLogger) Infof(format string, v ...interface{}) {
	l.log(fmt.Sprintf(format, v...), raftLogLevelInfo)
}

func (l *RaftLogger) Warning(v ...interface{}) {
	l.log(renderRaftArgs(v...), raftLogLevelWarn)
}

func (l *RaftLogger) Warningf(format string, v ...interface{}) {
	l.log(fmt.Sprintf(format, v...), raftLogLevelWarn)
}

func (l *RaftLogger) Fatal(v ...interface{}) {
	msg := renderRaftArgs(v...)
	l.logger.Fatal(msg, Event("raft.log"))
	panic(msg)
}

func (l *RaftLogger) Fatalf(format string, v ...interface{}) {
	msg := fmt.Sprintf(format, v...)
	l.logger.Fatal(msg, Event("raft.log"))
	panic(msg)
}

func (l *RaftLogger) Panic(v ...interface{}) {
	msg := renderRaftArgs(v...)
	l.logger.Error(msg, Event("raft.log"))
	panic(msg)
}

func (l *RaftLogger) Panicf(format string, v ...interface{}) {
	msg := fmt.Sprintf(format, v...)
	l.logger.Error(msg, Event("raft.log"))
	panic(msg)
}

func (l *RaftLogger) log(msg string, level raftLogLevel) {
	eventField, effectiveLevel := classifyRaftLogField(msg, level)
	if effectiveLevel == raftLogLevelDebug && !DebugEnabled(l.logger) {
		return
	}
	switch effectiveLevel {
	case raftLogLevelDebug:
		l.logger.Debug(msg, raftBaseEventField, eventField)
	case raftLogLevelWarn:
		l.logger.Warn(msg, raftBaseEventField, eventField)
	case raftLogLevelError:
		l.logger.Error(msg, raftBaseEventField, eventField)
	default:
		l.logger.Info(msg, raftBaseEventField, eventField)
	}
}

func renderRaftArgs(v ...interface{}) string {
	if len(v) == 0 {
		return ""
	}
	return strings.TrimSpace(fmt.Sprintln(v...))
}

func classifyRaftLog(msg string, level raftLogLevel) (string, raftLogLevel) {
	field, effective := classifyRaftLogField(msg, level)
	s, _ := field.Value.(string)
	return s, effective
}

func classifyRaftLogField(msg string, level raftLogLevel) (Field, raftLogLevel) {
	lower := strings.ToLower(strings.TrimSpace(msg))
	switch {
	case containsAny(lower, "became leader", "leader changed", "lost leader", "leader lost"):
		return raftEventLeaderChange, level
	case containsAny(lower, "starting a new election", "became candidate", "campaign"):
		return raftEventCampaign, demoteRaftInfo(level)
	case containsAny(lower, "msgheartbeat", "heartbeat"):
		if level == raftLogLevelInfo {
			return raftEventHeartbeat, raftLogLevelDebug
		}
		return raftEventHeartbeat, level
	case containsAny(lower, "switched to configuration", "confchange", "configuration voters"):
		return raftEventConfigChange, demoteRaftInfo(level)
	case containsAny(lower, "snapshot"):
		return raftEventSnapshot, level
	case containsAny(lower, "msgprop", "proposal"):
		return raftEventProposal, level
	case containsAny(lower, "readindex", "read index", "readonly"):
		if level == raftLogLevelInfo {
			return raftEventReadIndex, raftLogLevelDebug
		}
		return raftEventReadIndex, level
	case containsAny(lower, "probe"):
		if level == raftLogLevelInfo {
			return raftEventProbe, raftLogLevelDebug
		}
		return raftEventProbe, level
	default:
		return raftEventGeneral, demoteRaftInfo(level)
	}
}

func demoteRaftInfo(level raftLogLevel) raftLogLevel {
	if level == raftLogLevelInfo {
		return raftLogLevelDebug
	}
	return level
}

func containsAny(msg string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(msg, sub) {
			return true
		}
	}
	return false
}
