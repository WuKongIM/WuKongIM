/// <reference types="vite/client" />
import '../../shared/home.css';
import './style.css';
import { demoHomeURL } from '../../shared/home';
import { GuardWSClient, decodeMessageText, type RecvFrame } from './wsClient';

interface ActorInfo {
  key: 'alice' | 'bob' | 'charlie';
  uid: string;
  label: string;
  deviceId: string;
  deviceFlag: number;
  token: string;
}

interface SessionBootstrap {
  sessionId: string;
  sessionToken: string;
  channelId: string;
  channelType: number;
  wsUrl: string;
  alice: ActorInfo;
  bob: ActorInfo;
  charlie: ActorInfo;
}

interface PolicyStatus {
  channelId: string;
  sendBan: number;
  sendBanVersion: string;
  channelBan: number;
  disbanded: number;
  announcementMode: boolean;
  whitelist: string[];
  blacklist: string[];
  members: string[];
  bobJoined: boolean;
  charlieJoined: boolean;
}

interface FeedMsg {
  id: string;
  messageId?: string;
  clientMsgNo?: string;
  messageSeq: number;
  kind: 'own' | 'peer' | 'failed';
  sender: string;
  content: string;
  meta: string;
}

interface LogEntry {
  time: string;
  tone: 'ok' | 'warn' | 'err' | 'info';
  text: string;
}

const app = document.getElementById('app')!;
const backendMeta = document.querySelector<HTMLMetaElement>('meta[name="wk-groupguard-backend"]')?.content;
const backendBase = backendMeta === 'same-origin' ? '' : (new URLSearchParams(location.search).get('backend') || '').replace(/\/+$/, '');
const homeHref = demoHomeURL(import.meta.env.DEV);

let session: SessionBootstrap | null = null;
let policy: PolicyStatus = {
  channelId: '',
  sendBan: 0,
  sendBanVersion: '0',
  channelBan: 0,
  disbanded: 0,
  announcementMode: false,
  whitelist: [],
  blacklist: [],
  members: [],
  bobJoined: true,
  charlieJoined: false,
};

const clients: Record<'alice' | 'bob' | 'charlie', GuardWSClient | null> = { alice: null, bob: null, charlie: null };
const statuses: Record<'alice' | 'bob' | 'charlie', 'disconnected' | 'connecting' | 'connected'> = {
  alice: 'disconnected',
  bob: 'disconnected',
  charlie: 'disconnected',
};
const feeds: Record<'alice' | 'bob' | 'charlie', FeedMsg[]> = { alice: [], bob: [], charlie: [] };
const notices: Record<'alice' | 'bob' | 'charlie', { tone: '' | 'err' | 'blue'; text: string }> = {
  alice: { tone: '', text: '' },
  bob: { tone: '', text: '' },
  charlie: { tone: 'blue', text: 'Charlie 目前尚未入群。先让左边两人聊几句，再拉 Charlie 入群，验证他绝对看不到入群前的历史！' },
};

let logs: LogEntry[] = [];
let busy = false;
const done = { secret: false, join: false, announce: false, blacklist: false };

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

