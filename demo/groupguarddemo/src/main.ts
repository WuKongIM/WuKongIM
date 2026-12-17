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
import { t, type GroupGuardI18nKey } from './i18n';
import { GuardWSClient, decodeMessageText, formatReason, type RecvFrame } from './wsClient';

type ActorKey = 'alice' | 'bob' | 'charlie';

interface ActorInfo {
  key: ActorKey;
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
  fromUid?: string;
  isSelf?: boolean;
  metaKind: 'syncVerify' | 'syncOnline' | 'liveRecv' | 'sent' | 'failed';
  reasonCode?: number;
  content: string;
}

interface NoticeState {
  tone: '' | 'err' | 'blue';
  key?: GroupGuardI18nKey;
  params?: Record<string, string | number>;
  reasonCode?: number;
}

interface NarratorState {
  tone: '' | 'ok' | 'warn' | 'err' | 'blue';
  key: GroupGuardI18nKey;
  params?: Record<string, string | number>;
  actor?: ActorKey;
  reasonCode?: number;
}

type ErrorState =
  | { key: GroupGuardI18nKey; params?: Record<string, string | number> }
  | { raw: string }
  | null;

interface LogEntry {
  timestamp: number;
  tone: 'ok' | 'warn' | 'err' | 'info';
  key: GroupGuardI18nKey;
  params?: Record<string, string | number>;
  reasonCode?: number;
  fallbackReason?: boolean;
}

initDemoLocale();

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

const clients: Record<ActorKey, GuardWSClient | null> = { alice: null, bob: null, charlie: null };
const statuses: Record<ActorKey, 'disconnected' | 'connecting' | 'connected'> = {
  alice: 'disconnected',
  bob: 'disconnected',
  charlie: 'disconnected',
};
const feeds: Record<ActorKey, FeedMsg[]> = { alice: [], bob: [], charlie: [] };
const notices: Record<ActorKey, NoticeState> = {
  alice: { tone: '' },
  bob: { tone: '' },
  charlie: { tone: 'blue', key: 'noticeCharliePending' },
};

let narratorState: NarratorState = { tone: '', key: 'narratorInit' };
let errorState: ErrorState = null;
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

function formatTime(timestamp: number): string {
  return new Date(timestamp).toLocaleTimeString(getDemoLocale(), { hour12: false });
}

function actorLabel(actor: ActorKey): string {
  if (actor === 'alice') return t('actorAlice');
  if (actor === 'bob') return t('actorBob');
  return t('actorCharlie');
}

