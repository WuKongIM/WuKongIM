# `@wukongim/ai-stream-backend`

Zero-dependency Node.js / TypeScript **trusted-backend** helper for WuKongIM v3 (`src/index.mjs` + `src/index.d.mts`). Copy `src/index.mjs` directly into a Next.js / Hono / Express BFF or import the package in a monorepo to bridge any `AsyncIterable<string>` or `ReadableStream<string>` (Vercel AI SDK `streamText().textStream`, OpenAI, Anthropic, Google GenAI) into durable WuKongIM v3 channels in one call.

## Quick Usage

```ts
import { WuKongBackendClient } from '@wukongim/ai-stream-backend';

const wk = new WuKongBackendClient({ apiUrl: process.env.WK_API_URL ?? 'http://127.0.0.1:5001' });

// 1. Provision browser/mobile credentials in your authenticated BFF route
await wk.provisionDeviceToken({ uid: 'alice', token: 'alice-session-token', deviceFlag: 1 });
const route = await wk.resolveRoute('alice'); // -> { wsUrl: 'ws://127.0.0.1:5200', tcpAddr: '127.0.0.1:5100' }

// 2. Pipe any LLM text stream into a person (1), group (2), support (10), or AgentGroup (12) channel
const result = await wk.pipeTextStream({
  fromUid: 'ai-assistant',
  channelId: 'alice',
  channelType: 1,
  stream: llmTextStream, // AsyncIterable<string> | Iterable<string> | ReadableStream<string>
  signal: request.signal, // automatic stream.cancel -> stream.finish on user stop!
});

// 3. Recover committed messages + full AI stream snapshots on reconnect
const history = await wk.syncChannelMessages({
  loginUid: 'alice',
  channelId: 'ai-assistant',
  channelType: 1,
});
```

## Verify Locally

```bash
node --test test/*.test.mjs
```
