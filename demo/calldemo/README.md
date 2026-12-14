# 音视频呼叫信令台 Demo (`/calldemo/`)

可视化演示基于 WuKongIM v3 的生产级 **1 对 1 音视频呼叫信令架构**（适用于 WebRTC / TRTC / LiveKit / Agora 等媒体引擎的信令层）：主叫 Alice 发起呼叫时，被叫 Bob 的 **手机端（`device_flag=0`）与电脑端（`device_flag=2`）跨平台同时振铃**；任一端接听或拒接后，内核通过 `sync_once=1` CMD 指令瞬间向另一端下发止振；通话结束或对方离线未接时，持久化通话记录卡片写入单聊历史。

## 核心演示能力

| 场景 | 真实内核机制 |
| --- | --- |
| 呼叫前实时在线探测 | 调用 `POST /user/onlinestatus` 核验被叫在线状态；在线触发振铃，离线立即返回未接并写入离线持久记录 |
| 高频瞬态呼叫信令（`no_persist=1`） | `call.invite`、`call.accept`、`call.reject`、`call.ice`、`call.hangup` 走 `no_persist=1` 瞬态投递，不污染聊天记录 |
| 多端同振与跨端瞬间止振（`sync_once=1`） | System UID 绑定 Bob 的 CMD 指令通道（`/message/cmd/bind`），一端接听后立即下发 `call.stop_ring` 使其他终端秒停响铃 |
| 持久通话记录卡片与离线补齐 | 挂断 / 拒接 / 对方离线时向单聊频道（`channel_type=1`）写入持久通话卡片；重连通过 `/channel/messagesync` 完整同步 |

## 运行

```bash
cd demo/calldemo
npm ci
npm run build
WK_DEMO_API_URL=http://127.0.0.1:5001 npm start
```

打开 **http://127.0.0.1:5188/calldemo/** 即可直接体验双端同振与跨端止振，或在仓库根目录运行 `node demo/start.mjs` 一键启动全部 15 个 Demo。

## 验证

```bash
GOWORK=off go build -o /tmp/wukongim-call-demo ./cmd/wukongim
WK_DEMO_SERVER_BIN=/tmp/wukongim-call-demo node demo/calldemo/test/call.integration.mjs
```
