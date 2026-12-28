#!/usr/bin/env python3
"""Compare two audited WuKongIM public benchmark Evidence Bundles (baseline vs candidate).

Supports both extracted bundle directories and archived .tar.zst / .tar.gz bundles.

Exit codes:
  0: comparison completed without threshold regressions (pass or warn_hardware_drift)
  3: fail-closed input/audit error (missing or unverified baseline/candidate bundle)
  4: regression_detected (only when --fail-on-regression is set)
"""

from __future__ import annotations

import argparse
import io
import json
import math
import shutil
import subprocess
import sys
import tarfile
import tempfile
from pathlib import Path
from typing import Any

COMPARE_SCHEMA = "wukongim/public-benchmark-compare/v1"
CANONICAL_STEP_ORDER = [
    "step-1000",
    "step-2500",
    "step-5000",
    "step-7500",
    "step-overload",
    "mode-1r",
    "mode-nopersist",
    "connections",
    "login-storm",
    "group-isolation",
    "ai-message-event",
    "agent-group",
    "failover-rto",
]


def load_json(path: Path) -> dict[str, Any]:
    return json.loads(path.read_text(encoding="utf-8"))


def load_json_opt(path: Path) -> dict[str, Any]:
    return load_json(path) if path.is_file() else {}


def parse_number(value: Any) -> float | None:
    if isinstance(value, bool) or value is None:
        return None
    if isinstance(value, (int, float)):
        return None if math.isnan(value) or math.isinf(value) else float(value)
    text = str(value).strip()
    if not text or text.upper() in {"N/A", "NA", "NONE", "NULL", "-"}:
        return None
    cleaned = text.replace(",", "").rstrip("%")
    try:
        num = float(cleaned)
    except ValueError:
        return None
    return None if math.isnan(num) or math.isinf(num) else num


def avg(nums: list[float]) -> float | None:
    return sum(nums) / len(nums) if nums else None


def is_safe_tar_member(name: str) -> bool:
    posix = Path(name).as_posix()
    if posix.startswith("/") or posix.startswith("\\"):
        return False
    parts = Path(posix).parts
    return ".." not in parts


def want_bundle_member(rel_posix: str) -> bool:
    norm = rel_posix.lstrip("./")
    parts = Path(norm).parts
    if not parts:
        return False
    base = parts[-1]
    if base in {"env-fingerprint.json", "hardware-baseline.json", "audit-check.json"}:
        return True
    if base == "summary.json" and "bench-results" in parts:
        return True
    if base.endswith(".json") and "os-telemetry" in parts:
        return True
    return False


def materialize_bundle(src: Path, tmp_root: Path, label: str) -> Path:
    if src.is_dir():
        return src
    if not src.is_file():
        raise RuntimeError(f"{label} bundle path does not exist: {src}")

    dest = tmp_root / label
    dest.mkdir(parents=True, exist_ok=True)
    name_lower = src.name.lower()

    if name_lower.endswith(".tar.zst") or name_lower.endswith(".zst"):
        zstd_bin = shutil.which("zstd")
        if not zstd_bin:
            raise RuntimeError(f"cannot read {src.name}: zstd executable not found in PATH")
        proc = subprocess.run([zstd_bin, "-dc", str(src)], capture_output=True, check=False)
        if proc.returncode != 0:
            raise RuntimeError(f"zstd decompress failed for {src}: {proc.stderr.decode('utf-8', errors='replace').strip()}")
        tar_stream: Any = tarfile.open(fileobj=io.BytesIO(proc.stdout), mode="r:")
    elif name_lower.endswith((".tar.gz", ".tgz", ".tar")):
        tar_stream = tarfile.open(src, mode="r:*")
    else:
        raise RuntimeError(f"unsupported archive format for {label}: {src.name}")

    with tar_stream as tf:
        for member in tf.getmembers():
            if not member.isfile():
                continue
            if not is_safe_tar_member(member.name):
                raise RuntimeError(f"unsafe path in {src.name}: {member.name!r}")
            if not want_bundle_member(member.name):
                continue
            extracted = tf.extractfile(member)
            if extracted is None:
                continue
            target = dest / Path(member.name.lstrip("./"))
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_bytes(extracted.read())

    # Locate the directory containing env-fingerprint.json (handles root or single nested folder).
    if (dest / "env-fingerprint.json").is_file():
        return dest
    candidates = sorted(dest.glob("*/env-fingerprint.json"))
    if candidates:
        return candidates[0].parent
    return dest


