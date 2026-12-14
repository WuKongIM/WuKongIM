# Webhook 风控与离线推送 Demo (`/webhookdemo/`)

可视化体验 WuKongIM v3 完整 Webhook 业务接入链路：同步发送前内容审核与脱敏改写（`msg.before_send`）、HMAC-SHA256 签名验签、已提交审计（`msg.notify`）、离线推送候选与幂等 Outbox（`msg.offline`），以及结构化上下线状态事件（`user.session.status`）。

## 核心演示能力

| 场景 | 真实内核机制 |
| --- | --- |
| 同步放行 / 脱敏改写 / 业务码拒绝 | `msg.before_send` 在持久化提交前同步返回 `{"allow":true}`、`{"allow":true,"payload":"..."}` 或 `{"allow":false,"reason_code":200}`，改写同时生效于实时投递与持久历史，拒绝消息不入历史 |
| HMAC-SHA256 签名验签 | 每次回调实时核验 `X-WK-Timestamp` 与 `X-WK-Signature`（`sha256=HMAC(secret, ts + "." + rawBody)`），伪造签名直接 401 拦截 |
| 离线推送闭环与幂等 Outbox | 收件人 Bob 切至“锁屏离线”后，发送消息触发真实 `msg.offline`，按 `msg.offline:<message_id>:<uid>` 幂等写入 Outbox 并弹出模拟锁屏推送；点击「解锁上线」或锁屏通知重连时均自动调用 `/channel/messagesync` 同步离线期间历史消息 |
| 结构化会话状态回调 | 启用 `user.session.status`，实时观察 Bob/Alice 上下线、`device_online_count` 与 `close_reason` |
| 共享集群无串扰隔离 | 非本 Demo 频道的 `msg.before_send` 请求亚毫秒直通 `{"allow":true}`，不影响其他演示场景 |

## 运行

推荐直接从仓库根目录执行 `node demo/start.mjs`，启动器会自动配置 `[webhook]` 与 `[webhook.before_send]` 并共享 HMAC 密钥。

独立运行时，在 `wukongim.toml` 中配置：

```toml
[webhook]
http_addr = "http://127.0.0.1:5183/webhookdemo/hook"
secret = "demo-webhook-secret"
focus_events = ["msg.notify", "msg.offline", "user.session.status"]
msg_notify_batch_max_wait = "100ms"
online_status_batch_max_wait = "150ms"

[webhook.before_send]
enabled = true
http_addr = "http://127.0.0.1:5183/webhookdemo/before-send"
secret = "demo-webhook-secret"
timeout = "500ms"
on_timeout = "allow"
on_error = "allow"
max_in_flight = 64
```

再启动演示后端：

```bash
cd demo/webhookdemo
npm ci
npm run build
WK_DEMO_API_URL=http://127.0.0.1:5001 WK_DEMO_WEBHOOK_SECRET=demo-webhook-secret npm start
```

打开 **http://127.0.0.1:5183/webhookdemo/** 即可自动建立演示会话并体验。

## 验证

```bash
GOWORK=off go build -o /tmp/wukongim-webhook-demo ./cmd/wukongim
WK_DEMO_SERVER_BIN=/tmp/wukongim-webhook-demo node demo/webhookdemo/test/webhook.integration.mjs
```

构建输出 `internal/access/api/demoui/webhookdist`，需随源码提交。
