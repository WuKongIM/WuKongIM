/// <reference types="vite/client" />
import '../../shared/home.css';
import './style.css';
import { demoHomeURL } from '../../shared/home';
import { CmdWSClient, decodePayloadJSON, headerFlag, type RecvFrame } from './wsClient';

interface SessionBootstrap {
  sessionId: string;
  sessionToken: string;
  sysUid: string;
  cmdChannelId: string;
  wsUrl: string;
  user: { uid: string; label: string; deviceId: string; deviceFlag: number; token: string };
  friend: { uid: string; label: string; deviceId: string; deviceFlag: number; token: string };
}

interface PendingCmd {
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  channelId: string;
  syncOnce: number;
  payload: Record<string, unknown>;
}

interface InspectState {
  sysUid: string;
  cmdChannelId: string;
  ackedSeq: number;
  pendingCommands: PendingCmd[];
  pendingCount: number;
  pendingMaxSeq: number;
  conversations: Array<{ channelId: string; channelType: number; unread: number }>;
  cmdPollutedCount: number;
  chatUnreadCount: number;
  chatHistory: Array<{ messageId: string; messageSeq: number; clientMsgNo: string; fromUid: string; content: string }>;
}

interface ActivityItem {
  kind: 'cmd' | 'transient' | 'chat';
  time: string;
  badge: string;
  text: string;
}

interface LogEntry {
  time: string;
  tone: 'ok' | 'warn' | 'blue' | 'info';
  text: string;
}

const ORDER_STEPS = ['已下单', '已支付', '已发货', '已签收'];

const app = document.getElementById('app')!;
const backendMeta = document.querySelector<HTMLMetaElement>('meta[name="wk-cmd-backend"]')?.content;
const backendBase = backendMeta === 'same-origin' ? '' : (new URLSearchParams(location.search).get('backend') || '').replace(/\/+$/, '');
const homeHref = demoHomeURL(import.meta.env.DEV);

let session: SessionBootstrap | null = null;
let userClient: CmdWSClient | null = null;
let userStatus: 'disconnected' | 'connecting' | 'connected' = 'disconnected';
let busy = false;

let orderStep = 0;
let appDarkTheme = false;
let promoBanner = '';
let lastPulseText = '';
let executedCmdIds = new Set<string>();
let chatMessages: Array<{ id: string; messageSeq: number; content: string; source: 'live' | 'recovered' }> = [];
let activity: ActivityItem[] = [];
let logs: LogEntry[] = [];

let inspectData: InspectState = {
  sysUid: '',
  cmdChannelId: '',
  ackedSeq: 0,
  pendingCommands: [],
  pendingCount: 0,
  pendingMaxSeq: 0,
  conversations: [],
  cmdPollutedCount: 0,
  chatUnreadCount: 0,
  chatHistory: [],
};

const done = { order: false, theme: false, offline: false, chat: false };

