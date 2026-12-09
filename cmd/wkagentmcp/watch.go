package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
)

// buildWatchTemplateVars computes single-pass placeholder variables for watch command arguments.
func buildWatchTemplateVars(item InboxItem, selfUID, mcpURL string) map[string]string {
	parentChannelID := item.ChannelID
	threadRootMsgID := ""
	if parsed, err := channelid.DecodeThreadChannel(item.ChannelID); err == nil {
		parentChannelID = parsed.ParentChannelID
		threadRootMsgID = strconv.FormatUint(parsed.RootMessageID, 10)
	}
	traceID := ""
	causationMsgID := ""
	hopDepth := "0"
	if item.AgentRouting != nil {
		traceID = item.AgentRouting.TraceID
		causationMsgID = item.AgentRouting.CausationMsgID
		hopDepth = strconv.Itoa(int(item.AgentRouting.HopDepth))
	}
	return map[string]string{
		"{{uid}}":                    selfUID,
		"{{kind}}":                   item.Kind,
		"{{event_type}}":             item.EventType,
		"{{channel_id}}":             item.ChannelID,
		"{{channel_type}}":           strconv.Itoa(item.ChannelType),
		"{{parent_channel_id}}":      parentChannelID,
		"{{thread_root_message_id}}": threadRootMsgID,
		"{{from_uid}}":               item.FromUID,
		"{{message_id}}":             item.MessageID,
		"{{message_seq}}":            strconv.FormatUint(item.MessageSeq, 10),
		"{{client_msg_no}}":          item.ClientMsgNo,
		"{{trace_id}}":               traceID,
		"{{causation_msg_id}}":       causationMsgID,
		"{{hop_depth}}":              hopDepth,
		"{{text}}":                   extractItemDisplayContent(item),
		"{{mcp_url}}":                mcpURL,
	}
}

// expandWatchTemplate expands {{...}} placeholders in a single pass so literal placeholders
// inside untrusted message text are never double-expanded.
func expandWatchTemplate(tmpl string, vars map[string]string) string {
	pairs := make([]string, 0, len(vars)*2)
	for k, v := range vars {
		pairs = append(pairs, k, v)
	}
	return strings.NewReplacer(pairs...).Replace(tmpl)
}

// buildWatchCommandEnv appends structured WK_* event variables to the inherited process environment.
func buildWatchCommandEnv(baseEnv []string, item InboxItem, eventJSON []byte, selfUID, mcpURL string) []string {
	parentChannelID := item.ChannelID
	threadRootMsgID := ""
	if parsed, err := channelid.DecodeThreadChannel(item.ChannelID); err == nil {
		parentChannelID = parsed.ParentChannelID
		threadRootMsgID = strconv.FormatUint(parsed.RootMessageID, 10)
	}
	traceID := ""
	causationMsgID := ""
	hopDepth := "0"
	if item.AgentRouting != nil {
		traceID = item.AgentRouting.TraceID
		causationMsgID = item.AgentRouting.CausationMsgID
		hopDepth = strconv.Itoa(int(item.AgentRouting.HopDepth))
	}
	out := make([]string, 0, len(baseEnv)+16)
	out = append(out, baseEnv...)
	out = append(out,
		"WK_AGENT_UID="+selfUID,
		"WK_EVENT_KIND="+item.Kind,
		"WK_EVENT_TYPE="+item.EventType,
		"WK_CHANNEL_ID="+item.ChannelID,
		"WK_CHANNEL_TYPE="+strconv.Itoa(item.ChannelType),
		"WK_PARENT_CHANNEL_ID="+parentChannelID,
		"WK_THREAD_ROOT_MESSAGE_ID="+threadRootMsgID,
		"WK_FROM_UID="+item.FromUID,
		"WK_MESSAGE_ID="+item.MessageID,
		"WK_MESSAGE_SEQ="+strconv.FormatUint(item.MessageSeq, 10),
		"WK_CLIENT_MSG_NO="+item.ClientMsgNo,
		"WK_TRACE_ID="+traceID,
		"WK_CAUSATION_MSG_ID="+causationMsgID,
		"WK_HOP_DEPTH="+hopDepth,
		"WK_TEXT="+extractItemDisplayContent(item),
		"WK_MCP_URL="+mcpURL,
		"WK_EVENT_JSON="+string(eventJSON),
	)
	return out
}

