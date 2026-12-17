import '../../shared/home.css';
import './style.css';
import { demoHomeURL } from '../../shared/home';
import {
  bindLanguageSwitcher,
  demoLangHeaders,
  getDemoLocale,
  initDemoLocale,
  onDemoLocaleChange,
  renderLanguageSwitcherHTML,
} from '../../shared/i18n';
import { t, type CmdI18nKey } from './i18n';
import { CmdWSClient, decodePayloadJSON, headerFlag, type RecvFrame } from './wsClient';

initDemoLocale();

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
  ts: number;
  badgeKey: CmdI18nKey;
  badgeParams?: Record<string, string | number>;
  textKey: CmdI18nKey;
  textParams?: Record<string, string | number>;
  stepIndex?: number;
  themeValue?: 'dark' | 'light';
  pulseTs?: number;
}

interface LogEntry {
  ts: number;
  tone: 'ok' | 'warn' | 'blue' | 'info';
  key: CmdI18nKey;
  params?: Record<string, string | number>;
  source?: 'live' | 'sync';
}

interface NarratorState {
  tone: '' | 'ok' | 'warn' | 'err' | 'blue';
  key: CmdI18nKey;
  params?: Record<string, string | number>;
  stepIndex?: number;
}

type ErrorState =
  | null
  | { key: CmdI18nKey; params?: Record<string, string | number> }
  | { raw: string };

const ORDER_STEP_KEYS: readonly CmdI18nKey[] = ['orderStep0', 'orderStep1', 'orderStep2', 'orderStep3'];
const PRESET_BANNER_KEYS: readonly CmdI18nKey[] = ['inputBannerDefault', 'presetBannerQuick', 'presetOffline3Detail'];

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
let promoBannerPresetKey: CmdI18nKey | null = null;
let lastPulseText = '';
let lastPulsePresetTs: number | null = null;
let executedCmdIds = new Set<string>();
let chatMessages: Array<{ id: string; messageSeq: number; content: string; source: 'live' | 'recovered' }> = [];
let activity: ActivityItem[] = [];
let logs: LogEntry[] = [];
let narratorState: NarratorState = { tone: '', key: 'narratorInit' };
let errorState: ErrorState = null;

let lastDefaultBanner = t('inputBannerDefault');
let lastDefaultChat = t('inputChatDefault');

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

function formatTime(ts: number): string {
  return new Date(ts).toLocaleTimeString(getDemoLocale(), { hour12: false });
}

function orderStepLabel(index: number): string {
  const safeIdx = Math.max(0, Math.min(ORDER_STEP_KEYS.length - 1, index));
  return t(ORDER_STEP_KEYS[safeIdx]);
}

function detectBannerPresetKey(text: string): CmdI18nKey | null {
  for (const key of PRESET_BANNER_KEYS) {
    if (text === t(key)) return key;
  }
  return null;
}

