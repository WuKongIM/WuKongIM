# WuKongIM v3 Documentation Navigation

> Generated from `lib/navigation.ts`. Run `bun run navigation:write` after changing the registry.

The Chinese and English sites share this information architecture. Replace `{lang}` with `zh` or `en`. Publication is controlled per route: published pages have complete bilingual MDX; planned pages stay visible in navigation but remain outside public indexes.

## 指南 / Guides

Route: `/{lang}/guide`

从认识 WuKongIM 到完成第一个业务集成。 / Learn WuKongIM and complete your first product integration.

- **产品概览 / Product Overview** `/{lang}/guide/product-overview` — 判断 WuKongIM 是什么、是否适合你的产品，以及下一步如何验证。 / Decide what WuKongIM is, whether it fits your product, and how to validate it.
  - **核心能力 / Core Capabilities** `/{lang}/guide/product-overview/capabilities` — 从产品结果理解实时接入、可靠消息、多设备、集群和运维能力。 / Explains real-time access, reliable messaging, multi-device, cluster, and operations outcomes.
  - **适用场景 / Use Cases** `/{lang}/guide/product-overview/use-cases` — 判断聊天、通知、客服及扩展场景如何使用 WuKongIM。 / Maps chat, notifications, customer service, and extended scenarios to WuKongIM.
  - **技术选型对比 / Technology Comparison** `/{lang}/guide/product-overview/comparison` — 对比裸 SSE / WebSocket、Socket.IO、Centrifugo、Supabase Realtime 与多组件 IM 栈的工程边界。 / Compares WuKongIM with raw SSE/WebSocket, Socket.IO, Centrifugo, Supabase Realtime, and multi-service IM stacks.
  - **对比 OpenIM 与多服务 IM / vs OpenIM & Multi-Service IM** `/{lang}/guide/product-overview/vs-openim` — 对比单二进制零外部中间件引擎与 MongoDB + Redis + Kafka 微服务 IM 套件的运维账单、账号解耦与 AI 能力。 / Compares WuKongIM single-binary Pebble + Multi-Raft with OpenIM and MongoDB/Redis/Kafka microservice IM suites.
  - **对比 Centrifugo 与 Socket.IO / vs Centrifugo & Socket.IO** `/{lang}/guide/product-overview/vs-centrifugo` — 对比内置频道持久化日志、会话未读与双模信令引擎与瞬态 Pub/Sub 网关的适用边界。 / Compares built-in durable channel logs, conversation unread state, and dual-mode signaling with ephemeral pub/sub gateways.
  - **持久化 AI 流式 vs 裸 SSE / Durable AI Streaming vs SSE** `/{lang}/guide/product-overview/durable-ai-streaming` — 解决大模型流式回复在刷新页面、手机切后台、多端同步、工具审批与多 Agent 死循环下的生产瓶颈。 / Solves interrupted LLM streams on refresh and mobile backgrounding, multi-device sync, HITL approvals, and multi-agent reply loops.
- **快速开始 / Quick Start** `/{lang}/guide/quick-start` — 用 Docker 启动单节点集群，通过 Demo 验证消息，再选择 SDK。 / Start a single-node cluster with Docker, exchange messages in the Demo, then choose an SDK.
  - **环境准备 / Prerequisites** `/{lang}/guide/quick-start/prerequisites` — 准备 Docker、浏览器与本机端口；Linux 安装作为可选路径。 / Prepare Docker, a browser, and local ports, with Linux installation as an alternative.
  - **Linux 安装（可选） / Linux Installation (Optional)** `/{lang}/guide/quick-start/single-node-cluster` — 安装软件包并通过 systemd 启动单节点集群。 / Installs the package and starts a single-node cluster with systemd.
  - **发送第一条消息 / Send the First Message** `/{lang}/guide/quick-start/first-message` — 创建测试身份并完成一次最小消息收发。 / Creates test identities and completes a minimal message exchange.
  - **体验 15 大 Demo / Try All 15 Live Demos** `/{lang}/guide/quick-start/chat-demo` — 在线或一键启动全部 15 个交互式场景，覆盖聊天、AI、协同、风控、信令与诊断。 / Explore all 15 live interactive scenarios online or locally with node demo/start.mjs.
  - **下一步 / Next Steps** `/{lang}/guide/quick-start/next-steps` — 按接入、部署、运维和参考需求引导后续阅读。 / Routes readers to integration, deployment, operations, and reference material.
- **核心概念 / Core Concepts** `/{lang}/guide/core-concepts` — 用消息、频道、用户、设备和会话理解 WuKongIM 如何组织即时通信。 / Explains how WuKongIM organizes communication through messages, channels, users, devices, and conversations.
  - **消息 / Message** `/{lang}/guide/core-concepts/messages` — 消息是什么、如何找到接收范围，以及发送成功、送达和已读的区别。 / Explains what a message is, how it finds recipients, and why sent, delivered, and read are different outcomes.
  - **频道 / Channel** `/{lang}/guide/core-concepts/channels` — 频道如何表示单聊、群聊等消息目标，并组织参与者和消息历史。 / Explains how a Channel represents direct and group targets and organizes participants and message history.
  - **用户 / User** `/{lang}/guide/core-concepts/users` — 用户如何通过稳定 UID 接入，以及 WuKongIM 与业务账号系统的职责边界。 / Explains how a stable UID enters WuKongIM and what remains the responsibility of the product account system.
  - **设备 / Device** `/{lang}/guide/core-concepts/devices` — 设备、连接与多端在线的区别，以及哪些状态会跨设备共享。 / Separates devices from connections and explains multi-endpoint presence and shared state.
  - **会话 / Conversation** `/{lang}/guide/core-concepts/conversations` — 会话如何把频道呈现为聊天列表，并管理未读和个人可见状态。 / Explains how a Conversation presents a Channel in a chat list with unread and personal visibility state.
- **集成指南 / Integration** `/{lang}/guide/integration` — 从业务系统视角完成 WuKongIM 接入。 / Integrates WuKongIM from the perspective of an existing product system.
  - **集成架构 / Integration Architecture** `/{lang}/guide/integration/architecture` — 说明业务服务、WuKongIM 服务端和客户端 SDK 的职责与数据流。 / Defines responsibilities and data flow across the business service, WuKongIM server, and client SDK.
  - **身份认证 / Authentication** `/{lang}/guide/integration/authentication` — 说明身份、Token、设备标识、连接鉴权和撤销策略。 / Covers identities, tokens, device identifiers, connection authentication, and revocation.
  - **消息收发 / Messaging** `/{lang}/guide/integration/messaging` — 串联连接、发送、接收、确认、重连和离线补偿。 / Connects sending, receiving, acknowledgements, reconnects, and offline recovery.
  - **Webhook / Webhooks** `/{lang}/guide/integration/webhooks` — 介绍事件回调、签名、重试、幂等和失败处理。 / Introduces event callbacks, signatures, retries, idempotency, and failure handling.
  - **插件扩展 / Plugin Extensions** `/{lang}/guide/integration/plugins` — 说明插件的适用问题、生命周期和安全边界。 / Explains suitable plugin use cases, lifecycle, and security boundaries.
  - **AI 编程接入指南 / Build with AI Coding Agents** `/{lang}/guide/integration/ai-agents` — 为 AI 编程代理配置零依赖单节点集群沙盒、官方 Skill、OpenAPI 契约与 v3 防幻觉规则。 / Configure zero-config single-node cluster sandboxes, the official Skill, OpenAPI contracts, and v3 guardrails for AI coding agents.
  - **上线检查 / Release Checks** `/{lang}/guide/integration/acceptance` — 发布前检查身份、连接、消息、离线恢复、安全、容量和回滚。 / Checks identity, connection, messaging, offline recovery, security, capacity, and rollback before release.
