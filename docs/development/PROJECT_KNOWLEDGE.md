# Project Knowledge

- Channel append route floors must remain protected across authority reads and
  runtime apply, including capacity eviction. Recoverable floors share an idle
  LRU with entry and owned-byte bounds. After eviction, a missing floor must be
  re-established from Slot authority before accepting route metadata. A wide
  identity can be evicted only with matching support on all possible Slot
  owners. Individually oversized reloadable rows keep their exact floor only
  while callers hold it. Test
  growth across successive identity cohorts and deliberately delay an older read
  past invalidation and capacity pressure.

- Recovery probe batching must survive the storage adapter: 64 admitted fresh
  authority promises previously caused 64 synchronous WAL commits. The public
  real-storage regression now requires at most four, including engine overhead,
  and observes one after coalescing, with reopen and stale-authority checks.
  Promise rows remain outside the log, with the same append locks and durable
  publication. A lower duplicate rejected only by a staged higher promise shares
  that commit's failure; only an already durable higher promise independently
  justifies stale authority. Real cancellation coverage checks this against the
  public durable state. This removes measured write amplification; it does not by itself
  establish original-scale timeout recovery or isolate all storage latency.

- Channel metadata application holds ownership by exact Channel identity through
  runtime application and authoritative cache publication. The 256 management
  shards protect only active ownership, never recovery or runtime I/O. Same-key
  request waiters retain their deadlines; migration still yields on contention.
  Completed ownership removes its key and empty map, leaving no idle registry.
  The public controlled-return regression proves cross-Channel isolation, not
  original-scale latency acceptance or the cause of every observed timeout.

- Person-directory source admission retains a 32-item low-load target, 1 ms
  collection, eight physical calls and 4096 mutation/waiter credits. An owner
  that actually waited may coalesce only already-ready batches into the existing
  128-item physical bound. Work transfers under queue ownership; the executor
  joins actual durable work even after original waiting owners retire. Controlled
  public evidence verifies 128 queued results in one available turn versus 32,
  with 137 actual fresh fences, not an original-scale performance pass.

- Slot async apply can share one BatchStateMachine call across at most four
  already-queued ordinary Ready records of the same generation and term. This
  adds no collection delay or admission capacity. Each original prepaid lease,
  response and Future remains owned until durable apply or terminal cleanup;
  snapshots, configuration changes, gaps and unsupported FSMs remain separate.
  The public disk-backed regression confirms `[1, 1, 1]` durable calls become
  `[1, 2]` for a frozen three-command case; this is not an original-scale pass.

- Breaking changes and upgrades require the user's explicit prior approval for
  their disclosed compatibility impact and migration/backup/rollback plan; see
  [AGENTS.md](../../AGENTS.md), “Breaking Changes and Upgrades”. General task
  authorization does not approve an undisclosed compatibility break.

- The operator temporarily suspended `channel-append` in the three-node hosted-runner
  performance matrix pending a controlled performance environment. Mixed SEND, TCP
  SENDACK, correctness/race and nightly lifecycle checks remain enabled. Existing
  failures remain failures; absence of this check is not performance qualification.
  Baseline reuse still requires all three original seams, so suspended runs cannot
  establish a new full baseline. Restore the matrix entry and its static contract
  together when re-enabling channel-append.

- Channel quorum retry receipt maps grow on actual use instead of reserving the
  configured command allowance for every installed empty Channel. The logical
  retention limit, oldest-command eviction and durable retry lookup are unchanged.
  The public sparse-resident integration test compares 10,000 live empty Channels
  with allowances 1 and 64 in both orders under a fixed 8 MiB excess-heap budget;
  it samples before Release and joins cleanup. This resource regression proves
  unused-capacity overhead only, not a live workload's complete heap attribution.

- A committed quorum retry retains its verified manifest and rebuilds the original
  receipt under the installed authority. The pending durability round owns its
  payload until a definite outcome. The append-route cache also packs exact
  floors without dropping the latest route on runtime eviction. Non-reloadable
  floor counts still follow distinct identities. A discarded floor requires a
  replacement authority proof.
- Only person recipient hints populate the append metadata cache. A
  32,768-entry LRU and 4 MiB identity-byte limit protect its recency and ownership;
  group batches still read mutable metadata from the authority. Restore drops
  old entries and advances the fill generation. Sparse idempotency filters hold
  up to eight committed hash pairs before promoting into their existing Bloom
  layers. Sharded mailboxes clear borrowed item references on handler exit,
  including failure and panic, while keeping their reusable batch arrays.
- Diagnostic key and range indexes clear evicted FIFO slots before slicing
  forward. Live slices can retain the whole allocation, including an evicted
  key's string backing. The Record/Query regression checks both heap release
  and lookup of the most recent events.

Lifecycle metrics preserve optional block-cache and memtable-reservation byte
gauges in fixed channel_log/meta/raft order. Missing, duplicate or invalid optional
values stay unknown and never weaken original required metrics. Only successful,
complete existing GC observation rounds may emit storage-memory diagnostics:
16 lines, each at most4KiB, independently of the 64 failure-line budget. No extra
HTTP/GC requests, timers, profiles or gate changes are introduced. Gauge producer
age, evicted reader pins, flushable-batch backing and total heap attribution remain
unknown; configured cache capacity and these gauges are not RSS or process limits.

Full Presence recovery failures retain one immutable closed step/kind receipt
with step elapsed time and the remaining original context budget at entry.
Parallel Begin freezes its first actual error before joining late owner cuts;
normalization keeps the historical not-ready family and the original receipt.
The shared formatter adds four scalar fields to existing activation failure
logs without new events, identities, retries or deadline resets. Successful
steps retain no failure receipt. Generic old provider-phase logs cannot be used
to reconstruct missing Full substep evidence or establish a physical cause.

The diagnostics Store ring is the sole owner of retained Event values. Its ID
index stores ring slots and validates each slot's exact event ID under the
existing lock before lookup, so overwritten IDs cannot resolve a replacement
event. Public Record/Query memory regression covers a 50,000-event ring through
150,000 writes with an 8 MiB additional retained-heap budget after construction
and index warm-up. This removes duplicate Event retention; it does not establish
that all long-run heap growth is a leak or remove bounded storage-cache warm-up.

Lifecycle grant tick failures retain one failure-only record of the actual
rejected guard, closed predicate, prior-tick presence and signed age/interval.
Observed flags distinguish missing clocks from measured zero; capacity phase-end
rejection is not cadence attribution. The CLI exports one bounded sanitized line
without raw times or identities and preserves its original summary and exit.
Capture reuses existing clock values; the 10ms cadence tolerance, 1.25s age and
coverage budgets, grants, latency gates and joined cleanup remain unchanged.
These observations distinguish clock-boundary hypotheses, not CPU, network or
product causes; historical missing evidence is never reconstructed.

Chat-lifecycle worker protocol v16 records fixed exact hot-SENDACK threshold
counters using the same ACK duration as its unchanged sixteen-bucket histogram.
This supports configured limits such as 600ms without interpolating the
400ms/1s bucket. Native verdicts and passive logs share checked aggregation;
wrong limits, sample-count mismatch, regression and overflow fail closed.
Legacy 400ms evidence may use its exact histogram boundary; absent 600ms
counters cannot qualify. Report v8 and timeout/correctness gates stay unchanged.
No extra clock, RPC or retained message history is introduced.

Chat-lifecycle fixed group rosters align their member stride with the worker
count. Otherwise a 2,000-group/three-worker catalog needs member ordinal three
before a group owner sees a second member: reducing online users from 10,000 to
5,000 then strands sampled group work until its unchanged eligibility deadline.
The aligned layout retains group sizes, traffic shares, UID ownership and bounded
O(1) membership reconstruction; padding residues are not group members. Fresh
runs prepare the resulting roster. Old runs and their evidence retain their
original source/layout and are never resumed or relabeled.
Driver ownership does not choose a group's product gateway: each member retains
the original catalog-ordinal gateway projection, avoiding same-node fanout after
roster alignment. The copied endpoint pool is fixed per generation; route
selection is O(1) before the existing token upsert, with no added RPC or history.

Lifecycle bootstrap retains its global 100-login/s clock and bounded Starting
sessions. The production three-worker composition admits four full HTTP syncs
per generation (twelve total), including all pages and existing endpoint
fallback, below one node's sixteen active list requests. Waiting remains inside
the original caller context and native sync latency. No extra goroutine, retry,
history or product admission change is introduced; cancellation never dispatches
a queued sync after its permit becomes available. This does not prove the exact
unrecorded cause of historical CI sync failures.

Tests disable Top history with `WK_TOP_API_ENABLE=false` while retaining
`WK_METRICS_ENABLE=true`. In this mode the hidden sampler refreshes resource and
storage gauges without allocating a Top ring, collecting cluster snapshots or
running Top history alerts. This test policy does not relabel earlier runs or
change their latency/correctness gates; enabled Top keeps its existing history.

Transport observation flushes reuse one drain-owned event batch rather than
allocating a new slice every tick. The existing finite aggregate-key population
bounds its growth; delivery clears references, while duration samples remain
detached for observers that retain them. Counters arriving during a slow callback
stay in their shards and Stop joins their final delivery. This reduces one measured
allocation source; it does not establish full-workload heap or RSS attribution.

`BoundedBatchPool` sizes a new backing array from ready queue depth rather than
the maximum batch size. This depth is an allocation hint, not an admission or
batch limit: late arrivals may still grow the batch during collection and
executor retry. Sparse allocation benchmarks do not certify end-to-end
throughput or explain every timeout in a shared-host diagnostic run.

WKProto tooling-client pumps reuse transport storage only after synchronous
write completion or decoded payload detachment. Writer compaction clears old
request references; reader compaction returns small suffixes to the configured
read base instead of retaining a large frame's peak allocation. Decoded payloads
and pending-message ownership remain independent of these reusable buffers.
The reader fills a single owned buffer directly, growing only for a full
incomplete frame. Chat-lifecycle sessions use an 8KiB initial buffer rather than
two 64KiB buffers per connection. Memory-allocation regressions and connected
factory tests retain fragmented-frame, EOF and payload-ownership controls;
their heap deltas do not certify full-workload RSS or performance acceptance.

Mixed-SEND boundary evidence retains fixed permission stage/result, admission
ownership and SENDACK metric families, within the existing 4MiB artifact cap.
Warmup failures include at most 32 synthetic client sequences. These boundary
reads add no per-SEND work or retry; a route-not-ready label alone cannot prove
admission pressure, leader movement or a persistence cause.
Counter-enabled mixed benchmarks also retain up to 32 existing gateway failure
logs as synthetic sequences and closed error-chain categories, in a separate
64KiB sidecar. Their logger stays debug-disabled and discards identity/error text;
absence of a captured log is not proof of SEND success. Slot read-barrier result
histograms separate unavailable read causes at the same boundary, while original
pre-append stage semantics remain unchanged for failed directory admission.

Chat-lifecycle report v8 / threshold contract v2 separates `local_diagnostic`,
`rehearsal`, and `formal_protocol` scope. A formal-protocol report still requires
same-source/run/Lease external Linux hardware, independent-host and disk proof;
configuration names cannot certify the environment. Mac pressure diagnostics do
not qualify the four-host cloud target. Preserve historical `operator_stop` and
incomplete evidence without relabeling them under the new contract. The 400ms
contract has historical calibration, not a hardware-independent promise; see the
[gate reassessment](../reports/2026-10-25-performance-gate-applicability.md).
Latency warmup is ten minutes; formal/rehearsal resource warmup stays two hours.
The first valid cumulative cut is a baseline. Positive latency qualification
requires a rolling ten-minute interval, at least 1,000 hot/cold/full-sync attempt
samples each, and a final cut no older than five seconds. This sample floor
resolves the p99.9 rank, not statistical confidence. Deltas count at their end
cut; gaps exceeding ten minutes reset positive qualification. Resource-only
observations cannot refresh it. Numerical limits, the five-minute sustained
breach rule and correctness gates are unchanged; short local diagnostics may
run with insufficient evidence, but elapsed rehearsal time alone cannot pass.
Qualification persists baseline/start/end elapsed positions from one monotonic
process clock; duration, order and freshness use those positions. Serialized
wall timestamps are audit fields, not a reconstructed qualification clock.
Current P99 result and capacity consumers require v8/v2 or v12/v6 with the
matching original-attempt policy. Missing offsets still fail validation.
Historical v7 reports remain available for diagnosis.

Lifecycle benchmark session expiry and generation stop fence new RECV work
before closing transport. An already admitted RECVACK keeps the existing write
deadline so planned cancellation cannot turn it into worker harness code 17.
Real RECVACK cancellations, write deadlines, and disconnect errors retain their
existing evidence classifications.

Lifecycle driver `SDKAdmission` includes the entire `SessionPool.TrySend`,
including its online-table read lock. Engine step-lock and owner-queue wait
metrics do not measure that lock. Optional static runtime trace regions split
`pool_lookup` from `client_try_send` on the same goroutine; they retain no UID.
Runtime Running intervals are wall state, not measured CPU. A partial or evicted
trace cannot explain a historical stall. Snapshot table capture runs on the
same Engine owner as SEND; client queue probes run outside that owner and can
contend with client admission. ACK drains may independently acquire pool locks.

Lifecycle runtime probes are asynchronous node-local reads, not snapshots at a
ticker instant. Each batch retains only its client request start/end interval,
after concurrency admission, against the existing clock. An all-missing result
wholly before `QuietNotBefore` still fails `premature_absence`; one wholly inside
the original quiet window may qualify. A read crossing either quiet boundary
cannot qualify and must obtain fresh evidence without extending any deadline.
Its absence fact still detects an unapproved reload. Batch timing stays bound
to its own candidates and proof updates remain atomic across all three nodes.
Reheat approval uses a fresh request cut; the worker checks its actual admission
before the due time, so a timely successful approval is not invalidated solely
by a late control response. A constructed clock-race reproduction does not
establish the cause of an older cloud failure lacking candidate/time evidence.

`RetryAttempts` counts registered retry attempts, not distinct retried messages.
Explicit product first-attempt failures still subtract driver-local admission
failures. Worker protocol v11 adds known-deadline registrations, resolved first
results, and confirmed observed-late timeouts, with
`timeouts <= resolved <= deadlines <= first_attempts`. Only the original
attempt's first clocked transport ACK/error resolves deadline evidence. Local
admission errors are excluded from confirmed timeouts; missing responses,
invalid clocks, cancellation and receipt expiry leave unknown coverage.
Always expose `deadlines - resolved`; zero confirmed timeouts with a coverage
gap does not prove all first attempts met their deadline. Retry counts and
explicit failures cannot substitute for or be summed with this lower bound.
No new timeout-rate gate is introduced. Fixed attempt slots and bounded late
receipts retain evidence without an unbounded message history.
The lifecycle hot attempt wait is configured independently as
`thresholds.latency.hot_attempt_timeout`: current Formal runs use two seconds
for each hot attempt, including retries. Cold attempts retain their five-second
wait. Hot P99 remains 400ms and P999 remains 1s; first-attempt timeout counts and
latency breaches therefore describe different boundaries. Legacy zero/missing
budget inherits its original P999 only for diagnosis or custom non-formal profiles;
it cannot select a current Formal run. Reports retain the explicit budget and
configuration digest, and archived one-second results keep their original meaning.
Worker protocol v12 adds closed under-delivery emitter codes 37–46 without
changing the five evidence-example fields, original numeric units, 100ms dispatch
or five-minute eligibility semantics. Historical code 27 has unknown emitter;
new branch evidence still cannot prove a scheduler pause or server-pressure cause.
Worker-evidence v2 carries the appended vocabulary; terminal readers retain v1's
original 1–36 range. Full snapshot/status capture is bounded at 256 KiB and
three-worker terminal evidence at 1 MiB. The earlier 8/16 KiB local capture caps
could reject legal retained samples; that collection defect alone does not
explain an engine under-delivery event. Threshold v2 remains unchanged; current
reports use v8 to retain the native rolling latency gate independently.
Worker protocol v13 / worker-evidence v3 appends CONNECT codes 47–53: their Value
is a closed kind (0 unknown, 1–10 fixed kinds), except rejection's recognized
protocol reason (0 unknown). Legacy code 30 and all previous units stay unchanged;
readers retain v1/v2 vocabularies. Handshake fingerprints hash actual public
ClientKey plus ClientTimestamp; fresh benchmark clients distinguish attempts,
while generic same-packet duplicates remain ambiguous. Anonymous owner-route
digests and terminal RPC references link failure evidence without raw identities
or an invented first-caller parent for shared physical recovery.
Direct transport ACK verification can precede its Engine-owner callback. Retry
registration and owner terminal decisions must therefore share the Verifier
send lock with completion. Only its retained exact registered positive ACK may
be reconciled through the existing owner ACK settlement; missing pending state
or an invalid receipt cannot skip a failure. The eventual queued ACK must not
repeat verification, latency counts, correlations or lease release.
Strict Verifier terminal recording returns a direct product TerminalSend
VerificationError after mutation. Stop cleanup must consume exactly that result
before release; unknown, wrapped or generator errors remain harness failures.
This distinction cannot erase a product failure observed before Stop.

The lifecycle Engine retains one generation-owned advance across slices of
32 total work items and frozen FIFO prefixes of at most 32 commands. Its time
cut and total maxWork budget remain fixed; SEND-based Gosched accounting is
independent. Snapshots may observe partial logical progress. A time transaction
releases stepMu only after caller postprocessing and its accepted logical job
both finish. Job registration shares the lifecycle admission fence; Stop joins
these jobs before closing the dispatcher. An ordinary inter-slice owner barrier
does not prove a logical job has joined.

`WK_CHAT_LIFECYCLE_DRIVER_ADMISSION_DIAGNOSTICS=1` requires the explicit driver
diagnostic opt-in and retains at most16 anonymous SDK-start/code38 prefixes per
generation. Queue-offer to executor pickup, pickup to command offer, and offer
to owner handling use a separate monotonic probe; they are not CPU, pure queue
time, or additive parts of the native due/fresh clock. Unknown clocks remain
unknown. The final sidecar keeps its64KiB cap and existing owner/yield evidence;
enabled diagnostics require same-source v15 peers.

Channel append eligibility partitions must preserve input cardinality and order
with disjoint active/inactive ownership. A nil active slice cannot indicate
whether filtering has begun: a leading invalid item leaves an empty prefix.
Only the first invalid item copies the preceding valid prefix; items rejected
at eligibility cannot re-enter Appender or post-commit effects. Future/reservation deduplication
and a clamped writer-state counter do not prove aggregate ownership is balanced.

Presence activation errors expose fixed phases while preserving `errors.Is/As`,
RPC status, rollback and retries. Remote RPC status does not carry source phase;
registration/commit authority logs therefore emit a closed phase and numeric
fence target without raw errors, UID/session identities or tokens. Endpoint
lookups do not emit this event. A generic benchmark CONNECT failure alone cannot
distinguish rejected CONNACK from EOF; correlate preserved server auth evidence.
Recovery's first Directory read and missing-proof query are separate reads.
Concurrent installation can make the latter empty: reread the same exact target
and preserve its error/cancellation rather than returning the stale first error
or treating an empty set as successful offline proof. Only groups with joined
flights may have outcomes replaced after work admission/completion; a cold
sibling cannot retry or overwrite another group's failed readback. Fixed
recovery admission/provider/validation/install/readback phases preserve existing
error-family normalization, wire status, caller deadlines and admission bounds.

Presence reconstruction shares a two-second cooperative admission/owner-read
deadline, with at most one second per owner across every page and legacy fallback.
The original parent can expire earlier and remains authoritative for final
membership/fence validation. A spent read-chain budget is never stale-owner
absence proof; only calls already covered by every owner can retain their result.
All irreversibly failed original calls stop later owner reads without a retry.
Cancellation does not reclaim result credits or join ownership before the actual
reader returns. These internal policies do not change CONNECT's configured
activation deadline or chat-lifecycle correctness/latency gates; they do not
establish Linux capacity or explain a cloud scheduler stall.

Legacy presence recovery reads Controller-local snapshots and owner-local
online indexes. Full mode commits rare G/M claims through Controller Raft and
checks actual Slot authority; warm lookups and touch forwarding use published
local gates and add no per-SEND Controller transaction.
Its owner-call interval includes encoding, RPC and decoding unless separate
evidence proves a narrower phase. Shared recovery execution has no single
caller trace parent; a provider failure's physical-round timing cannot be
reported as the caller's exclusive delay.
Direct local Register/Commit can bypass node RPC rejection logs. The existing
gateway activation-error wrapper projects the same immutable provider evidence
through an optional data-only capability into its original auth-failure log.
Both adapters share one formatter; plain remote status carries no such evidence.
Gateway accepts at most 32 extra fields and omits larger groups whole. This does
not add a second event, alter the error chain, or turn unknown stages into zero.

Node RPC services retain independent FIFO/concurrency budgets; shared executor
capacity is derived from their sum. The transport label `presence owner action`
names the whole owner service, including action opcode 7 and reads 9/10/11.
Its timeout total cannot identify which opcode failed. Service-wait histograms
are observed at handler entry and omit requests canceled while queued; a low
mean cannot rule out queue residence for those missing requests.

Remote presence-owner service 14 uses one fixed connection slot per peer:
default key 17 modulo the default pool of 16 selects slot 1. A 16-connection
pool does not spread that service across all connections. Pull/PullBatch also
select slot 1, but default native quorum replication uses service 86/key 89,
slot 9; its nonnil QuorumLog disables the ordinary follower-pull loop. Static
collision is not evidence that Pull traffic caused a production timeout.
A controlled real-TCP response-reader gate can time out a same-connection owner
while another slot succeeds; a held separate-service handler alone did not.
This does not establish the actual R14/R16 cause or reproduce R14's opposite-
direction 188ms request-full-frame gap. See the archived, manually reproducible
[frame observation](../reports/2026-10-27-rpc-frame-observation.md).

`service_queue` begins immediately before Enqueue, after TrackInbound. It can
include admission locking, FIFO/service-token wait, executor handoff, worker
bookkeeping and cancellation processing. Ending without a handler span does not
prove the request occupied the FIFO throughout or exhausted the service limit.
The queue watcher stops at dequeue; later pump/worker checks still reject expired
work. A caller deadline requests cancellation rather than forcing the diagnostic
span to end at that instant. Correlate exact physical RPCs and executed subphases;
sparse zero gauges and unrelated authentication timestamps are insufficient.

RPC completion uses one request-owned candidate/result and send-success gate.
The reader finishes copying/decoding before committing deadline eligibility;
an already committed timely candidate survives a delayed caller, while Send
failure retains its original precedence. Genuine expiry, explicit cancellation,
remote errors and connection shutdown remain separate outcomes. The pending
index retains copy-in-progress ownership and removes only the matching owner;
shutdown fences registration, then settles detached owners outside index locks.
Normalize deadline arithmetic to a local monotonic reference without renewing
the caller's budget. No new per-request goroutine or timer is required.
The receive `Notified` boundary now denotes candidate commit rather than the
old pre-buffered-channel-send point; earlier trace samples keep their original
meaning. Local completed receipt is not proof of remote business success.
This consistency contract does not establish the cause of an unsampled provider
failure or renew an enclosing decode/usecase budget.
Allocation counts alone do not describe the owner's byte cost; account for
notification storage and allocator classes on unsampled paths. The
[assessment](../reports/2026-10-25-v3-gate-v2-readiness.md) retains the measured
fixture costs separately from throughput and capacity claims.

Bound, declared server RPC observations may add one fixed 16-point dispatch
sidecar outside the 32-span budget. Its mask distinguishes measured zero from
unknown; offsets share that server Trace's monotonic origin. Concurrent enqueue,
worker and expiry owners form a partial order, not a timeline sorted by point
index. Finish freezes detached values and late points remain unknown. The planned
effective queue deadline is separate, can precede the origin or exceed a healthy
sample's duration, and is not an observed wait. A handler terminal path means
dispatcher exit into the handler, not business success. Nil/unbound/client,
unselected and unknown-operation paths do not allocate a dispatch recorder.
The nullable pointer still enlarges unsampled request owners; struct growth is
not its allocator-class cost. Measured fixture results belong in the linked
assessment, not a throughput or RSS guarantee.

For the pinned Go 1.25.11 execution-trace profiles, scheduler samples use the
entering event's `Event.Stack`. For unblock/create entries this is the waker or
creator's stack, not necessarily the delayed goroutine's; initial status-stack
events can instead carry the target's stack. The pinned `cmd/trace/pprof.go`
filters stackless transitions before updating its state map, including normal `GoStart` exits
from runnable. Skipping an exit can leave an interval open until a later
stack-bearing transition; exported weights are not exact contiguous waits.
The pinned `cmd/trace/main.go` can export a usable prefix after a later parse
error, so `trace -pprof` exit 0 does not certify a clean parse to EOF. Exact state
analysis must process all target-goroutine transitions, require reader EOF, and
report trace-edge censoring and continuity errors. These are Go 1.25.11 source
semantics, not a claim about other Go versions. Multi-goroutine wait totals are
neither CPU time nor a physical capture duration; idle network and worker waits
do not prove RPC saturation. Preserve original profile outputs and verdicts.

Selected server RPC samples may retain a trusted registration's fixed uint8
operation declaration before service enqueue, including queue cancellation or
business admission rejection. This header-only classification is not full-body
validation and never changes request cancellation or admission. Zero/absent is
unknown. Unselected, recorder-dropped and unregistered-service paths do not call
the classifier. A client sample has no independent operation declaration; only
its exact connection-generation TraceID/service pair may inherit the matched
server declaration during analysis. SID14 declarations are restricted to
7/9/10/11. The optional callback borrows bytes without retaining them and must be
bounded, nonblocking and concurrency-safe. No operation metric label is added.

Storage wait metric names require source interpretation. RuntimePressure's
`message_commit` queue-wait observation currently includes the whole Submit,
not pure coordinator queue residence. Native quorum `store_append_wait` includes
local/peer completion and reactor publication. Physical batch commit, native WAL
fsync and independently sampled replication stages have different populations;
their means cannot be subtracted or added as one request's critical path.
Commit request `Partition` selects a shard; it is not a complete write set.
Message batches can span Channels while naming only the first, and checkpoint
partitions add a suffix. It cannot prove that two physical groups are independent.
Recovery-seal sequence/epoch publication and ambiguous-error fencing currently
join synchronous Commit; asynchronous durability needs an explicit design rather
than simply releasing that lock early. Pebble v2.1.4 marks ApplyNoSyncWait as
experimental; it is not an established replacement for this contract.
Native physical-batch CommitWait combines sequence publication and WAL completion;
NativeTotal excludes the outer engine seal lock and some Apply preprocessing.
Subtracting those aggregate means cannot isolate seal waiting or pure fsync.
In Pebble v2.1.4, WALQueueWait is an unpopulated zero field, distinct from an
absent sample but not proof of no WAL queueing. Message coordinator ownership
retains Channel locks/pins; it does not by itself prove all global index,
checkpoint and MQTT dependencies are isolated across physical batches.
Pebble v2.1.4 treats a native commit-pipeline error as fatal. WAL-sync failure
tests must retain that logger behavior in an isolated process; a no-op fatal
logger does not model a recoverable production Commit error. Native visibility
can precede synchronous completion, so a successful Get is not a durability ACK.

