# `wkagentmcp` — WuKongIM Multi-Agent MCP Bridge

`wkagentmcp` is a standalone Go Model Context Protocol (MCP) server that connects external AI agents (Claude Code, Codex, Cursor, LangGraph, custom MCP hosts) to WuKongIM `ChannelTypeAgentGroup = 12` channels and derived `t1/12/...` Threads.

It maintains a real authenticated JSON-RPC WebSocket session for live **Selective Wakeup** (`recv` + automatic `recvack` + `stream.finish` events) and calls the WuKongIM Product HTTP API for durable history, member inspection, thread summaries, and streaming handoffs.

## Build

```bash
go build -o ./bin/wkagentmcp ./cmd/wkagentmcp
```

## Run (stdio, default)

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

## Run (Streamable HTTP)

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
`WK_AGENT_MCP_API_URL`, `WK_AGENT_MCP_WS_URL`, `WK_AGENT_MCP_API_TOKEN`, `WK_AGENT_MCP_UID`, `WK_AGENT_MCP_TOKEN`, `WK_AGENT_MCP_DEVICE_ID`, `WK_AGENT_MCP_DEVICE_FLAG`, `WK_AGENT_MCP_REGISTER_TOKEN`, `WK_AGENT_MCP_ENABLE_ADMIN_TOOLS`, `WK_AGENT_MCP_TRANSPORT`, `WK_AGENT_MCP_LISTEN`, `WK_AGENT_MCP_INBOX_SIZE`, `WK_AGENT_MCP_PING_INTERVAL`, `WK_AGENT_MCP_REQUEST_TIMEOUT`.
