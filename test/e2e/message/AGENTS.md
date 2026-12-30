# message AGENTS

This file is for agents working inside `test/e2e/message`.

## Domain Purpose

This domain covers black-box message and conversation behavior for
`cmd/wukongim`.

## Scenarios

`first_person_history` diagnoses issue #1066 using 256 hash slots. Run `WK_E2E_1066_REPORT=/absolute/report.json GOWORK=off go test -tags=e2e ./test/e2e/message/first_person_history -count=1 -timeout=5m -v`; set `WK_E2E_1066_NODES=3 WK_E2E_1066_PAIRS=1` for the minimal three-node case. It captures immediate/eventual history and restart survival.

| Scenario | Purpose | Run |
| --- | --- | --- |
| `dev_sandbox` | Prove `wukongim dev --output json` boots an isolated 256-Hash-Slot single-node cluster ignoring stray `./wukongim.toml` and ambient `WK_*` variables, emits JSON readiness, returns self-healing HTTP `400` `X-WK-Error-Hint` headers while preserving frozen legacy JSON bodies, completes raw HTTP, TypeScript/Python `WuKongBackendClient`, and full-stack `ai-streaming-web-quickstart` BFF durable AI streams (`/api/chat/send`, `/api/chat/stop`, `/api/chat/history`), cleans up ephemeral `data_dir` on `SIGTERM`, and writes bounded JSON evidence. | `WK_E2E_DEV_SANDBOX_REPORT=/tmp/wukongim-dev-sandbox-report.json GOWORK=off go test -tags=e2e ./test/e2e/message/dev_sandbox -count=1 -timeout=2m -p=1 -v` |
| `cold_connect` | Opt-in native cold-start reduction:300 first authenticated CONNECTs at100/s on fresh256HashSlot/12Slot/three-replica processes, original activation/client budgets, bounded public metrics and joined JSON; not original-scale acceptance. | `WK_E2E_COLD_CONNECT=1 WK_E2E_BINARY=/absolute/frozen/wukongim WK_E2E_COLD_CONNECT_REPORT_DIR=/absolute/new/report GOWORK=off go test -tags=e2e ./test/e2e/message/cold_connect -count=1 -timeout=3m -p=1 -v` |
| `presence_generation` | Keep a live authenticated receiver across public UID Slot authority transfer, then prove first CONNECT, bidirectional SEND/RECVACK and complete retained history after joined owner and whole-cluster restarts in a 256-Hash-Slot/12-Slot/three-replica cluster, with bounded cleanup evidence. | `WK_E2E_PRESENCE_GENERATION_REPORT=/absolute/presence-generation.json GOWORK=off go test -tags=e2e ./test/e2e/message/presence_generation -count=1 -timeout=4m -p=1 -v` |
| `connect_recovery_budget` | Preserve first authenticated CONNECT within original3s activation/5s client limits under one350ms target UID/Full Hash Slot owner-read delay, with256HashSlots, stable public authority placement, single-node cluster control, no remote Register retry, bidirectional delivery and bounded post-cleanup JSON. | `WK_E2E_CONNECT_RECOVERY_BUDGET_REPORT_DIR=/absolute/artifact-directory GOWORK=off go test -tags=e2e ./test/e2e/message/connect_recovery_budget -count=1 -timeout=3m -p=1 -v` |
| `self_chat` | Prove authenticated self-chat through WKProto and HTTP, same-UID APP/WEB delivery, exact sender-session suppression, complete persistent history and joined whole-cluster restart in 256-Hash-Slot single-node and three-node clusters; record allowed realtime redelivery without an exactly-once claim. | `WK_E2E_SELF_CHAT_REPORT=/absolute/self-chat.json GOWORK=off go test -tags=e2e ./test/e2e/message/self_chat -count=1 -timeout=4m -p=1 -v` |
| `sender_echo_red_dot` | Prove online `RECV` delivery clears `RedDot` (`false`) on the sender's own sessions (`UID == FromUID`) across HTTP `/message/send` self-echo and multi-device WKProto TCP / JSON-RPC WebSocket client `SEND` echo in person and group channels (durable and `no_persist`), while preserving `RedDot` (`true`) for non-sender recipients, `/conversation/list` unread parity, and durable `header.red_dot` history in 256-Hash-Slot single-node and three-node clusters (#1307). | `WK_E2E_SENDER_ECHO_RED_DOT_REPORT=/tmp/wukongim-sender-echo-red-dot.json GOWORK=off go test -tags=e2e ./test/e2e/message/sender_echo_red_dot -count=1 -timeout=4m -p=1 -v` |
| `thread` | Prove native derived `ChannelTypeThread = 13` messaging, DM peer projection, zero conversation leakage, batch persisted thread summaries, guards, message edits, and whole-cluster restart in 256-Hash-Slot single-node and three-node clusters. | `WK_E2E_THREAD_REPORT_DIR=/tmp/wk-thread-e2e GOWORK=off go test -tags=e2e ./test/e2e/message/thread -count=1 -timeout=6m -p=1 -v` |
| `agent_group` | Prove Phase 1 `ChannelTypeAgentGroup = 12` (E1–E12): orthogonal member attributes, 1,024 cap, differential `/conversation/list`, Selective Wakeup, deferred `stream.finish` handoff, `t1/12/...` threads, Chain Guard + `agent.loop_limit` webhook, Leader transfer/bounce-back rebuild, three-node backup/restore, and low-cardinality metrics. | `WK_E2E_AGENT_GROUP_REPORT=/tmp/wk-agent-group-e2e-report.json GOWORK=off go test -tags=e2e ./test/e2e/message/agent_group -count=1 -timeout=12m -p=1 -v` |
| `kick_disconnect` | Prove server-sent `DISCONNECT` framing before closure on presence conflict, Manager kick, `/user/device_quit`, and Master `/user/token` kicks across WKProto TCP, WKProto Binary WebSocket, and JSON-RPC WebSocket, silent close on same-device replacement, cross-node routing, and custom `reason`/`reason_code` validation in single-node and three-node 256-Hash-Slot clusters. | `WK_E2E_KICK_DISCONNECT_REPORT=/tmp/wk-kick-disconnect.json GOWORK=off go test -tags=e2e ./test/e2e/message/kick_disconnect -count=1 -timeout=4m -p=1 -v` |
| `message_updates` | Opt-in concurrent edits and reads with abrupt Channel/physical Slot leader termination, restart, strict public retry codes, CAS/idempotency and final incremental-cache convergence in a 256-Hash-Slot three-node cluster. | `WK_E2E_MESSAGE_UPDATE_STABILITY=1 WK_E2E_MESSAGE_UPDATE_STABILITY_REPORT=/tmp/message-update-stability.json GOWORK=off go test -tags=e2e ./test/e2e/message/message_updates -count=1 -timeout=8m -v` |
| `conversation_qps` | Fixed QPS/P99 and zero-activation release gate plus fixed four-CPU Linux AMD64 mixed attribution with bounded per-second timing/drop buckets and slow-arrival samples, and opt-in mixed/hidden stress diagnosis for both conversation endpoints across single-node and three-node clusters; separate opt-in staircase/pprof capacity diagnosis and three-minute per-case CPU/RPC/trace analysis with optional frozen-baseline comparison and fixed backpressure attribution, alternating 180-second peak confirmation (including a fixed sync-only comparison)/400/420/440 QPS sync refinement (see scenario AGENTS.md, including sustained capacity confirmation). | `WK_E2E_CONVERSATION_QPS=1 WK_E2E_CONVERSATION_QPS_REPORT=/tmp/conversation-qps.json GOWORK=off go test -tags=e2e ./test/e2e/message/conversation_qps -run TestConversationQPSReleaseGate -count=1 -timeout=12m -p=1 -v`<br>Capacity: `WK_E2E_CONVERSATION_CAPACITY=1 WK_E2E_CONVERSATION_CAPACITY_REPORT=/tmp/conversation-capacity/report.json GOWORK=off go test -tags=e2e ./test/e2e/message/conversation_qps -run TestConversationQPSCapacity -count=1 -timeout=20m -p=1 -v` |
| `no_persist` | Prove ordinary transient HTTP sends to WKProto subscribers, receive flags, permission checks, and unchanged history in 256-Hash-Slot single-node and three-node clusters. | `GOWORK=off go test -tags=e2e ./test/e2e/message/no_persist -count=1 -timeout 3m -p=1` |
| `single_node_send` | Prove WKProto `SEND -> SENDACK`, person membership establishment, and zero repeat membership writes after `directory_ready` in a single-node cluster. | `GOWORK=off go test -tags=e2e ./test/e2e/message/single_node_send -count=1` |
| `meta_create_accounting` | Prove remote isolated and concurrent first person SENDs create one authoritative metadata row and counter increment per Channel in a 256-hash-slot three-node cluster, with later SEND and joined restart controls. | `WK_E2E_META_CREATE_REPORT=/absolute/new-report.json GOWORK=off go test -p 1 -tags=e2e ./test/e2e/message/meta_create_accounting -count=1 -timeout=3m -v` |
| `javascript_web_quickstart` | Prove the published localhost-BFF JavaScript quickstart completes bidirectional durable messaging, SENDACK/receive, disconnect, reconnect, and offline sync in Chromium against a real 256-Hash-Slot single-node cluster with Token auth enabled; HTTP readiness precedes browser CONNECT with BFF-issued credentials. History must contain the offline message after bounded BFF projection recovery and the UI must display it once regardless of live/sync arrival order. Failure summaries include only capture bounds and fixed-spec line numbers. Failure evidence is bounded to three PNGs of at most 2 MiB each. | `WK_E2E_DOCS_JAVASCRIPT_WEB=1 GOWORK=off go test -tags=e2e ./test/e2e/message/javascript_web_quickstart -count=1 -timeout 10m -p=1 -v` |
| `easy_sdk_jsonrpc` | Prove source-aligned EasySDK iOS v1.1.0 binary/camelCase and Android v1.0.4 text/snake_case JSON-RPC profiles complete bidirectional messaging, acknowledgments, ping correlation, disconnect cleanup, and reconnect through public endpoints on a 256-slot single-node cluster without claiming SDK artifact execution. | `GOWORK=off go test -tags=e2e ./test/e2e/message/easy_sdk_jsonrpc -count=1 -timeout 2m -p=1` |
| `easy_sdk_docs_release` | Compile the literal bilingual Web EasySDK tutorial against an integrity-pinned npm package and prove Chromium messaging, cleanup, reconnect and connection deadlines on a 256-hash-slot single-node cluster. | `WK_E2E_EASYSDK_ARTIFACTS=/absolute/artifact-directory GOWORK=off go test -tags=e2e ./test/e2e/message/easy_sdk_docs_release -count=1 -timeout=5m -p=1 -v` |
| `conversation_directory` | Prove candidate-bounded pagination, activation priority, message-time ordering stability, monotonic badge state, and hide/remove/rejoin transitions through public APIs. | `GOWORK=off go test -tags=e2e ./test/e2e/message/conversation_directory -count=1 -timeout 2m` |
| `conversation_directory_multi_node` | Prove Channel-Leader-grouped hydration, persisted-head reads without runtime activation, whole-page failure and original-cursor recovery, and UID membership reads through a four-node ingress outside the UID Slot replica set. | `GOWORK=off go test -tags=e2e ./test/e2e/message/conversation_directory_multi_node -count=1 -timeout 3m -p=1` |
| `legacy_conversation_sync` | Use explicit tokenless fixture authentication to prove the deprecated v2.2 `/conversation/sync` projects first and later WKProto messages into exact sender and offline-recipient person/group views in single-node and remote-Leader multi-node clusters; oversized recent requests preserve every selected conversation, with per-topology JSON evidence via `WK_E2E_LEGACY_SYNC_REPORT_DIR`. | `GOWORK=off go test -tags=e2e ./test/e2e/message/legacy_conversation_sync -count=1 -timeout 3m -p=1` |
| `webhook` | Prove single-node cluster post-commit callbacks and three-node `msg.before_send` admission, custom codes, mutation, timeout/error policies, and committed history through WKProto and HTTP; also verify authenticated fault handling, bounded per-node overload/recovery, callback counts, and public metrics; build the runnable Go callback and validate its decisions/history against a single-node cluster. | `GOWORK=off go test -tags=e2e ./test/e2e/message/webhook -count=1 -timeout 2m -p=1` |
| `send_permission` | Prove `cmd/wukongim` enforces migrated legacy send-permission decisions through public channel-management and `/message/send` HTTP APIs. | `GOWORK=off go test -tags=e2e ./test/e2e/message/send_permission -count=1` |
| `terminal_disband` | Prove message-usecase permission admission rejects a disbanded source for ordinary, system-UID, and system-device sends, exposes terminal list/pull behavior, and performs no membership fanout. | `GOWORK=off go test -tags=e2e ./test/e2e/message/terminal_disband -count=1 -timeout 2m` |
| `stream_online` | Real JSON-RPC online stream events, person/group cross-node routing, finish/cancel/error, private visibility and offline snapshots in 256-hash-slot single-node and three-node clusters. | `WK_E2E_STREAM_REPORT=/tmp/wk-stream-online.json GOWORK=off go test -tags=e2e ./test/e2e/message/stream_online -count=1 -timeout=3m -p=1 -v` |
| `message_event_stream` | Prove `/message/event` buffers stream deltas in the Slot-leader cache, forwards from non-leader nodes, fails closed after Slot-leader cache loss, proposes one finish batch, exposes public metrics, and survives restart through `/channel/messagesync` event summaries. | `GOWORK=off go test -tags=e2e ./test/e2e/message/message_event_stream -count=1 -timeout 2m` |
| `recipient_authority` | Prove committed group SEND has zero recipient membership writes, membership-backed `/conversation/list` still hydrates the user view, and low-cardinality directory/hydration metrics are exposed, with an opt-in 100k subscriber stress path. | `GOWORK=off go test -tags=e2e ./test/e2e/message/recipient_authority -count=1` |
| `medium_recipient_hotpath` | Opt-in higher-fidelity local Cloud Medium gate plus a separate 30-minute, 5,000-channel permission-pressure soak. Both use a real three-node process cluster, WKProto sockets, Raft, Pebble, exact Presence convergence, SENDACK/RECV latency, zero measured membership writes, and bounded public pressure evidence. | Short gate: `WK_E2E_MEDIUM_RECIPIENT_HOTPATH=1 WK_E2E_MEDIUM_RECIPIENT_ENFORCE_ACCEPTANCE=1 GOWORK=off go test -tags=e2e ./test/e2e/message/medium_recipient_hotpath -run TestCloudMediumScaledRecipientHotPath -count=1 -timeout 5m -p=1 -v`<br>Soak: `WK_E2E_MEDIUM_RECIPIENT_PERMISSION_SOAK=1 WK_E2E_MEDIUM_RECIPIENT_SOAK_DURATION=30m WK_E2E_MEDIUM_RECIPIENT_GROUP_CHANNELS=5000 WK_E2E_MEDIUM_RECIPIENT_QPS=4500 GOWORK=off go test -tags=e2e ./test/e2e/message/medium_recipient_hotpath -run TestCloudMediumPermissionSoak -count=1 -timeout 40m -p=1 -v` |
| `cold_hot_send` | Fresh group initialization and following SEND latency, decoded ACK timestamps, ordered same-group sequences and exact committed history in single-node and three-node clusters. | `WK_E2E_COLD_HOT_REPORT=/absolute/report.json GOWORK=off go test -tags=e2e ./test/e2e/message/cold_hot_send -count=1 -timeout=4m -p=1 -v` |
| `cross_node_delivery` | Prove a static three-node `cmd/wukongim` cluster delivers person-channel messages across nodes in both directions, including explicit Slot/Channel two-replica topology and an opt-in same-host 2/2-versus-3/3 comparison at 2,000 SEND/s. | `GOWORK=off go test -tags=e2e ./test/e2e/message/cross_node_delivery -count=1 -timeout 2m` |
| `cmd_sync` | Prove ordinary membership and CMD membership/log isolation, explicit CMD binding, `/message/sync` delivery, and `/message/syncack` draining in a single-node cluster. | `GOWORK=off go test -tags=e2e ./test/e2e/message/cmd_sync -count=1 -timeout 2m` |
| `message_retention` | Prove single-node and three-node `cmd/wukongim` clusters forward manager retention requests, evaluate/advance `dry_run` and compaction boundaries across both loaded and cold restarted channels (including `through_seq == LEO` tail deletion across replicas), clean local Pebble rows without resurrecting history, and fail closed (`min_isr_match_offset`) when an ISR follower is offline; optional `WK_E2E_MESSAGE_RETENTION_REPORT` writes single-node cold restart JSON evidence. | `GOWORK=off go test -tags=e2e ./test/e2e/message/message_retention -count=1 -timeout 2m -p=1` |
| `channel_failover` | Prove a static three-node `cmd/wukongim` cluster preserves Channel quorum-acknowledged messages after one data node stops or pauses with TCP connections retained, rotates bounded scans across ten Slots, fails over affected channel leaders, checks continued writes and exact cross-ingress retries before the paused leader resumes, verifies sending through that node after resume and complete More-driven history pagination, and fails closed for new placement while a required replica is unavailable. An opt-in gofail case proves leader failover during a promoted replica replacement (Issue #1077). | `GOWORK=off go test -tags=e2e ./test/e2e/message/channel_failover -count=1 -timeout 6m -p=1` |
| `bench_churn` | Prove wkbench identity-swap churn updates real group membership before the replacement UID sends in the next traffic window. | `GOWORK=off go test -tags=e2e ./test/e2e/message/bench_churn -count=1 -timeout 2m` |
| `channel_failover` | Prove a static three-node `cmd/wukongim` cluster preserves Channel quorum-acknowledged messages after one data node stops, fails over affected channel leaders, and fails closed for new placement while a required replica is unavailable. | `GOWORK=off go test -tags=e2e ./test/e2e/message/channel_failover -count=1 -timeout 3m -p=1` |
| `bench_churn` | Prove immediate cross-node Bench Token creation/rotation and exact rejection, including a non-replica, then identity-swap group churn with Gateway Token auth enabled. | `GOWORK=off go test -tags=e2e ./test/e2e/message/bench_churn -count=1 -timeout 2m` |
| `chat_lifecycle` | Prove natural five-minute Channel eviction, separate Manager lifecycle/runtime activity, repeated non-activating list/exact committed-head reads, real SEND reheat, sequence/metadata continuity, full login sync and cross-ingress receive order. Natural reheat emits bounded JSON through `WK_E2E_CHAT_LIFECYCLE_REPORT`. | `GOWORK=off go test -tags=e2e ./test/e2e/message/chat_lifecycle -run 'Test(PersonChannel(NaturalReheat|CrossIngressBurstPreservesReceiveSequence)|GroupChannelCrossIngressBurstPreservesReceiveSequence)$' -count=1 -timeout 9m -p=1` |

The conversation release gate also retains driver GOMAXPROCS, bounded host/driver
counters around stress windows and per-second arrival/drop timing with at most
16 slow samples per endpoint. Workload and acceptance remain unchanged; no
profiles run in release windows.

## Maintenance Rules

Authenticated `webhook` receive failures retain bounded public state and node
logs after the original assertion fails; see the scenario instructions for
collection limits. Diagnostic success does not establish a timeout root cause.

The cold CONNECT reduction also accepts the fixed `WK_E2E_COLD_CONNECT_ARRIVAL=one_second_burst` control. Only arrival spacing changes; its300-user result never qualifies the full bootstrap or original-scale workload.
Its independent `WK_E2E_COLD_CONNECT_TOKEN_TIMING=on_arrival` control overlaps public token preparation with CONNECT, preserving separate original5s budgets and recording preparation outcomes; it does not reproduce native Bench API/full-sync work.
The fixed `WK_E2E_COLD_CONNECT_POPULATION=10000` control retains10k clients at the same100firstCONNECT/s (use `-timeout=5m` and on-arrival tokens), without full-sync, groups or business SEND; it stays diagnostic and caps the joined JSON at4MiB.
`WK_E2E_COLD_CONNECT_STARTUP_STACKS=1` adds only two joined2s/4s diagnostic cuts of three bounded aggregate-stack reads. Instrumented outcomes remain separate from unprofiled qualification.
Existing cold-CONNECT before/after metric cuts include the fixed gateway async-auth pressure families; no scrape or traffic-window request is added.

The `message_updates` recovery scenario registers bounded process diagnostics
before initial HTTP readiness, covering startup exits as well as workload failures.

The `conversation_qps` scenario also contains the opt-in message-update
three-node diagnostic. Its `WK_E2E_MESSAGE_UPDATE_DELTA_PROFILE=1` variant
preserves all unprofiled windows and captures only changed-delta CPU/allocation
profiles afterward; see the scenario instructions for the fixed comparison.

- When adding a new message scenario, create
  `test/e2e/message/<scenario>/`.
- Give each scenario its own `AGENTS.md` and one primary
  `<scenario>_test.go`.
- If a scenario is added, removed, renamed, or its run command, steps, or
  diagnostics change, update this file and the scenario's `AGENTS.md` in the
  same change.
- Keep one-off helpers inside the scenario directory first. Only promote them
  to `test/e2e/suite` after real multi-scenario reuse appears.

- The Channel failover fixture uses 256 Hash Slots and explicitly disables Token authentication for its existing tokenless readiness client. SDK acceptance keeps Token authentication enabled.
- The default `cross_node_delivery` message cases register APP device Tokens
  through public `/user/token` and keep production-default authentication enabled.
- The `chat_lifecycle` fixture explicitly disables Token authentication for its
  tokenless lifecycle clients; its ordering and reheat results do not qualify SDK authentication.

The legacy-conversation-sync scenario also verifies zero-activation person
priority before the 1,000 retained-candidate limit in single-node and three-node
clusters. Its public directory precondition and full/paged response evidence are
retained in `unactivated-person-priority-{1,3}-nodes.json`. The ordinary-directory
scenario verifies set/clear unread activation, including unchanged read positions,
in both topologies; `WK_E2E_UNREAD_ACTIVATION_REPORT_DIR` retains its JSON reports.

## User and Channel send bans

`send_ban` verifies independent user/source-Channel restrictions, cross-ingress
cache freshness, WKProto and HTTP admission, atomic changes and CAS.
Run `GOWORK=off go test -tags=e2e ./test/e2e/message/send_ban -count=1 -timeout=8m -p=1 -v`.
The scenario writes a JSON report (override with `WK_E2E_SEND_BAN_REPORT`).
Its many-user, many-Channel burst sends adjacent pairs per connection and
Channel so the Gateway can form multi-record batches within one shard.
The separate opt-in `TestPermissionCallerBaseline` characterizes Issue #977
using fixed independent WKProto sessions, public per-node metric cuts and exact
history across four actual Slot/leader placements. See `send_ban/AGENTS.md` for
the frozen-binary invocation, resource limitations and separate profile phase;
it does not alter the existing 500 SEND/s gate or implement cross-caller cohorts.
Its independent `WK_E2E_SEND_BAN_100K=1` opt-in runs `TestHundredKGroupSendBan`
with a six-minute test bound and writes a `.100k.json` companion report. A setup
timeout is failed evidence, not a smaller-scale pass.
The 100k artifact retains setup cardinality, observed positive-control recipient
processing and exact complete history; main-scenario startup failures include
bounded process diagnostics.

The medium recipient pressure fixture explicitly disables Token authentication
for its existing tokenless clients, verifies that rendered setting, and reports
outbound Raft-lane payload bytes separately from total transport bytes. Missing
per-node coverage remains null; these bytes exclude framing/network overhead.

Chat lifecycle burst checks also retain exact per-sender message and session ACK
order for person/group traffic and emit `WKRC-SESSION-ORDER` evidence.

Natural chat lifecycle additionally exercises one real three-node RPC across
a conservative five-minute test quiet boundary using the actual wall clock.
Its bounded report distinguishes cold-proof clock/read intervals and snapshots
from the original real SEND reheat. This single-candidate bridge does not
approve worker timers or qualify ProductionLifecycle.Run or a cloud root cause;
see `chat_lifecycle/AGENTS.md` for the fixed limits and boundary interpretation.

The send-ban matrix covers two already connected devices across all additional
source Channel types (3–12), with exact committed-history rejection checks.

Permission pressure evidence separately counts domain admission busy responses,
including local reads; a successful transport RPC cannot hide a rejected fact read.

The non-replica send-ban companion records missing/ban/allow transitions and
exact successful history with a 1h auxiliary cache; the trusted-device control
must also observe the Channel ban. Permission soak uses and verifies the current
product default of 128 append workers; the separate mixed-recipient gate remains
at eight, and historical eight-worker failures remain failed evidence.

Send-ban delivery evidence keeps a live receiver across user/Channel restrictions
and quorum loss, with positive controls and exact histories. Gateway distribution
evidence records one/many UID and Channel bursts, actual batch histograms and
per-request allow/deny alignment; these functional runs are not performance gates.

The send-ban remote admission fault uses three processes and two voters per
Slot to keep a non-replica ingress alive while UID quorum is lost. It records
192 failed-closed requests, bounded execution, busy responses and exact recovery.

The send-ban leader-transfer companion moves the user and Channel policy Slots
through public Manager operations, keeps concurrent sends closed, then verifies
cross-ingress unban/re-ban freshness and complete successful history.

Failure runtime diagnostics retain existing bounded gateway connection-close
reason counters to distinguish server overload closure from other EOF causes.
These snapshots do not claim per-shard queue telemetry or alter acceptance.

The permission-soak driver timing probe is opt-in and E2E-only. It separately
records scheduling lag, client enqueue time and socket write time, freezing
its bounded ten-second ring before failure diagnostics. Socket completion is
not server receipt; no workload or acceptance changes accompany this probe.

The send-ban parallel companion uses five real nodes and disjoint two-voter
Slots to observe concurrent permission envelopes on two remote leaders under
quorum loss. It retains direct admission-counter continuity, failed-closed
HTTP results and exact recovery history; its timings are not performance gates.

The permission-soak stall diagnostic records bounded oldest SENDACK ordinals
per connection and existing public channel-runtime LEO/HW snapshots. It is
opt-in, independent of the producer, canceled/joined before failure diagnostics,
and does not infer exact append phases from non-atomic observations.

Permission-soak failure stack filtering includes independent replication and
storage/commit workers with a fixed 256-KiB output bound; all-node coverage and
truncation must be checked before attributing a wait to one component.

The same diagnostic can retain Pebble background stacks with explicit input
and output truncation markers, and opt-in raw replication-stage histograms
from the two existing boundary scrapes. These remain sampled completed-stage
evidence, not a request trace; incomplete collection never becomes zero cost.

Permission-soak storage history is opt-in and reuses existing pressure scrapes;
it retains fixed metric/store selectors and 180 snapshots, with missing/error
states and sample times preserved. Host I/O correlation remains diagnostic.

Existing pressure/prime failure scrapes retain exact permission count,
duration count/sum and inflight families without additional requests or buckets.
These cumulative snapshots must not be presented as measured-window deltas.

The single-node SEND smoke registers a device Token through `/user/token` and
connects with it while retaining production-default gateway authentication.

The same fixed experiment has an opt-in candidate mode:
`WK_E2E_PERMISSION_COHORTS=1 WK_E2E_BINARY=/absolute/frozen/candidate WK_E2E_PERMISSION_COHORT_REPORT=/absolute/cohorts.json GOWORK=off go test -tags=e2e ./test/e2e/message/send_ban -run '^TestPermissionCallerCohorts$' -count=1 -timeout=4m -p=1 -v`.
It requires lower burst RPC/local-envelope and fresh-barrier counts, unchanged
sequential counts, independently drained public cohort ownership metrics,
completed ban/unban controls and exact full history. Historical baseline mode
remains executable with its frozen old binary. Source/build identity, whole-node
resource cuts and diagnostic limits remain the same; capacity gates are unchanged.

The quorum-loss admission companion keeps 192 failed-closed sends but separates
arrivals by 5 ms so sealed cohorts actually accumulate. Require positive receiver
or ingress-cohort busy, record both scopes separately, sample both hard ownership
bounds and drain to zero, then verify exact complete recovery history. This fault
fixture never changes the 500 SEND/s performance gates.

`WK_E2E_PERMISSION_STAGES=1` optionally retains count/sum/bucket samples for six
fixed public permission, append/wait, replication and storage-commit histogram
families in the existing before/after node scrapes. It adds no scrape or product
hook. Keep full label identities and absent series; histogram bucket bounds
describe scoped completed populations, not per-SEND spans or time spent waiting
before stage entry. Use the flag identically for old/new comparisons.

`WK_E2E_PERMISSION_TIMELINE=1` enables the bounded same-remote-Slot diagnostic
in the fixed baseline/cohort experiment. It preserves matched client timing and
queries all three public diagnostics endpoints after the 64-SEND burst. See the
scenario bounds and required stage-coverage failures; timings with tracing are
diagnostic and never replace the unchanged unprofiled qualification.

The fixed permission comparison optionally uses a prebuilt Darwin native CPU
probe for its three owned PIDs. The scenario instructions require getrusage
calibration, source identities, raw counters/timebase, same-process interval
validation and all retained old/new outcomes. Whole-node CPU integrals include
background work; this helper never changes the workload or performance gates.

The timeline negative receipt probe intentionally fails a post-window public
query, retaining all completed ACKs, safe partial outcomes and history. CPU
evidence failure paths also join ownership sampling and preserve partial receipts.

The opt-in `TestPermissionSequentialDiagnostics/same-slot-remote` separately
captures 64 sequential request timelines or six bounded three-node CPU/allocation
profiles during 256 additional sequential SENDs. See the scenario instructions
for mutually exclusive flags, sampling/overlap limits and exact history checks.
These diagnostic fixtures never qualify the unprofiled performance gates.

Issue #977 also has the separate opt-in `TestPermissionCallerFixedLoad` at the
same-remote-leader placement. See `send_ban/AGENTS.md` for the eight-minute bound,
fixed 30-second arrivals plus two-second drain, exact 32 full scrape receipts,
calibrated cumulative process CPU and complete history controls. Historical
64-SEND characterization and existing 500 SEND/s gates remain independent.

The separate `TestPermissionCallerFixedLoadV2` fixes the diagnostic input and
evidence gaps with one worker/eight queued ordinals per caller, monotonic phase
offsets, raw metrics/TOML retention and strict native CPU cut bounds. Consult
`send_ban/AGENTS.md` for invocation; original V1/64-SEND verdicts remain unchanged.

The `message/person_allowlist` scenario proves personal whitelist addition prepares
both Memberships before SEND and activates only the owner in 256-Hash-Slot
single-node and three-node clusters, preserving badge/history boundaries and
whole-cluster restart state. Run `WK_E2E_PERSON_ALLOWLIST_REPORT_DIR=/absolute/report-directory GOWORK=off go test -tags=e2e ./test/e2e/message/person_allowlist -count=1 -timeout=5m -p=1 -v`; its per-topology JSON is written after process cleanup.
