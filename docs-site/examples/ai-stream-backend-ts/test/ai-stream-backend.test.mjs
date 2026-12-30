import assert from 'node:assert/strict';
import { createHmac } from 'node:crypto';
import { createServer } from 'node:http';
import test from 'node:test';
import { gzipSync } from 'node:zlib';

import {
  WuKongBackendClient,
  WuKongHttpError,
  WuKongSendRejectedError,
  decodeOfflineRecipients,
  verifyWebhookSignature,
} from '../src/index.mjs';

function withMockServer(handler, fn) {
  return new Promise((resolve, reject) => {
    const server = createServer(async (req, res) => {
      const chunks = [];
      for await (const c of req) chunks.push(c);
      const rawBody = Buffer.concat(chunks).toString('utf8');
      await handler(req, res, rawBody);
    });
    server.listen(0, '127.0.0.1', async () => {
      const addr = server.address();
      const apiUrl = `http://127.0.0.1:${addr.port}`;
      try {
        resolve(await fn(apiUrl));
      } catch (err) {
        reject(err);
      } finally {
        server.close();
      }
    });
  });
}

test('sendMessage Base64-encodes payloads, preserves 63-bit Snowflake message_id, retries 503 idempotently, and surfaces X-WK-Error-Hint', async () => {
  const calls = [];
  await withMockServer(
    (req, res, rawBody) => {
      calls.push({ url: req.url, body: JSON.parse(rawBody) });
      if (calls.length === 1) {
        res.writeHead(503, { 'Content-Type': 'application/json' });
        res.end('{"error":"retry required"}');
        return;
      }
      if (calls.length === 2) {
        // 2138152361024032769 loses precision if parsed as IEEE-754 Number!
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(
          '{"client_msg_no":"' +
            calls[1].body.client_msg_no +
            '","message_id":2138152361024032769,"message_seq":7,"reason":1}',
        );
        return;
      }
      res.writeHead(400, {
        'Content-Type': 'application/json',
        'X-WK-Error-Hint': 'provide non-empty channel_id and channel_type',
      });
      res.end('{"error":"invalid request"}');
    },
    async (apiUrl) => {
      const client = new WuKongBackendClient({ apiUrl, retryBaseDelayMs: 5 });
      const ack = await client.sendMessage({
        fromUid: 'bot',
        channelId: 'room-1',
        channelType: 12,
        payload: { type: 1, content: 'Hello v3' },
        wakeUids: ['agent-coder'],
      });

      assert.equal(calls.length, 2);
      assert.equal(
        calls[0].body.client_msg_no,
        calls[1].body.client_msg_no,
        '503 retry must reuse the exact same client_msg_no',
      );
      assert.deepEqual(
        JSON.parse(Buffer.from(calls[1].body.payload, 'base64').toString('utf8')),
        { type: 1, content: 'Hello v3' },
      );
      assert.deepEqual(calls[1].body.agent_routing, { wake_uids: ['agent-coder'] });
      assert.equal(ack.messageId, '2138152361024032769');
      assert.equal(ack.messageSeq, 7);
      assert.equal(ack.reasonCode, 1);

      await assert.rejects(
        () =>
          client.sendMessage({
            fromUid: 'bot',
            channelId: '',
            channelType: 0,
            payload: 'bad',
          }),
        (err) => {
          assert.ok(err instanceof WuKongHttpError);
          assert.equal(err.status, 400);
          assert.match(err.hint, /channel_id/);
          assert.match(err.message, /X-WK-Error-Hint/);
          return true;
        },
      );
    },
  );
});

