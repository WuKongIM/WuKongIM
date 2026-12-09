# wkcli bench

`wkcli bench` is a black-box benchmark driver for WuKongIM. It talks to a running WuKongIM cluster through public HTTP, benchmark-only HTTP, and WKProto gateway endpoints. It does not import server internals or bypass cluster semantics; a single-node deployment is treated as a single-node cluster.

## Commands

```bash
go run ./cmd/wkcli bench <command> [flags]
```

| Command | Purpose |
| --- | --- |
| `worker` | Starts one worker control process. Workers hold WKProto clients and execute assigned workload shards. |
| `worker --mode chat-lifecycle` | Starts one authenticated, generation-fenced chat-lifecycle worker. |
| `host-metrics` | Exposes exact native filesystem size/free metrics for a local lifecycle service node. |
| `soak chat-lifecycle` | Runs a stage-selected two-hour rehearsal or continuous 24-hour qualification/72-hour final flow. |
| `capacity chat-lifecycle` | Searches capacity against the same live dataset after a passing 72-hour final report. |
| `validate` | Loads target, workers, and scenario YAML and validates static config plus deterministic planning. |
| `validate chat-lifecycle` | Strictly validates one formal-profile Soak lifecycle YAML without network access. |
| `doctor` | Validates target and workers, then checks target health, bench API capabilities, worker control APIs, and gateway reachability. |
| `run` | Runs the full coordinator flow: validate, preflight, assign workers, prepare, connect, warmup, run, cooldown, and report. |
| `dev-sim` | Runs a long-lived development simulator that keeps users online and emits low-rate person/group messages. |
| `capacity send` | Searches maximum stable ingress send QPS against already-running target APIs. |
| `capacity hot-channel` | Searches maximum stable ingress QPS for one fixed group channel with configurable sender fan-in. |
| `capacity activate-channels` | Activates a fixed number of group channels through real SEND traffic, holds them live, and probes Channel runtime state. |
| `capacity message-event` | Runs fixed-shape `/message/event` stream pressure, captures message event metrics, and writes a report. |
| `capacity agent-group` | Benchmarks `ChannelTypeAgentGroup = 12` Selective Wakeup (`wakeUids`) vs Broadcast (`wakeAll`) over JSON-RPC WebSockets with leak/completeness gates and Prometheus deltas. |
| `metrics classify` | Compares before/after Prometheus snapshots and prints gateway, Controller Raft, Channel runtime, and storage attribution hints. |
| `report local-chat-lifecycle-step` | Classifies one non-formal local lifecycle rate step from closed evidence. |
| `report chat-lifecycle-timeline` | Reduces typed worker cuts and wrapper boundaries into bounded UTC JSON/TSV evidence. |
| `report chat-lifecycle-cut-query` | Reads the latest complete typed worker cut after a byte cursor for live threshold watchers. |
| `report redact-config` | Parses a WuKongIM TOML file, rejects unknown keys, and writes a private diagnostic copy using the canonical schema sensitivity policy. |

Exit codes are stable: `0` success, `1` config validation failure, `2`
preflight failure, `3` hard limit failure, `4` worker failure, `5` target
unavailable, and `6` internal failure. Chat-lifecycle additionally uses `7`
for product failure, `8` for invalid harness evidence, `9` for infrastructure
failure, and `130` for a coordinated operator stop.

## Target Requirements

The target WuKongIM process must expose the normal health/readiness endpoints and the benchmark API:

- `GET /healthz`
- `GET /readyz`
- `GET /bench/v1/capabilities`
- `GET /bench/v1/capacity-target`
- `GET /bench/v1/snapshot`
- `POST /bench/v1/users/tokens`
- `POST /bench/v1/channels`
- `POST /bench/v1/channels/subscribers`

Enable the server-side bench API in `wukongim.toml` before running wkbench:

```toml
[bench]
api_enable = true
```

The current bench API is intended for controlled benchmark environments. Do not expose `/bench/v1/*` on public networks.

`capacity message-event` and `capacity agent-group` are the exceptions: they use only public HTTP (`/user/token`, `/route`, `/channel`, `/channel/subscriber_add`, `/message/send`, `/message/event`), JSON-RPC 2.0 WebSocket, and `/metrics` endpoints. They do not require `/bench/v1/*`, but they should still be run only against controlled benchmark clusters because they mutate generated channels and messages.

## Minimal Workflow

Start one or more workers first:

```bash
WK_BENCH_WORKER_TOKEN=worker-secret \
  go run ./cmd/wkcli bench worker \
  --listen 127.0.0.1:19090 \
  --work-dir ./tmp/wkbench-worker-a
```

Validate local files without network checks:

```bash
go run ./cmd/wkcli bench validate \
  --target ./target.yaml \
  --workers ./workers.yaml \
  --scenario ./scenario.yaml
```

Run network preflight checks:

```bash
go run ./cmd/wkcli bench doctor \
  --target ./target.yaml \
  --workers ./workers.yaml \
  --scenario ./scenario.yaml
```

Run the benchmark:

```bash
go run ./cmd/wkcli bench run \
  --target ./target.yaml \
  --workers ./workers.yaml \
  --scenario ./scenario.yaml
```

For large runs with intentionally slow connection ramps, raise the coordinator
phase poll margin:

```bash
go run ./cmd/wkcli bench run \
  --target ./target.yaml \
  --workers ./workers.yaml \
  --scenario ./scenario.yaml \
  --phase-poll-timeout 30s
```

