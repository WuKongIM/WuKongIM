# AgentGroup 频道（`ChannelTypeAgentGroup = 12`）协议与内核规格

状态：Phase 1 规格定稿（Draft，待实施）。

代码基线：`73cfeb285c6df5f3773329c21a3a7af8a36fb68f`。

本文档定义 WuKongIM v3 Multi-Agent 通信基础设施 **Phase 1** 的协议与内核设计，正式启用协议中预留的 `ChannelTypeAgentGroup = 12` 频道类型，提供**频道级正交成员属性、持久化有界路由元数据 `agent_routing`、选择性唤醒（含流式终态动态交接）、派生 `ChannelTypeThread = 13` 子任务隔离、Slot Leader 级 O(1) 防死循环软冻结护栏、差异化会话目录投影与 1,024 成员有界协作空间**。

所有部署均为集群，默认固定 **256 Hash Slots**；单节点集群与多节点集群执行完全相同的权限、Slot 元数据、持久追加、在线投递与恢复路径，不引入任何绕过集群语义的本地捷径。

---

## 1. 目标与非目标

### 1.1 目标（Phase 1）

- **正交成员属性建模**：在频道自身 Hash Slot 内为 `ChannelTypeAgentGroup = 12` 的每位成员维护三个独立正交属性——`actor_kind`（`human | agent`）、`wake_mode`（`always | targeted`）、`read_only`（`bool`），并通过 HTTP 管理 API 提供可选预设角色别名（`human / coordinator / agent / observer`）。
- **协议级有界持久化路由**：在 HTTP `POST /message/send` 与 JSON-RPC `send` 入口支持可选 `agent_routing` 字段，随消息持久落盘并在 JSON-RPC `RECV` 与 `/channel/messagesync` 返回；内核不解析业务 `payload`；二进制 WKProto 保持 v6 向后兼容。
- **选择性唤醒（Selective Wakeup）**：消息对频道全员持久化可见，但在线投递与 `msg.offline` Webhook 仅覆盖 `always` 成员及显式命中的 `wake_uids` / 合法 `wake_all`，使休眠 `targeted` Agent 零无效推送与零 Token 消耗。
- **流式消息终态动态交接**：流式消息（`setting.stream = true`）的基础消息与公开 `stream.delta` 仅推给 `always` 成员；`targeted` 成员延迟至 `stream.finish` 唤醒一次，且允许 `POST /message/event`（`stream.finish`）动态补充最终 `wake_uids`。
- **原生 Thread 子任务隔离**：将 `ChannelTypeThread = 13` 合法父频道从 `{1, 2}` 扩展至 `{1, 2, 12}`；每个 Thread 独立维护防循环计数，且 Thread 内对所有可写 `agent` 成员一律仅按 `wake_uids` / `wake_all` 唤醒。
- **O(1) 防死循环软冻结**：在频道与各 Thread 各自的 256-Slot Leader Writer 内存中以 O(1) 维护连续 Agent 轮次护栏与 `effective_hop`，触达上限时无副作用拒绝写入、限频触发告警 Webhook，并由任意 `human` 持久消息自动清零恢复。
- **高规模跨工作区无热点**：按 `actor_kind` 差异化维护 `user_channel_membership`（`human` 写入会话目录、`agent` 跳过 UID 投影），同时将单 `AgentGroup` 成员硬上限锁定为 `1,024`（不进入 `large` 模式），在支撑热门 `agent_uid` 横跨十万级工作区的前提下保持单频道筛选极简高速。

### 1.2 非目标（明确延后至 Phase 2 或保持独立边界）

以下能力**不在 Phase 1 范围内**：

- **Agent Worker Pool（竞争消费组 / HRW 粘性路由）**（Phase 2）。
- **流式租约自动封口（Stream Lease & Sweeper）**（Phase 2）。
- **`POST /message/update` 联动 `wake_uids`（HITL 审批即时唤醒）**（Phase 2）。
- **Scoped Ephemeral Token（按频道/能力受限短期凭证）**（Phase 2）。
- **二进制 WKProto 协议版本升级（v6 → v7）** 及原生移动/桌面端 SDK 线缆帧修改。
- **Swarm MCP Server、Python/TypeScript Agent 框架适配器与 `demo/swarmdemo/`**（外围生态阶段）。
- **LLM 编排、Prompt 拼接、工具执行与状态机调度**（严禁塞入 WuKongIM 内核）。
- **10 万级大群 `AgentGroup`**（万人围观 AI 直播场景走 `ChannelTypeLive = 9` 或普通 `ChannelTypeGroup = 2`）。

---

## 2. 设计时核实的基线实现

以下事实已在基线提交 `73cfeb285c6df5f3773329c21a3a7af8a36fb68f` 核实：

