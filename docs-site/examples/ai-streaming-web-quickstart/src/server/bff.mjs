import { randomBytes, randomUUID } from 'node:crypto';
import { createDefaultModelStreamFactory } from './openai-stream.mjs';

const CHANNEL_TYPE_GROUP = 2;
const DEFAULT_ASSISTANT_UID = 'ai-assistant';
const MAX_HISTORY_LIMIT = 100;
const MAX_PROMPT_CHARS = 8000;
export const MAX_BODY_BYTES = 64 * 1024;
const MAX_ACTIVE_RUNS = 64;

function jsonResponse(status, value) {
  return Response.json(value, {
    status,
    headers: { 'cache-control': 'no-store' },
  });
}

function hostnameFromHostHeader(host) {
  if (!host) return '';
  if (host.startsWith('[')) {
    const end = host.indexOf(']');
    return end > 0 ? host.slice(1, end).toLowerCase() : '';
  }
  return host.split(':', 1)[0]?.toLowerCase() ?? '';
}

function isLoopbackHost(hostHeader, fallbackHost) {
  const host = hostnameFromHostHeader(hostHeader || fallbackHost);
  return host === '127.0.0.1' || host === 'localhost' || host === '::1';
}

function isSameOrigin(request) {
  const origin = request.headers.get('origin');
  if (!origin) return true;
  try {
    const originUrl = new URL(origin);
    const reqHost = request.headers.get('host') || new URL(request.url).host;
    return originUrl.host.toLowerCase() === reqHost.toLowerCase();
  } catch {
    return false;
  }
}

function isValidUid(value) {
  return typeof value === 'string' && /^[A-Za-z0-9._-]{1,64}$/.test(value);
}

function isValidChannelId(value) {
  return typeof value === 'string' && /^[A-Za-z0-9._:-]{1,128}$/.test(value);
}

function ownedChannelId(uid) {
  return `ai-chat-${uid}`;
}

async function readBoundedJson(request) {
  const raw = await request.text();
  if (Buffer.byteLength(raw, 'utf8') > MAX_BODY_BYTES) {
    return { errorStatus: 413, error: 'request body too large' };
  }
  try {
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return { errorStatus: 400, error: 'request body must be a JSON object' };
    }
    return { body: parsed };
  } catch {
    return { errorStatus: 400, error: 'invalid JSON request body' };
  }
}

/**
 * Creates a loopback-fenced trusted-backend BFF handler for the full-stack AI
 * streaming web quickstart (`/api/session`, `/api/chat/send`, `/api/chat/stop`,
 * `/api/chat/history`).
 */
