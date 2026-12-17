import '../../shared/home.css';
import { demoHomeURL } from '../../shared/home';
import {
  bindLanguageSwitcher,
  demoLangHeaders,
  getDemoLocale,
  initDemoLocale,
  onDemoLocaleChange,
  renderLanguageSwitcherHTML,
} from '../../shared/i18n';
import { t, type TraceI18nKey } from './i18n';
import './style.css';
import { TraceWSClient } from './wsClient';

initDemoLocale();
document.title = t('pageTitle');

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

interface LocalizedMessage {
  key: TraceI18nKey;
  params?: Record<string, string | number>;
}

const STAGE_LABEL_KEYS: Record<string, TraceI18nKey> = {
  'replica.leader.queue_wait': 'stageReplicaQueueWait',
  'replica.leader.local_durable': 'stageReplicaLocalDurable',
  'replica.leader.durable_mutex_wait': 'stageReplicaDurableMuWait',
  'replica.leader.durable_append_store': 'stageReplicaDurableAppend',
  'replica.leader.quorum_wait': 'stageReplicaQuorumWait',
  'channel.append.local': 'stageChannelAppendLocal',
  'channel.append.forward': 'stageChannelAppendForward',
  'message.send_durable': 'stageMessageSendDurable',
  'rpc.client': 'stageRpcClient',
  'rpc.server': 'stageRpcServer',
};

let lastDefaultDraft = t('defaultDraftText');

const state = {
  session: null as SessionData | null,
  busy: false,
  draftText: lastDefaultDraft,
  draftMode: 'normal' as 'normal' | 'denylist',
  guideTip: { key: 'guideTipInitial' } as LocalizedMessage,
  bobWs: null as TraceWSClient | null,
  bobStatus: 'disconnected' as 'connecting' | 'connected' | 'disconnected',
  bobReceivedCount: 0,
  traces: [] as TraceRecord[],
  selectedIndex: 0,
  changedSlotMap: new Map<number, number>(),
  lookupNotice: null as LocalizedMessage | null,
  cluster: null as ClusterSnapshot | null,
  top: null as TopSnapshot | null,
  routeBatch: [] as { tcp_addr?: string; ws_addr?: string; uids?: string[] }[],
};

function escapeHtml(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function renderCodeTemplate(key: TraceI18nKey, codeSlots: Record<string, string>): string {
  let html = escapeHtml(t(key));
  for (const [slot, codeText] of Object.entries(codeSlots)) {
    html = html.replaceAll(`{${slot}}`, `<code>${escapeHtml(codeText)}</code>`);
  }
  return html;
}

function stageLabel(stage: string): string {
  const key = STAGE_LABEL_KEYS[stage];
  return key ? t(key) : stage;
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
  state.lookupNotice = null;
  render();
  try {
    const content = (customText ?? state.draftText).trim() || t('defaultSampleText');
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
      const slots = (res.changedSlots || []).map((c) => c.slotId).join(',');
      state.guideTip = slots
        ? {
            key: 'guideTipTracedWithSlots',
            params: { traceId: res.traceId.slice(0, 12), count: evCount, seq: res.messageSeq, rttMs: res.rttMs, slots },
          }
        : {
            key: 'guideTipTraced',
            params: { traceId: res.traceId.slice(0, 12), count: evCount, seq: res.messageSeq, rttMs: res.rttMs },
          };
    } else {
      state.guideTip = {
        key: 'guideTipBlocked',
        params: { reasonName: res.reasonName, reason: res.reason },
      };
    }
  } catch (err) {
    state.guideTip = {
      key: 'guideTipSendFailed',
      params: { error: err instanceof Error ? err.message : String(err) },
    };
  } finally {
    state.busy = false;
    render();
  }
}

