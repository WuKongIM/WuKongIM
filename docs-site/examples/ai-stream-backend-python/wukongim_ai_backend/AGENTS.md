# AGENTS.md — Python Trusted-Backend AI Stream Bridge (`wukongim-ai-backend`)

## Architecture & Security Boundaries

- **Single-node cluster sandbox**: Local development runs a 256-hash-slot WuKongIM v3 **single-node cluster** (`wukongim dev --output json`, built-in Pebble storage; no MySQL, Redis, Kafka, or Etcd). Verify `GET http://127.0.0.1:5001/readyz` returns `{"ready":true}` before running live checks.
- **Trusted-backend boundary**: This module calls the **WuKongIM HTTP API** (`:5001`) and must run exclusively inside your **trusted backend** (FastAPI, Starlette, Django, Flask, or Python agent workers). Never expose WuKongIM HTTP API endpoints directly to browsers or mobile clients; clients connect only to the Gateway (`:5200` WebSocket / `:5100` TCP) using credentials from `provision_device_token` + `resolve_route`.

## Handled v3 Wire Invariants

- **Base64 payloads**: `send_message` and `pipe_text_stream` / `pipe_text_stream_async` automatically Base64-encode `dict`, `str`, and `bytes` payloads on `POST /message/send`.
- **63-bit Snowflake ID safety**: `message_id` / `message_idstr` are normalized and returned as decimal `str` across send, stream, sync, and webhook helpers so downstream JSON serializers and browser clients never lose IEEE-754 precision.
- **Durable AI streaming (`setting=2` + coalesced `POST /message/event`)**: `pipe_text_stream` and `pipe_text_stream_async` commit the `setting=2` anchor (`reason_code == 1`), coalesce rapid LLM token chunks (`flush_interval_ms`, `flush_max_chars`), close streams cleanly on cancellation (`stream.cancel` + `stream.finish`) or model exceptions (`stream.error` + `stream.finish`), place `wake_uids` / `wake_all` at the top level of `stream.finish` for `ChannelTypeAgentGroup` (`12`), and retry transient `503` responses idempotently with stable `client_msg_no` and `event_id`.
- **Self-healing diagnostics**: `WuKongHttpError` surfaces the server's `X-WK-Error-Hint` response header directly in `.hint` and `str(err)`.

## Authoritative Contracts

- `https://docs.githubim.com/llms.txt`
- `https://docs.githubim.com/contracts/product-http.openapi.json`
- `https://docs.githubim.com/contracts/webhooks.openapi.json`