export function createAiChatBff({
  backend,
  assistantUid = DEFAULT_ASSISTANT_UID,
  createModelStream = createDefaultModelStreamFactory(),
  tokenFactory = () => randomBytes(18).toString('hex'),
  onRunError = () => {},
}) {
  const activeRuns = new Map();
  const runPromises = new Map();

  async function handleSession(body) {
    const uid = body.uid;
    if (!isValidUid(uid)) {
      return jsonResponse(400, { error: 'uid must match /^[A-Za-z0-9._-]{1,64}$/' });
    }
    const channelId = ownedChannelId(uid);
    const token = tokenFactory();

    await backend.provisionDeviceToken({ uid, token, deviceFlag: 1, deviceLevel: 1 });
    await backend.ensureChannel({
      channelId,
      channelType: CHANNEL_TYPE_GROUP,
      subscribers: [uid, assistantUid],
    });
    const route = await backend.resolveRoute(uid);
    if (!route.wsUrl) {
      return jsonResponse(502, { error: 'WuKongIM /route did not return a WebSocket address' });
    }
    return jsonResponse(200, {
      uid,
      token,
      wsUrl: route.wsUrl,
      channelId,
      channelType: CHANNEL_TYPE_GROUP,
      assistantUid,
    });
  }

  async function handleChatSend(body) {
    const { uid, channelId, prompt } = body;
    if (!isValidUid(uid) || !isValidChannelId(channelId)) {
      return jsonResponse(400, { error: 'valid uid and channelId are required' });
    }
    if (channelId !== ownedChannelId(uid)) {
      return jsonResponse(403, { error: 'channelId does not belong to uid' });
    }
    if (typeof prompt !== 'string' || prompt.trim().length === 0 || prompt.length > MAX_PROMPT_CHARS) {
      return jsonResponse(400, { error: `prompt must be a non-empty string (<= ${MAX_PROMPT_CHARS} chars)` });
    }
    if (activeRuns.size >= MAX_ACTIVE_RUNS) {
      return jsonResponse(429, { error: 'too many concurrent AI stream runs' });
    }

    await backend.sendMessage({
      fromUid: uid,
      channelId,
      channelType: CHANNEL_TYPE_GROUP,
      clientMsgNo: `prompt-${randomUUID()}`,
      payload: { type: 1, content: prompt.trim() },
    });

    const clientMsgNo = `reply-${randomUUID()}`;
    const controller = new AbortController();
    activeRuns.set(clientMsgNo, { uid, channelId, controller });

    const runPromise = (async () => {
      try {
        const stream = createModelStream(prompt.trim(), controller.signal);
        return await backend.pipeTextStream({
          fromUid: assistantUid,
          channelId,
          channelType: CHANNEL_TYPE_GROUP,
          clientMsgNo,
          stream,
          signal: controller.signal,
        });
      } catch (err) {
        onRunError(err);
        return { status: 'error', clientMsgNo, error: err instanceof Error ? err.message : String(err) };
      } finally {
        activeRuns.delete(clientMsgNo);
      }
    })();

    runPromises.set(clientMsgNo, runPromise);
    runPromise.finally(() => {
      setTimeout(() => runPromises.delete(clientMsgNo), 5_000).unref?.();
    });

    return jsonResponse(202, {
      status: 'streaming',
      channelId,
      channelType: CHANNEL_TYPE_GROUP,
      clientMsgNo,
    });
  }

  async function handleChatStop(body) {
    const { uid, channelId, clientMsgNo } = body;
    if (!isValidUid(uid) || !isValidChannelId(channelId) || typeof clientMsgNo !== 'string' || !clientMsgNo.trim()) {
      return jsonResponse(400, { error: 'valid uid, channelId, and clientMsgNo are required' });
    }
    if (channelId !== ownedChannelId(uid)) {
      return jsonResponse(403, { error: 'channelId does not belong to uid' });
    }
    const targetMsgNo = clientMsgNo.trim();
    const entry = activeRuns.get(targetMsgNo);
    if (!entry || entry.channelId !== channelId || entry.uid !== uid) {
      return jsonResponse(200, { stopped: false, clientMsgNo: targetMsgNo });
    }
    entry.controller.abort();
    return jsonResponse(200, { stopped: true, clientMsgNo: targetMsgNo });
  }

  async function handleChatHistory(body) {
    const { uid, channelId } = body;
    const limit = body.limit === undefined ? 40 : body.limit;
    if (!isValidUid(uid) || !isValidChannelId(channelId)) {
      return jsonResponse(400, { error: 'valid uid and channelId are required' });
    }
    if (channelId !== ownedChannelId(uid)) {
      return jsonResponse(403, { error: 'channelId does not belong to uid' });
    }
    if (!Number.isSafeInteger(limit) || limit < 1 || limit > MAX_HISTORY_LIMIT) {
      return jsonResponse(400, { error: `limit must be an integer between 1 and ${MAX_HISTORY_LIMIT}` });
    }
    const page = await backend.syncChannelMessages({
      loginUid: uid,
      channelId,
      channelType: CHANNEL_TYPE_GROUP,
      limit,
      pullMode: 1,
      includeEventMeta: true,
    });
    return jsonResponse(200, page);
  }

  async function handleRequest(request) {
    const url = new URL(request.url);
    if (!isLoopbackHost(request.headers.get('host'), url.host)) {
      return jsonResponse(403, { error: 'development BFF accepts loopback hosts only' });
    }
    if (request.method !== 'POST') {
      return jsonResponse(405, { error: 'method not allowed' });
    }
    if (!isSameOrigin(request)) {
      return jsonResponse(403, { error: 'cross-origin POST requests are rejected' });
    }
    const decoded = await readBoundedJson(request);
    if (decoded.error) {
      return jsonResponse(decoded.errorStatus, { error: decoded.error });
    }

    switch (url.pathname) {
      case '/api/session':
        return handleSession(decoded.body);
      case '/api/chat/send':
        return handleChatSend(decoded.body);
      case '/api/chat/stop':
        return handleChatStop(decoded.body);
      case '/api/chat/history':
        return handleChatHistory(decoded.body);
      default:
        return jsonResponse(404, { error: 'not found' });
    }
  }

  return {
    handleRequest,
    waitForRun(clientMsgNo) {
      return runPromises.get(clientMsgNo) ?? Promise.resolve(null);
    },
  };
}
