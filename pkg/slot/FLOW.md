---
scope: subtree
summary: Implements Multi-Raft Slot metadata, atomic FSM commands, authoritative leader reads, snapshots, and distributed metadata proxies.
---

# Slot Metadata Flow

## Responsibility
`pkg/slot` owns distributed metadata. Physical Slots are independent Raft groups
owning hash-Slot partitions for user, Channel, subscriber, runtime, membership,
plugin, migration, message projections, and MQTT session state.

`multiraft` owns Raft, `fsm` applies commands, `proxy` routes authoritative access; rows live in `pkg/db/meta`.

## Boundaries

- Controller chooses Slot assignments, Channel stores logs, and usecases own
  business policy. This subtree serves metadata under supplied command contracts.
- Writes resolve `HashSlotForKey` then `SlotForKey`; authoritative reads execute
  on the actual Slot leader through registered typed RPC.
- Slot proxy handlers register through the promoted
  `pkg/cluster.Node.RegisterRPC` bridge; they do not construct a second cluster
  transport or routing table. Device identity reads use promoted service ID 87; the default runtime handler
  accepts only device/per-device lookups (`get_device`, `resolve_device`) and does not expose user scans.
- Local reads are valid only for explicitly local contracts. A proxy must not
  answer a cluster-authoritative query from a convenient local replica.
- Code/tests own the FSM command and RPC catalogs.

## Main Flows

1. The proxy derives ownership, proposes versioned writes locally or through
   forwarding, and follows the leader for authoritative reads. Person-directory
   commands prepare bounded UID membership/runtime metadata before publishing
   ready only after every prepare group succeeds.
   Compound conversation metadata reads share lifecycle/runtime ownership checks
   and four workers; response codec 2 carries full runtime fences. Legacy permission
   reads keep codec 1. Missing compound fields and changed ownership fail closed.
   Runtime-metadata read batches accept at most 4,096 keys, group them by
   physical Slot, use at most four supervised workers, and preserve item-scoped
   missing or Slot failures. Exact ordinary-membership batches accept at most
   200 keys for one UID and use one authoritative membership RPC; found rows
   are identity-unique, missing keys remain absent, and read errors fail the batch.
   Runtime-meta `get_fresh` is a separate bounded version-3 point read: fresh local quorum/apply barrier, derived mapping/leadership recheck, exact identity, and no legacy codec fallback or metadata creation. It accepts the ordinary storage key range and a single complete row within the standard node frame limit. Wide callers require matched receiver support; the request and response reject batch and page fields before decoding aggregate collections.