- **场景教程 / Tutorials** `/{lang}/guide/tutorials` — 提供面向典型业务场景的端到端方案。 / Provides end-to-end solutions for representative product scenarios.
  - **单聊 / Direct Chat** `/{lang}/guide/tutorials/direct-chat` — 实现用户、单聊频道、消息、未读数和多设备同步。 / Implements users, direct channels, messages, unread counts, and multi-device sync.
  - **群聊与超大群 / Groups & Large Groups** `/{lang}/guide/tutorials/large-groups` — 实现群成员维护和群消息，并说明十万级成员约束。 / Implements group membership and messaging with constraints for 100,000-member groups.
  - **消息推送 / Message Push** `/{lang}/guide/tutorials/push` — 实现通知、系统消息、离线设备处理和失败恢复。 / Implements notifications, system messages, offline-device handling, and recovery.
  - **AI 与 IoT 通信 / AI & IoT Communication** `/{lang}/guide/tutorials/ai-and-iot` — 展示流式 AI 回复、设备上报和服务端指令。 / Demonstrates streaming AI replies, device telemetry, and server commands.
  - **多 Agent 协作 / Multi-Agent Groups** `/{lang}/guide/tutorials/agent-groups` — 使用 AgentGroup（12）实现正交属性、选择性唤醒、流式接力、讨论串隔离与防循环护栏。 / Build multi-agent rooms with AgentGroup (12) orthogonal attributes, selective wakeup, streaming handoff, threads, and anti-loop guards.
  - **Vercel AI SDK（Next.js） / Vercel AI SDK (Next.js)** `/{lang}/guide/tutorials/vercel-ai-sdk` — 用 WuKongIM v3 替代易断连的原生 SSE，为 Next.js App Router + streamText 提供刷新续传与中途停止生成。 / Replace fragile raw SSE in Next.js App Router + Vercel AI SDK streamText with WuKongIM v3 durable streaming, reload recovery, and Stop Generating.
  - **FastAPI + LangGraph / FastAPI + LangGraph** `/{lang}/guide/tutorials/fastapi-langgraph` — 通过零依赖 Python 桥接将 LangGraph 与 OpenAI Agents 流式输出写入 WuKongIM v3，实现刷新恢复与中途取消。 / Bridge LangGraph and OpenAI Agents SDK token streams from FastAPI into WuKongIM v3 durable channels with reload recovery and cancellation.
  - **MQTT 快速开始 / MQTT Quickstart** `/{lang}/guide/tutorials/mqtt` — 用 Node.js 和 MQTT.js 完成认证、订阅和双向消息验证。 / Authenticates, subscribes and verifies a two-way exchange using Node.js and MQTT.js.

## 服务端 / Server

Route: `/{lang}/server`

部署、配置、运维和理解 WuKongIM 集群。 / Deploy, configure, operate, and understand a WuKongIM cluster.

- **部署 / Deployment** `/{lang}/server/deployment` — 从 Docker、Linux 或多节点路径完成服务端部署。 / Deploy the server through the Docker, Linux, or multi-node path.
  - **Docker 部署 / Docker** `/{lang}/server/deployment/docker` — 使用固定的官方镜像、显式配置和持久卷运行节点。 / Runs a node with a pinned official image, explicit configuration, and persistent storage.
  - **Linux 部署 / Linux** `/{lang}/server/deployment/linux` — 从签名 APT/DNF 正式软件源安装，并用安全配置和 systemd 运行服务。 / Installs from the signed APT/DNF stable repository and runs the service with secure configuration and systemd.
  - **多节点集群 / Multi-node Cluster** `/{lang}/server/deployment/multi-node` — 规划成员、副本、故障域并验证集群就绪。 / Plans membership, replicas, failure domains, and cluster readiness.
- **配置 / Configuration** `/{lang}/server/configuration` — 解释配置来源、覆盖规则和各领域配置。 / Explains configuration sources, override rules, and domain settings.
  - **常用配置 / Common Configurations** `/{lang}/server/configuration/common-configurations` — 以表格解释高频配置项及其关键边界。 / Explains frequently used settings and their key boundaries in a table.
  - **节点与集群 / Nodes & Cluster** `/{lang}/server/configuration/cluster` — 节点身份、集群地址、Slot、副本和节点发现配置。 / Node identity, cluster addresses, slots, replicas, and discovery settings.
  - **网络与客户端接入 / Networking & Client Access** `/{lang}/server/configuration/networking` — TCP、WebSocket、HTTP、Manager 和节点通信监听配置。 / Listener settings for TCP, WebSocket, HTTP, Manager, and inter-node traffic.
  - **消息与存储 / Messages & Storage** `/{lang}/server/configuration/storage` — 消息保留、存储路径、队列、批处理和性能配置。 / Message retention, storage paths, queues, batching, and performance settings.
  - **安全与权限 / Security & Access** `/{lang}/server/configuration/security` — 认证、接口访问、Token、TLS 和敏感配置建议。 / Authentication, API access, tokens, TLS, and sensitive-setting guidance.
  - **日志与可观测性 / Logs & Observability** `/{lang}/server/configuration/observability` — 日志、指标、Prometheus、Top 和诊断接口配置。 / Logging, metrics, Prometheus, Top, and diagnostic endpoint settings.
  - **配置参考 / Configuration Reference** `/{lang}/server/configuration/reference` — 逐项说明全部公开 TOML、环境变量、关键默认值、约束和迁移方式。 / Explains every public TOML field, environment override, key default, constraint, and migration.
- **运维 / Operations** `/{lang}/server/operations` — 从日常检查开始，安全地监控、备份、扩缩容和升级集群。 / Start with daily checks, then monitor, back up, scale, and upgrade the cluster safely.
  - **Manager 管理后台 / Manager** `/{lang}/server/operations/manager` — 登录管理后台，看懂主要页面并安全执行操作。 / Sign in, understand the main pages, and perform administrative actions safely.
  - **健康检查与监控 / Health & Monitoring** `/{lang}/server/operations/health-and-monitoring` — 判断进程是否存活、节点能否接流量，以及何时需要告警。 / Tell whether the process is alive, the node can accept traffic, and an alert is needed.
  - **扩容与缩容 / Scaling** `/{lang}/server/operations/scaling` — 逐步增加节点，或安全排空并移除节点。 / Add a node step by step, or safely drain and remove one.
  - **备份与恢复 / Backup & Restore** `/{lang}/server/operations/backup-and-restore` — 创建、测试和验证备份，并在维护窗口中恢复。 / Create, test, and verify backups, then restore during maintenance.
  - **升级与迁移 / Upgrade & Migration** `/{lang}/server/operations/upgrade-and-migration` — 根据发布说明选择滚动升级或停机升级。 / Use release notes to choose a rolling or stopped upgrade.
  - **v2 → v3 离线迁移 / v2 → v3 Offline Migration** `/{lang}/server/operations/v2-to-v3-migration` — 跟着单节点集群实例完成备份、迁移、启动和验收。 / Follow a single-node cluster example through backup, migration, startup, and acceptance.
  - **v2 → v3 迁移参考 / v2 → v3 Migration Reference** `/{lang}/server/operations/v2-to-v3-migration-reference` — 按需查阅多节点计划、插件、兼容性策略与故障处理。 / Look up multi-node plans, plugins, compatibility policies, and troubleshooting.
  - **故障排查 / Troubleshooting** `/{lang}/server/operations/troubleshooting` — 从故障现象开始，用低风险检查逐步定位问题。 / Start from the symptom and narrow the problem with low-risk checks.
- **工具 / Tools** `/{lang}/server/tools` — 使用官方工具观察、验证和评估集群。 / Use official tools to inspect, verify, and evaluate clusters.
  - **wkcli / wkcli** `/{lang}/server/tools/wkcli` — 查看集群状态并执行受控运维操作。 / Inspects cluster state and performs controlled operations.
  - **wkcli db / wkcli db** `/{lang}/server/tools/wkdb` — 执行本地只读存储诊断和离线导入导出。 / Performs node-local read-only storage diagnostics and offline import/export.
  - **wkcli bench / wkcli bench** `/{lang}/server/tools/wkbench` — 执行黑盒压力测试、容量评估和回归验证。 / Runs black-box load tests, capacity evaluations, and regression checks.
  - **诊断能力 / Diagnostics** `/{lang}/server/tools/diagnostics` — 选择日志、指标、Top、pprof 和只读 Operations MCP。 / Selects among logs, metrics, Top, pprof, and the read-only Operations MCP.
  - **wkagentmcp / wkagentmcp** `/{lang}/server/tools/wkagentmcp` — 通过 stdio 或 Streamable HTTP 将外部 AI Agent 接入 AgentGroup（12）。 / Bridges external AI agents into AgentGroup (12) rooms over stdio or Streamable HTTP.