// Mount static shell & all <input> elements ONCE so updates NEVER interrupt typing or IME.
app.innerHTML = `
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" data-demo-home href="${esc(homeHref)}"><span aria-hidden="true">←</span><span data-i18n="backHome"></span></a>
        ${renderLanguageSwitcherHTML('groupguard-lang-select')}
        <div class="brand-pill"><span class="brand-badge">W</span><span data-i18n="brandTitle"></span></div>
        <span class="chip" id="top-status"></span>
        <span class="chip warn hidden" id="top-announce" data-i18n="topAnnounceChip"></span>
        <span class="chip err hidden" id="top-sendban" data-i18n="topSendBanChip"></span>
        <span class="chip err hidden" id="top-ban" data-i18n="topChannelBanChip"></span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart" data-i18n="btnRestart"></button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text"></p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-secret" data-i18n="qSecret"></button>
        <button type="button" class="quick-btn" id="q-join" data-i18n="qJoin"></button>
        <button type="button" class="quick-btn" id="q-announce" data-i18n="qAnnounce"></button>
        <button type="button" class="quick-btn" id="q-blacklist" data-i18n="qBlacklist"></button>
      </div>
    </section>

    <section class="policy-bar">
      <div class="policy-group">
        <strong class="policy-label" data-i18n="policyBarLabel"></strong>
        <button type="button" class="btn btn-sm btn-warn" id="btn-toggle-announce"></button>
        <button type="button" class="btn btn-sm btn-danger" id="btn-toggle-sendban"></button>
        <button type="button" class="btn btn-sm" id="btn-toggle-ban"></button>
      </div>
      <div class="policy-group">
        <span class="chip" id="policy-members"></span>
        <span class="chip" id="policy-blacklist"></span>
      </div>
    </section>

    <section class="member-grid">
      <!-- Column 1: Owner Alice -->
      <article class="member-card" id="card-alice">
        <div class="card-head">
          <span class="card-title" data-i18n="cardAliceTitle"></span>
          <span class="chip" id="status-alice"></span>
        </div>
        <div class="card-sub" data-i18n="cardAliceSub"></div>
        <div class="notice-box hidden" id="notice-alice"></div>
        <div class="feed" id="feed-alice"></div>
        <form class="compose" id="form-alice">
          <input class="text-input" id="input-alice" data-i18n-placeholder="inputAlicePlaceholder">
          <button class="btn btn-sm btn-primary" id="send-alice" type="submit" data-i18n="btnSend"></button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-xs" id="btn-alice-sync" data-i18n="btnAliceSync"></button>
          <span class="chip ok" id="alice-role-chip" data-i18n="aliceRoleChip"></span>
        </div>
      </article>

      <!-- Column 2: Old Member Bob -->
      <article class="member-card" id="card-bob">
        <div class="card-head">
          <span class="card-title" data-i18n="cardBobTitle"></span>
          <div class="card-head-actions">
            <span class="chip" id="status-bob"></span>
            <button type="button" class="btn btn-xs hidden" id="btn-bob-offline" data-i18n="btnOffline"></button>
            <button type="button" class="btn btn-xs btn-primary hidden" id="btn-bob-online" data-i18n="btnOnlineSync"></button>
          </div>
        </div>
        <div class="card-sub" data-i18n="cardBobSub"></div>
        <div class="notice-box hidden" id="notice-bob"></div>
        <div class="feed" id="feed-bob"></div>
        <form class="compose" id="form-bob">
          <input class="text-input" id="input-bob" data-i18n-placeholder="inputBobPlaceholder">
          <button class="btn btn-sm btn-primary" id="send-bob" type="submit" data-i18n="btnSend"></button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-xs btn-danger" id="btn-bob-blacklist"></button>
          <button type="button" class="btn btn-xs btn-warn" id="btn-bob-clear" data-i18n="btnBobClear"></button>
        </div>
      </article>

      <!-- Column 3: New Member Charlie -->
      <article class="member-card pending" id="card-charlie">
        <div class="card-head">
          <span class="card-title" data-i18n="cardCharlieTitle"></span>
          <div class="card-head-actions">
            <span class="chip" id="status-charlie"></span>
            <button type="button" class="btn btn-xs hidden" id="btn-charlie-offline" data-i18n="btnOffline"></button>
            <button type="button" class="btn btn-xs btn-primary hidden" id="btn-charlie-online" data-i18n="btnOnlineSync"></button>
          </div>
        </div>
        <div class="card-sub" data-i18n="cardCharlieSub"></div>
        <div class="notice-box blue" id="notice-charlie"></div>
        <div class="feed" id="feed-charlie"></div>
        <form class="compose" id="form-charlie">
          <input class="text-input" id="input-charlie" data-i18n-placeholder="inputCharliePlaceholder">
          <button class="btn btn-sm btn-primary" id="send-charlie" type="submit" data-i18n="btnSend"></button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-xs btn-primary" id="btn-charlie-join" data-i18n="btnCharlieJoin"></button>
          <button type="button" class="btn btn-xs btn-danger hidden" id="btn-charlie-kick" data-i18n="btnCharlieKick"></button>
          <button type="button" class="btn btn-xs hidden" id="btn-charlie-sync" data-i18n="btnCharlieSync"></button>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span data-i18n="drawerSummary"></span>
        <span class="chip" id="dev-log-count"></span>
      </summary>
      <div class="drawer-body">
        <div class="dev-row">
          <span class="chip mono" id="dev-channel">Channel: -</span>
          <span class="chip mono" id="dev-sendban-ver">send_ban_version: 0</span>
          <span class="chip mono" id="dev-whitelist">whitelist: []</span>
          <span class="chip mono" id="dev-blacklist">blacklist: []</span>
        </div>
        <div class="log-list" id="log-list"></div>
      </div>
    </details>
  </div>
`;

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;

bindLanguageSwitcher(app);