Channel-authority SEND RPC 21 observes submission and Future waiting separately.
Sampled Futures retain only a trace reference through writer preparation and
their first selected append effect; shared effects must not copy the first
caller's trace or outcome onto siblings. The post-first-append interval ends at
the whole original Future and can include ordered completion or other accepted
work. It is not pure publication, fsync or scheduler time. Caller cancellation
and trace completion cannot cancel accepted runtime work; MaxSpans remains 32.
Backend append phases use an independent context observer, never the first
caller's Trace or context. Original active items map through idempotency
deduplication to each unique storage index and every selected sampled owner;
retry indexes project that map, excluding owners whose items already recovered.
Aligned item outcomes are consumed synchronously. Missing cardinality stays
unfinished. Metadata resolve/apply and runtime append are distinct; runtime
reserve/submit/Future-wait phases nest inside runtime append and are not additive.

Pebble v2.1.4 charges writable and recycled memtable arenas against its block
cache. A 128 MiB cache with one active and one recycled 64 MiB memtable cannot
retain ordinary blocks. The DB engine therefore treats CacheSize as read
headroom and sets combined capacity to R + (T + 2) M, with write-stop threshold
T = 4 unchanged. The two extra allowances cover mixed-size rotation after the
stall check and one recycled arena; checked native-int arithmetic rejects
overflow before opening. ReadOnly uses the same policy because WAL replay can
retain memtables. This does not bound RSS or guarantee headroom under arbitrary
iterator pins, large flushable batches or replay. Default message/meta capacities
are 512/320 MiB (576 MiB more combined capacity per node); measure resident memory
as well as throughput. Raft's separate Pebble adapter does not use this policy.
Native `MemTable.ZombieSize` can underflow while a large flushable batch is
queued. Export arena reservations by adding `Size + ZombieSize` in unsigned
arithmetic from the same snapshot, reversing Pebble's subtraction exactly.
This includes active/recycled/reader-pinned arenas, excludes flushable-batch
backing reservations, and must not be interpreted as total storage memory.

Permission-read cohort busy errors may carry an immutable rejection-time snapshot
of satisfied guards (owned calls=2, owned bytes=4), retained
occupancy and the rejected call's conservative byte reservation. Capture all
satisfied bits under the ownership lock; keep error text, errors.Is and
SystemBusy replies unchanged. Existing gateway warnings omit these fields when
unobserved, including receiver busy and oversized inputs rejected before copying.
Active cohort occupancy remains context; saturation alone queues within the
retained budget instead of rejecting. Bit 1 describes the earlier active-cohort
rejection and is reserved for reading historical observations. The snapshot is
not a receiver/RPC queue measurement or allocator/RSS usage.

Ordered submission timeout warnings may expose `submissionTimingsPresent` and
queue, route and pre-callback durations for the same original job. Queue starts
after reservation; route covers the joined sender call, and pre-callback includes
earlier callbacks in that execution batch. Admission/copy work before reservation,
selected-to-sender assembly, diagnostic attachment after the pre-callback snapshot
and the callback itself remain outside these phases;
their sum is not the entire submitter duration or a CPU/storage measurement.
Absent observations are not zero. Timestamp capture adds bounded per-job work,
while only timeout results allocate error wrappers; original errors and ownership
through callback return remain authoritative.

Local storage-overlap capture emits fixed scan-failure reasons to stderr.
Missing inventories still invalidate qualification even when metrics are valid;
scan limits, original exit outcomes and missing-evidence decisions remain authoritative.

Delivery publishes pending ACK counts while holding its ACK mutation lock. The
Top ACK-count observer must use independent atomic publication instead of the
shared Top ingestion/control mutex; snapshots and clones must retain the real
current count, including reset-to-zero, without rewriting historical samples.
This observability constraint does not change ACK identity/order or prove that
message-loss and throughput acceptance gates are satisfied.

Gateway actor-ready queues deduplicate pending connections but have no fixed
item-admission limit. Their initial slice capacity is allocation only; publish
capacity zero and the real depth. Do not clamp depth or relax benchmark parser
guards to conceal a mismatched metric denominator. This does not prove message
loss or performance is repaired.

Person-directory projection must emit one membership for a self-channel and two
for distinct participants. Duplicate UID/channel identities reject the complete
physical-Slot membership command, leaving MQTT inbox preparation pending and
blocking unrelated person channels in that batch. Keep completion results aligned
with each task's distinct participant range; retained pending tasks recover through
the existing projector after an upgrade.

Person-directory UID projection and source completion both use at most ten
supervised proposals per call. Independent physical Slots overlap; each call
joins all submitted proposal calls and preserves aligned per-task failures.
Success requires durable completion; cancellation retains the existing possibly
unknown durable outcome and must not be described as rollback or a durable join.
The projector's 512-task pressure gauge includes queued and executing tasks;
it is not the complete durable backlog or the number of executing workers.

Slot Ready persistence may expose another Ready on Advance. A scheduler pass
must still give queued proposal/read controls a turn before requeueing; waiting
for replication to become idle can delay controls through an entire Ready chain.
This does not relax persistence, snapshot/configuration or fresh-read apply fences.

Concurrent SEND permission callers collect for at most 5 ms before sealing a
fresh read. Idle one/two-fact calls remain immediate. When all 64 collecting or
executing cohorts are occupied, original callers wait in FIFO order within the
same 1024 owned-call and 16 MiB credit limits, without a worker or timer per
waiting caller. A released execution position seals an already-waiting prefix
of at most 64 calls/4096 inputs before a new fresh barrier; it does not wait to
fill or reuse completed facts. Pending cancellation removes its reservation;
selected callers retain credits until their physical read joins. Close fences
admission, resolves pending callers, and joins all selected owners before their
dependencies close. These credits are conservative owned-data reservations, not
an allocator or RSS bound.


Keep only stable, cross-module facts that prevent incorrect designs or unsafe
operations. Repository rules belong in [AGENTS.md](../../AGENTS.md), domain terms
in [CONTEXT.md](../../CONTEXT.md), and module navigation in the applicable
[FLOW.md](FLOW_INDEX.md). Code, schemas, and tests remain authoritative for behavior.

Do not append task histories, individual benchmark results, release/version
inventories, or implementation walkthroughs here. Record those in the relevant
specification, runbook, report, or module documentation; link to them when needed.

## Cluster and authority

- Manager Channel `status` is the durable lifecycle; `runtime_status` observes
  residency on `runtime_node_id` (the current Channel Leader). Idle eviction
  leaves lifecycle metadata intact. List and exact-row observations must never
  activate or repair runtimes. Unavailable or mismatched evidence is unknown,
  not inactive; optional message tails use only live committed HW or the cold
  durable checkpoint, never an uncommitted LEO.

- MQTT aggregate storage counts one original plus reserved future replay body per
  protected source on each storage replica, independently of Session quotas.
  Funding covers all voters/learners before original dispatch; capacity receipts
  never vote for durability. A prepared follower can still lack a quorum-committed
  original; subsequent funding must report the exact log gap before rejecting
  its unresolved ticket, preserving the old charge until normal repair arrives.
  Startup/restore debt closes admission until every
  storage node registers. Each node's write-readiness probe publishes its own
  reconstructed debt before product admission, without depending on the health
  timer. Registration alone neither grants growth nor requires free capacity;
  full/lowered limits must not strand accepted responsibilities. Cancellation and retirement require exact durable
  evidence, including unknown outcomes. This is logical responsibility capacity,
  so operators still need WAL/compaction/metadata disk headroom. Only typed native
  controls are exempt; ordinary SyncOnce flags grant no exemption. See
  [the capacity contract](../specs/mqtt-storage-capacity.md).

- A Will origin journal may seal an issued same-boot attempt only after a
  synchronous whole-invocation proof that no original was submitted. Earlier
  ambiguous routing/storage effects invalidate the proof; positive committed
  receipts still win. Generic pressure, absent receipts and timeouts grant none.

- An MQTT Started Will can finish Rejected/Sealed only after its exact owning
  node durably forbids unissued append and current policy explicitly denies it.
  The terminal CAS keeps the original executor tuple/frozen body and reserves
  no successor, so a full journal does not block this safe discharge. Missing
  receipt, lease expiry, failed reads and issued/legacy/lost journals grant none
  of that proof. Phase 4 requires matched runtimes/tools and pre-feature rollback
  data; see [the contract](../specs/mqtt-will-sealed-rejection.md).

- MQTT original reads must prove anchor coverage through the complete accounted
  cursor, including a single-position exchange recovery. The compound plan/page
  port shares fresh Channel authority only within one call; final Session Owner,
  receive authorization and outer placement checks remain independent.

- MQTT subscription admission derives dependency contexts from the admitted
  Owner operation, preserving its cancellation and the minimum caller/operation
  deadline; synchronous scope checks separately cover the parent. Caller context
  values must not be assumed to survive this boundary. Diagnostic tracing must
  carry its own marker explicitly without replacing the Owner context or its
  fencing/cancellation behavior.

- All deployments use cluster semantics, including a single-node cluster.
  Distinguish 256 physical hash slots from logical Slot Raft Groups and node-local
  reactor partitions. Shipped initialization creates 12 logical groups; omitted
  or zero `cluster.initial_slot_count` derives one. Existing clusters use the
  persisted Controller count; changing this setting does not resize them.
- Slot Raft randomizes election waiting from `ElectionTick` through
  `2*ElectionTick-1` ticks. Defaults (50 ms, 40 ticks) therefore allow 2–3.95 s
  before each campaign. Two surviving candidates can split a vote; failover
  fixtures allow a second election window plus bounded voting, route publication
  and durable apply. Runtime leader IDs alone do not prove proposal routing has
  converged; retain the newer-term proposal and both survivors' applied proof.
- Node snapshot application serializes watches and readiness probes, rejecting
  older logical revisions before maintenance, placement or task side effects.
  Watch notifications trigger a current Controller read rather than replaying
  queued task progress.
  Reconciled routes, Slot readiness and committed health publish before initial
  task setup. After startup, task changes wake the existing background owner
  through one coalesced notification; it reads fresh Controller state and retains
  serialized execution/cancellation. Task writes cannot hold snapshot publication
  or readiness probes, and Stop joins the owner before storage closes.
  Equal revisions still refresh health and Controller leadership; logical revision
  does not version every health observation.
- Node Stop and failed-start rollback release owned proposal/task adapters and
  Slot status readers with their runtimes. A subsequent Start rebuilds them;
  caller-injected adapters remain borrowed. Quorum RPC gateways belong to one
  transport server and must be registered again when that server is recreated.
  Recreated Slot proxies replace pending handlers before server registration;
  registering the previous handlers first would retain a closed metadata store.
- Controller Raft, state-sync and control/task ingress can arrive during startup.
  Resource publication and ingress pointer reads use the same state lock,
  released before Raft queue waits or FSM snapshots. Runtime Start/Stop calls
  remain sequential; inbound transport need not wait for Start to complete.
- Controller owns placement intent; observed Raft leadership is authoritative.
  `PreferredLeader` is not proof of the current leader, quorum, or replica health.
  Missing live evidence remains unknown. Controller planning writes use Raft proposals.
- Slot replicas own metadata; Channel placement selects message-data replicas.
  Neither local database presence nor a loaded Channel runtime proves ownership.
  UID metadata reads use the current Slot leader, even on non-replica ingress nodes.
- Distributed UID authority is fenced by hash slot, Slot ID, leader node, leader
  term, and config epoch. Node-local `AuthorityEpoch` is not a cross-node fence.
  Channel recovery compares the complete epoch/leader-term/fence authority.
- Static node addresses are a discovery baseline overlaid by Controller metadata.
  Advertised endpoints must be unique and reachable; wildcard listen addresses
  are not peer addresses. Dynamic join adds a data node; Slot allocation needs
  explicit onboarding and does not automatically change Controller voters.
- Physical hash-slot migration is disabled by default and requires
  `WK_CLUSTER_HASH_SLOT_MIGRATION_ENABLED=true`. Node scale-in must prove
  `safe_to_remove=true`, including Channel replicas, leaders, and migration tasks,
  before infrastructure removal. Manager does not perform Kubernetes scale-down.
- `/healthz` is liveness; `/readyz` includes write admission and new-Channel
  placement capacity. Existing Channels can still commit while full readiness
  fails. A two-replica group needs both replicas for writes.
- Slot proxy handlers register through `pkg/cluster.Node.RegisterRPC`.
  Node RPC identities must remain distinct from Channel replication services.
- Slot log inspection is separate from FSM decoding and application. A decoded
  command without an inspection view reports `unsupported`, not `corrupt`.
  Unknown Slot command types and unsupported Slot/Controller envelope versions
  also report `unsupported` without changing FSM rejection. Registered Slot
  commands have encoded inspection fixtures that check catalog coverage and
  message-body/token redaction; new command types need corresponding fixtures.

## Message durability and recovery

- **The distributed log sequence number is `message_seq`** (maintainer rule,
  2026-11-09). Log indexes and message sequences are one numbering. Every
  Channel log index must be a real message, so authority, control or
  replication bookkeeping must never occupy a log index. The current-term
  authority barrier violates this and is being replaced by a durable
  per-replica authority promise stored in the Channel's message-DB system
  space, outside the log
  (`docs/superpowers/specs/2026-11-09-log-sequence-is-message-seq-design.md`).
  MQTT internal proposals (manifest versions 4–6) also violate it and block
  MQTT leaving preview. Gaps already present in historical data are not
  repaired.

- Quorum completion does not join every trailing-voter callback. Sequencer
  Release must retain exact repair authority until admitted peer callbacks and
  pending follower repairs finish, then remove the retired identity. Peer
  flight alone is insufficient: terminal callbacks own the item budget until
  return. Order retirement with reinstall, including the same authority ID.
- Channel-scoped Manager message pages and tail reads use the routed committed
  Channel leader path. A lagging or non-hosting ingress is not message-history
  authority; routed failures must not fall back to its local store. Global
  latest-message inventory remains a separate node-index fanout.
- Persistent SENDACK requires the exact proposal to be crash-safe locally and on
  an intersecting voter write quorum. Learners do not vote. Never acknowledge
  before synchronous durability or expose message append `NoSync` as configuration.
- Timeout or cancellation after admission is an unknown outcome, not proof that
  nothing was written. Retry with the original message identity. Raw idempotency
  indexes may include uncommitted proposals; success requires an exact payload
  and identity match in the current Leader's committed history.
- Controller Raft durability is the WAL alone: one fsync per Ready. `meta.json`
  and voter `cluster-state.json` are checkpoints that recovery replays the WAL
  over (every v3 version does). Any code that releases WAL history must first
  checkpoint both to at least the release point, so even pre-beta.20 recovery
  never needs a deleted entry. Issue #1098.
- Failover preserves every observed suffix until exact chain evidence resolves
  it. Highest LEO, stale HW, or an unavailable replica cannot authorize truncation.
  Recovery converges compatible prefixes through bounded append-only repair,
  obtains fresh quorum proof, and writes a current-authority barrier before
  admitting writes. Installing authority under a migration fence does not clear it.
- A dead Channel leader must never stay hidden behind an active migration task:
  failover is itself a migration task, one per Channel. Unpromoted replica
  replacements abort and roll back their learner; a promoted one
  (VerifyMembership) only completes through the ordinary fence-clear command,
  because its membership change is committed. Issue #1077.
- Manager `/manager/messages?channel_id=` reads node-local Slot metadata and
  Channel storage. A node outside the Slot or Channel replica set returns 404 or
  stale history; E2E history proofs use routed `/channel/messagesync`.
- Committed reads use current authority and recovered quorum HW. Cold or stale
  runtimes require bounded authoritative recovery; local `HW == LEO` alone proves
  nothing. Authority, corruption, and I/O failures must not become empty or
  successful partial history. A zero committed frontier is handled before a
  storage API whose zero maximum means unbounded.
- An incomplete or unavailable Channel recovery proof is typed `ErrNotReady`
  at `DurableQuorumLog.Install`; ordinary history reads return structured
  HTTP 503 `code=unavailable` until recovery completes. Local probe storage
  failures, invalid proofs and invalid authority keep their original error
  classification. Clients must not infer retryability from error substrings.
- Controller and Slot snapshot restore starts from snapshot data, then replays
  committed entries after the snapshot index. A later stored applied watermark
  must not skip replay. WAL recovery may repair only an incomplete physical tail
  record in the newest segment; other corruption fails closed.
- Slot startup can stream verified snapshot chunks into bounded metadata
  batches before registering the Slot. A global physical-Slot pending marker
  fences interrupted installs; completion atomically publishes the snapshot
  watermark and clears the marker. Retry reinstalls the complete snapshot.
  Runtime snapshot replacement remains atomic. Recovery progress logs use
  `slot.recovery.progress`, never record keys or credentials, and throttle
  same-stage updates to five seconds; completion refers to the startup
  committed suffix, not gateway admission. A local applied index alone still
  does not authorize skipping snapshot recovery.
- Certified Slot startup additionally verifies physical metadata sequence continuity,
  database incarnation, cluster/node/Slot ownership, snapshot content and the exact
  Raft entry/configuration history. Business mutations and their proof share one
  batch; unclassified or older-writer mutations invalidate reuse. Known disjoint
  Slot writes invalidate only their own stale/absent proof, so multi-Slot upgrades
  and snapshotless neighbors do not cause repeated full recovery. Migration
  maintenance or uncertain ownership keeps global invalidation. An invalid
  startup seal durably clears even unopened Slots before resealing. Compaction publishes
  the replacement anchor after its durable Raft snapshot. Logs distinguish
  `checkpoint_reuse` and `checkpoint_fallback`. Snapshotless legacy recovery
  retains its watermark behavior; it gains no certificate until a real snapshot
  establishes a new anchor. Small E2E success does not satisfy the three-million-
  user Linux 2/4 GiB restart gate.
- The 2026-09-27 three-million-user/device gate reproduced baseline startup OOM
  at 2 GiB. Streaming recovery passed both caps; certified reuse used about
  126–128 MiB RSS and completed Slot recovery in 0.22–0.24 s, while full ready
  still took about 5.4 s. Normal, interrupted-install retry and complete row
  inventory passed. See `docs/reports/2026-09-27-startup-recovery.md` for scope,
  binary receipts, the fixed Pebble large-batch header pitfall and compatibility limits.
- Controller WAL prefix deletion must preserve a durable, verifiable CRC starting
  point for the first retained segment. Rolling CRC state crosses segment
  boundaries in the legacy format; intact retained bytes alone cannot validate
  from a zero seed after prefix removal. Versioned independent headers prevent
  that dependency for new segments. Legacy prefix compatibility requires a
  matching checked snapshot, durable metadata, and complete CRC-verified suffix;
  the exact verified header anchor must be durable before append or prefix deletion
  so interruption cannot invalidate recovery. It never rewrites checksums or
  repairs arbitrary corruption. Materialized
  JSON cannot replace Raft authority.
- Slot FSM batch conflicts preserve Raft order: a rejected range is subdivided
  with each prefix durable before its suffix executes. Unknown physical commit
  outcomes are not automatically retried as definitely unwritten operations.
- `pkg/db` owns node-local storage: `message` owns Channel logs and `meta` owns
  hash-slot metadata. Borrowed decoder/iterator buffers must become owned before
  escaping or advancing the iterator; checksum and corruption checks remain intact.

## History, conversations, and commands

- Runtime metadata reads use an 8,192-row / 8 MiB storage cache, invalidated by
  Hash-Slot generations on mutation entry/exit, including failed writes and
  snapshot/restore chunks. Hits/fills are disabled while mutations are active;
  late misses cannot republish stale rows;
  replica slices remain caller-owned. This never replaces Slot/Channel authority
  or permission checks; unrelated Hash Slots retain their cache entries.

- MessageDB sequence reads decode independent payloads and transfer them through
  compatibility and Channel adapters. Consuming conversions must not reuse the
  source DTO; returned payloads remain independent across reads and store closure.

- `wukongim_conversation_read_stage_duration_seconds` uses fixed scope/stage/result
  labels: list/sync `handler` includes response write but excludes outer middleware
  and client decode; `response` includes DTO/JSON work on successful usecase reads.
  Persisted/committed heads expose metadata, heads and attempted edit overlay;
  `edit_slot` measures serving barrier and storage/assembly/authority recheck for
  all edit readers. Totals overlap children and parallel Slot work; do not add
  their sums as request latency. The older directory-list timer keeps its original
  pre-response success boundary. Disabled observers do not read the clock.

- Successful message edits acknowledge durable content/CAS and pending notification
  state, not delivery to every recipient. The bounded ready queue accelerates
  dispatch; overflow/restart recovery uses durable pending scans. Each worker
  overlaps at most four independent notification targets, joins them before
  advancing its scan cursor, and retains the shared subscriber-page budget. UID
  endpoint lists resolve bounded pages through exact fenced target/leader batches.
  A failed ready call that exhausts its shared wave deadline gets one bounded
  ready retry; paging preserves that retry state. Dependency errors and repeated
  expiration use durable scanning, so transient scheduling exhaustion does not
  immediately force known work through cold-slot discovery. Notification
  checkpoint latency, EVENT arrival and SDK-visible content latency are distinct
  measurements. Large offline membership tests do not qualify equivalent online
  fanout; see the [bounded pressure report](../reports/2026-09-15-message-edit-pressure.md).

- A conversation is a response built from UID-owned membership and Channel
  messages, not a separate durable conversation row or message-time projection.
  `user_channel_membership` stores join/read/delete boundaries, activation,
  tombstones, and source version; CMD membership uses a separate directory.
