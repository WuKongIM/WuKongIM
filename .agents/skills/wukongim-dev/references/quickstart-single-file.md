# Single-File Runnable Recipes & Downstream `AGENTS.md`

## 1. End-to-End Node.js 22+ Messaging + Durable AI Streaming Recipe

> **Tip**: In real Node.js/TypeScript or Python backends, copy or import the zero-dependency `WuKongBackendClient` from `docs-site/examples/ai-stream-backend-ts/src/index.mjs` (`wk.pipeTextStream(...)`) or `docs-site/examples/ai-stream-backend-python/wukongim_ai_backend/client.py` (`await wk.pipe_text_stream_async(...)`) to get automatic 40 ms delta coalescing, `AbortSignal` `stream.cancel` handling, `503` idempotent retries, and Webhook HMAC-SHA256 verification out of the box.

Prerequisites:
1. A running WuKongIM v3 **single-node cluster** (`http://127.0.0.1:5001/readyz` returning `{"ready":true}`).
2. `npm install easyjssdk` in a scratch or BFF project.

```ts
import { pathToFileURL } from 'node:url';
import { WKIM, WKIMChannelType, WKIMEvent } from 'easyjssdk';

const WK_API_URL = process.env.WK_API_URL ?? 'http://127.0.0.1:5001';

async function wkPostRaw(path: string, body: unknown): Promise<string> {
  const res = await fetch(`${WK_API_URL}${path}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
  const text = await res.text();
  if (!res.ok) {
    const hint = res.headers.get('x-wk-error-hint');
    throw new Error(
      `POST ${path} failed (${res.status}): ${text}${hint ? ` [hint: ${hint}]` : ''}`,
    );
  }
  return text;
}

async function provisionUser(uid: string, token: string) {
  // Trusted backend only: issue device token and resolve WebSocket gateway URL.
  await wkPostRaw('/user/token', {
    uid,
    token,
    device_flag: 1, // WEB
    device_level: 1, // Master
  });
  const routeRes = await fetch(
    `${WK_API_URL}/route?uid=${encodeURIComponent(uid)}`,
  );
  if (!routeRes.ok) throw new Error(`GET /route failed: ${routeRes.status}`);
  const route = (await routeRes.json()) as { ws_addr: string; wss_addr?: string };
  const rawWs = route.wss_addr || route.ws_addr || '127.0.0.1:5200';
  const websocketUrl = rawWs.startsWith('ws://') || rawWs.startsWith('wss://')
    ? rawWs
    : `ws://${rawWs}`;
  return { uid, token, websocketUrl };
}

