---
scope: package
summary: Composes product and tooling runtimes and owns their dependency-safe lifecycle ordering.
---

# internal/app Flow

## Responsibility

This package is the only composition root under `internal`. It converts
validated configuration into product access adapters, use cases, node-local
runtimes, infrastructure adapters, cluster/gateway services, observability,
and lifecycle ownership. Analysis/View roots do not start the product cluster.

## Boundaries

Business policy belongs in `internal/usecase`, entry mapping in
`internal/access`, node-local capabilities in `internal/runtime`, and concrete
adapters in `internal/infra` or `pkg`. This package may adapt sibling DTOs and
wire optional capabilities, but must not become a global service object or a
second implementation of those layers.

## Main Flows

```text
validated Config + build identity + signal Context -> verified/resumable format-1 cold upgrade -> format guard and fresh-directory provenance before logging
  -> construct cluster and shared runtime foundations
  -> construct use cases and infrastructure ports
  -> bind the user use case's durable device-token verifier into Gateway CONNECT authentication
  -> compose PageReader and its committed-record adapter for ordinary sync, exact lookup and plugin reads
  -> adapt the message use case's explicit persisted batch read into the narrow
     conversation legacy-sync message port
  -> when bearer and all real drain ports exist, bind one terminal controller
     to both the already-created gateway handler and API prepare route
  -> wire legacy product plugin HTTP routes into the same plugin usecase
  -> register node RPC and access adapters
  -> expose optional API, Manager, metrics, diagnostics, plugins, and gateway

Start
  -> cluster/control readiness
  -> internal producers and post-commit consumers
  -> bounded initial Full Presence preparation, then API and Manager
  -> Prometheus and Gateway admission

Stop or startup rollback
  -> mark the gateway handler's planned-shutdown warning fence
  -> close entry admission
  -> drain Gateway deferred publications, then close ordered submissions
  -> drain Channel append and accepted post-commit work
  -> stop side-effect, presence, and cluster dependencies in reverse order; incomplete cluster Stop/startup rollback retains audit dependencies and remains reachable for retry
```

## Invariants and Failure Semantics

- Every product deployment, including one node, uses cluster semantics. Wiring
  must not introduce a local business bypass.
  Real single-node SEND/SENDACK smoke coverage lives in the integration tier and
  uses the production-default send deadline; native-package preview runs it explicitly. HTTP/WKProto waits for person-directory Ready before durable append. The app-owned projector serves bounded source-leader preparation (RPC 109) and periodic recovery; preparation owners stop before cluster dependencies. WKProto orders SEND within each canonical Channel on a connection. Channel append assigns the committed sequence across connections and nodes.
- Synchronous before-send Webhook admission is independent of Webhook workers and plugin enablement; configuration errors fail startup.
- Gateway feedback uses Online Delivery FeedbackHandler directly; disabled delivery leaves that optional port absent. Remote online delivery wires `DeliveryPushBatchClient` and registers owned handlers for both `RPCDeliveryPush` (15) and `RPCDeliveryPushBatch` (115), closing the coalescing client after `deliveryWorker.Stop` on shutdown or rollback.
- Optional features require all their ports; unavailable capabilities remain explicit.
- RPC phase samples require diagnostics enabled and nonzero `diagnostics.rpc_sample_every`. Trusted owner header declarations label selected server samples before enqueue, preserving queued cancellation evidence and execution policy; unpaired clients remain unknown and no operation metric label is added.
  Both transport endpoints feed detached samples through the bounded observer drain, independently of metrics.
  Existing queries return `rpc.client`/`rpc.server`; selected bound declarations may add a fixed 16-point dispatch sidecar with explicit unknown stages and a separate planned deadline. Missing samples do not prove absence of waits. Shared first-append children follow exact sampled Future owners through the local adapter/Node path without copying a single caller Trace or its cancellation; the existing 32-span cap and frozen publication remain unchanged.
- Manager Channel inventory and its node RPC share the non-activating Channel
  observer; lifecycle metadata and Leader residency remain separate evidence.
