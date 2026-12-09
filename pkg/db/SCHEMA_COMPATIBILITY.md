# pkg/db Schema Compatibility

This document explains how to add fields to existing `pkg/db` tables without
breaking old data, rolling upgrades, rollback, snapshots, or diagnostics.

The short rule is: make durable formats append-only, make new fields optional
when reading old rows, and do not make new indexes or new field semantics
correctness-critical until old rows and mixed-version nodes are handled.

## Compatibility Targets

Every existing-table field change must define what remains compatible:

- Old on-disk rows must be readable by the new code.
- New rows should be readable by old code during rolling upgrade whenever the
  table can be touched by old and new nodes at the same time.
- A rollback should not turn rows written by the new binary into corrupt rows
  for the old binary.
- Hash-slot snapshots, channel snapshots, indexes, inspect APIs, and legacy
  compatibility wrappers must remain internally consistent.

If any of these cannot be true, the change is not a simple field add. Treat it
as a format migration and gate it behind an explicit rollout plan.

## Send-policy format 2

User SendBan/SendBanVersion and Channel SendBanVersion use strict appended
fields in directory format 2. Product startup now upgrades explicitly registered
format-1 directories after a verified cold backup. `db.UpgradeFormat1` owns the
backup/publication boundary; `meta.DB.UpgradeFormat1` owns bounded conversion and
its crash-atomic global System-7 cursor. This witness survives Hash-Slot restores.
Legacy UID-person Channel bans project into User policy, preserving credentials;
legacy snapshot rows and pre-policy-version TLV commands receive the same
translation during recovery. New delete commands carry policy-version tag 8 so
later deletions do not accidentally clear User policy. Current live decoders
remain strict. Unknown/unregistered data, mixed binaries and direct old-binary
rollback stay unsupported; restore the full cold generation for rollback.
See [operator procedure](../../docs/development/DATA_FORMAT_UPGRADE.md).
Snapshots and JSONL transfers preserve policy values and revisions. Slot commands
67, 68 and 69 remain permanent. Generic online FSM upserts retain policy; exact
low-level Shard upserts remain offline import primitives.

## Stable Durable IDs

AgentGroup (`ChannelTypeAgentGroup = 12`) adds metadata tables 30
(`agent_group_policy`) and 31 (`agent_group_member`), Slot FSM commands 85–89
(`UpsertAgentGroupChannel`, `UpdateAgentGroupPolicy`, `AddAgentGroupMembers`,
`RemoveAgentGroupMembers`, `UpdateAgentGroupMemberAttributes`), Slot read RPC
114 (`RPCSlotAgentGroupRead`), optional `MessageEventAppendResult` TLV tag 10
(`Mutated`), and message `publication_metadata` wire version 3
(`SourceAgentGroup = 3`, carrying selective wakeup `wake_uids`/`wake_all`,
`trace_id`, `causation_msg_id`, and `hop_depth`, bounded to 4,096 bytes).
`pkg/dataformat.CurrentVersion` remains `2` and no existing table row layout or
native WKProto v6 wire frame changes. Native Hash-Slot snapshots, `pkg/db/inspect`
(`meta.agent_group_policy`, `meta.agent_group_member`), and offline JSONL transfer
(`meta.agent_group_policies`, `meta.agent_group_members`, omitted when empty for
legacy bundle parity) preserve both tables and publication metadata. Upgrade all
cluster nodes to a build supporting tables 30–31, commands 85–89, RPC 114, and
publication wire version 3 before enabling `channel_type = 12` traffic; rollback
after writing `channel_type = 12` data requires restoring a pre-feature backup.
See [the AgentGroup specification](../../docs/specs/agent-group-channel.md).

MQTT aggregate storage adds metadata table 28 (`mqtt_storage_ledger`) and Slot
command 79. One hash-Slot row holds at most 1,024 non-expiring node grants with
revision/bytes CAS, startup debt and Controller roster revision. Key-bound v1
checksummed fixed JSON has a symmetric 256 KiB bound. Native metadata snapshots
and inspect catalog include the table. No old business column is reinterpreted.

