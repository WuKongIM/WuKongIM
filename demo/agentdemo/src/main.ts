import { WKIM, WKIMEvent } from 'easyjssdk';
import './style.css';
import { demoHomeURL } from '../../shared/home';
import '../../shared/home.css';
import {
  initDemoLocale,
  getDemoLocale,
  onDemoLocaleChange,
  renderLanguageSwitcherHTML,
  bindLanguageSwitcher,
  demoLangHeaders,
  LANGUAGE_SWITCHER_ARIA,
} from '../../shared/i18n';
import {
  t,
  statusLabel,
  toolLabel,
  msgStatusLabel,
  type Messages,
  type MessageStreamStatus,
} from './i18n';

initDemoLocale();

type Conversation = { id: string; channelId: string; title: string; activeRunId?: string; unconfirmed?: boolean };
type Step = { id: string; name: string; args: Record<string, string>; status: string; decided?: boolean; result?: any; error?: string };
type Run = { id: string; conversationId: string; replyKey: string; question: string; status: string; paused: boolean; revision: number; error: string; steps: Step[]; createdAt: number };
type Todo = { id: string; title: string };
type Workspace = {
  id: string;
  token?: string;
  wsUrl: string;
  user: { uid: string; token: string };
  conversations: Conversation[];
  runs: Run[];
  todos: Todo[];
  config: { mode: string; url: string; model: string; keyConfigured: boolean; interval: number; failTool: boolean };
  logs: { time: string; kind: string }[];
};
type Row = { key: string; seq: string; author: string; text: string; stream: boolean; terminal: boolean; status: MessageStreamStatus; seen: Set<string> };
type LocalLog = { time: Date; kind: string; sdkError?: boolean };

class LocalizedError extends Error {
  key: keyof Messages;
  status?: number;
  constructor(key: keyof Messages, status?: number) {
    super(t(key));
    this.key = key;
    this.status = status;
  }
}

const $ = <T extends HTMLElement = HTMLElement>(selector: string) => document.querySelector<T>(selector)!;
const done = (r: Run) => ['completed', 'cancelled', 'failed'].includes(r.status);
const cache = new Map<string, Map<string, Row>>();
const drafts = new Map<string, { text: string; retry?: string }>();
const encoder = new TextEncoder();
const decoder = new TextDecoder();
const storage = 'wk-agentdemo-session';

let work: Workspace | undefined;
let capability = '';
let conversationId = '';
let online = false;
let busy = false;
let starting = false;
let restoring = false;
let generation = 0;
let configSavedVisible = false;
let lastError: { key?: keyof Messages; raw?: string } | null = null;
let backend = document.querySelector('meta[name="wk-agent-backend"]') ? location.origin : 'http://127.0.0.1:5178';
let client: WKIM | undefined;
const buffered: (() => void)[] = [];
const logs: LocalLog[] = [];

const arrow = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m6 12 6-6 6 6M12 6v13"/></svg>';
const sparkle = '<svg viewBox="0 0 24 24" aria-hidden="true"><path d="m12 3 2.8 6.2L21 12l-6.2 2.8L12 21l-2.8-6.2L3 12l6.2-2.8Z"/></svg>';