test('pipeTextStream coalesces rapid deltas, places top-level wake_uids on stream.finish, and rejects non-success base reason without appending events', async () => {
  const requests = [];
  let rejectNextSend = false;

  await withMockServer(
    (req, res, rawBody) => {
      const parsed = JSON.parse(rawBody);
      requests.push({ path: req.url, body: parsed });
      if (req.url === '/message/send') {
        const reason = rejectNextSend ? 31 : 1;
        res.writeHead(200, { 'Content-Type': 'application/json' });
        res.end(
          `{"client_msg_no":"${parsed.client_msg_no}","message_id":9007199254740993,"message_seq":1,"reason":${reason}}`,
        );
        return;
      }
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(
        JSON.stringify({
          status: 200,
          data: {
            client_msg_no: parsed.client_msg_no,
            event_key: parsed.event_key || 'main',
            event_id: parsed.event_id,
            msg_event_seq: requests.length,
            stream_status: parsed.event_type === 'stream.finish' ? 'closed' : 'open',
          },
        }),
      );
    },
    async (apiUrl) => {
      const client = new WuKongBackendClient({ apiUrl });

      async function* tokenGenerator() {
        for (const word of ['One ', 'binary, ', '256 ', 'hash ', 'slots!']) {
          yield word;
        }
      }

      const res = await client.pipeTextStream({
        fromUid: 'agent-planner',
        channelId: 'swarm-room',
        channelType: 12,
        stream: tokenGenerator(),
        flushIntervalMs: 50,
        flushMaxChars: 1024,
        wakeUids: ['agent-reviewer'],
      });

      assert.equal(res.status, 'completed');
      assert.equal(res.text, 'One binary, 256 hash slots!');
      assert.equal(res.messageId, '9007199254740993');
      // 5 rapid synchronous yields within 50ms must coalesce into 1 delta event!
      const deltaCalls = requests.filter(
        (r) => r.path === '/message/event' && r.body.event_type === 'stream.delta',
      );
      assert.equal(deltaCalls.length, 1);
      assert.equal(deltaCalls[0].body.payload.delta, 'One binary, 256 hash slots!');

      const finishCall = requests.find(
        (r) => r.path === '/message/event' && r.body.event_type === 'stream.finish',
      );
      assert.ok(finishCall);
      assert.deepEqual(finishCall.body.wake_uids, ['agent-reviewer']);
      assert.equal(finishCall.body.agent_routing, undefined);
      assert.equal(finishCall.body.payload.snapshot.text, 'One binary, 256 hash slots!');

      // Chain Guard / SendBan rejection on base message must fail closed before /message/event
      requests.length = 0;
      rejectNextSend = true;
      await assert.rejects(
        () =>
          client.pipeTextStream({
            fromUid: 'agent-planner',
            channelId: 'swarm-room',
            channelType: 12,
            stream: ['blocked'],
          }),
        (err) => {
          assert.ok(err instanceof WuKongSendRejectedError);
          assert.equal(err.reasonCode, 31);
          return true;
        },
      );
      assert.equal(
        requests.filter((r) => r.path === '/message/event').length,
        0,
        'must not emit /message/event when base message reason != 1',
      );
    },
  );
});

test('pipeTextStream emits stream.cancel + stream.finish on AbortSignal and stream.error + stream.finish on generator failure', async () => {
  const events = [];
  await withMockServer(
    (req, res, rawBody) => {
      const parsed = JSON.parse(rawBody);
      if (req.url === '/message/event') {
        events.push(parsed);
      }
      res.writeHead(200, { 'Content-Type': 'application/json' });
      res.end(
        req.url === '/message/send'
          ? `{"client_msg_no":"${parsed.client_msg_no}","message_id":101,"message_seq":2,"reason":1}`
          : `{"status":200,"data":{"client_msg_no":"${parsed.client_msg_no}","event_id":"${parsed.event_id}","event_key":"main","msg_event_seq":1,"stream_status":"open"}}`,
      );
    },
    async (apiUrl) => {
      const client = new WuKongBackendClient({ apiUrl });
      const ac = new AbortController();

      async function* cancellableTokens() {
        yield 'Partial ';
        ac.abort();
        yield 'ignored-after-abort';
      }

      const cancelled = await client.pipeTextStream({
        fromUid: 'bot',
        channelId: 'alice',
        channelType: 1,
        stream: cancellableTokens(),
        signal: ac.signal,
        flushIntervalMs: 0,
      });

      assert.equal(cancelled.status, 'cancelled');
      assert.equal(cancelled.text, 'Partial ');
      assert.deepEqual(
        events.map((e) => e.event_type),
        ['stream.open', 'stream.delta', 'stream.cancel', 'stream.finish'],
      );
      assert.equal(events.at(-1).payload.snapshot.text, 'Partial ');

      events.length = 0;
      async function* failingTokens() {
        yield 'Before boom';
        throw new Error('upstream model timeout');
      }

      await assert.rejects(
        () =>
          client.pipeTextStream({
            fromUid: 'bot',
            channelId: 'alice',
            channelType: 1,
            stream: failingTokens(),
            flushIntervalMs: 0,
          }),
        /upstream model timeout/,
      );
      assert.deepEqual(
        events.map((e) => e.event_type),
        ['stream.open', 'stream.delta', 'stream.error', 'stream.finish'],
      );
      assert.equal(events.at(-1).payload.snapshot.text, 'Before boom');
    },
  );
});

