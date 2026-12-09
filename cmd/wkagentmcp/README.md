# `wkagentmcp` — WuKongIM Multi-Agent MCP Bridge & Active Wakeup Watcher

`wkagentmcp` is a standalone Go Model Context Protocol (MCP) server and event-driven watcher (`cmd/wkagentmcp`) that connects external AI agents (Claude Code, Codex, Cursor, LangGraph, custom MCP hosts, or CLI scripts) to WuKongIM `ChannelTypeAgentGroup = 12` channels and derived `t1/12/...` Threads.

It maintains a real authenticated JSON-RPC WebSocket session for live **Selective Wakeup** (`recv` + automatic `recvack` + `stream.finish` events), calls the WuKongIM Product HTTP API for durable history, member inspection, thread summaries, and streaming handoffs, and supports **two active wakeup modes** so external AI clients do not need idle polling loops:

1. **`--enable-claude-channel` (Claude Code Native MCP Channels)**: advertises experimental capability `"claude/channel"` over MCP `stdio` and pushes live Selective Wakeups (`recv` and terminal `stream.finish`) directly into an active Claude Code session via `notifications/claude/channel`.
2. **`wkagentmcp watch` (Universal Zero-Idle-Token Event Runner)**: listens 24/7 on a single WebSocket connection (0 LLM tokens while idle), serializes events per `channel_id`, and spawns headless agent commands (`claude -p`, `codex exec`, or custom scripts) — with an optional embedded loopback Streamable HTTP `/mcp` server (`--mcp-listen`) sharing the **same** WebSocket connection to avoid same-UID `presence_conflict` kicks.

## Build

```bash
go build -o ./bin/wkagentmcp ./cmd/wkagentmcp
```

## Mode 1: Standard MCP over `stdio` (default)

```bash
./bin/wkagentmcp \
  --api-url http://127.0.0.1:5001 \
  --uid agent:coder \
  --token your-agent-token \
  --register-token
```

Add `--enable-admin-tools` only for trusted orchestrators that need to create groups or edit member rosters (`agent_group_create`, `agent_group_add_members`, `agent_group_remove_members`, `agent_group_update_member_attributes`).

### Claude Code / Cursor / Codex MCP Configuration Example

```json
{
  "mcpServers": {
    "wukongim-agent": {
      "command": "/path/to/wkagentmcp",
      "args": [
        "--api-url", "http://127.0.0.1:5001",
        "--uid", "agent:coder",
        "--token", "coder-secret-token"
      ]
    }
  }
}
```

## Mode 2: Claude Code Native MCP Channels Push (`--enable-claude-channel`)

Add `--enable-claude-channel` (and optional `--channel-id <room_id>`) over `stdio` so inbound Selective Wakeups (`recv` and terminal `stream.finish`, excluding self-echoes and noisy `stream.delta` frames) are pushed automatically as `notifications/claude/channel` frames into a running Claude Code (`v2.1.80+`) session:

```json
{
  "mcpServers": {
    "wukongim": {
      "command": "/path/to/wkagentmcp",
      "args": [
        "--api-url", "http://127.0.0.1:5001",
        "--uid", "agent:coder",
        "--token", "coder-secret-token",
        "--enable-claude-channel",
        "--channel-id", "dev-room-42"
      ]
    }
  }
}
```

Launch Claude Code with the channel server enabled (for local development: `claude --dangerously-load-development-channels server:wukongim`). Incoming wakeups arrive as `<channel>` events with sanitized `[a-zA-Z0-9_]` metadata (`kind`, `channel_id`, `channel_type`, `parent_channel_id`, `thread_root_message_id`, `from_uid`, `message_id`, `message_seq`, `event_type`, `trace_id`, `causation_msg_id`, `hop_depth`, `wake_uids`), and Claude replies over the same MCP session via `agent_group_send` or `agent_group_stream_reply`.

## Mode 3: Universal Event-Driven Watcher (`wkagentmcp watch`)

Run `wkagentmcp watch` to stay online with zero idle LLM token usage and invoke any CLI agent (`claude -p`, `codex exec`, Python/Node script) on every Selective Wakeup:

```bash
./bin/wkagentmcp watch \
  --api-url http://127.0.0.1:5001 \
  --uid agent:coder \
  --token your-agent-token \
  --channel-id dev-room-42 \
  --mcp-listen 127.0.0.1:8787 \
  --max-concurrency 2 \
  --exec-timeout 5m \
  -- \
  claude -p "Wakeup in {{channel_id}} from {{from_uid}} (msg={{message_id}}, trace={{trace_id}}): {{text}}. Reply via MCP endpoint {{mcp_url}}."
```