The connect phase waits for this base timeout plus `total_users/connect_rate`.

For a compiled binary, replace `go run ./cmd/wkcli bench` with the binary path followed by `bench` (for example, `/usr/bin/wkcli bench`).

## Chat Lifecycle Soak

The reviewed profile is
`configs/wkbench/chat-lifecycle/formal.yaml`: three service nodes, three
workers, one coordinator, 12 logical Slot Raft Groups over 256 physical hash
slots, replicas `3/3`, 10,000 online users, and one global 2,000 SEND/s budget.
Every login performs a fresh product `/conversation/list` pass with
`completed_coverage=0`, an empty initial cursor, all pages through `done=true`,
with whole-page failure and unchanged-request retries. No cursor or coverage is retained.
The independent proof leases one fixed, Slot-balanced cohort of 1,200 real
person channels after five active minutes and follows their natural
hot-to-cold-to-reheat transitions without a control-plane eviction.
`configs/wkbench/chat-lifecycle/rehearsal.yaml` changes only the run identity
and evidence stage. It ends two hours after every online user has completed
CONNECT plus a new zero-coverage full sync and all workers accept the first
global 2,000 SEND/s grant. A healthy result is `rehearsal_pass`; it is never a
72-hour formal pass.

Credentials are supplied only through `WK_BENCH_API_TOKEN` and
`WK_BENCH_WORKER_TOKEN`, or through the owner-only token-file variables listed
in `configs/wkbench/chat-lifecycle/README.md`. They never enter YAML, worker
assignments, snapshots, or reports.

Run formal soak only after replacing every `.invalid` endpoint and preparing
at least 1,000,000,000,000 bytes on each service data filesystem:

```bash
wkcli bench soak chat-lifecycle \
  --config configs/wkbench/chat-lifecycle/formal.yaml \
  --output-dir /secure/reports/chat-lifecycle
```

The 24-hour qualification is non-terminal and traffic continues in the same
generation. At 72 hours the coordinator stops all workers before freezing the
final metadata-create equality and report. Free space below 5 percent causes a
coordinated infrastructure stop. There is no resume: a process crash, config
change, Slot migration, disk expansion, or failed worker requires a new run ID
and fresh data directories.

During the measured run, the output directory contains an atomically replaced
`diagnostic-status.json`. It reports all three workers' current online,
starting, closing, and traffic-ready counts; fixed connection-close reasons;
and a bounded recent transition log. `wkcli bench` also emits one compact
`wkbench.chat_lifecycle.worker_status_cut` JSON line per evidence cut to
standard error. That line also carries checked aggregate message counters and
the terminal reason breakdown, including retry exhaustion by attempt timeout,
local admission, transport error, or retryable SENDACK. Both surfaces are identity-free and are intended for live
Analysis MCP diagnosis before the terminal report exists.

For a bounded local native-process shakeout:

```bash
export WK_BENCH_API_TOKEN='local-bench-secret'
export WK_BENCH_WORKER_TOKEN='local-worker-secret'
scripts/run-wukongim-three-node-chat-lifecycle-shakeout.sh \
  --run-dir "$PWD/tmp/chat-lifecycle-shakeout" \
  --stop-after 120
```

The helper owns a fresh run directory, three services, three workers, three
filesystem metric endpoints, the coordinator, PID files, logs, and graceful
cleanup. It intentionally enforces the same 5-percent free-space gate; a host
that cannot satisfy it is a valid `disk_free` preflight result, not a passing
soak. See
`docs/superpowers/runbooks/2026-08-04-chat-lifecycle-soak.md` for formal host,
security, monitoring, evidence, and capacity procedures.

Local diagnostics consume the coordinator's mixed log without text matching.
The batch reducer strictly decodes only the exact run's
`wkbench.chat_lifecycle.worker_status_cut` records and combines them with the
wrapper's UTC boundary TSV:

```bash
wkcli bench report chat-lifecycle-timeline \
  --worker-log ./tmp/chat-lifecycle-shakeout/logs/coordinator.log \
  --boundary-timeline ./tmp/chat-lifecycle-shakeout/evidence/timeline.tsv \
  --run-id local-chat-lifecycle-shakeout \
  --offered-rate 1000 \
  --minimum-throughput-percent 90 \
  --output-json ./tmp/chat-lifecycle-shakeout/evidence/unified-timeline.json \
  --output-tsv ./tmp/chat-lifecycle-shakeout/evidence/unified-timeline.tsv
```

The JSON uses `wukongim/chat-lifecycle-unified-timeline/v1`. It marks incomplete
phase windows and brackets the first same-phase interval whose trigger is
`actual_offered_ratio` or `terminal_product_failure`. Qualification establishes
the measured baseline, so a warmup cut is never compared with a measured cut;
cleanup underdelivery is never an ACK-ratio trigger. The output also reports
retry and shutdown amplification. Snapshot and compaction overlap stay
explicitly `unknown` when no typed source proves them.

`actual_offered_ratio` uses acknowledged SENDs divided by the configured
offered rate multiplied by the exact interval duration. It deliberately does
not use acknowledged divided by dispatched SENDs: a saturated generator or
send path can acknowledge every dispatched message while still producing far
less than the offered rate.

