//go:build e2e

package agent_group_e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

const (
	reasonSuccess                = uint8(frame.ReasonSuccess)
	reasonSubscriberNotExist     = uint8(frame.ReasonSubscriberNotExist)
	reasonNotAllowSend           = uint8(frame.ReasonNotAllowSend)
	reasonSendBan                = uint8(frame.ReasonSendBan)
	reasonAgentLoopLimitExceeded = uint8(frame.ReasonAgentLoopLimitExceeded)

	e2eManagerUser = "agent-e2e-admin"
	e2eManagerPass = "agent-e2e-password"
)

type agentGroupReport struct {
	SchemaVersion int                   `json:"schema_version"`
	StartedAt     time.Time             `json:"started_at"`
	FinishedAt    time.Time             `json:"finished_at"`
	Passed        bool                  `json:"passed"`
	HashSlots     int                   `json:"hash_slots"`
	Suites        []agentGroupSuiteInfo `json:"suites"`
}

type agentGroupSuiteInfo struct {
	Name   string   `json:"name"`
	Nodes  int      `json:"nodes"`
	Checks []string `json:"checks"`
	Passed bool     `json:"passed"`
}

var (
	reportMu sync.Mutex
	report   = agentGroupReport{
		SchemaVersion: 1,
		StartedAt:     time.Now().UTC(),
		HashSlots:     256,
	}
)

func recordSuiteReport(t *testing.T, info agentGroupSuiteInfo) {
	t.Helper()
	reportMu.Lock()
	report.Suites = append(report.Suites, info)
	report.FinishedAt = time.Now().UTC()
	passed := true
	for _, s := range report.Suites {
		if !s.Passed {
			passed = false
			break
		}
	}
	report.Passed = passed
	snapshot := report
	reportMu.Unlock()

	path := os.Getenv("WK_E2E_AGENT_GROUP_REPORT")
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Errorf("mkdir report dir: %v", err)
		return
	}
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		t.Errorf("marshal report: %v", err)
		return
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		t.Errorf("write report %s: %v", path, err)
	}
}

// =============================================================================
// Webhook Sink
// =============================================================================

type capturedWebhook struct {
	Event string
	Body  []byte
}

type webhookSink struct {
	server *httptest.Server
	mu     sync.Mutex
	events []capturedWebhook
}

func newWebhookSink(t *testing.T) *webhookSink {
	t.Helper()
	s := &webhookSink{}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		s.mu.Lock()
		s.events = append(s.events, capturedWebhook{
			Event: r.URL.Query().Get("event"),
			Body:  append([]byte(nil), body...),
		})
		s.mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":200}`))
	}))
	t.Cleanup(s.server.Close)
	return s
}

func (s *webhookSink) URL() string {
	return s.server.URL + "/webhook"
}

func (s *webhookSink) snapshot(event string) []capturedWebhook {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]capturedWebhook, 0)
	for _, ev := range s.events {
		if event == "" || ev.Event == event {
			out = append(out, ev)
		}
	}
	return out
}

type offlineWebhookPayload struct {
	MessageID   uint64   `json:"message_id"`
	MessageSeq  uint64   `json:"message_seq"`
	ClientMsgNo string   `json:"client_msg_no"`
	FromUID     string   `json:"from_uid"`
	ChannelID   string   `json:"channel_id"`
	ChannelType uint8    `json:"channel_type"`
	Timestamp   int64    `json:"timestamp"`
	Payload     string   `json:"payload"`
	ToUIDs      []string `json:"to_uids"`
}

type loopLimitWebhookPayload struct {
	ChannelID                string `json:"channel_id"`
	ChannelType              uint8  `json:"channel_type"`
	ParentChannelID          string `json:"parent_channel_id"`
	ParentChannelType        uint8  `json:"parent_channel_type"`
	FromUID                  string `json:"from_uid"`
	ConsecutiveAgentTurns    uint16 `json:"consecutive_agent_turns"`
	EffectiveHop             uint16 `json:"effective_hop"`
	MaxConsecutiveAgentTurns uint16 `json:"max_consecutive_agent_turns"`
	MaxHopDepth              uint16 `json:"max_hop_depth"`
	TraceID                  string `json:"trace_id"`
	OccurredAtMS             int64  `json:"occurred_at_ms"`
}

// =============================================================================
// JSON-RPC WebSocket Client
// =============================================================================

type wsRecvMsg struct {
	ClientMsgNo  string         `json:"clientMsgNo"`
	MessageID    any            `json:"messageId"`
	MessageSeq   uint64         `json:"messageSeq"`
	ChannelID    string         `json:"channelId"`
	ChannelType  uint8          `json:"channelType"`
	FromUID      string         `json:"fromUid"`
	Payload      any            `json:"payload"`
	AgentRouting map[string]any `json:"agentRouting"`
}

type wsEventMsg struct {
	ID        string         `json:"id"`
	Type      string         `json:"type"`
	Timestamp int64          `json:"timestamp"`
	Data      map[string]any `json:"-"`
	RawData   string         `json:"data"`
}

type wsSendAck struct {
	MessageID   any    `json:"messageId"`
	MessageSeq  uint64 `json:"messageSeq"`
	ReasonCode  uint8  `json:"reasonCode"`
	ClientMsgNo string `json:"clientMsgNo"`
	ErrCode     int    `json:"-"`
	ErrMsg      string `json:"-"`
}

type wsAgentClient struct {
	t       *testing.T
	uid     string
	conn    *websocket.Conn
	writeMu sync.Mutex

	mu     sync.Mutex
	recvs  []wsRecvMsg
	events []wsEventMsg
	acks   map[string]chan wsSendAck
	closed chan struct{}
	nextID int
}

func dialWSAgentClient(t *testing.T, ctx context.Context, apiAddr, wsURL, uid, token string) *wsAgentClient {
	t.Helper()
	_, err := suite.PostJSON(ctx, "http://"+apiAddr+"/user/token", map[string]any{
		"uid":          uid,
		"token":        token,
		"device_flag":  1,
		"device_level": 1,
	}, nil)
	require.NoError(t, err, "register WS token for %s", uid)

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	require.NoError(t, err, "dial WS for %s", uid)

	c := &wsAgentClient{
		t:      t,
		uid:    uid,
		conn:   conn,
		acks:   make(map[string]chan wsSendAck),
		closed: make(chan struct{}),
	}

	require.NoError(t, conn.WriteJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      "connect-" + uid,
		"method":  "connect",
		"params": map[string]any{
			"uid":             uid,
			"token":           token,
			"deviceId":        "dev-" + uid,
			"deviceFlag":      1,
			"clientTimestamp": time.Now().UnixMilli(),
		},
	}))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(8*time.Second)))
	var connectResp map[string]any
	require.NoError(t, conn.ReadJSON(&connectResp))
	require.Nil(t, connectResp["error"], "connect error for %s: %+v", uid, connectResp)
	require.NoError(t, conn.SetReadDeadline(time.Time{}))

	go c.readLoop()
	t.Cleanup(func() { c.Close() })
	return c
}

func (c *wsAgentClient) Close() {
	c.writeMu.Lock()
	_ = c.conn.Close()
	c.writeMu.Unlock()
	<-c.closed
}

func (c *wsAgentClient) readLoop() {
	defer close(c.closed)
	for {
		var pkt map[string]any
		if err := c.conn.ReadJSON(&pkt); err != nil {
			return
		}
		if method, _ := pkt["method"].(string); method != "" {
			switch method {
			case "recv":
				raw, _ := json.Marshal(pkt["params"])
				var rm wsRecvMsg
				_ = json.Unmarshal(raw, &rm)
				c.mu.Lock()
				c.recvs = append(c.recvs, rm)
				c.mu.Unlock()
				p, _ := pkt["params"].(map[string]any)
				c.writeMu.Lock()
				_ = c.conn.WriteJSON(map[string]any{
					"jsonrpc": "2.0",
					"method":  "recvack",
					"params": map[string]any{
						"messageId":  p["messageId"],
						"messageSeq": p["messageSeq"],
						"header":     p["header"],
					},
				})
				c.writeMu.Unlock()
			case "event":
				raw, _ := json.Marshal(pkt["params"])
				var ev wsEventMsg
				_ = json.Unmarshal(raw, &ev)
				if ev.RawData != "" {
					var data map[string]any
					if json.Unmarshal([]byte(ev.RawData), &data) == nil {
						ev.Data = data
					}
				}
				c.mu.Lock()
				c.events = append(c.events, ev)
				c.mu.Unlock()
			}
			continue
		}
		if id, _ := pkt["id"].(string); id != "" {
			var ack wsSendAck
			if errObj, ok := pkt["error"].(map[string]any); ok && errObj != nil {
				if code, ok := errObj["code"].(float64); ok {
					ack.ErrCode = int(code)
					if code > 0 && code <= 255 {
						ack.ReasonCode = uint8(code)
					}
				}
				if msg, ok := errObj["message"].(string); ok {
					ack.ErrMsg = msg
				}
			} else if resObj, ok := pkt["result"].(map[string]any); ok && resObj != nil {
				raw, _ := json.Marshal(resObj)
				_ = json.Unmarshal(raw, &ack)
			}
			c.mu.Lock()
			ch := c.acks[id]
			delete(c.acks, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- ack
			}
		}
	}
}

func (c *wsAgentClient) Send(channelID string, channelType uint8, clientMsgNo string, content string, routing map[string]any) wsSendAck {
	c.t.Helper()
	c.mu.Lock()
	c.nextID++
	reqID := fmt.Sprintf("send-%s-%d", c.uid, c.nextID)
	ch := make(chan wsSendAck, 1)
	c.acks[reqID] = ch
	c.mu.Unlock()

	params := map[string]any{
		"channelId":   channelID,
		"channelType": channelType,
		"clientMsgNo": clientMsgNo,
		"payload":     map[string]any{"type": 1, "content": content},
	}
	if routing != nil {
		params["agentRouting"] = routing
	}

	c.writeMu.Lock()
	err := c.conn.WriteJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      reqID,
		"method":  "send",
		"params":  params,
	})
	c.writeMu.Unlock()
	require.NoError(c.t, err, "ws send %s", clientMsgNo)

	select {
	case ack := <-ch:
		return ack
	case <-time.After(10 * time.Second):
		c.t.Fatalf("timed out waiting for ws sendack uid=%s clientMsgNo=%s", c.uid, clientMsgNo)
		return wsSendAck{}
	}
}

