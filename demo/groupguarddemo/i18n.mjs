// Self-contained 8-language i18n catalog for Group Governance & Privacy Floor Demo backend.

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
  const value = Array.isArray(raw) ? raw[0] : raw;
  if (typeof value !== 'string') return null;
  const cleaned = value.trim().toLowerCase().replace(/_/g, '-');
  if (!cleaned || !VALID_TAG_RE.test(cleaned)) return null;
  const parts = cleaned.split('-');
  const primary = parts[0];
  if (primary === 'en') return 'en';
  if (primary === 'zh') {
    if (
      parts.includes('hant')
      || parts.includes('tw')
      || parts.includes('hk')
      || parts.includes('mo')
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
  const value = Array.isArray(header) ? header.join(',') : header;
  if (typeof value !== 'string' || !value.trim()) return null;
  const entries = value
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
    explicitLocale(req, urlOrBody, maybeBody)
    || parseAcceptLanguage(req?.headers?.['accept-language'])
    || 'en'
  );
}

export const MESSAGES = {
  en: {
    actor_alice: 'Alice (Owner)',
    actor_bob: 'Bob (Member)',
    actor_charlie: 'Charlie (Newcomer)',

    sample_secret_1: '[Pre-Join Secret #1] Q3 core architecture and compensation review plan',
    sample_secret_2: '[Pre-Join Secret #2] Copy that—let us finalize the budget before new members join',
    sample_welcome_charlie: 'Welcome to the group, Charlie! (Charlie can see this post-join message)',

    audit_member_added: 'Added {actor} to the group (JoinSeq visibility floor active)',
    audit_member_removed: 'Removed {actor} from the group',
    audit_announcement_on: 'Enabled announcement mode (allowlist: {actor})',
    audit_announcement_off: 'Disabled announcement mode (allowlist cleared)',
    audit_send_ban_on: 'Enabled channel-wide send ban (send_ban=1)',
    audit_send_ban_off: 'Lifted channel-wide send ban (send_ban=0)',
    audit_blacklist_added: 'Added {actor} to the group denylist',
    audit_blacklist_removed: 'Removed {actor} from the group denylist',
    audit_history_cleared: 'Advanced DeletedToSeq history floor for {actor}',
    audit_channel_state_updated: 'Updated channel state (ban={ban}, disband={disband})',

    err_route_missing_ws: 'WuKongIM /route did not return ws_addr',
    err_upstream_http: 'WuKongIM {path} HTTP {status}: {detail}',
    err_session_not_found: 'Session not found or expired',
    err_unauthorized: 'Unauthorized session token',
    err_no_permission: 'Permission denied',
    err_invalid_member_action: 'action must be "add" or "remove"',
    err_invalid_send_ban: 'sendBan must be 0 or 1',
    err_request_too_large: 'Request body is too large',
    err_invalid_json: 'Invalid JSON request body',
    err_cross_origin_forbidden: 'Cross-origin request forbidden',
    err_not_found: 'Resource not found',
    err_method_not_allowed: 'Method not allowed',
    err_invalid_path: 'Invalid request path',
    err_forbidden: 'Forbidden',
    err_internal: 'Internal server error',
  },

  'zh-CN': {
    actor_alice: 'Alice（群主）',
    actor_bob: 'Bob（老成员）',
    actor_charlie: 'Charlie（新成员）',

    sample_secret_1: '【入群前机密 #1】本季度核心架构与薪资评审方案',
    sample_secret_2: '【入群前机密 #2】收到，新人入群前我们先把预算定下来',
    sample_welcome_charlie: '欢迎新同学 Charlie 入群！（这条入群后的消息 Charlie 可以看到）',

    audit_member_added: '已拉取 {actor} 入群（JoinSeq 可见性水位生效）',
    audit_member_removed: '已将 {actor} 移出群聊',
    audit_announcement_on: '已开启公告模式（白名单：{actor}）',
    audit_announcement_off: '已关闭公告模式（白名单已清空）',
    audit_send_ban_on: '已开启全群禁言（send_ban=1）',
    audit_send_ban_off: '已解除全群禁言（send_ban=0）',
    audit_blacklist_added: '已将 {actor} 加入群黑名单',
    audit_blacklist_removed: '已将 {actor} 移出群黑名单',
    audit_history_cleared: '已推进 {actor} 的 DeletedToSeq 清理水位',
    audit_channel_state_updated: '已更新频道状态（ban={ban}, disband={disband}）',

    err_route_missing_ws: 'WuKongIM /route 未返回 ws_addr',
    err_upstream_http: 'WuKongIM {path} HTTP {status}：{detail}',
    err_session_not_found: '会话不存在或已过期',
    err_unauthorized: '会话鉴权失败',
    err_no_permission: '无权限',
    err_invalid_member_action: 'action 必须为 add 或 remove',
    err_invalid_send_ban: 'sendBan 必须为 0 或 1',
    err_request_too_large: '请求体过大',
    err_invalid_json: '无效的 JSON 请求体',
    err_cross_origin_forbidden: '禁止跨源请求',
    err_not_found: '资源不存在',
    err_method_not_allowed: '不支持的请求方法',
    err_invalid_path: '无效的请求路径',
    err_forbidden: '禁止访问',
    err_internal: '服务器内部错误',
  },

  'zh-TW': {
    actor_alice: 'Alice（群主）',
    actor_bob: 'Bob（老成員）',
    actor_charlie: 'Charlie（新成員）',

    sample_secret_1: '【入群前機密 #1】本季核心架構與薪資審查方案',
    sample_secret_2: '【入群前機密 #2】收到，新人入群前我們先把預算定案',
    sample_welcome_charlie: '歡迎新成員 Charlie 加入群組！（這則入群後的訊息 Charlie 看得到）',

    audit_member_added: '已將 {actor} 加入群組（JoinSeq 可見性水位生效）',
    audit_member_removed: '已將 {actor} 移出群組',
    audit_announcement_on: '已開啟公告模式（白名單：{actor}）',
    audit_announcement_off: '已關閉公告模式（已清除白名單）',
    audit_send_ban_on: '已開啟全群禁言（send_ban=1）',
    audit_send_ban_off: '已解除全群禁言（send_ban=0）',
    audit_blacklist_added: '已將 {actor} 加入群組黑名單',
    audit_blacklist_removed: '已將 {actor} 移出群組黑名單',
    audit_history_cleared: '已推進 {actor} 的 DeletedToSeq 清除水位',
    audit_channel_state_updated: '已更新頻道狀態（ban={ban}, disband={disband}）',

    err_route_missing_ws: 'WuKongIM /route 未回傳 ws_addr',
    err_upstream_http: 'WuKongIM {path} HTTP {status}：{detail}',
    err_session_not_found: '工作階段不存在或已過期',
    err_unauthorized: '工作階段驗證失敗',
    err_no_permission: '沒有權限',
    err_invalid_member_action: 'action 必須為 add 或 remove',
    err_invalid_send_ban: 'sendBan 必須為 0 或 1',
    err_request_too_large: '請求內容過大',
    err_invalid_json: '無效的 JSON 請求內容',
    err_cross_origin_forbidden: '禁止跨來源請求',
    err_not_found: '找不到資源',
    err_method_not_allowed: '不支援的請求方法',
    err_invalid_path: '無效的請求路徑',
    err_forbidden: '禁止存取',
    err_internal: '伺服器內部錯誤',
  },

  ja: {
    actor_alice: 'Alice（オーナー）',
    actor_bob: 'Bob（既存メンバー）',
    actor_charlie: 'Charlie（新規メンバー）',

    sample_secret_1: '【参加前機密 #1】今期のコア構成と報酬レビュー計画',
    sample_secret_2: '【参加前機密 #2】了解、新規メンバー参加前に予算を確定しましょう',
    sample_welcome_charlie: 'Charlie さん、ようこそ！（参加後のこのメッセージは Charlie にも表示されます）',

    audit_member_added: '{actor} をグループに追加しました（JoinSeq 可視性境界を有効化）',
    audit_member_removed: '{actor} をグループから削除しました',
    audit_announcement_on: '告知モードを有効化しました（許可リスト：{actor}）',
    audit_announcement_off: '告知モードを解除しました（許可リストをクリア）',
    audit_send_ban_on: '全員ミュートを有効化しました（send_ban=1）',
    audit_send_ban_off: '全員ミュートを解除しました（send_ban=0）',
    audit_blacklist_added: '{actor} をブラックリストに追加しました',
    audit_blacklist_removed: '{actor} をブラックリストから解除しました',
    audit_history_cleared: '{actor} の DeletedToSeq 消去水位を更新しました',
    audit_channel_state_updated: 'チャンネル状態を更新しました（ban={ban}, disband={disband}）',

    err_route_missing_ws: 'WuKongIM /route が ws_addr を返しませんでした',
    err_upstream_http: 'WuKongIM {path} HTTP {status}: {detail}',
    err_session_not_found: 'セッションが見つからないか期限切れです',
    err_unauthorized: 'セッション認証に失敗しました',
    err_no_permission: '権限がありません',
    err_invalid_member_action: 'action は add または remove を指定してください',
    err_invalid_send_ban: 'sendBan は 0 または 1 を指定してください',
    err_request_too_large: 'リクエストサイズが大きすぎます',
    err_invalid_json: '無効な JSON リクエストです',
    err_cross_origin_forbidden: 'クロスオリジンリクエストは禁止されています',
    err_not_found: 'リソースが見つかりません',
    err_method_not_allowed: '許可されていないメソッドです',
    err_invalid_path: '無効なパスです',
    err_forbidden: 'アクセスが拒否されました',
    err_internal: 'サーバー内部エラー',
  },

  ko: {
    actor_alice: 'Alice (방장)',
    actor_bob: 'Bob (기존 멤버)',
    actor_charlie: 'Charlie (신규 멤버)',

    sample_secret_1: '[가입 전 기밀 #1] 이번 분기 핵심 아키텍처 및 보상 검토안',
    sample_secret_2: '[가입 전 기밀 #2] 확인했습니다. 신규 멤버 합류 전에 예산을 확정하죠',
    sample_welcome_charlie: 'Charlie 님 환영합니다! (가입 후 메시지는 Charlie에게 표시됩니다)',

    audit_member_added: '{actor}을(를) 그룹에 추가했습니다 (JoinSeq 가시성 경계 적용)',
    audit_member_removed: '{actor}을(를) 그룹에서 제거했습니다',
    audit_announcement_on: '공지 모드를 켰습니다 (허용 목록: {actor})',
    audit_announcement_off: '공지 모드를 껐습니다 (허용 목록 초기화)',
    audit_send_ban_on: '전체 음소거를 활성화했습니다 (send_ban=1)',
    audit_send_ban_off: '전체 음소거를 해제했습니다 (send_ban=0)',
    audit_blacklist_added: '{actor}을(를) 그룹 차단 목록에 추가했습니다',
    audit_blacklist_removed: '{actor}을(를) 그룹 차단 목록에서 제거했습니다',
    audit_history_cleared: '{actor}의 DeletedToSeq 삭제 경계를 갱신했습니다',
    audit_channel_state_updated: '채널 상태를 업데이트했습니다 (ban={ban}, disband={disband})',

    err_route_missing_ws: 'WuKongIM /route에서 ws_addr를 반환하지 않았습니다',
    err_upstream_http: 'WuKongIM {path} HTTP {status}: {detail}',
    err_session_not_found: '세션을 찾을 수 없거나 만료되었습니다',
    err_unauthorized: '세션 인증에 실패했습니다',
    err_no_permission: '권한이 없습니다',
    err_invalid_member_action: 'action은 add 또는 remove여야 합니다',
    err_invalid_send_ban: 'sendBan은 0 또는 1이어야 합니다',
    err_request_too_large: '요청 본문이 너무 큽니다',
    err_invalid_json: '잘못된 JSON 요청 본문입니다',
    err_cross_origin_forbidden: '교차 출처 요청이 금지되었습니다',
    err_not_found: '리소스를 찾을 수 없습니다',
    err_method_not_allowed: '허용되지 않는 메서드입니다',
    err_invalid_path: '잘못된 요청 경로입니다',
    err_forbidden: '접근이 거부되었습니다',
    err_internal: '서버 내부 오류',
  },

  es: {
    actor_alice: 'Alice (Propietaria)',
    actor_bob: 'Bob (Miembro)',
    actor_charlie: 'Charlie (Nuevo)',

    sample_secret_1: '[Secreto previo #1] Plan de arquitectura central y revisión salarial del trimestre',
    sample_secret_2: '[Secreto previo #2] Recibido, cerremos el presupuesto antes de que entren nuevos miembros',
    sample_welcome_charlie: '¡Bienvenido al grupo, Charlie! (Charlie sí puede ver este mensaje posterior a su ingreso)',

    audit_member_added: 'Se añadió a {actor} al grupo (límite JoinSeq activo)',
    audit_member_removed: 'Se expulsó a {actor} del grupo',
    audit_announcement_on: 'Modo anuncio activado (lista blanca: {actor})',
    audit_announcement_off: 'Modo anuncio desactivado (lista blanca vaciada)',
    audit_send_ban_on: 'Silencio grupal activado (send_ban=1)',
    audit_send_ban_off: 'Silencio grupal desactivado (send_ban=0)',
    audit_blacklist_added: 'Se añadió a {actor} a la lista negra del grupo',
    audit_blacklist_removed: 'Se quitó a {actor} de la lista negra del grupo',
    audit_history_cleared: 'Se avanzó el límite DeletedToSeq para {actor}',
    audit_channel_state_updated: 'Estado del canal actualizado (ban={ban}, disband={disband})',

    err_route_missing_ws: 'WuKongIM /route no devolvió ws_addr',
    err_upstream_http: 'WuKongIM {path} HTTP {status}: {detail}',
    err_session_not_found: 'Sesión no encontrada o expirada',
    err_unauthorized: 'Token de sesión no autorizado',
    err_no_permission: 'Permiso denegado',
    err_invalid_member_action: 'action debe ser "add" o "remove"',
    err_invalid_send_ban: 'sendBan debe ser 0 o 1',
    err_request_too_large: 'El cuerpo de la solicitud es demasiado grande',
    err_invalid_json: 'Cuerpo JSON inválido',
    err_cross_origin_forbidden: 'Solicitud de origen cruzado prohibida',
    err_not_found: 'Recurso no encontrado',
    err_method_not_allowed: 'Método no permitido',
    err_invalid_path: 'Ruta de solicitud inválida',
    err_forbidden: 'Acceso prohibido',
    err_internal: 'Error interno del servidor',
  },

  'pt-BR': {
    actor_alice: 'Alice (Dona)',
    actor_bob: 'Bob (Membro)',
    actor_charlie: 'Charlie (Novo)',

    sample_secret_1: '[Segredo prévio #1] Plano de arquitetura principal e revisão salarial do trimestre',
    sample_secret_2: '[Segredo prévio #2] Combinado, vamos fechar o orçamento antes de novos membros entrarem',
    sample_welcome_charlie: 'Bem-vindo ao grupo, Charlie! (Charlie consegue ver esta mensagem pós-entrada)',

    audit_member_added: '{actor} adicionado ao grupo (limite JoinSeq ativo)',
    audit_member_removed: '{actor} removido do grupo',
    audit_announcement_on: 'Modo aviso ativado (lista branca: {actor})',
    audit_announcement_off: 'Modo aviso desativado (lista branca limpa)',
    audit_send_ban_on: 'Silenciamento do grupo ativado (send_ban=1)',
    audit_send_ban_off: 'Silenciamento do grupo desativado (send_ban=0)',
    audit_blacklist_added: '{actor} adicionado à lista negra do grupo',
    audit_blacklist_removed: '{actor} removido da lista negra do grupo',
    audit_history_cleared: 'Limite DeletedToSeq avançado para {actor}',
    audit_channel_state_updated: 'Estado do canal atualizado (ban={ban}, disband={disband})',

    err_route_missing_ws: 'WuKongIM /route não retornou ws_addr',
    err_upstream_http: 'WuKongIM {path} HTTP {status}: {detail}',
    err_session_not_found: 'Sessão não encontrada ou expirada',
    err_unauthorized: 'Token de sessão não autorizado',
    err_no_permission: 'Permissão negada',
    err_invalid_member_action: 'action deve ser "add" ou "remove"',
    err_invalid_send_ban: 'sendBan deve ser 0 ou 1',
    err_request_too_large: 'Corpo da requisição grande demais',
    err_invalid_json: 'Corpo JSON inválido',
    err_cross_origin_forbidden: 'Requisição cross-origin proibida',
    err_not_found: 'Recurso não encontrado',
    err_method_not_allowed: 'Método não permitido',
    err_invalid_path: 'Caminho de requisição inválido',
    err_forbidden: 'Acesso proibido',
    err_internal: 'Erro interno do servidor',
  },

  ru: {
    actor_alice: 'Alice (Владелец)',
    actor_bob: 'Bob (Участник)',
    actor_charlie: 'Charlie (Новичок)',

    sample_secret_1: '[Секрет до входа #1] План ключевой архитектуры и пересмотра зарплат за квартал',
    sample_secret_2: '[Секрет до входа #2] Принято, утвердим бюджет до добавления новичков',
    sample_welcome_charlie: 'Добро пожаловать в группу, Charlie! (Это сообщение после входа видно Charlie)',

    audit_member_added: '{actor} добавлен(а) в группу (активна граница JoinSeq)',
    audit_member_removed: '{actor} удалён(а) из группы',
    audit_announcement_on: 'Включён режим анонсов (белый список: {actor})',
    audit_announcement_off: 'Режим анонсов выключен (белый список очищен)',
    audit_send_ban_on: 'Включён общий мьют группы (send_ban=1)',
    audit_send_ban_off: 'Общий мьют группы снят (send_ban=0)',
    audit_blacklist_added: '{actor} добавлен(а) в чёрный список группы',
    audit_blacklist_removed: '{actor} удалён(а) из чёрного списка группы',
    audit_history_cleared: 'Граница DeletedToSeq сдвинута для {actor}',
    audit_channel_state_updated: 'Состояние канала обновлено (ban={ban}, disband={disband})',

    err_route_missing_ws: 'WuKongIM /route не вернул ws_addr',
    err_upstream_http: 'WuKongIM {path} HTTP {status}: {detail}',
    err_session_not_found: 'Сессия не найдена или истекла',
    err_unauthorized: 'Недействительный токен сессии',
    err_no_permission: 'Доступ запрещён',
    err_invalid_member_action: 'Параметр action должен быть "add" или "remove"',
    err_invalid_send_ban: 'Параметр sendBan должен быть 0 или 1',
    err_request_too_large: 'Тело запроса слишком велико',
    err_invalid_json: 'Некорректный JSON в теле запроса',
    err_cross_origin_forbidden: 'Кросс-доменный запрос запрещён',
    err_not_found: 'Ресурс не найден',
    err_method_not_allowed: 'Метод не поддерживается',
    err_invalid_path: 'Некорректный путь запроса',
    err_forbidden: 'Доступ запрещён',
    err_internal: 'Внутренняя ошибка сервера',
  },
};

export function t(lang, key, params) {
  const table = MESSAGES[lang] || MESSAGES.en;
  const raw = table[key] ?? MESSAGES.en[key] ?? String(key);
  if (!params) return raw;
  return raw.replace(/\{(\w+)\}/g, (match, name) =>
    Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match,
  );
}