A live watcher can advance only over complete log lines. If the final line is
partial, `next_cursor` remains at its beginning and `partial_line` is true. A
subsequent query passes both that cursor and the prior query document; the next
document then contains `previous_cut` and `latest_cut` for the same interval
test without rescanning the log:

```bash
wkcli bench report chat-lifecycle-cut-query \
  --worker-log ./tmp/chat-lifecycle-shakeout/logs/coordinator.log \
  --run-id local-chat-lifecycle-shakeout \
  --cursor 0 \
  --offered-rate 1000 \
  --output ./tmp/chat-lifecycle-shakeout/evidence/latest-worker-cut.json

wkcli bench report chat-lifecycle-cut-query \
  --worker-log ./tmp/chat-lifecycle-shakeout/logs/coordinator.log \
  --run-id local-chat-lifecycle-shakeout \
  --cursor "$NEXT_CURSOR" \
  --previous-query ./tmp/chat-lifecycle-shakeout/evidence/latest-worker-cut.json \
  --offered-rate 1000 \
  --output ./tmp/chat-lifecycle-shakeout/evidence/next-worker-cut.json
```

## Capacity Send

`capacity send` connects to already-running WuKongIM API nodes, discovers
gateway TCP addresses through `/bench/v1/capacity-target`, starts a temporary
local worker, and searches for maximum stable ingress send QPS.

```bash
wkcli bench capacity send \
  --api http://127.0.0.1:15001,http://127.0.0.1:15002,http://127.0.0.1:15003
```

The command does not start Docker Compose services, build images, stop nodes, or
clean data directories. Enable `WK_BENCH_API_ENABLE=true` and configure
`WK_EXTERNAL_TCPADDR` on each target node so the capacity target endpoint returns
host-reachable gateway addresses.

Useful tuning flags:

```bash
wkcli bench capacity send \
  --api http://127.0.0.1:15001,http://127.0.0.1:15002,http://127.0.0.1:15003 \
  --profile mixed \
  --start-qps 100 \
  --max-qps 5000 \
  --stable-p99 200ms \
  --duration 30s \
  --group-members 10
```

To isolate one hot logical channel, use `capacity hot-channel`. It prepares one
group channel and spreads sends across the configured online sender set:

```bash
wkcli bench capacity hot-channel \
  --api http://127.0.0.1:5001 \
  --gateway 127.0.0.1:5100 \
  --senders 64 \
  --start-qps 1000 \
  --max-qps 50000 \
  --duration 30s \
  --stable-p99 200ms
```

`capacity hot-channel` is intended for `SEND -> SENDACK` hot-write capacity.
Timed run windows stop scheduling new messages when the window expires, so
overloaded attempts show lower actual QPS instead of silently extending the
measured run to drain the whole offered schedule.

## Capacity Activate Channels

`capacity activate-channels` is the preferred proof for simultaneous live
Channel runtime channel cardinality. It prepares group metadata through the bench API,
opens a bounded online user pool, sends exactly one WKProto group SEND per
generated channel during the activation window, holds the cluster, then probes
runtime state on every target API node.

```bash
wkcli bench capacity activate-channels \
  --api http://127.0.0.1:5011,http://127.0.0.1:5012,http://127.0.0.1:5013 \
  --gateway 127.0.0.1:5111,127.0.0.1:5112,127.0.0.1:5113 \
  --channels 10000 \
  --users 1000 \
  --activation-window 120s \
  --activation-concurrency 512 \
  --stable-p99 2s \
  --report-dir ./tmp/wkbench-activate-channels
```

The defaults focus on channel cardinality rather than connection-burst stress:
10,000 group channels, 1,000 online users, `--connect-rate 500`, and a 120 second
activation window. Raise `--users` or `--connect-rate` only when the experiment
intentionally includes gateway connection pressure. Tighten `--stable-p99`, for
example to `200ms`, when the run is meant to prove a strict cold-activation
latency SLA rather than live-channel cardinality.

For local `cmd/wukongim` three-node runs, prefer
`scripts/bench-wukongim-three-nodes-10kch.sh`. It wraps this command and
collects node logs, Prometheus snapshots plus per-node classification files,
pprof, and server process CPU/memory samples under `resources/`. The referenced
three-node configs use three initial physical Slots so cold channel metadata
creation is distributed across the local cluster instead of one Slot Raft group.
The activation report includes per-node active runtime distribution
(`active_leader`, `active_follower`, and `follower_parked`); on multi-node
targets, `active_leader_single_node` marks samples where all active leaders
landed on one node instead of a distributed topology.

For connection-route presence checks, use
`scripts/bench-wukongim-three-nodes-presence.sh`. It starts the same local
three-node cluster, runs a connection-only wkbench scenario with heartbeat
pings, polls `/bench/v1/presence/snapshot` while the run is active, and
validates the live peak for owner-active count, authority-active count, pending
count, hash-slot totals, touch count, and TTL expiry count. The final
`report.json` is still used for workload status and error-rate gates.