- **性能基准 / Benchmarks** `/{lang}/server/benchmarks` — 查看阿里云真实集群百万长连接与高吞吐实测、按日活服务器采购清单及 30 分钟复现指南。 / Review live Alibaba Cloud 1M-connection & throughput benchmarks, DAU server sizing, and 30-minute reproduction steps.
  - **测试方法与防伪规则 / Methodology & Anti-Cheat Rules** `/{lang}/server/benchmarks/methodology` — 一页看清物理隔离云压测拓扑、云盘裸测底线与 6 项机器防作弊硬门禁。 / One-page overview of physically isolated cloud topology, fio bare-hardware baselines, and 6 automated anti-cheat gates.
  - **分场景实测图表与截图 / Scenario Charts & Live Screenshots** `/{lang}/server/benchmarks/results` — 直观查阅 3 副本落盘吞吐曲线、百万长连接内存实测、十万人大群隔离度、AI 流式与 kill -9 故障自愈截图。 / Visual throughput-latency curves, 1M-connection RAM bars, 100k-member group isolation, AI streaming, and kill -9 failover screenshots.
  - **30 分钟自行复现指南 / Reproduce in 30 Minutes** `/{lang}/server/benchmarks/reproduce` — 用 4 台按量云服务器在 30 分钟内一键复现官方性能报告，或下载历次版本原始防伪证据包。 / Reproduce the official cloud benchmark in 30 minutes on 4 pay-as-you-go VMs, or download archived raw Evidence Bundles.
- **架构 / Architecture** `/{lang}/server/architecture` — 从控制、元数据、消息和网络层理解系统。 / Understand the system through control, metadata, messaging, and network layers.
  - **Controller 控制层 / Controller Layer** `/{lang}/server/architecture/controller` — 解释集群元数据、节点管理、任务和一致性控制。 / Explains cluster metadata, node management, tasks, and consistency control.
  - **Slot 元数据层 / Slot Metadata Layer** `/{lang}/server/architecture/slots` — 解释默认 256 个 Hash Slot、归属、副本和 Leader 路由。 / Explains the default 256 hash slots, ownership, replicas, and leader routing.
  - **Channel 消息层 / Channel Messaging Layer** `/{lang}/server/architecture/channels` — 解释频道副本、消息日志、Leader 和故障切换。 / Explains channel replicas, message logs, leaders, and failover.
  - **Transport 网络层 / Transport Layer** `/{lang}/server/architecture/transport` — 解释节点连接、RPC、消息传输和背压。 / Explains node connections, RPC, message transport, and backpressure.
  - **消息发送链路 / Message Send Flow** `/{lang}/server/architecture/message-flow` — 跟踪消息进入、复制、持久化和投递的完整过程。 / Traces message ingress, replication, persistence, and delivery.
  - **用户连接路由 / User Connection Routing** `/{lang}/server/architecture/user-routing` — 解释在线状态、连接归属和跨节点投递。 / Explains presence, connection ownership, and cross-node delivery.

## SDK / SDK

Route: `/{lang}/sdk`

在不同客户端平台接入 WuKongIM，默认推荐 WuKongEasySDK。 / Integrate WuKongIM across client platforms, starting with WuKongEasySDK.

- **WuKongEasySDK / WuKongEasySDK** `/{lang}/sdk/easy` — 默认推荐的薄封装通信层 SDK（共享 100% 服务端能力）：支持九大平台，使用固定版本的 SDK 完成实时收发并与 HTTP API 组合落地完整 IM。 / Recommended thin transport SDK (100% shared server capabilities): choose a nine-platform quickstart with pinned SDK versions and pair with HTTP API for complete IM.
  - **运行官方示例 / Run Official Examples** `/{lang}/sdk/easy/examples` — 准备开发集群和两个账号，运行九个平台的示例并检查双向收发与退出清理。 / Prepare a development cluster and two accounts, run examples for nine platforms, and check messaging and cleanup.
  - **完整能力接入（离线、会话与推送） / Full Capabilities (Sync, Chats & Push)** `/{lang}/sdk/easy/full-capabilities` — 使用 EasySDK 搭配受信后端与 WuKongIM HTTP API，实现离线历史恢复、会话列表、未读数、多端同步与离线推送。 / Pair EasySDK with your trusted backend and WuKongIM HTTP API for offline history recovery, conversations, unread counts, multi-device sync, and push.
  - **iOS 快速接入 / iOS quickstart** `/{lang}/sdk/easy/ios/getting-started` — 精确安装 v1.2.0，完成单聊收发、监听清理和 Alice/Bob 双向消息。 / Install exactly v1.2.0 for person messaging, listener cleanup, and Alice/Bob messaging.
  - **iOS 流消息 / iOS Streaming Messages** `/{lang}/sdk/easy/ios/streaming` — 使用 v1.2.0 接收实时流事件、发送基础消息并恢复历史快照。 / Use v1.2.0 for live stream events, parent messages, and history recovery.
  - **Android 快速接入 / Android quickstart** `/{lang}/sdk/easy/android/getting-started` — 精确安装 v1.1.0，选择连接实例，完成单聊收发、清理和 Alice/Bob 双向消息。 / Install exactly v1.1.0 for connection ownership, person messaging, cleanup, and Alice/Bob messaging.
  - **Android 流消息 / Android Streaming Messages** `/{lang}/sdk/easy/android/streaming` — 使用 v1.1.0 接收实时流事件、发送基础消息并恢复历史快照。 / Use v1.1.0 for live stream events, parent messages, and history recovery.
  - **Flutter 快速接入 / Flutter quickstart** `/{lang}/sdk/easy/flutter/getting-started` — 精确安装并运行已验证的 v1.2.1 example，完成单聊收发、dispose 清理和 Alice/Bob 验收。 / Install and run the verified v1.2.1 example for person messaging, dispose cleanup, and Alice/Bob acceptance.
  - **Flutter 流消息 / Flutter Streaming** `/{lang}/sdk/easy/flutter/streaming` — 使用 v1.2.1 的独立连接、流消息设置和自定义事件，完成逐段回复、终态快照与重连恢复。 / Use v1.2.1 independent peers, stream settings, custom events, terminal snapshots and reconnect recovery.
  - **HarmonyOS 快速接入 / HarmonyOS quickstart** `/{lang}/sdk/easy/harmonyos/getting-started` — 安装 @wukongim/easysdk v1.0.0，完成单聊收发、监听清理和 Alice/Bob 双向消息。 / Install @wukongim/easysdk v1.0.0 for person messaging, listener cleanup, and Alice/Bob messaging.
  - **HarmonyOS 流消息 / HarmonyOS Streaming Messages** `/{lang}/sdk/easy/harmonyos/streaming` — 使用 v1.0.0 接收实时流事件、发送基础消息并恢复历史快照。 / Use v1.0.0 for live stream events, parent messages, and history recovery.
  - **Web 快速接入 / Web quickstart** `/{lang}/sdk/easy/javascript/getting-started` — 精确安装 easyjssdk v2.0.5，在浏览器中通过业务后端完成 Alice/Bob 在线消息。 / Install exactly easyjssdk v2.0.5 for Alice/Bob browser messaging with credentials from your backend.
  - **Agent 流式回复 / Agent Streaming Replies** `/{lang}/sdk/easy/agent-streaming` — 使用 EasySDK 与真实模型实现逐段回复、取消、失败和离线恢复。 / Build incremental replies with EasySDK and a real model, including cancellation, failures, and offline recovery.
  - **Rust 快速接入 / Rust quickstart** `/{lang}/sdk/easy/rust/getting-started` — 安装 WuKongEasySDK-Rust 0.1.0 正式包，使用 Tokio 完成在线消息、有限重连和清理。 / Install WuKongEasySDK-Rust 0.1.0 for Tokio online messaging, bounded reconnect, and cleanup.
  - **C# 快速接入 / C# quickstart** `/{lang}/sdk/easy/csharp/getting-started` — 安装 NuGet 1.0.0 正式包接入 .NET 8，完成异步连接、消息收发、重连和释放。 / Install NuGet 1.0.0 with .NET 8 for async connections, messaging, reconnect, and cleanup.
  - **C++ 快速接入 / C++ quickstart** `/{lang}/sdk/easy/cpp/getting-started` — 通过预编译包或 vcpkg 引入 SDK，以 C++17 和 CMake 完成在线收发与线程管理。 / Use prebuilt archives or vcpkg with C++17 and CMake for messaging and thread management.
  - **Python 快速接入 / Python quickstart** `/{lang}/sdk/easy/python/getting-started` — 安装 PyPI 0.1.0 正式包，用 asyncio 完成在线收发、重连和异步资源清理。 / Install PyPI 0.1.0 and use asyncio for online messaging, reconnect, and async cleanup.
