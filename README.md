<p align="center">
  <a href="https://demo.githubim.com/">
    <img src="./resources/readme/wukongim-hero.webp" alt="WuKongIM — One binary. Your entire real-time messaging core." width="100%">
  </a>
</p>

<h2 align="center">One binary. Your entire real-time messaging core.</h2>

<p align="center">
  Open-source, self-hosted real-time messaging for <strong>chat, AI streaming, Agent workflows, customer support, live rooms, and IoT</strong>.<br>
  Built-in Pebble storage, 256-slot Raft clustering, and embedded observability — <strong>no MySQL, Redis, Kafka, or Etcd required.</strong>
</p>

<p align="center">
  <a href="https://github.com/WuKongIM/WuKongIM/releases/tag/v3.4.6"><img src="https://img.shields.io/badge/release-v3.4.6-2EA44F?style=flat-square" alt="v3.4.6"></a>
  <a href="https://github.com/WuKongIM/WuKongIM/stargazers"><img src="https://img.shields.io/github/stars/WuKongIM/WuKongIM?style=flat-square&color=FF7E52&logo=github" alt="GitHub Stars"></a>
  <a href="./go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+"></a>
  <a href="https://pkg.go.dev/github.com/WuKongIM/WuKongIM"><img src="https://pkg.go.dev/badge/github.com/WuKongIM/WuKongIM.svg" alt="Go Reference"></a>
  <a href="https://goreportcard.com/report/github.com/WuKongIM/WuKongIM"><img src="https://goreportcard.com/badge/github.com/WuKongIM/WuKongIM?style=flat-square" alt="Go Report Card"></a>
  <a href="https://app.codecov.io/gh/WuKongIM/WuKongIM"><img src="https://codecov.io/gh/WuKongIM/WuKongIM/graph/badge.svg?style=flat-square" alt="Codecov"></a>
  <a href="https://docs.githubim.com/en/server/deployment/docker/"><img src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?style=flat-square&logo=docker&logoColor=white" alt="Docker multi-arch"></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue?style=flat-square" alt="Apache 2.0"></a>
  <a href="https://demo.githubim.com/"><img src="https://img.shields.io/badge/Live%20Demo-15%20Scenarios-FF6B42?style=flat-square" alt="15 Live Demos"></a>
  <a href="https://docs.githubim.com/en/server/benchmarks/"><img src="https://img.shields.io/badge/Benchmarks-v3.4.5%20Audited-0E8A16?style=flat-square" alt="v3.4.5 Audited Benchmarks"></a>
</p>

<p align="center">
  <a href="https://demo.githubim.com/"><strong>Try 15 Live Demos ↗</strong></a> ·
  <a href="https://docs.githubim.com/en/server/benchmarks/"><strong>Benchmarks (v3.4.5) ↗</strong></a> ·
  <a href="#quick-start-30-seconds">Quick Start</a> ·
  <a href="#why-wukongim">Architecture</a> ·
  <a href="https://docs.githubim.com/en/">Documentation</a> ·
  <a href="https://docs.githubim.com/v3">v3.0.0 Launch</a>
</p>

<p align="center">
  <strong>English</strong> ·
  <a href="./README_CN.md">简体中文</a> ·
  <a href="./docs/i18n/README.zh-TW.md">繁體中文</a> ·
  <a href="./docs/i18n/README.ja.md">日本語</a> ·
  <a href="./docs/i18n/README.ko.md">한국어</a> ·
  <a href="./docs/i18n/README.es.md">Español</a> ·
  <a href="./docs/i18n/README.pt-BR.md">Português</a> ·
  <a href="./docs/i18n/README.ru.md">Русский</a>
</p>

