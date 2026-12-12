---
scope: package
summary: Owns Channel-keyed reactor state, event scheduling, replication progress, lifecycle transitions, and fenced worker completion.
---

# Channel Reactor Flow

## Responsibility

`pkg/channel/reactor` hashes each loaded Channel key to one node-local reactor.
Its goroutine exclusively owns machine, append, replication, retention and lifecycle state.

Blocking store, transport, metadata-resolution, and close work leaves through
typed bounded workers and returns as `EventWorkerResult`.

## Boundaries

- Reactor partitioning is node-local execution ownership, not a cluster hash
  Slot or persisted routing decision.
- Pure Channel invariants live in `pkg/channel/machine`; public blocking calls
  are assembled by `pkg/channel/service`.
- The reactor decides when work is valid and required. Workers perform I/O but
  never mutate runtime state directly.
- Observers and benchmark events read bounded state through the mailbox and do
  not bypass the single-writer rule. Local probes expose installed native route generation without activating or refreshing a runtime.

## Main Flows

1. Priority mailboxes admit control, append, replication, worker-completion,
   and maintenance events under fairness and due-work budgets; appends then
   validate metadata/capacity, recheck optional exact quorum authority at flush, and apply fenced completions.
   Exact durable-quorum proposals flush immediately from the reactor; the
   MessageDB coordinator below this seam remains the physical group-commit
   batching owner.
2. Leaders apply `AckOffset`, serve cached or stored pulls, and advance quorum;
   followers run one continuous pull/apply chain, return progress, checkpoint
   idle HW, and activate from hints only after authoritative bounded loading.
   Repeated caught-up anti-entropy probes widen deterministically to one minute;
   only discovered missed progress resets the initial short cadence.
3. The lifecycle controller checkpoints and stops caught-up replicas, performs
   a final mailbox-ordered recheck, and evicts or shuts down runtime/store
   ownership only after every fence and pending-work guard passes.

## Invariants and Failure Semantics

- Each asynchronous completion must match Channel key, generation, epoch,
  leader epoch, and operation ID. Stale results cannot advance or evict a newer
  incarnation.
- Quorum install remains pending work and keeps append admission closed until
  recovery plus the current-authority barrier (or activated promise quorum) succeeds. Runtime probes mark
  pending or failed installation as requiring recovery, so reads cannot mistake
  metadata loading for a recovered HW. A write fence still permits recovered
  reads. Each accepted append
  completes directly from its exact quorum-commit receipt, without hot-path
  PullHint or AckOffset signals. When an exact quorum commit fails with an
  ambiguous outcome, the channel marks `quorumPendingDirty` and converges any
  retained pending proposal through bounded `TaskQuorumResolvePending` retries
  (guarded against lifecycle eviction while inflight, with exponential backoff
  on transient errors and metadata fencing on `ErrStaleMeta`/`ErrNotReady`)
  before popping newer queued appends. Metadata projects ISR voters separately from
  non-voting replica learners into the native replication owner.
  Retention ISR safety uses the installed authority's quorum durable proofs; unproven voters fail closed (`0`).
  Multi-replica durable-quorum leader physical trim additionally requires all ISR voters' checkpointed `Committed >= throughSeq` (`minISRCommittedOffset`), preventing tail proposal deletion before followers persist commit checkpoints.
  Loaded durable-quorum followers whose store state lags in memory recheck durable `LEO` and `CheckpointHW` inside `TaskStoreRetention` (`VerifyStoreCheckpoint`) before blocking physical trim, keeping `ApplyRetentionBoundary` non-blocking while reflecting `ExchangeServer` progress.
  Quorum completions do not populate the legacy recent-record cache; any
  compatibility pull falls back to the durable store on a cache miss.
- One loaded runtime has one lifecycle controller. Hot follower replication
  remains separate but exposes pending-work evidence to lifecycle guards.
- Cold activation is not loaded state and does not consume `MaxChannels` until
  metadata and store loading both succeed.
- A hint is never authority proof. Newer hints coalesce behind one fixed lease;
  only authoritative, active, structurally valid local-replica metadata applies.
- Mailbox turns, append batches, caches, pending work, workers, checkpoints,
  retries, activation, and observer payloads remain bounded.
- Shutdown closes admission, fences late delivery, detaches every published
  store once, drains worker-owned closes, and never closes the shared store
  factory or database.
- Committed lookup is read-only and returns a row only when its positive
  sequence is covered by current HW.
- Source confirmation captures HW under recovered leader/epoch/route/write
  admission, then checkpoints and reads protection in a bounded worker. Lookup
  waiters also guard its cancellation and lifecycle; completion rechecks every
  fence and context. First source controls share the ordered quorum append queue.
- Replay preparation shares recovered leader admission, cancellation and lifecycle
  ownership. Captured HW bounds its checkpoint worker; typed completion rechecks
  authority, operation identity and bounded page structure before returning bytes.
  Accepted-prefix planning shares these waiter/worker guards and returns source
  plus latest anchor at captured HW, without promoting local copying into acceptance.
  Planning pins stable write fences and recovered leader/route/data-plane authority; appends remain fenced.
  Retained Will queries also capture HW and reject partial proof, foreign tasks and changed authority/fences.

- Anchor and retirement controls share the ordinary append queue, slice ownership, byte bounds
  and cancellation guards. Flush rechecks recovered authority; typed durable
  completion advances monotonic progress after observer cancellation. It returns
  only the verified control proof and never caches request records on retries.
  Foreign completions cannot change replacement state. Retirement reuses covering decisions; consumer permission stays above this layer.

## Read First

- [Reactor state](reactor.go)
- [Event domains](event.go)
- [Main loop](reactor_loop.go)
- [Lifecycle controller](lifecycle_controller.go)
- [Worker completion routing](worker_completion.go)

## Update Triggers

Update this file when event domains or priority change, runtime ownership
changes, a worker task or fence is added, replication progress changes,
activation or lifecycle stages change, or shutdown/store ownership changes.
