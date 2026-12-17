import { WKIM, WKIMEvent } from 'easyjssdk';
import './style.css';
import { demoHomeURL } from '../../shared/home';
import '../../shared/home.css';
import {
  bindLanguageSwitcher,
  demoLangHeaders,
  getDemoLocale,
  initDemoLocale,
  LANGUAGE_SWITCHER_ARIA,
  onDemoLocaleChange,
  renderLanguageSwitcherHTML,
} from '../../shared/i18n';
import { INITIAL_PREVIEW_STRINGS, t, type SupportMessageKey } from './i18n';

initDemoLocale();

type Room = {id: string; channelId: string; visitorId: string; visitorName: string; status: string; revision: number; generating: boolean; unconfirmed: boolean; error: string; preview: string; updatedAt: number};
type Identity = {id: string; uid: string; token: string; name: string};
type Config = {mode: string; url: string; model: string; keyConfigured: boolean; text: string; interval: number};
type Workspace = {id: string; token?: string; wsUrl: string; agent: {uid: string; token: string}; visitors: Identity[]; rooms: Room[]; config: Config; logs: {time: string; kind: string; roomId?: string; detail: string}[]};
type StreamStatus = '' | 'generating' | 'gap' | 'done' | 'cancelled' | 'error';
type Row = {key: string; sequence: string; author: string; text: string; status: StreamStatus; stream: boolean; terminal: boolean; notice: boolean; noticeStatus?: string; seen: Set<string>};
type Role = 'customer' | 'agent';
type ErrorState = {key: SupportMessageKey} | {raw: string} | null;
type LiveLogEntry = {time: Date; kindKey?: SupportMessageKey; kindRaw?: string; room?: Room; detail: string};

class I18nError extends Error {
  constructor(readonly key: SupportMessageKey) { super(t(key)); }
}

const $ = <T extends HTMLElement = HTMLElement>(selector: string) => document.querySelector<T>(selector)!;
const STATUS_KEYS: Record<string, SupportMessageKey> = {
  ai: 'statusAi',
  handoff: 'statusHandoff',
  waiting: 'statusWaiting',
  human: 'statusHuman',
  closed: 'statusClosed',
};
const NOTICE_KEYS: Record<string, SupportMessageKey> = {
  ai: 'noticeAi',
  handoff: 'noticeHandoff',
  waiting: 'noticeWaiting',
  human: 'noticeHuman',
  closed: 'noticeClosed',
};
const STREAM_STATUS_KEYS: Record<Exclude<StreamStatus, ''>, SupportMessageKey> = {
  generating: 'streamGenerating',
  gap: 'streamGap',
  done: 'streamDone',
  cancelled: 'streamCancelled',
  error: 'streamError',
};

const roomStatusLabel = (status: string) => STATUS_KEYS[status] ? t(STATUS_KEYS[status]) : status;
const roomNoticeLabel = (status: string) => NOTICE_KEYS[status] ? t(NOTICE_KEYS[status]) : roomStatusLabel(status);
const streamStatusLabel = (status: StreamStatus) => status ? t(STREAM_STATUS_KEYS[status]) : '';

const storage = 'wk-supportdemo-session';
const messages = new Map<string, Map<string, Row>>();
const drafts = new Map<string, {text: string; retryId?: string}>();
const liveLogs: LiveLogEntry[] = [];
const encoder = new TextEncoder(), decoder = new TextDecoder();
let work: Workspace | undefined, capability = '', visitorId = '', customerRoomId = '', agentRoomId = '';
let backend = document.querySelector('meta[name="wk-support-backend"]') ? location.origin : 'http://127.0.0.1:5177';
let starting = false, busy = false, filter = 'all';
let errorState: ErrorState = null;
let configSavedVisible = false;
let customer: WKIM | undefined, agent: WKIM | undefined;
let customerOnline = false, agentOnline = false;
let customerGeneration = 0, agentGeneration = 0;
const restoring: Record<Role, boolean> = {customer: false, agent: false};
const buffered: Record<Role, (() => void)[]> = {customer: [], agent: []};
const sendIcon = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m5 12 7-7 7 7M12 5v15"/></svg>';
const bot = '<svg viewBox="0 0 60 60" aria-hidden="true"><path d="M29 4C39 4 44 17 51 31C61 47 47 54 30 53C12 54 3 45 10 32C16 19 22 5 29 4Z" fill="#ffdc74"/><g fill="none" stroke="#292d2a" stroke-width="1.8"><ellipse cx="20" cy="26" rx="7" ry="9"/><ellipse cx="40" cy="26" rx="7" ry="9"/><path d="M27 26h6M17 26l5 1m16-1 4 1M25 40q5 5 10 0"/></g><path d="m29 47-9-4v9l10-4 9 4v-9l-10 4" fill="#292d2a"/></svg>';

function customerWelcomeHTML() {
  return `<div class="welcome"><span class="welcome-bot">${bot}</span><h3 data-i18n="customerWelcomeTitle"></h3><p><span data-i18n="customerWelcomeLine1"></span><br><span data-i18n="customerWelcomeLine2"></span></p></div>`;
}
function agentWelcomeHTML() {
  return `<div class="agent-welcome"><div class="support-illustration"><span>✦</span><i></i><b>↗</b></div><h3 data-i18n="agentWelcomeTitle"></h3><p><span data-i18n="agentWelcomeLine1"></span><br><span data-i18n="agentWelcomeLine2"></span></p></div>`;
}
function roomListPlaceholderHTML() {
  return `<div class="list-placeholder"><svg viewBox="0 0 48 48" aria-hidden="true"><path d="M10 9h28v25H25l-9 6v-6h-6Z"/></svg><p data-i18n="roomListPlaceholder"></p></div>`;
}

