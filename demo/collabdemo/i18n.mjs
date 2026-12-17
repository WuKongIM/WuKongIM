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
    actor_alice_label: 'Alice (Product Lead)',
    actor_bob_label: 'Bob (Engineer)',
    default_event_card_content: '[Release Approval Card] v3.4 canary launch sign-off (click reactions or approval buttons below to sync live)',
    err_route_missing_ws: 'WuKongIM /route did not return ws_addr',
    err_session_not_found: 'Session not found or expired',
    err_unauthorized: 'Unauthorized session token',
    err_invalid_message_id: 'A valid messageId is required',
    err_empty_edit_content: 'Edited content cannot be empty',
    err_version_conflict: 'Version conflict (409 version_conflict): this message has already been updated to a newer version; optimistic lock blocked the overwrite!',
    err_missing_client_msg_no: 'clientMsgNo is required',
    err_invalid_root_message_id: 'A valid rootMessageId is required',
    err_empty_thread_reply: 'Thread reply cannot be empty',
    err_invalid_thread_channel_id: 'Invalid threadChannelId',
    err_request_too_large: 'Request body is too large',
    err_invalid_json: 'Invalid JSON request body',
    err_cross_origin_forbidden: 'Cross-origin request forbidden',
    err_not_found: 'Resource not found',
    err_method_not_allowed: 'Method not allowed',
  },
  'zh-CN': {
    actor_alice_label: 'Alice（产品负责人）',
    actor_bob_label: 'Bob（研发同学）',
    default_event_card_content: '【发布审批卡】v3.4 灰度上线确认（点击下方表情或审批按钮实时同步）',
    err_route_missing_ws: 'WuKongIM /route 未返回 ws_addr',
    err_session_not_found: '会话不存在或已过期',
    err_unauthorized: '会话鉴权失败',
    err_invalid_message_id: '需要有效的 messageId',
    err_empty_edit_content: '修改内容不能为空',
    err_version_conflict: '版本冲突（409 version_conflict）：该消息已被其他人修改到更新版本，内核乐观锁已阻止覆盖！',
    err_missing_client_msg_no: '需要 clientMsgNo',
    err_invalid_root_message_id: '需要有效的 rootMessageId',
    err_empty_thread_reply: '话题回复不能为空',
    err_invalid_thread_channel_id: '无效的 threadChannelId',
    err_request_too_large: '请求体过大',
    err_invalid_json: '无效的 JSON 请求体',
    err_cross_origin_forbidden: '禁止跨源请求',
    err_not_found: '接口不存在',
    err_method_not_allowed: '不支持的请求方法',
  },
  'zh-TW': {
    actor_alice_label: 'Alice（產品負責人）',
    actor_bob_label: 'Bob（研發工程師）',
    default_event_card_content: '【發布簽核卡】v3.4 灰階上線確認（點擊下方表情符號或簽核按鈕即時同步）',
    err_route_missing_ws: 'WuKongIM /route 未回傳 ws_addr',
    err_session_not_found: '工作階段不存在或已過期',
    err_unauthorized: '工作階段驗證失敗',
    err_invalid_message_id: '需要有效的 messageId',
    err_empty_edit_content: '修改內容不可為空',
    err_version_conflict: '版本衝突（409 version_conflict）：此訊息已被其他人更新至較新版本，核心樂觀鎖已阻擋覆寫！',
    err_missing_client_msg_no: '需要 clientMsgNo',
    err_invalid_root_message_id: '需要有效的 rootMessageId',
    err_empty_thread_reply: '討論串回覆不可為空',
    err_invalid_thread_channel_id: '無效的 threadChannelId',
    err_request_too_large: '請求內容過大',
    err_invalid_json: '無效的 JSON 請求內容',
    err_cross_origin_forbidden: '禁止跨來源請求',
    err_not_found: '找不到對應路徑',
    err_method_not_allowed: '不支援的請求方法',
  },
  ja: {
    actor_alice_label: 'Alice（PM）',
    actor_bob_label: 'Bob（エンジニア）',
    default_event_card_content: '【リリース承認カード】v3.4 カナリア公開の確認（下のリアクションまたは承認ボタンでリアルタイム同期）',
    err_route_missing_ws: 'WuKongIM /route が ws_addr を返しませんでした',
    err_session_not_found: 'セッションが見つからないか期限切れです',
    err_unauthorized: 'セッショントークンの認証に失敗しました',
    err_invalid_message_id: '有効な messageId が必要です',
    err_empty_edit_content: '編集内容は空にできません',
    err_version_conflict: 'バージョン競合（409 version_conflict）：このメッセージはすでに新しいバージョンに更新されており、楽観ロックが上書きをブロックしました。',
    err_missing_client_msg_no: 'clientMsgNo が必要です',
    err_invalid_root_message_id: '有効な rootMessageId が必要です',
    err_empty_thread_reply: 'スレッド返信は空にできません',
    err_invalid_thread_channel_id: '無効な threadChannelId です',
    err_request_too_large: 'リクエストボディが大きすぎます',
    err_invalid_json: '無効な JSON リクエストです',
    err_cross_origin_forbidden: 'クロスオリジンリクエストは禁止されています',
    err_not_found: 'リソースが見つかりません',
    err_method_not_allowed: '許可されていないメソッドです',
  },
  ko: {
    actor_alice_label: 'Alice (제품 리드)',
    actor_bob_label: 'Bob (개발자)',
    default_event_card_content: '[배포 승인 카드] v3.4 카나리 배포 확인 (아래 리액션 또는 승인 버튼으로 실시간 동기화)',
    err_route_missing_ws: 'WuKongIM /route가 ws_addr를 반환하지 않았습니다',
    err_session_not_found: '세션을 찾을 수 없거나 만료되었습니다',
    err_unauthorized: '세션 토큰 인증에 실패했습니다',
    err_invalid_message_id: '유효한 messageId가 필요합니다',
    err_empty_edit_content: '수정 내용은 비어 있을 수 없습니다',
    err_version_conflict: '버전 충돌(409 version_conflict): 이 메시지는 이미 최신 버전으로 수정되어 낙관적 잠금이 덮어쓰기를 차단했습니다!',
    err_missing_client_msg_no: 'clientMsgNo가 필요합니다',
    err_invalid_root_message_id: '유효한 rootMessageId가 필요합니다',
    err_empty_thread_reply: '스레드 답글은 비어 있을 수 없습니다',
    err_invalid_thread_channel_id: '유효하지 않은 threadChannelId입니다',
    err_request_too_large: '요청 본문이 너무 큽니다',
    err_invalid_json: '유효하지 않은 JSON 요청 본문입니다',
    err_cross_origin_forbidden: '교차 출처 요청이 차단되었습니다',
    err_not_found: '요청한 리소스를 찾을 수 없습니다',
    err_method_not_allowed: '허용되지 않은 요청 메서드입니다',
  },
  es: {
    actor_alice_label: 'Alice (Producto)',
    actor_bob_label: 'Bob (Ingeniería)',
    default_event_card_content: '[Tarjeta de aprobación] Despliegue canary v3.4 (usa las reacciones o botones de aprobación para sincronizar en vivo)',
    err_route_missing_ws: 'WuKongIM /route no devolvió ws_addr',
    err_session_not_found: 'Sesión no encontrada o expirada',
    err_unauthorized: 'Token de sesión no autorizado',
    err_invalid_message_id: 'Se requiere un messageId válido',
    err_empty_edit_content: 'El contenido editado no puede estar vacío',
    err_version_conflict: 'Conflicto de versión (409 version_conflict): otro usuario ya actualizó este mensaje; el bloqueo optimista impidió sobrescribirlo.',
    err_missing_client_msg_no: 'Se requiere clientMsgNo',
    err_invalid_root_message_id: 'Se requiere un rootMessageId válido',
    err_empty_thread_reply: 'La respuesta del hilo no puede estar vacía',
    err_invalid_thread_channel_id: 'threadChannelId no válido',
    err_request_too_large: 'El cuerpo de la solicitud es demasiado grande',
    err_invalid_json: 'Cuerpo JSON no válido',
    err_cross_origin_forbidden: 'Solicitud de origen cruzado prohibida',
    err_not_found: 'Recurso no encontrado',
    err_method_not_allowed: 'Método no permitido',
  },
  'pt-BR': {
    actor_alice_label: 'Alice (Produto)',
    actor_bob_label: 'Bob (Engenharia)',
    default_event_card_content: '[Cartão de aprovação] Liberação canário v3.4 (clique nas reações ou no botão de aprovação para sincronizar em tempo real)',
    err_route_missing_ws: 'WuKongIM /route não retornou ws_addr',
    err_session_not_found: 'Sessão não encontrada ou expirada',
    err_unauthorized: 'Token de sessão não autorizado',
    err_invalid_message_id: 'É necessário um messageId válido',
    err_empty_edit_content: 'O conteúdo editado não pode estar vazio',
    err_version_conflict: 'Conflito de versão (409 version_conflict): esta mensagem já foi atualizada para uma versão mais recente; o bloqueio otimista impediu a sobrescrita!',
    err_missing_client_msg_no: 'clientMsgNo é obrigatório',
    err_invalid_root_message_id: 'É necessário um rootMessageId válido',
    err_empty_thread_reply: 'A resposta do tópico não pode estar vazia',
    err_invalid_thread_channel_id: 'threadChannelId inválido',
    err_request_too_large: 'Corpo da requisição muito grande',
    err_invalid_json: 'Corpo JSON inválido',
    err_cross_origin_forbidden: 'Requisição cross-origin proibida',
    err_not_found: 'Recurso não encontrado',
    err_method_not_allowed: 'Método não permitido',
  },
  ru: {
    actor_alice_label: 'Alice (Продукт)',
    actor_bob_label: 'Bob (Разработка)',
    default_event_card_content: '[Карточка согласования] Канареечный релиз v3.4 (нажмите реакцию или подтверждение ниже для мгновенной синхронизации)',
    err_route_missing_ws: 'WuKongIM /route не вернул ws_addr',
    err_session_not_found: 'Сессия не найдена или истекла',
    err_unauthorized: 'Недействительный токен сессии',
    err_invalid_message_id: 'Требуется корректный messageId',
    err_empty_edit_content: 'Текст правки не может быть пустым',
    err_version_conflict: 'Конфликт версий (409 version_conflict): сообщение уже обновлено до новой версии, оптимистичная блокировка предотвратила перезапись!',
    err_missing_client_msg_no: 'Требуется clientMsgNo',
    err_invalid_root_message_id: 'Требуется корректный rootMessageId',
    err_empty_thread_reply: 'Ответ в треде не может быть пустым',
    err_invalid_thread_channel_id: 'Некорректный threadChannelId',
    err_request_too_large: 'Слишком большой размер запроса',
    err_invalid_json: 'Некорректный JSON в теле запроса',
    err_cross_origin_forbidden: 'Кросс-доменный запрос запрещён',
    err_not_found: 'Ресурс не найден',
    err_method_not_allowed: 'Метод не поддерживается',
  },
};

export function t(locale, key, params = undefined) {
  const norm = normalizeLocale(locale) || 'en';
  const table = MESSAGES[norm] || MESSAGES.en;
  let str = table[key] ?? MESSAGES.en[key] ?? String(key);
  if (params) {
    str = str.replace(/\{(\w+)\}/g, (match, name) =>
      Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match,
    );
  }
  return str;
}
