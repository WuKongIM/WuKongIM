# 多端协同与互踢 Demo (`/multidevicedemo/`)

一屏模拟同一用户（Alice）的 **5 个独立终端**（APP 主设备 A/B、PC 桌面端、WEB 标签 1/2）与好友 Bob，全部通过真实 JSON-RPC WebSocket 与 WuKongIM Product HTTP API 交互，直观验证多端同步、同类互斥、跨端共存、精准踢下线与全局禁言。

## 核心演示能力

| 场景 | 真实内核机制 |
| --- | --- |
| 跨平台共存 & Slave 多标签共存 | `APP (0)`、`PC (2)`、`WEB (1)` 跨类共存；`WEB` 使用 `device_level=0 (Slave)` 支持多标签同时在线 |
| 多端收发、离线补齐与跨端未读清零 | 好友发消息实时扇出至全部在线端；任一端发言自动回显至其他端；任意设备模拟离线或被踢后重新上线时自动调用 `/channel/messagesync` 补齐离线期间历史消息；调用 `/conversations/clearUnread` 跨端同步未读数 |
| 同类 Master 顶号互踢 | `APP-2 (device_flag=0, device_level=1)` 登录后，WuKongIM Presence Authority 立即向 `APP-1` 下发 `DISCONNECT(reasonCode=12, reason="presence_conflict")` 并关闭连接 |
| 按 `session_id` 仅踢单次会话 | 调用 `POST /user/device_quit`（仅传 `session_id` + 自定义 `reason_code`/`reason`）断开单会话但保留持久化 Token，重连立即恢复 |
| 按 `device_id` 吊销单设备凭据 | 调用 `POST /user/device_quit`（传 `device_id`）写入空 Token 吊销墓碑并踢出该设备，旧 Token 重连返回 `ReasonAuthFail`，需重新签发 |
| 全局用户禁言与全端强退 | `POST /user/send_ban` 开启全局禁言（发送返回 `ReasonSendBan=25`，仍可接收）；`device_flag=-1` 清空全部凭据并踢出所有终端 |

## 运行

```bash
cd demo/multidevicedemo
npm ci
npm run build
WK_DEMO_API_URL=http://127.0.0.1:5001 npm start
```

打开 **http://127.0.0.1:5182/multidevicedemo/** 即可自动建立多端会话并体验。
也可在仓库根目录运行 `node demo/start.mjs` 一键启动全部 Demo。

## 验证

```bash
GOWORK=off go build -o /tmp/wukongim-multidevice-demo ./cmd/wukongim
WK_DEMO_SERVER_BIN=/tmp/wukongim-multidevice-demo node demo/multidevicedemo/test/multidevice.integration.mjs
```

构建输出 `internal/access/api/demoui/multidevicedist`，需随源码提交。
