# WuKongIM TypeScript / Node.js `AgentWorker` SDK Example

Zero-dependency TypeScript / Node.js 22+ SDK and framework adapters for WuKongIM `ChannelTypeAgentGroup` (`12`) and derived Threads (`t1/12/...`).

Uses only built-in Web / Node.js 22+ primitives (`WebSocket`, `fetch`, `node:http`, `node:crypto`, `node:zlib`) — no third-party runtime dependencies required.

## Included modules

- `src/index.mjs` + `src/index.d.mts`:
  - `AgentGroupControlClient`: trusted Product HTTP helper (`registerToken`, `createAgentGroup`, `listMembers`, `updateMemberAttributes`, `syncMessages`, `threadSummaries`, `sendMessage`, `appendStreamEvent`, `streamReply`) with 63-bit Snowflake `message_id` precision protection.
  - `AgentWorker`: persistent Gateway JSON-RPC WebSocket worker (`/route` discovery, `connect`, `ping` heartbeat, exponential backoff reconnect, automatic `recvack`, self-echo & `stream.delta` suppression, strict per-channel FIFO serial dispatch, `ctx.reply`, `ctx.replyInThread`, `ctx.streamReply`, `ctx.syncHistory`, and typed `LoopLimitError` for `reason_code = 31`).
  - `createColdStartWebhookServer` & `parseOfflineWebhook`: loopback-only Webhook receiver handling both plain `to_uids` and gzip-compressed `compress_to_uids` for `msg.offline` cold-start wakeups plus opt-in `agent.loop_limit` soft-freeze alerts.
- `examples/multi_agent_pipeline.ts`: end-to-end 2-agent (`agent:planner` -> `agent:coder`) streaming handoff + Thread reply demo.
- `examples/vercel_ai_adapter.ts`: ~50-line adapter bridging Vercel AI SDK `streamText(...).textStream` (or any `AsyncIterable<string>`) into `AgentWorker.streamReply`.
- `examples/cold_start_webhook.ts`: runnable loopback webhook server for cold-starting sleeping agents on demand.

## Verify locally

```bash
npm run check
```

## Run against a local WuKongIM single-node cluster

```bash
WK_API_URL=http://127.0.0.1:5001 node examples/multi_agent_pipeline.ts
```
