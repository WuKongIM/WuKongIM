#!/usr/bin/env python3
"""Collect and diff Linux /proc OS telemetry and fio JSON probes for public WuKongIM benchmarks.

Uses Python standard library only. Never reads or emits secrets.
"""

from __future__ import annotations

import argparse
import json
import os
import platform
import shutil
import sys
from pathlib import Path
from typing import Any


def read_text_if_exists(path: Path) -> str:
    if not path.is_file():
        return ""
    return path.read_text(encoding="utf-8", errors="replace")


def parse_diskstats(text: str, device: str) -> dict[str, int]:
    """Parse /proc/diskstats for one block device (sectors are always 512 bytes)."""
    target = device.removeprefix("/dev/")
    for line in text.splitlines():
        parts = line.split()
        if len(parts) < 14:
            continue
        if parts[2] == target:
            return {
                "reads_completed": int(parts[3]),
                "sectors_read": int(parts[5]),
                "writes_completed": int(parts[7]),
                "sectors_written": int(parts[9]),
                "io_ms": int(parts[12]),
            }
    raise ValueError(f"block device {target!r} not found in diskstats")


def parse_netdev(text: str, iface: str) -> dict[str, int]:
    """Parse /proc/net/dev for one network interface."""
    for line in text.splitlines():
        if ":" not in line:
            continue
        name, rest = line.split(":", 1)
        if name.strip() == iface:
            cols = rest.split()
            if len(cols) < 10:
                continue
            return {
                "rx_bytes": int(cols[0]),
                "rx_packets": int(cols[1]),
                "tx_bytes": int(cols[8]),
                "tx_packets": int(cols[9]),
            }
    raise ValueError(f"network interface {iface!r} not found in netdev")


def parse_proc_stat_cpu(text: str) -> dict[str, int]:
    """Parse aggregate cpu line from /proc/stat."""
    for line in text.splitlines():
        if line.startswith("cpu "):
            parts = line.split()
            vals = [int(x) for x in parts[1:]]
            # user nice system idle iowait irq softirq steal
            while len(vals) < 8:
                vals.append(0)
            total = sum(vals[:8])
            idle = vals[3] + vals[4]
            steal = vals[7]
            return {"total": total, "idle": idle, "steal": steal}
    raise ValueError("aggregate cpu line not found in /proc/stat")


def parse_vm_rss_kb(text: str) -> int:
    """Parse VmRSS (kB) from /proc/<pid>/status."""
    for line in text.splitlines():
        if line.startswith("VmRSS:"):
            parts = line.split()
            if len(parts) >= 2:
                return int(parts[1])
    return 0


def cmd_snapshot_proc(args: argparse.Namespace) -> int:
    out_dir = Path(args.out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)
    meta: dict[str, Any] = {
        "platform": platform.system().lower(),
        "kernel_counters_observed": False,
    }
    if platform.system().lower() == "linux":
        for src, name in [
            (Path("/proc/diskstats"), "diskstats"),
            (Path("/proc/net/dev"), "netdev"),
            (Path("/proc/stat"), "stat"),
        ]:
            if src.is_file():
                shutil.copyfile(src, out_dir / name)
        if args.pid:
            status_path = Path(f"/proc/{args.pid}/status")
            if status_path.is_file():
                shutil.copyfile(status_path, out_dir / "proc_status")
        meta["kernel_counters_observed"] = True
    (out_dir / "meta.json").write_text(json.dumps(meta, indent=2) + "\n", encoding="utf-8")
    return 0


