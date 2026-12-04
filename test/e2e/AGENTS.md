# test/e2e AGENTS

This file is for agents working inside the `test/e2e` layer. This tree owns
black-box e2e coverage for `cmd/wukongim` and internal behavior only.

## Core Rules

- Keep this layer process-level and black-box: validate behavior through real
  `cmd/wukongim` processes, real protocols, and public HTTP entrypoints.
- Do not import `internal/app`, `internal/usecase`, or storage internals.
- Describe deployment shape as a single-node cluster or multi-node cluster,
  never as a cluster-bypassing standalone mode.
- Put reusable test support in `test/e2e/suite`; scenario files should
  focus on business assertions.
- The e2e suite builds `./cmd/wukongim` by default. Use `WK_E2E_BINARY` to
  point at a prebuilt binary.
- The entire `WK_E2E_*` namespace is harness-only. `NodeProcess` removes those
  variables from every spawned node; use `NodeSpec.Env` only for real node
  runtime variables such as `WK_NODE_ID` or non-config controls such as
  `GOFAIL_HTTP`.
- Keep Unix socket placement independent from artifact storage. `Workspace`
  owns a short per-workspace plugin socket root; an explicit node-level
  `WK_PLUGIN_SOCKET_PATH` override remains authoritative.
- Keep failure diagnostics bounded: prefer config paths, stdout/stderr tails,
  app log tails, public HTTP responses, and public metrics.
- Channel recovery polling through public `/message/send` must retry only the
  exact `503 {"error":"retry required"}` status and reuse one stable
  idempotency key and request body. Broad error retries and regenerated
  `client_msg_no` values are forbidden.

## Structure Contract

- The `test/e2e` root contains only shared documentation, `suite/`, and
  business-domain directories.
- Add new scenarios under `test/e2e/<domain>/<scenario>/`.
- Every business-domain directory must have its own `AGENTS.md`.
- Every scenario directory must contain its own `AGENTS.md` and one primary
  `*_test.go` file.
- `suite/` owns reusable black-box harness code only, not
  scenario-specific business assertions.

## Running

- Full suite: `GOWORK=off go test -tags=e2e ./test/e2e/... -count=1`
- Focused suite helpers: `GOWORK=off go test -tags=e2e ./test/e2e/suite -count=1`
- For focused work, run the target scenario package directly.

## Catalog

`message/first_person_history` diagnoses issue #1066 through first-person HTTP sends, online receipt/reconnect, immediate/eventual history, and restart survival. See the scenario instructions for its run command and JSON artifact.

The opt-in send-ban sequential diagnostics use a frozen binary and exactly one
of `WK_E2E_PERMISSION_TIMELINE_SEQUENTIAL=1` or
`WK_E2E_PERMISSION_SEQUENTIAL_PROFILES=1`. Run
`TestPermissionSequentialDiagnostics/same-slot-remote`; consult the scenario
instructions for fixed capture bounds, sampling limits and full-history checks.
Diagnostic timing never replaces unprofiled performance qualification.

The natural `message/chat_lifecycle` case also retains a bounded single-Channel
bridge through the real three-node runtime probe and actual wall clock. Its
cold-boundary intervals and proof snapshots are separate from real SEND reheat
evidence; consult the scenario rules for limits. This does not qualify the full
production lifecycle runner, formal hardware or a cloud failure's root cause.

