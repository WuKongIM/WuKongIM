import '../../shared/home.css';
import './style.css';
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
import { t, type CollabI18nKey } from './i18n';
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
  lang?: string;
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
  ts: number;
  tone: 'ok' | 'warn' | 'err' | 'blue' | 'info';
  key: CollabI18nKey;
  params?: Record<string, string | number>;
}

type NarratorTone = '' | 'ok' | 'warn' | 'err' | 'blue';
interface NarratorState {
  tone: NarratorTone;
  key: CollabI18nKey;
  params?: Record<string, string | number>;
}

type MessageState =
  | { key: CollabI18nKey; params?: Record<string, string | number> }
  | { raw: string }
  | null;

initDemoLocale();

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
let narratorState: NarratorState = { tone: '', key: 'narratorStarting' };
let errorState: MessageState = null;
let conflictState: MessageState = null;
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

function formatTime(ts: number): string {
  try {
    return new Date(ts).toLocaleTimeString(getDemoLocale(), { hour12: false });
  } catch {
    return new Date(ts).toLocaleTimeString('en', { hour12: false });
  }
}

function resolveMessageState(state: MessageState): string {
  if (!state) return '';
  if ('raw' in state) return state.raw;
  return t(state.key, state.params);
}

// Mount static shell & all <input> elements ONCE so WS events & locale switches NEVER interrupt typing or IME.
app.innerHTML = `
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" data-demo-home href="${esc(homeHref)}"><span aria-hidden="true">←</span><span id="txt-back-home"></span></a>
        ${renderLanguageSwitcherHTML('collab-lang-select')}
        <div class="brand-pill"><span class="brand-badge">W</span><span id="txt-brand-title"></span></div>
        <span class="chip" id="top-status"></span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart"></button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text"></p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-post"></button>
        <button type="button" class="quick-btn" id="q-edit"></button>
        <button type="button" class="quick-btn" id="q-thread"></button>
        <button type="button" class="quick-btn" id="q-react"></button>
      </div>
    </section>

    <section class="stage-grid">
      <!-- Column 1: Alice Main Group -->
      <article class="stage-card" id="card-alice">
        <div class="card-head">
          <span class="card-title" id="title-alice"></span>
          <span class="chip" id="status-alice"></span>
        </div>
        <div class="card-sub" id="sub-alice"></div>
        <div class="feed" id="feed-alice"></div>
        <form class="compose" id="form-alice">
          <input class="text-input" id="input-alice">
          <button class="btn btn-sm btn-primary" id="send-alice" type="submit"></button>
        </form>
      </article>

      <!-- Column 2: Bob Main Group (with offline/reconnect recovery) -->
      <article class="stage-card" id="card-bob">
        <div class="card-head">
          <span class="card-title" id="title-bob"></span>
          <div class="card-head-actions">
            <span class="chip" id="status-bob"></span>
            <button type="button" class="btn btn-xs btn-warn hidden" id="btn-bob-offline"></button>
            <button type="button" class="btn btn-xs btn-primary hidden" id="btn-bob-online"></button>
          </div>
        </div>
        <div class="card-sub" id="sub-bob"></div>
        <div class="feed" id="feed-bob"></div>
        <form class="compose" id="form-bob">
          <input class="text-input" id="input-bob">
          <button class="btn btn-sm btn-primary" id="send-bob" type="submit"></button>
        </form>
      </article>

      <!-- Column 3: Inspector (Edit + Optimistic Lock Conflict + Derived Thread) -->
      <article class="stage-card inspector">
        <div class="card-head">
          <span class="card-title" id="title-inspector"></span>
          <span class="chip blue" id="selected-badge"></span>
        </div>

        <div class="edit-box">
          <div class="edit-box-title">
            <span id="title-edit-box"></span>
            <span class="chip warn" id="edit-version-chip"></span>
          </div>
          <form class="compose" id="form-edit">
            <input class="text-input" id="input-edit">
            <button class="btn btn-sm btn-primary" id="btn-apply-edit" type="submit"></button>
          </form>
          <div class="edit-actions">
            <button type="button" class="btn btn-xs btn-danger" id="btn-stale-conflict" disabled></button>
            <button type="button" class="btn btn-xs btn-blue" id="btn-toggle-approve" disabled></button>
          </div>
          <div class="conflict-banner hidden" id="conflict-banner"></div>
        </div>

        <div class="thread-box">
          <div class="edit-box-title">
            <span id="title-thread-box"></span>
            <span class="chip blue mono" id="thread-id-chip"></span>
          </div>
          <div class="thread-feed" id="thread-feed"></div>
          <form class="compose" id="form-thread">
            <select class="text-input actor-select" id="thread-actor">
              <option value="bob">Bob</option>
              <option value="alice">Alice</option>
            </select>
            <input class="text-input" id="input-thread">
            <button class="btn btn-sm btn-primary" id="btn-thread-send" type="submit"></button>
          </form>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span id="title-dev-drawer"></span>
        <span class="chip" id="dev-log-count"></span>
      </summary>
      <div class="drawer-body">
        <div class="dev-row">
          <span class="chip mono" id="dev-channel"></span>
          <span class="chip mono" id="dev-epoch"></span>
          <span class="chip mono" id="dev-cursor"></span>
        </div>
        <div class="log-list" id="log-list"></div>
      </div>
    </details>
  </div>
`;

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;