func (c *wsAgentClient) WaitRecv(clientMsgNo string, timeout time.Duration) wsRecvMsg {
	c.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for _, r := range c.recvs {
			if r.ClientMsgNo == clientMsgNo {
				c.mu.Unlock()
				return r
			}
		}
		c.mu.Unlock()
		time.Sleep(25 * time.Millisecond)
	}
	c.t.Fatalf("uid=%s did not receive clientMsgNo=%s within %v", c.uid, clientMsgNo, timeout)
	return wsRecvMsg{}
}

func (c *wsAgentClient) CountRecv(clientMsgNo string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, r := range c.recvs {
		if r.ClientMsgNo == clientMsgNo {
			n++
		}
	}
	return n
}

func (c *wsAgentClient) WaitEvent(clientMsgNo, eventType string, timeout time.Duration) wsEventMsg {
	c.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		for _, ev := range c.events {
			if ev.Type == eventType && ev.Data != nil && ev.Data["client_msg_no"] == clientMsgNo {
				c.mu.Unlock()
				return ev
			}
		}
		c.mu.Unlock()
		time.Sleep(25 * time.Millisecond)
	}
	c.t.Fatalf("uid=%s did not receive event type=%s clientMsgNo=%s within %v", c.uid, eventType, clientMsgNo, timeout)
	return wsEventMsg{}
}

func (c *wsAgentClient) CountEvent(clientMsgNo, eventType string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, ev := range c.events {
		if (eventType == "" || ev.Type == eventType) && ev.Data != nil && ev.Data["client_msg_no"] == clientMsgNo {
			n++
		}
	}
	return n
}

// =============================================================================
// HTTP Helpers
// =============================================================================

type httpSendResult struct {
	MessageID         int64  `json:"message_id"`
	MessageSeq        uint64 `json:"message_seq"`
	ClientMsgNo       string `json:"client_msg_no"`
	Reason            uint8  `json:"reason"`
	ThreadChannelID   string `json:"thread_channel_id"`
	ThreadChannelType uint8  `json:"thread_channel_type"`
}

func rawPostJSON(ctx context.Context, targetURL string, body any) (int, []byte, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(encoded))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, data, err
}

func isExactRetryRequiredBody(body []byte) bool {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || len(fields) != 1 {
		return false
	}
	raw, ok := fields["error"]
	if !ok {
		return false
	}
	var msg string
	if err := json.Unmarshal(raw, &msg); err != nil {
		return false
	}
	return msg == "retry required"
}

func sendHTTP(t *testing.T, ctx context.Context, apiAddr string, req map[string]any) httpSendResult {
	t.Helper()
	var out httpSendResult
	deadline := time.Now().Add(20 * time.Second)
	for {
		status, body, err := rawPostJSON(ctx, "http://"+apiAddr+"/message/send", req)
		require.NoError(t, err)
		if status == http.StatusServiceUnavailable && isExactRetryRequiredBody(body) && time.Now().Before(deadline) {
			time.Sleep(150 * time.Millisecond)
			continue
		}
		require.Equal(t, http.StatusOK, status, "POST /message/send body=%s", string(body))
		require.NoError(t, json.Unmarshal(body, &out), "decode /message/send body=%s", string(body))
		return out
	}
}

type membersPageDTO struct {
	ChannelID        string `json:"channel_id"`
	ChannelType      uint8  `json:"channel_type"`
	AgentGroupPolicy struct {
		MaxConsecutiveAgentTurns uint16 `json:"max_consecutive_agent_turns"`
		MaxHopDepth              uint16 `json:"max_hop_depth"`
		PolicyVersion            uint64 `json:"policy_version"`
	} `json:"agent_group_policy"`
	Members []struct {
		UID         string `json:"uid"`
		ActorKind   string `json:"actor_kind"`
		WakeMode    string `json:"wake_mode"`
		ReadOnly    bool   `json:"read_only"`
		AttrVersion uint64 `json:"attr_version"`
	} `json:"members"`
	NextCursor string `json:"next_cursor"`
	HasMore    bool   `json:"has_more"`
}

func getAllAgentGroupMembers(t *testing.T, ctx context.Context, apiAddr, channelID string, pageLimit int) (membersPageDTO, int) {
	t.Helper()
	var combined membersPageDTO
	cursor := ""
	pages := 0
	for {
		q := url.Values{
			"channel_id":   {channelID},
			"channel_type": {strconv.Itoa(int(frame.ChannelTypeAgentGroup))},
			"limit":        {strconv.Itoa(pageLimit)},
		}
		if cursor != "" {
			q.Set("after_uid", cursor)
		}
		var page membersPageDTO
		_, err := suite.GetJSON(ctx, "http://"+apiAddr+"/channel/members?"+q.Encode(), &page)
		require.NoError(t, err)
		pages++
		combined.ChannelID = page.ChannelID
		combined.ChannelType = page.ChannelType
		combined.AgentGroupPolicy = page.AgentGroupPolicy
		combined.Members = append(combined.Members, page.Members...)
		if !page.HasMore {
			break
		}
		require.NotEmpty(t, page.NextCursor)
		require.NotEqual(t, cursor, page.NextCursor)
		cursor = page.NextCursor
	}
	return combined, pages
}

func b64Text(text string) string {
	return base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf(`{"type":1,"content":%q}`, text)))
}

func boolPtr(v bool) *bool { return &v }

// =============================================================================
// Test 1: E1–E10 + Metrics on 1-node & 3-node (256 Hash Slots) clusters
// =============================================================================

func TestAgentGroupCoreSingleAndThreeNode(t *testing.T) {
	for _, nodeCount := range []int{1, 3} {
		t.Run(fmt.Sprintf("%d-node-cluster", nodeCount), func(t *testing.T) {
			info := agentGroupSuiteInfo{
				Name:  fmt.Sprintf("core_%d_node", nodeCount),
				Nodes: nodeCount,
			}
			passed := false
			defer func() {
				info.Passed = passed && !t.Failed()
				recordSuiteReport(t, info)
			}()
			runCoreSuite(t, nodeCount, &info)
			passed = true
		})
	}
}

