// Process-level black-box acceptance for Webhook Moderation & Offline Push Demo (/webhookdemo/).
// Failure inventory declared before implementation:
// 1. Embedded /webhookdemo/ bundle missing or permits POST (must be 405).
// 2. Loopback server misses meta tags, fails cross-origin 403 guard, or accepts malformed asset path %XX.
// 3. HMAC-SHA256 signature verification fails to reject/flag forged callbacks or fails on real WuKongIM signatures.
// 4. Shared-cluster isolation fails: msg.before_send for an unrelated channel must immediately return {"allow":true}.
// 5. Real user.session.status structured callbacks fail to record Bob online/offline transitions with valid HMAC.
// 6. Real msg.before_send ALLOW path fails to deliver message + record msg.notify.
// 7. Real msg.before_send REWRITE path fails to redact sensitive text in BOTH live delivery AND /channel/messagesync history.
// 8. Real msg.before_send REJECT path fails to return custom business reasonCode=200 or leaks message into history.
// 9. Runtime rule mutation fails to apply new reject keyword and custom reasonCode=205.
// 10. Real msg.offline callback fails when Bob disconnects, fails to create idempotent Outbox entry, or duplicates on replay.
// 11. Offline recovery via history sync fails to return the committed message when Bob comes back online.
// 12. Live SSE stream (/webhookdemo/api/sessions/:id/stream) fails to emit real webhook events.
import assert from 'node:assert/strict';
import { createHmac } from 'node:crypto';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { createServer } from 'node:net';
import { spawn } from 'node:child_process';
import { once } from 'node:events';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const cwd = fileURLToPath(new URL('../', import.meta.url));
const evidence = process.env.WK_WEBHOOK_DEMO_REPORT_DIR || await mkdtemp(join(tmpdir(), 'wk-webhook-demo-'));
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

