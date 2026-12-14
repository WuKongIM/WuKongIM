import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('../../..', import.meta.url));
const demoDir = fileURLToPath(new URL('..', import.meta.url));
const serverBin = process.env.WK_DEMO_SERVER_BIN;

if (!serverBin) {
  console.error('Missing WK_DEMO_SERVER_BIN');
  process.exit(1);
}

function freePort() {
  return new Promise((resolve, reject) => {
    const s = createServer();
    s.once('error', reject);
    s.listen(0, '127.0.0.1', () => {
      const p = s.address().port;
      s.close(() => resolve(p));
    });
  });
}

async function waitReady(url, check, timeoutMs = 25000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url, { signal: AbortSignal.timeout(1500) });
      if (res.ok && (await check(res))) return;
    } catch {}
    await new Promise((r) => setTimeout(r, 120));
  }
  throw new Error(`Service not ready: ${url}`);
}

function decodePayload(raw) {
  if (raw && typeof raw === 'object') return raw;
  if (typeof raw === 'string') {
    try {
      return JSON.parse(Buffer.from(raw, 'base64').toString('utf8'));
    } catch {
      return { raw };
    }
  }
  return {};
}

async function connectRpcWs({ wsUrl, uid, token, deviceId, deviceFlag }) {
  const ws = new WebSocket(wsUrl);
  const received = [];
  const pending = new Map();
  let seq = 0;

  await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('WS open timeout')), 5000);
    ws.onopen = () => { clearTimeout(timer); resolve(); };
    ws.onerror = (err) => { clearTimeout(timer); reject(err); };
    ws.onmessage = (ev) => {
      const msg = JSON.parse(String(ev.data));
      if (msg.id && !msg.method) {
        const entry = pending.get(String(msg.id));
        if (entry) { pending.delete(String(msg.id)); entry.resolve(msg); }
        return;
      }
      if (msg.method === 'recv' && msg.params) {
        received.push({ ...msg.params, decoded: decodePayload(msg.params.payload) });
        ws.send(JSON.stringify({
          jsonrpc: '2.0',
          method: 'recvack',
          params: { messageId: String(msg.params.messageId || ''), messageSeq: Number(msg.params.messageSeq || 0) },
        }));
      }
    };
  });

  const call = (method, params) =>
    new Promise((resolve, reject) => {
      const id = `c-${++seq}`;
      const timer = setTimeout(() => { pending.delete(id); reject(new Error(`${method} timeout`)); }, 6000);
      pending.set(id, { resolve: (v) => { clearTimeout(timer); resolve(v); } });
      ws.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
    });

  const conn = await call('connect', { uid, token, deviceId, deviceFlag, clientTimestamp: Date.now() });
  assert.equal(conn.error, undefined, `connect error for ${uid}: ${JSON.stringify(conn.error)}`);
  return { ws, received, close: () => ws.close() };
}

async function waitFor(predicate, label, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await new Promise((r) => setTimeout(r, 40));
  }
  throw new Error(`Timed out waiting for: ${label}`);
}

const runDir = mkdtempSync(join(tmpdir(), 'wk-call-it-'));
const [httpPort, raftPort, wsPort, mgrPort, demoPort] = await Promise.all([
  freePort(), freePort(), freePort(), freePort(), freePort(),
]);

writeFileSync(
  join(runDir, 'wukongim.toml'),
  `[node]
id = 1
data_dir = ${JSON.stringify(join(runDir, 'data'))}
[cluster]
id = "call-it-cluster"
listen_addr = "127.0.0.1:${raftPort}"
nodes = [{id = 1, addr = "127.0.0.1:${raftPort}"}]
initial_slot_count = 8
hash_slot_count = 256
slot_replica_n = 1
[api]
listen_addr = "127.0.0.1:${httpPort}"
external_ws_addr = "ws://127.0.0.1:${wsPort}"
[manager]
listen_addr = "127.0.0.1:${mgrPort}"
[gateway]
token_auth_on = true
listeners = [{name = "ws", network = "websocket", address = "127.0.0.1:${wsPort}", transport = "gnet", protocol = "wsmux"}]
[plugin]
enable = false
[log]
level = "warn"
dir = ${JSON.stringify(join(runDir, 'logs'))}
`,
);

const cleanEnv = Object.fromEntries(Object.entries(process.env).filter(([k]) => !k.startsWith('WK_')));
const wkProc = spawn(serverBin, ['-config', join(runDir, 'wukongim.toml')], { cwd: root, env: cleanEnv, stdio: ['ignore', 'pipe', 'pipe'] });
const demoProc = spawn(process.execPath, ['server.mjs'], {
  cwd: demoDir,
  env: { ...cleanEnv, WK_DEMO_PORT: String(demoPort), WK_DEMO_API_URL: `http://127.0.0.1:${httpPort}` },
  stdio: ['ignore', 'pipe', 'pipe'],
});

let passed = 0;
function check(cond, label) {
  assert.ok(cond, label);
  passed += 1;
  console.log(`  PASS [${passed}] ${label}`);
}

