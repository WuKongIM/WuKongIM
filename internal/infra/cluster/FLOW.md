---
scope: package
summary: Adapts internal ports to cluster, channel, metadata, node-RPC, and operations runtimes without owning business policy.
---

# Cluster Infrastructure Flow

## Responsibility

`internal/infra/cluster` is the translation boundary between entry-agnostic
internal ports and concrete cluster runtimes. It maps DTOs, clones mutable
payloads, chooses local versus typed node-RPC execution, preserves aligned batch
results, and translates infrastructure failures into the error families owned
by the calling usecase or runtime.

Adapters cover Channel reads/appends, Slot metadata, UID presence/membership,
management, plugins, diagnostics, and bounded operations observations.

## Boundaries

- Business validation, retry policy, pagination semantics, and HTTP response
  shaping remain in `internal/usecase` or `internal/access`.
- Raft, Channel runtime, routing, storage, and control-plane mechanics remain in
  `pkg/cluster`, `pkg/channel`, `pkg/controller`, and `pkg/slot`.
- Local-versus-remote adapters select the owner node and transport typed DTOs;
  they do not reinterpret remote state or bypass its authority.
- Infrastructure adapters must not construct new business workflows or expose
  concrete cluster types through internal ports.

## Main Flows

1. Data-plane adapters map append, metadata, and membership DTOs to their
   resolved Channel or physical-Slot authority, preserve payload ownership and
   aligned results, then translate typed failures back to the calling runtime.
   Committed-message scans preserve the usecase-resolved bounds, raw scan
   order, command flags, and owned payloads; `message.PageReader` selects pages.
   Channel append clones payload bytes once and explicitly transfers that
   immutable ownership to the Channel runtime. Mutable recipient metadata is
   reread from the Slot leader per routed batch unless `ResolveAppendAuthorityWithMetadata`
   consumes a matching request-scoped authoritative permission snapshot on attempt 1. The person recipient cache retains up to 32,768 recent identities and 4 MiB of owned identity bytes; misses read authority and restore fences late fills.
   First ordinary persistent person SENDs coalesce source tasks/runtime metadata and directly dispatch projection to the source leader.
   UID memberships and generation-fenced Ready commit before append; Pending keeps its original captured tail. Ready/epoch/route proof travels to append without renewal; hot permission reads include it in their existing snapshot.
2. Full presence maps rare Controller claims to usecase generations; actual Slot
   checks and locally published serving gates remain cluster responsibilities.
   Owner calls select local versus independent versioned RPC without a legacy
   fallback. The usecase owns all-owner coverage, paging and suspect policy.
   Register/Commit retain their actual authority receipt and pending claim;
   pending client tokens include G so an identical-fence rebuild cannot alias.
   Touch/close use the local applied claim, adding no per-flush Controller RPC.
   `EnqueueUnregister` executes a single zero-sleep in-memory unregister inline when the resolved target leader is local, and hands off remote leaders or retryable handoffs non-blockingly to a bounded 65,536-entry queue drained by up to 32 self-expiring `presence/unregister` workers (3 bounded attempts, 1 s per-item timeout, canceled and joined on `Close`), preventing mass disconnects from stalling gateway actor shards or shutdown.
   Original caller/result credits remain owned through real I/O and publication.
   Legacy UID reconstruction retains its two-second chain/one-second-per-owner,
   exact fences, original-call caps and explicit-unsupported compatibility.
   Decoded/page ownership excludes wire, Directory, allocator overhead and RSS.
3. Presence and recipient adapters resolve exact fenced targets, group work by
   owner, and choose the local authority or typed RPC envelopes per owner. Concurrent remote `EndpointsByTargetsInto` calls to one peer adaptively micro-coalesce across a `4 ms` wave (capped at 128 groups / 256 UIDs / 32 waiters, 64 warm workers, immediate cancel/all-cancel abort, `0 ms` idle/sequential fast path, zero stale caching).
   UID-list endpoint lookup resolves at most 256 inputs per page, groups by the
   full fenced target, and reuses the target-batch path with at most four remote
   leaders in flight. Duplicate UID multiplicity is retained; failed or foreign
   endpoint evidence fails the whole UID-list lookup.
