import { createHmac, randomBytes, randomUUID, timingSafeEqual } from 'node:crypto';
import { gunzipSync } from 'node:zlib';
import {
  ALL_DEFAULT_REDACT_WORDS,
  ALL_DEFAULT_REJECT_WORDS,
  defaultRulesForLocale,
  normalizeLocale,
  t,
} from './i18n.mjs';

const MAX_SESSIONS = 16;
const IDLE_TTL_MS = 60 * 60 * 1000;
const MAX_EVENTS = 120;
const MAX_OUTBOX = 60;
const MAX_TIMESTAMP_SKEW_SEC = 300;
const PHONE_REGEX = /(?<!\d)(1[3-9]\d)\d{4}(\d{4})(?!\d)/g;
const INTL_PHONE_REGEX = /(?<!\d)((?:\+\d{1,3}[-\s])?\d{2,4}[-\s])\d{3,5}([-\s]\d{3,4})(?!\d)/g;

function escapeRegExp(str) {
  return String(str).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function mergeWords(primary, fallback) {
  const seen = new Set();
  const out = [];
  for (const list of [primary, fallback]) {
    if (!Array.isArray(list)) continue;
    for (const item of list) {
      const w = String(item || '').trim();
      if (!w) continue;
      const key = w.toLowerCase();
      if (seen.has(key)) continue;
      seen.add(key);
      out.push(w);
    }
  }
  return out;
}

function freshToken(prefix) {
  return `${prefix}-${randomBytes(12).toString('hex')}`;
}

function safeEqual(a, b) {
  if (typeof a !== 'string' || typeof b !== 'string' || !a || a.length !== b.length) return false;
  return timingSafeEqual(Buffer.from(a), Buffer.from(b));
}

function decodeBase64Payload(b64) {
  if (typeof b64 !== 'string' || !b64) return { parsed: null, text: '', rawUtf8: '' };
  try {
    const rawUtf8 = Buffer.from(b64, 'base64').toString('utf8');
    try {
      const parsed = JSON.parse(rawUtf8);
      if (parsed && typeof parsed === 'object' && typeof parsed.content === 'string') {
        return { parsed, text: parsed.content, rawUtf8 };
      }
      return { parsed, text: rawUtf8, rawUtf8 };
    } catch {
      return { parsed: null, text: rawUtf8, rawUtf8 };
    }
  } catch {
    return { parsed: null, text: '', rawUtf8: '' };
  }
}

function encodeUpdatedPayload(parsed, newText) {
  if (parsed && typeof parsed === 'object' && typeof parsed.content === 'string') {
    const next = { ...parsed, content: newText };
    return Buffer.from(JSON.stringify(next), 'utf8').toString('base64');
  }
  return Buffer.from(newText, 'utf8').toString('base64');
}

function cleanWordList(list) {
  if (!Array.isArray(list)) return [];
  const seen = new Set();
  const out = [];
  for (const item of list) {
    const w = String(item || '').trim().slice(0, 64);
    if (!w || seen.has(w)) continue;
    seen.add(w);
    out.push(w);
    if (out.length >= 20) break;
  }
  return out;
}

export class WebhookDemoManager {
  constructor({ apiUrl, webhookSecret = '' }) {
    this.apiUrl = apiUrl.replace(/\/+$/, '');
    this.webhookSecret = String(webhookSecret || '');
    this.sessions = new Map();
    this.sessionsByChannel = new Map();
    this.sessionsByUid = new Map();
    this.eventSeq = 0;
    this.reapTimer = setInterval(() => this.reapExpired(), 60_000);
    this.reapTimer.unref();
  }

  async apiJSON(path, { method = 'POST', body } = {}) {
    const res = await fetch(`${this.apiUrl}${path}`, {
      method,
      headers: body !== undefined ? { 'Content-Type': 'application/json' } : undefined,
      body: body !== undefined ? JSON.stringify(body) : undefined,
      signal: AbortSignal.timeout(10_000),
    });
    const text = await res.text();
    let parsed = null;
    try { parsed = text ? JSON.parse(text) : null; } catch {}
    if (!res.ok) {
      const detail = parsed?.msg || parsed?.error || text.slice(0, 200) || `HTTP ${res.status}`;
      const err = new Error(`${method} ${path} failed: ${detail}`);
      err.status = res.status;
      throw err;
    }
    return parsed;
  }

  async resolveWsUrl(uid, locale = 'en') {
    const route = await this.apiJSON(`/route?uid=${encodeURIComponent(uid)}`, { method: 'GET' });
    const wsUrl = route?.wss_addr || route?.ws_addr || '';
    if (!wsUrl) throw new Error(t(locale, 'errRouteMissing'));
    return wsUrl;
  }

  verifySignature(rawBuf, headers) {
    const ts = String(headers['x-wk-timestamp'] || '').trim();
    const sig = String(headers['x-wk-signature'] || '').trim();
    if (!this.webhookSecret) {
      return {
        enforced: false,
        valid: true,
        timestamp: ts,
        signaturePreview: sig ? sig.slice(0, 22) + '…' : 'unsigned',
        reason: 'secret_not_configured',
      };
    }
    if (!ts || !sig || !/^\d+$/.test(ts)) {
      return { enforced: true, valid: false, timestamp: ts, signaturePreview: sig.slice(0, 22), reason: 'missing_signature_headers' };
    }
    const unixSec = Number(ts);
    const nowSec = Math.floor(Date.now() / 1000);
    if (Math.abs(nowSec - unixSec) > MAX_TIMESTAMP_SKEW_SEC) {
      return { enforced: true, valid: false, timestamp: ts, signaturePreview: sig.slice(0, 22), reason: 'timestamp_out_of_window' };
    }
    const mac = createHmac('sha256', this.webhookSecret);
    mac.update(ts);
    mac.update('.');
    mac.update(rawBuf);
    const expected = `sha256=${mac.digest('hex')}`;
    const valid = safeEqual(sig, expected);
    return {
      enforced: true,
      valid,
      timestamp: ts,
      signaturePreview: `${sig.slice(0, 18)}…${sig.slice(-6)}`,
      reason: valid ? 'verified' : 'signature_mismatch',
    };
  }

  async createSession(locale = 'en') {
    this.reapExpired();
    if (this.sessions.size >= MAX_SESSIONS) {
      const oldest = [...this.sessions.values()].sort((a, b) => a.lastUsedAt - b.lastUsedAt)[0];
      if (oldest) this.removeSession(oldest.id);
    }

    const lang = normalizeLocale(locale) || 'en';
    const short = randomUUID().slice(0, 8);
    const id = `wh-${short}`;
    const sessionToken = freshToken('whs');
    const channelId = `whdemo-${short}`;

    const alice = {
      uid: `wh-alice-${short}`,
      label: t(lang, 'aliceLabel'),
      deviceId: `wh-alice-web-${short}`,
      deviceFlag: 1,
      token: freshToken('wha'),
    };
    const bob = {
      uid: `wh-bob-${short}`,
      label: t(lang, 'bobLabel'),
      deviceId: `wh-bob-web-${short}`,
      deviceFlag: 1,
      token: freshToken('whb'),
    };

    const wsUrl = await this.resolveWsUrl(alice.uid, lang);

    for (const user of [alice, bob]) {
      await this.apiJSON('/user/token', {
        method: 'POST',
        body: {
          uid: user.uid,
          token: user.token,
          device_flag: user.deviceFlag,
          device_level: 0,
          device_id: user.deviceId,
        },
      });
    }

    await this.apiJSON('/channel', {
      method: 'POST',
      body: {
        channel_id: channelId,
        channel_type: 2,
        reset: 1,
        subscribers: [alice.uid, bob.uid],
      },
    });

    const defaults = defaultRulesForLocale(lang);
    const session = {
      id,
      lang,
      rulesCustomized: false,
      sessionToken,
      channelId,
      wsUrl,
      alice,
      bob,
      rules: {
        redactPhones: true,
        redactWords: defaults.redactWords,
        rejectWords: defaults.rejectWords,
        rejectCode: 200,
        simulateDelayMs: 0,
      },
      events: [],
      outbox: [],
      outboxKeys: new Set(),
      sseClients: new Set(),
      createdAt: Date.now(),
      lastUsedAt: Date.now(),
    };

    this.sessions.set(id, session);
    this.sessionsByChannel.set(channelId, session);
    this.sessionsByUid.set(alice.uid, session);
    this.sessionsByUid.set(bob.uid, session);

    return this.publicBootstrap(session);
  }

  setSessionLocale(session, locale) {
    const lang = normalizeLocale(locale);
    if (!lang || session.lang === lang) return false;
    session.lang = lang;
    session.alice.label = t(lang, 'aliceLabel');
    session.bob.label = t(lang, 'bobLabel');
    if (!session.rulesCustomized) {
      const defaults = defaultRulesForLocale(lang);
      session.rules = {
        ...session.rules,
        redactWords: defaults.redactWords,
        rejectWords: defaults.rejectWords,
      };
      this.broadcast(session, 'rules', session.rules);
    }
    return true;
  }

  publicBootstrap(session) {
    return {
      sessionId: session.id,
      sessionToken: session.sessionToken,
      channelId: session.channelId,
      channelType: 2,
      wsUrl: session.wsUrl,
      hmacEnabled: Boolean(this.webhookSecret),
      lang: session.lang,
      alice: { ...session.alice },
      bob: { ...session.bob },
      rules: { ...session.rules },
    };
  }

  getAuthorizedSession(sessionId, tokenCandidate, locale = 'en') {
    const lang = normalizeLocale(locale) || 'en';
    const session = this.sessions.get(sessionId);
    if (!session) {
      const err = new Error(t(lang, 'errSessionNotFound'));
      err.status = 404;
      throw err;
    }
    const raw = String(tokenCandidate || '');
    const token = raw.startsWith('Bearer ') ? raw.slice(7).trim() : raw.trim();
    if (!safeEqual(token, session.sessionToken)) {
      const err = new Error(t(lang, 'errUnauthorized'));
      err.status = 401;
      throw err;
    }
    session.lastUsedAt = Date.now();
    return session;
  }

  getState(session) {
    return {
      sessionId: session.id,
      channelId: session.channelId,
      hmacEnabled: Boolean(this.webhookSecret),
      lang: session.lang,
      rules: { ...session.rules },
      events: session.events,
      outbox: session.outbox,
    };
  }

  updateRules(session, input, locale) {
    const lang = normalizeLocale(locale) || session.lang || 'en';
    const next = { ...session.rules };
    let customizedWords = false;
    if (typeof input?.redactPhones === 'boolean') next.redactPhones = input.redactPhones;
    if (Array.isArray(input?.redactWords)) {
      next.redactWords = cleanWordList(input.redactWords);
      customizedWords = true;
    }
    if (Array.isArray(input?.rejectWords)) {
      next.rejectWords = cleanWordList(input.rejectWords);
      customizedWords = true;
    }
    if (input?.rejectCode !== undefined) {
      const code = Number(input.rejectCode);
      if (!Number.isInteger(code) || code < 128 || code > 255) {
        const err = new Error(t(lang, 'errRejectCodeRange'));
        err.status = 400;
        throw err;
      }
      next.rejectCode = code;
    }
    if (input?.simulateDelayMs !== undefined) {
      const delay = Number(input.simulateDelayMs);
      if (!Number.isFinite(delay) || delay < 0 || delay > 800) {
        const err = new Error(t(lang, 'errSimulateDelayRange'));
        err.status = 400;
        throw err;
      }
      next.simulateDelayMs = Math.round(delay);
    }
    if (customizedWords) session.rulesCustomized = true;
    session.rules = next;
    this.broadcast(session, 'rules', next);
    return { ok: true, rules: next };
  }

  ackOutbox(session, outboxId) {
    let changed = false;
    if (outboxId === 'all') {
      for (const item of session.outbox) {
        if (item.status !== 'opened_and_recovered') {
          item.status = 'opened_and_recovered';
          item.recoveredAt = Date.now();
          changed = true;
        }
      }
    } else {
      const item = session.outbox.find((o) => o.id === outboxId);
      if (item && item.status !== 'opened_and_recovered') {
        item.status = 'opened_and_recovered';
        item.recoveredAt = Date.now();
        changed = true;
      }
    }
    if (changed) {
      this.broadcast(session, 'outbox', session.outbox);
    }
    return { ok: true, outbox: session.outbox };
  }

  async getHistory(session) {
    const res = await this.apiJSON('/channel/messagesync', {
      method: 'POST',
      body: {
        login_uid: session.bob.uid,
        channel_id: session.channelId,
        channel_type: 2,
        start_message_seq: 0,
        limit: 100,
        pull_mode: 0,
      },
    });
    const list = Array.isArray(res?.messages) ? res.messages : [];
    const messages = list.map((m) => {
      const decoded = decodeBase64Payload(m.payload);
      return {
        messageId: String(m.message_idstr || m.message_id || ''),
        messageSeq: Number(m.message_seq || 0),
        clientMsgNo: String(m.client_msg_no || ''),
        fromUid: String(m.from_uid || ''),
        timestamp: Number(m.timestamp || 0),
        content: decoded.text,
      };
    }).sort((a, b) => a.messageSeq - b.messageSeq);
    return { channelId: session.channelId, count: messages.length, messages };
  }

  pushEvent(session, record) {
    const item = {
      id: `ev-${++this.eventSeq}`,
      receivedAt: Date.now(),
      ...record,
    };
    session.events.unshift(item);
    if (session.events.length > MAX_EVENTS) session.events.length = MAX_EVENTS;
    this.broadcast(session, 'event', item);
    return item;
  }

  broadcast(session, eventName, data) {
    if (session.sseClients.size === 0) return;
    const frame = `event: ${eventName}\ndata: ${JSON.stringify(data)}\n\n`;
    for (const res of session.sseClients) {
      try { res.write(frame); } catch { session.sseClients.delete(res); }
    }
  }

  subscribeSSE(session, res) {
    res.writeHead(200, {
      'Content-Type': 'text/event-stream; charset=utf-8',
      'Cache-Control': 'no-cache, no-transform',
      Connection: 'keep-alive',
      'X-Accel-Buffering': 'no',
      'X-Content-Type-Options': 'nosniff',
    });
    res.write(`event: snapshot\ndata: ${JSON.stringify(this.getState(session))}\n\n`);
    session.sseClients.add(res);
    const keepalive = setInterval(() => {
      try { res.write(': ping\n\n'); } catch {}
    }, 20_000);
    keepalive.unref();
    res.on('close', () => {
      clearInterval(keepalive);
      session.sseClients.delete(res);
    });
  }

  async handleBeforeSend(rawBuf, headers) {
    const start = performance.now();
    const sig = this.verifySignature(rawBuf, headers);
    if (sig.enforced && !sig.valid) {
      const err = new Error(`invalid_signature:${sig.reason}`);
      err.status = 401;
      throw err;
    }

    let reqBody;
    try {
      reqBody = JSON.parse(rawBuf.toString('utf8'));
    } catch {
      const err = new Error('invalid_json');
      err.status = 400;
      throw err;
    }

    const channelId = String(reqBody.channel_id || '');
    const session = this.sessionsByChannel.get(channelId);
    if (!session) {
      // Fast pass-through for all other demos / channels sharing this cluster.
      return { allow: true };
    }

    if (session.rules.simulateDelayMs > 0) {
      await new Promise((r) => setTimeout(r, session.rules.simulateDelayMs));
    }

    const decoded = decodeBase64Payload(reqBody.payload);
    const originalText = decoded.text;
    const originalLower = originalText.toLowerCase();
    const lang = session.lang || 'en';

    // 1. Check reject rules (include all built-in locale defaults until user customizes rules)
    const rejectPool = session.rulesCustomized
      ? session.rules.rejectWords
      : mergeWords(session.rules.rejectWords, ALL_DEFAULT_REJECT_WORDS);
    const matchedReject = rejectPool.find((w) => w && originalLower.includes(w.toLowerCase()));
    if (matchedReject) {
      const decision = { allow: false, reason_code: session.rules.rejectCode };
      const latencyMs = Math.round((performance.now() - start) * 10) / 10;
      this.pushEvent(session, {
        event: 'msg.before_send',
        decision: `REJECT(${session.rules.rejectCode})`,
        tone: 'danger',
        signatureValid: sig.valid,
        signaturePreview: sig.signaturePreview,
        timestamp: sig.timestamp,
        latencyMs,
        summary: t(lang, 'summaryReject', { word: matchedReject, code: session.rules.rejectCode }),
        detail: {
          from_uid: reqBody.from_uid,
          channel_id: channelId,
          client_msg_no: reqBody.client_msg_no,
          original_text: originalText,
          matched_rule: matchedReject,
          response: decision,
        },
      });
      return decision;
    }

    // 2. Check redact/rewrite rules
    let rewritten = originalText;
    const hitRedactions = [];
    let hitPhone = false;
    const hitWords = [];
    if (session.rules.redactPhones) {
      const beforePhone = rewritten;
      PHONE_REGEX.lastIndex = 0;
      rewritten = rewritten.replace(PHONE_REGEX, '$1****$2');
      INTL_PHONE_REGEX.lastIndex = 0;
      rewritten = rewritten.replace(INTL_PHONE_REGEX, '$1****$2');
      if (rewritten !== beforePhone) {
        hitPhone = true;
        hitRedactions.push(t(lang, 'redactPhoneTag'));
      }
    }
    const redactPool = session.rulesCustomized
      ? session.rules.redactWords
      : mergeWords(session.rules.redactWords, ALL_DEFAULT_REDACT_WORDS);
    for (const w of redactPool) {
      if (!w) continue;
      const re = new RegExp(escapeRegExp(w), 'gi');
      if (re.test(rewritten)) {
        re.lastIndex = 0;
        rewritten = rewritten.replace(re, '***');
        hitWords.push(w);
        hitRedactions.push(t(lang, 'redactKeywordTag', { word: w }));
      }
    }

    if (rewritten !== originalText) {
      const updatedPayload = encodeUpdatedPayload(decoded.parsed, rewritten);
      const decision = { allow: true, payload: updatedPayload };
      const latencyMs = Math.round((performance.now() - start) * 10) / 10;
      this.pushEvent(session, {
        event: 'msg.before_send',
        decision: 'REWRITE',
        tone: 'warn',
        signatureValid: sig.valid,
        signaturePreview: sig.signaturePreview,
        timestamp: sig.timestamp,
        latencyMs,
        summary: t(lang, 'summaryRewrite', {
          reasons: hitRedactions.join(t(lang, 'listSeparator')),
          original: originalText,
          rewritten,
        }),
        detail: {
          from_uid: reqBody.from_uid,
          channel_id: channelId,
          client_msg_no: reqBody.client_msg_no,
          original_text: originalText,
          rewritten_text: rewritten,
          hit_phone: hitPhone,
          hit_words: hitWords,
          response: { allow: true, payload: `<base64 ${updatedPayload.length} chars>` },
        },
      });
      return decision;
    }

    // 3. Clean allow
    const decision = { allow: true };
    const latencyMs = Math.round((performance.now() - start) * 10) / 10;
    this.pushEvent(session, {
      event: 'msg.before_send',
      decision: 'ALLOW',
      tone: 'ok',
      signatureValid: sig.valid,
      signaturePreview: sig.signaturePreview,
      timestamp: sig.timestamp,
      latencyMs,
      summary: t(lang, 'summaryAllow', { text: originalText.slice(0, 48) }),
      detail: {
        from_uid: reqBody.from_uid,
        channel_id: channelId,
        client_msg_no: reqBody.client_msg_no,
        original_text: originalText,
        response: decision,
      },
    });
    return decision;
  }

  handleAsyncWebhook(eventName, rawBuf, headers) {
    const start = performance.now();
    const sig = this.verifySignature(rawBuf, headers);
    if (sig.enforced && !sig.valid) {
      const err = new Error(`invalid_signature:${sig.reason}`);
      err.status = 401;
      throw err;
    }

    let payload;
    try {
      payload = JSON.parse(rawBuf.toString('utf8'));
    } catch {
      const err = new Error('invalid_json');
      err.status = 400;
      throw err;
    }
    const latencyMs = Math.round((performance.now() - start) * 10) / 10;

    if (eventName === 'msg.notify' && Array.isArray(payload)) {
      for (const msg of payload) {
        const session = this.sessionsByChannel.get(String(msg.channel_id || ''));
        if (!session) continue;
        const decoded = decodeBase64Payload(msg.payload);
        this.pushEvent(session, {
          event: 'msg.notify',
          decision: 'COMMITTED',
          tone: 'ok',
          signatureValid: sig.valid,
          signaturePreview: sig.signaturePreview,
          timestamp: sig.timestamp,
          latencyMs,
          summary: t(session.lang, 'summaryNotify', {
            seq: msg.message_seq,
            fromUid: msg.from_uid,
            text: decoded.text.slice(0, 48),
          }),
          detail: {
            message_id: String(msg.message_idstr || msg.message_id || ''),
            message_seq: Number(msg.message_seq || 0),
            client_msg_no: msg.client_msg_no,
            from_uid: msg.from_uid,
            channel_id: msg.channel_id,
            content: decoded.text,
          },
        });
      }
      return { ok: true };
    }

    if (eventName === 'msg.offline' && payload && typeof payload === 'object') {
      const session = this.sessionsByChannel.get(String(payload.channel_id || ''));
      if (!session) return { ok: true };

      let toUids = Array.isArray(payload.to_uids) ? payload.to_uids.map(String) : [];
      if (payload.compress === 'gzip' && typeof payload.compress_to_uids === 'string') {
        try {
          const unzipped = gunzipSync(Buffer.from(payload.compress_to_uids, 'base64')).toString('utf8');
          const parsedUids = JSON.parse(unzipped);
          if (Array.isArray(parsedUids)) toUids = parsedUids.map(String);
        } catch {}
      }

      const decoded = decodeBase64Payload(payload.payload);
      const msgId = String(payload.message_idstr || payload.message_id || '');
      const fromUid = String(payload.from_uid || '');
      const newlyQueued = [];
      const deduplicated = [];

      for (const uid of toUids) {
        if (!uid || uid === fromUid) continue;
        const idempotencyKey = `msg.offline:${msgId}:${uid}`;
        if (session.outboxKeys.has(idempotencyKey)) {
          deduplicated.push(uid);
          continue;
        }
        session.outboxKeys.add(idempotencyKey);
        const item = {
          id: `push-${randomUUID().slice(0, 8)}`,
          idempotencyKey,
          uid,
          messageId: msgId,
          messageSeq: Number(payload.message_seq || 0),
          fromUid,
          preview: decoded.text.slice(0, 80),
          status: 'dispatched_mock_push',
          createdAt: Date.now(),
        };
        session.outbox.unshift(item);
        if (session.outbox.length > MAX_OUTBOX) session.outbox.length = MAX_OUTBOX;
        newlyQueued.push(uid);
      }

      if (newlyQueued.length > 0) {
        this.broadcast(session, 'outbox', session.outbox);
      }

      this.pushEvent(session, {
        event: 'msg.offline',
        decision: newlyQueued.length > 0 ? 'OUTBOX' : 'DEDUPED',
        tone: newlyQueued.length > 0 ? 'blue' : 'info',
        signatureValid: sig.valid,
        signaturePreview: sig.signaturePreview,
        timestamp: sig.timestamp,
        latencyMs,
        summary: newlyQueued.length > 0
          ? t(session.lang, 'summaryOfflineQueued', {
              uids: newlyQueued.join(', '),
              text: decoded.text.slice(0, 36),
            })
          : t(session.lang, 'summaryOfflineDeduped', {
              uids: deduplicated.join(', '),
            }),
        detail: {
          message_id: msgId,
          message_seq: Number(payload.message_seq || 0),
          from_uid: fromUid,
          to_uids: toUids,
          newly_queued: newlyQueued,
          deduplicated,
          content: decoded.text,
        },
      });
      return { ok: true };
    }

    if (eventName === 'user.session.status' && Array.isArray(payload)) {
      for (const st of payload) {
        const uid = String(st.uid || '');
        const session = this.sessionsByUid.get(uid);
        if (!session) continue;
        const online = Boolean(st.online);
        this.pushEvent(session, {
          event: 'user.session.status',
          decision: online ? 'ONLINE' : 'OFFLINE',
          tone: online ? 'ok' : 'warn',
          signatureValid: sig.valid,
          signaturePreview: sig.signaturePreview,
          timestamp: sig.timestamp,
          latencyMs,
          summary: online
            ? t(session.lang, 'summarySessionOnline', {
                uid,
                deviceId: st.device_id,
                total: st.total_online_count,
              })
            : t(session.lang, 'summarySessionOffline', {
                uid,
                reason: st.close_reason || 'closed',
                total: st.total_online_count,
              }),
          detail: st,
        });
      }
      return { ok: true };
    }

    return { ok: true };
  }

  deleteSession(sessionId, authHeader, locale = 'en') {
    const session = this.getAuthorizedSession(sessionId, authHeader, locale);
    this.removeSession(session.id);
    return { ok: true };
  }

  removeSession(id) {
    const session = this.sessions.get(id);
    if (!session) return;
    for (const res of session.sseClients) {
      try { res.end(); } catch {}
    }
    session.sseClients.clear();
    this.sessions.delete(id);
    this.sessionsByChannel.delete(session.channelId);
    this.sessionsByUid.delete(session.alice.uid);
    this.sessionsByUid.delete(session.bob.uid);
  }

  reapExpired() {
    const now = Date.now();
    for (const [id, session] of this.sessions.entries()) {
      if (now - session.lastUsedAt > IDLE_TTL_MS) {
        this.removeSession(id);
      }
    }
  }

  close() {
    clearInterval(this.reapTimer);
    for (const id of [...this.sessions.keys()]) this.removeSession(id);
  }
}