$('#app').innerHTML = `<div class="agent-app"><aside class="sidebar"><div class="brand"><span>W</span>WuKongIM</div><div class="lab-title"><span class="lab-icon">${sparkle}</span><div><h1 data-i18n="labTitle"></h1><p data-i18n="labSubtitle"></p></div></div><button id="new-conversation" class="new-button" disabled><span>＋</span><span data-i18n="newConversation"></span></button><div class="sidebar-label" data-i18n="recentConversations"></div><nav id="conversations"><p class="empty-nav"></p></nav><div class="sidebar-bottom"><div><span>◈</span><span data-i18n="builtinDocs"></span><b>3</b></div><div><span>⌘</span><span data-i18n="availableTools"></span><b>3</b></div><p data-i18n="sidebarToolsSummary"></p></div></aside>
<main class="main"><header class="topbar"><div class="topbar-title"><span class="workspace-name" data-i18n="workspaceName"></span><span class="version" data-i18n="versionBadge"></span></div><div class="header-actions"><a class="demo-home-link" data-demo-home><span aria-hidden="true">←</span><span data-i18n="backHome"></span></a>${renderLanguageSwitcherHTML()}<span id="connection"></span><button id="disconnect" disabled></button><button id="settings-button"><span data-i18n="btnSettings"></span> <span aria-hidden="true">⚙</span></button></div></header><div id="error" role="alert"></div><div id="start-card"><div><strong data-i18n="startCardTitle"></strong><p data-i18n="startCardDesc"></p></div><button id="start" class="primary"></button></div><div class="mobile-controls"><select id="conversation-select" disabled><option></option></select><button id="mobile-new" disabled>＋</button><button data-view="chat" class="active" data-i18n="mobileTabChat"></button><button data-view="inspector" data-i18n="mobileTabInspector"></button></div>
<div class="workspace" data-view="chat"><section class="chat-panel"><div class="chat-heading"><span class="agent-avatar">${sparkle}</span><div><h2 id="chat-title"></h2><p data-i18n="chatSubtitle"></p></div><span class="available"><i></i><span data-i18n="availableBadge"></span></span></div><div id="messages" role="log"></div><div class="composer-wrap"><div class="quick-actions"><button id="quick-action-1" data-question=""></button><button id="quick-action-2" data-question=""></button></div><div id="run-controls"><span id="run-status"></span><div><button id="pause" hidden></button><button id="cancel" hidden></button></div></div><form id="composer"><textarea id="question" rows="2" maxlength="1000" disabled></textarea><div class="composer-bottom"><span data-i18n="composerShortcut"></span><button id="send" class="primary" disabled>${arrow}</button></div></form><p class="composer-note" data-i18n="composerNote"></p></div></section>
<aside class="inspector"><div class="inspector-heading"><span data-i18n="inspectorTitle"></span><span>◌</span></div><div class="run-overview"><span class="eyebrow" data-i18n="currentTaskEyebrow"></span><h3 id="task-title"></h3><span id="task-status" class="status-pill"></span></div><div class="section-title"><span data-i18n="sectionToolsProgress"></span> <span id="step-count">0</span></div><ol id="timeline"><li class="empty-timeline"></li></ol><div class="todo-section"><div class="section-title"><span data-i18n="sectionTodos"></span> <span id="todo-count">0</span></div><ul id="todos"><li class="empty-todo"></li></ul></div><div class="inspector-footer"><i></i><span data-i18n="inspectorFooter"></span></div></aside></div></main></div>
<dialog id="settings"><form id="config-form"><header><div><span class="eyebrow" data-i18n="settingsEyebrow"></span><h2 data-i18n="settingsHeading"></h2></div><button type="button" id="settings-close">×</button></header><label><span data-i18n="backendUrlLabel"></span><input id="backend-url" type="url"></label><label><span data-i18n="replySourceLabel"></span><select id="mode"><option value="simulation"></option><option value="model"></option></select></label><div id="model-options" hidden><label><span data-i18n="modelUrlLabel"></span><input id="model-url" type="url"></label><label><span data-i18n="apiKeyLabel"></span><input id="model-key" type="password" autocomplete="off"></label><label><span data-i18n="modelNameLabel"></span><input id="model-name"></label><p class="hint" data-i18n="modelToolsHint"></p></div><div id="simulation-options"><label><span data-i18n="intervalLabel"></span><input id="interval" type="number" min="40" max="1000" value="45"></label><label class="check-label"><input id="fail-tool" type="checkbox"><span data-i18n="failToolLabel"></span></label></div><button id="save-config" class="primary" disabled data-i18n="btnSaveConfig"></button><p id="config-result" role="status"></p><details><summary data-i18n="logsSummary"></summary><button type="button" id="resync" disabled data-i18n="btnResync"></button><pre id="logs"></pre></details></form></dialog>`;

const selected = () => work?.conversations.find((c) => c.id === conversationId);
const current = () => work?.runs.filter((r) => r.conversationId === conversationId).sort((a, b) => b.createdAt - a.createdAt)[0];

function renderLogs() {
  const loc = getDemoLocale();
  const backendTag = t('logBackend');
  const lines = [
    ...(work?.logs || []).slice(-30).map((l) => `${l.time.slice(11, 19)} ${backendTag} ${l.kind}`),
    ...logs.map((l) => `${l.time.toLocaleTimeString(loc)} ${l.sdkError ? t('logSdkError') : l.kind}`),
  ];
  $('#logs').textContent = lines.join('\n');
}

function log(kind: string, sdkError = false) {
  logs.push({ time: new Date(), kind, sdkError });
  if (logs.length > 120) logs.shift();
  renderLogs();
}

function renderError() {
  if (!lastError) {
    $('#error').textContent = '';
    return;
  }
  $('#error').textContent = lastError.key ? t(lastError.key) : (lastError.raw || t('errGeneric'));
}

function error(value: unknown) {
  if (value instanceof LocalizedError) {
    lastError = { key: value.key };
  } else if (value instanceof Error && value.message) {
    lastError = { raw: value.message };
  } else {
    lastError = { key: 'errGeneric' };
  }
  renderError();
}

function save() {
  if (work) sessionStorage.setItem(storage, JSON.stringify({ backend, capability, conversationId }));
}

