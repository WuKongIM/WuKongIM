import { createTranslator, type DemoLocale } from '../../shared/i18n';

const en = {
  // Page & topbar
  pageTitle: 'Message Trace X-Ray & Diagnostics · WuKongIM Demo',
  backHome: 'Home',
  brandTitle: 'Message Trace X-Ray',
  chipNodeSlots: 'Node #{nodeId} · {hashSlots} Hash Slots · {verdict}',
  verdictWarming: 'WARMING',
  verdictReady: 'READY',
  chipBobOnline: 'Bob: WS Online ({count} recv)',
  chipBobConnecting: 'Bob: Connecting…',
  chipBobOffline: 'Bob: Offline',
  btnDisconnectBob: 'Disconnect Bob',
  btnReconnectBob: 'Reconnect Bob',
  btnNewSession: 'New Session',

  // Guide bar & scenarios
  guideTipInitial:
    'Click ①–④ above to send a real message with X-WK-Trace-ID and inspect microsecond WuKongIM kernel stage latencies and Raft Slot commit progress.',
  guideTipInitializing:
    'Creating X-Ray diagnostics channel, loading 256-hash-slot cluster topology, and sending warm-up traced message…',
  guideTipInitFailed: 'Initialization failed: {error}',
  guideTipTraced:
    'Traced TraceID={traceId}…: captured {count} real kernel stages (seq #{seq}, end-to-end {rttMs} ms).',
  guideTipTracedWithSlots:
    'Traced TraceID={traceId}…: captured {count} real kernel stages (seq #{seq}, end-to-end {rttMs} ms · hit Slot #{slots}).',
  guideTipBlocked:
    'Pre-storage denylist reject verified: returned {reasonName} (reason={reason}) with 0 trace events — proving rejection before Raft/Pebble storage.',
  guideTipSendFailed: 'Send failed: {error}',
  guideTipBurst:
    'Sent {count} concurrent messages in {totalMs} ms (max batch record_count={maxRecordCount}). Click trace pills below to compare microsecond flame timelines.',
  guideTipBurstFailed: 'Burst send failed: {error}',
  guideTipLookupOk:
    'Reverse lookup by client_msg_no succeeded: located all {count} kernel stages for channel_key={channelKey} · seq #{seq}.',
  guideBtnNormal: '① Single Message X-Ray',
  guideBtnBurst: '② Burst 5 Messages (Group-Commit)',
  guideBtnDenylist: '③ Denylist Reject (Zero Storage)',
  guideBtnLookup: '④ ClientMsgNo Lookup (No TraceID)',

  // Sample payloads & compose form
  defaultDraftText: 'Order #2026-XRAY payment confirmed',
  defaultSampleText: 'Hello WuKongIM X-Ray',
  warmupSampleText: 'Initial end-to-end X-Ray trace sample (Hello WuKongIM v3)',
  guideNormalSampleText: 'Single-message end-to-end X-Ray diagnostic sample',
  guideDenylistSampleText: 'Pre-storage denylist gate test message',
  burstPrefix: 'Concurrent Group-Commit trace message',
  lookupSampleText: 'Test message for exact ClientMsgNo reverse lookup',
  panelXrayTitle: '🔬 Kernel Stage Flame Timeline',
  inputPlaceholder: 'Enter any message; auto-injects 32-hex X-WK-Trace-ID…',
  inputAriaLabel: 'Message content to send and trace',
  modeAriaLabel: 'Send mode',
  modeNormal: 'Normal Durable Delivery',
  modeDenylist: 'Denylist Reject (reason=4)',
  btnSendTrace: 'Send & Trace',

  // Lookup banner & timeline
  lookupBannerOk:
    '✓ GET /debug/diagnostics/message?{selector} → status={status} · matched {count} kernel stages (no TraceID needed)',
  lookupBannerErr: 'Reverse lookup failed: {error}',
  timelineEmpty:
    'Send a message above to inspect its real microsecond kernel stage timeline here.',
  traceStatusAccepted: '✅ Persisted & Delivered',
  traceStatusBlocked: '🚫 {reasonName} (reason={reason})',
  metaRttLabel: 'End-to-End RTT',
  metaSeqLabel: 'MessageSeq',
  metaSeqNotPersisted: '0 (Not persisted)',
  metaStagesLabel: 'Kernel Stages',
  metaStagesCount: '{count} steps',
  metaSlowestLabel: 'Slowest Stage',
  metaPreBlocked: 'Pre-blocked',
  blockedExplainTitle: '🛡️ Pre-Storage Permission Gate (Zero Storage Overhead Proof)',
  blockedExplainStep1:
    '1. The kernel rejected this send during permission check, returning {reasonCode} and {seqCode}.',
  blockedExplainStep2:
    '2. Querying {traceEndpoint} returned {statusCode} and {eventsCode}, proving the blocked message never entered the Raft queue and wrote 0 bytes to Pebble disk.',
  debugDisabledTitle: '⚠️ Local Debug Diagnostics API Disabled',
  debugDisabledFallback:
    'Enable observability.debug_api_enable = true and diagnostics.enable = true in wukongim.toml.',

  // Kernel stage labels
  stageReplicaQueueWait: 'Replica Leader Queue Wait',
  stageReplicaLocalDurable: 'Pebble WAL Local Durable Write',
  stageReplicaDurableMuWait: 'Durable Write Mutex Wait',
  stageReplicaDurableAppend: 'Pebble Durable Store Append',
  stageReplicaQuorumWait: 'Raft Quorum Replication Wait',
  stageChannelAppendLocal: 'Channel Ordered Log Append',
  stageChannelAppendForward: 'Channel Leader RPC Forward',
  stageMessageSendDurable: 'Durable Send Total Latency',
  stageRpcClient: 'Cross-Node RPC Client Call',
  stageRpcServer: 'Cross-Node RPC Server Handle',

  // History strip
  historyTitle: 'Session Trace History (click to compare)',
  pillDenied: 'Denied r={reason}',

  // Telemetry panel
  panelTelemetryTitle: '🧭 256 Hash Slots · Raft Slots & Engine Pulse',
  btnRefreshSnapshot: 'Refresh',
  slotsSubtitle:
    'Metadata Raft Slots (/debug/cluster · revision={revision}; highlights +N on session/denylist commits)',
  slotsEmpty: 'No slot snapshot available',
  slotTileTitle: 'Slot #{id}',
  kpiSectionTitle: 'Live Engine Metrics (/top/v1/snapshot)',
  kpiAppendP99: 'Append P99',
  kpiOnlineWs: 'Online WS',
  kpiAppendRate: 'Append Rate',
  kpiMemoryRss: 'Process RSS',
  kpiCpuUsage: 'CPU Usage',
  kpiGoroutines: 'Goroutines',
  routeBoxTitle: 'Gateway Route Discovery (POST /route/batch)',

  // Developer drawer
  devDrawerSummary:
    '🛠️ Developer View · Raw /debug/diagnostics/trace JSON for Selected Trace (click to expand)',
  devDrawerNone: 'None',

  // WebSocket client errors
  wsErrTimeout: 'WebSocket connection timed out',
  wsErrFailed: 'WebSocket connection failed',
  wsErrDisconnected: 'WebSocket disconnected',
  wsErrAuth: 'Authentication failed ({code}): {message}',
  wsErrClosed: 'Connection closed',
  wsErrNotConnected: 'WebSocket is not connected',
  wsErrMethodTimeout: '{method} request timed out',
};

type TraceDict = typeof en;
export type TraceI18nKey = keyof TraceDict;

