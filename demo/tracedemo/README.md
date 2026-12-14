# 消息全链路 X 光透视台 Demo (`/tracedemo/`)

面向架构师与运维开发者的实时诊断演示：向 WuKongIM 发送携带 32 位十六进制 `X-WK-Trace-ID` 的真实消息，直接调用内核内置的 `/debug/diagnostics/trace/:trace_id`、`/debug/diagnostics/message`、`/debug/cluster`、`/route/batch` 与 `/top/v1/snapshot`，以横向火焰时间轴可视化还原每一条消息在内核里的真实毫秒/微秒级旅程、命中的逻辑 Raft Slot 与引擎实时脉搏。

## 核心演示能力

| 场景 | 真实内核机制 |
| --- | --- |
| 单条消息全链路火焰时间轴 | `POST /message/send` 注入 `X-WK-Trace-ID` -> `GET /debug/diagnostics/trace/:trace_id` 返回 `replica.leader.queue_wait`、`local_durable`、`quorum_wait`、`channel.append.local`、`message.send_durable` 等真实微秒级阶段 |
| 并发连发 5 条观察批处理落盘 | 并发发送 5 条带独立 TraceID 的消息，直观观察 Group-Commit 批处理落盘（`record_count`）与各自耗时分布 |
| 黑名单前置拦截零落盘证明 | 临时将发送方加入黑名单，发送返回 `reason=4 (ReasonInBlacklist)`；反查 Trace 显示 `events: []`，证明权限闸门在进入 Raft/Pebble 存储路径前即快速拦截 |
| 按 `client_msg_no` / `(channel_key, seq)` 反查 | 直接调用 `GET /debug/diagnostics/message`，演示无 TraceID 时的线上消息精准排障方式 |
| 256 哈希槽 · 逻辑 Raft Slot 与 Top 脉搏 | 调用 `/debug/cluster`、`/route/batch` 与 `/top/v1/snapshot`，实时高亮刚递进 `commit_index` 的 Slot 以及内核吞吐/延迟/内存指标 |

## 运行

推荐从仓库根目录运行 `node demo/start.mjs`（启动器已自动在回环集群中启用 `[observability] debug_api_enable = true` 与 `[diagnostics]`）。

独立运行时确保 `wukongim.toml` 开启回环诊断：

```toml
[observability]
metrics_enable = true
debug_api_enable = true

[diagnostics]
enable = true
sample_rate = 1.0
deep_sample_rate = 1.0
error_sample_rate = 1.0
```

然后启动 Demo 后端：

```bash
cd demo/tracedemo
npm ci
npm run build
WK_DEMO_API_URL=http://127.0.0.1:5001 npm start
```

打开 **http://127.0.0.1:5189/tracedemo/** 即可体验。

## 验证

```bash
GOWORK=off go build -o /tmp/wukongim-trace-demo ./cmd/wukongim
WK_DEMO_SERVER_BIN=/tmp/wukongim-trace-demo node demo/tracedemo/test/trace.integration.mjs
```
