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
	"runtime"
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

type bridgeRunSummary struct {
	CompletedMessageID string `json:"completed_message_id"`
	CompletedText      string `json:"completed_text"`
	CancelledStatus    string `json:"cancelled_status,omitempty"`
	CancelledText      string `json:"cancelled_text,omitempty"`
}

type devSandboxEvidenceReport struct {
	Scenario              string             `json:"scenario"`
	Banner                devReadinessBanner `json:"banner"`
	ReadyzHTTPStatus      int                `json:"readyz_http_status"`
	ObjectPayloadBody     string             `json:"object_payload_body"`
	ObjectPayloadHint     string             `json:"object_payload_hint"`
	MissingChannelHint    string             `json:"missing_channel_hint"`
	MissingStreamBaseBody string             `json:"missing_stream_base_body"`
	MissingStreamBaseHint string             `json:"missing_stream_base_hint"`
	InvalidWakeStageHint  string             `json:"invalid_wake_stage_hint"`
	RecoveredMessageIDStr string             `json:"recovered_message_idstr"`
	RecoveredStreamText   string             `json:"recovered_stream_text"`
	TypeScriptBridge      bridgeRunSummary   `json:"typescript_bridge"`
	PythonBridge          bridgeRunSummary   `json:"python_bridge"`
	FullStackBffStarter   bridgeRunSummary   `json:"fullstack_bff_starter"`
	EphemeralDirCleaned   bool               `json:"ephemeral_dir_cleaned"`
}

func boundedDiagTail(data []byte) string {
	const maxBytes = 4096
	if len(data) <= maxBytes {
		return string(data)
	}
	return "...(truncated)...\n" + string(data[len(data)-maxBytes:])
}

