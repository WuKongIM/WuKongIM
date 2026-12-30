import { createHmac, randomUUID, timingSafeEqual } from 'node:crypto';
import { gunzipSync } from 'node:zlib';

export const CHANNEL_TYPE_PERSON = 1;
export const CHANNEL_TYPE_GROUP = 2;
export const CHANNEL_TYPE_VISITORS = 10;
export const CHANNEL_TYPE_AGENT = 11;
export const CHANNEL_TYPE_AGENT_GROUP = 12;
export const CHANNEL_TYPE_THREAD = 13;

export const SETTING_STREAM = 2;
export const REASON_SUCCESS = 1;
export const REASON_AGENT_LOOP_LIMIT_EXCEEDED = 31;

const MAX_OFFLINE_GZIP_BYTES = 4 * 1024 * 1024;
const MESSAGE_IDSTR_RE = /"message_idstr"\s*:\s*"(\d+)"/;
const MESSAGE_ID_RAW_RE = /"message_id"\s*:\s*(\d+)/;
const SNOWFLAKE_MESSAGE_ID_FIELD_RE = /("message_id"\s*:\s*)(\d{16,})/g;

/**
 * WuKongHttpError wraps non-2xx WuKongIM HTTP API responses and surfaces any
 * `X-WK-Error-Hint` self-healing remediation header.
 */
export class WuKongHttpError extends Error {
  constructor({ status, path, body, hint = '' }) {
    const suffix = hint ? ` [X-WK-Error-Hint: ${hint}]` : '';
    super(`WuKongIM HTTP ${status} on ${path}: ${body}${suffix}`);
    this.name = 'WuKongHttpError';
    this.status = status;
    this.path = path;
    this.body = body;
    this.hint = hint;
  }
}

/**
 * WuKongSendRejectedError is thrown when `POST /message/send` returns HTTP 200
 * with a non-success `reason` code (such as `25` SendBan or `31` Chain Guard).
 */
export class WuKongSendRejectedError extends Error {
  constructor({ reasonCode, channelId, channelType, clientMsgNo, messageId, messageSeq }) {
    super(
      `WuKongIM rejected message send on channel ${channelId} (type=${channelType}, clientMsgNo=${clientMsgNo}): reason=${reasonCode}`,
    );
    this.name = 'WuKongSendRejectedError';
    this.reasonCode = reasonCode;
    this.channelId = channelId;
    this.channelType = channelType;
    this.clientMsgNo = clientMsgNo;
    this.messageId = messageId;
    this.messageSeq = messageSeq;
  }
}

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/**
 * Encodes an arbitrary JSON value, UTF-8 string, or Uint8Array into standard
 * Base64 bytes expected by `POST /message/send`.
 */
export function encodePayloadBase64(payload) {
  if (payload instanceof Uint8Array) {
    return Buffer.from(payload).toString('base64');
  }
  if (typeof payload === 'string') {
    return Buffer.from(payload, 'utf8').toString('base64');
  }
  return Buffer.from(JSON.stringify(payload ?? {}), 'utf8').toString('base64');
}

/**
 * Extracts a 63-bit Snowflake `message_id` as an exact decimal string from raw
 * JSON text before `JSON.parse` rounds integers above `Number.MAX_SAFE_INTEGER`.
 */
export function extractRawDecimalMessageId(rawJsonText) {
  if (typeof rawJsonText !== 'string' || rawJsonText.length === 0) {
    return '';
  }
  const byStr = rawJsonText.match(MESSAGE_IDSTR_RE);
  if (byStr?.[1]) {
    return byStr[1];
  }
  const byInt = rawJsonText.match(MESSAGE_ID_RAW_RE);
  return byInt?.[1] ?? '';
}

function parseJsonPreservingMessageIds(rawJsonText) {
  return JSON.parse(rawJsonText.replace(SNOWFLAKE_MESSAGE_ID_FIELD_RE, '$1"$2"'));
}

