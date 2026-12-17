import '../../shared/home.css';
import { demoHomeURL } from '../../shared/home';
import {
  bindLanguageSwitcher,
  DEMO_LOCALES,
  demoLangHeaders,
  getDemoLocale,
  initDemoLocale,
  onDemoLocaleChange,
  renderLanguageSwitcherHTML,
} from '../../shared/i18n';
import { CALL_MESSAGES, t, type CallI18nKey } from './i18n';
import './style.css';
import { CallWSClient, decodePayloadJSON, headerFlag, type RecvFrame } from './wsClient';

initDemoLocale();

type DeviceKey = 'phone' | 'pc';
type DeviceCallState = 'idle' | 'ringing' | 'connected' | 'stopped_other';
type CallMode = 'voice' | 'video';

interface SessionData {
  sessionId: string;
  sessionToken: string;
  wsUrl: string;
  sysUid: string;
  cmdChannelId: string;
  alice: { uid: string; label: string; deviceId: string; deviceFlag: number; token: string };
  bobUid: string;
  bobPhone: { uid: string; label: string; deviceId: string; deviceFlag: number; token: string };
  bobPc: { uid: string; label: string; deviceId: string; deviceFlag: number; token: string };
}

interface GuideTipState {
  key: CallI18nKey;
  params?: Record<string, string | number>;
  device?: DeviceKey;
  otherDevice?: DeviceKey;
}

interface DeviceBannerState {
  key: CallI18nKey;
  mode?: CallMode;
  device?: DeviceKey | '';
  deviceFallback?: string;
}

interface SignalEntry {
  time: string;
  lane: 'nopersist' | 'synconce' | 'persist';
  titleKey: CallI18nKey;
  titleDevice?: DeviceKey;
  titleMode?: CallMode;
  detailKey: CallI18nKey;
  detailParams?: Record<string, string | number>;
  detailDevice?: DeviceKey | '';
  detailDeviceFallback?: string;
  detailOtherDevice?: DeviceKey | '';
  detailOtherFallback?: string;
}

interface CallRecord {
  seq: number;
  summary: string;
  outcome: string;
  mode?: CallMode;
  durationSec?: number;
  handledDevice?: DeviceKey | '';
  handledLabel?: string;
}

const state = {
  session: null as SessionData | null,
  busy: false,
  devDrawerOpen: false,
  guideTip: { key: 'guideWelcome' } as GuideTipState,
  aliceWs: null as CallWSClient | null,
  bobPhoneWs: null as CallWSClient | null,
  bobPcWs: null as CallWSClient | null,
  wsStatus: {
    alice: 'disconnected' as 'connecting' | 'connected' | 'disconnected',
    phone: 'disconnected' as 'connecting' | 'connected' | 'disconnected',
    pc: 'disconnected' as 'connecting' | 'connected' | 'disconnected',
  },
  offlineSim: { phone: false, pc: false },
  callId: '',
  callMode: 'voice' as CallMode,
  aliceCallState: 'idle' as 'idle' | 'calling' | 'connected',
  answeredByDevice: '' as DeviceKey | '',
  answeredByLabel: '',
  callSeconds: 0,
  deviceState: {
    phone: 'idle' as DeviceCallState,
    pc: 'idle' as DeviceCallState,
  },
  deviceBanner: {
    phone: { key: 'bannerStandby' } as DeviceBannerState,
    pc: { key: 'bannerStandby' } as DeviceBannerState,
  },
  stats: {
    transientSignals: 0,
    stopRingCmds: 0,
    persistedRecords: 0,
    cmdPolluted: false,
  },
  aliceRecords: [] as CallRecord[],
  bobRecords: [] as CallRecord[],
  signals: [] as SignalEntry[],
  devLogs: [] as SignalEntry[],
};

let callTimerId: number | null = null;

function nowTime(): string {
  return new Date().toTimeString().slice(0, 8);
}