def cmd_diff_proc(args: argparse.Namespace) -> int:
    before_dir = Path(args.before_dir)
    after_dir = Path(args.after_dir)
    duration = float(args.duration_seconds)
    if duration <= 0:
        raise SystemExit("duration-seconds must be > 0")

    b_disk = parse_diskstats(read_text_if_exists(before_dir / "diskstats"), args.device)
    a_disk = parse_diskstats(read_text_if_exists(after_dir / "diskstats"), args.device)
    b_net = parse_netdev(read_text_if_exists(before_dir / "netdev"), args.iface)
    a_net = parse_netdev(read_text_if_exists(after_dir / "netdev"), args.iface)
    b_cpu = parse_proc_stat_cpu(read_text_if_exists(before_dir / "stat"))
    a_cpu = parse_proc_stat_cpu(read_text_if_exists(after_dir / "stat"))
    rss_kb = parse_vm_rss_kb(read_text_if_exists(after_dir / "proc_status"))

    sectors_read = max(0, a_disk["sectors_read"] - b_disk["sectors_read"])
    reads_completed = max(0, a_disk["reads_completed"] - b_disk["reads_completed"])
    disk_read_bytes = sectors_read * 512
    disk_read_mibs = round((disk_read_bytes / (1024 * 1024)) / duration, 3)
    disk_read_iops = round(reads_completed / duration, 2)

    sectors_written = max(0, a_disk["sectors_written"] - b_disk["sectors_written"])
    writes_completed = max(0, a_disk["writes_completed"] - b_disk["writes_completed"])
    disk_written_bytes = sectors_written * 512
    disk_write_mibs = round((disk_written_bytes / (1024 * 1024)) / duration, 3)
    disk_write_iops = round(writes_completed / duration, 2)

    net_rx_bytes = max(0, a_net["rx_bytes"] - b_net["rx_bytes"])
    net_tx_bytes = max(0, a_net["tx_bytes"] - b_net["tx_bytes"])

    cpu_total_delta = max(1, a_cpu["total"] - b_cpu["total"])
    cpu_idle_delta = max(0, a_cpu["idle"] - b_cpu["idle"])
    cpu_steal_delta = max(0, a_cpu["steal"] - b_cpu["steal"])
    cpu_busy_pct = round(100.0 * (cpu_total_delta - cpu_idle_delta) / cpu_total_delta, 2)
    cpu_steal_pct = round(100.0 * cpu_steal_delta / cpu_total_delta, 2)
    rss_gib = round(rss_kb / (1024.0 * 1024.0), 4)

    result = {
        "device": args.device,
        "iface": args.iface,
        "duration_seconds": duration,
        "cpu_busy_pct": cpu_busy_pct,
        "cpu_steal_pct": cpu_steal_pct,
        "rss_kb": rss_kb,
        "rss_gib": rss_gib,
        "disk_read_bytes": disk_read_bytes,
        "disk_read_mibs": disk_read_mibs,
        "disk_read_iops": disk_read_iops,
        "disk_written_bytes": disk_written_bytes,
        "disk_write_mibs": disk_write_mibs,
        "disk_write_iops": disk_write_iops,
        "net_rx_bytes": net_rx_bytes,
        "net_tx_bytes": net_tx_bytes,
    }
    out_path = Path(args.output)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(json.dumps(result, indent=2) + "\n", encoding="utf-8")
    return 0


def _load_fio_json(path: Path) -> dict[str, Any]:
    raw = path.read_text(encoding="utf-8")
    idx = raw.find("{")
    if idx < 0:
        raise ValueError(f"fio JSON output missing opening brace in {path}")
    return json.loads(raw[idx:])


def cmd_parse_fio(args: argparse.Namespace) -> int:
    sync_doc = _load_fio_json(Path(args.sync_json))
    seq_doc = _load_fio_json(Path(args.seq_json))

    sync_job = sync_doc["jobs"][0]
    write_stats = sync_job["write"]
    sync_lat = sync_job.get("sync", {}).get("lat_ns", {})
    clat_pct = sync_lat.get("percentile") or write_stats.get("clat_ns", {}).get("percentile", {})

    p50_ns = float(clat_pct.get("50.000000", 0.0))
    p99_ns = float(clat_pct.get("99.000000", 0.0))
    sync_iops = float(write_stats.get("iops", 0.0))

    seq_bw_bytes = sum(float(j["write"].get("bw_bytes", 0.0)) for j in seq_doc["jobs"])

    result = {
        "fio_4k_fdatasync_iops": round(sync_iops, 1),
        "fio_4k_fdatasync_p50_ms": round(p50_ns / 1e6, 3),
        "fio_4k_fdatasync_p99_ms": round(p99_ns / 1e6, 3),
        "fio_128k_seq_write_mibs": round(seq_bw_bytes / (1024.0 * 1024.0), 2),
    }
    out_path = Path(args.output)
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(json.dumps(result, indent=2) + "\n", encoding="utf-8")
    return 0


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Collect and diff OS telemetry for WuKongIM public benchmarks.")
    sub = parser.add_subparsers(dest="command", required=True)

    p_snap = sub.add_parser("snapshot-proc", help="Snapshot Linux /proc files for one host.")
    p_snap.add_argument("--out-dir", required=True)
    p_snap.add_argument("--pid", type=int, default=0)
    p_snap.set_defaults(func=cmd_snapshot_proc)

    p_diff = sub.add_parser("diff-proc", help="Diff before/after /proc snapshot directories.")
    p_diff.add_argument("--before-dir", required=True)
    p_diff.add_argument("--after-dir", required=True)
    p_diff.add_argument("--device", required=True)
    p_diff.add_argument("--iface", required=True)
    p_diff.add_argument("--duration-seconds", required=True, type=float)
    p_diff.add_argument("--output", required=True)
    p_diff.set_defaults(func=cmd_diff_proc)

    p_fio = sub.add_parser("parse-fio", help="Parse sync + seq fio JSON outputs.")
    p_fio.add_argument("--sync-json", required=True)
    p_fio.add_argument("--seq-json", required=True)
    p_fio.add_argument("--output", required=True)
    p_fio.set_defaults(func=cmd_parse_fio)

    args = parser.parse_args(argv)
    return int(args.func(args))


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
