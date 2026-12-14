// Process-level black-box acceptance for Group Governance & Privacy Floor Demo (/groupguarddemo/).
// Failure inventory declared before implementation:
// 1. Embedded /groupguarddemo/ bundle missing or permits POST (must be 405).
// 2. Loopback server misses meta tags, fails cross-origin 403 guard, or accepts malformed asset path %XX.
// 3. JoinSeq visibility floor fails: newly added member Charlie sees pre-join confidential messages or fails to see post-join messages.
// 4. DeletedToSeq visibility floor fails: Bob clearing history (/conversations/delete) resurrects cleared messages on /channel/messagesync, or affects Alice's history.
// 5. Announcement whitelist mode (/channel/whitelist_add) fails to reject non-whitelisted Bob with ReasonNotInWhitelist (13) while permitting whitelisted Alice.
// 6. Channel Send Ban (/channel/send_ban) fails to reject Alice with ReasonSendBan (25), or fails to lift.
// 7. Denylist (/channel/blacklist_add) fails to reject Bob with ReasonInBlacklist (4), or fails to restore on remove.
// 8. Channel Ban (/channel/info ban=1) fails to reject sends with ReasonBan (19).
// 9. Removing Charlie (/channel/subscriber_remove) fails to reject Charlie sends with ReasonSubscriberNotExist (3).
import assert from 'node:assert/strict';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:net';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const cwd = fileURLToPath(new URL('../', import.meta.url));
const evidence = process.env.WK_GROUPGUARD_DEMO_REPORT_DIR || await mkdtemp(join(tmpdir(), 'wk-groupguard-demo-'));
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
    const id = `gg-${++seq}`;
    const timer = setTimeout(() => { pending.delete(id); reject(new Error(`${method} timeout`)); }, 10000);
    pending.set(id, (v) => { clearTimeout(timer); resolve(v); });
    ws.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
  });

  const conn = await call('connect', { uid, token, deviceId, deviceFlag: 1, clientTimestamp: Date.now() });
  assert(!conn.error, `connect failed for ${uid}: ${JSON.stringify(conn.error)}`);

  const client = {
    ws,
    recvs,
    send: async (channelId, channelType, text) => call('send', {
      channelId,
      channelType,
      header: { redDot: true },
      clientMsgNo: `gg-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      payload: { type: 1, content: text },
    }),
    close: () => { try { ws.close(); } catch {} },
  };
  openClients.push(client);
  return client;
}

function sendReason(rep) {
  return Number(rep.error?.code ?? rep.result?.reasonCode ?? 0);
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
id = "groupguard-demo-e2e"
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

  startChild('groupguard', process.execPath, ['server.mjs'], {
    ...cleanEnv,
    WK_DEMO_PORT: String(demoPort),
    WK_DEMO_API_URL: api,
  });
  await waitReady(`${base}/groupguarddemo/api/health`, async (r) => (await r.json()).ready === true);

  // 1-2. Embedded bundle & backend guards
  const embedded = await fetch(`${api}/groupguarddemo/`);
  check('embedded_groupguard_bundle_served', embedded.ok && (await embedded.text()).includes('<div id="app">'));
  check('embedded_groupguard_rejects_post', (await fetch(`${api}/groupguarddemo/`, { method: 'POST' })).status === 405);

  const servedHtml = await (await fetch(`${base}/groupguarddemo/`)).text();
  check('backend_injects_meta_tags', servedHtml.includes('wk-groupguard-backend') && servedHtml.includes(`name="wk-demo-home" content="${api}/demos/"`));
  check('backend_rejects_cross_origin', (await fetch(`${base}/groupguarddemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Origin: 'https://evil.example' },
    body: '{}',
  })).status === 403);
  check('backend_rejects_malformed_asset_400', (await fetch(`${base}/groupguarddemo/assets/%XX.js`)).status === 400);

  // Create session & connect Alice + Bob
  const created = await fetch(`${base}/groupguarddemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
  });
  check('session_created', created.status === 201);
  const session = await created.json();
  const sid = session.sessionId;
  const authHeaders = { 'Content-Type': 'application/json', Authorization: `Bearer ${session.sessionToken}` };
  const getHist = (actor) => fetch(`${base}/groupguarddemo/api/sessions/${sid}/history?actor=${actor}`, {
    headers: { Authorization: `Bearer ${session.sessionToken}` },
  }).then((r) => r.json());

  const alice = await connectWS({ wsUrl: session.wsUrl, uid: session.alice.uid, token: session.alice.token, deviceId: session.alice.deviceId });
  const bob = await connectWS({ wsUrl: session.wsUrl, uid: session.bob.uid, token: session.bob.token, deviceId: session.bob.deviceId });

  // 3. JoinSeq Visibility Floor: Alice & Bob exchange 2 pre-join confidential messages -> add Charlie -> Charlie sees 0 old messages!
  check('pre_join_secret_1_sent', sendReason(await alice.send(session.channelId, 2, '入群前机密一')) === 1);
  check('pre_join_secret_2_sent', sendReason(await bob.send(session.channelId, 2, '入群前机密二')) === 1);

  const joinRes = await fetch(`${base}/groupguarddemo/api/sessions/${sid}/member`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'charlie', action: 'add' }),
  });
  check('charlie_added_to_group', joinRes.ok);

  const charlieHistBeforeNew = await getHist('charlie');
  check('joinseq_hides_pre_join_history_from_charlie', !charlieHistBeforeNew.blocked && charlieHistBeforeNew.count === 0);

  const charlie = await connectWS({ wsUrl: session.wsUrl, uid: session.charlie.uid, token: session.charlie.token, deviceId: session.charlie.deviceId });
  check('post_join_welcome_sent', sendReason(await alice.send(session.channelId, 2, '欢迎 Charlie 入群')) === 1);
  await until(() => charlie.recvs.length >= 1, 'Charlie receives post-join welcome');
  const charlieHistAfterNew = await getHist('charlie');
  check('charlie_sees_only_post_join_messages',
    charlieHistAfterNew.messages.length === 1
    && charlieHistAfterNew.messages[0].content === '欢迎 Charlie 入群');

  // 4. DeletedToSeq Visibility Floor: Bob clears history -> Bob sees 0; Alice still sees all 3!
  const clearBobRes = await fetch(`${base}/groupguarddemo/api/sessions/${sid}/clear-history`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'bob' }),
  });
  check('bob_clear_history_ok', clearBobRes.ok);
  const [bobHistAfterClear, aliceHistAfterClear] = await Promise.all([getHist('bob'), getHist('alice')]);
  check('deleted_to_seq_prevents_resurrection_for_bob', bobHistAfterClear.count === 0);
  check('alice_history_unaffected_by_bob_delete', aliceHistAfterClear.count === 3);

  // 5. Announcement whitelist mode: ONLY Alice allowed -> Bob gets ReasonNotInWhitelist (13), Alice succeeds!
  const annOn = await fetch(`${base}/groupguarddemo/api/sessions/${sid}/announcement`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ enabled: true }),
  });
  check('announcement_mode_enabled', annOn.ok);
  check('bob_blocked_by_whitelist_reason_13', sendReason(await bob.send(session.channelId, 2, 'bob blocked by whitelist')) === 13);
  check('alice_whitelisted_send_succeeds', sendReason(await alice.send(session.channelId, 2, '群主白名单公告')) === 1);
  await fetch(`${base}/groupguarddemo/api/sessions/${sid}/announcement`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ enabled: false }),
  });

  // 6. Channel Send Ban: blocks Alice too with ReasonSendBan (25)
  const sbOn = await fetch(`${base}/groupguarddemo/api/sessions/${sid}/send-ban`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ sendBan: 1 }),
  });
  check('channel_send_ban_enabled', sbOn.ok);
  check('channel_send_ban_rejects_alice_reason_25', sendReason(await alice.send(session.channelId, 2, 'blocked by send ban')) === 25);
  await fetch(`${base}/groupguarddemo/api/sessions/${sid}/send-ban`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ sendBan: 0 }),
  });
  check('channel_send_ban_lifted_restores_send', sendReason(await alice.send(session.channelId, 2, 'send ban lifted')) === 1);

  // 7. Denylist: Bob rejected with ReasonInBlacklist (4), restored on unblock
  const blOn = await fetch(`${base}/groupguarddemo/api/sessions/${sid}/blacklist`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'bob', blocked: true }),
  });
  check('bob_blacklisted', blOn.ok);
  check('blacklisted_bob_rejected_reason_4', sendReason(await bob.send(session.channelId, 2, 'bob blacklisted')) === 4);
  await fetch(`${base}/groupguarddemo/api/sessions/${sid}/blacklist`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'bob', blocked: false }),
  });
  check('unblacklisted_bob_send_restored', sendReason(await bob.send(session.channelId, 2, 'bob unblacklisted')) === 1);

  // 8. Channel Ban (ban=1): ReasonBan (19), restored on ban=0
  await fetch(`${base}/groupguarddemo/api/sessions/${sid}/channel-state`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ ban: 1 }),
  });
  check('channel_ban_rejects_reason_19', sendReason(await alice.send(session.channelId, 2, 'channel banned')) === 19);
  await fetch(`${base}/groupguarddemo/api/sessions/${sid}/channel-state`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ ban: 0 }),
  });

  // 9. Remove Charlie: ReasonSubscriberNotExist (3)
  await fetch(`${base}/groupguarddemo/api/sessions/${sid}/member`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ actor: 'charlie', action: 'remove' }),
  });
  check('removed_charlie_rejected_reason_3', sendReason(await charlie.send(session.channelId, 2, 'charlie removed')) === 3);

  // Cleanup
  const delRes = await fetch(`${base}/groupguarddemo/api/sessions/${sid}`, {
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
  console.error('GroupGuard Demo E2E failed. Evidence:', evidence);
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