- Opt-in MQTT composition shares the existing Gateway and device-token verifier,
  without WK device-conflict actions. Additional independent WebSocket MQTT
  listeners are selected through existing `gateway.listeners` configuration and
  reuse the same packet handler, device-token verifier and MQTT runtime as TCP.
  They require `mqtt.enable`; IM route discovery does not publish their URL. Exact-owner RPC, connection renewal,
  group/inbox projection, future person-source admission, replay maintenance,
  delivery, ACKs, owner sweeps, offline accounting/closed-source drain/progress, pending-subscription completion and Channel/ended-UID removal are wired before admission. Real process
  Paho/WKProto interop passes in single-node and three-node 256-hash-Slot clusters.
  Stop closes admission, joins MQTT work/Owners while transport callbacks and message/cluster dependencies remain alive,
  then persists proved boot retirement before Gateway shutdown. Incomplete cleanup retains dependencies.
  Exact-owner RPC uses persisted node-local retirement/crashed-boot facts. Restore
  joins CONNECT handoffs, workers and Owners before fresh generation construction;
  atomic publication switches stable Gateway/RPC dispatch only after full startup.
  Restore connection teardown requires exact local isolation without new Session
  mutations against already-fenced replicas; ordinary Stop keeps durable disconnect.
  Connections pin the original handler; shutdown prevents observer admission reopen.
  WillExecutor freezes hook output before first dispatch. A bounded local journal is reserved before Started, admitted before publication and append-issued at the origin router; exact-node RPC 105 seals only proved non-dispatch. The existing generation lock and retired-boot facts fence older journals; Stop joins Will workers and closes the journal before releasing that lock. Unknown AppendIssued/version-1 Admitted work remains positive-receipt-only; exact synchronous non-submission can seal same-boot issued work. Its managed scanner and four-turn cohort publish detached due work and share bounded journal pressure reclamation through foreground Will reads, with no new worker.
  Consumer recovery also completes disconnected Preparing/Removing intent before a first binding. Concrete group/inbox offline preparation ports are composed before that shared cohort; fresh permission denial routes through exact Session ending. That cohort also builds historical reclamation coverage, invokes exact-owner Session-child cleanup and retires qualified source tombstones; fixed metrics expose completion and indexed rows.
  Safe uncertain Will redispatch and the full partition/failure/workload matrix
  remain unqualified; completed process and group-scale scenarios cover only their
  recorded bounds. See
  [product composition](../../docs/specs/mqtt-product-runtime.md) and the linked
  module contracts; successful online interop is not complete MQTT delivery.
- MQTT delivery quiet hints are bounded to ten seconds. Ordinary durable
  post-commit envelopes and timely replay anchors wake only indexed Channel
  interests in the existing scheduler. Remote/lost hints recover through full
  refresh; no cached permission or local cluster bypass is introduced.
- Product MQTT replay confirmation opts the concurrent-safe cluster Node into
  four joined replica calls; all-replica proof and final fresh placement remain
  required before subscription activation.
- Command-channel suffixes are injected across send, delivery, CMD sync, plugin
  projection and Manager filtering without process-global state.
- The normalized message system UID is injected consistently into user
  privilege checks, Product HTTP compatibility, legacy conversation projection,
  and plugin-origin default sends.
- Personal whitelist addition and ordinary SEND share bounded person-directory admission joined by Stop/startup rollback; channel management receives directory/activation ports while business sequencing stays in the channel usecase.
- The legacy conversation-sync adapter only translates sibling DTOs and implements `OwnedLegacyMessageReader`; scanning, filtering, failure policy and ordering stay in the conversation usecase, transferring detached base/stream bytes without extra copies.
- Message threads wire `ThreadSummaryReader` into message usecases and API handlers without altering conversation storage or cluster membership.
- AgentGroup (`12`) wiring binds `AgentGroupStates`, bounded `AgentGroupTail`, `AgentLoopAlerts`, `StreamFinishOffline`, `AgentGroupReader`, and low-cardinality `wukongim_agent_group_*` metrics into `channelappend`, `message`, and `channel` usecases without introducing local cluster bypasses.
- The benchmark terminal controller is advertised only with a non-empty token,
  the real Gateway SEND drainer, Channel append group, and Online Delivery
  runtime. Partial compositions cannot mint a terminal capability.
- Channel append uses Slot-leader subscribers and owns versioned snapshot reuse.
  Producers start after consumers and drain before them; a drain timeout keeps
  dependencies alive so a later `Stop` can continue the same drain.
  Idempotency wiring requires routed original committed reads so later history
  edits cannot change the content used to prove a send retry.
- Startup failure rolls back completed components in reverse order. Constructor
  failure releases constructor-owned pools, sinks, and audit resources.
- Full Presence shares the Node capability boot, monotonic sequence and receipts.
  Bound RPCs precede finite local-authority preparation; partial coverage is not a global readiness gate. Stop/rollback joins caller and slot
  ownership before cluster close; reopening atomically replaces stable forwarding. `presenceTouchWorker` requeues transient routing/transport touch failures, but drops terminal `ErrStaleGeneration`/`ErrSlotIncomplete`/`ErrStaleRoute` batches (preserving `LastActivityUnix` in `online.Registry` for generation rebuilds) so closed or superseded slot generations cannot trap periodic flushes in a requeue storm.
