import '../../shared/home.css';
import { demoHomeURL } from '../../shared/home';
import './style.css';
import { TraceWSClient } from './wsClient';

interface DiagEvent {
  stage: string;
  at: string;
  duration?: number; // Go time.Duration in nanoseconds
  channel_key?: string;
  client_msg_no?: string;
  message_seq?: number;
  result: string;
  attempt?: number;
  record_count?: number;
  slot_id?: number;
  queue_depth?: number;
  error_code?: string;
  error?: string;
  sample_reason?: string;
}

interface TracePayload {
  available?: boolean;
  status?: string;
  node_id?: number;
  trace_id?: string;
  client_msg_no?: string;
  channel_key?: string;
  message_seq?: number;
  summary?: {
    slowest_stage?: string;
    slowest_duration_ms?: number;
    error_stage?: string;
    error_code?: string;
  };
  events?: DiagEvent[];
  notes?: string[];
  error?: string;
}

interface TraceRecord {
  traceId: string;
  mode: string;
  content: string;
  clientMsgNo: string;
  messageId: string;
  messageSeq: number;
  reason: number;
  reasonName: string;
  accepted: boolean;
  rttMs: number;
  trace: TracePayload;
  changedSlots?: { slotId: number; delta: number; commitIndex: number }[];
}

interface SlotInfo {
  slot_id: number;
  leader_id: number;
  term: number;
  commit_index: number;
  applied_index: number;
}

interface ClusterSnapshot {
  available?: boolean;
  node_id?: number;
  state_revision?: number;
  slots?: SlotInfo[];
  error?: string;
}

interface TopSnapshot {
  available?: boolean;
  warmingUp?: boolean;
  node?: { id?: number; ready?: boolean; slot_count?: number; hash_slot_count?: number };
  verdict?: { level?: string; summary?: string };
  traffic?: { append_per_sec?: number; append_p50_ms?: number; append_p99_ms?: number; deliver_per_sec?: number };
  clients?: { connections?: number };
  resources?: { cpu_percent?: number; memory_rss_bytes?: number; goroutines?: number };
}

interface SessionData {
  sessionId: string;
  sessionToken: string;
  wsUrl: string;
  channelId: string;
  channelType: number;
  alice: { uid: string; label: string; deviceId: string; deviceFlag: number; token: string };
  bob: { uid: string; label: string; deviceId: string; deviceFlag: number; token: string };
  routeBatch: { tcp_addr?: string; ws_addr?: string; uids?: string[] }[];
  cluster: ClusterSnapshot;
  top: TopSnapshot;
}

const STAGE_LABELS: Record<string, string> = {
  'replica.leader.queue_wait': '副本 Leader 队列等待',
  'replica.leader.local_durable': 'Pebble WAL 本地落盘持久化',
  'replica.leader.quorum_wait': 'Raft 法定人数复制确认',
  'channel.append.local': '频道顺序日志提交定序',
  'message.send_durable': '持久发送全链路总耗时',
  'rpc.client': '跨节点 RPC 客户端调用',
  'rpc.server': '跨节点 RPC 服务端处理',
};

const state = {
  session: null as SessionData | null,
  busy: false,
  draftText: '订单 #2026-XRAY 支付成功通知',
  draftMode: 'normal' as 'normal' | 'denylist',
  guideTip: '点击上方 ①–④ 一键发起带 X-WK-Trace-ID 的真实消息，直接透视 WuKongIM 内核微秒级阶段耗时与 Raft Slot 提交进度！',
  bobWs: null as TraceWSClient | null,
  bobStatus: 'disconnected' as 'connecting' | 'connected' | 'disconnected',
  bobReceivedCount: 0,
  traces: [] as TraceRecord[],
  selectedIndex: 0,
  changedSlotMap: new Map<number, number>(),
  lookupNotice: '',
  cluster: null as ClusterSnapshot | null,
  top: null as TopSnapshot | null,
  routeBatch: [] as { tcp_addr?: string; ws_addr?: string; uids?: string[] }[],
};

function escapeHtml(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}