| 代码位置 | 当前基线行为 | 对本规格的设计影响 |
| --- | --- | --- |
| `pkg/protocol/frame/common.go` | 已预留 `ChannelTypeAgent = 11`、`ChannelTypeAgentGroup = 12`、`ChannelTypeThread = 13`；`ReasonCode` 枚举末尾为 `ReasonSystemBusy = 30` | 直接启用 `ChannelTypeAgentGroup = 12`；新增 `ReasonAgentLoopLimitExceeded` 紧接 `ReasonSystemBusy` 后分配 |
| `pkg/protocol/frame/send.go` | 二进制 `SendPacket` 为固定布局，无通用扩展路由头 | Phase 1 不升 WKProto v7；旧 WKProto 客户端可正常向 `12` 发送并走默认唤醒策略 |
| `pkg/protocol/jsonrpc/types.go` | `SendParams`（含 camelCase/snake_case 兼容解包）与 `RecvMessage` 为 JSON 编码，供 EasySDK 使用 | 可无破坏性地增加可选 `agentRouting` / `agent_routing` 字段 |
| `pkg/protocol/publication/metadata.go` | 有界版本化持久元数据编解码（当前仅 `SourceMQTT = 1`、`SourceWill = 2`，上限 32 KiB） | 可扩展专用 `SourceAgentGroup` / 有界路由编解码，或复用 `PublicationMetadata` 槽位完成 Raft 复制与字节记账 |
| `pkg/db/message/compat.go` | 每条持久消息行已支持可选 `PublicationMetadata []byte`，并纳入 Raft 复制、扫描字节上限、截断与离线校验 | 承载持久化 `agent_routing` 零新行结构改动；存量频道保持 `nil` |
| `pkg/db/meta/types.go`、`table_channel.go`、`table_subscriber.go` | 已注册表 ID 1–29（`6/7` 保留不可复用）；`TableIDChannel = 2` 与 `TableIDSubscriber = 5` 无 AgentGroup 字段 | 新增两张 Slot 级注册表承载 `AgentGroup` 策略与成员正交属性，与 `Channel`/`Subscriber` 共置同 Slot 原子提交，不破坏既有表行格式 |
| `pkg/dataformat/format.go` | `CurrentFormat = "wukongim-v3"`、`CurrentVersion = 2` | 须明确持久格式能力与升级/回滚边界（见第 6.3 节） |
| `internal/usecase/channel/app.go`、`types.go` | 普通订阅者变更统一投影到 `user_channel_membership` 并维护 `large` 标志；拒绝 `ChannelTypeThread = 13` 的元数据与成员变更 | 为 `12` 增加 1,024 上限校验、禁止 `large=1`、按 `actor_kind` 差异化投影与 `actor_kind` 原地修改拦截 |
| `internal/usecase/message/permission.go` | `channelTypeAgent = 11` 有独立检查；`12` 当前落入 `default` 仅查终态，无成员与属性校验 | 新增 `channelTypeAgentGroup = 12` 完整权限链（成员、`read_only`、`wake_all` 鉴权）及 `t1/12/...` 父权限继承 |
| `internal/usecase/message/thread.go`、`internal/access/api/message_send.go` | `Thread` 校验与 `thread_root_message_id` 语法糖仅接受 `parent_channel_type ∈ {1, 2}` | 扩展接受 `12`，保留冷线程免激活、`NoPersist` 走父权威、禁止嵌套线程约束 |
| `internal/usecase/message/event_delivery.go`、`internal/access/api/message_event.go` | `POST /message/event` 暂不支持 `headers`；`notifyStreamEvent` 按 128 成员分页全量推送公开流事件，对 `Thread` 委托父频道 | 为 `12` 与 `t1/12/...` 引入分流投递（公开增量仅推 `always`），并在 `stream.finish` 支持可选动态 `wake_uids` 与终态定向唤醒 |
| `internal/runtime/channelappend/` | 单频道 Writer 在 256-Slot Leader 串行追加并分页构造不可变 `onlinedelivery.Plan` | 精确落点：Writer 内嵌 O(1) Chain Guard + 单页选择性唤醒 `Plan` 裁剪 |
| `internal/runtime/webhook/types.go` | 已有 `msg.notify`、`msg.offline`、`user.onlinestatus`、`user.session.status`（opt-in） | 新增 opt-in `agent.loop_limit` 告警事件，避免破坏存量 Webhook 接收端 |

---

## 3. 领域模型与核心规则

### 3.1 频道身份、派生 Thread 与单频道规模边界

- **主频道类型**：`ChannelTypeAgentGroup = 12`（`uint8`）。
- **单频道硬上限**：`MaxAgentGroupMembers = 1024`。
  - 任何试图使 `channel_type = 12` 的普通订阅者总数超过 `1,024` 的写入（`Upsert`、`SubscriberAdd`）必须在提交前失败，返回 HTTP `422 Unprocessable Entity`（`code: "member_limit_exceeded"`）。
  - `ChannelTypeAgentGroup = 12` **永远不进入 `large = true` 模式**；请求显式传入 `large = 1` 返回 HTTP `400 invalid_request`。
- **派生 Thread 挂载**：
  - `ChannelTypeThread = 13` 的合法父频道集合从 `{1, 2}` 扩展为 `{1, 2, 12}`。
  - 规范编码遵循既有格式：`t1/12/<root_message_id>/<base64_raw_url(agent_group_channel_id)>`（总长 ≤ `1,024` 字节）。
  - 继承既有 Thread 约束：不创建订阅表、不写入会话目录、不接受嵌套线程、拒绝 `SyncOnce` 与 `RequestScoped`、冷线程读取不激活内存运行时、`POST /channel/thread/summaries` 与 `POST /message/send` 的 `thread_root_message_id` 语法糖均支持 `channel_type = 12`。
- **CMD 与 RequestScoped**：
  - `SyncOnce` 与 `RequestScoped`（无频道 `subscribers` 直发）不适用 `agent_routing`；若请求同时携带 `agent_routing` 返回 HTTP `400 invalid_request`。
  - CMD 频道若从 `12` 派生，保持既有剥离后缀检查源频道终态与 `SendBan` 规则，但不触发防循环计数。

### 3.2 频道级策略（`agent_group_policy`）

每个 `ChannelTypeAgentGroup = 12` 频道可配置一份有界策略（缺省值如下）：

| 字段 | 类型 | 默认值 | 合法范围 | 语义 |
| --- | --- | --- | --- | --- |
| `max_consecutive_agent_turns` | `uint16` | `16` | `1..64` | 无人类持久消息介入时，本频道及每个派生 Thread 各自允许的连续 Agent 写入轮次上限 |
| `max_hop_depth` | `uint16` | `16` | `1..64` | 单条消息允许的最大权威因果跳数（`effective_hop` 上限） |

约束：
- 非 `channel_type = 12` 的请求传入 `agent_group_policy` 时，一律返回 HTTP `400 invalid_request`。
- 策略更新通过 `POST /channel` 或 `POST /channel/info` 原子执行；省略 `agent_group_policy` 保留已有策略，不以默认值意外覆写。
- 降低 `max_consecutive_agent_turns` 或 `max_hop_depth` 立即对后续发送生效（已有运行中计数若已大于新上限，则下次 Agent 写入即触发软冻结）。

### 3.3 正交成员属性与预设角色别名

`ChannelTypeAgentGroup = 12` 的每个成员在频道所属 Hash Slot 内绑定三个正交属性：

| 属性 | 取值 | 默认值（纯 `subscribers`） | 控制的唯一内核语义 |
| --- | --- | --- | --- |
| `actor_kind` | `human` \| `agent` | `human` | 防循环计数规则（`human` 清零、`agent` 递增）、`wake_all` 权限、Thread 唤醒规则、会话目录投影规则 |
| `wake_mode` | `always` \| `targeted` | `always` | 在线投递与流式事件是否默认全量推送（`always`）或仅命中唤醒列表才推送（`targeted`） |
| `read_only` | `bool` | `false` | 为 `true` 时在权限阶段拒绝该成员向本频道及派生 Thread 发送应用消息 |

为降低调用门槛，HTTP 管理接口同时支持可选预设 `role` 别名映射：

| `role` 别名 | `actor_kind` | `wake_mode` | `read_only` | 典型场景 |
| --- | --- | --- | --- | --- |
| `human` | `human` | `always` | `false` | 协作群内普通人类参与者 |
| `coordinator` | `agent` | `always` | `false` | 主黑板常驻调度型 Agent（主频道全量感知，子 Thread 仅被点名唤醒） |
| `agent` | `agent` | `targeted` | `false` | 按需唤醒的执行型 Worker Agent |
| `observer` | `human` | `always` | `true` | 只读旁观 UI / 人工督导 |

