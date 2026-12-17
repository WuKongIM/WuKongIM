import mqtt, { type MqttClient } from 'mqtt';
import { WKIM, WKIMEvent } from 'easyjssdk';
import { demoHomeURL } from '../../shared/home';
import {
  LANGUAGE_SWITCHER_ARIA,
  bindLanguageSwitcher,
  demoLangHeaders,
  getDemoLocale,
  initDemoLocale,
  onDemoLocaleChange,
  renderLanguageSwitcherHTML,
} from '../../shared/i18n';
import '../../shared/home.css';
import { CATALOG, t, type MessageKey } from './i18n';
import './style.css';

initDemoLocale();

type Identity = { uid: string; token: string; clientId: string };
type Session = { id: string; device: Identity; staff: Identity; colleague: Identity; groupId: string; mqttWsUrl: string; wsUrl: string };
type Role = 'device' | 'staff';
type Business = { kind: 'alert' | 'command' | 'receipt' | 'recovery' | 'note'; alertId?: string; commandId?: string; action?: string; temperature?: number; status?: string };
type Payload = { type: 1; content: string; mqtt_demo: Business };
type Row = { id: string; kind: string; text: string; from: string; commandId?: string; time: string; ts?: number };
type Command = { alertId: string; commandId: string; payload: Payload; key: string };
type DeviceAlert = { id: string; status: 'alarm' | 'cooling' | 'recovered'; alertSent?: boolean; recoverySent?: boolean; recoveryKey?: string };
type CommandAckState = 'unsent' | 'pending' | 'acked' | 'unconfirmed';
type ExecutionState = 'waiting' | 'executed';
type RecoveryState = 'waiting' | 'recovered';
type LogEntry = {
  time: string;
  ts?: number;
  text: string;
  key?: MessageKey;
  role?: Role;
  kind?: string;
  id?: string;
  present?: boolean;
};
// Keep one immutable, correlated receipt until its original MQTT publish is
// confirmed. Retrying this record must never repeat the device effect.
type PendingReceipt = { target: string; payload: Payload; key: string };
type State = {
  session?: Session; temperature: number; executions: number; deviceAlert?: DeviceAlert;
  staffAlert?: { id: string; state: 'waiting' | 'cooling' | 'recovered' };
  command?: Command; commandAck: CommandAckState; execution: ExecutionState; recovery: RecoveryState;
  staffRows: Row[]; colleagueRows: Row[]; deviceSeen: string[]; staffSeen: string[]; colleagueSeen: string[];
  executed: string[]; pendingReceipt?: PendingReceipt; logs: LogEntry[];
};
type ErrorSpec = {
  key: MessageKey;
  roleKey?: 'roleDevice' | 'roleWorkspace';
  opKey?: 'opMqttPublish' | 'opMqttSubscribe';
};

class DemoError extends Error {
  readonly spec: ErrorSpec;
  constructor(spec: ErrorSpec) {
    super(formatErrorSpec(spec));
    this.spec = spec;
  }
}

function formatErrorSpec(spec: ErrorSpec): string {
  const params: Record<string, string> = {};
  if (spec.roleKey) params.role = t(spec.roleKey);
  if (spec.opKey) params.label = t(spec.opKey);
  return t(spec.key, params);
}

const storageKey = 'wk-mqtt-demo-v1';
const $ = <T extends HTMLElement = HTMLElement>(selector: string) => document.querySelector<T>(selector)!;
const fresh = (): State => ({
  temperature: -20, executions: 0,
  commandAck: 'unsent', execution: 'waiting', recovery: 'waiting',
  staffRows: [], colleagueRows: [], deviceSeen: [], staffSeen: [], colleagueSeen: [],
  executed: [], logs: [],
});
let state = fresh();
let backend = document.querySelector('meta[name="wk-mqtt-backend"]') ? location.origin : 'http://127.0.0.1:5179';
let starting = false, commandBusy = false, triggerBusy = false, receiptBusy = false, coolingTimer: ReturnType<typeof setInterval> | undefined;
let activeError: ErrorSpec | string | null = null;
const runtime: Record<Role, { client?: MqttClient; online: boolean; connecting: boolean; generation: number; present: boolean }> = {
  device: { online: false, connecting: false, generation: 0, present: false },
  staff: { online: false, connecting: false, generation: 0, present: false },
};
let colleague: ReturnType<typeof WKIM.init> | undefined, colleagueOnline = false, colleagueConnecting = false, colleagueGeneration = 0;
const pendingDevice: { command: Business; sender: string }[] = [];
const icon = `<svg viewBox="0 0 24 24" aria-hidden="true"><rect x="6" y="2" width="12" height="20" rx="2"/><path d="M6 10h12M9 6v2M9 13v4"/></svg>`;