function formatNs(ns?: number): string {
  const val = Number(ns || 0);
  if (val <= 0) return '< 0.01 ms';
  if (val < 1000) return `${val} ns`;
  if (val < 1_000_000) return `${(val / 1000).toFixed(1)} µs`;
  return `${(val / 1_000_000).toFixed(2)} ms`;
}

function formatMB(bytes?: number): string {
  if (!bytes) return '—';
  return `${(bytes / (1024 * 1024)).toFixed(0)} MB`;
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

function applySlotHighlights(changed?: { slotId: number; delta: number }[]): void {
  state.changedSlotMap.clear();
  for (const c of changed || []) {
    state.changedSlotMap.set(Number(c.slotId), Number(c.delta));
  }
}

async function connectBob(): Promise<void> {
  if (!state.session) return;
  state.bobWs?.close();
  state.bobWs = new TraceWSClient({
    wsUrl: state.session.wsUrl,
    ...state.session.bob,
    onStatus: (st) => {
      state.bobStatus = st;
      render();
    },
    onRecv: () => {
      state.bobReceivedCount += 1;
      render();
    },
  });
  await state.bobWs.connect();
}

async function sendSingle(mode: 'normal' | 'denylist', customText?: string): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  state.lookupNotice = '';
  render();
  try {
    const content = (customText ?? state.draftText).trim() || 'Hello WuKongIM X-Ray';
    const res = (await apiPost('/tracedemo/api/trace/send', {
      sessionId: state.session.sessionId,
      content,
      mode,
    })) as unknown as TraceRecord & { cluster: ClusterSnapshot; top: TopSnapshot };
    state.traces.unshift(res);
    if (state.traces.length > 12) state.traces.length = 12;
    state.selectedIndex = 0;
    state.cluster = res.cluster;
    state.top = res.top;
    applySlotHighlights(res.changedSlots);

    if (res.accepted) {
      const evCount = res.trace?.events?.length || 0;
      const slotHint = res.changedSlots?.length ? ` · 命中 Slot #${res.changedSlots.map((c) => c.slotId).join(',')}` : '';
      state.guideTip = `已追踪 TraceID=${res.traceId.slice(0, 12)}…：采集到 ${evCount} 个真实内核阶段（seq #${res.messageSeq}，端到端 ${res.rttMs} ms${slotHint}）！`;
    } else {
      state.guideTip = `黑名单前置拦截已验证：返回 ${res.reasonName} (reason=${res.reason})，Trace 诊断事件数为 0——证明消息在进入 Raft/Pebble 存储前即被快速拒收！`;
    }
  } catch (err) {
    state.guideTip = `发送失败：${err instanceof Error ? err.message : String(err)}`;
  } finally {
    state.busy = false;
    render();
  }
}

async function sendBurst(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  state.lookupNotice = '';
  render();
  try {
    const res = (await apiPost('/tracedemo/api/trace/burst', {
      sessionId: state.session.sessionId,
      count: 5,
      prefix: '并发 Group-Commit 追踪消息',
    })) as unknown as {
      count: number;
      totalMs: number;
      maxRecordCount: number;
      items: TraceRecord[];
      changedSlots: { slotId: number; delta: number; commitIndex: number }[];
      cluster: ClusterSnapshot;
      top: TopSnapshot;
    };
    for (const item of [...res.items].reverse()) {
      state.traces.unshift({ ...item, changedSlots: res.changedSlots });
    }
    if (state.traces.length > 12) state.traces.length = 12;
    state.selectedIndex = 0;
    state.cluster = res.cluster;
    state.top = res.top;
    applySlotHighlights(res.changedSlots);
    state.guideTip = `并发连发 ${res.count} 条总耗时 ${res.totalMs} ms（单批最大合批 record_count=${res.maxRecordCount}）！点击下方 Trace 切换标签可逐条比对微秒级火焰条。`;
  } catch (err) {
    state.guideTip = `并发发送失败：${err instanceof Error ? err.message : String(err)}`;
  } finally {
    state.busy = false;
    render();
  }
}