// Mount static shell & all <input> elements ONCE so updates NEVER interrupt typing or IME.
app.innerHTML = `
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" href="${esc(homeHref)}"><span aria-hidden="true">←</span>返回首页</a>
        <div class="brand-pill"><span class="brand-badge">W</span>群治理与隐私边界</div>
        <span class="chip" id="top-status">连接中…</span>
        <span class="chip warn hidden" id="top-announce">公告模式（仅白名单发言）</span>
        <span class="chip err hidden" id="top-sendban">全群已禁言</span>
        <span class="chip err hidden" id="top-ban">群已封禁</span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart">重新开始</button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text">正在创建演示群聊并接入群主 Alice 与老成员 Bob…</p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-secret">① 老成员先聊 2 条入群前机密</button>
        <button type="button" class="quick-btn" id="q-join">② 拉新人 Charlie 入群（看历史隔离）</button>
        <button type="button" class="quick-btn" id="q-announce">③ 开启公告模式（仅群主白名单可发）</button>
        <button type="button" class="quick-btn" id="q-blacklist">④ 拉黑老成员 Bob（看即时拦截）</button>
      </div>
    </section>

    <section class="policy-bar">
      <div class="policy-group">
        <strong style="font-size:13px">🛡️ 群主快捷管控：</strong>
        <button type="button" class="btn btn-sm btn-warn" id="btn-toggle-announce">开启公告模式（白名单）</button>
        <button type="button" class="btn btn-sm btn-danger" id="btn-toggle-sendban">全群禁言（SendBan）</button>
        <button type="button" class="btn btn-sm" id="btn-toggle-ban">临时封禁本群</button>
      </div>
      <div class="policy-group">
        <span class="chip" id="policy-members">群成员 2 人</span>
        <span class="chip" id="policy-blacklist">黑名单 0 人</span>
      </div>
    </section>

    <section class="member-grid">
      <!-- Column 1: Owner Alice -->
      <article class="member-card" id="card-alice">
        <div class="card-head">
          <span class="card-title">👑 群主 · Alice</span>
          <span class="chip" id="status-alice">连接中…</span>
        </div>
        <div class="card-sub">群主在公告模式下加入白名单，可正常发公告；全群禁言/封禁时全员受限</div>
        <div class="notice-box hidden" id="notice-alice"></div>
        <div class="feed" id="feed-alice"><div class="empty-hint">点上方 ① 先发两条入群前机密消息试试</div></div>
        <form class="compose" id="form-alice">
          <input class="text-input" id="input-alice" placeholder="以群主身份发群消息…">
          <button class="btn btn-sm btn-primary" id="send-alice" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-xs" id="btn-alice-sync">刷新服务器历史</button>
          <span class="chip ok" id="alice-role-chip">群主 · 永远在群</span>
        </div>
      </article>

      <!-- Column 2: Old Member Bob -->
      <article class="member-card" id="card-bob">
        <div class="card-head">
          <span class="card-title">💬 老成员 · Bob</span>
          <div style="display:flex;align-items:center;gap:5px">
            <span class="chip" id="status-bob">连接中…</span>
            <button type="button" class="btn btn-xs hidden" id="btn-bob-offline">模拟离线</button>
            <button type="button" class="btn btn-xs btn-primary hidden" id="btn-bob-online">上线同步</button>
          </div>
        </div>
        <div class="card-sub">建群时即在群内；可测试被拉黑、被公告模式拦截，以及清空记录不复活</div>
        <div class="notice-box hidden" id="notice-bob"></div>
        <div class="feed" id="feed-bob"><div class="empty-hint">等待群消息…</div></div>
        <form class="compose" id="form-bob">
          <input class="text-input" id="input-bob" placeholder="以老成员 Bob 身份尝试发言…">
          <button class="btn btn-sm btn-primary" id="send-bob" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-xs btn-danger" id="btn-bob-blacklist">拉黑 Bob</button>
          <button type="button" class="btn btn-xs btn-warn" id="btn-bob-clear">清空我的记录（不复活）</button>
        </div>
      </article>

      <!-- Column 3: New Member Charlie -->
      <article class="member-card pending" id="card-charlie">
        <div class="card-head">
          <span class="card-title">🆕 新成员 · Charlie</span>
          <div style="display:flex;align-items:center;gap:5px">
            <span class="chip" id="status-charlie">未入群</span>
            <button type="button" class="btn btn-xs hidden" id="btn-charlie-offline">模拟离线</button>
            <button type="button" class="btn btn-xs btn-primary hidden" id="btn-charlie-online">上线同步</button>
          </div>
        </div>
        <div class="card-sub">入群后由内核写入 JoinSeq 可见性水位：严格只能看到入群后的新消息</div>
        <div class="notice-box blue" id="notice-charlie">Charlie 目前尚未入群。先让左边两人聊几句，再拉 Charlie 入群，验证他绝对看不到入群前的历史！</div>
        <div class="feed" id="feed-charlie"><div class="empty-hint">尚未入群 · 点击下方按钮拉 Charlie 入群并拉取服务器历史</div></div>
        <form class="compose" id="form-charlie">
          <input class="text-input" id="input-charlie" placeholder="Charlie 入群后可在此发言…">
          <button class="btn btn-sm btn-primary" id="send-charlie" type="submit">发送</button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-xs btn-primary" id="btn-charlie-join">拉 Charlie 入群（验证隔离）</button>
          <button type="button" class="btn btn-xs btn-danger hidden" id="btn-charlie-kick">移出群聊</button>
          <button type="button" class="btn btn-xs hidden" id="btn-charlie-sync">重拉历史核验</button>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span>🛠️ 开发者视角 · 策略版本、白/黑名单状态与内核原因码审计（点击展开）</span>
        <span class="chip" id="dev-log-count">0 条记录</span>
      </summary>
      <div class="drawer-body">
        <div class="dev-row">
          <span class="chip mono" id="dev-channel">Channel: -</span>
          <span class="chip mono" id="dev-sendban-ver">send_ban_version: 0</span>
          <span class="chip mono" id="dev-whitelist">whitelist: []</span>
          <span class="chip mono" id="dev-blacklist">blacklist: []</span>
        </div>
        <div class="log-list" id="log-list">
          <div class="empty-hint">暂无审计记录</div>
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

function renderLogs(): void {
  $('dev-log-count').textContent = `${logs.length} 条记录`;
  const el = $('log-list');
  if (logs.length === 0) {
    el.innerHTML = '<div class="empty-hint">暂无审计记录</div>';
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

function senderLabel(uid: string): string {
  if (!session) return uid;
  if (uid === session.alice.uid) return '群主 Alice';
  if (uid === session.bob.uid) return '老成员 Bob';
  if (uid === session.charlie.uid) return '新成员 Charlie';
  return uid;
}

function pushFeed(actor: 'alice' | 'bob' | 'charlie', msg: FeedMsg): boolean {
  const list = feeds[actor];
  const dup = list.some((m) =>
    m.id === msg.id
    || (msg.messageId && m.messageId && m.messageId === msg.messageId)
    || (msg.clientMsgNo && m.clientMsgNo && m.clientMsgNo === msg.clientMsgNo)
    || (msg.messageSeq > 0 && msg.messageSeq < Number.MAX_SAFE_INTEGER && m.messageSeq === msg.messageSeq),
  );
  if (dup) return false;
  list.push(msg);
  list.sort((a, b) => {
    if (a.messageSeq > 0 && b.messageSeq > 0 && a.messageSeq !== b.messageSeq) return a.messageSeq - b.messageSeq;
    return 0;
  });
  if (list.length > 80) list.shift();
  return true;
}

function renderFeedHTML(list: FeedMsg[], emptyText: string): string {
  if (list.length === 0) return `<div class="empty-hint">${emptyText}</div>`;
  return list.map((m) => `
    <div class="bubble ${m.kind}">
      <div class="bubble-meta">${esc(m.sender)} · ${esc(m.meta)}</div>
      <div>${esc(m.content)}</div>
    </div>
  `).join('');
}

function syncUI(): void {
  const bobBlacklisted = session ? policy.blacklist.includes(session.bob.uid) : false;
  const aliceOnline = statuses.alice === 'connected';
  const bobOnline = statuses.bob === 'connected';
  const charlieOnline = statuses.charlie === 'connected';

  $('top-status').className = aliceOnline ? 'chip ok' : 'chip';
  $('top-status').textContent = busy ? '准备中…' : aliceOnline ? '演示群已就绪 ●' : '未连接';
  $('top-announce').classList.toggle('hidden', !policy.announcementMode);
  $('top-sendban').classList.toggle('hidden', policy.sendBan !== 1);
  $('top-ban').classList.toggle('hidden', policy.channelBan !== 1);
  ($<HTMLButtonElement>('btn-restart')).disabled = busy;

  $('btn-toggle-announce').textContent = policy.announcementMode ? '关闭公告模式（全员可发）' : '开启公告模式（仅群主白名单）';
  $('btn-toggle-sendban').textContent = policy.sendBan === 1 ? '解除全群禁言' : '全群禁言（SendBan）';
  $('btn-toggle-ban').textContent = policy.channelBan === 1 ? '解封本群' : '临时封禁本群';
  $('policy-members').textContent = `群成员 ${policy.members.length} 人`;
  $('policy-blacklist').textContent = `黑名单 ${policy.blacklist.length} 人`;
  $('policy-blacklist').className = policy.blacklist.length > 0 ? 'chip err' : 'chip';

  $('q-secret').classList.toggle('done', done.secret);
  $('q-join').classList.toggle('done', done.join);
  $('q-announce').classList.toggle('done', done.announce);
  $('q-blacklist').classList.toggle('done', done.blacklist);

  // Alice card
  $('card-alice').className = `member-card ${policy.channelBan === 1 || policy.sendBan === 1 ? 'blocked' : aliceOnline ? 'online' : ''}`;
  $('status-alice').className = aliceOnline ? 'chip ok' : 'chip';
  $('status-alice').textContent = aliceOnline ? '在线 ●' : '离线';
  const na = $('notice-alice');
  na.className = notices.alice.text ? `notice-box ${notices.alice.tone}` : 'notice-box hidden';
  na.textContent = notices.alice.text;
  const fa = $('feed-alice');
  fa.innerHTML = renderFeedHTML(feeds.alice, '点上方 ① 先发两条入群前机密消息试试');
  fa.scrollTop = fa.scrollHeight;
  ($<HTMLInputElement>('input-alice')).disabled = !aliceOnline;
  ($<HTMLButtonElement>('send-alice')).disabled = !aliceOnline;

  // Bob card
  $('card-bob').className = `member-card ${bobBlacklisted || policy.sendBan === 1 || policy.channelBan === 1 ? 'blocked' : bobOnline ? 'online' : ''}`;
  $('status-bob').className = bobBlacklisted ? 'chip err' : bobOnline ? 'chip ok' : 'chip warn';
  $('status-bob').textContent = bobBlacklisted ? '已被拉黑' : bobOnline ? '在线 ●' : '已离线';
  $('btn-bob-offline').classList.toggle('hidden', !bobOnline);
  $('btn-bob-online').classList.toggle('hidden', bobOnline);
  $('btn-bob-blacklist').textContent = bobBlacklisted ? '解除 Bob 拉黑' : '拉黑 Bob';
  $('btn-bob-blacklist').className = bobBlacklisted ? 'btn btn-xs btn-primary' : 'btn btn-xs btn-danger';
  const nb = $('notice-bob');
  nb.className = notices.bob.text ? `notice-box ${notices.bob.tone}` : 'notice-box hidden';
  nb.textContent = notices.bob.text;
  const fb = $('feed-bob');
  fb.innerHTML = renderFeedHTML(feeds.bob, '当前视角暂无可见消息');
  fb.scrollTop = fb.scrollHeight;
  ($<HTMLInputElement>('input-bob')).disabled = !bobOnline;
  ($<HTMLButtonElement>('send-bob')).disabled = !bobOnline;

  // Charlie card
  $('card-charlie').className = `member-card ${!policy.charlieJoined ? 'pending' : charlieOnline ? 'online' : ''}`;
  $('status-charlie').className = !policy.charlieJoined ? 'chip blue' : charlieOnline ? 'chip ok' : 'chip warn';
  $('status-charlie').textContent = !policy.charlieJoined ? '未入群' : charlieOnline ? '已入群 ●' : '已离线';
  $('btn-charlie-offline').classList.toggle('hidden', !policy.charlieJoined || !charlieOnline);
  $('btn-charlie-online').classList.toggle('hidden', !policy.charlieJoined || charlieOnline);
  $('btn-charlie-join').classList.toggle('hidden', policy.charlieJoined);
  $('btn-charlie-kick').classList.toggle('hidden', !policy.charlieJoined);
  $('btn-charlie-sync').classList.toggle('hidden', !policy.charlieJoined);
  const nc = $('notice-charlie');
  nc.className = notices.charlie.text ? `notice-box ${notices.charlie.tone}` : 'notice-box hidden';
  nc.textContent = notices.charlie.text;
  const fc = $('feed-charlie');
  fc.innerHTML = renderFeedHTML(
    feeds.charlie,
    policy.charlieJoined
      ? '已入群！服务器返回 0 条历史（入群前机密已被 JoinSeq 水位完全隔离）'
      : '尚未入群 · 点击下方按钮拉 Charlie 入群并拉取服务器历史',
  );
  fc.scrollTop = fc.scrollHeight;
  ($<HTMLInputElement>('input-charlie')).disabled = !charlieOnline;
  ($<HTMLButtonElement>('send-charlie')).disabled = !charlieOnline;

  if (session) {
    $('dev-channel').textContent = `Channel: ${session.channelId}`;
    $('dev-sendban-ver').textContent = `send_ban_version: ${policy.sendBanVersion}`;
    $('dev-whitelist').textContent = `whitelist: [${policy.whitelist.map(senderLabel).join(', ')}]`;
    $('dev-blacklist').textContent = `blacklist: [${policy.blacklist.map(senderLabel).join(', ')}]`;
  }
}

async function syncMemberHistory(actor: 'alice' | 'bob' | 'charlie', replace = false): Promise<{ count: number; added: number; blocked: boolean }> {
  if (!session) return { count: 0, added: 0, blocked: false };
  const res = await apiFetch<{
    blocked: boolean;
    reason?: string;
    count: number;
    messages: Array<{ messageId: string; messageSeq: number; clientMsgNo: string; fromUid: string; content: string }>;
  }>(`/groupguarddemo/api/sessions/${session.sessionId}/history?actor=${actor}`, { auth: true });
  if (res.blocked) {
    addLog('warn', `[${actor}] /channel/messagesync 被拒：${res.reason || '无权限'}`);
    return { count: 0, added: 0, blocked: true };
  }
  const actorUid = session[actor].uid;
  if (replace) {
    feeds[actor] = [];
  }
  let added = 0;
  for (const m of res.messages || []) {
    const inserted = pushFeed(actor, {
      id: `${m.messageId}-${m.clientMsgNo}`,
      messageId: m.messageId,
      clientMsgNo: m.clientMsgNo,
      messageSeq: m.messageSeq,
      kind: m.fromUid === actorUid ? 'own' : 'peer',
      sender: senderLabel(m.fromUid),
      content: m.content,
      meta: replace ? `历史核验 #${m.messageSeq}` : `上线补齐 #${m.messageSeq}`,
    });
    if (inserted) added += 1;
  }
  addLog('ok', `[${actor}] /channel/messagesync 返回 ${res.count} 条可见消息`);
  syncUI();
  return { count: res.count, added, blocked: false };
}

