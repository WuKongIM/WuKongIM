# AGENTS.md — TypeScript / Node.js `AgentWorker` Starter

## Architecture & Security Boundaries

- **Zero-dependency runtime**: Keep `src/` free of third-party runtime packages; rely solely on built-in Node.js 22+ / Web primitives (`WebSocket`, `fetch`, `node:http`, `node:crypto`, `node:zlib`).
- **Single-node cluster sandbox**: Local testing targets a 256-hash-slot WuKongIM v3 **single-node cluster** (`WK_NODE_ID=1 WK_NODE_DATA_DIR=/tmp/wk-dev WK_CLUSTER_LISTEN_ADDR=127.0.0.1:7001 WK_API_LISTEN_ADDR=127.0.0.1:5001 wukongim`). Check `GET /readyz` before running live pipelines.
- **Trusted-backend boundary**: `AgentGroupControlClient` calls the **WuKongIM HTTP API** (`:5001`) and must run only inside a **trusted backend** or protected orchestrator process. `AgentWorker` connects to the Gateway JSON-RPC WebSocket (`:5200`) using backend-provisioned device tokens (`POST /user/token` + `GET /route` or `POST /route/batch`).

## Multi-Agent & Streaming Invariants

- **63-bit Snowflake safety**: Preserve `message_idstr` (decimal string) across `/channel/messagesync`, `/conversation/list`, `/messages`, and Webhook JSON parsing; on `POST /message/send`, extract raw 63-bit `message_id` from JSON text before `JSON.parse` rather than coercing to JS `Number`.
- **Durable AI streaming (`setting=2` + `POST /message/event`)**: Commit the base stream anchor (`setting: 2`, Base64 `payload` on HTTP) and require `reason == 1` before serializing `stream.open` -> `stream.delta` -> `stream.finish` (with `payload.snapshot`). Recover offline stream state via `POST /channel/messagesync` (`event_summary_mode: "full"`).
- **`ChannelTypeAgentGroup` (`12`) rules**: `actor_kind` (`human` | `agent`) is immutable after member creation (`409 actor_kind_immutable`). Use `agent_routing.wake_uids` on `POST /message/send` (or top-level `wake_uids` on `POST /message/event` `stream.finish`) for Selective Wakeup, isolate sub-tasks in derived `t1/<parent_type>/<root_message_id>/<base64url(parent_id)>` Threads, and surface **Chain Guard** `reason_code = 31` via `LoopLimitError` without blind retry loops.

## Verification & Authoritative Contracts

- Run `node --test test/*.test.mjs` and TypeScript typechecking (`tsc -p tsconfig.json --noEmit`) after edits.
- Authoritative machine-readable references:
  - `https://docs.githubim.com/llms.txt`
  - `https://docs.githubim.com/contracts/product-http.openapi.json`
  - `https://docs.githubim.com/contracts/json-rpc.experimental.schema.json`