def load_verified_bundle(bundle_dir: Path, label: str) -> dict[str, Any]:
    env_path = bundle_dir / "env-fingerprint.json"
    audit_path = bundle_dir / "audit-check.json"
    if not env_path.is_file():
        raise RuntimeError(f"{label} bundle missing env-fingerprint.json")
    if not audit_path.is_file():
        raise RuntimeError(f"{label} bundle missing audit-check.json (run audit-bundle.py first)")

    audit = load_json(audit_path)
    if audit.get("passed") is not True:
        raise RuntimeError(
            f"{label} bundle failed audit-check.json (verdict={audit.get('verdict')}, failures={audit.get('failures')})"
        )
    env = load_json(env_path)
    hw = load_json_opt(bundle_dir / "hardware-baseline.json")

    steps: dict[str, dict[str, Any]] = {}
    results_dir = bundle_dir / "bench-results"
    if results_dir.is_dir():
        for sf in sorted(results_dir.glob("*/summary.json")):
            s = load_json(sf)
            name = str(s.get("step_name") or sf.parent.name)
            steps[name] = s

    telemetry: dict[str, dict[str, Any]] = {}
    tel_dir = bundle_dir / "os-telemetry"
    if tel_dir.is_dir():
        for tf in sorted(tel_dir.glob("*.json")):
            telemetry[tf.stem] = load_json(tf)

    return {"env": env, "hw": hw, "audit": audit, "steps": steps, "telemetry": telemetry}


def summarize_hardware(bundle: dict[str, Any]) -> dict[str, Any]:
    nodes = bundle["env"].get("service_nodes") or []
    first = nodes[0] if nodes else {}
    hw = bundle["hw"]
    hw_nodes = hw.get("service_nodes") or []
    fio_iops = avg([n for n in (parse_number(x.get("fio_4k_fdatasync_iops")) for x in hw_nodes) if n is not None])
    fio_p99 = avg([n for n in (parse_number(x.get("fio_4k_fdatasync_p99_ms")) for x in hw_nodes) if n is not None])
    return {
        "arch": str(first.get("arch", "")),
        "instance_sku": str(first.get("instance_sku", "")),
        "cpu_spec": str(first.get("cpu_spec", "")),
        "disk_spec": str(first.get("disk_spec", "")),
        "fio_4k_fdatasync_iops_avg": round(fio_iops, 1) if fio_iops is not None else None,
        "fio_4k_fdatasync_p99_ms_avg": round(fio_p99, 3) if fio_p99 is not None else None,
        "inter_node_rtt_p99_ms": parse_number(hw.get("inter_node_rtt_p99_ms")),
    }


def compare_hardware(base_hw: dict[str, Any], cand_hw: dict[str, Any], max_hw_drift_pct: float) -> list[str]:
    warnings: list[str] = []
    for field in ("arch", "instance_sku", "cpu_spec", "disk_spec"):
        b_val = str(base_hw.get(field, "")).strip()
        c_val = str(cand_hw.get(field, "")).strip()
        if b_val and c_val and b_val != c_val:
            warnings.append(f"hardware_{field}_changed:{b_val}->{c_val}")

    b_iops = base_hw.get("fio_4k_fdatasync_iops_avg")
    c_iops = cand_hw.get("fio_4k_fdatasync_iops_avg")
    if isinstance(b_iops, (int, float)) and isinstance(c_iops, (int, float)) and b_iops > 0:
        pct = abs(c_iops - b_iops) / b_iops * 100.0
        if pct > max_hw_drift_pct:
            warnings.append(f"hardware_fio_iops_drift:{b_iops:.1f}->{c_iops:.1f} ({pct:.1f}%)")

    b_fp99 = base_hw.get("fio_4k_fdatasync_p99_ms_avg")
    c_fp99 = cand_hw.get("fio_4k_fdatasync_p99_ms_avg")
    if isinstance(b_fp99, (int, float)) and isinstance(c_fp99, (int, float)) and b_fp99 > 0:
        pct = abs(c_fp99 - b_fp99) / b_fp99 * 100.0
        if pct > max_hw_drift_pct and abs(c_fp99 - b_fp99) >= 0.5:
            warnings.append(f"hardware_fio_p99_drift:{b_fp99:.2f}ms->{c_fp99:.2f}ms ({pct:.1f}%)")

    b_rtt = base_hw.get("inter_node_rtt_p99_ms")
    c_rtt = cand_hw.get("inter_node_rtt_p99_ms")
    if isinstance(b_rtt, (int, float)) and isinstance(c_rtt, (int, float)) and b_rtt > 0:
        pct = abs(c_rtt - b_rtt) / b_rtt * 100.0
        if pct > max_hw_drift_pct and abs(c_rtt - b_rtt) >= 0.5:
            warnings.append(f"hardware_rtt_p99_drift:{b_rtt:.2f}ms->{c_rtt:.2f}ms ({pct:.1f}%)")

    return warnings


