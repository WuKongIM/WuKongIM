---
scope: package
summary: Adapts versioned node RPC frames to local authority, runtime, and management ports.
---

# internal/access/node Flow

## Responsibility

This package owns node RPC handlers, clients, bounded codecs and stable statuses
for product, management and Operations MCP. Routing, retries and business policy live elsewhere.

## Boundaries

Cluster assigns service IDs. DTOs adapt narrow ports injected by `internal/app`.
Origins select targets; receivers revalidate local authority/fences before calling ports.

## Main Flows

```text
node RPC request
  -> service-specific versioned decoder and bounds
  -> local target/fence validation
  -> authority, runtime, or management port
  -> stable status and versioned response

Channel append forward
  -> exact authority target plus aligned commands
  -> local Channel authority admission only
  -> aligned append results or retryable route status

scheduled backup or restore
  -> fenced control RPC -> node reads/writes shared repository directly
  -> counts and authenticated references only
```

## Invariants and Failure Semantics

- Every wire layout has a fixed magic/version. Encoders emit the latest
  version; decoders accept only explicitly supported older versions and reject
  unknown operations, malformed lengths, oversized collections, truncation,
  and trailing bytes.
- Manager connection RPC version 4 carries the node program version; version 3
  carries the true active total and freshness cursor for bounded remote-node
  pages, and version 2 remains an explicitly decoded compatibility layout
  without that pagination metadata. Connection list/detail reads and mutations
  remain on version 3 for rolling-upgrade compatibility; a version-4
  runtime-summary read from an older peer remains explicitly unavailable until
  that peer is upgraded.
- Manager TOML config reads use independent service 88 with bounded `WKVC`/`WKVc`
  version-2 frames. Service 71 keeps the exact version-1 snapshot layout; missing
  service 88 is explicitly unsupported, while transport failures remain unavailable.
- Channel append RPC never resolves routes, creates proxy Channel state,
  appends outside local authority, or runs post-commit effects elsewhere.
- Enabled SEND diagnostics capture each actual outbound SID21 identity and mark the
  receiver entry explicitly. Each original item keeps its own reference across shared
  work; missing receiver traces stay unknown, and references grant no business proof.
- Channel append request 4 carries the target route generation and immutable person-directory authority proofs; missing/partial proofs never downgrade. Request 3 carries bounded publication metadata. Unfenced native-only
  requests retain version-2 bytes; invalid metadata fails before dispatch.
- Owner-push request 2 preserves publication metadata, original timestamp and
  message settings. Empty extensions keep version-1 bytes; lossy downgrade is forbidden. Optional service 115 (`RPCDeliveryPushBatch`, `WKVB1`/`WKVb1`, <=32 items/1 MiB/4,096 routes) atomically decodes before execution, keeps cold `ChannelID`/route `UID` outside the shared ephemeral arena, isolates per-item rejections, and pairs with `DeliveryPushBatchClient` (0 µs idle fast path, 2 ms adaptive per-peer coalescing, `DoesNotRetainDeliveryPayload`, `ErrServiceNotFound` fallback to service 15).
- MQTT owner RPC 107 uses bounded `WKMQ`/`WKMq` format 1 and echoes the complete
  owner identity. Only a completed local quiescence returns success; unknown
  boots, missing support, malformed replies and transport failure prove nothing.
- Will dispatch RPC 105 uses bounded `WKWF`/`WKwf` format 1 with operation/exact-attempt echo; seal/cleanup mutations run independently.
  Missing support, unknown status, malformed echoes and transport loss grant no proof.
- Transport cancellation and unavailable-target failures map to stable typed
  caller errors without reordering active aligned items.
- Manager latest-message RPC preserves bounded scan saturation as its stable
  backpressure status instead of collapsing it into general unavailability.
- Manager Channel observations reuse the channel-list service with independent
  `WKVA`/`WKVa` version-1 frames, at most 200 targets and 512 KiB. Exact aligned
  evidence and optional tails survive the wire; old peers fail without activating fallback.
- Presence owner reconstruction adds operation 9 with a bounded target/UID page
  and a separate `WKVO` version-1 response carrying owner node, boot, and active
  routes. Operation 10 adds `WKVO` version-2 aligned multi-target snapshots,
  bounded to 256 targets, 512 total UIDs, and 4,096 routes per owner page.
  Existing singleton presence byte layouts remain unchanged.