| Domain | Scenario path | Purpose | Run |
| --- | --- | --- | --- |
| `message` | `test/e2e/message/presence_generation` | Prove authenticated bidirectional delivery across public UID Slot authority transfer with the receiver Session retained, joined receiver-owner and whole-cluster restarts, first business CONNECT and complete acknowledged history in a 256-Hash-Slot/12-Slot/three-replica cluster; emit bounded post-cleanup JSON. | `WK_E2E_PRESENCE_GENERATION_REPORT=/absolute/presence-generation.json GOWORK=off go test -tags=e2e ./test/e2e/message/presence_generation -count=1 -timeout=4m -p=1 -v` |
| `message` | `test/e2e/message/connect_recovery_budget` | Preserve the first authenticated CONNECT under one350ms owner-read network delay in a real three-node256HashSlot cluster, with a single-node cluster control, no Register replay, bidirectional message proof and bounded post-cleanup JSON; this is policy mechanism coverage, not performance acceptance. | `WK_E2E_CONNECT_RECOVERY_BUDGET_REPORT_DIR=/absolute/artifact-directory GOWORK=off go test -tags=e2e ./test/e2e/message/connect_recovery_budget -count=1 -timeout=3m -p=1 -v` |
| `message` | `test/e2e/message/self_chat` | Prove authenticated self-chat through WKProto and HTTP, same-UID APP/WEB delivery, exact sender-session suppression, complete persistent history and joined whole-cluster restart in both 256-Hash-Slot topologies, with bounded JSON evidence. | `WK_E2E_SELF_CHAT_REPORT=/absolute/self-chat.json GOWORK=off go test -tags=e2e ./test/e2e/message/self_chat -count=1 -timeout=4m -p=1 -v` |
| `message` | `test/e2e/message/thread` | Prove native derived `ChannelTypeThread = 13` messaging via WKProto and HTTP sugar, DM peer projection/spoof rejection, zero conversation leakage, batch persisted thread summaries, permission/visibility/domain guards, message edits, and whole-cluster restart across single-node and three-node 256-Hash-Slot clusters. | `WK_E2E_THREAD_REPORT_DIR=/tmp/wk-thread-e2e GOWORK=off go test -tags=e2e ./test/e2e/message/thread -count=1 -timeout=6m -p=1 -v` |
| `message` | `test/e2e/message/kick_disconnect` | Prove server-sent `DISCONNECT` framing before EOF on presence conflict, Manager kick, `/user/device_quit`, and Master `/user/token` kicks (TCP WKProto, Binary WS WKProto, Text WS JSON-RPC), silent close on same-device replacement, cross-node kicking, and optional custom `reason`/`reason_code` validation across single-node and three-node 256-Hash-Slot clusters; emit bounded JSON evidence. | `WK_E2E_KICK_DISCONNECT_REPORT=/tmp/wk-kick-disconnect.json GOWORK=off go test -tags=e2e ./test/e2e/message/kick_disconnect -count=1 -timeout=4m -p=1 -v` |
| `mqtt` | `test/e2e/mqtt/websocket` | Prove MQTT 5 binary WebSocket handshake refusal, packet split/coalescing/continuations, authentication and cross-node bidirectional delivery in single-node and three-node 256-hash-Slot clusters with bounded JSON evidence. | `WK_E2E_MQTT_REPORT_DIR=/absolute/artifact-directory GOWORK=off go test -tags=e2e ./test/e2e/mqtt/websocket -count=1 -timeout=5m -p=1 -v` |
| `mqtt` | `test/e2e/mqtt/storage_partition` | Live three-node bidirectional TCP isolation retains accepted/unknown shared storage, actual Slot quorum and persistent replay, then retires/reopens without process restart. Requires lsof; the unknown slice additionally requires a temporary-copy gofail candidate with charged post-commit witness. | Ordinary: `WK_E2E_BINARY=/tmp/wk-storage-partition GOWORK=off go test -p 1 -race -tags=e2e ./test/e2e/mqtt/storage_partition -run '^TestPartitionRetainsAcceptedStorageAndReopensAfterRecovery$' -count=1 -timeout=5m -v`<br>Unknown: `WK_E2E_GOFAIL_MQTT=1 WK_E2E_BINARY=/tmp/wk-storage-partition-gofail GOWORK=off go test -p 1 -race -tags=e2e ./test/e2e/mqtt/storage_partition -run '^TestPartitionRetainsUnknownPreparationUntilResolved$' -count=1 -timeout=5m -v` |
| `mqtt` | `test/e2e/mqtt/will_sealed_rejection` | Prove exact durably sealed Started permission denial releases a captured cap-one executor, publishes another legal Will, and never revives after permission restoration and joined restart in both 256-hash-Slot topologies. | `WK_E2E_GOFAIL_MQTT=1 WK_E2E_BINARY=/tmp/wukongim-will-sealed-gofail WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-will-sealed GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/will_sealed_rejection -count=1 -timeout=15m -v` |
| `mqtt` | `test/e2e/mqtt/will_reclamation_fairness` | Real expired/canceled authority reads retain a full captured journal while its cursor is held; resumed overlap reaches a calibrated page-external terminal, publishes the pending Will and preserves exact current recovery/replay in both 256-hash-Slot topologies with one logical group. | `WK_E2E_GOFAIL_MQTT=1 WK_E2E_BINARY=/tmp/wukongim-will-fairness-gofail-v3 WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-will-fairness GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/will_reclamation_fairness -count=1 -timeout=65m -v` |
| `mqtt` | `test/e2e/mqtt/will_successor_recovery` | Cut second-generation Started proposals before RawNode, before FSM or before three-node quorum commit; verify late/crash recovery, exact persistent replay and independent ClientID pressure while preserving unknown reservations. | `WK_E2E_GOFAIL_MQTT=1 WK_E2E_BINARY=/tmp/wukongim-will-successor-matched-gofail WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-will-successor GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/will_successor_recovery -count=1 -timeout=45m -v` |
| `mqtt` | `test/e2e/mqtt/will_raft_recovery` | Separate queued-before-RawNode and committed-before-FSM Started recovery in both 256-hash-Slot topologies from actual three-node persisted uncommitted replication loss; require expired-grant quiet, one original receipt, persistent reconnect and joined JSON evidence. | `WK_E2E_GOFAIL_MQTT=1 WK_E2E_BINARY=/tmp/wukongim-will-raft-gofail WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-will-raft GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/will_raft_recovery -count=1 -timeout=25m -v` |
| `mqtt` | `test/e2e/mqtt/owner_outage` | Prove both surviving ingresses refuse an unavailable living/dead Owner before and after its lease bound despite surviving quorum and independent CONNECT controls; resume/restart the old node and preserve an unfinished QoS 1 exchange through two cross-node handoffs without SUBSCRIBE. | `WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-owner-outage GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/owner_outage -count=1 -timeout=8m -v` |
| `mqtt` | `test/e2e/mqtt/subscribe_admission` | Repeat empty/existing-history first group subscriptions across single-node and rotating three-node ingress with 256 hash Slots, unchanged five-second packet deadlines, future QoS 1 identity checks and bounded JSON on failure or success. | `WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-subscribe-admission GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/subscribe_admission -count=1 -timeout=25m -v` |
| `mqtt` | `test/e2e/mqtt/restore` | Prove fresh MQTT runtime reactivation, persistent unfinished QoS 1 replay, maintenance refusal and removal of post-backup state across two restores without process restart in single-node and three-node 256-hash-Slot clusters. | `WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-restore-reports GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/restore -count=1 -timeout=25m -v` |
| `mqtt` | `test/e2e/mqtt/scale` | Prove 100,000-member/500-connection group delivery, churn retirement and idle read bounds in a 256-Hash-Slot single-node cluster; opt-in preparation and in-flight churn regressions emit bounded public evidence; full-workload failures retain phase, receipt and closed-client counts. | Full: `WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-scale-reports GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/scale -run TestGroupScaleDeliveryAndChurnRetirement -count=1 -timeout=15m -v`<br>Preparation: `WK_E2E_MQTT_MEMBERSHIP_PROBE=1 WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-membership GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/scale -run TestGroupMembershipProvisioningBudget -count=1 -timeout=2m -v`<br>In-flight churn: `WK_E2E_MQTT_CHURN_PROBE=1 WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-churn GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/scale -run TestGroupChurnWithInFlightDelivery -count=1 -timeout=6m -v` |
| `mqtt` | `test/e2e/mqtt/reclamation` | Prove autonomous Session-child cleanup confirmations plus UID retirement after disconnect/expiry/Clean Start, preserving new-lifetime delivery in both 256-hash-Slot topologies. | `WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-reclamation-reports GOWORK=off go test -p 2 -tags=e2e ./test/e2e/mqtt/reclamation -count=1 -timeout=6m -v` |
| `mqtt` | `test/e2e/mqtt/qualification` | Prove ended/replaced UID qualification retirement and new-lifetime future-source delivery in 256-hash-Slot single-node and three-node clusters. | `WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-qualification-reports GOWORK=off go test -p 2 -tags=e2e ./test/e2e/mqtt/qualification -count=1 -timeout=6m -v` |
| `mqtt` | `test/e2e/mqtt/subscribe_recovery` | Opt-in gofail product-process recovery of interrupted inbox/group subscription setup, preserving the prepared boundary and resuming without another SUBSCRIBE in both 256-hash-Slot topologies. | `WK_E2E_BINARY=/tmp/wukongim-mqtt-establishment-gofail WK_E2E_GOFAIL_MQTT=1 WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-subscribe-fault-reports GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/subscribe_recovery -count=1 -timeout=10m -v` |
| `mqtt` | `test/e2e/mqtt/unsubscribe_recovery` | Interrupted inbox/group unsubscribe and original exchange recovery across both 256-Slot topologies; also isolates cold first group SUBSCRIBE over 64 fresh Sessions in one three-node cluster without faults or foreground retries, plus a one-admission-per-startup diagnostic loop. | `WK_E2E_BINARY=/tmp/wukongim-mqtt-gofail WK_E2E_GOFAIL_MQTT=1 WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-unsubscribe-fault-reports GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/unsubscribe_recovery -count=1 -timeout=10m -v` |
| `mqtt` | `test/e2e/mqtt/quota` | Prove offline message/byte quotas, full-window quotas and ACK/source completion in 256-hash-Slot single-node and three-node clusters. | `WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-consumer-reports GOWORK=off go test -p 2 -tags=e2e ./test/e2e/mqtt/quota -count=1 -timeout=8m -v` |
| `mqtt` | `test/e2e/mqtt/session` | Prove persistent reconnect, offline future contacts, live takeover, manual QoS 1 recovery and graceful owner-process restart with 256 hash Slots. | `WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-session-reports GOWORK=off go test -p 2 -tags=e2e ./test/e2e/mqtt/session -count=1 -timeout=4m -v` |
| `mqtt` | `test/e2e/mqtt/will_recovery` | Opt-in exact Started/Admitted/pre-append and post-publication crashes, issued/legacy unknown restart plus an accepted append beyond two grants; preserve persistent subscription and original QoS 1 identity in both 256-Slot topologies. | `WK_E2E_GOFAIL_MQTT=1 WK_E2E_BINARY=/tmp/wukongim-will-gofail WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-will-recovery GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/will_recovery -count=1 -timeout=18m -v` |
| `mqtt` | `test/e2e/mqtt/will_reclamation` | Exercise captured-executor journal refusal and current Started recovery after lost terminal cleanup in both 256-Slot topologies; cap-two regression plus opt-in default 1,024-cap pressure with 1,023 independent terminal receipts. | Small: `WK_E2E_GOFAIL_MQTT=1 WK_E2E_BINARY=/tmp/wukongim-will-pressure-gofail WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-will-reclamation GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/will_reclamation -run TestWillJournalPressurePreservesCurrentRecovery -count=1 -timeout=6m -v`<br>Full: `WK_E2E_MQTT_WILL_CAPACITY=1 WK_E2E_GOFAIL_MQTT=1 WK_E2E_BINARY=/tmp/wukongim-will-pressure-gofail WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-will-capacity GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/will_reclamation -run TestWillJournalProductionCapacityPreservesCurrentRecovery -count=1 -timeout=70m -v` |
| `mqtt` | `test/e2e/mqtt/will_reclamation_races` | Preserve current Started/successor recovery while applied CAS replies are delayed and terminal records are reclaimed; expired-page negative control and persistent replay in both 256-Slot topologies. | `WK_E2E_GOFAIL_MQTT=1 WK_E2E_BINARY=/tmp/wukongim-will-pressure-gofail WK_E2E_MQTT_REPORT_DIR=/tmp/mqtt-will-races GOWORK=off go test -p 1 -tags=e2e ./test/e2e/mqtt/will_reclamation_races -count=1 -timeout=25m -v` |
| `mqtt` | `test/e2e/mqtt/will` | Prove delayed Will publication after TCP loss and normal DISCONNECT cancellation in 256-hash-Slot single-node and three-node clusters. | `GOWORK=off go test -p 2 -tags=e2e ./test/e2e/mqtt/will -count=1 -timeout=4m -v` |
| `mqtt` | `test/e2e/mqtt/interop` | Prove authenticated MQTT 5 ↔ WKProto person interop, capability advertisement and ClientID coexistence in 256-Hash-Slot single-node and three-node clusters. | `GOWORK=off go test -tags=e2e ./test/e2e/mqtt/interop -count=1 -timeout=4m -p=1 -v` |
| `message` | `test/e2e/message/message_updates` | Opt-in concurrent edits and reads with abrupt Channel/physical Slot leader termination, restart, strict public retry codes, CAS/idempotency and final incremental-cache convergence in a 256-Hash-Slot three-node cluster. | `WK_E2E_MESSAGE_UPDATE_STABILITY=1 WK_E2E_MESSAGE_UPDATE_STABILITY_REPORT=/tmp/message-update-stability.json GOWORK=off go test -tags=e2e ./test/e2e/message/message_updates -count=1 -timeout=8m -v` |
| `message` | `test/e2e/message/conversation_qps` | Fixed QPS/P99 and zero-activation release gate plus fixed four-CPU Linux AMD64 mixed attribution and opt-in mixed/hidden stress diagnosis for both conversation endpoints across single-node and three-node clusters; separate opt-in staircase/pprof capacity diagnosis and three-minute per-case CPU/RPC/trace analysis with optional frozen-baseline comparison and fixed backpressure attribution, alternating 180-second peak confirmation (including a fixed sync-only comparison)/400/420/440 QPS sync refinement (see scenario AGENTS.md). | `WK_E2E_CONVERSATION_QPS=1 WK_E2E_CONVERSATION_QPS_REPORT=/tmp/conversation-qps.json GOWORK=off go test -tags=e2e ./test/e2e/message/conversation_qps -run TestConversationQPSReleaseGate -count=1 -timeout=12m -p=1 -v`<br>Capacity: `WK_E2E_CONVERSATION_CAPACITY=1 WK_E2E_CONVERSATION_CAPACITY_REPORT=/tmp/conversation-capacity/report.json GOWORK=off go test -tags=e2e ./test/e2e/message/conversation_qps -run TestConversationQPSCapacity -count=1 -timeout=20m -p=1 -v` |
| `plugin` | `test/e2e/plugin/send_ban` | Prove plugin-origin user/channel bans, host RPC failures, restricted hook mutation, committed history and delivery controls in single-node and three-node clusters. | `GOWORK=off go test -tags=e2e ./test/e2e/plugin/send_ban -count=1 -timeout=4m -v` |
| `issue_agent` | `test/e2e/issue_agent/issue_<number>` | Issue-linked frozen regression scenarios, one directory per reproduced Issue. | `GOWORK=off go test -tags=e2e ./test/e2e/issue_agent/issue_<number> -count=1` |
| `message` | `test/e2e/message/no_persist` | Prove ordinary transient HTTP sends to WKProto subscribers, receive flags, permission checks, and unchanged history in 256-Hash-Slot single-node and three-node clusters. | `GOWORK=off go test -tags=e2e ./test/e2e/message/no_persist -count=1 -timeout 3m -p=1` |
| `message` | `test/e2e/message/single_node_send` | Prove `cmd/wukongim` can complete a single-node cluster WKProto `SEND -> SENDACK` closure, establish both person memberships, and avoid repeat membership writes after `directory_ready`. | `GOWORK=off go test -tags=e2e ./test/e2e/message/single_node_send -count=1` |
| `message` | `test/e2e/message/javascript_web_quickstart` | Prove the published localhost-BFF JavaScript quickstart uses BFF-issued credentials with Token auth enabled and completes bidirectional durable messaging, SENDACK/receive, disconnect, reconnect, and offline sync in Chromium against a real 256-Hash-Slot single-node cluster. History must contain the offline message after bounded BFF projection recovery and the UI must display it once regardless of live/sync arrival order. Failure summaries include only capture bounds and fixed-spec line numbers. Failure evidence is bounded to three PNGs of at most 2 MiB each. | `WK_E2E_DOCS_JAVASCRIPT_WEB=1 GOWORK=off go test -tags=e2e ./test/e2e/message/javascript_web_quickstart -count=1 -timeout 10m -p=1 -v` |
| `message` | `test/e2e/message/easy_sdk_jsonrpc` | Prove source-aligned EasySDK iOS v1.1.0 binary/camelCase and Android v1.0.4 text/snake_case JSON-RPC profiles complete bidirectional messaging, acknowledgments, ping correlation, disconnect cleanup, and reconnect against a real 256-slot single-node cluster without claiming SDK artifact execution. | `GOWORK=off go test -tags=e2e ./test/e2e/message/easy_sdk_jsonrpc -count=1 -timeout 2m -p=1` |
| `message` | `test/e2e/message/easy_sdk_docs_release` | Prove the released npm Web EasySDK tutorial in Chromium with compilation, bidirectional messaging, cleanup, reconnect and bounded connection deadlines. | `WK_E2E_EASYSDK_ARTIFACTS=/absolute/artifact-directory GOWORK=off go test -tags=e2e ./test/e2e/message/easy_sdk_docs_release -count=1 -timeout=5m -p=1 -v` |
| `message` | `test/e2e/message/conversation_directory` | Prove membership-backed directory pagination, activation priority, monotonic badge state, hide/remove/rejoin transitions, and opaque cursor completion through public APIs. | `GOWORK=off go test -tags=e2e ./test/e2e/message/conversation_directory -count=1 -timeout 2m` |
| `message` | `test/e2e/message/conversation_directory_multi_node` | Prove a three-node membership directory batches hydration by Channel Leader, fails the whole page for an unavailable Leader and repeats the original page after restart. | `GOWORK=off go test -tags=e2e ./test/e2e/message/conversation_directory_multi_node -count=1 -timeout 3m -p=1` |
| `message` | `test/e2e/message/legacy_conversation_sync` | Prove the deprecated v2.2 `/conversation/sync` projects first and later WKProto messages into exact sender and offline-recipient person/group views in single-node and remote-Leader multi-node clusters. | `GOWORK=off go test -tags=e2e ./test/e2e/message/legacy_conversation_sync -count=1 -timeout 3m -p=1` |
| `message` | `test/e2e/message/webhook` | Prove single-node cluster post-commit callbacks, per-session `user.onlinestatus` offline emission and opt-in `user.session.status` disconnect reasons, and three-node `msg.before_send` admission, custom codes, mutation, timeout/error policies, and committed history through WKProto and HTTP; also verify authenticated fault handling, bounded per-node overload/recovery, callback counts, and public metrics; build the runnable Go callback and validate its decisions/history against a single-node cluster. | `GOWORK=off go test -tags=e2e ./test/e2e/message/webhook -count=1 -timeout 2m -p=1` |
| `message` | `test/e2e/message/stream_online` | Real JSON-RPC online stream events, person/group cross-node routing, finish/cancel/error, private visibility and offline snapshots in 256-hash-slot single-node and three-node clusters. | `WK_E2E_STREAM_REPORT=/tmp/wk-stream-online.json GOWORK=off go test -tags=e2e ./test/e2e/message/stream_online -count=1 -timeout=3m -p=1 -v` |
| `message` | `test/e2e/message/message_event_stream` | Prove `/message/event` buffers stream deltas in the Slot-leader cache, forwards from non-leader nodes, fails closed after Slot-leader cache loss, proposes one finish batch, exposes public metrics, and survives restart through `/channel/messagesync` event summaries. | `GOWORK=off go test -tags=e2e ./test/e2e/message/message_event_stream -count=1 -timeout 2m` |
| `message` | `test/e2e/message/recipient_authority` | Prove committed group SEND leaves ordinary membership mutation counters unchanged while subscriber-owned `/conversation/list` views remain hydratable, with an opt-in 100k subscriber stress path. | `GOWORK=off go test -tags=e2e ./test/e2e/message/recipient_authority -count=1` |
| `message` | `test/e2e/message/medium_recipient_hotpath` | Opt-in higher-fidelity local Cloud Medium gate plus a separate bounded 30-minute, 5,000-channel permission-pressure soak using real three-node processes, WKProto, Raft, Pebble, natural local/remote Slot routing, latency, zero membership-write, and public pressure evidence. | Short gate: `WK_E2E_MEDIUM_RECIPIENT_HOTPATH=1 WK_E2E_MEDIUM_RECIPIENT_ENFORCE_ACCEPTANCE=1 GOWORK=off go test -tags=e2e ./test/e2e/message/medium_recipient_hotpath -run TestCloudMediumScaledRecipientHotPath -count=1 -timeout 5m -p=1 -v`<br>Soak: `WK_E2E_MEDIUM_RECIPIENT_PERMISSION_SOAK=1 WK_E2E_MEDIUM_RECIPIENT_SOAK_DURATION=30m WK_E2E_MEDIUM_RECIPIENT_GROUP_CHANNELS=5000 WK_E2E_MEDIUM_RECIPIENT_QPS=4500 GOWORK=off go test -tags=e2e ./test/e2e/message/medium_recipient_hotpath -run TestCloudMediumPermissionSoak -count=1 -timeout 40m -p=1 -v` |
| `message` | `test/e2e/message/cold_hot_send` | Fresh group initialization and following SENDs meet a 400 ms budget in single-node and three-node clusters, with decoded ACK timing and exact histories. | `WK_E2E_COLD_HOT_REPORT=/absolute/report.json GOWORK=off go test -tags=e2e ./test/e2e/message/cold_hot_send -count=1 -timeout=4m -p=1 -v` |
| `message` | `test/e2e/message/cross_node_delivery` | Prove a static three-node `cmd/wukongim` cluster delivers person-channel messages across nodes in both directions, including explicit Slot/Channel two-replica topology and an opt-in same-host 2/2-versus-3/3 comparison at 2,000 SEND/s. | `GOWORK=off go test -tags=e2e ./test/e2e/message/cross_node_delivery -count=1 -timeout 2m` |
| `message` | `test/e2e/message/chat_lifecycle` | Prove natural five-minute Channel eviction, separate Manager lifecycle/runtime activity, repeated non-activating list/exact committed-head reads, real SEND reheat, sequence/metadata continuity, full login sync and cross-ingress receive order. Natural reheat emits bounded JSON through `WK_E2E_CHAT_LIFECYCLE_REPORT`. | `GOWORK=off go test -tags=e2e ./test/e2e/message/chat_lifecycle -count=1 -timeout 9m -p=1` |
| `cluster` | `test/e2e/cluster/startup_recovery` | Verify snapshot/suffix credentials and INFO recovery progress across single-node cluster restarts with 256 hash slots, plus three fresh three-node generations with 12 physical Slots under the original 30-second readiness/convergence deadline; emit JSON reports. | `WK_E2E_STARTUP_RECOVERY_REPORT=/tmp/startup-recovery.json WK_E2E_STARTUP_READINESS_REPORT=/tmp/startup-readiness.json GOWORK=off go test -tags=e2e ./test/e2e/cluster/startup_recovery -count=1 -timeout=8m -p=1 -v` |
| `cluster` | `test/e2e/cluster/dynamic_node_join` | Prove dynamic data-node seed join, activation, delivery, onboarding, scale-in drain, unsafe-operation conflicts, negative join/activation paths, and concurrent task guards through public manager and WKProto entrypoints. | `GOWORK=off go test -tags=e2e ./test/e2e/cluster/dynamic_node_join -count=1 -timeout 10m -p=1` |
| `cluster` | `test/e2e/cluster/dynamic_node_readiness` | Prove Stage 9 dynamic-node production readiness: health freshness, manager/metrics evidence, and join/onboard/scale-in/remove while real WKProto traffic continues. | `GOWORK=off go test -tags=e2e ./test/e2e/cluster/dynamic_node_readiness -count=1 -timeout 12m -p=1` |
| `cluster` | `test/e2e/cluster/dynamic_node_faults` | Prove opt-in gofail-backed dynamic-node join, onboarding, scale-in, and remove fault recovery through public manager and WKProto entrypoints. | `scripts/build-gofail-binary.sh --cmd ./cmd/wukongim --package internal/usecase/management --package pkg/controller --package pkg/cluster/tasks --package pkg/cluster/net --out /tmp/wukongim-gofail`<br>`WK_E2E_BINARY=/tmp/wukongim-gofail WK_E2E_GOFAIL_DYNAMIC_NODE=1 GOWORK=off go test -tags=e2e ./test/e2e/cluster/dynamic_node_faults -count=1 -timeout 15m -p=1` |
| `cluster` | `test/e2e/cluster/controller_voter_promotion` | Prove an activated dynamic data node can be promoted through manager HTTP into Controller Raft voting membership and still serve real WKProto traffic. | `GOWORK=off go test -tags=e2e ./test/e2e/cluster/controller_voter_promotion -count=1 -timeout 6m -p=1` |
| `cluster` | `test/e2e/cluster/goroutine_monitor` | Prove a real three-node cluster exposes current goroutine ownership by node and module through Manager realtime monitor, including selected-node filtering without Prometheus history. | `GOWORK=off go test -tags=e2e ./test/e2e/cluster/goroutine_monitor -count=1 -timeout 2m -p=1` |
| `message` | `test/e2e/message/bench_churn` | Prove immediate cross-node Bench Token creation/rotation and exact rejection, including a non-replica, plus identity-swap group churn with Gateway Token auth enabled. | `GOWORK=off go test -tags=e2e ./test/e2e/message/bench_churn -count=1 -timeout 2m` |
| `cluster` | `test/e2e/cluster/manager_browser_smoke` | Prove the production Manager bundle supports authenticated desktop routes, localized copy, not-found handling, and mobile navigation in Chromium against a real three-node cluster with Gateway Token auth enabled and all-node HTTP readiness, without failed responses or browser errors. | `WK_E2E_MANAGER_BROWSER=1 GOWORK=off go test -tags=e2e ./test/e2e/cluster/manager_browser_smoke -count=1 -timeout 5m -p=1 -v` |
| `control` | `test/e2e/control/bootstrap_task` | Prove a static three-node `cmd/wukongim` cluster completes Controller bootstrap Slot tasks and clears active task state from manager Slot inventory while node-local Slot Raft status is observable. | `GOWORK=off go test -tags=e2e ./test/e2e/control/bootstrap_task -count=1 -timeout 2m` |
| `control` | `test/e2e/control/slot_leader_transfer` | Prove a static three-node `cmd/wukongim` cluster accepts single and batch Slot leader-transfer manager requests, clears Controller tasks, and observes legal non-source Slot Raft leaders. | `GOWORK=off go test -tags=e2e ./test/e2e/control/slot_leader_transfer -count=1 -timeout 2m` |
| `migration` | `test/e2e/migration/original_v2` | Prove expiration-bearing histories and unapplied source logs fail before target creation across 1→1, 1→3, 3→1, 3→3 and 3→5; prove an original empty group retains credentials, membership and first-write behavior through native startup. | `GOWORK=off go test -tags=e2e ./test/e2e/migration/original_v2 -count=1 -timeout=5m` |
| `migration` | `test/e2e/migration/ordinary_history` | Prove original ordinary histories migrate across 1→1, 1→3, 3→1, 3→3 and 3→5 with retained credentials/fields, sequential appends, idempotency, full restart and Channel Leader failover. | `GOWORK=off go test -tags=e2e ./test/e2e/migration/ordinary_history -count=1 -timeout=12m -p=1` |
| `backup` | `test/e2e/backup/scheduled_restore` | Prove authenticated Manager plan enablement publishes an initial 256-Hash-Slot full archive and restores exact point-in-time business state in a real single-node cluster. | `GOWORK=off go test -tags=e2e ./test/e2e/backup/scheduled_restore -count=1 -timeout 15m -p=1` |
| `backup` | `test/e2e/backup/three_node_restore` | Prove a shared-repository three-node full backup resumes after Controller Leader loss and restores point-in-time state across all current replicas. | `GOWORK=off go test -tags=e2e ./test/e2e/backup/three_node_restore -count=1 -timeout 15m -p=1` |
| `opsmcp` | `test/e2e/opsmcp/three_node` | Prove one token works through node 2 and node 3, cross-node pprof is owner-authorized, owner outage fails closed, and durable desired state resumes after owner restart. | `GOWORK=off go test -tags=e2e ./test/e2e/opsmcp/three_node -count=1 -timeout 3m -p=1` |