try {
  const apiBase = `http://127.0.0.1:${httpPort}`;
  const demoBase = `http://127.0.0.1:${demoPort}/calldemo`;
  await waitReady(`${apiBase}/readyz`, async (r) => (await r.json()).ready === true);
  await waitReady(`${demoBase}/api/health`, async (r) => (await r.json()).ready === true);
  check(true, 'WuKongIM cluster and Call Signaling Demo ready');

  const html = await fetch(`${demoBase}/`).then((r) => r.text());
  check(html.includes('wk-call-backend') && html.includes('wk-demo-home'), 'Call Demo HTML injects metadata');

  const session = await fetch(`${demoBase}/api/session`, { method: 'POST' }).then((r) => r.json());
  check(Boolean(session.sessionId && session.sessionToken && session.cmdChannelId), 'Session provisioned with System UID and CMD channel');
  const headers = { 'Content-Type': 'application/json', 'X-WK-Demo-Token': session.sessionToken };

  const alice = await connectRpcWs({ wsUrl: session.wsUrl, ...session.alice });
  const bobPhone = await connectRpcWs({ wsUrl: session.wsUrl, ...session.bobPhone });
  const bobPc = await connectRpcWs({ wsUrl: session.wsUrl, ...session.bobPc });
  check(true, 'Alice + Bob Phone (flag=0) + Bob PC (flag=2) all connected simultaneously');

  // 1. Invite rings BOTH Bob Phone & Bob PC simultaneously (no_persist=1)
  const invite = await fetch(`${demoBase}/api/call/invite`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, mode: 'voice' }),
  }).then((r) => r.json());
  check(invite.online === true && Boolean(invite.callId), 'Online probe confirmed Bob online and sent no_persist=1 call.invite');
  await waitFor(() => bobPhone.received.some((f) => f.decoded.kind === 'call.invite'), 'Bob Phone rings');
  await waitFor(() => bobPc.received.some((f) => f.decoded.kind === 'call.invite'), 'Bob PC rings');
  check(true, 'Both Bob Phone and Bob PC received call.invite simultaneously');

  // 2. Bob Phone answers -> Alice receives call.accept AND Bob PC receives sync_once=1 call.stop_ring
  const ans = await fetch(`${demoBase}/api/call/answer`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, callId: invite.callId, device: 'phone' }),
  }).then((r) => r.json());
  check(ans.device === 'phone', 'Bob Phone answered call');
  await waitFor(() => alice.received.some((f) => f.decoded.kind === 'call.accept'), 'Alice receives call.accept');
  await waitFor(() => bobPc.received.some((f) => f.decoded.kind === 'call.stop_ring' && f.decoded.handledBy === 'phone'), 'Bob PC receives stop_ring CMD');
  check(true, 'Alice received call.accept and Bob PC received sync_once=1 stop_ring instantaneously');

  // 3. ICE signaling pulse (no_persist=1) reaches Bob without persisting to history
  await fetch(`${demoBase}/api/call/ice`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, callId: invite.callId, actor: 'alice', candidate: 'srflx 192.0.2.9:4000' }),
  });
  await waitFor(() => bobPhone.received.some((f) => f.decoded.kind === 'call.ice'), 'Bob receives ICE pulse');
  const histMidCall = await fetch(`${demoBase}/api/call/history`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, role: 'bob' }),
  }).then((r) => r.json());
  check(histMidCall.count === 0, `Transient invite/accept/ice signals left 0 rows in person history (count=${histMidCall.count})`);

  // 4. Hangup persists 1 durable call.record card and drains CMD with 0 conversation pollution
  const hang = await fetch(`${demoBase}/api/call/hangup`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, callId: invite.callId, actor: 'alice', durationSec: 18 }),
  }).then((r) => r.json());
  check(hang.wasConnected === true && hang.record.messageSeq === 1, 'Hangup persisted durable call.record seq #1');
  const cmdCheck = await fetch(`${demoBase}/api/call/cmd-drain`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId }),
  }).then((r) => r.json());
  check(cmdCheck.cmdPolluted === false && cmdCheck.ackedCmdSeq >= 1, `CMD queue drained (ackedSeq=${cmdCheck.ackedCmdSeq}) with 0 chat list pollution`);

  // 5. Bob disconnects all devices -> Alice invite detects offline and writes missed_offline record
  bobPhone.close();
  bobPc.close();
  await new Promise((r) => setTimeout(r, 350));
  const missed = await fetch(`${demoBase}/api/call/invite`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, mode: 'video' }),
  }).then((r) => r.json());
  check(missed.online === false && missed.record?.payload?.outcome === 'missed_offline', 'Offline call detected by /user/onlinestatus and wrote missed_offline card');

  const histAfter = await fetch(`${demoBase}/api/call/history`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, role: 'bob' }),
  }).then((r) => r.json());
  check(histAfter.count === 2, `Bob history sync contains exact 2 durable call cards (completed + missed_offline), got ${histAfter.count}`);

  alice.close();
  console.log(`\nCall Signaling Demo integration test PASSED (${passed} checks).`);
} finally {
  demoProc.kill('SIGTERM');
  wkProc.kill('SIGTERM');
  await new Promise((r) => setTimeout(r, 300));
  rmSync(runDir, { recursive: true, force: true });
}
