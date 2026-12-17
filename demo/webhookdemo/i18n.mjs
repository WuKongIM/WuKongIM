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

export function explicitLocale(req, body, url) {
  const fromHeader = normalizeLocale(req?.headers?.['x-wk-demo-lang']);
  if (fromHeader) return fromHeader;
  const fromQuery = normalizeLocale(queryLang(req, url));
  if (fromQuery) return fromQuery;
  const fromBody = normalizeLocale(body && typeof body === 'object' ? body.lang : null);
  if (fromBody) return fromBody;
  return null;
}

export function resolveLocale(req, body, url) {
  return (
    explicitLocale(req, body, url) ||
    parseAcceptLanguage(req?.headers?.['accept-language']) ||
    'en'
  );
}

export const DEFAULT_RULES_BY_LOCALE = {
  en: {
    redactWords: ['password', 'wx_secret', 'bank card'],
    rejectWords: ['fake orders', 'gambling link', 'off-platform transfer'],
  },
  'zh-CN': {
    redactWords: ['密码', 'wx_secret', '银行卡'],
    rejectWords: ['免费刷单', '赌博链接', '私下转账'],
  },
  'zh-TW': {
    redactWords: ['密碼', 'wx_secret', '銀行卡'],
    rejectWords: ['免費刷單', '賭博連結', '私下轉帳'],
  },
  ja: {
    redactWords: ['パスワード', 'wx_secret', '口座番号'],
    rejectWords: ['サクラ依頼', '賭博リンク', '個人送金'],
  },
  ko: {
    redactWords: ['비밀번호', 'wx_secret', '계좌번호'],
    rejectWords: ['허위 주문', '도박 링크', '개인 송금'],
  },
  es: {
    redactWords: ['contraseña', 'wx_secret', 'tarjeta bancaria'],
    rejectWords: ['pedidos falsos', 'enlace de apuestas', 'transferencia privada'],
  },
  'pt-BR': {
    redactWords: ['senha', 'wx_secret', 'cartão bancário'],
    rejectWords: ['pedidos falsos', 'link de apostas', 'transferência privada'],
  },
  ru: {
    redactWords: ['пароль', 'wx_secret', 'банковская карта'],
    rejectWords: ['накрутка заказов', 'ссылка на казино', 'перевод напрямую'],
  },
};

function collectAllDefaultWords(field) {
  const seen = new Set();
  const out = [];
  for (const locale of DEMO_LOCALES) {
    for (const w of DEFAULT_RULES_BY_LOCALE[locale][field]) {
      const key = w.toLowerCase();
      if (seen.has(key)) continue;
      seen.add(key);
      out.push(w);
    }
  }
  return out;
}

export const ALL_DEFAULT_REDACT_WORDS = collectAllDefaultWords('redactWords');
export const ALL_DEFAULT_REJECT_WORDS = collectAllDefaultWords('rejectWords');

export function defaultRulesForLocale(locale) {
  const lang = normalizeLocale(locale) || 'en';
  const entry = DEFAULT_RULES_BY_LOCALE[lang] || DEFAULT_RULES_BY_LOCALE.en;
  return {
    redactWords: [...entry.redactWords],
    rejectWords: [...entry.rejectWords],
  };
}