func runCoreSuite(t *testing.T, nodeCount int, info *agentGroupSuiteInfo) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	sink := newWebhookSink(t)
	focusJSON, err := json.Marshal([]string{"msg.notify", "msg.offline", "agent.loop_limit"})
	require.NoError(t, err)

	opts := []suite.Option{suite.WithManagerHTTP(), suite.WithWebSocketGateway()}
	for id := 1; id <= nodeCount; id++ {
		opts = append(opts, suite.WithNodeConfigOverrides(uint64(id), map[string]string{
			"WK_CLUSTER_HASH_SLOT_COUNT":            "256",
			"WK_CLUSTER_INITIAL_SLOT_COUNT":         "12",
			"WK_CLUSTER_CHANNEL_REPLICA_N":          strconv.Itoa(nodeCount),
			"WK_WEBHOOK_HTTP_ADDR":                  sink.URL(),
			"WK_WEBHOOK_FOCUS_EVENTS":               string(focusJSON),
			"WK_WEBHOOK_QUEUE_SIZE":                 "256",
			"WK_WEBHOOK_WORKERS":                    "2",
			"WK_WEBHOOK_MSG_NOTIFY_BATCH_MAX_ITEMS": "1",
			"WK_WEBHOOK_MSG_NOTIFY_BATCH_MAX_WAIT":  "1ms",
			"WK_WEBHOOK_OFFLINE_UID_BATCH_SIZE":     "64",
			"WK_WEBHOOK_REQUEST_TIMEOUT":            "2s",
			"WK_WEBHOOK_RETRY_MAX_ATTEMPTS":         "1",
		}))
	}

	cluster := suite.New(t).StartStaticCluster(nodeCount, opts...)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("agent_group core (%d nodes) diagnostics:\n%s", nodeCount, cluster.DumpDiagnostics())
		}
	})
	require.NoError(t, cluster.WaitClusterReady(ctx))

	node1 := cluster.MustNode(1)
	peerNode := cluster.MustNode(uint64(nodeCount))
	apiAt := func(idx int) string {
		return cluster.MustNode(uint64((idx % nodeCount) + 1)).APIAddr()
	}

	// -------------------------------------------------------------------------
	// E1: Create 12, reject large=1 (400), 1,024-member ceiling & atomic rollback
	// -------------------------------------------------------------------------
	status, body, err := rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel", map[string]any{
		"channel_id":   "ag-large-reject",
		"channel_type": frame.ChannelTypeAgentGroup,
		"large":        1,
		"subscribers":  []string{"h1"},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, status, "large=1 body=%s", string(body))

	const capGroup = "ag-cap-1024"
	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel", map[string]any{
		"channel_id":   capGroup,
		"channel_type": frame.ChannelTypeAgentGroup,
		"reset":        1,
		"agent_group_policy": map[string]any{
			"max_consecutive_agent_turns": 6,
			"max_hop_depth":               5,
		},
		"member_specs": []map[string]any{
			{"uid": "cap-human-0", "role": "human"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, "create ag-cap body=%s", string(body))

	// Add 1,023 agent members in batches of 256 to reach exactly 1,024 total members.
	for start := 1; start < 1024; start += 256 {
		end := min(start+256, 1024)
		specs := make([]map[string]any, 0, end-start)
		for i := start; i < end; i++ {
			specs = append(specs, map[string]any{
				"uid":  fmt.Sprintf("cap-agent-%04d", i),
				"role": "agent",
			})
		}
		status, body, err = rawPostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/subscriber_add", map[string]any{
			"channel_id":   capGroup,
			"channel_type": frame.ChannelTypeAgentGroup,
			"member_specs": specs,
		})
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, status, "batch add %d..%d body=%s", start, end, string(body))
	}

	capAll, capPages := getAllAgentGroupMembers(t, ctx, node1.APIAddr(), capGroup, 256)
	require.Equal(t, 1024, len(capAll.Members))
	require.GreaterOrEqual(t, capPages, 4)
	require.Equal(t, uint16(6), capAll.AgentGroupPolicy.MaxConsecutiveAgentTurns)
	require.Equal(t, uint16(5), capAll.AgentGroupPolicy.MaxHopDepth)

	// 1,025th + 1,026th add MUST fail atomically with 422 member_limit_exceeded.
	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel/subscriber_add", map[string]any{
		"channel_id":   capGroup,
		"channel_type": frame.ChannelTypeAgentGroup,
		"member_specs": []map[string]any{
			{"uid": "cap-overflow-1", "role": "agent"},
			{"uid": "cap-overflow-2", "role": "human"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusUnprocessableEntity, status, "overflow body=%s", string(body))
	var errResp map[string]any
	require.NoError(t, json.Unmarshal(body, &errResp))
	require.Equal(t, "member_limit_exceeded", errResp["code"])
	capAfterOverflow, _ := getAllAgentGroupMembers(t, ctx, peerNode.APIAddr(), capGroup, 256)
	require.Equal(t, 1024, len(capAfterOverflow.Members), "atomic rollback must leave exactly 1,024 members")
	info.Checks = append(info.Checks, "E1_cap_1024_atomic_rollback")

	// -------------------------------------------------------------------------
	// E2: Orthogonal attributes, read_only, in-place member_attributes, 409 immutable
	// -------------------------------------------------------------------------
	const (
		coreGroup     = "ag-core"
		humanAlice    = "human-alice"
		humanObs      = "human-obs"
		humanOffline  = "human-offline"
		agentCoord    = "agent-coord"
		agentOps      = "agent-ops"
		agentDBA      = "agent-dba"
		agentAudit    = "agent-audit"
		agentOffline  = "agent-offline"
		agentOffOther = "agent-offline-other"
	)
	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel", map[string]any{
		"channel_id":   coreGroup,
		"channel_type": frame.ChannelTypeAgentGroup,
		"reset":        1,
		"agent_group_policy": map[string]any{
			"max_consecutive_agent_turns": 16,
			"max_hop_depth":               16,
		},
		"member_specs": []map[string]any{
			{"uid": humanAlice, "role": "human"},
			{"uid": humanObs, "role": "observer"},
			{"uid": humanOffline, "role": "human"},
			{"uid": agentCoord, "role": "coordinator"},
			{"uid": agentOps, "role": "agent"},
			{"uid": agentDBA, "role": "agent"},
			{"uid": agentAudit, "actor_kind": "agent", "wake_mode": "always", "read_only": true},
			{"uid": agentOffline, "role": "agent"},
			{"uid": agentOffOther, "role": "agent"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, "create ag-core body=%s", string(body))

	coreMembers, corePages := getAllAgentGroupMembers(t, ctx, peerNode.APIAddr(), coreGroup, 3)
	require.Equal(t, 9, len(coreMembers.Members))
	require.Equal(t, 3, corePages)
	attrByUID := make(map[string]struct {
		ActorKind string
		WakeMode  string
		ReadOnly  bool
	})
	for _, m := range coreMembers.Members {
		attrByUID[m.UID] = struct {
			ActorKind string
			WakeMode  string
			ReadOnly  bool
		}{m.ActorKind, m.WakeMode, m.ReadOnly}
	}
	require.Equal(t, "human", attrByUID[humanObs].ActorKind)
	require.Equal(t, "always", attrByUID[humanObs].WakeMode)
	require.True(t, attrByUID[humanObs].ReadOnly)
	require.Equal(t, "agent", attrByUID[agentAudit].ActorKind)
	require.Equal(t, "always", attrByUID[agentAudit].WakeMode)
	require.True(t, attrByUID[agentAudit].ReadOnly)

	// Connect WS JSON-RPC clients across ingress & peer nodes.
	wsAlice := dialWSAgentClient(t, ctx, node1.APIAddr(), node1.WebSocketURL(), humanAlice, "tok-alice")
	wsObs := dialWSAgentClient(t, ctx, peerNode.APIAddr(), peerNode.WebSocketURL(), humanObs, "tok-obs")
	wsCoord := dialWSAgentClient(t, ctx, node1.APIAddr(), node1.WebSocketURL(), agentCoord, "tok-coord")
	wsOps := dialWSAgentClient(t, ctx, peerNode.APIAddr(), peerNode.WebSocketURL(), agentOps, "tok-ops")
	wsDBA := dialWSAgentClient(t, ctx, peerNode.APIAddr(), peerNode.WebSocketURL(), agentDBA, "tok-dba")
	wsAudit := dialWSAgentClient(t, ctx, node1.APIAddr(), node1.WebSocketURL(), agentAudit, "tok-audit")

	// read_only rejections via HTTP and JSON-RPC WS.
	obsHTTP := sendHTTP(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": humanObs, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e2-obs-http", "payload": b64Text("blocked"),
	})
	require.Equal(t, reasonNotAllowSend, obsHTTP.Reason)
	auditAck := wsAudit.Send(coreGroup, frame.ChannelTypeAgentGroup, "e2-audit-ws", "blocked", nil)
	require.Equal(t, reasonNotAllowSend, auditAck.ReasonCode)

	// actor_kind immutable -> 409 actor_kind_immutable.
	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel/member_attributes", map[string]any{
		"channel_id":   coreGroup,
		"channel_type": frame.ChannelTypeAgentGroup,
		"updates": []map[string]any{
			{"uid": agentOps, "actor_kind": "human"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusConflict, status, "actor_kind immutable body=%s", string(body))
	var immutableErr map[string]any
	require.NoError(t, json.Unmarshal(body, &immutableErr))
	require.Equal(t, "actor_kind_immutable", immutableErr["code"])

	// In-place read_only=false -> immediate send allowed -> read_only=true -> immediately blocked again.
	status, body, err = rawPostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/member_attributes", map[string]any{
		"channel_id":   coreGroup,
		"channel_type": frame.ChannelTypeAgentGroup,
		"updates":      []map[string]any{{"uid": agentAudit, "read_only": false}},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, "member_attributes unmute body=%s", string(body))

	auditAllowed := wsAudit.Send(coreGroup, frame.ChannelTypeAgentGroup, "e2-audit-allowed", "now writable", nil)
	require.Equal(t, reasonSuccess, auditAllowed.ReasonCode)

	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel/member_attributes", map[string]any{
		"channel_id":   coreGroup,
		"channel_type": frame.ChannelTypeAgentGroup,
		"updates":      []map[string]any{{"uid": agentAudit, "read_only": true}},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status)
	auditBlockedAgain := wsAudit.Send(coreGroup, frame.ChannelTypeAgentGroup, "e2-audit-blocked-again", "blocked again", nil)
	require.Equal(t, reasonNotAllowSend, auditBlockedAgain.ReasonCode)
	info.Checks = append(info.Checks, "E2_orthogonal_attrs_immutable_actor_kind")

	// -------------------------------------------------------------------------
	// E3: Differential /conversation/list + full read fallback + former-human tombstone
	// -------------------------------------------------------------------------
	e3Msg := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": humanAlice, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e3-human-msg", "payload": b64Text("hello everyone"),
	})
	require.Equal(t, reasonSuccess, e3Msg.Reason)

	// Human members see ag-core in /conversation/list; agents do NOT.
	for _, hUID := range []string{humanAlice, humanObs} {
		suite.RequireConversationEventuallyWithin(t, *peerNode, hUID, coreGroup, 15*time.Second, func(item suite.ConversationListItem) error {
			if item.ChannelType != int64(frame.ChannelTypeAgentGroup) {
				return fmt.Errorf("unexpected channel_type=%d", item.ChannelType)
			}
			return nil
		})
	}
	for _, aUID := range []string{agentCoord, agentOps} {
		convList, err := suite.PostConversationList(ctx, peerNode.APIAddr(), aUID, 100)
		require.NoError(t, err)
		for _, c := range convList.Conversations {
			require.NotEqual(t, coreGroup, c.ChannelID, "agent %s must not have %s in /conversation/list", aUID, coreGroup)
		}
	}

	// Agent without user_channel_membership row succeeds across all 4 read paths.
	var syncResp struct {
		Messages []struct {
			ClientMsgNo  string         `json:"client_msg_no"`
			AgentRouting map[string]any `json:"agent_routing"`
		} `json:"messages"`
	}
	_, err = suite.PostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/messagesync", map[string]any{
		"login_uid": agentOps, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup, "limit": 20,
	}, &syncResp)
	require.NoError(t, err)
	require.NotEmpty(t, syncResp.Messages)

	var batchResp struct {
		Items []struct {
			Messages []any `json:"messages"`
		} `json:"items"`
	}
	_, err = suite.PostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/messagesyncbatch", map[string]any{
		"login_uid": agentOps,
		"items":     []map[string]any{{"channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup, "limit": 10}},
	}, &batchResp)
	require.NoError(t, err)
	require.Len(t, batchResp.Items, 1)
	require.NotEmpty(t, batchResp.Items[0].Messages)

	var lookupResp struct {
		Messages []any `json:"messages"`
	}
	_, err = suite.PostJSON(ctx, "http://"+peerNode.APIAddr()+"/messages", map[string]any{
		"login_uid": agentOps, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"message_ids": []int64{e3Msg.MessageID},
	}, &lookupResp)
	require.NoError(t, err)
	require.Len(t, lookupResp.Messages, 1)

	var updatesResp map[string]any
	_, err = suite.PostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/messageupdates", map[string]any{
		"login_uid": agentOps, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup, "limit": 20,
	}, &updatesResp)
	require.NoError(t, err)

	// Former human -> removed (Tombstone in user_channel_membership) -> re-added as agent.
	const formerUID = "former-human-now-agent"
	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel/subscriber_add", map[string]any{
		"channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"member_specs": []map[string]any{{"uid": formerUID, "role": "human"}},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))
	// Send one message after formerUID joins so LastMessageSeq > JoinSeq and /conversation/list surfaces ag-core.
	formerVisibleMsg := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": humanAlice, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e3-former-visible", "payload": b64Text("welcome former human"),
	})
	require.Equal(t, reasonSuccess, formerVisibleMsg.Reason)
	suite.RequireConversationEventuallyWithin(t, *node1, formerUID, coreGroup, 10*time.Second, func(item suite.ConversationListItem) error { return nil })

	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel/subscriber_remove", map[string]any{
		"channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"subscribers": []string{formerUID},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))

	// Re-add as agent (also validates E2 remove + re-add actor_kind transition!).
	status, body, err = rawPostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/subscriber_add", map[string]any{
		"channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"member_specs": []map[string]any{{"uid": formerUID, "role": "agent"}},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))

	formerConvs, err := suite.PostConversationList(ctx, peerNode.APIAddr(), formerUID, 100)
	require.NoError(t, err)
	for _, c := range formerConvs.Conversations {
		require.NotEqual(t, coreGroup, c.ChannelID, "re-added agent with Tombstone must not show in /conversation/list")
	}
	var formerSync struct {
		Messages []any `json:"messages"`
	}
	_, err = suite.PostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/messagesync", map[string]any{
		"login_uid": formerUID, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup, "limit": 10,
	}, &formerSync)
	require.NoError(t, err)
	require.NotEmpty(t, formerSync.Messages)
	_, err = suite.PostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/messageupdates", map[string]any{
		"login_uid": formerUID, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup, "limit": 10,
	}, &updatesResp)
	require.NoError(t, err)
	// Former human now agent MUST also be able to send to a thread t1/12/... (validateThreadRootForSend Tombstone fallback!).
	formerThreadReply := sendHTTP(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": formerUID, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"thread_root_message_id": strconv.FormatInt(e3Msg.MessageID, 10),
		"client_msg_no":          "e3-former-thread-reply",
		"payload":                b64Text("former human now agent thread reply"),
	})
	require.Equal(t, reasonSuccess, formerThreadReply.Reason)
	require.True(t, strings.HasPrefix(formerThreadReply.ThreadChannelID, "t1/12/"))
	info.Checks = append(info.Checks, "E3_differential_projection_and_tombstone_fallback")

	// -------------------------------------------------------------------------
	// E4: Selective Wakeup (JSON-RPC WS & HTTP), agentRouting round-trip, wake_all rules
	// -------------------------------------------------------------------------
	e4Ack := wsAlice.Send(coreGroup, frame.ChannelTypeAgentGroup, "e4-target-ops", "check ops", map[string]any{
		"wakeUids": []string{agentOps, "non-member-ghost"},
		"traceId":  "tr-e4-selective",
		"hopDepth": 0,
	})
	require.Equal(t, reasonSuccess, e4Ack.ReasonCode)

	recvCoord := wsCoord.WaitRecv("e4-target-ops", 10*time.Second)
	require.NotNil(t, recvCoord.AgentRouting)
	require.Equal(t, "tr-e4-selective", recvCoord.AgentRouting["traceId"])
	hopDepthVal, hasHopDepth := recvCoord.AgentRouting["hopDepth"]
	require.True(t, hasHopDepth, "RECV agentRouting must explicitly include hopDepth=0 for human sends")
	require.Equal(t, float64(0), hopDepthVal)
	recvOps := wsOps.WaitRecv("e4-target-ops", 10*time.Second)
	require.NotNil(t, recvOps.AgentRouting)
	_ = wsAudit.WaitRecv("e4-target-ops", 10*time.Second)
	_ = wsObs.WaitRecv("e4-target-ops", 10*time.Second)

	// Invalid JSON-RPC agentRouting must return an error response WITHOUT closing the WebSocket session.
	badAR := wsAlice.Send(coreGroup, frame.ChannelTypeAgentGroup, "e4-invalid-ar", "bad routing", map[string]any{
		"causationMsgId": "not-a-uint64",
	})
	require.NotEqual(t, reasonSuccess, badAR.ReasonCode)

	// Self-agent exclusion + sentinel for agentDBA proving e4-target-ops was skipped for agentDBA!
	selfExcludeAck := wsCoord.Send(coreGroup, frame.ChannelTypeAgentGroup, "e4-coord-to-dba", "handoff to dba", map[string]any{
		"wakeUids": []string{agentCoord, agentDBA},
		"traceId":  "tr-e4-handoff",
	})
	require.Equal(t, reasonSuccess, selfExcludeAck.ReasonCode)
	_ = wsDBA.WaitRecv("e4-coord-to-dba", 10*time.Second)
	_ = wsAlice.WaitRecv("e4-coord-to-dba", 10*time.Second)
	require.Equal(t, 0, wsDBA.CountRecv("e4-target-ops"), "agent-dba must NOT receive untargeted e4-target-ops")

	// Agent client-gateway wake_all=true MUST be rejected (ReasonNotAllowSend = 14).
	agentWakeAllAck := wsCoord.Send(coreGroup, frame.ChannelTypeAgentGroup, "e4-agent-wakeall-deny", "spam", map[string]any{
		"wakeAll": true,
	})
	require.Equal(t, reasonNotAllowSend, agentWakeAllAck.ReasonCode)

	// Human client-gateway wake_all=true MUST succeed and wake BOTH agentOps & agentDBA.
	humanWakeAllAck := wsAlice.Send(coreGroup, frame.ChannelTypeAgentGroup, "e4-human-wakeall-ok", "all hands", map[string]any{
		"wakeAll": true,
		"traceId": "tr-e4-wakeall",
	})
	require.Equal(t, reasonSuccess, humanWakeAllAck.ReasonCode)
	_ = wsOps.WaitRecv("e4-human-wakeall-ok", 10*time.Second)
	_ = wsDBA.WaitRecv("e4-human-wakeall-ok", 10*time.Second)
	_ = wsCoord.WaitRecv("e4-human-wakeall-ok", 10*time.Second)
	require.Equal(t, 0, wsCoord.CountRecv("e4-coord-to-dba"), "agent-coord must NOT self-receive its own message even when named in wakeUids")

	// Trusted HTTP wake_all=true from agent MUST succeed.
	httpWakeAll := sendHTTP(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": agentCoord, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e4-http-wakeall-ok", "payload": b64Text("trusted http wake_all"),
		"agent_routing": map[string]any{"wake_all": true, "trace_id": "tr-e4-http"},
	})
	require.Equal(t, reasonSuccess, httpWakeAll.Reason)
	_ = wsOps.WaitRecv("e4-http-wakeall-ok", 10*time.Second)
	_ = wsDBA.WaitRecv("e4-http-wakeall-ok", 10*time.Second)

	// Verify /channel/messagesync returns persisted agent_routing.
	syncResp.Messages = nil
	_, err = suite.PostJSON(ctx, "http://"+node1.APIAddr()+"/channel/messagesync", map[string]any{
		"login_uid": humanAlice, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup, "limit": 50,
	}, &syncResp)
	require.NoError(t, err)
	foundRouting := false
	for _, m := range syncResp.Messages {
		if m.ClientMsgNo == "e4-target-ops" {
			require.NotNil(t, m.AgentRouting)
			require.Equal(t, "tr-e4-selective", m.AgentRouting["trace_id"])
			foundRouting = true
		}
	}
	require.True(t, foundRouting, "messagesync must expose agent_routing for e4-target-ops")
	info.Checks = append(info.Checks, "E4_selective_wakeup_and_routing_roundtrip")

	// -------------------------------------------------------------------------
	// E5: Targeted offline msg.offline webhook + nil-routing idempotent retry
	// -------------------------------------------------------------------------
	e5Send := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": humanOffline, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e5-offline-target", "payload": b64Text("wake offline agent"),
		"agent_routing": map[string]any{"wake_uids": []string{agentOffline}},
	})
	require.Equal(t, reasonSuccess, e5Send.Reason)

	require.Eventually(t, func() bool {
		for _, ev := range sink.snapshot("msg.offline") {
			var p offlineWebhookPayload
			if json.Unmarshal(ev.Body, &p) == nil && p.ClientMsgNo == "e5-offline-target" {
				hasTarget := false
				for _, u := range p.ToUIDs {
					if u == agentOffline {
						hasTarget = true
					}
					require.NotEqual(t, agentOffOther, u, "untargeted offline agent must not get msg.offline")
					require.NotEqual(t, humanOffline, u, "offline human self-sender must not get msg.offline")
				}
				if hasTarget {
					return true
				}
			}
		}
		return false
	}, 10*time.Second, 50*time.Millisecond, "expected msg.offline for agent-offline")

	// Nil-routing idempotent retry.
	idemBody := map[string]any{
		"from_uid": humanAlice, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e5-idem-nil-1", "payload": b64Text("idempotent nil routing"),
	}
	firstIdem := sendHTTP(t, ctx, node1.APIAddr(), idemBody)
	require.Equal(t, reasonSuccess, firstIdem.Reason)
	retryIdem := sendHTTP(t, ctx, peerNode.APIAddr(), idemBody)
	require.Equal(t, reasonSuccess, retryIdem.Reason)
	require.Equal(t, firstIdem.MessageID, retryIdem.MessageID)
	require.Equal(t, firstIdem.MessageSeq, retryIdem.MessageSeq)
	info.Checks = append(info.Checks, "E5_offline_webhook_and_nil_routing_idempotency")

	// -------------------------------------------------------------------------
	// E6: Stream base + 20 deltas (always-only) + concurrent snapshotless stream.finish
	// -------------------------------------------------------------------------
	const streamKey = "e6-stream-handoff"
	streamBase := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": agentCoord, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": streamKey, "setting": 2, "payload": b64Text(""),
	})
	require.Equal(t, reasonSuccess, streamBase.Reason)

	postStreamEvent := func(addr, clientMsgNo, eventID, eventType string, payload map[string]any, wakeUIDs []string) map[string]any {
		req := map[string]any{
			"channel_id":    coreGroup,
			"channel_type":  frame.ChannelTypeAgentGroup,
			"from_uid":      agentCoord,
			"client_msg_no": clientMsgNo,
			"event_id":      eventID,
			"event_type":    eventType,
			"event_key":     "main",
			"visibility":    "public",
			"payload":       payload,
		}
		if len(wakeUIDs) > 0 {
			req["wake_uids"] = wakeUIDs
		}
		var resp map[string]any
		_, err := suite.PostJSON(ctx, "http://"+addr+"/message/event", req, &resp)
		require.NoError(t, err, "event %s %s", eventType, eventID)
		require.Equal(t, float64(200), resp["status"], "event %s resp=%+v", eventID, resp)
		return resp
	}

	postStreamEvent(node1.APIAddr(), streamKey, streamKey+"-open", "stream.open", map[string]any{"kind": "text", "text": ""}, nil)
	var expectedFullText strings.Builder
	for i := 0; i < 20; i++ {
		tok := fmt.Sprintf("tok-%d ", i)
		expectedFullText.WriteString(tok)
		postStreamEvent(apiAt(i), streamKey, fmt.Sprintf("%s-d-%d", streamKey, i), "stream.delta", map[string]any{"kind": "text", "delta": tok}, nil)
	}
	_ = wsAlice.WaitEvent(streamKey, "stream.delta", 10*time.Second)
	_ = wsAudit.WaitEvent(streamKey, "stream.delta", 10*time.Second)
	require.Equal(t, 0, wsDBA.CountEvent(streamKey, "stream.delta"), "targeted agent-dba must receive ZERO stream.delta frames")

	// Fire 3 concurrent identical snapshotless stream.finish requests with the SAME event_id.
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			postStreamEvent(apiAt(idx), streamKey, streamKey+"-finish-once", "stream.finish", map[string]any{}, []string{agentDBA, agentOffline})
		}(i)
	}
	wg.Wait()

	finishEvDBA := wsDBA.WaitEvent(streamKey, "stream.finish", 10*time.Second)
	snapObj, _ := finishEvDBA.Data["payload"].(map[string]any)["snapshot"].(map[string]any)
	require.NotNil(t, snapObj, "snapshotless stream.finish must auto-merge main snapshot: %+v", finishEvDBA.Data)
	require.Equal(t, expectedFullText.String(), snapObj["text"])
	routingEv, _ := finishEvDBA.Data["agent_routing"].(map[string]any)
	require.NotNil(t, routingEv, "stream.finish notification must carry agent_routing")

	// Wait briefly and assert strict single-wakeup on both online WS and offline webhook!
	time.Sleep(400 * time.Millisecond)
	require.Equal(t, 1, wsDBA.CountEvent(streamKey, "stream.finish"), "concurrent duplicate stream.finish must wake online agent-dba strictly ONCE")

	var finishOfflineCount int
	require.Eventually(t, func() bool {
		finishOfflineCount = 0
		for _, ev := range sink.snapshot("msg.offline") {
			var p offlineWebhookPayload
			if json.Unmarshal(ev.Body, &p) == nil && p.ClientMsgNo == streamKey {
				for _, u := range p.ToUIDs {
					if u == agentOffline {
						require.Greater(t, p.Timestamp, int64(0), "stream.finish offline webhook must carry valid timestamp")
						finishOfflineCount++
					}
				}
			}
		}
		return finishOfflineCount >= 1
	}, 10*time.Second, 50*time.Millisecond)
	time.Sleep(400 * time.Millisecond)
	finishOfflineCount = 0
	for _, ev := range sink.snapshot("msg.offline") {
		var p offlineWebhookPayload
		if json.Unmarshal(ev.Body, &p) == nil && p.ClientMsgNo == streamKey {
			for _, u := range p.ToUIDs {
				if u == agentOffline {
					finishOfflineCount++
				}
			}
		}
	}
	require.Equal(t, 1, finishOfflineCount, "concurrent duplicate stream.finish must emit msg.offline strictly ONCE")

	// Verify event_summary_mode=full exposes finish_wake_uids.
	var fullSync map[string]any
	_, err = suite.PostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/messagesync", map[string]any{
		"login_uid": humanAlice, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"start_message_seq": streamBase.MessageSeq, "limit": 1, "event_summary_mode": "full",
	}, &fullSync)
	require.NoError(t, err)
	msgs := fullSync["messages"].([]any)
	require.Len(t, msgs, 1)
	evMeta := msgs[0].(map[string]any)["event_meta"].(map[string]any)
	require.Equal(t, true, evMeta["completed"])
	require.ElementsMatch(t, []any{agentDBA, agentOffline}, evMeta["finish_wake_uids"])
	info.Checks = append(info.Checks, "E6_stream_deferred_handoff_single_wakeup")

	// -------------------------------------------------------------------------
	// E7: stream.error / stream.cancel + snapshotless stream.finish ignores base wake_uids
	// -------------------------------------------------------------------------
	const abortErrKey = "e7-stream-err"
	abortErrBase := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": agentCoord, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": abortErrKey, "setting": 2, "payload": b64Text(""),
		"agent_routing": map[string]any{"wake_uids": []string{agentOps}},
	})
	require.Equal(t, reasonSuccess, abortErrBase.Reason)
	postStreamEvent(node1.APIAddr(), abortErrKey, abortErrKey+"-d1", "stream.delta", map[string]any{"kind": "text", "delta": "partial"}, nil)
	postStreamEvent(node1.APIAddr(), abortErrKey, abortErrKey+"-err", "stream.error", map[string]any{"error": "boom"}, nil)
	postStreamEvent(node1.APIAddr(), abortErrKey, abortErrKey+"-fin", "stream.finish", map[string]any{}, nil)

	const abortCancelKey = "e7-stream-cancel"
	abortCancelBase := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": agentCoord, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": abortCancelKey, "setting": 2, "payload": b64Text(""),
		"agent_routing": map[string]any{"wake_uids": []string{agentOps}},
	})
	require.Equal(t, reasonSuccess, abortCancelBase.Reason)
	postStreamEvent(node1.APIAddr(), abortCancelKey, abortCancelKey+"-d1", "stream.delta", map[string]any{"kind": "text", "delta": "partial2"}, nil)
	postStreamEvent(node1.APIAddr(), abortCancelKey, abortCancelKey+"-can", "stream.cancel", map[string]any{"reason": "user stop"}, nil)
	postStreamEvent(node1.APIAddr(), abortCancelKey, abortCancelKey+"-fin", "stream.finish", map[string]any{}, []string{agentDBA})

	_ = wsDBA.WaitEvent(abortCancelKey, "stream.finish", 10*time.Second)
	require.Equal(t, 0, wsOps.CountEvent(abortErrKey, "stream.finish"), "error stream must NOT wake base wake_uids")
	require.Equal(t, 0, wsOps.CountEvent(abortCancelKey, "stream.finish"), "cancelled stream must NOT wake base wake_uids")
	info.Checks = append(info.Checks, "E7_stream_abort_ignores_base_wake_uids")

	// -------------------------------------------------------------------------
	// E8: t1/12/... Thread sugar, coordinator non-auto-wakeup, /channel/thread/summaries
	// -------------------------------------------------------------------------
	// Reset consecutive turns via human message before thread test.
	threadRoot := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": humanAlice, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e8-thread-root", "payload": b64Text("thread root topic"),
	})
	require.Equal(t, reasonSuccess, threadRoot.Reason)

	reply1 := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": humanAlice, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"thread_root_message_id": strconv.FormatInt(threadRoot.MessageID, 10),
		"client_msg_no":          "e8-thread-r1", "payload": b64Text("human thread reply without wake_uids"),
	})
	require.Equal(t, reasonSuccess, reply1.Reason)
	require.Equal(t, frame.ChannelTypeThread, reply1.ThreadChannelType)
	require.True(t, strings.HasPrefix(reply1.ThreadChannelID, "t1/12/"))

	_ = wsObs.WaitRecv("e8-thread-r1", 10*time.Second)
	_ = wsAudit.WaitRecv("e8-thread-r1", 10*time.Second)

	// Send reply2 explicitly targeting agentCoord -> acts as ordered sentinel proving reply1 was skipped for coordinator!
	reply2 := sendHTTP(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": humanAlice, "channel_id": coreGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"thread_root_message_id": strconv.FormatInt(threadRoot.MessageID, 10),
		"client_msg_no":          "e8-thread-r2", "payload": b64Text("wake coord in thread"),
		"agent_routing": map[string]any{"wake_uids": []string{agentCoord}},
	})
	require.Equal(t, reasonSuccess, reply2.Reason)
	_ = wsCoord.WaitRecv("e8-thread-r2", 10*time.Second)
	require.Equal(t, 0, wsCoord.CountRecv("e8-thread-r1"), "writable coordinator must NOT auto-wake on untargeted thread reply")

	var sumResp struct {
		Summaries []struct {
			RootMessageID   string `json:"root_message_id"`
			ThreadChannelID string `json:"thread_channel_id"`
			ReplyCount      uint64 `json:"reply_count"`
			LastReply       any    `json:"last_reply"`
		} `json:"summaries"`
	}
	_, err = suite.PostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/thread/summaries", map[string]any{
		"login_uid":          agentOps,
		"channel_id":         coreGroup,
		"channel_type":       frame.ChannelTypeAgentGroup,
		"root_message_ids":   []string{strconv.FormatInt(threadRoot.MessageID, 10)},
		"include_last_reply": 1,
	}, &sumResp)
	require.NoError(t, err)
	require.Len(t, sumResp.Summaries, 1)
	require.Equal(t, uint64(2), sumResp.Summaries[0].ReplyCount)
	require.NotNil(t, sumResp.Summaries[0].LastReply)
	info.Checks = append(info.Checks, "E8_thread_semantics_and_summaries")

	// -------------------------------------------------------------------------
	// E9: Anti-loop Chain Guard, 10s rate-limited webhook, human reset, dynamic tightening
	// -------------------------------------------------------------------------
	const (
		guardGroup = "ag-guard"
		gHuman     = "guard-human"
		gAgent1    = "guard-agent-1"
		gAgent2    = "guard-agent-2"
	)
	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel", map[string]any{
		"channel_id":   guardGroup,
		"channel_type": frame.ChannelTypeAgentGroup,
		"reset":        1,
		"agent_group_policy": map[string]any{
			"max_consecutive_agent_turns": 4,
			"max_hop_depth":               4,
		},
		"member_specs": []map[string]any{
			{"uid": gHuman, "role": "human"},
			{"uid": gAgent1, "role": "agent"},
			{"uid": gAgent2, "role": "agent"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))

	// 4 consecutive agent turns across rotating nodes (including non-leader in 3-node cluster).
	for i := 1; i <= 4; i++ {
		sender := gAgent1
		if i%2 == 0 {
			sender = gAgent2
		}
		res := sendHTTP(t, ctx, apiAt(i), map[string]any{
			"from_uid": sender, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
			"client_msg_no": fmt.Sprintf("e9-turn-%d", i), "payload": b64Text(fmt.Sprintf("turn %d", i)),
			"agent_routing": map[string]any{"trace_id": "tr-e9", "hop_depth": i},
		})
		require.Equal(t, reasonSuccess, res.Reason, "turn %d should succeed", i)
	}
	// 5th and 6th turns rejected with ReasonAgentLoopLimitExceeded (31).
	for i := 5; i <= 6; i++ {
		res := sendHTTP(t, ctx, apiAt(i), map[string]any{
			"from_uid": gAgent1, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
			"client_msg_no": fmt.Sprintf("e9-turn-%d", i), "payload": b64Text(fmt.Sprintf("frozen %d", i)),
			"agent_routing": map[string]any{"trace_id": "tr-e9", "hop_depth": i},
		})
		require.Equal(t, reasonAgentLoopLimitExceeded, res.Reason, "turn %d must freeze with reason=31", i)
	}

	// agent.loop_limit webhook fires ONCE within 10s rate limit.
	require.Eventually(t, func() bool {
		for _, ev := range sink.snapshot("agent.loop_limit") {
			var p loopLimitWebhookPayload
			if json.Unmarshal(ev.Body, &p) == nil && p.ChannelID == guardGroup {
				require.Equal(t, frame.ChannelTypeAgentGroup, p.ChannelType)
				require.Equal(t, uint16(4), p.ConsecutiveAgentTurns)
				require.Equal(t, uint16(4), p.MaxConsecutiveAgentTurns)
				require.Equal(t, "tr-e9", p.TraceID)
				return true
			}
		}
		return false
	}, 10*time.Second, 50*time.Millisecond, "expected agent.loop_limit webhook")
	time.Sleep(350 * time.Millisecond)
	loopAlertCount := 0
	for _, ev := range sink.snapshot("agent.loop_limit") {
		var p loopLimitWebhookPayload
		if json.Unmarshal(ev.Body, &p) == nil && p.ChannelID == guardGroup {
			loopAlertCount++
		}
	}
	require.Equal(t, 1, loopAlertCount, "10s cooldown must suppress duplicate agent.loop_limit webhooks")

	// Human durable message unfreezes immediately.
	humanUnfreeze := sendHTTP(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": gHuman, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e9-human-reset", "payload": b64Text("continue"),
	})
	require.Equal(t, reasonSuccess, humanUnfreeze.Reason)

	afterReset := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": gAgent1, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e9-after-reset-1", "payload": b64Text("agent resumed"),
	})
	require.Equal(t, reasonSuccess, afterReset.Reason)

	// Dynamically tighten max_consecutive_agent_turns -> 1 via POST /channel/info -> immediate freeze on next agent send!
	status, body, err = rawPostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/info", map[string]any{
		"channel_id":   guardGroup,
		"channel_type": frame.ChannelTypeAgentGroup,
		"agent_group_policy": map[string]any{
			"max_consecutive_agent_turns": 1,
		},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, "update policy body=%s", string(body))

	tightFrozen := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": gAgent2, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e9-tight-freeze", "payload": b64Text("blocked by tightened policy"),
	})
	require.Equal(t, reasonAgentLoopLimitExceeded, tightFrozen.Reason)
	info.Checks = append(info.Checks, "E9_chain_guard_webhook_reset_and_policy_tighten")

	// -------------------------------------------------------------------------
	// E10: Independent per-thread guard, parent Channel SendBan, subscriber_remove_all
	// -------------------------------------------------------------------------
	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel/info", map[string]any{
		"channel_id":   guardGroup,
		"channel_type": frame.ChannelTypeAgentGroup,
		"agent_group_policy": map[string]any{
			"max_consecutive_agent_turns": 2,
			"max_hop_depth":               4,
		},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))

	rootA := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": gHuman, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e10-root-a", "payload": b64Text("root A"),
	})
	rootB := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": gHuman, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e10-root-b", "payload": b64Text("root B"),
	})
	require.Equal(t, reasonSuccess, rootA.Reason)
	require.Equal(t, reasonSuccess, rootB.Reason)

	// Freeze Thread A after 2 agent turns; Thread B and parent remain healthy!
	for i := 1; i <= 2; i++ {
		r := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
			"from_uid": gAgent1, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
			"thread_root_message_id": strconv.FormatInt(rootA.MessageID, 10),
			"client_msg_no":          fmt.Sprintf("e10-ta-%d", i), "payload": b64Text("ta"),
		})
		require.Equal(t, reasonSuccess, r.Reason)
	}
	taFrozen := sendHTTP(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": gAgent2, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"thread_root_message_id": strconv.FormatInt(rootA.MessageID, 10),
		"client_msg_no":          "e10-ta-3", "payload": b64Text("ta frozen"),
	})
	require.Equal(t, reasonAgentLoopLimitExceeded, taFrozen.Reason)

	tbOK := sendHTTP(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": gAgent1, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"thread_root_message_id": strconv.FormatInt(rootB.MessageID, 10),
		"client_msg_no":          "e10-tb-1", "payload": b64Text("tb healthy"),
	})
	require.Equal(t, reasonSuccess, tbOK.Reason)
	parentOK := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": gAgent1, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e10-parent-ok", "payload": b64Text("parent healthy"),
	})
	require.Equal(t, reasonSuccess, parentOK.Reason)

	// Parent Channel SendBan blocks both parent and Thread B (ReasonSendBan = 26).
	_, err = suite.SetChannelSendBan(ctx, node1.APIAddr(), guardGroup, frame.ChannelTypeAgentGroup, 1)
	require.NoError(t, err)
	banParent := sendHTTP(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": gHuman, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e10-ban-parent", "payload": b64Text("blocked"),
	})
	require.Equal(t, reasonSendBan, banParent.Reason)
	banThread := sendHTTP(t, ctx, peerNode.APIAddr(), map[string]any{
		"from_uid": gHuman, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"thread_root_message_id": strconv.FormatInt(rootB.MessageID, 10),
		"client_msg_no":          "e10-ban-thread", "payload": b64Text("blocked"),
	})
	require.Equal(t, reasonSendBan, banThread.Reason)
	_, err = suite.SetChannelSendBan(ctx, peerNode.APIAddr(), guardGroup, frame.ChannelTypeAgentGroup, 0)
	require.NoError(t, err)
	unbanOK := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": gHuman, "channel_id": guardGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e10-unban-ok", "payload": b64Text("unbanned"),
	})
	require.Equal(t, reasonSuccess, unbanOK.Reason)

	// subscriber_remove_all leaves zero zombie members.
	const clearGroup = "ag-clear-all"
	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel", map[string]any{
		"channel_id": clearGroup, "channel_type": frame.ChannelTypeAgentGroup, "reset": 1,
		"member_specs": []map[string]any{
			{"uid": gHuman, "role": "human"},
			{"uid": gAgent1, "role": "agent"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))

	status, body, err = rawPostJSON(ctx, "http://"+peerNode.APIAddr()+"/channel/subscriber_remove_all", map[string]any{
		"channel_id": clearGroup, "channel_type": frame.ChannelTypeAgentGroup,
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))

	clearedPage, _ := getAllAgentGroupMembers(t, ctx, node1.APIAddr(), clearGroup, 50)
	require.Empty(t, clearedPage.Members)
	clearedSend := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": gAgent1, "channel_id": clearGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e10-after-clear", "payload": b64Text("rejected"),
	})
	require.Equal(t, reasonSubscriberNotExist, clearedSend.Reason)
	info.Checks = append(info.Checks, "E10_thread_isolation_sendban_remove_all")

	// -------------------------------------------------------------------------
	// Metrics Verification (Spec §8.2 low-cardinality counters)
	// -------------------------------------------------------------------------
	var allMetrics strings.Builder
	for _, n := range cluster.Nodes {
		resp, err := http.Get("http://" + n.APIAddr() + "/metrics")
		require.NoError(t, err)
		data, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		allMetrics.Write(data)
		allMetrics.WriteByte('\n')
	}
	metricsText := allMetrics.String()
	for _, metricName := range []string{
		"wukongim_agent_group_delivery_recipients_total",
		"wukongim_agent_group_loop_rejections_total",
		"wukongim_agent_group_stream_finish_wakeups_total",
	} {
		require.Contains(t, metricsText, metricName)
	}
	for _, line := range strings.Split(metricsText, "\n") {
		if strings.HasPrefix(line, "wukongim_agent_group_") {
			require.NotContains(t, line, "channel_id=", "forbidden high-cardinality label in %s", line)
			require.NotContains(t, line, "uid=", "forbidden high-cardinality label in %s", line)
			require.NotContains(t, line, "trace_id=", "forbidden high-cardinality label in %s", line)
		}
	}
	info.Checks = append(info.Checks, "Metrics_low_cardinality")
}

