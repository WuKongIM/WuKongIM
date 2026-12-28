---
scope: subtree
summary: Composes Controller state, Slot Multi-Raft metadata, typed node RPC, routing, and replicated Channel runtimes behind Node.
---

# Cluster Runtime Flow
## Responsibility
`Node` composes cluster runtimes and owns lifecycle, readiness and bounded snapshots.
## Boundaries
- `control` adapts Controller state, writes, Raft transport, and snapshots;
  `routing` publishes hash-Slot authority; `slots` and `propose` own Slot
  Multi-Raft lifecycle and proposals; `channels` hosts Channel runtimes; `net`
  transports typed node RPC; `observe` runs low-frequency reporting.
- `Node` delegates validated intents; Manager policy, drain safety, DTOs and response shaping stay in `internal`.
- Typed RPC routes opaque DTOs by registered service; cluster may fence maintenance/ownership but does not absorb delivery or Manager logic. Service 107 reserves exact MQTT owner quiescence for the access/runtime adapter; it never substitutes for Slot ownership.
- Controller, Slot, Channel, transport and storage stay behind public facades and neutral errors.
## Main Flows
1. Node construction records format identity only for fresh directories; startup rechecks
   supported markers before writable runtimes. Lifecycle starts transport and Controller, installs control routes, reconciles
   Slots/Channels and exposes readiness. Default metadata enables its sequence seal
   before Slot construction. Only initial Node.Start permits certified FSM reuse or
   bounded installation with admission closed; live placement and maintenance reloads
   retain atomic restore. Stop and failed-start rollback join incoming RPCs, then outbound owners before dependency cleanup; incomplete joins retain the same resources for retry.
   Start joins retained generations before rebuilding owned references, preserving injected adapters. Quorum gateways register anew per transport server.
2. Slot proposals and metadata facades resolve one immutable route snapshot,
   expose bounded exact-key UID membership reads and group Channel- or UID-owned
   work by physical Slot, execute locally or forward, and recheck leadership.
   Person-directory prepare joins UID membership/runtime metadata before publishing directory-ready. Each source-node group dispatches after its own source admissions complete; unrelated admissions do not hold a ready group. Four origin RPC workers and one bounded admission owner join before return, with serialized aligned callbacks. Unbudgeted admission waves fan out across up to sixteen physical Slots in parallel (`maxPersonDirectoryAdmitConcurrency`), while UID projection and Ready completion callbacks share ten in-flight Slot proposal credits (`maxPersonDirectoryProposalConcurrency`), joining submitted calls and retaining aligned failures and existing cancellation semantics. The directory projector can consume each completed UID membership group before its wave joins. MQTT RPC 106 uses fresh Slot barriers and bounded snapshots. A stale-route rejection allows foreground authoritative reads (`ReadMQTT`, `ReadMQTTRecovery`, `GetChannelRuntimeMetaFresh`, `ReadMessageUpdatesBatch`, and failed items in `ReadPermissionMetadataBatchAuthoritative`) to repeat once with a fresh route within the caller's context. Read kind 17 retains tombstone-source discovery after the last consumer leaves; kind 18 pins a qualified accounting head/cursor; kind 19 pins channel/member/incarnation evidence. Source/UID routing stays independent of Session routing. ReclaimMQTTSession retains foreground/maintenance gates and routes command 75 by the Session tuple; completion concerns local children only. BuildMQTTReclamationIndex routes command 76 under current logical Slot ownership; kind 23 discovers candidates only after durable coverage completion.
