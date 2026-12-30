# AGENTS.md — Python `AgentWorker` Starter

## Architecture & Security Boundaries

- **Standard-library only**: Keep `wukongim_agent_worker/` zero-dependency (Python 3.10+ stdlib `asyncio`, `ssl`, `urllib`, `gzip`, `json`) so it drops cleanly into LangGraph, OpenAI Agents SDK, or FastAPI services without version conflicts.
- **Single-node cluster sandbox**: Local testing targets a 256-hash-slot WuKongIM v3 **single-node cluster** (`WK_NODE_ID=1 WK_NODE_DATA_DIR=/tmp/wk-dev WK_CLUSTER_LISTEN_ADDR=127.0.0.1:7001 WK_API_LISTEN_ADDR=127.0.0.1:5001 wukongim`). Check `GET /readyz` before running live examples.
- **Trusted-backend boundary**: `AgentGroupControlClient` calls the WuKongIM HTTP API (`:5001`) and belongs strictly inside a **trusted backend** or orchestrator service. Untrusted clients must never reach `:5001` directly.

## Multi-Agent & Streaming Invariants

- **Message ID & payload rules**: Prefer `message_idstr` for cross-language JSON safety, and Base64-encode `payload` bytes on HTTP `POST /message/send`.
- **Durable AI streaming (`setting=2` + `POST /message/event`)**: Commit the base stream anchor with `setting=2` (`reason == 1`) before serializing `stream.open` -> `stream.delta` -> `stream.finish` (carrying `payload.snapshot`).
- **`ChannelTypeAgentGroup` (`12`) rules**: Member `actor_kind` (`human` | `agent`) is immutable after creation (`409 actor_kind_immutable`). Route turns selectively with `wake_uids`, use derived `t1/12/...` Threads for focused sub-tasks, and raise `LoopLimitError` on `reason_code = 31` until a human message resets the turn counter.

## Verification & Authoritative Contracts

- Run `python3 -m py_compile wukongim_agent_worker/*.py examples/*.py && python3 -m unittest discover -s tests -p 'test_*.py'` after edits.
- Authoritative machine-readable references:
  - `https://docs.githubim.com/llms.txt`
  - `https://docs.githubim.com/contracts/product-http.openapi.json`
  - `https://docs.githubim.com/contracts/webhooks.openapi.json`
