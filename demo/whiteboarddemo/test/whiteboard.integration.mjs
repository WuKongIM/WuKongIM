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

async function waitReady(url, check, timeoutMs = 20000) {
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

async function connectRpcWs({ wsUrl, uid, token, deviceId, deviceFlag }) {
  const ws = new WebSocket(wsUrl);
  const received = [];
  const pending = new Map();
  let seq = 0;

  await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('WS open timeout')), 5000);
    ws.onopen = () => {
      clearTimeout(timer);
      resolve();
    };
    ws.onerror = (err) => {
      clearTimeout(timer);
      reject(err);
    };
    ws.onmessage = (ev) => {
      const msg = JSON.parse(String(ev.data));
      if (msg.id && !msg.method) {
        const entry = pending.get(String(msg.id));
        if (entry) {
          pending.delete(String(msg.id));
          entry.resolve(msg);
        }
        return;
      }
      if (msg.method === 'recv' && msg.params) {
        received.push(msg.params);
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
      const id = `t-${++seq}`;
      const timer = setTimeout(() => {
        pending.delete(id);
        reject(new Error(`${method} timeout`));
      }, 6000);
      pending.set(id, {
        resolve: (v) => {
          clearTimeout(timer);
          resolve(v);
        },
      });
      ws.send(JSON.stringify({ jsonrpc: '2.0', id, method, params }));
    });

  const conn = await call('connect', { uid, token, deviceId, deviceFlag, clientTimestamp: Date.now() });
  assert.equal(conn.error, undefined, `connect error for ${uid}: ${JSON.stringify(conn.error)}`);
  return { ws, call, received, close: () => ws.close() };
}

async function waitFor(predicate, label, timeoutMs = 6000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (predicate()) return;
    await new Promise((r) => setTimeout(r, 40));
  }
  throw new Error(`Timed out waiting for: ${label}`);
}

const runDir = mkdtempSync(join(tmpdir(), 'wk-whiteboard-it-'));
const [httpPort, raftPort, wsPort, mgrPort, demoPort] = await Promise.all([
  freePort(), freePort(), freePort(), freePort(), freePort(),
]);

