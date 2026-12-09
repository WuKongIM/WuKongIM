/// <reference types="vite/client" />
import '../../shared/home.css';
import './style.css';
import { demoHomeURL } from '../../shared/home';
import {
  AgentRoutingWire,
  BrowserSwarmWS,
  decodeMessageText,
  encodeThreadChannelId,
  RecvFrame,
  StreamEventFrame,
} from './wsClient';

interface SessionInfo {
  session_id: string;
  channel_id: string;
  channel_type: number;
  ws_url: string;
  human_uid: string;
  human_token: string;
  uids: { human: string; coord: string; coder: string; reviewer: string; audit: string };
  labels: Record<string, string>;
}

interface MemberRow {
  uid: string;
  key: string;
  label: string;
  actor_kind: string;
  wake_mode: string;
  read_only: boolean;
  attr_version: number;
  telemetry?: {
    connected: boolean;
    recvCount: number;
    streamEventCount: number;
    lastHopDepth: number;
    lastTraceId: string;
  };
}

interface AuditEntry {
  id: string;
  ts: number;
  kind: string;
  text: string;
}

interface ThreadSummary {
  root_message_id: string;
  thread_channel_id: string;
  reply_count: number;
}

interface TimelineMsg {
  key: string;
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  fromUid: string;
  text: string;
  streaming: boolean;
  agentRouting?: AgentRoutingWire;
  channelId: string;
  channelType: number;
}

function defaultBackendOrigin(): string {
  const meta = document.querySelector<HTMLMetaElement>('meta[name="wk-swarm-backend"]')?.content?.trim();
  if (meta === 'same-origin') return window.location.origin;
  if (meta && /^https?:\/\//.test(meta)) return meta.replace(/\/+$/, '');
  return 'http://127.0.0.1:5181';
}

const appEl = document.getElementById('app')!;
let backendOrigin = defaultBackendOrigin();
let session: SessionInfo | null = null;
let wsClient: BrowserSwarmWS | null = null;
let sse: EventSource | null = null;
let wsStatus: 'idle' | 'connecting' | 'connected' | 'disconnected' = 'idle';
let errorBanner = '';

let policy = { max_consecutive_agent_turns: 4, max_hop_depth: 6 };
let members: MemberRow[] = [];
let auditLog: AuditEntry[] = [];
let loopFrozen: { rejectedBy: string; reasonCode: number; traceId: string } | null = null;
let threadSummaries = new Map<string, ThreadSummary>();

let mainMessages: TimelineMsg[] = [];
let threadMessages = new Map<string, TimelineMsg[]>();
let activeThreadRootId: string | null = null;
let selectedTargets = new Set<string>();
let wakeAllFlag = false;
let draftMain = '';
let draftThread = '';

function esc(value: string): string {
  return value.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

function senderLabel(uid: string): string {
  if (!session) return uid;
  return session.labels[uid] || uid;
}

function shortKey(uid: string): string {
  if (!session) return uid;
  for (const [k, v] of Object.entries(session.uids)) {
    if (v === uid) return k;
  }
  return uid;
}

async function apiFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(backendOrigin + path, init);
  const text = await res.text();
  let json: unknown = null;
  try { json = text ? JSON.parse(text) : null; } catch {}
  if (!res.ok) {
    const errObj = json as { error?: string } | null;
    throw new Error(errObj?.error || `HTTP ${res.status}`);
  }
  return json as T;
}

async function refreshState(): Promise<void> {
  if (!session) return;
  try {
    const state = await apiFetch<{
      policy: { max_consecutive_agent_turns: number; max_hop_depth: number };
      members: MemberRow[];
      loop_frozen: typeof loopFrozen;
      audit_log: AuditEntry[];
      thread_summaries: ThreadSummary[];
    }>(`/swarmdemo/api/sessions/${encodeURIComponent(session.session_id)}/state`);
    policy = state.policy || policy;
    members = state.members || [];
    loopFrozen = state.loop_frozen || null;
    auditLog = state.audit_log || [];
    threadSummaries = new Map((state.thread_summaries || []).map((s) => [s.root_message_id, s]));
    render();
  } catch (err) {
    errorBanner = err instanceof Error ? err.message : String(err);
    render();
  }
}

async function startDemo(): Promise<void> {
  errorBanner = '';
  stopSession();
  try {
    const info = await apiFetch<SessionInfo>('/swarmdemo/api/sessions', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: '{}',
    });
    session = info;
    mainMessages = [];
    threadMessages = new Map();
    activeThreadRootId = null;
    loopFrozen = null;
    render();

    wsClient = new BrowserSwarmWS({
      wsUrl: info.ws_url,
      uid: info.human_uid,
      token: info.human_token,
      onStatus: (st) => {
        wsStatus = st;
        render();
      },
      onRecv: (frame) => handleRecv(frame),
      onEvent: (ev) => handleStreamEvent(ev),
    });
    await wsClient.connect();

    sse = new EventSource(`${backendOrigin}/swarmdemo/api/sessions/${encodeURIComponent(info.session_id)}/telemetry`);
    sse.addEventListener('snapshot', (ev) => {
      try {
        const snap = JSON.parse((ev as MessageEvent).data);
        if (Array.isArray(snap.audit_log)) auditLog = snap.audit_log;
        loopFrozen = snap.loop_frozen || null;
        if (Array.isArray(snap.telemetry) && members.length > 0) {
          type TelemetryWire = NonNullable<MemberRow['telemetry']> & { uid: string };
          const byUid = new Map<string, MemberRow['telemetry']>(
            (snap.telemetry as TelemetryWire[]).map((t) => [t.uid, t]),
          );
          members = members.map((m) => ({ ...m, telemetry: byUid.get(m.uid) || m.telemetry }));
        }
        render();
      } catch {}
    });

    await refreshState();
  } catch (err) {
    errorBanner = `启动 Swarm 演示失败：${err instanceof Error ? err.message : String(err)}`;
    render();
  }
}