$('#app').innerHTML = `
<div class="store-app"><header class="topbar"><a class="brand" href="${demoHomeURL()}"><span>W</span>WuKongIM <small>MQTT DEMO</small></a><div class="top-actions"><a class="demo-home-link" data-demo-home><span aria-hidden="true">←</span><b class="plain-text" data-i18n="backHome"></b></a>${renderLanguageSwitcherHTML()}<button id="settings-toggle"><span data-i18n="settingsBtn"></span><span class="settings-gear" aria-hidden="true">⚙</span></button></div></header>
<main><section class="intro"><div><span class="eyebrow" data-i18n="eyebrow"></span><h1><span data-i18n="heroTitlePrefix"></span><span class="hero-accent" data-i18n="heroTitleAccent"></span></h1><p data-i18n="heroSubtitle"></p></div><span class="store-badge"><i></i><span data-i18n="storeBadge"></span></span></section>
<div id="error" role="alert"></div><section id="start-card"><div><strong data-i18n="startCardTitle"></strong><p data-i18n="startCardDesc"></p></div><button id="start" class="primary"></button></section>
<nav class="mobile-tabs" data-i18n-aria-label="mobileTabsAria"><button data-view="device" class="active" data-i18n="deviceTab"></button><button data-view="staff" data-i18n="staffTab"></button></nav>
<div class="workspace" data-current-view="device">
<section class="panel device-panel" id="device-panel"><div class="panel-heading"><div><span class="section-label" data-i18n="deviceSectionLabel"></span><h2>${icon}<span data-i18n="deviceTitle"></span></h2></div><div class="device-controls"><span id="device-status" class="connection"></span><button id="device-reconnect" hidden data-i18n="deviceReconnectBtn"></button></div></div>
<div class="freezer"><div class="freezer-top"><span data-i18n="freezerBrand"></span><i id="freezer-light"></i></div><div class="freezer-glass"><div class="bottles"><b></b><b></b><b></b><b></b></div><div class="shelf"></div><div class="bottles lower"><b></b><b></b><b></b><b></b></div><span class="glass-mark">01</span></div><div class="freezer-controls"><div><small data-i18n="currentTempLabel"></small><strong><span id="temperature-value">-20</span><em>°C</em></strong></div><span id="device-mode"></span></div><div class="freezer-vent"></div></div>
<div class="device-summary"><span><span data-i18n="targetTempLabel"></span> <b>−18°C</b></span><span><span data-i18n="deviceExecLabel"></span> <b id="device-actions" data-executions="0"></b></span></div>
<button id="trigger" class="alarm-button" disabled><span aria-hidden="true">↗</span> <span data-i18n="triggerBtn"></span></button><p class="quiet" data-i18n="triggerHint"></p><div id="device-progress" role="status"></div><button id="device-retry" class="retry-publication" hidden data-i18n="deviceRetryBtn"></button><button id="receipt-retry" class="retry-publication" hidden data-i18n="receiptRetryBtn"></button><div class="device-footnote"><span>MQTT 5 · QoS 1</span><span data-i18n="deviceFootnoteRight"></span></div></section>
<section class="panel staff-panel" id="staff-panel"><div class="panel-heading"><div><span class="section-label" data-i18n="staffSectionLabel"></span><h2><span class="staff-icon" aria-hidden="true">◈</span><span data-i18n="staffTitle"></span></h2></div><div class="staff-controls"><span id="staff-status" class="connection"></span><button id="staff-disconnect" disabled></button></div></div>
<div class="staff-overview"><span class="avatar" data-i18n="staffAvatar"></span><div><strong data-i18n="staffName"></strong><p data-i18n="staffRoleDesc"></p></div><span class="session-label" id="staff-session-status"></span></div>
<div class="alert-card"><div><span class="alert-icon" aria-hidden="true">!</span><div><strong data-i18n="freezerName"></strong><p id="alert-detail"></p></div><span id="alert-state"></span></div><button id="send-command" class="primary" disabled><span data-i18n="sendCommandBtn"></span><span aria-hidden="true">→</span></button></div>
<ol class="steps"><li><span>1</span><div><strong data-i18n="stepCommandTitle"></strong><small id="command-puback"></small></div></li><li><span>2</span><div><strong data-i18n="stepExecutionTitle"></strong><small id="execution-state"></small></div></li><li><span>3</span><div><strong data-i18n="stepRecoveryTitle"></strong><small id="recovery-state"></small></div></li></ol><div class="receipt-note"><span data-i18n="receiptNote"></span><button id="repeat-command" disabled data-i18n="repeatCommandBtn"></button></div>
<div class="timeline-heading"><h3 data-i18n="storeMessagesTitle"></h3><span data-i18n="storeMessagesHint"></span></div><div id="staff-events" class="messages" data-i18n-aria-label="staffMessagesAria"></div><p id="offline-hint" class="offline-hint" hidden data-i18n="offlineHint"></p></section>
</div>
<section class="colleague-section"><div class="colleague-intro"><div><span class="section-label" data-i18n="colleagueSectionLabel"></span><h2 data-i18n="colleagueTitle"></h2><p data-i18n="colleagueDesc"></p></div><div><span id="colleague-status" class="connection"></span><button id="colleague-start" class="secondary" disabled data-i18n="colleagueStartBtn"></button></div></div><div class="colleague-content"><div id="colleague-messages" class="messages" data-i18n-aria-label="colleagueMessagesAria"></div><form id="colleague-form"><label for="colleague-note" data-i18n="colleagueNoteLabel"></label><textarea id="colleague-note" data-i18n-placeholder="colleagueNotePlaceholder" maxlength="500" disabled></textarea><button id="colleague-send" class="primary" disabled data-i18n="colleagueSendBtn"></button></form></div></section>
<details class="integration"><summary><span data-i18n="integrationSummary"></span><span class="summary-meta" aria-hidden="true">⌘</span></summary><div><p data-i18n="integrationDesc"></p><dl id="parameters"></dl><pre id="connection-code"></pre><p class="quiet" data-i18n="integrationSessionNote"></p><p class="quiet" data-i18n="integrationStorageNote"></p></div></details>
<details class="event-log"><summary><span data-i18n="eventLogSummary"></span><span id="log-count" class="summary-meta">0 / 120</span></summary><pre id="logs"></pre></details>
<footer data-i18n="footerText"></footer></main></div>
<dialog id="settings"><form id="settings-form"><div class="dialog-heading"><h2 data-i18n="settingsTitle"></h2><button type="button" id="settings-close" data-i18n-aria-label="settingsCloseAria">×</button></div><label for="backend-url" data-i18n="backendUrlLabel"></label><input id="backend-url" type="url" required><p class="quiet" data-i18n="backendUrlHelp"></p><p id="backend-state" class="quiet"></p><button id="settings-save" class="primary" data-i18n="settingsSaveBtn"></button></form></dialog>`;

