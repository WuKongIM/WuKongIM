import '../../shared/home.css';
import { demoHomeURL } from '../../shared/home';
import {
  bindLanguageSwitcher,
  demoLangHeaders,
  getDemoLocale,
  initDemoLocale,
  LANGUAGE_SWITCHER_ARIA,
  onDemoLocaleChange,
  renderLanguageSwitcherHTML,
} from '../../shared/i18n';
import { t, type WhiteboardMessageKey } from './i18n';
import './style.css';
import {
  decodePayloadJSON,
  headerFlag,
  LocalizedWsError,
  WhiteboardWSClient,
  type RecvFrame,
} from './wsClient';

initDemoLocale();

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

type GuideTipState =
  | { key: Exclude<WhiteboardMessageKey, 'guideTipInitFailed'>; params?: Record<string, string | number> }
  | {
      key: 'guideTipInitFailed';
      error: string;
      errorKey?: WhiteboardMessageKey;
      errorParams?: Record<string, string | number>;
    };

interface LogEntry {
  time: string;
  kind: 'transient' | 'durable' | 'sync';
  key: WhiteboardMessageKey;
  params?: Record<string, string | number>;
  opKind?: StrokeOp['kind'];
}

const LOGICAL_W = 600;
const LOGICAL_H = 340;
const PALETTE = ['#14533c', '#1d4ed8', '#e11d48', '#d97706', '#1a1f1c'];

const OP_KIND_KEYS: Record<StrokeOp['kind'], WhiteboardMessageKey> = {
  stroke: 'opKindStroke',
  rect: 'opKindRect',
  arrow: 'opKindArrow',
  undo: 'opKindUndo',
  clear: 'opKindClear',
};