function reset() {
  generation++;
  client?.destroy();
  client = undefined;
  work = undefined;
  online = false;
  capability = '';
  conversationId = '';
  buffered.length = 0;
  cache.clear();
  drafts.clear();
  configSavedVisible = false;
  sessionStorage.removeItem(storage);
  for (const id of ['messages', 'conversations', 'conversation-select']) $(`#${id}`).replaceChildren();
  $<HTMLTextAreaElement>('#question').value = '';
  $<HTMLInputElement>('#model-key').value = '';
  render();
}

function bindQuestionButton(button: HTMLButtonElement) {
  button.onclick = () => {
    $<HTMLTextAreaElement>('#question').value = button.dataset.question || '';
    void submit();
  };
}

function renderWelcome() {
  const box = $('#messages');
  box.innerHTML = `<div class="welcome"><span>${sparkle}</span><h2></h2><p><span class="welcome-line-1"></span><br><span class="welcome-line-2"></span></p><div class="suggestions"><button data-question=""><span aria-hidden="true">◈</span><strong></strong><small></small></button><button data-question=""><span aria-hidden="true">✓</span><strong></strong><small></small></button></div></div>`;
  box.querySelector('.welcome h2')!.textContent = t('welcomeTitle');
  box.querySelector('.welcome-line-1')!.textContent = t('welcomeLine1');
  box.querySelector('.welcome-line-2')!.textContent = t('welcomeLine2');
  const buttons = box.querySelectorAll<HTMLButtonElement>('.suggestions button');
  if (buttons[0]) {
    buttons[0].dataset.question = t('suggestion1Question');
    buttons[0].querySelector('strong')!.textContent = t('suggestion1Title');
    buttons[0].querySelector('small')!.textContent = t('suggestion1Desc');
    bindQuestionButton(buttons[0]);
  }
  if (buttons[1]) {
    buttons[1].dataset.question = t('suggestion2Question');
    buttons[1].querySelector('strong')!.textContent = t('suggestion2Title');
    buttons[1].querySelector('small')!.textContent = t('suggestion2Desc');
    bindQuestionButton(buttons[1]);
  }
}

function applyStaticI18n() {
  const loc = getDemoLocale();
  document.title = t('pageTitle');
  document.querySelectorAll<HTMLElement>('[data-i18n]').forEach((el) => {
    const key = el.dataset.i18n as keyof Messages;
    if (key) el.textContent = t(key);
  });

  const langSelect = document.querySelector<HTMLSelectElement>('select[data-demo-lang-select]');
  if (langSelect) {
    langSelect.value = loc;
    langSelect.setAttribute('aria-label', LANGUAGE_SWITCHER_ARIA[loc]);
  }

  $('#conversations').setAttribute('aria-label', t('conversationsAria'));
  $('#conversation-select').setAttribute('aria-label', t('mobileSelectAria'));
  $('#mobile-new').setAttribute('aria-label', t('mobileNewAria'));
  $('.chat-panel').setAttribute('aria-label', t('chatPanelAria'));
  $('#messages').setAttribute('aria-label', t('messagesAria'));
  $('.inspector').setAttribute('aria-label', t('inspectorAria'));

  const q1 = $<HTMLButtonElement>('#quick-action-1');
  q1.textContent = `◈ ${t('quickAction1')}`;
  q1.dataset.question = t('suggestion1Question');
  const q2 = $<HTMLButtonElement>('#quick-action-2');
  q2.textContent = `＋ ${t('quickAction2')}`;
  q2.dataset.question = t('suggestion2Question');

  const questionEl = $<HTMLTextAreaElement>('#question');
  questionEl.setAttribute('aria-label', t('questionAria'));
  questionEl.placeholder = t('questionPlaceholder');
  $('#send').setAttribute('aria-label', t('sendAria'));
  $('#cancel').textContent = t('btnCancel');

  $('#settings-close').setAttribute('aria-label', t('settingsCloseAria'));
  $('#backend-url').setAttribute('aria-label', t('backendUrlLabel'));
  $('#mode').setAttribute('aria-label', t('replySourceLabel'));
  const simOpt = $<HTMLOptionElement>('#mode option[value="simulation"]');
  const modelOpt = $<HTMLOptionElement>('#mode option[value="model"]');
  simOpt.textContent = t('modeSimulation');
  modelOpt.textContent = t('modeModel');
  const modelUrl = $<HTMLInputElement>('#model-url');
  modelUrl.setAttribute('aria-label', t('modelUrlLabel'));
  modelUrl.placeholder = t('modelUrlPlaceholder');
  const modelKey = $<HTMLInputElement>('#model-key');
  modelKey.setAttribute('aria-label', t('apiKeyLabel'));
  modelKey.placeholder = work?.config.keyConfigured ? t('apiKeyPlaceholderConfigured') : t('apiKeyPlaceholder');
  const modelName = $<HTMLInputElement>('#model-name');
  modelName.setAttribute('aria-label', t('modelNameAria'));
  modelName.placeholder = t('modelNamePlaceholder');
  $('#interval').setAttribute('aria-label', t('intervalLabel'));
  $('#config-result').textContent = configSavedVisible ? t('configSaved') : '';
}

