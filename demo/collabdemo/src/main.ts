/// <reference types="vite/client" />
import '../../shared/home.css';
import './style.css';
import { demoHomeURL } from '../../shared/home';
import { CollabWSClient, decodeMessageText, type EventFrame, type RecvFrame } from './wsClient';

interface ActorInfo {
  uid: string;
  label: string;
  shortLabel: string;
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
}

interface CollabMessage {
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  fromUid: string;
  content: string;
  isEventCard: boolean;
  version: number;
  reactions: Record<string, number>;
  reactionsByUser: Record<string, string[]>;
  approval: { status: string; by: string } | null;
  replyCount: number;
  threadChannelId: string;
  recovered?: boolean;
}

interface ThreadReply {
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  fromUid: string;
  content: string;
}

interface LogEntry {
  time: string;
  tone: 'ok' | 'warn' | 'err' | 'blue' | 'info';
  text: string;
}

const app = document.getElementById('app')!;
const backendMeta = document.querySelector<HTMLMetaElement>('meta[name="wk-collab-backend"]')?.content;
const backendBase = backendMeta === 'same-origin' ? '' : (new URLSearchParams(location.search).get('backend') || '').replace(/\/+$/, '');
const homeHref = demoHomeURL(import.meta.env.DEV);

let session: SessionBootstrap | null = null;
let aliceClient: CollabWSClient | null = null;
let bobClient: CollabWSClient | null = null;
let aliceStatus: 'disconnected' | 'connecting' | 'connected' = 'disconnected';
let bobStatus: 'disconnected' | 'connecting' | 'connected' = 'disconnected';
let contentEpoch = '0';
let aliceUpdateCursor = '';
let bobUpdateCursor = '';

let aliceMessages: CollabMessage[] = [];
let bobMessages: CollabMessage[] = [];
let selectedMessageId = '';
let threadRepliesByRoot = new Map<string, ThreadReply[]>();
let conflictBanner = '';
let logs: LogEntry[] = [];
let busy = false;
const done = { post: false, edit: false, thread: false, react: false };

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

