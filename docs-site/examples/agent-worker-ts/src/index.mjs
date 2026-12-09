import http from 'node:http';
import { randomUUID } from 'node:crypto';
import { gunzipSync } from 'node:zlib';

export const CHANNEL_TYPE_AGENT_GROUP = 12;
export const CHANNEL_TYPE_THREAD = 13;

export const REASON_SUCCESS = 1;
export const REASON_CONNECT_KICK = 13;
export const REASON_AGENT_LOOP_LIMIT_EXCEEDED = 31;

const MAX_WEBHOOK_BODY_BYTES = 64 * 1024;
const DEFAULT_PING_INTERVAL_MS = 25_000;
const DEFAULT_REQUEST_TIMEOUT_MS = 15_000;
const SNOWFLAKE_KEYS = new Set([
  'message_id',
  'root_message_id',
  'causation_msg_id',
  'messageId',
  'causationMsgId',
]);

/**
 * Raised when WuKongIM's Leader-local anti-loop Chain Guard rejects a send
 * with ReasonAgentLoopLimitExceeded (31). Callers must stop automatic handoffs
 * and wait for human intervention or policy adjustment.
 */
export class LoopLimitError extends Error {
  constructor({ channelId, clientMsgNo = '', reasonText = 'ReasonAgentLoopLimitExceeded' }) {
    super(`AgentGroup anti-loop guard triggered (reason_code=${REASON_AGENT_LOOP_LIMIT_EXCEEDED}) on channel ${channelId}: ${reasonText}`);
    this.name = 'LoopLimitError';
    this.reasonCode = REASON_AGENT_LOOP_LIMIT_EXCEEDED;
    this.channelId = channelId;
    this.clientMsgNo = clientMsgNo;
    this.reasonText = reasonText;
  }
}

/**
 * Encodes a derived AgentGroup Thread channel ID: t1/12/<rootMessageId>/<base64url(parentChannelId)>.
 */
export function encodeAgentThreadId(parentChannelId, rootMessageId) {
  const parent = String(parentChannelId ?? '').trim();
  const root = String(rootMessageId ?? '').trim();
  if (!parent) {
    throw new Error('parentChannelId is required');
  }
  if (!/^[1-9]\d*$/.test(root)) {
    throw new Error(`rootMessageId must be a positive decimal integer string (got ${JSON.stringify(rootMessageId)})`);
  }
  const encodedParent = Buffer.from(parent, 'utf8')
    .toString('base64')
    .replace(/\+/g, '-')
    .replace(/\//g, '_')
    .replace(/=+$/g, '');
  return `t1/${CHANNEL_TYPE_AGENT_GROUP}/${root}/${encodedParent}`;
}

/**
 * Decodes a derived Thread channel ID (t1/<parentType>/<root>/<base64url(parent)>).
 * Returns null if channelId is not a valid Thread channel ID.
 */
export function decodeAgentThreadId(channelId) {
  const raw = String(channelId ?? '').trim();
  if (!raw.startsWith('t1/')) {
    return null;
  }
  const parts = raw.split('/');
  if (parts.length !== 4) {
    return null;
  }
  const parentChannelType = Number(parts[1]);
  const rootMessageId = parts[2];
  if (!Number.isInteger(parentChannelType) || parentChannelType <= 0 || !/^[1-9]\d*$/.test(rootMessageId)) {
    return null;
  }
  const padded = parts[3].replace(/-/g, '+').replace(/_/g, '/');
  const padLen = (4 - (padded.length % 4)) % 4;
  const parentChannelId = Buffer.from(padded + '='.repeat(padLen), 'base64').toString('utf8');
  if (!parentChannelId) {
    return null;
  }
  return {
    parentChannelType,
    parentChannelId,
    rootMessageId,
  };
}

/**
 * Parses JSON while quoting 16..20-digit bare integers on known 63-bit Snowflake ID keys
 * (outside string literals) so JavaScript float64 never rounds message IDs.
 */
export function parseJsonPreservingSnowflakeIds(rawText) {
  const s = String(rawText ?? '');
  let out = '';
  let i = 0;
  let lastKey = '';
  while (i < s.length) {
    const ch = s[i];
    if (ch === '"') {
      const start = i;
      i++;
      while (i < s.length) {
        if (s[i] === '\\') {
          i += 2;
          continue;
        }
        if (s[i] === '"') {
          i++;
          break;
        }
        i++;
      }
      const token = s.slice(start, i);
      out += token;
      // Peek ahead for ':' to determine whether this string was an object property key.
      let j = i;
      while (j < s.length && (s[j] === ' ' || s[j] === '\t' || s[j] === '\r' || s[j] === '\n')) {
        j++;
      }
      if (j < s.length && s[j] === ':') {
        try {
          lastKey = JSON.parse(token);
        } catch {
          lastKey = '';
        }
      } else {
        lastKey = '';
      }
      continue;
    }
    if (ch === ':' && SNOWFLAKE_KEYS.has(lastKey)) {
      out += ':';
      i++;
      while (i < s.length && (s[i] === ' ' || s[i] === '\t' || s[i] === '\r' || s[i] === '\n')) {
        out += s[i];
        i++;
      }
      const numStart = i;
      if (i < s.length && s[i] === '-') {
        i++;
      }
      while (i < s.length && s[i] >= '0' && s[i] <= '9') {
        i++;
      }
      const numStr = s.slice(numStart, i);
      const digitCount = numStr.startsWith('-') ? numStr.length - 1 : numStr.length;
      if (digitCount >= 16 && digitCount <= 20 && (i >= s.length || /[\s,}\]]/.test(s[i]))) {
        out += `"${numStr}"`;
      } else {
        out += numStr;
      }
      lastKey = '';
      continue;
    }
    out += ch;
    i++;
  }
  return JSON.parse(out);
}