$<HTMLAnchorElement>('[data-demo-home]').href = demoHomeURL();
bindLanguageSwitcher(document);
onDemoLocaleChange(() => {
  applyStaticI18n();
  renderError();
  renderLogs();
  render();
});

async function api(path: string, body?: Record<string, unknown>): Promise<any> {
  const headers: Record<string, string> = {
    'content-type': 'application/json',
    ...demoLangHeaders(),
  };
  if (capability) headers.Authorization = `Bearer ${capability}`;
  const payloadBody = body === undefined ? undefined : JSON.stringify({ ...body, lang: getDemoLocale() });
  let response: Response;
  try {
    response = await fetch(backend + '/agentdemo/api' + path, {
      method: body === undefined ? 'GET' : 'POST',
      headers,
      body: payloadBody,
      signal: AbortSignal.timeout(30000),
    });
  } catch {
    throw new LocalizedError('errBackendUnreachable');
  }
  let value: any;
  try {
    value = await response.json();
  } catch {
    throw new LocalizedError('errBackendRequired');
  }
  if (!response.ok) {
    if (response.status === 401) reset();
    if (typeof value?.error === 'string' && value.error) {
      throw Object.assign(Error(value.error), { status: response.status });
    }
    throw new LocalizedError('errActionFailed', response.status);
  }
  if (path !== '/config') log('HTTP ' + path);
  return value;
}

function mergeRun(next: Run) {
  if (!work) return;
  const old = work.runs.find((r) => r.id === next.id);
  if (old && old.revision > next.revision) return;
  if (old) Object.assign(old, next);
  else work.runs.push(next);
  for (const step of next.steps) {
    if (step.result?.todo && !work.todos.some((item) => item.id === step.result.todo.id)) {
      work.todos.push(step.result.todo);
    }
  }
}

function update(next: Workspace) {
  if (work?.id === next.id) {
    next.runs = next.runs.map((r) => {
      const old = work!.runs.find((v) => v.id === r.id);
      return old && old.revision > r.revision ? old : r;
    });
    next.todos = [...next.todos, ...work.todos.filter((item) => !next.todos.some((n) => n.id === item.id))];
  }
  work = next;
  conversationId ||= next.conversations[0].id;
  save();
  renderLogs();
  render();
}

function rows(c: Conversation) {
  let values = cache.get(c.id);
  if (!values) {
    values = new Map();
    cache.set(c.id, values);
  }
  return values;
}

function row(c: Conversation, key: string) {
  const values = rows(c);
  let item = values.get(key);
  if (!item) {
    item = { key, seq: '0', author: '', text: '', stream: false, terminal: false, status: '', seen: new Set() };
    values.set(key, item);
  }
  if (values.size > 100) {
    const oldest = [...values.values()].sort((a, b) => Number(BigInt(a.seq) - BigInt(b.seq)))[0];
    if (oldest.key !== key) values.delete(oldest.key);
  }
  return item;
}

const payload = (value: any) => (
  typeof value === 'string'
    ? JSON.parse(decoder.decode(Uint8Array.from(atob(value), (c) => c.charCodeAt(0))))
    : value || {}
);

function ordinary(message: any) {
  if (!work) return;
  const c = work.conversations.find((item) => item.channelId === (message.channelId || message.channel_id));
  if (!c) return;
  const body = payload(message.payload);
  if (body.agent) {
    mergeRun(body.agent);
    return;
  }
  const key = message.clientMsgNo || message.client_msg_no;
  if (!key) return;
  const item = row(c, key);
  item.seq = String(message.messageSeq || message.message_seq || item.seq);
  item.author = message.fromUid || message.from_uid;
  item.stream = typeof message.setting === 'number' ? !!(message.setting & 2) : !!message.setting?.stream;
  if (!item.stream) item.text = body.content || '';
  const projection = message.event_meta?.events?.find((e: any) => e.event_key === 'main');
  if (projection && (!item.terminal || ['closed', 'cancelled', 'error'].includes(projection.status))) {
    item.stream = true;
    item.text = projection.snapshot?.text || item.text;
    item.terminal = !!message.event_meta.completed || ['closed', 'cancelled', 'error'].includes(projection.status);
    const statusMap: Record<string, MessageStreamStatus> = { closed: 'done', cancelled: 'cancelled', error: 'error' };
    item.status = statusMap[projection.status] || 'generating';
  }
  if (item.stream && !item.status) item.status = 'generating';
}