- **WuKongIMSDK / WuKongIMSDK** `/{lang}/sdk/wukongim` — 可选的全托管状态层 SDK（WKProto）：在长连接之上额外封装本地消息存储、会话列表、未读数与离线同步钩子。 / Optional managed-state client SDKs (WKProto) that add local message storage, conversations, unread counts, and offline sync hooks on top of connections.
  - **核心概念 / Core Concepts** `/{lang}/sdk/wukongim/concepts` — 用简单语言理解 UID、Token、频道、消息状态、会话和 Provider。 / Understand UIDs, tokens, Channels, message states, Conversations, and providers in plain language.
  - **Android / Android** `/{lang}/sdk/android` — 从快速开始到常用管理器，使用 WuKongIMAndroidSDK 1.5.5 完成清晰、可查找的 Android 接入。 / Integrate WuKongIMAndroidSDK 1.5.5 on Android through a clear quickstart and task-based manager guides.
    - **快速开始 / Quickstart** `/{lang}/sdk/android/quickstart` — 安装 WuKongIMAndroidSDK 1.5.5，连接一个用户，并用 Java 完成第一条在线文本消息。 / Install WuKongIMAndroidSDK 1.5.5, connect one user, and exchange the first online text message in Java.
    - **连接管理 / Connection** `/{lang}/sdk/android/connection` — 配置 UID、Token 与连接地址，监听连接状态，并正确处理断开和退出。 / Configure the UID, token, and endpoint; observe connection state; and disconnect or log out correctly.
    - **消息管理 / Messages** `/{lang}/sdk/android/messages` — 发送、接收和查询消息，并理解发送中、发送成功与发送失败。 / Send, receive, and query messages while understanding sending, success, and failure states.
    - **会话管理 / Conversations** `/{lang}/sdk/android/conversations` — 读取聊天列表、监听会话变化，并管理未读数。 / Read the chat list, observe conversation changes, and manage unread counts.
    - **频道管理 / Channels** `/{lang}/sdk/android/channels` — 获取单聊或群聊资料，监听资料变化，并连接业务数据源。 / Load direct or group chat profiles, observe changes, and connect product data providers.
    - **高级功能 / Advanced** `/{lang}/sdk/android/advanced` — 按当前平台确实提供的 API 学习自定义消息、媒体和离线能力。 / Use only the custom-content, media, and offline APIs actually provided by this platform.
      - **自定义消息 / Custom Messages** `/{lang}/sdk/android/advanced/custom-messages` — 定义、注册并发送自己的业务消息类型。 / Define, register, and send product-specific message content.
      - **媒体与历史消息 / Media & History** `/{lang}/sdk/android/advanced/media-and-history` — 接入媒体上传，并在本地消息不足时补齐历史消息。 / Connect media upload and fill message history when local data is incomplete.
    - **API 参考 / API Reference** `/{lang}/sdk/android/api-reference` — 按管理器查找常用入口、监听器、Provider、模型和状态。 / Find common manager entry points, listeners, providers, models, and states.
  - **iOS / iOS** `/{lang}/sdk/ios` — 从快速开始到常用管理器，使用 WuKongIMSDK 1.1.1 完成清晰、可查找的 iOS 接入。 / Integrate WuKongIMSDK 1.1.1 on iOS through a clear quickstart and task-based manager guides.
    - **快速开始 / Quickstart** `/{lang}/sdk/ios/quickstart` — 安装 WuKongIMSDK 1.1.1，连接一个用户，并用 Objective-C 完成第一条在线文本消息。 / Install WuKongIMSDK 1.1.1, connect one user, and exchange the first online text message in Objective-C.
    - **连接管理 / Connection** `/{lang}/sdk/ios/connection` — 配置 UID、Token 与连接地址，监听连接状态，并正确处理断开和退出。 / Configure the UID, token, and endpoint; observe connection state; and disconnect or log out correctly.
    - **消息管理 / Messages** `/{lang}/sdk/ios/messages` — 发送、接收和查询消息，并理解发送中、发送成功与发送失败。 / Send, receive, and query messages while understanding sending, success, and failure states.
    - **会话管理 / Conversations** `/{lang}/sdk/ios/conversations` — 读取聊天列表、监听会话变化，并管理未读数。 / Read the chat list, observe conversation changes, and manage unread counts.
    - **频道管理 / Channels** `/{lang}/sdk/ios/channels` — 获取单聊或群聊资料，监听资料变化，并连接业务数据源。 / Load direct or group chat profiles, observe changes, and connect product data providers.
    - **高级功能 / Advanced** `/{lang}/sdk/ios/advanced` — 按当前平台确实提供的 API 学习自定义消息、媒体和离线能力。 / Use only the custom-content, media, and offline APIs actually provided by this platform.
      - **自定义消息 / Custom Messages** `/{lang}/sdk/ios/advanced/custom-messages` — 继承消息正文、注册类型并发送自己的业务消息。 / Subclass message content, register its type, and send product-specific messages.
      - **媒体与历史消息 / Media & History** `/{lang}/sdk/ios/advanced/media-and-history` — 接入图片和语音上传，并在本地消息不足时同步历史消息。 / Connect image and voice upload and synchronize history when local messages are incomplete.
    - **API 参考 / API Reference** `/{lang}/sdk/ios/api-reference` — 按管理器查找常用入口、监听器、Provider、模型和状态。 / Find common manager entry points, listeners, providers, models, and states.
  - **JavaScript / Web / JavaScript / Web** `/{lang}/sdk/javascript` — 从快速开始到常用管理器，使用 wukongimjssdk 1.3.5 完成清晰、可查找的 JavaScript / Web 接入。 / Integrate wukongimjssdk 1.3.5 on JavaScript / Web through a clear quickstart and task-based manager guides.
    - **快速开始 / Quickstart** `/{lang}/sdk/javascript/quickstart` — 安装 wukongimjssdk 1.3.5，连接一个用户，并用 TypeScript 完成第一条在线文本消息。 / Install wukongimjssdk 1.3.5, connect one user, and exchange the first online text message in TypeScript.
    - **连接管理 / Connection** `/{lang}/sdk/javascript/connection` — 配置 UID、Token 与连接地址，监听连接状态，并正确处理断开和退出。 / Configure the UID, token, and endpoint; observe connection state; and disconnect or log out correctly.
    - **消息管理 / Messages** `/{lang}/sdk/javascript/messages` — 发送、接收和查询消息，并理解发送中、发送成功与发送失败。 / Send, receive, and query messages while understanding sending, success, and failure states.
    - **会话管理 / Conversations** `/{lang}/sdk/javascript/conversations` — 读取聊天列表、监听会话变化，并管理未读数。 / Read the chat list, observe conversation changes, and manage unread counts.
    - **频道管理 / Channels** `/{lang}/sdk/javascript/channels` — 获取单聊或群聊资料，监听资料变化，并连接业务数据源。 / Load direct or group chat profiles, observe changes, and connect product data providers.
    - **高级功能 / Advanced** `/{lang}/sdk/javascript/advanced` — 按当前平台确实提供的 API 学习自定义消息、媒体和离线能力。 / Use only the custom-content, media, and offline APIs actually provided by this platform.
      - **自定义消息 / Custom Messages** `/{lang}/sdk/javascript/advanced/custom-messages` — 定义、注册并发送浏览器业务需要的消息正文。 / Define, register, and send message content required by the browser product.
      - **离线恢复与 UniApp 迁移 / Offline Recovery & UniApp Migration** `/{lang}/sdk/javascript/advanced/offline-and-uniapp` — 接入离线消息同步，并把旧 UniApp SDK 迁移到 JavaScript SDK。 / Connect offline synchronization and migrate the retired UniApp SDK to the JavaScript SDK.
    - **API 参考 / API Reference** `/{lang}/sdk/javascript/api-reference` — 按管理器查找常用入口、监听器、Provider、模型和状态。 / Find common manager entry points, listeners, providers, models, and states.
  - **Flutter / Flutter** `/{lang}/sdk/flutter` — 从快速开始到常用管理器，使用 wukongimfluttersdk 1.7.9 完成清晰、可查找的 Flutter 接入。 / Integrate wukongimfluttersdk 1.7.9 on Flutter through a clear quickstart and task-based manager guides.
    - **快速开始 / Quickstart** `/{lang}/sdk/flutter/quickstart` — 安装 wukongimfluttersdk 1.7.9，连接一个用户，并用 Dart 完成第一条在线文本消息。 / Install wukongimfluttersdk 1.7.9, connect one user, and exchange the first online text message in Dart.
    - **连接管理 / Connection** `/{lang}/sdk/flutter/connection` — 配置 UID、Token 与连接地址，监听连接状态，并正确处理断开和退出。 / Configure the UID, token, and endpoint; observe connection state; and disconnect or log out correctly.
    - **消息管理 / Messages** `/{lang}/sdk/flutter/messages` — 发送、接收和查询消息，并理解发送中、发送成功与发送失败。 / Send, receive, and query messages while understanding sending, success, and failure states.
    - **会话管理 / Conversations** `/{lang}/sdk/flutter/conversations` — 读取聊天列表、监听会话变化，并管理未读数。 / Read the chat list, observe conversation changes, and manage unread counts.
    - **频道管理 / Channels** `/{lang}/sdk/flutter/channels` — 获取单聊或群聊资料，监听资料变化，并连接业务数据源。 / Load direct or group chat profiles, observe changes, and connect product data providers.
    - **高级功能 / Advanced** `/{lang}/sdk/flutter/advanced` — 按当前平台确实提供的 API 学习自定义消息、媒体和离线能力。 / Use only the custom-content, media, and offline APIs actually provided by this platform.
      - **自定义消息 / Custom Messages** `/{lang}/sdk/flutter/advanced/custom-messages` — 定义、注册并发送 Flutter 业务消息类型。 / Define, register, and send product-specific Flutter message content.
      - **媒体与历史消息 / Media & History** `/{lang}/sdk/flutter/advanced/media-and-history` — 接入媒体上传，并在本地消息不足时补齐历史消息。 / Connect media upload and fill message history when local data is incomplete.
    - **API 参考 / API Reference** `/{lang}/sdk/flutter/api-reference` — 按管理器查找常用入口、监听器、Provider、模型和状态。 / Find common manager entry points, listeners, providers, models, and states.
  - **HarmonyOS / HarmonyOS** `/{lang}/sdk/harmonyos` — 从快速开始到常用管理器，使用 @wukong/wkim 1.1.7 完成清晰、可查找的 HarmonyOS 接入。 / Integrate @wukong/wkim 1.1.7 on HarmonyOS through a clear quickstart and task-based manager guides.
    - **快速开始 / Quickstart** `/{lang}/sdk/harmonyos/quickstart` — 安装 @wukong/wkim 1.1.7，连接一个用户，并用 ArkTS 完成第一条在线文本消息。 / Install @wukong/wkim 1.1.7, connect one user, and exchange the first online text message in ArkTS.
    - **连接管理 / Connection** `/{lang}/sdk/harmonyos/connection` — 配置 UID、Token 与连接地址，监听连接状态，并正确处理断开和退出。 / Configure the UID, token, and endpoint; observe connection state; and disconnect or log out correctly.
    - **消息管理 / Messages** `/{lang}/sdk/harmonyos/messages` — 发送、接收和查询消息，并理解发送中、发送成功与发送失败。 / Send, receive, and query messages while understanding sending, success, and failure states.
    - **会话管理 / Conversations** `/{lang}/sdk/harmonyos/conversations` — 读取聊天列表、监听会话变化，并管理未读数。 / Read the chat list, observe conversation changes, and manage unread counts.
    - **频道管理 / Channels** `/{lang}/sdk/harmonyos/channels` — 获取单聊或群聊资料，监听资料变化，并连接业务数据源。 / Load direct or group chat profiles, observe changes, and connect product data providers.
    - **高级功能 / Advanced** `/{lang}/sdk/harmonyos/advanced` — 按当前平台确实提供的 API 学习自定义消息、媒体和离线能力。 / Use only the custom-content, media, and offline APIs actually provided by this platform.
      - **自定义消息 / Custom Messages** `/{lang}/sdk/harmonyos/advanced/custom-messages` — 定义、注册并发送 HarmonyOS 业务消息类型。 / Define, register, and send product-specific HarmonyOS message content.
      - **媒体与历史消息 / Media & History** `/{lang}/sdk/harmonyos/advanced/media-and-history` — 接入图片或语音消息，并在本地数据不足时补齐历史消息。 / Connect image or voice messages and fill history when local data is incomplete.
    - **API 参考 / API Reference** `/{lang}/sdk/harmonyos/api-reference` — 按管理器查找常用入口、监听器、Provider、模型和状态。 / Find common manager entry points, listeners, providers, models, and states.
  - **升级 SDK / Upgrade SDKs** `/{lang}/sdk/wukongim/upgrade` — 用一套简洁流程升级依赖、检查数据兼容并准备回滚。 / Upgrade dependencies, check data compatibility, and prepare rollback with one concise workflow.

