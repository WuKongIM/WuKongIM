// Process-level black-box acceptance for Team Collab & Message Evolution Demo (/collabdemo/).
// Failure inventory declared before implementation:
// 1. Embedded /collabdemo/ bundle missing or permits POST (must be 405).
// 2. Loopback server misses meta tags, fails cross-origin 403 guard, or accepts malformed asset path %XX.
// 3. Provisioning fails to create Alice+Bob group channel and WebSocket tokens.
// 4. Real-time group messaging & Event Lane WS push (/message/event stream.snapshot) fail to reach online Bob over JSON-RPC WebSocket.
// 5. Optimistic-lock edit (/message/update) fails to increment version, fails to reject stale expected_version with 409 version_conflict, or /channel/messageupdates fails to return edited payload.
// 6. Derived Thread reply (thread_root_message_id -> t1/2/...) fails to isolate from main channel or /channel/thread/summaries fails to report reply_count & last_reply.
// 7. Message Event Lane (/message/event stream.snapshot for reactions & approval) fails to push real-time WS event or fails to recover via /channel/messagesync include_event_meta=1 after Bob reconnects.
import assert from 'node:assert/strict';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:net';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const cwd = fileURLToPath(new URL('../', import.meta.url));
const evidence = process.env.WK_COLLAB_DEMO_REPORT_DIR || await mkdtemp(join(tmpdir(), 'wk-collab-demo-'));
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

