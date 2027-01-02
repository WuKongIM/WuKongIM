<p align="center">
  <a href="https://demo.githubim.com/?lang=zh-TW">
    <img src="../../resources/readme/wukongim-hero.webp" alt="WuKongIM — 單一二進位檔，撐起完整的即時通訊核心" width="100%">
  </a>
</p>

<h2 align="center">單一二進位檔，撐起完整的即時通訊核心。</h2>

<p align="center">
  開源、可自託管的即時通訊引擎，涵蓋 <strong>即時聊天、AI 串流回覆、Agent 協作流程、線上客服、直播彈幕與 IoT</strong>。<br>
  內建 Pebble 儲存、256 雜湊槽 Raft 叢集與嵌入式可觀測性——<strong>無需 MySQL、Redis、Kafka 或 Etcd。</strong>
</p>

<p align="center">
  <a href="https://github.com/WuKongIM/WuKongIM/releases/tag/v3.4.6"><img src="https://img.shields.io/badge/release-v3.4.6-2EA44F?style=flat-square" alt="v3.4.6"></a>
  <a href="https://github.com/WuKongIM/WuKongIM/stargazers"><img src="https://img.shields.io/github/stars/WuKongIM/WuKongIM?style=flat-square&color=FF7E52&logo=github" alt="GitHub Stars"></a>
  <a href="../../go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+"></a>
  <a href="https://pkg.go.dev/github.com/WuKongIM/WuKongIM"><img src="https://pkg.go.dev/badge/github.com/WuKongIM/WuKongIM.svg" alt="Go Reference"></a>
  <a href="https://goreportcard.com/report/github.com/WuKongIM/WuKongIM"><img src="https://goreportcard.com/badge/github.com/WuKongIM/WuKongIM?style=flat-square" alt="Go Report Card"></a>
  <a href="https://app.codecov.io/gh/WuKongIM/WuKongIM"><img src="https://codecov.io/gh/WuKongIM/WuKongIM/graph/badge.svg?style=flat-square" alt="Codecov"></a>
  <a href="https://docs.githubim.com/zh/server/deployment/docker/"><img src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?style=flat-square&logo=docker&logoColor=white" alt="Docker 多架構映像"></a>
  <a href="../../LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue?style=flat-square" alt="Apache 2.0"></a>
  <a href="https://demo.githubim.com/?lang=zh-TW"><img src="https://img.shields.io/badge/%E7%B7%9A%E4%B8%8A%20Demo-15%20%E5%A4%A7%E5%A0%B4%E6%99%AF-FF6B42?style=flat-square" alt="15 大線上 Demo"></a>
  <a href="https://docs.githubim.com/zh/server/benchmarks/"><img src="https://img.shields.io/badge/%E6%95%88%E8%83%BD%E5%9F%BA%E6%BA%96-v3.4.5%20%E5%AF%A6%E6%B8%AC%E5%85%AC%E8%AD%89-0E8A16?style=flat-square" alt="v3.4.5 公證效能基準"></a>
</p>

<p align="center">
  <a href="https://demo.githubim.com/?lang=zh-TW"><strong>線上體驗 15 大 Demo ↗</strong></a> ·
  <a href="https://docs.githubim.com/zh/server/benchmarks/"><strong>效能基準 (v3.4.5) ↗</strong></a> ·
  <a href="#30-秒快速上手">快速上手</a> ·
  <a href="#為什麼選擇-wukongim">核心架構</a> ·
  <a href="https://docs.githubim.com/zh/">開發者文件</a> ·
  <a href="https://docs.githubim.com/v3">v3.0.0 發布頁</a>
</p>

<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <strong>繁體中文</strong> ·
  <a href="./README.ja.md">日本語</a> ·
  <a href="./README.ko.md">한국어</a> ·
  <a href="./README.es.md">Español</a> ·
  <a href="./README.pt-BR.md">Português</a> ·
  <a href="./README.ru.md">Русский</a>
</p>

