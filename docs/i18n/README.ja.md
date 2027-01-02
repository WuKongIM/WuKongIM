<p align="center">
  <a href="https://demo.githubim.com/?lang=ja">
    <img src="../../resources/readme/wukongim-hero.webp" alt="WuKongIM — たった一つのバイナリで、リアルタイムメッセージング基盤のすべてを。" width="100%">
  </a>
</p>

<h2 align="center">たった一つのバイナリで、リアルタイムメッセージング基盤のすべてを。</h2>

<p align="center">
  <strong>チャット、AI ストリーミング、Agent ワークフロー、カスタマーサポート、ライブ配信、IoT</strong> のためのオープンソース・セルフホスト型リアルタイムメッセージングエンジン。<br>
  Pebble ストレージ、256 スロット Raft クラスタリング、組み込みオブザーバビリティを標準搭載 — <strong>MySQL、Redis、Kafka、Etcd は一切不要です。</strong>
</p>

<p align="center">
  <a href="https://github.com/WuKongIM/WuKongIM/releases/tag/v3.4.6"><img src="https://img.shields.io/badge/release-v3.4.6-2EA44F?style=flat-square" alt="v3.4.6"></a>
  <a href="https://github.com/WuKongIM/WuKongIM/stargazers"><img src="https://img.shields.io/github/stars/WuKongIM/WuKongIM?style=flat-square&color=FF7E52&logo=github" alt="GitHub Stars"></a>
  <a href="../../go.mod"><img src="https://img.shields.io/badge/Go-1.26%2B-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26+"></a>
  <a href="https://pkg.go.dev/github.com/WuKongIM/WuKongIM"><img src="https://pkg.go.dev/badge/github.com/WuKongIM/WuKongIM.svg" alt="Go Reference"></a>
  <a href="https://goreportcard.com/report/github.com/WuKongIM/WuKongIM"><img src="https://goreportcard.com/badge/github.com/WuKongIM/WuKongIM?style=flat-square" alt="Go Report Card"></a>
  <a href="https://app.codecov.io/gh/WuKongIM/WuKongIM"><img src="https://codecov.io/gh/WuKongIM/WuKongIM/graph/badge.svg?style=flat-square" alt="Codecov"></a>
  <a href="https://docs.githubim.com/en/server/deployment/docker/"><img src="https://img.shields.io/badge/Docker-amd64%20%7C%20arm64-2496ED?style=flat-square&logo=docker&logoColor=white" alt="Docker マルチアーキテクチャ"></a>
  <a href="../../LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue?style=flat-square" alt="Apache 2.0"></a>
  <a href="https://demo.githubim.com/?lang=ja"><img src="https://img.shields.io/badge/Live%20Demo-15%20Scenarios-FF6B42?style=flat-square" alt="15 のライブデモ"></a>
  <a href="https://docs.githubim.com/en/server/benchmarks/"><img src="https://img.shields.io/badge/Benchmarks-v3.4.5%20Audited-0E8A16?style=flat-square" alt="v3.4.5 Audited Benchmarks"></a>
</p>

<p align="center">
  <a href="https://demo.githubim.com/?lang=ja"><strong>15 のライブデモを体験 ↗</strong></a> ·
  <a href="https://docs.githubim.com/en/server/benchmarks/"><strong>ベンチマーク (v3.4.5) ↗</strong></a> ·
  <a href="#30-秒クイックスタート">クイックスタート</a> ·
  <a href="#なぜ-wukongim-なのか">アーキテクチャ</a> ·
  <a href="https://docs.githubim.com/en/">ドキュメント</a> ·
  <a href="https://docs.githubim.com/v3">v3.0.0 リリース</a>
</p>

<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <a href="./README.zh-TW.md">繁體中文</a> ·
  <strong>日本語</strong> ·
  <a href="./README.ko.md">한국어</a> ·
  <a href="./README.es.md">Español</a> ·
  <a href="./README.pt-BR.md">Português</a> ·
  <a href="./README.ru.md">Русский</a>