function stopSession(): void {
  if (sse) { sse.close(); sse = null; }
  if (wsClient) { wsClient.close(); wsClient = null; }
  if (session) {
    const sid = session.session_id;
    void fetch(`${backendOrigin}/swarmdemo/api/sessions/${encodeURIComponent(sid)}`, { method: 'DELETE' }).catch(() => {});
  }
  session = null;
  wsStatus = 'idle';
}

function upsertTimeline(list: TimelineMsg[], next: TimelineMsg): void {
  const idx = list.findIndex((m) => (next.clientMsgNo && m.clientMsgNo === next.clientMsgNo) || (next.messageId && m.messageId === next.messageId));
  if (idx >= 0) {
    const existing = list[idx];
    list[idx] = {
      ...existing,
      ...next,
      text: next.text || existing.text,
      streaming: next.streaming ? existing.streaming : false,
      agentRouting: next.agentRouting || existing.agentRouting,
    };
  } else {
    list.push(next);
    list.sort((a, b) => a.messageSeq - b.messageSeq);
  }
}

function handleRecv(frame: RecvFrame): void {
  if (!session) return;
  const text = decodeMessageText(frame.payload);
  const item: TimelineMsg = {
    key: frame.clientMsgNo || frame.messageId,
    messageId: String(frame.messageId || ''),
    messageSeq: Number(frame.messageSeq || 0),
    clientMsgNo: frame.clientMsgNo || '',
    fromUid: frame.fromUid,
    text,
    streaming: text === '' && frame.fromUid !== session.human_uid,
    agentRouting: frame.agentRouting,
    channelId: frame.channelId,
    channelType: frame.channelType,
  };
  if (frame.channelType === 13 && frame.channelId.startsWith('t1/12/')) {
    const list = threadMessages.get(frame.channelId) || [];
    upsertTimeline(list, item);
    threadMessages.set(frame.channelId, list);
    void refreshState();
  } else {
    upsertTimeline(mainMessages, item);
  }
  render();
}

