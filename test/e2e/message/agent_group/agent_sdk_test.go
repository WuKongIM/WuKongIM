//go:build e2e

package agent_group_e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WuKongIM/WuKongIM/test/e2e/suite"
	"github.com/stretchr/testify/require"
)

// TestAgentWorkerPythonAndTypeScriptSDKsWithRealCluster exercises the zero-dependency
// Python (wukongim_agent_worker) and TypeScript/Node (@wukongim/agent-worker-example)
// SDKs collaborating across languages on a real WuKongIM single-node cluster:
//  1. TS AgentGroupControlClient provisions tokens and creates an AgentGroup (12).
//  2. Human wakes Python planner -> Python streams deltas + stream.finish waking TS coder.
//  3. TS coder ignores stream.delta, wakes on stream.finish, replies in a derived Thread (13) waking Python.
//  4. TS coder wakes offline agent:py_sleeper -> WuKongIM delivers msg.offline Webhook to Python ColdStartWebhookServer.
//  5. Pushing past max_consecutive_agent_turns triggers LoopLimitError (reason_code=31) AND agent.loop_limit Webhook.
func TestAgentWorkerPythonAndTypeScriptSDKsWithRealCluster(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available in PATH")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not available in PATH")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	repoRoot, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	require.NoError(t, err)
	pyRoot := filepath.Join(repoRoot, "docs-site", "examples", "agent-worker-python")
	tsRoot := filepath.Join(repoRoot, "docs-site", "examples", "agent-worker-ts")

	// Reserve a loopback address for the Python ColdStartWebhookServer BEFORE starting the cluster
	// so WuKongIM's webhook.http_addr points directly at it.
	webhookAddr := reserveLoopbackAddr(t)
	webhookURL := fmt.Sprintf("http://%s/webhook", webhookAddr)

	cluster := suite.New(t).StartStaticCluster(1,
		suite.WithWebSocketGateway(),
		suite.WithNodeConfigOverrides(1, map[string]string{
			"WK_CLUSTER_HASH_SLOT_COUNT":    "256",
			"WK_CLUSTER_INITIAL_SLOT_COUNT": "8",
			"WK_CLUSTER_CHANNEL_REPLICA_N":  "1",
			"WK_GATEWAY_TOKEN_AUTH_ON":      "true",
			"WK_WEBHOOK_HTTP_ADDR":          webhookURL,
			"WK_WEBHOOK_FOCUS_EVENTS":       `["msg.offline","agent.loop_limit"]`,
		}),
	)
	require.NoError(t, cluster.WaitClusterReady(ctx))
	node := cluster.MustNode(1)
	apiURL := "http://" + node.APIAddr()
	wsURL := node.WebSocketURL()
	require.NotEmpty(t, wsURL)

	info := agentGroupSuiteInfo{Name: "agent_worker_python_and_ts_sdks", Nodes: 1}
	defer func() {
		recordSuiteReport(t, info)
	}()

	tmpDir := t.TempDir()
	pyReportPath := filepath.Join(tmpDir, "py-events.json")
	tsReportPath := filepath.Join(tmpDir, "ts-events.json")

	// 1) Launch Python agent:py_planner + ColdStartWebhookServer in one clean Python harness script.
	pyScript := filepath.Join(tmpDir, "py_worker_e2e.py")
	require.NoError(t, os.WriteFile(pyScript, []byte(`
import asyncio, json, os, sys
from wukongim_agent_worker import (
    AgentWorker,
    ColdStartWebhookServer,
    LoopLimitError,
)

async def main():
    api_url = os.environ["WK_API_URL"]
    ws_url = os.environ["WK_WS_URL"]
    wh_host, wh_port = os.environ["WK_WH_ADDR"].rsplit(":", 1)
    report_path = os.environ["PY_REPORT_PATH"]
    room_id = os.environ["WK_ROOM_ID"]

    state = {
        "wakeups": [],
        "offline_webhooks": [],
        "loop_limit_webhooks": [],
        "thread_synced_texts": [],
        "loop_limit_caught": False,
    }
    done = asyncio.Event()

    async def on_offline(ev):
        state["offline_webhooks"].append({
            "channel_id": ev.channel_id,
            "from_uid": ev.from_uid,
            "to_uids": ev.to_uids,
            "message_id": ev.message_id,
        })
        maybe_finish()

    async def on_loop(ev):
        state["loop_limit_webhooks"].append({
            "channel_id": ev.channel_id,
            "from_uid": ev.from_uid,
            "consecutive_agent_turns": ev.consecutive_agent_turns,
            "max_consecutive_agent_turns": ev.max_consecutive_agent_turns,
        })
        maybe_finish()

    def maybe_finish():
        has_thread = any(w.get("thread_root_message_id") for w in state["wakeups"])
        has_sleeper = any("agent:py_sleeper" in e["to_uids"] for e in state["offline_webhooks"])
        has_loop_wh = len(state["loop_limit_webhooks"]) > 0
        if has_thread and has_sleeper and has_loop_wh and state["loop_limit_caught"]:
            done.set()

    wh = ColdStartWebhookServer(
        host=wh_host,
        port=int(wh_port),
        on_offline_wakeup=on_offline,
        on_loop_limit=on_loop,
    )
    await wh.start()

    worker = AgentWorker(
        api_url=api_url,
        ws_url=ws_url,
        uid="agent:py_planner",
        token="tok-py-planner",
        register_token=True,
        channel_filter=room_id,
    )

    async def handle_wakeup(ctx):
        state["wakeups"].append({
            "kind": ctx.event.kind,
            "channel_id": ctx.event.channel_id,
            "channel_type": ctx.event.channel_type,
            "parent_channel_id": ctx.parent_channel_id,
            "thread_root_message_id": ctx.thread_root_message_id,
            "from_uid": ctx.event.from_uid,
            "message_id": ctx.event.message_id,
            "text": ctx.event.text,
            "trace_id": ctx.trace_id,
        })
        if ctx.event.from_uid == "alice":
            # Stream reply and defer wakeup to TypeScript coder on stream.finish!
            async def gen():
                yield "Plan step 1: "
                await asyncio.sleep(0.05)
                yield "implement rate limiter."
            await ctx.stream_reply(gen(), wake_uids=["agent:ts_coder"])
        elif ctx.thread_root_message_id:
            # Received Thread wakeup from TypeScript coder -> sync Thread history and push main room past anti-loop cap.
            msgs = await ctx.sync_history(limit=20)
            state["thread_synced_texts"] = [m.get("text", "") for m in msgs]
            # Send turns on main room until LoopLimitError (reason_code=31) triggers!
            for idx in range(6):
                try:
                    await worker.send(
                        channel_id=room_id,
                        text=f"py follow-up turn {idx + 1}",
                        wake_uids=["agent:ts_coder"],
                        trace_id=ctx.trace_id or "tr-sdk-e2e",
                        causation_msg_id=ctx.event.message_id,
                    )
                except LoopLimitError as exc:
                    if exc.reason_code == 31:
                        state["loop_limit_caught"] = True
                        break
            maybe_finish()

    worker.on_wakeup(handle_wakeup)
    await worker.start()
    print("PY_READY", flush=True)

    try:
        await asyncio.wait_for(done.wait(), timeout=30.0)
    finally:
        with open(report_path, "w", encoding="utf-8") as f:
            json.dump(state, f, indent=2)
        await worker.close()
        await wh.close()

asyncio.run(main())
`), 0o644))

	// 2) Write Node/TS harness script importing docs-site/examples/agent-worker-ts/src/index.mjs directly.
	tsScript := filepath.Join(tmpDir, "ts_worker_e2e.mjs")
	tsImportPath := filepath.Join(tsRoot, "src", "index.mjs")
	require.NoError(t, os.WriteFile(tsScript, []byte(fmt.Sprintf(`
import fs from 'node:fs';
import {
  AgentGroupControlClient,
  AgentWorker,
  LoopLimitError,
} from %q;

const apiUrl = process.env.WK_API_URL;
const wsUrl = process.env.WK_WS_URL;
const roomId = process.env.WK_ROOM_ID;
const reportPath = process.env.TS_REPORT_PATH;

const control = new AgentGroupControlClient({ apiUrl });
await control.registerToken({ uid: 'alice', token: 'tok-alice', deviceFlag: 1, deviceLevel: 1 });
await control.registerToken({ uid: 'agent:py_sleeper', token: 'tok-sleeper', deviceFlag: 1, deviceLevel: 1 });

await control.createAgentGroup({
  channelId: roomId,
  reset: true,
  policy: { maxConsecutiveAgentTurns: 3, maxHopDepth: 5 },
  memberSpecs: [
    { uid: 'alice', role: 'human' },
    { uid: 'agent:py_planner', role: 'agent' },
    { uid: 'agent:ts_coder', role: 'agent' },
    { uid: 'agent:py_sleeper', role: 'agent' },
  ],
});

const state = {
  wakeups: [],
  sawDelta: false,
  sentThreadReply: false,
  wokeSleeper: false,
  loopLimitCaught: false,
};

let resolveDone;
const done = new Promise((r) => { resolveDone = r; });

const worker = new AgentWorker({
  apiUrl,
  wsUrl,
  uid: 'agent:ts_coder',
  token: 'tok-ts-coder',
  registerToken: true,
  channelFilter: roomId,
});

worker.onWakeup(async (ctx) => {
  if (ctx.event.eventType === 'stream.delta') {
    state.sawDelta = true;
  }
  state.wakeups.push({
    kind: ctx.event.kind,
    eventType: ctx.event.eventType,
    channelId: ctx.event.channelId,
    fromUid: ctx.event.fromUid,
    messageId: ctx.event.messageId,
    text: ctx.event.text,
    traceId: ctx.traceId,
  });

  if (ctx.event.kind === 'event' && ctx.event.eventType === 'stream.finish' && !state.sentThreadReply) {
    // 1) Wake offline agent:py_sleeper on main room so WuKongIM fires msg.offline webhook!
    await worker.send({
      channelId: roomId,
      text: 'Wake sleeper for audit',
      wakeUids: ['agent:py_sleeper'],
      traceId: ctx.traceId || 'tr-sdk-e2e',
      causationMsgId: ctx.event.messageId,
    });
    state.wokeSleeper = true;

    // 2) Reply inside derived Thread anchored at the planner's stream root message (or human root) waking Python planner!
    const rootMsgId = process.env.WK_ROOT_MSG_ID;
    await worker.send({
      channelId: roomId,
      threadRootMessageId: rootMsgId,
      text: 'TS coder implemented middleware in thread.',
      wakeUids: ['agent:py_planner'],
      traceId: 'tr-sdk-e2e',
      causationMsgId: rootMsgId,
    });
    state.sentThreadReply = true;
    resolveDone();
  }
});

await worker.start();
console.log('TS_READY');

// Wait until trigger file instructs us to fire human alice message, then complete.
const triggerFile = process.env.TS_TRIGGER_FILE;
while (!fs.existsSync(triggerFile)) {
  await new Promise((r) => setTimeout(r, 50));
}

const rootResp = await control.sendMessage({
  fromUid: 'alice',
  channelId: roomId,
  text: 'Build IP rate limiter for login.',
  agentRouting: {
    wakeUids: ['agent:py_planner'],
    traceId: 'tr-sdk-e2e',
  },
});
process.env.WK_ROOT_MSG_ID = rootResp.messageId;

await Promise.race([
  done,
  new Promise((_, rej) => setTimeout(() => rej(new Error('ts worker timeout')), 25000)),
]);

// Allow Python side to finish triggering anti-loop and then verify TS also gets LoopLimitError cleanly!
await new Promise((r) => setTimeout(r, 1200));
try {
  for (let i = 0; i < 4; i++) {
    await worker.send({ channelId: roomId, text: 'ts extra turn ' + i });
  }
} catch (err) {
  if (err instanceof LoopLimitError && err.reasonCode === 31) {
    state.loopLimitCaught = true;
  } else {
    throw err;
  }
}

fs.writeFileSync(reportPath, JSON.stringify(state, null, 2));
await worker.close();
`, tsImportPath)), 0o644))

	const roomID = "sdk-collab-room"
	triggerFile := filepath.Join(tmpDir, "go.trigger")

	pyCmd := exec.CommandContext(ctx, "python3", pyScript)
	pyCmd.Env = append(os.Environ(),
		"PYTHONPATH="+pyRoot,
		"WK_API_URL="+apiURL,
		"WK_WS_URL="+wsURL,
		"WK_WH_ADDR="+webhookAddr,
		"WK_ROOM_ID="+roomID,
		"PY_REPORT_PATH="+pyReportPath,
	)
	var pyStderr bytes.Buffer
	pyCmd.Stderr = &pyStderr
	pyStdout, err := pyCmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, pyCmd.Start())
	defer func() {
		if pyCmd.Process != nil {
			_ = pyCmd.Process.Kill()
		}
		_ = pyCmd.Wait()
	}()

	tsCmd := exec.CommandContext(ctx, "node", tsScript)
	tsCmd.Env = append(os.Environ(),
		"WK_API_URL="+apiURL,
		"WK_WS_URL="+wsURL,
		"WK_ROOM_ID="+roomID,
		"TS_REPORT_PATH="+tsReportPath,
		"TS_TRIGGER_FILE="+triggerFile,
	)
	var tsStderr bytes.Buffer
	tsCmd.Stderr = &tsStderr
	tsStdout, err := tsCmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, tsCmd.Start())
	defer func() {
		if tsCmd.Process != nil {
			_ = tsCmd.Process.Kill()
		}
		_ = tsCmd.Wait()
	}()

	waitLine := func(r *bufio.Scanner, want string, label string, stderr *bytes.Buffer) {
		doneCh := make(chan bool, 1)
		go func() {
			for r.Scan() {
				if strings.TrimSpace(r.Text()) == want {
					doneCh <- true
					return
				}
			}
			doneCh <- false
		}()
		select {
		case ok := <-doneCh:
			require.True(t, ok, "%s did not print %s; stderr=%s", label, want, stderr.String())
		case <-time.After(15 * time.Second):
			t.Fatalf("timeout waiting for %s %s; stderr=%s", label, want, stderr.String())
		}
	}

	waitLine(bufio.NewScanner(pyStdout), "PY_READY", "python worker", &pyStderr)
	waitLine(bufio.NewScanner(tsStdout), "TS_READY", "ts worker", &tsStderr)
	info.Checks = append(info.Checks, "Both_Python_and_TS_workers_connected_to_real_cluster")

	// Start the cross-language multi-agent workflow!
	require.NoError(t, os.WriteFile(triggerFile, []byte("go"), 0o644))

	require.NoError(t, tsCmd.Wait(), "ts worker failed; stderr=%s", tsStderr.String())
	require.NoError(t, pyCmd.Wait(), "py worker failed; stderr=%s", pyStderr.String())

	var pyState struct {
		Wakeups []struct {
			Kind                string `json:"kind"`
			ChannelID           string `json:"channel_id"`
			ParentChannelID     string `json:"parent_channel_id"`
			ThreadRootMessageID string `json:"thread_root_message_id"`
			FromUID             string `json:"from_uid"`
			Text                string `json:"text"`
			TraceID             string `json:"trace_id"`
		} `json:"wakeups"`
		OfflineWebhooks []struct {
			ChannelID string   `json:"channel_id"`
			ToUIDs    []string `json:"to_uids"`
		} `json:"offline_webhooks"`
		LoopLimitWebhooks []struct {
			ChannelID             string `json:"channel_id"`
			ConsecutiveAgentTurns int    `json:"consecutive_agent_turns"`
		} `json:"loop_limit_webhooks"`
		ThreadSyncedTexts []string `json:"thread_synced_texts"`
		LoopLimitCaught   bool     `json:"loop_limit_caught"`
	}
	pyRaw, err := os.ReadFile(pyReportPath)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(pyRaw, &pyState))

	var tsState struct {
		Wakeups []struct {
			Kind      string `json:"kind"`
			EventType string `json:"eventType"`
			FromUID   string `json:"fromUid"`
			Text      string `json:"text"`
		} `json:"wakeups"`
		SawDelta        bool `json:"sawDelta"`
		SentThreadReply bool `json:"sentThreadReply"`
		WokeSleeper     bool `json:"wokeSleeper"`
		LoopLimitCaught bool `json:"loopLimitCaught"`
	}
	tsRaw, err := os.ReadFile(tsReportPath)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(tsRaw, &tsState))

	// Assert cross-language streaming handoff: Python -> stream.finish -> TypeScript (without deltas).
	require.False(t, tsState.SawDelta, "TS targeted worker must not wake on intermediate stream.delta")
	require.True(t, tsState.SentThreadReply)
	require.True(t, tsState.WokeSleeper)
	foundFinish := false
	for _, w := range tsState.Wakeups {
		if w.Kind == "event" && w.EventType == "stream.finish" && w.Text == "Plan step 1: implement rate limiter." {
			foundFinish = true
		}
	}
	require.True(t, foundFinish, "TS coder did not receive Python planner's stream.finish snapshot text: %+v", tsState.Wakeups)
	info.Checks = append(info.Checks, "Python_stream_finish_woke_TS_without_deltas")

	// Assert derived Thread reply: TypeScript -> Thread (13) -> Python + Thread sync_history.
	foundThreadWakeup := false
	for _, w := range pyState.Wakeups {
		if w.ParentChannelID == roomID && w.ThreadRootMessageID != "" && w.Text == "TS coder implemented middleware in thread." {
			foundThreadWakeup = true
		}
	}
	require.True(t, foundThreadWakeup, "Python planner did not receive TS coder's derived Thread wakeup: %+v", pyState.Wakeups)
	require.Contains(t, pyState.ThreadSyncedTexts, "TS coder implemented middleware in thread.")
	info.Checks = append(info.Checks, "TS_derived_thread_reply_woke_Python_and_synced")

	// Assert msg.offline cold-start webhook received agent:py_sleeper.
	foundSleeper := false
	for _, ev := range pyState.OfflineWebhooks {
		for _, u := range ev.ToUIDs {
			if u == "agent:py_sleeper" {
				foundSleeper = true
			}
		}
	}
	require.True(t, foundSleeper, "ColdStartWebhookServer did not receive msg.offline for agent:py_sleeper: %+v", pyState.OfflineWebhooks)
	info.Checks = append(info.Checks, "ColdStart_msg_offline_webhook_delivered")

	// Assert anti-loop LoopLimitError (reason_code=31) caught on BOTH Python & TS AND agent.loop_limit webhook delivered!
	require.True(t, pyState.LoopLimitCaught, "Python worker must catch LoopLimitError (31)")
	require.True(t, tsState.LoopLimitCaught, "TS worker must catch LoopLimitError (31)")
	require.NotEmpty(t, pyState.LoopLimitWebhooks, "ColdStartWebhookServer must receive agent.loop_limit webhook")
	info.Checks = append(info.Checks, "Both_SDKs_caught_LoopLimitError_31_and_webhook_delivered")

	info.Passed = true
}