async function connectWS({ wsUrl, uid, token, deviceId, deviceFlag = 1 }) {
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
    const id = `wh-${++seq}`;
    const timer = setTimeout(() => { pending.delete(id); reject(new Error(`${method} timeout`)); }, 10000);
    pending.set(id, (v) => { clearTimeout(timer); resolve(v); });
    ws.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
  });

  const conn = await call('connect', { uid, token, deviceId, deviceFlag, clientTimestamp: Date.now() });
  assert(!conn.error, `connect failed for ${uid}: ${JSON.stringify(conn.error)}`);
  const client = {
    ws,
    recvs,
    send: async (channelId, channelType, text) => call('send', {
      channelId,
      channelType,
      clientMsgNo: `wh-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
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

function signWebhook(secret, timestamp, rawBody) {
  const mac = createHmac('sha256', secret).update(`${timestamp}.${rawBody}`).digest('hex');
  return `sha256=${mac}`;
}

let sseAbort = null;
try {
  assert(process.env.WK_DEMO_SERVER_BIN, 'WK_DEMO_SERVER_BIN is required');
  const [httpPort, raftPort, wsPort, demoPort] = await Promise.all([reservePort(), reservePort(), reservePort(), reservePort()]);
  const api = `http://127.0.0.1:${httpPort}`;
  const base = `http://127.0.0.1:${demoPort}`;
  const webhookSecret = 'wk-webhook-demo-e2e-secret-2026';

  const cleanEnv = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith('WK_')));

  // Start webhook receiver BEFORE WuKongIM so callbacks are reachable from boot.
  startChild('webhook', process.execPath, ['server.mjs'], {
    ...cleanEnv,
    WK_DEMO_PORT: String(demoPort),
    WK_DEMO_API_URL: api,
    WK_DEMO_WEBHOOK_SECRET: webhookSecret,
  });
  await waitReady(`${base}/webhookdemo/api/health`, async (r) => (await r.json()).ready === true);

  await rm(join(evidence, 'data'), { recursive: true, force: true });
  const toml = `[node]
id = 1
data_dir = "${evidence}/data"
[cluster]
id = "webhook-demo-e2e"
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
[webhook]
http_addr = "${base}/webhookdemo/hook"
secret = "${webhookSecret}"
focus_events = ["msg.notify", "msg.offline", "user.session.status"]
queue_size = 1024
workers = 4
msg_notify_batch_max_wait = "100ms"
online_status_batch_max_wait = "150ms"
request_timeout = "3s"
retry_max_attempts = 2
[webhook.before_send]
enabled = true
http_addr = "${base}/webhookdemo/before-send"
secret = "${webhookSecret}"
timeout = "500ms"
on_timeout = "allow"
on_error = "allow"
max_in_flight = 64
[plugin]
enable = false
[log]
level = "warn"
dir = "${evidence}/logs"
`;
  await writeFile(join(evidence, 'wukongim.toml'), toml);

  startChild('wukongim', process.env.WK_DEMO_SERVER_BIN, ['-config', join(evidence, 'wukongim.toml')], cleanEnv);
  await waitReady(`${api}/readyz`, async (r) => (await r.json()).ready === true);

  // 1-2. Embedded bundle & backend guards
  const embedded = await fetch(`${api}/webhookdemo/`);
  const embeddedHtml = await embedded.text();
  check('embedded_webhook_bundle_served', embedded.ok && embeddedHtml.includes('<div id="app">'));
  check('embedded_webhook_rejects_post', (await fetch(`${api}/webhookdemo/`, { method: 'POST' })).status === 405);

  const served = await fetch(`${base}/webhookdemo/`);
  const servedHtml = await served.text();
  check('backend_injects_meta_tags', served.ok && servedHtml.includes('wk-webhook-backend') && servedHtml.includes(`name="wk-demo-home" content="${api}/demos/"`));
  check('backend_rejects_cross_origin', (await fetch(`${base}/webhookdemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Origin: 'https://evil.example' },
    body: '{}',
  })).status === 403);
  check('backend_rejects_malformed_asset_400', (await fetch(`${base}/webhookdemo/assets/%XX.js`)).status === 400);

  // 3. Forged signature rejected on webhook receiver
  const forgedRes = await fetch(`${base}/webhookdemo/before-send?event=msg.before_send`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'X-WK-Timestamp': String(Math.floor(Date.now() / 1000)),
      'X-WK-Signature': 'sha256=' + '0'.repeat(64),
    },
    body: JSON.stringify({ from_uid: 'attacker', channel_id: 'whdemo-fake', channel_type: 2, client_msg_no: 'f1', payload: Buffer.from('hi').toString('base64') }),
  });
  check('forged_hmac_signature_rejected_401', forgedRes.status === 401);

  // 4. Shared-cluster isolation: valid signed before_send for unrelated channel fast-paths allow:true
  const unrelatedBody = JSON.stringify({
    from_uid: 'chat-user',
    channel_id: 'unrelated-chat-room',
    channel_type: 2,
    client_msg_no: 'u-1',
    payload: Buffer.from(JSON.stringify({ type: 1, content: '免费刷单返现 13812345678' })).toString('base64'),
  });
  const tsNow = String(Math.floor(Date.now() / 1000));
  const unrelatedRes = await fetch(`${base}/webhookdemo/before-send?event=msg.before_send`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'X-WK-Timestamp': tsNow,
      'X-WK-Signature': signWebhook(webhookSecret, tsNow, unrelatedBody),
    },
    body: unrelatedBody,
  });
  const unrelatedDecision = await unrelatedRes.json();
  check('unrelated_channel_passthrough_allow', unrelatedRes.ok && unrelatedDecision.allow === true && unrelatedDecision.payload === undefined);

  // Create session
  const created = await fetch(`${base}/webhookdemo/api/sessions`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
  });
  check('session_created', created.status === 201);
  const session = await created.json();
  const sid = session.sessionId;
  const authHeaders = { 'Content-Type': 'application/json', Authorization: `Bearer ${session.sessionToken}` };
  const getState = () => fetch(`${base}/webhookdemo/api/sessions/${sid}/state`, { headers: { Authorization: `Bearer ${session.sessionToken}` } }).then((r) => r.json());

  // 12. Open SSE stream and collect live pushed events
  sseAbort = new AbortController();
  const sseChunks = [];
  const ssePromise = fetch(`${base}/webhookdemo/api/sessions/${sid}/stream?token=${encodeURIComponent(session.sessionToken)}`, {
    signal: sseAbort.signal,
  }).then(async (res) => {
    check('sse_stream_connected', res.ok && (res.headers.get('content-type') || '').includes('text/event-stream'));
    const reader = res.body.getReader();
    const decoder = new TextDecoder();
    try {
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        sseChunks.push(decoder.decode(value, { stream: true }));
      }
    } catch {}
  }).catch(() => {});

  // 5. Connect Alice and Bob -> verify real user.session.status online callback with valid HMAC
  const alice = await connectWS({ wsUrl: session.wsUrl, uid: session.alice.uid, token: session.alice.token, deviceId: session.alice.deviceId });
  const bob = await connectWS({ wsUrl: session.wsUrl, uid: session.bob.uid, token: session.bob.token, deviceId: session.bob.deviceId });

  await until(async () => {
    const st = await getState();
    return st.events.some((e) => e.event === 'user.session.status' && e.signatureValid && e.summary.includes(session.bob.uid) && e.decision === 'ONLINE');
  }, 'Bob user.session.status ONLINE webhook');
  check('real_session_status_online_verified', true);

  // 6. ALLOW path
  const allowAck = await alice.send(session.channelId, 2, '下午三点评审架构方案');
  check('before_send_allow_ack_success', !allowAck.error && Number(allowAck.result?.reasonCode ?? 1) === 1);
  await until(() => bob.recvs.some((m) => decodeContent(m.payload) === '下午三点评审架构方案'), 'Bob receives allowed message');
  await until(async () => {
    const st = await getState();
    return st.events.some((e) => e.event === 'msg.before_send' && e.decision === 'ALLOW' && e.signatureValid)
      && st.events.some((e) => e.event === 'msg.notify' && e.signatureValid && e.summary.includes('下午三点评审架构方案'));
  }, 'ALLOW before_send + msg.notify recorded');
  check('real_allow_before_send_and_notify_verified', true);

  // 7. REWRITE (redaction) path: phone number redacted in BOTH live delivery AND persisted history!
  const rewriteAck = await alice.send(session.channelId, 2, '请联系 13812345678 确认排期');
  check('before_send_rewrite_ack_success', !rewriteAck.error && Number(rewriteAck.result?.reasonCode ?? 1) === 1);
  await until(() => bob.recvs.some((m) => decodeContent(m.payload) === '请联系 138****5678 确认排期'), 'Bob receives redacted message');
  check('live_delivery_contains_redacted_text', !bob.recvs.some((m) => decodeContent(m.payload).includes('13812345678')));

  const histAfterRewrite = await fetch(`${base}/webhookdemo/api/sessions/${sid}/history`, {
    headers: { Authorization: `Bearer ${session.sessionToken}` },
  }).then((r) => r.json());
  check('persisted_history_stores_redacted_text_not_raw',
    histAfterRewrite.messages.some((m) => m.content === '请联系 138****5678 确认排期')
    && !histAfterRewrite.messages.some((m) => m.content.includes('13812345678')));

  // 8. REJECT path: custom business reasonCode=200, NOT delivered, NOT persisted!
  const rejectAck = await alice.send(session.channelId, 2, '测试违规：免费刷单返现');
  const rejectCode = Number(rejectAck.error?.code ?? rejectAck.result?.reasonCode ?? 0);
  check('before_send_reject_returns_custom_reason_200', rejectCode === 200);
  await until(async () => {
    const st = await getState();
    return st.events.some((e) => e.event === 'msg.before_send' && e.decision === 'REJECT(200)' && e.signatureValid);
  }, 'REJECT(200) before_send event recorded');
  const histAfterReject = await fetch(`${base}/webhookdemo/api/sessions/${sid}/history`, {
    headers: { Authorization: `Bearer ${session.sessionToken}` },
  }).then((r) => r.json());
  check('rejected_message_absent_from_delivery_and_history',
    !bob.recvs.some((m) => decodeContent(m.payload).includes('免费刷单返现'))
    && !histAfterReject.messages.some((m) => m.content.includes('免费刷单返现')));

  // 9. Dynamic rule mutation: add custom reject word + reasonCode=205
  const ruleRes = await fetch(`${base}/webhookdemo/api/sessions/${sid}/rules`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({
      rejectWords: ['免费刷单', '内部机密'],
      rejectCode: 205,
    }),
  });
  check('rules_updated', ruleRes.ok);
  const customRejectAck = await alice.send(session.channelId, 2, '转发内部机密文档');
  const customRejectCode = Number(customRejectAck.error?.code ?? customRejectAck.result?.reasonCode ?? 0);
  check('dynamic_rule_enforces_reason_205', customRejectCode === 205);

  // 10. Offline push flow: disconnect Bob -> user.session.status OFFLINE -> Alice sends -> real msg.offline -> idempotent Outbox!
  bob.close();
  await until(async () => {
    const st = await getState();
    return st.events.some((e) => e.event === 'user.session.status' && e.signatureValid && e.summary.includes(session.bob.uid) && e.decision === 'OFFLINE');
  }, 'Bob user.session.status OFFLINE webhook');
  check('real_session_status_offline_verified', true);

  const offlineSend = await alice.send(session.channelId, 2, 'Bob 离线时的紧急工单提醒');
  check('offline_target_message_committed', !offlineSend.error && Number(offlineSend.result?.reasonCode ?? 1) === 1);
  const offlineMsgId = String(offlineSend.result?.messageId || '');

  const stateWithOutbox = await until(async () => {
    const st = await getState();
    return st.outbox.some((o) => o.uid === session.bob.uid && o.preview.includes('紧急工单提醒')) ? st : null;
  }, 'msg.offline creates Outbox notification for Bob');
  check('real_msg_offline_and_outbox_created', stateWithOutbox.events.some((e) => e.event === 'msg.offline' && e.signatureValid));

  // Verify Outbox idempotency by replaying a signed msg.offline with the exact same message_id + uid
  const replayBody = JSON.stringify({
    message_id: Number(offlineMsgId) || 999001,
    message_idstr: offlineMsgId || '999001',
    client_msg_no: 'replay-check',
    message_seq: Number(offlineSend.result?.messageSeq || 3),
    from_uid: session.alice.uid,
    channel_id: session.channelId,
    channel_type: 2,
    payload: Buffer.from(JSON.stringify({ type: 1, content: 'Bob 离线时的紧急工单提醒' })).toString('base64'),
    to_uids: [session.bob.uid],
  });
  const tsReplay = String(Math.floor(Date.now() / 1000));
  const outboxCountBefore = stateWithOutbox.outbox.length;
  const replayRes = await fetch(`${base}/webhookdemo/hook?event=msg.offline`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'X-WK-Timestamp': tsReplay,
      'X-WK-Signature': signWebhook(webhookSecret, tsReplay, replayBody),
    },
    body: replayBody,
  });
  check('outbox_idempotent_on_duplicate_offline_webhook', replayRes.ok && (await getState()).outbox.length === outboxCountBefore);

  // 11. Bob recovers original message from history after reconnect and clears all pending outbox pushes
  const bobRecovered = await connectWS({ wsUrl: session.wsUrl, uid: session.bob.uid, token: session.bob.token, deviceId: session.bob.deviceId });
  const histAfterRecover = await fetch(`${base}/webhookdemo/api/sessions/${sid}/history`, {
    headers: { Authorization: `Bearer ${session.sessionToken}` },
  }).then((r) => r.json());
  check('bob_offline_recovery_fetches_committed_message', histAfterRecover.messages.some((m) => m.content === 'Bob 离线时的紧急工单提醒'));
  const ackAllRes = await fetch(`${base}/webhookdemo/api/sessions/${sid}/outbox-ack`, {
    method: 'POST',
    headers: authHeaders,
    body: JSON.stringify({ outboxId: 'all' }),
  });
  const ackAllData = await ackAllRes.json();
  check('outbox_ack_all_marks_recovered', ackAllRes.ok && (ackAllData.outbox || []).every((o) => o.status === 'opened_and_recovered'));
  bobRecovered.close();

  // Verify SSE stream received real events
  await until(() => sseChunks.join('').includes('msg.before_send') && sseChunks.join('').includes('msg.offline'), 'SSE stream delivers live webhook events');
  check('sse_stream_pushed_live_webhook_events', true);

  // Cleanup
  sseAbort.abort();
  await ssePromise;
  const delRes = await fetch(`${base}/webhookdemo/api/sessions/${sid}`, {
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
  console.error('Webhook Demo E2E failed. Evidence:', evidence);
  throw err;
} finally {
  if (sseAbort) sseAbort.abort();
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
