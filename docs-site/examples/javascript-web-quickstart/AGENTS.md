# AGENTS.md — JavaScript Web Quickstart (`wukongimjssdk@1.3.5`)

## Architecture & Security Boundaries

- **Single-node cluster topology**: Local development runs a 256-hash-slot WuKongIM v3 **single-node cluster** (built-in Pebble storage; no MySQL, Redis, Kafka, or Etcd). Poll `GET http://127.0.0.1:5001/readyz` for `{"ready":true}` before running live browser checks.
- **Trusted-backend boundary**: Keep all **WuKongIM HTTP API** (`:5001`) calls (`/user/token`, `/route`, `/channel/messagesync`) inside `src/server/` (our **trusted backend** BFF). Browser modules under `src/client/` must never call WuKongIM HTTP API endpoints directly; they authenticate via the BFF and connect only to the Gateway WebSocket (`ws_addr` / `wss_addr`).

## Wire & SDK Invariants

- **Pinned SDK**: This sample pins `wukongimjssdk` `1.3.5` and Node.js `>=20.11`. Do not introduce retired `wukongimuniappsdk`.
- **63-bit Snowflake IDs**: Always read, compare, and display `message_idstr` as a string on `/channel/messagesync` responses; never convert 63-bit message IDs to JavaScript `Number`.
- **Payloads & Sync Limits**: WuKongIM HTTP API `/message/send` and `/channel/messagesync` carry Base64-encoded message payloads (`src/client/payload.ts`), and person history sync honors `MAX_PERSON_MESSAGE_SYNC_LIMIT` (`10000`).

## Verification & Authoritative Contracts

- Run `npm run check` (`npm test && npm run build`) after any edit.
- Authoritative machine-readable references:
  - `https://docs.githubim.com/llms.txt`
  - `https://docs.githubim.com/contracts/javascript-web-quickstart.openapi.json`
  - `https://docs.githubim.com/contracts/product-http.openapi.json`