function escapeHtml(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function formatTimer(sec: number): string {
  const m = String(Math.floor(sec / 60)).padStart(2, '0');
  const s = String(sec % 60).padStart(2, '0');
  return `${m}:${s}`;
}

function sleep(ms: number): Promise<void> {
  return new Promise((r) => window.setTimeout(r, ms));
}

function parseDeviceKey(raw: unknown): DeviceKey | '' {
  if (raw === 'phone' || raw === 'pc') return raw;
  return '';
}

function inferDeviceFromLabel(raw: string): DeviceKey | '' {
  const trimmed = raw.trim();
  if (!trimmed) return '';
  for (const loc of DEMO_LOCALES) {
    const table = CALL_MESSAGES[loc];
    if (table.devicePhone === trimmed || table.bobPhoneName === trimmed) return 'phone';
    if (table.devicePc === trimmed || table.bobPcName === trimmed) return 'pc';
  }
  return '';
}

function deviceShortLabel(dev: DeviceKey | '', fallback?: string): string {
  if (dev === 'phone') return t('devicePhone');
  if (dev === 'pc') return t('devicePc');
  return fallback || t('deviceTerminal');
}

function bobDeviceFullName(dev: DeviceKey): string {
  return dev === 'phone' ? t('bobPhoneName') : t('bobPcName');
}

function modeShortLabel(mode: CallMode): string {
  return mode === 'video' ? t('modeVideoShort') : t('modeVoiceShort');
}

function modeCallLabel(mode?: CallMode): string {
  return mode === 'video' ? t('modeVideoCall') : t('modeVoiceCall');
}

function formatGuideTip(tip: GuideTipState): string {
  const params: Record<string, string | number> = { ...(tip.params || {}) };
  if (tip.device) params.device = deviceShortLabel(tip.device);
  if (tip.otherDevice) params.otherDevice = deviceShortLabel(tip.otherDevice);
  return t(tip.key, params);
}

function formatDeviceBanner(banner: DeviceBannerState): string {
  const params: Record<string, string | number> = {};
  if (banner.mode) params.mode = modeShortLabel(banner.mode);
  if (banner.device !== undefined || banner.deviceFallback !== undefined) {
    params.device = deviceShortLabel(banner.device || '', banner.deviceFallback);
  }
  return t(banner.key, params);
}

function formatSignal(entry: SignalEntry): { title: string; detail: string } {
  const titleParams: Record<string, string | number> = {};
  if (entry.titleDevice) titleParams.device = bobDeviceFullName(entry.titleDevice);
  if (entry.titleMode) titleParams.mode = modeShortLabel(entry.titleMode);

  const detailParams: Record<string, string | number> = { ...(entry.detailParams || {}) };
  if (entry.detailDevice !== undefined || entry.detailDeviceFallback !== undefined) {
    detailParams.device = deviceShortLabel(entry.detailDevice || '', entry.detailDeviceFallback);
  }
  if (entry.detailOtherDevice !== undefined || entry.detailOtherFallback !== undefined) {
    detailParams.otherDevice = deviceShortLabel(entry.detailOtherDevice || '', entry.detailOtherFallback);
  }

  return {
    title: t(entry.titleKey, titleParams),
    detail: t(entry.detailKey, detailParams),
  };
}

function formatCallRecord(record: CallRecord): string {
  const mode = modeCallLabel(record.mode);
  if (record.outcome === 'missed_offline') {
    return t('recordMissedOffline', { mode });
  }
  if (record.outcome === 'rejected') {
    const device = deviceShortLabel(record.handledDevice || '', record.handledLabel || t('devicePeer'));
    return t('recordRejected', { mode, device });
  }
  if (record.outcome === 'completed') {
    return t('recordCompleted', { mode, duration: formatTimer(record.durationSec ?? 0) });
  }
  if (record.outcome === 'cancelled') {
    return t('recordCancelled', { mode });
  }
  return record.summary || t('recordFallback');
}

function pushSignal(entry: Omit<SignalEntry, 'time'>): void {
  const full: SignalEntry = { time: nowTime(), ...entry };
  state.signals.unshift(full);
  if (state.signals.length > 30) state.signals.length = 30;
  state.devLogs.unshift(full);
  if (state.devLogs.length > 60) state.devLogs.length = 60;
}

function stopCallTimer(): void {
  if (callTimerId !== null) {
    window.clearInterval(callTimerId);
    callTimerId = null;
  }
}

function startCallTimer(): void {
  stopCallTimer();
  state.callSeconds = 0;
  callTimerId = window.setInterval(() => {
    state.callSeconds += 1;
    render();
  }, 1000);
}

async function apiPost(path: string, body: Record<string, unknown>, includeToken = true): Promise<Record<string, unknown>> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    ...demoLangHeaders(),
  };
  if (includeToken && state.session) {
    headers['X-WK-Demo-Token'] = state.session.sessionToken;
  }
  const res = await fetch(path, {
    method: 'POST',
    headers,
    body: JSON.stringify({ ...body, lang: getDemoLocale() }),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(String(data.error || `HTTP ${res.status}`));
  return data;
}

function buildCallRecord(seq: number, p: Record<string, unknown>): CallRecord {
  const handledLabel = String(p.handledLabel || '');
  return {
    seq,
    summary: String(p.content || ''),
    outcome: String(p.outcome || ''),
    mode: p.mode === 'video' ? 'video' : p.mode === 'voice' ? 'voice' : undefined,
    durationSec: typeof p.durationSec === 'number' ? p.durationSec : Number(p.durationSec || 0),
    handledDevice: parseDeviceKey(p.handledBy) || inferDeviceFromLabel(handledLabel),
    handledLabel,
  };
}

function upsertRecord(list: CallRecord[], record: CallRecord): void {
  if (record.seq > 0 && list.some((r) => r.seq === record.seq)) return;
  list.unshift(record);
  if (list.length > 10) list.length = 10;
}

function handleAliceRecv(frame: RecvFrame): void {
  const p = decodePayloadJSON(frame.payload);
  const kind = String(p.kind || '');
  if (kind === 'call.accept') {
    state.stats.transientSignals += 1;
    state.aliceCallState = 'connected';
    const answeredLabel = String(p.answeredLabel || '');
    const answeredDevice = parseDeviceKey(p.answeredBy) || inferDeviceFromLabel(answeredLabel);
    state.answeredByDevice = answeredDevice;
    state.answeredByLabel = answeredLabel;
    startCallTimer();
    pushSignal({
      lane: 'nopersist',
      titleKey: 'sigAliceAcceptTitle',
      detailKey: 'sigAliceAcceptDetail',
      detailDevice: answeredDevice,
      detailDeviceFallback: answeredLabel || t('devicePeer'),
    });
    render();
  } else if (kind === 'call.reject') {
    state.stats.transientSignals += 1;
    state.aliceCallState = 'idle';
    stopCallTimer();
    const rejectedLabel = String(p.rejectedLabel || '');
    const rejectedDevice = parseDeviceKey(p.rejectedBy) || inferDeviceFromLabel(rejectedLabel);
    pushSignal({
      lane: 'nopersist',
      titleKey: 'sigAliceRejectTitle',
      detailKey: 'sigAliceRejectDetail',
      detailDevice: rejectedDevice,
      detailDeviceFallback: rejectedLabel || t('deviceTerminal'),
    });
    render();
  } else if (kind === 'call.hangup') {
    state.stats.transientSignals += 1;
    state.aliceCallState = 'idle';
    stopCallTimer();
    pushSignal({
      lane: 'nopersist',
      titleKey: 'sigAliceHangupTitle',
      detailKey: 'sigAliceHangupDetail',
    });
    render();
  } else if (kind === 'call.ice') {
    state.stats.transientSignals += 1;
    pushSignal({
      lane: 'nopersist',
      titleKey: 'sigAliceIceTitle',
      detailKey: 'sigAliceIceDetail',
      detailParams: { candidate: String(p.candidate || '') },
    });
    render();
  } else if (kind === 'call.record') {
    upsertRecord(state.aliceRecords, buildCallRecord(Number(frame.messageSeq || 0), p));
    state.stats.persistedRecords = Math.max(state.stats.persistedRecords, state.aliceRecords.length);
    render();
  }
}

function handleBobDeviceRecv(dev: DeviceKey, frame: RecvFrame): void {
  const p = decodePayloadJSON(frame.payload);
  const kind = String(p.kind || '');
  const isSyncOnce = headerFlag(frame.header, 'syncOnce', 'sync_once');

  if (kind === 'call.invite') {
    state.stats.transientSignals += 1;
    state.callId = String(p.callId || state.callId);
    state.callMode = p.mode === 'video' ? 'video' : 'voice';
    state.deviceState[dev] = 'ringing';
    state.deviceBanner[dev] = { key: 'bannerRinging', mode: state.callMode };
    if (dev === 'phone') {
      pushSignal({
        lane: 'nopersist',
        titleKey: 'sigDualInviteTitle',
        detailKey: 'sigDualInviteDetail',
        detailParams: { callId: state.callId },
      });
    }
    render();
    return;
  }

  if (kind === 'call.stop_ring' || isSyncOnce) {
    const action = String(p.action || '');
    const handledBy = String(p.handledBy || '');
    const handledLabel = String(p.handledLabel || '');
    const handledDevice = parseDeviceKey(handledBy) || inferDeviceFromLabel(handledLabel);
    if (dev === 'phone') state.stats.stopRingCmds += 1;

    if (action === 'answered') {
      if (handledBy === dev) {
        state.deviceState[dev] = 'connected';
        state.deviceBanner[dev] = { key: 'bannerConnected' };
      } else {
        state.deviceState[dev] = 'stopped_other';
        state.deviceBanner[dev] = {
          key: 'bannerStoppedAnswered',
          device: handledDevice,
          deviceFallback: handledLabel,
        };
        pushSignal({
          lane: 'synconce',
          titleKey: 'sigStopRingTitle',
          titleDevice: dev,
          detailKey: 'sigStopRingAnsweredDetail',
          detailOtherDevice: handledDevice,
          detailOtherFallback: handledLabel,
        });
      }
    } else if (action === 'rejected') {
      state.deviceState[dev] = handledBy === dev ? 'idle' : 'stopped_other';
      state.deviceBanner[dev] = handledBy === dev
        ? { key: 'bannerRejectedLocal' }
        : {
            key: 'bannerStoppedRejected',
            device: handledDevice,
            deviceFallback: handledLabel,
          };
      if (handledBy !== dev) {
        pushSignal({
          lane: 'synconce',
          titleKey: 'sigStopRingTitle',
          titleDevice: dev,
          detailKey: 'sigStopRingRejectedDetail',
          detailOtherDevice: handledDevice,
          detailOtherFallback: handledLabel,
        });
      }
    } else {
      state.deviceState[dev] = 'idle';
      state.deviceBanner[dev] = { key: action === 'cancelled' ? 'bannerCancelled' : 'bannerEnded' };
    }
    void drainCmdQuietly();
    render();
    return;
  }

  if (kind === 'call.hangup') {
    state.deviceState[dev] = 'idle';
    state.deviceBanner[dev] = { key: 'bannerHungUp' };
    render();
    return;
  }

  if (kind === 'call.ice') {
    if (dev === 'phone') {
      state.stats.transientSignals += 1;
      pushSignal({
        lane: 'nopersist',
        titleKey: 'sigBobIceTitle',
        detailKey: 'sigBobIceDetail',
      });
    }
    render();
    return;
  }

  if (kind === 'call.record') {
    upsertRecord(state.bobRecords, buildCallRecord(Number(frame.messageSeq || 0), p));
    state.stats.persistedRecords = Math.max(state.stats.persistedRecords, state.bobRecords.length);
    render();
  }
}

async function drainCmdQuietly(): Promise<void> {
  if (!state.session) return;
  try {
    const res = await apiPost('/calldemo/api/call/cmd-drain', { sessionId: state.session.sessionId });
    state.stats.cmdPolluted = Boolean(res.cmdPolluted);
  } catch {}
}

async function syncRecordsFor(role: 'alice' | 'bob'): Promise<number> {
  if (!state.session) return 0;
  const res = await apiPost('/calldemo/api/call/history', { sessionId: state.session.sessionId, role });
  const records = Array.isArray(res.records) ? res.records : [];
  const target = role === 'alice' ? state.aliceRecords : state.bobRecords;
  target.length = 0;
  for (const item of records) {
    const p = (item.payload || {}) as Record<string, unknown>;
    if (p.kind === 'call.record') {
      target.unshift(buildCallRecord(Number(item.messageSeq || 0), p));
    }
  }
  state.stats.persistedRecords = Math.max(state.aliceRecords.length, state.bobRecords.length);
  render();
  return target.length;
}

async function connectTerminal(who: 'alice' | DeviceKey): Promise<void> {
  if (!state.session) return;
  if (who === 'alice') {
    state.aliceWs?.close();
    state.aliceWs = new CallWSClient({
      wsUrl: state.session.wsUrl,
      ...state.session.alice,
      onStatus: (st) => { state.wsStatus.alice = st; render(); },
      onRecv: (frame) => handleAliceRecv(frame),
    });
    await state.aliceWs.connect();
    return;
  }
  const cred = who === 'phone' ? state.session.bobPhone : state.session.bobPc;
  if (who === 'phone') state.bobPhoneWs?.close();
  else state.bobPcWs?.close();

  const client = new CallWSClient({
    wsUrl: state.session.wsUrl,
    ...cred,
    onStatus: (st) => { state.wsStatus[who] = st; render(); },
    onRecv: (frame) => handleBobDeviceRecv(who, frame),
  });
  if (who === 'phone') state.bobPhoneWs = client;
  else state.bobPcWs = client;
  await client.connect();
}

async function toggleBobDevice(dev: DeviceKey, forceOffline?: boolean): Promise<void> {
  const targetOffline = forceOffline !== undefined ? forceOffline : !state.offlineSim[dev];
  state.offlineSim[dev] = targetOffline;
  if (targetOffline) {
    if (dev === 'phone') state.bobPhoneWs?.close();
    else state.bobPcWs?.close();
    state.wsStatus[dev] = 'disconnected';
    state.deviceState[dev] = 'idle';
    state.deviceBanner[dev] = { key: 'bannerOfflineSim' };
    render();
  } else {
    await connectTerminal(dev);
    state.deviceBanner[dev] = { key: 'bannerReconnectingSync' };
    render();
    await syncRecordsFor('bob');
    await drainCmdQuietly();
    state.deviceBanner[dev] = { key: 'bannerOnlineStandby' };
    render();
  }
}

async function initiateCall(mode: CallMode): Promise<void> {
  if (!state.session) return;
  state.callMode = mode;
  const res = await apiPost('/calldemo/api/call/invite', { sessionId: state.session.sessionId, mode });
  state.callId = String(res.callId || '');
  if (!res.online) {
    state.aliceCallState = 'idle';
    stopCallTimer();
    pushSignal({
      lane: 'persist',
      titleKey: 'sigOfflineProbeTitle',
      detailKey: 'sigOfflineProbeDetail',
    });
    await syncRecordsFor('alice');
    state.guideTip = { key: 'guideBobAllOffline' };
    render();
    return;
  }
  state.aliceCallState = 'calling';
  state.answeredByDevice = '';
  state.answeredByLabel = '';
  pushSignal({
    lane: 'nopersist',
    titleKey: 'sigAliceInviteTitle',
    titleMode: mode,
    detailKey: 'sigAliceInviteDetail',
  });
  state.guideTip = { key: 'guideCallingBob' };
  render();
}

async function answerOn(dev: DeviceKey): Promise<void> {
  if (!state.session) return;
  await apiPost('/calldemo/api/call/answer', {
    sessionId: state.session.sessionId,
    callId: state.callId,
    device: dev,
  });
  const otherDev: DeviceKey = dev === 'phone' ? 'pc' : 'phone';
  state.guideTip = { key: 'guideAnswered', device: dev, otherDevice: otherDev };
  render();
  // Fire a real no_persist=1 ICE candidate exchange right after answer
  await sleep(250);
  if (state.aliceCallState === 'connected') {
    await apiPost('/calldemo/api/call/ice', {
      sessionId: state.session.sessionId,
      callId: state.callId,
      actor: 'alice',
      candidate: 'srflx 203.0.113.8:49152 udp typ host',
    });
  }
}

async function rejectOn(dev: DeviceKey): Promise<void> {
  if (!state.session) return;
  await apiPost('/calldemo/api/call/reject', {
    sessionId: state.session.sessionId,
    callId: state.callId,
    device: dev,
  });
  state.aliceCallState = 'idle';
  stopCallTimer();
  await Promise.all([syncRecordsFor('alice'), syncRecordsFor('bob')]);
  state.guideTip = { key: 'guideRejected', device: dev };
  render();
}

async function hangupCall(actor: 'alice' | 'bob'): Promise<void> {
  if (!state.session) return;
  const res = await apiPost('/calldemo/api/call/hangup', {
    sessionId: state.session.sessionId,
    callId: state.callId,
    actor,
    durationSec: state.aliceCallState === 'connected' ? Math.max(1, state.callSeconds) : 0,
  });
  state.aliceCallState = 'idle';
  stopCallTimer();
  state.deviceState.phone = 'idle';
  state.deviceState.pc = 'idle';
  state.deviceBanner.phone = { key: 'bannerEnded' };
  state.deviceBanner.pc = { key: 'bannerEnded' };
  pushSignal({
    lane: 'persist',
    titleKey: 'sigRecordPersistedTitle',
    detailKey: 'sigRecordPersistedDetail',
    detailParams: { seq: String((res.record as Record<string, unknown>)?.messageSeq || '') },
  });
  await Promise.all([syncRecordsFor('alice'), syncRecordsFor('bob'), drainCmdQuietly()]);
  state.guideTip = { key: 'guideHungUp' };
  render();
}

async function initSession(): Promise<void> {
  state.busy = true;
  stopCallTimer();
  state.aliceWs?.close();
  state.bobPhoneWs?.close();
  state.bobPcWs?.close();
  state.callId = '';
  state.aliceCallState = 'idle';
  state.answeredByDevice = '';
  state.answeredByLabel = '';
  state.callSeconds = 0;
  state.offlineSim = { phone: false, pc: false };
  state.deviceState = { phone: 'idle', pc: 'idle' };
  state.deviceBanner = { phone: { key: 'bannerStandby' }, pc: { key: 'bannerStandby' } };
  state.stats = { transientSignals: 0, stopRingCmds: 0, persistedRecords: 0, cmdPolluted: false };
  state.aliceRecords = [];
  state.bobRecords = [];
  state.signals = [];
  state.devLogs = [];
  state.guideTip = { key: 'guideInitializing' };
  render();

  try {
    const data = (await apiPost('/calldemo/api/session', {}, false)) as unknown as SessionData;
    state.session = data;
    await Promise.all([connectTerminal('alice'), connectTerminal('phone'), connectTerminal('pc')]);
    pushSignal({
      lane: 'synconce',
      titleKey: 'sigCmdBoundTitle',
      detailKey: 'sigCmdBoundDetail',
      detailParams: { channelId: data.cmdChannelId },
    });
    state.guideTip = { key: 'guideReady' };
  } catch (err) {
    state.guideTip = {
      key: 'guideInitFailed',
      params: { error: err instanceof Error ? err.message : String(err) },
    };
  } finally {
    state.busy = false;
    render();
  }
}

async function runGuide1(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  render();
  try {
    if (state.offlineSim.phone) await toggleBobDevice('phone', false);
    if (state.offlineSim.pc) await toggleBobDevice('pc', false);
    if (state.aliceCallState !== 'idle') await hangupCall('alice');
    await sleep(150);
    await initiateCall('voice');
  } catch (err) {
    state.guideTip = {
      key: 'guideInitFailed',
      params: { error: err instanceof Error ? err.message : String(err) },
    };
  } finally {
    state.busy = false;
    render();
  }
}

async function runGuide2(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  render();
  try {
    if (state.aliceCallState !== 'calling') {
      if (state.offlineSim.phone) await toggleBobDevice('phone', false);
      if (state.offlineSim.pc) await toggleBobDevice('pc', false);
      await initiateCall('voice');
      await sleep(350);
    }
    await answerOn('phone');
  } catch (err) {
    state.guideTip = {
      key: 'guideInitFailed',
      params: { error: err instanceof Error ? err.message : String(err) },
    };
  } finally {
    state.busy = false;
    render();
  }
}

async function runGuide3(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  render();
  try {
    if (state.aliceCallState === 'idle') {
      if (state.offlineSim.phone) await toggleBobDevice('phone', false);
      if (state.offlineSim.pc) await toggleBobDevice('pc', false);
      await initiateCall('voice');
      await sleep(300);
      await answerOn('phone');
      await sleep(1100);
    }
    await hangupCall('alice');
  } catch (err) {
    state.guideTip = {
      key: 'guideInitFailed',
      params: { error: err instanceof Error ? err.message : String(err) },
    };
  } finally {
    state.busy = false;
    render();
  }
}

async function runGuide4(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  render();
  try {
    if (state.aliceCallState !== 'idle') await hangupCall('alice');
    await toggleBobDevice('phone', true);
    await toggleBobDevice('pc', true);
    await sleep(250);
    await initiateCall('video');
    await sleep(450);
    await toggleBobDevice('phone', false);
    state.guideTip = { key: 'guideStep4Done' };
  } catch (err) {
    state.guideTip = {
      key: 'guideInitFailed',
      params: { error: err instanceof Error ? err.message : String(err) },
    };
  } finally {
    state.busy = false;
    render();
  }
}

function renderDeviceCard(dev: DeviceKey): string {
  const isPhone = dev === 'phone';
  const title = isPhone ? t('bobPhoneTitle') : t('bobPcTitle');
  const flagMeta = isPhone ? 'flag=0 · APP Master' : 'flag=2 · PC Master';
  const wsOnline = state.wsStatus[dev] === 'connected';
  const dState = state.deviceState[dev];
  const cardCls = !wsOnline ? 'offline' : dState === 'ringing' ? 'ringing' : dState === 'connected' ? 'connected' : dState === 'stopped_other' ? 'stopped' : '';

  let actions = '';
  if (wsOnline && dState === 'ringing') {
    actions = `
      <div class="btn-row">
        <button class="btn primary sm" data-answer="${dev}">${escapeHtml(isPhone ? t('btnAnswerPhone') : t('btnAnswerPc'))}</button>
        <button class="btn danger sm" data-reject="${dev}">${escapeHtml(t('btnReject'))}</button>
      </div>
    `;
  } else if (wsOnline && dState === 'connected') {
    actions = `
      <div class="btn-row">
        <button class="btn danger sm" data-hangup="bob">${escapeHtml(t('btnHangup'))}</button>
      </div>
    `;
  }

  return `
    <div class="device-card ${cardCls}">
      <div class="device-head">
        <div class="device-head-info">
          <div class="device-name">${escapeHtml(title)}</div>
          <div class="device-meta">${flagMeta}</div>
        </div>
        <div class="device-head-controls">
          <span class="chip ${wsOnline ? 'ok' : 'warn'}">${escapeHtml(wsOnline ? t('wsOnline') : t('wsOffline'))}</span>
          <button class="btn sm ${wsOnline ? 'warn' : 'primary'}" data-toggle-dev="${dev}">${escapeHtml(wsOnline ? t('btnSimOffline') : t('btnGoOnline'))}</button>
        </div>
      </div>
      <div class="device-status-box">${escapeHtml(formatDeviceBanner(state.deviceBanner[dev]))}</div>
      ${actions}
    </div>
  `;
}

function render(): void {
  document.title = t('pageTitle');
  const app = document.getElementById('app');
  if (!app) return;

  const existingDrawer = app.querySelector<HTMLDetailsElement>('.dev-drawer');
  if (existingDrawer) state.devDrawerOpen = existingDrawer.open;
  const signalFeedScroll = app.querySelector<HTMLElement>('.signal-feed')?.scrollTop ?? 0;
  const devLogsScroll = app.querySelector<HTMLElement>('.dev-logs')?.scrollTop ?? 0;

  const onlineCount = [state.wsStatus.alice, state.wsStatus.phone, state.wsStatus.pc].filter((s) => s === 'connected').length;
  const aliceScreenCls = state.aliceCallState === 'calling' ? 'ringing' : state.aliceCallState === 'connected' ? 'connected' : '';
  const aliceWsLabel = state.wsStatus.alice === 'connected'
    ? t('wsOnline')
    : state.wsStatus.alice === 'connecting'
      ? t('wsConnecting')
      : t('wsOffline');
  const answeredDeviceText = deviceShortLabel(
    state.answeredByDevice,
    state.answeredByLabel || t('devicePhone'),
  );

  app.innerHTML = `
    <div class="page">
      <header class="topbar">
        <div class="topbar-left">
          <a class="demo-home-link" data-demo-home href="${escapeHtml(demoHomeURL())}"><span aria-hidden="true">←</span>${escapeHtml(t('backHome'))}</a>
          ${renderLanguageSwitcherHTML('call-lang-select')}
          <div class="brand-pill">
            <span class="brand-badge">W</span>
            <span>${escapeHtml(t('brandTitle'))}</span>
          </div>
          <span class="chip ${onlineCount === 3 ? 'ok' : 'warn'}">${escapeHtml(t('chipWsOnline', { count: onlineCount }))}</span>
          <span class="chip ${state.stats.cmdPolluted ? 'danger' : 'ok'}">${escapeHtml(state.stats.cmdPolluted ? t('chipCmdPollutionYes') : t('chipCmdPollutionClean'))}</span>
        </div>
        <div class="topbar-right">
          <button class="btn" id="btn-reset">${escapeHtml(t('btnReset'))}</button>
        </div>
      </header>

      <section class="guide-bar">
        <div class="guide-tip">${escapeHtml(formatGuideTip(state.guideTip))}</div>
        <div class="guide-actions">
          <button class="guide-btn" data-guide="1" ${state.busy ? 'disabled' : ''}>${escapeHtml(t('guideBtn1'))}</button>
          <button class="guide-btn blue" data-guide="2" ${state.busy ? 'disabled' : ''}>${escapeHtml(t('guideBtn2'))}</button>
          <button class="guide-btn danger" data-guide="3" ${state.busy ? 'disabled' : ''}>${escapeHtml(t('guideBtn3'))}</button>
          <button class="guide-btn warn" data-guide="4" ${state.busy ? 'disabled' : ''}>${escapeHtml(t('guideBtn4'))}</button>
        </div>
      </section>

      <main class="stage-grid">
        <section class="panel caller">
          <div class="panel-head">
            <div class="panel-title">${escapeHtml(t('callerTitle'))}</div>
            <span class="chip ${state.wsStatus.alice === 'connected' ? 'ok' : 'warn'}">${escapeHtml(aliceWsLabel)}</span>
          </div>

          <div class="call-screen ${aliceScreenCls}">
            <div class="avatar-circle ${state.aliceCallState === 'calling' ? 'pulse' : ''}">B</div>
            <div class="call-name">${escapeHtml(t('callTargetBob'))}</div>
            ${
              state.aliceCallState === 'idle'
                ? `<div class="call-sub">${escapeHtml(t('callerIdleSub'))}</div>
                   <div class="btn-row">
                     <button class="btn primary" id="btn-call-voice" ${state.busy ? 'disabled' : ''}>${escapeHtml(t('btnVoiceCall'))}</button>
                     <button class="btn blue" id="btn-call-video" ${state.busy ? 'disabled' : ''}>${escapeHtml(t('btnVideoCall'))}</button>
                   </div>`
                : state.aliceCallState === 'calling'
                  ? `<div class="call-sub">${escapeHtml(t('callerCallingSub', { mode: modeShortLabel(state.callMode) }))}</div>
                     <div class="btn-row">
                       <button class="btn danger" data-hangup="alice">${escapeHtml(t('btnCancelCall'))}</button>
                     </div>`
                  : `<div class="call-sub">${escapeHtml(t('callerConnectedSub', { device: answeredDeviceText }))}</div>
                     <div class="call-timer">${formatTimer(state.callSeconds)}</div>
                     <div class="wave-bars"><span></span><span></span><span></span><span></span><span></span></div>
                     <div class="btn-row">
                       <button class="btn blue sm" id="btn-send-ice">${escapeHtml(t('btnSendIce'))}</button>
                       <button class="btn danger" data-hangup="alice">${escapeHtml(t('btnHangupEmoji'))}</button>
                     </div>`
            }
          </div>

          <div class="records-box">
            <div class="records-title">
              <span>${escapeHtml(t('aliceRecordsTitle'))}</span>
              <span>${escapeHtml(t('recordCount', { count: state.aliceRecords.length }))}</span>
            </div>
            ${
              state.aliceRecords.length === 0
                ? `<div class="device-meta">${escapeHtml(t('aliceRecordsEmpty'))}</div>`
                : state.aliceRecords.map((r) => `<div class="record-item"><span class="record-summary">${escapeHtml(formatCallRecord(r))}</span><span class="device-meta record-seq">seq #${r.seq}</span></div>`).join('')
            }
          </div>
        </section>

        <section class="panel bus">
          <div class="panel-head">
            <div class="panel-title">${escapeHtml(t('busTitle'))}</div>
            <span class="chip blue">${escapeHtml(t('busBadge'))}</span>
          </div>

          <div class="bus-metrics">
            <div class="bus-kpi">
              <div class="bus-kpi-val warn">${state.stats.transientSignals}</div>
              <div class="bus-kpi-lbl">${escapeHtml(t('kpiTransient'))}</div>
            </div>
            <div class="bus-kpi">
              <div class="bus-kpi-val blue">${state.stats.stopRingCmds}</div>
              <div class="bus-kpi-lbl">${escapeHtml(t('kpiStopRing'))}</div>
            </div>
            <div class="bus-kpi">
              <div class="bus-kpi-val accent">${state.stats.persistedRecords}</div>
              <div class="bus-kpi-lbl">${escapeHtml(t('kpiPersisted'))}</div>
            </div>
          </div>

          <div class="lane-legend">
            <div class="lane-item"><span class="tag nopersist">no_persist=1</span><span class="lane-text">${escapeHtml(t('laneNoPersistDesc'))}</span></div>
            <div class="lane-item"><span class="tag synconce">sync_once=1</span><span class="lane-text">${escapeHtml(t('laneSyncOnceDesc'))}</span></div>
            <div class="lane-item"><span class="tag persist">ChannelType=1</span><span class="lane-text">${escapeHtml(t('lanePersistDesc'))}</span></div>
          </div>

          <div class="signal-feed">
            ${
              state.signals.length === 0
                ? `<div class="device-meta">${escapeHtml(t('signalFeedEmpty'))}</div>`
                : state.signals
                    .map((s) => {
                      const text = formatSignal(s);
                      return `
                  <div class="signal-item">
                    <div class="signal-top">
                      <span class="signal-title"><span class="tag ${s.lane}">${s.lane === 'nopersist' ? 'no_persist' : s.lane === 'synconce' ? 'sync_once' : 'persist'}</span> <strong>${escapeHtml(text.title)}</strong></span>
                      <span class="device-meta signal-time">${s.time}</span>
                    </div>
                    <div class="signal-desc">${escapeHtml(text.detail)}</div>
                  </div>`;
                    })
                    .join('')
            }
          </div>
        </section>

        <section class="panel callee">
          <div class="panel-head">
            <div class="panel-title">${escapeHtml(t('calleeTitle'))}</div>
            <span class="chip ok">${escapeHtml(t('calleeBadge'))}</span>
          </div>

          ${renderDeviceCard('phone')}
          ${renderDeviceCard('pc')}

          <div class="records-box">
            <div class="records-title">
              <span>${escapeHtml(t('bobRecordsTitle'))}</span>
              <span>${escapeHtml(t('recordCount', { count: state.bobRecords.length }))}</span>
            </div>
            ${
              state.bobRecords.length === 0
                ? `<div class="device-meta">${escapeHtml(t('bobRecordsEmpty'))}</div>`
                : state.bobRecords.map((r) => `<div class="record-item"><span class="record-summary">${escapeHtml(formatCallRecord(r))}</span><span class="device-meta record-seq">seq #${r.seq}</span></div>`).join('')
            }
          </div>
        </section>
      </main>

      <details class="dev-drawer"${state.devDrawerOpen ? ' open' : ''}>
        <summary>
          <span class="dev-summary-text">${escapeHtml(t('devDrawerSummary'))}</span>
          <span class="chip">${escapeHtml(t('devLogCount', { count: state.devLogs.length }))}</span>
        </summary>
        <div class="dev-logs">
          ${state.devLogs
            .map((l) => {
              const text = formatSignal(l);
              return `<div class="dev-row"><span class="dev-row-text">[${l.lane}] ${escapeHtml(text.title)} — ${escapeHtml(text.detail)}</span><span class="dev-row-time">${l.time}</span></div>`;
            })
            .join('')}
        </div>
      </details>
    </div>
  `;

  bindLanguageSwitcher(app);

  const nextSignalFeed = app.querySelector<HTMLElement>('.signal-feed');
  if (nextSignalFeed) nextSignalFeed.scrollTop = signalFeedScroll;
  const nextDevLogs = app.querySelector<HTMLElement>('.dev-logs');
  if (nextDevLogs) nextDevLogs.scrollTop = devLogsScroll;
  app.querySelector<HTMLDetailsElement>('.dev-drawer')?.addEventListener('toggle', (ev) => {
    state.devDrawerOpen = (ev.currentTarget as HTMLDetailsElement).open;
  });

  document.getElementById('btn-reset')?.addEventListener('click', () => void initSession());
  document.getElementById('btn-call-voice')?.addEventListener('click', () => void initiateCall('voice'));
  document.getElementById('btn-call-video')?.addEventListener('click', () => void initiateCall('video'));
  document.getElementById('btn-send-ice')?.addEventListener('click', () => {
    if (!state.session) return;
    void apiPost('/calldemo/api/call/ice', {
      sessionId: state.session.sessionId,
      callId: state.callId,
      actor: 'alice',
      candidate: `relay 198.51.100.${Math.floor(Math.random() * 200) + 10}:3478 udp`,
    });
  });

  document.querySelector('[data-guide="1"]')?.addEventListener('click', () => void runGuide1());
  document.querySelector('[data-guide="2"]')?.addEventListener('click', () => void runGuide2());
  document.querySelector('[data-guide="3"]')?.addEventListener('click', () => void runGuide3());
  document.querySelector('[data-guide="4"]')?.addEventListener('click', () => void runGuide4());

  for (const el of document.querySelectorAll<HTMLButtonElement>('[data-answer]')) {
    el.addEventListener('click', () => void answerOn(el.getAttribute('data-answer') as DeviceKey));
  }
  for (const el of document.querySelectorAll<HTMLButtonElement>('[data-reject]')) {
    el.addEventListener('click', () => void rejectOn(el.getAttribute('data-reject') as DeviceKey));
  }
  for (const el of document.querySelectorAll<HTMLButtonElement>('[data-hangup]')) {
    el.addEventListener('click', () => void hangupCall(el.getAttribute('data-hangup') as 'alice' | 'bob'));
  }
  for (const el of document.querySelectorAll<HTMLButtonElement>('[data-toggle-dev]')) {
    el.addEventListener('click', () => void toggleBobDevice(el.getAttribute('data-toggle-dev') as DeviceKey));
  }
}

onDemoLocaleChange(() => {
  render();
});

void initSession();
