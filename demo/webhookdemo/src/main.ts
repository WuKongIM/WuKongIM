/// <reference types="vite/client" />
import '../../shared/home.css';
import './style.css';
import { demoHomeURL } from '../../shared/home';
import { WebhookWSClient, decodeMessageText, type RecvFrame } from './wsClient';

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
  redactWords: ['密码', 'wx_secret', '银行卡'],
  rejectWords: ['免费刷单', '赌博链接', '私下转账'],
  rejectCode: 200,
  simulateDelayMs: 0,
};

let events: WebhookEventRecord[] = [];
let outbox: OutboxRecord[] = [];
let devFilter: 'all' | 'msg.before_send' | 'msg.notify' | 'msg.offline' | 'user.session.status' | 'outbox' = 'all';
let busy = false;
const done = { allow: false, rewrite: false, reject: false, offline: false };

function esc(value: unknown): string {
  return String(value ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function fmtTime(ms: number): string {
  return new Date(ms).toLocaleTimeString('zh-CN', { hour12: false });
}

// Mount static shell & all <input> elements ONCE so live SSE callbacks NEVER clobber typing or IME.
app.innerHTML = `
  <div class="page">
    <header class="topbar">
      <div class="topbar-left">
        <a class="demo-home-link" href="${esc(homeHref)}"><span aria-hidden="true">←</span>返回首页</a>
        <div class="brand-pill"><span class="brand-badge">W</span>内容审核与离线推送</div>
        <span class="chip" id="top-status">连接中…</span>
      </div>
      <div class="topbar-right">
        <button class="btn" id="btn-restart">重新开始</button>
      </div>
    </header>

    <div class="error-bar hidden" id="error-bar" role="alert"></div>

    <section class="narrator" aria-live="polite">
      <p class="narrator-text" id="narrator-text">正在准备发件人、自动安检门与收件人手机…</p>
      <div class="quick-row">
        <button type="button" class="quick-btn" id="q-allow">① 发正常消息（安检放行）</button>
        <button type="button" class="quick-btn" id="q-rewrite">② 发手机号（看自动打码）</button>
        <button type="button" class="quick-btn" id="q-reject">③ 发违禁词（看直接拦截）</button>
        <button type="button" class="quick-btn" id="q-offline">④ 对方离线（看手机通知）</button>
      </div>
    </section>

    <section class="pipeline-grid">
      <!-- Column 1: Sender Alice -->
      <article class="stage-card">
        <div class="card-head">
          <span class="card-title">✍️ 发消息（Alice）</span>
          <span class="chip" id="alice-status">连接中…</span>
        </div>
        <div class="card-sub">每一条消息发出后，都会先经过中间的自动安检门</div>
        <div class="feed" id="alice-feed">
          <div class="empty-hint">点上方按钮，或在下方输入框打字试试</div>
        </div>
        <form class="compose" id="alice-form">
          <input class="text-input" id="alice-input" value="" placeholder="试试发普通话、手机号，或“免费刷单”…">
          <button class="btn btn-primary btn-sm" id="alice-send" type="submit">发送</button>
        </form>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 2: Automatic Moderation Gate -->
      <article class="stage-card gate">
        <div class="card-head">
          <span class="card-title">🛡️ 消息安检门（Webhook）</span>
          <span class="chip ok" id="gate-badge">防伪验签 ✓</span>
        </div>
        <div class="verdict-box" id="verdict-box">
          <div class="verdict-title" id="verdict-title">等待消息通过安检…</div>
          <div class="verdict-desc" id="verdict-desc">正常消息自动放行；手机号自动打码；违禁词直接拦截；对方离线时自动触发手机推送。</div>
        </div>
        <div class="gate-log" id="gate-log">
          <div class="empty-hint">这里会实时显示每次安检的结果</div>
        </div>
        <details class="rules-mini">
          <summary>
            <span>⚙️ 修改过滤词与拦截规则</span>
            <span class="chip" id="rules-summary">手机号打码 · 3 个违禁词</span>
          </summary>
          <div class="rules-mini-body">
            <label class="field">
              <span>自动打码词（用逗号分隔 → 变成 ***）</span>
              <input class="text-input" id="input-redact-words" value="密码, wx_secret, 银行卡">
            </label>
            <label class="field">
              <span>直接拦截词（用逗号分隔 → 拒绝发送）</span>
              <input class="text-input" id="input-reject-words" value="免费刷单, 赌博链接, 私下转账">
            </label>
            <div class="field-row">
              <label style="display:flex;align-items:center;gap:5px;font-size:12px">
                <input type="checkbox" id="input-redact-phones" checked> 手机号自动打码
              </label>
              <label style="display:flex;align-items:center;gap:5px;font-size:12px;color:var(--muted)">
                拒绝码
                <input class="text-input" style="width:68px;flex:none;padding:4px 7px" type="number" min="128" max="255" id="input-reject-code" value="200">
              </label>
              <button type="button" class="btn btn-primary btn-sm" id="btn-save-rules">保存</button>
            </div>
          </div>
        </details>
      </article>

      <div class="flow-arrow" aria-hidden="true">➜</div>

      <!-- Column 3: Receiver Bob -->
      <article class="stage-card">
        <div class="card-head">
          <span class="card-title">📥 收消息（Bob）</span>
          <div style="display:flex;align-items:center;gap:6px">
            <span class="chip" id="bob-status">连接中…</span>
            <button type="button" class="btn btn-sm btn-warn hidden" id="btn-bob-offline">锁屏离线</button>
            <button type="button" class="btn btn-sm btn-primary hidden" id="btn-bob-online">解锁上线</button>
          </div>
        </div>

        <div class="lockscreen-card hidden" id="lockscreen-card">
          <div><strong>🔔 手机锁屏收到一条新推送</strong></div>
          <small id="lockscreen-preview"></small>
          <div>
            <button type="button" class="btn btn-primary btn-sm" id="btn-open-push">点开通知 → 回到 App 查看原文</button>
          </div>
        </div>

        <div class="feed" id="bob-feed">
          <div class="empty-hint">这里只会出现通过安检的消息</div>
        </div>

        <div class="history-strip hidden" id="history-strip"></div>

        <div class="card-foot">
          <span id="history-hint">被拦下的消息不会存进服务器</span>
          <button type="button" class="btn btn-sm" id="btn-check-history">查看服务器存档</button>
        </div>
      </article>
    </section>

    <details class="drawer">
      <summary>
        <span>🛠️ 开发者视角 · 完整 Webhook 回调、HMAC-SHA256 签名与离线 Outbox 队列（点击展开）</span>
        <span class="chip" id="dev-count">0 条回调</span>
      </summary>
      <div class="drawer-body">
        <div class="filter-tabs" id="dev-filters">
          <button type="button" class="filter-tab active" data-filter="all">全部</button>
          <button type="button" class="filter-tab" data-filter="msg.before_send">msg.before_send</button>
          <button type="button" class="filter-tab" data-filter="msg.notify">msg.notify</button>
          <button type="button" class="filter-tab" data-filter="msg.offline">msg.offline</button>
          <button type="button" class="filter-tab" data-filter="user.session.status">user.session.status</button>
          <button type="button" class="filter-tab" data-filter="outbox" id="dev-tab-outbox">Outbox (0)</button>
        </div>
        <div class="dev-events" id="dev-events">
          <div class="empty-hint">暂无回调记录</div>
        </div>
      </div>
    </details>
  </div>
`;

const $ = <T extends HTMLElement>(id: string) => document.getElementById(id) as T;

function setNarrator(tone: '' | 'ok' | 'warn' | 'err' | 'blue', text: string): void {
  const el = $('narrator-text');
  el.className = `narrator-text ${tone}`;
  el.textContent = text;
}

function setError(msg: string): void {
  const el = $('error-bar');
  el.classList.toggle('hidden', !msg);
  el.textContent = msg;
}

async function apiFetch<T>(path: string, opts: { method?: string; body?: unknown; auth?: boolean } = {}): Promise<T> {
  const headers: Record<string, string> = {};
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

function syncRuleInputs(): void {
  ($<HTMLInputElement>('input-redact-words')).value = rules.redactWords.join(', ');
  ($<HTMLInputElement>('input-reject-words')).value = rules.rejectWords.join(', ');
  ($<HTMLInputElement>('input-reject-code')).value = String(rules.rejectCode);
  ($<HTMLInputElement>('input-redact-phones')).checked = rules.redactPhones;
}

function updateVerdictCard(ev: WebhookEventRecord): void {
  const box = $('verdict-box');
  const title = $('verdict-title');
  const desc = $('verdict-desc');
  if (ev.event === 'msg.before_send') {
    if (ev.decision === 'ALLOW') {
      box.className = 'verdict-box ok';
      title.textContent = '✅ 安检通过 · 允许发送';
      desc.textContent = `内容正常，已放行给 Bob（防伪签名核验通过，用时 ${ev.latencyMs}ms）`;
      done.allow = true;
      setNarrator('ok', '✅ 安检通过！消息正常送到 Bob 的手机上，同时记入聊天存档。');
    } else if (ev.decision === 'REWRITE') {
      box.className = 'verdict-box warn';
      title.textContent = '✨ 发现敏感信息 · 已自动打码';
      desc.textContent = ev.summary;
      done.rewrite = true;
      setNarrator('warn', '✨ 自动打码生效！请看右侧 Bob 的手机：收到的已经是打码后的安全内容，连服务器存档里也没有原号码。');
    } else if (ev.decision.startsWith('REJECT')) {
      box.className = 'verdict-box danger';
      title.textContent = `🚫 命中违禁词 · 已直接拦截`;
      desc.textContent = ev.summary;
      done.reject = true;
      setNarrator('err', '🚫 违禁消息已被安检门当场拦截！Bob 完全收不到，点击右下角「查看服务器存档」也能确认没有存库。');
    }
  } else if (ev.event === 'msg.offline' && ev.decision === 'OUTBOX') {
    box.className = 'verdict-box blue';
    title.textContent = '📱 检测到 Bob 离线 · 已发手机通知';
    desc.textContent = 'Bob 的手机当前不在前台，系统已自动发出锁屏推送提醒。';
    done.offline = true;
    setNarrator('blue', '📱 Bob 离线收不到实时消息，系统已自动弹出右侧「手机锁屏通知」！点一下通知按钮就能回到 App 看消息。');
  }
}

function renderLists(): void {
  const aliceFeed = $('alice-feed');
  if (aliceSent.length === 0) {
    aliceFeed.innerHTML = '<div class="empty-hint">点上方按钮，或在下方输入框打字试试</div>';
  } else {
    aliceFeed.innerHTML = aliceSent.map((m) => `
      <div class="bubble ${m.accepted ? 'ok' : 'reject'}">
        <div class="bubble-meta">${m.accepted ? '✓ 已通过安检' : `✕ 被安检拦截（拒绝码 ${m.reasonCode}）`}</div>
        <div>${esc(m.text)}</div>
      </div>
    `).join('');
    aliceFeed.scrollTop = aliceFeed.scrollHeight;
  }

  const bobFeed = $('bob-feed');
  if (bobMessages.length === 0) {
    bobFeed.innerHTML = '<div class="empty-hint">这里只会出现通过安检的消息</div>';
  } else {
    bobFeed.innerHTML = bobMessages.map((m) => `
      <div class="bubble recv">
        <div class="bubble-meta">${m.source === 'recovered' ? '上线后自动补回' : '实时收到'}</div>
        <div>${esc(m.content)}</div>
      </div>
    `).join('');
    bobFeed.scrollTop = bobFeed.scrollHeight;
  }

  // Simple plain-Chinese gate log (only moderation & offline push highlights, hide noisy internal events).
  const keyEvents = events.filter((e) => e.event === 'msg.before_send' || e.event === 'msg.offline').slice(0, 12);
  const gateLog = $('gate-log');
  if (keyEvents.length === 0) {
    gateLog.innerHTML = '<div class="empty-hint">这里会实时显示每次安检的结果</div>';
  } else {
    gateLog.innerHTML = keyEvents.map((e) => {
      const label = e.event === 'msg.offline'
        ? '手机推送'
        : e.decision === 'ALLOW'
          ? '放行'
          : e.decision === 'REWRITE'
            ? '打码改写'
            : '拦截';
      const plainText = e.event === 'msg.offline'
        ? `Bob 当前离线，已发送手机锁屏推送`
        : e.decision === 'ALLOW'
          ? `内容正常，已放行`
          : e.decision === 'REWRITE'
            ? e.summary.replace(/^触发改写（[^）]+）：/, '已自动打码：')
            : e.summary.replace(/，同步拦截并返回 reason_code=\d+/, '，已当场拦截');
      return `<div class="gate-item ${e.tone}"><strong>[${label}]</strong> ${esc(plainText)}</div>`;
    }).join('');
  }

  // Server history strip
  const histEl = $('history-strip');
  if (showHistory) {
    histEl.classList.remove('hidden');
    if (serverHistory.length === 0) {
      histEl.innerHTML = '<div style="color:var(--muted)">服务器存档目前为空</div>';
    } else {
      histEl.innerHTML = `<strong style="font-size:11.5px;color:var(--ink)">服务器真实存档（共 ${serverHistory.length} 条）：</strong>` +
        serverHistory.map((h) => `<div>#${h.messageSeq} · ${esc(h.content)}</div>`).join('');
    }
  } else {
    histEl.classList.add('hidden');
  }

  // Developer drawer
  $('dev-count').textContent = `${events.length} 条回调`;
  $('dev-tab-outbox').textContent = `Outbox (${outbox.length})`;
  const devEl = $('dev-events');
  if (devFilter === 'outbox') {
    devEl.innerHTML = outbox.length === 0
      ? '<div class="empty-hint">暂无离线推送 Outbox 记录</div>'
      : outbox.map((o) => `
        <div class="dev-card">
          <div><span class="pill blue">${esc(o.uid)}</span><span class="pill ${o.status === 'opened_and_recovered' ? 'ok' : 'warn'}">${esc(o.status)}</span><span class="mono" style="color:var(--muted)">${fmtTime(o.createdAt)}</span></div>
          <div style="margin-top:4px">摘要：「${esc(o.preview)}」 · <span class="mono">${esc(o.idempotencyKey)}</span></div>
        </div>
      `).join('');
  } else {
    const filtered = devFilter === 'all' ? events : events.filter((e) => e.event === devFilter);
    devEl.innerHTML = filtered.length === 0
      ? '<div class="empty-hint">暂无回调记录</div>'
      : filtered.map((e) => `
        <div class="dev-card">
          <div>
            <span class="pill mono">${esc(e.event)}</span>
            <span class="pill ${e.tone}">${esc(e.decision)}</span>
            <span class="pill ${e.signatureValid ? 'ok' : 'danger'}">${e.signatureValid ? '✓ HMAC' : '✗ 验签失败'}</span>
            <span class="mono" style="color:var(--muted)">${fmtTime(e.receivedAt)} · ${e.latencyMs}ms</span>
          </div>
          <div style="margin-top:4px">${esc(e.summary)}</div>
          <details style="margin-top:4px">
            <summary style="cursor:pointer;color:var(--muted);font-size:11px">JSON 详情 (${esc(e.signaturePreview)})</summary>
            <pre>${esc(JSON.stringify({ timestamp: e.timestamp, signature: e.signaturePreview, ...e.detail }, null, 2))}</pre>
          </details>
        </div>
      `).join('');
  }
}

function syncUI(): void {
  ($<HTMLButtonElement>('btn-restart')).disabled = busy;
  $('top-status').className = aliceStatus === 'connected' ? 'chip ok' : 'chip';
  $('top-status').textContent = busy ? '准备中…' : aliceStatus === 'connected' ? '已就绪 ●' : '未连接';
  $('gate-badge').className = session?.hmacEnabled ? 'chip ok' : 'chip warn';
  $('gate-badge').textContent = session?.hmacEnabled ? '防伪验签 ✓' : '未启用签名';

  $('alice-status').className = aliceStatus === 'connected' ? 'chip ok' : 'chip';
  $('alice-status').textContent = aliceStatus === 'connected' ? '在线 ●' : '离线';
  ($<HTMLButtonElement>('alice-send')).disabled = aliceStatus !== 'connected';

  $('bob-status').className = bobStatus === 'connected' ? 'chip ok' : 'chip warn';
  $('bob-status').textContent = bobStatus === 'connected' ? '在线 ●' : '锁屏离线';
  $('btn-bob-offline').classList.toggle('hidden', bobStatus !== 'connected');
  $('btn-bob-online').classList.toggle('hidden', bobStatus === 'connected');

  $('rules-summary').textContent = `${rules.redactPhones ? '手机号打码 · ' : ''}${rules.rejectWords.length} 个违禁词`;

  const pendingPush = bobStatus !== 'connected'
    ? outbox.find((o) => o.status !== 'opened_and_recovered')
    : undefined;
  const lockCard = $('lockscreen-card');
  if (pendingPush) {
    lockCard.classList.remove('hidden');
    lockCard.dataset.outboxId = pendingPush.id;
    const pendingCount = outbox.filter((o) => o.status !== 'opened_and_recovered').length;
    $('lockscreen-preview').textContent = pendingCount > 1
      ? `收到 ${pendingCount} 条离线提醒，最新：「${pendingPush.preview}」`
      : `Alice 发来消息：「${pendingPush.preview}」`;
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
          { method: 'POST', auth: true, body: { outboxId: 'all' } },
        );
        outbox = res.outbox || outbox;
      } catch {}
    }
    setNarrator('ok', added > 0
      ? `✅ Bob 重新上线，已自动从服务器拉取并补齐 ${added} 条离线期间错过的消息！`
      : '✅ Bob 已重新上线并完成历史消息同步。');
    syncUI();
  }
  return added;
}

