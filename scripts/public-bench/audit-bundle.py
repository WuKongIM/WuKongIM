#!/usr/bin/env python3
"""Fail-closed three-way Evidence Bundle auditor for WuKongIM public benchmarks.

Exit codes:
  0: audit passed
  3: audit failed (anti-cheat or correctness invariant violated)
  8: harness_invalid (load host saturated >= 70% CPU)
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from pathlib import Path
from typing import Any

AUDIT_SCHEMA = "wukongim/public-benchmark-audit/v1"
HEX64_RE = re.compile(r"^[0-9a-f]{64}$")
FORBIDDEN_FSTYPES = {"tmpfs", "ramfs", "devtmpfs"}
LOAD_HOST_CPU_LIMIT_PCT = 70.0
MIN_DURABLE_3R_WRITE_AMP = 3.0


def load_json(path: Path) -> dict[str, Any]:
    return json.loads(path.read_text(encoding="utf-8"))


def write_json_atomic(path: Path, doc: dict[str, Any]) -> None:
    tmp = path.with_suffix(path.suffix + ".tmp")
    tmp.write_text(json.dumps(doc, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    tmp.replace(path)


def audit_bundle(
    bundle_dir: Path,
    expected_release_tag: str = "",
    expected_binary_sha256: str = "",
    expected_profile: str = "",
) -> tuple[dict[str, Any], int]:
    failures: list[str] = []
    warnings: list[str] = []
    step_audits: dict[str, Any] = {}
    identity_checks: dict[str, str] = {}
    harness_invalid = False

    exp_tag = expected_release_tag.strip()
    exp_bin = expected_binary_sha256.strip().lower()
    exp_profile = expected_profile.strip()
    if exp_tag:
        identity_checks["expected_release_tag"] = exp_tag
    if exp_profile:
        identity_checks["expected_profile"] = exp_profile
    if exp_bin:
        identity_checks["expected_binary_sha256"] = exp_bin
        if not HEX64_RE.match(exp_bin):
            failures.append(f"invalid_expected_binary_sha256:{exp_bin}")

    env_path = bundle_dir / "env-fingerprint.json"
    hw_path = bundle_dir / "hardware-baseline.json"
    if not env_path.is_file():
        failures.append("missing_env_fingerprint")
        return build_audit_doc(False, "audit_failed", failures, warnings, step_audits, identity_checks), 3

    env = load_json(env_path)
    profile = str(env.get("profile", "")).strip()
    is_local_smoke = profile == "local-smoke"

    if exp_profile and profile != exp_profile:
        failures.append(f"unexpected_profile:{profile or 'empty'}!={exp_profile}")

    actual_tag = str(env.get("measured_release_tag", "")).strip()
    if exp_tag and actual_tag != exp_tag:
        failures.append(f"unexpected_release_tag:{actual_tag or 'empty'}!={exp_tag}")

    if not is_local_smoke and not hw_path.is_file():
        failures.append("missing_hardware_baseline")

    service_nodes = env.get("service_nodes") or []
    load_node = env.get("load_node") or {}
    if not service_nodes:
        failures.append("missing_service_nodes")

    # 1. Binary SHA-256 verification and uniformity across all service nodes.
    binary_digests: set[str] = set()
    host_ids: list[str] = []
    for idx, node in enumerate(service_nodes):
        digest = str(node.get("binary_sha256", "")).strip().lower()
        if not HEX64_RE.match(digest):
            failures.append(f"invalid_binary_sha256_node_{idx + 1}")
        else:
            binary_digests.add(digest)

        fstype = str(node.get("mount_fstype", "")).strip().lower()
        if not is_local_smoke:
            if not fstype or fstype in FORBIDDEN_FSTYPES:
                failures.append(f"forbidden_mount_fstype_node_{idx + 1}:{fstype or 'empty'}")

        hid = str(node.get("host_id", "")).strip()
        if not hid:
            failures.append(f"missing_host_id_node_{idx + 1}")
        else:
            host_ids.append(hid)

    if len(binary_digests) > 1:
        failures.append("mismatched_service_binary_sha256")
    if exp_bin and HEX64_RE.match(exp_bin) and binary_digests != {exp_bin}:
        got_bins = ",".join(sorted(binary_digests)) or "empty"
        failures.append(f"unexpected_binary_sha256:{got_bins}!={exp_bin}")

    load_hid = str(load_node.get("host_id", "")).strip()
    if not load_hid:
        failures.append("missing_load_host_id")
    else:
        host_ids.append(load_hid)

    for idx, lw in enumerate(env.get("load_workers") or []):
        lw_hid = str((lw or {}).get("host_id", "")).strip()
        if not lw_hid:
            failures.append(f"missing_load_worker_host_id_{idx + 1}")
        else:
            host_ids.append(lw_hid)

    if not is_local_smoke:
        if len(set(host_ids)) != len(host_ids):
            failures.append("colocated_host_ids_detected")
        if int(env.get("slot_replica_n", 0)) != 3 or int(env.get("channel_replica_n", 0)) != 3:
            failures.append("replica_count_not_3")
        if int(env.get("hash_slot_count", 0)) != 256:
            failures.append("hash_slot_count_not_256")
        if env.get("token_auth_on") is not True:
            failures.append("token_auth_disabled")
        if str(env.get("payload_entropy_mode", "")).strip() != "high_entropy":
            failures.append("payload_not_high_entropy")

    # 2. Per-step cross-verification against OS telemetry.
    results_dir = bundle_dir / "bench-results"
    telemetry_dir = bundle_dir / "os-telemetry"
    step_files = sorted(results_dir.glob("*/summary.json")) if results_dir.is_dir() else []
    if not step_files:
        failures.append("missing_bench_step_summaries")

    for step_file in step_files:
        step = load_json(step_file)
        step_name = str(step.get("step_name") or step_file.parent.name)
        mode = str(step.get("mode", "")).strip()
        clean_step = bool(step.get("clean_step", False))
        tel_path = telemetry_dir / f"{step_name}.json"

        step_info: dict[str, Any] = {"mode": mode, "clean_step": clean_step}

        if clean_step:
            if float(step.get("sendack_error_rate", 0.0)) > 0.0:
                failures.append(f"{step_name}:nonzero_sendack_error_rate")
            if float(step.get("recv_verify_error_rate", 0.0)) > 0.0:
                failures.append(f"{step_name}:nonzero_recv_verify_error_rate")
            if int(step.get("unresolved_deadlines", 0)) > 0:
                failures.append(f"{step_name}:unresolved_first_attempt_deadlines")

        if tel_path.is_file():
            tel = load_json(tel_path)
            load_cpu = float((tel.get("load_host") or {}).get("cpu_busy_pct", 0.0))
            step_info["load_host_cpu_pct"] = load_cpu
            if load_cpu >= LOAD_HOST_CPU_LIMIT_PCT:
                harness_invalid = True
                failures.append(f"{step_name}:load_host_cpu_saturated:{load_cpu:.1f}pct")

            if mode == "durable_3r" and not is_local_smoke:
                acked = int(step.get("acked_sends", 0))
                payload_bytes = int(step.get("payload_bytes", 0))
                logical_bytes = acked * payload_bytes
                tel_nodes = tel.get("service_nodes") or []
                total_disk_bytes = sum(int(n.get("disk_written_bytes", 0)) for n in tel_nodes)
                if logical_bytes <= 0:
                    failures.append(f"{step_name}:zero_logical_payload_bytes")
                else:
                    write_amp = round(total_disk_bytes / float(logical_bytes), 3)
                    step_info["physical_write_amp"] = write_amp
                    if write_amp < MIN_DURABLE_3R_WRITE_AMP:
                        failures.append(f"{step_name}:write_amp_below_3x:{write_amp:.3f}")
        elif not is_local_smoke:
            failures.append(f"{step_name}:missing_os_telemetry")
        else:
            warnings.append(f"{step_name}:os_telemetry_skipped_local_smoke")

        step_audits[step_name] = step_info

    if harness_invalid:
        return build_audit_doc(False, "harness_invalid", failures, warnings, step_audits, identity_checks), 8
    if failures:
        return build_audit_doc(False, "audit_failed", failures, warnings, step_audits, identity_checks), 3
    return build_audit_doc(True, "passed", failures, warnings, step_audits, identity_checks), 0


def build_audit_doc(
    passed: bool,
    verdict: str,
    failures: list[str],
    warnings: list[str],
    step_audits: dict[str, Any],
    identity_checks: dict[str, str] | None = None,
) -> dict[str, Any]:
    doc: dict[str, Any] = {
        "schema": AUDIT_SCHEMA,
        "passed": passed,
        "verdict": verdict,
        "failures": failures,
        "warnings": warnings,
        "steps": step_audits,
    }
    if identity_checks:
        doc["identity_checks"] = identity_checks
    return doc


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Audit a WuKongIM public benchmark Evidence Bundle.")
    parser.add_argument("--bundle-dir", required=True, help="Path to the benchmark output directory.")
    parser.add_argument("--expected-release-tag", default="", help="Fail closed unless env-fingerprint measured_release_tag matches.")
    parser.add_argument("--expected-binary-sha256", default="", help="Fail closed unless every service node binary_sha256 matches this 64-hex digest.")
    parser.add_argument("--expected-profile", default="", help="Fail closed unless env-fingerprint profile matches (e.g. quick-30m or full-qualification).")
    args = parser.parse_args(argv)

    bundle_dir = Path(args.bundle_dir)
    doc, code = audit_bundle(
        bundle_dir,
        expected_release_tag=args.expected_release_tag,
        expected_binary_sha256=args.expected_binary_sha256,
        expected_profile=args.expected_profile,
    )
    write_json_atomic(bundle_dir / "audit-check.json", doc)
    if code != 0:
        sys.stderr.write(json.dumps(doc, indent=2) + "\n")
    return code


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
