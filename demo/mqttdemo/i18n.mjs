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

function resolveAcceptLanguage(header) {
  if (typeof header !== 'string' || !header.trim()) return null;
  const candidates = header
    .split(',')
    .map((entry, index) => {
      const [tagPart, ...params] = entry.trim().split(';');
      let q = 1;
      for (const param of params) {
        const [k, v] = param.trim().split('=');
        if (k === 'q') {
          const parsed = Number(v);
          if (!Number.isNaN(parsed)) q = parsed;
        }
      }
      return { tag: (tagPart || '').trim(), q, index };
    })
    .filter((item) => item.tag && item.q > 0)
    .sort((a, b) => (b.q !== a.q ? b.q - a.q : a.index - b.index));

  for (const item of candidates) {
    const matched = normalizeLocale(item.tag);
    if (matched) return matched;
  }
  return null;
}

export function resolveLocale(req, body) {
  const fromHeader = normalizeLocale(firstHeaderValue(req?.headers?.['x-wk-demo-lang']));
  if (fromHeader) return fromHeader;

  if (typeof req?.url === 'string') {
    try {
      const parsed = new URL(req.url, 'http://127.0.0.1');
      const fromQuery = normalizeLocale(parsed.searchParams.get('lang'));
      if (fromQuery) return fromQuery;
    } catch {
      // Ignore malformed request URLs here; request routing handles them.
    }
  }

  const fromBody = normalizeLocale(body?.lang);
  if (fromBody) return fromBody;

  const fromAccept = resolveAcceptLanguage(firstHeaderValue(req?.headers?.['accept-language']));
  if (fromAccept) return fromAccept;

  return 'en';
}

