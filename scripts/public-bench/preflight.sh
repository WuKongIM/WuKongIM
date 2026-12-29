#!/usr/bin/env bash
set -euo pipefail

# Preflight check for WuKongIM public benchmark suites.
# Collects env-fingerprint.json and hardware-baseline.json (fio + RTT/iperf3)
# without starting or mutating production data.

usage() {
  cat <<'EOF'
Usage:
  scripts/public-bench/preflight.sh --hosts <hosts.yaml> --output-dir <dir> [--profile quick-30m|full-qualification|local-smoke]
  scripts/public-bench/preflight.sh --local --output-dir <dir> --wukongim-bin <path> --wkcli-bin <path> [--data-dir <dir>]
EOF
}

HOSTS_FILE=""
OUTPUT_DIR=""
PROFILE="quick-30m"
LOCAL_MODE=0
WUKONGIM_BIN="wukongim"
WKCLI_BIN="wkcli"
LOCAL_DATA_DIR=""
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --hosts) HOSTS_FILE="$2"; shift 2 ;;
    --output-dir) OUTPUT_DIR="$2"; shift 2 ;;
    --profile) PROFILE="$2"; shift 2 ;;
    --local) LOCAL_MODE=1; PROFILE="local-smoke"; shift ;;
    --wukongim-bin) WUKONGIM_BIN="$2"; shift 2 ;;
    --wkcli-bin) WKCLI_BIN="$2"; shift 2 ;;
    --data-dir) LOCAL_DATA_DIR="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown flag: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [[ -z "$OUTPUT_DIR" ]]; then
  echo "--output-dir is required" >&2
  exit 2
fi
mkdir -p "$OUTPUT_DIR"

sha256_of() {
  local f="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$f" | awk '{print $1}'
  else
    shasum -a 256 "$f" | awk '{print $1}'
  fi
}

if [[ "$LOCAL_MODE" -eq 1 ]]; then
  wk_bin_path="$(command -v "$WUKONGIM_BIN" || echo "$WUKONGIM_BIN")"
  cli_bin_path="$(command -v "$WKCLI_BIN" || echo "$WKCLI_BIN")"
  [[ -x "$wk_bin_path" ]] || { echo "wukongim binary not executable: $wk_bin_path" >&2; exit 2; }
  [[ -x "$cli_bin_path" ]] || { echo "wkcli binary not executable: $cli_bin_path" >&2; exit 2; }

  wk_sha="$(sha256_of "$wk_bin_path")"
  cli_sha="$(sha256_of "$cli_bin_path")"
  wk_ver="$("$wk_bin_path" version --output json 2>/dev/null | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d.get("version","local"))' 2>/dev/null || echo "local")"
  host_id="$(hostname -f 2>/dev/null || hostname)"
  arch="$(uname -m)"
  kernel="$(uname -r)"
  nofile="$(ulimit -n)"
  today="$(date -u +%Y-%m-%d)"

  python3 - "$OUTPUT_DIR" "$PROFILE" "$wk_ver" "$today" "$host_id" "$arch" "$kernel" "$nofile" "$wk_sha" "$cli_sha" <<'PY'
import json, pathlib, subprocess, sys
out, profile, ver, today, host_id, arch, kernel, nofile, wk_sha, cli_sha = sys.argv[1:11]

def detect_local_ram_gib() -> int:
    meminfo = pathlib.Path("/proc/meminfo")
    if meminfo.is_file():
        for line in meminfo.read_text(encoding="utf-8").splitlines():
            if line.startswith("MemTotal:"):
                kb = int(line.split()[1])
                return (kb + 524288) // (1024 * 1024)
    try:
        out_b = subprocess.run(["sysctl", "-n", "hw.memsize"], check=True, capture_output=True, text=True).stdout.strip()
        if out_b.isdigit():
            return (int(out_b) + (1 << 29)) // (1 << 30)
    except Exception:
        pass
    return 0

