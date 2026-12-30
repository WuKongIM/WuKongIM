import assert from 'node:assert/strict';
import test from 'node:test';

import {
  applyCustomEvent,
  applyHistoryRecovery,
  createChatState,
  getActiveStreamClientMsgNo,
  upsertMessageItem,
} from '../src/client/stream-state.mjs';
import { createAiChatBff } from '../src/server/bff.mjs';
import {
  createSimulatedTokenStream,
  parseOpenAISSEStream,
} from '../src/server/openai-stream.mjs';

function makeJsonRequest(path, body, { host = '127.0.0.1:4173', origin = 'http://127.0.0.1:4173' } = {}) {
  const headers = new Headers({
    host,
    'content-type': 'application/json',
  });
  if (origin !== null) {
    headers.set('origin', origin);
  }
  return new Request(`http://${host}${path}`, {
    method: 'POST',
    headers,
    body: typeof body === 'string' ? body : JSON.stringify(body),
  });
}

test('BFF enforces loopback host, same-origin POST, UID validation, and bounded history limits', async () => {
  const calls = [];
  const bff = createAiChatBff({
    backend: {
      provisionDeviceToken: async (opts) => {
        calls.push(['token', opts]);
        return { status: 200 };
      },
      resolveRoute: async (uid) => {
        calls.push(['route', uid]);
        return { wsUrl: 'ws://127.0.0.1:5200', tcpAddr: '127.0.0.1:5100', wsAddr: '127.0.0.1:5200', wssAddr: '' };
      },
      ensureChannel: async (opts) => {
        calls.push(['channel', opts]);
        return { status: 200 };
      },
      sendMessage: async () => ({ clientMsgNo: 'u1', messageId: '1', messageSeq: 1, reasonCode: 1 }),
      pipeTextStream: async () => ({
        status: 'completed',
        channelId: 'ai-chat-alice',
        channelType: 2,
        clientMsgNo: 'r1',
        messageId: '2',
        messageSeq: 2,
        deltasSent: 1,
        text: 'ok',
      }),
      syncChannelMessages: async () => ({ more: 0, messages: [] }),
    },
  });

  const badHost = await bff.handleRequest(
    makeJsonRequest('/api/session', { uid: 'alice' }, { host: 'evil.example.com', origin: 'http://evil.example.com' }),
  );
  assert.equal(badHost.status, 403);

  const crossOrigin = await bff.handleRequest(
    makeJsonRequest('/api/session', { uid: 'alice' }, { origin: 'https://attacker.example' }),
  );
  assert.equal(crossOrigin.status, 403);

  const badUid = await bff.handleRequest(makeJsonRequest('/api/session', { uid: 'bad uid!' }));
  assert.equal(badUid.status, 400);

  const badLimit = await bff.handleRequest(
    makeJsonRequest('/api/chat/history', { uid: 'alice', channelId: 'ai-chat-alice', limit: 500 }),
  );
  assert.equal(badLimit.status, 400);

  // Cross-user channel mismatch must be rejected with 403 across send/stop/history
  const crossSend = await bff.handleRequest(
    makeJsonRequest('/api/chat/send', { uid: 'alice', channelId: 'ai-chat-bob', prompt: 'hi' }),
  );
  assert.equal(crossSend.status, 403);
  const crossHistory = await bff.handleRequest(
    makeJsonRequest('/api/chat/history', { uid: 'alice', channelId: 'ai-chat-bob', limit: 20 }),
  );
  assert.equal(crossHistory.status, 403);
  const crossStop = await bff.handleRequest(
    makeJsonRequest('/api/chat/stop', { uid: 'alice', channelId: 'ai-chat-bob', clientMsgNo: 'r1' }),
  );
  assert.equal(crossStop.status, 403);

  assert.equal(calls.length, 0, 'invalid requests must fail before calling WuKongIM HTTP API');

  const okSession = await bff.handleRequest(makeJsonRequest('/api/session', { uid: 'alice' }));
  assert.equal(okSession.status, 200);
  assert.equal(okSession.headers.get('cache-control'), 'no-store');
  const sessionBody = await okSession.json();
  assert.equal(sessionBody.uid, 'alice');
  assert.equal(sessionBody.channelId, 'ai-chat-alice');
  assert.equal(sessionBody.channelType, 2);
  assert.equal(sessionBody.wsUrl, 'ws://127.0.0.1:5200');
  assert.equal(sessionBody.assistantUid, 'ai-assistant');
  assert.ok(typeof sessionBody.token === 'string' && sessionBody.token.length >= 16);
  assert.equal(sessionBody.apiUrl, undefined, 'never expose WuKongIM HTTP API URL to browsers');
});