async function lookupCurrentByClientMsgNo(): Promise<void> {
  if (state.busy || !state.session) return;
  const current = state.traces[state.selectedIndex];
  if (!current || !current.accepted) {
    await sendSingle('normal', '用于 ClientMsgNo 精确反查的测试消息');
  }
  const target = state.traces[state.selectedIndex];
  if (!target || !state.session) return;
  state.busy = true;
  render();
  try {
    const res = (await apiPost('/tracedemo/api/trace/lookup', {
      sessionId: state.session.sessionId,
      clientMsgNo: target.clientMsgNo,
    })) as { selector?: string; result?: TracePayload };
    const count = res.result?.events?.length || 0;
    state.lookupNotice = `✓ GET /debug/diagnostics/message?${res.selector} -> status=${res.result?.status || 'ok'} · 命中 ${count} 个内核阶段（无需 TraceID 即可精准反查！）`;
    state.guideTip = `按 client_msg_no 反查成功：定位到 channel_key=${res.result?.channel_key || '—'} · seq #${res.result?.message_seq || target.messageSeq} 的全部 ${count} 个内核阶段。`;
  } catch (err) {
    state.lookupNotice = `反查失败：${err instanceof Error ? err.message : String(err)}`;
  } finally {
    state.busy = false;
    render();
  }
}

async function refreshTelemetry(): Promise<void> {
  if (!state.session) return;
  try {
    const res = (await apiPost('/tracedemo/api/telemetry', { sessionId: state.session.sessionId })) as {
      routeBatch: SessionData['routeBatch'];
      cluster: ClusterSnapshot;
      top: TopSnapshot;
    };
    state.routeBatch = res.routeBatch || [];
    state.cluster = res.cluster;
    state.top = res.top;
    render();
  } catch {}
}

async function initSession(): Promise<void> {
  state.busy = true;
  state.bobWs?.close();
  state.traces = [];
  state.selectedIndex = 0;
  state.bobReceivedCount = 0;
  state.lookupNotice = '';
  state.changedSlotMap.clear();
  state.guideTip = '正在创建 X 光诊断演示频道、拉取 256 哈希槽拓扑并发送首条预热追踪消息…';
  render();

  try {
    const data = (await apiPost('/tracedemo/api/session', {}, false)) as unknown as SessionData;
    state.session = data;
    state.routeBatch = data.routeBatch || [];
    state.cluster = data.cluster;
    state.top = data.top;
    await connectBob();
    state.busy = false;
    await sendSingle('normal', '首条消息全链路 X 光采样（Hello WuKongIM v3）');
  } catch (err) {
    state.guideTip = `初始化失败：${err instanceof Error ? err.message : String(err)}`;
    state.busy = false;
    render();
  }
}