// Mount static shell & all <input> elements ONCE so WS events NEVER interrupt typing or IME.
app.innerHTML = `
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" href="${esc(homeHref)}"><span aria-hidden="true">←</span>返回首页</a>
        <div class="brand-pill"><span class="brand-badge">W</span>团队协同与消息演化</div>
        <span class="chip" id="top-status">连接中…</span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart">重新开始</button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text">正在为 Alice 与 Bob 建立团队协作群并开启消息修订实时推送…</p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-post">① 发需求公告</button>
        <button type="button" class="quick-btn" id="q-edit">② 原地修改公告（版本升级 &amp; 冲突保护）</button>
        <button type="button" class="quick-btn" id="q-thread">③ 开分支话题讨论（Thread）</button>
        <button type="button" class="quick-btn" id="q-react">④ 发实时审批卡（Event Lane 表情与确认）</button>
      </div>
    </section>

    <section class="stage-grid">
      <!-- Column 1: Alice Main Group -->
      <article class="stage-card" id="card-alice">
        <div class="card-head">
          <span class="card-title">💬 主群 · Alice（产品）</span>
          <span class="chip" id="status-alice">连接中…</span>
        </div>
        <div class="card-sub">点击任意消息可在右侧原地编辑或展开分支话题；点表情实时同步不刷屏</div>
        <div class="feed" id="feed-alice"><div class="empty-hint">点上方 ① 发需求公告，或在下方直接打字</div></div>
        <form class="compose" id="form-alice">
          <input class="text-input" id="input-alice" placeholder="以 Alice 身份发消息到主群…">
          <button class="btn btn-sm btn-primary" id="send-alice" type="submit">发送</button>
        </form>
      </article>

      <!-- Column 2: Bob Main Group (with offline/reconnect recovery) -->
      <article class="stage-card" id="card-bob">
        <div class="card-head">
          <span class="card-title">💬 主群 · Bob（研发）</span>
          <div style="display:flex;align-items:center;gap:6px">
            <span class="chip" id="status-bob">连接中…</span>
            <button type="button" class="btn btn-xs btn-warn hidden" id="btn-bob-offline">模拟离线</button>
            <button type="button" class="btn btn-xs btn-primary hidden" id="btn-bob-online">重新上线同步</button>
          </div>
        </div>
        <div class="card-sub">实时接收修订推送与表态事件；离线期间的修改与表态，上线后自动补齐</div>
        <div class="feed" id="feed-bob"><div class="empty-hint">等待消息…</div></div>
        <form class="compose" id="form-bob">
          <input class="text-input" id="input-bob" placeholder="以 Bob 身份发消息到主群…">
          <button class="btn btn-sm btn-primary" id="send-bob" type="submit">发送</button>
        </form>
      </article>

      <!-- Column 3: Inspector (Edit + Optimistic Lock Conflict + Derived Thread) -->
      <article class="stage-card inspector">
        <div class="card-head">
          <span class="card-title">🧵 话题讨论 &amp; 修订面板</span>
          <span class="chip blue" id="selected-badge">未选中消息</span>
        </div>

        <div class="edit-box">
          <div class="edit-box-title">
            <span>✏️ 原地修改选中消息（乐观锁防覆盖）</span>
            <span class="chip warn" id="edit-version-chip">v0</span>
          </div>
          <form class="compose" id="form-edit">
            <input class="text-input" id="input-edit" placeholder="选中一条消息后，在此修改内容…">
            <button class="btn btn-sm btn-primary" id="btn-apply-edit" type="submit">保存修改</button>
          </form>
          <div style="display:flex;gap:6px;flex-wrap:wrap">
            <button type="button" class="btn btn-xs btn-danger" id="btn-stale-conflict" disabled>⚡ 模拟旧版本并发冲突（409）</button>
            <button type="button" class="btn btn-xs btn-blue" id="btn-toggle-approve" disabled>✅ 标记为已确认</button>
          </div>
          <div class="conflict-banner hidden" id="conflict-banner"></div>
        </div>

        <div class="thread-box">
          <div class="edit-box-title">
            <span>💬 分支话题讨论（不刷屏主群）</span>
            <span class="chip blue mono" id="thread-id-chip">等待开启</span>
          </div>
          <div class="thread-feed" id="thread-feed">
            <div class="empty-hint">选中主群消息后，在下方回复即可自动派生 Thread 话题串</div>
          </div>
          <form class="compose" id="form-thread">
            <select class="text-input" id="thread-actor" style="flex:none;width:82px;padding:6px">
              <option value="bob">Bob</option>
              <option value="alice">Alice</option>
            </select>
            <input class="text-input" id="input-thread" placeholder="在分支话题里讨论细节…">
            <button class="btn btn-sm btn-primary" id="btn-thread-send" type="submit">回复</button>
          </form>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span>🛠️ 开发者视角 · /message/update、/channel/messageupdates、/message/event 与 Thread API 实录（点击展开）</span>
        <span class="chip" id="dev-log-count">0 条记录</span>
      </summary>
      <div class="drawer-body">
        <div class="dev-row">
          <span class="chip mono" id="dev-channel">Channel: -</span>
          <span class="chip mono" id="dev-epoch">X-WK-Content-Epoch: 0</span>
          <span class="chip mono" id="dev-cursor">Bob cursor: -</span>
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

function renderLogs(): void {
  $('dev-log-count').textContent = `${logs.length} 条记录`;
  const el = $('log-list');
  if (logs.length === 0) {
    el.innerHTML = '<div class="empty-hint">暂无协议记录</div>';
    return;
  }
  el.innerHTML = logs.map((l) => `<div class="log-row ${l.tone}"><span class="mono" style="color:var(--muted);margin-right:6px">${esc(l.time)}</span>${esc(l.text)}</div>`).join('');
}

async function apiFetch<T>(path: string, opts: { method?: string; body?: unknown; auth?: boolean; allow409?: boolean } = {}): Promise<T> {
  const headers: Record<string, string> = {};
  if (opts.body !== undefined) headers['Content-Type'] = 'application/json';
  if (opts.auth && session) headers.Authorization = `Bearer ${session.sessionToken}`;
  const res = await fetch(`${backendBase}${path}`, {
    method: opts.method || 'GET',
    headers,
    body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok && !(opts.allow409 && res.status === 409)) {
    throw new Error(data.error || `HTTP ${res.status}`);
  }
  return data as T;
}

function upsertMessage(list: CollabMessage[], incoming: CollabMessage): boolean {
  const idx = list.findIndex((m) =>
    (incoming.messageId && m.messageId === incoming.messageId)
    || (incoming.clientMsgNo && m.clientMsgNo === incoming.clientMsgNo)
    || (incoming.messageSeq > 0 && m.messageSeq === incoming.messageSeq),
  );
  if (idx >= 0) {
    const prev = list[idx];
    list[idx] = {
      ...prev,
      ...incoming,
      content: incoming.version >= prev.version ? incoming.content : prev.content,
      version: Math.max(prev.version, incoming.version),
      isEventCard: prev.isEventCard || incoming.isEventCard,
      reactions: Object.keys(incoming.reactions || {}).length > 0 ? incoming.reactions : prev.reactions,
      reactionsByUser: Object.keys(incoming.reactionsByUser || {}).length > 0 ? incoming.reactionsByUser : prev.reactionsByUser,
      approval: incoming.approval ?? prev.approval,
      replyCount: Math.max(prev.replyCount, incoming.replyCount),
      threadChannelId: incoming.threadChannelId || prev.threadChannelId,
    };
    return false;
  }
  list.push(incoming);
  list.sort((a, b) => a.messageSeq - b.messageSeq);
  if (list.length > 60) list.shift();
  return true;
}

function applySnapshotToList(list: CollabMessage[], clientMsgNo: string, eventKey: string, snapshot: Record<string, unknown>): void {
  const msg = list.find((m) => m.clientMsgNo === clientMsgNo);
  if (!msg) return;
  if (eventKey === 'reactions') {
    msg.reactions = (snapshot.counts as Record<string, number>) || {};
    msg.reactionsByUser = (snapshot.byUser as Record<string, string[]>) || {};
  } else if (eventKey === 'approval') {
    msg.approval = {
      status: String(snapshot.status || 'approved'),
      by: String(snapshot.by || ''),
    };
  }
}

function renderMessageList(containerId: string, list: CollabMessage[], actorKey: 'alice' | 'bob'): void {
  const el = $(containerId);
  if (list.length === 0) {
    el.innerHTML = `<div class="empty-hint">${actorKey === 'alice' ? '点上方 ① 发需求公告，或在下方直接打字' : '等待消息…'}</div>`;
    return;
  }
  const myUid = actorKey === 'alice' ? session?.alice.uid : session?.bob.uid;
  const myShort = actorKey === 'alice' ? 'Alice' : 'Bob';
  el.innerHTML = list.map((m) => {
    const isOwn = m.fromUid === myUid;
    const sender = m.fromUid === session?.alice.uid ? 'Alice（产品）' : 'Bob（研发）';
    const isSelected = m.messageId === selectedMessageId;
    const myReactions = m.reactionsByUser[myShort] || [];
    const thumbs = m.reactions['👍'] || 0;
    const party = m.reactions['🎉'] || 0;
    return `
      <div class="msg-card ${isOwn ? 'own' : ''} ${isSelected ? 'selected' : ''}" data-select-msg="${esc(m.messageId)}">
        <div class="msg-head">
          <span><strong>${esc(sender)}</strong> · #${m.messageSeq}${m.recovered ? ' · 上线补齐' : ''}</span>
          ${m.isEventCard ? '<span class="mini-pill thread">⚡ 实时事件卡</span>' : m.version > 0 ? `<span class="mini-pill edited">已编辑 v${m.version}</span>` : ''}
        </div>
        <div class="msg-body">${esc(m.content)}</div>
        <div class="badge-row">
          ${m.isEventCard ? `
            <button type="button" class="mini-pill ${myReactions.includes('👍') ? 'active' : ''}" data-react-msg="${esc(m.clientMsgNo)}" data-react-actor="${actorKey}" data-react-emoji="👍">👍${thumbs > 0 ? ` ${thumbs}` : ''}</button>
            <button type="button" class="mini-pill ${myReactions.includes('🎉') ? 'active' : ''}" data-react-msg="${esc(m.clientMsgNo)}" data-react-actor="${actorKey}" data-react-emoji="🎉">🎉${party > 0 ? ` ${party}` : ''}</button>
            ${m.approval?.status === 'approved' ? `<span class="mini-pill approved">✅ ${esc(m.approval.by)} 已确认</span>` : '<span class="mini-pill">⏳ 待确认</span>'}
          ` : ''}
          <button type="button" class="mini-pill thread" data-open-thread="${esc(m.messageId)}">💬 ${m.replyCount > 0 ? `${m.replyCount} 条讨论` : '开话题'}</button>
        </div>
      </div>
    `;
  }).join('');

  el.querySelectorAll<HTMLElement>('[data-select-msg]').forEach((card) => {
    card.onclick = () => {
      if (card.dataset.selectMsg) selectMessage(card.dataset.selectMsg);
    };
  });
  el.querySelectorAll<HTMLElement>('[data-open-thread]').forEach((btn) => {
    btn.onclick = (ev) => {
      ev.stopPropagation();
      if (btn.dataset.openThread) {
        selectMessage(btn.dataset.openThread);
        ($<HTMLInputElement>('input-thread')).focus();
      }
    };
  });
  el.querySelectorAll<HTMLElement>('[data-react-msg]').forEach((btn) => {
    btn.onclick = (ev) => {
      ev.stopPropagation();
      const cmn = btn.dataset.reactMsg;
      const actor = btn.dataset.reactActor as 'alice' | 'bob';
      const emoji = btn.dataset.reactEmoji || '👍';
      if (cmn) void toggleReaction(cmn, actor, emoji);
    };
  });
  el.scrollTop = el.scrollHeight;
}

function getSelectedMessage(): CollabMessage | undefined {
  return aliceMessages.find((m) => m.messageId === selectedMessageId)
    || bobMessages.find((m) => m.messageId === selectedMessageId);
}

function selectMessage(messageId: string, syncInput = true): void {
  selectedMessageId = messageId;
  conflictBanner = '';
  const msg = getSelectedMessage();
  if (msg && syncInput) {
    ($<HTMLInputElement>('input-edit')).value = msg.content;
  }
  if (msg?.threadChannelId) {
    void loadThreadHistory(msg.messageId, msg.threadChannelId);
  }
  syncUI();
}

function syncInspector(): void {
  const msg = getSelectedMessage();
  const hasMsg = Boolean(msg);
  const canEdit = Boolean(msg && !msg.isEventCard);
  const isEventCard = Boolean(msg && msg.isEventCard);
  $('selected-badge').textContent = msg ? (msg.isEventCard ? `事件卡 #${msg.messageSeq}` : `已选 #${msg.messageSeq}`) : '未选中消息';
  $('edit-version-chip').textContent = msg ? (msg.isEventCard ? 'Event Lane 轨道' : `当前版本 v${msg.version}`) : 'v0';
  ($<HTMLInputElement>('input-edit')).disabled = !canEdit;
  ($<HTMLInputElement>('input-edit')).placeholder = isEventCard ? '实时事件卡通过下方表情/确认按钮更新 Event Lane…' : '选中普通消息后，在此原地修改内容…';
  ($<HTMLButtonElement>('btn-apply-edit')).disabled = !canEdit;
  ($<HTMLButtonElement>('btn-stale-conflict')).disabled = !canEdit;
  ($<HTMLButtonElement>('btn-toggle-approve')).disabled = !isEventCard;
  ($<HTMLButtonElement>('btn-toggle-approve')).textContent = msg?.approval?.status === 'approved' ? '↩️ 撤销已确认' : '✅ 标记审批已确认';

  const cb = $('conflict-banner');
  cb.classList.toggle('hidden', !conflictBanner);
  cb.textContent = conflictBanner;

  const tid = msg?.threadChannelId || (msg && session ? `t1/2/${session.channelId}/${msg.messageId}` : '');
  $('thread-id-chip').textContent = msg ? `${msg.replyCount} 条回复` : '等待开启';
  ($<HTMLInputElement>('input-thread')).disabled = !hasMsg;
  ($<HTMLButtonElement>('btn-thread-send')).disabled = !hasMsg;

  const tFeed = $('thread-feed');
  if (!msg) {
    tFeed.innerHTML = '<div class="empty-hint">选中主群消息后，在下方回复即可自动派生 Thread 话题串</div>';
  } else {
    const replies = threadRepliesByRoot.get(msg.messageId) || [];
    if (replies.length === 0) {
      tFeed.innerHTML = `<div class="empty-hint">消息 #${msg.messageSeq} 还没有分支讨论，直接在下方发第一条回复（派生物理频道 <span class="mono">${esc(tid)}</span>）</div>`;
    } else {
      tFeed.innerHTML = replies.map((r) => {
        const isAlice = r.fromUid === session?.alice.uid;
        return `
          <div class="thread-item ${isAlice ? 'alice' : 'bob'}">
            <div class="thread-meta"><strong>${isAlice ? 'Alice（产品）' : 'Bob（研发）'}</strong> · Thread #${r.messageSeq}</div>
            <div>${esc(r.content)}</div>
          </div>
        `;
      }).join('');
      tFeed.scrollTop = tFeed.scrollHeight;
    }
  }
}

