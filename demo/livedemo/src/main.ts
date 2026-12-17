import { WKIM, WKIMEvent, type RecvMessage } from 'easyjssdk';
import { demoHomeURL } from '../../shared/home';
import {
  initDemoLocale,
  getDemoLocale,
  onDemoLocaleChange,
  renderLanguageSwitcherHTML,
  bindLanguageSwitcher,
  demoLangHeaders,
} from '../../shared/i18n';
import '../../shared/home.css';
import './style.css';
import {
  bootstrap,
  snapshot,
  notification,
  controlResult,
  decodePayload,
  uuid,
  type Bootstrap,
  type Snapshot,
  type Notification,
  type ControlIntent,
  type AudiencePayload,
} from './contracts';
import { LiveStage } from './stage';
import { t, getScenes, type LiveMessageKey } from './i18n';

initDemoLocale();

type ChatRow = {
  id: string;
  fromUid: string;
  name: string;
  content: string;
  kind: 'barrage' | 'like';
  source: 'local' | 'incoming';
  time: string;
  ts?: number;
};
type SendIntent = {
  eventId: string;
  payload: AudiencePayload;
  status: 'sending' | 'unknown' | 'rejected';
  reason?: string;
};
type Denied = { version: number; observedRestriction: boolean };
type HostState = {
  key: string;
  intent?: ControlIntent;
  operationStatus?: 'unknown' | 'pending';
  notification?: Notification;
};
type Saved = {
  backend: string;
  session: Bootstrap;
  rows: ChatRow[];
  seen: string[];
  draft: string;
  joinNonce?: string;
  send?: SendIntent;
  denied?: Denied;
};
type LogEntry = {
  ts: number;
  key: LiveMessageKey;
  params?: Record<string, string | number>;
};
type ErrorState =
  | { kind: 'none' }
  | { kind: 'key'; key: LiveMessageKey }
  | { kind: 'raw'; message: string };
type SendStatusState =
  | { kind: 'none' }
  | { kind: 'key'; key: LiveMessageKey; params?: Record<string, string | number> };

class LocalizedError extends Error {
  constructor(readonly key: LiveMessageKey) {
    super(t(key));
  }
}

const $ = <T extends HTMLElement = HTMLElement>(selector: string) => document.querySelector<T>(selector)!;
const test = <T extends HTMLElement = HTMLElement>(id: string) => $<T>(`[data-testid="${id}"]`);
const storageKey = 'wk-live-demo-v1';
const query = new URLSearchParams(location.search);
const joinNonce = query.get('joinNonce') || undefined;
const inviteNonce = crypto.randomUUID();
const defaultBackend = () => {
  const value = document.querySelector<HTMLMetaElement>('meta[name="wk-live-backend"]')?.content;
  return value === 'same-origin' ? location.origin : value || 'http://127.0.0.1:5180';
};
function backendURL(value: string) {
  let url: URL;
  try {
    url = new URL(value);
  } catch {
    throw new LocalizedError('errBackendUrl');
  }
  if (
    !['http:', 'https:'].includes(url.protocol) ||
    url.username ||
    url.password ||
    url.search ||
    url.hash ||
    !['', '/'].includes(url.pathname)
  ) {
    throw new LocalizedError('errBackendUrl');
  }
  return url.origin;
}

let backend = backendURL(defaultBackend());
let session: Bootstrap | undefined;
let host: HostState | undefined;
let client: WKIM | undefined;
let generation = 0;
let recoveryEpoch = 0;
let online = false;
let ready = false;
let busy = false;
let controlling = false;
let recovering = false;
let connectionKey: LiveMessageKey = 'connNotJoined';
let sendIntent: SendIntent | undefined;
let denied: Denied | undefined;
let rows: ChatRow[] = [];
let seen: string[] = [];
let buffered: Snapshot[] = [];
let logs: LogEntry[] = [];
let notificationStatusKey: LiveMessageKey | '' = '';
let sendStatusState: SendStatusState = { kind: 'none' };
let errorState: ErrorState = { kind: 'none' };
let draft = '';
let visuals = true;
let scene = 0;
let lastSendAt = 0;