Message table 1 System 17 contains derived v1 fixed uint64 per-position charges;
System 18 contains one strict bounded v1 JSON exact manifest/nonce funding ticket
(Prepared, Consumed or Canceled). Native snapshots preserve them; factory reopen
rebuilds charges from canonical source/replay state before product admission.
Replica exchange version 7 carries separate funding prepare/cancel kinds, never
Channel durability votes. Channel append replies add closed `not_submitted`
evidence and reject contradictory successful identities.

Native proposal/entry format 7 explicitly binds one recovery barrier to its
complete authority fence. Its digest has a distinct v7 domain. Formats 1–6 keep
their existing digests; historical untyped v1 barriers are never inferred from
payload spelling. MQTT internal classification and capacity exemption require
verified native formats 4–7. Ordinary SyncOnce business content is charged.

All cluster writers and recovery/transfer tools must match before activation:
older writers bypass funding and reject new exchange/native formats. Perform a
cold coordinated upgrade and preserve a pre-feature backup for rollback.
Existing protected debt above new limits remains readable/deliverable and closes
new admission until proved retirement; this is not a physical disk quota.
See [the capacity contract](../../docs/specs/mqtt-storage-capacity.md).

MQTT Session table 22 adds index 3, `idx_mqtt_session_reclamation`, in primary
namespace/ClientID encoded order. Eligibility means an ended generation exceeds
the existing column-30 reclamation marker. All ordinary Session writes maintain
it. Table 22 System 1 stores one version-1, key-bound checksummed fixed backfill
checkpoint per hash Slot (Done byte and two sized identity strings); its maximum
encoded size is 2200 bytes. Command 76 commits at most 64 historical rows plus the
checkpoint without changing Session values/revisions. Read kind 23 requires Done
and strictly validates pinned index/primary witnesses; missing coverage is never
empty work. Raw metadata snapshots preserve both spans. Historical rows remain
readable, but matched writers are required before backfill: older writers can omit
new eligibility behind a completed cursor. Use a pre-feature backup for rollback;
MQTT JSONL and restore reactivation remain unfinished. See
[Session reclamation](../../docs/specs/mqtt-session-reclamation.md).

Metadata table 3 (`channel_runtime_meta`) System 1 now retains one incarnation
floor per deleted channel ID/type under its existing hash-Slot prefix. Its key
uses the runtime primary-key layout; its key-bound version-1 checksummed fixed
envelope contains one big-endian uint64. It is not a runtime row. Physical
deletion atomically retains the maximum channel/leader/route/directory/write-fence
version, withdraws person-directory readiness/tasks and invalidates MQTT inbox
admission. Only explicit create can reopen the absent identity, assigning versions
above that floor. Late upserts and directory admission cannot resurrect it.
Create results keep their wire format; callers reread actual committed versions.
Native snapshots and portable binary metadata streams preserve registered System
spans, including deleted identities. No old row encoding changes, but all writers
must match: older binaries can erase/reuse authority. A pre-feature backup is
required for rollback; old deletion history cannot be reconstructed. MQTT JSONL
transfer and distributed restore activation remain required before product access.
See [runtime incarnation fence](../../docs/specs/mqtt-runtime-incarnation.md).
MQTT read RPC 106 kind 22 exposes that existing floor and the live runtime from
one snapshot. Optional `runtime_channel`/`runtime` fields are absent on older
queries/replies, preserving their JSON. New reads require matched peers; no
durable format, backfill or write semantics change. Physical identity does not
cover business Channel deletion or restore generations and cannot authorize
Will redispatch. See [runtime source reads](../../docs/specs/mqtt-runtime-source.md).