test('BFF /api/chat/send streams in background and /api/chat/stop aborts the active run promptly', async () => {
  let abortObserved = false;
  let releasePipe;
  const pipeFinished = new Promise((resolve) => {
    releasePipe = resolve;
  });

  const bff = createAiChatBff({
    backend: {
      provisionDeviceToken: async () => ({ status: 200 }),
      resolveRoute: async () => ({ wsUrl: 'ws://127.0.0.1:5200', tcpAddr: '127.0.0.1:5100', wsAddr: '', wssAddr: '' }),
      ensureChannel: async () => ({ status: 200 }),
      sendMessage: async () => ({ clientMsgNo: 'u-prompt', messageId: '10', messageSeq: 1, reasonCode: 1 }),
      pipeTextStream: async ({ signal, clientMsgNo }) => {
        await new Promise((resolve) => {
          if (signal.aborted) {
            abortObserved = true;
            resolve();
            return;
          }
          signal.addEventListener(
            'abort',
            () => {
              abortObserved = true;
              resolve();
            },
            { once: true },
          );
        });
        const out = {
          status: 'cancelled',
          channelId: 'ai-chat-alice',
          channelType: 2,
          clientMsgNo,
          messageId: '11',
          messageSeq: 2,
          deltasSent: 1,
          text: 'partial',
        };
        releasePipe(out);
        return out;
      },
      syncChannelMessages: async () => ({ more: 0, messages: [] }),
    },
    createModelStream: createSimulatedTokenStream,
  });

  const sendResp = await bff.handleRequest(
    makeJsonRequest('/api/chat/send', {
      uid: 'alice',
      channelId: 'ai-chat-alice',
      prompt: 'Explain single-binary Raft messaging',
    }),
  );
  assert.equal(sendResp.status, 202);
  const sendData = await sendResp.json();
  assert.equal(sendData.status, 'streaming');
  assert.ok(sendData.clientMsgNo);

  const stopResp = await bff.handleRequest(
    makeJsonRequest('/api/chat/stop', {
      uid: 'alice',
      channelId: 'ai-chat-alice',
      clientMsgNo: sendData.clientMsgNo,
    }),
  );
  assert.equal(stopResp.status, 200);
  assert.deepEqual(await stopResp.json(), { stopped: true, clientMsgNo: sendData.clientMsgNo });

  const pipeResult = await pipeFinished;
  assert.equal(abortObserved, true);
  assert.equal(pipeResult.status, 'cancelled');

  // Stopping again or unknown id is idempotent
  const stopAgain = await bff.handleRequest(
    makeJsonRequest('/api/chat/stop', {
      uid: 'alice',
      channelId: 'ai-chat-alice',
      clientMsgNo: sendData.clientMsgNo,
    }),
  );
  assert.equal(stopAgain.status, 200);
  assert.deepEqual(await stopAgain.json(), { stopped: false, clientMsgNo: sendData.clientMsgNo });
});

test('parseOpenAISSEStream extracts fragmented SSE deltas, trailing lines without newline, and stops at [DONE]', async () => {
  const encoder = new TextEncoder();
  const sseBody = new ReadableStream({
    start(controller) {
      controller.enqueue(encoder.encode(': keepalive\n\ndata: {"choices":[{"delta":{"content":"Hel'));
      controller.enqueue(encoder.encode('lo "}}]}\n\ndata: {"choices":[{"delta":{"content":"WuKongIM!"}}]}\n\ndata: [DONE]\n\n'));
      controller.close();
    },
  });

  const tokens = [];
  for await (const tok of parseOpenAISSEStream(sseBody)) {
    tokens.push(tok);
  }
  assert.deepEqual(tokens, ['Hello ', 'WuKongIM!']);

  // Trailing data line without trailing newline on AsyncIterable must still flush at EOF
  async function* asyncNoTrailingNewline() {
    yield encoder.encode('data: {"choices":[{"delta":{"content":"no-nl"}}]}');
  }
  const trailingTokens = [];
  for await (const tok of parseOpenAISSEStream(asyncNoTrailingNewline())) {
    trailingTokens.push(tok);
  }
  assert.deepEqual(trailingTokens, ['no-nl']);
});