function normalizeWsUrl(rawAddr) {
  const trimmed = String(rawAddr ?? '').trim();
  if (!trimmed) {
    return '';
  }
  if (trimmed.startsWith('ws://') || trimmed.startsWith('wss://')) {
    return trimmed;
  }
  return `ws://${trimmed}`;
}

function decodeStreamChunk(chunk, decoder) {
  if (typeof chunk === 'string') {
    return chunk;
  }
  if (chunk instanceof Uint8Array) {
    return decoder.decode(chunk, { stream: true });
  }
  return String(chunk ?? '');
}

function createTextStreamReader(source) {
  if (source == null) {
    return {
      async next() {
        return { done: true, value: undefined };
      },
      async cancel() {},
    };
  }
  if (typeof source === 'string') {
    let emitted = false;
    return {
      async next() {
        if (emitted || source.length === 0) {
          return { done: true, value: undefined };
        }
        emitted = true;
        return { done: false, value: source };
      },
      async cancel() {
        emitted = true;
      },
    };
  }
  if (typeof source.getReader === 'function') {
    const reader = source.getReader();
    const decoder = new TextDecoder();
    let eofFlushed = false;
    let released = false;
    const releaseOnce = () => {
      if (!released) {
        released = true;
        reader.releaseLock();
      }
    };
    return {
      async next() {
        if (eofFlushed || released) {
          return { done: true, value: undefined };
        }
        while (true) {
          const { done, value } = await reader.read();
          if (done) {
            eofFlushed = true;
            releaseOnce();
            const trailing = decoder.decode();
            if (trailing.length > 0) {
              return { done: false, value: trailing };
            }
            return { done: true, value: undefined };
          }
          const text = decodeStreamChunk(value, decoder);
          if (text.length > 0) {
            return { done: false, value: text };
          }
        }
      },
      async cancel() {
        if (released) return;
        try {
          await reader.cancel();
        } catch {
          // Ignore cancel errors from already-closed or errored streams.
        } finally {
          releaseOnce();
        }
      },
    };
  }
  if (
    typeof source[Symbol.asyncIterator] === 'function' ||
    typeof source[Symbol.iterator] === 'function'
  ) {
    const gen = (async function* () {
      const decoder = new TextDecoder();
      for await (const chunk of source) {
        const text = decodeStreamChunk(chunk, decoder);
        if (text.length > 0) yield text;
      }
      const trailing = decoder.decode();
      if (trailing.length > 0) yield trailing;
    })();
    return {
      next() {
        return gen.next();
      },
      async cancel() {
        void Promise.resolve(gen.return()).catch(() => {});
      },
    };
  }
  throw new TypeError('stream must be an AsyncIterable, Iterable, or ReadableStream of strings');
}

function pickPrimaryEventLane(events) {
  if (!Array.isArray(events) || events.length === 0) {
    return null;
  }
  return events.find((lane) => lane?.event_key === 'main') ?? events[0];
}

/**
 * Verifies an outbound WuKongIM Webhook signature (`X-WK-Timestamp` +
 * `X-WK-Signature: sha256=<hex>`) in constant time with replay-window checking.
 */
export function verifyWebhookSignature({
  rawBody,
  timestampHeader,
  signatureHeader,
  secret,
  maxSkewSeconds = 300,
  nowSeconds = Math.floor(Date.now() / 1000),
}) {
  if (
    typeof secret !== 'string' ||
    secret.length === 0 ||
    typeof timestampHeader !== 'string' ||
    typeof signatureHeader !== 'string'
  ) {
    return false;
  }
  if (!Number.isFinite(maxSkewSeconds) || maxSkewSeconds < 0 || !Number.isFinite(nowSeconds)) {
    return false;
  }
  const tsText = timestampHeader.trim();
  if (!/^\d+$/.test(tsText)) {
    return false;
  }
  const tsNum = Number(tsText);
  if (!Number.isSafeInteger(tsNum) || Math.abs(nowSeconds - tsNum) > maxSkewSeconds) {
    return false;
  }
  const bodyBuf =
    rawBody instanceof Uint8Array ? Buffer.from(rawBody) : Buffer.from(String(rawBody ?? ''), 'utf8');
  const expected =
    'sha256=' +
    createHmac('sha256', secret)
      .update(`${tsText}.`, 'utf8')
      .update(bodyBuf)
      .digest('hex');
  const actualBuf = Buffer.from(signatureHeader.trim(), 'utf8');
  const expectedBuf = Buffer.from(expected, 'utf8');
  if (actualBuf.length !== expectedBuf.length) {
    return false;
  }
  return timingSafeEqual(actualBuf, expectedBuf);
}