test('verifyWebhookSignature validates HMAC-SHA256 + timestamp skew and decodeOfflineRecipients unpacks compress_to_uids', () => {
  const secret = 'wk-webhook-secret-123';
  const rawBody = '{"event":"msg.offline","message_idstr":"2138152361024032769"}';
  const timestamp = '1767000000';
  const validSig =
    'sha256=' +
    createHmac('sha256', secret).update(`${timestamp}.${rawBody}`).digest('hex');

  assert.equal(
    verifyWebhookSignature({
      rawBody,
      timestampHeader: timestamp,
      signatureHeader: validSig,
      secret,
      nowSeconds: 1767000120,
    }),
    true,
  );
  assert.equal(
    verifyWebhookSignature({
      rawBody,
      timestampHeader: timestamp,
      signatureHeader: validSig,
      secret,
      nowSeconds: 1767000900, // exceeds 300s skew
    }),
    false,
  );
  assert.equal(
    verifyWebhookSignature({
      rawBody: rawBody + 'tampered',
      timestampHeader: timestamp,
      signatureHeader: validSig,
      secret,
      nowSeconds: 1767000010,
    }),
    false,
  );

  const compressed = gzipSync(Buffer.from(JSON.stringify(['u1', 'u2', 'u3']))).toString('base64');
  assert.deepEqual(decodeOfflineRecipients({ compress_to_uids: compressed }), ['u1', 'u2', 'u3']);
  assert.deepEqual(decodeOfflineRecipients({ to_uids: ['alice'] }), ['alice']);

  // Edge cases: NaN skew/now, negative skew, and duplicate array headers must fail closed.
  assert.equal(
    verifyWebhookSignature({
      rawBody,
      timestampHeader: timestamp,
      signatureHeader: validSig,
      secret,
      maxSkewSeconds: Number.NaN,
      nowSeconds: 1767000010,
    }),
    false,
  );
  assert.equal(
    verifyWebhookSignature({
      rawBody,
      timestampHeader: timestamp,
      signatureHeader: validSig,
      secret,
      maxSkewSeconds: -1,
      nowSeconds: 1767000010,
    }),
    false,
  );
  assert.equal(
    verifyWebhookSignature({
      rawBody,
      timestampHeader: [timestamp],
      signatureHeader: validSig,
      secret,
      nowSeconds: 1767000010,
    }),
    false,
  );
});

