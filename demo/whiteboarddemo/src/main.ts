import '../../shared/home.css';
import { demoHomeURL } from '../../shared/home';
import './style.css';
import { decodePayloadJSON, headerFlag, WhiteboardWSClient, type RecvFrame } from './wsClient';

type Role = 'alice' | 'bob';
type ToolMode = 'pen' | 'rect' | 'arrow';

interface Point {
  x: number;
  y: number;
}

interface StrokeOp {
  kind: 'stroke' | 'rect' | 'arrow' | 'undo' | 'clear';
  opId: string;
  actor: Role;
  color: string;
  width: number;
  points?: Point[];
  targetOpId?: string;
}

interface StoredOp {
  seq: number;
  op: StrokeOp;
}

interface RemoteCursor {
  actor: Role;
  label: string;
  color: string;
  x: number;
  y: number;
  previewPoints?: Point[];
  previewKind?: ToolMode;
  previewWidth?: number;
  sparkle?: boolean;
  expiresAt: number;
}

interface SessionData {
  sessionId: string;
  sessionToken: string;
  wsUrl: string;
  channelId: string;
  channelType: number;
  alice: { uid: string; label: string; color: string; deviceId: string; deviceFlag: number; token: string };
  bob: { uid: string; label: string; color: string; deviceId: string; deviceFlag: number; token: string };
}

interface LogEntry {
  time: string;
  kind: 'transient' | 'durable' | 'sync';
  text: string;
}

const LOGICAL_W = 600;
const LOGICAL_H = 340;
const PALETTE = ['#14533c', '#1d4ed8', '#e11d48', '#d97706', '#1a1f1c'];

const state = {
  session: null as SessionData | null,
  busy: false,
  guideTip: '直接在任意画布拖动鼠标即可实时协同绘制，或点击下方一键演练观察「瞬态光标 (no_persist=1) + 持久笔画 (message_seq)」双层协同！',
  aliceWs: null as WhiteboardWSClient | null,
  bobWs: null as WhiteboardWSClient | null,
  aliceStatus: 'disconnected' as 'connecting' | 'connected' | 'disconnected',
  bobStatus: 'disconnected' as 'connecting' | 'connected' | 'disconnected',
  bobOfflineSimulated: false,
  tool: { alice: 'pen' as ToolMode, bob: 'pen' as ToolMode },
  color: { alice: '#14533c', bob: '#1d4ed8' },
  width: { alice: 3, bob: 3 },
  boards: {
    alice: new Map<number, StrokeOp>(),
    bob: new Map<number, StrokeOp>(),
  },
  maxSeq: { alice: 0, bob: 0 },
  remoteCursor: {
    alice: null as RemoteCursor | null,
    bob: null as RemoteCursor | null,
  },
  activeLocalStroke: {
    alice: null as { kind: ToolMode; color: string; width: number; points: Point[] } | null,
    bob: null as { kind: ToolMode; color: string; width: number; points: Point[] } | null,
  },
  sparkles: {
    alice: [] as { x: number; y: number; color: string; bornAt: number }[],
    bob: [] as { x: number; y: number; color: string; bornAt: number }[],
  },
  transientCount: 0,
  durableCount: 0,
  logs: [] as LogEntry[],
};

const dom: Record<string, HTMLElement | null> = {};
const canvases: Record<Role, HTMLCanvasElement | null> = { alice: null, bob: null };
const lastTransientSentAt: Record<Role, number> = { alice: 0, bob: 0 };

function nowTime(): string {
  return new Date().toTimeString().slice(0, 8);
}

function addLog(kind: LogEntry['kind'], text: string): void {
  state.logs.unshift({ time: nowTime(), kind, text });
  if (state.logs.length > 60) state.logs.length = 60;
  renderLogs();
}

function sleep(ms: number): Promise<void> {
  return new Promise((r) => window.setTimeout(r, ms));
}

function activeShapes(opsMap: Map<number, StrokeOp>): StrokeOp[] {
  const ordered: StoredOp[] = [...opsMap.entries()]
    .sort((a, b) => a[0] - b[0])
    .map(([seq, op]) => ({ seq, op }));
  let visible: StrokeOp[] = [];
  for (const { op } of ordered) {
    if (op.kind === 'clear') {
      visible = [];
    } else if (op.kind === 'undo') {
      if (op.targetOpId) {
        visible = visible.filter((item) => item.opId !== op.targetOpId);
      } else if (visible.length > 0) {
        visible.pop();
      }
    } else {
      visible.push(op);
    }
  }
  return visible;
}