export const MESSAGES = {
  en: {
    errServiceUnavailable: 'The demo service could not provision accounts. Check your WuKongIM configuration and try again.',
    errLoopbackOnly: 'Only loopback requests are allowed.',
    errDemoOriginOnly: 'Access is restricted to the demo page.',
    errNotFound: 'Demo endpoint not found.',
    errMethodNotAllowed: 'Creating a demo session requires POST.',
    errJsonRequired: 'A JSON request is required.',
    errTooManyRequests: 'Too many demo requests. Please try again shortly.',
    errBodyTimeout: 'Timed out while reading the request body.',
    errBodyTooLarge: 'Request body must not exceed 4 KiB.',
    errEmptyObjectOnly: 'Creating a demo session accepts only an empty JSON object.',
    errMaxDemos: 'At most 8 demo sessions can be provisioned concurrently. Please try again later.',
  },
  'zh-CN': {
    errServiceUnavailable: '演示服务无法准备账号，请检查 WuKongIM 配置后重试。',
    errLoopbackOnly: '仅允许本机请求。',
    errDemoOriginOnly: '仅允许演示页面访问。',
    errNotFound: '演示接口不存在。',
    errMethodNotAllowed: '创建演示需使用 POST。',
    errJsonRequired: '需要 JSON 请求。',
    errTooManyRequests: '演示请求过多，请稍后重试。',
    errBodyTimeout: '请求正文读取超时。',
    errBodyTooLarge: '请求不能超过 4 KiB。',
    errEmptyObjectOnly: '创建演示仅接受空 JSON 对象。',
    errMaxDemos: '最多同时准备 8 个演示，请稍后重试。',
  },
  'zh-TW': {
    errServiceUnavailable: '示範服務無法準備帳號，請檢查 WuKongIM 設定後重試。',
    errLoopbackOnly: '僅允許本機請求。',
    errDemoOriginOnly: '僅允許示範頁面存取。',
    errNotFound: '示範端點不存在。',
    errMethodNotAllowed: '建立示範需要使用 POST。',
    errJsonRequired: '需要 JSON 請求。',
    errTooManyRequests: '示範請求過多，請稍後重試。',
    errBodyTimeout: '讀取請求內容逾時。',
    errBodyTooLarge: '請求內容不可超過 4 KiB。',
    errEmptyObjectOnly: '建立示範僅接受空的 JSON 物件。',
    errMaxDemos: '最多同時準備 8 個示範工作階段，請稍後重試。',
  },
  ja: {
    errServiceUnavailable: 'デモサービスがアカウントを準備できませんでした。WuKongIM の設定を確認して再試行してください。',
    errLoopbackOnly: 'ローカルホストからのリクエストのみ許可されています。',
    errDemoOriginOnly: 'デモページからのアクセスのみ許可されています。',
    errNotFound: 'デモエンドポイントが見つかりません。',
    errMethodNotAllowed: 'デモの作成には POST を使用してください。',
    errJsonRequired: 'JSON リクエストが必要です。',
    errTooManyRequests: 'デモリクエストが多すぎます。しばらくしてから再試行してください。',
    errBodyTimeout: 'リクエスト本文の読み取りがタイムアウトしました。',
    errBodyTooLarge: 'リクエスト本文は 4 KiB 以下にしてください。',
    errEmptyObjectOnly: 'デモの作成は空の JSON オブジェクトのみ受け付けます。',
    errMaxDemos: '同時に準備できるデモは最大 8 件です。しばらくしてから再試行してください。',
  },
  ko: {
    errServiceUnavailable: '데모 서비스에서 계정을 준비하지 못했습니다. WuKongIM 설정을 확인한 뒤 다시 시도하세요.',
    errLoopbackOnly: '로컬 호스트 요청만 허용됩니다.',
    errDemoOriginOnly: '데모 페이지에서만 접근할 수 있습니다.',
    errNotFound: '데모 엔드포인트를 찾을 수 없습니다.',
    errMethodNotAllowed: '데모 생성에는 POST 요청이 필요합니다.',
    errJsonRequired: 'JSON 요청이 필요합니다.',
    errTooManyRequests: '데모 요청이 너무 많습니다. 잠시 후 다시 시도하세요.',
    errBodyTimeout: '요청 본문 읽기 시간이 초과되었습니다.',
    errBodyTooLarge: '요청 본문은 4 KiB를 초과할 수 없습니다.',
    errEmptyObjectOnly: '데모 생성은 빈 JSON 객체만 허용합니다.',
    errMaxDemos: '동시에 최대 8개의 데모만 준비할 수 있습니다. 잠시 후 다시 시도하세요.',
  },
  es: {
    errServiceUnavailable: 'El servicio de demostración no pudo preparar las cuentas. Revisa la configuración de WuKongIM e inténtalo de nuevo.',
    errLoopbackOnly: 'Solo se permiten solicitudes locales.',
    errDemoOriginOnly: 'Acceso permitido solo desde la página de demostración.',
    errNotFound: 'No se encontró el endpoint de demostración.',
    errMethodNotAllowed: 'Se requiere POST para crear una sesión de demostración.',
    errJsonRequired: 'Se requiere una solicitud JSON.',
    errTooManyRequests: 'Demasiadas solicitudes de demostración. Inténtalo de nuevo más tarde.',
    errBodyTimeout: 'Tiempo de espera agotado al leer el cuerpo de la solicitud.',
    errBodyTooLarge: 'El cuerpo de la solicitud no puede superar los 4 KiB.',
    errEmptyObjectOnly: 'La creación de una demostración solo acepta un objeto JSON vacío.',
    errMaxDemos: 'Solo se pueden preparar hasta 8 demostraciones a la vez. Inténtalo de nuevo más tarde.',
  },
  'pt-BR': {
    errServiceUnavailable: 'O serviço de demonstração não conseguiu preparar as contas. Verifique a configuração do WuKongIM e tente novamente.',
    errLoopbackOnly: 'Apenas requisições locais são permitidas.',
    errDemoOriginOnly: 'Acesso permitido apenas pela página de demonstração.',
    errNotFound: 'Endpoint de demonstração não encontrado.',
    errMethodNotAllowed: 'A criação da demonstração exige o método POST.',
    errJsonRequired: 'É necessária uma requisição JSON.',
    errTooManyRequests: 'Muitas requisições de demonstração. Tente novamente em breve.',
    errBodyTimeout: 'Tempo esgotado ao ler o corpo da requisição.',
    errBodyTooLarge: 'O corpo da requisição não pode exceder 4 KiB.',
    errEmptyObjectOnly: 'A criação da demonstração aceita apenas um objeto JSON vazio.',
    errMaxDemos: 'É possível preparar no máximo 8 demonstrações simultaneamente. Tente novamente mais tarde.',
  },
  ru: {
    errServiceUnavailable: 'Демо-сервис не смог подготовить учётные записи. Проверьте настройки WuKongIM и повторите попытку.',
    errLoopbackOnly: 'Разрешены только локальные запросы.',
    errDemoOriginOnly: 'Доступ разрешён только со страницы демо.',
    errNotFound: 'Конечная точка демо не найдена.',
    errMethodNotAllowed: 'Для создания демо требуется метод POST.',
    errJsonRequired: 'Требуется JSON-запрос.',
    errTooManyRequests: 'Слишком много запросов к демо. Повторите попытку позже.',
    errBodyTimeout: 'Превышено время ожидания чтения тела запроса.',
    errBodyTooLarge: 'Размер тела запроса не должен превышать 4 KiB.',
    errEmptyObjectOnly: 'Для создания демо принимается только пустой JSON-объект.',
    errMaxDemos: 'Одновременно можно подготовить не более 8 демо-сессий. Повторите попытку позже.',
  },
};

export function t(locale, key, params) {
  const table = MESSAGES[locale] || MESSAGES.en;
  const template = table[key] ?? MESSAGES.en[key] ?? String(key);
  if (!params) return template;
  return template.replace(/\{(\w+)\}/g, (match, name) =>
    Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match,
  );
}
