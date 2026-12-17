// Self-contained 8-language i18n catalog for Audio/Video Call Signaling Demo backend.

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
    aliceLabel: 'Caller Alice',
    bobPhoneLabel: 'Bob Phone',
    bobPcLabel: 'Bob PC',
    devicePhone: 'Phone',
    devicePc: 'PC',
    modeVoiceCall: 'Voice call',
    modeVideoCall: 'Video call',
    recordMissedOffline: '📵 Missed {mode} (all callee devices offline)',
    recordRejected: '🚫 {mode} declined on {device}',
    recordCompleted: '✅ {mode} ended · Duration {duration}',
    recordCancelled: '↩️ {mode} cancelled (not answered)',
    errRouteMissingWsAddr: 'WuKongIM /route did not return ws_addr',
    errSessionNotFound: 'Demo session not found or expired. Click "Reset Demo" to start over.',
    errInvalidToken: 'Invalid session token',
    errOriginNotAllowed: 'Cross-origin request is not allowed',
    errRequestTooLarge: 'Request body is too large',
    errInvalidJson: 'Invalid JSON request body',
    errNotFound: 'Endpoint not found',
    errInternal: 'Internal server error',
  },
  'zh-CN': {
    aliceLabel: '主叫 Alice',
    bobPhoneLabel: 'Bob 手机端',
    bobPcLabel: 'Bob 电脑端',
    devicePhone: '手机端',
    devicePc: '电脑端',
    modeVoiceCall: '语音通话',
    modeVideoCall: '视频通话',
    recordMissedOffline: '📵 未接{mode}（对方所有终端离线）',
    recordRejected: '🚫 {mode}已被对方在{device}拒接',
    recordCompleted: '✅ {mode}已结束 · 时长 {duration}',
    recordCancelled: '↩️ {mode}已取消（未接通）',
    errRouteMissingWsAddr: 'WuKongIM /route 未返回 ws_addr',
    errSessionNotFound: '演示会话不存在或已过期，请点击「重置演示」重新开始',
    errInvalidToken: '会话凭据无效',
    errOriginNotAllowed: '拒绝跨源请求',
    errRequestTooLarge: '请求体过大',
    errInvalidJson: '无效的 JSON 请求体',
    errNotFound: '接口不存在',
    errInternal: '服务器内部错误',
  },
  'zh-TW': {
    aliceLabel: '主叫 Alice',
    bobPhoneLabel: 'Bob 手機端',
    bobPcLabel: 'Bob 電腦端',
    devicePhone: '手機端',
    devicePc: '電腦端',
    modeVoiceCall: '語音通話',
    modeVideoCall: '視訊通話',
    recordMissedOffline: '📵 未接{mode}（對方所有裝置離線）',
    recordRejected: '🚫 {mode}已被對方在{device}拒接',
    recordCompleted: '✅ {mode}已結束 · 時長 {duration}',
    recordCancelled: '↩️ {mode}已取消（未接通）',
    errRouteMissingWsAddr: 'WuKongIM /route 未回傳 ws_addr',
    errSessionNotFound: '示範工作階段不存在或已過期，請點擊「重設示範」重新開始',
    errInvalidToken: '工作階段憑證無效',
    errOriginNotAllowed: '拒絕跨來源請求',
    errRequestTooLarge: '請求主體過大',
    errInvalidJson: '無效的 JSON 請求主體',
    errNotFound: '介面不存在',
    errInternal: '伺服器內部錯誤',
  },
  ja: {
    aliceLabel: '発信者 Alice',
    bobPhoneLabel: 'Bob スマホ',
    bobPcLabel: 'Bob PC',
    devicePhone: 'スマホ',
    devicePc: 'PC',
    modeVoiceCall: '音声通話',
    modeVideoCall: 'ビデオ通話',
    recordMissedOffline: '📵 不在着信（{mode}・相手全端末オフライン）',
    recordRejected: '🚫 {mode}は相手の{device}で拒否されました',
    recordCompleted: '✅ {mode}終了 · 通話時間 {duration}',
    recordCancelled: '↩️ {mode}をキャンセル（未応答）',
    errRouteMissingWsAddr: 'WuKongIM /route が ws_addr を返しませんでした',
    errSessionNotFound: 'デモセッションが見つからないか期限切れです。「デモをリセット」をクリックしてください。',
    errInvalidToken: 'セッション認証トークンが無効です',
    errOriginNotAllowed: 'クロスオリジンリクエストは許可されていません',
    errRequestTooLarge: 'リクエストボディが大きすぎます',
    errInvalidJson: '無効な JSON リクエストです',
    errNotFound: 'エンドポイントが見つかりません',
    errInternal: 'サーバー内部エラー',
  },
  ko: {
    aliceLabel: '발신자 Alice',
    bobPhoneLabel: 'Bob 휴대폰',
    bobPcLabel: 'Bob PC',
    devicePhone: '휴대폰',
    devicePc: 'PC',
    modeVoiceCall: '음성 통화',
    modeVideoCall: '영상 통화',
    recordMissedOffline: '📵 부재중 {mode} (상대방 모든 기기 오프라인)',
    recordRejected: '🚫 상대방 {device}에서 {mode} 거절됨',
    recordCompleted: '✅ {mode} 종료 · 통화 시간 {duration}',
    recordCancelled: '↩️ {mode} 취소됨 (미응답)',
    errRouteMissingWsAddr: 'WuKongIM /route에서 ws_addr를 반환하지 않았습니다',
    errSessionNotFound: '데모 세션이 없거나 만료되었습니다. "데모 초기화"를 클릭해 다시 시작하세요.',
    errInvalidToken: '유효하지 않은 세션 토큰입니다',
    errOriginNotAllowed: '교차 출처 요청이 허용되지 않습니다',
    errRequestTooLarge: '요청 본문이 너무 큽니다',
    errInvalidJson: '올바르지 않은 JSON 요청 본문입니다',
    errNotFound: '엔드포인트를 찾을 수 없습니다',
    errInternal: '서버 내부 오류',
  },
  es: {
    aliceLabel: 'Llamante Alice',
    bobPhoneLabel: 'Teléfono de Bob',
    bobPcLabel: 'PC de Bob',
    devicePhone: 'Teléfono',
    devicePc: 'PC',
    modeVoiceCall: 'Llamada de voz',
    modeVideoCall: 'Videollamada',
    recordMissedOffline: '📵 {mode} perdida (todos los dispositivos sin conexión)',
    recordRejected: '🚫 {mode} rechazada en {device}',
    recordCompleted: '✅ {mode} finalizada · Duración {duration}',
    recordCancelled: '↩️ {mode} cancelada (sin respuesta)',
    errRouteMissingWsAddr: 'WuKongIM /route no devolvió ws_addr',
    errSessionNotFound: 'Sesión de demostración no encontrada o expirada. Haz clic en «Reiniciar demo» para empezar de nuevo.',
    errInvalidToken: 'Token de sesión no válido',
    errOriginNotAllowed: 'Solicitud de origen cruzado no permitida',
    errRequestTooLarge: 'El cuerpo de la solicitud es demasiado grande',
    errInvalidJson: 'Cuerpo JSON no válido',
    errNotFound: 'Endpoint no encontrado',
    errInternal: 'Error interno del servidor',
  },
  'pt-BR': {
    aliceLabel: 'Chamador Alice',
    bobPhoneLabel: 'Celular de Bob',
    bobPcLabel: 'PC de Bob',
    devicePhone: 'Celular',
    devicePc: 'PC',
    modeVoiceCall: 'Chamada de voz',
    modeVideoCall: 'Videochamada',
    recordMissedOffline: '📵 {mode} perdida (todos os dispositivos offline)',
    recordRejected: '🚫 {mode} recusada no {device}',
    recordCompleted: '✅ {mode} encerrada · Duração {duration}',
    recordCancelled: '↩️ {mode} cancelada (não atendida)',
    errRouteMissingWsAddr: 'WuKongIM /route não retornou ws_addr',
    errSessionNotFound: 'Sessão de demonstração não encontrada ou expirada. Clique em "Reiniciar demo" para recomeçar.',
    errInvalidToken: 'Token de sessão inválido',
    errOriginNotAllowed: 'Requisição entre origens não permitida',
    errRequestTooLarge: 'Corpo da requisição muito grande',
    errInvalidJson: 'Corpo JSON inválido',
    errNotFound: 'Endpoint não encontrado',
    errInternal: 'Erro interno do servidor',
  },
  ru: {
    aliceLabel: 'Абонент Alice',
    bobPhoneLabel: 'Телефон Bob',
    bobPcLabel: 'ПК Bob',
    devicePhone: 'Телефон',
    devicePc: 'ПК',
    modeVoiceCall: 'Аудиозвонок',
    modeVideoCall: 'Видеозвонок',
    recordMissedOffline: '📵 Пропущен: {mode} (все устройства офлайн)',
    recordRejected: '🚫 {mode} отклонён ({device})',
    recordCompleted: '✅ {mode} завершён · {duration}',
    recordCancelled: '↩️ {mode} отменён (без ответа)',
    errRouteMissingWsAddr: 'WuKongIM /route не вернул ws_addr',
    errSessionNotFound: 'Демо-сессия не найдена или истекла. Нажмите «Сбросить демо», чтобы начать заново.',
    errInvalidToken: 'Недействительный токен сессии',
    errOriginNotAllowed: 'Междоменный запрос запрещён',
    errRequestTooLarge: 'Тело запроса слишком велико',
    errInvalidJson: 'Некорректный JSON в теле запроса',
    errNotFound: 'Конечная точка не найдена',
    errInternal: 'Внутренняя ошибка сервера',
  },
};

export function t(locale, key, params) {
  const normalized = normalizeLocale(locale) || 'en';
  const table = MESSAGES[normalized] || MESSAGES.en;
  const template = table[key] ?? MESSAGES.en[key] ?? String(key);
  if (!params) return template;
  return template.replace(/\{(\w+)\}/g, (match, name) => (
    Object.prototype.hasOwnProperty.call(params, name) ? String(params[name]) : match
  ));
}