async function connectActor(actor: 'alice' | 'bob' | 'charlie', syncAfter = false): Promise<void> {
  if (!session) return;
  const info = session[actor];
  clients[actor]?.close();
  clients[actor] = null;
  const client = new GuardWSClient({
    wsUrl: session.wsUrl,
    uid: info.uid,
    token: info.token,
    deviceId: info.deviceId,
    deviceFlag: info.deviceFlag,
    onStatus: (st) => {
      statuses[actor] = st;
      syncUI();
    },
    onRecv: (frame: RecvFrame) => {
      const text = decodeMessageText(frame.payload);
      pushFeed(actor, {
        id: `${frame.messageId}-${frame.clientMsgNo}`,
        messageId: frame.messageId,
        clientMsgNo: frame.clientMsgNo,
        messageSeq: frame.messageSeq,
        kind: frame.fromUid === info.uid ? 'own' : 'peer',
        sender: senderLabel(frame.fromUid),
        content: text,
        meta: `实时收到 #${frame.messageSeq}`,
      });
      syncUI();
    },
  });
  clients[actor] = client;
  await client.connect();
  if (syncAfter) {
    const res = await syncMemberHistory(actor, false);
    setNarrator('ok', `✅ ${info.label} 重新上线，已按个人可见性水位自动同步 ${res.added} 条离线消息（可见总数 ${res.count} 条）。`);
  }
}