$<HTMLAnchorElement>('[data-demo-home]').href = demoHomeURL();
bindLanguageSwitcher(document);

function formatTime(ts?: number, fallback?: string): string {
  if (typeof ts === 'number' && Number.isFinite(ts)) {
    return new Date(ts).toLocaleTimeString(getDemoLocale());
  }
  return fallback || new Date().toLocaleTimeString(getDemoLocale());
}

function formatLogEntry(entry: LogEntry): string {
  const time = formatTime(entry.ts, entry.time);
  if (!entry.key) return `${time}  ${entry.text}`;
  const params: Record<string, string> = {};
  if (entry.role) params.role = t(entry.role === 'device' ? 'roleDevice' : 'roleStaff');
  if (entry.kind !== undefined) params.kind = entry.kind;
  if (entry.id !== undefined) params.id = entry.id;
  if (entry.present !== undefined) params.present = String(entry.present);
  return `${time}  ${t(entry.key, params)}`;
}

function renderLogs() {
  $('#logs').textContent = state.logs.map(formatLogEntry).join('\n');
  $('#log-count').textContent = `${state.logs.length} / 120`;
}

function renderError() {
  if (!activeError) {
    $('#error').textContent = '';
    return;
  }
  $('#error').textContent = typeof activeError === 'string' ? activeError : formatErrorSpec(activeError);
}

function setError(value: ErrorSpec | string | null) {
  activeError = value;
  renderError();
}

function applyStaticTranslations() {
  document.title = t('pageTitle');
  const desc = document.querySelector<HTMLMetaElement>('meta[name="description"]');
  if (desc) desc.content = t('pageDescription');

  document.querySelectorAll<HTMLElement>('[data-i18n]').forEach(el => {
    const key = el.dataset.i18n as MessageKey | undefined;
    if (key) el.textContent = t(key);
  });
  document.querySelectorAll<HTMLElement>('[data-i18n-aria-label]').forEach(el => {
    const key = el.dataset.i18nAriaLabel as MessageKey | undefined;
    if (key) el.setAttribute('aria-label', t(key));
  });
  document.querySelectorAll<HTMLInputElement | HTMLTextAreaElement>('[data-i18n-placeholder]').forEach(el => {
    const key = el.dataset.i18nPlaceholder as MessageKey | undefined;
    if (key) el.placeholder = t(key);
  });

  const current = getDemoLocale();
  document.querySelectorAll<HTMLSelectElement>('select[data-demo-lang-select]').forEach(select => {
    select.value = current;
    select.setAttribute('aria-label', LANGUAGE_SWITCHER_ARIA[current]);
  });
}

function save() {
  try { sessionStorage.setItem(storageKey, JSON.stringify({ backend, state })); } catch { /* A running Demo remains usable when tab storage is unavailable. */ }
}

function log(key: MessageKey, meta?: { role?: Role; kind?: string; id?: string; present?: boolean }) {
  const ts = Date.now();
  const entry: LogEntry = { time: formatTime(ts), ts, text: '', key, ...meta };
  entry.text = formatLogEntry(entry).replace(/^\S+\s+/, '');
  state.logs.push(entry);
  if (state.logs.length > 120) state.logs.shift();
  renderLogs();
  save();
}

async function action(run: () => Promise<void>) {
  setError(null);
  try {
    await run();
  } catch (e) {
    if (e instanceof DemoError) setError(e.spec);
    else if (e instanceof Error && e.message) setError(e.message);
    else setError({ key: 'errOperationFailed' });
  } finally {
    render();
    save();
  }
}

function bounded<T>(client: MqttClient, operation: Promise<T>, opKey: 'opMqttPublish' | 'opMqttSubscribe'): Promise<T> {
  return new Promise((resolve, reject) => {
    let settled = false;
    const timer = setTimeout(() => finish(new DemoError({ key: 'errOpTimeout', opKey })), 10000);
    const failed = () => finish(new DemoError({ key: 'errOpInterrupted', opKey }));
    function finish(cause?: Error, value?: T) {
      if (settled) return; settled = true; clearTimeout(timer); client.off('close', failed); client.off('error', failed);
      cause ? reject(cause) : resolve(value!);
    }
    client.once('close', failed); client.once('error', failed);
    operation.then(value => finish(undefined, value), () => finish(new DemoError({ key: 'errOpRejected', opKey })));
  });
}

// Business IDs use UTF-8 canonical base64url; personal topics name the recipient.
function topic(kind: 'users' | 'groups', id: string) {
  const bytes = new TextEncoder().encode(id);
  return `wk/v1/${kind}/${btoa(String.fromCharCode(...bytes)).replaceAll('+', '-').replaceAll('/', '_').replaceAll('=', '')}/messages`;
}
function envelope(content: string, business: Business): Payload { return { type: 1, content, mqtt_demo: business }; }