$('#app').innerHTML = `
<div class="demo-app">
  <header class="app-header"><div class="wordmark"><span class="brand-icon">W</span> WuKongIM <span class="brand-divider"></span><span class="product-name" data-i18n="productName"></span></div><div class="header-actions"><a class="demo-home-link" data-demo-home><span aria-hidden="true">←</span><span data-i18n="backHome"></span></a>${renderLanguageSwitcherHTML()}<span class="chain"><i></i><span data-i18n="realChain"></span></span><button id="settings-button" class="plain"><span data-i18n="demoSettings"></span> <span aria-hidden="true">⚙</span></button></div></header>
  <section class="intro"><div><span class="eyebrow" data-i18n="introEyebrow"></span><h1 data-i18n="introTitle"></h1><p data-i18n="introSubtitle"></p></div><div class="lifecycle" data-i18n-aria="lifecycleAria"><span data-i18n="lifecycleAi"></span><i>→</i><span data-i18n="lifecycleHandoff"></span><i>→</i><span data-i18n="lifecycleResolved"></span></div></section>
  <div id="error" role="alert"></div>
  <div id="start-card"><div><strong data-i18n="startCardTitle"></strong><p data-i18n="startCardSubtitle"></p></div><button id="start" class="primary"><span id="start-label"></span> <span id="start-arrow" aria-hidden="true">↗</span></button></div>
  <nav class="mobile-tabs" data-i18n-aria="mobileTabsAria"><button data-view="customer" class="active" data-i18n="visitorSide"></button><button data-view="agent" data-i18n="agentDesk"></button></nav>
  <main class="workspace" data-view="customer">
    <section class="visitor-panel" data-i18n-aria="visitorSide"><div class="panel-label"><span><i class="small-dot"></i><span data-i18n="visitorSide"></span></span><button id="customer-disconnect" class="subtle" disabled></button></div>
      <div class="phone"><div class="phone-camera"></div><div class="visitor-selector"><span class="person-avatar" id="visitor-avatar"></span><div><label for="visitor-select" data-i18n="currentVisitor"></label><select id="visitor-select" data-i18n-aria="switchVisitorAria" disabled></select></div><span class="connection" id="customer-connection"></span></div>
        <div class="customer-chat-header"><span class="bot-avatar">${bot}</span><div><h2 id="customer-title"></h2><p id="customer-status"></p></div><button id="handoff" class="handoff" data-i18n="handoffButton" data-i18n-aria="handoffAria" disabled></button></div>
        <div class="customer-history"><select id="customer-history" data-i18n-aria="customerHistoryAria" disabled></select></div>
        <div id="customer-messages" class="chat-messages" role="log" data-i18n-aria="customerMessagesAria">${customerWelcomeHTML()}</div>
        <div id="customer-hint" class="chat-hint"></div><div class="question-chips"><button data-question="" data-question-chip="shipping" disabled></button><button data-question="" data-question-chip="return" disabled></button></div>
        <form id="customer-composer" class="composer"><textarea id="customer-question" data-i18n-aria="customerInputAria" rows="1" maxlength="1000" data-i18n-placeholder="customerInputPlaceholder" disabled></textarea><button id="customer-send" data-i18n-aria="customerSendAria" disabled>${sendIcon}</button></form><button id="new" class="new-consultation" data-i18n="newConsultation" hidden></button>
        <div class="phone-home"></div>
      </div>
    </section>
    <section class="agent-panel" data-i18n-aria="agentDesk"><div class="panel-label"><span><i class="small-dot agent-dot"></i><span data-i18n="agentDesk"></span></span><div><span class="agent-name" data-i18n="agentName"></span><span id="agent-connection" class="connection"></span><button id="agent-disconnect" class="subtle" disabled></button></div></div>
      <div class="workbench"><aside class="inbox"><div class="inbox-heading"><h2 data-i18n="inboxHeading"></h2><span id="room-count">0</span></div><nav class="inbox-tabs" data-i18n-aria="inboxTabsAria"><button data-filter="all" class="active" data-i18n="filterAll"></button><button data-filter="waiting"><span data-i18n="filterWaiting"></span> <b id="waiting-count">0</b></button><button data-filter="human" data-i18n="filterHuman"></button></nav><div id="room-list" role="list" data-i18n-aria="roomListAria">${roomListPlaceholderHTML()}</div><div class="inbox-footer"><i></i><span data-i18n="inboxFooter"></span></div></aside>
        <section class="agent-conversation"><header class="agent-chat-header"><span class="person-avatar" id="agent-visitor-avatar"></span><div><h2 id="agent-title"></h2><p id="agent-room-status"></p></div><div class="agent-controls"><button id="accept" class="primary" data-i18n="acceptButton" hidden></button><button id="end" class="secondary" data-i18n="endButton" hidden></button></div></header><div id="agent-messages" class="chat-messages" role="log" data-i18n-aria="agentMessagesAria">${agentWelcomeHTML()}</div><div id="agent-hint" class="chat-hint"></div><div class="quick-replies"><span data-i18n="quickRepliesLabel"></span><button data-reply="" data-reply-chip="greeting" disabled></button><button data-reply="" data-reply-chip="progress" disabled></button></div><form id="agent-composer" class="composer"><textarea id="agent-question" data-i18n-aria="agentInputAria" rows="2" maxlength="1000" data-i18n-placeholder="agentInputPlaceholder" disabled></textarea><button id="agent-send" class="primary" disabled><span data-i18n="sendButton"></span> ${sendIcon}</button></form></section>
      </div>
    </section>
  </main><footer class="app-footer"><span>Powered by WuKongIM · EasySDK</span><span data-i18n="footerTagline"></span></footer>
</div>
<dialog id="settings"><form id="config-form"><header><div><span class="eyebrow" data-i18n="settingsEyebrow"></span><h2 data-i18n="settingsTitle"></h2></div><button id="settings-close" type="button" class="plain" data-i18n-aria="settingsCloseAria">×</button></header><label><span data-i18n="backendUrlLabel"></span><input id="backend-url" data-i18n-aria="backendUrlLabel" type="url" spellcheck="false"></label><p class="hint" data-i18n="backendUrlHint"></p><label><span data-i18n="replySourceLabel"></span><select id="mode" data-i18n-aria="replySourceLabel"><option value="simulation" data-i18n="modeSimulation"></option><option value="model" data-i18n="modeModel"></option></select></label><div id="model-options" hidden><label><span data-i18n="modelUrlLabel"></span><input id="model-url" data-i18n-aria="modelUrlLabel" type="url" placeholder="https://your-provider.example/v1" spellcheck="false"></label><label><span data-i18n="apiKeyLabel"></span><input id="model-key" data-i18n-aria="apiKeyLabel" type="password" autocomplete="off"></label><label><span data-i18n="modelNameLabel"></span> <span class="hint" data-i18n="optionalTag"></span><input id="model-name" data-i18n-aria="modelNameLabel" data-i18n-placeholder="modelNamePlaceholder" spellcheck="false"></label></div><div id="simulation-options"><label><span data-i18n="simTextLabel"></span> <span class="hint" data-i18n="optionalTag"></span><textarea id="simulation-text" data-i18n-aria="simTextLabel" rows="3" maxlength="4096" data-i18n-placeholder="simTextPlaceholder"></textarea></label><label><span data-i18n="intervalLabel"></span><input id="interval" data-i18n-aria="intervalLabel" type="number" min="40" max="1000" value="90"></label></div><button id="save-config" class="primary" type="submit" data-i18n="saveConfig" disabled></button><p id="config-result" role="status"></p><details id="trace"><summary data-i18n="traceSummary"></summary><button id="resync" class="subtle" type="button" data-i18n="resyncButton" disabled></button><pre id="logs"></pre></details></form></dialog>`;