/**
 * Extracts an exact decimal string message ID from a WuKongIM API or webhook record.
 */
export function extractDecimalMessageId(record) {
  if (!record || typeof record !== 'object') {
    return '';
  }
  if (typeof record.message_idstr === 'string' && record.message_idstr.trim() !== '') {
    return record.message_idstr.trim();
  }
  if (typeof record.messageId === 'string' && record.messageId.trim() !== '') {
    return record.messageId.trim();
  }
  if (typeof record.message_id === 'string' && record.message_id.trim() !== '') {
    return record.message_id.trim();
  }
  if (typeof record.message_id === 'number' && Number.isFinite(record.message_id)) {
    return String(record.message_id);
  }
  return '';
}

function encodePayloadObject(text, payload) {
  if (payload !== undefined && payload !== null) {
    return payload;
  }
  return { type: 1, content: String(text ?? '') };
}

function decodeTextPayload(raw) {
  if (raw === null || raw === undefined) {
    return { text: '', payload: null };
  }
  if (typeof raw === 'object') {
    const text = typeof raw.content === 'string' ? raw.content : JSON.stringify(raw);
    return { text, payload: raw };
  }
  if (typeof raw === 'string') {
    try {
      const parsed = JSON.parse(raw);
      if (parsed && typeof parsed === 'object') {
        return {
          text: typeof parsed.content === 'string' ? parsed.content : raw,
          payload: parsed,
        };
      }
    } catch {
      // May be base64 encoded JSON payload from HTTP sync.
    }
    try {
      const decoded = Buffer.from(raw, 'base64').toString('utf8');
      const parsed = JSON.parse(decoded);
      if (parsed && typeof parsed === 'object') {
        return {
          text: typeof parsed.content === 'string' ? parsed.content : decoded,
          payload: parsed,
        };
      }
    } catch {
      // Fallback to raw string.
    }
    return { text: raw, payload: raw };
  }
  return { text: String(raw), payload: raw };
}

function extractStreamEventText(parsed) {
  if (!parsed || typeof parsed !== 'object') {
    return '';
  }
  if (parsed.payload && typeof parsed.payload === 'object') {
    if (parsed.payload.snapshot && typeof parsed.payload.snapshot.text === 'string') {
      return parsed.payload.snapshot.text;
    }
    if (typeof parsed.payload.text === 'string') {
      return parsed.payload.text;
    }
    if (typeof parsed.payload.delta === 'string') {
      return parsed.payload.delta;
    }
  }
  if (parsed.snapshot && typeof parsed.snapshot.text === 'string') {
    return parsed.snapshot.text;
  }
  return '';
}

function resolveTargetChannel(channelId, threadRootMessageId) {
  const cid = String(channelId ?? '').trim();
  const root = String(threadRootMessageId ?? '').trim();
  if (!cid) {
    throw new Error('channelId is required');
  }
  if (root) {
    const decoded = decodeAgentThreadId(cid);
    const parentId = decoded ? decoded.parentChannelId : cid;
    return {
      channelId: encodeAgentThreadId(parentId, root),
      channelType: CHANNEL_TYPE_THREAD,
    };
  }
  if (cid.startsWith('t1/')) {
    return { channelId: cid, channelType: CHANNEL_TYPE_THREAD };
  }
  return { channelId: cid, channelType: CHANNEL_TYPE_AGENT_GROUP };
}

/**
 * Determines whether an inbound event should invoke the AgentWorker wakeup handler.
 * Suppresses self-echoes by default, suppresses intermediate stream.delta/open/close noise,
 * and allows a parent AgentGroup channelFilter to match derived Threads.
 */
export function shouldDispatchWakeup(event, { selfUid = '', channelFilter = '', includeSelf = false } = {}) {
  if (!event || typeof event !== 'object') {
    return false;
  }
  if (!includeSelf && selfUid && event.fromUid && event.fromUid === selfUid) {
    return false;
  }
  if (event.kind === 'recv') {
    // Eligible.
  } else if (event.kind === 'event') {
    if (event.eventType !== 'stream.finish') {
      return false;
    }
  } else {
    return false;
  }
  const filter = String(channelFilter ?? '').trim();
  if (!filter) {
    return true;
  }
  if (event.channelId === filter) {
    return true;
  }
  if (!filter.startsWith('t1/')) {
    const decoded = decodeAgentThreadId(event.channelId);
    if (decoded && decoded.parentChannelId === filter) {
      return true;
    }
  }
  return false;
}

