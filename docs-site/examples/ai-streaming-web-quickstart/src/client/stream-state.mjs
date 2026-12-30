const utf8Encoder = new TextEncoder();
const utf8Decoder = new TextDecoder();
const MAX_SEEN_EVENT_IDS = 2048;

/**
 * Creates a pure-data chat state container shared by browsers and Node tests.
 */
export function createChatState({ channelId, channelType = 2, userUid, assistantUid = 'ai-assistant' }) {
  return {
    channelId,
    channelType,
    userUid,
    assistantUid,
    items: new Map(),
    orderCounter: 0,
  };
}

function ensureItem(state, key, defaults) {
  let item = state.items.get(key);
  if (!item) {
    state.orderCounter += 1;
    item = {
      key,
      role: defaults.role ?? 'assistant',
      messageId: defaults.messageId ?? '',
      messageSeq: Number(defaults.messageSeq ?? 0),
      insertOrder: state.orderCounter,
      text: defaults.text ?? '',
      status: defaults.status ?? 'generating',
      finished: Boolean(defaults.finished),
      seenEventIds: new Set(),
    };
    state.items.set(key, item);
  } else {
    if (defaults.messageId) item.messageId = defaults.messageId;
    if (defaults.messageSeq && Number(defaults.messageSeq) > 0) {
      item.messageSeq = Number(defaults.messageSeq);
    }
  }
  return item;
}

function decodeContentPayload(payload) {
  if (payload && typeof payload === 'object') {
    return typeof payload.content === 'string' ? payload.content : '';
  }
  if (typeof payload === 'string') {
    try {
      const parsed = JSON.parse(payload);
      return typeof parsed?.content === 'string' ? parsed.content : payload;
    } catch {
      return payload;
    }
  }
  return '';
}

function applyTextSnapshot(item, payload) {
  const snapshot = payload?.snapshot ?? payload;
  if (snapshot?.kind === 'text' && typeof snapshot.text === 'string') {
    item.text = snapshot.text;
  }
}

/**
 * Inserts or updates a committed user or assistant message bubble belonging to
 * this state's channel.
 */
export function upsertMessageItem(state, msg) {
  if (!msg || !msg.clientMsgNo) return null;
  if (msg.channelId !== undefined && msg.channelId !== state.channelId) return null;
  if (msg.channelType !== undefined && Number(msg.channelType) !== Number(state.channelType)) {
    return null;
  }
  const fromUid = msg.fromUid ?? msg.fromUID ?? '';
  const isUser = fromUid === state.userUid;
  const content = decodeContentPayload(msg.payload);
  if (isUser && !content) return null;

  const item = ensureItem(state, msg.clientMsgNo, {
    role: isUser ? 'user' : 'assistant',
    messageId: msg.messageId ?? '',
    messageSeq: msg.messageSeq ?? 0,
    text: content,
    status: isUser ? 'done' : 'generating',
    finished: isUser,
  });
  if (isUser) {
    item.role = 'user';
    item.text = content;
    item.status = 'done';
    item.finished = true;
  }
  return item;
}

/**
 * Applies one live `WKIMEvent.CustomEvent` frame from `easyjssdk`, deduplicating
 * `event.id` and merging UTF-8 byte offsets safely.
 */
