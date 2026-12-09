import test from 'node:test';
import assert from 'node:assert/strict';
import { gzipSync } from 'node:zlib';

import {
  CHANNEL_TYPE_AGENT_GROUP,
  CHANNEL_TYPE_THREAD,
  REASON_AGENT_LOOP_LIMIT_EXCEEDED,
  LoopLimitError,
  encodeAgentThreadId,
  decodeAgentThreadId,
  extractDecimalMessageId,
  parseJsonPreservingSnowflakeIds,
  shouldDispatchWakeup,
  parseOfflineWebhook,
  createColdStartWebhookServer,
  SerialChannelQueue,
} from '../src/index.mjs';

test('encodeAgentThreadId and decodeAgentThreadId round-trip 63-bit Snowflake root IDs', () => {
  const rootId = '9007199254740993123';
  const threadId = encodeAgentThreadId('dev-room/42+test', rootId);
  assert.ok(threadId.startsWith(`t1/${CHANNEL_TYPE_AGENT_GROUP}/${rootId}/`));
  assert.ok(!threadId.includes('='), 'base64url parent encoding must be unpadded');

  const decoded = decodeAgentThreadId(threadId);
  assert.deepEqual(decoded, {
    parentChannelType: CHANNEL_TYPE_AGENT_GROUP,
    parentChannelId: 'dev-room/42+test',
    rootMessageId: rootId,
  });

  assert.equal(decodeAgentThreadId('dev-room-42'), null);
  assert.throws(() => encodeAgentThreadId('', '100'), /parentChannelId/);
  assert.throws(() => encodeAgentThreadId('room-1', '0'), /positive decimal/);
  assert.throws(() => encodeAgentThreadId('room-1', 'not-a-number'), /positive decimal/);
});

test('parseJsonPreservingSnowflakeIds preserves 63-bit message_id precision beyond MAX_SAFE_INTEGER', () => {
  const raw = '{"message_id":9007199254740993888,"message_seq":42,"nested":{"message_id":9007199254740993999}}';
  const parsed = parseJsonPreservingSnowflakeIds(raw);
  assert.equal(extractDecimalMessageId(parsed), '9007199254740993888');
  assert.equal(parsed.nested.message_id, '9007199254740993999');
  assert.equal(parsed.message_seq, 42);
});

test('shouldDispatchWakeup suppresses self-echoes, stream.delta noise, and unrelated channels while matching derived threads', () => {
  const threadId = encodeAgentThreadId('dev-room-42', '9001');
  const otherThreadId = encodeAgentThreadId('other-room', '9001');

  assert.equal(
    shouldDispatchWakeup(
      { kind: 'recv', channelId: 'dev-room-42', fromUid: 'agent:coder' },
      { selfUid: 'agent:coder' },
    ),
    false,
    'self-sent recv must be suppressed by default',
  );
  assert.equal(
    shouldDispatchWakeup(
      { kind: 'recv', channelId: 'dev-room-42', fromUid: 'agent:coder' },
      { selfUid: 'agent:coder', includeSelf: true },
    ),
    true,
  );
  assert.equal(
    shouldDispatchWakeup(
      { kind: 'event', eventType: 'stream.delta', channelId: 'dev-room-42', fromUid: 'agent:planner' },
      { selfUid: 'agent:coder' },
    ),
    false,
    'intermediate stream.delta must not trigger wakeup',
  );
  assert.equal(
    shouldDispatchWakeup(
      { kind: 'event', eventType: 'stream.finish', channelId: 'dev-room-42', fromUid: 'agent:planner' },
      { selfUid: 'agent:coder' },
    ),
    true,
  );
  assert.equal(
    shouldDispatchWakeup(
      { kind: 'recv', channelId: threadId, channelType: CHANNEL_TYPE_THREAD, fromUid: 'alice' },
      { selfUid: 'agent:coder', channelFilter: 'dev-room-42' },
    ),
    true,
    'parent channel filter must match derived thread',
  );
  assert.equal(
    shouldDispatchWakeup(
      { kind: 'recv', channelId: otherThreadId, channelType: CHANNEL_TYPE_THREAD, fromUid: 'alice' },
      { selfUid: 'agent:coder', channelFilter: 'dev-room-42' },
    ),
    false,
  );
});

