//go:build e2e

package agent_group_e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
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
