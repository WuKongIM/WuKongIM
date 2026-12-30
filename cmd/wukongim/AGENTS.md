# cmd/wukongim AGENTS

This file documents entrypoint-specific rules for `cmd/wukongim` that supplement
the root `AGENTS.md`.

## `wukongim dev` Sandbox Configuration Boundary

- Production invocations (`wukongim`, `wukongim -config <path>`, and
  `wukongim config validate`) MUST continue to obey root `AGENTS.md`: `WK_*`
  environment variables override file values and unknown `WK_*` variables fail
  closed.
- `wukongim dev` is an intentional, self-contained **single-node cluster**
  development sandbox (256 hash slots, `node.id = 1`) configured solely through
  its CLI flags (`--host`, `--api-port`, `--tcp-port`, `--ws-port`,
  `--cluster-port`, `--data-dir`, `--output`). `loadDevConfig` intentionally
  passes an empty environment slice (`Environ: []string{}`) to
  `internal/config.Load` so ambient application `.env` variables (such as
  `WK_API_URL` or `WK_AGENT_TOKEN`) and stray host cluster variables (such as
  `WK_CLUSTER_SEEDS` or `WK_EXTERNAL_WSADDR`) never crash startup or hijack
  sandbox `/route` discovery.
