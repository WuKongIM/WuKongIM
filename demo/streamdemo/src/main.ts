import { WKIM, WKIMEvent } from 'easyjssdk';
import { completionURL, streamCompletion, type ChatMessage, type ModelConfig } from './model';
import {
  bindLanguageSwitcher,
  demoLangHeaders,
  getDemoLocale,
  initDemoLocale,
  onDemoLocaleChange,
  renderLanguageSwitcherHTML,
} from '../../shared/i18n';
import { STREAM_TOPIC_RE, t, type StreamMessageKey } from './i18n';
import './style.css';
import { demoHomeURL } from '../../shared/home';
import '../../shared/home.css';

initDemoLocale();

type Credentials = { api: string; reader: string; writer: string; token: string; channel: string };
type StreamData = { channel_id: string; channel_type: number; client_msg_no: string; event_key: string; payload: any; text_offset?: number };
type RowStatus = 'generating' | 'gap' | 'cancelled' | 'error' | 'done';
type GeneratorState = 'idle' | 'generating' | 'cancelled' | 'error' | 'done' | 'writeFailed';
type ErrorState = { key: StreamMessageKey; params?: Record<string, string | number> } | { raw: string } | null;
type Row = { key: string; text: string; status: RowStatus; finished: boolean; seen: Set<string>; element: HTMLElement };
type Run = { key: string; text: string; stop: '' | 'cancel' | 'error'; index: number; controller: AbortController };

const $ = <T extends HTMLElement = HTMLElement>(selector: string) => document.querySelector<T>(selector)!;
const storageKey = 'wk-streamdemo-session';
const modelStorageKey = 'wk-streamdemo-model';
const modelProxy = document.querySelector<HTMLMetaElement>('meta[name="wk-model-proxy"]')?.content || (import.meta.env.DEV ? '/streamdemo/api/chat' : undefined);
const encode = new TextEncoder();
const decode = new TextDecoder();
const delay = (ms: number) => new Promise(resolve => setTimeout(resolve, ms));
const rows = new Map<string, Row>();
const userRows = new Map<string, HTMLElement>();
const logs: string[] = [];
let credentials: Credentials | undefined;
let writer: WKIM | undefined;
let reader: WKIM | undefined;
let readerOnline = false;
let writerOnline = false;
let identityConnected = false;
let restoring = false;
let connecting = false;
let buffered: any[] = [];
let run: Run | undefined;
let sendingQuestion = false;
let generatorState: GeneratorState = 'idle';
let hasGeneratedOutput = false;
let errorState: ErrorState = null;

const ROW_STATUS_KEYS: Record<RowStatus, StreamMessageKey> = {
  generating: 'statusGenerating',
  gap: 'statusGap',
  cancelled: 'statusCancelled',
  error: 'statusError',
  done: 'statusDone',
};

const GENERATOR_STATE_KEYS: Record<GeneratorState, StreamMessageKey> = {
  idle: 'genStateIdle',
  generating: 'genStateGenerating',
  cancelled: 'genStateCancelled',
  error: 'genStateError',
  done: 'genStateDone',
  writeFailed: 'genStateWriteFailed',
};

function rowStatusLabel(status: RowStatus): string {
  return t(ROW_STATUS_KEYS[status]);
}

