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

function firstHeaderValue(value) {
  if (Array.isArray(value)) return value[0] || '';
  return typeof value === 'string' ? value : '';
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
  const fromHeader = normalizeLocale(firstHeaderValue(req?.headers?.['x-wk-demo-lang']));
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
    parseAcceptLanguage(firstHeaderValue(req?.headers?.['accept-language'])) ||
    'en'
  );
}

export const MESSAGES = {
  en: {
    devApp1Label: 'Phone A · iPhone',
    devApp1Role: 'APP Master (Master=1) · Single active per platform',
    devApp2Label: 'New Phone B · Pixel',
    devApp2Role: 'APP Master (Master=1) · Signing in kicks Phone A immediately',
    devPc1Label: 'Desktop · MacBook',
    devPc1Role: 'PC Master (Master=1) · Coexists with Phone and Web',
    devWeb1Label: 'Web · Tab 1',
    devWeb1Role: 'WEB Slave (Slave=0) · Coexists across multiple tabs',
    devWeb2Label: 'Web · Tab 2',
    devWeb2Role: 'WEB Slave (Slave=0) · Coexists with Tab 1 without conflict',
    peerLabel: 'Friend Bob',

    kickReasonSession: 'Admin disconnected this session (credentials kept)',
    kickReasonDevice: 'Device credentials revoked remotely',
    kickReasonAll: 'All devices signed out (all credentials cleared)',

    errRouteMissingWs: 'WuKongIM /route did not return a usable ws_addr or wss_addr',
    errReasonCodeRange: 'reasonCode must be an integer between 0 and 255',
    errInvalidSessionId: 'A valid sessionId is required',
    errUnknownDeviceKey: 'Unknown device key',
    errUnsupportedKickMode: 'Unsupported kick mode; expected session, device, or all',
    errInvalidSendBan: 'sendBan must be 0 or 1',
    errSessionNotFound: 'Demo session not found',
    errUnauthorized: 'Unauthorized demo session token',
    errShuttingDown: 'Demo service is shutting down',
    errHostNotAllowed: 'Only loopback hosts are allowed',
    errOriginNotAllowed: 'Request origin is not allowed',
    errCrossSiteBlocked: 'Cross-site requests are blocked',
    errInvalidUrl: 'Invalid request URL',
    errTooManyRequests: 'Too many concurrent requests; please try again shortly',
    errContentTypeJson: 'Content-Type must be application/json',
    errBodyTooLarge: 'Request body is too large',
    errInvalidJson: 'Invalid JSON request body',
    errNotFound: 'Endpoint not found',
    errMethodNotAllowed: 'Method not allowed',
    errInternal: 'Internal server error',
    errUpstreamFailed: '{method} {path} failed: {detail}',
  },
  'zh-CN': {
    devApp1Label: '手机 A · iPhone',
    devApp1Role: 'APP 主设备 (Master=1) · 同类单活互斥',
    devApp2Label: '新手机 B · Pixel',
    devApp2Role: 'APP 主设备 (Master=1) · 登录后立即顶掉手机 A',
    devPc1Label: '桌面端 · MacBook',
    devPc1Role: 'PC 主设备 (Master=1) · 与手机/网页跨平台共存',
    devWeb1Label: '网页端 · 标签 1',
    devWeb1Role: 'WEB 从设备 (Slave=0) · 同类多标签共存',
    devWeb2Label: '网页端 · 标签 2',
    devWeb2Role: 'WEB 从设备 (Slave=0) · 与标签 1 共存不互踢',
    peerLabel: '好友 Bob',

    kickReasonSession: '管理员断开单次会话（凭据保留）',
    kickReasonDevice: '该设备凭据已被远程吊销',
    kickReasonAll: '账号全端强制退出（已清空全部凭据）',

    errRouteMissingWs: 'WuKongIM /route 未返回可用的 ws_addr 或 wss_addr',
    errReasonCodeRange: 'reasonCode 必须在 0 到 255 之间',
    errInvalidSessionId: '需要有效的 sessionId',
    errUnknownDeviceKey: '未知设备 key',
    errUnsupportedKickMode: '不支持的踢下线模式，应为 session | device | all',
    errInvalidSendBan: 'sendBan 必须为 0 或 1',
    errSessionNotFound: '演示会话不存在',
    errUnauthorized: '会话鉴权失败',
    errShuttingDown: '演示服务正在关闭',
    errHostNotAllowed: '仅允许本机回环地址访问',
    errOriginNotAllowed: '不允许的请求来源',
    errCrossSiteBlocked: '已拦截跨站请求',
    errInvalidUrl: '无效的请求地址',
    errTooManyRequests: '并发请求过多，请稍后重试',
    errContentTypeJson: 'Content-Type 必须为 application/json',
    errBodyTooLarge: '请求体过大',
    errInvalidJson: '无效的 JSON 请求体',
    errNotFound: '接口不存在',
    errMethodNotAllowed: '不支持的请求方法',
    errInternal: '服务内部错误',
    errUpstreamFailed: '{method} {path} 请求失败：{detail}',
  },
  'zh-TW': {
    devApp1Label: '手機 A · iPhone',
    devApp1Role: 'APP 主裝置 (Master=1) · 同類單活互斥',
    devApp2Label: '新手機 B · Pixel',
    devApp2Role: 'APP 主裝置 (Master=1) · 登入後立即頂替手機 A',
    devPc1Label: '桌面端 · MacBook',
    devPc1Role: 'PC 主裝置 (Master=1) · 與手機／網頁跨平台共存',
    devWeb1Label: '網頁端 · 分頁 1',
    devWeb1Role: 'WEB 從裝置 (Slave=0) · 同類多分頁共存',
    devWeb2Label: '網頁端 · 分頁 2',
    devWeb2Role: 'WEB 從裝置 (Slave=0) · 與分頁 1 共存不互踢',
    peerLabel: '好友 Bob',

    kickReasonSession: '管理員中斷單次連線階段（憑證保留）',
    kickReasonDevice: '此裝置憑證已被遠端撤銷',
    kickReasonAll: '帳號全端強制登出（已清除全部憑證）',

    errRouteMissingWs: 'WuKongIM /route 未回傳可用的 ws_addr 或 wss_addr',
    errReasonCodeRange: 'reasonCode 必須介於 0 到 255 之間',
    errInvalidSessionId: '需要有效的 sessionId',
    errUnknownDeviceKey: '未知的裝置 key',
    errUnsupportedKickMode: '不支援的踢除模式，應為 session | device | all',
    errInvalidSendBan: 'sendBan 必須為 0 或 1',
    errSessionNotFound: '找不到演示連線階段',
    errUnauthorized: '連線階段驗證失敗',
    errShuttingDown: '演示伺服器正在關閉',
    errHostNotAllowed: '僅允許本機迴路位址存取',
    errOriginNotAllowed: '不允許的請求來源',
    errCrossSiteBlocked: '已封鎖跨站請求',
    errInvalidUrl: '無效的請求網址',
    errTooManyRequests: '並行請求過多，請稍後再試',
    errContentTypeJson: 'Content-Type 必須為 application/json',
    errBodyTooLarge: '請求內容過大',
    errInvalidJson: '無效的 JSON 請求內容',
    errNotFound: '找不到介面',
    errMethodNotAllowed: '不支援的請求方法',
    errInternal: '伺服器內部錯誤',
    errUpstreamFailed: '{method} {path} 請求失敗：{detail}',
  },
  ja: {
    devApp1Label: 'スマホ A · iPhone',
    devApp1Role: 'APP マスター (Master=1) · 同種プラットフォームで単一アクティブ',
    devApp2Label: '新スマホ B · Pixel',
    devApp2Role: 'APP マスター (Master=1) · ログインするとスマホ A を即時切断',
    devPc1Label: 'デスクトップ · MacBook',
    devPc1Role: 'PC マスター (Master=1) · スマホや Web と共存',
    devWeb1Label: 'Web · タブ 1',
    devWeb1Role: 'WEB スレーブ (Slave=0) · 複数タブで同時オンライン',
    devWeb2Label: 'Web · タブ 2',
    devWeb2Role: 'WEB スレーブ (Slave=0) · タブ 1 と競合せず共存',
    peerLabel: '友人 Bob',

    kickReasonSession: '管理者がこのセッションを切断しました（認証情報は保持）',
    kickReasonDevice: 'この端末の認証情報がリモートで取り消されました',
    kickReasonAll: '全端末から強制ログアウトしました（全認証情報を消去）',

    errRouteMissingWs: 'WuKongIM /route から有効な ws_addr または wss_addr が返されませんでした',
    errReasonCodeRange: 'reasonCode は 0〜255 の整数で指定してください',
    errInvalidSessionId: '有効な sessionId が必要です',
    errUnknownDeviceKey: '不明なデバイスキーです',
    errUnsupportedKickMode: '未対応のキックモードです（session | device | all）',
    errInvalidSendBan: 'sendBan は 0 または 1 を指定してください',
    errSessionNotFound: 'デモセッションが見つかりません',
    errUnauthorized: 'セッション認証に失敗しました',
    errShuttingDown: 'デモサービスは終了処理中です',
    errHostNotAllowed: 'ループバックホストからのアクセスのみ許可されています',
    errOriginNotAllowed: '許可されていないリクエストオリジンです',
    errCrossSiteBlocked: 'クロスサイトリクエストはブロックされました',
    errInvalidUrl: '無効なリクエスト URL です',
    errTooManyRequests: 'リクエストが集中しています。しばらくしてから再試行してください',
    errContentTypeJson: 'Content-Type は application/json である必要があります',
    errBodyTooLarge: 'リクエストボディが大きすぎます',
    errInvalidJson: '無効な JSON リクエストです',
    errNotFound: 'エンドポイントが見つかりません',
    errMethodNotAllowed: '許可されていない HTTP メソッドです',
    errInternal: 'サーバー内部エラーが発生しました',
    errUpstreamFailed: '{method} {path} に失敗しました: {detail}',
  },
  ko: {
    devApp1Label: '휴대폰 A · iPhone',
    devApp1Role: 'APP 마스터 (Master=1) · 동일 플랫폼 단일 활성',
    devApp2Label: '새 휴대폰 B · Pixel',
    devApp2Role: 'APP 마스터 (Master=1) · 로그인 즉시 휴대폰 A 연결 해제',
    devPc1Label: '데스크톱 · MacBook',
    devPc1Role: 'PC 마스터 (Master=1) · 휴대폰/웹과 멀티플랫폼 공존',
    devWeb1Label: '웹 · 탭 1',
    devWeb1Role: 'WEB 슬레이브 (Slave=0) · 다중 탭 동시 접속 지원',
    devWeb2Label: '웹 · 탭 2',
    devWeb2Role: 'WEB 슬레이브 (Slave=0) · 탭 1과 충돌 없이 공존',
    peerLabel: '친구 Bob',

    kickReasonSession: '관리자가 단일 세션을 종료했습니다 (인증 정보 유지)',
    kickReasonDevice: '이 기기의 인증 정보가 원격으로 취소되었습니다',
    kickReasonAll: '모든 기기에서 강제 로그아웃되었습니다 (모든 인증 정보 삭제)',

    errRouteMissingWs: 'WuKongIM /route에서 사용 가능한 ws_addr 또는 wss_addr를 반환하지 않았습니다',
    errReasonCodeRange: 'reasonCode는 0에서 255 사이의 정수여야 합니다',
    errInvalidSessionId: '유효한 sessionId가 필요합니다',
    errUnknownDeviceKey: '알 수 없는 기기 키입니다',
    errUnsupportedKickMode: '지원하지 않는 강제 종료 모드입니다 (session | device | all)',
    errInvalidSendBan: 'sendBan은 0 또는 1이어야 합니다',
    errSessionNotFound: '데모 세션을 찾을 수 없습니다',
    errUnauthorized: '세션 인증에 실패했습니다',
    errShuttingDown: '데모 서비스가 종료 중입니다',
    errHostNotAllowed: '루프백 호스트 요청만 허용됩니다',
    errOriginNotAllowed: '허용되지 않은 요청 출처입니다',
    errCrossSiteBlocked: '교차 사이트 요청이 차단되었습니다',
    errInvalidUrl: '유효하지 않은 요청 URL입니다',
    errTooManyRequests: '동시 요청이 너무 많습니다. 잠시 후 다시 시도하세요',
    errContentTypeJson: 'Content-Type은 application/json이어야 합니다',
    errBodyTooLarge: '요청 본문이 너무 큽니다',
    errInvalidJson: '유효하지 않은 JSON 본문입니다',
    errNotFound: '엔드포인트를 찾을 수 없습니다',
    errMethodNotAllowed: '허용되지 않은 메서드입니다',
    errInternal: '내부 서버 오류가 발생했습니다',
    errUpstreamFailed: '{method} {path} 요청 실패: {detail}',
  },
  es: {
    devApp1Label: 'Teléfono A · iPhone',
    devApp1Role: 'APP Master (Master=1) · Solo uno activo por plataforma',
    devApp2Label: 'Nuevo Teléfono B · Pixel',
    devApp2Role: 'APP Master (Master=1) · Al entrar expulsa al Teléfono A',
    devPc1Label: 'Escritorio · MacBook',
    devPc1Role: 'PC Master (Master=1) · Convive con Teléfono y Web',
    devWeb1Label: 'Web · Pestaña 1',
    devWeb1Role: 'WEB Slave (Slave=0) · Convive en múltiples pestañas',
    devWeb2Label: 'Web · Pestaña 2',
    devWeb2Role: 'WEB Slave (Slave=0) · Convive con la Pestaña 1 sin conflicto',
    peerLabel: 'Amigo Bob',

    kickReasonSession: 'El administrador desconectó esta sesión (credenciales conservadas)',
    kickReasonDevice: 'Las credenciales de este dispositivo fueron revocadas remotamente',
    kickReasonAll: 'Cierre forzado en todos los dispositivos (todas las credenciales borradas)',

    errRouteMissingWs: 'WuKongIM /route no devolvió un ws_addr o wss_addr válido',
    errReasonCodeRange: 'reasonCode debe ser un entero entre 0 y 255',
    errInvalidSessionId: 'Se requiere un sessionId válido',
    errUnknownDeviceKey: 'Clave de dispositivo desconocida',
    errUnsupportedKickMode: 'Modo de expulsión no compatible; usa session, device o all',
    errInvalidSendBan: 'sendBan debe ser 0 o 1',
    errSessionNotFound: 'Sesión de demo no encontrada',
    errUnauthorized: 'Token de sesión no autorizado',
    errShuttingDown: 'El servicio de demo se está deteniendo',
    errHostNotAllowed: 'Solo se permiten hosts de loopback',
    errOriginNotAllowed: 'Origen de solicitud no permitido',
    errCrossSiteBlocked: 'Las solicitudes entre sitios están bloqueadas',
    errInvalidUrl: 'URL de solicitud no válida',
    errTooManyRequests: 'Demasiadas solicitudes simultáneas; inténtalo en unos segundos',
    errContentTypeJson: 'Content-Type debe ser application/json',
    errBodyTooLarge: 'El cuerpo de la solicitud es demasiado grande',
    errInvalidJson: 'Cuerpo JSON no válido',
    errNotFound: 'Recurso no encontrado',
    errMethodNotAllowed: 'Método no permitido',
    errInternal: 'Error interno del servidor',
    errUpstreamFailed: 'Error en {method} {path}: {detail}',
  },
  'pt-BR': {
    devApp1Label: 'Celular A · iPhone',
    devApp1Role: 'APP Master (Master=1) · Apenas um ativo por plataforma',
    devApp2Label: 'Novo Celular B · Pixel',
    devApp2Role: 'APP Master (Master=1) · Entrar desconecta o Celular A na hora',
    devPc1Label: 'Desktop · MacBook',
    devPc1Role: 'PC Master (Master=1) · Convive com Celular e Web',
    devWeb1Label: 'Web · Aba 1',
    devWeb1Role: 'WEB Slave (Slave=0) · Convive em múltiplas abas',
    devWeb2Label: 'Web · Aba 2',
    devWeb2Role: 'WEB Slave (Slave=0) · Convive com a Aba 1 sem conflito',
    peerLabel: 'Amigo Bob',

    kickReasonSession: 'Sessão encerrada pelo administrador (credenciais mantidas)',
    kickReasonDevice: 'Credenciais deste dispositivo revogadas remotamente',
    kickReasonAll: 'Logout forçado em todos os dispositivos (todas as credenciais removidas)',

    errRouteMissingWs: 'WuKongIM /route não retornou um ws_addr ou wss_addr válido',
    errReasonCodeRange: 'reasonCode deve ser um inteiro entre 0 e 255',
    errInvalidSessionId: 'É necessário um sessionId válido',
    errUnknownDeviceKey: 'Chave de dispositivo desconhecida',
    errUnsupportedKickMode: 'Modo de desconexão não suportado; use session, device ou all',
    errInvalidSendBan: 'sendBan deve ser 0 ou 1',
    errSessionNotFound: 'Sessão de demonstração não encontrada',
    errUnauthorized: 'Token de sessão não autorizado',
    errShuttingDown: 'O serviço de demonstração está encerrando',
    errHostNotAllowed: 'Somente hosts de loopback são permitidos',
    errOriginNotAllowed: 'Origem da requisição não permitida',
    errCrossSiteBlocked: 'Requisições cross-site são bloqueadas',
    errInvalidUrl: 'URL de requisição inválida',
    errTooManyRequests: 'Muitas requisições simultâneas; tente novamente em instantes',
    errContentTypeJson: 'Content-Type deve ser application/json',
    errBodyTooLarge: 'Corpo da requisição muito grande',
    errInvalidJson: 'Corpo JSON inválido',
    errNotFound: 'Endpoint não encontrado',
    errMethodNotAllowed: 'Método não permitido',
    errInternal: 'Erro interno do servidor',
    errUpstreamFailed: 'Falha em {method} {path}: {detail}',
  },
  ru: {
    devApp1Label: 'Телефон A · iPhone',
    devApp1Role: 'APP Master (Master=1) · Только один активный на платформу',
    devApp2Label: 'Новый телефон B · Pixel',
    devApp2Role: 'APP Master (Master=1) · Вход сразу вытесняет Телефон A',
    devPc1Label: 'Компьютер · MacBook',
    devPc1Role: 'PC Master (Master=1) · Работает вместе с телефоном и вебом',
    devWeb1Label: 'Веб · Вкладка 1',
    devWeb1Role: 'WEB Slave (Slave=0) · Поддержка нескольких вкладок одновременно',
    devWeb2Label: 'Веб · Вкладка 2',
    devWeb2Role: 'WEB Slave (Slave=0) · Работает с вкладкой 1 без конфликта',
    peerLabel: 'Друг Bob',

    kickReasonSession: 'Администратор разорвал эту сессию (токен сохранён)',
    kickReasonDevice: 'Доступ устройства удалённо отозван',
    kickReasonAll: 'Принудительный выход на всех устройствах (все токены очищены)',

    errRouteMissingWs: 'WuKongIM /route не вернул рабочий ws_addr или wss_addr',
    errReasonCodeRange: 'reasonCode должен быть целым числом от 0 до 255',
    errInvalidSessionId: 'Требуется корректный sessionId',
    errUnknownDeviceKey: 'Неизвестный ключ устройства',
    errUnsupportedKickMode: 'Неподдерживаемый режим отключения; ожидается session, device или all',
    errInvalidSendBan: 'sendBan должен быть 0 или 1',
    errSessionNotFound: 'Демо-сессия не найдена',
    errUnauthorized: 'Недействительный токен сессии',
    errShuttingDown: 'Демо-сервис завершает работу',
    errHostNotAllowed: 'Разрешены только loopback-хосты',
    errOriginNotAllowed: 'Источник запроса не разрешён',
    errCrossSiteBlocked: 'Межсайтовые запросы заблокированы',
    errInvalidUrl: 'Некорректный URL запроса',
    errTooManyRequests: 'Слишком много одновременных запросов; повторите чуть позже',
    errContentTypeJson: 'Content-Type должен быть application/json',
    errBodyTooLarge: 'Тело запроса слишком велико',
    errInvalidJson: 'Некорректный JSON в теле запроса',
    errNotFound: 'Эндпоинт не найден',
    errMethodNotAllowed: 'Метод не поддерживается',
    errInternal: 'Внутренняя ошибка сервера',
    errUpstreamFailed: 'Ошибка {method} {path}: {detail}',
  },
};

export function formatTemplate(template, params) {
  if (!params) return template;
  return template.replace(/\{(\w+)\}/g, (match, key) =>
    Object.prototype.hasOwnProperty.call(params, key) ? String(params[key]) : match,
  );
}

export function t(locale, key, params) {
  const normalized = normalizeLocale(locale) || 'en';
  const table = MESSAGES[normalized] || MESSAGES.en;
  const raw = table[key] ?? MESSAGES.en[key] ?? String(key);
  return formatTemplate(raw, params);
}

const DEVICE_KEYS = {
  app1: ['devApp1Label', 'devApp1Role'],
  app2: ['devApp2Label', 'devApp2Role'],
  pc1: ['devPc1Label', 'devPc1Role'],
  web1: ['devWeb1Label', 'devWeb1Role'],
  web2: ['devWeb2Label', 'devWeb2Role'],
};

export function getDeviceCopy(locale, deviceKey) {
  const pair = DEVICE_KEYS[deviceKey];
  if (!pair) return { label: String(deviceKey || ''), roleNote: '' };
  return {
    label: t(locale, pair[0]),
    roleNote: t(locale, pair[1]),
  };
}

export function getPeerLabel(locale) {
  return t(locale, 'peerLabel');
}