async function publish(role: Role, destination: string, payload: Payload, key: string) {
  const client = runtime[role].client;
  if (!client || !runtime[role].online) {
    throw new DemoError({ key: 'errRoleOffline', roleKey: role === 'device' ? 'roleDevice' : 'roleWorkspace' });
  }
  const packet = await bounded(client, client.publishAsync(destination, JSON.stringify(payload), { qos: 1, retain: false, properties: { userProperties: { 'wk.client_msg_no': key } } }), 'opMqttPublish');
  if (packet && 'reasonCode' in packet && Number(packet.reasonCode) >= 128) throw new DemoError({ key: 'errPublishRejected' });
  log('logPuback', { role, kind: payload.mqtt_demo.kind });
}

function seen(ids: string[], id: string) { if (ids.includes(id)) return true; ids.push(id); if (ids.length > 256) ids.shift(); return false; }
function row(rows: Row[], item: Row) { rows.push(item); if (rows.length > 60) rows.shift(); }
function decode(bytes: Uint8Array): Payload | undefined {
  if (bytes.length > 16384) return;
  try { const payload = JSON.parse(new TextDecoder().decode(bytes)); return payload?.type === 1 && typeof payload.content === 'string' && payload.content.length <= 2000 ? payload : undefined; } catch { return; }
}
function scalar(value: string | string[] | undefined) { return typeof value === 'string' ? value : ''; }
function correlationID(value: unknown): value is string { return typeof value === 'string' && /^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$/.test(value); }

function receive(role: Role, destination: string, bytes: Uint8Array, properties?: Record<string, string | string[]>) {
  const session = state.session; if (!session) return;
  const payload = decode(bytes), id = scalar(properties?.['wk.message_id']), from = scalar(properties?.['wk.from_uid']);
  if (!payload || !/^[1-9]\d*$/.test(id) || !from) { log('logIgnoreMalformed'); return; }
  const business = payload.mqtt_demo;
  const group = destination === topic('groups', session.groupId) && scalar(properties?.['wk.channel_type']) === '2' && scalar(properties?.['wk.channel_id']) === session.groupId;
  if (role === 'device') {
    if (destination !== topic('users', session.device.uid) || scalar(properties?.['wk.channel_type']) !== '1' || business?.kind !== 'command' || from !== session.staff.uid || !correlationID(business.alertId) || !correlationID(business.commandId)) return;
    if (seen(state.deviceSeen, id)) { log('logDeviceIgnoreDupMsgId'); if (runtime.device.online && state.pendingReceipt?.payload.mqtt_demo.commandId === business.commandId) void action(publishPendingReceipt); return; }
    if (!runtime.device.online) {
      if (pendingDevice.length >= 32) { setError({ key: 'errTooManyCommands' }); runtime.device.client?.end(true); return; }
      pendingDevice.push({ command: business, sender: from });
    } else void action(() => execute(business, from));
    return;
  }
  if (seen(state.staffSeen, id)) { log('logStaffIgnoreDupMsgId'); return; }
  const kind = business?.kind || 'note';
  if (group && from === session.device.uid && business?.kind === 'alert' && correlationID(business.alertId) && business.temperature === -6) {
    if (state.staffAlert?.id !== business.alertId) {
      state.staffAlert = { id: business.alertId, state: 'waiting' }; state.command = undefined;
      state.commandAck = 'unsent'; state.execution = 'waiting'; state.recovery = 'waiting';
    }
  } else if (group && from === session.device.uid && business?.kind === 'recovery' && state.staffAlert && correlationID(business.alertId) && business.alertId === state.staffAlert.id && typeof business.temperature === 'number' && business.temperature <= -18) {
    state.staffAlert!.state = 'recovered'; state.recovery = 'recovered';
  } else if (!group && destination === topic('users', session.staff.uid) && from === session.device.uid && business?.kind === 'receipt' && state.command && state.staffAlert && correlationID(business.commandId) && correlationID(business.alertId) && business.commandId === state.command.commandId && business.alertId === state.staffAlert.id && business.status === 'executed') {
    state.execution = 'executed'; if (state.staffAlert!.state !== 'recovered') state.staffAlert!.state = 'cooling';
  } else if (!(group && [session.staff.uid, session.colleague.uid].includes(from) && (kind === 'note' || !business))) return;
  const ts = Date.now();
  row(state.staffRows, { id, kind, from, commandId: business?.commandId, text: payload.content, time: formatTime(ts), ts });
  log('logStaffRecv', { kind, id }); render(); save();
}