// =============================================================================
// Test 2: E11 (Leader Transfer + Bounce-Back) & E12 (Three-Node Backup/Restore)
// =============================================================================

func TestAgentGroupThreeNodeLeaderTransferAndBackupRestore(t *testing.T) {
	info := agentGroupSuiteInfo{
		Name:  "three_node_failover_backup_restore",
		Nodes: 3,
	}
	passed := false
	defer func() {
		info.Passed = passed && !t.Failed()
		recordSuiteReport(t, info)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	managerUsers, err := json.Marshal([]map[string]any{{
		"username": e2eManagerUser,
		"password": e2eManagerPass,
		"permissions": []map[string]any{
			{"resource": "cluster.backup", "actions": []string{"r", "w"}},
			{"resource": "cluster.restore", "actions": []string{"w"}},
			{"resource": "cluster.controller", "actions": []string{"r"}},
			{"resource": "cluster.channel", "actions": []string{"r", "w"}},
		},
	}})
	require.NoError(t, err)

	overrides := map[string]string{
		"WK_CLUSTER_HASH_SLOT_COUNT":    "256",
		"WK_CLUSTER_INITIAL_SLOT_COUNT": "12",
		"WK_CLUSTER_CHANNEL_REPLICA_N":  "3",
		"WK_MANAGER_AUTH_ON":            "true",
		"WK_MANAGER_JWT_SECRET":         "agent-group-e2e-manager-secret",
		"WK_MANAGER_USERS":              string(managerUsers),
	}

	cluster := suite.New(t).StartThreeNodeCluster(
		suite.WithManagerHTTP(),
		suite.WithSharedBackupRepository(),
		suite.WithNodeConfigOverrides(1, overrides),
		suite.WithNodeConfigOverrides(2, overrides),
		suite.WithNodeConfigOverrides(3, overrides),
	)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("agent_group E11/E12 diagnostics:\n%s", cluster.DumpDiagnostics())
		}
	})

	require.NoError(t, cluster.WaitClusterReady(ctx))

	node1 := cluster.MustNode(1)
	node2 := cluster.MustNode(2)
	node3 := cluster.MustNode(3)
	mgrToken := loginManager(t, ctx, node1.ManagerAddr())

	// -------------------------------------------------------------------------
	// E11: Leader Transfer (L1 -> L2 -> L1 bounce-back) & <=64-record Tail Rebuild
	// -------------------------------------------------------------------------
	const failoverGroup = "ag-e11-failover"
	status, body, err := rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel", map[string]any{
		"channel_id": failoverGroup, "channel_type": frame.ChannelTypeAgentGroup, "reset": 1,
		"agent_group_policy": map[string]any{
			"max_consecutive_agent_turns": 4,
			"max_hop_depth":               6,
		},
		"member_specs": []map[string]any{
			{"uid": "e11-human", "role": "human"},
			{"uid": "e11-a1", "role": "agent"},
			{"uid": "e11-a2", "role": "agent"},
		},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))

	// Push 3 consecutive agent turns (below cap of 4).
	for i := 1; i <= 3; i++ {
		res := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
			"from_uid": "e11-a1", "channel_id": failoverGroup, "channel_type": frame.ChannelTypeAgentGroup,
			"client_msg_no": fmt.Sprintf("e11-pre-%d", i), "payload": b64Text(fmt.Sprintf("pre %d", i)),
		})
		require.Equal(t, reasonSuccess, res.Reason)
	}

	meta1 := waitChannelLeaderAuth(t, ctx, node1.ManagerAddr(), mgrToken, failoverGroup, frame.ChannelTypeAgentGroup, 0)
	leader1 := meta1.Leader
	require.NotZero(t, leader1)
	leader2 := uint64(1)
	if leader2 == leader1 {
		leader2 = 2
	}

	// Transfer Leader: leader1 -> leader2.
	t.Logf("E11: transferring %s leader %d -> %d", failoverGroup, leader1, leader2)
	transferChannelLeaderAuth(t, ctx, node1.ManagerAddr(), mgrToken, failoverGroup, frame.ChannelTypeAgentGroup, leader2)
	meta2 := waitChannelLeaderAuth(t, ctx, node1.ManagerAddr(), mgrToken, failoverGroup, frame.ChannelTypeAgentGroup, leader2)
	require.Equal(t, leader2, meta2.Leader)
	t.Logf("E11: leader moved to %d", meta2.Leader)

	// 4th agent turn on leader2 MUST succeed (rebuilt count 3 -> 4).
	turn4 := sendHTTP(t, ctx, node2.APIAddr(), map[string]any{
		"from_uid": "e11-a2", "channel_id": failoverGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e11-turn-4", "payload": b64Text("turn 4 on leader2"),
	})
	require.Equal(t, reasonSuccess, turn4.Reason)

	// Bounce Leader BACK: leader2 -> leader1!
	t.Logf("E11: bouncing %s leader %d -> %d", failoverGroup, leader2, leader1)
	transferChannelLeaderAuth(t, ctx, node1.ManagerAddr(), mgrToken, failoverGroup, frame.ChannelTypeAgentGroup, leader1)
	meta3 := waitChannelLeaderAuth(t, ctx, node1.ManagerAddr(), mgrToken, failoverGroup, frame.ChannelTypeAgentGroup, leader1)
	require.Equal(t, leader1, meta3.Leader)
	t.Logf("E11: leader bounced back to %d", meta3.Leader)

	// 5th agent turn back on leader1 MUST freeze (reason=31), proving leader1 cleared stale state & rebuilt count=4!
	turn5 := sendHTTP(t, ctx, node3.APIAddr(), map[string]any{
		"from_uid": "e11-a1", "channel_id": failoverGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e11-turn-5-frozen", "payload": b64Text("turn 5 must freeze"),
	})
	require.Equal(t, reasonAgentLoopLimitExceeded, turn5.Reason)

	// E11 Thread (t1/12/...) Leader Transfer & tail rebuild verification (Spec §9 E11).
	e11Root := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": "e11-human", "channel_id": failoverGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e11-thread-root", "payload": b64Text("open failover thread"),
	})
	require.Equal(t, reasonSuccess, e11Root.Reason)
	var e11ThreadID string
	for i := 1; i <= 3; i++ {
		tr := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
			"from_uid": "e11-a1", "channel_id": failoverGroup, "channel_type": frame.ChannelTypeAgentGroup,
			"thread_root_message_id": strconv.FormatInt(e11Root.MessageID, 10),
			"client_msg_no":          fmt.Sprintf("e11-th-pre-%d", i), "payload": b64Text(fmt.Sprintf("thread pre %d", i)),
		})
		require.Equal(t, reasonSuccess, tr.Reason)
		e11ThreadID = tr.ThreadChannelID
	}
	require.True(t, strings.HasPrefix(e11ThreadID, "t1/12/"))
	thMeta1 := waitChannelLeaderAuth(t, ctx, node1.ManagerAddr(), mgrToken, e11ThreadID, frame.ChannelTypeThread, 0)
	thLeader1 := thMeta1.Leader
	require.NotZero(t, thLeader1)
	thLeader2 := uint64(1)
	if thLeader2 == thLeader1 {
		thLeader2 = 2
	}
	t.Logf("E11: transferring thread %s leader %d -> %d", e11ThreadID, thLeader1, thLeader2)
	transferChannelLeaderAuth(t, ctx, node1.ManagerAddr(), mgrToken, e11ThreadID, frame.ChannelTypeThread, thLeader2)
	thMeta2 := waitChannelLeaderAuth(t, ctx, node1.ManagerAddr(), mgrToken, e11ThreadID, frame.ChannelTypeThread, thLeader2)
	require.Equal(t, thLeader2, thMeta2.Leader)
	thTurn4 := sendHTTP(t, ctx, node2.APIAddr(), map[string]any{
		"from_uid": "e11-a2", "channel_id": e11ThreadID, "channel_type": frame.ChannelTypeThread,
		"client_msg_no": "e11-th-turn-4", "payload": b64Text("thread turn 4 on new leader"),
	})
	require.Equal(t, reasonSuccess, thTurn4.Reason)
	thTurn5 := sendHTTP(t, ctx, node3.APIAddr(), map[string]any{
		"from_uid": "e11-a1", "channel_id": e11ThreadID, "channel_type": frame.ChannelTypeThread,
		"client_msg_no": "e11-th-turn-5-frozen", "payload": b64Text("thread turn 5 must freeze"),
	})
	require.Equal(t, reasonAgentLoopLimitExceeded, thTurn5.Reason)

	// Verify loop_guard_rebuilds metric > 0 across cluster.
	rebuildObserved := false
	for _, n := range cluster.Nodes {
		resp, err := http.Get("http://" + n.APIAddr() + "/metrics")
		require.NoError(t, err)
		data, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, err)
		if strings.Contains(string(data), `wukongim_agent_group_loop_guard_rebuilds_total`) && strings.Contains(string(data), `result="ok"`) {
			rebuildObserved = true
		}
	}
	require.True(t, rebuildObserved, "expected wukongim_agent_group_loop_guard_rebuilds_total{result=\"ok\"}")
	info.Checks = append(info.Checks, "E11_leader_transfer_and_bounce_back_tail_rebuild")

	// -------------------------------------------------------------------------
	// E12: Three-Node Online Backup & Full Restore
	// -------------------------------------------------------------------------
	const backupGroup = "ag-e12-backup"
	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel", map[string]any{
		"channel_id": backupGroup, "channel_type": frame.ChannelTypeAgentGroup, "reset": 1,
		"agent_group_policy": map[string]any{
			"max_consecutive_agent_turns": 3,
			"max_hop_depth":               5,
		},
		"member_specs": []map[string]any{
			{"uid": "bkp-human", "role": "human"},
			{"uid": "bkp-coord", "role": "coordinator"},
			{"uid": "bkp-ops", "role": "agent"},
			{"uid": "bkp-ro", "actor_kind": "agent", "wake_mode": "always", "read_only": true},
		},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))

	bkpRoot := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": "bkp-human", "channel_id": backupGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e12-root", "payload": b64Text("backup root"),
		"agent_routing": map[string]any{"wake_uids": []string{"bkp-ops"}, "trace_id": "tr-e12-bkp", "hop_depth": 1},
	})
	require.Equal(t, reasonSuccess, bkpRoot.Reason)
	bkpThreadReply := sendHTTP(t, ctx, node2.APIAddr(), map[string]any{
		"from_uid": "bkp-ops", "channel_id": backupGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"thread_root_message_id": strconv.FormatInt(bkpRoot.MessageID, 10),
		"client_msg_no":          "e12-thread-1", "payload": b64Text("backup thread reply"),
	})
	require.Equal(t, reasonSuccess, bkpThreadReply.Reason)
	// Push 2 agent turns on main backupGroup (cap is 3).
	for i := 1; i <= 2; i++ {
		r := sendHTTP(t, ctx, node3.APIAddr(), map[string]any{
			"from_uid": "bkp-coord", "channel_id": backupGroup, "channel_type": frame.ChannelTypeAgentGroup,
			"client_msg_no": fmt.Sprintf("e12-ag-%d", i), "payload": b64Text("agent pre backup"),
		})
		require.Equal(t, reasonSuccess, r.Reason)
	}

	// Execute full three-node backup.
	t.Logf("E12: enabling file backup plan and waiting for archive")
	bc1 := suite.NewBackupClient(node1.ManagerAddr(), e2eManagerUser, e2eManagerPass)
	bc2 := suite.NewBackupClient(node2.ManagerAddr(), e2eManagerUser, e2eManagerPass)
	bc3 := suite.NewBackupClient(node3.ManagerAddr(), e2eManagerUser, e2eManagerPass)
	require.NoError(t, bc1.EnableFilePlan(ctx, bc2, bc3))

	var archiveID string
	require.Eventually(t, func() bool {
		dash, err := bc1.Dashboard(ctx)
		if err != nil {
			return false
		}
		if dash.State.ActiveBackup == nil && len(dash.Archives) > 0 && dash.Archives[0].Health == "healthy" {
			archiveID = dash.Archives[0].ID
			return true
		}
		return false
	}, 2*time.Minute, 250*time.Millisecond, "backup archive did not complete")
	require.NotEmpty(t, archiveID)
	t.Logf("E12: backup archive ready: %s", archiveID)

	// Mutate post-backup state (attribute change + extra member + extra message).
	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel/member_attributes", map[string]any{
		"channel_id": backupGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"updates": []map[string]any{{"uid": "bkp-ops", "wake_mode": "always"}},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))
	status, body, err = rawPostJSON(ctx, "http://"+node1.APIAddr()+"/channel/subscriber_add", map[string]any{
		"channel_id": backupGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"member_specs": []map[string]any{{"uid": "bkp-post-only", "role": "agent"}},
	})
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status, string(body))

	// Restore archive across all three nodes.
	_, err = bc1.Restore(ctx, archiveID)
	require.NoError(t, err)
	t.Logf("E12: restore admitted for archive %s", archiveID)
	restoreDeadline := time.Now().Add(7 * time.Minute)
	var lastRawDash string
	var lastDashErr error
	lastLogAt := time.Time{}
	for {
		var rawDash struct {
			State struct {
				Revision      uint64 `json:"revision"`
				ActiveRestore *struct {
					ID        string `json:"id"`
					Status    string `json:"status"`
					LastError string `json:"last_error"`
					Slots     []struct {
						HashSlot  uint16 `json:"hash_slot"`
						Status    string `json:"status"`
						Attempt   uint32 `json:"attempt"`
						LastError string `json:"last_error"`
					} `json:"slots"`
				} `json:"active_restore"`
				History []struct {
					ID        string `json:"id"`
					Kind      string `json:"kind"`
					Status    string `json:"status"`
					LastError string `json:"last_error"`
				} `json:"history"`
			} `json:"state"`
		}
		dashErr := managerAuthedRequest(ctx, http.MethodGet, "http://"+node1.ManagerAddr()+"/manager/backups", mgrToken, nil, &rawDash)
		if dashErr != nil && strings.Contains(dashErr.Error(), "-> 401:") {
			mgrToken = loginManager(t, ctx, node1.ManagerAddr())
			dashErr = managerAuthedRequest(ctx, http.MethodGet, "http://"+node1.ManagerAddr()+"/manager/backups", mgrToken, nil, &rawDash)
		}
		lastDashErr = dashErr
		if dashErr == nil {
			counts := map[string]int{}
			sampleErr := ""
			if rawDash.State.ActiveRestore != nil {
				for _, sl := range rawDash.State.ActiveRestore.Slots {
					counts[sl.Status]++
					if sl.LastError != "" && sampleErr == "" {
						sampleErr = fmt.Sprintf("slot=%d attempt=%d err=%s", sl.HashSlot, sl.Attempt, sl.LastError)
					}
				}
			}
			summary := fmt.Sprintf("rev=%d active=%v counts=%v err=%q history=%+v", rawDash.State.Revision, rawDash.State.ActiveRestore != nil, counts, sampleErr, rawDash.State.History)
			lastRawDash = summary
			if time.Since(lastLogAt) >= 5*time.Second {
				statusStr := "<nil>"
				if rawDash.State.ActiveRestore != nil {
					statusStr = rawDash.State.ActiveRestore.Status + " (" + rawDash.State.ActiveRestore.LastError + ")"
				}
				t.Logf("E12 restore poll: rev=%d status=%s slots=%v sampleErr=%q", rawDash.State.Revision, statusStr, counts, sampleErr)
				lastLogAt = time.Now()
			}
			if rawDash.State.ActiveRestore == nil {
				done := false
				for _, h := range rawDash.State.History {
					if h.Kind == "restore" {
						if h.Status == "succeeded" {
							done = true
							break
						}
						if h.Status == "failed" || h.Status == "canceled" || h.Status == "cancelled" {
							t.Fatalf("restore terminated with status=%q lastError=%q history=%+v", h.Status, h.LastError, rawDash.State.History)
						}
					}
				}
				if done {
					t.Logf("E12: restore succeeded (rev=%d)", rawDash.State.Revision)
					break
				}
			}
		}
		if time.Now().After(restoreDeadline) {
			t.Fatalf("three-node restore did not finish: lastDash=%s lastErr=%v", lastRawDash, lastDashErr)
		}
		time.Sleep(500 * time.Millisecond)
	}

	require.NoError(t, cluster.WaitClusterReady(ctx))

	// Verify restored AgentGroup policy, members, routing, thread summaries, and loop guard!
	restoredPage, _ := getAllAgentGroupMembers(t, ctx, node2.APIAddr(), backupGroup, 50)
	require.Equal(t, uint16(3), restoredPage.AgentGroupPolicy.MaxConsecutiveAgentTurns)
	require.Equal(t, uint16(5), restoredPage.AgentGroupPolicy.MaxHopDepth)
	require.Len(t, restoredPage.Members, 4, "post-backup member must be rolled back")
	restoredByUID := make(map[string]struct {
		ActorKind string
		WakeMode  string
		ReadOnly  bool
	})
	for _, m := range restoredPage.Members {
		restoredByUID[m.UID] = struct {
			ActorKind string
			WakeMode  string
			ReadOnly  bool
		}{m.ActorKind, m.WakeMode, m.ReadOnly}
	}
	require.Equal(t, "targeted", restoredByUID["bkp-ops"].WakeMode, "bkp-ops wake_mode must revert to targeted")
	require.True(t, restoredByUID["bkp-ro"].ReadOnly, "bkp-ro read_only must remain true")

	// Verify persisted agent_routing survived restore.
	var bkpSync struct {
		Messages []struct {
			ClientMsgNo  string         `json:"client_msg_no"`
			AgentRouting map[string]any `json:"agent_routing"`
		} `json:"messages"`
	}
	_, err = suite.PostJSON(ctx, "http://"+node3.APIAddr()+"/channel/messagesync", map[string]any{
		"login_uid": "bkp-ops", "channel_id": backupGroup, "channel_type": frame.ChannelTypeAgentGroup, "limit": 20,
	}, &bkpSync)
	require.NoError(t, err)
	require.Len(t, bkpSync.Messages, 3)
	require.Equal(t, "tr-e12-bkp", bkpSync.Messages[0].AgentRouting["trace_id"])

	// Verify thread summary survived restore.
	var bkpSum struct {
		Summaries []struct {
			ReplyCount uint64 `json:"reply_count"`
		} `json:"summaries"`
	}
	_, err = suite.PostJSON(ctx, "http://"+node1.APIAddr()+"/channel/thread/summaries", map[string]any{
		"login_uid": "bkp-ops", "channel_id": backupGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"root_message_ids": []string{strconv.FormatInt(bkpRoot.MessageID, 10)},
	}, &bkpSum)
	require.NoError(t, err)
	require.Len(t, bkpSum.Summaries, 1)
	require.Equal(t, uint64(1), bkpSum.Summaries[0].ReplyCount)

	// Verify restored loop guard (2 pre-backup agent turns -> 3rd succeeds, 4th freezes with 31!).
	turn3AfterRestore := sendHTTP(t, ctx, node1.APIAddr(), map[string]any{
		"from_uid": "bkp-ops", "channel_id": backupGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e12-after-restore-3", "payload": b64Text("turn 3 after restore"),
	})
	require.Equal(t, reasonSuccess, turn3AfterRestore.Reason)
	turn4AfterRestore := sendHTTP(t, ctx, node2.APIAddr(), map[string]any{
		"from_uid": "bkp-coord", "channel_id": backupGroup, "channel_type": frame.ChannelTypeAgentGroup,
		"client_msg_no": "e12-after-restore-4", "payload": b64Text("turn 4 freezes"),
	})
	require.Equal(t, reasonAgentLoopLimitExceeded, turn4AfterRestore.Reason)

	info.Checks = append(info.Checks, "E12_three_node_backup_and_restore")
	passed = true
}