const zhCN: TraceDict = {
  pageTitle: '消息全链路 X 光透视台 · WuKongIM Demo',
  backHome: '返回首页',
  brandTitle: '消息全链路 X 光透视台',
  chipNodeSlots: '节点 #{nodeId} · {hashSlots} Hash Slots · {verdict}',
  verdictWarming: '预热中',
  verdictReady: '就绪',
  chipBobOnline: '接收端 Bob: WS 在线（收 {count} 条）',
  chipBobConnecting: '接收端 Bob: 连接中…',
  chipBobOffline: '接收端 Bob: 已离线',
  btnDisconnectBob: '断开 Bob',
  btnReconnectBob: '重连 Bob',
  btnNewSession: '新建会话',

  guideTipInitial:
    '点击上方 ①–④ 一键发起带 X-WK-Trace-ID 的真实消息，直接透视 WuKongIM 内核微秒级阶段耗时与 Raft Slot 提交进度！',
  guideTipInitializing:
    '正在创建 X 光诊断演示频道、拉取 256 哈希槽集群拓扑并发送首条预热追踪消息…',
  guideTipInitFailed: '初始化失败：{error}',
  guideTipTraced:
    '已追踪 TraceID={traceId}…：采集到 {count} 个真实内核阶段（seq #{seq}，端到端 {rttMs} ms）！',
  guideTipTracedWithSlots:
    '已追踪 TraceID={traceId}…：采集到 {count} 个真实内核阶段（seq #{seq}，端到端 {rttMs} ms · 命中 Slot #{slots}）！',
  guideTipBlocked:
    '黑名单前置拦截已验证：返回 {reasonName} (reason={reason})，Trace 诊断事件数为 0——证明消息在进入 Raft/Pebble 存储前即被快速拒收！',
  guideTipSendFailed: '发送失败：{error}',
  guideTipBurst:
    '并发连发 {count} 条总耗时 {totalMs} ms（单批最大合批 record_count={maxRecordCount}）！点击下方 Trace 切换标签可逐条比对微秒级火焰条。',
  guideTipBurstFailed: '并发发送失败：{error}',
  guideTipLookupOk:
    '按 client_msg_no 反查成功：定位到 channel_key={channelKey} · seq #{seq} 的全部 {count} 个内核阶段。',
  guideBtnNormal: '① 单条消息全链路 X 光',
  guideBtnBurst: '② 并发连发 5 条（观察批处理落盘）',
  guideBtnDenylist: '③ 黑名单前置拦截（零落盘证明）',
  guideBtnLookup: '④ 按 ClientMsgNo 精确反查（无需 TraceID）',

  defaultDraftText: '订单 #2026-XRAY 支付成功通知',
  defaultSampleText: 'Hello WuKongIM X 光追踪测试',
  warmupSampleText: '首条消息全链路 X 光采样（Hello WuKongIM v3）',
  guideNormalSampleText: '单条全链路 X 光诊断采样消息',
  guideDenylistSampleText: '触发黑名单拦截的前置校验测试消息',
  burstPrefix: '并发 Group-Commit 追踪消息',
  lookupSampleText: '用于 ClientMsgNo 精确反查的测试消息',
  panelXrayTitle: '🔬 消息内核阶段火焰时间轴',
  inputPlaceholder: '输入任意消息内容，自动注入 32 位十六进制 X-WK-Trace-ID…',
  inputAriaLabel: '待发送并追踪的消息内容',
  modeAriaLabel: '发送模式',
  modeNormal: '正常持久投递',
  modeDenylist: '黑名单拦截 (reason=4)',
  btnSendTrace: '发送并透视',

  lookupBannerOk:
    '✓ GET /debug/diagnostics/message?{selector} → status={status} · 命中 {count} 个内核阶段（无需 TraceID 即可精准反查！）',
  lookupBannerErr: '反查失败：{error}',
  timelineEmpty: '点击上方按钮发送消息后，此处将呈现真实内核微秒级时间轴。',
  traceStatusAccepted: '✅ 持久落盘并投递',
  traceStatusBlocked: '🚫 {reasonName} (reason={reason})',
  metaRttLabel: '端到端 RTT',
  metaSeqLabel: 'MessageSeq',
  metaSeqNotPersisted: '0（未落盘）',
  metaStagesLabel: '采集内核阶段',
  metaStagesCount: '{count} 步',
  metaSlowestLabel: '最慢阶段',
  metaPreBlocked: '前置拦截',
  blockedExplainTitle: '🛡️ 前置权限闸门快速拦截（零存储开销证明）',
  blockedExplainStep1:
    '1. 内核在权限校验阶段直接拒绝了该发送请求，返回 {reasonCode}，{seqCode}。',
  blockedExplainStep2:
    '2. 反查 {traceEndpoint} 返回 {statusCode}、{eventsCode}，直接证明被拦截消息未进入 Raft 队列、0 字节写入 Pebble 磁盘。',
  debugDisabledTitle: '⚠️ 未开启本地 Debug 诊断接口',
  debugDisabledFallback:
    '请在 wukongim.toml 开启 observability.debug_api_enable = true 与 diagnostics.enable = true',

  stageReplicaQueueWait: '副本 Leader 队列等待',
  stageReplicaLocalDurable: 'Pebble WAL 本地落盘持久化',
  stageReplicaDurableMuWait: '落盘互斥锁等待',
  stageReplicaDurableAppend: 'Pebble 持久存储写入',
  stageReplicaQuorumWait: 'Raft 法定人数复制确认',
  stageChannelAppendLocal: '频道顺序日志提交定序',
  stageChannelAppendForward: '频道 Leader 跨节点转发',
  stageMessageSendDurable: '持久发送全链路总耗时',
  stageRpcClient: '跨节点 RPC 客户端调用',
  stageRpcServer: '跨节点 RPC 服务端处理',

  historyTitle: '本会话追踪记录（点击切换对比）',
  pillDenied: '拦截 r={reason}',

  panelTelemetryTitle: '🧭 256 哈希槽 · 逻辑 Raft Slot 与引擎脉搏',
  btnRefreshSnapshot: '刷新快照',
  slotsSubtitle:
    '元数据 Raft Slots（/debug/cluster · revision={revision}；会话激活/黑名单变更时高亮 +N）',
  slotsEmpty: '暂无 Slot 快照',
  slotTileTitle: 'Slot #{id}',
  kpiSectionTitle: '引擎实时指标（/top/v1/snapshot）',
  kpiAppendP99: '写入 P99',
  kpiOnlineWs: '在线 WS 连接',
  kpiAppendRate: '写入速率',
  kpiMemoryRss: '进程内存 RSS',
  kpiCpuUsage: 'CPU 占用',
  kpiGoroutines: 'Goroutines',
  routeBoxTitle: '网关路由发现（POST /route/batch）',

  devDrawerSummary:
    '🛠️ 开发者视角 · 当前选中 Trace 原始 /debug/diagnostics/trace JSON（点击展开）',
  devDrawerNone: '无',

  wsErrTimeout: 'WebSocket 连接超时',
  wsErrFailed: 'WebSocket 连接失败',
  wsErrDisconnected: 'WebSocket 已断开',
  wsErrAuth: '鉴权失败 ({code})：{message}',
  wsErrClosed: '连接关闭',
  wsErrNotConnected: 'WebSocket 未连接',
  wsErrMethodTimeout: '{method} 请求超时',
};

