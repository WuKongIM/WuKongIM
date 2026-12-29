#!/usr/bin/env bash
set -euo pipefail

# Packages a verified public benchmark Evidence Bundle for community submission,
# stripping private host IPs, credentials, and raw logs while preserving full
# audit proofs, hardware baselines, and redacted configs.

if [[ $# -lt 1 ]]; then
  echo "Usage: scripts/public-bench/package-community-submission.sh <bundle-dir> [output-archive]" >&2
  exit 2
fi

BUNDLE_DIR="$1"
AUDIT_FILE="$BUNDLE_DIR/audit-check.json"

[[ -f "$AUDIT_FILE" ]] || { echo "missing $AUDIT_FILE; run audit-bundle.py first" >&2; exit 3; }

python3 - "$AUDIT_FILE" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
if not doc.get("passed", False):
    raise SystemExit(f"cannot package unverified bundle: verdict={doc.get('verdict')} failures={doc.get('failures')}")
PY

STAGE_DIR="$(mktemp -d)"
trap 'rm -rf "$STAGE_DIR"' EXIT
PKG_ROOT="$STAGE_DIR/wukongim-community-bench"
mkdir -p "$PKG_ROOT/configs" "$PKG_ROOT/bench-results" "$PKG_ROOT/os-telemetry"

for f in env-fingerprint.json hardware-baseline.json audit-check.json bundle-values.json SUMMARY.md; do
  [[ -f "$BUNDLE_DIR/$f" ]] && cp "$BUNDLE_DIR/$f" "$PKG_ROOT/$f"
done

if [[ -d "$BUNDLE_DIR/configs" ]]; then
  find "$BUNDLE_DIR/configs" -maxdepth 1 -name '*.redacted.toml' -exec cp {} "$PKG_ROOT/configs/" \;
fi

if [[ -d "$BUNDLE_DIR/bench-results" ]]; then
  for sub in "$BUNDLE_DIR"/bench-results/*; do
    [[ -d "$sub" ]] || continue
    name="$(basename "$sub")"
    mkdir -p "$PKG_ROOT/bench-results/$name"
    for f in summary.json report.json message_event_report.json agent_group_report.json login_storm_report.json conn_ladder_report.json; do
      [[ -f "$sub/$f" ]] && cp "$sub/$f" "$PKG_ROOT/bench-results/$name/$f"
    done
    for child in conv50 conv200 medium pressure baseline g50 g500 g100k backup webhook compaction tcp-30000 tcp-100000 tcp-150000 tcp-300000 tcp-500000 tcp-1000000 ws-150000 ws-300000; do
      if [[ -d "$sub/$child" ]]; then
        mkdir -p "$PKG_ROOT/bench-results/$name/$child"
        for f in summary.json report.json message_event_report.json login_storm_report.json responder-stats.json conn_ladder_report.json; do
          [[ -f "$sub/$child/$f" ]] && cp "$sub/$child/$f" "$PKG_ROOT/bench-results/$name/$child/$f"
        done
      fi
    done
  done
fi

if [[ -d "$BUNDLE_DIR/os-telemetry" ]]; then
  find "$BUNDLE_DIR/os-telemetry" -maxdepth 1 -name '*.json' -exec cp {} "$PKG_ROOT/os-telemetry/" \;
fi

OUT_ARCHIVE="${2:-}"
if [[ -z "$OUT_ARCHIVE" ]]; then
  if command -v zstd >/dev/null 2>&1; then
    OUT_ARCHIVE="${BUNDLE_DIR%/}-submission.tar.zst"
  else
    OUT_ARCHIVE="${BUNDLE_DIR%/}-submission.tar.gz"
  fi
fi

if [[ "$OUT_ARCHIVE" == *.tar.zst ]]; then
  tar -C "$STAGE_DIR" -cf - wukongim-community-bench | zstd -q -19 -o "$OUT_ARCHIVE"
else
  tar -C "$STAGE_DIR" -czf "$OUT_ARCHIVE" wukongim-community-bench
fi

if command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$OUT_ARCHIVE" | tee "${OUT_ARCHIVE}.sha256"
else
  shasum -a 256 "$OUT_ARCHIVE" | tee "${OUT_ARCHIVE}.sha256"
fi