</p>

> [!TIP]
> - **AI コーディングエージェント（Claude Code、Codex、Cursor）で開発していますか？** 公式 Skill をインストール（`npx skills add WuKongIM/WuKongIM --skill wukongim-dev`）し、`wukongim dev` で 256 スロットの単一ノードクラスター・サンドボックスを起動するか、[`llms.txt`](https://docs.githubim.com/llms.txt) と [AI 統合ガイド](https://docs.githubim.com/en/guide/integration/ai-agents/) をエージェントに渡してください。
> - **WuKongIM v3.0.0 が一般提供（GA）されました。** v2 または以前の v3 ベータ版からアップグレードする場合は、[アップグレード＆オフライン移行ガイド](https://docs.githubim.com/en/server/operations/upgrade-and-migration/)（`wkcli migrate`）をご確認ください。

---

## ライブデモで体験する

実稼働中の WuKongIM クラスター上で動く **15 のエンドツーエンドシナリオ** を **[demo.githubim.com](https://demo.githubim.com/?lang=ja)** で公開しています。インストールも LLM API キーも不要で、任意のプレビューをクリックするだけでブラウザからすぐに試せます。

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/streamdemo/?lang=ja"><img src="../../resources/readme/stream-demo.webp" alt="AI ストリーミング応答デモ" width="100%"></a><br>
      <strong>AI ストリーミング応答</strong> · <a href="https://demo.githubim.com/streamdemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/streamdemo/README.md">ソースコード</a><br>
      永続チャネル上で LLM の逐次出力を配信。生成途中のキャンセル、エラー境界処理、再接続時の履歴復旧に対応します。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/agentdemo/?lang=ja"><img src="../../resources/readme/agent-demo.webp" alt="Agent ツール呼び出し＆承認デモ" width="100%"></a><br>
      <strong>Agent タスクアシスタント</strong> · <a href="https://demo.githubim.com/agentdemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/agentdemo/README.md">ソースコード</a><br>
      リアルタイムのツール呼び出しトレース、Human-in-the-Loop 承認カード、一時停止・キャンセルをマルチデバイス同期かつ永続監査付きで実現します。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/supportdemo/?lang=ja"><img src="../../resources/readme/support-demo.webp" alt="カスタマーサポート AI＆有人引き継ぎデモ" width="100%"></a><br>
      <strong>カスタマーサポートデスク</strong> · <a href="https://demo.githubim.com/supportdemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/supportdemo/README.md">ソースコード</a><br>
      AI による一次対応から有人オペレーターへのシームレスな引き継ぎ。分離されたチャネルで訪問者の会話コンテキストを完全に保持します。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/livedemo/?lang=ja"><img src="../../resources/readme/live-demo.webp" alt="ライブルーム＆弾幕コメントデモ" width="100%"></a><br>
      <strong>ライブルーム＆弾幕コメント</strong> · <a href="https://demo.githubim.com/livedemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/livedemo/README.md">ソースコード</a><br>
      一時的なリアルタイム弾幕、バーストいいね、配信者の固定アナウンス、ルーム単位のミュート管理、再接続スナップショット復旧を実装。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/mqttdemo/?lang=ja"><img src="../../resources/readme/mqtt-demo.webp" alt="MQTT 5 スマートストア IoT×IM デモ" width="100%"></a><br>
      <strong>MQTT 5 スマートストア（IoT × IM）</strong> · <a href="https://demo.githubim.com/mqttdemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/mqttdemo/README.md">ソースコード</a><br>
      冷凍庫アラーム、リモート制御コマンド、QoS 1 受信確認、オフラインセッション滞留復旧、そして店舗スタッフ間の直接 IM 連携を単一クラスターで統合。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/demo/?lang=ja"><img src="../../resources/readme/chat-demo-en.png" alt="1対1＆グループチャットデモ" width="100%"></a><br>
      <strong>1 対 1＆グループチャット</strong> · <a href="https://demo.githubim.com/demo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/chatdemo/README.md">ソースコード</a><br>
      順序保証配信、メッセージ編集、マルチデバイスセッション、オフライン履歴復旧に対応（<a href="../../resources/readme/chat-demo-mobile-cn.webp">モバイルレイアウト</a>にも対応）。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/swarmdemo/?lang=ja"><img src="../../resources/readme/swarm-demo.webp" alt="Multi-Agent Swarm 協調デモ" width="100%"></a><br>
      <strong>Multi-Agent Swarm</strong> · <a href="https://demo.githubim.com/swarmdemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/swarmdemo/README.md">ソースコード</a><br>
      マルチエージェントグループ協調（<code>ChannelType 12</code>）。選択的ウェイクアップ、<code>stream.finish</code> 引き継ぎ、派生 Thread、ループ防止ガードを搭載。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/multidevicedemo/?lang=ja"><img src="../../resources/readme/multidevice-demo.webp" alt="マルチデバイス同期＆キックアウトデモ" width="100%"></a><br>
      <strong>マルチデバイス同期＆強制ログアウト</strong> · <a href="https://demo.githubim.com/multidevicedemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/multidevicedemo/README.md">ソースコード</a><br>
      スマホ・PC・マルチタブ Web Slave 間のクロスプラットフォーム同期、同種 Master の排他キック、セッション／デバイス単位の失効、オフライン追従同期。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/webhookdemo/?lang=ja"><img src="../../resources/readme/webhook-demo.webp" alt="Webhook モデレーション＆オフラインプッシュデモ" width="100%"></a><br>
      <strong>Webhook モデレーション＆オフラインプッシュ</strong> · <a href="https://demo.githubim.com/webhookdemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/webhookdemo/README.md">ソースコード</a><br>
      HMAC 署名検証付き <code>msg.before_send</code> の許可・マスキング書き換え・カスタム拒否に加え、冪等な <code>msg.offline</code> プッシュ通知とセッション状態イベントを実演。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/collabdemo/?lang=ja"><img src="../../resources/readme/collab-demo.webp" alt="チームコラボ＆メッセージ進化デモ" width="100%"></a><br>
      <strong>チームコラボ＆メッセージ進化</strong> · <a href="https://demo.githubim.com/collabdemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/collabdemo/README.md">ソースコード</a><br>
      <code>409</code> 楽観的ロックによるインプレース編集、派生 <code>t1/2</code> スレッド、Event Lane を用いたリアルタイムリアクション＆承認カード。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/groupguarddemo/?lang=ja"><img src="../../resources/readme/groupguard-demo.webp" alt="グループガバナンス＆プライバシー境界デモ" width="100%"></a><br>
      <strong>グループガバナンス＆プライバシー境界</strong> · <a href="https://demo.githubim.com/groupguarddemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/groupguarddemo/README.md">ソースコード</a><br>
      <code>JoinSeq</code> による参加前履歴の隔離、<code>DeletedToSeq</code> による再出現しない履歴消去、アナウンス用ホワイトリスト、ミュート、拒否リスト、BAN 制御。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/cmddemo/?lang=ja"><img src="../../resources/readme/cmd-demo.webp" alt="SyncOnce CMD＆サイレントプッシュデモ" width="100%"></a><br>
      <strong>SyncOnce CMD＆サイレントプッシュ</strong> · <a href="https://demo.githubim.com/cmddemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/cmddemo/README.md">ソースコード</a><br>
      System UID の <code>sync_once=1</code> による高信頼コマンド配信（オフライン順序リプレイ＆ACK）、<code>no_persist=1</code> 一時信号との対比、チャット一覧の汚染ゼロ。
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/whiteboarddemo/?lang=ja"><img src="../../resources/readme/whiteboard-demo.webp" alt="リアルタイム共同ホワイトボードデモ" width="100%"></a><br>
      <strong>リアルタイム共同ホワイトボード</strong> · <a href="https://demo.githubim.com/whiteboarddemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/whiteboarddemo/README.md">ソースコード</a><br>
      二層リアルタイム協調：<code>no_persist=1</code> による一時カーソル＆描画プレビュー（永続化ゼロ）と、<code>message_seq</code> 順序保証の永続ベクターリプレイ＆オフライン追従。
    </td>
    <td width="50%" valign="top">
      <a href="https://demo.githubim.com/calldemo/?lang=ja"><img src="../../resources/readme/call-demo.webp" alt="音声・ビデオ通話シグナリングデモ" width="100%"></a><br>
      <strong>音声／ビデオ通話シグナリング</strong> · <a href="https://demo.githubim.com/calldemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/calldemo/README.md">ソースコード</a><br>
      本番向け WebRTC/VoIP シグナリング：<code>/user/onlinestatus</code> オンライン検知、スマホ＋PC 同時着信（<code>no_persist=1</code>）、他端末の即時着信停止（<code>sync_once=1</code>）、永続通話ログカード。
    </td>
  </tr>
  <tr>
    <td colspan="2" valign="top">
      <a href="https://demo.githubim.com/tracedemo/?lang=ja"><img src="../../resources/readme/trace-demo.webp" alt="メッセージトレース X-Ray＆診断デモ" width="100%"></a><br>
      <strong>メッセージトレース X-Ray＆診断</strong> · <a href="https://demo.githubim.com/tracedemo/?lang=ja">ライブデモ ↗</a> · <a href="../../demo/tracedemo/README.md">ソースコード</a><br>
      32 桁の 16 進数 <code>X-WK-Trace-ID</code> ヘッダーを注入し、<code>/debug/diagnostics/trace</code> からマイクロ秒単位の Pebble WAL＆Quorum フレームタイムライン、Group-Commit バッチ化、ストレージ前段の拒否リスト遮断証明（<code>reason=4</code>）、<code>client_msg_no</code> 逆引き、256 スロット Raft トポロジ、ライブ <code>/top/v1/snapshot</code> テレメトリを可視化します。
    </td>
  </tr>
</table>

---

## なぜ WuKongIM なのか？

多くのチームは、ベンダーロックインを伴う MAU 課金の商用 SaaS を払い続けるか、あるいは信頼性の高いメッセージングを実現するためだけに MySQL、Redis、Kafka、Etcd、独自の同期ワーカー、監視スタックを組み合わせるかの二択を迫られます。

**WuKongIM は、メッセージングコアのすべてを 1 つのセルフホスト型 Go バイナリに集約します。**

<p align="center">
  <img src="../../resources/readme/architecture-en.svg" alt="WuKongIM v3 シングルバイナリアーキテクチャ — 外部依存ゼロ" width="100%">
</p>

### 本番スケールを見据えた設計

| 柱 | 標準搭載の機能 |
| --- | --- |
| **外部ミドルウェア不要** | Pebble によるメッセージ／メタデータ永続化、Raft レプリケーション、オンラインバックアップ＆リストアを内蔵。DB・キャッシュ・MQ の個別運用が不要です。 |
| **統一クラスターモデル（1 → N）** | 1 台構成でも**シングルノードクラスター**として複数ノード構成とまったく同じ 256 ハッシュスロット Raft パスを実行。業務ロジックを変更せずオンラインでノード追加・ドレインが可能です。 |
| **10 万人規模グループ対応** | マルチコア `gnet` ゲートウェイ、有界バックプレッシャーキュー、永続 Channel Authority Promises により、高負荷下でもチャネル単位の順序保証配信とオフライン同期を実現。 |
| **AI＆マルチプロトコルネイティブ** | バイナリ WKProto（TCP / WS / WSS）、JSON-RPC、永続インクリメンタル AI ストリーム（`POST /message/event`）、MQTT 5（プレビュー）、HTTP API、同期 `before_send` Webhook をサポート。 |
| **高い拡張性とオブザーバビリティ** | サンドボックス化されたホットリロード `.wkp` プラグイン、組み込み Web Manager、同梱 Prometheus、統合 CLI `wkcli`（`top`、`bench`、`db`、`migrate`）、読み取り専用 Operations MCP を標準装備。 |
| **100% 自社オーナーシップ** | Apache 2.0 ライセンス。UI、アカウント体系、権限管理、データすべてを自社アプリケーション側で完全に所有できます。 |

### 監査済みクラウド実測ベンチマーク（`v3.4.5`）

<p align="center">
  <a href="https://docs.githubim.com/en/server/benchmarks/">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="../images/benchmarks/benchmark-overview-en-dark.svg">
      <source media="(prefers-color-scheme: light)" srcset="../images/benchmarks/benchmark-overview-en-light.svg">
      <img src="../images/benchmarks/benchmark-overview-en-dark.svg" alt="WuKongIM v3.4.5 Audited Alibaba Cloud Cluster Benchmark" width="100%">
    </picture>
  </a>
</p>

<p align="center">
  <a href="https://docs.githubim.com/en/server/benchmarks/">
    <img src="../images/benchmarks/shot-1m-connections.webp" alt="WuKongIM v3.4.5 Web Manager & Benchmark Terminal (1,000,000 Live Connections)" width="100%">
  </a><br>
  <sub>▶ Alibaba Cloud 実機クラスター収録（3 × 16 vCPU / 62 GiB / 1024 GiB ESSD PL2 + 専用負荷ホスト 4 台）。クリックして分割画面ライブ録画と DAU 別サーバー構成表を見る。</sub>
</p>

| 選定の重要指標 | Alibaba Cloud 実測結果（`v3.4.5`） |
| --- | --- |
| **同時長寿命接続数** | **`1,000,000` TCP**（`333,333`/ノード · ハートビート CPU `6.2%`）＆ **`300,000` WebSocket** — エラー `0` |
| **持続メッセージスループット** | **`35,000.0 msg/s`**（3 レプリカ Raft `fsync`、1 KiB 高エントロピー；ピーク `42,444.8/s`）· **`94,557.9 msg/s`**（`no_persist=1` 高速シグナリング） |
| **エンドツーエンド配信遅延** | **`11.0 ms` `RECV P99`** — Raft コミットから直接ソケット配信、**メッセージ損失 0** |
| **10 万人グループ＆Agent 分離** | 10 万人グループ配信（**`12,220.0 RECV/s`**）中も並行 1v1 チャット P99 変動はわずか **`+18.9 ms`**；`AgentGroup` で不要配信を **`98.0%` 削減** |
| **`kill -9` 自動復旧＆コスト削減** | Leader 強制終了から **`4.6 秒`**で自動復旧（**損失 0**）；単一バイナリで MySQL/Redis/Kafka 不要、サーバー費用を **55% 以上削減** |

> **実機クラスターのライブ録画**と **DAU 別サーバー構成早見表**、30 分再現手順はこちら：[ベンチマーク＆構成設計](https://docs.githubim.com/en/server/benchmarks/) · [グラフ＆実機スクリーンショット](https://docs.githubim.com/en/server/benchmarks/results/) · [30 分再現ガイド](https://docs.githubim.com/en/server/benchmarks/reproduce/) · [生エビデンスバンドル（`.tar.zst`）](https://docs.githubim.com/benchmarks/public-bench-v3.4.5.tar.zst)

---

## 30 秒クイックスタート

お好みの方法で、**シングルノードクラスター**（256 ハッシュスロット、組み込み Manager、チャットデモ同梱）をすぐに起動できます。

### 方法 1: Linux パッケージ（APT / DNF）

**Ubuntu 24.04**、**Debian 13**、**Rocky Linux 9**、**AlmaLinux 9**、**RHEL 9**（`amd64/x86_64`）向けの署名済み安定版リポジトリを提供しています。Go のインストールは不要です。

```bash
# Ubuntu / Debian（Rocky / Alma / RHEL 9 は下の折り畳みを参照）
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo apt update && sudo apt install -y wukongim

# セキュア設定の初期化（表示される Manager パスワードを控えてください）、起動、ヘルスチェック
sudo wukongim init
sudo systemctl enable --now wukongim
curl --fail http://127.0.0.1:5001/readyz
```

`{"ready":true}` が返ったら、ブラウザで **Chat Demo**（`http://127.0.0.1:5001/demo/?lang=en`）と **Manager**（`http://127.0.0.1:5301`）を開けます。

<details>
<summary><strong>Rocky / Alma / RHEL 9 コマンド＆リモート SSH トンネル</strong></summary>

```bash
# Rocky Linux / AlmaLinux / RHEL 9
curl -fsSL https://packages.githubim.com/repo | sudo sh
sudo dnf -y --disablerepo='*' --enablerepo=wukongim-stable makecache --refresh
sudo dnf install -y wukongim
sudo wukongim init && sudo systemctl enable --now wukongim
```

初期設定はループバック（`127.0.0.1`）にバインドされます。手元の PC から SSH 経由でアクセスするには以下を実行します。

```bash
ssh -N -L 5001:127.0.0.1:5001 -L 5200:127.0.0.1:5200 -L 5301:127.0.0.1:5301 user@server-ip
```

詳細は [Linux デプロイガイド](https://docs.githubim.com/en/server/deployment/linux/) および [マルチノードクラスターガイド](https://docs.githubim.com/en/server/deployment/multi-node/) をご覧ください。

</details>

### 方法 2: Docker（`linux/amd64` & `linux/arm64`）

**GHCR**、**Docker Hub**、**Alibaba Cloud Registry** へ同一ダイジェストで公開しており、Prometheus も同梱しています。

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

> 中国本土向けミラー（同一ダイジェスト）：`registry.cn-shanghai.aliyuncs.com/wukongim/wukongim:3.0.0`。詳細な手順と Linux 非 root ユーザー（`10001:10001`）の権限設定については [Docker ガイド](https://docs.githubim.com/en/server/deployment/docker/) を参照してください。

<details>
<summary><strong>方法 3: ソースから 15 個すべてのインタラクティブデモをローカル起動する</strong></summary>

**Go 1.26+**、**Node.js 22.12+（または 20.19+）**、**npm** が必要です（内蔵シミュレートモデルを使用するため API キーは不要です）。

```bash
git clone https://github.com/WuKongIM/WuKongIM.git
cd WuKongIM
node demo/start.mjs
```

ローカルのループバック上で 256 スロットのシングルノードクラスターと全 15 デモバックエンドを起動し、Demo ホームを自動で開きます。ヘッドレス環境では `--no-open` を指定し、`Ctrl+C` で停止できます。詳細は[ランチャーガイド](../../demo/README.md)を参照してください。

</details>

---

## 10 行で最初のリアルタイムメッセージを送受信

WuKongIM は業務ロジックと明確に疎結合な設計です。自社バックエンドがユーザー認証を行って **WuKongIM HTTP API** を呼び出し、クライアントは公式 SDK 経由で **WuKongIM ゲートウェイ** へ直接接続します。

**1. クライアント側で接続・受信する（`easyjssdk`）**

```ts
import { WKIM, WKIMChannelType, WKIMEvent } from 'easyjssdk';

// 認証済みの自社バックエンドから { uid, token, websocketUrl } を取得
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

**2. 信頼できるバックエンドからプッシュ送信する（`HTTP API`）**

```bash
# クライアント接続トークンを登録（信頼できるバックエンド専用）
curl -fsS -X POST http://127.0.0.1:5001/user/token \
  -H 'Content-Type: application/json' \
  -d '{"uid":"bob","token":"bob-token","device_flag":1,"device_level":1}'

# 永続リアルタイムメッセージを配信（base64 payload: {"type":1,"content":"Hello from WuKongIM!"}）
curl -fsS -X POST http://127.0.0.1:5001/message/send \
  -H 'Content-Type: application/json' \
  -d '{"from_uid":"alice","channel_id":"bob","channel_type":1,"payload":"eyJ0eXBlIjoxLCJjb250ZW50IjoiSGVsbG8gZnJvbSBXdUtvbmdJTSEifQ=="}'
```

> [!IMPORTANT]
> WuKongIM HTTP API は必ず信頼できるバックエンドまたは認証済み API ゲートウェイの背後に配置してください。ユーザー認証と業務認可はアプリケーション側へ委譲する設計となっています。オフライン復元・会話一覧・プッシュ通知を含む連携手順は [WuKongEasySDK フル機能ガイド](https://docs.githubim.com/en/sdk/easy/full-capabilities/) をご覧ください。

### 公式クライアント SDK

> 両 SDK は同一の WuKongIM クラスターに接続し、**サーバー側機能は 100% 共通**です（永続化、オフライン同期、会話一覧・未読管理、10 万人グループ、マルチデバイス同期、Webhook プッシュ、AI ストリーミング）。違いはクライアント側の状態ラップ範囲のみで、**新規プロジェクトは `WuKongEasySDK` を標準推奨**としています。

| SDK | クライアント層の役割 | 対応プラットフォーム |
| --- | --- | --- |
| [**WuKongEasySDK**](https://docs.githubim.com/en/sdk/easy/)（**推奨**） | 薄い通信層 SDK：接続・送受信・リアルタイムイベントに専念し、アプリ側の状態管理や DB を束縛せず HTTP API と組み合わせて全サーバー機能を利用 | Web · iOS · Android · Flutter · Python · Rust · C# · C++ |
| [**WuKongIMSDK**](https://docs.githubim.com/en/sdk/wukongim/)（任意） | 状態管理内蔵 SDK（WKProto）：接続に加えローカル保存・会話一覧・未読カウント・同期フックを SDK 側で管理 | Android · iOS · JavaScript / Web · Flutter · HarmonyOS |

---

## 高い可視性でクラスターを運用

すべての `wukongim` バイナリに **Manager 運用コンソール**（JWT / RBAC 保護付き）、組み込み Prometheus メトリクス、ホットパス診断、オンラインスロット移行、オンラインバックアップ＆リストアが内蔵されています。

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-cluster-en.webp"><img src="../../resources/readme/manager-cluster-en.webp" alt="正常稼働中の 3 ノード Raft クラスターを表示する WuKongIM Manager" width="100%"></a><br>
      <strong>3 ノードクラスターの健全性とライフサイクル</strong> — ノードのライブ稼働状態、Raft Controller の Leader/Follower、オンラインスロットドレインを一元管理。
    </td>
    <td width="50%" valign="top">
      <a href="../../resources/readme/manager-slots-en.webp"><img src="../../resources/readme/manager-slots-en.webp" alt="3 レプリカに分散された 256 ハッシュスロットを表示する WuKongIM Manager" width="100%"></a><br>
      <strong>256 ハッシュスロット＆Raft クォーラム</strong> — スロットごとのレプリカ配置、クォーラム状態、Leader バランス、コミット／適用インデックスを可視化。
    </td>
  </tr>
</table>

[セキュリティとアクセス制御](https://docs.githubim.com/en/server/configuration/security/) · [バックアップ＆リストア](https://docs.githubim.com/en/server/operations/backup-and-restore/) · [アーキテクチャ](https://docs.githubim.com/en/server/architecture/) · [運用と `wkcli`](https://docs.githubim.com/en/server/tools/) · [パフォーマンス診断ランブック](../../docs/development/PERF_TRIAGE.md)

---

## WuKongIM 採用事例

### TangSengDaoDao · 唐僧叨叨

**iOS、Android、Web、Windows、macOS、Ubuntu Linux** 向けのネイティブクライアントを備えた、オープンソース・セルフホスト型エンタープライズチャット製品です。永続接続・メッセージルーティング・ストレージを WuKongIM が担い、TangSengDaoDao がチャット UI・連絡先・グループ・企業向け機能を提供しています。

[公式サイト ↗](https://tsdaodao.com/) · [ソースコード＆アーキテクチャ ↗](https://github.com/TangSengDaoDao/TangSengDaoDaoServer)

---

## ビルドとコントリビュート

本リポジトリは **Go 1.26.12** にバージョン固定しています。[設定ガイド](https://docs.githubim.com/en/server/configuration/)、[リポジトリ規約](../../AGENTS.md)、[CI ガイド](../../docs/development/CI.md)をご確認ください。

```bash
GOWORK=off go build ./cmd/wukongim ./cmd/wkcli
GOWORK=off go test ./cmd/... ./internal/... ./pkg/... ./scripts/... ./docker/... -count=1
```

フロントエンドのソースは [`web/`](../../web/README.md)（Manager）および [`demo/`](../../demo/README.md)（15 の組み込みデモ）にあります。UI 変更後は埋め込みアセットを再ビルドしてコミットしてください。

## コミュニティ＆サポート

- **バグ報告・機能リクエスト**：[GitHub Issues](https://github.com/WuKongIM/WuKongIM/issues)
- **リリース＆変更履歴**：[GitHub Releases](https://github.com/WuKongIM/WuKongIM/releases) · [CHANGELOG.md](../../CHANGELOG.md)
- **WeChat コミュニティ（中国語）**：WeChat で **`wukongimgo`** を追加（申請メモに `WuKongIM` と記載）

## 謝辞

WuKongIM は素晴らしいオープンソースプロジェクトの恩恵を受けて成り立っています。特に以下のプロジェクトに深く感謝いたします。

- **ストレージ＆分散合意**：[CockroachDB Pebble](https://github.com/cockroachdb/pebble) · [etcd/raft](https://github.com/etcd-io/raft)
- **ネットワーク・HTTP・並行処理**：[gnet](https://github.com/panjf2000/gnet) · [ants](https://github.com/panjf2000/ants) · [Gin](https://github.com/gin-gonic/gin) · [Zap](https://github.com/uber-go/zap) · [Cobra](https://github.com/spf13/cobra)
- **オブザーバビリティ＆プロトコル**：[Prometheus](https://github.com/prometheus/prometheus) · [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) · [Eclipse Paho](https://github.com/eclipse-paho/paho.golang)
- **Manager コンソール＆ドキュメント**：[React](https://github.com/facebook/react) · [Vite](https://github.com/vitejs/vite) · [Tailwind CSS](https://github.com/tailwindlabs/tailwindcss) · [shadcn/ui](https://github.com/shadcn-ui/ui) · [Recharts](https://github.com/recharts/recharts) · [Fumadocs](https://github.com/fuma-nama/fumadocs)

また、Issue の報告やクラスターベンチマーク、コード改善にご協力いただいたすべてのコントリビューターとコミュニティメンバーの皆様に感謝申し上げます。

---

<p align="center">
  WuKongIM が複雑なメッセージング基盤の構築・運用の手間を省くのに役立ったら、<br>
  ぜひ GitHub で <strong>⭐ Star</strong> をお願いします — より多くの開発者に届ける力になります！
</p>

<p align="center">
  <a href="https://githubim.com">公式サイト</a> ·
  <a href="https://docs.githubim.com/en/">ドキュメント</a> ·
  <a href="https://demo.githubim.com/?lang=ja">ライブデモ</a><br>
  <a href="../../README.md">English</a> ·
  <a href="../../README_CN.md">简体中文</a> ·
  <a href="./README.zh-TW.md">繁體中文</a> ·
  <strong>日本語</strong> ·
  <a href="./README.ko.md">한국어</a> ·
  <a href="./README.es.md">Español</a> ·
  <a href="./README.pt-BR.md">Português</a> ·
  <a href="./README.ru.md">Русский</a><br>
  <a href="../../LICENSE">Apache License 2.0</a> の下でライセンスされています。
</p>