local_ram_gib = detect_local_ram_gib()
env = {
    "schema": "wukongim/public-benchmark-env/v1",
    "profile": profile,
    "measured_release_tag": ver,
    "bench_date": today,
    "github_run_id": "local-smoke",
    "payload_entropy_mode": "high_entropy",
    "payload_size_bytes": 1024,
    "aged_channels": 0,
    "aged_dataset_messages": 0,
    "aged_node_disk_gib": 0.0,
    "aged_dataset_disk_gib": 0.0,
    "slot_replica_n": 1,
    "channel_replica_n": 1,
    "hash_slot_count": 256,
    "token_auth_on": True,
    "service_nodes": [{
        "id": 1,
        "host_id": f"{host_id}-node1",
        "arch": arch,
        "cpu_spec": "local",
        "cpu_model": "local",
        "ram_gib": local_ram_gib,
        "disk_spec": "local",
        "instance_sku": "local-dev",
        "kernel": kernel,
        "mount_fstype": "local",
        "mount_opts": "local",
        "nofile_limit": int(nofile) if nofile.isdigit() else 0,
        "binary_sha256": wk_sha,
        "wkcli_sha256": cli_sha,
        "initial_data_dir_bytes": 0,
    }],
    "load_node": {
        "host_id": f"{host_id}-load",
        "arch": arch,
        "cpu_spec": "local",
        "ram_gib": local_ram_gib,
        "nofile_limit": int(nofile) if nofile.isdigit() else 0,
        "wkcli_sha256": cli_sha,
    },
}
pathlib.Path(out, "env-fingerprint.json").write_text(json.dumps(env, indent=2) + "\n", encoding="utf-8")
hw = {
    "schema": "wukongim/public-benchmark-hardware/v1",
    "inter_node_rtt_p50_ms": 0.05,
    "inter_node_rtt_p99_ms": 0.10,
    "inter_node_bw_gbps": 0.0,
    "service_nodes": [{
        "id": 1,
        "fio_4k_fdatasync_iops": 0.0,
        "fio_4k_fdatasync_p50_ms": 0.0,
        "fio_4k_fdatasync_p99_ms": 0.0,
        "fio_128k_seq_write_mibs": 0.0,
    }],
}
pathlib.Path(out, "hardware-baseline.json").write_text(json.dumps(hw, indent=2) + "\n", encoding="utf-8")
PY
  echo "preflight(local-smoke) completed: $OUTPUT_DIR/env-fingerprint.json"
  exit 0
fi

if [[ -z "$HOSTS_FILE" || ! -f "$HOSTS_FILE" ]]; then
  echo "--hosts <hosts.yaml> is required for multi-host preflight" >&2
  exit 2
fi

python3 - "$HOSTS_FILE" "$OUTPUT_DIR" "$PROFILE" "$SCRIPT_DIR" <<'PY'
import json, os, pathlib, subprocess, sys
from datetime import datetime, timezone

hosts_file, output_dir, profile, script_dir = sys.argv[1:5]

def parse_simple_hosts(path: pathlib.Path) -> dict:
    # Minimal YAML subset parser so hosts.yaml needs zero external PyYAML dependency.
    data = {"service_nodes": [], "load_node": {}, "load_workers": []}
    section = None
    current_node = None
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

cfg = parse_simple_hosts(pathlib.Path(hosts_file))
ssh_user = cfg.get("ssh_user", "ubuntu")
data_dir = cfg.get("data_dir", "/var/lib/wukongim")
nodes = cfg.get("service_nodes", [])
if len(nodes) < 3:
    raise SystemExit("hosts.yaml must declare at least 3 service_nodes")