const zhTW: TraceDict = {
  pageTitle: '訊息全鏈路 X 光透視台 · WuKongIM Demo',
  backHome: '返回首頁',
  brandTitle: '訊息全鏈路 X 光透視台',
  chipNodeSlots: '節點 #{nodeId} · {hashSlots} 雜湊槽 · {verdict}',
  verdictWarming: '預熱中',
  verdictReady: '就緒',
  chipBobOnline: '接收端 Bob: WS 線上（收 {count} 則）',
  chipBobConnecting: '接收端 Bob: 連線中…',
  chipBobOffline: '接收端 Bob: 已離線',
  btnDisconnectBob: '中斷 Bob',
  btnReconnectBob: '重連 Bob',
  btnNewSession: '新建工作階段',

  guideTipInitial:
    '點擊上方 ①–④ 一鍵傳送帶有 X-WK-Trace-ID 的真實訊息，即時透視 WuKongIM 核心微秒級階段耗時與 Raft Slot 提交進度！',
  guideTipInitializing:
    '正在建立 X 光診斷示範頻道、載入 256 雜湊槽叢集拓樸並傳送首則預熱追蹤訊息…',
  guideTipInitFailed: '初始化失敗：{error}',
  guideTipTraced:
    '已追蹤 TraceID={traceId}…：擷取到 {count} 個真實核心階段（seq #{seq}，端到端 {rttMs} ms）！',
  guideTipTracedWithSlots:
    '已追蹤 TraceID={traceId}…：擷取到 {count} 個真實核心階段（seq #{seq}，端到端 {rttMs} ms · 命中 Slot #{slots}）！',
  guideTipBlocked:
    '黑名單前置攔截已驗證：回傳 {reasonName} (reason={reason})，Trace 診斷事件數為 0——證明訊息在進入 Raft/Pebble 儲存前即遭快速拒收！',
  guideTipSendFailed: '傳送失敗：{error}',
  guideTipBurst:
    '並發連發 {count} 則總耗時 {totalMs} ms（單批最大合併 record_count={maxRecordCount}）！點擊下方 Trace 標籤可逐則比對微秒級火焰圖。',
  guideTipBurstFailed: '並發傳送失敗：{error}',
  guideTipLookupOk:
    '依 client_msg_no 反查成功：定位到 channel_key={channelKey} · seq #{seq} 的全部 {count} 個核心階段。',
  guideBtnNormal: '① 單則訊息全鏈路 X 光',
  guideBtnBurst: '② 並發連發 5 則（觀察批次落盤）',
  guideBtnDenylist: '③ 黑名單前置攔截（零落盤證明）',
  guideBtnLookup: '④ 依 ClientMsgNo 精確反查（免 TraceID）',

  defaultDraftText: '訂單 #2026-XRAY 付款成功通知',
  defaultSampleText: 'Hello WuKongIM X 光追蹤測試',
  warmupSampleText: '首則訊息全鏈路 X 光取樣（Hello WuKongIM v3）',
  guideNormalSampleText: '單則全鏈路 X 光診斷取樣訊息',
  guideDenylistSampleText: '觸發黑名單攔截的前置驗證測試訊息',
  burstPrefix: '並發 Group-Commit 追蹤訊息',
  lookupSampleText: '用於 ClientMsgNo 精確反查的測試訊息',
  panelXrayTitle: '🔬 訊息核心階段火焰時間軸',
  inputPlaceholder: '輸入任意訊息內容，自動注入 32 位十六進位 X-WK-Trace-ID…',
  inputAriaLabel: '待傳送並追蹤的訊息內容',
  modeAriaLabel: '傳送模式',
  modeNormal: '正常持久投遞',
  modeDenylist: '黑名單攔截 (reason=4)',
  btnSendTrace: '傳送並透視',

  lookupBannerOk:
    '✓ GET /debug/diagnostics/message?{selector} → status={status} · 命中 {count} 個核心階段（無需 TraceID 即可精準反查！）',
  lookupBannerErr: '反查失敗：{error}',
  timelineEmpty: '點擊上方按鈕傳送訊息後，此處將呈現真實核心微秒級時間軸。',
  traceStatusAccepted: '✅ 持久落盤並投遞',
  traceStatusBlocked: '🚫 {reasonName} (reason={reason})',
  metaRttLabel: '端到端 RTT',
  metaSeqLabel: 'MessageSeq',
  metaSeqNotPersisted: '0（未落盤）',
  metaStagesLabel: '擷取核心階段',
  metaStagesCount: '{count} 步',
  metaSlowestLabel: '最慢階段',
  metaPreBlocked: '前置攔截',
  blockedExplainTitle: '🛡️ 前置權限閘門快速攔截（零儲存開銷證明）',
  blockedExplainStep1:
    '1. 核心在權限驗證階段直接拒絕該傳送請求，回傳 {reasonCode}、{seqCode}。',
  blockedExplainStep2:
    '2. 反查 {traceEndpoint} 回傳 {statusCode}、{eventsCode}，直接證明被攔截訊息未進入 Raft 佇列，寫入 Pebble 磁碟為 0 位元組。',
  debugDisabledTitle: '⚠️ 未啟用本機 Debug 診斷介面',
  debugDisabledFallback:
    '請在 wukongim.toml 啟用 observability.debug_api_enable = true 與 diagnostics.enable = true',

  stageReplicaQueueWait: '副本 Leader 佇列等待',
  stageReplicaLocalDurable: 'Pebble WAL 本機落盤持久化',
  stageReplicaDurableMuWait: '落盤互斥鎖等待',
  stageReplicaDurableAppend: 'Pebble 持久儲存寫入',
  stageReplicaQuorumWait: 'Raft 法定人數複製確認',
  stageChannelAppendLocal: '頻道順序日誌提交定序',
  stageChannelAppendForward: '頻道 Leader 跨節點轉發',
  stageMessageSendDurable: '持久傳送全鏈路總耗時',
  stageRpcClient: '跨節點 RPC 用戶端呼叫',
  stageRpcServer: '跨節點 RPC 伺服器處理',

  historyTitle: '本工作階段追蹤紀錄（點擊切換比對）',
  pillDenied: '攔截 r={reason}',

  panelTelemetryTitle: '🧭 256 雜湊槽 · 邏輯 Raft Slot 與引擎脈搏',
  btnRefreshSnapshot: '重新整理',
  slotsSubtitle:
    '中繼資料 Raft Slots（/debug/cluster · revision={revision}；工作階段啟用/黑名單變更時高亮度 +N）',
  slotsEmpty: '暫無 Slot 快照',
  slotTileTitle: 'Slot #{id}',
  kpiSectionTitle: '引擎即時指標（/top/v1/snapshot）',
  kpiAppendP99: '寫入 P99',
  kpiOnlineWs: '線上 WS 連線',
  kpiAppendRate: '寫入速率',
  kpiMemoryRss: '行程記憶體 RSS',
  kpiCpuUsage: 'CPU 使用率',
  kpiGoroutines: 'Goroutines',
  routeBoxTitle: '閘道路由探索（POST /route/batch）',

  devDrawerSummary:
    '🛠️ 開發者檢視 · 目前選取 Trace 的原始 /debug/diagnostics/trace JSON（點擊展開）',
  devDrawerNone: '無',

  wsErrTimeout: 'WebSocket 連線逾時',
  wsErrFailed: 'WebSocket 連線失敗',
  wsErrDisconnected: 'WebSocket 已斷線',
  wsErrAuth: '身分驗證失敗 ({code})：{message}',
  wsErrClosed: '連線已關閉',
  wsErrNotConnected: 'WebSocket 尚未連線',
  wsErrMethodTimeout: '{method} 請求逾時',
};