/**
 * Per-channel FIFO serial executor ensuring concurrent wakeups in the same room/thread
 * never overlap, while distinct channels can execute concurrently.
 */
export class SerialChannelQueue {
  constructor() {
    this._tails = new Map();
  }

  enqueue(channelId, task) {
    const key = channelId || '_default';
    const prev = this._tails.get(key) ?? Promise.resolve();
    const run = prev.catch(() => {}).then(() => task());
    const cleanup = run.then(
      () => {
        if (this._tails.get(key) === cleanup) {
          this._tails.delete(key);
        }
      },
      () => {
        if (this._tails.get(key) === cleanup) {
          this._tails.delete(key);
        }
      },
    );
    this._tails.set(key, cleanup);
    return run;
  }

  async drain() {
    await Promise.allSettled([...this._tails.values()]);
  }
}

/**
 * Trusted Product HTTP API client for provisioning tokens, creating/updating AgentGroups,
 * syncing durable message history, inspecting threads, and emitting streaming replies.
 * Only call from trusted internal backends or controlled local tooling.
 */
export class AgentGroupControlClient {
  constructor({ apiUrl = 'http://127.0.0.1:5001', apiToken = '', requestTimeoutMs = DEFAULT_REQUEST_TIMEOUT_MS } = {}) {
    this.apiUrl = String(apiUrl).replace(/\/+$/, '');
    this.apiToken = String(apiToken ?? '').trim();
    this.requestTimeoutMs = requestTimeoutMs;
  }

