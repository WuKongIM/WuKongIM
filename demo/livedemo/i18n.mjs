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
    .filter(item => item.tag && item.q > 0)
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

export function explicitLocale(req, url, body) {
  const fromHeader = normalizeLocale(req?.headers?.['x-wk-demo-lang']);
  if (fromHeader) return fromHeader;
  const fromQuery = normalizeLocale(queryLang(req, url));
  if (fromQuery) return fromQuery;
  const fromBody = normalizeLocale(body && typeof body === 'object' ? body.lang : null);
  if (fromBody) return fromBody;
  return null;
}

export function resolveLocale(req, url, body) {
  return (
    explicitLocale(req, url, body) ||
    parseAcceptLanguage(req?.headers?.['accept-language']) ||
    'en'
  );
}

const VIEWER_PRESETS = {
  en: ['Alex', 'Sam'],
  'zh-CN': ['小林', '小陈'],
  'zh-TW': ['小林', '小陳'],
  ja: ['ハル', 'ユイ'],
  ko: ['민수', '지은'],
  es: ['Lucía', 'Mateo'],
  'pt-BR': ['Lucas', 'Sofia'],
  ru: ['Артём', 'София'],
};

export const MESSAGES = {
  en: {
    notif_room_state_updated: 'Host updated the live room state',
    viewer_numbered: 'Viewer {index}',
    err_room_closed: 'This demo has ended. Please create a new live room.',
    err_room_busy: 'Too many room operations in progress. Please try again shortly.',
    err_room_limit: 'Up to 8 demo rooms can run at once. End an existing room and try again.',
    err_viewer_limit: 'This demo room supports up to 16 viewers.',
    err_idempotency_conflict: 'The same operation ID cannot be reused with different parameters.',
    err_operation_pending: 'A previous moderation action is pending confirmation. Retry the original action first.',
    err_viewer_missing: 'This viewer has already left the demo.',
    err_operation_missing: 'This operation is no longer within the demo retention window.',
    err_retry_only_current_pending: 'Only the currently pending operation can be retried.',
    err_notification_missing: 'This notification is no longer retained. Restore the current snapshot instead.',
    err_viewer_key_invalid: 'This viewer recovery credential is no longer valid.',
    err_leave_pending_target: 'Moderation for this viewer is pending confirmation. Retry the original action or end the room first.',
    err_invalid_request: 'Invalid request format.',
    err_invalid_room_id: 'Invalid live room ID.',
    err_invalid_request_id: 'Operation ID must be a valid UUID.',
    err_session_required: 'A valid demo session is required.',
    err_room_gone: 'This demo has ended or the service restarted. Please enter again.',
    err_room_expired: 'This demo has expired. Please create a new live room.',
    err_host_only: 'Only the host of this demo room can perform this action.',
    err_json_required: 'JSON request body is required.',
    err_body_limit: 'Request body cannot exceed 4 KiB.',
    err_body_timeout: 'Timed out while reading the request body.',
    err_body_incomplete: 'Request body was not delivered completely.',
    err_invalid_json: 'Request body must be valid JSON.',
    err_notice_too_long: 'Announcement must be 120 characters or fewer.',
    err_invalid_mute_command: 'Invalid moderation action format.',
    err_loopback_only: 'Only loopback demo requests are allowed.',
    err_origin_denied: 'Only demo page origins are allowed.',
    err_shutting_down: 'The demo service is shutting down.',
    err_too_busy: 'Too many demo requests. Please try again shortly.',
    err_state_get_only: 'Reading room state requires GET.',
    err_not_found: 'Demo API endpoint not found.',
    err_post_only: 'This action requires POST.',
    err_invite_invalid: 'Invalid viewer invitation.',
    err_invalid_retry_phase: 'Invalid retry phase.',
    err_product_unavailable: 'Demo backend could not confirm the WuKongIM request. Check WuKongIM and try again.',
  },
  'zh-CN': {
    notif_room_state_updated: '主播更新直播间状态',
    viewer_numbered: '观众 {index}',
    err_room_closed: '这场演示已结束，请重新创建直播间。',
    err_room_busy: '直播间操作较多，请稍后重试。',
    err_room_limit: '最多同时准备 8 场演示，请结束已有直播间后重试。',
    err_viewer_limit: '本场演示最多加入 16 位观众。',
    err_idempotency_conflict: '同一操作编号不能改变操作内容。',
    err_operation_pending: '上一项权限操作待确认，请先重试原操作。',
    err_viewer_missing: '该观众已离开本场演示。',
    err_operation_missing: '这项操作已不在演示保留范围内。',
    err_retry_only_current_pending: '只能重试当前待确认的原操作。',
    err_notification_missing: '这份通知已不在演示保留范围内，请恢复当前快照。',
    err_viewer_key_invalid: '这份观众恢复凭据已失效。',
    err_leave_pending_target: '该观众的权限操作待确认，请先重试原操作或结束直播间。',
    err_invalid_request: '请求格式有误。',
    err_invalid_room_id: '直播间编号无效。',
    err_invalid_request_id: '操作编号需使用 UUID。',
    err_session_required: '需要有效的演示会话。',
    err_room_gone: '这场演示已结束或服务已重启，请重新进入。',
    err_room_expired: '这场演示已过期，请重新创建直播间。',
    err_host_only: '此操作仅限本场演示的主播。',
    err_json_required: '需要 JSON 请求。',
    err_body_limit: '请求不能超过 4 KiB。',
    err_body_timeout: '请求正文读取超时。',
    err_body_incomplete: '请求未完整送达。',
    err_invalid_json: '请求需为有效的 JSON。',
    err_notice_too_long: '公告最多 120 字。',
    err_invalid_mute_command: '权限操作格式有误。',
    err_loopback_only: '仅允许本机演示请求。',
    err_origin_denied: '仅允许演示页面访问。',
    err_shutting_down: '演示服务正在结束。',
    err_too_busy: '演示请求过多，请稍后重试。',
    err_state_get_only: '状态读取需使用 GET。',
    err_not_found: '演示接口不存在。',
    err_post_only: '此操作需使用 POST。',
    err_invite_invalid: '观众邀请无效。',
    err_invalid_retry_phase: '重试阶段无效。',
    err_product_unavailable: '演示服务无法确认产品请求，请检查 WuKongIM 后重试。',
  },
  'zh-TW': {
    notif_room_state_updated: '主播已更新直播間狀態',
    viewer_numbered: '觀眾 {index}',
    err_room_closed: '這場展示已結束，請重新建立直播間。',
    err_room_busy: '直播間操作較多，請稍後重試。',
    err_room_limit: '最多同時建立 8 場展示，請先結束現有直播間後重試。',
    err_viewer_limit: '本場展示最多加入 16 位觀眾。',
    err_idempotency_conflict: '相同的操作編號不可變更操作內容。',
    err_operation_pending: '上一項權限操作待確認，請先重試原操作。',
    err_viewer_missing: '該觀眾已離開本場展示。',
    err_operation_missing: '此項操作已不在展示保留範圍內。',
    err_retry_only_current_pending: '僅可重試目前待確認的原操作。',
    err_notification_missing: '這份通知已不在展示保留範圍內，請恢復目前快照。',
    err_viewer_key_invalid: '這份觀眾恢復憑證已失效。',
    err_leave_pending_target: '該觀眾的權限操作待確認，請先重試原操作或結束直播間。',
    err_invalid_request: '請求格式有誤。',
    err_invalid_room_id: '直播間編號無效。',
    err_invalid_request_id: '操作編號須使用 UUID。',
    err_session_required: '需要有效的展示工作階段。',
    err_room_gone: '這場展示已結束或伺服器已重啟，請重新進入。',
    err_room_expired: '這場展示已逾時失效，請重新建立直播間。',
    err_host_only: '此操作僅限本場展示的主播執行。',
    err_json_required: '需要 JSON 格式的請求。',
    err_body_limit: '請求內容不可超過 4 KiB。',
    err_body_timeout: '讀取請求內容逾時。',
    err_body_incomplete: '請求未完整送達。',
    err_invalid_json: '請求須為有效的 JSON。',
    err_notice_too_long: '公告最多 120 字。',
    err_invalid_mute_command: '權限操作格式有誤。',
    err_loopback_only: '僅允許本機展示請求。',
    err_origin_denied: '僅允許展示頁面來源存取。',
    err_shutting_down: '展示服務正在關閉。',
    err_too_busy: '展示請求過多，請稍後重試。',
    err_state_get_only: '讀取狀態須使用 GET。',
    err_not_found: '展示 API 端點不存在。',
    err_post_only: '此操作須使用 POST。',
    err_invite_invalid: '觀眾邀請連結無效。',
    err_invalid_retry_phase: '重試階段無效。',
    err_product_unavailable: '展示服務無法確認 WuKongIM 請求，請檢查伺服器狀態後重試。',
  },
  ja: {
    notif_room_state_updated: '配信者がルーム状態を更新しました',
    viewer_numbered: '視聴者 {index}',
    err_room_closed: 'このデモは終了しました。新しいライブ配信ルームを作成してください。',
    err_room_busy: 'ルーム操作が混み合っています。しばらくしてから再試行してください。',
    err_room_limit: '同時に作成できるデモは最大 8 ルームです。既存のルームを終了してから再試行してください。',
    err_viewer_limit: 'このデモルームに参加できる視聴者は最大 16 名です。',
    err_idempotency_conflict: '同じ操作 ID で異なる内容の操作は実行できません。',
    err_operation_pending: '前回の権限操作が確認待ちです。先に元の操作を再試行してください。',
    err_viewer_missing: 'この視聴者はすでにデモから退出しました。',
    err_operation_missing: 'この操作はデモの保持範囲外です。',
    err_retry_only_current_pending: '現在確認待ちの元の操作のみ再試行できます。',
    err_notification_missing: 'この通知は保持範囲外です。現在のスナップショットを復元してください。',
    err_viewer_key_invalid: 'この視聴者の復元資格情報は無効です。',
    err_leave_pending_target: 'この視聴者の権限操作が確認待ちです。先に元の操作を再試行するかルームを終了してください。',
    err_invalid_request: 'リクエスト形式が正しくありません。',
    err_invalid_room_id: 'ライブ配信ルーム ID が無効です。',
    err_invalid_request_id: '操作 ID には UUID を指定してください。',
    err_session_required: '有効なデモセッションが必要です。',
    err_room_gone: 'このデモは終了したかサーバーが再起動されました。もう一度入室してください。',
    err_room_expired: 'このデモは期限切れです。新しいライブ配信ルームを作成してください。',
    err_host_only: 'この操作はこのデモルームの配信者のみ実行できます。',
    err_json_required: 'JSON 形式のリクエストが必要です。',
    err_body_limit: 'リクエスト本文は 4 KiB を超えることはできません。',
    err_body_timeout: 'リクエスト本文の読み取りがタイムアウトしました。',
    err_body_incomplete: 'リクエストが完全に届きませんでした。',
    err_invalid_json: 'リクエスト本文は有効な JSON である必要があります。',
    err_notice_too_long: 'お知らせは 120 文字以内で入力してください。',
    err_invalid_mute_command: '権限操作の形式が正しくありません。',
    err_loopback_only: 'ローカルループバックからのデモ要求のみ許可されています。',
    err_origin_denied: 'デモページからのアクセスのみ許可されています。',
    err_shutting_down: 'デモサービスは終了処理中です。',
    err_too_busy: 'デモへのリクエストが集中しています。しばらくしてから再試行してください。',
    err_state_get_only: '状態の取得には GET を使用してください。',
    err_not_found: 'デモ API が見つかりません。',
    err_post_only: 'この操作には POST を使用してください。',
    err_invite_invalid: '視聴者招待が無効です。',
    err_invalid_retry_phase: '再試行フェーズが無効です。',
    err_product_unavailable: 'デモサービスが WuKongIM の応答を確認できませんでした。WuKongIM を確認して再試行してください。',
  },
  ko: {
    notif_room_state_updated: '진행자가 라이브 룸 상태를 업데이트했습니다',
    viewer_numbered: '시청자 {index}',
    err_room_closed: '이 데모는 종료되었습니다. 새 라이브 룸을 만들어 주세요.',
    err_room_busy: '룸 작업 요청이 많습니다. 잠시 후 다시 시도해 주세요.',
    err_room_limit: '동시에 최대 8개의 데모만 실행할 수 있습니다. 기존 룸을 종료한 뒤 다시 시도해 주세요.',
    err_viewer_limit: '이 데모 룸에는 최대 16명의 시청자만 참여할 수 있습니다.',
    err_idempotency_conflict: '동일한 작업 ID로 작업 내용을 변경할 수 없습니다.',
    err_operation_pending: '이전 권한 작업이 확인 대기 중입니다. 먼저 원래 작업을 다시 시도해 주세요.',
    err_viewer_missing: '해당 시청자는 이미 이 데모에서 나갔습니다.',
    err_operation_missing: '이 작업은 더 이상 데모 보관 범위에 없습니다.',
    err_retry_only_current_pending: '현재 확인 대기 중인 원래 작업만 다시 시도할 수 있습니다.',
    err_notification_missing: '이 알림은 보관 범위를 벗어났습니다. 현재 스냅샷을 복구해 주세요.',
    err_viewer_key_invalid: '이 시청자 복구 자격 증명이 만료되었습니다.',
    err_leave_pending_target: '해당 시청자의 권한 작업이 확인 대기 중입니다. 먼저 원래 작업을 재시도하거나 룸을 종료해 주세요.',
    err_invalid_request: '요청 형식이 올바르지 않습니다.',
    err_invalid_room_id: '유효하지 않은 라이브 룸 ID입니다.',
    err_invalid_request_id: '작업 ID는 UUID 형식이어야 합니다.',
    err_session_required: '유효한 데모 세션이 필요합니다.',
    err_room_gone: '이 데모가 종료되었거나 서비스가 재시작되었습니다. 다시 입장해 주세요.',
    err_room_expired: '이 데모가 만료되었습니다. 새 라이브 룸을 만들어 주세요.',
    err_host_only: '이 작업은 현재 데모 룸의 진행자만 수행할 수 있습니다.',
    err_json_required: 'JSON 형식의 요청이 필요합니다.',
    err_body_limit: '요청 본문은 4 KiB를 초과할 수 없습니다.',
    err_body_timeout: '요청 본문을 읽는 중 시간이 초과되었습니다.',
    err_body_incomplete: '요청 본문이 완전히 전달되지 않았습니다.',
    err_invalid_json: '요청 본문은 유효한 JSON이어야 합니다.',
    err_notice_too_long: '공지사항은 최대 120자까지 입력할 수 있습니다.',
    err_invalid_mute_command: '권한 작업 형식이 올바르지 않습니다.',
    err_loopback_only: '로컬 루프백 데모 요청만 허용됩니다.',
    err_origin_denied: '데모 페이지 출처에서만 접근할 수 있습니다.',
    err_shutting_down: '데모 서비스가 종료 중입니다.',
    err_too_busy: '데모 요청이 너무 많습니다. 잠시 후 다시 시도해 주세요.',
    err_state_get_only: '상태 조회는 GET 메서드를 사용해야 합니다.',
    err_not_found: '데모 API 엔드포인트를 찾을 수 없습니다.',
    err_post_only: '이 작업은 POST 메서드를 사용해야 합니다.',
    err_invite_invalid: '유효하지 않은 시청자 초대입니다.',
    err_invalid_retry_phase: '유효하지 않은 재시도 단계입니다.',
    err_product_unavailable: '데모 서비스가 WuKongIM 요청을 확인하지 못했습니다. WuKongIM을 확인한 후 다시 시도해 주세요.',
  },
  es: {
    notif_room_state_updated: 'El anfitrión actualizó el estado de la sala',
    viewer_numbered: 'Espectador {index}',
    err_room_closed: 'Esta demo ha finalizado. Crea una nueva sala en vivo.',
    err_room_busy: 'Hay demasiadas operaciones en curso en la sala. Inténtalo de nuevo en unos momentos.',
    err_room_limit: 'Solo se admiten hasta 8 salas de demo a la vez. Cierra una sala existente e inténtalo de nuevo.',
    err_viewer_limit: 'Esta sala de demo admite hasta 16 espectadores.',
    err_idempotency_conflict: 'El mismo ID de operación no puede cambiar los parámetros de la acción.',
    err_operation_pending: 'Hay una acción de moderación pendiente de confirmación. Reintenta primero la acción original.',
    err_viewer_missing: 'Este espectador ya abandonó la demo.',
    err_operation_missing: 'Esta operación ya no está dentro del historial retenido de la demo.',
    err_retry_only_current_pending: 'Solo se puede reintentar la operación pendiente actual.',
    err_notification_missing: 'Esta notificación ya no se conserva. Restaura la instantánea actual.',
    err_viewer_key_invalid: 'Esta credencial de recuperación del espectador ya no es válida.',
    err_leave_pending_target: 'La moderación de este espectador está pendiente. Reintenta la acción original o finaliza la sala primero.',
    err_invalid_request: 'Formato de solicitud no válido.',
    err_invalid_room_id: 'ID de sala en vivo no válido.',
    err_invalid_request_id: 'El ID de operación debe ser un UUID válido.',
    err_session_required: 'Se requiere una sesión de demo válida.',
    err_room_gone: 'Esta demo ha finalizado o el servicio se reinició. Vuelve a entrar.',
    err_room_expired: 'Esta demo ha expirado. Crea una nueva sala en vivo.',
    err_host_only: 'Esta acción solo está permitida para el anfitrión de esta sala.',
    err_json_required: 'Se requiere una solicitud en formato JSON.',
    err_body_limit: 'El cuerpo de la solicitud no puede superar 4 KiB.',
    err_body_timeout: 'Se agotó el tiempo de espera al leer el cuerpo de la solicitud.',
    err_body_incomplete: 'La solicitud no llegó completa.',
    err_invalid_json: 'El cuerpo de la solicitud debe ser JSON válido.',
    err_notice_too_long: 'El aviso puede tener como máximo 120 caracteres.',
    err_invalid_mute_command: 'Formato de acción de moderación no válido.',
    err_loopback_only: 'Solo se permiten solicitudes locales (loopback) de la demo.',
    err_origin_denied: 'Solo se permite el acceso desde páginas de la demo.',
    err_shutting_down: 'El servicio de demo se está deteniendo.',
    err_too_busy: 'Demasiadas solicitudes de demo. Inténtalo de nuevo en breve.',
    err_state_get_only: 'La lectura del estado requiere el método GET.',
    err_not_found: 'El endpoint de la API de demo no existe.',
    err_post_only: 'Esta acción requiere el método POST.',
    err_invite_invalid: 'Invitación de espectador no válida.',
    err_invalid_retry_phase: 'Fase de reintento no válida.',
    err_product_unavailable: 'El servicio de demo no pudo confirmar la solicitud con WuKongIM. Comprueba WuKongIM e inténtalo de nuevo.',
  },
  'pt-BR': {
    notif_room_state_updated: 'O apresentador atualizou o estado da sala',
    viewer_numbered: 'Espectador {index}',
    err_room_closed: 'Esta demo foi encerrada. Crie uma nova sala ao vivo.',
    err_room_busy: 'Muitas operações em andamento na sala. Tente novamente em instantes.',
    err_room_limit: 'É possível manter até 8 salas de demo ao mesmo tempo. Encerre uma sala existente e tente novamente.',
    err_viewer_limit: 'Esta sala de demo aceita no máximo 16 espectadores.',
    err_idempotency_conflict: 'O mesmo ID de operação não pode ser usado com conteúdo diferente.',
    err_operation_pending: 'Uma ação de moderação anterior aguarda confirmação. Tente novamente a ação original primeiro.',
    err_viewer_missing: 'Este espectador já saiu da demo.',
    err_operation_missing: 'Esta operação não está mais no histórico retido da demo.',
    err_retry_only_current_pending: 'Apenas a operação pendente atual pode ser tentada novamente.',
    err_notification_missing: 'Esta notificação não está mais retida. Restaure o snapshot atual.',
    err_viewer_key_invalid: 'Esta credencial de recuperação do espectador não é mais válida.',
    err_leave_pending_target: 'A moderação deste espectador aguarda confirmação. Tente novamente a ação original ou encerre a sala primeiro.',
    err_invalid_request: 'Formato de requisição inválido.',
    err_invalid_room_id: 'ID de sala ao vivo inválido.',
    err_invalid_request_id: 'O ID da operação deve ser um UUID válido.',
    err_session_required: 'É necessária uma sessão de demo válida.',
    err_room_gone: 'Esta demo foi encerrada ou o serviço foi reiniciado. Entre novamente.',
    err_room_expired: 'Esta demo expirou. Crie uma nova sala ao vivo.',
    err_host_only: 'Esta ação é permitida apenas ao apresentador desta sala.',
    err_json_required: 'É necessária uma requisição JSON.',
    err_body_limit: 'O corpo da requisição não pode exceder 4 KiB.',
    err_body_timeout: 'Tempo esgotado ao ler o corpo da requisição.',
    err_body_incomplete: 'A requisição não foi entregue por completo.',
    err_invalid_json: 'O corpo da requisição deve ser um JSON válido.',
    err_notice_too_long: 'O aviso deve ter no máximo 120 caracteres.',
    err_invalid_mute_command: 'Formato da ação de moderação inválido.',
    err_loopback_only: 'Apenas requisições locais (loopback) da demo são permitidas.',
    err_origin_denied: 'Apenas origens das páginas da demo são permitidas.',
    err_shutting_down: 'O serviço da demo está sendo encerrado.',
    err_too_busy: 'Muitas requisições da demo. Tente novamente em instantes.',
    err_state_get_only: 'A leitura do estado exige o método GET.',
    err_not_found: 'Endpoint da API da demo não encontrado.',
    err_post_only: 'Esta ação exige o método POST.',
    err_invite_invalid: 'Convite de espectador inválido.',
    err_invalid_retry_phase: 'Fase de nova tentativa inválida.',
    err_product_unavailable: 'O serviço da demo não conseguiu confirmar a requisição no WuKongIM. Verifique o WuKongIM e tente novamente.',
  },
  ru: {
    notif_room_state_updated: 'Ведущий обновил состояние эфира',
    viewer_numbered: 'Зритель {index}',
    err_room_closed: 'Это демо завершено. Создайте новую комнату эфира.',
    err_room_busy: 'В комнате слишком много операций. Повторите попытку позже.',
    err_room_limit: 'Одновременно доступно не более 8 демо-комнат. Завершите существующую комнату и повторите попытку.',
    err_viewer_limit: 'В одной демо-комнате может быть не более 16 зрителей.',
    err_idempotency_conflict: 'Нельзя изменять параметры операции с тем же идентификатором.',
    err_operation_pending: 'Предыдущее действие модерации ожидает подтверждения. Сначала повторите исходное действие.',
    err_viewer_missing: 'Этот зритель уже покинул демо.',
    err_operation_missing: 'Эта операция больше не хранится в буфере демо.',
    err_retry_only_current_pending: 'Повторить можно только текущую неподтверждённую операцию.',
    err_notification_missing: 'Это уведомление больше не хранится. Восстановите текущий снимок.',
    err_viewer_key_invalid: 'Учётные данные восстановления этого зрителя больше недействительны.',
    err_leave_pending_target: 'Для этого зрителя ожидается подтверждение прав. Сначала повторите исходное действие или завершите эфир.',
    err_invalid_request: 'Неверный формат запроса.',
    err_invalid_room_id: 'Неверный идентификатор комнаты эфира.',
    err_invalid_request_id: 'Идентификатор операции должен быть корректным UUID.',
    err_session_required: 'Требуется действующая демо-сессия.',
    err_room_gone: 'Это демо завершено или сервис перезапущен. Войдите снова.',
    err_room_expired: 'Срок действия этого демо истёк. Создайте новую комнату.',
    err_host_only: 'Это действие доступно только ведущему текущей комнаты.',
    err_json_required: 'Требуется запрос в формате JSON.',
    err_body_limit: 'Размер тела запроса не может превышать 4 KiB.',
    err_body_timeout: 'Истекло время ожидания чтения тела запроса.',
    err_body_incomplete: 'Запрос доставлен не полностью.',
    err_invalid_json: 'Тело запроса должно содержать корректный JSON.',
    err_notice_too_long: 'Объявление не должно превышать 120 символов.',
    err_invalid_mute_command: 'Неверный формат команды модерации.',
    err_loopback_only: 'Разрешены только локальные (loopback) демо-запросы.',
    err_origin_denied: 'Доступ разрешён только со страниц демо.',
    err_shutting_down: 'Демо-сервис завершает работу.',
    err_too_busy: 'Слишком много запросов к демо. Повторите попытку позже.',
    err_state_get_only: 'Для чтения состояния требуется метод GET.',
    err_not_found: 'Эндпоинт API демо не найден.',
    err_post_only: 'Для этого действия требуется метод POST.',
    err_invite_invalid: 'Недействительное приглашение зрителя.',
    err_invalid_retry_phase: 'Неверный этап повтора.',
    err_product_unavailable: 'Демо-сервис не смог подтвердить запрос к WuKongIM. Проверьте WuKongIM и повторите попытку.',
  },
};

export function t(lang, key, params) {
  const table = MESSAGES[lang] || MESSAGES.en;
  const template = table[key] || MESSAGES.en[key] || key;
  if (!params) return template;
  return template.replace(/\{(\w+)\}/g, (match, name) =>
    Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match,
  );
}

export function viewerName(index, lang) {
  const names = VIEWER_PRESETS[lang] || VIEWER_PRESETS.en;
  if (index === 1) return names[0];
  if (index === 2) return names[1];
  return t(lang, 'viewer_numbered', { index });
}