// =============================================================================
// Manager Auth Helpers for E11
// =============================================================================

func loginManager(t *testing.T, ctx context.Context, mgrAddr string) string {
	t.Helper()
	var res struct {
		AccessToken string `json:"access_token"`
	}
	_, err := suite.PostJSON(ctx, "http://"+mgrAddr+"/manager/login", map[string]any{
		"username": e2eManagerUser,
		"password": e2eManagerPass,
	}, &res)
	require.NoError(t, err)
	require.NotEmpty(t, res.AccessToken)
	return res.AccessToken
}

func managerAuthedRequest(ctx context.Context, method, targetURL, token string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s -> %d: %s", method, targetURL, resp.StatusCode, string(data))
	}
	if out != nil && len(data) > 0 {
		return json.Unmarshal(data, out)
	}
	return nil
}

func waitChannelLeaderAuth(t *testing.T, ctx context.Context, mgrAddr, token, channelID string, channelType uint8, wantLeader uint64) suite.ChannelRuntimeMeta {
	t.Helper()
	q := url.Values{
		"exact":        {"1"},
		"channel_id":   {channelID},
		"channel_type": {strconv.Itoa(int(channelType))},
	}
	var last suite.ChannelRuntimeMeta
	var lastErr error
	require.Eventually(t, func() bool {
		var page struct {
			Items []suite.ChannelRuntimeMeta `json:"items"`
		}
		lastErr = managerAuthedRequest(ctx, http.MethodGet, "http://"+mgrAddr+"/manager/channel-runtime-meta?"+q.Encode(), token, nil, &page)
		if lastErr != nil {
			return false
		}
		for _, item := range page.Items {
			if item.ChannelID == channelID && item.ChannelType == int64(channelType) {
				last = item
				if item.Leader != 0 && item.Status == "active" && item.WriteFenceToken == "" && item.ActiveTaskID == "" && (wantLeader == 0 || item.Leader == wantLeader) {
					return true
				}
			}
		}
		return false
	}, 45*time.Second, 200*time.Millisecond, "waitChannelLeaderAuth(%s, want=%d) last=%+v err=%v", channelID, wantLeader, last, lastErr)
	return last
}

func transferChannelLeaderAuth(t *testing.T, ctx context.Context, mgrAddr, token, channelID string, channelType uint8, targetNode uint64) {
	t.Helper()
	err := managerAuthedRequest(ctx, http.MethodPost, "http://"+mgrAddr+"/manager/channel-migrations/leader-transfer", token, map[string]any{
		"channel_id":   channelID,
		"channel_type": channelType,
		"target_node":  targetNode,
	}, nil)
	require.NoError(t, err, "transferChannelLeader %s -> node %d", channelID, targetNode)
}
