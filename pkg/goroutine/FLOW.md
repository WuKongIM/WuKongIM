---
scope: package
summary: Tracks first-party goroutine ownership, fixed task labels, pool pressure, panics, health, metrics, and bounded shutdown evidence.
---

# Goroutine Ownership Flow

## Responsibility

This package is the process-wide ownership registry for first-party goroutines
reachable from `cmd/wukongim`. Business modules still own cancellation, queue
closure, dependency order, and restart policy.

## Boundaries

- Standalone tools, `pkg/client`, tests, generated code, and third-party
  goroutines are unmanaged; snapshots report process, managed, and non-negative
  unmanaged totals.
- Task IDs come from a fixed low-cardinality catalog. Node, Slot, Channel, UID,
  connection, request, error, and function values never become labels.
- `Default()` is the shared always-on registry used before and during app composition.

## Main Flows

1. `SafeGo` validates the task, increments lifecycle state, applies pprof
   labels, executes, records bounded panic evidence, applies recover/repanic
   policy, and decrements active state.
2. Audited pool adapters register scrape-time worker, busy, capacity, queue,
   rejection, and ownership snapshots; health is derived per pool before totals.
3. Group waits and baseline fences provide bounded live-task evidence during
   shutdown without canceling work.

## Invariants and Failure Semantics

- Burst tasks recover according to catalog policy; critical permanent loops
  repanic. Critical panics and over-declared fixed counts are unhealthy.
- Pool rejection or full bounded queues are critical. At least 80% worker use
  with queueing becomes warning only after ten seconds; relief or a monitoring
  gap resets continuity.
- Retired-pool rejection totals remain monotonic. Inflight, capacity, queue,
  and rejected work are distinct from worker goroutine counts.
- Required tasks are unhealthy below expected count after readiness. Optional
  tasks become required only after first start.
- Only compile-time expected cohorts use `fixed`; configuration-sized or
  per-runtime cohorts use `dynamic`.
- Terminal prepare, Gateway SEND drain, UID membership fanout, and Channel
  quorum pools use fixed task identities; run, user, Channel, Slot, peer,
  authority, and capability values remain ordinary data.
- Permission and runtime-metadata batch fanout use distinct fixed Slot task
  identities and bounded worker cohorts.
- Transport shutdown has one dynamic owner per client/server; caller deadline expiry retains request, late dial, connection, executor and observer responsibility until a later join succeeds.
- Presence recovery uses one dynamic re-panic identity for bounded on-demand workers; the usecase closes admission and joins owners before cluster shutdown.
- Presence async unregister uses one dynamic recover identity (`presence/unregister`) for bounded on-demand workers that self-expire when idle and cancel/join on client Close.
- Cold conversation reads activate runtime metadata through one bounded Cluster
  burst identity instead of untracked request-scoped workers. Multi-leader
  Channel head/message read fanout uses `cluster/channel_read_fanout` with at
  most eight joined burst workers per batch.
- MQTT shared-copy confirmation uses a Cluster burst identity, at most four joined
  workers per admitted coordinator, and separate no-queue receiver admission.
- MQTT replay coverage confirmation uses a separate MQTT burst identity, with
  at most four joined calls per request and no persistent worker or queue.
- Plugin owner initialization uses one fixed Plugin burst identity with at most
  16 initializers per batch; the caller owns cancellation and joins all work.
- Manager Prometheus queries use one fixed burst identity for the bounded
  per-request fanout cohort.
- Cloud Lease quote discovery uses one burst identity for batches of at most
  two offer reads. The quote caller joins each batch before selecting an offer.
- MQTT owner sweeping, deadline, replay, Will, consumer, connection and delivery scheduling each use an optional singleton per
  node, with separate bounded Will/consumer/connection/delivery worker pools. Owners join work before stopping
  dependencies; ClientID/hash Slot never label tasks.
- Message-update reads have a fixed Slot burst identity with at most four workers per request; durable notification/retention repair has one supervised Message singleton. Ready
  and repair dispatch share a separate Message burst identity for at most four
  joined lanes per worker, preserving singleton health accounting.

- Person-directory scanning and completion scheduling use distinct singleton
  identities; eight execution workers retain their existing fixed cohort.
  A mixed cohort joins at most two Ready workers under the existing directory
  batch identity, sharing the membership writer's original Slot credits.

## Read First

- [Registry](registry.go)
- [Task catalog](catalog.go)

## Update Triggers

Update this file when task catalog, panic policy, ownership, pool accounting,
health thresholds, metrics, fences, or shutdown evidence changes.
