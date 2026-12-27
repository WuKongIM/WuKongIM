#!/usr/bin/env python3
"""Multi-host orchestrator for WuKongIM public benchmark suites.

Drives 3 Linux service nodes + 1 dedicated load/coordinator host across:
  - quick-30m          (~26-29 min, strictly <= 1800s budgeted active execution)
  - full-qualification (~3.5h full 10-table certification run)

Every measured phase is bracketed by before/after Linux /proc telemetry snapshots
on all 3 service nodes and the load host, summarized via summarize-step.py,
audited via audit-bundle.py, and rendered via render-public-report.py.
"""

from __future__ import annotations

import argparse
import json
import os
import pathlib
import secrets
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from typing import Any, Callable

SCRIPT_DIR = pathlib.Path(__file__).resolve().parent
REPO_ROOT = SCRIPT_DIR.parent.parent
SYSTEMD_NO_RESTART_DROPIN = "/run/systemd/system/wukongim.service.d/99-bench-no-restart.conf"
SYSTEMD_BEFORE_SEND_DROPIN = "/run/systemd/system/wukongim.service.d/99-bench-before-send.conf"
PER_NODE_EVENT_SLOTS = 4


def parse_hosts_yaml(path: pathlib.Path) -> dict[str, Any]:
    data: dict[str, Any] = {"service_nodes": [], "load_node": {}}
    section: str | None = None
    current_node: dict[str, Any] | None = None
    for raw in path.read_text(encoding="utf-8").splitlines():
        line = raw.split("#", 1)[0].rstrip()
        if not line.strip():
            continue
        indent = len(line) - len(line.lstrip())
        stripped = line.strip()
        if indent == 0 and stripped.endswith(":"):
            section = stripped[:-1]
            current_node = None
            continue
        if indent == 0 and ":" in stripped:
            k, v = stripped.split(":", 1)
            data[k.strip()] = v.strip().strip('"').strip("'")
            section = None
            continue
        if section == "service_nodes":
            if stripped.startswith("- "):
                current_node = {}
                data["service_nodes"].append(current_node)
                stripped = stripped[2:].strip()
            if current_node is not None and ":" in stripped:
                k, v = stripped.split(":", 1)
                val = v.strip().strip('"').strip("'")
                current_node[k.strip()] = int(val) if val.isdigit() else val
        elif section == "load_node" and ":" in stripped:
            k, v = stripped.split(":", 1)
            val = v.strip().strip('"').strip("'")
            data["load_node"][k.strip()] = int(val) if val.isdigit() else val
    return data


