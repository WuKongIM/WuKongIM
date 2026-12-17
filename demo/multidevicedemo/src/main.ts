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
import { isDefaultPeerMessage, isDefaultReasonText, t } from './i18n';
import { DeviceWSClient, decodeMessageText, reasonName, type DisconnectFrame, type RecvFrame } from './wsClient';

initDemoLocale();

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

type FeedSenderKind = 'self_history' | 'peer' | 'self_echo' | 'self_own' | 'failed_banned' | 'failed_other';
type FeedMetaKind = 'history_sync' | 'self_echo' | 'realtime' | 'own_synced' | 'error_code';

interface FeedMessage {
  id: string;
  messageId?: string;
  clientMsgNo?: string;
  messageSeq: number;
  kind: 'peer' | 'own' | 'echo' | 'failed';
  senderKind: FeedSenderKind;
  metaKind: FeedMetaKind;
  content: string;
  reasonCode?: number;
  reasonText?: string;
}

interface HistoryRow {
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  fromUid: string;
  content: string;
}

interface LogEntry {
  timestamp: Date;
  tone: 'ok' | 'kick' | 'warn' | 'info';
  render: () => string;
}

type BannerState =
  | null
  | { kind: 'offline' | 'conflict' | 'revoked' | 'kicked_session' | 'auth_rejected' }
  | { kind: 'raw'; text: string };

