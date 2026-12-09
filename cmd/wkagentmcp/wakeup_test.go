package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/channelid"
	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	pkgjsonrpc "github.com/WuKongIM/WuKongIM/pkg/protocol/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestParseConfigActiveWakeupFailureModes(t *testing.T) {
	t.Run("claude channel rejected with http transport", func(t *testing.T) {
		_, err := parseConfig([]string{
			"--uid", "agent_coder",
			"--transport", "http",
			"--enable-claude-channel",
		}, nil, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "stdio") {
			t.Fatalf("expected stdio-only error for --enable-claude-channel with http, got %v", err)
		}
	})

	t.Run("watch rejects non-loopback mcp-listen", func(t *testing.T) {
		_, err := parseWatchConfig([]string{
			"--uid", "agent_coder",
			"--mcp-listen", "0.0.0.0:8787",
		}, nil, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "loopback") {
			t.Fatalf("expected loopback error for watch --mcp-listen, got %v", err)
		}
	})

	t.Run("watch rejects invalid max-concurrency", func(t *testing.T) {
		for _, val := range []string{"0", "-1", "33"} {
			_, err := parseWatchConfig([]string{
				"--uid", "agent_coder",
				"--max-concurrency", val,
			}, nil, io.Discard)
			if err == nil {
				t.Fatalf("expected error for --max-concurrency=%s, got nil", val)
			}
		}
	})

	t.Run("watch rejects non-positive exec-timeout", func(t *testing.T) {
		for _, val := range []string{"0s", "-5s"} {
			_, err := parseWatchConfig([]string{
				"--uid", "agent_coder",
				"--exec-timeout", val,
			}, nil, io.Discard)
			if err == nil {
				t.Fatalf("expected error for --exec-timeout=%s, got nil", val)
			}
		}
	})

	t.Run("watch requires uid", func(t *testing.T) {
		_, err := parseWatchConfig([]string{}, nil, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "uid") {
			t.Fatalf("expected missing uid error, got %v", err)
		}
	})

	t.Run("watch parses positional command after double-dash and mcp-listen", func(t *testing.T) {
		cfg, err := parseWatchConfig([]string{
			"--uid", "agent_coder",
			"--channel-id", "dev-room-42",
			"--mcp-listen", "127.0.0.1:0",
			"--max-concurrency", "2",
			"--exec-timeout", "30s",
			"--",
			"claude", "-p", "Handle {{channel_id}}: {{text}}",
		}, nil, io.Discard)
		if err != nil {
			t.Fatalf("unexpected parseWatchConfig error: %v", err)
		}
		if cfg.ExecCommand != "claude" {
			t.Fatalf("ExecCommand = %q, want claude", cfg.ExecCommand)
		}
		if len(cfg.ExecArgs) != 2 || cfg.ExecArgs[0] != "-p" {
			t.Fatalf("ExecArgs = %#v, want [-p ...]", cfg.ExecArgs)
		}
		if cfg.WatchMCPListen != "127.0.0.1:0" {
			t.Fatalf("WatchMCPListen = %q, want 127.0.0.1:0", cfg.WatchMCPListen)
		}
	})
}