$('#app').innerHTML = `<div class="live-app"><header class="topbar"><a class="brand" data-demo-home><b>W</b>WuKongIM <small data-i18n="brandSub"></small></a><div class="top-actions"><a class="demo-home-link" data-demo-home><span aria-hidden="true">←</span><span data-i18n="backToHome"></span></a>${renderLanguageSwitcherHTML()}<button id="settings-open" type="button"><span class="label" data-i18n="demoSettings"></span> <span class="icon" aria-hidden="true">⚙</span></button></div></header>
<section class="intro"><div><span class="eyebrow" data-i18n="introEyebrow"></span><h1 data-i18n="launchTitle"></h1><p data-i18n="introSubtitle"></p></div><span class="chain"><i></i><span data-i18n="realMessagePath"></span></span></section>
<div id="error" role="alert"></div><div id="start-card"><div><strong data-i18n="startCardTitle"></strong><p id="start-description"></p></div><button class="primary" data-testid="start"><span data-i18n="enterRoom"></span> <span aria-hidden="true">↗</span></button></div>
<div class="session-line"><span data-testid="connection"></span><span data-testid="identity"></span></div>
<nav class="mobile-tabs" data-i18n-aria="mobileTabsAria"><button data-testid="role-viewer" class="active" data-i18n="roleViewer"></button><button data-testid="role-host" data-i18n="roleHost"></button></nav>
<main class="workspace" data-view="viewer"><section class="audience-panel"><div class="stage" data-testid="stage"><div class="stage-header"><span><i></i><span data-i18n="launchTitle"></span></span><span data-i18n="stageDemoBadge"></span></div><div class="stage-notice"><span data-i18n="hostNoticeLabel"></span><p data-testid="notice-current"></p></div>
<div class="product-scene"><div class="product-visual"><svg viewBox="0 0 300 260" role="img" data-i18n-aria="productSvgAria"><defs><linearGradient id="front" x2=".7" y2="1"><stop stop-color="#dce3ca"/><stop offset="1" stop-color="#a8bba0"/></linearGradient><linearGradient id="side" x2="1" y2="1"><stop stop-color="#6c956e"/><stop offset="1" stop-color="#315740"/></linearGradient></defs><ellipse cx="155" cy="228" rx="119" ry="17" fill="#0b2117"/><path d="m62 67 133-30 46 30-137 33Z" fill="#8aab8b"/><path d="m62 67 42 33v113l-42-37Z" fill="url(#side)"/><path d="m104 100 137-33v126l-137 20Z" fill="url(#front)"/><path d="m122 113 101-23v64l-101 19Z" fill="#163a29"/><path d="m137 129 69-16M137 142l44-10M137 156l56-13" stroke="#b9d19e" stroke-width="5" stroke-linecap="round"/><circle cx="214" cy="173" r="9" fill="#58805c"/><circle cx="213" cy="172" r="3" fill="#c9dcaf"/><path d="m121 188 60-11" stroke="#6a896b" stroke-width="3"/></svg></div><div class="product-copy"><span>STUDIO ONE</span><h2 id="scene-title"></h2><p id="scene-description"></p><div id="scene-chips"></div></div></div><div id="live-visuals" aria-hidden="true"></div><div class="stage-bottom"><span class="stage-showcase"><span data-i18n="builtInShowcase"></span> · <b id="scene-index">01 / 03</b></span><div class="scene-tabs"><button data-scene="0" class="active" data-i18n="sceneTab0" data-i18n-aria="sceneTab0Aria"></button><button data-scene="1" data-i18n="sceneTab1" data-i18n-aria="sceneTab1Aria"></button><button data-scene="2" data-i18n="sceneTab2" data-i18n-aria="sceneTab2Aria"></button></div></div></div>
<div class="audience-toolbar"><button data-testid="barrage-toggle" aria-pressed="true"></button><div><a data-testid="invite-link" target="_blank" rel="noopener" hidden data-i18n="inviteLink"></a><button data-testid="open-viewer" data-i18n="openSecondViewer"></button></div></div><p class="invitation-note" data-i18n="invitationNote"></p>
<div class="scene-note"><span data-i18n="step1"></span><i>→</i><span data-i18n="step2"></span><i>→</i><span data-i18n="step3"></span></div>
</section><aside class="side-panel"><section class="chat-panel"><header class="panel-header"><div><span class="eyebrow" data-i18n="liveChatEyebrow"></span><h2 data-i18n="liveChatTitle"></h2></div><span id="viewer-name" class="viewer-badge"></span></header><div class="chat" data-testid="chat" role="log" data-i18n-aria="liveChatTitle"></div><p class="permission" data-testid="permission"></p><form id="composer"><textarea data-testid="send-input" maxlength="240" rows="2" data-i18n-aria="barrageInputAria" data-i18n-placeholder="barragePlaceholder" disabled></textarea><div class="composer-actions"><button type="button" data-testid="like" data-i18n="likeButton"></button><span id="input-length">0 / 120</span><button class="primary" data-testid="send" disabled data-i18n="sendButton"></button></div></form><p id="send-status" role="status"></p><button class="retry" data-testid="retry-send" hidden data-i18n="retrySendButton"></button><div class="connection-actions"><button data-testid="disconnect" data-i18n="disconnectButton"></button><button data-testid="reconnect" data-i18n="reconnectButton"></button><button data-testid="leave" data-i18n="leaveButton"></button></div></section>
<section class="host-panel" id="host-panel" hidden><header class="panel-header"><div><span class="eyebrow" data-i18n="hostDeskEyebrow"></span><h2 data-i18n="hostDeskTitle"></h2></div><span class="host-badge" data-i18n="hostBadge"></span></header><form id="notice-form"><label for="notice-text" data-i18n="pinnedNoticeLabel"></label><textarea id="notice-text" data-testid="notice-text" maxlength="240" rows="2" data-i18n-placeholder="noticePlaceholder"></textarea><button class="primary" data-testid="notice-publish" data-i18n="publishNoticeButton"></button></form><label for="viewer-select" data-i18n="viewerSelectLabel"></label><select id="viewer-select" data-testid="viewer-select" data-i18n-aria="viewerSelectAria"></select><div class="manage-actions"><button data-testid="mute" data-i18n="muteButton"></button><button data-testid="unmute" data-i18n="unmuteButton"></button></div><p data-testid="control-status" role="status"></p><div class="host-retries"><button class="retry" data-testid="retry-operation" hidden data-i18n="retryOpButton"></button><button class="retry" data-testid="retry-notification" hidden data-i18n="retryNotifButton"></button></div><p class="host-hint" data-i18n="hostHint"></p><button class="close-room" data-testid="close" data-i18n="closeRoomButton"></button></section></aside></main>
<details class="integration"><summary><span class="summary-title" data-i18n="integrationSummary"></span><span class="summary-meta" aria-hidden="true">⌘</span></summary><p data-i18n="integrationIntro"></p><dl id="parameters"></dl><pre id="integration-code"></pre><p data-i18n="integrationFootnote"></p></details>
<details class="event-record"><summary><span class="summary-title" data-i18n="eventRecordSummary"></span><span class="summary-meta" data-i18n="eventRecordBadge"></span></summary><pre id="logs"></pre></details><footer>Powered by WuKongIM · EasySDK <span data-i18n="footerTagline"></span></footer></div>
<dialog id="settings"><form id="settings-form"><header><h2 data-i18n="demoSettings"></h2><button id="settings-close" type="button" data-i18n-aria="closeSettingsAria">×</button></header><label for="backend-url" data-i18n="backendUrlLabel"></label><input id="backend-url" data-testid="settings-backend" type="url" spellcheck="false"><p data-i18n="backendUrlHelp"></p><button class="primary" data-testid="backend-save" data-i18n="saveSettingsButton"></button></form></dialog>`;

document.querySelectorAll<HTMLAnchorElement>('[data-demo-home]').forEach(link => {
  link.href = demoHomeURL();
});
bindLanguageSwitcher(document);

