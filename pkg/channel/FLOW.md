---
scope: subtree
summary: Implements the reusable multi-reactor Channel log runtime, replication, persistence ports, transport, services, and bounded workers.
---

# Channel Runtime Flow

## Responsibility
`pkg/channel` is the reusable replicated Channel log runtime. It owns Channel
metadata fences, per-Channel ordering, leader append, durable-quorum commits, follower pull replication,
committed progress, retention, lifecycle, and synchronous reactor facades.

`machine` holds pure transitions; `reactor` owns scheduling; `replication` owns protocol decisions.
`service` is the facade, `store` defines persistence, `transport` defines RPC, and `worker` bounds blocking I/O.

## Boundaries
- Product permission, authority selection, subscriber fanout, and SENDACK
  orchestration stay above this package.
- `store/channel_adapter.go` is the only Channel file allowed to import message
  DB compatibility DTOs; other packages use Channel contracts. Storage-neutral proposal and entry identities live in the leaf `pkg/quorumlog`
  contract rather than depending on Channel or MessageDB implementations.
- Reactor goroutines decide state transitions but never perform blocking store
  or transport I/O. Typed workers execute that work and return fenced results.
- Recent-record caches, PullHint, batching, and benchmark controls are
  performance or observation mechanisms, never sources of durable truth. Durable-quorum commits do not duplicate payloads in the legacy pull cache;
  the quorum runtime owns replication and repair.

## Main Flows

1. The service reserves a Channel key and submits an append; the reactor fences
   role, epochs, optional exact durable route, write admission and capacity, while workers durably
   append in order and local or quorum progress completes aligned futures. Optional first-effect observation separately times reserve, submit and future wait; the wait includes reactor/quorum completion and preserves each original owner's item outcome, never implying pure storage time.
   Borrowed payload and publication-metadata bytes are cloned at admission; an adapter-owned append
   may explicitly transfer immutable payloads that downstream state, quorum, and storage submissions share while copying record metadata.
   With `DurableQuorumLog`, leader activation first installs a recovered authority frontier (fenced by a current-term barrier before Controller activation, by a durable authority promise on the probe quorum after it, consuming no log index), then each caller append is one
   immutable exact quorum proposal rather than a transient worker batch. Optional sampled storage ownership follows each mutation and both batch/fallback Adapters; filtering never shifts owners. Exact DB preparation chooses request membership. A capped local cohort sidecar does not enter peer frames or change quorum/durability; partial or dropped observation remains unknown.
2. Followers pull continuous records, apply and return ACK progress, and use a
   bounded checkpoint path; idle leaders and caught-up followers coordinate checkpointed stop before either runtime can be evicted.
   In durable-log mode, authority installation seeds non-voting learner catch-up
   from the quorum-proved frontier; on-demand bounded repair workers retain one-page progress.
   Tail growth preserves that cursor; new gap/authority fence it. Promise-mode repair ownership follows the explicit writer, even when the recovered tail belongs to an older authority. Unavailable prefixes resume only after a bounded peer probe matches the local exact tail identity under an unchanged frontier.
3. Committed reads expose only HW-covered records above the logical retention
   floor. Runtime probes distinguish a loaded Leader from completed quorum
   recovery, including when a durable write fence permits only reads. Optional
   physical trim runs when local and ISR watermarks cover that boundary; durable-quorum ISR safety comes from dual `(Durable, Committed)` proofs (`DurableProgressReader` / `DurableCommittedProgressReader`), seeded on `Install`, repair, and read-only `RetentionProber` probes (including cold unloaded channels without consuming `MaxChannels`).

## Invariants and Failure Semantics

- Channel epoch, leader epoch, leader ID, write fence, generation, and worker op
  identity fence every relevant transition and completion.
- Durable quorum success requires local durability plus a distinct-voter quorum.
  Exact manifests and closed durable/already-durable/absent/conflict/unknown outcomes preserve retries after cancellation or restart. Cancellation cannot revoke admitted durability. The retry cache keeps verified committed manifests and reconstructs original receipts under the installed authority. Pending rounds keep their records until resolved; retrying an already-ambiguous pending proposal never clears it solely on unwritten votes, and reactors converge retained pending proposals via `PendingProposalResolver` before flushing newer commands. Definitive local conflict reaches durable lookup without waiting for peers or retaining impossible pending work. Valid newer durable authority fences a resumed former leader; same-authority, missing or malformed proof keeps the conflict.
