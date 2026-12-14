// Process-level black-box acceptance for Multi-Device Sync & Kick Demo (/multidevicedemo/).
// Failure inventory declared before implementation:
// 1. Embedded /multidevicedemo/ bundle missing or permits POST (must be 405).
// 2. Loopback server misses meta tags, fails cross-origin 403 guard, or accepts malformed asset path %XX.
// 3. Provisioning fails to isolate per-device credentials (APP Master x2, PC Master, WEB Slave x2, peer Bob).
// 4. Cross-platform & Slave coexistence fails (APP-1 + PC-1 + WEB-1 + WEB-2 must all stay online together).
// 5. Multi-device fanout or self-echo fails (Bob -> all 4 Alice terminals; Alice APP-1 -> Bob + 3 Alice echoes).
// 6. Cross-device unread clearing fails (/conversations/clearUnread must clear unread across devices).
// 7. Same-flag Master conflict fails to immediately kick APP-1 with reasonCode=12, reason="presence_conflict".
// 8. Session-scoped kick (session_id) fails to preserve token or leaks kick to other sessions.
// 9. Device-scoped revoke (device_id) fails to kick PC-1 or fails to reject reconnect with ReasonAuthFail; reissue fails.
// 10. User Send Ban fails to reject sends with reasonCode=25 while keeping receive intact, or fails to unban.
// 11. All-device quit (device_flag=-1) fails to disconnect every online session and revoke all tokens.
// 12. Reconnecting after offline/revocation fails to fetch committed history via /history (/channel/messagesync).
import assert from 'node:assert/strict';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:net';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const cwd = fileURLToPath(new URL('../', import.meta.url));
const evidence = process.env.WK_MULTIDEVICE_DEMO_REPORT_DIR || await mkdtemp(join(tmpdir(), 'wk-multidevice-demo-'));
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