async function connect(role: Role) {
  const session = state.session; if (!session || runtime[role].connecting) return;
  const identity = session[role], current = runtime[role], generation = ++current.generation;
  current.client?.end(true); current.online = false; current.connecting = true; render();
  const client = mqtt.connect(session.mqttWsUrl, {
    manualConnect: true, protocolVersion: 5, clientId: identity.clientId,
    username: identity.uid, password: identity.token, clean: false,
    reconnectPeriod: 0, resubscribe: false, queueQoSZero: false, connectTimeout: 10000,
    properties: { sessionExpiryInterval: 3600, receiveMaximum: 16, maximumPacketSize: 65536, userProperties: { 'wk.device_flag': '1' } },
  });
  current.client = client;
  client.on('message', (destination, bytes, packet) => { if (generation === current.generation) receive(role, destination, bytes, packet.properties?.userProperties); });
  client.on('error', () => { if (generation === current.generation) log('logMqttError', { role }); });
  client.on('close', () => { if (generation === current.generation) { current.online = false; render(); } });
  try {
    const connack = await new Promise<{ sessionPresent: boolean }>((resolve, reject) => {
      const timer = setTimeout(() => finish(new DemoError({ key: 'errConnectTimeout' })), 11000);
      const onError = () => finish(new DemoError({ key: 'errConnectFailed' }));
      const onClose = () => finish(new DemoError({ key: 'errConnectClosed' }));
      const onConnect = (packet: { sessionPresent: boolean }) => finish(undefined, packet);
      function finish(cause?: Error, value?: { sessionPresent: boolean }) { clearTimeout(timer); client.off('error', onError); client.off('close', onClose); client.off('connect', onConnect); cause ? reject(cause) : resolve(value!); }
      client.once('error', onError); client.once('close', onClose); client.once('connect', onConnect); client.connect();
    });
    current.present = connack.sessionPresent;
    if (!connack.sessionPresent) {
      const targets = role === 'device' ? [topic('users', identity.uid)] : [topic('users', identity.uid), topic('groups', session.groupId)];
      const grants = await bounded(client, client.subscribeAsync(targets, { qos: 1 }), 'opMqttSubscribe');
      if (grants.length !== targets.length || grants.some(grant => grant.qos !== 1)) throw new DemoError({ key: 'errSubscribeDenied' });
    }
    if (generation !== current.generation) return;
    current.online = true; log('logMqttConnected', { role, present: connack.sessionPresent });
    if (role === 'device') for (const item of pendingDevice.splice(0)) await action(() => execute(item.command, item.sender));
    if (role === 'device' && state.pendingReceipt) await action(publishPendingReceipt);
    if (role === 'device' && state.deviceAlert?.status === 'cooling') beginCooling();
  } catch (cause) { client.end(true); throw cause; }
  finally { if (generation === current.generation) { current.connecting = false; render(); } }
}

async function disconnectStaff() {
  const current = runtime.staff; if (!current.client) return;
  // Graceful DISCONNECT retains the nonzero expiry and established subscriptions.
  await new Promise<void>((resolve, reject) => {
    const timer = setTimeout(() => { current.client?.end(true); reject(new DemoError({ key: 'errDisconnectTimeout' })); }, 5000);
    current.client!.end(false, {}, () => { clearTimeout(timer); resolve(); });
  });
  current.online = false; log('logStaffOfflineRetained'); render();
}

async function trigger() {
  if (triggerBusy || state.pendingReceipt || state.deviceAlert && state.deviceAlert.status !== 'recovered') return;
  triggerBusy = true;
  try {
    const alertId = crypto.randomUUID(); state.deviceAlert = { id: alertId, status: 'alarm' }; state.temperature = -6; render(); save();
    await publishDeviceAlert();
    log('logDeviceAlertSubmitted');
  } finally { triggerBusy = false; }
}

async function publishDeviceAlert() {
  const alert = state.deviceAlert!;
  await publish('device', topic('groups', state.session!.groupId), envelope(t('msgAlertContent'), { kind: 'alert', alertId: alert.id, temperature: -6 }), `${alert.id}-alert`);
  alert.alertSent = true; save();
}

async function publishRecovery() {
  const alert = state.deviceAlert!; alert.recoveryKey ||= `${alert.id}-recovery`; save();
  await publish('device', topic('groups', state.session!.groupId), envelope(t('msgRecoveryContent'), { kind: 'recovery', alertId: alert.id, temperature: -18 }), alert.recoveryKey);
  alert.recoverySent = true; save();
}

async function sendCommand(retry = false) {
  if (commandBusy || !state.staffAlert || !runtime.staff.online) return;
  commandBusy = true;
  try {
    if (!retry || !state.command) {
      const commandId = crypto.randomUUID(), alertId = state.staffAlert.id;
      state.command = { commandId, alertId, key: `${commandId}-command`, payload: envelope(t('msgCommandContent'), { kind: 'command', alertId, commandId, action: 'force_cooling' }) };
      state.execution = 'waiting'; state.recovery = 'waiting';
    }
    state.commandAck = 'pending'; save(); render();
    await publish('staff', topic('users', state.session!.device.uid), state.command.payload, state.command.key);
    state.commandAck = 'acked';
  } catch (cause) { state.commandAck = 'unconfirmed'; throw cause; }
  finally { commandBusy = false; }
}

async function execute(command: Business, authenticatedSender: string) {
  const session = state.session!;
  if (command.action !== 'force_cooling' || !correlationID(command.commandId) || !correlationID(command.alertId) || !state.deviceAlert || command.alertId !== state.deviceAlert.id) { log('logDeviceRejectCommand'); return; }
  const duplicate = state.executed.includes(command.commandId);
  if (!duplicate) {
    if (state.pendingReceipt) { log('logDeviceKeepPendingReceipt'); return; }
    state.executed.push(command.commandId); if (state.executed.length > 64) state.executed.shift();
    state.pendingReceipt = { target: authenticatedSender, payload: envelope(t('msgReceiptContent'), { kind: 'receipt', alertId: command.alertId, commandId: command.commandId, status: 'executed' }), key: `${command.commandId}-receipt` };
    state.executions++; state.deviceAlert!.status = 'cooling';
    // Save command deduplication before the simulated device effect or receipt.
    save(); render(); log('logDeviceExecuted'); beginCooling();
  } else log('logDeviceIgnoreDupCommand');
  // The reply target comes from the authenticated MQTT metadata, not the payload.
  if (state.pendingReceipt) await publishPendingReceipt();
  else await publish('device', topic('users', authenticatedSender), envelope(t('msgReceiptContent'), { kind: 'receipt', alertId: command.alertId, commandId: command.commandId, status: 'executed' }), `${command.commandId}-receipt`);
  if (session.device.uid !== state.session?.device.uid) return;
}

