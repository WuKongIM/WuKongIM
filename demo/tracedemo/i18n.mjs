// Self-contained 8-language i18n catalog for Message Trace X-Ray & Diagnostics Demo backend.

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
    aliceLabel: 'Sender Alice',
    bobLabel: 'Receiver Bob',
    defaultSampleMessage: 'Hello WuKongIM X-Ray',
    defaultBurstPrefix: 'Batch Group-Commit trace message',
    errRouteMissingWsAddr: 'WuKongIM /route did not return ws_addr',
    errDebugApiDisabled: 'WuKongIM observability.debug_api_enable is not enabled',
    errClusterUnavailable: 'Cluster debug snapshot is unavailable',
    errTopUnavailable: 'Engine telemetry snapshot is unavailable',
    errTraceQueryFailed: 'Failed to query trace diagnostics',
    errSessionNotFound: 'Demo session not found or expired. Click "New Session" to restart.',
    errInvalidToken: 'Invalid session token',
    errLookupForeignClientMsgNo: 'Reverse lookup is restricted to client_msg_no sent in the current demo session',
    errLookupForeignChannelKey: 'Reverse lookup is restricted to the current demo session channel_key',
    errLookupMissingSelector: 'Please provide client_msg_no or (channel_key + message_seq)',
    errOriginNotAllowed: 'Request origin is not allowed',
    errRequestTooLarge: 'Request body is too large',
    errInvalidJson: 'Invalid JSON body',
    errNotFound: 'Endpoint not found',
    errInternal: 'Internal server error',
  },
  'zh-CN': {
    aliceLabel: '发送方 Alice',
    bobLabel: '接收方 Bob',
    defaultSampleMessage: 'Hello WuKongIM X 光追踪测试',
    defaultBurstPrefix: '批量 Group-Commit 压测消息',
    errRouteMissingWsAddr: 'WuKongIM /route 未返回 ws_addr',
    errDebugApiDisabled: 'WuKongIM 未开启 observability.debug_api_enable',
    errClusterUnavailable: '集群调试快照不可用',
    errTopUnavailable: '引擎遥测快照不可用',
    errTraceQueryFailed: '查询链路诊断数据失败',
    errSessionNotFound: '演示会话不存在或已过期，请点击「新建会话」重新开始',
    errInvalidToken: '会话凭据无效',
    errLookupForeignClientMsgNo: '仅支持反查当前演示会话发出的 client_msg_no',
    errLookupForeignChannelKey: '仅支持反查当前演示会话的 channel_key',
    errLookupMissingSelector: '请提供 client_msg_no 或 (channel_key + message_seq)',
    errOriginNotAllowed: '不允许的请求来源',
    errRequestTooLarge: '请求体过大',
    errInvalidJson: '无效的 JSON 请求体',
    errNotFound: '接口不存在',
    errInternal: '服务器内部错误',
  },
  'zh-TW': {
    aliceLabel: '傳送方 Alice',
    bobLabel: '接收方 Bob',
    defaultSampleMessage: 'Hello WuKongIM X 光追蹤測試',
    defaultBurstPrefix: '批次 Group-Commit 壓測訊息',
    errRouteMissingWsAddr: 'WuKongIM /route 未回傳 ws_addr',
    errDebugApiDisabled: 'WuKongIM 未啟用 observability.debug_api_enable',
    errClusterUnavailable: '叢集除錯快照無法使用',
    errTopUnavailable: '引擎遙測快照無法使用',
    errTraceQueryFailed: '查詢鏈路診斷資料失敗',
    errSessionNotFound: '示範工作階段不存在或已過期，請點擊「新建工作階段」重新開始',
    errInvalidToken: '工作階段憑證無效',
    errLookupForeignClientMsgNo: '僅支援反查目前示範工作階段發出的 client_msg_no',
    errLookupForeignChannelKey: '僅支援反查目前示範工作階段的 channel_key',
    errLookupMissingSelector: '請提供 client_msg_no 或 (channel_key + message_seq)',
    errOriginNotAllowed: '不允許的請求來源',
    errRequestTooLarge: '請求內容過大',
    errInvalidJson: '無效的 JSON 請求內容',
    errNotFound: '介面不存在',
    errInternal: '伺服器內部錯誤',
  },
  ja: {
    aliceLabel: '送信者 Alice',
    bobLabel: '受信者 Bob',
    defaultSampleMessage: 'Hello WuKongIM X-Ray テスト',
    defaultBurstPrefix: 'バッチ Group-Commit トレースメッセージ',
    errRouteMissingWsAddr: 'WuKongIM /route から ws_addr が返されませんでした',
    errDebugApiDisabled: 'WuKongIM で observability.debug_api_enable が有効になっていません',
    errClusterUnavailable: 'クラスターのデバッグスナップショットを取得できません',
    errTopUnavailable: 'エンジンテレメトリスナップショットを取得できません',
    errTraceQueryFailed: 'トレース診断データの照会に失敗しました',
    errSessionNotFound: 'デモセッションが存在しないか期限切れです。「新規セッション」をクリックして再開してください。',
    errInvalidToken: 'セッショントークンが無効です',
    errLookupForeignClientMsgNo: '現在のデモセッションで送信した client_msg_no のみ逆引きできます',
    errLookupForeignChannelKey: '現在のデモセッションの channel_key のみ逆引きできます',
    errLookupMissingSelector: 'client_msg_no または (channel_key + message_seq) を指定してください',
    errOriginNotAllowed: '許可されていないリクエスト元です',
    errRequestTooLarge: 'リクエストボディが大きすぎます',
    errInvalidJson: '無効な JSON ボディです',
    errNotFound: 'エンドポイントが見つかりません',
    errInternal: 'サーバー内部エラー',
  },
  ko: {
    aliceLabel: '발신자 Alice',
    bobLabel: '수신자 Bob',
    defaultSampleMessage: 'Hello WuKongIM X-Ray 테스트',
    defaultBurstPrefix: '배치 Group-Commit 추적 메시지',
    errRouteMissingWsAddr: 'WuKongIM /route에서 ws_addr를 반환하지 않았습니다',
    errDebugApiDisabled: 'WuKongIM에서 observability.debug_api_enable이 활성화되지 않았습니다',
    errClusterUnavailable: '클러스터 디버그 스냅샷을 사용할 수 없습니다',
    errTopUnavailable: '엔진 텔레메트리 스냅샷을 사용할 수 없습니다',
    errTraceQueryFailed: '추적 진단 데이터를 조회하지 못했습니다',
    errSessionNotFound: '데모 세션이 없거나 만료되었습니다. "새 세션"을 클릭해 다시 시작하세요.',
    errInvalidToken: '세션 토큰이 유효하지 않습니다',
    errLookupForeignClientMsgNo: '현재 데모 세션에서 전송한 client_msg_no만 역조회할 수 있습니다',
    errLookupForeignChannelKey: '현재 데모 세션의 channel_key만 역조회할 수 있습니다',
    errLookupMissingSelector: 'client_msg_no 또는 (channel_key + message_seq)를 제공해 주세요',
    errOriginNotAllowed: '허용되지 않은 요청 출처입니다',
    errRequestTooLarge: '요청 본문이 너무 큽니다',
    errInvalidJson: '유효하지 않은 JSON 본문입니다',
    errNotFound: '엔드포인트를 찾을 수 없습니다',
    errInternal: '서버 내부 오류',
  },
  es: {
    aliceLabel: 'Emisor Alice',
    bobLabel: 'Receptor Bob',
    defaultSampleMessage: 'Hola WuKongIM X-Ray',
    defaultBurstPrefix: 'Mensaje de traza Group-Commit en lote',
    errRouteMissingWsAddr: 'WuKongIM /route no devolvió ws_addr',
    errDebugApiDisabled: 'observability.debug_api_enable no está habilitado en WuKongIM',
    errClusterUnavailable: 'La instantánea de depuración del clúster no está disponible',
    errTopUnavailable: 'La instantánea de telemetría del motor no está disponible',
    errTraceQueryFailed: 'Error al consultar los diagnósticos de traza',
    errSessionNotFound: 'La sesión de demostración no existe o expiró. Haz clic en "Nueva sesión" para reiniciar.',
    errInvalidToken: 'Token de sesión no válido',
    errLookupForeignClientMsgNo: 'La búsqueda inversa solo permite consultar client_msg_no enviados en esta sesión',
    errLookupForeignChannelKey: 'La búsqueda inversa solo permite consultar el channel_key de esta sesión',
    errLookupMissingSelector: 'Proporciona client_msg_no o (channel_key + message_seq)',
    errOriginNotAllowed: 'Origen de solicitud no permitido',
    errRequestTooLarge: 'El cuerpo de la solicitud es demasiado grande',
    errInvalidJson: 'Cuerpo JSON no válido',
    errNotFound: 'Endpoint no encontrado',
    errInternal: 'Error interno del servidor',
  },
  'pt-BR': {
    aliceLabel: 'Remetente Alice',
    bobLabel: 'Destinatário Bob',
    defaultSampleMessage: 'Olá WuKongIM X-Ray',
    defaultBurstPrefix: 'Mensagem de rastreio Group-Commit em lote',
    errRouteMissingWsAddr: 'WuKongIM /route não retornou ws_addr',
    errDebugApiDisabled: 'observability.debug_api_enable não está ativado no WuKongIM',
    errClusterUnavailable: 'Snapshot de depuração do cluster indisponível',
    errTopUnavailable: 'Snapshot de telemetria do motor indisponível',
    errTraceQueryFailed: 'Falha ao consultar diagnósticos de rastreio',
    errSessionNotFound: 'Sessão de demonstração não encontrada ou expirada. Clique em "Nova sessão" para reiniciar.',
    errInvalidToken: 'Token de sessão inválido',
    errLookupForeignClientMsgNo: 'A busca reversa permite consultar apenas client_msg_no enviados nesta sessão',
    errLookupForeignChannelKey: 'A busca reversa permite consultar apenas o channel_key desta sessão',
    errLookupMissingSelector: 'Informe client_msg_no ou (channel_key + message_seq)',
    errOriginNotAllowed: 'Origem da solicitação não permitida',
    errRequestTooLarge: 'O corpo da solicitação é muito grande',
    errInvalidJson: 'Corpo JSON inválido',
    errNotFound: 'Endpoint não encontrado',
    errInternal: 'Erro interno do servidor',
  },
  ru: {
    aliceLabel: 'Отправитель Alice',
    bobLabel: 'Получатель Bob',
    defaultSampleMessage: 'Привет, WuKongIM X-Ray',
    defaultBurstPrefix: 'Пакетное сообщение Group-Commit',
    errRouteMissingWsAddr: 'WuKongIM /route не вернул ws_addr',
    errDebugApiDisabled: 'В WuKongIM не включён observability.debug_api_enable',
    errClusterUnavailable: 'Отладочный снимок кластера недоступен',
    errTopUnavailable: 'Снимок телеметрии движка недоступен',
    errTraceQueryFailed: 'Не удалось запросить диагностику трассировки',
    errSessionNotFound: 'Демо-сессия не найдена или истекла. Нажмите «Новая сессия» для перезапуска.',
    errInvalidToken: 'Недействительный токен сессии',
    errLookupForeignClientMsgNo: 'Обратный поиск разрешён только для client_msg_no текущей демо-сессии',
    errLookupForeignChannelKey: 'Обратный поиск разрешён только для channel_key текущей демо-сессии',
    errLookupMissingSelector: 'Укажите client_msg_no или (channel_key + message_seq)',
    errOriginNotAllowed: 'Неразрешённый источник запроса',
    errRequestTooLarge: 'Тело запроса слишком велико',
    errInvalidJson: 'Некорректный JSON в теле запроса',
    errNotFound: 'Маршрут не найден',
    errInternal: 'Внутренняя ошибка сервера',
  },
};

export function t(locale, key, params) {
  const normalized = normalizeLocale(locale) || 'en';
  const table = MESSAGES[normalized] || MESSAGES.en;
  const raw = table[key] ?? MESSAGES.en[key] ?? String(key);
  if (!params) return raw;
  return raw.replace(/\{(\w+)\}/g, (match, name) =>
    Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match,
  );
}