bindLanguageSwitcher(app);

function applyStaticTexts(): void {
  document.title = t('pageTitle');
  const langSelect = document.querySelector<HTMLSelectElement>('select[data-demo-lang-select]');
  if (langSelect) {
    const active = getDemoLocale();
    langSelect.value = active;
    langSelect.setAttribute('aria-label', LANGUAGE_SWITCHER_ARIA[active]);
  }

  $('txt-back-home').textContent = t('backToHome');
  $('txt-brand-title').textContent = t('brandTitle');
  $('btn-restart').textContent = t('btnRestart');

  $('q-post').textContent = t('quickPost');
  $('q-edit').textContent = t('quickEdit');
  $('q-thread').textContent = t('quickThread');
  $('q-react').textContent = t('quickReact');

  $('title-alice').textContent = t('cardTitleAlice');
  $('sub-alice').textContent = t('cardSubAlice');
  ($<HTMLInputElement>('input-alice')).placeholder = t('placeholderAlice');
  ($<HTMLInputElement>('input-alice')).setAttribute('aria-label', t('ariaAliceInput'));
  $('send-alice').textContent = t('btnSend');

  $('title-bob').textContent = t('cardTitleBob');
  $('sub-bob').textContent = t('cardSubBob');
  $('btn-bob-offline').textContent = t('btnBobOffline');
  $('btn-bob-online').textContent = t('btnBobOnline');
  ($<HTMLInputElement>('input-bob')).placeholder = t('placeholderBob');
  ($<HTMLInputElement>('input-bob')).setAttribute('aria-label', t('ariaBobInput'));
  $('send-bob').textContent = t('btnSend');

  $('title-inspector').textContent = t('cardTitleInspector');
  $('title-edit-box').textContent = t('editBoxTitle');
  ($<HTMLInputElement>('input-edit')).setAttribute('aria-label', t('ariaEditInput'));
  $('btn-apply-edit').textContent = t('btnSaveEdit');
  $('btn-stale-conflict').textContent = t('btnStaleConflict');

  $('title-thread-box').textContent = t('threadBoxTitle');
  ($<HTMLSelectElement>('thread-actor')).setAttribute('aria-label', t('ariaThreadActor'));
  ($<HTMLInputElement>('input-thread')).placeholder = t('placeholderThread');
  ($<HTMLInputElement>('input-thread')).setAttribute('aria-label', t('ariaThreadInput'));
  $('btn-thread-send').textContent = t('btnReply');

  $('title-dev-drawer').textContent = t('devDrawerTitle');
}

function renderNarrator(): void {
  const el = $('narrator-text');
  el.className = `narrator-text ${narratorState.tone}`;
  el.textContent = t(narratorState.key, narratorState.params);
}

