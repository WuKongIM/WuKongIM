// Self-contained backend i18n helper for streamdemo (no external or ../shared imports).

const VALID_TAG_RE = /^[a-z]{2,3}(?:-[a-z0-9]{2,8})*$/;

export function normalizeLocale(raw) {
  if (typeof raw !== 'string') return null;
  const cleaned = raw.trim().toLowerCase().replace(/_/g, '-');
  if (!cleaned || !VALID_TAG_RE.test(cleaned)) return null;
  const parts = cleaned.split('-');
  const primary = parts[0];
  if (primary === 'en') return 'en';
  if (primary === 'zh') {
    if (parts.includes('hant') || parts.includes('tw') || parts.includes('hk') || parts.includes('mo')) {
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

function parseAcceptLanguage(header) {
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
          if (Number.isFinite(parsed)) q = parsed;
        }
      }
      return { tag: tagPart.trim(), q, index };
    })
    .filter((item) => item.tag && item.q > 0)
    .sort((a, b) => (b.q - a.q) || (a.index - b.index));

  for (const item of candidates) {
    const matched = normalizeLocale(item.tag);
    if (matched) return matched;
  }
  return null;
}

export function resolveLocale(req, body) {
  const headerLang = req?.headers?.['x-wk-demo-lang'];
  const fromHeader = normalizeLocale(Array.isArray(headerLang) ? headerLang[0] : headerLang);
  if (fromHeader) return fromHeader;

  if (typeof req?.url === 'string') {
    try {
      const urlLang = new URL(req.url, 'http://127.0.0.1').searchParams.get('lang');
      const fromQuery = normalizeLocale(urlLang);
      if (fromQuery) return fromQuery;
    } catch {
      // Ignore malformed request URLs here; route handler validates them.
    }
  }

  const fromBody = normalizeLocale(body?.lang);
  if (fromBody) return fromBody;

  const accept = req?.headers?.['accept-language'];
  const fromAccept = parseAcceptLanguage(Array.isArray(accept) ? accept[0] : accept);
  if (fromAccept) return fromAccept;

  return 'en';
}

