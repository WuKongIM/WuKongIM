import { WKIM, WKIMEvent } from '/vendor/easyjssdk.mjs';
import {
  applyCustomEvent,
  applyHistoryRecovery,
  createChatState,
  getOrderedItems,
  upsertMessageItem,
} from '/client/stream-state.mjs';

const statusEl = document.getElementById('status');
const messagesEl = document.getElementById('messages');
const composerEl = document.getElementById('composer');
const promptEl = document.getElementById('prompt');
const sendBtn = document.getElementById('send');
const stopBtn = document.getElementById('stop');

const userUid = localStorage.getItem('wk_ai_starter_uid') || `user-${crypto.randomUUID().slice(0, 8)}`;
localStorage.setItem('wk_ai_starter_uid', userUid);

let session = null;
let chatState = null;
let im = null;
let activeClientMsgNo = null;
let recovering = false;
let bufferedEvents = [];

async function postBff(path, body) {
  const res = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

function render() {
  if (!chatState) return;
  messagesEl.innerHTML = '';
  for (const item of getOrderedItems(chatState)) {
    const bubble = document.createElement('div');
    bubble.className = `msg ${item.role}`;
    bubble.textContent = item.text || (item.status === 'generating' ? '…' : '');
    const meta = document.createElement('small');
    meta.className = 'meta';
    meta.textContent =
      item.role === 'user'
        ? `You${item.messageId ? ` · #${item.messageId}` : ''}`
        : `AI · ${item.status}${item.messageId ? ` · #${item.messageId}` : ''}`;
    bubble.appendChild(meta);
    messagesEl.appendChild(bubble);
  }
  stopBtn.disabled = !activeClientMsgNo;
  sendBtn.disabled = !session || Boolean(activeClientMsgNo);
  messagesEl.scrollTop = messagesEl.scrollHeight;
}

async function recoverHistory() {
  if (!session || !chatState) return;
  recovering = true;
  bufferedEvents = [];
  statusEl.textContent = 'Recovering history…';
  try {
    const history = await postBff('/api/chat/history', {
      uid: session.uid,
      channelId: session.channelId,
      limit: 40,
    });
    applyHistoryRecovery(chatState, history.messages, bufferedEvents);
    statusEl.textContent = `Connected (${session.uid})`;
    render();
  } finally {
    recovering = false;
    bufferedEvents = [];
  }
}

async function boot() {
  session = await postBff('/api/session', { uid: userUid });
  chatState = createChatState({
    channelId: session.channelId,
    channelType: session.channelType,
    userUid: session.uid,
    assistantUid: session.assistantUid,
  });

  im = WKIM.init(
    session.wsUrl,
    { uid: session.uid, token: session.token, deviceFlag: 1 },
    { singleton: false, debugLogging: false },
  );

  const onMessage = (msg) => {
    upsertMessageItem(chatState, {
      clientMsgNo: msg.clientMsgNo,
      messageId: msg.messageId ? String(msg.messageId) : '',
      messageSeq: msg.messageSeq,
      fromUid: msg.fromUID,
      payload: msg.payload,
    });
    render();
  };

  const onCustomEvent = (event) => {
    if (recovering) {
      if (bufferedEvents.length < 2048) bufferedEvents.push(event);
      return;
    }
    const updated = applyCustomEvent(chatState, event);
    if (updated && updated.key === activeClientMsgNo && updated.finished) {
      activeClientMsgNo = null;
    }
    render();
  };

  const onConnect = () => {
    void recoverHistory().catch((err) => {
      statusEl.textContent = `Recovery failed: ${err.message}`;
    });
  };
  const onDisconnect = () => {
    statusEl.textContent = 'Reconnecting…';
  };

  im.on(WKIMEvent.Message, onMessage);
  im.on(WKIMEvent.CustomEvent, onCustomEvent);
  im.on(WKIMEvent.Connect, onConnect);
  im.on(WKIMEvent.Disconnect, onDisconnect);

  window.addEventListener(
    'pagehide',
    () => {
      im.off(WKIMEvent.Message, onMessage);
      im.off(WKIMEvent.CustomEvent, onCustomEvent);
      im.off(WKIMEvent.Connect, onConnect);
      im.off(WKIMEvent.Disconnect, onDisconnect);
      im.destroy();
    },
    { once: true },
  );

  await im.connect();
}

composerEl.addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const prompt = promptEl.value.trim();
  if (!prompt || !session || activeClientMsgNo) return;
  promptEl.value = '';
  const started = await postBff('/api/chat/send', {
    uid: session.uid,
    channelId: session.channelId,
    prompt,
  });
  activeClientMsgNo = started.clientMsgNo;
  render();
});

stopBtn.addEventListener('click', async () => {
  if (!session || !activeClientMsgNo) return;
  const target = activeClientMsgNo;
  stopBtn.disabled = true;
  await postBff('/api/chat/stop', {
    channelId: session.channelId,
    clientMsgNo: target,
  });
});

void boot().catch((err) => {
  statusEl.textContent = `Startup failed: ${err.message}`;
});