- Presence owner operation 11 retains original caller boundaries in a `WKVO`
  version-3 page. Requests cap at 16 calls, 256 total target groups and 512 UIDs;
  each reply contains complete calls in the echoed `Start`/`Next` range and at
  most 4,096 routes. Clients read one page without hidden continuation or retry.
  Only the exact typed remote unknown-operation-11 response proves unsupported;
  timeout, busy, malformed replies and local same-text errors never permit replay.
- Bounded owner clients scan all v1/v2/v3 reply fields without allocating, then
  jointly reserve decoded route backing, aligned arrays and copied strings before
  decoding. Each owned page keeps its lease until released; raw wire is excluded.
  Bounded readers reject unknown statuses as malformed; existing codecs and bytes
  remain unchanged. Singleton legacy reads use op9, multi-target reads use op10.
- Presence read-only classifiers verify the `WKVP` version-2 header, selecting
  authority operations 5/8 and owner operations 9/10/11. Full `WKVG` format-1
  Begin/Page/End/ReadUIDs retain the original caller's deadline/cancellation;
  temporary cut work is joined or aborted, never given a fresh service budget.
  Exact Abort cleanup and durable authority mutations remain detached.
  Unknown headers retain non-read policy; handlers still validate complete bodies.
- The owner diagnostic classifier declares only version-2 header operations
  7/9/10/11 for selected server RPC samples. Unknown/truncated headers stay zero;
  the declaration grants neither full-body validation nor cancellation authority.
- Failed legacy and Full presence Register/Commit with route-not-ready or deadline status log a closed source phase,
  numeric target and optional immutable physical-round provider evidence. Known
  masks preserve missing stages; RPC bytes stay unchanged and lookups add no
  event. The shared `internal/observability/presencelog` formatter preserves these
  fields for both node and gateway adapters. Raw causes, UID/session identities
  and tokens remain excluded from the added evidence. Register hashes the decoded
  original Route for gateway correlation; token-only Commit keeps that hash unknown.
  Deadline failures use a distinct fixed event; cancellation and unknown errors add no activation event.
- A rejected Full owner Begin logs one `presence_owner_begin_rejected` event with a
  closed `owner_reject_reason` and numeric claim fields before the status drops the cause.
- Full presence uses independent `WKVG`/`WKVg` format-1 frames over services
  13/14. Register and final conflict Commit carry the actual generation receipt;
  pending candidates retain its claim. Begin/Page/End/Abort and UID rechecks bind
  F/G/M, owner boot and Cut. Touch/close carry the observed committed claim.
  Legacy operation bytes remain unchanged and Full failures never downgrade.
  Pages validate the complete response before prepaying decoded backing/strings;
  server replay and client decoding retain separate nonwaiting ledgers.
- Presence batch lookups preserve input alignment and isolate group-scoped
  stale/rejected results. Compatibility fallback is limited to an explicit
  unsupported-operation response, never arbitrary transport failure.
- Plugin HTTP forwarding calls the node-local route port and must not recurse
  through `HTTPForward`.
- Scheduled backup version-2 requests carry repository references. Targets
  resolve exact revisions from local Controller state before effects; version 1
  and credential fields are rejected. All participants need matching versions.
- Large backup/archive data never crosses node RPC. Secrets, raw provider
  messages, credential ciphertext, and filesystem paths never cross it either.
- Operations MCP forwarding carries credential identity/digest, never the raw
  token. Profile capture requires one-time consumption of an owner-held lease.
- Reserved service IDs and existing byte layouts are compatibility contracts;
  reuse or incompatible edits require an explicit version transition.

- Message-update hint RPC validates its format and bounded route page, then delegates exact owner-local writes. It never routes again or transports message payloads.

Channel append replies have a closed `not_submitted` error code. Decoder rejects it alongside any successful receipt or nonzero message identity; older peers reject the new code. The code is whole-invocation evidence, not a generic backpressure classification.
- Stream EVENT service uses an independent version-1, 256 KiB envelope with at most 512 owner routes. It delegates exact session writes and never reuses the body-free edit notification wire contract.
- Presence owner action op 7 retains exact wire-v2 bytes when `ReasonCode` is zero; explicit non-zero `ReasonCode` uses op 12 without lossy downgrade.

## Read First

- [Presence generations](presence_generation_rpc.go), [Channel append](channel_append_rpc.go), [Backup](scheduled_backup_rpc.go)
- [Manager connections](manager_connection_rpc.go), [Operations MCP](opsmcp_rpc.go)

## Update Triggers

- A service ID, magic version, codec bound, or compatibility fallback changes.
- Local fence revalidation or stable status/error mapping changes.
- A new RPC transports secrets, large payloads, or irreversible authority.
- Target selection, retry, or business policy moves into this adapter.