interface TerminalState {
  info: DeviceInfo;
  status: 'disconnected' | 'connecting' | 'connected' | 'kicked' | 'auth_failed';
  banner: BannerState;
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
let narrator: { tone: '' | 'ok' | 'warn' | 'err'; render: () => string } = {
  tone: '',
  render: () => t('narratorBooting'),
};
let errorState: { render: () => string } | null = null;
const done = { sync: false, kickPhone: false, revokePc: false, ban: false };

function esc(value: unknown): string {
  return String(value ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function formatClock(date: Date = new Date()): string {
  return date.toLocaleTimeString(getDemoLocale(), {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  });
}

function flagLabel(flag: number): string {
  if (flag === 0) return t('flagApp');
  if (flag === 1) return t('flagWeb');
  if (flag === 2) return t('flagPc');
  return t('flagOther', { flag });
}

function deviceLabel(key: string, fallback?: string): string {
  switch (key) {
    case 'app1': return t('devApp1');
    case 'app2': return t('devApp2');
    case 'pc1': return t('devPc1');
    case 'web1': return t('devWeb1');
    case 'web2': return t('devWeb2');
    default: return fallback || key;
  }
}

function renderBannerText(banner: BannerState): string {
  if (!banner) return '';
  switch (banner.kind) {
    case 'offline': return t('bannerOffline');
    case 'conflict': return t('bannerConflict');
    case 'revoked': return t('bannerRevoked');
    case 'kicked_session': return t('bannerKickedSession');
    case 'auth_rejected': return t('bannerAuthRejected');
    case 'raw': return banner.text;
  }
}

function renderFeedSender(msg: FeedMessage): string {
  switch (msg.senderKind) {
    case 'self_history': return t('senderSelfHistory');
    case 'peer': return t('peerName');
    case 'self_echo': return t('senderSelfEcho');
    case 'self_own': return t('senderSelfOwn');
    case 'failed_banned': return t('senderFailedBanned');
    case 'failed_other': return t('senderFailedOther', { reason: msg.reasonText || '' });
  }
}

function renderFeedMeta(msg: FeedMessage): string {
  switch (msg.metaKind) {
    case 'history_sync': return t('metaHistorySync');
    case 'self_echo': return t('metaSelfEcho');
    case 'realtime': return t('metaRealtime');
    case 'own_synced': return t('metaOwnSynced');
    case 'error_code': return t('metaErrorCode', { code: msg.reasonCode ?? 0 });
  }
}

// Mount static shell & all <input> elements ONCE so polling/WS updates NEVER interrupt typing or IME.
app.innerHTML = `
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" data-demo-home href="${esc(homeHref)}"><span aria-hidden="true">←</span><span id="home-link-label"></span></a>
        ${renderLanguageSwitcherHTML()}
        <div class="brand-pill"><span class="brand-badge">W</span><span id="brand-title"></span></div>
        <span class="chip" id="top-online"></span>
        <span class="chip err hidden" id="top-ban"></span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart"></button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text"></p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-sync"></button>
        <button type="button" class="quick-btn" id="q-phone-kick"></button>
        <button type="button" class="quick-btn" id="q-revoke-pc"></button>
        <button type="button" class="quick-btn" id="q-ban"></button>
      </div>
    </section>

    <section class="peer-bar">
      <div class="peer-left">
        <strong>👤 <span id="peer-name-label"></span></strong>
        <span class="unread-pill" id="unread-badge"></span>
        <button type="button" class="btn btn-sm" id="btn-clear-unread" disabled></button>
      </div>
      <form class="peer-form" id="peer-form">
        <input class="text-input" id="peer-input" value="${esc(t('peerDefaultMsg'))}" placeholder="${esc(t('peerInputPlaceholder'))}">
        <button class="btn btn-primary" id="btn-peer-send" type="submit"></button>
      </form>
    </section>

    <section class="device-grid">
      <!-- Column 1: Phone (old vs new, single-active Master) -->
      <article class="device-card" id="card-phone">
        <div class="device-head">
          <div class="device-row">
            <span class="device-title" id="title-phone"></span>
            <span class="chip" id="status-phone"></span>
          </div>
          <div class="device-rule" id="rule-phone"></div>
        </div>
        <div class="tab-strip">
          <button type="button" class="tab-btn active" id="tab-app1"><span id="label-tab-app1"></span> <span id="dot-app1">○</span></button>
          <button type="button" class="tab-btn" id="tab-app2"><span id="label-tab-app2"></span> <span id="dot-app2">○</span></button>
        </div>
        <div class="alert-box hidden" id="banner-phone"></div>
        <div class="feed" id="feed-phone"></div>
        <form class="compose" id="form-phone">
          <input class="text-input" id="input-phone">
          <button class="btn btn-sm btn-primary" id="send-phone" type="submit"></button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-sm btn-primary hidden" id="btn-phone-connect"></button>
          <button type="button" class="btn btn-sm hidden" id="btn-phone-offline"></button>
          <button type="button" class="btn btn-sm btn-warn" id="btn-phone-switch"></button>
          <button type="button" class="btn btn-sm hidden" id="btn-phone-reissue"></button>
        </div>
      </article>

      <!-- Column 2: PC (cross-platform coexistence + device revocation) -->
      <article class="device-card" id="card-pc">
        <div class="device-head">
          <div class="device-row">
            <span class="device-title" id="title-pc"></span>
            <span class="chip" id="status-pc"></span>
          </div>
          <div class="device-rule" id="rule-pc"></div>
        </div>
        <div class="alert-box hidden" id="banner-pc"></div>
        <div class="feed" id="feed-pc"></div>
        <form class="compose" id="form-pc">
          <input class="text-input" id="input-pc">
          <button class="btn btn-sm btn-primary" id="send-pc" type="submit"></button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-sm btn-primary hidden" id="btn-pc-connect"></button>
          <button type="button" class="btn btn-sm hidden" id="btn-pc-offline"></button>
          <button type="button" class="btn btn-sm btn-danger" id="btn-pc-revoke"></button>
          <button type="button" class="btn btn-sm hidden" id="btn-pc-reissue"></button>
        </div>
      </article>

      <!-- Column 3: Web (Slave multi-tab coexistence + session kick) -->
      <article class="device-card" id="card-web">
        <div class="device-head">
          <div class="device-row">
            <span class="device-title" id="title-web"></span>
            <span class="chip" id="status-web"></span>
          </div>
          <div class="device-rule" id="rule-web"></div>
        </div>
        <div class="tab-strip">
          <button type="button" class="tab-btn active" id="tab-web1"><span id="label-tab-web1"></span> <span id="dot-web1">○</span></button>
          <button type="button" class="tab-btn" id="tab-web2"><span id="label-tab-web2"></span> <span id="dot-web2">○</span></button>
        </div>
        <div class="alert-box hidden" id="banner-web"></div>
        <div class="feed" id="feed-web"></div>
        <form class="compose" id="form-web">
          <input class="text-input" id="input-web">
          <button class="btn btn-sm btn-primary" id="send-web" type="submit"></button>
        </form>
        <div class="card-foot">
          <button type="button" class="btn btn-sm btn-primary hidden" id="btn-web-connect"></button>
          <button type="button" class="btn btn-sm hidden" id="btn-web-offline"></button>
          <button type="button" class="btn btn-sm btn-warn hidden" id="btn-web-kick-session"></button>
          <button type="button" class="btn btn-sm hidden" id="btn-web-reissue"></button>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span id="dev-drawer-title"></span>
        <span class="chip" id="dev-route-summary"></span>
      </summary>
      <div class="drawer-body">
        <div class="dev-row">
          <span class="chip mono" id="dev-uid">UID: -</span>
          <span class="chip mono" id="dev-ban-ver">send_ban_version: 0</span>
          <button type="button" class="btn btn-sm btn-danger" id="btn-kick-all"></button>
          <button type="button" class="btn btn-sm" id="btn-reissue-all"></button>
        </div>
        <div class="dev-row">
          <label class="dev-label" for="input-reason-code" id="label-reason-code"></label>
          <input class="text-input reason-code-input" type="number" min="0" max="255" id="input-reason-code" value="130">
          <input class="text-input reason-text-input" id="input-reason-text" value="${esc(t('defaultReasonText'))}" placeholder="${esc(t('placeholderReasonText'))}">
          <button type="button" class="btn btn-sm" id="btn-refresh-routes"></button>
        </div>
        <div class="route-grid" id="route-grid"></div>
        <div class="log-list" id="log-list"></div>
      </div>
    </details>
  </div>
`;

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;

bindLanguageSwitcher(app);

function renderNarrator(): void {
  const el = $('narrator-text');
  el.className = `narrator-text ${narrator.tone}`;
  el.textContent = narrator.render();
}

function setNarrator(tone: '' | 'ok' | 'warn' | 'err', render: () => string): void {
  narrator = { tone, render };
  renderNarrator();
}

function renderError(): void {
  const el = $('error-bar');
  const text = errorState ? errorState.render() : '';
  el.classList.toggle('hidden', !text);
  el.textContent = text;
}

function setError(render: (() => string) | string): void {
  if (!render) {
    errorState = null;
  } else if (typeof render === 'string') {
    errorState = { render: () => render };
  } else {
    errorState = { render };
  }
  renderError();
}

function addLog(tone: LogEntry['tone'], render: () => string): void {
  logs.unshift({ timestamp: new Date(), tone, render });
  if (logs.length > 60) logs.length = 60;
  renderLogs();
}

function applyStaticTranslations(): void {
  const current = getDemoLocale();
  document.title = t('pageTitle');

  const langSelect = app.querySelector<HTMLSelectElement>('select[data-demo-lang-select]');
  if (langSelect) {
    langSelect.value = current;
    langSelect.setAttribute('aria-label', LANGUAGE_SWITCHER_ARIA[current]);
  }

  $('home-link-label').textContent = t('backHome');
  $('brand-title').textContent = t('brandTitle');
  $('top-ban').textContent = t('badgeAccountBanned');
  $('btn-restart').textContent = t('btnRestart');

  $('q-sync').textContent = t('qSync');
  $('q-phone-kick').textContent = t('qPhoneKick');
  $('q-revoke-pc').textContent = t('qRevokePc');

  $('peer-name-label').textContent = t('peerName');
  $('btn-clear-unread').textContent = t('btnClearUnread');
  const peerInput = $<HTMLInputElement>('peer-input');
  peerInput.placeholder = t('peerInputPlaceholder');
  if (isDefaultPeerMessage(peerInput.value)) {
    peerInput.value = t('peerDefaultMsg');
  }
  $('btn-peer-send').textContent = t('btnPeerSend');

  $('title-phone').textContent = t('cardPhoneTitle');
  $('rule-phone').textContent = t('cardPhoneRule');
  $('label-tab-app1').textContent = t('tabApp1');
  $('label-tab-app2').textContent = t('tabApp2');
  $('send-phone').textContent = t('btnSend');
  $('btn-phone-offline').textContent = t('btnSimulateOffline');
  $('btn-phone-reissue').textContent = t('btnRestoreAuth');

  $('title-pc').textContent = t('cardPcTitle');
  $('rule-pc').textContent = t('cardPcRule');
  $('send-pc').textContent = t('btnSend');
  $('btn-pc-offline').textContent = t('btnSimulateOffline');
  $('btn-pc-revoke').textContent = t('btnPcRevoke');
  $('btn-pc-reissue').textContent = t('btnReissue');

  $('title-web').textContent = t('cardWebTitle');
  $('rule-web').textContent = t('cardWebRule');
  $('label-tab-web1').textContent = t('tabWeb1');
  $('label-tab-web2').textContent = t('tabWeb2');
  $('send-web').textContent = t('btnSend');
  $('btn-web-connect').textContent = t('btnReconnectSync');
  $('btn-web-offline').textContent = t('btnSimulateOffline');
  $('btn-web-kick-session').textContent = t('btnWebKickSession');
  $('btn-web-reissue').textContent = t('btnRestoreAuth');

  $('dev-drawer-title').textContent = t('devDrawerTitle');
  $('btn-kick-all').textContent = t('btnKickAll');
  $('btn-reissue-all').textContent = t('btnReissueAll');
  $('label-reason-code').textContent = t('labelReasonCode');
  const reasonInput = $<HTMLInputElement>('input-reason-text');
  reasonInput.placeholder = t('placeholderReasonText');
  if (isDefaultReasonText(reasonInput.value)) {
    reasonInput.value = t('defaultReasonText');
  }
  $('btn-refresh-routes').textContent = t('btnRefreshRoutes');
}

function renderLogs(): void {
  const el = $('log-list');
  if (logs.length === 0) {
    el.innerHTML = `<div class="empty-hint">${esc(t('emptyLogs'))}</div>`;
    return;
  }
  el.innerHTML = logs.map((l) => `<div class="log-row ${l.tone}"><span class="mono log-time">${esc(formatClock(l.timestamp))}</span>${esc(l.render())}</div>`).join('');
}

function renderRoutes(): void {
  $('dev-route-summary').textContent = t('devRouteSummary', { count: onlineRoutes.length });
  const grid = $('route-grid');
  if (onlineRoutes.length === 0) {
    grid.innerHTML = `<div class="empty-hint">${esc(t('emptyRoutes'))}</div>`;
    return;
  }
  grid.innerHTML = onlineRoutes.map((r) => `
    <div class="route-card">
      <div class="route-meta">
        <div><strong>${esc(flagLabel(r.device_flag))}</strong> · <span class="mono">${esc(r.device_id)}</span></div>
        <div class="mono route-session-id">session_id = ${esc(r.session_id)}</div>
      </div>
      <button type="button" class="btn btn-sm btn-warn" data-route-kick="${esc(r.session_id)}" data-route-label="${esc(r.device_id)}">${esc(t('btnKickSession'))}</button>
    </div>
  `).join('');
  grid.querySelectorAll<HTMLElement>('[data-route-kick]').forEach((btn) => {
    btn.onclick = () => {
      if (btn.dataset.routeKick) void kickSession(btn.dataset.routeKick, btn.dataset.routeLabel || btn.dataset.routeKick);
    };
  });
}

function renderFeedHTML(messages: FeedMessage[], emptyText: string): string {
  if (messages.length === 0) return `<div class="empty-hint">${esc(emptyText)}</div>`;
  return messages.map((m) => `
    <div class="bubble ${m.kind}">
      <div class="bubble-meta">${esc(renderFeedSender(m))} · ${esc(renderFeedMeta(m))}</div>
      <div class="bubble-body">${esc(m.content)}</div>
    </div>
  `).join('');
}

function syncPhoneCard(): void {
  const a1 = terminals.get('app1');
  const a2 = terminals.get('app2');
  const active = terminals.get(activePhoneKey);
  if (!a1 || !a2 || !active) {
    $('status-phone').textContent = t('statusConnecting');
    $('feed-phone').innerHTML = `<div class="empty-hint">${esc(t('phoneEmptyOnline'))}</div>`;
    $<HTMLInputElement>('input-phone').placeholder = t('phoneInputOnline');
    $('btn-phone-switch').textContent = t('btnPhoneSwitchNew');
    return;
  }

  $('tab-app1').className = `tab-btn ${activePhoneKey === 'app1' ? 'active' : ''} ${a1.status === 'kicked' ? 'kicked' : ''}`;
  $('tab-app2').className = `tab-btn ${activePhoneKey === 'app2' ? 'active' : ''} ${a2.status === 'kicked' ? 'kicked' : ''}`;
  $('dot-app1').textContent = a1.status === 'connected' ? '●' : a1.status === 'kicked' ? t('dotKicked') : '○';
  $('dot-app2').textContent = a2.status === 'connected' ? '●' : a2.status === 'kicked' ? t('dotKicked') : '○';

  const online = active.status === 'connected';
  $('card-phone').className = `device-card ${online ? 'online' : active.status === 'kicked' ? 'kicked' : active.status === 'auth_failed' ? 'warn' : ''}`;
  const st = $('status-phone');
  st.className = online ? 'chip ok' : active.status === 'kicked' ? 'chip err' : 'chip';
  st.textContent = online
    ? (activePhoneKey === 'app1' ? t('phoneStatusOldOnline') : t('phoneStatusNewOnline'))
    : active.status === 'kicked'
      ? t('phoneStatusKicked')
      : t('phoneStatusSignedOut');

  const banner = $('banner-phone');
  const bannerText = renderBannerText(active.banner);
  banner.className = bannerText ? `alert-box ${active.status === 'auth_failed' ? 'warn' : ''}` : 'alert-box hidden';
  banner.textContent = bannerText;

  const feed = $('feed-phone');
  feed.innerHTML = renderFeedHTML(active.messages, online ? t('phoneEmptyOnline') : t('phoneEmptyOffline'));
  feed.scrollTop = feed.scrollHeight;

  const input = $<HTMLInputElement>('input-phone');
  input.disabled = !online;
  input.placeholder = online ? t('phoneInputOnline') : t('phoneInputOffline');
  ($<HTMLButtonElement>('send-phone')).disabled = !online;

  const otherKey = activePhoneKey === 'app1' ? 'app2' : 'app1';
  $('btn-phone-connect').classList.toggle('hidden', online);
  $('btn-phone-connect').textContent = active.status === 'kicked' ? t('btnPhoneReconnectKick') : t('btnPhoneConnect');
  $('btn-phone-offline').classList.toggle('hidden', !online);
  $('btn-phone-switch').textContent = otherKey === 'app2' ? t('btnPhoneSwitchNew') : t('btnPhoneSwitchOld');
  $('btn-phone-reissue').classList.toggle('hidden', !active.info.revoked);
}

function syncPcCard(): void {
  const pc = terminals.get('pc1');
  if (!pc) {
    $('status-pc').textContent = t('statusConnecting');
    $('feed-pc').innerHTML = `<div class="empty-hint">${esc(t('pcEmptyOnline'))}</div>`;
    $<HTMLInputElement>('input-pc').placeholder = t('pcInputOnline');
    return;
  }
  const online = pc.status === 'connected';
  $('card-pc').className = `device-card ${online ? 'online' : pc.status === 'kicked' ? 'kicked' : pc.status === 'auth_failed' ? 'warn' : ''}`;
  const st = $('status-pc');
  st.className = online ? 'chip ok' : pc.info.revoked ? 'chip err' : 'chip';
  st.textContent = online ? t('pcStatusOnline') : pc.info.revoked ? t('pcStatusRevoked') : t('pcStatusOffline');

  const banner = $('banner-pc');
  const bannerText = renderBannerText(pc.banner);
  banner.className = bannerText ? `alert-box ${pc.status === 'auth_failed' ? 'warn' : ''}` : 'alert-box hidden';
  banner.textContent = bannerText;

  const feed = $('feed-pc');
  feed.innerHTML = renderFeedHTML(pc.messages, online ? t('pcEmptyOnline') : t('pcEmptyOffline'));
  feed.scrollTop = feed.scrollHeight;

  const input = $<HTMLInputElement>('input-pc');
  input.disabled = !online;
  input.placeholder = online ? t('pcInputOnline') : t('pcInputOffline');
  ($<HTMLButtonElement>('send-pc')).disabled = !online;

  $('btn-pc-connect').classList.toggle('hidden', online);
  $('btn-pc-connect').textContent = pc.info.revoked ? t('btnPcTryReconnect') : t('btnReconnectSync');
  $('btn-pc-offline').classList.toggle('hidden', !online);
  $('btn-pc-revoke').classList.toggle('hidden', !online);
  $('btn-pc-reissue').classList.toggle('hidden', !pc.info.revoked);
}

function syncWebCard(): void {
  const w1 = terminals.get('web1');
  const w2 = terminals.get('web2');
  const active = terminals.get(activeWebKey);
  if (!w1 || !w2 || !active) {
    $('status-web').textContent = t('statusConnecting');
    $('feed-web').innerHTML = `<div class="empty-hint">${esc(t('webEmptyOnline'))}</div>`;
    $<HTMLInputElement>('input-web').placeholder = t('webInputOnline', { num: activeWebKey === 'web1' ? '1' : '2' });
    return;
  }

  const onlineCount = [w1, w2].filter((term) => term.status === 'connected').length;
  $('tab-web1').className = `tab-btn ${activeWebKey === 'web1' ? 'active' : ''}`;
  $('tab-web2').className = `tab-btn ${activeWebKey === 'web2' ? 'active' : ''}`;
  $('dot-web1').textContent = w1.status === 'connected' ? '●' : '○';
  $('dot-web2').textContent = w2.status === 'connected' ? '●' : '○';

  const online = active.status === 'connected';
  const route = onlineRoutes.find((r) => r.device_id === active.info.deviceId);
  $('card-web').className = `device-card ${online ? 'online' : active.status === 'kicked' ? 'kicked' : active.status === 'auth_failed' ? 'warn' : ''}`;
  const st = $('status-web');
  st.className = onlineCount > 0 ? 'chip blue' : 'chip';
  st.textContent = onlineCount === 1
    ? t('webStatusOneOnline')
    : onlineCount > 1
      ? t('webStatusMultiOnline', { count: onlineCount })
      : t('statusAllOffline');

  const banner = $('banner-web');
  const bannerText = renderBannerText(active.banner);
  banner.className = bannerText ? `alert-box ${active.status === 'auth_failed' ? 'warn' : ''}` : 'alert-box hidden';
  banner.textContent = bannerText;

  const feed = $('feed-web');
  feed.innerHTML = renderFeedHTML(active.messages, online ? t('webEmptyOnline') : t('webEmptyOffline'));
  feed.scrollTop = feed.scrollHeight;

  const input = $<HTMLInputElement>('input-web');
  input.disabled = !online;
  input.placeholder = online
    ? t('webInputOnline', { num: activeWebKey === 'web1' ? '1' : '2' })
    : t('webInputOffline');
  ($<HTMLButtonElement>('send-web')).disabled = !online;

  $('btn-web-connect').classList.toggle('hidden', online);
  $('btn-web-offline').classList.toggle('hidden', !online);
  $('btn-web-kick-session').classList.toggle('hidden', !online || !route);
  $('btn-web-reissue').classList.toggle('hidden', !active.info.revoked);
}

function syncUI(): void {
  const connected = [...terminals.values()].filter((term) => term.status === 'connected').length;
  $('top-online').className = connected > 0 ? 'chip ok' : 'chip';
  $('top-online').textContent = busy
    ? t('statusPreparing')
    : connected === 1
      ? t('statusOnlineOne')
      : connected > 1
        ? t('statusOnlineMany', { count: connected })
        : t('statusAllOffline');
  $('top-ban').classList.toggle('hidden', sendBan !== 1);
  ($<HTMLButtonElement>('btn-restart')).disabled = busy;

  $('unread-badge').textContent = t('unreadBadge', { count: unreadCount });
  $('unread-badge').classList.toggle('has', unreadCount > 0);
  ($<HTMLButtonElement>('btn-clear-unread')).disabled = unreadCount === 0;
  ($<HTMLButtonElement>('btn-peer-send')).disabled = peerStatus !== 'connected';

  $('q-sync').classList.toggle('done', done.sync);
  $('q-phone-kick').classList.toggle('done', done.kickPhone);
  $('q-revoke-pc').classList.toggle('done', done.revokePc);
  $('q-ban').classList.toggle('done', done.ban);
  $('q-ban').textContent = sendBan === 1 ? t('qBanDisable') : t('qBanEnable');

  if (session) {
    $('dev-uid').textContent = `UID: ${session.aliceUid}`;
    $('dev-ban-ver').textContent = `send_ban_version: ${sendBanVersion}`;
  }

  renderNarrator();
  renderError();
  syncPhoneCard();
  syncPcCard();
  syncWebCard();
  renderRoutes();
  renderLogs();
}

async function apiFetch<T>(path: string, opts: { method?: string; body?: unknown; auth?: boolean } = {}): Promise<T> {
  const headers: Record<string, string> = {
    ...demoLangHeaders(),
  };
  let payload = opts.body;
  if (payload !== undefined) {
    headers['Content-Type'] = 'application/json';
    if (payload && typeof payload === 'object' && !Array.isArray(payload)) {
      payload = { ...(payload as Record<string, unknown>), lang: getDemoLocale() };
    }
  }
  if (opts.auth && session) headers.Authorization = `Bearer ${session.sessionToken}`;
  const res = await fetch(`${backendBase}${path}`, {
    method: opts.method || 'GET',
    headers,
    body: payload !== undefined ? JSON.stringify(payload) : undefined,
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
      devices: Array<{ key: string; label?: string; revoked: boolean }>;
    }>(`/multidevicedemo/api/sessions/${session.sessionId}/status`, { auth: true });
    onlineRoutes = st.online || [];
    unreadCount = st.unreadCount || 0;
    sendBan = st.sendBan || 0;
    sendBanVersion = st.sendBanVersion || '0';
    for (const d of st.devices || []) {
      const term = terminals.get(d.key);
      if (term) {
        term.info.revoked = d.revoked;
        if (d.label) term.info.label = d.label;
      }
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
  term.banner = { kind: 'offline' };
  setNarrator('warn', () => t('narratorOffline', { device: deviceLabel(term.info.key, term.info.label) }));
  addLog('info', () => t('logManualOffline', { device: deviceLabel(term.info.key, term.info.label) }));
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
        senderKind: isSelf ? 'self_history' : 'peer',
        content: m.content,
        metaKind: 'history_sync',
      });
      if (inserted) added += 1;
    }
    if (added > 0) {
      addLog('ok', () => t('logHistorySynced', { device: deviceLabel(term.info.key, term.info.label), count: added }));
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
  term.banner = null;
  const client = new DeviceWSClient({
    wsUrl: session.wsUrl,
    uid: session.aliceUid,
    token: term.info.token,
    deviceId: term.info.deviceId,
    deviceFlag: term.info.deviceFlag,
    onStatus: (status, detail) => {
      term.status = status;
      if (detail && !term.banner) term.banner = { kind: 'raw', text: detail };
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
        senderKind: isSelfEcho ? 'self_echo' : 'peer',
        content: text,
        metaKind: isSelfEcho ? 'self_echo' : 'realtime',
      });
      done.sync = true;
      addLog('info', () => (
        isSelfEcho
          ? t('logRecvEcho', { device: deviceLabel(term.info.key, term.info.label), seq: frame.messageSeq })
          : t('logRecvPeer', { device: deviceLabel(term.info.key, term.info.label), seq: frame.messageSeq })
      ));
      void refreshServerStatus();
      syncUI();
    },
    onDisconnect: (frame: DisconnectFrame) => {
      const isConflict = frame.reasonCode === 12 && frame.reason === 'presence_conflict';
      if (isConflict) {
        term.banner = { kind: 'conflict' };
        done.kickPhone = true;
        setNarrator('warn', () => t('narratorPhoneKick'));
      } else {
        term.banner = term.info.revoked ? { kind: 'revoked' } : { kind: 'kicked_session' };
      }
      addLog('kick', () => t('logDisconnect', {
        device: deviceLabel(term.info.key, term.info.label),
        code: frame.reasonCode,
        reason: frame.reason || '-',
      }));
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
    addLog('ok', () => t('logConnected', {
      device: deviceLabel(term.info.key, term.info.label),
      flag: flagLabel(term.info.deviceFlag),
    }));
    const caughtUp = await syncTerminalHistory(term);
    if (!busy) {
      if (willKickOtherPhone) {
        setNarrator(
          'warn',
          caughtUp > 0
            ? () => t('narratorPhoneKickCaughtUp', { device: deviceLabel(term.info.key, term.info.label), count: caughtUp })
            : () => t('narratorPhoneKick'),
        );
      } else if (caughtUp > 0) {
        setNarrator('ok', () => t('narratorReconnectCaughtUp', { device: deviceLabel(term.info.key, term.info.label), count: caughtUp }));
      } else {
        setNarrator('ok', () => t('narratorReconnectUpToDate', { device: deviceLabel(term.info.key, term.info.label) }));
      }
    }
  } else {
    term.banner = { kind: 'auth_rejected' };
    setNarrator('err', () => t('narratorAuthRejected', { device: deviceLabel(term.info.key, term.info.label) }));
    addLog('warn', () => t('logConnectRejected', {
      device: deviceLabel(term.info.key, term.info.label),
      detail: res.errorMessage || 'ReasonAuthFail',
    }));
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
        senderKind: 'self_own',
        content: text,
        metaKind: 'own_synced',
      });
      done.sync = true;
      setNarrator('ok', () => t('narratorSentOwn', { device: deviceLabel(term.info.key, term.info.label) }));
      addLog('ok', () => t('logSendOk', { device: deviceLabel(term.info.key, term.info.label), seq: ack.messageSeq || 0 }));
    } else {
      pushMessage(term, {
        id: `fail-${ack.clientMsgNo}`,
        clientMsgNo: ack.clientMsgNo,
        messageSeq: Number.MAX_SAFE_INTEGER,
        kind: 'failed',
        senderKind: ack.reasonCode === 25 ? 'failed_banned' : 'failed_other',
        content: text,
        metaKind: 'error_code',
        reasonCode: ack.reasonCode,
        reasonText: ack.reasonText,
      });
      if (ack.reasonCode === 25) {
        setNarrator('err', () => t('narratorSendBanned'));
      }
      addLog('kick', () => t('logSendRejected', {
        device: deviceLabel(term.info.key, term.info.label),
        code: ack.reasonCode,
        reason: reasonName(ack.reasonCode),
      }));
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
      setNarrator('ok', () => t('narratorPeerSent'));
      addLog('ok', () => t('logPeerSent', { peer: t('peerName'), seq: ack.messageSeq || 0 }));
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
    setNarrator('ok', () => t('narratorClearedUnread'));
    addLog('ok', () => t('logClearUnread'));
    await refreshServerStatus();
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
}

function getCustomReason(): { reasonCode: number; reason: string } {
  const code = Number(($<HTMLInputElement>('input-reason-code')).value);
  return {
    reasonCode: Number.isInteger(code) && code >= 0 && code <= 255 ? code : 130,
    reason: ($<HTMLInputElement>('input-reason-text')).value.trim() || t('defaultReasonText'),
  };
}

async function kickSession(sessionId: string, labelOrKey: string, deviceKey?: string): Promise<void> {
  if (!session) return;
  const { reasonCode, reason } = getCustomReason();
  try {
    await apiFetch(`/multidevicedemo/api/sessions/${session.sessionId}/kick`, {
      method: 'POST',
      auth: true,
      body: { mode: 'session', sessionId, reasonCode, reason },
    });
    setNarrator('warn', () => t('narratorKickSession', {
      label: deviceKey ? deviceLabel(deviceKey, labelOrKey) : labelOrKey,
    }));
    addLog('kick', () => t('logKickSession', { sessionId, code: reasonCode }));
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
    setNarrator('err', () => t('narratorRevokeDevice', { device: deviceLabel(deviceKey, term?.info.label) }));
    addLog('kick', () => t('logRevokeDevice', { deviceId: term?.info.deviceId || deviceKey, code: reasonCode }));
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
    setNarrator('err', () => t('narratorKickAll'));
    addLog('kick', () => t('logKickAll'));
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
          term.info.label = updated.label;
          term.info.revoked = false;
          term.banner = null;
        }
      }
      setNarrator('ok', () => t('narratorReissueAll'));
    } else if (res.device) {
      const term = terminals.get(res.device.key);
      if (term) {
        term.info.token = res.device.token;
        term.info.label = res.device.label;
        term.info.revoked = false;
        term.banner = null;
        const key = term.info.key;
        const fallback = term.info.label;
        setNarrator('ok', () => t('narratorReissueOne', { device: deviceLabel(key, fallback) }));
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
      () => (next === 1 ? t('narratorBanOn') : t('narratorBanOff')),
    );
    const banSnapshot = sendBan;
    const verSnapshot = sendBanVersion;
    addLog(next === 1 ? 'kick' : 'ok', () => t('logSendBan', { ban: banSnapshot, ver: verSnapshot }));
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
  setNarrator('', () => t('narratorBooting'));
  syncUI();

  try {
    session = await apiFetch<SessionBootstrap>('/multidevicedemo/api/sessions', { method: 'POST', body: {} });
    for (const info of session.devices) {
      terminals.set(info.key, { info: { ...info }, status: 'disconnected', banner: null, client: null, messages: [] });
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
    setNarrator('', () => t('narratorReady'));
    statusTimer = window.setInterval(() => void refreshServerStatus(), 3000);
  } catch (err) {
    const rawMsg = err instanceof Error ? err.message : String(err);
    setError(() => t('errorStartFailed', { message: rawMsg }));
    setNarrator('err', () => t('narratorStartFailed'));
  } finally {
    busy = false;
    syncUI();
  }
}

// Re-render entire UI reactively on locale change without dropping WS connections or resetting session.
onDemoLocaleChange(() => {
  applyStaticTranslations();
  syncUI();
  if (session) {
    void refreshServerStatus();
  }
});

// Apply initial translations before starting.
applyStaticTranslations();
syncUI();

// Bind static DOM listeners ONCE.
$('btn-restart').onclick = () => void startDemo();
$('peer-form').onsubmit = (ev) => { ev.preventDefault(); void sendFromPeer(); };
$('btn-clear-unread').onclick = () => void clearUnread();

$('q-sync').onclick = () => void sendFromPeer(t('quickSyncMsg', { time: formatClock() }));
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
  if (route) void kickSession(route.session_id, term?.info.label || activeWebKey, activeWebKey);
};
$('btn-web-reissue').onclick = () => void reissueDevice(activeWebKey);

$('btn-kick-all').onclick = () => void kickAllDevices();
$('btn-reissue-all').onclick = () => void reissueDevice('all');
$('btn-refresh-routes').onclick = () => void refreshServerStatus();

// Auto-start immediately so beginners land directly in the live experience with zero extra clicks.
void startDemo();