function disconnectActor(actor: 'bob' | 'charlie'): void {
  clients[actor]?.close();
  clients[actor] = null;
  statuses[actor] = 'disconnected';
  notices[actor] = { tone: '', text: '已模拟断网离线。发消息或清空记录后点「上线同步」验证历史补齐与水位隔离！' };
  setNarrator('warn', `🌙 ${actor === 'bob' ? 'Bob' : 'Charlie'} 已离线，点击卡片右上角「上线同步」可自动补齐离线消息。`);
  syncUI();
}

async function sendAs(actor: 'alice' | 'bob' | 'charlie', overrideText?: string): Promise<boolean> {
  if (!session) return false;
  const client = clients[actor];
  if (!client || statuses[actor] !== 'connected') return false;
  const input = $<HTMLInputElement>(`input-${actor}`);
  const text = (overrideText ?? input.value).trim();
  if (!text) return false;
  if (overrideText === undefined) input.value = '';
  setError('');

  const ack = await client.send(session.channelId, 2, text);
  if (ack.accepted) {
    pushFeed(actor, {
      id: `${ack.messageId}-${ack.clientMsgNo}`,
      messageId: ack.messageId,
      clientMsgNo: ack.clientMsgNo,
      messageSeq: ack.messageSeq,
      kind: 'own',
      sender: `${senderLabel(session[actor].uid)}（我）`,
      content: text,
      meta: `已发送 #${ack.messageSeq}`,
    });
    notices[actor] = { tone: '', text: '' };
    addLog('ok', `[${actor}] SEND 成功 #${ack.messageSeq}`);
    syncUI();
    return true;
  }

  pushFeed(actor, {
    id: `fail-${ack.clientMsgNo}`,
    clientMsgNo: ack.clientMsgNo,
    messageSeq: Number.MAX_SAFE_INTEGER,
    kind: 'failed',
    sender: `发送被拦截 · code=${ack.reasonCode}`,
    content: text,
    meta: ack.reasonName,
  });
  notices[actor] = { tone: 'err', text: `🚫 内核已拒绝发送：${ack.reasonName}（code=${ack.reasonCode}）` };
  addLog('err', `[${actor}] SEND 被拒绝：code=${ack.reasonCode} (${ack.reasonName})`);
  setNarrator('err', `🚫 ${session[actor].label} 发言被 WuKongIM 内核实时拦截：${ack.reasonName}（code=${ack.reasonCode}）！`);
  syncUI();
  return false;
}