The per-node classification files include Controller Raft Step queue pressure
plus Channel runtime cold-activation stage p99s:
`channel_meta_resolve_p99_seconds`, `channel_meta_slot_read_p99_seconds`,
`channel_meta_create_build_p99_seconds`,
`channel_meta_create_propose_p99_seconds`,
`channel_meta_create_propose_local_p99_seconds`,
`channel_meta_create_propose_forward_p99_seconds`,
`channel_meta_create_slot_propose_submit_p99_seconds`,
`channel_meta_create_slot_propose_wait_p99_seconds`,
`channel_meta_create_slot_control_wait_p99_seconds`,
`channel_meta_create_slot_raft_commit_wait_p99_seconds`,
`channel_meta_create_slot_fsm_apply_p99_seconds`,
`channel_meta_create_slot_fsm_commit_p99_seconds`,
`channel_meta_create_slot_mark_applied_p99_seconds`,
`channel_meta_create_write_p99_seconds`,
`channel_meta_final_read_p99_seconds`, `channel_meta_apply_p99_seconds`,
`channel_runtime_append_p99_seconds`,
`channel_runtime_append_reserve_wait_p99_seconds`,
`channel_runtime_append_submit_p99_seconds`, and
`channel_runtime_append_wait_p99_seconds`,
`channel_append_batch_wait_p99_seconds`, and
`channel_append_batch_records_p50`,
`channel_append_store_wait_p99_seconds`, and
`channel_append_post_store_commit_wait_p99_seconds`. Quorum post-store
breakdown is reported as
`channel_append_quorum_follower_pull_wait_p99_seconds`,
`channel_append_quorum_ack_offset_wait_p99_seconds`,
`channel_append_quorum_hw_advance_wait_p99_seconds`, and
`channel_append_quorum_final_complete_p99_seconds`. Follower replication
breakdown is reported as
`channel_replication_follower_pull_hint_to_submit_p99_seconds`,
`channel_replication_follower_pull_rpc_p99_seconds`,
`channel_need_meta_pull_rpc_p99_seconds`,
`channel_replication_follower_store_apply_p99_seconds`, and
`channel_replication_follower_apply_to_ack_return_p99_seconds`.
Leader-side PullBatch shape and wait breakdown is reported as
`channel_pull_batch_items_p50`, `channel_pull_batch_items_p99`,
`channel_pull_batch_records_p50`, `channel_pull_batch_records_p99`,
`channel_pull_batch_payload_bytes_p50`,
`channel_pull_batch_payload_bytes_p99`,
`channel_pull_batch_submit_p99_seconds`,
`channel_pull_batch_await_p99_seconds`,
`channel_pull_batch_max_sequential_await_p99_seconds`, and
`channel_pull_batch_total_p99_seconds`. `max_sequential_await` is the longest
single blocking `Await` call in collection order; it is not an end-to-end
per-Future latency measurement. RPC worker admission-to-subgroup-start p99 is
reported as `channel_worker_rpc_queue_wait_p99_seconds`; it includes any wait
behind an earlier subgroup in the same collected execution window.
Leader-side single-item breakdown is reported as
`channel_leader_pull_mailbox_wait_p99_seconds`,
`channel_leader_pull_ack_apply_p99_seconds`,
`channel_leader_pull_handler_p99_seconds`,
`channel_leader_pull_completed_waiters_p50`, and
`channel_leader_pull_completed_waiters_p99`. Mailbox wait includes earlier
reactor work rather than only channel-buffer occupancy. Handler time is the
synchronous EventPull handler; a cache miss excludes the asynchronous store-read
worker and later completion. These leader Pull fields are deterministic
one-in-sixteen samples of Pull op IDs.
PendingMeta bootstrap counters are reported as
`channel_pending_meta_current_max`,
`channel_pending_meta_created_count`,
`channel_pending_meta_converted_count`,
`channel_pending_meta_released_count`, and release-class counters such as
`channel_pending_meta_timeout_release_count`. NeedMeta pull counters are
reported as `channel_need_meta_pull_submitted_count`,
`channel_need_meta_pull_ok_count`, `channel_need_meta_pull_retry_count`,
`channel_need_meta_pull_err_count`, and stable error-class counters such as
`channel_need_meta_pull_not_ready_err_count`,
`channel_need_meta_pull_not_replica_err_count`, and
`channel_need_meta_pull_timeout_err_count`. PullHint
result counters are reported as `channel_pull_hint_submitted_count`,
`channel_pull_hint_ok_count`, `channel_pull_hint_err_count`, and the stable
error-class counters such as `channel_pull_hint_stale_meta_err_count`,
`channel_pull_hint_channel_not_found_err_count`,
`channel_pull_hint_not_ready_err_count`, and
`channel_pull_hint_canceled_err_count`,
`channel_pull_hint_timeout_err_count`,
`channel_pull_hint_remote_err_count`, and
`channel_pull_hint_other_err_count`. Receiver-side PullHint stage errors are
reported as counters such as
`channel_pull_hint_receive_meta_resolve_err_count`,
`channel_pull_hint_receive_meta_hint_ok_count`,
`channel_pull_hint_receive_meta_validate_err_count`,
`channel_pull_hint_receive_meta_apply_err_count`,
`channel_pull_hint_receive_submit_err_count`,
`channel_pull_hint_receive_await_err_count`, and
`channel_pull_hint_receive_channel_not_found_err_count`; `meta_hint` means the
follower used leader-carried metadata while its local metadata read path was
still catching up. Use these counters to separate
control-plane Step backpressure, Slot metadata reads, missing metadata
placement/build, Slot metadata local vs forwarded proposals, Slot metadata
proposal submit, Slot metadata proposal wait, Slot scheduler/control wait, Raft
commit wait, FSM apply, FSM Pebble commit, MarkApplied persistence, final
rereads, runtime create/apply, append admission, reactor mailbox submit, append
future wait, append batching behavior, durable append wait, post-store
local/quorum commit wait, the follower pull/AckOffset/HW/final-completion split,
the follower-side hint/pull/apply/ack-return split, PendingMeta/NeedMeta
bootstrap health, and PullHint send/receive/error structure
before looking at pprof.