const ja: TraceDict = {
  pageTitle: 'メッセージ全経路 X線トレース · WuKongIM Demo',
  backHome: 'ホーム',
  brandTitle: 'メッセージ X線トレース',
  chipNodeSlots: 'ノード #{nodeId} · {hashSlots} ハッシュスロット · {verdict}',
  verdictWarming: 'ウォームアップ',
  verdictReady: '準備完了',
  chipBobOnline: '受信者 Bob: WS 接続中（受信 {count} 件）',
  chipBobConnecting: '受信者 Bob: 接続中…',
  chipBobOffline: '受信者 Bob: オフライン',
  btnDisconnectBob: 'Bob 切断',
  btnReconnectBob: 'Bob 再接続',
  btnNewSession: '新規セッション',

  guideTipInitial:
    '上の ①–④ をクリックして X-WK-Trace-ID 付きの実際のメッセージを送信し、WuKongIM カーネルのマイクロ秒単位の処理時間と Raft Slot のコミット進捗を確認できます。',
  guideTipInitializing:
    'X線診断チャンネルを作成し、256 ハッシュスロットのクラスター構成を取得して初回トレースを送信中…',
  guideTipInitFailed: '初期化に失敗しました：{error}',
  guideTipTraced:
    'TraceID={traceId}… を追跡完了：{count} 個のカーネルステージを取得（seq #{seq}、E2E {rttMs} ms）。',
  guideTipTracedWithSlots:
    'TraceID={traceId}… を追跡完了：{count} 個のカーネルステージを取得（seq #{seq}、E2E {rttMs} ms · Slot #{slots} 更新）。',
  guideTipBlocked:
    'ブラックリスト事前拒否を確認：{reasonName} (reason={reason})、トレースイベント 0 件 — Raft/Pebble 永続化前に即時拒否された証明です。',
  guideTipSendFailed: '送信に失敗しました：{error}',
  guideTipBurst:
    '{count} 件を同時送信、合計 {totalMs} ms（最大バッチ record_count={maxRecordCount}）。下のトレース履歴から各タイムラインを比較できます。',
  guideTipBurstFailed: 'バースト送信に失敗しました：{error}',
  guideTipLookupOk:
    'client_msg_no による逆引き成功：channel_key={channelKey} · seq #{seq} の全 {count} ステージを特定しました。',
  guideBtnNormal: '① 単一メッセージ X線トレース',
  guideBtnBurst: '② 5件同時送信（Group-Commit）',
  guideBtnDenylist: '③ 拒否リスト事前遮断（書込ゼロ）',
  guideBtnLookup: '④ ClientMsgNo 逆引き（TraceID不要）',

  defaultDraftText: '注文 #2026-XRAY 決済完了通知',
  defaultSampleText: 'Hello WuKongIM X-Ray テスト',
  warmupSampleText: '初回全経路 X線トレースサンプル（Hello WuKongIM v3）',
  guideNormalSampleText: '単一メッセージ全経路 X線診断サンプル',
  guideDenylistSampleText: '拒否リスト事前検証テストメッセージ',
  burstPrefix: '並列 Group-Commit トレースメッセージ',
  lookupSampleText: 'ClientMsgNo 逆引き検証用テストメッセージ',
  panelXrayTitle: '🔬 カーネル処理ステージ・タイムライン',
  inputPlaceholder: '任意のメッセージを入力（32桁16進 X-WK-Trace-ID を自動付与）…',
  inputAriaLabel: '送信・トレースするメッセージ内容',
  modeAriaLabel: '送信モード',
  modeNormal: '通常永続配信',
  modeDenylist: '拒否リスト遮断 (reason=4)',
  btnSendTrace: '送信して解析',

  lookupBannerOk:
    '✓ GET /debug/diagnostics/message?{selector} → status={status} · {count} ステージ検出（TraceID 不要で逆引き完了）',
  lookupBannerErr: '逆引きに失敗しました：{error}',
  timelineEmpty:
    '上のボタンからメッセージを送信すると、マイクロ秒単位のカーネル処理タイムラインが表示されます。',
  traceStatusAccepted: '✅ 永続化・配信完了',
  traceStatusBlocked: '🚫 {reasonName} (reason={reason})',
  metaRttLabel: 'E2E RTT',
  metaSeqLabel: 'MessageSeq',
  metaSeqNotPersisted: '0（未永続化）',
  metaStagesLabel: '取得ステージ',
  metaStagesCount: '{count} 段階',
  metaSlowestLabel: '最遅ステージ',
  metaPreBlocked: '事前遮断',
  blockedExplainTitle: '🛡️ ストレージ前権限ゲートによる即時遮断（書込ゼロの証明）',
  blockedExplainStep1:
    '1. カーネルは権限チェック段階で送信を拒否し、{reasonCode} と {seqCode} を返しました。',
  blockedExplainStep2:
    '2. {traceEndpoint} の照会結果は {statusCode}・{eventsCode} であり、Raft キューにも Pebble ディスクにも 0 バイトしか書き込まれていないことが証明されます。',
  debugDisabledTitle: '⚠️ ローカル Debug 診断 API が無効です',
  debugDisabledFallback:
    'wukongim.toml で observability.debug_api_enable = true と diagnostics.enable = true を有効にしてください。',

  stageReplicaQueueWait: 'レプリカ Leader キュー待機',
  stageReplicaLocalDurable: 'Pebble WAL ローカル永続化書込',
  stageReplicaDurableMuWait: '永続化ミューテックス待機',
  stageReplicaDurableAppend: 'Pebble 永続ストレージ追記',
  stageReplicaQuorumWait: 'Raft クォーラム複製待機',
  stageChannelAppendLocal: 'チャンネル順序ログ追記確定',
  stageChannelAppendForward: 'チャンネル Leader 転送',
  stageMessageSendDurable: '永続送信トータル処理時間',
  stageRpcClient: 'ノード間 RPC クライアント呼出',
  stageRpcServer: 'ノード間 RPC サーバー処理',

  historyTitle: 'このセッションのトレース履歴（クリックで切替比較）',
  pillDenied: '遮断 r={reason}',

  panelTelemetryTitle: '🧭 256 ハッシュスロット · Raft Slot とエンジン脈動',
  btnRefreshSnapshot: '更新',
  slotsSubtitle:
    'メタデータ Raft Slots（/debug/cluster · revision={revision}；セッション作成・拒否リスト更新時に +N を強調）',
  slotsEmpty: 'Slot スナップショットがありません',
  slotTileTitle: 'Slot #{id}',
  kpiSectionTitle: 'リアルタイムエンジン指標（/top/v1/snapshot）',
  kpiAppendP99: '書込 P99',
  kpiOnlineWs: 'オンライン WS',
  kpiAppendRate: '書込レート',
  kpiMemoryRss: 'プロセス RSS',
  kpiCpuUsage: 'CPU 使用率',
  kpiGoroutines: 'Goroutines',
  routeBoxTitle: 'ゲートウェイルート検出（POST /route/batch）',

  devDrawerSummary:
    '🛠️ 開発者ビュー · 選択中トレースの生の /debug/diagnostics/trace JSON（クリックで展開）',
  devDrawerNone: 'なし',

  wsErrTimeout: 'WebSocket 接続がタイムアウトしました',
  wsErrFailed: 'WebSocket 接続に失敗しました',
  wsErrDisconnected: 'WebSocket が切断されました',
  wsErrAuth: '認証に失敗しました ({code}): {message}',
  wsErrClosed: '接続が閉じられました',
  wsErrNotConnected: 'WebSocket が未接続です',
  wsErrMethodTimeout: '{method} リクエストがタイムアウトしました',
};

