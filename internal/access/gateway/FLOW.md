---
scope: package
summary: Maps gateway sessions and frames to message and presence usecases and Online Delivery feedback without owning authority or durable-send policy.
---

# Gateway Access Flow

## Responsibility

`internal/access/gateway` adapts `pkg/gateway` authentication/session events and
WKProto frames to entry-independent presence, message, and benchmark
terminal-fence commands and the Online Delivery runtime FeedbackHandler,
then maps results back to protocol frames and stable reason codes.
It does not own reusable message, presence, delivery, or storage policy.

## Boundaries

- Presence authority/conflict policy, durable SEND rules, recipient fanout, ACK
  tracking, and push behavior remain in usecases and runtimes.
- This package may import gateway/frame contracts but not concrete cluster or
  Channel runtimes.
- Gateway core already owns asynchronous bounded SEND admission; this adapter
  creates no second queue. With a composed deferred port it prepares inline and
  transfers result closures to core for ordered publication.

## Main Flows

1. Activation maps authenticated Session values to presence, classifies known
   failures, and rolls back accepted activation if successful CONNACK cannot be
   published; close deactivates and independently reports delivery closure.
2. Single or batched SEND maps immutable packet/session fields, calls one
   aligned message batch, records optional trace stages, and writes one SENDACK
   for every input item. Deferred batches use the same mapping and prechecks,
   and core runs ACK closures for admitted sends in order within each key.
   On WKProto, the adapter derives that key without allocation from the authenticated
   sender, target and existing person/CMD rules. The key grants no permission.
   Other protocols and unkeyed handlers use session order.
3. Control frames map PING and RECVACK to best-effort presence/delivery work.
   The reserved terminal EVENT is strictly parsed into redacting proof values,
   validated, and sealed with its ACK under the exact session write lock;
   every later inbound frame is rejected before reaching a usecase.

## Invariants and Failure Semantics

- Missing activation UID is an authentication error; the adapter never writes
  CONNACK directly.
- Activation errors may project the cause's immutable physical-round provider
  evidence and anonymous original-route hash through an optional gateway log-field
  capability. The shared presence formatter excludes raw identities; direct local
  authority calls retain available stages, while plain remote status keeps provider
  evidence unknown. Error classification,
  unwrapping, rollback and protocol reasons remain unchanged.
- Route movement and send-deadline failures map to retryable node-not-match
  SENDACK while observations keep timeout distinct.
- Unauthenticated SEND becomes a SENDACK result rather than a raw protocol
  error. Malformed/stale RECVACK is ignored without protocol noise.
- Gateway maps ACK and close events directly to runtime feedback DTOs. The
  composition root supplies the optional port; disabled delivery is a no-op.
- Batched result cardinality and indices must match inputs. Deferred emissions
  are serialized by the message port; missing/duplicate/invalid indices fail
  completion. Immediate admission failure transfers no completion callback.
- The deferred wrapper embeds the original handler, preserving its presence,
  terminal-fence binding and planned-shutdown state.
- Business rejection codes 128–255 pass through SENDACK unchanged; system reasons
  retain explicit mapping. Backpressure (`ErrBackpressured`, including
  permission-read admission busy) maps to `ReasonSystemBusy` before route
  classification.
- Send hooks run after permission inside the message usecase, uniformly across
  all entries. Payload ownership remains immutable until lower durable/async
  boundaries copy it.
- Terminal capability, nonce, digest, request, and ACK payloads are never
  exposed or logged. The usecase session identity must equal the authenticated
  gateway session before sealing.
- Deadline failures may add bounded permission, pre-append, submitter, and
  pre-submit budget timings to the existing warning. Owned submissions also
  include a presence flag and per-job dependency/ready queue, sender and
  pre-callback durations. Available single-item routing snapshots have a separate
  presence flag, attempt counts and resolution/admission/local/remote/retry phases;
  missing observations are omitted rather than reported as zero. Planned shutdown fences
  suppress only identity-bearing cancellation warnings, not observations.
  Measured permission ingress rejections add a presence flag, reason bitmask,
  active cohorts, owned calls/bytes and rejected request bytes to that existing
  warning. Missing snapshots omit all six fields; SENDACK reasons stay unchanged.

- Authenticated connections opt into body-free edit hints with `message_updates.enable` EVENT and receive `message_updates.ready`. Capability is connection-scoped; CONNECT and CMD meanings remain unchanged.
- Message threads (`ChannelTypeThread = 13`) normalize Person parents on ingress and map domain rejections cleanly via mapper/error helpers.
- `gatewayPresenceSession.KickSession` records `kicked` close metadata (code and reason) before sealing outbound writes with a protocol `DISCONNECT` frame (`ReasonConnectKick` when `reasonCode` is zero) and closing the session, preventing trailing frames, surviving client-FIN races, and still closing if outbound admission fails; `CloseSession` records `replaced` on `presence_conflict` and closes silently for same-device replacement.


- Optional attempt diagnostics carry the original core invocation token separately from usecase commands. Each batch item binds its own upper TraceID and records messages/result and normal WriteFrame callback intervals using existing clocks. Callback completion is not socket flush or client receipt. Derived same-process stage positions are not independent wall observations or cross-endpoint network latency.

## Read First

- [Gateway handler](handler.go)
- [Presence mapping](presence.go)
- [SEND batching](batch.go)
- [DTO mapper](mapper.go)

## Update Triggers

Update this file when session mapping, activation rollback, frame support,
SENDACK error mapping, batching/alignment, trace stages, or import boundaries
change.