Message table 1 System 16 retains keyed Will publication receipts independently
of ordinary history. Its key appends sized server-Will key and UID; its key-bound
version-1 fixed envelope stores sequence, message ID, original timestamp and the
versioned SHA-256 of length-delimited UID, client number, body and metadata.
Append/follower apply writes it with the original; physical trim preserves it,
materializing missing legacy receipts only from still-present originals in that
same trim batch. Suffix rollback removes the corresponding suffix receipts and
retained-prefix admission rejects duplicate server identities. Local reads pin
checkpoint/original/physical-retention evidence; they grant no cluster authority.

Populated receipt backups require binary version 4 (existing System section and
v3-compatible replay fields). Native backups remain versions 1–3; new readers
accept them through the same complete semantic preflight. Receipt message IDs
participate in allocation statistics even after their bodies are gone. No
historical receipt can be reconstructed from absent original content. Matched
writers/tools, rollout gating and a pre-feature rollback generation are required.
Full-channel deletion, restore activation, receipt transfer and MQTT JSONL remain
unfinished; see [Will receipts](../../docs/specs/mqtt-will-receipts.md).

Person-directory deletion now advances existing runtime route column 16 together
with directory column 17, rejecting overflow; ordinary monotonic upserts also
advance the route when directory generation changes. No column, key or stored
format is added. Matching writers are required before using this stronger fence:
old binaries do not advance both versions. Optional prepared append requests use
Channel RPC 12 and reject lossy older formats; ordinary requests/replies remain
11. Physical runtime deletion uses the retained floor above; restore activation
still requires separate fencing before MQTT product activation.
See [prepared append authority](../../docs/specs/mqtt-append-route-fence.md).

Subscriber table 5 keeps its primary key and adds optional column 4,
`incarnation`, in a key-bound version-1 column envelope. Empty legacy values
normalize to incarnation 1. System 1 under this table stores a version-1,
checksummed fixed uint64 allocation high water per hash Slot; it survives member
and channel deletion. Native snapshots preserve both. JSONL adds optional
`incarnation` and a nonempty-only `meta.subscriber_sequences` dataset, represented
as decimal strings. Imports require sequence witnesses for nonlegacy members and
never allocate replacement identities. Old writers erase these values, and old
tools reject the new dataset: all writers/tools must match before deployment;
rollback requires a pre-feature backup. See [subscriber incarnations](../../docs/specs/mqtt-member-incarnation.md).

MQTT publication groundwork adds optional message column 21 (`publication_metadata`),
compatibility record codec 2 and exact proposal format 3. Absent metadata keeps
native record bytes and format-1/2 hashes unchanged. Binary backups preserve the
column and exact proposal identities; product send and owner-push DTO/RPC carry
the content. JSONL preserves message identities and publication metadata.
JSONL omits `publication_metadata_b64` on native rows; older strict readers reject
populated records. Preflight validates bounded metadata and a positive source
timestamp, import byte budgets include metadata, and summary/full verification
bind its SHA-256 without changing native digests. MQTT state transfer, restore
owner fencing and capability gating remain incomplete, so access stays disabled.
New data requires matched runtimes and tools and a pre-feature backup for rollback.
See [the publication format](../../docs/specs/mqtt-publication-metadata.md).

Message System ID 12 stores version-1 key-bound source protection and shared-copy
receipt references. Physical retention respects it; logical history stays
independent. Binary backups validate/preserve it against their selected HW. Old
writers ignore this safety state, so replicated activation requires matched
runtimes and restored-owner fencing; local storage apply is not that activation.
JSONL transfer and shared-replay integration remain pending. See
[the source contract](../../docs/specs/mqtt-source-protection.md).

Exact proposal format 4 introduces one explicitly tagged MQTT source activation
record with its own hash domain; business format selection remains 1–3. Message
System ID 13 stores the first activation manifest in a key-bound version-1 fixed
envelope. Pending activation clamps physical trim; the HW commit atomically
materializes System 12, whose `mqtt-log-v1:` generation is reserved for that
projection. Local CAS cannot create or replace it. Uncommitted suffix replacement
can replace the pending marker; committed activation cannot reset. Portable
backups omit pending controls and preflight the matching committed manifest,
source state and exact identities. Existing backup framing and manifest widths
are unchanged, but old validators reject format 4. Matching writers/tools are
required; JSONL transfer and product restore activation remain incomplete. See
[log activation](../../docs/specs/mqtt-source-log-activation.md).