3. Channel append resolves or creates Slot-owned runtime metadata, applies it
   monotonically to the selected runtime, and appends locally or forwards to
   the exact leader. Complete metadata application serializes by exact Channel
   identity; short shard guards never span runtime recovery. Completed ownership
   drops its key, while same-Channel deadlines and migration yielding remain.
   Explicit prepared appends require fresh Slot reads and preserve exact route through RPC 12; ordinary cached dial failure gets one fresh-route retry;
   ambiguous sends retain committed-outcome recovery. MQTT source/replay RPCs 93/94
   recheck fresh Slot authority, caller fences and the serving node across gateway swaps.
   RPCs 95–101 bind copying, anchors/retirement, planning, selection and repair to fresh authority; copy/recovery receivers verify their own committed HW before source reads or anchor planning. Lag yields without changing checkpoints. Retirement/retries and anchored plans schedule bounded native propagation to idle voters before final authority checks; hints grant no recovery proof.
   RPC 97/99 permit stable fences; plan reply v2 proves maintenance tails; recovery v2 releases sources and v3 applies retirement. RPC 102 v2 reads anchored typed messages; RPC 103 reads retained Will proof through the recovered reactor. Each uses fresh authority and separate four-slot admission; absence never authorizes Will republication.
   RPC 104 combines plan/original reads under fresh authority, retains native propagation, shares RPC 102's four-reader admission and binds consumer boundaries; it follows caller cancellation and requires matched peers.
   Exact-node RPC 105 seals/cleans body-free Will attempts through the product
   adapter; it grants no Slot/Channel authority or proof on uncertain replies.
   Active repair probes verify follower durability; leaders checkpoint recovered HW and request native tail propagation.
   Fresh placement/fence checks bind optional replay coverage; diagnostics stay observational.
   Planned transfers and replacement require fresh coverage at cutover and fence clearing, except the dead-leader completion below, whose failover proves replay.
   Graceful drain applies/probes the fenced source; temporary catch-up yields without Slot writes.
   Failover selects a native leader before requiring replay; dead leaders preempt unpromoted replacement through guarded abort and rescan;
   promoted (VerifyMembership) tasks never roll back but complete via the ordinary fence clear, then rescan; proof renewal never drains the dead source.
4. Committed conversation and history reads batch Slot routes and group by exact Leader,
   overlapping local reads and independent remote Leader RPCs via bounded `cluster/channel_read_fanout` burst workers (at most 8 workers; caller runs local or first remote bucket) while preserving alignment and item errors. Conversation codec 10 carries UID-owned
   badge floors, excluded internal-position counts, and optional set-unread
   boundaries. Codec 11 preserves publication metadata and rejects lossy encodings;
   read/overlay budgets include it and earlier field gates stay fixed. Cold quorum Leaders (even HW=LEO=0)
   recover first; loaded Leaders still installing authority cannot serve HW.
   Indexed committed reads use a distinct RPC kind, retaining HW, retention,
   and authority fences; older nodes reject it instead of serving a range.
   Disk-only conversation previews use a distinct RPC request kind and current Leader metadata, read through persisted LEO without runtime probes/activation, and share a 16-batch serving-node admission limit with no waiting queue. Bounded heads/recents metrics expose admission, occupied slots, in-flight batches and slot-hold duration separately from origin routing/RPC latency.
   Origin previews combine Channel lifecycle/runtime facts in one authoritative
   Slot batch and pass request-scoped metadata to Channel reads. Remote Leaders
   revalidate independently; other providers keep the original lookup path.
   Preview calls have a five-second deadline and at most 200 candidates. Old
   peers reject the new kind rather than silently using committed recovery.
   Stored conversation previews first read one tail record; only an internal
   suffix expands into bounded reverse batches, avoiding unused payload decoding.
   Legacy conversation recents use another distinct persisted-message RPC kind,
   share that serving-node admission, and batch authoritative route metadata.
   Their scans retain LEO, retention, byte-bounded continuation and item errors;
   history keeps the committed path.
   Persisted heads/recents select the optional read-only `PersistedHeadReader` /
   LEO-only storage ports, falling back to `ChannelStore` / full Load on cold,
   SyncOnce or non-MessageDB stores. Owned local and decoded remote message
   pages transfer without another deep copy (hot read RPCs also reuse pooled transport response buffers and request-scoped `readpool` payload slabs end-to-end without changing wire framing); caller isolation remains required.
   Read RPCs preserve typed temporary transport failures from nested authority
   reads using the existing not-ready code; unknown error text stays unknown.
   Manager observations and cold retention evaluate/GC unloaded single- or multi-replica Channels without residency when possible (strict `len(Replicas)==1` checkpoint/trim, read-only quorum probes keeping unreachable ISR voters cold/fail-closed, and direct follower/leader trim under pass budgets and `WriteFence` yield); hot tails use recovered HW, cold tails use durable checkpoint HW, rechecking authority and retention. When `ChannelRetention.MaxAge > 0`, the bounded retention loop also runs leader-only expired-prefix scans and commits monotonic Slot `RetentionThroughSeq` boundaries clamped to `HW` and `MinISRMatchOffset`, keeping physical disk deletion explicitly gated by `PhysicalGCEnabled` (emitting `pkg.cluster.channel_retention.physical_gc_disabled` on startup when disabled).