const ko: TraceDict = {
  pageTitle: '메시지 전구간 X-Ray 추적 · WuKongIM Demo',
  backHome: '홈',
  brandTitle: '메시지 X-Ray 추적',
  chipNodeSlots: '노드 #{nodeId} · {hashSlots} 해시 슬롯 · {verdict}',
  verdictWarming: '워밍업',
  verdictReady: '준비됨',
  chipBobOnline: '수신자 Bob: WS 온라인 (수신 {count}건)',
  chipBobConnecting: '수신자 Bob: 연결 중…',
  chipBobOffline: '수신자 Bob: 오프라인',
  btnDisconnectBob: 'Bob 끊기',
  btnReconnectBob: 'Bob 재연결',
  btnNewSession: '새 세션',

  guideTipInitial:
    '위 ①–④ 버튼을 눌러 X-WK-Trace-ID가 포함된 실제 메시지를 전송하고, WuKongIM 커널의 마이크로초 단계 지연과 Raft Slot 커밋 진행을 바로 확인해 보세요.',
  guideTipInitializing:
    'X-Ray 진단 채널을 생성하고 256 해시 슬롯 클러스터 토폴로지를 불러온 뒤 워밍업 메시지를 전송하는 중…',
  guideTipInitFailed: '초기화 실패: {error}',
  guideTipTraced:
    'TraceID={traceId}… 추적 완료: 실제 커널 단계 {count}개 수집 (seq #{seq}, 종단간 {rttMs} ms).',
  guideTipTracedWithSlots:
    'TraceID={traceId}… 추적 완료: 실제 커널 단계 {count}개 수집 (seq #{seq}, 종단간 {rttMs} ms · Slot #{slots} 반영).',
  guideTipBlocked:
    '차단 목록 사전 거부 검증 완료: {reasonName} (reason={reason}) 반환, 추적 이벤트 0건 — Raft/Pebble 저장 전 즉시 차단되었음을 증명합니다.',
  guideTipSendFailed: '전송 실패: {error}',
  guideTipBurst:
    '{count}건 동시 전송 완료, 총 {totalMs} ms (최대 배치 record_count={maxRecordCount}). 아래 추적 기록을 눌러 타임라인을 비교하세요.',
  guideTipBurstFailed: '동시 전송 실패: {error}',
  guideTipLookupOk:
    'client_msg_no 역조회 성공: channel_key={channelKey} · seq #{seq}의 커널 단계 {count}개를 모두 찾았습니다.',
  guideBtnNormal: '① 단일 메시지 X-Ray 추적',
  guideBtnBurst: '② 5건 동시 전송 (Group-Commit)',
  guideBtnDenylist: '③ 차단 목록 사전 거부 (저장 0건)',
  guideBtnLookup: '④ ClientMsgNo 역조회 (TraceID 불필요)',

  defaultDraftText: '주문 #2026-XRAY 결제 완료 알림',
  defaultSampleText: 'Hello WuKongIM X-Ray 테스트',
  warmupSampleText: '초기 전구간 X-Ray 추적 샘플 (Hello WuKongIM v3)',
  guideNormalSampleText: '단일 메시지 전구간 X-Ray 진단 샘플',
  guideDenylistSampleText: '차단 목록 사전 검증 테스트 메시지',
  burstPrefix: '동시 Group-Commit 추적 메시지',
  lookupSampleText: 'ClientMsgNo 정밀 역조회 테스트 메시지',
  panelXrayTitle: '🔬 커널 단계 플레임 타임라인',
  inputPlaceholder: '메시지를 입력하세요 (32자리 16진수 X-WK-Trace-ID 자동 주입)…',
  inputAriaLabel: '전송 및 추적할 메시지 내용',
  modeAriaLabel: '전송 모드',
  modeNormal: '일반 영속 전달',
  modeDenylist: '차단 목록 거부 (reason=4)',
  btnSendTrace: '전송 및 추적',

  lookupBannerOk:
    '✓ GET /debug/diagnostics/message?{selector} → status={status} · 커널 단계 {count}개 일치 (TraceID 없이 역조회 성공)',
  lookupBannerErr: '역조회 실패: {error}',
  timelineEmpty:
    '위에서 메시지를 전송하면 실제 커널의 마이크로초 단위 타임라인이 여기에 표시됩니다.',
  traceStatusAccepted: '✅ 영속 저장 및 전달됨',
  traceStatusBlocked: '🚫 {reasonName} (reason={reason})',
  metaRttLabel: '종단간 RTT',
  metaSeqLabel: 'MessageSeq',
  metaSeqNotPersisted: '0 (미저장)',
  metaStagesLabel: '수집 커널 단계',
  metaStagesCount: '{count}단계',
  metaSlowestLabel: '최장 단계',
  metaPreBlocked: '사전 차단',
  blockedExplainTitle: '🛡️ 저장 전 권한 게이트 즉시 차단 (저장 비용 0 증명)',
  blockedExplainStep1:
    '1. 커널이 권한 검사 단계에서 요청을 즉시 거부하며 {reasonCode}와 {seqCode}를 반환했습니다.',
  blockedExplainStep2:
    '2. {traceEndpoint} 조회 결과가 {statusCode}, {eventsCode}로 반환되어 차단된 메시지가 Raft 큐에 진입하지 않았고 Pebble 디스크에 0바이트 기록되었음을 증명합니다.',
  debugDisabledTitle: '⚠️ 로컬 Debug 진단 API가 비활성화됨',
  debugDisabledFallback:
    'wukongim.toml에서 observability.debug_api_enable = true 및 diagnostics.enable = true를 활성화하세요.',

  stageReplicaQueueWait: '레플리카 Leader 큐 대기',
  stageReplicaLocalDurable: 'Pebble WAL 로컬 영속 기록',
  stageReplicaDurableMuWait: '영속 쓰기 뮤텍스 대기',
  stageReplicaDurableAppend: 'Pebble 영속 스토리지 추가',
  stageReplicaQuorumWait: 'Raft 쿼럼 복제 확인',
  stageChannelAppendLocal: '채널 순차 로그 커밋 정렬',
  stageChannelAppendForward: '채널 Leader RPC 전달',
  stageMessageSendDurable: '영속 전송 전체 지연 시간',
  stageRpcClient: '노드 간 RPC 클라이언트 호출',
  stageRpcServer: '노드 간 RPC 서버 처리',

  historyTitle: '세션 추적 기록 (클릭하여 비교)',
  pillDenied: '차단 r={reason}',

  panelTelemetryTitle: '🧭 256 해시 슬롯 · Raft Slot 및 엔진 지표',
  btnRefreshSnapshot: '새로고침',
  slotsSubtitle:
    '메타데이터 Raft Slots (/debug/cluster · revision={revision}; 세션/차단 변경 시 +N 강조)',
  slotsEmpty: 'Slot 스냅샷이 없습니다',
  slotTileTitle: 'Slot #{id}',
  kpiSectionTitle: '실시간 엔진 지표 (/top/v1/snapshot)',
  kpiAppendP99: '쓰기 P99',
  kpiOnlineWs: '온라인 WS',
  kpiAppendRate: '쓰기 속도',
  kpiMemoryRss: '프로세스 RSS',
  kpiCpuUsage: 'CPU 사용률',
  kpiGoroutines: 'Goroutines',
  routeBoxTitle: '게이트웨이 라우트 탐색 (POST /route/batch)',

  devDrawerSummary:
    '🛠️ 개발자 보기 · 선택한 Trace의 원본 /debug/diagnostics/trace JSON (클릭하여 펼치기)',
  devDrawerNone: '없음',

  wsErrTimeout: 'WebSocket 연결 시간이 초과되었습니다',
  wsErrFailed: 'WebSocket 연결에 실패했습니다',
  wsErrDisconnected: 'WebSocket 연결이 끊어졌습니다',
  wsErrAuth: '인증 실패 ({code}): {message}',
  wsErrClosed: '연결이 닫혔습니다',
  wsErrNotConnected: 'WebSocket이 연결되지 않았습니다',
  wsErrMethodTimeout: '{method} 요청 시간이 초과되었습니다',
};