校验与变更不变式：
1. 单个 `member_spec` 中，可仅传 `role`，也可仅传正交字段（省略字段取 `human / always / false` 默认值）；若同时传 `role` 与显式正交字段，**显式正交字段覆写 `role` 对应位**（例如 `{uid:"agent:audit", role:"agent", wake_mode:"always", read_only:true}` 表示只读全量旁听审计 Agent）。非法枚举值返回 HTTP `400`。
2. 重复添加已存在的成员 UID：
   - 若新 `actor_kind` 与已存 `actor_kind` **一致**：幂等保留原 `incarnation`，按新值更新 `wake_mode` 与 `read_only`；
   - 若新 `actor_kind` 与已存 `actor_kind` **不一致**：拒绝整批变更并返回 HTTP `409 Conflict`（`code: "actor_kind_immutable"`），要求业务方先移除成员再以新 `actor_kind` 重加。
3. 成员属性原地修改接口（见第 7.2 节）仅接受修改 `wake_mode` 与 `read_only`，同样禁止原地修改 `actor_kind`。

### 3.4 差异化会话目录投影

- **`actor_kind == human`**：加入/移除/重置/解散频道时，照常维护其 UID 侧 `TableIDUserChannelMembership` 投影行。人类客户端正常通过 `/conversation/list`、`/conversation/sync` 看到 `AgentGroup (12)` 会话、最新预览与未读角标。
- **`actor_kind == agent`**：**只写入频道自身 Hash Slot 的订阅与属性表，绝不写入 UID 侧 `TableIDUserChannelMembership` 投影**。
  - **收益**：单个热门 `agent_uid` 同时加入数十万个 `AgentGroup (12)` 工作区时，其 UID Hash Slot 零投影写入热点，不污染会话列表扫描上限。
  - **边界**：`agent` 成员依然拥有完整的频道历史读取（`/channel/messagesync`、`/channel/messagesyncbatch`）、消息编辑同步（`/channel/messageupdates`）、精确消息查找（`/messages`）、Thread 摘要（`/channel/thread/summaries`）与事件同步权限；只是不通过 `/conversation/list` 枚举自己所属的 `AgentGroup` 列表（活跃任务清单由业务控制面或唤醒事件驱动）。

### 3.5 发送权限判定顺序、系统身份与错误码

向 `ChannelTypeAgentGroup = 12`（或其派生 `Thread t1/12/...`）发送消息时，`internal/usecase/message` 按下列固定顺序执行权威判定：

1. **请求结构与有界校验**：频道 ID 合法性、payload 非空（非 MQTT）、`agent_routing` 字节与基数上限、`Thread` 禁止 `SyncOnce` 等；非法直接返回请求错误（HTTP `400` / `ReasonPayloadDecodeError` 或 `ReasonNotSupportHeader`）。
2. **发送者用户禁令（`User SendBan`）**：不受 `SystemUID`、`SystemDeviceID` 或插件豁免；命中返回 `ReasonSendBan`（25）。
3. **源频道不可逆解散（`Disband`）**：对 Thread 检查父频道 `12`；命中返回 `ReasonDisband`（24）。
4. **源频道发送禁令（`Channel SendBan`）**：对 Thread 检查父频道 `12`；不受系统身份豁免；命中返回 `ReasonSendBan`（25）。
5. **频道存在性与成员/黑白名单检查**：
   - `SystemUID` 与 `SystemDeviceID` 按既有契约豁免成员/只读/黑白名单检查，并享有 `wake_all = true` 权限；
   - 普通发送者必须满足：源频道存在（否则 `ReasonChannelNotExist`）、未 `Ban`（否则 `ReasonBan`）、在订阅者列表中（否则 `ReasonSubscriberNotExist`）、不在黑名单（否则 `ReasonInBlacklist`）、若启用白名单则在白名单内（否则 `ReasonNotInWhitelist`）；对 Thread 还须满足根消息存在且高于发送者可见性下限（沿用既有 Thread 校验）。
6. **`read_only` 检查**：若发送者在源频道 `12` 的成员属性满足 `read_only == true`，拒绝发送，返回 `ReasonNotAllowSend`（11）。
7. **`wake_all` 鉴权检查**：若请求携带 `agent_routing.wake_all == true`：
   - 仅允许 **受信任 HTTP API 调用** 或 **`actor_kind == human` 的客户端** 使用；
   - 若发送者经客户端网关（JSON-RPC）发送且 `actor_kind == agent`，拒绝发送，返回 `ReasonNotAllowSend`（11）。
8. **发送前 Hooks**：按既有顺序执行同步 `Send` 插件与 `webhook.before_send`。
9. **Slot Leader Writer O(1) 防死循环护栏**（见第 5 节）：
   - 位于 `runtime/channelappend` 的 256-Slot Leader 串行 Writer 内、Raft 持久追加之前执行；
   - 仅当发送者为 `actor_kind == agent`（非 `SystemUID`、非 `NoPersist`）时检查；超限拒绝追加并返回 **`ReasonAgentLoopLimitExceeded`**（规划为 wire `31`，在 `pkg/protocol/frame/common.go` 紧接 `ReasonSystemBusy = 30` 后分配）。
10. **Raft 持久追加与后续选择性投递**：通过全部检查后执行持久提交并进入第 4 节的选择性唤醒投递。

> [!NOTE]
> **关于客户端伪造 `actor_kind` 的防范**：成员的 `actor_kind`、`wake_mode`、`read_only` 完全来自频道 Hash Slot 权威存储，从不接受客户端在 `SEND` 帧中自报；客户端上报的 `hop_depth` 只能把服务端权威跳数往高推（`max`），绝不能拉低。

---

## 4. 选择性唤醒（Selective Wakeup）与流式终态交接

### 4.1 `agent_routing` 有界元数据契约

| 字段 | 类型 | 上限/约束 | 语义 |
| --- | --- | --- | --- |
| `wake_uids` | `[]string` | 最多 `64` 个去重非空 UID，单个 UID 遵循既定键长约束 | 显式请求唤醒的目标成员 UID 列表 |
| `wake_all` | `bool` | 默认 `false` | 是否唤醒频道内全部成员（含 `targeted` 成员），受第 3.5 节鉴权限制 |
| `trace_id` | `string` | 可选，≤ `128` 字节（UTF-8 无控制字符） | 跨多轮/多频道协作链路追踪标识 |
| `causation_msg_id` | `string` | 可选，规范正十进制 `uint64` 字符串 | 触发本消息的上游因果消息 ID |
| `hop_depth` | `uint16` | 请求可选（`0..64`）；**持久与输出值为服务端权威计算结果** | 权威因果跳数（`human` 写恒为 `0`，`agent` 写为 `effective_hop`） |

总编码体积硬上限：**`4,096` 字节（4 KiB）**，超限在入口直接拒绝（HTTP `400` / JSON-RPC invalid params），永不静默截断。