const stage = new LiveStage($('#live-visuals'));

function hostStorageKey() {
  return session ? `wk-live-host-owner-cap-v1:${session.roomId}:${session.viewerKey}` : '';
}
// Viewer recovery never includes the isolated ownership capability.
function persist() {
  if (!session) return;
  const { ownerKey: _, ...viewerSession } = session;
  const saved: Saved = {
    backend,
    session: viewerSession,
    rows,
    seen,
    draft: test<HTMLTextAreaElement>('send-input').value,
    joinNonce,
    send: sendIntent,
    denied,
  };
  try {
    sessionStorage.setItem(storageKey, JSON.stringify(saved));
    if (host) sessionStorage.setItem(hostStorageKey(), JSON.stringify(host));
  } catch {
    /* Storage is optional for the live page, but refresh may require a new room. */
  }
}

function formatLogEntry(entry: LogEntry) {
  const params =
    entry.key === 'logSendAckOk' && entry.params?.messageId === ''
      ? { ...entry.params, messageId: t('logSendAckUuidFallback') }
      : entry.params;
  return `${new Date(entry.ts).toLocaleTimeString(getDemoLocale())}  ${t(entry.key, params)}`;
}
function renderLogs() {
  $('#logs').textContent = logs.map(formatLogEntry).join('\n');
}
function log(key: LiveMessageKey, params?: Record<string, string | number>) {
  logs.push({ ts: Date.now(), key, params });
  logs = logs.slice(-100);
  renderLogs();
}

function renderError() {
  $('#error').textContent =
    errorState.kind === 'none'
      ? ''
      : errorState.kind === 'key'
        ? t(errorState.key)
        : errorState.message;
}
function clearError() {
  errorState = { kind: 'none' };
  renderError();
}
function error(value: unknown) {
  if (value instanceof LocalizedError) {
    errorState = { kind: 'key', key: value.key };
  } else if (value instanceof Error && value.message) {
    errorState = { kind: 'raw', message: value.message };
  } else {
    errorState = { kind: 'key', key: 'errGeneric' };
  }
  renderError();
}

function forget() {
  try {
    if (session) sessionStorage.removeItem(hostStorageKey());
    sessionStorage.removeItem(storageKey);
  } catch {}
  session = undefined;
  host = undefined;
  rows = [];
  seen = [];
  sendIntent = undefined;
  denied = undefined;
  draft = '';
}

class ApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    readonly code: string,
  ) {
    super(message);
  }
}

