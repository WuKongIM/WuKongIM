export const DEMO_LOCALES = [
  'en',
  'zh-CN',
  'zh-TW',
  'ja',
  'ko',
  'es',
  'pt-BR',
  'ru',
];

const VALID_TAG_RE = /^[a-z]{2,3}(?:-[a-z0-9]{2,8})*$/;

export function normalizeLocale(raw) {
  if (typeof raw !== 'string') return null;
  const cleaned = raw.trim().toLowerCase().replace(/_/g, '-');
  if (!cleaned || !VALID_TAG_RE.test(cleaned)) return null;
  const parts = cleaned.split('-');
  const primary = parts[0];
  if (primary === 'en') return 'en';
  if (primary === 'zh') {
    if (
      parts.includes('hant') ||
      parts.includes('tw') ||
      parts.includes('hk') ||
      parts.includes('mo')
    ) {
      return 'zh-TW';
    }
    return 'zh-CN';
  }
  if (primary === 'ja') return 'ja';
  if (primary === 'ko') return 'ko';
  if (primary === 'es') return 'es';
  if (primary === 'pt') return 'pt-BR';
  if (primary === 'ru') return 'ru';
  return null;
}

export function parseAcceptLanguage(header) {
  if (typeof header !== 'string' || !header.trim()) return null;
  const entries = header
    .split(',')
    .map((part, index) => {
      const segments = part.trim().split(';');
      const tag = segments[0]?.trim() || '';
      let q = 1;
      for (const seg of segments.slice(1)) {
        const match = /^\s*q\s*=\s*([0-9.]+)\s*$/i.exec(seg);
        if (match) {
          const parsed = Number(match[1]);
          if (Number.isFinite(parsed)) q = parsed;
        }
      }
      return { tag, q, index };
    })
    .filter((item) => item.tag && item.q > 0)
    .sort((a, b) => (b.q !== a.q ? b.q - a.q : a.index - b.index));

  for (const item of entries) {
    const matched = normalizeLocale(item.tag);
    if (matched) return matched;
  }
  return null;
}

function queryLang(req, url) {
  if (url?.searchParams) return url.searchParams.get('lang');
  if (typeof req?.url === 'string') {
    try {
      return new URL(req.url, 'http://127.0.0.1').searchParams.get('lang');
    } catch {
      return null;
    }
  }
  return null;
}

function splitUrlAndBody(urlOrBody, maybeBody) {
  if (urlOrBody instanceof URL) {
    return { url: urlOrBody, body: maybeBody };
  }
  return { url: null, body: urlOrBody };
}

export function explicitLocale(req, urlOrBody, maybeBody) {
  const { url, body } = splitUrlAndBody(urlOrBody, maybeBody);
  const fromHeader = normalizeLocale(req?.headers?.['x-wk-demo-lang']);
  if (fromHeader) return fromHeader;
  const fromQuery = normalizeLocale(queryLang(req, url));
  if (fromQuery) return fromQuery;
  const fromBody = normalizeLocale(body && typeof body === 'object' ? body.lang : null);
  if (fromBody) return fromBody;
  return null;
}

export function resolveLocale(req, urlOrBody, maybeBody) {
  return (
    explicitLocale(req, urlOrBody, maybeBody) ||
    parseAcceptLanguage(req?.headers?.['accept-language']) ||
    'en'
  );
}

