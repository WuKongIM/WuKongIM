#!/usr/bin/env bash
set -euo pipefail

# Unified orchestrator for WuKongIM public benchmark suites.
# Profiles:
#   local-smoke        : fast local single-node cluster end-to-end verification (~45s, zero cloud cost)
#   quick-30m          : 4-host Linux external verification suite (~25-30m)
#   full-qualification : 4-host Linux full certification suite (~3.5h)

usage() {
  cat <<'EOF'
Usage:
  scripts/public-bench/run-public-suite.sh --profile local-smoke --output-dir <dir> [--wukongim-bin <path>] [--wkcli-bin <path>]
  scripts/public-bench/run-public-suite.sh --hosts <hosts.yaml> --output-dir <dir> --profile quick-30m|full-qualification
EOF
}

HOSTS_FILE=""
OUTPUT_DIR=""
PROFILE="quick-30m"
WUKONGIM_BIN="wukongim"
WKCLI_BIN="wkcli"
BASE_PORT=16100
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --hosts) HOSTS_FILE="$2"; shift 2 ;;
    --output-dir) OUTPUT_DIR="$2"; shift 2 ;;
    --profile) PROFILE="$2"; shift 2 ;;
    --wukongim-bin) WUKONGIM_BIN="$2"; shift 2 ;;
    --wkcli-bin) WKCLI_BIN="$2"; shift 2 ;;
    --base-port) BASE_PORT="$2"; shift 2 ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown flag: $1" >&2; usage >&2; exit 2 ;;
  esac
done

[[ -n "$OUTPUT_DIR" ]] || { echo "--output-dir is required" >&2; exit 2; }
mkdir -p "$OUTPUT_DIR/bench-results" "$OUTPUT_DIR/os-telemetry" "$OUTPUT_DIR/configs" "$OUTPUT_DIR/logs"

if [[ "$PROFILE" == "local-smoke" ]]; then
  WORK_ROOT="$OUTPUT_DIR/local-runtime"
  mkdir -p "$WORK_ROOT/data" "$WORK_ROOT/worker" "$WORK_ROOT/scenarios"

  API_PORT=$((BASE_PORT))
  TCP_PORT=$((BASE_PORT + 1))
  WS_PORT=$((BASE_PORT + 2))
  MGR_PORT=$((BASE_PORT + 3))
  CLUSTER_PORT=$((BASE_PORT + 4))
  WORKER_PORT=$((BASE_PORT + 5))

  BENCH_TOKEN="local-bench-token-$(date +%s)"
  WORKER_TOKEN="local-worker-token-$(date +%s)"

  cat >"$WORK_ROOT/wukongim.toml" <<EOF
[node]
id = 1
data_dir = "$WORK_ROOT/data"

[cluster]
id = "public-bench-local-smoke"
listen_addr = "127.0.0.1:$CLUSTER_PORT"
join_token = "local-smoke-join-token"
initial_slot_count = 4
hash_slot_count = 256
slot_replica_n = 1
channel_replica_n = 1
nodes = [{ id = 1, addr = "127.0.0.1:$CLUSTER_PORT" }]

[api]
listen_addr = "127.0.0.1:$API_PORT"
external_tcp_addr = "127.0.0.1:$TCP_PORT"
external_ws_addr = "ws://127.0.0.1:$WS_PORT"

[manager]
listen_addr = "127.0.0.1:$MGR_PORT"
auth_on = true
jwt_secret = "local-smoke-jwt-secret-must-be-long-enough-for-validation-000001"
users = [{ username = "admin", password = "local-smoke-password", permissions = [{ resource = "*", actions = ["*"] }] }]

[gateway]
token_auth_on = true
listeners = [
  { name = "tcp-wkproto", network = "tcp", address = "127.0.0.1:$TCP_PORT", transport = "gnet", protocol = "wkproto" },
  { name = "ws-gateway", network = "websocket", address = "127.0.0.1:$WS_PORT", transport = "gnet", protocol = "wsmux" }
]

[observability]
metrics_enable = true

[plugin]
enable = false

