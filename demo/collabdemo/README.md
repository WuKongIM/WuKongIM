# 团队协同与消息演化 Demo (`/collabdemo/`)

模拟飞书 / Slack 团队协作群，通过真实 WuKongIM Product HTTP API 与 JSON-RPC WebSocket 演示**消息发出后的持续演化能力**：原生派生话题讨论串（Thread `t1/2/...`）、带并发乐观锁的原地编辑与游标增量同步（`/message/update` + `/channel/messageupdates`），以及挂载在原消息上的事件轨表态/审批状态（`/message/event` `stream.snapshot` 实时推送 + `include_event_meta=1` 离线恢复）。

## 核心演示能力

| 场景 | 真实内核机制 |
| --- | --- |
| 原地编辑与游标增量同步 | `POST /message/update` 提交新版本载荷，接收端通过 `/channel/messageupdates` 携带 `update_cursor` 增量拉取修订版本 |
| 并发编辑乐观锁冲突 | 传入过期 `expected_version` 时，内核返回 `409 version_conflict`，防止后写静默覆盖先写 |
| 原生派生话题串（Thread） | `POST /message/send` 携带 `thread_root_message_id` 派生 `t1/2/<channel>/<root_id>`（`channel_type=13`），`/channel/thread/summaries` 聚合回复数与最新回复 |
| 消息事件轨（表情表态与确认状态） | `POST /message/event` 以 `stream.snapshot` 维护命名轨道（`reactions`、`approval`），不产生主群刷屏消息，离线重连随 `/channel/messagesync`（`include_event_meta=1`）完整恢复 |

## 运行

```bash
cd demo/collabdemo
npm ci
npm run build
WK_DEMO_API_URL=http://127.0.0.1:5001 npm start
```

打开 **http://127.0.0.1:5184/collabdemo/** 即可自动建联并体验，或在仓库根目录运行 `node demo/start.mjs` 一键启动全部 12 个 Demo。

## 验证

```bash
GOWORK=off go build -o /tmp/wukongim-collab-demo ./cmd/wukongim
WK_DEMO_SERVER_BIN=/tmp/wukongim-collab-demo node demo/collabdemo/test/collab.integration.mjs
```

构建输出 `internal/access/api/demoui/collabdist`，需随源码提交。