## User and Channel send bans

`send_ban` verifies independent user/source-Channel restrictions, cross-ingress
cache freshness, WKProto and HTTP admission, atomic changes and CAS.
Run `GOWORK=off go test -tags=e2e ./test/e2e/message/send_ban -count=1 -timeout=8m -p=1 -v`.
The scenario writes a JSON report (override with `WK_E2E_SEND_BAN_REPORT`).
`send_ban` also contains the opt-in Issue #977 independent-caller baseline;
see its scenario instructions for frozen-binary execution, actual placement,
counter/resource cuts, optional separate profiles and exact complete history.
These characterization results do not replace the unchanged 500 SEND/s gates.
`WK_E2E_SEND_BAN_100K=1` enables `TestHundredKGroupSendBan` (six-minute test bound)
and the `.100k.json` companion report. Backup restore scenarios also checkpoint
both policy scopes; `WK_E2E_SEND_BAN_RESTORE_REPORT` sets their artifact base.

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

The send-ban Issue #977 fixed-arrival diagnostic is opt-in and uses the existing
real-process scaffold. `send_ban/AGENTS.md` records its frozen-binary command,
eight-minute bound, exact arrival/observation counts, full response identities,
calibrated process CPU, failure receipts and complete history. It supplements
the historical characterization without changing its acceptance or capacity gates.

The separate fixed-load v2 uses `TestPermissionCallerFixedLoadV2` and retains
bounded caller FIFO residence, monotonic phase offsets, exact raw metrics/TOML
and canonical config identities. See `message/send_ban/AGENTS.md`; V1 remains
separately executable and its failures retain their original meaning.

The `message/person_allowlist` scenario proves personal whitelist addition prepares
both Memberships before SEND and activates only the owner in 256-Hash-Slot
single-node and three-node clusters, preserving badge/history boundaries and
whole-cluster restart state. Run `WK_E2E_PERSON_ALLOWLIST_REPORT_DIR=/absolute/report-directory GOWORK=off go test -tags=e2e ./test/e2e/message/person_allowlist -count=1 -timeout=5m -p=1 -v`; its per-topology JSON is written after process cleanup.