$('#app').innerHTML = `
  <main class="chat-shell">
    <header class="chat-header">
      <div class="brand">
        <div class="brand-controls">
          <a class="demo-home-link" data-demo-home><span aria-hidden="true">←</span><span data-i18n="backHome"></span></a>
          ${renderLanguageSwitcherHTML()}
        </div>
        <div class="connection" data-testid="connection"><span id="dot"></span><span id="connection-state"></span></div>
      </div>
      <div class="assistant-profile">
        <svg class="avatar" viewBox="0 0 100 100" aria-hidden="true"><path d="M48 9C63 7 73 30 84 52C97 75 78 87 49 86C19 87 5 77 16 55C26 34 32 12 48 9Z" fill="#ffd35b"/><path d="M37 49h22m-37-4-7-1m58 1 7-1" stroke="#333126" stroke-width="2.4"/><ellipse cx="32" cy="44" rx="11" ry="15" fill="none" stroke="#333126" stroke-width="3"/><ellipse cx="66" cy="44" rx="11" ry="15" fill="none" stroke="#333126" stroke-width="3"/><path d="m28 43 6 2m29-2 6 2M44 67q6 5 12 0" fill="none" stroke="#333126" stroke-linecap="round" stroke-width="2.5"/><path d="m49 80-16-6v15l16-6 16 6V74l-16 6" fill="#333126"/></svg>
        <h1 data-i18n="assistantTitle"></h1><p data-i18n="assistantTagline"></p>
      </div>
      <details id="settings" class="settings"><summary><span data-i18n="settingsSummary"></span> <span class="settings-gear" aria-hidden="true">⚙</span></summary>
        <div class="settings-body">
          <h2 data-i18n="settingsHeading"></h2><p class="hint" data-i18n="settingsHint"></p>
          <label><span data-i18n="apiLabel"></span><input id="api" data-i18n-aria="apiLabel" spellcheck="false"></label>
          <button id="disconnect" class="secondary" disabled></button>
          <p id="identity" class="hint"></p>
          <label><span data-i18n="replySourceLabel"></span><select id="mode" data-i18n-aria="replySourceLabel"><option value="simulate" data-i18n="modeSimulate"></option><option value="model" data-i18n="modeModel"></option></select></label>
          <div id="model-options" hidden><label><span data-i18n="modelUrlLabel"></span><input id="model-url" data-i18n-aria="modelUrlLabel" type="url" placeholder="https://your-provider.example/v1" spellcheck="false"></label>
            <label><span data-i18n="apiKeyLabel"></span><input id="model-key" data-i18n-aria="apiKeyLabel" data-i18n-placeholder="apiKeyPlaceholder" type="password" autocomplete="off"></label>
            <label><span data-i18n="modelNameLabel"></span> <span class="optional" data-i18n="optionalTag"></span><input id="model-name" data-i18n-aria="modelNameLabel" data-i18n-placeholder="modelNamePlaceholder" spellcheck="false"></label>
            <p class="hint" data-i18n="${modelProxy ? 'modelHintProxy' : 'modelHintDirect'}"></p>
          </div>
          <div id="simulation-options"><label><span data-i18n="simPromptLabel"></span> <span class="optional" data-i18n="optionalTag"></span><textarea id="prompt" data-i18n-aria="simPromptAria" data-i18n-placeholder="simPromptPlaceholder" maxlength="4096"></textarea></label>
          <div class="controls"><label><span data-i18n="chunkSizeLabel"></span><input id="chunk" data-i18n-aria="chunkSizeLabel" type="number" min="1" max="64" value="4"></label><label><span data-i18n="intervalLabel"></span><input id="interval" data-i18n-aria="intervalAria" type="number" min="40" max="2000" value="100"></label></div>
          </div>
          <div class="actions"><button id="generate" class="secondary" disabled data-i18n="startGenerate"></button><button id="fail" class="danger" disabled data-i18n="simulateFail"></button></div>
          <p class="hint" data-i18n="generateHint"></p>
          <details class="trace"><summary><span data-i18n="traceSummary"></span> <span id="generator-state"></span></summary><button id="clear" class="secondary" data-i18n="clearLogs"></button><pre id="logs"></pre><div class="hint" data-i18n="generatedPreviewLabel"></div><pre id="generated"></pre></details>
          <p class="protocol"><span data-i18n="protocolOnline"></span><br><span data-i18n="protocolOffline"></span></p>
        </div>
      </details>
    </header>
    <section id="messages" role="log" data-i18n-aria="messagesAria" aria-live="polite">
      <div class="day-label" data-i18n="dayToday"></div>
      <div class="greeting assistant-message"><div class="bubble" data-i18n="greetingLine1"></div></div>
      <div class="greeting assistant-message"><div class="bubble"><span data-i18n="greetingLine2a"></span><br><span data-i18n="greetingLine2b"></span></div></div>
      <div id="suggestions"><button class="suggestion" data-suggestion="1"><span class="suggestion-label" data-i18n="suggestion1Label"></span> <span aria-hidden="true">↗</span></button><button class="suggestion" data-suggestion="2"><span class="suggestion-label" data-i18n="suggestion2Label"></span> <span aria-hidden="true">↗</span></button></div>
    </section>
    <div class="composer-area">
      <div id="error" role="alert"></div>
      <div id="connect-cta"><span id="connect-hint"></span><button id="prepare" data-i18n="btnPrepare"></button><button id="retry-connect" class="secondary" hidden data-i18n="btnRetryConnect"></button><button id="reset-session" class="secondary" hidden data-i18n="btnResetSession"></button></div>
      <div class="composer-meta"><span id="chat-status"></span><button id="cancel" class="stop" disabled data-i18n="btnCancel"></button></div>
      <form id="composer"><button id="more" type="button" data-i18n-aria="openSettingsAria">＋</button><textarea id="question" data-i18n-aria="questionAria" data-i18n-placeholder="questionPlaceholder" rows="1" maxlength="1000" disabled></textarea><button id="send" type="submit" data-i18n-aria="sendAria" disabled><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M12 19V5m-6 6 6-6 6 6" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg></button></form>
    </div>
  </main>`;