- Gateway admission opens only after cluster write routing and required runtime
  readiness, and `/readyz` reports not ready while a configured gateway is
  starting or shutting down without blocking on `lifecycleMu`. Joining nodes
  remain fenced until observed membership permits it.
- Backup RPC binds one target-local Controller repository resolver to all four
  export, probe and restore handlers before advertising them.
- Restore maintenance keeps Manager reachable while product traffic is fenced;
  restore-sensitive caches and side-effect runtimes are reactivated before
  Controller clears maintenance.
- With Top disabled, metrics-only sampling refreshes resource/storage gauges without retaining Top history, cluster snapshots or alerts. Observability is bounded and low-cardinality; MQTT SUB/UNSUB entry closure observations use 34 fixed operation/reason series and supply no isolation or retry proof. Runtime labels must not contain UIDs, Channel IDs, client message IDs, addresses, or secret material. Transport publishes exact bounded-label counter batches and one-in-32 latency samples, separating handler, service-queue and complete client RPC time. Its retained-memory gauge includes queued and executing request owners. Fixed direction/lane payload-byte counters retain Raft versus non-Raft traffic; they exclude wire headers and network overhead and materialize zero series. Channel-create coalescer gauges and closed delivery/post-commit terminal result partitions must materialize true zero series rather than imply them. - A Slot replica match index may exceed commit while replication is pending; its committed-entry lag is zero, not invalid or an unsigned underflow.
- Message edits wire Slot storage, online hints and one bounded repair worker. Start/stop and restore maintenance join the worker before its dependencies close; resume restarts it with fresh scan cursors. HTTP content epochs and edit cursors reuse the Controller successful-restore generation. A packed atomic maintenance-transition stamp fences response assembly across successful and failed restore cycles without an extra distributed read.
- Successful edit commits enqueue body-free identities through a nonblocking callback into that same worker. Its bounded volatile queue accelerates authoritative dispatch; stop/restore clears it and durable pending scans remain the recovery source.

The app configures aggregate MQTT storage on every product node, including when the MQTT listener is disabled. It composes fixed capacity metrics with any injected observer. Cluster factory reopen rebuilds canonical capacity before restore admission resumes. Will publications promote only the typed whole-invocation non-submission capability to same-boot journal sealing.
- Stream EVENT dispatch is wired only with the complete base reader, event store, authoritative subscribers, presence, owner registry and peer RPC. Fanouts are synchronous request-owned work with bounded admission; entry shutdown joins them without a separate token worker or queue.
- Default product Gateway/message composition owns one bounded ordered Channel submitter, using the existing Router and normalized Gateway record/worker/byte settings. Injected handlers/usecases retain their explicit execution behavior. Constructor rollback, Stop and restore maintenance join accepted callbacks before dependencies close or restart; timed-out drains retain their fence. Same-Channel durable execution cohorts target 32 records (clamped by queue capacity) and the existing session batch bytes; larger original jobs stay intact. Ingress batching, workers, admission capacity and original callback boundaries remain unchanged.
- Composition wires UID/source-Channel policy mutations, unified send facts, and bounded permission-stage/RPC/ban-scope and sealed-batch ownership observers through existing ports. Every topology follows the same cluster-authoritative admission path. Policy mutation observers write credential-free structured audits; proposal errors retain an unknown outcome rather than reporting tentative state as durable. Available native message commit timings add seven fixed stages under the existing atomic scrape cut; they remain separate from coordinator phases and runtime task totals.

Top ACK-binding counts use independent atomic publication while delivery serializes ACK mutations; publication never acquires the shared Top ingestion/control mutex. Sampling and cloning capture the current count, including zero; historical samples remain immutable. Other Top observations keep their existing locks.

- `diagnostics.attempt_link_enable` is separately default-off and requires general diagnostics. It composes the fixed65536 invocation summary rows and two separately bounded indexes only when enabled, retaining two permission RPC references separately from two append references, with separate overflow and unchanged ordinary retention. The sink maps existing original forward events through fixed upper TraceID bindings; the API receives detached summary and local RPC read ports. These observations do not alter admission, durability, deadlines or gates.

## Read First
- [app.go](app.go), [Presence wiring](presence_generation.go)
- [backup.go](backup.go)
## Update Triggers
- Dependency ownership or the sole-composition-root boundary changes.
- Product startup, readiness, rollback, drain, or shutdown ordering changes.
- Restore maintenance, side-effect fencing, or optional wiring changes.
