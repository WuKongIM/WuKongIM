---
scope: subtree
summary: Provides reusable client listeners, protocol adapters, sessions, authentication, bounded dispatch, transport writes, and connection lifecycle.
---

# Gateway Flow

## Responsibility

`pkg/gateway` binds TCP/WebSocket listeners, adapts WKProto, JSON-RPC, multiplexed
frames and independent MQTT packets, owns sessions/authentication, dispatches to
injected handlers, serializes writes, and closes idle or overloaded connections.

`core` owns runtime state; `protocol` and `transport` define extension seams;
`session` owns session values/writes; `binding` provides listener presets.
Message, presence, Channel, and Controller business policy stays outside gateway.

## Boundaries

- Message, ACK, ping, presence, Channel, Slot, and Controller business behavior
  stays in `internal/access/gateway` and downstream usecases/runtimes.
- This subtree must not import `internal`. Protocol adapters own wire formats
  and protocol-local state; transports own bytes and connection lifecycle.
- A single-node cluster still follows cluster semantics. Gateway never adds
  a local business-write shortcut.
- Handler contexts and session value keys are narrow public contracts; changes
  require matching access-adapter and lifecycle tests.

## Main Flows

1. Startup validates and builds listeners, protocols, transports, bounded
   auth/SEND runtimes, and idle tracking; connection open applies drain
   admission, creates Session state, and decodes bounded inbound protocol data.
   All listeners detect direct traffic or PROXY v1/v2 by default within a
   five-second deadline and 4096-byte v2/107-byte v1 header caps. Nonempty trusted
   CIDRs restrict header sources; an empty list accepts unverified peer assertions.
   Detection precedes TCP Session creation and WebSocket HTTP Upgrade; accepted
   source addresses are immutable before callbacks; `gateway.peer_addr` retains physical peers.
2. WKProto and JSON-RPC CONNECT authenticate and activate off the transport
   loop, write a protocol-correlated CONNACK, then open the callback gate;
   authenticated SEND uses bounded sharded batching; other frames dispatch
   synchronously. Protocol-aware Session writes serialize output. WSMux delegates
   CONNECT requirements to its selected nested protocol.
   The terminal sealer shares that write lock, closes ordinary outbound admission,
   and enqueues its unique marker ACK before later inbound frames reach the handler.
   Independent packet adapters reuse the auth pool and ordered SEND mailbox,
   including control packets, with a shared queued/executing byte budget. Packet
   callbacks keep their shard FIFO and release their byte credits after return.
   Single-record WK preparation uses independent Channel lanes in the shared worker group.
   An accepted packet activation transfers cleanup to open/close callbacks only after the
   reply is enqueued; earlier failure invokes the returned rollback once.
   Optional CheckReply revalidates accepted activation immediately before enqueue;
   rejection or panic skips the reply and rolls back without opening the session.
   Optional protocol WebSocket policies declare an exact Upgrade subprotocol and
   binary-only data contract. MQTT selects `mqtt`, rejects text, and writes explicit
   binary messages; packet boundaries remain independent of WebSocket messages.
   Existing WSMux selection and control/continuation transport handling stay shared.
3. Close cancels request work, removes indexes, releases protocol and transport
   state, and orders error/close callbacks after open completion; drain rejects
   only new sessions and reports existing session state for safety checks.

## Invariants and Failure Semantics

- During auth pending, any additional frame is a protocol violation. CONNECT
  must be the sole first decoded frame, and successful activation is rolled back
  if CONNACK cannot be written before close.
- Only failed activation may supply optional data-only `AuthFailureLogFields`.
  Core appends at most 32 fields to the original auth-failure log and omits an
  oversized group whole. Authenticator failures do not query this capability;
  business evidence stays in the entry adapter, without an `internal` import.
  Existing failed-auth logs may add a fixed anonymous handshake digest; activation
  evidence may link the owner's route digest without retaining public keys.