function drawShape(ctx: CanvasRenderingContext2D, shape: { kind: string; color: string; width: number; points?: Point[] }, dashed = false): void {
  const pts = shape.points || [];
  if (pts.length === 0) return;
  ctx.save();
  ctx.strokeStyle = shape.color;
  ctx.fillStyle = shape.color;
  ctx.lineWidth = shape.width;
  ctx.lineCap = 'round';
  ctx.lineJoin = 'round';
  if (dashed) ctx.setLineDash([6, 4]);

  if (shape.kind === 'rect' && pts.length >= 2) {
    const start = pts[0];
    const end = pts[pts.length - 1];
    ctx.strokeRect(start.x, start.y, end.x - start.x, end.y - start.y);
  } else if (shape.kind === 'arrow' && pts.length >= 2) {
    const start = pts[0];
    const end = pts[pts.length - 1];
    ctx.beginPath();
    ctx.moveTo(start.x, start.y);
    ctx.lineTo(end.x, end.y);
    ctx.stroke();
    const angle = Math.atan2(end.y - start.y, end.x - start.x);
    const head = Math.max(10, shape.width * 3.6);
    ctx.beginPath();
    ctx.moveTo(end.x, end.y);
    ctx.lineTo(end.x - head * Math.cos(angle - Math.PI / 6), end.y - head * Math.sin(angle - Math.PI / 6));
    ctx.lineTo(end.x - head * Math.cos(angle + Math.PI / 6), end.y - head * Math.sin(angle + Math.PI / 6));
    ctx.closePath();
    ctx.fill();
  } else {
    ctx.beginPath();
    ctx.moveTo(pts[0].x, pts[0].y);
    if (pts.length === 1) {
      ctx.lineTo(pts[0].x + 0.5, pts[0].y + 0.5);
    } else {
      for (let i = 1; i < pts.length; i++) {
        ctx.lineTo(pts[i].x, pts[i].y);
      }
    }
    ctx.stroke();
  }
  ctx.restore();
}

function renderCanvas(role: Role): void {
  const canvas = canvases[role];
  if (!canvas) return;
  const ctx = canvas.getContext('2d');
  if (!ctx) return;

  ctx.clearRect(0, 0, LOGICAL_W, LOGICAL_H);

  // 1. Committed durable operations in exact message_seq order
  const shapes = activeShapes(state.boards[role]);
  for (const shape of shapes) {
    drawShape(ctx, shape, false);
  }

  // 2. Local active stroke currently being drawn
  const local = state.activeLocalStroke[role];
  if (local) {
    drawShape(ctx, { kind: local.kind === 'pen' ? 'stroke' : local.kind, color: local.color, width: local.width, points: local.points }, false);
  }

  // 3. Remote live preview & cursor (arrived via no_persist=1)
  const now = Date.now();
  const remote = state.remoteCursor[role];
  if (remote && remote.expiresAt > now) {
    if (remote.previewPoints && remote.previewPoints.length > 0) {
      drawShape(
        ctx,
        {
          kind: remote.previewKind === 'pen' ? 'stroke' : (remote.previewKind || 'stroke'),
          color: remote.color,
          width: remote.previewWidth || 3,
          points: remote.previewPoints,
        },
        true,
      );
    }
    ctx.save();
    ctx.beginPath();
    ctx.arc(remote.x, remote.y, 5, 0, Math.PI * 2);
    ctx.fillStyle = remote.color;
    ctx.fill();
    ctx.lineWidth = 2;
    ctx.strokeStyle = '#ffffff';
    ctx.stroke();

    const tag = remote.label;
    ctx.font = '600 11px -apple-system, BlinkMacSystemFont, "PingFang SC", sans-serif';
    const textW = ctx.measureText(tag).width;
    const bx = Math.min(LOGICAL_W - textW - 18, Math.max(6, remote.x + 10));
    const by = Math.max(18, remote.y - 10);
    ctx.fillStyle = remote.color;
    ctx.beginPath();
    ctx.roundRect(bx, by - 13, textW + 12, 18, 6);
    ctx.fill();
    ctx.fillStyle = '#ffffff';
    ctx.fillText(tag, bx + 6, by);
    ctx.restore();
  }

  // 4. Transient sparkle pulses (no_persist=1)
  const kept: { x: number; y: number; color: string; bornAt: number }[] = [];
  for (const sp of state.sparkles[role]) {
    const age = now - sp.bornAt;
    if (age > 900) continue;
    kept.push(sp);
    const ratio = age / 900;
    const radius = 8 + ratio * 36;
    ctx.save();
    ctx.globalAlpha = Math.max(0, 1 - ratio);
    ctx.strokeStyle = sp.color;
    ctx.lineWidth = 2.5;
    ctx.beginPath();
    ctx.arc(sp.x, sp.y, radius, 0, Math.PI * 2);
    ctx.stroke();
    ctx.beginPath();
    ctx.arc(sp.x, sp.y, radius * 0.45, 0, Math.PI * 2);
    ctx.fillStyle = sp.color;
    ctx.fill();
    ctx.restore();
  }
  state.sparkles[role] = kept;
}