$<HTMLAnchorElement>('[data-demo-home]').href = demoHomeURL();
bindLanguageSwitcher();

const selected = (role: Role) => work?.rooms.find(r => r.id === (role === 'customer' ? customerRoomId : agentRoomId));
const actorOnline = (role: Role) => role === 'customer' ? customerOnline : agentOnline;

function displayVisitorName(visitorIdOrUid: string, fallbackName = ''): string {
  const visitor = work?.visitors.find(v => v.id === visitorIdOrUid || v.uid === visitorIdOrUid);
  const uid = visitor?.uid || visitorIdOrUid;
  if (uid.endsWith('-lin')) return t('visitorLin');
  if (uid.endsWith('-chen')) return t('visitorChen');
  return fallbackName || visitor?.name || t('visitorLin');
}

function avatarInitial(name: string): string {
  return Array.from(name.trim())[0] || 'A';
}

function displayPreview(preview: string): string {
  return !preview || INITIAL_PREVIEW_STRINGS.has(preview) ? t('previewNewConsultation') : preview;
}

function applyStaticI18n() {
  const locale = getDemoLocale();
  document.title = t('pageTitle');
  document.querySelectorAll<HTMLElement>('[data-i18n]').forEach(el => {
    const key = el.dataset.i18n as SupportMessageKey;
    el.textContent = t(key);
  });
  document.querySelectorAll<HTMLElement>('[data-i18n-aria]').forEach(el => {
    const key = el.dataset.i18nAria as SupportMessageKey;
    el.setAttribute('aria-label', t(key));
  });
  document.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('[data-i18n-placeholder]').forEach(el => {
    const key = el.dataset.i18nPlaceholder as SupportMessageKey;
    el.placeholder = t(key);
  });
  document.querySelectorAll<HTMLSelectElement>('select[data-demo-lang-select]').forEach(select => {
    select.value = locale;
    select.setAttribute('aria-label', LANGUAGE_SWITCHER_ARIA[locale]);
  });
  const shippingChip = $<HTMLButtonElement>('[data-question-chip="shipping"]');
  shippingChip.textContent = t('quickQuestionShippingLabel');
  shippingChip.dataset.question = t('quickQuestionShippingText');
  const returnChip = $<HTMLButtonElement>('[data-question-chip="return"]');
  returnChip.textContent = t('quickQuestionReturnLabel');
  returnChip.dataset.question = t('quickQuestionReturnText');
  const greetingChip = $<HTMLButtonElement>('[data-reply-chip="greeting"]');
  greetingChip.textContent = t('quickReplyGreetingLabel');
  greetingChip.dataset.reply = t('quickReplyGreetingText');
  const progressChip = $<HTMLButtonElement>('[data-reply-chip="progress"]');
  progressChip.textContent = t('quickReplyProgressLabel');
  progressChip.dataset.reply = t('quickReplyProgressText');
  $<HTMLInputElement>('#model-key').placeholder = work?.config.keyConfigured
    ? t('apiKeyConfiguredPlaceholder')
    : t('apiKeyPlaceholder');
  $('#config-result').textContent = configSavedVisible ? t('configSaved') : '';
  renderError();
  renderLogs();
}