function setNarrator(tone: NarratorTone, key: CollabI18nKey, params?: Record<string, string | number>): void {
  narratorState = { tone, key, params };
  renderNarrator();
}

function renderError(): void {
  const el = $('error-bar');
  const msg = resolveMessageState(errorState);
  el.classList.toggle('hidden', !msg);
  el.textContent = msg;
}

function setError(next: MessageState | string): void {
  if (!next) errorState = null;
  else if (typeof next === 'string') errorState = { raw: next };
  else errorState = next;
  renderError();
}

function addLog(tone: LogEntry['tone'], key: CollabI18nKey, params?: Record<string, string | number>): void {
  logs.unshift({ ts: Date.now(), tone, key, params });
  if (logs.length > 60) logs.length = 60;
  renderLogs();
}

function renderLogs(): void {
  $('dev-log-count').textContent = t('devLogCount', { count: logs.length });
  const el = $('log-list');
  if (logs.length === 0) {
    el.innerHTML = `<div class="empty-hint">${esc(t('devLogsEmpty'))}</div>`;
    return;
  }
  el.innerHTML = logs.map((l) => (
    `<div class="log-row ${l.tone}"><span class="mono" style="color:var(--muted);margin-right:6px">${esc(formatTime(l.ts))}</span>${esc(t(l.key, l.params))}</div>`
  )).join('');
}