2. A Multi-Raft worker groups contiguous queued read barriers into one fresh
   quorum round, retaining each caller's cancellation, pending bound and durable
   apply fence; later arrivals and intervening controls require another round. Multi-Slot `ReadBarriers`, idle multi-voter single-Slot `ReadBarrier`, periodic batched idle multi-voter leader ticks (`runBatchedTickPass`/`tryInlineTick`), and transport `StepBatch` additionally step pure in-memory heartbeats (`MsgHeartbeat` without commit advance and same-term leader `MsgHeartbeatResp`) on idle Slots inline via exclusive scheduler ownership (`tryBegin`/`finish`), flushing cross-Slot peer frames in one `Transport.Send` batch while keeping tracing, busy Slots, and non-heartbeat traffic on the standard queued worker pipeline; non-traced `ReadBarriers`/`ReadBarrier` arrivals while a live unconfirmed round is on the wire (or during an active adaptive synchronized cross-Slot wave window of at most 4 ms under sustained concurrency, retaining multi-Slot phase-locking across a bounded 3× idle grace with a half-window minimum wave collection floor while single-Slot point `ReadBarrier` calls join only already-armed waves or in-flight quorum rounds without re-arming fresh waves from idle grace, keeping a 0 ms immediate fast path for idle/sequential traffic and early flush at 64 callers) park onto a bounded next-wave batch (sharing the 256 pending bound) that flushes together across ready leader Slots into one fresh quorum round per Slot and one shared `Transport.Send` batch upon wave deadline, unheld confirmation, or stalled tick fallback without reusing prior proofs.
   Each non-paused scheduler pass gives queued controls a turn while more Ready work is
   available. One owner handles RawNode and its asynchronous local-storage messages;
   a bounded append FIFO (recycling per-Slot queue slices via bounded `queueFree` and in-place tail compaction) persists work and returns reliable private completions.
   Only the owner publishes durable memory and dependent Raft replies. Application
   waits for its append prefix, including committed HardState, then uses the existing
   per-Slot apply FIFO. BatchStateMachines merge at most four already-queued contiguous ordinary Ready records of one generation/term into one durable call.
   Original leases/results/responses stay separate; later arrivals wait for another turn. Network messages progress during Save while count capacity remains. The runtime batches normal
   entries, flushes before configuration changes, and atomically applies an
   ownership-validated FSM batch before persisting apply and completing futures.
   Durable Slot storage owns snapshot payload bytes; the Raft memory view keeps only the matching index, term, and membership boundary and loads the payload from durable storage only when a lagging peer needs snapshot transfer. Supporting `PinnedSnapshotStateMachine`s (`fsm.stateMachine`) run automatic log compaction off the Slot owner loop: the owner pins a point-in-time MetaDB view and captures recovery-epoch continuity in sub-ms time, a Runtime-paced background worker (at most one automatic compaction per Runtime at a time with `min(CheckInterval/2, 2s)` cooldown, FIFO deferred dispatch, and deterministic `[0, TriggerEntries/4)` initial stagger for `TriggerEntries >= 64`) materializes the prefixed payload (reusing a bounded `Runtime`-scoped snapshot buffer pool via `ReusablePinnedSnapshot.MaterializeWithPrefixInto` whenever storage implements `NonRetainingSnapshotStorage`), computes its digest, and persists snapshot+monotonic `AppliedIndex` atomically via `AtomicSnapshotAppliedStorage.SaveSnapshotWithApplied` (staging external chunks outside `lockScopeMutation` with narrowed `snapshotLifecycleMu`), and owner finalization re-anchors `RecoveryCheckpoint` across concurrent tail entries (persisting on the per-Slot `applyPipeline` lane) before compacting `MemoryStorage`; post-`ConfChange` snapshot refreshes, manual `CompactLog`, external snapshot replacement, incoming `MsgSnap`, `CloseSlot`, `ReloadSlot`, and `Runtime.Close` cancel and fence in-flight automatic compaction and refresh synchronously so Raft never ships a pre-`ConfChange` snapshot to a newly added learner.
   Fenced startup verifies pinned snapshots and optional FSM proofs against engine
   continuity, identity, ownership and exact Raft history. Valid proofs skip rewriting;
   otherwise bounded installation publishes its watermark before registration.
   Open reserves identity before mutation; close joins constructors. INFO
   `slot.recovery.progress` throttles same-stage counters to five seconds; suffix completion requires durable apply.
3. Maintenance and migration controls use the same fenced worker/FSM path:
   snapshots and backup prove an applied boundary, while Channel migration
   advances task and runtime metadata together through guarded phases.
4. Bounded/versioned MQTT commands persist Session children, sources and Will.
   Overflow and Session/Will lifecycle update state atomically; ACK preserves gaps;
   tombstones fence stale work. Rows/indexes/applied progress retain exact receipts. Temporary-copy gofail controls select opaque proposals before RawNode, observe persisted uncommitted entries, lose matched MsgApp batches, pause first/second-generation Started before FSM mutation, distinguish originating/applied successor claims, or delay applied Will CAS replies; ordinary proposals stay unchanged.
   Command 75 routes bounded ended-Session child reclamation and its durable completion witness; command 76 resumes a 64-row historical index build, and read kind 23 rejects uncertified nonempty primary tables. The builder first tries that fresh authoritative read, avoiding writes for certified indexes or snapshot-proved empty tables; every discovery rechecks proof. Isolation/scheduling remain caller work. Command 72 preserves optional Will preparation phases/frozen bodies within 320 KiB. Authentication, owner isolation and publication execution remain caller work.
   The distributed facade hashes a versioned namespace/ClientID tuple for Session
   children; source bindings retain ordinary Channel-ID/UID routing. RPC 106 uses
   a fresh local ReadIndex/apply barrier then one pinned primary/index snapshot,
   revalidating routing/authority before return. Recovery pages select a logical
   hash Slot; writes require exact committed results without result-less fallback.
   Read kind 16 discovers active Channel sources; kind 17 includes retained tombstones for replay cleanup.
   Both use bounded encoded-order cursors and unchanged older JSON; old peers reject kind 17, and discovery authorizes no GC.
   Matched nodes use command 82 operation 4 for qualified charges and read kind 18 for pinned Session/cursor/head.
   Kind 19 pins Channel flags/member/incarnation; kind 20 pages stable UID directory keys.
   Command 74 and kind 21 persist/read person admission progress with runtime-incarnation fencing. Kind 22 routes by Channel ID and pins runtime/retirement together. Command 71 preserves optional UID drain progress across apply/snapshot/replay. Matched peers are required; absent optional fields preserve older JSON.

