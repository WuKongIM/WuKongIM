// Self-contained 8-language i18n catalog for SyncOnce CMD & Silent Push Demo backend.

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
    userLabel: 'User App',
    friendLabel: 'Friend Alex',
    defaultCmdTitle: 'Business CMD',
    defaultTransientText: 'Flash sale activity pulse (online only)',
    defaultChatText: 'Want to grab lunch together?',
    errRouteMissingWsAddr: 'WuKongIM /route did not return ws_addr',
    errSessionNotFound: 'Demo session not found or expired',
    errUnauthorized: 'Unauthorized session token',
    errInvalidLastMessageSeq: 'lastMessageSeq must be a positive integer',
    errCrossOriginForbidden: 'Cross-origin request is forbidden',
    errNotFound: 'Endpoint not found',
    errMethodNotAllowed: 'HTTP method not allowed',
    errRequestTooLarge: 'Request payload is too large',
    errInvalidJson: 'Invalid JSON request body',
    errUpstreamHttp: 'WuKongIM {path} HTTP {status}: {detail}',
  },
  'zh-CN': {
    userLabel: '用户 App',
    friendLabel: '好友小王',
    defaultCmdTitle: '业务指令',
    defaultTransientText: '限时秒杀热度脉冲（仅在线可见）',
    defaultChatText: '午饭一起去吃牛肉面吗？',
    errRouteMissingWsAddr: 'WuKongIM /route 未返回 ws_addr',
    errSessionNotFound: '演示会话不存在或已过期',
    errUnauthorized: '会话鉴权失败',
    errInvalidLastMessageSeq: 'lastMessageSeq 必须为正整数',
    errCrossOriginForbidden: '禁止跨源请求',
    errNotFound: '接口不存在',
    errMethodNotAllowed: '不支持的请求方法',
    errRequestTooLarge: '请求体过大',
    errInvalidJson: '无效的 JSON 请求体',
    errUpstreamHttp: 'WuKongIM {path} HTTP {status}: {detail}',
  },
  'zh-TW': {
    userLabel: '使用者 App',
    friendLabel: '好友小王',
    defaultCmdTitle: '業務指令',
    defaultTransientText: '限時搶購熱度脈衝（僅線上可見）',
    defaultChatText: '午餐一起去吃牛肉麵嗎？',
    errRouteMissingWsAddr: 'WuKongIM /route 未回傳 ws_addr',
    errSessionNotFound: '示範工作階段不存在或已過期',
    errUnauthorized: '工作階段驗證失敗',
    errInvalidLastMessageSeq: 'lastMessageSeq 必須為正整數',
    errCrossOriginForbidden: '禁止跨來源請求',
    errNotFound: '找不到請求的端點',
    errMethodNotAllowed: '不支援的 HTTP 請求方法',
    errRequestTooLarge: '請求內容過大',
    errInvalidJson: '無效的 JSON 請求內容',
    errUpstreamHttp: 'WuKongIM {path} HTTP {status}: {detail}',
  },
  ja: {
    userLabel: 'ユーザーアプリ',
    friendLabel: '友人タロウ',
    defaultCmdTitle: '業務コマンド',
    defaultTransientText: 'タイムセール熱度パルス（オンライン限定）',
    defaultChatText: 'お昼一緒に食べに行きませんか？',
    errRouteMissingWsAddr: 'WuKongIM /route から ws_addr が返されませんでした',
    errSessionNotFound: 'デモセッションが見つからないか期限切れです',
    errUnauthorized: 'セッショントークンの認証に失敗しました',
    errInvalidLastMessageSeq: 'lastMessageSeq は正の整数である必要があります',
    errCrossOriginForbidden: 'クロスオリジンリクエストは禁止されています',
    errNotFound: 'エンドポイントが見つかりません',
    errMethodNotAllowed: '許可されていない HTTP メソッドです',
    errRequestTooLarge: 'リクエストサイズが大きすぎます',
    errInvalidJson: '無効な JSON リクエストボディです',
    errUpstreamHttp: 'WuKongIM {path} HTTP {status}: {detail}',
  },
  ko: {
    userLabel: '사용자 앱',
    friendLabel: '친구 민수',
    defaultCmdTitle: '비즈니스 명령',
    defaultTransientText: '타임세일 실시간 펄스 (온라인 전용)',
    defaultChatText: '오늘 점심 같이 먹을래요?',
    errRouteMissingWsAddr: 'WuKongIM /route에서 ws_addr를 반환하지 않았습니다',
    errSessionNotFound: '데모 세션을 찾을 수 없거나 만료되었습니다',
    errUnauthorized: '세션 인증 토큰이 유효하지 않습니다',
    errInvalidLastMessageSeq: 'lastMessageSeq는 양의 정수여야 합니다',
    errCrossOriginForbidden: '교차 출처 요청이 금지되었습니다',
    errNotFound: '요청한 엔드포인트를 찾을 수 없습니다',
    errMethodNotAllowed: '허용되지 않은 HTTP 메서드입니다',
    errRequestTooLarge: '요청 본문이 너무 큽니다',
    errInvalidJson: '유효하지 않은 JSON 요청 본문입니다',
    errUpstreamHttp: 'WuKongIM {path} HTTP {status}: {detail}',
  },
  es: {
    userLabel: 'App de usuario',
    friendLabel: 'Amigo Alex',
    defaultCmdTitle: 'CMD de negocio',
    defaultTransientText: 'Pulso de venta flash (solo en línea)',
    defaultChatText: '¿Almorzamos juntos hoy?',
    errRouteMissingWsAddr: 'WuKongIM /route no devolvió ws_addr',
    errSessionNotFound: 'Sesión demo no encontrada o expirada',
    errUnauthorized: 'Token de sesión no autorizado',
    errInvalidLastMessageSeq: 'lastMessageSeq debe ser un entero positivo',
    errCrossOriginForbidden: 'Solicitud de origen cruzado prohibida',
    errNotFound: 'Ruta no encontrada',
    errMethodNotAllowed: 'Método HTTP no permitido',
    errRequestTooLarge: 'El cuerpo de la solicitud es demasiado grande',
    errInvalidJson: 'Cuerpo JSON inválido',
    errUpstreamHttp: 'WuKongIM {path} HTTP {status}: {detail}',
  },
  'pt-BR': {
    userLabel: 'App do usuário',
    friendLabel: 'Amigo Alex',
    defaultCmdTitle: 'CMD de negócio',
    defaultTransientText: 'Pulso de oferta relâmpago (apenas online)',
    defaultChatText: 'Vamos almoçar juntos hoje?',
    errRouteMissingWsAddr: 'WuKongIM /route não retornou ws_addr',
    errSessionNotFound: 'Sessão de demonstração não encontrada ou expirada',
    errUnauthorized: 'Token de sessão não autorizado',
    errInvalidLastMessageSeq: 'lastMessageSeq deve ser um número inteiro positivo',
    errCrossOriginForbidden: 'Solicitação cross-origin proibida',
    errNotFound: 'Endpoint não encontrado',
    errMethodNotAllowed: 'Método HTTP não permitido',
    errRequestTooLarge: 'Corpo da requisição muito grande',
    errInvalidJson: 'Corpo JSON inválido',
    errUpstreamHttp: 'WuKongIM {path} HTTP {status}: {detail}',
  },
  ru: {
    userLabel: 'Приложение',
    friendLabel: 'Друг Алекс',
    defaultCmdTitle: 'Бизнес-команда',
    defaultTransientText: 'Импульс распродажи (только онлайн)',
    defaultChatText: 'Пойдём сегодня вместе на обед?',
    errRouteMissingWsAddr: 'WuKongIM /route не вернул ws_addr',
    errSessionNotFound: 'Демо-сессия не найдена или истекла',
    errUnauthorized: 'Неверный токен сессии',
    errInvalidLastMessageSeq: 'lastMessageSeq должен быть положительным целым числом',
    errCrossOriginForbidden: 'Кросс-доменный запрос запрещён',
    errNotFound: 'Конечная точка не найдена',
    errMethodNotAllowed: 'HTTP-метод не поддерживается',
    errRequestTooLarge: 'Слишком большой размер запроса',
    errInvalidJson: 'Некорректное JSON-тело запроса',
    errUpstreamHttp: 'WuKongIM {path} HTTP {status}: {detail}',
  },
};

export function formatTemplate(template, params) {
  if (!params) return template;
  return template.replace(/\{(\w+)\}/g, (match, key) =>
    Object.prototype.hasOwnProperty.call(params, key) ? String(params[key]) : match,
  );
}

export function t(locale, key, params) {
  const norm = normalizeLocale(locale) || 'en';
  const table = MESSAGES[norm] || MESSAGES.en;
  const raw = table[key] ?? MESSAGES.en[key] ?? String(key);
  return formatTemplate(raw, params);
}