async function joinCharlie(): Promise<void> {
  if (!session) return;
  const res = await apiFetch<{ status: PolicyStatus }>(`/groupguarddemo/api/sessions/${session.sessionId}/member`, {
    method: 'POST',
    auth: true,
    body: { actor: 'charlie', action: 'add' },
  });
  policy = res.status;
  await connectActor('charlie', false);
  const hist = await syncMemberHistory('charlie', true);
  done.join = true;
  notices.charlie = {
    tone: 'blue',
    text: `🔒 JoinSeq 隔离生效！Charlie 刚入群并拉取服务器历史，返回 ${hist.count} 条（入群前老成员聊的 ${feeds.alice.length} 条机密完全不可见）！`,
  };
  addLog('ok', `POST /channel/subscriber_add (charlie) -> JoinSeq 水位生效，历史返回 ${hist.count} 条`);
  setNarrator('blue', `🎉 Charlie 已入群！虽然群里之前有 ${feeds.alice.length} 条消息，但内核 JoinSeq 水位严格保护了隐私：Charlie 看到 0 条旧记录，从现在起的新消息才会收到！`);
  syncUI();
}

async function kickCharlie(): Promise<void> {
  if (!session) return;
  const res = await apiFetch<{ status: PolicyStatus }>(`/groupguarddemo/api/sessions/${session.sessionId}/member`, {
    method: 'POST',
    auth: true,
    body: { actor: 'charlie', action: 'remove' },
  });
  policy = res.status;
  notices.charlie = { tone: 'err', text: 'Charlie 已被移出群聊！现在尝试发消息会被拦截（ReasonSubscriberNotExist=3）。' };
  addLog('warn', 'POST /channel/subscriber_remove (charlie)');
  setNarrator('warn', '🚪 Charlie 已被移出群聊，不再接收后续新消息且无法发言。');
  syncUI();
}