3. Management and operations adapters receive policy-validated requests,
   select node-local or peer execution, and return bounded, redacted read
   models with partial evidence explicit. Channel-scoped Manager message pages
   use routed committed reads from the Channel leader, retaining pagination and
   read errors without falling back to a stale local replica. Revision-fenced management writes may
   read the Controller-visible snapshot separately from the Node-applied read
   model so runtime reconciliation cannot stall their CAS convergence.
   Channel observations group exact leader targets with four-call concurrency
   and five-second budget; retention delegates to cold/hot leader evaluation (rejecting `Deleting`/`Deleted` as `ErrNotFound`, active `WriteFence` non-dry-run as retryable `ErrRouteNotReady`, and pool/backpressure as `ErrMessageRetentionUnavailable`) and triggers follower commit refresh after CAS advance. Local reads never activate runtimes; unavailable
   peers, malformed replies and stale fences remain unknown, preserving alignment.

- Conversation list and legacy-sync previews use explicit persisted-head and
  persisted-message ports. Byte-limited scans preserve continuation; every item
  failure propagates. Sync metadata preparation uses one bounded UID membership
  batch and existing Slot-grouped channel metadata reads, without the SEND cache.
  Sparse found memberships are identity-validated and expanded to aligned results.
  Personal mutations and history retain committed reads.

## Invariants and Failure Semantics

- Presence recovery failures freeze physical-round reason, executed stages, owner/page progress and policy/port-entry/elapsed budgets; no caller trace is invented. Original error families, proofs, fences and retry decisions stay unchanged.
  Terminal RPC correlation is bounded and diagnostic-only; every owner page resets
  capture, with disabled, exhausted and unbound observation explicit.
- Route, leader, term, epoch, revision, lease and optional prepared-append route fences must be forwarded
  exactly; preferred or cached ownership must never replace observed authority.
- Missing leaders, stale routes, unavailable placement, and write fences fail
  closed as typed retryable errors, including a stopped or unreachable append
  authority transport. Caller cancellation and deadlines remain authoritative.
- CMD discovery may precede the first command log. Its reader treats only the
  routed typed Channel-not-found result as empty, matching the bind tail read.
  CMD reads batch up to 32 directory channels through authoritative source
  metadata and committed Channel reads, preserving alignment and per-channel
  pagination. An ambiguous batch-level absence cannot clear other logs.
  A confirmed terminal source produces an aligned `ErrChannelDisbanded` item
  without reading its command log. The CMD usecase decides to skip that item
  during global sync; direct source reads retain the error.
- Batch adapters preserve cardinality and order. Missing, duplicate,
  contradictory, or unrepresentable evidence is an error, not fabricated
  success.
- A generic append failure may still resolve through durable idempotency lookup
  and therefore emits no premature adapter terminal error; final item logging
  and recovered/unresolved accounting belong to channelappend.
- Retry proof uses routed original committed content, retaining HW/retention
  fences while avoiding history-edit overlays. MQTT compares exact body and
  semantic metadata; only its ingress clock may differ. Proof bytes and read
  budgets include metadata; append mappings preserve independent ownership.
- Keyed Wills select a required server-domain lookup capability; absence cannot
  fall back to client numbers. Original committed proof remains mandatory.
- MQTTWillReceipts separately reads retained proof through fresh Slot metadata and the routed recovered Channel port. It uses SEND person normalization and verifies the complete content hash/HW; unavailable authority stays an error and absence grants no redispatch. Fresh Slot target absence has a distinct usecase error, permitting a separate exact sealed non-dispatch query before first SEND, never retry by itself.
- MQTT source protection maps exact source identity through fresh Slot runtime
  metadata to routed Channel admission, using the app's message-ID allocator.
  Confirmed runtime absence uses the existing bounded Channel initializer, then
  rereads fresh Slot fences. No business metadata creation, policy retry or authority fallback is allowed.
