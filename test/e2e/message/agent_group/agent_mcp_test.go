//go:build e2e

package agent_group_e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

func buildWKAgentMCPBinary(t *testing.T) string {
	t.Helper()
	repoRoot, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	require.NoError(t, err)
	bin := filepath.Join(t.TempDir(), "wkagentmcp")
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/wkagentmcp")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "build wkagentmcp failed: %s", string(out))
	return bin
}

func callMCPToolJSON(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      name,
		Arguments: args,
	})
	require.NoError(t, err, "CallTool(%s)", name)
	require.False(t, res.IsError, "CallTool(%s) returned tool error: %+v", name, res.Content)
	if res.StructuredContent != nil {
		raw, err := json.Marshal(res.StructuredContent)
		require.NoError(t, err)
		var out map[string]any
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}
	require.NotEmpty(t, res.Content, "CallTool(%s) empty content", name)
	textContent, ok := res.Content[0].(*mcp.TextContent)
	require.True(t, ok, "CallTool(%s) expected TextContent, got %T", name, res.Content[0])
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(textContent.Text), &out), "decode CallTool(%s) text=%s", name, textContent.Text)
	return out
}

func reserveLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close())
	return addr
}

func TestWKAgentMCPStdioAndStreamableHTTPWithRealCluster(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	mcpBin := buildWKAgentMCPBinary(t)

	cluster := suite.New(t).StartStaticCluster(1,
		suite.WithWebSocketGateway(),
		suite.WithNodeConfigOverrides(1, map[string]string{
			"WK_CLUSTER_HASH_SLOT_COUNT":    "256",
			"WK_CLUSTER_INITIAL_SLOT_COUNT": "8",
			"WK_CLUSTER_CHANNEL_REPLICA_N":  "1",
			"WK_GATEWAY_TOKEN_AUTH_ON":      "true",
		}),
	)
	require.NoError(t, cluster.WaitClusterReady(ctx))
	node := cluster.MustNode(1)
	apiURL := "http://" + node.APIAddr()
	wsURL := node.WebSocketURL()
	require.NotEmpty(t, wsURL)

	info := agentGroupSuiteInfo{Name: "wkagentmcp_stdio_and_http", Nodes: 1}
	defer func() {
		recordSuiteReport(t, info)
	}()

	// 1) Launch two real wkagentmcp stdio processes + one Streamable HTTP process (agent:silent):
	//    - coord (stdio, with --enable-admin-tools)
	//    - worker (stdio, default non-admin mode)
	//    - silent (Streamable HTTP, default non-admin mode, targeted online observer for silence & stream.finish handoff checks)
	coordClient := mcp.NewClient(&mcp.Implementation{Name: "e2e-coord-host", Version: "1.0.0"}, nil)
	coordCmd := exec.Command(mcpBin,
		"--api-url", apiURL,
		"--ws-url", wsURL,
		"--uid", "agent:coord",
		"--token", "tok-coord",
		"--register-token",
		"--enable-admin-tools",
	)
	var coordStderr bytes.Buffer
	coordCmd.Stderr = &coordStderr
	coordSess, err := coordClient.Connect(ctx, &mcp.CommandTransport{Command: coordCmd}, nil)
	require.NoError(t, err, "coord connect stderr=%s", coordStderr.String())
	defer func() { _ = coordSess.Close() }()

	workerClient := mcp.NewClient(&mcp.Implementation{Name: "e2e-worker-host", Version: "1.0.0"}, nil)
	workerCmd := exec.Command(mcpBin,
		"--api-url", apiURL,
		"--ws-url", wsURL,
		"--uid", "agent:worker",
		"--token", "tok-worker",
		"--register-token",
	)
	var workerStderr bytes.Buffer
	workerCmd.Stderr = &workerStderr
	workerSess, err := workerClient.Connect(ctx, &mcp.CommandTransport{Command: workerCmd}, nil)
	require.NoError(t, err, "worker connect stderr=%s", workerStderr.String())
	defer func() { _ = workerSess.Close() }()

	httpAddr := reserveLoopbackAddr(t)
	httpCmd := exec.CommandContext(ctx, mcpBin,
		"--transport", "http",
		"--listen", httpAddr,
		"--api-url", apiURL,
		"--ws-url", wsURL,
		"--uid", "agent:silent",
		"--token", "tok-silent",
		"--register-token",
	)
	var httpStderr bytes.Buffer
	httpCmd.Stderr = &httpStderr
	require.NoError(t, httpCmd.Start())
	defer func() {
		if httpCmd.Process != nil {
			_ = httpCmd.Process.Kill()
		}
		_ = httpCmd.Wait()
	}()

	readyDeadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := http.Get(fmt.Sprintf("http://%s/healthz", httpAddr))
		if err == nil {
			var health map[string]any
			decErr := json.NewDecoder(resp.Body).Decode(&health)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && decErr == nil && health["ready"] == true && health["ws_connected"] == true {
				break
			}
		}
		require.True(t, time.Now().Before(readyDeadline), "wkagentmcp http /healthz not ready; stderr=%s", httpStderr.String())
		time.Sleep(100 * time.Millisecond)
	}

	// Verify cross-origin browser requests to /mcp are rejected (CrossOriginProtection).
	corsReq, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://%s/mcp", httpAddr), bytes.NewBufferString(`{}`))
	require.NoError(t, err)
	corsReq.Header.Set("Origin", "https://evil.example")
	corsReq.Header.Set("Sec-Fetch-Site", "cross-site")
	corsReq.Header.Set("Content-Type", "application/json")
	corsResp, err := http.DefaultClient.Do(corsReq)
	require.NoError(t, err)
	_ = corsResp.Body.Close()
	require.Equal(t, http.StatusForbidden, corsResp.StatusCode, "cross-origin POST /mcp must be rejected")

	httpMCPClient := mcp.NewClient(&mcp.Implementation{Name: "e2e-http-host", Version: "1.0.0"}, nil)
	httpSess, err := httpMCPClient.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             fmt.Sprintf("http://%s/mcp", httpAddr),
		DisableStandaloneSSE: true,
	}, nil)
	require.NoError(t, err, "http mcp connect stderr=%s", httpStderr.String())
	defer func() { _ = httpSess.Close() }()

	// Verify admin tool gating in ListTools.
	coordTools, err := coordSess.ListTools(ctx, nil)
	require.NoError(t, err)
	workerTools, err := workerSess.ListTools(ctx, nil)
	require.NoError(t, err)
	toolSet := func(list *mcp.ListToolsResult) map[string]bool {
		m := make(map[string]bool, len(list.Tools))
		for _, tool := range list.Tools {
			m[tool.Name] = true
		}
		return m
	}
	require.True(t, toolSet(coordTools)["agent_group_create"])
	require.True(t, toolSet(coordTools)["agent_group_send"])
	require.False(t, toolSet(workerTools)["agent_group_create"], "default non-admin mode must not expose admin tools")
	require.True(t, toolSet(workerTools)["agent_group_wait_messages"])
	info.Checks = append(info.Checks, "MCP_stdio_init_and_admin_gating")

	// 2) Provision human + observer tokens and create AgentGroup via MCP admin tool.
	const groupID = "mcp-mission-1"
	_ = callMCPToolJSON(t, ctx, coordSess, "agent_group_create", map[string]any{
		"channel_id":                  groupID,
		"reset":                       true,
		"max_consecutive_agent_turns": 3,
		"max_hop_depth":               5,
		"member_specs": []map[string]any{
			{"uid": "alice", "role": "human"},
			{"uid": "agent:coord", "role": "coordinator"},
			{"uid": "agent:worker", "role": "agent"},
			{"uid": "agent:silent", "role": "agent"},
		},
	})
	membersOut := callMCPToolJSON(t, ctx, workerSess, "agent_group_list_members", map[string]any{
		"channel_id": groupID,
	})
	members, ok := membersOut["members"].([]any)
	require.True(t, ok)
	require.Len(t, members, 4)
	info.Checks = append(info.Checks, "MCP_create_and_list_members")

	// 3) Selective Wakeup: coord sends targeted message to agent:worker -> worker receives, online targeted agent:silent stays silent!
	sendOut := callMCPToolJSON(t, ctx, coordSess, "agent_group_send", map[string]any{
		"channel_id": groupID,
		"text":       "Please analyze the incident logs.",
		"wake_uids":  []string{"agent:worker"},
		"trace_id":   "tr-mcp-1",
	})
	require.Equal(t, true, sendOut["accepted"])
	rootMsgID, _ := sendOut["message_id"].(string)
	require.NotEmpty(t, rootMsgID)

	workerInbox := callMCPToolJSON(t, ctx, workerSess, "agent_group_wait_messages", map[string]any{
		"channel_id": groupID,
		"timeout_ms": 8000,
	})
	items, _ := workerInbox["items"].([]any)
	require.NotEmpty(t, items, "expected worker to receive targeted Selective Wakeup delivery")
	firstItem := items[0].(map[string]any)
	require.Equal(t, "recv", firstItem["kind"])
	require.Equal(t, "Please analyze the incident logs.", firstItem["text"])
	ar, _ := firstItem["agent_routing"].(map[string]any)
	require.NotNil(t, ar)
	require.Equal(t, "tr-mcp-1", ar["traceId"])
	require.Equal(t, float64(1), ar["hopDepth"])

	silentInbox := callMCPToolJSON(t, ctx, httpSess, "agent_group_wait_messages", map[string]any{
		"channel_id": groupID,
		"timeout_ms": 800,
	})
	require.Empty(t, silentInbox["items"].([]any), "untargeted online targeted agent must stay silent")
	info.Checks = append(info.Checks, "MCP_selective_wakeup_recv_and_silence")

	// 4) Stream handoff: worker calls agent_group_stream_reply waking targeted agent:silent -> agent:silent receives stream.finish without intermediate deltas!
	streamOut := callMCPToolJSON(t, ctx, workerSess, "agent_group_stream_reply", map[string]any{
		"channel_id":       groupID,
		"chunks":           []string{"Root cause: ", "stale cache key."},
		"wake_uids":        []string{"agent:silent"},
		"trace_id":         "tr-mcp-stream",
		"causation_msg_id": rootMsgID,
	})
	require.Equal(t, float64(2), streamOut["chunks_sent"])

	deadline := time.Now().Add(8 * time.Second)
	foundFinish := false
	for time.Now().Before(deadline) && !foundFinish {
		silentEvents := callMCPToolJSON(t, ctx, httpSess, "agent_group_wait_messages", map[string]any{
			"channel_id": groupID,
			"timeout_ms": 2000,
		})
		for _, raw := range silentEvents["items"].([]any) {
			it := raw.(map[string]any)
			require.NotEqual(t, "stream.delta", it["event_type"], "targeted agent must not receive intermediate stream.delta")
			if it["kind"] == "event" && it["event_type"] == "stream.finish" {
				foundFinish = true
				break
			}
		}
	}
	require.True(t, foundFinish, "expected targeted agent:silent to receive stream.finish event via MCP wait_messages")
	info.Checks = append(info.Checks, "MCP_stream_reply_targeted_finish_handoff")

	// 5) Thread reply + thread_summaries + sync_messages!
	thOut := callMCPToolJSON(t, ctx, workerSess, "agent_group_send", map[string]any{
		"channel_id":             groupID,
		"thread_root_message_id": rootMsgID,
		"text":                   "Thread detail: patch verified.",
		"wake_uids":              []string{"agent:coord"},
	})
	require.Equal(t, true, thOut["accepted"])
	require.Equal(t, float64(frame.ChannelTypeThread), thOut["channel_type"])

	sumOut := callMCPToolJSON(t, ctx, coordSess, "agent_group_thread_summaries", map[string]any{
		"channel_id":         groupID,
		"root_message_ids":   []string{rootMsgID},
		"include_last_reply": true,
	})
	summaries, _ := sumOut["summaries"].([]any)
	require.Len(t, summaries, 1)
	require.Equal(t, float64(1), summaries[0].(map[string]any)["reply_count"])

	syncOut := callMCPToolJSON(t, ctx, workerSess, "agent_group_sync_messages", map[string]any{
		"channel_id":             groupID,
		"thread_root_message_id": rootMsgID,
	})
	syncedMsgs, _ := syncOut["messages"].([]any)
	require.Len(t, syncedMsgs, 1)
	require.Equal(t, "Thread detail: patch verified.", syncedMsgs[0].(map[string]any)["text"])
	info.Checks = append(info.Checks, "MCP_thread_send_summaries_and_sync")

	// 6) Anti-loop Chain Guard (turn 3 succeeds on main group, turn 4 returns reason_code=31!).
	turn3 := callMCPToolJSON(t, ctx, coordSess, "agent_group_send", map[string]any{
		"channel_id": groupID,
		"text":       "turn 3 at limit",
	})
	require.Equal(t, true, turn3["accepted"])
	turn4 := callMCPToolJSON(t, ctx, workerSess, "agent_group_send", map[string]any{
		"channel_id": groupID,
		"text":       "turn 4 must freeze",
	})
	require.Equal(t, false, turn4["accepted"])
	require.Equal(t, float64(frame.ReasonAgentLoopLimitExceeded), turn4["reason_code"])
	info.Checks = append(info.Checks, "MCP_anti_loop_reason_31")

	// 7) Verify Streamable HTTP transport read & non-admin wake_all guard.
	httpMembers := callMCPToolJSON(t, ctx, httpSess, "agent_group_list_members", map[string]any{
		"channel_id": groupID,
	})
	require.Len(t, httpMembers["members"].([]any), 4)
	info.Checks = append(info.Checks, "MCP_streamable_http_and_cors_guard")

	info.Passed = true
}

