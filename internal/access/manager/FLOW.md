---
scope: package
summary: Adapts authenticated Manager HTTP and UI operations to bounded management use cases.
---

# internal/access/manager Flow

## Responsibility

This package owns the dedicated Manager HTTP listener, embedded SPA, login and
JWT handling, permission middleware, request validation, cursor and response
mapping, and Manager-specific error envelopes. It presents cluster operations
but does not own cluster state, safety policy, durable tasks, storage, or
node-local runtime behavior.

## Boundaries

Handlers call `internal/usecase/management` and narrow backup, channel,
conversation, message, user, diagnostics, plugin, log, DB-inspect, runtime, and
Operations MCP ports supplied by `internal/app`. Local-versus-remote selection
and node RPC live below this package. The web UI consumes the same bounded HTTP
contracts; it does not grant additional authority.

## Main Flows

```text
Manager request
  -> authentication and resource permission
  -> bounded path/query/body validation and opaque cursor decoding
  -> entry-independent use case or read-model port
  -> stable status, pagination metadata, and redacted response

irreversible operator request
  -> exact permission plus operation-specific confirmation/fences
  -> use-case safety plan and fresh state checks
  -> Controller-backed intent or explicit conflict/unavailable result

remote node read or action
  -> management orchestration selects target
  -> infra/cluster node RPC adapter
  -> partial/unknown evidence remains explicit
```

## Invariants and Failure Semantics

- The browser checks the public, uncached `GET /manager/auth-status` before
  entering the Manager UI. Disabled authentication serves setup instructions
  and registers only the status endpoint. Other management and MCP requests return 403.
- With authentication enabled, `GET /manager/login` publicly returns only the
  configured `guest` credentials with `Cache-Control: no-store`; POST performs
  login using constant-time password verification, and server initialization
  emits a redacted warning (`internal.access.manager.insecure_jwt_secret`) if
  `manager.jwt_secret` matches a published example or legacy default. Protected Manager routes use their declared resource permission.
  Backup writes, restore, and MCP administration fail closed when
  authentication is disabled.
- Restore requires exact `cluster.restore:w`; wildcard permission is
  insufficient. It also requires reauthentication and exact archive
  confirmation, and a successful restore invalidates prior Manager sessions.
- HTTP handlers never create Raft tasks, decide lifecycle safety, infer actual
  leaders from desired placement, or mutate node runtimes directly.
- Planning endpoints are read-only. Fenced writes return `202` only for newly
  accepted work and preserve idempotent/no-op results as `200`.
- Missing, stale, partial, or unavailable distributed evidence remains unknown
  or unsafe; it is never projected as zero, healthy, or safe to remove.
- Channel metadata responses expose lifecycle `status` separately from Leader
  `runtime_status` and `runtime_node_id`; unknown residency is never inactive.
- Latest-message scan saturation returns the stable
  `latest_messages_backpressured` error with retry guidance; general
  unavailability remains `service_unavailable`.
- Backup, config, diagnostics, log, plugin, and DB-inspect responses remain
  bounded and redacted. Credentials, filesystem paths, raw provider errors,
  complete UID sets, and secret material are never returned.
- Unsigned 64-bit message IDs cross JSON as decimal strings.
- `/mcp` uses its opaque MCP bearer token rather than a Manager JWT, rejects
  browser origins, and forwards only to the Controller-selected execution
  owner. `/manager/mcp*` remains the separately authenticated admin surface.

- Business-channel patches preserve an omitted send_ban; an explicit false is
  carried as policy intent to the atomic Channel-info command. Policy creation
  and patch audit attribution uses the authenticated Manager principal; disabled
  authentication leaves that identity explicitly unknown.
- `POST /manager/users/:uid/kick` accepts optional `device_id` (bounded to 128
  bytes), `session_id` (uint64/decimal string, mutually exclusive with
  `device_id`), `reason` (bounded to 512 bytes), and `reason_code` (`0..255`,
  defaulting to `ReasonConnectKick`), rejecting invalid values with `400`.
- AgentGroup routes under `/manager/channels/:channel_type/:channel_id/agent-group*`
  require `channel_type == 12`, inherit restore-maintenance gating and
  `cluster.channel:r|w` RBAC, validate policy bounds (`1..64`), and expose
  decoded `agent_routing` (with decimal-string `causation_msg_id`) on
  `/manager/messages`.

## Read First

- [server.go](server.go)
- [auth.go](auth.go)
- [backups.go](backups.go)
- [scale_in.go](scale_in.go)
- [opsmcp.go](opsmcp.go)

## Update Triggers

- Authentication, permissions, redaction, or stable error mapping changes.
- A handler begins planning, fencing, or executing distributed mutations.
- Restore, node lifecycle, scale-in, migration, or MCP authority changes.
- Remote-node failure, unknown-state, pagination, or response bounds change.