- The node-owned replication runtime bounds local mutation batches, per-target exchange, recovery probes, and follower repair without per-Channel goroutines.
  On-demand committed replica refresh replays the installed sequencer's tail through existing repair workers, including under an unchanged write fence. Exact authority is required; caller HW and scheduling supply no durability receipt.
  Peer I/O owners preserve first-kind, batching and per-Channel flight barriers; blocked-only queues do not reschedule empty owners.
  Entire normalized batches publish terminal envelopes before releasing I/O fences. Independent fixed callback workers share the old
  item/byte budget through actual callback return; they do not consume target I/O flight. Each task executes one per-Channel FIFO head,
  then requeues its tail behind globally ready cold keys. Rejected execution retains the exact envelope for supervised retry.
  Per-item transfer and retirement clear batch/FIFO references, including panic unwinding; held siblings cannot retain released bodies. Releasing a quiesced sequencer retires exact repair authority after admitted peer callbacks and follower repairs finish. Per-Channel peer ownership shares the item bound; idle retired identities are removed. Retirement is ordered with reinstall, including the same authority ID.
  Runtime Close callers join one background cleanup owner. An expired waiter returns stop-incomplete without closing executors or
  discarding accepted debt; cleanup retries while admission is sealed, joins callbacks, then closes pools and publishes its final result.
  Install preserves every observed suffix, proves compatible voter tails on one
  exact hash chain, and copies at most one bounded page before yielding for a fresh proof. Probe rounds
  consume arrived evidence plus the local result, then use a quorum without waiting
  for outstanding voters; convergence rechecks require all previously observed
  tails, while ordinary identity pages retain stable quorum supporters. A fresh
  quorum-identical prefix proof precedes append-only local repair; authority
  recovery completes only after the deterministic current-term barrier, or, once promises are active, after a promise quorum; appends and repairs then carry the writer authority and committed refresh may replay an older-authority tail. Non-ISR learners receive quorum-proven exact proposals through the
  bounded repair workers without contributing votes; page progress survives
  retry deadlines. Recovery can complete under a transfer write fence for new-leader
  verification; business Commit stays blocked until the fence is cleared.
  Already-batched promises may share synchronous persistence; duplicate order, aligned failures, fallback and durability-before-read remain intact. Node-owned local recovery probes coalesce through a dedicated bounded batch pool (`localProbePool`, up to `min(16, LocalWorkers)` workers) separate from `peerPool`, splitting oversized batches under `MaxBatchBytes`, so cold `Install` bursts share `PromiseAuthorityBatch` commits without starving peer replication RPCs. Remote `ExchangeProbe` batches dispatch immediately (`0 ms`) whenever no probe batch is in flight to that peer (`probeInflight == 0`), and coalesce across `UrgentCoalesceWindow` (with independent per-kind item/byte flush counts, HoL-free kind selection that still preserves same-Channel FIFO ordering across kinds, and immediate flush on probe completion or `stopAdmission()`) when a probe flight to that peer is already active so followers share batched `PromiseAuthorityBatch` WAL commits. When a promised frontier round (`Promise != zero`, no continuation) already proves `Committed == LEO > 0` with identical `TailIdentity` on a quorum and no voter reports a longer tail (`NeedsConvergence == false`), `recoverQuorumPrefix` completes in that single round without a redundant `{LEO}` page probe; furthermore, when `Install` runs with `Promise != zero`, `!NeedsConvergence`, and the leader's own promised Round-1 frontier already matches the selected quorum frontier (including empty cold channels and clean committed reloads), `Install` reuses that promised local frontier without a redundant second local `Store.Load` in `repairQuorumPrefix`.
  Incomplete or unavailable quorum proofs retain public `ErrNotReady` identity
  at Install, including across read RPCs. Local probe storage errors retain their
  original cause; invalid proofs and configurations do not become pending recovery.
  Barriers remain not ready only if locally durable and every missing voter has
  a bounded NeedFrom receipt; other failures stay closed, with no added repair.
- LEO and HW are monotonic, HW never exceeds LEO, and committed reads expose
  only positive sequences covered by local HW and the logical retention floor.
   Committed-read results own their payload bytes beyond store-handle closure,
   so upper layers may transfer them without another deep copy.
   The optional persisted-frontier and read-only `PersistedHeadReader` ports read
   LEO/head previews without unused checkpoints or mutable lease churn; committed
   reads keep the full Load contract and quorum boundary.
- Nonzero lifetimes require exact proposal format 2; publication metadata
  requires format 3 and message record codec 2. Native hashes remain unchanged.
  Channel RPC 11 and quorum exchange 6 preserve metadata; opt-in append RPC 12 also preserves exact route fences;
  all content budgets include it. Older lossy encodings fail explicitly.
  Exchange 6 requires matched replicas even before MQTT activation. Binary-only
  rollback after new-format writes is unsupported.
