/// <reference types="vite/client" />
import '../../shared/home.css';
import './style.css';
import { demoHomeURL } from '../../shared/home';
import { DeviceWSClient, decodeMessageText, reasonName, type DisconnectFrame, type RecvFrame } from './wsClient';

interface DeviceInfo {
  key: string;
  label: string;
  platform: string;
  deviceFlag: number;
  deviceLevel: number;
  roleNote: string;
  defaultConnect: boolean;
  deviceId: string;
  token: string;
  revoked: boolean;
}

interface OnlineRoute {
  uid: string;
  device_flag: number;
  device_id: string;
  session_id: string;
  online: number;
}

interface SessionBootstrap {
  sessionId: string;
  sessionToken: string;
  aliceUid: string;
  wsUrl: string;
  peer: {
    uid: string;
    label: string;
    deviceFlag: number;
    deviceLevel: number;
    deviceId: string;
    token: string;
  };
  devices: DeviceInfo[];
}

interface FeedMessage {
  id: string;
  messageId?: string;
  clientMsgNo?: string;
  messageSeq: number;
  kind: 'peer' | 'own' | 'echo' | 'failed';
  sender: string;
  content: string;
  meta: string;
}

interface HistoryRow {
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  fromUid: string;
  content: string;
}

interface LogEntry {
  time: string;
  tone: 'ok' | 'kick' | 'warn' | 'info';
  text: string;
}

interface TerminalState {
  info: DeviceInfo;
  status: 'disconnected' | 'connecting' | 'connected' | 'kicked' | 'auth_failed';
  banner: string;
  client: DeviceWSClient | null;
  messages: FeedMessage[];
}

const app = document.getElementById('app')!;
const backendMeta = document.querySelector<HTMLMetaElement>('meta[name="wk-multidevice-backend"]')?.content;
const backendBase = backendMeta === 'same-origin' ? '' : (new URLSearchParams(location.search).get('backend') || '').replace(/\/+$/, '');
const homeHref = demoHomeURL(import.meta.env.DEV);

let session: SessionBootstrap | null = null;
let peerClient: DeviceWSClient | null = null;
let peerStatus: 'disconnected' | 'connecting' | 'connected' = 'disconnected';
let terminals = new Map<string, TerminalState>();
let activePhoneKey: 'app1' | 'app2' = 'app1';
let activeWebKey: 'web1' | 'web2' = 'web1';
let onlineRoutes: OnlineRoute[] = [];
let unreadCount = 0;
let sendBan = 0;
let sendBanVersion = '0';
let logs: LogEntry[] = [];
let busy = false;
let statusTimer: number | null = null;
let narrator = { tone: '', text: '正在为你的体验账号连接手机、电脑与网页端…' };
const done = { sync: false, kickPhone: false, revokePc: false, ban: false };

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

function flagLabel(flag: number): string {
  if (flag === 0) return '手机 APP';
  if (flag === 1) return '网页 WEB';
  if (flag === 2) return '电脑 PC';
  return `FLAG(${flag})`;
}

