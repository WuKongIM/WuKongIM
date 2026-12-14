// Process-level black-box acceptance for SyncOnce CMD & Silent Push Demo (/cmddemo/).
// Failure inventory declared before implementation:
// 1. Embedded /cmddemo/ bundle missing or permits POST (must be 405).
// 2. Loopback server misses meta tags, fails cross-origin 403 guard, or accepts malformed asset path %XX.
// 3. Provisioning fails to register System UID, CMD channel, or /message/cmd/bind.
// 4. Online SyncOnce CMD push fails to reach connected App via WebSocket with syncOnce header flag.
// 5. SyncOnce CMD pollutes /conversation/list, leaks ____cmd suffix, or increments unread count.
// 6. Offline SyncOnce CMD fails to queue in /message/sync in exact ascending messageSeq order, or /message/syncack fails to drain queue to 0.
// 7. Transient no_persist=1 message leaks into /message/sync or /conversation/list while offline.
// 8. Ordinary persistent chat message fails to appear in /conversation/list with unread > 0 and /channel/messagesync.
import assert from 'node:assert/strict';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:net';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const cwd = fileURLToPath(new URL('../', import.meta.url));
const evidence = process.env.WK_CMD_DEMO_REPORT_DIR || await mkdtemp(join(tmpdir(), 'wk-cmd-demo-'));
await mkdir(evidence, { recursive: true });

const children = [];
const logs = {};
const checks = [];
const openClients = [];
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
    await pause(100);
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

async function connectWS({ wsUrl, uid, token, deviceId, deviceFlag = 0 }) {
  const ws = new WebSocket(wsUrl);
  const recvs = [];
  const pending = new Map();
  let seq = 0;

  await new Promise((resolve, reject) => {
    ws.addEventListener('open', resolve, { once: true });
    ws.addEventListener('error', () => reject(new Error(`ws open error (${uid})`)), { once: true });
  });
  ws.addEventListener('message', (ev) => {
    const msg = JSON.parse(String(ev.data));
    if (msg.id !== undefined && msg.id !== null && !msg.method) {
      const p = pending.get(String(msg.id));
      if (p) { pending.delete(String(msg.id)); p(msg); }
      return;
    }
    if (msg.method === 'recv' && msg.params) {
      recvs.push(msg.params);
      if (ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({
          jsonrpc: '2.0',
          method: 'recvack',
          params: { messageId: String(msg.params.messageId), messageSeq: Number(msg.params.messageSeq) },
        }));
      }
    }
  });

  const call = (method, params) => new Promise((resolve, reject) => {
    const id = `cmd-${++seq}`;
    const timer = setTimeout(() => { pending.delete(id); reject(new Error(`${method} timeout`)); }, 10000);
    pending.set(id, (v) => { clearTimeout(timer); resolve(v); });
    ws.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
  });

  const conn = await call('connect', { uid, token, deviceId, deviceFlag, clientTimestamp: Date.now() });
  assert(!conn.error, `connect failed for ${uid}: ${JSON.stringify(conn.error)}`);

  const client = {
    ws,
    recvs,
    close: () => { try { ws.close(); } catch {} },
  };
  openClients.push(client);
  return client;
}