- 若向非 `12` 且非 `t1/12/...` 的频道发送 `agent_routing`，入口直接拒绝（HTTP `400` / JSON-RPC invalid params）。
- 若向 `12` 或 `t1/12/...` 发送消息但省略 `agent_routing`（包含旧版二进制 WKProto v6 客户端）：视为 `{wake_uids: [], wake_all: false, hop_depth: 0}`，由服务端按发送者属性计算并补齐权威 `hop_depth` 后正常处理。

### 4.2 普通（非流式）持久消息的投递裁剪规则

在 `internal/runtime/channelappend` 提交消息后，构造 `onlinedelivery.Plan` 时一次性读取本 `AgentGroup (12)` 的全部成员属性快照（因硬上限 ≤ `1,024`，单页完成）。

#### 场景 A：发送至主频道 `AgentGroup (12)`

对频道内每一位成员 `m`（除过滤规则外），是否纳入 `onlinedelivery.Plan` 遵循下列精确真值表：

| 成员属性 | `wake_all == true` | `m.UID ∈ wake_uids` | 未命中 `wake_uids` 且 `wake_all == false` |
| --- | --- | --- | --- |
| `human` + `always` | **投递** | **投递** | **投递** |
| `human` + `targeted` | **投递** | **投递** | **跳过** |
| `agent` + `always`（如 `coordinator`） | **投递** | **投递** | **投递** |
| `agent` + `targeted` | **投递** | **投递** | **跳过** |

边界过滤规则（严格顺序）：
1. **非成员静默过滤**：`wake_uids` 中不属于频道订阅者集合的 UID 一律静默忽略，绝不越权投递，也不因个别非成员 UID 拒绝整条消息。
2. **发送者自身处理**：
   - 若发送者为 `actor_kind == agent`：无论 `m.UID` 是否在 `wake_uids`、`wake_all` 或 `always` 中，**强制排除发送者自身**，彻底消除 Agent 自唤醒死循环；
   - 若发送者为 `actor_kind == human`：保留 WuKongIM 既有“人类发送者的其他在线设备同步接收自发消息”语义，但离线时不向发送者自己触发 `msg.offline`。
3. **离线通知（`msg.offline` Webhook）严格对齐 `Plan`**：
   - 仅当某成员被纳入上述 `onlinedelivery.Plan` 且在 `internal/runtime/delivery` 查得无活跃在线路由时，才纳入 `msg.offline` 批次；
   - 被跳过的休眠 `targeted` Agent **绝不产生 `msg.offline` 噪音**，使业务控制面能够把 `msg.offline` 精准当作 Serverless / 容器按需冷启动信号。
4. **`msg.notify` Webhook 与 `PersistAfter` 插件**：保持既有“每条已提交持久消息触发一次”的语义，供审计、索引与业务落库，不受选择性唤醒裁剪影响。

#### 场景 B：发送至派生 Thread `t1/12/<root_id>/<b64(parent_id)>`

Thread 沿用父频道 `12` 的成员属性快照，但对**可写 Agent 施加防刷屏隔离规则**：

| 成员属性 | `wake_all == true` | `m.UID ∈ wake_uids` | 未命中且 `wake_all == false` |
| --- | --- | --- | --- |
| `human` + `always`（含人类只读 `observer`） | **投递** | **投递** | **投递** |
| `agent` + `always` + `read_only == true`（只读审计 Agent） | **投递** | **投递** | **投递** |
| `agent` + `always` + `read_only == false`（如主控 `coordinator`） | **投递** | **投递** | **跳过** |
| 任意 `targeted` 成员 | **投递** | **投递** | **跳过** |

- 这样主频道常驻的 `coordinator` 不会被并行子任务 Thread 里的几十轮工具细节频繁吵醒，仅在子任务显式 `@coordinator`（放入 `wake_uids`）或汇报回主黑板时被唤醒；同时人类 UI 与只读审计器仍能实时旁观完整 Thread 进展。
- `NoPersist = 1` 的瞬态信号（如 `thinking / typing` 指示器）遵循同一投递裁剪规则，不写日志、不创建 Thread 运行时元数据、不触发 `msg.offline`、不影响防循环计数。

### 4.3 流式消息（`setting.stream = true`）分流与 `stream.finish` 动态交接

在 `AgentGroup (12)` 及其派生 Thread `t1/12/...` 中发送流式消息时，生命周期分为三个阶段：

#### 阶段 1：提交流式基础消息（`SEND` with `setting.stream = true`）
- 权限校验、防循环计数（`+1`）与持久追加照常执行，基础消息中若携带 `agent_routing.wake_uids` 会随消息持久落盘。
- **在线投递计划裁剪**：仅向满足“非 `targeted` 立即推送条件”的成员投递基础消息（即主频道内 `wake_mode == always` 成员；Thread 内 `human + always` 及 `read_only agent + always` 成员）。
- **所有 `targeted` 成员（以及 Thread 内的可写 `agent` 成员）在基础消息阶段一律跳过**——既不推送空壳基础消息，也不触发 `msg.offline`。

#### 阶段 2：追加流式增量事件（`POST /message/event`：`stream.open / stream.delta / stream.close / stream.snapshot / stream.error / stream.cancel`）
- `notifyStreamEvent`（见 `internal/usecase/message/event_delivery.go`）在读取父/源频道成员列表（≤ `1,024`）时，仅向阶段 1 的实时观察者集合（主频道 `always`；Thread 内 `human + always` 与 `read_only agent + always`）推送 `VisibilityPublic` 的实时 `CustomEvent`，彻底避免把几百帧 token 增量发给休眠 `targeted` Agent。

#### 阶段 3：流式终态提交（`POST /message/event`：`event_type == "stream.finish"`）
- 请求允许携带可选字段 `wake_uids: []string` 与 `wake_all: bool`（与基础消息的 `agent_routing` 执行相同权限校验与上限约束）。
- **合并计算最终唤醒集合 `effective_wake_uids`**：
  - 若流正常结束（非 `error / cancel`）：`effective_wake_uids = dedup(base.agent_routing.wake_uids ∪ finish.wake_uids)`（去重后上限 `64`；超限返回 HTTP `400`）；`effective_wake_all = base.wake_all || finish.wake_all`；
  - 若流因 `stream.error` 或 `stream.cancel` 异常终止后追加 `stream.finish`：**忽略基础消息预置的 `base.wake_uids` / `base.wake_all`**，仅当 `finish` 本次显式传入 `wake_uids`（例如唤醒 `coordinator` 接管失败恢复）时才唤醒对应成员；
  - 同样应用“非成员静默过滤”与“排除 `agent` 发送者自身”。