function event(value: any) {
  if (!work || !value.type?.startsWith('stream.')) return;
  const data = value.data;
  const c = work.conversations.find((item) => item.channelId === data?.channel_id);
  if (!c || data.channel_type !== 2 || !data.client_msg_no || (data.event_key !== 'main' && value.type !== 'stream.finish')) return;
  const item = row(c, data.client_msg_no);
  if (item.seen.has(value.id)) return;
  if (item.seen.size >= 2048) item.seen.delete(item.seen.values().next().value!);
  item.seen.add(value.id);
  item.stream = true;
  item.author = data.from_uid;
  item.seq = String(data.message_seq || item.seq);
  const p = data.payload || {};
  if (value.type === 'stream.delta' && !item.terminal) {
    const text = encoder.encode(item.text);
    const delta = encoder.encode(p.delta || '');
    const offset = data.text_offset ?? text.length;
    if (offset > text.length) item.status = 'gap';
    else if (offset + delta.length > text.length) item.text += decoder.decode(delta.slice(text.length - offset));
  }
  if (['stream.cancel', 'stream.error', 'stream.finish'].includes(value.type)) {
    if (typeof p.snapshot?.text === 'string') item.text = p.snapshot.text;
    item.status = value.type === 'stream.cancel'
      ? 'cancelled'
      : value.type === 'stream.error'
        ? 'error'
        : ['cancelled', 'error'].includes(item.status)
          ? item.status
          : 'done';
    item.terminal = true;
  }
  log('SDK ' + value.type);
  render();
}

function render() {
  const c = selected();
  const run = current();
  const running = !!run && !done(run);

  $('#start-card').hidden = !!work;
  $('#start').toggleAttribute('disabled', starting);
  $('#start').textContent = starting ? t('btnStarting') : t('btnStart');

  $('#connection').textContent = online ? t('connOnline') : work ? t('connOffline') : t('connDisconnected');
  $('#connection').classList.toggle('online', online);
  $('#disconnect').textContent = online ? t('btnDisconnect') : t('btnReconnect');
  $('#disconnect').toggleAttribute('disabled', !work || busy);

  for (const id of ['question', 'send']) {
    $(`#${id}`).toggleAttribute('disabled', !work || !online || restoring || busy || running || !!c?.unconfirmed);
  }
  for (const id of ['new-conversation', 'mobile-new']) {
    $(`#${id}`).toggleAttribute('disabled', !work || busy);
  }
  $('#conversation-select').toggleAttribute('disabled', !work || busy);

  $('#pause').hidden = $('#cancel').hidden = !running;
  $('#pause').textContent = run?.paused ? t('btnResume') : t('btnPause');
  $('#cancel').textContent = t('btnCancel');
  for (const id of ['pause', 'cancel']) $(`#${id}`).toggleAttribute('disabled', busy || !online);

  $('#run-status').textContent = run?.error
    || (!online && work ? t('runOfflineNotice') : running ? statusLabel(run!.status) : t('runReady'));
  $('#chat-title').textContent = c?.title || t('chatTitleDefault');
  $('#task-title').textContent = run?.question || t('taskTitleIdle');
  $('#task-status').textContent = run ? statusLabel(run.status) : t('taskStatusReady');
  $('#task-status').dataset.status = run?.status || '';
  $('#step-count').textContent = String(run?.steps.length || 0);
  $('#todo-count').textContent = String(work?.todos.length || 0);

  const timeline = $('#timeline');
  timeline.replaceChildren();
  for (const step of run?.steps || []) {
    const li = document.createElement('li');
    li.dataset.status = step.status;
    li.innerHTML = '<span class="step-dot"></span><div><strong></strong><small></small></div>';
    li.querySelector('strong')!.textContent = toolLabel(step.name);
    li.querySelector('small')!.textContent = statusLabel(step.status);
    timeline.append(li);
  }
  if (!timeline.childNodes.length) {
    const li = document.createElement('li');
    li.className = 'empty-timeline';
    li.textContent = t('emptyTimeline');
    timeline.append(li);
  }

  const todos = $('#todos');
  todos.replaceChildren();
  for (const todo of work?.todos || []) {
    const li = document.createElement('li');
    li.textContent = '□ ' + todo.title;
    li.dataset.todoId = todo.id;
    todos.append(li);
  }
  if (!todos.childNodes.length) {
    const li = document.createElement('li');
    li.className = 'empty-todo';
    li.textContent = t('emptyTodo');
    todos.append(li);
  }

  $('#backend-url').toggleAttribute('disabled', !!work || starting);
  $('#save-config').toggleAttribute('disabled', !work || busy || work.runs.some((r) => !done(r)));
  $('#resync').toggleAttribute('disabled', !work || busy);

  if (work) {
    renderConversations();
    renderChat();
  } else {
    const nav = $('#conversations');
    nav.innerHTML = '<p class="empty-nav"></p>';
    nav.querySelector('.empty-nav')!.textContent = t('emptyNav');
    const select = $<HTMLSelectElement>('#conversation-select');
    select.replaceChildren(new Option(t('defaultConversationTitle'), ''));
    renderWelcome();
  }

  document.querySelectorAll<HTMLButtonElement>('[data-question]').forEach((b) => {
    b.disabled = !work || busy || running || !online;
  });
}