$<HTMLAnchorElement>('[data-demo-home]').href = demoHomeURL(import.meta.env.DEV);
bindLanguageSwitcher(document);

$('#api').setAttribute('value', new URLSearchParams(location.search).get('apiurl') || document.querySelector<HTMLMetaElement>('meta[name="wk-api-base"]')?.content || (import.meta.env.DEV ? 'http://127.0.0.1:5001' : location.origin));

function renderIdentity() {
  if (identityConnected && credentials) {
    $('#identity').textContent = t('identitySummary', {
      reader: credentials.reader,
      writer: credentials.writer,
      channel: credentials.channel,
    });
  } else {
    $('#identity').textContent = t('identityHint');
  }
}

function setGeneratorState(next: GeneratorState) {
  generatorState = next;
  $('#generator-state').textContent = t(GENERATOR_STATE_KEYS[next]);
}

function renderError() {
  if (!errorState) {
    $('#error').textContent = '';
  } else if ('key' in errorState) {
    $('#error').textContent = t(errorState.key, errorState.params);
  } else {
    $('#error').textContent = errorState.raw;
  }
}

function clearError() {
  errorState = null;
  renderError();
}

function showErrorKey(key: StreamMessageKey, params?: Record<string, string | number>) {
  errorState = { key, params };
  renderError();
}

function log(source: string, type: string, body: unknown) {
  logs.push(`${new Date().toLocaleTimeString(getDemoLocale())}  ${source}  ${type}\n${JSON.stringify(body, (key, value) => key === 'token' ? '[redacted]' : value, 2)}`);
  if (logs.length > 160) logs.shift();
  $('#logs').textContent = logs.join('\n\n');
  $('#logs').scrollTop = $('#logs').scrollHeight;
}

function errorText(error: unknown): string {
  if (error instanceof Error) return error.message;
  if (error && typeof error === 'object' && 'message' in error && typeof error.message === 'string') return error.message;
  return typeof error === 'string' ? error : t('errRequestFailed');
}

function showError(error: unknown) {
  errorState = { raw: errorText(error) };
  renderError();
}

function state() {
  const ready = readerOnline && writerOnline;
  $('#connection-state').textContent = connecting
    ? t('connConnecting')
    : restoring
      ? t('connRestoring')
      : ready
        ? t('connOnline')
        : readerOnline
          ? t('connWriterOffline')
          : credentials
            ? t('connOffline')
            : t('connDisconnected');
  $('#dot').classList.toggle('online', ready);
  $('#disconnect').textContent = readerOnline ? t('disconnectReader') : t('reconnectReader');
  $('#disconnect').toggleAttribute('disabled', !credentials || connecting);
  $('#prepare').toggleAttribute('disabled', connecting || !!credentials);
  $('#prepare').hidden = !!credentials;
  $('#retry-connect').hidden = !credentials;
  $('#reset-session').hidden = !credentials;
  $('#retry-connect').toggleAttribute('disabled', connecting || restoring || !!run || sendingQuestion);
  $('#reset-session').toggleAttribute('disabled', connecting || restoring || !!run || sendingQuestion);
  $('#connect-hint').textContent = connecting
    ? t('connectHintConnecting')
    : credentials
      ? t('connectHintRetry')
      : t('connectHintIdle');
  $('#api').toggleAttribute('disabled', !!credentials || connecting);
  $('#generate').toggleAttribute('disabled', !writerOnline || !!run);
  $('#send').toggleAttribute('disabled', !readerOnline || !writerOnline || !!run || sendingQuestion || restoring);
  $('#question').toggleAttribute('disabled', !readerOnline || !writerOnline || sendingQuestion);
  $('#connect-cta').hidden = ready;
  $('#chat-status').textContent = run
    ? (run.stop ? t('chatStatusStopping') : t('chatStatusReplying'))
    : (modelMode() ? t('chatStatusModel') : t('chatStatusSimulate'));
  $('#composer').classList.toggle('generating', !!run);
  $('#model-options').hidden = !modelMode();
  $('#simulation-options').hidden = modelMode();
  for (const id of ['mode', 'model-url', 'model-key', 'model-name']) $(`#${id}`).toggleAttribute('disabled', !!run || sendingQuestion);
  for (const id of ['cancel', 'fail']) $(`#${id}`).toggleAttribute('disabled', !run || !!run.stop);
}

