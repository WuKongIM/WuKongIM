# Sender Echo RedDot E2E

## Scope and Contract

This black-box scenario validates Issue #1307 through real `cmd/wukongim`
processes, production-default Token authentication, public WKProto v6 TCP,
EasySDK JSON-RPC WebSocket, and public HTTP endpoints across 256-Hash-Slot
single-node and three-node clusters:

- Whenever an online `RECV` packet is delivered to a session whose authenticated
  `UID == FromUID` (both backend `POST /message/send` self-echo and client
  multi-device `SEND` echo), the delivered `RECV` frame MUST carry
  `RedDot == false` across person and group channels (durable and `no_persist`
  transient), matching WuKongIM v2 (`setRedDotDisplay`) and aligning with
  server-side conversation unread state (`unread == 0` for the sender).
- Non-sender recipients (`UID != FromUID`) MUST continue receiving
  `RedDot == true` when sent with `red_dot = 1` / `RedDot = true`.
- Durable storage and public history sync (`/channel/messagesync`) MUST continue
  preserving the original stored `header.red_dot = 1` flag.

## Failure Inventory (Recorded Before Implementation)

- HTTP `POST /message/send` with `from_uid = "user_a"` and `header.red_dot = 1`
  delivers `RedDot = true` to `user_a`'s online WKProto TCP or JSON-RPC
  WebSocket sessions in person or group channels (durable or transient).
- Multi-device client `SEND` (`RedDot = true`) from `user_a`'s APP TCP session
  delivers `RedDot = true` to `user_a`'s WEB JSON-RPC session (or vice versa),
  or leaks an echo back to the exact sending session.
- Clearing `RedDot` on the sender's session accidentally clears `RedDot` on
  `user_b`'s session (for example by mutating a shared group packet) or alters
  the persisted `header.red_dot` value in `/channel/messagesync`.
- Person-channel peer projection (`user_b` on `user_a`'s echo vs `user_a` on
  `user_b`'s receive) or server-side `/conversation/list` unread counts
  (`0` for `user_a`, positive for `user_b`) diverge.

## Execution

Run:

```sh
WK_E2E_SENDER_ECHO_RED_DOT_REPORT=/tmp/wukongim-sender-echo-red-dot.json GOWORK=off go test -tags=e2e ./test/e2e/message/sender_echo_red_dot -count=1 -timeout=4m -p=1 -v
```

The test writes a bounded JSON receipt to `WK_E2E_SENDER_ECHO_RED_DOT_REPORT`
(default `/tmp/wukongim-sender-echo-red-dot.json`) containing the binary
SHA-256, cluster topology, acknowledged sends, per-device `RECV` observations,
conversation unread observations, and durable history `header.red_dot` records,
without tokens or credentials.