def extract_step_metrics(bundle: dict[str, Any], step_name: str) -> tuple[str, bool, dict[str, tuple[float | None, str, str]]]:
    """Return (mode, clean_step, {metric_name: (value, unit, direction)})."""
    step = bundle["steps"].get(step_name) or {}
    tel = bundle["telemetry"].get(step_name) or {}
    audit_step = (bundle["audit"].get("steps") or {}).get(step_name) or {}
    mode = str(step.get("mode", "")).strip()
    clean_step = bool(step.get("clean_step", False))

    tel_nodes = tel.get("service_nodes") or []
    avg_cpu = avg([n for n in (parse_number(x.get("cpu_busy_pct")) for x in tel_nodes) if n is not None])
    avg_rss = avg([n for n in (parse_number(x.get("rss_gib")) for x in tel_nodes) if n is not None])

    metrics: dict[str, tuple[float | None, str, str]] = {}

    if mode == "durable_3r" or step_name.startswith("step-"):
        metrics["completed_qps"] = (parse_number(step.get("completed_qps")), "SEND/s", "higher_better")
        metrics["sendack_p99_ms"] = (parse_number(step.get("sendack_p99_ms")), "ms", "lower_better")
        metrics["recv_p99_ms"] = (parse_number(step.get("recv_p99_ms")), "ms", "lower_better")
        metrics["physical_write_amp"] = (parse_number(audit_step.get("physical_write_amp")), "x", "lower_better")
        metrics["avg_cpu_pct"] = (avg_cpu, "%", "lower_better")
        metrics["avg_rss_gib"] = (avg_rss, "GiB", "lower_better")
    elif mode in {"durable_1r_isolated", "no_persist"} or step_name in {"mode-1r", "mode-nopersist"}:
        qps = parse_number(step.get("max_stable_qps"))
        if qps is None:
            qps = parse_number(step.get("completed_qps"))
        metrics["max_stable_qps"] = (qps, "SEND/s", "higher_better")
        metrics["sendack_p99_ms"] = (parse_number(step.get("sendack_p99_ms")), "ms", "lower_better")
    elif mode == "connections" or step_name == "connections":
        metrics["rss_mib_per_10k_conn"] = (parse_number(step.get("rss_mib_per_10k_conn")), "MiB/10k", "lower_better")
        metrics["idle_cpu_pct"] = (parse_number(step.get("idle_cpu_pct")), "%", "lower_better")
    elif mode == "login_storm" or step_name == "login-storm":
        c50 = step.get("conv50") or {}
        c200 = step.get("conv200") or {}
        metrics["conv50_rate"] = (parse_number(c50.get("rate")), "logins/s", "higher_better")
        metrics["conv50_p99_ms"] = (parse_number(c50.get("p99_ms")), "ms", "lower_better")
        metrics["conv200_rate"] = (parse_number(c200.get("rate")), "logins/s", "higher_better")
        metrics["conv200_p99_ms"] = (parse_number(c200.get("p99_ms")), "ms", "lower_better")
    elif mode == "group_isolation" or step_name == "group-isolation":
        metrics["peak_recv_qps"] = (parse_number(step.get("peak_recv_qps")), "RECV/s", "higher_better")
        metrics["isolation_p99_delta_ms"] = (parse_number(step.get("isolation_p99_delta_ms")), "ms", "lower_better")
    elif mode == "ai_stream" or step_name == "ai-message-event":
        metrics["events_per_sec"] = (parse_number(step.get("events_per_sec")), "events/s", "higher_better")
    elif mode == "agent_group" or step_name == "agent-group":
        metrics["alloc_saving_pct"] = (parse_number(step.get("alloc_saving_pct")), "%", "higher_better")
    elif mode == "failover_rto" or step_name == "failover-rto":
        metrics["rto_sec"] = (parse_number(step.get("rto_sec")), "s", "lower_better")

    return mode, clean_step, metrics