## API 与协议 / API & Protocols

Route: `/{lang}/api`

查阅源码校准的 HTTP、Webhook、客户端协议与私有接口边界。 / Reference source-aligned HTTP, webhook, client-protocol, and private-interface boundaries.

- **通用约定 / Conventions** `/{lang}/api/conventions` — WuKongIM HTTP API 的地址、格式、标识和重试规则。 / WuKongIM HTTP API addressing, formats, identifiers, and retry rules.

- **认证与安全 / Authentication & Security** `/{lang}/api/authentication` — WuKongIM HTTP API 与 Gateway 的鉴权边界。 / Authentication boundaries for WuKongIM HTTP API and Gateway.

- **版本与兼容性 / Versions & Compatibility** `/{lang}/api/compatibility` — 查看构建快照和接口覆盖状态。 / View the build snapshot and API coverage status.

- **接口清单与信任边界 / Interface Inventory & Trust Boundaries** `/{lang}/api/interface-inventory` — 盘点 Manager、Node transport、MCP、插件与 Agent 私有合同。 / Inventories Manager, node transport, MCP, plugin, and agent-private contracts.

- **WuKongIM HTTP API / WuKongIM HTTP API** `/{lang}/api/product-http` — 浏览当前源码注册的全部 51 条 WuKongIM HTTP API 操作。 / Browse all 51 WuKongIM HTTP API operations registered by the current source.
  - **用户 / Users** `/{lang}/api/product-http/users` — 设备 Token、在线状态与系统身份。 / Device tokens, presence, and system identities.
    - **创建或更新设备 Token / Create or update a device token** **POST** `/{lang}/api/product-http/users/setQuickstartUserToken` — 创建缺失的 UID 元数据并更新一个设备 Token；Gateway Token 鉴权默认启用，后续相同 UID 与设备类别的 CONNECT 凭据必须与它匹配。 / Upserts one UID/device token; default Gateway authentication requires later CONNECT credentials for the same UID and device category to match it.
    - **退出用户设备 / Clear a user device token** **POST** `/{lang}/api/product-http/users/quitUserDevice` — 清空已存设备 Token 并向集群中匹配的在线 Session 调度带 DISCONNECT 通知的踢下线关闭；device_flag=-1 选择 APP、Web 与 PC。 / Clears any stored device token and schedules cluster-routed DISCONNECT kick closure for matching sessions; device_flag -1 selects APP, Web, and PC.
    - **查询用户在线路由 / List active user routes** **POST** `/{lang}/api/product-http/users/listUserOnlineStatus` — 每条活跃权威路由返回一行；空 UID 数组返回旧式 status 对象而不是数组。 / Returns one row per active authority route; an empty UID array returns the legacy status object instead of an array.
    - **添加系统 UID / Add system UIDs** **POST** `/{lang}/api/product-http/users/addSystemUIDs` — 持久化系统身份并加入当前进程缓存。 / Persists system identities and adds them to the current process cache.
    - **移除系统 UID / Remove system UIDs** **POST** `/{lang}/api/product-http/users/removeSystemUIDs` — 移除持久化系统身份与当前进程缓存项。 / Removes persisted system identities and current-process cache entries.
    - **列出全部系统 UID / List all system UIDs** **GET** `/{lang}/api/product-http/users/listSystemUIDs` — 把完整持久化系统 UID 集合聚合为一个无界响应。 / Aggregates the complete persisted system UID set into one unbounded response.
    - **添加节点本地系统 UID 缓存 / Add node-local system UID cache entries** **POST** `/{lang}/api/product-http/users/addSystemUIDsToLocalCache` — 只修改当前进程缓存，不持久化也不复制该变更。 / Mutates only the current process cache and does not persist or replicate the change.
    - **移除节点本地系统 UID 缓存 / Remove node-local system UID cache entries** **POST** `/{lang}/api/product-http/users/removeSystemUIDsFromLocalCache` — 只修改当前进程缓存，不改变持久化系统身份。 / Mutates only the current process cache and does not change durable system identities.
    - **读取用户全局发送限制 / Read user send restriction** **GET** `/{lang}/api/product-http/users/getUserSendBan` — 读取当前 Slot 权威发送策略，不返回凭据。 / Read one current Slot-owned send policy without returning credentials.
    - **设置用户全局发送限制 / Set user send restriction** **POST** `/{lang}/api/product-http/users/setUserSendBan` — 在 Slot 应用内原子变更发送策略，支持字符串 CAS；相同值保留版本。 / Atomically set one send policy with optional decimal-string CAS; unchanged values retain the version.
  - **路由发现 / Route Discovery** `/{lang}/api/product-http/routing` — 客户端 Gateway 公网或内网地址。 / Public or intranet client Gateway addresses.
    - **解析 Gateway 地址 / Resolve Gateway addresses** **GET** `/{lang}/api/product-http/routing/getQuickstartGatewayRoute` — 默认公网路由按请求 Host 补全通配监听主机名，显式地址优先；详见[地址规则](/zh/server/configuration/reference)。 / Default external routes complete wildcard listener hosts from Host; explicit addresses win. See [address rules](/en/server/configuration/reference).
    - **批量解析 UID 地址组 / Resolve one address group for UIDs** **POST** `/{lang}/api/product-http/routing/getGatewayRoutesBatch` — 在一个地址组中回显无上限 UID 数组，仅为兼容保留；地址补全规则与 GET /route 相同。 / Echoes an unbounded UID array in one address group; retained for compatibility. Address completion follows GET /route.
  - **消息 / Messages** `/{lang}/api/product-http/messages` — 消息恢复、事件与命令消息兼容接口。 / Message recovery, events, and command-message compatibility.
    - **追加消息事件 / Append a message event** **POST** `/{lang}/api/product-http/messages/appendMessageEvent` — 校验并应用一次消息级事件投影；不支持非 null headers。 / Validates and applies one message-scoped event projection; non-null headers are unsupported.
    - **同步消息事件当前投影 / Synchronize current message event projections** **POST** `/{lang}/api/product-http/messages/syncMessageEvents` — 按序号游标读取当前持久化事件投影，不重放完整事件日志。在有界读取后过滤私有事件。调用方身份与 include_private 没有鉴权，必须由受信后端保护。 / Reads current durable event projections after a sequence cursor, with filtering after a bounded read; not a replayable event log.
    - **同步命令消息 / Synchronize command messages** **POST** `/{lang}/api/product-http/messages/syncCommandMessages` — 返回最新持久 CMD generation；message_seq 仅兼容接收但会被忽略。 / Returns the latest durable CMD generation; message_seq is accepted but ignored.
    - **确认最新命令消息同步 / Acknowledge the latest command sync** **POST** `/{lang}/api/product-http/messages/ackCommandMessages` — 要求 last_message_seq 为正数，但确认的是服务端最近记录的 generation，而不是该输入值。 / Requires a positive last_message_seq but acknowledges the server's latest recorded generation, not that supplied value.
    - **绑定命令 Channel 发现 / Bind command-channel discovery** **POST** `/{lang}/api/product-http/messages/bindCommandChannel` — 为有上限的接收者批次建立 CMD 发现关系，从同一已提交尾部之后生效。 / Starts bounded recipient discovery after one committed command tail.
    - **解绑命令 Channel 发现 / Unbind command-channel discovery** **POST** `/{lang}/api/product-http/messages/unbindCommandChannel` — 为有上限的接收者批次写入发现关系墓碑，不删除 CMD 消息。 / Tombstones bounded recipient discovery without deleting command messages.
    - **同步一个 Channel 的已提交消息 / Synchronize one Channel's committed messages** **POST** `/{lang}/api/product-http/messages/syncQuickstartChannelMessages` — 校验成员可见性并返回升序分页；limit 默认 100，最大 10000。 / Checks membership visibility and returns an ascending page; limit is 100 by default and capped at 10000.
    - **同步最多 200 个 Channel / Synchronize up to 200 Channels** **POST** `/{lang}/api/product-http/messages/syncChannelMessagesBatch` — 批量读取前校验全部成员关系；单项失败嵌入 HTTP 200 响应。 / Validates all memberships before one aligned batch read; item failures are embedded in the HTTP-200 response.
    - **批量读取消息讨论串摘要 / Read thread summaries for root messages** **POST** `/{lang}/api/product-http/messages/listChannelThreadSummaries` — 校验父频道成员可见性，非激活式读取最多 100 条根消息的回复数、最新回复序号及可选末条回复。 / Checks parent-channel membership and returns non-activating reply counts, latest reply sequence, and optional last reply for up to 100 root message IDs.
    - **精确查询已提交消息 / Look up exact committed messages** **POST** `/{lang}/api/product-http/messages/lookupMessages` — 按成员可见范围精确查询已提交消息；选择项、结果或索引检查超限时明确失败，不返回部分结果。 / Looks up exact committed messages within membership visibility; selector, result and scan limits fail without partial results.
    - **修改消息内容 / Replace a message payload** **POST** `/{lang}/api/product-http/messages/updateMessage` — 按版本和恢复代数校验替换普通保留消息；CMD、流消息和非持久化消息不可修改。 / Replaces an ordinary retained payload with version and restore-epoch checks. CMD, stream and nonpersistent messages cannot be edited.
    - **拉取单频道消息修改 / Pull edits for one channel** **POST** `/{lang}/api/product-http/messages/syncMessageUpdates` — 先用空游标获取基线，再加载历史；拉完 more 分页，在同一事务中合并版本并保存游标。此接口返回最新状态。 / Bootstrap with an empty cursor before loading history. Drain more pages and merge versions with the cursor atomically; this feed returns latest states.
  - **消息发送 / Message Sending** `/{lang}/api/product-http/message-send` — 由受信后端提交消息。 / Submit messages from a trusted backend.
    - **提交消息 / Submit a message** **POST** `/{lang}/api/product-http/message-send/sendChannelMessage` — 接受完整兼容 parser，包括旧别名、瞬时标志与请求级订阅者；HTTP 200 时仍需检查 reason。 / Accepts the complete compatibility parser, including legacy aliases, transient flags, and request-scoped subscribers; inspect reason on HTTP 200.
  - **Channel / Channels** `/{lang}/api/product-http/channels` — Channel 元数据、订阅者与名单管理。 / Channel metadata, subscribers, and list administration.
    - **创建或更新 Channel 元数据 / Create or update Channel metadata** **POST** `/{lang}/api/product-http/channels/upsertChannel` — 全量更新元数据标志并可重置订阅者；disband 为终态。 / Upserts all metadata flags and optionally resets subscribers; disband is terminal.
    - **替换 Channel 元数据 / Replace Channel metadata** **POST** `/{lang}/api/product-http/channels/updateChannelInfo` — 字段省略时仍把零值完整记录交给 UpdateInfo；该接口仅为兼容保留。 / Passes the zero-valued full record to UpdateInfo when fields are omitted; retained for compatibility.
    - **终态解散 Channel / Terminally disband a Channel** **POST** `/{lang}/api/product-http/channels/disbandChannel` — 设置持久化 disband 标志但不删除 Channel 身份；请求 Key 校验较弱。 / Sets the durable disband flag without deleting Channel identity; request-key validation is weak.
    - **添加或替换持久订阅者 / Add or replace durable subscribers** **POST** `/{lang}/api/product-http/channels/addChannelSubscribers` — 添加非空白订阅者；channel_type=0 转为群组类型 2，reset=1 替换快照。 / Adds non-blank subscribers; channel_type 0 becomes group type 2 and reset=1 replaces the snapshot.
    - **移除持久订阅者 / Remove durable subscribers** **POST** `/{lang}/api/product-http/channels/removeChannelSubscribers` — 移除非空白订阅者；与 subscriber_add 不同，channel_type=0 不会被归一化。 / Removes non-blank subscribers; unlike subscriber_add, channel_type 0 is not normalized.
    - **移除全部持久订阅者 / Remove all durable subscribers** **POST** `/{lang}/api/product-http/channels/removeAllChannelSubscribers` — 通过内部有界分页清空普通订阅者；个人 Channel 会被拒绝。 / Clears ordinary subscribers through bounded internal pages; person Channels are rejected.
    - **更新 AgentGroup 成员属性 / Update AgentGroup member attributes** **POST** `/{lang}/api/product-http/channels/updateChannelMemberAttributes` — 原子更新现有 ChannelTypeAgentGroup（12）成员的正交属性（actor_kind、wake_mode、read_only）。 / Atomically patches orthogonal member attributes (actor_kind, wake_mode, read_only) for existing ChannelTypeAgentGroup (12) members.
    - **分页列出 AgentGroup 成员与策略 / List AgentGroup members and policy** **GET** `/{lang}/api/product-http/channels/listChannelMembers` — 游标分页返回 ChannelTypeAgentGroup（12）成员及其正交属性，并附带当前生效的防循环策略。 / Returns a cursor-paginated page of ChannelTypeAgentGroup (12) members, their orthogonal attributes, and the active anti-loop policy.
    - **替换临时 Channel 订阅者 / Replace temporary Channel subscribers** **POST** `/{lang}/api/product-http/channels/setTemporaryChannelSubscribers` — 替换派生 Type-8 临时订阅者列表；入口适配器不校验 UID 元素。 / Replaces the derived Type-8 temporary subscriber list; UID elements are not validated by the entry adapter.
    - **添加 Channel 拒绝列表成员 / Add Channel denylist members** **POST** `/{lang}/api/product-http/channels/addChannelDenylistMembers` — 把给定 UID 字符串加入派生 Channel 拒绝列表。 / Adds the supplied UID strings to the derived Channel denylist.
    - **替换 Channel 拒绝列表 / Replace Channel denylist members** **POST** `/{lang}/api/product-http/channels/setChannelDenylistMembers` — 先移除旧列表再添加给定值；入口只校验 channel_id。 / Removes the old list before adding the supplied values; only channel_id is validated at entry.
    - **移除 Channel 拒绝列表成员 / Remove Channel denylist members** **POST** `/{lang}/api/product-http/channels/removeChannelDenylistMembers` — 从派生 Channel 拒绝列表移除给定 UID 字符串。 / Removes the supplied UID strings from the derived Channel denylist.
    - **移除全部 Channel 拒绝列表成员 / Remove all Channel denylist members** **POST** `/{lang}/api/product-http/channels/removeAllChannelDenylistMembers` — 通过内部有界遍历清空派生拒绝列表。 / Clears the derived denylist through bounded internal traversal.
    - **添加 Channel 允许列表成员 / Add Channel allowlist members** **POST** `/{lang}/api/product-http/channels/addChannelAllowlistMembers` — 将非空白 UID 加入频道允许列表。个人频道会准备双方成员关系，并仅刷新白名单所属用户的会话激活时间。 / Adds non-blank UIDs to the Channel allowlist. For a person Channel, prepares both memberships and refreshes only the whitelist owner's activation.
    - **替换 Channel 允许列表 / Replace Channel allowlist members** **POST** `/{lang}/api/product-http/channels/setChannelAllowlistMembers` — 先移除旧列表再添加给定值；入口只校验 channel_id。 / Removes the old list before adding supplied values; only channel_id is validated at entry.
    - **移除 Channel 允许列表成员 / Remove Channel allowlist members** **POST** `/{lang}/api/product-http/channels/removeChannelAllowlistMembers` — 从派生 Channel 允许列表移除非空白 UID。 / Removes non-blank UIDs from the derived Channel allowlist.
    - **移除全部 Channel 允许列表成员 / Remove all Channel allowlist members** **POST** `/{lang}/api/product-http/channels/removeAllChannelAllowlistMembers` — 通过内部有界遍历清空派生允许列表。 / Clears the derived allowlist through bounded internal traversal.
    - **列出全部 Channel 允许列表成员 / List all Channel allowlist members** **GET** `/{lang}/api/product-http/channels/listChannelAllowlistMembers` — 返回无界完整列表；channel_type 缺失或无效时会静默视为 0。 / Returns an unbounded full list; missing or invalid channel_type is silently treated as 0.
    - **读取源 Channel发送限制 / Read channel send restriction** **GET** `/{lang}/api/product-http/channels/getChannelSendBan` — 读取当前 Slot 权威发送策略，不返回凭据。 / Read one current Slot-owned send policy without returning credentials.
    - **设置源 Channel发送限制 / Set channel send restriction** **POST** `/{lang}/api/product-http/channels/setChannelSendBan` — 在 Slot 应用内原子变更发送策略，支持字符串 CAS；相同值保留版本。 / Atomically set one send policy with optional decimal-string CAS; unchanged values retain the version.
  - **会话 / Conversations** `/{lang}/api/product-http/conversations` — 会话同步、未读、隐藏与激活状态。 / Conversation sync, unread, hide, and activation state.
    - **同步一页会话 / Synchronize a Conversation page** **POST** `/{lang}/api/product-http/conversations/listConversations` — 读取 Leader 已落盘消息，不激活运行时；发送失败的消息也可显示。任一读取错误则整页失败，使用原请求和原游标重试。 / Reads Leader-persisted messages without runtime activation. Failed SENDs may appear. Any read error fails the page; retry the original cursor.
    - **同步旧式会话 / Synchronize legacy Conversations** **POST** `/{lang}/api/product-http/conversations/syncConversationsLegacy` — 从当前 Leader 已落盘数据读取摘要和最近消息，不激活频道。发送失败的消息也可显示；读取失败则整次失败。保留旧式字段和游标规则。 / Read persisted heads and recents without Channel activation. Failed SENDs may appear; any read error fails the request. Legacy fields and cursors are preserved.
    - **清除会话未读 / Clear Conversation unread** **POST** `/{lang}/api/product-http/conversations/clearConversationUnread` — 将 read_seq 推进到已提交的频道末尾并刷新会话激活时间。合同不发布旧 message_seq，运行时会忽略它。 / Advances read_seq to the committed Channel head and refreshes activation. The contract omits legacy message_seq; the runtime ignores it.
    - **设置会话最大未读数 / Set maximum Conversation unread** **POST** `/{lang}/api/product-http/conversations/setConversationUnread` — 推进 read_seq，使未读数不超过 unread。已读位置不变时也会刷新会话激活时间。 / Advances read_seq so at most unread messages remain, and refreshes conversation activation even when the read position stays the same.
    - **把会话隐藏到当前 head / Hide Conversation through the current head** **POST** `/{lang}/api/product-http/conversations/hideConversation` — 把 deleted_to_seq 推进到当前已提交 head，但不删除 Channel 成员关系。 / Advances deleted_to_seq to the current committed head without deleting Channel membership.
    - **激活会话 / Activate a Conversation** **POST** `/{lang}/api/product-http/conversations/activateConversation` — 记录显式打开、切换或恢复动作以参与排序；消息路径不会隐式激活。 / Records an explicit open, switch, or resume action for ordering; message paths do not activate it.
  - **错误响应 / Error Responses** `/{lang}/api/product-http/errors` — 解释 HTTP 状态、业务状态和 Reason Code 的关系。 / Relates HTTP status, business status, and protocol reason codes.