// Mount static shell & all <input> elements ONCE so live WS updates & locale switches NEVER clobber typing or IME.
app.innerHTML = `
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" data-demo-home href="${esc(homeHref)}"><span aria-hidden="true">←</span><span data-i18n="backHome"></span></a>
        ${renderLanguageSwitcherHTML('cmd-lang-select')}
        <div class="brand-pill"><span class="brand-badge">W</span><span data-i18n="brandTitle"></span></div>
        <span class="chip" id="top-status"></span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart" data-i18n="btnRestart"></button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text"></p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-order" data-i18n="quickOrder"></button>
        <button type="button" class="quick-btn" id="q-theme" data-i18n="quickTheme"></button>
        <button type="button" class="quick-btn" id="q-offline" data-i18n="quickOffline"></button>
        <button type="button" class="quick-btn" id="q-chat" data-i18n="quickChat"></button>
      </div>
    </section>

    <section class="pipeline-grid">
      <!-- Column 1: Business Backend -->
      <article class="stage-card">
        <div class="card-head">
          <span class="card-title" data-i18n="colBackendTitle"></span>
          <span class="chip blue" data-i18n="colBackendBadge"></span>
        </div>
        <div class="card-sub" data-i18n="colBackendSub"></div>

        <div class="action-stack">
          <div class="action-card">
            <div class="action-card-title">
              <span data-i18n="cardCmdTitle"></span>
              <span class="chip blue" data-i18n="cardCmdBadge"></span>
            </div>
            <div class="action-btn-row">
              <button type="button" class="btn btn-sm btn-primary" id="btn-cmd-order" data-i18n="btnCmdOrder"></button>
              <button type="button" class="btn btn-sm btn-blue" id="btn-cmd-theme" data-i18n="btnCmdTheme"></button>
            </div>
            <form class="compose" id="form-banner">
              <input class="text-input" id="input-banner" data-i18n-placeholder="inputBannerPlaceholder">
              <button class="btn btn-sm" id="btn-cmd-banner" type="submit" data-i18n="btnCmdBanner"></button>
            </form>
          </div>

          <div class="action-card">
            <div class="action-card-title">
              <span data-i18n="cardPulseTitle"></span>
              <span class="chip warn" data-i18n="cardPulseBadge"></span>
            </div>
            <div class="action-btn-row">
              <button type="button" class="btn btn-sm btn-warn" id="btn-transient-pulse" data-i18n="btnTransientPulse"></button>
            </div>
          </div>

          <div class="action-card">
            <div class="action-card-title">
              <span data-i18n="cardChatTitle"></span>
              <span class="chip ok" data-i18n="cardChatBadge"></span>
            </div>
            <form class="compose" id="form-chat">
              <input class="text-input" id="input-chat" data-i18n-placeholder="inputChatPlaceholder">
              <button class="btn btn-sm" id="btn-send-chat" type="submit" data-i18n="btnSendChat"></button>
            </form>
          </div>
        </div>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 2: WuKongIM CMD Channel -->
      <article class="stage-card channel">
        <div class="card-head">
          <span class="card-title" data-i18n="colChannelTitle"></span>
          <span class="chip ok" id="isolation-chip"></span>
        </div>
        <div class="gauge-grid">
          <div class="gauge">
            <div class="gauge-val blue" id="g-pending">0</div>
            <div class="gauge-lbl" data-i18n="gaugePending"></div>
          </div>
          <div class="gauge">
            <div class="gauge-val ok" id="g-acked">0</div>
            <div class="gauge-lbl" data-i18n="gaugeAcked"></div>
          </div>
          <div class="gauge">
            <div class="gauge-val warn" id="g-unread">0</div>
            <div class="gauge-lbl" data-i18n="gaugeUnread"></div>
          </div>
        </div>
        <div class="card-sub" data-i18n="colChannelSub"></div>
        <div class="queue-feed" id="queue-feed">
          <div class="empty-hint" data-i18n="queueEmptyHint"></div>
        </div>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 3: User App UI -->
      <article class="stage-card app-online" id="card-app">
        <div class="card-head">
          <span class="card-title" data-i18n="colAppTitle"></span>
          <div class="card-head-actions">
            <span class="chip ok" id="app-status"></span>
            <button type="button" class="btn btn-xs btn-warn" id="btn-app-offline" data-i18n="btnAppOffline"></button>
            <button type="button" class="btn btn-xs btn-primary hidden" id="btn-app-online" data-i18n="btnAppOnline"></button>
          </div>
        </div>

        <div class="app-preview" id="app-preview">
          <div class="preview-head">
            <strong class="preview-title" data-i18n="orderTitle"></strong>
            <span class="chip" id="theme-chip"></span>
          </div>
          <div class="promo-banner hidden" id="promo-banner"></div>
          <div class="pulse-toast hidden" id="pulse-toast"></div>
          <div class="order-card">
            <div class="stepper-label" data-i18n="stepperLabel"></div>
            <div class="stepper" id="order-stepper"></div>
          </div>
        </div>

        <div class="chat-inbox">
          <div class="inbox-head">
            <strong class="inbox-title" data-i18n="chatInboxTitle"></strong>
            <div class="inbox-head-actions">
              <span class="chip" id="chat-unread-chip"></span>
              <button type="button" class="btn btn-xs" id="btn-clear-unread" disabled data-i18n="btnClearUnread"></button>
            </div>
          </div>
          <div class="chat-list" id="chat-list">
            <div class="empty-hint compact" data-i18n="chatEmptyHint"></div>
          </div>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span class="drawer-summary-text" data-i18n="drawerSummary"></span>
        <span class="chip" id="dev-log-count"></span>
      </summary>
      <div class="drawer-body">
        <div class="dev-row">
          <span class="chip mono" id="dev-sysuid"></span>
          <span class="chip mono" id="dev-cmd-ch"></span>
          <span class="chip mono" id="dev-convs"></span>
        </div>
        <div class="log-list" id="log-list">
          <div class="empty-hint" data-i18n="logEmptyHint"></div>
        </div>
      </div>
    </details>
  </div>
`;

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;