def render_markdown(doc: dict[str, Any]) -> str:
    base = doc["baseline"]
    cand = doc["candidate"]
    lines = [
        f"# WuKongIM Public Benchmark Comparison: `{base['release_tag']}` → `{cand['release_tag']}`",
        "",
        f"- **Verdict**: `{doc['verdict']}`",
        f"- **Baseline**: `{base['release_tag']}` (`{base['profile']}`, binary `{base['binary_sha256'][:12]}`, `{base['hardware']['instance_sku']}`)",
        f"- **Candidate**: `{cand['release_tag']}` (`{cand['profile']}`, binary `{cand['binary_sha256'][:12]}`, `{cand['hardware']['instance_sku']}`)",
        f"- **Hardware Comparable**: `{doc['hardware_comparable']}`",
        "",
    ]
    if doc["hardware_warnings"]:
        lines.append("## Hardware Warnings")
        lines.append("")
        for w in doc["hardware_warnings"]:
            lines.append(f"- `{w}`")
        lines.append("")

    if doc["regressions"]:
        lines.append("## Regressions Detected")
        lines.append("")
        for r in doc["regressions"]:
            lines.append(f"- `{r}`")
        lines.append("")

    lines.append("## Metric Diff")
    lines.append("")
    lines.append("| Step | Metric | Baseline | Candidate | Delta | Delta % | Status |")
    lines.append("| :--- | :--- | ---: | ---: | ---: | ---: | :--- |")
    for row in doc["diffs"]:
        b_str = f"{row['baseline']:.2f} {row['unit']}".strip()
        c_str = f"{row['candidate']:.2f} {row['unit']}".strip()
        d_str = f"{row['delta']:+.2f} {row['unit']}".strip()
        p_str = f"{row['delta_pct']:+.1f}%" if row["delta_pct"] is not None else "N/A"
        lines.append(
            f"| `{row['step']}` | `{row['metric']}` | {b_str} | {c_str} | {d_str} | {p_str} | `{row['status']}` |"
        )
    lines.append("")
    return "\n".join(lines)


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Compare two audited WuKongIM public benchmark Evidence Bundles.")
    parser.add_argument("--baseline", required=True, help="Baseline bundle directory or .tar.zst/.tar.gz archive")
    parser.add_argument("--candidate", required=True, help="Candidate bundle directory or .tar.zst/.tar.gz archive")
    parser.add_argument("--output-json", default="", help="Optional path to write comparison JSON")
    parser.add_argument("--output-md", default="", help="Optional path to write Markdown comparison report")
    parser.add_argument("--fail-on-regression", action="store_true", help="Exit with code 4 if any regression gate fires")
    parser.add_argument("--max-qps-drop-pct", type=float, default=5.0)
    parser.add_argument("--max-p99-regression-pct", type=float, default=25.0)
    parser.add_argument("--min-p99-delta-ms", type=float, default=5.0)
    parser.add_argument("--max-write-amp-regression-pct", type=float, default=15.0)
    parser.add_argument("--max-rto-regression-pct", type=float, default=25.0)
    parser.add_argument("--min-rto-delta-sec", type=float, default=5.0)
    parser.add_argument("--max-hw-drift-pct", type=float, default=25.0)
    args = parser.parse_args(argv)

    tmp_root = Path(tempfile.mkdtemp(prefix="wk-bench-compare-"))
    try:
        base_dir = materialize_bundle(Path(args.baseline), tmp_root, "baseline")
        cand_dir = materialize_bundle(Path(args.candidate), tmp_root, "candidate")
        baseline = load_verified_bundle(base_dir, "baseline")
        candidate = load_verified_bundle(cand_dir, "candidate")
    except Exception as exc:
        sys.stderr.write(f"compare-bundles failed: {exc}\n")
        return 3
    finally:
        shutil.rmtree(tmp_root, ignore_errors=True)

    base_hw = summarize_hardware(baseline)
    cand_hw = summarize_hardware(candidate)
    hw_warnings = compare_hardware(base_hw, cand_hw, args.max_hw_drift_pct)
    hw_comparable = len(hw_warnings) == 0

    overlap = set(baseline["steps"].keys()) & set(candidate["steps"].keys())
    ordered_steps = [s for s in CANONICAL_STEP_ORDER if s in overlap] + sorted(overlap - set(CANONICAL_STEP_ORDER))

    diffs: list[dict[str, Any]] = []
    regressions: list[str] = []

    for step_name in ordered_steps:
        b_mode, b_clean, b_metrics = extract_step_metrics(baseline, step_name)
        c_mode, c_clean, c_metrics = extract_step_metrics(candidate, step_name)
        mode = c_mode or b_mode
        clean_step = b_clean and c_clean

        for metric_name, (b_val, unit, direction) in b_metrics.items():
            c_entry = c_metrics.get(metric_name)
            if c_entry is None:
                continue
            c_val = c_entry[0]
            if b_val is None or c_val is None:
                continue
            delta = round(c_val - b_val, 4)
            delta_pct = round((c_val - b_val) / b_val * 100.0, 2) if b_val != 0 else None

            status = "unchanged"
            regressed = False

            if mode == "durable_3r" and clean_step and metric_name == "completed_qps":
                if delta_pct is not None and delta_pct < -args.max_qps_drop_pct:
                    regressed = True
                    regressions.append(
                        f"{step_name}:completed_qps dropped {delta_pct:.1f}% ({b_val:.1f} -> {c_val:.1f} SEND/s)"
                    )
            elif mode == "durable_3r" and clean_step and metric_name == "sendack_p99_ms":
                if delta_pct is not None and delta_pct > args.max_p99_regression_pct and delta >= args.min_p99_delta_ms:
                    regressed = True
                    regressions.append(
                        f"{step_name}:sendack_p99_ms increased {delta_pct:+.1f}% ({b_val:.1f} -> {c_val:.1f} ms)"
                    )
            elif mode == "durable_3r" and metric_name == "physical_write_amp":
                if delta_pct is not None and delta_pct > args.max_write_amp_regression_pct:
                    regressed = True
                    regressions.append(
                        f"{step_name}:physical_write_amp increased {delta_pct:+.1f}% ({b_val:.2f}x -> {c_val:.2f}x)"
                    )
            elif (mode == "failover_rto" or step_name == "failover-rto") and metric_name == "rto_sec":
                if delta_pct is not None and delta_pct > args.max_rto_regression_pct and delta >= args.min_rto_delta_sec:
                    regressed = True
                    regressions.append(
                        f"{step_name}:rto_sec increased {delta_pct:+.1f}% ({b_val:.1f} -> {c_val:.1f} s)"
                    )

            if regressed:
                status = "regressed"
            elif delta_pct is not None:
                if direction == "higher_better" and delta_pct >= 2.0:
                    status = "improved"
                elif direction == "lower_better" and delta_pct <= -2.0:
                    status = "improved"
                elif abs(delta_pct) > 2.0:
                    status = "info"

            diffs.append(
                {
                    "step": step_name,
                    "metric": metric_name,
                    "unit": unit,
                    "direction": direction,
                    "baseline": round(b_val, 4),
                    "candidate": round(c_val, 4),
                    "delta": delta,
                    "delta_pct": delta_pct,
                    "status": status,
                }
            )

    if regressions:
        verdict = "regression_detected"
    elif not hw_comparable:
        verdict = "warn_hardware_drift"
    else:
        verdict = "pass"

    base_nodes = baseline["env"].get("service_nodes") or [{}]
    cand_nodes = candidate["env"].get("service_nodes") or [{}]
    doc: dict[str, Any] = {
        "schema": COMPARE_SCHEMA,
        "verdict": verdict,
        "hardware_comparable": hw_comparable,
        "hardware_warnings": hw_warnings,
        "regressions": regressions,
        "baseline": {
            "release_tag": str(baseline["env"].get("measured_release_tag", "")),
            "profile": str(baseline["env"].get("profile", "")),
            "bench_date": str(baseline["env"].get("bench_date", "")),
            "binary_sha256": str(base_nodes[0].get("binary_sha256", "")),
            "hardware": base_hw,
        },
        "candidate": {
            "release_tag": str(candidate["env"].get("measured_release_tag", "")),
            "profile": str(candidate["env"].get("profile", "")),
            "bench_date": str(candidate["env"].get("bench_date", "")),
            "binary_sha256": str(cand_nodes[0].get("binary_sha256", "")),
            "hardware": cand_hw,
        },
        "compared_steps": ordered_steps,
        "diffs": diffs,
    }

    md = render_markdown(doc)
    if args.output_json:
        out_json = Path(args.output_json)
        out_json.parent.mkdir(parents=True, exist_ok=True)
        out_json.write_text(json.dumps(doc, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    if args.output_md:
        out_md = Path(args.output_md)
        out_md.parent.mkdir(parents=True, exist_ok=True)
        out_md.write_text(md, encoding="utf-8")
    if not args.output_json and not args.output_md:
        sys.stdout.write(json.dumps(doc, indent=2, sort_keys=True) + "\n")

    if args.fail_on_regression and verdict == "regression_detected":
        return 4
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
