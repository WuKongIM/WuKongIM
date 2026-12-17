import '../../shared/home.css';
import './style.css';
import { demoHomeURL } from '../../shared/home';
import {
  bindLanguageSwitcher,
  demoLangHeaders,
  getDemoLocale,
  initDemoLocale,
  onDemoLocaleChange,
  renderLanguageSwitcherHTML,
} from '../../shared/i18n';
import { t, type I18nKey } from './i18n';
import { WebhookWSClient, decodeMessageText, type RecvFrame } from './wsClient';

initDemoLocale();

interface RulesState {
  redactPhones: boolean;
  redactWords: string[];
  rejectWords: string[];
  rejectCode: number;
  simulateDelayMs: number;
}

interface WebhookEventRecord {
  id: string;
  receivedAt: number;
  event: string;
  decision: string;
  tone: 'ok' | 'warn' | 'danger' | 'blue' | 'info';
  signatureValid: boolean;
  signaturePreview: string;
  timestamp: string;
  latencyMs: number;
  summary: string;
  detail: Record<string, unknown>;
}

interface OutboxRecord {
  id: string;
  idempotencyKey: string;
  uid: string;
  messageId: string;
  messageSeq: number;
  fromUid: string;
  preview: string;
  status: string;
  createdAt: number;
}

interface HistoryRow {
  messageId: string;
  messageSeq: number;
  clientMsgNo: string;
  fromUid: string;
  content: string;
}

interface SessionBootstrap {
  sessionId: string;
  sessionToken: string;
  channelId: string;
  channelType: number;
  wsUrl: string;
  hmacEnabled: boolean;
  alice: { uid: string; label: string; deviceId: string; deviceFlag: number; token: string };
  bob: { uid: string; label: string; deviceId: string; deviceFlag: number; token: string };
  rules: RulesState;
}

interface SentItem {
  id: string;
  text: string;
  accepted: boolean;
  reasonCode: number;
}

interface BobMsg {
  id: string;
  messageId?: string;
  clientMsgNo?: string;
  content: string;
  messageSeq: number;
  source: 'live' | 'recovered';
}

type NarratorTone = '' | 'ok' | 'warn' | 'err' | 'blue';
interface NarratorState {
  tone: NarratorTone;
  key: I18nKey;
  params?: Record<string, string | number>;
}

type ErrorState =
  | { kind: 'none' }
  | { kind: 'key'; key: I18nKey; params?: Record<string, string | number> }
  | { kind: 'raw'; message: string };

const app = document.getElementById('app')!;
const backendMeta = document.querySelector<HTMLMetaElement>('meta[name="wk-webhook-backend"]')?.content;
const backendBase = backendMeta === 'same-origin' ? '' : (new URLSearchParams(location.search).get('backend') || '').replace(/\/+$/, '');
const homeHref = demoHomeURL(import.meta.env.DEV);

let session: SessionBootstrap | null = null;
let aliceClient: WebhookWSClient | null = null;
let bobClient: WebhookWSClient | null = null;
let aliceStatus: 'disconnected' | 'connecting' | 'connected' = 'disconnected';
let bobStatus: 'disconnected' | 'connecting' | 'connected' = 'disconnected';
let eventSource: EventSource | null = null;

let aliceSent: SentItem[] = [];
let bobMessages: BobMsg[] = [];
let serverHistory: HistoryRow[] = [];
let showHistory = false;

let rules: RulesState = {
  redactPhones: true,
  redactWords: [],
  rejectWords: [],
  rejectCode: 200,
  simulateDelayMs: 0,
};

let events: WebhookEventRecord[] = [];
let outbox: OutboxRecord[] = [];
let devFilter: 'all' | 'msg.before_send' | 'msg.notify' | 'msg.offline' | 'user.session.status' | 'outbox' = 'all';
let busy = false;
const done = { allow: false, rewrite: false, reject: false, offline: false };

let narratorState: NarratorState = { tone: '', key: 'narratorBooting' };
let errorState: ErrorState = { kind: 'none' };
let lastVerdictEvent: WebhookEventRecord | null = null;

