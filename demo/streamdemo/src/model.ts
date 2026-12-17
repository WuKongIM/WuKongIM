export type ChatMessage = { role: 'user' | 'assistant'; content: string };
export type ModelConfig = {
  url: string;
  apiKey: string;
  model: string;
  proxy?: string;
  lang?: string;
  headers?: Record<string, string>;
};

type ModelLocale = 'en' | 'zh-CN' | 'zh-TW' | 'ja' | 'ko' | 'es' | 'pt-BR' | 'ru';

const MODEL_ERRORS: Record<ModelLocale, {
  missingUrl: string;
  invalidUrlFormat: string;
  modelsFetchFailed: string;
  noChatModel: string;
  requestFailed: string;
  noSseStream: string;
  sseFrameTooLarge: string;
  emptyReply: string;
  invalidSseJson: string;
  modelError: string;
  replyTooLong: string;
  incompleteFinish: string;
  streamInterrupted: string;
  timeout: string;
  connectionFailed: string;
}> = {
  en: {
    missingUrl: 'Please enter a model URL.',
    invalidUrlFormat: 'Model URL must use HTTP(S) without credentials or a hash fragment.',
    modelsFetchFailed: 'Could not load model list (HTTP {status}). Please enter a model name.',
    noChatModel: 'No chat model was listed by the provider. Please enter a model name manually.',
    requestFailed: 'Model request failed (HTTP {status}). Check the URL, API key, model name, or quota.',
    noSseStream: 'Model did not return an SSE stream. Ensure the endpoint supports stream=true.',
    sseFrameTooLarge: 'Model SSE event exceeded the single-frame size limit.',
    emptyReply: 'Model returned no text.',
    invalidSseJson: 'Model returned invalid SSE JSON.',
    modelError: 'Model returned an error. Check your configuration and quota.',
    replyTooLong: 'Reply exceeded the 16,384-character demo limit.',
    incompleteFinish: 'Model ended the response without completing text generation.',
    streamInterrupted: 'Model stream ended unexpectedly before completion.',
    timeout: 'Model request timed out. Please try again.',
    connectionFailed: 'Could not connect to the model. If blocked by browser CORS, open the demo via npm start to use the local proxy.',
  },
  'zh-CN': {
    missingUrl: '请填写模型 URL。',
    invalidUrlFormat: '模型 URL 必须为 HTTP(S)，且不含用户名、密码或片段。',
    modelsFetchFailed: '无法获取模型列表（HTTP {status}），请填写模型名称。',
    noChatModel: '模型服务未列出聊天模型，请手动填写模型名称。',
    requestFailed: '模型请求失败（HTTP {status}），请检查 URL、API Key、模型名称或服务额度。',
    noSseStream: '模型没有返回 SSE 流，请确认接口支持 stream。',
    sseFrameTooLarge: '模型 SSE 数据超过单帧上限。',
    emptyReply: '模型没有返回文本。',
    invalidSseJson: '模型返回了无效的 SSE JSON。',
    modelError: '模型返回错误，请检查配置和服务额度。',
    replyTooLong: '回复超过 16,384 字符的演示上限。',
    incompleteFinish: '模型结束了回复，但没有完成文本生成。',
    streamInterrupted: '模型流意外中断，回复未完成。',
    timeout: '模型请求超时，请重试。',
    connectionFailed: '模型连接失败。若浏览器被跨域限制，请通过 npm start 的本地代理打开 Demo。',
  },
  'zh-TW': {
    missingUrl: '請填寫模型 URL。',
    invalidUrlFormat: '模型 URL 必須為 HTTP(S)，且不含使用者名稱、密碼或片段。',
    modelsFetchFailed: '無法取得模型清單（HTTP {status}），請填寫模型名稱。',
    noChatModel: '模型服務未列出聊天模型，請手動填寫模型名稱。',
    requestFailed: '模型請求失敗（HTTP {status}），請檢查 URL、API Key、模型名稱或服務額度。',
    noSseStream: '模型未回傳 SSE 串流，請確認介面支援 stream。',
    sseFrameTooLarge: '模型 SSE 資料超過單幀上限。',
    emptyReply: '模型沒有回傳文字。',
    invalidSseJson: '模型回傳了無效的 SSE JSON。',
    modelError: '模型回傳錯誤，請檢查設定與服務額度。',
    replyTooLong: '回覆超過 16,384 字元的演示上限。',
    incompleteFinish: '模型結束了回覆，但未完成文字產生。',
    streamInterrupted: '模型串流意外中斷，回覆未完成。',
    timeout: '模型請求逾時，請重試。',
    connectionFailed: '模型連線失敗。若瀏覽器受跨來源限制，請透過 npm start 的本機代理開啟 Demo。',
  },
  ja: {
    missingUrl: 'モデル URL を入力してください。',
    invalidUrlFormat: 'モデル URL は HTTP(S) で、認証情報やフラグメントを含めないでください。',
    modelsFetchFailed: 'モデル一覧を取得できませんでした（HTTP {status}）。モデル名を入力してください。',
    noChatModel: 'チャットモデルが見つかりませんでした。モデル名を手動で入力してください。',
    requestFailed: 'モデルリクエストに失敗しました（HTTP {status}）。URL、API Key、モデル名、利用枠を確認してください。',
    noSseStream: 'モデルが SSE ストリームを返しませんでした。stream 対応を確認してください。',
    sseFrameTooLarge: 'モデルの SSE データが単一フレーム上限を超えました。',
    emptyReply: 'モデルからテキストが返されませんでした。',
    invalidSseJson: 'モデルが無効な SSE JSON を返しました。',
    modelError: 'モデルがエラーを返しました。設定と利用枠を確認してください。',
    replyTooLong: '応答がデモ上限の 16,384 文字を超えました。',
    incompleteFinish: 'テキスト生成を完了せずにモデルの応答が終了しました。',
    streamInterrupted: 'モデルストリームが途中で切断され、応答が未完了です。',
    timeout: 'モデルリクエストがタイムアウトしました。再試行してください。',
    connectionFailed: 'モデルへの接続に失敗しました。ブラウザの CORS 制限がある場合は npm start のローカルプロキシ経由で開いてください。',
  },
  ko: {
    missingUrl: '모델 URL을 입력해 주세요.',
    invalidUrlFormat: '모델 URL은 HTTP(S)여야 하며 자격 증명이나 프래그먼트를 포함할 수 없습니다.',
    modelsFetchFailed: '모델 목록을 가져오지 못했습니다(HTTP {status}). 모델 이름을 입력해 주세요.',
    noChatModel: '모델 서비스에 채팅 모델이 없습니다. 모델 이름을 직접 입력해 주세요.',
    requestFailed: '모델 요청에 실패했습니다(HTTP {status}). URL, API Key, 모델 이름 또는 할당량을 확인해 주세요.',
    noSseStream: '모델이 SSE 스트림을 반환하지 않았습니다. stream 지원 여부를 확인해 주세요.',
    sseFrameTooLarge: '모델 SSE 데이터가 단일 프레임 한도를 초과했습니다.',
    emptyReply: '모델이 텍스트를 반환하지 않았습니다.',
    invalidSseJson: '모델이 유효하지 않은 SSE JSON을 반환했습니다.',
    modelError: '모델이 오류를 반환했습니다. 설정과 할당량을 확인해 주세요.',
    replyTooLong: '응답이 데모 제한인 16,384자를 초과했습니다.',
    incompleteFinish: '모델이 텍스트 생성을 완료하지 않고 응답을 종료했습니다.',
    streamInterrupted: '모델 스트림이 예기치 않게 중단되어 응답이 완료되지 않았습니다.',
    timeout: '모델 요청 시간이 초과되었습니다. 다시 시도해 주세요.',
    connectionFailed: '모델 연결에 실패했습니다. 브라우저 CORS 제한이 있으면 npm start의 로컬 프록시로 Demo를 열어 주세요.',
  },
  es: {
    missingUrl: 'Introduce la URL del modelo.',
    invalidUrlFormat: 'La URL del modelo debe usar HTTP(S) sin credenciales ni fragmentos.',
    modelsFetchFailed: 'No se pudo obtener la lista de modelos (HTTP {status}). Introduce el nombre del modelo.',
    noChatModel: 'El servicio no listó modelos de chat. Introduce el nombre del modelo manualmente.',
    requestFailed: 'Error en la solicitud al modelo (HTTP {status}). Revisa la URL, API Key, modelo o cuota.',
    noSseStream: 'El modelo no devolvió un flujo SSE. Comprueba que admita stream.',
    sseFrameTooLarge: 'El evento SSE del modelo superó el límite por trama.',
    emptyReply: 'El modelo no devolvió texto.',
    invalidSseJson: 'El modelo devolvió un JSON SSE no válido.',
    modelError: 'El modelo devolvió un error. Revisa la configuración y la cuota.',
    replyTooLong: 'La respuesta superó el límite de 16 384 caracteres del demo.',
    incompleteFinish: 'El modelo finalizó sin completar la generación de texto.',
    streamInterrupted: 'El flujo del modelo se interrumpió antes de completarse.',
    timeout: 'Tiempo de espera agotado en la solicitud al modelo. Inténtalo de nuevo.',
    connectionFailed: 'Error al conectar con el modelo. Si CORS lo bloquea, abre el demo mediante npm start para usar el proxy local.',
  },
  'pt-BR': {
    missingUrl: 'Informe a URL do modelo.',
    invalidUrlFormat: 'A URL do modelo deve usar HTTP(S) sem credenciais ou fragmentos.',
    modelsFetchFailed: 'Não foi possível obter a lista de modelos (HTTP {status}). Informe o nome do modelo.',
    noChatModel: 'O serviço não listou modelos de chat. Informe o nome do modelo manualmente.',
    requestFailed: 'Falha na requisição ao modelo (HTTP {status}). Verifique URL, API Key, modelo ou cota.',
    noSseStream: 'O modelo não retornou um stream SSE. Confirme se o endpoint suporta stream.',
    sseFrameTooLarge: 'O evento SSE do modelo excedeu o limite de quadro.',
    emptyReply: 'O modelo não retornou texto.',
    invalidSseJson: 'O modelo retornou um JSON SSE inválido.',
    modelError: 'O modelo retornou erro. Verifique a configuração e a cota.',
    replyTooLong: 'A resposta excedeu o limite de 16.384 caracteres da demo.',
    incompleteFinish: 'O modelo encerrou a resposta sem concluir a geração de texto.',
    streamInterrupted: 'O stream do modelo foi interrompido antes da conclusão.',
    timeout: 'Tempo esgotado na requisição ao modelo. Tente novamente.',
    connectionFailed: 'Falha ao conectar ao modelo. Se houver bloqueio de CORS, abra a demo via npm start para usar o proxy local.',
  },
  ru: {
    missingUrl: 'Укажите URL модели.',
    invalidUrlFormat: 'URL модели должен использовать HTTP(S) без учётных данных и фрагмента.',
    modelsFetchFailed: 'Не удалось получить список моделей (HTTP {status}). Укажите имя модели.',
    noChatModel: 'Сервис не вернул чат-модели. Укажите имя модели вручную.',
    requestFailed: 'Ошибка запроса к модели (HTTP {status}). Проверьте URL, API Key, имя модели или квоту.',
    noSseStream: 'Модель не вернула SSE-поток. Убедитесь, что эндпоинт поддерживает stream.',
    sseFrameTooLarge: 'Событие SSE от модели превысило лимит размера кадра.',
    emptyReply: 'Модель не вернула текст.',
    invalidSseJson: 'Модель вернула некорректный SSE JSON.',
    modelError: 'Модель вернула ошибку. Проверьте настройки и квоту.',
    replyTooLong: 'Ответ превысил демо-лимит в 16 384 символа.',
    incompleteFinish: 'Модель завершила ответ без окончания генерации текста.',
    streamInterrupted: 'Поток модели неожиданно прервался до завершения.',
    timeout: 'Истекло время ожидания запроса к модели. Попробуйте снова.',
    connectionFailed: 'Не удалось подключиться к модели. При ограничении CORS в браузере откройте демо через npm start с локальным прокси.',
  },
};