function applyLocale() {
  document.title = t('pageTitle');
  for (const el of document.querySelectorAll<HTMLElement>('[data-i18n]')) {
    const key = el.dataset.i18n as StreamMessageKey;
    el.textContent = t(key);
  }
  for (const el of document.querySelectorAll<HTMLElement>('[data-i18n-aria]')) {
    const key = el.dataset.i18nAria as StreamMessageKey;
    el.setAttribute('aria-label', t(key));
  }
  for (const el of document.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('[data-i18n-placeholder]')) {
    const key = el.dataset.i18nPlaceholder as StreamMessageKey;
    el.placeholder = t(key);
  }
  for (const button of document.querySelectorAll<HTMLButtonElement>('[data-suggestion]')) {
    button.dataset.question = button.dataset.suggestion === '2' ? t('suggestion2Question') : t('suggestion1Question');
  }
  renderIdentity();
  setGeneratorState(generatorState);
  if (!hasGeneratedOutput) $('#generated').textContent = t('generatedWaiting');
  for (const row of rows.values()) {
    row.element.querySelector('.status')!.textContent = rowStatusLabel(row.status);
  }
  renderError();
  bindLanguageSwitcher(document);
  state();
}

onDemoLocaleChange(() => {
  applyLocale();
});

async function post(route: string, body: any) {
  if (!credentials) throw Error(t('errNotConnected'));
  log('HTTP →', route, body);
  const response = await fetch(credentials.api + route, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body), signal: AbortSignal.timeout(10000) });
  const value = await response.json();
  log('HTTP ←', route, value);
  if (!response.ok || value.status && value.status !== 200) throw Error(`${route}: ${value.msg || value.error || response.status}`);
  return value;
}

function placeMessage(element: HTMLElement, sequence?: string | number) {
  if (sequence) element.dataset.sequence = String(sequence);
  const list = $('#messages');
  const ordered = [...list.querySelectorAll<HTMLElement>('[data-message-key]')];
  const next = ordered.find(other => other !== element && element.dataset.sequence && other.dataset.sequence && BigInt(other.dataset.sequence) > BigInt(element.dataset.sequence));
  list.insertBefore(element, next || null);
  // Bound both ordinary and stream message DOM/state to the recovered page size.
  while (list.querySelectorAll('[data-message-key]').length > 40) {
    const oldest = list.querySelector<HTMLElement>('[data-message-key]')!;
    rows.delete(oldest.dataset.messageKey!); userRows.delete(oldest.dataset.messageKey!); oldest.remove();
  }
}

function messagePayload(payload: any): any {
  if (typeof payload !== 'string') return payload || {};
  try { return JSON.parse(decode.decode(Uint8Array.from(atob(payload), character => character.charCodeAt(0)))); }
  catch { return {}; }
}

function showUserMessage(key: string, payload: any, sequence?: number) {
  const content = messagePayload(payload).content;
  if (typeof content !== 'string' || !key) return;
  $('#suggestions').hidden = true;
  let element = userRows.get(key);
  if (!element) { element = document.createElement('div'); element.className = 'user-message'; element.dataset.messageKey = key; element.innerHTML = '<div class="bubble body"></div>'; userRows.set(key, element); }
  element.querySelector('.body')!.textContent = content;
  placeMessage(element, sequence);
  $('#messages').scrollTop = $('#messages').scrollHeight;
}