const es: TraceDict = {
  pageTitle: 'Rayos X y Diagnóstico de Mensajes · WuKongIM Demo',
  backHome: 'Inicio',
  brandTitle: 'Rayos X de Mensajes',
  chipNodeSlots: 'Nodo #{nodeId} · {hashSlots} Hash Slots · {verdict}',
  verdictWarming: 'INICIANDO',
  verdictReady: 'LISTO',
  chipBobOnline: 'Bob: WS en línea ({count} rec.)',
  chipBobConnecting: 'Bob: Conectando…',
  chipBobOffline: 'Bob: Desconectado',
  btnDisconnectBob: 'Desconectar Bob',
  btnReconnectBob: 'Reconectar Bob',
  btnNewSession: 'Nueva sesión',

  guideTipInitial:
    'Haz clic en ①–④ arriba para enviar un mensaje real con X-WK-Trace-ID e inspeccionar latencias en microsegundos del kernel WuKongIM y el avance de Raft Slots.',
  guideTipInitializing:
    'Creando canal de diagnóstico, cargando topología de 256 hash slots del clúster y enviando mensaje inicial…',
  guideTipInitFailed: 'Error de inicialización: {error}',
  guideTipTraced:
    'Trazado TraceID={traceId}…: {count} etapas reales del kernel (seq #{seq}, RTT {rttMs} ms).',
  guideTipTracedWithSlots:
    'Trazado TraceID={traceId}…: {count} etapas reales del kernel (seq #{seq}, RTT {rttMs} ms · Slot #{slots}).',
  guideTipBlocked:
    'Rechazo previo por lista negra verificado: {reasonName} (reason={reason}), 0 eventos — bloqueado antes de Raft/Pebble.',
  guideTipSendFailed: 'Error al enviar: {error}',
  guideTipBurst:
    'Ráfaga de {count} mensajes en {totalMs} ms (máx. lote record_count={maxRecordCount}). Selecciona una traza abajo para comparar.',
  guideTipBurstFailed: 'Error en envío en ráfaga: {error}',
  guideTipLookupOk:
    'Búsqueda por client_msg_no exitosa: {count} etapas encontradas para channel_key={channelKey} · seq #{seq}.',
  guideBtnNormal: '① Traza de mensaje único',
  guideBtnBurst: '② Ráfaga de 5 (Group-Commit)',
  guideBtnDenylist: '③ Rechazo lista negra (0 disco)',
  guideBtnLookup: '④ Buscar por ClientMsgNo',

  defaultDraftText: 'Aviso de pago confirmado: pedido #2026-XRAY',
  defaultSampleText: 'Hola WuKongIM X-Ray',
  warmupSampleText: 'Muestra inicial de traza X-Ray (Hello WuKongIM v3)',
  guideNormalSampleText: 'Muestra de diagnóstico X-Ray de mensaje único',
  guideDenylistSampleText: 'Mensaje de prueba de bloqueo previo por lista negra',
  burstPrefix: 'Mensaje concurrente Group-Commit',
  lookupSampleText: 'Mensaje de prueba para búsqueda por ClientMsgNo',
  panelXrayTitle: '🔬 Línea de tiempo del kernel',
  inputPlaceholder: 'Escribe un mensaje; inyecta X-WK-Trace-ID de 32 hex…',
  inputAriaLabel: 'Contenido del mensaje a enviar y trazar',
  modeAriaLabel: 'Modo de envío',
  modeNormal: 'Entrega durable normal',
  modeDenylist: 'Lista negra (reason=4)',
  btnSendTrace: 'Enviar y trazar',

  lookupBannerOk:
    '✓ GET /debug/diagnostics/message?{selector} → status={status} · {count} etapas halladas (sin TraceID)',
  lookupBannerErr: 'Búsqueda fallida: {error}',
  timelineEmpty:
    'Envía un mensaje arriba para ver aquí la línea de tiempo real en microsegundos del kernel.',
  traceStatusAccepted: '✅ Persistido y entregado',
  traceStatusBlocked: '🚫 {reasonName} (reason={reason})',
  metaRttLabel: 'RTT extremo',
  metaSeqLabel: 'MessageSeq',
  metaSeqNotPersisted: '0 (No guardado)',
  metaStagesLabel: 'Etapas kernel',
  metaStagesCount: '{count} pasos',
  metaSlowestLabel: 'Etapa lenta',
  metaPreBlocked: 'Pre-bloqueado',
  blockedExplainTitle: '🛡️ Bloqueo previo por permisos (prueba de cero escritura)',
  blockedExplainStep1:
    '1. El kernel rechazó la solicitud al validar permisos, devolviendo {reasonCode} y {seqCode}.',
  blockedExplainStep2:
    '2. Consultar {traceEndpoint} devolvió {statusCode} y {eventsCode}, probando que el mensaje nunca entró en la cola Raft y escribió 0 bytes en Pebble.',
  debugDisabledTitle: '⚠️ API local de diagnóstico Debug deshabilitada',
  debugDisabledFallback:
    'Activa observability.debug_api_enable = true y diagnostics.enable = true en wukongim.toml.',

  stageReplicaQueueWait: 'Espera en cola del líder de réplica',
  stageReplicaLocalDurable: 'Escritura durable local Pebble WAL',
  stageReplicaDurableMuWait: 'Espera de mutex de escritura durable',
  stageReplicaDurableAppend: 'Anexado en almacén durable Pebble',
  stageReplicaQuorumWait: 'Espera de quórum de replicación Raft',
  stageChannelAppendLocal: 'Anexado ordenado al log del canal',
  stageChannelAppendForward: 'Reenvío RPC al líder del canal',
  stageMessageSendDurable: 'Latencia total de envío durable',
  stageRpcClient: 'Llamada RPC cliente entre nodos',
  stageRpcServer: 'Procesamiento RPC servidor entre nodos',

  historyTitle: 'Historial de trazas de la sesión (clic para comparar)',
  pillDenied: 'Bloq. r={reason}',

  panelTelemetryTitle: '🧭 256 Hash Slots · Raft Slots y pulso del motor',
  btnRefreshSnapshot: 'Actualizar',
  slotsSubtitle:
    'Raft Slots de metadatos (/debug/cluster · revision={revision}; resalta +N en cambios de sesión/lista negra)',
  slotsEmpty: 'Sin instantánea de slots',
  slotTileTitle: 'Slot #{id}',
  kpiSectionTitle: 'Métricas en vivo (/top/v1/snapshot)',
  kpiAppendP99: 'Escritura P99',
  kpiOnlineWs: 'WS en línea',
  kpiAppendRate: 'Tasa escritura',
  kpiMemoryRss: 'Memoria RSS',
  kpiCpuUsage: 'Uso de CPU',
  kpiGoroutines: 'Goroutines',
  routeBoxTitle: 'Descubrimiento de ruta (POST /route/batch)',

  devDrawerSummary:
    '🛠️ Vista dev · JSON sin procesar /debug/diagnostics/trace de la traza actual (clic para abrir)',
  devDrawerNone: 'Ninguna',

  wsErrTimeout: 'Tiempo de espera agotado al conectar WebSocket',
  wsErrFailed: 'Error de conexión WebSocket',
  wsErrDisconnected: 'WebSocket desconectado',
  wsErrAuth: 'Error de autenticación ({code}): {message}',
  wsErrClosed: 'Conexión cerrada',
  wsErrNotConnected: 'WebSocket no conectado',
  wsErrMethodTimeout: 'Tiempo agotado en solicitud {method}',
};