async function toggleAnnouncement(): Promise<void> {
  if (!session) return;
  const next = !policy.announcementMode;
  const res = await apiFetch<{ status: PolicyStatus }>(`/groupguarddemo/api/sessions/${session.sessionId}/announcement`, {
    method: 'POST',
    auth: true,
    body: { enabled: next },
  });
  policy = res.status;
  done.announce = true;
  addLog(next ? 'warn' : 'ok', next ? 'POST /channel/whitelist_add (alice) -> 开启公告模式' : 'POST /channel/whitelist_remove_all -> 关闭公告模式');
  setNarrator(
    next ? 'warn' : 'ok',
    next
      ? '📢 已开启公告模式（仅群主 Alice 在白名单中）！现在让 Bob 发消息会被拦截（code=13），但群主 Alice 依然可以发公告！'
      : '🔊 已关闭公告模式，所有正常群成员恢复自由发言。',
  );
  syncUI();
}

async function toggleSendBan(): Promise<void> {
  if (!session) return;
  const next = policy.sendBan === 1 ? 0 : 1;
  const res = await apiFetch<{ status: PolicyStatus }>(`/groupguarddemo/api/sessions/${session.sessionId}/send-ban`, {
    method: 'POST',
    auth: true,
    body: { sendBan: next },
  });
  policy = res.status;
  addLog(next === 1 ? 'err' : 'ok', `POST /channel/send_ban -> send_ban=${next} (v=${policy.sendBanVersion})`);
  setNarrator(
    next === 1 ? 'err' : 'ok',
    next === 1
      ? '🔇 已开启全群禁言（Channel Send Ban）！现在连群主 Alice 在内全员发言都会返回 code=25（ReasonSendBan）。'
      : '🔊 已解除全群禁言！',
  );
  syncUI();
}