  async _request(method, path, body) {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), this.requestTimeoutMs);
    try {
      const headers = { Accept: 'application/json' };
      if (this.apiToken) {
        headers.Authorization = `Bearer ${this.apiToken}`;
      }
      const init = { method, headers, signal: controller.signal };
      if (body !== undefined) {
        headers['Content-Type'] = 'application/json';
        init.body = JSON.stringify(body);
      }
      const resp = await fetch(`${this.apiUrl}${path}`, init);
      const rawText = await resp.text();
      if (!resp.ok) {
        throw new Error(`WuKongIM HTTP ${method} ${path} failed (${resp.status}): ${rawText}`);
      }
      if (!rawText.trim()) {
        return {};
      }
      return parseJsonPreservingSnowflakeIds(rawText);
    } finally {
      clearTimeout(timer);
    }
  }

  async registerToken({ uid, token, deviceFlag = 1, deviceLevel = 1 }) {
    return this._request('POST', '/user/token', {
      uid,
      token,
      device_flag: deviceFlag,
      device_level: deviceLevel,
    });
  }

  async discoverWsUrl(uid) {
    const query = uid ? `?uid=${encodeURIComponent(uid)}` : '';
    const data = await this._request('GET', `/route${query}`);
    const ws = String(data.ws_addr ?? data.wss_addr ?? '').trim();
    if (!ws) {
      throw new Error(`GET /route${query} did not return ws_addr or wss_addr`);
    }
    if (ws.startsWith('ws://') || ws.startsWith('wss://')) {
      return ws;
    }
    return `ws://${ws}`;
  }

  async createAgentGroup({ channelId, reset = true, policy, memberSpecs }) {
    const body = {
      channel_id: channelId,
      channel_type: CHANNEL_TYPE_AGENT_GROUP,
      reset: reset ? 1 : 0,
      member_specs: memberSpecs,
    };
    if (policy) {
      body.agent_group_policy = {
        ...(policy.maxConsecutiveAgentTurns !== undefined ? { max_consecutive_agent_turns: policy.maxConsecutiveAgentTurns } : {}),
        ...(policy.maxHopDepth !== undefined ? { max_hop_depth: policy.maxHopDepth } : {}),
      };
    }
    return this._request('POST', '/channel', body);
  }

  async listMembers({ channelId, afterUid = '', limit = 100 }) {
    const params = new URLSearchParams({
      channel_id: channelId,
      channel_type: String(CHANNEL_TYPE_AGENT_GROUP),
      limit: String(limit),
    });
    if (afterUid) {
      params.set('after_uid', afterUid);
    }
    return this._request('GET', `/channel/members?${params.toString()}`);
  }

  async updateMemberAttributes({ channelId, updates }) {
    return this._request('POST', '/channel/member_attributes', {
      channel_id: channelId,
      channel_type: CHANNEL_TYPE_AGENT_GROUP,
      updates,
    });
  }

  async syncMessages({
    loginUid,
    channelId,
    threadRootMessageId,
    startMessageSeq = 0,
    endMessageSeq = 0,
    limit = 50,
    pullMode = 0,
    includeEventMeta = true,
  }) {
    const target = resolveTargetChannel(channelId, threadRootMessageId);
    const data = await this._request('POST', '/channel/messagesync', {
      login_uid: loginUid,
      channel_id: target.channelId,
      channel_type: target.channelType,
      start_message_seq: startMessageSeq,
      end_message_seq: endMessageSeq,
      limit,
      pull_mode: pullMode,
      include_event_meta: includeEventMeta ? 1 : 0,
      ...(includeEventMeta ? { event_summary_mode: 'full' } : {}),
    });
    const rawMsgs = Array.isArray(data.messages) ? data.messages : [];
    const messages = rawMsgs.map((m) => {
      const decoded = decodeTextPayload(m.payload);
      let text = decoded.text;
      if (!text && m.event_meta && typeof m.event_meta === 'object') {
        text = extractStreamEventText(m.event_meta);
      }
      return {
        messageId: extractDecimalMessageId(m),
        messageSeq: Number(m.message_seq ?? 0),
        clientMsgNo: String(m.client_msg_no ?? ''),
        fromUid: String(m.from_uid ?? ''),
        timestamp: Number(m.timestamp ?? 0),
        text,
        payload: decoded.payload,
        agentRouting: m.agent_routing ?? null,
        eventMeta: m.event_meta ?? null,
      };
    });
    return {
      channelId: target.channelId,
      channelType: target.channelType,
      more: Number(data.more ?? 0),
      messages,
    };
  }

  async threadSummaries({ channelId, rootMessageIds, includeLastReply = true }) {
    return this._request('POST', '/channel/thread/summaries', {
      channel_id: channelId,
      channel_type: CHANNEL_TYPE_AGENT_GROUP,
      root_message_ids: rootMessageIds,
      include_last_reply: includeLastReply,
    });
  }

  async sendMessage({
    fromUid,
    channelId,
    threadRootMessageId,
    text,
    payload,
    clientMsgNo,
    setting = 0,
    agentRouting,
  }) {
    const target = resolveTargetChannel(channelId, threadRootMessageId);
    const cmn = clientMsgNo || `wk-${randomUUID().slice(0, 12)}`;
    const encodedPayload = Buffer.from(JSON.stringify(encodePayloadObject(text, payload)), 'utf8').toString('base64');
    const req = {
      from_uid: fromUid,
      channel_id: target.channelId,
      channel_type: target.channelType,
      client_msg_no: cmn,
      setting,
      payload: encodedPayload,
    };
    if (agentRouting) {
      const ar = {};
      if (Array.isArray(agentRouting.wakeUids) && agentRouting.wakeUids.length > 0) {
        ar.wake_uids = agentRouting.wakeUids;
      }
      if (agentRouting.wakeAll) {
        ar.wake_all = true;
      }
      if (agentRouting.traceId) {
        ar.trace_id = agentRouting.traceId;
      }
      if (agentRouting.causationMsgId) {
        ar.causation_msg_id = agentRouting.causationMsgId;
      }
      if (agentRouting.hopDepth !== undefined) {
        ar.hop_depth = agentRouting.hopDepth;
      }
      if (Object.keys(ar).length > 0) {
        req.agent_routing = ar;
      }
    }
    const resp = await this._request('POST', '/message/send', req);
    const reasonCode = resp.reason !== undefined ? Number(resp.reason) : REASON_SUCCESS;
    if (reasonCode === REASON_AGENT_LOOP_LIMIT_EXCEEDED) {
      throw new LoopLimitError({ channelId: target.channelId, clientMsgNo: cmn });
    }
    if (reasonCode !== REASON_SUCCESS) {
      throw new Error(`POST /message/send rejected with reason=${reasonCode}`);
    }
    return {
      channelId: String(resp.thread_channel_id || target.channelId),
      channelType: resp.thread_channel_id ? CHANNEL_TYPE_THREAD : target.channelType,
      clientMsgNo: cmn,
      messageId: extractDecimalMessageId(resp),
      messageSeq: Number(resp.message_seq ?? 0),
      reasonCode,
    };
  }

  async appendStreamEvent({
    fromUid,
    channelId,
    channelType,
    clientMsgNo,
    eventId,
    eventType,
    payload = {},
    wakeUids,
    wakeAll = false,
  }) {
    const resolvedType = channelType || (String(channelId).startsWith('t1/') ? CHANNEL_TYPE_THREAD : CHANNEL_TYPE_AGENT_GROUP);
    const req = {
      channel_id: channelId,
      channel_type: resolvedType,
      from_uid: fromUid,
      client_msg_no: clientMsgNo,
      event_id: eventId || `evt-${randomUUID().slice(0, 12)}`,
      event_type: eventType,
      visibility: 'public',
      payload,
    };
    if (Array.isArray(wakeUids) && wakeUids.length > 0) {
      req.wake_uids = wakeUids;
    }
    if (wakeAll) {
      req.wake_all = true;
    }
    return this._request('POST', '/message/event', req);
  }

  /**
   * Publishes a complete streaming reply (setting=2 base -> stream.delta chunks -> stream.finish)
   * accepting either a sync array or an AsyncIterable<string> (e.g. Vercel AI SDK textStream).
   * Downstream targeted agents are woken atomically only when stream.finish commits.
   */
  async streamReply({
    fromUid,
    channelId,
    threadRootMessageId,
    chunks,
    clientMsgNo,
    wakeUids,
    wakeAll = false,
    traceId,
    causationMsgId,
  }) {
    const cmn = clientMsgNo || `wk-stream-${randomUUID().slice(0, 12)}`;
    const base = await this.sendMessage({
      fromUid,
      channelId,
      threadRootMessageId,
      text: '',
      clientMsgNo: cmn,
      setting: 2,
      agentRouting: traceId || causationMsgId ? { traceId, causationMsgId } : undefined,
    });

    let fullText = '';
    let count = 0;
    for await (const piece of chunks) {
      const delta = String(piece ?? '');
      if (!delta) {
        continue;
      }
      count++;
      fullText += delta;
      await this.appendStreamEvent({
        fromUid,
        channelId: base.channelId,
        channelType: base.channelType,
        clientMsgNo: cmn,
        eventId: `${cmn}-d-${count}`,
        eventType: 'stream.delta',
        payload: { kind: 'text', delta },
      });
    }

    const finishEventId = `${cmn}-finish`;
    await this.appendStreamEvent({
      fromUid,
      channelId: base.channelId,
      channelType: base.channelType,
      clientMsgNo: cmn,
      eventId: finishEventId,
      eventType: 'stream.finish',
      payload: { snapshot: { kind: 'text', text: fullText } },
      wakeUids,
      wakeAll,
    });

    return {
      channelId: base.channelId,
      channelType: base.channelType,
      clientMsgNo: cmn,
      messageId: base.messageId,
      messageSeq: base.messageSeq,
      chunksSent: count,
      text: fullText,
      finishEventId,
    };
  }
}