function animationLoop(): void {
  const now = Date.now();
  let needAlice = state.sparkles.alice.length > 0;
  let needBob = state.sparkles.bob.length > 0;
  if (state.remoteCursor.alice && state.remoteCursor.alice.expiresAt <= now) {
    state.remoteCursor.alice = null;
    needAlice = true;
  }
  if (state.remoteCursor.bob && state.remoteCursor.bob.expiresAt <= now) {
    state.remoteCursor.bob = null;
    needBob = true;
  }
  if (needAlice) renderCanvas('alice');
  if (needBob) renderCanvas('bob');
  window.requestAnimationFrame(animationLoop);
}

function updateStatsUI(): void {
  if (dom.guideTip) dom.guideTip.textContent = state.guideTip;
  if (dom.metricTransient) dom.metricTransient.textContent = String(state.transientCount);
  const maxSeq = Math.max(state.maxSeq.alice, state.maxSeq.bob);
  if (dom.metricDurable) dom.metricDurable.textContent = `#${maxSeq}`;
  const aliceShapes = activeShapes(state.boards.alice).length;
  const bobShapes = activeShapes(state.boards.bob).length;
  if (dom.metricShapes) dom.metricShapes.textContent = `${aliceShapes} / ${bobShapes}`;

  if (dom.aliceStatus) {
    dom.aliceStatus.className = `chip ${state.aliceStatus === 'connected' ? 'ok' : 'warn'}`;
    dom.aliceStatus.textContent = state.aliceStatus === 'connected' ? 'WS 在线 ●' : state.aliceStatus === 'connecting' ? '连接中…' : '已断开';
  }
  if (dom.bobStatus) {
    dom.bobStatus.className = `chip ${state.bobStatus === 'connected' ? 'ok' : 'warn'}`;
    dom.bobStatus.textContent = state.bobStatus === 'connected' ? 'WS 在线 ●' : state.bobOfflineSimulated ? '模拟断网中' : '已断开';
  }
  if (dom.topStatus) {
    const both = state.aliceStatus === 'connected' && state.bobStatus === 'connected';
    dom.topStatus.className = `chip ${both ? 'ok' : 'warn'}`;
    dom.topStatus.textContent = both ? '双端 WS 实时同步中 ●' : state.bobOfflineSimulated ? 'Bob 离线 · Alice 笔画持久排队中' : '正在建联…';
  }
  if (dom.aliceSeqFoot) dom.aliceSeqFoot.textContent = `已同步 seq #${state.maxSeq.alice} · 画布 ${aliceShapes} 个元素`;
  if (dom.bobSeqFoot) {
    const lag = Math.max(0, state.maxSeq.alice - state.maxSeq.bob);
    dom.bobSeqFoot.textContent = lag > 0
      ? `已同步 seq #${state.maxSeq.bob}（落后 ${lag} 条，重连自动补齐）`
      : `已同步 seq #${state.maxSeq.bob} · 画布 ${bobShapes} 个元素`;
  }
  if (dom.bobToggleBtn) {
    dom.bobToggleBtn.textContent = state.bobOfflineSimulated ? '重连并补帧' : '模拟断网';
    dom.bobToggleBtn.className = `btn sm ${state.bobOfflineSimulated ? 'primary' : 'warn'}`;
  }
  if (dom.bobOverlay) {
    dom.bobOverlay.classList.toggle('hidden', !state.bobOfflineSimulated);
  }
  for (const btn of document.querySelectorAll<HTMLButtonElement>('[data-guide]')) {
    btn.disabled = state.busy || !state.session;
  }
}

function renderLogs(): void {
  if (dom.logCount) dom.logCount.textContent = `${state.logs.length} 条记录`;
  if (!dom.logList) return;
  dom.logList.innerHTML = state.logs
    .map((entry) => {
      const badge = entry.kind === 'transient' ? 'no_persist=1' : entry.kind === 'durable' ? 'durable seq' : 'messagesync';
      return `<div class="log-row"><div><span class="log-tag ${entry.kind}">${badge}</span>${escapeHtml(entry.text)}</div><span style="color:var(--muted);flex-shrink:0">${entry.time}</span></div>`;
    })
    .join('');
}

function escapeHtml(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}

function applyDurableOp(role: Role, seq: number, op: StrokeOp): void {
  if (seq <= 0) return;
  state.boards[role].set(seq, op);
  if (seq > state.maxSeq[role]) state.maxSeq[role] = seq;
  state.durableCount = Math.max(state.durableCount, seq);
  renderCanvas(role);
  updateStatsUI();
}