> [!TIP]
> - **Building with AI coding agents (Claude Code, Codex, Cursor)?** Install the official Skill (`npx skills add WuKongIM/WuKongIM --skill wukongim-dev`), boot an isolated 256-slot single-node cluster sandbox with `wukongim dev`, or point your agent to [`llms.txt`](https://docs.githubim.com/llms.txt) and the [AI integration guide](https://docs.githubim.com/en/guide/integration/ai-agents/).
> - **WuKongIM v3.0.0 is now generally available.** Upgrading from v2 or an earlier v3 beta? Read the [upgrade & offline migration guide](https://docs.githubim.com/en/server/operations/upgrade-and-migration/) (`wkcli migrate`).

---

## See It in Action

Explore **fifteen live end-to-end scenarios** running on a real WuKongIM cluster at **[demo.githubim.com](https://demo.githubim.com/)** — zero installation, zero LLM API key required. Click any preview to try it in your browser.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/streamdemo/"><img src="./resources/readme/stream-demo.webp" alt="AI Streaming Replies Demo" width="100%"></a><br>
      <strong>AI Streaming Replies</strong> · <a href="https://demo.githubim.com/streamdemo/">Live Demo ↗</a> · <a href="./demo/streamdemo/README.md">Source</a><br>
      Incremental LLM output over durable channels with mid-stream cancel, error boundaries, and reconnect recovery.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/agentdemo/"><img src="./resources/readme/agent-demo.webp" alt="Agent Tool Calling and Confirmation Demo" width="100%"></a><br>
      <strong>Agent Task Assistant</strong> · <a href="https://demo.githubim.com/agentdemo/">Live Demo ↗</a> · <a href="./demo/agentdemo/README.md">Source</a><br>
      Live tool-call traces, human-in-the-loop approval cards, pause, and cancel — synced across devices and durably audited.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/supportdemo/"><img src="./resources/readme/support-demo.webp" alt="Customer Support AI and Human Takeover Demo" width="100%"></a><br>
      <strong>Customer Support Desk</strong> · <a href="https://demo.githubim.com/supportdemo/">Live Demo ↗</a> · <a href="./demo/supportdemo/README.md">Source</a><br>
      AI first-response with seamless handoff to human agents, preserving full visitor context across isolated channels.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/livedemo/"><img src="./resources/readme/live-demo.webp" alt="Live Product Launch Barrage Demo" width="100%"></a><br>
      <strong>Live Room &amp; Barrage</strong> · <a href="https://demo.githubim.com/livedemo/">Live Demo ↗</a> · <a href="./demo/livedemo/README.md">Source</a><br>
      Transient real-time barrage, burst likes, pinned host notices, per-room mute moderation, and snapshot reconnect recovery.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/mqttdemo/"><img src="./resources/readme/mqtt-demo.webp" alt="MQTT 5 Smart Store IoT and IM Demo" width="100%"></a><br>
      <strong>MQTT 5 Smart Store (IoT × IM)</strong> · <a href="https://demo.githubim.com/mqttdemo/">Live Demo ↗</a> · <a href="./demo/mqttdemo/README.md">Source</a><br>
      Freezer alarms, remote commands, QoS 1 receipts, offline session backlog, and direct IM colleague collaboration on one cluster.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/demo/"><img src="./resources/readme/chat-demo-en.png" alt="Direct and Group Chat Demo" width="100%"></a><br>
      <strong>Direct &amp; Group Chat</strong> · <a href="https://demo.githubim.com/demo/">Live Demo ↗</a> · <a href="./demo/chatdemo/README.md">Source</a><br>
      Ordered delivery, edits, multi-device sessions, and offline history recovery (also responsive on <a href="./resources/readme/chat-demo-mobile-cn.webp">mobile</a>).
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/swarmdemo/"><img src="./resources/readme/swarm-demo.webp" alt="Multi-Agent Swarm Coordination Demo" width="100%"></a><br>
      <strong>Multi-Agent Swarm</strong> · <a href="https://demo.githubim.com/swarmdemo/">Live Demo ↗</a> · <a href="./demo/swarmdemo/README.md">Source</a><br>
      Multi-agent group coordination (<code>ChannelType 12</code>) with selective wakeup, <code>stream.finish</code> handoff, derived Threads, and loop guards.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/multidevicedemo/"><img src="./resources/readme/multidevice-demo.webp" alt="Multi-Device Sync and Kick Demo" width="100%"></a><br>
      <strong>Multi-Device Sync &amp; Kick</strong> · <a href="https://demo.githubim.com/multidevicedemo/">Live Demo ↗</a> · <a href="./demo/multidevicedemo/README.md">Source</a><br>
      Cross-platform sync across Phone, PC, and multi-tab Web Slaves, same-type Master kick, per-session/device revoke, and offline catch-up.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/webhookdemo/"><img src="./resources/readme/webhook-demo.webp" alt="Webhook Moderation and Offline Push Demo" width="100%"></a><br>
      <strong>Webhook Moderation &amp; Offline Push</strong> · <a href="https://demo.githubim.com/webhookdemo/">Live Demo ↗</a> · <a href="./demo/webhookdemo/README.md">Source</a><br>
      HMAC-verified <code>msg.before_send</code> allow, redaction rewrite, and custom rejection, plus idempotent <code>msg.offline</code> lockscreen push and session status events.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/collabdemo/"><img src="./resources/readme/collab-demo.webp" alt="Team Collab and Message Evolution Demo" width="100%"></a><br>
      <strong>Team Collab &amp; Message Evolution</strong> · <a href="https://demo.githubim.com/collabdemo/">Live Demo ↗</a> · <a href="./demo/collabdemo/README.md">Source</a><br>
      In-place message edits with <code>409</code> optimistic locking, derived <code>t1/2</code> Threads, and real-time Event-Lane reactions &amp; approval cards.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/groupguarddemo/"><img src="./resources/readme/groupguard-demo.webp" alt="Group Governance and Privacy Floor Demo" width="100%"></a><br>
      <strong>Group Governance &amp; Privacy Floor</strong> · <a href="https://demo.githubim.com/groupguarddemo/">Live Demo ↗</a> · <a href="./demo/groupguarddemo/README.md">Source</a><br>
      <code>JoinSeq</code> pre-join history isolation, <code>DeletedToSeq</code> non-resurrecting clear, announcement whitelist, mute, denylist, and ban controls.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/cmddemo/"><img src="./resources/readme/cmd-demo.webp" alt="SyncOnce CMD and Silent Push Demo" width="100%"></a><br>
      <strong>SyncOnce CMD &amp; Silent Push</strong> · <a href="https://demo.githubim.com/cmddemo/">Live Demo ↗</a> · <a href="./demo/cmddemo/README.md">Source</a><br>
      Reliable System UID <code>sync_once=1</code> commands with offline ordered replay &amp; ACK, transient <code>no_persist=1</code> contrast, and zero chat inbox pollution.
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/whiteboarddemo/"><img src="./resources/readme/whiteboard-demo.webp" alt="Realtime Collaborative Whiteboard Demo" width="100%"></a><br>
      <strong>Realtime Collaborative Whiteboard</strong> · <a href="https://demo.githubim.com/whiteboarddemo/">Live Demo ↗</a> · <a href="./demo/whiteboarddemo/README.md">Source</a><br>
      Dual-layer real-time collaboration: <code>no_persist=1</code> transient cursors &amp; live previews (0 persisted) plus <code>message_seq</code>-ordered durable vector replay and offline catch-up.
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/calldemo/"><img src="./resources/readme/call-demo.webp" alt="Audio and Video Call Signaling Demo" width="100%"></a><br>
      <strong>Audio/Video Call Signaling</strong> · <a href="https://demo.githubim.com/calldemo/">Live Demo ↗</a> · <a href="./demo/calldemo/README.md">Source</a><br>
      Production WebRTC/VoIP signaling: <code>/user/onlinestatus</code> probe, simultaneous Phone + PC ringing (<code>no_persist=1</code>), instant cross-device stop-ring (<code>sync_once=1</code>), and durable call cards.
    </td>
  </tr>
  <tr>
    <td colspan="2" valign="top">
      <a href="https://demo.githubim.com/tracedemo/"><img src="./resources/readme/trace-demo.webp" alt="Message Trace X-Ray and Diagnostics Demo" width="100%"></a><br>
      <strong>Message Trace X-Ray &amp; Diagnostics</strong> · <a href="https://demo.githubim.com/tracedemo/">Live Demo ↗</a> · <a href="./demo/tracedemo/README.md">Source</a><br>
      Inject 32-hex <code>X-WK-Trace-ID</code> headers to inspect real microsecond Pebble WAL &amp; quorum flame timelines (<code>/debug/diagnostics/trace</code>), Group-Commit batching, pre-storage denylist proof (<code>reason=4</code>), <code>client_msg_no</code> reverse lookup, 256-slot Raft topology, and live <code>/top/v1/snapshot</code> telemetry.
    </td>
  </tr>
</table>

---

## Why WuKongIM?

Most teams either pay recurring per-MAU SaaS bills with vendor lock-in, or stitch together MySQL, Redis, Kafka, Etcd, custom sync workers, and monitoring stacks just to ship reliable messaging.

**WuKongIM collapses the entire messaging core into one self-hosted Go binary.**

<p align="center">
  <img src="./resources/readme/architecture-en.svg" alt="WuKongIM v3 Single-Binary Architecture — zero external dependencies" width="100%">
</p>

### Built for Production Scale

| Pillar | What You Get Out of the Box |
| --- | --- |
| **Zero External Middleware** | Built-in Pebble message/metadata storage, Raft replication, and online backup/restore. No database, cache, or MQ to operate. |
| **One Cluster Model (1 → N)** | A single-node cluster executes the exact same 256-hash-slot Raft path as a multi-node cluster. Add or drain nodes online without rewriting business logic. |
| **100k-Member Group Ready** | Multicore `gnet` gateway, bounded backpressure queues, durable Channel Authority Promises, and per-channel ordered delivery with offline sync. |
| **AI & Multi-Protocol Native** | Binary WKProto (TCP / WS / WSS), JSON-RPC, durable incremental AI streams (`POST /message/event`), MQTT 5 (preview), HTTP API, and sync `before_send` Webhooks. |
| **Extensible & Observable** | Hot-reload sandboxed `.wkp` plugins, embedded Web Manager, bundled Prometheus, unified `wkcli` (`top`, `bench`, `db`, `migrate`), and read-only Operations MCP. |
| **100% Ownership** | Apache 2.0 licensed. Your app keeps full ownership of UI, accounts, permissions, and data. |

### Audited Cloud Performance (`v3.4.5`)

<p align="center">
  <a href="https://docs.githubim.com/en/server/benchmarks/">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="./docs/images/benchmarks/benchmark-overview-en-dark.svg">
      <source media="(prefers-color-scheme: light)" srcset="./docs/images/benchmarks/benchmark-overview-en-light.svg">
      <img src="./docs/images/benchmarks/benchmark-overview-en-dark.svg" alt="WuKongIM v3.4.5 Audited Alibaba Cloud Cluster Benchmark" width="100%">
    </picture>
  </a>
</p>

<p align="center">
  <a href="https://docs.githubim.com/en/server/benchmarks/">
    <img src="./docs/images/benchmarks/shot-1m-connections.webp" alt="WuKongIM v3.4.5 Live Web Manager & Benchmark Terminal (1,000,000 Live Connections)" width="100%">
  </a><br>
  <sub>▶ Live capture on Alibaba Cloud (3 × 16 vCPU / 62 GiB / 1024 GiB ESSD PL2 + 4 dedicated load nodes). Click to watch the live split-screen video & inspect DAU server sizing.</sub>
</p>

| What Decision-Makers Care About | Live Alibaba Cloud Result (`v3.4.5`) |
| --- | --- |
| **Live Concurrent Connections** | **`1,000,000` TCP** (`333,333`/node · `6.2%` heartbeat CPU) & **`300,000` WebSocket** — `0` errors |
| **Sustained Cluster Throughput** | **`35,000.0 msg/s`** (3-replica Raft `fsync`, 1 KiB high-entropy; peak `42,444.8/s`) · **`94,557.9 msg/s`** (`no_persist=1` signaling) |
| **End-to-End Delivery Latency** | **`11.0 ms` `RECV P99`** — direct Raft commit to socket push with **0 lost messages** |
| **100k-Group & Multi-Agent Isolation** | **`12,220.0 RECV/s`** live 100k-group fanout shifts concurrent 1v1 chat P99 by only **`+18.9 ms`**; `AgentGroup` cuts redundant fanout by **`98.0%`** |
| **`kill -9` Failover & Infra Cost** | Leader `SIGKILL` recovers in **`4.6s`** with **0 message loss**; single binary saves **55%+ server cost** vs. MySQL + Redis + Kafka stacks |

> Watch the **live cluster screen recording**, check the **Ready-to-Buy DAU Sizing Table**, or reproduce in 30 minutes (~$3.50 cloud cost): [Benchmarks & Sizing](https://docs.githubim.com/en/server/benchmarks/) · [Charts & Screenshots](https://docs.githubim.com/en/server/benchmarks/results/) · [Reproduce in 30 Min](https://docs.githubim.com/en/server/benchmarks/reproduce/) · [Raw Evidence Bundle (`.tar.zst`)](https://docs.githubim.com/benchmarks/public-bench-v3.4.5.tar.zst)

---

## Quick Start (30 Seconds)

Pick the fastest way to spin up a **single-node cluster** (256 hash slots, embedded Manager, and Chat Demo included):

### Option 1: Linux Package (APT / DNF)

Signed stable repositories for **Ubuntu 24.04**, **Debian 13**, **Rocky Linux 9**, **AlmaLinux 9**, and **RHEL 9** (`amd64/x86_64`). No Go required.

```bash
# Ubuntu / Debian (see below for Rocky / Alma / RHEL 9)
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo apt update && sudo apt install -y wukongim

# Initialize secure config (save the printed Manager password), start & verify
sudo wukongim init
sudo systemctl enable --now wukongim
curl --fail http://127.0.0.1:5001/readyz
```

Once `{"ready":true}` returns, open **Chat Demo** at `http://127.0.0.1:5001/demo/?lang=en` and **Manager** at `http://127.0.0.1:5301`.

<details>
<summary><strong>Rocky / Alma / RHEL 9 commands &amp; remote SSH tunnel</strong></summary>

```bash
# Rocky Linux / AlmaLinux / RHEL 9
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo dnf -y --disablerepo='*' --enablerepo=wukongim-stable makecache --refresh
sudo dnf install -y wukongim
sudo wukongim init && sudo systemctl enable --now wukongim
```

Default config binds to loopback (`127.0.0.1`). Accessing from your laptop over SSH:

```bash
ssh -N -L 5001:127.0.0.1:5001 -L 5200:127.0.0.1:5200 -L 5301:127.0.0.1:5301 user@server-ip
```

See the full [Linux deployment guide](https://docs.githubim.com/en/server/deployment/linux/) and [Multi-node cluster guide](https://docs.githubim.com/en/server/deployment/multi-node/).

</details>

### Option 2: Docker (`linux/amd64` & `linux/arm64`)

Identical canonical digest published across **GHCR**, **Docker Hub**, and **Alibaba Cloud Registry**, with bundled Prometheus.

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

docker run -d --name wukongim --restart unless-stopped \
  -p 127.0.0.1:5001:5001 -p 5100:5100 -p 5200:5200 -p 127.0.0.1:5301:5301 \
  -v "$PWD/wukongim.toml:/etc/wukongim/wukongim.toml:ro" \
  -v wukongim-data:/var/lib/wukongim \
  ghcr.io/wukongim/wukongim:3.0.0
```

> Mainland China mirror (identical digest): `registry.cn-shanghai.aliyuncs.com/wukongim/wukongim:3.0.0`. Full setup & Linux non-root (`10001:10001`) notes in the [Docker guide](https://docs.githubim.com/en/server/deployment/docker/).

<details>
<summary><strong>Option 3: Run all 15 interactive demos locally from source</strong></summary>

Requires **Go 1.26+**, **Node.js 22.12+ (or 20.19+)**, and **npm** (uses a built-in simulated model — no API key needed):

```bash
git clone https://github.com/WuKongIM/WuKongIM.git
cd WuKongIM
node demo/start.mjs
```

Starts a local 256-slot single-node cluster + all fifteen demo backends on loopback and opens the Demo Home automatically. Pass `--no-open` for headless output; press `Ctrl+C` to stop. See the [launcher guide](./demo/README.md).

</details>

---

## 10 Lines to Your First Real-Time Message

WuKongIM stays cleanly decoupled from your business logic: your backend authenticates users and calls the **WuKongIM HTTP API**; your clients connect directly to the **WuKongIM Gateway** via our SDKs.

**1. Connect & listen on the client (`easyjssdk`)**

```ts
import { WKIM, WKIMChannelType, WKIMEvent } from 'easyjssdk';

// Obtain { uid, token, websocketUrl } from your own authenticated backend
const im = WKIM.init(bootstrap.websocketUrl, {
  uid: bootstrap.uid,
  token: bootstrap.token,
  deviceFlag: 1,
});

im.on(WKIMEvent.Message, (msg) => console.log('Message:', msg.payload));
im.on(WKIMEvent.CustomEvent, (ev) => console.log('AI stream chunk:', ev));

await im.connect();
await im.send('bob', WKIMChannelType.Person, { type: 1, content: 'Hello from WuKongIM!' });
```

**2. Push from your trusted backend (`HTTP API`)**

```bash
# Register a client token (trusted backend only)
curl -fsS -X POST http://127.0.0.1:5001/user/token \
  -H 'Content-Type: application/json' \
  -d '{"uid":"bob","token":"bob-token","device_flag":1,"device_level":1}'

# Deliver a durable real-time message (base64 payload: {"type":1,"content":"Hello from WuKongIM!"})
curl -fsS -X POST http://127.0.0.1:5001/message/send \
  -H 'Content-Type: application/json' \
  -d '{"from_uid":"alice","channel_id":"bob","channel_type":1,"payload":"eyJ0eXBlIjoxLCJjb250ZW50IjoiSGVsbG8gZnJvbSBXdUtvbmdJTSEifQ=="}'
```

> [!IMPORTANT]
> Always keep the WuKongIM HTTP API behind your trusted backend or an authenticated API gateway — it intentionally delegates user identity and business authorization to your application. For offline recovery, conversations, unread counts, and push with EasySDK, see [Full Capabilities with HTTP API](https://docs.githubim.com/en/sdk/easy/full-capabilities/).

### Official Client SDKs

> Both SDK families connect to the same WuKongIM cluster and **share 100% of server capabilities** (persistence, offline sync, conversations & unread counts, 100k-member groups, multi-device kick, Webhook push, and AI streaming). They differ only in client-side state wrapping — **start new projects with `WuKongEasySDK` by default**.

| SDK | Client Wrapper & Positioning | Supported Platforms |
| --- | --- | --- |
| [**WuKongEasySDK**](https://docs.githubim.com/en/sdk/easy/) (**Recommended**) | Thin transport SDK: handles connections, messaging & live events without forcing a client DB; pair with HTTP API for all server features | Web · iOS · Android · Flutter · Python · Rust · C# · C++ |
| [**WuKongIMSDK**](https://docs.githubim.com/en/sdk/wukongim/) (Optional) | Managed client-state SDK (WKProto): adds local storage, chat list, unread counters & sync hooks on top of connections | Android · iOS · JavaScript / Web · Flutter · HarmonyOS |

---

## Operate with Full Visibility

Every `wukongim` binary embeds the **Manager Operations Console** (JWT / RBAC protected), bundled Prometheus metrics, hot-path diagnostics, live slot migration, and online backup/restore.

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="./resources/readme/manager-cluster-en.webp"><img src="./resources/readme/manager-cluster-en.webp" alt="WuKongIM Manager showing a healthy 3-node Raft cluster" width="100%"></a><br>
      <strong>3-Node Cluster Health &amp; Lifecycle</strong> — Live node readiness, Raft Controller Leader/Followers, and online slot draining.
    </td>
    <td width="50%" valign="top">
      <a href="./resources/readme/manager-slots-en.webp"><img src="./resources/readme/manager-slots-en.webp" alt="WuKongIM Manager showing 256 hash slots distributed across 3 Raft replicas" width="100%"></a><br>
      <strong>256 Hash Slots &amp; Raft Quorum</strong> — Per-slot replica placement, quorum status, leader balance, and commit/apply heights.
    </td>
  </tr>
</table>

[Security & Access](https://docs.githubim.com/en/server/configuration/security/) · [Backup & Restore](https://docs.githubim.com/en/server/operations/backup-and-restore/) · [Architecture](https://docs.githubim.com/en/server/architecture/) · [Operations & `wkcli`](https://docs.githubim.com/en/server/tools/) · [Performance Runbook](./docs/development/PERF_TRIAGE.md)

---

## Built with WuKongIM

### TangSengDaoDao · 唐僧叨叨

An open-source, self-hosted enterprise messaging product with native clients for **iOS, Android, Web, Windows, macOS, and Ubuntu Linux**. WuKongIM powers its persistent connections, message routing, and storage, while TangSengDaoDao owns the complete chat UI, contacts, groups, and enterprise features.

[Website ↗](https://tsdaodao.com/) · [Source Code & Architecture ↗](https://github.com/TangSengDaoDao/TangSengDaoDaoServer)

---

## Build & Contribute

The repository pins **Go 1.26.12**. See the [configuration guide](https://docs.githubim.com/en/server/configuration/), [repository conventions](./AGENTS.md), and [CI guide](./docs/development/CI.md).

```bash
GOWORK=off go build ./cmd/wukongim ./cmd/wkcli
GOWORK=off go test ./cmd/... ./internal/... ./pkg/... ./scripts/... ./docker/... -count=1
```

Frontend work lives in [`web/`](./web/README.md) (Manager) and [`demo/`](./demo/README.md) (15 embedded Demos); rebuild and commit embedded assets after UI changes.

## Community & Support

- **Issues & Feature Requests**: [GitHub Issues](https://github.com/WuKongIM/WuKongIM/issues)
- **Releases & Changelog**: [GitHub Releases](https://github.com/WuKongIM/WuKongIM/releases) · [CHANGELOG.md](./CHANGELOG.md)
- **WeChat Community (Chinese)**: Add **`wukongimgo`** on WeChat with note `WuKongIM`

## Acknowledgements

WuKongIM stands on the shoulders of outstanding open-source projects. Special thanks to:

- **Storage & Consensus**: [CockroachDB Pebble](https://github.com/cockroachdb/pebble) · [etcd/raft](https://github.com/etcd-io/raft)
- **Networking, HTTP & Concurrency**: [gnet](https://github.com/panjf2000/gnet) · [ants](https://github.com/panjf2000/ants) · [Gin](https://github.com/gin-gonic/gin) · [Zap](https://github.com/uber-go/zap) · [Cobra](https://github.com/spf13/cobra)
- **Observability & Protocols**: [Prometheus](https://github.com/prometheus/prometheus) · [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) · [Eclipse Paho](https://github.com/eclipse-paho/paho.golang)
- **Manager Console & Docs**: [React](https://github.com/facebook/react) · [Vite](https://github.com/vitejs/vite) · [Tailwind CSS](https://github.com/tailwindlabs/tailwindcss) · [shadcn/ui](https://github.com/shadcn-ui/ui) · [Recharts](https://github.com/recharts/recharts) · [Fumadocs](https://github.com/fuma-nama/fumadocs)

And thanks to every contributor and community member who reports issues, benchmarks clusters, and helps improve WuKongIM.

---

<p align="center">
  If WuKongIM saves you from building and operating a complex messaging stack,<br>
  <strong>give it a ⭐ on GitHub</strong> — it helps more developers discover the project!
</p>

<p align="center">
  <a href="https://githubim.com">Website</a> ·
  <a href="https://docs.githubim.com/en/">Documentation</a> ·
  <a href="https://demo.githubim.com/">Live Demos</a><br>
  <strong>English</strong> ·
  <a href="./README_CN.md">简体中文</a> ·
  <a href="./docs/i18n/README.zh-TW.md">繁體中文</a> ·
  <a href="./docs/i18n/README.ja.md">日本語</a> ·
  <a href="./docs/i18n/README.ko.md">한국어</a> ·
  <a href="./docs/i18n/README.es.md">Español</a> ·
  <a href="./docs/i18n/README.pt-BR.md">Português</a> ·
  <a href="./docs/i18n/README.ru.md">Русский</a><br>
  Licensed under the <a href="./LICENSE">Apache License 2.0</a>.
</p>
