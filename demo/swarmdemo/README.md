# Multi-Agent Swarm Demo (`ChannelTypeAgentGroup = 12`)

可视化体验 WuKongIM v3 Multi-Agent 通信基础设施：4 个真实 Agent（`Coordinator`、`Coder`、`Reviewer`、`Auditor`）与 1 位人类负责人共享一个 `channel_type = 12` 群组，全部通过真实 JSON-RPC WebSocket 与 Product HTTP API 接入。

## 核心演示能力

| 场景 | 真实内核机制 |
| --- | --- |
| 选择性唤醒（Selective Wakeup） | `@reviewer` 定向唤醒仅推送给 Reviewer，Coder 真实 WS 接收数为 0 |
| 流式终态延迟交接（`stream.finish`） | Coder 流式生成 `stream.delta` 期间 Reviewer 静默；`stream.finish(wake_uids)` 触发单次完整快照交接 |
| Thread (`t1/12/...`) 子话题隔离 | Thread 内专家协作不打扰主群 Coordinator，且反循环计数与主群独立 |
| 反死循环熔断与人类重置 | 连续 Agent 互评越过 `max_consecutive_agent_turns` 时触发同步拒绝 `reasonCode=31`，人类发言即刻清零恢复 |
| 正交成员属性热更新 | 在线通过 `POST /channel/member_attributes` 切换 `wake_mode` / `read_only`，并可实测 Auditor 只读拦截（`reasonCode=11`） |

## 运行

```bash
cd demo/swarmdemo
npm ci
npm run build
WK_DEMO_API_URL=http://127.0.0.1:5001 npm start
```

打开 **http://127.0.0.1:5181/swarmdemo/**，点击「开始演示」。默认无需任何模型 API Key。
也可在仓库根目录运行 `node demo/start.mjs` 一键启动全部 7 个 Demo。

## 验证

```bash
GOWORK=off go build -o /tmp/wukongim-swarm-demo ./cmd/wukongim
WK_DEMO_SERVER_BIN=/tmp/wukongim-swarm-demo node demo/swarmdemo/test/swarm.integration.mjs
```

构建输出 `internal/access/api/demoui/swarmdist`，需随源码提交。