function handleIncomingFrame(receiver: Role, frame: RecvFrame): void {
  const payload = decodePayloadJSON(frame.payload);
  const isTransient = headerFlag(frame.header, 'noPersist', 'no_persist') || payload.transient === true;
  const senderRole: Role = payload.actor === 'bob' ? 'bob' : 'alice';

  if (isTransient) {
    if (senderRole === receiver) return;
    state.transientCount += 1;
    const x = Number(payload.x || 0);
    const y = Number(payload.y || 0);
    const color = String(payload.color || (senderRole === 'alice' ? '#14533c' : '#1d4ed8'));
    if (payload.op === 'sparkle') {
      state.sparkles[receiver].push({ x, y, color, bornAt: Date.now() });
      addLog('transient', `${senderRole} -> ${receiver} 瞬态脉冲 (${Math.round(x)},${Math.round(y)}) · messageSeq=${frame.messageSeq || 0}（不落盘）`);
    } else if (payload.op === 'cursor') {
      state.remoteCursor[receiver] = {
        actor: senderRole,
        label: senderRole === 'alice' ? 'Alice' : 'Bob',
        color,
        x,
        y,
        previewPoints: Array.isArray(payload.points) ? (payload.points as Point[]) : undefined,
        previewKind: (payload.tool as ToolMode) || 'pen',
        previewWidth: Number(payload.width || 3),
        expiresAt: Date.now() + 1800,
      };
    }
    renderCanvas(receiver);
    updateStatsUI();
    return;
  }

  // Durable operation
  const kind = String(payload.kind || '');
  if (!['stroke', 'rect', 'arrow', 'undo', 'clear'].includes(kind)) return;
  const op: StrokeOp = {
    kind: kind as StrokeOp['kind'],
    opId: String(payload.opId || frame.clientMsgNo),
    actor: senderRole,
    color: String(payload.color || '#14533c'),
    width: Number(payload.width || 3),
    points: Array.isArray(payload.points) ? (payload.points as Point[]) : undefined,
    targetOpId: payload.targetOpId ? String(payload.targetOpId) : undefined,
  };
  if (senderRole !== receiver) {
    state.remoteCursor[receiver] = null;
  }
  applyDurableOp(receiver, Number(frame.messageSeq || 0), op);
  if (receiver === 'bob' || senderRole === receiver) {
    addLog('durable', `[${receiver} 收到] ${op.actor} ${op.kind} · seq #${frame.messageSeq}（已落盘定序）`);
  }
}

