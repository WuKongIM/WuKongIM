# AGENTS.md — TypeScript Trusted-Backend AI Stream Bridge (`@wukongim/ai-stream-backend`)

## Architecture & Security Boundaries

- **Single-node cluster sandbox**: Local development runs a 256-hash-slot WuKongIM v3 **single-node cluster** (`wukongim dev --output json`, built-in Pebble storage; no MySQL, Redis, Kafka, or Etcd). Verify `GET http://127.0.0.1:5001/readyz` returns `{"ready":true}` before running live checks.
- **Trusted-backend boundary**: This module calls the **WuKongIM HTTP API** (`:5001`) and must run exclusively inside your **trusted backend** (Next.js Route Handlers, Hono, Express, Fastify, or background workers). Never bundle or expose WuKongIM HTTP API endpoints to browsers or mobile clients; clients connect only to the Gateway (`:5200` WebSocket / `:5100` TCP) using credentials from `provisionDeviceToken` + `resolveRoute`.

## Handled v3 Wire Invariants

- **Base64 payloads**: `sendMessage` and `pipeTextStream` automatically Base64-encode JSON objects, UTF-8 strings, and `Uint8Array` payloads on `POST /message/send`.
- **63-bit Snowflake ID safety**: `sendMessage` extracts raw decimal `message_id` digits before `JSON.parse`, and `syncChannelMessages` reads `message_idstr` so 63-bit IDs never lose precision in IEEE-754 `Number`.
- **Durable AI streaming (`setting=2` + coalesced `POST /message/event`)**: `pipeTextStream` commits the `setting=2` anchor (`reasonCode === 1`), coalesces rapid LLM token chunks (`flushIntervalMs`, `flushMaxChars`), closes streams cleanly on `AbortSignal` (`stream.cancel` + `stream.finish`) or model errors (`stream.error` + `stream.finish`), places `wakeUids` / `wakeAll` at the top level of `stream.finish` for `ChannelTypeAgentGroup` (`12`), and retries transient `503` responses idempotently with stable `client_msg_no` and `event_id`.
- **Self-healing diagnostics**: `WuKongHttpError` surfaces the server's `X-WK-Error-Hint` response header directly in `.hint` and `error.message`.

## Authoritative Contracts

- `https://docs.githubim.com/llms.txt`
- `https://docs.githubim.com/contracts/product-http.openapi.json`
- `https://docs.githubim.com/contracts/webhooks.openapi.json`