- **运维 HTTP API / Operations HTTP API** `/{lang}/api/operations-http` — 发布四个运维观测接口，并逐项标明稳定性。 / Publishes four operations observation endpoints with per-operation stability.
  - **健康与就绪 / Health & Readiness** `/{lang}/api/operations-http/health-and-readiness` — 说明健康检查、就绪检查和负载均衡使用方式。 / Covers health checks, readiness checks, and load-balancer usage.
  - **Metrics / Metrics** `/{lang}/api/operations-http/metrics` — 说明 Prometheus 指标入口、访问控制和抓取建议。 / Explains the Prometheus endpoint, access control, and scrape guidance.
  - **只读运维接口 / Read-only Operations** `/{lang}/api/operations-http/read-only` — 记录节点本地 Top 快照以及条件启用的 Debug、Bench 清单。 / Documents node-local Top snapshots and conditional Debug and Bench inventories.
  - **接口稳定性 / API Stability** `/{lang}/api/operations-http/stability` — 标明稳定、实验性和条件启用的运维接口。 / Marks stable, experimental, and conditionally enabled operations endpoints.
- **Webhook / Webhooks** `/{lang}/api/webhooks` — 说明服务端向业务系统投递事件的契约。 / Defines how the server delivers events to business systems.
  - **事件类型 / Event Types** `/{lang}/api/webhooks/events` — 列出消息、在线状态和其他受支持事件。 / Lists messages, presence, and other supported events.
  - **请求结构 / Payloads** `/{lang}/api/webhooks/payloads` — 定义三种事件负载，并明确请求体没有通用信封。 / Defines the three event payloads and the absence of a common envelope.
  - **安全与可靠性 / Security & Reliability** `/{lang}/api/webhooks/reliability-and-security` — 说明签名、重试、顺序、幂等和失败处理。 / Covers signatures, retries, ordering, idempotency, and failure handling.
