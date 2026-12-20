---
scope: package
summary: Owns entry-independent message permission policy, send orchestration, committed sync, and message-event projection contracts.
---

# Message Usecase Flow

## Responsibility

`internal/usecase/message` evaluates legacy-compatible SEND permission policy,
orchestrates pre-append hooks and person-directory establishment, delegates
allowed work to `channelappend`, reads committed message pages, and validates
message-event projection requests.

It exposes usecase DTOs and reasons shared by gateway and HTTP adapters without
depending on their frames, JSON, or concrete cluster runtimes.

## Boundaries

- Channel authority routing, message-ID allocation, durable append,
  idempotency, realtime `NoPersist`, and post-commit delivery belong to
  `internal/runtime/channelappend`.
- Permission stores return raw authoritative facts. This package owns policy
  order and reason precedence.
- Concrete Slot, Channel, cluster, gateway, and access types must not cross the
  package boundary; the import-boundary test enforces this.
- Message-event buffering and durable reduction are owned by the injected
  store; this usecase validates and normalizes requests.

## Main Flows

`CheckPublishPermission` reuses person/group policy with uncached authority reads
and a narrow UID/ordinary-target query. It fails without authority and performs no
SEND hooks, directory writes or append; delayed publications must authorize again. PrepareWill runs payload-only hooks; SendPreparedWill rechecks fresh policy and delegates frozen output through ordinary directory/append without rerunning transformations. A trusted Will admission callback stays on the origin batch item, outside hooks and wire metadata, for the router to consume.

1. `SendBatchEach` uses an allocation-tight single-item path at cardinality one;
   larger batches coalesce equivalent raw permission reads. Both evaluate the
   same legacy policy, wait for each ordinary persistent person directory's
   generation-fenced Ready proof plus its coherent runtime authority, run hooks
   in original order, and copy aligned `channelappend` results to original
   indexes. Each group submits its contiguous directory-ready prefix and publishes results in order. A cold head fences its group.
   Product Gateway SEND groups by session and canonical Channel. Callers without
   a Channel order key use session grouping.
   Scalar/batched hot sends reuse the current permission Ready fact without a cross-request cache or extra directory RPC.
   NoPersist, SyncOnce and request-scoped sends keep their existing paths.
   Optional `SubmitBatchEach` joins the same preparation, then transfers append completion to an injected bounded admission owner. Fresh non-person `PermissionReadChannel` facts attach origin-only `ChannelMetadata` (`Large`, `SubscriberMutationVersion`) when hooks keep the target. Admission progress never reads completion state; serialized publication and deadline cleanup join both preparation and all results. Callers own cross-batch order and reservations.
2. Single and batch sync validate membership and visibility, canonicalize
   Channel IDs, and pass page intent plus an independent visibility floor to
   `PageReader`. It owns latest-page selection, scan bounds, bounded lookahead,
   filtering, bounded continuation, ascending order, and `HasMore` for sync and
   plugin reads. Batch preparation reads exact UID memberships together, then batches terminal
   channel state for valid memberships. Both ports are request-scoped and preserve
   input alignment; point-only adapters retain at most eight concurrent reads.
   All reads join and input-order failures resolve before any message batch starts.
   The committed-record adapter executes routed scans and transfers owned records.
   `PageReader` filters its first wave in place and clears discarded references;
   sync transfers concrete PageReader pages directly and defensively copies custom
   reader pages, including nested JSON event snapshots. Both paths optionally
   enrich stream messages with bounded event metadata.
3. Legacy event sync reads a bounded durable sequence page through Slot authority,
   preserves original cursor/filter order, and does not invent event history.
4. Exact message lookup reuses membership/visibility preparation and executes
   bounded authority-routed index reads; limits or inconsistent evidence fail
   without partial results, and overlapping selectors are deduplicated.
5. Event append validates and canonicalizes its projection key, then delegates
   cache or durable projection behavior to `MessageEventStore`.

## Invariants and Failure Semantics

- System UID, system device, disband, group membership, denylist, allowlist,
  stranger, agent, and visitor rules retain their documented precedence.
  Equivalent reads may be coalesced; commands and outcomes may not.
- A missing submitter is route-not-ready. Permission, directory, or hook
  failures remain item-local; batch order and cardinality are preserved.
- Before-send validates publication provenance before callbacks. Empty MQTT input/replacement is valid; native bodies stay nonempty and nil replacement preserves input.
- Permission and directory concurrency, batch sync size, page limits, event
  enrichment, and observer data are bounded. No identity enters metric labels.
  Submitter deadline errors preserve the original cause while attaching only
  permission, pre-append, submitter, and pre-submit-budget timings for the
  entry adapter's single existing diagnostic record. When supplied by the
  admission owner, copied per-job queue (Channel dependency and ready-worker),
  sender and pre-callback durations accompany that record. Single-item Router
  phases may separately describe resolution, admission and local/remote
  completion across retries; absent observations remain explicitly unavailable.
  Permission admission errors may also carry an identity-free value snapshot
  of rejected reservation reasons and occupancy; wrappers preserve original
  error text and identities, and missing observations remain absent.
  Optional SEND tracing retains an original result-ready clock until its
  ordered emit attempt. This wait includes publication-mutex contention,
  excludes the emit callback, and changes no result, context or deadline.
  Independently enabled invocation summaries borrow existing permission and
  pre-append clocks through original context tokens. These are shared batch/lane
  intervals, not exclusive per-item CPU; absent measurements remain unknown.
  Shared raw-read contexts carry at most64 original value tokens for passive
  permission RPC linkage, without borrowing member cancellation or Trace parents.