function renderConversations() {
  const nav = $('#conversations');
  nav.replaceChildren();
  for (const c of [...work!.conversations].reverse()) {
    const b = document.createElement('button');
    b.dataset.conversationId = c.id;
    b.textContent = '◌ ' + c.title;
    b.classList.toggle('active', c.id === conversationId);
    b.onclick = () => void action(async () => {
      if (busy) return;
      switchConversation(c.id);
      await recover();
    });
    nav.append(b);
  }
  const select = $<HTMLSelectElement>('#conversation-select');
  select.replaceChildren(...work!.conversations.map((c) => new Option(c.title, c.id)));
  select.value = conversationId;
}

function toolCard(run: Run, step: Step) {
  const card = document.createElement('div');
  card.className = 'tool-card';
  card.dataset.callId = step.id;
  card.dataset.status = step.status;
  card.innerHTML = '<div class="tool-header"><span class="tool-symbol">⌘</span><strong></strong><span class="tool-status"></span></div><p class="tool-input"></p><div class="tool-output"></div>';
  card.querySelector('strong')!.textContent = toolLabel(step.name);
  card.querySelector('.tool-status')!.textContent = statusLabel(step.status);
  card.querySelector('.tool-input')!.textContent = step.args.title || step.args.query || t('toolInputDefaultTodos');
  const output = card.querySelector('.tool-output')!;
  if (step.result?.documents) {
    for (const doc of step.result.documents) {
      const item = document.createElement('details');
      item.dataset.documentId = doc.id;
      const summary = document.createElement('summary');
      summary.textContent = '◈ ' + doc.title;
      const p = document.createElement('p');
      p.textContent = doc.content;
      item.append(summary, p);
      output.append(item);
    }
    if (!step.result.documents.length) output.textContent = t('toolNoDocs');
  } else if (step.result?.todo) {
    output.textContent = t('toolTodoCreated');
  } else if (step.result?.todos) {
    output.textContent = step.result.todos.map((item: Todo) => item.title).join('\n') || t('toolNoTodos');
  } else if (step.status === 'rejected') {
    output.textContent = t('toolRejectedNotice');
  } else if (step.error) {
    output.textContent = step.error;
  }
  if (step.status === 'awaiting_approval') {
    const actions = document.createElement('div');
    actions.className = 'approval-actions';
    const note = document.createElement('p');
    note.textContent = t('toolApprovalPrompt');
    actions.append(note);
    for (const [allow, title] of [[true, t('btnApprove')], [false, t('btnReject')]] as const) {
      const b = document.createElement('button');
      b.textContent = title;
      b.className = allow ? 'primary' : 'secondary';
      b.disabled = busy || !!step.decided || !online;
      b.onclick = () => void control('/approve', run, { callId: step.id, allow });
      actions.append(b);
    }
    card.append(actions);
  }
  return card;
}