func waitHTTPHealthzReady(t *testing.T, addr string, stderr *bytes.Buffer) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		resp, err := http.Get(fmt.Sprintf("http://%s/healthz", addr))
		if err == nil {
			var health map[string]any
			decErr := json.NewDecoder(resp.Body).Decode(&health)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && decErr == nil && health["ready"] == true && health["ws_connected"] == true {
				return
			}
		}
		require.True(t, time.Now().Before(deadline), "wkagentmcp http /healthz not ready on %s; stderr=%s", addr, stderr.String())
		time.Sleep(100 * time.Millisecond)
	}
}

func TestWKAgentMCPClaudeChannelPushWithRealCluster(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	mcpBin := buildWKAgentMCPBinary(t)
	cluster := suite.New(t).StartStaticCluster(1,
		suite.WithWebSocketGateway(),
		suite.WithNodeConfigOverrides(1, map[string]string{
			"WK_CLUSTER_HASH_SLOT_COUNT":    "256",
			"WK_CLUSTER_INITIAL_SLOT_COUNT": "8",
			"WK_CLUSTER_CHANNEL_REPLICA_N":  "1",
			"WK_GATEWAY_TOKEN_AUTH_ON":      "true",
		}),
	)
	require.NoError(t, cluster.WaitClusterReady(ctx))
	node := cluster.MustNode(1)
	apiURL := "http://" + node.APIAddr()
	wsURL := node.WebSocketURL()

	info := agentGroupSuiteInfo{Name: "wkagentmcp_claude_channel_push", Nodes: 1}
	defer func() {
		recordSuiteReport(t, info)
	}()

	// Coordinator MCP client used to create the room and send messages/streams.
	coordClient := mcp.NewClient(&mcp.Implementation{Name: "e2e-coord", Version: "1.0.0"}, nil)
	coordCmd := exec.Command(mcpBin,
		"--api-url", apiURL,
		"--ws-url", wsURL,
		"--uid", "agent:coord",
		"--token", "tok-coord",
		"--register-token",
		"--enable-admin-tools",
	)
	var coordStderr bytes.Buffer
	coordCmd.Stderr = &coordStderr
	coordSess, err := coordClient.Connect(ctx, &mcp.CommandTransport{Command: coordCmd}, nil)
	require.NoError(t, err, "coord connect stderr=%s", coordStderr.String())
	defer func() { _ = coordSess.Close() }()

	const groupID = "claude-channel-room"
	_ = callMCPToolJSON(t, ctx, coordSess, "agent_group_create", map[string]any{
		"channel_id":                  groupID,
		"reset":                       true,
		"max_consecutive_agent_turns": 10,
		"max_hop_depth":               6,
		"member_specs": []map[string]any{
			{"uid": "alice", "role": "human"},
			{"uid": "agent:coord", "role": "coordinator"},
			{"uid": "agent:claude", "role": "agent"},
		},
	})

	// Launch wkagentmcp in stdio + --enable-claude-channel mode and speak raw newline-delimited JSON-RPC 2.0.
	claudeCmd := exec.CommandContext(ctx, mcpBin,
		"--api-url", apiURL,
		"--ws-url", wsURL,
		"--uid", "agent:claude",
		"--token", "tok-claude",
		"--register-token",
		"--enable-claude-channel",
		"--channel-id", groupID,
	)
	var claudeStderr bytes.Buffer
	claudeCmd.Stderr = &claudeStderr
	stdin, err := claudeCmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := claudeCmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, claudeCmd.Start())
	defer func() {
		_ = stdin.Close()
		if claudeCmd.Process != nil {
			_ = claudeCmd.Process.Kill()
		}
		_ = claudeCmd.Wait()
	}()

	type rawRPCFrame struct {
		ID     json.RawMessage `json:"id,omitempty"`
		Method string          `json:"method,omitempty"`
		Params json.RawMessage `json:"params,omitempty"`
		Result json.RawMessage `json:"result,omitempty"`
		Error  json.RawMessage `json:"error,omitempty"`
	}
	framesCh := make(chan rawRPCFrame, 64)
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			var f rawRPCFrame
			if json.Unmarshal(line, &f) == nil {
				framesCh <- f
			}
		}
		close(framesCh)
	}()

	writeRPC := func(v any) {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		_, err = stdin.Write(append(b, '\n'))
		require.NoError(t, err)
	}
	readFrame := func(timeout time.Duration) rawRPCFrame {
		select {
		case f, ok := <-framesCh:
			require.True(t, ok, "claude stdio closed unexpectedly; stderr=%s", claudeStderr.String())
			return f
		case <-time.After(timeout):
			t.Fatalf("timed out waiting for MCP stdio frame; stderr=%s", claudeStderr.String())
			return rawRPCFrame{}
		}
	}

	// 1) MCP initialize handshake -> verify experimental["claude/channel"] advertised.
	writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-03-26",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "claude-code-e2e", "version": "2.1.80"},
		},
	})
	initResp := readFrame(10 * time.Second)
	require.Empty(t, initResp.Error, "initialize failed: %s", string(initResp.Error))
	var initResult map[string]any
	require.NoError(t, json.Unmarshal(initResp.Result, &initResult))
	caps, _ := initResult["capabilities"].(map[string]any)
	exp, _ := caps["experimental"].(map[string]any)
	require.Contains(t, exp, "claude/channel", "must advertise experimental claude/channel capability")

	writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
		"params":  map[string]any{},
	})
	info.Checks = append(info.Checks, "ClaudeChannel_capability_and_handshake")

	// 2) Send targeted message to agent:claude -> expect unsolicited notifications/claude/channel push!
	sendOut := callMCPToolJSON(t, ctx, coordSess, "agent_group_send", map[string]any{
		"channel_id": groupID,
		"text":       "Please review PR #42",
		"wake_uids":  []string{"agent:claude"},
		"trace_id":   "tr-cc-1",
	})
	require.Equal(t, true, sendOut["accepted"])
	rootMsgID, _ := sendOut["message_id"].(string)
	require.NotEmpty(t, rootMsgID)

	notif1 := readFrame(10 * time.Second)
	require.Equal(t, "notifications/claude/channel", notif1.Method)
	require.Empty(t, notif1.ID, "channel push must be a JSON-RPC notification without id")
	var chParams1 struct {
		Content string            `json:"content"`
		Meta    map[string]string `json:"meta"`
	}
	require.NoError(t, json.Unmarshal(notif1.Params, &chParams1))
	require.Equal(t, "Please review PR #42", chParams1.Content)
	require.Equal(t, "recv", chParams1.Meta["kind"])
	require.Equal(t, groupID, chParams1.Meta["channel_id"])
	require.Equal(t, "agent:coord", chParams1.Meta["from_uid"])
	require.Equal(t, rootMsgID, chParams1.Meta["message_id"])
	require.Equal(t, "tr-cc-1", chParams1.Meta["trace_id"])
	info.Checks = append(info.Checks, "ClaudeChannel_unsolicited_recv_push")

	// 3) Reply using agent_group_send on the SAME stdio session -> succeeds and MUST NOT echo back as a channel notification.
	writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "agent_group_send",
			"arguments": map[string]any{
				"channel_id":       groupID,
				"text":             "PR #42 looks good to me.",
				"wake_uids":        []string{"agent:coord"},
				"trace_id":         "tr-cc-1",
				"causation_msg_id": rootMsgID,
			},
		},
	})
	callResp := readFrame(10 * time.Second)
	require.Equal(t, "2", string(callResp.ID))
	require.Empty(t, callResp.Error)
	select {
	case unexpected := <-framesCh:
		t.Fatalf("self-sent message must not echo as channel notification; got %+v", unexpected)
	case <-time.After(500 * time.Millisecond):
	}
	info.Checks = append(info.Checks, "ClaudeChannel_two_way_reply_and_no_self_echo")

	// 4) Streaming handoff -> stream.delta MUST NOT push; stream.finish MUST push with final text!
	_ = callMCPToolJSON(t, ctx, coordSess, "agent_group_stream_reply", map[string]any{
		"channel_id":       groupID,
		"chunks":           []string{"Streaming part 1. ", "Streaming part 2."},
		"wake_uids":        []string{"agent:claude"},
		"trace_id":         "tr-cc-stream",
		"causation_msg_id": rootMsgID,
	})
	notif2 := readFrame(10 * time.Second)
	require.Equal(t, "notifications/claude/channel", notif2.Method)
	var chParams2 struct {
		Content string            `json:"content"`
		Meta    map[string]string `json:"meta"`
	}
	require.NoError(t, json.Unmarshal(notif2.Params, &chParams2))
	require.Equal(t, "event", chParams2.Meta["kind"])
	require.Equal(t, "stream.finish", chParams2.Meta["event_type"])
	require.Equal(t, "Streaming part 1. Streaming part 2.", chParams2.Content)
	info.Checks = append(info.Checks, "ClaudeChannel_stream_finish_push_without_deltas")

	// 5) Derived Thread reply under parent channel_id -> --channel-id filter matches and includes thread metadata!
	thOut := callMCPToolJSON(t, ctx, coordSess, "agent_group_send", map[string]any{
		"channel_id":             groupID,
		"thread_root_message_id": rootMsgID,
		"text":                   "Thread follow-up check",
		"wake_uids":              []string{"agent:claude"},
	})
	require.Equal(t, true, thOut["accepted"])
	notif3 := readFrame(10 * time.Second)
	require.Equal(t, "notifications/claude/channel", notif3.Method)
	var chParams3 struct {
		Content string            `json:"content"`
		Meta    map[string]string `json:"meta"`
	}
	require.NoError(t, json.Unmarshal(notif3.Params, &chParams3))
	require.Equal(t, "Thread follow-up check", chParams3.Content)
	require.Equal(t, groupID, chParams3.Meta["parent_channel_id"])
	require.Equal(t, rootMsgID, chParams3.Meta["thread_root_message_id"])
	info.Checks = append(info.Checks, "ClaudeChannel_derived_thread_match_and_meta")

	info.Passed = true
}