/**
 * Lightweight persistent AgentWorker connecting to WuKongIM Gateway JSON-RPC WebSocket
 * with automatic /route discovery, heartbeat, reconnect, recvack, per-channel serial dispatch,
 * streaming handoff helpers, and LoopLimitError (reason_code=31) handling.
 */
export class AgentWorker {
  constructor({
    apiUrl = 'http://127.0.0.1:5001',
    wsUrl = '',
    apiToken = '',
    uid,
    token = '',
    deviceId,
    deviceFlag = 1,
    registerToken = false,
    channelFilter = '',
    includeSelf = false,
    pingIntervalMs = DEFAULT_PING_INTERVAL_MS,
    requestTimeoutMs = DEFAULT_REQUEST_TIMEOUT_MS,
    onError,
  }) {
    if (!uid || !String(uid).trim()) {
      throw new Error('uid is required');
    }
    this.uid = String(uid).trim();
    this.token = String(token ?? '').trim();
    this.wsUrl = String(wsUrl ?? '').trim();
    this.deviceId = String(deviceId || `wk-agent-ts-${this.uid}`);
    this.deviceFlag = deviceFlag;
    this.registerTokenOnStart = Boolean(registerToken);
    this.channelFilter = String(channelFilter ?? '').trim();
    this.includeSelf = Boolean(includeSelf);
    this.pingIntervalMs = pingIntervalMs;
    this.requestTimeoutMs = requestTimeoutMs;
    this.onError = typeof onError === 'function' ? onError : () => {};

    this.control = new AgentGroupControlClient({ apiUrl, apiToken, requestTimeoutMs });
    this._queue = new SerialChannelQueue();
    this._handlers = [];
    this._pending = new Map();
    this._seq = 0;
    this._ws = null;
    this._pingTimer = null;
    this._reconnectTimer = null;
    this._connected = false;
    this._closed = false;
    this._kicked = false;
    this._backoffMs = 250;
  }

  get connected() {
    return this._connected && this._ws !== null && this._ws.readyState === WebSocket.OPEN;
  }

  onWakeup(handler) {
    this._handlers.push(handler);
    return () => {
      const idx = this._handlers.indexOf(handler);
      if (idx >= 0) {
        this._handlers.splice(idx, 1);
      }
    };
  }

  async start() {
    this._closed = false;
    this._kicked = false;
    if (this.registerTokenOnStart) {
      await this.control.registerToken({
        uid: this.uid,
        token: this.token,
        deviceFlag: this.deviceFlag,
        deviceLevel: 1,
      });
    }
    await this._connectOnce();
  }

  async close() {
    this._closed = true;
    this._connected = false;
    if (this._pingTimer) {
      clearInterval(this._pingTimer);
      this._pingTimer = null;
    }
    if (this._reconnectTimer) {
      clearTimeout(this._reconnectTimer);
      this._reconnectTimer = null;
    }
    this._failPending(new Error('AgentWorker closed'));
    if (this._ws) {
      try {
        this._ws.close();
      } catch {
        // Ignore close error.
      }
      this._ws = null;
    }
    await this._queue.drain();
  }