async function request(path: string, body?: unknown, credential?: string) {
  let response: Response;
  try {
    response = await fetch(backend + '/livedemo/api/' + path, {
      method: body === undefined ? 'GET' : 'POST',
      headers: {
        'content-type': 'application/json',
        ...demoLangHeaders(),
        ...(credential ? { Authorization: 'Bearer ' + credential } : {}),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(30000),
    });
  } catch {
    throw new LocalizedError('errBackendUnreachable');
  }
  let value: any;
  try {
    value = await response.json();
  } catch {
    throw new LocalizedError('errBackendInvalidJson');
  }
  if (!response.ok) {
    if (typeof value.error === 'string' && value.error) {
      throw new ApiError(value.error, response.status, typeof value.code === 'string' ? value.code : '');
    }
    throw new ApiError(t('errBackendRequestFailed'), response.status, typeof value.code === 'string' ? value.code : '');
  }
  return value;
}

function markSeen(keys: string[]) {
  if (keys.some(key => seen.includes(key))) return false;
  seen.push(...keys);
  seen = seen.slice(-512);
  return true;
}
function self() {
  return session?.snapshot.viewers.find(viewer => viewer.uid === session?.viewer.uid);
}
function canSend() {
  const viewer = self();
  return (
    !!session &&
    online &&
    ready &&
    !!viewer &&
    !viewer.muted &&
    !viewer.pending &&
    !denied &&
    sendIntent?.status !== 'sending' &&
    sendIntent?.status !== 'unknown'
  );
}
function append(row: ChatRow) {
  if (rows.some(item => item.id === row.id && item.fromUid === row.fromUid && item.kind === row.kind)) return;
  rows.push(row);
  rows = rows.slice(-100);
  renderChat();
  if (online && ready) {
    stage.enqueue(
      row.kind === 'like'
        ? t('stageLikeFormat', { name: row.name })
        : t('stageBarrageFormat', { name: row.name, content: row.content }),
      row.kind,
    );
  }
  persist();
}
// A server denial clears only after a known restriction advances to confirmed permission.
function reconcilePermission(value: Snapshot) {
  const viewer = value.viewers.find(item => item.uid === session?.viewer.uid);
  if (!denied || !viewer) return;
  if (viewer.muted || viewer.pending) {
    denied.observedRestriction = true;
    denied.version = Math.max(denied.version, value.version);
  } else if (denied.observedRestriction && value.version > denied.version) {
    denied = undefined;
  }
}
function applySnapshot(value: Snapshot) {
  if (!session || value.version <= session.snapshot.version) return;
  if (!value.viewers.some(viewer => viewer.uid === session?.viewer.uid)) {
    retire();
    forget();
    connectionKey = 'connLeftBySnapshot';
    log('logRemovedBySnapshot');
    render();
    return;
  }
  session.snapshot = value;
  reconcilePermission(value);
  log('logSnapshotSynced', { version: value.version });
  persist();
  render();
}
function receive(message: RecvMessage, activeGeneration: number) {
  if (
    activeGeneration !== generation ||
    !session ||
    message.channelId !== session.roomId ||
    message.channelType !== 2 ||
    typeof message.fromUid !== 'string'
  ) {
    return;
  }
  const payload = decodePayload(message.payload);
  const event = payload?.live_demo;
  if (!payload || payload.type !== 1 || typeof payload.content !== 'string' || !event || event.roomId !== session.roomId || !uuid(event.eventId)) {
    return;
  }
  const keys = [`event:${session.roomId}:${message.fromUid}:${event.kind}:${event.eventId}`];
  if (typeof message.messageId === 'string' && /^\d+$/.test(message.messageId)) keys.push('message:' + message.messageId);
  if (event.kind === 'room_state') {
    if (
      message.fromUid !== session.hostUid ||
      !snapshot(event.snapshot, session.roomId, session.hostUid) ||
      event.roomVersion !== event.snapshot.version ||
      event.snapshot.version <= session.snapshot.version ||
      !markSeen(keys)
    ) {
      return;
    }
    if (recovering || !ready) {
      buffered.push(event.snapshot);
      buffered = buffered.sort((a, b) => b.version - a.version).slice(0, 32);
    } else {
      applySnapshot(event.snapshot);
    }
    log('logSdkHostState', { version: event.snapshot.version });
    return;
  }
  if (
    !ready ||
    !online ||
    !['barrage', 'like'].includes(event.kind) ||
    message.fromUid === session.viewer.uid ||
    !payload.content.trim() ||
    [...payload.content].length > 120
  ) {
    return;
  }
  const viewer = session.snapshot.viewers.find(person => person.uid === message.fromUid);
  if (!viewer || !markSeen(keys)) return;
  const now = Date.now();
  append({
    id: event.eventId,
    fromUid: message.fromUid,
    name: viewer.name,
    content: event.kind === 'like' ? t('likeActionText', { name: viewer.name }) : payload.content,
    kind: event.kind,
    source: 'incoming',
    time: new Date(now).toLocaleTimeString(getDemoLocale()),
    ts: now,
  });
  log('logSdkEvent', { kind: event.kind, uid: message.fromUid, eventId: event.eventId });
}
// Merge buffered, authenticated state versions before opening the composer.
async function recover(activeGeneration = generation) {
  if (!session) return;
  const epoch = ++recoveryEpoch;
  ready = false;
  recovering = true;
  connectionKey = 'connSyncing';
  render();
  try {
    const value = await request('state?roomId=' + encodeURIComponent(session.roomId), undefined, host?.key || session.viewerKey);
    if (activeGeneration !== generation || epoch !== recoveryEpoch || !online || !session) return;
    if (!snapshot(value.snapshot, session.roomId, session.hostUid, session.viewer.uid)) throw new LocalizedError('errSnapshotInvalid');
    applySnapshot(value.snapshot);
    for (const item of buffered.sort((a, b) => a.version - b.version)) applySnapshot(item);
    if (!session || !online || activeGeneration !== generation || epoch !== recoveryEpoch) return;
    buffered = [];
    if (host && notification(value.notification) && (!host.notification || value.notification.roomVersion >= host.notification.roomVersion)) {
      host.notification = value.notification;
    }
    ready = true;
    connectionKey = 'connLive';
    log('logRecoverDone', { version: session.snapshot.version });
  } catch (cause) {
    if (activeGeneration === generation && epoch === recoveryEpoch) {
      ready = false;
      if (cause instanceof ApiError && [403, 404, 410].includes(cause.status)) {
        retire();
        forget();
        connectionKey = 'connExpiredNewRoom';
        render();
      } else {
        connectionKey = 'connRecoverFailed';
      }
      error(cause);
    }
  } finally {
    if (activeGeneration === generation && epoch === recoveryEpoch) {
      recovering = false;
      persist();
      render();
    }
  }
}
function retire() {
  if (sendIntent?.status === 'sending') {
    sendIntent.status = 'unknown';
    sendStatusState = { kind: 'key', key: 'sendUnknownRetired' };
  }
  generation++;
  recoveryEpoch++;
  client?.destroy();
  client = undefined;
  online = false;
  ready = false;
  recovering = false;
  buffered = [];
  stage.clear();
}
async function connect() {
  if (!session || busy) return;
  retire();
  busy = true;
  connectionKey = 'connConnecting';
  render();
  const activeGeneration = generation;
  const active = WKIM.init(
    session.wsUrl,
    { uid: session.viewer.uid, token: session.viewer.token, deviceFlag: 1, deviceId: session.viewer.uid },
    { singleton: false },
  );
  client = active;
  active.on(WKIMEvent.Message, message => receive(message, activeGeneration));
  active.on(WKIMEvent.Connect, () => {
    if (activeGeneration !== generation) return;
    online = true;
    ready = false;
    buffered = [];
    void recover(activeGeneration);
  });
  active.on(WKIMEvent.Disconnect, () => {
    if (activeGeneration !== generation) return;
    online = false;
    ready = false;
    recovering = false;
    recoveryEpoch++;
    stage.clear();
    connectionKey = 'connDisconnected';
    log('logSdkDisconnect');
    render();
  });
  active.on(WKIMEvent.Reconnecting, () => {
    if (activeGeneration !== generation) return;
    ready = false;
    connectionKey = 'connReconnecting';
    render();
  });
  active.on(WKIMEvent.Error, () => {
    if (activeGeneration !== generation) return;
    if (!online) connectionKey = 'connConnectFailed';
    log('logSdkError');
    render();
  });
  try {
    await active.connect();
  } catch {
    if (activeGeneration === generation) {
      connectionKey = 'connConnectFailed';
      error(new LocalizedError('errConnectFailed'));
    }
  } finally {
    if (activeGeneration === generation) {
      busy = false;
      render();
    }
  }
}
async function prepare(mode: 'rooms' | 'join' | 'resume', input: object) {
  if (busy) return;
  busy = true;
  render();
  try {
    const value = await request(mode, input);
    if (!bootstrap(value)) throw new LocalizedError('errBootstrapInvalid');
    const previousHost = host;
    const previousSession = session;
    const { ownerKey, ...viewerBootstrap } = value;
    session = viewerBootstrap;
    if (
      mode === 'resume' &&
      previousSession?.roomId === session.roomId &&
      previousSession.viewer.uid === session.viewer.uid &&
      previousSession.snapshot.version > session.snapshot.version
    ) {
      session.snapshot = previousSession.snapshot;
    }
    if (mode === 'rooms' && ownerKey) host = { key: ownerKey };
    else if (mode === 'join') host = undefined;
    else host = previousHost;
    if (!host && mode === 'resume') {
      try {
        const stored = sessionStorage.getItem(hostStorageKey());
        if (stored) {
          const saved = JSON.parse(stored);
          if (typeof saved.key === 'string' && saved.key.length <= 1024) host = saved;
        }
      } catch {}
    }
    if (mode !== 'resume') {
      rows = [];
      seen = [];
      sendIntent = undefined;
      denied = undefined;
      draft = '';
    } else {
      reconcilePermission(session.snapshot);
    }
    persist();
    log(mode === 'rooms' ? 'logRoomCreated' : mode === 'join' ? 'logViewerJoined' : 'logTabResumed', { name: session.viewer.name });
    busy = false;
    render();
    await connect();
  } catch (cause) {
    busy = false;
    if (mode === 'resume' && cause instanceof ApiError && [403, 404, 410].includes(cause.status)) {
      retire();
      forget();
      connectionKey = 'connExpired';
    }
    error(cause);
    render();
  }
}
async function transmit(intent: SendIntent) {
  if (!session || !client || !online || !ready || self()?.muted || self()?.pending || denied) return;
  intent.status = 'sending';
  sendIntent = intent;
  persist();
  sendStatusState = { kind: 'key', key: 'sendSubmitting' };
  render();
  const activeGeneration = generation;
  const viewer = session.viewer;
  try {
    const ack = await client.send(session.roomId, 2, intent.payload, {
      clientMsgNo: intent.eventId,
      header: { noPersist: true, syncOnce: false },
    });
    if (activeGeneration !== generation || session?.viewer.uid !== viewer.uid) return;
    if (!Number.isInteger(ack.reasonCode)) throw Error('Unrecognized send result');
    if (ack.reasonCode !== 1) {
      intent.status = 'rejected';
      intent.reason = t('sendRejected', { code: ack.reasonCode });
      sendStatusState = { kind: 'key', key: 'sendRejected', params: { code: ack.reasonCode } };
      if ([3, 4, 5, 11, 13, 19, 24, 25].includes(ack.reasonCode)) {
        denied = { version: session.snapshot.version, observedRestriction: !!self()?.muted || !!self()?.pending };
        persist();
        await recover();
      }
      log('logSendAckRejected', { code: ack.reasonCode });
      return;
    }
    sendIntent = undefined;
    sendStatusState = { kind: 'key', key: 'sendSubmitted' };
    markSeen([`event:${session.roomId}:${viewer.uid}:${intent.payload.live_demo.kind}:${intent.eventId}`]);
    const now = Date.now();
    append({
      id: intent.eventId,
      fromUid: viewer.uid,
      name: viewer.name,
      content: intent.payload.content,
      kind: intent.payload.live_demo.kind,
      source: 'local',
      time: new Date(now).toLocaleTimeString(getDemoLocale()),
      ts: now,
    });
    if (intent.payload.live_demo.kind === 'barrage' && test<HTMLTextAreaElement>('send-input').value.trim() === intent.payload.content) {
      test<HTMLTextAreaElement>('send-input').value = '';
      draft = '';
    }
    log('logSendAckOk', {
      eventId: intent.eventId,
      messageId: typeof ack.messageId === 'string' ? ack.messageId : '',
    });
  } catch (cause) {
    if (session?.viewer.uid !== viewer.uid) return;
    const code = cause && typeof cause === 'object' && 'code' in cause ? cause.code : undefined;
    if (typeof code === 'number' && Number.isInteger(code) && code > 1 && code <= 255) {
      intent.status = 'rejected';
      intent.reason = t('sendRejected', { code });
      sendStatusState = { kind: 'key', key: 'sendRejected', params: { code } };
      log('logRpcRejected', { code });
      if ([3, 4, 5, 11, 13, 19, 24, 25].includes(code)) {
        denied = { version: session.snapshot.version, observedRestriction: !!self()?.muted || !!self()?.pending };
        persist();
        await recover();
      }
    } else {
      intent.status = 'unknown';
      sendStatusState = { kind: 'key', key: 'sendUnknown' };
      log('logSendUnknown', { eventId: intent.eventId });
    }
  } finally {
    persist();
    render();
  }
}
async function send(kind: 'barrage' | 'like') {
  if (!session || !canSend()) return;
  const content =
    kind === 'like'
      ? t('likeActionText', { name: session.viewer.name })
      : test<HTMLTextAreaElement>('send-input').value.trim();
  if (!content || [...content].length > 120) {
    error(new LocalizedError('errBarrageLength'));
    return;
  }
  if (Date.now() - lastSendAt < 500) {
    sendStatusState = { kind: 'key', key: 'sendRateLimited' };
    render();
    return;
  }
  lastSendAt = Date.now();
  const eventId = crypto.randomUUID();
  const intent: SendIntent = {
    eventId,
    status: 'sending',
    payload: { type: 1, content, live_demo: { kind, roomId: session.roomId, eventId } },
  };
  await transmit(intent);
}
async function manage(intent?: ControlIntent, phase?: 'operation' | 'notification') {
  if (!session || !host || controlling || !ready) return;
  controlling = true;
  clearError();
  render();
  const currentSession = session;
  const currentHost = host;
  if (intent) {
    host.intent = intent;
    host.operationStatus = 'unknown';
    persist();
  }
  try {
    const original = host.intent;
    const value =
      phase === 'notification'
        ? await request('retry', { roomId: session.roomId, requestId: host.notification?.requestId, phase }, host.key)
        : phase === 'operation' && host.operationStatus === 'pending'
          ? await request('retry', { roomId: session.roomId, requestId: original?.requestId, phase }, host.key)
          : await request('control', original, host.key);
    if (session !== currentSession || host !== currentHost) return;
    if (!controlResult(value, session)) throw new LocalizedError('errControlUnconfirmed');
    if (phase !== 'notification' && value.operation.requestId !== original?.requestId) throw new LocalizedError('errControlMismatch');
    applySnapshot(value.snapshot);
    if (!host.notification || value.notification.roomVersion >= host.notification.roomVersion) host.notification = value.notification;
    if (phase !== 'notification') {
      if (value.operation.status === 'pending') host.operationStatus = 'pending';
      else {
        host.intent = undefined;
        host.operationStatus = undefined;
      }
    }
    notificationStatusKey = host.notification.status === 'pending' ? 'controlNotifPending' : 'controlNotifConfirmed';
    log(notificationStatusKey);
  } catch (cause) {
    if (session !== currentSession || host !== currentHost) return;
    error(cause);
    if (cause instanceof ApiError && cause.status >= 400 && cause.status < 500 && phase !== 'notification') {
      host.intent = undefined;
      host.operationStatus = undefined;
      notificationStatusKey = 'controlNotifRejected';
      if (online) await recover();
    } else {
      notificationStatusKey = phase === 'notification' ? 'controlNotifRetryPrompt' : 'controlOpUnknown';
    }
  } finally {
    controlling = false;
    persist();
    render();
  }
}
function invitation() {
  if (!session) return '';
  const url = new URL(location.href);
  url.search = '';
  url.hash = '';
  url.searchParams.set('roomId', session.roomId);
  url.searchParams.set('invite', session.invite);
  url.searchParams.set('joinNonce', inviteNonce);
  url.searchParams.set('backend', backend);
  url.searchParams.set('home', demoHomeURL());
  url.searchParams.set('lang', getDemoLocale());
  return url.href;
}
function renderChat() {
  const list = test('chat');
  list.replaceChildren();
  if (!rows.length) {
    const empty = document.createElement('div');
    empty.className = 'chat-empty';
    empty.textContent = t('chatEmpty');
    list.append(empty);
  }
  const activeLocale = getDemoLocale();
  for (const row of rows) {
    const item = document.createElement('article');
    item.className = `chat-row ${row.source}`;
    item.dataset.testid = 'chat-row';
    item.dataset.eventId = row.id;
    item.dataset.fromUid = row.fromUid;
    item.dataset.origin = row.source;
    const heading = document.createElement('div');
    const name = document.createElement('strong');
    const time = document.createElement('small');
    const content = document.createElement('p');
    name.textContent = row.name;
    time.textContent =
      row.source === 'local'
        ? t('localSubmittedTag')
        : typeof row.ts === 'number'
          ? new Date(row.ts).toLocaleTimeString(activeLocale)
          : row.time;
    content.textContent = row.kind === 'like' ? t('likeActionText', { name: row.name }) : row.content;
    heading.append(name, time);
    item.append(heading, content);
    list.append(item);
  }
  list.scrollTop = list.scrollHeight;
}
function render() {
  const member = self();
  test('connection').textContent = t(connectionKey);
  test('connection').dataset.online = String(online && ready);
  test('identity').textContent = session ? `${session.viewer.name} · ${session.viewer.uid}` : t('waitingViewer');
  $('#viewer-name').textContent = session?.viewer.name || t('viewerDefaultBadge');
  $('#start-card').hidden = !!session;
  $('#start-description').textContent = invited.roomId && invited.invite ? t('startCardDescInvited') : t('startCardDesc');
  test<HTMLButtonElement>('start').disabled = busy;
  test('notice-current').textContent = session?.snapshot.notice || (session ? t('noNotice') : t('noticeAfterJoin'));
  test('permission').textContent = !session
    ? t('permNotJoined')
    : !online
      ? t('permOffline')
      : !ready
        ? t('permSyncing')
        : member?.pending
          ? t('permPending')
          : member?.muted
            ? t('permMuted')
            : denied
              ? t('permDenied')
              : t('permReady');
  test<HTMLTextAreaElement>('send-input').disabled = !canSend();
  test<HTMLButtonElement>('send').disabled = !canSend();
  test<HTMLButtonElement>('like').disabled = !canSend();
  $('#input-length').textContent = `${[...test<HTMLTextAreaElement>('send-input').value].length} / 120`;
  $('#send-status').textContent = sendStatusState.kind === 'none' ? '' : t(sendStatusState.key, sendStatusState.params);
  test('retry-send').hidden = sendIntent?.status !== 'unknown';
  test<HTMLButtonElement>('retry-send').disabled = !ready || !online || !!member?.muted || !!member?.pending || !!denied;
  test<HTMLButtonElement>('disconnect').disabled = !session || !online;
  test<HTMLButtonElement>('reconnect').disabled = !session || busy || recovering;
  test<HTMLButtonElement>('leave').disabled = !session || busy;
  test('barrage-toggle').textContent = visuals ? t('barrageOn') : t('barrageOff');
  test('barrage-toggle').setAttribute('aria-pressed', String(visuals));
  test<HTMLButtonElement>('open-viewer').disabled = !session || !ready;
  const invite = test<HTMLAnchorElement>('invite-link');
  invite.href = invitation();
  invite.hidden = !session;
  $('#host-panel').hidden = !host;
  test('role-host').hidden = !host;
  if (!host) $('.workspace').dataset.view = 'viewer';
  const select = test<HTMLSelectElement>('viewer-select');
  const selected = select.value;
  select.replaceChildren();
  for (const viewer of session?.snapshot.viewers || []) {
    const option = document.createElement('option');
    option.value = viewer.uid;
    const selfTag = viewer.uid === session?.viewer.uid ? t('viewerSelfTag') : '';
    const statusText = viewer.pending ? t('viewerStatusPending') : viewer.muted ? t('viewerStatusMuted') : t('viewerStatusActive');
    option.textContent = `${viewer.name}${selfTag} · ${statusText}`;
    select.append(option);
  }
  if ([...select.options].some(option => option.value === selected)) {
    select.value = selected;
  } else if (session) {
    select.value = session.snapshot.viewers.find(viewer => viewer.uid !== session?.viewer.uid)?.uid || session.viewer.uid;
  }
  const blocked = !session || !host || !ready || busy || controlling || !!session.snapshot.pending || !!host.operationStatus;
  for (const id of ['notice-publish', 'mute', 'unmute']) test<HTMLButtonElement>(id).disabled = blocked;
  test<HTMLButtonElement>('close').disabled = !session || !host || busy || controlling;
  test('control-status').textContent = controlling
    ? t('controlInProgress')
    : host?.operationStatus || session?.snapshot.pending
      ? t('controlPending')
      : host?.notification?.status === 'pending'
        ? t('controlNotifPending')
        : notificationStatusKey
          ? t(notificationStatusKey)
          : host
            ? t('controlReadyHost')
            : session
              ? t('controlViewerOnly')
              : t('controlDefault');
  test('retry-operation').hidden = !host?.intent && !session?.snapshot.pending;
  test<HTMLButtonElement>('retry-operation').disabled = !host || !ready || controlling;
  test('retry-notification').hidden = host?.notification?.status !== 'pending';
  test<HTMLButtonElement>('retry-notification').disabled = !host || !ready || controlling;
  const parameters = $('#parameters');
  parameters.replaceChildren();
  if (session) {
    for (const [label, value] of [
      [t('paramWs'), session.wsUrl],
      [t('paramRoom'), session.roomId],
      [t('paramViewerUid'), session.viewer.uid],
      [t('paramHostUid'), session.hostUid],
      [t('paramVersion'), String(session.snapshot.version)],
    ]) {
      const dt = document.createElement('dt');
      const dd = document.createElement('dd');
      dt.textContent = label;
      dd.textContent = value;
      parameters.append(dt, dd);
    }
  }
  $('#integration-code').textContent = `const im = WKIM.init(wsUrl, { uid, token, deviceFlag: 1 }, { singleton: false });\nim.on(WKIMEvent.Message, receive); // ${t('codeComment')}\nawait im.connect();\nconst eventId = crypto.randomUUID();\nawait im.send(roomId, 2, {\n  type: 1, content: ${JSON.stringify(t('codeSampleText'))},\n  live_demo: { kind: 'barrage', roomId, eventId }\n}, { clientMsgNo: eventId, header: { noPersist: true, syncOnce: false } });`;
  renderChat();
}

function applyStaticTexts() {
  document.title = t('pageTitle');
  const descMeta = document.querySelector<HTMLMetaElement>('meta[name="description"]');
  if (descMeta) descMeta.content = t('pageDescription');
  document.querySelectorAll<HTMLElement>('[data-i18n]').forEach(el => {
    const key = el.dataset.i18n as LiveMessageKey;
    el.textContent = t(key);
  });
  document.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('[data-i18n-placeholder]').forEach(el => {
    const key = el.dataset.i18nPlaceholder as LiveMessageKey;
    el.placeholder = t(key);
  });
  document.querySelectorAll<HTMLElement>('[data-i18n-aria]').forEach(el => {
    const key = el.dataset.i18nAria as LiveMessageKey;
    el.setAttribute('aria-label', t(key));
  });
}

function showScene(index: number) {
  scene = index;
  const scenes = getScenes();
  const current = scenes[index] || scenes[0];
  $('#scene-title').textContent = current.title;
  $('#scene-description').textContent = current.description;
  $('#scene-index').textContent = `0${index + 1} / 03`;
  $('#scene-chips').replaceChildren(
    ...current.chips.map(value => {
      const chip = document.createElement('span');
      chip.textContent = value;
      return chip;
    }),
  );
  document.querySelectorAll<HTMLButtonElement>('[data-scene]').forEach(button => {
    button.classList.toggle('active', Number(button.dataset.scene) === index);
  });
}

function applyLocale() {
  bindLanguageSwitcher(document);
  applyStaticTexts();
  showScene(scene);
  renderError();
  renderLogs();
  render();
}

onDemoLocaleChange(() => {
  applyLocale();
});

async function action(run: () => Promise<void>) {
  clearError();
  try {
    await run();
  } catch (cause) {
    error(cause);
  } finally {
    render();
  }
}
const invited = { roomId: query.get('roomId') || '', invite: query.get('invite') || '' };
test('start').onclick = () => void action(() => (invited.roomId && invited.invite ? prepare('join', invited) : prepare('rooms', {})));
$('#composer').onsubmit = event => {
  event.preventDefault();
  void action(() => send('barrage'));
};
test('like').onclick = () => void action(() => send('like'));
test('retry-send').onclick = () =>
  void action(async () => {
    if (sendIntent?.status === 'unknown') await transmit(sendIntent);
  });
test<HTMLTextAreaElement>('send-input').oninput = () => {
  const input = test<HTMLTextAreaElement>('send-input');
  input.value = [...input.value].slice(0, 120).join('');
  draft = input.value;
  persist();
  $('#input-length').textContent = `${[...draft].length} / 120`;
};
test<HTMLTextAreaElement>('notice-text').oninput = () => {
  const input = test<HTMLTextAreaElement>('notice-text');
  input.value = [...input.value].slice(0, 120).join('');
};
test('disconnect').onclick = () => {
  client?.disconnect();
  online = false;
  ready = false;
  recoveryEpoch++;
  stage.clear();
  connectionKey = 'connManualDisconnect';
  render();
};
test('reconnect').onclick = () =>
  void action(async () => {
    if (session) await prepare('resume', { roomId: session.roomId, viewerKey: session.viewerKey });
  });
test('open-viewer').onclick = () => {
  const url = invitation();
  if (url) window.open(url, '_blank', 'noopener');
};
test('barrage-toggle').onclick = () => {
  visuals = !visuals;
  stage.toggle(visuals);
  test('barrage-toggle').textContent = visuals ? t('barrageOn') : t('barrageOff');
  test('barrage-toggle').setAttribute('aria-pressed', String(visuals));
};
$('#notice-form').onsubmit = event => {
  event.preventDefault();
  const text = test<HTMLTextAreaElement>('notice-text').value.trim();
  if (!text || [...text].length > 120) {
    error(new LocalizedError('errNoticeLength'));
    return;
  }
  if (session) void action(() => manage({ roomId: session!.roomId, requestId: crypto.randomUUID(), kind: 'notice', text }));
};
for (const [id, muted] of [
  ['mute', true],
  ['unmute', false],
] as const) {
  test(id).onclick = () => {
    if (session) {
      void action(() =>
        manage({
          roomId: session!.roomId,
          requestId: crypto.randomUUID(),
          kind: 'mute',
          targetUid: test<HTMLSelectElement>('viewer-select').value,
          muted,
        }),
      );
    }
  };
}
test('retry-operation').onclick = () =>
  void action(async () => {
    if (session && host && !host.intent && session.snapshot.pending) {
      const pending = session.snapshot.pending;
      host.intent = {
        roomId: session.roomId,
        requestId: pending.requestId,
        kind: 'mute',
        targetUid: pending.targetUid,
        muted: pending.desiredMuted,
      };
      host.operationStatus = 'pending';
    }
    await manage(undefined, 'operation');
  });
test('retry-notification').onclick = () => void action(() => manage(undefined, 'notification'));
async function leave(close = false) {
  if (!session) return;
  const current = session;
  busy = true;
  render();
  try {
    await request(close ? 'close' : 'leave', { roomId: current.roomId }, close ? host?.key : current.viewerKey);
    retire();
    forget();
    connectionKey = close ? 'connClosed' : 'connLeft';
    log(connectionKey);
  } finally {
    busy = false;
    render();
  }
}
test('leave').onclick = () => void action(() => leave());
test('close').onclick = () => void action(() => leave(true));
for (const [id, view] of [
  ['role-viewer', 'viewer'],
  ['role-host', 'host'],
] as const) {
  test(id).onclick = () => {
    $('.workspace').dataset.view = view;
    test('role-viewer').classList.toggle('active', view === 'viewer');
    test('role-host').classList.toggle('active', view === 'host');
  };
}
$('#settings-open').onclick = () => {
  test<HTMLInputElement>('settings-backend').value = backend;
  test<HTMLInputElement>('settings-backend').disabled = !!session;
  $<HTMLDialogElement>('#settings').showModal();
};
$('#settings-close').onclick = () => $<HTMLDialogElement>('#settings').close();
$('#settings-form').onsubmit = event => {
  event.preventDefault();
  try {
    if (!session) backend = backendURL(test<HTMLInputElement>('settings-backend').value);
    $<HTMLDialogElement>('#settings').close();
  } catch (cause) {
    error(cause);
  }
};
document.querySelectorAll<HTMLButtonElement>('[data-scene]').forEach(button => {
  button.onclick = () => showScene(Number(button.dataset.scene));
});
const sceneTimer = setInterval(() => {
  if (!document.hidden) showScene((scene + 1) % 3);
}, 14000);
const heartbeat = setInterval(() => {
  if (!session || document.hidden) return;
  const renewingSession = session;
  const activeGeneration = generation;
  void request('heartbeat', { roomId: renewingSession.roomId }, renewingSession.viewerKey).catch(cause => {
    if (session !== renewingSession || generation !== activeGeneration) return;
    if (cause instanceof ApiError && [403, 404, 410].includes(cause.status)) {
      retire();
      forget();
      connectionKey = 'connExpiredNewRoom';
      error(cause);
      render();
    } else {
      log('logHeartbeatFailed');
    }
  });
}, 45000);
window.addEventListener('pagehide', () => {
  persist();
  retire();
  stage.destroy();
  clearInterval(sceneTimer);
  clearInterval(heartbeat);
});
// BFCache restores a shell whose connections and timers were intentionally retired.
window.addEventListener('pageshow', event => {
  if (event.persisted) location.reload();
});
try {
  const savedText = sessionStorage.getItem(storageKey);
  if (savedText) {
    const saved: Saved = JSON.parse(savedText);
    if (bootstrap(saved.session) && (!invited.roomId || invited.roomId === saved.session.roomId) && saved.joinNonce === joinNonce) {
      backend = backendURL(saved.backend);
      session = saved.session;
      rows = Array.isArray(saved.rows)
        ? saved.rows
            .filter(
              row =>
                row &&
                uuid(row.id) &&
                typeof row.fromUid === 'string' &&
                typeof row.name === 'string' &&
                typeof row.content === 'string' &&
                ['barrage', 'like'].includes(row.kind) &&
                ['local', 'incoming'].includes(row.source),
            )
            .slice(-100)
        : [];
      seen = Array.isArray(saved.seen) ? saved.seen.filter(item => typeof item === 'string').slice(-512) : [];
      draft = typeof saved.draft === 'string' ? saved.draft.slice(0, 240) : '';
      const savedSend = saved.send;
      if (
        savedSend &&
        uuid(savedSend.eventId) &&
        savedSend.payload?.live_demo?.eventId === savedSend.eventId &&
        savedSend.payload.live_demo.roomId === session.roomId &&
        ['barrage', 'like'].includes(savedSend.payload.live_demo.kind) &&
        typeof savedSend.payload.content === 'string' &&
        [...savedSend.payload.content].length <= 120 &&
        ['sending', 'unknown', 'rejected'].includes(savedSend.status)
      ) {
        sendIntent = savedSend;
      }
      if (sendIntent?.status === 'sending') sendIntent.status = 'unknown';
      if (saved.denied && Number.isSafeInteger(saved.denied.version) && typeof saved.denied.observedRestriction === 'boolean') {
        denied = saved.denied;
      }
    }
  }
} catch {
  /* Invalid tab state starts a new Demo instead of acquiring a role. */
}
if (!session && query.get('backend')) {
  try {
    backend = backendURL(query.get('backend')!);
  } catch {}
}
test<HTMLTextAreaElement>('send-input').value = draft;
if (sendIntent?.status === 'unknown') sendStatusState = { kind: 'key', key: 'sendUnknownRestored' };
applyLocale();
if (session) void action(() => prepare('resume', { roomId: session!.roomId, viewerKey: session!.viewerKey }));
else if (invited.roomId && invited.invite) void action(() => prepare('join', invited));
