import { randomBytes, randomUUID } from 'node:crypto';
import { createDefaultModelStreamFactory } from './openai-stream.mjs';

const CHANNEL_TYPE_GROUP = 2;
const DEFAULT_ASSISTANT_UID = 'ai-assistant';
const MAX_HISTORY_LIMIT = 100;
const MAX_PROMPT_CHARS = 8000;
const MAX_BODY_BYTES = 64 * 1024;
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
    const channelId = `ai-chat-${uid}`;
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
    if (typeof prompt !== 'string' || prompt.trim().length === 0 || prompt.length > MAX_PROMPT_CHARS) {
      return jsonResponse(400, { error: `prompt must be a non-empty string (<= ${MAX_PROMPT_CHARS} chars)` });
    }
    if (activeRuns.size >= MAX_ACTIVE_RUNS) {
      return jsonResponse(429, { error: 'too many concurrent AI stream runs' });
    }

    // Persist the user prompt when requested (or when caller did not send via easyjssdk directly).
    if (!body.skipUserMessage) {
      await backend.sendMessage({
        fromUid: uid,
        channelId,
        channelType: CHANNEL_TYPE_GROUP,
        clientMsgNo: typeof body.promptClientMsgNo === 'string' && body.promptClientMsgNo
          ? body.promptClientMsgNo
          : `prompt-${randomUUID()}`,
        payload: { type: 1, content: prompt.trim() },
      });
    }

    const clientMsgNo =
      typeof body.clientMsgNo === 'string' && body.clientMsgNo.trim()
        ? body.clientMsgNo.trim()
        : `reply-${randomUUID()}`;
    const controller = new AbortController();
    activeRuns.set(clientMsgNo, { channelId, controller });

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
      // Keep the finished promise briefly only until waitForRun resolves or clear immediately on next tick.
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
    const { channelId, clientMsgNo } = body;
    if (!isValidChannelId(channelId) || typeof clientMsgNo !== 'string' || !clientMsgNo.trim()) {
      return jsonResponse(400, { error: 'valid channelId and clientMsgNo are required' });
    }
    const entry = activeRuns.get(clientMsgNo.trim());
    if (!entry || entry.channelId !== channelId) {
      return jsonResponse(200, { stopped: false, clientMsgNo: clientMsgNo.trim() });
    }
    entry.controller.abort();
    return jsonResponse(200, { stopped: true, clientMsgNo: clientMsgNo.trim() });
  }

  async function handleChatHistory(body) {
    const { uid, channelId } = body;
    const limit = body.limit === undefined ? 40 : body.limit;
    if (!isValidUid(uid) || !isValidChannelId(channelId)) {
      return jsonResponse(400, { error: 'valid uid and channelId are required' });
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