writeFileSync(
  join(runDir, 'wukongim.toml'),
  `[node]
id = 1
data_dir = ${JSON.stringify(join(runDir, 'data'))}
[cluster]
id = "wb-it-cluster"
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
let wkLog = '';
wkProc.stdout.on('data', (d) => { wkLog = (wkLog + d).slice(-16384); });
wkProc.stderr.on('data', (d) => { wkLog = (wkLog + d).slice(-16384); });
const demoProc = spawn(process.execPath, ['server.mjs'], {
  cwd: demoDir,
  env: {
    ...cleanEnv,
    WK_DEMO_PORT: String(demoPort),
    WK_DEMO_API_URL: `http://127.0.0.1:${httpPort}`,
  },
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
  const demoBase = `http://127.0.0.1:${demoPort}/whiteboarddemo`;
  await waitReady(`${apiBase}/readyz`, async (r) => (await r.json()).ready === true);
  await waitReady(`${demoBase}/api/health`, async (r) => (await r.json()).ready === true);
  check(true, 'WuKongIM cluster and Whiteboard Demo backend ready');

  // 1. Static HTML served with injected metadata
  const html = await fetch(`${demoBase}/`).then((r) => r.text());
  check(html.includes('wk-whiteboard-backend') && html.includes('wk-demo-home'), 'Whiteboard HTML injects metadata');

  // 2. Create session & connect Alice + Bob over real JSON-RPC WebSocket
  const session = await fetch(`${demoBase}/api/session`, { method: 'POST' }).then((r) => r.json());
  check(Boolean(session.sessionId && session.sessionToken && session.channelId), 'Session created with channel and credentials');
  const headers = { 'Content-Type': 'application/json', 'X-WK-Demo-Token': session.sessionToken };

  const alice = await connectRpcWs({ wsUrl: session.wsUrl, ...session.alice });
  const bob = await connectRpcWs({ wsUrl: session.wsUrl, ...session.bob });
  check(true, 'Alice and Bob connected over real JSON-RPC WebSocket');

  // 3. Transient no_persist=1 cursor/sparkle delivered live to Bob, 0 persisted rows
  const transientAck = await alice.call('send', {
    channelId: session.channelId,
    channelType: session.channelType,
    header: { noPersist: true, redDot: false },
    clientMsgNo: 'wb-transient-1',
    payload: { transient: true, actor: 'alice', op: 'sparkle', x: 180, y: 140, color: '#e11d48' },
  });
  check(!transientAck.error, 'Alice sent transient no_persist=1 frame via JSON-RPC WS');
  await waitFor(() => bob.received.some((f) => f.header?.noPersist === true || f.header?.no_persist === true || f.payload?.op === 'sparkle'), 'Bob receives transient sparkle');
  check(true, 'Bob received live transient no_persist=1 pulse over WebSocket');

  const syncAfterTransient = await fetch(`${demoBase}/api/session/sync`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, loginRole: 'bob', startSeq: 0 }),
  }).then((r) => r.json());
  check(syncAfterTransient.count === 0, `Transient no_persist=1 left 0 durable rows in Pebble (count=${syncAfterTransient.count})`);

  // 4. Durable stroke via WS persists with seq=1 and syncs live to Bob
  const stroke1Ack = await alice.call('send', {
    channelId: session.channelId,
    channelType: session.channelType,
    header: { noPersist: false, redDot: false },
    clientMsgNo: 'wb-stroke-1',
    payload: { kind: 'stroke', opId: 's1', actor: 'alice', color: '#14533c', width: 3, points: [{ x: 10, y: 20 }, { x: 120, y: 90 }] },
  });
  check(Number(stroke1Ack.result?.messageSeq) === 1, `Durable stroke #1 assigned messageSeq=1 (got ${stroke1Ack.result?.messageSeq})`);
  await waitFor(() => bob.received.some((f) => Number(f.messageSeq) === 1), 'Bob receives durable stroke #1');
  check(true, 'Bob received durable stroke #1 live over WebSocket');

  // 5. Bob disconnects; Alice draws 2 durable shapes while Bob is offline
  bob.close();
  await new Promise((r) => setTimeout(r, 150));
  const stroke2 = await fetch(`${demoBase}/api/session/send`, {
    method: 'POST',
    headers,
    body: JSON.stringify({
      sessionId: session.sessionId,
      actor: 'alice',
      noPersist: false,
      payload: { kind: 'rect', opId: 'r2', actor: 'alice', color: '#e11d48', width: 3, points: [{ x: 50, y: 50 }, { x: 180, y: 150 }] },
    }),
  }).then((r) => r.json());
  const stroke3 = await fetch(`${demoBase}/api/session/send`, {
    method: 'POST',
    headers,
    body: JSON.stringify({
      sessionId: session.sessionId,
      actor: 'alice',
      noPersist: false,
      payload: { kind: 'arrow', opId: 'a3', actor: 'alice', color: '#d97706', width: 3, points: [{ x: 200, y: 100 }, { x: 360, y: 200 }] },
    }),
  }).then((r) => r.json());
  check(stroke2.messageSeq === 2 && stroke3.messageSeq === 3, `Offline durable strokes ordered sequentially (#${stroke2.messageSeq}, #${stroke3.messageSeq})`);

  // 6. Bob catches up incrementally from startSeq=2 via /channel/messagesync
  const incremental = await fetch(`${demoBase}/api/session/sync`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, loginRole: 'bob', startSeq: 2 }),
  }).then((r) => r.json());
  check(incremental.count === 2 && incremental.ops[0].messageSeq === 2 && incremental.ops[1].messageSeq === 3, 'Bob incrementally caught up exact missed ops #2 and #3');

  // 7. Full reload replay from startSeq=0 returns all 3 durable ops and 0 transient frames
  const fullReplay = await fetch(`${demoBase}/api/session/sync`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, loginRole: 'alice', startSeq: 0 }),
  }).then((r) => r.json());
  check(fullReplay.count === 3 && fullReplay.maxSeq === 3, `Full canvas reload replay returns 3 durable ops with 0 transient clutter`);

  // 8. Unauthorized session token rejected with 401
  const badAuth = await fetch(`${demoBase}/api/session/sync`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-WK-Demo-Token': 'wrong-token' },
    body: JSON.stringify({ sessionId: session.sessionId, loginRole: 'bob', startSeq: 0 }),
  });
  check(badAuth.status === 401, 'Invalid demo token rejected with HTTP 401');

  alice.close();
  console.log(`\nWhiteboard Demo integration test PASSED (${passed} checks).`);
} finally {
  demoProc.kill('SIGTERM');
  wkProc.kill('SIGTERM');
  await new Promise((r) => setTimeout(r, 300));
  rmSync(runDir, { recursive: true, force: true });
}