type ModelErrorKey = keyof (typeof MODEL_ERRORS)['en'];

function normalizeModelLocale(raw?: string | null): ModelLocale {
  if (typeof raw !== 'string') return 'en';
  const cleaned = raw.trim().toLowerCase().replace(/_/g, '-');
  if (!cleaned) return 'en';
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
  return 'en';
}

function modelErr(locale: ModelLocale, key: ModelErrorKey, params?: Record<string, string | number>): string {
  const template = MODEL_ERRORS[locale]?.[key] ?? MODEL_ERRORS.en[key];
  if (!params) return template;
  return template.replace(/\{(\w+)\}/g, (match, name) => (Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match));
}

// Accept an OpenAI-compatible base URL or an exact Chat Completions endpoint.
export function completionURL(value: string, lang?: string): string {
  const locale = normalizeModelLocale(lang);
  let url: URL;
  try { url = new URL(value); } catch { throw Error(modelErr(locale, 'missingUrl')); }
  if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password || url.hash) throw Error(modelErr(locale, 'invalidUrlFormat'));
  url.pathname = url.pathname.replace(/\/+$/, '');
  if (!url.pathname.endsWith('/chat/completions')) url.pathname = `${url.pathname || '/v1'}/chat/completions`;
  return url.href;
}

// Decode bounded SSE frames across arbitrary UTF-8/network boundaries. An EOF
// without [DONE] or finish_reason is a failure, not a successful partial answer.
export async function* streamCompletion(
  config: ModelConfig,
  messages: ChatMessage[],
  signal: AbortSignal,
  onModel: (model: string) => void,
  lang?: string,
): AsyncGenerator<string> {
  const locale = normalizeModelLocale(lang ?? config.lang);
  let reader: ReadableStreamDefaultReader<Uint8Array> | undefined;
  const timeout = AbortSignal.timeout(180000);
  const combined = AbortSignal.any([signal, timeout]);
  try {
    const headers: Record<string, string> = { 'Content-Type': 'application/json' };
    let model = config.model;
    if (!config.proxy && !model) {
      if (config.apiKey) headers.Authorization = `Bearer ${config.apiKey}`;
      const url = new URL(config.url); url.pathname = url.pathname.replace(/\/chat\/completions$/, '/models');
      const response = await fetch(url, { headers, signal: combined, redirect: 'error' });
      if (!response.ok) throw Error(modelErr(locale, 'modelsFetchFailed', { status: response.status }));
      const catalog = await response.json();
      const ids = catalog.data?.map((item: any) => item.id).filter((id: unknown) => typeof id === 'string' && !/embedding|tts|whisper|image|dall-e|moderation|transcrib|realtime|audio/i.test(id)) || [];
      model = ids.find((id: string) => id === 'gpt-4o-mini') || ids.find((id: string) => /chat/i.test(id)) || ids[0];
      if (!model) throw Error(modelErr(locale, 'noChatModel'));
    }
    if (config.proxy) {
      if (config.headers) Object.assign(headers, config.headers);
      if (!headers['X-WK-Demo-Lang']) headers['X-WK-Demo-Lang'] = locale;
      if (!headers['Accept-Language']) headers['Accept-Language'] = locale;
    } else if (config.apiKey) {
      headers.Authorization = `Bearer ${config.apiKey}`;
    }
    const response = await fetch(config.proxy || config.url, {
      method: 'POST',
      headers,
      body: JSON.stringify(config.proxy ? { url: config.url, api_key: config.apiKey, model, messages, lang: locale } : { model, messages, stream: true }),
      signal: combined,
      redirect: 'error',
    });
    if (!response.ok) throw Error(modelErr(locale, 'requestFailed', { status: response.status }));
    if (!response.body || !response.headers.get('content-type')?.includes('text/event-stream')) throw Error(modelErr(locale, 'noSseStream'));
    const selected = response.headers.get('X-WK-Demo-Model');
    if (selected) model = decodeURIComponent(selected);
    if (model) onModel(model);
    reader = response.body.getReader();
    const decoder = new TextDecoder();
    let buffer = '', lines: string[] = [], eventSize = 0, textSize = 0, received = false, finished = false;
    while (true) {
      const { value, done } = await reader.read();
      buffer += value ? decoder.decode(value, { stream: true }) : decoder.decode();
      if (buffer.length > 65536) throw Error(modelErr(locale, 'sseFrameTooLarge'));
      let match: RegExpExecArray | null;
      while ((match = /\r\n|\n|\r(?!$)/.exec(buffer))) {
        const line = buffer.slice(0, match.index); buffer = buffer.slice(match.index + match[0].length);
        if (line) {
          if (line.startsWith('data:')) {
            const data = line.slice(5).replace(/^ /, '');
            eventSize += data.length;
            if (eventSize > 65536) throw Error(modelErr(locale, 'sseFrameTooLarge'));
            lines.push(data);
          }
          continue;
        }
        const data = lines.join('\n'); lines = []; eventSize = 0;
        if (!data) continue;
        if (data === '[DONE]') { if (!received) throw Error(modelErr(locale, 'emptyReply')); return; }
        let packet: any;
        try { packet = JSON.parse(data); } catch { throw Error(modelErr(locale, 'invalidSseJson')); }
        if (packet.error) throw Error(modelErr(locale, 'modelError'));
        const choice = packet.choices?.find((item: any) => item.index === 0) || packet.choices?.[0];
        if (!choice) continue;
        const content = choice.delta?.content || choice.delta?.refusal;
        if (typeof content === 'string' && content) {
          textSize += content.length;
          if (textSize > 16384) throw Error(modelErr(locale, 'replyTooLong'));
          received = true; yield content;
        }
        if (choice.finish_reason) {
          if (!['stop', 'length'].includes(choice.finish_reason)) throw Error(modelErr(locale, 'incompleteFinish'));
          finished = true;
        }
      }
      if (done) { if (!finished || !received) throw Error(modelErr(locale, 'streamInterrupted')); return; }
    }
  } catch (error) {
    if (signal.aborted) throw error;
    if (timeout.aborted) throw Error(modelErr(locale, 'timeout'));
    if (error instanceof TypeError) throw Error(modelErr(locale, 'connectionFailed'));
    throw error;
  } finally { await reader?.cancel().catch(() => {}); }
}