func TestActiveWakeupFilteringAndThreadMatching(t *testing.T) {
	threadID, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelType: frame.ChannelTypeAgentGroup,
		ParentChannelID:   "dev-room-42",
		RootMessageID:     9001,
	})
	if err != nil {
		t.Fatalf("EncodeThreadChannel: %v", err)
	}
	otherThreadID, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelType: frame.ChannelTypeAgentGroup,
		ParentChannelID:   "other-room",
		RootMessageID:     9001,
	})
	if err != nil {
		t.Fatalf("EncodeThreadChannel: %v", err)
	}

	cases := []struct {
		name          string
		item          InboxItem
		selfUID       string
		channelFilter string
		includeSelf   bool
		want          bool
	}{
		{
			name:    "self recv suppressed by default",
			item:    InboxItem{Kind: "recv", ChannelID: "dev-room-42", FromUID: "agent_coder", Text: "my own reply"},
			selfUID: "agent_coder",
			want:    false,
		},
		{
			name:        "self recv allowed when includeSelf=true",
			item:        InboxItem{Kind: "recv", ChannelID: "dev-room-42", FromUID: "agent_coder", Text: "my own reply"},
			selfUID:     "agent_coder",
			includeSelf: true,
			want:        true,
		},
		{
			name:    "stream.delta suppressed",
			item:    InboxItem{Kind: "event", EventType: "stream.delta", ChannelID: "dev-room-42", FromUID: "agent_planner"},
			selfUID: "agent_coder",
			want:    false,
		},
		{
			name:    "stream.open suppressed",
			item:    InboxItem{Kind: "event", EventType: "stream.open", ChannelID: "dev-room-42", FromUID: "agent_planner"},
			selfUID: "agent_coder",
			want:    false,
		},
		{
			name:    "stream.finish triggers",
			item:    InboxItem{Kind: "event", EventType: "stream.finish", ChannelID: "dev-room-42", FromUID: "agent_planner"},
			selfUID: "agent_coder",
			want:    true,
		},
		{
			name:          "parent channel filter matches derived thread",
			item:          InboxItem{Kind: "recv", ChannelID: threadID, ChannelType: int(frame.ChannelTypeThread), FromUID: "alice"},
			selfUID:       "agent_coder",
			channelFilter: "dev-room-42",
			want:          true,
		},
		{
			name:          "parent channel filter rejects unrelated room thread",
			item:          InboxItem{Kind: "recv", ChannelID: otherThreadID, ChannelType: int(frame.ChannelTypeThread), FromUID: "alice"},
			selfUID:       "agent_coder",
			channelFilter: "dev-room-42",
			want:          false,
		},
		{
			name:          "exact thread filter rejects parent room",
			item:          InboxItem{Kind: "recv", ChannelID: "dev-room-42", ChannelType: int(frame.ChannelTypeAgentGroup), FromUID: "alice"},
			selfUID:       "agent_coder",
			channelFilter: threadID,
			want:          false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := shouldTriggerActiveWakeup(tc.item, tc.selfUID, tc.channelFilter, tc.includeSelf)
			if got != tc.want {
				t.Fatalf("shouldTriggerActiveWakeup = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestExpandWatchTemplateSinglePassNoDoubleExpansion(t *testing.T) {
	item := InboxItem{
		Kind:        "recv",
		ChannelID:   "dev-room-42",
		ChannelType: int(frame.ChannelTypeAgentGroup),
		FromUID:     "alice",
		MessageID:   "9007199254740993123",
		MessageSeq:  42,
		Text:        "literal {{mcp_url}} and $(touch /tmp/should_not_run)",
		AgentRouting: &pkgjsonrpc.AgentRoutingParams{
			TraceID:        "tr-1",
			CausationMsgID: "9007199254740993000",
			HopDepth:       2,
		},
	}
	vars := buildWatchTemplateVars(item, "agent_coder", "http://127.0.0.1:8787/mcp")
	got := expandWatchTemplate("{{from_uid}}|{{message_id}}|{{text}}|{{mcp_url}}", vars)
	want := "alice|9007199254740993123|literal {{mcp_url}} and $(touch /tmp/should_not_run)|http://127.0.0.1:8787/mcp"
	if got != want {
		t.Fatalf("expandWatchTemplate:\n got: %q\nwant: %q", got, want)
	}
}

func TestBuildClaudeChannelPayloadMetaKeysAndSnowflakePrecision(t *testing.T) {
	threadID, err := channelid.EncodeThreadChannel(channelid.ThreadChannel{
		ParentChannelType: frame.ChannelTypeAgentGroup,
		ParentChannelID:   "dev-room-42",
		RootMessageID:     9007199254740993111,
	})
	if err != nil {
		t.Fatalf("EncodeThreadChannel: %v", err)
	}
	item := InboxItem{
		Kind:        "event",
		EventType:   "stream.finish",
		EventID:     "evt-1",
		ChannelID:   threadID,
		ChannelType: int(frame.ChannelTypeThread),
		FromUID:     "agent_planner",
		MessageID:   "9007199254740993999",
		MessageSeq:  7,
		ClientMsgNo: "cmn-7",
		Text:        "Final plan ready.",
		AgentRouting: &pkgjsonrpc.AgentRoutingParams{
			WakeUIDs:       []string{"agent_coder"},
			TraceID:        "tr-stream-1",
			CausationMsgID: "9007199254740993111",
			HopDepth:       2,
		},
	}

	content, meta := buildClaudeChannelNotification(item)
	if content != "Final plan ready." {
		t.Fatalf("content = %q, want Final plan ready.", content)
	}
	validKey := regexp.MustCompile(`^[a-zA-Z0-9_]+$`)
	for k, v := range meta {
		if !validKey.MatchString(k) {
			t.Fatalf("meta key %q violates Claude Channel [a-zA-Z0-9_] rule", k)
		}
		if v == "" {
			t.Fatalf("meta key %q has empty value", k)
		}
	}
	if meta["message_id"] != "9007199254740993999" {
		t.Fatalf("meta message_id = %q, want exact 63-bit Snowflake", meta["message_id"])
	}
	if meta["parent_channel_id"] != "dev-room-42" || meta["thread_root_message_id"] != "9007199254740993111" {
		t.Fatalf("expected parsed thread metadata, got %+v", meta)
	}
	if meta["event_type"] != "stream.finish" || meta["trace_id"] != "tr-stream-1" {
		t.Fatalf("unexpected event/trace metadata: %+v", meta)
	}
}

func TestHandleEventExtractsSnowflakeAndStreamFinishText(t *testing.T) {
	ws := NewWSAgentSession(Config{
		UID:       "agent_coder",
		InboxSize: 16,
	}, nil, io.Discard)
	sub, unsub := ws.Subscribe(8)
	defer unsub()

	raw := `{
		"id": "evt-finish-1",
		"type": "stream.finish",
		"timestamp": 1700000000,
		"data": "{\"channel_id\":\"dev-room-42\",\"channel_type\":12,\"from_uid\":\"agent_planner\",\"client_msg_no\":\"cmn-1\",\"message_id\":9007199254740993888,\"message_seq\":11,\"event_type\":\"stream.finish\",\"event_id\":\"evt-finish-1\",\"payload\":{\"snapshot\":{\"kind\":\"text\",\"text\":\"All checks passed.\"}}}"
	}`
	ws.handleEvent(json.RawMessage(raw))

	select {
	case got := <-sub:
		if got.MessageID != "9007199254740993888" {
			t.Fatalf("MessageID = %q, want exact 9007199254740993888", got.MessageID)
		}
		if got.MessageSeq != 11 {
			t.Fatalf("MessageSeq = %d, want 11", got.MessageSeq)
		}
		if got.ChannelType != 12 {
			t.Fatalf("ChannelType = %d, want 12", got.ChannelType)
		}
		if got.Text != "All checks passed." {
			t.Fatalf("Text = %q, want All checks passed.", got.Text)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for subscriber item")
	}
}

func TestWatchDispatcherPerChannelSerializationAndTimeoutIsolation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu              sync.Mutex
		inFlightPerChan = map[string]int{}
		maxGlobal       int32
		curGlobal       int32
		overlapDetected bool
		order           []string
		doneWg          sync.WaitGroup
	)
	doneWg.Add(4)

	dispatcher := newWatchDispatcher(2, 16, 120*time.Millisecond, io.Discard, func(runCtx context.Context, item InboxItem) error {
		defer doneWg.Done()
		g := atomic.AddInt32(&curGlobal, 1)
		for {
			prev := atomic.LoadInt32(&maxGlobal)
			if g <= prev || atomic.CompareAndSwapInt32(&maxGlobal, prev, g) {
				break
			}
		}
		defer atomic.AddInt32(&curGlobal, -1)

		mu.Lock()
		inFlightPerChan[item.ChannelID]++
		if inFlightPerChan[item.ChannelID] > 1 {
			overlapDetected = true
		}
		mu.Unlock()
		defer func() {
			mu.Lock()
			inFlightPerChan[item.ChannelID]--
			mu.Unlock()
		}()

		if item.MessageID == "hang-1" {
			<-runCtx.Done()
			mu.Lock()
			order = append(order, "timeout:"+item.MessageID)
			mu.Unlock()
			return runCtx.Err()
		}

		time.Sleep(35 * time.Millisecond)
		mu.Lock()
		order = append(order, item.ChannelID+":"+item.MessageID)
		mu.Unlock()
		return nil
	})

	// Enqueue: room-a gets a hanging job followed by a normal job; room-b gets two rapid jobs.
	dispatcher.Enqueue(ctx, InboxItem{ChannelID: "room-a", MessageID: "hang-1"})
	dispatcher.Enqueue(ctx, InboxItem{ChannelID: "room-a", MessageID: "after-hang"})
	dispatcher.Enqueue(ctx, InboxItem{ChannelID: "room-b", MessageID: "b-1"})
	dispatcher.Enqueue(ctx, InboxItem{ChannelID: "room-b", MessageID: "b-2"})

	finished := make(chan struct{})
	go func() {
		doneWg.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("watch dispatcher hung instead of timing out stuck handler")
	}
	dispatcher.Wait()

	if overlapDetected {
		t.Fatal("detected concurrent handler execution on the same channel_id")
	}
	if atomic.LoadInt32(&maxGlobal) > 2 {
		t.Fatalf("global concurrency exceeded cap 2: got %d", maxGlobal)
	}
	mu.Lock()
	defer mu.Unlock()
	idxHang, idxAfter, idxB1, idxB2 := -1, -1, -1, -1
	for i, s := range order {
		switch s {
		case "timeout:hang-1":
			idxHang = i
		case "room-a:after-hang":
			idxAfter = i
		case "room-b:b-1":
			idxB1 = i
		case "room-b:b-2":
			idxB2 = i
		}
	}
	if idxHang < 0 || idxAfter < 0 || idxHang >= idxAfter {
		t.Fatalf("expected room-a hang to time out before after-hang ran; order=%v", order)
	}
	if idxB1 < 0 || idxB2 < 0 || idxB1 >= idxB2 {
		t.Fatalf("expected room-b messages in strict FIFO order; order=%v", order)
	}
}

func TestClaudeChannelTransportWaitsForInitializedBeforePushing(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ws := NewWSAgentSession(Config{
		UID:       "agent_coder",
		InboxSize: 16,
	}, nil, io.Discard)
	sub, unsub := ws.Subscribe(16)
	defer unsub()

	clientToServerR, clientToServerW := io.Pipe()
	serverToClientR, serverToClientW := io.Pipe()
	defer func() {
		_ = clientToServerW.Close()
		_ = serverToClientR.Close()
	}()

	channelTransport := newClaudeChannelTransport(&mcp.IOTransport{
		Reader: clientToServerR,
		Writer: serverToClientW,
	})
	initializedCh := make(chan struct{})
	var initOnce sync.Once
	server := NewMCPServer(Config{
		UID:                 "agent_coder",
		EnableClaudeChannel: true,
	}, nil, ws, func() {
		initOnce.Do(func() { close(initializedCh) })
	})

	// Push an inbound message BEFORE MCP initialize completes — it MUST NOT be emitted early!
	ws.pushInbox(InboxItem{
		Kind:        "recv",
		ChannelID:   "dev-room-42",
		ChannelType: 12,
		FromUID:     "alice",
		MessageID:   "1001",
		MessageSeq:  1,
		Text:        "hello before init",
	})

	pusherDone := make(chan struct{})
	go func() {
		defer close(pusherDone)
		runClaudeChannelPusher(ctx, initializedCh, sub, channelTransport, "agent_coder", "", false, io.Discard)
	}()

	srvErrCh := make(chan error, 1)
	go func() {
		srvErrCh <- server.Run(ctx, channelTransport)
	}()

	type rawLine struct {
		ID     json.RawMessage `json:"id,omitempty"`
		Method string          `json:"method,omitempty"`
		Params json.RawMessage `json:"params,omitempty"`
		Result json.RawMessage `json:"result,omitempty"`
		Error  json.RawMessage `json:"error,omitempty"`
	}
	outCh := make(chan rawLine, 16)
	go func() {
		sc := bufio.NewScanner(serverToClientR)
		for sc.Scan() {
			var f rawLine
			if json.Unmarshal(sc.Bytes(), &f) == nil {
				outCh <- f
			}
		}
		close(outCh)
	}()

	// Send MCP initialize request over real newline-delimited JSON-RPC stdio framing.
	initReq, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "test-claude", "version": "1.0.0"},
		},
	})
	if err != nil {
		t.Fatalf("marshal initialize: %v", err)
	}
	if _, err := clientToServerW.Write(append(initReq, '\n')); err != nil {
		t.Fatalf("write initialize: %v", err)
	}

	// First outbound frame MUST be the initialize response (NOT a premature channel notification!),
	// and MUST advertise experimental["claude/channel"].
	select {
	case msg := <-outCh:
		if msg.Method != "" || len(msg.Result) == 0 {
			t.Fatalf("first outbound message must be initialize Response, got %+v", msg)
		}
		var result map[string]any
		if err := json.Unmarshal(msg.Result, &result); err != nil {
			t.Fatalf("unmarshal initialize result: %v", err)
		}
		caps, _ := result["capabilities"].(map[string]any)
		exp, _ := caps["experimental"].(map[string]any)
		if _, has := exp["claude/channel"]; !has {
			t.Fatalf("initialize capabilities missing experimental.claude/channel: %s", string(msg.Result))
		}
	case err := <-srvErrCh:
		t.Fatalf("server exited early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for initialize response")
	}

	// Complete MCP handshake with notifications/initialized.
	initedReq := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized","params":{}}` + "\n")
	if _, err := clientToServerW.Write(initedReq); err != nil {
		t.Fatalf("write initialized: %v", err)
	}

	// Now the queued message MUST be pushed as notifications/claude/channel!
	select {
	case msg := <-outCh:
		if len(msg.ID) != 0 {
			t.Fatalf("expected JSON-RPC notification (no id), got id=%s", string(msg.ID))
		}
		if msg.Method != claudeChannelNotificationMethod {
			t.Fatalf("method = %q, want %q", msg.Method, claudeChannelNotificationMethod)
		}
		var params struct {
			Content string            `json:"content"`
			Meta    map[string]string `json:"meta"`
		}
		if err := json.Unmarshal(msg.Params, &params); err != nil {
			t.Fatalf("unmarshal notification params: %v", err)
		}
		if params.Content != "hello before init" || params.Meta["channel_id"] != "dev-room-42" || params.Meta["message_id"] != "1001" {
			t.Fatalf("unexpected notification params: %+v", params)
		}
	case err := <-srvErrCh:
		t.Fatalf("server exited early: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for notifications/claude/channel push")
	}

	cancel()
	_ = clientToServerW.Close()
	_ = serverToClientR.Close()
	<-pusherDone
	<-srvErrCh
}