// Initialize pre-filled inputs once on mount.
($<HTMLInputElement>('input-banner')).value = lastDefaultBanner;
($<HTMLInputElement>('input-chat')).value = lastDefaultChat;

function renderNarrator(): void {
  const el = $('narrator-text');
  el.className = `narrator-text ${narratorState.tone}`;
  const params: Record<string, string | number> = { ...(narratorState.params || {}) };
  if (narratorState.stepIndex !== undefined) {
    params.step = orderStepLabel(narratorState.stepIndex);
  }
  el.textContent = t(narratorState.key, params);
}

function setNarrator(
  tone: NarratorState['tone'],
  key: CmdI18nKey,
  params?: Record<string, string | number>,
  stepIndex?: number,
): void {
  narratorState = { tone, key, params, stepIndex };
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
  el.textContent = 'key' in errorState ? t(errorState.key, errorState.params) : errorState.raw;
}

function setError(next: ErrorState): void {
  errorState = next;
  renderError();
}

function addLog(
  tone: LogEntry['tone'],
  key: CmdI18nKey,
  params?: Record<string, string | number>,
  source?: 'live' | 'sync',
): void {
  logs.unshift({ ts: Date.now(), tone, key, params, source });
  if (logs.length > 60) logs.length = 60;
  renderLogs();
}

function addActivity(item: Omit<ActivityItem, 'ts'>): void {
  activity.unshift({ ...item, ts: Date.now() });
  if (activity.length > 30) activity.length = 30;
}

function renderLogs(): void {
  $('dev-log-count').textContent = t('devLogCount', { count: logs.length });
  const el = $('log-list');
  if (logs.length === 0) {
    el.innerHTML = `<div class="empty-hint">${esc(t('logEmptyHint'))}</div>`;
    return;
  }
  el.innerHTML = logs.map((l) => {
    const params: Record<string, string | number> = { ...(l.params || {}) };
    if (l.source) {
      params.source = l.source === 'sync' ? t('logSourceSync') : t('logSourceLive');
    }
    const text = t(l.key, params);
    return `<div class="log-row ${l.tone}"><span class="mono log-time">${esc(formatTime(l.ts))}</span>${esc(text)}</div>`;
  }).join('');
}

function applyStaticTranslations(): void {
  document.title = t('pageTitle');
  bindLanguageSwitcher(app);

  app.querySelectorAll<HTMLElement>('[data-i18n]').forEach((el) => {
    const key = el.dataset.i18n as CmdI18nKey | undefined;
    if (key) el.textContent = t(key);
  });

  app.querySelectorAll<HTMLInputElement>('[data-i18n-placeholder]').forEach((el) => {
    const key = el.dataset.i18nPlaceholder as CmdI18nKey | undefined;
    if (key) el.placeholder = t(key);
  });

  const bannerInput = $<HTMLInputElement>('input-banner');
  const nextBannerDefault = t('inputBannerDefault');
  if (bannerInput.value === lastDefaultBanner) {
    bannerInput.value = nextBannerDefault;
  }
  lastDefaultBanner = nextBannerDefault;

  const chatInput = $<HTMLInputElement>('input-chat');
  const nextChatDefault = t('inputChatDefault');
  if (chatInput.value === lastDefaultChat) {
    chatInput.value = nextChatDefault;
  }
  lastDefaultChat = nextChatDefault;
}