export const MESSAGES = {
  en: {
    proxySameOriginOnly: 'Model proxy allows local same-origin requests only.',
    proxyPostOnly: 'Only POST requests are supported.',
    proxyJsonRequired: 'Request Content-Type must be application/json.',
    proxyBusy: 'Model proxy is busy. Please try again shortly.',
    proxyBodyTimeout: 'Timed out reading the model request body.',
    proxyPayloadTooLarge: 'Model request exceeds 128 KiB.',
    proxyInvalidJson: 'Model request is not valid JSON.',
    proxyInvalidUrl: 'Please provide a valid model URL.',
    proxyInvalidUrlFormat: 'Model URL must use HTTP(S) without credentials or a hash fragment.',
    proxyCompletionsUrlRequired: 'A Chat Completions URL is required.',
    proxyInvalidApiKey: 'Invalid API key format.',
    proxyInvalidMessages: 'Invalid conversation message format.',
    proxyModelsFetchFailed: 'Could not load model list. Enter a model name or check the URL and API key.',
    proxyModelsTooLarge: 'Model list response is too large. Please enter a model name manually.',
    proxyNoChatModel: 'No chat model was listed by the provider. Please enter a model name manually.',
    proxyInvalidModelName: 'Invalid model name format.',
    proxyRequestFailed: 'Model request failed. Check the URL, API key, model name, or quota.',
    proxyNoSseStream: 'Model provider did not return an SSE stream. Ensure the endpoint supports stream=true.',
    proxyStreamTooLarge: 'Model stream exceeded 4 MiB.',
    proxyTimeout: 'Model request was aborted or timed out.',
    proxyConnectFailed: 'Could not connect to the model provider. Check the URL or server connectivity.',
    serverBuildFirst: 'Build the demo with npm run build first.',
  },
  'zh-CN': {
    proxySameOriginOnly: '模型代理仅允许本机同源请求。',
    proxyPostOnly: '仅支持 POST。',
    proxyJsonRequired: '请求必须为 JSON。',
    proxyBusy: '模型代理繁忙，请稍后再试。',
    proxyBodyTimeout: '模型请求正文读取超时。',
    proxyPayloadTooLarge: '模型请求超出 128 KiB。',
    proxyInvalidJson: '模型请求不是有效 JSON。',
    proxyInvalidUrl: '请输入有效的模型 URL。',
    proxyInvalidUrlFormat: '模型 URL 必须为 HTTP(S)，且不含凭据或片段。',
    proxyCompletionsUrlRequired: '需要 Chat Completions URL。',
    proxyInvalidApiKey: 'API Key 格式无效。',
    proxyInvalidMessages: '对话上下文格式无效。',
    proxyModelsFetchFailed: '无法获取模型列表，请填写模型名称或检查 URL 和 API Key。',
    proxyModelsTooLarge: '模型列表过大，请手动填写模型名称。',
    proxyNoChatModel: '模型服务未列出聊天模型，请手动填写模型名称。',
    proxyInvalidModelName: '模型名称格式无效。',
    proxyRequestFailed: '模型请求失败，请检查 URL、API Key、模型名称或服务额度。',
    proxyNoSseStream: '模型服务没有返回 SSE 流，请确认接口支持 stream。',
    proxyStreamTooLarge: '模型流超出 4 MiB。',
    proxyTimeout: '模型请求已中止或超时。',
    proxyConnectFailed: '模型连接失败，请检查 URL 或服务端连接。',
    serverBuildFirst: '请先运行 npm run build 构建 Demo。',
  },
  'zh-TW': {
    proxySameOriginOnly: '模型代理僅允許本機同源請求。',
    proxyPostOnly: '僅支援 POST。',
    proxyJsonRequired: '請求必須為 JSON。',
    proxyBusy: '模型代理繁忙，請稍後再試。',
    proxyBodyTimeout: '讀取模型請求內容逾時。',
    proxyPayloadTooLarge: '模型請求超過 128 KiB。',
    proxyInvalidJson: '模型請求不是有效的 JSON。',
    proxyInvalidUrl: '請輸入有效的模型 URL。',
    proxyInvalidUrlFormat: '模型 URL 必須為 HTTP(S)，且不含憑證或片段。',
    proxyCompletionsUrlRequired: '需要 Chat Completions URL。',
    proxyInvalidApiKey: 'API Key 格式無效。',
    proxyInvalidMessages: '對話內容格式無效。',
    proxyModelsFetchFailed: '無法取得模型清單，請填寫模型名稱或檢查 URL 與 API Key。',
    proxyModelsTooLarge: '模型清單過大，請手動填寫模型名稱。',
    proxyNoChatModel: '模型服務未列出聊天模型，請手動填寫模型名稱。',
    proxyInvalidModelName: '模型名稱格式無效。',
    proxyRequestFailed: '模型請求失敗，請檢查 URL、API Key、模型名稱或服務額度。',
    proxyNoSseStream: '模型服務未回傳 SSE 串流，請確認介面支援 stream。',
    proxyStreamTooLarge: '模型串流超過 4 MiB。',
    proxyTimeout: '模型請求已中止或逾時。',
    proxyConnectFailed: '模型連線失敗，請檢查 URL 或伺服器連線。',
    serverBuildFirst: '請先執行 npm run build 建置 Demo。',
  },
  ja: {
    proxySameOriginOnly: 'モデルプロキシはローカル同一オリジンのリクエストのみ許可します。',
    proxyPostOnly: 'POST リクエストのみ対応しています。',
    proxyJsonRequired: 'リクエストは JSON 形式である必要があります。',
    proxyBusy: 'モデルプロキシが混雑しています。しばらくしてから再試行してください。',
    proxyBodyTimeout: 'モデルリクエスト本文の読み取りがタイムアウトしました。',
    proxyPayloadTooLarge: 'モデルリクエストが 128 KiB を超えています。',
    proxyInvalidJson: 'モデルリクエストが有効な JSON ではありません。',
    proxyInvalidUrl: '有効なモデル URL を入力してください。',
    proxyInvalidUrlFormat: 'モデル URL は HTTP(S) で、認証情報やフラグメントを含めないでください。',
    proxyCompletionsUrlRequired: 'Chat Completions URL が必要です。',
    proxyInvalidApiKey: 'API Key の形式が無効です。',
    proxyInvalidMessages: '会話コンテキストの形式が無効です。',
    proxyModelsFetchFailed: 'モデル一覧を取得できませんでした。モデル名を入力するか、URL と API Key を確認してください。',
    proxyModelsTooLarge: 'モデル一覧が大きすぎます。モデル名を手動で入力してください。',
    proxyNoChatModel: 'チャットモデルが見つかりませんでした。モデル名を手動で入力してください。',
    proxyInvalidModelName: 'モデル名の形式が無効です。',
    proxyRequestFailed: 'モデルリクエストに失敗しました。URL、API Key、モデル名、利用枠を確認してください。',
    proxyNoSseStream: 'モデルサービスが SSE ストリームを返しませんでした。stream 対応を確認してください。',
    proxyStreamTooLarge: 'モデルストリームが 4 MiB を超えました。',
    proxyTimeout: 'モデルリクエストが中断またはタイムアウトしました。',
    proxyConnectFailed: 'モデルへの接続に失敗しました。URL またはサーバー接続を確認してください。',
    serverBuildFirst: '先に npm run build で Demo をビルドしてください。',
  },
  ko: {
    proxySameOriginOnly: '모델 프록시는 로컬 동일 출처 요청만 허용합니다.',
    proxyPostOnly: 'POST 요청만 지원됩니다.',
    proxyJsonRequired: '요청은 JSON 형식이어야 합니다.',
    proxyBusy: '모델 프록시가 혼잡합니다. 잠시 후 다시 시도해 주세요.',
    proxyBodyTimeout: '모델 요청 본문 읽기 시간이 초과되었습니다.',
    proxyPayloadTooLarge: '모델 요청이 128 KiB를 초과했습니다.',
    proxyInvalidJson: '모델 요청이 올바른 JSON이 아닙니다.',
    proxyInvalidUrl: '유효한 모델 URL을 입력해 주세요.',
    proxyInvalidUrlFormat: '모델 URL은 HTTP(S)여야 하며 자격 증명이나 프래그먼트를 포함할 수 없습니다.',
    proxyCompletionsUrlRequired: 'Chat Completions URL이 필요합니다.',
    proxyInvalidApiKey: 'API Key 형식이 잘못되었습니다.',
    proxyInvalidMessages: '대화 컨텍스트 형식이 잘못되었습니다.',
    proxyModelsFetchFailed: '모델 목록을 가져오지 못했습니다. 모델 이름을 입력하거나 URL과 API Key를 확인해 주세요.',
    proxyModelsTooLarge: '모델 목록이 너무 큽니다. 모델 이름을 직접 입력해 주세요.',
    proxyNoChatModel: '모델 서비스에 채팅 모델이 없습니다. 모델 이름을 직접 입력해 주세요.',
    proxyInvalidModelName: '모델 이름 형식이 잘못되었습니다.',
    proxyRequestFailed: '모델 요청에 실패했습니다. URL, API Key, 모델 이름 또는 할당량을 확인해 주세요.',
    proxyNoSseStream: '모델 서비스가 SSE 스트림을 반환하지 않았습니다. stream 지원 여부를 확인해 주세요.',
    proxyStreamTooLarge: '모델 스트림이 4 MiB를 초과했습니다.',
    proxyTimeout: '모델 요청이 중단되었거나 시간이 초과되었습니다.',
    proxyConnectFailed: '모델 연결에 실패했습니다. URL 또는 서버 연결을 확인해 주세요.',
    serverBuildFirst: '먼저 npm run build로 Demo를 빌드해 주세요.',
  },
  es: {
    proxySameOriginOnly: 'El proxy de modelos solo permite solicitudes locales del mismo origen.',
    proxyPostOnly: 'Solo se admiten solicitudes POST.',
    proxyJsonRequired: 'La solicitud debe ser JSON.',
    proxyBusy: 'El proxy de modelos está ocupado. Inténtalo de nuevo más tarde.',
    proxyBodyTimeout: 'Se agotó el tiempo al leer el cuerpo de la solicitud al modelo.',
    proxyPayloadTooLarge: 'La solicitud al modelo supera 128 KiB.',
    proxyInvalidJson: 'La solicitud al modelo no es un JSON válido.',
    proxyInvalidUrl: 'Introduce una URL de modelo válida.',
    proxyInvalidUrlFormat: 'La URL del modelo debe usar HTTP(S) sin credenciales ni fragmentos.',
    proxyCompletionsUrlRequired: 'Se requiere una URL de Chat Completions.',
    proxyInvalidApiKey: 'Formato de API Key no válido.',
    proxyInvalidMessages: 'Formato de contexto de conversación no válido.',
    proxyModelsFetchFailed: 'No se pudo obtener la lista de modelos. Introduce el nombre del modelo o revisa la URL y la API Key.',
    proxyModelsTooLarge: 'La lista de modelos es demasiado grande. Introduce el nombre del modelo manualmente.',
    proxyNoChatModel: 'El servicio no listó modelos de chat. Introduce el nombre del modelo manualmente.',
    proxyInvalidModelName: 'Formato de nombre de modelo no válido.',
    proxyRequestFailed: 'Error en la solicitud al modelo. Revisa la URL, API Key, modelo o cuota.',
    proxyNoSseStream: 'El servicio de modelos no devolvió un flujo SSE. Comprueba que admita stream.',
    proxyStreamTooLarge: 'El flujo del modelo superó 4 MiB.',
    proxyTimeout: 'La solicitud al modelo fue cancelada o superó el tiempo de espera.',
    proxyConnectFailed: 'Error al conectar con el modelo. Revisa la URL o la conexión al servidor.',
    serverBuildFirst: 'Compila primero el demo con npm run build.',
  },
  'pt-BR': {
    proxySameOriginOnly: 'O proxy de modelos permite apenas requisições locais de mesma origem.',
    proxyPostOnly: 'Apenas requisições POST são suportadas.',
    proxyJsonRequired: 'A requisição deve estar em formato JSON.',
    proxyBusy: 'O proxy de modelos está ocupado. Tente novamente em instantes.',
    proxyBodyTimeout: 'Tempo esgotado ao ler o corpo da requisição ao modelo.',
    proxyPayloadTooLarge: 'A requisição ao modelo excede 128 KiB.',
    proxyInvalidJson: 'A requisição ao modelo não é um JSON válido.',
    proxyInvalidUrl: 'Informe uma URL de modelo válida.',
    proxyInvalidUrlFormat: 'A URL do modelo deve usar HTTP(S) sem credenciais ou fragmentos.',
    proxyCompletionsUrlRequired: 'É necessária uma URL de Chat Completions.',
    proxyInvalidApiKey: 'Formato de API Key inválido.',
    proxyInvalidMessages: 'Formato de contexto de conversa inválido.',
    proxyModelsFetchFailed: 'Não foi possível obter a lista de modelos. Informe o nome do modelo ou verifique a URL e a API Key.',
    proxyModelsTooLarge: 'A lista de modelos é grande demais. Informe o nome do modelo manualmente.',
    proxyNoChatModel: 'O serviço não listou modelos de chat. Informe o nome do modelo manualmente.',
    proxyInvalidModelName: 'Formato de nome do modelo inválido.',
    proxyRequestFailed: 'Falha na requisição ao modelo. Verifique URL, API Key, modelo ou cota.',
    proxyNoSseStream: 'O serviço de modelos não retornou um stream SSE. Confirme se o endpoint suporta stream.',
    proxyStreamTooLarge: 'O stream do modelo excedeu 4 MiB.',
    proxyTimeout: 'A requisição ao modelo foi interrompida ou excedeu o tempo limite.',
    proxyConnectFailed: 'Falha ao conectar ao modelo. Verifique a URL ou a conexão com o servidor.',
    serverBuildFirst: 'Compile a demo primeiro com npm run build.',
  },
  ru: {
    proxySameOriginOnly: 'Прокси моделей разрешает только локальные запросы того же источника.',
    proxyPostOnly: 'Поддерживаются только POST-запросы.',
    proxyJsonRequired: 'Запрос должен быть в формате JSON.',
    proxyBusy: 'Прокси моделей занят. Повторите попытку чуть позже.',
    proxyBodyTimeout: 'Истекло время чтения тела запроса к модели.',
    proxyPayloadTooLarge: 'Запрос к модели превышает 128 КиБ.',
    proxyInvalidJson: 'Запрос к модели содержит некорректный JSON.',
    proxyInvalidUrl: 'Укажите корректный URL модели.',
    proxyInvalidUrlFormat: 'URL модели должен использовать HTTP(S) без учётных данных и фрагмента.',
    proxyCompletionsUrlRequired: 'Требуется URL Chat Completions.',
    proxyInvalidApiKey: 'Некорректный формат API Key.',
    proxyInvalidMessages: 'Некорректный формат контекста диалога.',
    proxyModelsFetchFailed: 'Не удалось получить список моделей. Укажите имя модели или проверьте URL и API Key.',
    proxyModelsTooLarge: 'Список моделей слишком велик. Укажите имя модели вручную.',
    proxyNoChatModel: 'Сервис не вернул чат-модели. Укажите имя модели вручную.',
    proxyInvalidModelName: 'Некорректный формат имени модели.',
    proxyRequestFailed: 'Ошибка запроса к модели. Проверьте URL, API Key, имя модели или квоту.',
    proxyNoSseStream: 'Сервис модели не вернул SSE-поток. Убедитесь, что эндпоинт поддерживает stream.',
    proxyStreamTooLarge: 'Поток модели превысил 4 МиБ.',
    proxyTimeout: 'Запрос к модели был прерван или превысил время ожидания.',
    proxyConnectFailed: 'Не удалось подключиться к модели. Проверьте URL или соединение с сервером.',
    serverBuildFirst: 'Сначала соберите демо командой npm run build.',
  },
};

export function tr(locale, key) {
  const table = MESSAGES[locale] || MESSAGES.en;
  return table[key] ?? MESSAGES.en[key] ?? key;
}
