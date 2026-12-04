# kick_disconnect AGENTS

This scenario owns black-box end-to-end verification for issue `#1085` (server-side
`DISCONNECT` delivery before connection closure on kicks, silent close on same-device
replacement, cross-node `POST /user/device_quit` and Master `POST /user/token` kicks,
and optional custom `reason` / `reason_code` fields on kick HTTP endpoints).

## What It Proves

In both single-node and three-node 256-Hash-Slot `cmd/wukongim` clusters (with default
Gateway Token authentication, WebSocket `wsmux`, and authenticated Manager HTTP enabled):

1. **WKProto TCP different-device Master takeover**: old session receives
   `DISCONNECT(ReasonConnectKick, "presence_conflict")` before clean TCP EOF (cross-node
   in the three-node cluster); replacement session remains healthy.
2. **WKProto TCP same-device replacement**: previous session closes cleanly with EOF and
   receives zero `DISCONNECT` packets.
3. **JSON-RPC WebSocket different-device Master takeover**: old session receives a Text
   WebSocket JSON-RPC `disconnect` notification (`reasonCode: 12`,
   `reason: "presence_conflict"`) before WebSocket closure.
4. **Manager `POST /manager/users/:uid/kick` (default & custom)**:
   - Default kick delivers `DISCONNECT(ReasonConnectKick, "manager force offline")` over
     WKProto Binary WebSocket before WebSocket close.
   - Custom `reason` and `reason_code` (`130`) cross-node kick delivers exact
     `DISCONNECT(130, "account suspended")` over WKProto TCP before EOF.
   - Invalid `reason_code` (`-1`, `256`) and oversized `reason` (>512 bytes) return `400`.
5. **Product `POST /user/device_quit` (cross-node, default & custom)**:
   - Custom `reason` and `reason_code` (`131`) cross-node kick delivers exact
     `DISCONNECT(131, "user signed out")` over WKProto TCP before EOF and clears the
     stored token (subsequent reconnect returns `ReasonAuthFail`).
   - Legacy request without `reason`/`reason_code` delivers JSON-RPC WebSocket
     `disconnect` notification (`reasonCode: 12`) before WebSocket close.
   - Invalid `reason_code` (`-1`, `256`) and oversized `reason` (>512 bytes) return `400`.
6. **Master `POST /user/token` cross-node kick** (three-node cluster):
   - Replacing a Master token on a different node kicks the prior session after the
     scheduled grace window with `DISCONNECT(ReasonConnectKick, "账号在其他设备上登录")`
     before EOF.
7. **Per-device independent tokens & targeted `device_id`/`session_id` kicks (`#1087`)**:
   - Registers a legacy shared WEB token plus two independent Slave `device_id` tokens
     under the same `device_flag = WEB`; proves cross-device tokens are rejected while
     all three sessions stay online concurrently across nodes and expose `device_id` /
     `session_id` via `POST /user/onlinestatus`.
   - Proves cross-node `POST /user/device_quit` with `device_id` revokes only that
     device (kicks only its session, keeps siblings responsive, and blocks reconnect
     with both its old token and the legacy shared token).
   - Proves cross-node `POST /user/device_quit` with `session_id` (and omitted
     `device_flag`) kicks only that live session without revoking durable tokens.
   - Proves flag-wide `POST /user/device_quit` clears both legacy and remaining
     per-device credentials.
8. **Verifiable JSON artifact**: writes a post-cleanup JSON report summarizing both
   topologies and every verified wire-level observation.

## Run

```bash
WK_E2E_KICK_DISCONNECT_REPORT=/tmp/wk-kick-disconnect.json \
  GOWORK=off go test -tags=e2e ./test/e2e/message/kick_disconnect -count=1 -timeout=4m -p=1 -v
```