[bench]
api_enable = true
api_token = "$BENCH_TOKEN"
EOF

  SERVER_PID=""
  WORKER_PID=""
  cleanup_local() {
    [[ -n "$WORKER_PID" ]] && kill "$WORKER_PID" >/dev/null 2>&1 || true
    [[ -n "$SERVER_PID" ]] && kill "$SERVER_PID" >/dev/null 2>&1 || true
    wait >/dev/null 2>&1 || true
  }
  trap cleanup_local EXIT

  bash "$SCRIPT_DIR/preflight.sh" \
    --local \
    --output-dir "$OUTPUT_DIR" \
    --wukongim-bin "$WUKONGIM_BIN" \
    --wkcli-bin "$WKCLI_BIN"

  "$WKCLI_BIN" bench report redact-config \
    --input "$WORK_ROOT/wukongim.toml" \
    --output "$OUTPUT_DIR/configs/node-1.redacted.toml"

  "$WUKONGIM_BIN" -config "$WORK_ROOT/wukongim.toml" >"$OUTPUT_DIR/logs/node-1.log" 2>&1 &
  SERVER_PID=$!

  for _ in $(seq 1 60); do
    if curl -fsS "http://127.0.0.1:$API_PORT/readyz" >/dev/null 2>&1; then
      break
    fi
    sleep 0.5
  done
  curl -fsS "http://127.0.0.1:$API_PORT/readyz" >/dev/null

  WK_BENCH_WORKER_TOKEN="$WORKER_TOKEN" \
    "$WKCLI_BIN" bench worker \
    --listen "127.0.0.1:$WORKER_PORT" \
    --work-dir "$WORK_ROOT/worker" >"$OUTPUT_DIR/logs/worker-1.log" 2>&1 &
  WORKER_PID=$!

  for _ in $(seq 1 40); do
    if curl -fsS "http://127.0.0.1:$WORKER_PORT/healthz" >/dev/null 2>&1; then
      break
    fi
    sleep 0.25
  done

  cat >"$WORK_ROOT/scenarios/target.yaml" <<EOF
name: local-smoke-single-node-cluster
api:
  addrs:
    - http://127.0.0.1:$API_PORT
gateway:
  tcp:
    addrs:
      - 127.0.0.1:$TCP_PORT
bench_api:
  enabled: true
  addrs:
    - http://127.0.0.1:$API_PORT
  token: $BENCH_TOKEN
metrics:
  enabled: true
  addrs:
    - http://127.0.0.1:$API_PORT
EOF

  cat >"$WORK_ROOT/scenarios/workers.yaml" <<EOF
workers:
  - id: worker-1
    addr: http://127.0.0.1:$WORKER_PORT
    weight: 1
    control_token: $WORKER_TOKEN
