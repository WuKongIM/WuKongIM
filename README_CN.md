<p align="center">
  <a href="https://demo.githubim.com/?lang=zh-CN">
    <img src="./resources/readme/wukongim-hero.webp" alt="WuKongIM — 一个二进制，撑起整个实时通信底座" width="100%">
  </a>
</p>

<h2 align="center">一个二进制，撑起整个实时通信底座。</h2>

<p align="center">
  自托管开源实时通信引擎，覆盖 <strong>即时聊天、AI 流式回复、Agent 协作、在线客服、直播弹幕与 IoT</strong>。<br>
  内置 Pebble 存储、256 哈希槽 Raft 集群与可观测控制台——<strong>无需 MySQL、Redis、Kafka 或 Etcd。</strong>
</p>

<p align="center">
  <a href="https://github.com/WuKongIM/WuKongIM/releases/tag/v3.4.6"><img src="https://img.shields.io/badge/release-v3.4.6-2EA44F?style=flat-square" alt="v3.4.6"></a>
  <a href="https://github.com/WuKongIM/WuKongIM/stargazers"><img src="https://img.shields.io/github/stars/WuKongIM/WuKongIM?style=flat-square&color=FF7E52&logo=github" alt="GitHub Stars"></a>
  <a href="./go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+"></a>
  <a href="https://pkg.go.dev/github.com/WuKongIM/WuKongIM"><img src="https://pkg.go.dev/badge/github.com/WuKongIM/WuKongIM.svg" alt="Go Reference"></a>
  <a href="https://goreportcard.com/report/github.com/WuKongIM/WuKongIM"><img src="https://goreportcard.com/badge/github.com/WuKongIM/WuKongIM?style=flat-square" alt="Go Report Card"></a>
  <a href="https://app.codecov.io/gh/WuKongIM/WuKongIM"><img src="https://codecov.io/gh/WuKongIM/WuKongIM/graph/badge.svg?style=flat-square" alt="Codecov"></a>
  <a href="https://docs.githubim.com/zh/server/deployment/docker/"><img src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?style=flat-square&logo=docker&logoColor=white" alt="Docker 多架构镜像"></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue?style=flat-square" alt="Apache 2.0"></a>
  <a href="https://demo.githubim.com/?lang=zh-CN"><img src="https://img.shields.io/badge/%E5%9C%A8%E7%BA%BF%20Demo-15%20%E5%A4%A7%E5%9C%BA%E6%99%AF-FF6B42?style=flat-square" alt="15 大在线 Demo"></a>
  <a href="https://docs.githubim.com/zh/server/benchmarks/"><img src="https://img.shields.io/badge/%E6%80%A7%E8%83%BD%E5%9F%BA%E5%87%86-v3.4.5%20%E5%AE%9E%E6%B5%8B%E5%85%AC%E8%AF%81-0E8A16?style=flat-square" alt="v3.4.5 公证性能基准"></a>
</p>

<p align="center">
  <a href="https://demo.githubim.com/?lang=zh-CN"><strong>在线体验 15 大 Demo ↗</strong></a> ·
  <a href="https://docs.githubim.com/zh/server/benchmarks/"><strong>性能基准 (v3.4.5) ↗</strong></a> ·
  <a href="#30-秒快速上手">快速上手</a> ·
  <a href="#为什么选择-wukongim">核心架构</a> ·
  <a href="https://docs.githubim.com/zh/">开发者文档</a> ·
  <a href="https://docs.githubim.com/v3">v3.0.0 发布页</a>
</p>

<p align="center">
  <a href="./README.md">English</a> ·
  <strong>简体中文</strong> ·
  <a href="./docs/i18n/README.zh-TW.md">繁體中文</a> ·
  <a href="./docs/i18n/README.ja.md">日本語</a> ·
  <a href="./docs/i18n/README.ko.md">한국어</a> ·
  <a href="./docs/i18n/README.es.md">Español</a> ·
  <a href="./docs/i18n/README.pt-BR.md">Português</a> ·
  <a href="./docs/i18n/README.ru.md">Русский</a>
</p>

