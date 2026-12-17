import { createTranslator, type DemoLocale } from '../../shared/i18n';

const en = {
  pageTitle: 'Realtime Collaborative Whiteboard · WuKongIM Demo',
  backHome: 'Back to Home',
  brandTitle: 'Realtime Collaborative Whiteboard',
  btnNewBoard: 'New Board',

  topStatusBothConnected: 'Dual WS live sync ●',
  topStatusBobOffline: 'Bob offline · Alice strokes queuing',
  topStatusConnecting: 'Connecting…',

  guideBtnCurve: '① Auto-draw collab curve (transient preview + durable persist)',
  guideBtnSparkles: '② Emit 5 cursor pulses (no_persist=1, 0 persisted)',
  guideBtnOffline: '③ Bob disconnects while Alice draws → Reconnect catch-up',
  guideBtnReload: '④ Simulate page reload (100% restore from kernel)',

  guideTipInitial:
    'Drag on either canvas to draw together in real time, or run a walkthrough below to observe dual-layer sync: transient cursors (no_persist=1) + durable strokes (message_seq)!',
  guideTipInitializing: 'Creating collaborative whiteboard channel and connecting both WebSockets…',
  guideTipReady:
    'Both canvases are live! Draw directly on either board, or click ①–④ above to try dual-layer sync.',
  guideTipInitFailed: 'Initialization failed: {error}',
  guideTipBobReconnected:
    'Bob reconnected and caught up {count} offline durable ops via /channel/messagesync (now at seq #{seq})!',
  guideTipCurveRunning:
    'Walkthrough ①: Alice is drawing a collaborative curve — streaming no_persist=1 live cursor & dashed preview first, then persisting durable seq on lift…',
  guideTipCurveDone:
    'Walkthrough ① complete: streamed high-frequency transient previews without persisting, then persisted the stroke as seq #{seq} on Bob’s canvas!',
  guideTipSparklesRunning:
    'Walkthrough ②: firing 5 no_persist=1 transient cursor pulses — watch ripples on Bob’s canvas while durable seq stays unchanged!',
  guideTipSparklesDone:
    'Walkthrough ② complete: broadcast 5 transient pulses in real time while durable seq stayed at #{seq} (0 rows written to Pebble)!',
  guideTipOfflineRunning:
    'Walkthrough ③: disconnecting Bob, having Alice draw a box + arrow while offline, then reconnecting Bob for incremental catch-up…',
  guideTipOfflineDone:
    'Walkthrough ③ complete: 2 shapes drawn while Bob was offline were caught up in order via /channel/messagesync — both boards are at seq #{seq}!',
  guideTipReloadRunning:
    'Walkthrough ④: cleared both in-memory canvases — restoring 100% of vector shapes purely from WuKongIM /channel/messagesync durable logs…',
  guideTipReloadDone:
    'Walkthrough ④ complete: replayed {aliceCount} durable ops (Bob: {bobCount}) from the kernel — 100% restored, while {transientCount} transient frames never polluted storage!',

  metricTransientLabel: 'Transient frames (no_persist=1)',
  metricTransientSub: 'Cursor moves / live preview / pulses · 0 persisted',
  metricDurableLabel: 'Durable stroke order (message_seq)',
  metricDurableSub: 'Strokes / shapes / undo / clear · strictly monotonic',
  metricShapesLabel: 'Canvas elements (Alice / Bob)',
  metricShapesSub: 'Deterministically replayed from durable log',

  aliceBoardTitle: 'Designer Alice (Primary Canvas)',
  aliceFooterHint: 'Drag to sync live to Bob on the right',
  bobBoardTitle: 'Teammate Bob (Collab Canvas)',
  bobFooterHint: 'Drawing here also syncs live to Alice',

  wsStatusConnected: 'WS Online ●',
  wsStatusConnecting: 'Connecting…',
  wsStatusDisconnected: 'Disconnected',
  wsStatusOfflineSimulated: 'Simulated Offline',

  btnSimulateOffline: 'Simulate Offline',
  btnReconnectCatchup: 'Reconnect & Catch Up',

  bobOverlayTitle: '📵 Bob is currently offline',
  bobOverlayDesc:
    'Keep drawing on Alice’s canvas on the left — new strokes stay safely queued in the WuKongIM channel log. Click below to reconnect and replay in order.',
  btnOverlayReconnect: 'Reconnect & Catch Up Now',

  seqFootSynced: 'Synced seq #{seq} · {count} elements',
  seqFootLag: 'Synced seq #{seq} ({lag} behind · auto catch-up on reconnect)',

  colorSwatchTitle: 'Stroke color',
  toolPen: 'Pen',
  toolRect: 'Rect',
  toolArrow: 'Arrow',
  actionUndo: 'Undo',
  actionClear: 'Clear',

  opKindStroke: 'stroke',
  opKindRect: 'rect',
  opKindArrow: 'arrow',
  opKindUndo: 'undo',
  opKindClear: 'clear',

  devDrawerSummary:
    '🛠️ Developer View · Dual-layer stream (no_persist=1 transient / durable message_seq / /channel/messagesync) (click to expand)',
  logCount: '{count} entries',
  logTransientPulse: '{from} -> {to} transient pulse ({x},{y}) · messageSeq={seq} (not persisted)',
  logDurableRecv: '[{receiver} recv] {actor} {opKind} · seq #{seq} (persisted & ordered)',
  logSyncResult: '/channel/messagesync ({role}, startSeq={startSeq}) returned {count} durable ops · latest seq #{maxSeq}',
  logBobDisconnected:
    'Bob disconnected WebSocket (no transient cursors while offline; durable strokes remain in kernel log)',
  logChannelCreated: 'Created group channel {channelId} (channel_type=2); Alice & Bob WebSockets ready',

  errWsTimeout: 'WebSocket connection timed out',
  errWsFailed: 'WebSocket connection failed',
  errWsDisconnected: 'WebSocket disconnected',
  errAuthFailed: 'Authentication failed ({code}): {message}',
  errConnClosed: 'Connection closed',
  errWsNotConnected: 'WebSocket not connected',
  errRpcTimeout: '{method} request timed out',
};

export type WhiteboardMessageKey = keyof typeof en;