// Mount static shell & all <input> elements ONCE so polling/WS updates NEVER interrupt typing or IME.
app.innerHTML = `
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" href="${esc(homeHref)}"><span aria-hidden="true">←</span>返回首页</a>
        <div class="brand-pill"><span class="brand-badge">W</span>多端同步与互踢</div>
        <span class="chip" id="top-online">连接中…</span>
        <span class="chip err hidden" id="top-ban">账号已禁言</span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart">重新开始</button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text">正在为你的体验账号连接手机、电脑与网页端…</p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-sync">① 好友发消息（看三端同步）</button>
        <button type="button" class="quick-btn" id="q-phone-kick">② 换新手机登录（看旧手机被顶下线）</button>
        <button type="button" class="quick-btn" id="q-revoke-pc">③ 远程踢掉电脑（模拟设备丢失）</button>
        <button type="button" class="quick-btn" id="q-ban">④ 临时禁言我（禁发但能收）</button>
      </div>
    </section>

    <section class="peer-bar">
      <div class="peer-left">
        <strong>👤 好友 Bob</strong>
        <span class="unread-pill" id="unread-badge">未读 0</span>
        <button type="button" class="btn btn-sm" id="btn-clear-unread" disabled>标为已读（全端同步清零）</button>
      </div>
      <form class="peer-form" id="peer-form">
        <input class="text-input" id="peer-input" value="下午三点一起评审新版本方案" placeholder="输入好友发来的消息…">
        <button class="btn btn-primary" id="btn-peer-send" type="submit">发给我所有设备</button>
      </form>
    </section>

    <section class="device-grid">
      <!-- Column 1: Phone (old vs new, single-active Master) -->
      <article class="device-card" id="card-phone">
        <div class="device-head">
          <div class="device-row">
            <span class="device-title">📱 手机端</span>
            <span class="chip" id="status-phone">连接中…</span>
          </div>
          <div class="device-rule">同一账号只允许 1 台手机在线，换新手机会立刻挤掉旧手机</div>
        </div>
        <div class="tab-strip">
          <button type="button" class="tab-btn active" id="tab-app1">旧手机 · iPhone <span id="dot-app1">○</span></button>
          <button type="button" class="tab-btn" id="tab-app2">新手机 · Pixel <span id="dot-app2">○</span></button>
        </div>
        <div class="alert-box hidden" id="banner-phone"></div>
        <div class="feed" id="feed-phone"><div class="empty-hint">等待消息… 可以在下方直接打字回复好友</div></div>
        <form class="compose" id="form-phone">
          <input class="text-input" id="input-phone" placeholder="用手机回复 Bob（电脑和网页会同步看到）…">
          <button class="btn btn-sm btn-primary" id="send-phone" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-sm btn-primary hidden" id="btn-phone-connect">重新上线（同步历史）</button>
          <button type="button" class="btn btn-sm hidden" id="btn-phone-offline">模拟离线</button>
          <button type="button" class="btn btn-sm btn-warn" id="btn-phone-switch">换新手机顶号</button>
          <button type="button" class="btn btn-sm hidden" id="btn-phone-reissue">恢复授权</button>
        </div>
      </article>

      <!-- Column 2: PC (cross-platform coexistence + device revocation) -->
      <article class="device-card" id="card-pc">
        <div class="device-head">
          <div class="device-row">
            <span class="device-title">💻 电脑端</span>
            <span class="chip" id="status-pc">连接中…</span>
          </div>
          <div class="device-rule">和手机、网页互不冲突，可随时远程取消这台电脑的登录授权</div>
        </div>
        <div class="alert-box hidden" id="banner-pc"></div>
        <div class="feed" id="feed-pc"><div class="empty-hint">等待消息… 可以在下方直接打字回复好友</div></div>
        <form class="compose" id="form-pc">
          <input class="text-input" id="input-pc" placeholder="用电脑回复 Bob（手机和网页会同步看到）…">
          <button class="btn btn-sm btn-primary" id="send-pc" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-sm btn-primary hidden" id="btn-pc-connect">重新上线（同步历史）</button>
          <button type="button" class="btn btn-sm hidden" id="btn-pc-offline">模拟离线</button>
          <button type="button" class="btn btn-sm btn-danger" id="btn-pc-revoke">取消授权并踢出</button>
          <button type="button" class="btn btn-sm hidden" id="btn-pc-reissue">重新授权</button>
        </div>
      </article>

      <!-- Column 3: Web (Slave multi-tab coexistence + session kick) -->
      <article class="device-card" id="card-web">
        <div class="device-head">
          <div class="device-row">
            <span class="device-title">🌐 网页端（多标签）</span>
            <span class="chip" id="status-web">连接中…</span>
          </div>
          <div class="device-rule">网页支持同时开多个标签页互不顶号，也可只断开其中一个</div>
        </div>
        <div class="tab-strip">
          <button type="button" class="tab-btn active" id="tab-web1">网页标签 1 <span id="dot-web1">○</span></button>
          <button type="button" class="tab-btn" id="tab-web2">网页标签 2 <span id="dot-web2">○</span></button>
        </div>
        <div class="alert-box hidden" id="banner-web"></div>
        <div class="feed" id="feed-web"><div class="empty-hint">等待消息… 可以在下方直接打字回复好友</div></div>
        <form class="compose" id="form-web">
          <input class="text-input" id="input-web" placeholder="用网页回复 Bob（手机和电脑会同步看到）…">
          <button class="btn btn-sm btn-primary" id="send-web" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-sm btn-primary hidden" id="btn-web-connect">重新上线（同步历史）</button>
          <button type="button" class="btn btn-sm hidden" id="btn-web-offline">模拟离线</button>
          <button type="button" class="btn btn-sm btn-warn hidden" id="btn-web-kick-session">仅踢此标签</button>
          <button type="button" class="btn btn-sm hidden" id="btn-web-reissue">恢复授权</button>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span>🛠️ 开发者视角 · 底层协议、在线路由与高级安全操作（点击展开）</span>
        <span class="chip" id="dev-route-summary">0 条在线路由</span>
      </summary>
      <div class="drawer-body">
        <div class="dev-row">
          <span class="chip mono" id="dev-uid">UID: -</span>
          <span class="chip mono" id="dev-ban-ver">send_ban_version: 0</span>
          <button type="button" class="btn btn-sm btn-danger" id="btn-kick-all">修改密码式全端强退 (device_flag = -1)</button>
          <button type="button" class="btn btn-sm" id="btn-reissue-all">一键恢复全部设备授权</button>
        </div>
        <div class="dev-row">
          <label style="font-size:12px;color:var(--muted)">自定义踢出码 (0–255)</label>
          <input class="text-input" style="max-width:84px;flex:none" type="number" min="0" max="255" id="input-reason-code" value="130">
          <input class="text-input" id="input-reason-text" value="安全中心检测到异常登录" placeholder="自定义 DISCONNECT 原因文本">
          <button type="button" class="btn btn-sm" id="btn-refresh-routes">刷新在线路由</button>
        </div>
        <div class="route-grid" id="route-grid"></div>
        <div class="log-list" id="log-list"></div>
      </div>
    </details>
  </div>
`;

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;