export async function runMinimalAIStreamDemo() {
  const aliceCreds = await provisionUser('alice', 'alice-dev-token');
  await provisionUser('ai-assistant', 'assistant-dev-token');

  const channelId = 'room-ai-demo-1';
  await wkPostRaw('/channel', {
    channel_id: channelId,
    channel_type: 2, // Group channel
    subscribers: ['alice', 'ai-assistant'],
  });

  const alice = WKIM.init(
    aliceCreds.websocketUrl,
    { uid: aliceCreds.uid, token: aliceCreds.token, deviceFlag: 1 },
    { singleton: false, debugLogging: false },
  );

  const clientMsgNo = `reply-${Date.now()}`;
  let resolveFinish!: () => void;
  const streamFinished = new Promise<void>((resolve, reject) => {
    const timer = setTimeout(
      () => reject(new Error(`Timed out waiting for stream.finish (${clientMsgNo})`)),
      5000,
    );
    resolveFinish = () => {
      clearTimeout(timer);
      resolve();
    };
  });

  const onMessage = (msg: unknown) => {
    console.log('[base message]', msg);
  };
  const onStreamEvent = (event: { type?: string; data?: { client_msg_no?: string } }) => {
    console.log('[stream event]', event);
    if (event?.type === 'stream.finish' && event?.data?.client_msg_no === clientMsgNo) {
      resolveFinish();
    }
  };

  alice.on(WKIMEvent.Message, onMessage);
  alice.on(WKIMEvent.CustomEvent, onStreamEvent);

  try {
    await alice.connect();

    // 1. User sends prompt from client SDK
    await alice.send(channelId, WKIMChannelType.Group, {
      type: 1,
      content: 'Summarize why single-binary messaging simplifies AI sandboxes.',
    });

    // 2. Trusted AI backend commits durable stream anchor (`setting: 2` = SettingStream)
    const basePayload = Buffer.from(
      JSON.stringify({ type: 1, content: '', status: 'streaming' }),
    ).toString('base64');

    const rawSend = await wkPostRaw('/message/send', {
      from_uid: 'ai-assistant',
      channel_id: channelId,
      channel_type: 2,
      client_msg_no: clientMsgNo,
      setting: 2,
      payload: basePayload,
    });
    // Preserve 63-bit message_id as a decimal string before JSON.parse
    const messageIdStr = rawSend.match(/"message_id"\s*:\s*(\d+)/)?.[1] ?? '';
    const sendMeta = JSON.parse(rawSend) as { reason?: number; message_seq?: number };
    if (sendMeta.reason !== undefined && sendMeta.reason !== 1) {
      throw new Error(`Stream base message rejected: reason=${sendMeta.reason}`);
    }
    console.log('[committed stream anchor]', { clientMsgNo, messageIdStr });

    // 3. Trusted AI backend streams serialized events via POST /message/event
    await wkPostRaw('/message/event', {
      channel_id: channelId,
      channel_type: 2,
      from_uid: 'ai-assistant',
      client_msg_no: clientMsgNo,
      event_id: `${clientMsgNo}:open`,
      event_key: 'main',
      event_type: 'stream.open',
      visibility: 'public',
      payload: { kind: 'text' },
    });

    const chunks = ['One Go binary. ', '256 Raft hash slots. ', 'Zero external DBs.'];
    let fullText = '';
    for (let i = 0; i < chunks.length; i += 1) {
      fullText += chunks[i];
      await wkPostRaw('/message/event', {
        channel_id: channelId,
        channel_type: 2,
        from_uid: 'ai-assistant',
        client_msg_no: clientMsgNo,
        event_id: `${clientMsgNo}:delta:${i}`,
        event_key: 'main',
        event_type: 'stream.delta',
        visibility: 'public',
        payload: { kind: 'text', delta: chunks[i] },
      });
    }

    await wkPostRaw('/message/event', {
      channel_id: channelId,
      channel_type: 2,
      from_uid: 'ai-assistant',
      client_msg_no: clientMsgNo,
      event_id: `${clientMsgNo}:finish`,
      event_key: 'main',
      event_type: 'stream.finish',
      visibility: 'public',
      payload: { snapshot: { kind: 'text', text: fullText } },
    });

    // Wait until the live WebSocket CustomEvent stream reaches stream.finish
    await streamFinished;

    // 4. Reconnect recovery check via POST /channel/messagesync with full event summary
    const recoveredRaw = await wkPostRaw('/channel/messagesync', {
      login_uid: 'alice',
      channel_id: channelId,
      channel_type: 2,
      start_message_seq: 0,
      end_message_seq: 0,
      limit: 20,
      pull_mode: 1,
      event_summary_mode: 'full',
    });
    const recovered = JSON.parse(recoveredRaw) as {
      messages?: Array<{ message_idstr: string; client_msg_no: string }>;
    };
    console.log('[recovered messages]', recovered.messages?.length ?? 0);
  } finally {
    alice.off(WKIMEvent.Message, onMessage);
    alice.off(WKIMEvent.CustomEvent, onStreamEvent);
    alice.destroy();
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  await runMinimalAIStreamDemo();
}
```

## 2. Drop-In `AGENTS.md` Snippet for Downstream Application Repositories

Copy this block into an application repository's `AGENTS.md` (or SDK package) so
future AI coding sessions follow WuKongIM v3 rules on the first try:

```markdown
## WuKongIM v3 Integration Rules

- **Cluster & Sandbox**: WuKongIM runs as a 256-hash-slot single-node cluster in local development (`wukongim dev --output json`, or `WK_NODE_ID=1 WK_NODE_DATA_DIR=/tmp/wk-dev WK_CLUSTER_LISTEN_ADDR=127.0.0.1:7001 WK_API_LISTEN_ADDR=127.0.0.1:5001 wukongim`). Verify `GET /readyz` returns `{"ready":true}` before running E2E tests, and inspect `X-WK-Error-Hint` on any HTTP `400` response.
- **Trusted-Backend Boundary**: Never call the WuKongIM HTTP API (`:5001`) directly from browser or mobile code. Provision tokens (`POST /user/token`), gateway routes (`GET /route`, `POST /route/batch`), channel membership, and history sync (`POST /channel/messagesync` with `event_summary_mode: "full"`) only through our trusted backend.
- **Wire & Type Invariants**:
  - `POST /message/send` requires a Base64-encoded `payload` string.
  - Always use `message_idstr` (decimal string) on sync, conversation, and webhook responses; never cast 63-bit Snowflake `message_id` values to JS `Number`.
  - For AI streaming, commit the base message with `setting: 2` (`SettingStream`) and wait for `reason == 1` before appending serialized `POST /message/event` (`stream.open` -> `stream.delta` -> `stream.finish` with `payload.snapshot`).
- **Authoritative Contracts**: Consult `https://docs.githubim.com/llms.txt` and `https://docs.githubim.com/contracts/product-http.openapi.json` before adding new WuKongIM endpoints.
```