async function toggleChannelBan(): Promise<void> {
  if (!session) return;
  const next = policy.channelBan === 1 ? 0 : 1;
  const res = await apiFetch<{ status: PolicyStatus }>(`/groupguarddemo/api/sessions/${session.sessionId}/channel-state`, {
    method: 'POST',
    auth: true,
    body: { ban: next },
  });
  policy = res.status;
  addLog(next === 1 ? 'err' : 'ok', `POST /channel/info -> ban=${next}`);
  setNarrator(
    next === 1 ? 'err' : 'ok',
    next === 1
      ? '⛔ 本群已被临时封禁（ban=1）！所有人发言立即返回 code=19（ReasonBan）。'
      : '✅ 已解封本群，恢复正常通信。',
  );
  syncUI();
}

async function toggleBobBlacklist(): Promise<void> {
  if (!session) return;
  const currentlyBlocked = policy.blacklist.includes(session.bob.uid);
  const next = !currentlyBlocked;
  const res = await apiFetch<{ status: PolicyStatus }>(`/groupguarddemo/api/sessions/${session.sessionId}/blacklist`, {
    method: 'POST',
    auth: true,
    body: { actor: 'bob', blocked: next },
  });
  policy = res.status;
  done.blacklist = true;
  notices.bob = next
    ? { tone: 'err', text: '🚫 Bob 已被加入本群黑名单！现在尝试发言会立即被拒（ReasonInBlacklist=4）。' }
    : { tone: '', text: '' };
  addLog(next ? 'err' : 'ok', next ? 'POST /channel/blacklist_add (bob)' : 'POST /channel/blacklist_remove (bob)');
  setNarrator(
    next ? 'err' : 'ok',
    next
      ? '🚫 已将 Bob 加入群黑名单！Bob 发消息会被立即拒绝（code=4），其他成员不受影响。'
      : '✅ 已将 Bob 移出群黑名单，Bob 立即恢复正常发言。',
  );
  syncUI();
}

async function clearBobHistory(): Promise<void> {
  if (!session) return;
  await apiFetch(`/groupguarddemo/api/sessions/${session.sessionId}/clear-history`, {
    method: 'POST',
    auth: true,
    body: { actor: 'bob' },
  });
  const hist = await syncMemberHistory('bob', true);
  notices.bob = {
    tone: 'blue',
    text: `🧹 已调用 /conversations/delete 推进 DeletedToSeq 水位！重新向服务器拉取历史仅返回 ${hist.count} 条，旧消息绝不会幽灵复活（Alice 仍保留完整记录）。`,
  };
  addLog('ok', `POST /conversations/delete (bob) -> DeletedToSeq 推进，重拉历史返回 ${hist.count} 条`);
  setNarrator('blue', '🧹 Bob 已清空本群会话记录！刷新/重连后服务器严格按 DeletedToSeq 水位过滤，已删消息不会复活，且不影响 Alice 的历史！');
  syncUI();
}

