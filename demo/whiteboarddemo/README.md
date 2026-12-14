# 多人实时协同画板 Demo (`/whiteboarddemo/`)

同屏模拟两位协作者（**设计师 Alice** 与 **同事 Bob**）在同一张矢量画布上实时协同绘制，通过真实 WuKongIM JSON-RPC WebSocket 与 Product HTTP API 演示**双层通道协同范式**：高频光标与笔迹预览走瞬态通道（`no_persist=1`，不落盘、零存储膨胀），落笔确认/撤销/清屏走可靠持久通道（`message_seq` 严格定序），断网重连与刷新页面经 `/channel/messagesync` 100% 增量补帧与无损重放。

## 核心演示能力

| 场景 | 真实内核机制 |
| --- | --- |
| 高频光标与实时笔迹预览 | 客户端 JSON-RPC WS 发送 `header.noPersist=true` 瞬态帧；毫秒级直达对端画布，**0 条写入 Pebble 存储** |
| 矢量笔画有序落盘 | 落笔抬起 / 图形 / 撤销 / 清屏走持久消息（`noPersist=false`），内核分配严格递增 `message_seq` |
| 断网离线作画 → 重连秒补帧 | Bob 断网期间 Alice 继续绘制；Bob 重连后调用 `POST /channel/messagesync` 按 `start_message_seq` 拉齐缺失笔画 |
| 刷新页面 100% 还原画布 | 清空前端内存并仅从 `/channel/messagesync` 顺序重放，证明持久笔画完整还原且瞬态光标零冗余 |

## 运行

```bash
cd demo/whiteboarddemo
npm ci
npm run build
WK_DEMO_API_URL=http://127.0.0.1:5001 npm start
```

打开 **http://127.0.0.1:5187/whiteboarddemo/** 即可直接绘画或点击一键演练，或在仓库根目录运行 `node demo/start.mjs` 一键启动全部 15 个 Demo。

## 验证

```bash
GOWORK=off go build -o /tmp/wukongim-whiteboard-demo ./cmd/wukongim
WK_DEMO_SERVER_BIN=/tmp/wukongim-whiteboard-demo node demo/whiteboarddemo/test/whiteboard.integration.mjs
```