Exact proposal format 5 stores one explicitly tagged MQTT replay anchor with a
separate hash domain and fixed version-1 source/prefix/digest payload. Message
System ID 14 retains a key-bound version-1 journal entry per control position,
atomically with the exact append. Committed reads verify source activation,
checkpoint and complete proposal/entry proofs; prefix cleanup retains journals,
while uncommitted suffix replacement removes them. Backups omit pending entries
and require a matching journal for every committed anchor, with identical
proposal/entry format versions. This changes neither System 12 release nor local
copy coverage. Business version selection remains 1–3. Old validators reject
format 5; matching writers and tools and pre-feature rollback backups are required.
Runtime copy-receipt admission and routed anchored repair preserve these proofs. See
[replay anchors](../../docs/specs/mqtt-replay-anchor.md).

Exact proposal format 6 records one explicitly selected replay-retirement
decision under a new hash domain. Its closed payload binds a complete accepted
anchor, its original position and proposal digest. Message System ID 15 journals
the canonical control envelope in a key-bound version-1 checksum value. Append
and recovery validate source activation, the covered anchor and monotonic prefix;
committed reads independently verify the full proposal/entry/reference chain.
Backup keeps only HW-covered decisions and validates their journals and anchors;
suffix replacement removes only uncommitted journals. No replay row, meter or
source-release encoding changes, and no physical reclamation is enabled here.
Business format selection remains 1–3. Old validators reject format 6, so all
writers/tools must match and rollback requires a pre-feature backup. Product
consumer admission remains required; explicit local materialization is described below. See
[replay retirement](../../docs/specs/mqtt-replay-retirement.md).

Explicit source release can now derive System 12 progress from a locally
committed format-5 anchor and independently verified local replay coverage.
It stores the anchor manifest digest in the existing receipt field and advances
the local materialization revision, with no encoding or ID changes. Background
target recovery requests this through RPC 99 v2 with explicit intent and reply
acknowledgement; v1 remains ordinary recovery and old servers reject v2. See
[anchor-derived release](../../docs/specs/mqtt-source-anchor-release.md).

MQTT plan RPC 97 keeps request v1 and uses reply v2 only when carrying an
explicit bounded maintenance-tail assertion; ordinary/error replies remain v1.
Older readers reject v2, and matched runtime deployment is required. This adds
no stored metadata or native log format.

RPC 99 version 3 explicitly applies the latest locally committed retirement
before repair planning; a separate flag reports bounded cleanup still pending.
Versions 1/2 preserve their bytes and behavior; old peers reject version 3, and
callers must not downgrade the requested effect. No new storage encoding is added.

MQTT metadata RPC 106 read kind 17 discovers replay sources through existing
primary binding rows, including Removed tombstones. Kind 16 retains active-source
semantics. This adds no table/index/row layout or backfill; matched runtimes are
required because older peers reject the new read kind. Workers cannot downgrade
to kind 16 and lose cleanup after the last consumer leaves. Retention decisions
still use the strict consumer index, not these discovery hints.

Message table 2 System 2 materializes a verified format-6 retirement. Its fixed
version-1, checksummed envelope stores two uint64 values: the retirement control
position and the engine-deleted-through cursor. Its counters/digest are resolved
from the independently verified committed journal. Baseline/frontier and bounded
primary/meter range deletion commit atomically; the original System 1 frontier
encoding stays unchanged and may now include retired responsibility. Old writers
cannot interpret this state and must not operate on a pruned database.
Pruned backups use version 3: each channel's replay section begins with an
optional baseline marker, followed by the existing frontier and only its retained
suffix. The archive normalizes cleanup progress to complete, and zero suffix rows
are valid. Version-1/2 export bytes remain unchanged. Import verifies all journal
references and suffix hashes, rejects retirement regression, and publishes the
frontier/marker only after content is installed. Redundant legacy version-2 header
frontiers are validated but no longer installed before their replay section.
Restoring a fully pruned archive may finish equivalent partial cleanup with range
tombstones; physical disk reclamation remains engine compaction's responsibility.
Matching tools and pre-feature rollback backups are required. See
[retired replay storage](../../docs/specs/mqtt-retired-replay-storage.md).