function renderError() {
  if (!errorState) { $('#error').textContent = ''; return; }
  $('#error').textContent = 'key' in errorState ? t(errorState.key) : errorState.raw;
}

function renderLogs() {
  const locale = getDemoLocale();
  const prefix = t('logBackendPrefix');
  const backendLines = (work?.logs || []).slice(-40).map(l => `${l.time.slice(11, 19)}  ${prefix} ${l.kind}  ${l.detail}`);
  const frontendLines = liveLogs.map(entry => {
    const kind = entry.kindKey ? t(entry.kindKey) : (entry.kindRaw || '');
    const name = entry.room ? displayVisitorName(entry.room.visitorId, entry.room.visitorName) : '';
    return `${entry.time.toLocaleTimeString(locale)}  ${kind}  ${name}  ${entry.detail}`;
  });
  $('#logs').textContent = [...backendLines, ...frontendLines].join('\n');
}

function log(kind: string, room?: Room, detail = '', kindKey?: SupportMessageKey) {
  liveLogs.push({time: new Date(), kindKey, kindRaw: kindKey ? undefined : kind, room, detail});
  if (liveLogs.length > 160) liveLogs.shift();
  renderLogs();
}

function showError(error: unknown) {
  if (error instanceof I18nError) errorState = {key: error.key};
  else if (error instanceof Error && error.message) errorState = {raw: error.message};
  else errorState = {key: 'errGeneric'};
  renderError();
}