- **持久化最终唤醒信息**：将合并后的最终 `wake_uids` / `wake_all` 持久化在 `finish` 轨道投影状态中，便于 `/channel/messagesync`（`event_summary_mode: "full"`）与审计完整可见。
- **终态投递与幂等保护**：
  - 仅在本次提交**实际发生状态跃迁（首次将 `EventKeyFinish` 置为完结）**且 `result.State.LastEventID == event.EventID` 时执行一次终态唤醒（即使两个并发请求携带相同 `event_id` 竞态到达，也只唤醒一次）：
    1. 向阶段 1 的实时观察者集合推送 `stream.finish` `CustomEvent`；
    2. 对本阶段新唤醒的目标成员：在线者推送单帧完整 `stream.finish` `CustomEvent`（含基础消息元信息、`client_msg_no`、`message_seq`、终态 `finish` 快照载荷与最终 `agent_routing`）；仅对 Presence 权威返回空路由（而非查询失败）的离线成员精准发出一次 `msg.offline` Webhook 批次。
  - 已完结的流收到重复或迟到事件重试时，严格保持幂等返回，**绝不二次唤醒下游 Agent**。

---

## 5. 内核级 O(1) 防死循环护栏（Chain Guard）与告警

### 5.1 权威计数模型与 O(1) 内存状态

在 `internal/runtime/channelappend` 中，每个活跃的 `AgentGroup (12)` 频道和每个活跃的派生 `Thread (t1/12/...)` 在其所属 256-Slot Leader 的单频道 Writer 内，各自维护一个约 48 字节的 `agentLoopGuard` 结构：

```go
type agentLoopGuard struct {
	initialized           bool
	consecutiveAgentTurns uint16
	lastHumanSeq          uint64
	lastAlertUnixSec      int64
}
```

每条进入 Writer 的消息按以下确定性规则更新（按频道/Thread 严格串行，零锁竞争、热路径零磁盘读）：

| 发送者 / 消息类型 | 校验逻辑 | 计数变更 | 落盘权威 `hop_depth` |
| --- | --- | --- | --- |
| `NoPersist = 1` 瞬态消息 | 不拦截 | 不变 | 不适用（不落盘） |
| `SystemUID` / `SystemDeviceID` 持久消息 | 不拦截 | 不变（中性，防止后台系统通知意外清零掩盖死循环） | `0`（或透传调用方值） |
| `actor_kind == human` 持久消息 | 永不因防循环被拦截 | **`consecutiveAgentTurns = 0`**，更新 `lastHumanSeq = message_seq` | `0` |
| `actor_kind == agent` 普通持久消息或流式基础消息 | 计算 `nextTurn = consecutiveAgentTurns + 1`、`effectiveHop = max(nextTurn, callerHopDepth)`；校验 `nextTurn <= policy.MaxConsecutiveAgentTurns` 且 `effectiveHop <= policy.MaxHopDepth` | 通过则 **`consecutiveAgentTurns = nextTurn`**；超限则**拒绝追加**，计数保持不变 | `effectiveHop` |
| 流式增量 `POST /message/event`（`open/delta/finish`） | 不重复计数（已在基础消息计过 `+1`） | 不变 | 不适用 |

> [!TIP]
> **为何取 `max(nextTurn, callerHopDepth)`？**
> - 在单频道/单 Thread 内：即使故障 Agent 漏传 `hop_depth` 或故意传 `0`，仍受 `nextTurn` 强制兜底，**无法绕过**；
> - 跨频道接力（如主黑板 → Thread A → 主黑板 → Thread B）：规范 SDK 沿链路透传 `hop_depth + 1`，在 `max_hop_depth` 边界也能被提前截断。

### 5.2 无副作用软冻结与恢复

- 触达上限时，Writer 在调用 Raft 持久提交之前直接拒绝该条目，返回 `ReasonAgentLoopLimitExceeded`（不落盘、不消费 `message_seq`、**不修改持久化 `Channel SendBan`**）。
- 因为 `consecutiveAgentTurns` 停留在上限值，该频道（或该 Thread）后续所有 `agent` 写入都会持续被拒绝，实现**零跨 Slot 副作用的软冻结**，且不会误伤父频道上其他健康的并行子 Thread。
- **自动解冻**：频道内任意 `actor_kind == human` 成员发出一条持久消息（例如“停下争论，按方案 B 执行并 `@agent:coder`”），Writer 提交成功后自动将 `consecutiveAgentTurns` 清零，协作立即恢复。
- **全局硬冻结**：若运维或业务侧需要同时禁止人类发言或一次性冻结父频道及所有子 Thread，直接调用现有的 `POST /channel/send_ban` 或 `POST /user/send_ban`（见 [user-channel-send-ban.md](./user-channel-send-ban.md)）。

### 5.3 冷激活与 Slot Leader 切换重建

当一个 `AgentGroup (12)` 或派生 `Thread (t1/12/...)` 的 Writer 在冷启动或 256-Slot Leader 迁移后首次接到 `agent` 写入且 `!guard.initialized` 时：

1. Writer 从本机已提交消息存储（当前 256-Slot Leader）倒序扫描本频道/Thread 最近最多 **`policy.MaxConsecutiveAgentTurns`（≤ 64）条** 普通持久消息（跳过 `NoPersist` / `SyncOnce`）。
2. 同时查对本频道成员属性快照（≤ 1,024 成员）：
   - 从最新一条向旧扫描：遇 `actor_kind == agent`（且非 `SystemUID`）则计数 `+1`；
   - 遇首条 `actor_kind == human` 立即停止并记录 `lastHumanSeq`；
   - 遇 `SystemUID` 跳过不计数也不停止；
   - 若某历史消息发送者已被移除出频道：默认按其持久化 `agent_routing.hop_depth > 0` 判定为 `agent`（无 `agent_routing` 或 `hop_depth == 0` 视作 `human` 终止回扫）。
3. 置 `guard.initialized = true` 后继续正常判定。整个重建过程严格有界（最多读 64 条连续尾部记录），无额外 Raft 状态或磁盘表。

### 5.4 限频告警 Webhook（`agent.loop_limit`）

为避免死循环 Agent 在被拒绝后以 1,000 req/s 疯狂重试把 Webhook 打爆，软冻结触发告警采用**每频道/Thread 有界冷却窗口（默认 10 秒）**：

- **事件名**：`agent.loop_limit`（**opt-in**，须在 `webhook.focus_events` 中显式配置后才会发送，遵循既有 `user.session.status` 的无侵入约定，不破坏存量 Webhook 消费者）。
- **冷却控制**：仅当 `nowUnixSec - guard.lastAlertUnixSec >= 10` 时异步入队现有 `internal/runtime/webhook` 有界队列（队列满则丢弃并计入指标，绝不阻塞主发送路径）。
- **载荷格式（JSON）**：
```json
{
  "event": "agent.loop_limit",
  "channel_id": "t1/12/987654321/bWlzc2lvbi00Mg",
  "channel_type": 13,
  "parent_channel_id": "mission-42",
  "parent_channel_type": 12,
  "from_uid": "agent:ops",
  "consecutive_agent_turns": 16,
  "effective_hop": 17,
  "max_consecutive_agent_turns": 16,
  "max_hop_depth": 16,
  "trace_id": "tr_01J9X...",
  "occurred_at_ms": 1796800000000
}
```