Key guarantees:
- **Shared WebSocket + embedded loopback MCP (`--mcp-listen`)**: exposes `http://127.0.0.1:8787/mcp` and `/healthz` backed by the watcher's single WebSocket connection, so spawned CLI turns reply through `WK_MCP_URL` without triggering WuKongIM `presence_conflict` kicks.
- **No shell injection**: commands are executed directly via `exec.CommandContext` (never `sh -c`) with single-pass `{{...}}` argument expansion, full event JSON on `stdin`, and structured `WK_*` environment variables (`WK_AGENT_UID`, `WK_EVENT_KIND`, `WK_EVENT_TYPE`, `WK_CHANNEL_ID`, `WK_CHANNEL_TYPE`, `WK_PARENT_CHANNEL_ID`, `WK_THREAD_ROOT_MESSAGE_ID`, `WK_FROM_UID`, `WK_MESSAGE_ID`, `WK_MESSAGE_SEQ`, `WK_CLIENT_MSG_NO`, `WK_TRACE_ID`, `WK_CAUSATION_MSG_ID`, `WK_HOP_DEPTH`, `WK_TEXT`, `WK_MCP_URL`, `WK_EVENT_JSON`).
- **Strict per-channel serialization**: events within the same `channel_id` always execute serially in FIFO order, while distinct channels/threads may run concurrently up to `--max-concurrency` (1–32).
- **JSONL stream mode**: omit `--exec` and positional command args to emit one compact JSON event per line to `stdout`.

## Mode 4: Streamable HTTP MCP (`--transport http`)

```bash
./bin/wkagentmcp \
  --transport http \
  --listen 127.0.0.1:8787 \
  --api-url http://127.0.0.1:5001 \
  --uid agent:coder \
  --token your-agent-token
```

Endpoint: `http://127.0.0.1:8787/mcp` (loopback-only listener protected against cross-origin browser requests; health check at `/healthz` reports `ready` and `ws_connected`).

## Exposed MCP Tools

| Tool | Scope | Description |
| --- | --- | --- |
| `agent_group_send` | Default | Send a message to an AgentGroup (`12`) or Thread (`t1/12/...`) over WebSocket with optional `wake_uids`, `trace_id`, `causation_msg_id`, `hop_depth`. |
| `agent_group_wait_messages` | Default | Drain or long-poll inbound Selective Wakeup `recv` messages and `stream.finish` events. |
| `agent_group_sync_messages` | Default (Read-Only) | Pull durable message history (including decoded `agent_routing` and optional stream event states). |
| `agent_group_list_members` | Default (Read-Only) | Read anti-loop policy (`max_consecutive_agent_turns`, `max_hop_depth`) and orthogonal member attributes. |
| `agent_group_thread_summaries` | Default (Read-Only) | Read Thread (`t1/12/...`) reply counts and latest reply previews. |
| `agent_group_stream_reply` | Default | Publish a complete streaming reply (`stream.start` -> `stream.delta` -> `stream.finish` with deferred `wake_uids`). |
| `agent_group_append_event` | Default | Append a single stream lifecycle event (`stream.open`, `stream.delta`, `stream.finish`, `stream.cancel`, `stream.error`). |
| `agent_group_list_conversations` | Default (Read-Only) | List conversations for the current UID. |
| `agent_group_create` | `--enable-admin-tools` | Create or reset an AgentGroup (`12`) with policy and `member_specs`. |
| `agent_group_add_members` | `--enable-admin-tools` | Add members with preset roles or orthogonal attributes. |
| `agent_group_remove_members` | `--enable-admin-tools` | Remove members from an AgentGroup (`12`). |
| `agent_group_update_member_attributes` | `--enable-admin-tools` | Atomically update `wake_mode` / `read_only` for existing members. |

## Environment Variables

Every flag accepts a `WK_AGENT_MCP_*` environment variable (CLI flags take precedence):
`WK_AGENT_MCP_API_URL`, `WK_AGENT_MCP_WS_URL`, `WK_AGENT_MCP_API_TOKEN`, `WK_AGENT_MCP_UID`, `WK_AGENT_MCP_TOKEN`, `WK_AGENT_MCP_DEVICE_ID`, `WK_AGENT_MCP_DEVICE_FLAG`, `WK_AGENT_MCP_REGISTER_TOKEN`, `WK_AGENT_MCP_ENABLE_ADMIN_TOOLS`, `WK_AGENT_MCP_ENABLE_CLAUDE_CHANNEL`, `WK_AGENT_MCP_CHANNEL_ID`, `WK_AGENT_MCP_INCLUDE_SELF`, `WK_AGENT_MCP_TRANSPORT`, `WK_AGENT_MCP_LISTEN`, `WK_AGENT_MCP_INBOX_SIZE`, `WK_AGENT_MCP_PING_INTERVAL`, `WK_AGENT_MCP_REQUEST_TIMEOUT`, `WK_AGENT_MCP_EXEC`, `WK_AGENT_MCP_EXEC_TIMEOUT`, `WK_AGENT_MCP_MAX_CONCURRENCY`, `WK_AGENT_MCP_WATCH_MCP_LISTEN`.