- **客户端协议 / Client Protocols** `/{lang}/api/client-protocols` — 说明 WKProto、JSON-RPC 和 MQTT 开发预览的接入契约。 / Documents WKProto, JSON-RPC and MQTT development-preview entry contracts.
  - **连接生命周期 / Connection Lifecycle** `/{lang}/api/client-protocols/connection-lifecycle` — 说明 CONNECT 认证、CONNACK、心跳、关闭和恢复边界。 / Covers CONNECT authentication, CONNACK, heartbeat, close, and recovery boundaries.
  - **数据包类型 / Packet Types** `/{lang}/api/client-protocols/packet-types` — 列出当前 Frame Type、方向、支持范围和版本差异。 / Lists current Frame Types, directions, support scope, and version differences.
  - **TCP 二进制协议 / TCP Binary Protocol** `/{lang}/api/client-protocols/tcp-binary` — 定义帧格式、编码、标志位和包边界。 / Defines frame format, encoding, flags, and packet boundaries.
  - **WebSocket JSON-RPC / WebSocket JSON-RPC** `/{lang}/api/client-protocols/json-rpc` — 定义方法、参数、结果、通知和请求关联。 / Defines methods, parameters, results, notifications, and request correlation.
  - **加密与安全 / Encryption & Security** `/{lang}/api/client-protocols/encryption` — 说明握手密钥、负载保护和协议安全约束。 / Covers handshake keys, payload protection, and protocol security constraints.
  - **MQTT / MQTT** `/{lang}/api/client-protocols/mqtt` — MQTT 5 TCP 开发预览：认证、消息、会话、遗嘱和互通。 / MQTT 5 TCP development preview: authentication, messages, sessions, Wills and interop.
    - **认证与 Topic / Authentication and Topics** `/{lang}/api/client-protocols/mqtt/authentication-and-topics` — 配置 UID、Token、设备标识与精确 Topic。 / Configures UIDs, tokens, device flags and exact topics.
    - **消息契约 / Message Contract** `/{lang}/api/client-protocols/mqtt/messages` — 说明原始 payload、幂等、消息属性与提交确认。 / Defines raw payloads, idempotency, message properties and commit acknowledgements.
    - **持久会话与 QoS / Persistent Sessions and QoS** `/{lang}/api/client-protocols/mqtt/sessions-and-qos` — 核对会话恢复、QoS、重复和背压。 / Checks session recovery, QoS, duplicates and backpressure.
    - **遗嘱消息 / Will Messages** `/{lang}/api/client-protocols/mqtt/will` — 说明 Will 配置、触发、取消和当前授权。 / Explains Will setup, triggering, cancellation and current authorization.
    - **HTTP / SDK 互通 / HTTP / SDK Interoperability** `/{lang}/api/client-protocols/mqtt/interop` — 共用 IM 消息，区分 Topic 与 payload 的编码。 / Shares IM messages and distinguishes topic from payload encoding.
    - **部署与排障 / Operations and Troubleshooting** `/{lang}/api/client-protocols/mqtt/operations-and-troubleshooting` — 核对集群配置、逻辑配额和公开诊断信号。 / Checks cluster configuration, logical quotas and public diagnostic signals.
