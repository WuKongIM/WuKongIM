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

const runDir = mkdtempSync(join(tmpdir(), 'wk-trace-it-'));
const [httpPort, raftPort, wsPort, mgrPort, demoPort] = await Promise.all([
  freePort(), freePort(), freePort(), freePort(), freePort(),
]);

writeFileSync(
  join(runDir, 'wukongim.toml'),
  `[node]
id = 1
data_dir = ${JSON.stringify(join(runDir, 'data'))}
[cluster]
id = "trace-it-cluster"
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
[observability]
metrics_enable = true
debug_api_enable = true
[top]
api_enable = true
collect_interval = "1s"
[diagnostics]
enable = true
sample_rate = 1.0
deep_sample_rate = 1.0
error_sample_rate = 1.0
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
  const demoBase = `http://127.0.0.1:${demoPort}/tracedemo`;
  await waitReady(`${apiBase}/readyz`, async (r) => (await r.json()).ready === true);
  await waitReady(`${demoBase}/api/health`, async (r) => (await r.json()).ready === true);
  check(true, 'WuKongIM cluster (diagnostics + debug_api) and Trace X-Ray Demo ready');

  const html = await fetch(`${demoBase}/`).then((r) => r.text());
  check(html.includes('wk-trace-backend') && html.includes('wk-demo-home'), 'Trace Demo HTML injects metadata');

  const session = await fetch(`${demoBase}/api/session`, { method: 'POST' }).then((r) => r.json());
  check(Boolean(session.sessionId && session.sessionToken && session.cluster?.available), 'Session created with live /debug/cluster snapshot');
  check(Array.isArray(session.cluster.slots) && session.cluster.slots.length === 8, `Cluster exposes 8 logical Raft slots (got ${session.cluster.slots?.length})`);
  check(Array.isArray(session.routeBatch) && session.routeBatch[0]?.ws_addr === `ws://127.0.0.1:${wsPort}`, '/route/batch returned gateway WS address');
  const headers = { 'Content-Type': 'application/json', 'X-WK-Demo-Token': session.sessionToken };

  // 1. Single traced message captures real kernel diagnostic stages + highlights committed Slot
  const normal = await fetch(`${demoBase}/api/trace/send`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, content: 'hello xray', mode: 'normal' }),
  }).then((r) => r.json());
  check(/^[a-f0-9]{32}$/.test(normal.traceId), `Generated valid 32-hex X-WK-Trace-ID (${normal.traceId})`);
  check(normal.accepted === true && normal.messageSeq === 1, `Traced message committed as seq #1`);
  const stages = (normal.trace?.events || []).map((e) => e.stage);
  check(stages.includes('message.send_durable') && stages.includes('replica.leader.local_durable'), `Captured real kernel stages: ${stages.join(', ')}`);
  check(Array.isArray(normal.changedSlots) && normal.changedSlots.length >= 1, `Detected exact Raft Slot commit_index progression: ${JSON.stringify(normal.changedSlots)}`);

  // 2. Reverse lookup by client_msg_no returns matching events without trace_id
  const lookup = await fetch(`${demoBase}/api/trace/lookup`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, clientMsgNo: normal.clientMsgNo }),
  }).then((r) => r.json());
  check(lookup.result?.status === 'ok' && (lookup.result?.events || []).length >= 3, `Lookup by client_msg_no matched ${lookup.result?.events?.length} events`);

  // 3. Burst of 5 concurrent messages captures traces for all 5
  const burst = await fetch(`${demoBase}/api/trace/burst`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, count: 5 }),
  }).then((r) => r.json());
  check(burst.count === 5 && burst.items.every((i) => i.accepted && (i.trace?.events || []).length > 0), '5 concurrent burst messages all captured real diagnostics events');

  // 4. Denylist rejection returns reason=4 (ReasonInBlacklist) and 0 storage diagnostics events, then restores cleanly
  const blocked = await fetch(`${demoBase}/api/trace/send`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, content: 'should fail', mode: 'denylist' }),
  }).then((r) => r.json());
  check(blocked.accepted === false && blocked.reason === 4 && (blocked.trace?.events || []).length === 0, 'Denylist rejected pre-storage with reason=4 and 0 storage trace events');

  const recovered = await fetch(`${demoBase}/api/trace/send`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, content: 'after denylist cleanup', mode: 'normal' }),
  }).then((r) => r.json());
  check(recovered.accepted === true && recovered.messageSeq === 7, `Denylist restored cleanly and next message committed as seq #${recovered.messageSeq}`);

  // 5. Telemetry refreshes /top/v1/snapshot after warmup
  await new Promise((r) => setTimeout(r, 1500));
  const tel = await fetch(`${demoBase}/api/telemetry`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId }),
  }).then((r) => r.json());
  check(tel.top?.available === true && tel.top?.node?.hash_slot_count === 256, `Live /top/v1/snapshot reports 256 hash slots and verdict=${tel.top?.verdict?.level}`);

  // 6. Session isolation prevents probing foreign client_msg_no
  const forbidden = await fetch(`${demoBase}/api/trace/lookup`, {
    method: 'POST',
    headers,
    body: JSON.stringify({ sessionId: session.sessionId, clientMsgNo: 'foreign-client-msg' }),
  });
  check(forbidden.status === 403, 'Foreign client_msg_no lookup rejected with HTTP 403');

  console.log(`\nTrace X-Ray Demo integration test PASSED (${passed} checks).`);
} finally {
  demoProc.kill('SIGTERM');
  wkProc.kill('SIGTERM');
  await new Promise((r) => setTimeout(r, 300));
  rmSync(runDir, { recursive: true, force: true });
}