async function publishPendingReceipt() {
  if (!state.pendingReceipt || receiptBusy) return;
  receiptBusy = true; const receipt = state.pendingReceipt;
  try { await publish('device', topic('users', receipt.target), receipt.payload, receipt.key); if (state.pendingReceipt === receipt) state.pendingReceipt = undefined; save(); }
  finally { receiptBusy = false; render(); }
}

function beginCooling() {
  if (coolingTimer) clearInterval(coolingTimer);
  coolingTimer = setInterval(() => {
    if (!runtime.device.online || state.deviceAlert?.status !== 'cooling') return;
    state.temperature = Math.max(-18, state.temperature - 2); render(); save();
    if (state.temperature <= -18) {
      clearInterval(coolingTimer); coolingTimer = undefined;
      const alert = state.deviceAlert; alert.status = 'recovered'; alert.recoveryKey ||= `${alert.id}-recovery`; save(); render();
      void action(publishRecovery);
    }
  }, 600);
}

function renderRows(target: string, rows: Row[]) {
  const container = $(target), nearEnd = container.scrollHeight - container.scrollTop - container.clientHeight < 80;
  container.replaceChildren();
  if (!rows.length) {
    const empty = document.createElement('p');
    empty.className = 'empty';
    empty.textContent = target.includes('colleague') ? t('colleagueEmpty') : t('staffEmpty');
    container.append(empty);
    return;
  }
  const labels: Record<string, string> = {
    alert: t('rowKindAlert'),
    receipt: t('rowKindReceipt'),
    recovery: t('rowKindRecovery'),
    note: t('rowKindNote'),
  };
  for (const item of rows) {
    const message = document.createElement('article'); message.className = 'message'; message.dataset.kind = item.kind; message.dataset.messageId = item.id;
    if (item.commandId) message.dataset.commandId = item.commandId;
    const heading = document.createElement('div'), label = document.createElement('strong'), time = document.createElement('time'), content = document.createElement('p');
    label.textContent = labels[item.kind] || t('rowKindDefault');
    time.textContent = formatTime(item.ts, item.time);
    content.textContent = item.text;
    heading.append(label, time); message.append(heading, content); container.append(message);
  }
  if (nearEnd) container.scrollTop = container.scrollHeight;
}

const commandAckText: Record<CommandAckState, MessageKey> = {
  unsent: 'commandAckUnsent',
  pending: 'commandAckPending',
  acked: 'commandAckAcked',
  unconfirmed: 'commandAckUnconfirmed',
};

const executionText: Record<ExecutionState, MessageKey> = {
  waiting: 'executionWaiting',
  executed: 'executionDone',
};

const recoveryText: Record<RecoveryState, MessageKey> = {
  waiting: 'recoveryWaiting',
  recovered: 'recoveryDone',
};