  async send({
    channelId,
    threadRootMessageId,
    text,
    payload,
    clientMsgNo,
    wakeUids,
    wakeAll = false,
    traceId,
    causationMsgId,
    hopDepth,
  }) {
    if (!this.connected) {
      throw new Error(`AgentWorker ${this.uid} is not connected`);
    }
    const target = resolveTargetChannel(channelId, threadRootMessageId);
    const cmn = clientMsgNo || `wk-${randomUUID().slice(0, 12)}`;
    const params = {
      channelId: target.channelId,
      channelType: target.channelType,
      clientMsgNo: cmn,
      payload: encodePayloadObject(text, payload),
    };
    const ar = {};
    if (Array.isArray(wakeUids) && wakeUids.length > 0) {
      ar.wakeUids = wakeUids;
    }
    if (wakeAll) {
      ar.wakeAll = true;
    }
    if (traceId) {
      ar.traceId = traceId;
    }
    if (causationMsgId) {
      ar.causationMsgId = causationMsgId;
    }
    if (hopDepth !== undefined) {
      ar.hopDepth = hopDepth;
    }
    if (Object.keys(ar).length > 0) {
      params.agentRouting = ar;
    }

    const rep = await this._call('send', params);
    if (rep.error) {
      const code = Number(rep.error.code ?? 0);
      const msg = String(rep.error.message ?? 'send error');
      if (code === REASON_AGENT_LOOP_LIMIT_EXCEEDED) {
        throw new LoopLimitError({ channelId: target.channelId, clientMsgNo: cmn, reasonText: msg });
      }
      throw new Error(`WS send rejected (code=${code}): ${msg}`);
    }
    const res = rep.result || {};
    const reasonCode = Number(res.reasonCode ?? REASON_SUCCESS);
    if (reasonCode === REASON_AGENT_LOOP_LIMIT_EXCEEDED) {
      throw new LoopLimitError({ channelId: target.channelId, clientMsgNo: cmn });
    }
    if (reasonCode !== REASON_SUCCESS) {
      throw new Error(`WS send rejected with reasonCode=${reasonCode}`);
    }
    return {
      channelId: target.channelId,
      channelType: target.channelType,
      clientMsgNo: cmn,
      messageId: String(res.messageId ?? ''),
      messageSeq: Number(res.messageSeq ?? 0),
      reasonCode,
    };
  }

  async streamReply(opts) {
    return this.control.streamReply({
      ...opts,
      fromUid: this.uid,
    });
  }

  async syncMessages(opts) {
    return this.control.syncMessages({
      ...opts,
      loginUid: this.uid,
    });
  }