export const MESSAGES = {
  en: {
    member_human: 'Human Lead (You)',
    member_coord: 'Coordinator (Dispatcher)',
    member_coder: 'Coder (Diagnostics)',
    member_reviewer: 'Reviewer (Security)',
    member_audit: 'Auditor (Read-Only)',

    scope_main: 'Main Group',
    scope_thread: 'Thread',
    wake_default: 'default',
    reason_not_allow_send: 'blocked by core: NotAllowSend',

    audit_session_created: 'Created AgentGroup ({channelId}); 4 agents online via real JSON-RPC WebSocket',
    audit_member_attrs_updated: 'Updated member attributes in place: {members}',
    audit_policy_updated: 'Updated anti-loop policy: max_turns={maxTurns}, max_hop={maxHop}',
    audit_readonly_test: 'Auditor (read_only=true) attempted send → reasonCode={reasonCode} ({detail})',
    audit_human_reset: 'Human message arrived (seq={seq}); core anti-loop counter reset, collaboration resumed',
    audit_observed_msg: 'Auditor observed {fromKey} in {scope} (hop={hop}, wake=[{wake}])',
    audit_agent_woken: '{agentKey} received real WS wake (from={fromKey}, {scope}, hop={hop})',
    audit_turn_failed: '{agentKey} async turn failed: {detail}',
    audit_observed_stream_finish: 'Auditor observed terminal stream.finish (clientMsgNo={clientMsgNo})',
    audit_stream_handoff: '{agentKey} received deferred stream.finish handoff (silent during stream.delta)',
    audit_reviewer_stream_failed: 'reviewer stream.finish async handler failed: {detail}',
    audit_chain_guard_frozen: '⛔ Core Chain Guard tripped! {agentKey} send synchronously rejected (reasonCode=31 ReasonAgentLoopLimitExceeded); awaiting human reply to reset',
    audit_send_rejected: '{agentKey} send rejected: reasonCode={reasonCode} ({reasonText})',

    msg_readonly_probe: 'Attempting to send as read-only Auditor (expected to be blocked by core)',
    msg_coord_loop: '[Coordinator] Starting anti-loop stress drill: delegating Coder and Reviewer to ping-pong until core Chain Guard trips.',
    msg_coord_direct_reviewer: '[Coordinator] Security review requested—waking Reviewer only (Coder stays silent without consuming context).',
    msg_coord_handoff: '[Coordinator] Decomposed task "{task}" → waking Coder to stream diagnostics and patch, then handing off to Reviewer on stream.finish.',
    msg_coder_thread: '[Coder·Thread] Isolated details in Thread for "{task}": validate version before committing the Slot write batch. Passing to Reviewer for verification.',
    msg_coder_loop: '[Coder·Loop Drill #{hop}] Adjusted patch—asking Reviewer for another check…',
    msg_coder_stream_1: '[Coder·Stream Diagnostics] 1/3 Root cause: cache key was not bound to the latest policy version, returning a stale snapshot under concurrent updates.\n',
    msg_coder_stream_2: '2/3 Fix patch: increment SubscriberMutationVersion atomically in the Slot FSM batch so remote writers invalidate cache immediately.\n',
    msg_coder_stream_3: '3/3 Regression check: verified on single-node cluster and 3-node 256-Hash-Slot failover. Handing off to Reviewer via stream.finish…',
    msg_reviewer_thread: '[Reviewer·Thread] Verified ✓ Atomic batch checks and rollback boundaries are clean—no need to wake Coordinator; conclusion recorded in this Thread.',
    msg_reviewer_loop: '[Reviewer·Loop Drill #{hop}] Edge cases still open—returning to Coder for another revision…',
    msg_reviewer_direct: '[Reviewer] Targeted security review complete ✓ (Coder was not woken): no privilege escalation or high-cardinality label risks found for "{task}".',
    msg_reviewer_stream_finish: '[Reviewer·Stream Handoff Review] Received Coder’s complete stream.finish snapshot (this node stayed silent during streaming). Patch approved ✓ Ready to merge.',

    err_session_not_found: 'Session not found.',
    err_too_many_streams: 'Too many telemetry streams are open for this session.',
    err_sync_channel_mismatch: 'Sync channel must match this session’s AgentGroup or one of its derived Threads.',
    err_audit_not_connected: 'Auditor agent is not connected.',
    err_route_no_ws: 'WuKongIM /route did not return a WebSocket address.',
    err_loopback_only: 'Only loopback hosts are allowed.',
    err_origin_not_allowed: 'Origin is not allowed.',
    err_cross_site_blocked: 'Cross-site requests are blocked.',
    err_content_type_json: 'Content-Type must be application/json.',
    err_body_too_large: 'Request body exceeds the size limit.',
    err_invalid_json: 'Invalid JSON request body.',
    err_malformed_path: 'Malformed request path.',
    err_path_forbidden: 'Requested path is forbidden.',
    err_not_found: 'Resource not found.',
    err_method_not_allowed: 'HTTP method not allowed.',
    err_busy: 'Server is busy; please retry shortly.',
    err_internal: 'Internal server error.',
    err_static: 'Failed to load static asset.',
  },

  'zh-CN': {
    member_human: '人类负责人 (You)',
    member_coord: 'Coordinator (调度官)',
    member_coder: 'Coder (诊断工程师)',
    member_reviewer: 'Reviewer (安全评审)',
    member_audit: 'Auditor (只读合规)',

    scope_main: '主群',
    scope_thread: 'Thread',
    wake_default: '默认',
    reason_not_allow_send: '内核已拦截 NotAllowSend',

    audit_session_created: '已创建 AgentGroup ({channelId})，4 个 Agent 已通过真实 JSON-RPC WebSocket 上线',
    audit_member_attrs_updated: '原地更新成员属性：{members}',
    audit_policy_updated: '更新反循环策略：max_turns={maxTurns}, max_hop={maxHop}',
    audit_readonly_test: 'Auditor (read_only=true) 尝试发信 → reasonCode={reasonCode} ({detail})',
    audit_human_reset: '人类消息到达 (seq={seq})，内核反循环计数已归零，群组恢复协作',
    audit_observed_msg: 'Auditor 观察到 {fromKey} 在{scope}发言 (hop={hop}, wake=[{wake}])',
    audit_agent_woken: '{agentKey} 收到真实 WS 唤醒 (from={fromKey}, {scope}, hop={hop})',
    audit_turn_failed: '{agentKey} 异步处理失败：{detail}',
    audit_observed_stream_finish: 'Auditor 观察到流式终态 stream.finish (clientMsgNo={clientMsgNo})',
    audit_stream_handoff: '{agentKey} 收到延迟流式交接 stream.finish（此前 stream.delta 全程静默）',
    audit_reviewer_stream_failed: 'reviewer stream.finish 异步处理失败：{detail}',
    audit_chain_guard_frozen: '⛔ 内核 Chain Guard 触发熔断！{agentKey} 发送被同步拒绝 (reasonCode=31 ReasonAgentLoopLimitExceeded)，等待人类发言重置',
    audit_send_rejected: '{agentKey} 发送被拒绝：reasonCode={reasonCode} ({reasonText})',

    msg_readonly_probe: '尝试以只读身份发信（应被内核拦截）',
    msg_coord_loop: '[调度官] 启动反循环压力演练：委派 Coder 与 Reviewer 交替互评，直至触发内核 Chain Guard 熔断。',
    msg_coord_direct_reviewer: '[调度官] 收到安全评审请求，仅定向唤醒 Reviewer（Coder 保持静默不消耗上下文）。',
    msg_coord_handoff: '[调度官] 已拆解任务「{task}」→ 定向唤醒 Coder 流式分析并生成补丁，完成后通过 stream.finish 交接给 Reviewer。',
    msg_coder_thread: '[Coder·Thread] 已在子话题定位细节：针对「{task}」，建议在 Slot 写批次中先校验版本号再提交。请 Reviewer 复核。',
    msg_coder_loop: '[Coder·循环演练 #{hop}] 已调整方案，请 Reviewer 再次复审…',
    msg_coder_stream_1: '[Coder·流式诊断] 1/3 根因定位：缓存键未绑定最新策略版本号，并发更新时读取到旧快照。\n',
    msg_coder_stream_2: '2/3 修复补丁：在 Slot FSM 原子批次中强制递增 SubscriberMutationVersion，确保远端 Writer 立即失效缓存。\n',
    msg_coder_stream_3: '3/3 回归验证：已覆盖单节点集群与三节点 256-Hash-Slot 切换场景。正在通过 stream.finish 交接给 Reviewer 终审…',
    msg_reviewer_thread: '[Reviewer·Thread] 复核通过 ✓ 原子批次校验与回滚边界清晰，无需再唤醒调度官，结论已留存本 Thread。',
    msg_reviewer_loop: '[Reviewer·循环演练 #{hop}] 仍有边界待确认，退回 Coder 继续修改…',
    msg_reviewer_direct: '[Reviewer] 定向安全评审完成 ✓（本次调用未唤醒 Coder）：针对「{task}」未发现权限越界或高基数标签风险。',
    msg_reviewer_stream_finish: '[Reviewer·流式交接评审] 已收到 Coder 的完整 stream.finish 快照（流式生成期间本节点全程静默）。补丁审查通过 ✓ 建议合入。',

    err_session_not_found: '会话不存在或已关闭。',
    err_too_many_streams: '当前会话的实时遥测连接数已达上限。',
    err_sync_channel_mismatch: '同步目标必须属于当前会话的 AgentGroup 或其派生 Thread。',
    err_audit_not_connected: 'Auditor 审计节点尚未连接。',
    err_route_no_ws: 'WuKongIM /route 未返回 WebSocket 地址。',
    err_loopback_only: '仅允许本机回环地址访问。',
    err_origin_not_allowed: '来源 Origin 未获允许。',
    err_cross_site_blocked: '已拦截跨站请求。',
    err_content_type_json: 'Content-Type 必须为 application/json。',
    err_body_too_large: '请求体超出大小限制。',
    err_invalid_json: '请求体不是合法的 JSON。',
    err_malformed_path: '请求路径格式无效。',
    err_path_forbidden: '禁止访问该路径。',
    err_not_found: '未找到请求的资源。',
    err_method_not_allowed: '不支持该 HTTP 方法。',
    err_busy: '服务繁忙，请稍后重试。',
    err_internal: '服务器内部错误。',
    err_static: '加载静态资源失败。',
  },

  'zh-TW': {
    member_human: '人類負責人 (You)',
    member_coord: 'Coordinator (排程官)',
    member_coder: 'Coder (診斷工程師)',
    member_reviewer: 'Reviewer (安全審查)',
    member_audit: 'Auditor (唯讀稽核)',

    scope_main: '主群組',
    scope_thread: 'Thread',
    wake_default: '預設',
    reason_not_allow_send: '核心已攔截 NotAllowSend',

    audit_session_created: '已建立 AgentGroup ({channelId})，4 個 Agent 已透過真實 JSON-RPC WebSocket 上線',
    audit_member_attrs_updated: '就地更新成員屬性：{members}',
    audit_policy_updated: '已更新防迴圈策略：max_turns={maxTurns}, max_hop={maxHop}',
    audit_readonly_test: 'Auditor (read_only=true) 嘗試發送訊息 → reasonCode={reasonCode} ({detail})',
    audit_human_reset: '人類訊息抵達 (seq={seq})，核心防迴圈計數已歸零，群組恢復協作',
    audit_observed_msg: 'Auditor 觀察到 {fromKey} 於{scope}發言 (hop={hop}, wake=[{wake}])',
    audit_agent_woken: '{agentKey} 收到真實 WS 喚醒 (from={fromKey}, {scope}, hop={hop})',
    audit_turn_failed: '{agentKey} 非同步處理失敗：{detail}',
    audit_observed_stream_finish: 'Auditor 觀察到串流終態 stream.finish (clientMsgNo={clientMsgNo})',
    audit_stream_handoff: '{agentKey} 收到延遲串流交接 stream.finish（此前 stream.delta 全程靜默）',
    audit_reviewer_stream_failed: 'reviewer stream.finish 非同步處理失敗：{detail}',
    audit_chain_guard_frozen: '⛔ 核心 Chain Guard 觸發熔斷！{agentKey} 發送遭同步拒絕 (reasonCode=31 ReasonAgentLoopLimitExceeded)，等待人類發言重置',
    audit_send_rejected: '{agentKey} 發送遭拒絕：reasonCode={reasonCode} ({reasonText})',

    msg_readonly_probe: '嘗試以唯讀身分發送訊息（預期遭核心攔截）',
    msg_coord_loop: '[排程官] 啟動防迴圈壓力演練：指派 Coder 與 Reviewer 交替互審，直到觸發核心 Chain Guard 熔斷。',
    msg_coord_direct_reviewer: '[排程官] 收到安全審查請求，僅定向喚醒 Reviewer（Coder 保持靜默不消耗上下文）。',
    msg_coord_handoff: '[排程官] 已拆解任務「{task}」→ 定向喚醒 Coder 串流分析並產出修補程式，完成後透過 stream.finish 交接給 Reviewer。',
    msg_coder_thread: '[Coder·Thread] 已於子話題定位細節：針對「{task}」，建議在 Slot 寫入批次中先驗證版本號再送出。請 Reviewer 覆核。',
    msg_coder_loop: '[Coder·迴圈演練 #{hop}] 已調整修補方案，請 Reviewer 再次覆審…',
    msg_coder_stream_1: '[Coder·串流診斷] 1/3 根因定位：快取鍵未繫結最新策略版本號，並行更新時讀取到舊快照。\n',
    msg_coder_stream_2: '2/3 修補程式：在 Slot FSM 原子批次中強制遞增 SubscriberMutationVersion，確保遠端 Writer 立即使快取失效。\n',
    msg_coder_stream_3: '3/3 回歸驗證：已覆蓋單節點叢集與三節點 256-Hash-Slot 切換場景。正透過 stream.finish 交接給 Reviewer 終審…',
    msg_reviewer_thread: '[Reviewer·Thread] 覆核通過 ✓ 原子批次驗證與回滾邊界清晰，無須再喚醒排程官，結論已留存於本 Thread。',
    msg_reviewer_loop: '[Reviewer·迴圈演練 #{hop}] 仍有邊界待確認，退回 Coder 繼續修改…',
    msg_reviewer_direct: '[Reviewer] 定向安全審查完成 ✓（本次呼叫未喚醒 Coder）：針對「{task}」未發現權限越界或高基數標籤風險。',
    msg_reviewer_stream_finish: '[Reviewer·串流交接審查] 已收到 Coder 的完整 stream.finish 快照（串流產生期間本節點全程靜默）。修補程式審查通過 ✓ 建議合併。',

    err_session_not_found: '工作階段不存在或已關閉。',
    err_too_many_streams: '此工作階段的即時遙測連線數已達上限。',
    err_sync_channel_mismatch: '同步目標必須符合此工作階段的 AgentGroup 或其衍生 Thread。',
    err_audit_not_connected: 'Auditor 稽核節點尚未連線。',
    err_route_no_ws: 'WuKongIM /route 未回傳 WebSocket 位址。',
    err_loopback_only: '僅允許本機迴環位址存取。',
    err_origin_not_allowed: '來源 Origin 未獲允許。',
    err_cross_site_blocked: '已攔截跨站請求。',
    err_content_type_json: 'Content-Type 必須為 application/json。',
    err_body_too_large: '請求內容超出大小限制。',
    err_invalid_json: '請求內容不是有效的 JSON。',
    err_malformed_path: '請求路徑格式無效。',
    err_path_forbidden: '禁止存取該路徑。',
    err_not_found: '找不到請求的資源。',
    err_method_not_allowed: '不支援此 HTTP 方法。',
    err_busy: '伺服器忙碌中，請稍後再試。',
    err_internal: '伺服器內部錯誤。',
    err_static: '載入靜態檔案失敗。',
  },

  ja: {
    member_human: '人間の責任者 (You)',
    member_coord: 'Coordinator (進行役)',
    member_coder: 'Coder (診断エンジニア)',
    member_reviewer: 'Reviewer (セキュリティ審査)',
    member_audit: 'Auditor (読取専用監査)',

    scope_main: 'メイングループ',
    scope_thread: 'Thread',
    wake_default: 'デフォルト',
    reason_not_allow_send: 'コアがブロック NotAllowSend',

    audit_session_created: 'AgentGroup ({channelId}) を作成。4体の Agent が実 JSON-RPC WebSocket で接続済み',
    audit_member_attrs_updated: 'メンバー属性をインプレース更新: {members}',
    audit_policy_updated: 'ループ防止ポリシー更新: max_turns={maxTurns}, max_hop={maxHop}',
    audit_readonly_test: 'Auditor (read_only=true) 送信試行 → reasonCode={reasonCode} ({detail})',
    audit_human_reset: '人間のメッセージ到達 (seq={seq})。コアのループカウンタをリセットし協調を再開',
    audit_observed_msg: 'Auditor が {scope} で {fromKey} の発言を観測 (hop={hop}, wake=[{wake}])',
    audit_agent_woken: '{agentKey} が実 WS 起動を受信 (from={fromKey}, {scope}, hop={hop})',
    audit_turn_failed: '{agentKey} の非同期処理に失敗: {detail}',
    audit_observed_stream_finish: 'Auditor がストリーム終端 stream.finish を観測 (clientMsgNo={clientMsgNo})',
    audit_stream_handoff: '{agentKey} が遅延引継ぎ stream.finish を受信（stream.delta 中は完全静音）',
    audit_reviewer_stream_failed: 'reviewer stream.finish の非同期処理に失敗: {detail}',
    audit_chain_guard_frozen: '⛔ コア Chain Guard が遮断！{agentKey} の送信を同期拒否 (reasonCode=31 ReasonAgentLoopLimitExceeded)。人間の発言でリセット待ち',
    audit_send_rejected: '{agentKey} の送信を拒否: reasonCode={reasonCode} ({reasonText})',

    msg_readonly_probe: '読取専用 Auditor として送信を試行（コアによりブロックされる想定）',
    msg_coord_loop: '[進行役] ループ防止負荷演習を開始：コアの Chain Guard が遮断するまで Coder と Reviewer に相互レビューを委譲します。',
    msg_coord_direct_reviewer: '[進行役] セキュリティ審査を受領。Reviewer のみ選択起動します（Coder は静音のままコンテキストを消費しません）。',
    msg_coord_handoff: '[進行役] タスク「{task}」を分解 → Coder を選択起動してストリーム診断・パッチ生成を行い、stream.finish で Reviewer へ引き継ぎます。',
    msg_coder_thread: '[Coder·Thread] サブスレッドで詳細を特定：「{task}」は Slot 書き込みバッチでバージョン検証後にコミットすべきです。Reviewer の確認をお願いします。',
    msg_coder_loop: '[Coder·ループ演習 #{hop}] パッチを調整しました。Reviewer に再確認を依頼します…',
    msg_coder_stream_1: '[Coder·ストリーム診断] 1/3 根本原因：キャッシュキーが最新ポリシーバージョンに紐付いておらず、並列更新時に古いスナップショットを参照していました。\n',
    msg_coder_stream_2: '2/3 修正パッチ：Slot FSM のアトミックバッチ内で SubscriberMutationVersion を必ず加算し、リモート Writer のキャッシュを即時無効化します。\n',
    msg_coder_stream_3: '3/3 回帰検証：シングルノードクラスターおよび3ノード 256-Hash-Slot 切替で検証完了。stream.finish で Reviewer へ最終審査を引き継ぎます…',
    msg_reviewer_thread: '[Reviewer·Thread] 確認完了 ✓ アトミックバッチ検証とロールバック境界は明確です。進行役を再起動せず、結論をこの Thread に記録しました。',
    msg_reviewer_loop: '[Reviewer·ループ演習 #{hop}] 未確認の境界ケースが残っています。Coder へ差し戻します…',
    msg_reviewer_direct: '[Reviewer] 選択セキュリティ審査完了 ✓（Coder は未起動）：「{task}」に権限昇格や高カーディナリティラベルのリスクは見つかりませんでした。',
    msg_reviewer_stream_finish: '[Reviewer·ストリーム引継ぎ審査] Coder の完全な stream.finish スナップショットを受領（生成中はこのノードは完全静音）。パッチ承認 ✓ マージ可能です。',

    err_session_not_found: 'セッションが見つかりません。',
    err_too_many_streams: 'このセッションのテレメトリストリーム数が上限に達しました。',
    err_sync_channel_mismatch: '同期対象はこのセッションの AgentGroup または派生 Thread である必要があります。',
    err_audit_not_connected: 'Auditor エージェントが接続されていません。',
    err_route_no_ws: 'WuKongIM /route が WebSocket アドレスを返しませんでした。',
    err_loopback_only: 'ループバックアドレスからのアクセスのみ許可されています。',
    err_origin_not_allowed: '許可されていない Origin です。',
    err_cross_site_blocked: 'クロスサイトリクエストはブロックされました。',
    err_content_type_json: 'Content-Type は application/json である必要があります。',
    err_body_too_large: 'リクエストボディがサイズ上限を超えています。',
    err_invalid_json: '無効な JSON リクエストボディです。',
    err_malformed_path: '不正なリクエストパスです。',
    err_path_forbidden: 'このパスへのアクセスは禁止されています。',
    err_not_found: 'リソースが見つかりません。',
    err_method_not_allowed: '許可されていない HTTP メソッドです。',
    err_busy: 'サーバーが混雑しています。しばらくしてから再試行してください。',
    err_internal: 'サーバー内部エラーが発生しました。',
    err_static: '静的アセットの読み込みに失敗しました。',
  },

  ko: {
    member_human: '사람 담당자 (You)',
    member_coord: 'Coordinator (조율자)',
    member_coder: 'Coder (진단 엔지니어)',
    member_reviewer: 'Reviewer (보안 리뷰)',
    member_audit: 'Auditor (읽기 전용 감사)',

    scope_main: '메인 그룹',
    scope_thread: 'Thread',
    wake_default: '기본',
    reason_not_allow_send: '코어 차단됨 NotAllowSend',

    audit_session_created: 'AgentGroup ({channelId}) 생성 완료. 4개 Agent가 실제 JSON-RPC WebSocket으로 온라인 연결됨',
    audit_member_attrs_updated: '멤버 속성 즉시 업데이트: {members}',
    audit_policy_updated: '루프 방지 정책 업데이트: max_turns={maxTurns}, max_hop={maxHop}',
    audit_readonly_test: 'Auditor (read_only=true) 전송 시도 → reasonCode={reasonCode} ({detail})',
    audit_human_reset: '사람 메시지 도착 (seq={seq}). 코어 루프 카운터가 초기화되어 협업이 재개됨',
    audit_observed_msg: 'Auditor가 {scope}에서 {fromKey} 발언 관측 (hop={hop}, wake=[{wake}])',
    audit_agent_woken: '{agentKey}가 실제 WS 호출 수신 (from={fromKey}, {scope}, hop={hop})',
    audit_turn_failed: '{agentKey} 비동기 처리 실패: {detail}',
    audit_observed_stream_finish: 'Auditor가 스트림 종료 stream.finish 관측 (clientMsgNo={clientMsgNo})',
    audit_stream_handoff: '{agentKey}가 지연 스트림 인계 stream.finish 수신 (stream.delta 중 완전 대기)',
    audit_reviewer_stream_failed: 'reviewer stream.finish 비동기 처리 실패: {detail}',
    audit_chain_guard_frozen: '⛔ 코어 Chain Guard 차단 발동! {agentKey} 전송이 동기 거부됨 (reasonCode=31 ReasonAgentLoopLimitExceeded). 사람 메시지로 초기화 대기 중',
    audit_send_rejected: '{agentKey} 전송 거부: reasonCode={reasonCode} ({reasonText})',

    msg_readonly_probe: '읽기 전용 Auditor 권한으로 전송 시도 (코어 차단 예상)',
    msg_coord_loop: '[조율자] 루프 방지 스트레스 훈련 시작: 코어 Chain Guard가 차단할 때까지 Coder와 Reviewer의 상호 검토를 위임합니다.',
    msg_coord_direct_reviewer: '[조율자] 보안 리뷰 요청 수신 — Reviewer만 선택 호출합니다 (Coder는 컨텍스트 소비 없이 대기 유지).',
    msg_coord_handoff: '[조율자] 작업 "{task}" 분해 완료 → Coder를 선택 호출해 스트리밍 진단 및 패치를 생성하고, stream.finish로 Reviewer에게 인계합니다.',
    msg_coder_thread: '[Coder·Thread] 하위 스레드에서 세부 원인 확인: "{task}" 건은 Slot 쓰기 배치 커밋 전 버전을 먼저 검증해야 합니다. Reviewer 재확인 부탁드립니다.',
    msg_coder_loop: '[Coder·루프 훈련 #{hop}] 패치를 수정했습니다. Reviewer 재검토를 요청합니다…',
    msg_coder_stream_1: '[Coder·스트림 진단] 1/3 근본 원인: 캐시 키가 최신 정책 버전에 바인딩되지 않아 동시 업데이트 시 이전 스냅샷을 읽었습니다.\n',
    msg_coder_stream_2: '2/3 수정 패치: Slot FSM 원자 배치에서 SubscriberMutationVersion을 강제 증가시켜 원격 Writer 캐시를 즉시 무효화합니다.\n',
    msg_coder_stream_3: '3/3 회귀 검증: 단일 노드 클러스터 및 3노드 256-Hash-Slot 전환 시나리오 검증 완료. stream.finish로 Reviewer 최종 리뷰로 인계 중…',
    msg_reviewer_thread: '[Reviewer·Thread] 검증 통과 ✓ 원자 배치 검증과 롤백 경계가 명확합니다. 조율자를 깨우지 않고 결론을 이 Thread에 기록했습니다.',
    msg_reviewer_loop: '[Reviewer·루프 훈련 #{hop}] 경계 조건이 남아 있습니다. Coder에게 재수정을 요청합니다…',
    msg_reviewer_direct: '[Reviewer] 선택 보안 리뷰 완료 ✓ (Coder 미호출): "{task}"에서 권한 상승이나 고카디널리티 레이블 위험이 발견되지 않았습니다.',
    msg_reviewer_stream_finish: '[Reviewer·스트림 인계 리뷰] Coder의 전체 stream.finish 스냅샷을 수신했습니다 (스트리밍 중 본 노드는 완전 대기). 패치 승인 ✓ 병합을 권장합니다.',

    err_session_not_found: '세션을 찾을 수 없습니다.',
    err_too_many_streams: '이 세션의 텔레메트리 스트림 수가 한도를 초과했습니다.',
    err_sync_channel_mismatch: '동기화 대상은 현재 세션의 AgentGroup 또는 파생 Thread여야 합니다.',
    err_audit_not_connected: 'Auditor 에이전트가 연결되지 않았습니다.',
    err_route_no_ws: 'WuKongIM /route가 WebSocket 주소를 반환하지 않았습니다.',
    err_loopback_only: '로컬 루프백 호스트만 허용됩니다.',
    err_origin_not_allowed: '허용되지 않은 Origin입니다.',
    err_cross_site_blocked: '교차 사이트 요청이 차단되었습니다.',
    err_content_type_json: 'Content-Type은 application/json이어야 합니다.',
    err_body_too_large: '요청 본문이 크기 제한을 초과했습니다.',
    err_invalid_json: '유효하지 않은 JSON 요청 본문입니다.',
    err_malformed_path: '잘못된 요청 경로입니다.',
    err_path_forbidden: '이 경로에 대한 접근이 금지되었습니다.',
    err_not_found: '요청한 리소스를 찾을 수 없습니다.',
    err_method_not_allowed: '허용되지 않은 HTTP 메서드입니다.',
    err_busy: '서버가 혼잡합니다. 잠시 후 다시 시도해 주세요.',
    err_internal: '서버 내부 오류가 발생했습니다.',
    err_static: '정적 리소스를 불러오지 못했습니다.',
  },

  es: {
    member_human: 'Responsable humano (You)',
    member_coord: 'Coordinator (Coordinador)',
    member_coder: 'Coder (Diagnóstico)',
    member_reviewer: 'Reviewer (Seguridad)',
    member_audit: 'Auditor (Solo lectura)',

    scope_main: 'grupo principal',
    scope_thread: 'Thread',
    wake_default: 'predeterminado',
    reason_not_allow_send: 'bloqueado por el núcleo: NotAllowSend',

    audit_session_created: 'AgentGroup ({channelId}) creado; 4 agentes en línea vía JSON-RPC WebSocket real',
    audit_member_attrs_updated: 'Atributos actualizados en vivo: {members}',
    audit_policy_updated: 'Política antibucles actualizada: max_turns={maxTurns}, max_hop={maxHop}',
    audit_readonly_test: 'Auditor (read_only=true) intentó enviar → reasonCode={reasonCode} ({detail})',
    audit_human_reset: 'Llegó mensaje humano (seq={seq}); contador antibucles reiniciado, colaboración reanudada',
    audit_observed_msg: 'Auditor observó a {fromKey} en {scope} (hop={hop}, wake=[{wake}])',
    audit_agent_woken: '{agentKey} recibió activación WS real (from={fromKey}, {scope}, hop={hop})',
    audit_turn_failed: 'Fallo asíncrono en {agentKey}: {detail}',
    audit_observed_stream_finish: 'Auditor observó fin de stream stream.finish (clientMsgNo={clientMsgNo})',
    audit_stream_handoff: '{agentKey} recibió relevo diferido stream.finish (silencioso durante stream.delta)',
    audit_reviewer_stream_failed: 'Fallo asíncrono en stream.finish de reviewer: {detail}',
    audit_chain_guard_frozen: '⛔ ¡Chain Guard activado! Envío de {agentKey} rechazado de forma síncrona (reasonCode=31 ReasonAgentLoopLimitExceeded); esperando mensaje humano',
    audit_send_rejected: 'Envío de {agentKey} rechazado: reasonCode={reasonCode} ({reasonText})',

    msg_readonly_probe: 'Intentando enviar como Auditor de solo lectura (debe bloquearlo el núcleo)',
    msg_coord_loop: '[Coordinador] Iniciando prueba antibucles: delegando a Coder y Reviewer alternarse hasta disparar el Chain Guard del núcleo.',
    msg_coord_direct_reviewer: '[Coordinador] Revisión de seguridad solicitada: activando solo a Reviewer (Coder sigue silencioso sin gastar contexto).',
    msg_coord_handoff: '[Coordinador] Tarea «{task}» descompuesta → activando a Coder para diagnóstico en streaming y parche, con relevo a Reviewer vía stream.finish.',
    msg_coder_thread: '[Coder·Thread] Detalle aislado en el hilo sobre «{task}»: validar la versión antes de confirmar el lote de escritura del Slot. Pasa a Reviewer.',
    msg_coder_loop: '[Coder·Prueba bucle #{hop}] Parche ajustado; solicitando nueva revisión de Reviewer…',
    msg_coder_stream_1: '[Coder·Diagnóstico stream] 1/3 Causa raíz: la clave de caché no incluía la última versión de política y devolvía una instantánea obsoleta bajo concurrencia.\n',
    msg_coder_stream_2: '2/3 Parche: incrementar SubscriberMutationVersion atómicamente en el lote FSM del Slot para invalidar la caché de escritores remotos al instante.\n',
    msg_coder_stream_3: '3/3 Regresión: verificado en clúster de un solo nodo y conmutación 256-Hash-Slot de 3 nodos. Pasando relevo a Reviewer vía stream.finish…',
    msg_reviewer_thread: '[Reviewer·Thread] Verificado ✓ Límites de validación atómica y rollback correctos; sin despertar al Coordinador. Conclusión guardada en este Thread.',
    msg_reviewer_loop: '[Reviewer·Prueba bucle #{hop}] Quedan casos límite pendientes; devuelto a Coder para ajuste…',
    msg_reviewer_direct: '[Reviewer] Revisión de seguridad dirigida completada ✓ (Coder no fue activado): sin escalada de privilegios ni etiquetas de alta cardinalidad en «{task}».',
    msg_reviewer_stream_finish: '[Reviewer·Relevo stream] Instantánea completa stream.finish de Coder recibida (este nodo estuvo silencioso en streaming). Parche aprobado ✓ Listo para fusionar.',

    err_session_not_found: 'Sesión no encontrada.',
    err_too_many_streams: 'Demasiados flujos de telemetría abiertos para esta sesión.',
    err_sync_channel_mismatch: 'El canal de sincronización debe pertenecer al AgentGroup de esta sesión o a uno de sus Threads.',
    err_audit_not_connected: 'El agente Auditor no está conectado.',
    err_route_no_ws: 'WuKongIM /route no devolvió una dirección WebSocket.',
    err_loopback_only: 'Solo se permiten hosts loopback locales.',
    err_origin_not_allowed: 'Origen no permitido.',
    err_cross_site_blocked: 'Solicitudes cross-site bloqueadas.',
    err_content_type_json: 'Content-Type debe ser application/json.',
    err_body_too_large: 'El cuerpo de la solicitud supera el límite permitido.',
    err_invalid_json: 'Cuerpo JSON inválido.',
    err_malformed_path: 'Ruta de solicitud mal formada.',
    err_path_forbidden: 'Acceso a la ruta prohibido.',
    err_not_found: 'Recurso no encontrado.',
    err_method_not_allowed: 'Método HTTP no permitido.',
    err_busy: 'Servidor ocupado; inténtalo de nuevo en breve.',
    err_internal: 'Error interno del servidor.',
    err_static: 'Error al cargar el recurso estático.',
  },

  'pt-BR': {
    member_human: 'Líder Humano (You)',
    member_coord: 'Coordinator (Coordenador)',
    member_coder: 'Coder (Diagnóstico)',
    member_reviewer: 'Reviewer (Segurança)',
    member_audit: 'Auditor (Somente leitura)',

    scope_main: 'grupo principal',
    scope_thread: 'Thread',
    wake_default: 'padrão',
    reason_not_allow_send: 'bloqueado pelo núcleo: NotAllowSend',

    audit_session_created: 'AgentGroup ({channelId}) criado; 4 agentes online via JSON-RPC WebSocket real',
    audit_member_attrs_updated: 'Atributos atualizados no local: {members}',
    audit_policy_updated: 'Política antiloop atualizada: max_turns={maxTurns}, max_hop={maxHop}',
    audit_readonly_test: 'Auditor (read_only=true) tentou enviar → reasonCode={reasonCode} ({detail})',
    audit_human_reset: 'Mensagem humana recebida (seq={seq}); contador antiloop zerado, colaboração retomada',
    audit_observed_msg: 'Auditor observou {fromKey} em {scope} (hop={hop}, wake=[{wake}])',
    audit_agent_woken: '{agentKey} recebeu despertar WS real (from={fromKey}, {scope}, hop={hop})',
    audit_turn_failed: 'Falha assíncrona em {agentKey}: {detail}',
    audit_observed_stream_finish: 'Auditor observou stream.finish terminal (clientMsgNo={clientMsgNo})',
    audit_stream_handoff: '{agentKey} recebeu repasse diferido stream.finish (silencioso durante stream.delta)',
    audit_reviewer_stream_failed: 'Falha assíncrona no stream.finish do reviewer: {detail}',
    audit_chain_guard_frozen: '⛔ Chain Guard acionado! Envio de {agentKey} rejeitado sincronamente (reasonCode=31 ReasonAgentLoopLimitExceeded); aguardando resposta humana',
    audit_send_rejected: 'Envio de {agentKey} rejeitado: reasonCode={reasonCode} ({reasonText})',

    msg_readonly_probe: 'Tentando enviar como Auditor somente leitura (esperado bloqueio pelo núcleo)',
    msg_coord_loop: '[Coordenador] Iniciando teste antiloop: delegando Coder e Reviewer em revisão alternada até disparar o Chain Guard do núcleo.',
    msg_coord_direct_reviewer: '[Coordenador] Revisão de segurança solicitada — despertando apenas Reviewer (Coder segue silencioso sem consumir contexto).',
    msg_coord_handoff: '[Coordenador] Tarefa "{task}" dividida → despertando Coder para diagnóstico em streaming e patch, com repasse ao Reviewer via stream.finish.',
    msg_coder_thread: '[Coder·Thread] Detalhe isolado na Thread para "{task}": validar a versão antes de confirmar o lote de escrita do Slot. Passando ao Reviewer.',
    msg_coder_loop: '[Coder·Teste loop #{hop}] Patch ajustado; solicitando nova revisão ao Reviewer…',
    msg_coder_stream_1: '[Coder·Diagnóstico stream] 1/3 Causa raiz: a chave de cache não vinculava a versão mais recente da política, lendo snapshot antigo em atualizações concorrentes.\n',
    msg_coder_stream_2: '2/3 Patch de correção: incrementar SubscriberMutationVersion atomicamente no lote FSM do Slot para invalidar o cache dos writers remotos imediatamente.\n',
    msg_coder_stream_3: '3/3 Regressão: verificado em cluster de nó único e troca 256-Hash-Slot com 3 nós. Repassando ao Reviewer via stream.finish…',
    msg_reviewer_thread: '[Reviewer·Thread] Verificado ✓ Checagem atômica de lote e limites de rollback consistentes; sem despertar o Coordenador. Conclusão salva nesta Thread.',
    msg_reviewer_loop: '[Reviewer·Teste loop #{hop}] Ainda há bordas pendentes; devolvendo ao Coder para ajuste…',
    msg_reviewer_direct: '[Reviewer] Revisão de segurança direcionada concluída ✓ (Coder não foi despertado): sem escalonamento de privilégios ou alta cardinalidade em "{task}".',
    msg_reviewer_stream_finish: '[Reviewer·Repasse stream] Snapshot completo stream.finish do Coder recebido (este nó ficou silencioso no streaming). Patch aprovado ✓ Pronto para merge.',

    err_session_not_found: 'Sessão não encontrada.',
    err_too_many_streams: 'Muitos fluxos de telemetria abertos para esta sessão.',
    err_sync_channel_mismatch: 'O canal de sincronização deve corresponder ao AgentGroup desta sessão ou a uma de suas Threads.',
    err_audit_not_connected: 'Agente Auditor não está conectado.',
    err_route_no_ws: 'WuKongIM /route não retornou um endereço WebSocket.',
    err_loopback_only: 'Apenas hosts loopback locais são permitidos.',
    err_origin_not_allowed: 'Origem não permitida.',
    err_cross_site_blocked: 'Requisições cross-site bloqueadas.',
    err_content_type_json: 'Content-Type deve ser application/json.',
    err_body_too_large: 'Corpo da requisição excede o limite de tamanho.',
    err_invalid_json: 'Corpo JSON inválido.',
    err_malformed_path: 'Caminho de requisição malformado.',
    err_path_forbidden: 'Acesso ao caminho proibido.',
    err_not_found: 'Recurso não encontrado.',
    err_method_not_allowed: 'Método HTTP não permitido.',
    err_busy: 'Servidor ocupado; tente novamente em instantes.',
    err_internal: 'Erro interno do servidor.',
    err_static: 'Falha ao carregar ativo estático.',
  },

  ru: {
    member_human: 'Человек-руководитель (You)',
    member_coord: 'Coordinator (Диспетчер)',
    member_coder: 'Coder (Диагностика)',
    member_reviewer: 'Reviewer (Безопасность)',
    member_audit: 'Auditor (Только чтение)',

    scope_main: 'основной группе',
    scope_thread: 'Thread',
    wake_default: 'по умолчанию',
    reason_not_allow_send: 'заблокировано ядром: NotAllowSend',

    audit_session_created: 'Создана AgentGroup ({channelId}); 4 агента подключены по реальному JSON-RPC WebSocket',
    audit_member_attrs_updated: 'Атрибуты участников обновлены на месте: {members}',
    audit_policy_updated: 'Политика защиты от циклов обновлена: max_turns={maxTurns}, max_hop={maxHop}',
    audit_readonly_test: 'Auditor (read_only=true) попытался отправить → reasonCode={reasonCode} ({detail})',
    audit_human_reset: 'Получено сообщение человека (seq={seq}); счётчик циклов ядра сброшен, работа возобновлена',
    audit_observed_msg: 'Auditor зафиксировал {fromKey} в {scope} (hop={hop}, wake=[{wake}])',
    audit_agent_woken: '{agentKey} получил реальный WS-вызов (from={fromKey}, {scope}, hop={hop})',
    audit_turn_failed: 'Асинхронная ошибка {agentKey}: {detail}',
    audit_observed_stream_finish: 'Auditor зафиксировал финальный stream.finish (clientMsgNo={clientMsgNo})',
    audit_stream_handoff: '{agentKey} получил отложенную передачу stream.finish (во время stream.delta молчал)',
    audit_reviewer_stream_failed: 'Асинхронная ошибка reviewer stream.finish: {detail}',
    audit_chain_guard_frozen: '⛔ Сработал Chain Guard ядра! Отправка {agentKey} синхронно отклонена (reasonCode=31 ReasonAgentLoopLimitExceeded); ожидается ответ человека',
    audit_send_rejected: 'Отправка {agentKey} отклонена: reasonCode={reasonCode} ({reasonText})',

    msg_readonly_probe: 'Попытка отправки от имени Auditor (только чтение; ожидается блокировка ядром)',
    msg_coord_loop: '[Диспетчер] Запускаю тест защиты от циклов: Coder и Reviewer будут обмениваться правками до срабатывания Chain Guard ядра.',
    msg_coord_direct_reviewer: '[Диспетчер] Получен запрос на ревью безопасности — вызываю только Reviewer (Coder остаётся неактивным и не тратит контекст).',
    msg_coord_handoff: '[Диспетчер] Задача «{task}» разбита → вызываю Coder для потоковой диагностики и патча с передачей Reviewer через stream.finish.',
    msg_coder_thread: '[Coder·Thread] Детали локализованы в треде по «{task}»: проверяем версию перед коммитом батча записи Slot. Передаю Reviewer на проверку.',
    msg_coder_loop: '[Coder·Тест цикла #{hop}] Патч скорректирован — прошу Reviewer перепроверить…',
    msg_coder_stream_1: '[Coder·Потоковая диагностика] 1/3 Причина: ключ кэша не был привязан к актуальной версии политики, из-за чего при конкурентных обновлениях читался устаревший снимок.\n',
    msg_coder_stream_2: '2/3 Патч: атомарно увеличиваем SubscriberMutationVersion в батче Slot FSM, чтобы удалённые Writer немедленно сбрасывали кэш.\n',
    msg_coder_stream_3: '3/3 Регрессия: проверено на одноузловом кластере и при переключении 3-узлового 256-Hash-Slot. Передаю Reviewer на финальное ревью через stream.finish…',
    msg_reviewer_thread: '[Reviewer·Thread] Проверено ✓ Проверки атомарного батча и границы отката корректны — Диспетчера будить не нужно, итог сохранён в этом Thread.',
    msg_reviewer_loop: '[Reviewer·Тест цикла #{hop}] Остались открытые граничные случаи — возвращаю Coder на доработку…',
    msg_reviewer_direct: '[Reviewer] Точечное ревью безопасности завершено ✓ (Coder не вызывался): рисков повышения прав или высокой кардинальности меток для «{task}» не выявлено.',
    msg_reviewer_stream_finish: '[Reviewer·Ревью после стрима] Получен полный снимок stream.finish от Coder (во время генерации этот узел молчал). Патч одобрен ✓ Можно вливать.',

    err_session_not_found: 'Сессия не найдена.',
    err_too_many_streams: 'Открыто слишком много потоков телеметрии для этой сессии.',
    err_sync_channel_mismatch: 'Канал синхронизации должен совпадать с AgentGroup этой сессии или её дочерним Thread.',
    err_audit_not_connected: 'Агент Auditor не подключён.',
    err_route_no_ws: 'WuKongIM /route не вернул адрес WebSocket.',
    err_loopback_only: 'Разрешены только локальные loopback-адреса.',
    err_origin_not_allowed: 'Источник Origin не разрешён.',
    err_cross_site_blocked: 'Межсайтовые запросы заблокированы.',
    err_content_type_json: 'Content-Type должен быть application/json.',
    err_body_too_large: 'Тело запроса превышает допустимый размер.',
    err_invalid_json: 'Некорректный JSON в теле запроса.',
    err_malformed_path: 'Некорректный путь запроса.',
    err_path_forbidden: 'Доступ по этому пути запрещён.',
    err_not_found: 'Ресурс не найден.',
    err_method_not_allowed: 'HTTP-метод не поддерживается.',
    err_busy: 'Сервер перегружен, повторите попытку чуть позже.',
    err_internal: 'Внутренняя ошибка сервера.',
    err_static: 'Не удалось загрузить статический файл.',
  },
};

export function t(lang, key, params) {
  const locale = normalizeLocale(lang) || 'en';
  const table = MESSAGES[locale] || MESSAGES.en;
  const raw = table[key] ?? MESSAGES.en[key] ?? String(key);
  if (!params) return raw;
  return raw.replace(/\{(\w+)\}/g, (match, k) =>
    Object.prototype.hasOwnProperty.call(params, k) ? String(params[k]) : match,
  );
}

export function memberLabelsForLocale(lang) {
  return {
    human: t(lang, 'member_human'),
    coord: t(lang, 'member_coord'),
    coder: t(lang, 'member_coder'),
    reviewer: t(lang, 'member_reviewer'),
    audit: t(lang, 'member_audit'),
  };
}

export function renderAuditEntryText(lang, i18nKey, i18nParams) {
  if (!i18nKey) return '';
  const p = { ...(i18nParams || {}) };
  if (p.scopeKey) {
    p.scope = t(lang, p.scopeKey);
  }
  if (p.useWakeDefault) {
    p.wake = t(lang, 'wake_default');
  }
  if (p.useReasonNotAllowSend) {
    p.detail = t(lang, 'reason_not_allow_send');
  }
  return t(lang, i18nKey, p);
}
