---
scope: package
summary: Runs bounded typed Channel store and RPC tasks with fenced completions, class-aware batching, lease cleanup, and observations.
---

# Channel Worker Flow

## Responsibility

This package owns Channel blocking effects. Reactors submit typed tasks through
bounded pools and receive one fence-preserving result per accepted task.
It does not own reactor state machines, business retries, or dependency policy.

## Boundaries

- `pkg/workqueue.BoundedBatchPool` owns generic admission, collection, executor
  handoff, backpressure, and close mechanics; this package owns task kinds,
  grouping, fences, dependency calls, temporary leases, and typed observations.
- Hot store/RPC, loaded metadata refresh, cold authority/load, and durable
  checkpoint work use separate bounded pools so cold or fsync bursts cannot
  occupy all foreground workers.
- Reactors own retry and pre-admission pacing policy.

## Main Flows

1. Validate admission and context, reject obvious fullness before stamping
   enqueue time, collect adjacent work by the first task's policy, partition it
   into compatible typed groups, and emit one result per original task.
2. Pull and PullHint batch by task kind and target node, defaulting to 8 items
   and 250 microseconds; optional store interfaces batch append, apply, and
   checkpoint across channels while preserving per-task proof and results.
   Quorum install and commit use the bounded store-append pool but call the
   deep durable-log owner and are never worker-batched. Typed MQTT anchor and retirement commits
   share this pool and continue admitted durability independently of caller
   cancellation; their bounded proof returns to reactor ownership.
   Source confirmation uses the checkpoint pool, persists reactor-captured HW
   before its consistent protection read, and closes its temporary store lease.
   Replay preparation shares that pool, verifies source generation and bounds
   before copying/reading one owned page, and never advances source release.
   Planning reads one pinned source/latest-anchor view at captured HW in the same
   checkpoint pool, retaining bounded maintenance-tail proofs with identical lease cleanup and no body transfer.
   Retained Will receipt reads use the same checkpoint pool and captured HW;
   unsupported stores fail before checkpointing and every acquired lease closes.
   When the log offers `SubmitCommit`, a commit releases its worker after submission but keeps its
   queued+executing budget, task context, and a Close join slot until the one
   terminal callback finishes publishing its result. `TaskQuorumResolvePending`
   shares the same store-append pool (non-batched) and deferred-submission
   budgeting via `SubmitResolvePendingReceiver` when available, returning a
   no-op receipt when no pending proposal remains. Admission atomically reserves
   one shared outstanding slot before enqueue for every task in the pool;
   rejection, queued cancellation and completed publication release it.
3. Close admission, resolve queued accepted tasks as closed when configured,
   cancel the runtime for active dependency calls, wait for handlers, and
   release the executor.

## Invariants and Failure Semantics

- Queue depth includes accepted work not yet in the executor; workers are the
  hard executor concurrency. Optional pools reject submission when absent.
- Cold quorum loads use consistent exact frontiers; metadata resolution never batches. Retention stays
  single-Channel and trims only after a safe logical boundary.
- Compatible groups run serially inside one handler; rotating first-group
  priority avoids permanent target or task-kind tailing under skew.
- Leader append results must use the closed storage outcomes. Durable and exact
  replay are success; conflict, definitely absent, and outcome unknown fail
  closed. A recovered panic is outcome unknown because commit crossing cannot
  be inferred.
- Temporary store leases are registered immediately and released on success,
  error, cancellation, or panic. Cleanup error never replaces the primary result.
- A detached store-close lease transfers only after successful submission and
  has one shared exactly-once finalizer across execution and cancellation.
- Inflight counts task groups, not original tasks. Pool, task kind, and result
  dimensions are bounded; dynamic Channel, Slot, and fence values are not labels.

## Read First

- [Pool](pool.go)
- [Pool composition](pools.go)
- [Task contracts](task.go)
- [Batch grouping](batch.go)
- [Dependency ports](deps.go)

## Update Triggers

Update this file when pool separation, admission, batching, task ownership,
lease cleanup, shutdown, pacing signals, or observation semantics change.
