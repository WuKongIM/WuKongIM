# 群治理与隐私边界 Demo (`/groupguarddemo/`)

一屏模拟企业群 / 社群管理员控制台（群主 Alice、老成员 Bob、新成员 Charlie），通过真实 WuKongIM Product HTTP API 与 JSON-RPC WebSocket 演示**新成员历史隔离（JoinSeq）、清空记录不复活（DeletedToSeq）、公告模式白名单、全群禁言、拉黑踢人与群封禁**等核心治理能力。

## 核心演示能力

| 场景 | 真实内核机制 |
| --- | --- |
| 新成员入群历史隔离 | `POST /channel/subscriber_add` 为新成员记录 `JoinSeq` 可见性水位；`/channel/messagesync` 严格只返回入群后的消息，绝不泄露入群前历史 |
| 清空会话记录不复活 | `POST /conversations/delete` 推进成员的 `DeletedToSeq` 水位；刷新或离线重连拉取历史时，已清空消息不会幽灵复活 |
| 公告模式（仅白名单发言） | `POST /channel/whitelist_add` 将群主加入白名单后，非白名单成员发消息被内核拒绝（`ReasonNotInWhitelist=13`），群主畅通 |
| 全群禁言与群封禁 | `POST /channel/send_ban` 开启全群禁言（`ReasonSendBan=25`）；`POST /channel/info`（`ban=1`）封禁频道（`ReasonBan=19`） |
| 拉黑与解封 | `POST /channel/blacklist_add` 拉黑成员后发消息返回 `ReasonInBlacklist=4`，移出黑名单立即恢复 |

## 运行

```bash
cd demo/groupguarddemo
npm ci
npm run build
WK_DEMO_API_URL=http://127.0.0.1:5001 npm start
```

打开 **http://127.0.0.1:5185/groupguarddemo/** 即可自动建联并体验，或在仓库根目录运行 `node demo/start.mjs` 一键启动全部 12 个 Demo。

## 验证

```bash
GOWORK=off go build -o /tmp/wukongim-groupguard-demo ./cmd/wukongim
WK_DEMO_SERVER_BIN=/tmp/wukongim-groupguard-demo node demo/groupguarddemo/test/groupguard.integration.mjs
```

构建输出 `internal/access/api/demoui/groupguarddist`，需随源码提交。
