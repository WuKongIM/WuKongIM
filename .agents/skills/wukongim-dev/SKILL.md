---
name: wukongim-dev
description: Build real-time applications, durable AI streaming replies, human-in-the-loop tool approvals, multi-agent rooms (ChannelTypeAgentGroup = 12), chat, customer support, live rooms, notifications, and IoT on WuKongIM v3. Use whenever designing, scaffolding, integrating, testing, or debugging an application that uses WuKongIM, WuKongEasySDK (easyjssdk, Python, Rust, C#, C++, iOS, Android, Flutter), WuKongIMSDK (wukongimjssdk and mobile SDKs), WuKongIM HTTP API, Webhooks, or wkagentmcp.
---

# WuKongIM v3 Application Development

WuKongIM v3 collapses real-time connections, per-channel ordered persistence,
incremental AI streaming, and Multi-Raft replication into **one self-hosted Go
binary** with built-in Pebble storage and **256** hash slots —
**no MySQL, Redis, Kafka, or Etcd** required.

Every deployment is a cluster: a one-node deployment is a **single-node cluster**
running the exact same 256-hash-slot Raft path as a multi-node cluster. Never
design or assume a standalone mode that bypasses cluster semantics.

## 1. Zero-Config Single-Node Cluster Sandbox

Before writing or testing client integration code, spin up a 256-slot
**single-node cluster** locally and verify `/readyz`. No TOML file is required
for a development sandbox:

```bash
# Option A (Recommended): Zero-config 256-slot single-node cluster sandbox
# (`--output json` emits a single-line JSON readiness record; ephemeral data_dir auto-cleans on SIGINT/SIGTERM)
wukongim dev --output json

# Equivalent environment-only startup (supported on every v3.x binary):
WK_NODE_ID=1 \
WK_NODE_DATA_DIR="$(mktemp -d)" \
WK_CLUSTER_LISTEN_ADDR="127.0.0.1:7001" \
WK_API_LISTEN_ADDR="127.0.0.1:5001" \
wukongim

# Option B: Single-container Docker sandbox (override default -config entrypoint,
# point WK_LOG_DIR to /var/lib/wukongim/logs for non-root 10001:10001, and pin an exact SemVer tag)
docker run -d --name wukongim-dev \
  --entrypoint /usr/local/bin/wukongim \
  -p 127.0.0.1:5001:5001 -p 127.0.0.1:5100:5100 -p 127.0.0.1:5200:5200 \
  -e WK_NODE_ID=1 \
  -e WK_NODE_DATA_DIR=/var/lib/wukongim \
  -e WK_LOG_DIR=/var/lib/wukongim/logs \
  -e WK_CLUSTER_LISTEN_ADDR=127.0.0.1:7001 \
  -e WK_API_LISTEN_ADDR=0.0.0.0:5001 \
  ghcr.io/wukongim/wukongim:3.4.6
```

- **Non-TTY `config init` rule**: If you generate a persistent `wukongim.toml`
  from an automated shell or AI coding tool where stdout is not a TTY, pass
  `--admin-password-stdin` (at least 12 characters):
  `printf '%s\n' 'dev-manager-pass-123' | wukongim config init --config ./wukongim.toml --admin-password-stdin`
- **Readiness gate**: Always poll `curl --fail http://127.0.0.1:5001/readyz`
  until it returns HTTP `200` (`{"ready":true}`) before calling WuKongIM HTTP API
  endpoints or connecting SDK clients. Default client ports are `:5100` (TCP
  WKProto) and `:5200` (WebSocket WKProto & JSON-RPC).

## 2. Trusted-Backend Boundary & SDK Selection

- **Never expose the WuKongIM HTTP API** (`:5001`) directly to browsers, mobile
  apps, or untrusted devices. WuKongIM HTTP API routes have no end-user business
  authentication middleware; keep every `/user/token`, `/route`, `/route/batch`,
  `/channel*`, `/message/*`, and `/conversation/*` call inside your **trusted backend**
  or authenticated BFF.
- Untrusted clients authenticate with your application backend, receive
  `{ uid, token, wsAddr }`, and connect only to the WuKongIM Gateway (`:5100` /
  `:5200`).

| Integration Goal | Recommended Client / Tool | Key Boundary |
| --- | --- | --- |
| Full-stack AI streaming web app (ChatGPT-style typewriter + Stop Generating + reload recovery) | **`docs-site/examples/ai-streaming-web-quickstart`** (`easyjssdk` + loopback BFF) | End-to-end starter combining `WuKongBackendClient.pipeTextStream`, `POST /api/chat/stop` (`AbortController`), and `/api/chat/history` (`/channel/messagesync` `event_summary_mode: "full"`). See also `/en/guide/tutorials/vercel-ai-sdk`. |
| Trusted backend (Next.js, Hono, Express, FastAPI, LangGraph, OpenAI Agents) bridging LLM streams, tokens, routes, sync & webhooks | **`WuKongBackendClient`** (`docs-site/examples/ai-stream-backend-ts` & `docs-site/examples/ai-stream-backend-python`) | Zero-dependency single-file BFF helper: `pipeTextStream` / `pipe_text_stream_async` handles Base64, 63-bit `message_id`, 40 ms delta micro-batching, `AbortSignal` cancel, `503` idempotent retries, `X-WK-Error-Hint`, and Webhook HMAC-SHA256. See `/en/guide/tutorials/vercel-ai-sdk` and `/en/guide/tutorials/fastapi-langgraph`. |
| Default for most web, mobile, and backend apps (direct/group chat, AI streaming, support, live rooms, notifications, IoT) | **WuKongEasySDK** (`easyjssdk`, Python, Rust, C#, C++, iOS, Android, Flutter) — **recommended default** | Thin transport SDK sharing **100% of WuKongIM server capabilities** (offline history, conversations, unread, multi-device, push, live `CustomEvent`); pair with your trusted BFF calling WuKongIM HTTP API (`/en/sdk/easy/full-capabilities`). |
| Optional: apps that explicitly want an SDK-managed local DB, chat list, unread state machine, raw TCP binary, HarmonyOS, or UniApp | **WuKongIMSDK** (`wukongimjssdk`, Android, iOS, Flutter, HarmonyOS) | Managed-state WKProto SDK; register `syncMessagesCallback` and `syncConversationsCallback` routed through your trusted backend. |
| External AI agents & multi-agent rooms (`ChannelTypeAgentGroup = 12`) | **`wkagentmcp`** (MCP stdio / Streamable HTTP) or zero-dep **`AgentWorker`** (Node.js / Python) | Selective Wakeup (`wake_uids`), derived Threads (`t1/<parent_type>/<root_message_id>/<base64url(parent_id)>`), and Chain Guard (`reason_code = 31`). |

## 3. Core Messaging & AI Streaming Workflows

### A. Provision Credentials, Route, and Exchange Messages

1. **Provision device token (trusted backend)**: call `POST /user/token` with
   `{ "uid": "alice", "token": "alice-secret", "device_flag": 1, "device_level": 1 }`
   (`device_flag`: `0` APP, `1` WEB, `2` PC, `99` SYSTEM).
2. **Prepare group channels (trusted backend)**: person channels
   (`channel_type: 1`) need no pre-creation. Group channels (`channel_type: 2`)
   call `POST /channel` or `POST /channel/subscriber_add` before messaging.
3. **Resolve Gateway address**: call `GET /route?uid=alice` (or `POST /route/batch`
   for multiple UIDs) from the backend and return the WebSocket (`ws_addr` /
   `wss_addr`) or TCP (`tcp_addr`) endpoint to the client.
4. **Send & encode payloads accurately**:
   - Over HTTP `POST /message/send`, `payload` MUST be **Base64**-encoded bytes
     (for example, Base64 of `{"type":1,"content":"Hello"}`).
   - Over `easyjssdk` (`im.send(channelId, channelType, { type: 1, content: 'Hello' })`),
     pass a JSON-serializable object directly.
   - Always release listeners (`im.off(...)` + `im.destroy()`) on page/process
     teardown.

### B. Durable AI Streaming Replies (Replacing Fragile Raw SSE)

Use **one durable base message + serialized `POST /message/event` mutations** so
AI responses survive page refreshes, mobile backgrounding, and multi-device
handoffs (in Node.js/TypeScript or Python backends, prefer
`WuKongBackendClient.pipeTextStream` / `pipe_text_stream_async` from
`docs-site/examples/ai-stream-backend-ts` or
`docs-site/examples/ai-stream-backend-python` instead of hand-rolling raw HTTP
glue):

1. **Commit the stream anchor**: send the base reply via `POST /message/send`
   with `setting: 2` (`SettingStream`) — or `easyjssdk` with
   `{ clientMsgNo, setting: { stream: true } }` — using a persisted
   `client_msg_no`. Base stream messages cannot use `no_persist` or `sync_once`.
   Wait for `reason == 1` (`reasonCode === 1`) before writing events.
2. **Append serialized stream events** via `POST /message/event` matching the
   exact `channel_id`, `channel_type`, `from_uid`, and `client_msg_no`, with a
   unique idempotent `event_id` per step:
   - `stream.open` (`payload: { "kind": "text" }`)
   - `stream.delta` (`payload: { "kind": "text", "delta": "..." }`)
   - `stream.finish` (`payload: { "snapshot": { "kind": "text", "text": "..." } }`)
3. **Handle cancel, error, and reconnect**:
   - User cancel: abort LLM call → `stream.cancel` → `stream.finish`.
   - Model error: `stream.error` → `stream.finish`.
   - Reconnect recovery: call `POST /channel/messagesync` with
     `event_summary_mode: "full"` through your trusted backend to hydrate
     committed messages and stream snapshots in one round-trip without polling
     (`POST /message/eventsync` is the lower-level single-message event
     projection endpoint). If a Slot leader change causes `stream.finish` to
     fail closed for missing cached deltas, replay the full `snapshot` and retry
     `stream.finish` with the same idempotent `event_id`.

### C. Multi-Agent Collaboration (`ChannelTypeAgentGroup = 12`)

1. Create an AgentGroup (`channel_type: 12`) via `POST /channel` with
   `member_specs` (`actor_kind`: `human` | `agent`, `wake_mode`: `always` |
   `targeted`, `read_only`: `true` | `false`) and `agent_group_policy`
   (`max_consecutive_agent_turns`, `max_hop_depth` in `1..64`).
2. Direct turns with **Selective Wakeup**:
   - On `POST /message/send`, pass nested
     `agent_routing: { "wake_uids": ["agent_planner"], "trace_id": "..." }`.
   - On `POST /message/event` (`stream.finish` handoff), pass top-level `wake_uids`
     (or `wake_all`), because `/message/event` does not read `agent_routing`.
3. Isolate sub-tasks in derived `ChannelTypeThread` (`13`) channels encoded as
   `t1/<parent_type>/<root_message_id>/<base64url(parent_id)>`, respect
   **Chain Guard** soft-freezes (`reason_code = 31` resets when a `human` sends
   a durable message), or connect external MCP hosts via `wkagentmcp`.

## 4. v3 Anti-Hallucination Guardrails

- **Preserve 63-bit Snowflake message IDs without IEEE-754 precision loss**:
  Always read `message_idstr` on `/channel/messagesync`, `/conversation/list`,
  `/messages`, and Webhook payloads. Note that `POST /message/send` returns raw
  63-bit `message_id` (plus `client_msg_no`, `message_seq`, `reason`); in
  JavaScript/TypeScript, extract 63-bit `message_id` from raw JSON text before
  `JSON.parse` if needed rather than casting to `Number`.
- **Never emit raw string `payload` on HTTP `/message/send`**: The WuKongIM HTTP API
  expects Base64-encoded bytes; raw unencoded strings fail JSON/Base64 decoding.
- **Never use retired `wukongimuniappsdk`**: UniApp projects must use
  `wukongimjssdk` (`1.3.5`) and never manually set `config.platform` (`1.3.5`
  auto-detects `uni.connectSocket`, `wx.connectSocket`, or `WebSocket`; manual
  `config.platform` overrides skip socket factory initialization).
- **Never mutate `actor_kind` on an existing AgentGroup member**: `actor_kind`
  is immutable after creation (`409 actor_kind_immutable`); use
  `POST /channel/member_attributes` only for `wake_mode` and `read_only`.
- **Never append `/message/event` before base message commit**: Wait for base
  message quorum commit (`reason == 1`) with `setting=2`.
- **Inspect `X-WK-Error-Hint` on HTTP `400` responses**: `/message/send`,
  `/message/event`, and `/user/token` attach actionable self-healing remediation
  hints in the `X-WK-Error-Hint` response header without breaking legacy JSON
  error envelopes.

## 5. Reference Material

- Single-file runnable recipes & downstream `AGENTS.md` template:
  [references/quickstart-single-file.md](references/quickstart-single-file.md)
- Exact v3 HTTP endpoints, protocol dictionaries, reason codes, and OpenAPI /
  LLM contract URLs:
  [references/http-and-protocol-cheatsheet.md](references/http-and-protocol-cheatsheet.md)
- Framework-specific durable AI streaming guides:
  `https://docs.githubim.com/en/guide/tutorials/vercel-ai-sdk` (Next.js App Router + Vercel AI SDK) and
  `https://docs.githubim.com/en/guide/tutorials/fastapi-langgraph` (FastAPI + LangGraph / OpenAI Agents SDK)
