# WuKongIM Public Benchmark Suite

This directory holds the host inventory template, documentation templates, and contracts for WuKongIM's reproducible public benchmark reports.

## Profiles

- `local-smoke`: Fast local single-node-cluster end-to-end verification (`~45s`, zero cloud spend). Verifies `high_entropy` durable writes, `no_persist=1` transient writes, `/message/event` AI streaming, `ChannelType = 12` AgentGroup selective wakeup, `audit-bundle.py`, and `render-public-report.py`. Not formal cloud capacity evidence.
- `quick-30m`: 4-host same-AZ Linux verification suite (`~25–30 min`). Runs `fio`/RTT hardware baseline, 3-step durable throughput curve, large-group isolation probe, AI/AgentGroup, and non-graceful single-node failover RTO with three-way OS kernel cross-accounting.
- `full-qualification`: 4-host same-AZ full certification suite (`~3.5 hours`) used for official release reports (pre-aged multi-tens-of-GiB dataset, 5-step overload curve, isolated single-replica & `no_persist=1` baselines, dual-port 300k connection ladder, reconnect sync storm, failover RTO, and online backup/webhook overhead).

## Evidence Bundle Contract

Every run writes a self-contained directory verified by `scripts/public-bench/audit-bundle.py`:

- `env-fingerprint.json` (`wukongim/public-benchmark-env/v1`)
- `hardware-baseline.json` (`wukongim/public-benchmark-hardware/v1`)
- `bench-results/*/summary.json`
- `os-telemetry/*.json`
- `audit-check.json` (`wukongim/public-benchmark-audit/v1`)
- `bundle-values.json` & `SUMMARY.md`