function syncUI(): void {
  const ready = aliceStatus === 'connected';
  $('top-status').className = ready ? 'chip ok' : 'chip';
  $('top-status').textContent = busy ? '准备中…' : ready ? (bobStatus === 'connected' ? '双人实时在线 ●' : 'Bob 离线模拟中') : '未连接';
  ($<HTMLButtonElement>('btn-restart')).disabled = busy;

  $('card-alice').className = `stage-card ${aliceStatus === 'connected' ? 'online' : ''}`;
  $('status-alice').className = aliceStatus === 'connected' ? 'chip ok' : 'chip';
  $('status-alice').textContent = aliceStatus === 'connected' ? '在线 ●' : '离线';
  ($<HTMLInputElement>('input-alice')).disabled = aliceStatus !== 'connected';
  ($<HTMLButtonElement>('send-alice')).disabled = aliceStatus !== 'connected';

  const bobOnline = bobStatus === 'connected';
  $('card-bob').className = `stage-card ${bobOnline ? 'online' : 'offline'}`;
  $('status-bob').className = bobOnline ? 'chip ok' : 'chip warn';
  $('status-bob').textContent = bobOnline ? '在线 ●' : '已离线';
  $('btn-bob-offline').classList.toggle('hidden', !bobOnline);
  $('btn-bob-online').classList.toggle('hidden', bobOnline);
  ($<HTMLInputElement>('input-bob')).disabled = !bobOnline;
  ($<HTMLButtonElement>('send-bob')).disabled = !bobOnline;

  $('q-post').classList.toggle('done', done.post);
  $('q-edit').classList.toggle('done', done.edit);
  $('q-thread').classList.toggle('done', done.thread);
  $('q-react').classList.toggle('done', done.react);

  if (session) {
    $('dev-channel').textContent = `Channel: ${session.channelId}`;
    $('dev-epoch').textContent = `X-WK-Content-Epoch: ${contentEpoch}`;
    $('dev-cursor').textContent = `Bob cursor: ${bobUpdateCursor ? bobUpdateCursor.slice(0, 14) + '…' : '未初始化'}`;
  }

  renderMessageList('feed-alice', aliceMessages, 'alice');
  renderMessageList('feed-bob', bobMessages, 'bob');
  syncInspector();
}