export function applyCustomEvent(state, event) {
  if (!event || typeof event.type !== 'string' || !event.type.startsWith('stream.')) {
    return null;
  }
  const data = event.data;
  if (
    !data ||
    data.channel_id !== state.channelId ||
    Number(data.channel_type) !== Number(state.channelType) ||
    !data.client_msg_no
  ) {
    return null;
  }
  if (data.event_key && data.event_key !== 'main' && event.type !== 'stream.finish') {
    return null;
  }

  const item = ensureItem(state, data.client_msg_no, {
    role: 'assistant',
    messageSeq: data.message_seq ?? 0,
    status: 'generating',
    finished: false,
  });

  if (event.id) {
    if (item.seenEventIds.has(event.id)) {
      return item;
    }
    if (item.seenEventIds.size >= MAX_SEEN_EVENT_IDS) {
      const oldest = item.seenEventIds.values().next().value;
      if (oldest !== undefined) item.seenEventIds.delete(oldest);
    }
    item.seenEventIds.add(event.id);
  }

  const payload = data.payload ?? {};
  switch (event.type) {
    case 'stream.delta':
      if (!item.finished && typeof payload.delta === 'string' && payload.delta.length > 0) {
        const deltaBytes = utf8Encoder.encode(payload.delta);
        const currentBytes = utf8Encoder.encode(item.text);
        const offset =
          typeof data.text_offset === 'number' && data.text_offset >= 0
            ? data.text_offset
            : currentBytes.length;
        if (offset <= currentBytes.length && offset + deltaBytes.length > currentBytes.length) {
          item.text += utf8Decoder.decode(deltaBytes.slice(currentBytes.length - offset));
        }
      }
      break;
    case 'stream.snapshot':
      applyTextSnapshot(item, payload);
      break;
    case 'stream.cancel':
      applyTextSnapshot(item, payload);
      item.status = 'cancelled';
      item.finished = true;
      break;
    case 'stream.error':
      applyTextSnapshot(item, payload);
      item.status = 'error';
      item.finished = true;
      break;
    case 'stream.close':
    case 'stream.finish':
      applyTextSnapshot(item, payload);
      if (item.status !== 'cancelled' && item.status !== 'error') {
        item.status = 'done';
      }
      item.finished = true;
      break;
    default:
      break;
  }

  return item;
}

/**
 * Hydrates persisted messages + AI stream snapshots from `/api/chat/history`
 * (backed by `POST /channel/messagesync` `event_summary_mode: "full"`), then
 * replays any live messages or events buffered during recovery.
 */
export function applyHistoryRecovery(
  state,
  syncedMessages,
  bufferedEvents = [],
  bufferedMessages = [],
) {
  for (const msg of syncedMessages ?? []) {
    if (!msg?.clientMsgNo) continue;
    const isStreamReply = Boolean(msg.eventMeta) || msg.fromUid === state.assistantUid;
    if (!isStreamReply) {
      upsertMessageItem(state, msg);
      continue;
    }
    const events = Array.isArray(msg.eventMeta?.events) ? msg.eventMeta.events : [];
    const primaryLane = events.find((e) => e?.event_key === 'main') ?? events[0] ?? null;
    const snapshotText =
      typeof msg.streamText === 'string'
        ? msg.streamText
        : typeof primaryLane?.snapshot?.text === 'string'
          ? primaryLane.snapshot.text
          : decodeContentPayload(msg.payload);
    const status =
      primaryLane?.status === 'cancelled'
        ? 'cancelled'
        : primaryLane?.status === 'error'
          ? 'error'
          : msg.streamCompleted || primaryLane?.status === 'closed'
            ? 'done'
            : 'generating';

    const item = ensureItem(state, msg.clientMsgNo, {
      role: 'assistant',
      messageId: msg.messageId ?? '',
      messageSeq: msg.messageSeq ?? 0,
      text: snapshotText,
      status,
      finished: status !== 'generating',
    });
    item.role = 'assistant';
    item.messageId = msg.messageId ?? item.messageId;
    item.text = snapshotText;
    item.status = status;
    item.finished = status !== 'generating';
  }

  for (const msg of bufferedMessages) {
    upsertMessageItem(state, msg);
  }
  for (const ev of bufferedEvents) {
    applyCustomEvent(state, ev);
  }
}

/**
 * Returns chat items ordered by committed `messageSeq` (with insertion order fallback).
 */
export function getOrderedItems(state) {
  return [...state.items.values()].sort((a, b) => {
    if (a.messageSeq > 0 && b.messageSeq > 0 && a.messageSeq !== b.messageSeq) {
      return a.messageSeq - b.messageSeq;
    }
    return a.insertOrder - b.insertOrder;
  });
}

/**
 * Returns the latest in-progress assistant reply `clientMsgNo`, or `null` when
 * every recovered assistant reply has already reached a terminal state.
 */
export function getActiveStreamClientMsgNo(state) {
  const ordered = getOrderedItems(state);
  for (let i = ordered.length - 1; i >= 0; i -= 1) {
    const item = ordered[i];
    if (item.role === 'assistant' && !item.finished) {
      return item.key;
    }
  }
  return null;
}
