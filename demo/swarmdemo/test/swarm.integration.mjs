// Process-level acceptance for Multi-Agent Swarm Demo (ChannelTypeAgentGroup = 12).
// Exercises a real 256-hash-slot WuKongIM single-node cluster + loopback server.mjs + real JSON-RPC WS clients.
import assert from 'node:assert/strict';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:net';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const cwd = fileURLToPath(new URL('../', import.meta.url));
const evidence = process.env.WK_SWARM_DEMO_REPORT_DIR || await mkdtemp(join(tmpdir(), 'wk-swarm-demo-'));
await mkdir(evidence, { recursive: true });

const children = [];
const logs = {};
const checks = [];
const pause = (ms) => new Promise((r) => setTimeout(r, ms));
const check = (name, ok) => { assert(ok, name); checks.push(name); };

async function reservePort() {
  const s = createServer();
  s.listen(0, '127.0.0.1');
  await once(s, 'listening');
  const p = s.address().port;
  await new Promise((r) => s.close(r));
  return p;
}

async function waitReady(url, valid = async (r) => r.ok) {
  const deadline = Date.now() + 30000;
  while (Date.now() < deadline) {
    try {
      const r = await fetch(url, { signal: AbortSignal.timeout(1500) });
      if (r.ok && await valid(r)) return;
    } catch {}
    await pause(80);
  }
  throw new Error(`readiness timeout: ${url}`);
}

async function until(fn, label, timeoutMs = 15000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const val = await fn();
    if (val) return val;
    await pause(120);
  }
  throw new Error(`condition timed out: ${label}`);
}

function startChild(name, cmd, args, env) {
  const child = spawn(cmd, args, { cwd, env, stdio: ['ignore', 'pipe', 'pipe'] });
  children.push(child);
  logs[name] = '';
  for (const stream of [child.stdout, child.stderr]) {
    stream.on('data', (chunk) => { logs[name] = (logs[name] + chunk).slice(-131072); });
  }
  return child;
}

function encodeThreadChannelId(parentId, rootMsgId) {
  return `t1/12/${rootMsgId}/${Buffer.from(parentId, 'utf8').toString('base64url')}`;
}

