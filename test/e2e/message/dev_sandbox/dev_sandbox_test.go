//go:build e2e

package dev_sandbox_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/stretchr/testify/require"
)

type devReadinessBanner struct {
	Status        string `json:"status"`
	Topology      string `json:"topology"`
	HashSlotCount int    `json:"hash_slot_count"`
	NodeID        uint64 `json:"node_id"`
	DataDir       string `json:"data_dir"`
	Ephemeral     bool   `json:"ephemeral"`
	APIURL        string `json:"api_url"`
	ReadyzURL     string `json:"readyz_url"`
	WSURL         string `json:"ws_url"`
	TCPAddr       string `json:"tcp_addr"`
}

type devSandboxEvidenceReport struct {
	Scenario              string             `json:"scenario"`
	Banner                devReadinessBanner `json:"banner"`
	ReadyzHTTPStatus      int                `json:"readyz_http_status"`
	ObjectPayloadError    string             `json:"object_payload_error"`
	ObjectPayloadHint     string             `json:"object_payload_hint"`
	MissingChannelHint    string             `json:"missing_channel_hint"`
	MissingStreamBaseBody string             `json:"missing_stream_base_body"`
	MissingStreamBaseHint string             `json:"missing_stream_base_hint"`
	NestedAgentRoutingMsg string             `json:"nested_agent_routing_msg"`
	RecoveredMessageIDStr string             `json:"recovered_message_idstr"`
	RecoveredStreamText   string             `json:"recovered_stream_text"`
	EphemeralDirCleaned   bool               `json:"ephemeral_dir_cleaned"`
}

func portFromAddr(t *testing.T, addr string) string {
	t.Helper()
	_, port, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	return port
}