func repoRootFromCaller(t *testing.T) string {
	t.Helper()
	_, currentFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Clean(filepath.Join(filepath.Dir(currentFile), "..", "..", "..", ".."))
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

func TestDevSubcommandBoots256SlotSingleNodeClusterSelfHealsErrorsAndCleansUp(t *testing.T) {
	s := suite.New(t)
	repoRoot := repoRootFromCaller(t)
	ports := suite.ReserveLoopbackPorts(t)
	apiPort := portFromAddr(t, ports.APIAddr)
	tcpPort := portFromAddr(t, ports.GatewayAddr)
	wsPort := portFromAddr(t, ports.WebSocketAddr)
	clusterPort := portFromAddr(t, ports.ClusterAddr)

	// Place a malformed ./wukongim.toml in the child's working directory to prove
	// `wukongim dev` isolates its single-node cluster config from working-directory files.
	workDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "wukongim.toml"), []byte("corrupt = [toml\n"), 0o600))

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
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
	// Strip harness-only WK_E2E_* variables per test/e2e/AGENTS.md while injecting
	// ambient WK_API_URL and WK_EXTERNAL_WSADDR values to prove `wukongim dev`
	// isolates its single-node cluster sandbox from host `WK_*` environment variables.
	filteredEnv := make([]string, 0, len(os.Environ())+2)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "WK_E2E_") {
			continue
		}
		filteredEnv = append(filteredEnv, entry)
	}
	cmd.Env = append(
		filteredEnv,
		"WK_API_URL=http://127.0.0.1:"+apiPort,
		"WK_EXTERNAL_WSADDR=ws://hijacked.invalid:9999",
	)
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

	// Step 1: Exercise AI self-healing 400 X-WK-Error-Hint diagnostics while preserving frozen legacy JSON envelopes.
	statusObjPayload, hdrObjPayload, bodyObjPayload := postJSON(t, httpClient, banner.APIURL+"/message/send",
		`{"from_uid":"ai-bot","channel_id":"room-dev-1","channel_type":2,"payload":{"type":1,"content":"raw-object"}}`)
	require.Equal(t, http.StatusBadRequest, statusObjPayload)
	require.JSONEq(t, `{"error":"invalid request"}`, string(bodyObjPayload))
	require.Contains(t, strings.ToLower(hdrObjPayload.Get("X-WK-Error-Hint")), "base64")

	statusMissingCh, hdrMissingCh, bodyMissingCh := postJSON(t, httpClient, banner.APIURL+"/message/event",
		`{"channel_id":"room-dev-1","channel_type":2,"from_uid":"ai-bot","client_msg_no":"missing-anchor","event_id":"e0","event_type":"stream.open","payload":{"kind":"text"}}`)
	require.Equal(t, http.StatusBadRequest, statusMissingCh, string(bodyMissingCh))
	require.Contains(t, string(bodyMissingCh), "channel not found")
	require.Contains(t, hdrMissingCh.Get("X-WK-Error-Hint"), "/channel")

	// Step 2: Provision token, verify /route was NOT hijacked by ambient WK_EXTERNAL_WSADDR, create group, and check stream hints.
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
	require.NotContains(t, string(routeBody), "hijacked.invalid")

	statusCh, _, bodyCh := postJSON(t, httpClient, banner.APIURL+"/channel",
		`{"channel_id":"room-dev-1","channel_type":2,"subscribers":["alice","ai-bot"]}`)
	require.Equal(t, http.StatusOK, statusCh, string(bodyCh))

	nonStreamPayload := base64.StdEncoding.EncodeToString([]byte(`{"type":1,"content":"user prompt"}`))
	statusPrompt, _, bodyPrompt := postJSON(t, httpClient, banner.APIURL+"/message/send",
		`{"from_uid":"ai-bot","channel_id":"room-dev-1","channel_type":2,"client_msg_no":"non-stream-msg","payload":"`+nonStreamPayload+`"}`)
	require.Equal(t, http.StatusOK, statusPrompt, string(bodyPrompt))

	statusMissingBase, hdrMissingBase, bodyMissingBase := postJSON(t, httpClient, banner.APIURL+"/message/event",
		`{"channel_id":"room-dev-1","channel_type":2,"from_uid":"ai-bot","client_msg_no":"non-stream-msg","event_id":"e1","event_type":"stream.open","payload":{"kind":"text"}}`)
	require.Equal(t, http.StatusBadRequest, statusMissingBase)
	require.Contains(t, string(bodyMissingBase), "committed stream base message required")
	require.Contains(t, hdrMissingBase.Get("X-WK-Error-Hint"), "setting=2")

	statusBadWake, hdrBadWake, _ := postJSON(t, httpClient, banner.APIURL+"/message/event",
		`{"channel_id":"room-dev-1","channel_type":2,"from_uid":"ai-bot","client_msg_no":"non-stream-msg","event_id":"e2","event_type":"stream.delta","wake_uids":["coder"],"payload":{"kind":"text","delta":"x"}}`)
	require.Equal(t, http.StatusBadRequest, statusBadWake)
	require.Contains(t, hdrBadWake.Get("X-WK-Error-Hint"), "stream.finish")

	// Step 3: Complete raw HTTP durable AI stream + /channel/messagesync recovery.
	basePayload := base64.StdEncoding.EncodeToString([]byte(`{"type":1,"content":""}`))
	statusSend, _, bodySend := postJSON(t, httpClient, banner.APIURL+"/message/send",
		`{"from_uid":"ai-bot","channel_id":"room-dev-1","channel_type":2,"client_msg_no":"stream-dev-1","setting":2,"payload":"`+basePayload+`"}`)
	require.Equal(t, http.StatusOK, statusSend, string(bodySend))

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
	streamMsgIdx := -1
	for i := range syncRes.Messages {
		if syncRes.Messages[i].ClientMsgNo == "stream-dev-1" {
			streamMsgIdx = i
			break
		}
	}
	require.NotEqual(t, -1, streamMsgIdx)
	msg := syncRes.Messages[streamMsgIdx]
	_, parseUintErr := strconv.ParseUint(msg.MessageIDStr, 10, 64)
	require.NoError(t, parseUintErr)
	require.NotNil(t, msg.EventMeta)
	require.True(t, msg.EventMeta.Completed)
	recoveredText := msg.EventMeta.Events[0].Snapshot.Text
	require.Equal(t, "Hello from wukongim dev!", recoveredText)

	// Step 4: Verify zero-dependency TypeScript and Python trusted-backend AI stream bridges live against `wukongim dev`.
	tsModulePath := filepath.ToSlash(filepath.Join(repoRoot, "docs-site", "examples", "ai-stream-backend-ts", "src", "index.mjs"))
	tsScript := `
import { WuKongBackendClient } from ` + strconv.Quote("file://"+tsModulePath) + `;
const wk = new WuKongBackendClient({ apiUrl: process.env.WK_TEST_API_URL });
async function* fullStream() {
  yield 'TS ';
  yield 'durable ';
  yield 'stream!';
}
const done = await wk.pipeTextStream({
  fromUid: 'ai-bot',
  channelId: 'room-dev-1',
  channelType: 2,
  clientMsgNo: 'ts-bridge-msg-1',
  stream: fullStream(),
});
const ac = new AbortController();
async function* partialStream() {
  yield 'TS stopped ';
  ac.abort();
  yield 'never-sent';
}
const cancelled = await wk.pipeTextStream({
  fromUid: 'ai-bot',
  channelId: 'room-dev-1',
  channelType: 2,
  clientMsgNo: 'ts-bridge-cancel-1',
  stream: partialStream(),
  signal: ac.signal,
  flushIntervalMs: 0,
});
const synced = await wk.syncChannelMessages({
  loginUid: 'alice',
  channelId: 'room-dev-1',
  channelType: 2,
  limit: 20,
});
const found = synced.messages.find((m) => m.clientMsgNo === 'ts-bridge-msg-1');
if (!found || found.streamText !== 'TS durable stream!' || found.messageId !== done.messageId) {
  throw new Error('TS sync mismatch: ' + JSON.stringify(found));
}
console.log(JSON.stringify({
  completed_message_id: done.messageId,
  completed_text: found.streamText,
  cancelled_status: cancelled.status,
  cancelled_text: cancelled.text,
}));
`
	tsCmd := exec.CommandContext(ctx, "node", "--input-type=module", "-e", tsScript)
	tsCmd.Env = append(os.Environ(), "WK_TEST_API_URL="+banner.APIURL)
	tsOut, tsErr := tsCmd.CombinedOutput()
	require.NoError(t, tsErr, "TS bridge failed:\n%s", boundedDiagTail(tsOut))
	var tsSummary bridgeRunSummary
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(tsOut), &tsSummary))
	require.Equal(t, "TS durable stream!", tsSummary.CompletedText)
	require.Equal(t, "cancelled", tsSummary.CancelledStatus)
	require.Equal(t, "TS stopped ", tsSummary.CancelledText)

	pyPkgRoot := filepath.Join(repoRoot, "docs-site", "examples", "ai-stream-backend-python")
	pyScript := `
import asyncio, json, os, sys
sys.path.insert(0, ` + strconv.Quote(pyPkgRoot) + `)
from wukongim_ai_backend import WuKongBackendClient

async def main():
    wk = WuKongBackendClient(api_url=os.environ["WK_TEST_API_URL"])
    async def chunks():
        for token in ["Python ", "durable ", "stream!"]:
            yield token
    done = await wk.pipe_text_stream_async(
        from_uid="ai-bot",
        channel_id="room-dev-1",
        channel_type=2,
        client_msg_no="py-bridge-msg-1",
        stream=chunks(),
    )
    synced = wk.sync_channel_messages(login_uid="alice", channel_id="room-dev-1", channel_type=2, limit=20)
    found = next((m for m in synced.messages if m.client_msg_no == "py-bridge-msg-1"), None)
    assert found is not None and found.stream_text == "Python durable stream!" and found.message_id == done.message_id, found
    print(json.dumps({"completed_message_id": done.message_id, "completed_text": found.stream_text}))

asyncio.run(main())
`
	pyCmd := exec.CommandContext(ctx, "python3", "-c", pyScript)
	pyCmd.Env = append(os.Environ(), "WK_TEST_API_URL="+banner.APIURL)
	pyOut, pyErr := pyCmd.CombinedOutput()
	require.NoError(t, pyErr, "Python bridge failed:\n%s", boundedDiagTail(pyOut))
	var pySummary bridgeRunSummary
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(pyOut), &pySummary))
	require.Equal(t, "Python durable stream!", pySummary.CompletedText)

	// Step 5: Verify full-stack AI streaming web quickstart BFF live against `wukongim dev`
	// (/api/session -> /api/chat/send -> /api/chat/stop -> /api/chat/history reload recovery).
	bffModulePath := filepath.ToSlash(filepath.Join(repoRoot, "docs-site", "examples", "ai-streaming-web-quickstart", "src", "server", "bff.mjs"))
	bffScript := `
import { WuKongBackendClient } from ` + strconv.Quote("file://"+tsModulePath) + `;
import { createAiChatBff } from ` + strconv.Quote("file://"+bffModulePath) + `;
const backend = new WuKongBackendClient({ apiUrl: process.env.WK_TEST_API_URL });
async function* slowModelStream(prompt, signal) {
  if (prompt.includes('STOP_ME')) {
    yield 'Partial answer before stop.';
    await new Promise((resolve) => {
      const t = setTimeout(resolve, 10000);
      signal?.addEventListener('abort', () => { clearTimeout(t); resolve(); }, { once: true });
    });
    return;
  }
  yield 'Full-stack ';
  yield 'BFF reply!';
}
const bff = createAiChatBff({ backend, createModelStream: slowModelStream });
const post = (path, body) => bff.handleRequest(new Request('http://127.0.0.1:4173' + path, {
  method: 'POST',
  headers: { host: '127.0.0.1:4173', origin: 'http://127.0.0.1:4173', 'content-type': 'application/json' },
  body: JSON.stringify(body),
}));
const sess = await (await post('/api/session', { uid: 'webuser' })).json();
const fullRun = await (await post('/api/chat/send', { uid: 'webuser', channelId: sess.channelId, prompt: 'Hello full-stack' })).json();
await bff.waitForRun(fullRun.clientMsgNo);
const stopRun = await (await post('/api/chat/send', { uid: 'webuser', channelId: sess.channelId, prompt: 'STOP_ME now' })).json();
await new Promise((r) => setTimeout(r, 80));
const stopRes = await (await post('/api/chat/stop', { channelId: sess.channelId, clientMsgNo: stopRun.clientMsgNo })).json();
if (!stopRes.stopped) throw new Error('expected active run stop=true');
const cancelledOutcome = await bff.waitForRun(stopRun.clientMsgNo);
const hist = await (await post('/api/chat/history', { uid: 'webuser', channelId: sess.channelId, limit: 20 })).json();
const fullMsg = hist.messages.find((m) => m.clientMsgNo === fullRun.clientMsgNo);
const cancelMsg = hist.messages.find((m) => m.clientMsgNo === stopRun.clientMsgNo);
if (!fullMsg || fullMsg.streamText !== 'Full-stack BFF reply!') {
  throw new Error('unexpected full-stack history: ' + JSON.stringify(hist.messages));
}
console.log(JSON.stringify({
  completed_message_id: fullMsg.messageId,
  completed_text: fullMsg.streamText,
  cancelled_status: cancelledOutcome?.status ?? 'cancelled',
  cancelled_text: cancelMsg?.streamText ?? '',
}));
`
	bffCmd := exec.CommandContext(ctx, "node", "--input-type=module", "-e", bffScript)
	bffCmd.Env = append(os.Environ(), "WK_TEST_API_URL="+banner.APIURL)
	bffOut, bffErr := bffCmd.CombinedOutput()
	require.NoError(t, bffErr, "Full-stack BFF starter failed:\n%s", boundedDiagTail(bffOut))
	var bffSummary bridgeRunSummary
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(bffOut), &bffSummary))
	require.Equal(t, "Full-stack BFF reply!", bffSummary.CompletedText)
	require.Equal(t, "cancelled", bffSummary.CancelledStatus)
	require.Contains(t, bffSummary.CancelledText, "Partial answer before stop.")

	// Step 5: Graceful SIGTERM shutdown and ephemeral directory cleanup proof.
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	select {
	case waitErr := <-exited:
		require.NoError(t, waitErr, "stderr:\n%s", stderr.String())
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for wukongim dev graceful exit\nstderr:\n%s", stderr.String())
	}

	_, statAfterErr := os.Stat(banner.DataDir)
	require.True(t, os.IsNotExist(statAfterErr), "expected ephemeral data_dir %q to be cleaned up, got err=%v", banner.DataDir, statAfterErr)

	// Step 6: Produce verifiable JSON artifact.
	reportPath := strings.TrimSpace(os.Getenv("WK_E2E_DEV_SANDBOX_REPORT"))
	if reportPath == "" {
		reportPath = filepath.Join(t.TempDir(), "dev-sandbox-report.json")
	}
	require.NoError(t, os.MkdirAll(filepath.Dir(reportPath), 0o755))
	report := devSandboxEvidenceReport{
		Scenario:              "message/dev_sandbox",
		Banner:                banner,
		ReadyzHTTPStatus:      readyResp.StatusCode,
		ObjectPayloadBody:     strings.TrimSpace(string(bodyObjPayload)),
		ObjectPayloadHint:     hdrObjPayload.Get("X-WK-Error-Hint"),
		MissingChannelHint:    hdrMissingCh.Get("X-WK-Error-Hint"),
		MissingStreamBaseBody: strings.TrimSpace(string(bodyMissingBase)),
		MissingStreamBaseHint: hdrMissingBase.Get("X-WK-Error-Hint"),
		InvalidWakeStageHint:  hdrBadWake.Get("X-WK-Error-Hint"),
		RecoveredMessageIDStr: msg.MessageIDStr,
		RecoveredStreamText:   recoveredText,
		TypeScriptBridge:      tsSummary,
		PythonBridge:          pySummary,
		FullStackBffStarter:   bffSummary,
		EphemeralDirCleaned:   os.IsNotExist(statAfterErr),
	}
	encodedReport, err := json.MarshalIndent(report, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(reportPath, append(encodedReport, '\n'), 0o644))
}