async function apiPost(path: string, body: Record<string, unknown>, includeToken = true): Promise<Record<string, unknown>> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' };
  if (includeToken && state.session) {
    headers['X-WK-Demo-Token'] = state.session.sessionToken;
  }
  const res = await fetch(path, {
    method: 'POST',
    headers,
    body: JSON.stringify(body),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(String(data.error || `HTTP ${res.status}`));
  return data;
}

function getWs(role: Role): WhiteboardWSClient | null {
  return role === 'alice' ? state.aliceWs : state.bobWs;
}

async function sendTransient(role: Role, payload: Record<string, unknown>, force = false): Promise<void> {
  const ws = getWs(role);
  if (!ws || !ws.isConnected || !state.session) return;
  const now = Date.now();
  if (!force && now - lastTransientSentAt[role] < 45) return;
  lastTransientSentAt[role] = now;
  try {
    await ws.send(state.session.channelId, state.session.channelType, { ...payload, actor: role, transient: true }, { noPersist: true });
  } catch {
    // Ignore transient drop during disconnect
  }
}

async function commitDurableOp(role: Role, op: StrokeOp): Promise<number> {
  const ws = getWs(role);
  if (!ws || !ws.isConnected || !state.session) return 0;
  const ack = await ws.send(state.session.channelId, state.session.channelType, op as unknown as Record<string, unknown>, { noPersist: false });
  if (ack.accepted && ack.messageSeq > 0) {
    applyDurableOp(role, ack.messageSeq, op);
    return ack.messageSeq;
  }
  return 0;
}

async function syncBoard(role: Role, startSeq: number): Promise<number> {
  if (!state.session) return 0;
  const res = await apiPost('/whiteboarddemo/api/session/sync', {
    sessionId: state.session.sessionId,
    loginRole: role,
    startSeq,
    limit: 200,
  });
  const ops = Array.isArray(res.ops) ? res.ops : [];
  let applied = 0;
  for (const item of ops) {
    const seq = Number(item.messageSeq || 0);
    const p = (item.payload || {}) as Record<string, unknown>;
    const kind = String(p.kind || '');
    if (!['stroke', 'rect', 'arrow', 'undo', 'clear'].includes(kind)) continue;
    applyDurableOp(role, seq, {
      kind: kind as StrokeOp['kind'],
      opId: String(p.opId || item.clientMsgNo),
      actor: p.actor === 'bob' ? 'bob' : 'alice',
      color: String(p.color || '#14533c'),
      width: Number(p.width || 3),
      points: Array.isArray(p.points) ? (p.points as Point[]) : undefined,
      targetOpId: p.targetOpId ? String(p.targetOpId) : undefined,
    });
    applied += 1;
  }
  addLog('sync', `/channel/messagesync (${role}, startSeq=${startSeq}) 返回 ${applied} 条持久操作 · 最新 seq #${state.maxSeq[role]}`);
  return applied;
}

async function toggleBobOffline(forceOffline?: boolean): Promise<void> {
  if (!state.session) return;
  const targetOffline = forceOffline !== undefined ? forceOffline : !state.bobOfflineSimulated;
  if (targetOffline) {
    state.bobOfflineSimulated = true;
    state.bobWs?.close();
    state.bobStatus = 'disconnected';
    state.remoteCursor.bob = null;
    renderCanvas('bob');
    addLog('sync', 'Bob 主动断开 WebSocket 连接（离线期间不收瞬态光标，但持久笔画将留在内核队列）');
    updateStatsUI();
  } else {
    state.bobOfflineSimulated = false;
    await connectClient('bob');
    const missing = await syncBoard('bob', state.maxSeq.bob > 0 ? state.maxSeq.bob + 1 : 0);
    state.guideTip = `Bob 已重连并通过 /channel/messagesync 增量补齐了离线期间的 ${missing} 笔持久操作（当前 seq #${state.maxSeq.bob}）！`;
    updateStatsUI();
  }
}

async function connectClient(role: Role): Promise<void> {
  if (!state.session) return;
  const cred = role === 'alice' ? state.session.alice : state.session.bob;
  const existing = getWs(role);
  existing?.close();
  const client = new WhiteboardWSClient({
    wsUrl: state.session.wsUrl,
    uid: cred.uid,
    token: cred.token,
    deviceId: cred.deviceId,
    deviceFlag: cred.deviceFlag,
    onStatus: (st) => {
      if (role === 'alice') state.aliceStatus = st;
      else state.bobStatus = st;
      updateStatsUI();
    },
    onRecv: (frame) => handleIncomingFrame(role, frame),
  });
  if (role === 'alice') state.aliceWs = client;
  else state.bobWs = client;
  await client.connect();
}

async function initSession(): Promise<void> {
  state.busy = true;
  state.aliceWs?.close();
  state.bobWs?.close();
  state.boards.alice.clear();
  state.boards.bob.clear();
  state.maxSeq.alice = 0;
  state.maxSeq.bob = 0;
  state.remoteCursor.alice = null;
  state.remoteCursor.bob = null;
  state.sparkles.alice = [];
  state.sparkles.bob = [];
  state.transientCount = 0;
  state.durableCount = 0;
  state.bobOfflineSimulated = false;
  state.logs = [];
  state.guideTip = '正在创建实时协同画板频道并连接双端 WebSocket…';
  renderCanvas('alice');
  renderCanvas('bob');
  updateStatsUI();
  renderLogs();

  try {
    const data = (await apiPost('/whiteboarddemo/api/session', {}, false)) as unknown as SessionData;
    state.session = data;
    await Promise.all([connectClient('alice'), connectClient('bob')]);
    addLog('sync', `已创建群频道 ${data.channelId}（channel_type=2），Alice 与 Bob 双端 WS 就绪`);
    state.guideTip = '双端画布已连通！直接用鼠标在任一画布绘画，或点击上方 ①–④ 一键体验双层协同。';
  } catch (err) {
    state.guideTip = `初始化失败：${err instanceof Error ? err.message : String(err)}`;
  } finally {
    state.busy = false;
    updateStatsUI();
  }
}

async function runGuideCurve(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  if (state.bobOfflineSimulated) await toggleBobOffline(false);
  state.guideTip = '演练 ①：Alice 正在画一条协同曲线——先发 no_persist=1 实时光标与虚线预览，抬笔后落盘持久 seq…';
  updateStatsUI();
  try {
    const pts: Point[] = [];
    const baseY = 120 + (state.maxSeq.alice % 3) * 55;
    for (let i = 0; i <= 14; i++) {
      const x = 60 + i * 34;
      const y = baseY + Math.sin(i * 0.65) * 38;
      pts.push({ x: Math.round(x), y: Math.round(y) });
      state.activeLocalStroke.alice = { kind: 'pen', color: '#14533c', width: 3.5, points: [...pts] };
      renderCanvas('alice');
      if (i % 2 === 0) {
        await sendTransient('alice', { op: 'cursor', x, y, color: '#14533c', tool: 'pen', width: 3.5, points: pts }, true);
      }
      await sleep(35);
    }
    state.activeLocalStroke.alice = null;
    const seq = await commitDurableOp('alice', {
      kind: 'stroke',
      opId: `op-${Date.now().toString(36)}`,
      actor: 'alice',
      color: '#14533c',
      width: 3.5,
      points: pts,
    });
    renderCanvas('alice');
    state.guideTip = `演练 ① 完成：拖动过程发出了高频瞬态预览（不落盘），落笔确认持久化为 seq #${seq} 并同步到 Bob 画布！`;
  } finally {
    state.busy = false;
    updateStatsUI();
  }
}

async function runGuideSparkles(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  if (state.bobOfflineSimulated) await toggleBobOffline(false);
  const seqBefore = state.maxSeq.alice;
  state.guideTip = '演练 ②：连续发射 5 次 no_persist=1 瞬态光标脉冲，注意看 Bob 画布出现涟漪动画，但持久 seq 完全不变！';
  updateStatsUI();
  try {
    const spots = [
      { x: 140, y: 110, color: '#e11d48' },
      { x: 260, y: 200, color: '#d97706' },
      { x: 380, y: 120, color: '#1d4ed8' },
      { x: 470, y: 230, color: '#14533c' },
      { x: 310, y: 155, color: '#e11d48' },
    ];
    for (const spot of spots) {
      state.sparkles.alice.push({ ...spot, bornAt: Date.now() });
      renderCanvas('alice');
      await sendTransient('alice', { op: 'sparkle', ...spot }, true);
      await sleep(160);
    }
    state.guideTip = `演练 ② 完成：已实时广播 5 次瞬态脉冲，持久 seq 仍停留在 #${seqBefore}（0 条写入 Pebble 存储）！`;
  } finally {
    state.busy = false;
    updateStatsUI();
  }
}

async function runGuideOfflineCatchup(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  state.guideTip = '演练 ③：先让 Bob 断网离线，Alice 在离线期间画一个标注框 + 箭头，随后 Bob 重连自动增量补帧…';
  updateStatsUI();
  try {
    if (!state.bobOfflineSimulated) {
      await toggleBobOffline(true);
    }
    await sleep(220);
    const rectOp: StrokeOp = {
      kind: 'rect',
      opId: `op-rect-${Date.now().toString(36)}`,
      actor: 'alice',
      color: '#e11d48',
      width: 3,
      points: [{ x: 110, y: 75 }, { x: 295, y: 190 }],
    };
    const arrowOp: StrokeOp = {
      kind: 'arrow',
      opId: `op-arr-${Date.now().toString(36)}`,
      actor: 'alice',
      color: '#d97706',
      width: 3.5,
      points: [{ x: 315, y: 132 }, { x: 475, y: 225 }],
    };
    await commitDurableOp('alice', rectOp);
    await sleep(180);
    await commitDurableOp('alice', arrowOp);
    await sleep(450);
    await toggleBobOffline(false);
    state.guideTip = `演练 ③ 完成：Bob 离线期间落下的 2 笔图形已通过 /channel/messagesync 按序追平，双端 seq 均为 #${state.maxSeq.bob}！`;
  } finally {
    state.busy = false;
    updateStatsUI();
  }
}

async function runGuideReloadReplay(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  if (state.maxSeq.alice === 0) {
    state.busy = false;
    await runGuideCurve();
    state.busy = true;
  }
  state.guideTip = '演练 ④：已清空前端内存画布，正在仅凭 WuKongIM /channel/messagesync 持久日志 100% 还原矢量画布…';
  state.boards.alice.clear();
  state.boards.bob.clear();
  state.maxSeq.alice = 0;
  state.maxSeq.bob = 0;
  renderCanvas('alice');
  renderCanvas('bob');
  updateStatsUI();
  try {
    await sleep(320);
    const [aCount, bCount] = await Promise.all([syncBoard('alice', 0), syncBoard('bob', 0)]);
    state.guideTip = `演练 ④ 完成：从内核重放 ${aCount} 条持久操作（Bob ${bCount} 条），画布 100% 还原，之前发出的 ${state.transientCount} 次瞬态帧完全未污染存储！`;
  } finally {
    state.busy = false;
    updateStatsUI();
  }
}

function bindCanvasPointer(role: Role, canvas: HTMLCanvasElement): void {
  let drawing = false;

  const toLogical = (ev: PointerEvent): Point => {
    const rect = canvas.getBoundingClientRect();
    return {
      x: Math.round(((ev.clientX - rect.left) / rect.width) * LOGICAL_W),
      y: Math.round(((ev.clientY - rect.top) / rect.height) * LOGICAL_H),
    };
  };

  canvas.addEventListener('pointerdown', (ev) => {
    if (role === 'bob' && state.bobOfflineSimulated) return;
    if (!getWs(role)?.isConnected) return;
    drawing = true;
    canvas.setPointerCapture(ev.pointerId);
    const pt = toLogical(ev);
    state.activeLocalStroke[role] = {
      kind: state.tool[role],
      color: state.color[role],
      width: state.width[role],
      points: [pt],
    };
    renderCanvas(role);
    void sendTransient(role, {
      op: 'cursor',
      x: pt.x,
      y: pt.y,
      color: state.color[role],
      tool: state.tool[role],
      width: state.width[role],
      points: [pt],
    });
  });

  canvas.addEventListener('pointermove', (ev) => {
    const pt = toLogical(ev);
    if (!drawing) {
      if (role === 'bob' && state.bobOfflineSimulated) return;
      void sendTransient(role, { op: 'cursor', x: pt.x, y: pt.y, color: state.color[role] });
      return;
    }
    const active = state.activeLocalStroke[role];
    if (!active) return;
    const prev = active.points[active.points.length - 1];
    if (active.kind === 'pen') {
      if (!prev || Math.hypot(pt.x - prev.x, pt.y - prev.y) >= 3) {
        active.points.push(pt);
      }
    } else {
      active.points = [active.points[0], pt];
    }
    renderCanvas(role);
    void sendTransient(role, {
      op: 'cursor',
      x: pt.x,
      y: pt.y,
      color: active.color,
      tool: active.kind,
      width: active.width,
      points: active.points.slice(-40),
    });
  });

  const finishStroke = async (): Promise<void> => {
    if (!drawing) return;
    drawing = false;
    const active = state.activeLocalStroke[role];
    state.activeLocalStroke[role] = null;
    if (!active || active.points.length === 0) return;
    const op: StrokeOp = {
      kind: active.kind === 'pen' ? 'stroke' : active.kind,
      opId: `op-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 5)}`,
      actor: role,
      color: active.color,
      width: active.width,
      points: active.points.length > 160 ? active.points.filter((_, idx) => idx % 2 === 0) : active.points,
    };
    renderCanvas(role);
    await commitDurableOp(role, op);
  };

  canvas.addEventListener('pointerup', () => void finishStroke());
  canvas.addEventListener('pointercancel', () => void finishStroke());
}

function buildToolbar(role: Role): string {
  const swatches = PALETTE.map(
    (hex) => `<button class="swatch ${state.color[role] === hex ? 'active' : ''}" data-role="${role}" data-color="${hex}" style="background:${hex}" title="画笔颜色"></button>`,
  ).join('');
  return `
    <div class="toolbar" data-toolbar="${role}">
      <div class="tool-group">${swatches}</div>
      <div class="tool-group">
        <button class="tool-btn active" data-role="${role}" data-tool="pen">画笔</button>
        <button class="tool-btn" data-role="${role}" data-tool="rect">矩形</button>
        <button class="tool-btn" data-role="${role}" data-tool="arrow">箭头</button>
      </div>
      <div class="tool-group">
        <button class="tool-btn" data-role="${role}" data-action="undo">撤回</button>
        <button class="tool-btn" data-role="${role}" data-action="clear">清屏</button>
      </div>
    </div>
  `;
}

function mount(): void {
  const app = document.getElementById('app');
  if (!app) return;

  app.innerHTML = `
    <div class="page">
      <header class="topbar">
        <div class="topbar-left">
          <a class="demo-home-link" href="${demoHomeURL()}"><span>←</span>返回首页</a>
          <div class="brand-pill">
            <span class="brand-badge">W</span>
            <span>多人实时协同画板</span>
          </div>
          <span class="chip" id="top-status">正在建联…</span>
        </div>
        <div class="topbar-right">
          <button class="btn" id="btn-reset">新建画板</button>
        </div>
      </header>

      <section class="guide-bar">
        <div class="guide-tip" id="guide-tip">${escapeHtml(state.guideTip)}</div>
        <div class="guide-actions">
          <button class="guide-btn" data-guide="curve">① 自动画协同曲线（瞬态预览 + 持久落盘）</button>
          <button class="guide-btn alt" data-guide="sparkles">② 发射 5 次光标脉冲（no_persist=1 零落盘）</button>
          <button class="guide-btn warn" data-guide="offline">③ Bob 断网期间 Alice 作画 → 重连补帧</button>
          <button class="guide-btn" data-guide="reload">④ 模拟刷新页面（从内核 100% 还原）</button>
        </div>
      </section>

      <section class="metrics-strip">
        <div class="metric-card">
          <div>
            <div class="metric-label">瞬态帧接收（no_persist=1）</div>
            <div class="metric-sub">光标移动 / 实时预览 / 脉冲 · 0 条落盘</div>
          </div>
          <div class="metric-val warn" id="metric-transient">0</div>
        </div>
        <div class="metric-card">
          <div>
            <div class="metric-label">持久笔画定序（message_seq）</div>
            <div class="metric-sub">落笔 / 图形 / 撤回 / 清屏 · 严格递增</div>
          </div>
          <div class="metric-val accent" id="metric-durable">#0</div>
        </div>
        <div class="metric-card">
          <div>
            <div class="metric-label">双端画布元素（Alice / Bob）</div>
            <div class="metric-sub">由持久日志确定性重放生成</div>
          </div>
          <div class="metric-val blue" id="metric-shapes">0 / 0</div>
        </div>
      </section>

      <main class="boards-grid">
        <section class="board-card alice">
          <div class="board-head">
            <div class="board-title">
              <span class="avatar-dot" style="background:#14533c"></span>
              <span>设计师 Alice（主画布）</span>
            </div>
            <span class="chip" id="alice-status">连接中…</span>
          </div>
          ${buildToolbar('alice')}
          <div class="canvas-wrap">
            <canvas id="canvas-alice" width="${LOGICAL_W}" height="${LOGICAL_H}"></canvas>
          </div>
          <div class="board-foot">
            <span id="alice-seq-foot">已同步 seq #0 · 画布 0 个元素</span>
            <span>拖动鼠标即可实时同步给右侧 Bob</span>
          </div>
        </section>

        <section class="board-card bob">
          <div class="board-head">
            <div class="board-title">
              <span class="avatar-dot" style="background:#1d4ed8"></span>
              <span>同事 Bob（协同画布）</span>
            </div>
            <div style="display:flex;align-items:center;gap:8px">
              <span class="chip" id="bob-status">连接中…</span>
              <button class="btn sm warn" id="btn-bob-toggle">模拟断网</button>
            </div>
          </div>
          ${buildToolbar('bob')}
          <div class="canvas-wrap">
            <canvas id="canvas-bob" width="${LOGICAL_W}" height="${LOGICAL_H}"></canvas>
            <div class="canvas-overlay hidden" id="bob-overlay">
              <div class="overlay-title">📵 Bob 当前处于断网离线状态</div>
              <div class="overlay-desc">现在可以在左侧 Alice 画布继续作画，新笔画会可靠留在 WuKongIM 频道日志中；点击下方按钮立即重连并按序补帧。</div>
              <button class="btn primary sm" id="btn-bob-reconnect-overlay">立即重连并补帧</button>
            </div>
          </div>
          <div class="board-foot">
            <span id="bob-seq-foot">已同步 seq #0 · 画布 0 个元素</span>
            <span>反向绘画同样实时同步给 Alice</span>
          </div>
        </section>
      </main>

      <details class="dev-drawer">
        <summary>
          <span>🛠️ 开发者视角 · 双层通道（no_persist=1 瞬态帧 / 持久 message_seq / /channel/messagesync）实录（点击展开）</span>
          <span class="chip" id="log-count">0 条记录</span>
        </summary>
        <div class="log-list" id="log-list"></div>
      </details>
    </div>
  `;

  dom.topStatus = document.getElementById('top-status');
  dom.guideTip = document.getElementById('guide-tip');
  dom.metricTransient = document.getElementById('metric-transient');
  dom.metricDurable = document.getElementById('metric-durable');
  dom.metricShapes = document.getElementById('metric-shapes');
  dom.aliceStatus = document.getElementById('alice-status');
  dom.bobStatus = document.getElementById('bob-status');
  dom.aliceSeqFoot = document.getElementById('alice-seq-foot');
  dom.bobSeqFoot = document.getElementById('bob-seq-foot');
  dom.bobToggleBtn = document.getElementById('btn-bob-toggle');
  dom.bobOverlay = document.getElementById('bob-overlay');
  dom.logCount = document.getElementById('log-count');
  dom.logList = document.getElementById('log-list');

  canvases.alice = document.getElementById('canvas-alice') as HTMLCanvasElement | null;
  canvases.bob = document.getElementById('canvas-bob') as HTMLCanvasElement | null;
  if (canvases.alice) bindCanvasPointer('alice', canvases.alice);
  if (canvases.bob) bindCanvasPointer('bob', canvases.bob);

  document.getElementById('btn-reset')?.addEventListener('click', () => void initSession());
  dom.bobToggleBtn?.addEventListener('click', () => void toggleBobOffline());
  document.getElementById('btn-bob-reconnect-overlay')?.addEventListener('click', () => void toggleBobOffline(false));

  document.querySelector('[data-guide="curve"]')?.addEventListener('click', () => void runGuideCurve());
  document.querySelector('[data-guide="sparkles"]')?.addEventListener('click', () => void runGuideSparkles());
  document.querySelector('[data-guide="offline"]')?.addEventListener('click', () => void runGuideOfflineCatchup());
  document.querySelector('[data-guide="reload"]')?.addEventListener('click', () => void runGuideReloadReplay());

  app.addEventListener('click', (ev) => {
    const target = ev.target as HTMLElement | null;
    if (!target) return;
    const roleAttr = target.getAttribute('data-role') as Role | null;
    if (!roleAttr) return;

    const hex = target.getAttribute('data-color');
    if (hex) {
      state.color[roleAttr] = hex;
      document.querySelectorAll(`.swatch[data-role="${roleAttr}"]`).forEach((el) => {
        el.classList.toggle('active', el.getAttribute('data-color') === hex);
      });
      return;
    }

    const tool = target.getAttribute('data-tool') as ToolMode | null;
    if (tool) {
      state.tool[roleAttr] = tool;
      document.querySelectorAll(`.tool-btn[data-role="${roleAttr}"][data-tool]`).forEach((el) => {
        el.classList.toggle('active', el.getAttribute('data-tool') === tool);
      });
      return;
    }

    const action = target.getAttribute('data-action');
    if (action === 'undo') {
      const shapes = activeShapes(state.boards[roleAttr]);
      const last = shapes[shapes.length - 1];
      if (!last) return;
      void commitDurableOp(roleAttr, {
        kind: 'undo',
        opId: `undo-${Date.now().toString(36)}`,
        actor: roleAttr,
        color: state.color[roleAttr],
        width: 1,
        targetOpId: last.opId,
      });
    } else if (action === 'clear') {
      void commitDurableOp(roleAttr, {
        kind: 'clear',
        opId: `clear-${Date.now().toString(36)}`,
        actor: roleAttr,
        color: state.color[roleAttr],
        width: 1,
      });
    }
  });

  window.requestAnimationFrame(animationLoop);
  void initSession();
}

mount();