---

## 6. 存储、Slot FSM、持久化格式与升级/回滚边界

### 6.1 Hash-Slot 元数据表设计（`pkg/db/meta`）

为保证既有 `TableIDChannel (2)` 与 `TableIDSubscriber (5)` 的持久化行格式 **100% 零改动**，在 `pkg/db/meta` 中新增两张注册到 `metaTableRegistry` 的频道共置表（由实现时紧接现有 `TableIDDeviceCredential = 29` 依次分配永久 ID，例如 `30`、`31`）：

#### 表 1：`agent_group_policy`（规划 `TableIDAgentGroupPolicy`）
- **所属 Hash Slot**：与 `(channel_id, channel_type=12)` 的 `TableIDChannel` 完全一致。
- **主键**：`(channel_id: KeyString, channel_type: KeyInt64Ordered)`（校验 `channel_type == 12`）。
- **列/值**：定长版本化编码（`version: uint8 = 1`、`max_consecutive_agent_turns: uint16`、`max_hop_depth: uint16`、`policy_version: uint64`、`updated_at: int64`）。
- **生命周期**：随 `Channel` 删除原子清理；纳入 `metaTableRegistry` 快照、备份/恢复与离线导入导出。

#### 表 2：`agent_group_member`（规划 `TableIDAgentGroupMember`）
- **所属 Hash Slot**：与 `(channel_id, channel_type=12)` 的 `TableIDSubscriber` 完全一致。
- **主键**：`(channel_id: KeyString, channel_type: KeyInt64Ordered, uid: KeyString)`。
- **列/值**：极简定长版本化编码（`version: uint8 = 1`、`attr_flags: uint8`、`attr_version: uint64`、`updated_at: int64`），其中 `attr_flags` 位分布：
  - bit 0：`actor_kind`（`0 = human`, `1 = agent`）
  - bit 1：`wake_mode`（`0 = always`, `1 = targeted`）
  - bit 2：`read_only`（`0 = false`, `1 = true`）
  - bits 3..7：保留必须为 `0`（解码遇非零保留位 fail-closed）。
- **原子不变式**：
  - `channel_type = 12` 的任何成员增/删/清空/重置/原地属性更新/删除频道操作，必须在**同一个 Slot FSM 批次**内原子更新 `TableIDChannel.SubscriberCount / SubscriberMutationVersion`、`TableIDSubscriber`（保留 `incarnation` 机制）与 `TableIDAgentGroupMember`（其中原地属性更新实际发生变化时同步递增 `SubscriberMutationVersion`，保证 `channelappend` 快照缓存即时失效）；
  - 单页扫描 `TableIDAgentGroupMember` 前缀 `(channel_id, 12)` 即可一次性获得按 UID 排序的完整成员列表及全部正交属性（≤ `1,024` 行），`channelappend` 构造选择性唤醒计划时无需 join 两张表；
  - 任何成员写入批次在 apply 前强制校验变更后成员总数 `<= 1,024`，超限回滚整批并返回类型化错误。

### 6.2 `agent_routing` 消息级持久化（`pkg/protocol/publication` + `pkg/db/message`）

- 复用 `pkg/db/message` 既有可选槽位 `PublicationMetadata []byte`（已纳入 Raft 复制、字节上限、消息截断、备份快照与 `wkcli` 离线校验）。
- 在 `pkg/protocol/publication` 中新增源类型 `SourceAgentGroup Source = 3`（或独立的版本化头标识），采用严格有界二进制编解码：
  - `version = 1`、`source = SourceAgentGroup (3)`、`flags (wake_all)`、`hop_depth (uint16)`、`causation_msg_id (uint64)`、`trace_id (len+bytes)`、`wake_uids (count + []string)`；
  - 解码严格校验总长 `<= 4,096` 字节、`len(wake_uids) <= 64`、UTF-8 合法性、无尾随冗余字节，不合法一律 fail-closed；
  - 幂等重试指纹与内容比对（`compat.go`）自动覆盖 `PublicationMetadata`，确保同一 `ClientMsgNo` 重试不会悄悄篡改路由目标。
- 流式消息在 `stream.finish` 动态补充的 `wake_uids` / `wake_all`，作为扩展结构化字段持久化在 `TableIDMessageEventState` 的 `EventKeyFinish` 投影记录中（受相同 `<= 4 KiB` 与 `<= 64` 上限约束）。

### 6.3 持久化格式、滚动升级与回滚边界（对齐 `AGENTS.md`）

1. **存量频道零影响**：`Person (1)`、`Group (2)`、`Agent (11)`、挂在 `1/2` 下的 `Thread (13)` 及所有存量数据不产生任何新表记录或新 `PublicationMetadata` 字节，**无需存量数据迁移，支持零停机滚动升级**。
2. **多节点滚动升级约束**：
   - 在多节点集群中，必须先将**全部节点**滚动升级至支持 `AgentGroup (12)` 编解码的新版本二进制并确认集群就绪，**再向业务开放 `channel_type = 12` 创建与发送流量**；
   - 避免新 Leader 写入 `TableIDAgentGroupPolicy` / `TableIDAgentGroupMember` / `SourceAgentGroup` 后复制到尚未升级的旧 Follower 导致 apply 失败。
3. **回滚约束与备份要求**：
   - **升级前须执行一次完整的在线校验备份**（`backup`）；
   - 一旦集群持久化写入了 `channel_type = 12` 数据，**不支持在未清除 `12` 数据或未恢复升级前全量冷备的情况下直接回滚到旧版本二进制**（旧版解码器将拒绝未知表 ID 与未知 `SourceAgentGroup` 元数据）；
   - **实现决策说明（`pkg/dataformat`）**：由于 `DATA-FORMAT.json` 是不可变目录格式契约（`pkg/dataformat.CurrentVersion` 仅在需停机数据迁移的目录格式变更时递增且禁止未知字段），本特性保持 `pkg/dataformat.CurrentVersion = 2` 以保障存量集群零迁移滚动升级；旧版本二进制对未知表 ID（`30`/`31`）与未知 `SourceAgentGroup = 3` 元数据已在存储/协议解码边界 fail-closed，并同步覆盖快照、备份/恢复与 `wkcli db inspect/export/import`。

---

## 7. 协议与 API 契约

### 7.1 `POST /channel`、`POST /channel/info`、`POST /channel/subscriber_add`

保持既有路径与旧字段 100% 兼容，新增可选字段（仅 `channel_type = 12` 允许携带）：