function renderChat() {
  const c = selected();
  if (!c) return;
  const box = $('#messages');
  const atEnd = box.scrollHeight - box.scrollTop - box.clientHeight < 100;
  const position = box.scrollTop;
  const expanded = new Set(
    [...box.querySelectorAll<HTMLDetailsElement>('details[open]')].map(
      (e) => e.closest<HTMLElement>('[data-call-id]')!.dataset.callId + ':' + e.dataset.documentId,
    ),
  );
  const values = [...rows(c).values()].sort((a, b) => Number(BigInt(a.seq) - BigInt(b.seq)));
  box.replaceChildren();
  const renderedRuns = new Set<string>();
  for (const item of values) {
    if (item.stream) {
      const run = work!.runs.find((r) => r.replyKey === item.key);
      if (run) {
        const steps = document.createElement('div');
        steps.className = 'tool-group';
        steps.dataset.runId = run.id;
        for (const step of run.steps) steps.append(toolCard(run, step));
        box.append(steps);
        renderedRuns.add(run.id);
      }
    }
    const el = document.createElement('div');
    el.className = 'message' + (item.author === work!.user.uid ? ' own' : '') + (item.stream ? ' stream-message' : '');
    el.dataset.messageKey = item.key;
    el.dataset.status = item.status;
    el.innerHTML = '<span class="message-author"></span><div class="bubble"></div><small></small>';
    el.querySelector('.message-author')!.textContent = item.author === work!.user.uid ? t('authorYou') : t('authorAgent');
    el.querySelector('.bubble')!.textContent = item.text || (
      !item.terminal && item.stream
        ? t('msgFallbackProcessing')
        : item.status === 'cancelled'
          ? t('msgFallbackCancelled')
          : item.status === 'error'
            ? t('msgFallbackFailed')
            : ''
    );
    el.querySelector('small')!.textContent = msgStatusLabel(item.status);
    box.append(el);
  }
  for (const run of work!.runs.filter((r) => r.conversationId === c.id && !renderedRuns.has(r.id) && r.steps.length)) {
    const steps = document.createElement('div');
    steps.className = 'tool-group';
    steps.dataset.runId = run.id;
    for (const step of run.steps) steps.append(toolCard(run, step));
    box.append(steps);
  }
  for (const details of box.querySelectorAll<HTMLDetailsElement>('details')) {
    details.open = expanded.has(details.closest<HTMLElement>('[data-call-id]')!.dataset.callId + ':' + details.dataset.documentId);
  }
  if (atEnd) box.scrollTop = box.scrollHeight;
  else box.scrollTop = position;
}

function switchConversation(id: string) {
  const input = $<HTMLTextAreaElement>('#question');
  drafts.set(conversationId, { text: input.value, retry: input.dataset.retryId });
  conversationId = id;
  const draft = drafts.get(id);
  input.value = draft?.text || '';
  if (draft?.retry) input.dataset.retryId = draft.retry;
  else delete input.dataset.retryId;
  save();
  render();
}

async function recover() {
  const c = selected();
  if (!c) return;
  restoring = true;
  render();
  try {
    const history = await api('/history', { conversationId: c.id });
    for (const m of history.messages || []) ordinary(m);
    for (const apply of buffered.splice(0)) apply();
  } finally {
    restoring = false;
    render();
  }
}

async function connect() {
  if (!work) return;
  const counter = ++generation;
  client?.destroy();
  buffered.length = 0;
  online = false;
  const next = WKIM.init(work.wsUrl, { uid: work.user.uid, token: work.user.token, deviceFlag: 1 }, { singleton: false });
  client = next;
  const receive = (fn: () => void) => {
    if (counter !== generation) return;
    if (!restoring) { fn(); return; }
    if (buffered.length < 512) buffered.push(() => { if (counter === generation) fn(); });
    else {
      next.disconnect();
      buffered.length = 0;
      error(new LocalizedError('errTooManyRecoveryMessages'));
    }
  };
  next.on(WKIMEvent.Message, (m) => receive(() => { ordinary(m); render(); }));
  next.on(WKIMEvent.CustomEvent, (e) => receive(() => event(e)));
  next.on(WKIMEvent.Connect, () => {
    if (counter !== generation) return;
    online = true;
    void action(async () => {
      update(await api('/state'));
      await recover();
    });
  });
  next.on(WKIMEvent.Disconnect, () => {
    if (counter === generation) { online = false; render(); }
  });
  next.on(WKIMEvent.Error, () => {
    if (counter === generation) log('SDK error', true);
  });
  await next.connect();
  render();
}

async function action(fn: () => Promise<void>) {
  lastError = null;
  renderError();
  try {
    await fn();
  } catch (e) {
    error(e);
  } finally {
    render();
  }
}

async function control(path: string, run = current(), extra: Record<string, unknown> = {}) {
  if (!run || busy) return;
  busy = true;
  render();
  try {
    await action(async () => {
      update(await api(path, { runId: run.id, requestId: crypto.randomUUID(), ...extra }));
    });
  } finally {
    busy = false;
    render();
  }
}

async function submit() {
  const input = $<HTMLTextAreaElement>('#question');
  const c = selected();
  const content = input.value.trim();
  if (!content || !c || busy || !online || (current() && !done(current()!))) return;
  const requestId = input.dataset.retryId || crypto.randomUUID();
  input.dataset.retryId = requestId;
  busy = true;
  render();
  try {
    await action(async () => {
      try {
        update(await api('/send', { conversationId: c.id, content, requestId }));
        input.value = '';
        delete input.dataset.retryId;
      } catch (e) {
        if ([400, 404, 409, 429].includes((e as { status?: number }).status || 0)) delete input.dataset.retryId;
        throw e;
      }
    });
  } finally {
    busy = false;
    render();
  }
}