function esc(value: unknown): string {
  return String(value ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function fmtTime(ms: number): string {
  return new Date(ms).toLocaleTimeString(getDemoLocale(), { hour12: false });
}

// Mount static shell & all <input> elements ONCE so live SSE callbacks or locale switches NEVER clobber typing or IME.
app.innerHTML = `
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" data-demo-home href="${esc(homeHref)}"><span aria-hidden="true">←</span><span id="home-label"></span></a>
        ${renderLanguageSwitcherHTML('demo-lang-select')}
        <div class="brand-pill"><span class="brand-badge">W</span><span id="brand-title"></span></div>
        <span class="chip" id="top-status"></span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart"></button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text"></p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-allow"></button>
        <button type="button" class="quick-btn" id="q-rewrite"></button>
        <button type="button" class="quick-btn" id="q-reject"></button>
        <button type="button" class="quick-btn" id="q-offline"></button>
      </div>
    </section>

    <section class="pipeline-grid">
      <!-- Column 1: Sender Alice -->
      <article class="stage-card">
        <div class="card-head">
          <span class="card-title" id="alice-title"></span>
          <span class="chip" id="alice-status"></span>
        </div>
        <div class="card-sub" id="alice-sub"></div>
        <div class="feed" id="alice-feed"></div>
        <form class="compose" id="alice-form">
          <input class="text-input" id="alice-input" value="" placeholder="">
          <button class="btn btn-primary btn-sm" id="alice-send" type="submit"></button>
        </form>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 2: Automatic Moderation Gate -->
      <article class="stage-card gate">
        <div class="card-head">
          <span class="card-title" id="gate-title"></span>
          <span class="chip ok" id="gate-badge"></span>
        </div>
        <div class="verdict-box" id="verdict-box">
          <div class="verdict-title" id="verdict-title"></div>
          <div class="verdict-desc" id="verdict-desc"></div>
        </div>
        <div class="gate-log" id="gate-log"></div>
        <details class="rules-mini">
          <summary>
            <span id="rules-summary-label"></span>
            <span class="chip" id="rules-summary"></span>
          </summary>
          <div class="rules-mini-body">
            <label class="field">
              <span id="label-redact-words"></span>
              <input class="text-input" id="input-redact-words" value="">
            </label>
            <label class="field">
              <span id="label-reject-words"></span>
              <input class="text-input" id="input-reject-words" value="">
            </label>
            <div class="field-row">
              <label class="field-inline">
                <input type="checkbox" id="input-redact-phones" checked>
                <span id="label-redact-phones"></span>
              </label>
              <label class="field-inline muted">
                <span id="label-reject-code"></span>
                <input class="text-input reject-code-input" type="number" min="128" max="255" id="input-reject-code" value="200">
              </label>
              <button type="button" class="btn btn-primary btn-sm" id="btn-save-rules"></button>
            </div>
          </div>
        </details>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 3: Receiver Bob -->
      <article class="stage-card">
        <div class="card-head">
          <span class="card-title" id="bob-title"></span>
          <div class="card-head-actions">
            <span class="chip" id="bob-status"></span>
            <button type="button" class="btn btn-sm btn-warn hidden" id="btn-bob-offline"></button>
            <button type="button" class="btn btn-sm btn-primary hidden" id="btn-bob-online"></button>
          </div>
        </div>

        <div class="lockscreen-card hidden" id="lockscreen-card">
          <div><strong id="lockscreen-title"></strong></div>
          <small id="lockscreen-preview"></small>
          <div>
            <button type="button" class="btn btn-primary btn-sm" id="btn-open-push"></button>
          </div>
        </div>

        <div class="feed" id="bob-feed"></div>

        <div class="history-strip hidden" id="history-strip"></div>

        <div class="card-foot">
          <span id="history-hint"></span>
          <button type="button" class="btn btn-sm" id="btn-check-history"></button>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span id="dev-summary-label"></span>
        <span class="chip" id="dev-count"></span>
      </summary>
      <div class="drawer-body">
        <div class="filter-tabs" id="dev-filters">
          <button type="button" class="filter-tab active" data-filter="all" id="dev-tab-all"></button>
          <button type="button" class="filter-tab" data-filter="msg.before_send">msg.before_send</button>
          <button type="button" class="filter-tab" data-filter="msg.notify">msg.notify</button>
          <button type="button" class="filter-tab" data-filter="msg.offline">msg.offline</button>
          <button type="button" class="filter-tab" data-filter="user.session.status">user.session.status</button>
          <button type="button" class="filter-tab" data-filter="outbox" id="dev-tab-outbox"></button>
        </div>
        <div class="dev-events" id="dev-events"></div>
      </div>
    </details>
  </div>
`;

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;

function applyStaticTranslations(): void {
  document.title = t('pageTitle');
  $('home-label').textContent = t('backToHome');
  $('brand-title').textContent = t('brandTitle');
  $('btn-restart').textContent = t('btnRestart');

  $('q-allow').textContent = t('quickAllow');
  $('q-rewrite').textContent = t('quickRewrite');
  $('q-reject').textContent = t('quickReject');
  $('q-offline').textContent = t('quickOffline');

  $('alice-title').textContent = t('aliceTitle');
  $('alice-sub').textContent = t('aliceSub');
  ($<HTMLInputElement>('alice-input')).placeholder = t('alicePlaceholder');
  $('alice-send').textContent = t('aliceSend');

  $('gate-title').textContent = t('gateTitle');
  $('rules-summary-label').textContent = t('rulesSummaryToggle');
  $('label-redact-words').textContent = t('rulesRedactWordsLabel');
  $('label-reject-words').textContent = t('rulesRejectWordsLabel');
  $('label-redact-phones').textContent = t('rulesRedactPhonesLabel');
  $('label-reject-code').textContent = t('rulesRejectCodeLabel');
  $('btn-save-rules').textContent = t('rulesSaveBtn');

  $('bob-title').textContent = t('bobTitle');
  $('btn-bob-offline').textContent = t('btnBobOffline');
  $('btn-bob-online').textContent = t('btnBobOnline');
  $('lockscreen-title').textContent = t('lockscreenTitle');
  $('btn-open-push').textContent = t('btnOpenPush');
  $('history-hint').textContent = t('historyHint');
  $('btn-check-history').textContent = t('btnCheckHistory');

  $('dev-summary-label').textContent = t('devDrawerSummary');
  $('dev-tab-all').textContent = t('devTabAll');
}

function renderNarrator(): void {
  const el = $('narrator-text');
  el.className = `narrator-text ${narratorState.tone}`;
  el.textContent = t(narratorState.key, narratorState.params);
}

function setNarrator(tone: NarratorTone, key: I18nKey, params?: Record<string, string | number>): void {
  narratorState = { tone, key, params };
  renderNarrator();
}

function renderError(): void {
  const el = $('error-bar');
  if (errorState.kind === 'none') {
    el.classList.add('hidden');
    el.textContent = '';
    return;
  }
  el.classList.remove('hidden');
  el.textContent = errorState.kind === 'key'
    ? t(errorState.key, errorState.params)
    : errorState.message;
}

function clearError(): void {
  errorState = { kind: 'none' };
  renderError();
}

function setError(msg: string): void {
  errorState = msg ? { kind: 'raw', message: msg } : { kind: 'none' };
  renderError();
}

function setErrorKey(key: I18nKey, params?: Record<string, string | number>): void {
  errorState = { kind: 'key', key, params };
  renderError();
}

async function apiFetch<T>(path: string, opts: { method?: string; body?: unknown; auth?: boolean } = {}): Promise<T> {
  const headers: Record<string, string> = {
    ...demoLangHeaders(),
  };
  if (opts.body !== undefined) headers['Content-Type'] = 'application/json';
  if (opts.auth && session) headers.Authorization = `Bearer ${session.sessionToken}`;
  const res = await fetch(`${backendBase}${path}`, {
    method: opts.method || 'GET',
    headers,
    body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data as T;
}

function isEditingRuleInputs(): boolean {
  const id = document.activeElement?.id;
  return id === 'input-redact-words'
    || id === 'input-reject-words'
    || id === 'input-reject-code'
    || id === 'input-redact-phones';
}

function syncRuleInputs(): void {
  ($<HTMLInputElement>('input-redact-words')).value = rules.redactWords.join(', ');
  ($<HTMLInputElement>('input-reject-words')).value = rules.rejectWords.join(', ');
  ($<HTMLInputElement>('input-reject-code')).value = String(rules.rejectCode);
  ($<HTMLInputElement>('input-redact-phones')).checked = rules.redactPhones;
}

function formatDevEventSummary(e: WebhookEventRecord): string {
  const d = e.detail || {};
  if (e.event === 'msg.before_send') {
    if (e.decision === 'ALLOW' && typeof d.original_text === 'string') {
      return t('devSummaryAllow', { text: d.original_text.slice(0, 48) });
    }
    if (e.decision === 'REWRITE' && typeof d.original_text === 'string' && typeof d.rewritten_text === 'string') {
      const reasons: string[] = [];
      if (d.hit_phone) reasons.push(t('redactPhoneTag'));
      if (Array.isArray(d.hit_words)) {
        for (const w of d.hit_words) {
          if (typeof w === 'string' && w) reasons.push(t('redactKeywordTag', { word: w }));
        }
      }
      if (reasons.length > 0) {
        return t('devSummaryRewrite', {
          reasons: reasons.join(t('listSeparator')),
          original: d.original_text,
          rewritten: d.rewritten_text,
        });
      }
      return t('gatePlainRewrite', { original: d.original_text, rewritten: d.rewritten_text });
    }
    if (e.decision.startsWith('REJECT') && typeof d.matched_rule === 'string') {
      const resp = d.response as { reason_code?: number } | undefined;
      const code = resp?.reason_code ?? rules.rejectCode;
      return t('devSummaryReject', { word: d.matched_rule, code });
    }
  } else if (e.event === 'msg.notify') {
    if (typeof d.content === 'string' && d.from_uid !== undefined && d.message_seq !== undefined) {
      return t('devSummaryNotify', {
        seq: String(d.message_seq),
        fromUid: String(d.from_uid),
        text: d.content.slice(0, 48),
      });
    }
  } else if (e.event === 'msg.offline') {
    const newly = Array.isArray(d.newly_queued) ? d.newly_queued.map(String) : [];
    const dedup = Array.isArray(d.deduplicated) ? d.deduplicated.map(String) : [];
    if (newly.length > 0 && typeof d.content === 'string') {
      return t('devSummaryOfflineQueued', { uids: newly.join(', '), text: d.content.slice(0, 36) });
    }
    if (dedup.length > 0) {
      return t('devSummaryOfflineDeduped', { uids: dedup.join(', ') });
    }
  } else if (e.event === 'user.session.status') {
    if (typeof d.uid === 'string') {
      const online = Boolean(d.online);
      return online
        ? t('devSummarySessionOnline', {
            uid: d.uid,
            deviceId: String(d.device_id ?? ''),
            total: String(d.total_online_count ?? ''),
          })
        : t('devSummarySessionOffline', {
            uid: d.uid,
            reason: String(d.close_reason || 'closed'),
            total: String(d.total_online_count ?? ''),
          });
    }
  }
  return e.summary;
}

function formatGatePlainText(e: WebhookEventRecord): string {
  const d = e.detail || {};
  if (e.event === 'msg.offline') {
    return t('gatePlainOffline');
  }
  if (e.decision === 'ALLOW') {
    return t('gatePlainAllow');
  }
  if (e.decision === 'REWRITE') {
    if (typeof d.original_text === 'string' && typeof d.rewritten_text === 'string') {
      return t('gatePlainRewrite', { original: d.original_text, rewritten: d.rewritten_text });
    }
    return formatDevEventSummary(e);
  }
  if (typeof d.matched_rule === 'string') {
    return t('gatePlainReject', { word: d.matched_rule });
  }
  return formatDevEventSummary(e);
}

function formatOutboxStatus(status: string): string {
  if (status === 'opened_and_recovered') return t('outboxStatusRecovered');
  if (status === 'dispatched_mock_push') return t('outboxStatusDispatched');
  return status;
}

function renderVerdictBox(): void {
  const box = $('verdict-box');
  const title = $('verdict-title');
  const desc = $('verdict-desc');
  const ev = lastVerdictEvent;
  if (!ev) {
    box.className = 'verdict-box';
    title.textContent = t('verdictWaitingTitle');
    desc.textContent = t('verdictWaitingDesc');
    return;
  }
  if (ev.event === 'msg.before_send') {
    if (ev.decision === 'ALLOW') {
      box.className = 'verdict-box ok';
      title.textContent = t('verdictAllowTitle');
      desc.textContent = t('verdictAllowDesc', { ms: ev.latencyMs });
    } else if (ev.decision === 'REWRITE') {
      box.className = 'verdict-box warn';
      title.textContent = t('verdictRewriteTitle');
      desc.textContent = formatDevEventSummary(ev);
    } else if (ev.decision.startsWith('REJECT')) {
      box.className = 'verdict-box danger';
      title.textContent = t('verdictRejectTitle');
      desc.textContent = formatDevEventSummary(ev);
    }
  } else if (ev.event === 'msg.offline' && ev.decision === 'OUTBOX') {
    box.className = 'verdict-box blue';
    title.textContent = t('verdictOfflineTitle');
    desc.textContent = t('verdictOfflineDesc');
  }
}

function updateVerdictCard(ev: WebhookEventRecord): void {
  if (ev.event === 'msg.before_send') {
    if (ev.decision === 'ALLOW') {
      lastVerdictEvent = ev;
      done.allow = true;
      setNarrator('ok', 'narratorAllow');
    } else if (ev.decision === 'REWRITE') {
      lastVerdictEvent = ev;
      done.rewrite = true;
      setNarrator('warn', 'narratorRewrite');
    } else if (ev.decision.startsWith('REJECT')) {
      lastVerdictEvent = ev;
      done.reject = true;
      setNarrator('err', 'narratorReject');
    }
    renderVerdictBox();
  } else if (ev.event === 'msg.offline' && ev.decision === 'OUTBOX') {
    lastVerdictEvent = ev;
    done.offline = true;
    setNarrator('blue', 'narratorOfflinePush');
    renderVerdictBox();
  }
}

function renderLists(): void {
  const aliceFeed = $('alice-feed');
  if (aliceSent.length === 0) {
    aliceFeed.innerHTML = `<div class="empty-hint">${esc(t('aliceEmpty'))}</div>`;
  } else {
    aliceFeed.innerHTML = aliceSent.map((m) => `
      <div class="bubble ${m.accepted ? 'ok' : 'reject'}">
        <div class="bubble-meta">${esc(m.accepted ? t('bubblePassed') : t('bubbleBlocked', { code: m.reasonCode }))}</div>
        <div>${esc(m.text)}</div>
      </div>
    `).join('');
    aliceFeed.scrollTop = aliceFeed.scrollHeight;
  }

  const bobFeed = $('bob-feed');
  if (bobMessages.length === 0) {
    bobFeed.innerHTML = `<div class="empty-hint">${esc(t('bobEmpty'))}</div>`;
  } else {
    bobFeed.innerHTML = bobMessages.map((m) => `
      <div class="bubble recv">
        <div class="bubble-meta">${esc(m.source === 'recovered' ? t('bubbleRecovered') : t('bubbleLive'))}</div>
        <div>${esc(m.content)}</div>
      </div>
    `).join('');
    bobFeed.scrollTop = bobFeed.scrollHeight;
  }

  // Plain-language gate log (moderation & offline push highlights only).
  const keyEvents = events.filter((e) => e.event === 'msg.before_send' || e.event === 'msg.offline').slice(0, 12);
  const gateLog = $('gate-log');
  if (keyEvents.length === 0) {
    gateLog.innerHTML = `<div class="empty-hint">${esc(t('gateLogEmpty'))}</div>`;
  } else {
    gateLog.innerHTML = keyEvents.map((e) => {
      const label = e.event === 'msg.offline'
        ? t('gateTagPush')
        : e.decision === 'ALLOW'
          ? t('gateTagAllow')
          : e.decision === 'REWRITE'
            ? t('gateTagRewrite')
            : t('gateTagReject');
      const plainText = formatGatePlainText(e);
      return `<div class="gate-item ${e.tone}"><strong>[${esc(label)}]</strong> ${esc(plainText)}</div>`;
    }).join('');
  }

  // Server history strip
  const histEl = $('history-strip');
  if (showHistory) {
    histEl.classList.remove('hidden');
    if (serverHistory.length === 0) {
      histEl.innerHTML = `<div style="color:var(--muted)">${esc(t('historyEmpty'))}</div>`;
    } else {
      histEl.innerHTML = `<strong style="font-size:11.5px;color:var(--ink)">${esc(t('historyHeader', { count: serverHistory.length }))}</strong>` +
        serverHistory.map((h) => `<div>#${h.messageSeq} · ${esc(h.content)}</div>`).join('');
    }
  } else {
    histEl.classList.add('hidden');
  }

  // Developer drawer
  $('dev-count').textContent = t('devCallbackCount', { count: events.length });
  $('dev-tab-outbox').textContent = t('devTabOutbox', { count: outbox.length });
  const devEl = $('dev-events');
  if (devFilter === 'outbox') {
    devEl.innerHTML = outbox.length === 0
      ? `<div class="empty-hint">${esc(t('devOutboxEmpty'))}</div>`
      : outbox.map((o) => `
        <div class="dev-card">
          <div class="dev-pill-row">
            <span class="pill blue">${esc(o.uid)}</span>
            <span class="pill ${o.status === 'opened_and_recovered' ? 'ok' : 'warn'}" title="${esc(o.status)}">${esc(formatOutboxStatus(o.status))}</span>
            <span class="mono dev-meta-time">${fmtTime(o.createdAt)}</span>
          </div>
          <div class="dev-summary">${esc(t('devOutboxPreview', { preview: o.preview }))} · <span class="mono">${esc(o.idempotencyKey)}</span></div>
        </div>
      `).join('');
  } else {
    const filtered = devFilter === 'all' ? events : events.filter((e) => e.event === devFilter);
    devEl.innerHTML = filtered.length === 0
      ? `<div class="empty-hint">${esc(t('devEmpty'))}</div>`
      : filtered.map((e) => `
        <div class="dev-card">
          <div class="dev-pill-row">
            <span class="pill mono">${esc(e.event)}</span>
            <span class="pill ${e.tone}">${esc(e.decision)}</span>
            <span class="pill ${e.signatureValid ? 'ok' : 'danger'}">${esc(e.signatureValid ? t('devHmacOk') : t('devHmacFail'))}</span>
            <span class="mono dev-meta-time">${fmtTime(e.receivedAt)} · ${e.latencyMs}ms</span>
          </div>
          <div class="dev-summary">${esc(formatDevEventSummary(e))}</div>
          <details class="dev-json">
            <summary>${esc(t('devJsonDetails', { sig: e.signaturePreview }))}</summary>
            <pre>${esc(JSON.stringify({ timestamp: e.timestamp, signature: e.signaturePreview, ...e.detail }, null, 2))}</pre>
          </details>
        </div>
      `).join('');
  }
}

function syncUI(): void {
  ($<HTMLButtonElement>('btn-restart')).disabled = busy;
  $('top-status').className = aliceStatus === 'connected' ? 'chip ok' : 'chip';
  $('top-status').textContent = busy
    ? t('statusPreparing')
    : aliceStatus === 'connected'
      ? t('statusReady')
      : aliceStatus === 'connecting'
        ? t('statusConnecting')
        : t('statusDisconnected');

  $('gate-badge').className = session?.hmacEnabled ? 'chip ok' : 'chip warn';
  $('gate-badge').textContent = session?.hmacEnabled ? t('gateHmacVerified') : t('gateHmacDisabled');

  $('alice-status').className = aliceStatus === 'connected' ? 'chip ok' : 'chip';
  $('alice-status').textContent = aliceStatus === 'connected'
    ? t('aliceOnline')
    : aliceStatus === 'connecting'
      ? t('statusConnecting')
      : t('aliceOffline');
  ($<HTMLButtonElement>('alice-send')).disabled = aliceStatus !== 'connected';

  $('bob-status').className = bobStatus === 'connected' ? 'chip ok' : 'chip warn';
  $('bob-status').textContent = bobStatus === 'connected'
    ? t('bobOnline')
    : bobStatus === 'connecting'
      ? t('statusConnecting')
      : t('bobOffline');
  $('btn-bob-offline').classList.toggle('hidden', bobStatus !== 'connected');
  $('btn-bob-online').classList.toggle('hidden', bobStatus === 'connected');

  $('rules-summary').textContent = rules.redactPhones
    ? t('rulesSummaryWithPhones', { count: rules.rejectWords.length })
    : t('rulesSummaryNoPhones', { count: rules.rejectWords.length });

  const pendingPush = bobStatus !== 'connected'
    ? outbox.find((o) => o.status !== 'opened_and_recovered')
    : undefined;
  const lockCard = $('lockscreen-card');
  if (pendingPush) {
    lockCard.classList.remove('hidden');
    lockCard.dataset.outboxId = pendingPush.id;
    const pendingCount = outbox.filter((o) => o.status !== 'opened_and_recovered').length;
    $('lockscreen-preview').textContent = pendingCount > 1
      ? t('lockscreenPreviewMulti', { count: pendingCount, preview: pendingPush.preview })
      : t('lockscreenPreviewSingle', { preview: pendingPush.preview });
  } else {
    lockCard.classList.add('hidden');
  }

  $('q-allow').classList.toggle('done', done.allow);
  $('q-rewrite').classList.toggle('done', done.rewrite);
  $('q-reject').classList.toggle('done', done.reject);
  $('q-offline').classList.toggle('done', done.offline);

  $('dev-filters').querySelectorAll<HTMLElement>('.filter-tab').forEach((btn) => {
    btn.classList.toggle('active', btn.dataset.filter === devFilter);
  });

  renderLists();
}

function pushBobMessage(msg: BobMsg): boolean {
  const duplicate = bobMessages.some((m) =>
    m.id === msg.id
    || (msg.messageId && m.messageId && m.messageId === msg.messageId)
    || (msg.clientMsgNo && m.clientMsgNo && m.clientMsgNo === msg.clientMsgNo)
    || (msg.messageSeq > 0 && m.messageSeq === msg.messageSeq),
  );
  if (duplicate) return false;
  bobMessages.push(msg);
  bobMessages.sort((a, b) => a.messageSeq - b.messageSeq);
  if (bobMessages.length > 100) bobMessages.shift();
  return true;
}

async function connectBob(syncMissed = false): Promise<number> {
  if (!session) return 0;
  if (bobClient) {
    bobClient.close();
    bobClient = null;
  }
  bobClient = new WebhookWSClient({
    wsUrl: session.wsUrl,
    uid: session.bob.uid,
    token: session.bob.token,
    deviceId: session.bob.deviceId,
    deviceFlag: session.bob.deviceFlag,
    onStatus: (st) => { bobStatus = st; syncUI(); },
    onRecv: (frame: RecvFrame) => {
      const content = decodeMessageText(frame.payload);
      pushBobMessage({
        id: `${frame.messageId}-${frame.clientMsgNo}`,
        messageId: String(frame.messageId || ''),
        clientMsgNo: String(frame.clientMsgNo || ''),
        content,
        messageSeq: Number(frame.messageSeq || 0),
        source: 'live',
      });
      syncUI();
    },
  });
  await bobClient.connect();
  let added = 0;
  if (syncMissed) {
    added = await fetchServerHistory(true);
    if (outbox.some((o) => o.status !== 'opened_and_recovered')) {
      try {
        const res = await apiFetch<{ outbox: OutboxRecord[] }>(
          `/webhookdemo/api/sessions/${session.sessionId}/outbox-ack`,
          { method: 'POST', auth: true, body: { outboxId: 'all', lang: getDemoLocale() } },
        );
        outbox = res.outbox || outbox;
      } catch {}
    }
    if (added > 0) {
      setNarrator('ok', 'narratorBobReconnectedCount', { count: added });
    } else {
      setNarrator('ok', 'narratorBobReconnectedSynced');
    }
    syncUI();
  }
  return added;
}

function disconnectBob(): void {
  bobClient?.close();
  bobClient = null;
  bobStatus = 'disconnected';
  setNarrator('warn', 'narratorBobOffline');
  syncUI();
}

async function sendAsAlice(overrideText?: string): Promise<void> {
  if (!session || !aliceClient || aliceStatus !== 'connected') return;
  const input = $<HTMLInputElement>('alice-input');
  const text = (overrideText ?? input.value).trim();
  if (!text) return;
  if (overrideText === undefined) input.value = '';
  clearError();
  try {
    const ack = await aliceClient.send(session.channelId, 2, text);
    aliceSent.push({
      id: ack.clientMsgNo,
      text,
      accepted: ack.accepted,
      reasonCode: ack.reasonCode,
    });
    if (aliceSent.length > 50) aliceSent.shift();
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
  syncUI();
}

async function fetchServerHistory(alsoPopulateBob = false): Promise<number> {
  if (!session) return 0;
  let added = 0;
  try {
    const res = await apiFetch<{ messages: HistoryRow[] }>(
      `/webhookdemo/api/sessions/${session.sessionId}/history`,
      { auth: true },
    );
    serverHistory = res.messages || [];
    if (alsoPopulateBob) {
      for (const m of serverHistory) {
        const inserted = pushBobMessage({
          id: `${m.messageId}-${m.clientMsgNo}`,
          messageId: m.messageId,
          clientMsgNo: m.clientMsgNo,
          content: m.content,
          messageSeq: m.messageSeq,
          source: 'recovered',
        });
        if (inserted) added += 1;
      }
    } else {
      showHistory = true;
    }
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
  syncUI();
  return added;
}

async function openPushAndRecover(): Promise<void> {
  if (!session) return;
  try {
    let added = 0;
    if (bobStatus !== 'connected') {
      added = await connectBob(true);
    } else {
      added = await fetchServerHistory(true);
      const res = await apiFetch<{ outbox: OutboxRecord[] }>(
        `/webhookdemo/api/sessions/${session.sessionId}/outbox-ack`,
        { method: 'POST', auth: true, body: { outboxId: 'all', lang: getDemoLocale() } },
      );
      outbox = res.outbox || outbox;
    }
    if (added > 0) {
      setNarrator('ok', 'narratorPushOpenedCount', { count: added });
    } else {
      setNarrator('ok', 'narratorPushOpenedSynced');
    }
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
  syncUI();
}

async function saveRules(): Promise<void> {
  if (!session) return;
  clearError();
  try {
    const res = await apiFetch<{ rules: RulesState }>(
      `/webhookdemo/api/sessions/${session.sessionId}/rules`,
      {
        method: 'POST',
        auth: true,
        body: {
          lang: getDemoLocale(),
          redactPhones: ($<HTMLInputElement>('input-redact-phones')).checked,
          redactWords: ($<HTMLInputElement>('input-redact-words')).value.split(/[,，]/).map((s) => s.trim()).filter(Boolean),
          rejectWords: ($<HTMLInputElement>('input-reject-words')).value.split(/[,，]/).map((s) => s.trim()).filter(Boolean),
          rejectCode: Number(($<HTMLInputElement>('input-reject-code')).value),
        },
      },
    );
    rules = res.rules;
    syncRuleInputs();
    setNarrator('ok', 'narratorRulesUpdated');
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
  syncUI();
}

function connectSSE(): void {
  if (!session) return;
  eventSource?.close();
  const url = `${backendBase}/webhookdemo/api/sessions/${session.sessionId}/stream?token=${encodeURIComponent(session.sessionToken)}&lang=${encodeURIComponent(getDemoLocale())}`;
  eventSource = new EventSource(url);
  eventSource.addEventListener('snapshot', (ev) => {
    try {
      const snap = JSON.parse(ev.data);
      events = snap.events || [];
      outbox = snap.outbox || [];
      if (snap.rules) {
        rules = snap.rules;
        if (!isEditingRuleInputs()) syncRuleInputs();
      }
      syncUI();
    } catch {}
  });
  eventSource.addEventListener('event', (ev) => {
    try {
      const item = JSON.parse(ev.data) as WebhookEventRecord;
      if (!events.some((e) => e.id === item.id)) {
        events.unshift(item);
        if (events.length > 120) events.length = 120;
      }
      updateVerdictCard(item);
      syncUI();
    } catch {}
  });
  eventSource.addEventListener('outbox', (ev) => {
    try {
      outbox = JSON.parse(ev.data) as OutboxRecord[];
      syncUI();
    } catch {}
  });
  eventSource.addEventListener('rules', (ev) => {
    try {
      rules = JSON.parse(ev.data) as RulesState;
      if (!isEditingRuleInputs()) syncRuleInputs();
      syncUI();
    } catch {}
  });
}

function teardown(): void {
  eventSource?.close();
  eventSource = null;
  aliceClient?.close();
  aliceClient = null;
  bobClient?.close();
  bobClient = null;
  aliceStatus = 'disconnected';
  bobStatus = 'disconnected';
}

async function startDemo(): Promise<void> {
  busy = true;
  clearError();
  teardown();
  if (session) {
    void apiFetch(`/webhookdemo/api/sessions/${session.sessionId}`, { method: 'DELETE', auth: true }).catch(() => {});
  }
  session = null;
  aliceSent = [];
  bobMessages = [];
  serverHistory = [];
  showHistory = false;
  events = [];
  outbox = [];
  done.allow = false;
  done.rewrite = false;
  done.reject = false;
  done.offline = false;
  lastVerdictEvent = null;
  renderVerdictBox();
  setNarrator('', 'narratorBooting');
  syncUI();

  try {
    session = await apiFetch<SessionBootstrap>('/webhookdemo/api/sessions', {
      method: 'POST',
      body: { lang: getDemoLocale() },
    });
    rules = session.rules;
    syncRuleInputs();
    connectSSE();

    aliceClient = new WebhookWSClient({
      wsUrl: session.wsUrl,
      uid: session.alice.uid,
      token: session.alice.token,
      deviceId: session.alice.deviceId,
      deviceFlag: session.alice.deviceFlag,
      onStatus: (st) => { aliceStatus = st; syncUI(); },
      onRecv: () => {},
    });
    await aliceClient.connect();
    await connectBob();
    setNarrator('', 'narratorReady');
  } catch (err) {
    setErrorKey('errStartFailed', { reason: err instanceof Error ? err.message : String(err) });
    setNarrator('err', 'narratorStartFailed');
  } finally {
    busy = false;
    syncUI();
  }
}

// Initial static text + language switcher wiring.
applyStaticTranslations();
bindLanguageSwitcher(app);
renderNarrator();
renderVerdictBox();

// Reactive in-place locale switching without dropping active WebSockets or resetting session.
onDemoLocaleChange(() => {
  applyStaticTranslations();
  bindLanguageSwitcher(app);
  renderNarrator();
  renderError();
  renderVerdictBox();
  syncUI();
  if (session) {
    void apiFetch<{ rules?: RulesState }>(
      `/webhookdemo/api/sessions/${session.sessionId}/state`,
      { auth: true },
    ).then((st) => {
      if (st.rules) {
        rules = st.rules;
        if (!isEditingRuleInputs()) syncRuleInputs();
        syncUI();
      }
    }).catch(() => {});
  }
});

// Bind static DOM listeners ONCE.
$('btn-restart').onclick = () => void startDemo();
$('alice-form').onsubmit = (ev) => { ev.preventDefault(); void sendAsAlice(); };
$('btn-bob-offline').onclick = () => disconnectBob();
$('btn-bob-online').onclick = () => void connectBob(true);
$('btn-open-push').onclick = () => void openPushAndRecover();
$('btn-save-rules').onclick = () => void saveRules();
$('btn-check-history').onclick = () => void fetchServerHistory(false);

$('q-allow').onclick = () => void sendAsAlice(t('presetAllowMsg'));
$('q-rewrite').onclick = () => void sendAsAlice(t('presetRewriteMsg'));
$('q-reject').onclick = () => void sendAsAlice(t('presetRejectMsg'));
$('q-offline').onclick = async () => {
  if (bobStatus === 'connected') {
    disconnectBob();
    await new Promise((r) => setTimeout(r, 450));
  }
  await sendAsAlice(t('presetOfflineMsg'));
};

$('dev-filters').querySelectorAll<HTMLElement>('.filter-tab').forEach((btn) => {
  btn.onclick = () => {
    devFilter = (btn.dataset.filter as typeof devFilter) || 'all';
    syncUI();
  };
});

// Auto-start immediately so users land straight in the live 3-column flow.
void startDemo();
