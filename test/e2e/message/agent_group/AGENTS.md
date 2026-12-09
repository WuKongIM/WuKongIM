# agent_group AGENTS

This scenario owns process-level black-box end-to-end verification for Phase 1
Multi-Agent Communication Infrastructure (`ChannelTypeAgentGroup = 12`) in
`cmd/wukongim`.

## Scope

Verifies E1–E12 across both 256-Hash-Slot single-node clusters and 256-Hash-Slot
three-node clusters using only public HTTP APIs, JSON-RPC WebSocket gateways,
Manager HTTP, Webhook HTTP receivers, and Prometheus `/metrics`:

- **E1**: Channel creation (`channel_type=12`), rejection of `large=1`, 1,024-member ceiling, and atomic rollback on `422 member_limit_exceeded`.
- **E2**: Orthogonal member attributes (`actor_kind`, `wake_mode`, `read_only`), preset roles (`human`, `coordinator`, `agent`, `observer`), `read_only` send rejection, immediate in-place `POST /channel/member_attributes`, `409 actor_kind_immutable`, remove + re-add `actor_kind` replacement, and paginated `GET /channel/members`.
- **E3**: Differential `/conversation/list` projection (humans included, agents excluded), authoritative read fallback (`/channel/messagesync`, `/channel/messagesyncbatch`, `/messages`, `/channel/messageupdates`), and former-human tombstoned then re-added as agent reading history and sending in threads.
- **E4**: Selective Wakeup over JSON-RPC WebSocket and HTTP (`always` vs `targeted`, non-member silent filtering, self-agent exclusion, client-gateway agent `wake_all` rejection vs human/trusted-HTTP `wake_all`, `agentRouting` on `RECV` and `agent_routing` on sync).
- **E5**: Targeted offline `msg.offline` webhooks (no untargeted offline agent spam, no human self-send offline webhook) and nil-routing idempotent retries.
- **E6**: Stream base (`setting=2`) + 20 `stream.delta` events delivered only to `always` members, snapshotless `stream.finish` dynamic handoff (`wake_uids`), concurrent duplicate `event_id` strict single-wakeup, merged snapshot payload on online/offline delivery, and `event_summary_mode=full` `finish_wake_uids`.
- **E7**: `stream.error` / `stream.cancel` + snapshotless `stream.finish` ignoring base `wake_uids` while honoring explicit finish recovery `wake_uids`.
- **E8**: Derived `t1/12/...` Threads via `thread_root_message_id` sugar, writable `coordinator` non-auto-wakeup in threads vs human/read-only `always` auto-delivery, and `POST /channel/thread/summaries`.
- **E9**: Anti-loop Chain Guard soft freeze (`ReasonAgentLoopLimitExceeded = 31`), 10-second rate-limited opt-in `agent.loop_limit` webhook, human durable message auto-reset, cross-node enforcement, and dynamic policy tightening via `POST /channel/info`.
- **E10**: Per-thread Chain Guard isolation, parent `Channel SendBan` enforcement (`ReasonSendBan = 26`) across parent and threads, and `subscriber_remove_all` leaving zero zombie members.
- **E11**: Three-node 256-Hash-Slot Channel Leader transfer and bounce-back rebuilding the Chain Guard from committed tail history with zero drift.
- **E12**: Three-node online backup and full restore preserving AgentGroup policies, orthogonal member attributes, persisted `agent_routing`, threads, and Chain Guard enforcement.
- **Metrics**: Verifies low-cardinality `wukongim_agent_group_*` Prometheus counters on `/metrics` with no `channel_id`, `uid`, or `trace_id` labels.
- **MCP Bridge (`agent_mcp_test.go`)**: Launches real `cmd/wkagentmcp` child processes over both stdio (`mcp.CommandTransport`) and Streamable HTTP (`mcp.StreamableClientTransport`) against a 256-Hash-Slot single-node cluster, verifying admin-tool gating, Selective Wakeup delivery and untargeted online-agent silence, `stream.finish` deferred handoff to a `targeted` agent, derived `t1/12/...` Thread replies/summaries/sync, `ReasonAgentLoopLimitExceeded = 31`, `/healthz` WS connectivity reporting, and cross-origin HTTP `/mcp` rejection.

## Running

```bash
WK_E2E_AGENT_GROUP_REPORT=/tmp/wk-agent-group-e2e-report.json \
  GOWORK=off go test -tags=e2e ./test/e2e/message/agent_group -count=1 -timeout=12m -p=1 -v
```

When `WK_E2E_AGENT_GROUP_REPORT` is set, the test writes a structured JSON
verification report after completing.