const ptBR: TraceDict = {
  pageTitle: 'Raio-X e Diagnóstico de Mensagens · WuKongIM Demo',
  backHome: 'Início',
  brandTitle: 'Raio-X de Mensagens',
  chipNodeSlots: 'Nó #{nodeId} · {hashSlots} Hash Slots · {verdict}',
  verdictWarming: 'AQUECENDO',
  verdictReady: 'PRONTO',
  chipBobOnline: 'Bob: WS online ({count} rec.)',
  chipBobConnecting: 'Bob: Conectando…',
  chipBobOffline: 'Bob: Offline',
  btnDisconnectBob: 'Desconectar Bob',
  btnReconnectBob: 'Reconectar Bob',
  btnNewSession: 'Nova sessão',

  guideTipInitial:
    'Clique em ①–④ acima para enviar uma mensagem real com X-WK-Trace-ID e inspecionar latências em microssegundos do kernel WuKongIM e commits dos Raft Slots.',
  guideTipInitializing:
    'Criando canal de diagnóstico, carregando topologia de 256 hash slots do cluster e enviando mensagem inicial…',
  guideTipInitFailed: 'Falha na inicialização: {error}',
  guideTipTraced:
    'Rastreado TraceID={traceId}…: {count} estágios reais do kernel (seq #{seq}, RTT {rttMs} ms).',
  guideTipTracedWithSlots:
    'Rastreado TraceID={traceId}…: {count} estágios reais do kernel (seq #{seq}, RTT {rttMs} ms · Slot #{slots}).',
  guideTipBlocked:
    'Bloqueio pré-armazenamento verificado: {reasonName} (reason={reason}), 0 eventos — rejeitado antes do Raft/Pebble.',
  guideTipSendFailed: 'Falha no envio: {error}',
  guideTipBurst:
    'Rajada de {count} mensagens em {totalMs} ms (máx. lote record_count={maxRecordCount}). Clique nos rastreios abaixo para comparar.',
  guideTipBurstFailed: 'Falha no envio em rajada: {error}',
  guideTipLookupOk:
    'Busca por client_msg_no concluída: {count} estágios encontrados para channel_key={channelKey} · seq #{seq}.',
  guideBtnNormal: '① Raio-X de 1 mensagem',
  guideBtnBurst: '② Rajada de 5 (Group-Commit)',
  guideBtnDenylist: '③ Bloqueio prévio (0 disco)',
  guideBtnLookup: '④ Buscar por ClientMsgNo',

  defaultDraftText: 'Aviso de pagamento confirmado: pedido #2026-XRAY',
  defaultSampleText: 'Olá WuKongIM X-Ray',
  warmupSampleText: 'Amostra inicial de rastreio X-Ray (Hello WuKongIM v3)',
  guideNormalSampleText: 'Amostra diagnóstica X-Ray de mensagem única',
  guideDenylistSampleText: 'Mensagem de teste de bloqueio prévio na lista negra',
  burstPrefix: 'Mensagem concorrente Group-Commit',
  lookupSampleText: 'Mensagem de teste para busca por ClientMsgNo',
  panelXrayTitle: '🔬 Linha do tempo do kernel',
  inputPlaceholder: 'Digite uma mensagem; injeta X-WK-Trace-ID de 32 hex…',
  inputAriaLabel: 'Conteúdo da mensagem para enviar e rastrear',
  modeAriaLabel: 'Modo de envio',
  modeNormal: 'Entrega durável normal',
  modeDenylist: 'Lista negra (reason=4)',
  btnSendTrace: 'Enviar e rastrear',

  lookupBannerOk:
    '✓ GET /debug/diagnostics/message?{selector} → status={status} · {count} estágios encontrados (sem TraceID)',
  lookupBannerErr: 'Falha na busca: {error}',
  timelineEmpty:
    'Envie uma mensagem acima para visualizar aqui a linha do tempo real em microssegundos do kernel.',
  traceStatusAccepted: '✅ Persistida e entregue',
  traceStatusBlocked: '🚫 {reasonName} (reason={reason})',
  metaRttLabel: 'RTT total',
  metaSeqLabel: 'MessageSeq',
  metaSeqNotPersisted: '0 (Não gravada)',
  metaStagesLabel: 'Estágios kernel',
  metaStagesCount: '{count} etapas',
  metaSlowestLabel: 'Mais lento',
  metaPreBlocked: 'Pré-bloqueada',
  blockedExplainTitle: '🛡️ Barreira pré-armazenamento (prova de zero escrita)',
  blockedExplainStep1:
    '1. O kernel rejeitou o envio na validação de permissão, retornando {reasonCode} e {seqCode}.',
  blockedExplainStep2:
    '2. Consultar {traceEndpoint} retornou {statusCode} e {eventsCode}, provando que a mensagem nunca entrou na fila Raft e gravou 0 bytes no Pebble.',
  debugDisabledTitle: '⚠️ API local de diagnóstico Debug desativada',
  debugDisabledFallback:
    'Ative observability.debug_api_enable = true e diagnostics.enable = true no wukongim.toml.',

  stageReplicaQueueWait: 'Espera na fila do líder de réplica',
  stageReplicaLocalDurable: 'Gravação durável local Pebble WAL',
  stageReplicaDurableMuWait: 'Espera de mutex de gravação durável',
  stageReplicaDurableAppend: 'Anexação no armazenamento Pebble',
  stageReplicaQuorumWait: 'Espera de quórum de replicação Raft',
  stageChannelAppendLocal: 'Anexação ordenada no log do canal',
  stageChannelAppendForward: 'Encaminhamento RPC ao líder do canal',
  stageMessageSendDurable: 'Latência total do envio durável',
  stageRpcClient: 'Chamada RPC cliente entre nós',
  stageRpcServer: 'Processamento RPC servidor entre nós',

  historyTitle: 'Histórico de rastreios da sessão (clique para comparar)',
  pillDenied: 'Bloq. r={reason}',

  panelTelemetryTitle: '🧭 256 Hash Slots · Raft Slots e pulso do motor',
  btnRefreshSnapshot: 'Atualizar',
  slotsSubtitle:
    'Raft Slots de metadados (/debug/cluster · revision={revision}; destaca +N em commits de sessão/bloqueio)',
  slotsEmpty: 'Sem snapshot de slots',
  slotTileTitle: 'Slot #{id}',
  kpiSectionTitle: 'Métricas ao vivo (/top/v1/snapshot)',
  kpiAppendP99: 'Escrita P99',
  kpiOnlineWs: 'WS online',
  kpiAppendRate: 'Taxa escrita',
  kpiMemoryRss: 'Memória RSS',
  kpiCpuUsage: 'Uso de CPU',
  kpiGoroutines: 'Goroutines',
  routeBoxTitle: 'Descoberta de rota (POST /route/batch)',

  devDrawerSummary:
    '🛠️ Visão dev · JSON bruto /debug/diagnostics/trace do rastreio atual (clique para expandir)',
  devDrawerNone: 'Nenhum',

  wsErrTimeout: 'Tempo esgotado ao conectar WebSocket',
  wsErrFailed: 'Falha na conexão WebSocket',
  wsErrDisconnected: 'WebSocket desconectado',
  wsErrAuth: 'Falha na autenticação ({code}): {message}',
  wsErrClosed: 'Conexão encerrada',
  wsErrNotConnected: 'WebSocket não conectado',
  wsErrMethodTimeout: 'Tempo esgotado na requisição {method}',
};