function renderTimeline(current: TraceRecord | undefined): string {
  if (!current) {
    return `<div style="font-size:13px;color:var(--muted)">点击上方按钮发送消息后，此处将呈现真实内核微秒级时间轴。</div>`;
  }
  const events = current.trace?.events || [];
  const maxDur = Math.max(1, ...events.map((e) => Number(e.duration || 0)));

  const summaryHtml = `
    <div class="trace-summary ${current.accepted ? '' : 'blocked'}">
      <div class="trace-id-row">
        <span>X-WK-Trace-ID: <strong>${escapeHtml(current.traceId)}</strong></span>
        <span>${current.accepted ? '✅ 持久落盘并投递' : `🚫 ${escapeHtml(current.reasonName)} (reason=${current.reason})`}</span>
      </div>
      <div class="trace-meta-grid">
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">端到端 RTT</div>
          <div class="trace-meta-val ${current.accepted ? 'good' : 'bad'}">${current.rttMs} ms</div>
        </div>
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">MessageSeq</div>
          <div class="trace-meta-val">${current.messageSeq > 0 ? `#${current.messageSeq}` : '0（未落盘）'}</div>
        </div>
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">采集内核阶段</div>
          <div class="trace-meta-val">${events.length} 步</div>
        </div>
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">最慢阶段</div>
          <div class="trace-meta-val">${current.trace?.summary?.slowest_stage ? escapeHtml(current.trace.summary.slowest_stage.split('.').slice(-1)[0]) : '前置拦截'}</div>
        </div>
      </div>
    </div>
  `;

  if (!current.accepted) {
    return `
      ${summaryHtml}
      <div class="blocked-explain">
        <strong>🛡️ 前置权限闸门快速拦截（零存储开销证明）</strong>
        <span>1. 内核在权限校验阶段直接拒绝了该发送请求，返回 <code>reason=${current.reason} (${escapeHtml(current.reasonName)})</code>，<code>message_seq=0</code>。</span>
        <span>2. 反查 <code>GET /debug/diagnostics/trace/${escapeHtml(current.traceId)}</code> 返回 <code>status="${escapeHtml(current.trace?.status || 'not_found')}"</code>、<code>events: []</code>，直接证明被拦截消息未进入 Raft 队列、0 字节写入 Pebble 磁盘。</span>
      </div>
    `;
  }

  if (current.trace?.available === false) {
    return `
      ${summaryHtml}
      <div class="blocked-explain">
        <strong>⚠️ 未开启本地 Debug 诊断接口</strong>
        <span>${escapeHtml(current.trace?.error || '请在 wukongim.toml 开启 observability.debug_api_enable = true 与 diagnostics.enable = true')}</span>
      </div>
    `;
  }

  const rows = events
    .map((ev) => {
      const dur = Number(ev.duration || 0);
      const pct = Math.max(4, Math.min(100, Math.round((dur / maxDur) * 100)));
      const label = STAGE_LABELS[ev.stage] || ev.stage;
      const isSlowest = current.trace?.summary?.slowest_stage === ev.stage && dur > 0;
      const barCls = ev.result !== 'ok' ? 'err' : isSlowest ? 'slow' : '';
      return `
        <div class="stage-row">
          <div class="stage-top">
            <div>
              <span class="stage-name">${escapeHtml(label)}</span>
              <span class="stage-code">${escapeHtml(ev.stage)}</span>
            </div>
            <span class="stage-dur">${formatNs(dur)}</span>
          </div>
          <div class="bar-track"><div class="bar-fill ${barCls}" style="width:${pct}%"></div></div>
          <div class="stage-foot">
            <span>result=${escapeHtml(ev.result)}</span>
            ${ev.record_count ? `<span>record_count=${ev.record_count}</span>` : ''}
            ${ev.attempt ? `<span>attempt=${ev.attempt}</span>` : ''}
            ${ev.message_seq ? `<span>seq=#${ev.message_seq}</span>` : ''}
            ${ev.channel_key ? `<span>key=${escapeHtml(ev.channel_key)}</span>` : ''}
          </div>
        </div>
      `;
    })
    .join('');

  return `${summaryHtml}<div class="timeline">${rows}</div>`;
}

function render(): void {
  const app = document.getElementById('app');
  if (!app) return;

  const activeInput = document.activeElement as HTMLInputElement | null;
  const restoreFocus = activeInput?.id === 'trace-input';
  const selStart = restoreFocus ? activeInput.selectionStart : null;

  const current = state.traces[state.selectedIndex];
  const slots = state.cluster?.slots || [];
  const top = state.top;
  const verdict = top?.available ? String(top.verdict?.level || 'ok').toUpperCase() : top?.warmingUp ? 'WARMING' : 'READY';
  const hashSlots = top?.node?.hash_slot_count || 256;
  const route0 = state.routeBatch[0];

  app.innerHTML = `
    <div class="page">
      <header class="topbar">
        <div class="topbar-left">
          <a class="demo-home-link" href="${demoHomeURL()}"><span>←</span>返回首页</a>
          <div class="brand-pill">
            <span class="brand-badge">W</span>
            <span>消息全链路 X 光透视台</span>
          </div>
          <span class="chip ok">节点 #${state.cluster?.node_id || 1} · ${hashSlots} Hash Slots · ${escapeHtml(verdict)}</span>
          <span class="chip ${state.bobStatus === 'connected' ? 'ok' : 'warn'}">接收端 Bob: ${state.bobStatus === 'connected' ? `WS 在线（收 ${state.bobReceivedCount} 条）` : '已离线'}</span>
        </div>
        <div class="topbar-right">
          <button class="btn sm" id="btn-toggle-bob">${state.bobStatus === 'connected' ? '断开 Bob' : '重连 Bob'}</button>
          <button class="btn" id="btn-reset">新建会话</button>
        </div>
      </header>

      <section class="guide-bar">
        <div class="guide-tip">${escapeHtml(state.guideTip)}</div>
        <div class="guide-actions">
          <button class="guide-btn" data-guide="normal" ${state.busy ? 'disabled' : ''}>① 单条消息全链路 X 光</button>
          <button class="guide-btn blue" data-guide="burst" ${state.busy ? 'disabled' : ''}>② 并发连发 5 条（观察批处理落盘）</button>
          <button class="guide-btn danger" data-guide="denylist" ${state.busy ? 'disabled' : ''}>③ 黑名单前置拦截（零落盘证明）</button>
          <button class="guide-btn warn" data-guide="lookup" ${state.busy ? 'disabled' : ''}>④ 按 ClientMsgNo 精确反查（无需 TraceID）</button>
        </div>
      </section>

      <main class="main-grid">
        <section class="panel xray">
          <div class="panel-head">
            <div class="panel-title">🔬 消息内核阶段火焰时间轴</div>
            <span class="chip blue">/debug/diagnostics/trace</span>
          </div>

          <form class="compose-row" id="trace-form">
            <input id="trace-input" type="text" value="${escapeHtml(state.draftText)}" placeholder="输入任意消息内容，自动注入 32 位十六进制 X-WK-Trace-ID…" />
            <select id="trace-mode">
              <option value="normal" ${state.draftMode === 'normal' ? 'selected' : ''}>正常持久投递</option>
              <option value="denylist" ${state.draftMode === 'denylist' ? 'selected' : ''}>黑名单拦截 (reason=4)</option>
            </select>
            <button class="btn primary" type="submit" ${state.busy ? 'disabled' : ''}>发送并透视</button>
          </form>

          ${state.lookupNotice ? `<div class="lookup-banner">${escapeHtml(state.lookupNotice)}</div>` : ''}
          ${renderTimeline(current)}

          ${
            state.traces.length > 0
              ? `<div class="history-strip">
                  <div style="font-size:12px;font-weight:700;color:var(--muted)">本会话追踪记录（点击切换对比）</div>
                  <div class="history-pills">
                    ${state.traces
                      .map(
                        (tr, idx) =>
                          `<button class="trace-pill ${idx === state.selectedIndex ? 'active' : ''} ${tr.accepted ? '' : 'denied'}" data-select-trace="${idx}">${tr.accepted ? `#${tr.messageSeq}` : '拦截 r=4'} · ${tr.rttMs}ms · ${tr.traceId.slice(0, 6)}</button>`,
                      )
                      .join('')}
                  </div>
                </div>`
              : ''
          }
        </section>

        <section class="panel telemetry">
          <div class="panel-head">
            <div class="panel-title">🧭 256 哈希槽 · 逻辑 Raft Slot 与引擎脉搏</div>
            <button class="btn sm" id="btn-refresh-tel">刷新快照</button>
          </div>

          <div>
            <div style="font-size:12px;font-weight:700;color:var(--muted);margin-bottom:6px">
              元数据 Raft Slots（/debug/cluster · revision=${state.cluster?.state_revision || 0}；会话激活/黑名单变更时高亮 +N）
            </div>
            <div class="slots-grid">
              ${
                slots.length === 0
                  ? `<div style="grid-column:1/-1;font-size:12px;color:var(--muted)">暂无 Slot 快照</div>`
                  : slots
                      .map((sl) => {
                        const delta = state.changedSlotMap.get(sl.slot_id) || 0;
                        return `
                          <div class="slot-tile ${delta > 0 ? 'hit' : ''}">
                            <div class="slot-id">
                              <span>Slot #${sl.slot_id}</span>
                              ${delta > 0 ? `<span class="slot-delta">+${delta}</span>` : `<span style="color:var(--muted);font-size:10.5px">T${sl.term}</span>`}
                            </div>
                            <div class="slot-meta">commit=${sl.commit_index} · L=${sl.leader_id}</div>
                          </div>
                        `;
                      })
                      .join('')
              }
            </div>
          </div>

          <div>
            <div style="font-size:12px;font-weight:700;color:var(--muted);margin-bottom:6px">引擎实时指标（/top/v1/snapshot）</div>
            <div class="kpi-grid">
              <div class="kpi-box">
                <div class="kpi-lbl">写入 P99</div>
                <div class="kpi-val accent">${top?.traffic?.append_p99_ms ? `${top.traffic.append_p99_ms.toFixed(2)} ms` : '—'}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">在线 WS 连接</div>
                <div class="kpi-val blue">${top?.clients?.connections ?? '—'}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">写入速率</div>
                <div class="kpi-val">${top?.traffic?.append_per_sec !== undefined ? `${top.traffic.append_per_sec.toFixed(1)}/s` : '—'}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">进程内存 RSS</div>
                <div class="kpi-val">${formatMB(top?.resources?.memory_rss_bytes)}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">CPU 占用</div>
                <div class="kpi-val">${top?.resources?.cpu_percent !== undefined ? `${top.resources.cpu_percent.toFixed(1)}%` : '—'}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">Goroutines</div>
                <div class="kpi-val">${top?.resources?.goroutines ?? '—'}</div>
              </div>
            </div>
          </div>

          <div class="route-box">
            <div style="font-weight:700;color:var(--ink)">网关路由发现（POST /route/batch）</div>
            <div>channel_id = ${escapeHtml(state.session?.channelId || '—')} (type=2)</div>
            <div>ws_addr = ${escapeHtml(route0?.ws_addr || state.session?.wsUrl || '—')}</div>
            <div>uids = ${escapeHtml((route0?.uids || []).join(', ') || '—')}</div>
          </div>
        </section>
      </main>

      <details class="dev-drawer">
        <summary>
          <span>🛠️ 开发者视角 · 当前选中 Trace 原始 /debug/diagnostics/trace JSON（点击展开）</span>
          <span class="chip">${current ? escapeHtml(current.traceId.slice(0, 12) + '…') : '无'}</span>
        </summary>
        <pre class="json-pre">${escapeHtml(JSON.stringify(current?.trace || {}, null, 2))}</pre>
      </details>
    </div>
  `;

  const input = document.getElementById('trace-input') as HTMLInputElement | null;
  input?.addEventListener('input', () => { state.draftText = input.value; });
  if (restoreFocus && input) {
    input.focus();
    if (selStart !== null) input.setSelectionRange(selStart, selStart);
  }

  const sel = document.getElementById('trace-mode') as HTMLSelectElement | null;
  sel?.addEventListener('change', () => { state.draftMode = sel.value === 'denylist' ? 'denylist' : 'normal'; });

  document.getElementById('trace-form')?.addEventListener('submit', (ev) => {
    ev.preventDefault();
    void sendSingle(state.draftMode);
  });

  document.getElementById('btn-reset')?.addEventListener('click', () => void initSession());
  document.getElementById('btn-refresh-tel')?.addEventListener('click', () => void refreshTelemetry());
  document.getElementById('btn-toggle-bob')?.addEventListener('click', () => {
    if (state.bobStatus === 'connected') {
      state.bobWs?.close();
    } else {
      void connectBob();
    }
  });

  document.querySelector('[data-guide="normal"]')?.addEventListener('click', () => void sendSingle('normal', '单条全链路 X 光诊断采样消息'));
  document.querySelector('[data-guide="burst"]')?.addEventListener('click', () => void sendBurst());
  document.querySelector('[data-guide="denylist"]')?.addEventListener('click', () => void sendSingle('denylist', '触发黑名单拦截的前置校验测试消息'));
  document.querySelector('[data-guide="lookup"]')?.addEventListener('click', () => void lookupCurrentByClientMsgNo());

  for (const el of document.querySelectorAll<HTMLButtonElement>('[data-select-trace]')) {
    el.addEventListener('click', () => {
      state.selectedIndex = Number(el.getAttribute('data-select-trace') || 0);
      applySlotHighlights(state.traces[state.selectedIndex]?.changedSlots);
      render();
    });
  }
}

void initSession();
