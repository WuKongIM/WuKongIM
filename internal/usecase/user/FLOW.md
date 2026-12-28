---
scope: package
summary: Orchestrates legacy-compatible user tokens, device quit, online status, system UIDs, and restore cache reload.
---

# User Use Case Flow

## Responsibility

This package owns entry-independent user token persistence and verification,
device quit, online-status, system UID, and restore-time cache reload policy.
It does not own HTTP, gateway frames, concrete storage, or cluster transport.

## Boundaries

- Durable metadata and authority presence are injected ports supplied by app;
  HTTP, gateway frames, and concrete cluster types remain outside the package.
- A single node is still a single-node cluster and uses the same ports.
- The restore-only system UID read port is used only by full cache reload;
  foreground operations remain behind ordinary store fences.

## Main Flows

1. Token update validates identity and device fields, creates missing UID
   metadata, upserts legacy `(uid, device_flag)` or per-device
   `(uid, device_flag, device_id)` token state, and schedules delayed
   `kick_then_close` route actions across the cluster (with local fallback)
   for master-device replacement (excluding the updated `device_id` when set).
   `UpdateTokensBatch` validates every item upfront before any mutation,
   delegates legacy batches to optional `UserDeviceBatchStore` (falling back to
   bounded concurrent `UpdateToken` calls), schedules master-only kicks after
   persistence, and returns the exact durably persisted count on partial failure.
   CONNECT verification prefers an exact per-device credential (including
   empty-token revocation tombstones without legacy fallback) before falling
   back to the legacy row when absent, compares the opaque token in constant
   time, and returns its durable device level only after a match.
2. Device quit validates optional `reason` (at most 512 bytes), `device_id`
   (at most 128 bytes), and mutually exclusive `device_id`/`session_id`:
   flag-wide quit clears both legacy and per-device tokens for the flag;
   `device_id` quit writes a blank-token revocation tombstone for that device
   and kicks only matching routes; `session_id` quit kicks only the exact live
   session without revoking durable tokens. Online status prefers authority
   routes when configured and includes optional `device_id`/`session_id`.
3. System UID commands persist the reserved set and maintain the process-local
   fast-check cache; restore resume replaces that cache from the restore port
   before foreground admission.

## Invariants and Failure Semantics

- Session kick actions capture matching cluster routes (plus local-only
  sessions) after the durable token mutation and dispatch owner actions with a
  bounded background timeout; lookup failures fall back to local sessions.
- Missing, cleared, or mismatched device tokens fail CONNECT verification
  closed without exposing the stored credential.
- Online results contain one legacy item per active authority route.
- Cache reload replaces the complete set rather than incrementally merging
  restored and pre-restore state.
- The configured primary system UID is always recognized in addition to the
  durable system-UID registry; every cluster node must use the same value.
- Ordinary operations never bypass foreground storage fencing.

- UID-owned send-ban reads and atomic versioned mutations expose policy only,
  without credential data. Restricting sends does not reject login, receiving or
  protocol acknowledgments; credential initialization preserves the restriction.
  Mutation audit observers receive apply-time old/new policies and explicit
  unknown outcomes, without credentials or message data.

## Read First

- [User application](app.go)
- [User contracts](types.go)
- [Behavior tests](user_test.go)

## Update Triggers

Update this file when token or device semantics, close scheduling, online
status, system UID persistence, cache ownership, or restore reload changes.