- Explicit MQTT source activation uses one format-4 control with a separate hash
  domain. Replica stores must advertise atomic pending protection/materialization;
  unsupported factories reject append and recovery. Quorum, restart and learner
  repair carry the exact control. The first activation survives repeated controls;
  reactor admission orders it with business appends. The optional source facade
  confirms captured HW through checkpoint workers and rechecks current fences;
  existing protection avoids another control. Subscription projection and
  shared-copy transfer remain separate; this receipt is not SUBACK authority.
  Format-5 journals retain full-content checkpoints; exact retry, recovery and learner transfer preserve control intent.
  Unsupported stores reject it; neither the payload nor its journal authorizes GC.
  Typed format-6 retirement verifies current sequencer authority and independently reloads committed anchors; stable commands preserve pending identities and reuse newer decisions.
  It preserves whole-anchor decisions through replica recovery and uses the bounded reactor append queue; fresh cluster routing binds placement, while ordered product consumer admission remains separate.
  The optional retirement store port materializes verified baselines and bounded cleanup, preserving suffix repair/readiness after body removal.
  The optional retirement selector verifies historical whole anchors below a captured consumer floor in bounded reverse pages.
  Typed anchor admission shares the durable sequencer, checks exact installed
  membership and chains the latest accepted prefix. Stable source/Through commands
  reuse committed proofs after restart or original trim; pending retries keep the
  original row. Anchor-only tails stay idle. The service now reserves the append
  queue and uses typed workers; control completion advances durable progress even
  after observer cancellation, without inserting request identities into caches.
  Cluster entry adds fresh Slot routing; source-release admission remains separate.
  Read-only planning pins HW and the exact write fence through checkpoint workers;
  next ranges use accepted progress, skip verified bounded anchor/retirement tails and ignore copy-ahead.
  The compound-original port binds plan, consumer boundary and accounted frontier to one bounded page under fresh cluster authority; it grants no admission or release. The consumer store port returns bounded typed messages and native control classification within a verified committed anchor; the repair port exports/imports complete anchor intervals;
  each side verifies its own committed journal, with no sender-supplied expected
  digest. Store planning selects from durable coverage and at most 64 journals,
  validates continuation hints and completes only an exact target. Cluster recovery
  steps route to that target, try at most four donors with separate deadlines and
  return scan/import/retry/completion under fresh metadata; explicit retirement first applies committed baselines with bounded cleanup.
  Import keeps the pre-import plan; the next read verifies completion. Active migration
  probes bind coverage to captured HW; explicit source release independently verifies committed/local proofs through an optional store port.
  Replay preparation uses the same recovered leader/route admission and bounded
  checkpoint workers. It captures HW, verifies protection and returns owned
  local content after rechecking fences; it cannot release the original source.
- Same-Channel append ordering survives batching and worker concurrency.
  Quorum success requires replicated progress; desired replicas never imply it.
- Original server Will lookup remains a candidate in its separate identity domain.
  Retained receipt reads use recovered reactor authority and captured-HW checkpoint workers with lifecycle/cancellation fences; the optional store pins original-or-trim proof, while fresh Slot authority remains above this facade.
- Unloaded state is absence from the reactor map. Cold PullHint activation must
  resolve authoritative metadata and prove local replica membership before
  opening storage. Observational probes report absence and installed native authority without loading or recovering runtimes.
- Mailboxes, Channel count, append/worker queues, batching, recovery probes,
  maintenance turns, and result payloads are bounded. Retry receipt maps grow on demand; the configured command limit still bounds eviction, and durable lookup remains authoritative after eviction.
- Write fencing rejects new append admission without discarding already
  accepted work. Lifecycle eviction requires no pending work and current
  fenced checkpoint/replica evidence.
- Message version and update time are transient read overlays only. Immutable stored/replicated message encodings do not include edit state; raw log/backup reads remain original records.

Protected original proposals first fund all voters and learners through the existing bounded peer owner. Exact manifest/nonce storage prepare/cancel receipts never vote for durability. Only successful complete funding enters original dispatch; failure cancels exact funding under a separate bounded context and grants a fresh non-submission capability. Explicit recovery barriers use native format 7; business SyncOnce flags alone grant no maintenance exemption.
## Read First
- [Public contracts](channel.go)
- [Core types](types.go)
- [Service facade](service/service.go)
- [Pure Channel state](machine/channel.go)
- [Reactor ownership](reactor/FLOW.md)

## Update Triggers

Update when subtree ownership, append/quorum semantics, blocking-I/O paths, metadata fencing or lifecycle
states change, or committed-read and retention guarantees change.