function render() {
  $('#start-card').hidden = !!state.session;
  $<HTMLButtonElement>('#start').disabled = starting;
  $('#start').textContent = starting ? t('connectingBtn') : t('startBtn');
  for (const role of ['device', 'staff'] as Role[]) {
    const current = runtime[role];
    $('#' + role + '-status').textContent = current.online
      ? t('statusOnline')
      : current.connecting
        ? t('statusConnecting')
        : state.session
          ? t('statusOffline')
          : t('statusDisconnected');
    $('#' + role + '-status').classList.toggle('online', current.online);
  }
  $('#staff-session-status').textContent = runtime.staff.present
    ? t('sessionResumed')
    : runtime.staff.online
      ? t('sessionNew')
      : t('sessionNone');
  $('#temperature-value').textContent = String(state.temperature);
  $('.freezer').classList.toggle('alarm', state.deviceAlert?.status === 'alarm');
  $('.freezer').classList.toggle('cooling', state.deviceAlert?.status === 'cooling');
  $('#device-mode').textContent = state.deviceAlert?.status === 'alarm'
    ? t('deviceModeAlarm')
    : state.deviceAlert?.status === 'cooling'
      ? t('deviceModeCooling')
      : t('deviceModeNormal');
  $('#device-actions').textContent = t('executionCount', { count: state.executions });
  $('#device-actions').dataset.executions = String(state.executions);
  $<HTMLButtonElement>('#trigger').disabled = !runtime.device.online || triggerBusy || !!state.pendingReceipt || !!state.deviceAlert && state.deviceAlert.status !== 'recovered';
  $('#device-reconnect').hidden = !state.session || runtime.device.online;
  $<HTMLButtonElement>('#device-reconnect').disabled = runtime.device.connecting;
  $('#device-retry').hidden = !runtime.device.online || !state.deviceAlert || state.deviceAlert.status === 'cooling' || state.deviceAlert.status === 'alarm' && !!state.deviceAlert.alertSent || state.deviceAlert.status === 'recovered' && !!state.deviceAlert.recoverySent;
  $('#receipt-retry').hidden = !runtime.device.online || !state.pendingReceipt;
  $<HTMLButtonElement>('#receipt-retry').disabled = receiptBusy;
  $('#device-progress').textContent = !state.session
    ? t('progressWaitingStart')
    : state.pendingReceipt
      ? t('progressPendingReceipt')
      : state.deviceAlert?.status === 'alarm'
        ? t('progressAlarm')
        : state.deviceAlert?.status === 'cooling'
          ? t('progressCooling')
          : state.deviceAlert?.status === 'recovered'
            ? t('progressRecovered')
            : t('progressReady');
  const alert = state.staffAlert;
  $('#alert-state').textContent = alert?.state === 'waiting'
    ? t('alertStateWaiting')
    : alert?.state === 'cooling'
      ? t('alertStateCooling')
      : alert?.state === 'recovered'
        ? t('alertStateRecovered')
        : t('alertStateNormal');
  $('#alert-state').dataset.state = alert?.state || 'normal';
  $('#alert-detail').textContent = alert?.state === 'waiting'
    ? t('alertDetailWaiting')
    : alert?.state === 'cooling'
      ? t('alertDetailCooling')
      : alert?.state === 'recovered'
        ? t('alertDetailRecovered')
        : t('alertDetailNormal');
  $<HTMLButtonElement>('#send-command').disabled = !runtime.staff.online || !alert || alert.state !== 'waiting' || !!state.command || commandBusy;
  $<HTMLButtonElement>('#repeat-command').disabled = !runtime.staff.online || !state.command || commandBusy;
  $('#command-puback').textContent = t(commandAckText[state.commandAck] || 'commandAckUnsent');
  $('#execution-state').textContent = t(executionText[state.execution] || 'executionWaiting');
  $('#recovery-state').textContent = t(recoveryText[state.recovery] || 'recoveryWaiting');
  $<HTMLButtonElement>('#staff-disconnect').disabled = !state.session || runtime.staff.connecting;
  $('#staff-disconnect').textContent = runtime.staff.online ? t('staffDisconnectBtn') : t('staffReconnectBtn');
  $('#offline-hint').hidden = !state.session || runtime.staff.online || runtime.staff.connecting;
  $<HTMLButtonElement>('#colleague-start').disabled = !state.session || colleagueOnline || colleagueConnecting;
  $('#colleague-status').textContent = colleagueOnline
    ? t('statusOnline')
    : colleagueConnecting
      ? t('statusConnecting')
      : t('statusDisconnected');
  $('#colleague-status').classList.toggle('online', colleagueOnline);
  $<HTMLTextAreaElement>('#colleague-note').disabled = !colleagueOnline;
  $<HTMLButtonElement>('#colleague-send').disabled = !colleagueOnline;
  $('#backend-state').textContent = state.session ? t('backendSessionLocked') : '';
  renderRows('#staff-events', state.staffRows);
  renderRows('#colleague-messages', state.colleagueRows);
  if (state.session) {
    const session = state.session;
    $('#parameters').replaceChildren();
    for (const [label, value] of [
      [t('paramMqttWs'), session.mqttWsUrl],
      [t('paramDeviceUid'), session.device.uid],
      [t('paramStaffUid'), session.staff.uid],
      [t('paramDeviceClientId'), session.device.clientId],
      [t('paramStaffClientId'), session.staff.clientId],
      [t('paramGroupTopic'), topic('groups', session.groupId)],
      [t('paramDeviceInbox'), topic('users', session.device.uid)],
    ]) {
      const term = document.createElement('dt'), detail = document.createElement('dd');
      term.textContent = label; detail.textContent = value;
      $('#parameters').append(term, detail);
    }
    const sampleContent = JSON.stringify(t('codeSampleAlertContent'));
    $('#connection-code').textContent = `mqtt.connect(mqttWsUrl, {\n  protocolVersion: 5, clientId: stableClientId,\n  username: uid, password: token, clean: false,\n  reconnectPeriod: 0, resubscribe: false,\n  properties: { sessionExpiryInterval: 3600,\n    userProperties: { 'wk.device_flag': '1' } }\n});\n\nclient.publish(groupTopic, JSON.stringify({\n  type: 1, content: ${sampleContent},\n  mqtt_demo: { kind: 'alert', alertId }\n}), { qos: 1, retain: false, properties: {\n  userProperties: { 'wk.client_msg_no': stableMessageKey }\n}});`;
  }
}

async function startColleague() {
  if (!state.session || colleagueConnecting || colleagueOnline) return;
  colleagueConnecting = true; render();
  const session = state.session, generation = ++colleagueGeneration;
  colleague?.destroy();
  const client = WKIM.init(session.wsUrl, { uid: session.colleague.uid, token: session.colleague.token, deviceFlag: 1 }, { singleton: false }); colleague = client;
  client.on(WKIMEvent.Message, (message: any) => {
    if (generation !== colleagueGeneration || message.channelId !== session.groupId || message.channelType !== 2) return;
    const id = String(message.messageId || message.messageID || message.clientMsgNo || '');
    if (!id || seen(state.colleagueSeen, id)) return;
    let payload = message.payload;
    if (typeof payload === 'string') try { payload = JSON.parse(new TextDecoder().decode(Uint8Array.from(atob(payload), c => c.charCodeAt(0)))); } catch { return; }
    if (payload?.type !== 1 || typeof payload.content !== 'string') return;
    const ts = Date.now();
    row(state.colleagueRows, { id, from: message.fromUid, kind: payload.mqtt_demo?.kind || 'note', text: payload.content, time: formatTime(ts), ts });
    log('logColleagueRecv'); render(); save();
  });
  client.on(WKIMEvent.Connect, () => { if (generation === colleagueGeneration) { colleagueOnline = true; render(); } });
  client.on(WKIMEvent.Disconnect, () => { if (generation === colleagueGeneration) { colleagueOnline = false; render(); } });
  client.on(WKIMEvent.Error, () => log('logColleagueError'));
  try { await client.connect(); log('logColleagueConnected'); }
  finally { colleagueConnecting = false; render(); }
}

