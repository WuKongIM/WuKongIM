---
scope: package
summary: Owns routed local Channel append admission, ordered durable writes, item futures, and bounded post-commit delivery handoff.
---

# Channel Append Runtime Flow

## Responsibility

This package routes SEND batches to Channel authority, validates and prepares
local items, allocates IDs, serializes durable append, completes aligned futures,
and hands committed messages to bounded best-effort delivery and side effects.

`NoPersist` sends use the same authority and recipient machinery but create no
Channel log or membership state. Ordinary sends retain the source Channel;
command-style sends retain the command Channel. Both allocate a transient
message ID and enter online delivery with sequence zero, preserving the sender's
complete setting bitset, topic, and expiration just as durable envelopes do.

## Boundaries

- `Router` owns authority resolution, bounded local/remote grouping, and stale-
  route retry; only a resolved local target may call `SubmitLocal`. Remote
  forwarding attempts have an independent deadline. Ambiguous timeouts refresh
  the exact failed route and retry only persistent sends with an unchanged
  idempotency key; caller cancellation remains terminal.
  A shared canonical-Channel resolve lives until every participating caller ends;
  each result still obeys its own cancellation/deadline and submission proof.
- Product permission and Channel business policy remain in usecases. Concrete
  routing, durable storage, presence, and owner push are injected ports.
- The runtime owns scheduling and handoff state, not subscriber metadata or
  session mutation.
- [`OrderedSubmitter`](ordered_submitter.go) provides an optional admission/completion split over the
  routed batch sender. It owns bounded records/payloads and FIFO dependencies
  for overlapping canonical Channels; the caller still owns preparation order
  and any results waiting for session publication. Synchronous Router calls
  retain their existing joined behavior.
- Post-commit delivery, plugins, webhooks, and offline observation are best-
  effort and cannot change an already durable SENDACK result.

## Main Flows

1. The router performs side-effect-safe checks, derives canonical Channels,
   resolves authority (optionally reusing fresh origin-only permission
   `ChannelMetadata` on attempt 1 when every grouped item agrees on the canonical
   target; retries always reread full authority), groups by target, and submits
   locally or forwards once per bounded lane. Trusted origin-only guards run
   immediately before local or remote submission and are stripped from accepted
   work; failures stay aligned.
2. The local shard creates one writer per Channel key; that writer prepares and
   orders items, performs fenced append, applies completions in sequence, and
   recovers only content-proven committed retries. MQTT content comparison
   includes publication metadata and exact body; clock-only retries retain the
   first committed record and never duplicate post-commit effects.
3. Fresh commits retain bounded delivery-handoff ownership until a terminal
   enqueue result. Subscriber pages reuse only page-local authority-planning
   scratch; each enqueued delivery plan owns its grouped recipient storage.
   Non-large snapshots load in 1,024-row pages and retain only actual recipients.
   Stop closes admission and drains all futures, append, realtime, reservation,
   handoff, and retry ownership before pool release.

## Invariants and Failure Semantics

- One writer state machine advances a Channel key at a time; same-Channel
  durable ordering must hold even when configured append concurrency exceeds
  one.
- Expected Channel and leader epochs fence every durable write. A canonical
  target mismatch is stale routing and creates no state. Person-directory commands retain an immutable Ready authority proof; older cached routes may refresh toward that proof, newer routes terminate mismatched invocations, and append-time filtering prevents mixed generations sharing a newer item's fence.
- Invalid metadata and unkeyed Will templates fail before routing or IDs, including
  transient sends. Valid MQTT metadata permits empty bodies; native sends still require a body. Owned envelopes preserve original metadata.
- Temporary gofail builds can delay accepted Will appends before the native budget; ordinary controls are inert.
- An append already dispatched survives caller cancellation; a timed-out Stop
  bounds its wait and never discards admitted work.
- Sampled RPC Futures retain fixed preparation and first-append phases without caller cancellation ownership. Pending ends when runAppend claims the first effect immediately before pool submission. First-effect timing is partial shared work with per-Future outcomes; the after-first interval also includes ordered completion and any remaining original Future work. Rejected/realtime-only paths never invent append phases. Fixed child phases retain first-selected active owners through coalescing and retry-index projection; shared phases fan out once per Trace with only its aligned item outcomes. Independently owned quorum work may carry the observer without inheriting caller cancellation. Lower local-queue, local-Sync, peer, quorum-decision and reactor-completion intervals overlap; Sync includes its storage adapter and coordinator. Initial installation and peer wire identity remain unavailable. A typed local commit handle keeps these same first-effect owners through storage projection, exact request preparation and physical-build cohort identity; it never selects one caller as a shared parent. Fixed cohort sidecars separate actual physical/Submit windows, callback sums, native facts, terminal wait and Finalize. Early Finish stays immutable with unknown terminal facts. Two whole links per Trace and 64 owners per handle bound retention/fanout; owner-admission drops stay distinct from attempt-link drops and recorder active credit. Samples use the existing trace/drain without new queues or history.
- Diagnostic durable events retain their original Future's fixed RPC reference, never
  the first owner of a shared append. Explicit local routing is local_untraced; a nil
  trace alone proves nothing. No local trace ledger or cross-node SID86 cohort link is added; a SID86 receiver can retain only its own node-local storage cohort.