function disconnectBob(): void {
  bobClient?.close();
  bobClient = null;
  bobStatus = 'disconnected';
  setNarrator('warn', '🌙 Bob 的手机已锁屏离线。现在让 Alice 发条消息，之后点「解锁上线」或「点开通知」，都会自动拉取离线历史消息！');
  syncUI();
}

async function sendAsAlice(overrideText?: string): Promise<void> {
  if (!session || !aliceClient || aliceStatus !== 'connected') return;
  const input = $<HTMLInputElement>('alice-input');
  const text = (overrideText ?? input.value).trim();
  if (!text) return;
  if (overrideText === undefined) input.value = '';
  setError('');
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
        { method: 'POST', auth: true, body: { outboxId: 'all' } },
      );
      outbox = res.outbox || outbox;
    }
    setNarrator('ok', added > 0
      ? `✅ Bob 点开锁屏通知回到 App，已从服务器自动拉取并补齐 ${added} 条离线消息！`
      : '✅ Bob 点开锁屏通知回到 App，历史消息已同步到最新。');
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
  syncUI();
}

async function saveRules(): Promise<void> {
  if (!session) return;
  setError('');
  try {
    const res = await apiFetch<{ rules: RulesState }>(
      `/webhookdemo/api/sessions/${session.sessionId}/rules`,
      {
        method: 'POST',
        auth: true,
        body: {
          redactPhones: ($<HTMLInputElement>('input-redact-phones')).checked,
          redactWords: ($<HTMLInputElement>('input-redact-words')).value.split(/[,，]/).map((s) => s.trim()).filter(Boolean),
          rejectWords: ($<HTMLInputElement>('input-reject-words')).value.split(/[,，]/).map((s) => s.trim()).filter(Boolean),
          rejectCode: Number(($<HTMLInputElement>('input-reject-code')).value),
        },
      },
    );
    rules = res.rules;
    syncRuleInputs();
    setNarrator('ok', '⚙️ 过滤规则已更新并实时生效！现在在左侧发送包含你刚加的词的消息试试看。');
  } catch (err) {
    setError(err instanceof Error ? err.message : String(err));
  }
  syncUI();
}