async function connectDeviceWS({ wsUrl, uid, token, deviceId, deviceFlag }) {
  const ws = new WebSocket(wsUrl);
  const recvs = [];
  const disconnects = [];
  const pending = new Map();
  let seq = 0;
  let closed = false;

  await new Promise((resolve, reject) => {
    ws.addEventListener('open', resolve, { once: true });
    ws.addEventListener('error', () => reject(new Error(`ws open error (${deviceId})`)), { once: true });
  });
  ws.addEventListener('close', () => { closed = true; });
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
    if (msg.method === 'disconnect' && msg.params) {
      disconnects.push(msg.params);
    }
  });

  const call = (method, params) => new Promise((resolve, reject) => {
    const id = `md-${++seq}`;
    const timer = setTimeout(() => { pending.delete(id); reject(new Error(`${method} timeout (${deviceId})`)); }, 10000);
    pending.set(id, (v) => { clearTimeout(timer); resolve(v); });
    ws.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
  });

  const conn = await call('connect', { uid, token, deviceId, deviceFlag, clientTimestamp: Date.now() });
  const client = {
    ws,
    recvs,
    disconnects,
    isClosed: () => closed || ws.readyState === WebSocket.CLOSED || ws.readyState === WebSocket.CLOSING,
    connectResult: conn,
    send: async (channelId, channelType, text) => call('send', {
      channelId,
      channelType,
      header: { redDot: true },
      clientMsgNo: `md-${deviceId}-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
      payload: { type: 1, content: text },
    }),
    close: () => { try { ws.close(); } catch {} },
  };
  openClients.push(client);
  return client;
}

function decodeContent(payload) {
  if (payload && typeof payload === 'object' && typeof payload.content === 'string') return payload.content;
  if (typeof payload === 'string') {
    try {
      const parsed = JSON.parse(Buffer.from(payload, 'base64').toString('utf8'));
      if (parsed && typeof parsed.content === 'string') return parsed.content;
    } catch {}
    return payload;
  }
  return '';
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
id = "multidevice-demo-e2e"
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

  startChild('multidevice', process.execPath, ['server.mjs'], {
    ...cleanEnv,
    WK_DEMO_PORT: String(demoPort),
    WK_DEMO_API_URL: api,
  });
  await waitReady(`${base}/multidevicedemo/api/health`, async (r) => (await r.json()).ready === true);

  // 1-2. Embedded bundle & backend guards
  const embedded = await fetch(`${api}/multidevicedemo/`);
  const embeddedHtml = await embedded.text();
  check('embedded_multidevice_bundle_served', embedded.ok && embeddedHtml.includes('<div id="app">'));
  check('embedded_multidevice_rejects_post', (await fetch(`${api}/multidevicedemo/`, { method: 'POST' })).status === 405);

  const served = await fetch(`${base}/multidevicedemo/`);
  const servedHtml = await served.text();
  check('backend_injects_meta_tags', served.ok && servedHtml.includes('wk-multidevice-backend') && servedHtml.includes(`name="wk-demo-home" content="${api}/demos/"`));
  check('backend_rejects_cross_origin', (await fetch(`${base}/multidevicedemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Origin: 'https://evil.example' },
    body: '{}',
  })).status === 403);
  check('backend_rejects_malformed_asset_400', (await fetch(`${base}/multidevicedemo/assets/%XX.js`)).status === 400);

  // 3. Create session
  const created = await fetch(`${base}/multidevicedemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
  });
  check('session_created', created.status === 201);
  const session = await created.json();
  const sid = session.sessionId;
  check('session_has_devices_and_peer', session.devices.length === 5 && session.peer?.uid && session.aliceUid && session.wsUrl === `ws://127.0.0.1:${wsPort}`);

  const byKey = Object.fromEntries(session.devices.map((d) => [d.key, d]));
  const authHeaders = { 'Content-Type': 'application/json', Authorization: `Bearer ${session.sessionToken}` };
  const getStatus = () => fetch(`${base}/multidevicedemo/api/sessions/${sid}/status`, { headers: { Authorization: `Bearer ${session.sessionToken}` } }).then((r) => r.json());

  // 4. Connect APP-1 (Master), PC-1 (Master), WEB-1 (Slave), WEB-2 (Slave), and Peer Bob
  const app1 = await connectDeviceWS({ wsUrl: session.wsUrl, uid: session.aliceUid, token: byKey.app1.token, deviceId: byKey.app1.deviceId, deviceFlag: byKey.app1.deviceFlag });
  const pc1 = await connectDeviceWS({ wsUrl: session.wsUrl, uid: session.aliceUid, token: byKey.pc1.token, deviceId: byKey.pc1.deviceId, deviceFlag: byKey.pc1.deviceFlag });
  const web1 = await connectDeviceWS({ wsUrl: session.wsUrl, uid: session.aliceUid, token: byKey.web1.token, deviceId: byKey.web1.deviceId, deviceFlag: byKey.web1.deviceFlag });
  const web2 = await connectDeviceWS({ wsUrl: session.wsUrl, uid: session.aliceUid, token: byKey.web2.token, deviceId: byKey.web2.deviceId, deviceFlag: byKey.web2.deviceFlag });
  const bob = await connectDeviceWS({ wsUrl: session.wsUrl, uid: session.peer.uid, token: session.peer.token, deviceId: session.peer.deviceId, deviceFlag: session.peer.deviceFlag });
  check('initial_devices_authenticated', [app1, pc1, web1, web2, bob].every((c) => !c.connectResult.error));

  const onlineFour = await until(async () => {
    const st = await getStatus();
    return st.online.length === 4 ? st : null;
  }, '4 Alice devices online concurrently');
  check('cross_platform_and_slave_coexist_4_sessions', onlineFour.online.length === 4);

  // 5. Bob -> Alice fans out to ALL 4 online terminals; Alice APP-1 -> Bob echoes to PC-1, WEB-1, WEB-2
  const bobSend = await bob.send(session.aliceUid, 1, 'hello all alice devices');
  check('bob_send_accepted', !bobSend.error && Number(bobSend.result?.reasonCode ?? 1) === 1);
  await until(() => [app1, pc1, web1, web2].every((c) => c.recvs.some((m) => decodeContent(m.payload) === 'hello all alice devices')), 'all 4 Alice terminals receive Bob message');
  check('all_four_devices_received_peer_message', true);

  const aliceSend = await app1.send(session.peer.uid, 1, 'reply from app1 master');
  check('alice_app1_send_accepted', !aliceSend.error && Number(aliceSend.result?.reasonCode ?? 1) === 1);
  await until(() => [bob, pc1, web1, web2].every((c) => c.recvs.some((m) => decodeContent(m.payload) === 'reply from app1 master')), 'Bob and 3 sibling Alice devices receive echo');
  check('sibling_devices_received_self_echo', true);

  // 6. Cross-device unread sync: Bob sends another message -> unread > 0 -> clearUnread -> unread === 0
  await bob.send(session.aliceUid, 1, 'unread check message');
  await until(async () => {
    const st = await getStatus();
    return st.unreadCount > 0 ? st : null;
  }, 'unread count increments after Bob message');
  const clearRes = await fetch(`${base}/multidevicedemo/api/sessions/${sid}/clear-unread`, {
    method: 'POST',
    headers: authHeaders,
    body: '{}',
  });
  check('clear_unread_succeeded', clearRes.ok);
  const afterClear = await until(async () => {
    const st = await getStatus();
    return st.unreadCount === 0 ? st : null;
  }, 'unread count cleared to 0');
  check('cross_device_unread_cleared', afterClear.unreadCount === 0);

  // 7. Same-flag Master conflict: APP-2 connects as APP Master -> immediately kicks APP-1 with reasonCode=12, presence_conflict
  const app2 = await connectDeviceWS({ wsUrl: session.wsUrl, uid: session.aliceUid, token: byKey.app2.token, deviceId: byKey.app2.deviceId, deviceFlag: byKey.app2.deviceFlag });
  check('app2_master_connected', !app2.connectResult.error);
  await until(() => app1.disconnects.length > 0 && app1.isClosed(), 'APP-1 kicked by APP-2 Master conflict');
  check('master_conflict_disconnect_frame', Number(app1.disconnects[0].reasonCode) === 12 && app1.disconnects[0].reason === 'presence_conflict');
  check('other_platforms_untouched_by_app_master_kick', !pc1.isClosed() && !web1.isClosed() && !web2.isClosed());

  // 8. Targeted session_id kick on WEB-2 (reasonCode=130): kicks ONLY WEB-2, token NOT revoked -> reconnect succeeds!
  const stBeforeSessionKick = await until(async () => {
    const st = await getStatus();
    return st.online.find((r) => r.device_id === byKey.web2.deviceId) ? st : null;
  }, 'WEB-2 present in online status');
  const web2Route = stBeforeSessionKick.online.find((r) => r.device_id === byKey.web2.deviceId);
  const kickSessionRes = await fetch(`${base}/multidevicedemo/api/sessions/${sid}/kick`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({
      mode: 'session',
      sessionId: String(web2Route.session_id),
      reasonCode: 130,
      reason: '可疑会话临时下线',
    }),
  });
  check('session_kick_accepted', kickSessionRes.ok);
  await until(() => web2.disconnects.length > 0 && web2.isClosed(), 'WEB-2 kicked by session_id', 10000);
  check('session_kick_exact_reason', Number(web2.disconnects[0].reasonCode) === 130 && web2.disconnects[0].reason === '可疑会话临时下线');
  check('session_kick_does_not_affect_web1', !web1.isClosed() && !pc1.isClosed() && !app2.isClosed());
  const web2Reconnected = await connectDeviceWS({ wsUrl: session.wsUrl, uid: session.aliceUid, token: byKey.web2.token, deviceId: byKey.web2.deviceId, deviceFlag: byKey.web2.deviceFlag });
  check('session_kick_preserves_token_for_reconnect', !web2Reconnected.connectResult.error);

  // 9. Targeted device_id revoke on PC-1 (reasonCode=131): kicks PC-1 AND revokes token -> reconnect fails auth -> reissue restores!
  const kickDeviceRes = await fetch(`${base}/multidevicedemo/api/sessions/${sid}/kick`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({
      mode: 'device',
      deviceKey: 'pc1',
      reasonCode: 131,
      reason: '设备已挂失吊销',
    }),
  });
  check('device_revoke_accepted', kickDeviceRes.ok);
  await until(() => pc1.disconnects.length > 0 && pc1.isClosed(), 'PC-1 kicked by device_id', 10000);
  check('device_revoke_exact_reason', Number(pc1.disconnects[0].reasonCode) === 131 && pc1.disconnects[0].reason === '设备已挂失吊销');
  const pc1Denied = await connectDeviceWS({ wsUrl: session.wsUrl, uid: session.aliceUid, token: byKey.pc1.token, deviceId: byKey.pc1.deviceId, deviceFlag: byKey.pc1.deviceFlag });
  check('device_revoke_blocks_old_token_reconnect', Boolean(pc1Denied.connectResult.error));
  pc1Denied.close();

  // Send a message while PC-1 is offline/revoked so we can verify history catch-up on reconnect.
  const offlineWhilePcOut = await bob.send(session.aliceUid, 1, 'missed while pc1 offline');
  check('bob_send_while_pc1_offline_accepted', !offlineWhilePcOut.error && Number(offlineWhilePcOut.result?.reasonCode ?? 1) === 1);

  const reissueRes = await fetch(`${base}/multidevicedemo/api/sessions/${sid}/reissue`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ deviceKey: 'pc1' }),
  });
  check('device_reissue_accepted', reissueRes.ok);
  const reissued = await reissueRes.json();
  const pc1Restored = await connectDeviceWS({ wsUrl: session.wsUrl, uid: session.aliceUid, token: reissued.device.token, deviceId: reissued.device.deviceId, deviceFlag: reissued.device.deviceFlag });
  check('device_reissue_allows_reconnect', !pc1Restored.connectResult.error);

  const histRes = await fetch(`${base}/multidevicedemo/api/sessions/${sid}/history`, {
    headers: { Authorization: `Bearer ${session.sessionToken}` },
  });
  check('history_endpoint_ok', histRes.ok);
  const histData = await histRes.json();
  const histContents = (histData.messages || []).map((m) => m.content);
  const histSeqs = (histData.messages || []).map((m) => m.messageSeq);
  const seqAscending = histSeqs.every((seq, idx) => idx === 0 || seq > histSeqs[idx - 1]);
  check('reconnect_history_syncs_missed_and_prior_messages_in_order',
    seqAscending
    && histContents.includes('hello all alice devices')
    && histContents.includes('reply from app1 master')
    && histContents.includes('missed while pc1 offline'));

  // 10. Global User Send Ban: blocks Alice sends (ReasonSendBan=25) while Bob -> Alice receive still works; unban restores!
  const banOn = await fetch(`${base}/multidevicedemo/api/sessions/${sid}/send-ban`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ sendBan: 1 }),
  });
  check('user_send_ban_enabled', banOn.ok && (await banOn.json()).sendBan === 1);
  const bannedSend = await app2.send(session.peer.uid, 1, 'should be blocked by send ban');
  const bannedCode = Number(bannedSend.error?.code ?? bannedSend.result?.reasonCode ?? 0);
  check('user_send_ban_rejects_with_reason_25', bannedCode === 25);

  await bob.send(session.aliceUid, 1, 'bob still reaches banned alice');
  await until(() => app2.recvs.some((m) => decodeContent(m.payload) === 'bob still reaches banned alice'), 'banned Alice still receives Bob');
  check('user_send_ban_still_receives_incoming', true);

  const banOff = await fetch(`${base}/multidevicedemo/api/sessions/${sid}/send-ban`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ sendBan: 0 }),
  });
  check('user_send_ban_lifted', banOff.ok && (await banOff.json()).sendBan === 0);
  const unbannedSend = await app2.send(session.peer.uid, 1, 'alice can send again');
  check('alice_send_restored_after_unban', !unbannedSend.error && Number(unbannedSend.result?.reasonCode ?? 1) === 1);

  // 11. All-device force logout (device_flag = -1)
  const kickAllRes = await fetch(`${base}/multidevicedemo/api/sessions/${sid}/kick`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ mode: 'all', reasonCode: 132, reason: '账号修改密码全端强制退出' }),
  });
  check('all_device_kick_accepted', kickAllRes.ok);
  await until(() => [app2, pc1Restored, web1, web2Reconnected].every((c) => c.disconnects.length > 0 && c.isClosed()), 'all remaining devices kicked', 10000);
  check('all_devices_received_kick_reason_132', [app2, pc1Restored, web1, web2Reconnected].every((c) => Number(c.disconnects[0].reasonCode) === 132));
  await until(async () => (await getStatus()).online.length === 0, 'online status empty after all-device logout', 10000);
  check('online_status_empty_after_kick_all', true);

  // 12. Cleanup session
  const delRes = await fetch(`${base}/multidevicedemo/api/sessions/${sid}`, {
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
  console.error('Multi-Device Demo E2E failed. Evidence:', evidence);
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