## Invariants and Failure Semantics

- Every command belongs to its physical Slot and an owned logical hash Slot.
  Multi-hash-Slot batches are allowed only by explicit command contracts and
  validate every embedded row.
  Runtime-meta batches are canonical, identity-unique, and bounded to 64;
  person membership/ready batches are bounded to 128. Ordinary membership upsert batches also cap at 128 rows/256 KiB/64 KiB UID bytes, validate every owned shard atomically, preserve upsert source-version/rejoin semantics, and filter migration replay to the requested shard. The combined prepare command returns aligned create results but never publishes ready.
- Entity routing keys are stable: UID-owned rows use UID; Channel-owned rows use
  Channel identity. Caller-supplied Slot IDs never override derived ownership.
- FSM batches are atomic. Expected conditional conflicts and migration races
  return deterministic results such as stale metadata; unexpected apply
  failures do not expose a partially committed batch.
- Runtime metadata epochs, route generation, retention, and write-fence version
  advance monotonically; physical deletion retains a floor for explicit recreation and retires person-directory work atomically. Cleared fences retain their generation marker, and no
  task may overwrite a foreign fence.
- Migration cutover requires task, epoch, leader, fence, drain, replica, ISR,
  and phase proof from the same authoritative state. Irreversible commit or
  promotion cannot later be labeled aborted.
- Losing leadership fails pending proposal/configuration futures. Transport
  payload ownership, queues, apply batches, subscriber commands, scans,
  snapshots, and result payloads remain bounded.
  Futures bind to accepted entry index/term before asynchronous Save. New
  storage ownership caps each Slot at `min(4, MaxApplyingTasks)` Ready records and
  8 MiB, and each Runtime at `4 * Workers` records and `8 MiB * Workers`; running
  work and unconsumed completions remain charged. These are queue ownership limits,
  not RawNode-input or RSS limits. A full Slot count pauses before Ready, returns the worker, and resumes after one complete lease retires; same-Slot message-only Ready and queued inputs also wait.
  Node/byte limits, large legal entries, snapshots and configuration retain one borrowed synchronous Ready joining prior append/apply work. No accepted Ready is parked.
  Async Save, fallback and compaction share the worker-sized Save allowance. Each turn may merge at most four already queued, compatible same-generation/term writes; original replies, apply fences and leases remain separate.
  Close/reload retain old identity until physical work and completion ownership join. Terminal queued and borrowed-control Futures retain the exact cause across submission, with callbacks outside locks.
  Network Step rejects local-storage types/endpoints; only private completions deliver those responses.
- Recovery starts at a verified snapshot/certified FSM boundary and replays its
  committed suffix; a watermark alone cannot skip replay. Unknown or migration writes invalidate
  all proofs; disjoint FSM writes invalidate only their own. Compaction reanchors after durable snapshot publication (advancing across entries applied while async compaction ran and persisting on the per-Slot apply lane). Snapshotless legacy
  recovery keeps watermark semantics without certifying unknown state.
- Ordinary and CMD membership progress is monotonic and UID-owned. Removed
  conversation table IDs stay reserved and must not be reused.