async function pullUpdatesFor(actor: 'alice' | 'bob'): Promise<number> {
  if (!session) return 0;
  const cursor = actor === 'alice' ? aliceUpdateCursor : bobUpdateCursor;
  try {
    const res = await apiFetch<{
      contentEpoch: string;
      updates: Array<{ messageId: string; messageSeq: number; clientMsgNo: string; fromUid: string; version: number; content: string }>;
      nextUpdateCursor: string;
    }>(`/collabdemo/api/sessions/${session.sessionId}/updates`, {
      method: 'POST',
      auth: true,
      body: { actor, updateCursor: cursor },
    });
    if (res.contentEpoch) contentEpoch = res.contentEpoch;
    if (res.nextUpdateCursor) {
      if (actor === 'alice') aliceUpdateCursor = res.nextUpdateCursor;
      else bobUpdateCursor = res.nextUpdateCursor;
    }
    const target = actor === 'alice' ? aliceMessages : bobMessages;
    let applied = 0;
    for (const u of res.updates || []) {
      const msg = target.find((m) => m.messageId === u.messageId || m.messageSeq === u.messageSeq);
      if (msg && u.version >= msg.version) {
        msg.content = u.content;
        msg.version = u.version;
        applied += 1;
      }
    }
    if (applied > 0) {
      addLog('blue', `[${actor === 'alice' ? 'Alice' : 'Bob'}] POST /channel/messageupdates 增量同步 ${applied} 条修订`);
    }
    syncUI();
    return applied;
  } catch {
    return 0;
  }
}