5. `LocalControlSnapshot` exposes the latest Node-applied control state;
   older revisions are ignored before maintenance, placement or task side effects.
   Equal revisions refresh leadership/health; watch events read current state.
   Reconciled routes, Slot readiness and health publish before initial task setup.
   After startup, one coalesced wake drives the existing serialized executor over
   fresh Controller state. Task writes cannot block snapshot publication/readiness;
   Stop joins that owner. Revision-fenced management and repair may use
   `LocalControllerSnapshot` for fresh Controller state before task reconciliation.
6. Controller-backed management mutations, including Slot leader-transfer task
   creation, preserve semantic CAS errors and task identity through typed RPC;
   task-result RPC carries executor progress and terminal observations.
7. [Presence generations](node_presence_generation.go) use bounded control RPC108; Get/Capabilities retain caller cancellation, while admitted Ensure/Claim stay detached. Unknown requests never acquire read policy. Format-2 roster high water newer than M closes published gates even after membership ABA; a missing stamp cannot publish a fresh committed cut.
   app binds protocol/boot before advertisement and capability-proved G/M commits; self proof checks configured membership advertisement, which may differ from the listener.
   Actual Slot F surrounds claims; per-HashSlot retirement closes the proven old G before submit; failed/stale publication cannot reopen it. Fresh Get publishes same-cut G/M; hot checks stay local;
   rejections keep their sentinels plus a closed `controller.PresenceRejectReason`, carried over RPC108 as `not_ready:<reason>` (older peers read plain not-ready). RPC110 answers the Channel replication capability (protocol 2: authority promises); the Controller leader paces one-way activation from 1s doubling to 30s and stops once active. The applied snapshot latches activation into one atomic flag that Channel replication reads per append.
## Invariants and Failure Semantics
- `pkg/dataformat` owns immutable format/creator metadata; nonempty unregistered
  directories and corrupt or unsupported markers fail before storage opens.
- Offline generation seals reject incomplete imports and mismatched bootstrap
  configuration before native startup.
- Event sequence reads route to the Slot leader and include durable projections.
- Routed observations carry `(HashSlot, SlotID, LeaderNodeID, LeaderTerm,
  ConfigEpoch)` plus diagnostic revision. Receiver-local `AuthorityEpoch` guards
  observed topology ABA during one fresh SEND read; revision-only updates retain
  it. Route and epoch share one publication; local epochs never replace committed G. Control `HashSlots.Revision` (`HashSlotTableVersion`) advances only on actual hash-slot table changes (including voter A→B→A transitions via Controller FSM sequence), never on unrelated Controller revisions.
- Scalar Slot mapping reads the current foreground table without copying
  placement peers or looking up an unused diagnostic epoch; lifecycle,
  missing-mapping and observed-Leader checks remain the same as full routing.
- Desired ownership never substitutes for an observed leader. Client/server Will idempotency lookups return local candidates, never committed proof.
  Missing, stale, incomplete, duplicate or mismatched authority evidence fails readiness or the foreground operation closed.
- Slot Raft defaults to a 50 ms local tick, two-tick heartbeat, and 40-tick
  election floor. Heartbeats run every 100 ms and elections start after at
  least two seconds, while proposal replication remains event-driven.
- Write readiness validates every routed Slot's live leader/term and Channel
  placement on each call. Concurrent noop proposal batches coalesce per node;
  successful write proof is reusable for at most two seconds from proposal start
  under unchanged mapping, replicas, config, leaders/terms and local ABA epochs;
  unrelated logical revisions do not revoke proof. Incomplete publication,
  maintenance, restart and observed readiness failures invalidate proof. Reuse does not renew the proof window or the Channel data-plane lease; Propose-only overrides
  without live Slot status evidence always perform their writes.
- When healthy readiness cannot be published, the data-plane lease expires; local Channel leaders reject new writes without discarding admitted work.
- Slot and Channel metadata are authoritative at their current owners. Caches, hints, codecs and local replicas cannot roll back newer generations or drive migration from stale state.
  The Channel append cache retains reloadable floors under a 32,768-entry and 16 MiB accounting bound. Authority reads and runtime applies pin their exact Channel across publication. Idle floors are evicted in least-recent-use order. A missing floor after eviction is rebuilt from authority, and delayed results cannot cross a newer invalidated floor. A reloadable row that individually exceeds the budget retains its payload outside the byte accounting only while pinned and requires a fresh read on the next miss. Slot embeddings opt in to wide identity eviction only after all eligible Slot owners can serve it. Sources or identities outside the supported fresh Slot read keep their existing floors and are outside this accounting bound. Matching replica and ISR rosters share one array.
