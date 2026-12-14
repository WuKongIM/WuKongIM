import '../../shared/home.css';
import { demoHomeURL } from '../../shared/home';
import './style.css';
import { CallWSClient, decodePayloadJSON, headerFlag, type RecvFrame } from './wsClient';

type DeviceKey = 'phone' | 'pc';
type DeviceCallState = 'idle' | 'ringing' | 'connected' | 'stopped_other';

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

interface SignalEntry {
  time: string;
  lane: 'nopersist' | 'synconce' | 'persist';
  title: string;
  detail: string;
}

interface CallRecord {
  seq: number;
  summary: string;
  outcome: string;
}

const state = {
  session: null as SessionData | null,
  busy: false,
  guideTip: '点击下方 ①–④ 一键演练，或直接点击左侧「发起语音通话」，观察 Bob 手机与电脑双端同振、一端接听另一端瞬间止振！',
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
  callMode: 'voice' as 'voice' | 'video',
  aliceCallState: 'idle' as 'idle' | 'calling' | 'connected',
  answeredByLabel: '',
  callSeconds: 0,
  deviceState: {
    phone: 'idle' as DeviceCallState,
    pc: 'idle' as DeviceCallState,
  },
  deviceBanner: {
    phone: '待机监听来电信令',
    pc: '待机监听来电信令',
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
  devLogs: [] as { time: string; text: string }[],
};

let callTimerId: number | null = null;

function nowTime(): string {
  return new Date().toTimeString().slice(0, 8);
}

function escapeHtml(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}

function formatTimer(sec: number): string {
  const m = String(Math.floor(sec / 60)).padStart(2, '0');
  const s = String(sec % 60).padStart(2, '0');
  return `${m}:${s}`;
}

function sleep(ms: number): Promise<void> {
  return new Promise((r) => window.setTimeout(r, ms));
}

function pushSignal(lane: SignalEntry['lane'], title: string, detail: string): void {
  state.signals.unshift({ time: nowTime(), lane, title, detail });
  if (state.signals.length > 30) state.signals.length = 30;
  state.devLogs.unshift({ time: nowTime(), text: `[${lane}] ${title} — ${detail}` });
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
  const headers: Record<string, string> = { 'Content-Type': 'application/json' };
  if (includeToken && state.session) {
    headers['X-WK-Demo-Token'] = state.session.sessionToken;
  }
  const res = await fetch(path, {
    method: 'POST',
    headers,
    body: JSON.stringify(body),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(String(data.error || `HTTP ${res.status}`));
  return data;
}

function upsertRecord(list: CallRecord[], seq: number, summary: string, outcome: string): void {
  if (seq > 0 && list.some((r) => r.seq === seq)) return;
  list.unshift({ seq, summary, outcome });
  if (list.length > 10) list.length = 10;
}

function handleAliceRecv(frame: RecvFrame): void {
  const p = decodePayloadJSON(frame.payload);
  const kind = String(p.kind || '');
  if (kind === 'call.accept') {
    state.stats.transientSignals += 1;
    state.aliceCallState = 'connected';
    state.answeredByLabel = String(p.answeredLabel || '对方');
    startCallTimer();
    pushSignal('nopersist', `Alice 收到 call.accept`, `对方已在${state.answeredByLabel}接听（no_persist=1）`);
    render();
  } else if (kind === 'call.reject') {
    state.stats.transientSignals += 1;
    state.aliceCallState = 'idle';
    stopCallTimer();
    pushSignal('nopersist', `Alice 收到 call.reject`, `对方在${String(p.rejectedLabel || '终端')}拒接`);
    render();
  } else if (kind === 'call.hangup') {
    state.stats.transientSignals += 1;
    state.aliceCallState = 'idle';
    stopCallTimer();
    pushSignal('nopersist', `Alice 收到 call.hangup`, `通话结束信号（no_persist=1）`);
    render();
  } else if (kind === 'call.ice') {
    state.stats.transientSignals += 1;
    pushSignal('nopersist', `Alice 收到 call.ice`, `ICE Candidate: ${String(p.candidate || '')}`);
    render();
  } else if (kind === 'call.record') {
    upsertRecord(state.aliceRecords, Number(frame.messageSeq || 0), String(p.content || '通话记录'), String(p.outcome || ''));
    state.stats.persistedRecords = Math.max(state.stats.persistedRecords, state.aliceRecords.length);
    render();
  }
}

function handleBobDeviceRecv(dev: DeviceKey, frame: RecvFrame): void {
  const p = decodePayloadJSON(frame.payload);
  const kind = String(p.kind || '');
  const isSyncOnce = headerFlag(frame.header, 'syncOnce', 'sync_once');
  const devName = dev === 'phone' ? 'Bob 手机端' : 'Bob 电脑端';

  if (kind === 'call.invite') {
    state.stats.transientSignals += 1;
    state.callId = String(p.callId || state.callId);
    state.callMode = p.mode === 'video' ? 'video' : 'voice';
    state.deviceState[dev] = 'ringing';
    state.deviceBanner[dev] = `🔔 Alice 发起${state.callMode === 'video' ? '视频' : '语音'}来电，正在振铃…`;
    if (dev === 'phone') {
      pushSignal('nopersist', `双端收到 call.invite`, `callId=${state.callId} · 手机端 & 电脑端同步振铃（no_persist=1）`);
    }
    render();
    return;
  }

  if (kind === 'call.stop_ring' || isSyncOnce) {
    const action = String(p.action || '');
    const handledBy = String(p.handledBy || '');
    const handledLabel = String(p.handledLabel || '');
    if (dev === 'phone') state.stats.stopRingCmds += 1;

    if (action === 'answered') {
      if (handledBy === dev) {
        state.deviceState[dev] = 'connected';
        state.deviceBanner[dev] = `🟢 本端已接听，正在与 Alice 通话中`;
      } else {
        state.deviceState[dev] = 'stopped_other';
        state.deviceBanner[dev] = `✓ 已在${handledLabel}接听，本端自动止振（sync_once=1）`;
        pushSignal('synconce', `${devName}收到止振指令`, `call.stop_ring (sync_once=1) -> 已在${handledLabel}接听，立即停响`);
      }
    } else if (action === 'rejected') {
      state.deviceState[dev] = handledBy === dev ? 'idle' : 'stopped_other';
      state.deviceBanner[dev] = handledBy === dev ? '已拒接来电' : `✓ 已在${handledLabel}拒接，本端自动止振`;
      if (handledBy !== dev) {
        pushSignal('synconce', `${devName}收到止振指令`, `call.stop_ring (sync_once=1) -> 已在${handledLabel}拒接`);
      }
    } else {
      state.deviceState[dev] = 'idle';
      state.deviceBanner[dev] = action === 'cancelled' ? '主叫已取消呼叫' : '通话已结束，待机中';
    }
    void drainCmdQuietly();
    render();
    return;
  }

  if (kind === 'call.hangup') {
    state.deviceState[dev] = 'idle';
    state.deviceBanner[dev] = '通话已挂断，待机中';
    render();
    return;
  }

  if (kind === 'call.ice') {
    if (dev === 'phone') {
      state.stats.transientSignals += 1;
      pushSignal('nopersist', `Bob 收到 call.ice`, `实时媒体协商脉冲（0 落盘）`);
    }
    render();
    return;
  }

  if (kind === 'call.record') {
    upsertRecord(state.bobRecords, Number(frame.messageSeq || 0), String(p.content || '通话记录'), String(p.outcome || ''));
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
      target.unshift({
        seq: Number(item.messageSeq || 0),
        summary: String(p.content || '通话记录'),
        outcome: String(p.outcome || ''),
      });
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
    state.deviceBanner[dev] = '当前已模拟离线（收不到振铃）';
    render();
  } else {
    await connectTerminal(dev);
    state.deviceBanner[dev] = '已重新上线，自动拉取未接通话记录…';
    await syncRecordsFor('bob');
    await drainCmdQuietly();
    state.deviceBanner[dev] = '在线待机监听来电信令';
    render();
  }
}

async function initiateCall(mode: 'voice' | 'video'): Promise<void> {
  if (!state.session) return;
  state.callMode = mode;
  const res = await apiPost('/calldemo/api/call/invite', { sessionId: state.session.sessionId, mode });
  state.callId = String(res.callId || '');
  if (!res.online) {
    state.aliceCallState = 'idle';
    stopCallTimer();
    pushSignal('persist', `/user/onlinestatus 检测到 Bob 离线`, `立即返回未接来电并写入持久通话记录`);
    await syncRecordsFor('alice');
    state.guideTip = 'Bob 当前所有终端均离线：内核 /user/onlinestatus 立即探测到离线状态并写入「未接来电」持久记录！';
    render();
    return;
  }
  state.aliceCallState = 'calling';
  state.answeredByLabel = '';
  pushSignal('nopersist', `Alice 发起${mode === 'video' ? '视频' : '语音'}呼叫`, `/user/onlinestatus=1（在线）-> 发送 call.invite (no_persist=1)`);
  state.guideTip = '正在呼叫 Bob：请看右侧📱手机端与💻电脑端同时振铃！点击任意一端「接听」，观察另一端瞬间止振。';
  render();
}

async function answerOn(dev: DeviceKey): Promise<void> {
  if (!state.session) return;
  const res = await apiPost('/calldemo/api/call/answer', {
    sessionId: state.session.sessionId,
    callId: state.callId,
    device: dev,
  });
  const devLabel = String(res.deviceLabel || (dev === 'phone' ? '手机端' : '电脑端'));
  const otherLabel = dev === 'phone' ? '电脑端' : '手机端';
  state.guideTip = `Bob 已在${devLabel}接听！内核同步推送 sync_once=1 止振指令，${otherLabel}瞬间停响，双方进入通话！`;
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
  state.guideTip = `Bob 在${dev === 'phone' ? '手机端' : '电脑端'}拒接了来电：另一端同步止振，并写入持久拒接记录。`;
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
  state.deviceBanner.phone = '通话已结束，待机中';
  state.deviceBanner.pc = '通话已结束，待机中';
  pushSignal('persist', `写入持久通话记录卡片`, `channel_type=1 · message_seq=#${String((res.record as Record<string, unknown>)?.messageSeq || '')}`);
  await Promise.all([syncRecordsFor('alice'), syncRecordsFor('bob'), drainCmdQuietly()]);
  state.guideTip = '通话已挂断：瞬态呼叫信令零污染历史，最终通话时长卡片已持久化到双方单聊记录！';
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
  state.callSeconds = 0;
  state.offlineSim = { phone: false, pc: false };
  state.deviceState = { phone: 'idle', pc: 'idle' };
  state.deviceBanner = { phone: '待机监听来电信令', pc: '待机监听来电信令' };
  state.stats = { transientSignals: 0, stopRingCmds: 0, persistedRecords: 0, cmdPolluted: false };
  state.aliceRecords = [];
  state.bobRecords = [];
  state.signals = [];
  state.devLogs = [];
  state.guideTip = '正在初始化主叫 Alice 与被叫 Bob 双端（手机 + 电脑）WebSocket 及 CMD 止振通道…';
  render();

  try {
    const data = (await apiPost('/calldemo/api/session', {}, false)) as unknown as SessionData;
    state.session = data;
    await Promise.all([connectTerminal('alice'), connectTerminal('phone'), connectTerminal('pc')]);
    pushSignal('synconce', '已绑定跨端止振通道', `System UID + /message/cmd/bind (${data.cmdChannelId})`);
    state.guideTip = '3 个真实终端已在线待机！点击上方 ① 发起通话，体验手机与电脑双端同振与跨端瞬间止振。';
  } catch (err) {
    state.guideTip = `初始化失败：${err instanceof Error ? err.message : String(err)}`;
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
    state.guideTip = '演练 ④ 完成：Bob 全端离线时 /user/onlinestatus 立即拦截并落盘「未接视频通话」，手机重新上线后自动通过 /channel/messagesync 拉取到未接卡片！';
  } finally {
    state.busy = false;
    render();
  }
}

function renderDeviceCard(dev: DeviceKey): string {
  const isPhone = dev === 'phone';
  const title = isPhone ? '📱 Bob 手机端' : '💻 Bob 电脑端';
  const flagMeta = isPhone ? 'flag=0 · APP Master' : 'flag=2 · PC Master';
  const wsOnline = state.wsStatus[dev] === 'connected';
  const dState = state.deviceState[dev];
  const cardCls = !wsOnline ? 'offline' : dState === 'ringing' ? 'ringing' : dState === 'connected' ? 'connected' : dState === 'stopped_other' ? 'stopped' : '';

  let actions = '';
  if (wsOnline && dState === 'ringing') {
    actions = `
      <div class="btn-row">
        <button class="btn primary sm" data-answer="${dev}">✓ ${isPhone ? '手机' : '电脑'}接听</button>
        <button class="btn danger sm" data-reject="${dev}">✕ 拒接</button>
      </div>
    `;
  } else if (wsOnline && dState === 'connected') {
    actions = `
      <div class="btn-row">
        <button class="btn danger sm" data-hangup="bob">挂断通话</button>
      </div>
    `;
  }

  return `
    <div class="device-card ${cardCls}">
      <div class="device-head">
        <div>
          <div class="device-name">${title}</div>
          <div class="device-meta">${flagMeta}</div>
        </div>
        <div style="display:flex;align-items:center;gap:6px">
          <span class="chip ${wsOnline ? 'ok' : 'warn'}">${wsOnline ? 'WS 在线 ●' : '离线'}</span>
          <button class="btn sm ${wsOnline ? 'warn' : 'primary'}" data-toggle-dev="${dev}">${wsOnline ? '模拟离线' : '上线'}</button>
        </div>
      </div>
      <div class="device-status-box">${escapeHtml(state.deviceBanner[dev])}</div>
      ${actions}
    </div>
  `;
}

function render(): void {
  const app = document.getElementById('app');
  if (!app) return;

  const onlineCount = [state.wsStatus.alice, state.wsStatus.phone, state.wsStatus.pc].filter((s) => s === 'connected').length;
  const aliceScreenCls = state.aliceCallState === 'calling' ? 'ringing' : state.aliceCallState === 'connected' ? 'connected' : '';

  app.innerHTML = `
    <div class="page">
      <header class="topbar">
        <div class="topbar-left">
          <a class="demo-home-link" href="${demoHomeURL()}"><span>←</span>返回首页</a>
          <div class="brand-pill">
            <span class="brand-badge">W</span>
            <span>音视频呼叫信令台</span>
          </div>
          <span class="chip ${onlineCount === 3 ? 'ok' : 'warn'}">${onlineCount}/3 终端 WS 在线</span>
          <span class="chip ${state.stats.cmdPolluted ? 'danger' : 'ok'}">会话列表 CMD 污染: ${state.stats.cmdPolluted ? '有' : '0 ✓'}</span>
        </div>
        <div class="topbar-right">
          <button class="btn" id="btn-reset">重置演示</button>
        </div>
      </header>

      <section class="guide-bar">
        <div class="guide-tip">${escapeHtml(state.guideTip)}</div>
        <div class="guide-actions">
          <button class="guide-btn" data-guide="1" ${state.busy ? 'disabled' : ''}>① 发起语音呼叫（看双端同振）</button>
          <button class="guide-btn blue" data-guide="2" ${state.busy ? 'disabled' : ''}>② 手机接听（看电脑瞬间止振！）</button>
          <button class="guide-btn danger" data-guide="3" ${state.busy ? 'disabled' : ''}>③ 挂断并写入持久通话记录</button>
          <button class="guide-btn warn" data-guide="4" ${state.busy ? 'disabled' : ''}>④ 模拟 Bob 全端离线 → 未接来电 + 重连补齐</button>
        </div>
      </section>

      <main class="stage-grid">
        <section class="panel caller">
          <div class="panel-head">
            <div class="panel-title">📞 主叫方 Alice</div>
            <span class="chip ${state.wsStatus.alice === 'connected' ? 'ok' : 'warn'}">${state.wsStatus.alice === 'connected' ? 'WS 在线 ●' : '连接中'}</span>
          </div>

          <div class="call-screen ${aliceScreenCls}">
            <div class="avatar-circle ${state.aliceCallState === 'calling' ? 'pulse' : ''}">B</div>
            <div class="call-name">呼叫对象：Bob</div>
            ${
              state.aliceCallState === 'idle'
                ? `<div class="call-sub">选择语音或视频通话，自动经 /user/onlinestatus 探测后振铃</div>
                   <div class="btn-row">
                     <button class="btn primary" id="btn-call-voice" ${state.busy ? 'disabled' : ''}>📞 语音通话</button>
                     <button class="btn blue" id="btn-call-video" ${state.busy ? 'disabled' : ''}>🎥 视频通话</button>
                   </div>`
                : state.aliceCallState === 'calling'
                  ? `<div class="call-sub">正在等待 Bob 接听（${state.callMode === 'video' ? '视频' : '语音'}呼叫中…）</div>
                     <div class="btn-row">
                       <button class="btn danger" data-hangup="alice">取消呼叫</button>
                     </div>`
                  : `<div class="call-sub">已接通（对方设备：${escapeHtml(state.answeredByLabel || '手机端')}）</div>
                     <div class="call-timer">${formatTimer(state.callSeconds)}</div>
                     <div class="wave-bars"><span></span><span></span><span></span><span></span><span></span></div>
                     <div class="btn-row">
                       <button class="btn blue sm" id="btn-send-ice">发送 ICE 信令脉冲</button>
                       <button class="btn danger" data-hangup="alice">🔴 挂断通话</button>
                     </div>`
            }
          </div>

          <div class="records-box">
            <div class="records-title">
              <span>持久通话记录（ChannelType=1）</span>
              <span>${state.aliceRecords.length} 条</span>
            </div>
            ${
              state.aliceRecords.length === 0
                ? `<div class="device-meta">挂断或对方离线后自动写入持久通话卡片</div>`
                : state.aliceRecords.map((r) => `<div class="record-item"><span>${escapeHtml(r.summary)}</span><span class="device-meta">seq #${r.seq}</span></div>`).join('')
            }
          </div>
        </section>

        <section class="panel bus">
          <div class="panel-head">
            <div class="panel-title">⚡ WuKongIM 三轨呼叫信令总线</div>
            <span class="chip blue">真实内核</span>
          </div>

          <div class="bus-metrics">
            <div class="bus-kpi">
              <div class="bus-kpi-val warn">${state.stats.transientSignals}</div>
              <div class="bus-kpi-lbl">瞬态信令</div>
            </div>
            <div class="bus-kpi">
              <div class="bus-kpi-val blue">${state.stats.stopRingCmds}</div>
              <div class="bus-kpi-lbl">止振 CMD</div>
            </div>
            <div class="bus-kpi">
              <div class="bus-kpi-val accent">${state.stats.persistedRecords}</div>
              <div class="bus-kpi-lbl">持久记录</div>
            </div>
          </div>

          <div class="lane-legend">
            <div class="lane-item"><span class="tag nopersist">no_persist=1</span><span>振铃 / 接听 / ICE / 挂断，零落盘毫秒推送</span></div>
            <div class="lane-item"><span class="tag synconce">sync_once=1</span><span>跨端止振 CMD，不进聊天列表与未读红点</span></div>
            <div class="lane-item"><span class="tag persist">ChannelType=1</span><span>挂断/未接通话记录卡片持久化，支持离线补齐</span></div>
          </div>

          <div class="signal-feed">
            ${
              state.signals.length === 0
                ? `<div class="device-meta">等待发起呼叫，实时展示每一帧信令流向…</div>`
                : state.signals
                    .map(
                      (s) => `
                  <div class="signal-item">
                    <div class="signal-top">
                      <span><span class="tag ${s.lane}">${s.lane === 'nopersist' ? 'no_persist' : s.lane === 'synconce' ? 'sync_once' : 'persist'}</span> <strong>${escapeHtml(s.title)}</strong></span>
                      <span class="device-meta">${s.time}</span>
                    </div>
                    <div class="signal-desc">${escapeHtml(s.detail)}</div>
                  </div>`,
                    )
                    .join('')
            }
          </div>
        </section>

        <section class="panel callee">
          <div class="panel-head">
            <div class="panel-title">📲 被叫方 Bob（双端同振对比）</div>
            <span class="chip ok">跨平台共存</span>
          </div>

          ${renderDeviceCard('phone')}
          ${renderDeviceCard('pc')}

          <div class="records-box">
            <div class="records-title">
              <span>Bob 持久通话记录（含离线重连补齐）</span>
              <span>${state.bobRecords.length} 条</span>
            </div>
            ${
              state.bobRecords.length === 0
                ? `<div class="device-meta">离线未接或通话结束后将在此同步</div>`
                : state.bobRecords.map((r) => `<div class="record-item"><span>${escapeHtml(r.summary)}</span><span class="device-meta">seq #${r.seq}</span></div>`).join('')
            }
          </div>
        </section>
      </main>

      <details class="dev-drawer">
        <summary>
          <span>🛠️ 开发者视角 · /user/onlinestatus、no_persist=1 呼叫信令与 sync_once=1 跨端止振实录（点击展开）</span>
          <span class="chip">${state.devLogs.length} 条记录</span>
        </summary>
        <div class="dev-logs">
          ${state.devLogs.map((l) => `<div class="dev-row"><span>${escapeHtml(l.text)}</span><span style="color:var(--muted);flex-shrink:0">${l.time}</span></div>`).join('')}
        </div>
      </details>
    </div>
  `;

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

void initSession();