function handleStreamEvent(ev: StreamEventFrame): void {
  if (!session || !ev.data) return;
  const cmn = String(ev.data.client_msg_no || '');
  const evType = String(ev.data.event_type || ev.type || '');
  if (!cmn) return;

  const chId = String(ev.data.channel_id || session.channel_id);
  const chType = Number(ev.data.channel_type || 12);
  const list = chType === 13 ? (threadMessages.get(chId) || []) : mainMessages;
  let target = list.find((m) => m.clientMsgNo === cmn);
  if (!target) {
    target = {
      key: cmn,
      messageId: String(ev.data.message_id || ''),
      messageSeq: Number(ev.data.message_seq || 0),
      clientMsgNo: cmn,
      fromUid: String(ev.data.from_uid || ''),
      text: '',
      streaming: true,
      channelId: chId,
      channelType: chType,
    };
    list.push(target);
    if (chType === 13) threadMessages.set(chId, list);
  }

  const payload = (ev.data.payload || {}) as { delta?: string; snapshot?: { text?: string } };
  if (evType === 'stream.delta' && typeof payload.delta === 'string') {
    target.text += payload.delta;
    target.streaming = true;
  } else if (evType === 'stream.finish') {
    if (payload.snapshot?.text) target.text = payload.snapshot.text;
    target.streaming = false;
    const ar = ev.data.agent_routing as { wake_uids?: string[]; wake_all?: boolean; trace_id?: string; hop_depth?: number } | undefined;
    if (ar) {
      target.agentRouting = {
        wakeUids: ar.wake_uids,
        wakeAll: ar.wake_all,
        traceId: ar.trace_id,
        hopDepth: ar.hop_depth,
      };
    }
    void refreshState();
  }
  render();
}

async function sendMainMessage(overrideText?: string, overrideRouting?: AgentRoutingWire): Promise<void> {
  if (!session || !wsClient) return;
  const text = (overrideText ?? draftMain).trim();
  if (!text) return;
  errorBanner = '';

  let routing = overrideRouting;
  if (!routing && (selectedTargets.size > 0 || wakeAllFlag)) {
    routing = {
      ...(selectedTargets.size > 0 ? { wakeUids: [...selectedTargets] } : {}),
      ...(wakeAllFlag ? { wakeAll: true } : {}),
      traceId: `tr-ui-${Date.now().toString(36)}`,
    };
  }

  try {
    const ack = await wsClient.send({
      channelId: session.channel_id,
      channelType: 12,
      text,
      agentRouting: routing,
    });
    if (!ack.accepted) {
      errorBanner = `发送被拒绝：reasonCode=${ack.reasonCode} (${ack.reasonText})`;
    } else {
      if (overrideText === undefined) draftMain = '';
      upsertTimeline(mainMessages, {
        key: ack.clientMsgNo,
        messageId: ack.messageId || '',
        messageSeq: ack.messageSeq || 0,
        clientMsgNo: ack.clientMsgNo,
        fromUid: session.human_uid,
        text,
        streaming: false,
        agentRouting: routing ? { ...routing, hopDepth: 0 } : { hopDepth: 0 },
        channelId: session.channel_id,
        channelType: 12,
      });
    }
    render();
  } catch (err) {
    errorBanner = err instanceof Error ? err.message : String(err);
    render();
  }
}

interface SyncAgentRoutingWire {
  wakeUids?: string[];
  wake_uids?: string[];
  wakeAll?: boolean;
  wake_all?: boolean;
  traceId?: string;
  trace_id?: string;
  causationMsgId?: string;
  causation_msg_id?: string;
  hopDepth?: number;
  hop_depth?: number;
}

function normalizeAgentRouting(raw?: SyncAgentRoutingWire): AgentRoutingWire | undefined {
  if (!raw) return undefined;
  return {
    wakeUids: raw.wakeUids ?? raw.wake_uids,
    wakeAll: raw.wakeAll ?? raw.wake_all,
    traceId: raw.traceId ?? raw.trace_id,
    causationMsgId: raw.causationMsgId ?? raw.causation_msg_id,
    hopDepth: raw.hopDepth ?? raw.hop_depth,
  };
}

async function openThread(rootMessageId: string): Promise<void> {
  if (!session) return;
  activeThreadRootId = rootMessageId;
  const threadId = encodeThreadChannelId(session.channel_id, rootMessageId);
  try {
    const synced = await apiFetch<{ messages?: Array<{ message_idstr?: string; message_seq?: number; client_msg_no?: string; from_uid?: string; payload?: string; agent_routing?: SyncAgentRoutingWire }> }>(
      `/swarmdemo/api/sessions/${encodeURIComponent(session.session_id)}/sync`,
      {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ channel_id: threadId, channel_type: 13, limit: 50 }),
      },
    );
    const list = threadMessages.get(threadId) || [];
    for (const m of synced.messages || []) {
      upsertTimeline(list, {
        key: m.client_msg_no || m.message_idstr || '',
        messageId: m.message_idstr || '',
        messageSeq: Number(m.message_seq || 0),
        clientMsgNo: m.client_msg_no || '',
        fromUid: m.from_uid || '',
        text: decodeMessageText(m.payload),
        streaming: false,
        agentRouting: normalizeAgentRouting(m.agent_routing),
        channelId: threadId,
        channelType: 13,
      });
    }
    threadMessages.set(threadId, list);
  } catch {}
  render();
}