/**
 * Unpacks recipient UIDs from a `msg.offline` webhook body, handling both plain
 * `to_uids` arrays and Base64+gzip `compress_to_uids` payloads with bounded memory.
 */
export function decodeOfflineRecipients(webhookPayload) {
  if (!webhookPayload || typeof webhookPayload !== 'object') {
    return [];
  }
  if (typeof webhookPayload.compress_to_uids === 'string' && webhookPayload.compress_to_uids.length > 0) {
    const compressed = Buffer.from(webhookPayload.compress_to_uids, 'base64');
    const unzipped = gunzipSync(compressed, { maxOutputLength: MAX_OFFLINE_GZIP_BYTES });
    const parsed = JSON.parse(unzipped.toString('utf8'));
    return Array.isArray(parsed) ? parsed.map(String) : [];
  }
  if (Array.isArray(webhookPayload.to_uids)) {
    return webhookPayload.to_uids.map(String);
  }
  return [];
}

/**
 * WuKongBackendClient provides a zero-dependency trusted-backend interface to
 * the WuKongIM v3 HTTP API, including micro-batched durable AI text streaming.
 */
export class WuKongBackendClient {
  constructor({
    apiUrl = process.env.WK_API_URL ?? 'http://127.0.0.1:5001',
    requestTimeoutMs = 10_000,
    maxRetries = 3,
    retryBaseDelayMs = 80,
    headers = {},
  } = {}) {
    this.apiUrl = String(apiUrl).replace(/\/+$/, '');
    this.requestTimeoutMs = requestTimeoutMs;
    this.maxRetries = Math.max(0, maxRetries);
    this.retryBaseDelayMs = Math.max(1, retryBaseDelayMs);
    this.defaultHeaders = { ...headers };
  }

  async _requestRaw(method, path, bodyObj) {
    const serializedBody = bodyObj !== undefined ? JSON.stringify(bodyObj) : undefined;
    let attempt = 0;
    while (true) {
      const controller = new AbortController();
      const timer = setTimeout(() => controller.abort(), this.requestTimeoutMs);
      let res;
      let text = '';
      try {
        res = await fetch(`${this.apiUrl}${path}`, {
          method,
          headers: {
            ...(serializedBody !== undefined ? { 'Content-Type': 'application/json' } : {}),
            ...this.defaultHeaders,
          },
          body: serializedBody,
          signal: controller.signal,
        });
        text = await res.text();
      } finally {
        clearTimeout(timer);
      }

      if (res.ok) {
        return text;
      }
      // Retry only transient 503 unavailability while reusing the exact idempotent body.
      if (res.status === 503 && attempt < this.maxRetries) {
        attempt += 1;
        await sleep(this.retryBaseDelayMs * 2 ** (attempt - 1));
        continue;
      }
      throw new WuKongHttpError({
        status: res.status,
        path,
        body: text,
        hint: res.headers.get('x-wk-error-hint') ?? '',
      });
    }
  }

  async provisionDeviceToken({ uid, token, deviceFlag = 1, deviceLevel = 1, deviceId } = {}) {
    const payload = {
      uid,
      token,
      device_flag: deviceFlag,
      device_level: deviceLevel,
      ...(deviceId ? { device_id: deviceId } : {}),
    };
    const raw = await this._requestRaw('POST', '/user/token', payload);
    return raw ? JSON.parse(raw) : { status: 200 };
  }