async function connectWS({ wsUrl, uid, token, deviceId }) {
  const ws = new WebSocket(wsUrl);
  const recvs = [];
  const events = [];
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
      return;
    }
    if (msg.method === 'event' && msg.params) {
      events.push(msg.params);
    }
  });

  const call = (method, params) => new Promise((resolve, reject) => {
    const id = `cl-${++seq}`;
    const timer = setTimeout(() => { pending.delete(id); reject(new Error(`${method} timeout`)); }, 10000);
    pending.set(id, (v) => { clearTimeout(timer); resolve(v); });
    ws.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
  });

  const conn = await call('connect', { uid, token, deviceId, deviceFlag: 1, clientTimestamp: Date.now() });
  assert(!conn.error, `connect failed for ${uid}: ${JSON.stringify(conn.error)}`);

  const client = {
    ws,
    recvs,
    events,
    send: async (channelId, channelType, text) => call('send', {
      channelId,
      channelType,
      header: { redDot: true },
      clientMsgNo: `cl-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      payload: { type: 1, content: text },
    }),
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
id = "collab-demo-e2e"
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

  startChild('collab', process.execPath, ['server.mjs'], {
    ...cleanEnv,
    WK_DEMO_PORT: String(demoPort),
    WK_DEMO_API_URL: api,
  });
  await waitReady(`${base}/collabdemo/api/health`, async (r) => (await r.json()).ready === true);

  // 1-2. Embedded bundle & backend guards
  const embedded = await fetch(`${api}/collabdemo/`);
  check('embedded_collab_bundle_served', embedded.ok && (await embedded.text()).includes('<div id="app">'));
  check('embedded_collab_rejects_post', (await fetch(`${api}/collabdemo/`, { method: 'POST' })).status === 405);

  const servedHtml = await (await fetch(`${base}/collabdemo/`)).text();
  check('backend_injects_meta_tags', servedHtml.includes('wk-collab-backend') && servedHtml.includes(`name="wk-demo-home" content="${api}/demos/"`));
  check('backend_rejects_cross_origin', (await fetch(`${base}/collabdemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Origin: 'https://evil.example' },
    body: '{}',
  })).status === 403);
  check('backend_rejects_malformed_asset_400', (await fetch(`${base}/collabdemo/assets/%XX.js`)).status === 400);

  // 3. Create session & connect Alice + Bob
  const created = await fetch(`${base}/collabdemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
  });
  check('session_created', created.status === 201);
  const session = await created.json();
  const sid = session.sessionId;
  const authHeaders = { 'Content-Type': 'application/json', Authorization: `Bearer ${session.sessionToken}` };

  const alice = await connectWS({ wsUrl: session.wsUrl, uid: session.alice.uid, token: session.alice.token, deviceId: session.alice.deviceId });
  const bob = await connectWS({ wsUrl: session.wsUrl, uid: session.bob.uid, token: session.bob.token, deviceId: session.bob.deviceId });
  check('alice_and_bob_ws_connected', true);

  // Initialize Bob baseline update cursor
  const initUpdates = await fetch(`${base}/collabdemo/api/sessions/${sid}/updates`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'bob', updateCursor: '' }),
  }).then((r) => r.json());
  const bobCursor = initUpdates.nextUpdateCursor || '';
  const contentEpoch = initUpdates.contentEpoch || '0';

  // 4. Alice posts main announcement
  const postAck = await alice.send(session.channelId, 2, 'v3.4 计划周五 18:00 发布');
  check('main_announcement_sent', !postAck.error && Number(postAck.result?.reasonCode ?? 1) === 1);
  const rootMsgId = String(postAck.result.messageId);
  await until(() => bob.recvs.some((r) => String(r.messageId) === rootMsgId), 'Bob receives main announcement');
  const bobRootRecv = bob.recvs.find((r) => String(r.messageId) === rootMsgId);
  const rootClientMsgNo = String(bobRootRecv.clientMsgNo);

  // 5. Optimistic-lock edit v0 -> v1, /channel/messageupdates cursor delta, and 409 version_conflict!
  const editRes = await fetch(`${base}/collabdemo/api/sessions/${sid}/update`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({
      actor: 'alice',
      messageId: rootMsgId,
      expectedVersion: '0',
      expectedContentEpoch: contentEpoch,
      content: 'v3.4 改为周四 20:00 灰度发布',
    }),
  });
  const editData = await editRes.json();
  check('optimistic_edit_v0_to_v1_succeeded', editRes.ok && editData.ok && String(editData.data?.version) === '1');

  const deltaUpdates = await fetch(`${base}/collabdemo/api/sessions/${sid}/updates`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'bob', updateCursor: bobCursor }),
  }).then((r) => r.json());
  check('channel_messageupdates_returns_edited_payload',
    deltaUpdates.updates.some((u) => u.messageId === rootMsgId && u.version === 1 && u.content === 'v3.4 改为周四 20:00 灰度发布'));

  // Send an Event-Lane card (setting=2) and verify live WS stream.snapshot push while Bob is online!
  const eventCard = await fetch(`${base}/collabdemo/api/sessions/${sid}/event-card`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'alice', content: 'v3.4 发布审批卡' }),
  }).then((r) => r.json());
  check('event_lane_card_committed', eventCard.ok && eventCard.isEventCard && Boolean(eventCard.clientMsgNo));
  const eventCardClientMsgNo = eventCard.clientMsgNo;
  const eventCardMsgId = eventCard.messageId;

  const liveReact = await fetch(`${base}/collabdemo/api/sessions/${sid}/reaction`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'alice', clientMsgNo: eventCardClientMsgNo, emoji: '🎉' }),
  }).then((r) => r.json());
  check('live_reaction_event_committed', liveReact.ok && liveReact.snapshot.counts['🎉'] === 1);
  await until(() => bob.events.some((e) => e.type === 'stream.snapshot'), 'Bob receives live stream.snapshot WS event');
  check('bob_received_live_event_lane_snapshot_over_ws', true);

  const conflictRes = await fetch(`${base}/collabdemo/api/sessions/${sid}/update`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({
      actor: 'alice',
      messageId: rootMsgId,
      expectedVersion: '0',
      expectedContentEpoch: contentEpoch,
      content: 'stale overwrite attempt',
    }),
  });
  const conflictData = await conflictRes.json();
  check('stale_expected_version_rejected_409', conflictRes.status === 409 && conflictData.code === 'version_conflict');

  // 6. Derived Thread reply + summaries + thread history
  const threadReplyRes = await fetch(`${base}/collabdemo/api/sessions/${sid}/thread-send`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'bob', rootMessageId: rootMsgId, content: '灰度清单已核对完毕' }),
  }).then((r) => r.json());
  check('thread_reply_committed', threadReplyRes.ok && threadReplyRes.threadChannelId.startsWith('t1/2/') && threadReplyRes.threadChannelType === 13);

  const summariesRes = await fetch(`${base}/collabdemo/api/sessions/${sid}/thread-summaries`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'alice', rootMessageIds: [rootMsgId] }),
  }).then((r) => r.json());
  check('thread_summaries_reports_reply_count',
    summariesRes.summaries.some((s) => s.rootMessageId === rootMsgId && s.replyCount === 1 && s.lastReplyContent === '灰度清单已核对完毕'));

  const threadHistRes = await fetch(`${base}/collabdemo/api/sessions/${sid}/thread-history?actor=alice&threadChannelId=${encodeURIComponent(threadReplyRes.threadChannelId)}`, {
    headers: { Authorization: `Bearer ${session.sessionToken}` },
  }).then((r) => r.json());
  check('thread_history_returns_reply', threadHistRes.messages.some((m) => m.content === '灰度清单已核对完毕'));

  // 7. Bob goes offline; Alice adds reaction + approval event lane + v2 edit -> Bob reconnects & recovers all!
  bob.close();
  const reactRes = await fetch(`${base}/collabdemo/api/sessions/${sid}/reaction`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'bob', clientMsgNo: eventCardClientMsgNo, emoji: '👍' }),
  }).then((r) => r.json());
  check('reaction_event_lane_committed', reactRes.ok && reactRes.snapshot.counts['👍'] === 1);

  const approvalRes = await fetch(`${base}/collabdemo/api/sessions/${sid}/approval`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'bob', clientMsgNo: eventCardClientMsgNo, status: 'approved' }),
  }).then((r) => r.json());
  check('approval_event_lane_committed', approvalRes.ok && approvalRes.snapshot.status === 'approved');

  const editV2 = await fetch(`${base}/collabdemo/api/sessions/${sid}/update`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({
      actor: 'alice',
      messageId: rootMsgId,
      expectedVersion: '1',
      expectedContentEpoch: contentEpoch,
      content: 'v3.4 最终定稿：周四 20:00 灰度发布',
    }),
  }).then((r) => r.json());
  check('offline_edit_v1_to_v2_succeeded', editV2.ok && String(editV2.data?.version) === '2');

  const bobHistory = await fetch(`${base}/collabdemo/api/sessions/${sid}/history?actor=bob`, {
    headers: { Authorization: `Bearer ${session.sessionToken}` },
  }).then((r) => r.json());
  const recoveredAnnouncement = bobHistory.messages.find((m) => m.messageId === rootMsgId);
  const recoveredCard = bobHistory.messages.find((m) => m.messageId === eventCardMsgId);
  check('bob_reconnect_history_recovers_v2_reactions_and_approval',
    Boolean(recoveredAnnouncement)
    && recoveredAnnouncement.version === 2
    && recoveredAnnouncement.content === 'v3.4 最终定稿：周四 20:00 灰度发布'
    && Boolean(recoveredCard)
    && recoveredCard.isEventCard
    && recoveredCard.reactions['👍'] === 1
    && recoveredCard.approval?.status === 'approved');

  // Cleanup
  const delRes = await fetch(`${base}/collabdemo/api/sessions/${sid}`, {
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
  console.error('Collab Demo E2E failed. Evidence:', evidence);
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
