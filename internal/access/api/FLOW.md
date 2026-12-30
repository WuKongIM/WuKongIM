---
scope: package
summary: Adapts product, benchmark, debug, and compatibility HTTP requests to internal use cases.
---

# internal/access/api Flow

## Responsibility

This package owns the product HTTP listener, route registration, request and
response DTOs, CORS, entry validation, legacy-compatible envelopes, and the
embedded Demo interfaces. It adapts HTTP requests to entry-independent use cases and
runtime ports; it does not own message, membership, conversation, channel, or
user business state. Legacy plugin HTTP routes invoke the existing plugin usecase.

## Boundaries

The composition root supplies message, CMD sync, conversation, channel, user,
benchmark, terminal-fence, top, diagnostics, metrics, and debug ports. Optional capabilities
remain explicit: their routes are absent or fail closed when the matching port
is not wired. Business ordering, cursor semantics, durable writes, Channel
authority, and compatibility decisions below the HTTP envelope stay in the
corresponding use case or runtime.

## Main Flows

```text
product HTTP request
  -> maintenance and request-shape gates
  -> legacy/canonical DTO mapping
  -> message, CMD, conversation, channel, or user use case
  -> stable HTTP envelope

legacy /conversation/sync
  -> decode v2.2 pagination, per-Channel cursors, unread, and exclusion fields
  -> conversation legacy-sync use case
  -> raw legacy conversation array with embedded recent messages

bench or debug request
  -> feature-enabled and bearer-capability gates
  -> bounded runtime/read-model port or strict terminal-fence prepare
  -> low-cardinality response, opaque grant, or stable failure

/demos/* and the fifteen Demo bundles
  -> embedded immutable asset or revalidated index
  -> same-origin product APIs and /route discovery
```

## Invariants and Failure Semantics

- Controller restore maintenance rejects product, route-discovery, and bench
  handlers with stable `503 maintenance` before business work. Health,
  readiness, metrics, debug, top, and Demo assets remain available.
- A configured `bench.api_token` protects every `/bench/v1/*` and enabled
  `/debug/*` route. An empty token is controlled-environment compatibility, not
  a production authentication claim.
- `POST /messages` maps bounded exact ID, sequence and client-number selectors
  to the message use case; its legacy envelope preserves integer identity.
- CMD bind/unbind accept bounded single, source-recipient batch, or exact
  request-subscriber forms; the use case resolves the scope and shared tail.
- `/message/eventsync` maps the original projected-event envelope to the narrow
  event-sync use case; sequence selection and visibility policy stay below HTTP.
- `/plugins/:plugin_no/*path` preserves the business-backend plugin route with a
  bounded body and timeout, safe response framing, and the same maintenance gate.
  Plugin execution and eligibility remain below the HTTP adapter.
- `/route`, legacy channel/user/message/CMD/conversation routes, and their
  response envelopes remain compatibility surfaces independent of bench mode.
- Default external `/route` and `/route/batch` complete listener-derived wildcard
  hosts from the request Host and disable caching for the completed response.
  Explicit published addresses, concrete listener hosts, intranet requests and
  node selectors stay unchanged; proxy headers never infer hosts, ports or TLS.
- `/message/send` resolves its sender as `from_uid`, then the legacy
  `sender_uid` alias, then the configured system UID when both are empty.
  Omitted or blank client numbers receive one generated legacy-compatible key
  before submission; the send result returns that same key for later retries.
- Business rejection codes 128–255 pass through /message/send reason unchanged.
- Person-channel IDs are normalized only at the entry boundary; durable
  membership, opaque cursors, badge floors, and Channel reads stay below it.
- Benchmark channel mutations use the supplied benchmark data port. Token
  batches use the user use case (`UpdateTokensBatch` when supported) and
  acknowledge only persisted device updates; a failed batch can leave a durable
  prefix and must be retried as an upsert. Missing mutation capability returns
  an explicit unsupported result.
- `/bench/v1/terminal-fence/prepare` exists only with the complete controller
  and a non-empty bearer token; it has no unauthenticated compatibility mode.
  Capability and benchmark identities never enter logs or error responses.
- Debug failures and observations never expose raw requested identities or
  unbounded internal errors. Cluster-snapshot failures retain only the fixed
  diagnostic event plus the private source cause. Metrics must not add UID or
  Channel labels.
- The adapter never writes storage, resolves distributed authority, or performs
  post-commit effects directly.
- `/conversation/list` exposes persisted previews with whole-page errors and
  no unresolved array. The former `/conversation/retry` route is removed.