> [!TIP]
> - **正在用 AI 编程工具（Claude Code、Codex、Cursor）开发？** 一键安装官方 Skill（`npx skills add WuKongIM/WuKongIM --skill wukongim-dev`），执行 `wukongim dev` 秒级拉起 256 哈希槽单节点集群沙盒，或直接提供 [`llms.txt`](https://docs.githubim.com/llms.txt) 与 [AI 编程接入指南](https://docs.githubim.com/zh/guide/integration/ai-agents/)。
> - **WuKongIM v3.0.0 正式版已发布。** 从 v2 或早期 v3 beta 升级？请先阅读[升级与离线迁移指南](https://docs.githubim.com/zh/server/operations/upgrade-and-migration/)（内置 `wkcli migrate` 离线核验迁移工具）。

---

## 真实场景实拍

打开 **[demo.githubim.com](https://demo.githubim.com/?lang=zh-CN)**，零安装、无需大模型 API Key，在浏览器中直接体验运行在真实 WuKongIM 集群上的 **15 大完整场景**。点击任意截图即可直达在线演示。

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/streamdemo/?lang=zh-CN"><img src="./resources/readme/stream-demo.webp" alt="AI 流式回复 Demo 实拍" width="100%"></a><br>
      <strong>AI 流式回复</strong> · <a href="https://demo.githubim.com/streamdemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/streamdemo/README.md">源码</a><br>
      经真实可靠通道逐段推送大模型输出，原生支持生成中断取消、异常边界与断线历史恢复。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/agentdemo/?lang=zh-CN"><img src="./resources/readme/agent-demo.webp" alt="Agent 工具调用与人机确认 Demo 实拍" width="100%"></a><br>
      <strong>Agent 任务助手</strong> · <a href="https://demo.githubim.com/agentdemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/agentdemo/README.md">源码</a><br>
      工具调用轨迹、高敏操作人工确认卡片、随时暂停与取消——多端实时同步、全链路持久化留痕。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/supportdemo/?lang=zh-CN"><img src="./resources/readme/support-demo.webp" alt="在线客服 AI 接待与人工接管 Demo 实拍" width="100%"></a><br>
      <strong>在线客服工作台</strong> · <a href="https://demo.githubim.com/supportdemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/supportdemo/README.md">源码</a><br>
      AI 先行接待并一键平滑转交人工坐席，完整保留访客上下文，清晰隔离多访客会话。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/livedemo/?lang=zh-CN"><img src="./resources/readme/live-demo.webp" alt="直播新品发布会弹幕 Demo 实拍" width="100%"></a><br>
      <strong>直播弹幕与互动</strong> · <a href="https://demo.githubim.com/livedemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/livedemo/README.md">源码</a><br>
      高并发瞬时弹幕、点赞爆发、主播置顶公告、房间禁言治理与断线最新快照恢复。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/mqttdemo/?lang=zh-CN"><img src="./resources/readme/mqtt-demo.webp" alt="MQTT 5 智能门店物联网与 IM 互通 Demo 实拍" width="100%"></a><br>
      <strong>MQTT 5 智能门店（IoT × IM）</strong> · <a href="https://demo.githubim.com/mqttdemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/mqttdemo/README.md">源码</a><br>
      冷柜告警、远程制冷指令、QoS 1 执行回执、离线会话积压恢复，与门店 IM 同事无缝互通。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/demo/?lang=zh-CN"><img src="./resources/readme/chat-demo.jpg" alt="单聊与群聊即时通信 Demo 实拍" width="100%"></a><br>
      <strong>单聊与群聊</strong> · <a href="https://demo.githubim.com/demo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/chatdemo/README.md">源码</a><br>
      频道内严格有序投递、消息编辑、多设备同步与离线历史拉取（同步适配<a href="./resources/readme/chat-demo-mobile-cn.webp">移动端布局</a>）。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/swarmdemo/?lang=zh-CN"><img src="./resources/readme/swarm-demo.webp" alt="Multi-Agent 蜂群协作 Demo 实拍" width="100%"></a><br>
      <strong>Multi-Agent 蜂群协作</strong> · <a href="https://demo.githubim.com/swarmdemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/swarmdemo/README.md">源码</a><br>
      多智能体群组（<code>ChannelType 12</code>）定向唤醒、<code>stream.finish</code> 终态交接、Thread 子话题隔离与反死循环熔断。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/multidevicedemo/?lang=zh-CN"><img src="./resources/readme/multidevice-demo.webp" alt="多端协同与互踢 Demo 实拍" width="100%"></a><br>
      <strong>多端协同与互踢</strong> · <a href="https://demo.githubim.com/multidevicedemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/multidevicedemo/README.md">源码</a><br>
      手机 / 电脑 / 多标签 Web 跨端共存与实时同步、同端顶号互踢、按会话或设备精准吊销与重连历史补齐。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/webhookdemo/?lang=zh-CN"><img src="./resources/readme/webhook-demo.webp" alt="Webhook 风控与离线推送 Demo 实拍" width="100%"></a><br>
      <strong>Webhook 风控与离线推送</strong> · <a href="https://demo.githubim.com/webhookdemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/webhookdemo/README.md">源码</a><br>
      HMAC-SHA256 验签、<code>msg.before_send</code> 同步脱敏改写与拦截、<code>msg.offline</code> 幂等锁屏推送与会话状态回调。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/collabdemo/?lang=zh-CN"><img src="./resources/readme/collab-demo.webp" alt="团队协同与消息演化 Demo 实拍" width="100%"></a><br>
      <strong>团队协同与消息演化</strong> · <a href="https://demo.githubim.com/collabdemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/collabdemo/README.md">源码</a><br>
      带 <code>409</code> 乐观锁保护的原地编辑与游标增量同步、原生派生话题串（<code>t1/2</code> Thread）与事件轨表态/审批状态。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/groupguarddemo/?lang=zh-CN"><img src="./resources/readme/groupguard-demo.webp" alt="群治理与隐私边界 Demo 实拍" width="100%"></a><br>
      <strong>群治理与隐私边界</strong> · <a href="https://demo.githubim.com/groupguarddemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/groupguarddemo/README.md">源码</a><br>
      <code>JoinSeq</code> 新成员入群历史隔离、<code>DeletedToSeq</code> 清空记录不复活、公告模式白名单、全群禁言、拉黑与群封禁。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/cmddemo/?lang=zh-CN"><img src="./resources/readme/cmd-demo.webp" alt="业务指令与静默同步 CMD Demo 实拍" width="100%"></a><br>
      <strong>业务指令与静默同步（CMD）</strong> · <a href="https://demo.githubim.com/cmddemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/cmddemo/README.md">源码</a><br>
      System UID <code>sync_once=1</code> 可靠业务指令、断网积压按序追平 + ACK、<code>no_persist=1</code> 瞬时对比与零聊天列表污染。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/whiteboarddemo/?lang=zh-CN"><img src="./resources/readme/whiteboard-demo.webp" alt="多人实时协同画板 Demo 实拍" width="100%"></a><br>
      <strong>多人实时协同画板</strong> · <a href="https://demo.githubim.com/whiteboarddemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/whiteboarddemo/README.md">源码</a><br>
      双层通道协同范式：<code>no_persist=1</code> 高频光标与虚线预览（0 落盘）+ <code>message_seq</code> 矢量笔画持久定序、断网补帧与刷新 100% 还原。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/calldemo/?lang=zh-CN"><img src="./resources/readme/call-demo.webp" alt="音视频呼叫信令台 Demo 实拍" width="100%"></a><br>
      <strong>音视频呼叫信令台</strong> · <a href="https://demo.githubim.com/calldemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/calldemo/README.md">源码</a><br>
      生产级 WebRTC/VoIP 信令范式：<code>/user/onlinestatus</code> 在线探测、手机/电脑双端同振（<code>no_persist=1</code>）、一端接听他端秒止振（<code>sync_once=1</code>）与持久通话记录卡片。
    </td>
  </tr>
  <tr>
    <td colspan="2" valign="top">
      <a href="https://demo.githubim.com/tracedemo/?lang=zh-CN"><img src="./resources/readme/trace-demo.webp" alt="消息全链路 X 光透视台 Demo 实拍" width="100%"></a><br>
      <strong>消息全链路 X 光透视台</strong> · <a href="https://demo.githubim.com/tracedemo/?lang=zh-CN">在线体验 ↗</a> · <a href="./demo/tracedemo/README.md">源码</a><br>
      注入 32 位十六进制 <code>X-WK-Trace-ID</code>，直连回环 <code>/debug/diagnostics/trace</code> 可视化微秒级 Pebble WAL 落盘与 Quorum 火焰条、并发合批（Group-Commit）、黑名单前置零落盘拦截证明（<code>reason=4</code>）、<code>client_msg_no</code> 无 TraceID 反查、元数据 Raft Slot 与 <code>/top/v1/snapshot</code> 实时引擎脉搏。
    </td>
  </tr>
</table>

---

## 为什么选择 WuKongIM？

做实时通信通常面临两难：要么长期支付按 MAU 计费且数据受限的商业云 IM 账单；要么自己拼装 MySQL + Redis + Kafka + Etcd + 离线同步服务 + 监控体系，把大量精力耗在跨组件一致性和运维胶水上。

**WuKongIM 将整个实时消息内核收拢为一个开源、自托管的 Go 二进制。**

<p align="center">
  <img src="./resources/readme/architecture-cn.svg" alt="WuKongIM v3 单二进制架构总览 — 零外部中间件依赖" width="100%">
</p>

### 为生产尺度原生设计

| 核心维度 | 开箱即得的能力 |
| --- | --- |
| **零外部中间件依赖** | 内置 Pebble 消息与元数据存储、Raft 日志复制和在线备份恢复，告别数据库、缓存与消息队列拼装。 |
| **统一集群模型（1 → N）** | 单节点即**单节点集群**，与多节点生产集群走完全相同的 256 哈希槽 Raft 路径，支持在线扩缩容与槽位迁移。 |
| **十万人超大群架构** | 多核 `gnet` 异步网关、有界队列与背压保护、持久化 Channel Authority Promise，保障高并发下的有序投递与离线同步。 |
| **AI 原生与多协议融合** | 支持 WKProto（TCP / WS / WSS）、JSON-RPC、持久化 AI 流式消息（`POST /message/event`）、MQTT 5（预览）、HTTP API 与同步 `before_send` 拦截回调。 |
| **可扩展、看得见的运维** | 沙箱热加载 `.wkp` 插件、内嵌 Web Manager、嵌入式 Prometheus、统一命令行 `wkcli`（`top` / `bench` / `db` / `migrate`）与只读运维 MCP。 |
| **100% 自主可控** | Apache 2.0 协议商用友好；产品界面、账号体系、业务权限与消息数据完全掌握在你自己手中。 |

### 阿里云真实集群性能实测（`v3.4.5`）

<p align="center">
  <a href="https://docs.githubim.com/zh/server/benchmarks/">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="./docs/images/benchmarks/benchmark-overview-dark.svg">
      <source media="(prefers-color-scheme: light)" srcset="./docs/images/benchmarks/benchmark-overview-light.svg">
      <img src="./docs/images/benchmarks/benchmark-overview-dark.svg" alt="WuKongIM v3.4.5 阿里云真实集群公证性能基准" width="100%">
    </picture>
  </a>
</p>

<p align="center">
  <a href="https://docs.githubim.com/zh/server/benchmarks/">
    <img src="./docs/images/benchmarks/shot-1m-connections.webp" alt="WuKongIM v3.4.5 内置 Web Manager 运维台与百万连接终端实拍" width="100%">
  </a><br>
  <sub>▶ 阿里云同可用区 7 机隔离实拍（3 × 16 vCPU / 62 GiB / 1024 GiB ESSD PL2 + 4 台独立压测机）。点击观看集群分屏实录视频与按日活采购清单。</sub>
</p>

| 选型核心指标 | 阿里云真实集群实测结果（`v3.4.5`） |
| --- | --- |
| **真实并发长连接** | **`1,000,000` TCP 在线**（单机 `333,333` · 心跳 CPU 仅 `6.2%`）& **`300,000` WebSocket** —— 全程 `0` 错误 |
| **集群持续消息吞吐** | **`35,000.0 条/秒`**（3 副本强一致 `fsync` 落盘，1 KiB 高熵载荷；极限 `42,444.8/s`）· **`94,557.9 条/秒`**（`no_persist=1` 纯内存信令/弹幕） |
| **端到端投递延迟** | **`11.0 ms` `RECV P99`** —— Raft 多数派确认后内存直推 Socket，**0 丢消息** |
| **十万人大群与 Agent 隔离** | 10 万人超大群峰值扇出 **`12,220.0 RECV/s`** 期间，同集群 1v1 私聊 P99 仅波动 **`+18.9 ms`**；`AgentGroup` 按需唤醒砍掉 **`98.0%`** 无效广播 |
| **`kill -9` 秒级自愈与成本** | 强杀主节点 **`4.6 秒`**自动选主恢复、**已确认消息 0 丢失**；单二进制省去 MySQL/Redis/Kafka，同日活服务器账单**直降 55%+** |

> 观看 **集群真机分屏实录视频**、查阅**按日活（DAU）服务器采购速查表**，或花约 ¥25 按量云成本 30 分钟亲自复现：[性能基准与选型](https://docs.githubim.com/zh/server/benchmarks/) · [实测图表与截图](https://docs.githubim.com/zh/server/benchmarks/results/) · [30 分钟复现指南](https://docs.githubim.com/zh/server/benchmarks/reproduce/) · [原始防伪证据包（`.tar.zst`）](https://docs.githubim.com/benchmarks/public-bench-v3.4.5.tar.zst)

---

## 30 秒快速上手

任选一种方式，立即拉起一套完整的 **256 哈希槽单节点集群**（内置 Manager 控制台与聊天 Demo）：

### 方式一：Linux 官方软件源（APT / DNF）

支持 **Ubuntu 24.04、Debian 13、Rocky Linux 9、AlmaLinux 9 与 RHEL 9**（`amd64/x86_64`），离线签名校验，无需安装 Go。

```bash
# Ubuntu / Debian（Rocky / Alma / RHEL 9 见下方展开）
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo apt update && sudo apt install -y wukongim

# 初始化安全配置（请保存仅打印一次的 Manager 密码）、启动并检查就绪
sudo wukongim init
sudo systemctl enable --now wukongim
curl --fail http://127.0.0.1:5001/readyz
```

返回 `{"ready":true}` 后，打开 **聊天 Demo** `http://127.0.0.1:5001/demo/?lang=zh` 与 **Manager 控制台** `http://127.0.0.1:5301`。

<details>
<summary><strong>Rocky / Alma / RHEL 9 安装命令与远程 SSH 隧道</strong></summary>

```bash
# Rocky Linux / AlmaLinux / RHEL 9
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo dnf -y --disablerepo='*' --enablerepo=wukongim-stable makecache --refresh
sudo dnf install -y wukongim
sudo wukongim init && sudo systemctl enable --now wukongim
```

初始化配置默认监听本机回环地址；在本地电脑访问远程服务器时，建立 SSH 端口转发：

```bash
ssh -N -L 5001:127.0.0.1:5001 -L 5200:127.0.0.1:5200 -L 5301:127.0.0.1:5301 user@server-ip
```

更多细节见 [Linux 部署文档](https://docs.githubim.com/zh/server/deployment/linux/) 与 [多节点集群部署](https://docs.githubim.com/zh/server/deployment/multi-node/)。

</details>

### 方式二：Docker 多架构部署（`amd64 / arm64`）

GHCR、Docker Hub 与阿里云容器镜像服务三仓同摘要发布，内置可选嵌入式 Prometheus。

```bash
cat > wukongim.toml <<'EOF'
[node]
id = 1
data_dir = "/var/lib/wukongim"
[api]
listen_addr = "0.0.0.0:5001"
[manager]
listen_addr = "0.0.0.0:5301"
auth_on = true
jwt_secret = "replace-with-a-random-64-character-secret-before-production-use!"
users = [{ username = "admin", password = "change-me-now", permissions = [{ resource = "*", actions = ["*"] }] }]
EOF

# 中国大陆推荐阿里云镜像；海外可使用 ghcr.io/wukongim/wukongim:3.0.0
docker run -d --name wukongim --restart unless-stopped \
  -p 127.0.0.1:5001:5001 -p 5100:5100 -p 5200:5200 -p 127.0.0.1:5301:5301 \
  -v "$PWD/wukongim.toml:/etc/wukongim/wukongim.toml:ro" \
  -v wukongim-data:/var/lib/wukongim \
  registry.cn-shanghai.aliyuncs.com/wukongim/wukongim:3.0.0
```

> Linux 宿主机挂载配置权限（非 root 用户 `10001:10001`）与 Docker Compose 配置见 [Docker 部署文档](https://docs.githubim.com/zh/server/deployment/docker/)。

<details>
<summary><strong>方式三：本机源码一键拉起全部 15 大 Demo</strong></summary>

需要 **Go 1.26+、Node.js 22.12+（或 20.19+）与 npm**（内置模拟模型，无需大模型 API Key）：

```bash
git clone https://github.com/WuKongIM/WuKongIM.git
cd WuKongIM
node demo/start.mjs
```

自动启动本机 256 哈希槽单节点集群与全部 15 个 Demo 后端，就绪后自动打开首页。无浏览器环境可加 `--no-open`，按 `Ctrl+C` 一键停止。详情见[启动器指南](./demo/README.md)。

</details>

---

## 10 行代码，接入你的第一条实时消息

WuKongIM 与你的业务系统彻底解耦：业务后端负责登录鉴权并调用 **WuKongIM HTTP API**，客户端通过官方 SDK 直连 **WuKongIM 网关**。

**1. 前端连接并接收普通消息与 AI 流式分片（`easyjssdk`）**

```ts
import { WKIM, WKIMChannelType, WKIMEvent } from 'easyjssdk';

// 由你自己的已鉴权业务后端下发 { uid, token, websocketUrl }
const im = WKIM.init(bootstrap.websocketUrl, {
  uid: bootstrap.uid,
  token: bootstrap.token,
  deviceFlag: 1,
});

im.on(WKIMEvent.Message, (msg) => console.log('收到消息:', msg.payload));
im.on(WKIMEvent.CustomEvent, (ev) => console.log('AI 流式分片:', ev));

await im.connect();
await im.send('bob', WKIMChannelType.Person, { type: 1, content: 'Hello from WuKongIM!' });
```

**2. 业务后端通过 HTTP API 实时推送**

```bash
# 为用户签发连接凭据（仅限可信后端调用）
curl -fsS -X POST http://127.0.0.1:5001/user/token \
  -H 'Content-Type: application/json' \
  -d '{"uid":"bob","token":"bob-token","device_flag":1,"device_level":1}'

# 向用户实时发送持久化消息（payload 为 {"type":1,"content":"Hello from WuKongIM!"} 的 Base64）
curl -fsS -X POST http://127.0.0.1:5001/message/send \
  -H 'Content-Type: application/json' \
  -d '{"from_uid":"alice","channel_id":"bob","channel_type":1,"payload":"eyJ0eXBlIjoxLCJjb250ZW50IjoiSGVsbG8gZnJvbSBXdUtvbmdJTSEifQ=="}'
```

> [!IMPORTANT]
> 请务必将 WuKongIM HTTP API 部署在可信业务后端或鉴权网关之后，不要直接暴露给公网客户端。搭配离线恢复、会话列表与推送的完整前后端协作见 [WuKongEasySDK 完整能力接入](https://docs.githubim.com/zh/sdk/easy/full-capabilities/)。

### 官方多端 SDK

> 两套 SDK 连接同一套 WuKongIM 集群，**共享 100% 相同的服务端能力**（持久化、离线同步、会话/未读、十万人大群、多端互踢、Webhook 推送与 AI 流式）。差别仅在于客户端封装厚度，**新项目默认推荐 `WuKongEasySDK`**。

| SDK | 定位与封装边界 | 支持平台 |
| --- | --- | --- |
| [**WuKongEasySDK**](https://docs.githubim.com/zh/sdk/easy/)（**推荐首选**） | 薄封装通信层：只管连接、收发与实时事件，不侵入应用自有存储与状态管理；搭配 HTTP API 使用全部服务端能力 | Web · iOS · Android · Flutter · Python · Rust · C# · C++ |
| [**WuKongIMSDK**](https://docs.githubim.com/zh/sdk/wukongim/)（可选） | 全托管状态层（WKProto）：在连接之上内置本地消息库、会话列表、未读计数与同步回调 | Android · iOS · JavaScript / Web · Flutter · HarmonyOS |

---

## 看得见的集群运维

每个 `wukongim` 二进制都内置 **Manager 运维控制台**（强制 JWT / RBAC 鉴权），将多节点状态、256 哈希槽分布、嵌入式 Prometheus 监控、热路径诊断、在线槽位迁移与集群备份收拢于同一界面。

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="./resources/readme/manager-cluster-cn.webp"><img src="./resources/readme/manager-cluster-cn.webp" alt="WuKongIM Manager 展示运行正常的 3 节点 Raft 集群" width="100%"></a><br>
      <strong>3 节点集群状态与生命周期</strong> — 实时节点健康、Controller 主从角色与在线槽位迁入/迁出。
    </td>
    <td width="50%" valign="top">
      <a href="./resources/readme/manager-slots-cn.webp"><img src="./resources/readme/manager-slots-cn.webp" alt="WuKongIM Manager 展示 256 哈希槽在 3 副本中的分布与日志高度" width="100%"></a><br>
      <strong>256 哈希槽与 Raft 法定人数</strong> — 副本集合、主节点分布、同步状态与日志提交/应用高度一目了然。
    </td>
  </tr>
</table>

[安全与访问控制](https://docs.githubim.com/zh/server/configuration/security/) · [备份与恢复](https://docs.githubim.com/zh/server/operations/backup-and-restore/) · [架构说明](https://docs.githubim.com/zh/server/architecture/) · [运维工具与 `wkcli`](https://docs.githubim.com/zh/server/tools/) · [性能排查手册](./docs/development/PERF_TRIAGE.md)

---

## 生产应用案例

### 唐僧叨叨 · TangSengDaoDao

基于 WuKongIM 构建的开源私有化即时通讯产品，覆盖 **iOS、Android、Web、Windows、macOS 与 Ubuntu Linux** 全平台客户端。WuKongIM 承担底层长连接、路由投递与消息持久化，唐僧叨叨专注打造完整的企业聊天、联系人、群组与协作体验。

[产品官网 ↗](https://tsdaodao.com/) · [开源代码与架构说明 ↗](https://github.com/TangSengDaoDao/TangSengDaoDaoServer)

---

## 源码构建与贡献

仓库固定使用 **Go 1.26.12**，开发前请阅读[配置与启动指南](https://docs.githubim.com/zh/server/configuration/)、[仓库约定](./AGENTS.md)与 [CI 指南](./docs/development/CI.md)。

```bash
GOWORK=off go build ./cmd/wukongim ./cmd/wkcli
GOWORK=off go test ./cmd/... ./internal/... ./pkg/... ./scripts/... ./docker/... -count=1
```

前端源码位于 [`web/`](./web/README.md)（Manager）与 [`demo/`](./demo/README.md)（15 个内嵌 Demo），变更后请重新构建并提交嵌入到 Go 二进制的静态产物。

## 社区与交流

- **问题反馈与需求建议**：[GitHub Issues](https://github.com/WuKongIM/WuKongIM/issues)
- **版本发布与更新记录**：[GitHub Releases](https://github.com/WuKongIM/WuKongIM/releases) · [CHANGELOG.md](./CHANGELOG.md)
- **微信技术交流群**：添加微信 **`wukongimgo`**，请注明 `WuKongIM`

## 致谢

WuKongIM 的构建离不开众多优秀开源项目的支持，特别感谢以下项目及其社区：

- **存储与分布式共识**：[CockroachDB Pebble](https://github.com/cockroachdb/pebble) · [etcd/raft](https://github.com/etcd-io/raft)
- **网络、HTTP 与并发基础设施**：[gnet](https://github.com/panjf2000/gnet) · [ants](https://github.com/panjf2000/ants) · [Gin](https://github.com/gin-gonic/gin) · [Zap](https://github.com/uber-go/zap) · [Cobra](https://github.com/spf13/cobra)
- **可观测性与协议生态**：[Prometheus](https://github.com/prometheus/prometheus) · [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) · [Eclipse Paho](https://github.com/eclipse-paho/paho.golang)
- **控制台界面与文档站**：[React](https://github.com/facebook/react) · [Vite](https://github.com/vitejs/vite) · [Tailwind CSS](https://github.com/tailwindlabs/tailwindcss) · [shadcn/ui](https://github.com/shadcn-ui/ui) · [Recharts](https://github.com/recharts/recharts) · [Fumadocs](https://github.com/fuma-nama/fumadocs)

同时也衷心感谢每一位提交 Issue、参与压测与代码贡献的社区开发者。

---

<p align="center">
  如果 WuKongIM 帮你省去了维护一堆消息中间件的烦恼，<br>
  <strong>欢迎点亮一颗 ⭐ Star</strong>，让更多开发者看到它！
</p>

<p align="center">
  <a href="https://githubim.com">官网</a> ·
  <a href="https://docs.githubim.com/zh/">文档</a> ·
  <a href="https://demo.githubim.com/?lang=zh-CN">在线 Demo</a><br>
  <a href="./README.md">English</a> ·
  <strong>简体中文</strong> ·
  <a href="./docs/i18n/README.zh-TW.md">繁體中文</a> ·
  <a href="./docs/i18n/README.ja.md">日本語</a> ·
  <a href="./docs/i18n/README.ko.md">한국어</a> ·
  <a href="./docs/i18n/README.es.md">Español</a> ·
  <a href="./docs/i18n/README.pt-BR.md">Português</a> ·
  <a href="./docs/i18n/README.ru.md">Русский</a><br>
  采用 <a href="./LICENSE">Apache License 2.0</a> 开源许可证。
</p>