async function refreshThreadSummaries(actor: 'alice' | 'bob' = 'alice'): Promise<void> {
  if (!session) return;
  const list = actor === 'alice' ? aliceMessages : bobMessages;
  const rootIds = list.map((m) => m.messageId).filter((id) => /^\d+$/.test(id) && id !== '0');
  if (rootIds.length === 0) return;
  try {
    const res = await apiFetch<{
      summaries: Array<{ rootMessageId: string; threadChannelId: string; replyCount: number }>;
    }>(`/collabdemo/api/sessions/${session.sessionId}/thread-summaries`, {
      method: 'POST',
      auth: true,
      body: { actor, rootMessageIds: rootIds },
    });
    for (const s of res.summaries || []) {
      for (const target of [aliceMessages, ...(bobStatus === 'connected' ? [bobMessages] : [])]) {
        const msg = target.find((m) => m.messageId === s.rootMessageId);
        if (msg) {
          msg.replyCount = s.replyCount;
          if (s.threadChannelId) msg.threadChannelId = s.threadChannelId;
        }
      }
    }
    syncUI();
  } catch {}
}

async function loadThreadHistory(rootMessageId: string, threadChannelId: string): Promise<void> {
  if (!session || !threadChannelId) return;
  try {
    const res = await apiFetch<{ messages: ThreadReply[] }>(
      `/collabdemo/api/sessions/${session.sessionId}/thread-history?actor=alice&threadChannelId=${encodeURIComponent(threadChannelId)}`,
      { auth: true },
    );
    threadRepliesByRoot.set(rootMessageId, res.messages || []);
    syncUI();
  } catch {}
}

async function syncBobFullState(): Promise<{ msgsAdded: number; editsSynced: number }> {
  if (!session) return { msgsAdded: 0, editsSynced: 0 };
  const hist = await apiFetch<{
    contentEpoch: string;
    messages: Array<{
      messageId: string;
      messageSeq: number;
      clientMsgNo: string;
      fromUid: string;
      content: string;
      isEventCard: boolean;
      version: number;
      reactions: Record<string, number>;
      reactionsByUser: Record<string, string[]>;
      approval: { status: string; by: string } | null;
    }>;
  }>(`/collabdemo/api/sessions/${session.sessionId}/history?actor=bob`, { auth: true });
  if (hist.contentEpoch) contentEpoch = hist.contentEpoch;
  let msgsAdded = 0;
  let editsSynced = 0;
  for (const m of hist.messages || []) {
    const existing = bobMessages.find((x) => x.messageId === m.messageId);
    if (existing && m.version > existing.version) editsSynced += 1;
    const added = upsertMessage(bobMessages, {
      messageId: m.messageId,
      messageSeq: m.messageSeq,
      clientMsgNo: m.clientMsgNo,
      fromUid: m.fromUid,
      content: m.content,
      isEventCard: Boolean(m.isEventCard),
      version: m.version,
      reactions: m.reactions || {},
      reactionsByUser: m.reactionsByUser || {},
      approval: m.approval || null,
      replyCount: existing?.replyCount || 0,
      threadChannelId: existing?.threadChannelId || '',
      recovered: !existing,
    });
    if (added) msgsAdded += 1;
  }
  await refreshThreadSummaries('bob');
  await pullUpdatesFor('bob');
  syncUI();
  return { msgsAdded, editsSynced };
}

function handleWSRecv(actor: 'alice' | 'bob', frame: RecvFrame): void {
  if (!session) return;
  const text = decodeMessageText(frame.payload);
  if (frame.channelType === 13 && frame.channelId.startsWith('t1/2/')) {
    const rootId = frame.channelId.split('/').pop() || '';
    if (rootId) {
      const list = threadRepliesByRoot.get(rootId) || [];
      if (!list.some((r) => r.messageId === String(frame.messageId) || r.clientMsgNo === frame.clientMsgNo)) {
        list.push({
          messageId: String(frame.messageId || ''),
          messageSeq: Number(frame.messageSeq || 0),
          clientMsgNo: String(frame.clientMsgNo || ''),
          fromUid: String(frame.fromUid || ''),
          content: text,
        });
        list.sort((a, b) => a.messageSeq - b.messageSeq);
        threadRepliesByRoot.set(rootId, list);
      }
      const target = actor === 'alice' ? aliceMessages : bobMessages;
      const root = target.find((m) => m.messageId === rootId);
      if (root) {
        root.replyCount = list.length;
        root.threadChannelId = frame.channelId;
      }
      syncUI();
    }
    return;
  }
  const target = actor === 'alice' ? aliceMessages : bobMessages;
  const isEventCard = Boolean(
    frame.clientMsgNo?.startsWith('evcard-')
    || (frame.payload && typeof frame.payload === 'object' && (frame.payload as Record<string, unknown>).cardKind === 'event_lane'),
  );
  upsertMessage(target, {
    messageId: String(frame.messageId || ''),
    messageSeq: Number(frame.messageSeq || 0),
    clientMsgNo: String(frame.clientMsgNo || ''),
    fromUid: String(frame.fromUid || ''),
    content: text,
    isEventCard,
    version: 0,
    reactions: {},
    reactionsByUser: {},
    approval: null,
    replyCount: 0,
    threadChannelId: '',
  });
  if (!selectedMessageId && frame.messageId) {
    selectedMessageId = String(frame.messageId);
    ($<HTMLInputElement>('input-edit')).value = text;
  }
  syncUI();
}