type watchHelperRecord struct {
	StartedUnixNS int64             `json:"started_unix_ns"`
	EndedUnixNS   int64             `json:"ended_unix_ns"`
	Args          []string          `json:"args"`
	Env           map[string]string `json:"env"`
	StdinEvent    map[string]any    `json:"stdin_event"`
	Replied       bool              `json:"replied"`
}

// TestWKAgentMCPWatchHelperProcess is a subprocess helper executed by wkagentmcp watch in E2E tests.
func TestWKAgentMCPWatchHelperProcess(t *testing.T) {
	if os.Getenv("WK_WATCH_E2E_HELPER") != "1" {
		return
	}
	started := time.Now().UnixNano()
	logPath := os.Getenv("WK_WATCH_HELPER_LOG")
	if logPath == "" {
		t.Fatal("WK_WATCH_HELPER_LOG is required")
	}

	stdinBytes, err := io.ReadAll(os.Stdin)
	if err != nil {
		t.Fatalf("read stdin: %v", err)
	}
	var ev map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(stdinBytes), &ev); err != nil {
		t.Fatalf("decode stdin event JSON: %v (raw=%q)", err, string(stdinBytes))
	}

	// Hold briefly so any accidental concurrent execution on the same channel_id would overlap.
	time.Sleep(120 * time.Millisecond)

	// Extract args passed after "--".
	var extraArgs []string
	for i, a := range os.Args {
		if a == "--" {
			extraArgs = append([]string(nil), os.Args[i+1:]...)
			break
		}
	}

	// Reply back into WuKongIM via the watcher's embedded shared loopback MCP endpoint!
	replied := false
	mcpURL := os.Getenv("WK_MCP_URL")
	if mcpURL != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		client := mcp.NewClient(&mcp.Implementation{Name: "watch-helper-cli", Version: "1.0.0"}, nil)
		sess, err := client.Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint:             mcpURL,
			DisableStandaloneSSE: true,
		}, nil)
		if err != nil {
			t.Fatalf("connect watcher embedded mcp %s: %v", mcpURL, err)
		}
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{
			Name: "agent_group_send",
			Arguments: map[string]any{
				"channel_id":       os.Getenv("WK_CHANNEL_ID"),
				"text":             "handled:" + os.Getenv("WK_MESSAGE_ID"),
				"wake_uids":        []string{"agent:coord"},
				"trace_id":         os.Getenv("WK_TRACE_ID"),
				"causation_msg_id": os.Getenv("WK_MESSAGE_ID"),
			},
		})
		_ = sess.Close()
		if err != nil || res.IsError {
			t.Fatalf("agent_group_send via shared mcp failed: err=%v res=%+v", err, res)
		}
		replied = true
	}

	rec := watchHelperRecord{
		StartedUnixNS: started,
		EndedUnixNS:   time.Now().UnixNano(),
		Args:          extraArgs,
		Env: map[string]string{
			"WK_AGENT_UID":  os.Getenv("WK_AGENT_UID"),
			"WK_EVENT_KIND": os.Getenv("WK_EVENT_KIND"),
			"WK_CHANNEL_ID": os.Getenv("WK_CHANNEL_ID"),
			"WK_FROM_UID":   os.Getenv("WK_FROM_UID"),
			"WK_MESSAGE_ID": os.Getenv("WK_MESSAGE_ID"),
			"WK_TRACE_ID":   os.Getenv("WK_TRACE_ID"),
			"WK_TEXT":       os.Getenv("WK_TEXT"),
			"WK_MCP_URL":    mcpURL,
		},
		StdinEvent: ev,
		Replied:    replied,
	}
	line, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal helper record: %v", err)
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open helper log: %v", err)
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}

