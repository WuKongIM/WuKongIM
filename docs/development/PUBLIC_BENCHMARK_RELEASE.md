# Public Benchmark Release Standardization

This runbook defines how WuKongIM integrates reproducible public benchmarks into
the release lifecycle without blending unreleased commits into official reports
or triggering unauthorized cloud spending.

## Scope & Paid Procurement Boundary

- **Mandatory automated release gates** remain owned by
  `.github/workflows/binary-release-publish.yml` (`conversation-qps` on tmpfs)
  and `docs/development/RELEASING.md` (Docker images, immutable GitHub Release
  assets, documentation deployment, and signed native APT/RPM publication).
- **Cloud benchmark runs (`quick-30m` and `full-qualification`) are operator-authorized paid runs**:
  provisioning temporary cloud hosts requires **explicit** user authorization
  and a disclosed budget ceiling. Routine release preparation, PR approvals,
  diagnostics, or "proceed with recommendations" messages MUST NEVER purchase
  cloud servers automatically.
- **Zero-inventory cleanup is mandatory**: every paid cloud benchmark lease MUST
  be destroyed immediately after downloading the Evidence Bundle, and the
  operator MUST retain selector-bound zero-inventory proof before reporting the
  run complete.

## Three-Tier Release Verification Cadence

| Tier | Profile / Tool | Typical Duration & Spend | When to Run | Allowed Publication Target |
| :--- | :--- | :--- | :--- | :--- |
| **Tier 0: Local / CI** | `binary-release-publish.yml` (`conversation-qps`), `perf.yml`, and `scripts/public-bench/run-public-suite.sh --profile local-smoke` | `~45s–12m` · zero extra cloud spend | Every release tag (`binary-release-publish.yml`), nightly (`perf.yml`), and whenever changing `scripts/public-bench/` or `wkcli bench` | CI artifacts only (not public cloud capacity claims) |
| **Tier 1: Pre-Release Regression** | `--profile quick-30m` on 4 same-AZ Linux hosts (`3 service + 1 load`) | `~25–30m` · `~¥15–¥25` / `$3–$4` on-demand (explicit authorization required) | Before tagging any minor release (`vX.Y.0`) or hot-path patch release touching `pkg/db`, `pkg/slot`, `pkg/cluster`, `pkg/gateway`, `internal/usecase/message`, or `internal/bench` | Release issue / PR review evidence ONLY — **NEVER publish to `docs-site`** |
| **Tier 2: Post-Release Public Report Upgrade** | `--profile full-qualification` on 4 same-AZ Linux hosts using the **already-published official SemVer release artifact** | `~3.5h` · `~¥40–¥65` on-demand (explicit authorization required) | After publishing a major/minor release or a patch release with material performance improvements whose official `vX.Y.Z` binaries/packages are live | Official `docs-site/content/docs/server/benchmarks/` + append-only `docs-site/public/benchmarks/public-bench-<tag>.tar.zst` |

## Anti-Cheating & Release Integrity Checklist

Every Tier 1 and Tier 2 benchmark MUST enforce all seven invariants (enforced in
code by `audit-bundle.py`, `compare-bundles.py`, `publish-to-docs-site.py`, and
`scripts/public_bench_release_test.go`):

1. **Exact binary identity lock**: all 3 service nodes MUST run the exact same
   `wukongim` binary SHA-256. For Tier 2 public publication, that digest MUST
   match the published official release artifact (`--expected-release-tag` +
   `--expected-binary-sha256`).
2. **Never mix unreleased `main` into an official tag report**: `main`
   pre-release verification stays in Tier 1 (`quick-30m`). `publish-to-docs-site.py`
   hard-blocks non-SemVer tags and `quick-30m` bundles.
3. **Full cluster durability semantics**: 256 hash slots, 3-replica slots and
   channels (`slot_replica_n = 3`, `channel_replica_n = 3`), Pebble WAL `fsync`
   on real non-tmpfs disks, `token_auth_on = true`, and incompressible
   `high_entropy` 1 KiB payloads.
4. **Three-way kernel cross-accounting**: `audit-bundle.py` verifies
   `physical_write_amp >= 3.0x` on every `durable_3r` step and rejects runs
   where the load coordinator saturates (`load_host.cpu_busy_pct >= 70%`).
5. **Hardware comparability transparency**: `compare-bundles.py` always checks
   CPU/SKU/disk/`fio`/`RTT` parity against the baseline and emits explicit
   `hardware_warnings` whenever cloud hardware differs.
6. **Honest `N/A` disclosure**: never interpolate or backfill omitted optional
   sub-steps; keep them explicitly `N/A` (`--allow-missing-optional-na` only
   when reviewed).
7. **Append-only historical archive**: upgrading `docs-site` to a new release
   tag MUST keep every previous `docs-site/public/benchmarks/public-bench-v*.tar.zst`
   and `.sha256` file intact and preserve all previous rows in Section 4 of
   `reproduce.{mdx,en.mdx}` (`--preserve-archive-history`).

## Tier 1 Procedure: Pre-Release `quick-30m` Regression Check

Run this before tagging a release candidate when hot-path storage, Raft,
gateway, delivery, or benchmark code changed (only after explicit paid-run
authorization):

### 1. Preflight & Execute `quick-30m`

```bash
CANDIDATE_TAG="v3.4.3-rc.1"
CANDIDATE_BIN_SHA256="$(sha256sum /usr/local/bin/wukongim | awk '{print $1}')"
OUT_DIR="./tmp/public-bench-${CANDIDATE_TAG}-quick30m"

scripts/public-bench/preflight.sh \
  --hosts ./hosts.yaml \
  --profile quick-30m \
  --output-dir "$OUT_DIR"

scripts/public-bench/run-public-suite.sh \
  --hosts ./hosts.yaml \
  --profile quick-30m \
  --output-dir "$OUT_DIR"
```

