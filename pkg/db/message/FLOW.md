---
scope: package
summary: Stores Channel message logs, indexes, checkpoints, retention state, snapshots, and compatibility leases on the shared DB engine.
---

# Message Database Flow

## Responsibility

`pkg/db/message` persists node-local Channel logs, indexes, checkpoints, history,
retention and portable backup/restore on `pkg/db/internal` with canonical leases.
Compatibility maps Channel records/offsets and pinned retained Will receipts without transferring engine ownership or cluster authority.

## Boundaries

- Pebble-specific code stays under `pkg/db/internal`; direct Pebble imports are forbidden.
- `MessageDB` owns one registry and physical engine. Each `Channel` or
  `ForChannel` call returns an independently closable lease over a shared
  canonical entry.
- Channel quorum and visibility policy remain in `pkg/channel`; this package
  persists caller-supplied records, progress, and retention state atomically.
- Schema changes follow the parent storage compatibility contract.

## Main Flows

1. Batch append/apply/checkpoint admission releases earlier locks while a later
   Channel is busy. Accepted mutations transfer canonical locks/pins through validation
   and synchronous commit of rows, indexes, checkpoints, history and frontiers.
   Exact quorum proposals persist versioned authority, command, range, predecessor,
   entry identities and paired command/range indexes, with replica HW, atomically.
   Sampled engine/class groups time lock acquisition and preparation before ownership/pins; a fixed known-mask child on the same span totals outer frontier/item-call wall time without new spans or per-item CPU attribution.
   Shared wall intervals include retries/scheduling; rejected items gain no physical cohort membership.
2. Reads scan complete primary rows or verified typed indexes, recover LEO
   lazily after reopen/reclamation, and use bounded durable verification for
   idempotency and newest-message lookup. Newest-first primary reads stop at
   `Limit`/`MaxBytes`; bounded dense tails (`Limit <= 64`) may scan forward with
   reverse fallback on gaps or byte cutoffs. A single-row bounded read first uses
   the exact durable sequence when supplied; a missing row retains predecessor
   scanning, while corruption/I/O errors fail immediately. Unresolved/max bounds
   keep the range scan; reads never materialize full history, batch/deferred reads pack `ClientMsgNo` and unmatched `FromUID` into bounded 4 KiB string chunks, and synchronous leased callers may borrow request-scoped `readpool` payload slabs and message slices.
   Catalog pages follow encoded key order; skip only the exact cursor key.
   Remote client-number lookups additionally cap inspected index entries and
   payload bytes, failing explicitly rather than returning partial matches.
3. Snapshot, backup, restore, truncation, retention and close use bounded batches
   while keeping rows, indexes, catalog, system state, leases and engine ownership consistent.

## Invariants and Failure Semantics
- Offline helpers preserve optional publication column 21 and verify proposal
  formats 1–6. Format 2 binds Expire; format 3 also binds publication metadata;
  format 4 exclusively binds one canonical internal source activation record.
  Metadata uses compatibility record codec 2; native codec-1 bytes stay unchanged.
  Matched runtimes, tooling and full-generation rollback are required. Import adds no empty-key exception, uniqueness relaxation,
  or recovery path and rejects values the native runtime cannot represent.
  Inspection includes independently owned publication bytes only when present.
- A sparse SyncOnce ordinal index (ID 7, complete marker system ID 11) excludes
  internal records from badge rank queries. Existing primary rows are rebuilt in
  bounded batches before the marker is published; channel append ownership
  serializes writers and rank reads. A range count shares one bounded iterator
  across both ranks and proves an empty index once, preserving the retained
  ordinal baseline without caching unread results. Once the complete index is
  proven empty, a constant-size canonical/warm proof avoids repeated storage
  reads while preserving cancellation and engine lifecycle checks. SyncOnce
  staging invalidates it before commit; restore discard and backup-import
  generations fence active and retired entries. All append, replacement, truncate
  and retention paths maintain the index. Portable backups omit the marker and
  rebuild derived entries during import; raw snapshots preserve both together.
  Matched runtimes are required after publication; older writers cannot maintain
  this derived keyspace.