> [!TIP]
> - **正在使用 AI 程式開發工具（Claude Code、Codex、Cursor）？** 一鍵安裝官方 Skill（`npx skills add WuKongIM/WuKongIM --skill wukongim-dev`），執行 `wukongim dev` 秒級啟動 256 雜湊槽單節點叢集沙盒，或直接提供 [`llms.txt`](https://docs.githubim.com/llms.txt) 與 [AI 程式接入指南](https://docs.githubim.com/zh/guide/integration/ai-agents/)。
> - **WuKongIM v3.0.0 正式版現已推出。** 計畫從 v2 或早期 v3 beta 升級？請先閱讀[升級與離線遷移指南](https://docs.githubim.com/zh/server/operations/upgrade-and-migration/)（內建 `wkcli migrate` 離線驗證遷移工具）。

---

## 真實場景實測

開啟 **[demo.githubim.com](https://demo.githubim.com/?lang=zh-TW)**，免安裝、無需大型語言模型 API Key，直接在瀏覽器中體驗運行於真實 WuKongIM 叢集上的 **15 大端對端情境**。點擊任意預覽圖即可立即試用。

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/streamdemo/?lang=zh-TW"><img src="../../resources/readme/stream-demo.webp" alt="AI 串流回覆 Demo" width="100%"></a><br>
      <strong>AI 串流回覆</strong> · <a href="https://demo.githubim.com/streamdemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/streamdemo/README.md">原始碼</a><br>
      透過持久化可靠頻道逐段推送 LLM 輸出，原生支援生成中斷取消、異常邊界與斷線重連恢復。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/agentdemo/?lang=zh-TW"><img src="../../resources/readme/agent-demo.webp" alt="Agent 工具呼叫與人工確認 Demo" width="100%"></a><br>
      <strong>Agent 任務助理</strong> · <a href="https://demo.githubim.com/agentdemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/agentdemo/README.md">原始碼</a><br>
      即時工具呼叫軌跡、高風險操作人工核准卡片、暫停與取消——跨裝置即時同步且全鏈路持久化稽核。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/supportdemo/?lang=zh-TW"><img src="../../resources/readme/support-demo.webp" alt="線上客服 AI 接待與人工接手 Demo" width="100%"></a><br>
      <strong>線上客服工作台</strong> · <a href="https://demo.githubim.com/supportdemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/supportdemo/README.md">原始碼</a><br>
      AI 第一線自動回覆並無縫轉接真人客服，在獨立隔離頻道中完整保留訪客對話脈絡。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/livedemo/?lang=zh-TW"><img src="../../resources/readme/live-demo.webp" alt="直播互動與彈幕 Demo" width="100%"></a><br>
      <strong>直播間與即時彈幕</strong> · <a href="https://demo.githubim.com/livedemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/livedemo/README.md">原始碼</a><br>
      高並行瞬時彈幕、爆量按讚、主持人置頂公告、單房間禁言管理與斷線快照恢復。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/mqttdemo/?lang=zh-TW"><img src="../../resources/readme/mqtt-demo.webp" alt="MQTT 5 智慧門市 IoT 與 IM 整合 Demo" width="100%"></a><br>
      <strong>MQTT 5 智慧門市（IoT × IM）</strong> · <a href="https://demo.githubim.com/mqttdemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/mqttdemo/README.md">原始碼</a><br>
      冷凍櫃告警、遠端控制指令、QoS 1 回執、離線工作階段積壓補發，並在同一個叢集內與門市同事即時 IM 協作。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/demo/?lang=zh-TW"><img src="../../resources/readme/chat-demo-en.png" alt="一對一與群組聊天 Demo" width="100%"></a><br>
      <strong>一對一與群組聊天</strong> · <a href="https://demo.githubim.com/demo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/chatdemo/README.md">原始碼</a><br>
      頻道內嚴格有序投遞、訊息編輯、多裝置工作階段與離線歷史紀錄拉取（亦支援<a href="../../resources/readme/chat-demo-mobile-cn.webp">行動端響應式介面</a>）。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/swarmdemo/?lang=zh-TW"><img src="../../resources/readme/swarm-demo.webp" alt="Multi-Agent 蜂群協作 Demo" width="100%"></a><br>
      <strong>Multi-Agent 蜂群協作</strong> · <a href="https://demo.githubim.com/swarmdemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/swarmdemo/README.md">原始碼</a><br>
      多代理人群組協作（<code>ChannelType 12</code>），支援選擇性喚醒、<code>stream.finish</code> 終態交接、派生討論串（Thread）與防無窮迴圈熔斷。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/multidevicedemo/?lang=zh-TW"><img src="../../resources/readme/multidevice-demo.webp" alt="多裝置同步與互踢 Demo" width="100%"></a><br>
      <strong>多裝置同步與互踢</strong> · <a href="https://demo.githubim.com/multidevicedemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/multidevicedemo/README.md">原始碼</a><br>
      手機、電腦與多頁籤 Web Slave 跨平台同步、同類型 Master 登入互踢、單一工作階段/裝置精準撤銷與離線補齊。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/webhookdemo/?lang=zh-TW"><img src="../../resources/readme/webhook-demo.webp" alt="Webhook 內容審核與離線推播 Demo" width="100%"></a><br>
      <strong>Webhook 審核與離線推播</strong> · <a href="https://demo.githubim.com/webhookdemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/webhookdemo/README.md">原始碼</a><br>
      HMAC 簽章驗證之 <code>msg.before_send</code> 放行、遮罩改寫與自訂拒收，搭配冪等 <code>msg.offline</code> 鎖定畫面推播與連線狀態回呼事件。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/collabdemo/?lang=zh-TW"><img src="../../resources/readme/collab-demo.webp" alt="團隊協作與訊息演進 Demo" width="100%"></a><br>
      <strong>團隊協作與訊息演進</strong> · <a href="https://demo.githubim.com/collabdemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/collabdemo/README.md">原始碼</a><br>
      具備 <code>409</code> 樂觀鎖保護的原地訊息編輯、原生派生 <code>t1/2</code> 討論串（Thread），以及即時 Event Lane 表情表態與簽核卡片。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/groupguarddemo/?lang=zh-TW"><img src="../../resources/readme/groupguard-demo.webp" alt="群組治理與隱私邊界 Demo" width="100%"></a><br>
      <strong>群組治理與隱私邊界</strong> · <a href="https://demo.githubim.com/groupguarddemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/groupguarddemo/README.md">原始碼</a><br>
      <code>JoinSeq</code> 入群前歷史隔離、<code>DeletedToSeq</code> 清空紀錄永不重現、公告模式白名單、禁言、黑名單與群組封鎖控制。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/cmddemo/?lang=zh-TW"><img src="../../resources/readme/cmd-demo.webp" alt="SyncOnce 業務指令與靜默推播 Demo" width="100%"></a><br>
      <strong>SyncOnce 指令與靜默推播（CMD）</strong> · <a href="https://demo.githubim.com/cmddemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/cmddemo/README.md">原始碼</a><br>
      System UID <code>sync_once=1</code> 可靠業務指令，支援離線有序重播與 ACK，對照 <code>no_persist=1</code> 瞬時訊號，且完全不污染聊天收件匣。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/whiteboarddemo/?lang=zh-TW"><img src="../../resources/readme/whiteboard-demo.webp" alt="多人即時協作白板 Demo" width="100%"></a><br>
      <strong>多人即時協作白板</strong> · <a href="https://demo.githubim.com/whiteboarddemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/whiteboarddemo/README.md">原始碼</a><br>
      雙層即時協作模式：<code>no_persist=1</code> 瞬時游標與即時預覽（不寫入磁碟），結合 <code>message_seq</code> 有序持久化向量筆畫重播與離線補幀。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/calldemo/?lang=zh-TW"><img src="../../resources/readme/call-demo.webp" alt="語音與視訊通話信令 Demo" width="100%"></a><br>
      <strong>語音／視訊通話信令</strong> · <a href="https://demo.githubim.com/calldemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/calldemo/README.md">原始碼</a><br>
      生產級 WebRTC／VoIP 信令範式：<code>/user/onlinestatus</code> 線上探測、手機與電腦雙端同振（<code>no_persist=1</code>）、跨裝置秒停振鈴（<code>sync_once=1</code>）與持久化通話卡片。
    </td>
  </tr>
  <tr>
    <td colspan="2" valign="top">
      <a href="https://demo.githubim.com/tracedemo/?lang=zh-TW"><img src="../../resources/readme/trace-demo.webp" alt="訊息全鏈路 X 光透視與診斷 Demo" width="100%"></a><br>
      <strong>訊息全鏈路 X 光透視與診斷</strong> · <a href="https://demo.githubim.com/tracedemo/?lang=zh-TW">線上體驗 ↗</a> · <a href="../../demo/tracedemo/README.md">原始碼</a><br>
      注入 32 位十六進位 <code>X-WK-Trace-ID</code> 標頭，透過 <code>/debug/diagnostics/trace</code> 即時檢視微秒級 Pebble WAL 與 Quorum 火焰時間軸、Group-Commit 批次合併、儲存前置黑名單攔截實證（<code>reason=4</code>）、<code>client_msg_no</code> 反向查詢、256 雜湊槽 Raft 拓撲，以及 <code>/top/v1/snapshot</code> 即時遙測數據。
    </td>
  </tr>
</table>

---

## 為什麼選擇 WuKongIM？

多數團隊往往面臨兩難：要嘛長期負擔按 MAU 計費且受限於供應商鎖定的 SaaS 服務，要嘛自行拼湊 MySQL、Redis、Kafka、Etcd、自訂同步服務與監控堆疊，只為了交付一套可靠的即時通訊能力。

**WuKongIM 將整個即時通訊核心濃縮為單一、可自託管的 Go 二進位檔。**

<p align="center">
  <img src="../../resources/readme/architecture-en.svg" alt="WuKongIM v3 單二進位架構總覽 — 零外部中介軟體依賴" width="100%">
</p>

### 專為生產級規模打造

| 核心支柱 | 開箱即享的能力 |
| --- | --- |
| **零外部中介軟體** | 內建 Pebble 訊息與中繼資料儲存、Raft 複寫以及線上備份與還原，無需維運任何外部資料庫、快取或訊息佇列。 |
| **統一叢集模型（1 → N）** | 單一節點即為**單節點叢集**，與多節點叢集執行完全相同的 256 雜湊槽 Raft 路徑，可線上擴充或排空節點而無需改寫業務邏輯。 |
| **支援十萬人大型群組** | 多核心 `gnet` 閘道器、有界背壓佇列、持久化 Channel Authority Promises，確保高並行下的單頻道有序投遞與離線同步。 |
| **原生支援 AI 與多協定** | 二進位 WKProto（TCP / WS / WSS）、JSON-RPC、持久化增量 AI 串流（`POST /message/event`）、MQTT 5（預覽版）、HTTP API 與同步 `before_send` Webhook。 |
| **可擴充且全面可觀測** | 支援沙箱熱載入 `.wkp` 外掛、嵌入式 Web Manager 控制台、內建 Prometheus、統一命令列 `wkcli`（`top`、`bench`、`db`、`migrate`）以及唯讀維運 MCP。 |
| **100% 自主掌控** | 採用 Apache 2.0 授權條款。您的應用程式保有 UI、帳號體系、權限規則與全部資料的完整所有權。 |

### 阿里雲真實叢集效能實測（`v3.4.5`）

<p align="center">
  <a href="https://docs.githubim.com/zh/server/benchmarks/">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="../images/benchmarks/benchmark-overview-dark.svg">
      <source media="(prefers-color-scheme: light)" srcset="../images/benchmarks/benchmark-overview-light.svg">
      <img src="../images/benchmarks/benchmark-overview-dark.svg" alt="WuKongIM v3.4.5 阿里雲真實叢集公證效能基準" width="100%">
    </picture>
  </a>
</p>

<p align="center">
  <a href="https://docs.githubim.com/zh/server/benchmarks/">
    <img src="../images/benchmarks/shot-1m-connections.webp" alt="WuKongIM v3.4.5 內建 Web Manager 維運台與百萬連線終端實拍" width="100%">
  </a><br>
  <sub>▶ 阿里雲同可用區 7 機隔離實拍（3 × 16 vCPU / 62 GiB / 1024 GiB ESSD PL2 + 4 台獨立壓測機）。點擊觀看叢集分屏實錄影片與按日活採購清單。</sub>
</p>

| 選型核心指標 | 阿里雲真實叢集實測結果（`v3.4.5`） |
| --- | --- |
| **真實並發長連線** | **`1,000,000` TCP 在線**（單機 `333,333` · 心跳 CPU 僅 `6.2%`）& **`300,000` WebSocket** —— 全程 `0` 錯誤 |
| **叢集持續訊息吞吐** | **`35,000.0 則/秒`**（3 副本強一致 `fsync` 落盤，1 KiB 高熵載荷；極限 `42,444.8/s`）· **`94,557.9 則/秒`**（`no_persist=1` 純記憶體信令/彈幕） |
| **端到端投遞延遲** | **`11.0 ms` `RECV P99`** —— Raft 多數派確認後記憶體直推 Socket，**0 掉訊息** |
| **十萬人大群與 Agent 隔離** | 10 萬人超大群峰值扇出 **`12,220.0 RECV/s`** 期間，同叢集 1v1 私聊 P99 僅波動 **`+18.9 ms`**；`AgentGroup` 按需喚醒減少 **`98.0%`** 無效廣播 |
| **`kill -9` 秒級自癒與成本** | 強殺主節點 **`4.6 秒`**自動選主恢復、**已確認訊息 0 遺失**；單二進位省去 MySQL/Redis/Kafka，同日活伺服器帳單**直降 55%+** |

> 觀看 **叢集真機分屏實錄影片**、查閱**按日活（DAU）伺服器採購速查表**，或花約 US$3.5 按量雲成本 30 分鐘親自重現：[效能基準與選型](https://docs.githubim.com/zh/server/benchmarks/) · [實測圖表與截圖](https://docs.githubim.com/zh/server/benchmarks/results/) · [30 分鐘重現指南](https://docs.githubim.com/zh/server/benchmarks/reproduce/) · [原始防偽證據包（`.tar.zst`）](https://docs.githubim.com/benchmarks/public-bench-v3.4.5.tar.zst)

---

## 30 秒快速上手

任選一種最快捷的方式，立即啟動一套完整的**單節點叢集**（內含 256 雜湊槽、嵌入式 Manager 控制台與聊天 Demo）：

### 方式一：Linux 官方套件庫（APT / DNF）

提供已簽章的穩定版套件庫，支援 **Ubuntu 24.04**、**Debian 13**、**Rocky Linux 9**、**AlmaLinux 9** 與 **RHEL 9**（`amd64/x86_64`），無需安裝 Go。

```bash
# Ubuntu / Debian（Rocky / Alma / RHEL 9 請展開下方區塊）
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo apt update && sudo apt install -y wukongim

# 初始化安全設定（請妥善保存輸出的 Manager 密碼）、啟動並驗證就緒狀態
sudo wukongim init
sudo systemctl enable --now wukongim
curl --fail http://127.0.0.1:5001/readyz
```

收到 `{"ready":true}` 後，即可開啟 **Chat Demo**（`http://127.0.0.1:5001/demo/?lang=zh`）與 **Manager 控制台**（`http://127.0.0.1:5301`）。

<details>
<summary><strong>Rocky / Alma / RHEL 9 指令與遠端 SSH 通道</strong></summary>

```bash
# Rocky Linux / AlmaLinux / RHEL 9
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo dnf -y --disablerepo='*' --enablerepo=wukongim-stable makecache --refresh
sudo dnf install -y wukongim
sudo wukongim init && sudo systemctl enable --now wukongim
```

預設設定僅繫結本機迴路（`127.0.0.1`）。若需從個人電腦透過 SSH 連線存取遠端伺服器：

```bash
ssh -N -L 5001:127.0.0.1:5001 -L 5200:127.0.0.1:5200 -L 5301:127.0.0.1:5301 user@server-ip
```

詳細步驟請參閱 [Linux 部署指南](https://docs.githubim.com/zh/server/deployment/linux/) 與 [多節點叢集部署指南](https://docs.githubim.com/zh/server/deployment/multi-node/)。

</details>

### 方式二：Docker（`linux/amd64` 與 `linux/arm64`）

於 **GHCR**、**Docker Hub** 與 **阿里雲容器映像服務** 同步發布相同雜湊摘要（Digest）的映像，內建 Prometheus。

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

> 中國大陸映像站（相同摘要）：`registry.cn-shanghai.aliyuncs.com/wukongim/wukongim:3.0.0`。完整設定與 Linux 非 root（`10001:10001`）權限說明請參閱 [Docker 部署指南](https://docs.githubim.com/zh/server/deployment/docker/)。

<details>
<summary><strong>方式三：從原始碼於本機一次啟動全部 15 個互動式 Demo</strong></summary>

需要 **Go 1.26+**、**Node.js 22.12+（或 20.19+）** 與 **npm**（內建模擬模型，無需任何 API Key）：

```bash
git clone https://github.com/WuKongIM/WuKongIM.git
cd WuKongIM
node demo/start.mjs
```

指令會在本機迴路啟動 256 雜湊槽的單節點叢集及全部 15 個 Demo 後端，並自動開啟 Demo 首頁。無頭環境可加上 `--no-open`，按 `Ctrl+C` 即可停止。詳見[啟動器指南](../../demo/README.md)。

</details>

---

## 10 行程式碼，送出第一則即時訊息

WuKongIM 與您的業務邏輯徹底解耦：由您的後端服務負責使用者驗證並呼叫 **WuKongIM HTTP API**，客戶端則透過官方 SDK 直接連線至 **WuKongIM 閘道器**。

**1. 在客戶端建立連線並監聽訊息（`easyjssdk`）**

```ts
import { WKIM, WKIMChannelType, WKIMEvent } from 'easyjssdk';

// 從您已驗證的業務後端取得 { uid, token, websocketUrl }
const im = WKIM.init(bootstrap.websocketUrl, {
  uid: bootstrap.uid,
  token: bootstrap.token,
  deviceFlag: 1,
});

im.on(WKIMEvent.Message, (msg) => console.log('收到訊息:', msg.payload));
im.on(WKIMEvent.CustomEvent, (ev) => console.log('AI 串流片段:', ev));

await im.connect();
await im.send('bob', WKIMChannelType.Person, { type: 1, content: 'Hello from WuKongIM!' });
```

**2. 從受信任的業務後端透過 HTTP API 推播**

```bash
# 註冊客戶端連線憑證（僅限受信任的後端呼叫）
curl -fsS -X POST http://127.0.0.1:5001/user/token \
  -H 'Content-Type: application/json' \
  -d '{"uid":"bob","token":"bob-token","device_flag":1,"device_level":1}'

# 傳送持久化即時訊息（base64 payload 內容為 {"type":1,"content":"Hello from WuKongIM!"}）
curl -fsS -X POST http://127.0.0.1:5001/message/send \
  -H 'Content-Type: application/json' \
  -d '{"from_uid":"alice","channel_id":"bob","channel_type":1,"payload":"eyJ0eXBlIjoxLCJjb250ZW50IjoiSGVsbG8gZnJvbSBXdUtvbmdJTSEifQ=="}'
```

> [!IMPORTANT]
> 請務必將 WuKongIM HTTP API 置於受信任的業務後端或已驗證的 API 閘道器之後——其設計刻意將使用者身分識別與業務授權交由您的應用程式主導。搭配離線恢復、對話列表與推播的完整前後端協作請參閱 [WuKongEasySDK 完整能力接入](https://docs.githubim.com/zh/sdk/easy/full-capabilities/)。

### 官方多平台 SDK

> 兩套 SDK 連接同一套 WuKongIM 叢集，**共享 100% 相同的伺服器端能力**（持久化、離線同步、對話/未讀、十萬人大群、多端互踢、Webhook 推播與 AI 串流）。差異僅在於用戶端封裝厚度，**新專案預設推薦 `WuKongEasySDK`**。

| SDK | 定位與封裝邊界 | 支援平台 |
| --- | --- | --- |
| [**WuKongEasySDK**](https://docs.githubim.com/zh/sdk/easy/)（**推薦首選**） | 薄封裝通訊層：只負責連線、收發與即時事件，不侵入應用程式自有儲存與狀態管理；搭配 HTTP API 使用全部伺服器端能力 | Web · iOS · Android · Flutter · Python · Rust · C# · C++ |
| [**WuKongIMSDK**](https://docs.githubim.com/zh/sdk/wukongim/)（選用） | 全託管狀態層（WKProto）：在連線之上額外內建本機資料庫、對話列表、未讀計數與同步回呼 | Android · iOS · JavaScript / Web · Flutter · HarmonyOS |

---

## 全方位可視化叢集維運

每個 `wukongim` 二進位檔皆內嵌 **Manager 維運控制台**（具備 JWT / RBAC 權限保護）、內建 Prometheus 指標、熱路徑診斷、線上雜湊槽遷移以及線上備份與還原功能。

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-cluster-en.webp"><img src="../../resources/readme/manager-cluster-en.webp" alt="WuKongIM Manager 顯示健康運行的 3 節點 Raft 叢集" width="100%"></a><br>
      <strong>3 節點叢集健康度與生命週期</strong> — 即時節點就緒狀態、Raft Controller Leader/Follower 角色與線上雜湊槽排空遷移。
    </td>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-slots-en.webp"><img src="../../resources/readme/manager-slots-en.webp" alt="WuKongIM Manager 顯示分布於 3 副本的 256 雜湊槽狀態" width="100%"></a><br>
      <strong>256 雜湊槽與 Raft 法定人數</strong> — 各雜湊槽副本配置、Quorum 狀態、Leader 均衡度以及提交／套用日誌高度一目了然。
    </td>
  </tr>
</table>

[安全與存取控制](https://docs.githubim.com/zh/server/configuration/security/) · [備份與還原](https://docs.githubim.com/zh/server/operations/backup-and-restore/) · [系統架構](https://docs.githubim.com/zh/server/architecture/) · [維運工具與 `wkcli`](https://docs.githubim.com/zh/server/tools/) · [效能排查手冊](../../docs/development/PERF_TRIAGE.md)

---

## 基於 WuKongIM 建構

### 唐僧叨叨 · TangSengDaoDao

一款開源、可私有化部署的企業級即時通訊產品，提供 **iOS、Android、Web、Windows、macOS 與 Ubuntu Linux** 原生客戶端。底層長連線、訊息路由與持久化儲存由 WuKongIM 負責，而唐僧叨叨專注於完整的聊天介面、聯絡人、群組與企業協作功能。

[官方網站 ↗](https://tsdaodao.com/) · [原始碼與架構說明 ↗](https://github.com/TangSengDaoDao/TangSengDaoDaoServer)

---

## 從原始碼建置與貢獻

本儲存庫固定使用 **Go 1.26.12**。參與開發前請參閱[設定指南](https://docs.githubim.com/zh/server/configuration/)、[儲存庫開發規範](../../AGENTS.md)與 [CI 指南](../../docs/development/CI.md)。

```bash
GOWORK=off go build ./cmd/wukongim ./cmd/wkcli
GOWORK=off go test ./cmd/... ./internal/... ./pkg/... ./scripts/... ./docker/... -count=1
```

前端原始碼位於 [`web/`](../../web/README.md)（Manager 控制台）與 [`demo/`](../../demo/README.md)（15 個內嵌 Demo）；修改 UI 後請重新建置並提交嵌入至 Go 二進位檔的靜態資源。

## 社群與支援

- **問題回報與功能建議**：[GitHub Issues](https://github.com/WuKongIM/WuKongIM/issues)
- **版本發布與更新日誌**：[GitHub Releases](https://github.com/WuKongIM/WuKongIM/releases) · [CHANGELOG.md](../../CHANGELOG.md)
- **WeChat 中文技術社群**：新增 WeChat **`wukongimgo`**，驗證備註請填 `WuKongIM`

## 致謝

WuKongIM 站在眾多優秀開源專案的肩膀上，特別感謝以下專案與社群：

- **儲存引擎與分散式共識**：[CockroachDB Pebble](https://github.com/cockroachdb/pebble) · [etcd/raft](https://github.com/etcd-io/raft)
- **網路、HTTP 與並行處理**：[gnet](https://github.com/panjf2000/gnet) · [ants](https://github.com/panjf2000/ants) · [Gin](https://github.com/gin-gonic/gin) · [Zap](https://github.com/uber-go/zap) · [Cobra](https://github.com/spf13/cobra)
- **可觀測性與協定生態**：[Prometheus](https://github.com/prometheus/prometheus) · [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) · [Eclipse Paho](https://github.com/eclipse-paho/paho.golang)
- **管理控制台與文件網站**：[React](https://github.com/facebook/react) · [Vite](https://github.com/vitejs/vite) · [Tailwind CSS](https://github.com/tailwindlabs/tailwindcss) · [shadcn/ui](https://github.com/shadcn-ui/ui) · [Recharts](https://github.com/recharts/recharts) · [Fumadocs](https://github.com/fuma-nama/fumadocs)

同時誠摯感謝每一位回報 Issue、進行叢集效能測試以及協助改善 WuKongIM 的貢獻者與社群成員。

---

<p align="center">
  如果 WuKongIM 幫您省去了建置與維運複雜通訊架構的負擔，<br>
  <strong>歡迎在 GitHub 上點亮一顆 ⭐ Star</strong>，讓更多開發者發現這個專案！
</p>

<p align="center">
  <a href="https://githubim.com">官方網站</a> ·
  <a href="https://docs.githubim.com/zh/">開發者文件</a> ·
  <a href="https://demo.githubim.com/?lang=zh-TW">線上 Demo</a><br>
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <strong>繁體中文</strong> ·
  <a href="./README.ja.md">日本語</a> ·
  <a href="./README.ko.md">한국어</a> ·
  <a href="./README.es.md">Español</a> ·
  <a href="./README.pt-BR.md">Português</a> ·
  <a href="./README.ru.md">Русский</a><br>
  採用 <a href="../../LICENSE">Apache License 2.0</a> 授權條款。
</p>