func postJSON(t *testing.T, client *http.Client, url string, rawBody string) (int, http.Header, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(rawBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	require.NoError(t, err)
	return resp.StatusCode, resp.Header.Clone(), body
}

func TestDevSubcommandBoots256SlotClusterSelfHealsErrorsAndCleansUp(t *testing.T) {
	s := suite.New(t)
	ports := suite.ReserveLoopbackPorts(t)
	apiPort := portFromAddr(t, ports.APIAddr)
	tcpPort := portFromAddr(t, ports.GatewayAddr)
	wsPort := portFromAddr(t, ports.WebSocketAddr)
	clusterPort := portFromAddr(t, ports.ClusterAddr)

	// Place a malformed ./wukongim.toml in the child's working directory to prove
	// `wukongim dev` isolates its sandbox config from host working-directory files.
	workDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "wukongim.toml"), []byte("corrupt = [toml\n"), 0o600))

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	cmd := exec.CommandContext(
		ctx,
		s.BinaryPath(),
		"dev",
		"--output", "json",
		"--api-port", apiPort,
		"--tcp-port", tcpPort,
		"--ws-port", wsPort,
		"--cluster-port", clusterPort,
	)
	cmd.Dir = workDir
	// Strip harness-only WK_E2E_* variables per test/e2e/AGENTS.md while setting a
	// downstream application WK_API_URL variable to prove `wukongim dev` tolerates
	// ambient client/BFF .env variables in AI coding sandboxes.
	filteredEnv := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "WK_E2E_") {
			continue
		}
		filteredEnv = append(filteredEnv, entry)
	}
	cmd.Env = append(filteredEnv, "WK_API_URL=http://127.0.0.1:"+apiPort)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdoutPipe, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())

	exited := make(chan error, 1)
	bannerCh := make(chan devReadinessBanner, 1)
	scanErrCh := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdoutPipe)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if !strings.HasPrefix(line, "{") {
				continue
			}
			var parsed devReadinessBanner
			if err := json.Unmarshal([]byte(line), &parsed); err == nil && parsed.Status == "ready" {
				select {
				case bannerCh <- parsed:
				default:
				}
			}
		}
		if err := scanner.Err(); err != nil {
			scanErrCh <- err
		}
	}()
	go func() {
		exited <- cmd.Wait()
	}()
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Signal(syscall.SIGTERM)
		}
	})

	var banner devReadinessBanner
	select {
	case banner = <-bannerCh:
	case waitErr := <-exited:
		t.Fatalf("wukongim dev exited before readiness: %v\nstderr:\n%s", waitErr, stderr.String())
	case scanErr := <-scanErrCh:
		t.Fatalf("scan stdout: %v\nstderr:\n%s", scanErr, stderr.String())
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for wukongim dev readiness JSON\nstderr:\n%s", stderr.String())
	}

	require.Equal(t, "single-node cluster", banner.Topology)
	require.Equal(t, 256, banner.HashSlotCount)
	require.Equal(t, uint64(1), banner.NodeID)
	require.True(t, banner.Ephemeral)
	require.DirExists(t, banner.DataDir)

	httpClient := &http.Client{Timeout: 5 * time.Second}
	readyResp, err := httpClient.Get(banner.ReadyzURL)
	require.NoError(t, err)
	readyBody, err := io.ReadAll(readyResp.Body)
	_ = readyResp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, readyResp.StatusCode, string(readyBody))

	// Step 1: Exercise AI self-healing 400 diagnostics on live HTTP endpoints.
	status1, hdr1, body1 := postJSON(t, httpClient, banner.APIURL+"/message/send",
		`{"from_uid":"ai-bot","channel_id":"room-dev-1","channel_type":2,"payload":{"type":1,"content":"raw-object"}}`)
	require.Equal(t, http.StatusBadRequest, status1)
	require.Contains(t, strings.ToLower(string(body1)), "base64")
	require.Contains(t, strings.ToLower(hdr1.Get("X-WK-Error-Hint")), "base64")

	statusMissingCh, hdrMissingCh, bodyMissingCh := postJSON(t, httpClient, banner.APIURL+"/message/event",
		`{"channel_id":"room-dev-1","channel_type":2,"from_uid":"ai-bot","client_msg_no":"missing-anchor","event_id":"e0","event_type":"stream.open","payload":{"kind":"text"}}`)
	require.Equal(t, http.StatusBadRequest, statusMissingCh, string(bodyMissingCh))
	require.Contains(t, string(bodyMissingCh), "channel not found")
	require.Contains(t, hdrMissingCh.Get("X-WK-Error-Hint"), "/channel")

	status3, _, body3 := postJSON(t, httpClient, banner.APIURL+"/message/event",
		`{"channel_id":"room-dev-1","channel_type":12,"from_uid":"ai-bot","client_msg_no":"m1","event_id":"e2","event_type":"stream.finish","payload":{"snapshot":{"kind":"text","text":"hi"}},"agent_routing":{"wake_uids":["coder"]}}`)
	require.Equal(t, http.StatusBadRequest, status3)
	require.Contains(t, string(body3), "wake_uids")

	// Step 2: Self-heal and complete a full token + route + group + durable AI stream + messagesync recovery flow.
	statusTok, _, bodyTok := postJSON(t, httpClient, banner.APIURL+"/user/token",
		`{"uid":"alice","token":"alice-dev-secret","device_flag":1,"device_level":1}`)
	require.Equal(t, http.StatusOK, statusTok, string(bodyTok))

	routeResp, err := httpClient.Get(banner.APIURL + "/route?uid=alice")
	require.NoError(t, err)
	routeBody, err := io.ReadAll(routeResp.Body)
	_ = routeResp.Body.Close()
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, routeResp.StatusCode, string(routeBody))
	require.Contains(t, string(routeBody), wsPort)

	statusCh, _, bodyCh := postJSON(t, httpClient, banner.APIURL+"/channel",
		`{"channel_id":"room-dev-1","channel_type":2,"subscribers":["alice","ai-bot"]}`)
	require.Equal(t, http.StatusOK, statusCh, string(bodyCh))

	// Commit a non-stream message (forgetting setting=2) and verify `/message/event`
	// diagnoses the missing `setting=2` stream anchor via ErrStreamBaseRequired + X-WK-Error-Hint.
	nonStreamPayload := base64.StdEncoding.EncodeToString([]byte(`{"type":1,"content":"user prompt"}`))
	statusPrompt, _, bodyPrompt := postJSON(t, httpClient, banner.APIURL+"/message/send",
		`{"from_uid":"ai-bot","channel_id":"room-dev-1","channel_type":2,"client_msg_no":"non-stream-msg","payload":"`+nonStreamPayload+`"}`)
	require.Equal(t, http.StatusOK, statusPrompt, string(bodyPrompt))

	status2, hdr2, body2 := postJSON(t, httpClient, banner.APIURL+"/message/event",
		`{"channel_id":"room-dev-1","channel_type":2,"from_uid":"ai-bot","client_msg_no":"non-stream-msg","event_id":"e1","event_type":"stream.open","payload":{"kind":"text"}}`)
	require.Equal(t, http.StatusBadRequest, status2)
	require.Contains(t, string(body2), "committed stream base message required")
	require.Contains(t, hdr2.Get("X-WK-Error-Hint"), "setting=2")

	basePayload := base64.StdEncoding.EncodeToString([]byte(`{"type":1,"content":""}`))
	statusSend, _, bodySend := postJSON(t, httpClient, banner.APIURL+"/message/send",
		`{"from_uid":"ai-bot","channel_id":"room-dev-1","channel_type":2,"client_msg_no":"stream-dev-1","setting":2,"payload":"`+basePayload+`"}`)
	require.Equal(t, http.StatusOK, statusSend, string(bodySend))
	var sendRes struct {
		Reason int `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(bodySend, &sendRes))
	require.Equal(t, 1, sendRes.Reason)

	for idx, ev := range []string{
		`{"channel_id":"room-dev-1","channel_type":2,"from_uid":"ai-bot","client_msg_no":"stream-dev-1","event_id":"ev-open","event_key":"main","event_type":"stream.open","visibility":"public","payload":{"kind":"text"}}`,
		`{"channel_id":"room-dev-1","channel_type":2,"from_uid":"ai-bot","client_msg_no":"stream-dev-1","event_id":"ev-d1","event_key":"main","event_type":"stream.delta","visibility":"public","payload":{"kind":"text","delta":"Hello from "}}`,
		`{"channel_id":"room-dev-1","channel_type":2,"from_uid":"ai-bot","client_msg_no":"stream-dev-1","event_id":"ev-d2","event_key":"main","event_type":"stream.delta","visibility":"public","payload":{"kind":"text","delta":"wukongim dev!"}}`,
		`{"channel_id":"room-dev-1","channel_type":2,"from_uid":"ai-bot","client_msg_no":"stream-dev-1","event_id":"ev-fin","event_key":"main","event_type":"stream.finish","visibility":"public","payload":{"snapshot":{"kind":"text","text":"Hello from wukongim dev!"}}}`,
	} {
		st, _, b := postJSON(t, httpClient, banner.APIURL+"/message/event", ev)
		require.Equal(t, http.StatusOK, st, "event %d: %s", idx, string(b))
	}

	statusSync, _, bodySync := postJSON(t, httpClient, banner.APIURL+"/channel/messagesync",
		`{"login_uid":"alice","channel_id":"room-dev-1","channel_type":2,"start_message_seq":0,"end_message_seq":0,"limit":10,"pull_mode":1,"event_summary_mode":"full"}`)
	require.Equal(t, http.StatusOK, statusSync, string(bodySync))

	var syncRes struct {
		Messages []struct {
			MessageIDStr string `json:"message_idstr"`
			ClientMsgNo  string `json:"client_msg_no"`
			EventMeta    *struct {
				Completed bool `json:"completed"`
				Events    []struct {
					EventKey string `json:"event_key"`
					Snapshot struct {
						Text string `json:"text"`
					} `json:"snapshot"`
				} `json:"events"`
			} `json:"event_meta"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(bodySync, &syncRes))
	require.GreaterOrEqual(t, len(syncRes.Messages), 2)
	var streamMsgIdx = -1
	for i := range syncRes.Messages {
		if syncRes.Messages[i].ClientMsgNo == "stream-dev-1" {
			streamMsgIdx = i
			break
		}
	}
	require.NotEqual(t, -1, streamMsgIdx, "expected stream-dev-1 in messagesync response: %s", string(bodySync))
	msg := syncRes.Messages[streamMsgIdx]
	require.NotEmpty(t, msg.MessageIDStr)
	_, parseUintErr := strconv.ParseUint(msg.MessageIDStr, 10, 64)
	require.NoError(t, parseUintErr)
	require.NotNil(t, msg.EventMeta)
	require.True(t, msg.EventMeta.Completed)
	require.NotEmpty(t, msg.EventMeta.Events)
	recoveredText := msg.EventMeta.Events[0].Snapshot.Text
	require.Equal(t, "Hello from wukongim dev!", recoveredText)

	// Step 3: Graceful SIGTERM shutdown and ephemeral directory cleanup proof.
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	select {
	case waitErr := <-exited:
		require.NoError(t, waitErr, "stderr:\n%s", stderr.String())
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for wukongim dev graceful exit\nstderr:\n%s", stderr.String())
	}

	_, statAfterErr := os.Stat(banner.DataDir)
	require.True(t, os.IsNotExist(statAfterErr), "expected ephemeral data_dir %q to be cleaned up, got err=%v", banner.DataDir, statAfterErr)

	// Step 4: Produce verifiable JSON artifact.
	reportPath := strings.TrimSpace(os.Getenv("WK_E2E_DEV_SANDBOX_REPORT"))
	if reportPath == "" {
		reportPath = filepath.Join(t.TempDir(), "dev-sandbox-report.json")
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(reportPath), 0o755))
	report := devSandboxEvidenceReport{
		Scenario:              "message/dev_sandbox",
		Banner:                banner,
		ReadyzHTTPStatus:      readyResp.StatusCode,
		ObjectPayloadError:    strings.TrimSpace(string(body1)),
		ObjectPayloadHint:     hdr1.Get("X-WK-Error-Hint"),
		MissingChannelHint:    hdrMissingCh.Get("X-WK-Error-Hint"),
		MissingStreamBaseBody: strings.TrimSpace(string(body2)),
		MissingStreamBaseHint: hdr2.Get("X-WK-Error-Hint"),
		NestedAgentRoutingMsg: strings.TrimSpace(string(body3)),
		RecoveredMessageIDStr: msg.MessageIDStr,
		RecoveredStreamText:   recoveredText,
		EphemeralDirCleaned:   os.IsNotExist(statAfterErr),
	}
	encodedReport, err := json.MarshalIndent(report, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(reportPath, append(encodedReport, '\n'), 0o644))
}