- `OnSessionOpen` happens at most once and before `OnFrame` or `OnPacket`; `OnSessionClose`
  and relevant errors happen only after an in-progress open callback returns.
- Inbound bytes, outbound bytes, auth queue, SEND backlog, per-shard mailboxes,
  batch records/bytes/wait, idle work, and shutdown waits are bounded.
  Actor ready lists retain at most one pending entry per connection; their
  initial slice allocation is not a fixed item-admission limit. They publish
  item capacity zero, preserving depth without inventing a utilization bound.
  Each SEND shard admits at least one record batch, unless the global queue is smaller. Increasing workers cannot reduce that burst capacity.
  Saturation closes only the affected session with a typed reason.
- `DrainSends` is a one-shot SEND-admission fence that waits for accepted
  mailbox work without canceling or resetting it when a caller times out.
  It does not prove append, delivery, transport flush, or client receipt.
- Async SEND owns retained payload bytes unless the protocol explicitly proves
  decoded-frame ownership. Deferred handlers can supply a Channel key to order
  preparation and results by Channel within a session. In single-record mode, independent keys on the same admission shard run on a shared fixed worker group. Empty keys and independent protocol packets retain shard FIFO.
- Optional deferred batch handlers join preparation, then core retains the
  original global/shard reservations through handler completion and ordered
  publication across batches. Completion errors join before drain can finish.
  Publication chains keep only admitted records and never hold a shard mutex while
  writing. Existing joined handlers retain their dispatch behavior.
- Only inbound activity refreshes idle deadlines. Drain preserves existing sessions.
  MQTT refreshes only on complete packets, negotiates 1.5 times Keep Alive, and
  disables that deadline when Keep Alive is zero. One shared heap/monitor owns
  these deadlines, including when the default idle timeout is disabled.
- MQTT decoding owns payload bytes, caps coalesced batches at 128 packets and
  grows fragmented input amortized; independent inbound/outbound codec limits preserve the peer packet cap.
  Independent packet callbacks recover panics with fixed, redacted diagnostics.
  One constant-size receipt preserves decoded DISCONNECT reason/expiry/time across
  EOF before dispatch. Entry validates it; no strings or payloads are retained.
- Session writes serialize encode and close interaction; business code must not
  write directly to the transport connection. TCP `RECV` frames optionally use
  `transport.DeferrableOwnedWriter` for bounded EventLoop outbound burst
  coalescing while urgent frames (`SENDACK`, control frames) keep tight bounds.
  Sealed ACK enqueue failure never reopens ordinary writes, and remote proof
  still requires the client's exact decoded ACK.
- Physical isolation uses optional CloseTransportAndWait, fencing new I/O and
  joining gnet CloseWithCallback; OnClose/enqueue are not completion proof.
  Cancellation bounds waiting; one receipt persists independently of cleanup.
- Metrics remain low-cardinality and never add per-connection identities.
  Pressure snapshots carry monotonic revisions so delayed callbacks cannot
  overwrite terminal zero or resurrect a cleared connection source.
  Optional SEND tracing measures a ready result's wait for its session publication
  attempt, including owner scheduling but excluding the write callback. It is not
  socket completion or client receipt; missing or unretained samples stay unknown.


- Independently enabled attempt diagnostics retain one anonymous epoch/ordinal per admitted WK SEND frame. Per-item Context values preserve that invocation through batching and publication; a rejected mailbox reservation is discarded. Actual CONNECT tuple digests are retained only under this opt-in. Existing enqueue/dispatch/result-ready clocks are reused, with no extra queue, worker or I/O. Reused tuples/packets and missing coverage do not prove generic uniqueness.

## Read First

- [Options](types/options.go), [Core](core/server.go), [Async SEND](core/async_send.go)
- [Packet path](core/packet_protocol.go), [Transport](transport/transport.go)

## Update Triggers

Update when ownership, auth/activation, lifecycle, dispatch bounds or transport semantics change.
