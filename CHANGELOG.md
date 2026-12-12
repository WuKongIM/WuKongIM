# Changelog

WuKongIM release notes are maintained here. User-visible pull requests add
their entries under `Unreleased`; before a tag is created, release maintainers
move those entries into a version section named for that exact tag.

## [Unreleased]

### 🚀 New Features / 新功能

- Add `wkcli bench capacity agent-group` (`internal/bench/agentgroup`) to benchmark `ChannelTypeAgentGroup = 12` Selective Wakeup (`wakeUids`) vs Broadcast (`wakeAll`) side-by-side over real JSON-RPC 2.0 WebSocket sessions (up to the 1,024-member ceiling): provisions human (`wake_mode=always`) and agent (`wake_mode=targeted`) members via public HTTP APIs, auto-discovers WebSocket routes via `GET /route`, verifies 100% delivery completeness, zero duplicate deliveries, and zero untargeted agent leaks as hard gates, aggregates multi-node Prometheus deltas (`wukongim_agent_group_delivery_recipients_total`, `go_memstats_alloc_bytes_total`, `go_memstats_mallocs_total`), writes deterministic `agent_group_report.json` and `summary.md` reports, and is verified by a black-box real-cluster E2E test (`test/e2e/message/agent_group/agent_bench_test.go`). / 新增 `wkcli bench capacity agent-group`（`internal/bench/agentgroup`）压测子命令，通过真实 JSON-RPC 2.0 WebSocket 会话对 `ChannelTypeAgentGroup = 12`（最高 1,024 成员上限）的选择性唤醒（`wakeUids`）与全员广播（`wakeAll`）进行同场景并排对比压测：通过公共 HTTP API 批量准备人类（`wake_mode=always`）与 Agent（`wake_mode=targeted`）成员、自动经 `GET /route` 发现 WebSocket 入口、以 100% 投递完整、0 重复投递与 0 非目标 Agent 泄露作为硬门控，并聚合采集多节点 Prometheus 指标增量（`wukongim_agent_group_delivery_recipients_total`、`go_memstats_alloc_bytes_total`、`go_memstats_mallocs_total`）、输出确定性 `agent_group_report.json` 与 `summary.md` 对比报告，配齐真实集群黑盒 E2E 验证（`test/e2e/message/agent_group/agent_bench_test.go`）。

- Add the Manager Web UI AgentGroup (`ChannelTypeAgentGroup = 12`) Observability & Control panel (`/business/agent-groups`) and Manager HTTP APIs (`GET /manager/channels/12/:channel_id/agent-group`, `PATCH .../agent-group/policy`, `POST .../agent-group/member-attributes`, `POST .../agent-group/members/add`) plus decoded `agent_routing` metadata on `GET /manager/messages` and its message detail sheet: inspect bounded anti-loop guard state (`consecutive_agent_turns`, `last_human_seq`, `soft_frozen`, optional derived `t1/12/...` Thread scope), tune `max_consecutive_agent_turns` / `max_hop_depth` (`1..64`, lifting soft-freeze), toggle member `wake_mode` / `read_only` inline, add members by preset role (`agent`, `coordinator`, `human`, `observer`), and inspect causal `trace_id` relay chains with hop-limit highlights, backed by real-cluster black-box E2E tests (`test/e2e/message/agent_group/agent_manager_test.go`). / 新增 Manager 管理后台 Agent 群（`ChannelTypeAgentGroup = 12`）观测与管控台（`/business/agent-groups`）及配套 Manager HTTP API（`GET /manager/channels/12/:channel_id/agent-group`、`PATCH .../agent-group/policy`、`POST .../agent-group/member-attributes`、`POST .../agent-group/members/add`），并在 `GET /manager/messages` 及其消息详情抽屉中透出解码后的 `agent_routing` 元数据：支持查看有界尾扫描防死循环守卫状态（`consecutive_agent_turns`、`last_human_seq`、`soft_frozen` 及可选派生 `t1/12/...` 讨论串视图）、动态调整 `max_consecutive_agent_turns`/`max_hop_depth`（`1..64` 并可解除软冻结）、行内切换成员 `wake_mode`/`read_only`、按预设角色（`agent`/`coordinator`/`human`/`observer`）新增成员以及按 `trace_id` 聚合可视化多跳接力链与跳数上限高亮，并配齐真实集群黑盒 E2E 验证（`test/e2e/message/agent_group/agent_manager_test.go`）。

- Add zero-dependency Python (`docs-site/examples/agent-worker-python`, Python 3.10+ stdlib RFC 6455 `asyncio` WebSocket client) and TypeScript/Node.js (`docs-site/examples/agent-worker-ts`, Node 22+ built-in `WebSocket`/`fetch` + strict `.d.mts` types) `AgentWorker` reference SDKs, framework adapters (LangGraph / OpenAI Agents SDK and Vercel AI SDK), and loopback `ColdStartWebhookServer` helpers (`msg.offline` plain/gzip cold-start wakeups and `agent.loop_limit` alerts) for `ChannelTypeAgentGroup = 12`, backed by cross-language real-cluster E2E tests (`test/e2e/message/agent_group/agent_sdk_test.go`), `docs-site` CI verification hooks, and bilingual tutorial guides. / 为 `ChannelTypeAgentGroup = 12` 新增零外部依赖的 Python（`docs-site/examples/agent-worker-python`，基于 Python 3.10+ 标准库实现 RFC 6455 `asyncio` WebSocket 客户端）与 TypeScript/Node.js（`docs-site/examples/agent-worker-ts`，基于 Node 22+ 内置 `WebSocket`/`fetch` 与完整严格 `.d.mts` 类型声明）轻量 `AgentWorker` 参考 SDK、主流 AI 框架适配器（LangGraph / OpenAI Agents SDK 与 Vercel AI SDK）以及内置回环 `ColdStartWebhookServer`（支持 `msg.offline` 明文与 gzip 压缩离线冷启动唤醒及 `agent.loop_limit` 告警），并补齐跨语言真实集群黑盒 E2E（`test/e2e/message/agent_group/agent_sdk_test.go`）、`docs-site` CI 自动化校验与中英双语教程。

- Add two active-wakeup modes to `cmd/wkagentmcp` so external AI agents can react to WuKongIM `ChannelTypeAgentGroup = 12` Selective Wakeups without idle polling: add `--enable-claude-channel` over MCP `stdio` (advertising experimental `claude/channel` capability and pushing `notifications/claude/channel` frames with sanitized `[a-zA-Z0-9_]` metadata for `recv` and terminal `stream.finish` handoffs, including parent-filtered derived `t1/12/...` Threads while suppressing self-echoes and `stream.delta` noise), and add the `wkagentmcp watch` event-driven subcommand (zero idle LLM tokens, strict per-channel FIFO serialization with bounded `--max-concurrency` and `--exec-timeout`, shell-free single-pass template expansion plus `stdin` JSON and `WK_*` env vars, JSONL stdout mode, and optional `--mcp-listen` embedded loopback Streamable HTTP `/mcp` sharing the watcher's single WebSocket session to avoid `presence_conflict` kicks). / 为 `cmd/wkagentmcp` 新增两种主动唤醒模式，使外部 AI Agent 无需空转轮询即可实时响应 WuKongIM `ChannelTypeAgentGroup = 12` 的选择性唤醒：在 MCP `stdio` 模式下新增 `--enable-claude-channel`（声明实验性 `claude/channel` 能力，并针对 `recv` 与终态 `stream.finish` 主动推送携带合规 `[a-zA-Z0-9_]` 元数据的 `notifications/claude/channel` 通知，支持按父群过滤同时匹配派生 `t1/12/...` 讨论串，自动屏蔽自身回显与 `stream.delta` 噪音）；新增通用事件驱动子命令 `wkagentmcp watch`（空闲 0 LLM Token 消耗，支持同频道严格 FIFO 串行、跨频道有界 `--max-concurrency` 与 `--exec-timeout`、免 shell 注入的单次占位符展开与 `stdin` JSON / `WK_*` 环境变量注入、纯 JSONL 标准输出模式，以及可选 `--mcp-listen` 内置回环 Streamable HTTP `/mcp` 服务共享 watcher 唯一 WebSocket 会话以避免同 UID `presence_conflict` 互踢）。

- Add Phase 1.5 Multi-Agent developer tooling, interactive Swarm Demo, and bilingual v3 documentation: ship standalone Go MCP bridge `cmd/wkagentmcp` (stdio and `CrossOriginProtection`-guarded Streamable HTTP with persistent reconnecting JSON-RPC WebSocket inbox, 8 default messaging/read tools, and 4 `--enable-admin-tools`-gated channel admin tools); ship the embedded `/swarmdemo/` Multi-Agent Swarm Demo integrated into the 7-Demo catalog (`node demo/start.mjs`, `demo/home/`, `internal/access/api/demoui/swarmdist/`) demonstrating Selective Wakeup, `stream.finish` handoff, derived `t1/12/...` Threads, and `reason_code=31` anti-loop soft-freeze/reset; and align `docs-site/` OpenAPI (51 Product HTTP operations, 6 Webhooks including opt-in `agent.loop_limit`, JSON-RPC `agentRouting`, `ReasonAgentLoopLimitExceeded = 31`, and `RPCSlotAgentGroupRead = 114`) alongside bilingual `AgentGroup (12)` and `wkagentmcp` guides. / 新增多 Agent 协作 1.5 期开发者工具、交互式多 Agent 协作演示与中英双语 v3 文档：发布独立 Go 原生 MCP 桥接工具 `cmd/wkagentmcp`（支持 stdio 与带 `CrossOriginProtection` 防护的 Streamable HTTP、持久重连 JSON-RPC WebSocket 收件箱、默认 8 个消息/只读工具及 `--enable-admin-tools` 门控的 4 个频道管理工具）；新增嵌入式 `/swarmdemo/` 多 Agent 协作演示并完整接入 7 合 1 Demo 目录（`node demo/start.mjs`、`demo/home/`、`internal/access/api/demoui/swarmdist/`），直观呈现选择性唤醒、`stream.finish` 接力、派生 `t1/12/...` 讨论串与 `reason_code=31` 防循环软冻结及人类重置；并全面对齐 `docs-site/` 公共文档契约（51 条 Product HTTP OpenAPI、6 个 Webhook 含按需开启的 `agent.loop_limit`、JSON-RPC `agentRouting`、`ReasonAgentLoopLimitExceeded = 31`、`RPCSlotAgentGroupRead = 114`）及中英双语 `AgentGroup (12)` 与 `wkagentmcp` 指南。

- Add Phase 1 Multi-Agent Communication Infrastructure (`ChannelTypeAgentGroup = 12`) with orthogonal per-channel member attributes (`actor_kind: human|agent`, `wake_mode: always|targeted`, `read_only: bool`; preset aliases `human`, `coordinator`, `agent`, `observer`; immutable in-place `actor_kind`, hard 1,024-member cap), `POST /channel/member_attributes` and paginated `GET /channel/members` APIs, protocol-level durable `agent_routing` (`SourceAgentGroup = 3`, wire v3) on HTTP `/message/send` and JSON-RPC `send`/`RECV`, Selective Wakeup across durable/transient/thread (`t1/12/...`) sends and deferred `stream.finish` handoffs with strict single-wakeup and Presence-confirmed offline webhooks, Leader-local O(1) anti-loop Chain Guards (`ReasonAgentLoopLimitExceeded = 31`, soft-freeze auto-reset on human durable sends, <=64-record failover tail rebuild, opt-in 10s rate-limited `agent.loop_limit` webhook), differential human-only `/conversation/list` membership projection with authoritative read/thread-send fallback, four low-cardinality `wukongim_agent_group_*` Prometheus counters, and full `pkg/db/inspect` & `pkg/db/transfer` support. / 新增多 Agent 协作通信基础设施一期（`ChannelTypeAgentGroup = 12`）：支持频道级正交成员属性（`actor_kind: human|agent`、`wake_mode: always|targeted`、`read_only: bool` 及 `human`/`coordinator`/`agent`/`observer` 预设角色、`actor_kind` 就地不可变、1,024 成员硬上限）及 `POST /channel/member_attributes`、`GET /channel/members` 分页接口；在 HTTP `/message/send` 与 JSON-RPC `send`/`RECV` 上支持协议级持久化 `agent_routing`（`SourceAgentGroup = 3`，wire v3）；提供覆盖持久/瞬时/子线程（`t1/12/...`）及流式 `stream.finish` 延迟移交（严格单次唤醒 + Presence 确认离线推送）的选择性唤醒（Selective Wakeup）；内置 Leader 本地 O(1) 防死循环熔断器（`ReasonAgentLoopLimitExceeded = 31`、人类消息自动解冻、切主 <=64 条尾扫描重建及按需开启的 10s 限频 `agent.loop_limit` Webhook）；实现仅面向人类成员的差分会话投影与全链路权威回退读权限、4 项低基数 `wukongim_agent_group_*` Prometheus 指标，以及完整的 `pkg/db/inspect` 与 `pkg/db/transfer` 导出导入校验支持。

### ⬆️ Upgrade Notes / 升级说明

- Upgrade all cluster nodes before creating `channel_type = 12` AgentGroup channels so every 256-Hash-Slot leader recognizes metadata tables `30`/`31`, Slot FSM commands `85`–`89`, read RPC `114`, and `publication_metadata` wire version `3`; rolling back after writing `channel_type = 12` data requires restoring a pre-feature backup. / 在创建 `channel_type = 12` AgentGroup 频道前，请先完成集群全部节点滚动升级，以确保各 256 Hash Slot 主节点均支持元数据表 `30`/`31`、Slot FSM 命令 `85`–`89`、读 RPC `114` 与 `publication_metadata` wire v3；写入 `channel_type = 12` 数据后如需回滚，须恢复升级前备份。

### 🔧 Improvements / 改进

- Scale the 64 MiB message store's Pebble `CompactionDebtConcurrencyBytes` step in `pkg/db/message` (`128 MiB -> 512 MiB`, `2× LBaseMaxBytes`) so healthy steady-state LBase compaction debt (`~250–500 MiB` at low L0 read amplification) compacts smoothly without bursting 3–4 simultaneous L5/L6 compactions across every replica at once (while keeping L0-depth 6/12/18 and high-debt scaling intact), and widen local three-node shakeout `/metrics` scrape timeouts (`3s -> 10s`) in `scripts/run-wukongim-three-node-chat-lifecycle-shakeout.sh` so ~1.16 MiB Prometheus snapshots are not truncated during transient I/O bursts. / 将 `pkg/db/message` 64 MiB 消息库的 Pebble `CompactionDebtConcurrencyBytes` 步长从 `128 MiB` 调整至 `512 MiB`（`2× LBaseMaxBytes`），使健康低读放大稳态下的常规 LBase compaction debt（约 250–500 MiB）按基线平滑压缩，避免三副本同时爆发 3–4 路 L5/L6 并发 compaction 冲击磁盘与尾延迟（保留 L0 深度 6/12/18 与高 debt 自动扩并发能力）；同时将 `scripts/run-wukongim-three-node-chat-lifecycle-shakeout.sh` 本地 `/metrics` 抓取超时由 `3s` 放宽至 `10s`，避免约 1.16 MiB 的 Prometheus 快照在瞬时 I/O 波动期被截断。

- Buffer sequential Pebble `.sst` table writes in `pkg/db/internal/engine` (`bufferedTableFS`: pooled `1 MiB` buffer on Darwin, `256 KiB` elsewhere, strictly flushed before every `Sync`/`SyncData`/`SyncTo`/`Read`/`Stat`/`Close` barrier with sticky fail-closed error handling while keeping WAL `.log` and `MANIFEST` writes unbuffered above disk health checks) and align the 64 MiB-memtable message store's LSM sizing in `pkg/db/message` (`LBaseMaxBytes = 256 MiB`, `TargetFileSizeBase = 16 MiB` doubling up to `128 MiB`, `FlushSplitBytes = 32 MiB`, unchanged SSTable format and full rollback compatibility), eliminating Pebble's default 4 KiB `bufio.Writer` syscall amplification and tiny 2–8 MiB SSTable fragmentation under sustained synced writes (local Apple M4 3-DB concurrent synced-WAL APFS probe: memtable flush duration **`5,792 ms -> 123 ms` (`47.1×` faster)**, SSTable `Write` syscalls `8,393 -> 33` / `16,910 ms -> 93.9 ms`). / 在 `pkg/db/internal/engine` 中为新建不可变 Pebble `.sst` 表文件引入池化顺序写缓冲（`bufferedTableFS`：Darwin `1 MiB`、其他平台 `256 KiB`，位于磁盘健康检查层之上，所有 `Sync`/`SyncData`/`SyncTo`/`Read`/`Stat`/`Close` 屏障前严格刷盘并保持粘性失败封闭语义，WAL `.log` 与 `MANIFEST` 写路径保持零缓冲），并在 `pkg/db/message` 中将 64 MiB memtable 消息库的 LSM 参数对齐为 `LBaseMaxBytes = 256 MiB`、`TargetFileSizeBase = 16 MiB`（逐层翻倍上限 `128 MiB`）与 `FlushSplitBytes = 32 MiB`（不改变 SSTable 磁盘格式，支持无缝回滚），消除 Pebble 默认 4 KiB `bufio.Writer` 在并发 WAL 同步刷盘下的高频 `write()` 系统调用放大及 2–8 MiB 碎文件压缩风暴（本地 Apple M4 3-DB 并发同步 WAL APFS 实测：memtable flush 耗时由 **`5,792 ms` 降至 `123 ms`（提速 47.1 倍）**，`.sst` `Write` 调用由 `8,393` 次降至 `33` 次、总耗时由 `16,910 ms` 降至 `93.9 ms`）。

- Optimize 3-node `mixed-send` and `channel-append` hot-path allocations across Multi-Raft storage work/checkpoint encoding, Controller Raft batch codec/transport/snapshot validation, Slot FSM batch decoding/canonicalization, single-waiter channel append proposal scratch reuse, pooled channel-append timeout timers/canonical key propagation, and opt-in borrowed transport observer samples (100% pure safe Go, zero `unsafe`, unchanged wire/storage/Raft/quorum semantics; local Apple M4 3-node 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` **`-3.7%` bytes** `26,447 -> 25,464 B/op`, `233 -> 230 allocs/op`, `all-p99` `47.74 -> 46.78 ms`; `BenchmarkThreeNodeChannelAppend500QPS` **`-2.5%` bytes** `13,611 -> 13,271 B/op` / **`-2.3%` allocs** `44 -> 43 allocs/op`; `BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` neutral at `212 allocs/op` and `175.2 ms` p99): pool `storageWork` on `pkg/slot/multiraft` `storagePipeline` (drained on `close()`, recycled atomically across `append`/`apply` parts), widen inline response/entry buffers to 4, and add a byte-exact JSON encoder for ASCII `encodeCheckpointProof`; add zero-map small-batch destination grouping in `pkg/cluster/control` `RaftTransport.Send`, a byte-exact scalar `raftpb.Message` fast JSON codec in `EncodeRaftBatch`/`DecodeRaftBatch` with full `encoding/json` fallback, and zero-alloc inline validation for small clusters in `control.Snapshot.Validate()` and `pkg/controller/state` (`validateNodes`, `validateSlots`, `validateControllers`, `validateNodeHealthReports`, `validateTasks`); add zero-alloc TLV entry count hints (`countTLVEntriesHint`), `slices.SortFunc` (`len > 1`), struct-key deduplication, and `<= 2`-UID limit fast paths in `pkg/slot/fsm`; add `SingleWaiterScratch` + `ProposeAppendBatchInto` (`pkg/channel/machine`) wired into `pkg/channel/reactor` quorum flushes with detached single-record storage on `pkg/channel/worker.NewQuorumCommitTask`; add an instance-scoped `appendTimeoutPool` (drained in `Service.Close()`) with `InstallLocalTimerNotify`/`InstallCancelNotify` (`pkg/cluster/channels`), wire it into pooled `pkg/channel/reactor.Future.AwaitAppendBatch`, and propagate `meta.Key` without mutating caller requests via `AppendBatchWithKey` (`pkg/channel/service`); and add opt-in `SupportsBorrowedSamples()` in `pkg/transport/internal/core` `ObserverDrain.drainAggregates`, forwarded through `pkg/cluster/net` `transportClientObserver` and `internal/app` `transportMetricsObserver`/`multiTransportObserver`. / 深度优化三节点 `mixed-send` 与 `channel-append` 热路径内存分配，覆盖 Multi-Raft 异步存储任务与检查点编码、Controller Raft 批编解码/发送分组/快照校验、Slot FSM 批量命令解码与规范化、频道单等待者写入提案暂存复用、频道写入超时计时器池与规范键透传，以及传输层同步观测样本借用（全量纯安全 Go、零 `unsafe`、网络/存储/Raft/仲裁语义零变更；本地 Apple M4 三节点 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` 字节降 **3.7%** `26,447 → 25,464 B/op`、分配 `233 → 230 allocs/op`、`all-p99` `47.74 → 46.78 ms`；`BenchmarkThreeNodeChannelAppend500QPS` 字节降 **2.5%** `13,611 → 13,271 B/op`、分配降 **2.3%** `44 → 43 allocs/op`；`BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` 保持中性 `212 allocs/op` 与 `175.2 ms` p99）：在 `pkg/slot/multiraft` `storagePipeline` 新增随 `close()` 排空的 `storageWork` 池并跨 `append`/`apply` 原子引用回收、将内联响应/条目缓冲扩至 4 项，并为 ASCII `encodeCheckpointProof` 实现逐字节等价 JSON 编码；在 `pkg/cluster/control` 新增 `RaftTransport.Send` 小批量无映射分组、带完整 `encoding/json` 回退的标量 `raftpb.Message` 逐字节等价 JSON 快路径，并在 `control.Snapshot.Validate()` 与 `pkg/controller/state`（`validateNodes`/`validateSlots`/`validateControllers`/`validateNodeHealthReports`/`validateTasks`）为中小集群消除校验映射分配；在 `pkg/slot/fsm` 新增零分配 TLV 条目计数提示（`countTLVEntriesHint`）、`len > 1` 保护的 `slices.SortFunc`、无 `fmt.Sprintf` 结构体键去重与 `<= 2` UID 限额快路径；在 `pkg/channel/machine` 新增 `SingleWaiterScratch`/`ProposeAppendBatchInto` 接入 `pkg/channel/reactor` 仲裁刷盘，并在 `pkg/channel/worker.NewQuorumCommitTask` 内联隔离单条记录杜绝跨协程别名；在 `pkg/cluster/channels` 新增随 `Service.Close()` 排空的实例级 `appendTimeoutPool` 与 `InstallLocalTimerNotify`/`InstallCancelNotify` 接入 `pkg/channel/reactor.Future.AwaitAppendBatch`，并通过 `pkg/channel/service` `AppendBatchWithKey` 无副作用透传 `meta.Key`；并在 `pkg/transport/internal/core` `ObserverDrain.drainAggregates` 新增按需启用的 `SupportsBorrowedSamples()`，经 `pkg/cluster/net` `transportClientObserver` 与 `internal/app` `transportMetricsObserver`/`multiTransportObserver` 透传。

- Optimize 3-node `mixed-send` and `channel-append` hot-path allocations across send-permission cohorts, reactor futures, zero-alloc cancellation notifications, quorum voter progress, worker batch results, channel metadata apply shards, leader hash-slot lookups, sparse idempotency filters, and presence/delivery RPC clients (100% pure safe Go, zero `unsafe`, unchanged wire/storage/Raft/quorum semantics; local Apple M4 3-node 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` **`-12.9%` bytes** `31,493 -> 27,426 B/op` / **`-8.3%` allocs** `254 -> 233 allocs/op` / `all-p99` `48.19 -> 47.18 ms`; `BenchmarkThreeNodeChannelAppend500QPS` **`-4.4%` bytes** `14,402 -> 13,763 B/op` / **`-15.4%` allocs** `52 -> 44 allocs/op`; `BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` neutral at `212 allocs/op`): remove unused inline result slots from `pkg/slot/proxy` `sendPermissionCohortMember`, widen `inlineReads` to 4 facts, pool bounded cap-8 result slices and leaf-locked `cohortExecTimer` deadline timers (drained in `CloseSendPermissionReads`), and embed zero-alloc `cohortExecContext` inside `sendPermissionCohort`; replace `sync.Once` with resettable `completed atomic.Uint32` and lazy `Done()` on `pkg/channel/reactor.Future`, add bounded `Group.AcquireFuture`/`ReleaseFuture` pooling (drained in `Group.Close()`, wired in `pkg/channel/service` `AwaitAppendBatch`/`AwaitStatus`), and embed `inlinePendingAppendOrder [2]ch.OpID` on `pkg/channel/machine.ChannelState`; add structural zero-alloc `InstallCancelNotify`/`DetachCancelNotify` across `ownerTimeoutContext` (`pkg/channel/replication`), `serviceExecContext` (`pkg/transport/internal/rpc`), and `cohortExecContext`, wired into `Conn.callInternal` (`pkg/transport/internal/conn`) via `Completion.PoolWakeFunc` and `Coordinator.submitResult` (`pkg/db/internal/commit`) with non-blocking queue admission, and inline 4 voters inside `durableProgress` (`pkg/channel/replication`); add single-item and stack-backed `[8]Result` fast paths in `pkg/channel/worker` `batch.go`; inline uncontended single-active ownership with lazy `Done` channels in `pkg/cluster/channels` `channelMetaApplyShard`; read `controlSnapshot.HashSlots` directly in `pkg/cluster` `LocalLeaderHashSlots`/`ListRunnableMigrationTasks` without cloning `PresenceState`; pre-size `idempotencyMembershipFilter.primary` to 16 on first sparse insert (`pkg/db/message`); and add opt-in `CallRPCOwned` decoding with deterministic `OwnedBuffer.Release()` in `internal/access/node` `presence_rpc.go` and `delivery_rpc.go`. / 深度优化三节点 `mixed-send` 与 `channel-append` 热路径内存分配，覆盖发送权限聚合批次、Reactor Future 池化、零分配取消通知、仲裁投票进度、工作池批结果、频道元数据应用分片、主节点 HashSlot 查询、稀疏幂等过滤器及在线路由/投递 RPC 客户端（全量纯安全 Go、零 `unsafe`、网络/存储/Raft/仲裁语义零变更；本地 Apple M4 三节点 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` 字节降 **12.9%** `31,493 → 27,426 B/op`、分配降 **8.3%** `254 → 233 allocs/op`、`all-p99` `48.19 → 47.18 ms`；`BenchmarkThreeNodeChannelAppend500QPS` 字节降 **4.4%** `14,402 → 13,763 B/op`、分配降 **15.4%** `52 → 44 allocs/op`；`BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` 稳定在 `212 allocs/op`）：移除 `pkg/slot/proxy` `sendPermissionCohortMember` 中未使用的内联结果槽、将 `inlineReads` 扩至 4 项、池化有界容量 8 结果切片与独立叶锁保护的 `cohortExecTimer` 超时计时器（在 `CloseSendPermissionReads` 回收）并在 `sendPermissionCohort` 内嵌零分配 `cohortExecContext`；在 `pkg/channel/reactor.Future` 以可重置 `completed atomic.Uint32` 与惰性 `Done()` 替代 `sync.Once`，新增有界 `Group.AcquireFuture`/`ReleaseFuture` 池（在 `Group.Close()` 排空，接入 `pkg/channel/service` `AwaitAppendBatch`/`AwaitStatus`），并在 `pkg/channel/machine.ChannelState` 内嵌 `inlinePendingAppendOrder [2]ch.OpID`；在 `ownerTimeoutContext`（`pkg/channel/replication`）、`serviceExecContext`（`pkg/transport/internal/rpc`）与 `cohortExecContext` 实现零分配取消通知 `InstallCancelNotify`/`DetachCancelNotify`，经 `Completion.PoolWakeFunc` 接入 `Conn.callInternal`（`pkg/transport/internal/conn`）及非阻塞入队的 `Coordinator.submitResult`（`pkg/db/internal/commit`），并在 `durableProgress` 中内联 4 投票节点；在 `pkg/channel/worker` `batch.go` 新增单任务与栈上 `[8]Result` 批处理快路径；在 `pkg/cluster/channels` `channelMetaApplyShard` 内联无竞争单活跃槽与惰性等待通道；在 `pkg/cluster` `LocalLeaderHashSlots`/`ListRunnableMigrationTasks` 直接读取 `controlSnapshot.HashSlots` 免去 `PresenceState` 深拷贝；在 `pkg/db/message` 首次稀疏插入时将 `idempotencyMembershipFilter.primary` 预分配至 16；并在 `internal/access/node` `presence_rpc.go` 与 `delivery_rpc.go` 接入按需启用的 `CallRPCOwned` 池化响应解码与确定性 `OwnedBuffer.Release()`。

- Optimize 3-node `mixed-send` and `channel-append` hot-path allocations across Raft log persistence, Multi-Raft async storage work, quorum replication fences/codecs, channel reactor/machine append state, bounded batch pool slices, and cluster leader/transport observers (100% pure safe Go, zero `unsafe`, unchanged wire/storage/Raft/quorum semantics; local Apple M4 3-node 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` **`-5.6%` bytes** `32,388 -> 30,566 B/op` / **`-4.5%` allocs** `265 -> 253 allocs/op` / `47.91 ms` p99; `BenchmarkThreeNodeChannelAppend500QPS` **`-4.0%` bytes** `14,475 -> 13,893 B/op` / **`-7.1%` allocs** `56 -> 52 allocs/op`; `BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` neutral at `212 allocs/op`): track `(confStateValid, confStateSnapIndex, confStateCommit, maxConfChangeIndex)` in `pkg/raftlog` `scopeWriteState` to skip redundant `deriveConfState` replays on steady-state normal tail appends while preserving copy-on-write snapshot/ConfState immutability, pool `*writeRequest` with inline typed ops and reusable `done` channels, reuse write-worker batch/state/marshal buffers, and add fixed-size key and `logMeta.marshalInto` encoders; embed `inlineLease` plus shared single-response/single-entry backing buffers inside `pkg/slot/multiraft` `storageWork` and keep `slot.storageCompletions` backed by an inline `[4]storageCompletion` array; store `AuthorityFence` values inside instance-scoped `storeSyncScratch.fences` in `pkg/channel/replication` `storeAdapter.SyncInto` and deduplicate adjacent suffixes (such as `ChannelID.ID` within `ChannelKey`) in `exchangeCursor.materialize`; embed single-message `inlineRecord` in `pkg/channel/reactor` `appendRequest`, inline single-inflight cancel contexts on `runtimeChannel`, and add `ApplyQuorumCommittedInto` (`pkg/channel/machine`) backed by reactor-owned `replyScratch`; add opt-in `ReuseBatchSlice` (clearing references on return, panic, and cancellation) to `pkg/workqueue.BoundedBatchPool` and enable it for verified non-retaining handlers in `pkg/channel/worker` and `pkg/channel/replication`; reuse per-loop scratch slices and short-circuit unchanged `routing.Table` publications in `pkg/cluster` `refreshDefaultSlotLeaders`; and bound-cache transport `"<service> retained"` and small node/service ID labels in `internal/app` `transportMetricsObserver`. / 深度优化三节点 `mixed-send` 与 `channel-append` 热路径内存分配，覆盖 Raft 日志持久化、Multi-Raft 异步存储任务、仲裁同步围栏与编解码、频道 Reactor/状态机写入、有界批处理池切片复用及集群主节点/传输观测（全量纯安全 Go、零 `unsafe`、网络/存储/Raft/仲裁语义零变更；本地 Apple M4 三节点 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` 字节降 **5.6%** `32,388 → 30,566 B/op`、分配降 **4.5%** `265 → 253 allocs/op`、`all-p99` `47.91 ms`；`BenchmarkThreeNodeChannelAppend500QPS` 字节降 **4.0%** `14,475 → 13,893 B/op`、分配降 **7.1%** `56 → 52 allocs/op`；`BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` 稳定在 `212 allocs/op`）：在 `pkg/raftlog` `scopeWriteState` 中跟踪 `(confStateValid, confStateSnapIndex, confStateCommit, maxConfChangeIndex)` 跳过稳态普通日志追加时的冗余 `deriveConfState` 重放并维持快照/ConfState 写时复制不可变，池化带内联操作类型与可复用 `done` 通道的 `*writeRequest`，复用写协程批处理/状态/序列化缓冲，并新增定长键与 `logMeta.marshalInto` 编码；在 `pkg/slot/multiraft` `storageWork` 中内嵌 `inlineLease` 与共享单响应/单条目缓冲，并为 `slot.storageCompletions` 引入 `[4]storageCompletion` 内联数组；在 `pkg/channel/replication` `storeAdapter.SyncInto` 中将 `AuthorityFence` 存入实例级 `storeSyncScratch.fences`，并在 `exchangeCursor.materialize` 中对相邻后缀（如 `ChannelKey` 内的 `ChannelID.ID`）去重共享；在 `pkg/channel/reactor` 中为单条消息 `appendRequest` 内嵌 `inlineRecord`、为 `runtimeChannel` 内联单并发取消上下文，并在 `pkg/channel/machine` 新增由 Reactor 独占 `replyScratch` 承载的 `ApplyQuorumCommittedInto`；在 `pkg/workqueue.BoundedBatchPool` 新增按需启用的 `ReuseBatchSlice`（正常返回、panic 与取消前均清空引用）并接入 `pkg/channel/worker` 与 `pkg/channel/replication`；在 `pkg/cluster` `refreshDefaultSlotLeaders` 复用轮询切片并跳过未变更 `routing.Table` 的冗余发布；并在 `internal/app` `transportMetricsObserver` 中有界缓存 `"<service> retained"` 与小节点/服务编号标签。

- Optimize 3-node `mixed-send` and `channel-append` hot-path allocations across Controller Raft status updates, hot Prometheus counters, storage iterators/batches/single-key permission snapshots, send-permission cohort timers/single-member fast paths, channel-append inbox coalescing/canonical key hints/inline append timings, and intrusive quorum-round cancellation hubs (100% pure safe Go, zero `unsafe`, unchanged wire/storage/Raft/quorum semantics; local Apple M4 3-node 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` **`-5.2%` bytes** `34,751 -> 32,941 B/op` / **`-12.2%` allocs** `303 -> 266 allocs/op`; `BenchmarkThreeNodeChannelAppend500QPS` **`-1.4%` bytes** `15,517 -> 15,293 B/op` / **`-6.7%` allocs** `60 -> 56 allocs/op`; `BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` neutral at `212 allocs/op`): switch `pkg/controller/raft` routine `failOnLeaderLoss`, `admitProposal`, `processReady`, and `updateStatus` checks from full `RawNode.Status()` (which deep-clones `Progress` maps) to zero-allocation `RawNode.BasicStatus()`, refreshing `Voters`/`Learners` via `updateStatusWithMembership` only on startup, `MsgSnap`, `ConfChange`, and snapshot application; lazily cache hot Prometheus series (`DiagnosticsMetrics.RecordDropped`/`RecordEvent`, `ChannelRuntimeMetrics.ObserveMetaCache`) in `pkg/metrics` without altering zero-observation exposition; pool `*Iter` wrappers in `pkg/db/internal/engine` `DB.ViewIter`/`Snapshot.ViewIter` and return `pebbleIterOptions` by value; add `fastShardLocks[256]`, zero-alloc inline single/two-slot commit locking (`lockSlotsForCommit`/`unlockSlotsAfterCommit`), embedded `batchCommitState` with lazy overlay maps, and a single-key direct MVCC read fast path in `ReadPermissionSnapshotInto` (preserving pinned Pebble snapshots for multi-fact and person-channel fence reads) in `pkg/db/meta`; pool `Store`-scoped collection timers (drained in `CloseSendPermissionReads`), add `inlineResults [2]PermissionMetadataReadResult`, and route single-member non-duplicate cohorts directly through `readSendPermissionMetadataBatchInto` in `pkg/slot/proxy`; replace per-wait `time.NewTimer`/`time.NewTicker` in `internal/runtime/channelappend` `channelWriter.waitForInboxCoalesce` with a reused writer-owned timer (released before `scheduled=false`) and event-driven `coalesceWake` channel; reuse canonical `req.ChannelKey` hints in `pkg/channel/service` `appendBatch`; store the common single-inflight `appendTiming` inline on `pkg/channel/reactor` `runtimeChannel`; add intrusive `NewCancelHubContext` (`pkg/channel/replication`, wired into `pkg/channel/worker.Pool` and detached on `Pool.Close()`) to eliminate per-commit `context.AfterFunc` allocations, reuse `ExchangeServer.HandleInto` validation maps on `exchangeServerScratch`, and pre-size/sort `hashSlotsOfPhysicalSlot` in `pkg/cluster`. / 深度优化三节点 `mixed-send` 与 `channel-append` 热路径内存分配，覆盖 Controller Raft 状态刷新、高频 Prometheus 指标、存储迭代器/批量写锁/单键权限快照、发送权限聚合计时器与单成员直通、频道写入聚合等待/规范键复用/内联计时及侵入式仲裁取消中心（全量纯安全 Go、零 `unsafe`、网络/存储/Raft/仲裁语义零变更；本地 Apple M4 三节点 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` 字节降 **5.2%** `34,751 → 32,941 B/op`、分配降 **12.2%** `303 → 266 allocs/op`；`BenchmarkThreeNodeChannelAppend500QPS` 字节降 **1.4%** `15,517 → 15,293 B/op`、分配降 **6.7%** `60 → 56 allocs/op`；`BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` 稳定在 `212 allocs/op`）：在 `pkg/controller/raft` 中将 `failOnLeaderLoss`、`admitProposal`、`processReady` 与常规 `updateStatus` 从深拷贝 `Progress` 映射的 `RawNode.Status()` 切换为零分配 `RawNode.BasicStatus()`，仅在启动、`MsgSnap`、`ConfChange` 与快照安装时通过 `updateStatusWithMembership` 刷新 `Voters`/`Learners`；在 `pkg/metrics` 中惰性缓存 `DiagnosticsMetrics.RecordDropped`/`RecordEvent` 与 `ChannelRuntimeMetrics.ObserveMetaCache` 高频序列且保持零观测不暴露语义；在 `pkg/db/internal/engine` 中池化 `DB.ViewIter`/`Snapshot.ViewIter` 的 `*Iter` 包装器并按值返回 `pebbleIterOptions`；在 `pkg/db/meta` 中新增 `fastShardLocks[256]`、单/双槽位免切片锁（`lockSlotsForCommit`/`unlockSlotsAfterCommit`）、内嵌 `batchCommitState` 配合惰性 overlay 映射，以及 `ReadPermissionSnapshotInto` 单键 MVCC 直读快路径（多键与单聊目录围栏读取保持 Pebble Snapshot 点时一致性）；在 `pkg/slot/proxy` 中新增在 `CloseSendPermissionReads` 回收的实例级计时器池、`inlineResults` 内联数组及单成员无重复直通 `readSendPermissionMetadataBatchInto`；在 `internal/runtime/channelappend` 中将 `waitForInboxCoalesce` 的逐次 `NewTimer`/`NewTicker` 轮询替换为随空闲释放的复用计时器与事件驱动 `coalesceWake` 通道；在 `pkg/channel/service` `appendBatch` 零分配复用规范 `req.ChannelKey` 提示；在 `pkg/channel/reactor` 内联单并发 `appendTiming`；在 `pkg/channel/replication` 与 `pkg/channel/worker` 新增侵入式 `NewCancelHubContext`（随 `Pool.Close()` 卸载）消除逐次提交 `context.AfterFunc` 分配、复用 `ExchangeServer.HandleInto` 校验映射，并在 `pkg/cluster` 中预计算容量排序 `hashSlotsOfPhysicalSlot`。

- Optimize 3-node `mixed-send` and `channel-append` hot-path allocations across follower quorum exchange decoding, deferred quorum commit callbacks, durable round contexts/timers, send-permission RPC execution, channel-append forwarding/scheduling, and Raft scope locks (100% pure safe Go, zero `unsafe`, unchanged wire/storage/quorum semantics; local Apple M4 3-node 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` **`-9.3%` bytes** `38,242 -> 34,669 B/op` / **`-7.9%` allocs** `329 -> 303 allocs/op` / `45.92 ms` p99; `BenchmarkThreeNodeChannelAppend500QPS` **`-13.3%` bytes** `18,064 -> 15,655 B/op` / **`-15.3%` allocs** `72 -> 61 allocs/op` / `37.56 ms` p99; `BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` neutral at `212 allocs/op`; `BenchmarkDecodeExchangeBatchBorrowedInto` **`288 B / 1 alloc`**; `BenchmarkRunDeferredQuorumCommitReceiver` **`2 -> 1 alloc/op`**): add capability-gated `DecodeExchangeBatchBorrowedInto` (`pkg/channel/replication`, `pkg/channel/store`, `pkg/cluster/channels`) reusing pooled `[]ch.Record` slabs and capacity-isolated `data[start:end:end]` payload slices only when backed by synchronous non-retaining `MessageDBFactory` (`SupportsBorrowedSyncPayloads`); add zero-closure `CommitReceiver` / `SubmitCommitReceiver` (`pkg/channel/replication`, `pkg/channel/worker`), pre-bound `durableRound.cancelFn`, non-escaping stack `followersBuf`, pointer-receiver `detachedRoundContext` (eliminating `context.withoutCancelCtx.Value` 16-byte boxing on every `rpctrace.Copy`), and inline-armed `ownerTimeoutContext` (eliminating per-call `&ownerTimeoutArmed{}`); hoist `publishSendPermissionFact`, add a single-envelope direct execution fast path, pre-size `routed`/`readsSlab`, and reuse pooled `sendPermReplyDecodeScratch` slices inside `serveAdmittedSendPermissionsInto` / `readSendPermissionSlotInto` / `serveAdmittedSendPermissionsBatchedInto` (`pkg/slot/proxy`); skip redundant `context.WithTimeout`/`WithCancel` wrappers in `Router.forwardBatch` when the caller deadline is already sooner, switch `channelappend.workerPool` to `ants.PoolWithFuncGeneric[workerTask]`, and pre-bind `shard.releaseAdmissionFn`, `channelWriter.advanceFn`, `Node.releaseWriteAdmissionFn` (`pkg/cluster`), and `scopeMutationLock.unlockFn` (`pkg/raftlog`). / 深度优化三节点 `mixed-send` 与 `channel-append` 热路径内存分配，覆盖从节点仲裁帧零拷贝解码、延迟仲裁提交零闭包回调、持久化轮次上下文与计时器、发送权限 RPC 执行、`channelappend` 转发与调度及 Raft 作用域锁（全量纯安全 Go、零 `unsafe`、网络/存储/仲裁语义零变更；本地 Apple M4 三节点 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` 字节降 **9.3%** `38,242 → 34,669 B/op`、分配降 **7.9%** `329 → 303 allocs/op`、p99 `45.92 ms`；`BenchmarkThreeNodeChannelAppend500QPS` 字节降 **13.3%** `18,064 → 15,655 B/op`、分配降 **15.3%** `72 → 61 allocs/op`、p99 `37.56 ms`；`BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` 稳定在 `212 allocs/op`；`BenchmarkDecodeExchangeBatchBorrowedInto` 降至 `288 B / 1 alloc`；`BenchmarkRunDeferredQuorumCommitReceiver` 分配 `2 → 1`）：在 `pkg/channel/replication`、`pkg/channel/store` 与 `pkg/cluster/channels` 中新增受 `MessageDBFactory.SupportsBorrowedSyncPayloads()` 能力门控的 `DecodeExchangeBatchBorrowedInto`，复用池化 `[]ch.Record` 连续块并以三索引子切片 `data[start:end:end]` 零拷贝隔离载荷容量；在 `pkg/channel/replication` 与 `pkg/channel/worker` 中新增零闭包 `CommitReceiver`/`SubmitCommitReceiver`、预绑定 `durableRound.cancelFn`、消除栈逃逸的 `followersBuf`、指针接收器 `detachedRoundContext`（消除 `rpctrace.Copy` 触发的 `context.withoutCancelCtx.Value` 16 字节装箱分配）及内联激活字段的 `ownerTimeoutContext`；在 `pkg/slot/proxy` 中外提 `publishSendPermissionFact`、新增单信封直通路径、预分配 `routed`/`readsSlab` 并在 `serveAdmittedSendPermissionsInto`/`readSendPermissionSlotInto`/`serveAdmittedSendPermissionsBatchedInto` 复用池化 `sendPermReplyDecodeScratch`；在 `internal/runtime/channelappend` 中于调用方截止更早时免去 `Router.forwardBatch` 冗余 `context.WithTimeout`/`WithCancel` 包装、将 `workerPool` 切换为 `ants.PoolWithFuncGeneric[workerTask]`，并预绑定 `shard.releaseAdmissionFn`、`channelWriter.advanceFn`、`pkg/cluster` `Node.releaseWriteAdmissionFn` 与 `pkg/raftlog` `scopeMutationLock.unlockFn`。

- Optimize TCP gateway, WKProto codec, and client `SEND`/`RECV`/`RECVACK` hot-path allocations and latency (100% pure safe Go, zero `unsafe`, unchanged wire/protocol semantics; local Apple M4 500 QPS `BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` **`-17.5%` allocs** `257 -> 212 allocs/op`, **`-2.3%` bytes** `38,353 -> 37,452 B/op`, `pending-to-write` p99 **`1.20 ms -> 29.1 µs` (-97.6%)**, `sendack-transport-write` p99 **`0.53 ms -> 0.34 ms` (-36%)**, `send` p99 **`176.4 ms -> 175.3 ms`**): pack `frame.RecvPacket` and `frame.SendPacket` fields pointer-first to shrink size class and GC scan range; add exact-2 KiB pointer-free `recvackSlabPool` (`51 × 40 B`), tiered single-allocation `DecodeFrameDetached` (`32/128/256/512/1024 B` inline payloads), stack-reusable `DecodeSendackInto`, and concrete `WriteSendPacket`/`WriteRecvackPacket` in `pkg/protocol/codec`; add `transport.OwnedObservedWriter` (`WriteOwnedObserved`) on `pkg/gateway/transport/gnet.stateConn` with unified zero-closure `writeTCPOwned`, pooled `pooledObservedWrite` callbacks for observed `SENDACK` writes, direct `submitOwnedSend` frame adoption when `OwnsDecodedFrames()` holds in `pkg/gateway/core`, and plaintext `DecodeFrameDetached` in `pkg/gateway/protocol/wkproto`; cap client writer `BatchMaxRecords` by `MaxInflight` (eliminating impossible `BatchMaxWait` stalls when `MaxInflight == 1`), add a non-blocking Unix `*net.TCPConn` `RawConn` fast write path on `writerCancelGuard` with full deadline/cancellation fallback, stack-encode `SendPacket` in `writeBatchWithGuard`, pool completed synchronous `pendingEntry` + `done` channels (with `timerStopped` + `writerDone` race/ABA guards) and inline low-concurrency free lists in `pkg/client/pending.go`, and wire `DecodeSendackInto` + `DecodeFrameDetached` into `pkg/client/reader.go`. / 深度优化 TCP 网关、WKProto 编解码与客户端 `SEND`/`RECV`/`RECVACK` 热路径分配与延迟（全量纯安全 Go、零 `unsafe`、协议与语义零变更；本地 Apple M4 500 QPS `BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` 分配降 **17.5%** `257 → 212 allocs/op`、字节降 **2.3%** `38,353 → 37,452 B/op`、`pending-to-write` p99 由 **`1.20 ms` 降至 `29.1 µs`（-97.6%）**、`sendack-transport-write` p99 由 **`0.53 ms` 降至 `0.34 ms`（-36%）**、`send` p99 由 **`176.4 ms` 降至 `175.3 ms`**）：重排 `frame.RecvPacket`/`frame.SendPacket` 字段（指针前置）以缩减大小分级与 GC 扫描区间；在 `pkg/protocol/codec` 中新增精确 2 KiB 无指针 `recvackSlabPool`（`51 × 40 B`）、分层单次分配 `DecodeFrameDetached`（`32/128/256/512/1024 B` 内联载荷）、栈复用 `DecodeSendackInto` 与无接口装箱的 `WriteSendPacket`/`WriteRecvackPacket`；在 `pkg/gateway/transport/gnet` 实现 `OwnedObservedWriter`（`WriteOwnedObserved`）并统一无闭包 `writeTCPOwned`，在 `pkg/gateway/core` 为可观测 `SENDACK` 复用 `EncodeOwned` 与池化 `pooledObservedWrite` 回调并在 `OwnsDecodedFrames()` 成立时通过 `submitOwnedSend` 直接接管帧所有权，同时在 `pkg/gateway/protocol/wkproto` 明文解码路径启用 `DecodeFrameDetached`；在 `pkg/client` 中以 `MaxInflight` 封顶写批记录数（消除 `MaxInflight == 1` 时无效 `BatchMaxWait` 等待）、在 `writerCancelGuard` 上新增 Unix `*net.TCPConn` 非阻塞 `RawConn` 写快路径（遇背压/过期/错误无缝回退标准截止与取消路径）、在 `writeBatchWithGuard` 栈上构造编码 `SendPacket`、为同步 `Client.Send` 池化带 `timerStopped`+`writerDone` 双栅栏保护的 `pendingEntry` 与 `done` 通道并内联低并发空闲表，以及在 `readerLoop` 接入 `DecodeSendackInto` 与 `DecodeFrameDetached`。

- Optimize 3-node `SEND` and `channel-append` hot-path allocations across lazy metadata scans and zero-copy `ViewIter`, cached goroutine `pprof.Labels`, pooled Slot batch worker dispatch, read-only channel metadata cache apply, value-type `sendtrace.RPCReference` / `AppendReservation` / `WriterAuthority`, stack `quorumFrontier`, and pooled owner-scoped replication timeout timers (100% pure safe Go, zero `unsafe`, unchanged wire/storage/quorum semantics; local Apple M4 3-node 500 QPS `BenchmarkThreeNodeChannelAppend500QPS` **`-3.3%` bytes** `17,512 -> 16,937 B/op` / **`-10.7%` allocs** `75 -> 67 allocs/op`; `BenchmarkThreeNodeMixedSendPath500QPS` **`-5.4%` bytes** `39,314 -> 37,196 B/op` / **`-5.5%` allocs** `346 -> 327 allocs/op`; `BenchmarkScanPrimaryEmptyTable` **`40 B / 3 allocs`**; `BenchmarkSelectForApplyHotCached` **`144 B / 3 allocs -> 0 B / 0 allocs`** and `-49.7%` ns; `BenchmarkAppendRPCReferenceValueFrom` **`32 B / 1 alloc -> 0 B / 0 allocs`** and `-72.1%` ns; `BenchmarkReserveAppendHandle` **`64 B / 2 allocs -> 0 B / 0 allocs`** and `-25.2%` ns; `BenchmarkOwnerTimeoutPoolAcquireCancel` **`-41.7%` bytes / `-40.0%` allocs / `-42.8%` ns** armed and **`-87.5%` bytes / `-80.0%` allocs** unarmed; `BenchmarkQuorumFrontier3` **`0 B / 0 allocs`**): lazily allocate `rows` in `pkg/db/meta` `scanPrimary`/`scanIndex`, route `scanPrimary`/`scanIndex` and `pkg/db/message` `ensureIdempotencyMembershipLoaded` through zero-copy `ViewIter`, and pack `pebbleIterOptions` bounds into one contiguous slice; pre-compute immutable `pprof.LabelSet` per fixed task in `pkg/goroutine`; pool `slotMetadataBatchDispatch` with pre-bound `workerFn` in `pkg/slot/proxy` `runSlotMetadataBatchWorkers`; add internal `getReadOnly`/`selectForApplyReadOnly` and linear-scan `cacheableAppendMeta` in `pkg/cluster/channels` while keeping public `ResolveAppendAuthority` cloned; store `sendtrace.RPCReference` by value on `internal/runtime/channelappend.Future`; pass `WriterAuthorityValue` by value in `pkg/db/message` & `pkg/channel/store`; add stack-value `ReserveAppendHandle`/`AppendReservation` in `pkg/channel/reactor` & `pkg/channel/service`; rewrite `quorumFrontier` with a stack `[8]uint64` buffer; and add `ownerTimeoutPool` (`pkg/channel/replication`, cleared on `Close()` for `testing/synctest` isolation) for `peerBatcher` and `runtimeLocalDurability`. / 深度优化三节点 `SEND` 与 `channel-append` 热路径内存分配，覆盖元数据空表惰性扫描与零拷贝 `ViewIter`、协程固定 `pprof.Labels` 缓存、Slot 批查工作协程派发池化、频道元数据缓存只读应用、值类型 `sendtrace.RPCReference`/`AppendReservation`/`WriterAuthority`、栈上 `quorumFrontier` 与副本超时计时器池化（全量纯安全 Go、零 `unsafe`、网络/存储/仲裁语义零变更；本地 Apple M4 三节点 500 QPS `BenchmarkThreeNodeChannelAppend500QPS` 字节降 **3.3%** `17,512 → 16,937 B/op`、分配降 **10.7%** `75 → 67 allocs/op`；`BenchmarkThreeNodeMixedSendPath500QPS` 字节降 **5.4%** `39,314 → 37,196 B/op`、分配降 **5.5%** `346 → 327 allocs/op`；`BenchmarkScanPrimaryEmptyTable` 降至 `40 B / 3 allocs`；`BenchmarkSelectForApplyHotCached` 降至 `0 B / 0 allocs` 且耗时 -49.7%；`BenchmarkAppendRPCReferenceValueFrom` 降至 `0 B / 0 allocs` 且耗时 -72.1%；`BenchmarkReserveAppendHandle` 降至 `0 B / 0 allocs` 且耗时 -25.2%；`BenchmarkOwnerTimeoutPoolAcquireCancel` 激活态字节 -41.7%/分配 -40.0%/耗时 -42.8%、未激活态字节 -87.5%/分配 -80.0%；`BenchmarkQuorumFrontier3` 降至 `0 B / 0 allocs`）：在 `pkg/db/meta` `scanPrimary`/`scanIndex` 中惰性分配结果切片并切换至零拷贝 `ViewIter`（同步接入 `pkg/db/message` `ensureIdempotencyMembershipLoaded` 并将 `pebbleIterOptions` 上下界合并为单块内存）；在 `pkg/goroutine` 中按固定任务预计算不可变 `pprof.LabelSet`；在 `pkg/slot/proxy` `runSlotMetadataBatchWorkers` 中池化预绑定 `workerFn` 的派发器；在 `pkg/cluster/channels` 中新增内部 `getReadOnly`/`selectForApplyReadOnly` 及小副本集线性 `cacheableAppendMeta`（保持公开 `ResolveAppendAuthority` 克隆隔离）；在 `internal/runtime/channelappend.Future` 中按值持有 `sendtrace.RPCReference`；在 `pkg/db/message` 与 `pkg/channel/store` 中按值传递 `WriterAuthorityValue`；在 `pkg/channel/reactor` 与 `pkg/channel/service` 中新增零分配值句柄 `ReserveAppendHandle`/`AppendReservation`；用栈数组重写 `quorumFrontier`；并在 `pkg/channel/replication` 中为 `peerBatcher` 与 `runtimeLocalDurability` 新增在 `Close()` 清理的 `ownerTimeoutPool`（完整保持 `testing/synctest` 隔离）。

- Optimize 3-node `channel-append` and `SEND` write-path allocations across direct quorum reactor flushing, key-batched message DB appends, conn-scoped refcounted RPC `CompletionPool`, runtime-scoped refcounted Multi-Raft `readBarrierBatch` pooling, owned pooled `ChannelAppend` RPC framing/decoding, and pooled permission-batch scratch reuse (100% pure safe Go, zero `unsafe`, unchanged wire/storage/quorum semantics; local Apple M4 3-node 500 QPS `BenchmarkThreeNodeChannelAppend500QPS` **`-10.5%` bytes** `19,428 -> 17,396 B/op` / **`-17.8%` allocs** `90 -> 74 allocs/op`; `BenchmarkThreeNodeMixedSendPath500QPS` **`-17.3%` bytes** `47,463 -> 39,263 B/op` / **`-9.9%` allocs** `384 -> 346 allocs/op`; `BenchmarkReactorQuorumPopProposalAndFlush` **`-30.2%` bytes** / `17 -> 11 allocs`; `BenchmarkStoreAppendBatchByKeyVsForChannel` **`-39.5%` bytes** / `6 -> 3 allocs`; `BenchmarkPooledCompletionRoundTrip` **`352 B / 2 allocs -> 0 B / 0 allocs`** / `-27.2%` ns; `BenchmarkRuntimeReadBarriersMultiSlot` **`-80.3%` bytes**; `BenchmarkReadSendPermissionMetadataBatchInto` **`-17.4%` bytes** / `-6.8%` ns): eliminate the wasted `popBatch`+`restoreFront` round-trip in `pkg/channel/reactor` when `QuorumLog != nil` via embedded `appendInflightBuf`/`appendInflightReq` and stack `[1]AppendBatchWaiter`, route `ExchangeServer` through `SyncInto` with pooled `mutationResults`, and add `Engine.StoreAppendBatchByKeyInto` (`pkg/db/message`) wired into `MessageDBFactory.AppendLeaderBatchInto` to skip per-item `&ChannelStore`/`&ChannelLog` leases; add a conn-scoped atomic-refcounted `CompletionPool` (`pkg/transport/internal/rpc`, `pkg/transport/internal/conn`) cleared in `Conn.shutdown` (preserving `testing/synctest` isolation) with buffered cap-1 `done` channel reuse; add a runtime-scoped multi-owner refcounted `readBarrierBatch` pool (`4/16/64` buckets, cleared in `Runtime.Close()`) in `pkg/slot/multiraft`; route `ChannelAppend` RPC forwarding and responses (`internal/access/node`, `internal/app/wiring.go`) through pooled `transport.AcquireRPCRequestBuffer`, `CallRPCOwnedBuffer`, `clusternet.OwnedHandler`, single-arena string decoding, and pooled `channelAppendExecScratch` (dropping redundant `Command.Clone()`); and add `ReadSendPermissionMetadataBatchInto`/`ReadPermissionsBatchInto` (`pkg/slot/proxy`, `pkg/cluster`, `internal/infra/cluster`, `internal/usecase/message`) with pooled `permissionFactsScratch` and `permissionBatchScratch`. / 深度优化三节点 `channel-append` 与 `SEND` 写路径内存分配，覆盖 Reactor 直通仲裁刷盘、按频道键批量落库、连接级引用计数 RPC `CompletionPool`、运行时级引用计数 Multi-Raft `readBarrierBatch` 池、零拷贝池化 `ChannelAppend` RPC 编解码与权限批查暂存复用（全量纯安全 Go、零 `unsafe`、网络/存储/仲裁语义零变更；本地 Apple M4 三节点 500 QPS `BenchmarkThreeNodeChannelAppend500QPS` 字节降 **10.5%** `19,428 → 17,396 B/op`、分配降 **17.8%** `90 → 74 allocs/op`；`BenchmarkThreeNodeMixedSendPath500QPS` 字节降 **17.3%** `47,463 → 39,263 B/op`、分配降 **9.9%** `384 → 346 allocs/op`；`BenchmarkReactorQuorumPopProposalAndFlush` 字节 -30.2%/`17 → 11 allocs`；`BenchmarkStoreAppendBatchByKeyVsForChannel` 字节 -39.5%/`6 → 3 allocs`；`BenchmarkPooledCompletionRoundTrip` 降至 `0 B / 0 allocs` 且耗时 -27.2%；`BenchmarkRuntimeReadBarriersMultiSlot` 字节 -80.3%；`BenchmarkReadSendPermissionMetadataBatchInto` 字节 -17.4%/耗时 -6.8%）：在 `pkg/channel/reactor` 中针对 `QuorumLog != nil` 路径通过内联 `appendInflightBuf`/`appendInflightReq` 与栈上单等待者切片消除冗余 `popBatch`+`restoreFront` 往返，在 `ExchangeServer` 复用 `mutationResults` 调用 `SyncInto`，并在 `pkg/db/message` 新增 `Engine.StoreAppendBatchByKeyInto` 接入 `MessageDBFactory.AppendLeaderBatchInto` 免去逐条 `&ChannelStore`/`&ChannelLog` 租约分配；在 `pkg/transport/internal/rpc` 与 `pkg/transport/internal/conn` 中新增在 `Conn.shutdown` 清理的原子引用计数 `CompletionPool`（保持 `testing/synctest` 隔离并复用容量 1 `done` 通道）；在 `pkg/slot/multiraft` 中新增运行时级多所有者引用计数 `readBarrierBatch` 分桶池（`4/16/64`，在 `Runtime.Close()` 清理）；在 `internal/access/node` 与 `internal/app/wiring.go` 中将 `ChannelAppend` RPC 收发贯通 `transport.AcquireRPCRequestBuffer`、`CallRPCOwnedBuffer`、`clusternet.OwnedHandler`、单 Arena 字符串解码与池化执行暂存并移除冗余 `Command.Clone()`；在 `pkg/slot/proxy`、`pkg/cluster`、`internal/infra/cluster` 与 `internal/usecase/message` 中新增 `ReadSendPermissionMetadataBatchInto`/`ReadPermissionsBatchInto` 并池化 `permissionFactsScratch` 与 `permissionBatchScratch`。

- Optimize 3-node `channel-append` and `SEND` write-path allocations across structured message DB append, RPC execution contexts, quorum durability rounds, Multi-Raft save/read-barrier coordination, single-waiter append proposals, and channel-append slice recycling (100% pure safe Go, zero `unsafe`, unchanged wire/storage/quorum semantics; local Apple M4 3-node 500 QPS `BenchmarkThreeNodeChannelAppend500QPS` **`-27.0%` bytes** `26,688 -> 19,473 B/op` / **`-16.7%` allocs** `108 -> 90 allocs/op`; `BenchmarkThreeNodeMixedSendPath500QPS` **`-17.4%` bytes** `57,304 -> 47,331 B/op` / **`-7.5%` allocs** `415 -> 384 allocs/op`; `BenchmarkAppendLeaderBatchIntoNative` **`-49.2%` bytes** / `9 -> 5 allocs`; `BenchmarkServiceExecContextUnarmedAndArmed/unarmed` **`176 -> 64 B`** `-63.6%` bytes / `-16.9%` ns; `BenchmarkQuorumLogSubmitCommitAndRound` **`-23.6%` bytes** / `23 -> 18 allocs`; `BenchmarkAcquireReleaseSaveAndReadBarrierRequest/acquire_release_save` **`16 B / 1 alloc -> 0 B / 0 allocs`**; `BenchmarkProposeAppendBatchSingleWaiterCompact` **`7 -> 3 allocs`** / `-14.8%` ns; `BenchmarkChannelStateEnqueueAndComplete` **`1,120 B / 2 allocs -> 0 B / 0 allocs`** / `-62.2%` ns): add structured `AppendMessageRecord` / `AppendBatchItem.Messages` + `StoreAppendBatchInto` in `pkg/db/message` and route native `MessageDBFactory.AppendLeaderBatchInto` batches directly without binary payload round-tripping while pooling scratch slices, unrolling FNV-1a `hashPayload`, and reusing one key scratch buffer in `readMQTTActivationEvidence`; split armed-only cancellation state out of `serviceExecContext` into lazy `serviceExecArmed` (`pkg/transport/internal/rpc`) shrinking unarmed contexts to 64 bytes with Dekker termination ordering preserved; store `*durableProposal` + `*durableRound` in `localDurabilityItem` (`pkg/channel/replication`), pool refcounted `durableRound` instances, embed `pendingBuf` on `quorumChannel`, eliminate `SubmitCommit` closures, and use `withBoundedTimeout` in `pkg/cluster/node_mqtt_source.go`; return `(bool, error)` from `multiraft.slot.acquireSave` paired with `releaseSave()`, add runtime-scoped refcounted `readBarrierFree` pooling cleared on `Runtime.Close()` (preserving `testing/synctest` isolation), coalesce single-waiter allocations in `pkg/channel/machine.ProposeAppendBatch`, and recycle `pendingSpare` + pooled `appendCompletionBuf` slices in `internal/runtime/channelappend`. / 深度优化三节点 `channel-append` 与 `SEND` 写路径内存分配，覆盖结构化消息库写入、RPC 执行上下文、仲裁持久化轮次、Multi-Raft 保存许可/读屏障协调、单等待者提案合并及 `channelappend` 切片复用（全量纯安全 Go、零 `unsafe`、网络/存储/仲裁语义零变更；本地 Apple M4 三节点 500 QPS `BenchmarkThreeNodeChannelAppend500QPS` 字节降 **27.0%** `26,688 → 19,473 B/op`、分配降 **16.7%** `108 → 90 allocs/op`；`BenchmarkThreeNodeMixedSendPath500QPS` 字节降 **17.4%** `57,304 → 47,331 B/op`、分配降 **7.5%** `415 → 384 allocs/op`；`BenchmarkAppendLeaderBatchIntoNative` 字节 -49.2%/`9 → 5 allocs`；`BenchmarkServiceExecContextUnarmedAndArmed/unarmed` `176 → 64 B`（字节 -63.6%/耗时 -16.9%）；`BenchmarkQuorumLogSubmitCommitAndRound` 字节 -23.6%/`23 → 18 allocs`；`BenchmarkAcquireReleaseSaveAndReadBarrierRequest/acquire_release_save` 降至 `0 B / 0 allocs`；`BenchmarkProposeAppendBatchSingleWaiterCompact` `7 → 3 allocs`/耗时 -14.8%；`BenchmarkChannelStateEnqueueAndComplete` 降至 `0 B / 0 allocs`/耗时 -62.2%）：在 `pkg/db/message` 中新增结构化 `AppendMessageRecord`/`AppendBatchItem.Messages` 与 `StoreAppendBatchInto`，使 `pkg/channel/store` `AppendLeaderBatchInto` 原生写入免去二进制载荷编解码往返，并池化批量暂存切片、展开 FNV-1a `hashPayload` 及在 `readMQTTActivationEvidence` 中复用单份 key 缓冲；在 `pkg/transport/internal/rpc` 中将 `serviceExecContext` 仅激活态字段拆入延迟分配的 `serviceExecArmed`（未激活上下文缩至 64 字节并完整保持 Dekker 终止顺序）；在 `pkg/channel/replication` 中将 `localDurabilityItem` 改为持有 `*durableProposal` 与 `*durableRound`、池化带精确引用计数的 `durableRound`、在 `quorumChannel` 内联 `pendingBuf` 消除 `SubmitCommit` 闭包，并在 `pkg/cluster/node_mqtt_source.go` 使用 `withBoundedTimeout`；在 `pkg/slot/multiraft` 中将 `acquireSave` 改为返回 `(bool, error)` 配合 `releaseSave()` 消除许可闭包、新增在 `Runtime.Close()` 清理的运行时级引用计数 `readBarrierFree` 池（保持 `testing/synctest` 气泡隔离），在 `pkg/channel/machine` 合并单等待者提案 5 项分配为单次结构体分配，并在 `internal/runtime/channelappend` 中复用 `pendingSpare` 与池化 `appendCompletionBuf` 切片。

- Optimize 3-node `SEND` and `channel-append` write-path, durable commit, send-permission decode, and Slot Raft heartbeat allocations (100% pure safe Go, zero `unsafe`, unchanged wire/storage/quorum semantics; local 3-node 500 QPS `BenchmarkThreeNodeChannelAppend500QPS` **`-21.2%` allocs** `137 -> 108 allocs/op` / **`-13.5%` bytes** `31,005 -> 26,827 B/op`; `BenchmarkThreeNodeMixedSendPath500QPS` **`-10.4%` allocs** `463 -> 415 allocs/op` / **`-12.0%` bytes** `64,866 -> 57,082 B/op`; `BenchmarkBatchingDurabilityDispatcherDurableRound` **`22 -> 13 allocs/op`** / `-20.7%` bytes / `-7.6%` ns; `BenchmarkCoordinatorSubmitWithOutcomePooledPending` **`5 -> 2 allocs/op`** / `-52.7%` bytes; `BenchmarkStoreAppendBatchSingleAndMultiChannel` single-channel **`13 -> 5 allocs/op`** / `-59.7%` bytes and 4-channel **`36 -> 17 allocs/op`** / `-73.5%` bytes; `BenchmarkSlotRaftBatchHandlerHandleRPCHeartbeats` **`32 B / 1 alloc -> 0 B / 0 allocs`** / `-12.6%` ns; `BenchmarkAppendQueuePopProposalRestoreFront` **`4 -> 2 allocs/op`** / `-57.1%` bytes / `-41.2%` ns): pass `*durableProposal` through pooled `replicaFinishCallback` (`proposalPtrDurabilityDispatcher`) in `pkg/channel/replication`, cache `peerTargetQueue` drain closures and `peerCallbackEnvelope.runFn`, and replace GC-evicted `peerDrainScratchPool` with an instance-scoped bounded free-list cleared on drain shutdown; pool two-owner refcounted `pendingRequestState` + `done` channel in `pkg/db/internal/commit`, pool `commitOwnership` (with cached `buildFn`/`publishFn`/`finalizeFn` closures) and finalize-owned `singleExactAppendBuf`/`appendBatchSlab` in `pkg/db/message`, and stack-allocate small `[]channel.Record` headers in `pkg/channel/store` `AppendLeaderBatchInto`; pool send-permission request/reply decode slices (`decodeSendPermissionRequestJSONInto`/`decodeSendPermissionReplyJSONInto`), reuse `sendPermRouteScratch.results` for callback callers in `readSendPermissionMetadataProgress`, inline `sendPermissionCohort.inlineMembers`/`sendPermissionCohortMember.inlineReads` in `pkg/slot/proxy`, and stack-allocate small `proxyReads` in `internal/infra/cluster`; add `multiraft.Runtime.StepBatchBorrowed` paired with `decodeSlotRaftBatchBorrowedInto` in `pkg/cluster` so inline heartbeat `Context` slices borrow the wire frame without heap cloning (cloning on any queued, traced, or non-owning fallback); eliminate redundant `cloneMeta` passes in `pkg/cluster/channels` `applySerializedMeta`; and reuse `q.pending` capacity in place in `pkg/channel/reactor` `appendQueue.restoreFront`. / 深度优化三节点 `SEND`、`channel-append` 持久化提交、发送权限编解码与 Slot Raft 心跳路径内存分配（全量纯安全 Go、零 `unsafe`、网络/存储/仲裁语义零变更；本地三节点 500 QPS `BenchmarkThreeNodeChannelAppend500QPS` 分配降 **21.2%** `137 → 108 allocs/op`、字节降 **13.5%** `31,005 → 26,827 B/op`；`BenchmarkThreeNodeMixedSendPath500QPS` 分配降 **10.4%** `463 → 415 allocs/op`、字节降 **12.0%** `64,866 → 57,082 B/op`；`BenchmarkBatchingDurabilityDispatcherDurableRound` 分配 `22 → 13`/字节 -20.7%/耗时 -7.6%；`BenchmarkCoordinatorSubmitWithOutcomePooledPending` 分配 `5 → 2`/字节 -52.7%；`BenchmarkStoreAppendBatchSingleAndMultiChannel` 单频道 `13 → 5 allocs`（字节 -59.7%）、四频道 `36 → 17 allocs`（字节 -73.5%）；`BenchmarkSlotRaftBatchHandlerHandleRPCHeartbeats` 降至 `0 B / 0 allocs`（耗时 -12.6%）；`BenchmarkAppendQueuePopProposalRestoreFront` 分配 `4 → 2`/字节 -57.1%/耗时 -41.2%）：在 `pkg/channel/replication` 中通过 `proposalPtrDurabilityDispatcher` 与池化 `replicaFinishCallback` 传递 `*durableProposal` 消除值拷贝与闭包分配，缓存 `peerTargetQueue` 排水闭包与 `peerCallbackEnvelope.runFn`，并将 `peerDrainScratch` 升级为受关闭生命周期清理的实例级有界复用池；在 `pkg/db/internal/commit` 中以双所有权原子引用计数池化 `pendingRequestState` 与 `done` 通道，在 `pkg/db/message` 中池化 `commitOwnership`（缓存 `buildFn`/`publishFn`/`finalizeFn` 闭包）并将 `singleExactAppendBuf`/`appendBatchSlab` 生命周期绑定至 `finalize()`，在 `pkg/channel/store` `AppendLeaderBatchInto` 中对小批量记录头使用栈上数组；在 `pkg/slot/proxy` 中新增池化请求/响应解码切片复用（`decodeSendPermissionRequestJSONInto`/`decodeSendPermissionReplyJSONInto`）、为回调调用方复用 `sendPermRouteScratch.results`、为 `sendPermissionCohort`/`sendPermissionCohortMember` 增加内联数组并在 `internal/infra/cluster` 对小批量 `proxyReads` 栈分配；在 `pkg/slot/multiraft` 与 `pkg/cluster` 中新增 `StepBatchBorrowed` 配合 `decodeSlotRaftBatchBorrowedInto`，在同步内联心跳路径直接零拷贝借用帧内 `Context`（排队、追踪或非自有传输回退时自动克隆）；在 `pkg/cluster/channels` 中消除 `applySerializedMeta` 冗余 `cloneMeta` 拷贝；并在 `pkg/channel/reactor` `appendQueue.restoreFront` 中就地复用 `q.pending` 容量。

- Optimize high-concurrency 3-node `SEND`, `channel-append`, and real TCP `SEND`/`RECVACK` allocations across transport execution contexts, send-permission RPC ownership, Controller Raft stepping, Channel append state/worker/quorum rounds, and TCP client write/pending timers (100% pure safe Go, zero `unsafe`, unchanged wire/storage/quorum semantics; local 3-node 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` **`-10.1%` allocs** `514 -> 462 allocs/op` / **`-7.5%` bytes** `70,010 -> 64,729 B/op`; `BenchmarkThreeNodeChannelAppend500QPS` **`-12.7%` allocs** `157 -> 137 allocs/op` / **`-4.5%` bytes** `32,421 -> 30,959 B/op`; `BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` `262 -> 257 allocs/op`; `BenchmarkTrackInboundRequestBudgetWithServiceDone` **`17 -> 5 allocs/op`** / `-56.3%` bytes / `-20.5%` ns; `BenchmarkServiceHandleWithDoneDetachedTimeout` **`7 -> 2 allocs/op`** / `-41.9%` bytes / `-31.0%` ns; `BenchmarkProposeAppendBatchSingleWaiter` **`15 -> 10 allocs/op`** / `-22.5%` ns; `BenchmarkRunDeferredQuorumCommit` **`4 -> 2 allocs/op`**; `BenchmarkClientInterleavedSendAndRecvAckGuard` **`13 -> 10 allocs/op`** / `-17.3%` ns; `BenchmarkPendingTrackerAddResolve` **`5 -> 3 allocs/op`** / `-23.1%` bytes): add zero-allocation `ExecCancellationOwner` parent hooks on `inboundQueueContext`/`budgetedInboundContext`, sharded intrusive `Service` lifecycle cancellation lists, and `Conn`/`Service`-scoped bounded timer reuse (`testing/synctest`-safe) in `pkg/transport/internal/{rpc,conn}`; wire `RPCNodeSendPermissions` (`pkg/slot/proxy`) to end-to-end pooled `AcquireRPCRequestBuffer`/`callSlotRPCServiceOwnedBuffer` and `handleSendPermissionRPCOwned` (`AcquireRPCResponseBuffer`/`TryFinalize`) in both `New` and `NewChannelMetadataStore`, plus zero-closure permit admission (`acquireSendPermissionEnvelopePermit`/`releaseSendPermissionEnvelope`); expose `TryStep` on `pkg/cluster/control.Runtime` to unlock `stepWithTimeout`'s non-blocking fast path and switch `checkPresenceFence`/`ListPersonDirectoryTaskPage` in `pkg/cluster` to zero-clone `RouteAuthorityHashSlot`; eliminate redundant waiter/map/reply-order allocations in `pkg/channel/machine.ProposeAppendBatch`/`completeAppendWaiters`/`removePendingAppendOrder`, coalesce `deferredQuorumCommit` state+result in `pkg/channel/worker`, and remove `cloneAuthority` + `durableProgress.sink` closure + per-round hedge timer allocations (via dispatcher-scoped bounded `hedgeTimer` reuse and `slices.Equal`) in `pkg/channel/replication`; and keep `writerCancelGuard` sticky for long-lived non-deadline `RECVACK` contexts across interleaved deadline-bearing `SEND` writes while caching `releaseInflightFn` and reusing tracker-scoped bounded ACK timers in `pkg/client`. / 深度优化三节点高并发 `SEND`、`channel-append` 与真实 TCP `SEND`/`RECVACK` 路径内存分配（全量纯安全 Go、零 `unsafe`、网络/存储/仲裁语义零变更；本地三节点 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` 分配降 **10.1%** `514 → 462 allocs/op`、字节降 **7.5%** `70,010 → 64,729 B/op`；`BenchmarkThreeNodeChannelAppend500QPS` 分配降 **12.7%** `157 → 137 allocs/op`、字节降 **4.5%** `32,421 → 30,959 B/op`；`BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` 降至 `257 allocs/op`；`BenchmarkTrackInboundRequestBudgetWithServiceDone` 分配 `17 → 5`/字节 -56.3%/耗时 -20.5%；`BenchmarkServiceHandleWithDoneDetachedTimeout` 分配 `7 → 2`/字节 -41.9%/耗时 -31.0%；`BenchmarkProposeAppendBatchSingleWaiter` 分配 `15 → 10`/耗时 -22.5%；`BenchmarkRunDeferredQuorumCommit` 分配 `4 → 2`；`BenchmarkClientInterleavedSendAndRecvAckGuard` 分配 `13 → 10`/耗时 -17.3%；`BenchmarkPendingTrackerAddResolve` 分配 `5 → 3`/字节 -23.1%）：在 `pkg/transport/internal/{rpc,conn}` 中为 `inboundQueueContext`/`budgetedInboundContext` 新增零分配 `ExecCancellationOwner` 父取消钩子、为 `Service` 引入分片侵入式生命周期取消链表及 `Conn`/`Service` 实例级有界计时器复用（兼容 `testing/synctest`）；在 `pkg/slot/proxy` 中将 `RPCNodeSendPermissions` 贯通端到端池化 `AcquireRPCRequestBuffer`/`callSlotRPCServiceOwnedBuffer` 与服务端 `handleSendPermissionRPCOwned`（在 `New` 与 `NewChannelMetadataStore` 同步注册），并消除 `acquireSendPermissionEnvelopePermit` 热路径释放闭包；在 `pkg/cluster/control.Runtime` 透传 `TryStep` 解锁 `stepWithTimeout` 非阻塞快路径，并将 `pkg/cluster` 的 `checkPresenceFence`/`ListPersonDirectoryTaskPage` 切换至免切片拷贝的 `RouteAuthorityHashSlot`；在 `pkg/channel/machine` 消除 `ProposeAppendBatch`/`completeAppendWaiters`/`removePendingAppendOrder` 冗余切片与堆 map 分配，在 `pkg/channel/worker` 合并 `deferredQuorumCommit` 单次分配，在 `pkg/channel/replication` 消除 `SubmitCommit` 的 `cloneAuthority` 与 `durableProgress.sink` 闭包并以调度器实例级有界 `hedgeTimer` 复用及 `slices.Equal` 替代逐轮计时器分配；同时在 `pkg/client` 中保持长生命周期无超时 `RECVACK` 取消守卫不被交错带超时 `SEND` 驱逐，并缓存 `releaseInflightFn` 与复用连接级有界 ACK 计时器。

- Optimize 3-node `SEND` and `channel-append` write-path allocations across quorum RPC transport, proposal sealing/verification, local durability batching, `BoundedBatchPool`, and channel-append preparation (100% pure safe Go, zero `unsafe`, unchanged wire/storage/quorum semantics; local 3-node 500 QPS `BenchmarkThreeNodeChannelAppend500QPS` **`-27.5%` bytes** `47,642 -> 34,517 B/op` / **`-10.2%` allocs** `186 -> 167 allocs/op`; local 3-node 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` **`-14.5%` bytes** `84,022 -> 71,799 B/op` / **`-3.7%` allocs** `537 -> 517 allocs/op`; `BenchmarkQuorumPeerLinkExchangeOwned4` `-84.3%` bytes; `BenchmarkValidMutationSingleRecord` `160 B / 1 alloc -> 0 B / 0 allocs` and `-22.3%` ns; `BenchmarkRuntimeLocalDurabilityRunBatch4` `-90.1%` bytes / `-18.1%` ns; `BenchmarkBoundedBatchPoolSingleItemDispatch` `40 B / 2 allocs -> 8 B / 1 alloc`; `BenchmarkPrepareBatchDualCancel4` `9 -> 1 alloc`): add `EstimateExchangeBatchResultSize`/`AppendExchangeBatchResult` in `pkg/channel/replication/codec.go` and wire `QuorumPeerLink.ExchangeInto` + `RegisterQuorumExchangeHandlerOn` in `pkg/cluster/channels/quorum_transport.go` to end-to-end pooled `transport.AcquireRPCRequestBuffer`, `CallOwnedBufferWithOwnedResponse`, and `clusternet.OwnedHandler` (`AcquireRPCResponseBuffer`/`TryFinalize`); add zero-alloc `SealProposalManifestTail` in `pkg/quorumlog` & `pkg/channel`, store `tailIdentity` on `durableProposal` to eliminate duplicate SHA-256 hashing and `[]EntryIdentity` allocations in `finishCommit`, and switch `validMutation`/`sameProposalContent` to `ch.VerifyProposalManifest`; pool bounded `localDurabilityScratch`, `storeSyncScratch`, and idle `peerTargetQueue` instances (keeping `len(b.targets) == 0` when idle) across `pkg/channel/replication`, and add `MessageDBFactory.AppendLeaderBatchInto` with non-pooled immutable multi-channel record/payload slabs in `pkg/channel/store`; collect directly into `boundedBatchPoolBatch[T]{firstEnqueuedAt, items}` in `pkg/workqueue/bounded_batch_pool.go` to eliminate the double `[]boundedBatchPoolTask[T]` → `[]T` allocation while preserving handler slice ownership; pool unobserved `dualCancelContext` instances via `acquireItemContext`/`releaseItemContext` in `internal/runtime/channelappend` (eliminating `dual.cancel` method-value closures); and transfer `loading.futures` directly in `pkg/channel/reactor` `completeApplyMetaStoreLoad`. / 深度优化三节点 `SEND` 与 `channel-append` 高并发写路径内存分配（全量纯安全 Go、零 `unsafe`、协议/存储/仲裁语义零变更；本地三节点 500 QPS `BenchmarkThreeNodeChannelAppend500QPS` 字节降 **27.5%** `47,642 → 34,517 B/op`、分配降 **10.2%** `186 → 167 allocs/op`；本地三节点 500 QPS `BenchmarkThreeNodeMixedSendPath500QPS` 字节降 **14.5%** `84,022 → 71,799 B/op`、分配降 **3.7%** `537 → 517 allocs/op`；`BenchmarkQuorumPeerLinkExchangeOwned4` 字节 -84.3%；`BenchmarkValidMutationSingleRecord` 降至 `0 B / 0 allocs` 且耗时 -22.3%；`BenchmarkRuntimeLocalDurabilityRunBatch4` 字节 -90.1%/耗时 -18.1%；`BenchmarkBoundedBatchPoolSingleItemDispatch` `40 B / 2 allocs → 8 B / 1 alloc`；`BenchmarkPrepareBatchDualCancel4` `9 → 1 alloc`）：在 `pkg/channel/replication/codec.go` 中新增 `EstimateExchangeBatchResultSize`/`AppendExchangeBatchResult`，并将 `pkg/cluster/channels/quorum_transport.go` 的 `QuorumPeerLink.ExchangeInto` 与 `RegisterQuorumExchangeHandlerOn` 贯通端到端池化 `AcquireRPCRequestBuffer`、`CallOwnedBufferWithOwnedResponse` 与 `clusternet.OwnedHandler`（`AcquireRPCResponseBuffer`/`TryFinalize`）；在 `pkg/quorumlog` 与 `pkg/channel` 中新增零分配 `SealProposalManifestTail`，在 `durableProposal` 上缓存 `tailIdentity` 以消除 `finishCommit` 二次 SHA-256 哈希与 `[]EntryIdentity` 分配，并将 `validMutation`/`sameProposalContent` 切换至 `ch.VerifyProposalManifest`；在 `pkg/channel/replication` 中池化有界 `localDurabilityScratch`、`storeSyncScratch` 与空闲 `peerTargetQueue`（空闲时保持 `len(b.targets) == 0`），并在 `pkg/channel/store` 中新增 `AppendLeaderBatchInto` 与多频道不可变记录/载荷连续块编码；在 `pkg/workqueue/bounded_batch_pool.go` 中直接收集为 `boundedBatchPoolBatch[T]{firstEnqueuedAt, items}` 以消除 `[]boundedBatchPoolTask[T] → []T` 双重切片拷贝并完整保留调用方切片所有权；在 `internal/runtime/channelappend` 中通过 `acquireItemContext`/`releaseItemContext` 池化未观测 `Done()` 的 `dualCancelContext` 并消除 `dual.cancel` 方法值闭包；并在 `pkg/channel/reactor` `completeApplyMetaStoreLoad` 中直接移交 `loading.futures` 消除冗余拷贝。

- Optimize Multi-Raft heartbeat context cloning, `WKSRB1` slot Raft batch transport/decode, Controller `raftstore` copy-on-write read views, `ClusterState` checksum encoding, and Controller FSM health-report / idle-tick cloning (pure safe Go with zero `unsafe` and unchanged wire/storage/Raft semantics: `BenchmarkWrapMessagesHeartbeatBatch8/owning_transport` `128 B / 8 allocs -> 0 B / 0 allocs`; `BenchmarkNetworkSlotTransportSendHeartbeats3Node` `320 B / 2 allocs -> 0 B / 0 allocs`; `BenchmarkDecodeSlotRaftBatchHeartbeats8` `128 B / 8 allocs -> 96 B / 1 alloc` and `-11.8%` ns; `BenchmarkRaftStorePublishReadViewAndLookup4096/publishReadViewLocked_tail_append` `988 KB / 81.3µs -> 582 B / 77.1ns`, `Term_last_of_4096` `810×` faster, `Entries_tail_1_of_4096` `979×` faster; `BenchmarkClusterStateChecksum256Presence` `57.9 KB / 5 allocs -> 73 B / 2 allocs`; `BenchmarkControllerApplyBatchHealthCheckpointMode256Presence/ApplyBatchNoFinalState` `99.1 KB / 27 allocs -> 1.56 KB / 9 allocs`; `BenchmarkControlTickIdle256Presence` `37.9 KB / 18 allocs / 3.24µs -> 0 B / 0 allocs / 8.8ns`): honor `transportOwnsReadyMessagePayloads(transport)` in `pkg/slot/multiraft` `processReadyWithBatch` and skip `Context` heap cloning for `MsgHeartbeat`/`MsgHeartbeatResp` when `clonePayloads` is false; add `clusternet.SendOwnedBuffer` and pooled `encodeSlotRaftBatchFilteredOwned` (`transport.AcquireRPCRequestBuffer`) in `pkg/cluster`, paired with a scalar+`Context` fast wire decoder (`unmarshalSlotRaftMessageFast`, packing batch contexts into one immutable 3-index `[:n:n]` slab and falling back to `raftpb.Message.Unmarshal` for entries/snapshots/responses/unknown fields); publish capacity-bounded copy-on-write entry views and reuse unchanged `ConfState` in `pkg/controller/raft/raftstore` (detaching on conflict truncation, snapshot install, or compaction) with O(1)/O(log N) `Term`/`Entries` lookup; stream `pkg/controller/state.Checksum` directly into a pooled `json.Encoder` + CRC32C writer (zero JSON output copy, skipping redundant `Clone`/`Normalize` in `Encode` when already normalized); and add `fsm.StateMachine.Metadata()`, `ApplyBatchNoFinalState` (wired in `apply_scheduler.go`), and a health-report-only shallow-copy fast path (`applyReportNodeHealthFast`) so idle `controlTick` and node health reports avoid cloning the full 256-hash-slot `PresenceState`. / 优化 Multi-Raft 心跳 `Context` 克隆、`WKSRB1` Slot Raft 批传输编解码、Controller `raftstore` 写时复制读视图、`ClusterState` 校验和计算以及 Controller FSM 健康上报与空闲 `controlTick` 克隆（全量纯安全 Go、零 `unsafe`、网络/存储/Raft 语义零变更：`BenchmarkWrapMessagesHeartbeatBatch8/owning_transport` 由 `128 B / 8 allocs` 降至 `0 B / 0 allocs`；`BenchmarkNetworkSlotTransportSendHeartbeats3Node` 由 `320 B / 2 allocs` 降至 `0 B / 0 allocs`；`BenchmarkDecodeSlotRaftBatchHeartbeats8` 由 `128 B / 8 allocs` 降至 `96 B / 1 alloc` 且耗时 -11.8%；`BenchmarkRaftStorePublishReadViewAndLookup4096/publishReadViewLocked_tail_append` 由 `988 KB / 81.3µs` 降至 `582 B / 77.1ns`，`Term_last_of_4096` 提速 810 倍、`Entries_tail_1_of_4096` 提速 979 倍；`BenchmarkClusterStateChecksum256Presence` 由 `57.9 KB / 5 allocs` 降至 `73 B / 2 allocs`；`BenchmarkControllerApplyBatchHealthCheckpointMode256Presence/ApplyBatchNoFinalState` 由 `99.1 KB / 27 allocs` 降至 `1.56 KB / 9 allocs`；`BenchmarkControlTickIdle256Presence` 由 `37.9 KB / 18 allocs / 3.24µs` 降至 `0 B / 0 allocs / 8.8ns`）：在 `pkg/slot/multiraft` 的 `processReadyWithBatch` 中遵循 `transportOwnsReadyMessagePayloads(transport)` 并在 `clonePayloads=false` 时对 `MsgHeartbeat`/`MsgHeartbeatResp` 免拷贝 `Context`；在 `pkg/cluster` 中新增 `clusternet.SendOwnedBuffer` 与基于 `transport.AcquireRPCRequestBuffer` 池化的 `encodeSlotRaftBatchFilteredOwned`，配合标量与 `Context` 快速 protobuf 解码器（`unmarshalSlotRaftMessageFast`，批内 `Context` 打包进单个带三索引 `[:n:n]` 隔离的不可变内存块，含条目/快照/响应/未知字段自动回退 `raftpb.Message.Unmarshal`）；在 `pkg/controller/raft/raftstore` 中将 `storageReadView` 升级为容量封顶的写时复制（COW）切片视图并复用未变更的 `ConfState`（冲突截断、快照安装与压缩时自动脱离拷贝），同时为 `Term`/`Entries` 引入 O(1)/O(log N) 查找；在 `pkg/controller/state.Checksum` 中以池化 `json.Encoder` 流式直算 CRC32C 消除整份 JSON 拷贝（并在 `Encode` 已规范化时跳过重复克隆）；并新增 `fsm.StateMachine.Metadata()`、`ApplyBatchNoFinalState`（接入 `apply_scheduler.go`）及纯健康上报浅拷贝快路径（`applyReportNodeHealthFast`），使空闲 `controlTick` 与节点健康上报不再整份深拷贝 256 HashSlot 的 `PresenceState`。

- Optimize multi-node `pkg/slot/proxy` and cluster read-path RPC buffer/slice pooling, runtime-metadata/message-update codec allocations, and `readpool.WithContext` overhead (cutting local 3-node `/conversation/sync` `pg=100` total allocations by `-29.3%` / `-236 KB/req` / `-226 allocs/req` / `+8.1%` rps and `/conversation/list` `pg=100` by `-25.8%` / `-81 KB/req` on top of PR #1225; `BenchmarkDecodeNodeRuntimeMetaBatchRPCResponse80/WithHintsLeased` `-97.9%` bytes / `83 -> 1 alloc` / `-34.9%` ns; `BenchmarkDecodeNodeMessageUpdateRPC60/DecodeRespWithHintsLeased` `-93.8%` bytes / `7 -> 1 alloc` / `2.24×` faster; `BenchmarkDecodeNodeMessageUpdateRPC60/DecodeReqLeased` `-87.5%` bytes / `9 -> 2 allocs` / `-22.6%` ns; `BenchmarkValidateMembershipBatchRows200` `6.4×` faster at `0 B / 0 allocs`; `BenchmarkWithContextRelease` `-28.3%` ns / `2 -> 1 alloc`): wire the four owned server response handlers (`handleMembershipRPCOwned`, `handleNodeMessageUpdateReadRPCOwned`, `handleNodePermissionBatchRPCOwned`, `handleNodeRuntimeMetaBatchRPCOwned`) in production `slotproxy.NewChannelMetadataStore` (previously wired only in `New`); add `Node.CallRPCOwnedBuffer`, `slotProxyOwnedNodePort.RPCServiceOwnedBuffer`, `callSlotRPCServiceOwnedBuffer`, and retry-safe `callAuthoritativeRPCOwnedBuffer` with stack peer-tracking so all four hot Slot read RPCs reuse pooled `transport.RPCRequestBuffer` slabs; back `runtimeUint64Arena` with `readpool.SlicePool[uint64]`, extend `readpool.SlicePool` across client/server request/response codecs and `readMessageUpdatesNodeLocal` in `pkg/slot/proxy`, `overlayMessageReadResultsBySlot` and `BatchResolveChannelReadMetas` in `pkg/cluster`, `sync_metadata_batch.go` in `internal/infra/cluster` and `internal/usecase/message`, and replace the map in `validateMembershipBatchRows` with a stack open-addressed table; tighten `cmnBuf` pre-growth in `pkg/channel/store` `ReadPersistedMessages`; and coalesce `readpool.WithContext` into a single `leaseContext` allocation while raising pooled `extraOverflow` retention up to 256 entries. / 优化多节点 `pkg/slot/proxy` 与集群读路径 RPC 缓冲与切片池化、运行时元数据/消息更新编解码分配以及 `readpool.WithContext` 开销（本地三节点 `/conversation/sync` `pg=100` 总分配在上轮基础上再降 **29.3%** / `-236 KB/req` / `-226 allocs/req` / 吞吐 `+8.1%`，`/conversation/list` `pg=100` 总分配再降 **25.8%** / `-81 KB/req`；`BenchmarkDecodeNodeRuntimeMetaBatchRPCResponse80/WithHintsLeased` 字节 -97.9%/`83 → 1 alloc`/耗时 -34.9%；`BenchmarkDecodeNodeMessageUpdateRPC60/DecodeRespWithHintsLeased` 字节 -93.8%/`7 → 1 alloc`/提速 2.24 倍；`BenchmarkDecodeNodeMessageUpdateRPC60/DecodeReqLeased` 字节 -87.5%/`9 → 2 allocs`/耗时 -22.6%；`BenchmarkValidateMembershipBatchRows200` 提速 6.4 倍降至 `0 B / 0 allocs`；`BenchmarkWithContextRelease` 耗时 -28.3%/`2 → 1 alloc`）：为生产构造器 `slotproxy.NewChannelMetadataStore` 补齐 4 条读 RPC 的池化响应服务端处理器注册（`handleMembershipRPCOwned`、`handleNodeMessageUpdateReadRPCOwned`、`handleNodePermissionBatchRPCOwned`、`handleNodeRuntimeMetaBatchRPCOwned`）；新增 `Node.CallRPCOwnedBuffer`、`slotProxyOwnedNodePort.RPCServiceOwnedBuffer`、`callSlotRPCServiceOwnedBuffer` 与支持重试且使用栈上节点追踪的 `callAuthoritativeRPCOwnedBuffer`，使 4 条热路径 Slot 读 RPC 端到端复用 `transport.RPCRequestBuffer`；在 `pkg/slot/proxy` 中将 `runtimeUint64Arena` 接入 `readpool.SlicePool[uint64]`、将客户端/服务端请求与响应编解码及 `readMessageUpdatesNodeLocal` 逃逸切片全面接入请求级 `readpool.SlicePool` 并以栈上开址表替换 `validateMembershipBatchRows` 堆 map；在 `pkg/cluster`（`overlayMessageReadResultsBySlot`、`BatchResolveChannelReadMetas`）、`internal/infra/cluster` 与 `internal/usecase/message`（`sync_metadata_batch.go`）中接入 `readpool.SlicePool`；收紧 `pkg/channel/store` `ReadPersistedMessages` 的 `cmnBuf` 预扩容上限；并将 `readpool.WithContext` 合并为单次 `leaseContext` 分配，同时将池化 `extraOverflow` 保留上限提升至 256 项。

- Optimize cross-layer synchronous read slice allocations, inter-node RPC request/decode buffers, `FromUID` batch string packing, and nested read timeout wrappers across `/conversation/list`, `/conversation/sync`, and `/channel/messagesync` (cutting local full-stack `TestMessageUpdateReadComparison` steady-state HTTP read allocations by `-83.1%` on top of the previous pass — `conversation_sync_32` c=1 `-35.1%` bytes / `-36.0%` allocs / `+14.2%` rps, c=8 `-23.8%` bytes / `-36.9%` allocs / `+16.3%` rps; `conversation_list_32` c=1 `-16.0%` bytes / `-31.9%` allocs / `+18.0%` rps; `BenchmarkTransportForwardCommittedReads200x3Pooled` `-91.6%` bytes / `55 -> 13 allocs` / `-13.0%` ns; `BenchmarkTransportForwardConversationHeads200Pooled` `-88.1%` bytes / `30 -> 13 allocs` / `-15.5%` ns; `BenchmarkListUserChannelMembershipPage32Limit1000Leased` `-97.4%` bytes / `-62.7%` ns): add pure-Go zero-`unsafe` generic tiered `readpool.SlicePool[T]` (`16`–`2048` classes, `clear()`-zeroed on `Lease.Release()`, 3-index `[:n:n]` capacity isolation, pooled overflow tracking, automatic heap fallback when unleased/released/oversized) across `pkg/db/meta`, `pkg/db/message`, `pkg/channel/store`, `pkg/slot/proxy` (plus server-side read RPC leases), `pkg/cluster`, `pkg/cluster/channels`, `internal/infra/cluster`, `internal/usecase/{message,conversation}`, and `internal/app`; pool `rpcDecodeArena` string-ref scratch and message slabs with exact chunk growth, sender dedup, and pooled transport `RPCRequestBuffer` (`AcquireRPCRequestBuffer` / `CallOwnedBufferWithOwnedResponse`); pack unmatched `FromUID` alongside `ClientMsgNo` into shared 4 KiB string chunks (`ReadPersistedMessagesBatchDeferred`, `VisitMessagesBySeqDeferred`, `ReadPersistedHeadsBatch`, `ChannelLog.Read`/`ReadReverse`) with an 8-slot `senderCache`; and avoid redundant nested `context.WithTimeout` timers when the caller context already carries a tighter deadline (`withBoundedTimeout`, cutting HTTP `context.WithDeadlineCause` allocations by `-68.4%`). / 深度优化会话列表/同步与消息同步读路径的跨层切片分配、节点间 RPC 请求与解码缓冲、批量 `FromUID` 字符串打包及嵌套超时上下文（本地全栈 `TestMessageUpdateReadComparison` 稳态 HTTP 读路径净分配在上轮基础上再降 **83.1%** —— `conversation_sync_32` c=1 字节 -35.1%/分配 -36.0%/吞吐 +14.2%，c=8 字节 -23.8%/分配 -36.9%/吞吐 +16.3%；`conversation_list_32` c=1 字节 -16.0%/分配 -31.9%/吞吐 +18.0%；`BenchmarkTransportForwardCommittedReads200x3Pooled` 字节 -91.6%/`55 → 13 allocs`/耗时 -13.0%；`BenchmarkTransportForwardConversationHeads200Pooled` 字节 -88.1%/`30 → 13 allocs`/耗时 -15.5%；`BenchmarkListUserChannelMembershipPage32Limit1000Leased` 字节 -97.4%/耗时 -62.7%）：在 `pkg/readpool` 中新增纯 Go 零 `unsafe` 泛型分级请求切片池 `SlicePool[T]`（`16`–`2048` 档位、`Lease.Release()` 时全量 `clear()` 清零、三索引 `[:n:n]` 容量隔离、无租约/超限自动回退堆分配），贯通 `pkg/db/meta`、`pkg/db/message`、`pkg/channel/store`、`pkg/slot/proxy`（含服务端读 RPC 租约）、`pkg/cluster`、`pkg/cluster/channels`、`internal/infra/cluster`、`internal/usecase/{message,conversation}` 与 `internal/app`；池化 `rpcDecodeArena` 字符串索引暂存与消息块，修正 4 KiB 分块精确预扩容与发送者去重，并新增 `pkg/transport` 池化请求缓冲 `RPCRequestBuffer`（`AcquireRPCRequestBuffer` / `CallOwnedBufferWithOwnedResponse`）；在 `pkg/db/message` 与 `pkg/channel/store` 中将未命中缓存的 `FromUID` 与 `ClientMsgNo` 合并打包进共享 4 KiB 字符串块（`ReadPersistedMessagesBatchDeferred`、`VisitMessagesBySeqDeferred`、`ReadPersistedHeadsBatch`、`ChannelLog.Read`/`ReadReverse`）并扩容 `senderCache` 至 8 槽；同时通过 `withBoundedTimeout` 在父上下文已有更紧截止时间时复用现有超时（HTTP `context.WithDeadlineCause` 分配降 68.4%）。

- Optimize synchronous message/conversation read payload allocation footprint, forward `ReadCommitted` `ClientMsgNo` string packing, Controller/control-plane snapshot cloning, and Slot `ReadBarrier` keys (cutting local full-stack `TestMessageUpdateReadComparison` production HTTP `alloc_space` by **`-71.9%`** from `199.58 MB` to `56.13 MB` and total process allocations by **`-31.5%`**: `conversation_sync_32` c=1 `-50.0%` bytes / `-17.0%` allocs / `+13.5%` rps, c=8 `-40.4%` bytes / `+14.3%` rps; `conversation_list_32` c=1 `-37.2%` bytes / `+17.5%` rps / `-35.0%` p99, c=8 `-24.6%` bytes / `+20.9%` rps / `-21.1%` p50; `history_large` c=1 `-41.8%` bytes / `-32.1%` allocs, c=8 `-32.5%` bytes / `-36.7%` p50; `BenchmarkChannelLogReadForward100x8KPooled` `-97.1%` bytes / `117 -> 14 allocs`; `BenchmarkTransportForwardCommittedReads200x3Pooled` `-24.1%` bytes / `90 -> 55 allocs`; `BenchmarkSnapshotChanges256Slots` `89.1×` faster at `0 B / 0 allocs`; `BenchmarkSlotIssueAndAcceptReadBarrier` `5 -> 3 allocs`): add pure-Go request-scoped tiered payload slab pool `pkg/readpool` (`4 KiB`/`16 KiB`/`64 KiB`/`256 KiB` with 3-index `s:e:e` slice isolation and idempotent lock-safe `Release()` falling back to heap on late use) wired across `pkg/db/message` (`readByteArena`), `pkg/cluster/channels` (`rpcDecodeArena` + read RPC server handlers `RPCChannelConversationHeads`/`RPCChannelCommittedReads`/`RPCChannelLastVisible`), and synchronous HTTP handlers in `internal/access/api` (`/conversation/list`, `/conversation/sync`, `/channel/messagesync`, `/channel/messagesync/batch`); add `ChannelStore.VisitMessagesBySeqWithCMN` and `scanMessageRowsForwardRawDeferred` with `min(limit, 256)` slice pre-sizing in `pkg/db/message` and `pkg/channel/store` `ReadCommitted` to pack `ClientMsgNo` strings into one immutable chunk per page; eliminate redundant `PresenceState`/`ClusterState`/`Snapshot` clones across `pkg/cluster/snapshot_changes.go`, `preferredLeaderIntentGeneration`, `pkg/cluster/control` (`watch.go`/`runtime.go`/`controller_adapter.go`), `pkg/controller/runtime_refresh.go`, and `pkg/controller/fsm` (`ApplyBatch`/`applyReportNodeHealth`/`equivalentNodeHealthReports`) while keeping all public `Clone()` / `LocalSnapshot()` / `LocalState()` contracts fully caller-isolated (`PresenceState.Clone` `-51.7%` in full-stack profile); and replace `string(key[:])`/`[]byte(key)` per-barrier keys in `pkg/slot/multiraft` with fixed 16-byte inline `readBarrierKey`. / 深度优化同步消息与会话读路径载荷内存分配、前向 `ReadCommitted` `ClientMsgNo` 字符串打包、Controller/控制面快照克隆以及 Slot `ReadBarrier` 键分配（本地全栈 `TestMessageUpdateReadComparison` 生产 HTTP `alloc_space` 净降 **71.9%**、`199.58 MB → 56.13 MB`，整进程分配降 **31.5%**：`conversation_sync_32` c=1 字节 -50.0%/分配 -17.0%/吞吐 +13.5%，c=8 字节 -40.4%/吞吐 +14.3%；`conversation_list_32` c=1 字节 -37.2%/吞吐 +17.5%/`p99` -35.0%，c=8 字节 -24.6%/吞吐 +20.9%/`p50` -21.1%；`history_large` c=1 字节 -41.8%/分配 -32.1%，c=8 字节 -32.5%/`p50` -36.7%；`BenchmarkChannelLogReadForward100x8KPooled` 字节 -97.1%/`117 → 14 allocs`；`BenchmarkTransportForwardCommittedReads200x3Pooled` 字节 -24.1%/`90 → 55 allocs`；`BenchmarkSnapshotChanges256Slots` 提速 89.1 倍降至 `0 B / 0 allocs`；`BenchmarkSlotIssueAndAcceptReadBarrier` 分配 `5 → 3`）：新增纯 Go 请求级分级载荷内存池 `pkg/readpool`（`4 KiB`/`16 KiB`/`64 KiB`/`256 KiB` 四档、三索引 `s:e:e` 切片隔离与加锁幂等 `Release()` 及释放后自动堆回退），贯通 `pkg/db/message`（`readByteArena`）、`pkg/cluster/channels`（`rpcDecodeArena` 及会话头/已提交读/最后可见读 RPC 服务端）与 `internal/access/api` 同步 HTTP 读接口（`/conversation/list`、`/conversation/sync`、`/channel/messagesync`、`/channel/messagesync/batch`）；在 `pkg/db/message` 与 `pkg/channel/store` `ReadCommitted` 中新增 `VisitMessagesBySeqWithCMN` 与 `scanMessageRowsForwardRawDeferred` 配合 `min(limit, 256)` 预分配，将单页 `ClientMsgNo` 打包为单个不可变字符串块；消除 `pkg/cluster/snapshot_changes.go`、`preferredLeaderIntentGeneration`、`pkg/cluster/control`（`watch.go`/`runtime.go`/`controller_adapter.go`）、`pkg/controller/runtime_refresh.go` 与 `pkg/controller/fsm`（`ApplyBatch`/`applyReportNodeHealth`/`equivalentNodeHealthReports`）中的连续冗余 `PresenceState`/`ClusterState`/`Snapshot` 克隆并完整保留全部公开接口调用方隔离（全栈 `PresenceState.Clone` 分配降 51.7%）；并将 `pkg/slot/multiraft` 读屏障键由 `string`/`[]byte` 替换为 16 字节定长内联 `readBarrierKey`。

- Optimize `/conversation/list`, `/conversation/sync`, and `/channel/messagesync` large-page byte footprint (`KB/req`), response JSON buffer pooling, inter-node RPC response ownership, and bounded reverse-scan reads (`BenchmarkConversationList200JSON` `-99.998%` bytes / `401,627 -> 7 B/op` / `4 -> 0 allocs` / `-28%` latency; `BenchmarkTransportLargeRPCResponse200KiB` `-99.88%` bytes / `513 KB -> 599 B` / `1.71×` faster; `BenchmarkTransportForwardCommittedReads200x3` `-49.4%` bytes / `-16.1%` latency; `BenchmarkChannelLogReadReverseLarge128K` `-20.8%` bytes; `BenchmarkPrepareSyncBatch200` `-74.6%` bytes / `-25.9%` latency; full-stack local `TestMessageUpdateReadComparison` `conversation_sync_32` c=8 `-20.4%` bytes / `-18.9%` `p50` and `history_large` c=8 `-10.6%` bytes / `-34.5%` `p50`): replace the two-bucket conversation/message JSON pool in `internal/access/api` with exact power-of-two size classes (`32 KiB`–`2 MiB`, retaining only exact matches) and accurate payload-size estimates so 200-item pages hit the pool at 0 allocs; add pure-Go zero-copy pooled RPC response ownership (`AcquireRPCResponseBuffer`/`TryFinalize`, `HandleOwned`, `CallOwnedResponse`, `TakeSlice`, and `Node.CallRPCOwned`) across `pkg/transport`, `pkg/cluster/net`, `pkg/cluster`, `pkg/cluster/channels`, and `pkg/slot/proxy` without changing wire framing, eliminating double copies on large conversation-head, committed-read, membership, permission, runtime-meta, and message-update RPCs; add a bounded forward-scan fast path (`tryScanMessageRowsReverseForward` with two-tier pooled `reverseForwardScratch` and automatic reverse fallback on gaps or byte cutoffs) for newest-first `Limit <= 64` scans in `pkg/db/message`, eliminating Pebble v2 reverse-iteration `LazyValue.Clone` heap churn; and raise the `msgSlab` initial cap (`512 -> 2048`) with pooled `cmnRefs`, add read-only single-page zero-copy candidate borrowing in `internal/usecase/conversation` `SyncLegacy`, and lazily allocate thread state in `internal/usecase/message` `prepareSyncBatch`. / 深度优化 `/conversation/list`、`/conversation/sync` 与 `/channel/messagesync` 大页内存占用（`KB/req`）、响应 JSON 缓冲池、跨节点 RPC 响应零拷贝复用以及有界逆向尾扫描读路径（`BenchmarkConversationList200JSON` 字节 -99.998%/`401,627 → 7 B/op`/`4 → 0 allocs`/耗时 -28%；`BenchmarkTransportLargeRPCResponse200KiB` 字节 -99.88%/`513 KB → 599 B`/提速 1.71 倍；`BenchmarkTransportForwardCommittedReads200x3` 字节 -49.4%/耗时 -16.1%；`BenchmarkChannelLogReadReverseLarge128K` 字节 -20.8%；`BenchmarkPrepareSyncBatch200` 字节 -74.6%/耗时 -25.9%；本地全栈 `TestMessageUpdateReadComparison` 的 `conversation_sync_32` c=8 字节 -20.4%/`p50` -18.9%、`history_large` c=8 字节 -10.6%/`p50` -34.5%）：在 `internal/access/api` 中以精确 2 次幂分档池（`32 KiB`–`2 MiB`、仅精确命中回池）及准确容量预估替代旧两档 JSON 缓冲池，使 200 条会话大页响应降至 0 分配；在 `pkg/transport`、`pkg/cluster/net`、`pkg/cluster`、`pkg/cluster/channels` 与 `pkg/slot/proxy` 中贯通纯 Go 零拷贝池化 RPC 响应所有权（`AcquireRPCResponseBuffer`/`TryFinalize`、`HandleOwned`、`CallOwnedResponse`、`TakeSlice` 与 `Node.CallRPCOwned`，不改变任何网络帧格式），消除大页会话头、已提交消息批读、成员/权限/运行时元数据与消息更新 RPC 的双重拷贝；在 `pkg/db/message` 中为 `Limit <= 64` 的最新优先扫描新增有界前向扫描快路径（`tryScanMessageRowsReverseForward` 配合双档池化 `reverseForwardScratch`，遇空洞或字节截断自动无感回退原生逆扫），彻底消除 Pebble v2 逆扫 `LazyValue.Clone` 堆分配；并将 `msgSlab` 初始上限由 `512` 提升至 `2048` 同步池化 `cmnRefs`，在 `internal/usecase/conversation` `SyncLegacy` 新增单页已排序只读零拷贝借用，并在 `internal/usecase/message` `prepareSyncBatch` 中对非线程路径惰性延迟分配线程状态切片。

- Optimize conversation/history edit-overlay, multi-Slot Raft ReadBarriers, and node-grouped metadata read RPC hot paths (cutting `conversation_list_32` c=8 local full-stack allocations by `-30.0%` / `+16.6%` rps, `conversation_sync_32` c=8 by `-31.1%` allocs / `+10.3%` rps, `history_small` c=8 by `-22.4%` allocs / `+58.9%` rps / `-59.6%` p99, and `BenchmarkReadMessageUpdatesBatch100Unedited` by `10.50×` from `18.8µs / 16 allocs` to `1.79µs / 1 alloc`): add a lock-free generation-fenced per-HashSlot message-update emptiness tracker (`msgUpdateSlotState [256]atomic.Uint64` + `msgUpdateImportCount`) and `ReadMessageUpdatesBatchInto` in `pkg/db/meta` (marked dirty before any staged/imported message-update write and reset across snapshot/restore/delete imports so unedited HashSlots return exact empty pages without Pebble snapshots or per-channel `keyspan.NewIter` lookups while distributed callers retain full Raft `ReadSlotBarriers`); replace per-Slot heap request and channel allocations in `pkg/slot/multiraft` `Runtime.ReadBarriers` with one shared `[]readBarrierRequest` slab and one buffered notification channel (`O(2*N) -> O(1)` allocs per batch); isolate `runMessageUpdateBarriersFallback` and multi-task closures in `pkg/slot/proxy` `message_update_node_rpc.go` and add a single-channel and zero-closure local direct path (`readMessageUpdatesLocalDirect`) bypassing intermediate RPC request/reply envelopes; eliminate `used`/`done`/`chunk`/`rows`/`targets` slice churn in `pkg/cluster` `overlayMessageReadResultsBySlot` and replace the per-chunk `groups` map in `buildMessageUpdateOverlayReads` with a stack open-addressed hash table and exact-sized `[]MessageUpdateRead`; and pack decoded `ChannelID`/`UID` strings and per-Slot read/key slices into flat single-allocation slabs across `decodeNodePermissionBatchRPCRequest` and `decodeNodeRuntimeMetaBatchRPCRequest` with single-task escape isolation in `pkg/slot/proxy`. / 深度优化会话/历史消息编辑覆盖（`edit_overlay`）、多 Slot Raft `ReadBarriers` 与节点分组元数据读 RPC 热路径（本地全栈 `TestMessageUpdateReadComparison` 在上轮优化基础上再降：`conversation_list_32` c=8 分配 -30.0%/吞吐 +16.6%，`conversation_sync_32` c=8 分配 -31.1%/吞吐 +10.3%，`history_small` c=8 分配 -22.4%/吞吐 +58.9%/`p99` -59.6%，百频道无编辑 `BenchmarkReadMessageUpdatesBatch100Unedited` 提速 10.50 倍由 `18.8µs / 16 allocs` 降至 `1.79µs / 1 alloc`）：在 `pkg/db/meta` 中新增无锁代际围栏的按 HashSlot 空编辑状态追踪器（`msgUpdateSlotState [256]atomic.Uint64` 与 `msgUpdateImportCount`）及 `ReadMessageUpdatesBatchInto`（任意编辑写入/导入前立即标脏、快照安装与恢复进出口双向重置，在分布式调用仍完整保留 Raft `ReadSlotBarriers` 的前提下让已证空 HashSlot 免开 Pebble 快照与 `keyspan.NewIter` 点查）；在 `pkg/slot/multiraft` `Runtime.ReadBarriers` 中将逐 Slot 堆分配的请求与通道合并为单连续 `[]readBarrierRequest` 切片与单缓冲通知通道（每次批读分配由 `O(2*N)` 降至 `O(1)`）；在 `pkg/slot/proxy` `message_update_node_rpc.go` 中隔离回退与多任务闭包并新增单频道与无闭包本地直读快路径（`readMessageUpdatesLocalDirect`），跳过中间 RPC 请求/响应壳结构；在 `pkg/cluster` `overlayMessageReadResultsBySlot` 与 `buildMessageUpdateOverlayReads` 中以栈数组与栈开址哈希表消除小批次 `used`/`done`/`chunk`/`rows`/`targets` 及 `groups` map 分配并精确分配 `[]MessageUpdateRead`；并在 `pkg/slot/proxy` 的 `decodeNodePermissionBatchRPCRequest` 与 `decodeNodeRuntimeMetaBatchRPCRequest` 中将请求字符串与分组读写切片打包为单次平坦分配并消除单任务快路径闭包逃逸。

- Optimize conversation list/sync and login-storm hot paths (`/conversation/list` and `/conversation/sync`, cutting `conversation_sync_32` c=8 local full-stack allocations by `-34.0%`, `p99` by `-45.9%`, and throughput by `+31.3%` in `TestMessageUpdateReadComparison`): overlap local storage reads and independent remote Leader RPCs in `pkg/cluster/channels` `readConversationHeadsWithMetadata` and `readMessageBatch` via bounded `cluster/channel_read_fanout` burst workers (capped at 8 workers with closure-isolated zero-escape single-node fast paths), pack request-decode strings in `readConversationHeadsRequest`/`readCommittedReadsRequest` with pre-sized `rpcDecodeArena` (`BenchmarkConversationHeadBatchRouting` `-45.0%` allocs, `211 -> 116`), and write persisted local batch results directly into aligned outputs via `readPersistedMessageBatchInto`; add bit-exact 8× unrolled FNV-1a `hashPayload`, `ReadPersistedMessagesBatchWithCMN`, and 3-index `s:e:e` contiguous `[]Message` slabs across `pkg/db/message`, `pkg/channel/store`, `internal/infra/cluster`, and `internal/app`; add direct zero-copy `Shard.GetUserChannelMembership` and single-snapshot prefix-iterator `Shard.GetUserChannelMemberships` in `pkg/db/meta` paired with pre-sized/arena-packed `pkg/slot/proxy` membership RPCs and a map-free aligned unique fast path in `internal/infra/cluster` `MessageMembershipStore.GetUserChannelMemberships`; skip `context.WithCancel` and mutex churn on single-target `readMessageUpdatesBatchNodeGrouped` calls and pack node message-update RPC request strings/IDs in `pkg/slot/proxy`; and add a bounded pooled RFC-8259 ASCII JSON request binder with strict `encoding/json` fallback for `/conversation/list` and `/conversation/sync` in `internal/access/api` (`BenchmarkHandleConversationList100`/`SyncLegacy100` `35 -> 29 allocs`). / 深度优化会话列表/同步及登录风暴热路径（`/conversation/list` 与 `/conversation/sync`，本地全栈 `TestMessageUpdateReadComparison` 的 `conversation_sync_32` c=8 分配下降 34.0%、`p99` 下降 45.9%、吞吐提升 31.3%）：在 `pkg/cluster/channels` 的 `readConversationHeadsWithMetadata` 与 `readMessageBatch` 中通过有界 `cluster/channel_read_fanout` 并发工作组（上限 8 并发、单节点快路径无闭包逃逸）并行重叠本地存储读与独立远端 Leader RPC，在 `readConversationHeadsRequest`/`readCommittedReadsRequest` 中通过预估容量的 `rpcDecodeArena` 合并解码字符串（`BenchmarkConversationHeadBatchRouting` 分配降 45.0%、`211 → 116`），并新增 `readPersistedMessageBatchInto` 直写结果切片；在 `pkg/db/message`、`pkg/channel/store`、`internal/infra/cluster` 与 `internal/app` 中引入位级等价 8 路展开 FNV-1a `hashPayload`、`ReadPersistedMessagesBatchWithCMN` 以及带三索引 `s:e:e` 隔离的连续 `[]Message` 内存块；在 `pkg/db/meta` 新增栈键零拷贝 `Shard.GetUserChannelMembership` 与单快照前缀迭代器批读 `Shard.GetUserChannelMemberships`，配合 `pkg/slot/proxy` 预分配/单池打包的成员批读 RPC 与 `internal/infra/cluster` `MessageMembershipStore.GetUserChannelMemberships` 的免 map 顺序唯一对齐快路径；在 `pkg/slot/proxy` 中为单目标 `readMessageUpdatesBatchNodeGrouped` 跳过 `context.WithCancel` 与锁开销，并合并打包消息更新节点 RPC 请求字符串与 ID 切片；并在 `internal/access/api` 为 `/conversation/list` 与 `/conversation/sync` 引入有界池化 RFC-8259 ASCII 请求 JSON 快路径解析（非简单输入严格回退 `encoding/json`，百会话 `HTTPHandler` 分配由 `35 → 29`）。

- Optimize inter-node RPC execution contexts, workqueue and commit-coordinator timers/state, metadata permission snapshots, Slot read barriers, and MultiRaft/Controller hot paths (`BenchmarkThreeNodeMixedSendPath500QPS` `-7.8%` bytes and `-12.0%` allocs locally on top of prior rounds): add a Dekker-synchronized lazy-`Done()` `serviceExecContext` (skipping redundant child timers when the parent deadline is tighter) and reusable `pump` retry timer in `pkg/transport/internal/rpc` (`ServiceHandleNoDoneFastPath` `-42.6%` latency / `4 -> 1 alloc`, `ServiceHandleCancelRunningNoDone` `-43.1%` latency / `4 -> 1 alloc`), fix `pkg/db/message.ctxErr` and `internal/runtime/channelappend.contextErr` to inspect `ctx.Err()` directly instead of forcing lazy `ctx.Done()` materialization, and share immutable `emptyDurationSamples` plus one per-wave detached `[]DurationSamples` slab in `pkg/transport/internal/core` `ObserverDrain.drainAggregates` (`-96.8%` bytes, `6 -> 0 allocs`); reuse single dispatcher-owned timers across `pkg/workqueue` `BoundedPool` and `BoundedBatchPool` and consolidate `pkg/db/internal/commit` `pendingRequestState` plus reusable `collectBuf`/`flushTimer` (`CoordinatorSubmitNoSyncFlushWindowZero` `-56.2%` bytes, `11 -> 5 allocs`); add zero-allocation `decodeChannelRuntimeMetaPersonFence`, pooled `permissionSnapshotScratch`, `ReadPermissionSnapshotInto` (wired into `pkg/slot/proxy` `sendPermServeScratch`), pre-sized/stack `encodeUint64Slice`, map-free `orderedHashSlots`, and stack-key `SlotAppliedIndex`/`allocateSubscriberIncarnation` in `pkg/db/meta` (`ReadPermissionSnapshotPersonReady` `-48.3%` bytes / `20 -> 15 allocs`, `EncodeUint64Slice` `2.41×` faster / `3 -> 1 alloc`); add closure-free `enterWriteAdmission`/`leaveWriteAdmission` and tighter-deadline `context.WithTimeout` skip in `pkg/cluster` `ReadSlotBarrier`/`ReadSlotBarriers`; stack-buffer `pkg/observability/sendtrace.ChannelKeyFromID` (`2.06×` faster, `4 -> 1 alloc`); reclaim bounded backing arrays in `pkg/slot/multiraft` `popSubmittedFuture` (`1 -> 0 allocs` while preserving zero backing retention); add non-blocking `TryStep` across `pkg/controller/raft`, `pkg/controller`, and `pkg/cluster/control` `stepWithTimeout`, strict zero-alloc `presenceControlHandler.CancelRunningFor` (`15.36×` faster, `10 -> 0 allocs`), and stack `mutationsStack` in `pkg/channel/replication`. / 深度优化节点间 RPC 执行上下文、工作队列与提交协调器定时器/状态、元数据权限快照、Slot 读屏障以及 MultiRaft/Controller 热路径（三节点 `BenchmarkThreeNodeMixedSendPath500QPS` 在前序优化基础上本地再降字节 7.8%、分配 12.0%）：在 `pkg/transport/internal/rpc` 中引入基于 Dekker 同步的惰性 `Done()` `serviceExecContext`（父级截止时间更紧时免建子定时器）与可复用 `pump` 重试定时器（`ServiceHandle` 耗时降 42.6%–43.1%、`4 → 1 alloc`），同步将 `pkg/db/message.ctxErr` 与 `internal/runtime/channelappend.contextErr` 改为直查 `ctx.Err()` 避免强制物化惰性 `Done()`，并在 `pkg/transport/internal/core` `ObserverDrain.drainAggregates` 中对空采样共享不可变哨兵、对非空采样按波次单切片打包（字节降 96.8%、`6 → 0 allocs`）；在 `pkg/workqueue` `BoundedPool`/`BoundedBatchPool` 调度循环中复用单定时器，并在 `pkg/db/internal/commit` 中合并 `pendingRequestState` 与复用 `collectBuf`/`flushTimer`（`CoordinatorSubmit` 字节降 56.2%、`11 → 5 allocs`）；在 `pkg/db/meta` 中新增零分配 `decodeChannelRuntimeMetaPersonFence`、池化 `permissionSnapshotScratch`、`ReadPermissionSnapshotInto`（接入 `pkg/slot/proxy` `sendPermServeScratch`）、精确预分配/栈缓冲 `encodeUint64Slice`、免 map 的 `orderedHashSlots` 与栈键 `SlotAppliedIndex`/`allocateSubscriberIncarnation`（`ReadPermissionSnapshotPersonReady` 字节降 48.3%/`20 → 15 allocs`，`EncodeUint64Slice` 提速 2.41 倍/`3 → 1 alloc`）；在 `pkg/cluster` `ReadSlotBarrier`/`ReadSlotBarriers` 中改为无闭包 `enterWriteAdmission`/`leaveWriteAdmission` 并在已有更紧截止时间时跳过 `context.WithTimeout`；为 `pkg/observability/sendtrace.ChannelKeyFromID` 引入栈缓冲（提速 2.06 倍、`4 → 1 alloc`）；在 `pkg/slot/multiraft` `popSubmittedFuture` 中队空回收有界底层数组（保持零引用滞留且降至 `0 allocs`）；并在 `pkg/controller/raft`/`pkg/controller`/`pkg/cluster/control` 中新增非阻塞 `TryStep`、零分配严格 `presenceControlHandler.CancelRunningFor`（提速 15.36 倍、`10 → 0 allocs`）以及 `pkg/channel/replication` 栈上 `mutationsStack`。

- Optimize end-to-end TCP `SEND`/`RECV`/`RECVACK` client I/O, WKProto framing, gnet inbound buffering, and cluster control-plane / MultiRaft snapshot cloning (`BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` `-60.5%` bytes and `-35.1%` allocs locally): pool bounded tiered overflow read buffers (`4 KiB`/`16 KiB`/`64 KiB`) in `pkg/client` `readerLoop` and skip duplicate `detachPayloadForRoute` copies when `DiscardInboundRecv` is set or `RECV` decryption allocates a fresh buffer; reuse a single per-writer-loop `writerCancelGuard` (`context.AfterFunc`) across consecutive non-deadline writes and a single `batchTimer` across `collectWriterBacklog` calls, add a zero-lease `ReadFrame`/`Recv` fast path, add a direct single-item `admitPreparedSendOne` path in `Client.Send`, and stack-allocate small `writeRequest` slices in `admitPreparedBatch`; coalesce `SEND`/`RECV` strings into a single pure-Go arena with stack-value `Decoder` in `pkg/protocol/codec` (`DecodeRecvFrame` `5 -> 2 allocs`, `DecodeSendFrame` `4 -> 2 allocs`); pool tiered fixed-array inbound read buffers (`64 B`/`256 B`/`2 KiB`/`8 KiB`) with 3-index `[:n:n]` capacity isolation in `pkg/gateway/transport/gnet` (`EnqueueAndReleaseCopiedDataSmall` `24 B / 1 alloc -> 0 B / 0 allocs`) and skip duplicate `detachSendPayload` copies after `decryptSendPacketForSession` in `pkg/gateway/protocol/wkproto`; pack `ClusterState.Clone` and `Snapshot.Clone` slice fields (`Roles`/`DesiredPeers`/`Tasks`) into flat 3-index `s:e:e` slabs (`ClusterStateClone256Slots` `-26.9%` latency / `264 -> 7 allocs`, `SnapshotClone256Slots` `-36.4%` latency / `264 -> 7 allocs`) and remove redundant control-snapshot clones across `snapshotFromControllerState`, `Runtime.LocalSnapshot`, `Node.applySnapshot`, and `Node.refreshRemoteSlotLeaders`; cache message sizes per envelope in `encodeSlotRaftBatchFiltered`; and clone multi-entry Raft message payloads into a single 3-index `s:e:e` slab in `pkg/slot/multiraft` (`cloneMessage`/`cloneStorageMessage` `9 -> 2 allocs`, `-19.4%` latency). / 深度优化端到端 TCP `SEND`/`RECV`/`RECVACK` 客户端收发、WKProto 帧解码、gnet 入站缓冲以及集群控制面与 MultiRaft 快照克隆热路径（`BenchmarkRealTCPSendackWithSynchronousRecvackPaced500QPS` 本地内存降 60.5%、分配降 35.1%）：在 `pkg/client` `readerLoop` 中为超出默认读缓冲的大帧引入有界分级池（`4 KiB`/`16 KiB`/`64 KiB`）并在 `DiscardInboundRecv` 或加密 `RECV` 已解密新缓冲时跳过重复 `detachPayloadForRoute` 拷贝；在写循环中复用单个跨非超时写共享的 `writerCancelGuard`（`context.AfterFunc`）与单个 `batchTimer`（`collectWriterBacklog`），新增零租约 `ReadFrame`/`Recv` 快路径、单条 `Client.Send` 直写快路径（`admitPreparedSendOne`）与 `admitPreparedBatch` 栈上 `writeRequest` 数组；在 `pkg/protocol/codec` 中以纯 Go 单内存池字符串合并与值类型 `Decoder` 优化 `SEND`/`RECV` 解码（`DecodeRecvFrame` `5 → 2 allocs`，`DecodeSendFrame` `4 → 2 allocs`）；在 `pkg/gateway/transport/gnet` 中引入带三索引 `[:n:n]` 容量隔离的分级定长数组入站缓冲池（`64 B`/`256 B`/`2 KiB`/`8 KiB`，`EnqueueAndReleaseCopiedDataSmall` 降至 `0 B / 0 allocs`），并在 `pkg/gateway/protocol/wkproto` 解密后跳过重复 `detachSendPayload` 拷贝；在 `pkg/controller/state` 与 `pkg/cluster/control` 中将 `ClusterState.Clone`/`Snapshot.Clone` 的 `Roles`/`DesiredPeers`/`Tasks` 切片合并打包为带三索引 `s:e:e` 隔离的平坦内存块（256 槽 `ClusterStateClone` 耗时 -26.9%/`264 → 7 allocs`，`SnapshotClone` 耗时 -36.4%/`264 → 7 allocs`），消除 `snapshotFromControllerState`/`Runtime.LocalSnapshot`/`Node.applySnapshot`/`Node.refreshRemoteSlotLeaders` 中的冗余快照克隆；在 `encodeSlotRaftBatchFiltered` 中缓存每条消息编码尺寸避免二次计算；并在 `pkg/slot/multiraft` 的 `cloneMessage`/`cloneStorageMessage` 中将多条目载荷合并至单段三索引 `s:e:e` 切片（`9 → 2 allocs`、耗时 -19.4%）。

- Optimize end-to-end mixed-send authorization, gateway/usecase/router single-item admission, budgeted inter-node transport RPC contexts/queues, and reactor/store hot paths (`BenchmarkThreeNodeMixedSendPath500QPS` `-15.9%` bytes and `-21.1%` allocs locally): replace `encoding/json` reflection on Service 91 (`RPCNodeSendPermissions`) in `pkg/slot/proxy` with a strict RFC-8259 direct codec (`send_permission_codec.go`) using pooled decoders and single-arena string patching (`req_decode` `4.68×` faster / `-77.7%` bytes / `30 -> 4 allocs`, `reply_decode` `4.18×` faster / `-77.3%` bytes / `34 -> 5 allocs`, `reply_encode` `3.19×` faster / `2 -> 1 alloc`), add `routing.Table.RouteAuthorityKey` and `cluster.Node.SendPermissionRoutesInto` with bounded cleared scratch pools across `readSendPermissionMetadataProgress`/`serveAdmittedSendPermissionsBatched`/`readSendPermissionSlot`, and add a single-member fast path with intrusive reverse links in `runSendPermissionCohort`; eliminate `[]byte(s)` heap escapes in `pkg/protocol/channelid.crc32String` (`0 B / 0 allocs`, `1.63×` faster; `NormalizePersonChannel` `-80%` bytes / `3 -> 1 alloc`) and `internal/contracts/channelmembers.namespacedListChannelID` (`4.38×` faster / `4 -> 1 alloc`); add inline `<= 8` fact lookup, lazy cache-hit `readBatchMissIndexes`, value-embedded `PersonDirectoryChannelFact`, and zero-closure `SendOne` fast paths across `internal/usecase/message`, `internal/access/gateway`, and `internal/runtime/channelappend` while avoiding redundant `context.WithDeadline` creation in `routerSingleItemContext`; add `budgetedInboundContext` implementing `rpc.QueueCancellationOwner` and `rpc.RequestFinisher` for positive-budget inbound RPCs in `pkg/transport/internal/conn` and safe `canRecycle`-gated `requestEntry` pooling (with atomic `expireQueueDeadline` unlinking and pre-handoff dispatch snapshotting) in `pkg/transport/internal/rpc` (`TransportRPCParallel` `-21.8%` bytes / `6 -> 5 allocs`, `TransportRPCOwned` `-37.4%` bytes / `5 -> 4 allocs`); and switch `pkg/channel/reactor` error/empty future completions to zero-alloc `CompleteErr` while adding stack batch slices and single-slab multi-record message encoding in `pkg/channel/store`. / 深度优化混合发送（`mixed-send`）端到端权限校验、网关/用例/路由单条写入、带预算节点间传输上下文与队列以及 Reactor/Store 热路径（三节点 `BenchmarkThreeNodeMixedSendPath500QPS` 本地内存降 15.9%、分配降 21.1%）：在 `pkg/slot/proxy` 中以严格遵循 RFC-8259 的免反射直写编解码器（`send_permission_codec.go`，配合池化解码器与单内存池字符串合并）替代 Service 91（`RPCNodeSendPermissions`）的 `encoding/json` 反射路径（`req_decode` 提速 4.68 倍/字节 -77.7%/`30 → 4 allocs`，`reply_decode` 提速 4.18 倍/字节 -77.3%/`34 → 5 allocs`，`reply_encode` 提速 3.19 倍/`2 → 1 alloc`），新增 `routing.Table.RouteAuthorityKey` 与 `cluster.Node.SendPermissionRoutesInto`、在 `readSendPermissionMetadataProgress`/`serveAdmittedSendPermissionsBatched`/`readSendPermissionSlot` 中引入有界清零暂存池，并在 `runSendPermissionCohort` 中增加单成员快路径与扁平侵入式反链索引；消除 `pkg/protocol/channelid.crc32String`（`0 B / 0 allocs`、提速 1.63 倍，`NormalizePersonChannel` 字节 -80%/`3 → 1 alloc`）与 `internal/contracts/channelmembers.namespacedListChannelID`（提速 4.38 倍/`4 → 1 alloc`）的字符串字节切片逃逸；在 `internal/usecase/message`、`internal/access/gateway` 与 `internal/runtime/channelappend` 中引入 `<= 8` 事实内联查找、惰性命中分配 `readBatchMissIndexes`、值内嵌 `PersonDirectoryChannelFact` 与免闭包 `SendOne` 单条快路径，并在 `routerSingleItemContext` 中跳过冗余 `context.WithDeadline` 包装；在 `pkg/transport/internal/conn` 中为正预算入站 RPC 引入实现 `rpc.QueueCancellationOwner`/`rpc.RequestFinisher` 的 `budgetedInboundContext`，并在 `pkg/transport/internal/rpc` 中实现以 `canRecycle` 严格门控的 `requestEntry` 复用池（同步消除 `expireQueueDeadline` 锁间隙与 `Submit` 交接后解引用，使 `TransportRPCParallel` 字节 -21.8%/`6 → 5 allocs`、`TransportRPCOwned` 字节 -37.4%/`5 → 4 allocs`）；并将 `pkg/channel/reactor` 的空/错误 Future 完成统一切至零分配 `CompleteErr`，在 `pkg/channel/store` 中增加批写栈缓冲与多记录单连续切片编码。

- Optimize channel write-path sealing, durable quorum rounds, reactor futures/queues, `MessageDB` exact-append batching, and the `channelappend` submission runtime: add `quorumlog.DeriveProposalEntriesInto` and flat-slab `StoreAppendBatch` / `storeAppendBatchOwner` / `storeAppendSingleOwner` preparation with single-arena compatibility string packing (`expectedChannelID` reuse), bounded pooled `appendValidationScratch`, embedded single-item `commitOwnership` mutations/row slices, and a sorted-unique `preparedCommitEntries` fast path (`BenchmarkExactAppendWarmWorkingSet` `-42.1%` allocs and `-13.6%` bytes); shrink `reactor.Future` to a 96-byte compact layout (`CompleteAppendBatch`/`CompletePull`/`CompleteErr` + `AppendBatchResult`, cutting `BenchmarkAppendThreeNodeManyChannelsQuorumAsync` by `-36.8%` bytes), reuse bounded `appendQueue.pending` backing arrays in `popProposal`/`popBatch`, reuse `r.drainBuf` in `failQueuedEvents`, replace per-round voter/follower/completed maps and slices in `replication.startDurableRound` with inline arrays + `uint8` bitmask + stack `roundWrite` buffers + closure-free deferred/finish paths, and make `quorumLog.remember` an O(1) ring buffer (`BenchmarkThreeNodeChannelAppend1000QPS` `-12.8%` allocs and `-8.9%` bytes); and eliminate hot-path context/slice/map churn across `internal/runtime/channelappend` via lazy `prepareBatch` results/canonical slices, zero-alloc `Background`/`TODO` and lazy-`Done()` `dualCancelContext` in `prepareItemContext`, in-place `admitPreparedLocked` filtering with stack pending flags, zero-copy `appendEffect.run` completion assignment, zero-copy `applyAppendCompletion` dispatch, and inline single-item `Future` storage (`BenchmarkSubmitLocalHotChannel` `-26.9%` latency / `-41.9%` allocs / `-43.7%` bytes, `BenchmarkSubmitLocalHotChannelBatch16` `-44.5%` latency / `-81.6%` allocs / `-56.1%` bytes, `BenchmarkSubmitLocalManyChannelsParallel` `-22.2%` latency / `-40.6%` allocs / `-43.7%` bytes). / 深度优化频道写路径密封、多数派持久轮次、Reactor Future/队列、`MessageDB` 精确追加批写与 `channelappend` 写入运行时：在 `pkg/quorumlog` 与 `pkg/db/message` 中新增 `DeriveProposalEntriesInto`、单内存池字符串合并与 `expectedChannelID` 零分配复用、有界池化 `appendValidationScratch`、嵌入 `commitOwnership` 的单条目变更与行切片、`preparedCommitEntries` 已排序唯一快路径以及零 map 平铺切片的 `StoreAppendBatch`/`storeAppendBatchOwner`/`storeAppendSingleOwner` 批准备（`BenchmarkExactAppendWarmWorkingSet` 分配降 42.1%、字节降 13.6%）；在 `pkg/channel/reactor` 与 `pkg/channel/replication` 中将 `reactor.Future` 压缩至 96 字节紧凑布局（新增 `CompleteAppendBatch`/`CompletePull`/`CompleteErr` 与 `AppendBatchResult`，使 `BenchmarkAppendThreeNodeManyChannelsQuorumAsync` 内存降 36.8%）、在 `appendQueue.popProposal`/`popBatch` 复用有界 `pending` 底层数组、在 `failQueuedEvents` 复用 `r.drainBuf`、以定长内联数组 + `uint8` 位图 + 栈上 `roundWrite` 与无闭包延迟/完成路径消除 `startDurableRound` 每轮 map/切片/闭包分配并将 `quorumLog.remember` 改为 O(1) 环形队列（三节点 `BenchmarkThreeNodeChannelAppend1000QPS` 分配降 12.8%、字节降 8.9%）；并在 `internal/runtime/channelappend` 中通过惰性 `prepareBatch` 结果切片、`prepareItemContext` 对 `Background`/`TODO` 零分配及惰性 `Done()` 的 `dualCancelContext`、`admitPreparedLocked` 原地过滤与栈标志位、`appendEffect.run` 零二次拷贝赋值、`applyAppendCompletion` 免中转派发与单条内联 `Future` 存储，使 `BenchmarkSubmitLocalHotChannel` 耗时降 26.9%/分配降 41.9%/字节降 43.7%，`BenchmarkSubmitLocalHotChannelBatch16` 耗时降 44.5%/分配降 81.6%/字节降 56.1%，`BenchmarkSubmitLocalManyChannelsParallel` 耗时降 22.2%/分配降 40.6%/字节降 43.7%。

- Optimize inter-node cluster RPC transport, Slot metadata proxy RPC codecs, and quorum replication exchange codecs: parameterize `pkg/transport/internal/sched` as a typed generic `TypedScheduler[Outbound]` (eliminating per-frame `Outbound` interface boxing so `ConnWriteOutboundBatch` drops from `64–128 allocs / 11–22 KB` to `0 B / 0 allocs` and `-21%` latency, and `SendOwnedWithBackpressure` drops to `0 allocs/op`), lazily materialize `inboundQueueContext.Done()` with zero-alloc `QueueCancellationOwner`/`RequestFinisher` and pooled `rpcResponder` plus a lock-free `[256]*rpc.Service` fast table and `RWMutex` + atomic `Client` ownership tracking (cutting round-trip `TransportRPC`/`TransportRPCOwned`/`TransportRPCParallel` by `65%–69%` allocs, `17 -> 6 allocs/op`, and `-7.8%` parallel loopback latency); eliminate per-meta `NormalizeChannelRuntimeMeta` slice clones during marshal in `pkg/slot/proxy` (`RuntimeMetaRPCResponseCodec/binary_marshal` `3.35×` faster / `17 -> 1 alloc` / `-68.4%` bytes), add single-byte varint fast paths, canonical status matching, zero-escape pure-Go `strings.Builder` arenas, and capacity-isolated `runtimeUint64Arena` (`s:e:e`) slabs across runtime-meta, identity, subscriber, and node-grouped permission batch decoders (`DecodeNodePermissionBatchRPCResponse80/WithHints` `-22.6%` latency / `83 -> 4 allocs`, `Standalone` `-25.1%` latency / `257 -> 20 allocs`, `RuntimeMeta/binary_unmarshal` `-22.0%` / `35 -> 3 allocs`, `Subscriber/binary_unmarshal` `-28.6%` / `67 -> 2 allocs`); and add single-byte varint fast paths, SIMD zero-struct fast paths (`zeroProposalManifestWire`/`zeroEntryIdentityWire`/`zeroReplicaStateWire`), pooled decode patch scratch, and pure-Go capacity-isolated record/byte/string arenas to `pkg/channel/replication/codec.go` (`DecodeBatch16Into` `-13.1%` latency / `96 -> 3 allocs`, `EncodeResult16` `-12.5%` latency / `-10.0%` bytes, `DecodeResult16Into` `3.15×` faster / `32 -> 1 alloc`). / 优化多节点集群 RPC 传输层、Slot 元数据代理编解码与多数派复制批编解码热路径：在 `pkg/transport/internal/sched` 中以泛型 `TypedScheduler[Outbound]` 消除每帧 `Outbound` 接口装箱（`ConnWriteOutboundBatch` 由 `64–128 allocs / 11–22 KB` 降至 `0 B / 0 allocs`、耗时 -21%，`SendOwnedWithBackpressure` 降至 `0 allocs/op`），在 `pkg/transport` 中引入惰性 `inboundQueueContext.Done()`、零分配 `QueueCancellationOwner`/`RequestFinisher`、池化 `rpcResponder`、256 槽无锁 `fastServices` 服务查找表以及 `RWMutex` + 原子化 `Client` 所有权计数（端到端 `TransportRPC`/`TransportRPCOwned`/`TransportRPCParallel` 分配减少 65%–69%、`17 → 6 allocs/op`、并发环回耗时 -7.8%）；在 `pkg/slot/proxy` 中消除编码期 `NormalizeChannelRuntimeMeta` 逐项切片克隆（`RuntimeMetaRPCResponseCodec/binary_marshal` 提速 3.35 倍、`17 → 1 alloc`、字节 -68.4%），并为 runtime-meta、identity、subscriber 与节点分组权限批读解码器增加单字节 varint 快路径、常量状态零分配匹配、无逃逸纯 Go `strings.Builder` 字符串合包及带三索引容量隔离（`s:e:e`）的 `runtimeUint64Arena`（80 路 `DecodeNodePermissionBatchRPCResponse80/WithHints` 耗时 -22.6%/`83 → 4 allocs`，`Standalone` 耗时 -25.1%/`257 → 20 allocs`，`RuntimeMeta/binary_unmarshal` 耗时 -22.0%/`35 → 3 allocs`，`Subscriber/binary_unmarshal` 耗时 -28.6%/`67 → 2 allocs`）；在 `pkg/channel/replication/codec.go` 中增加单字节 varint 快路径、零值结构体 SIMD 快速编解码（`zeroProposalManifestWire`/`zeroEntryIdentityWire`/`zeroReplicaStateWire`）、有界清空池化解码索引与纯 Go 三索引容量隔离记录/字节/字符串分片池（`DecodeBatch16Into` 耗时 -13.1%/`96 → 3 allocs`，`EncodeResult16` 耗时 -12.5%/字节 -10.0%，`DecodeResult16Into` 提速 3.15 倍/`32 → 1 alloc`）。

- Optimize MQTT 5 dataplane codecs, gateway owned packet writes, publication metadata validation, topic/outbound mapping, and session owner execution scopes: replace incremental multi-buffer serialization in `pkg/protocol/mqtt` with a two-pass exact-sized `EncodeInto` (`0 B / 0 allocs` into reused buffers, `Encode` `12 -> 1 alloc` and `-49%` latency), zero-alloc `ValidatePuback`, shared immutable `Pingreq`/`Pingresp` instances, SIMD UTF-8/NUL checks, and single-arena string coalescing in `decodePublish`/`decodeProperties` (`DecodePublish` `-31%` latency / `20 -> 4 allocs`); wire pooled `EncodePacketOwned` (plus static zero-alloc `PINGRESP`) across `pkg/gateway/protocol/mqtt` and `pkg/gateway/core.encodeAndWritePacket` for both TCP `OwnedWriter` and WebSocket `OwnedWebSocketMessageWriter` (cutting steady-state gateway MQTT packet encoding to `0 B / 0 allocs`, `2.55×` faster), eliminate closure allocation in `dispatchPacket`, and skip empty `WithReplyToken` option wrapping in `pkg/gateway/types.Context.WritePacket`; add zero-allocation `publication.Validate`, `publication.ValidateExpiry`, and `publication.VisitDelivery` (plus single-arena string coalescing in `publication.Decode`) across `pkg/protocol/publication`, `pkg/db/message`, `pkg/channel`, `pkg/cluster/channels`, and `internal/access/node` (`ValidateSend`/`SameContent`/`ContentFingerprint`/`ParseAgentRoutingView` on MQTT all `0 B / 0 allocs`, `1.63×–2.75×` faster); replace split/base64 heap churn in `internal/access/mqtt` with small-stack canonical `ParseTopic`/`FormatTopic`/`matchesTopic`, zero-alloc `matchesSourceID`/`matchesContentHash`/`ValidatePuback`, pre-sized `Properties` and coalesced decimal IDs in `mapOutboundPublication`, and stack property slices in `mapPublication` (`ParseTopic` `2.53×` faster / `4 -> 1 alloc`, `SendQoS1+Ack` `1.82×–2.11×` faster / `28..33 -> 8..9 allocs`, `OnPacket(PINGREQ)` `3.47×` faster / `8 -> 2 allocs`); and lazily materialize `Operation.Context()` with fast validated-entry lookup in `internal/runtime/mqttsession.Owners` (`Begin+Check+Done` without `Context()` `6.17×` faster / `6 -> 1 alloc`). / 深度优化 MQTT 5 数据面编解码、网关零拷贝出站写、发布元数据校验、主题与出站映射及会话 Owner 执行作用域：在 `pkg/protocol/mqtt` 中以两遍精确预估 `EncodeInto`（复用缓冲 `0 B / 0 allocs`，`Encode` `12 → 1 alloc`、耗时 -49%）、零分配 `ValidatePuback`、共享不可变 `Pingreq`/`Pingresp` 实例、SIMD NUL 校验以及 `decodePublish`/`decodeProperties` 单内存池字符串合并（`DecodePublish` 耗时 -31%、`20 → 4 allocs`）替代逐字段多缓冲拷贝；在 `pkg/gateway/protocol/mqtt` 与 `pkg/gateway/core.encodeAndWritePacket` 中贯通 TCP `OwnedWriter` 与 WebSocket `OwnedWebSocketMessageWriter` 的池化 `EncodePacketOwned`（含静态零分配 `PINGRESP`，稳态 MQTT 出站编码降至 `0 B / 0 allocs`、提速 2.55 倍），消除 `dispatchPacket` 闭包分配并跳过 `pkg/gateway/types.Context.WritePacket` 空 `WithReplyToken` 包装分配；在 `pkg/protocol/publication` 新增零分配 `Validate`/`ValidateExpiry`/`VisitDelivery`（及 `Decode` 单池字符串合并）并接入 `pkg/db/message`、`pkg/channel`、`pkg/cluster/channels` 与 `internal/access/node`（MQTT `ValidateSend`/`SameContent`/`ContentFingerprint`/`ParseAgentRoutingView` 全部降至 `0 B / 0 allocs`、提速 1.63–2.75 倍）；在 `internal/access/mqtt` 中通过小栈规范化 `ParseTopic`/`FormatTopic`/`matchesTopic`、零分配 `matchesSourceID`/`matchesContentHash`/`ValidatePuback`、`mapOutboundPublication` 精确预分配属性切片与合并数字格式化以及 `mapPublication` 栈上属性数组消除高频分配（`ParseTopic` 提速 2.53 倍/`4 → 1 alloc`，`SendQoS1+Ack` 提速 1.82–2.11 倍/`28..33 → 8..9 allocs`，`OnPacket(PINGREQ)` 提速 3.47 倍/`8 → 2 allocs`）；并在 `internal/runtime/mqttsession.Owners` 中惰性构造 `Operation.Context()` 与命中缓存条目免重复校验（无需 `Context()` 的 `Begin+Check+Done` 提速 6.17 倍/`6 → 1 alloc`）。

- Optimize history message reads, persisted conversation head/recent batches, cluster read RPC decoding, stream event enrichment, and `/channel/messagesync` JSON encoding: replace per-column `rowcodec.Scanner` overhead in `pkg/db/message` with a direct header decoder (`decodeMessageHeaderFast`), a 4-slot inline `senderCache` for alternating senders, single-row string packing, stack-value `BorrowedScanner` in `decodeMessagePayload`, adaptive bounded 4 KiB pure-Go byte/string arenas (`readByteArena`, `stringChunkPool`) with 3-index full-slice mutation isolation, and zero-copy owned reads in `GetBySeq`, `Read`, `ReadReverse`, `GetLastVisibleMessage`, `GetByMessageID`, and `listByClientMsgNoBounded` (`ReadReverse100` alternating two-sender scan `-26.8%` latency / `-43.4%` bytes / `507 -> 18 allocs`, `GetLastVisibleMessage` `-32.4%` latency / `7 -> 4 allocs`, `MessageReadDecode` `-19.1%` latency / `8 -> 3 allocs`, `ReadPersistedMessages33Channels/BatchSharedIter` `-14.9%` latency / `347 -> 185 allocs`); pool cleared batch scratch slices across `MessageDB.ReadPersistedHeadsBatch`, `channelstore.MessageDBFactory`, and `pkg/cluster/channels` (`ReadPersistedConversationHeads100` `-14.4%` latency / `-66.4%` bytes / `232 -> 29 allocs`); add pure-Go bounded `rpcDecodeArena` and single-byte `readUvarint` fast path to `pkg/cluster/channels` response decoding (`DecodeCommittedReadsResponse30x5/WithHints` `-32.3%` latency / `391 -> 18 allocs`); add zero-allocation `publication.ParseAgentRoutingView` and direct HTML-safe `appendJSONAny` encoding for `EventMeta.Events[].Snapshot` in `/channel/messagesync` (`HandleChannelMessageSync100` `-20.2%` latency / `-37.2%` bytes / `208 -> 28 allocs`); lazily allocate event-lookup maps and eliminate redundant state/snapshot cloning and double `json.Unmarshal` in `enrichSyncedMessagesWithEvents` / `applyMessageEventSummary` (`all_stream_100` `-45.3%` latency / `-49.6%` allocs, `mixed_1000_stream_10pct` `-50.0%` latency / `-39.8%` allocs, `ordinary_1000` `-33.1%` latency / `-39.2%` bytes); and trim redundant allocations/sorts in `PageReader.SyncMessagesBatch` and `conversation.SyncLegacy`. / 深度优化历史消息读路径、持久化会话头/近期消息批读、集群读 RPC 解码、流式事件摘要增强与 `/channel/messagesync` JSON 响应编码：在 `pkg/db/message` 中以直接消息头解码器（`decodeMessageHeaderFast`）、支持交替发送者零分配复用的 4 槽内联 `senderCache`、单行多字符串合并打包、栈值 `BorrowedScanner`（`decodeMessagePayload`）、带三索引切片容量隔离的自适应 4 KiB 纯 Go 字节/字符串分片池（`readByteArena`、`stringChunkPool`）及 `GetBySeq`/`Read`/`ReadReverse`/`GetLastVisibleMessage`/`GetByMessageID`/`listByClientMsgNoBounded` 零二次拷贝返回替代逐列 `rowcodec.Scanner` 扫描开销（两人交替单聊 100 条 `ReadReverse100` 耗时 -26.8%、字节 -43.4%、`507 → 18 allocs`，`GetLastVisibleMessage` 耗时 -32.4%、`7 → 4 allocs`，`MessageReadDecode` 耗时 -19.1%、`8 → 3 allocs`，33 频道批扫描耗时 -14.9%、`347 → 185 allocs`）；在 `MessageDB.ReadPersistedHeadsBatch`、`channelstore.MessageDBFactory` 与 `pkg/cluster/channels` 间池化清零后的批读中间切片（百会话头批读 `ReadPersistedConversationHeads100` 耗时 -14.4%、字节 -66.4%、`232 → 29 allocs`）；在 `pkg/cluster/channels` 响应解码引入纯 Go 有界 `rpcDecodeArena` 与单字节 `readUvarint` 快路径（`DecodeCommittedReadsResponse30x5/WithHints` 耗时 -32.3%、`391 → 18 allocs`）；新增零分配 `publication.ParseAgentRoutingView` 并在 `/channel/messagesync` 响应直写 `EventMeta.Events[].Snapshot` 的 HTML 安全 `appendJSONAny`（`HandleChannelMessageSync100` 耗时 -20.2%、字节 -37.2%、`208 → 28 allocs`）；在 `enrichSyncedMessagesWithEvents`/`applyMessageEventSummary` 中惰性分配事件查询映射、消除冗余状态与快照克隆及二次 `json.Unmarshal`（全流式百条耗时 -45.3%/分配 -49.6%、10% 混合千条耗时 -50.0%/分配 -39.8%、普通千条耗时 -33.1%/字节 -39.2%）；并精简 `PageReader.SyncMessagesBatch` 与 `conversation.SyncLegacy` 的冗余分配与已排序遍历开销。

- Extend zero-allocation owned outbound writes end-to-end across WebSocket connections (`transport.OwnedWebSocketMessageWriter`, `gnet.stateConn.WriteWebSocketMessageOwned`, and `gateway/core` `encodeAndWrite`/`writeImmediateFrame`) and optimize asynchronous Webhook outbound encoding, compression, signing, and HTTP delivery (`internal/runtime/webhook`): wire pooled `EncodeOwned` (`wkproto`, `jsonrpc`, and `wsmux`) directly into gnet's `AsyncWritev` completion lifecycle with FIFO backpressure/close/ambiguous-trigger ownership preservation (cutting both JSON-RPC and WKProto WebSocket outbound encoding and framing to `0 B / 0 allocs`, with `wkproto` 1.5 KB `RECV` 2.45× faster and `jsonrpc` `SENDACK` 1.44× faster, while also fixing `WriteOwned` releaser cleanup on WebSocket transports and enabling `EncodeOwned` on immediate `PONG`/`CONNACK` replies); pool `*gzip.Writer` and bounded scratch buffers for `msg.offline` `compress_to_uids` (cutting `BuildOffline_512_Compressed` from `827 KB / 32 allocs` to `3.6 KB / 1 alloc`, -99.6% memory and 1.54× faster); add direct zero-reflection HTML-safe JSON encoding with a 256-byte ASCII lookup table for `msg.notify`, `msg.offline`, `user.onlinestatus`, and `user.session.status` (`BuildNotify_100` 3.17× faster / `203 -> 1 alloc`, `BuildSessionStatus_128` 3.57× faster, `BuildOnlineStatus_512` 1.96× faster); pool secret-keyed HMAC-SHA256 hashers and scratch buffers with pre-canonicalized MIME header keys (`SignPayload_4KB` `12 -> 1 alloc` / -89.5% bytes); and cache parsed per-event URLs while avoiding redundant `context.WithTimeout` wrapping in `HTTPSender.Send` (`1.86×` faster, `45 -> 23 allocs`). / 贯通 WebSocket 端到端零拷贝出站写路径（`transport.OwnedWebSocketMessageWriter`、`gnet.stateConn.WriteWebSocketMessageOwned` 及 `gateway/core` `encodeAndWrite`/`writeImmediateFrame`）并深度优化异步 Webhook 出站编码、gzip 压缩、HMAC 签名与 HTTP 发送（`internal/runtime/webhook`）：将 `wkproto`、`jsonrpc` 与 `wsmux` 的池化 `EncodeOwned` 直接接入 gnet `AsyncWritev` 完成回调生命周期（完整保持背压、关闭栅栏与模糊触发错误下的所有权与 FIFO 语义），使 JSON-RPC 与 WKProto 的 WebSocket 下行编码与成帧均降至 `0 B / 0 allocs`（`wkproto` 1.5 KB `RECV` 提速 2.45 倍、`jsonrpc` `SENDACK` 提速 1.44 倍），同步修复 `WriteOwned` 在 WebSocket 传输上的 releaser 释放并让 `PONG`/`CONNACK` 即时回复走 `EncodeOwned`；为 `msg.offline` 的 `compress_to_uids` 池化 `*gzip.Writer` 与有界临时缓冲（`BuildOffline_512_Compressed` 由 `827 KB / 32 allocs` 降至 `3.6 KB / 1 alloc`，内存降 99.6%、提速 1.54 倍）；通过 256 字节安全字符查表实现 `msg.notify`、`msg.offline`、`user.onlinestatus` 与 `user.session.status` 免反射直写编码（百条 `msg.notify` 提速 3.17 倍、`203 → 1 alloc`，128 条 `user.session.status` 提速 3.57 倍，512 条 `user.onlinestatus` 提速 1.96 倍）；池化按密钥缓存的 HMAC-SHA256 实例与缓冲区并预规范化 MIME 请求头键（`SignPayload_4KB` `12 → 1 alloc`、字节降 89.5%）；并在 `HTTPSender.Send` 中缓存按事件预解析的 `*url.URL` 及避免重复 `context.WithTimeout` 包装（提速 1.86 倍、`45 → 23 allocs`）。

- Optimize HTTP/JSON-RPC ingress codecs, WebSocket protocol muxing, send-permission caching, and group subscriber/permission metadata hot paths: add direct zero-reflection JSON-RPC encoding (`AppendEncoded`, `AppendEncodedFrame`, and pooled `EncodeOwned` at `0 B / 0 allocs`, fixing redundant Base64 encoding on JSON object `RECV` payloads and cutting `RECV` JSON encode latency by 5.3×–6.9× and `SENDACK` by 9.6×–13.5×) and single-pass RFC-8259 fast decoding (`DecodeFrameBytes` + `DecodeInto`, cutting JSON-RPC `SEND` decode by 3.8× / -91% bytes / -88% allocs and `PING` by 3.5× / -96% bytes); stop rewriting `SessionValueProtocolName` on every selected WebSocket frame in `wsmux.Adapter` and delegate `DecodeInto`/`EncodeOwned` (`wkproto` selected decode -31% latency / -43% bytes); encode HTTP `/channel/messagesync`, `/channel/messagesyncbatch`, and `/message/send` responses directly into pooled/stack JSON buffers without intermediate DTO slices (`HandleChannelMessageSync100` 3.3× faster / -90% bytes / -64% allocs, plus stack hex UUID generation and zero-alloc `AppendLegacyReadClientMsgNo`); switch `permissionCache` to `sync.RWMutex` with single-lock batch `readBatch`/`putBatch` (`-34%` parallel batch latency, skipping write locks on steady-state hits and skipping backend calls on zero misses); and optimize `pkg/db/meta` subscriber and permission-snapshot paths via stack-key `ViewKeyValue`/`ViewIter`, zero-copy `rowcodec.UnwrapBorrowed`/`BorrowedScanner` and `WrapTo`, `engine.DB.Exists`, `slices.Sort`/`Compact` UID normalization, token-skipping `decodeUserSendPolicy`, and ping-pong `SetBounds` iterator reuse in `ReadPermissionSnapshot` (`ListSubscribersPage_256` 3.9× faster / -92% bytes / `2,057 -> 7 allocs`, `ReadPermissionSnapshot_32` 1.6× faster / `119 -> 19 allocs`, `WriteBatchAddSubscribers_128_existing` -85% bytes / `448 -> 51 allocs`). / 优化 HTTP/JSON-RPC 入口编解码、WebSocket 协议复用、发送权限缓存与群订阅者/权限快照元数据热路径：新增免反射 JSON-RPC 直写编码（`AppendEncoded`、`AppendEncodedFrame` 与 `0 B / 0 allocs` 池化 `EncodeOwned`，消除 JSON 对象 `RECV` 载荷的冗余 Base64 编码，使 `RECV` 编码提速 5.3–6.9 倍、`SENDACK` 提速 9.6–13.5 倍）与单遍 RFC-8259 快路径解码（`DecodeFrameBytes` 与 `DecodeInto`，使 JSON-RPC `SEND` 解码提速 3.8 倍、字节降 91%、分配降 88%，`PING` 提速 3.5 倍、字节降 96%）；在 `wsmux.Adapter` 中仅于首帧写入 `SessionValueProtocolName` 并向下透传 `DecodeInto`/`EncodeOwned`（`wkproto` 选定后解码耗时降 31%、字节降 43%）；为 HTTP `/channel/messagesync`、`/channel/messagesyncbatch` 与 `/message/send` 改为池化/栈缓冲直写 JSON 响应，消除中间 DTO 切片拷贝（百条消息同步提速 3.3 倍、内存降 90%、分配降 64%，配合栈上 UUID 十六进制格式化与零分配 `AppendLegacyReadClientMsgNo`）；将 `permissionCache` 改为 `sync.RWMutex` 并新增单次加锁批量 `readBatch`/`putBatch`（并发批读耗时降 34%，稳态命中免写锁且零未命中直接短路）；在 `pkg/db/meta` 中通过栈键 `ViewKeyValue`/`ViewIter`、零拷贝 `rowcodec.UnwrapBorrowed`/`BorrowedScanner` 与 `WrapTo`、`engine.DB.Exists`、`slices.Sort`/`Compact` 成员去重、免 Token 拷贝的 `decodeUserSendPolicy` 及 `ReadPermissionSnapshot` 乒乓缓冲 `SetBounds` 迭代器复用，使 `ListSubscribersPage_256` 提速 3.9 倍（内存降 92%、`2,057 → 7 allocs`）、`ReadPermissionSnapshot_32` 提速 1.6 倍（`119 → 19 allocs`）、`WriteBatchAddSubscribers_128_existing` 内存降 85%（`448 → 51 allocs`）。

- Optimize high-concurrency connection activation (`CONNECT`), heartbeat (`PING`/`PONG`), owner-local activity tracking (`online.Registry`), periodic touch flushing (`presenceTouchWorker`), authority directory updates/expiry (`presence.Directory`), gateway idle tracking (`idleTracker`), and presence RPC codecs: update existing active routes in-place in `presence.Directory` (`touchLocked`/`upsertActiveLocked`, cutting same-second 256-route touches to `0 B / 0 allocs` and `-82.5%` latency, advancing-second touches by `-97.0%` allocs and `-56.3%` latency), replace `container/heap` boxing with typed `expiryBucketHeap` methods and rotate legacy `recoveryGeneration` once per expired slot pass (cutting 100K-route `ExpireRoutesDue` from `100,000` allocs to `1 alloc` and `-19.5%` latency), and make non-conflicting multi-device `conflictsLocked` zero-allocation; add a `[256]` lock-free fast-slot table, read-lock/shard-only `MarkTouched` fast path (`-84.5%` same-second latency), atomic `dirtyCount` idle short-circuit (`DrainTouched/empty` `57 KB -> 0 B`, `2,889 ns -> 1 ns`), and O(1) `dirtyHead` cursor in `online.Registry`; pack `presenceTouchWorker.flushOnce` groups into flat backing slices with stack slot indexing and index-aligned UID resolution (cutting 512-route flush from `440 KB / 1,054 allocs` to `151 KB / 6 allocs` and `-69.3%` latency); add zero-clone `Node.GetLocalPresenceGenerationClaim` for `PresenceAuthorityClient.observedGeneration`; pre-size `presence_codec` and `presence_generation_codec` wire frames exactly (`-72%` to `-98%` bytes); move `idleTracker` heap positions intrusively into `sessionState` padding (`0` extra bytes per session, `-63.1%` touch latency, `-74 KB` per 1,024 enabled sessions); collapse `CONNECT` session hot-value writes into a single copy-on-write snapshot via `session.SetValues` (`10 -> 2 allocs`, `-80.7%` bytes); reuse an immutable `sharedPongPacket` on `PING` (`0 B / 0 allocs`); and switch `wkprotoenc.NegotiateServerSession` to direct `crypto/ecdh.X25519` with stack base64/MD5 derivation (halving handshake CPU time and allocations). / 优化高并发建连认证（`CONNECT`）、心跳（`PING`/`PONG`）、Owner 本地活跃追踪（`online.Registry`）、周期性活跃批刷新（`presenceTouchWorker`）、权威目录续期/过期（`presence.Directory`）、网关空闲超时追踪（`idleTracker`）及 Presence 节点间 RPC 编解码：在 `presence.Directory` 中改为就地更新已存在活跃路由（256 路由同秒续期降至 `0 B / 0 allocs`、耗时 -82.5%，跨秒分配 -97.0%、耗时 -56.3%），以无装箱类型堆替换 `container/heap` 并按槽单次轮转旧版 `recoveryGeneration`（10 万路由集中过期由 `100,000 allocs` 降至 `1 alloc`、耗时 -19.5%），同时使无冲突多端注册 `conflictsLocked` 零分配；在 `online.Registry` 中新增 256 槽无锁快路径表、同秒读锁/单分片 `MarkTouched` 快路径（耗时 -84.5%）、原子 `dirtyCount` 空轮询短路（`DrainTouched/empty` 由 `57 KB / 2,889 ns` 降至 `0 B / 1 ns`）与 O(1) `dirtyHead` 游标；在 `presenceTouchWorker.flushOnce` 中通过索引对齐的 UID 映射、栈上槽位索引与单段连续底层切片打包，将 512 路由批刷新由 `440 KB / 1,054 allocs` 降至 `151 KB / 6 allocs`、耗时 -69.3%；新增免切片克隆的 `Node.GetLocalPresenceGenerationClaim` 供 `PresenceAuthorityClient.observedGeneration` 调用；为 `presence_codec` 与 `presence_generation_codec` 计算精确线长（分配字节降低 72%–98%）；将 `idleTracker` 堆位置侵入式嵌入 `sessionState` 现有对齐空洞（单会话 0 字节增量、`touch` 耗时 -63.1%、千会话启用空闲监控节省 74 KB）；通过 `session.SetValues` 将 `CONNECT` 热值写入合并为单次 COW 快照（`10 -> 2 allocs`、字节 -80.7%）；在 `PING` 回复中复用不可变 `sharedPongPacket`（`0 B / 0 allocs`）；并将 `wkprotoenc.NegotiateServerSession` 切至 `crypto/ecdh.X25519` 配合栈上 base64/MD5 派生，使加密握手 CPU 耗时与分配次数减半。

- Continue Online Delivery and cross-node `RECV` fanout optimization (Round 2): add optional `PreparedSessionWriter` / `LocalSessionWriter.PrepareEvent` to share one embedded immutable `*frame.RecvPacket`, command-suffix strip, and timestamp across all recipients of non-person/non-thread batches (while keeping per-recipient peer views for Person/Thread channels and exact stale/overflow semantics); add end-to-end caller-buffered `EndpointsByTargetsInto` across `presence.Directory`, `PresenceDirectoryAuthority`, `PresenceAuthorityClient`, `presence.App`, `PresenceResolver`, and `delivery.Runtime.processPlan` backed by bounded cleared pools (`presenceLookupScratch` and `planProcessScratch`); avoid forcing lazy `context.Done()` channel allocations in `internal/infra/cluster.contextError`; skip unused `result.Accepted`/`result.Dropped` slice allocations on internal local pushes (`routeOwnerPush`), narrow `delivery.Runtime.ackMu` to `AckObserver` publication so sharded `AckTracker` mutations run concurrently across all shards, and pool drained `*orderedPlanChannel` nodes in `orderedPlanQueue`; and encode/decode canonical `onlinedelivery.OwnerPush` / `OwnerPushResult` directly in `internal/access/node` with exact pre-sized wire buffers and ephemeral string arenas (plus pre-sized `presence_codec` target-batch buffers), cutting `CloudMedium` delivery from `75,974 B / 69 allocs` to **`770 B / 5 allocs`** (-99.0% bytes, -92.8% allocs, -21.1% latency) and 64-route cross-node delivery RPC loopback from `51,488 B / 283 allocs` to **`18,742 B / 72 allocs`** (-63.6% bytes, -74.6% allocs, -46.0% latency). / 推进在线投递（Online Delivery）与跨节点 `RECV` 下行扇出二期优化：新增可选 `PreparedSessionWriter` / `LocalSessionWriter.PrepareEvent`，对群聊等非单聊/非 Thread 批次复用单个内嵌不可变 `*frame.RecvPacket`、一次命令后缀剥离与一次时间戳采集（单聊与 Thread 仍保留逐接收者视图及一致的过期/溢出语义）；贯通 `presence.Directory`、`PresenceDirectoryAuthority`、`PresenceAuthorityClient`、`presence.App`、`PresenceResolver` 与 `delivery.Runtime.processPlan` 的端到端缓冲复用接口 `EndpointsByTargetsInto` 及有界清空对象池（`presenceLookupScratch`、`planProcessScratch`）；将 `internal/infra/cluster.contextError` 改为 `ctx.Err()` 避免惰性分配 `Done()` 通道；在本地内部投递 `routeOwnerPush` 中跳过未消费的 `result.Accepted`/`Dropped` 切片构造，将 `delivery.Runtime.ackMu` 收缩至仅保护 `AckObserver` 发布以释放 `AckTracker` 全分片并行能力，并在 `orderedPlanQueue` 中为已排空 `*orderedPlanChannel` 增加有界清空复用链表；在 `internal/access/node` 中直接以精确预估缓冲与临时字符串内存池编解码标准 `onlinedelivery.OwnerPush`/`OwnerPushResult`（同步预估 `presence_codec` 批量查询编码容量），使 `CloudMedium` 在线投递由 `75,974 B / 69 allocs` 进一步降至 **`770 B / 5 allocs`**（字节 -99.0%、分配 -92.8%、耗时 -21.1%），64 路跨节点投递 RPC 环回由 `51,488 B / 283 allocs` 降至 **`18,742 B / 72 allocs`**（字节 -63.6%、分配 -74.6%、耗时 -46.0%）。

- Reduce heap allocations and improve fanout throughput across the Online Delivery, Presence lookup, and encrypted `RECV` gateway write paths: pack `PresenceResolver.EndpointsByTargets` UID and route slices into single capacity-capped flat backing buffers (cutting 52% of delivery allocations), share one growing route backing slice across shards in `presence.Directory.EndpointsByTargets` with stack-backed shard indexing and a single-group fast path, and eliminate redundant result-slice copies and closure allocations on the single-leader fast path in `PresenceAuthorityClient.endpointsByTargetsOnce` (`0 allocs/op`); replace per-session `map[uint64]struct{}` churn in `AckTracker` with an inline 4-entry `ackSessionMessages` set and caller-provided token slice (`bindBatchInto`, dropping 256-route batch allocations from 514 to 1); eliminate eager per-route `PlanFailureSample` maps in `delivery.Runtime.processPlan` (reconstructing exact failure samples lazily on error only), group routes with stack inline owner buckets and a flat backing slice plus a single-owner fast path, pool `ownerPushScratch` with open-addressed duplicate checks in `pushOwnerLocal`, and use pooled inline offline UID dedup + lazy exact-cap slices in `appendOfflineUIDs`/`notifyOfflineSafely`; store pointer wrappers in `wkprotoenc.msgKeyScratchPool` (removing slice-header boxing on every encrypted SEND/RECV) and add `SealRecvPacketWithCryptoInto` wired into `wkproto.Adapter.EncodeOwned`, cutting `CloudMedium` delivery allocations by 86% (`522 -> 71 allocs/op`), latency by 35%, 100K-recipient fanout time by 67% (`3.0x` faster), and `SealRecvPacket` allocations by 50%. / 削减在线投递（Online Delivery）、Presence 路由查询及网关加密 `RECV` 下行写路径的堆内存分配并提升扇出吞吐：将 `PresenceResolver.EndpointsByTargets` 的 UID 与路由切片合并为带容量隔离的单段连续底层缓冲（消除约 52% 投递分配对象），在 `presence.Directory.EndpointsByTargets` 中以栈上分片索引、单分组快路径与跨分片共享增长切片减少每分片小切片分配，并在 `PresenceAuthorityClient.endpointsByTargetsOnce` 单 Leader 快路径上消除冗余结果切片拷贝与闭包分配（`0 allocs/op`）；将 `AckTracker` 的按会话 `map[uint64]struct{}` 改为 4 槽内联集合 `ackSessionMessages` 并配合可复用令牌切片 `bindBatchInto`（256 路批绑定由 514 allocs 降至 1 alloc）；在 `delivery.Runtime.processPlan` 中移除热路径无条件构建的 `groupedSamples`（仅在错误路径按需精确重建失败样本），采用栈上内联 Owner 桶、连续路由切片与单 Owner 快路径，在 `pushOwnerLocal` 中池化 `ownerPushScratch` 与开放寻址去重表，并优化 `appendOfflineUIDs`/`notifyOfflineSafely` 为池化内联去重与惰性预分配直传；将 `wkprotoenc.msgKeyScratchPool` 改为指针包装（消除每次加密 SEND/RECV 的切片头装箱），新增 `SealRecvPacketWithCryptoInto` 接入 `wkproto.Adapter.EncodeOwned`；使 `CloudMedium` 在线投递分配对象降低 86%（`522 → 71 allocs/op`）、耗时降低 35%，10 万接收者扇出提速 3.0 倍（`-81%` 字节），加密 `SealRecvPacket` 分配减半且耗时降 26%。

- Continue SEND write-path Round 3 allocation and byte reductions across quorum replication, message storage compatibility, node transport, Controller/Multi-Raft/metrics, and gateway/client writes: remove redundant payload/metadata clones in `encodeRecordsForMessageDB`, add borrowed compatibility decoding (`decodeCompatibilityRecordPayloadBorrowed`) and value-embedded `Checkpoint` fields in `pkg/db/message` (`preparedCommitRows`/`preparedCommitMutation`), pool follower exchange and `peerBatcher` drain scratch slices (`HandleInto`/`DecodeExchangeBatchInto`/`DecodeExchangeBatchResultInto`/`ExchangeInto`), encode `QuorumPeerLink` origin prefix + batch in one buffer (`AppendExchangeBatch`), and skip map allocations for small `ExchangeServer` batches (`<= 8` items); replace closure/slice-boxing `SlabPool` leases with generation-fenced ABA-free `PooledBufferState` and add zero-allocation header/buffer scratch paths (`EncodeHeaderInto`/`ReadFrameInto`/`WriteFramesWithScratch`) in `pkg/transport`; pool `batchTransport` in `multiraft.Runtime.StepBatch`/`ReadBarriers` and `[]Envelope` in `slotRaftBatchHandler.HandleRPC`; reuse sequential `applyScheduler` batch/index scratch buffers, skip `ClusterState.Clone` in `Validate`/`Checksum` when already normalized (`isNormalized`), guard no-op `publishPresenceSnapshot`/`publishPresenceCutAt` allocations, lazily cache `"ok"`/`"err"` handles in `ControllerMetrics.ObserveControllerRaftStepEnqueue`, and add a zero-allocation canonical fast path in `channelid.NormalizePersonChannel`; add `WKProto.EncodeFrameInto` + pooled `wkproto.Adapter.EncodeOwned` wired into gnet's existing `outboundWrite` completion lifecycle (`transport.OwnedWriter`), and eliminate per-ACK packet/channel/closure escapes in `pkg/client` (`writeKindRecvack`, pooled control/cancel channels, `writeDataWithDeadline`, pointer-indexed `writeBatch`), cutting per-SEND memory by an additional 28.5% B/op · 15.8% allocs on `channel-append`, 21.0% B/op · 21.0% allocs on `tcp-sendack`, and 29.7% B/op · 18.6% allocs on three-node `mixed-send`. / 推进 SEND 写路径三期内存与分配字节深度优化，覆盖多数派复制、消息存储兼容层、节点间传输、Controller/Multi-Raft/指标及网关与客户端写出路径：移除 `encodeRecordsForMessageDB` 冗余载荷/元数据拷贝，在 `pkg/db/message` 新增借用式兼容解码（`decodeCompatibilityRecordPayloadBorrowed`）并将 `preparedCommitRows`/`preparedCommitMutation` 中的 `Checkpoint` 改为值内联；在 `pkg/channel/replication` 与 `pkg/cluster/channels` 中池化 `peerBatcher` 消费与 `ExchangeServer` 编解码/处理缓冲（`HandleInto`/`DecodeExchangeBatchInto`/`DecodeExchangeBatchResultInto`/`ExchangeInto`）、以 `AppendExchangeBatch` 将节点前缀与请求体单缓冲直编，并为小批量（`<= 8`）跳过校验 map；在 `pkg/transport` 中以代际防 ABA 的 `PooledBufferState` 消除 `SlabPool` 闭包与切片装箱分配，并新增 `EncodeHeaderInto`/`ReadFrameInto`/`WriteFramesWithScratch` 消除帧头与 `net.Buffers` 逃逸；池化 `multiraft.Runtime.StepBatch`/`ReadBarriers` 的 `batchTransport` 与 `slotRaftBatchHandler` 的 `[]Envelope`；复用 `applyScheduler` 顺序批处理切片、在 `ClusterState.Validate`/`Checksum` 中对已规范化状态跳过深拷贝（`isNormalized`）、在 `publishPresenceSnapshot`/`publishPresenceCutAt` 分配前增加无变更守卫、惰性缓存 `ControllerMetrics.ObserveControllerRaftStepEnqueue` 的 `"ok"`/`"err"` 句柄，并为 `channelid.NormalizePersonChannel` 增加已规范输入的零分配快路径；新增 `WKProto.EncodeFrameInto` 与接入 gnet `outboundWrite` 完成回调生命周期的池化 `wkproto.Adapter.EncodeOwned`（`transport.OwnedWriter`），并在 `pkg/client` 中通过内联 `writeKindRecvack`、池化控制/取消通道、`writeDataWithDeadline` 及指针索引 `writeBatch` 消除每 ACK 堆逃逸；在二期基础上进一步降低每 SEND 分配 28.5% 字节/15.8% 对象（`channel-append`）、21.0% 字节/21.0% 对象（`tcp-sendack`）与 29.7% 字节/18.6% 对象（三节点 `mixed-send`）。

- Continue SEND write-path allocation reductions across Multi-Raft Slot status/stepping, cluster hash-slot routing, quorum replication callbacks/codec, message DB recovery/batching, and gateway ingress decoding: add zero-allocation `multiraft.Runtime.LeaderSummary` for `defaultSlotProposer.IsLocalLeader` and `defaultSlotStatuses` (avoiding `ConfState`/`Progress` clones), defer `&storageWork` allocation until `hasAppend || hasApply` and pass concrete `*batchTransport` in `processReadyWithBatch` so `StepBatch`/`ReadBarriers` stay stack-backed, add scalar `Node.RouteAuthorityHashSlot` (used by `internal/app` 256-slot presence/restore loops) and remove duplicate `Peers` cloning in `convertRoute`; pool `peerCallbackEnvelope` and inline-backed `peerCallbackQueue` in `pkg/channel/replication`, reuse `drainTarget` scratch buffers, skip aligned `byID` response maps, decode strings directly in `exchangeCursor.string` without intermediate `[]byte` copies, and compute `appendProposalCommandID` on a 256-byte stack buffer; switch `ChannelLog.recoverLEO` to O(1) reverse `engine.ViewIter` + `KeyView`, switch `loadCheckpoint`/`mqttActivationCheckpoint` to `appendSystemPrefix` + `engine.View`, and add a single-item fast path in `StoreAppendBatch`; eliminate `frame.Framer` interface boxing in `WKProto.DecodeFrame` via `packetFramerDecodeTable`, add `wkproto.Adapter.DecodeInto` backed by `sessionState.decodeBuf`, cache `sessionState.closeSessionFn` in `dispatcher.context`, precompute `actorPressureSource` strings, and rewind `connState.queue` to an inline `[4]connEvent` buffer when drained, reducing per-SEND allocations by an additional 13% on `channel-append`, 20% on `tcp-sendack`, and 8% on three-node `mixed-send`. / 持续推进 SEND 写路径二期内存分配优化，覆盖 Multi-Raft Slot 状态/推进、集群 hash-slot 路由、多数派复制回调与编解码、消息存储恢复与批提交、以及网关入站解码：新增零分配 `multiraft.Runtime.LeaderSummary` 供 `defaultSlotProposer.IsLocalLeader` 与 `defaultSlotStatuses` 使用（避免 `ConfState`/`Progress` 深拷贝），将 `processReadyWithBatch` 中的 `&storageWork` 延迟至实际存在 append/apply 时分配并直传具体 `*batchTransport` 使 `StepBatch`/`ReadBarriers` 留在栈上，新增标量 `Node.RouteAuthorityHashSlot`（供 `internal/app` 256-slot 遍历路径免切片拷贝调用）并消除 `convertRoute` 的二次 `Peers` 拷贝；在 `pkg/channel/replication` 中池化 `peerCallbackEnvelope` 与内联 4 槽 `peerCallbackQueue`、复用 `drainTarget` 切片缓冲、为顺序对齐响应跳过 `byID` map、在 `exchangeCursor.string` 中直切零中间切片解码字符串，并将 `appendProposalCommandID` 改写为 256 字节栈缓冲 `sha256.Sum256`；将 `ChannelLog.recoverLEO` 改为 O(1) 逆序 `engine.ViewIter` + `KeyView`、`loadCheckpoint`/`mqttActivationCheckpoint` 切换至 `appendSystemPrefix` + `engine.View`，并为 `StoreAppendBatch` 增加单条快路径；通过 `packetFramerDecodeTable` 消除 `WKProto.DecodeFrame` 的 `frame.Framer` 接口装箱，新增复用 `sessionState.decodeBuf` 的 `wkproto.Adapter.DecodeInto`，在 `sessionState` 缓存 `closeSessionFn` 消除每帧闭包分配，预计算 `actorPressureSource` 标签表并使 `connState.queue` 排空后回绕至内联 `[4]connEvent` 缓冲；在一期基础上进一步降低每 SEND 分配对象 13%（`channel-append`）、20%（`tcp-sendack`）与 8%（三节点 `mixed-send`）。

- Optimize high-concurrency SEND write-path allocations across protocol encoding, gateway dispatch, quorum replication, message storage commit, slot FSM, and hot metrics: eliminate `bytes.NewBuffer` / `Encoder` heap escapes in `pkg/protocol/codec` (`EncodeFrame` direct buffer path and `*bytes.Buffer` fast path in `WriteFrame`, cutting `BenchmarkRecvEncodeFrame` latency by 50% and allocations from 10 to 1); add `WriteFrameWithMeta` on gateway sessions so `types.Context.WriteFrame` avoids per-frame `WithReplyToken` option and `OutboundMeta` heap allocations (`0 allocs/op`); add a 2 KiB stack buffer fast path, bounded 64 KiB pooled buffer path, and allocation-free `VerifyProposalManifest` in `pkg/quorumlog`, pre-size `EncodeExchangeBatch`/`EncodeExchangeBatchResult` buffers, and skip unchanged `Replicas`/`ISR` copies in `ChannelState.ApplyMeta`; optimize `pkg/db/message` commits via a static `globalMessageIDIndexPrefixBytes` + `batch.SetDeferred` for global message-ID index rows, a single contiguous `prefixArena` in `appendKeyCache`, zero-copy `appendSystemPrefix` + `engine.View` / stack value encoders for checkpoints, proposals, entry identities, authority promises, and MQTT checks, lazy `appendValidationSeen.messageIDs`, and single-channel fast paths (`storeAppendSingleOwner` / `newSingleCommitOwnership`) avoiding per-commit maps and slice sorts; cache `recoveryOwnership` SHA-256 digests and avoid `ownedHashSlotList` copies when no delta slots exist in `pkg/slot/fsm`; replace `sort.Slice` with generic `slices.Sort`/`slices.SortFunc` in `pkg/controller/state` and `pkg/cluster`; and lazily cache hot SEND-path Prometheus child handles in `pkg/metrics` (`ControllerMetrics`, `MessageMetrics`, `StorageMetrics`, `ChannelAppendMetrics`, `ChannelRuntimeMetrics`, `0 allocs/op` steady-state), reducing per-SEND allocations by 29% on `channel-append`, 27% on `tcp-sendack`, and 17% on three-node `mixed-send`. / 优化高并发 SEND 写路径上协议编解码、网关派发、多数派复制、消息存储提交、Slot FSM 与高频指标的内存分配开销：消除 `pkg/protocol/codec` 中 `EncodeFrame`/`WriteFrame` 的 `bytes.NewBuffer` 与 `Encoder` 堆逃逸（`BenchmarkRecvEncodeFrame` 耗时降 50%、分配对象由 10 降至 1）；为网关会话新增 `WriteFrameWithMeta` 并由 `types.Context.WriteFrame` 直调，消除每帧 `WithReplyToken` 选项与 `OutboundMeta` 堆分配（`0 allocs/op`）；在 `pkg/quorumlog` 中引入 2 KiB 栈缓冲与 64 KiB 有界缓冲池摘要路径以及无切片分配的 `VerifyProposalManifest`，为复制编解码 `EncodeExchangeBatch`/`EncodeExchangeBatchResult` 预估精确容量，并在 `ChannelState.ApplyMeta` 中跳过未变更的 `Replicas`/`ISR` 拷贝（双变更时单切片打包）；在 `pkg/db/message` 提交路径上采用静态 `globalMessageIDIndexPrefixBytes` + `batch.SetDeferred` 写入全局消息 ID 索引、`appendKeyCache` 五前缀单段 `prefixArena` 打包、零分配 `appendSystemPrefix` + `engine.View` 与栈值缓冲编码（覆盖 checkpoint、proposal、entry identity、authority promise 与 MQTT 校验）、惰性 `appendValidationSeen.messageIDs` 以及单频道免 map/切片提交快路径（`storeAppendSingleOwner`/`newSingleCommitOwnership`）；在 `pkg/slot/fsm` 中缓存 `recoveryOwnership` SHA-256 摘要并在无迁移增量 Slot 时直接复用 `ownedHashSlotList`；将 `pkg/controller/state` 与 `pkg/cluster` 中的 `sort.Slice` 替换为泛型 `slices.Sort`/`slices.SortFunc`；并在 `pkg/metrics` 中惰性缓存 SEND 写路径高频 Prometheus 子句柄（稳态 `0 allocs/op` 且不改变冷启动零序列），使三线基准每 SEND 分配对象分别降低 29%（`channel-append`）、27%（`tcp-sendack`）与 17%（三节点 `mixed-send`）。

- Batch persisted message scans, pre-cache hot `ConversationMetrics` Prometheus handles, and trim remaining per-request heap churn on `/conversation/list` and `/conversation/sync`: add `MessageDB.ReadPersistedMessagesBatch` / `channelstore.PersistedMessageBatchReader` so batched persisted message tail scans share one registry lock, one Pebble snapshot, and one reusable iterator (`SetBounds`) across all warm/active local channels while streaming directly into `[]channel.Message` and reusing consecutive `FromUID` strings across rows and channels (cutting 33-channel scan latency by 25%, bytes by 64%, and allocations by 38%); pre-bind `persistedReadMetrics` and `membershipMutationRows` handles and lazily cache `ObserveDirectoryList` / `ObserveHydrationBatch` handles via `atomic.Pointer` (`0 allocs/op` steady-state without changing cold zero-series output); remove eager `label + " presence"` string concatenations in `pkg/cluster/channels` binary codec (`readSliceHeader`, `readOptionalBytes`); add direct scalar read-route projection (`BatchResolveChannelReadMetas`) to avoid allocating intermediate `[]channels.RuntimeMetaReadResult` slices; switch encode-only single-slot permission RPCs and read-only runtime-meta fallback slots to `GetChannelRuntimeMetaReadOnly`; and switch `ListUserChannelMembershipPage` to a single shared Pebble snapshot, one bounded primary-row `SeekGE` iterator, and a single contiguous `ChannelID` arena (cutting 100-row scan latency by 50% and allocations by 76%). / 批量化持久化消息扫描、预缓存高频 `ConversationMetrics` 指标句柄并消除 `/conversation/list` 与 `/conversation/sync` 剩余高频堆分配：新增 `MessageDB.ReadPersistedMessagesBatch` 与 `channelstore.PersistedMessageBatchReader`，使批量持久化消息扫描在同批次温/活跃频道间共享单次注册表锁、单次 Pebble Snapshot 与单个可复用 `SetBounds` 迭代器，同时直接流式写入 `[]channel.Message` 并在行间与频道间零分配复用连续 `FromUID`（33 频道微基准耗时降 25%、分配字节降 64%、对象降 38%）；在 `pkg/metrics` 中为 `persistedReadMetrics`、`membershipMutationRows` 预绑定子句柄并通过 `atomic.Pointer` 惰性缓存 `ObserveDirectoryList`/`ObserveHydrationBatch` 句柄（稳态 `0 allocs/op` 且不改变冷启动零序列）；移除 `pkg/cluster/channels` 二进制解码器（`readSliceHeader`、`readOptionalBytes`）中的无条件字符串拼接；新增直投影接口 `BatchResolveChannelReadMetas` 消除中间 `[]channels.RuntimeMetaReadResult` 切片拷贝；为仅编码的单 Slot 权限 RPC 及只读元数据回退分支补齐 `GetChannelRuntimeMetaReadOnly`；并将 `ListUserChannelMembershipPage` 改写为单 Snapshot 共享、单范围裁剪主键 `SeekGE` 迭代器与单段连续 `ChannelID` 内存池（100 行扫描微基准耗时降 50%、分配对象降 76%）。

- Cut Pebble iterator, metadata-projection, Slot-proxy RPC, routing, and Controller state-clone overhead on high-QPS conversation and message-read paths: add `engine.Iter.SetBounds` and `engine.DB.ViewIter` (eliminating per-scan `pebbleIterOptions` copies) plus `MessageDB.ReadPersistedHeadsBatch` / `channelstore.PersistedHeadBatchReader` so batched persisted conversation head previews share one registry lock, one Pebble snapshot, and one reusable iterator (`SetBounds` + `Last` / unbounded `SeekGE`) across all warm/active local channels (cutting 33-channel batch latency by 39% and allocations by 41%); add read-only `Shard.GetChannelRuntimeMetaReadOnly` (borrowing cached immutable `Replicas`/`ISR` slices for RPC encode and persisted read routing), scalar `channels.ProjectPersistedReadMeta` / `SlotMetaSource.ResolveChannelReadMetas` (avoiding unused `ChannelKeyForID` and `[]ch.NodeID` allocations on persisted reads), and zero-alloc `matchesChannelKeyForID` in `meta_cache`; add string-hint reuse to `pkg/slot/proxy` permission-request, message-update-response, and membership-response decoders (and remove redundant membership slice copies); make unchanged `routing.Router.UpdateSlotLeaders` calls zero-allocation while sharing immutable placement maps on leader changes; and add zero-allocation `LocalBackupSessionEpoch` / `ManagerSessionEpoch` scalar readers so HTTP `X-WK-Content-Epoch` middleware no longer deep-clones full Controller `ClusterState` / `PresenceState` on every request. / 削减高并发会话与消息读路径上的 Pebble 迭代器、元数据投影、Slot 代理 RPC、路由表与 Controller 状态深拷贝开销：新增 `engine.Iter.SetBounds`、`engine.DB.ViewIter`（消除每次扫描的 `pebbleIterOptions` 堆拷贝）及 `MessageDB.ReadPersistedHeadsBatch` / `channelstore.PersistedHeadBatchReader`，使批量持久化会话头预览在同批次全部温/活跃频道间共享单次注册表锁、单次 Pebble Snapshot 与单个可复用迭代器（33 频道微基准耗时降 39%、分配对象降 41%）；新增只读 `Shard.GetChannelRuntimeMetaReadOnly`（RPC 编码与持久化读路由直接借用缓存不可变 `Replicas`/`ISR` 切片）、纯标量 `channels.ProjectPersistedReadMeta` / `SlotMetaSource.ResolveChannelReadMetas`（消除持久化读路径上未消费的 `ChannelKeyForID` 与 `[]ch.NodeID` 分配）及 `meta_cache` 零分配键校验；为 `pkg/slot/proxy` 的权限批请求、消息更新响应及成员列表响应补齐字符串复用并消除冗余成员切片拷贝；使无主变更时的 `routing.Router.UpdateSlotLeaders` 降至 0 分配且变更时共享不可变拓扑字段；并新增零分配 `LocalBackupSessionEpoch` / `ManagerSessionEpoch` 标量读取接口，消除 HTTP `X-WK-Content-Epoch` 中间件在每次请求上深拷贝完整 Controller `ClusterState` 与 `PresenceState` 的开销。

- Reduce message-scan, channel-RPC codec, and Slot-proxy heap allocations on high-QPS conversation and message-read paths: switch `pkg/db/message` forward/reverse message scans and `PersistedChannelView` latest-row reads to zero-copy `engine.Iter.KeyView`/`ValueView`, pooled key scratch buffers, prefix-based key decoding, and `rowcodec.Scanner.StringMatch` to reuse caller-known `ChannelID` strings; add streaming `ChannelStore.VisitMessagesBySeq` and wire `pkg/channel/store` `ReadCommitted` directly onto it to eliminate intermediate `[]messageRow` and `[]channelcompat.Message` slices; reuse known `ChannelID`/`ChannelKey`/`FromUID` strings during `pkg/cluster/channels` RPC response decoding (`decodeConversationHeadsResponseWithHints`, `decodeCommittedReadsResponseWithHints`), pre-size single-frame RPC requests, and replace leader grouping maps in `readMessageBatch` / `readConversationHeadsWithMetadata` with flat pre-counted buckets; and replace 12 escaping fixed-size grouping arrays in `pkg/slot/proxy` (`permission_node_rpc.go`, `runtime_meta_node_rpc.go`, `message_update_node_rpc.go`) with exact-sized packed slices and inline insertion sorts. / 削减高并发会话与消息读路径上 `pkg/db/message`、`pkg/cluster/channels` 与 `pkg/slot/proxy` 的热点堆内存分配：将 `pkg/db/message` 正/逆序消息扫描与 `PersistedChannelView` 最新行读取切换至零拷贝 `engine.Iter.KeyView`/`ValueView`、复用 key 缓冲池、基于前缀的零分配 key 解码以及复用已知 `ChannelID` 的 `rowcodec.Scanner.StringMatch`；新增流式 `ChannelStore.VisitMessagesBySeq` 并由 `pkg/channel/store` 的 `ReadCommitted` 直接流式消费，消除中间 `[]messageRow` 与 `[]channelcompat.Message` 切片；在 `pkg/cluster/channels` RPC 响应解码中零分配复用调用方已知 `ChannelID`、`ChannelKey` 及连续 `FromUID`，为请求帧做单次预估大小分配，并将 `readMessageBatch` / `readConversationHeadsWithMetadata` 中的 Leader 分组改为连续预计数扁平桶；同时消除 `pkg/slot/proxy` 三个节点批量 RPC 文件中 12 个逃逸到堆上的大定长数组，改用精确容量单切片打包与内联插入排序。

- Eliminate metadata storage, runtime-meta projection, and Slot-proxy RPC allocation churn on high-QPS conversation and message-update read paths: add zero-copy `engine.Snapshot.View` and `engine.Iter.KeyView`/`ValueView`, pre-allocate lock-free `fastShards` handles for the 256 standard hash slots in `pkg/db/meta`, switch hot key builders to exact pre-sized/stack buffers, make `GetChannel` cache hits zero-allocation (`0 B/op, 0 allocs/op`), add a direct activation-index scanner in `ListUserChannelMembershipPage` (cutting 100-row scan allocations by 88% and latency by 53%) and zero-copy `Snapshot.View` fast paths in `ReadMessageUpdatesBatch` (cutting 100-channel unedited batch allocations by 93%); pack `Replicas`/`ISR` slices with full-slice capacity isolation in `runtimeReadCache`, `ProjectRuntimeMeta`, and `pkg/slot/proxy` binary decoders while reusing caller-known `ChannelID` strings and stack-backed Slot/Node grouping; and pack per-channel ID lists into one flat backing slice in `Node.overlayMessageContent`. / 消除高并发会话与消息编辑读路径上 `pkg/db/meta`、`pkg/cluster/channels` 与 `pkg/slot/proxy` 的热点内存分配风暴：新增零拷贝 `engine.Snapshot.View` 与 `engine.Iter.KeyView`/`ValueView`，在 `pkg/db/meta` 中为标准 256 hash slot 预分配无锁 `fastShards` 句柄，改写高频 key 编码为定长/栈缓冲构建，使 `GetChannel` 缓存命中降至 `0 B/op · 0 allocs/op`；为 `ListUserChannelMembershipPage` 增加直接激活索引扫描（100 行扫描分配对象降 88%、耗时降 53%）并为 `ReadMessageUpdatesBatch` 接入复用闭包的快照 `View`（100 频道未编辑批次分配对象降 93%）；在 `runtimeReadCache`、`ProjectRuntimeMeta` 与 `pkg/slot/proxy` 二进制解码器中采用带容量隔离的单切片打包 `Replicas`/`ISR`、零分配复用已知 `ChannelID` 字符串及栈上 Slot/节点分组，并在 `Node.overlayMessageContent` 中以单段连续切片打包各频道消息 ID 列表。

- Eliminate reflection-based JSON marshaling and redundant payload deep copies on the `/conversation/list` and `/conversation/sync` hot paths: encode both HTTP responses directly from use-case results into bounded size-classed pooled `[]byte` buffers (`<= 2 MiB` retained) with byte-for-byte `encoding/json` parity (preserving `X-WK-Content-Epoch` restore fencing and write-error stage attribution); add explicit `OwnedHeadHydrator` and `OwnedLegacyMessageReader` ownership-transfer ports so concrete `*pkg/cluster.Node` read adapters transfer already-detached message payloads with contiguous `LastMessage` backing instead of cloning up to 3–4 times across `internal/infra/cluster`, `internal/usecase/conversation`, and `internal/access/api`; and reuse `ResolveChannelMetas` slices in place with direct forwarded persisted head reads in `pkg/cluster/channels`. / 消除 `/conversation/list` 与 `/conversation/sync` 热路径上的反射 JSON 序列化与多层冗余 payload 深拷贝：在 `internal/access/api` 中直接基于用例结果向有界分级复用 `[]byte` 缓冲池（单块保留上限 2 MiB）输出与 `encoding/json` 逐字节一致的 JSON 响应（完整保留 `X-WK-Content-Epoch` 恢复栅栏与写失败观测）；新增显式所有权转移端口 `OwnedHeadHydrator` 与 `OwnedLegacyMessageReader`，使生产 `*pkg/cluster.Node` 读适配器直接转移已独立的存储/RPC 载荷并使用连续 `LastMessage` 切片，避免跨 `infra/cluster`、`usecase/conversation`、`access/api` 的 3–4 次重复深拷贝；同时在 `pkg/cluster/channels` 中就地规范化 `ResolveChannelMetas` 切片并直写转发持久化会话头结果，100 会话 JSON 编码降至 `0 allocs/op` 且提速约 3 倍。

- Cut message-store registry churn and persisted conversation head-read allocations across `pkg/db`, `pkg/channel/store`, and `pkg/cluster`: replace `container/list` in `pkg/db/message` with an intrusive LRU warm cache plus bounded node reuse and pointer-transferred `durableProposalTail` (halving warm reacquisition allocs and shrinking bytes by 73% while preserving fresh mutable entries and independently closable leases); add zero-copy `engine.DB.View` / `ViewLastKey`, stack-allocated `rowcodec.BorrowedScanner`, zero-alloc `envelopeChecksum`, pooled key scratch buffers, and read-only `PersistedChannelView` / optional `PersistedHeadReader` for warm/active persisted conversation previews (falling back transparently on cold, stale-retention, or `SyncOnce` channels); and eliminate redundant metadata/request/result slice copies in `Node.readChannelConversationHeads` and `channels.Service.readConversationHeadsWithMetadata`. / 显著降低消息存储注册表租约抖动与持久化会话头读取的内存分配开销：将 `pkg/db/message` 温缓存队列由 `container/list` 重构为侵入式双向链表与有界节点复用，并将 `durableProposalTail` 改为指针转移（严格保持每次重新获取均创建全新可变 entry 与独立可关闭租约的同时，温重获取分配次数减半、字节数降低 73%）；新增零拷贝 `engine.DB.View` / `ViewLastKey`、栈上 `rowcodec.BorrowedScanner`、零分配 `envelopeChecksum`、key 缓冲池，以及面向温/活跃频道只读会话预览的 `PersistedChannelView` 与可选 `PersistedHeadReader` 端口（冷频道、retention 变更或含 `SyncOnce` 频道自动回退至标准 `ChannelStore` 路径）；同时消除 `Node.readChannelConversationHeads` 与 `channels.Service.readConversationHeadsWithMetadata` 中的冗余元数据与切片拷贝，100 频道持久化会话头读取单次内存分配降低 89%、耗时降低 43%。

- Reduce allocations and multi-Slot Raft overhead on the three-node SEND path: batch multi-Slot `RPCNodeSendPermissions` barriers through `ReadSlotBarriers` and share one Pebble snapshot plus batched pre/post route validation across barrier-passed local Slots in the envelope (preserving per-Slot authority, local-epoch ABA fencing, and failure isolation), replace per-read `json.Marshal` envelope-cost probing and index maps with zero-allocation sizing and a stack bitset, use stack-backed buffers for small `multiraft.Runtime.StepBatch`/`ReadBarriers` passes, and cache hot-path Prometheus child handles (`ChannelRuntimeMetrics.SetReactorMailboxDepth`, `ChannelAppendMetrics.SetWriterPressure`, `AntsPoolMetrics.SetUsage`, `SlotMetrics.SetApplyGap`/`ObserveReadBarrier`, `MessageMetrics.ObserveSendPermission*`) alongside precomputed `reactor_<id>` pool labels. / 优化三节点 SEND 写路径的内存分配与多 Slot Raft 开销：在 `RPCNodeSendPermissions` 多 Slot 批处理中接入 `ReadSlotBarriers` 合并出站心跳、在通过屏障的本地 Slot 间共享单次 Pebble Snapshot 与批处理前后路由校验（严格保留单 Slot 权威校验、本地 epoch ABA 栅栏与故障隔离），以零分配估算和栈上位图替代逐读 `json.Marshal` 探测与 map 去重，为小批量 `StepBatch`/`ReadBarriers` 使用栈上缓冲，并缓存高频 Prometheus 指标子句柄与 `reactor_<id>` 标签表，消除热路径上约 43% 的每 SEND 堆对象分配。

- Batch cross-Slot Raft `ReadIndex` heartbeats and replies deterministically with zero artificial delay or wire-protocol changes: group multi-chunk message-edit overlay rows by `(leader, slot)` before 200-record chunking, add `multiraft.Runtime.ReadBarriers` / `Node.ReadSlotBarriers` and `multiraft.Runtime.StepBatch` so multi-Slot authoritative reads and pure in-memory heartbeats coalesce into one `WKSRB1` `MsgSlotRaftBatch` frame per peer without waking `multiraft` workers, and eliminate per-`Send` grouping-map and intermediate marshal allocations in `networkSlotTransport.Send` via `MarshalToSizedBuffer`. / 在不引入人工延迟、不改动线协议且严格保持线性一致性的前提下，实现跨物理 Slot 的 Raft `ReadIndex` 心跳与应答确定性批处理：在消息编辑叠加（overlay）超过 200 条分块前按 `(leader, slot)` 对齐分组以消除跨分块重复 Slot 屏障；新增 `multiraft.Runtime.ReadBarriers` / `Node.ReadSlotBarriers` 与 `multiraft.Runtime.StepBatch`，使同节点多 Slot 权威读与纯内存心跳按对端合并为单个 `WKSRB1` `MsgSlotRaftBatch` 帧并就地推进，避免频繁唤醒 `multiraft` worker；同时通过栈上分组与 `MarshalToSizedBuffer` 消除 `networkSlotTransport.Send` 每次发送的映射表与中间序列化切片分配。

- Coalesce same-leader physical Slot reads in `pkg/slot/proxy` (`ReadMessageUpdatesBatch`, `ReadPermissionMetadataBatch`, and `ReadChannelRuntimeMetadataBatch`) into per-Leader-Node binary RPCs (`RPCNodeMessageUpdates`, `RPCNodePermissionMetadataBatch`, and `RPCNodeRuntimeMetadataBatch`), replacing `encoding/json` on the message-update read path, sharing one Pebble snapshot across barrier-passed local Slots in a node batch, and cutting redundant slice/pointer allocations during conversation metadata reads while retaining automatic per-Slot fallback on `ErrServiceNotFound` for zero-downtime rolling upgrades. / 将 `pkg/slot/proxy` 中按物理 Slot 扇出的三类高频批量读（`ReadMessageUpdatesBatch`、`ReadPermissionMetadataBatch`、`ReadChannelRuntimeMetadataBatch`）重构为按 Leader 节点聚合的二进制批处理 RPC（`RPCNodeMessageUpdates`、`RPCNodePermissionMetadataBatch`、`RPCNodeRuntimeMetadataBatch`），移除消息编辑读路径上的 `encoding/json` 编解码，在同一节点批次通过 ReadIndex 屏障的本地 Slot 间共享单次 Pebble Snapshot，并削减会话元数据读路径上的冗余切片与指针分配，同时保留对旧节点 `ErrServiceNotFound` 的按 Slot 自动降级兼容以支持平滑滚动升级。

- Slim down the published WuKongIM Docker runtime image by compiling `wukongim` and `wkcli` with `-trimpath` and `-ldflags "-s -w -buildid="` (matching native release packages while keeping Go runtime stack traces, `pprof` symbols, and build-info SBOM/vulnerability metadata intact), excluding internal `wkcloudsim` from the container image, and moving `wkanalysis` to a dedicated `analysis` Dockerfile target used by the local `docker-compose.yml` `analysis` profile. / 精简发布的 WuKongIM 生产 Docker 镜像体积：为镜像内的 `wukongim` 与 `wkcli` 统一启用 `-trimpath` 与 `-ldflags "-s -w -buildid="`（与原生安装包构建参数保持一致，保留 Go 运行时堆栈、`pprof` 符号及 SBOM/漏洞扫描所需的构建元数据），从生产镜像中移除内部 `wkcloudsim` 工具，并将 `wkanalysis` 拆分至专用的 `analysis` 构建阶段供本地 `docker-compose.yml` 的 `analysis` profile 使用。

### 🐛 Bug Fixes / 问题修复

- Fix a static-cluster `/readyz` startup and shutdown readiness race in `internal/app`: `readyzReport` previously returned `200 OK` as soon as cluster write routes were ready even though `App.Start` starts the HTTP API server before `a.gateway.Start()` finishes binding all configured gateway listeners (such as WKProto, WebSocket, and MQTT). Track configured gateway admission readiness via an atomic `gatewayReady` flag set after `a.gateway.Start()` and restore-maintenance fencing complete and cleared at `App.Stop` / startup rollback so `/readyz` returns `503` (`gateway not ready`) during gateway startup and shutdown without blocking on `lifecycleMu`. / 修复 `internal/app` 中静态集群 `/readyz` 在启动与停机阶段的就绪竞态：`App.Start` 先启动 HTTP API 服务再执行 `a.gateway.Start()`，此前 `readyzReport` 在集群写路由就绪后即返回 `200 OK`，可能在 WKProto/WebSocket/MQTT 等网关监听器尚未全部完成绑定前提前暴露就绪。现通过原子标志 `gatewayReady` 在 `a.gateway.Start()` 及恢复维护围栏完成后置位、并在 `App.Stop` 与启动回滚时立即复位，使 `/readyz` 在网关启动中与停机排空期间无锁返回 `503`（`gateway not ready`），避免阻塞在 `lifecycleMu` 上。

- Fix a durable-quorum channel pending-proposal livelock and retry-safety bug in `pkg/channel` (`replication`, `worker`, `reactor`): when a quorum commit round timed out or cancelled with an ambiguous durability outcome (`AppendOutcomeUnknown`), `quorumLog` retained `state.pending` (its original `CommandID`) and rejected subsequent appends carrying fresh `MessageID`/`CommandID` values with `channel: backpressured` indefinitely until channel eviction/reinstall; additionally, retrying an already-ambiguous `state.pending` could prematurely clear it if every voter in the retry round returned `AppendOutcomeDefinitelyNotWritten`. Add `PendingProposalResolver` (`ResolvePending` / `SubmitResolvePendingReceiver`) on `quorumLog` while preserving existing `Commit`/`SubmitCommit` `ErrBackpressured` contracts, ensure `resolveRoundLocked` only clears `state.pending` on unwritten votes for newly created rounds (`clearOnUnwritten`), add non-batched deferred `TaskQuorumResolvePending` execution on the `StoreAppend` worker pool, and drive demand-driven pending-proposal convergence in `pkg/channel/reactor` (with bounded exponential backoff up to `250ms`, `ErrStaleMeta`/`ErrNotReady` fencing, LEO/HW advancement, and lifecycle eviction guarding) before flushing newer queued appends. / 修复 `pkg/channel`（`replication`、`worker`、`reactor`）中多数派持久日志待决提案活锁及重试安全缺陷：当多数派提交轮次因本地或对端超时/取消产生未知持久化结果（`AppendOutcomeUnknown`）时，`quorumLog` 为共识安全保留旧 `CommandID` 的 `state.pending`，但上层后续重发与新消息均携带新 `MessageID`/`CommandID`，导致该频道持续返回 `channel: backpressured` 直至驱逐重装；同时在重试已有未知待决提案时，若重试轮次各节点均返回 `AppendOutcomeDefinitelyNotWritten`，原有逻辑可能过早清空 `state.pending`。本次在保持既有 `Commit`/`SubmitCommit` `ErrBackpressured` 契约不变的前提下，为 `quorumLog` 新增 `PendingProposalResolver`（`ResolvePending` / `SubmitResolvePendingReceiver`），限制 `resolveRoundLocked` 仅对首轮新建提案在确定未写入时清理 `state.pending`，在 `StoreAppend` 工作池新增非批处理延迟提交任务 `TaskQuorumResolvePending`，并在 `pkg/channel/reactor` 中引入按需触发的待决提案收敛流程（含最高 `250ms` 有界指数退避、`ErrStaleMeta`/`ErrNotReady` 元数据围栏、LEO/HW 推进与生命周期驱逐守卫），待原待决提案收敛后再推进队列中的新写入。

## [v3.2.1] - 2026-12-08

### 🐛 Bug Fixes / 问题修复

- Allow `pkg/cluster.Node.ReadMessageUpdatesBatch` and `Node.ReadPermissionMetadataBatchAuthoritative` (including conversation metadata batch reads) to perform one bounded fresh-route reread on `slot/proxy: stale read route` within the caller's context while foreground admission remains open, preventing concurrent Controller revision updates (such as background Presence generation claims or `EnsureChannelAuthorityPromise` activation) from surfacing spurious `503 unavailable` responses on `/channel/messageupdates` and message/conversation reads. / 为 `pkg/cluster.Node.ReadMessageUpdatesBatch` 及 `Node.ReadPermissionMetadataBatchAuthoritative`（含会话元数据批量读取）补齐与 MQTT 权威读一致的单次有界 `slot/proxy: stale read route` 刷新重读（沿用调用方上下文与前台门控），避免后台 Controller revision 推进（例如 Presence generation 认领或 `EnsureChannelAuthorityPromise` 激活）导致 `/channel/messageupdates` 及消息/会话读取偶发返回 `503 unavailable`。

- Preserve the typed `slot/proxy: stale read route` sentinel across remote authoritative Slot RPCs in `pkg/slot/proxy` (stopping immediately when the observed leader reports a stale route instead of probing followers) and allow `pkg/cluster.Node.ReadMQTTRecovery` to perform the same bounded single fresh-route reread as `Node.ReadMQTT` and `Node.GetChannelRuntimeMetaFresh`, preventing multi-node follower reads from failing with raw `remote_error: slot/proxy: stale read route` during concurrent Controller revision updates. / 在 `pkg/slot/proxy` 跨节点权威 Slot RPC 中保留类型化的 `slot/proxy: stale read route` 错误哨兵（在已知 Leader 返回路由过期时直接返回，不再无意义探测从节点），并为 `pkg/cluster.Node.ReadMQTTRecovery` 补齐与 `Node.ReadMQTT`、`Node.GetChannelRuntimeMetaFresh` 一致的单次有界刷新重读，避免多节点集群中从节点转发读取在 Controller revision 并发推进时直接返回原始 `remote_error: slot/proxy: stale read route`。

- Allow `pkg/cluster.Node.GetChannelRuntimeMetaFresh` to perform one fresh-route reread on a discarded `slot/proxy: stale read route` error within the caller's context (matching `Node.ReadMQTT`), preventing background Controller revision updates such as `EnsureChannelAuthorityPromise` activation from causing spurious unconfirmed MQTT subscription establishments. / 为 `pkg/cluster.Node.GetChannelRuntimeMetaFresh` 补齐与 `Node.ReadMQTT` 一致的单次 `slot/proxy: stale read route` 刷新重读（沿用调用方上下文与前台门控），避免后台 Controller revision 推进（例如 `EnsureChannelAuthorityPromise` 单向激活）导致 MQTT 订阅建立偶发返回未确认错误。

- Fix a slot-release ordering race in `pkg/workqueue.BoundedPool` and `pkg/workqueue.BoundedBatchPool` where accepted queue slots were released after `ants.PoolWithFuncGeneric.Invoke` returned instead of on worker entry before invoking the handler, eliminating spurious `ErrFull` / worker backpressure rejections under tight queue bounds. / 修复 `pkg/workqueue.BoundedPool` 与 `pkg/workqueue.BoundedBatchPool` 在 `ants.PoolWithFuncGeneric.Invoke` 返回后才释放队列槽位而非在 worker 进入 handler 前释放的竞态问题，消除紧凑队列容量下偶发的误报 `ErrFull` 与 worker 背压拒绝。

- Fix `wkcli db export` / `pkg/db/transfer.ExportBundle` ordering mismatch for mixed-length subscriber UIDs, channel IDs, and message channel keys by reordering per-slot subscribers and message channel catalogs into canonical lexical order with bounded-memory, bounded-fan-in disk-spill merging, ensuring exported WKDB v1 bundles always pass `ValidateBundle` and `wkcli db import` without weakening validation. / 修复 `wkcli db export` 与 `pkg/db/transfer.ExportBundle` 在导出不同长度订阅者 UID、频道 ID 及消息频道键时，因底层存储采用长度前缀编码顺序而与 WKDB v1 字典序校验冲突导致导出的备份包无法通过自检与导入的问题；导出阶段现通过有界内存与有限扇入磁盘溢写归并排序输出规范字典序，不改变 bundle v1 格式且保持严格完整性校验。

## [v3.2.0] - 2026-12-07

### 🚀 New Features / 新功能

- Add global time-based automatic message retention via `channel.message_retention_max_age` (`WK_CHANNEL_MESSAGE_RETENTION_MAX_AGE`, Go duration such as `"720h"` for 30 days; `"0s"` disables) (Fixes [#374](https://github.com/WuKongIM/WuKongIM/issues/374)). When configured, each Channel Leader periodically scans continuous expired message prefixes (fixing `ScanExpiredMessagePrefix` to read v3 millisecond `ServerTimestampMS` with legacy `Timestamp` fallback) and commits monotonic durable Slot `RetentionThroughSeq` boundaries clamped to `HW` and `MinISRMatchOffset` (including fully expired idle channels). Physical disk deletion remains explicitly gated by `channel.message_retention_physical_gc_enable = true`, with a startup warning (`pkg.cluster.channel_retention.physical_gc_disabled`) whenever `message_retention_max_age > 0` runs with physical GC disabled. / 新增按时间自动清理历史消息的全局配置 `channel.message_retention_max_age`（环境变量 `WK_CHANNEL_MESSAGE_RETENTION_MAX_AGE`，Go 时长格式如 `"720h"` 表示 30 天，默认 `"0s"` 关闭）（修复 [#374](https://github.com/WuKongIM/WuKongIM/issues/374)）。开启后各频道 Leader 按扫描周期检查已过期的连续消息前缀（修复 `ScanExpiredMessagePrefix` 以读取 v3 毫秒级 `ServerTimestampMS` 并向后兼容旧 `Timestamp`），在受 `HW` 与 `MinISRMatchOffset` 安全水位约束下通过 Slot 元数据单调推进持久化 `RetentionThroughSeq`（支持空闲频道全部历史过期）；物理删盘仍需显式启用 `channel.message_retention_physical_gc_enable = true`，仅开启 `message_retention_max_age` 时节点启动会记录 `pkg.cluster.channel_retention.physical_gc_disabled` 告警。

- Support independent per-device tokens under the same `device_flag` and targeted per-device / per-session kicking across Product HTTP and Manager APIs (Fixes [#1087](https://github.com/WuKongIM/WuKongIM/issues/1087)). `POST /user/token` now accepts an optional `device_id` (up to 128 bytes) stored in the new `device_credential` metadata table (capped at 64 entries per `(uid, device_flag)` with deterministic oldest-`updated_at` eviction); Gateway `CONNECT` resolves exact `(uid, device_flag, device_id)` rows first—treating empty-token revocations as authoritative denials without falling back to legacy shared `(uid, device_flag)` tokens—and falls back to legacy rows only when no per-device row exists. `POST /user/device_quit` and `POST /manager/users/:uid/kick` accept mutually exclusive optional `device_id` (revoking only that device via a blank-token tombstone and kicking matching sessions cluster-wide) or `session_id` (kicking only that exact live session without revoking durable tokens), and `POST /user/onlinestatus` now exposes optional `device_id` and `session_id` fields on active sessions. / 支持同一 `device_flag` 下多台设备使用独立 Token 及按设备 / 会话精准踢下线（修复 [#1087](https://github.com/WuKongIM/WuKongIM/issues/1087)）：`POST /user/token` 新增可选 `device_id`（上限 128 字节），写入新增的 `device_credential` 元数据表（单 `(uid, device_flag)` 上限 64 条，超限按最旧 `updated_at` 确定性淘汰）；Gateway `CONNECT` 校验优先查 `(uid, device_flag, device_id)`，命中已置空吊销行直接拒绝且不回退旧共享 Token，仅在无独立行时回退兼容旧表；`POST /user/device_quit` 与 `POST /manager/users/:uid/kick` 新增互斥的可选 `device_id`（置空吊销该设备 Token 并全集群精准踢出对应会话）与 `session_id`（仅全集群踢出该精确会话、不吊销持久化凭证）；`POST /user/onlinestatus` 同步向后兼容地返回可选 `device_id` 与 `session_id`。

### 🔒 Security / 安全

- Add optional HMAC-SHA256 request signing for outbound asynchronous webhooks (`webhook.secret` / `WK_WEBHOOK_SECRET`) and synchronous `msg.before_send` callbacks (`webhook.before_send.secret` / `WK_WEBHOOK_BEFORE_SEND_SECRET`, inheriting `webhook.secret` when unset) (Fixes [#140](https://github.com/WuKongIM/WuKongIM/issues/140)). When configured, outbound POST requests carry `X-WK-Timestamp` (Unix seconds) and `X-WK-Signature` (`sha256=<hex(HMAC-SHA256(secret, timestamp + "." + rawBody))>`); empty secrets remain unsigned for backwards compatibility, and both secret fields are redacted from config snapshots and diagnostics. / 为出站异步 Webhook（`webhook.secret` / `WK_WEBHOOK_SECRET`）与同步发送前回调（`webhook.before_send.secret` / `WK_WEBHOOK_BEFORE_SEND_SECRET`，留空时自动继承 `webhook.secret`）新增可选的 HMAC-SHA256 请求签名（修复 [#140](https://github.com/WuKongIM/WuKongIM/issues/140)）。配置非空密钥后，回调请求自动附带 `X-WK-Timestamp`（Unix 秒级时间戳）与 `X-WK-Signature`（`sha256=<hex(HMAC-SHA256(secret, timestamp + "." + rawBody))>`）；留空保持不签名以兼容存量接收端，两项密钥在配置快照与诊断输出中均自动脱敏。

- Harden Manager authentication by comparing login passwords in constant time and emitting a startup warning (`internal.access.manager.insecure_jwt_secret`, without logging the secret value) whenever `manager.auth_on` is enabled with a published example or legacy default `manager.jwt_secret`, along with explicit production warnings in example configs (related to [#1051](https://github.com/WuKongIM/WuKongIM/issues/1051)). / 加固 Manager 认证：登录密码比对改为常量时间比较，并在启用 `manager.auth_on` 且 `manager.jwt_secret` 仍使用公开示例值或历史默认值时打印脱敏启动告警（`internal.access.manager.insecure_jwt_secret`），同时在示例配置中补充生产环境替换提示（关联 [#1051](https://github.com/WuKongIM/WuKongIM/issues/1051)）。

### 🐛 Bug Fixes / 问题修复

- Emit `user.onlinestatus` offline webhooks on every active session deactivation (with accurate remaining owner-local `device_online_count` and `total_online_count`, preserving the 6-field compatibility string format) even when the user still has other active sessions on the same node, and add an explicit opt-in structured JSON webhook event `user.session.status` (enabled only when listed in `webhook.focus_events`) carrying `uid`, `device_flag`, `device_id`, `session_id`, `node_id`, `online`, `device_online_count`, `total_online_count`, `close_reason`, `reason_code`, `reason`, and `timestamp_ms` (Fixes [#1086](https://github.com/WuKongIM/WuKongIM/issues/1086)). / 修复同节点仍有该用户其他活跃会话时不触发 `user.onlinestatus` 下线事件的问题（修复 [#1086](https://github.com/WuKongIM/WuKongIM/issues/1086)）：每次活跃会话下线都会发出 `user.onlinestatus`（保持原有 6 段兼容字符串格式并携带节点内准确的剩余设备数与总会话数）；同时新增显式按需启用的结构化 JSON 事件 `user.session.status`（仅在 `webhook.focus_events` 中显式配置时投递，不影响现有接收端），完整携带 `uid`、`device_flag`、`device_id`、`session_id`、`node_id`、`online`、`device_online_count`、`total_online_count`、`close_reason`、`reason_code`、`reason` 与 `timestamp_ms`。

- Send a protocol `DISCONNECT` frame (`ReasonConnectKick` by default, sealing outbound writes so no trailing frames follow) before closing kicked sessions on different-device Master takeover, Manager force-offline (`POST /manager/users/:uid/kick`), `POST /user/device_quit`, and Master `POST /user/token` replacement across TCP WKProto, Binary WebSocket WKProto, and Text WebSocket JSON-RPC while keeping same-device replacement silent (Fixes [#1085](https://github.com/WuKongIM/WuKongIM/issues/1085)). Also route `POST /user/device_quit` and Master `POST /user/token` kicks across cluster nodes via owner route actions and add backwards-compatible optional `reason` (up to 512 bytes) and `reason_code` (`0`–`255`) fields to `POST /user/device_quit` and `POST /manager/users/:uid/kick`. / 修复 v3 被踢下线时不发送 `DISCONNECT` 包导致客户端无法感知断开原因的问题（修复 [#1085](https://github.com/WuKongIM/WuKongIM/issues/1085)）：在异设备 Master 互踢、Manager 强制下线（`POST /manager/users/:uid/kick`）、`POST /user/device_quit` 及 Master `POST /user/token` 替换触发踢人时，先封口发送协议级 `DISCONNECT` 通知（默认 `ReasonConnectKick`）再关闭连接，完整覆盖 TCP WKProto、WebSocket 二进制 WKProto 与 WebSocket 文本 JSON-RPC，同时保持同设备重连静默替换；同步补齐多节点集群下 `POST /user/device_quit` 与 Master `POST /user/token` 的跨节点踢人路由，并在 `POST /user/device_quit` 和 `POST /manager/users/:uid/kick` 中向后兼容地新增可选 `reason`（上限 512 字节）与 `reason_code`（`0`–`255`）参数。

- Retry failed node health reports with bounded exponential backoff capped at `cluster.node_health_report_interval` instead of waiting a full steady-state interval after transient startup or Controller-election errors, preventing restarted nodes from remaining marked `RuntimeReady=false` and triggering spurious Channel leader-failover write fences. / 修复节点健康上报在启动或 Controller 选主期间首次失败后会空等整个 `cluster.node_health_report_interval` 周期的问题，改为以该周期为上限的有界指数退避重试，避免重启节点长时间停留在 `RuntimeReady=false` 而触发误判的频道主切换写栅栏。

### ⬆️ Upgrade Notes / 升级说明

- Upgrade all cluster nodes before issuing `device_id`-scoped tokens via `POST /user/token` or per-device revocations via `POST /user/device_quit` so every Slot leader recognizes the new `device_credential` FSM commands (`83`/`84`) and `resolve_device` identity RPC. / 使用带 `device_id` 的 `POST /user/token` 或按设备吊销的 `POST /user/device_quit` 前，请先完成集群全部节点滚动升级，以确保各分片主节点均支持新增的 `device_credential` FSM 命令（`83`/`84`）与 `resolve_device` 身份查询 RPC。

## [v3.1.0] - 2026-12-04

### 🚀 New Features / 新功能

- Add native Message Threads (`channel_type = 13`, derived `t1/...` Channel IDs) for Person and Group chats with parent-delegated permission/visibility enforcement, `thread_root_message_id` syntax sugar on `POST /message/send`, on-demand `POST /channel/thread/summaries` persisted summary reads (`X-WK-Content-Epoch`), DM peer-view projection, edit/hint support, and zero recent-conversation rows (`/conversation/list` and `/conversation/sync`). / 新增原生消息子线程（`channel_type = 13`，派生 `t1/...` 频道 ID）支持单聊与群聊：动态继承父频道权限与可见性边界，`POST /message/send` 支持 `thread_root_message_id` 语法糖，`POST /channel/thread/summaries` 提供非激活持久化批量摘要查询与 `X-WK-Content-Epoch`，支持单聊视角映射、编辑增量推送，且保证不产生任何最近会话数据。

- Add Message Thread (`channel_type = 13`) support to the embedded Chat Demo (`demo/chatdemo`), including per-message thread panels for Direct and Group chats, batch viewport summary hydration (`POST /channel/thread/summaries`), live thread reply/edit updates (`message_updated`), desktop/mobile responsive layouts, and strict zero recent-conversation filtering. / 在内嵌聊天演示（`demo/chatdemo`）中新增消息讨论串（`channel_type = 13`）功能，支持单聊与群聊独立讨论串面板、按消息批量获取摘要（`POST /channel/thread/summaries`）、实时回复与编辑同步（`message_updated`）、桌面与移动端自适应布局，以及零最近会话过滤保护。

### 🐛 Bug Fixes / 问题修复

- Message retention (`POST /manager/messages/retention`) and background physical GC now work on cold/unloaded Channels after node restarts or idle eviction (Fixes [#1109](https://github.com/WuKongIM/WuKongIM/issues/1109)). Cold single-node clusters and multi-replica leaders evaluate safe compaction boundaries without unnecessary runtime residency, complete dual `(Durable, Committed)` quorum proofs (preventing premature leader tail deletion before followers persist commit checkpoints), fail closed on unproven/offline ISR voters, and let cold followers physically trim retained logs directly without loading reactor runtimes. / 修复节点重启或频道空闲驱逐后，未加载频道调用消息保留接口（`POST /manager/messages/retention`）报错 `404 channel not found` 以及后台物理 GC 跳过清理的问题（修复 [#1109](https://github.com/WuKongIM/WuKongIM/issues/1109)）。现在冷态单节点集群与多副本 Leader 无需驻留 reactor 即可评估保留边界，补齐了 `(Durable, Committed)` 双水位 quorum 证明（避免 Leader 在 Follower 落盘 commit 前误删尾条消息），对未证明/离线 ISR 副本严格 fail-closed 拦截，且冷态 Follower 可直接完成物理清理。

### ⬆️ Upgrade Notes / 升级说明

- Upgrade all cluster nodes before enabling `channel_type = 13` Message Thread client or API traffic so every Slot leader recognizes thread routing, permission delegation, and `ReadChannelPersistedThreadSummaries`. / 启用 `channel_type = 13` 消息子线程流量前，请先完成集群全部节点滚动升级，以确保各分片主节点均具备子线程路由、父频道鉴权与持久化摘要读取能力。

### 📚 Documentation / 文档

- Overhaul the English and Chinese project READMEs with an expanded 6-scenario live demo gallery (adding MQTT Smart Store and Live Product Launch captures), single-binary architecture visuals, 3-node Manager cluster/slot captures, faster Linux/Docker quick starts, 10-line SDK/HTTP code examples, benchmark highlights, and open-source acknowledgements. / 全面改版中英文项目 README：将 6 大在线场景画廊直接展开（补齐 MQTT 智能门店与直播弹幕实拍），新增单二进制架构对比图与 3 节点 Manager 集群/槽位双视图，优化 Linux 软件源与 Docker 30 秒上手路径、10 行接入代码示例、性能基准与开源致谢。

## [v3.0.0] - 2026-11-30

### ⚠️ Breaking Changes / 破坏性变更

- **Breaking:** First general-availability release of WuKongIM v3. Docker tags `latest`, `3`, and `3.0` now point to `3.0.0`. WuKongIM v3 uses a cluster-native storage layout, 256-hash-slot architecture, and `wukongim.toml` configuration; v2 clusters require an offline backup and `wkcli migrate` before upgrading and cannot roll back in place. / **破坏性变更**：WuKongIM v3 首个正式版发布，Docker 的 `latest`、`3` 与 `3.0` 标签现切换至 `3.0.0`。v3 采用集群原生存储格式、256 哈希槽架构及 `wukongim.toml` 配置，v2 集群需先停机备份并通过 `wkcli migrate` 离线迁移，不支持原地回滚。

- **Breaking:** Disabled Manager authentication now closes the management APIs and MCP endpoint. The browser shows setup instructions. Configure Manager users and JWT authentication before upgrading scripts that use these endpoints. / **兼容性变更**：关闭 Manager 认证后，管理 API 与 MCP 入口均拒绝访问，浏览器显示启用指引。依赖这些入口的脚本需先配置管理账号和 JWT 认证。

### 🐛 Bug Fixes / 问题修复

- Fix Manager realtime monitor PromQL false alerts and >100% ratios by excluding zero-capacity pools, normal diagnostic sampling skips (`sampled_out`), and benign delivery/presence result labels, using `max` for cluster-wide node lifecycle/freshness gauges, and widening chart Y-axis labels to avoid clipping. / 修复 Manager 实时监控 PromQL 误报与超 100% 占比问题：过滤容量为 0 的无界队列/工作池、排除正常的诊断采样跳过（`sampled_out`）以及投递/在线状态维护的成功结果标签，对集群级节点状态/健康指标改用 `max` 聚合，并加宽图表 Y 轴避免数值裁切。

- Fix a buffer lifetime issue in macOS process CPU, memory, and thread sampling. / 修复 macOS 采集进程 CPU、内存和线程数时的缓冲区生命周期问题。

### ⬆️ Upgrade Notes / 升级说明

- Upgrading from `v3.0.0-beta.*`: back up data directories and configure Manager users and JWT authentication if your tooling calls Manager APIs or `/mcp`. Once every node runs a version with durable Channel authority promises (`cluster.channel_promise.activated`), rolling back to earlier beta versions is not supported. / 从 `v3.0.0-beta.*` 升级：请先备份数据目录；若脚本调用管理 API 或 `/mcp`，请先启用 Manager 账号和 JWT 认证。所有节点升级并自动激活持久 Channel authority promise（`cluster.channel_promise.activated`）后，不支持回滚至更早的 beta 版本。

## [v3.0.0-beta.30] - 2026-11-24

### 🐛 Bug Fixes / 问题修复

- Update the Go networking dependencies in WuKongIM and its embedded Prometheus build to fix CVE-2026-78661. / 更新 WuKongIM 和内嵌 Prometheus 的 Go 网络依赖，修复 CVE-2026-78661。

- Bound the node-local cache for Channel routes that can be reloaded from authority, while preserving stale-route and migration checks. / 限制可从权威读取重建的频道路由缓存，保留过期路由和迁移检查。

- Use a five-second original SEND deadline in the Linux chat-lifecycle rehearsal and formal profiles while retaining the existing retry waits and acceptance thresholds. / Linux 聊天生命周期演练和正式验收的首发 SEND 等待设为五秒，保留原重试等待和验收门禁。

- Preserve the original failure and stopped Worker evidence in both final reports when a formal soak stops early. / 正式长测提前停止时，JSON 和 Markdown 终态报告保留原始失败原因和已停止的 Worker 证据。

- Reduce memory retained by Channel routes, committed retries, sparse idempotency filters, and completed mailbox batches. Bound the person recipient metadata cache and keep group recipient reads authoritative. / 减少频道路由、已提交命令重试证明、稀疏幂等过滤器和已完成批次的内存驻留，限制私聊收件人元数据缓存，群聊继续读取权威元数据。

- Release evicted diagnostic index keys from the reused FIFO storage. / 诊断索引淘汰旧键时释放复用队列中的引用。

- Pause scheduled session expiry at the end of a chat-lifecycle rehearsal and let pending replacements finish before checking the online target. If readiness times out, write the failure report from the drained workers once their complete evidence is available. / 聊天生命周期演练到期后暂停计划轮换，先完成已有补位再校验在线目标；就绪超时时，用完整的 Worker 排空证据生成失败报告。

- Finish an in-flight chat-lifecycle checkpoint at natural cutoff before stopping the observer, so bounded checkpoint work can complete and the final report can be written. / 聊天生命周期测试自然到期时先完成在途检查点，再停止观察器，避免收尾证据被提前取消。

- Preserve the last complete cloud process sample when systemd or procfs cannot verify a process, so a transient read failure does not end chat-lifecycle testing as a server crash. / 云端进程采集暂时失败时保留上一份完整样本，避免聊天生命周期测试误报服务崩溃。

- Count a person Channel's first metadata create once in chat-lifecycle benchmarks when it enters the active set after its initial SENDACK. / 聊天生命周期压测中，私聊在收到首条 SENDACK 后转入热集时，首次元数据创建只计一次。

- Verify and reuse an exact pre-staged Cloud Deployment archive when the runner transfer is slow. / 云部署传输较慢时，可校验并复用已预传的完整部署包。

- Reduce Alibaba Cloud Lease quote discovery time using up to two independent offer lookups, with the same pricing and freshness checks. / 阿里云租约报价最多并行查询两个独立候选，加快发现，保留原价格和有效期校验。

- Refresh the reviewed Alibaba Cloud EIP billing evidence used for Cloud Lease quotes. / 更新 Cloud Lease 报价所用的阿里云 EIP 计费依据。

- Foreground MQTT metadata reads rejected after a Slot route change retry once through the current authority within the original request deadline. / MQTT 前台元数据读取因 Slot 路由切换而被拒绝时，会在原请求时限内通过当前权威重试一次。

- Local paired-P95 diagnostics can explicitly use a five-second first SEND attempt in every phase, with separate report versions and unchanged retry waits and latency gates. / 本地配对 P95 诊断支持显式设置所有阶段首发 5 秒，以独立报告版本记录，重试等待与延迟门禁保持不变。

- Personal whitelist additions prepare both users' Memberships and refresh only the whitelist owner's conversation activation, preserving existing read and hidden-history boundaries. / 添加个人白名单时确保双方 Membership，并刷新白名单所属用户的会话激活时间，保留已有已读位置和历史隐藏边界。

- Refresh conversation activation when setting or clearing unread counts, including already-current read positions; preserve monotonic read and hidden-history boundaries. / 设置或清除未读数时同步刷新会话激活时间，已读位置不变时同样生效，并保留单调已读位置和历史隐藏边界。

- Prioritize person conversations when `activated_at` is zero in legacy `/conversation/sync`, including candidate selection beyond the first 1,000 raw memberships. / 旧版 `/conversation/sync` 在激活时间为零时优先选择并返回个人会话，避免私聊被前 1000 条原始成员目录记录挤出候选范围。
- MQTT replay recovery now retains sufficient prepaid storage when canonical payload sizes differ from native accounting hints, avoiding a spurious log conflict during subscription. Existing capacity remains charged and underfunded imports still fail. / MQTT 回放恢复在规范化 payload 大小与原始记账提示不同的情况下保留足额预留，避免订阅时误报日志冲突；已有额度不退款，预留不足仍拒绝导入。

- MQTT inbox subscriptions now tolerate unrelated Session updates during cursor initialization, avoiding needless disconnects after quota cleanup. Retries require definite CAS rejection and preserve the original owner, intent and consumption boundary. / MQTT 收件箱订阅初始化游标时可处理无关 Session 更新，避免配额清理后的重新订阅被误断开；重试仅限明确的 CAS 拒绝，并保留原 Owner、订阅意图和消费边界。

- MQTT-protected sends now repair a lagging funded replica instead of reporting full storage when its previous original has not arrived yet. Exact funding and capacity limits remain enforced. / MQTT 受保护消息的副本已预留额度但尚未收到上一条原始日志时，改为触发现有副本修复，避免误报存储背压；保留精确资金凭据和容量限制。

- Nodes now register reconstructed MQTT storage debt before reporting write readiness, preventing startup messages from being rejected while waiting for the periodic health loop. Existing capacity limits and recovery of accepted messages are preserved. / 节点在报告写就绪前登记重建出的 MQTT 存储债务，避免启动后的消息因等待周期健康检查而被拒绝；保留原有容量限制和已接收消息的恢复能力。

- MQTT preview startup avoids reclamation-index writes for authoritatively empty Session tables and already certified indexes, reducing interference with the first messages while preserving historical backfill and cleanup checks. / MQTT 预览功能启动时跳过已由权威快照证明为空或已有完整覆盖证明的会话回收索引写入，减少对首批消息的干扰，同时保留历史索引回填和回收校验。

- MQTT preview cleanup now gives replicated reclamation-index backfill the remaining scan-turn budget, preventing the shorter read timeout from repeatedly interrupting valid commits on slower disks. / MQTT 预览功能的会话回收索引构建改用本轮扫描的剩余时间，避免在磁盘较慢时被更短的读取超时反复中断。

- Channel-scoped Manager message queries now work through nodes that do not host the Channel or its metadata replicas by reading committed history from the Channel leader; pagination and retention boundaries are preserved. / 管理后台按频道查询消息时改为读取 Channel leader 的已提交历史，修复从未保存该频道或元数据副本的节点查询不到消息的问题，保留原有分页和消息保留边界。

- The Manager goroutine monitor no longer reports the cluster module as critical on every multi-node cluster. Slot leader refresh ran local and remote loops under one single-instance task; they are now tracked as separate tasks. / 修复管理后台 goroutine 监控在多节点集群中总是把 cluster 模块报为 critical 的问题：slot leader 刷新的本地循环和远端循环此前共用一个单实例任务，现在分开记录。
- Message retention advances again on replicated Channels. Since v3.0.0-beta.1, the Manager retention API stayed `blocked: min_isr_match_offset` on every multi-replica Channel, and physical cleanup never deleted on the leader. Durable-quorum replication now records each replica's proven durable position, and retention advances once every ISR replica has proven the boundary. / 修复多副本 channel 的消息保留无法推进的问题：自 v3.0.0-beta.1 起，管理后台推进保留位置在多副本 channel 上一直报 `blocked: min_isr_match_offset`，leader 上的物理清理也从不执行；现在 durable quorum 复制会记录每个副本已证明持久化的位置，所有 ISR 副本都证明到达后即可推进。
- A dynamic data node that restarts while it is leaving (during scale-in) now finishes starting and resumes draining. Previously its startup waited forever for a re-join the Controller rejects, and healthy nodes could then reject client connections while presence activation waited on it. / 修复缩容过程中处于 leaving 状态的动态数据节点重启后无法完成启动的问题：此前它会无限等待一次会被 Controller 拒绝的重新加入，健康节点上的 presence 激活也会因等待它而拒绝客户端连接；现在它会正常启动并继续排空。
- Client connections no longer fail cluster-wide with "stale generation" after a leaving dynamic node restarts. The restarted node stopped learning the leaders of Slots already drained away from it, so it rejected every presence recovery round as an owner. / 修复处于 leaving 状态的动态节点重启后全集群客户端连接因 "stale generation" 失败的问题：重启后的节点不再获取已迁出 Slot 的 leader，作为 presence owner 会拒绝每一轮恢复；现在它会继续获取这些 leader。
- Restore Channel writes when the leader stops while a replica replacement is verifying its already-committed membership; the replacement now completes and normal leader failover proceeds instead of returning `503 retry required` until the old leader returns. No data format or protocol change. / 修复副本替换在校验已提交成员时 leader 宕机导致频道持续返回 `503 retry required` 的问题：该替换任务改为直接完成，随后照常进行 leader 故障转移；数据格式与协议不变。

### 🔧 Improvements / 改进

- In single-record WKProto SEND mode, unrelated Channels can prepare concurrently even when they hash to the same gateway shard. / 单条分批发送时，不同频道即使落到同一网关分片也可并行准备，减少 SENDACK 排队。

- On one WKProto connection, admitted SENDs to different Channels can prepare, commit and acknowledge independently. Admitted SENDs retain per-Channel order. Match each ACK by client sequence, including immediate overload rejections. / 同一 WKProto 连接中，不同频道已受理的 SEND 可以独立准备、提交和确认。同频道已受理的 SEND 保持顺序。请用客户端序列号匹配回执，包括立即返回的过载拒绝。

- Persist already-batched replica authority promises together, reducing cold Channel activation writes while preserving synchronous durability and stale-writer fencing. / 合并持久化同一批副本权威承诺，减少冷频道激活写入；保留同步持久化与旧权威写入拒绝语义。

- Isolate metadata application by Channel so a slow activation cannot hold unrelated Channels behind the same shard lock. Same-Channel ordering, authority fences and request deadlines are preserved. / 按频道隔离元数据应用，避免慢激活通过共享分片锁阻塞其他频道；保留同频道顺序、权威栅栏和请求时限。

- Keep membership results moving while another request in the same directory worker cohort is waiting for a Ready reply. The original per-request durability and Slot proposal budget still apply. / 同一目录工作批次中，某请求等待 Ready 返回时，其他请求仍可处理已持久化的成员结果。保留每个请求的持久化校验与原 Slot 提案额度。

- Let independent person-directory requests finish preparation as their membership and Ready records commit, while keeping Ready writes batched within each queued request. / 按原入队请求组批量提交私聊目录 Ready，已完成的独立准备请求可先返回。

- Share an available directory execution slot across already-queued cold preparation batches, within the existing 128-item bound; retain the 32-item low-load target and original eight execution slots. / 冷目录准备积压时合并已排队批次，沿用单次128项上限；保留低负载32项目标和原有8个执行额度。

- Dispatch independent person-channel source preparation as its own admission finishes; preserve fresh Ready proofs and existing concurrency limits. / 独立个人频道来源的准入完成后即可继续目录准备，不等待无关来源；保留新鲜 Ready 证明与原并发上限。

- Return completed SEND permission callers without waiting for unrelated node replies in their shared batch; preserve fresh authority checks, data budgets and physical cleanup. / 共享资格读取中，已完整验证的请求可先返回，不再等待无关节点回复；保留新鲜权威校验、数据额度和实际任务收尾。

- Combine already-queued directory tasks within the existing 64-task page to avoid repeated membership and completion writes, without waiting for more work. / 合并已排队目录任务，减少重复成员关系与完成标记写入；沿用64项上限，不增加收集等待。

- Coalesce already-queued, contiguous Slot metadata applies to avoid repeated synchronous writes under backlog; preserve durable results, queue bounds and existing timeouts. / 积压时合并同一 Slot 已排队且连续的元数据应用，减少重复同步写；保留持久化结果、队列容量和原超时。

- Keep completed person-directory preparation responsive while recovery scans wait for storage; preserve task bounds, durability and existing timeouts. / 恢复扫描等待存储时，已完成的个人目录准备仍可及时返回；保留任务容量、持久化要求和原超时。

- Webhook E2E receive failures now retain bounded callback, client queue, online-state, metric and node-log evidence while preserving the original receive deadline. / Webhook E2E 接收失败时保留有界的回调、客户端队列、在线状态、指标及节点日志证据，原有接收时限不变。

- Three-node smoke evidence now preserves fractional-second phase boundaries and metric timestamps, preventing a last-second throughput observation from being excluded from the final timeline. / 三节点冒烟检查的阶段边界和指标时间戳保留亚秒精度，避免最后一秒内已观察到的吞吐采样被最终时间线排除。

- Presence batch-cancellation integration checks now use prepaid result fixtures so the required shared batch forms even on single-CPU runners; cancellation and publication assertions are unchanged. / Presence 批量取消集成检查改用预付结果额度的夹具，确保单 CPU 环境也能形成所需共享批次；保留取消隔离与发布断言。

- MQTT lifecycle integration checks now retry the explicit stale-read-route response within their existing cleanup deadline while retaining exact pending-message and owner-drain assertions. / MQTT 生命周期集成检查在原有清理时限内重试明确的读取路由失效响应，保留待处理消息和 Owner 清理的精确断言。

- Nightly recovery checks now synchronize with committed Channel authority and completed background work, recognize explicit retryable recovery responses, and allow a second Raft election after split voting while retaining exact durability checks. Integration packages run separately to avoid cross-package contention on fixed latency gates. / Nightly 恢复检查改为等待已提交的 Channel 权威状态和后台工作完成，只重试明确允许恢复重试的响应，并为同票后的第二轮 Raft 选举保留有界时间，同时保持精确的持久化断言。集成测试包分别执行，避免包间资源争用干扰固定延迟检查。

- Nightly MQTT.js quickstart checks now install the pinned example dependencies before running the selected E2E shard. / Nightly 的 MQTT.js 快速入门检查会先安装锁定的示例依赖，再运行对应 E2E 分片。

- A Channel leader change no longer consumes a `message_seq`. Previously each leader change on a non-empty multi-replica Channel wrote a hidden authority barrier, so clients saw gaps such as 3 → 5 after failover. Each replica now stores a durable authority promise outside the message log instead. The cluster switches over automatically, once and permanently, after every node runs a version that supports it (log event `cluster.channel_promise.activated`); until then behavior is unchanged and rollback stays possible. **After activation, rolling back to an earlier version is not supported.** Gaps already in existing history are left as they are. / Channel leader 切换不再占用 `message_seq`：此前非空多副本 channel 每次切换 leader 都会写入一条隐藏的 authority barrier，故障转移后客户端会看到 3 → 5 这样的空洞；现在改为每个副本在消息日志之外保存持久的 authority 承诺。所有节点都升级到支持该功能的版本后，集群会自动、一次性且永久地切换（日志事件 `cluster.channel_promise.activated`）；切换前行为不变，仍可回滚。**激活后不支持回滚到更早版本。** 已有历史中的空洞保持原样。

- Presence diagnostics: a node that rejects a presence recovery round as an owner now logs `presence_owner_begin_rejected` with a fixed `owner_reject_reason` (for example `no_slot_leader`, `roster_not_current` or `own_boot_not_in_owner_set`), and stale-generation login failures keep their recovery evidence in the gateway log. / Presence 诊断：节点作为 owner 拒绝 presence 恢复时会记录 `presence_owner_begin_rejected` 及固定的 `owner_reject_reason`（如 `no_slot_leader`、`roster_not_current`、`own_boot_not_in_owner_set`）；因 stale generation 失败的登录在网关日志中保留恢复证据。

- Controller writes now fsync only the Raft WAL once per entry instead of eight times; Controller metadata and cluster state files become checkpoints written before log compaction, periodically and on shutdown. A 256-hash-slot single-node cluster on a slow-fsync disk now becomes ready in about 5–6 s instead of about 26 s, removing intermittent startup timeouts. No data format, protocol or configuration change; rollback to earlier v3 versions remains supported. / Controller 每条日志的 fsync 从 8 次降为 1 次（仅 Raft WAL），元数据和集群状态文件改为检查点，在日志压缩前、定期和关闭时写入。fsync 较慢的磁盘上，256 哈希槽单节点集群启动就绪从约 26 秒缩短到约 5–6 秒，消除偶发的启动超时；数据格式、协议和配置均不变，仍可回滚到更早的 v3 版本。

- Manager now downloads only the active language's text, cutting the login page's initial JavaScript by about a third (222 KB to 148 KB gzip), and shows Chinese labels for MQTT, storage, startup readiness and diagnostics node configuration entries. / 管理后台只加载当前语言的文案，登录页首屏 JavaScript 减少约三分之一（gzip 222 KB 降至 148 KB）；节点配置页补全 MQTT、存储、启动就绪与诊断配置项的中文标签。

## [v3.0.0-beta.27] - 2026-11-04

### 🔧 Improvements / 改进

- Automatically upgrade registered v3 format-1 node directories before startup, retaining verified cold backups and crash-resumable metadata progress; preserve legacy UID bans through snapshot and Raft recovery. Requires a coordinated cold upgrade of all nodes. / 启动前自动迁移已登记的 v3 格式 1 数据，保留校验冷备并支持中断续跑；快照及 Raft 恢复保留旧用户禁令，须全节点统一停机升级。

- Restore release vulnerability scanning when the vendor download redirect is unavailable, using SHA-256-pinned official GitHub assets for the unchanged scanner version. / 扫描工具下载中转不可用时，改用经固定 SHA-256 校验的官方 GitHub 资产，保持扫描版本和安全门禁不变。

## [v3.0.0-beta.26] - 2026-11-04

### 🔧 Improvements / 改进

- Automatically upgrade registered v3 format-1 node directories before startup, retaining verified cold backups and crash-resumable metadata progress; preserve legacy UID bans through snapshot and Raft recovery. Requires a coordinated cold upgrade of all nodes. / 启动前自动迁移已登记的 v3 格式 1 数据，保留校验冷备并支持中断续跑；快照及 Raft 恢复保留旧用户禁令，须全节点统一停机升级。

## [v3.0.0-beta.25] - 2026-11-03

### 🔒 Security / 安全

- Build release binaries and container images with Go 1.26.10, fixing the
  `crypto/x509` intermediate-certificate verification issue (CVE-2026-111943);
  the previously pinned Go 1.25 line no longer receives security fixes.
  Update `golang.org/x/net` to v0.60.0 (HTTP/2 SETTINGS flood, CVE-2026-78669),
  `github.com/klauspost/compress` to v1.18.7 (CVE-2026-63209) and
  `github.com/quic-go/quic-go` to v0.59.1 (GO-2026-5676). The embedded
  Prometheus (`3.14.0-wukongim.3`) now pins `golang.org/x/net` v0.60.0 and the
  OpenTelemetry OTLP trace exporters v1.45.0 (GO-2026-6505).
  / 发布二进制与镜像改用 Go 1.26.10 构建，修复 `crypto/x509` 中间证书校验漏洞（CVE-2026-111943），
  原先固定的 Go 1.25 已停止安全更新；同时升级 `golang.org/x/net` v0.60.0（CVE-2026-78669）、
  `klauspost/compress` v1.18.7（CVE-2026-63209）与 `quic-go` v0.59.1（GO-2026-5676）；
  内嵌 Prometheus（`3.14.0-wukongim.3`）固定 `golang.org/x/net` v0.60.0 与 OTLP trace 导出器 v1.45.0（GO-2026-6505）。

### ⬆️ Upgrade Notes / 升级说明

- Building from source now requires Go 1.26 (the repository pins toolchain
  go1.26.10). Prebuilt binaries, packages and images are unaffected.
  / 从源码构建需要 Go 1.26（仓库固定 go1.26.10 工具链），预编译二进制、安装包和镜像不受影响。

### 🔧 Improvements / 改进

- Separate session lookup from client admission in optional lifecycle worker
  traces, so a pool lock wait is not mistaken for transport admission time.
  / 生命周期压测的可选运行时轨迹区分会话查找与客户端提交，避免将会话池锁等待误归因于传输层。

- Chat-lifecycle benchmarks no longer report a spurious checkpoint failure when an
  evidence cut finishes just as the next status round begins.
  / Chat-lifecycle 压测在证据采集刚好于下一轮状态检查开始时完成，不再误报 checkpoint 失败。

- Temporarily suspend the hosted-runner channel-append CI performance check pending
  a controlled performance environment; retain other checks and prior failure evidence.
  / 暂停托管 runner 上的 channel-append CI 性能检查，待受控性能环境就绪后恢复；保留其他检查及历史失败证据。

- Reduce memory used by idle and sparsely used Channels by growing their retry
  receipt caches on demand while preserving the configured command limit.
  / Channel 重试回执缓存按实际使用增长，减少空闲与稀疏驻留内存，保留原配置的命令上限。

- Preserve bounded storage-cache and memtable byte evidence from existing lifecycle
  GC observation rounds without adding requests or changing acceptance gates.
  / 生命周期测试复用已有GC观察轮次保留有界缓存与memtable字节证据，不增加请求或改变验收门槛。

- Include bounded Full Presence recovery step, cause and timing evidence in
  existing activation failure logs while preserving deadlines and protocol results.
  / 在现有激活失败日志中保留有界的 Full Presence 恢复步骤、原因及计时证据，期限与协议结果不变。

- Reduce enabled diagnostics memory by indexing retained events through their
  ring slots instead of storing duplicate complete events.
  / 启用诊断时，通过环形缓冲区槽位索引事件，消除完整事件副本的额外内存占用。

- Reclaim idle Channel replication authority state after admitted callbacks and
  follower repairs complete, preventing historical Channels from accumulating
  in memory while preserving durable recovery.
  / 通道卸载后，在已接收回调与副本补齐完成时回收复制权限状态，避免历史通道持续占用内存，并保留持久化恢复能力。

- Custom local lifecycle tests can pair hot P95 with full-sync P95 while retaining full-sync P99.9, with separately versioned reports. / 本地生命周期测试可成对使用热消息与完整同步 P95，保留完整同步 P99.9，并以独立版本报告门禁。

- Optional SEND diagnostics now show the longest original permission RPC interval using existing clocks, including when RPC sampling is off; permission policy and sampling stay unchanged. / 可选 SEND 诊断复用现有时钟显示原请求最长权限 RPC 区间，RPC 采样关闭时也可观测，权限策略和采样行为不变。

- Preserve independent P99.9 hot-message tail samples in optional local diagnostics without increasing sample capacity or changing latency gates. / 本地可选诊断在原有采样容量内保留独立 P99.9 热消息尾样本，延迟门禁不变。

- Allow an explicit P95 hot-message latency policy in custom local lifecycle tests, with independent P99.9 protection and correctly labelled reports. / 本地生命周期测试可显式使用热消息 P95 门禁，保留独立 P99.9 保护并准确标注报告。

### 📚 Documentation / 文档

- Align the private Debug and Presence control interface inventories with source
  registrations, including the SEND attempt query's mandatory bearer boundary.
  / 同步私有 Debug 与 Presence 控制接口文档，明确 SEND attempt 查询必须配置 Bearer Token。

- Update Flutter EasySDK tutorials to 1.2.1 and add bilingual streaming examples
  for independent peers, typed stream settings, live events and backend recovery.
  / Flutter EasySDK 教程升级到 1.2.1，补充独立连接、流消息设置、实时事件和后端恢复示例。

- Update iOS EasySDK tutorials to 1.2.0 and add bilingual native stream-message
  examples, including live events, terminal snapshots and backend recovery.
  / iOS EasySDK 教程升级到 1.2.0，补充实时事件、终态快照和业务后端恢复的原生流消息示例。

- Update Android EasySDK tutorials to 1.1.0 and add bilingual stream-message
  examples for live events, parent messages and reconnect recovery.
  / Android EasySDK 教程升级到 1.1.0，补充实时流事件、基础消息和重连恢复的中英文示例。

- Add a prominent online Demo home entry to both project READMEs, alongside
  the local launcher instructions. / 中英文项目 README 明确提供在线 Demo 首页入口，
  同时保留本地启动指南。

### 🐛 Bug Fixes / 问题修复

- Wait for durable person-channel discovery before accepting the first ordinary
  persistent message, fixing successful sends temporarily missing from history
  and conversation sync. Bind readiness to final append authority across
  deletion/recreation and retries. Queue and coalesce concurrent cold preparations
  within fixed limits to absorb ingress bursts. Ready channels reuse existing permission reads.
  Upgrade cluster nodes together for preparation RPC and append request version 4.
  / 修复单聊首条持久化消息发送成功后暂时查不到历史和会话的问题；热会话复用权限读取。
  目录就绪状态绑定到最终追加代际，防止删除重建与重试越代；内部 RPC 需集群节点配套升级。
  冷会话准备在固定容量内排队和合批，减少并发首发突发时的拒绝与积压。

- Keep the first chat-lifecycle grant on distinct senders when its active person pool is scarce by preferring other eligible group members. / 生命周期压测首批发放在单聊发送者不足时优先选择其它合格群成员，避免重复占用发送者。

- Retain bounded clock evidence when lifecycle grant ticks are rejected, preserving their original timing guards, verdicts, and cleanup. / 生命周期压测拒绝发放 tick 时保留有界时钟证据，原时间校验、判定和清理行为保持不变。

- Retain bounded authority-side source phases for timed-out Presence registration and commit, preserving protocol outcomes and deadlines. / Presence 注册和提交超时时保留有界的权威节点阶段信息，协议结果与期限保持不变。

- Link shared permission-read RPC diagnostics to original SEND attempts using existing samples, without changing permission decisions or RPC sampling. / 共享权限读取可关联到原始 SEND 的既有 RPC 样本，便于定位等待，不改变权限决策或 RPC 采样。

- Extend opt-in SEND attempt diagnostics with bounded shared permission and pre-append timings to locate slow-message preparation. / 可选 SEND 诊断增加有界的共享权限与追加前准备计时，辅助定位慢消息。

- Preserve bounded authority-side failure details for Full Presence registration and commit, improving diagnosis of rejected connections without changing protocol results. / Full Presence 注册和提交失败时保留有界的权威节点诊断信息，便于定位连接拒绝原因，协议结果不变。

- Add bounded local post-workload SEND/RPC evidence export for slow-message diagnosis, preserving workload outcomes and cleanup. / 增加本机负载结束后的有界 SEND/RPC 证据导出，辅助慢消息诊断并保留原负载结果和清理责任。

- Add opt-in bounded samples for successful hot SENDs above configured P99, preserving original timeout evidence and acceptance gates. / 为超过配置 P99 的成功热消息补充可选、有界采样，保留原超时证据和验收门禁。

- Measure configured benchmark hot-message latency limits, including 600ms,
  exactly instead of rejecting limits between histogram buckets.
  / 精确统计压测热消息延迟门限，支持 600ms 等位于直方图桶间的配置，避免观测校验提前失败。

- Keep benchmark group members on their group's worker so reducing the online
  population does not strand sampled group messages before latency measurement;
  preserve their original product gateway distribution across nodes.
  / 压测群成员与群所属进程对齐，避免降低在线人数后抽样群消息无法发送、提前中断延迟测试，
  同时保留群成员原有的跨节点网关分布。

- Attempt bounded initial Presence recovery before opening business entries,
  reducing contention between first logins and durable token provisioning.
  Unavailable targets retain the existing fail-closed recovery path and deadlines.
  / 业务入口开放前执行有界 Presence 初始恢复，减少首次登录与令牌写入竞争；
  未完成分区仍按原有校验和期限处理。

- Avoid a redundant Controller read-quorum round before fenced Presence claims;
  successful claims still require their own durable Raft apply receipt.
  / Presence 代号提交减少一次重复的一致性读等待，成功仍以自身 Raft 持久化回执为准。

- Overlap independent Presence owner Begin checks within the original node-wide
  control-call bound, retaining owner deadlines and late-provider cleanup.
  / Presence 各节点恢复确认在原节点总并发上限内重叠执行，保留原有期限与延迟返回的清理责任。

- Bound Presence recovery turns by page, row and byte work so small owner pages
  can finish without repeated queue waits; original deadlines and credits remain.
  / Presence 恢复按页数、行数和字节量限制执行量子，减少小页反复排队，
  保留原有期限与资源额度。

- Batch already-waiting Controller proposals and peer messages separately before
  durable Ready processing,
  keeping bounded turns, exact results, and the original durability checks.
  / Controller 已排队提案与节点间消息分别合批持久化，限制每轮处理量，
  保留逐请求结果与原持久性校验。

- Keep Controller Raft reads progressing during slow metadata persistence, with
  publication after durable success and unchanged quorum/applied checks.
  / Controller Raft 读取不再等待慢元数据写入；仍在持久化成功后发布，保留 quorum 与 apply 校验。

- Keep write readiness stable during unrelated Presence control updates while
  preserving real route-change and restart fences. / Presence 控制状态更新不再
  误伤写就绪探测，真实路由变化和重启的保护保持有效。

- Bound lifecycle benchmark full-sync concurrency across login bursts, retain
  queue wait in sync latency, and explicitly disable Top history in local runs.
  / 生命周期压测限制登录突发时的全量同步并发，等待时间计入同步延迟，
  本地测试明确关闭 Top 历史采集。

- Stop retaining hidden Top history when Top is disabled, while keeping resource
  and storage metrics fresh. / 关闭 Top 时不再保留隐藏历史，资源与存储指标继续更新。

- Reuse bounded transport observation batches to reduce temporary allocations,
  preserving exact counters and detached latency samples.
  / 传输观测复用有界事件批次，减少临时分配，保留精确计数和独立延迟样本。

- Retain fixed permission classifications and bounded failed SEND sequences in
  mixed benchmark warmup evidence without changing acceptance gates.
  / 混合压测预热证据保留固定权限阶段分类和有界失败发送序号，验收门禁保持不变。

- Reduce lifecycle benchmark connection memory with a single adaptive WKProto
  read buffer and an 8KiB initial size, preserving large frames and receive backpressure.
  / 生命周期压测连接改用单个按需扩容的 WKProto 读缓冲，初始为 8KiB，保留大帧和接收背压。

- Give hot lifecycle SEND attempts a separate two-second wait budget, including
  retries; retain five seconds for cold attempts and the existing latency limits.
  / 生命周期压测的热消息尝试（含重试）独立等待两秒；冷消息仍为五秒，延迟门禁不变。

- Export exact rolling latency gate evidence in lifecycle report v8, preserving
  terminal snapshots and existing thresholds; retain sampled storage preparation
  detail without attributing shared wall time to CPU or physical commit.
  / 生命周期报告升级为 v8，保留精确滚动延迟门禁及冻结终态，原阈值不变；
  采样细分存储准备耗时，共享墙钟时长不冒充 CPU 或物理提交耗时。

- Let lifecycle benchmark SDK and control commands progress between bounded
  work slices, retaining original deadlines and joined shutdown after caller
  cancellation; optionally retain bounded SDK handoff timings.
  / 生命周期压测器在有界工作分段之间处理 SDK 与控制命令，保留原截止时间
  及调用方取消后的完整退出所有权，可选记录有界 SDK 交接等待。

- Isolate Channel replication callbacks from network workers, retaining bounded
  result ownership and storage dependencies until shutdown has fully joined.
  / Channel 复制回调与网络工作协程分离；结果仍受容量约束，关闭超时后继续保留
  清理所有权与存储依赖，直至全部工作退出。

- Add bounded, optional wall timing around benchmark owner fairness yields,
  keeping dispatch deadlines and acceptance gates unchanged.
  / 压测可选记录 owner 公平调度让出期间的有界墙钟时长，保留原派发截止时间与验收门禁。

- Keep fresh SEND permission reads valid across unrelated control metadata
  updates while retaining exact authority and local migration guards.
  / 控制元数据更新不再误拒绝新鲜的 SEND 权限读取，保留精确权威与本节点迁移校验。

- Fence presence activation to committed authority generations and reconstruct
  complete Hash Slots through bounded owner pages; expired uncertain routes stay
  unavailable until verified. / 在线路由激活绑定已提交的权威代际，按有界 owner
  分页恢复整槽；过期但未核清的路由不会被误判为离线。能力校验支持集群公布地址
  与本节点监听地址不同的代理及 NAT 部署。

- Isolate slow benchmark-client submission from the lifecycle scheduling owner,
  retaining per-session order, original dispatch deadlines and retry capacity.
  / 生命周期压测隔离慢客户端发送准入，保留会话顺序、原始派发截止时间与重试容量。

- Reduce temporary allocations when reading presence route snapshots, including
  recovery readback and multiple devices, while preserving route order and ownership.
  / 减少在线路由快照查询（含恢复读回和多设备）的临时分配，保留路由顺序与结果独立性。

- Allow cold Go compilation within the scripts integration check's outer budget,
  retaining the full test set and its existing test deadlines.
  / 脚本集成检查的外层预算计入 Go 冷编译开销，保留完整测试集与现有测试截止时间。

- Preserve sampled request timing across background storage commits, separating
  append lock/preparation and commit admission/queue/collection waits.
  / 后台存储提交保留原请求采样关联，区分追加锁与准备、提交准入、排队及收集等待。

- Reduce temporary allocation for partially filled worker batches, including
  local quorum writes, while preserving batching and admission limits.
  / 减少工作队列未满批次（包括本节点 quorum 写入）的临时内存分配，保持组批及准入上限。

- Reuse WKProto tooling-client transport buffers between messages, clearing
  completed write requests and releasing temporary large-frame read buffers.
  / WKProto 工具客户端复用收发缓冲区，清除已完成写请求引用并释放大报文临时读取缓冲区。

- Skip lifecycle worker online-table expiry scans and locking when no session
  can be due, preserving SEND leases and cleanup admission. / 生命周期压测在
  无会话可能到期时跳过在线表扫描与加锁，保留发送租约及清理准入规则。

- Add optional Linux process CPU and monotonic bounds for benchmark dispatch
  misses, exported privately after worker join without changing acceptance gates.
  / 压测可选记录 Linux 进程 CPU 与单调时钟边界，辅助分析发送派发停顿；
  worker 回收后私有导出，保持原验收门禁。

- Judge natural cooling from each lifecycle probe's actual request interval,
  avoiding false early-absence failures from queued ticks; uncertain boundary
  reads require fresh proof and keep the original deadlines. / 生命周期自然冷却
  按每批实际探测区间判定，避免排队 tick 导致“提前缺失”误报；跨边界观测
  须重新取得明确证据，保留原截止时间与门禁。

- Preserve complete terminal benchmark metric responses across bounded files
  when a valid response exceeds 4 MiB, while retaining collection budgets and
  evidence-completeness gates. / 压测终态指标响应超过 4 MiB 时按有界文件完整保留，
  避免合法响应被误判为证据采集失败，保持采集预算和证据完整性门禁。

- Add a default-off runtime trace for lifecycle benchmark workers to inspect
  dispatch stalls from native checkpoint observations through one asynchronous
  capture and private, size-limited artifacts. / 生命周期压测 worker 可选在原生观测
  时采集一次异步运行时轨迹，辅助定位发送
  调度停顿；默认关闭，诊断文件保持私有并限制大小。

- Add default-off, bounded SEND attempt diagnostics that keep original attempts
  separate from retries and link retained gateway observations to exact RPCs.
  / 新增默认关闭的有界 SEND 尝试诊断，区分首次尝试与重试，并关联网关观测和精确 RPC。

- Link sampled storage requests to their actual shared physical commit and
  distinguish continuous waits, native commit facts and finalization boundaries.
  / 将采样存储请求关联至实际共享物理提交，区分连续等待、原生提交计时和清理边界。

- Release unrelated Channel locks while a leader append batch waits for busy
  Channels, and honor cancellation before storage admission. / leader 批量追加
  等待忙 Channel 时释放无关锁，并在存储准入前响应取消。

- Add opt-in bounded dispatch-deadline diagnostics to the chat-lifecycle load
  driver, exported after worker shutdown; coordinator and workers require the
  matching private protocol v15. / 生命周期压测可选保留有界发送截止分段诊断，
  worker 停止后导出，协调器与 worker 需使用匹配的私有协议 v15。

- Preserve exact SEND-to-RPC diagnostic references and bounded RPC tail samples,
  so operators can distinguish an observed request from missing lower evidence.
  / 保留精确的 SEND 到 RPC 诊断引用及有界长尾样本，区分已观测请求与缺失的下层证据。

- Keep chat-lifecycle queue observations off the primary scheduling owner, so
  slow client gauges cannot pause valid SEND arrivals or later grants.
  / 生命周期压测的队列观测不再占用主调度 owner，避免慢读取阻塞合法发送和后续 grant。

- Let ready peer exchanges use spare bounded target slots while another
  exchange delivers callbacks, preserving ordering and existing resource limits.
  / 复制 RPC 回调处理中允许可执行请求使用剩余目标槽位，保持顺序和原有资源上限。

- Retain bounded SEND append and ordered ACK-publication timings across admitted
  work, helping operators distinguish commit waits from result-publication waits.
  / 有界 SEND 诊断保留已接纳追加与有序 ACK 发布的分段计时，便于区分提交等待和结果发布等待。

- Join canceled native-package validation timers and watchdogs so bootstrap
  diagnostics retain their deadlines and cleanup across timer-start races.
  / 原生包验收取消时回收计时器及 watchdog，避免启动竞态阻塞诊断与清理。

- Tolerate transient owner RPC delays during presence reconstruction within one
  bounded read chain, and stop querying after every original call has failed.
  Complete owner proofs and caller deadlines remain required.
  / 在线路由恢复在统一读取时限内容忍短时 owner RPC 延迟；全部原始调用失败后停止
  多余查询，仍要求完整所有者证明并遵守调用方时限。

- Retain bounded per-worker grant failure phases and reasons in chat-lifecycle
  diagnostics while preserving control deadlines, retries and acceptance verdicts.
  / 生命周期压测诊断保留各 worker 的 grant 失败阶段与原因，保持控制超时、重试及验收判定不变。

- Release metadata and message backup snapshot views before stream completion,
  preventing database-close snapshot leaks during offline verification or early
  stream cancellation. / 元数据及消息备份流结束前释放快照，修复离线校验或提前
  关闭流后紧接着关闭数据库时的快照泄漏报错。

- Preserve already-known presence proofs during the same recovery request's
  readback, preventing a healthy lookup from failing when bounded-cache insertion
  evicts another requested proof. Authority and missing-proof checks remain.
  / 在线路由恢复读回保留本请求已确认的证明，修复缓存补入挤掉同页证明而误报未就绪；
  保留权威校验及缺失证明检查。

- Preserve closed CONNECT failure stages and anonymous handshake-to-presence
  RPC correlation in bounded diagnostics, without changing timeouts or verdicts.
  / 有界诊断保留 CONNECT 失败阶段及握手到在线路由 RPC 的匿名关联，
  保持原超时与验收判定不变。

- Distinguish chat-lifecycle offered-load under-delivery branches in bounded
  worker evidence, retain historical evidence compatibility, and collect legal
  full snapshots within finite size limits. Load, deadline and verdict rules stay
  unchanged. / 聊天生命周期压测以有界证据区分负载欠交付路径，兼容历史证据，
  并在有限大小内保留合法完整快照；负载、时限与判定规则保持不变。

- Decide RPC completion against the original deadline through one request-owned
  state, preserving timely responses when callers resume late while rejecting
  truly late replies. Send failures, explicit cancellation and connection-close
  handling keep their required precedence. / RPC 通过请求自有状态统一裁决完成与原始
  deadline，保留调用方延后恢复时已及时完成的响应，并拒绝真正迟到的响应；保留
  发送失败、显式取消和连接关闭的必要优先规则。

- Preserve available presence-provider failure stages on the existing gateway
  activation rejection log, including direct local authority calls; remote
  statuses without evidence remain unknown. / 网关原有激活失败日志补充可用的在线恢复
  provider 阶段，覆盖本节点权威调用；无阶段证据的远端状态继续保持未知。

- Split selected server RPC dispatch evidence into bounded admission, dequeue,
  executor, worker and cancellation points, retaining unknown late stages and
  the original execution limits. / 采样服务端 RPC 补充准入、出队、执行器、工作线程和
  取消处理点位；晚到阶段保持未知，原执行额度与门禁不变。

- Identify declared presence-owner operations in selected RPC diagnostics,
  including requests canceled while queued, without changing request bytes or
  execution policy. / 采样 RPC 诊断补充在线所有者操作类型，覆盖排队期间取消的请求，
  保留原请求字节与执行策略。

- Add closed presence-recovery failure reasons and observed shared-round phase
  timings to existing authority rejection diagnostics, preserving error mapping,
  budgets and protocol replies. / 在线恢复拒绝诊断补充固定原因和共享执行阶段耗时，
  保留原错误映射、预算及协议响应。

- Keep items rejected at Channel append eligibility out of the active batch
  when several leading items fail, preserving one completion per input.
  / 修复批次开头连续多条请求失效时被重复纳入活动集的问题，保持每项只完成一次。

- Let an in-flight RECVACK finish within its existing write deadline when a
  chat-lifecycle benchmark session expires or stops.
  / 聊天生命周期压测会话到期或停止时，允许已接手的 RECVACK 在原写入时限内完成，保留真实失败判定。

- Preserve a recorded product terminal result during benchmark Stop cleanup
  instead of also reporting it as an internal generator error.
  / 压测驱动停止清理时保留已记录的产品终态，避免再次误记为内部生成器错误。

- Read back routes at the same authority fence when concurrent recovery has
  already supplied proof, preserving failed and proven siblings independently.
  / 修复并发恢复已补齐路由证明后仍返回旧未就绪错误的竞态，各组独立保留原结果。

- Preserve the monotonic latency-window positions in serialized lifecycle
  reports so wall-clock rounding cannot invalidate measured evidence.
  / 长稳报告显式保存单调计时位置，避免 JSON 时间戳舍入导致有效延迟证据被拒绝。

- Reconcile already verified SENDACK completion before benchmark retry
  registration or terminal decisions can misclassify it, and preserve the requested
  short Linux smoke timeline when rendering the expanded lifecycle configuration.
  / 修复 SENDACK 已验证完成但驱动尚未消费通知时的重试误判，并修复新增延迟字段后
  Linux 短测时间参数未正确派生的问题；真实失败和正确性门禁保留。

- Record fixed presence-activation failure stages, including redacted authority
  stages for failed remote registration/commit, while preserving protocol reasons
  and retry decisions. / 在线激活失败补充固定阶段，远端注册/提交失败仅记录脱敏阶段，
  保留原协议错误码和重试决策。

- Separate chat-lifecycle latency qualification from resource warmup, label local
  diagnostics and formal-protocol evidence explicitly, and expose confirmed
  first-attempt deadline misses with their observation coverage. Correctness and
  numerical latency limits remain unchanged; old reports cannot qualify a new run.
  / 分离聊天长稳延迟与资源预热窗口，明确本地诊断和正式协议证据范围，补充首试
  超时下界及观测覆盖；保留正确性和延迟数值门禁，旧报告不能替代新合同验收。

- Expose optional native timing for completed physical message commits alongside
  coordinator phases; publication/WAL-sync waiting remains explicitly combined.
  / 消息物理提交补充原生等待统计，明确区分不可用观测，并保留发布与 WAL 同步
  等待的组合口径。

- Extend sampled Channel-authority RPC timing through writer preparation and the
  first selected append effect, preserving each caller's observation ownership
  across shared batches, idempotency deduplication and projected retries. Backend
  phases distinguish metadata work, runtime admission and Future waiting.
  / Channel 权威节点 RPC 采样补充 writer 准备、首个 append effect 及后端元数据、
  运行时准入和 Future 等待分段；去重和重试仍保留每个调用方自己的观测归属。

- Preserve message and metadata read-cache headroom when Pebble retains writable
  and recycled memtables. Their default combined cache budgets become 512 MiB
  and 320 MiB per node; this increases potential memory use, not an RSS limit.
  / 为消息与元数据存储分别计入读缓存和 memtable 额度，避免回收缓冲占满读缓存；
  默认组合额度分别为每节点 512 MiB、320 MiB，潜在内存占用增加，并非进程内存上限。
  Storage metrics and Grafana panels also expose cache occupancy, hits/misses
  and reserved memtable arena bytes. / 存储指标和 Grafana 面板同步展示缓存占用、
  命中/未命中及 memtable 内存预留。

- Distinguish sampled RPC receive-observer, response-dispatch and caller-resume
  delays, retaining the server's pre-dispatch interval without moving existing
  timing boundaries. / RPC 采样区分接收观测、响应分派及调用恢复等待，补充服务端
  分派前区间，保留原有计时边界。

- Coalesce compatible queued Slot Raft writes into one durable Save while
  preserving each task's replication acknowledgment, apply order and resource
  limits. / 合并 Slot Raft 队列中兼容的写入，减少串行落盘轮次，同时保留每份任务的
  复制确认、应用顺序和资源上限。

- Report sampled same-Slot storage-count pauses separately from Raft worker
  occupancy and asynchronous Save overlap, preserving cancellation boundaries.
  / Slot 读取采样单独记录存储额度暂停，与 Raft worker 占用、异步 Save 重叠区分，
  并按调用取消边界裁剪。

- Return shared Raft workers when a Slot's storage task limit is full, resuming
  its FIFO when capacity is returned; finish queued proposals when their
  Slot closes or fails. / Slot 存储任务达到上限时让出共享 Raft worker，额度归还后
  恢复原队列；关闭或故障时正确结束仍在排队的提案。

- Distinguish sampled Slot owner storage fallback, drain and Save-admission time
  from ordinary asynchronous Save overlap, with fixed-size per-read observations.
  / Slot 读取采样区分 owner 存储回退、排空和写盘准入时间，与普通异步 Save 重叠分开记录。

- Avoid transient Slot read-busy errors when a majority has committed newer logs
  while local asynchronous storage catches up; fresh reads still wait for durable
  application of their required index. / 多数副本已提交新日志而本节点异步写盘尚未完成时，
  避免错误拒绝 Slot 读取；读取仍等待所需位置持久应用。

- Process Slot Raft storage through bounded asynchronous lanes to allow safe
  heartbeat and fresh-read progress during asynchronous writes, while retaining
  durable acknowledgments, application ordering and shutdown/recovery fences.
  / Slot Raft 使用有界异步存储队列，让安全的心跳和新鲜读取在异步写盘时继续推进，
  保留落盘确认、应用顺序及关闭和恢复屏障。

- Retain bounded cumulative Save/Send coverage for sampled Slot read phases
  and expose the Raft engine's real WAL fsync, write-stall and slow-disk metrics.
  / Slot 读取采样补充有界的 Save/Send 分阶段累计覆盖，并接入 Raft 存储实际的
  WAL fsync、写停顿和慢磁盘指标，避免把缺失观测当作零等待。

- Retry a complete acceptance snapshot inventory when a published or reclaimed
  snapshot disappears during measurement, within the original collection budget.
  Missing or invalid evidence still fails validation.
  / 验收采集遇到快照发布或回收导致文件消失时，在原时间预算内重新完整扫描；
  缺失或无效证据仍拒绝通过。

- Batch already-queued durable sends to the same Channel within bounded execution
  cohorts, preserving original callback order, caller deadlines and retry order.
  / 同频道已排队的持久化消息按有界执行批次合并，保留原回调顺序、独立超时和重试顺序。

- Retain waiting permission reads within the existing call and byte budgets
  when execution slots are occupied, and batch already-waiting callers when a
  slot becomes available. Fresh reads, cancellation and execution limits remain.
  / 权限读取执行位占满时，在原调用与字节额度内保留等待请求，执行位释放后合并
  已等待的调用；保留新鲜读取、取消和执行并发上限。

- Include observed permission-read reservation limits and occupancy in existing
  SEND busy warnings, preserving their error causes and replies.
  / SEND 权限读取繁忙日志补充触发的配额及当时占用，保留原错误原因和响应。

- Include observed SEND timeout stages in existing gateway warnings: Channel
  predecessor and ready-worker waits, routing, and pre-callback delay. Single-item
  routes also distinguish authority resolution, admission, local completion,
  remote forwarding and retry waits without changing deadlines or replies.
  / 网关 SEND 超时日志区分同频道前序、就绪任务、路由及回调前等待；单条路由进一步
  区分归属解析、准入、本地完成、远端转发和重试等待，保留原超时与响应。

- Schedule presence recovery by prepaid decoded-result ownership while retaining
  each call's route limit, deadline and authority fences. / 在线路由恢复按结果实际占用的
  资源调度批次，保留原路由条数、超时和一致性校验，避免少量结果耗尽调用额度。

- Preserve RPC request, connection and dependency ownership when shutdown or
  startup rollback exceeds its caller budget; a later stop joins the same work.
  / 停机或启动回滚超时后继续保留 RPC 请求、连接及其依赖，后续停止操作会等待同一批任务完成清理。

- Batch concurrent cold presence recovery through bounded fair admission, retain
  independent caller route limits, and cancel timed-out read-only presence RPCs.
  / 在线路由冷恢复通过有界公平调度合并并发读取，保留各请求独立路由上限，
  并及时取消已超时的只读 presence RPC。

- Add opt-in bounded RPC phase samples to the existing diagnostics interface,
  correlating caller and receiver queue, handler, Slot read barrier, storage
  commit and response-write intervals, with bounded presence recovery capacity metrics.
  / 现有诊断接口新增默认关闭的有界 RPC 分段观测，可关联调用端与接收端的
  排队、处理、Slot 读屏障、存储提交和响应写回阶段，并提供有界的在线路由恢复容量指标。

- Identify storage-overlap scan failures with fixed diagnostic reasons while
  preserving scan limits and missing-evidence decisions.

- Keep Top ACK-count publication independent of the shared metrics ingestion
  lock so storage observations cannot hold up delivery ACK bookkeeping.

- Report gateway actor-ready queues without a fixed item capacity instead of
  treating their initial slice allocation as a hard limit. Queue depth and
  admission behavior remain unchanged, avoiding false metrics-parse failures.

- Collect concurrent SEND permission facts for up to 5 ms so paced callers share
  fresh barriers within the existing cohort, call and byte limits; idle reads
  of one fact or two distinct facts remain immediate. / 并发发送权限事实最多收集
  5 毫秒，使分批到达的调用在原有批次、调用和字节上限内共享新鲜读取屏障；
  空闲时单事实或两个不同事实的读取仍立即执行。

- Identify the queue family and missing-capacity or over-capacity guard when
  acceptance metrics are rejected, retaining the same strict validation.
  / 验收指标被拒绝时区分队列类型及容量缺失或超限，保留原有严格校验。

- Give queued Slot proposals and permission-read controls a turn while Raft
  continues producing Ready work, retaining persistence and fresh-read fences.
  / Raft 持续产生 Ready 时仍调度已排队的 Slot 提案与权限读取控制，保留持久化及新鲜读取屏障。

- Complete independent person-directory source Slots concurrently within the
  existing ten-proposal bound, so a slow Slot does not serialize a projection page.
  / 私聊目录的独立源 Slot 在现有十路提案上限内并行完成，避免慢 Slot 串行阻塞整页投影。

- Allow up to 16 independent cold presence recovery rounds while retaining the
  128 MiB owned UID byte budget and existing owner-read deadlines.
  / 在线路由冷恢复允许最多 16 个独立恢复组并行，保持 128 MiB 自有 UID 字节预算及原有 owner 读取时限。

- Keep runtime queue depth, capacity and byte gauges coherent within each
  metrics scrape when queue observations change concurrently.
  / 队列状态并发变化时，同次指标采集保持运行时队列深度、容量和字节数一致。

- Identify bounded parser rejection reasons for failed chat-lifecycle metrics
  sources while preserving report validity and existing failure outcomes.
  / 聊天生命周期指标采集失败时补充有界的解析拒绝原因，保持报告有效性与原有失败判定不变。

- Identify failed service-source positions and bounded metrics-fetch categories
  when chat-lifecycle finalization cannot complete, preserving report validity.
  / 聊天生命周期验收结束时补充指标采集失败的服务来源位置与有界类别，保持报告有效性判定不变。

- Coalesce cold presence recovery by UID and authority identity so unrelated
  proofs can progress within bounded owner admission. New cold UID bytes are
  limited to 32 MiB per page; oversized pages remain explicitly not ready.
  / 在线路由冷恢复按 UID 和权威身份合并，在有界 owner 准入内允许无关证明继续推进；
  每页新恢复 UID 字节限制为 32 MiB，超限明确返回未就绪。

- Identify metadata-checkpoint rejection stages in chat-lifecycle diagnostics
  while retaining incomplete-report failures and prior product observations.
  / 聊天生命周期诊断细分元数据核算拒绝阶段，保留报告不完整失败和此前产品观察。

- Retain bounded chat-lifecycle finalization failure stages and prior product
  observations without changing report validation or release verdicts.
  / 聊天生命周期验收结束失败时保留有界的失败阶段和此前产品观察，不改变报告校验或发布结论。

- Distinguish busy SEND acknowledgements in metrics and include exact message
  identities in existing incomplete online-delivery warnings.
  / 指标单独标识发送繁忙回执，在线投递未完成告警补充精确消息编号与序号。

- Capture registered Go, process and Channel counters in cloud terminal evidence,
  so missing metric coverage remains distinguishable from a zero value.
  / 云端终态诊断按实际导出名称收集 Go、进程和频道计数指标，明确区分缺失覆盖与零值。

- Cancel and join local threshold profile requests even when a signal arrives
  during request startup, preserving interruption metadata and removing partial
  files. / 本地阈值性能采样在请求启动期间收到信号时也会完整取消并等待请求结束，
  保留中断元数据并清理临时文件。

- Retain bounded cloud chat-lifecycle worker failure examples and terminal status,
  and collect presence/delivery metrics in fixed partitions anchored to the
  terminal report. Partial collection stays explicit and preserves the original
  workload verdict. / 云端聊天生命周期验收保留有界的工作节点失败样本与终态状态，
  按终态报告时间分片收集在线路由和投递指标；采集不完整仍明确记录并保留原始负载结论。

- Wait for protocol readiness in original-v2 migration acceptance after the
  first imported-history check, and retain connection-failure diagnostics.
  / 原 v2 迁移验收先核对导入历史，再等待协议就绪后验证原凭证，保留连接失败诊断。

- Preserve pending readiness when a history recovery barrier is locally durable
  and all missing voters explicitly need replica catch-up; keep ambiguous and
  conflicting failures closed. / 历史恢复屏障在本地已持久化且缺失副本均明确需要
  追赶时保留未就绪状态，未知故障和冲突仍严格拒绝。

- Allow a new cloud chat-lifecycle request to lower its budget ceiling while
  preserving the cleanup reserve through rehearsal, formal execution and remote
  cost guards. / 新云端聊天生命周期请求可向下调整预算上限，预演、正式运行和远端
  费用守卫保持同一预算及清理预留，不扩展既有请求的续跑权限。

- Accept systemd's empty `Job=` as no queued job during cloud chat-lifecycle
  startup, while rejecting missing or malformed state fields consistently on
  Bash 3 and Bash 5. / 云端聊天生命周期启动兼容 systemd 用空 `Job=` 表示无排队
  任务，避免误停正常运行的服务；Bash 3/5 均明确拒绝缺失或畸形状态字段。

- Preserve the full prior cloud Quote reserve when explicitly restarting a
  released pre-clock rehearsal, authenticate its cleanup and producer evidence,
  and carry that reserve through formal qualification without blocking cleanup.
  / 显式接续已释放的计时前预演失败时，核验前序身份与清零证据并继承完整报价预留，
  正式验收继续累计该费用；证明失败不阻碍已有资源清理。

- Verify the exact open tracking Issue before cloud chat-lifecycle procurement,
  and preserve bounded exit evidence when workload preparation stops before its
  measurement clock starts. / 云端聊天生命周期验收在采购前检查对应的开放跟踪 Issue，
  并在负载计时前退出时保留有界的退出证据。

- Complete Analysis close and local cleanup after failures on Bash 5, and join
  active chat-lifecycle steps after operator signals while preserving the
  original exit status. / 修复 Bash 5 下失败退出时跳过 Analysis 关闭和本地清理、
  操作员发出信号后未等待聊天生命周期活动步骤结束的问题，保留原始退出码。

- Raise the local chat-lifecycle shakeout's default SEND budget to 500/s so its
  2,500-user bootstrap can complete mandatory conversation activity before
  expiry; retain all latency and correctness thresholds. / 本地聊天生命周期预检
  默认发送预算提高至 500 条/秒，使 2,500 用户的启动会话活动能在到期前完成；
  延迟和正确性门槛保持不变。
- Automatically reduce recent messages per conversation when legacy sync would
  exceed 10,000 requested messages, while preserving selected conversations and
  the 32 MiB payload limit. / 旧式会话同步请求超过 10000 条最近消息额度时，自动
  降低每个会话的消息数，保留选中会话及 32 MiB 载荷限制。

- Stop nested MQTT subscription cleanup when the original caller is canceled,
  before further contention reads or source sealing; preserve owner fencing
  and deadlines. / MQTT 订阅清理的嵌套操作及时检查原始调用方取消，停止后续争用
  读取和源封口，保留 Owner 栅栏与原有期限。

- Return a retryable history-read response while Channel quorum recovery is
  incomplete after restart, including migrated clusters; preserve local storage
  errors and reject reads/writes until recovery is proven. / 集群重启后（包括迁移
  集群），频道 quorum 恢复未完成时，历史读取返回可重试响应；保留本地存储错误，
  恢复证明完成前不放行读写。

- Separate Channel lifecycle from Leader runtime activity in Manager; idle
  channels display as inactive, and listing channels no longer wakes cold
  runtimes. / 管理台分开显示频道生命周期与 Leader 运行时活跃状态，空闲卸载后显示
  非活跃，查询频道列表不再唤醒冷频道。

- Let chat-lifecycle startup health checks converge within a shared 30-second
  deadline, and report bounded, redacted probe outcomes. Remove a GNU awk
  warning from host I/O summaries. / 聊天生命周期压测启动前使用共享的 30 秒期限
  等待健康检查收敛，记录有界脱敏诊断，并消除主机 I/O 摘要的 GNU awk 警告。

- Export storage commit batch histograms from one consistent snapshot so active
  metric scrapes preserve qualification baselines. / 存储提交批次直方图使用一致快照导出，
  避免活跃写入期间采集到跨时刻计数而丢失压测基线。

- Keep compatible queued storage writes in one bounded commit batch after a
  collection timer expires during a scheduler pause, avoiding unnecessary
  synchronous commits. / 提交线程调度暂停导致收集计时器到期后，继续有界合并已排队的
  兼容写入，减少不必要的同步提交。

- Preserve seeded subsecond arrivals in chat-lifecycle benchmarks instead of
  releasing each second's entire SEND budget together, and show the terminal
  diagnostic summary directly in Action logs. / 聊天生命周期压测按固定种子保留
  秒内消息到达时间，避免每秒发送预算集中释放，并在 Action 日志直接显示终态诊断摘要。

- Combine concurrent SEND permission facts before fresh quorum reads, with bounded
  collection and independent cancellation, to reduce repeated RPC work. / 在新的
  quorum 读取前有界合并并发 SEND 权限事实，保留独立取消，减少重复 RPC 工作。

- Size bounded fresh-permission read admission for clustered SEND arrivals to
  reduce queueing before quorum reads. / 调整有界权限读取准入容量，减少集中到达的
  SEND 在 quorum 读取前的排队等待。

- Limit cold Channel metadata collection to 20 ms so first group SENDs and
  following messages avoid a fixed 500 ms initialization delay. / 将冷频道元数据
  收集窗口限制为 20ms，避免群聊首次发送及后续消息固定等待 500ms 初始化。

- Reduce concurrent SEND permission-read overhead by combining queued Slot
  reads into one fresh quorum confirmation, while preserving cancellation,
  leadership and durable-apply checks. / 合并同批排队的 Slot 权限读取，减少并发
  SEND 的重复 quorum 确认开销，保留取消、领导权及持久化应用检查。

- Restore Stream Demo connection recovery after expired test credentials, show
  both-peer connection readiness and readable errors, and bound WebSocket
  handshakes. / 流式 Demo 在旧测试凭据失效后可重新创建会话，显示双端就绪状态和
  清楚的错误提示，并限制 WebSocket 握手等待时间。

- Select test-account credential creation by default in the Chat Demo, while
  allowing existing-token login by unchecking it; public deployments can pin a
  separate chat UI revision. / 聊天 Demo 默认勾选创建或更新测试账号凭据，取消勾选可使用
  已有 Token；公网部署支持单独固定聊天前端版本。

- Pin the public Demo deployment example to the beta.24 image and matching source
  so new deployments include the self-chat fix. / 公网 Demo 配置示例固定到 beta.24
  镜像与对应源码，新部署直接包含自聊修复。

## [v3.0.0-beta.24] - 2026-10-03

### 🐛 Bug Fixes / 问题修复

- Project one UID membership for self-chat so MQTT-enabled clusters can complete
  its directory preparation without blocking other person messages in the same
  Slot batch. / 自聊只投影一条 UID 成员记录，修复开启 MQTT 后自聊及同批单聊发送超时。

- Add configurable public Demo deployment with all business backends and correct
  WebSocket forwarding while retaining loopback one-command defaults. / 公网 Demo
  部署差异配置化，补齐业务后端与 WebSocket 转发，保留本地一键启动默认行为。

- Serialize exact-digest release image copies over HTTPS with HTTP/1.1,
  upload Alibaba Cloud layers in bounded chunks, and protect existing tags,
  avoiding interrupted bulk transfers. / 发布镜像按精确摘要串行同步，使用 HTTPS 与
  HTTP/1.1，对阿里云镜像层分块上传并保护已有标签，避免大层传输中断。

## [v3.0.0-beta.23] - 2026-10-02

### 🚀 New Features / 新功能

- Add a live product-launch Demo to the one-command catalog, with real SDK
  barrage and likes, host announcements, per-room viewer mute/unmute, and current
  state recovery without offline barrage replay. / 一键 Demo 首页新增新品发布会
  直播场景，支持真实 SDK 弹幕与点赞、主播公告、房间禁言/解除，重连恢复当前状态而不补播旧弹幕。
- Add MQTT 5 over WebSocket for direct browser clients, with an independent
  listener, negotiated `mqtt` subprotocol and binary messaging. / 新增 MQTT 5
  WebSocket 接入，浏览器可直连独立监听器，协商 `mqtt` 子协议并使用二进制消息。
- Add the MQTT smart-store Demo to the one-command catalog: simulate a freezer
  alarm, issue a cooling command, observe device receipts and recovery, resume
  offline alerts, and collaborate with an IM colleague. / 一键 Demo 首页新增 MQTT
  智能门店场景，体验冷柜告警、远程制冷、设备回执与恢复、离线告警和 IM 同事协作。

## [v3.0.0-beta.22] - 2026-10-02

### 🚀 New Features / 新功能

- Add bilingual MQTT development-preview guides for authentication, topics, messages,
  persistent sessions, Wills, HTTP/SDK interoperability and troubleshooting, with a
  pinned Node.js first-message example. / 新增 MQTT 开发预览中英双语专题及固定版本
  Node.js 收发示例，覆盖认证、Topic、消息、持久会话、遗嘱、互通与排障。

- Keep main's send-policy/stream RPC and Slot command identities when integrating
  MQTT: metadata/owner RPCs use 106/107 and Session/subscription/cursor commands use 80/81/82.
  Pre-integration MQTT development Raft logs are not an upgrade source; start from
  pre-MQTT data or a separately verified data migration. / MQTT 集成保留主线已有的
  发送策略和流事件编号：元数据/Owner RPC 使用 106/107，会话/订阅/游标命令使用 80/81/82。
  集成前开发候选的 MQTT Raft 日志不支持直接升级；需使用启用 MQTT 前的数据，
  或经过单独验证的数据迁移。

- Bound MQTT shared replay responsibilities by node and cluster storage capacity,
  preserve accepted replay at exhaustion, and reopen admission after proved
  retirement. Recovery barriers no longer appear as MQTT messages. Matched cluster
  nodes/tools and a cold rollout are required. / MQTT 共享回放增加节点与集群容量上限，
  容量满时保留已接收消息，确认回收后恢复接收；重启恢复记录不再误投递为 MQTT 消息。
  部署需使用匹配版本的节点和工具，并停机升级。

- Reclaim MQTT Will capacity after an unissued Started attempt is durably sealed
  and current permission is revoked. Preserve unknown issued/legacy effects;
  matched cluster runtimes and tools are required. / MQTT Will 已进入 Started
  但尚未签发追加许可时，可在持久封口且当前权限明确撤销后安全终止并释放容量；
  已签发或旧格式的未知结果继续保留，集群运行时与工具需使用匹配版本。

- Recover MQTT Wills interrupted after admission but before append submission using a durable origin submission fence; keep already-issued and older-version unknown attempts pending. / MQTT Will 在准入后、append 提交前中断时，可凭持久化提交栅栏安全恢复；已获提交许可及旧版未知执行继续待确认。

- Reclaim retained MQTT Will dispatch records on journal capacity pressure only after fresh Slot evidence proves terminal or superseded execution, preserving current and uncertain recovery records. / MQTT Will 派发日志容量不足时，凭新的 Slot 终态或更新执行代次证据有界回收残留记录，保留当前任务和未知结果的恢复证明。

- Recover MQTT Wills interrupted after Started and before dispatch when their exact executor supplies durable sealed non-dispatch proof. Preserve original committed identity and keep admitted unknown effects pending; matched cluster nodes are required. / MQTT Will 在 Started 后、派发前中断时，可凭原执行器的持久封存未派发证明恢复；保留已提交消息身份，已准入但结果未知的任务继续待确认，集群需使用匹配版本。

- Admit restores and release their exact archive lease in one transaction, so later cleanup cannot report a confirmed job as failed. Preserve unknown commit outcomes and foreign lease authority. / 恢复任务准入与其归档租约释放合并为一次事务，避免后续清理把已提交任务误报为失败；未知提交仍保持未知，不清除其他操作的租约。

- Reduce first MQTT group subscription waits by retaining completed preparation within one request, using its fresh replay plan for one fenced copy/anchor, and confirming replicas through a bounded joined cohort. Every replica and final authority remain required within the existing packet deadline. / 首次 MQTT 群订阅在同一请求内复用已完成的准备，使用本轮新规划进行一次受栅栏保护的复制与 anchor 提交，并有界并发确认副本；仍要求全部副本和最终权威确认，保持既有报文期限。

- MQTT automatically reactivates after backup restore without a process restart, using fresh Owner registries and workers while preserving persistent subscriptions and unfinished QoS 1 exchanges. Maintenance keeps connections fenced and old callbacks bound to their original runtime. / MQTT 备份恢复后可自动重新启用，无需重启进程；重建 Owner 注册表和工作器，保留持久订阅及未完成 QoS 1 交换，恢复期间关闭连接准入，旧回调仍绑定原运行时。

- MQTT unsubscribe keeps the same removal pending when a definite source sealing CAS loses to verified progress or an identical seal, preserving the first boundary and unfinished exchanges. Unknown commits and changed ownership/intent still fail closed. / MQTT 退订封口遇到明确 CAS 拒绝时，若新证据确认仅有进度推进或同意图封口，则保留待清理状态，保持原边界与未完成交换；未知提交及所有权、意图变化仍失败关闭。

- Combine MQTT delivery replay planning and anchored original reads under one fresh Channel authority, reducing repeated Slot barriers while retaining final ownership/permission checks and bounded read admission. Matched cluster binaries are required. / 合并 MQTT 投递的 replay 规划与锚定原文读取，减少重复 Slot 屏障，同时保留最终所有权、权限校验和有界读取准入；集群需使用匹配版本。

- Avoid MQTT disconnects during concurrent fanout and resubscription: retain nested recovery pressure as pending, bound preparation retries under exact intent/Owner checks, and yield on valid newer drain snapshots. Unknown outcomes remain failures. / 修复并发投递与重新订阅时的 MQTT 断连：嵌套恢复背压保留待确认状态，准备阶段在完整意图和 Owner 检查下有限重试，退订遇到有效新快照时保留待清理状态；未知结果仍失败关闭。

- MQTT subscription activation and removal tolerate bounded Session revision contention from renewal or progress, while preserving exact subscription/Owner checks and rejecting unknown commit outcomes. / MQTT 订阅激活和移除可在既有边界内处理续租或进度写入导致的明确版本拒绝；保留完整订阅与 Owner 检查，未知提交结果仍失败关闭。

- Group member preparation overlaps ordinary UID membership projection with eight bounded Slot proposal workers, preserving durable completion and cancellation cleanup. / 群成员准备通过最多 8 个受控 Slot 提案提交者并行投影 UID 成员索引，保留持久化确认和取消清理语义。
- Reduce idle MQTT delivery reads with bounded quiet hints, and wake interested connections after durable Channel commits and confirmed replay anchors. Full refresh and receive authorization remain enforced. / MQTT 空闲投递轮次通过有界提示减少读取，频道持久提交及 replay anchor 确认后定向唤醒连接；保留定期权威复查和发送授权检查。
- Add `wukongim_slot_read_barrier_duration_seconds{result}` to show how long Slot linearizable reads wait for ReadIndex and durable apply, labeled only by a fixed result set. / 新增 `wukongim_slot_read_barrier_duration_seconds{result}`，按固定结果类别展示 Slot 线性一致读等待 ReadIndex 与持久应用的耗时。
- Removed MQTT source bindings are now actually retired by background maintenance; previously they left the recovery index and were never rediscovered. Unprovable retirements back off from 1 second up to 10 minutes. / 后台维护现在会真正回收已移除的 MQTT 来源绑定；此前这些行离开恢复索引后不会再被发现。暂时无法证明可回收时，从 1 秒起退避，最长 10 分钟。

- Concurrent MQTT SUBSCRIBE requests to the same group no longer disconnect with an unclassified failure; per-request Channel metadata application now waits for a contended shard lock within the request deadline instead of failing as not ready. / 多个客户端同时订阅同一群时，不再因未分类错误被断开；按请求应用频道元数据时，遇到分片锁竞争会在请求时限内等待，而不是直接返回未就绪。

- Persistent MQTT Sessions now resume immediately after the owning node process crashes (SIGKILL, OOM, power loss) and restarts; a data-directory lock proves the previous boot is gone. A second process on the same data directory cannot start MQTT. / 持有 MQTT 持久会话的节点进程崩溃（SIGKILL、OOM、断电）重启后，会话可立即恢复；数据目录锁用于证明上一个进程已退出，同一数据目录的第二个进程无法启动 MQTT。

- Automatically reclaim ended MQTT Session children through the bounded consumer task pool, confirming exact-owner isolation when required and preserving successor lifetimes. Preserve cleanup markers on reconnect and tolerate definite same-owner disconnect races within the original acquisition bound. Add fixed aggregate backfill/completion metrics. / 已结束 MQTT 会话子记录可由有界消费者任务池自动回收，必要时确认准确 Owner 已停止执行，并保留新代会话；重连保留回收标记，并在原准入边界内处理同一 Owner 断开引起的明确版本冲突；新增固定维度补建及完成指标。

- Add resumable MQTT reclamation-index backfill and authoritative bounded discovery, including historical Sessions; incomplete coverage cannot appear empty. Matched writers are required and automatic scheduling remains under development. / MQTT 回收索引支持持久补建进度和有界权威发现，覆盖历史会话，未完成补建不会被当成空结果；要求匹配版本写入节点，自动调度仍在开发。

- Add bounded, replicated cleanup of ended MQTT Session children with a durable completion marker, retaining ClientID binding, newer lifetimes, source fences and independent Wills. Automatic scheduling remains under development. / 新增已结束 MQTT 会话子记录的有界复制清理及持久完成标记，保留 ClientID 绑定、新代会话、来源屏障和独立 Will；自动调度仍在开发。

- MQTT subscription preparation now waits within its existing bound when read-only replay planning is temporarily unready or backpressured; cancellation still stops the request and all-replica confirmation remains required. / MQTT 订阅准备遇到只读回放规划暂未就绪或容量压力时，在既有时限内等待；取消仍会终止请求，且保持全部副本确认要求。

- MQTT now exposes fixed SUBSCRIBE/UNSUBSCRIBE failure counters to distinguish closure paths without recording client identities or message content.
- MQTT 新增固定分类的订阅/退订失败计数，便于定位断连路径，不记录客户端身份或消息内容。

- Keep MQTT PUBACK progress through ordinary Session renewal or neighboring acknowledgements using bounded retries after definite version rejection, while preserving exact exchange identity and rejecting unknown write outcomes. / MQTT PUBACK 与会话续租或相邻确认并发时，仅对明确的版本拒绝做有界重试，保留原交换身份，未知写入结果仍停止处理。

- Automatically finish interrupted MQTT inbox/group subscription setup after disconnect, retaining prepared starts and rechecking permission before activation. Expose bounded background confirmation metrics. / MQTT 收件箱和群订阅建立中断后，可在断线状态自动续作，保留原消息起点并在激活前重检权限；新增后台完成确认聚合指标。

- Preserve the captured MQTT owner throughout inbox subscription preparation, rejecting takeover inside nested source work. Add offline group/inbox preparation for pending recovery. / MQTT 收件箱订阅准备全程绑定已捕获的 Owner，嵌套来源准备中发生接管时拒绝沿用新身份；新增离线群订阅和收件箱准备能力。

- Keep MQTT subscription setup waiting for native replica checkpoints, and retry definite unsubscribe CAS rejection only under unchanged intent and ownership. / MQTT 订阅建立有界等待副本原生提交水位；退订 CAS 明确拒绝后，仅在意图和所有权均未变化时做有限重试。

- Expose background MQTT subscription-removal confirmations as a fixed aggregate metric, including retries without client identity labels. / 新增 MQTT 后台退订完成确认的固定维度聚合指标，包含重试确认且不携带客户端身份标签。

- Automatically finish interrupted MQTT unsubscribe for inbox and group subscriptions after disconnect, including preparation before the first binding. Bounded recovery preserves unacknowledged exchanges and retries final state writes. Full crash and scale acceptance remains in progress. / MQTT 私聊收件箱和群订阅退订中断后可在断线状态自动续作，包括首条绑定写入前的中断；有界恢复保留未确认交换并重试最终状态写入。完整崩溃和容量验收仍在进行。

- Automatically sweep expired MQTT owner reservations and retry incomplete transport cleanup with bounded work and joined shutdown. Aggregate metrics retain visibility of unresolved effects. / MQTT 自动清理到期的连接所有权预留，并有界重试未完成的传输关闭；停止时等待任务结束，聚合指标保留未决副作用状态。

- Retire MQTT inbox qualifications after explicit Session ending or replacement through bounded background maintenance, preserving new lifetimes and independent source obligations. / MQTT 会话明确结束或被新代次替换后，有界后台维护会移除旧收件资格的候选索引，并保留新会话及独立的来源责任。

- Enforce MQTT Session quotas while clients are offline or their receive window is full, and maintain source completion through bounded background work. Fixed aggregate metrics expose progress; complete crash recovery, cleanup and scale acceptance remain in progress. / MQTT 客户端离线或接收窗口满时通过有界后台任务执行会话配额，并推进来源完成与清理；提供固定维度进度指标。完整崩溃恢复、清理与容量验收仍在进行。

- Drain MQTT owners before stopping Gateway transport, and persist proved graceful boot retirement for persistent-session restart. Preserve normal DISCONNECT during open/delivery cleanup to avoid spurious Wills. Abrupt-crash recovery remains under development. / MQTT 会话清理先于 Gateway 传输停止，保存正常退出凭据以恢复持久会话；修复连接初始化、投递清理竞态导致正常断连误发 Will 的问题。异常崩溃恢复仍在开发。

- Schedule due MQTT Wills through a bounded worker cohort, and preserve normal DISCONNECT intent when EOF cancels packet dispatch. Full crash recovery and MQTT acceptance remain in progress. / MQTT 到期 Will 已接通有界后台发布；修复 EOF 取消报文处理时正常 DISCONNECT 可能被误判为异常断线的问题。完整崩溃恢复及 MQTT 验收仍在进行。

- Add a default-off MQTT 5 TCP entry with bounded TOML/environment configuration, durable token authentication and MQTT/WK person-message interoperability. Full recovery, Will scheduling, restore reactivation and scale acceptance remain under development. / 新增默认关闭的 MQTT 5 TCP 入口，支持有界 TOML/环境变量配置、持久设备令牌鉴权及 MQTT/WK 私聊互通；完整恢复、Will 调度、备份恢复后重建和容量验收仍在开发。

- Accept empty MQTT PUBLISH and Will bodies through shared message admission, including explicit empty Webhook replacements, while preserving native payload validation. Full MQTT product access remains under development. / MQTT PUBLISH 与 Will 的空正文已可通过共享消息入口，Webhook 可显式替换为空；原生消息校验保持不变，完整 MQTT 产品接入仍在开发。

- Freeze MQTT Will hook output before publication so recovery preserves the actual body and original receipt without repeating transformations. Preparation can resume after lost replies; uncertain dispatch and complete MQTT access remain under development. / MQTT Will 发布前持久保存钩子处理后的正文，恢复时保留实际正文与原始回执，不重复改写消息；准备阶段可在丢回包后续作，未知发布结果的安全重试和完整接入仍在开发。

- Preserve Channel authority generations across physical runtime deletion and recreation, rejecting stale prepared writes and retiring old person-directory work atomically. MQTT recovery can read runtime and retirement from one authoritative snapshot. Matched cluster binaries are required; full MQTT access remains under development. / 频道运行时物理删除、重建后保留并推进权威代次，拒绝旧追加请求，并原子撤销旧单聊目录任务；MQTT 恢复可在同一权威快照中读取运行时与删除代次。集群需使用匹配版本；完整 MQTT 接入仍在开发。

- Add bounded MQTT Will first-dispatch and committed-result recovery through existing message policy and cluster authority. Lost observations preserve original identity/time even after permission revocation; uncertain redispatch and product access remain under development. / MQTT Will 接通有界首次发布和已提交结果恢复，复用消息权限与集群权威；观察结果丢失且后续撤权时仍恢复原身份和时间，未知结果的重发及产品接入仍在开发。

- Route retained MQTT Will receipt queries through fresh Slot and recovered Channel authority, preserving original identity after history cleanup and restart and rejecting isolated warm readers. Queries are bounded and respect maintenance; Will execution and product access remain under development. / MQTT Will 回执查询接通最新 Slot 与已恢复频道权威，历史清理及重启后保留原身份，失去多数派的节点不能返回缓存结果；查询有界并遵循维护隔离，Will 执行和产品接入仍在开发。

- Expose retained MQTT Will receipts through the Channel storage adapter after leader/follower apply, history cleanup and reopen; committed-checkpoint and lifecycle checks remain mandatory. Cluster routing and Will execution remain under development. / 频道存储适配器支持读取主副本写入后保留的 MQTT Will 回执，历史清理及重开后仍可查询，并保留提交水位与生命周期校验；集群路由和 Will 执行仍在开发。

- Retain compact MQTT Will publication receipts when ordinary message history is trimmed, preserving identity and original time through restart and binary backup v4. Restore rejects conflicting proof before writing. Matched writers/tools are required; Will execution and product access remain under development. / 普通消息历史清理后保留 MQTT Will 的精简发布回执，重启和 v4 二进制备份恢复保留原消息身份及时间；恢复前拒绝冲突证明。要求匹配版本的写入节点和工具，Will 执行与产品接入仍在开发。

- Remove MQTT inbox subscriptions through bounded, resumable source draining: release unadmitted backlog while retaining QoS 1 exchanges and ACKs. Independent checkpoints survive Slot snapshots and owner takeover; matched writers/tools are required. Product access and automatic cleanup remain under development. / MQTT 收件箱退订支持有界、可恢复的来源清理，释放未发送积压并保留 QoS 1 交换及 ACK。独立进度支持 Slot 快照和所有者接管；要求匹配版本的写入节点和工具。产品接入及自动清理仍在开发。

- Establish MQTT inbox subscriptions through durable UID qualification and bounded existing-channel discovery, preserving confirmed progress across retries and owner takeover. Real single-node cluster coverage joins existing and future offline sources without qualification fixtures; product access remains under development. / MQTT 收件箱订阅先持久化 UID 资格，再分页准备已有频道；重试与所有者接管保留已确认进度。真实单节点集群验证已有频道和离线新来源，无需模拟资格记录；产品接入仍在开发。

- Preserve MQTT inbox scan progress for every supported directory ID up to 4096 bytes, including snapshot restore. Matched readers and tools are required for long checkpoints; product access remains under development. / MQTT 收件箱扫描进度支持目录允许的最长 4096 字节频道 ID，并在快照恢复后保留；长游标需要匹配版本的读取节点和工具，产品接入仍在开发。

- Prepare MQTT inbox sources automatically before ordinary persistent person writes through the shared appender, with bounded waiting and exact append fencing. Real single-node cluster coverage verifies offline first-message replay/accounting; complete MQTT product access remains under development. / 普通持久个人消息通过统一写入入口自动准备 MQTT 收件箱来源，等待有界并校验精确追加版本。真实单节点集群验证离线首条消息回放与计量；完整 MQTT 产品接入仍在开发。

- Preserve exact prepared-append authority through fresh cluster routing, forwarding and durable queues; person-directory deletion now advances the append fence atomically. MQTT automatic admission and product access remain under development. / 消息追加可携带准备时的精确版本，经过集群读取、转发和持久化队列仍保留校验；删除个人频道目录时原子推进追加版本。MQTT 自动准入和产品接入仍在开发。

- Prepare future MQTT inbox sources in bounded, resumable turns after native UID directory projection completes. Inconsistent candidate indexes fail closed; real single-node cluster validation covers offline first-message replay/accounting. Automatic append fencing and product access remain under development. / 复用原生 UID 目录投影完成状态，以有界、可续跑的轮次准备 MQTT 新收件箱来源；候选索引不一致时拒绝继续。真实单节点集群已验证离线首条消息回放与计量，自动写入隔离及产品接入仍在开发。

- Persist resumable MQTT inbox source-admission progress with Slot-authoritative reads and runtime-incarnation fencing across deletion, recreation and snapshot restore. Matching runtimes are required; automatic first-write admission and product access remain under development. / MQTT 收件箱来源准入进度支持持久化续跑、Slot 权威读取及跨删除、重建、快照恢复的代次隔离。要求匹配运行时；首次写入自动准入和产品接入仍在开发。

- Prepare new MQTT inbox person sources while their durable Session is offline, preserving fixed boundaries through lost replies and same-lifetime takeover. Real single-node cluster coverage verifies the first native message reaches shared replay and offline accounting. Automatic future-source admission and product access remain under development. / MQTT 持久会话离线时可准备新的个人消息源，丢回包及同代接管保留既定边界；真实单节点集群验证首条原生消息进入共享回放并计入离线积压。自动新来源准入及产品接入仍在开发。

- Add bounded, Slot-authoritative MQTT inbox directory discovery over existing membership primary keys. Personal conversation visibility and activation do not change scan order; matched nodes are required for read kind 20. Inbox admission and product access remain under development. / MQTT 收件箱目录发现复用成员表稳定主键，支持有界分页与 Slot 权威读取；个人会话可见性及活跃排序不影响扫描。读取类型 20 需要匹配节点，收件箱准入与产品接入仍在开发。

- Handle MQTT SUBSCRIBE/UNSUBSCRIBE with ordered per-filter reasons, QoS/options and subscription identifiers. Bounded pending completion preserves uncertain intents; unsubscribe retains exchanges awaiting PUBACK. Real Paho group coverage passes; inbox and product listener wiring remain under development. / MQTT 接入 SUBSCRIBE/UNSUBSCRIBE，按原顺序返回过滤器结果，保存 QoS、选项及订阅标识；有界等待保留未确认意图，退订保留等待 PUBACK 的交换。真实 Paho 群订阅已验证，收件箱和产品监听仍在开发。

- Prepare MQTT group subscriptions before the first business message by reusing bounded Channel runtime initialization and freshly checking source authority. Denied subscriptions create no runtime; product access remains under development. / MQTT 群订阅可在首条业务消息之前准备完成，复用有界 Channel 运行时初始化并重新核验消息源权威；拒绝的订阅不创建运行时，产品接入仍在开发。

- Bind MQTT connection open to automatic delivery, wake sending after committed PUBACK, and expedite cleanup after disconnect while retaining unfinished work. Real TCP/Paho coverage verifies takeover retransmission and receive credit; product listener and subscription entry remain under development. / MQTT 连接打开后自动注册投递，PUBACK 提交后唤醒发送，断开后加速清理并保留未完成工作；真实 TCP/Paho 验证接管重发与接收额度，产品监听和订阅入口仍在开发。

- Automatically discover existing MQTT subscription sources, account protected backlog and schedule sending after old-exchange recovery; quota reply loss and accounting-time revocation preserve exact-owner cleanup. Product listener and offline scheduling remain under development. / MQTT 可自动发现既有订阅消息源、计量受保护积压，并在恢复旧交换后调度发送；超限回包丢失及计量时撤权均保留精确 owner 清理。产品监听与离线调度仍在开发。

- Add bounded MQTT connection delivery scheduling with fair turns, coalesced wakes, retry backoff and joined shutdown. Automatic source discovery and product listener wiring remain under development. / MQTT 增加有界连接投递调度，支持公平轮转、唤醒合并、失败退避和等待任务退出的停止流程；自动消息源发现与产品监听接入仍在开发。

- Refresh committed replay progress on idle voters during anchored planning, preventing a new MQTT subscriber from waiting indefinitely for another message. / 锚点规划会刷新空闲投票副本的已提交进度，避免新 MQTT 订阅必须等到下一条消息才能完成恢复。

- Use fresh Slot-authoritative MQTT receive checks with one coherent channel/member snapshot. Group removal or rejoin invalidates old subscriptions and exchanges; send mutes preserve receiving. RPC 91 read kind 19 requires matched nodes; product access remains under development. / MQTT 接收权限改用 Slot 权威的一致频道/成员快照；退群或重加入使旧订阅与交换失效，发送禁言不影响接收。RPC 91 读取类型 19 要求匹配节点，产品接入仍在开发。

- Preserve stable subscriber join identities across retries, rejoin, channel recreation and backup/JSONL transfer, preparing MQTT receive authorization to reject old membership grants. Matching writers/tools are required; product MQTT access remains under development. / 成员加入代次可跨重试、退群重加、删群重建和备份/JSONL 迁移保存，为 MQTT 拒绝旧成员授权提供依据；要求匹配版本的写入节点和工具，产品接入仍在开发。

- Add bounded MQTT connection sending with old-exchange-first recovery, send-time permission checks, revocation ending and QoS 0 completion across concurrent ACK/renewal. Gateway sink preserves receive credit and PUBACK identity; product scheduling remains under development. / MQTT 增加有界连接发送编排，先恢复旧交换，再检查当前权限发送；撤权结束会话，QoS 0 完成可跨 ACK/续租版本变化核对。网关出口保留接收额度及 PUBACK 身份，产品调度仍在开发。

- Add exact-owner MQTT Session ending for revocation, source loss and explicit cleanup, preserving unfinished delivery and Will state and requiring a fresh lifetime on reconnect. Automatic triggers and product wiring remain under development. / MQTT 增加撤权、源丢失及显式清理的精确 owner 会话结束路径，保留未完成投递和 Will 状态，重连使用新生命周期；自动触发及产品接入仍在开发。

- Prevent original MQTT/Will QoS 0 from being retried after a crash or takeover by consuming its source position before returning a send candidate. QoS 1 downgraded to QoS 0 keeps post-enqueue accounting. Product sending remains under development. / 原始 MQTT/Will QoS 0 在返回发送候选前消费源位置，防止崩溃或接管后重复发送；QoS 1 降为 QoS 0 仍保留入队后计量。产品发送仍在开发。

- Prepare existing MQTT exchanges in original send order from authoritative replay content, preserving packet identity and frozen options across unsubscribe/replacement while rejecting changed receive permissions. Autonomous reconnect sending remains under development. / MQTT 旧交换可按原发送顺序从权威回放原文准备，退订或同名订阅替换后仍保留包身份与既定选项，并拒绝已变化的接收权限；自动重连发送仍在开发。

- Add MQTT QoS 0 enqueue without consuming QoS 1 receive credit, preserve original native/Will expiry, and reserve bounded output space for server-added properties. Product send/recovery scheduling remains under development. / MQTT QoS 0 发送入队不占用 QoS 1 接收额度，保留原生及 Will 过期时钟，并为服务端附加属性预留有界出站空间；产品发送及恢复调度仍在开发。

- Prepare MQTT delivery from anchored original messages, confirm durable QoS 1 exchanges before returning them, and preserve queued charges when subscriptions downgrade to QoS 0 until enqueue completion. Product sending and recovery scheduling remain under development. / MQTT 投递准备读取已提交锚点内原文，QoS 1 入窗后回读确认持久交换；订阅降为 QoS 0 时保留积压计量，直至发送入队完成后扣减。产品发送和恢复调度仍在开发。

- Compute MQTT online/offline backlog from committed original replay messages, preserving publication QoS, No Local and expiry while rejecting stale ownership, changed permissions and incomplete source evidence. Product scheduling and delivery remain under development. / MQTT 在线及离线积压改由已提交原始回放消息计算，保留发布 QoS、No Local 和过期语义，拒绝陈旧所有权、权限变化及不完整源证明；产品调度和投递仍在开发。

- Preserve exact MQTT backlog charges across subscription-option and expiry changes, with bounded atomic debit and resumable unsubscribe cleanup. Slot command 82 operation 4 and metadata read kind 18 require matching nodes/tools; product MQTT delivery remains under development. / MQTT 保存原始积压条数与字节计量，支持订阅选项或过期变化后的精确扣减及分批退订清理；Slot 命令 82 操作 4、读取类型 18 要求匹配节点和工具，产品投递仍在开发。

- Bind MQTT outbound QoS 1 packets to exact durable exchanges, respect Receive Maximum, and commit PUBACK through current Session ownership. Reconnect preserves packet identity; failed writes/confirmations retain durable recovery. Product MQTT delivery remains under development. / MQTT 下行 QoS 1 绑定精确持久交换并遵守 Receive Maximum，PUBACK 通过当前 Session 所有权提交；重连保留包身份，写入或确认失败仍保留持久恢复。产品 MQTT 投递仍在开发。

- Preserve original MQTT delivery fields and identify internal controls from committed native log proofs when reading shared content; reject incomplete proofs and malformed pages. Internal RPC 102 now requires v2; product delivery remains under development. / 共享内容读取保留原始投递字段，并依据已提交原生日志证明识别内部控制记录；证明缺失或分页损坏时拒绝读取。内部 RPC 102 现要求 v2，产品投递仍在开发。

- Read bounded MQTT shared-content pages through current cluster routing after original-history trim, with committed-anchor checks and independent read backpressure. Internal RPC 102 requires matching nodes; product MQTT delivery remains under development. / 原始历史裁剪后，MQTT 共享内容可通过当前集群路由分页读取，核验已提交锚点并独立限制读取并发；内部 RPC 102 要求匹配节点，产品投递仍在开发。

- Compose durable MQTT group subscription establishment with shared-replay confirmation on every eligible replica and current-owner/permission checks; incomplete recovery keeps the subscription pending. Product MQTT access remains under development. / MQTT 群订阅建立接入所有候选副本的共享回放确认及当前所有者、权限检查；恢复未完成时保留准备状态，产品接入仍在开发。
- Seal MQTT unsubscribe ranges and release unadmitted backlog without discarding inflight exchanges; interrupted preparations can be cancelled explicitly, including failures before their first binding commit. Slot command 82 operation 3 requires matching nodes; product MQTT access remains under development. / MQTT 退订固定处理区间并释放未发送积压，保留已发送未确认交换；中断的准备流程支持显式取消，包括首次绑定写入前失败的情况。Slot 命令 82 操作 3 要求匹配节点，产品接入仍在开发。

- Complete MQTT consumer-binding removal with separately committed source acknowledgements, fresh end/drain proof and recoverable tombstones. Lost replies and subscription replacement preserve responsibilities; product MQTT access remains under development. / MQTT 消费绑定移除新增独立提交的源端确认，重新核验会话终止或处理完成证明，并保留可恢复 tombstone；回包丢失与订阅换代不会丢失责任，产品接入仍在开发。

- Preserve MQTT replay cleanup discovery after the last consumer leaves by paging retained source-binding tombstones. No new table/index is needed; RPC 91 read kind 17 requires matching nodes. Product MQTT access remains under development. / MQTT 最后一个消费者退出后仍可通过保留的绑定 tombstone 发现回放清理任务，无需新表或索引；RPC 91 读取类型 17 要求匹配节点，产品接入仍在开发。

- Schedule MQTT replay retirement alongside bounded copy/recovery, and resume learner replication after original-prefix trim only with matching durable identity. Three-node reopen verifies applied retirement; product MQTT access remains under development. / MQTT 回放后台轮转复制、恢复与回收；原始前缀裁剪后，learner 仅在持久身份匹配时续传。三节点重开验证回收边界已应用，产品 MQTT 接入仍在开发。

- Connect ordered MQTT consumer progress to bounded retirement selection and replicated decisions; ACK gaps and unknown registrations prevent unsafe reclamation. Automatic scheduling and product MQTT access remain under development. / MQTT 消费者水位接入有界回收选择和复制决策，乱序 ACK 缺口及未知订阅阻止越界回收；自动调度及产品接入仍在开发。

- Propagate committed MQTT replay retirement to idle voters without waiting for another message; retries renew bounded native repair and preserve authority checks. Product MQTT access remains under development. / MQTT 回放回收提交后主动向空闲投票副本传播，幂等重试补发有界修复并保留权威校验，无需等待后续消息；产品接入仍在开发。

- Route bounded MQTT retirement selection and commits through fresh Slot authority and the Channel append queue; retries preserve durable identities and started commits survive observer cancellation. RPCs 100/101 require matching nodes; no storage format changes. Product wiring remains under development. / MQTT 有界回收选择与提交接入新鲜 Slot 权威及 Channel 追加队列；重试保留持久身份，观察者取消不撤销已开始的提交。RPC 100/101 需要匹配节点，无存储格式变化；产品接入仍在开发。

- Keep idle MQTT replay sources from repeatedly copying anchor/retirement controls by verifying bounded maintenance-only tails; later business resumes contiguous copying. Product access remains under development. / MQTT 回放核验有界维护记录尾部，避免空闲时反复复制锚点和回收记录；新业务到达后继续连续复制，产品接入仍在开发。

- Apply committed MQTT replay retirement before replica recovery requests donor content, with bounded cleanup and restart continuation. RPC 99 v3 is explicit; product MQTT access remains under development. / MQTT 副本恢复在索取消息前应用已提交回收决策，支持分批清理和重启续作；RPC 99 v3 显式启用，产品接入仍在开发。

- Add durable MQTT replay retirement baselines and bounded storage cleanup, preserving suffix recovery and pruned version-3 backups; restore publishes replay coverage only after content installation. Product admission and scheduling remain under development. / MQTT 回放新增持久回收基线和有界存储清理，保留后缀恢复与 version-3 备份；恢复仅在内容写完后发布覆盖进度。产品准入与调度仍在开发。

- Persist MQTT replay-retirement decisions as explicit proposal format 6 with independently verified anchor references, replicated journals and backup preservation; bounded historical selection rounds consumer floors down to complete anchors. Matching replicas/tools are required; product admission and physical shared-content GC remain under development. / MQTT 回放回收决策新增显式 proposal format 6，独立核验锚点引用并保留复制日志及备份；有界历史选择将消费者水位向前取整到完整锚点。需要匹配副本与工具，产品准入及共享内容物理回收仍在开发。

- Validate MQTT consumer retention floors in a strict snapshot, capturing accepted replay anchors before reading obligations so concurrent subscriptions cannot be skipped. Physical shared-content GC and product access remain under development. / MQTT 消费者保留水位采用严格一致快照，先固定已提交回放锚点、再读取消息责任，避免跳过并发订阅；共享内容物理回收及产品接入仍在开发。

- Project durable MQTT consumer completion into source bindings while preserving ACK gaps and pending removal after Session termination. No new storage format is required; shared-content GC and product access remain under development. / MQTT 持久消费进度接入源绑定，保留乱序 ACK 缺口及会话结束后的清理责任；无需新增存储格式，共享内容回收与产品接入仍在开发。

- Automatically release original MQTT source prefixes after background recovery verifies committed replay coverage on each replica. Explicit RPC 99 v2 acknowledgements retain fresh authority checks; shared-content GC and product access remain under development. / 后台恢复逐副本验证已提交回放内容后，自动推进原始消息清理水位；RPC 99 v2 显式确认释放并核验最新权威，共享内容回收与产品接入仍在开发。

- Add a storage boundary for releasing original MQTT source messages only after verifying a committed replay anchor and local content coverage; preserve protection across cleanup, restart and backup restore. Automatic release and product access remain under development. / 新增原始 MQTT 消息安全清理的存储接口，核验已提交回放锚点和本地内容覆盖后才推进水位，并验证清理、重启及备份恢复；自动释放与产品接入仍在开发。

- Refresh a cached Channel leader once when its RPC dial fails, allowing sends to resume after failover without changing uncertain-send recovery. Verify MQTT replay recovery with the old leader stopped. / 修复旧 Leader 停止后发送仍停留在缓存路由的问题：明确拨号失败时刷新路由并重试一次，未决发送恢复规则保持不变；已验证旧 Leader 停止后的 MQTT 回放恢复。

- Require local MQTT replay coverage before planned Channel cutover and migration fence clearing; temporary catch-up stays runnable. Repair leader checkpoint propagation and graceful-drain fence application. Product MQTT access remains under development. / 频道计划迁移切换与解除写入封禁前核验 MQTT 本地回放覆盖，暂时落后可继续恢复；修复 Leader 检查点传播及排空前封禁应用，产品 MQTT 接入仍在开发。

- Allow MQTT replay planning and background replica recovery under a stable migration write fence, while keeping new copying and business writes fenced. Product MQTT admission remains under development. / MQTT 回放规划与后台副本恢复可在稳定迁移写入栅栏下继续执行，新复制和业务写入仍受阻；产品 MQTT 接入仍在开发。

- Expose replica-local MQTT replay coverage in active migration probes, distinguishing a caught-up native log from complete replay content. Migration admission and product MQTT access remain under development. / 主动迁移探测新增 MQTT 副本回放覆盖证据，区分原生日志追平与回放内容齐全；迁移准入和产品 MQTT 接入仍在开发。

- Add managed background MQTT replay scheduling with bounded per-Slot state, rotating source/replica work and joined restart. Three-node automatic learner recovery is verified; full product MQTT admission remains under development. / 新增 MQTT 回放后台调度，按 Slot 限制状态、轮转消息源与副本，并在停止排空后重启；三节点自动补齐 learner 已验证，完整产品入口仍在开发。

- Coordinate bounded MQTT replay copying and replica recovery with resumable per-replica progress and fair retries. Three-node composition is verified; automatic scheduling and product MQTT admission remain under development. / MQTT 回放新增有界复制与副本恢复编排，保留各副本续传进度并公平轮转失败任务；三节点装配已验证，自动调度及产品入口仍在开发。

- Discover MQTT replay sources once per source generation using bounded authoritative pages, avoiding scans through every subscriber of a large group. Preparing and removing obligations remain discoverable; automatic scheduling and product MQTT admission remain under development. / MQTT 回放新增有界、权威的按源代次分页发现，避免逐个遍历大群订阅者，保留准备中和撤销中的处理义务；自动调度及产品接入仍在开发。

- Add target-owned MQTT replay recovery steps with bounded donor rotation, resumable progress and fresh cluster fencing. Verified across replica restart; background scheduling and the product MQTT listener remain under development. / MQTT 回放新增目标副本自主恢复步骤，支持有界供数轮转、进度续传和最新集群权威校验；已验证副本重启，后台调度及产品监听仍在开发。

- Select bounded MQTT recovery intervals from durable replica progress, validating scan continuations and preserving recovery after cleanup and restart. Automatic runtime scheduling and the product MQTT listener remain under development. / MQTT 恢复新增基于副本持久进度的有界区间规划，校验续扫游标并支持清理及重启后的恢复；后台运行时调度和 MQTT 产品监听仍在开发。

- Repair shared MQTT content across current replicas with bounded internal RPC 98 and independent committed-anchor checks, including learner recovery and restart retries. Matching peers are required; automatic repair scheduling and the product MQTT listener remain under development. / 共享 MQTT 内容新增有界内部 RPC 98 跨副本修复，独立核验已提交锚点，支持 learner 恢复及重启重试；要求节点版本匹配，自动修复调度和 MQTT 产品监听仍在开发。

- Verify shared MQTT replay repairs against the receiver's own committed content anchor, preserving recovery after original-history cleanup and restart. Network repair scheduling and the product MQTT listener remain under development. / 共享 MQTT 回放恢复改由接收方自身已提交内容锚点校验，支持原始历史清理及重启后的恢复；网络修复调度和 MQTT 产品监听仍在开发。

- Plan MQTT replay from a coherent committed source/anchor view through fresh cluster routing and bounded RPC 97; resume from accepted progress after restart and avoid copying idle anchor tails. Source release and the product MQTT listener remain under development. / MQTT 回放规划已接入一致的已提交源/锚点视图、最新集群路由和有界 RPC 97，重启后从已接受进度续传并跳过纯锚点空闲尾部；源释放和 MQTT 产品监听仍在开发。

- Route MQTT replay anchor commits through fresh Slot authority and bounded internal RPC 96, preserving exact retries after Channel leader changes and restart. Fix Controller Raft pointer publication racing inbound messages during restart. The product MQTT listener remains under development. / MQTT 回放证明提交已接入最新 Slot 权威与有界内部 RPC 96，换主和重启后保留精确重试；修复 Controller 重启时 Raft 指针发布与入站消息竞争。MQTT 产品监听仍在开发。

- Route MQTT replay anchor admission through bounded Channel workers and ordinary append ordering, retaining durable progress after caller cancellation and exact proofs across restart. Fresh cluster routing and the MQTT product listener remain under development. / MQTT 回放证明准入接入有界 Channel worker 与普通追加顺序，调用取消后仍保留已提交进度，重启后继续复用证明；新鲜集群路由及 MQTT 产品监听仍在开发。

- Serialize MQTT replay anchor acceptance with Channel writes, validate current-voter copy evidence, and preserve exact retries across restart and leader changes. Reactor/cluster entry wiring and automatic source release remain under development. / MQTT 回放证明接入 Channel 串行提交器，校验当前副本复制回执并支持重启、换主后的精确重试；reactor/集群入口及自动源释放仍在开发。

- Persist MQTT replay content anchors through Channel quorum replication, recovery and backups, retaining verifiable proofs after original history cleanup. New format-5 controls require matching runtimes/tools; MQTT admission and automatic release remain unavailable. / MQTT 回放内容证明已支持 Channel 多数派复制、恢复和备份，原始历史清理后仍可核验；新增 format-5 控制记录要求运行时及工具版本匹配，MQTT 入口和自动释放尚未开放。

- Add current-quorum confirmation for shared MQTT replay, with independent full-content checks on each voter and bounded internal RPC 95. Copy receipts do not release source history; the MQTT product listener remains unavailable. / 新增共享 MQTT 回放的当前多数副本确认，各副本独立校验完整内容，使用有界内部 RPC 95；复制回执不释放原始历史，MQTT 产品入口仍未开放。

- Route shared MQTT replay preparation through fresh cluster authority, preserving content across Channel leader changes and restart while rejecting isolated cached routes. Internal RPC 94 requires matching peers; replicated-copy coordination and product MQTT admission remain under development. / 共享 MQTT 回放准备接入新鲜集群权威，换主和重启保持内容一致并拒绝孤立节点缓存路由；内部 RPC 94 需匹配节点，复制确认编排及产品 MQTT 入口仍在开发。

- Prepare shared MQTT replay through recovered Channel leader admission and bounded workers, preserving short-page retries and original-source protection across restart. Distributed copying and product MQTT admission remain under development. / 共享 MQTT 回放准备接入已恢复 Channel leader 的准入与有界 worker，重启后保留短页重试和原始源保护；跨节点复制及产品 MQTT 入口仍在开发。

- Add bounded shared MQTT replay recovery with atomic imports, committed-log validation and an independently accepted full-content digest, preserving retries after original-body cleanup and restart. Distributed recovery and product MQTT admission remain under development. / 新增共享 MQTT 回放的有界恢复与原子导入，核对已提交日志及独立确认的完整内容摘要，支持原文清理和重启后的重试；跨节点恢复及产品 MQTT 入口仍在开发。

- Preserve group MQTT consumption start positions while preparing durable source bindings and cursors, including lost commit replies and cross-node Session takeover. Complete subscription recovery and product MQTT admission remain under development. / 群 MQTT 源绑定与消费游标准备过程中保留首次起点，覆盖提交回复丢失和跨节点会话接管；完整订阅恢复及产品 MQTT 入口仍在开发。

- Route MQTT source protection to the current Channel leader with fresh Slot quorum checks, preserving protection across leader changes and restart and rejecting isolated cached authority. Internal source RPC 93 requires matching peers; product MQTT access remains under development. / MQTT 源保护按当前 Channel leader 路由，使用新鲜 Slot 多数派确认，换主和重启保留保护并拒绝孤立节点的缓存权威；内部 RPC 93 需匹配节点，产品 MQTT 接入仍在开发。

- Add fenced Channel admission for MQTT source protection, preserving message ordering and confirming a durable committed boundary before returning. Existing protection avoids repeated activation records; the product MQTT listener remains under development. / 新增 MQTT 源保护的 Channel 准入，保持消息顺序并在返回前确认持久提交边界；已有保护不重复追加激活记录，产品 MQTT 监听仍在开发。

- Replicate MQTT source activation through the Channel quorum log, retaining pending protection and restoring it across restart, leader recovery and learner catch-up. Matching format-4 replicas/tools are required; product MQTT admission remains under development. / MQTT 源保护激活接入 Channel 多数派日志，保留未决保护并覆盖重启、换主恢复及 learner 追赶；须使用支持格式 4 的副本和工具，产品 MQTT 入口仍在开发。

- Prevent protected MQTT source loss through checkpoint regression, missing-checkpoint recreation or concurrent suffix truncation. Distributed MQTT activation remains under development. / 修复检查点回退、丢失检查点重建及并发截断绕过 MQTT 消息源保护的问题；跨节点 MQTT 激活仍在开发。

- Add recoverable MQTT subscription intent orchestration with owner fencing, bounded subscription admission and safe removal ordering. Distributed source activation and product MQTT admission remain under development. / 新增可恢复的 MQTT 订阅意图编排，按连接 owner 校验、有界接纳订阅并保留撤销顺序；跨节点源保护激活及产品入口仍在开发。

- Add MQTT gateway handshake, authenticated publishing and asynchronous disconnect handling, including normal DISCONNECT followed immediately by TCP close. Verified with Paho against a single-node cluster; product MQTT admission remains under development. / 新增 MQTT 网关握手、认证发布和异步断连处理，正确保留发送 DISCONNECT 后立即关闭 TCP 的正常退出意图；已用 Paho 对单节点集群验证，产品 MQTT 入口仍在开发。

- Add bounded MQTT connection renewal and asynchronous disconnect scheduling, preserving original disconnect timing through retries and joined shutdown. Product MQTT admission remains under development. / 新增有界 MQTT 连接续租与异步断连调度，重试保留原始断连时刻，停止等待已接纳任务完成；产品 MQTT 入口仍在开发。

- Add the authenticated MQTT PUBLISH adapter over existing IM permissions and durable sends, with committed QoS 1 acknowledgments and takeover fencing for uncertain writes. Product MQTT admission and uncertain-write recovery remain under development. / MQTT 发布适配复用现有 IM 权限与持久消息链路，QoS 1 提交后确认；未决写入阻止接管产生错误隔离证明。产品 MQTT 入口与未决写入恢复仍在开发。

- Add bounded MQTT Session/Will deadline scanning across locally led hash slots, with fair paging and joined shutdown/restart. Product MQTT admission remains under development. / 新增按本节点负责 hash slot 执行的有界 MQTT 会话与 Will 到期扫描，支持公平分页及等待任务退出的停止/重启；产品 MQTT 入口仍在开发。

- Reconcile MQTT Session and Will deadlines through current cluster authority, preserving detached Will obligations and rejecting stale-owner cleanup. Product MQTT access remains under development. / MQTT 会话及 Will 到期处理复用当前集群权威，保留独立发布义务并拒绝旧 owner 清理；产品 MQTT 接入仍在开发。

- Validate MQTT Will setup against current IM publish permissions without using cached grants or creating messages; product MQTT access remains under development. / MQTT Will 配置复用当前 IM 发布权限，绕过缓存授权且不产生消息；产品 MQTT 接入仍在开发。

- Add authenticated MQTT Session acquisition, bounded local renewal and atomic disconnect/Will orchestration through cluster metadata, including exact-owner takeover RPC. Product MQTT admission and unavailable-owner recovery remain under development. / 新增经集群元数据编排的 MQTT 会话认证获取、有界本地续租、断连与 Will 原子处理，并接入精确 owner 接管 RPC；产品 MQTT 入口及失联 owner 恢复仍在开发。

- Add an optional gateway physical-close receipt for safe connection isolation, independently of business cleanup. TCP/WebSocket use completed transport close callbacks; canceled waits share the same close request. MQTT product wiring remains incomplete. / 网关新增独立于业务清理的物理连接关闭确认，TCP/WebSocket 以底层关闭完成回调为准，取消等待后仍复用同一次关闭请求；MQTT 产品装配尚未完成。

- Add bounded MQTT connection-owner admission, lease-expiry fencing and exact-owner quiescence RPC 92. Product wiring remains under development; the MQTT listener stays unavailable. / 新增有界 MQTT 连接 owner 准入、租约到期隔离及精确 owner 静默确认 RPC 92；产品装配仍在开发，MQTT 入口尚未开放。

- Add authoritative cluster access for MQTT session metadata, with coherent recovery pages and committed conditional-write results. Internal read RPC 91 requires matching peers; the MQTT listener remains unavailable. / 新增 MQTT 会话元数据的集群权威访问、一致恢复分页和已提交条件写入结果；内部读取 RPC 91 要求匹配节点，MQTT 入口仍未开放。

- Add shared MQTT replay storage with bounded range accounting and backup version 2, preserving content after source-history cleanup without duplicate message-ID entries. Replay backups require matching tools; distributed MQTT access remains under development. / 新增共享 MQTT 回放存储、有界范围计量和二进制备份 v2，源历史清理后仍保留正文且不重复占用消息 ID 索引；回放备份须使用匹配工具，跨节点 MQTT 接入仍在开发。

- Add replica storage guards for MQTT source retention and bounded original-content reads, preserving protection through binary backups. Replicated activation and shared replay remain under development; MQTT access stays unavailable. / 新增 MQTT 消息源保留的副本存储保护及有界原文读取，二进制备份保留保护状态；复制激活与共享回放仍在开发，MQTT 入口尚未开放。

- Add a separate durable Will identity index and committed retry lookup, preserving client message numbers and reserving publication identity space during setup. Keyed Will records require matching runtimes/tools; the MQTT product listener remains unavailable. / 新增 Will 独立持久幂等索引与已提交重试查询，保留客户端消息号并在配置时预留发布身份空间；带服务端身份的 Will 数据要求匹配的运行时和工具，MQTT 产品入口仍未开放。

### 🔧 Improvements / 改进

- Redesign the bilingual README with a new banner, current screenshots captured from all four demos and Manager, one-command demo startup, current chat credential steps, focused SDK and deployment guides, and clear WuKongIM HTTP API naming. / 重新设计中英文 README，更新 banner 与四个 Demo、Manager 的当前实拍截图，增加一键体验入口、当前聊天凭据操作与清晰的 SDK、部署指南，并明确使用 WuKongIM HTTP API 名称。

- Feature TangSengDaoDao in the bilingual README as an application built with WuKongIM, with product, architecture, and source links. / 中英文 README 增加唐僧叨叨应用案例，说明 WuKongIM 的通信职责，并提供产品官网与开源架构入口。

- Unify bilingual documentation, navigation, OpenAPI titles, and examples under the WuKongIM HTTP API name. / 中英文文档、导航、OpenAPI 标题与示例统一使用 WuKongIM HTTP API 名称。

- Clarify bilingual v2-to-v3 migration with five-step, multi-node and acceptance diagrams, task-based reference lookup and expandable commands; correct physical hash-slot versus logical Slot Group terminology while keeping cutover, retry and rollback gates visible. / 中英文 v2 到 v3 迁移文档增加五步、多节点与验收流程图，参考按任务查阅、完整命令按需展开；统一物理哈希槽与逻辑 Slot Group 术语，切换、重试和回滚边界保持可见。

- Preserve optional publication metadata in offline message inspection and JSONL transfer; validation and comparison now detect invalid or changed metadata while native rows retain their previous format. / 离线消息查看和 JSONL 导入导出保留可选发布元数据，校验与对比能够识别无效或变化的元数据，原生消息行格式保持兼容。

- Owner-push RPC 2 preserves publication metadata, message settings and the original timestamp across nodes. Upgrade recipient owners together; extended envelopes, including native sends with timestamps, cannot fall back to older peers. / owner-push RPC 2 保留跨节点投递的发布元数据、消息设置和原始时间戳；接收连接所在节点须同步升级，含扩展字段的消息（包括带时间戳的原生消息）不会降级转发给旧节点。

- Preserve publication metadata through send commands and forwarding, and verify retries against original committed content so later message edits cannot cause false conflicts. The MQTT product listener remains unavailable. / 发送命令与转发保留发布元数据，重试使用原始已提交内容校验，避免后续消息编辑造成错误冲突；MQTT 产品入口仍未开放。

- Channel quorum exchange now requires matched version-6 peers, including native traffic before MQTT is enabled. Upgrade replicas together; older data-bearing exchanges are rejected. / Channel 多数派复制协议升级为 exchange 6，MQTT 尚未启用时的原生消息流量同样要求各副本版本一致；须同步升级副本，旧版数据交换将被拒绝。

- Add bounded MQTT 5 codec and reusable gateway packet support, including negotiated Keep Alive and packet limits, plus owner-fenced session/subscription storage, per-source backlog accounting, a durable QoS 1 window, source-owned subscription projections and atomic Session/Will storage transitions, plus versioned publication metadata storage and lossless Channel replication/RPC, as groundwork for MQTT IM access; the product listener remains unavailable while durable session support is under development. / 新增有界 MQTT 5 编解码及网关 packet 接口，支持协商心跳和包长限制，以及受 owner 保护的会话/订阅存储、按消息源计算的积压计量、持久 QoS 1 窗口、源端订阅关系及 Will 存储与会话生命周期原子变更，并补充发布元数据的版本化存储与 Channel 复制/RPC 传播；完整持久会话仍在开发，产品 MQTT 入口尚未开放。
- Preserve bounded native-package bootstrap progress, PID 1, systemd jobs and boot journal diagnostics before removing a failed lifecycle container. / 原生包生命周期验证失败时，清理容器前保留有界安装阶段、PID 1、systemd 作业及启动日志诊断。

- Simplify bilingual Controller and Slot architecture guides with compact materialization, staged-task, key-routing and metadata-write diagrams; retain complete references in disclosures while keeping physical/logical Slot, observed authority, single-node Raft/FSM, proof, recovery and bounded-capacity rules visible. / 中英文 Controller 与 Slot 架构文档增加简洁的物化、阶段任务、键路由与元数据写入图；完整参考按需展开，物理槽/逻辑 Group、实时权威、单节点 Raft/FSM、证明、恢复与有界容量规则保持可见。

- Simplify bilingual connection routing and Transport guides with short activation, delivery and reconnect diagrams plus separate client/node network views; retain complete technical references in disclosures and keep lease, Session identity, device-conflict, backpressure, timeout, commit and private-network boundaries visible. / 中英文用户连接路由与 Transport 文档增加简洁的激活、投递、重连图和客户端/节点网络对照；完整技术参考按需展开，租约、Session 身份、设备冲突、背压、超时、提交与私网边界保持可见。

- Simplify bilingual architecture onboarding with responsibility cards, separate durable-send and post-commit delivery diagrams, and a compact ISR/HW replication flow; retain complete diagrams and references in disclosures while keeping authority, NoPersist, ordering, backpressure and failover limits visible. / 中英文架构入门增加职责卡片、独立的持久化发送与提交后投递图，以及简洁 ISR/HW 复制流程；完整架构图与参考按需展开，权威、NoPersist、顺序、背压与故障切换边界保持可见。

- Simplify bilingual benchmark and diagnostic tutorials with bounded run/profile diagrams, task entries and expandable complete references; keep load, preflight, delivery, cleanup and MCP access limits visible, and correct the implemented report command. / 中英文压测与诊断教程增加有界运行/采集图、任务入口和可展开完整参考；负载、预检、送达、清理与 MCP 访问限制保持可见，并修正已实现的 report 命令说明。

- Simplify bilingual tool selection, wkcli, and offline database tutorials with task cards, bounded inspection and import diagrams, and expandable complete commands; keep write, offline, format, and restore gates visible and correct the physical/logical Slot names in the tools overview. / 中英文工具首页、wkcli 和离线数据库教程增加任务卡片、有界检查与导入图，完整命令按需展开；写入、离线、格式与恢复门槛保持可见，并修正工具首页物理哈希槽与逻辑 Slot 的名称。

- Illustrate bilingual cluster, storage, and observability configuration with join-model and hash-slot diagrams, exclusive-storage examples, tuning steps, and monitoring/diagnostic layers; retain complete references in disclosures and keep readiness, persistence, GC, and access limits visible. / 中英文节点集群、存储和可观测性配置增加加入方式与哈希槽关系图、独占存储示意、调优步骤和监控诊断分层；完整参考可展开，就绪、持久化、GC 与访问限制保持可见。

- Make bilingual configuration guides task-oriented with four common-setting entries, a TOML-to-restart flow, and separate CONNECT/Manager/Product HTTP trust diagrams; preserve complete defaults and examples in disclosures while keeping override, authentication, and validation rules visible. / 中英文配置教程增加四类常用任务、TOML 到重启流程及独立 CONNECT、Manager、产品 HTTP 鉴权图，完整默认值与示例可展开，覆盖、鉴权和验收规则保持可见。

- Simplify bilingual Linux deployment, networking, and multi-node guides with compact connection flows, expected results, and expandable complete commands/configurations; keep readiness, private access, address rules, and three-node failure limits visible. / 中英文 Linux 部署、网络接入与多节点教程改为简洁连接图、预期结果和可展开完整命令配置，就绪、内网访问、地址规则与三节点故障限制保持可见。

- Turn bilingual backup/restore, scaling, and upgrade guides into compact illustrated flows with expected outcomes and expandable full actions; keep archive verification, safe node removal, compatibility, rollback, and traffic-admission gates visible. / 中英文备份恢复、扩缩容与升级教程改为简洁流程图、预期结果和可展开完整步骤，保留归档验证、安全移除、版本兼容、回滚与接流条件。

- Make bilingual health checks and troubleshooting easier to follow with compact readiness diagrams, recorded Manager captures, six symptom paths, and expandable commands/PromQL; show a five-step operations change flow while keeping readiness, data safety, and stop conditions visible. / 中英文健康检查与排障改为简洁判断图、已记录 Manager 实图、六类故障入口和可展开命令/PromQL；运维首页增加五步变更图，保留就绪、数据安全与停止条件。

- Simplify bilingual push and AI/IoT tutorials into illustrated tasks with expandable requests, separate AI and device learning paths, and six scenario cards; restore large-group section links and improve dark-theme text contrast while keeping delivery, recovery, and execution limits visible. / 精简中英文推送与 AI/IoT 教程，采用图示步骤与可展开请求，分开 AI 和设备学习路径，场景首页改为六张目标卡片；修复大群章节链接并提高深色文字对比度，保留送达、恢复和执行边界。

- Make bilingual Webhook, direct-chat, and group tutorials easier to follow with compact task diagrams, verified chat/recovery captures, explicit expected results, and expandable code and large-group details; keep callback trust, event loss, and partial membership changes visible. / 中英文 Webhook、单聊与群聊教程新增简洁步骤图、实测收发与恢复截图、预期结果和可展开代码，大群说明按需查看，回调信任、事件丢失和成员部分完成等关键限制保持可见。

- Simplify bilingual authentication, messaging, and release checks with illustrated steps and SDK-specific recovery criteria; document backend-owned token expiry and align OpenAPI with all 48 Product HTTP operations, including four send-ban endpoints. / 精简中英文身份认证、消息收发与上线检查，采用图示步骤并按 SDK 验收恢复能力；明确 Token 有效期由业务后端管理，OpenAPI 补齐四个禁言接口，与全部 48 个 Product HTTP 操作对齐。

- Illustrate bilingual Channel and Conversation concepts, shorten the Web EasySDK tutorial with expandable code and verified example captures, and add a three-step Manager guide that distinguishes logical Slots from 256 Hash Slots. / 中英文频道与会话增加概念图，Web EasySDK 教程采用可展开代码与实测截图，Manager 改为三步图文并区分逻辑 Slot 与 256 个 Hash Slot。

- Simplify bilingual onboarding around Docker → Chat Demo → SDK, with current-source chat screenshots, a four-Demo launcher guide, Web SDK recovery illustrations, and expandable advanced details. / 精简中英文入门路线为 Docker → Chat Demo → SDK，补充最新版聊天截图、四个 Demo 一键启动指南与 Web SDK 恢复图示，高级细节按需展开。

- Redesign the bilingual documentation homepage with a messaging code preview, platform shortcuts, guided first-message steps and common references, with responsive light and dark themes. / 重新设计中英文文档首页，新增消息代码预览、平台快捷入口、首条消息引导和常用参考，适配移动端及深浅主题。
- Add a separate opt-in permission fixed-load diagnostic with bounded per-connection queues, monotonic arrival-to-ACK timing and complete configuration/metrics artifacts; retain historical failed verdicts and performance thresholds. / 新增独立权限固定负载诊断：每连接有界排队、单调时钟到达至 ACK 计时及完整配置/指标证据，保留历史失败结论和性能门槛。

- Add visible home links to all four Demos, including chat login; return to the actual catalog address across dynamically assigned ports and reloads. / 四个 Demo 及聊天登录页新增可见的“返回首页”入口，动态端口和刷新后仍返回实际首页。

- Start all four Demos with `node demo/start.mjs`, including an isolated single-node cluster, automatic dependency preparation, readiness checks, free ports and coordinated shutdown. / 新增 `node demo/start.mjs` 一键启动四个 Demo：独立单节点集群、自动准备依赖、就绪检查、空闲端口与统一退出。

- Add a unified Demo homepage at `/demos/` with visual previews and entrances for chat, streaming, support and Agent scenarios; the Product HTTP root opens this catalog. / 新增统一 Demo 首页 `/demos/`，通过界面预览介绍聊天、流式、客服和 Agent 四种场景；访问 Product HTTP 根地址即可进入首页。

- Add an Agent task Demo with visible tool calls, explicit todo approval, pause/cancel, real model tool calling and SDK streaming/history recovery. / 新增 Agent 任务 Demo：可见工具调用、待办确认、暂停取消、真实模型工具调用及 SDK 流式回复与历史恢复。

- Add a customer support Demo with AI streaming, multiple visitor conversations, manual handoff, read-only closed history and new consultations; the separate loopback business backend fences AI writes before human acceptance. / 新增在线客服 Demo：AI 流式接待、多访客会话、手动接管、结束后只读历史与重新咨询；独立本机业务后端在人工接入前关闭 AI 写入。

- Refresh the chat demo with responsive conversation navigation, a compact tools menu, preserved history reading position and same-identity send retries. / 优化聊天 Demo：适配电脑与手机、收拢演示工具、保留历史阅读位置，并支持复用消息标识重试发送。

- Add a bilingual developer topic for Agent streaming replies with WuKongEasySDK-JS, real model integration, terminal states, and offline recovery. / 新增中英文 Agent 流式回复开发者专题，讲解 WuKongEasySDK-JS、真实模型接入、终态与离线恢复。

- Add an independent EasySDK streaming chat demo at `/streamdemo/`, with configurable OpenAI-compatible models, a local model proxy, real online EVENT delivery, completion/cancellation/failure and offline history recovery; remove streaming UI from the chat demo. / 新增独立 EasySDK 流式聊天演示 `/streamdemo/`，可配置 OpenAI 兼容模型并通过本地代理调用，支持真实在线事件、完成/取消/失败与离线历史恢复；聊天 Demo 移除流式界面。

- Add source-linked interactive diagrams for the system architecture, message sending, and multi-node replication and online delivery, with validated specifications and browser evidence. / 新增带源码引用的系统架构、消息发送及多节点复制与在线投递交互图，附验证后的图形规格和浏览器检查记录。

- Safely publish Controller Raft and state-sync resources while transport is already receiving traffic, preventing startup and restart data races. / 传输已接收流量时安全发布 Controller Raft 与状态同步资源，修复启动和重启期间的数据竞争。

- Publish reconciled cluster readiness and committed node health before Controller task progress writes, and run subsequent tasks through the existing bounded background owner so slow writes cannot block startup readiness. / 集群就绪状态与已提交的节点健康信息先于 Controller 任务进度写入发布，后续任务由现有有界后台执行者处理，避免慢写入阻塞启动就绪检查。

- Atomically reserve Channel worker ownership through queued, executing and unpublished work so concurrent SENDs and blocked quorum completion callbacks retain the configured budget. / 频道 worker 从入队到结果发布结束原子持有统一预算，避免并发 SEND 和被阻塞的 quorum 完成回调超额准入。

- Record structured user/channel send-ban management audits with authenticated Manager attribution, atomic old/new values and versions, and explicit unknown outcomes; omit credentials, payloads and raw errors. / 用户及频道禁言管理写入新增结构化审计，记录 Manager 已认证操作者、原子旧新值及版本；不确定结果明确标记，排除凭据、消息内容和原始错误。

- `wukongim config init` now writes `node.data_dir = "/var/lib/wukongim/data"` so node data no longer shares the package state root with the service home and plugin directories; the stricter data-format check otherwise rejects that root as unregistered existing data on first start. Existing configurations are unchanged. / `wukongim config init` 生成的 `node.data_dir` 改为 `/var/lib/wukongim/data`，节点数据不再与服务主目录、插件目录共用软件包状态根目录，否则更严格的数据格式检查会在首次启动时把该根目录当作未登记的已有数据而拒绝。已有配置不受影响。

- Bound Slot startup snapshot installation memory with verified streaming and crash-retry fencing; print throttled recovery stages, byte/record progress, and committed-log replay completion. / Slot 启动快照采用校验后的流式分批安装，降低恢复内存峰值并保护中断重试；输出限频的恢复阶段、字节/条目进度和已提交日志重放完成信息。
- Reuse certified Slot metadata on restart after verifying database continuity and exact Raft history; fall back to snapshot restoration when evidence is incompatible and log the selected recovery path. / 重启时校验数据库连续性及准确的 Raft 历史，复用有持久化证明的 Slot 元数据；证明不匹配时回退快照恢复，并记录所选恢复路径。

- Export Pebble write-stall, WAL fsync latency and slow-disk metrics (`wukongim_storage_pebble_write_stall*`, `wukongim_storage_pebble_wal_fsync_*`, `wukongim_storage_pebble_disk_slow_*`) with Grafana panels. New `cluster.storage_disk_slow_threshold` (`WK_CLUSTER_STORAGE_DISK_SLOW_THRESHOLD`, default `1s`) sets when message-DB disk operations count as slow; observation only, durability is unchanged. / 导出 Pebble 写停顿、WAL fsync 延迟和慢盘指标，并新增 Grafana 面板。新增配置 `cluster.storage_disk_slow_threshold`（环境变量 `WK_CLUSTER_STORAGE_DISK_SLOW_THRESHOLD`，默认 `1s`），用于判定消息库磁盘慢操作；仅用于观测，不改变持久化语义。

- Add SENDACK reason code `ReasonSystemBusy` (30). An overflowing gateway SEND (async send queue or shard full) and a saturated permission-read admission now return it instead of closing the connection or reporting `ReasonNodeNotMatch`; a stopping or missing executor still closes the session. Clients should retry with backoff by ClientMsgNo; ordering across a rejected SEND is not preserved by the gateway. Older clients see an unknown reason code. / 新增 SENDACK 原因码 `ReasonSystemBusy`（30）。网关异步发送队列或分片已满、权限读准入繁忙时返回该码，不再断开连接或返回 `ReasonNodeNotMatch`；执行器停止或缺失时仍关闭会话。客户端应按 ClientMsgNo 退避重试，网关不保证被拒消息前后的顺序；旧客户端会看到未知原因码。

- Pipeline gateway SEND preparation and durable completion, coalescing queued independent appends within existing batch targets while preserving fresh permissions, Channel order and per-session ACK order; configured admission budgets now retain executing and unpublished SEND records, and shutdown/restore join them before replacing dependencies. / 网关发送准备与持久化完成分离，按现有批次上限合并排队中的独立追加，保留最新权限、频道顺序和会话 ACK 顺序；准入预算持续覆盖执行中及尚未发布的消息，停机和恢复维护会先排空这些任务。

- Release send-permission waiting positions atomically when handing off execution permits, preventing false busy responses before an assigned caller resumes; cancellation and existing capacity limits remain enforced. / 发送权限执行名额移交时原子释放等待位置，避免已获准请求恢复执行前误报 busy，并保留取消和现有容量限制。

- Avoid retaining duplicate message payloads in the legacy pull cache after durable-quorum commits; replication and repair remain owned by the quorum runtime. / quorum 持久化提交后不再向旧拉取缓存重复保留消息，复制与修复仍由 quorum 运行时负责。

- Stop replication workers from repeatedly scheduling empty batches while their Channels are already in flight; wake blocked work when exchanges complete, retaining ordering and capacity limits. / 复制队列中的频道均在交换中时不再反复调度空批次；交换完成后唤醒等待工作，保留顺序和容量限制。

- Absorb send-permission read bursts with at most 1024 waiting envelopes (16 MiB of queued request bytes) and a 2 s wait bound, with at most 64 executing envelopes (256 Slot workers), caller cancellation and fresh authority checks. Overflow still fails closed with `ReasonSystemBusy`. / 发送权限读取最多排队 1024 个请求（排队字节上限 16 MiB）、最长等待 2 s 以吸收突发；执行最多 64 个信封（256 个 Slot worker），保留取消和最新权威读取，超限继续以 `ReasonSystemBusy` 拒绝。

- Preserve ready gateway SEND prefixes as batches, retaining directory barriers, hook order, per-Channel append order and session ACK order to avoid per-message durable waits in the use case. / 网关已就绪的连续 SEND 保持批量提交，保留目录屏障、hook 顺序、同频道追加顺序和会话 ACK 顺序，避免用例层逐条等待持久化。

- Expose fixed transport lane payload-byte counters to distinguish Raft from other cluster traffic without changing aggregate byte metrics. / 新增按固定传输优先级划分的 payload 字节指标，区分 Raft 与其他集群流量，并保留原有总字节指标。

- Batch ordinary membership projections by physical Slot to reduce large-group setup proposals, preserving ownership, durability, source versions and bounded concurrency. Matching cluster binaries are required. / 普通成员索引按物理 Slot 批量提交，减少大群创建提案数，保留所有权、持久化、版本与并发边界；集群须使用匹配版本。

- Preserve backup management read-your-writes when a forwarded Controller mutation precedes local replica visibility; report temporary send-permission authority/admission failures as retryable. Fresh data roots may contain a pre-mounted backup repository, while unregistered live databases remain rejected. / 备份管理等待已成功转发的修改在本机可见，避免读旧状态遗漏操作锁；发送权限路由变化和临时过载返回可重试错误。新数据目录允许预挂载备份仓库，仍拒绝未登记的旧业务数据库。

- Separate user-wide and source-channel send bans, add versioned management APIs, and batch fresh permission reads by leader node. Person-channel bans affect both directions; credential changes preserve bans. Requires data format 2 and matching server/CLI binaries; no old-data migration or mixed-version deployment is supported. / 用户全局禁发与实际频道禁发分离，新增带版本的管理接口，按 Leader 节点聚合权威权限查询；私聊频道禁发双向生效，凭证更新保留禁令。要求数据格式 2 及配套服务端/CLI，不支持旧数据迁移或新旧版本混部。

- Bound cloud deployment readiness commands by the shared deadline and publish consistent failure receipts for local repair and GitHub Actions, including interrupted probes. / 本地修复与 GitHub Actions 共用部署执行入口，readiness 命令受统一截止时间约束，中断与失败均保留一致的结构化结果。

- Add bounded Linux host/network sampling and monotonic RPC timeline correlation, with explicit missing data and sampling overhead. / 新增有界 Linux 主机、网络采样与 RPC 单调时钟对齐，显式保留缺失指标和采样开销。

- Add a bounded native Linux RPC diagnostic with dual-process resource accounting and an explicit same-version repeatability gate. / 新增有界原生 Linux RPC 诊断工具，记录双端资源并按同版本重复性门槛验收测试环境。

- Reduce queue-listener allocations for internal RPCs without a caller time budget, while preserving cancellation, independent mutation completion, and admission limits. / 无调用方时间预算的内部 RPC 复用队列取消入口，减少监听分配，并保留取消、写操作独立完成及准入边界。

- Reuse the execution context when linking service shutdown for cancellable read RPCs, reducing lifecycle allocations while preserving caller deadlines and independent mutation completion. / 可取消读 RPC 复用执行上下文响应服务停机，减少生命周期分配，并保留调用方截止时间及写操作独立完成语义。

- Reduce internal RPC cancellation-callback memory by capturing the request owner, preserving cancellation and queue ownership rules. / 内部 RPC 取消回调复用请求所有权对象中的引用，减少回调占用内存，并保留取消和队列归属规则。

- Reuse one queue-deadline timer per internal RPC service while preserving per-request cancellation, FIFO deadlines, and admission bounds. / 内部 RPC 每个服务复用一个排队截止时间定时器，保留逐请求取消、FIFO 截止时间和准入边界。

- Reuse internal RPC queue ownership for executor tasks, eliminating one per-request allocation while preserving cancellation and admission bounds. / 内部 RPC 执行任务复用队列所有权对象，减少每次请求一次分配，并保留取消及准入边界。

- Keep benchmark status polling independent of latency-history size by reading counters and gauges directly; reports retain exact latency summaries and error evidence. / 压测状态轮询直接读取计数器和当前值，不再反复整理历史延迟样本；报告保留精确延迟统计和错误证据。

- Avoid an intermediate internal RPC response copy by encoding borrowed handler bytes synchronously; asynchronous replies retain independent payloads. / 内部 RPC 同步编码借用的处理结果，省去一次中间响应复制，异步回复仍保留独立数据。

- Reduce benchmark snapshot CPU cost with typed latency sorting while retaining exact percentile and SLO results. / 压测快照使用类型化时延排序，降低 CPU 开销，保留精确分位数和 SLO 判定。

- Keep benchmark metric writes moving while report snapshots sort historical latency samples, preserving consistent snapshots and exact percentiles. / 压测报告在锁外排序历史时延样本，降低指标写入阻塞，并保留快照一致性及精确分位数。

- Honor `random_online` in group benchmarks using the scenario seed and logical message indexes, instead of silently reusing the first online member. / 群聊压测的 `random_online` 按场景种子和逻辑消息索引选择发送者，修复此前始终使用首个在线成员的问题。

- Add bounded benchmark timing for scheduling, SEND submission, SENDACK waiting and full operations; expose planned/dispatched shortfalls, stop batch admission at the deadline, and avoid expired-window timer spinning during drain. / 压测增加有界分段计时并展示计划发送缺口，修复批量派发越过截止时间及排空期间过期定时器空转。

- Reduce per-request RPC queue allocations by reusing caller cancellation and arming a queue timer only for an earlier deadline, preserving timeout and ownership bounds. / RPC 排队复用调用方取消信号，仅在队列截止时间更早时创建定时器，减少逐请求分配并保留超时和资源归属边界。

- Preserve long backup/restore and maximum-duration remote profile operations under RPC budgets; retain typed remote timeout and admission failures for existing retry handling. / RPC 预算保留长时备份恢复和最大时长远程采样，跨节点保留超时及准入失败类型。
- Reduce internal RPC idle latency and pooled-buffer memory overhead; keep backing-byte admissions until handlers finish, aggregate transport counters with sampled latency, and negotiate request budgets/cancellation with older-peer fallback. Started mutations preserve completion semantics. / 降低内部 RPC 空闲延迟和缓冲池内存开销，处理完成前保留实际内存准入，聚合通信计数并采样延迟；协商请求预算与取消能力并兼容旧节点，已开始的写操作保留完成语义。

- Add text-message editing to the embedded Demo for sent messages in direct and group chats, with conflict/draft handling and live message/preview updates. / 内嵌 Demo 支持编辑本人已发送的单聊、群聊文本，处理冲突与草稿，并实时更新正文及会话摘要。

### 🐛 Bug Fixes / 问题修复

- Refuse JSONL exports containing persistent MQTT bindings, replay, Will or capacity evidence before touching the output directory; preserve the source and existing bundles. Use matching native backup/restore tools for MQTT data. / JSONL 导出在写入或覆盖输出目录前拒绝含 MQTT 持久绑定、回放、遗嘱或容量证明的数据，保留原数据与已有导出文件；MQTT 数据需使用匹配版本的原生备份恢复工具。

- Include MQTT maintenance, storage and subscription-closure metrics plus Slot read-barrier latency in the runtime/storage Grafana dashboard. / 运行与存储 Grafana 面板补齐 MQTT 维护、容量、订阅关闭指标及 Slot 读屏障延迟。

- Rebuild Node-owned Slot proposal, task and quorum RPC dependencies after Stop or failed startup, preserving injected adapters and durable messages across repeated starts. / 停机或启动失败后重新构建 Node 自建的 Slot 提案、任务及 quorum RPC 依赖，保留注入适配器与消息持久化状态，修复同一 Node 重复启动无法写入的问题。

- Return a plugin host RPC error with the public SEND reason when a plugin-origin message is rejected, including user/channel send bans, instead of acknowledging success with a zero message ID. / 插件发送被用户或频道禁令等规则拒绝时，返回带协议原因码的宿主 RPC 错误，修复成功状态携带零消息 ID 的误导反馈。

- Preserve message settings, including read-receipt flags, topics, and expiration during online delivery for persistent and non-persistent messages. / 修复持久化和非持久化消息在线下发时丢失 setting（含已读回执标记）、topic 和 expire 的问题。

- Allow v2 archive import to reuse its preparation workspace without a checkpoint conflict, preserving independent archive verification and the original export seal. / v2 归档导入可复用准备阶段工作目录，保留独立归档校验与原始导出校验信息，避免检查点冲突。

- Keep backup credentials on the receiving node: export, repository probes and restore RPCs now carry only exact repository references. Upgrade all cluster nodes together before backup operations; older backup request formats are rejected. / 备份导出、仓库探测与恢复 RPC 仅传递精确仓库引用，凭据在接收节点解析；执行备份操作前须升级所有节点，旧版备份请求将被拒绝。

- Preserve a bounded rolling execution trace and aligned one-second counters from the original mixed SEND qualification when a latency cohort breaches 400 ms. / mixed SEND 原始验证出现延迟超标时，保留有限滚动执行 trace 与对齐的逐秒计数器。

- Preserve cancellation during benchmark metrics/profile response reads so normal workload shutdown can retain terminal evidence. / 保留压测指标及 profile 响应读取期间的取消信号，避免正常停止丢失终止证据。

- Retain an independent hot SENDACK latency profile with bounded I/O context when an earlier throughput alarm has already collected profiles. / 早期吞吐告警已采集 profile 后，仍为热点 SENDACK 延迟超标保留一次独立采集及有限 I/O 上下文。

- Retain failed 500-QPS warmup accounting and bounded failure categories, including mixed SEND pressure counters. / 保留 500 QPS 预热失败计数、有限错误分类及 mixed SEND 压力证据。

- Reuse 500-QPS performance results for documentation/Demo-only changes only after three matching clean main qualifications; unavailable or failed evidence keeps fresh checks mandatory. / 纯文档或 Demo 改动仅在三次 main 基线验证成功且性能输入一致时复用结果；证据缺失或失败时仍执行完整检查。

- Prevent large-group delivery from blocking unrelated Channels that previously shared a worker hash shard, while preserving per-Channel FIFO and bounded queues. / 避免大群投递阻塞原先哈希到同一 worker 的无关频道，保留频道内顺序与队列边界。

- Run messaging correctness independently of 500-QPS performance gates, and include arrival queueing, underload and dropped requests in sustained performance results. / 消息正确性与 500 QPS 性能门禁独立执行，持续压测结果包含请求排队、发压不足和丢弃。
- Preserve confirmed chat-lifecycle failures that terminate measurement early instead of obscuring them as incomplete-duration evidence. / 聊天生命周期测试提前终止时保留已证实的失败原因，避免被测量时长不足掩盖。

## [v3.0.0-beta.21] - 2026-09-19

### 🔧 Improvements / 改进

- Reuse unchanged durable retention state in bounded Channel storage caches, with invalidation around retention changes, truncation and restore/import. / Channel 有界存储缓存复用未变化的持久化保留状态，在保留变更、截断及恢复导入前后失效，减少会话查询的重复读取。

- Retain bounded host and per-second arrival evidence in the original conversation release gate, including rejected windows, without changing its load or acceptance policy. / 会话发布门禁保留原始运行中有界的主机与逐秒请求证据（包括失败窗口），不改变负载和验收标准。

- Overlap up to eight independent Slot message-edit read groups per query, retaining fresh quorum/apply barriers, aligned pages, cancellation and byte bounds. / 单次查询最多并行读取八组独立 Slot 消息编辑数据，保留新的多数派与应用屏障、分页对齐、取消和字节上限。


### 🐛 Bug Fixes / 问题修复

- Include the Controller restart recovery prepared in beta.19–20: verify legacy pruned WAL prefixes against node identity, snapshots, metadata and the complete committed suffix, then restore a newer snapshot before replay when materialized state lags. Real corruption remains fatal. / 包含 beta.19–20 中准备的 Controller 重启恢复修复：核验旧 WAL 清理前缀后的节点身份、快照、元数据及完整提交后缀；状态文件落后时先恢复较新的快照再重放。真实损坏仍拒绝启动。

### ⬆️ Upgrade Notes / 升级说明

- beta.17–20 did not complete publication. This release includes their message-edit functionality, query improvements and Controller recovery changes. Deploy matching server versions and follow the SDK edit/restore merge contract described below. / beta.17–20 未完成发布；本版本包含这些版本准备的消息编辑功能、查询优化和 Controller 恢复修复。各节点须部署一致版本，并遵循下文的 SDK 编辑与恢复合并协议。

- Back up every node's complete data directory before upgrading. Validated legacy WAL recovery is automatic; do not delete WAL or edit checksums. Once a new-format segment is written, rollback requires restoring the pre-upgrade data backup as well as the old image. / 升级前备份各节点完整数据目录。通过核验的旧 WAL 会自动恢复，无需删除日志或修改校验和。写入新格式日志段后，回退必须同时恢复升级前数据备份和旧镜像。

## [v3.0.0-beta.20] - 2026-09-19

### 🔧 Improvements / 改进

- Reuse bounded transport-observer state and delivery buffers, reducing query-time metrics overhead while preserving latest-state revisions and shutdown draining. / 运输层指标复用有界状态与投递缓冲区，降低查询期间的指标开销，同时保留最新状态版本及关闭排空语义。

- Retain bounded per-second timing and slow-arrival evidence in the fixed mixed-query diagnostic, without changing release workloads or thresholds. / 固定混合查询诊断保留有界的逐秒耗时与慢请求调度证据，不改变发布负载或门槛。

### 🐛 Bug Fixes / 问题修复

- Include the Controller WAL restart recovery introduced in beta.19: recover the legacy pruned-prefix CRC defect only after verifying snapshots, metadata, node identity and the complete committed suffix. Corrupted records still fail closed; new WAL segments require an upgraded runtime. / 包含 beta.19 的 Controller WAL 重启恢复修复：仅在快照、元数据、节点身份及完整提交后缀验证通过后恢复旧格式前缀清理造成的 CRC 断链；真实损坏仍拒绝启动，新日志段须由升级后的程序读取。

- Restore a newer Controller snapshot before committed-log replay when the materialized state file lags compaction, preserving restart recovery after readiness probes. / 状态文件落后于快照时，先恢复较新的 Controller 快照再重放提交日志，保证就绪探测与日志清理后的重启恢复。

## [v3.0.0-beta.19] - 2026-09-19

### 🔧 Improvements / 改进

- Avoid repeated sparse-index reads when a channel has no SyncOnce records, with bounded ownership, write/import invalidation and closed-storage checks. / 频道没有 SyncOnce 记录时避免重复读取稀疏索引，保留有界存储、写入与导入失效及存储关闭检查。

- Reuse owned message-page storage during history and conversation sync, reducing copying and allocations while preserving custom-reader isolation and bounded pagination. / 历史与会话同步复用已独立持有的消息页存储，减少复制及内存分配，保留自定义读取器隔离与有界分页。

- Avoid copying replica lists when query metadata batches only need a Slot number, preserving foreground lifecycle and observed-Leader checks. / 查询元数据批次仅需 Slot 编号时不再复制副本列表，保留前台生命周期与已观测 Leader 校验。

- Share one pinned database view within each bounded Slot message-update read batch, reducing per-channel snapshot work while preserving fresh read barriers and byte limits. / 每个有界 Slot 消息更新读取批次共用一个数据库快照，减少逐频道快照开销，保留新鲜读取屏障与字节上限。

- Read conversation lifecycle and runtime routing metadata together at the Slot owner, reducing duplicate query RPCs while keeping remote Leader validation and read deadlines. / 会话查询在 Slot 所属节点合并读取频道状态与运行路由元数据，减少重复 RPC，保留远端 Leader 校验与读取时限。

- Read only the disk frontier for persisted conversation previews and transfer already-owned message pages through local/remote Channel reads, avoiding unused checkpoint reads and duplicate page copies. / 持久化会话预览仅读取落盘尾序号，本地与跨节点频道读取直接转交已有独立所有权的消息页，减少无用检查点读取及重复复制。

- Reuse bounded decoded runtime metadata during conversation queries, with mutation/restore generation fences and independently owned replica lists. / 会话查询复用有容量限制的运行元数据解码结果，写入与恢复通过版本失效保证新鲜度，副本列表保持调用方独立所有权。

- Transfer independently decoded message payloads through conversation/history read adapters, avoiding redundant copies while preserving caller ownership after storage closure. / 会话与历史读取直接转交独立解码的消息正文，减少重复复制，保持存储关闭后的调用方所有权。

- Expose bounded read-stage timings for conversation list/sync responses, head hydration, and message-edit barrier/storage reads. / 增加会话列表与同步响应、摘要补齐、消息修改屏障及存储读取的固定维度耗时指标。

- Read the first surviving sparse ordinal directly for zero-floor conversation counts, avoiding a redundant predecessor seek while preserving retained-history and corruption checks. / 会话计数下界为零时直接读取首条存活稀疏索引，减少一次无效前驱查找，保留历史清理基线与损坏检查。

- Construct Channel message storage keys in one owned allocation, reducing repeated allocation during conversation preview reads while preserving the existing on-disk encoding. / 频道消息存储键使用一次独立分配构造，减少会话预览读取中的重复分配，保持原有存储编码兼容。

- Transfer retired Channel storage warm state without an extra large-struct allocation or interface copies, reducing persisted conversation-read lease churn while preserving independent leases and cache bounds. / 频道存储暖状态回收后直接转移，避免额外大结构分配和接口值复制，减少持久化会话读取的租约开销，同时保留独立租约与缓存容量限制。

### 🐛 Bug Fixes / 问题修复

- Restore a newer Controller snapshot before replaying the committed suffix when the materialized state file lags compaction, avoiding restart failures after readiness probes. / 状态文件落后于快照时先恢复较新的 Controller 快照再重放提交后缀，避免就绪探测与日志清理后重启失败。

- Keep Controller WAL recoverable after snapshot cleanup and restart. Upgrades recover the legacy pruned-prefix CRC defect only after snapshot, metadata, node-identity and complete committed-log verification; corrupted records still fail closed. Newly rotated WAL segments use independent checksums and require this version or newer to reopen. / 修复 Controller WAL 快照清理后重启报 CRC 错误；升级时仅在快照、元数据、节点身份及完整提交日志验证通过后兼容恢复旧格式断链，真实损坏仍拒绝启动。新轮转日志段采用独立校验，写入后须使用本版本或更新版本启动。

- Refresh Controller state on watch notifications and reject older snapshots after newer state is applied, avoiding obsolete startup task replay and routing/maintenance rollback during concurrent readiness probes. / Controller 通知触发当前状态读取，已应用较新状态后拒绝旧快照，避免重复执行过时启动任务，以及并发就绪探测导致的路由与维护状态回退。

- Preserve temporary dependency failures across Channel read RPC so connection loss during failover returns retryable unavailability for ordinary history, exact lookup and conversation queries. / 频道读取 RPC 保留临时依赖故障类型，故障切换中的连接中断在普通历史、精确查询和会话查询中返回可重试的不可用状态。

- Capture bounded system, scheduler/GC, physical commit and sampled replication counters in the first PR append gate, preserving evidence when it fails before mixed SEND starts. / 前置 PR append 门禁保留有界系统、调度/GC、物理提交及采样复制计数，覆盖混合 SEND 开始前即失败的窗口。

- Retain bounded CPU, disk, scheduler/GC, storage and replication counter snapshots from the original PR mixed SEND gate on success or failure, without profiling or changing its 400 ms limit. / PR 混合 SEND 原始门禁无论成功或失败均保留有界的 CPU、磁盘、调度/GC、存储和复制计数快照，不启用 profile，也不改变 400 ms 门槛。

- Add an opt-in fixed-host Linux SEND diagnostic that retains the original 400 ms verdict and collects bounded CPU, execution-trace, storage and replication evidence during measured traffic. / 增加可手动启用的固定 Linux 主机 SEND 诊断，保留原始 400 ms 判定，并采集正式压测期间有界的 CPU、执行 trace、存储和复制证据。

- Exclude setup and completed warmup from mixed SEND benchmark stage statistics, report measured sample counts, and preserve an unbounded histogram tail instead of reporting a false finite P99 upper bound. / 混合 SEND 基准的分段统计排除初始化和已完成的预热，显示正式窗口样本数，并避免将超出直方图范围的长尾误报为有限的 P99 上界。

- Decode all registered Slot commands in Raft log views, including read progress, ordinary/CMD memberships, channel updates, latest-message metadata, and directory/migration tasks; omit message bodies and distinguish unsupported inspection or versions from corrupt log data. / 槽位 Raft 日志支持展示全部已注册命令，涵盖已读进度、普通/CMD 成员关系、频道更新、最新消息元数据及目录/迁移任务；隐藏消息正文，并区分暂不支持展示或版本与日志数据损坏。

### ⬆️ Upgrade Notes / 升级说明

- Back up each node’s complete data directory before upgrading. Validated legacy Controller WAL prefixes are admitted automatically and recorded durably; no WAL deletion or manual checksum edits are needed. After this version writes a new WAL segment, use this version or newer; rollback requires restoring the pre-upgrade backup. / 升级前备份各节点完整数据目录。旧版 Controller WAL 前缀通过完整验证后自动恢复并持久化验证结果，无需删除 WAL 或手工修改校验和。新版本写入新日志段后须使用本版本或更新版本；回退须恢复升级前备份。

## [v3.0.0-beta.18] - 2026-09-15

### 🔧 Improvements / 改进

- Encode batched conversation heads and recent-message responses in one pre-sized buffer, reducing allocation and copying while preserving all supported wire formats and read consistency. / 会话摘要和最近消息的批量响应使用预分配缓冲区编码，减少内存分配与复制，保持协议兼容和读取一致性。

- Reduce runtime metadata decoding allocations by canonicalizing owned replica sets and decoding directly from verified row bytes; preserve corruption checks and caller-owned inputs. / 运行时元数据直接从已校验行解码并原地规范化自有副本集合，减少分配，同时保留损坏校验与调用方数据所有权。

### ⬆️ Upgrade Notes / 升级说明

- Includes the ordinary-message editing and EVENT integration changes prepared in beta.17, whose artifact publication was blocked by the release performance gate. Deploy matching server binaries and adopt the SDK edit/restore merge contract; CMD and stream messages remain non-editable. / 包含 beta.17 中准备的普通消息编辑与 EVENT 接入功能；beta.17 的产物发布被性能门禁阻断。请部署版本一致的服务端，并使用遵循编辑与恢复合并协议的 SDK；CMD、流消息仍不可编辑。

## [v3.0.0-beta.17] - 2026-09-15

### 🚀 New Features / 新功能

- Add ordinary durable-message payload editing with version/restore-epoch checks, idempotent retries, single-channel incremental sync, and opt-in online EVENT hints. History, exact lookup, `/conversation/list`, and `/conversation/sync` read the latest content without changing message order or unread counts; CMD and stream messages remain non-editable. New metadata requires matching server binaries; SDKs must adopt the edit/restore merge contract. / 新增普通持久化消息修改、版本与恢复代数校验、幂等重试、单频道增量同步及按连接协商的 EVENT 提示；历史、精确查询和两个会话接口均返回最新内容，不改变消息顺序或未读。CMD、流消息不允许修改；新元数据要求节点版本一致，SDK 需适配编辑与恢复合并协议。

### 🔧 Improvements / 改进

- Batch message-edit recipient Presence lookups by authoritative node and overlap up to four independent notifications during ready dispatch and durable repair, reducing RPC amplification and backlog while retaining durable progress, bounded queues, and recovery scans. / 消息编辑接收人的在线状态按权威节点批量查询，最多并行派发四条独立通知（覆盖就绪派发及持久化补偿），减少 RPC 放大与积压，保留持久化进度、有界队列和恢复扫描。

- Wake the existing message-edit notification worker after a successful commit through a bounded, coalescing identity queue, reducing cold-channel hint delay while retaining durable recovery scans and cluster-authoritative delivery. / 消息编辑提交成功后通过有界身份队列唤醒现有通知 worker，合并重复任务，缩短冷频道提示等待，同时保留持久化补偿扫描与集群权威投递。

- Coalesce concurrent readiness write probes and reuse successful proof for up to two seconds, reducing Slot Raft noop entries while retaining live Slot, placement and authority checks. / 合并并发就绪写入探针，并在两秒内复用成功证明，减少 Slot Raft 空操作条目，同时保留实时槽位、放置能力与路由权威检查。

- Turn the bilingual v2-to-v3 migration guide into a practical single-node cluster walkthrough, with advanced procedures in a separate reference. / 将中英文 v2 → v3 迁移教程改为单节点集群实战步骤，多节点、插件与异常处理独立为参考页。

### 🐛 Bug Fixes / 问题修复

- Add Grafana panels for persisted conversation-read admission, in-flight batches and shared limit, sampled occupancy, slot hold time, and batch size, restoring coverage of all six exported metrics. / Grafana 补齐会话持久化读取的准入速率、在途批次与共享上限、采样占用、执行占用时长和批次大小面板，恢复六项已导出指标的覆盖。

- Retry a message-edit notification once when its ready-dispatch wave budget expires, avoiding unnecessary cold-slot rediscovery delays while preserving bounded retries and durable recovery. / 消息编辑通知因就绪派发整轮预算耗尽而失败时保留一次有界重试，减少重新扫描冷槽位造成的额外等待，并保留持久化恢复。

- Preserve device identity when routing message-edit EVENT hints so opted-in real clients pass the final session fence and receive updates. / 消息修改 EVENT 提示路由保留完整设备身份，修复真实客户端已协商能力却因会话校验而收不到提示的问题。

- Return HTTP 503 with `code: unavailable` for temporary failures in ordinary history, exact message lookup and both conversation read APIs, preserving legacy error fields so clients can retry the same cursor without parsing error text. / 普通历史、消息精确查询和两个会话查询接口的临时故障统一返回 HTTP 503 与 `code: unavailable`，保留旧错误字段，客户端无需解析错误文本即可重试原游标。

- Inject the release version and commit into Docker server and CLI binaries so Manager node versions report the image release instead of `dev`. / Docker 服务端与 CLI 注入发布版本和提交信息，修复 Manager 节点版本始终显示 `dev` 的问题。

## [v3.0.0-beta.16] - 2026-09-13

### ⚠️ Breaking Changes / 破坏性变更

- Read `/conversation/sync` heads and recent messages from current-Leader persisted storage without activating Channel runtimes; retain legacy fields and cursor rules, and fail the entire request on read errors or response-budget exhaustion. / `/conversation/sync` 的摘要和最近消息改为读取当前 Leader 已落盘数据，不激活频道运行时；保留旧版字段和游标规则，读取失败或响应预算超限时整次请求失败。

- Read conversation-list previews from current-Leader persisted messages without activating Channel runtimes; failed SENDs may still appear. Any read error fails the whole page. Remove `/conversation/retry` and `unresolved`; retry the original list request and cursor. / 会话列表直接读取当前 Leader 已落盘消息，不激活频道运行时，发送失败的消息也可显示；任一读取错误则整页失败。删除 `/conversation/retry` 和 `unresolved`，失败后用原请求、原游标重试。

### 🔧 Improvements / 改进

- Avoid intermediate storage-decoding copies while preserving checksum validation and independently owned decoded messages and metadata. / 存储解码减少中间复制，保留校验和验证及消息、元数据结果的独立所有权。

- Reduce conversation batch allocations by sharing request-scoped authoritative metadata across local read descriptors; preserve wire formats and Leader fences. / 会话批量读取共享本次请求解析出的权威元数据，减少对象分配，保持通信格式及 Leader 校验。

- Add a bounded Linux AMD64 diagnostic workflow for mixed conversation reads, retaining host counters and separate driver/server profiles without changing release gates. / 新增 Linux AMD64 会话混合读取诊断工作流，保留主机指标及独立压测端、服务端剖析，不改变发布门禁。

- Extend release QPS gates with simultaneous conversation list/sync traffic and exact hidden-page checks. / 发布 QPS 门禁增加会话 list/sync 混合负载及隐藏会话准确分页校验。

- Sort bounded legacy membership metadata before limiting `/conversation/sync` preview reads to the requested page prefix; preserve variable-length Channel ID ordering, visibility and post-page filters. / `/conversation/sync` 先排序有界成员元数据，再按目标页读取摘要；保留不同长度频道 ID 的排序、可见性及分页后过滤规则。

- Reduce conversation preview read overhead by reading an exact persisted tail record directly, preserving missing-sequence fallback and read failures. / 会话预览按准确落盘序号直接读取尾消息，减少范围扫描开销，保留序号缺失时的回溯和读取失败语义。

- Expose bounded persisted-conversation read admission, occupancy and hold-time metrics to distinguish backpressure from routing latency. / 增加会话落盘读取准入、占用量和持有时长指标，用于区分读取背压与路由延迟。

- Reduce conversation unread-count CPU and allocations by sharing one bounded persisted-index iterator across both range boundaries. / 会话未读计数的两个范围边界共用一次有界落盘索引迭代，减少 CPU 和内存分配。

- Batch `/conversation/sync` membership and channel-state reads through current Slot leaders to reduce cross-node RPCs while preserving visibility and whole-request failures. / `/conversation/sync` 通过当前 Slot Leader 批量读取成员关系和频道状态，减少跨节点 RPC，保持可见性规则及整次请求失败语义。

- Add opt-in sustained conversation QPS diagnosis with per-node CPU/RPC metrics and separate execution traces. / 新增会话接口持续负载诊断，采集各节点 CPU、RPC 指标及独立执行跟踪。
- Reuse immutable message-storage keys within bounded caches and remove redundant legacy-sync payload copies to reduce conversation read allocations. / 有界复用消息存储 Key，并去除旧版会话同步的重复 Payload 复制，降低会话读取的内存分配。
- Reduce conversation preview allocations by reading only the newest record on ordinary tails while retaining bounded scans over internal records. / 会话预览优先只读取最新一条记录，减少无用消息解码和内存分配，内部消息仍采用有界回溯。
- Gate Docker and binary releases on fixed `/conversation/list` and `/conversation/sync` QPS/P99 and per-request allocation tests in single-node and three-node clusters, including complete responses and zero Channel activation. / Docker 与二进制发布新增会话接口 QPS/P99 与每请求分配量门禁，覆盖单节点和三节点集群，并验证响应完整及零频道激活。

- Auto-detect direct clients and PROXY protocol v1/v2 on TCP and WebSocket Gateway listeners by default, with bounded preface parsing and timeout. Optional trusted CIDRs restrict header sources; omitted or empty accepts unverified client address assertions from any peer. / Gateway TCP 和 WebSocket 默认自动识别直连与 PROXY v1/v2，并限制协议头大小与等待时间；可选可信 CIDR 限制协议头来源，省略或为空时接受任意对端声明的未验证客户端地址。

- Show the configured `guest` username and password on the Manager login page. / Manager 登录页在配置 guest 账号时展示其账号和密码。

- Clarify that Manager message deletion includes the selected message and all earlier messages in the same channel, with explicit bulk deletion confirmation. / 管理台消息删除明确标注“此条及更早消息”，并在批量删除确认中说明同频道、包含未展示历史消息的影响范围。

- Sample rejected WebSocket handshakes as informational diagnostics instead of listener-error stack traces; genuine listener faults remain errors. / WebSocket 握手拒绝改为限频 INFO 诊断，避免扫描请求刷出 ERROR 堆栈，真实监听器故障仍完整记录。

- Exclude normal Slot scheduling coalescing and rescheduling from Manager runtime admission errors; show observed zero errors as normal while preserving missing-data status. / Manager 运行时准入错误排除正常 Slot 调度合并及重新调度，有采集且错误为零时显示正常，无数据仍保持未知。

### 🐛 Bug Fixes / 问题修复

- Track plugin batch channel-owner initialization in the goroutine supervisor while preserving its 16-task concurrency bound and error cancellation. / 插件批量频道归属初始化接入 goroutine 统一托管，保留 16 并发上限和出错取消行为。

## [v3.0.0-beta.14] - 2026-09-12

### 🚀 New Features / 新功能

- Add bounded batch CMD discovery binding for stable source channels and exact request-scoped recipients, sharing one committed start boundary across the batch. / CMD 发现绑定支持有上限的源频道成员批次和精确临时接收者范围，一批共用已提交起始边界。

- Expose `cluster.start_timeout` / `WK_CLUSTER_START_TIMEOUT` for measured cold-recovery readiness budgets, retaining the 30s default and all write, quorum, and placement checks. / 支持配置冷恢复的启动就绪等待期限，默认仍为 30 秒，保留写入、多数派和放置检查。

- Support reviewed transitive duplicate resolution, archive independent v2 unread counters, and preserve absent conversation lists without deleting history; hidden memberships require matching cluster binaries. / 支持获准的去重替代链解析、原独立未读计数归档，以及保留历史访问权限的会话列表隐藏；隐藏成员状态要求集群使用配套程序。

- Support explicitly approved preservation of conversations beyond the original v2 list cap and exact, hash-bound recovery of conflicting conversation states from their original unique indexes. / 支持明确批准后保留原 v2 列表上限之外的会话，并按原行哈希绑定的唯一索引记录恢复冲突会话状态。

- Add exact-row, operator-approved v2 quarantine with immutable original archives, dependent-index proofs, and independently rebuilt omitted-position mappings. / 增加按原记录精确授权的 v2 异常隔离，保留完整原始归档，验证关联索引并独立重建被排除位置的映射。

- Support offline mapping of the exact original search plugin with verified history-rebuild seeds on every target; document the required runtime catch-up upgrade for leader changes. / 支持原搜索插件的精确离线映射，为全部目标生成经过验证的历史索引重建种子，并明确 Leader 变化所需的运行时增量补齐升级。

- Add read-only migration access for Pebble format 19 while preserving legacy source support, source locks, and business compatibility checks; document development-build and plugin checks before downtime. / 迁移读取器增加 Pebble 格式 19 只读支持，保留旧格式读取、源文件锁与业务兼容检查，并补充停机前的开发版本和插件核对说明。

### 🐛 Bug Fixes / 问题修复

- Refresh old empty-number conversation previews even when a legacy client cursor has advanced, preserving unread and visibility boundaries. / 旧客户端游标已前移时仍可刷新空编号历史会话摘要，保留未读和可见范围边界。

- Restore legacy previews for historical messages with empty client numbers using stable read-only aliases, preserving stored records and indexed lookup support. / 历史空客户端编号消息返回稳定的只读兼容编号，恢复会话摘要并支持索引查询，原始记录不改写。

- Restore generated client message numbers for HTTP sends that omit the field, and return the number with the send result so legacy clients can resolve conversation previews. / HTTP 发送省略客户端消息编号时恢复自动生成，并随发送结果返回，避免旧客户端会话摘要为空。

- Keep offline CMD synchronization available after a bound source Channel is disbanded; skip only confirmed terminal sources and retain explicit failures for unavailable reads. / 已绑定源频道解散后，离线 CMD 同步继续读取其他频道；仅跳过已确认的终止源，读取不可用仍明确报错。

- Keep CMD synchronization working when an explicitly bound source has not produced its first persistent command; unavailable reads remain errors. / 显式绑定的频道尚未产生首条持久 CMD 时，按空记录处理，避免阻断其他命令同步；读取不可用仍返回错误。

- Restore legacy `POST /messages` exact lookup by message ID, sequence, and client message number, using committed indexes with membership and retention checks.

- Fix group CMD delivery to use current source-group subscribers for persistent and transient commands, including after membership changes.

- Allow a connected plugin readiness handshake to use the remaining startup budget, avoiding repeated premature timeouts when the node is CPU throttled. / 插件就绪握手使用剩余启动等待期限，避免 CPU 限流时反复提前超时导致启动失败。

- Confirm retried sends against current Leader committed history before returning success; a local durable proposal alone no longer produces a successful send acknowledgment. / 重试发送必须由当前 Leader 的已提交历史确认，避免将仅本地落盘的提议误报为发送成功。

- Preserve committed channel migration task chains across Slot replay batch boundaries, preventing older Leader metadata from reappearing after restart. / 修复 Slot 日志重放批次边界导致后续频道迁移任务被误跳过，避免重启后恢复出旧 Leader 状态。

- Preserve the canonical Controller Raft 100ms tick through the runtime facade, avoiding an unintended 200ms election floor during cold recovery. / Controller 统一使用 100ms 默认 tick，避免上层覆盖后将选举等待下限缩短为 200ms，导致冷恢复期间频繁重新选举。

- Refresh older loaded channel authority during committed history and conversation reads, then require fresh quorum recovery before serving messages. / 历史和会话读取遇到旧频道运行状态时重新加载当前权威信息，完成多数派恢复后再返回数据。

- Preserve the failed channel migration task and phase in bounded worker diagnostics, including when a later tick deadline expires. / 频道迁移日志保留失败任务和阶段，避免后续超时覆盖原始错误。

- Keep healthy Slot replay ranges batched when conditional metadata conflicts occur, preserving Raft order and durable stale-entry watermarks while reducing synchronous commits. / Slot 日志回放遇到条件冲突时继续批量提交无冲突区间，保留 Raft 顺序及过期操作的持久化进度，减少同步落盘次数。

- Resolve plugin channel ownership from current Slot metadata after leader changes, preventing requests from repeatedly forwarding to a stopped node. / 频道 Leader 变化后，插件从当前 Slot 元数据解析所属节点，避免请求持续转发到已停止的节点。

- Exclude internal recovery and SyncOnce records from unread badges and set-unread boundaries; keep legacy unread-history pulls and deleted conversation visibility correct after failover. / 未读计数及设置未读边界排除内部恢复与 SyncOnce 记录，修复故障切换后旧客户端未读历史拉取和已删除会话的显示。

- Keep imported hidden conversations absent during cluster recovery; only a newer business message or explicit activation reveals them. / 集群恢复时保持迁入的隐藏会话不可见，仅新业务消息或明确激活后显示。

- Bind reviewed conversation replica choices and archive-only decisions to every original copy, including absence; preserve the full source archive. / 会话副本选择及仅归档决定绑定全部原副本和缺失状态，保留完整源归档。

- Prevent offline migration index joins from exhausting their read cache when write memtables grow. / 修复离线迁移写入内存表增长后耗尽读缓存、导致索引校验反复读取数据块的问题。

- Preserve original message Expire values through v2 migration, native appends, reads, restart, and replica recovery; bind lifetimes in versioned quorum proposals and reject lossy older RPC encodings. / v2 迁移及原生写入、读取、重启和副本恢复保留消息 Expire 原值，以版本化提案校验有效期，并拒绝会丢失该字段的旧 RPC 编码。

- Restore the legacy `/plugins/:plugin_no/*path` Product HTTP route through the existing plugin usecase, with bounded bodies/timeouts and maintenance fencing, so business backends can call search plugins after upgrading. / 恢复经现有插件用例处理的 Product HTTP 插件路由，限制请求体与调用时长并保留维护屏障，使业务后端升级后仍可调用搜索插件。

### 🔧 Improvements / 改进

- Reuse verified duplicate-chain suffixes within each offline migration pass and count terminals on disk, avoiding quadratic history lookups while retaining original edge proofs. / 离线迁移在每次重建内复用已核实的去重链后缀，以磁盘索引统计终点，避免重复遍历，保留完整原始替代证据。

- Overlap bounded authoritative permission checks during batch history and conversation synchronization to reduce reconnect latency for accounts with many conversations. / 会话及历史批量同步以有限并发检查权威权限，降低多会话账号的重连等待。

- Batch offline CMD reads across bound channels to reduce reconnect latency for users in many groups, preserving acknowledgement boundaries and complete-result failure handling. / 离线 CMD 按频道批量读取，降低多群用户重连耗时，保持确认边界和完整结果的错误处理。

- Batch plugin channel-owner lookups through current Slot authority, sharing metadata reads and bounding concurrent cold-channel initialization during global search. / 插件按当前 Slot 权威批量查询频道所属节点，合并元数据读取，并以有上限的并发处理冷频道初始化。

- Avoid per-row key-range allocations during Slot snapshot restore while retaining the same ownership and namespace checks. / Slot 快照恢复时避免逐行重复分配键范围，保持所属 hash slot 和命名空间校验不变。

- Report bounded channel-repair progress, blocked examples, and worker errors instead of silently discarding failed background ticks. / 以限频日志报告频道修复进度、阻塞示例和后台任务错误，避免静默丢弃失败信息。

- Reuse sealed migration preparation during export while rechecking source freshness and all exported bytes; compute invariant lookup-policy digests once per selection. Independent import and verification still rebuild original records. / 导出复用带摘要的迁移准备结果，重新核对来源和全部导出字节；会话选择仅计算一次固定策略摘要。导入和独立验证继续从原记录重建。

- Merge sorted source indexes during migration validation to avoid per-index point lookups, and report preparation stage durations without weakening missing, conflicting, or orphaned-index checks. / 迁移校验采用有序索引归并，减少逐条查询，并输出准备阶段耗时，保留缺失、错指与孤立索引检查。

- Distinguish existing-channel quorum service from new-channel placement readiness during three-node migration fault tests. / 区分三节点迁移故障演练中的已有频道多数派服务与新频道放置就绪条件。

### 📚 Documentation / 文档

- Align static documentation publication checks, navigation counts, and overview tests with the source-backed Product HTTP operation registry, including legacy message lookup. / 文档发布产物检查、导航数量及总览测试以源码对应的 Product HTTP 接口注册表为准，包含旧版消息查询接口。

- Correct migration terminology: 12 physical Slots own the 256 logical hash slots. / 修正迁移教程术语：12 个物理 Slot 承载 256 个逻辑 hash slot。

- Document explicit CMD binding and disconnected-recipient acceptance as prerequisites for v2 migration cutover. / 补充 v2 迁移切换前的 CMD 显式绑定适配和离线接收者验收要求。

- Clarify v2 migration timeout budgeting and safe preparation retries after interruption. / 补充 v2 迁移任务的超时预算与预检中断后的安全重试说明。

- Provide reusable v2 migration steps with an explicit reader baseline, release capability checks, generic plugin guidance and optional search-index rebuilding, host resource budgets, and separately captured stage logs. / v2 迁移教程提供通用步骤，明确来源读取基线与版本能力，补充通用插件指引、可选搜索索引重建和宿主机资源预算，并分别保存阶段日志。

- Clarify three-node Compose migration addresses, independent bind mounts, Slot counts, and validation before container startup. / 明确三节点 Compose 迁移的容器通信地址、独立绑定目录、Slot 数量和启动前校验要求。

- Document v2 migration configuration semantics for person whitelists, TCP PROXY protocol, and business data-source synchronization. / 补充 v2 迁移中单聊白名单、TCP PROXY 协议和业务数据源同步的配置差异。

- Document business-database sequence mapping during v2 migration, including deletion boundaries and message references that client cache resets cannot repair. / 补充 v2 迁移时业务数据库的序号映射要求，涵盖清理客户端缓存无法修复的删除边界与消息引用。

### ⬆️ Upgrade Notes / 升级说明

- Use matching beta.14 server and wkcli binaries on every target node for the new expiration, hidden-conversation, and indexed-RPC formats. Keep a complete cold backup and rehearse v2 migration before switching; a source-build verification does not replace validation of your own data. / 新的有效期、隐藏会话和索引 RPC 格式要求各目标节点使用配套的 beta.14 服务端与 wkcli。切换前保留完整冷备并演练 v2 迁移；源码构建验证不能替代对自身数据的校验。

## [v3.0.0-beta.13] - 2026-09-09

### 🔧 Improvements / 改进

- Add immutable DATA-FORMAT.json identity to fresh v3 node directories and migration outputs, reject unsupported formats before startup, and expose read-only `wkcli db info`; existing unmarked directories remain unregistered. / 全新 v3 节点目录和迁移产物增加不可变 DATA-FORMAT.json 版本标识，启动前拒绝不支持的格式，并提供只读 wkcli db info；已有无标识目录保持未登记。

- Allow v2 migration plans to omit `source_commit`, defaulting to the supported reader schema while retaining format checks and legacy plan/archive identity; operators no longer need to identify their deployed binary commit. / v2 迁移计划允许省略 source_commit，默认使用支持的读取规则并保留格式检查及旧计划、归档身份，部署者无需查询旧二进制提交号。

- Require automatic installed `wkcli` identity and offline functional acceptance on all four signed-package client distributions before a new release is complete. / 新版本签名包发布增加四种 Linux 系统的 wkcli 安装身份与离线功能自动验收，全部通过后才算交付完成。

### 📚 Documentation / 文档

- Simplify the bilingual v2 → v3 migration guide into four steps, with explicit multi-server file collection and distribution and expandable troubleshooting and data policies; use 12 logical Slots and explain source revision compatibility. / 将中英文 v2 → v3 迁移指南精简为四步，明确多服务器冷备汇总与目标分发，排障和数据策略按需展开，计划示例采用 12 个逻辑 Slot 并说明来源提交字段的兼容写法。

- Automatically check compatible Web EasySDK npm releases, verify the bilingual tutorial in Chromium, and propose reviewed documentation upgrades. / 自动检查兼容的 Web EasySDK npm 新版本，在 Chromium 验证中英文教程后创建文档升级 PR，交由维护者审核。

- Keep EasySDK tutorial versions and installation pins in one shared manifest so compatible upgrades synchronize bilingual instructions and download links. / EasySDK 教程版本及安装引用集中到统一清单，兼容升级可同步中英文安装说明和下载链接。

- Document released wkcli installation, paired server/CLI version checks, and installed-command examples in both languages; complete the migration tool navigation. / 补齐中英文 wkcli 发布版安装、服务端与工具版本核对、已安装命令示例及迁移工具导航。

### 🐛 Bug Fixes / 问题修复

- Fix dual-architecture Docker release verification and recovery by pulling each platform through its immutable child manifest. / 修复 Docker 双架构发布校验与恢复流程，按不可变子清单分别拉取各架构镜像。

## [v3.0.0-beta.12] - 2026-09-09

### 🔧 Improvements / 改进

- Consolidate operator tools into `wkcli bench`, `wkcli db`, and `wkcli migrate`; remove the separate `wkbench`, `wkdb`, and `wkmigrate` executables, migrate repository callers, and include version-matched `wkcli` in binary archives and native packages. External scripts must adopt the new subcommands. / 运维工具统一为 `wkcli bench/db/migrate`，移除旧独立程序并迁移仓库调用；二进制归档与原生安装包包含同版本 `wkcli`，外部脚本需切换新子命令。

- Align the complete Product HTTP reference with all 42 runtime routes, including event projection sync and the native send `header.red_dot` flag. / 将完整 Product HTTP 文档对齐全部 42 个运行时接口，补齐事件投影同步和发送请求的原生 `header.red_dot` 字段。

- Add a bilingual v2 → v3 offline migration guide covering plans, data policies, independent verification, client cutover, and rollback boundaries. / 新增中英文 v2 → v3 离线迁移指南，覆盖迁移计划、数据处理、独立校验、客户端切换与回退边界。

- Add an isolated Docker rehearsal for a delivered v2 migration package, with fresh targets, archive-only import/verification, exact import retry and bounded resource guards. / 增加迁移交付包的隔离 Docker 演练脚本，覆盖空目标、仅依赖归档的导入与校验、重复导入和资源保护。

- Restructure all eight EasySDK quickstarts and examples in Chinese and English around first-message integration, move historical validation into engineering reference, and pin Web installation to 2.0.5. / 重整八个平台的中英文 EasySDK 入门与示例，统一首次收发流程，将历史验证移入工程文档，并将 Web 安装版本更新为 2.0.5。

- Use current health, retain fair Channel repair scan progress, and activate authoritative cold replicas from consistent durable frontiers for migration probes after node loss; allow fenced leader recovery while keeping business writes closed. / 频道修复使用最新健康状态、保留公平扫描进度，并按权威元数据和一致持久化状态加载冷副本；写入栅栏内可完成新 leader 恢复，业务写入仍保持关闭。

- Document C# EasySDK application endpoint replacement and optional three-node reproduction, with server blockers tracked separately. / 补充 C# EasySDK 应用侧地址切换与三节点手动复现说明，单独记录服务端阻塞。

- Document Python EasySDK group examples and installed-package membership/permission acceptance, including the required server cache fix. / 补充 Python EasySDK 群聊示例、正式包成员与权限验收，以及所需的服务端缓存修复说明。

- Document Rust EasySDK released-package three-node messaging, permissions and same-endpoint ingress crash recovery acceptance. / 补充 Rust EasySDK 正式包三节点通信、权限与接入节点崩溃后原地址重连验收。

- Document Rust EasySDK weak-network and resource-boundary acceptance, including SEND ambiguity, backpressure, observer lag and repeated cleanup. / 补充 Rust EasySDK 弱网与资源边界验收，覆盖发送结果未知、背压、监听器落后和反复清理。

- Document C++ EasySDK released-package three-node WSS recovery acceptance and clarify uncertain SEND outcomes and same-endpoint reconnect behavior. / 补充 C++ EasySDK 正式包三节点 WSS 恢复验收，明确 SEND 结果不确定性与原地址重连边界。

- Make Manager JavaScript preload ordering reproducible while preserving stylesheet order, so rebuild verification is stable. / 固定 Manager JavaScript 预加载顺序并保留样式顺序，避免重建校验因依赖遍历顺序变化失败。

- Document independent Python EasySDK three-node WSS fault recovery and bounded stability acceptance. / 补充 Python EasySDK 三节点 WSS 故障恢复与限时稳定性验收说明。

- Document Rust EasySDK group messaging and released-package checks for member fanout, permissions, membership changes and reconnect. / 补充 Rust EasySDK 群聊用法及正式包成员投递、权限、成员变更与重连验收。

- Clarify the pending C++ EasySDK submission to the default vcpkg catalog and retain the working custom-registry setup in both languages. / 补充 C++ EasySDK 申请进入 vcpkg 默认目录的待收录状态，中英文接入说明继续保留可用的自定义 registry 配置。

- Document WuKongEasySDK-Python 0.1.0 PyPI installation, matching examples, and published-package verification. / 更新 WuKongEasySDK-Python 0.1.0 的 PyPI 安装、配套示例与正式包验证说明。

- Document Rust EasySDK 0.1.0 public-package WSS recovery acceptance and stabilize the ready-key scheduler regression test with deterministic synchronization. / 补充 Rust EasySDK 0.1.0 正式包 WSS 恢复验收，并使用确定性同步稳定调度器就绪 Key 回归测试。

- Publish Rust EasySDK 0.1.0 installation instructions for crates.io, with bilingual examples and separately identified package and WSS recovery verification. / 更新 Rust EasySDK 0.1.0 的 crates.io 正式包安装文档，提供双语示例并分别记录包校验与 WSS 恢复验收。

- Increase the initial logical Slot count in `wukongim init` and shipped single-node/three-node cluster configurations from 10 to 12. Hash slots remain 256; existing clusters retain their persisted Slot count. / `wukongim init` 及随仓库提供的单节点、三节点集群配置将初始逻辑 Slot 数从 10 调整为 12；Hash Slot 保持 256，已有集群继续使用持久化的 Slot 数。

- Improve Manager node-log troubleshooting with explicit keyword search, a navigable details drawer and copy feedback, reliable retry, and live scrolling that preserves the reading position. / 优化管理台节点日志排查：关键字提交查询、可切换事件的详情抽屉与复制反馈、可靠重试，以及保护阅读位置的实时跟随。

### 🐛 Bug Fixes / 问题修复

- Update the embedded Prometheus gRPC dependency to v1.83.2 to address CVE-2026-84445. / 将内嵌 Prometheus 的 gRPC 依赖升级至 v1.83.2，修复 CVE-2026-84445。

- Fix release archive validation to include the unified `wkcli` executable, and use the official Go module proxy in hosted image builds. / 修复发布归档校验遗漏统一 `wkcli` 的问题，并在托管镜像构建中使用官方 Go 模块代理。

- Fix Channel follower replacement stalling before the spare joins ISR: copy the committed log in bounded pages, refresh durable follower progress, and keep temporary catch-up lag retryable without reducing quorum. / 修复 Channel 副本替换在备用节点加入 ISR 前停滞的问题：分页同步已提交日志、刷新持久化进度，并保留暂时落后任务的重试能力，不降低仲裁要求。
- Migration verification accepts valid empty-sender messages while checking their existing exact client index; history continuation reads respect the remaining page demand. Recovery rechecks all observed tails, and timed-out migration tasks yield without skipping peers.

- Reconstruct online routes from current gateway owners after Slot authority changes, preventing an empty rebuilding directory from skipping acknowledged messages. / Slot 权威切换后按连接所属节点重建在线路由，避免空目录将已确认消息的在线接收者误判为离线。
- Recover consecutive Channel failures by proving compatible durable tails, copying missing immutable entries, and rechecking quorum without truncating acknowledged messages; rotate migration tasks so one waiting recovery cannot starve others. / 连续节点故障时验证日志前缀、补齐缺失记录并重新确认 quorum，保留已确认消息；轮转迁移任务，避免单个恢复任务阻塞其他频道。
- Synchronize benchmark RECVACK counter assertions with completed accounting under race instrumentation. / 修复 race 模式下 RECVACK 计数测试过早断言的问题。

- Restore online delivery for ordinary `no_persist=1, sync_once=0` HTTP and WKProto sends, returning a transient message ID with sequence zero and preserving the receive flag without writing message history. / 修复普通频道 `no_persist=1, sync_once=0` 的 HTTP 与 WKProto 消息成功返回却不在线投递的问题；分配瞬时消息 ID、保持序号为零并保留接收标志，不写入消息历史。

- Refresh group recipient versions from the current Slot leader before routed sends so membership changes through another ingress exclude removed users and include new members. / 群消息发送前从当前 Slot Leader 读取成员版本，修复跨入口变更成员后被移除用户仍收消息、新成员漏收的问题。

- Bundle Prometheus binaries built from pinned source with dependency security fixes in Linux amd64/arm64 Docker images so enabling the managed Prometheus process starts successfully and persists metrics on the existing data volume. / Docker 镜像为 Linux amd64/arm64 内嵌从固定源码构建并修复依赖漏洞的 Prometheus 二进制，修复开启内置进程后启动失败、容器反复重启的问题，指标随现有数据卷持久化。

- Preserve queued WebSocket payloads across subsequent reads, preventing corrupted JSON-RPC messages and unexpected client disconnections. / 修复 WebSocket 入队数据被后续读取覆盖导致的 JSON-RPC 消息损坏与客户端异常断开。

- WebSocket handshake rejection logs now include peer addresses, HTTP status, and bounded requested/expected paths for path mismatches without URL query parameters. Manager parses console log fields and shows the error and listener without expanding details. / 完善 WebSocket 握手拒绝日志，补充来源地址、HTTP 状态和路径不匹配时的实际/期望路径，不记录 URL 查询参数；Manager 支持解析 console 日志字段并直接显示错误原因和监听器。

- Fix JavaScript/Web quickstart reconnect history occasionally appearing empty while person membership is still being projected after SENDACK; the example backend now retries empty latest pages within its existing finite budget. / 修复 JavaScript/Web 示例重连时偶发空历史：后端在既有有限预算内等待最新空页的单聊成员投影。

- Read device credentials from the current Slot leader so newly written or rotated Tokens authenticate consistently through any ingress, including nodes outside the Slot replica set. This uses promoted internal RPC 87; upgrade all cluster nodes together before relying on cross-node authentication.
- Fix benchmark Token preparation to persist device credentials through the user use case before chat-lifecycle CONNECT, restoring authenticated three-node workloads without disabling Gateway authentication.
- Restore Manager browser smoke validation with Gateway Token authentication enabled by using all-node HTTP readiness before authenticated browser navigation.
- Restore the documentation browser acceptance runner and pinned Chromium dependency; validate BFF-issued credentials with Gateway Token authentication enabled, including bidirectional messaging and reconnect recovery.
- Fix transient person-channel command sends rejecting valid system senders or deriving recipients and client channel IDs with the command suffix. Preserve the command flag on delivered packets.

- 修复内部控制记录导致普通历史分页提前结束的问题：单次与批量同步、插件读取在有界扫描内按可见消息数量判断 `more`，整页控制记录不再遮住更早历史；聊天 Demo 沿用调用方页大小，并支持在没有滚动条时手动加载更早消息。

- 恢复后的旧 Channel Leader 若本机日志已进入更高任期，会按有效持久化证据刷新失效路由，避免首条发送误报日志冲突；真正的同任期冲突仍拒绝。

- 原生频道故障转移在每轮五秒预算内连续推进同一任务的有限步骤，并轮转读取积压任务，避免不可达目标或阶段间空等阻塞其他频道恢复；存储格式不变。

- 修复大量频道下健康报告过期后漏掉已扫描频道的及时故障切换：节点失去可用资格时重新开始有界扫描，状态不变时继续原游标，页数与任务预算不变。

- 原生频道恢复取得可用多数派及精确日志证明后不再等待暂停副本的探测超时；已到达的冲突／更长尾部仍参与校验，迟到响应保持有界回调所有权。

- 修复故障换主在写入隔离续期后误等待排空不可用旧主的问题：重新核验存活目标副本，避免阻塞后续频道修复。

- 修复副本不可达时重复发送可能永久占住频道待提交项的问题：本地确定冲突直接进入持久化幂等校验，保留原消息 ID 和序号，后续消息可继续写入。

- 原生频道换主恢复保留已观察到的尾部，对同链落后副本复制缺失的原提案后重新证明多数提交，支持三副本中一个 Leader 暂停时继续写入；本地恢复不覆盖已有记录，内容冲突仍阻断。

- 修复节点进程暂停后旧频道写入长期等待失联 Leader 的问题：转发尝试有界超时并刷新路由，仅对持久化且带原幂等键的消息重试；频道修复扫描跨轮次保留游标并轮转 Slot，避免后续频道长期得不到故障切换。

- Chat Demo 默认使用已有 Web Token 登录，不重写服务端凭据；凭据保存在当前标签页而非 URL，刷新或重新同步时重建消息/会话缓存。创建演示凭据须显式选择，退出会清除本标签页凭据。
- 修复 Chat Demo 向前翻页时文本和订单卡片显示错位；有未发送草稿时禁用重新同步，并保留明确的凭据错误提示。

- 修复原生恢复过程中的错误隔离：独立元数据请求不再继承同批请求的校验错误；副本尚未提升时 Leader 故障可撤销旧补建任务后重新选主；追加转发连接不可用返回可重试错误。

- 修复原生频道替换副本无法追平的问题：通过有界后台任务复制已提交历史，新副本不计入写入 quorum；修复恢复检查读取已加载副本的过期进度。

- `wkmigrate prepare` 遇到活动插件时继续执行独立的源业务副本检查，失败时输出已完成的检查证据并保持退出码 1；插件未兼容时仍不生成可转换、可导出的准备结果。

- 迁移候选同步 main 已有的空会话兼容修复：授权成员读取尚无消息的频道时返回空数组，保留成员限制和真实故障；补充全流消息排除后的 HTTP 同步、未读操作及重启追加验收。

- Recover cold quorum Channel leaders before history and conversation reads, including restarted empty replicas; return errors while recovery is unavailable instead of incomplete successful pages. Keep uncommitted messages invisible when reverse-reading a zero committed watermark. / 修复多节点重启后历史末条消息或会话遗漏：读取前完成原生 quorum 恢复，并阻止倒序读取暴露未提交消息。

- Fix read-only message catalog pagination across different-length channel keys so diagnostics and migration verification do not omit channels at page boundaries.
- Recover native cold Channel replicas for leader failover and allow quorum verification while a transfer write fence remains active; business writes remain fenced until cutover validation finishes.
- Preserve native `SyncOnce` in Channel RPC v8 so remote history reads keep recovery barriers and CMD records filtered; reject lossy legacy-codec fallbacks without changing storage.
- Preserve original message `red_dot` in the existing v3 stored flag and through ordinary send, history reads, replication and recovery; do not archive or clear it during v2 migration. Target nodes require Channel RPC v8 / Exchange v4 and a coordinated all-node upgrade.

- `wkmigrate authority` 识别旧 v2 原样保存配置版本的规则；仅在所有所属 Slot 副本的前后命令、完整配置字段及消息历史均匹配时，识别历史 Leader 指向自己的无成员变更标记。缺失证据仍阻止候选判定，不改写原库，也不放行未证实的状态。

- 迁移输出遵守现有 v3 消息存储与复制约束；不再引入迁移专用摘要格式或历史前缀恢复分支。无法完整保留的协议字段、非 1 起始历史及重复 ID 明确阻止迁移，不改写标识或额外丢弃数据。

- 迁移预检核对原插件绑定的主键与用户、插件双向业务索引，避免把原账号旧插件字段为空误判为无绑定；插件运行及配置兼容门槛仍保持。

- 迁移预检按原版语义保留零配置版本和非空 ID 的类型 0 源频道配置；仍按所属 Slot 核对副本一致性，不改写版本，也不放宽消息、会话和频道策略的身份检查。
- 迁移工具无损保留原 v2 会话及频道配置中的非 UTF-8 标识，按原字节关联、路由和校验，避免 JSON 替换字符合并不同身份；更新工具后须使用新的工作空间和归档。
- 迁移预检识别原 v2 独立写入的频道成员计数，并从原用户、设备解析个人权限频道；完整保留黑名单及原始计数，避免误报缺失频道身份或凭计数创建频道属性。无法解析的实际权限和空身份记录仍拒绝。
- 迁移配置比较保留原始历史离线统计作为证据，但不再将各节点的离线次数、离线时间差异误判为权威配置冲突；Leader、任期、副本及复制日志检查保持严格。
- 迁移预检按原版 v2 恢复语义处理空用户 ID 的会话缓存：完整归档并记录数量，不再误报为无效已读位置，也不创建空用户会话。

- 恢复原版 `/message/eventsync` 的持久事件投影读取，保留事件序号、分页及可见性过滤行为。

### 🚀 New Features / 新功能

- Show selected-node startup configuration as redacted TOML with effective defaults, full-document search/copy, and optional detailed Chinese/English comments; older nodes report unsupported TOML inspection explicitly. / 节点配置页改为脱敏 TOML，补齐生效默认值，支持全文搜索、复制和可选中英文详细说明，并明确提示旧节点不支持的情况。

- Add opt-in synchronous `msg.before_send` Webhooks for payload replacement or rejection, independent timeout/error policies, bounded concurrency, and business rejection codes 128–255 through SENDACK and HTTP. / 新增可选同步发送前 Webhook，支持内容修改、拒绝发送、独立超时及错误策略、有界并发和业务拒绝码透传。
- Add `message.cmd_channel_suffix` (`WK_MESSAGE_CMD_CHANNEL_SUFFIX`), defaulting to `____cmd`, consistently across command send, delivery, sync, plugins and Manager filtering. All nodes must agree; changing the suffix does not migrate existing command channels or bindings.

- `wkmigrate` 支持按捕获摘要、用户／频道身份和保留消息尾序号限定补齐缺失会话，将已核验历史设为已读；原生历史可见范围保持完整，未批准或证据变化的情况仍拒绝。

- `wkmigrate` 可显式接受经完整消息前缀、正式副本多数和已应用配置日志证明的源副本落后；保留当前 Leader 原历史并在归档重建时重新核验，默认仍阻断空 Leader、同任期换主及内容冲突。另可按显式恢复决定选取空 Leader 频道的一份完整正式多数副本，绑定捕获、完整诊断和消息摘要；未知异常仍阻断。

- `wkmigrate` 支持插件程序分块归档、离线重建、原生目录安装及独立文件校验；显式兼容规则仅接受已审计的 AI 示例 Linux/amd64 原程序、Receive 注册和统一配置。未知程序仍阻断，精确重试拒绝程序被替换或权限漂移。

- `wkmigrate` 可显式将原用户创建／更新时间完整留档，以适配没有对应字段的 v3 原生用户表；报告绑定每个节点的原值，归档重建重新核对，用户身份、插件绑定及设备凭据仍严格比较。

- Add explicit offline stream-message exclusion with source archives, continuous per-channel sequences, mapped read/delete boundaries, and native append/restart validation. / 离线迁移支持显式排除流消息，完整归档源行、连续编号频道消息并映射读删位置，验证原生追加与重启接续。

- `wkmigrate dedupe-plan` 报告 v3 新增按节点的消息字段影响统计，区分排除 CMD、去重后的保留消息与排除消息，并提供有界样本；不修改协议字段、不放宽兼容检查，需使用新的规划工作空间。

- 迁移计划新增 `plugin_configs`，可让指定插件统一采用某源节点的有效配置，同时保留各节点启用状态、时间戳和全部原配置。导入配置纳入批次完整性检查，离线校验从原始归档独立重算并拒绝缺失、篡改或多余配置；业务兼容检查仍保留。

- 新增插件迁移的单节点/三节点隔离验收，串联原绑定导入、默认程序扫描、节点配置、真实消息落库，并在两次完整重启后、发送新消息前核对全部已有消息和回复；发现逐节点配置会影响自动回复内容时，仍阻止业务兼容放行，支持对已批准的指定插件显式选择统一配置来源。

- 迁移工具支持把原 `PluginUser` 绑定按 UID 重新分配到 v3 原生表，并从源归档独立核对绑定字段、副本数量和双向查询；原纳秒时间保留在归档，目标沿用原生毫秒精度。插件程序、配置及业务行为仍须通过兼容验收。

- 迁移计划可显式指定 `plugin_nodes`，为每个目标选择配置来源，支持同一来源扩展到多个目标及缩容时明确选择来源；全部原配置留档，保持所选启用状态和时间戳。遗漏或重复目标、未知来源时拒绝，归档重建独立重算；该步骤不解除插件业务兼容检查。

- `wkmigrate diagnose` 的插件兼容问题新增各节点的配置、方法及原记录指纹，可识别节点配置差异且不输出配置值；诊断结果不代表插件已兼容，也不放宽迁移检查。

- 迁移工具可按原唯一索引与当前 Slot Leader 列表核对重复会话，保留已读、删除位置及列表版本，并检查去重前数量上限；空频道管理记录仅在无业务引用、正式副本及原配置日志一致时完整归档。两项均须显式启用，归档重建重新验证，默认仍严格拒绝。

- `wkmigrate` 新增显式 `metadata.device_lookup=v2_cold_start` 选项，按原版冷启动登录的 UID 索引保留最小设备 ID 的完整凭据；原始重复记录留档，归档重建重新选择并验证。默认拒绝重复凭据，不推断停机前缓存，也不放宽副本一致性或会话检查。

- `wkmigrate prepare` 从原始捕获的 Slot 配置命令和完整消息历史重建来源证明，支持有充分证据的补副本状态及历史 Leader 自指标记；归档携带命令并独立重验，缺失、改动或错位命令仍拒绝，不改变原库或 v3 放置与存储逻辑。

- `wkmigrate` 支持显式排除 CMD 消息、保留最新重复消息并压紧剩余序号；同步映射普通会话的已读/删除位置，省略旧 CMD 同步位置，生成可校验序号映射，支持 `export-map` 从归档重建。原始记录完整归档，跨频道冲突及不确定来源仍拒绝，不改变 v3 存储逻辑。

- 新增 `wkmigrate dedupe-plan`：按频道内原序号规划重复 MessageID 或发送者 ClientMsgNo 的最新记录保留，输出每条候选删除记录、保留依据及连续序号影响；源数据保持不变，跨频道身份冲突与相互淘汰的保留记录明确阻止规划通过。

- 新增 `wkmigrate authority` 专项核验：只读核对带迁移标记的源频道配置、已保留的 Slot 配置日志及逐序号副本消息，输出校验和绑定的分类证据；不清除迁移标记、不选择或修改业务数据，也不放宽迁移门槛。

- 新增 `wkmigrate diagnose` 全量源诊断：收集所有可读节点的兼容问题，以磁盘排序统计重复 ID/索引冲突，输出分节点数量、有限样例和带校验和的完整明细；扫描不完整时明确标记，诊断结果不能作为迁移通过凭据。

- `wkmigrate` 支持显式排除升级遗留的旧流分片及元数据，保留主消息及原序号；排除项完整归档并列出数量和校验摘要，默认仍拒绝，插件兼容检查不受影响。
- 新增 `wkmigrate prepare/export/import/verify` 离线迁移命令，读取未经升级的固定 v2 源版本，导入全新 v3 集群，并校验业务字段、消息索引、摘要链、初始化快照与副本记录数量。相同计划支持中断恢复；拒绝不兼容业务插件、关键源索引损坏和超出原生恢复预算的单条消息，不覆盖已有业务目标。大规模性能验收尚未完成。

### 📚 Documentation / 文档

- Update C# EasySDK documentation with published npm `easyjssdk 2.0.5` interoperability evidence for Node and Chromium/WSS.

- Document C#/Chromium WSS acceptance with certificate rejection controls and separately pinned JavaScript native-WebSocket recovery source. / 补充 C#/Chromium WSS 验收、证书拒绝检查与独立固定版本的 JS 原生 WebSocket 恢复修复记录。

- Document C++ SDK 0.1.0 prebuilt archives for Windows x64, macOS arm64 and Linux x64, including offline CMake integration, compatibility, checksums and upgrades. / 补充 C++ SDK 0.1.0 三平台预编译包的离线 CMake 接入、兼容要求、校验和升级说明。

- Add C#/JavaScript EasySDK interoperability evidence for public NuGet and candidate source, including pinned dependencies, recovery scenarios, and Node/ws transport scope. / 补充 C#/JavaScript EasySDK 正式包与源码互通验证记录，明确固定依赖、故障恢复场景和 Node/ws 传输范围。

- Add bilingual WuKongEasySDK-Python quickstarts, source installation, asyncio lifecycle guidance, and Python/JavaScript interoperability evidence. / 新增 WuKongEasySDK-Python 中英文接入教程、源码安装、asyncio 生命周期说明与 Python/JavaScript 互通验证记录。

- Document the C++ EasySDK vcpkg Git registry with automatic dependency installation and a minimal CMake consumer. / 新增 C++ EasySDK vcpkg Git registry 接入文档，支持自动安装依赖和最小 CMake 消费端示例。

- Add bilingual WuKongEasySDK-Rust quickstarts with pinned Git installation, Tokio lifecycle, bounded queues, and Rust/JavaScript interoperability examples. / 新增 WuKongEasySDK-Rust 中英文接入文档，覆盖固定 Git 版本安装、Tokio 生命周期、有界队列与 Rust/JavaScript 互通示例。

- Document the public WuKongEasySDK C# NuGet 1.0.0 installation and its independent package verification in both languages. / 更新 C# WuKongEasySDK 中英文文档，提供 NuGet 1.0.0 正式包安装与独立发布验证记录。

- Align the Manager and internal transport documentation inventories with the startup TOML route and RPC 88, restoring documentation publication checks. / 补齐启动 TOML 接口与 RPC 88 的文档清单，恢复文档发布检查。

- Add bilingual C# WuKongEasySDK integration, console example, async lifecycle, and pinned-source installation guidance for the new `WuKongEasySDK-CSharp` repository. / 新增 C# WuKongEasySDK 中英文接入文档，覆盖固定源码安装、控制台示例、异步生命周期和验证边界。
- Add bilingual WuKongEasySDK-CPP documentation for pinned C++17 source, CMake integration, WS/WSS, messaging, thread cleanup, and real C++/JS interoperability evidence. / 新增 WuKongEasySDK-CPP 中英文文档，覆盖固定 C++17 源码、CMake、WS/WSS、消息收发、线程清理与真实 C++/JS 互通凭据。

- 中英文 Docker 部署文档补充阿里云镜像地址，说明中国大陆用户如何在 `docker run` 和 Docker Compose 中切换仓库，并保持镜像版本同步。

- Add a directly runnable, standard-library Go before-send Webhook example with allow/replace/reject rules, bilingual setup instructions, and real-process send/history validation. / 新增可直接运行的 Go 发送前 Webhook 示例，支持放行、改写及拒绝，并附中英文接入说明和真实进程验证。

- Add a reproducible local three-node Webhook acceptance guide covering Token authentication, failure policies, overload isolation, recovery, and observable results. / 新增本机三节点 Webhook 验收指南，覆盖 Token 鉴权、失败策略、过载隔离、恢复及观测结果。

- Document synchronous before-send Webhook configuration, request/response contracts, failure policies, business rejection codes, and cluster behavior in Chinese and English. / 补充同步发送前 Webhook 的中英文接入、配置及协议文档。

<!--
Use only the non-empty categories that apply: `⚠️ Breaking Changes /
破坏性变更`, `🚀 New Features / 新功能`, `🐛 Bug Fixes / 问题修复`,
`🔧 Improvements / 改进`, `⬆️ Upgrade Notes / 升级说明`,
`🔒 Security / 安全`, `📚 Documentation / 文档`, and
`⚠️ Known Issues / 已知问题`. Prefix the selected category with `### `.

Every category must contain at least one "- " list entry. Release headings use
the exact form: ## [v3.0.0-beta.5] - 2026-09-01
-->

## [v3.0.0-beta.9] - 2026-09-07

### 🐛 Bug Fixes / 问题修复

- 修复 Demo 打开尚无消息的单聊时历史同步和未读清零返回 400 的问题：单条及批量同步返回空消息数组，缺失会话的未读操作幂等成功，不创建成员关系；群成员校验、已移除成员限制和真实存储/路由故障仍保持有效。
- 未配置客户端对外地址时，默认公网 `/route` 和 `/route/batch` 会用请求主机名补全 Gateway 的通配监听地址，修复标准 Docker 部署中 Demo 连接 `ws://0.0.0.0:5200` 失败的问题；显式地址、Linux 回环监听、内网查询和指定节点路由保持原有行为。
- `/message/send` 现在会在 `from_uid` 与兼容别名 `sender_uid` 均为空时使用系统账号，并支持通过 `message.system_uid` / `WK_MESSAGE_SYSTEM_UID` 配置该账号（默认 `____system`），恢复 Demo 命令消息的旧版兼容行为。

### 🔧 Improvements / 改进

- 内嵌聊天 Demo 新增中英文界面，根据浏览器语言偏好自动选择，未匹配支持语言时默认使用英文；可通过 `?lang=en` 或 `?lang=zh` 分享固定语言的体验入口。
- 频道消息同步、旧会话同步与插件读取共用分页规则，继续保持各入口原有的可见范围、返回顺序和错误语义。

- Manager 消息诊断页现在会在集群节点未启用 diagnostics 时显示 TOML 与环境变量配置指引、标出受影响节点并禁用无效的追踪操作，不再直接暴露内部错误文本。
- Manager 节点列表现在显示每个节点当前运行的 WuKongIM 程序版本，便于识别滚动升级期间的版本差异。

### 📚 Documentation / 文档

- 补充原版 v2 数据迁入指定三节点 v3 测试目录的部署验收报告，记录旧环境备份、真实 SDK 缓存重置、插件回复、完整重启和监控检查。

- Document the legacy stream-parent audit and the explicit decision to omit stream messages while preserving continuous sequences. / 记录旧流主消息语义核对及本次排除流消息、保持连续序号的明确范围。
- 中英文 README 现以业务开发者的首次接入为主线，提供 Linux 软件包安装、systemd 启动、SSH 转发与双用户收发步骤，并提供 Docker 部署指南入口，更新 SDK 选型入口，明确业务后端和 Product HTTP 认证边界；英文版采用英文 Demo 操作说明与真实截图。

- 中英文文档补齐 Web 双用户接入闭环，统一教程文本消息与 Manager 访问方式，并提供可下载的监控告警、压测配置及结果解读。

- 文档站“资源”菜单的聊天演示与 Manager 演示入口已切换到新的 HTTPS 域名。
- Product HTTP API 参考现在统一完整合同与窄 Profile 的信任等级和示例，补齐响应字段说明、可执行条件 Schema、节点本地与分阶段写入语义，并明确 HTTP 200 后仍需检查的业务结果。
- Docker 部署文档补充配置文件权限要求，明确官方镜像的 `10001:10001` 非 root 身份、推荐的 `0640` 权限，以及仅 root 可读导致容器启动失败的诊断信息。
- 文档站的当前发布版本现在从根 Changelog 的最新版本标题构建期注入，并在不可变二进制发布成功后自动部署；后续发布无需再手工同步中英文 Linux、Docker 示例及其测试。

## [v3.0.0-beta.8] - 2026-09-04

### ⚠️ Breaking Changes / 破坏性变更

- Gateway 现在默认启用 CONNECT Token 鉴权，并按 UID 与设备类别精确校验 `/user/token` 持久化的设备凭据；升级前必须先为客户端准备 Token，或仅在受控兼容迁移期间设置 `gateway.token_auth_on=false`。

### 🐛 Bug Fixes / 问题修复

- 频道消息同步现在会在应用成员可见性下限时保留“最新一页”的零边界语义，消息超过单页时不再误返回最早一页。

### 📚 Documentation / 文档

- 项目根目录恢复 Apache License 2.0 正文，并将中英文 README 的许可证声明链接到仓库内文件。
- Product HTTP API 文档现已逐一对齐 41 个运行时路由的请求 DTO 与校验语义，为所有查询和 JSON 请求参数补充中英文解释，并修正空白字符串与 `null` 的兼容约束。
- 服务端部署与运维文档改为面向初学者的精简实操指南，快速开始统一使用 Linux 软件包与 systemd，并修复已移除页面的链接。
- 中英文 Linux 部署与配置参考现已将 `v3.0.0-beta.7` 作为签名 Preview 软件源版本，并以 `sudo wukongim init` 作为默认初始化入口，同时保留显式路径兼容命令；Docker 部署示例也同步固定到同一版本。

## [v3.0.0-beta.7] - 2026-09-03

### 🚀 New Features / 新功能

- 原生 Linux 安装新增 `sudo wukongim init` 快捷入口，默认安全生成 `/etc/wukongim/wukongim.toml`，同时保留原有显式路径命令用于兼容和自定义位置。
- 签名 Linux Preview 软件源新增 `wukongim-archive-keyring` 与 `wukongim-release` 引导包，首次配置后可直接通过 APT 或 DNF/YUM 安装和升级 WuKongIM，并由包管理器自动接收后续公开签名证书更新。

### 🐛 Bug Fixes / 问题修复

- 文档 CDN 现在仅对静态导出的页面 RSC `index.txt` 从缓存键删除 `_rsc`，并在构建期验证每个已发布路由都有独立静态载荷；章节跳转不再因一次性 RSC 查询值反复触发高延迟回源，同时保留图片及其他查询参数的缓存隔离。
- 文档 Pages 自定义域名迁移与回滚现在会先暂存已验证产物，在域名绑定变化后立即重新部署，并以绕过 CDN 的根路径、双语首页、深层页面及搜索真实 GET 作为内容就绪门禁；证书批准或 API `204` 不再被误当作站点可用。
- Manager 精确查询频道运行时元数据时，现在会按频道 Leader 路由最大消息序号读取；非 Slot 副本节点不再因本地缺少元数据而误报 404。
- 多副本频道 Leader 重启后，最近会话重试会在持久化提交 checkpoint 落后于本地日志时按当前元数据激活冷 runtime 并恢复 quorum 高水位，不再把仍存在的会话返回为空。
- 多副本频道的消息拉取现在会在持久化 checkpoint 落后时使用活动 Leader 已确认的提交高水位，发送成功后的首条消息可立即出现在频道与最近会话同步结果中。
- 文档 CDN 证书检查现在根据显式公网路由模式和多个公共解析器的直接 CNAME 答案决定是否验证阿里云边缘证书，不再将供应商 `DomainCnameStatus` 误当作公网切流证明。
- 文档 CDN 证书检查现在正确接受“已安装证书且暂无需续期”以及强制初始化时“尚未安装证书”的布尔结果，同时仍会拒绝缺失或类型错误的状态字段。
- 文档 CDN 证书轮换现在兼容阿里云已启用的手动上传证书省略 `Status` 字段的响应，同时仍会拒绝免费或未知类型的空状态以及尚未生效的证书状态。
- 文档 CDN 的 ACME 账户初始化现在使用固定生产端点和已审阅条款的账户专用流程，不再因合法邮箱或 Let's Encrypt 省略可选联系人字段而失败，也不会在初始化账户时误发起证书申请。
- WKProto 编解码器现在会安全处理空输入并拒绝未知帧类型编码，避免畸形输入触发越界崩溃或静默产出空报文。
- 插件热重载监视器现在在启动后立即停止时保持完成信号的稳定引用，避免并发清理将其置空后引发 `close of nil channel` 崩溃。
- Issue Agent 验证器现在会在判定工作目录越界前规范化 checkout 根路径，避免 macOS 上 `/var` 与 `/private/var` 别名导致合法子目录被误拒。
- JSON-RPC 解码器现在会将未知通知方法统一归类为 `ErrUnknownMethod`，与未知请求的错误分类保持一致，便于调用方稳定识别协议错误。
- JSON-RPC subscribe/unsubscribe 请求现在会在协议适配层转换为带正确 action 的 `SUB` 帧，并将可用的 `SUBACK` 关联到原请求；当前 Product Gateway 仍未发布 `SUB` 入站能力。
- 权限元数据批量读取现在会在进入 Slot 代理前拒绝未知读取类型，并保持其余合法结果的原始对齐，避免无效类型被下游结果覆盖或污染整批授权证据。
- Controller Slot 副本迁移与 Leader 转移在运行时未启动时现在统一 fail closed 为 `ErrNotStarted`，不再根据空状态返回误导性的业务校验错误。
- Slot FSM 现在会为确定性的过期元数据提案持久化已应用水位，节点重启后不再重复回放已经判定为无操作的 Raft 日志。
- 元数据存储关闭后清理终态频道迁移任务现在返回关闭错误，不再因访问已释放的底层数据库而触发空指针崩溃。
- 消息恢复后缀替换现在会在写入前校验保留边界的 Proposal 与 Entry 身份一致性，检测到损坏时拒绝替换并保留原有后缀。
- 元数据备份与恢复现在拒绝夹带运行时或迁移状态、跨注册 span 乱序及重复键的快照，并在完整性预检失败时保留目标端原有数据。
- 完整备份发布现在会在写入任何仓库对象前校验全部 256 个 Hash Slot 的完成进度，避免不完整任务提前绑定空仓库或留下发布副作用。
- Controller Raft 启动时若物化状态文件丢失且无可用快照，现在会从保留 WAL 重建；若日志已压缩且快照数据缺失则拒绝启动，避免以空状态继续运行。
- 集群节点停止时现在会撤销路由、Slot 与频道就绪状态，并阻止在途控制快照在停止后重新发布就绪，避免停机窗口暴露错误健康状态。
- 应用启动失败回滚现在会先关闭已开放的 Prometheus、Manager 与 API 入口，再停止备份调度运行时，避免回滚窗口继续接受新的管理请求。
- 阿里云 Lease 盘点、主机创建与身份移除现在会拒绝子资源角色冲突、跨实例磁盘响应及无法由 SDK 错误码证明已删除的身份资源。
- 阿里云仿真账户 Bootstrap 现在会安全处理官方 SDK 错误响应，并仅依据结构化错误码判断资源不存在，避免错误路径崩溃或把普通服务与传输故障误判为已删除。
- 阿里云只读权限探针现在兼容官方 SDK 的两种结构化 403 错误类型，合法 RAM 拒绝不再被误判为探针失败。
- 消息备份流回放现在会拒绝 `log_start_offset` 超过提交高水位的非法 checkpoint，避免校验和合法但语义损坏的快照进入恢复流程。
- 云部署离线文件适配器现在会拒绝负数读取与清单上限，并正确处理最大整数读取边界，避免非法参数触发 panic 或把已有文件静默读成空内容。
- Slot 代理现在会沿包装错误链识别“Slot 不存在”，避免上游附加上下文后被误分类为“暂无 Leader”并返回错误的 RPC 路由状态。
- WKDB bundle 导出现在会拒绝无法表示为 `int64` 的无符号 inspect 字段，并保留非法频道目录状态的 `ErrValidation` 分类，避免损坏或类型异常的数据被静默回绕或失去可识别的验证错误。
- Cloud View 现在会按原始文件大小严格拒绝超过 256 KiB 的配置和超过 64 KiB 的运行状态，即使超量部分仅为尾随空白，也无法再绕过文件上限。
- Cloud Simulation 现在会在创建任何付费资源前校验完整的 Run Locator 参数，并按原始输入大小拒绝超过 64/128 KiB 的请求与阿里云配置，避免无效命令留下资源或通过尾随空白绕过上限。
- Cloud Host 在线与离线安装现在都会在执行任何主机副作用前拒绝无效的远程根目录前缀，避免参数错误导致部分安装状态残留。
- Cloud Bundle 现在会按完整输入大小拒绝超过 128 KiB 的部署 spec，合法 JSON 后追加尾随空白也无法再绕过上限。
- Gateway 会话的 `LoadOrStoreValue` 现在保留已存储的 `nil`，并在并发初始化保留热键时只允许一个调用方取得写入权，避免会话状态被后续竞争者覆盖。
- Cloud Analysis Bridge 现在会拒绝固定 PEM 证书前的非空白数据，避免额外内容被 PEM 解析器静默忽略。
- Review Agent GitHub 适配器现在保留取消与超时错误身份，并严格限制写操作响应体大小，避免上层误判重试语义或读取过量响应数据。
- Cloud Analysis 诊断结果现在会拒绝 NaN 和无穷大置信度，确保分类一直满足 `[0,1]` 约束。
- `wkcli bench` 现在会拒绝无法安全表示的超大 payload 尺寸，并将帮助与错误文本写入命令注入的对应输出流。
- Raft 日志现在会将 `leader lost` 归类为 `leader_change` 事件，避免 Leader 丢失信号被误计入普通日志。

### 🔧 Improvements / 改进

- 文档静态构建现在生成并校验固定域名、排序唯一且有数量上限的 RSC `index.txt` URL 清单，为后续精确刷新设计提供可审计输入；当前发布流程仍只刷新原有四个 URL，不新增预热、权限或 TTL 变更。
- 原生 Linux 包 CI 现在会在 Ubuntu 24.04、Debian 12、Rocky Linux 9 与 AlmaLinux 9 的真实 systemd 环境中验证配置初始化、健康检查、显式启停/重启、活动卸载、状态保留及重装不自动激活。
- 文档发布新增默认关闭的阿里云 CDN 定点刷新与 Let's Encrypt DNS-01 边缘证书轮换支持；两条路径使用独立的 GitHub OIDC 角色，不在仓库保存长期阿里云凭据，且在完成外部配置和切流前不会改变现有 GitHub Pages 服务。
- Chat Lifecycle 正式演练启动器、正式收尾器和通用 Cloud Lease 回收扫描现在仅在存在 transition、handoff、付费资源生产者或云端库存期间启用；取得完整空闲与零库存证明后会自动停用，并在下一次 transition、停止请求、精确清理或付费 Acquire 前安全恢复；完整 Artifact 盘点会重试短暂的 GitHub API 分页错误。

### 🔒 Security / 安全

- 二进制发布的手动恢复现在必须从目标版本的精确 tag ref 启动，并同时绑定事件提交与 Workflow 提交；从 `main` 为其他 tag 生成无法被软件源信任的 provenance 会在构建前失败。

### 📚 Documentation / 文档

- Linux 服务端部署文档将软件源安装收敛为统一的 `curl -fsSL https://packages.githubim.com/repo | sudo sh` 添加源入口，再显式更新索引并按包名安装；首次添加后不再手工下载特定版本的 WuKongIM deb/rpm。
- Linux 软件源引导脚本明确只添加签名软件源，不会更新索引、安装 WuKongIM 或启动服务；文档继续保留首次 HTTPS 信任边界、底层 APT/RPM 引导包和固定主密钥指纹说明。
- Linux 服务端部署文档现提供 `v3.0.0-beta.6` 签名 Preview 软件源的 APT 与 DNF/YUM 安装流程，并在写入专用 keyring 前固定核对仓库主密钥指纹。
- 中英文 v3 文档站现由仓库内 GitHub Pages 工作流执行完整静态验收后发布到 `docs.githubim.com`，发布产物与通过验收的 `docs-site/out` 保持一致。
- WuKongEasySDK 中英文文档现固定 Web `2.0.4`、Android `1.0.5`、iOS `1.1.1` 与 Flutter `1.1.0` 正式包，并补充四端 example 与正式包的独立验收回执及可复现流程。
- Docker 服务端部署现在提供精简的 `docker run` 与 Docker Compose 两种流程，共用最小 `wukongim.toml`、持久数据卷和完整配置参考；中英文教程删除远程一键安装脚本及其自动版本解析说明，保持两步完成启动和就绪验证。
- 服务端配置文档新增独立的中英文常用配置页，以表格解释最常用的 10 个配置项；配置参考改写为可搜索的逐字段手册，为全部公开 TOML 与 `WK_*` 配置补充用途，并标明关键默认值、`0` 值、互斥、敏感和迁移说明。
- 文档站资源菜单移除官网链接，并使用聊天演示与 Manager 演示当前可用的 HTTP 地址。
- 中英文公共文档新增可访问的 Mermaid 架构与流程图，精简产品、指南和部署导航，并将已撤下的 Kubernetes 页面重定向到受支持的部署入口。

## [v3.0.0-beta.6] - 2026-09-01

### 🐛 Bug Fixes / 问题修复

- 服务端二进制现在内置 IANA 时区数据库，官方最小 Docker 运行时可在 Manager 中保存 `Asia/Shanghai` 等非 UTC 备份计划，不再因运行镜像缺少 `zoneinfo` 返回无效请求。
- 二进制发布恢复流程不再使用 Actions `GITHUB_TOKEN` 无权访问的仓库管理接口，并可从精确工作流提交取得旧标签缺失的 Release Notes 解析器；不可变 Release 设置改由管理员在发布前外部核验，流程仍在发布后强制验证 Release 已封存为不可变。

### 🔧 Improvements / 改进

- GitHub Release 正文现由人工维护的 Changelog 生成，并在二进制文件与三个 Docker 镜像仓库的版本身份、摘要和平台验证完成后再公开发布。

### 📚 Documentation / 文档

- Docker 服务端部署文档已切换到三仓库同摘要的 `v3.0.0-beta.5` 非 root 镜像，并同步更新预发布风险说明。

## [v3.0.0-beta.5] - 2026-09-01

### 🚀 New Features / 新功能

- GitHub Release 新增未签名的 Linux amd64 DEB/RPM 安装包，并与四个平台的压缩包共用校验和与构建来源证明；软件源发布仍保持关闭。

### 🔧 Improvements / 改进

- Chat Lifecycle 演练收尾定时器现在仅在付费演练或待清理 handoff 存在期间启用，取得全局空闲与零库存证明后自动停用，避免仓库空闲时持续产生 GitHub Actions 运行。
- Chat Lifecycle handoff 发现现在可安全穷尽最多 20,000 个保留 Artifact，仓库中超过 5,000 个无关 Artifact 时不再阻塞空闲定时器停用。
- 官方 Docker 镜像新增 `/readyz` 健康检查和 `SIGTERM` 优雅停止契约，并显著缩小 Docker 构建上下文。

### ⬆️ Upgrade Notes / 升级说明

- 官方 Docker 镜像默认改为 UID/GID `10001:10001` 非 root 用户；命名卷可直接使用，自定义宿主机绑定目录需在升级前授予该 UID/GID 写权限。

### 🔒 Security / 安全

- Docker 运行时升级并固定到受支持的 Alpine 3.24.1 摘要，构建基础镜像同步固定摘要，镜像内 Go 安全相关依赖完成升级。
- Docker 发布流程现在会分别扫描 amd64 和 arm64 候选镜像；发现 Critical 或 High 漏洞时阻止发布，恢复发布也会重新扫描现有规范摘要。

### 📚 Documentation / 文档

- 中英文 Docker 服务端部署文档改为 Compose 优先的可验证单节点集群流程，补充固定镜像、随机凭据、端口保护、持久化、健康检查、日常运维和 `docker run` 备用路径。