// writeWatchJSONL writes a single InboxItem as one compact JSON line terminated by '\n'.
func writeWatchJSONL(w io.Writer, item InboxItem) error {
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	_, err = w.Write(append(raw, '\n'))
	return err
}

// watchDispatcher executes wakeup handlers with strict per-channel FIFO serialization,
// a bounded global concurrency semaphore, bounded per-channel queues, and per-run timeouts.
type watchDispatcher struct {
	sem         chan struct{}
	queueCap    int
	execTimeout time.Duration
	stderr      io.Writer
	handler     func(context.Context, InboxItem) error

	mu      sync.Mutex
	queues  map[string][]InboxItem
	running map[string]bool
	wg      sync.WaitGroup
}

func newWatchDispatcher(
	maxConcurrency int,
	queueCap int,
	execTimeout time.Duration,
	stderr io.Writer,
	handler func(context.Context, InboxItem) error,
) *watchDispatcher {
	if maxConcurrency < 1 {
		maxConcurrency = 1
	}
	if queueCap < 1 {
		queueCap = defaultInboxSize
	}
	return &watchDispatcher{
		sem:         make(chan struct{}, maxConcurrency),
		queueCap:    queueCap,
		execTimeout: execTimeout,
		stderr:      stderr,
		handler:     handler,
		queues:      make(map[string][]InboxItem),
		running:     make(map[string]bool),
	}
}

// Enqueue appends an item to its channel's serial queue and starts a channel drain worker if idle.
func (d *watchDispatcher) Enqueue(ctx context.Context, item InboxItem) {
	key := item.ChannelID
	if key == "" {
		key = "_default"
	}

	d.mu.Lock()
	q := d.queues[key]
	if len(q) >= d.queueCap {
		copy(q, q[1:])
		q[len(q)-1] = item
		if d.stderr != nil {
			_, _ = fmt.Fprintf(d.stderr, "wkagentmcp watch: queue full for channel %q, dropped oldest event\n", key)
		}
	} else {
		q = append(q, item)
	}
	d.queues[key] = q
	if !d.running[key] {
		d.running[key] = true
		d.wg.Add(1)
		go d.drainChannel(ctx, key)
	}
	d.mu.Unlock()
}

func (d *watchDispatcher) drainChannel(ctx context.Context, key string) {
	defer d.wg.Done()
	for {
		d.mu.Lock()
		q := d.queues[key]
		if len(q) == 0 || ctx.Err() != nil {
			delete(d.queues, key)
			delete(d.running, key)
			d.mu.Unlock()
			return
		}
		item := q[0]
		if len(q) == 1 {
			delete(d.queues, key)
		} else {
			d.queues[key] = q[1:]
		}
		d.mu.Unlock()

		// Acquire global concurrency slot (respecting shutdown cancellation).
		select {
		case d.sem <- struct{}{}:
		case <-ctx.Done():
			d.mu.Lock()
			delete(d.queues, key)
			delete(d.running, key)
			d.mu.Unlock()
			return
		}

		runCtx, cancel := context.WithTimeout(ctx, d.execTimeout)
		err := d.handler(runCtx, item)
		cancel()
		<-d.sem

		if err != nil && ctx.Err() == nil && d.stderr != nil {
			_, _ = fmt.Fprintf(d.stderr, "wkagentmcp watch: handler failed for channel=%q msg=%q: %v\n", item.ChannelID, item.MessageID, err)
		}
	}
}

// Wait blocks until all active channel drain workers finish.
func (d *watchDispatcher) Wait() {
	d.wg.Wait()
}