export const MESSAGES = {
  en: {
    aliceLabel: 'Sender Alice',
    bobLabel: 'Receiver Bob',
    errRouteMissing: 'WuKongIM /route did not return an available ws_addr or wss_addr.',
    errSessionNotFound: 'Demo session not found or expired. Please restart.',
    errUnauthorized: 'Session token is invalid or missing.',
    errRejectCodeRange: 'Custom reject code (rejectCode) must be an integer between 128 and 255.',
    errSimulateDelayRange: 'simulateDelayMs must be between 0 and 800.',
    errTooManyRequests: 'Too many requests in progress. Please try again shortly.',
    errInvalidJson: 'Invalid JSON request body.',
    errContentTypeJson: 'Content-Type must be application/json.',
    errBodyTooLarge: 'Request payload is too large.',
    errMethodNotAllowed: 'HTTP method not allowed.',
    errNotFound: 'Requested endpoint not found.',
    errShuttingDown: 'Demo service is shutting down.',
    errHostNotAllowed: 'Only loopback host access is allowed.',
    errOriginNotAllowed: 'Request origin is not allowed.',
    errCrossSiteBlocked: 'Cross-site request blocked.',
    errInvalidUrl: 'Invalid request URL.',
    errInternal: 'Internal demo server error.',
    redactPhoneTag: 'phone masking',
    redactKeywordTag: 'keyword "{word}"',
    listSeparator: ', ',
    summaryReject: 'Matched prohibited keyword "{word}"; blocked synchronously with reason_code={code}',
    summaryRewrite: 'Rewrite triggered ({reasons}): "{original}" → "{rewritten}"',
    summaryAllow: 'Moderation passed: "{text}"',
    summaryNotify: 'Persisted & committed seq={seq} · {fromUid}: "{text}"',
    summaryOfflineQueued: 'Offline target [{uids}] → idempotently queued in Outbox & dispatched mock push: "{text}"',
    summaryOfflineDeduped: 'Duplicate offline callback deduplicated by idempotency key ({uids})',
    summarySessionOnline: '{uid} online (device={deviceId}, total={total})',
    summarySessionOffline: '{uid} offline (close_reason={reason}, total={total})',
  },
  'zh-CN': {
    aliceLabel: '发件人 Alice',
    bobLabel: '收件人 Bob',
    errRouteMissing: 'WuKongIM /route 未返回可用的 ws_addr 或 wss_addr',
    errSessionNotFound: '演示会话不存在或已过期，请点击重新开始。',
    errUnauthorized: '会话凭证无效或缺失。',
    errRejectCodeRange: '业务拒绝码 rejectCode 必须在 128 到 255 之间',
    errSimulateDelayRange: 'simulateDelayMs 必须在 0 到 800 之间',
    errTooManyRequests: '请求过于频繁，请稍后再试。',
    errInvalidJson: '请求体 JSON 格式无效。',
    errContentTypeJson: 'Content-Type 必须为 application/json。',
    errBodyTooLarge: '请求体大小超出限制。',
    errMethodNotAllowed: '不支持该 HTTP 请求方法。',
    errNotFound: '请求的接口不存在。',
    errShuttingDown: '演示服务正在关闭。',
    errHostNotAllowed: '仅允许本机回环地址访问。',
    errOriginNotAllowed: '不允许该来源发起请求。',
    errCrossSiteBlocked: '已拦截跨站请求。',
    errInvalidUrl: '请求 URL 格式无效。',
    errInternal: '演示服务内部错误。',
    redactPhoneTag: '手机号脱敏',
    redactKeywordTag: '关键词「{word}」',
    listSeparator: '、',
    summaryReject: '命中违禁词「{word}」，同步拦截并返回 reason_code={code}',
    summaryRewrite: '触发改写（{reasons}）：「{original}」→「{rewritten}」',
    summaryAllow: '审核放行：「{text}」',
    summaryNotify: '已持久提交 seq={seq} · {fromUid}：「{text}」',
    summaryOfflineQueued: '离线候选 [{uids}] → 幂等写入 Outbox 并派发模拟推送：「{text}」',
    summaryOfflineDeduped: '重复离线回调已按幂等键去重 ({uids})',
    summarySessionOnline: '{uid} 上线 (device={deviceId}, total={total})',
    summarySessionOffline: '{uid} 下线 (close_reason={reason}, total={total})',
  },
  'zh-TW': {
    aliceLabel: '寄件人 Alice',
    bobLabel: '收件人 Bob',
    errRouteMissing: 'WuKongIM /route 未回傳可用的 ws_addr 或 wss_addr',
    errSessionNotFound: '展示工作階段不存在或已過期，請點擊重新開始。',
    errUnauthorized: '工作階段憑證無效或遺失。',
    errRejectCodeRange: '自訂拒絕碼 rejectCode 必須介於 128 與 255 之間',
    errSimulateDelayRange: 'simulateDelayMs 必須介於 0 與 800 之間',
    errTooManyRequests: '請求過於頻繁，請稍後再試。',
    errInvalidJson: '請求內容 JSON 格式無效。',
    errContentTypeJson: 'Content-Type 必須為 application/json。',
    errBodyTooLarge: '請求內容大小超出限制。',
    errMethodNotAllowed: '不支援此 HTTP 請求方法。',
    errNotFound: '找不到請求的介面。',
    errShuttingDown: '展示伺服器正在關閉。',
    errHostNotAllowed: '僅允許本機迴路位址存取。',
    errOriginNotAllowed: '不允許此來源發起請求。',
    errCrossSiteBlocked: '已封鎖跨站請求。',
    errInvalidUrl: '請求 URL 格式無效。',
    errInternal: '展示伺服器內部錯誤。',
    redactPhoneTag: '手機號碼遮罩',
    redactKeywordTag: '關鍵字「{word}」',
    listSeparator: '、',
    summaryReject: '命中違禁詞「{word}」，同步攔截並回傳 reason_code={code}',
    summaryRewrite: '觸發改寫（{reasons}）：「{original}」→「{rewritten}」',
    summaryAllow: '審核放行：「{text}」',
    summaryNotify: '已持久寫入 seq={seq} · {fromUid}：「{text}」',
    summaryOfflineQueued: '離線目標 [{uids}] → 冪等寫入 Outbox 並派發模擬推播：「{text}」',
    summaryOfflineDeduped: '重複離線回呼已依冪等鍵去重 ({uids})',
    summarySessionOnline: '{uid} 上線 (device={deviceId}, total={total})',
    summarySessionOffline: '{uid} 離線 (close_reason={reason}, total={total})',
  },
  ja: {
    aliceLabel: '送信者 Alice',
    bobLabel: '受信者 Bob',
    errRouteMissing: 'WuKongIM /route から利用可能な ws_addr または wss_addr が返されませんでした。',
    errSessionNotFound: 'デモセッションが見つからないか期限切れです。やり直してください。',
    errUnauthorized: 'セッショントークンが無効または不足しています。',
    errRejectCodeRange: '業務拒否コード (rejectCode) は 128〜255 の整数で指定してください。',
    errSimulateDelayRange: 'simulateDelayMs は 0〜800 の範囲で指定してください。',
    errTooManyRequests: 'リクエストが集中しています。しばらくしてから再試行してください。',
    errInvalidJson: 'リクエスト本文の JSON 形式が不正です。',
    errContentTypeJson: 'Content-Type は application/json である必要があります。',
    errBodyTooLarge: 'リクエスト本文のサイズが上限を超えています。',
    errMethodNotAllowed: 'この HTTP メソッドは許可されていません。',
    errNotFound: '指定されたエンドポイントが見つかりません。',
    errShuttingDown: 'デモサーバーを停止しています。',
    errHostNotAllowed: 'ループバックアドレスからのアクセスのみ許可されています。',
    errOriginNotAllowed: 'このオリジンからのリクエストは許可されていません。',
    errCrossSiteBlocked: 'クロスサイトリクエストがブロックされました。',
    errInvalidUrl: 'リクエスト URL が不正です。',
    errInternal: 'デモバックエンドで内部エラーが発生しました。',
    redactPhoneTag: '電話番号マスキング',
    redactKeywordTag: 'キーワード「{word}」',
    listSeparator: '・',
    summaryReject: '禁止語「{word}」に一致したため同期ブロックしました (reason_code={code})',
    summaryRewrite: '自動マスキング適用（{reasons}）：「{original}」→「{rewritten}」',
    summaryAllow: '審査通過：「{text}」',
    summaryNotify: '永続化完了 seq={seq} · {fromUid}：「{text}」',
    summaryOfflineQueued: 'オフライン対象 [{uids}] → Outbox へ冪等登録し模擬プッシュ送信：「{text}」',
    summaryOfflineDeduped: '重複したオフライン通知を冪等キーで重複排除しました ({uids})',
    summarySessionOnline: '{uid} オンライン (device={deviceId}, total={total})',
    summarySessionOffline: '{uid} オフライン (close_reason={reason}, total={total})',
  },
  ko: {
    aliceLabel: '발신자 Alice',
    bobLabel: '수신자 Bob',
    errRouteMissing: 'WuKongIM /route에서 사용 가능한 ws_addr 또는 wss_addr를 반환하지 않았습니다.',
    errSessionNotFound: '데모 세션을 찾을 수 없거나 만료되었습니다. 다시 시작해 주세요.',
    errUnauthorized: '세션 토큰이 유효하지 않거나 누락되었습니다.',
    errRejectCodeRange: '사용자 지정 거부 코드(rejectCode)는 128~255 사이의 정수여야 합니다.',
    errSimulateDelayRange: 'simulateDelayMs는 0에서 800 사이여야 합니다.',
    errTooManyRequests: '요청이 너무 많습니다. 잠시 후 다시 시도해 주세요.',
    errInvalidJson: '요청 본문의 JSON 형식이 잘못되었습니다.',
    errContentTypeJson: 'Content-Type은 application/json이어야 합니다.',
    errBodyTooLarge: '요청 본문 크기가 허용 한도를 초과했습니다.',
    errMethodNotAllowed: '허용되지 않는 HTTP 메서드입니다.',
    errNotFound: '요청한 엔드포인트를 찾을 수 없습니다.',
    errShuttingDown: '데모 서비스가 종료 중입니다.',
    errHostNotAllowed: '로컬 루프백 호스트 접근만 허용됩니다.',
    errOriginNotAllowed: '허용되지 않은 Origin의 요청입니다.',
    errCrossSiteBlocked: '교차 사이트 요청이 차단되었습니다.',
    errInvalidUrl: '요청 URL이 올바르지 않습니다.',
    errInternal: '데모 백엔드 내부 오류가 발생했습니다.',
    redactPhoneTag: '전화번호 마스킹',
    redactKeywordTag: '키워드 "{word}"',
    listSeparator: ', ',
    summaryReject: '금지어 "{word}" 감지 · 동기 차단됨 (reason_code={code})',
    summaryRewrite: '자동 마스킹 적용({reasons}): "{original}" → "{rewritten}"',
    summaryAllow: '검수 통과: "{text}"',
    summaryNotify: '영구 저장 완료 seq={seq} · {fromUid}: "{text}"',
    summaryOfflineQueued: '오프라인 대상 [{uids}] → Outbox 멱등 저장 및 모의 푸시 발송: "{text}"',
    summaryOfflineDeduped: '중복 오프라인 콜백을 멱등 키로 중복 제거함 ({uids})',
    summarySessionOnline: '{uid} 온라인 (device={deviceId}, total={total})',
    summarySessionOffline: '{uid} 오프라인 (close_reason={reason}, total={total})',
  },
  es: {
    aliceLabel: 'Remitente Alice',
    bobLabel: 'Destinatario Bob',
    errRouteMissing: 'WuKongIM /route no devolvió ninguna dirección ws_addr o wss_addr disponible.',
    errSessionNotFound: 'La sesión de demo no existe o ha expirado. Reinicia la demo.',
    errUnauthorized: 'El token de sesión no es válido o falta.',
    errRejectCodeRange: 'El código de rechazo (rejectCode) debe ser un entero entre 128 y 255.',
    errSimulateDelayRange: 'simulateDelayMs debe estar entre 0 y 800.',
    errTooManyRequests: 'Demasiadas solicitudes en curso. Inténtalo de nuevo en un momento.',
    errInvalidJson: 'Cuerpo JSON no válido.',
    errContentTypeJson: 'Content-Type debe ser application/json.',
    errBodyTooLarge: 'El tamaño de la solicitud supera el límite.',
    errMethodNotAllowed: 'Método HTTP no permitido.',
    errNotFound: 'No se encontró el endpoint solicitado.',
    errShuttingDown: 'El servicio de demo se está deteniendo.',
    errHostNotAllowed: 'Solo se permite el acceso desde host loopback.',
    errOriginNotAllowed: 'Origen de solicitud no permitido.',
    errCrossSiteBlocked: 'Solicitud cross-site bloqueada.',
    errInvalidUrl: 'URL de solicitud no válida.',
    errInternal: 'Error interno del servidor de demo.',
    redactPhoneTag: 'enmascarado de teléfono',
    redactKeywordTag: 'palabra clave "{word}"',
    listSeparator: ', ',
    summaryReject: 'Palabra prohibida "{word}" detectada; bloqueado síncronamente con reason_code={code}',
    summaryRewrite: 'Reescritura aplicada ({reasons}): "{original}" → "{rewritten}"',
    summaryAllow: 'Moderación aprobada: "{text}"',
    summaryNotify: 'Guardado seq={seq} · {fromUid}: "{text}"',
    summaryOfflineQueued: 'Destinos offline [{uids}] → encolado en Outbox con idempotencia y push simulado enviado: "{text}"',
    summaryOfflineDeduped: 'Callback offline duplicado omitido por clave de idempotencia ({uids})',
    summarySessionOnline: '{uid} en línea (device={deviceId}, total={total})',
    summarySessionOffline: '{uid} desconectado (close_reason={reason}, total={total})',
  },
  'pt-BR': {
    aliceLabel: 'Remetente Alice',
    bobLabel: 'Destinatário Bob',
    errRouteMissing: 'WuKongIM /route não retornou um ws_addr ou wss_addr disponível.',
    errSessionNotFound: 'Sessão de demonstração não encontrada ou expirada. Reinicie a demo.',
    errUnauthorized: 'Token de sessão inválido ou ausente.',
    errRejectCodeRange: 'O código de rejeição (rejectCode) deve ser um inteiro entre 128 e 255.',
    errSimulateDelayRange: 'simulateDelayMs deve estar entre 0 e 800.',
    errTooManyRequests: 'Muitas requisições em andamento. Tente novamente em instantes.',
    errInvalidJson: 'Corpo JSON inválido.',
    errContentTypeJson: 'Content-Type deve ser application/json.',
    errBodyTooLarge: 'Tamanho da requisição excede o limite.',
    errMethodNotAllowed: 'Método HTTP não permitido.',
    errNotFound: 'Endpoint solicitado não encontrado.',
    errShuttingDown: 'Serviço de demonstração está sendo encerrado.',
    errHostNotAllowed: 'Apenas acesso via loopback local é permitido.',
    errOriginNotAllowed: 'Origem da requisição não permitida.',
    errCrossSiteBlocked: 'Requisição cross-site bloqueada.',
    errInvalidUrl: 'URL da requisição inválida.',
    errInternal: 'Erro interno no servidor da demo.',
    redactPhoneTag: 'mascaramento de telefone',
    redactKeywordTag: 'palavra-chave "{word}"',
    listSeparator: ', ',
    summaryReject: 'Palavra proibida "{word}" detectada; bloqueado de forma síncrona com reason_code={code}',
    summaryRewrite: 'Reescrita aplicada ({reasons}): "{original}" → "{rewritten}"',
    summaryAllow: 'Aprovado na moderação: "{text}"',
    summaryNotify: 'Persistido seq={seq} · {fromUid}: "{text}"',
    summaryOfflineQueued: 'Destinatários offline [{uids}] → gravado no Outbox com idempotência e push simulado enviado: "{text}"',
    summaryOfflineDeduped: 'Callback offline duplicado ignorado pela chave de idempotência ({uids})',
    summarySessionOnline: '{uid} online (device={deviceId}, total={total})',
    summarySessionOffline: '{uid} offline (close_reason={reason}, total={total})',
  },
  ru: {
    aliceLabel: 'Отправитель Alice',
    bobLabel: 'Получатель Bob',
    errRouteMissing: 'WuKongIM /route не вернул доступный адрес ws_addr или wss_addr.',
    errSessionNotFound: 'Демо-сессия не найдена или истекла. Начните заново.',
    errUnauthorized: 'Токен сессии отсутствует или недействителен.',
    errRejectCodeRange: 'Код отклонения (rejectCode) должен быть целым числом от 128 до 255.',
    errSimulateDelayRange: 'Параметр simulateDelayMs должен быть от 0 до 800.',
    errTooManyRequests: 'Слишком много запросов. Повторите попытку чуть позже.',
    errInvalidJson: 'Некорректный JSON в теле запроса.',
    errContentTypeJson: 'Заголовок Content-Type должен быть application/json.',
    errBodyTooLarge: 'Размер тела запроса превышает лимит.',
    errMethodNotAllowed: 'HTTP-метод не поддерживается.',
    errNotFound: 'Запрошенный ресурс не найден.',
    errShuttingDown: 'Демо-сервер завершает работу.',
    errHostNotAllowed: 'Доступ разрешён только с локального адреса (loopback).',
    errOriginNotAllowed: 'Источник запроса (Origin) не разрешён.',
    errCrossSiteBlocked: 'Межсайтовый запрос заблокирован.',
    errInvalidUrl: 'Некорректный URL запроса.',
    errInternal: 'Внутренняя ошибка демо-сервера.',
    redactPhoneTag: 'маскировка телефона',
    redactKeywordTag: 'слово «{word}»',
    listSeparator: ', ',
    summaryReject: 'Обнаружено запрещённое слово «{word}»; синхронная блокировка с reason_code={code}',
    summaryRewrite: 'Выполнена замена ({reasons}): «{original}» → «{rewritten}»',
    summaryAllow: 'Модерация пройдена: «{text}»',
    summaryNotify: 'Сохранено seq={seq} · {fromUid}: «{text}»',
    summaryOfflineQueued: 'Офлайн-получатели [{uids}] → идемпотентно добавлено в Outbox и отправлен тест-пуш: «{text}»',
    summaryOfflineDeduped: 'Повторный офлайн-колбэк отфильтрован по ключу идемпотентности ({uids})',
    summarySessionOnline: '{uid} в сети (device={deviceId}, total={total})',
    summarySessionOffline: '{uid} не в сети (close_reason={reason}, total={total})',
  },
};

export function t(locale, key, params) {
  const lang = normalizeLocale(locale) || 'en';
  const table = MESSAGES[lang] || MESSAGES.en;
  const template = table[key] ?? MESSAGES.en[key] ?? String(key);
  if (!params) return template;
  return template.replace(/\{(\w+)\}/g, (match, name) => (
    Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match
  ));
}