- Steady-state SEND performs no recipient membership writes or extra directory
  RPCs: it reads Ready and runtime epochs/route in the same authoritative permission
  snapshot. The final append revalidates that exact route through the existing
  fresh metadata barrier; retries, queued batches and node request version 4
  preserve the proof, and replacement generations require a new invocation. Ordinary
  persistent person SEND waits for both UID memberships and generation-fenced
  source Ready before append (issue #1066). Cold tasks dispatch directly to the
  source leader through bounded RPC 109; its eight executions share a 32-request
  receiver budget, and queue time consumes the original four-second deadline.
  This absorbs multi-ingress bursts without unbounded waiters or retrying appends.
  Origin batches keep collecting to their 32-item target while all eight
  executions are busy; timer expiry alone must not freeze a sparse backlog.
  If a source task is already gone, capture its completed generation through
  a storage snapshot: the Channel cache can still expose Pending across task
  deletion/cache publication. Only the final fresh Slot snapshot grants Ready.
  Periodic scans remain recovery. Pending
  work preserves its original CommittedTail and user visibility/tombstone state.
  Timeout/overload before preparation completes cannot append that invocation.
  Peers must support RPC 109 and append request 4. New callers fail closed against
  unsupported peers; older callers retain their old semantics until upgraded. Ready withdrawal on deletion/restore prevents cross-request reuse.
  This removes false-empty first-message reads, not legitimate read-route 503s.
- HTTP 200 alone is not durable message success: inspect reason and message_seq.
  Ordinary persisted success acknowledges quorum durable append. Effective
  NoPersist is online-only (including top-level NoPersist overriding header zero),
  and SyncOnce has separate CMD discovery semantics. Person channels derive their
  two canonical UIDs automatically; subscriber_add is not a repair mechanism.
- Member add/remove changes subscribers before UID memberships/tombstones.
  Partial failure is returned for idempotent caller retry. Valid non-tombstoned
  membership authorizes ordinary history without rechecking subscribers; reads
  still enforce join, deletion, retention, and terminal Channel lifecycle bounds.
- Ordinary history and exact lookup use committed semantics. Conversation list
  and legacy sync deliberately read current-Leader persisted heads/recents without
  activating Channel runtimes or confirming quorum: failed SENDs can appear and
  previews can regress after failover. Any attempted read failure aborts the page;
  clients retain data and retry the original request/cursor.
- Personal `/channel/whitelist_add` writes the owner's permission list, ensures
  both canonical person Memberships through the same generation-fenced directory
  used before SEND, then updates only the whitelist owner's `activated_at`.
  Reverse addition activates the other user separately. Duplicate peers are
  prepared once; repeated calls refresh priority without resetting join/read/
  delete boundaries. Group lists, denylist, whitelist replacement and removal
  remain ACL-only. Partial failures return an error; retry completes preparation
  and activation even if the ACL entry already exists. No new durable format
  or Raft command is required, and empty-conversation display is unchanged.
- `activated_at` records explicit navigation, personal whitelist addition and
  unread-action priority; hide clears it.
  Setting or clearing unread advances the badge when needed, then activates with
  existing cluster commands. An already-current badge still activates. A failed
  activation after a committed read advance returns an error; retry must finish
  activation without regressing that read position. Missing/removed memberships
  and deleted Channels remain no-ops; activation never reveals hidden history.
  Legacy sync sorts by activation; zero-activation person conversations precede
  other zero-activation types, then string Channel ID and type break ties.
  Canonical list uses its encoded directory cursor; only `done=true` ends a
  pass. Clients own pinning and final display order.
- Legacy sync retains at most 1,000 directory candidates. Zero-activation persons
  take priority before this limit, so metadata-only paging can pass the first
  1,000 raw memberships without changing the stored index or canonical cursor.
  Retained candidates and hydration remain bounded; the shared five-second
  deadline fails incomplete scans without a partial array. After pagination and
  unread/type filters select `N > 0` Channels, it bounds each recent-message
  query by `min(msg_count, floor(10000 / N))`; the record budget reduces message
  depth without dropping selected Channels. `msg_count <= 0` still returns an
  empty array. Base/stream payloads exceeding 32 MiB still fail the whole request.
- `read_seq` is a monotonic badge boundary, not a pull cursor or read receipt.
  Badge calculation also uses the user's committed sender sequence and excludes
  SyncOnce recovery positions. A bounded Channel storage proof may reuse complete
  sparse-index absence, never an unread result. SyncOnce staging invalidates it;
  restore discard/import generations fence reuse and closed storage still fails. Sequence minus unread count cannot reconstruct a
  read boundary. Hiding advances `deleted_to_seq` and clears activation without
  removing membership; a newer message can make the conversation visible again.
- `message.PageReader` owns bounded ordinary-page selection, visibility floors,
  SyncOnce filtering, and continuation. Latest reads use bounded reverse scans;
  limits count visible records. Scan adapters transfer all mutable message data;
  PageReader can filter in place and transfer pages through sync. Custom readers
  and wrappers retain defensive copying, including nested JSON event snapshots.
  Exact lookup must not scan only recent history.
  Missing person membership before the first persistent SEND can mean an empty
  page; missing group membership, tombstones, and infrastructure failures cannot.
- Ordinary and CMD logs have separate sequence spaces. Recoverable SyncOnce
  commands require recipient CMD binding before SEND; request-scoped recipients
  do not create discovery membership. `NoPersist` is online-only and supplies no
  durable sequence or offline recovery, including `NoPersist + SyncOnce`.
- Online delivery preserves the sender's entire `Setting` bitset, `Topic`, and
  `Expire` through both durable and transient envelopes into RECV. The receipt
  bit (`1 << 7`) is message metadata, independent of transport RECVACK tracking.
- CMD binding retries preserve existing start/ack boundaries; cross-Slot failures
  can be partial. Missing command logs alone mean empty history. Global CMD sync
  skips authoritatively disbanded sources without acknowledging them; other
  failures preserve the prior ACK generation. The configured command suffix must
  agree on all nodes; changing it does not migrate stored logs or bindings.
- Legacy SEND generates a nonblank `client_msg_no` when absent and preserves
  provided keys byte-for-byte. Read aliases `wk3-legacy-<message_id>` for older
  empty-key records are not SEND idempotency or event-mutation keys. Preserve
  RedDot, SyncOnce, lifetimes, and original timestamps across reads and replication;
  legacy StreamNo is not ClientMsgNo.
- Message edits use separate update APIs and Slot-owned CAS/idempotency with safe
  ReadIndex and durable-apply barriers. Original logs and CMD semantics remain
  unchanged. Post-commit notification identities wake a bounded worker queue;
  durable pending scans remain the recovery authority for overflow, errors and restart.
  SDKs merge content/version/cursor atomically and reset cached version
  comparisons when restore changes `X-WK-Content-Epoch`. See the
  [message-update contract](../specs/message-update-api.md).

- Large-group setup projects ordinary UID memberships in bounded physical-Slot
  commands (128 rows, 256 KiB, 64 KiB UID bytes, two concurrent proposals).
  Logical Hash Slots keep their ownership checks and migration filtering;
  batching must not replace upsert/rejoin semantics with person ensure.

## Delivery and extension boundaries

- [MQTT delivery scheduling](../specs/mqtt-delivery-scheduling.md) retains one
  task per exact activated Owner and uses a fixed bounded cohort. Wake hints
  coalesce without body queues; errors impose a retry floor even under wake
  floods. Fencing cannot discard pending End cleanup. Terminal Stop cancels and
  joins all calls before releasing records; timeout retains that run and grants
  no isolation proof. App fences admission first and keeps dependencies alive
  until join. [DeliveryCoordinator](../specs/mqtt-delivery-coordinator.md) opens
  one stream before admission, recovers old exchanges first and rotates one
  subscription/source per turn through existing Session-Slot pages. Only unfinished
  source scans retain bounded hints; authoritative accounting precedes new sending.
  Quota reply loss is recovered from durable state before isolation/feedback;
  denied accounting ends the exact lifetime after releasing scopes. Three-node
  coverage uses real discovery/accounting and a controlled sink. The
  [connection handoff](../specs/mqtt-connection-delivery.md) registers a task after
  CONNACK and handshake release. Bound ACK wakes after credit release; close
  preserves first intent before fencing/waking and never discards pending End.
  Lost hints rely on idle polling. Real Paho/256-Slot coverage joins automatic
  discovery, accounting, sending, takeover DUP and ACK/close cleanup; subscription
  setup invokes the real usecase directly. [Empty-group preparation](../specs/mqtt-empty-group-preparation.md)
  reuses the hosted Channel initializer only on confirmed runtime absence and
  rereads fresh Slot authority before source protection; denied subscriptions
  create no runtime and ambiguous creation errors never authorize protection.
  [Subscription entry](../specs/mqtt-subscription-entry.md) maps ordered SUB/UNSUB
  replies under one deadline and owner scope. Its request usecase waits only for
  explicit replay/drain pending work (64 attempts, 25ms spacing, 5s total by default).
  Possible mutation/pending intent marks errors Unconfirmed; late/unknown results
  close without a misleading negative or partial batch ACK. Real Paho verifies
  group SUB/UNSUB and ACK after removal. Inbox future source admission, offline
  scheduling and product composition remain outstanding.

- Subscriber join identity uses optional column 4 and table 5 System 1 per-hash-Slot
  allocation high water. Legacy empty rows mean incarnation 1; new joins allocate
  above 1 atomically with membership/count changes. Repeated adds preserve it;
  rejoin and channel recreation cannot reuse it. Channel mutation versions and
  UID projections are not receive-authority incarnations. Matched writers/tools,
  native snapshots and JSONL preserve live identities plus deleted high water;
  v2 migration retains legacy 1. See [the contract](../specs/mqtt-member-incarnation.md).
  [Receive authority](../specs/mqtt-receive-authority.md) uses RPC 106 kind 19: a fresh
  Slot barrier and one pinned channel/member/sequence snapshot, bypassing the live
  channel cache. Group receive requires actual membership and no disband, ignores
  send mutes and returns the stable join incarnation; self inbox binds admitted UID.
  Unavailability/corruption is not definitive denial. Rejoin rejects old exchanges
  and ends the exact Session while retaining debt; no listener/scheduler is enabled.
  Anchored plans reschedule native committed-frontier propagation even when idle
  or write-fenced: an ISR replica may hold the anchor while its HW still lags.
  The hint carries exact placement, no caller HW, and grants no recovery proof.

- MQTT reclamation-index backfill commits a bounded Raft write and uses the
  remaining scan-turn deadline; the 250 ms discovery timeout is for reads.
  Late or canceled build receipts cannot certify coverage or dispatch work.
  The builder first uses a fresh authoritative kind-23 read: existing coverage
  or an empty primary table in that same snapshot avoids a Raft write. Empty
  evidence is not persisted; later rows still need coverage, and corrupt
  certificates/indexes remain errors. This prevents empty-Slot startup backfill
  from competing with first-message preparation on the shared durable apply path.
- MQTT recovery tests must wait for both the committed anchor journal and the
  published log frontier before comparing content-import side effects. Durable
  journal visibility can precede in-memory LEO publication. Long recovery
  fixtures must renew live Owners through the existing lifecycle APIs; elapsed
  test setup or cold 256-hash-Slot index discovery cannot stand in for renewal.

- The [MQTT IM access design](../specs/mqtt-im-access.md) defines the approved
  target contract; the default-off product listener now has single-node and three-node process interop coverage. Complete durable/Will/restore/scale acceptance remains pending. MQTT Session subscriptions are separate from IM
  membership; protocol ACKs are separate from read state; delivery obligations
  survive ordinary history cleanup within their explicit lifetime and limits.
  Reliable recovery must cover messages from every entry, not only MQTT sends.
  [Graceful owner retirement](../specs/mqtt-owner-retirement.md) is minted only
  after terminal owner drain and persisted after product workers join, while
  Gateway's close-callback loop remains live. Exact-owner RPC can consult one
  bounded immutable receipt for an older boot of the same node. Empty running
  registries, unknown effects, crash, elapsed leases and old Session state never
  supply that proof. Receipt files use version 1 below `mqtt/retired-owners/`;
  no existing table or RPC changes, and pre-feature boots have no implicit proof.
  [Crashed-boot recovery](../specs/mqtt-crashed-boot-retirement.md) can mint an
  older-boot receipt only under the owning node's exclusive generation lock.
  Other nodes still require its exact-owner RPC; unavailability or elapsed lease
  supplies no proof. [Process-outage acceptance](../specs/mqtt-owner-outage-acceptance.md)
  distinguishes refused takeover from quorum or general admission failure.
  [Qualified accounting](../specs/mqtt-qualified-accounting.md) preserves original
  charge membership/bytes when options or expiry later change: cursor table 24
  System 1 stores bounded ranges, optional columns 25–27 hold version/head/tail,
  command 82 operation 4 appends, and read kind 18 pins a coherent head. Admission
  and release debit exact receipts; empty ranges allocate nothing. SourceDrain
  releases one range per turn and retains explicit pending until its fixed end.
  Matched nodes/tools and pre-feature backup rollback are required.
  [Consumer accounting](../specs/mqtt-consumer-accounting.md) reads anchored
  original messages for online/offline Sessions, applies QoS/No Local/expiry,
  checks exact current intent/binding/permission, and commits one bounded range.
  It does not depend on window capacity or grant send/owner-isolation authority;
  failed evidence or revision races leave progress unchanged. Discovery/scheduling
  and product delivery remain required.
  [Window admission](../specs/mqtt-window-admission.md) derives payload/reference
  from anchored originals, applies current new-delivery QoS/No Local/expiry and
  consumes one exact original-charge receipt per turn. QoS 1 requires committed
  exchange readback. Original QoS 0 [preclaims once](../specs/mqtt-qos0-preclaim.md)
  before returning a candidate, so lost replies/takeover never retry it; completion
  is a verified no-op. QoS 1 downgraded to QoS 0 retains its private revision-bound
  debit until enqueue; that downgrade permits duplicates. No uncharged QoS 1
  resurrection, implicit ACK or send grant: the sender supplies permission/recovery
  ordering and app/runtime must supply scheduling. No new table or wire format.
  [QoS 0 gateway](../specs/mqtt-qos0-gateway.md) shares the send gate without
  PacketID/ACK binding or QoS 1 credit. Expired new candidates yield; begun QoS 1
  keeps the earlier native/MQTT/Will deadline with remaining zero when expired.
  App codec composition reserves 136 outbound properties/64 KiB while preserving
  inbound/peer packet bounds. Caller still owns private completion after enqueue.
  [Exchange recovery](../specs/mqtt-exchange-recovery.md) prepares one begun
  exchange in DeliveryOrder under exact ownership. Its retained cursor/binding
  supplies the original permission incarnation across unsubscribe/replacement;
  current permission and anchored content must still agree. Final point read
  accepts unrelated ACK link changes but rejects disappearance/new admission.
  It never ACKs, expires or changes an exchange. Page completion is not a complete
  connection-recovery proof; the sender owns serialization and final permission.
  [Explicit Session ending](../specs/mqtt-session-ending.md) isolates the exact
  observed owner before one atomic Session/Will end, even if quota accounting
  already ended the row. It preserves debt and the first end reason, never follows
  a successor, and gives the next connection a fresh lifetime. Expired active
  owners first record the original disconnect; automatic ending/cleanup scheduling
  remains required.
  [Session child reclamation](../specs/mqtt-session-reclamation.md) uses command 75
  and optional table-22 column 30. It deletes at most 64 intents/indexes per step,
  then atomically clears old cursor/accounting/inflight spans. Range masks make
  results independent of Raft apply grouping. The retained parent prevents old
  child recreation; source tombstones and detached Wills remain separate. The
  completion marker proves no owner isolation or shared-content GC. Discovery uses table-22
  index 3 and read kind 23. Nonempty primary tables require complete System-1
  coverage; a missing certificate permits only snapshot-proved primary emptiness.
  Command 76 backfills at most 64 historical rows and its cursor atomically;
  ordinary writes maintain eligibility behind the cursor. Matched writers are
  required. The shared consumer cohort now builds coverage and schedules one
  cleanup page per fresh turn. Current Ended lifetimes require exact-owner End
  and a matching reread; replaced lifetimes never close the live successor.
  Three cursors/one coverage hint per Slot remain bounded, and public reclamation
  confirmations count observations rather than unique Sessions or physical GC.
  Fresh CONNECT must retain the reclamation marker when resetting delivery state;
  otherwise its lifecycle CAS rejects the attempted marker regression.
  CONNECT also rebases at most three definite revision rejections under the same
  isolated Owner/UID and unchanged lifetime decision, rechecking authorization
  while retaining one candidate and its original lease. Unknown outcomes never retry.
  The [connection sender](../specs/mqtt-sender.md) serializes recovery before new
  admission, makes fresh permission the final authoritative read before enqueue,
  and invokes End for definitive denial after releasing owner scopes. It keeps
  no bodies; one private already-enqueued QoS-0 completion may reconcile exact
  charges after ACK/renewal revisions or a lost reply. Gateway BindDelivery adapts
  the accepted connection to that sink contract; unknown writes close without
  retry. Production permission authority, discovery and scheduling remain required.
  Optional message column 21 preserves bounded versioned publication metadata;
  compatibility record codec 2 and proposal format 3 prevent lossy recovery.
  Ordinary expiry uses ingress time; Will uses the original source append time.
  Channel RPC 11 and quorum exchange 6 preserve it with content budgets and
  explicit rejection of lossy encodings. Exchange requires matched replicas;
  native storage hashes and older Channel RPC layouts remain unchanged.
  Send commands/envelopes and product append RPC 3 preserve metadata; native-only
  requests retain version 2. Business retries compare original content excluding
  only ingress time and preserve the original clock. Routed original committed
  reads retain HW/retention fences and omit history-edit overlays for retry proof.
  Owner-push RPC 2 preserves content, settings and original timestamp; envelopes
  with extended fields need upgraded owners, including native sends with time.
  Message JSONL carries optional metadata; preflight validates its source clock,
  import budgets count it, and both verify modes bind its exact SHA-256. Native
  JSONL/digests remain unchanged. Complete MQTT state transfer is unsupported:
  offline JSONL export rejects MQTT metadata, replay, Will and capacity evidence
  before preparing output, including ended/orphan state outside a requested Slot range.
  Preserve the source and use matched native backup/restore; publication metadata
  alone on ordinary message rows remains transferable.
  See the [publication contract](../specs/mqtt-publication-metadata.md).
  The local MQTT owner registry bounds pending/active/closing reservations and
  admitted scopes. Begin synchronously checks its monotonic lease; cancellation
  or deadline expiry never proves that admitted effects drained. Quiescence
  requires physical transport closure plus explicit scope completion. RPC 107
  echoes the exact owner and never treats another boot or network loss as proof.
  Gateway `CloseTransportAndWait` fences admission and joins the physical gnet
  CloseWithCallback independently of business cleanup. OnClose precedes residual
  writes/socket close and cannot supply proof. One lazy receipt survives canceled
  waits; submission or callback errors remain failure. See
  [close proof](../specs/gateway-transport-close-proof.md) and
  [owner execution](../specs/mqtt-owner-execution.md).
  The [PUBLISH entry](../specs/mqtt-publish-entry.md) takes UID from admitted owner
  execution, checks current ordinary-topic permission and reuses Send. QoS 0
  still persists; QoS 1 success needs committed ID/sequence. An uncertain Send
  can leave accepted Channel work running, so local scope drain is insufficient:
  MarkUncertain permanently retains isolation-unproved until a future valid
  recovery mechanism exists. Time or socket close must not clear this barrier.
  The [connection supervisor](../specs/mqtt-connection-supervisor.md) performs
  renewal and queued cleanup outside synchronous gateway close callbacks, which
  may otherwise wait for their own PUBLISH scope. First disconnect intent and
  its trusted monotonic observation survive retries. Stop fences admission and
  joins registered work without erasing failed cleanup; app also closes remaining
  unregistered Owners. The [owner sweeper](../specs/mqtt-owner-sweeping.md) drives
  the existing deadline heap independently of connection registration, with one
  joined loop and bounded visits/time. Close failure and uncertain effects retain
  capacity; its aggregate metrics report sampled state, never isolation proof.
  Restore requires a fresh registry/boot and supervisor.
  [Offline drain metadata](../specs/mqtt-offline-drain.md) allows only closed-intent
  window advancement and cancellation initialization under exact owner/revision
  fences; it never grants offline Admit/ACK or clears inflight exchanges.
  [Closed-source maintenance](../specs/mqtt-closed-source-maintenance.md) derives
  one exact parent/UID from routed reads and shares the foreground sealing stages
  without local Owner admission. It only handles durable closed intent and yields
  after one accounting range. [Pending removal recovery](../specs/mqtt-pending-removal-recovery.md)
  finishes UID checkpoints and exact Removing children without live admission.
  Nested drains inherit the captured Owner; pending subscription index 2 survives
  qualification removal, retaining retries after a failed final child CAS.
  Foreground completion accepts only an identical child already marked Removed.
  [Pending establishment recovery](../specs/mqtt-pending-establishment-recovery.md)
  dispatches Preparing through the same bounded cohort. Captured Offline
  preparation retains full intent and source starts; fresh permission and one
  final parent CAS precede Active. Definite denial ends only the exact Owner;
  unknown failures retain intent. `subscription_establishment_confirmed` counts
  timely successful observations, including retries, with no identity labels.
  [Unsubscribe fault acceptance](../specs/mqtt-unsubscribe-fault-acceptance.md)
  exercises committed-intent failure and failed final completion through real
  Paho/WK product processes. `subscription_removal_confirmed` is a fixed aggregate
  confirmation event, including retries, not a unique-subscription count. Gofail
  markers are inert in ordinary builds; instrumentation uses a temporary copy.
  A copy receiver must check its own durable HW before the strict committed-source
  reader; recovery likewise requires locally committed target anchors before
  planning. A remote request may legitimately be ahead. Typed copy/recovery
  readiness/pressure becomes replay pending. Unknown errors, cancellation and
  anchor write failures do not authorize request retry or SUBACK.
  Removing intent alone rebases definite CAS rejection at most twice, requiring
  the exact unchanged child and same Owner under a newer parent revision. Unknown
  replies and port-level conflict errors remain unconfirmed without retry.
  The [gateway entry](../specs/mqtt-gateway-entry.md) retains execution across
  CONNACK and rechecks before enqueue; close callbacks never join packet scopes.
  A constant-size decoded DISCONNECT receipt survives EOF before mailbox dispatch.
  Validate client reason/expiry before cancelling Will, and register normal intent
  before fencing renewal. The opt-in product listener composes subscription and
  delivery; complete recovery and failure/scale acceptance remain required.
  [Subscription orchestration](../specs/mqtt-subscription-orchestration.md) persists
  Preparing/Removing before projection and accepts only exact intent receipts.
  Resume preserves generation/operation; replacement preserves cursors. Counts
  use bounded pages plus parent revision CAS. Parent cancellation is checked
  synchronously through nested subscription/projection/source scopes, including
  the original caller; each ancestor retains its own Owner gate and deadline.
  A private scope pointer carries cancellation ancestry without copying business
  context values or granting authority. Projection receipts
  require a real distributed implementation; controlled test receipts are not proof.
  The [Session usecase](../specs/mqtt-session-acquisition.md) verifies device
  credentials without WK conflict actions, isolates the exact old owner, rereads
  authority, atomically commits Session/Will and activates only the local candidate.
  Will setup uses message's read-only person/group permission query, bypassing the
  SEND cache without creating directories or publishing; execution rechecks policy.
  Local lease time starts before proposal submission; durable milliseconds round
  up while the monotonic deadline never moves with response latency. Renewal
  preserves delivery/Will state and fences confirmed loss or invalid clocks.
  Expired active owners record abnormal disconnect at their recorded deadline
  before reconnect; delayed cleanup cannot restart Will or offline expiry.
  Deadline reconciliation fences the complete scanned owner and advances one
  lifecycle decision. Waiting Will deadlines use a coherent Session/Will read;
  Ready obligations detach atomically and survive later offline expiry. Scheduling
  must scan both Session and Will deadline indexes, never only Session expiry.
  The node-owned deadline worker rotates those indexes over locally led hash
  Slots with bounded pages/visits and joined per-call contexts. Complete cursors
  advance only over visited rows; future boundaries reset, failed rows remain
  durable, and lost ownership discards cursors. Stop must join before restore or
  dependency shutdown; restart cannot overlap an old run. It does not publish Wills.
  Product app registration and unreachable/restarted-owner isolation proof remain
  required; stored inactive state, boot mismatch or lease expiry alone is not proof.
  Source-owned binding tombstones prevent delayed prepares from resurrecting a
  subscription. Unknown source boundaries block reclamation; stored progress
  requires current remote authority and source protection before use.
  [Consumer progress](../specs/mqtt-consumer-progress.md) projects only contiguous
  cursor completion from a pinned Session/cursor read, coalescing unchanged floors
  without writes. Explicit ended/replaced lifetimes retain Removing responsibility;
  offline or missing state proves no completion. It never marks Removed, invents
  source-release acknowledgement or authorizes shared-content GC.
  [Binding removal](../specs/mqtt-binding-removal.md) separately revalidates remote
  end/drain proof, acknowledges the exact binding revision on the source Slot
  while retaining Removing, then revalidates before committing Removed. A changed
  binding invalidates that acknowledgement. Normal completion requires closed
  admission and a fully completed sealed cursor with no pending/inflight work;
  newer subscription generations cannot inherit old cleanup. Aggregate Channel
  protection remains independent, and retained tombstones preserve discovery.
  [SourceDrain](../specs/mqtt-source-drain.md) seals the durable accounting end
  after subscription admission closes, then releases only Pending-minus-Inflight
  quota through the existing window command. ACK gaps and exchanges remain.
  Interrupted preparation uses command 82 CancelInit (op 3), which requires
  closed/replaced intent and cannot reset a cursor; unknown starts still need
  replicated protection. Old peers reject op 3. Same-topic replacement and lost
  replies retain the original seal; a newer closure revision may equal stored intent.
  [Group projection](../specs/mqtt-group-projection.md) composes preparation,
  all-replica confirmation and drain. Confirmation pins a full accepted anchor,
  requires complete independent recovery from each eligible replica and rechecks
  fresh placement. Missing copy, partial import, scans and retirement cleanup
  stay pending; verified maintenance-only tails need no extra anchor. Long repair
  scans remain managed maintenance work; inbox admission is not implemented here.
  [Group drain discovery](../specs/mqtt-group-removal-discovery.md) reads the
  exact closed intent and at most two cursors. Existing cursors pin the original
  source without another protection call. Missing preparation registers unknown
  responsibility using the original subscription generation/revision, then seals;
  it cannot recreate a missing binding behind an initialized cursor. Unattended
  ended-Session discovery and native source deactivation remain separate work.
  [Retention planning](../specs/mqtt-replay-retention-planning.md) captures the
  committed anchor before reading the first strict consumer-floor page. New
  bindings register unknown responsibility before confirming their fresh tail;
  reversing these reads breaks admission safety. Strict snapshot reads reject
  inconsistent index witnesses and inspect at most limit+1 rows. Planning alone
  cannot delete content; replicated GC and retained repair proofs remain required.
  [Replay retirement](../specs/mqtt-replay-retirement.md) now has explicit proposal
  format 6 and Message System 15 journaling. It retires a complete committed
  anchor, retaining its exact digest/counters; equal prefixes cannot change the
  reference. Native quorum retry preserves the control intent, and incapable
  stores reject append/recovery. Pending decisions are not readable proofs or
  backup content. Journals survive original trim/restart, but do not materialize
  a pruned baseline or delete content. Product consumer admission remains unwired.
  [Typed retirement admission](../specs/mqtt-retirement-admission.md) checks the
  installed full authority and independently reloads captured/candidate anchors
  plus the latest decision. Stable source/Through commands preserve pending row
  identity; older retries reuse a newer committed decision without another append.
  [Reactor admission](../specs/mqtt-retirement-reactor.md) uses the bounded append
  queue and detached typed workers, preserving durable progress after observer
  cancellation without caching retry identities. [Routed admission](../specs/mqtt-retirement-routing.md)
  uses RPC 100 with full placement identity and fresh Slot checks around the reactor;
  successful local commits and idempotent retries request native voter refresh
  so idle replicas learn the decision without a later business append. The native
  sequencer supplies HW; scheduling is not a follower durability receipt. Missing
  refresh capability rejects local admission and post-refresh authority is checked.
  RPC 101 returns bounded historical selection under a stable fence and the exact
  captured proof. Serving-node binding, closed echoes and foreground gates survive
  gateway replacement. These internal ports trust ordered consumer permission;
  [Consumer production](../specs/mqtt-retirement-production.md) now reruns ordered
  retention each turn, validates a bounded whole-anchor selection and commits it
  through those ports. Continuations pin capture/floor, retaining increased
  permission conservatively while decreases or authority changes yield. App
  composes real Node ports. [Automatic maintenance](../specs/mqtt-retirement-scheduling.md)
  rotates copy/recovery/retirement through the same bounded worker; phase hints
  cannot mix. Reverse continuations pin capture/floor and strictly decrease.
  Commit counts are operation observations, never replica cleanup proof. Reopened
  three-node stores independently verify retired baselines. No new table/wire is needed.
  [Whole-anchor selection](../specs/mqtt-retirement-anchor-selection.md) scans at
  most 64 historical journals in one pinned view, below the captured anchor and
  consumer floor. Verified backward cursors survive restart/restore; a floor
  between anchors rounds down without requiring local shared bodies. This read
  supplies no permission to commit retirement or physically reclaim content.
  [Retired replay storage](../specs/mqtt-retired-replay-storage.md) applies only
  committed format-6 decisions. Table-2 System-2 links the exact cumulative
  baseline and a separate bounded deletion cursor; remaining suffixes retain
  their original counters/hashes. Repair/readiness distinguish retired obligation
  from retained bodies, and historical cuts reject newer retirement authority.
  Pruned backups use version 3; versions 1/2 keep their export bytes. Restore
  publishes the baseline/frontier only after suffix installation, deferring the
  redundant version-2 header frontier. [Recovery application](../specs/mqtt-retirement-recovery.md)
  explicitly uses RPC 99 v3: a pinned latest committed decision is applied before
  donor selection, with at most 64 primary rows per turn. Pending cleanup yields
  to later source passes, independently of finite journal-scan continuations.
  Versions 1/2 retain behavior; consumer admission and product wiring are pending.
  [Maintenance-tail planning](../specs/mqtt-maintenance-tail-planning.md) prevents
  idle copy/anchor/retirement feedback by proving every suffix position is an
  anchor or retirement, through captured HW in one snapshot (at most 64). Larger
  tails conservatively copy; later business copies all intervening controls. RPC 97
  reply v2 preserves the assertion; ordinary/error replies and requests stay v1.
  MQTT metadata facades route Session children by the frozen namespace/ClientID
  hash and source bindings by ordinary Channel ID or UID. Read RPC 106 requires
  a fresh Slot barrier and pinned primary/index snapshot; recovery explicitly
  selects a logical hash Slot. Writes require committed conditional results.
  [Inbox admission checkpoints](../specs/mqtt-inbox-admission-checkpoint.md) use table 26 System 1,
  command 74 and RPC 106 kind 21. Progress follows both canonical person UIDs;
  runtime deletion retains an invalidation with monotonic revision. Pinned reads
  expose the current directory generation separately from possibly stale progress.
  [Bounded admission turns](../specs/mqtt-inbox-admission-turn.md) reuse the pinned
  native Channel Ready marker at the same directory generation before scanning
  either UID. Each prepared/closed candidate commits progress independently;
  strict candidate witnesses fail on missing/stale rows. Real single-node cluster
  coverage joins the native projector, offline source preparation and first-message
  replay/accounting. [Prepared append fences](../specs/mqtt-append-route-fence.md)
  carry an optional exact route through fresh Slot reads and the durable sequencer;
  person directory deletion atomically advances that route. Only explicit fenced
  requests use Channel append codec 12, without lossy fallback.
  [Automatic append preparation](../specs/mqtt-inbox-appender.md) sits before the
  shared durable Appender under a private app composition gate. It admits native
  directory work once, advances bounded resumable pages and checks the exact final
  checkpoint/caller epochs before binding the current route. Offline first native
  SEND is covered; command/group paths and committed receipts retain their semantics.
  [Inbox establishment](../specs/mqtt-inbox-establishment.md) first commits UID
  qualification, then advances one bounded native directory page per call. Each
  candidate commits progress only after protected cursor preparation and all-replica
  replay confirmation. Lost replies and owner takeover retain starts; current
  intent and self-inbox permission gate the final receipt. Active option updates
  retain that qualification. Real single-node cluster coverage uses this path for
  an existing source, then admits a new source while offline without qualification
  fixtures. [Physical runtime deletion](../specs/mqtt-runtime-incarnation.md)
  retains table 3 System 1 authority floors; explicit recreation advances all
  authority versions, while late upserts and absent-runtime directory admission
  fail. Deletion atomically withdraws person-directory tasks/readiness and inbox
  checkpoints. Cold creation rereads actual committed versions even after success.
  [Runtime source reads](../specs/mqtt-runtime-source.md) use MQTT read kind 22 to
  pin that floor and the live runtime after a fresh Slot barrier. The exact key
  and floor distinguish physical recreation while ordinary routing changes do
  not; this is neither business-lifetime identity nor Will redispatch authority.
  Restore fencing, offline scheduling and full product composition remain required.
  [Inbox removal](../specs/mqtt-inbox-removal.md)
  use UID binding optional columns 29–32, separate from initial discovery.
  Empty initialization precedes monotonic ID/incarnation progress; completed
  normal removal needs its Session revision witness. Command 71 and binary
  snapshots retain it. Marked state requires matching writers/tools; it is not
  source-release or shared-content GC proof. InboxRemoval closes qualification
  before bounded cursor draining, commits per-source progress and retains exact
  inflight exchanges for ACK after unsubscribe. Cursorless bindings remain
  independent cleanup debt. App composes both halves; real single-node cluster
  integration covers backlog release and subsequent ACK without wire transport.
  See [Slot access](../specs/mqtt-slot-access.md); these APIs do not prove owner
  isolation, replica capability activation or safe restored-owner execution.
  Message System 12 materializes source-incarnation protection and copy receipt
  references. It clamps physical trim independently of logical history; protected
  reads retain HW and reject gaps. Local CAS is not replicated activation or copy
  proof. Every possible owner must support this guard before activation.
  Protected checkpoint absence/inconsistency is corruption across reads and
  mutations; raw writes cannot regress HW and suffix cuts share its commit lock.
  Explicit format-4 Channel controls now replicate initial source activation.
  System 13 retains the first manifest and protects its pending prefix; the
  covering HW commit creates System 12. Local CAS cannot fabricate the reserved
  `mqtt-log-v1:` generation. Committed backups require both projections and their
  exact identities. Channel's optional source facade now uses the ordered append
  queue for first activation and a checkpoint worker for committed confirmation.
  Repeated admission avoids another control, rechecks epoch/route/write fences
  and returns a separate subscription-start boundary. Source routing now uses
  Node/Channel RPC 93 and fresh Slot runtime-meta reads before/after activation;
  explicit caller epochs/route cannot be rewritten. The serving node never
  forwards again. Fresh point reads require codec 3 and quorum/apply confirmation,
  including absence; ordinary metadata cache/read semantics remain separate.
  Subscription projection and shared-copy transfer remain required; this
  capability cannot authorize SUBACK.
  Group source preparation now creates a recoverable unknown-boundary binding,
  reconfirms protection, saves one immutable start and initializes the Session
  cursor before activating the binding. Lost commit replies and owner resume
  retain that start; every completion rechecks intent and current permission.
  Its prepared result is not a subscription completion receipt. Inbox discovery,
  permission-incarnation ordering, shared recovery and removal remain required.
  Shared replay is message-domain table 2, never Slot message-body storage. Its
  atomic local copies normalize size hints and preserve original publication
  content; index 2 meters prefix ranges without reading bodies. Binary backup 2
  validates/rebuilds the shared keyspace without global-ID duplicates; native-only
  backup stays version 1. Replica storage is not cross-node durability or safe GC.
  Bounded replay transfer requires installed committed entry/proposal proofs and
  an independently accepted complete-content prefix. Native log digests omit some
  row fields, so the received page cannot supply its own recovery authority.
  Import can refill shared content after original-body trim, commits rows/meters
  and local progress atomically, and never advances source release or readiness.
  See [replay transfer](../specs/mqtt-replay-transfer.md); replicated accepted
  anchors and learner/migration scheduling remain runtime requirements.
  The Channel replay preparation facade checks recovered leader/epoch/route
  admission before and after a bounded checkpoint worker. It captures HW,
  confirms source protection and returns owned content without releasing history.
  Covered pages precede extensions so short-page replies can be retried. The Node
  facade and RPC 94 now perform fresh Slot reads before/after preparation, reject
  changed placement and preserve exact request/page fields across gateway swaps.
  A routed page alone proves no quorum copy. Copy coordination and body-free RPC
  95 independently derive the exact full-content prefix on current ISR voters,
  require the leader plus a strict MinISR majority, and recheck fresh membership.
  Receiver requests never advance HW; bounded copy receipts still require runtime
  admission into an accepted decision. Format-5 anchor controls now replicate a
  source/prefix/full-content digest and atomically retain canonical journal rows
  under Message System 14. Committed reads verify source and exact log proofs
  after original trimming; backups preserve committed entries and reject missing
  journals or mismatched proposal/entry versions. Quorum, restart and learner
  transfer preserve these controls. Typed sequencer admission now validates exact
  installed voters/learners and copy membership, chains accepted prefixes and
  derives a source/Through command identity. Pinned source/latest/command proofs
  keep retries independent of control IDs and original bodies; uncertain proposals
  retain their first row. An anchor-only tail cannot generate another idle anchor.
  The service now uses the reactor append queue and a typed append worker, with
  owned membership bytes and cancellation/lifecycle guards. Control completion
  advances durable progress without synthesizing a message or caching request IDs;
  observer cancellation cannot undo admitted durability. Node/cluster admission
  now rechecks fresh Slot authority around the reactor call; body-free RPC 96
  uses a closed 8 KiB codec and exact receipt echo. Received metadata always comes
  from the serving Slot read. Historical proofs keep their original authority;
  post-commit fencing withholds a reply without undoing durability. Planning now
  captures reactor HW and reads source/latest anchor in one pinned snapshot;
  a zero command skips only optional exact retry lookup. Node/RPC 97 surrounds
  this view with fresh Slot checks, preserving original proof bytes and a 4 KiB
  cap. Next ranges ignore local copy-ahead and idle anchor-only tails. Store repair
  now derives the expected prefix from each receiver's committed anchor inside the
  atomic import boundary; exports must reach that exact anchor within 256 rows /
  16 MiB. Original-body removal and restart preserve this proof; caller/donor hashes
  cannot substitute for it. Node/RPC 98 now routes exact target/donor intervals with
  fresh placement before/after and before import, separate four-slot receiver/donor
  admission and five-second deadlines. Stable migration write fences permit immutable
  recovery; changed fences suppress the receipt. Store planning now selects the next
  interval from one local frontier/journal view, verifies continuation coverage and
  scans at most 64 journals. Completion covers only the exact requested target;
  source copied-through never substitutes for missing replay content. Node/RPC 99
  composes this planner with target-owned recovery: four donors at most, 750 ms
  per donor inside five seconds, current leader/ISR before learners, and resumable
  donor rotation. Import retains its pre-import plan; only the next verified read
  reports completion. Replies carry exact request echoes and proofs within 4 KiB;
  RPC 98 carries bodies. Receiver admission and stable migration fences are reused.
  [Consumer reads](../specs/mqtt-anchored-consumer-reads.md) use Node/RPC 102,
  fresh placement/fence checks, a five-second deadline and separate four-slot
  storage admission without a queue. One pinned snapshot verifies the committed
  anchor and full-prefix endpoint before reading a bounded short page; original
  history is never a fallback. Each typed message is checked against its retained
  committed native entry/proposal; only explicit formats 4/5/6 mark a control.
  Payload lookalikes and SyncOnce alone cannot. RPC 102 v2 uses existing message
  codec 11, preserves immutable references and rejects v1 without downgrade.
  Replies echo the exact anchor and range. Reads
  grant no Session authorization, accounting, window admission or GC permission.
  Three-node integration verifies remote short pages after physical original trim.
  Active-source discovery uses `MQTTReadSourceOwners` (read kind 16, Node/RPC 106):
  pinned retention-index prefix seeks return at most 64 distinct Channel sources,
  independently of subscriber count. Preparing/Removing obligations remain visible;
  Removed/UID rows are excluded. Each sampled index witness must match its primary.
  Cursors follow encoded owner order, preserving source generations. This is a work
  hint, never a consumer-completion proof. Older read JSON stays unchanged.
  Replay workers use [tombstone discovery](../specs/mqtt-tombstone-source-discovery.md),
  `MQTTReadReplaySources` (kind 17), instead: bounded primary-prefix seeks include
  Removed bindings so final consumer departure cannot erase cleanup work. No new
  table/index/backfill is needed, and kind 16 keeps its existing meaning. The
  retention index still excludes Removed obligations. Old peers reject kind 17;
  do not downgrade. Source deactivation and safe tombstone pruning remain required.
  The replay usecase alternates bounded copy/anchor admission with round-robin
  replica recovery. Each target pins its accepted anchor and retains scan/donor
  hints across errors and newer anchors. Continued visits retain the detached
  continuation on failure; source/placement changes reset hints, never durable progress.
  Idle control tails do not create new anchors. App composition uses fresh Slot
  metadata and existing Node ports without a local authority fallback.
  One managed replay worker scans locally led hash Slots, retaining only one finite
  journal-scan continuation per Slot instead of a per-source cache. Work/errors
  yield to later sources; cold passes rotate phases, targets and donor hints.
  Partial budgets preserve unstarted entries, and source removal/Slot loss drops
  hints. Stop joins its exact run before restart/restore; three-node composition
  verifies automatic learner recovery. After original-prefix trim, native repair
  may advance only after a bounded follower probe matches an independent local
  exact identity under the unchanged frontier. LEO alone does not prove HW; the
  final proposal still carries missing commitment. This adds neither votes nor
  authority. Active migration probes attach optional
  replica-local readiness: a pinned read binds captured HW/latest committed anchor
  to independent replay coverage, with fresh complete placement/write-fence checks.
  Absent/unsupported evidence is explicit; source copied-through is never coverage.
  Ordinary diagnostics remain unchanged. Accepted-prefix planning pins the exact
  write fence while retaining recovered leader/data-plane authority; RPC 97 uses
  immutable recovery's fresh placement checks. Fenced coordinator turns only recover
  existing anchors, enabling background catch-up without admitting copies or writes.
  Planning uses native quorum read readiness, not `CommitReady`, which intentionally
  stays false after successful recovery under a write fence.
  Planned migration re-probes coverage before promotion/leader commit and before
  clearing the task fence. Failover selects a native leader first, then waits for
  replay recovery before clearing its fence. Missing coverage and native HW lag
  stay runnable without Slot writes. Graceful drain applies/probes source authority;
  active leader probes checkpoint recovered HW and request native tail propagation
  under the exact installed fence. This proves no source release or consumer GC.
  A real stopped-leader test verifies native selection, fenced content recovery
  from a surviving donor and resumed writes. Cached append routes refresh once
  on typed transport dial failure; ambiguous post-send outcomes keep their existing
  recovery rules. Candidate selection is explicit in this integration test.
  Explicit storage source release derives its boundary from an own committed
  anchor and verified local replay prefix under append/checkpoint ownership.
  It updates only System 12, preserves the anchor manifest receipt, revalidates
  older retries and allows replicas to skip intermediate local CAS revisions.
  Physical retention remains separately clamped. RPC 99 v2 explicitly requests
  source release after complete target recovery; v1 keeps ordinary recovery.
  The target rechecks fresh placement/fence immediately before storage release,
  and caller/server recheck before acknowledgement. Stable fences and learners
  are supported; cancelled or stale replies retain safe durable work for retry.
  The coordinator requests release on existing bounded replica visits and rejects
  absent/unsolicited acknowledgements. Consumer-proof GC and product lifecycle
  wiring remain required.
  Will obligations retain their original Session generation after replacement.
  Session transitions and old/new Will decisions commit atomically through the
  lifecycle command; quota termination resolves Will in its accounting commit.
  Generic CAS cannot change a referenced live Will or bypass its lifecycle. Server
  Will retry identities use message index 8 with publication metadata v2; native
  client index 4 remains separate and index 3 includes Will client-number history.
  Index 8 is removed with physical history deletion; a miss after an uncertain
  Will append is not proof of nonpublication. [System-16 receipts](../specs/mqtt-will-receipts.md)
  now retain identity/time/content SHA-256 atomically with keyed Will originals.
  Prefix trim preserves them and may derive a missing legacy receipt before
  deleting its original; suffix rollback removes only its matching receipts.
  Backup v4 includes committed receipts and their message-ID high water; all
  byte/stream imports preflight content, trim witnesses and target conflicts.
  [Routed reads](../specs/mqtt-will-receipt-routing.md) now use fresh Slot checks,
  recovered reactor HW, bounded checkpoint workers and exact-echo RPC 103.
  Three-node TCP/disk evidence covers renewal, original trim, restart and isolated
  warm-reader rejection. [Execution turns](../specs/mqtt-will-execution.md) claim
  exact detached rows. [Frozen preparation](../specs/mqtt-will-preparation.md)
  stores optional Will columns 35/36: Preparing, Prepared, Started and transformed
  body. Current policy gates resumable preparation; only a definite Started CAS
  grants dispatch through ordinary directory/append without repeated hooks.
  [Empty publication bodies](../specs/mqtt-empty-publication.md) are accepted only
  with validated MQTT/Will provenance. Webhooks may explicitly clear that body;
  nil replacement preserves it, and native payload validation remains unchanged.
  Real cluster coverage verifies empty QoS 0/1 commits/retries and frozen empty
  Will receipts after lost replies and permission revocation.
  [Started non-dispatch recovery](../specs/mqtt-will-started-recovery.md) joins an
  exact unissued -> Sealed journal transition with the owning node generation
  lock/older-boot fact, then fresh permission and a definite successor Slot CAS.
  [Attempt reclamation](../specs/mqtt-will-attempt-reclamation.md) runs only on
  journal pressure: one nonwaiting 16-attempt/750ms page requires fresh exact
  Published/Rejected or strictly newer execution rows. Missing, current and
  unknown records stay; cleanup supplies no retry proof and yields to a new turn.
  [Process acceptance](../reports/mqtt-will-pressure-races/README.md) covers the
  default 1,024-record cap in both topologies and applied CAS reply/canceled-page
  races. The latter retains the 750ms page limit with a separate 60s completion
  observation; one receipt takes 41.631s. No latency SLO, delayed uncommitted
  apply or failed authority-read starvation is qualified by these cases.
  [Proposal/commit/apply qualification](../reports/mqtt-will-raft-recovery/README.md)
  separates queued-before-RawNode, persisted-above-quorum-commit (three-node
  only), and committed-before-FSM Started commands. An unknown old claim grants
  no dispatch; a definite newer Started CAS may authorize one original while
  the old proposal remains queued. Captured-executor apply evidence and killed
  process counter prefixes remain distinct from other replicas and restarted
  counters. The cap-two/12-group fixture preserves 256 hash Slots; pressure is
  exercised after delayed FSM resolution, not concurrently against an in-flight
  older row. That slice leaves direct successor cuts and failed-read fairness
  unqualified. [Successor-CAS acceptance](../reports/mqtt-will-successor-recovery/README.md)
  adds exact second-generation queued, persisted/uncommitted and pre-FSM cuts,
  plus independent ClientIDs reaching actual full refusal/reclamation pages
  while the captured old/new reservations remain unresolved. Unknown reads retain
  evidence; this does not qualify failed-read fairness. Captured cap-two admission
  stays closed through killed-process counter collection and joined exit; only
  then may surviving nodes and the replacement boot use ordinary admission.
  Late pressure restores ordinary capacity after its unknown observation, so no
  liveness guarantee at a full unreclaimable journal follows. Paho manual ACKs
  flush in receive order: withholding an original also holds later pressure ACKs.
  Record that exact unfinished set and verify identity/PacketID/DUP on reconnect
  before final healthy quiet. Setup/convergence bounds are separate from runtime
  grant bounds and establish no latency SLO.
  [Failed authority-read fairness](../reports/mqtt-will-read-fairness/README.md)
  qualifies the existing overlapping cursor under actual Store deadline/canceled
  errors: a held 16-candidate page retains capacity; resuming cursor advancement
  reaches an independently calibrated page-external terminal and ordinary pending
  publication without restoring reads. Four cap-32/one-group cases keep 256 hash
  Slots, preserve current recovery and original PacketID/DUP replay, and retain
  killed-process effect prefixes. The exact private nonadvancing-cursor negative
  fails the business receipt after continued full refusal/errors. Completion
  observations do not extend runtime deadlines. This is not default-cap or
  multi-group scheduling, full-unreclaimable-cap liveness, issued terminal recovery
  or shared-storage admission; no business repair was needed.
  [Append admission](../specs/mqtt-will-append-admission.md) adds version-2
  Admitted -> AppendIssued at the origin router before local admission or remote
  forwarding. Its trusted callback never crosses RPC or reaches accepted writers;
  routing retries reuse only the exact issued attempt. Reserved/version-2 Admitted
  may seal; unknown AppendIssued/version-1 Admitted remain positive-only, including after
  source death. Only trusted synchronous whole-invocation non-submission can seal
  an exact same-boot issued attempt. Fresh target absence, later denial and elapsed grants resolve no
  unknown append. Single-node cluster composition verifies original identity/time after
  lost observation and revocation, including real Webhook replacement. Uncertain
  append-issued terminal recovery,
  replica receipt transfer and whole-channel deletion/restore remain pending.
  The optional `store.WillReceiptLookup` exposes
  checkpoint-pinned `channel.WillReceipt` values, including after trim/reopen;
  adapter absence/errors never grant retry authority. Expired task leases alone cannot discharge an
  append with an unknown outcome; see the
  [Will execution failure inventory](../specs/mqtt-will-idempotency.md#execution-recovery-constraints).
  Setup reserves its 79-byte identity tail. Server lookup requires the original
  committed proof and fails closed without its capability; prefix strings alone
  confer no server identity. Product execution and retained-proof lifecycle still
  need complete fencing and lifecycle wiring.
  Session/subscription Slot writes fence owner and revision atomically; repeated
  subscription options preserve delivery generation, and exact retry uses the
  child's own last-mutation revision. These storage primitives do not prove source
  protection or permit product activation. Per-source backlog accounting updates
  the Session quota aggregate atomically and can durably terminate an overflowing
  Session; it never advances window admission or contiguous completion. Window
  commands separately persist immutable references and ordered outstanding links.
  ACK frees only its exchange and keeps earlier gaps; lifecycle CAS cannot reset
  same-generation delivery counters/allocators. A stored window is not permission
  for an unfenced socket to send.
  [Acknowledgements](../specs/mqtt-outbound-acknowledgements.md) uses the current
  local Owner and authoritative Session/inflight point reads. At most three
  command-70 proposals share that scope after definite rejection, requiring a
  newer parent revision and the same immutable exchange. Unknown write outcomes
  never retry. Caller-captured cursor/PacketID/DeliveryOrder must all match; a reused ID conflicts. Completion needs no current subscription grant,
  so ordinary unsubscribe preserves old exchanges. Absence is an explicit read
  result, never a delivery receipt; lost replies reconcile without double writes.
  [Outbound gateway binding](../specs/mqtt-outbound-gateway.md) captures exact
  exchange identities before enqueue, retains no bodies, and bounds connection
  sends by Receive Maximum/1024. Concurrent sends yield; attempted orders cannot
  retransmit on the same connection. Negative PUBACK completes; unknown IDs add no
  credit. Writes and ACK failures close without discarding durable exchanges.
  This adapter trusts caller admission/content/permission proof. Product scheduling,
  listener composition and full recovery acceptance remain required.
- [MQTT inbox directory discovery](../specs/mqtt-inbox-directory.md) uses read kind 20 on RPC 106, routing by UID and scanning the existing membership primary key. Pages retain all types/tombstones, follow encoded length/bytes/type order, and never use mutable activation or personal visibility. Each page is pinned after a fresh authority barrier; this is not a multi-page snapshot. UID binding checkpoints use the same 4096-byte ID bound and preserve it through backup/restore; long checkpoints require matching binaries/tools. Future person sources still require committed UID registration followed by qualification/protection before first append; the current asynchronous directory task is insufficient. No new table is introduced.
- [Inbox source preparation](../specs/mqtt-inbox-source-preparation.md) prepares one canonical person channel for one durable UID qualification, including offline Sessions. Source responsibility commits unknown before the boundary capture; command 82 initializes a cursor using the current stored owner/revision. No local connection scope or socket authority is created. Closed qualification/intent or ended/replaced lifetime skips new admission while retaining old debt; an expiry timestamp alone is not termination proof. This primitive does not implement initial directory projection or the future first-append handshake.
- Replication peer queue length is not runnable work: Channel in-flight ownership
  and earlier exchange kinds may block every item. Scheduling checks the same
  selection barriers as batching, and exchange release wakes blocked classes.
  Otherwise empty owners can repeatedly reschedule and allocate without sending.

- [User/Channel Send Ban](../specs/user-channel-send-ban.md) separates UID-owned
  global restrictions from source-Channel restrictions (both person directions).
  Mandatory policies use fresh Slot barriers and request-scoped node-batched
  reads; TTL applies only to auxiliary membership facts. System identities and
  plugins cannot bypass bans. Explicit policy writes are atomic, versioned and
  independent; credential/ordinary metadata writes preserve them. Format 2
  requires matching binaries. Registered format-1 data now upgrades before
  startup through verified cold backup and resumable conversion; mixed binaries
  remain unsupported. Cross-ingress, non-replica, leader loss and isolated-leader rejection
  and single/three-node restore have process-level evidence. Real plugin processes
  also verify bans, restricted hook mutation and the in-flight boundary. The PDK
  SendResp has no reason field: rejected SENDs return RPC errors with public
  protocol reason codes, not successful zero-ID responses. Remaining fault-matrix
  and performance qualification remain pending. See the [implementation report](../reports/2026-09-24-send-ban-implementation.md).

- A full SEND shard can coexist with low aggregate gateway queue pressure.
  The natural failure's single-session shards retained32 active records for
  about1.25s; another225–228 admissions exactly filled the256-item queue.
  Native waits were for append results. Preserve unfinished waits and freeze
  admission evidence before teardown; completed-only maxima miss active work.
  Linux engine `BytesPerSync=0` selects Pebble's512KiB default, not disabled
  range writeback. See the [shard timeline](../reports/2026-09-27-send-ban-shard-timeline.md).

- A same-binary 5,000-Channel / 4,500-SEND/s diagnostic passed with no injected
  delay and reproduced EOF 1.59 seconds into repeated 380-ms message-WAL
  completion holds. The rejected shard's 38 queued + 218 new admissions exactly
  reached 256 while a 32-record batch remained occupied. Real syncs still ran;
  injected sleeps and native syscalls are separate evidence. This establishes
  sufficiency of slow completion, not the physical cause of natural sync stalls
  or a production repair. See the [controlled window](../reports/2026-09-28-send-ban-sync-window.md).

- A full 30-minute kernel-observed SEND run passed despite sampled message-WAL
  page-writeback, journal and block-I/O waits. Bounded thread/FD snapshots locate
  kernel wait stages, but repeated snapshots can be different syscalls and the
  selected pressure peaks are not a whole-run latency distribution. A wait symbol
  alone does not establish the earlier EOF cause or qualify an uninstrumented
  run. See the [kernel observations](../reports/2026-09-28-send-ban-kernel-waits.md).

- Raising SEND batch cap from32 to128 did not remove the controlled WAL-hold
  EOF. Both runs kept256 queued records per shard; the larger active batch
  increases total outstanding work and is not an original-load qualification.
  Rejected32-arm batches held only15/18 records, while128-arm batches held128;
  all exact queue balances reached256 during occupied handlers. Individual Go
  wait spans are not entire handler durations. See the [batch boundary](../reports/2026-09-28-send-ban-batch-boundary.md).

- Compaction throughput alone does not explain sustained gateway queue closure.
  A same-binary diagnostic control completed30minutes, while16MiB/s compaction
  pacing still failed with slow WAL and a full session shard. Pacing also changed
  background progress; do not promote it as a repair or infer causality from one
  pair. Keep original-load, uninstrumented qualification separate. See the
  [controlled comparison](../reports/2026-09-27-send-ban-compaction-pace.md).

- Exact proposal phases locate a controlled slow round at about 1.145 seconds:
  about 378 ms before peer exchange, then 767 ms in exchange; local storage
  proceeds concurrently. All twelve selected peer submissions find sixteen
  observed open flights, and eighteen matched store calls spend 97.5–99.9% in
  commit-coordinator result waits. Such waits include queued and executing time,
  not a proven sequence of particular physical commits. There is no separate
  foreground HW disk commit after quorum. Any pipeline repair must count queued,
  executing and unpublished results in one fixed outstanding budget and retain
  fresh permission, Channel order, ACK order and durable-before-success. The
  natural physical I/O cause and R2/R6 qualification remain open. See the
  [proposal dependency evidence](../reports/2026-09-28-send-ban-durable-phases.md).

- Separating routed admission from result publication does not transfer all
  ownership to one drain. OrderedSubmitter joins delegated calls and callbacks;
  Group still owns writes that outlive a canceled routing result, while Gateway
  must retain capacity for completed results awaiting ordered ACK publication.
  The optional ordered module is not wired into product entries yet; its
  contract tests do not qualify the original SEND pressure run.

- Permission envelope admission is shared by local and remote reads. A typed
  busy result can travel in a successful transport RPC; transport error counters
  alone cannot prove admission success. Pressure evidence must separately retain
  the permission admission/busy histogram count delta. The 5,000-channel
  diagnostic has reproduced these rejections; sustained qualification is pending.
  Admission now permits at most 128 executing and 1024 waiting envelopes, with
  queued undecoded bytes capped at 16 MiB. Every concurrent send issues its own
  envelope, so the waiting count must cover a full worker burst (256 unpaced
  senders overflowed a 16-slot queue at 500 SEND/s in CI). Waiting precedes
  decoding, lasts at most 2 s or caller cancellation, and never reuses a pre-wait
  policy result or adds RPC retries. Full saturation still returns busy.

- Backup Controller CAS reads must observe this adapter's completed mutations
  before lease cleanup: a follower's older local snapshot can hide a committed
  archive-operation lease. The adapter waits boundedly for local visibility,
  without another RPC, and preserves no-op revisions and caller cancellation.
  A fresh format-2 data root may contain only a pre-mounted `backup-repository`
  directory/symlink; this exception never adopts an unregistered live database.

- Send permissions belong in `internal/usecase/message` before append;
  `pkg/channel` stays business-rule free. Mutable recipient metadata and delivery
  tags are authoritative at their owning Slot/Channel leaders. Remote caches must
  not become permanent subscriber or ownership authority.
- Durable commit and delivery are separate outcomes. Committed replay recovers
  asynchronous effects; its cursor is only a progress hint, and losing it may
  duplicate replay. Delivery, RECVACK, webhook completion, and business execution
  are not implied by SENDACK.
- SENDACK metrics retain the fixed `system_busy` reason for bounded admission
  pressure. Incomplete online-delivery warnings carry exact uint64 `messageID`
  and `messageSeq` from the immutable plan; these identities never become metric
  labels. A matched warning explains terminal delivery failure, not lost durable
  storage or a confirmed root cause.
- Gateway receive ACK and session-close feedback use the Online Delivery
  runtime FeedbackHandler directly. App binds the optional port; gateway owns
  frame mapping and the runtime owns exact-session ACK cleanup. The temporary
  delivery usecase and committed-event compatibility entry have been retired.
- Online delivery preserves per-Channel order through bounded queues. Presence
  routes are volatile, UID-authority-fenced projections; concrete sessions remain
  owner-local. Authority changes require bounded reconstruction before an empty
  route can be treated as offline, never a scan of every session.
- Legacy cold presence recovery coalesces UID proofs by the five-field distributed
  identity, excluding local revision/AuthorityEpoch counters. Sixteen caller-owned
  cohorts bound retained keys to 8,192 and owned UID clones to an independent
  128 MiB (32 MiB per new subset), matching the node-wide 16-round owner-read
  gate; these byte budgets do not describe all presence/RPC heap.
  The original 512-UID/256-target page fits maximum 65,535-byte stored identities.
  Larger arbitrary lookup strings can now remain explicitly not ready. Quota
  waits hold no partial keys; owned proofs publish/release before joining old
  flights. Successful completions require a fresh Directory read, so FIFO
  eviction remains unknown, never fabricated offline. Failed completions can
  directly propagate their typed failure. Follower cancellation is isolated;
  canceled leaders leave live followers typed not-ready under the existing outer
  retry policy.
- Presence Controller format 2 commits against a frozen semantic member/voter
  cut instead of unrelated logical revisions. It includes removed tombstones
  and exact addresses, join states and roles. First activation alone may start
  with zero M/stamp, under the existing one-way node lifecycle, non-reusable
  NodeID/endpoint and external drain contract; it does not certify pre-upgrade
  removed-owner drain or arbitrary pre-activation raw-state ABA. Once active,
  every semantic roster mutation advances persisted high water. A stamp newer
  than M keeps old G closed even when the roster returns to its previous value;
  Ensure compares observed M/stamp and commits a new M before reactivation.
  Claims retain per-slot predecessor/mapping CAS. Actual capability format 2,
  complete owner coverage, snapshot rollback rejection and missing-stamp
  failure remain required. Health and unrelated slot progress do not change
  that semantic cut, and no new SEND retry or larger deadline is granted.
- Rare Presence control reads use leader quorum ReadIndex plus successful durable
  apply, without appending empty log entries. The 64-token bound includes issued
  canceled requests until their Raft context retires; requests retain no parent
  context values. Current-term commit is required before issue, and unsupported
  peer-forwarded ReadIndex messages are rejected. Stop, known leadership loss and
  apply failure end pending reads without waiting for unrelated configuration work.
  An unchanged Ensure may return M from its fresh read cut without another write;
  owner/roster changes and generation claims still require actual commit receipts.
  This mechanism does not guarantee the same cold-control latency on every host.
  Claim mutations instead use the last materialized FSM cut only as a proposal
  basis. Their full roster/M/boot/mapping/predecessor CAS still runs at apply;
  success requires that command's own majority-committed durable apply receipt.
  They do not need a separate ReadIndex before the fenced write. Read-only Get
  and potentially unchanged Ensure retain their fresh quorum-read proof.
- Full Presence uses a committed per-Hash-Slot generation G and owner-set epoch
  M; diagnostic revision/AuthorityEpoch and random boot identities cannot order
  generations. Begin and receipt promotion share an owner Slot lock. Pending
  CONNECTs never block scans. All required owners, including non-data nodes,
  must end bounded pages before Complete can prove an absent UID offline.
  Unknown/old peer capabilities, missing pages, cancellation and capacity failure
  stay not-ready; node health does not prove owner fencing. Production activation
  requires protocol support across Controller participants and ingress owners.
  Self capability proof binds the configured Join advertisement or static voter
  endpoint, falling back to the listener only without a configured self endpoint;
  a relay/NAT membership address need not equal the socket listen address.
  TTL-expired known identities enter a separate bounded suspect ledger rather
  than becoming false negatives; only real owner activity refreshes LastSeen.
  The 8,192-identity / 128 MiB suspect ledger and independent decoded-page credits
  exclude live Directory/index storage, wire buffers, allocator overhead and RSS.
  Suspect table structure retains its logical 256-byte-per-identity high-water
  debit across partial deletion; only live payload/row debits return immediately.
  Empty or retired generations drop both tables before returning structure credit.
  This conservative ownership allowance is not an exact Go allocator measurement.
  Full owner Begin/Page/End/ReadUIDs and Controller Get inherit the original
  caller budget and cancellation; exact Abort cleanup and durable Ensure/Claim
  retain independent execution. Forbidden page receipts fail at their flag before
  identity strings can be decoded outside the result ledger.
  Independent owner Begin checks overlap through at most four joined workers per
  scan. Claim and Begin share sixteen node-wide actual-provider permits; waiting
  workers start no owner timer. Admitted owner deadlines never refresh; valid
  late cuts retain cleanup ownership until actual provider return and exact Abort.
  Ordinary backup restore retains Controller G history; replacing every Controller
  disk with an older image has no external anti-rollback proof in this protocol.
- SEND permission RPCs compare semantic Slot authority and derived Hash Slot,
  not another node's diagnostic Controller revision. Receivers retain their own
  nonzero AuthorityEpoch across the fresh barrier/snapshot to reject observed
  topology ABA. The epoch comes from the same immutable local publication, stays
  stable for revision-only updates, never crosses the wire and does not replace G.
- Every online route, including advisory EVENT hints, must preserve device ID,
  flag and level along with the exact owner/session identity. The final session
  fence rejects a route with missing or stale device fields.
- Presence Directory snapshots count and fill one call-owned route backing per
  single-target read (including recovery readback), or one per shard for grouped
  reads. UID input order, duplicate UID entries and per-UID identity sorting are
  preserved. Sorting must not allocate one temporary result per online UID;
  returned snapshots must never alias mutable Directory state. This reduces
  allocation work without changing proof residency, authority fences or recovery
  admission limits.
- Post-commit handoff reserves bounded capacity before append and may reject busy
  work before durability. Once committed, SENDACK completes independently of
  best-effort terminal delivery/plugin/webhook failures. Completion and capacity
  release must match the exact item, sequence, and attempt.
- Plugins are node-local and disabled by default; UID plugin bindings are Slot
  metadata and do not prove a compatible executable is running. Plugin sends use
  `message.App.Send`; PersistAfter runs on the Channel owner. Wire contracts live
  in `pkg/plugin/pluginproto` and preserve go-pdk field compatibility.
- `webhook.before_send` runs after permissions and Send plugins, before submission,
  for every send mode. Explicit denial and parent cancellation cannot fail open.
  Retries may repeat callbacks; handlers use sender/source/client-number identity,
  and callback approval does not prove a later commit.

## Operations and data safety

- The Manager browser console verifies server authentication before mounting its
  login form or any management page. When disabled, show setup instructions
  even for direct backup links and browsers with a previously saved session.
  Only `GET /manager/auth-status` remains registered on the Manager listener.
  All management API operations, including the MCP transport, are denied.

- Backup node RPC v2 carries explicit repository references, never credential
  ciphertext. Each target resolves the complete repository identity and exact
  credential revision from its local Controller mirror before any effect.
  Missing, stale or rotated credentials fail closed; v1 requests are rejected,
  so backup participants must be upgraded together.

- Product HTTP is a trusted service-side boundary; application backends own caller
  identity and authorization. Manager, Debug, Bench, and MCP are separate privileged
  surfaces. Bench setup uses gated `/bench/v1/*` APIs and a bearer capability when
  remotely reachable. Operations MCP uses its own token and read-only tool boundary.
- Documentation Debug and node-transport inventories follow complete Go registrations
  and aliases; partial Go test maps do not define the complete catalog. The retained
  SEND attempt query requires a non-empty `bench.api_token` even when compatibility
  Debug routes permit an empty token.
- Gateway token authentication compares the stored UID/device Token exactly;
  Product HTTP credential updates have no expiry field and JWT `exp` is not
  interpreted. Application backends own expiry, rotation, and revocation. Device
  quit clears the stored Token and schedules matching handling-node connections
  for closure; verify revocation and live connection closure separately.
- Gateway direct/PROXY v1/v2 auto-detection accepts unverified peer address assertions
  when `proxy_protocol_trusted_cidrs` is empty. A nonempty list admits only configured
  proxy peers. These addresses are diagnostic inputs, not built-in token or message
  permission authority.
- Browser-facing Manager message IDs are decimal JSON strings to preserve 64-bit
  values. Manager message deletion advances the Channel retention boundary
  inclusively through the selected sequence, including earlier messages outside
  the displayed filter. Confirmations must make that scope clear.
- Backup configuration is Manager-owned Controller state. Saving a plan does not
  verify repository connectivity; only the exact successfully probed revision is
  schedulable. `COMPLETE` publishes an archive. Restore is a same-identity,
  whole-cluster maintenance operation requiring all current replicas to stage and
  verify data before activation. See [backup and restore](BACKUP_AND_RESTORE.md).
- Restore admission consumes its complete unchanged, unexpired archive lease in
  the same Controller CAS that publishes ActiveRestore. The active job protects
  its source archive through the existing in-use gate. Failed admission cleans
  up only unchanged captured lease authority; a secondary cleanup failure cannot
  turn an unknown commit into a definite conflict or mutation-retry permission.
  See [response contract](../specs/restore-admission-response.md).
- `DATA-FORMAT.json` identifies immutable node-root format and creator provenance;
  nonempty unregistered directories are rejected before writable engines open
  and must never be automatically adopted or rewritten.
  it does not certify all proposal/RPC capabilities. Format-changing features need
  matching runtimes and feature-specific deployment checks. Where required,
  rollback restores the complete previous generation, not old writers on new rows.
- `wkcli` is the public operator utility; `db` import writes offline stores.
  Original v2 migration uses complete immutable cold backups and a fresh native v3
  generation. Source capture, archive integrity, independent offline verification,
  runtime replica recovery, and API/SDK acceptance are separate proofs.
- Migration source preparation keeps its sealed `workflow/PREPARED` checkpoint;
  archive reconstruction uses `workflow/ARCHIVE_PREPARED`. Reusing one workspace
  must preserve both immutable receipts and still rebuild archive proofs.
- Migration exclusions, conflict choices, and lossy mappings require explicit,
  capture-bound decisions. Preserve original bytes and independently rebuild proofs;
  diagnostics or majority copies alone do not certify historical ACKs. Changed or
  unused approvals fail. Cutover after resumed source writes requires a new stopped
  generation. Follow the [migration runbook](../superpowers/runbooks/v2-to-v3-migration.md)
  and [offline rehearsal guide](../../scripts/migration/README.md).

## Performance, release, and automation

- Alibaba Cloud Lease reads availability, images, and host prices in batches
  of at most two independent offers with separate ECS clients. The pinned SDK
  clears RPC headers per request. Discovery joins evidence in catalog order
  before choosing a price and retains the ten-minute quote lifetime.
- Alibaba Cloud Lease quoting refuses expired EIP billing evidence before
  contacting provider APIs. Refresh the evidence version and UTC expiration
  after checking the official Hangzhou retention rate and direct-ECS waiver
  conditions. Keep the full-Lease plus cleanup retention reserve even when a
  waiver applies.

- Foreground MQTT point reads may repeat once when the Slot proxy discards a
  stale-route result. The retry uses the same caller context and fresh routing
  and authority checks. Recovery scans and subscription writes are separate.

- Unreleased Changelog entries use the same standard category headings as
  versioned releases. OpenAPI descriptions stay concise and put detailed
  operation behavior in the bilingual operation-semantics registry before
  regenerating the reference pages.

- MQTT Session transition observations retry only `proxy.ErrReadStaleRoute`
  within their existing deadline. Other read errors or missing Sessions terminate
  observation and fail; pending/inflight, offline and owner-drain proofs remain exact.

- MQTT recovery fixtures must distinguish cluster/Slot readiness from the
  Channel's bounded quorum recovery: repeat only `ErrNotReady` with the same
  authority/request and a fixed deadline, then assert exact recovered content.
  A learner-missing-content fixture must activate protection before appending
  a real business message; an activation-only anchor can already be covered.
  Foreground confirmation can repair replicas before yielding for another
  replica's checkpoint; hold the intended learner's recovery port until its
  real missing coverage has been observed, then resume normal composition.
- Exact post-failover sequence fixtures wait for committed authority-promise
  activation before expecting leader changes to consume no log positions.
  Caller return or a fixed number of scheduler yields does not join background
  completion: use the actual read-cycle or permit-retirement boundary.
- Recovery HTTP tests keep a stable send body/idempotency key and retry only
  `503 {"error":"retry required"}`. MCP initialization retries only bounded
  `503` responses whose public code is `mcp_owner_unavailable` or
  `mcp_state_changed` and whose `retryable` field is true; authentication,
  disabled state, other responses and transport failures fail immediately.
  The sequence-contiguity history proof uses its existing 15-second read bound
  for the exact `503 unavailable` recovery response; successful pages must
  immediately satisfy contiguous positions and every acknowledged identity.
- Recovery FIFO coalescing and shared-batch cancellation fixtures use prepaid result providers: the legacy
  sixteen-original-call result cap legitimately dispatches single queued calls
  when each prior caller retires separately. RPC trace completion likewise
  preserves an unfinished request-write span when the response beats the local
  socket write return; a successful call does not invent that completion.
- `wkcicheck integration` runs internal/pkg package processes serially so real
  cluster fixtures and fixed latency gates do not compete with unrelated test
  processes. Their workloads, latency thresholds and timeouts remain unchanged.
- Authenticated Webhook E2E performs its first warm receive before injecting
  callback failures. Its receive-failure diagnostics run afterward under a
  separate five-second read bound; missing delivery must be attributed from
  captured state, not from SEND acceptance or a later passing rerun alone.
- Nightly E2E shards provision pinned Node.js. `cmd/wkcicheck` installs locked
  MQTT.js quickstart dependencies only on its selected shard; installation
  failure stops before product tests. Direct scenario runs retain the documented
  `npm ci` prerequisite.

- Verify build source identity separately for nested Git worktrees: Go 1.25.11
  VCS detection recognizes `.git` directories, so a worktree's `.git` file can
  produce the outer repository's revision stamp. For exact-source E2E evidence,
  build a clean detached checkout with its own `.git` directory, verify revision
  and binary digest, and supply the binary explicitly through `WK_E2E_BINARY`.
- Bound queues, workers, retained bytes, fanout, and runtime residency at the
  expected scale. Conversation reads must not activate runtimes or mutate
  memberships. Runtime replica counts are not durable business-Channel counts;
  healthy idle eviction can lower them.
- Product goroutines launch through fixed `pkg/goroutine` tasks or audited,
  registered pools. Keep lifecycle ownership, cancellation, and shutdown joins
  explicit; do not add unmanaged goroutines or pools.
- Diagnose with metrics, then bounded profiles and one-variable experiments.
  Separate host, load-generator, and product costs. Offered QPS, short diagnostics,
  rejected windows, missing telemetry, OOMs, or process restarts cannot establish
  production capacity or release qualification. Keep exact source/artifact identity
  and required workload evidence; see [performance triage](PERF_TRIAGE.md).
- Fixed-arrival diagnostics must retain every planned ordinal, including driver
  queue residence, rejected dispatch and incomplete work. Bounded queues keep
  transient connection occupancy from silently changing the offered population;
  scheduled-to-completion monotonic latency still includes all queue delay.
  Preserve actual rendered TOML and full metric bodies for independent replay,
  normalizing only predeclared exact fixture addresses/paths. A failed same-binary
  repeatability control prevents attributing a candidate comparison; keep failed
  populations and original performance thresholds unchanged.
- Mixed SEND benchmark `stage-*` and `channel-*` diagnostics subtract registry
  snapshots taken after warmup and after measured handlers complete, before
  projector drain. `ResetTimer` alone never resets Prometheus counters. These
  completion-window observations have different populations (SEND items versus
  Channel batches); compare sample counts and never add stage percentiles.
  Metadata-create batch counters remain lifetime diagnostics, including warmup.
- PR append and mixed SEND gates retain their own bounded before/after counter
  windows through `pkg/bench/counterwindow` (integration-only). Append opts into
  physical-batch histograms and the existing 1/32 sampled replication observer;
  all three nodes share one registry. Setup/calibration are excluded, completion
  is not a passing verdict, and an earlier gate failure prevents later windows.
  Preserve original order, load, assertions and failure exits; see the
  [workflow catalog](../../.github/workflows/README.md#fixed-linux-send-diagnosis).
- The original mixed SEND qualification also arms a rolling trace and bounded
  one-second counter ring after warmup. Six over-400 ms completions in a planned
  500-arrival cohort trigger one export with two seconds of follow-up. The three
  60-second gate verdicts remain authoritative; profiler overhead is explicit.
  Go's 32 MiB/15-second retention settings are hints; exported trace bytes are
  independently capped at 64 MiB. See the workflow catalog for collection bounds.
- Release scanner bootstrap uses the fixed official Trivy GitHub archive and
  checksum assets with reviewed SHA-256 pins before candidate builds. Vendor
  redirect availability is not a release dependency; both architecture scans
  and the existing CRITICAL/HIGH rejection policy remain mandatory.

- Release completion includes signed native package publication and exact-version
  public APT/RPM verification. Server and CLI artifacts share build identity;
  required same-tag acceptance gates precede publication. Follow
  [RELEASING.md](RELEASING.md); Docker or GitHub assets alone are incomplete.
- Public documentation lives in `docs-site/`; `docs/` is engineering knowledge.
  Publish bilingual routes together and derive current versions from their canonical
  manifests/Changelog. Historical SDK or benchmark receipts do not certify newer
  artifacts. Keep public contracts separate from private interface inventories.
- iOS EasySDK 1.2.0 provides typed stream options and `onCustomEvent` callbacks;
  native SwiftUI examples retain listener tokens and use independent peers.
  Public package consumers and native streaming have separate release receipts.
- Android EasySDK 1.1.0 tutorials use the shared EasySDK manifest and expose
  `createInstance()`, stream SEND options and custom EVENT callbacks. Each peer
  initializes once; destroy does not reset its identity. Stream projections merge
  UTF-8 byte offsets, while trusted backends append events and authorize history
  recovery. New Maven/API 34 evidence does not replace historical four-platform runs.
- Public onboarding follows Docker single-node cluster → Chat Demo exchange →
  platform SDK integration. Tutorial screenshots depict real versioned runs;
  keep original captures and bilingual numbered captions aligned through
  [the capture guide](../../docs-site/TUTORIAL_SCREENSHOTS.md).
- Channel read RPCs classify typed temporary dependency transport failures before
  serialization using the existing not-ready code. Nested Slot-authority connection
  loss must not degrade into generic text and ordinary HTTP 400; unknown text,
  storage failures and caller cancellation do not acquire retryability.
- Read [workflow contracts](../../.github/workflows/README.md) before invoking
  Actions. `ci.yml` is the only pull-request gate and `ci-ok` its only required
  check; the Review Agent, Issue Agent and Cloud Simulation workflows were
  retired in November 2026. Named checks are defined only by
  [`cmd/wkcicheck`](../../cmd/wkcicheck/main.go); focused Skill tests are
  cataloged only in [.agents/skill-tests.json](../../.agents/skill-tests.json).
- GitHub-hosted runner allocations differ mainly in disk speed: AMD EPYC 9V74
  runners showed ~3.5x slower writes and a 164 ms median channel-append p99
  versus 7 ms on EPYC 7763 (388 runs, Oct-Nov 2026). Hosted-runner results
  detect regressions (tmpfs data, allocations per operation, same-runner A/B);
  they never certify absolute capacity, which needs fixed hardware.
- Script integration `repoRoot(t)` also admits top-level tests to the bounded
  parallel scheduler. Resolve it before creating command contexts, starting
  processes, or allocating time-sensitive resources; queue time is not part of
  a process deadline. Output-retention fixtures must observe streamed evidence
  before injecting termination, independently of interpreter startup latency.
- Direct-lab Start-order acceptance runs real Bash and SSH key generation, so
  it belongs in the integration tier. Its controlled fixture injects all four
  control-tool paths; unused gate/bundle tools fail if called and append to the
  exact operation trace. This avoids unrelated helper builds without weakening
  acquisition ordering or private artifact checks. Other legacy direct-lab
  cases still need a separate process-boundary audit before reclassification.
- Local threshold profiling defers HUP/INT/TERM between background request
  launch and complete PID/file registration, then immediately joins its owned
  requests and seals interrupted evidence. A successful helper exit alone does
  not prove HTTP cancellation. Empty cleanup arrays must also work under Bash 3
  nounset; signal regressions use real requests at fixed registration boundaries.
- Local repair and the Deployment Action share `scripts/cloud-deployment/deploy.sh`
  for host activation, bounded readiness, and typed outcomes. Behavioral tests
  execute that entry with fake adapters; Go `clouddeploy` owns pure contracts
  and validation, not a parallel test-only execution model.
  Slow runner links can use the existing Lease diagnostic identity to stage
  only the public bundle. Activation checks the archive size and SHA-256
  before reuse and relay. Runtime credentials stay on the ordinary upload path.
- New immutable chat-lifecycle requests may lower `request_budget_limit_micros`
  below the CNY 1,500 default while retaining the exact CNY 150 stop reserve.
  Existing RunPlan/Lease fields carry the envelope; formal consumers authenticate
  the original caps and remote `wkcli` enforces the admitted stop. Old released
  continuation proofs remain default-only. The bundle builds `wkcli` from product
  source, so changing control alone cannot make an older default-only product
  accept a lower envelope. This is not a cross-request ledger or paid-start grant.
- Paid chat-lifecycle orchestration needs one exact open, unlocked tracking Issue
  before procurement. Read-only startup validation cannot promise future write
  permission. A pre-clock failure label alone does not prove the deadline elapsed:
  terminal unit state, SSH failure and deadline expiry must remain distinguishable,
  with diagnostic evidence captured before terminating the unit. Missing evidence
  leaves the original cause unknown.
- `systemctl show --property=Job` can render the uint32 zero job ID as `Job=`.
  Both pre-clock parsers treat that explicitly present empty value as zero while
  preserving its raw digest; missing/duplicate fields remain invalid. Nonempty
  IDs are bounded decimal uint32, including leading zeros. Shell rejection uses
  explicit exits so Bash 3 and Bash 5 make the same decision.
- Released pre-clock continuation is an explicit single new start, not a runtime
  retry. Its original first rehearsal must be the immediately preceding run of
  the same numeric protected Workflow, both attempt 1, with exact authenticated
  Acquire/Release/zero evidence. Carry the full admitted Quote as a conservative
  request reserve; it is not an actual bill. Missing historical authority blocks
  new procurement/qualification, never cleanup of an already-owned Lease. A
  retained same-request cleanup/complete producer cannot reset its budget to zero
  by omitting the predecessor input. Retention-limited Artifact discovery is not
  a permanent cross-request ledger.
- Paid cloud creation requires exact start authorization and a bounded cost envelope.
  Deployment, diagnosis, status, or cleanup does not authorize buying resources.
  Preserve immutable Lease expiry and exact resource identity. A run is released
  only after authenticated account/region inventory proves its exact resources are
  gone; unreachable services are not cleanup evidence. Live Analysis uses bounded
  access, and local Codex credentials never move to GitHub or cloud hosts. See
  [Cloud Simulation](../superpowers/runbooks/cloud-simulation.md) and the
  [chat-lifecycle skill](../../.agents/skills/wukongim-chat-lifecycle/SKILL.md).

- Transport observer state remains bounded to 8,192 source keys; absolute-state
  revisions survive delivery, unversioned updates follow arrival order, and
  shutdown drains admitted terminal states. Reuse state cells and delivery
  buffers so metrics do not allocate on every RPC state transition. State and
  bounded-label counters publish every 10 ms; shutdown drains admitted work.
  Versioned notifications may arrive out of order because callbacks run outside
  source locks; tests must compare physical state revisions, not arrival order.
  Transport duration histograms sample one in 32 observations independently of
  flush timing; call/admission/byte counters remain unsampled within the bounded
  key catalog. Observer overflow is reported separately from intentional sampling.
- Internal RPCs negotiate the reserved transport capability service over wire v1
  before using wire v2 budget/cancel frames. Explicit service-not-found permits
  v1 fallback; timeout or malformed negotiation never retries business work.
  Relative budgets start at receiver admission, avoiding wall-clock skew;
  callers enforce their own end-to-end deadline. Queued cancellation releases
  memory and FIFO capacity. Queue expiry watches the original request context;
  a service reuses one timer for the FIFO head's queue deadline when it is earlier
  than the caller deadline. Fixed per-service queue timeouts preserve deadline
  order; removing the head rearms against the next admission's original time.
  Timer callbacks must recheck the current head because Stop/Reset may race an
  already-started callback. Per-request cancellation watchers remain independent.
  Dequeue and executor admission still check expiry even if a timer callback is
  delayed; queue expiry must not cancel its parent context.
  Running cancellation is opt-in for read-only RPCs;
  started mutations use independent bounded execution and may commit after their
  caller times out. Timeout/cancel is never a rollback acknowledgement.
  Read handlers link service shutdown to their owned execution cancel function.
  An execution timeout already provides that ownership; a zero-timeout read
  with an external request context still needs its own child. Never use the
  caller's cancel function or let service Stop cancel the caller's parent context.
  Complete backup/restore RPCs retain a 48-hour execution envelope, repository
  probes five minutes, and Operations MCP one minute for bounded profiling.
  Explicit remote timeout/busy/stopped status preserves temporary failure types;
  arbitrary remote error text must never imply retryability.
- RPC queue entries embed their executor task and remain reachable until terminal
  cleanup and any racing expiry callback finish. Do not pool/recycle this owner
  merely because dequeue stopped its watcher: an already-started callback may
  still hold it. Co-allocation removes one object; it does not remove queue
  cancellation, FIFO, executor bounds, or retained-byte accounting. Queue
  cancellation callbacks capture only this owner; its service and original
  request context must remain immutable while callbacks can still run.
- Internal service `RespondBorrowed` callbacks may use handler response bytes only
  until the callback returns. The server synchronously encodes them into an owned
  wire buffer before request release; asynchronous `Reply` delivery still copies.
- Transport batches ready frames without a default timer delay. Slab admission
  counts retained backing capacity, separately from wire bytes; service retained
  memory includes queued and executing requests until their owner releases it.

## Performance evidence

- `scripts/transport-perf` provides a native Linux amd64, separate-host RPC
  repeatability gate. The frozen first scenario uses 10 s concurrent warmup,
  20 s measurement, client/server GOGC 400/100, and at least six same-version
  windows. Full-batch `(max-min)/median` limits are 3% throughput and 10% P99;
  these are engineering limits, not statistical significance. Invalid counters,
  mixed identities, containers, runtime overrides or overlapping windows fail.
  Passing qualifies only repeatability, never a candidate or production capacity.
- The first native six-window calibration completed 10,799,412 error-free calls
  but failed the full-batch gate: throughput spread 8.146%, P99 spread 52.779%.
  One three-second interval accounted for the visible collapse; aggregate GC/CPU
  counters do not identify its cause. Native hosts alone do not prove repeatability.
  Preserve every window and collect time-aligned host/network signals before
  attributing another small runtime change. See
  [native results](../reports/2026-09-22-rpc-native-results.md).

- The admitted-write listener followup confirmed a measurement sensitivity:
  changing only load-client GOGC from 100 to 400 reduced end-to-end P99 by
  38.57%/33.41% with the same server. Three-second warmup and client GC control
  still left one baseline A/A P99 change of +41.84%. Historical negative pairs
  remain evidence, but do not establish a stable server-only regression.
  Executor wakeup stacks account for about 90% of scheduler delay in both
  versions; this is neither CPU share nor a new regression cause. Keep the
  candidate rejected until a repeatable process-level gate exists, rather than
  picking favorable later batches. See
  [control-path measurement evidence](../reports/2026-09-22-rpc-control-path.md).

- The 2026-09-22 admitted-write listener candidate and its empty-deadline-heap
  timer refinement were rejected. Deferring ownership until successful mutation
  admission removed read/rejection allocation costs and saved about 304 B/one
  allocation per budgeted write RPC, but all four initial/followup single-connection
  unbudgeted-write P99 pairs regressed. The later three-version batch had slower
  baselines and no consistent refinement-over-candidate gain; retain all windows
  and do not use that batch to erase earlier regressions. Runtime stays at the
  baseline. Cancellation must leave the request table unlocked so unrelated
  inbound tracking/finish can progress. See
  [admitted-write evidence](../reports/2026-09-22-rpc-write-listener.md).

- The 2026-09-22 budgeted RPC lifecycle candidate was rejected. Reusing the
  inbound cancellation hook plus a queue-bounded caller-deadline heap saved
  about 288 B/one allocation per budgeted write RPC and improved local write
  throughput by about 2.6%, but budgeted reads lost 1.74%/0.56% throughput at
  one/sixteen connections. Single-connection read A/A varied only about
  ±0.026%; do not dismiss its loss as noise. Rejected calls added about 64 B
  and two allocations. Keep budgeted contexts on the standard watcher until
  a narrower design avoids the read/rejected-call ownership cost. See
  [budget lifecycle evidence](../reports/2026-09-22-rpc-budget-lifecycle.md).

- The 2026-09-22 queue-cancellation experiment reuses a single inbound queue
  listener only for requests without a caller time budget. Budgeted and generic
  contexts keep context.AfterFunc. Final callbacks use the existing managed RPC
  service task; owners are not pooled, and connection close must still invoke
  each request cancellation handle after canceling its parent. Ordinary writes
  saved about 304 B and one allocation per RPC. Single-connection throughput
  remained noisy despite improved medians and P99; do not claim full recovery of
  the original version regression. Failed admissions instead add about 64 B and
  two allocations, so the benefit is workload-dependent. See
  [queue-listener evidence](../reports/2026-09-22-rpc-cancel-listener.md).
- The 2026-09-22 old/current version × connection-topology comparison kept
  the old client fixed: current throughput fell 19.78% with one connection and
  17.77% with sixteen, across eight consistently negative version pairs. The old
  single-connection executor wake-up stack already accounted for about 90% of
  scheduling delay; that share alone is not a new regression cause. Two sixteen-
  connection traces had mixed normalized wait changes. Separate server MemStats
  windows found about 689 B and eight added allocations per RPC in both
  topologies. Prioritize causal isolation of request tracking/queue cancellation
  allocation costs while preserving lifecycle guarantees; profiles do not prove
  they explain the entire regression. No runtime fix was made in this study. See
  [version/topology evidence](../reports/2026-09-22-rpc-version-topology.md).
- The 2026-09-22 queue/handoff study added a fixed-16-caller shared-connection
  benchmark. One active connection showed longer queue and executor handoff
  delays than sixteen; independent trace scheduling profiles support that
  direction. Use hashed rather than batch-aligned periodic lifecycle samples,
  and keep diagnostic binaries separate from timing acceptance. A Gosched after
  every four successful submissions had mixed paired throughput results and was
  reverted. This does not establish the cause or recovery of the original version
  regression. Same-process benchmarks include both endpoints and cannot replace
  independent-process acceptance. See
  [queue/handoff evidence](../reports/2026-09-22-rpc-queue-handoff.md).
- The 2026-09-22 inbound-parent experiment removed duplicate connection-context
  registration while preserving the explicit request table and close cancellation.
  Isolated tracking saved 30–42 ns with unchanged allocations, but the 64 B mutation
  network fixture changed median throughput by −0.06%, with mixed paired results
  and A/A changes of +0.34%/−2.36%. The candidate was reverted; connection tracking
  was only about 0.03% of sampled mutex delay. This is not recovery of the original
  throughput regression. The fixture had one caller per connection; higher shared
  connection concurrency remains unverified. See
  [inbound-parent evidence](../reports/2026-09-22-rpc-inbound-parent.md).
- The 2026-09-22 read-execution context experiment removed one redundant child
  context when CancelRunning and an execution timeout are enabled. The local
  Linux ARM64 lifecycle fixture saved 464 B and five allocations per read; the
  independent-process 64 B read fixture improved median throughput 3.99% and
  P99 32.92%, with all four pairs improving. Follow-up did not find a consistent
  regression in large-payload or mutation controls. This does not establish
  recovery of the original default-mutation cross-host throughput regression.
  See [read lifecycle evidence](../reports/2026-09-22-rpc-context-lifecycle.md).
- The 2026-09-22 cancellation-watcher experiment rejected detachment outside the
  queue lock (four paired throughput declines). Capturing only the existing owner
  saved 32 B per registered callback on Go 1.25.11 Linux ARM64, without removing
  an allocation. RPC throughput remained mixed; initial large-payload declines
  did not repeat consistently in a second batch. This is an allocation-byte
  improvement, not recovery of the original throughput regression. See
  [cancellation-watcher evidence](../reports/2026-09-22-rpc-cancel-watcher-local.md).
- Moving RPC queue-owner allocation ahead of admission was rejected in the
  2026-09-22 local experiment: successful-call throughput changed only +0.30%,
  within same-binary variation, while busy/canceled/stopped admission added
  160 B and one allocation per rejected call. Keep rejection-path allocation
  costs in optimization acceptance criteria. See
  [enqueue-allocation evidence](../reports/2026-09-22-rpc-enqueue-allocation.md).
- The 2026-09-22 independent-process ARM64 small-RPC comparison reproduced a
  consistent current-server regression with a fixed old client. Reusing a FIFO
  deadline timer reduced allocations and local small-payload P99, but throughput
  changes stayed within same-binary variation; the original x86 cross-host
  regression remains unresolved. See [queue-timer evidence](../reports/2026-09-22-rpc-small-local-queue-timer.md).
- The in-process large-payload RPC benchmark shares a client/server heap and is
  sensitive to GC settings. Payload copies dominate its allocation bytes;
  fewer queue-owner allocations alone do not establish higher throughput.
  Keep profiling separate from timing, include same-binary controls, and compare
  versions within an independent-process fixture before attributing small
  regressions. See [local follow-up](../reports/2026-09-22-rpc-large-payload-local-diagnosis.md).
- The 2026-09-22 native x86 cross-host RPC matrix used five interleaved trials
  across old/current client-server pairs. At 64B/16 callers, current/current
  throughput was 8.24% below old/old; old/current was 8.67% below, while
  current/old differed by only -0.29%. The primary regression direction is on
  the current server; queue/lifecycle allocation and synchronization profiles
  support investigation but do not establish one mechanism's causal share.
  Preserve cancellation, execution budgets, FIFO, retained-byte admission, and
  shutdown semantics in follow-up experiments. See
  `docs/reports/2026-09-22-rpc-cross-host-results.md`; mixed-version effects are
  not additive and different Lease measurements must not be pooled.

- A Worker Assignment is one immutable worker generation within a Workload
  Execution. `internal/bench/worker/assignment_lifecycle.go` owns admission,
  tasks, cancellation/join, terminal-cut acknowledgement, teardown and terminal
  evidence; HTTP only translates requests and responses. State is internal.
  Phase tasks outlive request cancellation; channel preparation follows its
  request; stop finalization outlives its waiter. Exact stopped-generation
  validation and metric capture share the replacement fence. Pre-close proof is
  retained before session teardown and cannot cross assignment generations.
  The generic owner adds no universal stop timeout or atomic live-status promise.

- Benchmark progress snapshots capture counters and gauges at one lock-protected
  instant without copying or sorting latency history or waiting for report
  aggregation. Lifecycle polling and terminal traffic projection share report
  counter/gauge merge rules across active and archived workload generations.
  Only report snapshots include full latency and error evidence.
- Benchmark Registry report snapshots copy every metric family at one lock-protected
  instant, then aggregate owned latency samples outside the producer lock.
  A separate collector mutex serializes large working copies. Exact SLO
  quantiles and raw sample retention remain unchanged; this reduces producer
  stalls. Exact summaries use typed standard-library sorting to reduce CPU and
  callback allocations; full sorting and duration-dependent legacy sample
  storage remain. Keep exact nearest-rank results distinct from diagnostic
  bucket upper bounds.

- Generic group `random_online` sender selection must use the scenario seed
  and logical channel/message indexes so scheduling and sending agree across
  call order and traffic partitions. Before the September 2026 fix, this accepted
  value silently used the first online member; historical runs using it cannot
  be described as randomized-sender coverage.

- Generic benchmark stage histograms use fixed buckets with exact counts/sums
  and explicitly marked percentile upper bounds; they do not change legacy SLO
  histograms or verdicts. SEND submission measures a client API call, not a wire
  timestamp; SENDACK waiting includes client frame matching. Full operation time
  includes configured receive verification and retries. Compare scheduler
  planned/dispatched/drop counters before interpreting a passing report as load
  attainment. The current matching client's SENDACK operation lock is a no-op.

- Observation HTTP body reads must preserve causal context cancellation, as
  header requests already do. Turning canceled reads into generic target failures
  makes normal coordinator stop lose terminal evidence; unrelated read errors
  must still fail even when cancellation happens concurrently.

- Five-second worker cuts retain configured hot SENDACK P99 threshold counts.
  Interval counts can trigger one independent diagnostic profile after an earlier
  throughput dip; profiles serialize per cluster and retain the original trigger
  bracket. Missing or delayed capture stays explicit. Profiles and finite host/
  metrics context explain failures but never relax the qualification verdict.

- 500-QPS seam qualification counts latency from scheduled arrival through completion.
  Service time alone cannot qualify a run. Each fixed window must meet throughput,
  latency, error, drop and completion bounds; every rejected window remains evidence.
- A closed early product-failure timeline can prove failure without satisfying a
  full-duration performance window. Missing duration cannot downgrade that proven
  failure or qualify an otherwise incomplete run.

- Online delivery queues are bounded globally and ordered by exact Channel ID/type.
  A fixed worker pool rotates ready Channels after each plan; historical Channel
  state is removed when drained. Fixed hash-to-worker routing caused a ten-second
  person-message observation timeout behind the 100,000-member canary.
- 500-QPS performance reuse is limited to three recent clean main qualifications
  with identical performance inputs; failed/retried/incomplete matching runs
  invalidate reuse. Public-metadata failure falls back to fresh tests, while
  correctness/unit/race and scheduled/manual performance always execute.
- Sustained 500-QPS warmup failures retain separate, non-qualifying arrival
  reports with complete counters and bounded anonymous failure categories;
  append and mixed SEND retain independent warmup pressure/storage boundaries.

## Embedded Demo message editing

- Chat Demo credential creation is checked by default for test accounts;
  unchecking it uses existing credentials without updating the server. Public
  deployment's optional exact `chat_ui_revision` serves only `/demo/` from a
  read-only bundle, leaving Product image, API and business source pins intact.

- `demo/chatdemo` pins JS SDK `1.4.0-beta.1` and uses its edit/feed manager with
  custom epoch-preserving history and complete conversation-directory providers.
  Preserve stream metadata and reject mixed-epoch directory pages.
- UI editing is limited to the sender's acknowledged ordinary text messages;
  Product HTTP delegates business authorization to the caller's backend.
  Unknown edit outcomes retain the same draft until an idempotent retry resolves.
- The opt-in `demo/chatdemo` `test:integration` needs an explicitly supplied
  freshly built server and Playwright installation.

- Chat Demo send retries reuse the original SDK `SendPacket` and `clientMsgNo`
  only after an explicit failed SENDACK; a missing acknowledgement remains pending.
  Mobile Back preserves the message view and draft in page memory. Drafts are not
  durable, and reconnect retry ownership remains with the SDK.

## RPC host diagnostics

- Durable-quorum Channel commits do not populate the reactor's legacy
  recent-record cache. Quorum replication/repair owns its payload retention;
  compatibility Pull cache misses use durable storage. Legacy append caching
  remains enabled. This removes duplication, not the quorum retry evidence.

- Host-sampled RPC runs are diagnostic evidence, not repeatability qualification.
  `scripts/transport-perf` records monotonic measurement anchors; cross-host
  origins differ and need the existing boundary RPC brackets plus an explicit
  drift assumption. Historical reports lacking anchors cannot be aligned later.
- TCP/interface counters cover a network namespace; CPU/PSI/softnet cover the
  host. Keep counter deltas on their sampled intervals, missing values explicit,
  and surviving-thread scheduler deltas labeled as lower bounds. A correlation
  does not establish a transport defect or infrastructure root cause.

- [MQTT product composition](../specs/mqtt-product-runtime.md) reuses the Gateway
  and starts bounded Session, replay and delivery workers after cluster readiness.
  `mqtt.enable` also enables future person-source preparation on shared native
  sends. Incomplete Stop retains message/cluster dependencies. Restore joins
  CONNECT acquisition, workers and Owners, persists exact boot retirement, then
  [reconstructs a fresh MQTT generation](../specs/mqtt-restore-reactivation.md)
  before maintenance clears. Stable Gateway/RPC dispatch uses atomic generation
  publication; accepted connections pin their original handler. Terminal Owner,
  connection and delivery runtimes are never reused; unknown effects block join.
  Restore teardown proves local Owner quiescence without issuing a new durable
  Session disconnect against fenced peers; ordinary Stop keeps that mutation.
  Configuration and online interop do not establish unavailable-owner recovery,
  safe uncertain Will redispatch, full storage reclamation or scale readiness.

- [Will scheduling](../specs/mqtt-will-scheduling.md) scans authoritative recovery
  pages across currently led hash Slots and admits at most four body-free keys.
  Waiting/future tasks are skipped; execution rereads/claims authority and never
  infers a safe redispatch from lease expiry or an absent receipt. Stop joins
  scanner and cohort. MQTT DISCONNECT records valid cleanup intent without a
  new owner scope, preserving normal cancellation across EOF/fencing/pressure.

- [Consumer maintenance](../specs/mqtt-consumer-maintenance.md) discovers existing
  source-binding recovery keys on led hash Slots, then accounts one original
  content page independently of online state or receive credit. Current authority,
  owner/revision fences, definite revocation and exact cleanup remain usecase
  policy. Ended quota rows recover lost replies before source removal. ACK progress
  projects only contiguous completion; removed Channel bindings do not prove UID,
  cursor/inflight cleanup or content GC. Recovery terminal pages may retain the
  request cursor; capacity pressure still resumes from the last admitted row.
  Fixed aggregate metrics count turn observations, including repeated ending
  confirmations, not unique Sessions. Pending subscription recovery shares that
  cohort and adds one cursor per Slot (at most 512 for 256 Slots). Timestamps are
  scan hints, not work identity; Preparing is skipped. Stop joins all work.

- [Offline subscription preparation](../specs/mqtt-pending-establishment-recovery.md)
  shares group source boundaries and bounded inbox discovery with foreground
  projection, while requiring a captured unexpired Offline Session and complete
  Preparing child. It retains replay confirmation and grants no activation,
  network execution or isolation proof. Inbox establishment passes its exact
  Owner/child into nested source preparation; ordinary future-source admission
  retains its separate same-lifetime ownership behavior. Worker dispatch and
  final activation remain required before automatic establishment is available.

- [Ended UID qualification retirement](../specs/mqtt-qualification-retirement.md)
  uses the same bounded consumer cohort. Only fresh explicit parent ending or a
  newer Session generation closes old qualification; offline time and lease
  expiry alone do not. Removing and Removed are separate source-owned CAS steps,
  preserving discovery/drain checkpoints and zero Channel protection. Retained
  tombstones fence late preparation. This grants no Channel release, owner
  isolation, cursor/inflight reclamation or content GC. `qualification_removed`
  observes confirmed Applied removals separately from ACK/Channel progress.

- [MQTT idle delivery](../specs/mqtt-idle-delivery.md) uses a ten-second quiet
  hint only after a complete idle pass. Exact local Owner fencing precedes a
  skipped read; any control/source wake invalidates it atomically. The existing
  scheduler bounds source interests and receives node-local post-commit/anchor
  hints. Missed/remote hints and changed authority recover through full refresh;
  hints cannot authorize content or send. Oversized inbox source sets keep polling.
- MQTT subscription diagnostics: `wukongim_mqtt_subscription_closures_total`
  materializes 34 fixed operation/reason series per node. These count entry close
  requests, not unique connections, CAS non-write proof or isolation. Fenced
  admitted scopes may report cancellation. See
  [failure inventory](../specs/mqtt-subscription-diagnostics.md).

- `TestColdGroupSubscriptionAdmission` isolates subscription admission steps in
  one real three-node cluster with 64 new persistent Sessions/groups and no
  foreground retries or publications. It emits bounded success/failure JSON.
  Candidate and error-only-probe runs pass; the intermittent initial SUBSCRIBE
  error is still unreproduced by this focused loop, so process-startup conditions
  remain an open distinction. See [evidence](../reports/mqtt-cold-subscribe-admission.json).

- [First-startup subscription admission](../specs/mqtt-first-subscribe-admission.md)
  reproduces the initial three-node empty-group five-second timeout. Stage probes
  identify serial replica waits and repeated positively completed preparation and
  replay-plan reads within one packet. One request now retains only the prepared
  source/start under its exact Owner, UID and full Preparing child; every turn
  rereads intent and authorization. Confirm uses its fresh validated plan for
  one effect-fenced copy/anchor and fresh coverage, then joins at most four
  supervised replica calls before the final placement check. Every replica is
  still required, hard errors do not become pending through mixed results, and
  a new packet prepares again. See [evidence](../reports/mqtt-first-subscribe-admission/README.md).

- Replay planning is a read-only admission boundary. Confirm and nested Step now
  preserve typed NotReady/Backpressured as bounded pending, with synchronous
  cancellation taking precedence. Unknown, stale, corrupt and anchor-write
  outcomes gain no retry. The deterministic planning regressions, full related race suites and all 16
  subscribe/unsubscribe interruption process cases pass; causal relation to the
  intermittent SUBSCRIBE/EOF failures is still unproven. See
  [evidence](../reports/mqtt-plan-readiness.json).

- Ended-record cleanup must not simply delete Removed source bindings:
  `CompareAndSwapMQTTSourceBinding` uses the retained row to reject resurrection,
  while an absent row permits a revision-zero Preparing create. Any future
  physical tombstone retirement needs a durable rejection boundary for delayed
  creates. Session child cleanup, detached Wills and ClientID/UID binding have
  separate retention obligations; current code has not implemented that cleanup.

- Ordinary group member preparation projects UID-owned membership through
  logical Hash-Slot commands with at most eight supervised proposal workers per
  call; cancellation joins admitted writes and accounting includes their confirmed
  completions. This accelerates provisioning without changing source-version or
  join visibility semantics; see [proposal scheduling](../specs/ordinary-membership-proposal-scheduling.md).

- MQTT subscription completion retains the captured projection receipt and uses
  at most three proposals after definite CAS rejection by an advanced parent
  revision, with fresh same-Owner/full-child evidence and activation permission.
  Port errors/lost replies never retry; only exact Removed intent confirms a
  competing remover's completion. See [orchestration](../specs/mqtt-subscription-orchestration.md).

- [MQTT in-flight churn](../specs/mqtt-churn-pressure.md) reproduced nested
  confirmation receiver pressure after a newer anchor appeared between planning
  reads. Direct and nested replica recovery both retain pending intent on typed
  readiness/backpressure; cancellation takes precedence. A later turn rereads
  authority and storage, while anchor/unknown failures grant no retry signal.

- MQTT new-intent quota/proposal and group cursor Init contention is bounded to
  three attempts. Only read-only newer parent evidence or definite CAS rejection
  permits fresh same-Owner/exact-child checks; unknown outcomes stop. Cursor Init
  retains the first durable protected boundary. SourceDrain validates a newer
  coherent accounting snapshot before yielding, preserving its frozen end and
  rejecting regression, foreign identity or corrupt charges.

- MQTT SourceDrain sealing contention uses no inline write retry. Only a definite
  source CAS rejection followed by three fresh point reads may retain pending
  removal: strict same-binding progress or the identical fixed seal, unchanged
  full Removing child/Owner and nonregressing cursor with the same accounting
  frontier. Unknown effects, changed intent and release/retirement remain failures.
  See [sealing contention](../specs/mqtt-source-drain-contention.md).
- [MQTT storage partition acceptance](../reports/mqtt-storage-partition/README.md)
  uses live three-node, 256-hash-Slot clusters and test-owned bidirectional TCP
  relays. Node-local TCP/public listeners remain live. Reserved gauges precede
  physical preparation; only the positive-charge post-commit witness can prove
  that the delayed commit finished before the reply path was healed. Completion
  requires persistent replay, independent ACK protection and zero debt after
  retirement/reopened delivery. This finite scenario does not qualify membership
  changes, arbitrary corruption, all partition permutations or other platforms.
- The independent `/streamdemo/` uses pinned `easyjssdk@2.0.5`: online `Message` and `CustomEvent` only, with one full `/channel/messagesync` read on connection/reconnection for offline recovery. `/message/eventsync` is not its live transport. The chat demo has no streaming UI; its stream-message edit exclusion remains a server contract.
- Stream Demo readiness requires both SDK peers. Authentication failure retains
  a retry/new-session entrance; resetting clears only this tab's identity and
  message view. Public `stream_ui_revision` can select a read-only UI bundle
  while preserving configured metadata and the guarded model relay.
- `/supportdemo/` embeds only its read-only UI. Its separate loopback Node business
  process owns support sessions and generation leases; handoff joins cancelled
  stream snapshots before allowing human acceptance. Support ownership is not a
  built-in Channel permission or a Product HTTP authentication guarantee.
- Real model generation is a demo-owned OpenAI-compatible SSE producer; its local Node relay is loopback-only and separate from the Product API. API keys are request-scoped and omitted from storage/logs/history. Model deltas still pass through `/message/event` and SDK EVENT delivery, with complete snapshots on finish, cancellation and failure.
- Product stream EVENT dispatch first proves the committed stream base identity, then publishes accepted public events to authoritative current subscribers and exact fenced owner sessions. Four request-owned fanouts, 128-member pages, 512-route pages, 256 KiB RPC frames and a five-second dispatch budget bound pressure; no token queues, per-member goroutines, RECVACK state or offline token log are created. Producers serialize events within each message and clients deduplicate event IDs; UTF-8 `text_offset` reconciles deltas with recovered snapshots. Delivery failures cannot undo accepted event storage; finished projections reject late reopening and final history remains the recovery source.

- `/agentdemo/` embeds only its read-only task assistant UI. The loopback Node
  backend bounds task execution, validates a three-tool allowlist and requires
  explicit approval before creating demo todos. SDK messages persist tool traces;
  real-time reply deltas use SDK events, with history reads only on load/reconnect.
  Business state and model keys remain in memory; a process restart requires a
  new demo session.

- Product HTTP `/` redirects to `/demos/`, a stateless embedded catalog linking
  `/demo/`, `/streamdemo/`, `/supportdemo/`, `/agentdemo/`, `/mqttdemo/` and `/livedemo/`. The catalog does
  not create sessions, connect an SDK or invoke models. Its loopback preview
  redirects each entrance to the independently running Demo process.

- `node demo/start.mjs` owns a fresh loopback-only 256-hash-slot single-node
  cluster and the Demo business processes. It uses a new run directory, strips
  inherited product overrides, and stops only its own child process groups.
  Startup health probes do not create user credentials or model requests.

- Public Demo deployment uses the opt-in `demo/deployment.mjs` renderer and
  `demo/deployment.json.example`; `WK_DEMO_*` values override file settings.
  One public origin configures API metadata, browser-origin checks, WSMUX and
  MQTT routes. The TLS frontdoor shares the Product network namespace with the
  five loopback business helpers. WSMUX `/ws` strips to `/`, MQTT keeps `/mqtt`,
  and the model relay receives a loopback Origin only after public-origin
  validation. Static bundles alone cannot supply these business processes.
  Product image and helper/UI source must use the same immutable revision.
  This deployment path does not alter one-command launcher defaults.

- All six Demo UIs expose a home link. Catalog redirects carry a `home`
  parameter across origins and reloads; it accepts only the same origin or
  loopback catalog URLs. Direct embedded entries use their same-origin catalog;
  direct Node entries publish the configured Product API catalog in page metadata.

- The MQTT smart-store Demo keeps independent device and staff MQTT clients
  inside the browser, connected directly to the Product MQTT WebSocket listener.
  Its loopback backend provisions identities and Channel membership only. Alarms
  and recovery use the store group; commands use the device's person topic and
  execution receipts target the authenticated sender. A PUBACK proves commitment,
  not execution. Persistent group subscriptions recover offline alerts without
  HTTP history substitution. SDK-compatible text payloads carry bounded business
  metadata; stable message IDs and command IDs deduplicate distinct responsibilities.

- The [live Demo](../../demo/livedemo/README.md) uses ordinary group type 2,
  provisioned membership and room denylist operations; Live type 9 and SDK SUB
  do not supply that room contract. Browser SDK barrage/likes use NoPersist and
  no SyncOnce; self ACK and independent audience delivery are separate evidence.
  The loopback BFF owns role capabilities and versioned current snapshots. Unknown
  mute writes retain immutable intent before any opposite action; confirmed policy
  and pending status remain separate. Notification progress is private metadata,
  with a distinct stable event ID per public snapshot version. Failed notification
  does not roll back saved state; reconnect restores state without history replay.
  Bounded in-memory rooms and credentials expire or become invalid after restart.

- Transport byte observations preserve frame kind and scheduling lane through
  batched writes and the bounded observer drain. Fixed direction/lane counters
  separate outbound Slot/Controller Raft payload bytes from other traffic;
  they exclude wire/network overhead. Pressure evidence requires the Raft
  series from every node at both measured-window boundaries; older binaries
  retain null rather than relabeling total transport traffic.

- Gateway SEND batching retains each session's contiguous directory-ready prefix
  in input order. A cold head fences later items, hooks retain that order, and
  terminal results publish through the session chain. The append runtime owns
  same-Channel order and bounded parallel work across independent Channels;
  usecase scheduling must not fragment a ready prefix into durable single-item
  waits. The gateway joins a batch before dispatching that session's next batch.

- Gateway ordering-shard count depends on worker count, total queue capacity
  and SEND batch cap. Lowering only the batch cap can increase shard count and
  shrink each session's burst budget. Validate the full configuration together;
  a lower-cap pressure pass does not qualify changing the default cap alone.

- Send-permission admission assigns execution capacity and removes the waiting
  position under one mutex before waking the caller. A runnable assigned caller
  already owns an execution position; cancellation/timeout must return it even
  when the caller never enters decoding. Keep 128 executing envelopes (at most 512 Slot workers), the
  waiting count/byte/time bounds, and fresh barriers unchanged together.

- Ingress SEND facts collect concurrent callers for at most 5 ms, then seal
  membership before routing and fresh quorum/snapshot reads. Idle one/two-fact
  calls execute immediately. Late arrivals require a new sealed batch; completed
  facts never cache. Limits are 64 calls / 4096 inputs per batch, 64 active batches,
  1024 owned calls and 16 MiB conservative memory credits per Store. Cancellation
  is independent; the final cancellation joins started work, and Stop/rollback
  closes admission and joins batches before transport/storage close. Fixed metrics
  expose owned calls, batches and credits, including zero after drain.

- Slot ReadIndex coalescing covers only contiguous read controls already taken
  by one Raft worker. One newly issued quorum proof confirms those callers;
  later arrivals or an intervening control require another proof. Each caller
  retains its own cancellation, 256-per-Slot pending position, term fence and
  durable-apply wait, including canceled requests not yet quorum-confirmed.
  Admission proves a durable committed current-term prefix at the lesser of
  RawNode commit and the local durable last index. A remote majority may commit
  newer entries before local Save completes; that gap does not invalidate the
  prefix or permit returning before the fresh read index is durable-applied.

- Runtime Channel metadata creation collects for at most 20 ms, with the same
  32-item early dispatch, 64-item batch, 256-identity per-Slot queue and two
  in-flight batches. First group SENDs and their followers count as hot in the
  lifecycle workload; a 500 ms collection window alone exceeds its 400 ms P99
  budget. Group setup commits business metadata without warming append runtime.

- Optional message `SubmitBatchEach` joins permission/directory/hook preparation
  before returning and transfers only append completion. Its injected admission
  must bound accepted work and preserve canonical Channel order. Preparation
  advances on submission, not completion; deadlines close only after preparation
  and all results join. Callers still own cross-batch ACK order and reservations.
  Default Gateway composition now wires this port through the bounded submitter.

- Optional Gateway deferred handlers retain configured global/shard reservations
  through preparation return, completion/error handling and ordered publication
  across batches. Results waiting for an earlier ACK in their group remain counted.
  Publication chains never hold the shard mutex while writing, clear completed
  links and retire empty lanes. Default product composition activates this port.

- Default WKProto SEND composition orders admitted preparation and ACKs by
  connection and canonical Channel. Person aliases use the same peer UID within
  the authenticated connection, without allocating before shard admission.
  With a single-record SEND batch, a hash shard owns admission credits and
  a fixed worker group runs independent Channel keys concurrently. Keyless
  records and independent packets keep their per-shard FIFO.
  Clients match SENDACK by client sequence, including immediate overload rejections.
  The node-owned Channel submitter preserves overlapping Channel order.
  Stop/restore must join both
  owners before closing or restarting append dependencies. This mechanism alone
  is not evidence that the 5,000-channel/4,500-SEND/s qualification passes.

- The send-ban E2E burst across many users and Channels sends adjacent pairs
  per session and Channel to exercise multi-record Gateway batches under
  Channel-keyed sharding. The batch counter, per-request ACK and exact history
  checks remain required.

- Ordered submission can coalesce already-ready independent jobs within existing
  micro-batch targets. One execution counts as one busy worker; original callbacks
  retain their capacity and canonical Channel dependency until return. Both the
  pipeline-only and coalescing candidates still fail the controlled WAL-stall
  scenario; neither is evidence that the original high-load EOF is repaired.

- First-rejection diagnostics must include published records awaiting release
  fences, not only active ACK lanes. Under the controlled 380ms WAL floor, exact
  retained Gateway heads joined to queued quorum jobs and Coordinator waits;
  254–255 of 256 records awaited results. This rules out ACK ordering as the
  dominant retained population in that capture, not the cause of natural I/O
  stalls. A separate zero-hold permission-admission failure remains unresolved.

- Gateway SEND batch caps are not physical commit caps. The exact physical
  diagnostic found unlimited configured commit group counts/bytes, nearly empty
  post-collection coordinator queues, and full quorum-worker execution while
  hundreds of accepted proposals had not begun. Moving admitted work through a
  bounded completion owner must retain original record/byte budgets and durable
  quorum proof; increasing group caps does not address that observed boundary.

- Durable-round continuations share the synchronous round's proof state machine.
  Terminal publication waits for all planned submissions to transfer ownership;
  duplicate/late callbacks never add votes. The round has no waiting goroutine
  per proposal. Callers must retain bounded admission through completion; the
  current log/worker still uses the synchronous wrapper until explicit wiring.

- Channel worker ownership is atomically reserved before enqueue and retained
  through result publication for every task sharing an asynchronous quorum pool.
  Sampling deferred plus queue depth cannot enforce the shared bound under
  concurrent admission or during queue-to-executor handoff.
- Send-policy management audits use atomic apply results for previous/current
  values and versions, never a preceding GET. Manager attribution uses its verified
  principal; backend APIs record an unknown operator plus actual socket peer.
  Timeout/unavailability records `outcome_unknown` without policy proof. Logs
  omit credentials, payloads and raw downstream errors.

- Permission execution capacity must cover quorum-read RTT as well as request
  rate. The 500 SEND/s CI exposed deadline exhaustion with sixteen envelopes
  when barriers slowed. Sixty-four also add serial waves to clustered arrivals;
  128 remain bounded, with 1 MiB per wire request
  and reply. Independent slow-barrier local/remote burst regressions preserve
  each caller's fresh barrier and cancellation. Queue count/bytes and the two-second
  wait bound remain unchanged; cross-caller aggregation is tracked by #977.

- Script integration smoke cases may share a lazy, process-owned read-only CLI
  build only for a fixed target, flags and source checkout. Runtime data stays
  case-local; TestMain joins consumers before deleting the temporary executable.
  Source-rebuild/worktree probes must continue making their own fresh binaries.
  This reduces duplicate linking inside the unchanged nine-minute, parallel-two
  scripts gate; it is not prewarming, skipped coverage or a deadline exception.

- Manual worker ticker readiness joins scheduler advancement, not asynchronous
  SDK admission. Fake-clock tests must settle public AdmissionPending before
  reading completed SEND counters or moving to the next tick; otherwise host
  scheduling can manufacture subsecond underdelivery or dispatch expiry.

- First-grant sender deduplication must account for person/group competition.
  A sparse active-person endpoint pool can be exhausted by earlier group sends
  even while other eligible group members remain. When that pool is smaller
  than the first grant, prefer group members outside it before the original
  bounded fallbacks. Discard the temporary set at grant end; never advance
  future activity or reduce the admitted rate to satisfy a distinct-sender check.

- Chat-lifecycle grant cadence is an allocation boundary, not a SEND arrival
  timestamp. The bootstrap grant remains immediate; later external grants use
  deterministic subsecond arrivals and independent due-work advancement while
  login/rate allocation retain their one-second cadence. Delayed planned sends
  report underdelivery instead of catching up. Qualification after this harness
  repair does not establish performance under the former synchronized bursts.
  See [nightly diagnosis](../reports/2026-10-15-nightly-chat-arrivals.md).
- Worker snapshot capture owns a coherent Engine/Generator/pool tuple, while
  required live client queue getters run synchronously outside the Engine owner.
  A cancelable single-capture gate bounds copied client sets; Stop fences and
  joins the actual getter return before client close. Errors remain errors, not
  zero gauges. Snapshot itself does not hold worker advanceMu; blocking the
  Engine can indirectly stall ticks and later grants that do hold it.
- Peer exchange and callback delivery use independent bounded pools. Callback
  workers derive from the existing PeerWorkers count; no per-Channel goroutine
  is created. The complete admitted envelope remains charged through callback
  return, including Fetch's declared reply budget. Publishing returned results
  precedes release of the network key fence; callbacks retain target+Channel
  order while one-envelope turns yield through a global ready FIFO. Clear moved
  batch references so one held callback cannot retain siblings after their
  credit is released. A caller's Close deadline ends only its wait: the same
  supervised cleanup owner retains results, retry responsibility and dependencies.
  Node preserves that Runtime and its store on an unfinished join, reports the
  existing StopIncomplete contract and joins the same owner on a later Stop.
- A reduced chat-lifecycle SEND rate must still cover the online population's
  mandatory bootstrap relationship activity inside its eligibility window.
  Reducing only the rate can make a local profile intrinsically undeliverable,
  even with immediate ACKs and no host contention. Keep obligations and expiry
  rules intact; verify the configured worker shares across the deadline boundary.
  A maximum-work estimate is a conservative support envelope, not proof that
  every configuration outside it is impossible.
- A physical commit collection timeout ends waiting for new arrivals. After an
  owner scheduling pause, one captured bounded set of queued requests may still
  join the cohort under the existing request/record/byte and lane-fairness limits;
  later intake cannot extend it. Shared-host fsync tails remain visible product
  latency evidence and must not be erased by retries or relaxed thresholds.
- Commit-batch histogram families must share one immutable scrape snapshot.
  Independently sampling each family can reject valid active-write baselines;
  serializing only the observation calls does not make Prometheus export atomic.
  Preserve strict cut validation and explicit missing-evidence failures.
- Script readiness is an observation, not a permanent startup guarantee.
  Initial chat-lifecycle Soak preflight retries service health/readiness within one
  shared 30-second deadline before strict checks and traffic. Authentication,
  cancellation and exhausted deadlines still deny admission; capacity continuation
  remains single-pass. Run 38786101491
  failed preflight while a planned Slot 9 leader transfer occurred; absent HTTP
  status evidence prevents attributing that exact request to the transfer.
  A missing qualification/final report is insufficient evidence, never measured
  zero traffic or proof of a latency regression.

- Native package lifecycle bootstrap includes package installation before systemd PID 1. A bootstrap timeout does not prove a service start or installed package. Failure probes retain stage, PID 1, jobs and journals with five-second command bounds and 64 KiB output caps; unchanged 300-second bootstrap/900-second main validation deadlines remain separate from failure cleanup. Watchdogs latch cancellation before publishing timer ownership and join their owned timers before returning; command-output caps must not control termination or leave timeout markers behind.

- PR #998 main integration preserves existing main RPC 91/92 and Slot commands
  67/68/69. Only unpublished MQTT metadata/owner RPCs move to 106/107 and
  Session/subscription/cursor commands to 80/81/82; other MQTT IDs stay unchanged.
  Pre-integration development Raft logs cannot be replayed as this catalog.
  Use pre-MQTT data or a separately verified migration; matched peers/tools and
  the existing cold rollout remain required. See
  [integration evidence](../reports/mqtt-main-integration/README.md).

- Public MQTT documentation lives in `docs-site` as a bilingual first-message
  tutorial and `/api/client-protocols/mqtt` topic. Its Node.js/MQTT.js example
  verifies actual two-way reception separately from PUBACK. Topic IDs use
  canonical unpadded base64url; HTTP payloads use ordinary Base64 of the same
  raw IM bytes. Pages retain default-off development-preview and incomplete
  Linux/fault/load qualification boundaries; configuration stays in one reference.
- V3 candidate integration keeps the migration recovery repair separate from its
  archived performance diagnostics. Existing candidate Linux floor evidence does
  not certify final-tag publication, the agreed long-run plan, or the disabled
  stable native-package channel; unresolved historical CPU attribution is not an
  additional gate. See [candidate integration](../reports/2026-10-21-v3-release-recovery.md).

- Cloud chat-lifecycle terminal collection retains the existing worker-evidence
  and diagnostic-status documents only after binding their run, worker generations,
  snapshot sequences and cut time to the final report. Aggregate loss counts alone
  cannot reconstruct an expired sample after Lease release. Metric collection uses
  a 15-minute window ending at the terminal report cut, with 15-second steps
  rather than finalizer wall time: eight fixed queries
  cover runtime pools, channel workers, exact presence-endpoint and delivery-worker,
  authority-resolution and push-RPC families under one 60-second deadline.
  Observed response payloads (including failed reads and sentinel bytes) and
  retained metric files each have a shared 24 MiB limit. `observed_bytes` does
  not measure HTTP/TLS/SSH wire bytes or bound process RSS. Resource queries use
  registered standard `go_*` and
  `process_*` names alongside the independent `wukongim_process_*` collector;
  on uncertain systemd or procfs reads the collector keeps the prior complete
  cut without refreshing it. The host endpoint still rejects evidence older
  than 45 seconds, and a confirmed exit in a complete cut still stops the run.
  Channel counters use `wukongim_channel(v2)?_meta_created_total` and
  `wukongim_channel(v2)?_activation_rejected_total`. Legacy/promoted counter
  families remain separate raw series and must not be summed as distinct events.
  At soak cutoff the coordinator joins the existing in-flight
  checkpoint before canceling its shared observer context. Its original round
  budget and terminal evidence requirements still apply. A concurrent observer
  failure keeps its original priority. At natural rehearsal cutoff, the Coordinator
  and Workers use the same immutable bundle. The fenced checkpoint pauses new planned
  session expiry while existing cleanup, replacements and transport checks
  continue. All readiness polls share the original five-second round budget
  and require the exact online and synchronized target. Failed readiness stays
  invalid and uses the stopped workers to write both final report formats when
  complete evidence is available. Confirmed correctness failures in that
  evidence retain their original priority.
  An early terminal formal Soak also writes both final reports from stopped
  Workers and preserves the frozen cause. A failed formal report cannot enter
  capacity; the passing boundary still uses the running fence.
  In the worker, a pending person Channel can receive its initial SENDACK before
  it enters the active set. The bounded Channel entry carries this acknowledged
  state into promotion when that SEND was counted as the first create for the row.
  The 4 MiB cap applies to each physical file. Responses up to that size retain
  their original `metrics/range-X.json` bytes. A larger complete, validated
  response retains ordered raw byte parts of at most 4 MiB and an index at
  `metrics/range-X.index.json`, with schema
  `wukongim.chat_lifecycle.metric_parts/v1`. Its capture row declares
  `storage="parts"` and that `format`; row `bytes`/`sha256` describe the index,
  while `response_bytes`/`response_sha256` describe the full original response.
  The index repeats the response identity and lists each part's path, bytes and
  hash. Reassembly preserves all labels, series, samples and original byte
  spellings, including UTF-8 cut across parts; parts are not individual JSON
  documents. `retained_bytes` counts the index and every part within the same
  24 MiB limit. The index publishes only after all parts succeed. Recapture
  removes that partition's old response/index/parts; failed validation, retention
  or total-budget admission cannot leave a partial capture marked collected.
  Valid partitions survive sibling failures; empty families have explicit zero
  coverage and unknown values, never measured zero. Missing, malformed or oversized
  required evidence stays incomplete and never replaces an earlier product failure. Query boundaries
  use Prometheus millisecond precision while retaining the report's nanosecond cut;
  only a legal terminal failure in formal soak with canonical not-attempted capacity
  evidence can exempt absent capacity documents. Passing outcomes still require
  capacity evidence. Fixture artifact paths use a non-`WK_` environment variable
  so product child processes do not treat test metadata as runtime configuration.

- Chat-lifecycle grant failure diagnostics retain the terminal attempt at three
  fixed worker positions. The real HTTP adapter closes request, body and typed
  response failures before aggregation; coordinator exact-match failures retain
  no invented HTTP status. Context ownership is causal, opaque ports stay
  unknown, and late status recovery or cleanup cannot erase the earlier delivery
  evidence. One bounded CLI JSON line supplements the unchanged compatibility
  summary without changing control budgets, retries, native reports or verdicts.
  Failure cleanup still discards Stop results and may return before finalization;
  this diagnostic line is not proof of a completed native report or successful Stop.

- Chat-lifecycle finalization diagnostics retain a closed rejecting stage/reason
  and the previously frozen outcome/cause as observations, never a substitute
  report. Private error chains remain available to `errors.Is/As` but are not
  formatted into retained diagnostics. Missing final output still fails closed;
  the CLI's existing valid-JSON report preference and JSON-before-Markdown write
  order remain unchanged. A failed Markdown output can leave readable JSON while
  the recorder's sequence remains uncommitted. A generic `invalid_observation`
  fallback alone does not identify the rejecting finalization branch.
  Metadata-checkpoint leaves distinguish worker shape/fence/vector bounds,
  baseline continuity, metrics fetch/preview and final accounting through the
  same closed diagnostic envelope. They retain private cause chains, the
  three-source join and existing bounded settle attempts. These diagnostics
  cannot reconstruct missing worker vectors or certify a complete report.
  A failed metrics round additionally projects a three-position source mask and
  closed kinds in `observation.service_nodes` order, never physical node IDs or
  raw endpoint errors. The target client retains its original causal chain;
  the three-source aggregate deliberately unwraps only harness-invalid while
  retaining the three source causes privately, so child context/product errors
  cannot change the existing classification. Address fallback success clears
  prior failure kinds; HTTP/parser limits, joining and settle policy are unchanged.
  Parser guards retain their original fixed error text in private typed causes;
  diagnostics use `errors.As` to project only one of 20 fixed parser reasons.
  Optional `parse_reasons` contains exactly three positions, only at parse kinds;
  older reports keep it absent. Wrong-type, oversized or malformed optional
  vectors are dropped without changing mask/kinds, while invalid JSON and old
  field errors remain rejected. No metric lines, labels or arbitrary errors are
  retained, and parser guards and report validity remain unchanged.
  RuntimePressure queue gauges share one collector: it copies fully bound series
  before taking each publication lock, then freezes all four gauge values as
  ConstMetrics under that lock. GaugeVec collection alone is insufficient:
  Prometheus reads live Gauge values later during Metric.Write. Unversioned,
  revisioned and individual setters use the same publication lock; metric names,
  labels, parser bounds and release gates stay unchanged. This coherence repair
  does not establish the cause of an unretained scrape or a presence timeout.

- RPC phase diagnostics are opt-in through `diagnostics.rpc_sample_every` and
  require the existing diagnostics store to be enabled. A negotiated connection
  generation token and full RequestID join caller/receiver samples; ordinary
  per-connection RequestIDs alone cannot. Samples use the existing bounded
  observer drain and store, with at most 128 active observations per endpoint and
  32 intervals per RPC. Local durations may overlap; independent endpoint clocks
  cannot establish one-way network delay. Missing/unfinished intervals, bounded
  query retention and observer drops remain incomplete evidence. Shared permission
  and presence cohorts do not claim one caller as their parent, and tracing does not grant
  cancellation authority over started mutations.
  Negotiated sampled frames retain a fixed optional server receive prefix before
  the original server Trace.At and three client response receive intervals inside
  the existing 32-span budget. The initial receive identity validation precedes
  their first clock and remains unknown; the server's existing dispatch-time
  revalidation is inside the total prefix. The observer interval includes synchronous observation and
  scheduling; dispatch ends immediately before the buffered response send, and
  resume includes that send and caller scheduling. These intervals overlap
  response_wait and cannot be added to it or interpreted as network latency.
  Omitted, late, unbound, mismatched-service or recorder-dropped evidence remains
  unknown. Disabled capture adds no receive clocks, identity locks or dynamic
  timing object, but its optional carrier still enlarges the response element.
  Trace capability failures fail the current call without replay; a later caller
  may retry negotiation with the same connection token, including when an earlier
  reply arrived too late. Only success or explicit unsupported is cached.
  A sampled Slot read retains only its longest caller-visible barrier group,
  separating control wait, ReadIndex eligibility, raw quorum confirmation,
  Ready-to-accept processing, and durable-apply wait. Bounded Save/Send
  overlays overlap these phases and must not be added to them. Raw ReadStates
  observation records proof production, not read completion. Fresh proof for
  an already durable-applied index may pass an unrelated newer append only
  after the owner validates its actual current leader and term.
  Fixed per-phase Save/Send coverage accumulates all observed intersections
  independently of the two-per-kind detailed-overlay cap. Coverage belongs to
  the same retained longest group, includes only the caller's observed window,
  and distinguishes unreached phases from measured zero. Save includes backend
  writer admission and persistence preparation, not only fsync; neither coverage nor
  raw-quorum duration alone identifies network or disk latency. Asynchronous
  Save overlap can represent concurrent progress rather than owner blocking.
  Commit observations follow each logical request from queue-credit admission
  through physical-batch entry, collection, build, durable commit and publication;
  shared physical phases overlap across requests and publication excludes Finalize.
  The Channel leader carries its shared append observer into independently owned
  quorum work without propagating caller cancellation. Per-owner local queue,
  local Sync and peer waits, quorum resolution and reactor completion may overlap;
  local Sync includes storage-adapter/coordinator waiting, not pure fsync.
  Storage regrouping projects typed observations only onto prepared writers and
  staged replays that depend on their physical commit. Independent already-durable
  rows and filtered failures cannot inherit a sibling's commit. Initial work
  outside the selected append owners remains unobserved.
  Follower exchange RPC commit samples describe that exchange, not the
  original SEND's full storage path.
  Absent commit intervals cannot establish absent storage waiting.
  Each selected Trace retains at most two whole physical-build links, using one
  centrally assigned recorder namespace/attempt identity shared by actual group
  members. The fixed 64-owner observation cap has separate saturating admission
  drops; it is neither the 128-active-recorder limit nor a business batch limit.
  Links copy the same physical batch's seven native facts and keep continuous
  physical/outer-Submit windows separate from callback sums, observer/earlier
  finalizer wait and this request's Finalize boundary. The legacy coordinator
  TotalDuration is a sum of phases, not continuous wall time. These measurements
  include selected instrumentation/lock/scheduling overhead; Finalize is not pure
  resource-release time and native CommitWait is not pure fsync. Early Trace
  completion freezes a detached snapshot; later admitted work cannot reopen it.
  SEND result-publication and physical-session publication waits retain the
  original ready boundary through the existing admitted ownership. They include
  mutex/scheduling waits before the emit/write attempt, exclude its callback,
  and do not identify a blocking predecessor or prove socket/client receipt.
  Their successful observation result is not a successful business SEND verdict.
  Missing, sampled-out or omitted-zero timings remain unknown; logical message
  identity alone does not identify an exact retry attempt.
  Presence census distinguishes actual execution batches and original-call
  result responsibility. Decoded result/page bytes are diagnostic structural
  estimates (visible slice capacity plus live strings), not heap or RSS bounds;
  their enabled signal distinguishes unmeasured values from measured zero.

  Optional owner-storage coverage uses the same five phase boundaries: budget
  fallback scope with disjoint drain, Save-admission and synchronous-work subsets,
  plus a separate non-budget fence scope. Explicit owner tokens exclude ordinary
  async Save. Admission masks are captured under the original budget lock; disabled
  tracing adds no timing locks/clocks/scans. Scope/subset totals are not additive,
  waits measure the original synchronization/select interval rather than kernel
  parking, and absent fields/unreached phases remain unknown. Caller termination
  clips all open scope/subset intervals together; late work cannot mutate samples.
  A separate optional storage-count pause record follows those same five phases
  and longest-group ownership. It measures the interval from owner pause before
  Ready until a later owner pass consumes sufficient completions to resume;
  newly registered reads inherit an already open pause. Cancellation clips it
  without changing scheduling. It is neither occupied-worker time nor a split
  of append/apply/completion causes; overlapping Save and owner records must not
  be added. Missing fields are unknown, while present zero is measured zero.
- Slot Raft uses upstream asynchronous storage messages with one RawNode owner.
  Append completion publishes durable memory and dependent replies through a
  private completion path; external Step cannot inject storage messages or
  address reserved storage threads. Apply remains behind its append prefix,
  including HardState.Commit. Futures bind at Ready acceptance, so a delayed
  older-term Save cannot consume a new term's submitted FIFO.
  An append turn freezes at most four already queued records and merges only
  a compatible same-generation/actual-term prefix. Ordinary entries stay
  contiguous without replacement across members; whole HardState values retain
  the last compatible Term/Vote and monotonic Commit. Configuration, snapshots,
  apply-only and response-only work remain boundaries. One physical Save keeps
  every original response, apply fence and lease; later arrivals wait for another
  turn, and a failed group seals the generation before any successor Save.
  A Ready owns at most two completion records, charged until consumed or joined
  and retired. Limits are `min(4, normalized MaxApplyingTasks)` Ready owners / 8 MiB
  per Slot and `4 * Workers` Ready owners / `8 MiB * Workers` per Runtime. They bound
  new queue ownership, not upstream inputs, allocator overhead or total RSS.
  A full per-Slot owner count pauses before accepting another Ready and returns
  the shared worker. A paused pass drains private completions before new inputs;
  the first fully retired lease resumes the existing FIFO. No accepted Ready,
  extra payload queue or waiting goroutine is parked. Same-Slot message-only
  work may wait, while other Slots retain worker turns. Node/byte saturation
  and oversized legal entries still use one borrowed synchronous Ready;
  snapshots, configuration and compaction also join both lanes. Async and
  synchronous Save share `Workers` physical I/O permits. Close/reload join the
  retiring generation before its identity or storage can be reused. Close skips
  queued append work that has not entered Save; entered calls must return before
  reuse, while already accepted apply work drains. A Save failure seals its
  generation before any successor Save starts,
  even when the Raft owner has not yet consumed the failure completion. Fatal
  retirement clears completed mailbox records; unfinished Save/apply work stays
  charged until its physical completion.
  Terminal shutdown/failure resolves proposals still queued or borrowed by the
  current control batch before their submitted-Future handoff. The borrowed
  batch remains visible under the Slot lock without copying its payload;
  callbacks dispatch outside that lock and retain the exact terminal cause.
  Ordinary leadership loss keeps its separate submitted/pending semantics.
  Same-Slot scheduling pause can include append, apply and completion
  consumption; it is not owner occupancy and cannot be added to overlapping
  Save time. Successful sampled reads do not identify every failed SEND.
  Controlled single-worker progress and a many-worker workload cover different
  scheduling populations. The
  [same-request diagnosis](../reports/2026-10-24-sampled-raft-read-blocking.md)
  retains the original workload results and public held-Save regressions.

- Go 1.25.11 Git-root discovery recognizes a `.git` directory; a nested worktree
  `.git` file can therefore pick up an outer checkout's VCS stamp. The stamp alone
  does not establish compiled-source provenance. Exact reproduction uses a clean
  independent clone with a real `.git` directory and binds compiler, flags,
  embedded assets and binary hashes. Native Mac measurements do not constitute
  Linux performance acceptance; the linked assessment retains the reproduction
  result separately.

- Mixed presence RPC services retain their original service/executor budgets.
  Trusted entry opcode classifiers choose request cancellation only for reads;
  started mutations retain independent execution and unknown caller outcomes.
  Recovery batches preserve original call boundaries: each call may return up
  to 4096 routes, while each versioned response page also caps total routes at
  4096. A continuation shares one original owner deadline, validates membership
  and owner boot across pages, and never converts incomplete proof into offline.

- Transport `StopContext` fences new admission and joins actual request, late
  dial, connection reader/writer and observer completion. `ErrStopIncomplete`
  retains that generation for a later join; compatibility `Stop()` has only a
  bounded grace. A connection's `Done` means shutdown began, not that transferred
  payloads were released; reconnect cannot forget a retiring writer. Cluster
  lifecycle joins inbound handlers before outbound calls and their dependencies.
  Startup rollback retains unfinished owners, while ordinary cleanup errors
  still allow unrelated cleanup. This does not promise bounded termination of
  arbitrary noncooperative background adapters or certify throughput.

- Flutter EasySDK versions are selected in `docs-site/lib/easy-sdk-releases.json`;
  `/sdk/easy/flutter/streaming` documents independent peers and backend recovery.
  Preserve independent acceptance evidence for each pinned release.

### Recovery result ownership

Fully bounded recovery providers may fill up to 16 physical batches without
sharing the legacy 16-original-call guard. A separate per-generation 128 MiB /
196,608 row-capacity ledger prepays decoded backing, exact string clones and
lease metadata, including transient pages, scratch and overlapping old/new
accumulators. This resource allocation is 1/64 of the 8 GiB target node, not
inferred from sparse observed rows. It does not bound raw transport buffers,
input selector maps, Directory state, allocator overhead or RSS. Reservation
never waits while holding partial resources; denial fails the complete physical
round. Local, remote and old-protocol paths must all advertise and enforce the
same ownership capability; embedding legacy providers retain the old guard.
Per-call 4,096-row, per-owner 250 ms, FIFO/input/execution limits and exact fences
remain unchanged. Cancellation cannot return credits before actual provider
completion, installation and provider-reference release.

- No occupancy snapshot means unknown occupancy. Submitter warnings and worker
  first-attempt errors are different populations; neither alone attributes the
  remaining wait to RPC, disk or CPU. Historical recovery and submission results
  remain in the [assessment](../reports/2026-10-25-v3-gate-v2-readiness.md).
- Original-job submission queue timing separates the last canonical-Channel
  predecessor's callback release from waiting ready for a worker. Their sum is
  the existing queue interval; copied immutable failure diagnostics preserve
  missing versus zero. Router single-item timeout observations accumulate actual
  attempts across retries. Forwarding includes its downstream call and local
  completion includes the future wait, so neither is a pure socket or fsync
  measurement. Multi-item Router calls remain unobserved rather than reporting
  invented per-item intervals. These phases do not partition total SEND time.

- Ordered Channel submissions may seal an already-admitted single-key durable
  FIFO prefix into one routing call. Product composition targets 32 records
  (clamped by existing queue capacity) and the existing session batch byte target;
  larger original jobs stay intact without merging successors. This does not
  change Gateway ingress batching or admission credits.
  Multi-key jobs, trusted append-admission callbacks and transient sends are
  boundaries. Each original callback retains and releases its own record/payload
  ownership in order; no selected successor re-enters the ready queue. Queue
  dependency ends at predecessor release or cohort takeover, with zero ready
  wait for a sealed successor. Shared authority resolution joins until all
  participating callers end, without allowing the first caller's cancellation
  to poison live siblings or erasing an existing non-submission proof.
- Same-Channel idempotency recovery must not replay a later missing item past
  an earlier live retryable committed-proof lookup failure. Keep positive
  committed results, replay only an earlier safe prefix, and retain the typed
  retry reason for unresolved later misses. An unknown prior proposal never
  acquires non-submission proof merely because a later lookup or retry failed.

- Acceptance snapshot inventories race with normal external Raft snapshot
  publication and GC. A successful file enumeration followed by native stat's
  confirmed ENOENT may restart the entire inventory under the original absolute
  scan deadline and observed-at cut. Discard partial inventories; never skip
  vanished paths, reset the budget, or promote incomplete evidence. Find errors,
  other stat failures, invalid types/sizes and sustained churn still fail closed.

- Presence recovery's bounded FIFO can evict an initially known UID while
  installing another UID's complete proof. Built-in Directory readback captures
  the known/missing partition under one lock and reads current routes under the
  same distributed fence and separate local generation marker. Only initially
  known proofs ignore residency loss; original misses still require current
  proof, so a new instance joining an old flight cannot invent offline state.
  Scopes remain caller-local and charged; wrappers retain the original port.
  This fixes a deterministic 1,025-UID readback failure, not the unjoined R13
  online-delivery deadline or full 2,000 SEND/s qualification.

- Metadata ordinary/backup and both message backup streams own their pinned
  engine view until producer completion. EOF/error follows view release; Close
  cancels and closes the reader before joining the owner. All closers join the
  same completion signal, including recovered producer panics. Callers must
  finish streams before closing their database. Real Linux public-API tests
  reproduce the old early-Close leak; the original migration CI full-EOF
  interleaving remains source-supported rather than uniquely reproduced.

- A SEND diagnostic reference binds one original upper invocation to an assigned
  physical ChannelAppend RPC identity, not to server receipt or business success.
  Multiple batch members may share that request; routing and client retries may
  produce several distinct requests. Never choose one member as a shared parent.
  Missing, disabled, exhausted and local-only observations remain explicit;
  a nil RPC trace alone does not prove a local path or a disabled recorder.
- Diagnostics retain one global event ring and separate bounded stage indexes.
  RPC and forwarded-append stage indexes recall recent, longest positive-duration
  and non-OK candidates within their existing ID budgets. They cannot pin an event
  after global-ring overwrite or reconstruct phases not selected before execution.
  Query limits do not increase index capacity, and retained sample percentiles
  are not population SLOs.
- SEND attempt linkage requires the independent default-off
  `diagnostics.attempt_link_enable` capability. Its 65,536 fixed compact rows and
  two fixed 131,072-slot indexes are separate from the existing event ring; they
  retain anonymous message/actual-CONNECT fingerprints, ClientSeq and a fenced
  per-frame admission token, not payloads, sessions or caller contexts. At most
  two opaque forward-RPC references belong to each original. Reused tuples,
  upper trace identities, reconnect scopes, overwritten or unfinished evidence
  stay ambiguous/unknown; no generic global uniqueness is claimed.
  The authenticated node-local POST `/debug/diagnostics/send-attempts/query`
  accepts at most 16 combined attempt/RPC selectors in 8 KiB. Summary and typed RPC
  responses cap at 64 KiB and 256 KiB; exact RPC lookup checks both event/sample
  identity, side and service, never falling back to latest or querying peers.
  Product summaries do not pin lower RPC samples past the old ring's retention.
  Benchmark opt-in is independent, retains the first 16 confirmed-late originals per
  worker generation and publishes detached live/final optional protocol-v15
  diagnostics. Optional malformed evidence cannot alter native counters,
  Evidence v3, native report counters, deadlines or gates. A successful write callback is not
  socket flush/client receipt; missing clocks and identity bridges remain unknown.
  Summary stage timestamps project existing monotonic offsets onto ingress wall
  time; they are not independent post-clock-adjustment wall observations.
  The fifth `message.send_durable` fact retains only duration/result; retries
  may contribute a segment sum. Its zero StartedAt and false EndDerived never
  establish a continuous interval or retain the event publication timestamp.

- Batch storage lock admission must not retain earlier Channel locks while
  waiting for a busy later append/checkpoint lock. Leader append, follower apply
  and checkpoint batches share the same all-or-release acquisition helper.
  Cancellation before commit ownership is definitely-not-written; admitted
  mutation locks and pins remain owned until terminal finalization.
- Background storage workers use an owner context, not the caller context.
  Their optional CommitObservation must transport admission, queue and collect
  timings to sampled request owners even when context tracing is absent. Direct
  context traces keep their original physical spans; typed owners use the
  existing cohort for physical work to preserve the 32-span bound. Message
  append lock/preparation spans cover an engine/class group and may include
  later-rejected items, while actual cohort membership remains prepared-only.
  Preparation ends before ownership/pin/MQTT preparation and Submit; remaining
  gaps are unknown, never automatically RPC queueing, CPU time or fsync.
  Its optional fixed numeric child totals outer frontier and item-preparation
  calls on the admitted parent span. Invalid or unfinished categories stay
  unknown; finished samples and clones are detached. These are shared group
  wall intervals, not individual request CPU or physical commit durations.
- Lifecycle report v8 retains the exact native five-minute latency sums,
  threshold fractions and continuous-breach state for three fixed operations.
  The first terminal cut freezes this child; later cleanup cannot refresh it.
  Positive ten-minute qualification remains separate, and no numerical gate
  changes. Legacy v7 without this child is readable as unknown diagnostic proof;
  current terminal handoff requires v8/v2 or v12/v6. Missing evidence never becomes pass.
- Chat-lifecycle code38 is a fresh-clock dispatch miss before SDK admission,
  not an accepted product SEND or a delivery-loss proof. Optional driver timing
  retains the first 16 numeric prefixes per generation, stops extra timing at
  saturation, and marks clock regressions unknown. Final-only protocol-v15
  records and their terminal sidecar do not alter five-field Evidence or gates.
  The opt-in completed-Gosched wall aggregate uses an independent monotonic
  probe and overlaps unchanged Residual; absence or invalid clocks stay unknown.
  It proves neither actor CPU nor Runnable time. The named optional JSON child
  is isolated without weakening native strictness and requires same-source peers.
- Worker expiry validates cleanup lifecycle and reservation state before using
  a conservative atomic deadline bound to skip the online-table lock and scan.
  The bound includes leased non-anchor sessions; a pinned overdue deadline
  stays due until release. Login publishes earlier deadlines under the table
  lock, while removals may leave an earlier stale bound. Actual due scans keep
  complete-set capacity admission and recompute the retained bound in one pass.
  This removes unnecessary lock coupling; it does not prove that an observed
  expiry wall interval was CPU work, lock contention or VM descheduling.
- Worker runtime tracing uses the independent default-off CLI opt-in
  `WK_CHAT_LIFECYCLE_RUNTIME_TRACE`. A valid authenticated current failure
  Snapshot GET or Checkpoint POST can request one process-owned asynchronous
  export in `--work-dir`. The coordinator uses Checkpoint POSTs for periodic
  and terminal evidence; diagnostic notification must cover that entry as
  well as operator Snapshot GETs after the same validation. Notification and
  export must not delay Snapshot, Checkpoint, Stop, UnexpectedExit or
  TERM-to-KILL. The 8MiB/10s recorder settings are soft retention targets;
  output caps are 16MiB for the private trace and 4KiB for its receipt.
  Pending, partial, unjoined or evicted observations retain unknown coverage.
  Expiry regions include synchronization and scheduling; Go Running intervals
  are wall time and may include OS/VM descheduling. No CPU profiler is enabled,
  so remaining Running time cannot be called pure scan CPU. These artifacts
  do not change protocol15, native report counters, Evidence v3 or acceptance thresholds.
- Optional Linux worker CPU bounds require both private driver diagnostics and
  `WK_CHAT_LIFECYCLE_DRIVER_CPU_DIAGNOSTICS=1`. A MONOTONIC / PROCESS_CPUTIME_ID /
  MONOTONIC sample at actual owner entry and the first native code37/38 miss
  retains at most16 failed turns per generation. Process CPU includes all
  threads and GC; its delta is only an upper bound on actor CPU in the enclosed
  work interval. Low CPU alone cannot distinguish lock waits from descheduling.
  Failed, regressing or wider-than1ms clock brackets remain unknown with raw
  numeric bounds; this1ms diagnostic-quality rule is not an acceptance gate.
  Post-join detached records cross a nonblocking channel into one private
  asynchronous64KiB CLI sidecar per process. Stop never waits for its IO.
  Neither protocol15 nor native evidence, reports, counters or gates include it.

- Write-readiness proof uses actual hash mapping, replica/config fences, live
  leader/term and node-local authority epochs, with one internally consistent
  publication per cut. Presence generation claims may advance Controller logical
  revision without changing this authority. Such revisions must not revoke or
  renew the original two-second proof; observed authority ABA still revokes it.
  This mechanism is regression-tested; the Mac full-scale startup/2h result
  remains a separate verification, not implied by a passing seam test.

- Controller Raft Store publishes one immutable last-successful durable read cut.
  Storage reads and empty Ready avoid the writer I/O mutex; fresh quorum and the
  actual FSM/durable-applied watermark remain required for ReadBarrier success.
  The view owns entry headers and every ConfState slice, sharing only immutable
  record/snapshot payload. Applied-only publication reuses headers/payloads.
  Failed persistence and later no-op returns never publish dirty writer state;
  this is not a live repair protocol after a fatal storage error.

- Controller Raft coalesces already-waiting local proposals or buffered peer
  Steps in separate homogeneous turns, up to 128 admissions and a 4MiB
  accumulated encoded-byte fairness cut. The final received input may cross
  that cut once; this is not a payload or hard memory limit. A Step turn never
  admits a local future before its Ready is persisted/bound; the existing
  FIFO/type tracker must not confuse peer/election entries with local proposals.
  Every Step still updates role and retires reads on leader loss before I/O.
  Tick, read/control scheduling and all durability/deadline checks remain.
  Cold CONNECT and native 2h qualification require independent actual results.

- Full Presence cooperative recovery retains its original FIFO and sixteen
  physical executors, but a turn may process up to four pages. Cumulative 4,096
  rows or 4MiB logical route bytes cause earlier yielding; the last received
  validated page can cross a soft cut once. Save these numeric costs before
  releasing/clearing the owned page. A full page still yields immediately;
  empty/small owner pages can finish without repeatedly queueing behind Claim.
  Resume clears work counters only. The original owner1s/scan2s deadlines,
  exact owner Ends/final validation and all credits remain, including queue wait.

- Full Presence startup attempts each currently routed local authority once before
  business HTTP/Gateway admission, sharing the initial 30-second readiness budget.
  Preparation uses ordinary recovery FIFO/member/key/metadata/result ownership,
  sixteen physical turns and original scan/owner deadlines, with no synthetic UID.
  Partial/unknown coverage is not global readiness or offline evidence; seed-join
  pre-activation and restore maintenance defer this pass. Stop joins late providers.

- Optional invocation summaries retain eight fixed phases: the original five, shared permission-batch/pre-append intervals, and the longest remote service91 origin RPC wrapper per original token. The last slot borrows the existing RPC metric clock (marshal/call/decode), preserves the first equal-duration fact and is independent of the retained RPC identities. Local/no-metric clocks stay unknown. It is not a sum, server time, network time, exclusive CPU or append completion. No new event-ring publication, clock, RPC, command field or UID history is added. The opt-in row ceiling is368bytes (23MiB/65536rows), with the original two fixed indexes separate; default-off construction remains absent. Private same-source capture accepts exact oldfive/seven or neweight typed phases within its unchanged output/request caps.
- Both legacy and Full Presence RPC registration/commit preserve bounded local activation-phase/provider evidence before encoding route-not-ready or deadline status. Deadline uses a distinct fixed event; canceled and unknown errors add no activation event. Full wire status still drops source details; receiver logs use the same fixed formatter and original register-route digest, never raw identities/cause text. Token-only commit cannot invent a route digest; reads and other mutations add no activation event.
- Chat-lifecycle attempt-link diagnostics preserve first16 confirmed-late keys and an independent16-record sample of original hot successes strictly above the configured P99 or explicit local P95 duration and before the first deadline. The explicit p999_reserve8/v1 policy reserves8 recent strictly-above-P999 successes against primary-only churn; remaining slots retain recency. Its ordinal gaps and tail limit are validated separately from legacy latest16 evidence, and exporter binding records the policy. This is selected diagnostic evidence, not a population percentile or physical-latency repair. Both borrow SDK clocks and opaque attempt keys; no UID history or native counter is added. Worker protocol19 isolates peers; P99 reportv8 and16hist remain unchanged, and the 64KiB v2 optional sidecar omits malformed new children independently. Anchors alone do not prove a product substage or archive server traces. The optional local postload exporter verifies native final fences and exited coordinator before at most18 loopback-only exact queries within8s/4MiB, joining at most16 SID21 references; it never retries or overwrites output. Its owner retains original verdict/cleanup and must invoke it before product teardown. Diagnostic overhead is not ordinary acceptance evidence.

- Shared permission-read diagnostics copy at most64 original value tokens onto the existing execution context, retaining its own cancellation and no caller Trace parent. Only remote service91 envelopes get passive terminal captures: native sampling/recorder state is unchanged and unsampled references stay unknown. Summary rows retain two permission references independently of the two append references, with separate overflow and epoch/wrap fences; the eighth fixed clock slot raises raw opt-in arrays from33 to34MiB/node (oneMiB), while allocator/context overhead and RSS remain separate. The same-source postload reader shares its existing16 identity budget fairly between append21 and permission91 within the unchanged18request/8s/4MiB caps; local calls invent no RPC.

- Custom local shakeout hot SENDACK may explicitly select `p95` instead of `p99`; the two are mutually exclusive and cold/formal policies remain P99; sync can select P95 only with the separately versioned paired local policy described below. Exact scalar ACK counts use denominator20 (at most5% strictly above the duration), independently of P999/1000 and the first-attempt budget. Existing fixed rings, five-minute persistence and ten-minute/1000each/fresh<=5s qualification stay unchanged.
- Local hot-P95 with independent hot P999 reports use v9/thresholdv3 and P95-named gatev2 evidence; ordinary P99 stays v8/thresholdv2/gatev1, legacy v7 stays diagnostic-only. Strict schema/config/fraction/field matching rejects reheadered or mixed evidence; local v9 cannot enter formal/capacity continuation. Sealed failures never acquire a new policy.

- An explicitly paired local shakeout/soak policy uses `hot_sendack: {p95: 600ms}`, `hot_attempt_timeout: 2s`, and `sync: {p95: 1s, p999: 3s}`. Hot P95<=600ms implies P95<=1s, so its redundant one-second condition is folded and has no active hot P999. Cold P99/P999 remain2s/5s; sync P999 remains0.1%; each P95 permits5% strictly above. Half-configurations and formal/capacity use are rejected. This policy emits reportv10/thresholdv4/gatev3; v7/v8/v9 retain their original meanings. Worker protocol19 isolates live counters, binds sync P95 to actual successful-sync histogram counts and rejects inactive-tail/drifting/regressing evidence. Optional hot samples without an active P999 use latest16 primary recency with no tail-policy label. Default LocalConfig stays unchanged, as do first-deadline/correctness/five-minute persistence/ten-minute duration and1000-per-class/five-second freshness requirements. A new policy never relabels sealed failures or proves a physical performance repair.


## Automatic v3 format upgrade

- Product startup supports registered format 1 to 2 through a verified retained cold backup, crash-atomic bounded metadata batches and final atomic format publication. All cluster nodes require matching binaries and a coordinated cold upgrade.
- Old UID-person Channel SendBan means a UID-wide policy: project it into User state, including policy-only users, and clear that legacy source flag. Old snapshot rows and pre-policy-version TLV command replay must perform the same translation; live decoders remain strict.
- Metadata global System 7 retains the migration cursor/witness outside Hash-Slot replacement. New Channel delete commands carry policy-version tag 8 to distinguish current semantics. Rollback restores complete per-node and external Controller generations. See `docs/development/DATA_FORMAT_UPGRADE.md`.

- Inbox-source cursor Init, like group-source Init, permits at most three proposals
  after a definite CAS rejection and fresh evidence of a newer parent with the
  same Owner and complete subscription child. Keep the first durable consumption
  boundary; unknown replies and changed intent never grant retry.

- MQTT native `SizeBytes` is a replica-local accounting hint; canonical replay
  binds actual payload length. After independent native and anchor verification,
  replay imports retain a sufficient larger prepaid charge without refund or
  grant growth. Insufficient/corrupt receipts fail closed; ordinary funding
  continues to require exact charges. This also holds after original trimming.

- Chat-lifecycle phase boundaries and metric captures share a fractional-second
  clock; mixing their precision can make adjacent evidence rows regress. Flooring a
  measurement end to whole seconds can exclude an already observed worker cut
  and falsely invalidate its profile trigger against the frozen timeline.

- Person-directory recovery reads must not occupy the completion scheduler. The scanner reserves one page within the same 512-task budget; the scheduler publishes completed Prepare results and handles Stop independently, joining scanner and workers before shutdown.

Queued person-directory worker batches may share one existing 64-task projection
when already available. Queue ownership is serialized only while taking a
bounded FIFO prefix; an unfitting head remains charged to the same 512 inflight
limit for the next worker. There is no fill timer or added worker. Public real
cluster coverage proves 73 durable Ready fences and 146 UID generations after
eight held successful writes and four queued 16-item requests. A trailing
admission witnesses that the 64-task prefix was dispatched before release.
The baseline uses four 16 waves; the candidate one 64 wave, with one trailing
task. An 80-task prefix preserves page limits and all ownership; its trailing
task may legally join the second 40 page. This local resource contract does not
prove recovery of the 5000-online workload.

- Shared SEND permission cohorts may publish each caller once all of its own
  original inputs (including duplicates) have terminal, fully validated facts.
  An unrelated node envelope must not delay that publication. The unchanged
  stale-route retry precedes terminal publication; late callers always start
  fresh reads. Per-input reverse links keep publication linear in original
  inputs. Early return retains prepaid data credits until all actual workers
  join; last cancellation and Close remain physical joins. The real three-node
  public RPC adapter test proves independent completion, mixed-result integrity,
  cancellation/Close and new reads. This alone does not prove the original
  5000-online/1000-SEND/s workload passes.

### Independent source admission publication

Person-directory preparation consumes actual admission callbacks while independent source-node groups run. A group waits for its own admissions and retains the original 64-item RPC chunks/four origin workers. Its final fresh Ready/runtime proof remains mandatory. Cancellation does not abandon the admission owner or RPC workers. A real three-node public regression holds one successful Slot admission return for at most two seconds and checks an unrelated source can publish Ready first; this proves scheduling behavior, not original-scale recovery.

## Chat-lifecycle original SEND budget

- The reviewed Linux rehearsal and formal YAML use `thresholds.latency.first_attempt_timeout: 5s` for all original SENDs. Hot and cold retry waits remain 2s and 5s, with the original delays and counts. Formal P99/P999, correctness, and resource gates are unchanged. Capacity and recovery inherit the passing formal policy and reject a checkpoint with different thresholds.
- Explicit 5s reports use v12/v6 for the formal P99 policy and v11/v5 for local paired-P95. The existing v8/v2 formal contract reads the omitted budget with its original waits and config digest. Readers reject relabeled policies and require the explicit canonical budget for the new reports.

- Person-directory projection consumes completed physical UID membership
  groups while other groups are in flight. Both memberships must succeed
  before committing the exact source generation Ready. An early Ready result
  does not refund task or worker ownership until the shared batch joins.
  Membership and Ready calls share ten in-flight Slot proposal credits
  through the projection callback context.

  Retain original queued preparation groups when combining membership writes.
  Ready commits batch all eligible tasks within a completed group so a request
  that still has pending work does not force partial Ready writes.

- Person-directory workers keep the original Prepare groups after merging queued
  work. Mixed cohorts join at most two Ready workers with the membership wave's
  existing ten Slot proposal credits. A slow Ready return cannot stall membership
  publication for another group. Release task capacity only after both paths join.

## Local macOS and locale test notes

- On macOS, `internal/usecase/mqttsession` and `internal/infra/migrationv2` can
  exceed Go's default 10-minute test timeout locally (each completes in ~20s on
  Linux CI); pass an explicit `-timeout` when running them locally.
- Run `scripts` awk summary tests with `LC_ALL=C` under comma-decimal locales
  until every summary script enforces `LC_ALL=C` internally (tracked in `#1179`).
