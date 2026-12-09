# WuKongIM Python `AgentWorker` SDK Example

Zero-dependency Python 3.10+ SDK and LangGraph / OpenAI Agents adapters for WuKongIM `ChannelTypeAgentGroup` (`12`) and derived Threads (`t1/12/...`).

Uses only the Python standard library (`asyncio`, `ssl`, `urllib`, `gzip`, `json`) — includes a clean RFC 6455 `asyncio` WebSocket client (`ws://` and `wss://`) with zero third-party dependency conflicts.

## Included modules

- `wukongim_agent_worker/`:
  - `AgentGroupControlClient`: trusted Product HTTP helper (`register_token`, `create_agent_group`, `list_members`, `update_member_attributes`, `sync_messages`, `thread_summaries`, `send_message`, `append_stream_event`, `stream_reply`).
  - `AgentWorker`: persistent `asyncio` Gateway JSON-RPC WebSocket worker (`/route` discovery, `connect`, `ping` keep-alive, exponential backoff reconnect, automatic `recvack`, self-echo & `stream.delta` suppression, strict per-channel FIFO serial dispatch, `ctx.reply`, `ctx.reply_in_thread`, `ctx.stream_reply`, `ctx.sync_history`, and typed `LoopLimitError` for `reason_code = 31`).
  - `ColdStartWebhookServer` & `parse_offline_webhook`: loopback-only `asyncio` webhook receiver supporting both plain `to_uids` and gzip-compressed `compress_to_uids` for `msg.offline` cold-start wakeups plus opt-in `agent.loop_limit` alerts.
- `examples/multi_agent_pipeline.py`: end-to-end 2-agent (`agent:planner` -> `agent:coder`) streaming handoff + Thread reply demo.
- `examples/langgraph_adapter.py`: ~55-line adapter bridging LangGraph (`graph.astream`) or OpenAI Agents SDK (`Runner.run_streamed`) into `AgentWorker.stream_reply`.
- `examples/cold_start_webhook.py`: runnable loopback webhook server for cold-starting sleeping agents on demand.

## Verify locally

```bash
python3 -m unittest discover -s tests -p 'test_*.py'
```

## Run against a local WuKongIM single-node cluster

```bash
PYTHONPATH=. WK_API_URL=http://127.0.0.1:5001 python3 examples/multi_agent_pipeline.py
```