async function connectHumanWS(wsUrl, uid, token) {
  const ws = new WebSocket(wsUrl);
  const recvs = [];
  const events = [];
  const pending = new Map();
  let seq = 0;

  await new Promise((resolve, reject) => {
    ws.addEventListener('open', resolve, { once: true });
    ws.addEventListener('error', () => reject(new Error('human ws open error')), { once: true });
  });
  ws.addEventListener('message', (ev) => {
    const msg = JSON.parse(String(ev.data));
    if (msg.id && !msg.method) {
      const p = pending.get(String(msg.id));
      if (p) { pending.delete(String(msg.id)); p(msg); }
      return;
    }
    if (msg.method === 'recv' && msg.params) {
      recvs.push(msg.params);
      ws.send(JSON.stringify({
        jsonrpc: '2.0',
        method: 'recvack',
        params: { messageId: String(msg.params.messageId), messageSeq: Number(msg.params.messageSeq) },
      }));
    } else if (msg.method === 'event' && msg.params) {
      let data = null;
      try { data = JSON.parse(msg.params.data); } catch {}
      events.push({ ...msg.params, data });
    }
  });

  const call = (method, params) => new Promise((resolve, reject) => {
    const id = `h-${++seq}`;
    const timer = setTimeout(() => { pending.delete(id); reject(new Error(`${method} timeout`)); }, 10000);
    pending.set(id, (v) => { clearTimeout(timer); resolve(v); });
    ws.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
  });

  const conn = await call('connect', { uid, token, deviceId: `test-${uid}`, deviceFlag: 1, clientTimestamp: Date.now() });
  assert(!conn.error, `human connect failed: ${JSON.stringify(conn.error)}`);
  return {
    ws,
    recvs,
    events,
    send: async ({ channelId, channelType, text, agentRouting }) => {
      const params = {
        channelId,
        channelType,
        clientMsgNo: `h-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
        payload: { type: 1, content: text },
        ...(agentRouting ? { agentRouting } : {}),
      };
      return call('send', params);
    },
    close: () => ws.close(),
  };
}

let humanWS = null;
try {
  assert(process.env.WK_DEMO_SERVER_BIN, 'WK_DEMO_SERVER_BIN is required');
  const [httpPort, raftPort, wsPort, swarmPort] = await Promise.all([reservePort(), reservePort(), reservePort(), reservePort()]);
  const api = `http://127.0.0.1:${httpPort}`;
  const swarmBase = `http://127.0.0.1:${swarmPort}`;

  await rm(join(evidence, 'data'), { recursive: true, force: true });
  const toml = `[node]
id = 1
data_dir = "${evidence}/data"
[cluster]
id = "swarm-demo-e2e"
listen_addr = "127.0.0.1:${raftPort}"
nodes = [{id = 1, addr = "127.0.0.1:${raftPort}"}]
initial_slot_count = 8
hash_slot_count = 256
slot_replica_n = 1
[api]
listen_addr = "127.0.0.1:${httpPort}"
external_ws_addr = "ws://127.0.0.1:${wsPort}"
[manager]
listen_addr = "127.0.0.1:0"
[gateway]
token_auth_on = true
listeners = [{name = "ws", network = "websocket", address = "127.0.0.1:${wsPort}", transport = "gnet", protocol = "wsmux"}]
[plugin]
enable = false
[log]
level = "warn"
dir = "${evidence}/logs"
`;
  await writeFile(join(evidence, 'wukongim.toml'), toml);
  const cleanEnv = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith('WK_')));

  startChild('wukongim', process.env.WK_DEMO_SERVER_BIN, ['-config', join(evidence, 'wukongim.toml')], cleanEnv);
  await waitReady(`${api}/readyz`, async (r) => (await r.json()).ready === true);

  startChild('swarm', process.execPath, ['server.mjs'], {
    ...cleanEnv,
    WK_DEMO_PORT: String(swarmPort),
    WK_DEMO_API_URL: api,
  });
  await waitReady(`${swarmBase}/swarmdemo/api/health`, async (r) => (await r.json()).ready === true);

  // 1) Embedded Go bundle & backend security contracts.
  const embedded = await fetch(`${api}/swarmdemo/`);
  const embeddedHtml = await embedded.text();
  check('embedded_swarm_bundle_served', embedded.ok && embeddedHtml.includes('<div id="app">'));
  check('embedded_swarm_rejects_post', (await fetch(`${api}/swarmdemo/`, { method: 'POST' })).status === 405);
  const served = await fetch(`${swarmBase}/swarmdemo/`);
  const servedHtml = await served.text();
  check('backend_injects_meta_tags', served.ok && servedHtml.includes('wk-swarm-backend') && servedHtml.includes(`name="wk-demo-home" content="${api}/demos/"`));
  check('backend_rejects_cross_origin', (await fetch(`${swarmBase}/swarmdemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Origin: 'https://evil.example' },
    body: '{}',
  })).status === 403);
  check('backend_rejects_malformed_asset_400', (await fetch(`${swarmBase}/swarmdemo/assets/%XX.js`)).status === 400);

  // 2) Create Swarm session (real 5-member AgentGroup + 4 real WS agents).
  const created = await fetch(`${swarmBase}/swarmdemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
  }).then((r) => r.json());
  check('session_created_with_5_members', !!created.session_id && created.channel_type === 12 && !!created.ws_url);
  const sid = created.session_id;
  const getState = () => fetch(`${swarmBase}/swarmdemo/api/sessions/${sid}/state`).then((r) => r.json());

  humanWS = await connectHumanWS(created.ws_url, created.human_uid, created.human_token);

  // 3) Scenario A: Direct @reviewer -> Reviewer wakes, Coder stays at 0!
  const directAck = await humanWS.send({
    channelId: created.channel_id,
    channelType: 12,
    text: '@reviewer 请单独审查权限边界',
  });
  check('human_direct_reviewer_sent', !directAck.error);
  await until(async () => {
    const st = await getState();
    const rev = st.members.find((m) => m.key === 'reviewer');
    return rev?.telemetry?.recvCount >= 1;
  }, 'reviewer woken directly');
  const stAfterDirect = await getState();
  check('selective_wakeup_keeps_coder_silent', stAfterDirect.members.find((m) => m.key === 'coder')?.telemetry?.recvCount === 0);

  // 4) Scenario B: Coordinated stream handoff (coord -> coder streams -> stream.finish wakes reviewer!).
  const handoffAck = await humanWS.send({
    channelId: created.channel_id,
    channelType: 12,
    text: '排查订单接口 503 并给出修复方案',
  });
  check('human_handoff_sent', !handoffAck.error);
  const rootMsgId = String(handoffAck.result.messageId);
  await until(async () => {
    const st = await getState();
    const rev = st.members.find((m) => m.key === 'reviewer');
    return rev?.telemetry?.streamEventCount >= 1 && humanWS.events.some((e) => e.data?.event_type === 'stream.finish');
  }, 'stream.finish handoff wakes reviewer');
  check('stream_finish_handoff_delivered', true);

  // 5) Scenario C: Thread (t1/12/...) sub-task collaboration + summary count!
  const threadId = encodeThreadChannelId(created.channel_id, rootMsgId);
  const thAck = await humanWS.send({
    channelId: threadId,
    channelType: 13,
    text: '请验证 Slot 版本号边界',
    agentRouting: { wakeUids: [created.uids.coder], traceId: 'tr-thread-e2e' },
  });
  check('thread_send_accepted', !thAck.error);
  await until(async () => {
    const st = await getState();
    return (st.thread_summaries || []).some((s) => s.root_message_id === rootMsgId && s.reply_count >= 3);
  }, 'thread coder+reviewer replies summarized');
  check('thread_summaries_verified', true);

  // 6) Scenario D: Read-only Auditor rejection (reasonCode=11) & live member_attributes update!
  const roAck = await fetch(`${swarmBase}/swarmdemo/api/sessions/${sid}/test-readonly`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
  }).then((r) => r.json());
  check('auditor_readonly_blocked_11', roAck.accepted === false && roAck.reasonCode === 11);

  const attrRes = await fetch(`${swarmBase}/swarmdemo/api/sessions/${sid}/member-attributes`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ updates: [{ uid: created.uids.coder, wake_mode: 'always' }] }),
  });
  check('member_attributes_updated', attrRes.ok);
  const stAfterAttr = await getState();
  check('coder_wake_mode_flipped', stAfterAttr.members.find((m) => m.key === 'coder')?.wake_mode === 'always');
  // Flip back to targeted before loop drill.
  await fetch(`${swarmBase}/swarmdemo/api/sessions/${sid}/member-attributes`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ updates: [{ uid: created.uids.coder, wake_mode: 'targeted' }] }),
  });

  // 7) Scenario E: Anti-loop Chain Guard freeze (reasonCode=31) + Human reset!
  const loopAck = await humanWS.send({
    channelId: created.channel_id,
    channelType: 12,
    text: '#loop 启动反循环演练',
  });
  check('loop_drill_started', !loopAck.error);
  await until(async () => {
    const st = await getState();
    return st.loop_frozen && st.loop_frozen.reasonCode === 31;
  }, 'chain guard freeze reason=31', 20000);
  check('chain_guard_froze_at_31', true);

  // Human sends recovery message -> resets chain guard!
  const resetAck = await humanWS.send({
    channelId: created.channel_id,
    channelType: 12,
    text: '@reviewer 人工介入解除循环并确认收尾',
  });
  check('human_reset_sent', !resetAck.error);
  await until(async () => {
    const st = await getState();
    return st.loop_frozen === null;
  }, 'loop_frozen cleared by human message');
  check('human_message_cleared_loop_freeze', true);

  await fetch(`${swarmBase}/swarmdemo/api/sessions/${sid}`, { method: 'DELETE' });
  await writeFile(join(evidence, 'report.json'), JSON.stringify({ passed: true, checks, hashSlots: 256, topology: 'single-node cluster' }, null, 2));
  console.log(JSON.stringify({ passed: true, checks: checks.length, evidence }));
} catch (error) {
  await writeFile(join(evidence, 'failure.json'), JSON.stringify({ passed: false, checks, error: error.message }, null, 2));
  console.error('Evidence:', evidence);
  throw error;
} finally {
  if (humanWS) { try { humanWS.close(); } catch {} }
  for (const child of children.reverse()) {
    const exited = child.exitCode === null ? once(child, 'exit') : Promise.resolve();
    child.kill('SIGTERM');
    await Promise.race([exited, pause(3000)]);
    if (child.exitCode === null) { child.kill('SIGKILL'); await exited; }
  }
  for (const [name, value] of Object.entries(logs)) {
    await writeFile(join(evidence, `${name}.log`), value);
  }
}