  async resolveRoute(uid) {
    const raw = await this._requestRaw('GET', `/route?uid=${encodeURIComponent(uid)}`);
    const parsed = JSON.parse(raw);
    const wsUrl = normalizeWsUrl(parsed.wss_addr || parsed.ws_addr);
    return {
      tcpAddr: String(parsed.tcp_addr ?? ''),
      wsAddr: String(parsed.ws_addr ?? ''),
      wssAddr: String(parsed.wss_addr ?? ''),
      wsUrl,
    };
  }

  async ensureChannel({
    channelId,
    channelType = CHANNEL_TYPE_GROUP,
    subscribers,
    memberSpecs,
    agentGroupPolicy,
    reset = false,
  }) {
    const body = {
      channel_id: channelId,
      channel_type: channelType,
      reset: reset ? 1 : 0,
      ...(Array.isArray(subscribers) ? { subscribers } : {}),
      ...(Array.isArray(memberSpecs) ? { member_specs: memberSpecs } : {}),
      ...(agentGroupPolicy ? { agent_group_policy: agentGroupPolicy } : {}),
    };
    const raw = await this._requestRaw('POST', '/channel', body);
    return raw ? JSON.parse(raw) : { status: 200 };
  }

  async sendMessage({
    fromUid,
    channelId,
    channelType,
    payload,
    clientMsgNo = `msg-${randomUUID()}`,
    setting = 0,
    header,
    threadRootMessageId,
    wakeUids,
    wakeAll,
    traceId,
    causationMsgId,
    hopDepth,
  }) {
    const hasRouting =
      (Array.isArray(wakeUids) && wakeUids.length > 0) ||
      wakeAll !== undefined ||
      traceId ||
      causationMsgId ||
      hopDepth !== undefined;

    const agentRouting = hasRouting
      ? {
          ...(Array.isArray(wakeUids) ? { wake_uids: wakeUids } : {}),
          ...(wakeAll !== undefined ? { wake_all: Boolean(wakeAll) } : {}),
          ...(traceId ? { trace_id: traceId } : {}),
          ...(causationMsgId ? { causation_msg_id: String(causationMsgId) } : {}),
          ...(hopDepth !== undefined ? { hop_depth: hopDepth } : {}),
        }
      : undefined;

    const reqBody = {
      from_uid: fromUid,
      channel_id: channelId,
      channel_type: channelType,
      client_msg_no: clientMsgNo,
      payload: encodePayloadBase64(payload),
      ...(setting ? { setting } : {}),
      ...(header ? { header } : {}),
      ...(threadRootMessageId ? { thread_root_message_id: String(threadRootMessageId) } : {}),
      ...(agentRouting ? { agent_routing: agentRouting } : {}),
    };

    const raw = await this._requestRaw('POST', '/message/send', reqBody);
    const messageId = extractRawDecimalMessageId(raw);
    const parsed = JSON.parse(raw);
    return {
      clientMsgNo: String(parsed.client_msg_no ?? clientMsgNo),
      messageId,
      messageSeq: Number(parsed.message_seq ?? 0),
      reasonCode: parsed.reason === undefined || parsed.reason === null ? REASON_SUCCESS : Number(parsed.reason),
      threadChannelId: parsed.thread_channel_id ? String(parsed.thread_channel_id) : undefined,
      threadChannelType: parsed.thread_channel_type ? Number(parsed.thread_channel_type) : undefined,
    };
  }

  async appendMessageEvent({
    fromUid,
    channelId,
    channelType,
    clientMsgNo,
    eventId,
    eventType,
    eventKey = 'main',
    visibility = 'public',
    payload = {},
    wakeUids,
    wakeAll,
  }) {
    const reqBody = {
      channel_id: channelId,
      channel_type: channelType,
      from_uid: fromUid,
      client_msg_no: clientMsgNo,
      event_id: eventId,
      event_key: eventKey,
      event_type: eventType,
      visibility,
      payload,
      ...(Array.isArray(wakeUids) ? { wake_uids: wakeUids } : {}),
      ...(wakeAll !== undefined ? { wake_all: Boolean(wakeAll) } : {}),
    };
    const raw = await this._requestRaw('POST', '/message/event', reqBody);
    return JSON.parse(raw);
  }