```json
POST /channel
{
  "channel_id": "mission-42",
  "channel_type": 12,
  "reset": 1,
  "agent_group_policy": {
    "max_consecutive_agent_turns": 16,
    "max_hop_depth": 16
  },
  "member_specs": [
    { "uid": "alice", "role": "human" },
    { "uid": "agent:coord", "role": "coordinator" },
    { "uid": "agent:ops", "role": "agent" },
    { "uid": "agent:audit", "actor_kind": "agent", "wake_mode": "always", "read_only": true }
  ]
}
```

校验规则：
- 若同时传入 `subscribers` 与 `member_specs` 且存在相同 UID，返回 HTTP `400 invalid_request`（避免语义歧义）；
- 仅传 `subscribers: ["alice"]` 到 `channel_type = 12` 时，默认按 `{actor_kind: "human", wake_mode: "always", read_only: false}` 处理；
- 成员总数超过 `1,024` 返回 HTTP `422` (`member_limit_exceeded`)；
- 对已存在成员传入不同 `actor_kind` 返回 HTTP `409` (`actor_kind_immutable`)；
- 传入 `large = 1` 或非法策略区间返回 HTTP `400` (`invalid_request`)。

### 7.2 成员属性原地更新与查询接口

为避免修改单个成员的静默/只读状态时重传整份成员列表，新增窄接口：

| 接口 | 用途与契约 |
| --- | --- |
| `POST /channel/member_attributes` | 仅限 `channel_type = 12`。请求 `{channel_id, channel_type: 12, updates: [{uid, wake_mode?, read_only?}]}`（单批上限 `200`）。原地原子更新已存在成员的 `wake_mode` 与/或 `read_only`；禁止传入 `actor_kind`（若传入且与原值不同返回 `409 actor_kind_immutable`，或直接拒绝未知/禁止字段返回 `400`）；目标成员不存在返回 `404 member_not_found`。 |
| `GET /channel/members`（或 `POST /channel/members/list`） | 仅限受信任后端查询 `channel_type = 12` 的频道策略与成员属性分页列表（按 UID 游标分页，每页上限 `256`），返回 `uid / actor_kind / wake_mode / read_only / attr_version`。 |

### 7.3 `POST /message/send` 与 JSON-RPC `send` / `RECV`

#### HTTP `POST /message/send` 新增可选字段
```json
{
  "from_uid": "alice",
  "channel_id": "mission-42",
  "channel_type": 12,
  "thread_root_message_id": "987654321",
  "client_msg_no": "msg-01",
  "payload": "eyJ0eXBlIjoxLCJjb250ZW50IjoiQGFnZW50Om9wcyDmn6Xmn6Xmn6Xmn6UifQ==",
  "agent_routing": {
    "wake_uids": ["agent:ops"],
    "wake_all": false,
    "trace_id": "tr_01J9X...",
    "causation_msg_id": "987654320",
    "hop_depth": 0
  }
}
```
- `thread_root_message_id` 语法糖现合法支持 `channel_type ∈ {1, 2, 12}`。
- 响应沿用既有 `sendMessageResponse`；当触发防死循环拒绝时返回 `reason: 31`（`ReasonAgentLoopLimitExceeded`）。

#### JSON-RPC `send` 与 `RECV`（EasySDK / `wsmux`）
- `SendParams` 新增可选 `agentRouting` / `agent_routing`（沿用既有 camelCase + snake_case 双解包约定）。
- 下行 `RECV` 通知对携带 `SourceAgentGroup` 元数据的消息附带 `agentRouting`（含服务端权威 `hopDepth`、`wakeUids`、`wakeAll`、`traceId`、`causationMsgId`）；普通频道省略该字段，保持既有客户端 100% 兼容。

### 7.4 `POST /message/event`（`stream.finish` 动态交接）与同步接口

#### `POST /message/event` 新增可选字段（仅 `event_type == "stream.finish"` 且目标为 `12` 或 `t1/12/...` 合法）
```json
{
  "channel_id": "mission-42",
  "channel_type": 12,
  "from_uid": "agent:ops",
  "client_msg_no": "reply-42",
  "event_id": "evt-finish-42",
  "event_key": "finish",
  "event_type": "stream.finish",
  "visibility": "public",
  "payload": { "snapshot": { "kind": "text", "text": "已定位慢 SQL，交由 DBA 处理。" } },
  "wake_uids": ["agent:dba"],
  "wake_all": false
}
```
- 非 `stream.finish` 事件或非 `12 / t1/12` 频道传入 `wake_uids` / `wake_all` 时返回 HTTP `400`。

#### `/channel/messagesync`、`/channel/messagesyncbatch`、`/messages`
- 返回的 `AgentGroup (12)` / `t1/12/...` 持久消息条目中透出可选 `agent_routing` 对象（含服务端权威 `hop_depth`）；若为已完结流式消息且请求了 `event_summary_mode: "full"`，在消息事件摘要元信息（`event_meta`）中通过专用可选字段 `finish_wake_uids` / `finish_wake_all` 透出合并后的最终唤醒目标，保持既有非 finish 轨道数 `event_count` 语义不变。

### 7.5 二进制 WKProto v6 兼容行为

- 不修改 `SendPacket` / `RecvPacket` 二进制线缆帧结构，不递增 `LatestVersion`。
- 旧 WKProto v6 客户端允许向 `ChannelTypeAgentGroup = 12` 与 `t1/12/...` 发送消息（视为无 `agent_routing`），并接收所有面向自己的投递消息（忽略 `agent_routing` 扩展属性），确保已有原生 App 客户端零升级即可作为人类成员参与协作群。

---

## 8. 架构分层落点、可观测性与文档联动

### 8.1 仓库分层落点（严格维持 `access -> usecase/runtime`、`usecase -> runtime/pkg`）

| 层次 / 包 | 具体改动职责 |
| --- | --- |
| `pkg/protocol/frame` | 启用 `ChannelTypeAgentGroup = 12` 语义说明；新增 `ReasonAgentLoopLimitExceeded` 与 `String()` 映射 |
| `pkg/protocol/channelid` | `EncodeThreadChannel` / `DecodeThreadChannel` 允许 `ParentChannelType = 12` |
| `pkg/protocol/publication` | 新增 `SourceAgentGroup` 有界编解码与契约测试（≤ `4 KiB`、≤ `64` UID） |
| `pkg/protocol/jsonrpc` | `SendParams` 与 `RecvMessage` 透传可选 `agentRouting` / `agent_routing` |
| `pkg/db/meta` + `pkg/slot` | 注册 `agent_group_policy` 与 `agent_group_member` 两张同 Slot 表；实现原子成员/属性批次（含 1,024 硬上限与 `actor_kind` 不可原地变更校验）；接入快照、备份/恢复与 `wkcli` |
| `internal/usecase/channel` | `12` 策略与 `member_specs` / 别名校验、禁止 `large = 1`、按 `actor_kind` 差异化 `user_channel_membership` 投影、属性原地更新与查询用例 |
| `internal/usecase/message` | `12` 与 `t1/12/...` 权限链（含 `read_only`、`wake_all` 鉴权）、`Thread` 摘要支持 `12`、`stream.finish` 动态 `wake_uids` 合并与分流事件通知、`messagesync` 透出 `agent_routing` |
| `internal/runtime/channelappend` | Writer 级 O(1) `agentLoopGuard` + 冷启/切主 ≤64 条回扫重建、单页选择性唤醒 `onlinedelivery.Plan` 裁剪、流式基础消息跳过 `targeted`、限频触发 `agent.loop_limit` 观测/回调 |
| `internal/runtime/webhook` | 注册 opt-in `agent.loop_limit` 事件映射与签名投递 |
| `internal/access/api` + `internal/access/gateway` | `/channel*` 与 `/channel/member_attributes` 入口适配、`/message/send` 与 `/message/event` 字段透传、JSON-RPC 网关映射、错误码映射 |
| `internal/app` | 依赖接线（含 `agent.loop_limit` Webhook 回调与指标注册）及跨层接线测试 |