async function apiFetch<T>(path: string, opts: { method?: string; body?: unknown; auth?: boolean; allow409?: boolean } = {}): Promise<T> {
  const headers: Record<string, string> = {
    ...demoLangHeaders(),
  };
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
    el.innerHTML = `<div class="empty-hint">${esc(actorKey === 'alice' ? t('emptyAlice') : t('emptyBob'))}</div>`;
    return;
  }
  const myUid = actorKey === 'alice' ? session?.alice.uid : session?.bob.uid;
  const myShort = actorKey === 'alice' ? 'Alice' : 'Bob';
  el.innerHTML = list.map((m) => {
    const isOwn = m.fromUid === myUid;
    const sender = m.fromUid === session?.alice.uid ? t('actorAlice') : t('actorBob');
    const isSelected = m.messageId === selectedMessageId;
    const myReactions = m.reactionsByUser[myShort] || [];
    const thumbs = m.reactions['👍'] || 0;
    const party = m.reactions['🎉'] || 0;
    const threadLabel = m.replyCount > 0 ? t('badgeThreadReplies', { count: m.replyCount }) : t('badgeOpenThread');
    return `
      <div class="msg-card ${isOwn ? 'own' : ''} ${isSelected ? 'selected' : ''}" data-select-msg="${esc(m.messageId)}">
        <div class="msg-head">
          <span><strong>${esc(sender)}</strong> · #${m.messageSeq}${m.recovered ? ` · ${esc(t('msgRecovered'))}` : ''}</span>
          ${m.isEventCard ? `<span class="mini-pill thread">${esc(t('badgeEventCard'))}</span>` : m.version > 0 ? `<span class="mini-pill edited">${esc(t('badgeEdited', { version: m.version }))}</span>` : ''}
        </div>
        <div class="msg-body">${esc(m.content)}</div>
        <div class="badge-row">
          ${m.isEventCard ? `
            <button type="button" class="mini-pill ${myReactions.includes('👍') ? 'active' : ''}" data-react-msg="${esc(m.clientMsgNo)}" data-react-actor="${actorKey}" data-react-emoji="👍">👍${thumbs > 0 ? ` ${thumbs}` : ''}</button>
            <button type="button" class="mini-pill ${myReactions.includes('🎉') ? 'active' : ''}" data-react-msg="${esc(m.clientMsgNo)}" data-react-actor="${actorKey}" data-react-emoji="🎉">🎉${party > 0 ? ` ${party}` : ''}</button>
            ${m.approval?.status === 'approved' ? `<span class="mini-pill approved">${esc(t('badgeApproved', { by: m.approval.by }))}</span>` : `<span class="mini-pill">${esc(t('badgePending'))}</span>`}
          ` : ''}
          <button type="button" class="mini-pill thread" data-open-thread="${esc(m.messageId)}">💬 ${esc(threadLabel)}</button>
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
  conflictState = null;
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
  $('selected-badge').textContent = msg
    ? (msg.isEventCard ? t('selectedEventCard', { seq: msg.messageSeq }) : t('selectedMessage', { seq: msg.messageSeq }))
    : t('selectedNone');
  $('edit-version-chip').textContent = msg
    ? (msg.isEventCard ? t('versionEventLane') : t('versionCurrent', { version: msg.version }))
    : t('versionDefault');
  ($<HTMLInputElement>('input-edit')).disabled = !canEdit;
  ($<HTMLInputElement>('input-edit')).placeholder = isEventCard ? t('placeholderEditEventCard') : t('placeholderEdit');
  ($<HTMLButtonElement>('btn-apply-edit')).disabled = !canEdit;
  ($<HTMLButtonElement>('btn-stale-conflict')).disabled = !canEdit;
  ($<HTMLButtonElement>('btn-toggle-approve')).disabled = !isEventCard;
  ($<HTMLButtonElement>('btn-toggle-approve')).textContent = msg?.approval?.status === 'approved' ? t('btnApproveRevoke') : t('btnApproveMark');

  const cb = $('conflict-banner');
  const conflictText = resolveMessageState(conflictState);
  cb.classList.toggle('hidden', !conflictText);
  cb.textContent = conflictText;

  const tid = msg?.threadChannelId || (msg && session ? `t1/2/${session.channelId}/${msg.messageId}` : '');
  $('thread-id-chip').textContent = msg ? t('threadReplyCount', { count: msg.replyCount }) : t('threadWaiting');
  ($<HTMLInputElement>('input-thread')).disabled = !hasMsg;
  ($<HTMLButtonElement>('btn-thread-send')).disabled = !hasMsg;

  const tFeed = $('thread-feed');
  if (!msg) {
    tFeed.innerHTML = `<div class="empty-hint">${esc(t('threadEmptyNoSelection'))}</div>`;
  } else {
    const replies = threadRepliesByRoot.get(msg.messageId) || [];
    if (replies.length === 0) {
      const marker = '__WK_THREAD_CHANNEL__';
      const hintHtml = esc(t('threadEmptyForMsg', { seq: msg.messageSeq, channel: marker }))
        .replace(marker, `<span class="mono">${esc(tid)}</span>`);
      tFeed.innerHTML = `<div class="empty-hint">${hintHtml}</div>`;
    } else {
      tFeed.innerHTML = replies.map((r) => {
        const isAlice = r.fromUid === session?.alice.uid;
        return `
          <div class="thread-item ${isAlice ? 'alice' : 'bob'}">
            <div class="thread-meta"><strong>${esc(isAlice ? t('actorAlice') : t('actorBob'))}</strong> · Thread #${r.messageSeq}</div>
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
  $('top-status').textContent = busy
    ? t('statusPreparing')
    : ready
      ? (bobStatus === 'connected' ? t('statusBothOnline') : t('statusBobOfflineSim'))
      : t('statusDisconnected');
  ($<HTMLButtonElement>('btn-restart')).disabled = busy;

  $('card-alice').className = `stage-card ${aliceStatus === 'connected' ? 'online' : ''}`;
  $('status-alice').className = aliceStatus === 'connected' ? 'chip ok' : 'chip';
  $('status-alice').textContent = aliceStatus === 'connected'
    ? t('statusOnline')
    : aliceStatus === 'connecting'
      ? t('statusConnecting')
      : t('statusOffline');
  ($<HTMLInputElement>('input-alice')).disabled = aliceStatus !== 'connected';
  ($<HTMLButtonElement>('send-alice')).disabled = aliceStatus !== 'connected';

  const bobOnline = bobStatus === 'connected';
  $('card-bob').className = `stage-card ${bobOnline ? 'online' : 'offline'}`;
  $('status-bob').className = bobOnline ? 'chip ok' : 'chip warn';
  $('status-bob').textContent = bobOnline
    ? t('statusOnline')
    : bobStatus === 'connecting'
      ? t('statusConnecting')
      : t('statusWentOffline');
  $('btn-bob-offline').classList.toggle('hidden', !bobOnline);
  $('btn-bob-online').classList.toggle('hidden', bobOnline);
  ($<HTMLInputElement>('input-bob')).disabled = !bobOnline;
  ($<HTMLButtonElement>('send-bob')).disabled = !bobOnline;

  $('q-post').classList.toggle('done', done.post);
  $('q-edit').classList.toggle('done', done.edit);
  $('q-thread').classList.toggle('done', done.thread);
  $('q-react').classList.toggle('done', done.react);

  $('dev-channel').textContent = t('devChannel', { channel: session ? session.channelId : '-' });
  $('dev-epoch').textContent = `X-WK-Content-Epoch: ${contentEpoch}`;
  $('dev-cursor').textContent = t('devCursor', {
    cursor: bobUpdateCursor ? `${bobUpdateCursor.slice(0, 14)}…` : t('devCursorUninit'),
  });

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
      addLog('blue', 'logPullUpdates', { actor: actor === 'alice' ? 'Alice' : 'Bob', count: applied });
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
    addLog('ok', 'logWsReady', { actor: label });
    return;
  }
  if (frame.type === 'message_updated') {
    addLog('blue', 'logWsMessageUpdated', {
      actor: label,
      msgId: String(frame.data?.message_id ?? ''),
      version: String(frame.data?.version ?? ''),
    });
    void pullUpdatesFor(actor);
    return;
  }
  if (frame.type === 'stream.snapshot' && frame.data) {
    const cmn = String(frame.data.client_msg_no || '');
    const key = String(frame.data.event_key || '');
    const payload = (frame.data.payload || {}) as Record<string, unknown>;
    if (cmn && key) {
      applySnapshotToList(actor === 'alice' ? aliceMessages : bobMessages, cmn, key, payload);
      addLog('ok', 'logWsStreamSnapshot', { actor: label, lane: key });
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
    setNarrator('ok', 'narratorBobRecovered', { msgsAdded, editsSynced });
  }
}

function disconnectBob(): void {
  bobClient?.close();
  bobClient = null;
  bobStatus = 'disconnected';
  setNarrator('warn', 'narratorBobOffline');
  addLog('warn', 'logBobDisconnect');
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
  setError(null);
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
    addLog('ok', 'logSendMain', {
      actor: actor === 'alice' ? 'Alice' : 'Bob',
      seq: ack.messageSeq,
      msgId: ack.messageId,
    });
    setNarrator('ok', 'narratorPostSent');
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
  setError(null);
  conflictState = null;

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
    const code = res.code || 'version_conflict';
    conflictState = code === 'version_conflict'
      ? { key: 'conflictVersionBanner', params: { code } }
      : res.message
        ? { raw: res.message }
        : { key: 'conflictGenericBanner', params: { code } };
    addLog('err', 'logEditConflict', { expectedVersion, code });
    setNarrator('err', 'narratorConflictBlocked');
    syncUI();
    return;
  }

  const nextVer = Number(res.data?.version || msg.version + 1);
  msg.content = newText;
  msg.version = nextVer;
  input.value = newText;
  done.edit = true;
  addLog('ok', 'logEditOk', { msgId: msg.messageId, fromVersion: expectedVersion, toVersion: nextVer });
  await pullUpdatesFor('alice');
  if (bobStatus === 'connected') {
    await pullUpdatesFor('bob');
    setNarrator('blue', 'narratorEditOnline', { seq: msg.messageSeq, version: nextVer });
  } else {
    setNarrator('blue', 'narratorEditOffline', { seq: msg.messageSeq, version: nextVer });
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
    addLog('ok', 'logReaction', { actor, emoji });
    setNarrator('ok', 'narratorReaction', { actor: actor === 'alice' ? 'Alice' : 'Bob', emoji });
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
    addLog('ok', 'logApproval', { status: nextStatus });
    setNarrator('ok', nextStatus === 'approved' ? 'narratorApproved' : 'narratorApprovalRevoked');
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
    addLog('blue', 'logThreadSend', {
      rootId: msg.messageId,
      threadChannelId: res.threadChannelId,
      seq: res.messageSeq,
    });
    await refreshThreadSummaries('alice');
    setNarrator('blue', 'narratorThreadReplied', { threadChannelId: res.threadChannelId });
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
  setError(null);
  teardown();
  if (session) {
    void apiFetch(`/collabdemo/api/sessions/${session.sessionId}`, { method: 'DELETE', auth: true }).catch(() => {});
  }
  session = null;
  aliceMessages = [];
  bobMessages = [];
  selectedMessageId = '';
  threadRepliesByRoot.clear();
  conflictState = null;
  contentEpoch = '0';
  aliceUpdateCursor = '';
  bobUpdateCursor = '';
  logs = [];
  done.post = false;
  done.edit = false;
  done.thread = false;
  done.react = false;
  ($<HTMLInputElement>('input-edit')).value = '';
  setNarrator('', 'narratorStarting');
  renderLogs();
  syncUI();

  try {
    session = await apiFetch<SessionBootstrap>('/collabdemo/api/sessions', {
      method: 'POST',
      body: { lang: getDemoLocale() },
    });
    await connectActor('alice');
    await connectActor('bob');
    // Initialize baseline content epoch and update cursors cleanly.
    const hist = await apiFetch<{ contentEpoch: string }>(`/collabdemo/api/sessions/${session.sessionId}/history?actor=alice`, { auth: true });
    if (hist.contentEpoch) contentEpoch = hist.contentEpoch;
    await pullUpdatesFor('alice');
    await pullUpdatesFor('bob');
    setNarrator('', 'narratorReady');
  } catch (err) {
    setError({ key: 'errStartFailed', params: { reason: err instanceof Error ? err.message : String(err) } });
    setNarrator('err', 'narratorStartFailed');
  } finally {
    busy = false;
    syncUI();
  }
}

// Reactively re-render the ENTIRE UI in place when language changes WITHOUT dropping WS connections or resetting session.
onDemoLocaleChange(() => {
  applyStaticTexts();
  renderNarrator();
  renderError();
  renderLogs();
  syncUI();
});

// Apply initial static texts before binding & starting.
applyStaticTexts();
renderNarrator();
renderError();
renderLogs();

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
  void editSelected(t('sampleStaleDraft', { version: stale }), stale);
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
  addLog('blue', 'logEventCard', { seq: res.messageSeq, clientMsgNo: res.clientMsgNo });
  syncUI();
  return card;
}

$('q-post').onclick = () => void sendMain('alice', t('sampleAnnouncement'));
$('q-edit').onclick = async () => {
  let msg = aliceMessages.find((m) => !m.isEventCard);
  if (!msg) {
    msg = (await sendMain('alice', t('sampleAnnouncement'))) || undefined;
  }
  if (!msg) return;
  selectMessage(msg.messageId);
  if (msg.version === 0) {
    await editSelected(t('sampleAnnouncementEdited'));
  } else {
    // Demonstrate real 409 optimistic-lock conflict on second click!
    await editSelected(t('sampleStaleOverwrite'), 0);
  }
};
$('q-thread').onclick = async () => {
  let msg: CollabMessage | undefined = aliceMessages.find((m) => !m.isEventCard) || aliceMessages[0];
  if (!msg) {
    msg = (await sendMain('alice', t('sampleAnnouncement'))) || undefined;
  }
  if (!msg) return;
  selectMessage(msg.messageId);
  const existing = threadRepliesByRoot.get(msg.messageId) || [];
  if (existing.length === 0) {
    await sendThreadReply('bob', t('sampleThreadReply1'));
  } else {
    await sendThreadReply('alice', t('sampleThreadReply2'));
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