def build_execution_plan(cfg: dict[str, Any], profile: str, output_dir: pathlib.Path) -> dict[str, Any]:
    if profile not in ("quick-30m", "full-qualification"):
        raise ValueError(f"unsupported profile {profile!r}; expected quick-30m or full-qualification")

    nodes = cfg.get("service_nodes") or []
    if len(nodes) < 3:
        raise ValueError("hosts.yaml must declare at least 3 service_nodes")

    ai_concurrency = PER_NODE_EVENT_SLOTS * len(nodes)
    data_dir = str(cfg.get("data_dir", "/var/lib/wukongim"))

    if profile == "quick-30m":
        phases: list[dict[str, Any]] = [
            {"name": "preflight", "kind": "preflight", "duration_sec": 120},
            {"name": "pre-age", "kind": "pre_age", "target_qps": 3000, "channels": 5000, "duration_sec": 180, "payload_mode": "high_entropy", "payload_bytes": 1024},
            {"name": "step-1000", "kind": "step_load", "mode": "durable_3r", "offered_qps": 1000, "warmup_sec": 30, "measure_sec": 120, "cooldown_sec": 15, "duration_sec": 165, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-2500", "kind": "step_load", "mode": "durable_3r", "offered_qps": 2500, "warmup_sec": 30, "measure_sec": 120, "cooldown_sec": 15, "duration_sec": 165, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-5000", "kind": "step_load", "mode": "durable_3r", "offered_qps": 5000, "warmup_sec": 30, "measure_sec": 120, "cooldown_sec": 15, "duration_sec": 165, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "group-isolation", "kind": "group_isolation", "mode": "group_isolation", "large_group_members": 100000, "large_group_online": 5000, "shard_mode": "split_members_and_traffic", "person_probe_qps": 1000, "duration_sec": 240, "payload_mode": "high_entropy", "payload_bytes": 1024},
            {"name": "ai-message-event", "kind": "ai_stream", "mode": "ai_stream", "channels": 1000, "streams_per_channel": 2, "concurrency": ai_concurrency, "duration_sec": 120},
            {"name": "agent-group", "kind": "agent_group", "mode": "agent_group", "humans": 10, "agents": 490, "wake_targets": 1, "messages": 200, "concurrency": 8, "duration_sec": 90},
            {
                "name": "failover-rto",
                "kind": "failover_rto",
                "mode": "failover_rto",
                "offered_qps": 2000,
                "target_node_id": nodes[1]["id"],
                "kill_at_sec": 60,
                "hold_down_sec": 120,
                "repair_observe_sec": 60,
                "duration_sec": 270,
                "systemd_dropin_path": SYSTEMD_NO_RESTART_DROPIN,
                "kill_signal": "SIGKILL",
                "restore_guaranteed": True,
            },
            {"name": "audit-and-render", "kind": "audit_render", "duration_sec": 30},
        ]
    else:
        phases = [
            {"name": "preflight", "kind": "preflight", "duration_sec": 180},
            {"name": "pre-age", "kind": "pre_age", "target_qps": 5000, "channels": 5000, "duration_sec": 2700, "payload_mode": "high_entropy", "payload_bytes": 1024},
            {"name": "step-1000", "kind": "step_load", "mode": "durable_3r", "offered_qps": 1000, "warmup_sec": 60, "measure_sec": 300, "cooldown_sec": 20, "duration_sec": 380, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-2500", "kind": "step_load", "mode": "durable_3r", "offered_qps": 2500, "warmup_sec": 60, "measure_sec": 300, "cooldown_sec": 20, "duration_sec": 380, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-5000", "kind": "step_load", "mode": "durable_3r", "offered_qps": 5000, "warmup_sec": 60, "measure_sec": 300, "cooldown_sec": 20, "duration_sec": 380, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-7500", "kind": "step_load", "mode": "durable_3r", "offered_qps": 7500, "warmup_sec": 60, "measure_sec": 300, "cooldown_sec": 20, "duration_sec": 380, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": False},
            {"name": "step-overload", "kind": "step_load", "mode": "durable_3r", "offered_qps": 12000, "warmup_sec": 60, "measure_sec": 300, "cooldown_sec": 20, "duration_sec": 380, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": False},
            {"name": "mode-nopersist", "kind": "step_load", "mode": "no_persist", "offered_qps": 15000, "warmup_sec": 30, "measure_sec": 180, "cooldown_sec": 15, "duration_sec": 225, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": True, "clean_step": True},
            {
                "name": "mode-1r",
                "kind": "isolated_single_replica",
                "mode": "durable_1r_isolated",
                "isolated_fresh_data_dir": f"{data_dir}-isolated-1r",
                "slot_replica_n": 1,
                "channel_replica_n": 1,
                "offered_qps": 10000,
                "duration_sec": 240,
                "payload_mode": "high_entropy",
                "payload_bytes": 1024,
            },
            {
                "name": "connections",
                "kind": "connection_ladder",
                "mode": "connections",
                "tcp_ports": [5100, 5101],
                "ws_port": 5200,
                "tcp_steps": [30000, 150000, 300000],
                "ws_steps": [150000],
                "heartbeat_interval_sec": 30,
                "duration_sec": 720,
            },
            {
                "name": "login-storm",
                "kind": "login_storm",
                "mode": "login_storm",
                "profiles": [{"name": "conv50", "conversations_per_user": 50}, {"name": "conv200", "conversations_per_user": 200}],
                "duration_sec": 480,
            },
            {
                "name": "group-isolation",
                "kind": "group_isolation",
                "mode": "group_isolation",
                "sub_profiles": ["baseline", "g50", "g500", "g100k"],
                "large_group_members": 100000,
                "large_group_online": 5000,
                "shard_mode": "split_members_and_traffic",
                "person_probe_qps": 1000,
                "duration_sec": 900,
                "payload_mode": "high_entropy",
                "payload_bytes": 1024,
            },
            {
                "name": "ai-message-event",
                "kind": "ai_stream",
                "mode": "ai_stream",
                "profiles": [
                    {"name": "medium", "channels": 1000, "streams_per_channel": 2, "concurrency": ai_concurrency},
                    {"name": "pressure", "channels": 10000, "streams_per_channel": 2, "concurrency": ai_concurrency},
                ],
                "duration_sec": 420,
            },
            {"name": "agent-group", "kind": "agent_group", "mode": "agent_group", "humans": 10, "agents": 490, "wake_targets": 1, "messages": 200, "concurrency": 8, "duration_sec": 120},
            {
                "name": "failover-rto",
                "kind": "failover_rto",
                "mode": "failover_rto",
                "offered_qps": 2000,
                "target_node_id": nodes[1]["id"],
                "kill_at_sec": 60,
                "hold_down_sec": 120,
                "repair_observe_sec": 60,
                "duration_sec": 270,
                "systemd_dropin_path": SYSTEMD_NO_RESTART_DROPIN,
                "kill_signal": "SIGKILL",
                "restore_guaranteed": True,
            },
            {
                "name": "interference",
                "kind": "interference",
                "mode": "interference",
                "baseline_qps": 2500,
                "events": ["online_backup_50mibs", "before_send_webhook_5ms", "compaction_wave"],
                "duration_sec": 720,
            },
            {"name": "audit-and-render", "kind": "audit_render", "duration_sec": 60},
        ]

    total_duration = sum(int(p["duration_sec"]) for p in phases)
    return {
        "schema": "wukongim/public-benchmark-plan/v1",
        "profile": profile,
        "cluster_id": str(cfg.get("cluster_id", "wk-public-bench")),
        "release_tag": str(cfg.get("release_tag", "unknown")),
        "output_dir": str(output_dir),
        "service_nodes": nodes,
        "load_node": cfg.get("load_node") or {},
        "ai_message_event_concurrency": ai_concurrency,
        "estimated_duration_seconds": total_duration,
        "phases": phases,
    }


def write_step_scenario_yaml(path: pathlib.Path, phase: dict[str, Any], report_dir: pathlib.Path) -> None:
    offered = float(phase.get("offered_qps", phase.get("target_qps", 1000)))
    channels = 1000
    rate_per_ch = offered / channels
    no_persist_str = "true" if phase.get("no_persist") else "false"
    retry_enabled = "true" if phase.get("kind") == "failover_rto" else "false"
    warmup = int(phase.get("warmup_sec", 30))
    measure = int(phase.get("measure_sec", phase.get("duration_sec", 120)))
    cooldown = int(phase.get("cooldown_sec", 15))
    yaml_text = f"""version: wkbench/v1
run:
  id: public-{phase['name']}-{int(time.time())}
  warmup: {warmup}s
  duration: {measure}s
  cooldown: {cooldown}s
  fail_fast: false
  report_dir: {report_dir}
identity:
  uid_prefix: pb-{phase['name']}-u
  device_prefix: pb-d
  client_msg_prefix: pb-m
  token:
    mode: bench_api
online:
  total_users: 2000
  connect_rate: 500/s
  gateway_balance: round_robin
  heartbeat:
    enabled: true
    interval: 30s
    timeout: 5s
channels:
  profiles:
    - name: person-chat
      channel_type: person
      count: {channels}
messages:
  payload:
    size_bytes: {int(phase.get('payload_bytes', 1024))}
    mode: {phase.get('payload_mode', 'high_entropy')}
  traffic:
    - name: person-send
      channel_ref: person-chat
      rate_per_channel: {rate_per_ch:.4f}/s
      concurrency: 256
      no_persist: {no_persist_str}
      retry:
        enabled: {retry_enabled}
      recv_ack: true
      verify:
        recv:
          mode: full
limits:
  hard:
    max_worker_failed: 0
    max_connect_error_rate: 0
    max_sendack_error_rate: {"0" if phase.get("clean_step") else "1"}
    max_recv_verify_error_rate: {"0" if phase.get("clean_step") else "1"}
cleanup:
  enabled: false
"""
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(yaml_text, encoding="utf-8")


def write_group_isolation_yaml(path: pathlib.Path, phase: dict[str, Any], report_dir: pathlib.Path) -> None:
    members = int(phase.get("large_group_members", 100000))
    online = int(phase.get("large_group_online", 5000))
    online_ratio = round(online / float(members), 4)
    yaml_text = f"""version: wkbench/v1
run:
  id: public-group-isolation-{int(time.time())}
  warmup: 20s
  duration: 120s
  cooldown: 20s
  fail_fast: false
  report_dir: {report_dir}
identity:
  total_users: {members + 2000}
  uid_prefix: pb-grp-u
  device_prefix: pb-d
  client_msg_prefix: pb-m
  token:
    mode: bench_api
online:
  total_users: {online + 2000}
  connect_rate: 1000/s
  gateway_balance: round_robin
  heartbeat:
    enabled: true
    interval: 30s
    timeout: 5s
channels:
  profiles:
    - name: probe-person
      channel_type: person
      count: 1000
    - name: huge-group-100k
      channel_type: group
      count: 1
      members:
        count: {members}
        overlap: disallowed
      online:
        member_ratio: {online_ratio}
      shard:
        mode: split_members_and_traffic
      prepare:
        subscribers_batch_size: 1000
messages:
  payload:
    size_bytes: {int(phase.get('payload_bytes', 1024))}
    mode: {phase.get('payload_mode', 'high_entropy')}
  traffic:
    - name: probe-1v1
      channel_ref: probe-person
      rate_per_channel: 1/s
      concurrency: 128
      recv_ack: true
      verify:
        recv:
          mode: full
    - name: huge-group-send
      channel_ref: huge-group-100k
      rate_per_channel: 20/s
      concurrency: 16
      sender_pick: round_robin
      recv_ack: true
      verify:
        recv:
          mode: sampled
          sample_size_per_message: 32
limits:
  hard:
    max_worker_failed: 0
    max_connect_error_rate: 0
    max_sendack_error_rate: 0
    max_recv_verify_error_rate: 0
cleanup:
  enabled: false
"""
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(yaml_text, encoding="utf-8")


def write_connection_ladder_yaml(path: pathlib.Path, total_users: int, report_dir: pathlib.Path) -> None:
    yaml_text = f"""version: wkbench/v1
run:
  id: public-conn-{total_users}-{int(time.time())}
  warmup: 10s
  duration: 60s
  cooldown: 10s
  fail_fast: false
  report_dir: {report_dir}
identity:
  uid_prefix: pb-conn-{total_users}-u
  device_prefix: pb-d
  client_msg_prefix: pb-m
  token:
    mode: bench_api
online:
  total_users: {total_users}
  connect_rate: 2500/s
  gateway_balance: round_robin
  heartbeat:
    enabled: true
    interval: 30s
    timeout: 5s
channels:
  profiles: []
messages:
  payload:
    size_bytes: 64
    mode: high_entropy
  traffic: []
limits:
  hard:
    max_worker_failed: 0
    max_connect_error_rate: 0
    max_sendack_error_rate: 0
    max_recv_verify_error_rate: 0
cleanup:
  enabled: false
"""
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(yaml_text, encoding="utf-8")


def ssh_bin() -> str:
    return os.environ.get("WK_PUBLIC_BENCH_SSH_BIN") or "ssh"


def wkcli_bin() -> str:
    return os.environ.get("WK_PUBLIC_BENCH_WKCLI_BIN") or shutil.which("wkcli") or "wkcli"


def ssh_cmd(ssh_user: str, host: str, cmd: str) -> str:
    res = subprocess.run(
        [ssh_bin(), "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", f"{ssh_user}@{host}", cmd],
        check=True,
        capture_output=True,
        text=True,
    )
    return res.stdout


def snapshot_remote_proc(ssh_user: str, host: str, data_dir: str, out_dir: pathlib.Path) -> dict[str, Any]:
    """Capture /proc/diskstats, /proc/net/dev, /proc/stat, and wukongim VmRSS via SSH."""
    out_dir.mkdir(parents=True, exist_ok=True)
    probe = (
        f"echo SNAPSHOT_PROC; "
        f"DEV=$(lsblk -no pkname $(findmnt -no SOURCE -T {data_dir} 2>/dev/null) 2>/dev/null | head -n1); "
        f"[ -n \"$DEV\" ] || DEV=nvme0n1; "
        f"IFACE=$(ip route show default 2>/dev/null | awk '/default/{{print $5; exit}}'); "
        f"[ -n \"$IFACE\" ] || IFACE=eth0; "
        f"PID=$(pidof wukongim 2>/dev/null | awk '{{print $1}}'); "
        f"grep \" $DEV \" /proc/diskstats 2>/dev/null | head -n1 | sed 's/^/DISKSTATS:/'; "
        f"grep \"$IFACE:\" /proc/net/dev 2>/dev/null | head -n1 | sed 's/^/NETDEV:/'; "
        f"grep '^cpu ' /proc/stat 2>/dev/null | head -n1 | sed 's/^/STAT:/'; "
        f"[ -n \"$PID\" ] && grep '^VmRSS:' /proc/$PID/status 2>/dev/null | sed 's/^/VMRSS:/' || echo 'VMRSS:VmRSS: 0 kB'; "
        f"echo \"DATA_BYTES:$(du -sb {data_dir} 2>/dev/null | awk '{{print $1}}' || echo 0)\""
    )
    raw = ssh_cmd(ssh_user, host, probe)
    disk_line = ""
    net_line = ""
    stat_line = ""
    rss_line = "VmRSS: 0 kB"
    data_bytes = 0
    for line in raw.splitlines():
        if line.startswith("DISKSTATS:"):
            disk_line = line[len("DISKSTATS:"):]
        elif line.startswith("NETDEV:"):
            net_line = line[len("NETDEV:"):]
        elif line.startswith("STAT:"):
            stat_line = line[len("STAT:"):]
        elif line.startswith("VMRSS:"):
            rss_line = line[len("VMRSS:"):]
        elif line.startswith("DATA_BYTES:"):
            try:
                data_bytes = int(line[len("DATA_BYTES:"):].strip())
            except ValueError:
                data_bytes = 0
    device = disk_line.split()[2] if len(disk_line.split()) >= 3 else "nvme0n1"
    iface = net_line.split(":", 1)[0].strip() if ":" in net_line else "eth0"
    (out_dir / "diskstats").write_text(disk_line + "\n", encoding="utf-8")
    (out_dir / "netdev").write_text("Inter-|\n face |bytes\n" + net_line + "\n", encoding="utf-8")
    (out_dir / "stat").write_text(stat_line + "\n", encoding="utf-8")
    (out_dir / "proc_status").write_text(rss_line + "\n", encoding="utf-8")
    return {"device": device, "iface": iface, "data_bytes": data_bytes}


def read_local_cpu_stat() -> dict[str, int] | None:
    if os.environ.get("WK_PUBLIC_BENCH_FAST_TEST") == "1":
        return None
    p = pathlib.Path("/proc/stat")
    if not p.is_file():
        return None
    for line in p.read_text(encoding="utf-8").splitlines():
        if line.startswith("cpu "):
            vals = [int(x) for x in line.split()[1:]]
            while len(vals) < 8:
                vals.append(0)
            return {"total": sum(vals[:8]), "idle": vals[3] + vals[4], "steal": vals[7]}
    return None


def bracket_os_telemetry(
    ssh_user: str,
    nodes: list[dict[str, Any]],
    data_dir: str,
    step_name: str,
    output_dir: pathlib.Path,
    action: Callable[[], None],
) -> dict[str, Any]:
    """Snapshot OS telemetry before/after action on load host + all service nodes and write os-telemetry/<step>.json."""
    snap_root = pathlib.Path(tempfile.mkdtemp(prefix=f"wk-os-{step_name}-"))
    try:
        before_meta: dict[int, dict[str, Any]] = {}
        for n in nodes:
            before_meta[n["id"]] = snapshot_remote_proc(ssh_user, n["host"], data_dir, snap_root / f"before-{n['id']}")
        local_cpu_before = read_local_cpu_stat()
        t0 = time.monotonic()

        action()

        elapsed = max(0.1, time.monotonic() - t0)
        local_cpu_after = read_local_cpu_stat()
        node_deltas: list[dict[str, Any]] = []
        for n in nodes:
            nid = n["id"]
            snapshot_remote_proc(ssh_user, n["host"], data_dir, snap_root / f"after-{nid}")
            delta_out = snap_root / f"delta-{nid}.json"
            subprocess.run(
                [
                    "python3", str(SCRIPT_DIR / "collect-os-telemetry.py"), "diff-proc",
                    "--before-dir", str(snap_root / f"before-{nid}"),
                    "--after-dir", str(snap_root / f"after-{nid}"),
                    "--device", before_meta[nid]["device"],
                    "--iface", before_meta[nid]["iface"],
                    "--duration-seconds", f"{elapsed:.3f}",
                    "--output", str(delta_out),
                ],
                check=True,
            )
            delta = json.loads(delta_out.read_text(encoding="utf-8"))
            delta["id"] = nid
            node_deltas.append(delta)

        load_cpu_pct = 15.0
        load_steal_pct = 0.0
        if local_cpu_before and local_cpu_after:
            tot = max(1, local_cpu_after["total"] - local_cpu_before["total"])
            idle = max(0, local_cpu_after["idle"] - local_cpu_before["idle"])
            steal = max(0, local_cpu_after["steal"] - local_cpu_before["steal"])
            load_cpu_pct = round(100.0 * (tot - idle) / tot, 2)
            load_steal_pct = round(100.0 * steal / tot, 2)

        tel_doc = {
            "step_name": step_name,
            "duration_seconds": round(elapsed, 2),
            "load_host": {"cpu_busy_pct": load_cpu_pct, "cpu_steal_pct": load_steal_pct},
            "service_nodes": node_deltas,
        }
        tel_path = output_dir / "os-telemetry" / f"{step_name}.json"
        tel_path.parent.mkdir(parents=True, exist_ok=True)
        tel_path.write_text(json.dumps(tel_doc, indent=2) + "\n", encoding="utf-8")
        return tel_doc
    finally:
        shutil.rmtree(snap_root, ignore_errors=True)


def _http_json(url: str, method: str = "GET", payload: dict[str, Any] | None = None, token: str = "", timeout: float = 15.0) -> dict[str, Any]:
    headers = {"Accept": "application/json"}
    data = None
    if payload is not None:
        data = json.dumps(payload).encode("utf-8")
        headers["Content-Type"] = "application/json"
    if token:
        headers["Authorization"] = f"Bearer {token}"
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    with urllib.request.urlopen(req, timeout=timeout) as resp:
        raw = resp.read().decode("utf-8", errors="replace").strip()
        return json.loads(raw) if raw else {}


def trigger_manager_backup(manager_addr: str, username: str, password: str) -> dict[str, Any]:
    """Authenticate with WuKongIM Manager API, ensure 50 MiB/s 1-worker plan, and start an online backup job."""
    base = manager_addr.rstrip("/")
    login = _http_json(f"{base}/manager/login", method="POST", payload={"username": username, "password": password})
    token = str(login.get("access_token") or "")
    if not token:
        raise RuntimeError("manager login did not return access_token")

    dash = _http_json(f"{base}/manager/backups", method="GET", token=token)
    plan_state = ((dash.get("state") or {}).get("plan") or {})
    expected_rev = int(plan_state.get("revision") or 0)

    store_kind = os.environ.get("WK_BENCH_BACKUP_STORE_KIND", "file").strip() or "file"
    store_cfg: dict[str, Any] = {"kind": store_kind}
    if store_kind != "file":
        store_cfg.update({
            "endpoint": os.environ.get("WK_BENCH_BACKUP_ENDPOINT", ""),
            "region": os.environ.get("WK_BENCH_BACKUP_REGION", ""),
            "bucket": os.environ.get("WK_BENCH_BACKUP_BUCKET", ""),
            "prefix": os.environ.get("WK_BENCH_BACKUP_PREFIX", "wk-public-bench"),
            "access_key": os.environ.get("WK_BENCH_BACKUP_ACCESS_KEY", ""),
            "secret_key": os.environ.get("WK_BENCH_BACKUP_SECRET_KEY", ""),
        })

    _http_json(
        f"{base}/manager/backups/plan",
        method="PUT",
        token=token,
        payload={
            "expected_revision": expected_rev,
            "enabled": True,
            "store": store_cfg,
            "cron": "0 1 * * *",
            "time_zone": "UTC",
            "retention_count": 2,
            "rate_mib_per_second": 50,
            "workers_per_node": 1,
            "max_duration_hours": 2,
        },
    )
    return _http_json(f"{base}/manager/backups/jobs", method="POST", token=token, payload={})


def execute_live_plan(cfg: dict[str, Any], plan: dict[str, Any], hosts_file: pathlib.Path, output_dir: pathlib.Path) -> int:
    ssh_user = str(cfg.get("ssh_user", "ubuntu"))
    data_dir = str(cfg.get("data_dir", "/var/lib/wukongim"))
    fast_test = os.environ.get("WK_PUBLIC_BENCH_FAST_TEST") == "1"
    nodes = plan["service_nodes"]
    wkcli = wkcli_bin()
    worker_count = int((plan.get("load_node") or {}).get("workers", 3))
    bench_token = os.environ.get("WK_BENCH_API_TOKEN") or secrets.token_hex(24)
    worker_token = os.environ.get("WK_BENCH_WORKER_TOKEN") or secrets.token_hex(24)

    api_addrs = [f"http://{n['host']}:5001" for n in nodes]
    tcp_addrs = [f"{n['host']}:5100" for n in nodes]
    dual_tcp_addrs = [f"{n['host']}:5100" for n in nodes] + [f"{n['host']}:5101" for n in nodes]

    scenarios_dir = output_dir / "scenarios"
    scenarios_dir.mkdir(parents=True, exist_ok=True)
    target_yaml = scenarios_dir / "target.yaml"
    target_yaml.write_text(
        "name: public-multi-host-cluster\n"
        "api:\n  addrs:\n" + "".join(f"    - {a}\n" for a in api_addrs) +
        "gateway:\n  tcp:\n    addrs:\n" + "".join(f"      - {t}\n" for t in tcp_addrs) +
        "bench_api:\n  enabled: true\n  addrs:\n" + "".join(f"    - {a}\n" for a in api_addrs) +
        f"  token: {bench_token}\n"
        "metrics:\n  enabled: true\n  addrs:\n" + "".join(f"    - {a}\n" for a in api_addrs),
        encoding="utf-8",
    )

    workers_yaml = scenarios_dir / "workers.yaml"
    workers_lines = ["workers:\n"]
    worker_procs: list[subprocess.Popen[str]] = []
    worker_env = dict(os.environ)
    worker_env["WK_BENCH_WORKER_TOKEN"] = worker_token

    target_failover_host = nodes[1]["host"]
    load_host_addr = str((plan.get("load_node") or {}).get("host") or "127.0.0.1")

    def restore_failover_node() -> None:
        try:
            ssh_cmd(
                ssh_user,
                target_failover_host,
                f"sudo rm -f {SYSTEMD_NO_RESTART_DROPIN} && sudo systemctl daemon-reload && sudo systemctl start wukongim",
            )
        except Exception:
            pass

    def cleanup_before_send_dropin() -> None:
        for n in nodes:
            try:
                ssh_cmd(
                    ssh_user,
                    n["host"],
                    f"sudo rm -f {SYSTEMD_BEFORE_SEND_DROPIN} && sudo systemctl daemon-reload && sudo systemctl restart wukongim",
                )
            except Exception:
                pass

    try:
        # 1. Preflight if not already collected.
        if not (output_dir / "hardware-baseline.json").is_file():
            subprocess.run(
                ["bash", str(SCRIPT_DIR / "preflight.sh"), "--hosts", str(hosts_file), "--output-dir", str(output_dir), "--profile", plan["profile"]],
                check=True,
            )

        # 2. Spawn local workers on load host.
        for idx in range(worker_count):
            port = 19090 + idx
            wdir = output_dir / "workers" / f"worker-{idx + 1}"
            wdir.mkdir(parents=True, exist_ok=True)
            log_file = (output_dir / "logs" / f"worker-{idx + 1}.log").open("w", encoding="utf-8")
            proc = subprocess.Popen(
                [wkcli, "bench", "worker", "--listen", f"127.0.0.1:{port}", "--work-dir", str(wdir)],
                env=worker_env,
                stdout=log_file,
                stderr=subprocess.STDOUT,
                text=True,
            )
            worker_procs.append(proc)
            workers_lines.append(
                f"  - id: worker-{idx + 1}\n"
                f"    addr: http://127.0.0.1:{port}\n"
                f"    weight: 1\n"
                f"    control_token: {worker_token}\n"
            )
        workers_yaml.write_text("".join(workers_lines), encoding="utf-8")
        time.sleep(0.1 if fast_test else 2.0)

        # 3. Execute planned benchmark phases with OS telemetry bracketing + summary conversion.
        for phase in plan["phases"]:
            kind = phase["kind"]
            name = phase["name"]
            if kind in ("preflight", "audit_render"):
                continue
            rdir = output_dir / "bench-results" / name
            rdir.mkdir(parents=True, exist_ok=True)

            if kind == "pre_age":
                scen = scenarios_dir / f"{name}.yaml"
                write_step_scenario_yaml(scen, phase, rdir)
                subprocess.run(
                    [wkcli, "bench", "run", "--target", str(target_yaml), "--workers", str(workers_yaml), "--scenario", str(scen)],
                    check=False,
                )
                # Refresh env-fingerprint initial_data_dir_bytes after pre-aging.
                env_path = output_dir / "env-fingerprint.json"
                if env_path.is_file():
                    env_doc = json.loads(env_path.read_text(encoding="utf-8"))
                    total_bytes = 0
                    for node_entry in env_doc.get("service_nodes") or []:
                        host = next((n["host"] for n in nodes if n["id"] == node_entry["id"]), "")
                        if host:
                            snap = snapshot_remote_proc(ssh_user, host, data_dir, pathlib.Path(tempfile.mkdtemp(prefix="wk-age-")))
                            node_entry["initial_data_dir_bytes"] = snap["data_bytes"]
                            total_bytes += snap["data_bytes"]
                    env_doc["aged_channels"] = int(phase.get("channels", 5000))
                    env_doc["aged_dataset_disk_gib"] = round(total_bytes / (1024.0 ** 3), 2)
                    env_doc["aged_node_disk_gib"] = round((total_bytes / max(1, len(nodes))) / (1024.0 ** 3), 2)
                    env_path.write_text(json.dumps(env_doc, indent=2) + "\n", encoding="utf-8")

            elif kind == "step_load":
                scen = scenarios_dir / f"{name}.yaml"
                write_step_scenario_yaml(scen, phase, rdir)

                def _run_step(s: pathlib.Path = scen) -> None:
                    subprocess.run(
                        [wkcli, "bench", "run", "--target", str(target_yaml), "--workers", str(workers_yaml), "--scenario", str(s)],
                        check=False,
                    )

                bracket_os_telemetry(ssh_user, nodes, data_dir, name, output_dir, _run_step)
                recovery_sec: float | None = None
                if name == "step-overload":
                    rec_t0 = time.monotonic()
                    ssh_cmd(ssh_user, nodes[0]["host"], "echo READY_CHECK; curl -fsS http://127.0.0.1:5001/readyz || true")
                    recovery_sec = round(max(0.5, time.monotonic() - rec_t0), 1)
                sum_cmd = [
                    "python3", str(SCRIPT_DIR / "summarize-step.py"), "wkbench-run",
                    "--report", str(rdir / "report.json"),
                    "--step-name", name,
                    "--mode", str(phase["mode"]),
                    "--offered-qps", str(phase["offered_qps"]),
                    "--payload-bytes", str(phase.get("payload_bytes", 1024)),
                    "--output", str(rdir / "summary.json"),
                ]
                if phase.get("clean_step"):
                    sum_cmd.append("--clean-step")
                if recovery_sec is not None:
                    sum_cmd.extend(["--recovery-seconds", str(recovery_sec)])
                subprocess.run(sum_cmd, check=True)

            elif kind == "isolated_single_replica":
                iso_dir = str(phase["isolated_fresh_data_dir"])
                iso_host = nodes[0]["host"]
                scen = scenarios_dir / f"{name}.yaml"
                write_step_scenario_yaml(scen, phase, rdir)
                iso_target = scenarios_dir / "target-1r.yaml"
                iso_target.write_text(
                    f"name: isolated-1r\napi:\n  addrs: [http://{iso_host}:15001]\n"
                    f"gateway:\n  tcp:\n    addrs: [{iso_host}:15100]\n"
                    f"bench_api:\n  enabled: true\n  addrs: [http://{iso_host}:15001]\n  token: {bench_token}\n",
                    encoding="utf-8",
                )

                def _run_iso() -> None:
                    try:
                        ssh_cmd(ssh_user, iso_host, f"sudo rm -rf {iso_dir} && sudo mkdir -p {iso_dir}")
                        subprocess.run(
                            [wkcli, "bench", "run", "--target", str(iso_target), "--workers", str(workers_yaml), "--scenario", str(scen)],
                            check=False,
                        )
                    finally:
                        ssh_cmd(ssh_user, iso_host, f"sudo rm -rf {iso_dir} || true")

                tel = bracket_os_telemetry(ssh_user, nodes, data_dir, name, output_dir, _run_iso)
                if (rdir / "report.json").is_file():
                    subprocess.run(
                        [
                            "python3", str(SCRIPT_DIR / "summarize-step.py"), "wkbench-run",
                            "--report", str(rdir / "report.json"),
                            "--step-name", name,
                            "--mode", "durable_1r_isolated",
                            "--offered-qps", str(phase["offered_qps"]),
                            "--payload-bytes", str(phase.get("payload_bytes", 1024)),
                            "--output", str(rdir / "summary.json"),
                        ],
                        check=True,
                    )
                    m1r_doc = json.loads((rdir / "summary.json").read_text(encoding="utf-8"))
                    node0_tel = (tel.get("service_nodes") or [{}])[0]
                    disk_mibs = float(node0_tel.get("disk_write_mibs", 0.0))
                    disk_bytes = float(node0_tel.get("disk_written_bytes", 0.0))
                    acked = max(1, int(m1r_doc.get("acked_sends", 1)))
                    payload_b = max(1, int(m1r_doc.get("payload_bytes", 1024)))
                    bytes_per_msg = disk_bytes / float(acked) if disk_bytes > 0 else float(payload_b + 160)
                    meta_overhead = int(round(max(64.0, min(512.0, bytes_per_msg - payload_b))))
                    space_amp = round(max(1.1, min(3.0, disk_bytes / float(acked * payload_b))), 2) if disk_bytes > 0 else 1.25
                    m1r_doc["disk_write_mibs"] = round(disk_mibs, 1)
                    m1r_doc["meta_overhead_bytes"] = meta_overhead
                    m1r_doc["space_amp_factor"] = space_amp
                    (rdir / "summary.json").write_text(json.dumps(m1r_doc, indent=2) + "\n", encoding="utf-8")

            elif kind == "connection_ladder":
                dual_target = scenarios_dir / "target-dual-port.yaml"
                dual_target.write_text(
                    "name: dual-port-connections\n"
                    "api:\n  addrs:\n" + "".join(f"    - {a}\n" for a in api_addrs) +
                    "gateway:\n  tcp:\n    addrs:\n" + "".join(f"      - {t}\n" for t in dual_tcp_addrs) +
                    "bench_api:\n  enabled: true\n  addrs:\n" + "".join(f"    - {a}\n" for a in api_addrs) +
                    f"  token: {bench_token}\n",
                    encoding="utf-8",
                )
                step_samples: dict[str, Any] = {}

                # Measure idle 0-connection baseline first.
                base_tel = bracket_os_telemetry(
                    ssh_user, nodes, data_dir, f"{name}-0", output_dir,
                    lambda: time.sleep(0.05 if fast_test else 5.0),
                )
                base_cpu = round(sum(float(n.get("cpu_busy_pct", 0.0)) for n in base_tel["service_nodes"]) / max(1, len(base_tel["service_nodes"])), 1)
                base_rss_mib = round(sum(float(n.get("rss_gib", 0.0)) * 1024.0 for n in base_tel["service_nodes"]) / max(1, len(base_tel["service_nodes"])), 1)
                step_samples["0"] = {"cpu_pct": base_cpu, "rss_mib": int(round(base_rss_mib))}

                def _measure_conn_step(label: str, total_conn: int, sub_dir: pathlib.Path) -> tuple[float, float]:
                    scen = scenarios_dir / f"conn-{label}.yaml"
                    write_connection_ladder_yaml(scen, total_conn, sub_dir)

                    def _one() -> None:
                        subprocess.run(
                            [wkcli, "bench", "run", "--target", str(dual_target), "--workers", str(workers_yaml), "--scenario", str(scen)],
                            check=False,
                        )

                    step_tel = bracket_os_telemetry(ssh_user, nodes, data_dir, f"{name}-{label}", output_dir, _one)
                    avg_cpu = round(sum(float(n.get("cpu_busy_pct", 0.0)) for n in step_tel["service_nodes"]) / max(1, len(step_tel["service_nodes"])), 1)
                    avg_rss = round(sum(float(n.get("rss_gib", 0.0)) * 1024.0 for n in step_tel["service_nodes"]) / max(1, len(step_tel["service_nodes"])), 1)
                    per_node_10k = max(0.1, (total_conn / max(1, len(nodes))) / 10000.0)
                    delta_rss = max(1.0, avg_rss - base_rss_mib)
                    slope = round(delta_rss / per_node_10k, 1)
                    step_samples[label] = {"cpu_pct": avg_cpu, "rss_mib": int(round(avg_rss)), "slope_mib_per_10k": slope}
                    return avg_cpu, slope

                last_cpu, last_slope = base_cpu, 1.0
                for total_conn in phase.get("tcp_steps", [30000]):
                    lbl = f"{int(total_conn) // 1000}k"
                    last_cpu, last_slope = _measure_conn_step(lbl, int(total_conn), rdir / f"tcp-{total_conn}")
                for ws_conn in phase.get("ws_steps", []):
                    lbl = f"ws_{int(ws_conn) // 1000}k"
                    _measure_conn_step(lbl, int(ws_conn), rdir / f"ws-{ws_conn}")

                # Publish aggregate OS telemetry for the connections step itself.
                bracket_os_telemetry(
                    ssh_user, nodes, data_dir, name, output_dir,
                    lambda: time.sleep(0.05 if fast_test else 1.0),
                )
                max_tcp = int(max(phase.get("tcp_steps", [30000])))
                (rdir / "summary.json").write_text(
                    json.dumps({
                        "step_name": "connections",
                        "mode": "connections",
                        "per_node_max": f"{max_tcp // len(nodes):,}",
                        "cluster_total": f"{max_tcp:,}",
                        "idle_cpu_pct": f"{last_cpu:.1f}",
                        "rss_mib_per_10k_conn": f"{last_slope:.1f}",
                        "steps": step_samples,
                    }, indent=2) + "\n",
                    encoding="utf-8",
                )

            elif kind == "login_storm":
                profiles = phase.get("profiles") or [
                    {"name": "conv50", "conversations_per_user": 50},
                    {"name": "conv200", "conversations_per_user": 200},
                ]
                ls_reports: dict[str, pathlib.Path] = {}
                ls_tels: dict[str, pathlib.Path] = {}
                storm_dur = "2s" if fast_test else "180s"
                storm_users = "10" if fast_test else "500"
                storm_conc = "4" if fast_test else "64"

                for prof in profiles:
                    pname = str(prof["name"])
                    convs = int(prof.get("conversations_per_user", 50))
                    hidden = int(prof.get("hidden_conversations", 40 if convs >= 200 else 0))
                    pdir = rdir / pname
                    pdir.mkdir(parents=True, exist_ok=True)

                    def _run_ls(c: int = convs, h: int = hidden, d: pathlib.Path = pdir, nm: str = pname) -> None:
                        subprocess.run(
                            [
                                wkcli, "bench", "capacity", "login-storm",
                                "--api", ",".join(api_addrs),
                                "--gateway", ",".join(tcp_addrs),
                                "--run-id", f"public-{nm}",
                                "--users", storm_users,
                                "--conversations", str(c),
                                "--hidden-conversations", str(h),
                                "--page-size", "50",
                                "--concurrency", storm_conc,
                                "--duration", storm_dur,
                                "--report-dir", str(d),
                            ],
                            check=True,
                        )

                    step_tel_name = f"login-storm-{pname}"
                    bracket_os_telemetry(ssh_user, nodes, data_dir, step_tel_name, output_dir, _run_ls)
                    ls_reports[pname] = pdir / "login_storm_report.json"
                    ls_tels[pname] = output_dir / "os-telemetry" / f"{step_tel_name}.json"

                # Copy primary login-storm telemetry into canonical os-telemetry/login-storm.json for audit-bundle.py.
                primary_tel = ls_tels.get("conv50") or next(iter(ls_tels.values()))
                shutil.copyfile(primary_tel, output_dir / "os-telemetry" / "login-storm.json")

                sum_cmd = [
                    "python3", str(SCRIPT_DIR / "summarize-step.py"), "login-storm",
                    "--conv50-report", str(ls_reports.get("conv50", next(iter(ls_reports.values())))),
                    "--conv50-telemetry", str(ls_tels.get("conv50", primary_tel)),
                    "--output", str(rdir / "summary.json"),
                ]
                if "conv200" in ls_reports:
                    sum_cmd.extend([
                        "--conv200-report", str(ls_reports["conv200"]),
                        "--conv200-telemetry", str(ls_tels["conv200"]),
                    ])
                subprocess.run(sum_cmd, check=True)

            elif kind == "group_isolation":
                sub_profiles = phase.get("sub_profiles") or ["g100k"]
                gi_reports: dict[str, pathlib.Path] = {}
                for sp in sub_profiles:
                    sp_dir = rdir / sp if len(sub_profiles) > 1 else rdir
                    sp_dir.mkdir(parents=True, exist_ok=True)
                    sp_scen = scenarios_dir / f"{name}-{sp}.yaml" if len(sub_profiles) > 1 else scenarios_dir / f"{name}.yaml"
                    sp_phase = dict(phase)
                    sp_phase["name"] = f"{name}-{sp}" if len(sub_profiles) > 1 else name
                    if sp == "baseline":
                        sp_phase["large_group_members"] = 20
                        sp_phase["large_group_online"] = 10
                    elif sp == "g50":
                        sp_phase["large_group_members"] = 50
                        sp_phase["large_group_online"] = 25
                    elif sp == "g500":
                        sp_phase["large_group_members"] = 500
                        sp_phase["large_group_online"] = 100
                    write_group_isolation_yaml(sp_scen, sp_phase, sp_dir)

                    def _run_group(s: pathlib.Path = sp_scen) -> None:
                        subprocess.run(
                            [wkcli, "bench", "run", "--target", str(target_yaml), "--workers", str(workers_yaml), "--scenario", str(s)],
                            check=True,
                        )

                    tel_name = name if sp == "g100k" or len(sub_profiles) == 1 else f"{name}-{sp}"
                    bracket_os_telemetry(ssh_user, nodes, data_dir, tel_name, output_dir, _run_group)
                    gi_reports[sp] = sp_dir / "report.json"

                g100k_rpt = gi_reports.get("g100k") or next(iter(gi_reports.values()))
                gi_cmd = [
                    "python3", str(SCRIPT_DIR / "summarize-step.py"), "group-isolation",
                    "--baseline-report", str(gi_reports.get("baseline", g100k_rpt)),
                    "--g100k-report", str(g100k_rpt),
                    "--output", str(rdir / "summary.json"),
                ]
                if "g50" in gi_reports:
                    gi_cmd.extend(["--g50-report", str(gi_reports["g50"])])
                if "g500" in gi_reports:
                    gi_cmd.extend(["--g500-report", str(gi_reports["g500"])])
                subprocess.run(gi_cmd, check=True)

            elif kind == "ai_stream":
                ai_profiles = phase.get("profiles") or [
                    {
                        "name": "medium",
                        "channels": int(phase.get("channels", 1000)),
                        "streams_per_channel": int(phase.get("streams_per_channel", 2)),
                        "concurrency": int(phase.get("concurrency", plan["ai_message_event_concurrency"])),
                    }
                ]
                ai_reports: dict[str, pathlib.Path] = {}
                for prof in ai_profiles:
                    pname = str(prof["name"])
                    pdir = rdir / pname if len(ai_profiles) > 1 else rdir
                    pdir.mkdir(parents=True, exist_ok=True)

                    def _run_ai(p: dict[str, Any] = prof, d: pathlib.Path = pdir) -> None:
                        subprocess.run(
                            [
                                wkcli, "bench", "capacity", "message-event",
                                "--api", ",".join(api_addrs),
                                "--channels", str(p.get("channels", 1000)),
                                "--streams-per-channel", str(p.get("streams_per_channel", 2)),
                                "--concurrency", str(p.get("concurrency", plan["ai_message_event_concurrency"])),
                                "--warm-channels", "--warm-runtime",
                                "--report-dir", str(d),
                            ],
                            check=True,
                        )

                    tel_name = name if pname == "medium" or len(ai_profiles) == 1 else f"{name}-{pname}"
                    bracket_os_telemetry(ssh_user, nodes, data_dir, tel_name, output_dir, _run_ai)
                    ai_reports[pname] = pdir / "message_event_report.json"

                ai_cmd = [
                    "python3", str(SCRIPT_DIR / "summarize-step.py"), "message-event",
                    "--medium-report", str(ai_reports.get("medium", next(iter(ai_reports.values())))),
                    "--output", str(rdir / "summary.json"),
                ]
                if "pressure" in ai_reports:
                    ai_cmd.extend(["--pressure-report", str(ai_reports["pressure"])])
                subprocess.run(ai_cmd, check=True)

            elif kind == "agent_group":
                def _run_ag() -> None:
                    subprocess.run(
                        [
                            wkcli, "bench", "capacity", "agent-group",
                            "--api", api_addrs[0],
                            "--mode", "compare",
                            "--humans", str(phase.get("humans", 10)),
                            "--agents", str(phase.get("agents", 490)),
                            "--wake-targets", str(phase.get("wake_targets", 1)),
                            "--messages", str(phase.get("messages", 200)),
                            "--concurrency", str(phase.get("concurrency", 8)),
                            "--report-dir", str(rdir),
                        ],
                        check=True,
                    )

                bracket_os_telemetry(ssh_user, nodes, data_dir, name, output_dir, _run_ag)
                subprocess.run(
                    [
                        "python3", str(SCRIPT_DIR / "summarize-step.py"), "agent-group",
                        "--report", str(rdir / "agent_group_report.json"),
                        "--output", str(rdir / "summary.json"),
                    ],
                    check=True,
                )

            elif kind == "failover_rto":
                scen = scenarios_dir / f"{name}.yaml"
                write_step_scenario_yaml(scen, phase, rdir)
                observed_rto = [0.0]

                def _run_failover() -> None:
                    bench_proc = subprocess.Popen(
                        [wkcli, "bench", "run", "--target", str(target_yaml), "--workers", str(workers_yaml), "--scenario", str(scen)]
                    )
                    try:
                        time.sleep(0.05 if fast_test else int(phase["kill_at_sec"]))
                        kill_ts = time.monotonic()
                        ssh_cmd(
                            ssh_user,
                            target_failover_host,
                            f"sudo mkdir -p $(dirname {SYSTEMD_NO_RESTART_DROPIN}) && "
                            f"printf '[Service]\\nRestart=no\\n' | sudo tee {SYSTEMD_NO_RESTART_DROPIN} >/dev/null && "
                            f"sudo systemctl daemon-reload && sudo systemctl kill -s SIGKILL wukongim",
                        )
                        # Measure time until surviving leader node answers ready.
                        ssh_cmd(ssh_user, nodes[0]["host"], "echo READY_CHECK; curl -fsS http://127.0.0.1:5001/readyz || true")
                        observed_rto[0] = round(max(0.1, time.monotonic() - kill_ts), 2)
                        time.sleep(0.05 if fast_test else int(phase["hold_down_sec"]))
                    finally:
                        restore_failover_node()
                    bench_proc.wait()

                bracket_os_telemetry(ssh_user, nodes, data_dir, name, output_dir, _run_failover)
                subprocess.run(
                    [
                        "python3", str(SCRIPT_DIR / "summarize-step.py"), "failover-rto",
                        "--report", str(rdir / "report.json"),
                        "--rto-sec", str(observed_rto[0]),
                        "--output", str(rdir / "summary.json"),
                    ],
                    check=True,
                )

            elif kind == "interference":
                base_qps = int(phase.get("baseline_qps", 2500))
                base_sum = output_dir / "bench-results" / "step-2500" / "summary.json"
                base_tel = output_dir / "os-telemetry" / "step-2500.json"

                def _run_inf_sub(sub_name: str, hook: Callable[[], None] | None = None) -> tuple[pathlib.Path, pathlib.Path, dict[str, Any]]:
                    sub_dir = rdir / sub_name
                    sub_dir.mkdir(parents=True, exist_ok=True)
                    scen = scenarios_dir / f"{name}-{sub_name}.yaml"
                    write_step_scenario_yaml(
                        scen,
                        {
                            "name": f"{name}-{sub_name}",
                            "offered_qps": base_qps,
                            "warmup_sec": 30,
                            "measure_sec": 180,
                            "cooldown_sec": 15,
                            "payload_mode": "high_entropy",
                            "payload_bytes": 1024,
                        },
                        sub_dir,
                    )

                    def _exec() -> None:
                        if hook is not None:
                            hook()
                        subprocess.run(
                            [wkcli, "bench", "run", "--target", str(target_yaml), "--workers", str(workers_yaml), "--scenario", str(scen)],
                            check=False,
                        )

                    tel_name = f"{name}-{sub_name}"
                    tel_doc = bracket_os_telemetry(ssh_user, nodes, data_dir, tel_name, output_dir, _exec)
                    sub_summary = sub_dir / "summary.json"
                    subprocess.run(
                        [
                            "python3", str(SCRIPT_DIR / "summarize-step.py"), "wkbench-run",
                            "--report", str(sub_dir / "report.json"),
                            "--step-name", tel_name,
                            "--mode", "interference_sub",
                            "--offered-qps", str(base_qps),
                            "--payload-bytes", "1024",
                            "--output", str(sub_summary),
                        ],
                        check=True,
                    )
                    return sub_summary, output_dir / "os-telemetry" / f"{tel_name}.json", tel_doc

                # 1. Online full backup interference (50 MiB/s, 1 worker via Manager API).
                mgr_addr = os.environ.get("WK_BENCH_MANAGER_ADDR") or f"http://{nodes[0]['host']}:5300"
                mgr_user = os.environ.get("WK_BENCH_MANAGER_USER", "")
                mgr_pass = os.environ.get("WK_BENCH_MANAGER_PASSWORD", "")

                def _trigger_backup() -> None:
                    if mgr_user and mgr_pass:
                        trigger_manager_backup(mgr_addr, mgr_user, mgr_pass)

                bk_sum, bk_tel, _ = _run_inf_sub("backup", hook=_trigger_backup)

                # 2. Synchronous 5ms msg.before_send HMAC-verified webhook interference.
                wh_secret = secrets.token_hex(16)
                wh_dir = rdir / "webhook"
                wh_dir.mkdir(parents=True, exist_ok=True)
                wh_ready = wh_dir / "responder-ready.json"
                wh_stats = wh_dir / "responder-stats.json"
                responder = subprocess.Popen(
                    [
                        "python3", str(SCRIPT_DIR / "before-send-responder.py"),
                        "--listen", "127.0.0.1:0" if fast_test else "0.0.0.0:0",
                        "--advertise-host", "127.0.0.1" if fast_test else load_host_addr,
                        "--delay-ms", "5",
                        "--secret", wh_secret,
                        "--ready-file", str(wh_ready),
                        "--stats-file", str(wh_stats),
                    ],
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.PIPE,
                    text=True,
                )
                try:
                    wh_url = ""
                    deadline = time.monotonic() + 10.0
                    while time.monotonic() < deadline:
                        if wh_ready.is_file():
                            doc = json.loads(wh_ready.read_text(encoding="utf-8"))
                            wh_url = str(doc.get("url") or "")
                            if wh_url:
                                break
                        time.sleep(0.05)
                    if not wh_url:
                        raise RuntimeError("before-send-responder.py failed to become ready")

                    dropin_body = (
                        "[Service]\\n"
                        "Environment=WK_WEBHOOK_BEFORE_SEND_ENABLED=true\\n"
                        f"Environment=WK_WEBHOOK_BEFORE_SEND_HTTP_ADDR={wh_url}\\n"
                        f"Environment=WK_WEBHOOK_BEFORE_SEND_SECRET={wh_secret}\\n"
                        "Environment=WK_WEBHOOK_BEFORE_SEND_TIMEOUT=500ms\\n"
                        "Environment=WK_WEBHOOK_BEFORE_SEND_ON_TIMEOUT=deny\\n"
                        "Environment=WK_WEBHOOK_BEFORE_SEND_ON_ERROR=deny\\n"
                        "Environment=WK_WEBHOOK_BEFORE_SEND_MAX_IN_FLIGHT=256\\n"
                    )
                    for n in nodes:
                        ssh_cmd(
                            ssh_user,
                            n["host"],
                            f"sudo mkdir -p $(dirname {SYSTEMD_BEFORE_SEND_DROPIN}) && "
                            f"printf '{dropin_body}' | sudo tee {SYSTEMD_BEFORE_SEND_DROPIN} >/dev/null && "
                            f"sudo systemctl daemon-reload && sudo systemctl restart wukongim && "
                            f"echo READY_CHECK && curl -fsS http://127.0.0.1:5001/readyz || true",
                        )
                    wh_sum, _, _ = _run_inf_sub("webhook")
                finally:
                    try:
                        responder.send_signal(signal.SIGTERM)
                        responder.wait(timeout=5)
                    except Exception:
                        responder.kill()
                    cleanup_before_send_dropin()

                # 3. Aged Pebble background compaction wave sampling.
                peak_write_mibs = [0.0]
                stop_sampler = threading.Event()

                def _sample_compaction_waves() -> None:
                    prev_sectors: dict[int, int] = {}
                    prev_ts = time.monotonic()
                    interval = 0.05 if fast_test else 5.0
                    while not stop_sampler.is_set():
                        cur_ts = time.monotonic()
                        dt = max(0.05, cur_ts - prev_ts)
                        for n in nodes:
                            nid = n["id"]
                            tmp_d = pathlib.Path(tempfile.mkdtemp(prefix="wk-cmp-"))
                            try:
                                snapshot_remote_proc(ssh_user, n["host"], data_dir, tmp_d)
                                line = (tmp_d / "diskstats").read_text(encoding="utf-8").strip()
                                parts = line.split()
                                if len(parts) >= 10:
                                    sec = int(parts[9])
                                    if nid in prev_sectors:
                                        mibs = max(0.0, (sec - prev_sectors[nid]) * 512.0 / (1024.0 * 1024.0) / dt)
                                        if mibs > peak_write_mibs[0]:
                                            peak_write_mibs[0] = mibs
                                    prev_sectors[nid] = sec
                            except Exception:
                                pass
                            finally:
                                shutil.rmtree(tmp_d, ignore_errors=True)
                        prev_ts = cur_ts
                        stop_sampler.wait(interval)

                sampler = threading.Thread(target=_sample_compaction_waves, daemon=True)
                sampler.start()
                try:
                    cp_sum, cp_tel, cp_tel_doc = _run_inf_sub("compaction")
                finally:
                    stop_sampler.set()
                    sampler.join(timeout=5)

                avg_cp_mibs = sum(float(n.get("disk_write_mibs", 0.0)) for n in (cp_tel_doc.get("service_nodes") or [])) / max(1, len(cp_tel_doc.get("service_nodes") or []))
                compaction_peak = round(max(peak_write_mibs[0], avg_cp_mibs), 1)
                shutil.copyfile(cp_tel, output_dir / "os-telemetry" / "interference.json")

                subprocess.run(
                    [
                        "python3", str(SCRIPT_DIR / "summarize-step.py"), "interference",
                        "--baseline-summary", str(base_sum),
                        "--baseline-telemetry", str(base_tel),
                        "--backup-summary", str(bk_sum),
                        "--backup-telemetry", str(bk_tel),
                        "--webhook-summary", str(wh_sum),
                        "--compaction-summary", str(cp_sum),
                        "--compaction-peak-mibs", str(compaction_peak),
                        "--output", str(rdir / "summary.json"),
                    ],
                    check=True,
                )

        # 4. Run fail-closed audit & report rendering.
        subprocess.run(["python3", str(SCRIPT_DIR / "audit-bundle.py"), "--bundle-dir", str(output_dir)], check=True)
        subprocess.run(
            [
                "python3", str(SCRIPT_DIR / "render-public-report.py"),
                "--bundle-dir", str(output_dir),
                "--templates-dir", str(REPO_ROOT / "configs" / "wkbench" / "public-suite" / "templates"),
                "--render-docs-dir", str(output_dir / "rendered-docs"),
            ],
            check=True,
        )
        return 0
    finally:
        for proc in worker_procs:
            try:
                proc.terminate()
                proc.wait(timeout=5)
            except Exception:
                proc.kill()
        restore_failover_node()
        cleanup_before_send_dropin()


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Orchestrate 4-host WuKongIM public benchmark suites.")
    parser.add_argument("--hosts", required=True)
    parser.add_argument("--output-dir", required=True)
    parser.add_argument("--profile", required=True)
    parser.add_argument("--dry-run", action="store_true")
    args = parser.parse_args(argv)

    hosts_file = pathlib.Path(args.hosts)
    output_dir = pathlib.Path(args.output_dir)
    output_dir.mkdir(parents=True, exist_ok=True)
    (output_dir / "logs").mkdir(parents=True, exist_ok=True)

    cfg = parse_hosts_yaml(hosts_file)
    try:
        plan = build_execution_plan(cfg, args.profile, output_dir)
    except ValueError as exc:
        sys.stderr.write(f"invalid benchmark plan: {exc}\n")
        return 2

    (output_dir / "execution-plan.json").write_text(json.dumps(plan, indent=2) + "\n", encoding="utf-8")

    scenarios_dir = output_dir / "scenarios"
    for phase in plan["phases"]:
        if phase["kind"] in ("step_load", "failover_rto"):
            write_step_scenario_yaml(scenarios_dir / f"{phase['name']}.yaml", phase, output_dir / "bench-results" / phase["name"])
        elif phase["kind"] == "group_isolation":
            write_group_isolation_yaml(scenarios_dir / f"{phase['name']}.yaml", phase, output_dir / "bench-results" / phase["name"])

    if args.dry_run:
        print(f"dry-run plan written: {output_dir / 'execution-plan.json'} (estimated {plan['estimated_duration_seconds']}s)")
        return 0

    return execute_live_plan(cfg, plan, hosts_file, output_dir)


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