async function sendThreadMessage(overrideText?: string): Promise<void> {
  if (!session || !wsClient || !activeThreadRootId) return;
  const text = (overrideText ?? draftThread).trim();
  if (!text) return;
  const threadId = encodeThreadChannelId(session.channel_id, activeThreadRootId);
  const routing: AgentRoutingWire = {
    wakeUids: [session.uids.coder],
    traceId: `tr-thread-${Date.now().toString(36)}`,
  };
  const ack = await wsClient.send({
    channelId: threadId,
    channelType: 13,
    text,
    agentRouting: routing,
  });
  if (ack.accepted) {
    if (overrideText === undefined) draftThread = '';
    const list = threadMessages.get(threadId) || [];
    upsertTimeline(list, {
      key: ack.clientMsgNo,
      messageId: ack.messageId || '',
      messageSeq: ack.messageSeq || 0,
      clientMsgNo: ack.clientMsgNo,
      fromUid: session.human_uid,
      text,
      streaming: false,
      agentRouting: { ...routing, hopDepth: 0 },
      channelId: threadId,
      channelType: 13,
    });
    threadMessages.set(threadId, list);
    void refreshState();
  } else {
    errorBanner = `Thread 发送被拒绝：reasonCode=${ack.reasonCode}`;
  }
  render();
}

async function toggleMemberAttr(m: MemberRow, field: 'wake_mode' | 'read_only'): Promise<void> {
  if (!session) return;
  const patch: Record<string, unknown> = { uid: m.uid };
  if (field === 'wake_mode') {
    patch.wake_mode = m.wake_mode === 'always' ? 'targeted' : 'always';
  } else {
    patch.read_only = !m.read_only;
  }
  try {
    await apiFetch(`/swarmdemo/api/sessions/${encodeURIComponent(session.session_id)}/member-attributes`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ updates: [patch] }),
    });
    await refreshState();
  } catch (err) {
    errorBanner = err instanceof Error ? err.message : String(err);
    render();
  }
}

async function savePolicy(maxTurns: number, maxHop: number): Promise<void> {
  if (!session) return;
  try {
    await apiFetch(`/swarmdemo/api/sessions/${encodeURIComponent(session.session_id)}/policy`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        agent_group_policy: {
          max_consecutive_agent_turns: maxTurns,
          max_hop_depth: maxHop,
        },
      }),
    });
    await refreshState();
  } catch (err) {
    errorBanner = err instanceof Error ? err.message : String(err);
    render();
  }
}

async function testReadOnly(): Promise<void> {
  if (!session) return;
  try {
    await apiFetch(`/swarmdemo/api/sessions/${encodeURIComponent(session.session_id)}/test-readonly`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: '{}',
    });
    await refreshState();
  } catch (err) {
    errorBanner = err instanceof Error ? err.message : String(err);
    render();
  }
}

function renderMessageCard(m: TimelineMsg, allowThreadButton: boolean): string {
  const isOwn = session ? m.fromUid === session.human_uid : false;
  const ar = m.agentRouting;
  const wakeNames = (ar?.wakeUids || []).map((u) => shortKey(u)).join(', ');
  const sum = m.messageId ? threadSummaries.get(m.messageId) : undefined;
  return `
    <div class="msg-card ${isOwn ? 'own' : ''} ${m.streaming ? 'streaming' : ''}">
      <div class="msg-header">
        <span class="msg-sender">${esc(senderLabel(m.fromUid))}</span>
        <span class="msg-seq">#${m.messageSeq || '…'}</span>
      </div>
      <div class="msg-body">${esc(m.text || (m.streaming ? '正在流式生成…' : ''))}</div>
      <div class="routing-row">
        ${m.streaming ? '<span class="pill stream">stream.delta 生成中</span>' : ''}
        ${wakeNames ? `<span class="pill wake">wake_uids: ${esc(wakeNames)}</span>` : ''}
        ${ar?.wakeAll ? '<span class="pill wake">wake_all: true</span>' : ''}
        ${typeof ar?.hopDepth === 'number' ? `<span class="pill hop">hopDepth: ${ar.hopDepth}</span>` : ''}
        ${ar?.traceId ? `<span class="pill">trace: ${esc(ar.traceId)}</span>` : ''}
      </div>
      ${allowThreadButton && m.messageId ? `
        <div class="msg-footer">
          <button class="btn" data-open-thread="${esc(m.messageId)}">
            🧵 Thread${sum ? ` (${sum.reply_count} 条回复)` : ' 子话题深挖'}
          </button>
        </div>
      ` : ''}
    </div>
  `;
}