### 8.2 低基数可观测性指标（`pkg/metrics`）

严禁将 `channel_id`、`uid`、`trace_id` 等高基数标识写入 label：

- `wukongim_agent_group_delivery_recipients_total{scope="group|thread", outcome="delivered|skipped_targeted|skipped_self_agent|skipped_non_member"}`
- `wukongim_agent_group_loop_rejections_total{scope="group|thread", reason="consecutive_turns|hop_depth"}`
- `wukongim_agent_group_loop_guard_rebuilds_total{result="ok|error"}`
- `wukongim_agent_group_stream_finish_wakeups_total{outcome="online|offline|skipped_error_cancel"}`

### 8.3 配套文档与配置联动

正式实施合并前，必须同步更新：
- 对应改动包的 `FLOW.md`（并运行 `go run ./cmd/wkcicheck flow-doc-contracts`）；
- `wukongim.toml.example`（补充 `webhook.focus_events` 对 `agent.loop_limit` 的英文注释）；
- 根 `CHANGELOG.md`（`Unreleased` 下的用户/运维可见变更条目）与 `CONTEXT.md`（沉淀 `AgentGroup` / `Selective Wakeup` / `Chain Guard` 领域词汇）。

---

## 9. 故障矩阵与黑盒 E2E 验收标准

遵循 `AGENTS.md` 与 `test/e2e/AGENTS.md`，验收必须以真实进程黑盒 E2E 为核心，覆盖**单节点集群与三节点集群（均固定 256 Hash Slots）**，并产出可复现的结构化报告产物（JSON 报告 + 关键日志摘要）：

| 编号 | 验收场景 | 核心断言 |
| --- | --- | --- |
| **E1** | 创建与 1,024 成员上限 | `channel_type=12` 拒绝 `large=1`；第 1,024 名成功、第 1,025 名返回 `422 member_limit_exceeded` 且原子回滚不残留脏成员 |
| **E2** | 正交属性、`read_only` 与 `actor_kind` 不可变 | `observer / read_only=true` 发消息返回 `ReasonNotAllowSend`；原地改 `wake_mode` / `read_only` 生效；原地改 `actor_kind` 返回 `409 actor_kind_immutable`，移除后重加成功 |
| **E3** | 差异化会话目录投影 | 同一 `AgentGroup (12)` 中，`human` 调用 `/conversation/list` 可见且未读数准确；`agent` 调用 `/conversation/list` 不可见，但 `/channel/messagesync` 历史读取完整 |
| **E4** | 选择性唤醒与边界过滤 | 1 人类 + 1 Coordinator + 5 `targeted` Agent 同群：仅点名 `agent-1` 时，`human/coord/agent-1` 实时收到 `RECV`，其余 4 个 `targeted` Agent 零帧送达；非成员静默忽略；`agent-1` 点名自己不会自唤醒；`agent` 经 JSON-RPC 传 `wake_all=true` 被拒绝、`human` 传 `wake_all=true` 全员唤醒 |
| **E5** | 精准定向离线 Webhook | `agent-1`（被点名）与 `agent-2`（未被点名）同时离线：`msg.offline` 仅包含 `agent-1`，不包含 `agent-2`；`agent-1` 重连后经 `/channel/messagesync` 拿到完整历史及持久化的 `agent_routing` |
| **E6** | 流式消息分流与 `stream.finish` 动态交接 | `agent-1` 发送 `setting.stream=true` 基础消息并推 20 个 `stream.delta`：仅 `always` 成员实时收流，`targeted` 成员零帧；`stream.finish` 动态传入 `wake_uids: ["agent-2"]` 后，`agent-2` 一次性收到终态唤醒（离线则此时触发 `msg.offline`），重复提交同一 `event_id` 不二次唤醒 |
| **E7** | 流式取消/失败终态保护 | 基础消息预置 `wake_uids: ["agent-2"]`，中途 `stream.cancel` + `stream.finish`（不显式带 `wake_uids`）：`agent-2` 不被误唤醒；若 `stream.finish` 显式带 `wake_uids: ["agent:coord"]`，则仅唤醒 `agent:coord` |
| **E8** | 挂载 `Thread (13)` 隔离与不吵醒主控 | `t1/12/...` 内消息：人类与只读 `observer (always)` 实时收到，父频道 `coordinator (agent+always+writable)` **不被唤醒**；显式 `wake_uids: ["agent:coord"]` 时立即唤醒；`/channel/thread/summaries` 返回准确统计 |
| **E9** | 防死循环软冻结与人类发言解冻 | 设 `max_consecutive_agent_turns=4`：Agent 连续发 4 条成功（权威 `hop_depth` 为 `1..4`），第 5 条及后续写入全部返回 `ReasonAgentLoopLimitExceeded` 且限频发出 `agent.loop_limit` Webhook（10s 内仅 1 次）；期间 `human` 正常发送 1 条消息后，Agent 立刻恢复写入且计数从 `1` 重新累计 |
| **E10** | 并行 Thread 计数独立与父 `SendBan` 继承 | Thread A 触发软冻结后，兄弟 Thread B 与主频道 `12` 仍可正常写入；对父频道 `12` 施加 `Channel SendBan` 后，主频道及所有 Thread 均返回 `ReasonSendBan` |
| **E11** | 三节点 256-Slot Leader 切换计数重建 | 连续写入 3 条 Agent 消息后强制触发该频道（及 Thread）Slot Leader 迁移到另一节点，新 Leader 上第 4 条成功、第 5 条（上限 4）准确拦截，证明 ≤64 条回扫重建无漂移 |
| **E12** | 在线备份与恢复验证 | 含 `AgentGroup (12)` 策略、成员正交属性、`agent_routing` 持久消息与 `t1/12/...` Thread 的三节点集群执行完整 `backup` + 恢复到新集群，所有策略、成员属性、`agent_routing` 与防循环护栏行为完全一致 |
