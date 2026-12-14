# 业务指令与静默同步 Demo (`/cmddemo/`)

演示 IM 作为**可靠业务信令与实时状态推送底座**的核心能力：通过 System UID、`SyncOnce` 持久指令队列（`/message/cmd/bind` + `/message/send (sync_once=1)` + `/message/sync` + `/message/syncack`）实时驱动用户 App 订单状态、促销横幅与皮肤配置热更新，**完全不污染聊天列表与未读红点**，并在断网重连后按序追平、ACK 清空不重复触发。

## 核心演示能力

| 场景 | 真实内核机制 |
| --- | --- |
| 静默可靠业务指令（`SyncOnce`） | `POST /message/cmd/bind` 显式绑定指令通道，`POST /message/send` 携带 `sync_once=1` 发送业务指令；在线实时推送，离线可靠排队 |
| 与聊天会话严格隔离 | 实时核验 `POST /conversation/list`：`SyncOnce` 指令绝不产生会话记录、绝不暴露 `____cmd` 内部后缀、绝不增加聊天未读数 |
| 断网积压按序追平 + 游标 ACK | App 离线期间发送的多条指令留存在 CMD 队列，上线后经 `POST /message/sync` 按序回放并调用 `POST /message/syncack` 推进游标清空队列 |
| 三种消息头标志直觉对照 | 同屏对比 `sync_once=1`（可靠不进聊天）、`no_persist=1`（仅在线瞬时脉冲、离线不回放）与普通持久消息（进聊天列表且红点 +1） |

## 运行

```bash
cd demo/cmddemo
npm ci
npm run build
WK_DEMO_API_URL=http://127.0.0.1:5001 npm start
```

打开 **http://127.0.0.1:5186/cmddemo/** 即可自动建联并体验，或在仓库根目录运行 `node demo/start.mjs` 一键启动全部 12 个 Demo。

## 验证

```bash
GOWORK=off go build -o /tmp/wukongim-cmd-demo ./cmd/wukongim
WK_DEMO_SERVER_BIN=/tmp/wukongim-cmd-demo node demo/cmddemo/test/cmd.integration.mjs
```

构建输出 `internal/access/api/demoui/cmddist`，需随源码提交。