function applyStaticTranslations(): void {
  const currentLocale = getDemoLocale();
  document.title = t('pageTitle');
  const langSelect = app.querySelector<HTMLSelectElement>('select[data-demo-lang-select]');
  if (langSelect) {
    langSelect.value = currentLocale;
    langSelect.setAttribute('aria-label', LANGUAGE_SWITCHER_ARIA[currentLocale]);
  }
  app.querySelectorAll<HTMLElement>('[data-i18n]').forEach((el) => {
    const key = el.dataset.i18n as GroupGuardI18nKey | undefined;
    if (key) el.textContent = t(key);
  });
  app.querySelectorAll<HTMLInputElement>('[data-i18n-placeholder]').forEach((el) => {
    const key = el.dataset.i18nPlaceholder as GroupGuardI18nKey | undefined;
    if (key) el.placeholder = t(key);
  });
}

function renderNarrator(): void {
  const el = $('narrator-text');
  el.className = `narrator-text ${narratorState.tone}`;
  const params: Record<string, string | number> = { ...(narratorState.params || {}) };
  if (narratorState.actor) params.actor = actorLabel(narratorState.actor);
  if (narratorState.reasonCode !== undefined) {
    params.reason = formatReason(narratorState.reasonCode);
    params.code = narratorState.reasonCode;
  }
  el.textContent = t(narratorState.key, params);
}

function setNarrator(
  tone: NarratorState['tone'],
  key: GroupGuardI18nKey,
  opts?: { params?: Record<string, string | number>; actor?: ActorKey; reasonCode?: number },
): void {
  narratorState = { tone, key, ...opts };
  renderNarrator();
}

function renderError(): void {
  const el = $('error-bar');
  if (!errorState) {
    el.classList.add('hidden');
    el.textContent = '';
    return;
  }
  el.classList.remove('hidden');
  el.textContent = 'raw' in errorState ? errorState.raw : t(errorState.key, errorState.params);
}

function setError(next: ErrorState): void {
  errorState = next;
  renderError();
}

function addLog(
  tone: LogEntry['tone'],
  key: GroupGuardI18nKey,
  opts?: { params?: Record<string, string | number>; reasonCode?: number; fallbackReason?: boolean },
): void {
  logs.unshift({ timestamp: Date.now(), tone, key, ...opts });
  if (logs.length > 60) logs.length = 60;
  renderLogs();
}

function renderLogs(): void {
  $('dev-log-count').textContent = t('devLogCount', { count: logs.length });
  const el = $('log-list');
  if (logs.length === 0) {
    el.innerHTML = `<div class="empty-hint">${esc(t('devLogEmpty'))}</div>`;
    return;
  }
  el.innerHTML = logs.map((l) => {
    const params: Record<string, string | number> = { ...(l.params || {}) };
    if (l.reasonCode !== undefined) {
      params.code = l.reasonCode;
      params.reason = formatReason(l.reasonCode);
    } else if (l.fallbackReason) {
      params.reason = t('logHistoryBlockedFallback');
    }
    const text = t(l.key, params);
    return `<div class="log-row ${l.tone}"><span class="mono log-time">${esc(formatTime(l.timestamp))}</span>${esc(text)}</div>`;
  }).join('');
}

