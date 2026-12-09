package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const claudeChannelNotificationMethod = "notifications/claude/channel"

// shouldTriggerActiveWakeup determines whether an inbound WebSocket item should trigger
// an active push (Claude Code channel notification or watch command execution).
func shouldTriggerActiveWakeup(item InboxItem, selfUID, channelFilter string, includeSelf bool) bool {
	if !includeSelf && selfUID != "" && item.FromUID != "" && item.FromUID == selfUID {
		return false
	}
	switch item.Kind {
	case "recv":
		// Always eligible unless filtered below.
	case "event":
		// Only terminal stream.finish handoffs trigger active wakeups; skip noisy deltas/open/close frames.
		if item.EventType != "stream.finish" {
			return false
		}
	default:
		return false
	}

	filter := strings.TrimSpace(channelFilter)
	if filter == "" {
		return true
	}
	if item.ChannelID == filter {
		return true
	}
	// When filtering by a parent AgentGroup channel_id, also match its derived Threads (t1/12/<root>/<parent>).
	if !channelid.IsThreadChannelID(filter) {
		if parsed, err := channelid.DecodeThreadChannel(item.ChannelID); err == nil && parsed.ParentChannelID == filter {
			return true
		}
	}
	return false
}

// extractItemDisplayContent produces the human-readable text content for an active wakeup item.
func extractItemDisplayContent(item InboxItem) string {
	if item.Text != "" {
		return item.Text
	}
	if item.Payload != nil {
		if b, err := json.Marshal(item.Payload); err == nil && len(b) > 0 && string(b) != "null" {
			return string(b)
		}
	}
	if item.EventData != nil {
		if b, err := json.Marshal(item.EventData); err == nil && len(b) > 0 && string(b) != "null" {
			return string(b)
		}
	}
	return "(empty message)"
}

// buildClaudeChannelNotification converts an InboxItem into the Claude Code Channels
// notification payload (content + strictly [a-zA-Z0-9_] string metadata attributes).
func buildClaudeChannelNotification(item InboxItem) (string, map[string]string) {
	content := extractItemDisplayContent(item)
	meta := make(map[string]string, 12)

	put := func(k, v string) {
		v = strings.TrimSpace(v)
		if v != "" {
			meta[k] = v
		}
	}

	put("kind", item.Kind)
	put("channel_id", item.ChannelID)
	if item.ChannelType > 0 {
		put("channel_type", strconv.Itoa(item.ChannelType))
	}
	if parsed, err := channelid.DecodeThreadChannel(item.ChannelID); err == nil {
		put("parent_channel_id", parsed.ParentChannelID)
		put("thread_root_message_id", strconv.FormatUint(parsed.RootMessageID, 10))
	}
	put("from_uid", item.FromUID)
	put("message_id", item.MessageID)
	if item.MessageSeq > 0 {
		put("message_seq", strconv.FormatUint(item.MessageSeq, 10))
	}
	put("client_msg_no", item.ClientMsgNo)
	put("event_type", item.EventType)
	put("event_id", item.EventID)
	if item.AgentRouting != nil {
		put("trace_id", item.AgentRouting.TraceID)
		put("causation_msg_id", item.AgentRouting.CausationMsgID)
		put("hop_depth", strconv.Itoa(int(item.AgentRouting.HopDepth)))
		if len(item.AgentRouting.WakeUIDs) > 0 {
			put("wake_uids", strings.Join(item.AgentRouting.WakeUIDs, ","))
		}
	}
	return content, meta
}

// claudeChannelTransport wraps an MCP Transport (typically StdioTransport) to expose
// concurrent JSON-RPC notification writes for notifications/claude/channel.
type claudeChannelTransport struct {
	inner mcp.Transport

	mu   sync.RWMutex
	conn mcp.Connection
}

func newClaudeChannelTransport(inner mcp.Transport) *claudeChannelTransport {
	return &claudeChannelTransport{inner: inner}
}

func (t *claudeChannelTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := t.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	t.conn = conn
	t.mu.Unlock()
	return conn, nil
}

// NotifyChannel pushes a Claude Code notifications/claude/channel JSON-RPC 2.0 notification.
func (t *claudeChannelTransport) NotifyChannel(ctx context.Context, content string, meta map[string]string) error {
	t.mu.RLock()
	conn := t.conn
	t.mu.RUnlock()
	if conn == nil {
		return errors.New("mcp connection not established")
	}
	params := struct {
		Content string            `json:"content"`
		Meta    map[string]string `json:"meta,omitempty"`
	}{
		Content: content,
		Meta:    meta,
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return err
	}
	return conn.Write(ctx, &jsonrpc.Request{
		Method: claudeChannelNotificationMethod,
		Params: raw,
	})
}

// runClaudeChannelPusher waits until the MCP handshake completes (notifications/initialized)
// and then pushes active WuKongIM wakeups over notifications/claude/channel.
func runClaudeChannelPusher(
	ctx context.Context,
	initializedCh <-chan struct{},
	sub <-chan InboxItem,
	transport *claudeChannelTransport,
	selfUID string,
	channelFilter string,
	includeSelf bool,
	stderr io.Writer,
) {
	select {
	case <-initializedCh:
	case <-ctx.Done():
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case item, ok := <-sub:
			if !ok {
				return
			}
			if !shouldTriggerActiveWakeup(item, selfUID, channelFilter, includeSelf) {
				continue
			}
			content, meta := buildClaudeChannelNotification(item)
			if err := transport.NotifyChannel(ctx, content, meta); err != nil {
				if ctx.Err() == nil && stderr != nil {
					_, _ = fmt.Fprintf(stderr, "wkagentmcp: claude channel push failed: %v\n", err)
				}
				return
			}
		}
	}
}
