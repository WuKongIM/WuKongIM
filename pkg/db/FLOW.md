---
scope: subtree
summary: Guides node-local storage ownership, root lifecycle, message and metadata domains, snapshots, metrics, and engine isolation.
---

# Node Storage Flow

## Responsibility

`pkg/db` is the root of node-local durable storage. It owns shared errors and
options, the root `NodeStore`, message and metadata domain composition,
Pebble-neutral metrics, lifecycle fencing, and pinned engine snapshots.
It does not own product policy or expose Pebble-specific APIs to callers.

## Boundaries

- Pebble-specific implementation stays under `pkg/db/internal` and must not
  leak into callers.
- Durable schema changes follow `SCHEMA_COMPATIBILITY.md`.
- Child package details belong in their nearest `FLOW.md`; this subtree guide
  records only root ownership and cross-domain lifecycle.

## Main Flows

1. Build options and open one `NodeStore`; repeated `Messages` calls return the
   same canonical message registry while metadata has its independent domain.
2. Read physical message/meta metrics under the root lifecycle fence and the
   message operation guard, including bounded idempotency-filter counters and
   O(1) Pebble write-stall aggregates (count by reason, total, max, active),
   a WAL fsync latency summary, and slow-disk reports split by WAL and other
   files; a positive engine DiskSlowThreshold replaces Pebble's 5s default.
3. Close rejects and drains message acquisitions, closes its physical engine
   once, then closes metadata; concurrent callers join the same terminal close.

## Invariants and Failure Semantics

- Startup metadata snapshot streams use bounded pre-sized batches; the engine
  owns encoded allocation and durability while metadata owns the restart fence.
- `pkg/db/dbtest` exposes unit-test-only in-memory and no-sync helpers (`//go:build !integration` callers); production binaries and integration suites always keep full durability and production engine defaults.
- Optional recovery seals bind certificates to the physical commit sequence;
  uncertified batches invalidate them, including mixed group-commit requests.
  A live epoch checked per certificate under the commit lock fences stale proofs;
  known disjoint Slot writes invalidate only their own certificate.
- Engine snapshots provide a pinned bounded-iterator view and must be closed;
  later writes and compactions may proceed while the view streams.
  Metadata and message backup streams release their pinned view before terminal
  EOF/error. Stream Close cancels and closes the reader before joining its
  producer; callers must complete streams before closing the physical database.
- The engine's cache option is a read-headroom target. Its Pebble cache capacity
  also budgets six configured memtables for ordinary writable/recycled arenas,
  including mixed-size rotation. Default message/meta combined capacities are
  512/320 MiB; allocation is lazy but may become resident. This is neither an
  RSS limit nor a read-cache guarantee with long-lived pins, large flushable
  batches or read-only WAL replay. Invalid arithmetic rejects before opening.
- Storage snapshots retain block-cache bytes, cumulative hits/misses and arena
  reservations (active/recycled/pinned); these exclude flushable-batch backing.
- Metrics must not race root shutdown or a direct message-domain close.
- Darwin uses 16 MiB `BytesPerSync` to avoid compaction range-sync full-file
  fsync behavior. Writable on-disk engines coalesce sequential `.sst` and
  `.blob` output through a pooled write-buffer FS (`1 MiB` on Darwin, `256 KiB`
  elsewhere) above Pebble's disk health checks, flushing before every sync,
  read, stat, or close barrier while leaving WAL and `MANIFEST` writes
  unbuffered. The message store aligns `LBaseMaxBytes` (256 MiB),
  `TargetFileSizeBase` (16 MiB, doubling up to 128 MiB), `FlushSplitBytes`
  (32 MiB), `BlockSize` (32 KiB), and `IndexBlockSize` (256 KiB) with its
  64 MiB memtable, and enables Pebble v2 `FormatValueSeparation` (`MinimumSize`
  512 B, `MaxBlobReferenceDepth` 64, `RewriteMinimumAge` 5 m,
  `TargetGarbageRatio` 0.25) so message payloads write once into immutable
  `.blob` files instead of rewriting across LSM compactions; flush/compaction
  metrics include blob I/O alongside SSTables.