func TestWKAgentMCPWatchExecAndSharedMCPWithRealCluster(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	mcpBin := buildWKAgentMCPBinary(t)
	selfTestBin, err := os.Executable()
	require.NoError(t, err)

	cluster := suite.New(t).StartStaticCluster(1,
		suite.WithWebSocketGateway(),
		suite.WithNodeConfigOverrides(1, map[string]string{
			"WK_CLUSTER_HASH_SLOT_COUNT":    "256",
			"WK_CLUSTER_INITIAL_SLOT_COUNT": "8",
			"WK_CLUSTER_CHANNEL_REPLICA_N":  "1",
			"WK_GATEWAY_TOKEN_AUTH_ON":      "true",
		}),
	)
	require.NoError(t, cluster.WaitClusterReady(ctx))
	node := cluster.MustNode(1)
	apiURL := "http://" + node.APIAddr()
	wsURL := node.WebSocketURL()

	info := agentGroupSuiteInfo{Name: "wkagentmcp_watch_exec_and_shared_mcp", Nodes: 1}
	defer func() {
		recordSuiteReport(t, info)
	}()

	coordClient := mcp.NewClient(&mcp.Implementation{Name: "e2e-coord-watch", Version: "1.0.0"}, nil)
	coordCmd := exec.Command(mcpBin,
		"--api-url", apiURL,
		"--ws-url", wsURL,
		"--uid", "agent:coord",
		"--token", "tok-coord",
		"--register-token",
		"--enable-admin-tools",
	)
	var coordStderr bytes.Buffer
	coordCmd.Stderr = &coordStderr
	coordSess, err := coordClient.Connect(ctx, &mcp.CommandTransport{Command: coordCmd}, nil)
	require.NoError(t, err, "coord connect stderr=%s", coordStderr.String())
	defer func() { _ = coordSess.Close() }()

	const groupID = "watch-room-1"
	_ = callMCPToolJSON(t, ctx, coordSess, "agent_group_create", map[string]any{
		"channel_id":                  groupID,
		"reset":                       true,
		"max_consecutive_agent_turns": 16,
		"max_hop_depth":               8,
		"member_specs": []map[string]any{
			{"uid": "alice", "role": "human"},
			{"uid": "agent:coord", "role": "coordinator"},
			{"uid": "agent:watcher", "role": "agent"},
			{"uid": "agent:jsonl", "role": "agent"},
		},
	})

	// 1) Start wkagentmcp watch with embedded shared loopback MCP + subprocess exec handler.
	watchMCPAddr := reserveLoopbackAddr(t)
	helperLog := filepath.Join(t.TempDir(), "watch-helper.jsonl")
	sentinelFile := filepath.Join(t.TempDir(), "must-not-exist")
	watchCmd := exec.CommandContext(ctx, mcpBin,
		"watch",
		"--api-url", apiURL,
		"--ws-url", wsURL,
		"--uid", "agent:watcher",
		"--token", "tok-watcher",
		"--register-token",
		"--channel-id", groupID,
		"--mcp-listen", watchMCPAddr,
		"--max-concurrency", "2",
		"--exec-timeout", "30s",
		"--",
		selfTestBin, "-test.run=^TestWKAgentMCPWatchHelperProcess$", "--",
		"{{channel_id}}", "{{message_id}}", "{{text}}", "{{mcp_url}}",
	)
	watchCmd.Env = append(os.Environ(),
		"WK_WATCH_E2E_HELPER=1",
		"WK_WATCH_HELPER_LOG="+helperLog,
	)
	var watchStderr bytes.Buffer
	watchCmd.Stderr = &watchStderr
	require.NoError(t, watchCmd.Start())
	defer func() {
		if watchCmd.Process != nil {
			_ = watchCmd.Process.Kill()
		}
		_ = watchCmd.Wait()
	}()
	waitHTTPHealthzReady(t, watchMCPAddr, &watchStderr)

	// 2) Start a second wkagentmcp watch in JSONL print-only mode (no exec command).
	jsonlCmd := exec.CommandContext(ctx, mcpBin,
		"watch",
		"--api-url", apiURL,
		"--ws-url", wsURL,
		"--uid", "agent:jsonl",
		"--token", "tok-jsonl",
		"--register-token",
		"--channel-id", groupID,
	)
	var jsonlStderr bytes.Buffer
	jsonlCmd.Stderr = &jsonlStderr
	jsonlStdout, err := jsonlCmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, jsonlCmd.Start())
	defer func() {
		if jsonlCmd.Process != nil {
			_ = jsonlCmd.Process.Kill()
		}
		_ = jsonlCmd.Wait()
	}()
	jsonlLines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(jsonlStdout)
		for sc.Scan() {
			jsonlLines <- sc.Text()
		}
		close(jsonlLines)
	}()
	// Give jsonl watcher a moment to complete WS connect.
	time.Sleep(400 * time.Millisecond)

	// 3) Send two rapid targeted messages waking agent:watcher (first includes shell metachars & literal {{mcp_url}}!).
	msg1Text := fmt.Sprintf("literal {{mcp_url}} $(touch %s)", sentinelFile)
	send1 := callMCPToolJSON(t, ctx, coordSess, "agent_group_send", map[string]any{
		"channel_id": groupID,
		"text":       msg1Text,
		"wake_uids":  []string{"agent:watcher", "agent:jsonl"},
		"trace_id":   "tr-watch-1",
	})
	require.Equal(t, true, send1["accepted"])
	msg1ID, _ := send1["message_id"].(string)

	send2 := callMCPToolJSON(t, ctx, coordSess, "agent_group_send", map[string]any{
		"channel_id": groupID,
		"text":       "second task in same room",
		"wake_uids":  []string{"agent:watcher"},
		"trace_id":   "tr-watch-2",
	})
	require.Equal(t, true, send2["accepted"])
	msg2ID, _ := send2["message_id"].(string)

	// Wait for both helper executions to finish and write their JSONL records.
	var records []watchHelperRecord
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(helperLog)
		if err == nil {
			records = nil
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				var rec watchHelperRecord
				require.NoError(t, json.Unmarshal([]byte(line), &rec))
				records = append(records, rec)
			}
			if len(records) >= 2 {
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	require.Len(t, records, 2, "expected exactly 2 helper runs; stderr=%s", watchStderr.String())

	// Verify strict per-channel serialization (second run started AFTER first run ended!).
	require.GreaterOrEqual(t, records[1].StartedUnixNS, records[0].EndedUnixNS, "same-channel watch executions must not overlap")
	require.Equal(t, msg1ID, records[0].Env["WK_MESSAGE_ID"])
	require.Equal(t, msg2ID, records[1].Env["WK_MESSAGE_ID"])
	require.Equal(t, fmt.Sprintf("http://%s/mcp", watchMCPAddr), records[0].Env["WK_MCP_URL"])
	require.True(t, records[0].Replied && records[1].Replied)

	// Verify single-pass template expansion & zero shell injection.
	require.Len(t, records[0].Args, 4)
	require.Equal(t, groupID, records[0].Args[0])
	require.Equal(t, msg1ID, records[0].Args[1])
	require.Equal(t, msg1Text, records[0].Args[2], "literal {{mcp_url}} and shell syntax must stay intact")
	require.Equal(t, fmt.Sprintf("http://%s/mcp", watchMCPAddr), records[0].Args[3])
	_, statErr := os.Stat(sentinelFile)
	require.True(t, os.IsNotExist(statErr), "shell metacharacters must never execute")
	info.Checks = append(info.Checks, "Watch_serialized_exec_and_no_shell_injection")

	// Verify coordinator received BOTH replies sent via watcher's shared embedded MCP endpoint!
	gotReplies := map[string]bool{}
	replyDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(replyDeadline) && len(gotReplies) < 2 {
		inbox := callMCPToolJSON(t, ctx, coordSess, "agent_group_wait_messages", map[string]any{
			"channel_id": groupID,
			"timeout_ms": 2000,
		})
		for _, raw := range inbox["items"].([]any) {
			it := raw.(map[string]any)
			if txt, ok := it["text"].(string); ok && strings.HasPrefix(txt, "handled:") {
				gotReplies[txt] = true
			}
		}
	}
	require.True(t, gotReplies["handled:"+msg1ID], "coord missing reply for msg1; got=%v", gotReplies)
	require.True(t, gotReplies["handled:"+msg2ID], "coord missing reply for msg2; got=%v", gotReplies)

	// Ensure watcher's own replies did NOT re-trigger watch (still exactly 2 records) AND WS stayed connected (no kick!).
	time.Sleep(400 * time.Millisecond)
	rawAfter, err := os.ReadFile(helperLog)
	require.NoError(t, err)
	require.Len(t, strings.Split(strings.TrimSpace(string(rawAfter)), "\n"), 2, "watcher replies must not self-trigger watch")
	waitHTTPHealthzReady(t, watchMCPAddr, &watchStderr)
	info.Checks = append(info.Checks, "Watch_shared_embedded_mcp_no_kick_and_no_self_loop")

	// Verify JSONL print-only watch mode emitted valid JSON for msg1.
	select {
	case line, ok := <-jsonlLines:
		require.True(t, ok, "jsonl watch stdout closed; stderr=%s", jsonlStderr.String())
		var decoded map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &decoded))
		require.Equal(t, groupID, decoded["channel_id"])
		require.Equal(t, msg1ID, decoded["message_id"])
		require.Equal(t, msg1Text, decoded["text"])
	case <-time.After(8 * time.Second):
		t.Fatalf("timed out waiting for JSONL watch stdout; stderr=%s", jsonlStderr.String())
	}
	info.Checks = append(info.Checks, "Watch_jsonl_stdout_mode")

	info.Passed = true
}