const ru: TraceDict = {
  pageTitle: 'X-Ray трассировка сообщений · WuKongIM Demo',
  backHome: 'Главная',
  brandTitle: 'X-Ray трассировка',
  chipNodeSlots: 'Узел #{nodeId} · {hashSlots} хеш-слотов · {verdict}',
  verdictWarming: 'ПРОГРЕВ',
  verdictReady: 'ГОТОВ',
  chipBobOnline: 'Bob: WS онлайн ({count} пол.)',
  chipBobConnecting: 'Bob: Подключение…',
  chipBobOffline: 'Bob: Офлайн',
  btnDisconnectBob: 'Откл. Bob',
  btnReconnectBob: 'Подкл. Bob',
  btnNewSession: 'Новая сессия',

  guideTipInitial:
    'Нажмите ①–④ выше, чтобы отправить реальное сообщение с X-WK-Trace-ID и увидеть микросекундные этапы ядра WuKongIM и прогресс Raft Slot.',
  guideTipInitializing:
    'Создание диагностического канала, загрузка топологии 256 хеш-слотов кластера и отправка пробного сообщения…',
  guideTipInitFailed: 'Ошибка инициализации: {error}',
  guideTipTraced:
    'Трасса TraceID={traceId}…: собрано {count} этапов ядра (seq #{seq}, RTT {rttMs} мс).',
  guideTipTracedWithSlots:
    'Трасса TraceID={traceId}…: собрано {count} этапов ядра (seq #{seq}, RTT {rttMs} мс · Slot #{slots}).',
  guideTipBlocked:
    'Предварительный отказ по чёрному списку подтверждён: {reasonName} (reason={reason}), 0 событий — отсечено до Raft/Pebble.',
  guideTipSendFailed: 'Ошибка отправки: {error}',
  guideTipBurst:
    'Отправлено {count} параллельно за {totalMs} мс (макс. пакет record_count={maxRecordCount}). Выберите трассу ниже для сравнения.',
  guideTipBurstFailed: 'Ошибка пакетной отправки: {error}',
  guideTipLookupOk:
    'Поиск по client_msg_no успешен: найдено {count} этапов для channel_key={channelKey} · seq #{seq}.',
  guideBtnNormal: '① X-Ray одного сообщения',
  guideBtnBurst: '② 5 сообщений (Group-Commit)',
  guideBtnDenylist: '③ Чёрный список (0 записи)',
  guideBtnLookup: '④ Поиск по ClientMsgNo',

  defaultDraftText: 'Заказ #2026-XRAY: оплата подтверждена',
  defaultSampleText: 'Привет, WuKongIM X-Ray',
  warmupSampleText: 'Начальный образец X-Ray трассировки (Hello WuKongIM v3)',
  guideNormalSampleText: 'Пробное сообщение сквозной X-Ray диагностики',
  guideDenylistSampleText: 'Тест предварительной блокировки по чёрному списку',
  burstPrefix: 'Параллельное сообщение Group-Commit',
  lookupSampleText: 'Тест обратного поиска по ClientMsgNo',
  panelXrayTitle: '🔬 Временная шкала этапов ядра',
  inputPlaceholder: 'Введите сообщение; 32-hex X-WK-Trace-ID добавится сам…',
  inputAriaLabel: 'Текст сообщения для отправки и трассировки',
  modeAriaLabel: 'Режим отправки',
  modeNormal: 'Надёжная доставка',
  modeDenylist: 'Чёрный список (reason=4)',
  btnSendTrace: 'Отправить',

  lookupBannerOk:
    '✓ GET /debug/diagnostics/message?{selector} → status={status} · найдено этапов: {count} (без TraceID)',
  lookupBannerErr: 'Ошибка поиска: {error}',
  timelineEmpty:
    'Отправьте сообщение выше, чтобы увидеть здесь микросекундную шкалу этапов ядра.',
  traceStatusAccepted: '✅ Сохранено и доставлено',
  traceStatusBlocked: '🚫 {reasonName} (reason={reason})',
  metaRttLabel: 'Сквозной RTT',
  metaSeqLabel: 'MessageSeq',
  metaSeqNotPersisted: '0 (Не сохранено)',
  metaStagesLabel: 'Этапы ядра',
  metaStagesCount: '{count} шагов',
  metaSlowestLabel: 'Медленный этап',
  metaPreBlocked: 'Отсечено',
  blockedExplainTitle: '🛡️ Фильтр прав до хранилища (доказательство нулевой записи)',
  blockedExplainStep1:
    '1. Ядро отклонило отправку на этапе проверки прав, вернув {reasonCode} и {seqCode}.',
  blockedExplainStep2:
    '2. Запрос {traceEndpoint} вернул {statusCode} и {eventsCode}, доказывая, что сообщение не попало в очередь Raft и записало 0 байт в Pebble.',
  debugDisabledTitle: '⚠️ Локальный Debug API диагностики отключён',
  debugDisabledFallback:
    'Включите observability.debug_api_enable = true и diagnostics.enable = true в wukongim.toml.',

  stageReplicaQueueWait: 'Ожидание очереди лидера реплики',
  stageReplicaLocalDurable: 'Локальная запись Pebble WAL',
  stageReplicaDurableMuWait: 'Ожидание мьютекса записи',
  stageReplicaDurableAppend: 'Запись в хранилище Pebble',
  stageReplicaQuorumWait: 'Ожидание кворума репликации Raft',
  stageChannelAppendLocal: 'Упорядоченная запись в лог канала',
  stageChannelAppendForward: 'RPC-пересылка лидеру канала',
  stageMessageSendDurable: 'Общее время надёжной отправки',
  stageRpcClient: 'Межузловой RPC-вызов клиента',
  stageRpcServer: 'Межузловая RPC-обработка сервера',

  historyTitle: 'История трасс сессии (нажмите для сравнения)',
  pillDenied: 'Отказ r={reason}',

  panelTelemetryTitle: '🧭 256 хеш-слотов · Raft Slots и пульс движка',
  btnRefreshSnapshot: 'Обновить',
  slotsSubtitle:
    'Raft Slots метаданных (/debug/cluster · revision={revision}; подсветка +N при коммитах сессии/списка)',
  slotsEmpty: 'Нет снимка слотов',
  slotTileTitle: 'Slot #{id}',
  kpiSectionTitle: 'Метрики движка (/top/v1/snapshot)',
  kpiAppendP99: 'Запись P99',
  kpiOnlineWs: 'Онлайн WS',
  kpiAppendRate: 'Скорость записи',
  kpiMemoryRss: 'Память RSS',
  kpiCpuUsage: 'Нагрузка ЦП',
  kpiGoroutines: 'Горутины',
  routeBoxTitle: 'Маршрутизация шлюза (POST /route/batch)',

  devDrawerSummary:
    '🛠️ Для разработчиков · Исходный JSON /debug/diagnostics/trace выбранной трассы (развернуть)',
  devDrawerNone: 'Нет',

  wsErrTimeout: 'Таймаут подключения WebSocket',
  wsErrFailed: 'Ошибка подключения WebSocket',
  wsErrDisconnected: 'WebSocket отключён',
  wsErrAuth: 'Ошибка авторизации ({code}): {message}',
  wsErrClosed: 'Соединение закрыто',
  wsErrNotConnected: 'WebSocket не подключён',
  wsErrMethodTimeout: 'Таймаут запроса {method}',
};

export const TRACE_I18N: Record<DemoLocale, TraceDict> = {
  en,
  'zh-CN': zhCN,
  'zh-TW': zhTW,
  ja,
  ko,
  es,
  'pt-BR': ptBR,
  ru,
};

const translator = createTranslator(TRACE_I18N);
export const t = translator.t;
export const tFor = translator.tFor;
