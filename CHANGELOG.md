# Changelog

WuKongIM release notes are maintained here. User-visible pull requests add
their entries under `Unreleased`; before a tag is created, release maintainers
move those entries into a version section named for that exact tag.

## [Unreleased]

### 🚀 New Features / 新功能

- Add full 8-language internationalization (`en`, `zh-CN`, `zh-TW`, `ja`, `ko`, `es`, `pt-BR`, `ru`) to the Manager Operations Console (`web/` and embedded `internal/access/manager/webui/dist/`): converts all 2,622 ICU message keys into lazily fetched immutable static JSON assets (`assets/<locale>-<hash>.json`) keeping the JS bundle under budget (56 chunks / 1.33 MB, zero locale inlining into the login entry), adds native-label dropdown `LocaleSwitcher` with URL `?lang=` (persisted to `localStorage`) > `localStorage` > `navigator.languages` > `en` resolution and `document.documentElement.lang` synchronization, adds authentic Traditional Chinese (`zh-TW`) node-config terminology in `web/src/lib/node-config-i18n.ts`, and fixes responsive grid/input overflow and contrast edge cases across Workqueues, Messages, Conversations, Nodes, and 404 pages verified by live Playwright inspection. / 为 Manager 运维主控台（`web/` 及内嵌产物 `internal/access/manager/webui/dist/`）新增完整的 8 语言国际化支持（`en`、`zh-CN`、`zh-TW`、`ja`、`ko`、`es`、`pt-BR`、`ru`）：将全部 2,622 条 ICU 文案拆分为按需加载的不可变静态 JSON 资源（`assets/<locale>-<hash>.json`），在不增大登录首包且维持 JS 产物体积预算（56 个分片 / 1.33 MB）的前提下支持全部 8 种语言；升级 `LocaleSwitcher` 为原生语言名下拉选择器，支持 `?lang=`（持久化至 `localStorage`）> `localStorage` > `navigator.languages` > `en` 解析并同步 `document.documentElement.lang`；为 `web/src/lib/node-config-i18n.ts` 补齐地道繁体中文（`zh-TW`）节点配置词典；并结合实时 Playwright 全页视觉巡检修复了工作队列、消息检索、最近会话、节点操作栏与 404 页的多语言排版及对比度细节。

- Add full 8-language internationalization (`en`, `zh-CN`, `zh-TW`, `ja`, `ko`, `es`, `pt-BR`, `ru`) across the Demo catalog (`demo/home/`) and all 15 embedded Demos (`chatdemo`, `streamdemo`, `supportdemo`, `agentdemo`, `mqttdemo`, `livedemo`, `swarmdemo`, `multidevicedemo`, `webhookdemo`, `collabdemo`, `groupguarddemo`, `cmddemo`, `whiteboarddemo`, `calldemo`, `tracedemo`) plus their loopback business backends and embedded `internal/access/api/demoui/*dist` bundles: introduces a shared locale module (`demo/shared/i18n.ts`) with URL `?lang=` > `localStorage` (`wk-demo-lang`) > `navigator.languages` > `en` resolution (preserving `?lang=zh` and regional aliases), topbar language switchers with reactive in-place UI re-rendering, `X-WK-Demo-Lang` / `Accept-Language` backend localization (simulated AI replies, built-in knowledge docs, moderation rules, notices, and errors), and overflow-safe responsive styling verified across desktop and mobile viewports. / 为 Demo 首页（`demo/home/`）及全部 15 个内嵌 Demo（含各自演示后端与 `internal/access/api/demoui/*dist` 嵌入式前端产物）新增完整的 8 语言国际化支持（`en`、`zh-CN`、`zh-TW`、`ja`、`ko`、`es`、`pt-BR`、`ru`）：新增共享多语言模块（`demo/shared/i18n.ts`），按 `?lang=` > 本地记忆（`wk-demo-lang`）> 浏览器语言偏好 > `en` 回退解析（兼容 `?lang=zh` 及地区别名），在全部 16 个界面顶部集成语言切换器并支持不断连原地无刷新切换，通过 `X-WK-Demo-Lang` 与 `Accept-Language` 联动后端模拟回复、内置知识库、风控规则、公告与错误提示多语言化，并完成桌面端与移动端防溢出响应式布局巡检。

- Add three interactive demos to expand the embedded catalog to 15 scenarios (`node demo/start.mjs`, `demo/home/`, `demo/deployment.mjs`, and `internal/access/api/demoui/`): **Realtime Collaborative Whiteboard Demo** (`/whiteboarddemo/`, `demo/whiteboarddemo/`) demonstrating dual-layer real-time collaboration with `no_persist=1` transient cursor/preview frames (zero Pebble rows) plus `message_seq`-ordered durable vector strokes, offline reconnect catch-up, and full reload replay via `/channel/messagesync`; **Audio/Video Call Signaling Demo** (`/calldemo/`, `demo/calldemo/`) demonstrating production 1-on-1 call signaling with `/user/onlinestatus` probing, simultaneous Phone (`device_flag=0`) + PC (`device_flag=2`) ringing via `no_persist=1`, instant cross-device stop-ring via `sync_once=1` CMD (`/message/cmd/bind`), and durable `channel_type=1` call record cards; and **Message Trace X-Ray Demo** (`/tracedemo/`, `demo/tracedemo/`) demonstrating 32-hex `X-WK-Trace-ID` injection, microsecond kernel flame timelines from loopback `/debug/diagnostics/trace/:trace_id` & `/debug/diagnostics/message`, live Raft Slot `commit_index` progression from `/debug/cluster`, pre-storage denylist rejection proof (`ReasonInBlacklist=4`), and live `/top/v1/snapshot` telemetry (with `/debug/` and `/top/` blocked on the public deployment frontdoor). / 新增三项交互式演示并将内嵌 Demo 目录扩展至 15 个场景（`node demo/start.mjs`、`demo/home/`、`demo/deployment.mjs` 及 `internal/access/api/demoui/`）：**多人实时协同画板 Demo**（`/whiteboarddemo/`、`demo/whiteboarddemo/`），演示高频光标与笔迹预览走 `no_persist=1` 零落盘通道、矢量落笔按 `message_seq` 严格定序持久化、断网重连增量补帧与刷新 100% 还原；**音视频呼叫信令台 Demo**（`/calldemo/`、`demo/calldemo/`），演示 `/user/onlinestatus` 实时在线探测、手机（`device_flag=0`）与电脑（`device_flag=2`）双端同振、`sync_once=1` CMD 跨端秒级止振（零聊天列表污染）以及单聊持久通话记录卡片；以及 **消息全链路 X 光透视台 Demo**（`/tracedemo/`、`demo/tracedemo/`），演示注入 32 位十六进制 `X-WK-Trace-ID` 并通过回环 `/debug/diagnostics/trace/:trace_id`、`/debug/diagnostics/message`、`/debug/cluster` 与 `/top/v1/snapshot` 可视化微秒级内核落盘阶段、实时高亮递进的逻辑 Raft Slot、证明黑名单前置拦截零存储开销（`ReasonInBlacklist=4`），公网部署前门自动阻断 `/debug/` 与 `/top/` 外部访问。

- Add three interactive demos to expand the embedded catalog to 12 scenarios (`node demo/start.mjs`, `demo/home/`, `demo/deployment.mjs`, and `internal/access/api/demoui/`): **Team Collab & Message Evolution Demo** (`/collabdemo/`, `demo/collabdemo/`) demonstrating optimistic-lock `/message/update` (`409 version_conflict` protection) and `/channel/messageupdates` cursor delta sync, derived `t1/2/...` Threads + `/channel/thread/summaries`, and live WebSocket Event Lane snapshots (`reactions`/`approval`) with offline recovery; **Group Governance & Privacy Floor Demo** (`/groupguarddemo/`, `demo/groupguarddemo/`) demonstrating `JoinSeq` pre-join history isolation, `DeletedToSeq` non-resurrecting history clearing (`/conversations/delete`), announcement whitelist mode (`ReasonNotInWhitelist=13`), `Channel Send Ban` (`ReasonSendBan=25`), denylist (`ReasonInBlacklist=4`), channel ban (`ReasonBan=19`), and member removal (`ReasonSubscriberNotExist=3`); and **SyncOnce CMD & Silent Push Demo** (`/cmddemo/`, `demo/cmddemo/`) demonstrating System UID registration, `/message/cmd/bind`, reliable `sync_once=1` offline queueing + ordered `/message/sync` replay + `/message/syncack` cursor draining with zero `/conversation/list` or unread pollution alongside `no_persist=1` transient and ordinary chat contrasts. / 新增三项交互式演示并将内嵌 Demo 目录扩展至 12 个场景（`node demo/start.mjs`、`demo/home/`、`demo/deployment.mjs` 及 `internal/access/api/demoui/`）：**团队协同与消息演化 Demo**（`/collabdemo/`、`demo/collabdemo/`），实测乐观锁 `/message/update`（`409 version_conflict` 防覆盖）与 `/channel/messageupdates` 游标增量同步、原生派生 `t1/2/...` 话题讨论串及 `/channel/thread/summaries` 汇总，以及实时 WebSocket 消息事件轨表态/审批状态与离线恢复；**群治理与隐私边界 Demo**（`/groupguarddemo/`、`demo/groupguarddemo/`），实测 `JoinSeq` 新成员入群历史隔离、`DeletedToSeq` 清空记录不复活（`/conversations/delete`）、公告模式白名单（`ReasonNotInWhitelist=13`）、全群禁言（`ReasonSendBan=25`）、群黑名单（`ReasonInBlacklist=4`）、封禁（`ReasonBan=19`）与移出群聊（`ReasonSubscriberNotExist=3`）；以及 **业务指令与静默同步 Demo**（`/cmddemo/`、`demo/cmddemo/`），实测 System UID 注册、`/message/cmd/bind`、`sync_once=1` 可靠离线排队 + `/message/sync` 按序回放 + `/message/syncack` 游标清空，并与 `no_persist=1` 瞬时信号及普通聊天消息同屏对比验证零会话列表与未读红点污染。

- Add two interactive demos to the embedded 9-Demo catalog (`node demo/start.mjs`, `demo/home/`, `demo/deployment.mjs`, and `internal/access/api/demoui/`): **Multi-Device Sync & Kick Demo** (`/multidevicedemo/`, `demo/multidevicedemo/`) showcasing cross-platform coexistence (`APP`/`PC`/`WEB`), Slave multi-tab coexistence, immediate Master-vs-Master `presence_conflict` kick (`DISCONNECT reasonCode=12`), three-tier `POST /user/device_quit` (`session_id` kick preserving token, `device_id` tombstone revocation + reissue, and `device_flag=-1` full logout), automatic offline-to-online history catch-up (`/channel/messagesync`), cross-device unread clearing (`/conversations/clearUnread`), and global `User Send Ban` (`ReasonSendBan=25`); and **Webhook Moderation & Offline Push Demo** (`/webhookdemo/`, `demo/webhookdemo/`) showcasing real HMAC-SHA256-verified `msg.before_send` allow/redaction-rewrite/custom-reason-code rejection (`128–255`), `msg.notify`, `msg.offline` idempotent Outbox mock push + automatic reconnect history sync, and structured `user.session.status` callbacks with loopback-only frontdoor isolation. / 新增两项交互式演示并完整接入 9 合 1 Demo 目录（`node demo/start.mjs`、`demo/home/`、`demo/deployment.mjs` 及 `internal/access/api/demoui/`）：**多端同步与互踢 Demo**（`/multidevicedemo/`、`demo/multidevicedemo/`），直观体验 `APP`/`PC`/`WEB` 跨平台共存、WEB Slave 多标签共存、同类 Master 即时顶号互踢（`DISCONNECT reasonCode=12 presence_conflict`）、三级 `POST /user/device_quit`（按 `session_id` 仅踢会话保留凭据、按 `device_id` 吊销单设备并重签恢复、按 `device_flag=-1` 全端强退）、设备离线再上线自动拉取历史消息（`/channel/messagesync`）、跨端未读清零（`/conversations/clearUnread`）及全局用户禁言（`ReasonSendBan=25`）；以及 **内容审核与离线推送 Demo**（`/webhookdemo/`、`demo/webhookdemo/`），实测带 HMAC-SHA256 验签的 `msg.before_send` 放行/脱敏改写/自定义业务码（`128–255`）拦截、`msg.notify`、`msg.offline` 幂等 Outbox 模拟推送与离线重连自动历史补齐，以及结构化 `user.session.status` 上下线事件（公网部署前门自动阻断内部回调入口）。

### 🔧 Improvements / 改进