test('pipeTextStream aborts promptly while blocked on a slow LLM token, flushes UTF-8 EOF, and prefers main lane on sync', async () => {
  const events = [];
  await withMockServer(
    (req, res, rawBody) => {
      const parsed = JSON.parse(rawBody);
      if (req.url === '/message/event') {
        events.push(parsed);
      }
      res.writeHead(200, { 'Content-Type': 'application/json' });
      if (req.url === '/message/send') {
        res.end(`{"client_msg_no":"${parsed.client_msg_no}","message_id":202,"message_seq":3,"reason":1}`);
        return;
      }
      if (req.url === '/channel/messagesync') {
        res.end(
          '{"more":0,"messages":[{"message_id":9007199254740995,"message_seq":3,"client_msg_no":"m-multi","from_uid":"bot","timestamp":1,"payload":"","event_meta":{"completed":true,"events":[{"event_key":"analysis","snapshot":{"kind":"text","text":"Hidden thought"}},{"event_key":"main","snapshot":{"kind":"text","text":"Final main reply"}}]}}]}',
        );
        return;
      }
      res.end(
        `{"status":200,"data":{"client_msg_no":"${parsed.client_msg_no}","event_id":"${parsed.event_id}","event_key":"main","msg_event_seq":1,"stream_status":"open"}}`,
      );
    },
    async (apiUrl) => {
      const client = new WuKongBackendClient({ apiUrl });

      // 1. Slow blocked generator must abort promptly when AbortSignal fires
      const ac = new AbortController();
      async function* slowGenerator() {
        yield 'First ';
        await new Promise((resolve) => {
          const timer = setTimeout(resolve, 10_000);
          timer.unref?.();
        });
        yield 'never-reached';
      }
      const startedAt = Date.now();
      setTimeout(() => ac.abort(), 30);
      const res = await client.pipeTextStream({
        fromUid: 'bot',
        channelId: 'alice',
        channelType: 1,
        stream: slowGenerator(),
        signal: ac.signal,
        flushIntervalMs: 5,
      });
      const elapsedMs = Date.now() - startedAt;
      assert.equal(res.status, 'cancelled');
      assert.equal(res.text, 'First ');
      assert.ok(elapsedMs < 1500, `expected prompt abort, took ${elapsedMs}ms`);
      assert.deepEqual(
        events.map((e) => e.event_type),
        ['stream.open', 'stream.delta', 'stream.cancel', 'stream.finish'],
      );

      // 2. ReadableStream<Uint8Array> with truncated trailing UTF-8 byte sequence flushes replacement char on EOF
      events.length = 0;
      const truncatedUtf8 = new ReadableStream({
        start(controller) {
          controller.enqueue(new Uint8Array([0xe4, 0xbd])); // incomplete lead bytes of "你"
          controller.close();
        },
      });
      const utf8Res = await client.pipeTextStream({
        fromUid: 'bot',
        channelId: 'alice',
        channelType: 1,
        stream: truncatedUtf8,
        flushIntervalMs: 0,
      });
      assert.equal(utf8Res.text, '\uFFFD');

      // 2b. Aborting a blocked ReadableStream must cancel & unlock the stream reader promptly
      events.length = 0;
      let readableCancelled = false;
      const blockedReadable = new ReadableStream({
        start(controller) {
          controller.enqueue('Chunk1 ');
        },
        pull() {
          return new Promise(() => {}); // intentionally stuck until cancel()
        },
        cancel() {
          readableCancelled = true;
        },
      });
      const ac2 = new AbortController();
      setTimeout(() => ac2.abort(), 30);
      const cancelReadableRes = await client.pipeTextStream({
        fromUid: 'bot',
        channelId: 'alice',
        channelType: 1,
        stream: blockedReadable,
        signal: ac2.signal,
        flushIntervalMs: 5,
      });
      assert.equal(cancelReadableRes.status, 'cancelled');
      assert.equal(cancelReadableRes.text, 'Chunk1 ');
      assert.equal(readableCancelled, true, 'ReadableStream underlying cancel() must be invoked on abort');
      assert.equal(blockedReadable.locked, false, 'ReadableStream reader lock must be released after abort');

      // 3. Multi-lane sync prefers event_key === "main" over earlier "analysis" and preserves raw 63-bit message_id fallback
      const synced = await client.syncChannelMessages({
        loginUid: 'alice',
        channelId: 'bot',
        channelType: 1,
      });
      assert.equal(synced.messages.length, 1);
      assert.equal(synced.messages[0].streamText, 'Final main reply');
      assert.equal(synced.messages[0].messageId, '9007199254740995');
    },
  );
});