function ensureRow(key: string, sequence?: string | number): Row {
  let row = rows.get(key);
  if (row) { if (sequence) placeMessage(row.element, sequence); return row; }
  const element = document.createElement('div'); element.className = 'stream-message assistant-message'; element.dataset.messageKey = key;
  element.innerHTML = '<div class="bubble"><div class="body"></div><span class="typing" aria-hidden="true"><i></i><i></i><i></i></span></div><small class="status"></small>';
  element.querySelector('.status')!.textContent = rowStatusLabel('generating');
  element.dataset.status = 'generating';
  placeMessage(element, sequence);
  row = { key, text: '', status: 'generating', finished: false, seen: new Set(), element };
  rows.set(key, row);
  return row;
}

function render(row: Row) {
  row.element.querySelector('.body')!.textContent = row.text;
  row.element.querySelector('.status')!.textContent = rowStatusLabel(row.status);
  row.element.dataset.status = row.status;
  $('#messages').scrollTop = $('#messages').scrollHeight;
}

function receiveEvent(event: any) {
  const data = event.data as StreamData;
  if (!credentials || !event.type?.startsWith('stream.') || data?.channel_id !== credentials.channel || data.channel_type !== 2 || !data.client_msg_no) return;
  if (data.event_key !== 'main' && event.type !== 'stream.finish') return;
  const row = ensureRow(data.client_msg_no, event.data.message_seq);
  if (row.seen.has(event.id)) return;
  if (row.seen.size >= 2048) row.seen.delete(row.seen.values().next().value!);
  row.seen.add(event.id);
  const payload = data.payload || {};
  if (event.type === 'stream.delta' && !row.finished) {
    const delta = encode.encode(payload.delta || ''); const bytes = encode.encode(row.text);
    const offset = data.text_offset ?? bytes.length;
    if (offset > bytes.length) row.status = 'gap';
    else if (offset + delta.length > bytes.length) row.text += decode.decode(delta.slice(bytes.length - offset));
  }
  if (['stream.close', 'stream.cancel', 'stream.error', 'stream.finish', 'stream.snapshot'].includes(event.type)) {
    const snapshot = payload.snapshot || payload;
    if (snapshot.kind === 'text' && typeof snapshot.text === 'string') row.text = snapshot.text;
  }
  if (event.type === 'stream.cancel') { row.status = 'cancelled'; row.finished = true; }
  if (event.type === 'stream.error') { row.status = 'error'; row.finished = true; }
  if (['stream.close', 'stream.finish'].includes(event.type)) { if (!['cancelled', 'error'].includes(row.status)) row.status = 'done'; row.finished = true; }
  render(row);
}

// Recovery runs once per successful connection, never as an online polling loop.
// Buffer arriving events until history has been applied; UTF-8 offsets prevent
// deltas already covered by that snapshot from being appended a second time.
async function recover() {
  if (!credentials) return;
  restoring = true; buffered = []; state();
  try {
    const history = await post('/channel/messagesync', { login_uid: credentials.reader, channel_id: credentials.channel, channel_type: 2, limit: 40, event_summary_mode: 'full' });
    for (const message of history.messages || []) {
      if (!(message.setting & 2)) { if (message.from_uid === credentials.reader) showUserMessage(message.client_msg_no, message.payload, message.message_seq); continue; }
      const row = ensureRow(message.client_msg_no, message.message_seq);
      const lane = message.event_meta?.events?.find((e: any) => e.event_key === 'main');
      if (lane?.snapshot?.kind === 'text') row.text = lane.snapshot.text || '';
      row.status = lane?.status === 'cancelled'
        ? 'cancelled'
        : lane?.status === 'error'
          ? 'error'
          : message.event_meta?.completed || lane?.status === 'closed'
            ? 'done'
            : 'generating';
      row.finished = row.status !== 'generating';
      render(row);
    }
  } finally {
    restoring = false;
    const pending = buffered; buffered = [];
    for (const event of pending) receiveEvent(event);
    state();
  }
}