- Unify sharded `MessageDB` WAL `F_FULLFSYNC` waves, right-size isolated background replication scratch pools, and eliminate unchanged `presenceRecoveryCollector` scrape allocations (`pkg/db/internal/commit`, `pkg/db/internal/engine`, `pkg/db/message`, `pkg/channel/replication`, `pkg/cluster/channels`, `pkg/channel/store`, and `pkg/metrics`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: wake waiting sibling shards in `shardCommitGate` on every completed physical commit without chain-locking behind overlapping flushes, scale the in-flight coalesce ceiling adaptively (`12..48 ms`) from observed commit duration so `12+ ms` WAL `F_FULLFSYNC` calls do not split cohorts prematurely, and pair a `1 ms` post-sync `WALMinSyncInterval` on durable `MessageDB` engines with an `850 µs` post-sync join window (clamping wider `FlushWindow` timers right after a completed sync) so returning shards build and enter the same upcoming OS WAL `fsync` wave together; raise isolated background trailing scratch freelist caps from `4` to `16` across all six replication/store layers and align non-nil `DecodeExchangeBatchResultInto`/`DecodeExchangeBatchResultCompactInto` growth to power-of-2 capacities; and cache immutable `ConstMetric` instances on `presenceRecoveryCollector` across unchanged snapshots while storing pointer-backed `runtimePressureQueueSeries` entries in the copy-on-write scrape slice. / 统一多分片 `MessageDB` WAL `F_FULLFSYNC` 提交波次、扩容隔离的复制后台追赶草稿池并消除未变更 `presenceRecoveryCollector` 抓取分配（覆盖 `pkg/db/internal/commit`、`pkg/db/internal/engine`、`pkg/db/message`、`pkg/channel/replication`、`pkg/cluster/channels`、`pkg/channel/store` 与 `pkg/metrics`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：在 `shardCommitGate` 中每次物理提交完成即唤醒等待分片以避免跨批次链锁，按实测物理提交耗时自适应扩展在途合并上限（`12..48 ms`）防止 `12+ ms` 的 `F_FULLFSYNC` 提前截断分片批次，并将持久化 `MessageDB` 引擎的同步后 `WALMinSyncInterval` 扩展至 `1 ms` 配合 `850 µs` 同步后合流窗口（同步刚完成时自动钳制更宽的 `FlushWindow`），使刚完成提交的分片在收集与构建后并入同一轮操作系统 WAL `fsync`；将六层复制与存储后台追赶草稿独立空闲链表上限由 `4` 提升至 `16`，并将 `DecodeExchangeBatchResultInto`/`DecodeExchangeBatchResultCompactInto` 非空目标切片扩容对齐至 2 的幂次；同时在 `presenceRecoveryCollector` 按快照相等性缓存不可变指标实例（未变更抓取严格零分配），并在 `RuntimePressureMetrics` 写时复制抓取快照中改为保存指标序列指针。

- Cut sharded `MessageDB` WAL `F_FULLFSYNC` contention and queue latency, `/metrics` Raft WAL histogram scrape allocations, Controller preferred-leader generation churn, presence DeviceID intern collisions, single-item delivery batch scratch copies, and idle Multi-Raft pipeline goroutines (`pkg/db/internal/commit`, `pkg/db/internal/engine`, `pkg/db/message`, `pkg/raftlog`, `pkg/cluster`, `internal/access/node`, and `pkg/slot/multiraft`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: coalesce incoming requests across multi-shard `commit.Coordinator` loops up to 12 ms while a sibling shard's physical commit is in flight (waking immediately on completion while preserving the 0 µs idle fast path and early batch-limit flushes) paired with a 500 µs post-sync `WALMinSyncInterval` on durable `MessageDB` engines so woken shards share the next single OS WAL `fsync`; cache `raftlog.DB.MetricsSnapshot` WAL `fsync` histogram summaries across unchanged `syncEpoch`/WAL counters; implement `context.Context` directly on `preferredLeaderIntentGeneration` with lazy `Done()` channel creation and immutable `SlotAssignment` slice sharing across unchanged Controller snapshots; upgrade `presenceDeviceInternTable` to a 32,768-slot 4-way set-associative cache with Murmur3 64-bit finalization and materialize single-uninterned-span `WKVB1` `ClientMsgNo` strings directly without an intermediate `scratch.arena` copy; and scale `multiraft` scheduler, `storagePipeline`, and `applyPipeline` workers dynamically on demand up to `Workers`. / 大幅降低多分片 `MessageDB` WAL `F_FULLFSYNC` 争用与排队延迟、`/metrics` Raft WAL 直方图抓取分配、Controller 首选 Leader 世代刷新分配、Presence `DeviceID` 驻留冲突、单消息投递批草稿双拷贝及 Multi-Raft 空闲流水线常驻协程（覆盖 `pkg/db/internal/commit`、`pkg/db/internal/engine`、`pkg/db/message`、`pkg/raftlog`、`pkg/cluster`、`internal/access/node` 与 `pkg/slot/multiraft`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：在多分片 `commit.Coordinator` 中当相邻分片物理提交在途时持续合并新到达请求（上限 12 ms、在途提交完成即刻唤醒，同时保留空闲 0 µs 快路径与批上限提前刷新），并为持久化 `MessageDB` 引擎启用 500 µs 同步后 `WALMinSyncInterval`，使同时唤醒的多个分片合并进下一次操作系统 WAL `fsync`；按 `syncEpoch` 与 WAL 计数器在 `raftlog.DB.MetricsSnapshot` 缓存未变更的 WAL `fsync` 直方图摘要；在 `preferredLeaderIntentGeneration` 直接实现延迟创建 `Done()` 通道的 `context.Context` 并在 Slot 拓扑未变时跨快照共享不可变 `SlotAssignment` 切片；将 `presenceDeviceInternTable` 升级为带 Murmur3 64 位雪崩终结器的 32,768 槽 4 路组相联无锁缓存，并在单消息 `WKVB1` 热路径直接生成唯一未驻留 `ClientMsgNo` 免除 `scratch.arena` 中转拷贝；同时将 `multiraft` 调度、`storagePipeline` 与 `applyPipeline` 工作协程改为按需动态扩容至 `Workers` 上限。

- Cut steady-state send-permission cohort/RPC scratch live heap, Raft debug logger allocations, quorum retained-command SwissTable tombstone rehashing, unchanged Goroutine Prometheus scrape slabs, and idle `ants` ticker goroutines (`pkg/wklog`, `pkg/slot/proxy`, `pkg/channel/replication`, `pkg/goroutine`, and `pkg/workqueue`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: short-circuit disabled `RaftLogger.Debug`/`Debugf` and demoted debug-level Raft messages before argument formatting or `Field` slice construction and pre-bind closed `raftEvent` `Field` values; replace the ~450 B/item callback-mode `sc.results` buffer in `readSendPermissionMetadataProgressInto` with a 16 B/item `sc.errs` buffer, align `readSendPermissionSlotInto` scratch/fact/result growth and `decodeSendPermissionReplyBinaryInto` `valuesBuf` growth to power-of-2 capacities (rebinding prior group slices on growth and raising freelist slots to 64), and right-size `sendPermCohortRunScratch.indexes` to `inputCap` on borrow; replace `quorumChannel.retainedIndex` (`map[CommandID]int`) with a compact tombstone-free open-addressed `[]int32` slot table (`512 B` `noscan` for 64 retained commands) with `4 -> 16 -> 64` stepped `retainedRing` growth and borrow `&items[i].replicate` directly in `peerBatcher.exchangeIntoScratch` on non-retaining links; cache immutable copy-on-change `*goroutineFrozenCounter`/`*goroutineFrozenGauge` metrics in `goroutine.Registry` and `CollectorWithConstLabels` (`0 allocs/op` on unchanged scrapes); and defer inner `ants` executor construction in `workqueue.BoundedPool` and `BoundedBatchPool` until first admission so unused pools spawn 0 `ants` `ticktock` goroutines. / 进一步削减发送权限批处理与 RPC 草稿常驻堆、Raft 调试日志分配、法定人数幂等环 SwissTable 墓碑重哈希、未变更协程 Prometheus 抓取切片分配及闲置 `ants` 定时协程（覆盖 `pkg/wklog`、`pkg/slot/proxy`、`pkg/channel/replication`、`pkg/goroutine` 与 `pkg/workqueue`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：在禁用 Debug 时提前短路 `RaftLogger.Debug`/`Debugf` 与降级至 Debug 的 Raft 日志，避免格式化与 `Field` 切片装箱并预绑定固定 `raftEvent` 字段；在 `readSendPermissionMetadataProgressInto` 回调模式下以 16 B/项的 `sc.errs` 替代约 450 B/项的 `sc.results` 缓冲，将 `readSendPermissionSlotInto` 各草稿/快照结果与 `decodeSendPermissionReplyBinaryInto` 的 `valuesBuf` 统一对齐至 2 幂次预扩容（扩容时重绑前序分组切片并将空闲链表上限提升至 64），按 `inputCap` 直接初始化 `sendPermCohortRunScratch.indexes`；将 `quorumChannel.retainedIndex` 由 Go `map` 替换为无墓碑开放寻址 `[]int32` 槽位表（64 条窗口仅 `512 B` `noscan`、稳态轮转严格零分配）配以 `4 -> 16 -> 64` 阶梯扩容，并在非驻留传输上直接借用 `&items[i].replicate` 免除 `replicateCopies` 重复拷贝；在 `goroutine.Registry` 与 `CollectorWithConstLabels` 中按变更拷贝缓存不可变指标实例（未变更抓取严格零分配）；同时将 `workqueue.BoundedPool` 与 `BoundedBatchPool` 内部 `ants` 执行器推迟至首次入队时创建，使未使用池不再拉起常驻 `ticktock` 后台协程。

- Cut steady-state `MetaDB` batch/staging heap churn, unused `Route.Peers` slice clones, quorum replication scratch reallocation ladders, and remaining permanent idle worker goroutines (`pkg/db/meta`, `pkg/cluster`, `pkg/cluster/routing`, `pkg/cluster/channels`, `internal/infra/cluster`, `pkg/channel/replication`, `pkg/channel/store`, and `internal/runtime/pluginhook`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: move inline `Batch` operation/slot arrays and rare staging overlay maps into pooled `metaBatchBufs` (shrinking unpooled `*Batch` from the 640 B to the 192 B size class while preserving post-`Close()` `ErrClosed` fencing), stage index-free `Table.StageUpsert` writes (including `deviceTable`) directly into a pooled raw key/value slab with zero closure or `KeyParts` allocations and skip redundant disk point-reads and `tableRows` map allocation when no later operation reads `tableRows`, and skip `context.WithoutCancel` boxing in `Batch.Commit` when `ctx.Done() == nil`; add zero-alloc single-key `Node.RouteAuthority` (used by `PresenceAuthorityClient.ResolveRouteTarget`) and peerless `Router.RouteKeyWithoutPeers`/`RouteKeysWithoutPeers` (used by `SlotMetaSource` runtime-meta creation batches when `Route.Peers` is unused); replace `runtimeLocalDurability`'s 64-cap `sync.Pool` with an instance-scoped 256-cap GC-surviving scratch freelist, raise replication/store scratch floor capacities to skip tiny `2 -> 4 -> 8 -> 16` ladders, and spawn `runtimeRepairOwner` workers lazily on demand; and allocate `pluginhook.Worker` event channels lazily while scaling `TaskPluginHookWorker` goroutines on demand (`17 -> 0` idle goroutines when no plugin hooks run). / 进一步降低 `MetaDB` 写批与暂存堆分配、冗余 `Route.Peers` 切片拷贝、法定人数复制多层草稿扩容阶梯及残余常驻闲置协程（覆盖 `pkg/db/meta`、`pkg/cluster`、`pkg/cluster/routing`、`pkg/cluster/channels`、`internal/infra/cluster`、`pkg/channel/replication`、`pkg/channel/store` 与 `internal/runtime/pluginhook`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：将 `Batch` 内联操作/槽位数组与低频暂存映射迁入已池化的 `metaBatchBufs`（使非池化 `*Batch` 由 640 B 降至 192 B 分配规格并完整保留 `Close()` 安全栅栏），将无二级索引表的 `Table.StageUpsert`（含 `deviceTable`）直接编码至池化键值连续区以消除闭包与 `KeyParts` 堆分配并在无后续 `tableRows` 读取时跳过冗余磁盘点读与映射分配，在 `ctx.Done() == nil` 时跳过 `Batch.Commit` 的 `context.WithoutCancel` 装箱分配；新增零分配单键 `Node.RouteAuthority`（供 `PresenceAuthorityClient.ResolveRouteTarget` 调用）及免拷贝 `Peers` 的 `Router.RouteKeyWithoutPeers`/`RouteKeysWithoutPeers`（供 `SlotMetaSource` 批量创建运行时元数据复用）；将 `runtimeLocalDurability` 的 64 上限 `sync.Pool` 升级为 256 上限实例级抗 GC 空闲链表、提高复制与存储批草稿初始容量下限以跨过 `2 -> 4 -> 8 -> 16` 扩容阶梯并将 `runtimeRepairOwner` 改为按需拉起修复协程；同时将 `pluginhook.Worker` 队列改为延迟分配并按在途事件数动态扩缩工作协程（无插件钩子时常驻协程 `17 -> 0`）。

- Cut Prometheus scrape heap churn by ~85–95%, ~7.2 MB per-node eager queue live heap, and ~250 permanent idle startup goroutines per node across RuntimePressure/Goroutine collectors, WorkQueue bounded pools, Transport RPC services, Online Delivery runtime, and WKProto SEND decoding (`pkg/metrics`, `pkg/goroutine`, `pkg/workqueue`, `pkg/transport/internal/rpc`, `internal/runtime/delivery`, and `pkg/protocol/codec`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: reuse pre-wired immutable zero and constant-capacity `prometheus.Metric` instances in `runtimePressureQueueCollector.Collect` and `goroutine.Registry` (`Collect` and `CollectorWithConstLabels`) with flat catalog indexing so scrapes right-size slabs strictly to non-zero dynamic series (`0 allocs/op` when idle); replace eager `cfg.QueueSize` buffered channels and eager `dispatch` goroutines in `workqueue.BoundedPool` and `workqueue.BoundedBatchPool` with lazy dynamically-sized ring buffers, on-demand `dispatch` startup, and `<= 256` power-of-2 `ReuseBatchSlice` pooling; launch `transport/internal/rpc.Service.pump` lazily on first admitted `Enqueue` and fold terminal task/request draining into `pump` teardown to eliminate per-service companion `WaitGroup.Wait` goroutines; grow `delivery.orderedPlanQueue` node backing lazily on demand and scale `TaskOnlineDeliveryWorker` goroutines dynamically by active-plus-ready Channels up to `Workers`; and add a direct single-field `ClientMsgNo` fast path in `RawSendFrame.populateSendPacket`. / 将 Prometheus 指标抓取堆分配削减约 85%–95%、单节点急切队列常驻 Go 堆减少约 7.2 MB、每节点常驻闲置启动协程再减约 250 个（覆盖 `pkg/metrics`、`pkg/goroutine`、`pkg/workqueue`、`pkg/transport/internal/rpc`、`internal/runtime/delivery` 与 `pkg/protocol/codec`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：在 `runtimePressureQueueCollector.Collect` 与 `goroutine.Registry`（含 `CollectorWithConstLabels`）复用预绑定的不可变零值与固定容量 `prometheus.Metric` 实例并采用扁平目录索引，使每次抓取仅对非零动态序列分配切片（空闲抓取 `0 allocs/op`）；将 `workqueue.BoundedPool` 与 `workqueue.BoundedBatchPool` 的预分配通道及急切 `dispatch` 协程替换为延迟有界环形队列、按需拉起 `dispatch` 及上限提升至 256 的 2 幂次 `ReuseBatchSlice` 池化；将 `transport/internal/rpc.Service.pump` 改为首次入队按需启动并在 `pump` 退出收尾中统一排空任务与请求引用，彻底移除每个 RPC 服务常驻伴生 `WaitGroup.Wait` 协程；将 `delivery.orderedPlanQueue` 节点数组改为按需扩容并按活跃加就绪频道数动态扩缩 `TaskOnlineDeliveryWorker` 至 `Workers` 上限；并在 `RawSendFrame.populateSendPacket` 增加单动态字段 `ClientMsgNo` 直转快路径。

- Cut ~23.7 MB per-node idle live Go heap, ~3,900 permanent idle worker goroutines per node, and steady-state allocation churn across Diagnostics storage, Gateway/ChannelAppend worker pools, Slot send-permission routing/cohort scratches, Goroutine Prometheus scrapes, and Node RPC channel-append string decoding (`internal/observability/diagnostics`, `pkg/workqueue`, `internal/runtime/channelappend`, `pkg/slot/proxy`, `pkg/goroutine`, and `internal/access/node`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: grow `diagnostics.Store` ring backing storage and `byID` index map lazily on demand up to configured `Capacity` instead of eagerly preallocating 50,000 slots at startup; replace eager 2,048-goroutine startup pools and 32k-slot buffered channels in `workqueue.BoundedWorkerQueue` and `channelappend.OrderedSubmitter` with lazy bounded ring queueing and on-demand worker scaling up to configured `Workers` (preserving panic-recovery respawn, `Pause`/`Resume`, and `Close` drain semantics); align `pkg/slot/proxy` send-permission route/serve/cohort scratch slice growth to power-of-2 capacities and retain `sendPermCohortRunScratch` in a bounded `Store`-owned GC-surviving freelist (`<= 64`, drained on `CloseSendPermissionReads`); split `pkg/goroutine` Prometheus scrape slabs into dedicated `goroutineFrozenCounter` and `goroutineFrozenGauge` slices (~35% smaller per-scrape footprint without cross-scrape aliasing); and reuse a bounded `buf` (`<= 4 KiB`) on `channelAppendStringArena` for multi-item string materialization. / 削减单节点约 23.7 MB 空载常驻 Go 堆、约 3,900 个常驻闲置工作协程，并消除诊断存储、网关/频道追加工作池、Slot 发送权限路由与批次草稿、协程 Prometheus 抓取及节点 RPC 频道追加解码五处稳态分配热点（覆盖 `internal/observability/diagnostics`、`pkg/workqueue`、`internal/runtime/channelappend`、`pkg/slot/proxy`、`pkg/goroutine` 与 `internal/access/node`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：将 `diagnostics.Store` 环形事件缓冲与 `byID` 映射改为按需扩容至 `Capacity`，避免启动急切预分配 50,000 槽位；将 `workqueue.BoundedWorkerQueue` 与 `channelappend.OrderedSubmitter` 的启动急切 2,048 协程池及 32k 通道替换为延迟有界环形队列与按需协程扩缩（完整保留 panic 恢复补建、`Pause`/`Resume` 与 `Close` 排空语义）；将 `pkg/slot/proxy` 发送权限各草稿切片扩容统一对齐至 2 的幂次并将 `sendPermCohortRunScratch` 纳入 `Store` 级抗 GC 有界空闲链表（上限 64、`CloseSendPermissionReads` 排空）；将 `pkg/goroutine` 抓取切片拆分为独立的 `goroutineFrozenCounter` 与 `goroutineFrozenGauge` 连续数组（单次抓取分配缩小约 35% 且无跨次抓取别名）；并在 `channelAppendStringArena` 复用有界字节草稿（上限 4 KiB）。

- Cut ~146 MB per-node idle live Go heap and steady-state allocation churn across Channel reactors, Slot recovery checkpoints, MetaDB write batches, and Controller presence generation claims (`pkg/channel/reactor`, `pkg/slot/multiraft`, `pkg/slot/fsm`, `pkg/db/meta`, and `pkg/controller/fsm`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: replace eager 1,024-slot `chan Event` priority buffers in `reactor.Mailbox` with lazy bounded dynamically-growing circular ring buffers (initial cap 8 for high/normal and 4 for low, growing up to configured `Capacity(priority)`, zeroing popped slots, shrinking after bursts `> 64`, and preserving multi-waiter blocking `SubmitCompletion` broadcast wakeups) alongside lazy `Reactor.drainBuf` sizing (`8 -> 128`); add `RecoveryCheckpoint.AppendBinary(dst)` and reuse a bounded `stateMachine.proofEncodeBuf` (`<= 4 KiB`) in `stageRecoveryCheckpoint` for zero-alloc canonical proof encoding; move `commitState` and rare inline ensure-op arrays from `metadb.Batch` into pooled `metaBatchBufs` (keeping `*Batch` unpooled and `Close()`-fenced while shrinking `Batch` struct size by ~75%); and eliminate the redundant full `ClusterState.Clone()` in `applyClaimPresenceGeneration` on normalized states by updating/inserting the single `Presence.Generations` entry in sorted `HashSlot` order with exact field rollback on validation failure. / 削减单节点约 146 MB 常驻闲置 Go 堆并消除频道 Reactor、Slot 恢复检查点、MetaDB 写批与 Controller Presence 世代声明四处稳态分配热点（覆盖 `pkg/channel/reactor`、`pkg/slot/multiraft`、`pkg/slot/fsm`、`pkg/db/meta` 与 `pkg/controller/fsm`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：在 `reactor.Mailbox` 以按需分配的有界动态环形队列替换急切预分配的 1,024 槽 `chan Event`（高/普通初始容量 8、低优先级 4，按 2 倍增长至配置上限、出队即清零、突发排空后缩容，并以关闭广播通道保留多等待者阻塞 `SubmitCompletion` 唤醒语义），同步延迟初始化 `Reactor.drainBuf`（`8 -> 128`）；新增 `RecoveryCheckpoint.AppendBinary(dst)` 并在 `stageRecoveryCheckpoint` 复用 `stateMachine.proofEncodeBuf`（上限 4 KiB）实现零分配检查点证明编码；将 `metadb.Batch` 中的 `commitState` 与低频内联任务数组迁入已池化的 `metaBatchBufs`（保持 `*Batch` 不池化与 `Close()` 安全栅栏，结构体体积缩小约 75%）；并在 `applyClaimPresenceGeneration` 对已规范化状态按 `HashSlot` 有序原地更新/插入单条 `Presence.Generations` 及精准回滚，消除 256 槽全量 `ClusterState.Clone()`。

- Eliminate background-to-foreground scratch capacity inflation and step-by-step slice growth allocations across the 6-layer channel replication persistence stack (`pkg/cluster/channels`, `pkg/channel/replication`, `pkg/channel/store`, and `pkg/db/message`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add zero-alloc `replication.PeekExchangeBatchPriority` to route `ExchangePriorityBackground` RPC frames into an isolated bounded `quorumExchangeScratchPool.bgFree` (`<= 4`); isolate background trailing scratches (`<= 4` per layer, drained on `Close()`) across `ExchangeServer` (`bgScratchFree`), `storeAdapter` (`bgSyncScratchFree`), `MessageDBFactory.AppendLeaderBatchInto` (`bgLeaderBatchScratchFree`), `Engine.StoreAppendBatchByKeyInto` (`bgByKeyScratchFree`), `appendBatchScratch` (`bgAppendBatchScratchFree`), and `appendBatchSlab` (`bgAppendBatchSlabFree`); and align `storeAdapter.SyncInto` (`resultsDst`), `StoreAppendBatchInto` (`activeStoreList`/`groupIndexes`), and `storeAppendBatchOwner` (`pairs`/`spans`/`entries`/`checkpointEntries`/`lockedFlags`/`lockedCPFlags`/`pendingResults`) slice growth to power-of-2 capacities. / 打通六层频道复制落盘链路的前后台草稿隔离并消除逐项递增切片扩容分配（覆盖 `pkg/cluster/channels`、`pkg/channel/replication`、`pkg/channel/store` 与 `pkg/db/message`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：新增零分配 `replication.PeekExchangeBatchPriority` 在完整解码前将 `ExchangePriorityBackground` 帧路由至独立有界 `quorumExchangeScratchPool.bgFree`（上限 4）；在 `ExchangeServer`（`bgScratchFree`）、`storeAdapter`（`bgSyncScratchFree`）、`MessageDBFactory.AppendLeaderBatchInto`（`bgLeaderBatchScratchFree`）、`Engine.StoreAppendBatchByKeyInto`（`bgByKeyScratchFree`）、`appendBatchScratch`（`bgAppendBatchScratchFree`）与 `appendBatchSlab`（`bgAppendBatchSlabFree`）全面隔离后台追赶批草稿（每层上限 4、`Close()` 排空）；并将 `storeAdapter.SyncInto`、`StoreAppendBatchInto` 与 `storeAppendBatchOwner` 中全部 10 处工作切片扩容统一对齐至 2 的幂次容量。

- Cut steady-state heap allocations, timer/context churn, and CPU/RSS overhead across Controller Raft transport, MetaDB batch recovery checkpoints, Multi-Raft apply/Ready scratch paths, and replication background drain scratch isolation (`pkg/cluster/control`, `pkg/db/meta`, `pkg/slot/multiraft`, and `pkg/channel/replication`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: encode Controller Raft batches into pooled `transport.AcquireRPCRequestBuffer` slabs sent via `clusternet.SendOwnedBuffer` (releasing buffers on queue-full drop and `Stop()`/`dropQueued`) and replace per-send `context.WithTimeout` in `control.RaftTransport.sendBatch` with a transport-owned `controlTimeoutPool`; lazily initialize `batchCommitState.tableRows` via `setTableRow` in `pkg/db/meta`, stage recovery checkpoint proofs in a bounded pooled `metaBatchBufs.recoveryProofBuf` (`<= 4 KiB`), and encode checkpoint values via `state.keyScratch1` and prefix-isolated `state.valueSlab` (`0 allocs/op` on warm 700 B proofs); reuse bounded Slot-owned apply scratch slices (`<= 64`, cleared on return) with a zero-observer fast path, inline `slot.checkpointBuf` (`advanceCheckpointInPlace`), and `storageWork.inlineHardState` (`persistReadyDurableInto` / `storageAppendMemberState`) in `pkg/slot/multiraft`; and isolate background trailing `peerDrainScratch` reuse into `bgScratchFree` (`<= 4`, cleared on shutdown) in `pkg/channel/replication` so trailing flushes cannot bloat foreground scratch capacities. / 消除 Controller Raft 传输、MetaDB 批量恢复检查点、Multi-Raft 应用/持久化草稿路径与复制后台刷盘草稿隔离四处稳态堆分配与定时器/上下文抖动热点（覆盖 `pkg/cluster/control`、`pkg/db/meta`、`pkg/slot/multiraft` 与 `pkg/channel/replication`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：在 `pkg/cluster/control` 将 Controller Raft 批编码至池化 `transport.AcquireRPCRequestBuffer` 并通过 `clusternet.SendOwnedBuffer` 零拷贝发送（队满丢弃与 `Stop()`/`dropQueued` 严格释放），以 `RaftTransport` 级 `controlTimeoutPool` 替代逐次 `context.WithTimeout`；在 `pkg/db/meta` 通过 `setTableRow` 延迟初始化 `batchCommitState.tableRows`，在有界池化 `metaBatchBufs.recoveryProofBuf`（`<= 4 KiB`）中暂存恢复检查点证明，并复用 `state.keyScratch1` 与前缀隔离的 `state.valueSlab` 编码写入（热路径 700 B 证明零堆分配）；在 `pkg/slot/multiraft` 复用有界 Slot 应用草稿切片（上限 `64`、返回清零）、增加无观测器零分配快路径、内联 `slot.checkpointBuf`（`advanceCheckpointInPlace`）及复用 `storageWork.inlineHardState`（`persistReadyDurableInto` / `storageAppendMemberState`）；并在 `pkg/channel/replication` 将后台追赶 `peerDrainScratch` 隔离至独立 `bgScratchFree`（上限 `4`、停机清零），防止后台刷盘撑大前台草稿容量。

- Cut remote send-permission RPC wire bytes by ~65–75% with an optional compact binary wire codec and remove steady-state Slot FSM / MetaDB / Controller Raft per-batch heap allocations (`pkg/cluster/net`, `pkg/slot/proxy`, `pkg/db/meta`, `pkg/slot/fsm`, and `pkg/cluster/control`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: register optional cluster service `RPCNodeSendPermissionsBinary` (117, hot foreground shard slot 3, `CancelRunning: true`, `RecycleExecContext: true`) using a bitmask-compacted `WSP1`/`WSp1` binary codec with adjacent per-group `ChannelID`/`UID` deduplication, zero-alloc warm string interning (`internPermissionReadBytes`), zero-lock fast path, and transparent rolling-upgrade fallback to legacy JSON `RPCNodeSendPermissions` (91) on `clusternet.ErrServiceNotFound` (30s per-peer cooldown); lazily allocate `WriteBatch.migrationCreates` in `pkg/db/meta` plus `pendingDeltaRecords` and `pendingMigrationStates` in `pkg/slot/fsm` `ApplyBatch`, stack-back `appliedCommands` for batches `<= 8`, return capacity-isolated immutable `ApplyResultOK`/`ApplyResultHashSlotFenced`/`ApplyResultStaleMeta` slices, and drop the redundant pre-commit `commandApplyResult` call; and add `DecodeRaftBatchInto` with a bounded mutex-guarded handler-scoped `[]raftpb.Message` scratch slice (`<= 64`, cleared after step) in `pkg/cluster/control.newRaftHandler`. / 通过可选紧凑二进制协议将跨节点发送权限 RPC 流量降低约 65%–75%，并消除 Slot FSM / MetaDB / Controller Raft 批处理稳态堆分配（覆盖 `pkg/cluster/net`、`pkg/slot/proxy`、`pkg/db/meta`、`pkg/slot/fsm` 与 `pkg/cluster/control`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：新增可选集群服务 `RPCNodeSendPermissionsBinary`（117，复用热路径 3 号连接槽、开启 `CancelRunning` 与 `RecycleExecContext`），采用紧凑位图 `WSP1`/`WSp1` 二进制编解码、同组相邻 `ChannelID`/`UID` 增量去重、热字符串零分配驻留（`internPermissionReadBytes`）与无锁快路径，对旧节点返回 `clusternet.ErrServiceNotFound` 时自动重编码并无缝回退至旧版 JSON 91 服务（30 秒单节点冷却与升级自动重探）；在 `pkg/db/meta` 延迟初始化 `WriteBatch.migrationCreates`，在 `pkg/slot/fsm` `ApplyBatch` 延迟初始化 `pendingDeltaRecords` 与 `pendingMigrationStates`、为 `<= 8` 条命令栈上承载 `appliedCommands`、返回容量隔离的不可变 `ApplyResultOK`/`ApplyResultHashSlotFenced`/`ApplyResultStaleMeta` 切片并移除提交前重复调用 `commandApplyResult`；并在 `pkg/cluster/control` 新增 `DecodeRaftBatchInto` 及 `newRaftHandler` 处理器级有界复用切片（上限 64 条、执行后清零）。

- Cut steady-state quorum replication response wire bytes by ~85%, eliminate per-flush Raft Pebble batch allocations, and eliminate per-flush presence touch metrics label allocations (`pkg/channel/replication`, `pkg/cluster/net`, `pkg/cluster/channels`, `pkg/raftlog`, and `pkg/metrics`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add bitmask-compacted `ExchangeBatchResult` response wire encoding (`EstimateExchangeBatchResultCompactSize`, `EncodeExchangeBatchResultCompact`, `AppendExchangeBatchResultCompact`, `DecodeExchangeBatchResultCompact`, `DecodeExchangeBatchResultCompactInto`) omitting all-zero unused union branches while preserving full cryptographic proofs and `nil` vs empty slice fidelity; register optional cluster service `RPCChannelQuorumExchangeCompact` (116, hot foreground shard slot 3, `RecycleExecContext: true`, foreground mutation admission) alongside legacy `RPCChannelQuorumExchange` (86) with automatic rolling-upgrade fallback on `clusternet.ErrServiceNotFound` and a 30s per-peer cooldown; reuse a single-worker `*pebble.Batch` across healthy `raftlog` flushes (`batch.Reset()` within a `256 KiB` retention cap, closing and discarding on error, panic, oversized flush, or worker exit); and cache fixed `(result, budget_reached)` and stage Prometheus series in `PresenceMetrics.ObserveTouchFlush` for zero steady-state allocations. / 将稳态法定人数复制回复字节数降低约 85%、消除 Raft Pebble 每次落盘的 Batch 堆分配与 Presence 续期刷新的指标标签分配（覆盖 `pkg/channel/replication`、`pkg/cluster/net`、`pkg/cluster/channels`、`pkg/raftlog` 与 `pkg/metrics`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：新增基于位图的紧凑 `ExchangeBatchResult` 编解码（`EstimateExchangeBatchResultCompactSize`、`EncodeExchangeBatchResultCompact`、`AppendExchangeBatchResultCompact`、`DecodeExchangeBatchResultCompact`、`DecodeExchangeBatchResultCompactInto`），省略全零未使用分支同时完整保留密码学证明与 `nil`/空切片语义；注册可选集群 RPC 服务 `RPCChannelQuorumExchangeCompact`（116，复用热路径 3 号连接槽、开启 `RecycleExecContext` 并保持前台写准入）与旧版 `RPCChannelQuorumExchange`（86）并行服务，对旧节点返回 `clusternet.ErrServiceNotFound` 时自动重编码并无缝回退至 86（带 30 秒单节点冷却与升级自动重探）；在 `raftlog` 单写协程中跨健康提交复用 `*pebble.Batch`（256 KiB 留存上限内 `batch.Reset()`，遇错误、panic、超大刷盘或退出即关闭丢弃）；并在 `PresenceMetrics.ObserveTouchFlush` 中缓存固定 `(result, budget_reached)` 与阶段指标系列实现稳态零分配。

- Cut steady-state cluster wire bytes, gateway EventLoop `AsyncWrite` wakeups, and GC-cycle pool churn (`pkg/slot/proxy`, `pkg/gateway/transport`, `pkg/gateway/transport/gnet`, `pkg/gateway/core`, `internal/access/node`, and `internal/runtime/channelappend`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: omit zero-valued structs and fields in `RPCNodeSendPermissions` JSON requests and replies (preserving non-nil zero `SendBanPolicy` pointers and full compatibility with `encoding/json` `DisallowUnknownFields` and `spJSONDecoder`), cutting permission response wire bytes ~75–82% and fitting typical responses inside `smallWriteCoalesceMaxBytes` (`8 KiB`); add optional `transport.DeferrableOwnedWriter` (`WriteOwnedDeferrable`) routed for TCP `frame.RECV` pushes with a `1.5 ms` deferrable EventLoop burst window that immediately clamps to `<= 250 µs` (or flushes immediately if `>= 250 µs` elapsed) when any urgent frame (`SENDACK`, control) arrives, preserving the `0 µs` idle fast path and strict FIFO order; add a bounded 8-slot GC-surviving `freeBatches` freelist on `deliveryPeerCoalescer` (drained on `Close()`); and add a bounded 64-slot GC-surviving L2 `preparedSend` slice freelist backing `channelappend.channelState.enqueuePrepared`/`recyclePending` for overlapping in-flight appends. / 降低稳态集群跨节点字节流量、网关事件循环 `AsyncWrite` 唤醒与跨 GC 池重建开销（覆盖 `pkg/slot/proxy`、`pkg/gateway/transport`、`pkg/gateway/transport/gnet`、`pkg/gateway/core`、`internal/access/node` 与 `internal/runtime/channelappend`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：在 `RPCNodeSendPermissions` 的 JSON 请求与回复编码中省略零值结构体与零值字段（保留非空全零 `SendBanPolicy` 指针并完全兼容 `encoding/json` `DisallowUnknownFields` 与旧节点 `spJSONDecoder`），将权限回复字节数降低约 75%–82% 并落入 `smallWriteCoalesceMaxBytes`（8 KiB）单次直写区间；新增可选 `transport.DeferrableOwnedWriter`（`WriteOwnedDeferrable`）接口并仅对 TCP `frame.RECV` 异步推送启用 1.5 ms 延迟突发合并窗口，任意紧急帧（`SENDACK`、控制帧）到达时立即钳制至 `<= 250 µs`（已超时则立即刷新），同时保持空闲 0 µs 快路径与单连接严格 FIFO；为 `deliveryPeerCoalescer` 增加 8 槽跨 GC 自由链表 `freeBatches`（`Close()` 时排空）；并为 `channelappend.channelState.enqueuePrepared`/`recyclePending` 补充 64 槽跨 GC L2 `preparedSend` 切片自由链表，消除重叠在途追加的切片反复分配。

- Add adaptive cross-message micro-coalescing for remote owner-node online delivery pushes (`pkg/cluster/net`, `internal/access/node`, and `internal/app`) with zero wire/storage/config/API breaking changes and automatic rolling-upgrade fallback: introduce optional cluster service `RPCDeliveryPushBatch` (115, hot foreground shard slot 3, `RecycleExecContext: true`) carrying compact `WKVB1`/`WKVb1` frames (up to 32 items / 1 MiB / 4,096 routes) with atomic decode-then-execute, per-item rejection isolation, borrowed payload support, and one shared ephemeral string arena (`ClientMsgNo`, cold `FromUID`/`Topic`/`DeviceID`) while keeping cold `ChannelID`/route `UID` outside the arena to preserve `AckTracker` anti-pinning; wire `DeliveryPushBatchClient` into `App` delivery composition with a 0 µs idle/sequential fast path, 2 ms per-peer burst window (`16` items / `64 KiB` / `512` routes early flush), detached pre-serialization (`DoesNotRetainDeliveryPayload() == true`), token-notifier waiting without materializing `ctx.Done()`, clean `App.Stop` teardown, and transparent fallback to single `RPCDeliveryPush` (15) on `clusternet.ErrServiceNotFound`. / 为跨节点在线消息投递新增自适应跨消息微合并批处理（覆盖 `pkg/cluster/net`、`internal/access/node` 与 `internal/app`，零协议/存储/配置/API 破坏性变更并支持滚动升级自动回退）：新增可选集群 RPC 服务 `RPCDeliveryPushBatch`（115，复用热路径 3 号连接槽并开启 `RecycleExecContext`），采用紧凑的 `WKVB1`/`WKVb1` 批编解码（上限 32 条消息 / 1 MiB / 4,096 条路由），支持原子先解码后执行、逐条拒绝隔离、借用载荷与单次批级临时字符串 arena（仅合并 `ClientMsgNo` 及冷 `FromUID`/`Topic`/`DeviceID`，冷 `ChannelID` 与路由 `UID` 独立拷贝以守住 `AckTracker` 防钉死约束）；在 `App` 在线投递装配中接入 `DeliveryPushBatchClient`，提供空闲/顺序 0 µs 直发快路径、每目标节点 2 ms 自适应突发合并窗口（16 条 / 64 KiB / 512 路由提前刷新）、等待前完成序列化（保持 `DoesNotRetainDeliveryPayload() == true`）、不触发 `ctx.Done()` 的令牌取消等待、`App.Stop` 优雅回收，以及对旧节点返回 `clusternet.ErrServiceNotFound` 时无缝回退至单条 `RPCDeliveryPush`（15）。

- Cut steady-state inter-node TCP write syscall / `kevent` CPU and 12-Slot Multi-Raft `ReadIndex` allocation overhead (`pkg/transport/internal/core`, `pkg/transport/internal/sched`, `pkg/transport/internal/conn`, `pkg/cluster/net`, and `pkg/slot/multiraft`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add zero-alloc adaptive burst write micro-coalescing (`Limits.AdaptiveWriteBurstMaxWait`, `350 µs` default in `cluster/net` while preserving `WriteBatchMaxWait == 0`) to `transport.Conn.writeLoop` with a reusable per-connection `time.Timer`, `BurstReady()` 8-frame early flush, immediate `UrgentReady()` / shutdown preemption, 2-dip hysteresis + 5 ms idle expiry, and 0 µs fast path for idle, sequential, Raft, and control writes; and retain Multi-Raft `readWave` phase-locking across a bounded `3×` idle grace (`12 ms` for the `4 ms` wave window) with a `window/2` (`2 ms`) minimum wave collection floor so sustained 5 ms-cohort traffic coalesces onto synchronized cross-Slot `ReadIndex` waves while idle and sequential callers keep the 0 ms fast path. / 降低稳态节点间 TCP 写系统调用与 `kevent` 唤醒 CPU 以及 12 槽位 Multi-Raft `ReadIndex` 堆分配开销（覆盖 `pkg/transport/internal/core`、`pkg/transport/internal/sched`、`pkg/transport/internal/conn`、`pkg/cluster/net` 与 `pkg/slot/multiraft`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：在 `transport.Conn.writeLoop` 新增零分配自适应突发写微合并（`Limits.AdaptiveWriteBurstMaxWait`，`cluster/net` 默认 `350 µs` 且保持 `WriteBatchMaxWait == 0`），采用连接级复用 `time.Timer`、8 帧 `BurstReady()` 提前刷新、`UrgentReady()` 与停机立即抢占、双次静默迟滞与 5 ms 空闲退出，空闲/顺序单请求/Raft 与控制流量保持 0 µs 零延迟直写；同时在 Multi-Raft `readWave` 为 4 ms 波次窗口引入有界 `3×`（12 ms）相位锁定空闲宽限与 `window/2`（2 ms）最小收集下限，使上游 5 ms 发送权限队列波峰持续合并到同步跨槽位 `ReadIndex` 波次，同时保持空闲与顺序调用 0 ms 快路径。

- Cut steady-state Slot ReadBarrier timeout allocations, `context.propagateCancel` goroutines, and upstream RPC/cohort context pool churn (`pkg/cluster`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: replace per-call `context.WithTimeout(ctx, readSlotBarrierTimeout)` in `Node.ReadSlotBarrier` and `Node.ReadSlotBarriersInto` with a `Node`-scoped pooled `readBarrierDeadlineContext` (`Node.readBarrierDeadlines`, drained in `Node.Stop`) implementing `InstallLocalTimerNotifyToken`, `InstallLocalTimerNotify`, `InstallCancelNotify`, and `LocalTimerParent` while chaining upstream cancellation without calling `parent.Done()`, keeping both `*slotproxy.cohortExecContext` and `*rpc.serviceExecContext` recyclable on hot send-permission Slot barriers. / 降低稳态 Slot ReadBarrier 超时上下文分配、`context.propagateCancel` 协程创建与上游 RPC/队列上下文池淘汰开销（覆盖 `pkg/cluster`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：在 `Node.ReadSlotBarrier` 与 `Node.ReadSlotBarriersInto` 以 `Node` 级池化 `readBarrierDeadlineContext`（`Node.readBarrierDeadlines`，于 `Node.Stop` 排空释放）替代逐次 `context.WithTimeout(ctx, readSlotBarrierTimeout)`，实现 `InstallLocalTimerNotifyToken`/`InstallLocalTimerNotify`/`InstallCancelNotify`/`LocalTimerParent` 并在不触发 `parent.Done()` 的前提下串联上游取消通知，使高频发送权限 Slot 读屏障上的 `*slotproxy.cohortExecContext` 与 `*rpc.serviceExecContext` 恢复完整池化复用。

- Cut steady-state remote forward deadline allocations and derived member-list string intern misses (`internal/runtime/channelappend`, `pkg/slot/proxy`, and `internal/access/node`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: replace per-attempt `context.WithTimeout` in `channelappend.Router.forwardOne`/`forwardBatch` with a Router-scoped pooled `forwardDeadlineContext` implementing `InstallLocalTimerNotify`/`LocalTimerParent` so upstream `message.sendDeadlineContext` recycles without materializing `Done()` or `context.AfterFunc`; and raise `sendPermStringInternMaxBytes` and `nodeRPCStringInternMaxBytes` (`96 -> 256`) so base64-encoded derived `__wk_internal_memberlist__/{allow,deny}/...` channel IDs intern at zero steady-state allocations. / 降低稳态远端转发超时上下文分配与派生黑白名单频道 ID 驻留未命中开销（覆盖 `internal/runtime/channelappend`、`pkg/slot/proxy` 与 `internal/access/node`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：在 `channelappend.Router.forwardOne`/`forwardBatch` 以 `Router` 级池化 `forwardDeadlineContext`（实现 `InstallLocalTimerNotify`/`LocalTimerParent`）替代逐次 `context.WithTimeout`，避免触发上游 `message.sendDeadlineContext.Done()` 与 `context.AfterFunc` 分配并恢复上游池化复用；并将 `sendPermStringInternMaxBytes` 与 `nodeRPCStringInternMaxBytes` 由 `96` 提至 `256`，使 base64 派生黑白名单频道 ID（`__wk_internal_memberlist__/{allow,deny}/...`）在稳态权限与节点 RPC 路径实现零分配驻留。

- Retune Multi-Raft synchronized ReadBarrier wave pacing (`defaultReadBarrierWaveWindow` `12 ms -> 4 ms` in `pkg/slot/multiraft`) and `gnet` EventLoop outbound burst timer window (`loopOutboundBurstWindow` `1 ms -> 250 µs` while keeping `loopOutboundBurstGap = 10 ms` in `pkg/gateway/transport/gnet`) to recover ~15–25 ms of steady-state `SENDACK` P50 latency while preserving Pebble `32 KiB`/`256 KiB` message block/index sizing, multi-EventLoop `OnTraffic` piggyback coalescing, and all pool/slab allocation wins (zero `unsafe`, zero wire/storage/config/public-API breaking changes). / 回调 Multi-Raft 同步读屏障波次窗口（`pkg/slot/multiraft` 中 `defaultReadBarrierWaveWindow` 由 `12 ms` 降至 `4 ms`）与 `gnet` 事件循环出站突发定时器窗口（`pkg/gateway/transport/gnet` 中 `loopOutboundBurstWindow` 由 `1 ms` 降至 `250 µs`，同时保留 `loopOutboundBurstGap = 10 ms`），在完整保留 Pebble `32 KiB`/`256 KiB` 消息块尺寸、多 EventLoop `OnTraffic` 顺带排空合并与各池化收益的前提下，消除 ~15–25 ms 的稳态 `SENDACK` 中位延迟抬升（零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）。

- Cut steady-state heap allocation, Pebble SSTable compaction overhead, and Raft ReadIndex heartbeat churn across message storage block sizing, Multi-Raft read-barrier wave pacing, gnet outbound burst coalescing, replication target/scratch pools, commit-coordinator collection buffers, gateway session option normalization, and transport inbound budget pools (`pkg/db/internal/engine`, `pkg/db/message`, `pkg/slot/multiraft`, `pkg/gateway/transport/gnet`, `pkg/channel/replication`, `pkg/db/internal/commit`, `pkg/gateway/types`, and `pkg/transport/internal/conn`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add optional `BlockSize` and `IndexBlockSize` to `engine.Options` (preserving Pebble's `4 KiB` defaults when unset and rejecting values above `sstable.MaximumRestartOffset`) and align the message DB (`channel_log`) to `32 KiB` data blocks and `256 KiB` index blocks so sustained flushes and compactions avoid two-level index churn and millions of `4 KiB` block-cache misses; widen `multiraft.defaultReadBarrierWaveWindow` (`6 ms -> 12 ms`) under sustained concurrency while preserving the `0 ms` idle fast path and strict `ReadOnlySafe` linearizability; widen `gnet` `loopOutboundQueue` adaptive burst coalescing (`loopOutboundBurstGap` `2 ms -> 10 ms`, `loopOutboundBurstWindow` `250 µs -> 1 ms`) for multi-EventLoop steady-state bursts while keeping sparse writes at `0 µs`; replace global `peerTargetQueuePool` `sync.Pool` in `pkg/channel/replication` with an instance-scoped bounded `targetFree` freelist (`max 16`, cleared on shutdown) retaining `<= 512` queue slice capacity, raise `nextPooledResultCap` floor (`2 -> 8`), and align `scratchFree` capacity with `max(16, MaxTargetFlight*8)`; retain `commit.Coordinator.collectBuf` up to `512` (or `min(MaxRequests*2, 4096)`) requests instead of discarding `> 64`-request slices on every batch; make `gateway/types.NormalizeSessionOptions` zero-alloc when `CloseOnHandlerError` is already set; and raise per-`Conn` inbound budget timer/context pool bounds (`maxConnBudgetTimerPool`/`maxConnBudgetCtxPool` `64 -> 256`). / 降低稳态消息链路的堆分配、Pebble SSTable 合并开销与 Raft ReadIndex 心跳放大，优化覆盖消息存储块尺寸、Multi-Raft 读屏障波次合并、gnet 出站突发窗口、复制目标队列与草稿池、持久提交收集缓冲、网关会话配置规范化及传输层入站预算池 7 处热点（涉及 `pkg/db/internal/engine`、`pkg/db/message`、`pkg/slot/multiraft`、`pkg/gateway/transport/gnet`、`pkg/channel/replication`、`pkg/db/internal/commit`、`pkg/gateway/types` 与 `pkg/transport/internal/conn`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `engine.Options` 新增可选 `BlockSize` 与 `IndexBlockSize`（未设置保持 Pebble 默认 `4 KiB`，超 `sstable.MaximumRestartOffset` 返回 `ErrInvalidArgument`）并将消息库（`channel_log`）对齐为 `32 KiB` 数据块与 `256 KiB` 索引块，消除两级索引频繁分配与海量 `4 KiB` 块缓存未命中；将 `multiraft.defaultReadBarrierWaveWindow` 在持续并发下由 `6 ms` 放宽至 `12 ms`（空闲/顺序请求保持 `0 ms` 快路径并严格保持 `ReadOnlySafe` 线性一致），使集群 ReadIndex 心跳与 `etcd/raft` 分配近乎减半；将 `gnet` `loopOutboundQueue` 自适应出站突发间隔与窗口放宽至 `10 ms` / `1 ms`（稀疏写入仍保持 `0 µs`）以适配多 EventLoop 稳态写间隔；将 `pkg/channel/replication` 中全局 `peerTargetQueuePool` 替换为随实例生命周期回收的有界 `targetFree` 自由链表（上限 `16`、队列切片保留上限 `512`、`drainAccepted` 停机清空），并将 `nextPooledResultCap` 起步容量由 `2` 提至 `8`、`scratchFree` 上限对齐 `max(16, MaxTargetFlight*8)`；将 `commit.Coordinator.collectBuf` 保留上限由 `64` 提升至 `512`（显式配置时按 `min(MaxRequests*2, 4096)`）以消除 `> 64` 请求批次的反复丢弃重分配；使 `gateway/types.NormalizeSessionOptions` 在 `CloseOnHandlerError` 已设置时实现零分配；并将单连接入站预算定时器/上下文池上限（`maxConnBudgetTimerPool`/`maxConnBudgetCtxPool`）由 `64` 提升至 `256`。

- Cut steady-state heap allocation and object-churn hotspots across send-permission serve/decode scratches, `ChannelRuntimeMeta` repair-scanner pagination slabs, WKProto `EncodeOwned` buffer sizing, periodic presence touch flushes, online-delivery offline/dedup/owner-push scratches, remote presence coalescing scratches, quorumlog proposal digest buffers, `/debug/cluster` snapshots, SSTable write-buffer freelists, and replication exchange decode scratches (`pkg/slot/proxy`, `pkg/db/meta`, `pkg/cluster`, `pkg/cluster/channels`, `pkg/gateway/protocol/wkproto`, `pkg/protocol/codec`, `internal/app`, `internal/infra/cluster`, `internal/runtime/delivery`, `pkg/quorumlog`, `pkg/db/internal/engine`, and `pkg/channel/replication`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: raise `sendPermScratchMaxCap` (`256 -> 1024`) to cover steady 64-call cohorts, add bounded 32-slot GC-surviving freelists in front of `sendPermServeScratchPool` / `sendPermReqDecodeScratchPool` / `sendPermReplyDecodeScratchPool`, and power-of-2 pre-size `allKeys`/`preRoutes`/`flatReads`/`facts`/`postRoutes`/`resultsSlab` and JSON reply value decoding; add `ListChannelRuntimeMetaPageWithBackingInto` and `ListRepairScannerRuntimeMetaPageWithBackingInto` packing page `Replicas`/`ISR` slices into a capacity-isolated reusable `[]uint64` slab (`RepairScanner.u64Scratch`, bounded `<= 4096`); raise `wkproto` `encodeBufferFreelistCap` (`64 -> 256`), pre-size fresh `EncodeOwned` buffers to `512 B`, and grow non-nil `dst` slices in `EncodeFrameInto`/`EncodeRecvWithMsgKeyInto` via power-of-2 buckets up to `4 KiB`; add `PresenceAuthorityClient.ResolveRouteTargetsInto` and reuse cleared serial scratch buffers across `presenceTouchWorker.flushOnce`; power-of-2 size reused `offlineUIDs`/`owners`/`ownerRoutes` slices in `delivery.Runtime` and add bounded 32-slot GC-surviving freelists for `offlineDedupScratch` and `ownerPushScratch`; add bounded GC-surviving freelists with power-of-2 growth for `presenceRemoteBatchScratch`, `quorumlog` `proposalDigestBuf`, and `replication.exchangeDecodeScratch` + `recordSlabArena`; route `debugClusterSnapshot` through `ControlSnapshotWithoutPresence` when available; and raise `bufferedTableFS` `maxBufferedTableFreeBufs` (`4 -> 8`). / 消除稳态消息链路中发送权限编解码草稿池、`ChannelRuntimeMeta` 巡检分页切片 slab、WKProto `EncodeOwned` 缓冲对齐、Presence 定期续活刷新、在线投递离线/去重/推送草稿、远端 Presence 合并草稿、`quorumlog` 摘要缓冲、`/debug/cluster` 快照、SSTable 写缓冲池与复制帧解码草稿 8 组堆分配与对象抖动热点（覆盖 `pkg/slot/proxy`、`pkg/db/meta`、`pkg/cluster`、`pkg/cluster/channels`、`pkg/gateway/protocol/wkproto`、`pkg/protocol/codec`、`internal/app`、`internal/infra/cluster`、`internal/runtime/delivery`、`pkg/quorumlog`、`pkg/db/internal/engine` 与 `pkg/channel/replication`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：将 `sendPermScratchMaxCap` 由 `256` 提升至 `1024` 以覆盖 64 路合并队列，为 `sendPermServeScratch`/`sendPermReqDecodeScratch`/`sendPermReplyDecodeScratch` 增加 32 槽跨 GC 自由链表并按 2 的幂次预分配 `allKeys`/`preRoutes`/`flatReads`/`facts`/`postRoutes`/`resultsSlab` 及 JSON 回复结果切片；新增 `ListChannelRuntimeMetaPageWithBackingInto` 与 `ListRepairScannerRuntimeMetaPageWithBackingInto`，将巡检分页的 `Replicas`/`ISR` 打包进三索引容量隔离且可跨页复用的 `[]uint64` slab（`RepairScanner.u64Scratch`，上限 `4096`）；将 `wkproto` 的 `encodeBufferFreelistCap` 由 `64` 提升至 `256`、`EncodeOwned` 新缓冲预分配 `512 B` 并在 `EncodeFrameInto`/`EncodeRecvWithMsgKeyInto` 中对非空 `dst` 按 `512 B..4 KiB` 2 的幂次扩容；新增 `PresenceAuthorityClient.ResolveRouteTargetsInto` 并在 `presenceTouchWorker.flushOnce` 复用用后清零的串行草稿缓冲；在 `delivery.Runtime` 对复用 `offlineUIDs`/`owners`/`ownerRoutes` 采用 2 的幂次容量对齐并为 `offlineDedupScratch` 与 `ownerPushScratch` 增加 32 槽跨 GC 自由链表；为 `presenceRemoteBatchScratch`、`quorumlog` `proposalDigestBuf` 及 `replication.exchangeDecodeScratch` + `recordSlabArena` 引入有界跨 GC 自由链表与 2 的幂次扩容；在 `debugClusterSnapshot` 优先调用 `ControlSnapshotWithoutPresence` 跳过 Presence 克隆；并将 `bufferedTableFS` 的 `maxBufferedTableFreeBufs` 由 `4` 提升至 `8`。

- Cut steady-state heap allocation and object-churn hotspots across durable commit batch reuse and publish results, scalar hash-slot leader/migration/write-probe routing, preferred-leader reconciler status checks, `wkprotoenc` scratch freelists, periodic presence authority reconciliation, replication callback key scratches, recipient plan backings and single-channel append routing, and presence generation RPC request buffers (`pkg/db/internal/engine`, `pkg/db/internal/commit`, `pkg/cluster`, `pkg/cluster/tasks`, `pkg/protocol/wkprotoenc`, `internal/app`, `pkg/channel/replication`, `internal/runtime/channelappend`, and `internal/access/node`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add `engine.Batch.Reset()` / `IsClosed()` so `commit.Coordinator` reuses one `run()`-owned `*engine.Batch` across healthy commits (discarding and closing on build/commit error, `RebuildOnGroupAbort`, or coordinator close) and stack-backs `publishResults` (`[32]error`) per commit; switch `Node.IsLocalLeaderHashSlot` to scalar `RouteAuthorityHashSlot`, stack-back `ListRunnableMigrationTasks` / `node_meta_*_scan` via `LocalLeaderSlotIDsInto` + `hashSlotsOfPhysicalSlotInto`, and share immutable `table.HashToSlot` with inline `[256]uint64` `authorityEpochs` in `captureWriteProbeStatusPlan`; add an optional `LeaderSummary` fast path to `PreferredLeaderReconciler.Reconcile` (`0 allocs/op` on matched preferred-leader and follower slots) and skip `pruneAttempts` map allocation when `attempts` is empty; add a 32-slot GC-surviving `msgKeyScratchFreelist` with power-of-2 (`>= 512 B`) capacity rounding in `pkg/protocol/wkprotoenc`; add `App.currentPresenceAuthoritiesInto` + `InitialInto` reusing a tick-local slice in `presenceTouchWorker.tick()`; reuse a mutex-guarded cleared `peerBatcher.publishKeys` slice (`cap <= 1024`) across `> 16`-item `publishCallbacks` batches; expand `mediumPlanBackingSlots` (`64 -> 128`), `largePlanBackingSlots` (`8 -> 16`) with `largePlanBackingPool` overflow, and add a single-channel fast path in `channelappend.Router.resolvePending`; and encode presence generation RPC requests via `appendGenerationRequest` into pooled `transport.AcquireRPCRequestBuffer` slabs over `ownedBufferRPCNode.CallRPCOwnedBuffer`. / 消除稳态消息链路中持久提交批复用与发布结果、标量槽位主节点/迁移/写探测路由、首选主节点巡检状态读取、`wkprotoenc` 加密草稿池、Presence 定期权威对账、复制回调键切片、投递计划缓冲与单频道路由及 Presence 代际 RPC 请求缓冲 8 处堆分配与对象抖动热点（覆盖 `pkg/db/internal/engine`、`pkg/db/internal/commit`、`pkg/cluster`、`pkg/cluster/tasks`、`pkg/protocol/wkprotoenc`、`internal/app`、`pkg/channel/replication`、`internal/runtime/channelappend` 与 `internal/access/node`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：为 `engine.Batch` 新增 `Reset()` 与 `IsClosed()`，使 `commit.Coordinator` 单提交协程跨正常提交复用同一 `*engine.Batch`（构建/提交失败、`RebuildOnGroupAbort` 或协调器关闭时严格销毁关闭）并用栈上 `[32]error` 承载 `publishResults`；将 `Node.IsLocalLeaderHashSlot` 切换至零分配标量 `RouteAuthorityHashSlot`，在 `ListRunnableMigrationTasks` 与 `node_meta_*_scan` 改用栈缓冲接入 `LocalLeaderSlotIDsInto` 与 `hashSlotsOfPhysicalSlotInto`，并在 `captureWriteProbeStatusPlan` 直接共享不可变 `table.HashToSlot` 且内联 `[256]uint64` `authorityEpochs`；为 `PreferredLeaderReconciler.Reconcile` 新增可选 `LeaderSummary` 零分配快路径（仅非首选本地主节点回落 `Status()`）并在 `attempts` 为空时跳过 `pruneAttempts` map 分配；在 `pkg/protocol/wkprotoenc` 引入 32 槽跨 GC `msgKeyScratchFreelist` 及 `>= 512 B` 2 的幂次容量对齐；新增 `App.currentPresenceAuthoritiesInto` 与 `InitialInto` 使 `presenceTouchWorker.tick()` 复用本地切片；在 `peerBatcher.publishCallbacks` 为超过 16 条的批次复用受 `b.mu` 保护、用后清零且 `cap <= 1024` 的 `publishKeys` 切片；将 `mediumPlanBackingSlots` 扩容至 `128`、`largePlanBackingSlots` 扩容至 `16` 并补充 `largePlanBackingPool` 溢出池，同时在 `channelappend.Router.resolvePending` 新增单频道快路径消除逐批 map 分配；并提取 `appendGenerationRequest` 经 `transport.AcquireRPCRequestBuffer` 与 `ownedBufferRPCNode.CallRPCOwnedBuffer` 复用 Presence 代际 RPC 请求与响应缓冲。

- Cut steady-state heap allocation and object-churn hotspots across gateway TCP outbound burst coalescing, empty hash-slot snapshot size hints, send-permission cohort overflow pooling, goroutine Prometheus metric collection, canonical `PING`/`PONG` decoding, inline diagnostics `RPCReference` storage, and Multi-Raft apply-pipeline queue recycling (`pkg/gateway/transport/gnet`, `pkg/db/meta`, `pkg/slot/proxy`, `pkg/goroutine`, `pkg/protocol/codec`, `internal/observability/diagnostics`, and `pkg/slot/multiraft`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add adaptive EventLoop outbound burst coalescing to live `gnet` `loopOutboundQueue` instances (`0 µs` immediate anchor on idle/sparse traffic, reusable `250 µs` timer + `16`-item threshold flush during sustained bursts, and zero-`AsyncWrite` `OnTraffic` piggyback draining strictly when `timerArmed && !anchorInFlight`, preserving per-connection FIFO order and clean `engineGroup` timer teardown); encode `MetaDB.slotSnapshotSizeHints` as `slotBytes + 1` so observed empty hash slots (`1`) distinguish from unobserved cold slots (`0`) and stop forcing permanent `refinedColdCap` multi-MiB snapshot buffer reallocations; add a `Store`-scoped `permissionMemberOverflowPool` `sync.Pool` in `pkg/slot/proxy` for burst excess beyond the 128-entry `Store`-local freelist (preserving the `<= 128` local cap and zeroing all `Store`/`ctx` references before spill); precompute sorted task descriptors and pool slots in `pkg/goroutine.Registry.New()` so `collectWithDescriptors` builds its single `[]goroutineFrozenMetric` slab directly from a stack-backed `[32]PoolStats` without calling `Registry.Snapshot()`; return immutable `canonicalPingPacket`/`canonicalPongPacket` singletons for zero-flag 1-byte `PING`/`PONG` frames in `WKProto.decodeFrame` (preserving fresh per-frame allocation for flagged non-canonical frames); embed `sendtrace.RPCReference` inline in `diagnostics.storedEvent` via `Store.recordWithRPCReference` and clone on `Query` rather than double-allocating on every recorded trace; and recycle retired non-closed `*applySlotQueue` structs on a bounded `applyPipeline.queueFree` freelist (`max 32`, `cap <= 64`, drained on `applyPipeline.close()`, never recycling closed queues so `waitQueueRetired` pointer-identity fencing remains intact). / 消除稳态消息链路中网关 TCP 出站突发合并、空槽位快照体积提示、发送权限成员溢出池、协程 Prometheus 指标直采、规范 `PING`/`PONG` 单例解码、诊断事件内联 `RPCReference` 及 Multi-Raft 应用队列复用 7 处堆分配与对象抖动热点（覆盖 `pkg/gateway/transport/gnet`、`pkg/db/meta`、`pkg/slot/proxy`、`pkg/goroutine`、`pkg/protocol/codec`、`internal/observability/diagnostics` 与 `pkg/slot/multiraft`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `pkg/gateway/transport/gnet` 为生产 `loopOutboundQueue` 启用自适应事件循环出站突发合并（空闲或稀疏写入保持 `0 µs` 立即锚点发送，持续突发时启用可复用 `250 µs` 定时器与 16 条阈值批量刷新，并在 `OnTraffic` 末尾于 `timerArmed && !anchorInFlight` 条件下零 `AsyncWrite` 顺带排空，严格保证单连接 FIFO 顺序与引擎停止时的定时器清理）；将 `MetaDB.slotSnapshotSizeHints` 编码为 `slotBytes + 1` 以区分已观测空槽位（`1`）与未观测冷槽位（`0`），彻底消除空 hash slot 导致 `hasColdHints` 长期为真进而反复触发 `refinedColdCap` 12+ MiB 快照缓冲重分配的问题；在 `pkg/slot/proxy` 为超出 128 槽 `Store` 本地自由链表的瞬时并发峰值补充 `Store` 级 `permissionMemberOverflowPool` `sync.Pool`（保持本地 `<= 128` 上限并在溢出前清零所有 `Store`/`ctx` 引用）；在 `pkg/goroutine.Registry.New()` 预计算有序任务描述符与池槽位，使 `collectWithDescriptors` 直接基于栈上 `[32]PoolStats` 生成单次连续 `[]goroutineFrozenMetric` slab 而不再调用 `Registry.Snapshot()`；在 `WKProto.decodeFrame` 中对零标志 1 字节规范 `PING`/`PONG` 帧返回不可变单例 `canonicalPingPacket`/`canonicalPongPacket`（带标志的非规范帧仍独立分配）；在 `internal/observability/diagnostics` 将 `sendtrace.RPCReference` 内联存入 `storedEvent`（`Store.recordWithRPCReference`）并仅在 `Query` 读路径克隆，消除写路径重复分配；并在 `pkg/slot/multiraft` 的 `applyPipeline` 新增有界 `queueFree` 自由链表（上限 32、任务切片容量 `<= 64`、`applyPipeline.close()` 时清空，且绝不回收已关闭队列以守住 `waitQueueRetired` 指针身份围栏）。

- Cut steady-state heap allocation and object-churn hotspots across automatic Slot compaction snapshots, untraced commit-cohort bookkeeping, unbudgeted inbound RPC contexts, channel-reactor due scheduling, runtime-meta k-way scans, goroutine Prometheus scraping, group recipient plan sizing, and diagnostics key indexes (`pkg/db/meta`, `pkg/raftlog`, `pkg/slot/fsm`, `pkg/slot/multiraft`, `pkg/db/internal/commit`, `pkg/transport/internal/conn`, `pkg/channel/reactor`, `pkg/cluster`, `pkg/goroutine`, `internal/runtime/channelappend`, and `internal/observability/diagnostics`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: reuse a bounded `Runtime`-scoped compaction snapshot buffer pool (`max 2`, `<= 16 MiB`, drained on `Runtime.Close()`) via `PinnedHashSlotSnapshot.ExportWithPrefixInto` / `ReusablePinnedSnapshot.MaterializeWithPrefixInto` gated by fail-safe `NonRetainingSnapshotStorage` (implemented on `*raftlog.pebbleStore`); avoid heap-escaping `rpctrace.CommitCohortRef` on untraced batches in `requestBatch.beginCohort`; add a bounded `Conn.queueCtxPool` for unbudgeted `inboundQueueContext.FinishReusable()` (retiring cleanly on `Done()`, `WatchQueueCancellation`, `CancelInbound`, active watchers, or connection close); replace `container/heap` on `reactor.dueScheduler` with a concrete typed binary min-heap; expand `scanChannelRuntimeMetaSlotPageEach`'s stack merge-stream array from `16` to `32` with stack-backed `hashSlotsOfPhysicalSlotInto`; emit `pkg/goroutine.Registry` Prometheus metrics from a single contiguous per-scrape `[]goroutineFrozenMetric` slab; round `recipientPlanBacking` recipient/target slice capacities to powers of two and raise `mediumPlanBackingSlots` from `32` to `64`; and store up to `4` event IDs inline inside `boundedKeySlot` in `diagnostics.boundedKeyIndex` before promoting to a reusable `extra` slice. / 消除稳态消息链路中自动 Slot 快照压缩缓冲、无追踪提交批次逃逸、无预算入站 RPC 上下文、频道 Reactor 定时堆、运行时元数据扫描栈、协程 Prometheus 抓取、群发投递计划容量对齐及诊断键索引中的 8 处堆分配与对象抖动热点（覆盖 `pkg/db/meta`、`pkg/raftlog`、`pkg/slot/fsm`、`pkg/slot/multiraft`、`pkg/db/internal/commit`、`pkg/transport/internal/conn`、`pkg/channel/reactor`、`pkg/cluster`、`pkg/goroutine`、`internal/runtime/channelappend` 与 `internal/observability/diagnostics`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `multiraft.Runtime` 引入有界自动压缩快照缓冲池（上限 2 个、`<= 16 MiB`、`Runtime.Close()` 清理），经 `PinnedHashSlotSnapshot.ExportWithPrefixInto` 与 `ReusablePinnedSnapshot.MaterializeWithPrefixInto` 接入并受默认不复用（fail-safe）的 `NonRetainingSnapshotStorage`（由 `*raftlog.pebbleStore` 实现）保护；修复 `requestBatch.beginCohort` 在未追踪批次中 `rpctrace.CommitCohortRef` 无条件逃逸至堆的问题；在 `transport.Conn` 为无预算 `inboundQueueContext` 补充有界 `queueCtxPool` 与 `FinishReusable()`（观察 `Done()`、`WatchQueueCancellation`、`CancelInbound`、未注销 watcher 或连接关闭时严格淘汰不复用）；将 `reactor.dueScheduler` 由 `container/heap` 替换为强类型二叉最小堆消除 `dueItem` 接口装箱；将 `scanChannelRuntimeMetaSlotPageEach` 栈上归并流数组由 `16` 扩容至 `32` 并配栈上 `hashSlotsOfPhysicalSlotInto` 覆盖默认 `256/12` 拓扑；将 `pkg/goroutine.Registry` Prometheus 抓取改为单次连续 `[]goroutineFrozenMetric` slab 发送消除逐指标装箱与写入分配；对 `recipientPlanBacking` 的接收者与目标切片采用 2 的幂次容量对齐并将 `mediumPlanBackingSlots` 由 `32` 提升至 `64`；并在 `diagnostics.boundedKeyIndex` 的 `boundedKeySlot` 中内联最多 4 条事件 ID，超出时再晋升至可复用 `extra` 切片以消除高基数键的逐键切片分配。

- Cut steady-state heap allocation and object-churn hotspots across gateway TCP outbound batching, send-permission cohort cancel notification, transport/encoder/recipient GC-surviving freelists, presence batch routing, background metadata scanners, and skewed cold snapshot exports (`pkg/gateway/transport/gnet`, `pkg/slot/proxy`, `pkg/slot/multiraft`, `pkg/transport/internal/buffer`, `pkg/gateway/protocol/wkproto`, `internal/runtime/channelappend`, `internal/infra/cluster`, `pkg/cluster`, `pkg/cluster/channels`, `internal/runtime/messageupdates`, `internal/runtime/persondirectory`, and `pkg/db/meta`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: coalesce concurrent TCP outbound writes sharing a `gnet` `EventLoop` onto a single `HighPriority` `AsyncWrite` anchor with per-EventLoop `loopOutboundQueue` draining (preserving strict per-connection FIFO order, `loopClosed` fencing, sibling anchor-error recovery, and a `256`-item per-turn fairness yield); upgrade `cohortExecContext` with a bounded inline multi-token cancel notifier (`InstallLocalTimerNotifyToken`/`DetachLocalTimerNotifyToken`) and wire token-notify preference into `multiraft.ReadBarrier`/`ReadBarriersInto` so concurrent local barriers and remote RPC fanouts avoid `Done()` channel allocations and recycle `cohortExecContext`; add bounded GC-surviving freelists to `buffer.SlabPool` size classes, `wkproto` `encodeBuffer`/`sealedRecv` buffers (`<= 4 KiB`), and `channelappend` small/medium recipient dispatch scratches and plan backings; route `PresenceAuthorityClient.ResolveRouteTargets` through `RouteAuthoritiesPartialInto` with stack/pooled scratch buffers to skip placement-slice clones; add `ListRepairScannerRuntimeMetaPageInto`, pooled k-way merge chunk buffers, and `LocalLeaderHashSlotsInto` wired into `RepairScanner`, `messageupdates.Worker`, and `persondirectory.Projector`; and use rolling-average hash-slot boundary pre-growth in cold multi-hashSlot `exportHashSlotSnapshot` exports to prevent chained slice doublings on skewed hash slots. / 消除稳态消息链路中网关 TCP 出站批量提交、发送权限队列多令牌取消通知、传输/编码/接收者跨 GC 自由链表、Presence 批量路由、后台元数据扫描与偏斜冷快照导出中的 6 处堆分配与对象抖动热点（覆盖 `pkg/gateway/transport/gnet`、`pkg/slot/proxy`、`pkg/slot/multiraft`、`pkg/transport/internal/buffer`、`pkg/gateway/protocol/wkproto`、`internal/runtime/channelappend`、`internal/infra/cluster`、`pkg/cluster`、`pkg/cluster/channels`、`internal/runtime/messageupdates`、`internal/runtime/persondirectory` 与 `pkg/db/meta`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `pkg/gateway/transport/gnet` 为同一 `gnet` `EventLoop` 下的 TCP 连接新增 `loopOutboundQueue` 事件循环级出站合并（将并发写合并为单次 `HighPriority` `AsyncWrite` 锚点并在事件循环内直写，严格保持单连接 FIFO 顺序、`loopClosed` 关断围栏、锚点异常时的兄弟连接恢复与单轮 256 条公平让出）；在 `pkg/slot/proxy` 为 `cohortExecContext` 升级内联多令牌取消通知（`InstallLocalTimerNotifyToken`/`DetachLocalTimerNotifyToken`）并在 `multiraft.ReadBarrier`/`ReadBarriersInto` 优先接入，消除多 Leader 并发扇出时的 `Done()` 通道分配并恢复 `cohortExecContext` 完整复用；为 `buffer.SlabPool` 分桶、`wkproto` 编码/加密缓冲（`<= 4 KiB`）及 `channelappend` 小/中型群发 scratch 与投递计划缓冲补充有界跨 GC 自由链表以消除 GC 周期后的重建抖动；让 `PresenceAuthorityClient.ResolveRouteTargets` 优先通过栈/池化缓冲调用 `RouteAuthoritiesPartialInto` 跳过副本列表克隆；新增 `ListRepairScannerRuntimeMetaPageInto`、多路归并分片缓冲池与 `LocalLeaderHashSlotsInto` 并接入 `RepairScanner`、`messageupdates.Worker` 与 `persondirectory.Projector`；并在冷多槽位 `exportHashSlotSnapshot` 导出中采用滚动均值槽位边界预扩容，避免首个槽位偏小时在 `appendSlotSnapshotEntry` 内触发多轮倍增拷贝。

- Cut steady-state heap allocation hotspots across Channel-Leader payload recycling, `/metrics` gzip scraping, send-permission cohort pooling, quorum replication callback buffers, and presence expiry buckets (`pkg/protocol/codec`, `pkg/gateway`, `internal/access/gateway`, `internal/access/node`, `pkg/channel`, `pkg/channel/reactor`, `pkg/channel/replication`, `pkg/channel/service`, `pkg/cluster`, `internal/contracts/channelappend`, `internal/infra/cluster`, `internal/usecase/message`, `internal/usecase/mqttsession`, `internal/runtime/channelappend`, `internal/runtime/delivery`, `internal/runtime/presence`, `internal/app`, `pkg/metrics`, and `pkg/slot/proxy`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: introduce ref-counted `PayloadLease` ownership spanning gateway `pooledSend*` slabs (lock-free packed `frameHeld + refcount` `atomic.Uint32` state with bumped hot bucket caps), bounded GC-surviving size-classed `nodePayloadSlab` (`AcquireNodePayloadSlab`) on `ChannelAppend` RPC decoding, `durableRound` (holding its own ref until quorum AND deferred trailing-follower replication finish on durable outcomes), `committedPostCommit`, and `delivery.Runtime` plan releases (gated end-to-end by fail-safe capability checks across `SupportsPayloadLease`, `DoesNotRetainPersistAfterPayload`, `SupportsBorrowedPayload`, `DoesNotRetainDeliveryPayload`, and `ClonesOfflinePayload`, and cleared on `NoPersist` and before-send hooks); wrap `pkg/metrics.Registry.Handler()` with a bounded GC-surviving `*gzip.Writer` freelist (`DisableCompression: true` on `promhttp`) to eliminate per-scrape `flate.NewWriter` allocations; decouple `sendPermissionCohort.execCtx` (`*cohortExecContext` + `permissionExecCtxPool`) in `pkg/slot/proxy` so the 64-slot `sendPermissionCohort` recycles even after remote RPCs observe `ctx.Done()`; raise `peerBatcher.callbackReady` retain capacity from `64` to `1024`; and recycle `expiryBucket` structs on a per-slot bounded freelist in `internal/runtime/presence`. / 消除稳态消息链路中 Channel Leader 载荷 slab 复用、`/metrics` gzip 抓取、发送权限队列回收、法定人数回调队列与 Presence 过期桶中的 5 处堆分配热点（覆盖 `pkg/protocol/codec`、`pkg/gateway`、`internal/access/gateway`、`internal/access/node`、`pkg/channel`、`pkg/channel/reactor`、`pkg/channel/replication`、`pkg/channel/service`、`pkg/cluster`、`internal/contracts/channelappend`、`internal/infra/cluster`、`internal/usecase/message`、`internal/usecase/mqttsession`、`internal/runtime/channelappend`、`internal/runtime/delivery`、`internal/runtime/presence`、`internal/app`、`pkg/metrics` 与 `pkg/slot/proxy`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：引入引用计数 `PayloadLease` 贯穿网关 `pooledSend*` slab（以单 `atomic.Uint32` 无锁打包 `frameHeld + refcount` 并扩容热桶上限）、`ChannelAppend` RPC 解码有界跨 GC 按大小类分桶的 `nodePayloadSlab`（`AcquireNodePayloadSlab`）、`durableRound`（在持久提交下持有独立引用直至法定人数与延迟尾随副本全部完成）、`committedPostCommit` 与 `delivery.Runtime` 投递计划释放（端到端受 `SupportsPayloadLease`、`DoesNotRetainPersistAfterPayload`、`SupportsBorrowedPayload`、`DoesNotRetainDeliveryPayload` 与 `ClonesOfflinePayload` 默认不回收门控保护，并在 `NoPersist` 与发送前钩子路径清空）；在 `pkg/metrics.Registry.Handler()` 以有界跨 GC `*gzip.Writer` 自由链表替代 `promhttp` 易被 GC 清空的 `sync.Pool` 消除每次抓取的 `flate.NewWriter` 分配；在 `pkg/slot/proxy` 将 `sendPermissionCohort.execCtx` 拆分为可独立淘汰的 `*cohortExecContext`（配 `permissionExecCtxPool`），使 64 槽 `sendPermissionCohort` 在远端 RPC 观察 `ctx.Done()` 后仍可安全复用；将 `peerBatcher.callbackReady` 保留上限由 `64` 提升至 `1024`；并在 `internal/runtime/presence` 为每个 `authoritySlot` 引入有界 `expiryBucket` 自由链表实现 0 分配复用。

- Cut steady-state heap allocation hotspots across Slot ReadBarrier wave pacing, encrypted SEND `MsgKey` decoding, pooled `RECVACK` recycling, `sendtrace` channel-key caching, send-permission cohort/reply decoding, quorum exchange string interning, and Prometheus scrape collectors (`pkg/slot/multiraft`, `pkg/protocol/codec`, `pkg/gateway`, `internal/access/gateway`, `pkg/observability/sendtrace`, `pkg/slot/proxy`, `pkg/channel/replication`, and `pkg/metrics`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add single-dip hysteresis (`readWaveQuietStreak`) to synchronized cross-Slot `ReadBarrier` wave pacing so sustained concurrent traffic stays phase-locked across Poisson 1-envelope dips while idle and sequential callers keep the 0 ms fast path; add `RawSendFrame.PopulateSendPacketWithoutMsgKey` on the internal post-validated pooled encrypted SEND path (keeping `Decode`/`DecodeInto` untouched) and bounded GC-surviving `DecodeRecvackPooled` recycling gated by fail-safe `SynchronousRecvackHandler.DoesNotRetainRecvack`; upgrade `sendtrace.channelKeyCache` to a lock-free 4-way set-associative cache (`16384 × 4 = 65,536` entries) with Murmur3 finalization; inline full `sendPermissionCohortMaxCalls` (`64`) members inside `Store`-pooled `sendPermissionCohort` structs and wire `readInternedReadString` for reply `ChannelID`/`UID` fields in `decodeSendPermissionReplyJSONInto`; expand `exchangeChannelKeyInternTable`/`exchangeFromUIDInternTable` to `16384 × 4` slots; and pack `runtimePressureQueueCollector` frozen gauges into a single per-scrape contiguous slab with embedded `dto.Gauge` while replacing per-scrape maps/sorts in `appendChannelRuntimePromotedFamilies` with cached promoted name pointers and linear sorted merging. / 进一步消除稳态消息链路中 Slot `ReadBarrier` 波次抖动、加密 SEND `MsgKey` 冗余拷贝、`RECVACK` 封包分配、`sendtrace` 频道键缓存冲突、发送权限队列与回包解码、法定人数复制字符串驻留以及 Prometheus 指标抓取中的 7 处堆分配热点（覆盖 `pkg/slot/multiraft`、`pkg/protocol/codec`、`pkg/gateway`、`internal/access/gateway`、`pkg/observability/sendtrace`、`pkg/slot/proxy`、`pkg/channel/replication` 与 `pkg/metrics`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在跨 Slot 同步 `ReadBarrier` 波次调度引入单次静默迟滞（`readWaveQuietStreak`），避免持续并发流量因偶发单信封泊松波谷脱离 6 ms 相位锁定，同时严格保持空闲/顺序调用 0 ms 直通路径；在已完成 `ValidateRawSendWithCrypto` 校验的内部池化加密 SEND 解码路径使用 `PopulateSendPacketWithoutMsgKey` 跳过下游不消费的 `MsgKey` 字符串拷贝（公开 `Decode`/`DecodeInto` 保持不变），并基于默认不回收（fail-safe）的 `SynchronousRecvackHandler` 接口通过有界跨 GC 池复用 `RECVACK` 帧；将 `sendtrace.channelKeyCache` 升级为带 Murmur3 混合的无锁 4 路组相联缓存（`16384 × 4 = 65,536` 槽位）；将 `sendPermissionCohort.inlineMembers` 扩展至完整的 `sendPermissionCohortMaxCalls`（64）槽位消除成员切片分配，并在 `decodeSendPermissionReplyJSONInto` 中为回包 `ChannelID`/`UID` 接入 `readInternedReadString`；将复制编解码 `ChannelKey`/`FromUID` 驻留表扩容至 `16384 × 4`；同时将 `runtimePressureQueueCollector` 冻结仪表合并为单次抓取连续 slab（内嵌 `dto.Gauge`）并在 `appendChannelRuntimePromotedFamilies` 中采用缓存别名指针与线性有序归并消除每次抓取的 map 与排序开销。

- Cut steady-state heap allocation hotspots across gateway SEND packet slabs, send-permission metadata batching, Pebble SSTable write buffering, gateway TraceID generation, message small-span exact appends, and cold multi-hashSlot metadata snapshot exports (`pkg/protocol/codec`, `pkg/gateway`, `internal/access/gateway`, `internal/contracts/channelappend`, `internal/runtime/channelappend`, `internal/usecase/message`, `internal/usecase/plugin`, `pkg/slot/proxy`, `pkg/db/internal/engine`, `pkg/db/message`, and `pkg/db/meta`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add bounded size-classed GC-surviving pooled `SendPacket` slabs (`AcquirePooledSendPacketSlab`, `RawSendFrame.MaterializePooled`) wired through `wkproto`/`wsmux` `DecodeIntoWithReleasers`, fail-safe `FrameReleaseControl`, `SendBatchItemResult.PayloadNotRetained`, and `OptionalSendHookActivity` (`plugin.App.HasActiveSendHook`) so remote-forwarded and pre-append-rejected SENDs recycle their decoded slab strictly after both handler completion and ordered publication/observation finish while local-authority, `NoPersist`, active plugin, and webhook-hooked SENDs remain permanently unrecycled; move `sendPermRouteScratch` onto a Store-owned GC-surviving freelist drained in `CloseSendPermissionReads` with embedded envelope execution state eliminating per-batch worker closure allocations; replace global GC-evicted `sync.Pool` in `bufferedTableFS` with an instance-owned bounded freelist drained on `DB.Close`; embed `traceIDBatchGenerator` raw/hex arrays inline with 64-ID slabs and a bounded GC-surviving freelist to eliminate `crypto/rand` stack escapes; scan `combined.proposals`/`combined.entries` directly for small (`<= 8` items) multi-item exact append spans in `storeAppendBatchOwner` to avoid Go map indirect value-box allocations; and refine cold multi-hashSlot `exportHashSlotSnapshot` capacity once after observing the first non-empty hash slot to avoid chained multi-MiB slice doublings. / 消除稳态消息链路中网关 SEND 封包 slab、发送权限批量查询、Pebble SSTable 写缓冲、TraceID 批量生成、消息小跨度精确追加与冷多槽位元数据快照导出 6 处稳态堆分配热点（覆盖 `pkg/protocol/codec`、`pkg/gateway`、`internal/access/gateway`、`internal/contracts/channelappend`、`internal/runtime/channelappend`、`internal/usecase/message`、`internal/usecase/plugin`、`pkg/slot/proxy`、`pkg/db/internal/engine`、`pkg/db/message` 与 `pkg/db/meta`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：新增按 Go 大小类精确对齐的有界跨 GC `SendPacket` slab 池（`AcquirePooledSendPacketSlab`、`RawSendFrame.MaterializePooled`），经 `wkproto`/`wsmux` 的 `DecodeIntoWithReleasers`、默认不回收（fail-safe）的 `FrameReleaseControl`、`SendBatchItemResult.PayloadNotRetained` 与 `OptionalSendHookActivity`（`plugin.App.HasActiveSendHook`）打通，使跨节点转发与前置拦截的 SEND 在业务处理、有序回包与观测全部结束后安全复用已解码 slab，而本地权威落盘、`NoPersist` 及激活插件/Webhook 钩子的消息绝不回收；将 `sendPermRouteScratch` 迁移至 `Store` 持有并在 `CloseSendPermissionReads` 释放的跨 GC 自由链表，内联多信封并行执行参数消除每批闭包分配；将 `bufferedTableFS` 写缓冲从易被 GC 清空的全局 `sync.Pool` 改为实例有界自由链表并在 `DB.Close` 释放；将 `traceIDBatchGenerator` 随机/十六进制数组内联进结构体并升级为 64-ID 跨 GC 批量池，消除 `crypto/rand` 栈逃逸；在 `storeAppendBatchOwner` 中对 `<= 8` 条的小跨度精确追加直接线性扫描 `combined.proposals`/`combined.entries`，消除 Go map 间接值装箱分配；并在冷多槽位 `exportHashSlotSnapshot` 观测首个非空 hash slot 大小后一次性补足剩余槽位预分配容量，避免多轮 MiB 级切片倍增拷贝。

- Cut four high-volume steady-state and cold-burst heap allocation hotspots across Slot Multi-Raft storage cloning, cluster proposal envelopes, subscriber command encoding, and MetaDB batch commits (`pkg/slot/multiraft`, `pkg/cluster/propose`, `pkg/cluster`, `pkg/slot/fsm`, and `pkg/db/meta`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: reuse freshly-detached immutable `MsgStorageAppend.Entries` sub-slices (full-slice capacity isolated, never sharing pooled `applyDataSlab`) across matching follower `MsgApp` responses in `cloneStorageMessageWithSlab`, raise `inlineStorageEntriesCap` from `4` to `8`, and round `applyDataSlab` growth up to power-of-2 within `64 KiB`; add `propose.DecodePayloadView`, optional `propose.DirectSlotRuntime` (implemented by `defaultSlotProposer`), and optional `propose.DirectForwardClient` (implemented by `NetworkForwardClient`) plus allocation-free `route.Leader`-first candidate iteration so local Slot proposals skip `EncodePayload`/`DecodePayload` completely (`0 allocs/op` in `propose.Service`), remote forwards pack the v3 forward frame in one buffer allocation, and `defaultSlotProposer` eliminates duplicate `DecodePayload` clones; rewrite `fsm.encodeStringSet` and `encodeSubscribersCommand` to avoid `strings.Join` intermediate strings, skip sorting copies on already-sorted unique UIDs, and write directly into one exact-size command buffer; and in `pkg/db/meta`, remove redundant value clones in `Table.stagePutIndexEntries` (`engine.Batch.Set` already copies into Pebble), add a bounded GC-surviving slice-buffer freelist (`metaBatchBufs`, drained on `MetaDB.Close()`, never pooling `*Batch` pointers so closed batches stay unusable), and reuse single-goroutine `batchCommitState` key/PK/index/value-slab scratches across `applyEnsurePersonDirectoryTaskOp`, `stageChannelWithState`, and `applyEnsureUserChannelMembershipOp`. / 消除 Slot Multi-Raft 存储消息克隆、集群提案封包、订阅者命令编码与 MetaDB 批量提交中的 4 处高频堆分配热点（覆盖 `pkg/slot/multiraft`、`pkg/cluster/propose`、`pkg/cluster`、`pkg/slot/fsm` 与 `pkg/db/meta`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `cloneStorageMessageWithSlab` 中对已独立分离的不可变 `MsgStorageAppend.Entries` 按全切片容量隔离共享给匹配的副本 `MsgApp` 响应（严禁共享池化 `applyDataSlab`），将 `inlineStorageEntriesCap` 从 `4` 提升至 `8` 并将 `applyDataSlab` 按 2 的幂次对齐扩容（上限 `64 KiB`）；在 `pkg/cluster/propose` 新增只读零拷贝 `DecodePayloadView`、可选 `DirectSlotRuntime`（由 `defaultSlotProposer` 实现）与 `DirectForwardClient`（由 `NetworkForwardClient` 实现），并改为无分配优先尝试 `route.Leader`，使本地提案彻底省去 `EncodePayload`/`DecodePayload` 往返拷贝（`propose.Service` 降至 `0 allocs/op`）、远端转发单次分配打包 v3 帧、且 `defaultSlotProposer` 消除重复解码拷贝；重写 `fsm.encodeStringSet` 与 `encodeSubscribersCommand`，对已有序去重列表免拷贝、消除 `strings.Join` 中间字符串并单次定长直写命令缓冲；在 `pkg/db/meta` 移除 `Table.stagePutIndexEntries` 中已被 Pebble 拷贝的冗余 `value` 克隆，为 `MetaDB` 新增有界跨 GC 批量切片缓冲池（`metaBatchBufs`，`MetaDB.Close()` 时释放，不池化 `*Batch` 指针本身以守住关闭后不可用语义），并在 `applyEnsurePersonDirectoryTaskOp`、`stageChannelWithState` 与 `applyEnsureUserChannelMembershipOp` 中复用单协程 `batchCommitState` key/PK/索引键/value-slab 缓冲以消除逐条栈逃逸。

- Eliminate four remaining steady-state hot-path heap allocation sources across person-directory scanning, Slot FSM batch codecs, foreground Slot peer lookups, and offline-delivery recipient sizing (`pkg/db/meta`, `pkg/slot/fsm`, `pkg/cluster`, `internal/infra/cluster`, `internal/runtime/persondirectory`, `internal/runtime/delivery`, and `internal/app`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add `ListPersonDirectoryTaskPageInto` (`Shard`/`ShardStore`) and `Node.ScanPersonDirectoryTaskPageInto` wired via `clusterinfra.NewBufferedPersonDirectoryTaskSource` so `persondirectory.Projector` reuses and clears one single-owner `pageBuf` slice and `selected` map across hash-slot scans (avoiding `scanPrimaryInto` row-slice allocations and `KeyParts` cursor clones while keeping external `*cluster.Node` decorators untouched); rewrite `EncodeAdmitPersonDirectoryTaskBatchCommandChecked`, `EncodeEnsureUserChannelMembershipBatchCommandChecked`, `EncodeUpsertUserChannelMembershipBatchCommandChecked`, `EncodeCompletePersonDirectoryTaskBatchCommandChecked`, `EncodeCreateChannelRuntimeMetaBatchCommandChecked`, `EncodeUpsertChannelRuntimeMetaCommand`, and `EncodeCreateChannelRuntimeMetaBatchResult` to precompute exact byte sizes and append directly into a single pre-sized buffer without per-entry temporary slices, add value-returning `decodeUpsertChannelRuntimeMetaValue` packing `Replicas`/`ISR` into one full-slice-isolated uint64 allocation, and validate canonical batch bytes via a bounded pooled scratch slice without double-encoding or copying the input payload; cache immutable full-slice-isolated `[]multiraft.NodeID` peer views on `cluster.Node` keyed by the current `*routing.Table` pointer so steady `PeersForSlot` calls run at `0 allocs/op`; and size `appendOfflineUIDs` directly on the first offline recipient (`min(maxOffline, maxPooledPlanResults)` on reusable scratches and exact single-target bounds on retaining observers) to avoid progressive `2→4→…→512` slice doubling while keeping all-online deliveries zero-alloc. / 消除单聊目录扫描、Slot FSM 批量编解码、前景 Slot 副本查询与离线投递列表扩容中的 4 处稳态堆分配热点（覆盖 `pkg/db/meta`、`pkg/slot/fsm`、`pkg/cluster`、`internal/infra/cluster`、`internal/runtime/persondirectory`、`internal/runtime/delivery` 与 `internal/app`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `Shard`/`ShardStore` 新增 `ListPersonDirectoryTaskPageInto` 并在 `cluster.Node` 新增 `ScanPersonDirectoryTaskPageInto`，经 `clusterinfra.NewBufferedPersonDirectoryTaskSource` 接入 `persondirectory.Projector`，使单扫描协程跨 hash-slot 复用并即时清零单一 `pageBuf` 切片与 `selected` map（免去 `scanPrimaryInto` 每页结果切片分配与游标 `KeyParts` 克隆，且不破坏嵌入 `*cluster.Node` 的外部装饰器）；将 5 个 Slot FSM 批量命令编码器及 `EncodeUpsertChannelRuntimeMetaCommand`、`EncodeCreateChannelRuntimeMetaBatchResult` 改为精确预估总字节数并单次定长直写（零逐项临时切片、零扩容），新增值返回 `decodeUpsertChannelRuntimeMetaValue` 将 `Replicas`/`ISR` 合并为单次全切片容量隔离分配（消除逐项命令装箱与双切片分配），并用有界池化字节 scratch 完成规范线字节校验（零二次规范化与原包拷贝）；在 `cluster.Node` 上按不可变 `*routing.Table` 指针原子缓存全切片隔离的 `[]multiraft.NodeID` 视图使稳态 `PeersForSlot` 降至 `0 allocs/op`；并优化 `appendOfflineUIDs` 首次离线写入的初始容量（可复用 scratch 按 `min(maxOffline, maxPooledPlanResults)`、保留型观察者按单目标已知离线数直配），消除小群切大群时的 `2→4→…→512` 渐进倍增且维持全在线投递零分配。

- Make GC-surviving hot-path scratch/slab freelist resets strictly `O(len)`, size freelist capacity to real worker concurrency, and tighten pooled delivery/presence slice caps (`internal/runtime/delivery`, `internal/infra/delivery`, `internal/infra/cluster`, and `pkg/db/message`) with zero `unsafe` and zero breaking changes: replace `clear(s[:cap(s)])` with `clear(s)` on retained slices, drop oversized backing arrays directly without memzeroing discarded buffers, preserve zero-tail pointer hygiene across multi-owner reuse, multi-class batches, `alreadyDurable`/error paths, and panic recovery, raise freelist capacity from `64` to `256` to prevent steady-state overflow churn under concurrent store-append (`167+` peak in-flight) and recipient-delivery bursts, guard power-of-2 capacity rounding on `dst != nil` so one-shot `nil` callers keep exact slice sizing, and cap GC-surviving delivery/presence scratch slices at `1024` groups / `2048` routes. / 将跨 GC 热路径 scratch/slab freelist 的释放清零收敛为严格 `O(len)`、按实际工人并发峰对齐池容量并收紧投递与 Presence 池化切片上限（覆盖 `internal/runtime/delivery`、`internal/infra/delivery`、`internal/infra/cluster` 与 `pkg/db/message`，零 `unsafe`、无破坏性变更）：保留切片由 `clear(s[:cap(s)])` 改为仅清零已用区间的 `clear(s)`，超限切片直接置 `nil` 丢弃而不浪费 CPU 清零待回收内存，并在多 Owner 复用、多提交类别混批、`alreadyDurable`/错误分支及 panic 恢复路径完整守住尾零不变量与零悬空指针；将 4 处 freelist 容量由 `64` 提升至 `256` 以覆盖存储提交（实测并发峰 `167`）与在线投递并发波峰、消除稳态溢出丢弃与重复分配；仅在复用缓冲区（`dst != nil`）时执行 2 的幂次容量对齐以免一次性 `nil` 调用过度预留；同时将跨 GC 投递与 Presence scratch 容量上限收紧至 `1024` 组 / `2048` 路由。

- Cut steady-state heap allocations and GC pressure across quorum replication, message-DB batch commits, online-delivery presence lookups, and metadata membership batches (`pkg/channel/replication`, `pkg/db/message`, `internal/infra/delivery`, `internal/infra/cluster`, `internal/runtime/delivery`, and `pkg/db/meta`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: defer `quorumChannel.retainedIndex` map allocation until a Channel exceeds 16 distinct commits (using a map-free linear scan for `<= 16` commands while keeping empty installed Channels zero-alloc, growing `retainedRing` in stepped capacities starting at 4, and sizing the promoted map to a 32-slot table hint) and pool `ExchangeProbe` request copies in `peerDrainScratch.probeCopies`; replace GC-cleared `sync.Pool`s and exact-length slice growth for `appendBatchSlab`, `appendBatchScratch`, `commitOwnership` (`mutationsBuf`/`pinsBuf`), `planProcessScratch`, `presenceLookupScratch`, and `presenceLeaderBatchScratch` with bounded GC-surviving freelists (`max 64`) and power-of-2 capacity rounding (preserving oversized drop limits and lifecycle drain on `Close`/`Stop`); and introduce `stageUserChannelMembershipWithPK` so batch membership ensure/upsert/mutate operations reuse their existing primary-key slice and single encoded row value without duplicate encoding or PK allocation. / 降低法定人数复制、消息存储批量提交、在线投递 Presence 查询与元数据成员批次的稳态堆分配与 GC 压力（覆盖 `pkg/channel/replication`、`pkg/db/message`、`internal/infra/delivery`、`internal/infra/cluster`、`internal/runtime/delivery` 与 `pkg/db/meta`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `quorumLog.remember` 中将 `retainedIndex` map 延迟至单频道超过 16 条不重复提交后再按需创建（`<= 16` 条走零 map 分配线性扫描，空安装频道仍保持零额外内存，`retainedRing` 从 4 槽起步按倍步进扩容，晋升 map 按 32 槽表提示 `28` 规避 128 槽悬崖），并在 `peerDrainScratch` 中复用 `probeCopies` 切片消除 `ExchangeProbe` 逐项堆逃逸；将 `appendBatchSlab`、`appendBatchScratch`、`commitOwnership`（`mutationsBuf`/`pinsBuf`）、`planProcessScratch`、`presenceLookupScratch` 与 `presenceLeaderBatchScratch` 由易被 GC 清空的 `sync.Pool` 与精确长度扩容替换为有界跨 GC freelist（上限 64、保留超限丢弃与 `Close`/`Stop` 清理）及 2 的幂次容量对齐；并新增 `stageUserChannelMembershipWithPK` 使成员批量 `Ensure`/`Upsert`/变更复用既有主键切片与单次编码行值，消除重复编码与主键分配。

- Consolidate inter-node transport connections by traffic class, remove redundant transport scheduler wakes/locks, recycle Slot Raft storage-pipeline queue slices, and upgrade the lock-free person channel ID cache to 2-way set-associative (`pkg/cluster/net`, `pkg/transport/internal/sched`, `pkg/transport/internal/conn`, `pkg/slot/multiraft`, and `pkg/protocol/channelid`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: map `serviceShardKey` cleanly into isolated traffic classes—Raft consensus (`slot 0`), bulk log pulls (`slot 1`), control/propose (`slot 2`), bounded hot foreground message-path RPCs (`slot 3`), and large admin/backup/history streams (`slots 4..15`)—reducing active peer TCP sockets and `conn_read`/`conn_write` goroutines while enabling natural zero-sleep write/read batching across hot RPCs; gate `TypedScheduler.Enqueue`'s `cond.Signal()` on `s.waiters > 0` and add `WaitBatchIntoStatus` so `Conn.writeLoop` skips redundant `NextBatchInto` mutex acquisitions when `WriteBatchMaxWait == 0` and the queue is already drained; recycle per-Slot `storagePipeline` Ready queue slices through a bounded `queueFree` list with in-place tail compaction (`0 allocs/op`, cleared on `close()`); and make `personChannelCache` 2-way set-associative (`16384 × 2` lock-free atomic pointers) so colliding hot person pairs coexist at `0 allocs/op`. / 按流量类别收敛节点间传输连接、消除传输调度器冗余唤醒与二次加锁、复用 Slot Raft 存储流水线队列切片并将无锁单聊频道 ID 缓存升级为 2 路组相联（覆盖 `pkg/cluster/net`、`pkg/transport/internal/sched`、`pkg/transport/internal/conn`、`pkg/slot/multiraft` 与 `pkg/protocol/channelid`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：将 `serviceShardKey` 规范划分为互不干扰的流量分片——Raft 共识（slot 0）、大块日志拉取（slot 1）、控制面与提案（slot 2）、热路径消息 RPC（slot 3）及大包备份/运维/历史读（slot 4..15），在零额外等待延迟（`WriteBatchMaxWait == 0`）下显著降低活跃 peer TCP 连接与读写协程数并提升热 RPC 自然读写合批率；在 `TypedScheduler.Enqueue` 中仅当 `s.waiters > 0` 时触发 `cond.Signal()`，并新增 `WaitBatchIntoStatus` 使 `Conn.writeLoop` 在队列已空且未启用合批等待时跳过冗余的二次加锁；在 `storagePipeline` 中通过有界 `queueFree` 与就地尾部压缩复用每 Slot 队列切片（稳态 `0 allocs/op`，`close()` 时清理）；并将 `personChannelCache` 升级为 `16384 × 2` 无锁 2 路组相联缓存以消除热单聊频道碰撞分配（`0 allocs/op`）。

- Skip redundant `slot channel metadata` RPCs on mutable-channel sends and cut inter-node transport read/write syscall overhead (`internal/contracts/channelappend`, `internal/usecase/message`, `internal/runtime/channelappend`, `internal/infra/cluster`, `pkg/transport/wire`, and `pkg/transport/internal/conn`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: attach origin-only `AuthoritativeChannelMetadata` (`Large`, `SubscriberMutationVersion`) from the already-executed fresh `ReadSlotBarrier`-fenced `PermissionReadChannel` read to `SendBatchItem` (cleared whenever a before-send hook mutates the target and ignored on route retries) so `Router` + `ChannelAppendClient.ResolveAppendAuthorityWithMetadata` skip redundant `GetChannelMetadataAuthoritative` RPCs on initial mutable-channel send attempts; add `wire.WriteFramesWithScratchAndBuffer` (`smallWriteCoalesceMaxBytes = 8 KiB`) in `transport.Conn.writeOutboundBatch` to coalesce small RPC frame batches into one reusable contiguous `w.Write` buffer instead of scatter-gather `syscall.writev` while retaining zero-copy `net.Buffers` for larger payloads; and buffer `transport.Conn.readLoop` through a 64 KiB `bufio.Reader` so `wire.ReadFrameInto` consumes headers, small bodies, and pipelined bursts from a single socket `read()` instead of two syscalls per frame while reading large frames (`>= 64 KiB`) directly without double-copying. / 省去群聊等可变频道发送时的冗余 `slot channel metadata` RPC，并降低节点间传输层读写系统调用开销（覆盖 `internal/contracts/channelappend`、`internal/usecase/message`、`internal/runtime/channelappend`、`internal/infra/cluster`、`pkg/transport/wire` 与 `pkg/transport/internal/conn`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：将权限阶段已经过新鲜 `ReadSlotBarrier` 权威读取的 `PermissionReadChannel` 可变元数据（`Large`、`SubscriberMutationVersion`）作为仅限发起端使用的 `SendBatchItem.ChannelMetadata` 传入 `Router` 与 `ChannelAppendClient.ResolveAppendAuthorityWithMetadata`（Hook 改写目标频道时自动清空、路由重试时强制重读），消除首轮群聊等可变频道发送的冗余 `GetChannelMetadataAuthoritative` RPC 与额外网络 RTT；在 `pkg/transport/wire` 新增 `WriteFramesWithScratchAndBuffer`（`<= 8 KiB` 阈值）接入 `transport.Conn.writeOutboundBatch`，将小帧批次合并至连接级可复用连续缓冲执行单次 `w.Write` 以降低高频 `syscall.writev` CPU 开销（大载荷仍保持零拷贝 `net.Buffers`）；并在 `transport.Conn.readLoop` 引入 64 KiB `bufio.Reader` 读缓冲，使 `wire.ReadFrameInto` 将帧头、小帧体与流水线突发帧合并为单次 `read()` 系统调用（消除每帧两次 `read()`，且 `>= 64 KiB` 大帧仍直读免双拷贝）。

- Eliminate warmup cold-channel burst stalls in the person-directory preparation pipeline (`pkg/cluster` and `pkg/slot/proxy`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add an origin per-targetNode preparation coalescer (`personPrepareCoalescer`, `personPrepareMaxInFlightPerTarget = 2`, `0 ms` idle fast path, zero-extra-goroutine wave handoff, deduplication up to `64` items / `240 KiB` with strict FIFO wave splitting, sibling-safe deadline merging, and clean `Node.Stop` drain) so burst traffic from all cluster nodes stays below the target receiver's 8-permit `gate` and 512-item `Projector` queue instead of thrashing 24 tiny callers into receiver starvation; raise unbudgeted `AdmitPersonDirectoryTaskWaves` Slot fanout from `10` to `16` (`maxPersonDirectoryAdmitConcurrency = 16`, preserving `maxPersonDirectoryProposalConcurrency = 10` for budgeted membership/Ready waves) so all 12 physical Slots commit in one parallel Raft wave rather than serializing Slots 11–12 into a second round; and add `Store.ReadSendPermissionMetadataBatchDirect` (`pkg/slot/proxy`) wired into `preparePersonDirectoryLocalFences` so already-batched fresh Slot fence reads bypass the 5 ms gateway `send_permission_cohort` window and capacity limits while preserving full fresh ReadIndex barriers and `CloseSendPermissionReads` cancellation/join. / 消除冷频道突发创建期间单聊目录准备流水线的长尾排队阻塞（覆盖 `pkg/cluster` 与 `pkg/slot/proxy`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `pkg/cluster` 新增发起端按目标节点划分的准备请求合并器 `personPrepareCoalescer`（单目标节点并发上限 `personPrepareMaxInFlightPerTarget = 2`，空闲 `0 ms` 直通、零额外协程波次接力、按 `64` 条 / `240 KiB` 上限严格 FIFO 去重合批、独立合并同波截止时间并在 `Node.Stop` 优雅排空），使 3 节点并发峰值始终受控于接收端 8 许可门控与 512 容量 `Projector` 队列之内，消除 24 路碎片小包互相饿死与 `gateway/async_send` 工人阻塞外溢；将无预算约束的 `AdmitPersonDirectoryTaskWaves` 物理 Slot 并发扇出由 `10` 提升至 `16`（`maxPersonDirectoryAdmitConcurrency = 16`，保持带预算的成员投影与就绪波次仍为 `10`），使 12 物理 Slot 在单波 Raft 中并行提交而不再将第 11–12 号 Slot 串行拖入第二轮；并在 `pkg/slot/proxy` 新增 `Store.ReadSendPermissionMetadataBatchDirect` 接入 `preparePersonDirectoryLocalFences`，使已成批的权威围栏校验直接执行完整新鲜 Slot ReadIndex 屏障而跳过网关 5 ms `send_permission_cohort` 聚合等待与容量竞争，同时在 `CloseSendPermissionReads` 时完整取消并等待退出。

- Move automatic Slot Raft log-compaction snapshots off the Slot owner loop and add Runtime-wide single-Slot pacing with non-blocking pinned MetaDB export and atomic `raftlog` snapshot+applied persistence (`pkg/db/meta`, `pkg/raftlog`, `pkg/slot/fsm`, and `pkg/slot/multiraft`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add `MetaDB.PinHashSlotSnapshot` / `PinnedHashSlotSnapshot.ExportWithPrefix` (briefly locking hash slots only to pin a point-in-time engine snapshot so serialization never blocks concurrent `MetaDB` writes); implement `AtomicSnapshotAppliedStorage.SaveSnapshotWithApplied` on `raftlog.pebbleStore` (staging external chunk files outside `lockScopeMutation`, atomically publishing the snapshot manifest and advancing `AppliedIndex` monotonically in one Pebble WAL batch to eliminate a separate `MarkApplied` `F_FULLFSYNC`, and narrowing `snapshotLifecycleMu` to `activeSnapshotPaths` transitions instead of holding it across disk fsyncs); and add a three-phase off-owner automatic compaction pipeline (`PinnedSnapshotStateMachine`) with a Runtime-wide 1-at-a-time compaction gate, proportional `min(CheckInterval/2, 2s)` inter-Slot cooldown with deferred FIFO dispatch, deterministic per-`(NodeID, SlotID)` initial stagger (`[0, TriggerEntries/4)` for `TriggerEntries >= 64`), apply-lane `RecoveryCheckpoint` re-anchoring across concurrent tail entries, and strict cancellation/fencing on post-`ConfChange` refreshes (which stay synchronous so Raft never ships a pre-`ConfChange` snapshot to a newly added learner), manual `CompactLog`, incoming `MsgSnap`, `CloseSlot`, `ReloadSlot`, and `Runtime.Close` — eliminating multi-Slot snapshot disk I/O storms and 250–500 ms `ReadBarrier` / `hot_sendack` stalls during steady-state traffic. / 将 Slot Raft 自动日志压缩快照迁出 Slot Owner 主循环，并新增 Runtime 级单 Slot 节流、无锁固定 MetaDB 导出与 `raftlog` 原子快照+applied 持久化（覆盖 `pkg/db/meta`、`pkg/raftlog`、`pkg/slot/fsm` 与 `pkg/slot/multiraft`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `MetaDB` 新增 `PinHashSlotSnapshot` / `PinnedHashSlotSnapshot.ExportWithPrefix`（仅在固定引擎快照瞬间短暂持有 hash-slot 锁，序列化扫描期间完全不阻塞并发写入）；在 `raftlog.pebbleStore` 实现 `AtomicSnapshotAppliedStorage.SaveSnapshotWithApplied`（在 `lockScopeMutation` 之外落盘外置分块文件，并在单次 Pebble WAL 提交中原子写入快照清单与单调推进 `AppliedIndex` 以省去一次独立 `MarkApplied` `F_FULLFSYNC`，同时收窄 `snapshotLifecycleMu` 仅保护 `activeSnapshotPaths` 切换而不跨磁盘 fsync 持锁）；在 `pkg/slot/multiraft` 与 `pkg/slot/fsm` 引入三阶段离主循环自动压缩流水线（`PinnedSnapshotStateMachine`），配合 Runtime 级同节点最多 1 个 Slot 同时自动压缩、`min(CheckInterval/2, 2s)` 跨 Slot 冷却与延迟 FIFO 调度、面向 `TriggerEntries >= 64` 的确定性 `(NodeID, SlotID)` 错峰（`[0, TriggerEntries/4)`）、基于 `applyPipeline` 异步重锚并持久化跨越并发尾部条目的 `RecoveryCheckpoint`，以及配置变更后同步刷新（防止向新 Learner 下发旧 `ConfState` 快照）与手动 `CompactLog`、收到 `MsgSnap`、`CloseSlot`、`ReloadSlot` 与 `Runtime.Close` 时的严格取消围栏——彻底消除稳态多 Slot 并发快照引发的磁盘 I/O 风暴及 250–500 ms `ReadBarrier` / `hot_sendack` 毛刺。

- Consolidate cross-node person-directory Slot coalescing at the authoritative Slot leader (`pkg/cluster`, `pkg/slot/fsm`, `pkg/raftlog`, and `pkg/db/meta`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: keep `personDirectorySlotCoalescer` strictly single-in-flight per `(kind, slotID, proposalClass)` via zero-timer, zero-extra-goroutine leader handoff (`0 ms` zero-decode idle fast path, separate foreground/background lanes, and non-amplifying `ErrProposalBackpressure`/`ErrBackgroundProposalThrottled` propagation) so concurrent multi-node waves merge into full canonical Raft entries without shattering under load; bypass redundant origin-node serialization when `defaultSlotLeaderCoalescer` is active so local and `ForwardHandler` `Admit`/`EnsureUserChannelMembership`/`Complete` proposals coalesce once at the Slot leader with zero double-hop queueing while preserving exact 1:1 `metaCreateObserver` accounting; and keep `pkg/raftlog` `AdaptiveBurstWriteBatchMaxWait = 12 ms` and `MetaDB` `AdaptiveBurstFlushWindow = 12 ms` so all 12 physical Slots share WAL fsyncs during cold bursts. / 将跨节点单聊目录 Slot 提案合批收敛至权威 Slot Leader 单点执行（覆盖 `pkg/cluster`、`pkg/slot/fsm`、`pkg/raftlog` 与 `pkg/db/meta`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：`personDirectorySlotCoalescer` 按 `(kind, slotID, proposalClass)` 维持单在途波次零定时器、零额外协程接力合并（空闲 `0 ms` 零解码直通、隔离前后台车道、对背压/限流错误不触发隔离重试放大），避免微窗口打碎大批次引发 Raft 与 fsync 风暴；在 `defaultSlotLeaderCoalescer` 启用时跳过发起节点重复排队消除双跳串行等待，使所有节点的本地及 `ForwardHandler` 转发 `Admit`/`EnsureUserChannelMembership`/`Complete` 提案在 Slot Leader 一次性合并为单条规范 Raft 日志（严格保持 1:1 `metaCreateObserver` 计数）；同时保留 `pkg/raftlog` `12 ms` 与 `MetaDB` `12 ms` 多 Slot 突发 WAL 窗口以维持冷突发下的跨 Slot fsync 共享。

- Collapse cold-channel person-directory Slot Raft proposal and WAL fsync storms (`pkg/cluster`, `pkg/raftlog`, `pkg/db/meta`, and `internal/infra/cluster`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add per-`(kind, slotID)` in-flight proposal coalescing (`personDirectorySlotCoalescer`) across `AdmitPersonDirectoryTaskWaves` (up to `64` items / `512 KiB`), `EnsureUserChannelMembershipWaves` (up to `128` items / `256 KiB`), and `CompletePersonDirectoryTasks` (up to `128` items / `256 KiB`) with a `0 ms` idle fast path, zero-extra-goroutine leader handoff, key-disjoint wave splitting, shared proposal-budget preservation, atomic per-caller isolation fallback on logical FSM rollback, and clean `Node.Stop` drain; add multi-Slot adaptive burst write coalescing (`AdaptiveBurstWriteBatchMaxWait = 12 ms` within `25 ms` only when prior batch had `>= 2` writes or sibling writes are queued, keeping single-Slot sequential writes on `5 ms`) to `pkg/raftlog` and widen `MetaDB`'s `AdaptiveBurstFlushWindow` (`4 ms → 12 ms`, keeping idle writes at `500 µs`) so all 12 physical Slots share one Pebble WAL fsync during bursts; and tighten `personDirectoryBatchBurstCollectWait` (`20 ms → 5 ms`) to eliminate tail delay now that per-Slot coalescing merges full waves. / 压降冷频道单聊目录突发下的跨 Slot Raft 提案与 Pebble WAL fsync 风暴（覆盖 `pkg/cluster`、`pkg/raftlog`、`pkg/db/meta` 与 `internal/infra/cluster`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `pkg/cluster` 新增按 `(操作类型, 物理 SlotID)` 划分的在途提案合并器 `personDirectorySlotCoalescer`，覆盖 `AdmitPersonDirectoryTaskWaves`（上限 `64` 条 / `512 KiB`）、`EnsureUserChannelMembershipWaves`（上限 `128` 条 / `256 KiB`）与 `CompletePersonDirectoryTasks`（上限 `128` 条 / `256 KiB`），空闲 Slot 保持 `0 ms` 直通快路径，繁忙 Slot 通过零额外协程 Leader 接力将并发小提案合批为键互斥的规范大提案（严格保留共享提案额度，遇逻辑 FSM 回滚错误时自动回退单调用隔离重放，并在 `Node.Stop` 优雅排空）；在 `pkg/raftlog` 新增多 Slot 并发突发自适应写合批（仅在前批 `>= 2` 条或队列存在并发写且位于 `25 ms` 活跃窗口内时将 `5 ms` 默认等待放宽至 `12 ms`，单 Slot 串行写始终保持 `5 ms`），同步将 `MetaDB` 的 `AdaptiveBurstFlushWindow` 由 `4 ms` 调至 `12 ms`（空闲首写保持 `500 µs`）以使 12 物理 Slot 突发写入共享单次 Pebble WAL fsync；并将 `personDirectoryBatchBurstCollectWait` 从 `20 ms` 收紧至 `5 ms` 以消除尾部空等延迟。

- Isolate cold-channel creation bursts across person-directory preparation and durable-quorum installation (`internal/infra/cluster`, `pkg/cluster`, `pkg/db/meta`, and `pkg/channel/replication`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add adaptive `20 ms` burst collection (`personDirectoryBatchBurstCollectWait`) to `personDirectoryBatcher` whenever another wave is already active (`len(active) > 0`, keeping `1 ms` idle collection and immediate `targetItems=32` sealing intact) so cold-channel creation storms coalesce into full Slot batches instead of fragmenting into tiny 1-item Raft waves; tighten `decodeChannelRuntimeMetaPersonFence` (zero-alloc) to reject `Deleting`/`Deleted`, leaderless, empty-`Replicas`/`ISR`, and `MinISR`-violating rows so `preparePersonDirectoryLocal` reads one authoritative `ReadSendPermissionMetadataBatch` first (with batched preliminary snapshots for already-completed tasks, direct typed local-node dispatch sharing the exact `32/8` receiver gates without JSON round-trips, and legacy-only `ResolveChannelAppendAuthority` fallback), eliminating redundant per-channel authority lookups on every cold person channel; and scale `replication.Runtime` `localProbePool` workers (`min(4, LocalWorkers) → min(16, LocalWorkers)`) while letting promised clean `quorumLog.Install` reuse the leader's already-promised Round-1 local frontier without a redundant second local `Store.Load` inside `repairQuorumPrefix`. / 隔离冷频道创建突发对热消息的干扰，系统性优化单聊目录准备与通道法定人数冷安装链路（覆盖 `internal/infra/cluster`、`pkg/cluster`、`pkg/db/meta` 与 `pkg/channel/replication`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `personDirectoryBatcher` 中引入活跃突发自适应 `20 ms` 聚合窗口（`len(active) > 0` 时启用，空闲首波保持 `1 ms` 且满 `targetItems=32` 立即封批），避免冷突发将单聊目录准入打碎为每毫秒 1 条的小包 Raft 提案风暴；在零分配 `decodeChannelRuntimeMetaPersonFence` 中补齐 `Deleting`/`Deleted`、无 Leader、空 `Replicas`/`ISR` 及 `MinISR` 合法性校验，使 `preparePersonDirectoryLocal` 先发起单次权威 `ReadSendPermissionMetadataBatch` 批量校验（同步合批已完成任务的预查快照、本节点直调共享同款 `32/8` 并发门控并跳过 JSON 编解码往返、仅对缺失运行时元数据的极少数历史频道回退 `ResolveChannelAppendAuthority`），彻底消除冷单聊逐频道串行权威查询；同时将 `replication.Runtime` 的 `localProbePool` 工作协程由 `min(4, LocalWorkers)` 扩至 `min(16, LocalWorkers)`，并在已激活权威承诺且首轮本地状态已匹配无收敛需求（如全新空冷频道或已干净提交冷频道）的 `quorumLog.Install` 中直接复用首轮承诺本地前沿，消除 `repairQuorumPrefix` 的冗余二次本地 `Store.Load`。

- Eliminate remaining steady-state allocation hotspots across runtime-meta page scans, `MetaDB` batch staging, `MessageDB` checkpoint caching & by-key batch commits, Pebble/goroutine metrics collection, remote presence coalescing, node presence-route decoding, and single-channel cold person-directory admission (`pkg/db/internal/engine`, `pkg/db/meta`, `pkg/cluster`, `pkg/db/message`, `pkg/channel/store`, `pkg/metrics`, `pkg/goroutine`, `internal/infra/cluster`, `internal/access/node`, and `internal/usecase/message`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: expand `scanPrimaryScratch` key buffers (`64 → 192 B`), skip decoding the `(limit+1)`-th peek row and unnecessary cursor `KeyParts` copies in `ScanPrimaryValuesInto`/`ListChannelRuntimeMetaPageInto`, and replace per-row `limit=1` `container/heap` boxing in `scanChannelRuntimeMetaSlotPage` with a zero-boxing typed binary min-heap and adaptive chunked prefetch (`1 → 4 → 8 → 16`); inline up to 2 `<= 32 B` recovery certificates in `engine.Batch.PreserveRecoveryCertificateAt` (`0 allocs/op`) and replace closure/slice staging in `metadb.Batch` (`SetSlotAppliedIndex`, `SetSlotRecoveryCheckpointAt`, `ClearSlotRecoveryCheckpoint`, `EnsurePersonDirectoryTask`, `EnsureUserChannelMembership`) with 4-slot inline value-typed operations; split `loadCheckpointFromEngine` (`//go:noinline`) with pooled `checkpointReadScratch` and wire locked `StoreCheckpointHWMonotonic`/`StoreCheckpointHWMonotonicBatch`/`prepareApplyFetchedRecordsLocked` callers to `loadCheckpointLocked` (fixing missing `checkpointCache` invalidation/publication in `StoreCheckpointHWMonotonic`, `0 allocs/op` on warm hits and no-ops), plus add `Engine.PromiseAuthorityBatchByKey` and `Engine.StoreCheckpointHWMonotonicBatchByKey` reusing pooled `channelEntry` leases without per-item `*ChannelLog`/`*ChannelStore` allocations; pre-resolve per-store 44-handle `storagePebbleSeries` in `StorageMetrics.SetPebbleMetrics` (`86 → 0 allocs/op`) and fuse `dto.Counter`/`dto.Gauge` value boxing in `goroutineConstMetric.Write` (`2 → 1 alloc/op`); reuse preallocated per-member capacity-1 signal channels across pooled `presenceRemoteCoalesceBatch` lifecycles (`0 allocs/op`); intern repeated `UID`, `DeviceID`, and `Listener` strings in `readPresenceRoute` (`3 → 0 allocs/op`); and add `PersonDirectorySingleEnsurer` / `ChannelMetadataStore.AdmitSinglePersonChannelDirectory` backed by native-`select` `personDirectoryBatcher.ensureOne` while skipping `context.WithTimeout` when `len(reads) == 0`. / 消除运行时元数据分页扫描、`MetaDB` 批处理暂存、`MessageDB` 检查点缓存与按键批量提交、Pebble/协程指标采集、远程在线微聚合、节点在线路由解码及单频道冷单聊目录准入中的剩余稳态内存分配热点（覆盖 `pkg/db/internal/engine`、`pkg/db/meta`、`pkg/cluster`、`pkg/db/message`、`pkg/channel/store`、`pkg/metrics`、`pkg/goroutine`、`internal/infra/cluster`、`internal/access/node` 与 `internal/usecase/message`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：将 `scanPrimaryScratch` 键缓冲由 `64 B` 扩至 `192 B`，在 `ScanPrimaryValuesInto`/`ListChannelRuntimeMetaPageInto` 中跳过第 `limit+1` 条探测行解码与无用游标 `KeyParts` 拷贝，并在 `scanChannelRuntimeMetaSlotPage` 中以零装箱类型化二叉最小堆及自适应分块预取（`1 → 4 → 8 → 16`）替代逐行 `limit=1` `container/heap` 合并；在 `engine.Batch.PreserveRecoveryCertificateAt` 中内联最多 2 条 `<= 32 B` 恢复凭证（`0 allocs/op`），并将 `metadb.Batch` 的高频写操作（`SetSlotAppliedIndex`、`SetSlotRecoveryCheckpointAt`、`ClearSlotRecoveryCheckpoint`、`EnsurePersonDirectoryTask`、`EnsureUserChannelMembership`）改造为 4 槽内联值类型操作（零闭包、零 `KeyParts` 堆分配）；以 `//go:noinline` 拆分 `loadCheckpointFromEngine` 并池化 `checkpointReadScratch`，将持锁路径 `StoreCheckpointHWMonotonic`/`StoreCheckpointHWMonotonicBatch`/`prepareApplyFetchedRecordsLocked` 切换至 `loadCheckpointLocked`（同步补齐 `StoreCheckpointHWMonotonic` 缺失的 `checkpointCache` 失效与发布，温命中及无变化检查点均为 `0 allocs/op`），并新增复用池化 `channelEntry` 租约的 `Engine.PromiseAuthorityBatchByKey` 与 `Engine.StoreCheckpointHWMonotonicBatchByKey`（零 `*ChannelLog`/`*ChannelStore` 包装分配）；在 `StorageMetrics.SetPebbleMetrics` 中预解析每库 44 条 `storagePebbleSeries` 指标句柄（`86 → 0 allocs/op`）并在 `goroutineConstMetric.Write` 中合并指标与 `float64` 结构体（`2 → 1 alloc/op`）；在池化的 `presenceRemoteCoalesceBatch` 生命周期中复用每成员预分配的容量 1 信号通道（`0 allocs/op`）；在 `readPresenceRoute` 中驻留重复 `UID`/`DeviceID`/`Listener`（`3 → 0 allocs/op`）；同时新增基于原生 `select` `personDirectoryBatcher.ensureOne` 的 `PersonDirectorySingleEnsurer`/`AdmitSinglePersonChannelDirectory` 并在 `len(reads) == 0` 时跳过多余的 `context.WithTimeout`。

- Add generation-fenced permission-fact read caching, self-healing slot emptiness witnesses for active channel-migration and person-directory scans, `channelEntry` checkpoint caching + pooled/slab-backed multi-item append batching, slot-reusing generic diagnostics indexes, and zero-clone read-only runtime-meta normalization across `pkg/db/internal/engine`, `pkg/db/internal/commit`, `pkg/db/meta`, `pkg/db/message`, `internal/observability/diagnostics`, `pkg/cluster/channels`, and `pkg/slot/fsm` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add `engine.DB.UntrackedWriteGen()` and `Batch.MarkTracked()` so domain-owned tracked commits keep caches valid while any raw untracked engine write fails closed automatically; add a fixed-memory 64-shard 4-way `permissionReadCache` (for `PermissionFactChannel` + ready person-channel `PersonDirectoryFence`, `PermissionFactSubscriber`, and `PermissionFactHasSubscribers`, `0 allocs/op` on warm quiescent reads) and self-healing `slotEmptyWitness` trackers on `ListActiveChannelMigrationTaskPage` and `ListPersonDirectoryTaskPage`/`GetPersonDirectoryTask` (`0 allocs/op` on empty slots, automatically re-proving empty after task completion); add `checkpointCache` under `checkpointMu` on `channelEntry`/`channelWarmState` (`0 allocs/op` on warm unprotected `prepareExactCheckpointLocked`), pool `appendBatchScratch` (slices + staged maps) and contiguous `batchSlab` multi-item preparation in `StoreAppendBatchInto`/`storeAppendBatchOwner`/`prepareAdjacentExactAppendLocked`, and inline up to 8 keys in `appendValidationSeen`; convert `diagnostics.boundedIndex` into a generic slot-reusing `boundedKeyIndex[K]` with native `uint64` (`node`/`peerNode`/`slot`) and struct (`channelSeqIndexKey`) keys (`0 allocs/op` on rotating keys, `Store.Record` `7 -> <= 1 alloc/op`); and add `meta.NormalizeReadOnlyChannelRuntimeMeta`, `runtimeReadCache.putOwned` on `GetChannelRuntimeMetaReadOnly`, a `0 allocs/op` healthy-channel fast path in `channels.ReplicaRepairPlanner.Plan`, and stack-encoded `EncodeUpsertChannelRuntimeMetaCommand` (`3 -> 1 alloc/op`). / 在 `pkg/db/internal/engine`、`pkg/db/internal/commit`、`pkg/db/meta`、`pkg/db/message`、`internal/observability/diagnostics`、`pkg/cluster/channels` 与 `pkg/slot/fsm` 中新增世代围栏权限事实读缓存、活跃频道迁移与单聊目录扫描的自愈空槽位证明、`channelEntry` 检查点缓存及池化/分片多条追加批处理、复用槽位的泛型诊断索引和零克隆只读运行时元数据归一化（零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `engine.DB` 新增 `UntrackedWriteGen()` 与 `Batch.MarkTracked()`，使域内受控提交维持缓存有效而任何原始未标记底层写入均自动失败关闭；新增定长内存 64 分片 4-way `permissionReadCache`（覆盖 `PermissionFactChannel` 含单聊 `PersonDirectoryFence`、`PermissionFactSubscriber`、`PermissionFactHasSubscribers`，温静默读取 `0 allocs/op`）与可自愈的 `slotEmptyWitness`（覆盖 `ListActiveChannelMigrationTaskPage` 与 `ListPersonDirectoryTaskPage`/`GetPersonDirectoryTask`，空槽及任务完成后重新探测均回落至 `0 allocs/op`）；在 `channelEntry`/`channelWarmState` 的 `checkpointMu` 下新增世代围栏 `checkpointCache`（温非 MQTT 频道 `prepareExactCheckpointLocked` `0 allocs/op`），在 `StoreAppendBatchInto`/`storeAppendBatchOwner`/`prepareAdjacentExactAppendLocked` 中复用池化 `appendBatchScratch`（工作切片与暂存 map）与连续 `batchSlab` 多条合批，并将 `appendValidationSeen` 扩展为 8 槽栈内联；将 `diagnostics.boundedIndex` 改造为淘汰即复用底层切片的泛型 `boundedKeyIndex[K]` 并以原生 `uint64` 及结构体键 `channelSeqIndexKey` 消除 `fmt.Sprint`/`fmt.Sprintf`（轮转新键 `0 allocs/op`，`Store.Record` `7 → <= 1 alloc/op`）；同时新增 `meta.NormalizeReadOnlyChannelRuntimeMeta`、`GetChannelRuntimeMetaReadOnly` 缓存回填 `putOwned`、`channels.ReplicaRepairPlanner.Plan` 健康频道 `0 allocs/op` 快路径及栈编码 `EncodeUpsertChannelRuntimeMetaCommand`（`3 → 1 alloc/op`）。

- Eliminate Pebble snapshot churn on quiescent permission reads, background message-update/migration polling, hot-path MQTT storage absence probes, runtime-meta validation clones, and `SEND` header string copies across `pkg/db/internal/engine`, `pkg/db/meta`, `pkg/db/message`, and `pkg/protocol/codec` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add `engine.DB.QuiescentWriteEpoch()` around `Batch.Commit` so `meta.DB.ReadPermissionSnapshotInto` executes quiescent multi-fact and person-channel reads directly via `View`/`ViewKeyValue`/`AcquireViewIter` without opening/closing a Pebble `Snapshot` (eliminating `Snapshot.Close` compaction-picker `SumAggregator.Zero` churn while falling back transparently to a pinned `Snapshot` whenever any physical write overlaps); extend `MetaDB`'s generation-fenced `msgUpdateSlotState` emptiness witness (probing head, pending, and retention prefixes once per cold HashSlot) to `ListPendingMessageUpdates` and `ListMessageUpdateRetentionCandidates` (`19 -> 0 allocs/op`) and add a matching `hashSlotMigrationSlotState` absence witness to `LoadHashSlotMigrationState` (`0 allocs/op` on non-migrating HashSlots); add generation-fenced `mqttStoragePrepAbsentGen` to `channelEntry`/`channelWarmState` for `stageMQTTStorageConsumption` and reuse active/warm MQTT activation/source absence witnesses in `ChannelStore.MQTTStorageProtection` and `MessageDB.MQTTStorageProtectionByKey` without acquiring registry leases (`0 allocs/op` on warm non-MQTT channels, invalidated on every MQTT preparation/cancellation/activation/source mutation); eliminate heap slice/map allocations in `meta.validateChannelRuntimeMeta` (`0 allocs/op` for `<= 16` replicas) and intern repeated primary/index key strings in `meta.decodeKeyPartsInto` via a bounded 32,768-slot 4-way 2-hit table; and intern repeated `ChannelID`/`Topic` values in `codec.RawSendFrame.PopulateSendPacket` via a bounded 32,768-slot 4-way 2-hit table (`<= 64 B/op` on warm encrypted `SEND`, `0 allocs/op` when only internable strings are present). / 消除稳态权限读取中的 Pebble 快照抖动、后台消息编辑与迁移空表轮询、非 MQTT 频道的热路径 MQTT 存储探测、运行时元数据校验切片克隆以及 `SEND` 帧头字符串重复拷贝（覆盖 `pkg/db/internal/engine`、`pkg/db/meta`、`pkg/db/message` 与 `pkg/protocol/codec`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `engine.DB.Batch.Commit` 周围新增 `QuiescentWriteEpoch()`，使 `meta.DB.ReadPermissionSnapshotInto` 在无并发写入时直接走 `View`/`ViewKeyValue`/`AcquireViewIter` 读取多条权限事实与单聊运行时围栏而不创建/关闭 Pebble `Snapshot`（消除 `Snapshot.Close` 触发的 compaction 评分 `SumAggregator.Zero` 分配，存在任何并发写入重叠时自动无感回退至固定 `Snapshot`）；将 `MetaDB` 的世代围栏空槽位证明（冷槽位一次性探测 head/pending/retention 三前缀）扩展至 `ListPendingMessageUpdates` 与 `ListMessageUpdateRetentionCandidates`（`19 → 0 allocs/op`），并为 `LoadHashSlotMigrationState` 新增同类 `hashSlotMigrationSlotState` 空证明（非迁移槽位 `0 allocs/op`）；为 `channelEntry`/`channelWarmState` 新增世代围栏 `mqttStoragePrepAbsentGen` 消除 `stageMQTTStorageConsumption` 冗余查库，并在 `ChannelStore.MQTTStorageProtection` 与 `MessageDB.MQTTStorageProtectionByKey` 中无租约直读活跃/温缓存 MQTT 缺失证明（温非 MQTT 频道 `0 allocs/op`，所有 MQTT 写入/取消/激活路径均立即失效）；消除 `meta.validateChannelRuntimeMeta` 的堆切片与 map 分配（`<= 16` 副本 `0 allocs/op`）并在 `meta.decodeKeyPartsInto` 中引入 32,768 槽 4-way 2-hit 有界键字符串驻留表；同时在 `codec.RawSendFrame.PopulateSendPacket` 中对重复 `ChannelID`/`Topic` 引入 32,768 槽 4-way 2-hit 有界驻留（温加密 `SEND` 降至 `<= 64 B/op`，纯可驻留字段 `0 allocs/op`）。

- Eliminate steady-state hot-path allocations across node RPC decoding, presence remote coalescing, send-permission request decoding, quorum exchange decoding, and encrypted WKProto `SEND` slabs (`internal/access/node`, `internal/infra/cluster`, `pkg/slot/proxy`, `pkg/channel/replication`, and `pkg/protocol/codec`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: recycle `presenceRemoteCoalesceBatch` back to `presenceRemoteBatchPool` on single-live-member (`inlineOwner`) seals and all-canceled pre-seal/inline exits (fixing a ~3 KiB/wave leak); reuse `sendPermStringInternTable` during `decodeSendPermissionRequestJSONIntoWithDecoder` via zero-alloc `internPermissionReadBytes` (`0 allocs/op` on warm requests); add a bounded 65,536-slot 4-way 2-hit Murmur3-avalanched `nodeRPCStringInternTable` plus constant `SendOrigin` matching and stack-buffered materialization in `channel_append_codec.go` and `delivery_codec.go` (eliminating multi-route `ChannelID`/`UID` allocations and shrinking string arenas to unique `ClientMsgNo` bytes without pinning batch arenas across sessions); upgrade `exchangeChannelKeyInternTable` to `8,192 × 4` slots with Murmur3 avalanche and 4-slot 2-hit admission (lifting interleaved 10,470-channel residency from `7.7%` to `>95%`) and intern replicated `Record.FromUID`; and align `AllocSendPacketSlab` to the true `168 B` `frame.SendPacket` size plus Go's `8 B` malloc header (`>512 B`) up to `18,256 B`, eliminating size-class overflow across 256 B (`576 → 448 B`), 1 KiB (`1,408 → 1,280 B`), 4 KiB (`6,528 → 4,864 B`), and 16 KiB (`<= 2` allocs/op) encrypted `SEND` frames. / 消除节点 RPC 解码、在线路由远程微聚合、发消息权限请求解码、通道法定人数复制解码及加密 WKProto `SEND` 分片分配中的稳态热路径内存分配（覆盖 `internal/access/node`、`internal/infra/cluster`、`pkg/slot/proxy`、`pkg/channel/replication` 与 `pkg/protocol/codec`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：修复 `presenceRemoteCoalesceBatch` 在单成员 `inlineOwner` 封批及封批前/内联取消退出时未归还 `presenceRemoteBatchPool` 导致的每波 ~3 KiB 池泄漏；在 `decodeSendPermissionRequestJSONIntoWithDecoder` 中通过零分配 `internPermissionReadBytes` 复用既有 `sendPermStringInternTable`（温请求 `0 allocs/op`）；在 `internal/access/node` 新增 65,536 槽 4-way 2-hit（Murmur3 雪崩混合）有界身份字符串驻留表，并在 `channel_append_codec.go` 与 `delivery_codec.go` 中结合常量 `SendOrigin` 匹配及栈缓冲合并消除多路由 `ChannelID`/`UID` 逐条分配且不跨会话钉死批次字符串池；将 `exchangeChannelKeyInternTable` 升级为 `8,192 × 4` 槽 + Murmur3 雪崩混合 + 4 槽 2-hit 准入（交错 10,470 频道命中驻留率由 `7.7%` 提升至 `>95%`）并新增复制记录 `Record.FromUID` 驻留；同时按真实的 `168 B` `frame.SendPacket` 尺寸与 Go 超过 `512 B` 含指针对象的 `8 B` malloc 头开销重新精确对齐 `AllocSendPacketSlab` 并扩展至 `18,256 B`，消除 256 B（`576 → 448 B`）、1 KiB（`1,408 → 1,280 B`）、4 KiB（`6,528 → 4,864 B`）与 16 KiB（`<= 2` allocs/op）加密 `SEND` 帧的尺寸档溢出浪费。

- Eliminate redundant Round-2 cold-channel recovery probes on clean promised frontiers, remove `ExchangeProbe` ↔ `ExchangeReplicate` head-of-line pacing blockage in `peerBatcher`, and align `AllocSendPacketSlab` to Go 64-bit size classes up to `9,056 B` across `pkg/channel/replication` and `pkg/protocol/codec` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: when a promised Round-1 frontier probe (`Promise != zero`, `Continuation == nil`) already observes `CertifiedCommitted == quorumLEO > 0`, identical valid `TailIdentity` across a quorum, and no answering voter with `LEO > quorumLEO`, `recoverQuorumPrefix` now completes in 1 probe round instead of issuing a redundant `{quorumLEO}` Round-2 page probe (preserving full multi-round convergence, uncommitted-suffix verification, conflict detection, and legacy promise-less recovery); `peerBatcher` replaces head-only `target.urgent[0]` pacing with HoL-free `selectUrgentDispatchKindLocked` and per-kind early-flush counters (`urgentReplicateCount`/`urgentReplicateBytes`, `urgentProbeCount`/`urgentProbeBytes`) plus earliest-deadline timer arming while preserving strict same-Channel FIFO ordering across kinds; and `AllocSendPacketSlab` aligns slab capacities to Go's exact 64-bit `mallocgc` size classes (`192 B` through `9,216 B`, covering small, medium, and 8 KiB encrypted `SEND` payloads in `<= 2` allocs/op with zero size-class rounding waste). / 消除干净承诺边界上的冷频道冗余第二轮恢复探测、移除 `peerBatcher` 中 `ExchangeProbe` 与 `ExchangeReplicate` 的队头阻塞，并将 `AllocSendPacketSlab` 按 Go 64 位内存分配器尺寸档位精确对齐至 `9,056 B`（覆盖 `pkg/channel/replication` 与 `pkg/protocol/codec`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：当首轮带权威承诺的边界探测（`Promise != 0` 且无续页）已证实 `CertifiedCommitted == quorumLEO > 0`、法定人数 `TailIdentity` 完全一致且无任何应答节点存在更长未证明尾部时，`recoverQuorumPrefix` 直接单轮完成安装而不再发起冗余的 `{quorumLEO}` 第二轮探测（完整保留长尾收敛、未提交后缀校验、冲突拒绝与无承诺双轮语义）；`peerBatcher` 以无队头阻塞的 `selectUrgentDispatchKindLocked`、按类型独立提前刷出计数（`urgentReplicateCount`/`urgentReplicateBytes` 与 `urgentProbeCount`/`urgentProbeBytes`）及最早截止时间定时器替代仅看队头 `target.urgent[0]` 的节流判断，并严格维持同频道跨类型 FIFO 顺序；`AllocSendPacketSlab` 将合并分片档位精确对齐 Go 64 位 `mallocgc` 尺寸档（`192 B` 至 `9,216 B`），消除小/中包取整浪费并将 4–8 KiB 加密 `SEND` 解码一并收拢至 `<= 2` allocs/op。

- Add adaptive remote `ExchangeProbe` burst coalescing, fused encrypted WKProto `SEND` decode+decrypt slab allocation, 4-way 64K `slot/proxy` permission-string interning, and expanded high-concurrency timer/context/slice pools across `pkg/channel/replication`, `pkg/protocol/wkprotoenc`, `pkg/gateway/wkprotoenc`, `pkg/protocol/codec`, `pkg/gateway/protocol/wkproto`, `pkg/slot/proxy`, `internal/runtime/delivery`, and `pkg/transport/internal/rpc` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: `peerBatcher` tracks per-peer in-flight `ExchangeProbe` flights (`probeInflight`) so isolated probes and probes concurrent only with `ExchangeReplicate` still dispatch at `0 ms` while active cold-channel `quorum_install` bursts coalesce across `UrgentCoalesceWindow` (with early item/byte flush and immediate flush on probe completion or `stopAdmission()`) into batched follower `PromiseAuthorityBatch` WAL commits; `WKProto.DecodeSendRaw` + `AllocSendPacketSlab` (up to `2 KiB`) + `wkprotoenc.ValidateRawSendWithCrypto` + `DecryptPayloadWithCryptoInto` fuse encrypted WKProto `SEND` frame decode and in-place AES-CBC decryption into one combined `SendPacket`+`Payload` allocation (`3 → 2` allocs/op, `0` allocs on invalid `MsgKey` rejection) with bit-for-bit parity; `slot/proxy` upgrades `sendPermStringInternTable` from 8,192 direct-mapped slots (which thrashed at `16.8%` hit rate under 14,000+ active UIDs/channels) to a 4-way set-associative 65,536-slot table with 4-slot 2-hit filter and Murmur3 hash avalanche (`>95%` hit rate) and raises `maxPooledPermissionResultSlices` (`64 → 512`); and `delivery.planDeadlinePool` (`maxPlanDeadlineTimers`/`maxPlanDeadlineCtxs` `64 → 512`) plus `rpc.Service` (`maxServiceExecTimerPool` `64 → 512`, `maxServiceExecCtxPool` `256 → 512`) eliminate high-concurrency pool overflow at 6,000+ QPS. / 新增远端 `ExchangeProbe` 突发微聚合、加密 WKProto `SEND` 解码与原地解密合并分片分配、`slot/proxy` 4-way 64K 权限字符串驻留表以及高并发定时器/上下文/结果切片池扩容（覆盖 `pkg/channel/replication`、`pkg/protocol/wkprotoenc`、`pkg/gateway/wkprotoenc`、`pkg/protocol/codec`、`pkg/gateway/protocol/wkproto`、`pkg/slot/proxy`、`internal/runtime/delivery` 与 `pkg/transport/internal/rpc`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：`peerBatcher` 追踪每对端在途 `ExchangeProbe` 批次计数（`probeInflight`），在无在途探测或仅与 `ExchangeReplicate` 并发时仍保持 `0 ms` 即时派发，而在冷频道 `quorum_install` 突发且已有在途探测时于 `UrgentCoalesceWindow` 窗口内微聚合（满阈值、在途探测返回或 `stopAdmission()` 即时刷出），让从节点共享批量 `PromiseAuthorityBatch` WAL 提交；通过 `WKProto.DecodeSendRaw`、`AllocSendPacketSlab`（最高 `2 KiB`）、`wkprotoenc.ValidateRawSendWithCrypto` 与 `DecryptPayloadWithCryptoInto` 将加密 WKProto `SEND` 的解码与 AES-CBC 原地解密合并至单次 `SendPacket`+`Payload` 分配（`3 → 2` allocs/op，非法 `MsgKey` 拒绝 `0` 分配，字段逐字节一致）；`slot/proxy` 将 `sendPermStringInternTable` 从 8,192 槽直接映射（14,000+ 活跃 UID/频道下命中率仅 `16.8%`）升级为带 4 槽 2-hit 过滤与 Murmur3 雪崩混合的 4-way 组相联 65,536 槽表（命中率 `>95%`）并将 `maxPooledPermissionResultSlices` 从 `64` 扩至 `512`；同时将 `delivery.planDeadlinePool`（`maxPlanDeadlineTimers`/`maxPlanDeadlineCtxs` `64 → 512`）与 `rpc.Service`（`maxServiceExecTimerPool` `64 → 512`、`maxServiceExecCtxPool` `256 → 512`）扩容以消除 6,000+ QPS 并发溢出分配。

- Batch local durable-quorum recovery probes on a dedicated bounded batch pool (`localProbePool`) and replace eager multi-item `routerAllItemsContext` watchers with lazy pooled `routerAllItemsCtx` plus expanded high-concurrency context/timer pools across `pkg/channel/replication`, `internal/runtime/channelappend`, and `internal/usecase/message` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: `replication.Runtime` now routes local recovery probes (`query.Voter == local`) through a dedicated `workqueue.BoundedBatchPool` (`channel_quorum_local_probe`, capped at `min(4, LocalWorkers)` workers, `50 µs` micro-batch window, and `MaxBatchBytes`-safe sub-batch splitting with panic/error isolation and clean `Close` cancellation) so cold-channel `quorum_install` bursts coalesce into shared `PromiseAuthorityBatch` WAL commits instead of starving `peerPool` (`32` workers) with unbatched single-item local promise commits; `channelappend.routerAllItemsContext` / `routerAllItemsContextForIndexes` now return a lazy pooled `routerAllItemsCtx` (`0 allocs/op` on unmaterialized warm authority-cache hits) implementing `InstallLocalTimerNotify`/`InstallCancelNotify` alongside zero-alloc `Future.Wait(ctx)` support and `*sendDeadlineContext.LocalTimerParent()` parent deduplication, preventing multi-item `OrderedSubmitter` batches from materializing `sendDeadlineContext.Done()` or breaking `sendDeadlinePool` recycling while permanently retiring any observed `Done()` context; and `maxAppendCancelCtxs`/`maxCoalesceTimers` (`64 → 512`), `maxSendDeadlineTimers` (`64 → 512`), and `maxSendDeadlineContexts` (`128 → 1024`) are raised to eliminate high-concurrency freelist overflow at 6,000+ QPS. / 为本地持久法定人数恢复探测引入独立有界批处理池（`localProbePool`），并将多条合批 `routerAllItemsContext` 改造为惰性池化实现与高并发上下文/定时器池扩容（覆盖 `pkg/channel/replication`、`internal/runtime/channelappend` 与 `internal/usecase/message`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：`replication.Runtime` 将本地恢复探测（`query.Voter == local`）由共享 `peerPool` 迁移至独立的 `workqueue.BoundedBatchPool`（`channel_quorum_local_probe`，至多 `min(4, LocalWorkers)` 协程、`50 µs` 微聚合窗口，按 `MaxBatchBytes` 自动拆批并保持逐条错误/panic 隔离与 `Close` 干净解除等待），使冷频道突发 `quorum_install` 聚合共享 `PromiseAuthorityBatch` 单次 WAL 提交而不再以单条本地承诺饿死 `peerPool` 复制 RPC；`channelappend.routerAllItemsContext`/`routerAllItemsContextForIndexes` 改为返回惰性池化 `routerAllItemsCtx`（温权威缓存未物化路径 `0 allocs/op`），实现 `InstallLocalTimerNotify`/`InstallCancelNotify` 并配合 `Future.Wait(ctx)` 零分配等待与 `*sendDeadlineContext.LocalTimerParent()` 父上下文去重，避免 `OrderedSubmitter` 多条合批物化 `sendDeadlineContext.Done()` 破坏池化复用（一旦观测 `Done()` 即永久退池防 ABA）；同时将 `maxAppendCancelCtxs`/`maxCoalesceTimers`（`64 → 512`）、`maxSendDeadlineTimers`（`64 → 512`）与 `maxSendDeadlineContexts`（`128 → 1024`）扩容以消除 6,000+ QPS 并发溢出分配。

- Batch idle Multi-Raft Slot periodic ticks into cross-Slot heartbeat frames, preserve active synchronized `ReadBarrier` waves across periodic ticks and post-flush confirmations, enable audited `RecycleExecContext` on `RPCChannelAuthoritySend`, and eliminate closure/stack-escape allocations in multi-owner online delivery dispatch across `pkg/slot/multiraft`, `pkg/cluster/net`, and `internal/runtime/delivery` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: `multiraft.Runtime` now executes periodic ticks through a batched pass (`runBatchedTickPass`/`tryInlineTick`) that ticks idle multi-voter leader Slots inline under exclusive scheduler ownership and packs their periodic `MsgHeartbeat`s into one shared `Transport.Send` batch per tick (falling back to queued `markTickPending` + scheduler enqueue for followers, single-voter, tracing, and busy Slots without holding `r.mu`), replaces unconditional tick wave flushes with `flushNextReadWaveForTick` so periodic ticks no longer shatter active non-stalled synchronized `ReadBarrier` waves while still rescuing stalled waves after dropped heartbeats, and re-arms the synchronized wave inside `shouldHoldReadWave` during sustained coalescing windows (`0 ms` idle/sequential fast path unchanged); `TransportServer` enables `RecycleExecContext` for audited `RPCChannelAuthoritySend` (service `21`, single-item `WaitOne` uses `InstallCancelNotify` with automatic retirement on timeout/cancel/`Done()` observation); and `delivery.Runtime.runMultiOwnerBatches` embeds zero-closure multi-owner dispatch state and inline `failureStack` directly in pooled `boundedRunDispatch` alongside `planProcessScratch.owners` (`0 allocs/op` steady-state). / 批处理 Multi-Raft 空闲多副本 Leader Slot 周期性 tick 心跳帧、避免周期 tick 与波次确认后打断同步 `ReadBarrier` 波次、为经审计的 `RPCChannelAuthoritySend` 开启 `RecycleExecContext`，并消除多主节点在线投递派发的闭包与栈逃逸分配（覆盖 `pkg/slot/multiraft`、`pkg/cluster/net` 与 `internal/runtime/delivery`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：`multiraft.Runtime` 改为通过批处理通道（`runBatchedTickPass`/`tryInlineTick`）在独占调度所有权下内联执行空闲多副本 Leader Slot 的周期 tick，将其周期 `MsgHeartbeat` 合并进单次跨 Slot `Transport.Send`（从节点、单副本、追踪及繁忙 Slot 仍无锁回退 `markTickPending` 队列调度），以 `flushNextReadWaveForTick` 替代无条件刷波以防周期 tick 打碎活跃未超时同步 `ReadBarrier` 波次（同时保留丢包超时兜底），并在持续聚合窗口内由 `shouldHoldReadWave` 自动续挂同步波次（空闲/串行路径保持 `0 ms`）；`TransportServer` 为经审计的 `RPCChannelAuthoritySend`（服务 `21`，单条 `WaitOne` 走 `InstallCancelNotify`，超时/取消/观察 `Done()` 自动退池）启用 `RecycleExecContext`；`delivery.Runtime.runMultiOwnerBatches` 将多主节点派发上下文与内联 `failureStack` 直接嵌入池化 `boundedRunDispatch` 并通过 `planProcessScratch.owners` 复用切片（稳态 `0 allocs/op`）。

- Route hot `MessageDB` authority-promise and single-channel monotonic checkpoint commits through `Engine.committer` and add optional adaptive burst coalescing to `MetaDB`'s commit coordinator across `pkg/db/message`, `pkg/db/internal/commit`, and `pkg/db/meta` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: `ChannelStore.PromiseAuthority`, `PromiseAuthorityBatch`, and single-item `ChannelStore.StoreCheckpointHWMonotonic` now submit through the active `Engine.committer` (when present, retaining direct `batch.Commit(true)` fallback when `committer == nil`, `0`-commit fast paths on equal/stale promises and no-op checkpoints, and full lock/lease ownership through commit and reopen durability) so cold `quorum_install` promises and eviction checkpoints share physical WAL fsyncs with concurrent message appends instead of contending directly on Pebble's commit pipeline; and `commit.Config.AdaptiveBurstFlushWindow` (enabled on `MetaDB` at `4 ms` within a `25 ms` burst window, while keeping `MessageDB` at its measured `500 µs` optimum and idle `MetaDB` writes at `500 µs`) coalesces concurrent multi-Slot FSM applies into fewer `meta` WAL fsyncs with zero timer leaks under `testing/synctest`. / 将 `MessageDB` 热路径权威承诺与单频道单调检查点写入统一收拢至 `Engine.committer`，并为 `MetaDB` 提交协调器引入可选自适应突发聚合窗口（覆盖 `pkg/db/message`、`pkg/db/internal/commit` 与 `pkg/db/meta`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：`ChannelStore.PromiseAuthority`、`PromiseAuthorityBatch` 与单条 `ChannelStore.StoreCheckpointHWMonotonic` 改为提交至活跃的 `Engine.committer`（`committer == nil` 时保留直写回退，保持相等/陈旧承诺与无变化检查点的零提交快路径以及跨重启持久化与锁/租约全生命周期所有权），使冷频道 `quorum_install` 权威承诺与驱逐检查点直接搭车并发消息写入的物理 WAL fsync，消除在 Pebble 提交流水线上的直接争抢；同时在 `commit.Config` 新增 `AdaptiveBurstFlushWindow`（仅对 `MetaDB` 启用 `25 ms` 突发窗口内有界扩至 `4 ms`，`MessageDB` 保持 `500 µs` 最优值、`MetaDB` 空闲单次写入亦保持 `500 µs`），减少多 Slot 并发 FSM apply 的 `meta` WAL fsync 放大并通过 `testing/synctest` 零泄漏验证。

- Add adaptive per-peer urgent `ExchangeReplicate` micro-coalescing to `pkg/channel/replication` and zero-allocation `DB.GetInto` / `Snapshot.GetInto` durable proposal & entry-identity reads to `pkg/db/internal/engine` and `pkg/db/message` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: when an exchange to a follower is already in flight, `peerBatcher` paces subsequent urgent `ExchangeReplicate` items across a bounded `4 ms` per-peer window (early-flushing at `24` items or `256 KiB`, preserving a `0 ms` immediate fast path whenever `len(target.inflight) == 0`, bypassing pacing immediately for `ExchangeProbe`/`ExchangeFetch`/`ExchangeStorage*` and `stopAdmission()`, tracking pending urgent workers to avoid redundant worker wakeups, and reusing instance-scoped per-peer timers cleanly closed under `testing/synctest`); and `engine.DB.GetInto` / `engine.Snapshot.GetInto` plus pooled key scratch (`borrowKeyScratch` + `appendProposalByLastKey`/`appendProposalByCommandKey`/`appendEntryIdentityKey`) eliminate heap key and value allocations on `loadDurableProposalPairByLast`, `loadDurableEntryIdentityFrom`, and `inspectDurableProposal` (`0 allocs/op`). / 在 `pkg/channel/replication` 中引入每对端自适应紧急 `ExchangeReplicate` 微聚合，并在 `pkg/db/internal/engine` 与 `pkg/db/message` 中实现零分配 `DB.GetInto`/`Snapshot.GetInto` 持久化提案与条目身份读取（零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：当发往某从节点的复制 RPC 已在途时，`peerBatcher` 在有界 `4 ms` 窗口内合并后续紧急 `ExchangeReplicate`（满 `24` 条或 `256 KiB` 提前刷出；空闲路径 `len(target.inflight) == 0` 保持 `0 ms` 即时派发；`ExchangeProbe`/`ExchangeFetch`/`ExchangeStorage*` 与 `stopAdmission()` 关闭路径即时旁路；追踪待运行工作协程避免重复唤醒；复用实例级每对端定时器并通过 `testing/synctest` 零泄漏验证）；同时通过 `engine.DB.GetInto`/`engine.Snapshot.GetInto` 与池化键草稿（`borrowKeyScratch` 配合 `appendProposalByLastKey`/`appendProposalByCommandKey`/`appendEntryIdentityKey`）使 `loadDurableProposalPairByLast`、`loadDurableEntryIdentityFrom` 与 `inspectDurableProposal` 达到 `0 allocs/op`。

- Eliminate caller `Done()` channel materialization and per-wave allocations in `PresenceAuthorityClient` remote micro-coalescing (`internal/infra/cluster/presence_remote_coalesce.go`) with zero `unsafe` and zero wire, storage, config, or public API breaking changes: wait on coalesced waves via zero-allocation `InstallLocalTimerNotifyToken` / `InstallLocalTimerNotify` / `InstallCancelNotify` hooks (`waitRemoteCoalesceDone`, keeping `delivery`'s `planDeadlineContext` unmaterialized and recyclable), inline up to `32` coalesced members (`membersInline`) inside pooled `presenceRemoteCoalesceBatch` instances, replace per-wave `time.AfterFunc` allocations with one reusable per-peer `flushTimer`, and replace `context.WithDeadline` with an instance-pooled `presenceRemoteBatchContext` implementing `InstallLocalTimerNotifyToken` (reusable deadline timer stopped cleanly on release and `Close()`, zero leaked timers under `testing/synctest`). / 消除 `PresenceAuthorityClient` 远程微聚合中的调用方 `Done()` 通道物化与每波次热路径分配（`internal/infra/cluster/presence_remote_coalesce.go`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：通过零分配的 `InstallLocalTimerNotifyToken`/`InstallLocalTimerNotify`/`InstallCancelNotify` 钩子等待聚合波次（`waitRemoteCoalesceDone`，使 `delivery` 的 `planDeadlineContext` 保持未物化并可继续池化复用）；将最多 `32` 个聚合调用方内联至池化的 `presenceRemoteCoalesceBatch.membersInline`；以每对端单一定时器 `flushTimer` 替代每波次 `time.AfterFunc`；并以实例作用域池化的 `presenceRemoteBatchContext`（实现 `InstallLocalTimerNotifyToken`、复用可重置截止定时器并在归还与 `Close()` 时干净停止，通过 `testing/synctest` 零泄漏验证）替代每波次 `context.WithDeadline`。

- Add per-peer adaptive remote micro-coalescing to `PresenceAuthorityClient.EndpointsByTargetsInto` (with expanded bounded warm fan-out pool capacity) and upgrade `replication.internExchangeChannelKey` to a 4-way set-associative 2-hit intern table across `internal/infra/cluster` and `pkg/channel/replication` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: under concurrent multi-caller traffic targeting the same remote presence leader, `PresenceAuthorityClient` coalesces overlapping `EndpointsByTargetsInto` RPCs across a bounded `4 ms` per-peer wave (capped at `128` groups, `256` UIDs, and `32` waiters with detached pooled scratch buffers, immediate per-caller cancellation and all-cancel RPC abort, panic containment, and `maxPresenceBucketPoolWorkers` raised from `16` to `64` idle-expiring workers) while keeping a `0 ms` inline fast path for idle and single-goroutine sequential lookups, preserving strict linearizable authority lookups with zero stale caching and zero added latency on `SENDACK`; and expand `exchangeChannelKeyInternTable` from 1-way direct-mapped to 4-way set-associative (`4,096 × 4 = 16,384` entries with 2-hit admission and round-robin victim selection) to eliminate birthday-paradox conflict thrashing across thousands of active channels. / 在 `internal/infra/cluster` 与 `pkg/channel/replication` 中为 `PresenceAuthorityClient.EndpointsByTargetsInto` 引入每对端自适应远程微聚合（并扩大有界温工作池容量）及将 `replication.internExchangeChannelKey` 升级为 4-way 组相联 2-hit 驻留表（零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在多调用方并发请求同一远端在线主节点时，`PresenceAuthorityClient` 将重叠的 `EndpointsByTargetsInto` RPC 聚合进有界 `4 ms` 对端波次窗口（单批上限 `128` 组、`256` UID、`32` 调用方，配合分离池化草稿、单调用方即时取消与全员取消中止、panic 隔离，并将 `maxPresenceBucketPoolWorkers` 从 `16` 扩至 `64` 个空闲自回收工作协程），同时为空闲与单协程串行请求保持 `0 ms` 内联快路径，严守实时线性一致权威查询（零陈旧缓存、对 `SENDACK` 零新增延迟）；并将 `exchangeChannelKeyInternTable` 从 1-way 直接映射升级为 4-way 组相联（`4,096 × 4 = 16,384` 槽位，保留 2-hit 准入与轮转淘汰），消除数千活跃频道下的生日悖论冲突抖动分配。

- Add adaptive runtime-wide synchronized cross-Slot `ReadBarrier` wave coalescing, idle multi-voter single-Slot inline `ReadBarrier`, expanded `appendTimeoutPool` concurrency capacity, and `RecycleExecContext` on audited synchronous `RPCSlotChannelMetadata` across `pkg/slot/multiraft`, `pkg/cluster/channels`, and `pkg/cluster/net` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: under sustained multi-caller concurrency, `multiraft.Runtime` coalesces concurrent non-traced `ReadBarrier` and `ReadBarriers` arrivals across all local leader Slots onto a bounded `6 ms` synchronized wave window (driven by a lazy timer inside the existing ticker loop with zero extra goroutines and zero timers armed when idle, early flush at `64` parked callers, and busy-Slot `processSlot` fallback) while keeping a `0 ms` immediate inline fast path for idle and sequential single-caller workloads and preserving strict `raft.ReadOnlySafe` linearizability (every wave issues a fresh `RawNode.ReadIndex` round after arrival and waits for durable apply, flushing all ready leader Slots' heartbeats in one shared `Transport.Send` batch); extend `tryInlineReadBarrier` to idle multi-voter single-Slot `ReadBarrier` calls to avoid worker wakeups; raise `appendTimeoutPool` bounds (`maxAppendTimeoutTimers` / `maxAppendTimeoutCtxs`) from `32`/`64` to `256`/`256`; and enable `RecycleExecContext` for purely synchronous read-only `RPCSlotChannelMetadata`. / 在 `pkg/slot/multiraft`、`pkg/cluster/channels` 与 `pkg/cluster/net` 中引入自适应跨 Slot 同步 `ReadBarrier` 波次聚合、空闲多副本单 Slot inline `ReadBarrier`、`appendTimeoutPool` 高并发容量调优以及纯同步只读 `RPCSlotChannelMetadata` 执行上下文复用（零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在持续多调用方并发下，`multiraft.Runtime` 将各本地 Leader Slot 上的非追踪 `ReadBarrier`/`ReadBarriers` 请求停泊至有界 `6 ms` 跨 Slot 同步波次窗口（复用既有 ticker 协程与惰性定时器，零新增协程、空闲零定时器、单 Slot 满 `64` 条提前刷出、繁忙 Slot 回退 `processSlot` 即时刷出），在空闲与单线程串行路径保持 `0 ms` 即时内联快路径，并严格坚守 `raft.ReadOnlySafe` 线性一致性（每轮波次均在到达后发起全新 `RawNode.ReadIndex` 并等待持久化 apply，同时将所有就绪 Leader Slot 心跳合并至单次 `Transport.Send` 批处理发出）；将 `tryInlineReadBarrier` 扩展至空闲多副本单 Slot `ReadBarrier` 以避免工作协程唤醒；将 `appendTimeoutPool` 的 `maxAppendTimeoutTimers`/`maxAppendTimeoutCtxs` 上限从 `32`/`64` 提升至 `256`/`256`；并为纯同步只读的 `RPCSlotChannelMetadata` 启用 `RecycleExecContext`。

- Eliminate node/replication codec tails, diagnostics retained-TraceID slab pinning and steady-state index slice allocations, MetaDB/MessageDB key-value encoder re-allocations, and `slot/proxy` send-permission string cloning across `internal/access/node`, `pkg/channel/replication`, `internal/observability/diagnostics`, `pkg/db/meta`, `pkg/db/message`, and `pkg/slot/proxy` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: recognize built-in presence listeners (`tcp-wkproto`, `ws-gateway`, `tcp-mqtt`, `ws-mqtt`) inline in `readKnownPresenceListener` with a 64-slot 2-hit lock-free `presenceListenerInternTable` for custom listeners (`<= 64B`), and add non-escaping `decodeChannelAppendResponseOne` for `forwardSendOneCall` (`0 allocs/op`, removing `respResultsBuf`); add lock-free 2-hit admission (`exchangeChannelKeyLastHash`) to `replication.internExchangeChannelKey` so one-shot channels never box `&k` or evict warm channels; detach `event.TraceID` via `strings.Clone` in `diagnostics.cloneEvent` so retained events cannot pin 512-byte `traceIDBatchGenerator` slabs in live heap, and convert `boundedIndex`/`boundedRangeIndex` steady-state FIFO eviction to in-place `copy` shifts plus an O(1) circular `order` ring (`0 allocs/op`); pre-size `meta.encodeChannelValue` (`80B`), `meta.encodeUserChannelMembershipValue` (`57B`/`65B`), `meta.encodeKeyParts` (exact single growth), and `message.encodeMessageSystemPrefixWithCap` keys (`proposalByLast`, `entryIdentity`, `historyOffset`, `historyPoint`, `proposalByCommand`, `committedCursor`) to `1 alloc/op`; and add a bounded 8,192-slot 2-hit lock-free `sendPermStringInternTable` (`<= 96B`, detached via `strings.Clone` on promotion) in `slot/proxy.clonePermissionReadsInto` (`0 allocs/op` on warm hits). Verified across unit, `-race`, `-tags=integration` (`TestStoreReleasesEvictedIndexKeyMemory`), 7 core real-process E2E suites (`goroutine_monitor`, `single_node_send`, `cross_node_delivery`, `channel_failover`, `cold_hot_send`, `presence_generation`, `send_permission`), and 3-node 4,500 QPS `TestCloudMediumScaledRecipientHotPath` (`406.8 MiB` / `426.5 MB`, `gc_count_delta: 7`). / 消除节点/复制编解码尾部分配、诊断存储 `TraceID` 滞留分片钉死与索引稳态切片分配、MetaDB/MessageDB 键值编码重复扩容以及 `slot/proxy` 权限检查字符串克隆（覆盖 `internal/access/node`、`pkg/channel/replication`、`internal/observability/diagnostics`、`pkg/db/meta`、`pkg/db/message` 与 `pkg/slot/proxy`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `readKnownPresenceListener` 中内联识别内置在线监听名（`tcp-wkproto`、`ws-gateway`、`tcp-mqtt`、`ws-mqtt`）并辅以 64 槽位 2 次命中无锁 `presenceListenerInternTable` 复用自定义监听名（`<= 64B`），同时为 `forwardSendOneCall` 新增无逃逸 `decodeChannelAppendResponseOne` 消除 `respResultsBuf` 堆逃逸（`0 allocs/op`）；在 `replication.internExchangeChannelKey` 中加入无锁 2 次命中准入（`exchangeChannelKeyLastHash`），防止一次性频道产生 `&k` 装箱分配并驱逐热点频道；在 `diagnostics.cloneEvent` 中对 `event.TraceID` 执行 `strings.Clone` 解绑以消除常驻事件钉死 512 字节 `traceIDBatchGenerator` 分片造成的堆内存滞留，并将 `boundedIndex`/`boundedRangeIndex` 稳态满容量淘汰改为原地 `copy` 平移与 O(1) 循环队列 `order`（`0 allocs/op`）；对 `meta.encodeChannelValue`（`80B`）、`meta.encodeUserChannelMembershipValue`（`57B`/`65B`）、`meta.encodeKeyParts`（精确一次扩容）以及 `message.encodeMessageSystemPrefixWithCap` 各类系统键编码（`proposalByLast`、`entryIdentity`、`historyOffset`、`historyPoint`、`proposalByCommand`、`committedCursor`）做精确预分配降至 `1 alloc/op`；并在 `slot/proxy.clonePermissionReadsInto` 引入有界 8,192 槽位 2 次命中无锁 `sendPermStringInternTable`（`<= 96B`，晋升时经 `strings.Clone` 解绑，温命中 `0 allocs/op`）。已通过单元测试、`-race`、`-tags=integration`（`TestStoreReleasesEvictedIndexKeyMemory`）、7 组核心真实进程 E2E（含 `goroutine_monitor`、`single_node_send`、`cross_node_delivery`、`channel_failover`、`cold_hot_send`、`presence_generation`、`send_permission`）及三节点 4,500 QPS `TestCloudMediumScaledRecipientHotPath` 验证（`406.8 MiB` / `426.5 MB`，`gc_count_delta: 7`）。

- Eliminate Prometheus scrape, Channel runtime-meta hot-path cloning/projection, unpooled RPC `ExecContext`/node/replication codec, `slot/proxy` cohort closure, and gateway `TraceID` allocations across `pkg/goroutine`, `pkg/metrics`, `internal/app`, `pkg/cluster`, `pkg/cluster/channels`, `internal/infra/cluster`, `pkg/transport/internal/rpc`, `pkg/cluster/net`, `internal/access/node`, `pkg/channel/replication`, `pkg/slot/proxy`, and `internal/access/gateway` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add `goroutine.Registry.CollectorWithConstLabels` (pre-building all 8 `*prometheus.Desc`s and sorted `[]*dto.LabelPair`s once) and replace `prometheus.WrapRegistererWith` in `internal/app/wiring.go` with byte-for-byte identical exposition; store the four queue gauges on `runtimePressureQueuePublication`, cache immutable `promLabels`/descriptors in `boundQueueSeries` behind a copy-on-write `atomic.Pointer` snapshot, emit `runtimePressureFrozenGauge` directly, and avoid reflection `proto.Clone` on single-use `storageCommitBatchMetric.Write` via atomic ownership transfer (falling back to `proto.Clone` on repeat writes); add `ResolveAppendAuthorityReadOnly` / `ResolveChannelAppendAuthorityReadOnly` for scalar `AuthorityTarget` reads and `RawFreshRuntimeMetaSource` (`ReadRuntimeMetaFreshReadOnly`) + `cachedMetaMatchesRuntimeMeta` so `resolvePreparedAppendMeta` keeps its mandatory fresh Slot barrier while reusing warm immutable `metaCache` `ChannelKey` and `Replicas`/`ISR` slices on exact field match; track recyclability via `execFlagRecyclable` and co-allocate `inlineArmed` with unpooled `serviceExecContext` (unpooled contexts still never recycle) while enabling `RecycleExecContext` for purely synchronous read-only `RPCSlotRuntimeMetadata` and `RPCNodeMessageUpdates`; factor `ForwardSendOne` to remove its escaping `defer` closure and add bounded lock-free 4,096-slot intern tables for repeated `rawDevice` strings in `decodePresenceEndpointsByTargetsResultsWithGroupsInto` (`0 allocs/op`) and repeated `ChannelID` keys in `replication.decodeChannelIdentityInto` (`0 allocs/op` on `DecodeExchangeBatchResultInto`); pre-bind `sendPermCohortRunScratch.publishFn` once per pooled scratch (`0 allocs/op`) and batch `newTraceID` into pooled 16-ID (512-byte) `crypto/rand`-backed immutable hex slabs. Verified across unit, `-race`, 6 core real-process E2E suites (`goroutine_monitor`, `single_node_send`, `cross_node_delivery`, `channel_failover`, `cold_hot_send`, `presence_generation`), and 3-node 4,500 QPS `TestCloudMediumScaledRecipientHotPath` (`410.2 MiB` / `430.2 MB`, `gc_count_delta: 6`). / 消除 Prometheus 指标采集、Channel 运行态元数据克隆/投影、非池化 RPC `ExecContext` 与节点/复制编解码、`slot/proxy` 队列发布闭包及网关 `TraceID` 热路径内存分配（覆盖 `pkg/goroutine`、`pkg/metrics`、`internal/app`、`pkg/cluster`、`pkg/cluster/channels`、`internal/infra/cluster`、`pkg/transport/internal/rpc`、`pkg/cluster/net`、`internal/access/node`、`pkg/channel/replication`、`pkg/slot/proxy` 与 `internal/access/gateway`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：新增 `goroutine.Registry.CollectorWithConstLabels`（一次性预构建全部 8 个 `*prometheus.Desc` 与有序 `[]*dto.LabelPair`）并在 `internal/app/wiring.go` 替代 `prometheus.WrapRegistererWith`（文本输出逐字节一致）；将 4 项队列指标直接存入 `runtimePressureQueuePublication`，在写时复制 `atomic.Pointer` 快照下通过 `boundQueueSeries` 缓存不可变标签与描述符并直出 `runtimePressureFrozenGauge`，同时在 `storageCommitBatchMetric.Write` 中通过原子首写移交消除单次抓取的 `proto.Clone` 反射开销（重复写回退 `proto.Clone`）；新增 `ResolveAppendAuthorityReadOnly`/`ResolveChannelAppendAuthorityReadOnly` 供标量 `AuthorityTarget` 提取跳过元数据深拷贝，并新增 `RawFreshRuntimeMetaSource`（`ReadRuntimeMetaFreshReadOnly`）与 `cachedMetaMatchesRuntimeMeta` 使 `resolvePreparedAppendMeta` 在每次严格执行新鲜 Slot 栅栏的前提下于字段完全一致时复用温缓存不可变 `ChannelKey` 及 `Replicas`/`ISR` 切片；通过 `execFlagRecyclable` 区分可回收标记并将 `inlineArmed` 与非池化 `serviceExecContext` 合并分配（保持非池化上下文永不回收），同时为纯同步只读的 `RPCSlotRuntimeMetadata` 与 `RPCNodeMessageUpdates` 开启 `RecycleExecContext`；重构 `ForwardSendOne` 消除逃逸 `defer` 闭包，并为 `decodePresenceEndpointsByTargetsResultsWithGroupsInto` 的 `rawDevice` 与 `replication.decodeChannelIdentityInto` 的 `ChannelID` 引入有界无锁 4,096 槽位驻留表（温路径 `0 allocs/op`）；在池化 `sendPermCohortRunScratch` 初始化时预绑定 `publishFn`（`0 allocs/op`），并将 `newTraceID` 改为基于 `crypto/rand` 的池化 16 条（512 字节）不可变十六进制分片批量生成。已通过单元测试、`-race`、6 组核心真实进程 E2E（含 `goroutine_monitor`、`single_node_send`、`cross_node_delivery`、`channel_failover`、`cold_hot_send`、`presence_generation`）及三节点 4,500 QPS `TestCloudMediumScaledRecipientHotPath` 验证（`410.2 MiB` / `430.2 MB`，`gc_count_delta: 6`）。

- Eliminate background observability gathering, Raft `ReadBarrier` wave/batch-key/error-slice, `MetaDB` subscriber/runtime-meta, encrypted `RECV` wire-encoding, person-channel/trace-key, and synchronous trace-context wrapper allocations across `pkg/metrics`, `pkg/goroutine`, `pkg/db/internal/engine`, `pkg/slot/multiraft`, `pkg/cluster`, `pkg/slot/proxy`, `pkg/db/internal/rowcodec`, `pkg/db/meta`, `pkg/protocol/wkprotoenc`, `pkg/gateway/wkprotoenc`, `pkg/protocol/codec`, `pkg/gateway/protocol/wkproto`, `pkg/protocol/channelid`, `pkg/observability/sendtrace`, `pkg/observability/rpctrace`, `internal/access/node`, and `internal/runtime/channelappend` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: register only the 7 sampled Gateway/Message/Delivery collectors in a private `dashboardReg` inside `DashboardCollector` instead of invoking full-registry `c.registry.Gather()` every second, replace deep `proto.Clone` in `appendChannelRuntimePromotedFamilies` with shallow top-level `dto.MetricFamily` aliasing, cache immutable sorted `promLabels` per catalog task in `goroutine.Registry.Collect`, and cache `WALFsyncSnapshot` in `engine.DB.MetricsSnapshot()` fenced by a per-sync `syncEpoch` and Pebble WAL/flush counters; alternate retained `nextReadWave`/`nextReadWaveScratch` slices (capped at `64`, zeroed on return), inline `[8]readBarrierKey` on `readBarrierRequest`, and add `ReadBarriersInto`/`ReadSlotBarriersInto` reusing `sendPermServeScratch.barrierErrs` (`0 allocs/op`); add non-escaping `rowcodec.PutSingleUint64Column` for `encodeSubscriberValueInto` (`0 allocs/op`), track per-channel downstream `subscriberRows` readers (`Batch.addSubscriberReadOp` / `hasLaterSubscriberReaderFor`) so production Raft `ApplyBatch` commits with trailing `SetSlotAppliedIndex` or disjoint channels skip `subscriberRows` map and per-UID `string(key)` allocations while preserving same-channel overlay visibility, and pack `decodeChannelRuntimeMetaValue` `Replicas`+`ISR` into one full-slice-isolated backing slice (`<= 1 alloc/op` when `WriteFenceToken` is empty) while using `w.BorrowedBytes()` on encode; add `SealRecvPacketWithCryptoHexInto` + `codec.WKProto.EncodeRecvWithMsgKeyInto` backed by `pooledSealedRecv.msgKey` so encrypted `RecvPacket` `EncodeOwned` runs at `0 allocs/op`; add fixed-size lock-free `atomic.Pointer` caches for `channelid.EncodePersonChannel`/`NormalizePersonChannel` (`16,384` slots) and `sendtrace.ChannelKeyFromID` (`8,192` slots, `0 allocs/op` on warm hits); and add pooled synchronous `sendtrace.AcquireAppendRPCReference` and `rpctrace.AcquireTerminalCapture` scopes (`Release` strictly after synchronous completion / clean RPC return) across `internal/access/node` and `internal/runtime/channelappend` (`0` extra allocs/op with `sendtrace` enabled). Verified across unit, `-race`, `-tags=integration`, 6 core real-process E2E suites (`goroutine_monitor`, `single_node_send`, `cross_node_delivery`, `channel_failover`, `cold_hot_send`, `presence_generation`), and 3-node 4,500 QPS `TestCloudMediumScaledRecipientHotPath` (`429.7 MiB` / `450.5 MB`, `gc_count_delta: 7`). / 消除后台观测全量采集、Raft `ReadBarrier` 波次/键切片/错误切片、`MetaDB` 订阅者与运行态元数据、加密 `RECV` 编码、单聊频道 ID/追踪键及同步追踪上下文包装分配（覆盖 `pkg/metrics`、`pkg/goroutine`、`pkg/db/internal/engine`、`pkg/slot/multiraft`、`pkg/cluster`、`pkg/slot/proxy`、`pkg/db/internal/rowcodec`、`pkg/db/meta`、`pkg/protocol/wkprotoenc`、`pkg/gateway/wkprotoenc`、`pkg/protocol/codec`、`pkg/gateway/protocol/wkproto`、`pkg/protocol/channelid`、`pkg/observability/sendtrace`、`pkg/observability/rpctrace`、`internal/access/node` 与 `internal/runtime/channelappend`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `DashboardCollector` 内使用独立私有 `dashboardReg` 仅注册每秒采样的 7 个 Gateway/Message/Delivery 指标，避免每秒触发全注册表 `c.registry.Gather()`，在 `appendChannelRuntimePromotedFamilies` 中以顶层浅拷贝 `dto.MetricFamily` 替代 `proto.Clone`，在 `goroutine.Registry.Collect` 预构建并缓存不可变有序 `promLabels`，并在 `engine.DB.MetricsSnapshot()` 中按 `syncEpoch` 及 Pebble WAL/flush 计数缓存 `WALFsyncSnapshot`；在 `pkg/slot/multiraft` 交替复用 `nextReadWave`/`nextReadWaveScratch`（上限 `64`、归还时清零）、在 `readBarrierRequest` 内联 `[8]readBarrierKey`，并新增 `ReadBarriersInto`/`ReadSlotBarriersInto` 复用 `sendPermServeScratch.barrierErrs`（`0 allocs/op`）；新增无逃逸 `rowcodec.PutSingleUint64Column` 使 `encodeSubscriberValueInto` 达 `0 allocs/op`，按频道追踪后续 `subscriberRows` 读取者（`Batch.addSubscriberReadOp` / `hasLaterSubscriberReaderFor`）使带尾部 `SetSlotAppliedIndex` 或跨频道批处理的真实 Raft `ApplyBatch` 跳过 `subscriberRows` map 及逐 UID `string(key)` 分配并保持同频道可见性，在 `decodeChannelRuntimeMetaValue` 将 `Replicas` 与 `ISR` 合并单次三索引隔离切片分配（空 `WriteFenceToken` 时 `<= 1 alloc/op`）并在编码端改用 `w.BorrowedBytes()`；新增 `SealRecvPacketWithCryptoHexInto` 与 `codec.WKProto.EncodeRecvWithMsgKeyInto`（配合 `pooledSealedRecv.msgKey`）使加密 `RecvPacket` 的 `EncodeOwned` 降至 `0 allocs/op`；为 `channelid.EncodePersonChannel`/`NormalizePersonChannel`（`16,384` 槽）与 `sendtrace.ChannelKeyFromID`（`8,192` 槽）引入固定大小无锁 `atomic.Pointer` 缓存（温命中 `0 allocs/op`）；并在 `internal/access/node` 与 `internal/runtime/channelappend` 接入池化同步作用域 `sendtrace.AcquireAppendRPCReference` 与 `rpctrace.AcquireTerminalCapture`（仅在同步/无错返回后回收，开启 `sendtrace` 时 `0` 额外分配）。已通过全量单元测试、`-race`、`-tags=integration`、6 组核心真实进程 E2E（含 `goroutine_monitor`、`single_node_send`、`cross_node_delivery`、`channel_failover`、`cold_hot_send`、`presence_generation`）及三节点 4,500 QPS `TestCloudMediumScaledRecipientHotPath` 验证（`429.7 MiB` / `450.5 MB`，`gc_count_delta: 7`）。

- Eliminate high-channel-churn Pebble metadata read CPU, per-batch helper goroutine churn, Raft slot snapshot & apply-entry allocations, and SEND hot-path deadline/trace/sendack micro-allocations across `pkg/db/message`, `pkg/db/meta`, `pkg/slot/fsm`, `pkg/slot/multiraft`, `pkg/slot/proxy`, `pkg/observability/sendtrace`, `internal/runtime/delivery`, `internal/runtime/channelappend`, `internal/usecase/message`, `internal/observability/diagnostics`, `internal/access/gateway`, and `internal/access/node` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: warm-cache `authorityPromise` and `retentionReadGeneration()`-fenced MQTT activation/source absence witnesses across `channelWarmState` in `pkg/db/message` (fencing MQTT activation staging through `beginRetentionMutation()`, scrubbing on eviction, and never caching present MQTT rows so corruption/deletion detection stays fail-closed, `0 allocs/op` on warm hits); replace per-batch/per-cohort `goroutine.SafeGo` spawns in `pkg/slot/proxy` (`slotBatchWorkerPool` & `cohortWorkerPool`, `10s` idle TTL, drained on `CloseSendPermissionReads`) and `internal/runtime/delivery` (`ownerPushWorkerPool` & `boundedRunDispatchPool`, closed on `Stop`/`Quiesce` and restartable, plus stack `[inlineOwnerBuckets]PlanFailureSample`) with bounded pre-labeled persistent helper worker pools; add `ExportHashSlotSnapshotWithPrefix` (`PrefixSnapshotStateMachine` with `25%` growth headroom, stamping the 20-byte snapshot header in place without a second copy) and `BorrowedApplyCommandStateMachine` with pooled `storageWork.applyDataSlab` (capped at `64 KiB`, used strictly for `w.apply.Entries` on normal entries while keeping `w.append.Entries` detached for `MemoryStorage`, `0 allocs/op` on warm borrowed apply clones); recycle clean `*sendDeadlineContext` instances in `message.App.submitBatchEachOne` strictly when paired with `ephemeralContextBatchAdmission` (`OrderedSubmitter` clearing `item.Context` before callbacks, retiring on any error/cancel/expiry/`Done()` observation, `0 allocs/op` steady-state); add `sendtrace.RPCReferenceValueSink` / `RecordWithRPCReference` implemented by `diagnostics.SendTraceSink` (`AttemptStore.RecordTraceRPCValue`) and wired across `channelappend`, `access/node`, and `slot/proxy` to avoid heap-cloning `RPCReference` before sampling (`0 allocs/op` on sampled-out events); and pool `*frame.SendackPacket` in `gateway.writeSendack` gated on `session.OutboundFrameReuseHint` (`0 allocs/op` on synchronous-encoding gateway sessions while preserving distinct packets for retaining mocks). Verified across unit, `-race`, `-tags=integration`, 5 core real-process E2E suites, and 3-node 4,500 QPS `TestCloudMediumScaledRecipientHotPath` (`435.3 MiB` / `456.4 MB`, `gc_count_delta: 7`). / 消除高频道周转 Pebble 元数据读 CPU、按批协程创建抖动、Raft Slot 快照与日志应用拷贝以及 SEND 热路径超时/追踪/回包微分配（覆盖 `pkg/db/message`、`pkg/db/meta`、`pkg/slot/fsm`、`pkg/slot/multiraft`、`pkg/slot/proxy`、`pkg/observability/sendtrace`、`internal/runtime/delivery`、`internal/runtime/channelappend`、`internal/usecase/message`、`internal/observability/diagnostics`、`internal/access/gateway` 与 `internal/access/node`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `pkg/db/message` 中通过 `channelWarmState` 跨轮次温缓存 `authorityPromise` 及受 `retentionReadGeneration()` 栅栏保护的 MQTT 激活/源缺失见证（将 MQTT 激活暂存纳入 `beginRetentionMutation()` 栅栏、逐出时清空、永不缓存已存在 MQTT 行以确保损坏/删除立即失败关闭，温命中 `0 allocs/op`）；在 `pkg/slot/proxy`（`slotBatchWorkerPool` 与 `cohortWorkerPool`，`10s` 空闲退出并在 `CloseSendPermissionReads` 时排空）与 `internal/runtime/delivery`（`ownerPushWorkerPool` 与 `boundedRunDispatchPool`，随 `Stop`/`Quiesce` 关闭且支持重启，并栈分配 `[inlineOwnerBuckets]PlanFailureSample`）中以有界预标注持久辅助工作池替代按批/按队列 `goroutine.SafeGo`；在 `pkg/db/meta`、`pkg/slot/fsm` 与 `pkg/slot/multiraft` 新增 `ExportHashSlotSnapshotWithPrefix`（`PrefixSnapshotStateMachine` 与 `25%` 增长余量，原地写入 20 字节快照头消除二次拷贝）与 `BorrowedApplyCommandStateMachine` 池化 `storageWork.applyDataSlab`（上限 `64 KiB`，严格仅用于普通条目 `w.apply.Entries` 而保持 `w.append.Entries` 独立，温克隆 `0 allocs/op`）；在 `message.App.submitBatchEachOne` 中对实现 `ephemeralContextBatchAdmission` 的 `OrderedSubmitter`（回调前清空 `item.Context`）启用清洁 `*sendDeadlineContext` 回收（遇错误、取消、超时或 `Done()` 观察即退池，稳态 `0 allocs/op`）；新增 `sendtrace.RPCReferenceValueSink`/`RecordWithRPCReference` 并由 `diagnostics.SendTraceSink`（含 `AttemptStore.RecordTraceRPCValue`）实现，接入 `channelappend`、`access/node` 与 `slot/proxy`，在采样淘汰事件上完全消除 `RPCReference` 堆克隆（`0 allocs/op`）；在 `gateway.writeSendack` 中按 `session.OutboundFrameReuseHint` 门控池化 `*frame.SendackPacket`（同步编码真实会话 `0 allocs/op`，保留帧指针的测试桩保持独立分配）。已通过全量单元测试、`-race`、`-tags=integration`、5 组核心真实进程 E2E 及三节点 4,500 QPS `TestCloudMediumScaledRecipientHotPath` 验证（`435.3 MiB` / `456.4 MB`，`gc_count_delta: 7`）。

- Eliminate high-channel-churn `channelWriter` timer/cancel-context, single-item admission, `MetaDB` primary-scan & runtime-meta encode/read, `slot/fsm` subscriber-limit validation, single-route delivery RPC codec, and Controller snapshot/watch-clone hot-path allocations across `internal/runtime/channelappend`, `internal/usecase/message`, `pkg/db/internal/engine`, `pkg/db/meta`, `pkg/slot/fsm`, `pkg/slot/proxy`, `internal/access/node`, `pkg/controller/state`, `pkg/controller/fsm`, `pkg/controller`, `pkg/cluster/control`, `pkg/cluster`, and `pkg/cluster/channels` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add `Group`-scoped `coalesceTimerPool` (`maxCoalesceTimers = 64`, `testing/synctest`-safe) and `appendCancelPool`/`appendCancelContext` (replacing `context.WithCancel` in `append.go`/`agent_guard.go` with lazy `Done()`, chained `InstallLocalTimerNotify`/`InstallCancelNotify`, and clean-only recycling), plus `OrderedSubmitter.SubmitOne` (wired into `message.App.submitBatchEachOne`, `0 allocs/op` per single-item callback); add closure-free `engine.AcquireViewIter`/`ReleaseViewIter` and pooled `scanPrimaryScratch` for `MetaDB.Table.scanPrimary` (empty `ListChannelRuntimeMetaPage <= 3 allocs/op`), skip `cloneUint64SlicePair` in `encodeChannelRuntimeMetaValue` when `Replicas`/`ISR` are already canonical, and add `GetChannelRuntimeMetaFreshReadOnly` for `handleRuntimeMetaRPC` and `SlotMetaSource.ResolveChannelMetaFresh` (keeping public `GetChannelRuntimeMetaFresh` detached); add an O(n) zero-alloc raw-byte-sum fast path in `ValidateSubscriberCommandLimits` and `canonicalMembershipBatch` (`0 allocs/op` when raw bytes fit); pack `ChannelID` and `routes[0].UID` into `scratch.arena` for single-route (`routeCount == 1`) `decodeOnlineDeliveryPushRequestInto` (`<= 1 alloc/op` while preserving per-route isolation on multi-route pushes); and eliminate redundant ~20 KiB `PresenceState.Generations` clones across health heartbeats and background loops via `ClusterState.CloneWithoutPresence`, `Snapshot.CloneWithoutPresence`, `StateMachine.SnapshotForRuntime`, `WatchWake` coalesced wakeups, `HasLocalTasks` (`0 allocs/op`), `LocalSnapshotWithoutPresence` (used by `PreferredLeaderReconciler` and `RepairScanner`), and `LocalSnapshotIfPresenceUnchanged` in `Node.refreshControlSnapshot`. Verified across unit, `-race`, `-tags=integration`, 5 core real-process E2E suites, and 3-node 4,500 QPS `TestCloudMediumScaledRecipientHotPath` (`441.2–455.6 MiB` / `462.6–477.8 MB`, `gc_count_delta: 7–9`). / 消除高频道周转 `channelWriter` 定时器与取消上下文、单条提交、MetaDB 主键扫描与运行态元数据编解码、`slot/fsm` 订阅者限额校验、单路由投递编解码以及 Controller 快照与 Watch 克隆热路径内存分配（覆盖 `internal/runtime/channelappend`、`internal/usecase/message`、`pkg/db/internal/engine`、`pkg/db/meta`、`pkg/slot/fsm`、`pkg/slot/proxy`、`internal/access/node`、`pkg/controller/state`、`pkg/controller/fsm`、`pkg/controller`、`pkg/cluster/control`、`pkg/cluster` 与 `pkg/cluster/channels`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `channelappend.Group` 新增实例作用域 `coalesceTimerPool`（上限 `64`，兼容 `testing/synctest`）与 `appendCancelPool`/`appendCancelContext`（替代 `append.go`/`agent_guard.go` 中的 `context.WithCancel`，延迟物化 `Done()`、链式传递 `InstallLocalTimerNotify`/`InstallCancelNotify` 并仅在干净完成时回收），并新增 `OrderedSubmitter.SubmitOne` 接入 `message.App.submitBatchEachOne`（单条回调 `0 allocs/op`）；新增无闭包 `engine.AcquireViewIter`/`ReleaseViewIter` 与池化 `scanPrimaryScratch` 优化 `MetaDB.Table.scanPrimary`（空 `ListChannelRuntimeMetaPage <= 3 allocs/op`），在 `encodeChannelRuntimeMetaValue` 对已规范化的 `Replicas`/`ISR` 跳过 `cloneUint64SlicePair`，并为 `handleRuntimeMetaRPC` 与 `SlotMetaSource.ResolveChannelMetaFresh` 新增 `GetChannelRuntimeMetaFreshReadOnly`（同时保持公开 `GetChannelRuntimeMetaFresh` 完全分离）；在 `ValidateSubscriberCommandLimits` 与 `canonicalMembershipBatch` 新增 O(n) 零分配字节上界快路径（未超限时 `0 allocs/op`）；在 `decodeOnlineDeliveryPushRequestInto` 中对单路由（`routeCount == 1`）将 `ChannelID` 与 `routes[0].UID` 打包进共享 `scratch.arena`（`<= 1 alloc/op`，多路由群发保持独立隔离）；通过 `ClusterState.CloneWithoutPresence`、`Snapshot.CloneWithoutPresence`、`StateMachine.SnapshotForRuntime`、`WatchWake` 合并唤醒、`HasLocalTasks`（`0 allocs/op`）、`LocalSnapshotWithoutPresence`（供 `PreferredLeaderReconciler` 与 `RepairScanner` 使用）及 `Node.refreshControlSnapshot` 的 `LocalSnapshotIfPresenceUnchanged` 消除健康心跳与后台巡检对 ~20 KiB `PresenceState.Generations` 的重复克隆。已通过全量单元测试、`-race`、`-tags=integration`、5 组核心真实进程 E2E 及三节点 4,500 QPS `TestCloudMediumScaledRecipientHotPath` 验证（`441.2–455.6 MiB` / `462.6–477.8 MB`，`gc_count_delta: 7–9`）。

- Eliminate in-flight Raft `ReadBarrier` heartbeat amplification, `MetaDB` primary-scan/snapshot/subscriber-batch, Controller presence-read & snapshot-clone, Presence multi-leader fanout, deadline-context, and permission-codec hot-path allocations across `pkg/slot/multiraft`, `pkg/slot/proxy`, `pkg/db/internal/keycodec`, `pkg/db/meta`, `pkg/controller/fsm`, `pkg/controller`, `pkg/controller/server`, `pkg/cluster`, `pkg/cluster/channels`, `internal/infra/cluster`, `internal/runtime/delivery`, and `internal/app` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: coalesce concurrent non-traced `ReadBarrier`/`ReadBarriers` arrivals behind an active live unconfirmed `ReadIndex` round into one bounded `nextReadWave` flushed as a single fresh `ReadIndex` round upon confirmation (with 2-pass `tryInlineStep` forwarding and `processTick` fallback) and bump `storageWork` `inlineStorageRespCap` from `4` to `8`; optimize `MetaDB.Table.scanPrimary` with stack prefix/span buffers (`keycodec.AppendPrefixEnd`), `Iter.KeyView`/`Iter.ValueView`, alternating `[4]KeyPart` scratch buffers, and bounded initial row capacity (`min(limit, 16)`), add a rolling `slotSnapshotAvgBytes` hint for cold `ExportHashSlotSnapshot` calls, and skip write-only `subscriberRows` overlay entries on the final deduplicated op of a `Batch`; add targeted `StateMachine.ReadPresenceGeneration(hashSlot)` for `controller.Runtime.GetPresenceGeneration`, skip redundant `localState` cloning in `controller/server.Server.refreshFromStateSource` on unchanged `(Revision, AppliedRaftIndex, Checksum)`, and add `cluster.Node.applyOwnedSnapshot` plus a `readOnlyControlSnapshotObserver` marker for read-only metrics observers; run `<= 1` remote leader inline in `PresenceAuthorityClient` and dispatch multi-remote-leader presence fanout through a bounded idle-expiring warm worker pool (`maxPresenceBucketPoolWorkers = 16`, `2s` idle TTL, closed on `internal/app` lifecycle stop/rollback); chain `appendTimeoutContext.InstallLocalTimerNotify` into `cancelNotifyContext` parents and safely recycle clean `appendTimeoutContext` and `planDeadlineContext` instances (`0 allocs/op` steady-state, retiring on error/panic/cancel/`Done()` observation); and add a 16-slot inline string deduplication table to `spJSONDecoder` for repeated `UID`/`ChannelID` values in `pkg/slot/proxy`. In the real 3-node 4,500 QPS E2E `TestCloudMediumScaledRecipientHotPath`, cluster `allocated_bytes` drops further to `448.7–452.9 MiB` (`470.4–474.9 MB`) with `gc_count_delta: 7–8`. / 消除在途 Raft `ReadBarrier` 心跳放大、`MetaDB` 主键扫描/快照/订阅批量写入、Controller 在线代次读取与快照克隆、Presence 多主并发扇出、超时上下文及权限编解码热路径分配（覆盖 `pkg/slot/multiraft`、`pkg/slot/proxy`、`pkg/db/internal/keycodec`、`pkg/db/meta`、`pkg/controller/fsm`、`pkg/controller`、`pkg/controller/server`、`pkg/cluster`、`pkg/cluster/channels`、`internal/infra/cluster`、`internal/runtime/delivery` 与 `internal/app`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在存在活跃未确认 `ReadIndex` 轮次时将并发非追踪 `ReadBarrier`/`ReadBarriers` 请求合并停泊至有界 `nextReadWave`，在上一轮确认后立即合并发起单轮全新 `ReadIndex`（配合 `tryInlineStep` 两趟直发与 `processTick` 兜底，严格保持线性一致性），并将 `storageWork` 的 `inlineStorageRespCap` 从 `4` 提升至 `8`；在 `MetaDB.Table.scanPrimary` 中改用栈上前驱/范围缓冲（`keycodec.AppendPrefixEnd`）、`Iter.KeyView`/`Iter.ValueView`、双 `[4]KeyPart` 交替草稿与有界初始行容量（`min(limit, 16)`），为冷启动 `ExportHashSlotSnapshot` 增加滚动平均容量提示 `slotSnapshotAvgBytes`，并在 `Batch` 最后一个去重操作上跳过只写不读的 `subscriberRows` 叠加表；新增定向 `StateMachine.ReadPresenceGeneration(hashSlot)` 供 `controller.Runtime.GetPresenceGeneration` 避免全量克隆 256 个代次，在 `controller/server.Server.refreshFromStateSource` 中于 `(Revision, AppliedRaftIndex, Checksum)` 未变时跳过冗余 `localState` 克隆，并新增 `cluster.Node.applyOwnedSnapshot` 与只读指标观察者标记 `readOnlyControlSnapshotObserver`；在 `PresenceAuthorityClient` 中对 `<= 1` 个远端主节点改走本协程内联执行，多远端主节点扇出复用有界自动过期工作协程池（上限 `16`、`2s` 空闲退出并在 `internal/app` 生命周期停机/回滚时关闭）；为 `appendTimeoutContext.InstallLocalTimerNotify` 接入 `cancelNotifyContext` 父链，并对干净同步完成的 `appendTimeoutContext` 与 `planDeadlineContext` 引入安全池化复用（稳态 `0 allocs/op`，任何错误、panic、取消或 `Done()` 观察均自动退回 GC）；在 `pkg/slot/proxy` 的 `spJSONDecoder` 中加入 16 槽位内联字符串去重表复用批次内重复 `UID`/`ChannelID`。真实三节点 4,500 QPS E2E `TestCloudMediumScaledRecipientHotPath` 集群 `allocated_bytes` 进一步降至 `448.7–452.9 MiB`（`470.4–474.9 MB`），`gc_count_delta` 为 `7–8`。

- Eliminate context-notify wrapper, channel-registry, MQTT storage protection, Raft slot snapshot, ultra-large recipient dispatch, and control-plane snapshot hot-path allocations across `internal/app`, `pkg/observability/sendtrace`, `pkg/observability/rpctrace`, `internal/runtime/delivery`, `pkg/transport/internal/conn`, `internal/access/node`, `pkg/db/message`, `pkg/channel/store`, `pkg/channel/replication`, `pkg/db/meta`, `pkg/slot/fsm`, `internal/runtime/channelappend`, `pkg/controller`, `pkg/cluster/control`, `pkg/cluster`, `internal/infra/backup`, and `internal/usecase/message` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: release pooled single-item `Future`s via `defer future.Release()` in `channelAppendAuthorityLocal.SubmitOneForAuthority`; forward `InstallLocalTimerNotify`/`InstallLocalTimerNotifyToken`/`InstallCancelNotify` strictly to immediate parents through value-only `sendtrace` (`WithAppendRPCReference`, `WithGatewayAttempt`, `PermissionAttempts.WithContext`) and `rpctrace` (`WithTerminalCapture`, `WithPassiveTerminalCapture`, `With`, `WithAppendPhaseObserver`) wrappers while fusing `TerminalCapture` into its wrapper (`1 allocs/op`) and adding `RPCReferenceValueForTerminal` (`0 allocs/op`); add 4-slot inline multi-waiter `InstallLocalTimerNotifyToken`/`DetachLocalTimerNotifyToken` to `planDeadlineContext` (`BenchmarkPlanDeadlineMultiWaiterInstallDetach`: `38.6 ns/op, 0 B/op, 0 allocs/op`) and prefer it in `Conn.callInternal`; add direct `MessageDB.MQTTStorageProtectionByKey` (`Exists` fast path falling back to pinned `NewSnapshot` only when activation or source exists, `BenchmarkMQTTStorageProtectionAbsent/by_key_fastpath`: `357.4 ns/op, 0 B/op, 0 allocs/op`) wired through `MessageDBFactory.MQTTStorageProtection` and `replication.storeAdapter.storageProtected`; recycle non-log-exposed `channelEntry` structs via a bounded `256`-entry freelist under `channelRegistry.mu` (`BenchmarkChannelRegistryAcquireReleaseEntry`: `96.5 ns/op, 0 B/op, 0 allocs/op`); use `Iter.KeyView`/`Iter.ValueView` and per-HashSlot size hints in `MetaDB.ExportHashSlotSnapshot` (`BenchmarkExportHashSlotSnapshotSteadyState`: `20 allocs/op` for 500 entries) and remove the redundant `snap.Data` copy in `slot/fsm.stateMachine.Snapshot`; chunk ultra-large (`> 16,384`) non-paged recipient dispatches into `8,192`-aligned pooled large-tier windows (`BenchmarkDispatchUltraLargeRecipients25k`: `0 B/op, 0 allocs/op`); add narrow `LocalScheduledBackupState` to avoid full `ClusterState.Clone` in `ScheduledControllerStateStore.Load`, read `controlSnapshot.HashSlots` directly in `Node.scanChannelRuntimeMetaSlotPage`, skip redundant `r.snapshot = snap.Clone()` in unchanged `control.Runtime.LocalSnapshot`, and reuse normalized person channel IDs across `checkSendPermissionsBatchInto` (`BenchmarkCheckSendPermissionsBatchPersonPeerUID`: `24 B/op, 1 allocs/op`). In the real 3-node 4,500 QPS E2E `TestCloudMediumScaledRecipientHotPath`, cluster `allocated_bytes` drops further to `468.1 MiB` (`490.9 MB`) with `gc_count_delta: 7`. / 消除观测上下文包装、频道注册表、MQTT 存储保护探测、Slot 快照导出、超大群分发及控制面快照克隆热路径分配（覆盖 `internal/app`、`pkg/observability/sendtrace`、`pkg/observability/rpctrace`、`internal/runtime/delivery`、`pkg/transport/internal/conn`、`internal/access/node`、`pkg/db/message`、`pkg/channel/store`、`pkg/channel/replication`、`pkg/db/meta`、`pkg/slot/fsm`、`internal/runtime/channelappend`、`pkg/controller`、`pkg/cluster/control`、`pkg/cluster`、`internal/infra/backup` 与 `internal/usecase/message`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `channelAppendAuthorityLocal.SubmitOneForAuthority` 中补齐 `defer future.Release()` 回收池化单条 `Future`；让 `sendtrace`（`WithAppendRPCReference`、`WithGatewayAttempt`、`PermissionAttempts.WithContext`）与 `rpctrace`（`WithTerminalCapture`、`WithPassiveTerminalCapture`、`With`、`WithAppendPhaseObserver`）的纯值上下文包装器向直接父上下文透传 `InstallLocalTimerNotify`/`InstallLocalTimerNotifyToken`/`InstallCancelNotify`（遇中间 `WithCancel`/`WithTimeout` 自动止步），将 `TerminalCapture` 与上下文合并单次分配（`1 allocs/op`）并新增零分配 `RPCReferenceValueForTerminal`；为 `planDeadlineContext` 增加 4 槽位内联多等待者 `InstallLocalTimerNotifyToken`/`DetachLocalTimerNotifyToken`（`BenchmarkPlanDeadlineMultiWaiterInstallDetach` 达 `38.6 ns/op, 0 B/op, 0 allocs/op`）并在 `Conn.callInternal` 中优先接入；新增基于 `Exists` 快路径的 `MessageDB.MQTTStorageProtectionByKey`（仅在存在激活或源键时回退固定快照，`BenchmarkMQTTStorageProtectionAbsent/by_key_fastpath` 达 `357.4 ns/op, 0 B/op, 0 allocs/op`），经 `MessageDBFactory.MQTTStorageProtection` 接入 `replication.storeAdapter.storageProtected` 跳过 `ChannelStore` 开关；在 `channelRegistry.mu` 下通过有界 `256` 槽位空闲链表复用未暴露给 `*ChannelLog` 的 `channelEntry`（`BenchmarkChannelRegistryAcquireReleaseEntry` 达 `96.5 ns/op, 0 B/op, 0 allocs/op`）；在 `MetaDB.ExportHashSlotSnapshot` 中改用 `Iter.KeyView`/`Iter.ValueView` 与按 HashSlot 维护的容量提示（500 条 `BenchmarkExportHashSlotSnapshotSteadyState` 降至 `20 allocs/op`），并移除 `slot/fsm.stateMachine.Snapshot` 中对 `snap.Data` 的二次拷贝；将超过 `16,384` 的非分页超大群分发按 `8,192` 对齐分块以复用大群缓冲池（`BenchmarkDispatchUltraLargeRecipients25k` 达 `0 B/op, 0 allocs/op`）；新增窄读取接口 `LocalScheduledBackupState` 避免 `ScheduledControllerStateStore.Load` 全量克隆 `ClusterState`，在 `Node.scanChannelRuntimeMetaSlotPage` 直接读取 `HashSlots`，在 `control.Runtime.LocalSnapshot` 稳态未变时跳过冗余 `snap.Clone()`，并在 `checkSendPermissionsBatchInto` 中复用已规范化的单聊频道 ID（`BenchmarkCheckSendPermissionsBatchPersonPeerUID` 降至 `24 B/op, 1 allocs/op`）。真实三节点 4,500 QPS E2E `TestCloudMediumScaledRecipientHotPath` 集群 `allocated_bytes` 进一步降至 `468.1 MiB`（`490.9 MB`），`gc_count_delta` 为 `7`。

- Eliminate gateway `SEND` entry, deadline/cancel-notify context propagation, and `channelappend.Future` hot-path allocations across `pkg/gateway/transport/gnet`, `pkg/gateway/types`, `pkg/gateway`, `pkg/gateway/core`, `internal/access/gateway`, `pkg/channel/reactor`, `pkg/cluster/channels`, `pkg/slot/multiraft`, `pkg/transport/internal/conn`, `pkg/slot/proxy`, `internal/usecase/message`, `internal/runtime/delivery`, `internal/runtime/channelappend`, and `internal/app` with zero `unsafe` and zero wire, storage, config, or public API breaking changes: add a 5th `32 KiB` inbound read buffer bucket (`inboundReadBucket4Size`) in `pkg/gateway/transport/gnet` (`BenchmarkGnetAcquireInboundReadBuf24K`: `255–288 ns/op, 0 B/op, 0 allocs/op`); pool per-shard `*singleSendLane` instances (`maxSingleSendFreeLanes = 64`) with stack `[1]asyncDispatchTask` in `singleSendMailbox`, and add opt-in `gateway.SingleDeferredSendHandler` (`OnSendBatchDeferredOne`, implemented by `internal/access/gateway`) to eliminate temporary `[]SendBatchItem` slices on single-item deferred SENDs (`BenchmarkDispatchDeferredSingleHandler`: `213–219 ns/op, 0 B/op, 0 allocs/op`); add `isCancelableContext` in `pkg/channel/reactor` so cancel registration checks `Deadline()` and notify hooks without eagerly materializing `ctx.Done()`; chain `InstallLocalTimerNotify`/`DetachLocalTimerNotify` lock-order-safely in `appendTimeoutContext` (`BenchmarkAppendTimeoutChainedLocalTimerNotify`: `29.6–30.5 ns/op, 0 B/op, 0 allocs/op`) and prefer `InstallLocalTimerNotify` over `InstallCancelNotify`/`ctx.Done()` across `multiraft.ReadBarrier`/`ReadBarriers`, `transport/internal/conn.Conn.callInternal`, `slot/proxy.ReadSendPermissionMetadataBatchInto` (with pre-bound pooled `sendPermissionCohortMember.cancelCh`/`cancelWakeFn`), and `channelappend.Future.WaitOne`; replace `context.WithDeadline`/`context.WithTimeout` with instance-scoped timer-pooled `sendDeadlineContext` (`message.App`, `BenchmarkSendDeadlineAcquireNotifyCancel`: `109–112 ns/op, 128 B/op, 1 allocs/op`) and `planDeadlineContext` (`delivery.Runtime`, drained on `Stop`, `BenchmarkPlanDeadlineAcquireNotifyCancel`: `144–148 ns/op, 128 B/op, 1 allocs/op`) without `CancelFunc` closure allocations; and pool single-item `*channelappend.Future` (`singleFuturePool`) with 3-party refcounting (`writer`, caller `Release()`, optional `postCommitReservation`), reusable `wakeCh`, and lazy `Wait()` `done` retirement (`BenchmarkChannelAppendSingleFutureRoundTrip`: `49.0 ns/op, 0 B/op, 0 allocs/op`). In the real 3-node 4,500 QPS E2E `TestCloudMediumScaledRecipientHotPath`, cluster `allocated_bytes` drops below `500 MB` to `473.9 MiB` (`497.0 MB`) with `gc_count_delta: 7`. / 消除网关 `SEND` 入口、超时/取消通知上下文传递与 `channelappend.Future` 热路径内存分配（覆盖 `pkg/gateway/transport/gnet`、`pkg/gateway/types`、`pkg/gateway`、`pkg/gateway/core`、`internal/access/gateway`、`pkg/channel/reactor`、`pkg/cluster/channels`、`pkg/slot/multiraft`、`pkg/transport/internal/conn`、`pkg/slot/proxy`、`internal/usecase/message`、`internal/runtime/delivery`、`internal/runtime/channelappend` 与 `internal/app`，零 `unsafe`、无任何协议/存储/配置/公开 API 破坏性变更）：在 `pkg/gateway/transport/gnet` 新增第 5 档 `32 KiB` 入站读缓冲池（`inboundReadBucket4Size`，`BenchmarkGnetAcquireInboundReadBuf24K` 达 `255–288 ns/op, 0 B/op, 0 allocs/op`）；在 `singleSendMailbox` 增加分片有界 `*singleSendLane` 空闲链表（`maxSingleSendFreeLanes = 64`）与栈上 `[1]asyncDispatchTask`，并新增可选 `gateway.SingleDeferredSendHandler`（`OnSendBatchDeferredOne`，由 `internal/access/gateway` 实现）消除单条延迟 SEND 临时 `[]SendBatchItem` 切片分配（`BenchmarkDispatchDeferredSingleHandler` 达 `213–219 ns/op, 0 B/op, 0 allocs/op`）；在 `pkg/channel/reactor` 新增 `isCancelableContext`，注册取消上下文时优先检测 `Deadline()` 与通知钩子而不再触发 `ctx.Done()` 物化；在 `appendTimeoutContext` 中无死锁链式传递 `InstallLocalTimerNotify`/`DetachLocalTimerNotify`（`BenchmarkAppendTimeoutChainedLocalTimerNotify` 达 `29.6–30.5 ns/op, 0 B/op, 0 allocs/op`），并在 `multiraft.ReadBarrier`/`ReadBarriers`、`transport/internal/conn.Conn.callInternal`、`slot/proxy.ReadSendPermissionMetadataBatchInto`（复用池化 `sendPermissionCohortMember.cancelCh`/`cancelWakeFn`）及 `channelappend.Future.WaitOne` 全面优先走 `InstallLocalTimerNotify`；使用实例作用域定时器池化的 `sendDeadlineContext`（`message.App`，`BenchmarkSendDeadlineAcquireNotifyCancel` 达 `109–112 ns/op, 128 B/op, 1 allocs/op`）与 `planDeadlineContext`（`delivery.Runtime`，`Stop` 时排空回收，`BenchmarkPlanDeadlineAcquireNotifyCancel` 达 `144–148 ns/op, 128 B/op, 1 allocs/op`）替代 `context.WithDeadline`/`context.WithTimeout` 并消除 `CancelFunc` 闭包分配；通过三方引用计数（`writer`、调用方 `Release()`、可选 `postCommitReservation`）、可复用 `wakeCh` 与 `Wait()` 延迟 `done` 退池实现单条 `*channelappend.Future` 池化（`BenchmarkChannelAppendSingleFutureRoundTrip` 达 `49.0 ns/op, 0 B/op, 0 allocs/op`）。真实三节点 4,500 QPS E2E `TestCloudMediumScaledRecipientHotPath` 集群 `allocated_bytes` 首次跌破 `500 MB`，降至 `473.9 MiB`（`497.0 MB`），`gc_count_delta` 为 `7`。

- Eliminate inbound presence/delivery node RPC decode, delivery push response, and owner-local prepared-packet hot-path allocations across `internal/runtime/presence`, `internal/usecase/presence`, `internal/infra/cluster`, `internal/infra/delivery`, `internal/runtime/delivery`, `internal/access/node`, and `internal/app` with zero `unsafe` and zero wire, storage, or public API breaking changes: add zero-copy byte-slice UID authority lookup (`EndpointLookupByteGroup`, `Directory.EndpointsByByteTargetsInto`/`EndpointsByGenerationBytesInto`, `SlotRecovery.EndpointsByUIDBytesInto`, `AuthorityRecovery.EndpointsByByteTargetsInto`, `PresenceDirectoryAuthority.EndpointsByByteTargetsInto`, and `PresenceTargetBatchByteBufferAuthority`) using Go's zero-alloc `map[string]V` byte-slice lookup on proven hot queries while materializing independent string copies only on cold recovery fallback (`BenchmarkHandlePresenceAuthorityRPCOwnedByteTargets`: `0 B/op, 0 allocs/op`); add caller-UID reuse and 4-slot recent-span `DeviceID` deduplication in `decodePresenceEndpointsByTargetsResultsWithGroupsInto` (`BenchmarkDecodePresenceEndpointsByTargetsResultsReuse`: `16 B/op, 1 allocs/op` across 16 routes); add opt-in `OnlineDeliveryOwnerPushInto` (`Runtime.PushOwnerInto` + `Runtime.SupportsBorrowedPayload()` gated on `BorrowedPayloadSessionWriter`) to borrow capacity-capped 3-index `Payload`/`PublicationMetadata` views and reuse pooled `push.Routes` and `OwnerPushResult` slices on synchronous non-retaining gateway sessions while cloning defensively for retaining fallback sessions (`BenchmarkHandleDeliveryPushRPCOwnedBorrowed`: `51 B/op, 6 allocs/op` for 512 B payload + 4 routes; `BenchmarkRuntimePushOwnerIntoLocal`: `0 B/op, 0 allocs/op`); pool `preparedOnlineDeliveryWriter` with `ReleasablePreparedEventSessionWriter.Release()` and typed `WriteRecvPacket` dispatch for shared group packets (`BenchmarkLocalSessionWriterPreparedGroupBatch`: `0 B/op, 0 allocs/op`); and add opt-in `RemoteOwnerCountPusher` (`Client.PushOwnerCounts` + `decodeOnlineDeliveryPushResponseCounts`) to validate `Accepted`/`Dropped` wire sections in place without allocating unused route slices or string arenas (`BenchmarkDecodeOnlineDeliveryPushResponseCounts`: `111 ns/op, 0 B/op, 0 allocs/op`). In the real 3-node 4,500 QPS E2E `TestCloudMediumScaledRecipientHotPath`, cluster `allocated_bytes` drops further to `488.3 MiB` (`512.0 MB`) with `gc_count_delta: 7`. / 消除 Presence/Delivery 节点间 RPC 入站解码、投递响应与本地批量准备发包热路径内存分配（覆盖 `internal/runtime/presence`、`internal/usecase/presence`、`internal/infra/cluster`、`internal/infra/delivery`、`internal/runtime/delivery`、`internal/access/node` 与 `internal/app`，零 `unsafe`、无任何协议/存储/公开 API 破坏性变更）：新增基于只读字节切片 UID 的权威查询快路径（`EndpointLookupByteGroup`、`Directory.EndpointsByByteTargetsInto`/`EndpointsByGenerationBytesInto`、`SlotRecovery.EndpointsByUIDBytesInto`、`AuthorityRecovery.EndpointsByByteTargetsInto`、`PresenceDirectoryAuthority.EndpointsByByteTargetsInto` 及 `PresenceTargetBatchByteBufferAuthority`），利用 Go 零分配 `map[string]V` 字节键查找消除稳态已证明查询的 UID 字符串 Arena 分配，仅在冷恢复回退时物化独立字符串（`BenchmarkHandlePresenceAuthorityRPCOwnedByteTargets` 达 `0 B/op, 0 allocs/op`）；在 `decodePresenceEndpointsByTargetsResultsWithGroupsInto` 中复用调用方输入 UID 字符串并加入 4 槽位 `DeviceID` 去重（16 条路由 `BenchmarkDecodePresenceEndpointsByTargetsResultsReuse` 降至 `16 B/op, 1 allocs/op`）；新增由 `BorrowedPayloadSessionWriter` 门控的可选 `OnlineDeliveryOwnerPushInto`（`Runtime.PushOwnerInto` 与 `Runtime.SupportsBorrowedPayload()`），在同步编码网关会话路径下对 `Payload`/`PublicationMetadata` 采用容量封顶三索引切片借用并复用池化 `Routes`/`OwnerPushResult`（同时为保留帧指针的回退会话防御性克隆，`BenchmarkHandleDeliveryPushRPCOwnedBorrowed` 512 B 载荷 + 4 路由降至 `51 B/op, 6 allocs/op`，`BenchmarkRuntimePushOwnerIntoLocal` 达 `0 B/op, 0 allocs/op`）；通过 `ReleasablePreparedEventSessionWriter.Release()` 池化 `preparedOnlineDeliveryWriter` 并为群聊共享包接入类型化 `WriteRecvPacket`（`BenchmarkLocalSessionWriterPreparedGroupBatch` 达 `0 B/op, 0 allocs/op`）；新增可选 `RemoteOwnerCountPusher`（`Client.PushOwnerCounts` 与 `decodeOnlineDeliveryPushResponseCounts`），原地校验 `Accepted`/`Dropped` 线格式而不再分配未使用的路由切片与字符串 Arena（`BenchmarkDecodeOnlineDeliveryPushResponseCounts` 达 `111 ns/op, 0 B/op, 0 allocs/op`）。真实三节点 4,500 QPS E2E `TestCloudMediumScaledRecipientHotPath` 集群总分配字节进一步降至 `488.3 MiB`（`512.0 MB`），`gc_count_delta` 降至 `7`。

- Eliminate quorum replication and channel worker commit hot-path allocations across `pkg/channel/replication`, `pkg/channel/worker`, `pkg/channel/machine`, `pkg/channel/reactor`, `pkg/channel/service`, `pkg/cluster/channels`, `pkg/cluster`, and `internal/infra/cluster` with zero wire, storage, or public API breaking changes: add a ref-counted two-party (`fired`/`disarmed`) `hedgeTimer` handshake so firing hedge timers cleanly recycle both `hedgeTimer` (bounded at `256`) and `durableRound` (for non-retaining `peerExchangeIntoLink` dispatchers) instead of dropping both to GC; store 160-byte `ProposalManifest` entries inline in `quorumChannel.retainedRing` indexed by `map[CommandID]int` to eliminate per-commit Go map indirect-value allocations (`BenchmarkQuorumLogRememberSteadyState`: `34.2 ns/op, 0 B/op, 0 allocs/op`); pool clean `ownerTimeoutContext` instances via pool-scoped `ctxPool` and explicit `release()` on audited synchronous non-retaining `ExchangeInto`/`SyncInto` callers (`BenchmarkOwnerTimeoutPoolAcquireNotifyRelease`: `97.6 ns/op, 0 B/op, 0 allocs/op`); detach single-record immutable proposals into inline `[1]ch.Record` storage on `quorumChannel`/`durableRound` and raise `maxRetainedPeerQueueCap` to `MaxExchangeBatchItems` (`256`); pool `QuorumCommitTask` (`AcquireQuorumCommitTask`/`ReleaseQuorumCommitTask`) and `deferredQuorumCommit` via opt-in `worker.ReleasingCompletionSink` (implemented by `reactor.Group` + `Result.Release()`, retiring on error/panic/non-receiver paths, `BenchmarkRunDeferredQuorumCommitReleasingSink`: `142.8 ns/op, 0 B/op, 0 allocs/op`); wire `localTimerCancelNotifyContext`/`cancelNotifyContext` into `Future.AwaitStatus` (eliminating `appendTimeoutContext.Done()` allocations on `ApplyMeta`), add zero-alloc `metaMatchesQuorumAuthority` (`10.3 ns/op, 0 B/op, 0 allocs/op`) and remove the `applyRuntimeMetaWith` closure; and plumb single-record inline append results (`Reply.Append` → `Future.CompleteAppendItem`/`AwaitAppendBatchInto` → `service.AppendBatchInto` with canonical `keyHint` → `channels.Service.AppendBatchInto` → `Node.AppendChannelBatchInto` → `ChannelAppender.AppendBatchInto` pooled `resItems`, `73.4 ns/op, 0 B/op, 0 allocs/op`). / 消除多数派副本提交与通道工作协程热路径内存分配（覆盖 `pkg/channel/replication`、`pkg/channel/worker`、`pkg/channel/machine`、`pkg/channel/reactor`、`pkg/channel/service`、`pkg/cluster/channels`、`pkg/cluster` 与 `internal/infra/cluster`，无任何协议、存储或公开 API 破坏性变更）：为 `hedgeTimer` 引入基于引用计数的 `fired`/`disarmed` 双向握手，使超时触发的 hedge 定时器及对应 `durableRound`（在非保留 `peerExchangeIntoLink` 路径下）均能安全回收到池中（`hedgeTimer` 上限 `256`）而非直接丢给 GC；将 `quorumChannel` 的 160 字节 `ProposalManifest` 改存连续环形切片 `retainedRing` 并由 `map[CommandID]int` 索引，消除 Go map 大值间接堆分配（`BenchmarkQuorumLogRememberSteadyState` 达 `34.2 ns/op, 0 B/op, 0 allocs/op`）；为 `ownerTimeoutPool` 增加实例作用域 `ctxPool` 与面向经审计同步不保留调用方（`ExchangeInto`/`SyncInto`）的显式 `release()`（`BenchmarkOwnerTimeoutPoolAcquireNotifyRelease` 达 `97.6 ns/op, 0 B/op, 0 allocs/op`）；单条不可变提案改用 `quorumChannel`/`durableRound` 内联 `[1]ch.Record` 并将 `maxRetainedPeerQueueCap` 对齐 `MaxExchangeBatchItems`（`256`）；引入 `AcquireQuorumCommitTask`/`ReleaseQuorumCommitTask` 与基于可选 `worker.ReleasingCompletionSink`（由 `reactor.Group` 与 `Result.Release()` 实现，异常/panic/非 receiver 路径自动退池）的 `deferredQuorumCommit` 池化（`BenchmarkRunDeferredQuorumCommitReleasingSink` 达 `142.8 ns/op, 0 B/op, 0 allocs/op`）；在 `Future.AwaitStatus` 接入 `localTimerCancelNotifyContext`/`cancelNotifyContext` 消除 `ApplyMeta` 路径上的 `appendTimeoutContext.Done()` 通道分配，新增零分配 `metaMatchesQuorumAuthority`（`10.3 ns/op, 0 B/op, 0 allocs/op`）并消除 `applyRuntimeMetaWith` 闭包；打通单条内联写入结果链路（`Reply.Append` → `Future.CompleteAppendItem`/`AwaitAppendBatchInto` → 优先复用规范 `keyHint` 的 `service.AppendBatchInto` → `channels.Service.AppendBatchInto` → `Node.AppendChannelBatchInto` → `ChannelAppender.AppendBatchInto` 池化 `resItems`，达 `73.4 ns/op, 0 B/op, 0 allocs/op`）。

- Eliminate large-group delivery-plan, `Future.WaitOne`/`multiraft.ReadBarrier` `Done()`-channel, and cluster transport inbound RPC context hot-path allocations across `internal/runtime/channelappend`, `pkg/slot/multiraft`, `pkg/transport`, and `pkg/cluster/net` with zero wire, storage, or public API breaking changes: extend `recipientPlanBacking` to a two-tier pool (`<= 1,024` `sync.Pool` plus an 8-slot GC-surviving large freelist for `1,025..16,384` recipients with reusable `extraTokens` up to 32 plans), bringing `BenchmarkDispatchLargeGroupWithReleasingEnqueuer` (`2,048`/`4,096`/`8,192` recipients) to `0 B/op, 0 allocs/op` across GC cycles; wire `InstallCancelNotify`/`DetachCancelNotify` into `channelappend.Future.WaitOne` (pooled `cancelNotifyWaiter`) and `multiraft.ReadBarrier`/`ReadBarriers` (reusable `cancelCh`/`cancelWakeFn` on pooled `readBarrierRequest`/`readBarrierBatch`) to eliminate lazy `serviceExecContext.Done()` channel allocations; add opt-in `ServiceOptions.RecycleExecContext` with Service-scoped `pooledExecContext` (embedded `inlineArmed`) enabled only for audited synchronous non-retaining services in `pkg/cluster/net` (`MsgSlotRaft*`, `RPCControlRaft`, `RPCChannelQuorumExchange`, `RPCNodeSendPermissions`, `RPCPresenceAuthority`, `RPCDeliveryPush`, read-only channel/slot RPCs), retiring to GC on any `Done()` observation, panic, or concurrent cancel/timeout/stop race (`BenchmarkServiceHandleRecycleExecContext` `unarmed`: `98.0 ns/op, 0 B/op, 0 allocs/op`; `cancel_notify`: `201.1 ns/op, 0 B/op, 0 allocs/op`); and add Conn-scoped `budgetedInboundContext` reuse via `ReusableRequestFinisher.FinishReusable()` strictly when `requestCtx` never escaped, no `Done()` was observed, and no external cancel/expiry/close raced (`BenchmarkTrackInboundRequestFinishReusable`: `92.6 ns/op, 0 B/op, 0 allocs/op`). In the real 3-node 4,500 QPS E2E `TestCloudMediumScaledRecipientHotPath`, cluster `allocated_bytes` drops further to `602.7 MiB` (`631.9 MB`). / 消除大群投递计划、`Future.WaitOne`/`multiraft.ReadBarrier` 的 `Done()` 通道及集群传输层入站 RPC 上下文热路径分配（覆盖 `internal/runtime/channelappend`、`pkg/slot/multiraft`、`pkg/transport` 与 `pkg/cluster/net`，无任何协议、存储或公开 API 破坏性变更）：将 `recipientPlanBacking` 升级为两级池（`<= 1,024` 常规 `sync.Pool` + `1,025..16,384` 跨 GC 8 槽位有界大群空闲链表与可复用 `extraTokens` 最多 32 个子计划），`BenchmarkDispatchLargeGroupWithReleasingEnqueuer`（`2,048`/`4,096`/`8,192` 收件人）跨 GC 均达 `0 B/op, 0 allocs/op`；在 `channelappend.Future.WaitOne`（池化 `cancelNotifyWaiter`）与 `multiraft.ReadBarrier`/`ReadBarriers`（复用池化 `readBarrierRequest`/`readBarrierBatch` 上的 `cancelCh`/`cancelWakeFn`）接入 `InstallCancelNotify`/`DetachCancelNotify`，消除 `serviceExecContext.Done()` 懒通道分配；新增可选 `ServiceOptions.RecycleExecContext` 与带内嵌 `inlineArmed` 的 `Service` 作用域 `pooledExecContext`，仅在 `pkg/cluster/net` 经审计的同步不保留上下文服务上启用（`MsgSlotRaft*`、`RPCControlRaft`、`RPCChannelQuorumExchange`、`RPCNodeSendPermissions`、`RPCPresenceAuthority`、`RPCDeliveryPush` 及只读频道/Slot RPC），遇到任何 `Done()` 观察、panic 或取消/超时/停服并发竞争均安全退回 GC（`BenchmarkServiceHandleRecycleExecContext` 未武装 `98.0 ns/op, 0 B/op, 0 allocs/op`，含 `cancel_notify` `201.1 ns/op, 0 B/op, 0 allocs/op`）；为 `budgetedInboundContext` 新增 `Conn` 作用域池化与 `ReusableRequestFinisher.FinishReusable()`，严格仅在请求上下文未逃逸、未触发 `Done()` 且无外部取消/超时/关闭竞争时复用（`BenchmarkTrackInboundRequestFinishReusable` 达 `92.6 ns/op, 0 B/op, 0 allocs/op`）。真实三节点 4,500 QPS E2E `TestCloudMediumScaledRecipientHotPath` 集群 `allocated_bytes` 进一步降至 `602.7 MiB`（`631.9 MB`）。

- Eliminate write-path `channelappend`, `infra/cluster`, and `RecipientDeliveryPlan` hot-path allocations across `internal/contracts/channelappend`, `internal/contracts/onlinedelivery`, `internal/access/gateway`, `internal/access/node`, `internal/infra/cluster`, `internal/runtime/channelappend`, `internal/runtime/delivery`, and `internal/app` with zero wire, storage, or public API breaking changes: introduce single-copy immutable payload ownership hints (`SendCommand.PayloadOwned`, set only by synchronous-encoding gateway sessions and inbound channel-append RPC handlers, and `AppendBatchRequest.PayloadsImmutable`) so `infra/cluster.ChannelAppender` and `channelappend.committedEnvelopeForAppend` transfer already-detached payloads/metadata without redundant cloning while keeping unowned and mixed batches defensively cloned; add `ChannelAppender.AppendBatchInto` with bounded pooled `[]channelruntime.Message` (recycled only on `err == nil` for concrete `*cluster.Node`) and per-task pooled `appendBatchScratch` (`BenchmarkChannelAppenderBatchInto`: `58.2 ns/op, 0 B/op, 0 allocs/op`); pool zero-closure `appendTask` and `commitTask` (with reusable `events` backing slices), cache `postCommitRetryScheduler.notifyCapacityFn`, and retain small `channelState.committed` backing slices (`<= 8`) across steady-state drains (`BenchmarkSubmitLocalHotChannelPostCommit`: `1,433 B/op, 9 allocs/op`); and add ref-counted pooled `RecipientDeliveryPlan` backing buffers (`RecipientDeliveryPlan.Releaser`/`Release()`, gated on opt-in `ReleasingDeliveryEnqueuer` implemented by `delivery.Runtime` and released after `queue.complete(plan)`, keeping retaining mock enqueuers isolated) reducing `BenchmarkDispatchRecipientSetWithReleasingEnqueuer` to `0 B/op, 0 allocs/op` across `2`, `64`, and `256` recipients. In the real 3-node 4,500 QPS black-box E2E `TestCloudMediumScaledRecipientHotPath` (20,000 messages / 1,572,000 recipient rows), total cluster `allocated_bytes` drops by **`-17.2%..-18.5%`** (`755.1 MiB → 615.5–625.0 MiB`) and GC cycles drop to `8–9`. / 消除写入主路径 `channelappend`、`infra/cluster` 与 `RecipientDeliveryPlan` 高频内存分配（覆盖 `internal/contracts/channelappend`、`internal/contracts/onlinedelivery`、`internal/access/gateway`、`internal/access/node`、`internal/infra/cluster`、`internal/runtime/channelappend`、`internal/runtime/delivery` 与 `internal/app`，无任何协议、存储或公开 API 破坏性变更）：引入单副本不可变载荷所有权提示（`SendCommand.PayloadOwned`，仅由同步编码真实网关会话与入站频道追加 RPC 处理器置位，以及 `AppendBatchRequest.PayloadsImmutable`），使 `infra/cluster.ChannelAppender` 与 `channelappend.committedEnvelopeForAppend` 在保证非独占与混合批次继续防御性拷贝的前提下直接透传已分离载荷/元数据；新增 `ChannelAppender.AppendBatchInto`（面向具体 `*cluster.Node` 池化有界 `[]channelruntime.Message` 并在 `err != nil` 时安全退池）与绑定在 `appendTask` 上的批处理复用缓冲 `appendBatchScratch`（`BenchmarkChannelAppenderBatchInto` 达 `58.2 ns/op, 0 B/op, 0 allocs/op`）；池化零闭包 `appendTask`/`commitTask`（复用 `events` 切片）、缓存 `postCommitRetryScheduler.notifyCapacityFn` 并在 `channelState.committed` 稳态排空后保留小容量（`<= 8`）底层切片（`BenchmarkSubmitLocalHotChannelPostCommit` 降至 `1,433 B/op, 9 allocs/op`）；新增基于引用计数的池化 `RecipientDeliveryPlan` 底层切片缓冲（`RecipientDeliveryPlan.Releaser`/`Release()`，由实现可选接口 `ReleasingDeliveryEnqueuer` 的 `delivery.Runtime` 在 `queue.complete(plan)` 后统一释放，同时保持保留计划的测试 mock 完全隔离），`BenchmarkDispatchRecipientSetWithReleasingEnqueuer` 在 `2`/`64`/`256` 收件人规模下全部达到 `0 B/op, 0 allocs/op`。真实三节点 4,500 QPS 黑盒 E2E `TestCloudMediumScaledRecipientHotPath`（2 万消息 / 157.2 万投递行）实测集群总 `allocated_bytes` 再降 **`-17.2%..-18.5%`**（`755.1 MiB → 615.5–625.0 MiB`），GC 次数降至 `8–9`。

- Eliminate hot-path WKProto crypto, `RecvPacket` verification/boxing, and durable offline-recipient slice allocations across `pkg/protocol/wkprotoenc`, `pkg/protocol/frame`, `pkg/gateway/session`, `pkg/gateway/core`, `internal/access/gateway`, `internal/infra/delivery`, `internal/runtime/delivery`, and `internal/app` with zero wire, storage, or public API breaking changes: return a capacity-capped plaintext view directly from `DecryptPayloadWithCrypto` when trailing base64/PKCS7 slack is bounded (`<= 64 B`), halving decrypt allocations (`256B`: `544 B / 2 allocs → 288 B / 1 alloc`; `4KB`: `8,960 B / 2 allocs → 4,864 B / 1 alloc`); compare `[32]byte` stack hex digests directly in `ValidateSendPacketWithCrypto` (`32 B / 1 alloc → 0 B / 0 allocs`); add `(*frame.RecvPacket).AppendVerityBytes` and route `recvMsgKeyWithCrypto` through `msgKeyScratchPool` instead of `bytebufferpool` to eliminate calibration eviction cliffs across mixed `256B..16KiB` payloads; add opt-in `session.OutboundFrameReuseHint` (`SynchronousFrameEncode` enabled on `pkg/gateway/core` sessions) plus typed `WriteRecvPacket` on `gatewayPresenceSession` and pooled `*frame.RecvPacket` reuse in `LocalSessionWriter` (`224 B / 1 alloc → 0 B / 0 allocs` while keeping retaining mock sessions isolated); and add `NonRetainingOfflineRecipientsObserver` (`ClonesOfflineRecipientUIDs`) so `delivery.Runtime.processPlan` reuses `planProcessScratch.offlineUIDs` across production plugin/webhook observers (`64 B / 1 alloc → 0 B / 0 allocs` while preserving all plugin enqueue/invoke metrics and isolating retaining observers). In the real 3-node 4,500 QPS E2E `TestCloudMediumScaledRecipientHotPath`, cluster `allocated_bytes` drops further to `755.1 MiB` (`791.8 MB`) with `plugin_receive_enqueue_accepted == plugin_receive_invoke_ok == 10400`. / 消除 WKProto 加解密、`RecvPacket` 验签/装箱与持久投递离线收件人切片热路径分配（覆盖 `pkg/protocol/wkprotoenc`、`pkg/protocol/frame`、`pkg/gateway/session`、`pkg/gateway/core`、`internal/access/gateway`、`internal/infra/delivery`、`internal/runtime/delivery` 与 `internal/app`，无任何协议、存储或公开 API 破坏性变更）：在 `DecryptPayloadWithCrypto` 中当 base64/PKCS7 尾部冗余 `<= 64 B` 时直接返回容量封顶的明文视图，单次解密分配直接减半（`256B`：`544 B / 2 allocs → 288 B / 1 alloc`；`4KB`：`8,960 B / 2 allocs → 4,864 B / 1 alloc`）；在 `ValidateSendPacketWithCrypto` 中改为栈上 `[32]byte` 摘要直比（`32 B / 1 alloc → 0 B / 0 allocs`）；新增 `(*frame.RecvPacket).AppendVerityBytes` 并让 `recvMsgKeyWithCrypto` 复用 `msgKeyScratchPool` 替代 `bytebufferpool`，消除 `256B..16KiB` 混合载荷下的缓存校准驱逐抖动；新增可选 `session.OutboundFrameReuseHint`（由 `pkg/gateway/core` 同步编码会话启用）、`gatewayPresenceSession.WriteRecvPacket` 与 `LocalSessionWriter` 池化 `*frame.RecvPacket`（`224 B / 1 alloc → 0 B / 0 allocs`，同时保持保留帧指针的测试 mock 完全隔离）；新增 `NonRetainingOfflineRecipientsObserver`（`ClonesOfflineRecipientUIDs`）使 `delivery.Runtime.processPlan` 在生产插件/Webhook 观察者路径下复用 `planProcessScratch.offlineUIDs`（`64 B / 1 alloc → 0 B / 0 allocs`，完整保留插件指标并隔离保留切片的测试观察者）。真实三节点 4,500 QPS 黑盒 E2E `TestCloudMediumScaledRecipientHotPath` 集群 `allocated_bytes` 进一步降至 `755.1 MiB`（`791.8 MB`），`plugin_receive_enqueue_accepted == plugin_receive_invoke_ok == 10400`。

- Eliminate hot-path presence batch authority lookup and presence/delivery node RPC codec allocations across `internal/runtime/presence`, `internal/usecase/presence`, `internal/infra/cluster`, `internal/access/node`, and `internal/app` with zero wire, storage, or public API changes: add `Directory.EndpointsByGenerationInto` (`208 → 0 B/op`, `1 → 0 allocs/op`) and `SlotRecovery.EndpointsByUIDsInto`, add `AuthorityRecovery.EndpointsByTargetsInto` with a single-page bypass (`<= 256` targets & `<= 512` UIDs), lazy recovery admission slices, and concrete `*authority.Directory`/`*SlotRecovery` fast paths (`0 B/op, 0 allocs/op` on steady-state proven lookups while preserving the three-method port for embedding wrappers); extend `PresenceAuthorityClient.EndpointsByTargetsInto` and `PresenceDirectoryAuthority.EndpointsByTargetsInto` to multi-leader, remote-leader, and recovery-backed paths using pooled inline 8-bucket leader-partition scratch (`BenchmarkPresenceAuthorityClientMultiLeaderInto`: `19,073 B / 198 allocs → 2,149 B / 17 allocs`, `-88.7%` bytes / `-91.4%` allocs); and optimize `internal/access/node` presence & delivery RPC paths with single-arena UID/route decoding, zero-alloc known status & listener matching, direct `[]presence.EndpointLookupResult` encoding (`PresenceTargetBatchBufferAuthority`), pooled `CallRPCOwnedBuffer` request slabs for `EndpointsByTargetsInto` & `PushOwner`, and wired `HandlePresenceAuthorityRPCOwned`/`HandleDeliveryPushRPCOwned` response slabs in `internal/app` (preserving `CancelRunningFor` and `TraceOperationFor` policies). In the real 3-node 4,500 QPS black-box E2E `TestCloudMediumScaledRecipientHotPath` (20,000 messages / 1,572,000 recipient rows), total cluster `allocated_bytes` drops by **`-53.9%`** (`1,696.1 MiB → 776.1–785.7 MiB`) and GC cycles drop by **`-50%`** (`21 → 10–11`). / 消除批量在线路由权威查询与 Presence/Delivery 节点间 RPC 编解码热路径分配（覆盖 `internal/runtime/presence`、`internal/usecase/presence`、`internal/infra/cluster`、`internal/access/node` 与 `internal/app`，无任何协议、存储或公开 API 变更）：新增 `Directory.EndpointsByGenerationInto`（`208 → 0 B/op`，`1 → 0 allocs/op`）与 `SlotRecovery.EndpointsByUIDsInto`；为 `AuthorityRecovery` 新增 `EndpointsByTargetsInto`（含 `<= 256` 目标且 `<= 512` UID 单页直通、按需延迟分配恢复等待切片，以及面向 `*authority.Directory`/`*SlotRecovery` 的具体类型零分配快路径，同时为嵌入包装器保留原三方法契约，稳态已证明查询达 `0 B/op, 0 allocs/op`）；将 `PresenceAuthorityClient.EndpointsByTargetsInto` 与 `PresenceDirectoryAuthority.EndpointsByTargetsInto` 扩展至多主、远端主节点与恢复包装场景，引入带 8 槽位内联分桶的池化按主节点归组缓冲（`BenchmarkPresenceAuthorityClientMultiLeaderInto` 从 `19,073 B / 198 allocs` 降至 `2,149 B / 17 allocs`，分配字节降 `-88.7%`、分配次数降 `-91.4%`）；在 `internal/access/node` 中实现单 Arena 连续字符串解码、零分配已知状态/监听器匹配、`[]presence.EndpointLookupResult` 直编（`PresenceTargetBatchBufferAuthority`）、`EndpointsByTargetsInto`/`PushOwner` 的 `CallRPCOwnedBuffer` 池化请求缓冲，并在 `internal/app` 接入 `HandlePresenceAuthorityRPCOwned` 与 `HandleDeliveryPushRPCOwned` 池化响应缓冲（完整保留 `CancelRunningFor` 与 `TraceOperationFor` 策略）。真实三节点 4,500 QPS 黑盒 E2E `TestCloudMediumScaledRecipientHotPath`（2 万消息 / 157.2 万投递行）实测集群总 `allocated_bytes` 直降 **`-53.9%`**（`1,696.1 MiB → 776.1–785.7 MiB`），GC 次数减半（`21 → 10–11`）。

- Eliminate large-group recipient scratch eviction cliffs and gateway deferred SEND batch hot-path allocations with zero wire, storage, or public API changes: split `recipientDispatchScratch` (`internal/runtime/channelappend`) and `routeAuthorityScratch` (`internal/infra/cluster`) into a small `sync.Pool` tier (`<= 512`) plus an 8-slot GC-surviving bounded large freelist (`513..16,384`), slashing `group-8192` dispatch allocations by `-85.7%` (`1.51 MB / 43 allocs → 217 KB / 2 allocs`) and `ResolveRecipientAuthoritiesInto/8192` to `0 B/op, 0 allocs/op` across GC cycles; add zero-table single-item deferred SEND fast paths with pooled pre-bound callbacks across `internal/usecase/message.App.SubmitBatchEach` (`3,111 B / 25 allocs → 0 B / 0 allocs` without deadline; `3,954 B / 33 allocs → 272 B / 4 allocs` with stdlib `context.WithDeadline`), `internal/access/gateway.OnSendBatchDeferred` (`1,560 B / 17 allocs → 80 B / 1 alloc` including `SENDACK` write) plus lazy precheck slices in `prepareSendBatch`, `pkg/gateway/core.dispatchDeferredBatch` (`624 B / 6 allocs → 240 B / 1 alloc` with shard lane freelists and fused final release lock), and `internal/runtime/channelappend.OrderedSubmitter.Submit` (`735 B / 4 allocs → 0 B / 0 allocs` with lock-protected job/lane freelists and lazy `Pause` idle channel); and cache `connPressureSource` once per `connState` in `pkg/gateway/transport/gnet` (`2 → 0 allocs/op`). In the real 3-node 4,500 QPS black-box E2E `TestCloudMediumScaledRecipientHotPath`, cluster `allocated_bytes` drops another `-79.1 MB` (`1,775.1 MB → 1,696.1 MB`, `-4.5%`) and `max_heap_bytes` drops `-8.3%`. / 消除大群（4,097~10,000 成员）收件人缓冲池驱逐抖动与网关异步延迟 `SEND` 批处理全链路高频分配（无任何协议、存储或公开 API 变更）：将 `recipientDispatchScratch`（`internal/runtime/channelappend`）与 `routeAuthorityScratch`（`internal/infra/cluster`）拆分为 `<= 512` 常规 `sync.Pool` 与 `513..16,384` 的 8 槽位跨 GC 有界空闲链表，`group-8192` 投递单次分配直降 `-85.7%`（`1.51 MB / 43 allocs → 217 KB / 2 allocs`），`ResolveRecipientAuthoritiesInto/8192` 跨 GC 降至 `0 B/op, 0 allocs/op`；沿网关异步延迟 `SEND` 链路全线补齐单条快路径与预绑定池化回调，覆盖 `internal/usecase/message.App.SubmitBatchEach`（无超时 `3,111 B / 25 allocs → 0 B / 0 allocs`，含超时 `3,954 B / 33 allocs → 272 B / 4 allocs` 仅余标准库 `context.WithDeadline`）、`internal/access/gateway.OnSendBatchDeferred`（含写 `SENDACK` `1,560 B / 17 allocs → 80 B / 1 alloc`）及 `prepareSendBatch` 延迟预检切片、`pkg/gateway/core.dispatchDeferredBatch`（`624 B / 6 allocs → 240 B / 1 alloc`，含分片 lane 复用与终态锁合并）与 `internal/runtime/channelappend.OrderedSubmitter.Submit`（`735 B / 4 allocs → 0 B / 0 allocs`，含锁内 job/lane 复用与按需创建 `Pause` 通道）；并在 `pkg/gateway/transport/gnet` 按连接缓存 `connPressureSource` 字符串（`2 → 0 allocs/op`）。真实三节点 4,500 QPS 黑盒 E2E `TestCloudMediumScaledRecipientHotPath` 实测集群 `allocated_bytes` 在前序优化基础上再降 `-79.1 MB`（`1,775.1 MB → 1,696.1 MB`，`-4.5%`），`max_heap_bytes` 降 `-8.3%`。

- Eliminate post-commit recipient routing and delivery planning allocations across `pkg/cluster/routing`, `pkg/cluster`, `internal/infra/cluster`, and `internal/runtime/channelappend` with zero wire, storage, or public API changes: add `RouteAuthoritiesPartialInto` on `routing.Table`/`routing.Router`/`cluster.Node` (`4,864 → 0 B/op`) and `ResolveRecipientAuthoritiesInto` on `RecipientAuthorityResolver` with bounded pooled route scratch (`32,768 → 0 B/op` for 512 items with metrics enabled); add a dedicated 1–2 recipient fast path for person chats (`129.6 ns/op, 192 B/op, 2 allocs/op`) and pool bounded `recipientDispatchScratch` for multi-recipient/paged group dispatches (`group-64/512/1024` all reach `2 allocs/op`, 100k-member group dispatch bytes `-23.7%..-29.5%` and allocs `-45%..-79%`); allocate one exact-sized capacity-limited `RecipientTargetBatch` backing slice in `dispatchRecipientPlans`; and pool `commitCompletedItemsBuf` while dropping the unused `failures` slice in `commitEffect.run` (`BenchmarkSubmitLocalHotChannelPostCommit` `-767 B/op`). In the real 3-node 4,500 QPS black-box E2E `TestCloudMediumScaledRecipientHotPath` (20,000 messages / 1,572,000 recipient rows), total cluster `allocated_bytes` drops by **`-19.0%`** (`2.19 GB → 1.78 GB`) and GC cycles drop by **`-22.2%`** (`27 → 21`). / 消除提交后收件人路由与投递规划链路的高频内存分配（涉及 `pkg/cluster/routing`、`pkg/cluster`、`internal/infra/cluster`、`internal/runtime/channelappend`，无任何协议、存储或公开 API 变更）：在 `routing.Table`/`routing.Router`/`cluster.Node` 新增 `RouteAuthoritiesPartialInto`（`4,864 → 0 B/op`），并在 `RecipientAuthorityResolver` 新增带池化有界路由缓冲的 `ResolveRecipientAuthoritiesInto`（512 项开启指标场景 `32,768 → 0 B/op`）；为单聊 1–2 收件人新增轻量快路径（`129.6 ns/op, 192 B/op, 2 allocs/op`），并为多收件人/分页群聊池化有界 `recipientDispatchScratch`（`group-64/512/1024` 均降至 `2 allocs/op`，10 万成员大群投递分配字节降 `23.7%–29.5%`、分配次数降 `45%–79%`）；在 `dispatchRecipientPlans` 改为精确预估并单次分配容量受限切片；在 `commitEffect.run` 中池化 `commitCompletedItemsBuf` 并移除未使用的 `failures` 预分配（`BenchmarkSubmitLocalHotChannelPostCommit` 降 `-767 B/op`）。真实三节点 4,500 QPS 黑盒 E2E `TestCloudMediumScaledRecipientHotPath`（2 万消息 / 157.2 万投递行）实测集群总分配字节直降 **`-19.0%`**（`2.19 GB → 1.78 GB`），GC 次数减少 **`-22.2%`**（`27 → 21`）。

- Eliminate three sustained-load hot-path allocation sources identified in live 3-node 2,000 QPS `pprof` profiles with zero wire, storage, or public API changes: populate `NodeID` on scalar `multiraft.LeaderSummary` (`189.5 → 11.30 ns/op`, `464 B/op → 0 B/op`) and route `checkPresenceFence` (`25.06 ns/op, 0 B/op`), `slotStatusHandler`, and `validateWriteProbeSlotStatuses` through `LeaderSummary` instead of full `Status` snapshots; add a lock-free atomic observed-method bitmask to `pluginhost.Registry` (`0.39 ns/op, 0 B/op`) so `pluginhook.Worker` and `internal/app` skip redundant payload/UID cloning and queue hops when no plugin supports the hook (`6.5–6.7 ns/op, 0 B/op` while preserving open/closed enqueue and invoke metrics and immediate hot-reload activation); and cache hot-path `DeliveryMetrics`, `GatewayMetrics`, and `PluginMetrics` series behind bounded lock-free copy-on-write caches (`0 B/op, 0 allocs/op` across all 12 hot metric paths), cutting `BenchmarkThreeNodeMixedSendPath1000QPS` further to `20,746 B/op` (`179 allocs/op`). / 消除 3 节点 2,000 QPS 稳态 `pprof` 暴露的三处高频热路径内存分配（无任何协议、存储或公开 API 变更）：为标量 `multiraft.LeaderSummary` 补齐 `NodeID` 字段（`189.5 → 11.30 ns/op`，`464 B/op → 0 B/op`）并让 `checkPresenceFence`（`25.06 ns/op, 0 B/op`）、`slotStatusHandler` 与 `validateWriteProbeSlotStatuses` 优先走 `LeaderSummary` 而不再全量克隆 `Status` 快照；在 `pluginhost.Registry` 增加无锁原子方法位图（`0.39 ns/op, 0 B/op`），使 `pluginhook.Worker` 与 `internal/app` 在无对应注册插件时跳过重复 payload/UID 克隆与队列投递（`6.5–6.7 ns/op, 0 B/op`，同时完整保留启停态 enqueue/invoke 指标与热加载即时切换）；为 `DeliveryMetrics`、`GatewayMetrics` 与 `PluginMetrics` 的 12 个高频指标方法增加有界无锁 copy-on-write series 缓存（全路径 `0 B/op, 0 allocs/op`），三节点端到端 `BenchmarkThreeNodeMixedSendPath1000QPS` 进一步降至 `20,746 B/op`（`179 allocs/op`）。

- Shrink internal quorum replication queue/result items and align all six quorum replication and storage batch scratch pools (`peerBatcher`, `QuorumExchangeHandler`, `ExchangeServer`, `storeAdapter`, `MessageDBFactory.AppendLeaderBatchInto`, and `Engine.StoreAppendBatchByKeyInto` / `commitOwnership`) to `MaxExchangeBatchItems = 256` with 64-slot GC-surviving instance-scoped freelists, power-of-2 capacity growth starting at `cap = 2`, and pooled `strOffsets` in `exchangeDecodeScratch`: pointerizing rare cold `Probe`/`Fetch`/`Funding` fields on unexported `peerExchangeResult` (`1,824 B → 264 B`, `-85.5%`) and `queuedPeerItem` (`1,032 B → ~384 B`, `-63%`) while keeping hot `ExchangeReplicate` inline cuts 96-item follower RPC handler allocations by `-98.7%` (`229,470 → 2,919 B/op`), `ExchangeServer.HandleInto` by `-100%` (`92,133 → 0–1 B/op`), `storeAdapter.SyncInto` by `-100%` (`34,432 → 0 B/op`), and reduces end-to-end 3-node `BenchmarkThreeNodeMixedSendPath1000QPS` allocations to `21,084 B/op` (`-17.3%` cumulative vs `main@875f4c541`) with zero wire, storage, or public API changes. / 瘦身副本同步内部队列/结果结构并将多数派副本同步与存储写入 6 层批处理缓冲池（`peerBatcher`、`QuorumExchangeHandler`、`ExchangeServer`、`storeAdapter`、`MessageDBFactory.AppendLeaderBatchInto` 与 `Engine.StoreAppendBatchByKeyInto` / `commitOwnership`）统一对齐至 `MaxExchangeBatchItems = 256`，配套 64 槽位跨 GC 实例级有界 freelist、`cap = 2` 起步的 2 的幂扩容以及 `exchangeDecodeScratch.strOffsets` 复用：将未导出结构 `peerExchangeResult`（`1,824 B → 264 B`，`-85.5%`）与 `queuedPeerItem`（`1,032 B → ~384 B`，`-63%`）上的低频 `Probe`/`Fetch`/`Funding` 冷字段指针化并保持热路径 `ExchangeReplicate` 内联，使 96 项合批场景下从节点 RPC 处理单次分配下降 `-98.7%`（`229,470 → 2,919 B/op`）、`ExchangeServer.HandleInto` 降至 `0–1 B/op`、`storeAdapter.SyncInto` 降至 `0 B/op`，三节点端到端 `BenchmarkThreeNodeMixedSendPath1000QPS` 单条消息分配进一步降至 `21,084 B/op`（较基线累计 `-17.3%`），且无任何协议、存储或公开 API 破坏性变更。

- Reduce per-SEND allocations across the single-item append, metadata recovery, and runtime metrics hot paths: eliminate `SendBatchItem`/`sendBatchPermissionOutcome` heap escapes in `internal/usecase/message.App.SendOne` (`admitSinglePersonDirectoryCold`), add zero-slice single-item fast paths (`Group.SubmitLocalOne`, `Future.WaitOne`, `Router.forwardOne`, `ChannelAppendClient.ForwardSendOne`, `node.Client.ForwardSendOne`, `SubmitOneForAuthority`, `decodeChannelAppendResponseInto`), reuse bounded per-writer `inbox`/`preparedScratch` slices and non-blocking `Router.acquireGroup` admission in `internal/runtime/channelappend`, precompute recovery checkpoint key prefixes with stack-buffered formatting in `pkg/db/meta`, and cache `ChannelRuntimeMetrics` lifecycle series (`ObserveRuntimeLoad`, `ObserveRuntimeEviction`, `SetChannelRuntimeCount`, `SetFollowerParkedCount`) in `pkg/metrics`, with zero wire, storage, or API changes. / 优化单条 SEND 写入、恢复检查点与运行时指标热路径内存分配：通过冷路径拆分消除 `internal/usecase/message.App.SendOne` 中 `SendBatchItem` 与权限结果的堆逃逸；新增端到端无切片单条 SEND 快速路径（`Group.SubmitLocalOne`、`Future.WaitOne`、`Router.forwardOne`、`ChannelAppendClient.ForwardSendOne`、`node.Client.ForwardSendOne`、`SubmitOneForAuthority`、`decodeChannelAppendResponseInto`）并在 `internal/runtime/channelappend` 中复用有界单写者 `inbox`/`preparedScratch` 切片与非阻塞 `Router.acquireGroup` 准入；在 `pkg/db/meta` 中预计算恢复检查点键前缀并支持栈缓冲编码；在 `pkg/metrics` 中缓存 `ChannelRuntimeMetrics` 生命周期指标 series（`ObserveRuntimeLoad`、`ObserveRuntimeEviction`、`SetChannelRuntimeCount`、`SetFollowerParkedCount`），不改变任何协议、存储或接口契约。

- Eliminate hot-path SEND permission allocations across `pkg/slot/proxy` and `internal/usecase/message`: add Store-scoped pooling for `sendPermissionCohortMember` and `sendPermissionCohort` (with lazy cancel-join channels and `CloseSendPermissionReads` draining), pack and deduplicate each cohort member's detached `UID`/`ChannelID` strings into a single contiguous string allocation (`clonePermissionReadsInto`), pool multi-member cohort assembly scratch containers, reuse pooled `permissionFactsScratch` result/miss buffers on `permissionCache` hits (`readBatchMissIndexesInto`), and cache pure deterministic member-list IDs (`DenylistChannelID`/`AllowlistChannelID`) in a bounded 16-shard cache on `message.App`, reducing end-to-end three-node `SEND` allocations by `-1,624 B/op` and `-11 allocs/op` (`BenchmarkResolveSingleSendPermissionHotCached` reaches `0 B/op, 0 allocs/op`). / 消除 `pkg/slot/proxy` 与 `internal/usecase/message` 的高并发 `SEND` 权限热路径内存分配：为 `sendPermissionCohortMember` 与 `sendPermissionCohort` 新增 `Store` 作用域对象池（配合延迟取消等待通道并在 `CloseSendPermissionReads` 时完整回收）、通过 `clonePermissionReadsInto` 将单个成员的 `UID`/`ChannelID` 合并去重为单次连续字符串拷贝、池化多成员聚合临时容器、在 `permissionCache` 命中路径复用池化结果/未命中缓冲（`readBatchMissIndexesInto`），并在 `message.App` 上增加有界 16 分片确定性成员列表 ID 缓存（`DenylistChannelID`/`AllowlistChannelID`），实测三节点端到端 `SEND` 每条消息降低 `-1,624 B/op`、`-11 allocs/op`（单条缓存命中权限判定达 `0 B/op, 0 allocs/op`）。

- Replace the fixed 1 KiB per-channel idempotency overflow Bloom filter in `pkg/db/message` with bounded geometric scalable Bloom layers (`1 KiB..128 KiB`, capped at ~256 KiB per channel covering ~163k distinct keys at low false-positive rate) using decorrelated per-layer hashes, single-hash `checkAndAdd` on fresh appends, and a 64 MiB database-wide warm-cache filter byte budget (`channelRegistry.maxWarmFilterBytes`), eliminating Bloom saturation point reads on sustained hot channels without changing on-disk formats or durability semantics. / 将 `pkg/db/message` 中固定 1 KiB 的单频道幂等负向过滤溢出层升级为有界几何扩展 Bloom 层（`1 KiB..128 KiB`，单频道上限约 256 KiB，可覆盖约 16.3 万不重复键并保持极低误判率），采用跨层去相关哈希、新消息追加单次哈希 `checkAndAdd` 以及全库 64 MiB 暖缓存过滤内存上限（`channelRegistry.maxWarmFilterBytes`），在不改变落盘格式与持久性语义的前提下消除热点频道持续写入后的 Bloom 饱和点查退化。

### 🐛 Bug Fixes / 问题修复

- Clear `RedDot` (`false`) on online `RECV` frames delivered to the sender's own sessions (`route.UID == event.FromUID`) in `internal/infra/delivery` across both `LocalSessionWriter.WriteSession` and batched `PrepareEvent`/`WriteRoute` paths (covering backend `POST /message/send` self-echo and multi-device client `SEND` echo over WKProto TCP/WebSocket and JSON-RPC WebSocket across person, group, thread, and transient `no_persist` channels), restoring WuKongIM v2 `setRedDotDisplay` behavior and matching server-side conversation unread state (`unread = 0`) while keeping `RedDot` unchanged for non-sender recipients, durable history reads, and `0 allocs/op` typed session writes (#1307). / 修复在线消息投递（`internal/infra/delivery` 的 `LocalSessionWriter.WriteSession` 与批量 `PrepareEvent`/`WriteRoute`）向发送方自身在线连接（`route.UID == event.FromUID`，含服务端 `POST /message/send` 代发回显与客户端多端 `SEND` 同步回显，覆盖 WKProto TCP/WebSocket、JSON-RPC WebSocket 及单聊、群聊、讨论串与 `no_persist` 瞬时消息）下发 `RECV` 帧时仍携带 `RedDot = true` 的问题，恢复与 WuKongIM v2 `setRedDotDisplay` 及服务端会话未读数（`unread = 0`）一致的 `RedDot = false` 行为，同时不影响其他接收方红点、持久化历史消息 `header.red_dot` 值及稳态 `0 allocs/op` 零分配热路径（#1307）。

- Fix a permanent `gnet` EventLoop outbound deadlock in `pkg/gateway/transport/gnet` (`loopOutboundQueue`) when an anchor TCP connection closes or hits a write error before its `AsyncWrite` callback executes (zero `unsafe`, zero wire/storage/config/public-API breaking changes): `gnet/v2`'s `conn.release()` clears `conn.Context()` to `nil` on close or write failure before `asyncWrite` invokes the completion callback, causing the package-level anchor callback lookup (`conn.Context().(*connState)`) to skip both `finishNextOutboundWrite` and `loopOutbound.drainLoop()` and permanently wedge `q.scheduled`/`q.anchorInFlight` for every sibling connection sharing that EventLoop; bind cached `connState`-owned callbacks (`loopOutboundCBOnce` / `onLoopOutboundTrackedAnchor` / `onLoopOutboundUntrackedAnchor`, `0 allocs/op` in steady state) directly to the connection state so `drainLoop()` always runs unconditionally, and add `timerGen` fencing in `cancelTimerLocked`/`flushFromTimer` so a stale burst timer goroutine racing with `flushTimer.Stop()` cannot steal a subsequent burst cycle's anchor. / 修复 `pkg/gateway/transport/gnet` 中 `loopOutboundQueue` 在锚点 TCP 连接关闭或写报错时永久死锁整条 EventLoop 出站队列的缺陷（零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：当锚点连接在 `AsyncWrite` 回调执行前关闭或触发写错误时，`gnet/v2` 的 `conn.release()` 会先将 `conn.Context()` 置空再调用完成回调，导致原包级回调无法取回 `*connState`，从而跳过 `finishNextOutboundWrite` 与 `loopOutbound.drainLoop()` 并使 `q.scheduled`/`q.anchorInFlight` 永久卡死、阻断同 EventLoop 下全部在线连接的出站帧发送；改为在 `connState` 上懒初始化并缓存绑定实例的回调方法值（`loopOutboundCBOnce` / `onLoopOutboundTrackedAnchor` / `onLoopOutboundUntrackedAnchor`，稳态 `0 allocs/op`），确保无论 `conn.Context()` 是否已清空都无条件执行 `drainLoop()`；同时在 `cancelTimerLocked`/`flushFromTimer` 引入 `timerGen` 代际隔离，防止与 `flushTimer.Stop()` 竞争的过期定时器协程误抢后续合批周期的锚点。

- Batch multi-proposal follower repair, coalesce consecutive same-channel `ExchangeReplicate` writes, promote earlier trailing writes ahead of urgent hedges, and fix repair `ReplicateNeedFrom` rewind and inter-page retry sleep in `pkg/channel/replication` (zero `unsafe`, zero wire/storage/config/public-API breaking changes): allow `peerBatcher.takeBatchInto` to coalesce consecutive FIFO `ExchangeReplicate` proposals for the same Channel into a single `ExchangeBatch` (preserving `target.inflight` inter-flight serialization, mixed-kind barriers, byte-cap ordering, and one-per-channel non-replicate barriers) so follower stores commit consecutive proposals in one atomic sync; add `peerBatcher.submitReplicateBatch` and `repairBatchCollector` so `runtimeRepairOwner.repairFromFrontierOutcome` repairs bounded multi-proposal pages in batched RPCs (with adaptive chunk halving for smaller remote `MaxBatchItems`, preserving exact durable-prefix proofs on mid-batch failure, and removing redundant per-proposal `SealProposalManifest` allocations); track per-channel trailing queue counts (`peerTargetQueue.trailingCount`) so urgent `ExchangeReplicate` submissions (such as follower hedges) promote earlier contiguous same-authority `background`/`deferred` writes ahead of the hedge in O(1) on the common path (eliminating out-of-order `ReplicateNeedFrom` gaps); rewind `entry.repair.needFrom` when a follower explicitly reports an earlier `ReplicateNeedFrom < from` instead of livelocking; and skip `runWorker`'s retry timer sleep whenever forward progress or rewind occurred (`failures == 0`). / 批量化多提案副本追赶、合并同频道连续 `ExchangeReplicate` 写入、在紧急对冲前自动提升同频道延迟副本并修复追赶 `ReplicateNeedFrom` 回退与页间空睡（`pkg/channel/replication`，零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：允许 `peerBatcher.takeBatchInto` 将同频道连续 FIFO `ExchangeReplicate` 提案合入同一 `ExchangeBatch`（保持 `target.inflight` 并发飞行隔离、混合类型屏障、字节上限保序及非复制请求单条约束），使从节点单次原子落盘提交连续提案；新增 `peerBatcher.submitReplicateBatch` 与 `repairBatchCollector`，使 `runtimeRepairOwner.repairFromFrontierOutcome` 以批量 RPC 追赶有界多提案页（支持远端 `MaxBatchItems` 更小时自适应折半、批内局部失败严格保留已持久前缀证明，并消除逐提案 `SealProposalManifest` 分配）；通过 `peerTargetQueue.trailingCount` 追踪每频道延迟/后台队列计数（常态 O(1) 无扫描），在紧急 `ExchangeReplicate`（如对冲请求）入队时将同权威更早的连续 `background`/`deferred` 写入自动提升至其前方，避免乱序触发 `ReplicateNeedFrom` 缺口与重读磁盘；当从节点明确返回更早的 `ReplicateNeedFrom < from` 时自动回退 `entry.repair.needFrom` 消除死循环；并在 `runWorker` 取得正向推进或回退时（`failures == 0`）跳过重试等待定时器直接继续下一页追赶。

- Fix high-QPS active-leader follower-repair livelock and mixed-kind `peerBatcher` map-allocation storm in `pkg/channel/replication` (zero `unsafe`, zero wire/storage/config/public-API breaking changes): add package-internal `localRepairFetcher` (`storeAdapter.FetchForLocalRepair`) so active-leader follower repairs accept monotonic append-only `LEO`/`HW` advances under the same or bounded writer authority (while external donor `Store.Fetch` stays strictly pinned to exact `Expected` state and `recoveryProposalsFromPage` still cryptographically verifies `Previous` digest linkage and sealed proposal manifests); stop `runtimeRepairOwner.repairFromFrontier` from invoking `resumeRepairAtVerifiedTail` (which spammed guaranteed-failing network `Probe` RPCs) on `ch.ErrStaleMeta`; move `time.NewTicker` in `waitForRepairFrontier` after the initial `Load` fast path and add bounded exponential retry backoff (`10ms → 250ms`, reusing one timer per worker and waking immediately on `entry.ctx.Done()`) in `runtimeRepairOwner.runWorker`; and reuse a bounded `blockedScratch` map per `peerTargetQueue` across `ensureTargetWorkersLocked` and `takeBatchInto` (`0 allocs/op` on mixed-kind queues). / 修复 `pkg/channel/replication` 在高 QPS 场景下活跃主节点副本追赶活锁与 `peerBatcher` 混合类型队列临时 map 分配风暴（零 `unsafe`、无协议/存储/配置/公开 API 破坏性变更）：新增包内 `localRepairFetcher`（`storeAdapter.FetchForLocalRepair`），使活跃主节点本地追赶读取允许同权威或受限写权威下的单调追加 `LEO`/`HW` 增长（同时保持对外恢复 `Store.Fetch` 严格匹配 `Expected` 快照，且 `recoveryProposalsFromPage` 依然完整校验 `Previous` 哈希链与密封提案摘要）；在 `runtimeRepairOwner.repairFromFrontier` 遇到 `ch.ErrStaleMeta` 时不再误调 `resumeRepairAtVerifiedTail` 触发必然失败的跨节点 `Probe` RPC 风暴；将 `waitForRepairFrontier` 的 `time.NewTicker` 移至首次 `Load` 快路径之后，并在 `runtimeRepairOwner.runWorker` 中引入单协程复用定时器与有界指数退避（`10ms → 250ms`，支持 `entry.ctx.Done()` 即时唤醒）；同时在 `peerTargetQueue` 复用有界 `blockedScratch` 集合服务 `ensureTargetWorkersLocked` 与 `takeBatchInto`（混合类型队列稳态 `0 allocs/op`）。

- Fix `internal/bench/chatlifecycle` pre-aged fixed-group returning-member starvation (`FailureCodeOfferedDeferredGroupEligibility` after 6 hours when `frontier <= new_users_per_day`): replenish worker-local fixed-group member pairs on `PreferredBucket == HistoryOlder` returning logins from the `HistoryRecent` range while `HistoryOlder` is empty (preserving exact `PreferredBucket`/`ActualBucket`/`Fallback` accounting), interleave the exact `80/15/4/1` returning-group category schedule in consecutive pairs across the 100-slot cycle so Medium and Large groups do not experience 80-slot droughts, and skip categories with zero worker-owned groups (such as `GroupVeryLarge` on non-owner workers) in `nextGroupReturningMember`. / 修复 `internal/bench/chatlifecycle` 在预老龄期（`frontier <= new_users_per_day`）运行超过 6 小时后固定群在线配对成员断供触发 `FailureCodeOfferedDeferredGroupEligibility` 的缺陷：当 `HistoryOlder` 尚为空时，让 `PreferredBucket == HistoryOlder` 的回流登录从 `HistoryRecent` 区间补充本工作节点拥有的固定群配对成员（保持原有桶统计语义不变）；将 100 槽位周期内的 `80/15/4/1` 群类别回流配额按连续成对交错排布，消除中/大群长达 80 次的补给断档；并在 `nextGroupReturningMember` 中跳过当前工作节点未拥有该类别群（如非 `GroupVeryLarge` 宿主节点）的空探测。

- Raise bounded local `chat-lifecycle` unified-timeline and storage-overlap evidence caps in `cmd/wkcli/internal/benchmark` (`maxLocalTimelineCuts` `4,096 → 20,000`, `maxLocalTimelineBoundaries` `4,096 → 32,768`, `maxLocalStorageOverlapRows` `4,096 → 16,384`, and `maxLocalBoundaryTimelineBytes`/`maxLocalStorageOverlapBytes` `2 MiB → 8 MiB`) so 12h–24h local stability soaks do not fail closed with `worker status cut limit exceeded` after 5.68 hours. / 提升 `cmd/wkcli/internal/benchmark` 中本地 `chat-lifecycle` 统一时间线与存储重叠证据的有界上限（`maxLocalTimelineCuts` `4,096 → 20,000`、`maxLocalTimelineBoundaries` `4,096 → 32,768`、`maxLocalStorageOverlapRows` `4,096 → 16,384`，以及对应文件字节上限 `2 MiB → 8 MiB`），避免 12–24 小时本地稳定性压测在超过 5.68 小时后因 `worker status cut limit exceeded` 失败关闭。

- Stabilize `control.Snapshot.HashSlots.Revision` (`Node.HashSlotTableVersion`) so it advances only when the hash-slot routing table actually changes (tracked with monotonic in-memory FSM/runtime hash-slot sequences across A→B→A transitions without changing persisted Controller state) instead of bumping on every unrelated Controller revision such as Presence claims or OpsMCP updates, and map `slot/proxy.ErrReadStaleRoute`, `ErrNotLeader`, and `ErrNoLeader` in `internal/infra/cluster/error_map.go` to retryable `channelappend` routing errors (`ErrStaleRoute` / `ErrNotLeader` / `ErrRouteNotReady`) instead of permanent `ErrAppendFailed` (#1273). / 稳定 `control.Snapshot.HashSlots.Revision`（`Node.HashSlotTableVersion`），使其仅在哈希槽路由表实际变更时递增（通过内存单调 FSM/Runtime 序列号检测 A→B→A 变更且不改动持久化 Controller 状态），不再随 Presence 认领或 OpsMCP 等无关 Controller 版本递增而误判为路由陈旧；同时在 `internal/infra/cluster/error_map.go` 将 `slot/proxy.ErrReadStaleRoute`、`ErrNotLeader` 与 `ErrNoLeader` 映射为可重试的 `channelappend` 路由错误而非永久性 `ErrAppendFailed`（#1273）。

- Prevent `pkg/slot/proxy` send-permission cohort recycling from resetting an embedded `cohortExecContext` in place after its `Done()` channel was observed, an armed execution timer fired concurrently, or `CloseSendPermissionReads` closed the pool; fixes a data race and `panic: context: internal error: missing cancel error` when local barrier reads derive `context.WithTimeout` from the cohort context. / 修复 `pkg/slot/proxy` 发送权限合批队列回收时在 `cohortExecContext.Done()` 已被观察、执行定时器并发触发或 `CloseSendPermissionReads` 已关闭对象池后仍原地清零内嵌上下文的问题，消除本地读屏障派生 `context.WithTimeout` 时与 Go `propagateCancel` 协程竞争触发的 `panic: context: internal error: missing cancel error` 与数据竞争。

## [v3.3.1] - 2026-12-13

### 🔒 Security / 安全

- Upgrade `github.com/klauspost/compress` to `v1.20.5` in the root Go module (`CVE-2026-116591`) and pin `github.com/klauspost/compress@v1.20.5` (`CVE-2026-116591`) plus `github.com/go-openapi/swag/yamlutils@v0.27.3` (`CVE-2026-85280`) in the embedded Prometheus Docker build (`3.14.0-wukongim.5`), clearing all `CRITICAL` and `HIGH` Trivy findings across `wukongim`, `wkcli`, and embedded Prometheus. / 将根模块 `github.com/klauspost/compress` 升级至 `v1.20.5`（修复 `CVE-2026-116591`），并在内嵌 Prometheus Docker 构建（`3.14.0-wukongim.5`）中显式固定 `github.com/klauspost/compress@v1.20.5`（`CVE-2026-116591`）与 `github.com/go-openapi/swag/yamlutils@v0.27.3`（`CVE-2026-85280`），清零 `wukongim`、`wkcli` 与内嵌 Prometheus 二进制的全部 Trivy `CRITICAL`/`HIGH` 漏洞。

### ⬆️ Upgrade Notes / 升级说明

- `v3.3.1` is the first published `v3.3.x` release (`v3.3.0` was withheld before publication by the Trivy vulnerability gate) and includes every feature, performance improvement, and bug fix listed under `v3.3.0` below (Multi-Agent `ChannelTypeAgentGroup = 12`, `cmd/wkagentmcp`, AgentGroup Manager UI/SDKs/benchmark, Pebble `bufferedTableFS` & LSM compaction tuning, write/read/gateway hot-path optimizations, `/readyz` gateway readiness fix, and quorum pending-proposal livelock fix). Upgrade all cluster nodes before creating `channel_type = 12` AgentGroup channels so every 256-Hash-Slot leader recognizes metadata tables `30`/`31`, Slot FSM commands `85`–`89`, read RPC `114`, and `publication_metadata` wire version `3`; rolling back after writing `channel_type = 12` data requires restoring a pre-feature backup. / `v3.3.1` 是首个公开发布的 `v3.3.x` 正式版本（`v3.3.0` 在发布前被 Trivy 安全门禁拦截且未公开发布），包含下方 `v3.3.0` 节内的全部新功能、性能优化与问题修复（多 Agent `ChannelTypeAgentGroup = 12`、`cmd/wkagentmcp`、AgentGroup 管理台/SDK/压测、Pebble 顺序写缓冲与 LSM 压缩调优、高并发读写与网关热路径优化、`/readyz` 网关就绪修复及多数派待决提案活锁修复）。在创建 `channel_type = 12` AgentGroup 频道前，请先完成集群全部节点滚动升级，以确保各 256 Hash Slot 主节点均支持元数据表 `30`/`31`、Slot FSM 命令 `85`–`89`、读 RPC `114` 与 `publication_metadata` wire v3；写入 `channel_type = 12` 数据后如需回滚，须恢复升级前备份。

## [v3.3.0] - 2026-12-13

### 🚀 New Features / 新功能

- Add `wkcli bench capacity agent-group` (`internal/bench/agentgroup`) to benchmark `ChannelTypeAgentGroup = 12` Selective Wakeup (`wakeUids`) vs Broadcast (`wakeAll`) side-by-side over real JSON-RPC 2.0 WebSocket sessions (up to the 1,024-member ceiling): provisions human (`wake_mode=always`) and agent (`wake_mode=targeted`) members via public HTTP APIs, auto-discovers WebSocket routes via `GET /route`, verifies 100% delivery completeness, zero duplicate deliveries, and zero untargeted agent leaks as hard gates, aggregates multi-node Prometheus deltas (`wukongim_agent_group_delivery_recipients_total`, `go_memstats_alloc_bytes_total`, `go_memstats_mallocs_total`), writes deterministic `agent_group_report.json` and `summary.md` reports, and is verified by a black-box real-cluster E2E test (`test/e2e/message/agent_group/agent_bench_test.go`). / 新增 `wkcli bench capacity agent-group`（`internal/bench/agentgroup`）压测子命令，通过真实 JSON-RPC 2.0 WebSocket 会话对 `ChannelTypeAgentGroup = 12`（最高 1,024 成员上限）的选择性唤醒（`wakeUids`）与全员广播（`wakeAll`）进行同场景并排对比压测：通过公共 HTTP API 批量准备人类（`wake_mode=always`）与 Agent（`wake_mode=targeted`）成员、自动经 `GET /route` 发现 WebSocket 入口、以 100% 投递完整、0 重复投递与 0 非目标 Agent 泄露作为硬门控，并聚合采集多节点 Prometheus 指标增量（`wukongim_agent_group_delivery_recipients_total`、`go_memstats_alloc_bytes_total`、`go_memstats_mallocs_total`）、输出确定性 `agent_group_report.json` 与 `summary.md` 对比报告，配齐真实集群黑盒 E2E 验证（`test/e2e/message/agent_group/agent_bench_test.go`）。

- Add the Manager Web UI AgentGroup (`ChannelTypeAgentGroup = 12`) Observability & Control panel (`/business/agent-groups`) and Manager HTTP APIs (`GET /manager/channels/12/:channel_id/agent-group`, `PATCH .../agent-group/policy`, `POST .../agent-group/member-attributes`, `POST .../agent-group/members/add`) plus decoded `agent_routing` metadata on `GET /manager/messages` and its message detail sheet: inspect bounded anti-loop guard state (`consecutive_agent_turns`, `last_human_seq`, `soft_frozen`, optional derived `t1/12/...` Thread scope), tune `max_consecutive_agent_turns` / `max_hop_depth` (`1..64`, lifting soft-freeze), toggle member `wake_mode` / `read_only` inline, add members by preset role (`agent`, `coordinator`, `human`, `observer`), and inspect causal `trace_id` relay chains with hop-limit highlights, backed by real-cluster black-box E2E tests (`test/e2e/message/agent_group/agent_manager_test.go`). / 新增 Manager 管理后台 Agent 群（`ChannelTypeAgentGroup = 12`）观测与管控台（`/business/agent-groups`）及配套 Manager HTTP API（`GET /manager/channels/12/:channel_id/agent-group`、`PATCH .../agent-group/policy`、`POST .../agent-group/member-attributes`、`POST .../agent-group/members/add`），并在 `GET /manager/messages` 及其消息详情抽屉中透出解码后的 `agent_routing` 元数据：支持查看有界尾扫描防死循环守卫状态（`consecutive_agent_turns`、`last_human_seq`、`soft_frozen` 及可选派生 `t1/12/...` 讨论串视图）、动态调整 `max_consecutive_agent_turns`/`max_hop_depth`（`1..64` 并可解除软冻结）、行内切换成员 `wake_mode`/`read_only`、按预设角色（`agent`/`coordinator`/`human`/`observer`）新增成员以及按 `trace_id` 聚合可视化多跳接力链与跳数上限高亮，并配齐真实集群黑盒 E2E 验证（`test/e2e/message/agent_group/agent_manager_test.go`）。

- Add zero-dependency Python (`docs-site/examples/agent-worker-python`, Python 3.10+ stdlib RFC 6455 `asyncio` WebSocket client) and TypeScript/Node.js (`docs-site/examples/agent-worker-ts`, Node 22+ built-in `WebSocket`/`fetch` + strict `.d.mts` types) `AgentWorker` reference SDKs, framework adapters (LangGraph / OpenAI Agents SDK and Vercel AI SDK), and loopback `ColdStartWebhookServer` helpers (`msg.offline` plain/gzip cold-start wakeups and `agent.loop_limit` alerts) for `ChannelTypeAgentGroup = 12`, backed by cross-language real-cluster E2E tests (`test/e2e/message/agent_group/agent_sdk_test.go`), `docs-site` CI verification hooks, and bilingual tutorial guides. / 为 `ChannelTypeAgentGroup = 12` 新增零外部依赖的 Python（`docs-site/examples/agent-worker-python`，基于 Python 3.10+ 标准库实现 RFC 6455 `asyncio` WebSocket 客户端）与 TypeScript/Node.js（`docs-site/examples/agent-worker-ts`，基于 Node 22+ 内置 `WebSocket`/`fetch` 与完整严格 `.d.mts` 类型声明）轻量 `AgentWorker` 参考 SDK、主流 AI 框架适配器（LangGraph / OpenAI Agents SDK 与 Vercel AI SDK）以及内置回环 `ColdStartWebhookServer`（支持 `msg.offline` 明文与 gzip 压缩离线冷启动唤醒及 `agent.loop_limit` 告警），并补齐跨语言真实集群黑盒 E2E（`test/e2e/message/agent_group/agent_sdk_test.go`）、`docs-site` CI 自动化校验与中英双语教程。

- Add two active-wakeup modes to `cmd/wkagentmcp` so external AI agents can react to WuKongIM `ChannelTypeAgentGroup = 12` Selective Wakeups without idle polling: add `--enable-claude-channel` over MCP `stdio` (advertising experimental `claude/channel` capability and pushing `notifications/claude/channel` frames with sanitized `[a-zA-Z0-9_]` metadata for `recv` and terminal `stream.finish` handoffs, including parent-filtered derived `t1/12/...` Threads while suppressing self-echoes and `stream.delta` noise), and add the `wkagentmcp watch` event-driven subcommand (zero idle LLM tokens, strict per-channel FIFO serialization with bounded `--max-concurrency` and `--exec-timeout`, shell-free single-pass template expansion plus `stdin` JSON and `WK_*` env vars, JSONL stdout mode, and optional `--mcp-listen` embedded loopback Streamable HTTP `/mcp` sharing the watcher's single WebSocket session to avoid `presence_conflict` kicks). / 为 `cmd/wkagentmcp` 新增两种主动唤醒模式，使外部 AI Agent 无需空转轮询即可实时响应 WuKongIM `ChannelTypeAgentGroup = 12` 的选择性唤醒：在 MCP `stdio` 模式下新增 `--enable-claude-channel`（声明实验性 `claude/channel` 能力，并针对 `recv` 与终态 `stream.finish` 主动推送携带合规 `[a-zA-Z0-9_]` 元数据的 `notifications/claude/channel` 通知，支持按父群过滤同时匹配派生 `t1/12/...` 讨论串，自动屏蔽自身回显与 `stream.delta` 噪音）；新增通用事件驱动子命令 `wkagentmcp watch`（空闲 0 LLM Token 消耗，支持同频道严格 FIFO 串行、跨频道有界 `--max-concurrency` 与 `--exec-timeout`、免 shell 注入的单次占位符展开与 `stdin` JSON / `WK_*` 环境变量注入、纯 JSONL 标准输出模式，以及可选 `--mcp-listen` 内置回环 Streamable HTTP `/mcp` 服务共享 watcher 唯一 WebSocket 会话以避免同 UID `presence_conflict` 互踢）。

- Add Phase 1.5 Multi-Agent developer tooling, interactive Swarm Demo, and bilingual v3 documentation: ship standalone Go MCP bridge `cmd/wkagentmcp` (stdio and `CrossOriginProtection`-guarded Streamable HTTP with persistent reconnecting JSON-RPC WebSocket inbox, 8 default messaging/read tools, and 4 `--enable-admin-tools`-gated channel admin tools); ship the embedded `/swarmdemo/` Multi-Agent Swarm Demo integrated into the 7-Demo catalog (`node demo/start.mjs`, `demo/home/`, `internal/access/api/demoui/swarmdist/`) demonstrating Selective Wakeup, `stream.finish` handoff, derived `t1/12/...` Threads, and `reason_code=31` anti-loop soft-freeze/reset; and align `docs-site/` OpenAPI (51 Product HTTP operations, 6 Webhooks including opt-in `agent.loop_limit`, JSON-RPC `agentRouting`, `ReasonAgentLoopLimitExceeded = 31`, and `RPCSlotAgentGroupRead = 114`) alongside bilingual `AgentGroup (12)` and `wkagentmcp` guides. / 新增多 Agent 协作 1.5 期开发者工具、交互式多 Agent 协作演示与中英双语 v3 文档：发布独立 Go 原生 MCP 桥接工具 `cmd/wkagentmcp`（支持 stdio 与带 `CrossOriginProtection` 防护的 Streamable HTTP、持久重连 JSON-RPC WebSocket 收件箱、默认 8 个消息/只读工具及 `--enable-admin-tools` 门控的 4 个频道管理工具）；新增嵌入式 `/swarmdemo/` 多 Agent 协作演示并完整接入 7 合 1 Demo 目录（`node demo/start.mjs`、`demo/home/`、`internal/access/api/demoui/swarmdist/`），直观呈现选择性唤醒、`stream.finish` 接力、派生 `t1/12/...` 讨论串与 `reason_code=31` 防循环软冻结及人类重置；并全面对齐 `docs-site/` 公共文档契约（51 条 Product HTTP OpenAPI、6 个 Webhook 含按需开启的 `agent.loop_limit`、JSON-RPC `agentRouting`、`ReasonAgentLoopLimitExceeded = 31`、`RPCSlotAgentGroupRead = 114`）及中英双语 `AgentGroup (12)` 与 `wkagentmcp` 指南。

- Add Phase 1 Multi-Agent Communication Infrastructure (`ChannelTypeAgentGroup = 12`) with orthogonal per-channel member attributes (`actor_kind: human|agent`, `wake_mode: always|targeted`, `read_only: bool`; preset aliases `human`, `coordinator`, `agent`, `observer`; immutable in-place `actor_kind`, hard 1,024-member cap), `POST /channel/member_attributes` and paginated `GET /channel/members` APIs, protocol-level durable `agent_routing` (`SourceAgentGroup = 3`, wire v3) on HTTP `/message/send` and JSON-RPC `send`/`RECV`, Selective Wakeup across durable/transient/thread (`t1/12/...`) sends and deferred `stream.finish` handoffs with strict single-wakeup and Presence-confirmed offline webhooks, Leader-local O(1) anti-loop Chain Guards (`ReasonAgentLoopLimitExceeded = 31`, soft-freeze auto-reset on human durable sends, <=64-record failover tail rebuild, opt-in 10s rate-limited `agent.loop_limit` webhook), differential human-only `/conversation/list` membership projection with authoritative read/thread-send fallback, four low-cardinality `wukongim_agent_group_*` Prometheus counters, and full `pkg/db/inspect` & `pkg/db/transfer` support. / 新增多 Agent 协作通信基础设施一期（`ChannelTypeAgentGroup = 12`）：支持频道级正交成员属性（`actor_kind: human|agent`、`wake_mode: always|targeted`、`read_only: bool` 及 `human`/`coordinator`/`agent`/`observer` 预设角色、`actor_kind` 就地不可变、1,024 成员硬上限）及 `POST /channel/member_attributes`、`GET /channel/members` 分页接口；在 HTTP `/message/send` 与 JSON-RPC `send`/`RECV` 上支持协议级持久化 `agent_routing`（`SourceAgentGroup = 3`，wire v3）；提供覆盖持久/瞬时/子线程（`t1/12/...`）及流式 `stream.finish` 延迟移交（严格单次唤醒 + Presence 确认离线推送）的选择性唤醒（Selective Wakeup）；内置 Leader 本地 O(1) 防死循环熔断器（`ReasonAgentLoopLimitExceeded = 31`、人类消息自动解冻、切主 <=64 条尾扫描重建及按需开启的 10s 限频 `agent.loop_limit` Webhook）；实现仅面向人类成员的差分会话投影与全链路权威回退读权限、4 项低基数 `wukongim_agent_group_*` Prometheus 指标，以及完整的 `pkg/db/inspect` 与 `pkg/db/transfer` 导出导入校验支持。

### 🔧 Improvements / 改进

- Improve Pebble storage flush and compaction stability under sustained synced writes: add pooled sequential `.sst` write buffering (`bufferedTableFS`: `1 MiB` on Darwin, `256 KiB` elsewhere, strictly flushed before every `Sync`/`SyncData`/`SyncTo`/`Read`/`Stat`/`Close` barrier while keeping WAL `.log` and `MANIFEST` writes unbuffered) in `pkg/db/internal/engine`, and align the 64 MiB message store's LSM sizing in `pkg/db/message` (`LBaseMaxBytes = 256 MiB`, `TargetFileSizeBase = 16 MiB` scaling up to `128 MiB`, `FlushSplitBytes = 32 MiB`, `CompactionDebtConcurrencyBytes = 512 MiB`, preserving on-disk SSTable compatibility and direct rollback), plus widen the local three-node shakeout `/metrics` scrape timeout from `3s` to `10s`. / 优化持续同步写场景下的 Pebble 存储刷盘与压缩稳定性：在 `pkg/db/internal/engine` 中为新建不可变 `.sst` 文件引入池化顺序写缓冲（`bufferedTableFS`：Darwin `1 MiB`、其他平台 `256 KiB`，所有 `Sync`/`SyncData`/`SyncTo`/`Read`/`Stat`/`Close` 屏障前严格刷盘，WAL `.log` 与 `MANIFEST` 保持零缓冲），并在 `pkg/db/message` 中将 64 MiB 消息库 LSM 参数对齐为 `LBaseMaxBytes = 256 MiB`、`TargetFileSizeBase = 16 MiB`（逐层翻倍上限 `128 MiB`）、`FlushSplitBytes = 32 MiB` 与 `CompactionDebtConcurrencyBytes = 512 MiB`（保持磁盘 SSTable 格式兼容并支持直接回滚），同时将本地三节点 shakeout `/metrics` 抓取超时由 `3s` 放宽至 `10s`。

- Significantly reduce heap allocations and tail latency across three-node `SEND` and `channel-append` write paths (100% pure safe Go, zero `unsafe`, unchanged wire/storage/Raft/quorum semantics): optimize Multi-Raft Slot stepping, `WKSRB1` batch transport, and heartbeat/storage-work pooling; switch routine Controller Raft status checks to zero-allocation `BasicStatus()` and fast batch codecs; pool Channel reactor futures, single-waiter proposals, quorum exchange borrowed decoding, and zero-closure commit receivers; batch multi-Slot `ReadSlotBarriers` and send-permission cohorts; optimize Raft log persistence and typed generic inter-node transport schedulers. / 大幅降低三节点 `SEND` 与 `channel-append` 高并发写路径的内存分配与尾延迟（全量纯安全 Go、零 `unsafe`、网络/存储/Raft/仲裁语义零变更）：优化 Multi-Raft Slot 步进、`WKSRB1` 批传输与心跳/异步存储任务池化；将常规 Controller Raft 状态检查切换为零分配 `BasicStatus()` 并引入快速批编解码；池化频道 Reactor Future、单等待者提案、从节点借用零拷贝解码与零闭包仲裁提交回调；批量合并多 Slot `ReadSlotBarriers` 与发送权限聚合查询，并优化 Raft 日志持久化及泛型节点间传输调度器。

- Significantly improve high-QPS conversation and message read performance (`/conversation/list`, `/conversation/sync`, `/channel/messagesync`): coalesce same-leader physical Slot reads into per-Leader-Node binary RPCs (`RPCNodeMessageUpdates`, `RPCNodePermissionMetadata`, `RPCNodeChannelRuntimeMetadata`), batch cross-Slot Raft `ReadIndex` heartbeats, adopt zero-copy Pebble `ViewIter` / `Snapshot.View` scans and batched persisted head/recent reads, replace `container/list` in message-store warm caches with intrusive LRU caching, and eliminate reflection-based JSON marshaling via pooled direct response encoders. / 大幅提升高 QPS 会话与消息读路径性能（`/conversation/list`、`/conversation/sync`、`/channel/messagesync`）：将同主节点物理 Slot 读取聚合为按主节点合并的二进制 RPC（`RPCNodeMessageUpdates`、`RPCNodePermissionMetadata`、`RPCNodeChannelRuntimeMetadata`），批量合并跨 Slot Raft `ReadIndex` 心跳，在存储扫描中采用零拷贝 Pebble `ViewIter`/`Snapshot.View` 与批量持久化头读，以侵入式 LRU 替换消息库暖缓存中的 `container/list`，并通过池化直接编码消除 JSON 反射序列化开销。

- Optimize TCP, WebSocket, HTTP/JSON-RPC, MQTT 5 gateway, Presence, and Online Delivery fanout paths: extend zero-allocation owned outbound writes across TCP (`OwnedObservedWriter`) and WebSocket (`OwnedWebSocketMessageWriter`), add pooled/tiered WKProto and direct JSON-RPC codecs plus two-pass MQTT 5 dataplane encoding, optimize Go client writer `RawConn` non-blocking writes and synchronous `pendingEntry` pooling, cut `CONNECT`/`PING`/`PONG` and Presence touch/directory churn, and accelerate cross-node `RECV` fanout via `PreparedSessionWriter` and flat recipient batching. / 全面优化 TCP、WebSocket、HTTP/JSON-RPC、MQTT 5 网关、Presence 在线路由与 Online Delivery 扇出热路径：将零分配所有权写路径贯通至 TCP（`OwnedObservedWriter`）与 WebSocket（`OwnedWebSocketMessageWriter`），新增池化/分层 WKProto 与直写 JSON-RPC 编解码及两阶段 MQTT 5 数据面编码，优化 Go 客户端 `RawConn` 非阻塞写与同步 `pendingEntry` 池化，降低 `CONNECT`/`PING`/`PONG` 与 Presence 活跃保活开销，并通过 `PreparedSessionWriter` 与扁平化批次加速跨节点 `RECV` 扇出。

- Slim down the published WuKongIM Docker runtime image by compiling `wukongim` and `wkcli` with `-trimpath` and `-ldflags "-s -w -buildid="` (matching native release packages while keeping Go runtime stack traces, `pprof` symbols, and build-info SBOM/vulnerability metadata intact), excluding internal `wkcloudsim` from the container image, and moving `wkanalysis` to a dedicated `analysis` Dockerfile target used by the local `docker-compose.yml` `analysis` profile. / 精简发布的 WuKongIM 生产 Docker 镜像体积：为镜像内的 `wukongim` 与 `wkcli` 统一启用 `-trimpath` 与 `-ldflags "-s -w -buildid="`（与原生安装包构建参数保持一致，保留 Go 运行时堆栈、`pprof` 符号及 SBOM/漏洞扫描所需的构建元数据），从生产镜像中移除内部 `wkcloudsim` 工具，并将 `wkanalysis` 拆分至专用的 `analysis` 构建阶段供本地 `docker-compose.yml` 的 `analysis` profile 使用。

### 🐛 Bug Fixes / 问题修复

- Fix a static-cluster `/readyz` startup and shutdown readiness race in `internal/app`: `readyzReport` previously returned `200 OK` as soon as cluster write routes were ready even though `App.Start` starts the HTTP API server before `a.gateway.Start()` finishes binding all configured gateway listeners (such as WKProto, WebSocket, and MQTT). Track configured gateway admission readiness via an atomic `gatewayReady` flag set after `a.gateway.Start()` and restore-maintenance fencing complete and cleared at `App.Stop` / startup rollback so `/readyz` returns `503` (`gateway not ready`) during gateway startup and shutdown without blocking on `lifecycleMu`. / 修复 `internal/app` 中静态集群 `/readyz` 在启动与停机阶段的就绪竞态：`App.Start` 先启动 HTTP API 服务再执行 `a.gateway.Start()`，此前 `readyzReport` 在集群写路由就绪后即返回 `200 OK`，可能在 WKProto/WebSocket/MQTT 等网关监听器尚未全部完成绑定前提前暴露就绪。现通过原子标志 `gatewayReady` 在 `a.gateway.Start()` 及恢复维护围栏完成后置位、并在 `App.Stop` 与启动回滚时立即复位，使 `/readyz` 在网关启动中与停机排空期间无锁返回 `503`（`gateway not ready`），避免阻塞在 `lifecycleMu` 上。

- Fix a durable-quorum channel pending-proposal livelock and retry-safety bug in `pkg/channel` (`replication`, `worker`, `reactor`): when a quorum commit round timed out or cancelled with an ambiguous durability outcome (`AppendOutcomeUnknown`), `quorumLog` retained `state.pending` (its original `CommandID`) and rejected subsequent appends carrying fresh `MessageID`/`CommandID` values with `channel: backpressured` indefinitely until channel eviction/reinstall; additionally, retrying an already-ambiguous `state.pending` could prematurely clear it if every voter in the retry round returned `AppendOutcomeDefinitelyNotWritten`. Add `PendingProposalResolver` (`ResolvePending` / `SubmitResolvePendingReceiver`) on `quorumLog` while preserving existing `Commit`/`SubmitCommit` `ErrBackpressured` contracts, ensure `resolveRoundLocked` only clears `state.pending` on unwritten votes for newly created rounds (`clearOnUnwritten`), add non-batched deferred `TaskQuorumResolvePending` execution on the `StoreAppend` worker pool, and drive demand-driven pending-proposal convergence in `pkg/channel/reactor` (with bounded exponential backoff up to `250ms`, `ErrStaleMeta`/`ErrNotReady` fencing, LEO/HW advancement, and lifecycle eviction guarding) before flushing newer queued appends. / 修复 `pkg/channel`（`replication`、`worker`、`reactor`）中多数派持久日志待决提案活锁及重试安全缺陷：当多数派提交轮次因本地或对端超时/取消产生未知持久化结果（`AppendOutcomeUnknown`）时，`quorumLog` 为共识安全保留旧 `CommandID` 的 `state.pending`，但上层后续重发与新消息均携带新 `MessageID`/`CommandID`，导致该频道持续返回 `channel: backpressured` 直至驱逐重装；同时在重试已有未知待决提案时，若重试轮次各节点均返回 `AppendOutcomeDefinitelyNotWritten`，原有逻辑可能过早清空 `state.pending`。本次在保持既有 `Commit`/`SubmitCommit` `ErrBackpressured` 契约不变的前提下，为 `quorumLog` 新增 `PendingProposalResolver`（`ResolvePending` / `SubmitResolvePendingReceiver`），限制 `resolveRoundLocked` 仅对首轮新建提案在确定未写入时清理 `state.pending`，在 `StoreAppend` 工作池新增非批处理延迟提交任务 `TaskQuorumResolvePending`，并在 `pkg/channel/reactor` 中引入按需触发的待决提案收敛流程（含最高 `250ms` 有界指数退避、`ErrStaleMeta`/`ErrNotReady` 元数据围栏、LEO/HW 推进与生命周期驱逐守卫），待原待决提案收敛后再推进队列中的新写入。

### ⬆️ Upgrade Notes / 升级说明

- Upgrade all cluster nodes before creating `channel_type = 12` AgentGroup channels so every 256-Hash-Slot leader recognizes metadata tables `30`/`31`, Slot FSM commands `85`–`89`, read RPC `114`, and `publication_metadata` wire version `3`; rolling back after writing `channel_type = 12` data requires restoring a pre-feature backup. / 在创建 `channel_type = 12` AgentGroup 频道前，请先完成集群全部节点滚动升级，以确保各 256 Hash Slot 主节点均支持元数据表 `30`/`31`、Slot FSM 命令 `85`–`89`、读 RPC `114` 与 `publication_metadata` wire v3；写入 `channel_type = 12` 数据后如需回滚，须恢复升级前备份。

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