  /**
   * Pipes a sync/async text stream into a durable WuKongIM stream message
   * (`setting=2` + `stream.open` -> coalesced `stream.delta` -> `stream.finish`),
   * racing `AbortSignal` against blocked token reads and closing cleanly on errors.
   */
  async pipeTextStream({
    fromUid,
    channelId,
    channelType,
    stream,
    clientMsgNo = `stream-${randomUUID()}`,
    eventKey = 'main',
    visibility = 'public',
    flushIntervalMs = 40,
    flushMaxChars = 512,
    signal,
    basePayload = { type: 1, content: '' },
    buildSnapshot = (fullText) => ({ kind: 'text', text: fullText }),
    threadRootMessageId,
    wakeUids,
    wakeAll,
  }) {
    const baseAck = await this.sendMessage({
      fromUid,
      channelId,
      channelType,
      clientMsgNo,
      setting: SETTING_STREAM,
      payload: basePayload,
      threadRootMessageId,
    });
    if (baseAck.reasonCode !== REASON_SUCCESS) {
      throw new WuKongSendRejectedError({
        reasonCode: baseAck.reasonCode,
        channelId,
        channelType,
        clientMsgNo: baseAck.clientMsgNo,
        messageId: baseAck.messageId,
        messageSeq: baseAck.messageSeq,
      });
    }

    const targetChannelId = baseAck.threadChannelId ?? channelId;
    const targetChannelType = baseAck.threadChannelType ?? channelType;

    const sendEvent = (suffix, eventType, payload, extra = {}) =>
      this.appendMessageEvent({
        fromUid,
        channelId: targetChannelId,
        channelType: targetChannelType,
        clientMsgNo: baseAck.clientMsgNo,
        eventId: `${baseAck.clientMsgNo}:${eventKey}:${suffix}`,
        eventKey,
        eventType,
        visibility,
        payload,
        ...extra,
      });

    await sendEvent('open', 'stream.open', { kind: 'text' });

    let fullText = '';
    let pendingDelta = '';
    let deltaSeq = 0;

    const flushPending = async () => {
      if (pendingDelta.length === 0) {
        return;
      }
      const chunkToSend = pendingDelta;
      pendingDelta = '';
      deltaSeq += 1;
      await sendEvent(`delta:${deltaSeq}`, 'stream.delta', { kind: 'text', delta: chunkToSend });
    };

    const streamReader = createTextStreamReader(stream);
    let pendingNext = null;
    let onAbort = null;
    let abortPromise = null;
    if (signal) {
      abortPromise = signal.aborted
        ? Promise.resolve({ kind: 'aborted' })
        : new Promise((resolve) => {
            onAbort = () => resolve({ kind: 'aborted' });
            signal.addEventListener('abort', onAbort, { once: true });
          });
    }

    const cancelReader = async () => {
      if (pendingNext) {
        pendingNext.catch(() => {});
        pendingNext = null;
      }
      await streamReader.cancel();
    };

    try {
      while (true) {
        if (signal?.aborted) {
          await cancelReader();
          await flushPending();
          await sendEvent('cancel', 'stream.cancel', { kind: 'text' });
          await sendEvent('finish', 'stream.finish', { snapshot: buildSnapshot(fullText) });
          return {
            status: 'cancelled',
            channelId: targetChannelId,
            channelType: targetChannelType,
            clientMsgNo: baseAck.clientMsgNo,
            messageId: baseAck.messageId,
            messageSeq: baseAck.messageSeq,
            deltasSent: deltaSeq,
            text: fullText,
          };
        }

        if (!pendingNext) {
          pendingNext = streamReader.next();
        }

        const racers = [pendingNext.then((step) => ({ kind: 'step', step }))];
        if (abortPromise) {
          racers.push(abortPromise);
        }
        let timerId;
        if (pendingDelta.length > 0 && flushIntervalMs > 0) {
          racers.push(
            new Promise((resolve) => {
              timerId = setTimeout(() => resolve({ kind: 'timeout' }), flushIntervalMs);
            }),
          );
        }

        let raceResult;
        try {
          raceResult = await Promise.race(racers);
        } finally {
          if (timerId !== undefined) clearTimeout(timerId);
        }

        if (raceResult.kind === 'aborted') {
          continue;
        }
        if (raceResult.kind === 'timeout') {
          await flushPending();
          continue;
        }

        pendingNext = null;
        const { done, value } = raceResult.step;
        if (done) {
          break;
        }
        if (signal?.aborted) {
          continue;
        }

        fullText += value;
        pendingDelta += value;
        if (flushIntervalMs <= 0 || pendingDelta.length >= flushMaxChars) {
          await flushPending();
        }
      }

      await flushPending();
      await sendEvent(
        'finish',
        'stream.finish',
        { snapshot: buildSnapshot(fullText) },
        { wakeUids, wakeAll },
      );

      return {
        status: 'completed',
        channelId: targetChannelId,
        channelType: targetChannelType,
        clientMsgNo: baseAck.clientMsgNo,
        messageId: baseAck.messageId,
        messageSeq: baseAck.messageSeq,
        deltasSent: deltaSeq,
        text: fullText,
      };
    } catch (err) {
      await cancelReader();
      await flushPending().catch(() => {});
      const errMessage = err instanceof Error ? err.message : String(err);
      await sendEvent('error', 'stream.error', { kind: 'text', error: errMessage }).catch(() => {});
      await sendEvent('finish', 'stream.finish', { snapshot: buildSnapshot(fullText) }).catch(() => {});
      throw err;
    } finally {
      if (signal && onAbort) {
        signal.removeEventListener('abort', onAbort);
      }
    }
  }