## Capacity Message Event

`capacity message-event` targets the migrated message event stream path through
public HTTP APIs. It creates generated group channels, sends stream base
messages through `/message/send`, sends cache-only `stream.delta` events, then
completes each stream with one `stream.finish`. It captures `/metrics` before
and after the run and writes `message_event_report.json` plus `summary.md`.

Small smoke run:

```bash
wkcli bench capacity message-event \
  --api http://127.0.0.1:5001 \
  --report-dir ./tmp/wkbench-message-event
```

Manual high-cardinality run:

```bash
wkcli bench capacity message-event \
  --api http://127.0.0.1:5011,http://127.0.0.1:5012,http://127.0.0.1:5013 \
  --run-id message-event-100k \
  --channels 100000 \
  --streams-per-channel 1 \
  --lanes-per-stream 2 \
  --deltas-per-lane 4 \
  --payload-bytes 128 \
  --concurrency 4096 \
  --request-timeout 15s \
  --report-dir ./tmp/wkbench-message-event-100k
```

Use `--warm-channels` when the experiment should exclude generated `/channel`
setup from the measured before/after metrics window. Use `--warm-runtime` with
it when the experiment should also exclude first-append Channel runtime
activation: the runner sends one normal non-stream message per generated
channel before the before snapshot, then measures only stream base, delta, and
finish traffic.

For local `cmd/wukongim` three-node runs, prefer
`scripts/bench-wukongim-three-nodes-message-event.sh`. It starts the local
cluster, builds `wkcli bench` when needed, runs `capacity message-event`, and
collects node logs, Prometheus before/after snapshots, during-run metrics
samples, per-node `metrics classify` output, pprof snapshots, and server
process CPU/memory samples:

```bash
scripts/bench-wukongim-three-nodes-message-event.sh \
  --profile medium \
  --warm-channels \
  --warm-runtime
```

The script profiles are:

| Profile | Channels | Streams | Delta events | Purpose |
| --- | ---: | ---: | ---: | --- |
| `smoke` | 32 | 64 | 512 | Fast local evidence loop. |
| `medium` | 1,000 | 2,000 | 16,000 | Baseline with cold-start noise removed by `--warm-channels`. |
| `pressure` | 10,000 | 20,000 | 160,000 | Larger pressure sample before tuning storage or cache internals. |

Concurrency is across streams. Within a stream the runner keeps
`base -> deltas -> finish` order so the test exercises the Slot-leader stream
cache instead of racing finish ahead of cached deltas. Expected durable proposal
count is the finished stream count; expected durable event count is
`streams * (lanes_per_stream + 1)` because repeated deltas compact into one
durable lane event per lane when `stream.finish` flushes the batch.

The report has hard gates for `cache == delta_events`,
`finish_batch proposals == streams`, zero request errors, zero cache misses, and
zero message-event backpressure. A gate failure makes the command fail even when
individual HTTP requests returned success.

The report and `metrics classify` include the message event gauges and counters:
`message_event_stream_cache_sessions_max`,
`message_event_stream_cache_open_lanes_max`,
`message_event_stream_cache_payload_bytes_max`,
`message_event_append_count{path=...}`,
`message_event_append_count{event_type=...}`,
`message_event_append_count{result=...}`,
`message_event_propose_count{path=...}`,
`message_event_propose_p99_seconds{path=...}`,
`message_event_append_stage_p99_seconds{path=...,stage=...}`,
`message_event_propose_stage_p99_seconds{path=...,stage=...}`,
`message_event_propose_batch_events_p50{path=...}`,
`message_event_propose_batch_events_p99{path=...}`,
`message_event_backpressured_count`, and
`message_event_cache_miss_count`.

## AgentGroup Selective Wakeup vs Broadcast Benchmark

`capacity agent-group` benchmarks `ChannelTypeAgentGroup = 12` Selective Wakeup (`wakeUids`) against full Broadcast (`wakeAll: true`) over real JSON-RPC 2.0 WebSocket sessions (up to the 1,024-member ceiling).

```bash
wkcli bench capacity agent-group \
  --api http://127.0.0.1:5001 \
  --mode compare \
  --humans 10 \
  --agents 490 \
  --wake-targets 1 \
  --messages 200 \
  --concurrency 8 \
  --report-dir ./tmp/wkbench-agent-group
```

Each phase validates hard gates for zero send errors, 100% expected client delivery completeness, zero duplicate deliveries, zero untargeted agent leaks (in `selective` mode), and exact server-side Prometheus recipient deltas (`wukongim_agent_group_delivery_recipients_total{scope="group",outcome="delivered|skipped_targeted"}`), alongside Go allocator deltas (`go_memstats_alloc_bytes_total`, `go_memstats_mallocs_total`). Reports are persisted to `agent_group_report.json` and `summary.md`.

## Compose Development Simulator

The Docker Compose development cluster can start an optional simulator service named `wk-sim`:

```bash
docker compose --profile dev-sim up -d --build
curl http://127.0.0.1:19091/status
docker compose logs -f wk-sim
```