- Message edits atomically resolve CAS/idempotency and maintain latest-state indexes through the Slot FSM. Reads group at most 200 targets by physical Slot, coalesce same-leader Slots into one binary node RPC (`RPCNodeMessageUpdates`, falling back to legacy per-Slot JSON `RPCSlotMessageUpdates` on `ErrServiceNotFound`), run bounded local-only safe ReadIndex plus durable-apply barriers per Slot (batching multi-Slot idle ReadIndex heartbeats via `ReadSlotBarriers` when available, with per-Slot `ReadSlotBarrier`/noop fallback), and share one database snapshot across barrier-passed local Slots in the node batch. Permission-metadata and Channel runtime-metadata batch reads similarly coalesce multi-Slot remote leaders into one binary node RPC (`RPCNodePermissionMetadataBatch`, `RPCNodeRuntimeMetadataBatch`) with per-Slot error/stale-route isolation and `ErrServiceNotFound` fallback to legacy per-Slot RPCs, and reuse pooled transport request/response buffers (registered with owned handlers in both `New` and `NewChannelMetadataStore`) and request-scoped `readpool` slice leases (zeroed on `Release()`) across hot read RPCs without changing wire framing. Replica capability activation is persisted in each channel head; later quorum writes reuse it unless the replica set changes. Read formats, row counts and bytes are bounded; read assembly revalidates Slot mapping and authority with a dedicated retryable read-route cause, distinct from database/CAS conflicts. ReadIndex admission requires a durable committed current-term prefix, even if the latest commit is still saving; completion still waits for the fresh read index to be durable-applied. Unconfirmed/canceled reads remain counted up to 256 per Slot until confirmation or Raft reset.
- Concurrent SEND fact callers collect for at most 5 ms before sealed fresh reads; idle one/two-fact calls run immediately. Batches bound 64 calls/4096 original inputs and 64 collecting/executing owners. Full execution queues prepaid members in FIFO within the same 1024 owned calls/16 MiB data credits; pending has no worker/timer, and an owner return immediately seals a fitting FIFO prefix without bypassing a large head. Pending cancellation drops references before refund; selected last cancellation and Close join actual workers before dependencies close. A member publishes only after every original input has a terminal validated fact, including the existing stale-route retry. Independent completed members need not wait for other node envelopes. Reverse links are bounded by 4096 original inputs; early publication retains all prepaid credits and the physical cohort until the reader joins. Mixed members never expose partial facts, and last cancellation/Close still join actual work. No completed facts are reused. Credits cover owned input/result/member structures, not allocator overhead, borrowed context graphs, raw RPC/DB heap or RSS; at most 64 cohort/context/timer owners have a separate fixed bound. Already-batched internal callers (such as person-directory preparation fence verification) may invoke `ReadSendPermissionMetadataBatchDirect` to bypass the 5 ms cohort collection window and gateway cohort admission counts while still running full fresh Slot ReadIndex barriers and joining on `CloseSendPermissionReads`.
- Ingress cohort rejections copy satisfied call/byte guard bits and reservation occupancy under the ownership lock. Active occupancy remains context; bit 1 is historical. The optional error snapshot contains no identities, preserves the original busy cause and does not describe receiver admission or pre-copy oversized inputs.
- Send-permission facts use a separate node-scoped typed RPC (preferring compact bitmask binary `RPCNodeSendPermissionsBinary` 117 on promoted clusters with 30s-cooldown `ErrServiceNotFound` rolling-upgrade fallback to legacy JSON `RPCNodeSendPermissions` 91): same-leader Slots share one envelope, while each Slot retains its own route fence, fresh required ReadIndex/apply barrier, local-epoch ABA check, and failure isolation; multi-Slot envelopes batch idle barriers via `ReadSlotBarriers` (falling back to four per-Slot `ReadSlotBarrier` workers on narrow ports) and share one database snapshot across barrier-passed local Slots. Receivers check the derived HashSlot, physical Slot, leader, term and configuration before and after reading; unrelated Controller revision skew does not invalidate this authority. A nonzero receiver-local publication epoch must remain unchanged across that read, rejecting observed topology A→B→A. This local epoch never enters the wire or a cross-node comparison; the reply still echoes the complete request fence exactly. Unknown local epochs fail closed. Maintenance admission spans the entire read. Local leaders use the same path without loopback. Requests cap at 4096 facts/1 MiB, four workers and 128 executing envelopes (at most 512 Slot workers). At most 1024 additional envelopes (16 MiB of undecoded bytes) may wait before decoding for up to 2 s or caller cancellation; overflow/timeout is typed busy, with no extra RPC retry. One stale-route retry touches only failed groups. Policy/Channel-info commands preserve omitted flags and increment send-policy versions only on actual changes.
- Optional receiver RPC phases separate admission/authority/barrier/snapshot on the existing execution context. Shared origin cohorts inherit no caller Trace or cancellation; fixed value tokens passively link existing samples, while unsampled/local RPC details stay unknown.
  Original SEND summaries borrow the existing remote service91 metric clock and keep the longest marshal/call/decode interval per token, independently of its two refs. Local/no-clock stays unknown; sampling is unchanged and overlapping calls are not summed or labelled server/network time.
  Sampled fresh barriers distinguish control wait, read eligibility, raw quorum,
  Ready-to-accept and durable-apply wait on the same local clock. Raw ReadStates
  observation records when quorum proof becomes available. A fresh proof for an already
  durable-applied index may pass newer Save after checking actual leader/term; other reads still wait.
  The immutable Runtime flag follows RPC diagnostics; disabled Ready has no optional clocks, locks or scans.
  A fixed 32-observer Slot registry retains at most two Save and two Send
  overlays per read; Save includes PersistentState preparation and has a closed
  entries/HardState/snapshot/mixed kind. Message-only Ready has no Save overlay.
  A fixed five-phase coverage record accumulates every Save/Send intersection,
  including work beyond the detailed-overlay cap. It follows the same longest group,
  clips work to caller termination, and marks unreached phases unknown. These
  per-kind totals are not spans or fsync measurements and cannot be added to phase
  durations or to each other: asynchronous Save and Send can overlap. Overlap can
  mean parallel progress and does not itself establish owner blocking. Owner storage
  coverage excludes count-paused scheduling time and separately records budget fallback scopes and drain/Save-admission/synchronous-work subsets; non-budget fences use a disjoint scope with closed cause bits. A separate optional five-phase record measures same-Slot count pauses through owner resumption, including late read registration and cancellation clipping; it does not identify append/apply causes. Explicit owner tokens exclude ordinary async Save; missing fields remain unknown, and overlapping pause/Save/owner scopes or parent/subsets must not be added.
  The RPC trace retains only its longest barrier group, publishing it whole within 32 spans or reporting drops. Cancellation closes observation without releasing
  its still-unconfirmed Raft read budget or changing late results.