EOF

  run_local_step() {
    local step_name="$1"
    local mode_label="$2"
    local no_persist="$3"
    local rate="$4"
    local report_dir="$OUTPUT_DIR/bench-results/$step_name"
    mkdir -p "$report_dir"

    cat >"$WORK_ROOT/scenarios/$step_name.yaml" <<EOF
version: wkbench/v1
run:
  id: public-smoke-$step_name-$(date +%s)
  warmup: 1s
  duration: 4s
  cooldown: 2s
  fail_fast: true
  report_dir: $report_dir
identity:
  uid_prefix: pbs-$step_name-u
  device_prefix: pbs-d
  client_msg_prefix: pbs-m
  token:
    mode: bench_api
online:
  total_users: 20
  connect_rate: 100/s
  gateway_balance: round_robin
channels:
  profiles:
    - name: person-chat
      channel_type: person
      count: 10
messages:
  payload:
    size_bytes: 1024
    mode: high_entropy
  traffic:
    - name: person-send
      channel_ref: person-chat
      rate_per_channel: $rate/s
      concurrency: 16
      no_persist: $no_persist
      recv_ack: true
      verify:
        recv:
          mode: full
limits:
  hard:
    max_worker_failed: 0
    max_connect_error_rate: 0
    max_sendack_error_rate: 0
    max_recv_verify_error_rate: 0
cleanup:
  enabled: false
EOF

    "$WKCLI_BIN" bench run \
      --target "$WORK_ROOT/scenarios/target.yaml" \
      --workers "$WORK_ROOT/scenarios/workers.yaml" \
      --scenario "$WORK_ROOT/scenarios/$step_name.yaml"

    python3 "$SCRIPT_DIR/summarize-step.py" wkbench-run \
      --report "$report_dir/report.json" \
      --step-name "$step_name" \
      --mode "$mode_label" \
      --offered-qps "$((rate * 10))" \
      --payload-bytes 1024 \
      --clean-step \
      --output "$report_dir/summary.json"
  }

  run_local_step "durable-high-entropy" "durable_1r_local" "false" "10"
  run_local_step "transient-nopersist" "no_persist" "true" "20"

  # Exercise native AI streaming capacity benchmark on the same local cluster.
  # Keep per-node concurrency <= 4 to match message.App.eventNotificationSlots (4/node).
  "$WKCLI_BIN" bench capacity message-event \
    --api "http://127.0.0.1:$API_PORT" \
    --channels 8 \
    --streams-per-channel 1 \
    --lanes-per-stream 2 \
    --deltas-per-lane 3 \
    --concurrency 4 \
    --warm-channels \
    --warm-runtime \
    --report-dir "$OUTPUT_DIR/bench-results/ai-message-event"
  python3 "$SCRIPT_DIR/summarize-step.py" message-event \
    --medium-report "$OUTPUT_DIR/bench-results/ai-message-event/message_event_report.json" \
    --output "$OUTPUT_DIR/bench-results/ai-message-event/summary.json"

  # Exercise native AgentGroup selective wakeup vs broadcast benchmark.
  "$WKCLI_BIN" bench capacity agent-group \
    --api "http://127.0.0.1:$API_PORT" \
    --mode compare \
    --humans 2 \
    --agents 18 \
    --wake-targets 1 \
    --messages 10 \
    --concurrency 4 \
    --report-dir "$OUTPUT_DIR/bench-results/agent-group"
  python3 "$SCRIPT_DIR/summarize-step.py" agent-group \
    --report "$OUTPUT_DIR/bench-results/agent-group/agent_group_report.json" \
    --output "$OUTPUT_DIR/bench-results/agent-group/summary.json"

  # Exercise native WKProto CONNECT + zero-coverage /conversation/list login storm benchmark.
  "$WKCLI_BIN" bench capacity login-storm \
    --api "http://127.0.0.1:$API_PORT" \
    --gateway "127.0.0.1:$TCP_PORT" \
    --run-id "public-smoke-ls" \
    --users 8 \
    --conversations 10 \
    --hidden-conversations 2 \
    --page-size 5 \
    --concurrency 4 \
    --duration 3s \
    --report-dir "$OUTPUT_DIR/bench-results/login-storm/conv50"
  python3 "$SCRIPT_DIR/summarize-step.py" login-storm \
    --conv50-report "$OUTPUT_DIR/bench-results/login-storm/conv50/login_storm_report.json" \
    --output "$OUTPUT_DIR/bench-results/login-storm/summary.json"

  python3 "$SCRIPT_DIR/audit-bundle.py" --bundle-dir "$OUTPUT_DIR"
  python3 "$SCRIPT_DIR/render-public-report.py" \
    --bundle-dir "$OUTPUT_DIR" \
    --templates-dir "$REPO_ROOT/configs/wkbench/public-suite/templates" \
    --render-docs-dir "$OUTPUT_DIR/rendered-docs"
  echo "local-smoke completed cleanly: $OUTPUT_DIR/SUMMARY.md"
  exit 0
fi

# Multi-host cloud execution path (quick-30m / full-qualification).
if [[ -z "$HOSTS_FILE" || ! -f "$HOSTS_FILE" ]]; then
  echo "--hosts <hosts.yaml> is required for profile $PROFILE" >&2
  exit 2
fi
if [[ "$PROFILE" != "quick-30m" && "$PROFILE" != "full-qualification" ]]; then
  echo "unsupported --profile: $PROFILE (expected local-smoke, quick-30m, or full-qualification)" >&2
  exit 2
fi

python3 "$SCRIPT_DIR/orchestrate-multi-host.py" \
  --hosts "$HOSTS_FILE" \
  --output-dir "$OUTPUT_DIR" \
  --profile "$PROFILE"