async function connect() {
  if (!credentials || connecting) return;
  connecting = true; state(); clearError();
  try {
    log('HTTP →', 'GET /route', { uid: credentials.reader });
    const response = await fetch(credentials.api + '/route?uid=' + encodeURIComponent(credentials.reader), { signal: AbortSignal.timeout(10000) });
    if (!response.ok) throw Error(`/route: ${response.status}`);
    const route = await response.json(); log('HTTP ←', 'GET /route', route);
    const ws = route.wss_addr || route.ws_addr;
    if (!ws) throw Error(t('errRouteNoWs'));
    reader?.destroy();
    reader = WKIM.init(ws, { uid: credentials.reader, token: credentials.token, deviceFlag: 1 }, { singleton: false });
    reader.on(WKIMEvent.Message, (message: any) => {
      log('SDK ←', 'Message', { clientMsgNo: message.clientMsgNo, channelId: message.channelId, setting: message.setting });
      if (message.channelId !== credentials?.channel || !message.clientMsgNo) return;
      if (message.setting?.stream) render(ensureRow(message.clientMsgNo, message.messageSeq));
      else if (message.fromUid === credentials?.reader) showUserMessage(message.clientMsgNo, message.payload, message.messageSeq);
    });
    reader.on(WKIMEvent.CustomEvent, (event: any) => {
      log('SDK ←', event.type, event.data);
      if (restoring) {
        if (buffered.length < 2048) buffered.push(event);
        else showErrorKey('errTooManyRecoveryEvents');
      } else {
        receiveEvent(event);
      }
    });
    reader.on(WKIMEvent.Disconnect, () => { readerOnline = false; state(); });
    reader.on(WKIMEvent.Connect, () => { readerOnline = true; void recover().catch(showError); });
    reader.on(WKIMEvent.Error, (error: unknown) => { log('SDK ←', 'Error', String(error)); showError(error); });
    await connectPeer(reader);
    if (!writerOnline) {
      writer?.destroy();
      writer = WKIM.init(ws, { uid: credentials.writer, token: credentials.token, deviceFlag: 1 }, { singleton: false });
      writer.on(WKIMEvent.Connect, () => { writerOnline = true; state(); });
      writer.on(WKIMEvent.Disconnect, () => { writerOnline = false; state(); });
      writer.on(WKIMEvent.Error, (error: unknown) => { log('SDK ←', 'Writer Error', errorText(error)); showError(error); });
      await connectPeer(writer);
    }
    identityConnected = true;
    renderIdentity();
  } catch (error) {
    reader?.destroy(); writer?.destroy(); reader = writer = undefined;
    readerOnline = writerOnline = false;
    showErrorKey('errConnectFailed', { reason: errorText(error) });
  } finally { connecting = false; state(); }
}

// Bound an SDK handshake even when a WebSocket never opens; failed peers are destroyed by connect().
async function connectPeer(peer: WKIM) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    await Promise.race([peer.connect(), new Promise<never>((_, reject) => {
      timer = setTimeout(() => reject(Error(t('errWsTimeout'))), 15000);
    })]);
  } finally { if (timer) clearTimeout(timer); }
}

$('#prepare').onclick = async () => {
  const api = $('#api') as HTMLInputElement;
  try {
    const parsed = new URL(api.value); if (!['http:', 'https:'].includes(parsed.protocol)) throw Error(t('errInvalidApiUrl'));
    const id = crypto.randomUUID().slice(0, 8);
    credentials = { api: parsed.href.replace(/\/$/, ''), reader: `streamdemo-reader-${id}`, writer: `streamdemo-writer-${id}`, channel: `streamdemo-room-${id}`, token: crypto.randomUUID() };
    connecting = true; state();
    for (const uid of [credentials.reader, credentials.writer]) await post('/user/token', { uid, token: credentials.token, device_flag: 1, device_level: 0 });
    await post('/channel', { channel_id: credentials.channel, channel_type: 2, subscribers: [credentials.reader, credentials.writer] });
    sessionStorage.setItem(storageKey, JSON.stringify(credentials));
    connecting = false; await connect();
  } catch (error) { if (!readerOnline) credentials = undefined; connecting = false; state(); showError(error); }
};

$('#disconnect').onclick = () => { if (readerOnline) reader?.disconnect(); else void connect(); };
$('#retry-connect').onclick = () => { void connect(); };
$('#reset-session').onclick = () => {
  if (connecting || restoring || run || sendingQuestion) return;
  reader?.destroy(); writer?.destroy(); reader = writer = undefined;
  readerOnline = writerOnline = false; identityConnected = false; credentials = undefined;
  sessionStorage.removeItem(storageKey);
  rows.clear(); userRows.clear(); buffered = [];
  for (const message of $('#messages').querySelectorAll('[data-message-key]')) message.remove();
  $('#suggestions').hidden = false;
  clearError(); renderIdentity();
  state();
};
$('#clear').onclick = () => { logs.length = 0; $('#logs').textContent = ''; };
for (const [id, stop] of [['cancel', 'cancel'], ['fail', 'error']] as const) $(`#${id}`).onclick = () => { if (run) { run.stop = stop; run.controller.abort(); state(); } };