### 2. Fail-Closed Identity Audit

```bash
python3 scripts/public-bench/audit-bundle.py \
  --bundle-dir "$OUT_DIR" \
  --expected-profile quick-30m \
  --expected-release-tag "$CANDIDATE_TAG" \
  --expected-binary-sha256 "$CANDIDATE_BIN_SHA256"
```

### 3. Compare Against the Latest Official Archived Baseline

```bash
python3 scripts/public-bench/compare-bundles.py \
  --baseline docs-site/public/benchmarks/public-bench-v3.4.2.tar.zst \
  --candidate "$OUT_DIR" \
  --output-json "$OUT_DIR/comparison.json" \
  --output-md "$OUT_DIR/comparison.md" \
  --fail-on-regression
```

- Exit `0`: no regression gate tripped (`verdict` is `pass` or `warn_hardware_drift`).
- Exit `4`: regression detected on clean-step QPS (`> 5%` drop), `SENDACK P99`
  (`> 25%` and `>= +5 ms`), `physical_write_amp` (`> 15%`), or `failover-rto`
  (`> 25%` and `>= +5 s`). Investigate with `docs/development/PERF_TRIAGE.md`
  before tagging.
- Attach `comparison.md` and `SUMMARY.md` to the release checklist/PR, download
  the bundle locally, destroy all 4 temporary cloud hosts, and retain
  zero-inventory proof.

## Tier 2 Procedure: Post-Release Official Public Report Upgrade

Run this ONLY after the official SemVer release (`vX.Y.Z`) has completed
`docs/development/RELEASING.md` (immutable GitHub Release + signed native
packages live) and after explicit paid-run authorization:

### 1. Install Official Release Binaries & Record Exact SHA-256

Install the exact published `vX.Y.Z` package/archive on all 4 hosts, verify
`wukongim version --output json` and `wkcli version --output json` match the
official tag and commit, and capture:

```bash
RELEASE_TAG="v3.4.3"
OFFICIAL_BIN_SHA256="$(sha256sum /usr/bin/wukongim | awk '{print $1}')"
OUT_DIR="./tmp/public-bench-${RELEASE_TAG}-full"
```

### 2. Execute `full-qualification` & Fail-Closed Identity Audit

```bash
scripts/public-bench/preflight.sh \
  --hosts ./hosts.yaml \
  --profile full-qualification \
  --output-dir "$OUT_DIR"

scripts/public-bench/run-public-suite.sh \
  --hosts ./hosts.yaml \
  --profile full-qualification \
  --output-dir "$OUT_DIR"

python3 scripts/public-bench/audit-bundle.py \
  --bundle-dir "$OUT_DIR" \
  --expected-profile full-qualification \
  --expected-release-tag "$RELEASE_TAG" \
  --expected-binary-sha256 "$OFFICIAL_BIN_SHA256"
```

### 3. Compare Against Previous Official Baseline

```bash
python3 scripts/public-bench/compare-bundles.py \
  --baseline docs-site/public/benchmarks/public-bench-v3.4.2.tar.zst \
  --candidate "$OUT_DIR" \
  --output-json "$OUT_DIR/comparison.json" \
  --output-md "$OUT_DIR/comparison.md" \
  --fail-on-regression
```

### 4. Destroy Cloud Lease & Verify Zero Inventory

Download `$OUT_DIR` to the local workstation, destroy all temporary cloud
resources immediately, and retain the exact selector-bound zero-inventory proof
before opening the documentation PR.

### 5. Package Redacted Archive (Append-Only) & Publish to `docs-site`

Do NOT delete older `docs-site/public/benchmarks/public-bench-v*.tar.zst` files.
Package the new redacted archive alongside them, verify its checksum, and
publish atomically while preserving Section 4 history:

```bash
scripts/public-bench/package-community-submission.sh \
  "$OUT_DIR" \
  "docs-site/public/benchmarks/public-bench-${RELEASE_TAG}.tar.zst"

# Normalize sidecar filename to basename so public verification works cleanly.
(cd docs-site/public/benchmarks && shasum -a 256 "public-bench-${RELEASE_TAG}.tar.zst" > "public-bench-${RELEASE_TAG}.tar.zst.sha256")

python3 scripts/public-bench/publish-to-docs-site.py \
  --bundle-dir "$OUT_DIR" \
  --expected-release-tag "$RELEASE_TAG" \
  --expected-binary-sha256 "$OFFICIAL_BIN_SHA256" \
  --verify-archive \
  --preserve-archive-history \
  --release-notes-zh "<中文核心变更摘要（单行、不含竖线）>" \
  --release-notes-en "<English key benchmark changes (single line, no pipe)>" \
  --write-navigation
```

### 6. Run Mandatory Local Verification Gates Before Opening the PR

```bash
GOWORK=off go test ./scripts -run 'TestPublishedPublicBenchmark|TestPublicBench' -count=1
go run ./cmd/wkcicheck docs
```

`TestPublishedPublicBenchmarkArchiveAndDocsContract` verifies every published
`.tar.zst` + `.sha256` pair in `docs-site/public/benchmarks/`, checks that all
redacted configs strip secrets, confirms `audit-check.json` passed cleanly, and
verifies `index.{mdx,en.mdx}` and `reproduce.{mdx,en.mdx}` match the exact
archived `measured_release_tag`, `binary_sha256`, and `audit-check.json` digest.