async function apiFetch<T>(path: string, opts: { method?: string; body?: unknown; auth?: boolean } = {}): Promise<T> {
  const headers: Record<string, string> = {
    ...demoLangHeaders(),
  };
  if (opts.body !== undefined) headers['Content-Type'] = 'application/json';
  if (opts.auth && session) headers.Authorization = `Bearer ${session.sessionToken}`;
  const payloadBody =
    opts.body !== undefined && typeof opts.body === 'object' && opts.body !== null && !Array.isArray(opts.body)
      ? { lang: getDemoLocale(), ...(opts.body as Record<string, unknown>) }
      : opts.body;
  const res = await fetch(`${backendBase}${path}`, {
    method: opts.method || 'GET',
    headers,
    body: payloadBody !== undefined ? JSON.stringify(payloadBody) : undefined,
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
    const nextStep = payload.step !== undefined ? Number(payload.step) : Math.min(orderStep + 1, ORDER_STEP_KEYS.length - 1);
    orderStep = Math.max(0, Math.min(ORDER_STEP_KEYS.length - 1, nextStep));
  } else if (cmdType === 'toggle_theme') {
    if (payload.theme === 'dark') appDarkTheme = true;
    else if (payload.theme === 'light') appDarkTheme = false;
    else appDarkTheme = !appDarkTheme;
  } else if (cmdType === 'flash_banner') {
    const bannerText = String(payload.detail || payload.title || '');
    promoBanner = bannerText;
    promoBannerPresetKey = detectBannerPresetKey(bannerText);
  }
  addLog(
    source === 'sync' ? 'blue' : 'ok',
    'logExecCmd',
    { cmdType, detail: String(payload.title || payload.detail || '') },
    source,
  );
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
  $('top-status').textContent = busy
    ? t('statusPreparing')
    : userStatus === 'connecting'
      ? t('statusConnecting')
      : online
        ? t('statusOnline')
        : t('statusOffline');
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
  $('isolation-chip').textContent = t(
    inspectData.cmdPollutedCount === 0 ? 'isolationChip' : 'isolationChipWarn',
    { count: inspectData.cmdPollutedCount },
  );

  // Queue feed
  const qf = $('queue-feed');
  if (activity.length === 0) {
    qf.innerHTML = `<div class="empty-hint">${esc(t('queueEmptyHint'))}</div>`;
  } else {
    qf.innerHTML = activity.map((a) => {
      const badge = t(a.badgeKey, a.badgeParams);
      const textParams: Record<string, string | number> = { ...(a.textParams || {}) };
      if (a.stepIndex !== undefined) textParams.step = orderStepLabel(a.stepIndex);
      if (a.themeValue !== undefined) textParams.theme = a.themeValue === 'dark' ? t('themeFullDark') : t('themeFullLight');
      if (a.pulseTs !== undefined) textParams.text = t('presetTransientText', { time: formatTime(a.pulseTs) });
      const text = t(a.textKey, textParams);
      return `
        <div class="queue-item ${a.kind}">
          <div class="queue-item-head">
            <strong>${esc(badge)}</strong>
            <span class="mono queue-item-time">${esc(formatTime(a.ts))}</span>
          </div>
          <div class="queue-item-body">${esc(text)}</div>
        </div>
      `;
    }).join('');
  }

  // App card
  $('card-app').className = `stage-card ${online ? 'app-online' : 'app-offline'}`;
  $('app-status').className = online ? 'chip ok' : 'chip warn';
  $('app-status').textContent = online ? t('appStatusOnline') : t('appStatusOffline');
  $('btn-app-offline').classList.toggle('hidden', !online);
  $('btn-app-online').classList.toggle('hidden', online);

  $('app-preview').className = `app-preview ${appDarkTheme ? 'dark' : ''}`;
  $('theme-chip').textContent = appDarkTheme ? t('themeDark') : t('themeLight');

  const pb = $('promo-banner');
  const activeBannerText = promoBannerPresetKey ? t(promoBannerPresetKey) : promoBanner;
  pb.classList.toggle('hidden', !activeBannerText);
  pb.textContent = activeBannerText;

  const pt = $('pulse-toast');
  const activePulseText = lastPulsePresetTs !== null
    ? t('presetTransientText', { time: formatTime(lastPulsePresetTs) })
    : lastPulseText;
  pt.classList.toggle('hidden', !activePulseText);
  pt.textContent = activePulseText ? t('pulseToastPrefix', { text: activePulseText }) : '';

  $('order-stepper').innerHTML = ORDER_STEP_KEYS.map((key, idx) => {
    const cls = idx < orderStep ? 'done' : idx === orderStep ? 'active' : '';
    return `<div class="step-node ${cls}">${esc(t(key))}</div>`;
  }).join('');

  $('chat-unread-chip').textContent = t('chatUnreadChip', { count: inspectData.chatUnreadCount });
  $('chat-unread-chip').className = inspectData.chatUnreadCount > 0 ? 'chip warn' : 'chip';
  ($<HTMLButtonElement>('btn-clear-unread')).disabled = inspectData.chatUnreadCount === 0;
  const cl = $('chat-list');
  if (chatMessages.length === 0) {
    cl.innerHTML = `<div class="empty-hint compact">${esc(t('chatEmptyHint'))}</div>`;
  } else {
    cl.innerHTML = chatMessages.map((m) => `
      <div class="chat-row">
        <span class="chat-tag">${esc(m.source === 'recovered' ? t('chatTagRecovered') : t('chatTagLive'))}</span>${esc(m.content)}
      </div>
    `).join('');
    cl.scrollTop = cl.scrollHeight;
  }

  $('dev-sysuid').textContent = t('devSysUid', { value: session ? session.sysUid : '-' });
  $('dev-cmd-ch').textContent = t('devCmdChannel', { value: session ? session.cmdChannelId : '-' });
  $('dev-convs').textContent = t('devConvs', { value: JSON.stringify(inspectData.conversations) });
}

function renderAllTranslations(): void {
  applyStaticTranslations();
  renderNarrator();
  renderError();
  renderLogs();
  syncUI();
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
    addLog('ok', 'logSyncAck', { seq: synced.maxSeq, acked: ack.ackedSeq });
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
        const receivedText = String(payload.text || t('pulseFallback'));
        lastPulseText = receivedText;
        if (lastPulsePresetTs !== null && receivedText !== t('presetTransientText', { time: formatTime(lastPulsePresetTs) })) {
          lastPulsePresetTs = null;
        }
        addLog('warn', 'logTransientRecv', { text: receivedText });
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
    if (replayed > 0) {
      setNarrator('ok', 'narratorReplayed', { count: replayed });
    } else {
      setNarrator('ok', 'narratorReconnectedUpToDate');
    }
    syncUI();
  }
}