test('LoopLimitError captures reasonCode 31 metadata cleanly', () => {
  const err = new LoopLimitError({
    channelId: 'dev-room-42',
    clientMsgNo: 'cmn-1',
    reasonText: 'ReasonAgentLoopLimitExceeded',
  });
  assert.ok(err instanceof Error);
  assert.equal(err.reasonCode, REASON_AGENT_LOOP_LIMIT_EXCEEDED);
  assert.equal(err.channelId, 'dev-room-42');
  assert.match(err.message, /31/);
});

test('parseOfflineWebhook decodes both plain to_uids and gzip-compressed compress_to_uids', () => {
  const plain = parseOfflineWebhook({
    channel_id: 'dev-room-42',
    channel_type: CHANNEL_TYPE_AGENT_GROUP,
    from_uid: 'alice',
    message_idstr: '9007199254740993777',
    message_seq: 5,
    to_uids: ['agent:sleeper', 'agent:dba'],
  });
  assert.deepEqual(plain.toUids, ['agent:sleeper', 'agent:dba']);
  assert.equal(plain.messageId, '9007199254740993777');

  const gzPayload = gzipSync(Buffer.from('["agent:cold_a","agent:cold_b"]\n')).toString('base64');
  const compressed = parseOfflineWebhook({
    channel_id: 'dev-room-42',
    channel_type: CHANNEL_TYPE_AGENT_GROUP,
    from_uid: 'agent:coder',
    message_id: '9007199254740993778',
    compress: 'gzip',
    compress_to_uids: gzPayload,
  });
  assert.deepEqual(compressed.toUids, ['agent:cold_a', 'agent:cold_b']);
  assert.equal(compressed.messageId, '9007199254740993778');
});

test('createColdStartWebhookServer rejects non-loopback host and handles msg.offline + agent.loop_limit', async () => {
  assert.throws(
    () => createColdStartWebhookServer({ host: '0.0.0.0', port: 0 }),
    /loopback/i,
  );

  const offlineEvents = [];
  const loopEvents = [];
  const srv = createColdStartWebhookServer({
    host: '127.0.0.1',
    port: 0,
    onOfflineWakeup: async (ev) => { offlineEvents.push(ev); },
    onLoopLimit: async (ev) => { loopEvents.push(ev); },
  });
  const addr = await srv.start();
  try {
    const r1 = await fetch(`${addr.url}?event=msg.offline`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({
        channel_id: 'dev-room-42',
        channel_type: 12,
        from_uid: 'alice',
        message_idstr: '9001',
        to_uids: ['agent:sleeper'],
      }),
    });
    assert.equal(r1.status, 200);

    const r2 = await fetch(`${addr.url}?event=agent.loop_limit`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({
        event: 'agent.loop_limit',
        channel_id: 'dev-room-42',
        channel_type: 12,
        from_uid: 'agent:coder',
        consecutive_agent_turns: 4,
        max_consecutive_agent_turns: 4,
      }),
    });
    assert.equal(r2.status, 200);

    assert.equal(offlineEvents.length, 1);
    assert.deepEqual(offlineEvents[0].toUids, ['agent:sleeper']);
    assert.equal(loopEvents.length, 1);
    assert.equal(loopEvents[0].consecutiveAgentTurns, 4);
  } finally {
    await srv.close();
  }
});

test('SerialChannelQueue serializes same-channel tasks and isolates errors', async () => {
  const q = new SerialChannelQueue();
  const order = [];
  let inFlightA = 0;
  let overlapA = false;

  await Promise.all([
    q.enqueue('room-a', async () => {
      inFlightA++;
      if (inFlightA > 1) overlapA = true;
      order.push('a1-start');
      await new Promise((r) => setTimeout(r, 40));
      order.push('a1-end');
      inFlightA--;
      throw new Error('simulated handler failure');
    }).catch(() => {}),
    q.enqueue('room-a', async () => {
      inFlightA++;
      if (inFlightA > 1) overlapA = true;
      order.push('a2-start');
      await new Promise((r) => setTimeout(r, 15));
      order.push('a2-end');
      inFlightA--;
    }),
  ]);

  assert.equal(overlapA, false, 'same-channel tasks must not overlap');
  assert.deepEqual(order, ['a1-start', 'a1-end', 'a2-start', 'a2-end']);
});