$('#start').onclick = () => void action(async () => {
  starting = true; render();
  try {
    let response;
    try {
      response = await fetch(backend + '/mqttdemo/api/session', {
        method: 'POST',
        headers: { 'content-type': 'application/json', ...demoLangHeaders() },
        body: '{}',
        signal: AbortSignal.timeout(30000),
      });
    } catch {
      throw new DemoError({ key: 'errBackendUnavailable' });
    }
    const session = await response.json();
    if (!response.ok) {
      if (session.error) throw Error(session.error);
      throw new DemoError({ key: 'errProvisionFailed' });
    }
    state = { ...fresh(), session }; save(); log('logProvisioned');
    await Promise.all([connect('device'), connect('staff')]);
  } finally { starting = false; }
});
$('#trigger').onclick = () => void action(trigger);
$('#device-reconnect').onclick = () => void action(() => connect('device'));
$('#device-retry').onclick = () => void action(() => state.deviceAlert?.status === 'recovered' ? publishRecovery() : publishDeviceAlert());
$('#receipt-retry').onclick = () => void action(publishPendingReceipt);
$('#send-command').onclick = () => void action(() => sendCommand());
$('#repeat-command').onclick = () => void action(() => sendCommand(true));
$('#staff-disconnect').onclick = () => void action(() => runtime.staff.online ? disconnectStaff() : connect('staff'));
$('#colleague-start').onclick = () => void action(startColleague);
$('#colleague-form').onsubmit = event => {
  event.preventDefault();
  void action(async () => {
    const input = $<HTMLTextAreaElement>('#colleague-note'), content = input.value.trim(); if (!content || !colleagueOnline || !colleague) return;
    const ack = await colleague.send(state.session!.groupId, 2, envelope(content, { kind: 'note' }), { clientMsgNo: crypto.randomUUID() });
    if (ack.reasonCode !== 1) throw new DemoError({ key: 'errColleagueSendFailed' });
    input.value = ''; log('logColleagueSent');
  });
};
document.querySelectorAll<HTMLButtonElement>('[data-view]').forEach(button => {
  button.onclick = () => {
    $('.workspace').dataset.currentView = button.dataset.view;
    document.querySelectorAll('[data-view]').forEach(item => item.classList.toggle('active', item === button));
  };
});
$('#settings-toggle').onclick = () => {
  $<HTMLInputElement>('#backend-url').value = backend;
  $<HTMLInputElement>('#backend-url').disabled = !!state.session;
  $('#backend-state').textContent = state.session ? t('backendSessionLocked') : '';
  $<HTMLDialogElement>('#settings').showModal();
};
$('#settings-close').onclick = () => $<HTMLDialogElement>('#settings').close();
$('#settings-form').onsubmit = event => {
  event.preventDefault();
  if (!state.session) {
    try {
      const value = new URL($<HTMLInputElement>('#backend-url').value);
      if (!['http:', 'https:'].includes(value.protocol) || value.username || value.password || value.search || value.hash) throw Error();
      backend = value.origin; save();
    } catch {
      setError({ key: 'errInvalidBackendUrl' });
      return;
    }
  }
  $<HTMLDialogElement>('#settings').close();
};
window.addEventListener('pagehide', () => {
  save();
  if (coolingTimer) clearInterval(coolingTimer);
  for (const current of Object.values(runtime)) current.client?.end(true);
  colleague?.disconnect();
});

function normalizeCommandAck(raw: unknown): CommandAckState {
  if (raw === 'unsent' || raw === 'pending' || raw === 'acked' || raw === 'unconfirmed') return raw;
  const legacy = CATALOG['zh-CN'];
  if (raw === legacy.commandAckPending) return 'pending';
  if (raw === legacy.commandAckAcked) return 'acked';
  if (raw === legacy.commandAckUnconfirmed) return 'unconfirmed';
  return 'unsent';
}

function normalizeExecution(raw: unknown): ExecutionState {
  if (raw === 'waiting' || raw === 'executed') return raw;
  return raw === CATALOG['zh-CN'].executionDone ? 'executed' : 'waiting';
}

function normalizeRecovery(raw: unknown): RecoveryState {
  if (raw === 'waiting' || raw === 'recovered') return raw;
  return raw === CATALOG['zh-CN'].recoveryDone ? 'recovered' : 'waiting';
}

try {
  const saved = sessionStorage.getItem(storageKey);
  if (saved) {
    const parsed = JSON.parse(saved);
    if (parsed.state?.session?.id && parsed.state.staffRows && parsed.state.executed) {
      state = {
        ...fresh(),
        ...parsed.state,
        commandAck: normalizeCommandAck(parsed.state.commandAck),
        execution: normalizeExecution(parsed.state.execution),
        recovery: normalizeRecovery(parsed.state.recovery),
      };
      backend = parsed.backend;
    } else if (parsed.backend) {
      backend = parsed.backend;
    }
  }
} catch {
  state = fresh();
}

onDemoLocaleChange(() => {
  applyStaticTranslations();
  renderError();
  renderLogs();
  render();
});

applyStaticTranslations();
renderError();
renderLogs();
render();
if (state.session) void action(async () => { await Promise.all([connect('device'), connect('staff')]); });