function modelMode() { return $<HTMLSelectElement>('#mode').value === 'model'; }
function modelConfig(): ModelConfig {
  const lang = getDemoLocale();
  return {
    url: completionURL($<HTMLInputElement>('#model-url').value.trim(), lang),
    apiKey: $<HTMLInputElement>('#model-key').value.trim(),
    model: $<HTMLInputElement>('#model-name').value.trim(),
    proxy: modelProxy,
    lang,
    headers: demoLangHeaders(lang),
  };
}

// Context follows committed message order. Failed/cancelled answers are omitted,
// and the latest 39 messages fit inside the demo proxy's bounded JSON request.
function conversation(): ChatMessage[] {
  const messages: ChatMessage[] = [];
  for (const element of $('#messages').querySelectorAll<HTMLElement>('[data-message-key]')) {
    const key = element.dataset.messageKey!; const row = rows.get(key);
    if (userRows.has(key)) messages.push({ role: 'user', content: element.querySelector('.body')!.textContent! });
    else if (row?.status === 'done' && row.text) messages.push({ role: 'assistant', content: row.text });
  }
  let chars = 0;
  return messages.slice(-39).reverse().filter(message => { chars += message.content.length; return chars <= 24000; }).reverse();
}

async function* simulate(text: string) {
  const chunks = Array.from(text);
  const size = Math.max(1, Math.min(64, Number(($<HTMLInputElement>('#chunk')).value) || 4));
  const interval = Math.max(40, Math.min(2000, Number(($<HTMLInputElement>('#interval')).value) || 180));
  for (let offset = 0; offset < chunks.length; offset += size) { yield chunks.slice(offset, offset + size).join(''); await delay(interval); }
}

async function generate(question: string, simulated = false) {
  if (!writerOnline || !writer || !credentials || run) return;
  clearError();
  const config = !simulated && modelMode() ? modelConfig() : undefined;
  const active: Run = { key: crypto.randomUUID(), text: '', stop: '', index: 0, controller: new AbortController() }; run = active; state();
  const append = async (type: string, payload: any) => {
    const body = { channel_id: credentials!.channel, channel_type: 2, from_uid: credentials!.writer, client_msg_no: active.key, event_id: `${active.key}:${++active.index}`, event_type: type, event_key: 'main', payload };
    if (type === 'stream.delta') $('#logs').dataset.lastDelta = JSON.stringify(body);
    await post('/message/event', body);
  };
  try {
    log('SDK →', 'send(stream)', { channel: credentials.channel, clientMsgNo: active.key });
    const ack = await writer.send(credentials.channel, 2, { type: 1, content: '' }, { clientMsgNo: active.key, setting: { stream: true } });
    if (ack.reasonCode !== 1) throw Error(t('errBaseMsgRejected', { code: ack.reasonCode }));
    log('SDK ←', 'SENDACK', ack);
    await append('stream.open', { kind: 'text' });
    hasGeneratedOutput = true;
    $('#generated').textContent = ''; setGeneratorState('generating');
    const deltas = config
      ? streamCompletion(config, conversation(), active.controller.signal, model => {
        $<HTMLInputElement>('#model-name').value = model;
        saveModelSettings();
        log(t('logModelIn'), t('logReplyStarted'), { model });
      }, config.lang)
      : simulate(reply(question));
    const iterator = deltas[Symbol.asyncIterator]();
    try {
      while (!active.stop) {
        let result: IteratorResult<string>;
        // Separate model/producer failures from uncertain IM event writes.
        try { result = await iterator.next(); }
        catch (error) {
          if (!active.stop) {
            active.stop = 'error';
            showError(error);
            log(t('logGenerator'), t('logFailed'), { message: t('logModelStreamError') });
          }
          break;
        }
        if (result.done || active.stop) break;
        await append('stream.delta', { kind: 'text', delta: result.value });
        active.text += result.value; $('#generated').textContent = active.text;
      }
    } finally { active.controller.abort(); await iterator.return?.(undefined).catch(() => {}); }
    const snapshot = { kind: 'text', text: active.text };
    if (active.stop) await append(`stream.${active.stop}`, { snapshot, error: active.stop === 'error' ? t('generatorErrorPayload') : undefined });
    await append('stream.finish', { snapshot });
    setGeneratorState(active.stop === 'cancel' ? 'cancelled' : active.stop === 'error' ? 'error' : 'done');
  } catch (error) { showError(error); setGeneratorState('writeFailed'); }
  finally { run = undefined; state(); }
}