Plain `docker compose up -d` does not start the simulator. The `dev-sim` profile must be enabled explicitly.

To verify the local Compose stack end to end, run:

```bash
scripts/dev-sim-compose-smoke.sh
```

The script retries transient `docker compose up --build` failures, waits for
`wk-sim` to report running traffic, and checks recent node/simulator logs for
panic markers.

The service runs:

```bash
wkcli bench dev-sim --config /etc/wkbench/dev-sim.yaml
```

For local non-Docker runs:

```bash
GOWORK=off go run ./cmd/wkcli bench dev-sim --config ./docker/sim/dev-sim.yaml
```

Status endpoints:

- `GET http://127.0.0.1:19091/healthz`
- `GET http://127.0.0.1:19091/status`

Safe tuning environment variables:

| Variable | Meaning |
| --- | --- |
| `WK_SIM_USERS` | Total generated online user pool. |
| `WK_SIM_PERSON_CHANNELS` | Number of one-to-one channels. |
| `WK_SIM_GROUP_CHANNELS` | Number of group channels. |
| `WK_SIM_GROUP_MEMBERS` | Members per group channel. |
| `WK_SIM_RATE` | Per-channel person and group send rate, for example `0.5/s`. |
| `WK_SIM_TRAFFIC_CONCURRENCY` | Maximum concurrent send+sendack operations per traffic stream. |
| `WK_SIM_VERIFY_RECV` | Receive verification mode, for example `none` or `sampled`. |
| `WK_SIM_UID_PREFIX` | Prefix for generated simulator user IDs. |

The Compose profile sets high local-debug defaults: `1000` users, `500` person
channels, `500` group channels, `10` members per group, `0.25/s` per channel,
`128` traffic concurrency, and `WK_SIM_VERIFY_RECV=none`. That targets roughly
`250` ingress messages per second before group fanout and avoids receive checks
throttling local send pressure. Override the same `WK_SIM_*` variables to lower
or raise the workload; use `WK_SIM_VERIFY_RECV=sampled` when sampled receive
verification is needed.

The simulator stays within wkbench's black-box boundary: it prepares data through `/bench/v1/*` and sends messages through WKProto gateways. It does not import server internals or bypass cluster paths.

The opt-in e2e smoke starts a real three-node cluster and checks that `dev-sim`
reaches `running` with connected users and non-zero traffic:

```bash
GOWORK=off go test -tags=e2e ./test/e2e/bench/devsim_smoke -count=1
```

## Example `target.yaml`

```yaml
name: local-single-node-cluster
api:
  addrs:
    - http://127.0.0.1:5001
gateway:
  tcp:
    addrs:
      - 127.0.0.1:5100
bench_api:
  enabled: true
  addrs:
    - http://127.0.0.1:5001
  token: bench-secret
metrics:
  enabled: false
  addrs: []
```

`bench_api.addrs` is optional. When it is empty, wkbench uses `api.addrs` for bench API requests.

## Example `workers.yaml`

```yaml
workers:
  - id: worker-a
    addr: http://127.0.0.1:19090
    weight: 1
    control_token: worker-secret
```

For local experiments only, a worker may be started with `--insecure-control`; then set `insecure_control: true` and omit `control_token` in `workers.yaml`.

## Example `scenario.yaml`

```yaml
version: wkbench/v1
run:
  id: smoke-001
  warmup: 1s
  duration: 5s
  cooldown: 1s
  fail_fast: true
  report_dir: ./tmp/wkbench-reports/smoke-001
identity:
  uid_prefix: bench-u
  device_prefix: bench-d
  client_msg_prefix: bench-msg
  token:
    mode: bench_api
online:
  total_users: 100
  connect_rate: 50/s
  gateway_balance: round_robin
channels:
  profiles:
    - name: person-chat
      channel_type: person
      count: 10
    - name: small-group
      channel_type: group
      count: 5
      members:
        count: 20
        overlap: allowed
      online:
        member_ratio: 1
      shard:
        mode: hash
      prepare:
        subscribers_batch_size: 1000
messages:
  payload:
    size_bytes: 128
    mode: deterministic
  traffic:
    - name: person-send
      channel_ref: person-chat
      rate_per_channel: 1/s
      recv_ack: true
      verify:
        recv:
          mode: full
    - name: group-send
      channel_ref: small-group
      rate_per_channel: 1/s
      recv_ack: true
      verify:
        recv:
          mode: sampled
          sample_size_per_message: 1
limits:
  hard:
    max_worker_failed: 0
    max_connect_error_rate: 0
    max_sendack_error_rate: 0
    max_recv_verify_error_rate: 0
cleanup:
  enabled: false
```

Durations use Go duration syntax such as `500ms`, `1s`, or `2m`. Rates use `<number>/s`, for example `100/s` or `12.5/s`.

## Scenario Notes

- `online.total_users` is the generated identity pool. Person channels reserve two users per channel. Group member ranges may share this pool when `members.overlap: allowed`.
- Person profiles generate deterministic one-to-one channel IDs from the sender and recipient UID pair.
- Group profiles support normal hashed channel ranges and the `split_members_and_traffic` mode for one very large group. In split mode, exactly one logical group channel is split across workers by member ranges and traffic partitions.
- Multiple `messages.traffic` entries may target the same channel profile. Each traffic entry uses its own `rate_per_channel`.
- `verify.recv.mode: full` verifies every expected recipient in the workload shard. `sampled` verifies a deterministic recipient sample. Empty mode disables receive verification.
- `identity.token.mode: bench_api` prepares benchmark user tokens through `/bench/v1/users/tokens`. Empty or `none` uses empty tokens.

