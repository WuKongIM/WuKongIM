# dev_sandbox AGENTS

This scenario proves `wukongim dev` boots a real 256-hash-slot single-node
cluster on loopback while ignoring stray working-directory `wukongim.toml`
files, emits a machine-readable JSON readiness record, returns actionable
self-healing HTTP `400` diagnostics (`X-WK-Error-Hint` and field-specific messages)
before completing an end-to-end durable AI stream (`setting=2` +
`POST /message/event` + `POST /channel/messagesync` `event_summary_mode: "full"`),
and removes its ephemeral `data_dir` on graceful `SIGTERM` shutdown.

## Run

```bash
WK_E2E_DEV_SANDBOX_REPORT=/tmp/wukongim-dev-sandbox-report.json GOWORK=off go test -tags=e2e ./test/e2e/message/dev_sandbox -count=1 -timeout=2m -p=1 -v
```

## Rules

- Keep all assertions black-box against the spawned `wukongim dev` process and
  public HTTP / WKProto entrypoints.
- Emit bounded JSON verification evidence after process exit and ephemeral
  directory cleanup verification.