func TestWatchJSONLOutputWriter(t *testing.T) {
	var buf bytes.Buffer
	err := writeWatchJSONL(&buf, InboxItem{
		Kind:        "recv",
		ChannelID:   "dev-room-42",
		ChannelType: 12,
		FromUID:     "alice",
		MessageID:   "9001",
		Text:        "hello jsonl",
	})
	if err != nil {
		t.Fatalf("writeWatchJSONL: %v", err)
	}
	var decoded InboxItem
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &decoded); err != nil {
		t.Fatalf("invalid JSONL output: %v (raw=%q)", err, buf.String())
	}
	if decoded.ChannelID != "dev-room-42" || decoded.MessageID != "9001" || decoded.Text != "hello jsonl" {
		t.Fatalf("unexpected decoded JSONL item: %+v", decoded)
	}
	// Ensure trailing newline for streaming parsers.
	if !strings.HasSuffix(buf.String(), "\n") {
		t.Fatalf("expected trailing newline in JSONL output")
	}
}

func TestWatchEnvContainsEventFieldsAndMCPURL(t *testing.T) {
	env := buildWatchCommandEnv(os.Environ(), InboxItem{
		Kind:        "recv",
		ChannelID:   "dev-room-42",
		ChannelType: 12,
		FromUID:     "alice",
		MessageID:   "9001",
		MessageSeq:  3,
		Text:        "fix rate limit",
		AgentRouting: &pkgjsonrpc.AgentRoutingParams{
			TraceID:        "tr-42",
			CausationMsgID: "8999",
			HopDepth:       1,
		},
	}, []byte(`{"kind":"recv"}`), "agent_coder", "http://127.0.0.1:8787/mcp")

	envMap := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			envMap[k] = v
		}
	}
	for k, want := range map[string]string{
		"WK_AGENT_UID":        "agent_coder",
		"WK_EVENT_KIND":       "recv",
		"WK_CHANNEL_ID":       "dev-room-42",
		"WK_CHANNEL_TYPE":     "12",
		"WK_FROM_UID":         "alice",
		"WK_MESSAGE_ID":       "9001",
		"WK_MESSAGE_SEQ":      "3",
		"WK_TRACE_ID":         "tr-42",
		"WK_CAUSATION_MSG_ID": "8999",
		"WK_HOP_DEPTH":        "1",
		"WK_TEXT":             "fix rate limit",
		"WK_MCP_URL":          "http://127.0.0.1:8787/mcp",
		"WK_EVENT_JSON":       `{"kind":"recv"}`,
	} {
		if envMap[k] != want {
			t.Fatalf("env[%s] = %q, want %q", k, envMap[k], want)
		}
	}
}