## Report Output

When `run.report_dir` is set, wkbench writes a report directory containing:

- `scenario.yaml`, `target.yaml`, and `workers.yaml`: copied effective inputs.
- `plan.json`: deterministic worker assignment.
- `report.json`: machine-readable verdict, summary, limits, metrics, and errors.
- `diagnostic-summary.json`: bounded, redacted machine contract with actual phase windows and structured worker failures, including assignment and report-collection failures that occur outside workload phases.
- `summary.md`: human-readable summary.
- `workers/`: raw worker reports.
- `metrics/` and `errors/`: jsonl details for metrics and error samples.

## Development Checks

Useful commands while changing wkbench:

```bash
GOWORK=off go test ./internal/bench/... ./cmd/wkcli/internal/benchmark -count=1
GOWORK=off go test ./cmd/wkcli/internal/benchmark -run TestWkbenchDoesNotImportServerInternals -count=1
GOWORK=off go test -tags=e2e ./test/e2e/bench/wkbench_smoke -count=1
```

Keep `cmd/wkcli/internal/benchmark` as a thin CLI over `internal/bench`. Do not import WuKongIM server internals into wkbench; use `internal/bench/target` and WKProto clients as black-box boundaries.

### Private driver diagnostic opt-in

For local diagnosis only, `WK_CHAT_LIFECYCLE_DRIVER_DIAGNOSTICS=1` (or `true`)
enables the first 16 fresh-dispatch deadline timing prefixes per worker
generation. The default is disabled (`0`, `false`, or unset); other values
fail before worker start. Additional enabled clock reads can perturb timing.
The terminal `driver-diagnostics.json` sidecar contains only bounded numeric
phase evidence and closed operation names. It does not change workload TOML,
10,000 online / 2,000 SEND/s / 256 slots, deadlines, native evidence or gates.
Absent diagnostics provide no cause attribution. Worker protocol v16 is
required on both coordinator and workers.

The optional `yield_wall` child freezes only completed calls to the existing
owner fairness `Gosched` before that same dispatch miss: `count`, independent
monotonic `wall_nanos`, and `clock_valid`. Missing data is unknown; invalid
clock readings retain the count with unknown wall, not measured zero. These
two additional reads per yield occur only with driver diagnostics enabled and
while its original retention remains open. They do not enable tracing or CPU
profiling, change the fairness quantum or use the business clock. The interval
overlaps the original `residual`; do not add them, subtract across clock domains,
or interpret yield wall as Runnable time or actor CPU. Records and final copies
remain bounded and independent. Use the same source on coordinator and workers:
the reader accepts legacy absent diagnostic fields, while older worker peers
are rejected at preflight. Enabling diagnostics leaves native counters unchanged;
malformed optional diagnostic children are discarded independently.

Protocol v16 also retains exact configured hot-SENDACK threshold counts beside
the unchanged sixteen-bucket histogram. A 600ms P99 limit therefore uses real
ACK durations, with the same 1s P99.9 and independent 2s first-attempt wait.
Missing or inconsistent exact counts cannot qualify an in-between limit;
historical 400ms evidence retains its original exact histogram boundary.

For the separate bounded attempt diagnostic, set `WK_CHAT_LIFECYCLE_ATTEMPT_LINK_DIAGNOSTICS=1` (or `true`) on each worker process and opt the product into `diagnostics.attempt_link_enable`. Empty/`0`/`false` disables this private worker option; other values fail configuration. The driver option does not enable it. The existing live cuts and final cut may export `attempt-link-diagnostics.json` (at most64KiB) with the first16 confirmed-late original attempt keys per worker generation. This optional evidence preserves native reportv7, Evidencev3, counters, retry/deadline behavior and all original gates. Missing/reused connection identity, multiple Gateway invocations or expired samples remain unknown; a normal WriteFrame callback is not flush or client receipt. Diagnostic CPU/memory/control-response overhead remains a confound.

### Private Linux driver CPU bounds

Set `WK_CHAT_LIFECYCLE_DRIVER_CPU_DIAGNOSTICS=1` (or `true`) together with
`WK_CHAT_LIFECYCLE_DRIVER_DIAGNOSTICS=1` on a Linux worker. Unset, `0` and
`false` disable it; other values, a missing driver opt-in, or an unsupported
platform fail startup. Default-off mode performs no CPU-clock reads.

Each admitted owner turn samples Linux MONOTONIC / PROCESS_CPUTIME_ID /
MONOTONIC once at entry and once at its first original code37/38 dispatch miss.
At most16 failed turns are retained per generation; saturation stops clock
sampling. Repeated misses in one turn do not consume additional slots. This
observation adds syscalls and can perturb timing, so it is diagnostic evidence.

The CPU delta includes every thread, other goroutines and GC. It bounds actor
CPU in the enclosed work interval; it is not actor-only CPU. A small delta
does not distinguish a lock wait from OS/VM descheduling. Parallel threads may
produce process CPU greater than elapsed wall time. Owner-entry sampling starts
after caller admission and session expiry; it cannot attribute CPU to those
earlier wall intervals. Failed reads, negative or
regressing clocks, and clock brackets wider than1ms retain `unknown` plus
their original numeric bounds. The1ms diagnostic-quality bound does not
change any workload deadline or acceptance threshold.

