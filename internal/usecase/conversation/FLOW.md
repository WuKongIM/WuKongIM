---
scope: package
summary: Builds transient conversations from UID membership and Channel state, and owns badge, hide, and activation commands.
---

# Conversation Use Case Flow

## Responsibility

This package constructs ordinary conversation responses from UID-owned
membership rows and Channel-owned state. Canonical previews read persisted
state; personal mutations read committed state. It owns explicit unread,
delete, and activation commands but persists no conversation rows.
It does not subscribe users, deliver messages, or implement storage and transport.

## Boundaries

- It does not subscribe users, deliver messages, or depend on access or cluster
  implementations.
- Directory pagination scans membership candidates, not a requested number of
  returned conversations, and hydration is one aligned Channel-Leader batch.
- `read_seq` is a badge floor, not a message read receipt or pull cursor.

## Main Flows

1. `List` scans one bounded UID membership page, emits tombstones as deletes,
   reads persisted previews for live candidates, and returns conversations,
   cursor, coverage, completion, and tombstone retention metadata.
2. List and legacy sync share 16 active requests, no waiting queue, and a
   five-second deadline. Any read failure aborts the request; retry unchanged.
3. `SyncLegacy` retains at most 1,000 candidates: positive activation first,
   then zero-activation persons before other types, with legacy ID/type ties.
   Metadata pages may pass 1,000 rows; retained candidates and hydration stay
   bounded. The five-second deadline fails incomplete walks without partial rows.
   The unchanged length-prefixed directory order differs from legacy ID order.
   It hydrates only the visible prefix through the requested page.
   It replenishes directory-invisible candidates only; unread, excluded-type
   and empty-recents filtering occur after page selection without replenishment.
   Unpaged requests use all retained candidates. It applies the v2.2
   version and per-Channel cursor semantics, then caps each recent-message query
   at `min(msg_count, floor(10000 / selected_channels))` when Channels remain.
   It reads recent persisted messages and their stream-event summaries in aligned
   batches of at most 200 Channels. An old empty-client-number head can be
   reread after an advanced legacy cursor to repair a missing preview; ordinary
   heads retain exclusive-cursor behavior and durable read/delete state is unchanged.
4. Unread commands advance `read_seq` when needed, then refresh `activated_at`
   using existing commands. Retry activation even if the badge already advanced.

## Invariants and Failure Semantics

- `visibility_floor = max(join_seq - 1, deleted_to_seq, retention_through_seq)`;
  unread counts ordinary messages after that floor, badge state, and the current
  user's latest send within the selected persisted or committed read boundary. SyncOnce/recovery positions are excluded by the
  Channel leader's rank query. SetUnread uses a leader-selected ordinary-message
  boundary; legacy pulls retain the actual effective read sequence, never infer
  it by subtracting an unread count from a sparse log sequence.
- Empty results do not imply completion; only `done=true` completes a pass.
- Disbanded channels become deletes. Temporary leader or storage failure fails the entire list page.
- The canonical `List` reads current-Leader disk LEO without runtime activation
  or quorum confirmation. Persisted messages may appear before SEND success.
  `SyncLegacy` uses the same persisted heads and disk-only recent-message scans.
  Off-page heads beyond the required visible prefix are not read.
  Any attempted read failure aborts its whole response immediately; callers retry the original request.
  The full request shares List admission and a five-second deadline. Positive
  `msg_count` values are automatically reduced after pagination and unread/type
  filtering to request at most 10,000 recent records without dropping selected
  Channels. Base/stream payloads exceeding 32 MiB still fail the whole response.
  Nonpositive `msg_count` still returns an empty array. Personal mutations retain
  committed reads.
- A legacy client cursor overrides excluded-type and unread filtering for that
  Channel. Without such a cursor, positive `version` and `only_unread` reads
  start after the effective badge floor. Recent messages are returned newest
  first in the old raw-array envelope.
- Inactive empty membership is omitted; explicit activation returns an empty
  conversation without a last message.
- Unread actions refresh activation even without read advancement. Missing/
  tombstoned memberships and deleted Channels remain no-ops; they never create
  membership. Failed reads remain errors; delete-command absence is unchanged.
- SEND, receive, delivery, and pull never mutate `read_seq` or `activated_at`.
- The opaque cursor contains `(ActivatedAt, ChannelID, ChannelType)` only.
- Hydrated payload bytes are cloned once into usecase-owned immutable data and
  may then be transferred through synchronous response adapters without another
  copy; optional `OwnedHeadHydrator` and `OwnedLegacyMessageReader` ports
  explicitly transfer already-detached head/recent slices in place without a
  second defensive clone, while default ports retain defensive cloning.
- Imported list-only hidden memberships remain accessible to history reads.
  They appear after a newer ordinary message or explicit activation, without
  modifying read/delete floors or native unread calculations.
- Message threads (`ChannelTypeThread = 13`) never write membership rows, never appear in `/conversation/list` or `/conversation/sync`, and are rejected by unread/delete/clear mutations.

- Message edits change only hydrated content and its version. Both list and legacy sync use latest overlays. A caught-up legacy sync explicitly includes an edited tail in recents without changing the original sequence, timestamp, conversation version, ordering or unread state; callers may receive the same edited tail again.

## Read First

- [Conversation application](app.go)
- [Unread calculation](unread.go)
- [Conversation contracts](types.go)
- [Membership pagination tests](membership_list_test.go)
- [Legacy sync compatibility](legacy_sync.go)

## Update Triggers

Update this file when membership ordering, hydration, visibility or unread
math, whole-page failure, personal mutations, activation, or cursor shape changes.