- Person-directory preparation shares Channel/generation results and detaches canceled waiters without canceling accepted work. The writer forwards aligned membership results as physical Slot groups complete.
  Eight active batches and 4096 mutations/waiters bound cold preparation. A 1 ms timer ends initial idle collection unless the 32-item target seals the batch first; while another batch is already active (`len(active) > 0`), subsequent waves use a bounded 5 ms adaptive burst collection window (still sealing immediately at 32 items) to coalesce tight arrivals while per-Slot in-flight proposal coalescing merges concurrent Slot writes. Partial batches keep collecting while execution is busy, avoiding a backlog of sealed tiny batches. An owner that waited for an execution credit takes an already-ready admission-order prefix within the existing 128-item physical call bound; an unfitting ready head is not bypassed. Collection adds no new timer, and the executing owner retains every transferred mutation and physical call through Stop. Retryable failures precede append.
  MQTT future-source protection/registration retains its additional barrier; ordinary Ready does not replace it.
- Mutable request and response payloads crossing runtime ownership boundaries
  are cloned unless the contract explicitly transfers ownership. Concrete
  `*pkg/cluster.Node` read adapters transfer freshly decoded storage/RPC payloads
  without redundant copies and expose `OwnedHeadHydrator` with contiguous head
  storage, while injected test fakes retain defensive cloning.
- Node lifecycle, Slot movement, retention, and Controller changes are executed
  only after the usecase's safety gates; this package never mutates assignments
  or durable state as a shortcut.
- Fanout and diagnostic work must remain concurrency-, deadline-, and result-
  bounded and must not place user, Channel, Slot, or node identities in metric
  labels.
- Optional RPC phases distinguish admission from each owner read and retain context
  metadata under the owner/read-chain deadlines, without changing membership or authority proofs.

- Message-update storage maps a narrow usecase port to authoritative Slot operations. Read adapters preserve edit version/time and byte-limited continuation after content growth; committed history and persisted previews retain separate base-read semantics.

The append adapter promotes storage non-submission evidence only with `errors.Is`, never string matching. The closed result remains distinct from a durability receipt and can enter ordinary positive idempotency recovery.
- Send-policy adapters map narrow user/channel mutations and mixed permission facts (including authoritative `AgentGroup` member facts) to Slot-owned commands and fresh node-batched reads. `UserMetadataStore.EnsureUsersAndUpsertDevices` delegates legacy token batches to optional `UserMetadataBatchNode` with per-item fallback. User policy results omit credentials; message policy stays in the usecase. Scalar/batch reads map stale authority and saturated admission to typed retryables; ingress admission snapshots copy Slot occupancy without altering error text or implying busy occupancy on receiver errors.
- Non-activating thread summary reads (`ThreadSummaryReader`) adapt persisted cluster summary queries and map transient routing failures to retryable usecase errors. `ChannelMetadataStore` (`agent_group.go`) and `AgentGroupTailReader` (`agent_group_tail_reader.go`) adapt atomic AgentGroup (12) Slot mutations/reads (invalidating local append metadata cache on committed mutation) and bounded reverse original-committed tail scans (`<= 64` per page) for anti-loop guard rebuilds.

## Read First
- [Append adapter](channel_append.go)
- [Metadata adapter](channel_metadata.go)
- [Presence generation adapter](presence_generation.go)
- [Management adapters](management.go)
- [Operations projection](opsobserve.go)

## Update Triggers

Update this file when the package gains or removes an adapter family, changes
authority or error mapping, changes local/remote routing ownership, alters
batch alignment or payload ownership, or changes a safety boundary for a
durable management operation.