test('stream-state reducer deduplicates events, applies UTF-8 offsets, and recovers cleanly on page reload', () => {
  const state = createChatState({ channelId: 'ai-chat-alice', channelType: 2, userUid: 'alice' });

  applyCustomEvent(state, {
    id: 'ev-1',
    type: 'stream.delta',
    data: {
      channel_id: 'ai-chat-alice',
      channel_type: 2,
      client_msg_no: 'reply-1',
      event_key: 'main',
      message_seq: 2,
      text_offset: 0,
      payload: { kind: 'text', delta: '你好，' },
    },
  });
  // Duplicate event_id must be ignored
  applyCustomEvent(state, {
    id: 'ev-1',
    type: 'stream.delta',
    data: {
      channel_id: 'ai-chat-alice',
      channel_type: 2,
      client_msg_no: 'reply-1',
      event_key: 'main',
      message_seq: 2,
      text_offset: 0,
      payload: { kind: 'text', delta: '你好，' },
    },
  });
  // Overlapping UTF-8 byte offset ("你好，" is 9 UTF-8 bytes; offset 6 overlaps "，")
  applyCustomEvent(state, {
    id: 'ev-2',
    type: 'stream.delta',
    data: {
      channel_id: 'ai-chat-alice',
      channel_type: 2,
      client_msg_no: 'reply-1',
      event_key: 'main',
      message_seq: 2,
      text_offset: 6,
      payload: { kind: 'text', delta: '，世界' },
    },
  });
  assert.equal(state.items.get('reply-1').text, '你好，世界');
  assert.equal(state.items.get('reply-1').status, 'generating');

  // Simulate page reload recovery from /api/chat/history + buffered finish event
  const reloaded = createChatState({ channelId: 'ai-chat-alice', channelType: 2, userUid: 'alice' });
  applyHistoryRecovery(
    reloaded,
    [
      {
        messageId: '2138162290057285632',
        messageSeq: 1,
        clientMsgNo: 'prompt-1',
        fromUid: 'alice',
        payload: { type: 1, content: 'Hi AI' },
        eventMeta: null,
        streamCompleted: false,
        streamText: null,
      },
      {
        messageId: '2138162290057285633',
        messageSeq: 2,
        clientMsgNo: 'reply-1',
        fromUid: 'ai-assistant',
        payload: { type: 1, content: '' },
        eventMeta: {
          completed: true,
          events: [{ event_key: 'main', status: 'closed', snapshot: { kind: 'text', text: '你好，世界！' } }],
        },
        streamCompleted: true,
        streamText: '你好，世界！',
      },
    ],
    [
      {
        id: 'ev-fin',
        type: 'stream.finish',
        data: {
          channel_id: 'ai-chat-alice',
          channel_type: 2,
          client_msg_no: 'reply-1',
          event_key: 'main',
          payload: { snapshot: { kind: 'text', text: '你好，世界！' } },
        },
      },
    ],
  );

  assert.equal(reloaded.items.get('prompt-1').role, 'user');
  assert.equal(reloaded.items.get('prompt-1').text, 'Hi AI');
  assert.equal(reloaded.items.get('reply-1').role, 'assistant');
  assert.equal(reloaded.items.get('reply-1').text, '你好，世界！');
  assert.equal(reloaded.items.get('reply-1').status, 'done');
  assert.equal(reloaded.items.get('reply-1').messageId, '2138162290057285633');
  assert.equal(getActiveStreamClientMsgNo(reloaded), null);

  // Unrelated channel messages are ignored; in-progress reloaded replies expose activeClientMsgNo
  const ignored = upsertMessageItem(reloaded, {
    channelId: 'other-channel',
    channelType: 2,
    clientMsgNo: 'foreign-1',
    fromUid: 'alice',
    payload: { type: 1, content: 'wrong room' },
  });
  assert.equal(ignored, null);
  assert.equal(reloaded.items.has('foreign-1'), false);

  const midStreamState = createChatState({ channelId: 'ai-chat-alice', channelType: 2, userUid: 'alice' });
  applyHistoryRecovery(midStreamState, [
    {
      messageId: '2138162290057285634',
      messageSeq: 3,
      clientMsgNo: 'reply-active',
      fromUid: 'ai-assistant',
      payload: { type: 1, content: '' },
      eventMeta: { completed: false, events: [{ event_key: 'main', status: 'open', snapshot: { kind: 'text', text: 'Working...' } }] },
      streamCompleted: false,
      streamText: 'Working...',
    },
  ]);
  assert.equal(getActiveStreamClientMsgNo(midStreamState), 'reply-active');
});