async function api(route: string, body?: unknown): Promise<any> {
  const headers: Record<string, string> = {'content-type': 'application/json', ...demoLangHeaders()};
  if (capability) headers.Authorization = `Bearer ${capability}`;
  let response: Response;
  try { response = await fetch(backend + '/supportdemo/api' + route, {method: body === undefined ? 'GET' : 'POST', headers, body: body === undefined ? undefined : JSON.stringify(body), signal: AbortSignal.timeout(30000)}); }
  catch { throw new I18nError('errBackendUnreachable'); }
  let result: any;
  try { result = await response.json(); } catch { throw new I18nError('errBackendNotRunning'); }
  if (!response.ok) {
    if (response.status === 401 && capability) resetSession();
    if (typeof result.error === 'string' && result.error) throw Error(result.error);
    throw new I18nError('errResyncRequired');
  }
  if (route !== '/config') log(`HTTP ${route}`);
  return result;
}
function saveSelection() {
  if (work) sessionStorage.setItem(storage, JSON.stringify({backend, capability, visitorId, customerRoomId, agentRoomId}));
}
function update(next: Workspace) {
  if (work?.id === next.id) next.rooms = next.rooms.map(room => {
    const current = work!.rooms.find(r => r.id === room.id);
    return current && current.revision > room.revision ? current : room;
  });
  work = next;
  visitorId ||= next.visitors[0].id;
  customerRoomId ||= next.rooms.filter(r => r.visitorId === visitorId).at(-1)?.id || '';
  agentRoomId ||= next.rooms[0]?.id || '';
  saveSelection(); render();
}
function resetSession() {
  customerGeneration++; agentGeneration++; customer?.destroy(); agent?.destroy();
  customer = agent = undefined; customerOnline = agentOnline = false;
  work = undefined; capability = visitorId = customerRoomId = agentRoomId = '';
  configSavedVisible = false;
  messages.clear(); drafts.clear(); liveLogs.length = 0;
  buffered.customer.length = buffered.agent.length = 0;
  sessionStorage.removeItem(storage);
  $('#room-list').innerHTML = roomListPlaceholderHTML();
  $('#room-count').textContent = $('#waiting-count').textContent = '0';
  $<HTMLInputElement>('#model-key').value = '';
  $('#customer-messages').innerHTML = customerWelcomeHTML();
  $('#agent-messages').innerHTML = agentWelcomeHTML();
  for (const role of ['customer', 'agent'] as const) {
    const input = $<HTMLTextAreaElement>(`#${role}-question`); input.value = ''; delete input.dataset.retryId;
  }
  applyStaticI18n();
  render();
}
// Each role keeps drafts and retry identity with the selected conversation.
function switchRoom(role: Role, roomId: string) {
  const input = $<HTMLTextAreaElement>(`#${role}-question`);
  const oldId = role === 'customer' ? customerRoomId : agentRoomId;
  drafts.set(`${role}:${oldId}`, {text: input.value, retryId: input.dataset.retryId});
  if (role === 'customer') customerRoomId = roomId; else agentRoomId = roomId;
  const saved = drafts.get(`${role}:${roomId}`); input.value = saved?.text || '';
  if (saved?.retryId) input.dataset.retryId = saved.retryId; else delete input.dataset.retryId;
  saveSelection();
}
function render() {
  const c = selected('customer'), a = selected('agent');
  $('#start-card').hidden = !!work;
  $('#start').toggleAttribute('disabled', starting);
  $('#start-label').textContent = starting ? t('connecting') : t('startDemo');
  $('#start-arrow').hidden = starting;
  $('#customer-connection').textContent = customerOnline ? t('connOnline') : work ? t('connOffline') : t('connDisconnected');
  $('#agent-connection').textContent = agentOnline ? t('connOnline') : work ? t('connOffline') : t('connDisconnected');
  for (const role of ['customer', 'agent'] as const) {
    const el = $(`#${role}-disconnect`);
    const online = actorOnline(role);
    const showReconnect = !!work && !online;
    el.toggleAttribute('disabled', !work || busy);
    el.textContent = role === 'customer'
      ? t(showReconnect ? 'reconnectVisitor' : 'disconnectVisitor')
      : t(showReconnect ? 'reconnectAgent' : 'disconnectAgent');
    el.setAttribute('aria-label', role === 'customer'
      ? t(showReconnect ? 'reconnectVisitorAria' : 'disconnectVisitorAria')
      : t(showReconnect ? 'reconnectAgentAria' : 'disconnectAgentAria'));
    $(`#${role}-connection`).classList.toggle('online', online);
  }
  $('#visitor-select').toggleAttribute('disabled', !work || busy);
  $('#customer-history').toggleAttribute('disabled', !work || busy);
  const customerCanSend = !!c && !c.unconfirmed && customerOnline && !restoring.customer && !busy && c.status !== 'closed' && !(c.status === 'ai' && c.generating);
  const agentCanSend = !!a && !a.unconfirmed && agentOnline && !restoring.agent && !busy && a.status === 'human';
  for (const id of ['customer-question', 'customer-send']) $(`#${id}`).toggleAttribute('disabled', !customerCanSend);
  for (const id of ['agent-question', 'agent-send']) $(`#${id}`).toggleAttribute('disabled', !agentCanSend);
  $('#handoff').toggleAttribute('disabled', !c || c.unconfirmed || !customerOnline || busy || c.status !== 'ai');
  $('#handoff').hidden = !!c && c.status !== 'ai';
  $('#new').hidden = c?.status !== 'closed'; $('#new').toggleAttribute('disabled', busy || !customerOnline);
  $('#customer-composer').hidden = c?.status === 'closed'; $('.question-chips').hidden = c?.status === 'closed';
  document.querySelectorAll<HTMLButtonElement>('[data-question]').forEach(e => { e.disabled = !customerCanSend; });
  document.querySelectorAll<HTMLButtonElement>('[data-reply]').forEach(e => { e.disabled = !agentCanSend; });
  $('#accept').hidden = a?.status !== 'waiting'; $('#end').hidden = a?.status !== 'human';
  for (const id of ['accept', 'end']) $(`#${id}`).toggleAttribute('disabled', busy || !agentOnline);
  $('#customer-title').textContent = c?.status === 'human' ? t('agentName') : t('aiAssistantTitle');
  $('#customer-status').textContent = c ? roomStatusLabel(c.status) : t('customerStatusIdle');
  $('#customer-hint').textContent = !work
    ? t('customerHintBeforeStart')
    : c?.error || (!customerOnline
      ? t('customerHintOffline')
      : c?.status === 'closed'
        ? t('customerHintClosed')
        : c?.status === 'waiting'
          ? t('customerHintWaiting')
          : c?.status === 'handoff'
            ? t('customerHintHandoff')
            : c?.generating
              ? t('customerHintGenerating')
              : c?.status === 'human'
                ? t('customerHintHuman')
                : t('customerHintAi'));
  const agentVisitorName = a ? displayVisitorName(a.visitorId, a.visitorName) : '';
  $('#agent-title').textContent = agentVisitorName || t('agentTitleIdle');
  $('#agent-room-status').textContent = a ? roomStatusLabel(a.status) : t('agentStatusIdle');
  $('#agent-hint').textContent = !work
    ? t('agentHintBeforeStart')
    : a?.error || (!agentOnline
      ? t('agentHintOffline')
      : a?.status === 'human'
        ? t('agentHintHuman')
        : a?.status === 'waiting'
          ? t('agentHintWaiting')
          : a?.status === 'closed'
            ? t('agentHintClosed')
            : t('agentHintAi'));
  const v = work?.visitors.find(item => item.id === visitorId);
  const visitorDisplayName = v ? displayVisitorName(v.id, v.name) : t('visitorLin');
  $('#visitor-avatar').textContent = avatarInitial(visitorDisplayName);
  $('#agent-visitor-avatar').textContent = avatarInitial(agentVisitorName || t('visitorLin'));
  const visitorSelect = $<HTMLSelectElement>('#visitor-select');
  const history = $<HTMLSelectElement>('#customer-history');
  if (work) {
    if (visitorSelect.options.length !== work.visitors.length || visitorSelect.options[0]?.value !== work.visitors[0].id) {
      visitorSelect.replaceChildren(...work.visitors.map(item => new Option(displayVisitorName(item.id, item.name), item.id)));
    } else {
      work.visitors.forEach((item, index) => {
        const label = displayVisitorName(item.id, item.name);
        if (visitorSelect.options[index].textContent !== label) visitorSelect.options[index].textContent = label;
      });
    }
    visitorSelect.value = visitorId;
    const historyRooms = work.rooms.filter(r => r.visitorId === visitorId);
    history.replaceChildren(...historyRooms.map((r, index) => new Option(t('consultationOption', {index: index + 1, status: roomStatusLabel(r.status)}), r.id)));
    history.value = customerRoomId;
    $('#room-count').textContent = String(work.rooms.length);
    $('#waiting-count').textContent = String(work.rooms.filter(r => r.status === 'waiting').length);
    renderRoomList(); renderChat('customer'); renderChat('agent');
  } else {
    visitorSelect.replaceChildren(new Option(t('visitorLin')), new Option(t('visitorChen')));
    history.replaceChildren(new Option(t('currentConsultation')));
  }
  $('#backend-url').toggleAttribute('disabled', !!work || starting);
  $('#save-config').toggleAttribute('disabled', !work || busy || work.rooms.some(r => r.generating));
  $('#resync').toggleAttribute('disabled', !work || busy);
  renderLogs();
}
function renderRoomList() {
  if (!work) return;
  const locale = getDemoLocale();
  const list = $('#room-list'); list.replaceChildren();
  for (const room of [...work.rooms].sort((a, b) => b.updatedAt - a.updatedAt)) {
    if (filter !== 'all' && room.status !== filter) continue;
    const name = displayVisitorName(room.visitorId, room.visitorName);
    const button = document.createElement('button'); button.className = `room-item${room.id === agentRoomId ? ' selected' : ''}`; button.dataset.roomId = room.id; button.setAttribute('role', 'listitem');
    button.innerHTML = '<span class="person-avatar"></span><span class="room-copy"><span class="room-top"><strong></strong><small></small></span><span class="room-preview"></span><span class="room-badge"></span></span>';
    button.querySelector('.person-avatar')!.textContent = avatarInitial(name);
    button.querySelector('strong')!.textContent = name;
    button.querySelector('small')!.textContent = new Date(room.updatedAt).toLocaleTimeString(locale, {hour: '2-digit', minute: '2-digit'});
    button.querySelector('.room-preview')!.textContent = displayPreview(room.preview);
    const badge = button.querySelector<HTMLElement>('.room-badge')!; badge.textContent = roomStatusLabel(room.status); badge.dataset.status = room.status;
    button.onclick = () => void action(async () => { if (busy) return; switchRoom('agent', room.id); await recover('agent', room); });
    list.append(button);
  }
  if (!list.childNodes.length) { const empty = document.createElement('p'); empty.className = 'empty-list'; empty.textContent = t('roomListEmpty'); list.append(empty); }
}
function rows(role: Role, room: Room) { const cacheKey = `${role}:${room.id}`; let value = messages.get(cacheKey); if (!value) { value = new Map(); messages.set(cacheKey, value); } return value; }
function row(role: Role, room: Room, key: string): Row {
  const cache = rows(role, room); let value = cache.get(key);
  if (!value) { value = {key, sequence: '0', author: work!.agent.uid, text: '', status: '', stream: false, terminal: false, notice: false, seen: new Set()}; cache.set(key, value); }
  // Bound per-room message state to the recovery page size.
  if (cache.size > 100) { const oldest = [...cache.values()].sort((a, b) => Number(BigInt(a.sequence) - BigInt(b.sequence)))[0]; if (oldest.key !== key) cache.delete(oldest.key); }
  return value;
}
function payload(value: any) { if (typeof value !== 'string') return value || {}; try { return JSON.parse(decoder.decode(Uint8Array.from(atob(value), c => c.charCodeAt(0)))); } catch { return {}; } }
function ordinary(role: Role, message: any, historical = false) {
  if (!work) return;
  const room = work.rooms.find(r => r.channelId === (message.channelId || message.channel_id));
  if (!room) return;
  const body = payload(message.payload);
  const key = message.clientMsgNo || message.client_msg_no;
  if (!key) return;
  const value = row(role, room, key);
  value.sequence = String(message.messageSeq || message.message_seq || value.sequence); value.author = message.fromUid || message.from_uid;
  if (body.type === 2001 && body.support?.id === room.id) {
    const next = body.support as Room;
    if (next.revision >= room.revision) Object.assign(room, next);
    value.notice = true; value.noticeStatus = next.status; value.text = typeof body.notice === 'string' ? body.notice : ''; value.status = ''; value.terminal = true;
  } else {
    value.stream = typeof message.setting === 'number' ? !!(message.setting & 2) : !!message.setting?.stream;
    if (!value.stream) value.text = typeof body.content === 'string' ? body.content : '';
    else { if (!value.status) value.status = 'generating'; if (!historical) room.generating = !value.terminal; }
    if (!historical && !value.stream && value.text) { room.preview = value.text; room.updatedAt = Date.now(); }
    const projection = message.event_meta?.events?.find((e: any) => e.event_key === 'main');
    if (projection && (!value.terminal || ['closed', 'cancelled', 'error'].includes(projection.status))) {
      value.stream = true; value.text = projection.snapshot?.text || value.text;
      value.status = ({closed: 'done', cancelled: 'cancelled', error: 'error'} as Record<string, StreamStatus>)[projection.status] || 'generating';
      value.terminal = !!message.event_meta.completed || ['closed', 'cancelled', 'error'].includes(projection.status); if (!historical) room.generating = !value.terminal;
    }
  }
}
function event(role: Role, value: any) {
  if (!work || !value.type?.startsWith('stream.')) return;
  const data = value.data;
  const room = work.rooms.find(r => r.channelId === data?.channel_id);
  // stream.finish uses the reserved message-level lane, rather than main.
  if (!room || data.channel_type !== 2 || !data.client_msg_no || data.event_key !== 'main' && value.type !== 'stream.finish') return;
  const item = row(role, room, data.client_msg_no);
  if (item.seen.has(value.id)) return;
  if (item.seen.size >= 2048) item.seen.delete(item.seen.values().next().value!);
  item.seen.add(value.id); item.stream = true; item.author = data.from_uid; item.sequence = String(data.message_seq || item.sequence);
  const p = data.payload || {};
  if (value.type === 'stream.delta' && !item.terminal) {
    const bytes = encoder.encode(item.text), delta = encoder.encode(p.delta || ''); const offset = data.text_offset ?? bytes.length;
    if (offset > bytes.length) item.status = 'gap';
    else if (offset + delta.length > bytes.length) item.text += decoder.decode(delta.slice(bytes.length - offset));
    room.generating = true;
  }
  if (value.type === 'stream.cancel' || value.type === 'stream.error' || value.type === 'stream.finish') {
    if (typeof p.snapshot?.text === 'string') item.text = p.snapshot.text;
    if (value.type === 'stream.cancel') item.status = 'cancelled';
    else if (value.type === 'stream.error') item.status = 'error';
    else if (!['cancelled', 'error'].includes(item.status)) item.status = 'done';
    item.terminal = true; room.generating = false;
  } else if (!item.status) item.status = 'generating';
  log(`SDK ${value.type}`, room); render();
}
function renderChat(role: Role) {
  const room = selected(role); if (!room) return;
  const container = $(`#${role}-messages`);
  const atEnd = container.scrollHeight - container.scrollTop - container.clientHeight < 100;
  const oldScroll = container.scrollTop;
  const values = [...rows(role, room).values()].sort((a, b) => Number(BigInt(a.sequence) - BigInt(b.sequence)));
  container.replaceChildren();
  const roomVisitor = work!.visitors.find(v => v.id === room.visitorId);
  const roomVisitorName = displayVisitorName(room.visitorId, room.visitorName);
  for (const item of values) {
    const el = document.createElement('div'); el.dataset.messageKey = item.key; el.dataset.status = item.status;
    if (item.notice) {
      el.className = 'system-notice';
      el.textContent = item.noticeStatus ? roomNoticeLabel(item.noticeStatus) : item.text;
    } else {
      const own = role === 'customer' ? item.author === room.visitorId || item.author === roomVisitor?.uid : item.author === work!.agent.uid;
      el.className = `message${own ? ' own' : ''}${item.stream ? ' stream-message' : ''}`;
      el.innerHTML = '<span class="message-author"></span><div class="bubble"></div><small class="message-status"></small>';
      el.querySelector('.message-author')!.textContent = item.author === work!.agent.uid ? t('agentName') : item.author === roomVisitor?.uid ? roomVisitorName : t('botName');
      const text = el.querySelector<HTMLElement>('.bubble')!; text.textContent = item.text;
      if (!item.text && item.stream && !item.terminal) { text.classList.add('typing'); text.textContent = '···'; }
      el.querySelector('.message-status')!.textContent = streamStatusLabel(item.status);
    }
    container.append(el);
  }
  if (atEnd) container.scrollTop = container.scrollHeight; else container.scrollTop = oldScroll;
}
async function recover(role: Role, room = selected(role)) {
  if (!room || !work) return;
  restoring[role] = true; render();
  try {
    const history = await api('/history', {roomId: room.id, actor: role});
    for (const message of history.messages || []) ordinary(role, message, true);
    // An in-progress snapshot may omit its base message: buffered live events
    // follow the snapshot using UTF-8 offsets and Event ID deduplication.
    for (const apply of buffered[role].splice(0)) apply();
  } finally { restoring[role] = false; render(); }
}
async function connect(role: Role) {
  if (!work) return;
  const generation = role === 'customer' ? ++customerGeneration : ++agentGeneration;
  const current = () => generation === (role === 'customer' ? customerGeneration : agentGeneration);
  const old = role === 'customer' ? customer : agent; old?.destroy(); buffered[role].length = 0;
  if (role === 'customer') customerOnline = false; else agentOnline = false;
  const identity = role === 'customer' ? work.visitors.find(v => v.id === visitorId)! : work.agent;
  const client = WKIM.init(work.wsUrl, {uid: identity.uid, token: identity.token, deviceFlag: 1}, {singleton: false});
  if (role === 'customer') customer = client; else agent = client;
  const receive = (apply: () => void) => {
    if (!current()) return;
    if (!restoring[role]) { apply(); return; }
    if (buffered[role].length < 512) buffered[role].push(() => { if (current()) apply(); });
    else { client.disconnect(); buffered[role].length = 0; showError(new I18nError('errHistoryOverflow')); }
  };
  client.on(WKIMEvent.Message, message => receive(() => { ordinary(role, message); render(); }));
  client.on(WKIMEvent.CustomEvent, value => receive(() => event(role, value)));
  client.on(WKIMEvent.Connect, () => {
    if (!current()) return;
    if (role === 'customer') customerOnline = true; else agentOnline = true;
    void action(async () => { update(await api('/state')); await recover(role); });
  });
  client.on(WKIMEvent.Disconnect, () => { if (!current()) return; if (role === 'customer') customerOnline = false; else agentOnline = false; render(); });
  client.on(WKIMEvent.Error, () => { if (current()) log('', undefined, '', 'logSdkError'); });
  await client.connect(); render();
}
async function action(fn: () => Promise<void>) {
  errorState = null; renderError();
  try { await fn(); } catch (error) { showError(error); } finally { render(); }
}
async function control(route: string, role: Role, extra = {}) {
  const room = selected(role); if (!room || busy) return;
  busy = true; render();
  await action(async () => { update(await api(route, {roomId: room.id, requestId: crypto.randomUUID(), ...extra})); });
  busy = false; render();
}
async function submit(role: Role) {
  const input = $<HTMLTextAreaElement>(`#${role}-question`), room = selected(role);
  const content = input.value.trim(); if (!content || !room || busy || !actorOnline(role)) return;
  const requestId = input.dataset.retryId || crypto.randomUUID();
  input.dataset.retryId = requestId;
  busy = true; render();
  await action(async () => { update(await api('/send', {roomId: room.id, actor: role, content, requestId})); input.value = ''; delete input.dataset.retryId; });
  busy = false; render();
}
$('#start').onclick = () => void action(async () => {
  starting = true; render();
  try { const next = await api('/session', {}); capability = next.token; update(next); await Promise.all([connect('customer'), connect('agent')]); }
  finally { starting = false; render(); }
});
$('#handoff').onclick = () => void control('/handoff', 'customer');
$('#accept').onclick = () => void control('/accept', 'agent');
$('#end').onclick = () => void control('/end', 'agent');
$('#new').onclick = () => void action(async () => {
  busy = true; render();
  try { const next = await api('/new', {visitorId, requestId: crypto.randomUUID()}); const roomId = next.rooms.filter((r: Room) => r.visitorId === visitorId).at(-1).id; switchRoom('customer', roomId); switchRoom('agent', roomId); update(next); await Promise.all([recover('customer'), recover('agent')]); }
  finally { busy = false; render(); }
});
for (const role of ['customer', 'agent'] as const) {
  $(`#${role}-composer`).onsubmit = e => { e.preventDefault(); void submit(role); };
  $(`#${role}-question`).onkeydown = e => { if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && e.keyCode !== 229) { e.preventDefault(); void submit(role); } };
  $(`#${role}-question`).oninput = () => { delete $(`#${role}-question`).dataset.retryId; };
  $(`#${role}-disconnect`).onclick = () => void action(async () => { if (actorOnline(role)) (role === 'customer' ? customer : agent)?.disconnect(); else await connect(role); });
}
$<HTMLSelectElement>('#visitor-select').onchange = () => void action(async () => {
  visitorId = $<HTMLSelectElement>('#visitor-select').value;
  switchRoom('customer', work!.rooms.filter(r => r.visitorId === visitorId).at(-1)!.id);
  render(); saveSelection(); await connect('customer');
});
$<HTMLSelectElement>('#customer-history').onchange = () => void action(async () => { switchRoom('customer', $<HTMLSelectElement>('#customer-history').value); await recover('customer'); });
document.querySelectorAll<HTMLButtonElement>('[data-question]').forEach(e => { e.onclick = () => { $<HTMLTextAreaElement>('#customer-question').value = e.dataset.question!; void submit('customer'); }; });
document.querySelectorAll<HTMLButtonElement>('[data-reply]').forEach(e => { e.onclick = () => { $<HTMLTextAreaElement>('#agent-question').value = e.dataset.reply!; $('#agent-question').focus(); }; });
document.querySelectorAll<HTMLButtonElement>('[data-filter]').forEach(e => { e.onclick = () => { filter = e.dataset.filter!; document.querySelectorAll('[data-filter]').forEach(b => b.classList.toggle('active', b === e)); renderRoomList(); }; });
document.querySelectorAll<HTMLButtonElement>('[data-view]').forEach(e => { e.onclick = () => { $('.workspace').dataset.view = e.dataset.view; document.querySelectorAll('[data-view].active').forEach(b => b.classList.remove('active')); e.classList.add('active'); }; });
function settings() {
  const cfg = work?.config;
  $<HTMLInputElement>('#backend-url').value = backend;
  if (cfg) {
    $<HTMLSelectElement>('#mode').value = cfg.mode; $<HTMLInputElement>('#model-url').value = cfg.url; $<HTMLInputElement>('#model-name').value = cfg.model;
    $<HTMLInputElement>('#model-key').placeholder = cfg.keyConfigured ? t('apiKeyConfiguredPlaceholder') : t('apiKeyPlaceholder');
    $<HTMLTextAreaElement>('#simulation-text').value = cfg.text; $<HTMLInputElement>('#interval').value = String(cfg.interval);
  }
  mode(); $<HTMLDialogElement>('#settings').showModal();
}
function mode() { const real = $<HTMLSelectElement>('#mode').value === 'model'; $('#model-options').hidden = !real; $('#simulation-options').hidden = real; }
$('#settings-button').onclick = settings;
$('#settings').onclose = () => { $<HTMLInputElement>('#model-key').value = ''; };
$('#settings-close').onclick = () => { $<HTMLInputElement>('#model-key').value = ''; $<HTMLDialogElement>('#settings').close(); };
$<HTMLSelectElement>('#mode').onchange = mode;
$('#backend-url').onchange = () => { if (work) return; try { const url = new URL($<HTMLInputElement>('#backend-url').value); if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) throw Error(); backend = url.origin; } catch { showError(new I18nError('errInvalidBackendUrl')); } };
$('#config-form').onsubmit = e => { e.preventDefault(); void action(async () => {
  const apiKey = $<HTMLInputElement>('#model-key').value;
  update(await api('/config', {mode: $<HTMLSelectElement>('#mode').value, url: $<HTMLInputElement>('#model-url').value, model: $<HTMLInputElement>('#model-name').value, ...(apiKey ? {apiKey} : {}), text: $<HTMLTextAreaElement>('#simulation-text').value, interval: Number($<HTMLInputElement>('#interval').value)}));
  $<HTMLInputElement>('#model-key').value = '';
  configSavedVisible = true;
  $('#config-result').textContent = t('configSaved');
}); };
$('#resync').onclick = () => void action(async () => { update(await api('/state')); await Promise.all([recover('customer'), recover('agent')]); });
window.addEventListener('pagehide', () => { customer?.disconnect(); agent?.disconnect(); $<HTMLInputElement>('#model-key').value = ''; });

onDemoLocaleChange(() => {
  applyStaticI18n();
  render();
});

applyStaticI18n();
render();
try {
  const stored = sessionStorage.getItem(storage);
  if (stored) {
    const saved = JSON.parse(stored); backend = saved.backend; capability = saved.capability; visitorId = saved.visitorId; customerRoomId = saved.customerRoomId; agentRoomId = saved.agentRoomId;
    void action(async () => { update(await api('/state')); await Promise.all([connect('customer'), connect('agent')]); });
  }
} catch { sessionStorage.removeItem(storage); }