- The durable commit coordinator defaults to one shard and a 500-microsecond
  wait window (with optional burst widening enabled on `MetaDB` up to 12 ms when
  arrivals follow a prior commit within 25 ms, keeping idle writes at 500 µs;
  multi-shard coordinators additionally coalesce arrivals up to an adaptive
  12–48 ms ceiling while a sibling shard commit is in flight, wake on every
  completed commit without chain-locking, and join within a post-sync launch
  window paired with a 1 ms post-sync `WALMinSyncInterval` on durable
  `MessageDB` engines;
  `pkg/raftlog` similarly widens its 5 ms default batch wait to 12 ms only during
  multi-Slot bursts where a prior batch carried >=2 writes or siblings are queued
  within 25 ms, keeping single-Slot sequential writes on 5 ms).
  Expiry admits only one bounded snapshot of already-queued work;
  later arrivals cannot prolong that cohort. Request, record and byte limits,
  lane fairness and synchronous durability remain in force. Metadata can opt into
  one isolated rebuild after a neighboring request rejects a group before any
  physical commit. Ambiguous physical commit errors are never retried.
  Optional same-request RPC traces separate queue-credit admission, physical-batch
  queue residence, each caller's remaining collection interval, shared group build,
  synchronous commit and group publication callbacks (excluding Finalize). Owner
  buffers remain queue time; closing queued work never invents a physical phase.
  Group reconstruction retains repeated build intervals, not extra fsync claims;
  caller cancellation and early trace completion cannot cancel admitted storage work.
  Sampled message preparation also retains frontier/item wall totals and attempted
  counts on its existing span; invalid/unfinished categories remain unknown, not CPU.
  Background owner contexts transport the same three pre-build waits through
  bounded sampled owner handles, excluding an already timed context Trace.
  They reuse physical cohort observations instead of duplicating physical spans
  or increasing the 32-span per-Trace limit.
  A completed nonempty native commit also supplies seven owned native timings to
  that physical batch event. Missing, empty or natively rejected calls supply no
  sample; later seal/publication errors retain an already completed observation.
  Native commit wait combines publication ordering and WAL sync completion, not
  pure fsync. These overlapping timings do not add to coordinator total or RPC spans.
  Selected storage owners additionally retain at most two whole physical-build
  links per Trace. One central identity reuses a recorder namespace and separate
  saturating sequence across shared owners; it is not a business/RPC parent.
  Continuous physical and outer Submit windows remain separate from callback
  sums, native facts, observer/earlier-finalizer wait and actual Finalize.
  Early Finish cannot reopen; owner sets/combination cap at 64 with explicit
  admission drops, independent of recorder active credit. No trace ledger,
  new queue or default-off identity/clock/allocation work is added.
- Each writable engine keeps one baseline compaction slot and may open three
  more only as L0 depth or compaction debt crosses configured pressure steps.

- Offline subscriber transfer preserves join incarnations and per-Slot System-1 sequence witnesses,
  including empty Slots. Imports reject conflicting identities; empty-target checks include sequences.
  JSONL export reorders per-Slot subscribers and message channel catalogs from native length-prefixed key order into canonical lexical order with bounded memory and disk-spill merging so exported bundles always pass strict validation.
- Offline inspect/export/import/verify preserve all four message-edit tables. New
  JSONL edit datasets are omitted when empty; populated bundles require a
  matching CLI and import heads before their dependent projections.
- Message JSONL preserves optional publication metadata and validates its bounds
  and source timestamp before import. Native rows/digests remain unchanged;
  import budgets and both comparison modes include the complete metadata.
- Offline inspect (`meta.agent_group_policy`, `meta.agent_group_member`) and JSONL transfer (`meta.agent_group_policies`, `meta.agent_group_members`, omitted when empty) preserve AgentGroup (`12`) policies and orthogonal member attributes.
- Shared replay stays in the message domain, separate from Slot metadata. Binary
  backups use version 2 for full copies, 3 for retired baselines/suffixes and 4 for retained Will receipts.
  JSONL export rejects durable MQTT metadata/replay/Will/funding evidence before
  creating or overwriting output; complete MQTT JSONL state transfer is unsupported.

- Product startup upgrades registered directory format 1 before runtime admission. `UpgradeFormat1` owns exclusive cold backups, streamed SHA-256 manifests, retry identity and final format publication; archive-only backup repositories are excluded. Matching-node cold upgrade and full-generation rollback are required.

## Read First

- [Root store](db.go)
- [Store options](options.go)
- [Metrics](metrics.go)
- [Schema compatibility](SCHEMA_COMPATIBILITY.md)
- [Metadata domain](meta/FLOW.md)

## Update Triggers

Update this file when root composition, lifecycle locking, message registry,
metrics, snapshots, engine isolation, sync, or compaction tuning changes.