const state = {
  session: null as SessionData | null,
  busy: false,
  guideTip: { key: 'guideTipInitial' } as GuideTipState,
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

function roleLabel(role: Role): string {
  return role === 'alice' ? 'Alice' : 'Bob';
}

function setGuideTip(next: GuideTipState): void {
  state.guideTip = next;
}

function formatGuideTip(tip: GuideTipState): string {
  if (tip.key === 'guideTipInitFailed') {
    const errText = tip.errorKey ? t(tip.errorKey, tip.errorParams) : tip.error;
    return t('guideTipInitFailed', { error: errText });
  }
  return t(tip.key, tip.params);
}

function addLog(
  kind: LogEntry['kind'],
  key: WhiteboardMessageKey,
  params?: Record<string, string | number>,
  opKind?: StrokeOp['kind'],
): void {
  state.logs.unshift({ time: nowTime(), kind, key, params, opKind });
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
    ctx.font = '600 11px -apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", sans-serif';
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
  if (dom.guideTip) dom.guideTip.textContent = formatGuideTip(state.guideTip);
  if (dom.metricTransient) dom.metricTransient.textContent = String(state.transientCount);
  const maxSeq = Math.max(state.maxSeq.alice, state.maxSeq.bob);
  if (dom.metricDurable) dom.metricDurable.textContent = `#${maxSeq}`;
  const aliceShapes = activeShapes(state.boards.alice).length;
  const bobShapes = activeShapes(state.boards.bob).length;
  if (dom.metricShapes) dom.metricShapes.textContent = `${aliceShapes} / ${bobShapes}`;

  if (dom.aliceStatus) {
    dom.aliceStatus.className = `chip ${state.aliceStatus === 'connected' ? 'ok' : 'warn'}`;
    dom.aliceStatus.textContent =
      state.aliceStatus === 'connected'
        ? t('wsStatusConnected')
        : state.aliceStatus === 'connecting'
          ? t('wsStatusConnecting')
          : t('wsStatusDisconnected');
  }
  if (dom.bobStatus) {
    dom.bobStatus.className = `chip ${state.bobStatus === 'connected' ? 'ok' : 'warn'}`;
    dom.bobStatus.textContent =
      state.bobStatus === 'connected'
        ? t('wsStatusConnected')
        : state.bobOfflineSimulated
          ? t('wsStatusOfflineSimulated')
          : state.bobStatus === 'connecting'
            ? t('wsStatusConnecting')
            : t('wsStatusDisconnected');
  }
  if (dom.topStatus) {
    const both = state.aliceStatus === 'connected' && state.bobStatus === 'connected';
    dom.topStatus.className = `chip ${both ? 'ok' : 'warn'}`;
    dom.topStatus.textContent = both
      ? t('topStatusBothConnected')
      : state.bobOfflineSimulated
        ? t('topStatusBobOffline')
        : t('topStatusConnecting');
  }
  if (dom.aliceSeqFoot) {
    dom.aliceSeqFoot.textContent = t('seqFootSynced', { seq: state.maxSeq.alice, count: aliceShapes });
  }
  if (dom.bobSeqFoot) {
    const lag = Math.max(0, state.maxSeq.alice - state.maxSeq.bob);
    dom.bobSeqFoot.textContent =
      lag > 0
        ? t('seqFootLag', { seq: state.maxSeq.bob, lag })
        : t('seqFootSynced', { seq: state.maxSeq.bob, count: bobShapes });
  }
  if (dom.bobToggleBtn) {
    dom.bobToggleBtn.textContent = state.bobOfflineSimulated ? t('btnReconnectCatchup') : t('btnSimulateOffline');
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
  if (dom.logCount) dom.logCount.textContent = t('logCount', { count: state.logs.length });
  if (!dom.logList) return;
  dom.logList.innerHTML = state.logs
    .map((entry) => {
      const badge = entry.kind === 'transient' ? 'no_persist=1' : entry.kind === 'durable' ? 'durable seq' : 'messagesync';
      const params = entry.opKind
        ? { ...(entry.params || {}), opKind: t(OP_KIND_KEYS[entry.opKind]) }
        : entry.params;
      const text = t(entry.key, params);
      return `<div class="log-row"><div class="log-msg"><span class="log-tag ${entry.kind}">${badge}</span>${escapeHtml(text)}</div><span class="log-time">${entry.time}</span></div>`;
    })
    .join('');
}

function applyLocale(): void {
  document.title = t('pageTitle');
  const current = getDemoLocale();
  for (const el of document.querySelectorAll<HTMLElement>('[data-i18n]')) {
    const key = el.dataset.i18n as WhiteboardMessageKey | undefined;
    if (key) el.textContent = t(key);
  }
  const swatchLabel = t('colorSwatchTitle');
  for (const el of document.querySelectorAll<HTMLButtonElement>('.swatch[data-color]')) {
    const hex = el.dataset.color || '';
    el.title = swatchLabel;
    el.setAttribute('aria-label', hex ? `${swatchLabel} ${hex}` : swatchLabel);
  }
  for (const select of document.querySelectorAll<HTMLSelectElement>('select[data-demo-lang-select]')) {
    select.value = current;
    select.setAttribute('aria-label', LANGUAGE_SWITCHER_ARIA[current]);
  }
  updateStatsUI();
  renderLogs();
  renderCanvas('alice');
  renderCanvas('bob');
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
      addLog('transient', 'logTransientPulse', {
        from: roleLabel(senderRole),
        to: roleLabel(receiver),
        x: Math.round(x),
        y: Math.round(y),
        seq: frame.messageSeq || 0,
      });
    } else if (payload.op === 'cursor') {
      state.remoteCursor[receiver] = {
        actor: senderRole,
        label: roleLabel(senderRole),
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
    addLog(
      'durable',
      'logDurableRecv',
      {
        receiver: roleLabel(receiver),
        actor: roleLabel(op.actor),
        seq: frame.messageSeq,
      },
      op.kind,
    );
  }
}

async function apiPost(path: string, body: Record<string, unknown>, includeToken = true): Promise<Record<string, unknown>> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    ...demoLangHeaders(),
  };
  if (includeToken && state.session) {
    headers['X-WK-Demo-Token'] = state.session.sessionToken;
  }
  const res = await fetch(path, {
    method: 'POST',
    headers,
    body: JSON.stringify({ ...body, lang: getDemoLocale() }),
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
  addLog('sync', 'logSyncResult', {
    role: roleLabel(role),
    startSeq,
    count: applied,
    maxSeq: state.maxSeq[role],
  });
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
    addLog('sync', 'logBobDisconnected');
    updateStatsUI();
  } else {
    state.bobOfflineSimulated = false;
    await connectClient('bob');
    const missing = await syncBoard('bob', state.maxSeq.bob > 0 ? state.maxSeq.bob + 1 : 0);
    setGuideTip({ key: 'guideTipBobReconnected', params: { count: missing, seq: state.maxSeq.bob } });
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
  setGuideTip({ key: 'guideTipInitializing' });
  renderCanvas('alice');
  renderCanvas('bob');
  updateStatsUI();
  renderLogs();

  try {
    const data = (await apiPost('/whiteboarddemo/api/session', {}, false)) as unknown as SessionData;
    state.session = data;
    await Promise.all([connectClient('alice'), connectClient('bob')]);
    addLog('sync', 'logChannelCreated', { channelId: data.channelId });
    setGuideTip({ key: 'guideTipReady' });
  } catch (err) {
    if (err instanceof LocalizedWsError) {
      setGuideTip({
        key: 'guideTipInitFailed',
        error: err.message,
        errorKey: err.key,
        errorParams: err.params,
      });
    } else {
      setGuideTip({
        key: 'guideTipInitFailed',
        error: err instanceof Error ? err.message : String(err),
      });
    }
  } finally {
    state.busy = false;
    updateStatsUI();
  }
}

async function runGuideCurve(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  if (state.bobOfflineSimulated) await toggleBobOffline(false);
  setGuideTip({ key: 'guideTipCurveRunning' });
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
    setGuideTip({ key: 'guideTipCurveDone', params: { seq } });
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
  setGuideTip({ key: 'guideTipSparklesRunning' });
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
    setGuideTip({ key: 'guideTipSparklesDone', params: { seq: seqBefore } });
  } finally {
    state.busy = false;
    updateStatsUI();
  }
}

async function runGuideOfflineCatchup(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  setGuideTip({ key: 'guideTipOfflineRunning' });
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
    setGuideTip({ key: 'guideTipOfflineDone', params: { seq: state.maxSeq.bob } });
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
  setGuideTip({ key: 'guideTipReloadRunning' });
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
    setGuideTip({
      key: 'guideTipReloadDone',
      params: {
        aliceCount: aCount,
        bobCount: bCount,
        transientCount: state.transientCount,
      },
    });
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
    (hex) =>
      `<button class="swatch ${state.color[role] === hex ? 'active' : ''}" data-role="${role}" data-color="${hex}" style="background:${hex}" title="${escapeHtml(t('colorSwatchTitle'))}" aria-label="${escapeHtml(`${t('colorSwatchTitle')} ${hex}`)}"></button>`,
  ).join('');
  return `
    <div class="toolbar" data-toolbar="${role}">
      <div class="tool-group">${swatches}</div>
      <div class="tool-group">
        <button class="tool-btn active" data-role="${role}" data-tool="pen" data-i18n="toolPen"></button>
        <button class="tool-btn" data-role="${role}" data-tool="rect" data-i18n="toolRect"></button>
        <button class="tool-btn" data-role="${role}" data-tool="arrow" data-i18n="toolArrow"></button>
      </div>
      <div class="tool-group">
        <button class="tool-btn" data-role="${role}" data-action="undo" data-i18n="actionUndo"></button>
        <button class="tool-btn" data-role="${role}" data-action="clear" data-i18n="actionClear"></button>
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
          <a class="demo-home-link" data-demo-home href="${demoHomeURL()}"><span aria-hidden="true">←</span><span data-i18n="backHome"></span></a>
          ${renderLanguageSwitcherHTML('demo-lang-select')}
          <div class="brand-pill">
            <span class="brand-badge">W</span>
            <span data-i18n="brandTitle"></span>
          </div>
          <span class="chip" id="top-status"></span>
        </div>
        <div class="topbar-right">
          <button class="btn" id="btn-reset" data-i18n="btnNewBoard"></button>
        </div>
      </header>

      <section class="guide-bar">
        <div class="guide-tip" id="guide-tip"></div>
        <div class="guide-actions">
          <button class="guide-btn" data-guide="curve" data-i18n="guideBtnCurve"></button>
          <button class="guide-btn alt" data-guide="sparkles" data-i18n="guideBtnSparkles"></button>
          <button class="guide-btn warn" data-guide="offline" data-i18n="guideBtnOffline"></button>
          <button class="guide-btn" data-guide="reload" data-i18n="guideBtnReload"></button>
        </div>
      </section>

      <section class="metrics-strip">
        <div class="metric-card">
          <div class="metric-meta">
            <div class="metric-label" data-i18n="metricTransientLabel"></div>
            <div class="metric-sub" data-i18n="metricTransientSub"></div>
          </div>
          <div class="metric-val warn" id="metric-transient">0</div>
        </div>
        <div class="metric-card">
          <div class="metric-meta">
            <div class="metric-label" data-i18n="metricDurableLabel"></div>
            <div class="metric-sub" data-i18n="metricDurableSub"></div>
          </div>
          <div class="metric-val accent" id="metric-durable">#0</div>
        </div>
        <div class="metric-card">
          <div class="metric-meta">
            <div class="metric-label" data-i18n="metricShapesLabel"></div>
            <div class="metric-sub" data-i18n="metricShapesSub"></div>
          </div>
          <div class="metric-val blue" id="metric-shapes">0 / 0</div>
        </div>
      </section>

      <main class="boards-grid">
        <section class="board-card alice">
          <div class="board-head">
            <div class="board-title">
              <span class="avatar-dot" style="background:#14533c"></span>
              <span data-i18n="aliceBoardTitle"></span>
            </div>
            <span class="chip" id="alice-status"></span>
          </div>
          ${buildToolbar('alice')}
          <div class="canvas-wrap">
            <canvas id="canvas-alice" width="${LOGICAL_W}" height="${LOGICAL_H}"></canvas>
          </div>
          <div class="board-foot">
            <span id="alice-seq-foot"></span>
            <span data-i18n="aliceFooterHint"></span>
          </div>
        </section>

        <section class="board-card bob">
          <div class="board-head">
            <div class="board-title">
              <span class="avatar-dot" style="background:#1d4ed8"></span>
              <span data-i18n="bobBoardTitle"></span>
            </div>
            <div class="board-head-actions">
              <span class="chip" id="bob-status"></span>
              <button class="btn sm warn" id="btn-bob-toggle"></button>
            </div>
          </div>
          ${buildToolbar('bob')}
          <div class="canvas-wrap">
            <canvas id="canvas-bob" width="${LOGICAL_W}" height="${LOGICAL_H}"></canvas>
            <div class="canvas-overlay hidden" id="bob-overlay">
              <div class="overlay-title" data-i18n="bobOverlayTitle"></div>
              <div class="overlay-desc" data-i18n="bobOverlayDesc"></div>
              <button class="btn primary sm" id="btn-bob-reconnect-overlay" data-i18n="btnOverlayReconnect"></button>
            </div>
          </div>
          <div class="board-foot">
            <span id="bob-seq-foot"></span>
            <span data-i18n="bobFooterHint"></span>
          </div>
        </section>
      </main>

      <details class="dev-drawer">
        <summary>
          <span class="dev-summary-title" data-i18n="devDrawerSummary"></span>
          <span class="chip" id="log-count"></span>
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

  bindLanguageSwitcher(app);
  onDemoLocaleChange(() => applyLocale());
  applyLocale();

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