function handleWSEvent(actor: 'alice' | 'bob', frame: EventFrame): void {
  const label = actor === 'alice' ? 'Alice' : 'Bob';
  if (frame.type === 'message_updates.ready') {
    addLog('ok', `[${label}] WS 握手完成：message_updates.ready (已开启实时修订提示)`);
    return;
  }
  if (frame.type === 'message_updated') {
    addLog('blue', `[${label}] 收到 WS 事件 message_updated (msg=${frame.data?.message_id}, v=${frame.data?.version})`);
    void pullUpdatesFor(actor);
    return;
  }
  if (frame.type === 'stream.snapshot' && frame.data) {
    const cmn = String(frame.data.client_msg_no || '');
    const key = String(frame.data.event_key || '');
    const payload = (frame.data.payload || {}) as Record<string, unknown>;
    if (cmn && key) {
      applySnapshotToList(actor === 'alice' ? aliceMessages : bobMessages, cmn, key, payload);
      addLog('ok', `[${label}] 收到 WS 事件 stream.snapshot (lane=${key})`);
      syncUI();
    }
  }
}

async function connectActor(actor: 'alice' | 'bob', syncAfter = false): Promise<void> {
  if (!session) return;
  const info = actor === 'alice' ? session.alice : session.bob;
  if (actor === 'alice') {
    aliceClient?.close();
    aliceClient = null;
  } else {
    bobClient?.close();
    bobClient = null;
  }
  const client = new CollabWSClient({
    wsUrl: session.wsUrl,
    uid: info.uid,
    token: info.token,
    deviceId: info.deviceId,
    deviceFlag: info.deviceFlag,
    onStatus: (st) => {
      if (actor === 'alice') aliceStatus = st;
      else bobStatus = st;
      syncUI();
    },
    onRecv: (frame) => handleWSRecv(actor, frame),
    onEvent: (frame) => handleWSEvent(actor, frame),
  });
  if (actor === 'alice') aliceClient = client;
  else bobClient = client;
  await client.connect();
  if (actor === 'bob' && syncAfter) {
    const { msgsAdded, editsSynced } = await syncBobFullState();
    setNarrator('ok', `✅ Bob 重新上线完成！自动从服务器补齐 ${msgsAdded} 条离线消息，并同步最新修订版本（${editsSynced} 处）与全部表态/话题数。`);
  }
}

function disconnectBob(): void {
  bobClient?.close();
  bobClient = null;
  bobStatus = 'disconnected';
  setNarrator('warn', '🌙 Bob 已离线。现在让 Alice 修改消息、点表情或发话题回复，再点 Bob 右上角「重新上线同步」验证离线恢复！');
  addLog('warn', '[Bob] 主动断网（模拟离线）');
  syncUI();
}

async function sendMain(actor: 'alice' | 'bob', overrideText?: string): Promise<CollabMessage | null> {
  if (!session) return null;
  const client = actor === 'alice' ? aliceClient : bobClient;
  const status = actor === 'alice' ? aliceStatus : bobStatus;
  if (!client || status !== 'connected') return null;
  const input = $<HTMLInputElement>(actor === 'alice' ? 'input-alice' : 'input-bob');
  const text = (overrideText ?? input.value).trim();
  if (!text) return null;
  if (overrideText === undefined) input.value = '';
  setError('');
  const ack = await client.send(session.channelId, 2, text);
  if (ack.accepted) {
    const msg: CollabMessage = {
      messageId: ack.messageId,
      messageSeq: ack.messageSeq,
      clientMsgNo: ack.clientMsgNo,
      fromUid: actor === 'alice' ? session.alice.uid : session.bob.uid,
      content: text,
      isEventCard: false,
      version: 0,
      reactions: {},
      reactionsByUser: {},
      approval: null,
      replyCount: 0,
      threadChannelId: '',
    };
    upsertMessage(actor === 'alice' ? aliceMessages : bobMessages, msg);
    selectedMessageId = ack.messageId;
    ($<HTMLInputElement>('input-edit')).value = text;
    done.post = true;
    addLog('ok', `[${actor === 'alice' ? 'Alice' : 'Bob'}] 发送主群消息 #${ack.messageSeq} (id=${ack.messageId})`);
    setNarrator('ok', '📨 公告已发到主群！现在点 ② 原地修改公告，或直接在右侧修改内容并体验 409 并发冲突保护。');
    syncUI();
    return msg;
  }
  return null;
}

async function editSelected(overrideText?: string, forceStaleVersion?: number): Promise<void> {
  if (!session) return;
  const msg = getSelectedMessage();
  if (!msg) return;
  const input = $<HTMLInputElement>('input-edit');
  const newText = (overrideText ?? input.value).trim();
  if (!newText) return;
  setError('');
  conflictBanner = '';

  const expectedVersion = forceStaleVersion !== undefined ? String(forceStaleVersion) : String(msg.version);
  const res = await apiFetch<{
    ok: boolean;
    status: number;
    code?: string;
    message?: string;
    data?: { version?: string };
  }>(`/collabdemo/api/sessions/${session.sessionId}/update`, {
    method: 'POST',
    auth: true,
    allow409: true,
    body: {
      actor: 'alice',
      messageId: msg.messageId,
      expectedVersion,
      expectedContentEpoch: contentEpoch,
      content: newText,
    },
  });

  if (res.status === 409 || !res.ok) {
    conflictBanner = res.message || `409 ${res.code || 'version_conflict'}：旧版本提交被内核拒绝！`;
    addLog('err', `POST /message/update (expected_version=${expectedVersion}) -> HTTP 409 ${res.code || 'version_conflict'}`);
    setNarrator('err', '🛡️ 并发冲突拦截成功！因为携带了过期的 expected_version，WuKongIM 返回 409 version_conflict，保护了最新内容不被误覆盖。');
    syncUI();
    return;
  }

  const nextVer = Number(res.data?.version || msg.version + 1);
  msg.content = newText;
  msg.version = nextVer;
  input.value = newText;
  done.edit = true;
  addLog('ok', `POST /message/update (id=${msg.messageId}, v${expectedVersion} -> v${nextVer}) -> 200 OK`);
  await pullUpdatesFor('alice');
  if (bobStatus === 'connected') {
    await pullUpdatesFor('bob');
    setNarrator('blue', `✏️ 消息 #${msg.messageSeq} 已原地升级为 v${nextVer}！Bob 已通过 /channel/messageupdates 增量游标同步最新内容，试试点「模拟旧版本并发冲突」体验 409 乐观锁。`);
  } else {
    setNarrator('blue', `✏️ 消息 #${msg.messageSeq} 已原地升级为 v${nextVer}！Bob 当前离线，稍后点 Bob 的「重新上线同步」即可拉取最新修订版本。`);
  }
  syncUI();
}