def ssh_run(host: str, cmd: str) -> str:
    res = subprocess.run(
        ["ssh", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", f"{ssh_user}@{host}", cmd],
        check=True, capture_output=True, text=True,
    )
    return res.stdout

service_env = []
service_hw = []
for node in nodes:
    host = node["host"]
    nid = node["id"]
    probe_cmd = (
        f"set -euo pipefail; "
        f"WK_PATH=$(command -v wukongim); CLI_PATH=$(command -v wkcli || true); "
        f"echo HOST_ID=$(cat /etc/machine-id 2>/dev/null || hostname); "
        f"echo ARCH=$(uname -m); echo KERNEL=$(uname -r); "
        f"echo CPU_MODEL=$(lscpu | awk -F: '/Model name/{{gsub(/^ +/,\"\",$2); print $2; exit}}'); "
        f"echo CPU_CORES=$(nproc); "
        f"echo RAM_GIB=$(awk '/MemTotal/{{printf \"%d\", ($2+524288)/1024/1024}}' /proc/meminfo); "
        f"echo NOFILE=$(ulimit -n); "
        f"echo WK_SHA=$(sha256sum \"$WK_PATH\" | awk '{{print $1}}'); "
        f"if [ -n \"$CLI_PATH\" ]; then echo CLI_SHA=$(sha256sum \"$CLI_PATH\" | awk '{{print $1}}'); else echo CLI_SHA=; fi; "
        f"echo FS_TYPE=$(findmnt -n -o FSTYPE -T {data_dir}); "
        f"echo MOUNT_OPTS=$(findmnt -n -o OPTIONS -T {data_dir}); "
        f"echo DATA_BYTES=$(sudo du -sb {data_dir} 2>/dev/null | awk '{{print $1}}' | head -n1)"
    )
    kv = {}
    for line in ssh_run(host, probe_cmd).splitlines():
        if "=" in line:
            k, v = line.split("=", 1)
            kv[k] = v.strip()

    fio_dir = pathlib.Path(output_dir) / "fio" / f"node-{nid}"
    fio_dir.mkdir(parents=True, exist_ok=True)
    sync_json = ssh_run(
        host,
        f"mkdir -p {data_dir}/fio-probe && "
        f"fio --name=wk-wal-fsync-probe --directory={data_dir}/fio-probe --rw=randwrite --bs=4k --size=1G "
        f"--numjobs=1 --iodepth=1 --fdatasync=1 --direct=1 --runtime=30 --time_based --output-format=json && "
        f"rm -rf {data_dir}/fio-probe",
    )
    seq_json = ssh_run(
        host,
        f"mkdir -p {data_dir}/fio-probe && "
        f"fio --name=wk-seq-throughput-probe --directory={data_dir}/fio-probe --rw=write --bs=128k --size=4G "
        f"--ioengine=libaio --numjobs=2 --iodepth=16 --direct=1 --runtime=30 --time_based --output-format=json && "
        f"rm -rf {data_dir}/fio-probe",
    )
    (fio_dir / "sync.json").write_text(sync_json, encoding="utf-8")
    (fio_dir / "seq.json").write_text(seq_json, encoding="utf-8")
    subprocess.run(
        [
            "python3", f"{script_dir}/collect-os-telemetry.py", "parse-fio",
            "--sync-json", str(fio_dir / "sync.json"),
            "--seq-json", str(fio_dir / "seq.json"),
            "--output", str(fio_dir / "parsed.json"),
        ],
        check=True,
    )
    parsed_fio = json.loads((fio_dir / "parsed.json").read_text(encoding="utf-8"))
    parsed_fio["id"] = nid
    service_hw.append(parsed_fio)

    service_env.append({
        "id": nid,
        "host_id": kv.get("HOST_ID", ""),
        "arch": kv.get("ARCH", ""),
        "cpu_spec": f"{kv.get('CPU_CORES', '0')} vCPU",
        "cpu_model": kv.get("CPU_MODEL", "unknown"),
        "ram_gib": int(kv.get("RAM_GIB", "0") or 0),
        "disk_spec": cfg.get("disk_spec", "independent-ssd"),
        "instance_sku": cfg.get("instance_sku", "linux-cloud"),
        "kernel": kv.get("KERNEL", ""),
        "mount_fstype": kv.get("FS_TYPE", ""),
        "mount_opts": kv.get("MOUNT_OPTS", ""),
        "nofile_limit": int(kv.get("NOFILE", "0") or 0),
        "binary_sha256": kv.get("WK_SHA", ""),
        "wkcli_sha256": kv.get("CLI_SHA", ""),
        "initial_data_dir_bytes": int((kv.get("DATA_BYTES", "0").split() or ["0"])[0]),
    })

# Measure inter-node RTT between node 1 and node 2.
ping_out = ssh_run(nodes[0]["host"], f"sudo ping -c 30 -i 0.05 {nodes[1]['host']} 2>/dev/null || ping -c 15 -i 0.2 {nodes[1]['host']}")
rtts = []
for line in ping_out.splitlines():
    if "time=" in line:
        try:
            rtts.append(float(line.split("time=", 1)[1].split()[0]))
        except ValueError:
            pass
rtts.sort()
rtt_p50 = round(rtts[len(rtts) // 2], 3) if rtts else 0.0
rtt_p99 = round(rtts[min(len(rtts) - 1, int(len(rtts) * 0.99))], 3) if rtts else 0.0

# Measure inter-node TCP bandwidth using iperf3 on a dedicated port (default 5299)
# so it never collides with WuKongIM's dual-port WebSocket gateway listener on :5201.
iperf_port = int(os.environ.get("WK_PREFLIGHT_IPERF_PORT", "5299") or "5299")
bw_gbps = 0.0
try:
    ssh_run(
        nodes[1]["host"],
        f"command -v iperf3 >/dev/null 2>&1 && iperf3 -s -p {iperf_port} -1 -D >/dev/null 2>&1",
    )
    iperf_out = ssh_run(
        nodes[0]["host"],
        f"iperf3 -c {nodes[1]['host']} -p {iperf_port} -t 5 -J",
    )
    iperf_doc = json.loads(iperf_out)
    bps = float(((iperf_doc.get("end") or {}).get("sum_received") or {}).get("bits_per_second") or 0.0)
    if bps <= 0.0:
        bps = float(((iperf_doc.get("end") or {}).get("sum_sent") or {}).get("bits_per_second") or 0.0)
    if bps > 0.0:
        bw_gbps = round(bps / 1e9, 2)
except Exception:
    bw_gbps = 0.0

load_host_id = subprocess.run(["sh", "-c", "cat /etc/machine-id 2>/dev/null || hostname"], check=True, capture_output=True, text=True).stdout.strip()
load_cli_sha = subprocess.run(["sh", "-c", "sha256sum $(command -v wkcli) | awk '{print $1}'"], check=True, capture_output=True, text=True).stdout.strip()

load_workers_env = []
for idx, lw in enumerate(cfg.get("load_workers") or []):
    lw_host = lw["host"]
    lw_id = lw.get("id", idx + 1)
    lw_out = ssh_run(
        lw_host,
        "set -euo pipefail; "
        "CLI_PATH=$(command -v wkcli || true); "
        "echo HOST_ID=$(cat /etc/machine-id 2>/dev/null || hostname); "
        "echo ARCH=$(uname -m); "
        "echo CPU_CORES=$(nproc); "
        "echo RAM_GIB=$(awk '/MemTotal/{printf \"%d\", ($2+524288)/1024/1024}' /proc/meminfo); "
        "echo NOFILE=$(ulimit -n); "
        "if [ -n \"$CLI_PATH\" ]; then echo CLI_SHA=$(sha256sum \"$CLI_PATH\" | awk '{print $1}'); else echo CLI_SHA=; fi",
    )
    lw_kv = {}
    for line in lw_out.splitlines():
        if "=" in line:
            k, v = line.split("=", 1)
            lw_kv[k] = v.strip()
    load_workers_env.append({
        "id": lw_id,
        "host_id": lw_kv.get("HOST_ID", ""),
        "arch": lw_kv.get("ARCH", ""),
        "cpu_spec": f"{lw_kv.get('CPU_CORES', '0')} vCPU",
        "ram_gib": int(lw_kv.get("RAM_GIB", "0") or 0),
        "nofile_limit": int(lw_kv.get("NOFILE", "0") or 0),
        "wkcli_sha256": lw_kv.get("CLI_SHA", ""),
    })

env_doc = {
    "schema": "wukongim/public-benchmark-env/v1",
    "profile": profile,
    "measured_release_tag": cfg.get("release_tag", "unknown"),
    "bench_date": datetime.now(timezone.utc).strftime("%Y-%m-%d"),
    "github_run_id": cfg.get("github_run_id", "independent-run"),
    "payload_entropy_mode": "high_entropy",
    "payload_size_bytes": 1024,
    "aged_channels": 0,
    "aged_dataset_messages": 0,
    "aged_node_disk_gib": 0.0,
    "aged_dataset_disk_gib": 0.0,
    "slot_replica_n": 3,
    "channel_replica_n": 3,
    "hash_slot_count": 256,
    "token_auth_on": True,
    "service_nodes": service_env,
    "load_node": {
        "host_id": load_host_id,
        "arch": subprocess.run(["uname", "-m"], check=True, capture_output=True, text=True).stdout.strip(),
        "cpu_spec": f"{subprocess.run(['nproc'], check=True, capture_output=True, text=True).stdout.strip()} vCPU",
        "ram_gib": int(subprocess.run(["sh", "-c", "awk '/MemTotal/{printf \"%d\", ($2+524288)/1024/1024}' /proc/meminfo"], check=True, capture_output=True, text=True).stdout.strip() or 0),
        "nofile_limit": int(subprocess.run(["sh", "-c", "ulimit -n"], check=True, capture_output=True, text=True).stdout.strip() or 0),
        "wkcli_sha256": load_cli_sha,
    },
}
if load_workers_env:
    env_doc["load_workers"] = load_workers_env
hw_doc = {
    "schema": "wukongim/public-benchmark-hardware/v1",
    "inter_node_rtt_p50_ms": rtt_p50,
    "inter_node_rtt_p99_ms": rtt_p99,
    "inter_node_bw_gbps": bw_gbps,
    "service_nodes": service_hw,
}
pathlib.Path(output_dir, "env-fingerprint.json").write_text(json.dumps(env_doc, indent=2) + "\n", encoding="utf-8")
pathlib.Path(output_dir, "hardware-baseline.json").write_text(json.dumps(hw_doc, indent=2) + "\n", encoding="utf-8")
print(f"preflight({profile}) completed: {output_dir}/hardware-baseline.json")
PY