Message-domain table 2 stores immutable MQTT shared replay by source incarnation,
position and content version. Index 2 provides bounded cumulative counters;
System 1 publishes cumulative copied/retired coverage. Neither copying nor a local digest grants
source-release authority. Canonical content normalizes replica-local size hints.
Unpruned replay-bearing binary backups use version 2, validate complete digest chains and
existing target coverage before writes, then rebuild the counting index without
ordinary global-ID entries. Native-only backups retain version 1. Older binaries
and tools cannot restore versions 2/3. Product retirement admission/scheduling,
MQTT-state JSONL and restored-owner fencing remain required before activation.
See [the replay contract](../../docs/specs/mqtt-shared-replay.md).

MQTT groundwork adds metadata tables 22 (`mqtt_session`), 23
(`mqtt_subscription`), 24 (`mqtt_delivery_cursor`), 25 (`mqtt_inflight`), 26
(`mqtt_source_binding`) and 27 (`mqtt_will`), with Slot commands 70–74 and 80–82.
Table 27 optional columns 35/36 preserve dispatch phase and frozen hook payload.
Phase 4 (`Sealed`) records only Rejected/PermissionRevoked after a trusted exact
durable non-dispatch seal. It retains the original Started executor/body and
has no receipt/lease; legacy/preparation/executable rows cannot adopt it.
Row/command bounds, indexes and envelopes stay unchanged. Older binaries reject
this value: matched runtimes/tools and pre-feature rollback data are required;
no mixed-version rollout or backfill is supported. See
[sealed rejection](../../docs/specs/mqtt-will-sealed-rejection.md).
Unmarked rows retain their exact previous encoding; marked rows separate safe
Preparing/Prepared continuation from Started outcomes requiring independent proof.
Both original and transformed payloads remain bounded at 65,535 bytes; row decoding
is capped at 192 KiB and command 72 at 320 KiB including escaped identities.
Snapshots and typed reads retain both bodies; inspection reports lengths only.
Old strict peers reject new JSON and old writers may drop optional columns, so
matched writers/tools and a pre-feature rollback generation are required.
No backfill can infer the dispatch phase of old Executing rows. See
[frozen Will preparation](../../docs/specs/mqtt-will-preparation.md).
Command 74 stores person-inbox admission progress under table 26 System 1,
keyed by the canonical person Channel ID. Its version-1 key-bound fixed envelope
stores directory generation, monotonic revision, timestamp, participant and a
bounded qualification cursor. Runtime deletion invalidates the record atomically
without resetting its revision; ordinary Channel deletion advances the runtime
incarnation. RPC 106 kind 21 pins both records. Native Hash-Slot snapshots preserve
the existing System span without a framing change. Older writers cannot retain
these fences, so matching writers/tools and a pre-feature rollback backup are
required. MQTT JSONL transfer and full product activation remain pending.
See [admission checkpoints](../../docs/specs/mqtt-inbox-admission-checkpoint.md).
Command 82 operation 3 explicitly initializes empty cancelled preparation after
closed/replaced subscription intent. It preserves existing row/envelope formats
and ordinary Init/Account semantics; older nodes reject it, requiring matched
participants. No index or data backfill is introduced.
Command 82 operation 4 persists qualified backlog receipts under table 24 System 1,
with key-bound fixed envelope version 1. Optional cursor columns 25–27 are an
all-or-none version/head/tail tuple; old rows retain legacy version 0. Upgrade
requires no unadmitted legacy backlog. RPC 106 read kind 18 pins the head alongside
Session/cursor; old peers reject the operation/read. All writers and tools must
match before use; old writers cannot preserve this System state, so rollback
requires a pre-feature backup. Hash-Slot snapshots preserve row/index/System
spans together; MQTT JSONL transfer remains outstanding. See
[qualified accounting](../../docs/specs/mqtt-qualified-accounting.md).
Command 73 atomically resolves Session/Will transitions and records optional
Session column 29 for exact retry; older rows default to an empty receipt.
Generic CAS cannot bypass referenced Will lifecycle. Message index 8 selects the
separate server Will identity derived from publication metadata v2; ordinary
index 4 stays unchanged and nonunique client-number index 3 also covers Wills.
Only new keyed records use index 8, so no legacy backfill is needed. All writers,
deletions and portable imports maintain it; older readers reject v2 metadata.
UID binding table 26 adds optional all-or-none columns 29–32 for drain version 1,
SourceID/SourceGeneration continuation and completion. Absent markers retain
legacy bytes/JSON; marked rows keep the existing envelope/key/index formats.
Command 71 preserves nonzero progress as optional JSON. New normal UID removal
requires initialized/completed drain evidence; exact retries and reading legacy
tombstones remain supported. Explicit Session ending has independent proof.
Older writers may erase these columns, so deployment requires matched
readers/writers/tools and a pre-feature rollback backup. Snapshots preserve the
whole tuple; full MQTT JSONL transfer remains pending. See
[inbox removal](../../docs/specs/mqtt-inbox-removal.md).