async function sendBurst(): Promise<void> {
  if (state.busy || !state.session) return;
  state.busy = true;
  state.lookupNotice = null;
  render();
  try {
    const res = (await apiPost('/tracedemo/api/trace/burst', {
      sessionId: state.session.sessionId,
      count: 5,
      prefix: t('burstPrefix'),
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
    state.guideTip = {
      key: 'guideTipBurst',
      params: { count: res.count, totalMs: res.totalMs, maxRecordCount: res.maxRecordCount },
    };
  } catch (err) {
    state.guideTip = {
      key: 'guideTipBurstFailed',
      params: { error: err instanceof Error ? err.message : String(err) },
    };
  } finally {
    state.busy = false;
    render();
  }
}

async function lookupCurrentByClientMsgNo(): Promise<void> {
  if (state.busy || !state.session) return;
  const current = state.traces[state.selectedIndex];
  if (!current || !current.accepted) {
    await sendSingle('normal', t('lookupSampleText'));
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
    state.lookupNotice = {
      key: 'lookupBannerOk',
      params: {
        selector: res.selector || '',
        status: res.result?.status || 'ok',
        count,
      },
    };
    state.guideTip = {
      key: 'guideTipLookupOk',
      params: {
        channelKey: res.result?.channel_key || '—',
        seq: res.result?.message_seq || target.messageSeq,
        count,
      },
    };
  } catch (err) {
    state.lookupNotice = {
      key: 'lookupBannerErr',
      params: { error: err instanceof Error ? err.message : String(err) },
    };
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
  state.lookupNotice = null;
  state.changedSlotMap.clear();
  state.guideTip = { key: 'guideTipInitializing' };
  render();

  try {
    const data = (await apiPost('/tracedemo/api/session', {}, false)) as unknown as SessionData;
    state.session = data;
    state.routeBatch = data.routeBatch || [];
    state.cluster = data.cluster;
    state.top = data.top;
    await connectBob();
    state.busy = false;
    await sendSingle('normal', t('warmupSampleText'));
  } catch (err) {
    state.guideTip = {
      key: 'guideTipInitFailed',
      params: { error: err instanceof Error ? err.message : String(err) },
    };
    state.busy = false;
    render();
  }
}

function renderTimeline(current: TraceRecord | undefined): string {
  if (!current) {
    return `<div style="font-size:13px;color:var(--muted)">${escapeHtml(t('timelineEmpty'))}</div>`;
  }
  const events = current.trace?.events || [];
  const maxDur = Math.max(1, ...events.map((e) => Number(e.duration || 0)));

  const statusText = current.accepted
    ? t('traceStatusAccepted')
    : t('traceStatusBlocked', { reasonName: current.reasonName, reason: current.reason });

  const summaryHtml = `
    <div class="trace-summary ${current.accepted ? '' : 'blocked'}">
      <div class="trace-id-row">
        <span>X-WK-Trace-ID: <strong>${escapeHtml(current.traceId)}</strong></span>
        <span>${escapeHtml(statusText)}</span>
      </div>
      <div class="trace-meta-grid">
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">${escapeHtml(t('metaRttLabel'))}</div>
          <div class="trace-meta-val ${current.accepted ? 'good' : 'bad'}">${current.rttMs} ms</div>
        </div>
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">${escapeHtml(t('metaSeqLabel'))}</div>
          <div class="trace-meta-val">${current.messageSeq > 0 ? `#${current.messageSeq}` : escapeHtml(t('metaSeqNotPersisted'))}</div>
        </div>
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">${escapeHtml(t('metaStagesLabel'))}</div>
          <div class="trace-meta-val">${escapeHtml(t('metaStagesCount', { count: events.length }))}</div>
        </div>
        <div class="trace-meta-item">
          <div class="trace-meta-lbl">${escapeHtml(t('metaSlowestLabel'))}</div>
          <div class="trace-meta-val">${current.trace?.summary?.slowest_stage ? escapeHtml(current.trace.summary.slowest_stage.split('.').slice(-1)[0]) : escapeHtml(t('metaPreBlocked'))}</div>
        </div>
      </div>
    </div>
  `;

  if (!current.accepted) {
    const step1 = renderCodeTemplate('blockedExplainStep1', {
      reasonCode: `reason=${current.reason} (${current.reasonName})`,
      seqCode: 'message_seq=0',
    });
    const step2 = renderCodeTemplate('blockedExplainStep2', {
      traceEndpoint: `GET /debug/diagnostics/trace/${current.traceId}`,
      statusCode: `status="${current.trace?.status || 'not_found'}"`,
      eventsCode: 'events: []',
    });
    return `
      ${summaryHtml}
      <div class="blocked-explain">
        <strong>${escapeHtml(t('blockedExplainTitle'))}</strong>
        <span>${step1}</span>
        <span>${step2}</span>
      </div>
    `;
  }

  if (current.trace?.available === false) {
    return `
      ${summaryHtml}
      <div class="blocked-explain">
        <strong>${escapeHtml(t('debugDisabledTitle'))}</strong>
        <span>${escapeHtml(current.trace?.error || t('debugDisabledFallback'))}</span>
      </div>
    `;
  }

  const rows = events
    .map((ev) => {
      const dur = Number(ev.duration || 0);
      const pct = Math.max(4, Math.min(100, Math.round((dur / maxDur) * 100)));
      const label = stageLabel(ev.stage);
      const isSlowest = current.trace?.summary?.slowest_stage === ev.stage && dur > 0;
      const barCls = ev.result !== 'ok' ? 'err' : isSlowest ? 'slow' : '';
      return `
        <div class="stage-row">
          <div class="stage-top">
            <div class="stage-label-group">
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
  const devDrawerOpen = Boolean(document.querySelector<HTMLDetailsElement>('.dev-drawer')?.open);

  const current = state.traces[state.selectedIndex];
  const slots = state.cluster?.slots || [];
  const top = state.top;
  const verdict = top?.available
    ? String(top.verdict?.level || 'ok').toUpperCase()
    : top?.warmingUp
      ? t('verdictWarming')
      : t('verdictReady');
  const hashSlots = top?.node?.hash_slot_count || 256;
  const route0 = state.routeBatch[0];
  const bobChipText =
    state.bobStatus === 'connected'
      ? t('chipBobOnline', { count: state.bobReceivedCount })
      : state.bobStatus === 'connecting'
        ? t('chipBobConnecting')
        : t('chipBobOffline');
  const guideTipText = t(state.guideTip.key, state.guideTip.params);
  const lookupNoticeText = state.lookupNotice ? t(state.lookupNotice.key, state.lookupNotice.params) : '';
  const homeHref = demoHomeURL(import.meta.env.DEV);

  app.innerHTML = `
    <div class="page">
      <header class="topbar">
        <div class="topbar-left">
          <a class="demo-home-link" data-demo-home href="${escapeHtml(homeHref)}"><span aria-hidden="true">←</span>${escapeHtml(t('backHome'))}</a>
          ${renderLanguageSwitcherHTML('trace-lang-select')}
          <div class="brand-pill">
            <span class="brand-badge">W</span>
            <span>${escapeHtml(t('brandTitle'))}</span>
          </div>
          <span class="chip ok">${escapeHtml(t('chipNodeSlots', { nodeId: state.cluster?.node_id || 1, hashSlots, verdict }))}</span>
          <span class="chip ${state.bobStatus === 'connected' ? 'ok' : 'warn'}">${escapeHtml(bobChipText)}</span>
        </div>
        <div class="topbar-right">
          <button class="btn sm" id="btn-toggle-bob">${escapeHtml(state.bobStatus === 'connected' ? t('btnDisconnectBob') : t('btnReconnectBob'))}</button>
          <button class="btn" id="btn-reset">${escapeHtml(t('btnNewSession'))}</button>
        </div>
      </header>

      <section class="guide-bar">
        <div class="guide-tip">${escapeHtml(guideTipText)}</div>
        <div class="guide-actions">
          <button class="guide-btn" data-guide="normal" ${state.busy ? 'disabled' : ''}>${escapeHtml(t('guideBtnNormal'))}</button>
          <button class="guide-btn blue" data-guide="burst" ${state.busy ? 'disabled' : ''}>${escapeHtml(t('guideBtnBurst'))}</button>
          <button class="guide-btn danger" data-guide="denylist" ${state.busy ? 'disabled' : ''}>${escapeHtml(t('guideBtnDenylist'))}</button>
          <button class="guide-btn warn" data-guide="lookup" ${state.busy ? 'disabled' : ''}>${escapeHtml(t('guideBtnLookup'))}</button>
        </div>
      </section>

      <main class="main-grid">
        <section class="panel xray">
          <div class="panel-head">
            <div class="panel-title">${escapeHtml(t('panelXrayTitle'))}</div>
            <span class="chip blue">/debug/diagnostics/trace</span>
          </div>

          <form class="compose-row" id="trace-form">
            <input id="trace-input" type="text" value="${escapeHtml(state.draftText)}" placeholder="${escapeHtml(t('inputPlaceholder'))}" aria-label="${escapeHtml(t('inputAriaLabel'))}" />
            <select id="trace-mode" aria-label="${escapeHtml(t('modeAriaLabel'))}">
              <option value="normal" ${state.draftMode === 'normal' ? 'selected' : ''}>${escapeHtml(t('modeNormal'))}</option>
              <option value="denylist" ${state.draftMode === 'denylist' ? 'selected' : ''}>${escapeHtml(t('modeDenylist'))}</option>
            </select>
            <button class="btn primary" type="submit" ${state.busy ? 'disabled' : ''}>${escapeHtml(t('btnSendTrace'))}</button>
          </form>

          ${lookupNoticeText ? `<div class="lookup-banner">${escapeHtml(lookupNoticeText)}</div>` : ''}
          ${renderTimeline(current)}

          ${
            state.traces.length > 0
              ? `<div class="history-strip">
                  <div style="font-size:12px;font-weight:700;color:var(--muted)">${escapeHtml(t('historyTitle'))}</div>
                  <div class="history-pills">
                    ${state.traces
                      .map(
                        (tr, idx) =>
                          `<button class="trace-pill ${idx === state.selectedIndex ? 'active' : ''} ${tr.accepted ? '' : 'denied'}" data-select-trace="${idx}">${escapeHtml(tr.accepted ? `#${tr.messageSeq}` : t('pillDenied', { reason: tr.reason }))} · ${tr.rttMs}ms · ${escapeHtml(tr.traceId.slice(0, 6))}</button>`,
                      )
                      .join('')}
                  </div>
                </div>`
              : ''
          }
        </section>

        <section class="panel telemetry">
          <div class="panel-head">
            <div class="panel-title">${escapeHtml(t('panelTelemetryTitle'))}</div>
            <button class="btn sm" id="btn-refresh-tel">${escapeHtml(t('btnRefreshSnapshot'))}</button>
          </div>

          <div>
            <div class="section-sub">
              ${escapeHtml(t('slotsSubtitle', { revision: state.cluster?.state_revision || 0 }))}
            </div>
            <div class="slots-grid">
              ${
                slots.length === 0
                  ? `<div style="grid-column:1/-1;font-size:12px;color:var(--muted)">${escapeHtml(t('slotsEmpty'))}</div>`
                  : slots
                      .map((sl) => {
                        const delta = state.changedSlotMap.get(sl.slot_id) || 0;
                        return `
                          <div class="slot-tile ${delta > 0 ? 'hit' : ''}">
                            <div class="slot-id">
                              <span>${escapeHtml(t('slotTileTitle', { id: sl.slot_id }))}</span>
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
            <div class="section-sub">${escapeHtml(t('kpiSectionTitle'))}</div>
            <div class="kpi-grid">
              <div class="kpi-box">
                <div class="kpi-lbl">${escapeHtml(t('kpiAppendP99'))}</div>
                <div class="kpi-val accent">${top?.traffic?.append_p99_ms ? `${top.traffic.append_p99_ms.toFixed(2)} ms` : '—'}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">${escapeHtml(t('kpiOnlineWs'))}</div>
                <div class="kpi-val blue">${top?.clients?.connections ?? '—'}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">${escapeHtml(t('kpiAppendRate'))}</div>
                <div class="kpi-val">${top?.traffic?.append_per_sec !== undefined ? `${top.traffic.append_per_sec.toFixed(1)}/s` : '—'}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">${escapeHtml(t('kpiMemoryRss'))}</div>
                <div class="kpi-val">${formatMB(top?.resources?.memory_rss_bytes)}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">${escapeHtml(t('kpiCpuUsage'))}</div>
                <div class="kpi-val">${top?.resources?.cpu_percent !== undefined ? `${top.resources.cpu_percent.toFixed(1)}%` : '—'}</div>
              </div>
              <div class="kpi-box">
                <div class="kpi-lbl">${escapeHtml(t('kpiGoroutines'))}</div>
                <div class="kpi-val">${top?.resources?.goroutines ?? '—'}</div>
              </div>
            </div>
          </div>

          <div class="route-box">
            <div style="font-weight:700;color:var(--ink)">${escapeHtml(t('routeBoxTitle'))}</div>
            <div>channel_id = ${escapeHtml(state.session?.channelId || '—')} (type=2)</div>
            <div>ws_addr = ${escapeHtml(route0?.ws_addr || state.session?.wsUrl || '—')}</div>
            <div>uids = ${escapeHtml((route0?.uids || []).join(', ') || '—')}</div>
          </div>
        </section>
      </main>

      <details class="dev-drawer"${devDrawerOpen ? ' open' : ''}>
        <summary>
          <span class="dev-drawer-title">${escapeHtml(t('devDrawerSummary'))}</span>
          <span class="chip">${current ? escapeHtml(current.traceId.slice(0, 12) + '…') : escapeHtml(t('devDrawerNone'))}</span>
        </summary>
        <pre class="json-pre">${escapeHtml(JSON.stringify(current?.trace || {}, null, 2))}</pre>
      </details>
    </div>
  `;

  bindLanguageSwitcher(app);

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

  document.querySelector('[data-guide="normal"]')?.addEventListener('click', () => void sendSingle('normal', t('guideNormalSampleText')));
  document.querySelector('[data-guide="burst"]')?.addEventListener('click', () => void sendBurst());
  document.querySelector('[data-guide="denylist"]')?.addEventListener('click', () => void sendSingle('denylist', t('guideDenylistSampleText')));
  document.querySelector('[data-guide="lookup"]')?.addEventListener('click', () => void lookupCurrentByClientMsgNo());

  for (const el of document.querySelectorAll<HTMLButtonElement>('[data-select-trace]')) {
    el.addEventListener('click', () => {
      state.selectedIndex = Number(el.getAttribute('data-select-trace') || 0);
      applySlotHighlights(state.traces[state.selectedIndex]?.changedSlots);
      render();
    });
  }
}

onDemoLocaleChange(() => {
  document.title = t('pageTitle');
  const nextDefault = t('defaultDraftText');
  if (state.draftText === lastDefaultDraft) {
    state.draftText = nextDefault;
  }
  lastDefaultDraft = nextDefault;
  render();
});

void initSession();
