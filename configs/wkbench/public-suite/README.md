# WuKongIM Public Benchmark Suite

This directory holds the host inventory template, documentation templates, and contracts for WuKongIM's reproducible public benchmark reports.

## Profiles

- `local-smoke`: Fast local single-node-cluster end-to-end verification (`~45s`, zero cloud spend). Verifies `high_entropy` durable writes, `no_persist=1` transient writes, `/message/event` AI streaming, `ChannelType = 12` AgentGroup selective wakeup, `wkcli bench capacity login-storm` zero-coverage `/conversation/list` sync, `audit-bundle.py`, and `render-public-report.py`. Not formal cloud capacity evidence.
- `quick-30m`: 4-host same-AZ Linux verification suite (`~25–30 min`). Runs `fio`/RTT hardware baseline, 3-step durable throughput curve, large-group isolation probe, AI/AgentGroup, and non-graceful single-node failover RTO with three-way OS kernel cross-accounting.
- `full-qualification`: 4-host same-AZ full certification suite (`~3.5 hours`) used for official release reports (pre-aged multi-tens-of-GiB dataset, 5-step overload curve, isolated single-replica & `no_persist=1` baselines, dual-port 300k connection ladder, `wkcli bench capacity login-storm` reconnect sync storm, failover RTO, and online backup / HMAC-verified `msg.before_send` 5 ms webhook / compaction overhead).

## Optional Environment Variables (`full-qualification`)

- `WK_BENCH_API_TOKEN` / `WK_BENCH_WORKER_TOKEN`: Shared tokens for bench API and worker control plane (ephemeral random tokens are generated automatically when omitted).
- `WK_BENCH_MANAGER_ADDR` / `WK_BENCH_MANAGER_USER` / `WK_BENCH_MANAGER_PASSWORD`: Manager API credentials used during the `interference` online-backup sub-step (`PUT /manager/backups/plan` at `50 MiB/s`, `1` worker + `POST /manager/backups/jobs`).
- `WK_BENCH_BACKUP_STORE_KIND` (`file`, `s3`, `oss`, `cos`) and matching `WK_BENCH_BACKUP_*` repository parameters when testing object-storage backup targets.
- `WK_PREFLIGHT_IPERF_PORT`: Dedicated `iperf3` TCP port used by `preflight.sh` to measure inter-node bandwidth (defaults to `5299` to avoid colliding with WuKongIM's dual-port WebSocket listener on `:5201`).

## Production Host Prerequisites (`full-qualification`)

- **Kernel & FD limits (service + load hosts)**: Set `LimitNOFILE=1048576` and `net.ipv4.tcp_max_orphans=524288` so `300,000` TCP + `150,000` WebSocket connection ladders (`wkcli bench capacity conn-ladder` with `--close-rate 10000`) never hit kernel orphan-socket limits during teardown.
- **Multi-node `file` backup interference**: `StoreKindFile` repository probing (`POST /manager/backups/repository/test`) requires all 3 active data nodes to see the same shared filesystem at `<data_dir>/backup-repository` (for example, an NFSv4 export on the load host mounted on `node-1..3` with `all_squash` mapped to the `wukongim` UID/GID), or configure an S3/OSS/COS target via `WK_BENCH_BACKUP_STORE_KIND`.

## Evidence Bundle Contract

Every run writes a self-contained directory verified by `scripts/public-bench/audit-bundle.py`:

- `env-fingerprint.json` (`wukongim/public-benchmark-env/v1`)
- `hardware-baseline.json` (`wukongim/public-benchmark-hardware/v1`)
- `bench-results/*/summary.json`
- `os-telemetry/*.json`
- `audit-check.json` (`wukongim/public-benchmark-audit/v1`)
- `bundle-values.json` & `SUMMARY.md`

## Release Workflow & Baseline Comparison

For the standardized pre-release `quick-30m` regression workflow, anti-cheating
checklist, paid-procurement boundary, and append-only `docs-site` report
upgrade procedure, follow
[`docs/development/PUBLIC_BENCHMARK_RELEASE.md`](../../../docs/development/PUBLIC_BENCHMARK_RELEASE.md).

### Release-Identity Audit & Baseline Comparison

```bash
# Enforce exact release tag, profile, and binary SHA-256 on an audited bundle:
python3 scripts/public-bench/audit-bundle.py \
  --bundle-dir ./tmp/public-bench-run \
  --expected-profile quick-30m \
  --expected-release-tag v3.4.3-rc.1 \
  --expected-binary-sha256 <64-hex-sha256>

# Compare a candidate run against an archived official release baseline:
python3 scripts/public-bench/compare-bundles.py \
  --baseline docs-site/public/benchmarks/public-bench-v3.4.2.tar.zst \
  --candidate ./tmp/public-bench-run \
  --output-json ./tmp/public-bench-run/comparison.json \
  --output-md ./tmp/public-bench-run/comparison.md \
  --fail-on-regression
```

## Bilingual `docs-site` Publication (Stage C)

`templates/` maintains 8 Fumadocs-MDX-compliant templates with 1:1 placeholder parity (`{index,methodology,results,reproduce}.{mdx,en.mdx}.tmpl`). Once a real `full-qualification` run passes `audit-bundle.py` against a published strict SemVer release tag and its redacted archive is staged under `docs-site/public/benchmarks/public-bench-<tag>.tar.zst` (+ `.sha256`), publish atomically to `docs-site` while preserving prior release archive rows:

```bash
scripts/public-bench/publish-to-docs-site.py \
  --bundle-dir ./tmp/public-bench-run \
  --expected-release-tag v3.4.3 \
  --expected-binary-sha256 <official-64-hex-sha256> \
  --verify-archive \
  --preserve-archive-history \
  --release-notes-zh "<中文核心变更摘要>" \
  --release-notes-en "<English key benchmark changes>" \
  --write-navigation
cd docs-site && bun run navigation:write && bun run verify
```