An existing absolute, non-symlink `--work-dir` is required. The worker creates
a new private `driver-cpu` directory. After Engine join, a nonblocking channel
offers one detached report to the process exporter. Its first report contains
hashed run/assignment fences, worker/generation and bounded numeric records;
`diagnostics.partial` becomes `diagnostics.json` only after a complete write
and close. Output is at most64KiB and private. Existing output is never reused.
Stop, Snapshot and process exit never join diagnostic IO. Missing or partial
output remains unknown. This sidecar does not enter protocol15, native
Report v7, Evidence v3, counters, deadlines, retry rules or gates.

### Private worker runtime trace

For a separate local runtime diagnostic, set
`WK_CHAT_LIFECYCLE_RUNTIME_TRACE=1` (or `true`) on each chat-lifecycle worker.
Empty/`0`/`false` disables it; every other value fails before worker Serve.
The driver and attempt options do not enable it. Enabled mode requires an
existing absolute `--work-dir` and creates a new private `runtime-trace`
directory; existing diagnostic output or a symlink used as the work directory
is rejected. Trusted ancestor aliases such as macOS `/tmp` remain usable.

The first authenticated, current, valid Snapshot GET or Checkpoint POST with
harness failures asks one process-owned exporter to retain its recent Go
runtime trace. The coordinator uses Checkpoint POSTs for periodic and terminal
evidence. This also covers tick/Advance failures and cached final Snapshot GETs. The notification
runs outside the lifecycle lock and never exports synchronously. Repeated
snapshots cannot start another export. Snapshot, ordinary Stop, UnexpectedExit
and process termination retain their original bounds and never wait for this
diagnostic owner. An interrupted or blocked export may remain pending or
partial, with unknown coverage.

`trace.partial` becomes `trace.out` only after a successful export and recorder
shutdown. Trace output is capped at 16 MiB; bounded status receipts consume at
most 4 KiB. The recorder's 8 MiB `MaxBytes` and ten-second `MinAge` are soft
retention settings, not hard memory or coverage guarantees. Keep these files
private: runtime traces contain stacks and source paths. They do not enter
worker protocol15, reportv7, Evidencev3, native counters or gates.

Decode a completed stream with Go 1.25 `go tool trace -d=parsed trace.out`.
The two static expiry regions retain an existing anonymous driver turn when
available. Their durations and Go Running intervals are wall time and may
include OS/VM descheduling; they are not pure CPU measurements. No CPU
profiler is started. Parked synchronization stacks, runnable waits and GC
overlap can guide diagnosis, while missing or evicted events remain unknown.
Recording and export add diagnostic overhead, so a new capture cannot by
itself establish the cause of an earlier run.

Successful hot SENDs above configuredP99 (or explicit localP95) and before the original first-attempt
deadline can be sampled with the existing private attempt-link opt-in. The
unchanged first16 confirmed-late records are separate from the latest16
original slow-success anchors, which borrow opaque exact-attempt keys and the
original SDK observation clock. Retries, duplicates, cold SENDs and unknown
clocks cannot create these anchors. Generation reset clears both sets. The
64KiB optional artifact uses schema v2; live peers require worker protocol18.
Malformed new child evidence stays absent without erasing the original late
prefix or changing native evidence or gates. Anchors alone are not a causal
diagnosis.

For a separately identified local diagnostic run, an owning launcher may invoke
`scripts/chat-lifecycle/capture-local-send-observations.py` after joining the
coordinator and before tearing down the three product nodes. Supply the exact
report directory, run ID, exited coordinator PID, original exit-status file,
three literal loopback API ports and a fresh output path. Pass the existing
configured bench bearer only through `WK_LOCAL_SEND_OBSERVATION_TOKEN`.
The exporter verifies final native fences and takes at most48 latest slow-hot
anchors from the terminal five-minute window. It queries only the existing
anonymous-attempt endpoint, then at most16 derived SID21 RPC identities on the
three nodes. Requests never redirect or retry; capture has an eight-second,
18-request and4MiB artifact bound. Export errors leave the original workload
exit/cleanup with its owner. The output is private0600, created atomically and
never overwritten. Unsupported, expired, ambiguous or missing evidence remains
explicit; one candidate is never called unique. Do not invoke this exporter
during load. Enabled diagnostics add overhead, so this run cannot replace an
ordinary performance acceptance run.

### Custom local hot P95 policy

Only a local shakeout soak may replace `thresholds.latency.hot_sendack.p99`
with `p95: 600ms`; do not configure both. Keep `p999: 1s` and the independently
configured `hot_attempt_timeout: 2s`. Exactly5% strictly above600ms is allowed;
more than5% breaches the primary gate. P99.9 still fails when more than0.1%
exceeds1s. Cold/sync policies, five-minute persistence and ten-minute positive
qualification remain unchanged. This changes the acceptance policy, not product
performance.

P95 emits local reportv9/thresholdv3 and explicitly P95-named gatev2 evidence.
Existing P99 runs keep reportv8/thresholdv2/gatev1, and old artifacts are never
reheadered or reclassified. Local v9 evidence cannot qualify formal or capacity
continuation. Use matched worker-protocol18 binaries for the new scalar schema.