function reply(question: string) {
  return $<HTMLTextAreaElement>('#prompt').value || (STREAM_TOPIC_RE.test(question)
    ? t('simReplyStream')
    : t('simReplyGeneral', { question }));
}

$('#generate').onclick = () => void generate(t('defaultStreamTopic'), true).catch(showError);
$('#composer').onsubmit = async event => {
  event.preventDefault();
  const question = $<HTMLTextAreaElement>('#question'); const content = question.value.trim();
  if (!content || !credentials || !reader || !readerOnline || !writerOnline || run || sendingQuestion || restoring) return;
  sendingQuestion = true; state(); clearError();
  try {
    if (modelMode()) modelConfig();
    const key = crypto.randomUUID();
    log('SDK →', 'send(question)', { channel: credentials.channel, clientMsgNo: key });
    const ack = await reader.send(credentials.channel, 2, { type: 1, content }, { clientMsgNo: key });
    if (ack.reasonCode !== 1) throw Error(t('errMsgRejected', { code: ack.reasonCode }));
    log('SDK ←', 'SENDACK', ack); showUserMessage(key, { content }, ack.messageSeq);
    question.value = ''; question.style.height = ''; $('#suggestions').hidden = true;
    await generate(content);
  } catch (error) { showError(error); }
  finally { sendingQuestion = false; state(); question.focus(); }
};
$('#question').onkeydown = event => { if (event.key === 'Enter' && !event.shiftKey && !event.isComposing) { event.preventDefault(); $<HTMLFormElement>('#composer').requestSubmit(); } };
$('#question').oninput = () => { const question = $('#question'); question.style.height = 'auto'; question.style.height = `${Math.min(question.scrollHeight, 130)}px`; };
$('#more').onclick = () => { $<HTMLDetailsElement>('#settings').open = !$<HTMLDetailsElement>('#settings').open; };
for (const button of document.querySelectorAll<HTMLButtonElement>('[data-suggestion]')) button.onclick = () => { $<HTMLTextAreaElement>('#question').value = button.dataset.question!; $('#question').focus(); };
function saveModelSettings() { sessionStorage.setItem(modelStorageKey, JSON.stringify({ mode: $<HTMLSelectElement>('#mode').value, url: $<HTMLInputElement>('#model-url').value, model: $<HTMLInputElement>('#model-name').value })); }
for (const id of ['mode', 'model-url', 'model-name']) $(`#${id}`).onchange = () => { saveModelSettings(); state(); };
try { const saved = JSON.parse(sessionStorage.getItem(modelStorageKey) || 'null'); if (saved) { $<HTMLSelectElement>('#mode').value = saved.mode === 'model' ? 'model' : 'simulate'; $<HTMLInputElement>('#model-url').value = saved.url || ''; $<HTMLInputElement>('#model-name').value = saved.model || ''; } } catch { sessionStorage.removeItem(modelStorageKey); }

applyLocale();

try {
  const saved = sessionStorage.getItem(storageKey);
  if (saved) {
    const value = JSON.parse(saved);
    if (!value || !['api', 'reader', 'writer', 'token', 'channel'].every(key => typeof value[key] === 'string' && value[key].trim())) throw Error('invalid saved session');
    const api = new URL(value.api);
    if (!['http:', 'https:'].includes(api.protocol) || api.username || api.password || api.search || api.hash) throw Error('invalid saved API');
    credentials = value; $<HTMLInputElement>('#api').value = value.api; void connect();
  }
} catch {
  credentials = undefined; sessionStorage.removeItem(storageKey);
  showErrorKey('errInvalidSavedSession'); state();
}
window.addEventListener('pagehide', () => { if (run) { run.stop = 'cancel'; run.controller.abort(); } $<HTMLInputElement>('#model-key').value = ''; reader?.destroy(); writer?.destroy(); });