  async syncChannelMessages({
    loginUid,
    channelId,
    channelType,
    startMessageSeq = 0,
    endMessageSeq = 0,
    limit = 50,
    pullMode = 1,
    includeEventMeta = true,
  }) {
    const raw = await this._requestRaw('POST', '/channel/messagesync', {
      login_uid: loginUid,
      channel_id: channelId,
      channel_type: channelType,
      start_message_seq: startMessageSeq,
      end_message_seq: endMessageSeq,
      limit,
      pull_mode: pullMode,
      ...(includeEventMeta ? { event_summary_mode: 'full' } : {}),
    });
    const parsed = parseJsonPreservingMessageIds(raw);
    const rawMessages = Array.isArray(parsed.messages) ? parsed.messages : [];
    const messages = rawMessages.map((item) => {
      const payloadText =
        typeof item.payload === 'string' && item.payload.length > 0
          ? Buffer.from(item.payload, 'base64').toString('utf8')
          : '';
      let payloadJson = null;
      if (payloadText) {
        try {
          payloadJson = JSON.parse(payloadText);
        } catch {
          payloadJson = null;
        }
      }
      const primaryLane = pickPrimaryEventLane(item.event_meta?.events);
      const streamText =
        typeof primaryLane?.snapshot?.text === 'string' ? primaryLane.snapshot.text : null;
      const rawId =
        item.message_idstr !== undefined && item.message_idstr !== null && String(item.message_idstr) !== ''
          ? String(item.message_idstr)
          : item.message_id !== undefined && item.message_id !== null
            ? String(item.message_id)
            : '';
      return {
        messageId: rawId,
        messageSeq: Number(item.message_seq ?? 0),
        clientMsgNo: String(item.client_msg_no ?? ''),
        fromUid: String(item.from_uid ?? ''),
        timestamp: Number(item.timestamp ?? 0),
        payloadText,
        payload: payloadJson ?? payloadText,
        eventMeta: item.event_meta ?? null,
        streamCompleted: Boolean(item.event_meta?.completed),
        streamText,
      };
    });
    return {
      more: Number(parsed.more ?? 0),
      messages,
    };
  }
}