- Terminal source-Channel checks are authoritative and bypass stale permission
  cache state.
- Page preparation never rewrites a caller start sequence to enforce visibility;
  `PageReader` interprets latest intent and the floor together. Command filtering
  remains in the use case. Hidden raw records advance a monotonic scan cursor
  until limit+1 visible records or the range end proves `HasMore`. Reads use
  at most 64 aligned waves per Channel, each limited to the remaining visible
  demand plus lookahead and at most 1,024 raw records, with a five-second
  context; exhausted budgets or invalid progress fail instead of implying end
  of history. Plugin reads retain separate authorization and response contracts.
- History sync reads committed data only. The explicit persisted-batch method
  reuses membership, page and event policy for conversation recents, without
  falling back to the committed reader or treating missing storage as empty.
  Persisted scans use at most 1 MiB per Channel wave and 8 MiB per batch across
  waves; byte-limited short reads continue instead of falsely ending history.
  Reads never mutate membership. A new person
  conversation without membership returns an empty page without a Channel read;
  missing group membership and tombstones still fail validation. Single and batch
  reads map storage and routed Channel-not-found errors to empty pages after
  membership validation; other read failures remain errors.
- Stream-finish projection fails closed when authority movement loses required
  cache-only lanes; callers must replay deltas or provide a complete snapshot.

- Legacy reads may expose `wk3-legacy-<message_id>` only for an empty stored client number. Exact lookup tries the real client-number index first, then at most one bounded Message-ID read for the alias, retaining visibility and original stored fields. It is not a SEND or event mutation key.

- Ordinary payload edits validate an existing committed message and submit a lifecycle-fenced Slot CAS with idempotency and the caller's expected restore epoch. CMD/SyncOnce, nonpersistent and stream messages are excluded. Single-channel edit cursors use a fixed-size canonical identity digest, bind user visibility, channel incarnation and restore epoch, and reset valid matching format-1 cursors to format 2; bootstrap captures a baseline before visible history reload. Latest-index pages revalidate originals and never create missing messages. Body-free notification progress reads pending identity/retention without payload hydration and uses a previous-cursor CAS, and retention cleanup rechecks the durable floor. Both committed and persisted page assembly enforce a total payload budget after replacement growth.

- Successful edit CAS/idempotency responses optionally schedule their returned identity/version through a nonblocking post-commit callback. Notification failures never change the committed edit result; the worker uses the same authoritative dispatcher and durable progress checkpoints.

- Public stream events validate the committed base identity, then dispatch through an optional narrow sender with four request-owned admission slots, 128-member authoritative pages and a five-second fanout budget. Post-acceptance delivery failures never undo storage; non-public events are not broadcast. Producers serialize events per message and clients deduplicate EVENT IDs; UTF-8 text offsets support snapshot recovery.

- UID SendBan and actual source-Channel SendBan/Disband precede all system identity, system-device and plugin exemptions. Person policy applies to the canonical pair in both directions; CMD inherits the source. Explicit-recipient sends check only UID policy. One mixed-type plan deduplicates mandatory and auxiliary facts; only membership/list facts may use TTL. Equal-budget requests share sealed reads while retaining independent cancellation outcomes; hook identity changes require fresh authorization and target directory admission.
- Message threads (`ChannelTypeThread = 13`) authorize against `1`/`2`/`12` parents, validate visible persistent roots, isolate thread scans from parent `JoinSeq`/`DeletedToSeq`, project DM peer views, reject `SyncOnce`/`RequestScoped`/nesting, and summarize persisted threads without actor activation.
- `ChannelTypeAgentGroup = 12` (and `t1/12/...`) enforces uncached authoritative `read_only`/client-`wake_all` checks, falls back to authoritative `GetAgentGroupMember` across read/thread-send paths (including tombstoned former humans re-added as agents), and drives deferred `stream.finish` handoffs with strict `Mutated && LastEventID == EventID` single-wakeup and Presence-confirmed offline webhooks.

## Read First

- [Permission policy](permission.go)
- [Batch permission reads](permission_batch.go)
- [Send orchestration](send.go)
- [Committed sync](sync.go)
- [Message-page policy and read seam](page_reader.go)

## Update Triggers

Update this file when permission precedence, batching or caching, hook order,
append delegation, sync visibility, event projection ownership, or the import
boundary changes.