async function toggleReaction(clientMsgNo: string, actor: 'alice' | 'bob', emoji: string): Promise<void> {
  if (!session) return;
  try {
    const res = await apiFetch<{ snapshot: Record<string, unknown> }>(
      `/collabdemo/api/sessions/${session.sessionId}/reaction`,
      { method: 'POST', auth: true, body: { actor, clientMsgNo, emoji } },
    );
    applySnapshotToList(aliceMessages, clientMsgNo, 'reactions', res.snapshot);
    if (bobStatus === 'connected') {
      applySnapshotToList(bobMessages, clientMsgNo, 'reactions', res.snapshot);
    }
    done.react = true;
    addLog('ok', `POST /message/event (lane=reactions, stream.snapshot) -> ${actor} 切换 ${emoji}`);
    setNarrator('ok', `✨ ${actor === 'alice' ? 'Alice' : 'Bob'} 用事件轨追加了 ${emoji} 表态！直接挂在原消息下，完全不刷屏主群。`);
    syncUI();
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
}

async function toggleApproval(): Promise<void> {
  if (!session) return;
  const msg = getSelectedMessage();
  if (!msg) return;
  const nextStatus = msg.approval?.status === 'approved' ? 'pending' : 'approved';
  try {
    const res = await apiFetch<{ snapshot: Record<string, unknown> }>(
      `/collabdemo/api/sessions/${session.sessionId}/approval`,
      { method: 'POST', auth: true, body: { actor: 'bob', clientMsgNo: msg.clientMsgNo, status: nextStatus } },
    );
    applySnapshotToList(aliceMessages, msg.clientMsgNo, 'approval', res.snapshot);
    if (bobStatus === 'connected') {
      applySnapshotToList(bobMessages, msg.clientMsgNo, 'approval', res.snapshot);
    }
    done.react = true;
    addLog('ok', `POST /message/event (lane=approval, stream.snapshot) -> status=${nextStatus}`);
    setNarrator('ok', nextStatus === 'approved' ? '✅ Bob 已通过事件轨把该公告标记为「已确认」（离线重连可完整恢复）。' : '↩️ 已撤销该消息的确认状态。');
    syncUI();
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
}

async function sendThreadReply(overrideActor?: 'alice' | 'bob', overrideText?: string): Promise<void> {
  if (!session) return;
  const msg = getSelectedMessage();
  if (!msg) return;
  const actor = overrideActor || (($<HTMLSelectElement>('thread-actor')).value as 'alice' | 'bob');
  const input = $<HTMLInputElement>('input-thread');
  const content = (overrideText ?? input.value).trim();
  if (!content) return;
  if (overrideText === undefined) input.value = '';
  try {
    const res = await apiFetch<{
      ok: boolean;
      messageId: string;
      messageSeq: number;
      clientMsgNo: string;
      threadChannelId: string;
      fromUid: string;
    }>(`/collabdemo/api/sessions/${session.sessionId}/thread-send`, {
      method: 'POST',
      auth: true,
      body: { actor, rootMessageId: msg.messageId, content },
    });
    if (res.threadChannelId) msg.threadChannelId = res.threadChannelId;
    const replies = threadRepliesByRoot.get(msg.messageId) || [];
    if (!replies.some((r) => r.clientMsgNo === res.clientMsgNo)) {
      replies.push({
        messageId: res.messageId,
        messageSeq: res.messageSeq,
        clientMsgNo: res.clientMsgNo,
        fromUid: res.fromUid,
        content,
      });
      threadRepliesByRoot.set(msg.messageId, replies);
    }
    done.thread = true;
    addLog('blue', `POST /message/send (thread_root=${msg.messageId}) -> ${res.threadChannelId} #${res.messageSeq}`);
    await refreshThreadSummaries('alice');
    setNarrator('blue', `🧵 已在分支话题 ${res.threadChannelId} 回复！主群保持清爽，仅原消息下的「讨论数」自动 +1。`);
    syncUI();
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
}

function teardown(): void {
  aliceClient?.close();
  aliceClient = null;
  bobClient?.close();
  bobClient = null;
  aliceStatus = 'disconnected';
  bobStatus = 'disconnected';
}

async function startDemo(): Promise<void> {
  busy = true;
  setError('');
  teardown();
  if (session) {
    void apiFetch(`/collabdemo/api/sessions/${session.sessionId}`, { method: 'DELETE', auth: true }).catch(() => {});
  }
  session = null;
  aliceMessages = [];
  bobMessages = [];
  selectedMessageId = '';
  threadRepliesByRoot.clear();
  conflictBanner = '';
  contentEpoch = '0';
  aliceUpdateCursor = '';
  bobUpdateCursor = '';
  logs = [];
  done.post = false;
  done.edit = false;
  done.thread = false;
  done.react = false;
  ($<HTMLInputElement>('input-edit')).value = '';
  setNarrator('', '正在为 Alice 与 Bob 建立团队协作群并开启消息修订实时推送…');
  syncUI();

  try {
    session = await apiFetch<SessionBootstrap>('/collabdemo/api/sessions', { method: 'POST', body: {} });
    await connectActor('alice');
    await connectActor('bob');
    // Initialize baseline content epoch and update cursors cleanly.
    const hist = await apiFetch<{ contentEpoch: string }>(`/collabdemo/api/sessions/${session.sessionId}/history?actor=alice`, { auth: true });
    if (hist.contentEpoch) contentEpoch = hist.contentEpoch;
    await pullUpdatesFor('alice');
    await pullUpdatesFor('bob');
    setNarrator('', '👇 团队协作群已就绪！按 ①→②→③→④ 依次点击体验：发公告、乐观锁编辑、开话题讨论、表情表态与离线恢复：');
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
$('form-alice').onsubmit = (ev) => { ev.preventDefault(); void sendMain('alice'); };
$('form-bob').onsubmit = (ev) => { ev.preventDefault(); void sendMain('bob'); };
$('btn-bob-offline').onclick = () => disconnectBob();
$('btn-bob-online').onclick = () => void connectActor('bob', true);

$('form-edit').onsubmit = (ev) => { ev.preventDefault(); void editSelected(); };
$('btn-stale-conflict').onclick = () => {
  const msg = getSelectedMessage();
  if (!msg) return;
  const stale = msg.version > 0 ? msg.version - 1 : 99;
  void editSelected(`【过期草稿】试图用旧版本 v${stale} 覆盖当前内容`, stale);
};
$('btn-toggle-approve').onclick = () => void toggleApproval();
$('form-thread').onsubmit = (ev) => { ev.preventDefault(); void sendThreadReply(); };

async function sendEventCard(content?: string): Promise<CollabMessage | null> {
  if (!session) return null;
  const res = await apiFetch<{
    ok: boolean;
    messageId: string;
    messageSeq: number;
    clientMsgNo: string;
    fromUid: string;
    content: string;
  }>(`/collabdemo/api/sessions/${session.sessionId}/event-card`, {
    method: 'POST',
    auth: true,
    body: { actor: 'alice', content },
  });
  if (!res.ok) return null;
  const card: CollabMessage = {
    messageId: res.messageId,
    messageSeq: res.messageSeq,
    clientMsgNo: res.clientMsgNo,
    fromUid: res.fromUid,
    content: res.content,
    isEventCard: true,
    version: 0,
    reactions: {},
    reactionsByUser: {},
    approval: null,
    replyCount: 0,
    threadChannelId: '',
  };
  upsertMessage(aliceMessages, card);
  if (bobStatus === 'connected') upsertMessage(bobMessages, { ...card });
  selectedMessageId = res.messageId;
  addLog('blue', `POST /message/send (setting=2 Event Lane Card) -> #${res.messageSeq} (${res.clientMsgNo})`);
  syncUI();
  return card;
}

$('q-post').onclick = () => void sendMain('alice', '【发布公告】v3.4 计划本周五 18:00 上线，请研发确认灰度清单');
$('q-edit').onclick = async () => {
  let msg = aliceMessages.find((m) => !m.isEventCard);
  if (!msg) {
    msg = (await sendMain('alice', '【发布公告】v3.4 计划本周五 18:00 上线，请研发确认灰度清单')) || undefined;
  }
  if (!msg) return;
  selectMessage(msg.messageId);
  if (msg.version === 0) {
    await editSelected('【发布公告 · 已修订】v3.4 调整为周四 20:00 灰度发布（已同步 QA）');
  } else {
    // Demonstrate real 409 optimistic-lock conflict on second click!
    await editSelected('【旧草稿覆盖尝试】试图用 v0 覆盖已升级的公告', 0);
  }
};
$('q-thread').onclick = async () => {
  let msg: CollabMessage | undefined = aliceMessages.find((m) => !m.isEventCard) || aliceMessages[0];
  if (!msg) {
    msg = (await sendMain('alice', '【发布公告】v3.4 计划本周五 18:00 上线，请研发确认灰度清单')) || undefined;
  }
  if (!msg) return;
  selectMessage(msg.messageId);
  const existing = threadRepliesByRoot.get(msg.messageId) || [];
  if (existing.length === 0) {
    await sendThreadReply('bob', '收到！我先跑一轮灰度回滚预案，15 分钟后贴结果');
  } else {
    await sendThreadReply('alice', '辛苦！验证完直接去实时审批卡点一下「确认」即可');
  }
};
$('q-react').onclick = async () => {
  let card = aliceMessages.find((m) => m.isEventCard);
  if (!card) {
    card = (await sendEventCard()) || undefined;
  }
  if (!card) return;
  selectMessage(card.messageId, false);
  await toggleReaction(card.clientMsgNo, 'bob', '👍');
  await toggleApproval();
};

// Auto-start immediately.
void startDemo();
