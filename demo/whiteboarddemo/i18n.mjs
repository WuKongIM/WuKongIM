// Self-contained 8-language i18n catalog for Realtime Collaborative Whiteboard Demo backend.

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
    aliceLabel: 'Designer Alice',
    bobLabel: 'Teammate Bob',
    errRouteMissingWsAddr: 'WuKongIM /route did not return ws_addr',
    errSessionNotFound: 'Demo session not found or expired. Click "New Board" to restart.',
    errUnauthorized: 'Invalid session credentials',
    errPayloadMustBeObject: 'payload must be a JSON object',
    errOriginNotAllowed: 'Origin not allowed',
    errRequestTooLarge: 'Request payload is too large',
    errInvalidJson: 'Invalid JSON request body',
    errNotFound: 'API endpoint not found',
    errInternal: 'Internal server error',
  },
  'zh-CN': {
    aliceLabel: '设计师 Alice',
    bobLabel: '同事 Bob',
    errRouteMissingWsAddr: 'WuKongIM /route 未返回 ws_addr',
    errSessionNotFound: '演示会话不存在或已过期，请点击「新建画板」重新开始',
    errUnauthorized: '会话凭据无效',
    errPayloadMustBeObject: 'payload 必须为对象',
    errOriginNotAllowed: '不允许的跨域请求来源',
    errRequestTooLarge: '请求体过大',
    errInvalidJson: '请求体不是有效的 JSON',
    errNotFound: '接口不存在',
    errInternal: '服务器内部错误',
  },
  'zh-TW': {
    aliceLabel: '設計師 Alice',
    bobLabel: '夥伴 Bob',
    errRouteMissingWsAddr: 'WuKongIM /route 未回傳 ws_addr',
    errSessionNotFound: '展示工作階段不存在或已過期，請點擊「新建畫板」重新開始',
    errUnauthorized: '工作階段憑證無效',
    errPayloadMustBeObject: 'payload 必須為物件',
    errOriginNotAllowed: '不允許的跨來源請求',
    errRequestTooLarge: '請求內容過大',
    errInvalidJson: '請求內容不是有效的 JSON',
    errNotFound: '找不到 API 端點',
    errInternal: '伺服器內部錯誤',
  },
  ja: {
    aliceLabel: 'デザイナー Alice',
    bobLabel: '同僚 Bob',
    errRouteMissingWsAddr: 'WuKongIM /route が ws_addr を返しませんでした',
    errSessionNotFound: 'デモセッションが見つからないか期限切れです。「新しいボード」をクリックして再開してください。',
    errUnauthorized: 'セッション認証情報が無効です',
    errPayloadMustBeObject: 'payload はオブジェクトである必要があります',
    errOriginNotAllowed: '許可されていないオリジンです',
    errRequestTooLarge: 'リクエスト本文が大きすぎます',
    errInvalidJson: 'JSON 形式が正しくありません',
    errNotFound: 'API エンドポイントが見つかりません',
    errInternal: 'サーバー内部エラーが発生しました',
  },
  ko: {
    aliceLabel: '디자이너 Alice',
    bobLabel: '동료 Bob',
    errRouteMissingWsAddr: 'WuKongIM /route에서 ws_addr를 반환하지 않았습니다',
    errSessionNotFound: '데모 세션이 없거나 만료되었습니다. "새 보드"를 클릭해 다시 시작하세요.',
    errUnauthorized: '유효하지 않은 세션 자격 증명입니다',
    errPayloadMustBeObject: 'payload는 객체여야 합니다',
    errOriginNotAllowed: '허용되지 않은 출처(Origin)입니다',
    errRequestTooLarge: '요청 본문이 너무 큽니다',
    errInvalidJson: '유효하지 않은 JSON 요청 본문입니다',
    errNotFound: 'API 엔드포인트를 찾을 수 없습니다',
    errInternal: '내부 서버 오류가 발생했습니다',
  },
  es: {
    aliceLabel: 'Diseñadora Alice',
    bobLabel: 'Colega Bob',
    errRouteMissingWsAddr: 'WuKongIM /route no devolvió ws_addr',
    errSessionNotFound: 'La sesión de demostración no existe o expiró. Haz clic en «Nuevo tablero» para reiniciar.',
    errUnauthorized: 'Credenciales de sesión no válidas',
    errPayloadMustBeObject: 'payload debe ser un objeto JSON',
    errOriginNotAllowed: 'Origen no permitido',
    errRequestTooLarge: 'El cuerpo de la solicitud es demasiado grande',
    errInvalidJson: 'Cuerpo JSON no válido',
    errNotFound: 'Endpoint de API no encontrado',
    errInternal: 'Error interno del servidor',
  },
  'pt-BR': {
    aliceLabel: 'Designer Alice',
    bobLabel: 'Colega Bob',
    errRouteMissingWsAddr: 'WuKongIM /route não retornou ws_addr',
    errSessionNotFound: 'Sessão de demonstração não encontrada ou expirada. Clique em "Novo quadro" para reiniciar.',
    errUnauthorized: 'Credenciais de sessão inválidas',
    errPayloadMustBeObject: 'payload deve ser um objeto JSON',
    errOriginNotAllowed: 'Origem não permitida',
    errRequestTooLarge: 'O corpo da requisição é grande demais',
    errInvalidJson: 'Corpo JSON inválido',
    errNotFound: 'Endpoint de API não encontrado',
    errInternal: 'Erro interno do servidor',
  },
  ru: {
    aliceLabel: 'Дизайнер Alice',
    bobLabel: 'Коллега Bob',
    errRouteMissingWsAddr: 'WuKongIM /route не вернул ws_addr',
    errSessionNotFound: 'Демо-сессия не найдена или истекла. Нажмите «Новая доска», чтобы начать заново.',
    errUnauthorized: 'Недействительные учётные данные сессии',
    errPayloadMustBeObject: 'payload должен быть JSON-объектом',
    errOriginNotAllowed: 'Источник (Origin) не разрешён',
    errRequestTooLarge: 'Слишком большой размер тела запроса',
    errInvalidJson: 'Некорректный JSON в теле запроса',
    errNotFound: 'Конечная точка API не найдена',
    errInternal: 'Внутренняя ошибка сервера',
  },
};

export function t(lang, key, params) {
  const locale = normalizeLocale(lang) || 'en';
  const table = MESSAGES[locale] || MESSAGES.en;
  const template = table[key] ?? MESSAGES.en[key] ?? String(key);
  if (!params) return template;
  return template.replace(/\{(\w+)\}/g, (match, name) => (
    Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match
  ));
}