async function apiFetch<T>(path: string, opts: { method?: string; body?: unknown; auth?: boolean } = {}): Promise<T> {
  const headers: Record<string, string> = {
    ...demoLangHeaders(),
  };
  if (opts.body !== undefined) headers['Content-Type'] = 'application/json';
  if (opts.auth && session) headers.Authorization = `Bearer ${session.sessionToken}`;
  const payload = opts.body && typeof opts.body === 'object' && !Array.isArray(opts.body)
    ? { ...(opts.body as Record<string, unknown>), lang: getDemoLocale() }
    : opts.body;
  const res = await fetch(`${backendBase}${path}`, {
    method: opts.method || 'GET',
    headers,
    body: payload !== undefined ? JSON.stringify(payload) : undefined,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data as T;
}

function senderLabel(uid: string): string {
  if (!session) return uid;
  if (uid === session.alice.uid) return t('senderAlice');
  if (uid === session.bob.uid) return t('senderBob');
  if (uid === session.charlie.uid) return t('senderCharlie');
  return uid;
}

function noticeText(state: NoticeState): string {
  if (!state.key) return '';
  const params: Record<string, string | number> = { ...(state.params || {}) };
  if (state.reasonCode !== undefined) {
    params.reason = formatReason(state.reasonCode);
    params.code = state.reasonCode;
  }
  return t(state.key, params);
}

function pushFeed(actor: ActorKey, msg: FeedMsg): boolean {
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

function renderBubbleSender(m: FeedMsg): string {
  if (m.kind === 'failed') {
    return t('bubbleBlocked', { code: m.reasonCode ?? 0 });
  }
  const base = senderLabel(m.fromUid || '');
  return m.isSelf ? t('senderSelf', { name: base }) : base;
}

function renderBubbleMeta(m: FeedMsg): string {
  if (m.metaKind === 'failed') return formatReason(m.reasonCode ?? 0);
  if (m.metaKind === 'syncVerify') return t('metaHistoryVerify', { seq: m.messageSeq });
  if (m.metaKind === 'syncOnline') return t('metaOnlineSync', { seq: m.messageSeq });
  if (m.metaKind === 'liveRecv') return t('metaLiveRecv', { seq: m.messageSeq });
  return t('metaSent', { seq: m.messageSeq });
}

function renderFeedHTML(list: FeedMsg[], emptyText: string): string {
  if (list.length === 0) return `<div class="empty-hint">${esc(emptyText)}</div>`;
  return list.map((m) => `
    <div class="bubble ${m.kind}">
      <div class="bubble-meta">${esc(renderBubbleSender(m))} · ${esc(renderBubbleMeta(m))}</div>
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
  $('top-status').textContent = busy
    ? t('topStatusPreparing')
    : aliceOnline
      ? t('topStatusReady')
      : statuses.alice === 'connecting'
        ? t('topStatusConnecting')
        : t('topStatusDisconnected');
  $('top-announce').classList.toggle('hidden', !policy.announcementMode);
  $('top-sendban').classList.toggle('hidden', policy.sendBan !== 1);
  $('top-ban').classList.toggle('hidden', policy.channelBan !== 1);
  ($<HTMLButtonElement>('btn-restart')).disabled = busy;

  $('btn-toggle-announce').textContent = policy.announcementMode ? t('btnAnnounceDisable') : t('btnAnnounceEnable');
  $('btn-toggle-sendban').textContent = policy.sendBan === 1 ? t('btnSendBanDisable') : t('btnSendBanEnable');
  $('btn-toggle-ban').textContent = policy.channelBan === 1 ? t('btnChannelBanDisable') : t('btnChannelBanEnable');
  $('policy-members').textContent = t('policyMembers', { count: policy.members.length });
  $('policy-blacklist').textContent = t('policyBlacklist', { count: policy.blacklist.length });
  $('policy-blacklist').className = policy.blacklist.length > 0 ? 'chip err' : 'chip';

  $('q-secret').classList.toggle('done', done.secret);
  $('q-join').classList.toggle('done', done.join);
  $('q-announce').classList.toggle('done', done.announce);
  $('q-blacklist').classList.toggle('done', done.blacklist);

  // Alice card
  $('card-alice').className = `member-card ${policy.channelBan === 1 || policy.sendBan === 1 ? 'blocked' : aliceOnline ? 'online' : ''}`;
  $('status-alice').className = aliceOnline ? 'chip ok' : 'chip';
  $('status-alice').textContent = aliceOnline
    ? t('statusOnline')
    : statuses.alice === 'connecting'
      ? t('statusConnecting')
      : t('statusOffline');
  const na = $('notice-alice');
  const naText = noticeText(notices.alice);
  na.className = naText ? `notice-box ${notices.alice.tone}` : 'notice-box hidden';
  na.textContent = naText;
  const fa = $('feed-alice');
  fa.innerHTML = renderFeedHTML(feeds.alice, t('feedAliceEmpty'));
  fa.scrollTop = fa.scrollHeight;
  ($<HTMLInputElement>('input-alice')).disabled = !aliceOnline;
  ($<HTMLButtonElement>('send-alice')).disabled = !aliceOnline;

  // Bob card
  $('card-bob').className = `member-card ${bobBlacklisted || policy.sendBan === 1 || policy.channelBan === 1 ? 'blocked' : bobOnline ? 'online' : ''}`;
  $('status-bob').className = bobBlacklisted ? 'chip err' : bobOnline ? 'chip ok' : 'chip warn';
  $('status-bob').textContent = bobBlacklisted
    ? t('statusBlacklisted')
    : bobOnline
      ? t('statusOnline')
      : statuses.bob === 'connecting'
        ? t('statusConnecting')
        : t('statusOffline');
  $('btn-bob-offline').classList.toggle('hidden', !bobOnline);
  $('btn-bob-online').classList.toggle('hidden', bobOnline);
  $('btn-bob-blacklist').textContent = bobBlacklisted ? t('btnBobUnblacklist') : t('btnBobBlacklist');
  $('btn-bob-blacklist').className = bobBlacklisted ? 'btn btn-xs btn-primary' : 'btn btn-xs btn-danger';
  const nb = $('notice-bob');
  const nbText = noticeText(notices.bob);
  nb.className = nbText ? `notice-box ${notices.bob.tone}` : 'notice-box hidden';
  nb.textContent = nbText;
  const fb = $('feed-bob');
  fb.innerHTML = renderFeedHTML(feeds.bob, t('feedBobEmpty'));
  fb.scrollTop = fb.scrollHeight;
  ($<HTMLInputElement>('input-bob')).disabled = !bobOnline;
  ($<HTMLButtonElement>('send-bob')).disabled = !bobOnline;

  // Charlie card
  $('card-charlie').className = `member-card ${!policy.charlieJoined ? 'pending' : charlieOnline ? 'online' : ''}`;
  $('status-charlie').className = !policy.charlieJoined ? 'chip blue' : charlieOnline ? 'chip ok' : 'chip warn';
  $('status-charlie').textContent = !policy.charlieJoined
    ? t('statusNotJoined')
    : charlieOnline
      ? t('statusJoinedOnline')
      : statuses.charlie === 'connecting'
        ? t('statusConnecting')
        : t('statusOffline');
  $('btn-charlie-offline').classList.toggle('hidden', !policy.charlieJoined || !charlieOnline);
  $('btn-charlie-online').classList.toggle('hidden', !policy.charlieJoined || charlieOnline);
  $('btn-charlie-join').classList.toggle('hidden', policy.charlieJoined);
  $('btn-charlie-kick').classList.toggle('hidden', !policy.charlieJoined);
  $('btn-charlie-sync').classList.toggle('hidden', !policy.charlieJoined);
  const nc = $('notice-charlie');
  const ncText = noticeText(notices.charlie);
  nc.className = ncText ? `notice-box ${notices.charlie.tone}` : 'notice-box hidden';
  nc.textContent = ncText;
  const fc = $('feed-charlie');
  fc.innerHTML = renderFeedHTML(
    feeds.charlie,
    policy.charlieJoined ? t('feedCharlieEmptyJoined') : t('feedCharlieEmptyPending'),
  );
  fc.scrollTop = fc.scrollHeight;
  ($<HTMLInputElement>('input-charlie')).disabled = !charlieOnline;
  ($<HTMLButtonElement>('send-charlie')).disabled = !charlieOnline;

  if (session) {
    $('dev-channel').textContent = t('devChannel', { channelId: session.channelId });
    $('dev-sendban-ver').textContent = t('devSendBanVer', { version: policy.sendBanVersion });
    $('dev-whitelist').textContent = t('devWhitelist', { list: policy.whitelist.map(senderLabel).join(', ') });
    $('dev-blacklist').textContent = t('devBlacklist', { list: policy.blacklist.map(senderLabel).join(', ') });
  } else {
    $('dev-channel').textContent = t('devChannel', { channelId: '-' });
    $('dev-sendban-ver').textContent = t('devSendBanVer', { version: policy.sendBanVersion });
    $('dev-whitelist').textContent = t('devWhitelist', { list: '' });
    $('dev-blacklist').textContent = t('devBlacklist', { list: '' });
  }
}

function renderAll(): void {
  applyStaticTranslations();
  renderNarrator();
  renderError();
  renderLogs();
  syncUI();
}

async function syncMemberHistory(actor: ActorKey, replace = false): Promise<{ count: number; added: number; blocked: boolean }> {
  if (!session) return { count: 0, added: 0, blocked: false };
  const res = await apiFetch<{
    blocked: boolean;
    reason?: string;
    count: number;
    messages: Array<{ messageId: string; messageSeq: number; clientMsgNo: string; fromUid: string; content: string }>;
  }>(`/groupguarddemo/api/sessions/${session.sessionId}/history?actor=${actor}`, { auth: true });
  if (res.blocked) {
    if (res.reason) {
      addLog('warn', 'logHistoryBlocked', { params: { actor, reason: res.reason } });
    } else {
      addLog('warn', 'logHistoryBlocked', { params: { actor }, fallbackReason: true });
    }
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
      fromUid: m.fromUid,
      isSelf: false,
      metaKind: replace ? 'syncVerify' : 'syncOnline',
      content: m.content,
    });
    if (inserted) added += 1;
  }
  addLog('ok', 'logHistorySynced', { params: { actor, count: res.count } });
  syncUI();
  return { count: res.count, added, blocked: false };
}

async function connectActor(actor: ActorKey, syncAfter = false): Promise<void> {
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
        fromUid: frame.fromUid,
        isSelf: false,
        metaKind: 'liveRecv',
        content: text,
      });
      syncUI();
    },
  });
  clients[actor] = client;
  await client.connect();
  if (syncAfter) {
    const res = await syncMemberHistory(actor, false);
    setNarrator('ok', 'narratorOnlineSynced', {
      actor,
      params: { added: res.added, count: res.count },
    });
  }
}

function disconnectActor(actor: 'bob' | 'charlie'): void {
  clients[actor]?.close();
  clients[actor] = null;
  statuses[actor] = 'disconnected';
  notices[actor] = { tone: '', key: 'noticeOffline' };
  setNarrator('warn', 'narratorOffline', { actor });
  syncUI();
}

async function sendAs(actor: ActorKey, overrideText?: string): Promise<boolean> {
  if (!session) return false;
  const client = clients[actor];
  if (!client || statuses[actor] !== 'connected') return false;
  const input = $<HTMLInputElement>(`input-${actor}`);
  const text = (overrideText ?? input.value).trim();
  if (!text) return false;
  if (overrideText === undefined) input.value = '';
  setError(null);

  const ack = await client.send(session.channelId, 2, text);
  if (ack.accepted) {
    pushFeed(actor, {
      id: `${ack.messageId}-${ack.clientMsgNo}`,
      messageId: ack.messageId,
      clientMsgNo: ack.clientMsgNo,
      messageSeq: ack.messageSeq,
      kind: 'own',
      fromUid: session[actor].uid,
      isSelf: true,
      metaKind: 'sent',
      content: text,
    });
    notices[actor] = { tone: '' };
    addLog('ok', 'logSendOk', { params: { actor, seq: ack.messageSeq } });
    syncUI();
    return true;
  }

  pushFeed(actor, {
    id: `fail-${ack.clientMsgNo}`,
    clientMsgNo: ack.clientMsgNo,
    messageSeq: Number.MAX_SAFE_INTEGER,
    kind: 'failed',
    metaKind: 'failed',
    reasonCode: ack.reasonCode,
    content: text,
  });
  notices[actor] = { tone: 'err', key: 'noticeSendRejected', reasonCode: ack.reasonCode };
  addLog('err', 'logSendRejected', { params: { actor }, reasonCode: ack.reasonCode });
  setNarrator('err', 'narratorSendRejected', { actor, reasonCode: ack.reasonCode });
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
  const secretCount = feeds.alice.length;
  notices.charlie = {
    tone: 'blue',
    key: 'noticeCharlieJoined',
    params: { histCount: hist.count, secretCount },
  };
  addLog('ok', 'logMemberAdd', { params: { count: hist.count } });
  setNarrator('blue', 'narratorCharlieJoined', { params: { secretCount } });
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
  notices.charlie = { tone: 'err', key: 'noticeCharlieKicked' };
  addLog('warn', 'logMemberRemove');
  setNarrator('warn', 'narratorCharlieKicked');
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
  addLog(next ? 'warn' : 'ok', next ? 'logAnnounceOn' : 'logAnnounceOff');
  setNarrator(next ? 'warn' : 'ok', next ? 'narratorAnnounceOn' : 'narratorAnnounceOff');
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
  addLog(next === 1 ? 'err' : 'ok', 'logSendBan', { params: { sendBan: next, version: policy.sendBanVersion } });
  setNarrator(next === 1 ? 'err' : 'ok', next === 1 ? 'narratorSendBanOn' : 'narratorSendBanOff');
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
  addLog(next === 1 ? 'err' : 'ok', 'logChannelBan', { params: { ban: next } });
  setNarrator(next === 1 ? 'err' : 'ok', next === 1 ? 'narratorChannelBanOn' : 'narratorChannelBanOff');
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
  notices.bob = next ? { tone: 'err', key: 'noticeBobBlacklisted' } : { tone: '' };
  addLog(next ? 'err' : 'ok', next ? 'logBlacklistAdd' : 'logBlacklistRemove');
  setNarrator(next ? 'err' : 'ok', next ? 'narratorBobBlacklisted' : 'narratorBobUnblacklisted');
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
  notices.bob = { tone: 'blue', key: 'noticeBobCleared', params: { count: hist.count } };
  addLog('ok', 'logClearHistory', { params: { count: hist.count } });
  setNarrator('blue', 'narratorBobCleared');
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
  setError(null);
  teardown();
  if (session) {
    void apiFetch(`/groupguarddemo/api/sessions/${session.sessionId}`, { method: 'DELETE', auth: true }).catch(() => {});
  }
  session = null;
  feeds.alice = [];
  feeds.bob = [];
  feeds.charlie = [];
  notices.alice = { tone: '' };
  notices.bob = { tone: '' };
  notices.charlie = { tone: 'blue', key: 'noticeCharliePending' };
  logs = [];
  done.secret = false;
  done.join = false;
  done.announce = false;
  done.blacklist = false;
  setNarrator('', 'narratorInit');
  renderLogs();
  syncUI();

  try {
    session = await apiFetch<SessionBootstrap>('/groupguarddemo/api/sessions', { method: 'POST', body: {} });
    policy = await apiFetch<PolicyStatus>(`/groupguarddemo/api/sessions/${session.sessionId}/status`, { auth: true });
    await connectActor('alice');
    await connectActor('bob');
    setNarrator('', 'narratorReady');
  } catch (err) {
    setError({ key: 'errStartFailed', params: { detail: err instanceof Error ? err.message : String(err) } });
    setNarrator('err', 'narratorStartError');
  } finally {
    busy = false;
    syncUI();
  }
}

onDemoLocaleChange(() => {
  renderAll();
  if (session) {
    // Sync session.lang on the backend without dropping active WebSockets or resetting session state.
    void apiFetch<PolicyStatus>(`/groupguarddemo/api/sessions/${session.sessionId}/status`, { auth: true })
      .then((nextPolicy) => {
        policy = nextPolicy;
        syncUI();
      })
      .catch(() => {});
  }
});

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
  await sendAs('alice', t('sampleSecret1'));
  await sendAs('bob', t('sampleSecret2'));
  done.secret = true;
  setNarrator('ok', 'narratorSecretDone');
  syncUI();
};
$('q-join').onclick = async () => {
  if (!policy.charlieJoined) {
    await joinCharlie();
    await sendAs('alice', t('sampleWelcomeCharlie'));
  } else {
    await sendAs('alice', t('samplePostJoinNotice', { time: formatTime(Date.now()) }));
  }
};
$('q-announce').onclick = async () => {
  if (!policy.announcementMode) await toggleAnnouncement();
  await sendAs('bob', t('sampleBobAnnounceTest'));
  await sendAs('alice', t('sampleAliceAnnouncement'));
};
$('q-blacklist').onclick = async () => {
  if (session && !policy.blacklist.includes(session.bob.uid)) {
    await toggleBobBlacklist();
  }
  await sendAs('bob', t('sampleBobBlacklistTest'));
};

renderAll();
void startDemo();