  async _connectOnce() {
    const endpoint = this.wsUrl || (await this.control.discoverWsUrl(this.uid));
    const ws = new WebSocket(endpoint);
    this._ws = ws;

    await new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new Error(`WS dial timeout for ${this.uid} (${endpoint})`)), this.requestTimeoutMs);
      ws.addEventListener('open', () => {
        clearTimeout(timer);
        resolve();
      });
      ws.addEventListener('error', () => {
        clearTimeout(timer);
        reject(new Error(`WS dial error for ${this.uid} (${endpoint})`));
      });
      ws.addEventListener('message', (ev) => this._handleRaw(ev.data));
      ws.addEventListener('close', () => {
        const wasCurrent = this._ws === ws;
        if (wasCurrent) {
          this._connected = false;
          this._ws = null;
          if (this._pingTimer) {
            clearInterval(this._pingTimer);
            this._pingTimer = null;
          }
          this._failPending(new Error('WS connection closed'));
          this._scheduleReconnect();
        }
      });
    });

    const rep = await this._call('connect', {
      uid: this.uid,
      token: this.token,
      deviceId: this.deviceId,
      deviceFlag: this.deviceFlag,
      clientTimestamp: Date.now(),
    });
    if (rep.error) {
      ws.close();
      throw new Error(`WS connect rejected (${rep.error.code}): ${rep.error.message}`);
    }
    this._connected = true;
    this._backoffMs = 250;
    this._pingTimer = setInterval(() => {
      if (this.connected && !this._closed) {
        this._call('ping', {}).catch(() => {});
      }
    }, this.pingIntervalMs);
    if (typeof this._pingTimer.unref === 'function') {
      this._pingTimer.unref();
    }
  }

  _scheduleReconnect() {
    if (this._closed || this._kicked || this._reconnectTimer) {
      return;
    }
    const delay = this._backoffMs;
    this._backoffMs = Math.min(this._backoffMs * 2, 5_000);
    this._reconnectTimer = setTimeout(() => {
      this._reconnectTimer = null;
      if (this._closed || this._kicked) {
        return;
      }
      this._connectOnce().catch((err) => {
        this.onError(err);
        this._scheduleReconnect();
      });
    }, delay);
    if (typeof this._reconnectTimer.unref === 'function') {
      this._reconnectTimer.unref();
    }
  }

  _call(method, params) {
    if (!this._ws || this._ws.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error(`WS not open for ${this.uid}`));
    }
    const id = `${this.uid}-${++this._seq}`;
    const body = JSON.stringify({ jsonrpc: '2.0', id, method, params });
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this._pending.delete(id);
        reject(new Error(`WS ${method} timeout for ${this.uid}`));
      }, this.requestTimeoutMs);
      this._pending.set(id, {
        resolve: (v) => {
          clearTimeout(timer);
          resolve(v);
        },
        reject: (e) => {
          clearTimeout(timer);
          reject(e);
        },
      });
      try {
        this._ws.send(body);
      } catch (err) {
        clearTimeout(timer);
        this._pending.delete(id);
        reject(err);
      }
    });
  }

  _failPending(err) {
    for (const [id, entry] of this._pending.entries()) {
      this._pending.delete(id);
      entry.reject(err);
    }
  }

  _handleRaw(rawData) {
    let msg;
    try {
      const str = typeof rawData === 'string' ? rawData : String(rawData);
      msg = parseJsonPreservingSnowflakeIds(str);
    } catch {
      return;
    }
    if (msg.id !== undefined && msg.id !== null && !msg.method) {
      const entry = this._pending.get(String(msg.id));
      if (entry) {
        this._pending.delete(String(msg.id));
        entry.resolve(msg);
      }
      return;
    }
    if (msg.method === 'recv' && msg.params) {
      const p = msg.params;
      if (this._ws && this._ws.readyState === WebSocket.OPEN) {
        try {
          this._ws.send(JSON.stringify({
            jsonrpc: '2.0',
            method: 'recvack',
            params: {
              messageId: String(p.messageId ?? ''),
              messageSeq: Number(p.messageSeq ?? 0),
              ...(p.header ? { header: p.header } : {}),
            },
          }));
        } catch {
          // Best-effort recvack on closing socket.
        }
      }
      const decoded = decodeTextPayload(p.payload);
      this._dispatch({
        kind: 'recv',
        channelId: String(p.channelId ?? ''),
        channelType: Number(p.channelType ?? CHANNEL_TYPE_AGENT_GROUP),
        fromUid: String(p.fromUid ?? ''),
        messageId: String(p.messageId ?? ''),
        messageSeq: Number(p.messageSeq ?? 0),
        clientMsgNo: String(p.clientMsgNo ?? ''),
        timestamp: Number(p.timestamp ?? 0),
        text: decoded.text,
        payload: decoded.payload,
        agentRouting: p.agentRouting ?? null,
        eventType: '',
        eventId: '',
        eventData: null,
      });
      return;
    }
    if (msg.method === 'event' && msg.params) {
      const p = msg.params;
      let parsed = null;
      if (typeof p.data === 'string' && p.data.trim()) {
        try {
          parsed = parseJsonPreservingSnowflakeIds(p.data);
        } catch {
          parsed = p.data;
        }
      }
      const obj = parsed && typeof parsed === 'object' ? parsed : {};
      this._dispatch({
        kind: 'event',
        channelId: String(obj.channel_id ?? ''),
        channelType: Number(obj.channel_type ?? CHANNEL_TYPE_AGENT_GROUP),
        fromUid: String(obj.from_uid ?? ''),
        messageId: extractDecimalMessageId(obj),
        messageSeq: Number(obj.message_seq ?? 0),
        clientMsgNo: String(obj.client_msg_no ?? ''),
        timestamp: Number(p.timestamp ?? 0),
        text: extractStreamEventText(obj),
        payload: null,
        agentRouting: obj.agent_routing ?? null,
        eventType: String(obj.event_type ?? p.type ?? ''),
        eventId: String(obj.event_id ?? p.id ?? ''),
        eventData: parsed,
      });
      return;
    }
    if (msg.method === 'disconnect' && msg.params) {
      const rc = Number(msg.params.reasonCode ?? msg.params.reason_code ?? 0);
      if (rc === REASON_CONNECT_KICK) {
        this._kicked = true;
      }
    }
  }

  _dispatch(event) {
    if (!shouldDispatchWakeup(event, {
      selfUid: this.uid,
      channelFilter: this.channelFilter,
      includeSelf: this.includeSelf,
    })) {
      return;
    }
    if (this._handlers.length === 0) {
      return;
    }
    const decodedThread = decodeAgentThreadId(event.channelId);
    const parentChannelId = decodedThread ? decodedThread.parentChannelId : event.channelId;
    const threadRootMessageId = decodedThread ? decodedThread.rootMessageId : '';
    const traceId = String(event.agentRouting?.traceId ?? event.agentRouting?.trace_id ?? '');

    const ctx = {
      worker: this,
      event,
      parentChannelId,
      threadRootMessageId,
      traceId,
      reply: (text, opts = {}) => this.send({
        channelId: event.channelId,
        text,
        traceId: opts.traceId ?? (traceId || undefined),
        causationMsgId: opts.causationMsgId ?? (event.messageId || undefined),
        ...opts,
      }),
      replyInThread: (text, opts = {}) => {
        const rootId = opts.threadRootMessageId || threadRootMessageId || event.messageId;
        return this.send({
          channelId: parentChannelId,
          threadRootMessageId: rootId,
          text,
          traceId: opts.traceId ?? (traceId || undefined),
          causationMsgId: opts.causationMsgId ?? (event.messageId || undefined),
          ...opts,
        });
      },
      streamReply: (chunks, opts = {}) => this.streamReply({
        channelId: event.channelId,
        chunks,
        traceId: opts.traceId ?? (traceId || undefined),
        causationMsgId: opts.causationMsgId ?? (event.messageId || undefined),
        ...opts,
      }),
      syncHistory: (opts = {}) => this.syncMessages({
        channelId: event.channelId,
        ...opts,
      }),
    };

    this._queue
      .enqueue(event.channelId, async () => {
        for (const handler of [...this._handlers]) {
          await handler(ctx);
        }
      })
      .catch((err) => this.onError(err));
  }
}