- Sequences are contiguous and monotonic. A durable append updates its primary
  row, global message-ID index, idempotency/client index, sender index, and
  catalog as one atomic unit where applicable. System 19 holds the durable authority promise outside the log: an exact append whose writer authority (or, without one, its proposal's own authority) is below it is rejected; only an explicit higher writer raises it in the same commit.
- Admitted promises share one synchronous batch per store. Canonical locks avoid hold-and-wait; input-order comparisons, durability-before-publication and ownership through commit remain mandatory.
- A 32,768-entry intrusive LRU warm cache (with bounded node reuse, 16 MiB
  key-byte and 64 MiB filter-byte bounds) retains LEO, idempotency membership, immutable keys, and a
  pointer-transferred exact proposal/entry tail across reclamation. Reacquisition
  always creates a fresh mutable entry and lease; read-only `PersistedChannelView`
  borrows warm/active LEO, retention and atomic empty-SyncOnce proofs under
  `beginUse`/`endUse` with zero-copy `engine.View` reads, falling back on cold,
  stale-retention or SyncOnce channels. Fresh exact extensions with allocator
  proof may validate the tail; restart, eviction, replay or recovery fall back.
- Server-allocation proof may skip only existing message-ID reads. In-batch
  duplicate IDs and durable sender/client idempotency remain mandatory.
- Exact retries return only durable, already-durable, definitely-not-written,
  conflict, or outcome-unknown. Durable indexes remain authoritative across
  cache eviction, prefix retention, and reopen; incomplete manifests, chains,
  overlaps, or checkpoints above LEO are corruption.
- Idempotency filter negatives may avoid a read; possible hits verify durable
  index and message data. Saturation can increase reads, never admit a duplicate.
  Up to eight keys retain hash pairs; promotion copies every pair into the primary Bloom layer, followed by bounded geometric overflow layers (1 KiB..128 KiB, capped at ~256 KiB per Channel) with decorrelated per-layer hashes and single-hash check-and-add on fresh appends.
- Keyed Wills derive unique index 8 from publication metadata and UID; client
  index 3 preserves history lookup while native index 4 stays separate. Will
  uniqueness uses durable point proofs without the native negative filter. System 16 atomically retains compact Will receipts across prefix trim; still-present legacy originals can materialize them during trim, while suffix rollback removes matching receipts.
- Caller cancellation stops waiting but cannot release commit-owned locks or
  pins before build, physical commit, publish, or terminal shutdown. Native timings retain availability and count physical batches, not logical requests. Optional typed commit observation binds only prepared writers and dependent staged replays; already-durable independent rows and filtered failures never inherit a sibling cohort. Bounded owner sets retain no caller context/payload. Two whole links distinguish discarded/rebuilt attempts, copied native facts and terminal cleanup; continuous windows are not legacy phase sums, and published Traces never reopen.
- Retention and truncation remove primary and secondary rows together. Logical
  retention preserves canonical lookup state until physical deletion; `ScanExpiredMessagePrefix` reads v3 `ServerTimestampMS` with legacy `Timestamp` fallback and stops conservatively on untimestamped rows.
  MQTT System 12 clamps physical trim at copied-through independently of logical visibility.
  Bounded original reads fence incarnation/HW and reject gaps; local CAS proves no distributed authority.
  Format 4's System 13 protects pending prefixes; HW atomically creates System 12.
  Duplicates preserve the first boundary; only uncommitted suffixes can replace it.
  Backups skip pending controls and validate committed source/manifest pairs.
  Source/checkpoint reads pin activation/source/HW; admission requires a covered control.
  Replay table 2 atomically stores canonical content/counters; index 2 meters ranges.
  Preparation returns covered pages before extending, preserving short-page retries.
  Transfer requires committed log proofs plus an independent full-content digest;
  native hashes omit fields. Local copy/import never advances System 12 or proves quorum. Verified replay imports retain sufficient larger prepaid charges despite native size hints; insufficient/corrupt receipts fail closed and ordinary funding remains exact.
  Format-5 anchors journal controls in System 14; pinned source/latest reads optionally
  include exact command lookup; planning also proves at most 64 maintenance-tail positions. Trims retain journals; suffix replacement
  removes pending entries. Backups require matching journals and format versions.
  Anchor repair verifies local journals under append/checkpoint ownership; repair exports reach the endpoint. Consumer reads verify that endpoint and native identities, returning typed short pages and explicit control classification.
  Repair planning verifies coverage/cursors, scans at most 64 journals and returns one bounded interval or explicit continuation.
  Readiness binds captured HW/latest anchor to local coverage; repair/planning/readiness never release sources or advance HW.
  Explicit anchor release verifies committed/local prefix proofs under append/checkpoint ownership, then advances only System 12.
  Format-6 retirement journals in System 15 retain whole-anchor decisions and monotonic prefixes.
  Pinned latest retirement reads use HW-bounded reverse seek and independent source/proposal proofs; suffix replacement and backup preserve journals.
  Retirement selection pins a captured anchor and scans at most 64 older journals per call, with verified backward continuations.
  Explicit retirement verifies its committed decision, atomically storing table-2 System-2 baseline/deletion progress and bounded row/meter removal.
  Suffix hashing, repair and readiness retain cumulative counters; historical cuts cannot borrow later retirement authority.
  Suffix cuts never split proposals; recovery replacement is fenced by the
  inspected frontier and atomically replaces complete verified proposal pages.
- Queue-depth publication is monotonic through grouped collection and terminal
  zero. Backup includes committed proposal/entry identities and excludes the
  uncommitted suffix above the selected HW.
- Monotonic checkpoint updates preserve epoch/log-start fields. Protected sources
  require an intact explicit checkpoint on every load; missing or inconsistent
  evidence cannot be recreated by a writer. Raw setters also reject protected HW
  regression. Suffix cuts hold append then checkpoint locks through commit. Unprotected channels retain a generation-fenced `checkpointCache` under `checkpointMu` (fenced by `retentionGeneration` + `engine.UntrackedWriteGen`, preserved in `channelWarmState`, invalidated before commit and published only on durable commit); `StoreAppendBatchInto` reuses pooled `appendBatchScratch` and contiguous `batchSlab` ranges across multi-item same-channel spans.
- Retention reads reuse immutable state in the bounded canonical/warm registry.
  A database-wide generation disables hits/fills during overlapping retention
  mutations, truncation, recovery replacement, discard and either backup import
  path, and invalidates before and after every attempted mutation. Ordinary
  append does not invalidate unchanged retention state; active/warm entries also retain generation-fenced MQTT activation/source/storage-prep absence witnesses (peeked without acquiring leases by `MQTTStorageProtectionByKey`, invalidated before any MQTT mutation); cancellation, close and
  durable decoding errors remain visible.
- Close drains admitted operations/pins and closes the engine once; one lease cannot close another. Offline `HasMQTTState` skips ordinary keyspaces and detects replay/source/funding/Will evidence even without a catalog or Session.
- Backup count and content come from one pinned view; restore is exact-retry
  idempotent, conflicts with different state, and cleans partial rows in bounded
  batches before retry.
  Both backup APIs release their view before EOF/error; Close cancels and
  unblocks writes, then joins the producer before callers close the database.
  Native/full/pruned/Will-receipt backups use versions 1/2/3/4. Byte and streaming imports share preflight for chains, originals/trim proof and immutable target receipts; allocation high-water statistics include receipts.
  Restore rebuilds meters without global IDs, publishing baseline/frontier together after the suffix; legacy header frontiers wait until then.

Message System 17 stores derived source-shared original plus future replay charges; System 18 stores one exact prepared/consumed/canceled funding ticket per Channel. Preparation/cancellation and charge rows commit atomically. Incoming funding validates its log chain before refusing a previous unresolved ticket, so a missing original reports exact repair progress without replacing its ticket or refunding its charge. One node-owned unknown physical proof survives handle reclamation; only exact charge witnesses or canceled/deleted proof settles it. Periodic exact cancellation skips busy locks, shares normal original-presence checks and transfers locks/pins to the existing managed commit owner; caller expiry retains charged proof. Suffix replacement excludes an unresolved refund on the same Channel. Restart/restore scans canonical sources in bounded pages, rebuilds charges and retains unknown debt. Write readiness registers that debt under nonwaiting budget ownership; exact initialization may succeed even when growth is refused, while missing/changed rosters and uncertain receipts stay closed. Only independently verified native control formats 4–7 are uncharged; ordinary SyncOnce content is charged.
## Read First
- [Database lifecycle](db.go), [Channel lease](channel_log.go), [Atomic append](append.go), [Indexes](indexes.go), [Snapshots](snapshot.go)

## Update Triggers

Update when durable rows/indexes, lease ownership, commit locking, checkpoints or retention change,
backup/restore coverage changes, or the Channel compatibility contract changes.