function render(): void {
  const homeHref = demoHomeURL(import.meta.env.DEV);
  const activeThreadId = session && activeThreadRootId ? encodeThreadChannelId(session.channel_id, activeThreadRootId) : null;
  const activeThreadMsgs = activeThreadId ? (threadMessages.get(activeThreadId) || []) : [];

  appEl.innerHTML = `
    <div class="swarm-shell">
      <header class="topbar">
        <div class="topbar-left">
          <a class="demo-home-link" data-demo-home href="${esc(homeHref)}">← 返回首页</a>
          <span class="brand-pill"><span class="brand-badge">W</span>Multi-Agent Swarm · channel_type=12</span>
          <span class="status-chip ${wsStatus === 'connected' ? 'ok' : wsStatus === 'disconnected' ? 'err' : ''}">
            ${wsStatus === 'connected' ? `● 已连接 ${esc(session?.channel_id || '')}` : wsStatus === 'connecting' ? '○ 正在建立真实 WS…' : '○ 未启动演示'}
          </span>
        </div>
        <div class="topbar-right">
          <div class="backend-bar">
            <span>后端</span>
            <input id="backend-input" value="${esc(backendOrigin)}" aria-label="Swarm 后端地址" />
          </div>
          <button class="btn btn-primary" id="btn-start">${session ? '新建演示群' : '开始演示'}</button>
        </div>
      </header>

      <div class="workspace ${activeThreadRootId ? 'with-thread' : ''}">
        <section class="main-stage">
          <div class="scenario-bar">
            <span class="scenario-label">一键演练：</span>
            <button class="btn" id="sc-handoff" ${!session ? 'disabled' : ''}>🚀 选择性唤醒 + 流式终态交接</button>
            <button class="btn" id="sc-direct-rev" ${!session ? 'disabled' : ''}>🎯 仅唤醒 Reviewer（Coder 静默）</button>
            <button class="btn btn-danger" id="sc-loop" ${!session ? 'disabled' : ''}>🔥 反死循环熔断 (reason=31)</button>
            <button class="btn" id="sc-readonly" ${!session ? 'disabled' : ''}>🛡️ 测试 Auditor 只读拦截</button>
          </div>

          ${errorBanner ? `<div class="loop-banner"><span>${esc(errorBanner)}</span><button class="btn" id="btn-clear-err">关闭</button></div>` : ''}
          ${loopFrozen ? `
            <div class="loop-banner">
              <span>⛔ <strong>Chain Guard 已熔断（reasonCode=31）</strong>：${esc(loopFrozen.rejectedBy)} 发送被内核同步拦截，所有 Agent 续聊已冻结。</span>
              <button class="btn btn-primary" id="btn-human-reset">人类发言一键重置循环</button>
            </div>
          ` : ''}

          <div class="timeline" id="main-timeline">
            ${!session ? `
              <div class="empty-state">
                <h2>Multi-Agent 群聊协作基础设施</h2>
                <p>点击「开始演示」，后端将自动在 WuKongIM 中创建 <code>channel_type=12</code>（AgentGroup），通过 4 条真实 JSON-RPC WebSocket 连接调度官、工程师、安全评审与只读审计官。</p>
                <button class="btn btn-primary" id="btn-start-hero">开始 Multi-Agent 演示</button>
              </div>
            ` : mainMessages.length === 0 ? `
              <div class="empty-state">
                <h2>群组 <code>${esc(session.channel_id)}</code> 已就绪</h2>
                <p>试试上方「一键演练」，或直接输入任务发送消息。右侧面板可实时观察每个 Agent 的真实 WS 唤醒计数与正交属性。</p>
              </div>
            ` : mainMessages.map((m) => renderMessageCard(m, true)).join('')}
          </div>

          <form class="composer" id="main-composer">
            <div class="target-row">
              <span>显式 agentRouting：</span>
              <button type="button" class="chip-toggle ${session && selectedTargets.has(session.uids.coder) ? 'active' : ''}" data-target="coder">@coder</button>
              <button type="button" class="chip-toggle ${session && selectedTargets.has(session.uids.reviewer) ? 'active' : ''}" data-target="reviewer">@reviewer</button>
              <button type="button" class="chip-toggle ${wakeAllFlag ? 'active' : ''}" id="toggle-wake-all">wake_all</button>
            </div>
            <div class="composer-row">
              <input id="main-input" placeholder="输入任务，例如：排查订单接口 503 并给出修复方案…" value="${esc(draftMain)}" ${!session ? 'disabled' : ''} />
              <button class="btn btn-primary" type="submit" ${!session ? 'disabled' : ''}>发送</button>
            </div>
          </form>
        </section>

        ${activeThreadRootId ? `
          <aside class="thread-pane">
            <div class="thread-header">
              <span>🧵 Thread t1/12/${esc(activeThreadRootId)}</span>
              <button class="btn" id="btn-close-thread">关闭</button>
            </div>
            <div class="timeline" id="thread-timeline">
              ${activeThreadMsgs.length === 0
                ? '<div class="empty-state"><p>在该子话题中发言将定向唤醒 Coder → Reviewer，主群 Coordinator 保持静默且反循环计数独立隔离。</p></div>'
                : activeThreadMsgs.map((m) => renderMessageCard(m, false)).join('')}
            </div>
            <form class="composer" id="thread-composer">
              <div class="composer-row">
                <input id="thread-input" placeholder="在 Thread 中深挖细节（自动唤醒 Coder）…" value="${esc(draftThread)}" />
                <button class="btn btn-primary" type="submit">回复</button>
              </div>
            </form>
          </aside>
        ` : ''}

        <aside class="inspector-pane">
          <div class="panel-card">
            <h3>成员正交属性与真实唤醒计数 <span>${members.length}/1024</span></h3>
            ${members.length === 0 ? '<p style="font-size:12px;color:var(--muted);margin:0;">启动演示后显示实时成员快照。</p>' : members.map((m) => `
              <div class="roster-item">
                <div class="roster-top">
                  <span>${esc(m.label)}</span>
                  <span class="pill ${m.telemetry?.connected ? 'wake' : ''}">${m.telemetry?.connected ? 'WS 在线' : '离线'}</span>
                </div>
                <div class="roster-meta">
                  <span class="pill">actor:${esc(m.actor_kind)}</span>
                  <span class="pill wake">wake:${esc(m.wake_mode)}</span>
                  ${m.read_only ? '<span class="pill ro">read_only</span>' : '<span class="pill">writable</span>'}
                  <span class="pill">v${m.attr_version}</span>
                </div>
                <div class="roster-actions">
                  <span>WS 唤醒: <strong>${m.telemetry?.recvCount ?? 0}</strong> · 流事件: <strong>${m.telemetry?.streamEventCount ?? 0}</strong></span>
                  ${m.key !== 'human' ? `
                    <span>
                      <button class="btn" style="padding:2px 6px;font-size:11px;" data-toggle-wake="${esc(m.uid)}">切 wake</button>
                      <button class="btn" style="padding:2px 6px;font-size:11px;" data-toggle-ro="${esc(m.uid)}">切只读</button>
                    </span>
                  ` : ''}
                </div>
              </div>
            `).join('')}
          </div>

          <div class="panel-card">
            <h3>反死循环策略 (Chain Guard)</h3>
            <div class="policy-row">
              <label>max_consecutive_agent_turns
                <input id="pol-turns" type="number" min="1" max="64" value="${policy.max_consecutive_agent_turns}" ${!session ? 'disabled' : ''} />
              </label>
              <label>max_hop_depth
                <input id="pol-hop" type="number" min="1" max="64" value="${policy.max_hop_depth}" ${!session ? 'disabled' : ''} />
              </label>
            </div>
            <button class="btn" id="btn-save-policy" ${!session ? 'disabled' : ''}>保存策略（立即生效）</button>
          </div>

          <div class="panel-card">
            <h3>Auditor 实时审计 & 拦截记录 <span>${auditLog.length}</span></h3>
            <div class="audit-list">
              ${auditLog.slice().reverse().map((a) => `
                <div class="audit-row ${esc(a.kind)}">${esc(a.text)}</div>
              `).join('') || '<div class="audit-row">尚无事件</div>'}
            </div>
          </div>
        </aside>
      </div>
    </div>
  `;

  bindEvents();
}