function disconnectUserApp(): void {
  userClient?.close();
  userClient = null;
  userStatus = 'disconnected';
  lastPulseText = '';
  lastPulsePresetTs = null;
  setNarrator('warn', 'narratorOffline');
  addLog('warn', 'logAppDisconnect');
  syncUI();
}

async function runAction(fn: () => Promise<void>): Promise<void> {
  try {
    setError(null);
    await fn();
  } catch (err) {
    setError({ key: 'errActionFailed', params: { message: err instanceof Error ? err.message : String(err) } });
  }
}

async function sendOrderCmd(): Promise<void> {
  if (!session) return;
  const nextStep = (orderStep + 1) % ORDER_STEP_KEYS.length;
  const label = orderStepLabel(nextStep);
  const res = await apiFetch<{ messageSeq: number }>(`/cmddemo/api/sessions/${session.sessionId}/push-cmd`, {
    method: 'POST',
    auth: true,
    body: { cmdType: 'order_progress', step: nextStep, title: t('cmdTitleOrder', { step: label }) },
  });
  addActivity({
    kind: 'cmd',
    badgeKey: 'actCmdBadge',
    badgeParams: { seq: res.messageSeq },
    textKey: 'actOrderText',
    stepIndex: nextStep,
  });
  done.order = true;
  if (userStatus === 'connected') {
    setNarrator('ok', 'narratorOrderOnline', undefined, nextStep);
  } else {
    setNarrator('blue', 'narratorOrderOffline', { seq: res.messageSeq }, nextStep);
  }
  await refreshInspect();
}

async function sendThemeCmd(): Promise<void> {
  if (!session) return;
  const targetTheme: 'dark' | 'light' = appDarkTheme ? 'light' : 'dark';
  const res = await apiFetch<{ messageSeq: number }>(`/cmddemo/api/sessions/${session.sessionId}/push-cmd`, {
    method: 'POST',
    auth: true,
    body: {
      cmdType: 'toggle_theme',
      theme: targetTheme,
      title: t('cmdTitleTheme', { theme: targetTheme === 'dark' ? t('themeNameDark') : t('themeNameLight') }),
    },
  });
  addActivity({
    kind: 'cmd',
    badgeKey: 'actCmdBadge',
    badgeParams: { seq: res.messageSeq },
    textKey: 'actThemeText',
    themeValue: targetTheme,
  });
  done.theme = true;
  if (userStatus === 'connected') {
    setNarrator('ok', 'narratorThemeOnline');
  } else {
    setNarrator('blue', 'narratorThemeOffline', { seq: res.messageSeq });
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
    body: { cmdType: 'flash_banner', title: t('cmdTitleBanner'), detail: text },
  });
  addActivity({
    kind: 'cmd',
    badgeKey: 'actCmdBadge',
    badgeParams: { seq: res.messageSeq },
    textKey: 'actBannerText',
    textParams: { text },
  });
  done.theme = true;
  await refreshInspect();
}