- Per-item result order and cardinality are preserved across routing, append,
  retry, and remote forwarding.
  The append-time eligibility check forms an exact disjoint partition of the
  original items, preserving each partition's relative order and one completion
  per original Future/index. Items rejected by their context or deadline check
  never re-enter the Appender, including an entirely inactive batch or consecutive
  inactive leading items.
- Backlog, worker pools, router concurrency, recipient pages, owner fanout, and
  post-commit handoff are all bounded. Saturation fails before append with a
  typed busy/backpressure result; acknowledged commits are never dropped.
- A post-commit completion must match both sequence and attempt. Stale
  completions cannot release another item's reservation or advance state.
  Every admitted effect publishes exactly one closed terminal result only after
  that match; panics, mixed batches, and stale completions cannot double-count
  or first publish a false success.
- Ordered submission retains capacity through callback return, and a timed-out
  Close fences new work while preserving the same accepted drain. Maintenance
  Pause fences admission and joins the same callbacks without terminating workers;
  Resume requires idle ownership and cannot reopen a closed owner. Dependency
  links occupy at most one entry per distinct admitted Channel key; completed
  keys leave no historical cache. Bounded on-demand workers may merge an already-ready prefix
  within record/payload targets, without splitting original jobs or waiting to
  fill a batch. An optional same-Channel mode seals an already-admitted durable
  FIFO prefix into one routing call, bounded by separate record/payload targets.
  Multi-key jobs, trusted append-admission callbacks and transient sends fence
  that prefix. Selected successors never re-enter the ready queue; their original
  callbacks release ownership in order before outside successors may run.
  Each callback retains its own aligned results and reservation;
  completed payload references are cleared before returning that budget.
  Its bounded on-demand workers use the existing Channel
  append pool identity with distinct busy-batch and queued-record observations.
  Timeout errors carry immutable per-original-job queue, joined sender and
  pre-callback timings. Queue is split at the final canonical-Channel predecessor
  release or sealed-cohort takeover into dependency and ready-worker waits.
  A sealed successor has no independent ready-worker wait. Single-item Router timeout
  snapshots accumulate authority resolution, admission, local submission/future,
  forwarding and retry waits across actual attempts; multi-item paths remain
  absent. Forwarding and future waits include downstream work, not pure network
  or storage time. Admission/copy work, selected-to-sender assembly and
  attaching diagnostics after the snapshot are outside these intervals;
  they are not a complete division of caller elapsed time.
  Timestamp capture is bounded per job/batch; only timeout results allocate wrappers.
- Idempotency recovery observes only batch counts for recovered, unresolved,
  and lookup-error items. Recovered items are not errors; every fresh item that
  fails its bounded retry remains unresolved with its original aligned result.
  A live retryable committed-proof lookup failure fences replay of later misses
  in the same Channel batch. Positive committed proofs remain recoverable, and
  earlier misses may replay as a prefix; no unknown prior submission gains a
  non-submission capability.
- Command IDs use the configured per-instance suffix. Person validation and recipient derivation strip it before parsing UIDs; event and authority IDs retain it. Router and local preparation produce the same canonical ID. Group commands page current subscribers from their source Channel while retaining command metadata/persistence boundaries. Persistent commands use their command Channel; transient sends write neither logs nor membership.
- Message threads (`ChannelTypeThread = 13`) route persistent appends to thread Slots while planning fanout and routing `NoPersist` signals via parent channel authority without creating thread runtime meta.
- `ChannelTypeAgentGroup = 12` and `t1/12/...` serialize appends (`inflight=1`), run the Leader-local O(1) anti-loop Chain Guard (`ReasonAgentLoopLimitExceeded = 31`, <=64-record tail rebuild on cold/failover, 10s rate-limited alert callback, human durable auto-reset), and apply Selective Wakeup recipient filtering before delivery planning.
- Observability is aggregate and low-cardinality: never label Channel, UID,
  Slot, route, or authority identities.
  Pool pressure republishes after the final running count decrement so a
  terminal zero is observable without later traffic.
The router retains submission uncertainty monotonically across route retries and removes a later non-submission capability after an ambiguous earlier call. Private uncertainty wrappers do not change terminal error identity. Both batch error recovery paths still check positive committed idempotency for a funding refusal; a miss retains the exact refusal. Sibling retries cannot erase earlier unknown submission.

## Read First

- [Runtime contracts](contracts.go)
- [Authority router](router.go)
- [Group lifecycle](group.go)
- [Writer state machine](writer.go)
- [Append state](state.go)

## Update Triggers

Update this file when authority routing, admission bounds, writer ordering,
idempotency recovery, append fencing, `NoPersist` behavior, post-commit
ownership, recipient planning, or graceful shutdown semantics change.