$('#start').onclick = () => void action(async () => {
  starting = true;
  render();
  try {
    const next = await api('/session', {});
    capability = next.token;
    update(next);
    await connect();
  } finally {
    starting = false;
    render();
  }
});

const newConversation = () => void action(async () => {
  busy = true;
  render();
  try {
    const next = await api('/new', { requestId: crypto.randomUUID() });
    switchConversation(next.conversations.at(-1).id);
    update(next);
    await recover();
  } finally {
    busy = false;
    render();
  }
});

$('#new-conversation').onclick = $('#mobile-new').onclick = newConversation;
$<HTMLSelectElement>('#conversation-select').onchange = () => void action(async () => {
  switchConversation($<HTMLSelectElement>('#conversation-select').value);
  await recover();
});
$('#composer').onsubmit = (e) => { e.preventDefault(); void submit(); };
$('#question').onkeydown = (e) => {
  if (e.key === 'Enter' && !e.shiftKey && !e.isComposing && e.keyCode !== 229) {
    e.preventDefault();
    void submit();
  }
};
$('#question').oninput = () => { delete $('#question').dataset.retryId; };
bindQuestionButton($<HTMLButtonElement>('#quick-action-1'));
bindQuestionButton($<HTMLButtonElement>('#quick-action-2'));

$('#pause').onclick = () => void control(current()?.paused ? '/resume' : '/pause');
$('#cancel').onclick = () => void control('/cancel');
$('#disconnect').onclick = () => void action(async () => {
  if (online) client?.disconnect();
  else await connect();
});

document.querySelectorAll<HTMLButtonElement>('[data-view]').forEach((b) => {
  b.onclick = () => {
    $('.workspace').dataset.view = b.dataset.view;
    document.querySelectorAll('[data-view]').forEach((e) => e.classList.toggle('active', e === b));
  };
});

function mode() {
  const real = $<HTMLSelectElement>('#mode').value === 'model';
  $('#model-options').hidden = !real;
  $('#simulation-options').hidden = real;
}

$('#settings-button').onclick = () => {
  const c = work?.config;
  $<HTMLInputElement>('#backend-url').value = backend;
  if (c) {
    $<HTMLSelectElement>('#mode').value = c.mode;
    $<HTMLInputElement>('#model-url').value = c.url;
    $<HTMLInputElement>('#model-name').value = c.model;
    $<HTMLInputElement>('#interval').value = String(c.interval);
    $<HTMLInputElement>('#fail-tool').checked = c.failTool;
    $<HTMLInputElement>('#model-key').placeholder = c.keyConfigured ? t('apiKeyPlaceholderConfigured') : t('apiKeyPlaceholder');
  } else {
    $<HTMLInputElement>('#model-key').placeholder = t('apiKeyPlaceholder');
  }
  configSavedVisible = false;
  $('#config-result').textContent = '';
  mode();
  $<HTMLDialogElement>('#settings').showModal();
};

$('#settings-close').onclick = () => $<HTMLDialogElement>('#settings').close();
$('#settings').onclose = () => { $<HTMLInputElement>('#model-key').value = ''; };
$('#mode').onchange = mode;

$('#backend-url').onchange = () => {
  if (work) return;
  try {
    const url = new URL($<HTMLInputElement>('#backend-url').value);
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) throw Error();
    backend = url.origin;
  } catch {
    error(new LocalizedError('errInvalidBackendUrl'));
  }
};

$('#config-form').onsubmit = (e) => {
  e.preventDefault();
  void action(async () => {
    const key = $<HTMLInputElement>('#model-key').value;
    update(await api('/config', {
      mode: $<HTMLSelectElement>('#mode').value,
      url: $<HTMLInputElement>('#model-url').value,
      model: $<HTMLInputElement>('#model-name').value,
      ...(key ? { apiKey: key } : {}),
      interval: Number($<HTMLInputElement>('#interval').value),
      failTool: $<HTMLInputElement>('#fail-tool').checked,
    }));
    $<HTMLInputElement>('#model-key').value = '';
    configSavedVisible = true;
    $('#config-result').textContent = t('configSaved');
  });
};

$('#resync').onclick = () => void action(async () => {
  update(await api('/state'));
  await recover();
});

window.addEventListener('pagehide', () => {
  client?.disconnect();
  $<HTMLInputElement>('#model-key').value = '';
});

applyStaticI18n();
render();

try {
  const stored = sessionStorage.getItem(storage);
  if (stored) {
    const saved = JSON.parse(stored);
    backend = saved.backend;
    capability = saved.capability;
    conversationId = saved.conversationId;
    void action(async () => {
      update(await api('/state'));
      await connect();
    });
  }
} catch {
  sessionStorage.removeItem(storage);
}