function setNarrator(tone: '' | 'ok' | 'warn' | 'err', text: string): void {
  narrator = { tone, text };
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

function renderLogs(): void {
  const el = $('log-list');
  if (logs.length === 0) {
    el.innerHTML = '<div class="empty-hint">暂无协议日志</div>';
    return;
  }
  el.innerHTML = logs.map((l) => `<div class="log-row ${l.tone}"><span class="mono" style="color:var(--muted);margin-right:6px">${esc(l.time)}</span>${esc(l.text)}</div>`).join('');
}

function renderRoutes(): void {
  $('dev-route-summary').textContent = `${onlineRoutes.length} 条在线路由`;
  const grid = $('route-grid');
  if (onlineRoutes.length === 0) {
    grid.innerHTML = '<div class="empty-hint">当前无在线路由</div>';
    return;
  }
  grid.innerHTML = onlineRoutes.map((r) => `
    <div class="route-card">
      <div>
        <div><strong>${flagLabel(r.device_flag)}</strong> · <span class="mono">${esc(r.device_id)}</span></div>
        <div class="mono" style="font-size:11px;color:var(--muted)">session_id = ${esc(r.session_id)}</div>
      </div>
      <button type="button" class="btn btn-sm btn-warn" data-route-kick="${esc(r.session_id)}" data-route-label="${esc(r.device_id)}">踢会话</button>
    </div>
  `).join('');
  grid.querySelectorAll<HTMLElement>('[data-route-kick]').forEach((btn) => {
    btn.onclick = () => {
      if (btn.dataset.routeKick) void kickSession(btn.dataset.routeKick, btn.dataset.routeLabel || btn.dataset.routeKick);
    };
  });
}

function renderFeedHTML(messages: FeedMessage[], emptyText: string): string {
  if (messages.length === 0) return `<div class="empty-hint">${emptyText}</div>`;
  return messages.map((m) => `
    <div class="bubble ${m.kind}">
      <div class="bubble-meta">${esc(m.sender)} · ${esc(m.meta)}</div>
      <div>${esc(m.content)}</div>
    </div>
  `).join('');
}

function syncPhoneCard(): void {
  const a1 = terminals.get('app1');
  const a2 = terminals.get('app2');
  const active = terminals.get(activePhoneKey);
  if (!a1 || !a2 || !active) return;

  $('tab-app1').className = `tab-btn ${activePhoneKey === 'app1' ? 'active' : ''} ${a1.status === 'kicked' ? 'kicked' : ''}`;
  $('tab-app2').className = `tab-btn ${activePhoneKey === 'app2' ? 'active' : ''} ${a2.status === 'kicked' ? 'kicked' : ''}`;
  $('dot-app1').textContent = a1.status === 'connected' ? '●' : a1.status === 'kicked' ? '已被顶' : '○';
  $('dot-app2').textContent = a2.status === 'connected' ? '●' : a2.status === 'kicked' ? '已被顶' : '○';

  const online = active.status === 'connected';
  $('card-phone').className = `device-card ${online ? 'online' : active.status === 'kicked' ? 'kicked' : active.status === 'auth_failed' ? 'warn' : ''}`;
  const st = $('status-phone');
  st.className = online ? 'chip ok' : active.status === 'kicked' ? 'chip err' : 'chip';
  st.textContent = online ? `${activePhoneKey === 'app1' ? '旧手机' : '新手机'}在线 ●` : active.status === 'kicked' ? '已被挤下线' : '未登录';

  const banner = $('banner-phone');
  banner.className = active.banner ? `alert-box ${active.status === 'auth_failed' ? 'warn' : ''}` : 'alert-box hidden';
  banner.textContent = active.banner;

  const feed = $('feed-phone');
  feed.innerHTML = renderFeedHTML(active.messages, online ? '等待消息… 可以在下方直接打字回复好友' : '当前手机未登录，点击下方按钮登录');
  feed.scrollTop = feed.scrollHeight;

  const input = $<HTMLInputElement>('input-phone');
  input.disabled = !online;
  input.placeholder = online ? '用手机回复 Bob（电脑和网页会同步看到）…' : '当前手机未登录';
  ($<HTMLButtonElement>('send-phone')).disabled = !online;

  const otherKey = activePhoneKey === 'app1' ? 'app2' : 'app1';
  $('btn-phone-connect').classList.toggle('hidden', online);
  $('btn-phone-connect').textContent = active.status === 'kicked' ? '重新上线（顶掉另一台）' : '上线（同步历史）';
  $('btn-phone-offline').classList.toggle('hidden', !online);
  $('btn-phone-switch').textContent = otherKey === 'app2' ? '换新手机顶号' : '换旧手机反踢';
  $('btn-phone-reissue').classList.toggle('hidden', !active.info.revoked);
}

function syncPcCard(): void {
  const pc = terminals.get('pc1');
  if (!pc) return;
  const online = pc.status === 'connected';
  $('card-pc').className = `device-card ${online ? 'online' : pc.status === 'kicked' ? 'kicked' : pc.status === 'auth_failed' ? 'warn' : ''}`;
  const st = $('status-pc');
  st.className = online ? 'chip ok' : pc.info.revoked ? 'chip err' : 'chip';
  st.textContent = online ? '在线 ●' : pc.info.revoked ? '已取消授权' : '离线';

  const banner = $('banner-pc');
  banner.className = pc.banner ? `alert-box ${pc.status === 'auth_failed' ? 'warn' : ''}` : 'alert-box hidden';
  banner.textContent = pc.banner;

  const feed = $('feed-pc');
  feed.innerHTML = renderFeedHTML(pc.messages, online ? '等待消息… 可以在下方直接打字回复好友' : '电脑端已离线');
  feed.scrollTop = feed.scrollHeight;

  const input = $<HTMLInputElement>('input-pc');
  input.disabled = !online;
  input.placeholder = online ? '用电脑回复 Bob（手机和网页会同步看到）…' : '电脑端离线，点击下方按钮重新上线';
  ($<HTMLButtonElement>('send-pc')).disabled = !online;

  $('btn-pc-connect').classList.toggle('hidden', online);
  $('btn-pc-connect').textContent = pc.info.revoked ? '试试直接重连（会被拒）' : '重新上线（同步历史）';
  $('btn-pc-offline').classList.toggle('hidden', !online);
  $('btn-pc-revoke').classList.toggle('hidden', !online);
  $('btn-pc-reissue').classList.toggle('hidden', !pc.info.revoked);
}

function syncWebCard(): void {
  const w1 = terminals.get('web1');
  const w2 = terminals.get('web2');
  const active = terminals.get(activeWebKey);
  if (!w1 || !w2 || !active) return;

  const onlineCount = [w1, w2].filter((t) => t.status === 'connected').length;
  $('tab-web1').className = `tab-btn ${activeWebKey === 'web1' ? 'active' : ''}`;
  $('tab-web2').className = `tab-btn ${activeWebKey === 'web2' ? 'active' : ''}`;
  $('dot-web1').textContent = w1.status === 'connected' ? '●' : '○';
  $('dot-web2').textContent = w2.status === 'connected' ? '●' : '○';

  const online = active.status === 'connected';
  const route = onlineRoutes.find((r) => r.device_id === active.info.deviceId);
  $('card-web').className = `device-card ${online ? 'online' : active.status === 'kicked' ? 'kicked' : active.status === 'auth_failed' ? 'warn' : ''}`;
  const st = $('status-web');
  st.className = onlineCount > 0 ? 'chip blue' : 'chip';
  st.textContent = onlineCount > 0 ? `${onlineCount} 个标签同时在线` : '全部离线';

  const banner = $('banner-web');
  banner.className = active.banner ? `alert-box ${active.status === 'auth_failed' ? 'warn' : ''}` : 'alert-box hidden';
  banner.textContent = active.banner;

  const feed = $('feed-web');
  feed.innerHTML = renderFeedHTML(active.messages, online ? '等待消息… 两个标签页都会同步收到' : '当前标签已断开，可直接点「重新上线」');
  feed.scrollTop = feed.scrollHeight;

  const input = $<HTMLInputElement>('input-web');
  input.disabled = !online;
  input.placeholder = online ? `用网页标签 ${activeWebKey === 'web1' ? '1' : '2'} 回复 Bob…` : '当前标签离线，点击「重新上线」自动补齐历史';
  ($<HTMLButtonElement>('send-web')).disabled = !online;

  $('btn-web-connect').classList.toggle('hidden', online);
  $('btn-web-offline').classList.toggle('hidden', !online);
  $('btn-web-kick-session').classList.toggle('hidden', !online || !route);
  $('btn-web-reissue').classList.toggle('hidden', !active.info.revoked);
}

function syncUI(): void {
  const connected = [...terminals.values()].filter((t) => t.status === 'connected').length;
  $('top-online').className = connected > 0 ? 'chip ok' : 'chip';
  $('top-online').textContent = busy ? '准备中…' : connected > 0 ? `${connected} 台设备在线` : '全部离线';
  $('top-ban').classList.toggle('hidden', sendBan !== 1);
  ($<HTMLButtonElement>('btn-restart')).disabled = busy;

  $('unread-badge').textContent = `未读 ${unreadCount}`;
  $('unread-badge').classList.toggle('has', unreadCount > 0);
  ($<HTMLButtonElement>('btn-clear-unread')).disabled = unreadCount === 0;
  ($<HTMLButtonElement>('btn-peer-send')).disabled = peerStatus !== 'connected';

  $('q-sync').classList.toggle('done', done.sync);
  $('q-phone-kick').classList.toggle('done', done.kickPhone);
  $('q-revoke-pc').classList.toggle('done', done.revokePc);
  $('q-ban').classList.toggle('done', done.ban);
  $('q-ban').textContent = sendBan === 1 ? '④ 解除禁言（恢复发言）' : '④ 临时禁言我（禁发但能收）';

  if (session) {
    $('dev-uid').textContent = `UID: ${session.aliceUid}`;
    $('dev-ban-ver').textContent = `send_ban_version: ${sendBanVersion}`;
  }

  syncPhoneCard();
  syncPcCard();
  syncWebCard();
  renderRoutes();
  renderLogs();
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

async function refreshServerStatus(): Promise<void> {
  if (!session) return;
  try {
    const st = await apiFetch<{
      online: OnlineRoute[];
      unreadCount: number;
      sendBan: number;
      sendBanVersion: string;
      devices: Array<{ key: string; revoked: boolean }>;
    }>(`/multidevicedemo/api/sessions/${session.sessionId}/status`, { auth: true });
    onlineRoutes = st.online || [];
    unreadCount = st.unreadCount || 0;
    sendBan = st.sendBan || 0;
    sendBanVersion = st.sendBanVersion || '0';
    for (const d of st.devices || []) {
      const term = terminals.get(d.key);
      if (term) term.info.revoked = d.revoked;
    }
    syncUI();
  } catch {}
}

function pushMessage(term: TerminalState, msg: FeedMessage): boolean {
  const duplicate = term.messages.some((m) =>
    m.id === msg.id
    || (msg.messageId && m.messageId && m.messageId === msg.messageId)
    || (msg.clientMsgNo && m.clientMsgNo && m.clientMsgNo === msg.clientMsgNo)
    || (msg.messageSeq > 0 && msg.messageSeq < Number.MAX_SAFE_INTEGER && m.messageSeq === msg.messageSeq),
  );
  if (duplicate) return false;
  term.messages.push(msg);
  term.messages.sort((a, b) => {
    if (a.messageSeq > 0 && b.messageSeq > 0 && a.messageSeq !== b.messageSeq) {
      return a.messageSeq - b.messageSeq;
    }
    return 0;
  });
  if (term.messages.length > 100) term.messages.shift();
  return true;
}

function disconnectTerminal(key: string): void {
  const term = terminals.get(key);
  if (!term) return;
  if (term.client) {
    term.client.close();
    term.client = null;
  }
  term.status = 'disconnected';
  term.banner = '已模拟断网离线。现在让好友或其他设备发条消息，再点「重新上线」就能看到自动补齐离线历史消息。';
  setNarrator('warn', `🌙 「${term.info.label}」已离线。趁它离线让好友或其他设备发几条消息，再点它下方的「重新上线（同步历史）」试试看！`);
  addLog('info', `[${term.info.label}] 主动断开连接（模拟离线）`);
  window.setTimeout(() => void refreshServerStatus(), 250);
  syncUI();
}

async function syncTerminalHistory(term: TerminalState): Promise<number> {
  if (!session) return 0;
  try {
    const res = await apiFetch<{ messages: HistoryRow[] }>(
      `/multidevicedemo/api/sessions/${session.sessionId}/history`,
      { auth: true },
    );
    let added = 0;
    for (const m of res.messages || []) {
      const isSelf = m.fromUid === session.aliceUid;
      const inserted = pushMessage(term, {
        id: `${m.messageId}-${m.clientMsgNo}`,
        messageId: m.messageId,
        clientMsgNo: m.clientMsgNo,
        messageSeq: m.messageSeq,
        kind: isSelf ? 'echo' : 'peer',
        sender: isSelf ? '我（历史记录）' : '好友 Bob',
        content: m.content,
        meta: '上线自动补齐',
      });
      if (inserted) added += 1;
    }
    if (added > 0) {
      addLog('ok', `[${term.info.label}] 上线同步 /channel/messagesync，自动补齐 ${added} 条历史消息`);
    }
    return added;
  } catch {
    return 0;
  }
}

async function connectTerminal(key: string): Promise<void> {
  if (!session) return;
  const term = terminals.get(key);
  if (!term) return;
  if (term.client) {
    term.client.close();
    term.client = null;
  }
  term.banner = '';
  const client = new DeviceWSClient({
    wsUrl: session.wsUrl,
    uid: session.aliceUid,
    token: term.info.token,
    deviceId: term.info.deviceId,
    deviceFlag: term.info.deviceFlag,
    onStatus: (status, detail) => {
      term.status = status;
      if (detail && !term.banner) term.banner = detail;
      syncUI();
    },
    onRecv: (frame: RecvFrame) => {
      const text = decodeMessageText(frame.payload);
      const isSelfEcho = frame.fromUid === session?.aliceUid;
      pushMessage(term, {
        id: `${frame.messageId}-${frame.clientMsgNo}`,
        messageId: frame.messageId,
        clientMsgNo: frame.clientMsgNo,
        messageSeq: frame.messageSeq,
        kind: isSelfEcho ? 'echo' : 'peer',
        sender: isSelfEcho ? '我（其他设备发送）' : '好友 Bob',
        content: text,
        meta: isSelfEcho ? '已多端同步' : '实时收到',
      });
      done.sync = true;
      addLog('info', `[${term.info.label}] 收到${isSelfEcho ? '他端回显' : ' Bob 消息'} (seq=${frame.messageSeq})`);
      void refreshServerStatus();
      syncUI();
    },
    onDisconnect: (frame: DisconnectFrame) => {
      const isConflict = frame.reasonCode === 12 && frame.reason === 'presence_conflict';
      if (isConflict) {
        term.banner = '你的账号刚刚在另一台手机登录，这台手机已被自动挤下线。';
        done.kickPhone = true;
        setNarrator('warn', '⚡ 手机顶号成功！因为同一账号只允许登录一台手机，旧手机已被立刻挤下线；电脑和网页端完全不受影响。');
      } else {
        term.banner = term.info.revoked
          ? '这台设备的授权已被远程取消并强制下线。直接点重连会被拒绝，必须先「重新授权」。'
          : '这台设备已被临时踢下线，但登录凭证仍然有效——直接点「重新连接」即可恢复。';
      }
      addLog('kick', `[${term.info.label}] 收到 DISCONNECT (code=${frame.reasonCode}, reason="${frame.reason || '-'}")`);
      window.setTimeout(() => void refreshServerStatus(), 300);
      syncUI();
    },
  });
  term.client = client;
  syncUI();
  const otherPhoneKey = key === 'app1' ? 'app2' : key === 'app2' ? 'app1' : '';
  const willKickOtherPhone = Boolean(otherPhoneKey && terminals.get(otherPhoneKey)?.status === 'connected');
  const res = await client.connect();
  if (res.ok) {
    addLog('ok', `[${term.info.label}] 连接成功 (${flagLabel(term.info.deviceFlag)})`);
    const caughtUp = await syncTerminalHistory(term);
    if (!busy) {
      if (willKickOtherPhone) {
        setNarrator(
          'warn',
          caughtUp > 0
            ? `⚡ 手机顶号成功！旧手机已被挤下线，${term.info.label} 已自动拉取并补齐 ${caughtUp} 条历史消息；电脑和网页端不受影响。`
            : '⚡ 手机顶号成功！因为同一账号只允许登录一台手机，旧手机已被立刻挤下线；电脑和网页端完全不受影响。',
        );
      } else if (caughtUp > 0) {
        setNarrator('ok', `✅ ${term.info.label} 上线成功！已自动从服务器拉取并补齐 ${caughtUp} 条离线历史消息。`);
      } else {
        setNarrator('ok', `✅ ${term.info.label} 已重新上线，当前消息已是最新。`);
      }
    }
  } else {
    term.banner = '登录被服务器拒绝（授权已取消）！请点击下方「重新授权」后再登录。';
    setNarrator('err', `🔒 ${term.info.label} 尝试重连被服务器拒绝！这说明旧设备的登录凭证已彻底失效，点击「重新授权」即可恢复。`);
    addLog('warn', `[${term.info.label}] CONNECT 鉴权被拒：${res.errorMessage || 'ReasonAuthFail'}`);
  }
  window.setTimeout(() => void refreshServerStatus(), 250);
  syncUI();
}

async function sendFromTerminal(key: string, inputEl: HTMLInputElement): Promise<void> {
  if (!session) return;
  const term = terminals.get(key);
  if (!term || !term.client || term.status !== 'connected') return;
  const text = inputEl.value.trim();
  if (!text) return;
  inputEl.value = '';
  try {
    const ack = await term.client.send(session.peer.uid, 1, text);
    if (ack.accepted) {
      pushMessage(term, {
        id: `${ack.messageId}-${ack.clientMsgNo}`,
        messageId: ack.messageId,
        clientMsgNo: ack.clientMsgNo,
        messageSeq: ack.messageSeq || 0,
        kind: 'own',
        sender: '我（本机发送）',
        content: text,
        meta: '已同步到其他设备',
      });
      done.sync = true;
      setNarrator('ok', `✅ 你在「${term.info.label}」发了一条消息，好友收到的同时，你其他在线的设备也已实时同步显示。`);
      addLog('ok', `[${term.info.label}] 发送成功 (seq=${ack.messageSeq})`);
    } else {
      pushMessage(term, {
        id: `fail-${ack.clientMsgNo}`,
        clientMsgNo: ack.clientMsgNo,
        messageSeq: Number.MAX_SAFE_INTEGER,
        kind: 'failed',
        sender: ack.reasonCode === 25 ? '发送失败 · 账号已被禁言' : `发送失败 (${ack.reasonText})`,
        content: text,
        meta: `错误码 ${ack.reasonCode}`,
      });
      if (ack.reasonCode === 25) {
        setNarrator('err', '🔇 发送被拦截：当前账号处于全局禁言状态，但你依然可以正常接收好友发来的消息。');
      }
      addLog('kick', `[${term.info.label}] 发送被拒：code=${ack.reasonCode} (${reasonName(ack.reasonCode)})`);
    }
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
  syncUI();
}

async function sendFromPeer(overrideText?: string): Promise<void> {
  if (!session || !peerClient || peerStatus !== 'connected') return;
  const peerInput = $<HTMLInputElement>('peer-input');
  const text = (overrideText ?? peerInput.value).trim();
  if (!text) return;
  if (overrideText === undefined) peerInput.value = '';
  setError('');
  try {
    const ack = await peerClient.send(session.aliceUid, 1, text);
    if (ack.accepted) {
      done.sync = true;
      setNarrator('ok', '💬 好友发来了消息！请看下方：你在线的手机、电脑、网页双标签全部同时收到，且上方红点自动 +1（点「标为已读」即可全端清零）。');
      addLog('ok', `[好友 Bob] 发送消息 (seq=${ack.messageSeq})`);
      window.setTimeout(() => void refreshServerStatus(), 250);
    }
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
  syncUI();
}

async function clearUnread(): Promise<void> {
  if (!session) return;
  try {
    await apiFetch(`/multidevicedemo/api/sessions/${session.sessionId}/clear-unread`, { method: 'POST', body: {}, auth: true });
    setNarrator('ok', '✅ 已标为已读！服务端未读计数已清零，所有设备同步消除红点。');
    addLog('ok', 'POST /conversations/clearUnread -> 未读已清零');
    await refreshServerStatus();
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
}

function getCustomReason(): { reasonCode: number; reason: string } {
  const code = Number(($<HTMLInputElement>('input-reason-code')).value);
  return {
    reasonCode: Number.isInteger(code) && code >= 0 && code <= 255 ? code : 130,
    reason: ($<HTMLInputElement>('input-reason-text')).value.trim() || '安全中心检测到异常登录',
  };
}

async function kickSession(sessionId: string, label: string): Promise<void> {
  if (!session) return;
  const { reasonCode, reason } = getCustomReason();
  try {
    await apiFetch(`/multidevicedemo/api/sessions/${session.sessionId}/kick`, {
      method: 'POST',
      auth: true,
      body: { mode: 'session', sessionId, reasonCode, reason },
    });
    setNarrator('warn', `⏳ 已下发单会话踢出指令给「${label}」（约 2 秒断开）。因为保留了登录凭证，断开后直接点「重新连接」即可恢复。`);
    addLog('kick', `POST /user/device_quit (session_id=${sessionId}, code=${reasonCode})`);
    window.setTimeout(() => void refreshServerStatus(), 2500);
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
}

async function revokeDevice(deviceKey: string): Promise<void> {
  if (!session) return;
  const term = terminals.get(deviceKey);
  const { reasonCode, reason } = getCustomReason();
  try {
    await apiFetch(`/multidevicedemo/api/sessions/${session.sessionId}/kick`, {
      method: 'POST',
      auth: true,
      body: { mode: 'device', deviceKey, reasonCode, reason },
    });
    if (term) term.info.revoked = true;
    if (deviceKey === 'pc1') done.revokePc = true;
    setNarrator('err', `🔒 已远程取消「${term?.info.label}」的授权（约 2 秒踢下线）。断开后点「试试直接重连」会被拒绝，必须先「重新授权」！`);
    addLog('kick', `POST /user/device_quit (device_id=${term?.info.deviceId}, code=${reasonCode})`);
    window.setTimeout(() => void refreshServerStatus(), 2500);
    syncUI();
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
}

async function kickAllDevices(): Promise<void> {
  if (!session) return;
  const { reasonCode, reason } = getCustomReason();
  try {
    await apiFetch(`/multidevicedemo/api/sessions/${session.sessionId}/kick`, {
      method: 'POST',
      auth: true,
      body: { mode: 'all', reasonCode, reason },
    });
    for (const term of terminals.values()) term.info.revoked = true;
    setNarrator('err', '🚨 已模拟修改密码全端强退：手机、电脑、网页全部设备的授权都已清空（约 2 秒全部断开）。');
    addLog('kick', 'POST /user/device_quit (device_flag=-1)');
    window.setTimeout(() => void refreshServerStatus(), 2500);
    syncUI();
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
}

async function reissueDevice(deviceKey: string): Promise<void> {
  if (!session) return;
  try {
    const res = await apiFetch<{ device?: DeviceInfo; devices?: DeviceInfo[] }>(
      `/multidevicedemo/api/sessions/${session.sessionId}/reissue`,
      { method: 'POST', auth: true, body: { deviceKey } },
    );
    if (res.devices) {
      for (const updated of res.devices) {
        const term = terminals.get(updated.key);
        if (term) {
          term.info.token = updated.token;
          term.info.revoked = false;
          term.banner = '';
        }
      }
      setNarrator('ok', '✅ 已恢复全部设备的登录授权，现在可以重新登录任意设备。');
    } else if (res.device) {
      const term = terminals.get(res.device.key);
      if (term) {
        term.info.token = res.device.token;
        term.info.revoked = false;
        term.banner = '';
        setNarrator('ok', `✅ 已为「${term.info.label}」重新授权，现在点击「重新登录」即可恢复正常。`);
      }
    }
    await refreshServerStatus();
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
}

async function toggleSendBan(): Promise<void> {
  if (!session) return;
  const next = sendBan === 1 ? 0 : 1;
  try {
    const res = await apiFetch<{ sendBan: number; sendBanVersion: string }>(
      `/multidevicedemo/api/sessions/${session.sessionId}/send-ban`,
      { method: 'POST', auth: true, body: { sendBan: next } },
    );
    sendBan = res.sendBan;
    sendBanVersion = res.sendBanVersion;
    done.ban = true;
    setNarrator(
      next === 1 ? 'err' : 'ok',
      next === 1
        ? '🔇 已开启全局禁言！现在你在手机、电脑或网页任意一端发消息都会被拦截，但好友发给你的消息依然能正常收到。'
        : '🔊 已解除全局禁言！你的所有设备现在可以正常发消息了。',
    );
    addLog(next === 1 ? 'kick' : 'ok', `POST /user/send_ban -> send_ban=${sendBan} (v=${sendBanVersion})`);
    syncUI();
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
}

function teardown(): void {
  if (statusTimer !== null) {
    window.clearInterval(statusTimer);
    statusTimer = null;
  }
  peerClient?.close();
  peerClient = null;
  peerStatus = 'disconnected';
  for (const term of terminals.values()) {
    term.client?.close();
    term.client = null;
  }
  terminals.clear();
}

async function startDemo(): Promise<void> {
  busy = true;
  setError('');
  teardown();
  if (session) {
    void apiFetch(`/multidevicedemo/api/sessions/${session.sessionId}`, { method: 'DELETE', auth: true }).catch(() => {});
  }
  session = null;
  logs = [];
  onlineRoutes = [];
  unreadCount = 0;
  sendBan = 0;
  sendBanVersion = '0';
  activePhoneKey = 'app1';
  activeWebKey = 'web1';
  done.sync = false;
  done.kickPhone = false;
  done.revokePc = false;
  done.ban = false;
  setNarrator('', '正在为你的体验账号连接手机、电脑与网页端…');
  syncUI();

  try {
    session = await apiFetch<SessionBootstrap>('/multidevicedemo/api/sessions', { method: 'POST', body: {} });
    for (const info of session.devices) {
      terminals.set(info.key, { info: { ...info }, status: 'disconnected', banner: '', client: null, messages: [] });
    }

    peerClient = new DeviceWSClient({
      wsUrl: session.wsUrl,
      uid: session.peer.uid,
      token: session.peer.token,
      deviceId: session.peer.deviceId,
      deviceFlag: session.peer.deviceFlag,
      onStatus: (st) => {
        peerStatus = st === 'connected' ? 'connected' : st === 'connecting' ? 'connecting' : 'disconnected';
        syncUI();
      },
      onRecv: () => {},
      onDisconnect: () => {},
    });
    await peerClient.connect();

    for (const term of terminals.values()) {
      if (term.info.defaultConnect) {
        await connectTerminal(term.info.key);
      }
    }
    await refreshServerStatus();
    setNarrator('', '👇 你的账号已在「手机」「电脑」「网页双标签」同时在线！点下面任意一个按钮，或在任意设备输入框直接聊天试试：');
    statusTimer = window.setInterval(() => void refreshServerStatus(), 3000);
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
$('peer-form').onsubmit = (ev) => { ev.preventDefault(); void sendFromPeer(); };
$('btn-clear-unread').onclick = () => void clearUnread();

$('q-sync').onclick = () => void sendFromPeer(`大家好，这是多端同步测试消息 (${nowTime()})`);
$('q-phone-kick').onclick = async () => {
  const nextPhone: 'app1' | 'app2' = terminals.get('app1')?.status === 'connected' ? 'app2' : 'app1';
  await connectTerminal(nextPhone);
  // Keep user viewing the kicked phone first if app1 just got kicked so the red notice is unmistakable!
  activePhoneKey = nextPhone === 'app2' ? 'app1' : 'app2';
  syncPhoneCard();
};
$('q-revoke-pc').onclick = () => void revokeDevice('pc1');
$('q-ban').onclick = () => void toggleSendBan();

$('tab-app1').onclick = () => { activePhoneKey = 'app1'; syncPhoneCard(); };
$('tab-app2').onclick = () => { activePhoneKey = 'app2'; syncPhoneCard(); };
$('form-phone').onsubmit = (ev) => { ev.preventDefault(); void sendFromTerminal(activePhoneKey, $<HTMLInputElement>('input-phone')); };
$('btn-phone-connect').onclick = () => void connectTerminal(activePhoneKey);
$('btn-phone-offline').onclick = () => disconnectTerminal(activePhoneKey);
$('btn-phone-switch').onclick = async () => {
  const target: 'app1' | 'app2' = activePhoneKey === 'app1' ? 'app2' : 'app1';
  await connectTerminal(target);
  syncPhoneCard();
};
$('btn-phone-reissue').onclick = () => void reissueDevice(activePhoneKey);

$('form-pc').onsubmit = (ev) => { ev.preventDefault(); void sendFromTerminal('pc1', $<HTMLInputElement>('input-pc')); };
$('btn-pc-connect').onclick = () => void connectTerminal('pc1');
$('btn-pc-offline').onclick = () => disconnectTerminal('pc1');
$('btn-pc-revoke').onclick = () => void revokeDevice('pc1');
$('btn-pc-reissue').onclick = () => void reissueDevice('pc1');

$('tab-web1').onclick = () => { activeWebKey = 'web1'; syncWebCard(); };
$('tab-web2').onclick = () => { activeWebKey = 'web2'; syncWebCard(); };
$('form-web').onsubmit = (ev) => { ev.preventDefault(); void sendFromTerminal(activeWebKey, $<HTMLInputElement>('input-web')); };
$('btn-web-connect').onclick = () => void connectTerminal(activeWebKey);
$('btn-web-offline').onclick = () => disconnectTerminal(activeWebKey);
$('btn-web-kick-session').onclick = () => {
  const term = terminals.get(activeWebKey);
  const route = onlineRoutes.find((r) => r.device_id === term?.info.deviceId);
  if (route) void kickSession(route.session_id, term?.info.label || activeWebKey);
};
$('btn-web-reissue').onclick = () => void reissueDevice(activeWebKey);

$('btn-kick-all').onclick = () => void kickAllDevices();
$('btn-reissue-all').onclick = () => void reissueDevice('all');
$('btn-refresh-routes').onclick = () => void refreshServerStatus();

// Auto-start immediately so beginners land directly in the live experience with zero extra clicks.
void startDemo();