- Conversation-list and legacy `/conversation/sync` requests decode small
  ASCII JSON bodies via a bounded pooled parser with strict `encoding/json`
  fallback, attach a request-scoped `readpool.Lease` (released only after
  synchronous write), and serialize conversation and `/channel/messagesync`
  results directly into exact power-of-two pooled JSON buffers (`32 KiB`–`2 MiB`
  retained) synchronously through the existing response writer/restore fence,
  borrowing usecase-owned immutable payloads without intermediate DTO/payload
  copies or retaining buffers after `Write`.
- `/conversation/sync` preserves the old raw-array envelope and person-channel
  projection, including system-UID hiding and full stream-event fields. Its
  business pagination, filters, cursor floors, and whole-request failure policy
  remain owned by the conversation use case. Heads and recents read persisted
  messages without loading Channel runtimes.

- Legacy history, CMD, exact lookup and conversation previews share stable read-only aliases for old empty client numbers; serialization never rewrites committed records.

- Message editing uses separate `/message/update` and single-channel `/channel/messageupdates` routes with bounded bodies and decimal-string edit identities/versions. Existing message and both conversation responses expose edited versions without changing their envelopes. Selected read responses include `X-WK-Content-Epoch` for SDK cache invalidation after restore. A supplied local transition fence rejects overlapping restore cycles before committing successful JSON, without a second Controller read; restore-capable embeddings must supply this port.

- `/messages`, single-channel `/channel/messagesync`, `/conversation/list` and
  `/conversation/sync` return `503` with `code: unavailable` and legacy `msg`/`status`
  fields for known temporary read failures. Runtime classification preserves typed
  local causes and exact RPC cause identities; unknown errors retain the prior
  envelope/status. Errors publish no partial rows or next cursor. CMD and batch
  responses are unchanged.

- `/streamdemo/*`, `/agentdemo/*`, `/supportdemo/*`, `/mqttdemo/*`, `/livedemo/*`, `/swarmdemo/*`, `/multidevicedemo/*`, `/webhookdemo/*`, `/collabdemo/*`, `/groupguarddemo/*`, `/cmddemo/*`, `/whiteboarddemo/*`, `/calldemo/*`, `/tracedemo/*` and `/` -> `/demos/` serve embedded Demo static assets (available during maintenance) while tool/business control, webhook receivers, loopback diagnostics queries and provisioning remain in separate Demo processes or MQTT WebSocket listeners, not Product HTTP endpoints.
- `POST /message/send` accepts `thread_root_message_id` sugar for `1`/`2`/`12` parents returning `thread_channel_id`/`thread_channel_type` and optional `agent_routing` (`SourceAgentGroup = 3`); `POST /channel/thread/summaries` exposes persisted counts, optional `last_reply` and `X-WK-Content-Epoch` with DM peer projection.
- AgentGroup (`12`) management adds `POST /channel/member_attributes` and paginated `GET /channel/members`, accepts `member_specs`/`agent_group_policy` on channel routes (`409 actor_kind_immutable`, `422 member_limit_exceeded`), and accepts `wake_uids`/`wake_all` on `/message/event` `stream.finish`; `400` responses on `/message/send`, `/message/event`, and `/user/token` attach `X-WK-Error-Hint` remediation headers while keeping legacy JSON envelopes intact.

- User/channel send-ban POST and GET routes expose policy values and decimal
  CAS versions through the existing management boundary. Strict bounded bodies
  reject missing/invalid flags; legacy channel-info DTOs distinguish an omitted
  send_ban from an explicit zero. Audit attribution labels backend writes with
  an unknown operator and the actual socket peer, without trusting headers.

- `POST /user/token` accepts optional `device_id` (bounded to 128 bytes) for per-device credentials. `POST /user/device_quit` accepts optional `device_id` (128 bytes), `session_id` (uint64/decimal string, mutually exclusive with `device_id`; omitted `device_flag` matches across flags), `reason` (512 bytes), and `reason_code` (`0..255`, defaulting to `ReasonConnectKick`), rejecting invalid combinations with `400`.
- The private read-only `POST /debug/diagnostics/send-attempts/query` requires debug enabled and a configured bearer. Versioned anonymous attempt keys and typed exact RPC selectors share a hard16-selector/8KiB request bound; summary replies stay within64KiB and RPC replies within256KiB. RPC reads use only this node’s existing exact TraceID/stage store query and strictly validate typed side/service identity. Unsupported, ambiguous, expired, inconsistent and over-cap evidence stay explicit; there is no remote call or latest fallback.

## Read First

- [server.go](server.go)
- [conversation_list.go](conversation_list.go)
- [conversation_sync_legacy.go](conversation_sync_legacy.go)
- [bench_runtime.go](bench_runtime.go)
- [debug.go](debug.go)

## Update Triggers

- Route registration, compatibility envelopes, or entry validation change.
- Maintenance, bench/debug authentication, or optional-capability gates change.
- Person-channel conversion, cursor projection, or error mapping moves layers.
- The adapter gains a new state mutation or distributed-authority dependency.