export const CATALOG: Record<DemoLocale, typeof en> = {
  en,
  'zh-CN': {
    pageTitle: '多人实时协同画板 · WuKongIM Demo',
    backHome: '返回首页',
    brandTitle: '多人实时协同画板',
    btnNewBoard: '新建画板',

    topStatusBothConnected: '双端 WS 实时同步中 ●',
    topStatusBobOffline: 'Bob 离线 · Alice 笔画持久排队中',
    topStatusConnecting: '正在建联…',

    guideBtnCurve: '① 自动画协同曲线（瞬态预览 + 持久落盘）',
    guideBtnSparkles: '② 发射 5 次光标脉冲（no_persist=1 零落盘）',
    guideBtnOffline: '③ Bob 断网期间 Alice 作画 → 重连补帧',
    guideBtnReload: '④ 模拟刷新页面（从内核 100% 还原）',

    guideTipInitial:
      '直接在任意画布拖动鼠标即可实时协同绘制，或点击下方一键演练观察「瞬态光标 (no_persist=1) + 持久笔画 (message_seq)」双层协同！',
    guideTipInitializing: '正在创建实时协同画板频道并连接双端 WebSocket…',
    guideTipReady: '双端画布已连通！直接用鼠标在任一画布绘画，或点击上方 ①–④ 一键体验双层协同。',
    guideTipInitFailed: '初始化失败：{error}',
    guideTipBobReconnected:
      'Bob 已重连并通过 /channel/messagesync 增量补齐了离线期间的 {count} 笔持久操作（当前 seq #{seq}）！',
    guideTipCurveRunning:
      '演练 ①：Alice 正在画一条协同曲线——先发 no_persist=1 实时光标与虚线预览，抬笔后落盘持久 seq…',
    guideTipCurveDone:
      '演练 ① 完成：拖动过程发出了高频瞬态预览（不落盘），落笔确认持久化为 seq #{seq} 并同步到 Bob 画布！',
    guideTipSparklesRunning:
      '演练 ②：连续发射 5 次 no_persist=1 瞬态光标脉冲，注意看 Bob 画布出现涟漪动画，但持久 seq 完全不变！',
    guideTipSparklesDone:
      '演练 ② 完成：已实时广播 5 次瞬态脉冲，持久 seq 仍停留在 #{seq}（0 条写入 Pebble 存储）！',
    guideTipOfflineRunning:
      '演练 ③：先让 Bob 断网离线，Alice 在离线期间画一个标注框 + 箭头，随后 Bob 重连自动增量补帧…',
    guideTipOfflineDone:
      '演练 ③ 完成：Bob 离线期间落下的 2 笔图形已通过 /channel/messagesync 按序追平，双端 seq 均为 #{seq}！',
    guideTipReloadRunning:
      '演练 ④：已清空前端内存画布，正在仅凭 WuKongIM /channel/messagesync 持久日志 100% 还原矢量画布…',
    guideTipReloadDone:
      '演练 ④ 完成：从内核重放 {aliceCount} 条持久操作（Bob {bobCount} 条），画布 100% 还原，之前发出的 {transientCount} 次瞬态帧完全未污染存储！',

    metricTransientLabel: '瞬态帧接收（no_persist=1）',
    metricTransientSub: '光标移动 / 实时预览 / 脉冲 · 0 条落盘',
    metricDurableLabel: '持久笔画定序（message_seq）',
    metricDurableSub: '落笔 / 图形 / 撤回 / 清屏 · 严格递增',
    metricShapesLabel: '双端画布元素（Alice / Bob）',
    metricShapesSub: '由持久日志确定性重放生成',

    aliceBoardTitle: '设计师 Alice（主画布）',
    aliceFooterHint: '拖动鼠标即可实时同步给右侧 Bob',
    bobBoardTitle: '同事 Bob（协同画布）',
    bobFooterHint: '反向绘画同样实时同步给 Alice',

    wsStatusConnected: 'WS 在线 ●',
    wsStatusConnecting: '连接中…',
    wsStatusDisconnected: '已断开',
    wsStatusOfflineSimulated: '模拟断网中',

    btnSimulateOffline: '模拟断网',
    btnReconnectCatchup: '重连并补帧',

    bobOverlayTitle: '📵 Bob 当前处于断网离线状态',
    bobOverlayDesc:
      '现在可以在左侧 Alice 画布继续作画，新笔画会可靠留在 WuKongIM 频道日志中；点击下方按钮立即重连并按序补帧。',
    btnOverlayReconnect: '立即重连并补帧',

    seqFootSynced: '已同步 seq #{seq} · 画布 {count} 个元素',
    seqFootLag: '已同步 seq #{seq}（落后 {lag} 条，重连自动补齐）',

    colorSwatchTitle: '画笔颜色',
    toolPen: '画笔',
    toolRect: '矩形',
    toolArrow: '箭头',
    actionUndo: '撤回',
    actionClear: '清屏',

    opKindStroke: '笔画',
    opKindRect: '矩形',
    opKindArrow: '箭头',
    opKindUndo: '撤回',
    opKindClear: '清屏',

    devDrawerSummary:
      '🛠️ 开发者视角 · 双层通道（no_persist=1 瞬态帧 / 持久 message_seq / /channel/messagesync）实录（点击展开）',
    logCount: '{count} 条记录',
    logTransientPulse: '{from} -> {to} 瞬态脉冲 ({x},{y}) · messageSeq={seq}（不落盘）',
    logDurableRecv: '[{receiver} 收到] {actor} {opKind} · seq #{seq}（已落盘定序）',
    logSyncResult: '/channel/messagesync ({role}, startSeq={startSeq}) 返回 {count} 条持久操作 · 最新 seq #{maxSeq}',
    logBobDisconnected: 'Bob 主动断开 WebSocket 连接（离线期间不收瞬态光标，但持久笔画将留在内核队列）',
    logChannelCreated: '已创建群频道 {channelId}（channel_type=2），Alice 与 Bob 双端 WS 就绪',

    errWsTimeout: 'WebSocket 连接超时',
    errWsFailed: 'WebSocket 连接失败',
    errWsDisconnected: 'WebSocket 已断开',
    errAuthFailed: '鉴权失败 ({code}): {message}',
    errConnClosed: '连接关闭',
    errWsNotConnected: 'WebSocket 未连接',
    errRpcTimeout: '{method} 请求超时',
  },
  'zh-TW': {
    pageTitle: '多人即時協同畫板 · WuKongIM Demo',
    backHome: '返回首頁',
    brandTitle: '多人即時協同畫板',
    btnNewBoard: '新建畫板',

    topStatusBothConnected: '雙端 WS 即時同步中 ●',
    topStatusBobOffline: 'Bob 離線 · Alice 筆畫持久佇列中',
    topStatusConnecting: '正在建立連線…',

    guideBtnCurve: '① 自動繪製協同曲線（瞬態預覽 + 持久化寫入）',
    guideBtnSparkles: '② 發射 5 次游標脈衝（no_persist=1 零寫入）',
    guideBtnOffline: '③ Bob 斷線期間 Alice 作畫 → 重新連線補齊',
    guideBtnReload: '④ 模擬重新整理（從核心 100% 還原）',

    guideTipInitial:
      '直接在任一畫布拖曳滑鼠即可即時協同繪製，或點擊下方一鍵演練觀察「瞬態游標 (no_persist=1) + 持久筆畫 (message_seq)」雙層協同！',
    guideTipInitializing: '正在建立即時協同畫板頻道並連線雙端 WebSocket…',
    guideTipReady: '雙端畫布已連線！直接用滑鼠在任一畫布繪製，或點擊上方 ①–④ 一鍵體驗雙層協同。',
    guideTipInitFailed: '初始化失敗：{error}',
    guideTipBobReconnected:
      'Bob 已重新連線並透過 /channel/messagesync 增量補齊離線期間的 {count} 筆持久操作（目前 seq #{seq}）！',
    guideTipCurveRunning:
      '演練 ①：Alice 正在繪製協同曲線——先傳送 no_persist=1 即時游標與虛線預覽，抬筆後寫入持久 seq…',
    guideTipCurveDone:
      '演練 ① 完成：拖曳過程發出高頻瞬態預覽（不寫入儲存），落筆確認持久化為 seq #{seq} 並同步至 Bob 畫布！',
    guideTipSparklesRunning:
      '演練 ②：連續發射 5 次 no_persist=1 瞬態游標脈衝，觀察 Bob 畫布出現漣漪動畫，而持久 seq 完全不變！',
    guideTipSparklesDone:
      '演練 ② 完成：已即時廣播 5 次瞬態脈衝，持久 seq 仍停留在 #{seq}（0 筆寫入 Pebble 儲存）！',
    guideTipOfflineRunning:
      '演練 ③：先讓 Bob 模擬斷線離線，Alice 在離線期間畫一個標註框 + 箭頭，隨後 Bob 重新連線自動增量補齊…',
    guideTipOfflineDone:
      '演練 ③ 完成：Bob 離線期間錯過的 2 筆圖形已透過 /channel/messagesync 依序追平，雙端 seq 皆為 #{seq}！',
    guideTipReloadRunning:
      '演練 ④：已清空前端記憶體畫布，正僅憑 WuKongIM /channel/messagesync 持久日誌 100% 還原向量畫布…',
    guideTipReloadDone:
      '演練 ④ 完成：從核心重播 {aliceCount} 筆持久操作（Bob {bobCount} 筆），畫布 100% 還原，先前發出的 {transientCount} 次瞬態影格完全未汙染儲存！',

    metricTransientLabel: '瞬態影格接收（no_persist=1）',
    metricTransientSub: '游標移動 / 即時預覽 / 脈衝 · 0 筆寫入儲存',
    metricDurableLabel: '持久筆畫定序（message_seq）',
    metricDurableSub: '落筆 / 圖形 / 復原 / 清除 · 嚴格遞增',
    metricShapesLabel: '雙端畫布元素（Alice / Bob）',
    metricShapesSub: '由持久日誌確定性重播產生',

    aliceBoardTitle: '設計師 Alice（主畫布）',
    aliceFooterHint: '拖曳滑鼠即可即時同步給右側 Bob',
    bobBoardTitle: '夥伴 Bob（協同畫布）',
    bobFooterHint: '反向繪製同樣即時同步給 Alice',

    wsStatusConnected: 'WS 線上 ●',
    wsStatusConnecting: '連線中…',
    wsStatusDisconnected: '已斷線',
    wsStatusOfflineSimulated: '模擬離線中',

    btnSimulateOffline: '模擬斷線',
    btnReconnectCatchup: '重連並補齊',

    bobOverlayTitle: '📵 Bob 目前處於斷線離線狀態',
    bobOverlayDesc:
      '現在可在左側 Alice 畫布繼續作畫，新筆畫會可靠保留在 WuKongIM 頻道日誌中；點擊下方按鈕立即重新連線並依序補齊。',
    btnOverlayReconnect: '立即重連並補齊',

    seqFootSynced: '已同步 seq #{seq} · 畫布 {count} 個元素',
    seqFootLag: '已同步 seq #{seq}（落後 {lag} 筆，重連自動補齊）',

    colorSwatchTitle: '畫筆顏色',
    toolPen: '畫筆',
    toolRect: '矩形',
    toolArrow: '箭頭',
    actionUndo: '復原',
    actionClear: '清除',

    opKindStroke: '筆畫',
    opKindRect: '矩形',
    opKindArrow: '箭頭',
    opKindUndo: '復原',
    opKindClear: '清除',

    devDrawerSummary:
      '🛠️ 開發者視角 · 雙層通道（no_persist=1 瞬態影格 / 持久 message_seq / /channel/messagesync）實錄（點擊展開）',
    logCount: '{count} 筆紀錄',
    logTransientPulse: '{from} -> {to} 瞬態脈衝 ({x},{y}) · messageSeq={seq}（不寫入儲存）',
    logDurableRecv: '[{receiver} 收到] {actor} {opKind} · seq #{seq}（已持久化定序）',
    logSyncResult: '/channel/messagesync ({role}, startSeq={startSeq}) 回傳 {count} 筆持久操作 · 最新 seq #{maxSeq}',
    logBobDisconnected: 'Bob 主動中斷 WebSocket 連線（離線期間不收瞬態游標，但持久筆畫會保留在核心佇列）',
    logChannelCreated: '已建立群組頻道 {channelId}（channel_type=2），Alice 與 Bob 雙端 WS 就緒',

    errWsTimeout: 'WebSocket 連線逾時',
    errWsFailed: 'WebSocket 連線失敗',
    errWsDisconnected: 'WebSocket 已斷線',
    errAuthFailed: '驗證失敗 ({code}): {message}',
    errConnClosed: '連線已關閉',
    errWsNotConnected: 'WebSocket 尚未連線',
    errRpcTimeout: '{method} 請求逾時',
  },
  ja: {
    pageTitle: 'リアルタイム共同ホワイトボード · WuKongIM Demo',
    backHome: 'ホームへ戻る',
    brandTitle: 'リアルタイム共同ホワイトボード',
    btnNewBoard: '新しいボード',

    topStatusBothConnected: '双方 WS ライブ同期中 ●',
    topStatusBobOffline: 'Bob オフライン · Alice の描画を保持中',
    topStatusConnecting: '接続中…',

    guideBtnCurve: '① 共同カーブを自動描画（一時プレビュー＋永続保存）',
    guideBtnSparkles: '② カーソルパルスを 5 回送信（no_persist=1・保存 0 件）',
    guideBtnOffline: '③ Bob 切断中に Alice が描画 → 再接続で差分同期',
    guideBtnReload: '④ ページ再読み込み再現（カーネルから 100% 復元）',

    guideTipInitial:
      '左右どちらのキャンバスでもドラッグしてリアルタイム描画できます。下のワンクリック演習で「一時カーソル (no_persist=1) ＋ 永続ストローク (message_seq)」の 2 層同期を体験しましょう！',
    guideTipInitializing: '共同ホワイトボードのチャンネルを作成し、双方の WebSocket に接続しています…',
    guideTipReady:
      '双方のキャンバスが接続されました！自由に描画するか、上の ①–④ ボタンで 2 層同期をお試しください。',
    guideTipInitFailed: '初期化に失敗しました: {error}',
    guideTipBobReconnected:
      'Bob が再接続し、/channel/messagesync でオフライン中の永続操作 {count} 件を差分補完しました（現在 seq #{seq}）！',
    guideTipCurveRunning:
      '演習 ①：Alice が共同カーブを描画中 — 先に no_persist=1 でライブカーソルと点線プレビューを配信し、描き終わりに永続 seq を確定します…',
    guideTipCurveDone:
      '演習 ① 完了：ドラッグ中は高頻度の一時プレビュー（未保存）を配信し、確定ストロークは seq #{seq} として永続化され Bob の画面に同期されました！',
    guideTipSparklesRunning:
      '演習 ②：no_persist=1 の一時カーソルパルスを 5 連続送信中 — Bob 側に波紋が表示される一方、永続 seq が変わらない点に注目！',
    guideTipSparklesDone:
      '演習 ② 完了：5 回の一時パルスをリアルタイム配信しましたが、永続 seq は #{seq} のままです（Pebble 書き込み 0 件）！',
    guideTipOfflineRunning:
      '演習 ③：Bob をオフライン切断し、その間に Alice が枠＋矢印を描画してから Bob を再接続して差分リプレイします…',
    guideTipOfflineDone:
      '演習 ③ 完了：Bob オフライン中の 2 件の図形が /channel/messagesync で順序どおり追いつき、双方 seq #{seq} で一致しました！',
    guideTipReloadRunning:
      '演習 ④：フロントエンドのメモリ内キャンバスを消去しました。WuKongIM /channel/messagesync の永続ログのみで 100% ベクター復元中…',
    guideTipReloadDone:
      '演習 ④ 完了：カーネルから {aliceCount} 件（Bob {bobCount} 件）の永続操作を再生し 100% 復元。過去 {transientCount} 回の一時フレームはストレージを一切汚していません！',

    metricTransientLabel: '一時フレーム受信（no_persist=1）',
    metricTransientSub: 'カーソル移動 / ライブプレビュー / パルス · 保存 0 件',
    metricDurableLabel: '永続ストローク順序（message_seq）',
    metricDurableSub: '描画 / 図形 / 元に戻す / クリア · 厳密に単調増加',
    metricShapesLabel: '双方キャンバス要素数（Alice / Bob）',
    metricShapesSub: '永続ログから決定論的にリプレイ生成',

    aliceBoardTitle: 'デザイナー Alice（メイン）',
    aliceFooterHint: 'ドラッグすると右側の Bob へ即座に同期',
    bobBoardTitle: '同僚 Bob（共同キャンバス）',
    bobFooterHint: 'こちらからの描画も Alice へ即座に同期',

    wsStatusConnected: 'WS オンライン ●',
    wsStatusConnecting: '接続中…',
    wsStatusDisconnected: '切断',
    wsStatusOfflineSimulated: 'オフライン再現中',

    btnSimulateOffline: 'オフライン再現',
    btnReconnectCatchup: '再接続して同期',

    bobOverlayTitle: '📵 Bob は現在オフラインです',
    bobOverlayDesc:
      '左側の Alice キャンバスで描き続けても、新しいストロークは WuKongIM チャンネルログに安全に保持されます。下のボタンで即座に再接続し順序どおり追いつきます。',
    btnOverlayReconnect: '今すぐ再接続して同期',

    seqFootSynced: '同期済み seq #{seq} · {count} 要素',
    seqFootLag: '同期済み seq #{seq}（{lag} 件遅延 · 再接続で自動補完）',

    colorSwatchTitle: 'ペンの色',
    toolPen: 'ペン',
    toolRect: '四角',
    toolArrow: '矢印',
    actionUndo: '戻す',
    actionClear: 'クリア',

    opKindStroke: 'ストローク',
    opKindRect: '四角',
    opKindArrow: '矢印',
    opKindUndo: '元に戻す',
    opKindClear: 'クリア',

    devDrawerSummary:
      '🛠️ 開発者ビュー · 2 層ストリーム（no_persist=1 一時 / 永続 message_seq / /channel/messagesync）ログ（クリックで展開）',
    logCount: '{count} 件',
    logTransientPulse: '{from} -> {to} 一時パルス ({x},{y}) · messageSeq={seq}（未保存）',
    logDurableRecv: '[{receiver} 受信] {actor} {opKind} · seq #{seq}（永続・順序確定）',
    logSyncResult: '/channel/messagesync ({role}, startSeq={startSeq}) が永続操作 {count} 件を返却 · 最新 seq #{maxSeq}',
    logBobDisconnected: 'Bob が WebSocket を切断（オフライン中は一時カーソルを受信せず、永続ストロークはカーネルに保持）',
    logChannelCreated: 'グループチャンネル {channelId}（channel_type=2）を作成・Alice と Bob の WS 準備完了',

    errWsTimeout: 'WebSocket 接続がタイムアウトしました',
    errWsFailed: 'WebSocket 接続に失敗しました',
    errWsDisconnected: 'WebSocket が切断されました',
    errAuthFailed: '認証に失敗しました ({code}): {message}',
    errConnClosed: '接続が閉じられました',
    errWsNotConnected: 'WebSocket が未接続です',
    errRpcTimeout: '{method} リクエストがタイムアウトしました',
  },
  ko: {
    pageTitle: '실시간 협업 화이트보드 · WuKongIM Demo',
    backHome: '홈으로',
    brandTitle: '실시간 협업 화이트보드',
    btnNewBoard: '새 보드',

    topStatusBothConnected: '양쪽 WS 실시간 동기화 ●',
    topStatusBobOffline: 'Bob 오프라인 · Alice 스트로크 대기 중',
    topStatusConnecting: '연결 중…',

    guideBtnCurve: '① 협업 곡선 자동 그리기 (휘발성 미리보기 + 영구 저장)',
    guideBtnSparkles: '② 커서 펄스 5회 발사 (no_persist=1, 저장 0건)',
    guideBtnOffline: '③ Bob 오프라인 중 Alice 드로잉 → 재연결 따라잡기',
    guideBtnReload: '④ 페이지 새로고침 시뮬레이션 (커널 100% 복원)',

    guideTipInitial:
      '어느 캔버스에서나 드래그해 실시간으로 함께 그려 보세요. 아래 원클릭 시나리오로 「휘발성 커서 (no_persist=1) + 영구 스트로크 (message_seq)」 2계층 동기화를 확인할 수 있습니다!',
    guideTipInitializing: '실시간 협업 화이트보드 채널을 생성하고 양쪽 WebSocket을 연결하는 중…',
    guideTipReady:
      '양쪽 캔버스가 연결되었습니다! 직접 그려 보거나 위 ①–④ 버튼으로 2계층 동기화를 체험해 보세요.',
    guideTipInitFailed: '초기화 실패: {error}',
    guideTipBobReconnected:
      'Bob이 재연결되어 /channel/messagesync로 오프라인 중 놓친 영구 작업 {count}건을 증분 동기화했습니다 (현재 seq #{seq})!',
    guideTipCurveRunning:
      '시나리오 ①: Alice가 협업 곡선을 그리는 중 — 먼저 no_persist=1 실시간 커서와 점선 미리보기를 전송한 뒤, 펜을 떼면 영구 seq로 저장합니다…',
    guideTipCurveDone:
      '시나리오 ① 완료: 드래그 중 고빈도 휘발성 미리보기(미저장)를 전송하고, 완료된 스트로크를 seq #{seq}로 영구 저장해 Bob 보드에 동기화했습니다!',
    guideTipSparklesRunning:
      '시나리오 ②: no_persist=1 휘발성 커서 펄스 5회 연속 전송 중 — Bob 보드에 물결 효과가 나타나지만 영구 seq는 변하지 않습니다!',
    guideTipSparklesDone:
      '시나리오 ② 완료: 휘발성 펄스 5회를 실시간 브로드캐스트했으며 영구 seq는 #{seq} 그대로 유지되었습니다 (Pebble 쓰기 0건)!',
    guideTipOfflineRunning:
      '시나리오 ③: Bob을 오프라인으로 끊고 Alice가 사각형 + 화살표를 그린 뒤, Bob 재연결 시 자동 증분 복구를 확인합니다…',
    guideTipOfflineDone:
      '시나리오 ③ 완료: Bob이 오프라인이던 동안 그려진 도형 2개가 /channel/messagesync로 순서대로 동기화되어 양쪽 모두 seq #{seq}입니다!',
    guideTipReloadRunning:
      '시나리오 ④: 브라우저 메모리 캔버스를 비웠습니다. WuKongIM /channel/messagesync 영구 로그만으로 벡터 보드를 100% 복원 중…',
    guideTipReloadDone:
      '시나리오 ④ 완료: 커널에서 영구 작업 {aliceCount}건(Bob {bobCount}건)을 재생해 100% 복원했으며, 앞서 보낸 휘발성 프레임 {transientCount}건은 스토리지에 남지 않았습니다!',

    metricTransientLabel: '휘발성 프레임 수신 (no_persist=1)',
    metricTransientSub: '커서 이동 / 실시간 미리보기 / 펄스 · 0건 저장',
    metricDurableLabel: '영구 스트로크 순서 (message_seq)',
    metricDurableSub: '획 / 도형 / 실행 취소 / 지우기 · 엄격히 단조 증가',
    metricShapesLabel: '양쪽 캔버스 요소 (Alice / Bob)',
    metricShapesSub: '영구 로그에서 결정론적으로 재생',

    aliceBoardTitle: '디자이너 Alice (메인 캔버스)',
    aliceFooterHint: '드래그하면 오른쪽 Bob에게 실시간 동기화',
    bobBoardTitle: '동료 Bob (협업 캔버스)',
    bobFooterHint: '여기서 그려도 Alice에게 실시간 동기화',

    wsStatusConnected: 'WS 온라인 ●',
    wsStatusConnecting: '연결 중…',
    wsStatusDisconnected: '연결 끊김',
    wsStatusOfflineSimulated: '오프라인 시뮬레이션',

    btnSimulateOffline: '오프라인 시뮬레이션',
    btnReconnectCatchup: '재연결 및 동기화',

    bobOverlayTitle: '📵 Bob이 현재 오프라인 상태입니다',
    bobOverlayDesc:
      '왼쪽 Alice 캔버스에서 계속 그려도 새 스트로크는 WuKongIM 채널 로그에 안전하게 보관됩니다. 아래 버튼을 눌러 즉시 재연결하고 순서대로 따라잡으세요.',
    btnOverlayReconnect: '지금 재연결 및 따라잡기',

    seqFootSynced: '동기화됨 seq #{seq} · 요소 {count}개',
    seqFootLag: '동기화됨 seq #{seq} ({lag}건 지연 · 재연결 시 자동 보완)',

    colorSwatchTitle: '펜 색상',
    toolPen: '펜',
    toolRect: '사각형',
    toolArrow: '화살표',
    actionUndo: '되돌리기',
    actionClear: '지우기',

    opKindStroke: '스트로크',
    opKindRect: '사각형',
    opKindArrow: '화살표',
    opKindUndo: '실행 취소',
    opKindClear: '지우기',

    devDrawerSummary:
      '🛠️ 개발자 뷰 · 2계층 스트림 (no_persist=1 휘발성 / 영구 message_seq / /channel/messagesync) 기록 (클릭해 펼치기)',
    logCount: '{count}건',
    logTransientPulse: '{from} -> {to} 휘발성 펄스 ({x},{y}) · messageSeq={seq} (미저장)',
    logDurableRecv: '[{receiver} 수신] {actor} {opKind} · seq #{seq} (영구 저장 및 순서 확정)',
    logSyncResult: '/channel/messagesync ({role}, startSeq={startSeq}) 영구 작업 {count}건 반환 · 최신 seq #{maxSeq}',
    logBobDisconnected: 'Bob이 WebSocket 연결을 종료했습니다 (오프라인 중 휘발성 커서 미수신, 영구 스트로크는 커널 큐 유지)',
    logChannelCreated: '그룹 채널 {channelId} (channel_type=2) 생성 완료, Alice·Bob WS 준비 완료',

    errWsTimeout: 'WebSocket 연결 시간이 초과되었습니다',
    errWsFailed: 'WebSocket 연결에 실패했습니다',
    errWsDisconnected: 'WebSocket 연결이 끊어졌습니다',
    errAuthFailed: '인증 실패 ({code}): {message}',
    errConnClosed: '연결이 닫혔습니다',
    errWsNotConnected: 'WebSocket이 연결되어 있지 않습니다',
    errRpcTimeout: '{method} 요청 시간이 초과되었습니다',
  },
  es: {
    pageTitle: 'Pizarra colaborativa en tiempo real · WuKongIM Demo',
    backHome: 'Inicio',
    brandTitle: 'Pizarra colaborativa en tiempo real',
    btnNewBoard: 'Nuevo tablero',

    topStatusBothConnected: 'Sinc. WS dual activa ●',
    topStatusBobOffline: 'Bob desconectado · trazos de Alice en cola',
    topStatusConnecting: 'Conectando…',

    guideBtnCurve: '① Curva colaborativa (vista efímera + persistencia)',
    guideBtnSparkles: '② Emitir 5 pulsos de cursor (no_persist=1, 0 en disco)',
    guideBtnOffline: '③ Bob se desconecta mientras Alice dibuja → Resincronizar',
    guideBtnReload: '④ Simular recarga (restauración 100 % desde el núcleo)',

    guideTipInitial:
      'Arrastra en cualquier lienzo para dibujar juntos en vivo, o prueba los escenarios abajo para ver la doble capa: cursores efímeros (no_persist=1) + trazos duraderos (message_seq).',
    guideTipInitializing: 'Creando canal de pizarra colaborativa y conectando ambos WebSockets…',
    guideTipReady:
      '¡Ambos lienzos están en línea! Dibuja directamente en cualquiera o pulsa ①–④ arriba para probar la sincronización de doble capa.',
    guideTipInitFailed: 'Error de inicialización: {error}',
    guideTipBobReconnected:
      'Bob se reconectó y recuperó {count} operaciones duraderas vía /channel/messagesync (seq actual #{seq}).',
    guideTipCurveRunning:
      'Escenario ①: Alice traza una curva colaborativa — primero envía cursor y vista discontinua con no_persist=1, y al soltar persiste el seq duradero…',
    guideTipCurveDone:
      'Escenario ① listo: se transmitieron vistas efímeras de alta frecuencia sin persistir y el trazo final quedó guardado como seq #{seq} en el lienzo de Bob.',
    guideTipSparklesRunning:
      'Escenario ②: enviando 5 pulsos efímeros con no_persist=1 — observa las ondas en el lienzo de Bob mientras el seq duradero no cambia.',
    guideTipSparklesDone:
      'Escenario ② listo: se difundieron 5 pulsos efímeros en vivo y el seq duradero siguió en #{seq} (0 filas escritas en Pebble).',
    guideTipOfflineRunning:
      'Escenario ③: desconectando a Bob; Alice dibuja un recuadro y una flecha mientras Bob está offline, luego Bob reconecta y se pone al día…',
    guideTipOfflineDone:
      'Escenario ③ listo: las 2 figuras dibujadas sin conexión se recuperaron en orden vía /channel/messagesync; ambos tableros están en seq #{seq}.',
    guideTipReloadRunning:
      'Escenario ④: lienzos en memoria limpiados — restaurando el 100 % de los vectores solo desde los registros duraderos de /channel/messagesync…',
    guideTipReloadDone:
      'Escenario ④ listo: se reprodujeron {aliceCount} operaciones duraderas (Bob: {bobCount}) con restauración al 100 %, sin que los {transientCount} fotogramas efímeros contaminaran el almacenamiento.',

    metricTransientLabel: 'Tramas efímeras (no_persist=1)',
    metricTransientSub: 'Cursores / vista en vivo / pulsos · 0 persistidas',
    metricDurableLabel: 'Orden duradero (message_seq)',
    metricDurableSub: 'Trazos / figuras / deshacer / borrar · creciente',
    metricShapesLabel: 'Elementos del lienzo (Alice / Bob)',
    metricShapesSub: 'Reproducidos deterministamente del log duradero',

    aliceBoardTitle: 'Diseñadora Alice (Lienzo principal)',
    aliceFooterHint: 'Arrastra para sincronizar en vivo con Bob',
    bobBoardTitle: 'Colega Bob (Lienzo colaborativo)',
    bobFooterHint: 'Dibujar aquí también se sincroniza con Alice',

    wsStatusConnected: 'WS en línea ●',
    wsStatusConnecting: 'Conectando…',
    wsStatusDisconnected: 'Desconectado',
    wsStatusOfflineSimulated: 'Offline simulado',

    btnSimulateOffline: 'Simular offline',
    btnReconnectCatchup: 'Reconectar y sincronizar',

    bobOverlayTitle: '📵 Bob está desconectado',
    bobOverlayDesc:
      'Sigue dibujando en el lienzo izquierdo de Alice: los nuevos trazos permanecen en el registro del canal de WuKongIM. Pulsa abajo para reconectar y recuperar en orden.',
    btnOverlayReconnect: 'Reconectar y sincronizar',

    seqFootSynced: 'Sinc. seq #{seq} · {count} elem.',
    seqFootLag: 'Sinc. seq #{seq} ({lag} pendientes · auto al reconectar)',

    colorSwatchTitle: 'Color de trazo',
    toolPen: 'Lápiz',
    toolRect: 'Rect.',
    toolArrow: 'Flecha',
    actionUndo: 'Deshacer',
    actionClear: 'Borrar',

    opKindStroke: 'trazo',
    opKindRect: 'rectángulo',
    opKindArrow: 'flecha',
    opKindUndo: 'deshacer',
    opKindClear: 'borrar',

    devDrawerSummary:
      '🛠️ Vista de desarrollador · Flujo de doble capa (no_persist=1 efímero / message_seq duradero / /channel/messagesync) (clic para abrir)',
    logCount: '{count} eventos',
    logTransientPulse: '{from} -> {to} pulso efímero ({x},{y}) · messageSeq={seq} (sin persistir)',
    logDurableRecv: '[{receiver} recib.] {actor} {opKind} · seq #{seq} (persistido y ordenado)',
    logSyncResult: '/channel/messagesync ({role}, startSeq={startSeq}) devolvió {count} ops duraderas · último seq #{maxSeq}',
    logBobDisconnected: 'Bob cerró su WebSocket (sin cursores efímeros offline; los trazos duraderos quedan en el núcleo)',
    logChannelCreated: 'Canal grupal {channelId} creado (channel_type=2); WebSockets de Alice y Bob listos',

    errWsTimeout: 'Tiempo de espera agotado en WebSocket',
    errWsFailed: 'Error al conectar WebSocket',
    errWsDisconnected: 'WebSocket desconectado',
    errAuthFailed: 'Error de autenticación ({code}): {message}',
    errConnClosed: 'Conexión cerrada',
    errWsNotConnected: 'WebSocket no conectado',
    errRpcTimeout: 'Tiempo agotado en solicitud {method}',
  },
  'pt-BR': {
    pageTitle: 'Quadro colaborativo em tempo real · WuKongIM Demo',
    backHome: 'Início',
    brandTitle: 'Quadro colaborativo em tempo real',
    btnNewBoard: 'Novo quadro',

    topStatusBothConnected: 'Sinc. WS dupla ativa ●',
    topStatusBobOffline: 'Bob offline · traços de Alice na fila',
    topStatusConnecting: 'Conectando…',

    guideBtnCurve: '① Curva colaborativa (prévia efêmera + persistência)',
    guideBtnSparkles: '② Emitir 5 pulsos de cursor (no_persist=1, 0 em disco)',
    guideBtnOffline: '③ Bob fica offline enquanto Alice desenha → Reconectar',
    guideBtnReload: '④ Simular recarga (restauração 100% do núcleo)',

    guideTipInitial:
      'Arraste em qualquer quadro para desenhar juntos em tempo real, ou clique nos cenários abaixo para ver a dupla camada: cursores efêmeros (no_persist=1) + traços duráveis (message_seq)!',
    guideTipInitializing: 'Criando canal do quadro colaborativo e conectando ambos os WebSockets…',
    guideTipReady:
      'Ambos os quadros estão conectados! Desenhe em qualquer tela ou clique em ①–④ acima para testar a sincronização em dupla camada.',
    guideTipInitFailed: 'Falha na inicialização: {error}',
    guideTipBobReconnected:
      'Bob reconectou e recuperou {count} operações duráveis via /channel/messagesync (seq atual #{seq})!',
    guideTipCurveRunning:
      'Cenário ①: Alice está desenhando uma curva colaborativa — enviando cursor e prévia tracejada com no_persist=1 antes de persistir o seq durável…',
    guideTipCurveDone:
      'Cenário ① concluído: prévias efêmeras em alta frequência foram transmitidas sem gravar em disco, e o traço final foi persistido como seq #{seq} no quadro de Bob!',
    guideTipSparklesRunning:
      'Cenário ②: disparando 5 pulsos efêmeros no_persist=1 — veja as ondas no quadro de Bob enquanto o seq durável permanece inalterado!',
    guideTipSparklesDone:
      'Cenário ② concluído: 5 pulsos efêmeros foram transmitidos ao vivo e o seq durável seguiu em #{seq} (0 linhas gravadas no Pebble)!',
    guideTipOfflineRunning:
      'Cenário ③: desconectando Bob; Alice desenha um retângulo e uma seta enquanto ele está offline, depois Bob reconecta e atualiza…',
    guideTipOfflineDone:
      'Cenário ③ concluído: as 2 formas desenhadas offline foram recuperadas em ordem via /channel/messagesync — ambos os quadros estão no seq #{seq}!',
    guideTipReloadRunning:
      'Cenário ④: quadros em memória limpos — restaurando 100% dos vetores somente pelo log durável de /channel/messagesync do WuKongIM…',
    guideTipReloadDone:
      'Cenário ④ concluído: {aliceCount} operações duráveis reproduzidas (Bob: {bobCount}) com restauração 100%, e os {transientCount} quadros efêmeros não poluíram o armazenamento!',

    metricTransientLabel: 'Quadros efêmeros (no_persist=1)',
    metricTransientSub: 'Cursor / prévia ao vivo / pulsos · 0 persistidos',
    metricDurableLabel: 'Ordem durável (message_seq)',
    metricDurableSub: 'Traços / formas / desfazer / limpar · crescente',
    metricShapesLabel: 'Elementos no quadro (Alice / Bob)',
    metricShapesSub: 'Reproduzidos deterministicamente do log durável',

    aliceBoardTitle: 'Designer Alice (Quadro principal)',
    aliceFooterHint: 'Arraste para sincronizar ao vivo com Bob',
    bobBoardTitle: 'Colega Bob (Quadro colaborativo)',
    bobFooterHint: 'Desenhar aqui também sincroniza com Alice',

    wsStatusConnected: 'WS online ●',
    wsStatusConnecting: 'Conectando…',
    wsStatusDisconnected: 'Desconectado',
    wsStatusOfflineSimulated: 'Offline simulado',

    btnSimulateOffline: 'Simular offline',
    btnReconnectCatchup: 'Reconectar e atualizar',

    bobOverlayTitle: '📵 Bob está offline no momento',
    bobOverlayDesc:
      'Continue desenhando no quadro de Alice à esquerda — os novos traços ficam salvos no log do canal WuKongIM. Clique abaixo para reconectar e reproduzir em ordem.',
    btnOverlayReconnect: 'Reconectar e atualizar agora',

    seqFootSynced: 'Sinc. seq #{seq} · {count} elem.',
    seqFootLag: 'Sinc. seq #{seq} ({lag} atrasadas · sincroniza ao reconectar)',

    colorSwatchTitle: 'Cor do traço',
    toolPen: 'Caneta',
    toolRect: 'Retâng.',
    toolArrow: 'Seta',
    actionUndo: 'Desfazer',
    actionClear: 'Limpar',

    opKindStroke: 'traço',
    opKindRect: 'retângulo',
    opKindArrow: 'seta',
    opKindUndo: 'desfazer',
    opKindClear: 'limpar',

    devDrawerSummary:
      '🛠️ Visão do desenvolvedor · Fluxo em dupla camada (no_persist=1 efêmero / message_seq durável / /channel/messagesync) (clique para expandir)',
    logCount: '{count} registros',
    logTransientPulse: '{from} -> {to} pulso efêmero ({x},{y}) · messageSeq={seq} (não persistido)',
    logDurableRecv: '[{receiver} receb.] {actor} {opKind} · seq #{seq} (persistido e ordenado)',
    logSyncResult: '/channel/messagesync ({role}, startSeq={startSeq}) retornou {count} ops duráveis · último seq #{maxSeq}',
    logBobDisconnected: 'Bob desconectou o WebSocket (sem cursores efêmeros offline; traços duráveis permanecem no núcleo)',
    logChannelCreated: 'Canal de grupo {channelId} criado (channel_type=2); WebSockets de Alice e Bob prontos',

    errWsTimeout: 'Tempo limite na conexão WebSocket',
    errWsFailed: 'Falha na conexão WebSocket',
    errWsDisconnected: 'WebSocket desconectado',
    errAuthFailed: 'Falha na autenticação ({code}): {message}',
    errConnClosed: 'Conexão encerrada',
    errWsNotConnected: 'WebSocket não conectado',
    errRpcTimeout: 'Tempo limite na requisição {method}',
  },
  ru: {
    pageTitle: 'Совместная доска в реальном времени · WuKongIM Demo',
    backHome: 'На главную',
    brandTitle: 'Совместная доска в реальном времени',
    btnNewBoard: 'Новая доска',

    topStatusBothConnected: 'Двойная WS-синхр. ●',
    topStatusBobOffline: 'Bob офлайн · штрихи Alice в очереди',
    topStatusConnecting: 'Подключение…',

    guideBtnCurve: '① Автокривая (эфемерный предпросмотр + запись)',
    guideBtnSparkles: '② 5 импульсов курсора (no_persist=1, 0 в БД)',
    guideBtnOffline: '③ Bob офлайн, Alice рисует → Догнать при подключении',
    guideBtnReload: '④ Имитация перезагрузки (100% восстановление)',

    guideTipInitial:
      'Рисуйте на любом холсте в реальном времени или запустите сценарии ниже, чтобы увидеть двухуровневую синхронизацию: эфемерные курсоры (no_persist=1) + надёжные штрихи (message_seq)!',
    guideTipInitializing: 'Создаём канал совместной доски и подключаем оба WebSocket…',
    guideTipReady:
      'Оба холста на связи! Рисуйте мышью на любой доске или нажмите ①–④ выше для проверки двухуровневой синхронизации.',
    guideTipInitFailed: 'Ошибка инициализации: {error}',
    guideTipBobReconnected:
      'Bob переподключился и догнал {count} пропущенных операций через /channel/messagesync (текущий seq #{seq})!',
    guideTipCurveRunning:
      'Сценарий ①: Alice рисует кривую — сначала идут курсор и пунктирный предпросмотр (no_persist=1), а по завершении фиксируется постоянный seq…',
    guideTipCurveDone:
      'Сценарий ① завершён: частые эфемерные кадры не попали на диск, а готовый штрих сохранён под seq #{seq} и синхронизирован с доской Bob!',
    guideTipSparklesRunning:
      'Сценарий ②: отправляем 5 эфемерных импульсов (no_persist=1) — на холсте Bob видна рябь, а постоянный seq не меняется!',
    guideTipSparklesDone:
      'Сценарий ② завершён: передано 5 живых импульсов, постоянный seq остался #{seq} (0 записей в Pebble)!',
    guideTipOfflineRunning:
      'Сценарий ③: отключаем Bob, Alice рисует рамку и стрелку в офлайне, затем Bob переподключается и догоняет историю…',
    guideTipOfflineDone:
      'Сценарий ③ завершён: 2 фигуры, нарисованные в офлайне, догнаны по порядку через /channel/messagesync — на обеих досках seq #{seq}!',
    guideTipReloadRunning:
      'Сценарий ④: холсты в памяти очищены — восстанавливаем 100% векторных фигур исключительно из журнала /channel/messagesync WuKongIM…',
    guideTipReloadDone:
      'Сценарий ④ завершён: воспроизведено {aliceCount} постоянных операций (Bob: {bobCount}), доска восстановлена на 100%, а {transientCount} эфемерных кадров не засорили хранилище!',

    metricTransientLabel: 'Эфемерные кадры (no_persist=1)',
    metricTransientSub: 'Курсор / предпросмотр / импульсы · 0 на диске',
    metricDurableLabel: 'Порядок штрихов (message_seq)',
    metricDurableSub: 'Штрихи / фигуры / отмена / очистка · строго по порядку',
    metricShapesLabel: 'Элементы холста (Alice / Bob)',
    metricShapesSub: 'Детерминированно воспроизведены из журнала',

    aliceBoardTitle: 'Дизайнер Alice (Основной холст)',
    aliceFooterHint: 'Рисуйте — синхронизация с Bob в реальном времени',
    bobBoardTitle: 'Коллега Bob (Совместный холст)',
    bobFooterHint: 'Рисование здесь сразу видно у Alice',

    wsStatusConnected: 'WS онлайн ●',
    wsStatusConnecting: 'Подключение…',
    wsStatusDisconnected: 'Отключён',
    wsStatusOfflineSimulated: 'Имитация офлайна',

    btnSimulateOffline: 'Имитация офлайна',
    btnReconnectCatchup: 'Подкл. и догнать',

    bobOverlayTitle: '📵 Bob сейчас не в сети',
    bobOverlayDesc:
      'Продолжайте рисовать слева у Alice — новые штрихи надёжно сохранятся в журнале канала WuKongIM. Нажмите ниже, чтобы переподключиться и догнать историю.',
    btnOverlayReconnect: 'Подключиться и догнать',

    seqFootSynced: 'Синхр. seq #{seq} · {count} эл.',
    seqFootLag: 'Синхр. seq #{seq} (отстаёт на {lag} · догонит при входе)',

    colorSwatchTitle: 'Цвет штриха',
    toolPen: 'Перо',
    toolRect: 'Прямоуг.',
    toolArrow: 'Стрелка',
    actionUndo: 'Отмена',
    actionClear: 'Очистить',

    opKindStroke: 'штрих',
    opKindRect: 'прямоуг.',
    opKindArrow: 'стрелка',
    opKindUndo: 'отмена',
    opKindClear: 'очистка',

    devDrawerSummary:
      '🛠️ Панель разработчика · Двухуровневый поток (no_persist=1 эфемерные / постоянные message_seq / /channel/messagesync) (развернуть)',
    logCount: '{count} зап.',
    logTransientPulse: '{from} -> {to} эфемерный импульс ({x},{y}) · messageSeq={seq} (без записи)',
    logDurableRecv: '[{receiver} получ.] {actor} {opKind} · seq #{seq} (сохранено и упорядочено)',
    logSyncResult: '/channel/messagesync ({role}, startSeq={startSeq}) вернул {count} постоянных оп. · последний seq #{maxSeq}',
    logBobDisconnected: 'Bob отключил WebSocket (эфемерные курсоры в офлайне не приходят; постоянные штрихи остаются в ядре)',
    logChannelCreated: 'Создан групповой канал {channelId} (channel_type=2); WebSocket Alice и Bob готовы',

    errWsTimeout: 'Превышено время подключения WebSocket',
    errWsFailed: 'Не удалось подключиться по WebSocket',
    errWsDisconnected: 'Соединение WebSocket разорвано',
    errAuthFailed: 'Ошибка авторизации ({code}): {message}',
    errConnClosed: 'Соединение закрыто',
    errWsNotConnected: 'WebSocket не подключён',
    errRpcTimeout: 'Тайм-аут запроса {method}',
  },
};

export const { t, tFor, locale } = createTranslator(CATALOG);
