# AGENTS.md — Full-Stack AI Streaming Web Quickstart (`easyjssdk@2.0.5` + `WuKongBackendClient`)

## Architecture & Security Boundaries

- **Single-node cluster sandbox**: Local development runs a 256-hash-slot WuKongIM v3 **single-node cluster** (`wukongim dev`, built-in Pebble storage; no MySQL, Redis, Kafka, or Etcd). Verify `GET http://127.0.0.1:5001/readyz` returns `{"ready":true}` before starting the BFF.
- **Trusted-backend boundary**: Keep all **WuKongIM HTTP API** (`:5001`) calls and LLM API keys (`OPENAI_API_KEY`) strictly inside `src/server/` (our loopback-fenced **trusted backend** BFF). Browser modules under `public/` and `src/client/` must never call WuKongIM HTTP API endpoints directly; they authenticate via the BFF (`/api/session`), connect only to the Gateway WebSocket via `easyjssdk@2.0.5`, trigger cancellation via `/api/chat/stop`, and recover history on page refresh via `/api/chat/history`.

## Wire & Streaming Invariants

- **Durable AI streaming (`setting=2` + `POST /message/event`)**: `src/server/bff.mjs` pipes LLM token streams through `WuKongBackendClient.pipeTextStream`, committing a `setting=2` anchor (`reason == 1`) before writing 40 ms coalesced `stream.delta` events and terminal `stream.finish` snapshots.
- **Mid-stream Stop Generating**: `POST /api/chat/stop` aborts the per-reply `AbortController` immediately, emitting `stream.cancel` → `stream.finish` with the partial snapshot so the browser and refresh history agree.
- **63-bit Snowflake ID safety & reconnect recovery**: Always read `message_idstr` / `messageId` as strings on `/channel/messagesync` (`event_summary_mode: "full"`), and buffer arriving `WKIMEvent.CustomEvent` frames during recovery (`src/client/stream-state.mjs`).
- **Pinned SDK**: Uses `easyjssdk@2.0.5`. Never install retired `wukongimuniappsdk`.

## Verification & Authoritative Contracts

- Run `npm run check` (`node --test test/*.test.mjs` + syntax verification) after any edit.
- Authoritative machine-readable references:
  - `https://docs.githubim.com/llms.txt`
  - `https://docs.githubim.com/contracts/product-http.openapi.json`