- Runtime-meta creation uses one supervised owner per logical Slot: duplicate
  identities coalesce, unique work is bounded and canonical-sorted, placement
  comes from one current revision; every create rereads committed versions, including
  wholly successful batches. First group SENDs and their followers share the hot
  latency domain, so collection is capped at 20 ms. Uncertain proposals retry only authoritatively missing rows.
- Ordinary UID membership upserts coalesce one immutable route publication into physical-Slot proposals with 128-row/256-KiB/64-KiB-UID limits and at most eight supervised workers. `EnsureUsersAndUpsertDevices` resolves one route publication, skips locally present UIDs, and interleaves existing `CreateUser`/`UpsertDevice` FSM commands across physical Slots with up to 256 supervised workers so Multi-Raft coalesces concurrent per-Slot writes while returning exact persisted counts on cancellation or error. Byte-heavy groups split before submission; admitted work joins after cancellation. Concurrent person-directory `Admit` (<=64/512 KiB), `EnsureUserChannelMembership` (<=128/256 KiB), and `Complete` (<=128/256 KiB) proposals targeting the same busy physical Slot coalesce key-disjoint FIFO waves in `personDirectorySlotCoalescer` at the authoritative Slot leader (`defaultSlotProposer.leaderCoalescer`, single in-flight wave per `(kind, slotID, class)` via zero-extra-goroutine leader handoff, merging concurrent local and `ForwardHandler` RPC proposals while skipping redundant origin serialization to avoid double-hop queueing and preserving exact `metaCreateObserver` accounting and `ProposalClass` isolation; `0 ms` zero-decode idle fast path, atomic per-caller isolation fallback on logical FSM rollback without amplifying backpressure/throttling errors, drained in `Node.Stop`). Directory-ready cannot hide missing UID membership or append runtime metadata. Person-directory preparation RPC 109 routes cold tasks to their source leaders through origin per-target `personPrepareCoalescer` (capping origin prepare concurrency at 2 per target node with 0 ms fast path and coalescing waiting burst callers into deduplicated FIFO waves up to 64 items/240 KiB, drained in `Node.Stop`; local-node preparation invokes the registered receiver directly without JSON round-trips while sharing the exact same 32-retained / 8-execution receiver gates and four-second queue/execution budget), accepts at most 64 identities/256 KiB, uses four origin workers per wave, and dispatches exact durable tasks to the app projector. After projection, preparation queries one direct non-cohort batched fresh authoritative Ready/runtime snapshot (`readSendPermissionMetadataBatchDirect`) first and falls back to `ResolveChannelAppendAuthority` plus a single direct batched re-read only for legacy Ready rows lacking runtime metadata; route changes and older peers fail retryably before append. No task tail is recaptured while Pending. Periodic scans still recover lost work.
- Direct person preparation batches already-completed task generation probes into one storage snapshot read, bypassing a possibly older Channel cache row after task deletion. This preliminary observation never substitutes for the final fresh Slot Ready/runtime proof.
- Lifecycle, fanout, retries, scans, repairs, tasks and diagnostics stay bounded.
  Repair scans rotate Slots with row cursors under tick/task budgets. Slot
  leadership loss drops its cursor; newly unavailable nodes restart owned Slot
  scans, while unchanged health retains progress. Migration ticks have a five-second
  deadline and up to eight durable steps per automatic failover. Task cursors
  advance one candidate at a time, rechecking Slot ownership; a timed-out task
  cannot skip other unstarted candidates in a larger configured tick budget.
  Fresh durable progress permits continuation; stalled work yields immediately.
- Maintenance closes business admission before storage replacement and keeps
  only explicitly allowed restore RPC available. Backup and restore retain
  cluster routing and exact authority fences.
