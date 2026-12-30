# dev_sandbox AGENTS

This scenario proves `wukongim dev` boots a real 256-hash-slot single-node
cluster on loopback while isolating itself from working-directory `wukongim.toml`
files and ambient `WK_*` environment variables, emits a machine-readable JSON
readiness record, returns actionable self-healing HTTP `400` `X-WK-Error-Hint`
headers while keeping frozen legacy JSON error bodies intact, verifies raw
HTTP, live zero-dependency TypeScript/Python `WuKongBackendClient`, and
full-stack `ai-streaming-web-quickstart` BFF durable AI streams (`setting=2` +
`POST /message/event` + `/api/chat/stop` `AbortController` cancel +
`/api/chat/history` `event_summary_mode: "full"` recovery), and removes its
ephemeral `data_dir` on graceful `SIGTERM` shutdown.

## Run

```bash
WK_E2E_DEV_SANDBOX_REPORT=/tmp/wukongim-dev-sandbox-report.json GOWORK=off go test -tags=e2e ./test/e2e/message/dev_sandbox -count=1 -timeout=2m -p=1 -v
```

## Rules

- Keep all assertions black-box against the spawned `wukongim dev` single-node
  cluster process and public HTTP entrypoints.
- Emit bounded JSON verification evidence after process exit and ephemeral
  directory cleanup verification.
