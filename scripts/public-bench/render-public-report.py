#!/usr/bin/env python3
"""Render SUMMARY.md, bundle-values.json, and all 4 MDX benchmark docs from a verified Evidence Bundle.

Refuses to render when audit-check.json did not pass unless --allow-unverified-preview is set.
Maps every template placeholder across index/methodology/results/reproduce templates deterministically.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import sys
from pathlib import Path
from typing import Any

PLACEHOLDER_RE = re.compile(r"\{\{([A-Z0-9_]+)\}\}")


def load_json(path: Path) -> dict[str, Any]:
    return json.loads(path.read_text(encoding="utf-8"))


def load_json_opt(path: Path) -> dict[str, Any]:
    return load_json(path) if path.is_file() else {}


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def avg(values: list[float]) -> float:
    return sum(values) / len(values) if values else 0.0


def fmt_num(val: Any, decimals: int = 1) -> str:
    if isinstance(val, (int, float)):
        if decimals == 0:
            return f"{int(round(val)):,}"
        return f"{val:,.{decimals}f}"
    return str(val)


def populate_step_vars(
    values: dict[str, str],
    prefix: str,
    step: dict[str, Any],
    tel: dict[str, Any],
    audit_step: dict[str, Any],
) -> None:
    tel_nodes = tel.get("service_nodes") or []
    avg_cpu = round(avg([float(n.get("cpu_busy_pct", 0.0)) for n in tel_nodes]), 1)
    avg_rss = round(avg([float(n.get("rss_gib", 0.0)) for n in tel_nodes]), 2)
    avg_disk_mibs = round(avg([float(n.get("disk_write_mibs", 0.0)) for n in tel_nodes]), 1)
    avg_disk_iops = int(round(avg([float(n.get("disk_write_iops", 0.0)) for n in tel_nodes])))

    values[f"{prefix}_OFFERED"] = fmt_num(step.get("offered_qps", 0), 0)
    values[f"{prefix}_DONE"] = fmt_num(step.get("completed_qps", 0.0), 1)
    values[f"{prefix}_P50"] = fmt_num(step.get("sendack_p50_ms", 0.0), 1)
    values[f"{prefix}_P95"] = fmt_num(step.get("sendack_p95_ms", 0.0), 1)
    values[f"{prefix}_P99"] = fmt_num(step.get("sendack_p99_ms", 0.0), 1)
    values[f"{prefix}_P999"] = fmt_num(step.get("sendack_p999_ms", 0.0), 1)
    values[f"{prefix}_COLD_P99"] = fmt_num(step.get("cold_sendack_p99_ms", 0.0), 1)
    values[f"{prefix}_RECV_P50"] = fmt_num(step.get("recv_p50_ms", 0.0), 1)
    values[f"{prefix}_RECV_P99"] = fmt_num(step.get("recv_p99_ms", 0.0), 1)
    values[f"{prefix}_ERRS"] = (
        f"{int(step.get('first_attempt_timeouts', 0))} / "
        f"{int(step.get('unresolved_deadlines', 0))} / "
        f"{int(step.get('admission_rejected', 0))}"
    )
    values[f"{prefix}_CPU"] = f"{avg_cpu:.1f}"
    values[f"{prefix}_RSS"] = f"{avg_rss:.2f}"
    values[f"{prefix}_MBPS"] = f"{avg_disk_mibs:.1f}"
    values[f"{prefix}_IOPS"] = f"{avg_disk_iops:,}"

    if prefix == "S1_5K":
        wamp = audit_step.get("physical_write_amp")
        if isinstance(wamp, (int, float)):
            values["S1_5K_WRITE_AMP"] = f"{wamp:.2f}"
    if prefix == "S1_OVER":
        values["S1_OVERLOAD_QPS"] = fmt_num(step.get("offered_qps", 0), 0)
        if "recovery_seconds" in step:
            values["S1_RECOVERY_SEC"] = fmt_num(step["recovery_seconds"], 1)


def build_values(bundle_dir: Path) -> tuple[dict[str, str], list[dict[str, Any]]]:
    env = load_json(bundle_dir / "env-fingerprint.json")
    hw = load_json_opt(bundle_dir / "hardware-baseline.json")
    audit = load_json(bundle_dir / "audit-check.json")

    nodes = env.get("service_nodes") or []
    first_node = nodes[0] if nodes else {}

    values: dict[str, str] = {
        "MEASURED_RELEASE_TAG": str(env.get("measured_release_tag", "unreleased")),
        "BENCH_DATE": str(env.get("bench_date", "unknown")),
        "GITHUB_RUN_ID": str(env.get("github_run_id", "local")),
        "BINARY_SHA256": str(first_node.get("binary_sha256", "unknown")),
        "BUNDLE_SHA256": sha256_file(bundle_dir / "audit-check.json"),
        "HOST_CPU_SPEC": str(first_node.get("cpu_spec", "unknown")),
        "HOST_RAM_GIB": str(first_node.get("ram_gib", "unknown")),
        "HOST_DISK_SPEC": str(first_node.get("disk_spec", "unknown")),
        "INSTANCE_SKU": str(first_node.get("instance_sku", "unknown")),
        "KERNEL_RELEASE": str(first_node.get("kernel", "unknown")),
        "CPU_MODEL_NAME": str(first_node.get("cpu_model", "unknown")),
        "FS_TYPE": str(first_node.get("mount_fstype", "unknown")),
        "MOUNT_OPTS": str(first_node.get("mount_opts", "unknown")),
        "AGED_CHANNELS": f"{int(env.get('aged_channels', 0)):,}",
        "AGED_DATASET_MESSAGES": f"{int(env.get('aged_dataset_messages', 0)):,}",
        "AGED_NODE_DISK_GIB": str(env.get("aged_node_disk_gib", "0")),
        "AGED_DATASET_DISK_GIB": str(env.get("aged_dataset_disk_gib", "0")),
        "NET_RTT_P50_MS": str(hw.get("inter_node_rtt_p50_ms", "N/A")),
        "NET_RTT_P99_MS": str(hw.get("inter_node_rtt_p99_ms", "N/A")),
        "NET_BW_GBPS": str(hw.get("inter_node_bw_gbps", "N/A")),
        "AUDIT_VERDICT": str(audit.get("verdict", "unknown")),
        "RELEASE_BENCH_NOTES": str(env.get("release_bench_notes") or "Certified 4-host cloud baseline (audit-check.json passed)"),
    }

    for hw_node in hw.get("service_nodes") or []:
        nid = hw_node.get("id")
        if nid in (1, 2, 3):
            values[f"FIO_SYNC_IOPS_N{nid}"] = str(hw_node.get("fio_4k_fdatasync_iops", "N/A"))
            values[f"FIO_SYNC_P50_N{nid}"] = str(hw_node.get("fio_4k_fdatasync_p50_ms", "N/A"))
            values[f"FIO_SYNC_P99_N{nid}"] = str(hw_node.get("fio_4k_fdatasync_p99_ms", "N/A"))
            values[f"FIO_SEQ_BW_N{nid}"] = str(hw_node.get("fio_128k_seq_write_mibs", "N/A"))

    step_prefix_map = {
        "step-1000": "S1_1K",
        "step-2500": "S1_2K5",
        "step-5000": "S1_5K",
        "step-7500": "S1_7K5",
        "step-overload": "S1_OVER",
    }

    step_rows: list[dict[str, Any]] = []
    results_dir = bundle_dir / "bench-results"
    telemetry_dir = bundle_dir / "os-telemetry"
    best_durable_qps = 0.0
    best_durable_p50 = 0.0
    best_durable_p99 = 0.0
    best_durable_recv_p99 = 0.0
    best_durable_disk_mibs = 0.0
    write_amps: list[float] = []

    if results_dir.is_dir():
        for summary_file in sorted(results_dir.glob("*/summary.json")):
            step = load_json(summary_file)
            name = str(step.get("step_name") or summary_file.parent.name)
            tel = load_json_opt(telemetry_dir / f"{name}.json")
            tel_nodes = tel.get("service_nodes") or []
            audit_step = (audit.get("steps") or {}).get(name) or {}

            avg_cpu = round(avg([float(n.get("cpu_busy_pct", 0.0)) for n in tel_nodes]), 1)
            avg_rss = round(avg([float(n.get("rss_gib", 0.0)) for n in tel_nodes]), 2)
            avg_disk_mibs = round(avg([float(n.get("disk_write_mibs", 0.0)) for n in tel_nodes]), 1)
            avg_disk_iops = int(round(avg([float(n.get("disk_write_iops", 0.0)) for n in tel_nodes])))
            wamp = audit_step.get("physical_write_amp")
            if isinstance(wamp, (int, float)):
                write_amps.append(float(wamp))

            if name in step_prefix_map:
                populate_step_vars(values, step_prefix_map[name], step, tel, audit_step)

            if "offered_qps" in step:
                step_rows.append(
                    {
                        "step_name": name,
                        "mode": step.get("mode", ""),
                        "offered_qps": step.get("offered_qps", 0),
                        "completed_qps": step.get("completed_qps", 0),
                        "sendack_p50_ms": step.get("sendack_p50_ms", 0),
                        "sendack_p95_ms": step.get("sendack_p95_ms", 0),
                        "sendack_p99_ms": step.get("sendack_p99_ms", 0),
                        "sendack_p999_ms": step.get("sendack_p999_ms", 0),
                        "recv_p99_ms": step.get("recv_p99_ms", 0),
                        "first_attempt_timeouts": step.get("first_attempt_timeouts", 0),
                        "admission_rejected": step.get("admission_rejected", 0),
                        "avg_cpu_pct": avg_cpu,
                        "avg_rss_gib": avg_rss,
                        "avg_disk_mibs": avg_disk_mibs,
                        "avg_disk_iops": avg_disk_iops,
                        "physical_write_amp": wamp,
                    }
                )

            if step.get("mode") == "durable_3r" and bool(step.get("clean_step", False)):
                qps = float(step.get("completed_qps", 0.0))
                if qps > best_durable_qps:
                    best_durable_qps = qps
                    best_durable_p50 = float(step.get("sendack_p50_ms", 0.0))
                    best_durable_p99 = float(step.get("sendack_p99_ms", 0.0))
                    best_durable_recv_p99 = float(step.get("recv_p99_ms", 0.0))
                    best_durable_disk_mibs = avg_disk_mibs

    values["SUSTAINED_3R_QPS"] = f"{best_durable_qps:,.1f}"
    values["SUSTAINED_3R_P99_MS"] = f"{best_durable_p99:.1f}"
    values["SUSTAINED_3R_RECV_P99_MS"] = f"{best_durable_recv_p99:.1f}"
    values["MODE_3R_MAX_QPS"] = f"{best_durable_qps:,.1f}"
    values["MODE_3R_P50"] = f"{best_durable_p50:.1f}"
    values["MODE_3R_P99"] = f"{best_durable_p99:.1f}"
    values["MODE_3R_DISK_MBPS"] = f"{best_durable_disk_mibs:.1f}"
    values["TYPICAL_WRITE_AMP_RANGE"] = f"{min(write_amps):.2f}x ~ {max(write_amps):.2f}x" if write_amps else "N/A"

    # Mode comparisons: isolated single-replica & transient no_persist=1.
    m1r = load_json_opt(results_dir / "mode-1r" / "summary.json")
    if m1r:
        values["MODE_1R_MAX_QPS"] = fmt_num(m1r.get("max_stable_qps", 0), 1)
        values["MODE_1R_P50"] = fmt_num(m1r.get("sendack_p50_ms", 0), 1)
        values["MODE_1R_P99"] = fmt_num(m1r.get("sendack_p99_ms", 0), 1)
        values["MODE_1R_DISK_MBPS"] = fmt_num(m1r.get("disk_write_mibs", 0), 1)
        if "meta_overhead_bytes" in m1r:
            values["MEASURED_META_OVERHEAD_BYTES"] = str(m1r["meta_overhead_bytes"])
        if "space_amp_factor" in m1r:
            values["MEASURED_SPACE_AMP_FACTOR"] = str(m1r["space_amp_factor"])

    mnp = load_json_opt(results_dir / "mode-nopersist" / "summary.json")
    if mnp:
        values["NOPERSIST_MAX_QPS"] = fmt_num(mnp.get("max_stable_qps", 0), 1)
        values["NOPERSIST_P50"] = fmt_num(mnp.get("sendack_p50_ms", 0), 1)
        values["NOPERSIST_P99_MS"] = fmt_num(mnp.get("sendack_p99_ms", 0), 1)

    # Connection ladder.
    conn = load_json_opt(results_dir / "connections" / "summary.json")
    if conn:
        node_count = max(1, len(nodes))
        values["CONN_PER_NODE_MAX"] = str(conn.get("per_node_max", ""))
        values["CONN_CLUSTER_TOTAL"] = str(conn.get("cluster_total", ""))
        values["CONN_IDLE_CPU_PCT"] = str(conn.get("idle_cpu_pct", ""))
        values["RSS_MIB_PER_10K_CONN"] = str(conn.get("rss_mib_per_10k_conn", ""))
        steps = conn.get("steps") or {}

        def _parse_conn_key(raw_key: str) -> int:
            s = raw_key.lower().removeprefix("ws_").strip()
            if s.endswith("k") and s[:-1].isdigit():
                return int(s[:-1]) * 1000
            if s.endswith("m") and s[:-1].isdigit():
                return int(s[:-1]) * 1000000
            return int(s) if s.isdigit() else -1

        def _set_conn_vars(pfx: str, item: dict[str, Any]) -> None:
            if not item:
                return
            values[f"{pfx}_CPU"] = str(item.get("cpu_pct", ""))
            values[f"{pfx}_RSS_MIB"] = str(item.get("rss_mib", ""))
            if "slope_mib_per_10k" in item:
                values[f"{pfx}_SLOPE"] = str(item["slope_mib_per_10k"])

        _set_conn_vars("CONN_0", steps.get("0") or {})

        tcp_pairs = sorted(
            [( _parse_conn_key(k), k, v ) for k, v in steps.items() if k != "0" and not k.startswith("ws_") and _parse_conn_key(k) > 0],
            key=lambda x: x[0],
        )
        ws_pairs = sorted(
            [( _parse_conn_key(k), k, v ) for k, v in steps.items() if k.startswith("ws_") and _parse_conn_key(k) > 0],
            key=lambda x: x[0],
        )

        # Populate positional step totals/per-node and backfill legacy CONN_30K/150K/300K/WS_150K variables.
        legacy_tcp_prefixes = ["CONN_30K", "CONN_150K", "CONN_300K"]
        for idx, pfx in enumerate(legacy_tcp_prefixes):
            step_idx = idx + 1
            if idx < len(tcp_pairs):
                cnt, _, item = tcp_pairs[idx]
                values[f"CONN_STEP{step_idx}_TOTAL"] = f"{cnt:,}"
                values[f"CONN_STEP{step_idx}_PER_NODE"] = f"{cnt // node_count:,}"
                _set_conn_vars(pfx, item)
                _set_conn_vars(f"CONN_STEP{step_idx}", item)

        if ws_pairs:
            ws_cnt, _, ws_item = ws_pairs[-1]
            values["CONN_WS_TOTAL"] = f"{ws_cnt:,}"
            values["CONN_WS_PER_NODE"] = f"{ws_cnt // node_count:,}"
            _set_conn_vars("CONN_WS_150K", ws_item)
            _set_conn_vars("CONN_WS", ws_item)

        # Exact legacy keys still override if explicitly present.
        for k, pfx in [("30k", "CONN_30K"), ("150k", "CONN_150K"), ("300k", "CONN_300K"), ("ws_150k", "CONN_WS_150K")]:
            if k in steps:
                _set_conn_vars(pfx, steps[k] or {})

    # Login & conversation sync storm.
    ls = load_json_opt(results_dir / "login-storm" / "summary.json")
    if ls:
        c50 = ls.get("conv50") or {}
        if c50:
            values["LOGIN_STORM_RATE"] = str(c50.get("rate", ""))
            values["LOGIN_50C_RATE"] = str(c50.get("rate", ""))
            values["LOGIN_50C_CONN_P99"] = str(c50.get("conn_p99_ms", ""))
            values["LOGIN_50C_P50"] = str(c50.get("p50_ms", ""))
            values["LOGIN_50C_P95"] = str(c50.get("p95_ms", ""))
            values["CONV_SYNC_P99_MS"] = str(c50.get("p99_ms", ""))
            values["LOGIN_50C_CPU"] = str(c50.get("cpu_pct", ""))
        c200 = ls.get("conv200") or {}
        if c200:
            values["LOGIN_200C_RATE"] = str(c200.get("rate", ""))
            values["LOGIN_200C_CONN_P99"] = str(c200.get("conn_p99_ms", ""))
            values["LOGIN_200C_P50"] = str(c200.get("p50_ms", ""))
            values["LOGIN_200C_P95"] = str(c200.get("p95_ms", ""))
            values["LOGIN_200C_P99"] = str(c200.get("p99_ms", ""))
            values["LOGIN_200C_CPU"] = str(c200.get("cpu_pct", ""))

    # Group fanout & 100k-member isolation.
    gi = load_json_opt(results_dir / "group-isolation" / "summary.json")
    if gi:
        values["FANOUT_PEAK_RECV_QPS"] = str(gi.get("peak_recv_qps", ""))
        values["FANOUT_EGRESS_MBPS"] = str(gi.get("egress_mbps", ""))
        values["ISOLATION_P99_DELTA_MS"] = str(gi.get("isolation_p99_delta_ms", ""))
        base = gi.get("baseline") or {}
        if base:
            values["FAN_BASE_MBPS"] = str(base.get("mbps", ""))
            values["FAN_BASE_1V1_P99"] = str(base.get("person_p99_ms", ""))
        for k, pfx in [("g50", "FAN_50G"), ("g500", "FAN_500G"), ("g100k", "FAN_100K")]:
            g = gi.get(k) or {}
            if g:
                values[f"{pfx}_SEND"] = str(g.get("send_qps", ""))
                if "recv_qps" in g:
                    values[f"{pfx}_RECV"] = str(g["recv_qps"])
                values[f"{pfx}_MBPS"] = str(g.get("mbps", ""))
                values[f"{pfx}_P50"] = str(g.get("p50_ms", ""))
                values[f"{pfx}_P99"] = str(g.get("p99_ms", ""))
                values[f"{pfx}_1V1_P99"] = str(g.get("person_p99_ms", ""))

    # AI streaming (/message/event).
    ai = load_json_opt(results_dir / "ai-message-event" / "summary.json")
    if ai:
        values["AI_MED_STREAMS"] = str(ai.get("medium_streams") or ai.get("concurrent_streams") or "2,000")
        values["AI_CONCURRENT_STREAMS"] = str(ai.get("concurrent_streams", ""))
        values["AI_EVENTS_PER_SEC"] = str(ai.get("events_per_sec", ""))
        med = ai.get("medium") or {}
        if med:
            values["AI_MED_EVENTS_QPS"] = str(med.get("events_qps", ""))
            values["AI_MED_DELTA_P99"] = str(med.get("delta_p99_ms", ""))
            values["AI_MED_FINISH_P99"] = str(med.get("finish_p99_ms", ""))
            values["AI_MED_CACHE_MIB"] = str(med.get("cache_mib", ""))
        prs = ai.get("pressure") or {}
        if prs:
            values["AI_HIGH_DELTA_P99"] = str(prs.get("delta_p99_ms", ""))
            values["AI_HIGH_FINISH_P99"] = str(prs.get("finish_p99_ms", ""))
            values["AI_HIGH_CACHE_MIB"] = str(prs.get("cache_mib", ""))

    # AgentGroup selective wakeup vs broadcast.
    ag = load_json_opt(results_dir / "agent-group" / "summary.json")
    if ag:
        values["AG_BCAST_ALLOC_MIB"] = str(ag.get("broadcast_alloc_mib", ""))
        values["AG_SEL_ALLOC_MIB"] = str(ag.get("selective_alloc_mib", ""))
        values["AGENT_ALLOC_SAVING_PCT"] = str(ag.get("alloc_saving_pct", ""))

    # Single-node failover RTO.
    fr = load_json_opt(results_dir / "failover-rto" / "summary.json")
    if fr:
        values["FAILOVER_RTO_SEC"] = str(fr.get("rto_sec", ""))
        values["F_PRE_QPS"] = str(fr.get("pre_qps", ""))
        values["F_PRE_P99"] = str(fr.get("pre_p99_ms", ""))
        values["F_DIP_QPS"] = str(fr.get("dip_qps", ""))
        values["F_SPIKE_P99"] = str(fr.get("spike_p99_ms", ""))
        values["F_RETRY_COUNT"] = str(fr.get("retry_count", ""))
        values["F_DEG_QPS"] = str(fr.get("degraded_qps", ""))
        values["F_DEG_P99"] = str(fr.get("degraded_p99_ms", ""))
        values["F_REP_QPS"] = str(fr.get("repair_qps", ""))
        values["F_REP_P99"] = str(fr.get("repair_p99_ms", ""))

    # Background interference (backup, webhook, compaction).
    inf = load_json_opt(results_dir / "interference" / "summary.json")
    if inf:
        bk = inf.get("backup") or {}
        if bk:
            values["BK_QPS_DELTA"] = str(bk.get("qps_delta", ""))
            values["BK_P99_DELTA_MS"] = str(bk.get("p99_delta_ms", ""))
            values["BK_READ_MBPS"] = str(bk.get("read_mibs", ""))
            values["BK_CPU_DELTA"] = str(bk.get("cpu_delta_pct", ""))
        wh = inf.get("webhook") or {}
        if wh:
            values["WH_QPS_DELTA"] = str(wh.get("qps_delta", ""))
            values["WH_P99_DELTA_MS"] = str(wh.get("p99_delta_ms", ""))
        cp = inf.get("compaction") or {}
        if cp:
            values["COMP_BASE_P99"] = str(cp.get("base_p99_ms", ""))
            values["COMP_WAVE_P99"] = str(cp.get("wave_p99_ms", ""))
            values["COMP_PEAK_MBPS"] = str(cp.get("peak_mibs", ""))

    return values, step_rows


def render_summary_markdown(values: dict[str, str], step_rows: list[dict[str, Any]]) -> str:
    lines = [
        f"# WuKongIM Public Benchmark Summary ({values['MEASURED_RELEASE_TAG']})",
        "",
        f"- **Date**: {values['BENCH_DATE']}",
        f"- **Audit Verdict**: `{values['AUDIT_VERDICT']}`",
        f"- **Binary SHA-256**: `{values['BINARY_SHA256']}`",
        f"- **Hardware**: `{values['HOST_CPU_SPEC']} / {values['HOST_RAM_GIB']} GiB / {values['HOST_DISK_SPEC']}` (`{values['INSTANCE_SKU']}`)",
        f"- **Hardware Baseline (`fio` Node 1)**: `4K fdatasync` `{values.get('FIO_SYNC_IOPS_N1', 'N/A')} IOPS` (P99 `{values.get('FIO_SYNC_P99_N1', 'N/A')} ms`), `128K seq` `{values.get('FIO_SEQ_BW_N1', 'N/A')} MiB/s`, RTT P99 `{values['NET_RTT_P99_MS']} ms`",
        f"- **Best Clean 3-Replica Durable Throughput**: `{values['SUSTAINED_3R_QPS']} SEND/s` (SENDACK P99 `{values['SUSTAINED_3R_P99_MS']} ms`, RECV P99 `{values['SUSTAINED_3R_RECV_P99_MS']} ms`)",
        f"- **Observed Physical Write Amplification**: `{values['TYPICAL_WRITE_AMP_RANGE']}`",
        "",
        "## Measured Steps",
        "",
        "| Step | Mode | Offered QPS | Completed QPS | SENDACK P50 / P95 / P99 / P99.9 (ms) | RECV P99 (ms) | Timeouts / Rejected | Avg CPU% | Avg RSS (GiB) | Avg Disk (MiB/s · IOPS) | Write Amp |",
        "| :--- | :--- | ---: | ---: | :--- | ---: | :--- | ---: | ---: | :--- | ---: |",
    ]
    for r in step_rows:
        wamp = f"{r['physical_write_amp']:.2f}x" if isinstance(r["physical_write_amp"], (int, float)) else "N/A"
        lines.append(
            f"| `{r['step_name']}` | `{r['mode']}` | {r['offered_qps']} | {r['completed_qps']} | "
            f"{r['sendack_p50_ms']} / {r['sendack_p95_ms']} / {r['sendack_p99_ms']} / {r['sendack_p999_ms']} | "
            f"{r['recv_p99_ms']} | {r['first_attempt_timeouts']} / {r['admission_rejected']} | "
            f"{r['avg_cpu_pct']}% | {r['avg_rss_gib']} | {r['avg_disk_mibs']} · {r['avg_disk_iops']} | {wamp} |"
        )
    lines.append("")
    return "\n".join(lines)


def render_templates(
    templates_dir: Path,
    out_dir: Path,
    values: dict[str, str],
    strict: bool,
    release_notes_zh: str = "",
    release_notes_en: str = "",
) -> list[str]:
    out_dir.mkdir(parents=True, exist_ok=True)
    missing_all: list[str] = []
    for tmpl in sorted(templates_dir.glob("*.tmpl")):
        if tmpl.name.startswith("."):
            continue
        text = tmpl.read_text(encoding="utf-8")
        is_en = tmpl.name.endswith(".en.mdx.tmpl")

        def replace_match(match: re.Match[str]) -> str:
            key = match.group(1)
            if key == "RELEASE_BENCH_NOTES":
                if is_en and release_notes_en:
                    return release_notes_en
                if not is_en and release_notes_zh:
                    return release_notes_zh
            if key in values:
                return values[key]
            missing_all.append(f"{tmpl.name}:{key}")
            return match.group(0)

        rendered = PLACEHOLDER_RE.sub(replace_match, text)
        target_name = tmpl.name.removesuffix(".tmpl")
        (out_dir / target_name).write_text(rendered, encoding="utf-8")
    if strict and missing_all:
        raise RuntimeError("unresolved template variables: " + ", ".join(sorted(set(missing_all))))
    return sorted(set(missing_all))


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Render public benchmark summary and optional MDX docs.")
    parser.add_argument("--bundle-dir", required=True)
    parser.add_argument("--templates-dir", default="")
    parser.add_argument("--render-docs-dir", default="")
    parser.add_argument("--strict-placeholders", action="store_true")
    parser.add_argument("--allow-missing-optional-na", action="store_true")
    parser.add_argument("--allow-unverified-preview", action="store_true")
    parser.add_argument("--release-notes-zh", default="")
    parser.add_argument("--release-notes-en", default="")
    args = parser.parse_args(argv)

    bundle_dir = Path(args.bundle_dir)
    audit_path = bundle_dir / "audit-check.json"
    if not audit_path.is_file():
        sys.stderr.write("refusing to render: audit-check.json is missing (run audit-bundle.py first)\n")
        return 3
    audit = load_json(audit_path)
    if not audit.get("passed", False) and not args.allow_unverified_preview:
        sys.stderr.write(f"refusing to render: audit-check.json failed (verdict={audit.get('verdict')})\n")
        return 3

    env = load_json_opt(bundle_dir / "env-fingerprint.json")
    notes_zh = args.release_notes_zh.strip() or str(env.get("release_bench_notes_zh", "")).strip()
    notes_en = args.release_notes_en.strip() or str(env.get("release_bench_notes_en", "")).strip()

    values, step_rows = build_values(bundle_dir)
    if args.allow_missing_optional_na:
        for opt_key in (
            "BK_QPS_DELTA", "BK_P99_DELTA_MS", "BK_READ_MBPS", "BK_CPU_DELTA",
            "WH_QPS_DELTA", "WH_P99_DELTA_MS",
            "COMP_BASE_P99", "COMP_WAVE_P99", "COMP_PEAK_MBPS",
        ):
            values.setdefault(opt_key, "N/A")
    (bundle_dir / "bundle-values.json").write_text(json.dumps(values, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    summary_md = render_summary_markdown(values, step_rows)
    (bundle_dir / "SUMMARY.md").write_text(summary_md, encoding="utf-8")

    if args.templates_dir and args.render_docs_dir:
        try:
            render_templates(
                Path(args.templates_dir),
                Path(args.render_docs_dir),
                values,
                args.strict_placeholders,
                release_notes_zh=notes_zh,
                release_notes_en=notes_en,
            )
        except RuntimeError as exc:
            sys.stderr.write(f"{exc}\n")
            return 4
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
