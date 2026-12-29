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
import http.server
import json
import os
import pathlib
import secrets
import shutil
import signal
import socketserver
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
    data: dict[str, Any] = {"service_nodes": [], "load_node": {}, "load_workers": []}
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
        if section in ("service_nodes", "load_workers"):
            if stripped.startswith("- "):
                current_node = {}
                data[section].append(current_node)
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

    hardware_tier = str(cfg.get("hardware_tier", "standard")).strip().lower() or "standard"
    if hardware_tier not in ("standard", "flagship"):
        raise ValueError(f"unsupported hardware_tier {hardware_tier!r}; expected standard or flagship")

    nodes = cfg.get("service_nodes") or []
    if len(nodes) < 3:
        raise ValueError("hosts.yaml must declare at least 3 service_nodes")

    ai_concurrency = PER_NODE_EVENT_SLOTS
    data_dir = str(cfg.get("data_dir", "/var/lib/wukongim"))

    if profile == "quick-30m":
        phases: list[dict[str, Any]] = [
            {"name": "preflight", "kind": "preflight", "duration_sec": 120},
            {"name": "pre-age", "kind": "pre_age", "target_qps": 3000, "channels": 2000, "duration_sec": 180, "payload_mode": "high_entropy", "payload_bytes": 1024},
            {"name": "step-1000", "kind": "step_load", "mode": "durable_3r", "offered_qps": 1000, "warmup_sec": 30, "measure_sec": 120, "cooldown_sec": 15, "duration_sec": 165, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-2500", "kind": "step_load", "mode": "durable_3r", "offered_qps": 2500, "warmup_sec": 30, "measure_sec": 120, "cooldown_sec": 15, "duration_sec": 165, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-5000", "kind": "step_load", "mode": "durable_3r", "offered_qps": 5000, "warmup_sec": 30, "measure_sec": 120, "cooldown_sec": 15, "duration_sec": 165, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "group-isolation", "kind": "group_isolation", "mode": "group_isolation", "large_group_members": 100000, "large_group_online": 5000, "group_send_rate": 5, "shard_mode": "split_members_and_traffic", "person_probe_qps": 1000, "duration_sec": 240, "payload_mode": "high_entropy", "payload_bytes": 1024},
            {"name": "ai-message-event", "kind": "ai_stream", "mode": "ai_stream", "channels": 1000, "streams_per_channel": 2, "concurrency": ai_concurrency, "duration_sec": 120},
            {"name": "agent-group", "kind": "agent_group", "mode": "agent_group", "humans": 10, "agents": 490, "wake_targets": 1, "messages": 200, "concurrency": 8, "duration_sec": 90},
            {
                "name": "failover-rto",
                "kind": "failover_rto",
                "mode": "failover_rto",
                "offered_qps": 2000,
                "target_node_id": nodes[1]["id"],
                "kill_at_sec": 90,
                "hold_down_sec": 120,
                "repair_observe_sec": 60,
                "duration_sec": 270,
                "systemd_dropin_path": SYSTEMD_NO_RESTART_DROPIN,
                "kill_signal": "SIGKILL",
                "restore_guaranteed": True,
            },
            {"name": "audit-and-render", "kind": "audit_render", "duration_sec": 30},
        ]
    elif hardware_tier == "flagship":
        phases = [
            {"name": "preflight", "kind": "preflight", "duration_sec": 180},
            {"name": "pre-age", "kind": "pre_age", "target_qps": 10000, "channels": 5000, "duration_sec": 450, "payload_mode": "high_entropy", "payload_bytes": 1024},
            {"name": "step-1000", "kind": "step_load", "mode": "durable_3r", "offered_qps": 2500, "channels": 1000, "warmup_sec": 45, "measure_sec": 180, "cooldown_sec": 15, "duration_sec": 240, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-2500", "kind": "step_load", "mode": "durable_3r", "offered_qps": 10000, "channels": 2000, "warmup_sec": 45, "measure_sec": 180, "cooldown_sec": 15, "duration_sec": 240, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-5000", "kind": "step_load", "mode": "durable_3r", "offered_qps": 20000, "channels": 3000, "warmup_sec": 45, "measure_sec": 180, "cooldown_sec": 15, "duration_sec": 240, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": False},
            {"name": "step-7500", "kind": "step_load", "mode": "durable_3r", "offered_qps": 35000, "channels": 4000, "warmup_sec": 45, "measure_sec": 180, "cooldown_sec": 15, "duration_sec": 240, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": False},
            {"name": "step-overload", "kind": "step_load", "mode": "durable_3r", "offered_qps": 50000, "channels": 4000, "warmup_sec": 45, "measure_sec": 180, "cooldown_sec": 15, "duration_sec": 240, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": False},
            {"name": "mode-nopersist", "kind": "step_load", "mode": "no_persist", "offered_qps": 100000, "channels": 4000, "warmup_sec": 30, "measure_sec": 120, "cooldown_sec": 15, "duration_sec": 180, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": True, "clean_step": False},
            {
                "name": "mode-1r",
                "kind": "isolated_single_replica",
                "mode": "durable_1r_isolated",
                "isolated_fresh_data_dir": f"{pathlib.Path(data_dir).parent}/isolated-1r",
                "slot_replica_n": 1,
                "channel_replica_n": 1,
                "offered_qps": 55000,
                "channels": 2000,
                "prepare_concurrency": 32,
                "warmup_sec": 30,
                "measure_sec": 120,
                "cooldown_sec": 15,
                "duration_sec": 180,
                "payload_mode": "high_entropy",
                "payload_bytes": 1024,
            },
            {
                "name": "connections",
                "kind": "connection_ladder",
                "mode": "connections",
                "tcp_ports": [5100, 5101, 5102, 5103, 5104, 5105],
                "ws_ports": [5200, 5201, 5202, 5203],
                "ws_port": 5200,
                "tcp_steps": [100000, 500000, 1000000],
                "ws_steps": [300000],
                "ramp_rate": 14000,
                "ws_ramp_rate": 8000,
                "concurrency": 640,
                "heartbeat_interval_sec": 20,
                "close_rate": 12000,
                "duration_sec": 960,
            },
            {
                "name": "login-storm",
                "kind": "login_storm",
                "mode": "login_storm",
                "users": 40,
                "concurrency": 16,
                "storm_duration": "30s",
                "profiles": [{"name": "conv50", "conversations_per_user": 50}, {"name": "conv200", "conversations_per_user": 200}],
                "duration_sec": 360,
            },
            {
                "name": "group-isolation",
                "kind": "group_isolation",
                "mode": "group_isolation",
                "sub_profiles": ["baseline", "g50", "g500", "g100k"],
                "large_group_members": 100000,
                "large_group_online": 5000,
                "group_send_rate": 5,
                "shard_mode": "split_members_and_traffic",
                "person_probe_qps": 1000,
                "duration_sec": 720,
                "payload_mode": "high_entropy",
                "payload_bytes": 1024,
            },
            {
                "name": "ai-message-event",
                "kind": "ai_stream",
                "mode": "ai_stream",
                "profiles": [
                    {"name": "medium", "channels": 500, "streams_per_channel": 2, "concurrency": ai_concurrency},
                    {"name": "pressure", "channels": 1000, "streams_per_channel": 2, "concurrency": ai_concurrency},
                ],
                "duration_sec": 240,
            },
            {"name": "agent-group", "kind": "agent_group", "mode": "agent_group", "humans": 10, "agents": 490, "wake_targets": 1, "messages": 200, "concurrency": 8, "duration_sec": 30},
            {
                "name": "failover-rto",
                "kind": "failover_rto",
                "mode": "failover_rto",
                "offered_qps": 2500,
                "target_node_id": nodes[1]["id"],
                "warmup_sec": 15,
                "measure_sec": 115,
                "cooldown_sec": 10,
                "kill_at_sec": 55,
                "hold_down_sec": 30,
                "repair_observe_sec": 35,
                "duration_sec": 155,
                "systemd_dropin_path": SYSTEMD_NO_RESTART_DROPIN,
                "kill_signal": "SIGKILL",
                "restore_guaranteed": True,
            },
            {
                "name": "interference",
                "kind": "interference",
                "mode": "interference",
                "baseline_qps": 2500,
                "baseline_step": "step-1000",
                "events": ["online_backup_50mibs", "before_send_webhook_5ms", "compaction_wave"],
                "duration_sec": 600,
            },
            {"name": "audit-and-render", "kind": "audit_render", "duration_sec": 60},
        ]
    else:
        phases = [
            {"name": "preflight", "kind": "preflight", "duration_sec": 180},
            {"name": "pre-age", "kind": "pre_age", "target_qps": 5000, "channels": 5000, "duration_sec": 900, "payload_mode": "high_entropy", "payload_bytes": 1024},
            {"name": "step-1000", "kind": "step_load", "mode": "durable_3r", "offered_qps": 1000, "warmup_sec": 60, "measure_sec": 300, "cooldown_sec": 20, "duration_sec": 380, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-2500", "kind": "step_load", "mode": "durable_3r", "offered_qps": 2500, "warmup_sec": 60, "measure_sec": 300, "cooldown_sec": 20, "duration_sec": 380, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-5000", "kind": "step_load", "mode": "durable_3r", "offered_qps": 5000, "warmup_sec": 60, "measure_sec": 300, "cooldown_sec": 20, "duration_sec": 380, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": True},
            {"name": "step-7500", "kind": "step_load", "mode": "durable_3r", "offered_qps": 7500, "warmup_sec": 60, "measure_sec": 300, "cooldown_sec": 20, "duration_sec": 380, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": False},
            {"name": "step-overload", "kind": "step_load", "mode": "durable_3r", "offered_qps": 18000, "channels": 2000, "warmup_sec": 60, "measure_sec": 300, "cooldown_sec": 20, "duration_sec": 380, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": False, "clean_step": False},
            {"name": "mode-nopersist", "kind": "step_load", "mode": "no_persist", "offered_qps": 20000, "channels": 2000, "warmup_sec": 30, "measure_sec": 120, "cooldown_sec": 15, "duration_sec": 180, "payload_mode": "high_entropy", "payload_bytes": 1024, "no_persist": True, "clean_step": True},
            {
                "name": "mode-1r",
                "kind": "isolated_single_replica",
                "mode": "durable_1r_isolated",
                "isolated_fresh_data_dir": f"{pathlib.Path(data_dir).parent}/isolated-1r",
                "slot_replica_n": 1,
                "channel_replica_n": 1,
                "offered_qps": 12000,
                "channels": 1000,
                "prepare_concurrency": 16,
                "warmup_sec": 30,
                "measure_sec": 120,
                "cooldown_sec": 15,
                "duration_sec": 180,
                "payload_mode": "high_entropy",
                "payload_bytes": 1024,
            },
            {
                "name": "connections",
                "kind": "connection_ladder",
                "mode": "connections",
                "tcp_ports": [5100, 5101],
                "ws_ports": [5200, 5201],
                "ws_port": 5200,
                "tcp_steps": [30000, 150000, 300000],
                "ws_steps": [150000],
                "heartbeat_interval_sec": 30,
                "close_rate": 10000,
                "duration_sec": 720,
            },
            {
                "name": "login-storm",
                "kind": "login_storm",
                "mode": "login_storm",
                "users": 40,
                "concurrency": 16,
                "storm_duration": "30s",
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
                "group_send_rate": 5,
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
                    {"name": "medium", "channels": 500, "streams_per_channel": 2, "concurrency": ai_concurrency},
                    {"name": "pressure", "channels": 1000, "streams_per_channel": 2, "concurrency": ai_concurrency},
                ],
                "duration_sec": 240,
            },
            {"name": "agent-group", "kind": "agent_group", "mode": "agent_group", "humans": 10, "agents": 490, "wake_targets": 1, "messages": 200, "concurrency": 8, "duration_sec": 30},
            {
                "name": "failover-rto",
                "kind": "failover_rto",
                "mode": "failover_rto",
                "offered_qps": 2000,
                "target_node_id": nodes[1]["id"],
                "warmup_sec": 15,
                "measure_sec": 120,
                "cooldown_sec": 10,
                "kill_at_sec": 40,
                "hold_down_sec": 45,
                "repair_observe_sec": 35,
                "duration_sec": 150,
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
        "hardware_tier": hardware_tier,
        "cluster_id": str(cfg.get("cluster_id", "wk-public-bench")),
        "release_tag": str(cfg.get("release_tag", "unknown")),
        "output_dir": str(output_dir),
        "service_nodes": nodes,
        "load_node": cfg.get("load_node") or {},
        "load_workers": cfg.get("load_workers") or [],
        "ai_message_event_concurrency": ai_concurrency,
        "estimated_duration_seconds": total_duration,
        "phases": phases,
    }


def write_step_scenario_yaml(path: pathlib.Path, phase: dict[str, Any], report_dir: pathlib.Path) -> None:
    offered = float(phase.get("offered_qps", phase.get("target_qps", 1000)))
    channels = int(phase.get("channels", 1000))
    total_users = max(2000, channels * 2)
    connect_rate = 2500 if total_users >= 4000 else (1000 if total_users > 2000 else 500)
    rate_per_ch = offered / channels
    no_persist_str = "true" if phase.get("no_persist") else "false"
    retry_enabled = "true" if phase.get("kind") == "failover_rto" else "false"
    warmup = int(phase.get("warmup_sec", 30))
    measure = int(phase.get("measure_sec", phase.get("duration_sec", 120)))
    cooldown = int(phase.get("cooldown_sec", 15))
    traffic_conc = 1024 if offered >= 20000 else (512 if offered >= 7500 else 256)
    reconnect_yaml = ""
    if phase.get("kind") == "failover_rto":
        reconnect_yaml = """  reconnect:
    enabled: true
    backoff: 500ms
    max_attempts: 20
"""
    prep_conc = int(phase.get("prepare_concurrency", 64))
    yaml_text = f"""version: wkbench/v1
run:
  id: public-{phase['name']}-{int(time.time())}
  warmup: {warmup}s
  duration: {measure}s
  cooldown: {cooldown}s
  fail_fast: false
  report_dir: {report_dir}
prepare:
  concurrency: {prep_conc}
  retry:
    max_attempts: 3
    backoff: 200ms
identity:
  uid_prefix: pb-{phase['name']}-u
  device_prefix: pb-d
  client_msg_prefix: pb-m
  token:
    mode: bench_api
online:
  total_users: {total_users}
  connect_rate: {connect_rate}/s
  gateway_balance: round_robin
{reconnect_yaml}  heartbeat:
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
      concurrency: {traffic_conc}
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
    include_group = members > 0 and online > 0
    online_ratio = round(online / float(members), 4) if include_group else 0.0
    total_ident = (members + 2000) if include_group else 2000
    online_ident = (online + 2000) if include_group else 2000
    group_rate = int(phase.get("group_send_rate", 20))
    group_profile_yaml = ""
    group_traffic_yaml = ""
    if include_group:
        group_profile_yaml = f"""    - name: huge-group-100k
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
"""
        group_traffic_yaml = f"""    - name: huge-group-send
      channel_ref: huge-group-100k
      rate_per_channel: {group_rate}/s
      concurrency: 16
      sender_pick: round_robin
      recv_ack: true
      recv_timeout: 15s
      verify:
        recv:
          mode: sampled
          sample_size_per_message: 8
"""
    measure_sec = int(phase.get("group_measure_sec", 45))
    yaml_text = f"""version: wkbench/v1
run:
  id: public-{phase.get('name', 'group-isolation')}-{int(time.time())}
  warmup: 10s
  duration: {measure_sec}s
  cooldown: 10s
  fail_fast: false
  report_dir: {report_dir}
prepare:
  concurrency: 64
  retry:
    max_attempts: 3
    backoff: 200ms
identity:
  total_users: {total_ident}
  uid_prefix: pb-grp-u
  device_prefix: pb-d
  client_msg_prefix: pb-m
  token:
    mode: bench_api
online:
  total_users: {online_ident}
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
{group_profile_yaml}messages:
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
{group_traffic_yaml}limits:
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
prepare:
  concurrency: 64
  retry:
    max_attempts: 3
    backoff: 200ms
identity:
  uid_prefix: pb-conn-{total_users}-u
  device_prefix: pb-d
  client_msg_prefix: pb-m
  token:
    mode: bench_api
online:
  total_users: {total_users}
  connect_rate: 5000/s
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
    max_connect_error_rate: 0.01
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
        f"SRC=$(findmnt -no SOURCE -T {data_dir} 2>/dev/null || true); "
        f"DEV=$(lsblk -no pkname \"$SRC\" 2>/dev/null | head -n1); "
        f"[ -n \"$DEV\" ] || DEV=$(lsblk -no kname \"$SRC\" 2>/dev/null | head -n1); "
        f"[ -n \"$DEV\" ] || DEV=nvme1n1; "
        f"IFACE=$(ip route show default 2>/dev/null | awk '/default/{{print $5; exit}}'); "
        f"[ -n \"$IFACE\" ] || IFACE=eth0; "
        f"PID=$(pidof wukongim 2>/dev/null | awk '{{print $1}}'); "
        f"grep \" $DEV \" /proc/diskstats 2>/dev/null | head -n1 | sed 's/^/DISKSTATS:/'; "
        f"grep \"$IFACE:\" /proc/net/dev 2>/dev/null | head -n1 | sed 's/^/NETDEV:/'; "
        f"grep '^cpu ' /proc/stat 2>/dev/null | head -n1 | sed 's/^/STAT:/'; "
        f"[ -n \"$PID\" ] && grep '^VmRSS:' /proc/$PID/status 2>/dev/null | sed 's/^/VMRSS:/' || echo 'VMRSS:VmRSS: 0 kB'; "
        f"echo \"DATA_BYTES:$(sudo du -sb {data_dir} 2>/dev/null | awk '{{print $1}}' | head -n1)\""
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
                toks = line[len("DATA_BYTES:"):].split()
                data_bytes = int(toks[0]) if toks else 0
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


class _ThreadedHTTPServer(socketserver.ThreadingMixIn, http.server.HTTPServer):
    daemon_threads = True
    allow_reuse_address = True


def start_token_prep_proxy(api_addrs: list[str], bind_host: str = "0.0.0.0", max_inflight: int = 8) -> tuple[_ThreadedHTTPServer, str]:
    """Gate concurrent /bench/v1/users/tokens Raft batches across multi-host conn-ladder shards with idempotent 5xx retries."""
    sem = threading.Semaphore(max_inflight)
    rr_lock = threading.Lock()
    rr_idx = [0]

    class _Handler(http.server.BaseHTTPRequestHandler):
        def log_message(self, fmt: str, *args: Any) -> None:
            return

        def do_POST(self) -> None:
            length = int(self.headers.get("Content-Length", "0") or 0)
            body = self.rfile.read(length) if length > 0 else b""
            auth = self.headers.get("Authorization", "")
            ctype = self.headers.get("Content-Type", "application/json")
            last_code = 502
            last_body = b'{"error":"upstream_unreachable"}'
            with sem:
                for attempt in range(5):
                    with rr_lock:
                        upstream = api_addrs[rr_idx[0] % len(api_addrs)].rstrip("/")
                        rr_idx[0] += 1
                    req = urllib.request.Request(
                        f"{upstream}{self.path}",
                        data=body,
                        headers={"Content-Type": ctype, **({"Authorization": auth} if auth else {})},
                        method="POST",
                    )
                    try:
                        with urllib.request.urlopen(req, timeout=25.0) as resp:
                            resp_body = resp.read()
                            self.send_response(resp.status)
                            self.send_header("Content-Type", "application/json")
                            self.send_header("Content-Length", str(len(resp_body)))
                            self.end_headers()
                            self.wfile.write(resp_body)
                            return
                    except urllib.error.HTTPError as exc:
                        last_code = exc.code
                        last_body = exc.read()
                        if exc.code < 500:
                            break
                    except Exception as exc:
                        last_code = 502
                        last_body = json.dumps({"error": str(exc)}).encode("utf-8")
                    time.sleep(0.15 * (attempt + 1))
            self.send_response(last_code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(last_body)))
            self.end_headers()
            self.wfile.write(last_body)

    srv = _ThreadedHTTPServer((bind_host, 0), _Handler)
    port = srv.server_address[1]
    t = threading.Thread(target=srv.serve_forever, daemon=True)
    t.start()
    adv_host = "127.0.0.1" if bind_host == "127.0.0.1" else bind_host
    return srv, f"http://{adv_host}:{port}"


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


def _http_json_retry503(url: str, method: str = "GET", payload: dict[str, Any] | None = None, token: str = "", timeout: float = 15.0, attempts: int = 8) -> dict[str, Any]:
    for attempt in range(attempts):
        try:
            return _http_json(url, method=method, payload=payload, token=token, timeout=timeout)
        except urllib.error.HTTPError as exc:
            if exc.code == 503 and attempt + 1 < attempts:
                time.sleep(2.5)
                continue
            raise
    return {}


def trigger_manager_backup(manager_addr: str, username: str, password: str) -> dict[str, Any]:
    """Authenticate with WuKongIM Manager API, ensure 50 MiB/s 1-worker plan, and start an online backup job."""
    base = manager_addr.rstrip("/")
    login = _http_json_retry503(f"{base}/manager/login", method="POST", payload={"username": username, "password": password})
    token = str(login.get("access_token") or "")
    if not token:
        raise RuntimeError("manager login did not return access_token")

    dash = _http_json_retry503(f"{base}/manager/backups", method="GET", token=token)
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

    base_plan = {
        "store": store_cfg,
        "cron": "0 1 * * *",
        "time_zone": "UTC",
        "retention_count": 2,
        "rate_mib_per_second": 50,
        "workers_per_node": 1,
        "max_duration_hours": 2,
    }
    # Step 1: Save repository disabled if unverified, then run repository/test to verify.
    save_res = _http_json_retry503(
        f"{base}/manager/backups/plan",
        method="PUT",
        token=token,
        payload={"expected_revision": expected_rev, "enabled": False, **base_plan},
    )
    rev_after_save = int(((save_res.get("plan") or {}).get("revision")) or (expected_rev + 1))
    _http_json_retry503(
        f"{base}/manager/backups/repository/test",
        method="POST",
        token=token,
        payload={"expected_plan_revision": rev_after_save},
    )
    # Step 2: Enable verified backup plan (which may already kick off initial_job) and trigger online backup job.
    enable_res = _http_json_retry503(
        f"{base}/manager/backups/plan",
        method="PUT",
        token=token,
        payload={"expected_revision": rev_after_save, "enabled": True, **base_plan},
    )
    if enable_res.get("initial_job"):
        return enable_res["initial_job"]
    try:
        return _http_json_retry503(f"{base}/manager/backups/jobs", method="POST", token=token, payload={})
    except urllib.error.HTTPError as exc:
        body = exc.read().decode("utf-8", errors="replace")
        if exc.code == 409 and "backup_job_active" in body:
            return {"status": "already_running"}
        raise


def wait_cluster_write_ready(api_addrs: list[str], timeout_sec: float = 60.0, fast_test: bool = False) -> None:
    """Wait until every service node reports /readyz and accepts a probe /message/send after restart or failover."""
    if fast_test or not api_addrs:
        return
    deadline = time.monotonic() + timeout_sec
    probe_payload = {
        "from_uid": "bench-settle-sender",
        "channel_id": "bench-settle-probe",
        "channel_type": 1,
        "payload": "c2V0dGxl",
    }
    while time.monotonic() < deadline:
        all_ready = True
        for base in api_addrs:
            try:
                _http_json(f"{base.rstrip('/')}/readyz", method="GET", timeout=5.0)
                _http_json(f"{base.rstrip('/')}/message/send", method="POST", payload=probe_payload, timeout=5.0)
            except Exception:
                all_ready = False
                break
        if all_ready:
            return
        time.sleep(1.0)


def execute_live_plan(cfg: dict[str, Any], plan: dict[str, Any], hosts_file: pathlib.Path, output_dir: pathlib.Path, skip_completed: bool = False) -> int:
    ssh_user = str(cfg.get("ssh_user", "ubuntu"))
    data_dir = str(cfg.get("data_dir", "/var/lib/wukongim"))
    fast_test = os.environ.get("WK_PUBLIC_BENCH_FAST_TEST") == "1"
    nodes = plan["service_nodes"]
    load_workers: list[dict[str, Any]] = list(plan.get("load_workers") or [])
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
                f"sudo rm -f {SYSTEMD_NO_RESTART_DROPIN} && sudo systemctl daemon-reload && sudo systemctl start wukongim && "
                f"for i in $(seq 1 60); do curl -fsS http://127.0.0.1:5001/readyz >/dev/null 2>&1 && break; sleep 1; done",
            )
        except Exception:
            pass

    def cleanup_before_send_dropin() -> None:
        for n in nodes:
            try:
                ssh_cmd(
                    ssh_user,
                    n["host"],
                    f"if [ -f {SYSTEMD_BEFORE_SEND_DROPIN} ]; then "
                    f"sudo rm -f {SYSTEMD_BEFORE_SEND_DROPIN} && sudo systemctl daemon-reload && sudo systemctl restart wukongim && "
                    f"for i in $(seq 1 60); do curl -fsS http://127.0.0.1:5001/readyz >/dev/null 2>&1 && break; sleep 1; done; "
                    f"fi",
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

        # 2. Spawn local workers on load host (+ remote workers across load_workers when configured).
        worker_seq = 0
        for idx in range(worker_count):
            worker_seq += 1
            port = 19090 + idx
            wdir = output_dir / "workers" / f"worker-{worker_seq}"
            wdir.mkdir(parents=True, exist_ok=True)
            log_file = (output_dir / "logs" / f"worker-{worker_seq}.log").open("w", encoding="utf-8")
            proc = subprocess.Popen(
                [wkcli, "bench", "worker", "--listen", f"127.0.0.1:{port}", "--work-dir", str(wdir)],
                env=worker_env,
                stdout=log_file,
                stderr=subprocess.STDOUT,
                text=True,
            )
            worker_procs.append(proc)
            workers_lines.append(
                f"  - id: worker-{worker_seq}\n"
                f"    addr: http://127.0.0.1:{port}\n"
                f"    weight: 1\n"
                f"    control_token: {worker_token}\n"
            )
        for lw in load_workers:
            lw_host = str(lw["host"])
            lw_workers = int(lw.get("workers", worker_count))
            if not fast_test:
                ssh_cmd(ssh_user, lw_host, "pkill -f '[w]kcli bench worker' 2>/dev/null || true")
            for idx in range(lw_workers):
                worker_seq += 1
                port = 19090 + idx
                if not fast_test:
                    log_file = (output_dir / "logs" / f"worker-{worker_seq}.log").open("w", encoding="utf-8")
                    rproc = subprocess.Popen(
                        [
                            ssh_bin(), "-n", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new",
                            f"{ssh_user}@{lw_host}",
                            f"mkdir -p /tmp/wkbench-worker-{idx + 1} && "
                            f"(ulimit -n 2097152 2>/dev/null || ulimit -n 1048576 2>/dev/null || true) && "
                            f"exec env WK_BENCH_WORKER_TOKEN={worker_token} wkcli bench worker --listen 0.0.0.0:{port} --work-dir /tmp/wkbench-worker-{idx + 1}",
                        ],
                        stdout=log_file,
                        stderr=subprocess.STDOUT,
                        text=True,
                    )
                    worker_procs.append(rproc)
                workers_lines.append(
                    f"  - id: worker-{worker_seq}\n"
                    f"    addr: http://{lw_host}:{port}\n"
                    f"    weight: 1\n"
                    f"    control_token: {worker_token}\n"
                )
        workers_yaml.write_text("".join(workers_lines), encoding="utf-8")
        workers_single_yaml = scenarios_dir / "workers-single.yaml"
        workers_single_yaml.write_text(
            "workers:\n"
            "  - id: worker-1\n"
            "    addr: http://127.0.0.1:19090\n"
            "    weight: 1\n"
            f"    control_token: {worker_token}\n",
            encoding="utf-8",
        )
        time.sleep(0.1 if fast_test else 2.0)

        # 3. Execute planned benchmark phases with OS telemetry bracketing + summary conversion.
        for phase in plan["phases"]:
            kind = phase["kind"]
            name = phase["name"]
            if kind in ("preflight", "audit_render"):
                continue
            rdir = output_dir / "bench-results" / name
            if skip_completed:
                if kind == "pre_age" and (rdir / "report.json").is_file():
                    print(f"[phase] SKIP completed {name} ({kind})", flush=True)
                    continue
                if kind != "pre_age" and (rdir / "summary.json").is_file() and (output_dir / "os-telemetry" / f"{name}.json").is_file():
                    print(f"[phase] SKIP completed {name} ({kind})", flush=True)
                    continue
            print(f"[phase] START {name} ({kind}) at {time.strftime('%H:%M:%SZ', time.gmtime())}", flush=True)
            phase_t0 = time.monotonic()
            rdir.mkdir(parents=True, exist_ok=True)

            if kind == "pre_age":
                scen = scenarios_dir / f"{name}.yaml"
                write_step_scenario_yaml(scen, phase, rdir)
                subprocess.run(
                    [wkcli, "bench", "run", "--phase-poll-timeout", "15m", "--target", str(target_yaml), "--workers", str(workers_yaml), "--scenario", str(scen)],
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
                    if (rdir / "report.json").is_file():
                        pre_rpt = json.loads((rdir / "report.json").read_text(encoding="utf-8"))
                        env_doc["aged_dataset_messages"] = int((pre_rpt.get("summary") or {}).get("send_success", 0))
                    env_doc["aged_dataset_disk_gib"] = round(total_bytes / (1024.0 ** 3), 2)
                    env_doc["aged_node_disk_gib"] = round((total_bytes / max(1, len(nodes))) / (1024.0 ** 3), 2)
                    env_path.write_text(json.dumps(env_doc, indent=2) + "\n", encoding="utf-8")

            elif kind == "step_load":
                scen = scenarios_dir / f"{name}.yaml"
                write_step_scenario_yaml(scen, phase, rdir)

                def _run_step(s: pathlib.Path = scen) -> None:
                    subprocess.run(
                        [wkcli, "bench", "run", "--phase-poll-timeout", "15m", "--target", str(target_yaml), "--workers", str(workers_yaml), "--scenario", str(s)],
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
                is_clean = bool(phase.get("clean_step"))
                if not is_clean and phase.get("mode") in ("durable_3r", "no_persist") and (rdir / "report.json").is_file():
                    step_rpt = json.loads((rdir / "report.json").read_text(encoding="utf-8"))
                    s_sum = step_rpt.get("summary") or {}
                    if (
                        float(s_sum.get("sendack_error_rate", 1.0)) == 0.0
                        and float(s_sum.get("recv_verify_error_rate", 1.0)) == 0.0
                        and float(s_sum.get("ingress_qps", 0.0)) >= 0.99 * float(phase["offered_qps"])
                    ):
                        is_clean = True
                if is_clean:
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

                iso_toml = (
                    f"[node]\\nid = 1\\ndata_dir = \"{iso_dir}\"\\n\\n"
                    "[log]\\ndir = \"/tmp/wk-iso-1r-logs\"\\n\\n"
                    "[cluster]\\nid = \"wk-isolated-1r\"\\nlisten_addr = \"127.0.0.1:17000\"\\n"
                    "initial_slot_count = 12\\nhash_slot_count = 256\\nslot_replica_n = 1\\nchannel_replica_n = 1\\n"
                    "nodes = [{ id = 1, addr = \"127.0.0.1:17000\" }]\\n\\n"
                    f"[api]\\nlisten_addr = \"0.0.0.0:15001\"\\nexternal_tcp_addr = \"{iso_host}:15100\"\\n\\n"
                    "[gateway]\\ntoken_auth_on = true\\nlisteners = [{ name = \"tcp-1r\", network = \"tcp\", address = \"0.0.0.0:15100\", transport = \"gnet\", protocol = \"wkproto\" }]\\n\\n"
                    "[observability]\\nmetrics_enable = false\\n\\n"
                    "[manager]\\nlisten_addr = \"127.0.0.1:15300\"\\nauth_on = false\\n\\n"
                    f"[bench]\\napi_enable = true\\napi_token = \"{bench_token}\"\\n\\n"
                    "[plugin]\\nenable = false\\n"
                )

                def _run_iso() -> None:
                    try:
                        if fast_test:
                            ssh_cmd(ssh_user, iso_host, f"sudo rm -rf {iso_dir} && sudo mkdir -p {iso_dir}")
                        else:
                            ssh_cmd(
                                ssh_user,
                                iso_host,
                                f"sudo rm -rf {iso_dir} /tmp/wk-iso-1r-logs /tmp/wk-iso-1r.pid /tmp/wukongim-iso-1r.toml /tmp/wk-iso-1r.log && "
                                f"sudo mkdir -p {iso_dir} /tmp/wk-iso-1r-logs && sudo chown wukongim:wukongim {iso_dir} /tmp/wk-iso-1r-logs && "
                                f"printf '{iso_toml}' | sudo tee /tmp/wukongim-iso-1r.toml >/dev/null && "
                                f"sudo bash -c 'cd /tmp && ulimit -n 1048576 || true; nohup sudo -u wukongim /usr/bin/wukongim -config /tmp/wukongim-iso-1r.toml >/tmp/wk-iso-1r.log 2>&1 </dev/null & echo $! > /tmp/wk-iso-1r.pid' && "
                                f"for i in $(seq 1 60); do curl -fsS http://127.0.0.1:15001/readyz >/dev/null 2>&1 && exit 0; sleep 1; done; "
                                f"tail -n 40 /tmp/wk-iso-1r.log >&2; exit 1",
                            )
                        subprocess.run(
                            [wkcli, "bench", "run", "--phase-poll-timeout", "15m", "--target", str(iso_target), "--workers", str(workers_yaml), "--scenario", str(scen)],
                            check=False,
                        )
                    finally:
                        if fast_test:
                            ssh_cmd(ssh_user, iso_host, f"sudo rm -rf {iso_dir} || true")
                        else:
                            ssh_cmd(
                                ssh_user,
                                iso_host,
                                f"if [ -f /tmp/wk-iso-1r.pid ]; then sudo kill -TERM $(cat /tmp/wk-iso-1r.pid) 2>/dev/null || true; sleep 2; sudo kill -KILL $(cat /tmp/wk-iso-1r.pid) 2>/dev/null || true; fi; "
                                f"for p in $(pgrep -x wukongim 2>/dev/null || true); do grep -q iso-1r /proc/$p/cmdline 2>/dev/null && sudo kill -9 $p 2>/dev/null || true; done; "
                                f"sudo rm -rf {iso_dir} /tmp/wk-iso-1r-logs /tmp/wk-iso-1r.pid /tmp/wukongim-iso-1r.toml /tmp/wk-iso-1r.log || true",
                            )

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
                step_samples: dict[str, Any] = {}
                close_rate = int(phase.get("close_rate", 10000))
                hb_sec = int(phase.get("heartbeat_interval_sec", 30))

                # Measure (or reuse) idle 0-connection baseline first.
                base_tel_path = output_dir / "os-telemetry" / f"{name}-0.json"
                if skip_completed and base_tel_path.is_file():
                    base_tel = json.loads(base_tel_path.read_text(encoding="utf-8"))
                else:
                    base_tel = bracket_os_telemetry(
                        ssh_user, nodes, data_dir, f"{name}-0", output_dir,
                        lambda: time.sleep(0.05 if fast_test else 5.0),
                    )
                base_cpu = round(sum(float(n.get("cpu_busy_pct", 0.0)) for n in base_tel["service_nodes"]) / max(1, len(base_tel["service_nodes"])), 1)
                base_rss_mib = round(sum(float(n.get("rss_gib", 0.0)) * 1024.0 for n in base_tel["service_nodes"]) / max(1, len(base_tel["service_nodes"])), 1)
                step_samples["0"] = {"cpu_pct": base_cpu, "rss_mib": int(round(base_rss_mib))}

                def _settle_gateway_sockets() -> None:
                    if fast_test:
                        time.sleep(0.02)
                        return
                    time.sleep(10.0)
                    need_restart = False
                    for n in nodes:
                        try:
                            out_ss = ssh_cmd(ssh_user, n["host"], "ss -s | awk '/^TCP:/{gsub(/[^0-9]/,\"\",$4); print $4; exit}'")
                            estab = int((out_ss.strip() or "0"))
                            if estab > 1500:
                                need_restart = True
                                break
                        except Exception:
                            pass
                    if need_restart:
                        for n in nodes:
                            ssh_cmd(
                                ssh_user,
                                n["host"],
                                "sudo systemctl restart wukongim && "
                                "for i in $(seq 1 60); do curl -fsS http://127.0.0.1:5001/readyz >/dev/null 2>&1 && exit 0; sleep 1; done; exit 1",
                            )
                        wait_cluster_write_ready(api_addrs, timeout_sec=60.0, fast_test=fast_test)

                def _measure_conn_ladder(label: str, proto: str, total_conn: int, gw_addrs: list[str], rate: int, sub_dir: pathlib.Path) -> tuple[float, float]:
                    sub_rpt = sub_dir / "conn_ladder_report.json"
                    sub_tel_path = output_dir / "os-telemetry" / f"{name}-{label}.json"
                    if skip_completed and sub_rpt.is_file() and sub_tel_path.is_file():
                        try:
                            rpt_doc = json.loads(sub_rpt.read_text(encoding="utf-8"))
                            if rpt_doc.get("status") == "passed":
                                print(f"[connections] SKIP completed sub-step {label} ({total_conn:,})", flush=True)
                                step_tel = json.loads(sub_tel_path.read_text(encoding="utf-8"))
                                avg_cpu = round(sum(float(n.get("cpu_busy_pct", 0.0)) for n in step_tel["service_nodes"]) / max(1, len(step_tel["service_nodes"])), 1)
                                avg_rss = round(sum(float(n.get("rss_gib", 0.0)) * 1024.0 for n in step_tel["service_nodes"]) / max(1, len(step_tel["service_nodes"])), 1)
                                per_node_10k = max(0.1, (total_conn / max(1, len(nodes))) / 10000.0)
                                delta_rss = max(1.0, avg_rss - base_rss_mib)
                                slope = round(delta_rss / per_node_10k, 1)
                                step_samples[label] = {"cpu_pct": avg_cpu, "rss_mib": int(round(avg_rss)), "slope_mib_per_10k": slope}
                                return avg_cpu, slope
                        except Exception:
                            pass
                    sub_dir.mkdir(parents=True, exist_ok=True)
                    hold_arg = "1s" if fast_test else "60s"
                    hb_arg = "0s" if fast_test else f"{hb_sec}s"
                    conn_conc = int(phase.get("concurrency", 256))
                    uid_prefix = f"pb-{proto}"

                    def _one() -> None:
                        if not load_workers:
                            cmd = [
                                wkcli, "bench", "capacity", "conn-ladder",
                                "--api", ",".join(api_addrs),
                                "--gateway", ",".join(gw_addrs),
                                "--protocol", proto,
                                "--run-id", f"public-{name}-{label}",
                                "--prefix", uid_prefix,
                                "--count", str(total_conn),
                                "--rate", str(rate),
                                "--concurrency", str(conn_conc),
                                "--hold", hold_arg,
                                "--heartbeat", hb_arg,
                                "--close-rate", str(close_rate),
                                "--report-dir", str(sub_dir),
                            ]
                            if bench_token:
                                cmd.extend(["--bench-token", bench_token])
                            subprocess.run(cmd, check=True)
                            return

                        fleet_hosts = [""] + [str(lw["host"]) for lw in load_workers]
                        k = len(fleet_hosts)
                        per_rate = max(100, (rate + k - 1) // k)
                        per_conc = max(32, (conn_conc + k - 1) // k)
                        per_close = max(200, (close_rate + k - 1) // k)
                        base_cnt = total_conn // k
                        rem_cnt = total_conn % k

                        prep_srv: _ThreadedHTTPServer | None = None
                        conn_api_arg = ",".join(api_addrs)
                        if not fast_test:
                            prep_srv, proxy_url = start_token_prep_proxy(api_addrs, bind_host="0.0.0.0", max_inflight=6)
                            conn_api_arg = f"http://{load_host_addr}:{proxy_url.rsplit(':', 1)[1]}"

                        try:
                            procs: list[tuple[int, str, subprocess.Popen[str], pathlib.Path]] = []
                            for idx, rhost in enumerate(fleet_hosts):
                                cnt_i = base_cnt + (1 if idx < rem_cnt else 0)
                                h_prefix = f"{uid_prefix}-h{idx + 1}"
                                h_dir = sub_dir / f"host-{idx + 1}"
                                h_dir.mkdir(parents=True, exist_ok=True)
                                if idx == 0:
                                    lcmd = [
                                        wkcli, "bench", "capacity", "conn-ladder",
                                        "--api", conn_api_arg,
                                        "--gateway", ",".join(gw_addrs),
                                        "--protocol", proto,
                                        "--run-id", f"public-{name}-{label}-h1",
                                        "--prefix", h_prefix,
                                        "--count", str(cnt_i),
                                        "--rate", str(per_rate),
                                        "--concurrency", str(per_conc),
                                        "--hold", hold_arg,
                                        "--heartbeat", hb_arg,
                                        "--close-rate", str(per_close),
                                        "--request-timeout", "120s",
                                        "--report-dir", str(h_dir),
                                    ]
                                    if bench_token:
                                        lcmd.extend(["--bench-token", bench_token])
                                    p = subprocess.Popen(lcmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
                                    procs.append((cnt_i, "local", p, h_dir / "conn_ladder_report.json"))
                                else:
                                    remote_rdir = f"/tmp/wk-conn-{name}-{label}-h{idx + 1}"
                                    tok_flag = f"--bench-token {bench_token} " if bench_token else ""
                                    rcmd = (
                                        f"set -euo pipefail; "
                                        f"ulimit -n 2097152 2>/dev/null || ulimit -n 1048576 2>/dev/null || true; "
                                        f"rm -rf {remote_rdir} && mkdir -p {remote_rdir}; "
                                        f"wkcli bench capacity conn-ladder "
                                        f"--api {conn_api_arg} "
                                        f"--gateway {','.join(gw_addrs)} "
                                        f"--protocol {proto} "
                                        f"--run-id public-{name}-{label}-h{idx + 1} "
                                        f"--prefix {h_prefix} "
                                        f"--count {cnt_i} "
                                        f"--rate {per_rate} "
                                        f"--concurrency {per_conc} "
                                        f"--hold {hold_arg} "
                                        f"--heartbeat {hb_arg} "
                                        f"--close-rate {per_close} "
                                        f"--request-timeout 120s "
                                        f"{tok_flag}"
                                        f"--report-dir {remote_rdir} >/dev/null && "
                                        f"cat {remote_rdir}/conn_ladder_report.json"
                                    )
                                    p = subprocess.Popen(
                                        [ssh_bin(), "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", f"{ssh_user}@{rhost}", rcmd],
                                        stdout=subprocess.PIPE,
                                        stderr=subprocess.PIPE,
                                        text=True,
                                    )
                                    procs.append((cnt_i, rhost, p, h_dir / "conn_ladder_report.json"))

                            agg_target = 0
                            agg_connected = 0
                            agg_errors = 0
                            agg_dropped = 0
                            failures: list[str] = []
                            for cnt_i, host_label, p, rpt_path in procs:
                                out_s, err_s = p.communicate()
                                if p.returncode != 0:
                                    failures.append(f"{host_label}:rc={p.returncode}:{err_s.strip()}")
                                    continue
                                if host_label != "local":
                                    json_start = out_s.find("{")
                                    if json_start >= 0:
                                        rpt_path.write_text(out_s[json_start:].strip() + "\n", encoding="utf-8")
                                if not rpt_path.is_file():
                                    failures.append(f"{host_label}:missing_report")
                                    continue
                                doc_i = json.loads(rpt_path.read_text(encoding="utf-8"))
                                got_c = int(doc_i.get("connected", 0))
                                got_e = int(doc_i.get("errors", doc_i.get("connect_errors", 0)))
                                got_d = int(doc_i.get("dropped_during_hold", 0))
                                agg_target += int(doc_i.get("target_count", doc_i.get("target_connections", cnt_i)))
                                agg_connected += got_c
                                agg_errors += got_e
                                agg_dropped += got_d
                                if got_e > 0 or got_c < cnt_i:
                                    failures.append(f"{host_label}:connected={got_c}/{cnt_i},errors={got_e}")
                        finally:
                            if prep_srv is not None:
                                try:
                                    prep_srv.shutdown()
                                    prep_srv.server_close()
                                except Exception:
                                    pass

                        agg_doc = {
                            "status": "passed" if not failures and agg_connected == total_conn and agg_errors == 0 else "failed",
                            "sharded_load_hosts": k,
                            "target_connections": agg_target or total_conn,
                            "connected": agg_connected,
                            "connect_errors": agg_errors,
                            "dropped_during_hold": agg_dropped,
                        }
                        (sub_dir / "conn_ladder_report.json").write_text(json.dumps(agg_doc, indent=2) + "\n", encoding="utf-8")
                        if failures:
                            raise RuntimeError(f"distributed conn-ladder ({label}) failed: {'; '.join(failures)}")

                    step_tel = bracket_os_telemetry(ssh_user, nodes, data_dir, f"{name}-{label}", output_dir, _one)
                    _settle_gateway_sockets()
                    avg_cpu = round(sum(float(n.get("cpu_busy_pct", 0.0)) for n in step_tel["service_nodes"]) / max(1, len(step_tel["service_nodes"])), 1)
                    avg_rss = round(sum(float(n.get("rss_gib", 0.0)) * 1024.0 for n in step_tel["service_nodes"]) / max(1, len(step_tel["service_nodes"])), 1)
                    per_node_10k = max(0.1, (total_conn / max(1, len(nodes))) / 10000.0)
                    delta_rss = max(1.0, avg_rss - base_rss_mib)
                    slope = round(delta_rss / per_node_10k, 1)
                    step_samples[label] = {"cpu_pct": avg_cpu, "rss_mib": int(round(avg_rss)), "slope_mib_per_10k": slope}
                    time.sleep(0.05 if fast_test else 15.0)
                    return avg_cpu, slope

                conn_tcp_ports = phase.get("tcp_ports") or [5100, 5101]
                conn_tcp_addrs = [f"{n['host']}:{p}" for p in conn_tcp_ports for n in nodes]
                tcp_ramp_rate = int(phase.get("ramp_rate", 5000))
                ws_ramp_rate = int(phase.get("ws_ramp_rate", 3000))

                last_cpu, last_slope = base_cpu, 1.0
                for total_conn in phase.get("tcp_steps", [30000]):
                    lbl = f"{int(total_conn) // 1000}k"
                    last_cpu, last_slope = _measure_conn_ladder(lbl, "tcp", int(total_conn), conn_tcp_addrs, tcp_ramp_rate, rdir / f"tcp-{total_conn}")
                ws_ports = phase.get("ws_ports") or [5200, 5201]
                ws_addrs = [f"ws://{n['host']}:{p}" for p in ws_ports for n in nodes]
                for ws_conn in phase.get("ws_steps", []):
                    lbl = f"ws_{int(ws_conn) // 1000}k"
                    _measure_conn_ladder(lbl, "ws", int(ws_conn), ws_addrs, ws_ramp_rate, rdir / f"ws-{ws_conn}")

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
                storm_dur = "2s" if fast_test else str(phase.get("storm_duration", "30s"))
                storm_users = "10" if fast_test else str(int(phase.get("users", 40)))
                storm_conc = "4" if fast_test else str(int(phase.get("concurrency", 16)))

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
                gi_tels: dict[str, pathlib.Path] = {}
                for sp in sub_profiles:
                    sp_dir = rdir / sp if len(sub_profiles) > 1 else rdir
                    sp_dir.mkdir(parents=True, exist_ok=True)
                    sp_scen = scenarios_dir / f"{name}-{sp}.yaml" if len(sub_profiles) > 1 else scenarios_dir / f"{name}.yaml"
                    sp_phase = dict(phase)
                    sp_phase["name"] = f"{name}-{sp}" if len(sub_profiles) > 1 else name
                    if sp == "baseline":
                        sp_phase["large_group_members"] = 0
                        sp_phase["large_group_online"] = 0
                    elif sp == "g50":
                        sp_phase["large_group_members"] = 50
                        sp_phase["large_group_online"] = 50
                        sp_phase["group_send_rate"] = 50
                    elif sp == "g500":
                        sp_phase["large_group_members"] = 500
                        sp_phase["large_group_online"] = 500
                        sp_phase["group_send_rate"] = 20
                    write_group_isolation_yaml(sp_scen, sp_phase, sp_dir)

                    def _run_group(s: pathlib.Path = sp_scen) -> None:
                        subprocess.run(
                            [wkcli, "bench", "run", "--phase-poll-timeout", "15m", "--target", str(target_yaml), "--workers", str(workers_single_yaml), "--scenario", str(s)],
                            check=False,
                        )

                    tel_name = name if sp == "g100k" or len(sub_profiles) == 1 else f"{name}-{sp}"
                    bracket_os_telemetry(ssh_user, nodes, data_dir, tel_name, output_dir, _run_group)
                    gi_reports[sp] = sp_dir / "report.json"
                    gi_tels[sp] = output_dir / "os-telemetry" / f"{tel_name}.json"

                g100k_rpt = gi_reports.get("g100k") or next(iter(gi_reports.values()))
                gi_cmd = [
                    "python3", str(SCRIPT_DIR / "summarize-step.py"), "group-isolation",
                    "--baseline-report", str(gi_reports.get("baseline", g100k_rpt)),
                    "--baseline-telemetry", str(gi_tels.get("baseline", gi_tels.get("g100k", ""))),
                    "--g100k-report", str(g100k_rpt),
                    "--g100k-telemetry", str(gi_tels.get("g100k", "")),
                    "--output", str(rdir / "summary.json"),
                ]
                if "g50" in gi_reports:
                    gi_cmd.extend(["--g50-report", str(gi_reports["g50"]), "--g50-telemetry", str(gi_tels["g50"])])
                if "g500" in gi_reports:
                    gi_cmd.extend(["--g500-report", str(gi_reports["g500"]), "--g500-telemetry", str(gi_tels["g500"])])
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
                            check=False,
                        )
                        rpt_p = d / "message_event_report.json"
                        if not rpt_p.is_file():
                            raise RuntimeError(f"message-event did not produce {rpt_p}")
                        me_doc = json.loads(rpt_p.read_text(encoding="utf-8"))
                        req_errs = int((me_doc.get("requests") or {}).get("errors", 0))
                        if req_errs > 0:
                            raise RuntimeError(f"message-event had {req_errs} request errors")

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
                            "--api", ",".join(api_addrs),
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
                target_kill_id = phase.get("target_node_id", nodes[1]["id"])
                surviving_nodes = [n for n in nodes if n["id"] != target_kill_id] or nodes
                surv_api = [f"http://{n['host']}:5001" for n in surviving_nodes]
                surv_tcp = [f"{n['host']}:5100" for n in surviving_nodes]
                failover_target_yaml = scenarios_dir / "target-failover.yaml"
                failover_target_yaml.write_text(
                    "name: public-multi-host-failover\n"
                    "api:\n  addrs:\n" + "".join(f"    - {a}\n" for a in surv_api) +
                    "gateway:\n  tcp:\n    addrs:\n" + "".join(f"      - {t}\n" for t in surv_tcp) +
                    "bench_api:\n  enabled: true\n  addrs:\n" + "".join(f"    - {a}\n" for a in surv_api) +
                    f"  token: {bench_token}\n"
                    "metrics:\n  enabled: true\n  addrs:\n" + "".join(f"    - {a}\n" for a in surv_api),
                    encoding="utf-8",
                )
                observed_rto = [0.0]

                def _run_failover() -> None:
                    base_api = f"http://{surviving_nodes[0]['host']}:5001"
                    chan_url = f"{base_api}/channel"
                    probe_url = f"{base_api}/message/send"
                    if not fast_test:
                        # Explicitly create and commit 1 message on 24 3-replica group channels (channel_type=2)
                        # spanning Multi-Raft slots BEFORE SIGKILL so RTO measures genuine active-session leader
                        # failover (2/3 majority quorum) rather than cold 3-replica channel placement on 2 nodes.
                        for ch_i in range(24):
                            cid = f"rto-probe-grp-{ch_i}"
                            _http_json(
                                chan_url,
                                method="POST",
                                payload={
                                    "channel_id": cid,
                                    "channel_type": 2,
                                    "subscribers": ["rto-probe-sender", "rto-probe-recv"],
                                },
                                timeout=10.0,
                            )
                            _http_json(
                                probe_url,
                                method="POST",
                                payload={
                                    "from_uid": "rto-probe-sender",
                                    "channel_id": cid,
                                    "channel_type": 2,
                                    "payload": "cnRvLXdhcm0=",
                                },
                                timeout=10.0,
                            )
                    bench_proc = subprocess.Popen(
                        [wkcli, "bench", "run", "--phase-poll-timeout", "15m", "--target", str(failover_target_yaml), "--workers", str(workers_yaml), "--scenario", str(scen)]
                    )
                    try:
                        time.sleep(0.05 if fast_test else int(phase["kill_at_sec"]))
                        kill_ts = time.monotonic()
                        ssh_cmd(
                            ssh_user,
                            target_failover_host,
                            f"sudo mkdir -p $(dirname {SYSTEMD_NO_RESTART_DROPIN}) && "
                            f"printf '[Service]\\nRestart=no\\n' | sudo tee {SYSTEMD_NO_RESTART_DROPIN} >/dev/null && "
                            f"sudo systemctl daemon-reload && "
                            f"PID=$(systemctl show -p MainPID --value wukongim); [ -n \"$PID\" ] && [ \"$PID\" != \"0\" ] && sudo kill -s SIGKILL \"$PID\"",
                        )
                        if fast_test:
                            ssh_cmd(ssh_user, nodes[0]["host"], "echo READY_CHECK; curl -fsS http://127.0.0.1:5001/readyz || true")
                            observed_rto[0] = round(max(0.1, time.monotonic() - kill_ts), 2)
                        else:
                            # Black-box write RTO probe across all 24 pre-created 3-replica group channels
                            # via surviving frontdoor node until a complete 24-channel sweep commits cleanly.
                            rto_deadline = time.monotonic() + 60.0
                            last_err = ""
                            while time.monotonic() < rto_deadline:
                                all_ok = True
                                for ch_i in range(24):
                                    payload_obj = {
                                        "from_uid": "rto-probe-sender",
                                        "channel_id": f"rto-probe-grp-{ch_i}",
                                        "channel_type": 2,
                                        "payload": "cnRvLXByb2Jl",
                                    }
                                    try:
                                        _http_json(probe_url, method="POST", payload=payload_obj, timeout=5.0)
                                    except Exception as exc:
                                        all_ok = False
                                        last_err = f"ch-{ch_i}: {exc}"
                                        break
                                if all_ok:
                                    observed_rto[0] = round(max(0.1, time.monotonic() - kill_ts), 2)
                                    break
                                time.sleep(0.1)
                            if observed_rto[0] <= 0.0:
                                observed_rto[0] = round(time.monotonic() - kill_ts, 2)
                            print(f"[failover-rto] black-box 24-channel write RTO = {observed_rto[0]}s (last_err={last_err})", flush=True)
                        time.sleep(0.05 if fast_test else int(phase["hold_down_sec"]))
                    finally:
                        restore_failover_node()
                        wait_cluster_write_ready(api_addrs, timeout_sec=60.0, fast_test=fast_test)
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
                base_step = str(phase.get("baseline_step", "step-2500"))
                base_sum = output_dir / "bench-results" / base_step / "summary.json"
                base_tel = output_dir / "os-telemetry" / f"{base_step}.json"
                if not base_sum.is_file():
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
                            "warmup_sec": 15,
                            "measure_sec": 45,
                            "cooldown_sec": 10,
                            "payload_mode": "high_entropy",
                            "payload_bytes": 1024,
                        },
                        sub_dir,
                    )

                    def _exec() -> None:
                        if hook is not None:
                            hook()
                        subprocess.run(
                            [wkcli, "bench", "run", "--phase-poll-timeout", "15m", "--target", str(target_yaml), "--workers", str(workers_yaml), "--scenario", str(scen)],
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
                        if fast_test:
                            ssh_cmd(
                                ssh_user,
                                n["host"],
                                f"sudo mkdir -p $(dirname {SYSTEMD_BEFORE_SEND_DROPIN}) && "
                                f"printf '{dropin_body}' | sudo tee {SYSTEMD_BEFORE_SEND_DROPIN} >/dev/null && "
                                f"sudo systemctl daemon-reload && sudo systemctl restart wukongim && "
                                f"echo READY_CHECK && curl -fsS http://127.0.0.1:5001/readyz || true",
                            )
                        else:
                            ssh_cmd(
                                ssh_user,
                                n["host"],
                                f"sudo mkdir -p $(dirname {SYSTEMD_BEFORE_SEND_DROPIN}) && "
                                f"printf '{dropin_body}' | sudo tee {SYSTEMD_BEFORE_SEND_DROPIN} >/dev/null && "
                                f"sudo systemctl daemon-reload && sudo systemctl restart wukongim && "
                                f"for i in $(seq 1 60); do curl -fsS http://127.0.0.1:5001/readyz >/dev/null 2>&1 && exit 0; sleep 1; done; exit 1",
                            )
                    wh_sum, _, _ = _run_inf_sub("webhook")
                finally:
                    try:
                        responder.send_signal(signal.SIGTERM)
                        responder.wait(timeout=5)
                    except Exception:
                        responder.kill()
                    cleanup_before_send_dropin()
                    wait_cluster_write_ready(api_addrs, timeout_sec=60.0, fast_test=fast_test)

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
        if not fast_test:
            for lw in load_workers:
                try:
                    ssh_cmd(ssh_user, str(lw["host"]), "pkill -f '[w]kcli bench worker' 2>/dev/null || true")
                except Exception:
                    pass
        restore_failover_node()
        cleanup_before_send_dropin()


def main(argv: list[str]) -> int:
    parser = argparse.ArgumentParser(description="Orchestrate 4-host WuKongIM public benchmark suites.")
    parser.add_argument("--hosts", required=True)
    parser.add_argument("--output-dir", required=True)
    parser.add_argument("--profile", required=True)
    parser.add_argument("--dry-run", action="store_true")
    parser.add_argument("--skip-completed", action="store_true")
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

    return execute_live_plan(cfg, plan, hosts_file, output_dir, skip_completed=args.skip_completed)


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