Product execution/authority wiring remains required. Source bindings
have separate Channel/UID ownership and retain removal tombstones; UID discovery
checkpoints accept the native directory limit of 4096 ID bytes. This expands
validation only, preserving column/envelope/index encodings. Older binaries
reject checkpoints above 1024 bytes, so matched readers/writers/tools and a
pre-feature rollback backup are required. Their proof revisions do
not establish remote authority by themselves. Optional window columns retain
legacy zero defaults; lifecycle CAS preserves delivery-owned counters and
allocators within a generation. Rows use key-bound checksum column envelopes;
commands have bounded, explicitly versioned bodies. Snapshots and inspection
preserve this state. Product MQTT access remains disabled: routing/activation, distributed shared replay, offline
transfer, restored-owner fencing and capability gates are still required before
this feature can be enabled. Details and frozen IDs are in
[the MQTT storage contract](../../docs/specs/mqtt-storage-contract.md).

Message editing adds metadata tables 18–21 (latest content, channel heads,
idempotency results, pending notification checkpoints) and Slot command 66.
Existing message log encodings remain unchanged. These are new-code-only
projections: before activation, current Slot peers must support the edit RPC
format, and operators must keep matching binaries on rejoining nodes. The stored
replica-ID proof does not authorize rolling downgrade or attest the peer build.
Snapshots and offline inspect/export/import/compare include all four tables;
nonempty `meta.message_updates` transfer datasets require a matching CLI.
Rollback after activation requires a compatible pre-feature backup. See
[the rollout and SDK contract](../../docs/specs/message-update-api.md).

The following IDs are part of the stored format and must be treated as permanent:

- table IDs, such as `meta.TableID*` and `message.TableIDMessage`
- row family IDs
- primary and secondary index IDs
- column IDs
- primary-key and index key layouts
- system key IDs
- value codec versions and fixed binary payload layouts

Do not renumber, reuse, reorder with a different meaning, or delete these IDs.
When adding a field, allocate a new column ID and keep all old IDs unchanged.
Prefer assigning the next highest column ID so `rowcodec.Writer` calls can stay
in ascending order.

## Prefer Column Values For New Fields

`pkg/db/internal/rowcodec` is the safest format for compatible field additions:

- values are stored by stable column ID
- unknown columns are ignored by older decoders
- missing columns naturally decode to Go zero values
- values are wrapped with a checksum-bound envelope

For tables already encoded with `rowcodec.CodecColumns`, add fields this way:

1. Add a new column ID constant.
2. Add a `schema.Column` with `Required: false`.
3. Add the column to the correct `schema.Family`.
4. Add the field to the typed row struct.
5. Encode the column in ascending column-ID order.
6. Decode the column in the `switch`; keep the `default` case ignoring unknown
   columns.
7. Normalize missing old-row values after decode when zero is not the desired
   in-memory behavior.
8. Add tests that decode a pre-change payload without the new column.
9. Add tests that append an unknown future column and confirm current decoders
   ignore it when the format is expected to be rolling-upgrade safe.

Use an existing `rowcodec.Type` for rolling-upgrade-safe field additions.
Adding a new encoded value type is a codec change; old scanners may not be able
to skip it.

Do not bump the value envelope version just because an optional column was
added. Keep the same version so old and new code can share the row format.

Only bump a value version for an incompatible encoding change, and then the
decoder must support every older version that can still exist on disk before
the writer starts emitting the new version.

## Required Columns

Never mark a newly added column on an existing table as `Required: true`.
Old rows do not contain that column.

Use `Required: true` only for:

- columns that were already effectively required in all existing rows
- primary key columns already encoded in the durable key
- new tables that have no old rows

If the new behavior needs a non-zero value, compute it in decode/normalize logic
from existing fields or use an explicit backfill before relying on it.

## Fixed Or Raw Binary Values

Some metadata tables still use custom fixed or raw binary payloads, for example
`appendValue*` / `readValue*` helpers in `pkg/db/meta`, catalog values in
`pkg/db/message`, and several system records.

These formats are not automatically forward-compatible. A decoder that requires
`len(rest) == 0` will reject new tail bytes written by a newer binary.

For these tables, choose one of these patterns:

- Best: move only the new field into a separate optional rowcodec/system record,
  leaving the old value bytes untouched.
- Good: convert the value to an envelope/column codec only when old binaries
  cannot read or write the row during the rollout, and keep a dual decoder for
  the old value bytes.
- Acceptable for new-code-only compatibility: append the field at the tail and
  update the new decoder to accept both the old shorter length and the new
  longer length.

Appending to fixed/raw values is not enough for rolling-upgrade compatibility
unless the previous released decoder already ignores unknown tail bytes.

When a custom binary decoder is changed, write tests for all supported lengths
or versions. Keep corruption checks strict for malformed payloads that do not
match any supported version.

## Primary Keys And Existing Indexes

Do not change an existing primary key or index layout in place:

- do not insert a field into an existing key
- do not reorder key parts
- do not change sort direction or uniqueness
- do not change what a key part means

Such changes move rows to different keyspaces and require a new table or a new
index ID plus a migration/backfill plan.

## Adding A Secondary Index

Adding an index is more than adding a schema descriptor. Existing rows will not
have index entries until they are backfilled or rewritten.

Safe index additions need a plan for:

- writing the new index entry on all creates, updates, batch writes, deletes,
  truncates, retention deletes, and snapshot installs that touch the table
- backfilling or lazily repairing index entries for existing rows
- validating uniqueness before a unique index becomes authoritative
- keeping reads correct while the index is incomplete
- deleting old index entries whenever indexed columns change
- including the index keyspace in snapshots or import/export behavior

Do not make a new index the only read path until old rows have been covered.
During rollout, prefer a fallback scan or a verified repair path.

## Message Table Fields

For `pkg/db/message` message rows:

- update `messageRow`, `MessageTable`, `encodeMessageHeader` or
  `encodeMessagePayload`, `decodeMessageHeaderColumn`, and materialization logic
  such as `messageFromRow`
- keep `messageValueVersion` unchanged for optional rowcodec columns
- keep header and payload families separate unless the new field really belongs
  with payload bytes
- update append/apply-fetch/compat paths that construct `messageRow`
- update every index maintenance path if the field participates in an index
- update inspect output only if the field should be visible to diagnostics

The message reader combines header and payload families by sequence. A new field
must not make old messages fail `validateMaterializedMessageRow`.

## Metadata Table Fields

For `pkg/db/meta` table-runtime tables:

- update the table's `TableSpec` columns and families
- update the typed struct and English field comments for exported fields
- update `EncodeValue` / `EncodeValueWithKey`
- update `DecodeValue` / `DecodeValueWithKey`
- update `Validate` only for invariants that old rows can satisfy
- update typed methods, batch overlays, cache invalidation, and compatibility
  wrappers when they read or write the field
- update inspect row mapping if diagnostics should expose the field

For rowcodec-backed metadata values, normalize missing columns after decode.
For custom binary metadata values, follow the fixed/raw rules above.

## Snapshots And Import

The metadata global system key `System(0, 3) + physical Slot ID` is the
startup-install pending marker; its value is the eight-byte big-endian snapshot
index. It is excluded from hash-slot snapshots and business backups. It is
committed with range deletion and a zero Slot applied watermark, then removed
atomically with the completed snapshot watermark. A pending marker rejects
watermark reads; startup must reinstall a verified snapshot, never skip replay.
Normal completed databases retain no new marker. The portable snapshot and
Raft envelope formats are unchanged.

Optional certified recovery reserves global `System(0, 4)` for a physical
sequence seal (`WKSEAL01` followed by an eight-byte next-visible sequence),
`System(0, 5) + physical Slot ID` for atomic FSM certificates, and
`System(0, 6)` for a 16-byte random database incarnation. A certificate contains
version byte 1, that incarnation, an eight-byte applied index, at most 64 KiB
of opaque Raft proof and a four-byte IEEE CRC32 trailer. These global keys are
excluded from portable hash-slot snapshots and business backups. Unsupported
or inconsistent evidence selects full recovery. An unaware older/offline
writer advances the physical sequence without refreshing the seal and thereby
invalidates reuse; it need not understand these keys. An invalid startup seal
causes all old certificates to be durably deleted before any new scoped write
can refresh the seal, including certificates for currently unopened Slots. Ordinary unclassified
metadata batches invalidate certificates, including mixed group commits.
Known disjoint Slot writes instead validate each certificate epoch under the
commit lock: stale or absent proofs delete only the affected Slot certificate.
Fenced startup installation removes its own proof atomically with its pending
marker and preserves disjoint proofs. Legacy migration maintenance, overlapping
ownership and mismatched ownership proofs retain global invalidation. No on-disk
format changes are needed for this scoped invalidation.

Metadata hash-slot snapshots export raw row, index, and system keyspaces. Field
additions inside an existing row value usually do not need snapshot version
changes, but the imported value must be decodable by the receiving binary.

Check these cases:

- a snapshot produced before the field existed imports into new code
- a snapshot produced by new code imports into any old binary that may still be
  supported during rollback
- preserving imports still preserve or replace the intended table spans
- new indexes or system records are included in the appropriate keyspace

Do not bump `slotSnapshotVersion` for an ordinary optional field. Bump it only
when the snapshot payload format itself changes.

## Tests To Add

At minimum, add focused tests near the changed package:

- schema validation still passes
- old encoded row/value without the new field decodes successfully
- new encoded row/value round-trips with the field
- unknown future rowcodec columns are ignored when expected
- default/normalize behavior for missing fields is explicit
- any changed index is written, read, deleted, and repaired/backfilled as planned
- snapshot/export/import behavior covers the new field when relevant
- legacy compatibility wrappers still preserve the field or intentionally ignore
  it with documented behavior

Keep these as unit tests unless the change requires real multi-node rollout
behavior. Longer rollout or backfill tests should use the integration tag.

## Review Checklist

Before merging an existing-table field add, verify:

- no durable ID was reused or renumbered
- the field is optional for old rows
- old rows decode with a well-defined default
- new rows do not become corrupt for supported rollback or mixed-version readers
- primary/index key layouts were not changed in place
- all write paths populate or intentionally omit the field
- all read paths handle both missing and present values
- inspect, snapshots, caches, and compatibility adapters are updated when needed
- related tests were run, at least `go test ./pkg/db/...`
