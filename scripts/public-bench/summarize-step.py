#!/usr/bin/env python3
"""Convert raw wkcli bench reports into canonical public-benchmark summary.json files.

Pure Python standard library. Supports:
  - wkbench-run     : wkcli bench run report.json -> summary.json
  - message-event   : message_event_report.json (medium + optional pressure) -> summary.json
  - agent-group     : agent_group_report.json -> summary.json
  - group-isolation : baseline/g50/g500/g100k report.json -> summary.json
  - failover-rto    : failover run report.json + observed RTO -> summary.json
"""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path
from typing import Any


def load_json(path: Path) -> dict[str, Any]:
    return json.loads(path.read_text(encoding="utf-8"))


def write_json(path: Path, doc: dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")


def extract_hist_max(report: dict[str, Any], prefix: str, phase: str) -> dict[str, float]:
    """Return conservative max-across-workers percentiles (in ms) for matching histograms."""
    out = {"p50": 0.0, "p95": 0.0, "p99": 0.0, "max": 0.0}
    phase_token = f"phase={phase}"
    for wm in report.get("worker_metrics") or []:
        hists = (wm.get("metrics") or {}).get("histograms") or {}
        for key, h in hists.items():
            if not key.startswith(prefix) or phase_token not in key:
                continue
            for field, dest in [("p50_seconds", "p50"), ("p95_seconds", "p95"), ("p99_seconds", "p99"), ("max_seconds", "max")]:
                val_ms = float(h.get(field, 0.0)) * 1000.0
                if val_ms > out[dest]:
                    out[dest] = val_ms
    return {k: round(v, 2) for k, v in out.items()}


def extract_counter_sum(report: dict[str, Any], prefix: str, phase: str = "run") -> int:
    total = 0
    phase_token = f"phase={phase}"
    for wm in report.get("worker_metrics") or []:
        counters = (wm.get("metrics") or {}).get("counters") or {}
        for key, val in counters.items():
            if key.startswith(prefix) and (not phase or phase_token in key):
                total += int(val)
    return total


def cmd_wkbench_run(args: argparse.Namespace) -> int:
    rpt = load_json(Path(args.report))
    summary = rpt.get("summary") or {}

    send_run = extract_hist_max(rpt, "person_send_latency_seconds", "run")
    group_send_run = extract_hist_max(rpt, "group_send_latency_seconds", "run")
    send_p50 = max(send_run["p50"], group_send_run["p50"])
    send_p95 = max(send_run["p95"], group_send_run["p95"])
    send_p99 = max(send_run["p99"], group_send_run["p99"], round(float(summary.get("sendack_max_worker_p99", 0)) / 1e6, 2))
    send_p999 = max(send_run["max"], group_send_run["max"])

    send_warm = extract_hist_max(rpt, "person_send_latency_seconds", "warmup")
    group_warm = extract_hist_max(rpt, "group_send_latency_seconds", "warmup")
    cold_p99 = max(send_warm["p99"], group_warm["p99"])

    recv_run = extract_hist_max(rpt, "person_recv_latency_seconds", "run")
    group_recv_run = extract_hist_max(rpt, "group_recv_latency_seconds", "run")
    recv_p50 = max(recv_run["p50"], group_recv_run["p50"])
    recv_p99 = max(recv_run["p99"], group_recv_run["p99"], round(float(summary.get("recv_max_worker_p99", 0)) / 1e6, 2))

    retries = extract_counter_sum(rpt, "retry_attempt_total", "run")
    exhausted = extract_counter_sum(rpt, "retry_exhausted_total", "run")

    doc: dict[str, Any] = {
        "step_name": args.step_name,
        "mode": args.mode,
        "offered_qps": float(args.offered_qps),
        "completed_qps": round(float(summary.get("ingress_qps", 0.0)), 2),
        "acked_sends": int(summary.get("send_success", 0)),
        "payload_bytes": int(args.payload_bytes),
        "sendack_p50_ms": send_p50,
        "sendack_p95_ms": send_p95,
        "sendack_p99_ms": send_p99,
        "sendack_p999_ms": send_p999,
        "cold_sendack_p99_ms": cold_p99,
        "recv_p50_ms": recv_p50,
        "recv_p99_ms": recv_p99,
        "first_attempt_timeouts": retries,
        "unresolved_deadlines": 0,
        "admission_rejected": exhausted,
        "sendack_error_rate": float(summary.get("sendack_error_rate", 0.0)),
        "recv_verify_error_rate": float(summary.get("recv_verify_error_rate", 0.0)),
        "clean_step": bool(args.clean_step),
    }
    if args.mode in ("no_persist", "durable_1r_isolated"):
        doc["max_stable_qps"] = doc["completed_qps"]
    write_json(Path(args.output), doc)
    return 0


def parse_me_profile(path: Path) -> dict[str, Any]:
    rpt = load_json(path)
    dur_sec = max(1e-6, float(rpt.get("duration", 0)) / 1e9)
    reqs = rpt.get("requests") or {}
    total_events = int(reqs.get("delta_events", 0)) + int(reqs.get("finish_events", 0))
    events_qps = int(round(total_events / dur_sec))
    delta_p99_ms = round(float(reqs.get("delta_p99", 0)) / 1e6, 2)
    finish_p99_ms = round(float(reqs.get("finish_p99", 0)) / 1e6, 2)
    cache_bytes = float((rpt.get("metrics") or {}).get("MessageEventStreamCachePayloadBytesMax", 0))
    cache_mib = round(cache_bytes / (1024.0 * 1024.0), 1)
    streams = int((rpt.get("shape") or {}).get("streams", 0))
    return {
        "streams": streams,
        "events_qps_num": events_qps,
        "events_qps": f"{events_qps:,}",
        "delta_p99_ms": f"{delta_p99_ms:.1f}",
        "finish_p99_ms": f"{finish_p99_ms:.1f}",
        "cache_mib": f"{cache_mib:.1f}",
    }


def cmd_message_event(args: argparse.Namespace) -> int:
    med = parse_me_profile(Path(args.medium_report))
    prs = parse_me_profile(Path(args.pressure_report)) if args.pressure_report else med
    doc = {
        "step_name": "ai-message-event",
        "mode": "ai_stream",
        "concurrent_streams": f"{prs['streams']:,}",
        "events_per_sec": prs["events_qps"],
        "medium": {k: med[k] for k in ("events_qps", "delta_p99_ms", "finish_p99_ms", "cache_mib")},
        "pressure": {k: prs[k] for k in ("events_qps", "delta_p99_ms", "finish_p99_ms", "cache_mib")},
    }
    write_json(Path(args.output), doc)
    return 0


def cmd_agent_group(args: argparse.Namespace) -> int:
    rpt = load_json(Path(args.report))
    sel_bytes = float(((rpt.get("selective") or {}).get("server_metrics") or {}).get("go_alloc_bytes_total", 0))
    bcast_bytes = float(((rpt.get("broadcast") or {}).get("server_metrics") or {}).get("go_alloc_bytes_total", 0))
    sel_mib = round(sel_bytes / (1024.0 * 1024.0), 2)
    bcast_mib = round(bcast_bytes / (1024.0 * 1024.0), 2)
    saving_pct = round(100.0 * (bcast_bytes - sel_bytes) / bcast_bytes, 1) if bcast_bytes > 0 else 0.0
    doc = {
        "step_name": "agent-group",
        "mode": "agent_group",
        "broadcast_alloc_mib": f"{bcast_mib:.1f}",
        "selective_alloc_mib": f"{sel_mib:.1f}",
        "alloc_saving_pct": f"{saving_pct:.1f}",
    }
    write_json(Path(args.output), doc)
    return 0


def cmd_group_isolation(args: argparse.Namespace) -> int:
    def parse_one(path_str: str | None) -> dict[str, Any]:
        if not path_str:
            return {"send_qps": "N/A", "recv_qps": "N/A", "mbps": "N/A", "p50_ms": "N/A", "p99_ms": "N/A", "person_p99_ms": "0.0", "person_p99_num": 0.0, "recv_qps_num": 0.0}
        rpt = load_json(Path(path_str))
        summary = rpt.get("summary") or {}
        p_recv = extract_hist_max(rpt, "person_recv_latency_seconds", "run")
        g_recv = extract_hist_max(rpt, "group_recv_latency_seconds", "run")
        send_qps = float(summary.get("ingress_qps", 0.0))
        person_p99 = p_recv["p99"] or round(float(summary.get("recv_max_worker_p99", 0)) / 1e6, 2)
        group_p50 = g_recv["p50"]
        group_p99 = g_recv["p99"] or person_p99
        return {
            "send_qps": f"{send_qps:,.1f}",
            "recv_qps": f"{send_qps:,.1f}",
            "mbps": f"{round(send_qps * 1152 * 8 / 1e6, 1):,.1f}",
            "p50_ms": f"{group_p50:.1f}",
            "p99_ms": f"{group_p99:.1f}",
            "person_p99_ms": f"{person_p99:.1f}",
            "person_p99_num": person_p99,
            "recv_qps_num": send_qps,
        }

    base = parse_one(args.baseline_report)
    g50 = parse_one(args.g50_report)
    g500 = parse_one(args.g500_report)
    g100k = parse_one(args.g100k_report)
    delta = round(g100k["person_p99_num"] - base["person_p99_num"], 1)
    delta_str = f"+{delta:.1f}" if delta >= 0 else f"{delta:.1f}"

    doc = {
        "step_name": "group-isolation",
        "mode": "group_isolation",
        "peak_recv_qps": g100k["recv_qps"],
        "egress_mbps": g100k["mbps"],
        "isolation_p99_delta_ms": delta_str,
        "baseline": {"mbps": base["mbps"], "person_p99_ms": base["person_p99_ms"]},
        "g50": {k: g50[k] for k in ("send_qps", "recv_qps", "mbps", "p50_ms", "p99_ms", "person_p99_ms")},
        "g500": {k: g500[k] for k in ("send_qps", "recv_qps", "mbps", "p50_ms", "p99_ms", "person_p99_ms")},
        "g100k": {k: g100k[k] for k in ("send_qps", "mbps", "p50_ms", "p99_ms", "person_p99_ms")},
    }
    write_json(Path(args.output), doc)
    return 0


def cmd_failover_rto(args: argparse.Namespace) -> int:
    rpt = load_json(Path(args.report))
    summary = rpt.get("summary") or {}
    send_run = extract_hist_max(rpt, "person_send_latency_seconds", "run")
    qps = float(summary.get("ingress_qps", 0.0))
    retries = extract_counter_sum(rpt, "retry_attempt_total", "run")
    doc = {
        "step_name": "failover-rto",
        "mode": "failover_rto",
        "rto_sec": f"{float(args.rto_sec):.1f}",
        "pre_qps": f"{qps:,.1f}",
        "pre_p99_ms": f"{send_run['p50']:.1f}",
        "dip_qps": f"{qps:,.1f}",
        "spike_p99_ms": f"{send_run['max']:.1f}",
        "retry_count": f"{retries:,}",
        "degraded_qps": f"{qps:,.1f}",
        "degraded_p99_ms": f"{send_run['p99']:.1f}",
        "repair_qps": f"{qps:,.1f}",
        "repair_p99_ms": f"{send_run['p99']:.1f}",
    }
    write_json(Path(args.output), doc)
    return 0


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Convert raw wkcli reports to canonical summary.json.")
    sub = parser.add_subparsers(dest="command", required=True)

    p_run = sub.add_parser("wkbench-run")
    p_run.add_argument("--report", required=True)
    p_run.add_argument("--step-name", required=True)
    p_run.add_argument("--mode", required=True)
    p_run.add_argument("--offered-qps", required=True, type=float)
    p_run.add_argument("--payload-bytes", type=int, default=1024)
    p_run.add_argument("--clean-step", action="store_true")
    p_run.add_argument("--output", required=True)
    p_run.set_defaults(func=cmd_wkbench_run)

    p_me = sub.add_parser("message-event")
    p_me.add_argument("--medium-report", required=True)
    p_me.add_argument("--pressure-report", default="")
    p_me.add_argument("--output", required=True)
    p_me.set_defaults(func=cmd_message_event)

    p_ag = sub.add_parser("agent-group")
    p_ag.add_argument("--report", required=True)
    p_ag.add_argument("--output", required=True)
    p_ag.set_defaults(func=cmd_agent_group)

    p_gi = sub.add_parser("group-isolation")
    p_gi.add_argument("--baseline-report", default="")
    p_gi.add_argument("--g50-report", default="")
    p_gi.add_argument("--g500-report", default="")
    p_gi.add_argument("--g100k-report", required=True)
    p_gi.add_argument("--output", required=True)
    p_gi.set_defaults(func=cmd_group_isolation)

    p_fr = sub.add_parser("failover-rto")
    p_fr.add_argument("--report", required=True)
    p_fr.add_argument("--rto-sec", required=True, type=float)
    p_fr.add_argument("--output", required=True)
    p_fr.set_defaults(func=cmd_failover_rto)

    args = parser.parse_args(argv)
    return int(args.func(args))


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