func runWatch(ctx context.Context, cfg Config, stdout, stderr io.Writer) int {
	watchCtx, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()

	api := NewProductAPIClient(cfg.APIURL, cfg.APIToken, cfg.RequestTimeout)
	ws := NewWSAgentSession(cfg, api, stderr)
	sub, unsub := ws.Subscribe(max(cfg.InboxSize, defaultInboxSize))
	defer unsub()

	if err := ws.Start(watchCtx); err != nil {
		if stderr != nil {
			_, _ = fmt.Fprintf(stderr, "wkagentmcp watch: startup failed: %v\n", err)
		}
		return 1
	}
	defer ws.Close()

	mcpURL := ""
	var mcpErrCh chan error
	if cfg.WatchMCPListen != "" {
		ln, err := net.Listen("tcp", cfg.WatchMCPListen)
		if err != nil {
			if stderr != nil {
				_, _ = fmt.Fprintf(stderr, "wkagentmcp watch: listen mcp %s: %v\n", cfg.WatchMCPListen, err)
			}
			return 1
		}
		mcpURL = fmt.Sprintf("http://%s/mcp", ln.Addr().String())
		mcpServer := NewMCPServer(cfg, api, ws, nil)
		mcpErrCh = make(chan error, 1)
		go func() {
			mcpErrCh <- serveStreamableHTTP(watchCtx, ln, mcpServer, ws, stderr)
		}()
	}

	var stdoutMu sync.Mutex
	dispatcher := newWatchDispatcher(cfg.MaxConcurrency, cfg.InboxSize, cfg.ExecTimeout, stderr, func(runCtx context.Context, item InboxItem) error {
		if cfg.ExecCommand == "" {
			stdoutMu.Lock()
			defer stdoutMu.Unlock()
			return writeWatchJSONL(stdout, item)
		}
		return execWatchHandler(runCtx, cfg, item, mcpURL, stdout, stderr)
	})

	if stderr != nil {
		mode := "jsonl"
		if cfg.ExecCommand != "" {
			mode = "exec:" + cfg.ExecCommand
		}
		_, _ = fmt.Fprintf(stderr, "wkagentmcp watch: listening as uid=%q mode=%s mcp_url=%q\n", cfg.UID, mode, mcpURL)
	}

	exitCode := 0
	mcpStopped := false
loop:
	for {
		select {
		case <-watchCtx.Done():
			break loop
		case <-ws.Kicked():
			if stderr != nil {
				_, _ = fmt.Fprintf(stderr, "wkagentmcp watch: disconnected by server kick\n")
			}
			exitCode = 1
			break loop
		case err := <-mcpErrCh:
			mcpStopped = true
			if err != nil && !errors.Is(err, context.Canceled) {
				if stderr != nil {
					_, _ = fmt.Fprintf(stderr, "wkagentmcp watch: embedded mcp server stopped: %v\n", err)
				}
				exitCode = 1
			}
			break loop
		case item, ok := <-sub:
			if !ok {
				break loop
			}
			if !shouldTriggerActiveWakeup(item, cfg.UID, cfg.ChannelID, cfg.IncludeSelf) {
				continue
			}
			dispatcher.Enqueue(watchCtx, item)
		}
	}

	cancelWatch()
	dispatcher.Wait()
	if mcpErrCh != nil && !mcpStopped {
		<-mcpErrCh
	}
	return exitCode
}

func execWatchHandler(
	ctx context.Context,
	cfg Config,
	item InboxItem,
	mcpURL string,
	stdout io.Writer,
	stderr io.Writer,
) error {
	eventJSON, err := json.Marshal(item)
	if err != nil {
		return fmt.Errorf("marshal event json: %w", err)
	}
	vars := buildWatchTemplateVars(item, cfg.UID, mcpURL)
	args := make([]string, len(cfg.ExecArgs))
	for i, a := range cfg.ExecArgs {
		args[i] = expandWatchTemplate(a, vars)
	}

	cmd := exec.CommandContext(ctx, cfg.ExecCommand, args...)
	cmd.Stdin = bytes.NewReader(append(eventJSON, '\n'))
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = buildWatchCommandEnv(os.Environ(), item, eventJSON, cfg.UID, mcpURL)
	if err := cmd.Run(); err != nil {
		return err
	}
	return nil
}