- Node RPC negotiates budget/cancel via reserved wire-v1 service (unsupported peers retain v1); client completion decides timeouts via one request-owned original deadline, while started mutations execute independently under 30s defaults (1m ops MCP, 5m probes, 48h backup/restore). Ready frames batch without coalescing delay; `serviceShardKey` isolates Raft (slot 0), bulk pulls (slot 1), control/propose (slot 2), hot foreground RPCs including `RPCDeliveryPushBatch`, `RPCChannelQuorumExchangeCompact` (116), and `RPCNodeSendPermissionsBinary` (117) (slot 3, with `RecycleExecContext`, rolling-upgrade fallback to legacy `RPCChannelQuorumExchange`/`RPCNodeSendPermissions` on `ErrServiceNotFound` with 30s cooldown), and large admin/backup/history streams (slots 4–15).
- Non-activating persisted thread summary reads query each thread Slot leader under restore admission without loading runtime actors.
- Default-off RPC phase tracing negotiates a connection-generation token before setting a sampled RequestID bit. Trusted registration may classify a fixed operation scalar only for admitted server observations before enqueue; transport retains opaque declarations without business decoding or execution/cancellation changes, and missing observations remain unknown.
  Both endpoints retain bounded local intervals through the existing observer drain. Selected bound server declarations may retain 16 atomic dispatch points with explicit unknowns and a separate planned queue deadline; concurrent points are not totally ordered. The same runtime enablement controls optional Slot barrier subphases; no separate operator setting or global switch changes the unsampled Ready path.
  Explicit unsupported peers keep original business frames; other negotiation failures stop dispatch.
  Observation values never transfer caller cancellation to started mutations. A separate local append observer times actual metadata resolve/apply and the enclosing runtime append, including its nested reserve/submit/future phases; shared owners retain aligned outcomes, remote forwarding invents no local work, and no observer is added to the wire.
- Routed committed and persisted history and conversation heads hydrate latest payload replacements through Slot authority. Explicit original committed reads omit edits but retain Leader/HW/retention fences for retry proof. Cross-channel chunks preserve batching above 200 recents and group multi-chunk rows by `(leader, slot)` to avoid duplicate Slot barriers across chunks; replacement growth respects page budgets and continuation. Matching skips empty pages, scans at most eight updates directly, and indexes larger pages without copying payload-bearing structs. The request-scoped Slot ReadIndex/apply barrier (`ReadSlotBarrier` / batched `ReadSlotBarriers`) is separate from readiness proof reuse; `networkSlotTransport` encodes `WKSRB1` frames into pooled `RPCRequestBuffer` slabs (`SendOwnedBuffer`) and `slotRaftBatchHandler` decodes scalar/Context messages via a fast wire path (`decodeSlotRaftBatchBorrowedInto`, borrowing `Context` slices on inline heartbeats via `Runtime.StepBatchBorrowed` and cloning `Context` on any queued, traced, or non-owning fallback, with `raftpb.Message.Unmarshal` fallback for entry/snapshot frames). Serving edit proposals check the restore content epoch, including forwarded commands. Local log/backup reads remain immutable. Read-only node-batched Slot RPCs 111–113 coalesce same-leader Slot reads with caller cancellation and rolling-upgrade fallback to per-Slot RPCs on `ErrServiceNotFound`; synchronous read layers reuse request-scoped `readpool` typed slices, pooled transport request/response buffers (`RPCRequestBuffer`/`RPCResponseBuffer`), and deadline-preserving bounded timeouts without changing wire or cluster semantics.
Aggregate MQTT capacity uses one hash-Slot escrow row and immutable Controller storage rosters, including joining/leaving data nodes. Startup debt must be registered on every required node before growth. Each write-readiness probe registers its node's reconstructed debt under nonwaiting restore/apply ownership before product admission, independently of free capacity or other nodes' completion. The existing periodic health owner reports health first, then maintains/refunds capacity with a separate bounded context and nonwaiting restore/apply ownership; no per-Channel task is added.
- Send-permission routing seals bounded concurrent caller batches before one immutable authority publication and node-batched Slot queries. Every group holds admission through a fresh Slot barrier, pinned snapshot and final authority check. Stop/rollback joins transport owners before ingress batches and metadata/storage; business evaluation stays in the usecase. `node_agent_group.go` exposes Slot-routed atomic AgentGroup (12) mutations and authoritative single-page/paginated reads (`RPCSlotAgentGroupRead`), and `node_message_event_stream_cache.go` propagates `Mutated` and terminal `LastEventID` for `stream.finish`.
## Read First
- [Public API](api.go), [Node ownership](node.go), [Lifecycle](node_lifecycle.go), [Routing](routing/router.go), [Channels](channels/service.go)
## Update Triggers
Update for lifecycle, readiness, ownership, route/authority, typed RPC or maintenance/backup changes.