async function sendTransientPulse(): Promise<void> {
  if (!session) return;
  const ts = Date.now();
  const text = t('presetTransientText', { time: formatTime(ts) });
  lastPulsePresetTs = ts;
  await apiFetch(`/cmddemo/api/sessions/${session.sessionId}/push-transient`, {
    method: 'POST',
    auth: true,
    body: { text },
  });
  addActivity({
    kind: 'transient',
    badgeKey: 'actTransientBadge',
    textKey: 'actTransientText',
    pulseTs: ts,
  });
  if (userStatus !== 'connected') {
    lastPulsePresetTs = null;
    setNarrator('warn', 'narratorPulseOffline');
  } else {
    setNarrator('warn', 'narratorPulseOnline');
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
  addActivity({
    kind: 'chat',
    badgeKey: 'actChatBadge',
    badgeParams: { seq: res.messageSeq },
    textKey: 'actChatText',
    textParams: { text },
  });
  done.chat = true;
  setNarrator('ok', 'narratorChatSent');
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
  setError(null);
  teardown();
  if (session) {
    void apiFetch(`/cmddemo/api/sessions/${session.sessionId}`, { method: 'DELETE', auth: true }).catch(() => {});
  }
  session = null;
  orderStep = 0;
  appDarkTheme = false;
  promoBanner = '';
  promoBannerPresetKey = null;
  lastPulseText = '';
  lastPulsePresetTs = null;
  executedCmdIds.clear();
  chatMessages = [];
  activity = [];
  logs = [];
  done.order = false;
  done.theme = false;
  done.offline = false;
  done.chat = false;
  setNarrator('', 'narratorInit');
  renderLogs();
  syncUI();

  try {
    session = await apiFetch<SessionBootstrap>('/cmddemo/api/sessions', { method: 'POST', body: {} });
    addLog('ok', 'logSessionReady', { sysUid: session.sysUid, cmdChannelId: session.cmdChannelId });
    await connectUserApp(false);
    await refreshInspect();
    setNarrator('', 'narratorReady');
  } catch (err) {
    setError({ key: 'errStartFailed', params: { message: err instanceof Error ? err.message : String(err) } });
    setNarrator('err', 'narratorStartFailed');
  } finally {
    busy = false;
    syncUI();
  }
}

// Reactive locale switching without dropping WebSocket connections or resetting the session.
onDemoLocaleChange(() => {
  renderAllTranslations();
  if (session) {
    void refreshInspect();
  }
});

// Apply initial translations & bind language switcher once.
renderAllTranslations();

// Bind static DOM listeners ONCE.
$('btn-restart').onclick = () => void startDemo();
$('btn-cmd-order').onclick = () => void runAction(sendOrderCmd);
$('btn-cmd-theme').onclick = () => void runAction(sendThemeCmd);
$('form-banner').onsubmit = (ev) => { ev.preventDefault(); void runAction(() => sendBannerCmd()); };
$('btn-transient-pulse').onclick = () => void runAction(sendTransientPulse);
$('form-chat').onsubmit = (ev) => { ev.preventDefault(); void runAction(() => sendNormalChat()); };
$('btn-app-offline').onclick = () => disconnectUserApp();
$('btn-app-online').onclick = () => void runAction(() => connectUserApp(true));
$('btn-clear-unread').onclick = () => void runAction(clearChatUnread);

$('q-order').onclick = () => void runAction(sendOrderCmd);
$('q-theme').onclick = () => void runAction(async () => {
  await sendThemeCmd();
  await sendBannerCmd(t('presetBannerQuick'));
});
$('q-offline').onclick = () => void runAction(async () => {
  if (!session) return;
  if (userStatus === 'connected') {
    disconnectUserApp();
    await new Promise((r) => setTimeout(r, 350));
  }
  await apiFetch(`/cmddemo/api/sessions/${session.sessionId}/push-cmd`, {
    method: 'POST',
    auth: true,
    body: { cmdType: 'order_progress', step: 1, title: t('presetOffline1Title') },
  });
  await apiFetch(`/cmddemo/api/sessions/${session.sessionId}/push-cmd`, {
    method: 'POST',
    auth: true,
    body: { cmdType: 'order_progress', step: 2, title: t('presetOffline2Title') },
  });
  await apiFetch(`/cmddemo/api/sessions/${session.sessionId}/push-cmd`, {
    method: 'POST',
    auth: true,
    body: { cmdType: 'flash_banner', title: t('presetOffline3Title'), detail: t('presetOffline3Detail') },
  });
  await sendTransientPulse();
  addActivity({
    kind: 'cmd',
    badgeKey: 'actOfflineBatchBadge',
    textKey: 'actOfflineBatchText',
  });
  done.offline = true;
  await refreshInspect();
  setNarrator('blue', 'narratorQuickOffline');
});
$('q-chat').onclick = () => void runAction(() => sendNormalChat(t('presetQuickChat', { time: formatTime(Date.now()) })));

void startDemo();