- **公共数据字典 / Shared Dictionaries** `/{lang}/api/dictionaries` — 发布源码校准的 Channel、设备、消息标志与 Reason Code 字典。 / Publishes source-aligned Channel, device, message-flag, and Reason Code dictionaries.
  - **Channel Type / Channel Type** `/{lang}/api/dictionaries/channel-types` — 列出当前 1–13 Channel Type，并标注基础、专用和旧类型边界。 / Lists current Channel Types 1–13 with baseline, specialized, and legacy boundaries.
  - **Device Flag / Device Flag** `/{lang}/api/dictionaries/device-flags` — 列出 APP、WEB、PC、SYSTEM 与 Device Level 冲突策略。 / Lists APP, WEB, PC, SYSTEM, and Device Level conflict policies.
  - **Message Flags / Message Flags** `/{lang}/api/dictionaries/message-flags` — 列出固定 Header 与 Setting 位，并解释持久化、红点、命令、回执和流语义。 / Lists fixed-header and Setting bits for persistence, red dots, commands, receipts, and streams.
  - **Reason Code / Reason Code** `/{lang}/api/dictionaries/reason-codes` — 完整列出当前 0–31 协议枚举并标注使用阶段、重试和可达性。 / Lists the complete current 0–31 protocol enum with stage, retry, and reachability guidance.
- **规范下载 / Specifications** `/{lang}/api/specifications` — 提供校准后、可机器读取的接口与协议规范。 / Provides aligned, machine-readable API and protocol specifications.
  - **OpenAPI / OpenAPI** `/{lang}/api/specifications/openapi` — 在线浏览并下载校准后的 v3 HTTP API 规范。 / Browse and download the aligned v3 HTTP API specification.
  - **JSON-RPC Schema / JSON-RPC Schema** `/{lang}/api/specifications/json-rpc-schema` — 浏览并下载 WebSocket JSON-RPC Schema。 / Browse and download the WebSocket JSON-RPC schema.
  - **协议变更记录 / Protocol Changelog** `/{lang}/api/specifications/protocol-changelog` — 记录破坏性变化、兼容范围和迁移方式。 / Records breaking changes, compatibility ranges, and migrations.