/**
 * Parses a WuKongIM msg.offline Webhook body, supporting both plain to_uids
 * and gzip+base64 compress_to_uids payloads.
 */
export function parseOfflineWebhook(body) {
  if (!body || typeof body !== 'object') {
    throw new Error('offline webhook body must be a JSON object');
  }
  let toUids = [];
  if (Array.isArray(body.to_uids)) {
    toUids = body.to_uids.map(String);
  } else if (body.compress === 'gzip' && typeof body.compress_to_uids === 'string') {
    const raw = gunzipSync(Buffer.from(body.compress_to_uids, 'base64')).toString('utf8').trim();
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) {
      throw new Error('decompressed compress_to_uids is not a JSON array');
    }
    toUids = parsed.map(String);
  }
  return {
    channelId: String(body.channel_id ?? ''),
    channelType: Number(body.channel_type ?? 0),
    fromUid: String(body.from_uid ?? ''),
    messageId: extractDecimalMessageId(body),
    messageSeq: Number(body.message_seq ?? 0),
    clientMsgNo: String(body.client_msg_no ?? ''),
    toUids,
    raw: body,
  };
}

function isLoopbackHost(host) {
  const h = String(host ?? '').trim().toLowerCase();
  return h === '127.0.0.1' || h === '::1' || h === 'localhost';
}

/**
 * Creates a bounded loopback-only HTTP server receiving WuKongIM msg.offline
 * (for on-demand cold-start of sleeping/serverless agents) and agent.loop_limit alerts.
 */
export function createColdStartWebhookServer({
  host = '127.0.0.1',
  port = 8091,
  path = '/webhook',
  onOfflineWakeup,
  onLoopLimit,
} = {}) {
  if (!isLoopbackHost(host)) {
    throw new Error(`ColdStartWebhookServer must bind a loopback host (127.0.0.1, ::1, localhost); got ${host}`);
  }

  const server = http.createServer(async (req, res) => {
    try {
      const reqUrl = new URL(req.url || '/', `http://${req.headers.host || '127.0.0.1'}`);
      if (req.method === 'GET' && reqUrl.pathname === '/healthz') {
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(JSON.stringify({ ok: true }));
        return;
      }
      if (req.method !== 'POST' || reqUrl.pathname !== path) {
        res.writeHead(404);
        res.end('not found');
        return;
      }

      const chunks = [];
      let total = 0;
      for await (const chunk of req) {
        total += chunk.length;
        if (total > MAX_WEBHOOK_BODY_BYTES) {
          res.writeHead(413);
          res.end('payload too large');
          return;
        }
        chunks.push(chunk);
      }
      const body = parseJsonPreservingSnowflakeIds(Buffer.concat(chunks).toString('utf8'));
      const eventName = reqUrl.searchParams.get('event') || String(body.event || '');

      if (eventName === 'msg.offline' && typeof onOfflineWakeup === 'function') {
        await onOfflineWakeup(parseOfflineWebhook(body));
      } else if (eventName === 'agent.loop_limit' && typeof onLoopLimit === 'function') {
        await onLoopLimit({
          event: 'agent.loop_limit',
          channelId: String(body.channel_id ?? ''),
          channelType: Number(body.channel_type ?? 0),
          parentChannelId: String(body.parent_channel_id ?? body.channel_id ?? ''),
          parentChannelType: Number(body.parent_channel_type ?? body.channel_type ?? 0),
          fromUid: String(body.from_uid ?? ''),
          consecutiveAgentTurns: Number(body.consecutive_agent_turns ?? 0),
          effectiveHop: Number(body.effective_hop ?? 0),
          maxConsecutiveAgentTurns: Number(body.max_consecutive_agent_turns ?? 0),
          maxHopDepth: Number(body.max_hop_depth ?? 0),
          raw: body,
        });
      }

      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ ok: true }));
    } catch (err) {
      res.writeHead(400, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ error: err instanceof Error ? err.message : String(err) }));
    }
  });

  return {
    start() {
      return new Promise((resolve, reject) => {
        server.once('error', reject);
        server.listen(port, host, () => {
          server.removeListener('error', reject);
          const address = server.address();
          const boundPort = typeof address === 'object' && address ? address.port : port;
          const displayHost = host.includes(':') ? `[${host}]` : host;
          resolve({
            host,
            port: boundPort,
            url: `http://${displayHost}:${boundPort}${path}`,
          });
        });
      });
    },
    close() {
      return new Promise((resolve) => {
        server.close(() => resolve());
      });
    },
  };
}