Command 79 adjusts the exact node MQTT storage escrow using revision/bytes CAS, complete Controller roster and cluster limit. Grants remain at zero to prevent ABA. Mismatched limits, stale roster revisions, incomplete startup debt and growth over the cluster sum fail closed. This allocation does not certify Channel content.
Send-permission replies optionally carry a coherent person Ready/runtime proof; partial, wrong-kind or mismatched-generation proofs fail closed. Legacy absence grants policy only.
- Migrated metadata carries a global witness outside Hash-Slot snapshots. Recovery translates pre-policy-version Channel TLV commands into the original UID ban semantics after their conditional apply. New deletes carry policy-version tag 8 and retain current semantics. AgentGroup (12) adds atomic FSM commands 85–89 (`agent_group_cmds.go`) enforcing 1,024-cap and `actor_kind` immutability across tables 30/31, authoritative read RPC 114 (`RPCSlotAgentGroupRead`), permission-fact lookups, and optional `MessageEventAppendResult` TLV tag 10 (`Mutated`).

## Read First
- [Boundary](BOUNDARY.md), [Multi-Raft API](multiraft/api.go), [Raft worker](multiraft/slot.go), [FSM](fsm/statemachine.go), [Proxy](proxy/store.go)

## Update Triggers
Update when Slot/hash-Slot ownership, Raft Ready/apply ordering, command ownership, authoritative reads, migration fences, or snapshot/recovery guarantees change.