function esc(value: unknown): string {
  return String(value ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function nowTime(): string {
  return new Date().toLocaleTimeString('zh-CN', { hour12: false });
}

// Mount static shell & all <input> elements ONCE so live WS updates NEVER clobber typing or IME.
app.innerHTML = `
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" href="${esc(homeHref)}"><span aria-hidden="true">←</span>返回首页</a>
        <div class="brand-pill"><span class="brand-badge">W</span>业务指令与静默同步</div>
        <span class="chip" id="top-status">连接中…</span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart">重新开始</button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text">正在注册 System UID、绑定 CMD 指令通道并接入用户 App…</p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-order">① 推订单状态（看卡片跳变且不污染聊天）</button>
        <button type="button" class="quick-btn" id="q-theme">② 远程换肤 &amp; 发横幅（配置热更新）</button>
        <button type="button" class="quick-btn" id="q-offline">③ 断网囤 3 条指令再上线追平</button>
        <button type="button" class="quick-btn" id="q-chat">④ 对比发一条普通聊天消息（红点 +1）</button>
      </div>
    </section>

    <section class="pipeline-grid">
      <!-- Column 1: Business Backend -->
      <article class="stage-card">
        <div class="card-head">
          <span class="card-title">🏢 业务后台（发指令）</span>
          <span class="chip blue">System UID</span>
        </div>
        <div class="card-sub">对比发送 3 种消息：可靠静默指令、仅在线瞬时脉冲、普通持久聊天</div>

        <div class="action-stack">
          <div class="action-card">
            <div class="action-card-title">
              <span>⚡ 可靠业务指令（sync_once = 1）</span>
              <span class="chip blue">离线不丢 · 不进聊天</span>
            </div>
            <div class="action-btn-row">
              <button type="button" class="btn btn-sm btn-primary" id="btn-cmd-order">推进订单状态</button>
              <button type="button" class="btn btn-sm btn-blue" id="btn-cmd-theme">远程切换夜间皮肤</button>
            </div>
            <form class="compose" id="form-banner">
              <input class="text-input" id="input-banner" value="🎉 限时满 200 减 50 优惠券已到账！" placeholder="输入要推送给 App 的横幅指令…">
              <button class="btn btn-sm" id="btn-cmd-banner" type="submit">推横幅</button>
            </form>
          </div>

          <div class="action-card">
            <div class="action-card-title">
              <span>💨 仅在线瞬时脉冲（no_persist = 1）</span>
              <span class="chip warn">离线不回放</span>
            </div>
            <div class="action-btn-row">
              <button type="button" class="btn btn-sm btn-warn" id="btn-transient-pulse">发瞬时热度脉冲（不入库）</button>
            </div>
          </div>

          <div class="action-card">
            <div class="action-card-title">
              <span>💬 普通聊天消息（对照参考）</span>
              <span class="chip ok">进会话列表 · 红点 +1</span>
            </div>
            <form class="compose" id="form-chat">
              <input class="text-input" id="input-chat" value="好友小王：中午一起吃饭吗？" placeholder="以好友身份发一条普通聊天消息…">
              <button class="btn btn-sm" id="btn-send-chat" type="submit">发聊天</button>
            </form>
          </div>
        </div>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 2: WuKongIM CMD Channel -->
      <article class="stage-card channel">
        <div class="card-head">
          <span class="card-title">⚙️ CMD 指令通道</span>
          <span class="chip ok" id="isolation-chip">会话列表污染: 0 ✓</span>
        </div>
        <div class="gauge-grid">
          <div class="gauge">
            <div class="gauge-val blue" id="g-pending">0</div>
            <div class="gauge-lbl">待消费指令</div>
          </div>
          <div class="gauge">
            <div class="gauge-val ok" id="g-acked">0</div>
            <div class="gauge-lbl">已 ACK 游标</div>
          </div>
          <div class="gauge">
            <div class="gauge-val warn" id="g-unread">0</div>
            <div class="gauge-lbl">聊天未读红点</div>
          </div>
        </div>
        <div class="card-sub">下方实时展示后端发出的指令/脉冲/聊天流向与队列状态：</div>
        <div class="queue-feed" id="queue-feed">
          <div class="empty-hint">点左侧按钮或上方快捷体验，观察三种消息通道的区别</div>
        </div>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 3: User App UI -->
      <article class="stage-card app-online" id="card-app">
        <div class="card-head">
          <span class="card-title">📱 用户 App 界面</span>
          <div style="display:flex;align-items:center;gap:6px">
            <span class="chip ok" id="app-status">在线 ●</span>
            <button type="button" class="btn btn-xs btn-warn" id="btn-app-offline">模拟断网</button>
            <button type="button" class="btn btn-xs btn-primary hidden" id="btn-app-online">恢复上线同步</button>
          </div>
        </div>

        <div class="app-preview" id="app-preview">
          <div style="display:flex;align-items:center;justify-content:space-between;gap:6px">
            <strong style="font-size:13px">🛍️ 我的订单 #WK-2026</strong>
            <span class="chip" id="theme-chip">明亮皮肤</span>
          </div>
          <div class="promo-banner hidden" id="promo-banner"></div>
          <div class="pulse-toast hidden" id="pulse-toast"></div>
          <div class="order-card">
            <div style="font-size:12px" class="stepper-label">订单状态由 SyncOnce 指令静默驱动：</div>
            <div class="stepper" id="order-stepper"></div>
          </div>
        </div>

        <div class="chat-inbox">
          <div style="display:flex;align-items:center;justify-content:space-between;gap:6px">
            <strong style="font-size:12.5px">💬 普通聊天收件箱（不含 CMD 指令）</strong>
            <div style="display:flex;align-items:center;gap:6px">
              <span class="chip" id="chat-unread-chip">未读 0</span>
              <button type="button" class="btn btn-xs" id="btn-clear-unread" disabled>已读</button>
            </div>
          </div>
          <div class="chat-list" id="chat-list">
            <div class="empty-hint" style="padding:8px">聊天列表干净无污染（发再多业务指令也不会出现在这里）</div>
          </div>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span>🛠️ 开发者视角 · /message/cmd/bind、/message/sync、/message/syncack 与 /conversation/list 核验实录（点击展开）</span>
        <span class="chip" id="dev-log-count">0 条记录</span>
      </summary>
      <div class="drawer-body">
        <div class="dev-row">
          <span class="chip mono" id="dev-sysuid">System UID: -</span>
          <span class="chip mono" id="dev-cmd-ch">CMD Channel: -</span>
          <span class="chip mono" id="dev-convs">/conversation/list: []</span>
        </div>
        <div class="log-list" id="log-list">
          <div class="empty-hint">暂无协议记录</div>
        </div>
      </div>
    </details>
  </div>
`;

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;

function setNarrator(tone: '' | 'ok' | 'warn' | 'err' | 'blue', text: string): void {
  const el = $('narrator-text');
  el.className = `narrator-text ${tone}`;
  el.textContent = text;
}

function setError(msg: string): void {
  const el = $('error-bar');
  el.classList.toggle('hidden', !msg);
  el.textContent = msg;
}

function addLog(tone: LogEntry['tone'], text: string): void {
  logs.unshift({ time: nowTime(), tone, text });
  if (logs.length > 60) logs.length = 60;
  renderLogs();
}

function addActivity(kind: ActivityItem['kind'], badge: string, text: string): void {
  activity.unshift({ kind, time: nowTime(), badge, text });
  if (activity.length > 30) activity.length = 30;
}

function renderLogs(): void {
  $('dev-log-count').textContent = `${logs.length} 条记录`;
  const el = $('log-list');
  if (logs.length === 0) {
    el.innerHTML = '<div class="empty-hint">暂无协议记录</div>';
    return;
  }
  el.innerHTML = logs.map((l) => `<div class="log-row ${l.tone}"><span class="mono" style="color:var(--muted);margin-right:6px">${esc(l.time)}</span>${esc(l.text)}</div>`).join('');
}

async function apiFetch<T>(path: string, opts: { method?: string; body?: unknown; auth?: boolean } = {}): Promise<T> {
  const headers: Record<string, string> = {};
  if (opts.body !== undefined) headers['Content-Type'] = 'application/json';
  if (opts.auth && session) headers.Authorization = `Bearer ${session.sessionToken}`;
  const res = await fetch(`${backendBase}${path}`, {
    method: opts.method || 'GET',
    headers,
    body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data as T;
}

function applyCommandPayload(cmdKey: string, payload: Record<string, unknown>, source: 'live' | 'sync'): boolean {
  if (cmdKey && executedCmdIds.has(cmdKey)) return false;
  if (cmdKey) executedCmdIds.add(cmdKey);

  const cmdType = String(payload.cmdType || '');
  if (cmdType === 'order_progress') {
    const nextStep = payload.step !== undefined ? Number(payload.step) : Math.min(orderStep + 1, ORDER_STEPS.length - 1);
    orderStep = Math.max(0, Math.min(ORDER_STEPS.length - 1, nextStep));
  } else if (cmdType === 'toggle_theme') {
    if (payload.theme === 'dark') appDarkTheme = true;
    else if (payload.theme === 'light') appDarkTheme = false;
    else appDarkTheme = !appDarkTheme;
  } else if (cmdType === 'flash_banner') {
    promoBanner = String(payload.detail || payload.title || '');
  }
  addLog(source === 'sync' ? 'blue' : 'ok', `[App 执行指令 · ${source === 'sync' ? '离线追平' : '在线实时'}] ${cmdType}: ${String(payload.title || payload.detail || '')}`);
  return true;
}

function pushChatMsg(id: string, messageSeq: number, content: string, source: 'live' | 'recovered'): void {
  if (chatMessages.some((m) => m.id === id || (messageSeq > 0 && m.messageSeq === messageSeq))) return;
  chatMessages.push({ id, messageSeq, content, source });
  chatMessages.sort((a, b) => a.messageSeq - b.messageSeq);
  if (chatMessages.length > 30) chatMessages.shift();
}

function syncUI(): void {
  const online = userStatus === 'connected';
  $('top-status').className = online ? 'chip ok' : 'chip warn';
  $('top-status').textContent = busy ? '准备中…' : online ? 'App 在线监听中 ●' : 'App 已断网（指令积压中）';
  ($<HTMLButtonElement>('btn-restart')).disabled = busy;

  $('q-order').classList.toggle('done', done.order);
  $('q-theme').classList.toggle('done', done.theme);
  $('q-offline').classList.toggle('done', done.offline);
  $('q-chat').classList.toggle('done', done.chat);

  // Gauges
  $('g-pending').textContent = String(inspectData.pendingCount);
  $('g-acked').textContent = String(inspectData.ackedSeq);
  $('g-unread').textContent = String(inspectData.chatUnreadCount);
  $('isolation-chip').className = inspectData.cmdPollutedCount === 0 ? 'chip ok' : 'chip err';
  $('isolation-chip').textContent = `会话列表污染: ${inspectData.cmdPollutedCount} ✓`;

  // Queue feed
  const qf = $('queue-feed');
  if (activity.length === 0) {
    qf.innerHTML = '<div class="empty-hint">点左侧按钮或上方快捷体验，观察三种消息通道的区别</div>';
  } else {
    qf.innerHTML = activity.map((a) => `
      <div class="queue-item ${a.kind}">
        <div style="display:flex;justify-content:space-between;gap:6px;margin-bottom:2px">
          <strong>${esc(a.badge)}</strong>
          <span class="mono" style="color:var(--muted)">${esc(a.time)}</span>
        </div>
        <div>${esc(a.text)}</div>
      </div>
    `).join('');
  }

  // App card
  $('card-app').className = `stage-card ${online ? 'app-online' : 'app-offline'}`;
  $('app-status').className = online ? 'chip ok' : 'chip warn';
  $('app-status').textContent = online ? '在线 ●' : '已断网';
  $('btn-app-offline').classList.toggle('hidden', !online);
  $('btn-app-online').classList.toggle('hidden', online);

  $('app-preview').className = `app-preview ${appDarkTheme ? 'dark' : ''}`;
  $('theme-chip').textContent = appDarkTheme ? '🌙 夜间皮肤' : '☀️ 明亮皮肤';
  const pb = $('promo-banner');
  pb.classList.toggle('hidden', !promoBanner);
  pb.textContent = promoBanner;
  const pt = $('pulse-toast');
  pt.classList.toggle('hidden', !lastPulseText);
  pt.textContent = lastPulseText ? `💨 瞬时脉冲（不落库）：${lastPulseText}` : '';

  $('order-stepper').innerHTML = ORDER_STEPS.map((label, idx) => {
    const cls = idx < orderStep ? 'done' : idx === orderStep ? 'active' : '';
    return `<div class="step-node ${cls}">${esc(label)}</div>`;
  }).join('');

  $('chat-unread-chip').textContent = `未读 ${inspectData.chatUnreadCount}`;
  $('chat-unread-chip').className = inspectData.chatUnreadCount > 0 ? 'chip warn' : 'chip';
  ($<HTMLButtonElement>('btn-clear-unread')).disabled = inspectData.chatUnreadCount === 0;
  const cl = $('chat-list');
  if (chatMessages.length === 0) {
    cl.innerHTML = '<div class="empty-hint" style="padding:8px">聊天列表干净无污染（发再多业务指令也不会出现在这里）</div>';
  } else {
    cl.innerHTML = chatMessages.map((m) => `
      <div class="chat-row">
        <span style="font-size:11px;color:var(--muted);margin-right:6px">${m.source === 'recovered' ? '[离线补齐]' : '[实时]'}</span>${esc(m.content)}
      </div>
    `).join('');
    cl.scrollTop = cl.scrollHeight;
  }

  if (session) {
    $('dev-sysuid').textContent = `System UID: ${session.sysUid}`;
    $('dev-cmd-ch').textContent = `CMD Channel: ${session.cmdChannelId}`;
    $('dev-convs').textContent = `/conversation/list: ${JSON.stringify(inspectData.conversations)}`;
  }
}

async function refreshInspect(): Promise<InspectState | null> {
  if (!session) return null;
  try {
    inspectData = await apiFetch<InspectState>(`/cmddemo/api/sessions/${session.sessionId}/inspect`, { auth: true });
    syncUI();
    return inspectData;
  } catch {
    return null;
  }
}

async function syncAndAckPendingCmds(source: 'live' | 'sync'): Promise<number> {
  if (!session) return 0;
  const synced = await apiFetch<{ count: number; maxSeq: number; commands: PendingCmd[] }>(
    `/cmddemo/api/sessions/${session.sessionId}/sync-cmd`,
    { method: 'POST', auth: true, body: {} },
  );
  let applied = 0;
  for (const cmd of synced.commands || []) {
    const key = cmd.clientMsgNo || cmd.messageId || String(cmd.messageSeq);
    if (applyCommandPayload(key, cmd.payload, source)) applied += 1;
  }
  if (synced.maxSeq > 0) {
    const ack = await apiFetch<{ ackedSeq: number }>(
      `/cmddemo/api/sessions/${session.sessionId}/ack-cmd`,
      { method: 'POST', auth: true, body: { lastMessageSeq: synced.maxSeq } },
    );
    addLog('ok', `POST /message/syncack (last_message_seq=${synced.maxSeq}) -> 已清空 CMD 队列 (acked=${ack.ackedSeq})`);
  }
  await refreshInspect();
  return applied;
}

async function connectUserApp(replayOnConnect = false): Promise<void> {
  if (!session) return;
  userClient?.close();
  userClient = null;
  userClient = new CmdWSClient({
    wsUrl: session.wsUrl,
    uid: session.user.uid,
    token: session.user.token,
    deviceId: session.user.deviceId,
    deviceFlag: session.user.deviceFlag,
    onStatus: (st) => {
      userStatus = st;
      syncUI();
    },
    onRecv: (frame: RecvFrame) => {
      const payload = decodePayloadJSON(frame.payload);
      const isSyncOnce = headerFlag(frame.header, 'syncOnce', 'sync_once');
      const isNoPersist = headerFlag(frame.header, 'noPersist', 'no_persist');
      if (isSyncOnce || payload.kind === 'cmd') {
        const key = frame.clientMsgNo || String(frame.messageId || frame.messageSeq);
        applyCommandPayload(key, payload, 'live');
        // Acknowledge live-consumed SyncOnce command so it will not replay on next reconnect!
        void syncAndAckPendingCmds('live');
        syncUI();
        return;
      }
      if (isNoPersist || payload.kind === 'transient_pulse') {
        lastPulseText = String(payload.text || '瞬时脉冲');
        addLog('warn', `[App 收到瞬时信号 no_persist=1] ${lastPulseText}`);
        syncUI();
        return;
      }
      const content = typeof payload.content === 'string' ? payload.content : JSON.stringify(payload);
      pushChatMsg(`${frame.messageId}-${frame.clientMsgNo}`, frame.messageSeq, content, 'live');
      void refreshInspect();
      syncUI();
    },
  });
  await userClient.connect();
  if (replayOnConnect) {
    const replayed = await syncAndAckPendingCmds('sync');
    const st = await refreshInspect();
    for (const m of st?.chatHistory || []) {
      pushChatMsg(`${m.messageId}-${m.clientMsgNo}`, m.messageSeq, m.content, 'recovered');
    }
    setNarrator(
      'ok',
      replayed > 0
        ? `✅ App 恢复上线！自动从 /message/sync 按序追平并执行了 ${replayed} 条离线积压指令，随后调用 /message/syncack 清空队列（且 0 污染聊天列表）！`
        : '✅ App 已恢复上线，当前指令队列已是最新。',
    );
    syncUI();
  }
}

function disconnectUserApp(): void {
  userClient?.close();
  userClient = null;
  userStatus = 'disconnected';
  lastPulseText = '';
  setNarrator('warn', '🌙 用户 App 已断网离线。现在从左侧发几条业务指令，可以看到中间「待消费指令」积压计数 +1；恢复上线后立即按序追平！');
  addLog('warn', '[App] 主动断网（模拟离线）');
  syncUI();
}

async function sendOrderCmd(): Promise<void> {
  if (!session) return;
  const nextStep = (orderStep + 1) % ORDER_STEPS.length;
  const label = ORDER_STEPS[nextStep];
  const res = await apiFetch<{ messageSeq: number }>(`/cmddemo/api/sessions/${session.sessionId}/push-cmd`, {
    method: 'POST',
    auth: true,
    body: { cmdType: 'order_progress', step: nextStep, title: `订单状态更新 -> ${label}` },
  });
  addActivity('cmd', `SyncOnce 指令 #${res.messageSeq}`, `订单状态推进至「${label}」（不入聊天列表）`);
  done.order = true;
  if (userStatus === 'connected') {
    setNarrator('ok', `⚡ 已发送 SyncOnce 订单指令！右侧订单进度条立即跳到「${label}」，而聊天收件箱和红点完全不受影响。`);
  } else {
    setNarrator('blue', `📦 App 离线中：订单指令 #${res.messageSeq}（「${label}」）已可靠存入 CMD 队列，等待上线追平。`);
  }
  await refreshInspect();
}

async function sendThemeCmd(): Promise<void> {
  if (!session) return;
  const targetTheme = appDarkTheme ? 'light' : 'dark';
  const res = await apiFetch<{ messageSeq: number }>(`/cmddemo/api/sessions/${session.sessionId}/push-cmd`, {
    method: 'POST',
    auth: true,
    body: { cmdType: 'toggle_theme', theme: targetTheme, title: `切换皮肤 -> ${targetTheme === 'dark' ? '夜间' : '明亮'}` },
  });
  addActivity('cmd', `SyncOnce 指令 #${res.messageSeq}`, `远程配置热更新：切换为${targetTheme === 'dark' ? '夜间皮肤' : '明亮皮肤'}`);
  done.theme = true;
  if (userStatus === 'connected') {
    setNarrator('ok', '🎨 远程换肤指令已生效！用 WuKongIM CMD 通道可以毫秒级下发配置热更新，不产生任何聊天噪音。');
  }
  await refreshInspect();
}

async function sendBannerCmd(overrideText?: string): Promise<void> {
  if (!session) return;
  const input = $<HTMLInputElement>('input-banner');
  const text = (overrideText ?? input.value).trim();
  if (!text) return;
  const res = await apiFetch<{ messageSeq: number }>(`/cmddemo/api/sessions/${session.sessionId}/push-cmd`, {
    method: 'POST',
    auth: true,
    body: { cmdType: 'flash_banner', title: '横幅推送', detail: text },
  });
  addActivity('cmd', `SyncOnce 指令 #${res.messageSeq}`, `下发应用内横幅：「${text}」`);
  done.theme = true;
  await refreshInspect();
}

async function sendTransientPulse(): Promise<void> {
  if (!session) return;
  const text = `当前 1,280 人正在抢购 (${nowTime()})`;
  await apiFetch(`/cmddemo/api/sessions/${session.sessionId}/push-transient`, {
    method: 'POST',
    auth: true,
    body: { text },
  });
  addActivity('transient', '瞬时脉冲 no_persist=1', `${text}（不落盘、离线不补发）`);
  if (userStatus !== 'connected') {
    setNarrator('warn', '💨 已发送瞬时脉冲（no_persist=1）：因为 App 离线且不落库，它不会进入 CMD 队列，上线后也不会回放！');
  } else {
    setNarrator('warn', '💨 瞬时脉冲已即时到达在线 App，但不会落盘也不会占用 CMD 队列。');
  }
  await refreshInspect();
}

async function sendNormalChat(overrideText?: string): Promise<void> {
  if (!session) return;
  const input = $<HTMLInputElement>('input-chat');
  const text = (overrideText ?? input.value).trim();
  if (!text) return;
  if (overrideText === undefined) input.value = '';
  const res = await apiFetch<{ messageSeq: number }>(`/cmddemo/api/sessions/${session.sessionId}/push-chat`, {
    method: 'POST',
    auth: true,
    body: { text },
  });
  addActivity('chat', `普通持久消息 #${res.messageSeq}`, `好友发来：「${text}」（进入会话列表 + 未读红点 +1）`);
  done.chat = true;
  setNarrator('ok', '💬 对比看右侧：普通聊天消息会进入「普通聊天收件箱」并让未读红点 +1，而刚才的业务指令完全与会话列表隔离！');
  window.setTimeout(() => void refreshInspect(), 250);
}

async function clearChatUnread(): Promise<void> {
  if (!session) return;
  await apiFetch(`/cmddemo/api/sessions/${session.sessionId}/clear-unread`, { method: 'POST', auth: true, body: {} });
  await refreshInspect();
}

function teardown(): void {
  userClient?.close();
  userClient = null;
  userStatus = 'disconnected';
}

async function startDemo(): Promise<void> {
  busy = true;
  setError('');
  teardown();
  if (session) {
    void apiFetch(`/cmddemo/api/sessions/${session.sessionId}`, { method: 'DELETE', auth: true }).catch(() => {});
  }
  session = null;
  orderStep = 0;
  appDarkTheme = false;
  promoBanner = '';
  lastPulseText = '';
  executedCmdIds.clear();
  chatMessages = [];
  activity = [];
  logs = [];
  done.order = false;
  done.theme = false;
  done.offline = false;
  done.chat = false;
  setNarrator('', '正在注册 System UID、绑定 CMD 指令通道并接入用户 App…');
  syncUI();

  try {
    session = await apiFetch<SessionBootstrap>('/cmddemo/api/sessions', { method: 'POST', body: {} });
    addLog('ok', `POST /user/systemuids_add (${session.sysUid}) + POST /message/cmd/bind (${session.cmdChannelId})`);
    await connectUserApp(false);
    await refreshInspect();
    setNarrator('', '👇 从左到右看：业务后台发指令 → 经 SyncOnce 静默通道 → 实时驱动右侧 App 界面且 0 污染聊天列表。点 ①→②→③→④ 试试看：');
  } catch (err) {
    setError(`启动失败：${err instanceof Error ? err.message : String(err)}`);
    setNarrator('err', '连接演示服务失败，请点击右上角「重新开始」重试。');
  } finally {
    busy = false;
    syncUI();
  }
}

// Bind static DOM listeners ONCE.
$('btn-restart').onclick = () => void startDemo();
$('btn-cmd-order').onclick = () => void sendOrderCmd();
$('btn-cmd-theme').onclick = () => void sendThemeCmd();
$('form-banner').onsubmit = (ev) => { ev.preventDefault(); void sendBannerCmd(); };
$('btn-transient-pulse').onclick = () => void sendTransientPulse();
$('form-chat').onsubmit = (ev) => { ev.preventDefault(); void sendNormalChat(); };
$('btn-app-offline').onclick = () => disconnectUserApp();
$('btn-app-online').onclick = () => void connectUserApp(true);
$('btn-clear-unread').onclick = () => void clearChatUnread();

$('q-order').onclick = () => void sendOrderCmd();
$('q-theme').onclick = async () => {
  await sendThemeCmd();
  await sendBannerCmd('🎉 双十二专属 8 折券已静默下发到账户！');
};
$('q-offline').onclick = async () => {
  if (userStatus === 'connected') {
    disconnectUserApp();
    await new Promise((r) => setTimeout(r, 350));
  }
  await apiFetch(`/cmddemo/api/sessions/${session!.sessionId}/push-cmd`, {
    method: 'POST',
    auth: true,
    body: { cmdType: 'order_progress', step: 1, title: '离线指令 #1：订单已支付' },
  });
  await apiFetch(`/cmddemo/api/sessions/${session!.sessionId}/push-cmd`, {
    method: 'POST',
    auth: true,
    body: { cmdType: 'order_progress', step: 2, title: '离线指令 #2：顺丰已揽件发货' },
  });
  await apiFetch(`/cmddemo/api/sessions/${session!.sessionId}/push-cmd`, {
    method: 'POST',
    auth: true,
    body: { cmdType: 'flash_banner', title: '离线指令 #3：物流横幅', detail: '📦 离线期间囤积的 3 条指令已全部按序追平！' },
  });
  await sendTransientPulse();
  addActivity('cmd', '离线囤积 3 条 SyncOnce', '支付 -> 发货 -> 物流横幅（+1 条不入库的瞬时脉冲）');
  done.offline = true;
  await refreshInspect();
  setNarrator('blue', '📦 App 离线期间后台连续发了 3 条可靠指令（+1 条不落库瞬时脉冲）。请看中间待消费计数，现在点右侧「恢复上线同步」验证按序追平与 ACK 清空！');
};
$('q-chat').onclick = () => void sendNormalChat(`好友小王：今晚七点老地方聚餐别忘了 (${nowTime()})`);

void startDemo();