try {
  assert(process.env.WK_DEMO_SERVER_BIN, 'WK_DEMO_SERVER_BIN is required');
  const [httpPort, raftPort, wsPort, demoPort] = await Promise.all([reservePort(), reservePort(), reservePort(), reservePort()]);
  const api = `http://127.0.0.1:${httpPort}`;
  const base = `http://127.0.0.1:${demoPort}`;

  await rm(join(evidence, 'data'), { recursive: true, force: true });
  const toml = `[node]
id = 1
data_dir = "${evidence}/data"
[cluster]
id = "cmd-demo-e2e"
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

  startChild('cmd', process.execPath, ['server.mjs'], {
    ...cleanEnv,
    WK_DEMO_PORT: String(demoPort),
    WK_DEMO_API_URL: api,
  });
  await waitReady(`${base}/cmddemo/api/health`, async (r) => (await r.json()).ready === true);

  // 1-2. Embedded bundle & backend guards
  const embedded = await fetch(`${api}/cmddemo/`);
  check('embedded_cmd_bundle_served', embedded.ok && (await embedded.text()).includes('<div id="app">'));
  check('embedded_cmd_rejects_post', (await fetch(`${api}/cmddemo/`, { method: 'POST' })).status === 405);

  const servedHtml = await (await fetch(`${base}/cmddemo/`)).text();
  check('backend_injects_meta_tags', servedHtml.includes('wk-cmd-backend') && servedHtml.includes(`name="wk-demo-home" content="${api}/demos/"`));
  check('backend_rejects_cross_origin', (await fetch(`${base}/cmddemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Origin: 'https://evil.example' },
    body: '{}',
  })).status === 403);
  check('backend_rejects_malformed_asset_400', (await fetch(`${base}/cmddemo/assets/%XX.js`)).status === 400);

  // 3. Create session & connect User App
  const created = await fetch(`${base}/cmddemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
  });
  check('session_created', created.status === 201);
  const session = await created.json();
  const sid = session.sessionId;
  const authHeaders = { 'Content-Type': 'application/json', Authorization: `Bearer ${session.sessionToken}` };
  const inspect = () => fetch(`${base}/cmddemo/api/sessions/${sid}/inspect`, { headers: { Authorization: `Bearer ${session.sessionToken}` } }).then((r) => r.json());

  const user = await connectWS({ wsUrl: session.wsUrl, uid: session.user.uid, token: session.user.token, deviceId: session.user.deviceId, deviceFlag: 0 });

  // 4. Online SyncOnce CMD reaches WS immediately and does NOT pollute /conversation/list!
  const cmd1 = await fetch(`${base}/cmddemo/api/sessions/${sid}/push-cmd`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ cmdType: 'order_progress', step: 1, title: '订单已支付' }),
  }).then((r) => r.json());
  check('online_sync_once_cmd_committed', cmd1.ok && cmd1.messageSeq > 0);
  await until(() => user.recvs.some((r) => r.clientMsgNo === cmd1.clientMsgNo), 'online App receives SyncOnce CMD');
  const liveFrame = user.recvs.find((r) => r.clientMsgNo === cmd1.clientMsgNo);
  check('online_ws_frame_carries_sync_once_header', Boolean(liveFrame.header?.syncOnce || liveFrame.header?.sync_once));

  // Sync & ACK cmd1 so queue drains cleanly
  const sync1 = await fetch(`${base}/cmddemo/api/sessions/${sid}/sync-cmd`, { method: 'POST', headers: authHeaders, body: '{}' }).then((r) => r.json());
  check('sync_cmd_returns_first_cmd', sync1.count === 1 && sync1.commands[0].clientMsgNo === cmd1.clientMsgNo && !sync1.commands[0].channelId.includes('____cmd'));
  const ack1 = await fetch(`${base}/cmddemo/api/sessions/${sid}/ack-cmd`, { method: 'POST', headers: authHeaders, body: JSON.stringify({ lastMessageSeq: sync1.maxSeq }) }).then((r) => r.json());
  check('ack_cmd_succeeds', ack1.ok);
  await until(async () => (await inspect()).pendingCount === 0, 'CMD queue drains to 0 after syncack');
  const stAfterCmd1 = await inspect();
  check('sync_once_never_pollutes_conversation_list_or_unread', stAfterCmd1.cmdPollutedCount === 0 && stAfterCmd1.chatUnreadCount === 0);

  // 5. Disconnect App -> send 2 SyncOnce CMDs + 1 transient no_persist pulse -> verify only the 2 reliable CMDs queue!
  user.close();
  const cmd2 = await fetch(`${base}/cmddemo/api/sessions/${sid}/push-cmd`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ cmdType: 'order_progress', step: 2, title: '订单已发货' }),
  }).then((r) => r.json());
  const cmd3 = await fetch(`${base}/cmddemo/api/sessions/${sid}/push-cmd`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ cmdType: 'flash_banner', title: '横幅', detail: '满减券已到账' }),
  }).then((r) => r.json());
  const transient = await fetch(`${base}/cmddemo/api/sessions/${sid}/push-transient`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ text: '离线期间瞬时脉冲' }),
  }).then((r) => r.json());
  check('offline_cmds_and_transient_accepted', cmd2.ok && cmd3.ok && transient.ok);

  const syncedOffline = await until(async () => {
    const res = await fetch(`${base}/cmddemo/api/sessions/${sid}/sync-cmd`, { method: 'POST', headers: authHeaders, body: '{}' }).then((r) => r.json());
    return res.count === 2 ? res : null;
  }, 'exactly 2 offline SyncOnce CMDs queued (transient excluded)');
  check('offline_sync_returns_exact_two_cmds_in_order',
    syncedOffline.commands[0].clientMsgNo === cmd2.clientMsgNo
    && syncedOffline.commands[1].clientMsgNo === cmd3.clientMsgNo
    && syncedOffline.commands[1].messageSeq > syncedOffline.commands[0].messageSeq);
  check('transient_no_persist_excluded_from_cmd_sync',
    !syncedOffline.commands.some((c) => c.clientMsgNo === transient.clientMsgNo));

  await fetch(`${base}/cmddemo/api/sessions/${sid}/ack-cmd`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ lastMessageSeq: syncedOffline.maxSeq }),
  });
  await until(async () => (await inspect()).pendingCount === 0, 'offline CMD queue drains to 0 after ack');
  check('offline_cmd_queue_drained_after_ack', true);

  // 6. Contrast: send ordinary persistent chat message -> appears in /conversation/list with unread > 0 AND chatHistory!
  const chat = await fetch(`${base}/cmddemo/api/sessions/${sid}/push-chat`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ text: '普通聊天对比消息' }),
  }).then((r) => r.json());
  check('ordinary_chat_committed', chat.ok);
  const stAfterChat = await until(async () => {
    const st = await inspect();
    return st.chatUnreadCount > 0 && st.chatHistory.some((m) => m.content === '普通聊天对比消息') ? st : null;
  }, 'ordinary chat enters conversation list with unread > 0');
  check('ordinary_chat_enters_conversations_while_cmd_stays_isolated',
    stAfterChat.chatUnreadCount === 1 && stAfterChat.cmdPollutedCount === 0);

  // Cleanup
  const delRes = await fetch(`${base}/cmddemo/api/sessions/${sid}`, {
    method: 'DELETE',
    headers: { Authorization: `Bearer ${session.sessionToken}` },
  });
  check('session_deleted_cleanly', delRes.ok);

  await writeFile(join(evidence, 'report.json'), JSON.stringify({
    passed: true,
    topology: 'single-node cluster',
    hashSlots: 256,
    checks,
  }, null, 2) + '\n');
  console.log(JSON.stringify({ passed: true, checks: checks.length, evidence }));
} catch (err) {
  await writeFile(join(evidence, 'failure.json'), JSON.stringify({
    passed: false,
    checks,
    error: String(err?.stack || err),
  }, null, 2) + '\n');
  console.error('CMD Demo E2E failed. Evidence:', evidence);
  throw err;
} finally {
  for (const c of openClients) c.close();
  for (const child of children.reverse()) {
    if (child.exitCode === null) {
      child.kill('SIGTERM');
      await Promise.race([once(child, 'exit'), pause(3000)]);
      if (child.exitCode === null) {
        child.kill('SIGKILL');
        await once(child, 'exit');
      }
    }
  }
  for (const [name, log] of Object.entries(logs)) {
    await writeFile(join(evidence, `${name}.log`), log);
  }
}