function teardown(): void {
  for (const k of ['alice', 'bob', 'charlie'] as const) {
    clients[k]?.close();
    clients[k] = null;
    statuses[k] = 'disconnected';
  }
}

async function startDemo(): Promise<void> {
  busy = true;
  setError('');
  teardown();
  if (session) {
    void apiFetch(`/groupguarddemo/api/sessions/${session.sessionId}`, { method: 'DELETE', auth: true }).catch(() => {});
  }
  session = null;
  feeds.alice = [];
  feeds.bob = [];
  feeds.charlie = [];
  notices.alice = { tone: '', text: '' };
  notices.bob = { tone: '', text: '' };
  notices.charlie = { tone: 'blue', text: 'Charlie 目前尚未入群。先让左边两人聊几句，再拉 Charlie 入群，验证他绝对看不到入群前的历史！' };
  logs = [];
  done.secret = false;
  done.join = false;
  done.announce = false;
  done.blacklist = false;
  setNarrator('', '正在创建演示群聊并接入群主 Alice 与老成员 Bob…');
  syncUI();

  try {
    session = await apiFetch<SessionBootstrap>('/groupguarddemo/api/sessions', { method: 'POST', body: {} });
    policy = await apiFetch<PolicyStatus>(`/groupguarddemo/api/sessions/${session.sessionId}/status`, { auth: true });
    await connectActor('alice');
    await connectActor('bob');
    setNarrator('', '👇 群主 Alice 与老成员 Bob 已在群内，新人 Charlie 尚未入群。依次点 ①→②→③→④ 体验历史隔离、公告白名单与拉黑管控：');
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
$('form-alice').onsubmit = (ev) => { ev.preventDefault(); void sendAs('alice'); };
$('form-bob').onsubmit = (ev) => { ev.preventDefault(); void sendAs('bob'); };
$('form-charlie').onsubmit = (ev) => { ev.preventDefault(); void sendAs('charlie'); };

$('btn-toggle-announce').onclick = () => void toggleAnnouncement();
$('btn-toggle-sendban').onclick = () => void toggleSendBan();
$('btn-toggle-ban').onclick = () => void toggleChannelBan();

$('btn-alice-sync').onclick = () => void syncMemberHistory('alice', true);
$('btn-bob-offline').onclick = () => disconnectActor('bob');
$('btn-bob-online').onclick = () => void connectActor('bob', true);
$('btn-bob-blacklist').onclick = () => void toggleBobBlacklist();
$('btn-bob-clear').onclick = () => void clearBobHistory();

$('btn-charlie-join').onclick = () => void joinCharlie();
$('btn-charlie-kick').onclick = () => void kickCharlie();
$('btn-charlie-sync').onclick = () => void syncMemberHistory('charlie', true);
$('btn-charlie-offline').onclick = () => disconnectActor('charlie');
$('btn-charlie-online').onclick = () => void connectActor('charlie', true);

$('q-secret').onclick = async () => {
  await sendAs('alice', '【入群前机密 #1】本季度核心架构与薪资评审方案');
  await sendAs('bob', '【入群前机密 #2】收到，新人入群前我们先把预算定下来');
  done.secret = true;
  setNarrator('ok', '🔒 老成员已发送 2 条入群前机密！现在点 ② 拉新人 Charlie 入群，看看他能不能看到这两条！');
  syncUI();
};
$('q-join').onclick = async () => {
  if (!policy.charlieJoined) {
    await joinCharlie();
    await sendAs('alice', '欢迎新同学 Charlie 入群！（这条入群后的消息 Charlie 可以看到）');
  } else {
    await sendAs('alice', `入群后的新通知 (${nowTime()})`);
  }
};
$('q-announce').onclick = async () => {
  if (!policy.announcementMode) await toggleAnnouncement();
  await sendAs('bob', '测试普通成员在公告模式下发言');
  await sendAs('alice', '【群主公告】只有白名单里的群主可以发言！');
};
$('q-blacklist').onclick = async () => {
  if (session && !policy.blacklist.includes(session.bob.uid)) {
    await toggleBobBlacklist();
  }
  await sendAs('bob', '已被拉黑，尝试发一条消息验证拦截');
};

void startDemo();