function bindEvents(): void {
  const backendInput = document.getElementById('backend-input') as HTMLInputElement | null;
  backendInput?.addEventListener('change', () => {
    backendOrigin = backendInput.value.trim().replace(/\/+$/, '') || defaultBackendOrigin();
  });

  document.getElementById('btn-start')?.addEventListener('click', () => { void startDemo(); });
  document.getElementById('btn-start-hero')?.addEventListener('click', () => { void startDemo(); });
  document.getElementById('btn-clear-err')?.addEventListener('click', () => { errorBanner = ''; render(); });
  document.getElementById('btn-human-reset')?.addEventListener('click', () => {
    void sendMainMessage('收到，停止互评，按当前修复方案执行并关闭循环。');
  });

  document.getElementById('sc-handoff')?.addEventListener('click', () => {
    void sendMainMessage('排查订单接口偶发 503 并给出修复方案，完成后请安全评审。');
  });
  document.getElementById('sc-direct-rev')?.addEventListener('click', () => {
    void sendMainMessage('@reviewer 请单独检查最新鉴权中间件，不需要唤醒工程师。');
  });
  document.getElementById('sc-loop')?.addEventListener('click', () => {
    void sendMainMessage('#loop 启动反循环熔断演练');
  });
  document.getElementById('sc-readonly')?.addEventListener('click', () => {
    void testReadOnly();
  });

  const mainInput = document.getElementById('main-input') as HTMLInputElement | null;
  mainInput?.addEventListener('input', () => { draftMain = mainInput.value; });
  document.getElementById('main-composer')?.addEventListener('submit', (e) => {
    e.preventDefault();
    void sendMainMessage();
  });

  const threadInput = document.getElementById('thread-input') as HTMLInputElement | null;
  threadInput?.addEventListener('input', () => { draftThread = threadInput.value; });
  document.getElementById('thread-composer')?.addEventListener('submit', (e) => {
    e.preventDefault();
    void sendThreadMessage();
  });
  document.getElementById('btn-close-thread')?.addEventListener('click', () => {
    activeThreadRootId = null;
    render();
  });

  document.querySelectorAll<HTMLButtonElement>('[data-target]').forEach((btn) => {
    btn.addEventListener('click', () => {
      if (!session) return;
      const key = btn.dataset.target as 'coder' | 'reviewer';
      const uid = session.uids[key];
      if (selectedTargets.has(uid)) selectedTargets.delete(uid);
      else selectedTargets.add(uid);
      render();
    });
  });
  document.getElementById('toggle-wake-all')?.addEventListener('click', () => {
    wakeAllFlag = !wakeAllFlag;
    render();
  });

  document.querySelectorAll<HTMLButtonElement>('[data-open-thread]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const rootId = btn.dataset.openThread;
      if (rootId) void openThread(rootId);
    });
  });

  document.querySelectorAll<HTMLButtonElement>('[data-toggle-wake]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const m = members.find((item) => item.uid === btn.dataset.toggleWake);
      if (m) void toggleMemberAttr(m, 'wake_mode');
    });
  });
  document.querySelectorAll<HTMLButtonElement>('[data-toggle-ro]').forEach((btn) => {
    btn.addEventListener('click', () => {
      const m = members.find((item) => item.uid === btn.dataset.toggleRo);
      if (m) void toggleMemberAttr(m, 'read_only');
    });
  });

  document.getElementById('btn-save-policy')?.addEventListener('click', () => {
    const turns = Number((document.getElementById('pol-turns') as HTMLInputElement)?.value || 4);
    const hop = Number((document.getElementById('pol-hop') as HTMLInputElement)?.value || 6);
    void savePolicy(turns, hop);
  });
}

window.addEventListener('beforeunload', () => stopSession());
render();