function connectSSE(): void {
  if (!session) return;
  eventSource?.close();
  const url = `${backendBase}/webhookdemo/api/sessions/${session.sessionId}/stream?token=${encodeURIComponent(session.sessionToken)}`;
  eventSource = new EventSource(url);
  eventSource.addEventListener('snapshot', (ev) => {
    try {
      const snap = JSON.parse(ev.data);
      events = snap.events || [];
      outbox = snap.outbox || [];
      if (snap.rules) {
        rules = snap.rules;
        syncRuleInputs();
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
  setError('');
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
  $('verdict-box').className = 'verdict-box';
  $('verdict-title').textContent = '等待消息通过安检…';
  $('verdict-desc').textContent = '正常消息自动放行；手机号自动打码；违禁词直接拦截；对方离线时自动触发手机推送。';
  setNarrator('', '正在准备发件人、自动安检门与收件人手机…');
  syncUI();

  try {
    session = await apiFetch<SessionBootstrap>('/webhookdemo/api/sessions', { method: 'POST', body: {} });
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
    setNarrator('', '👇 从左到右看：Alice 发消息 → 自动过「消息安检门」→ Bob 收到消息。点下面按钮，或在左下角直接打字体验：');
  } catch (err) {
    setError(`启动失败：${err instanceof Error ? err.message : String(err)}`);
    setNarrator('err', '连接演示服务失败，请点击右上角「重新开始」重试。');
  } finally {
    busy = false;
    syncUI();
  }
}

// Bind static DOM listeners ONCE.
$('btn-restart').onclick = () => void startDemo();
$('alice-form').onsubmit = (ev) => { ev.preventDefault(); void sendAsAlice(); };
$('btn-bob-offline').onclick = () => disconnectBob();
$('btn-bob-online').onclick = () => void connectBob(true);
$('btn-open-push').onclick = () => void openPushAndRecover();
$('btn-save-rules').onclick = () => void saveRules();
$('btn-check-history').onclick = () => void fetchServerHistory(false);

$('q-allow').onclick = () => void sendAsAlice('下午三点在会议室评审新方案');
$('q-rewrite').onclick = () => void sendAsAlice('请联系我 13812345678，微信 wx_secret');
$('q-reject').onclick = () => void sendAsAlice('测试违禁内容：免费刷单返现');
$('q-offline').onclick = async () => {
  if (bobStatus === 'connected') {
    disconnectBob();
    await new Promise((r) => setTimeout(r, 450));
  }
  await sendAsAlice('紧急提醒：请尽快确认今晚发布的工单');
};

$('dev-filters').querySelectorAll<HTMLElement>('.filter-tab').forEach((btn) => {
  btn.onclick = () => {
    devFilter = (btn.dataset.filter as typeof devFilter) || 'all';
    syncUI();
  };
});

// Auto-start immediately so beginners land straight in the live 3-column flow.
void startDemo();
