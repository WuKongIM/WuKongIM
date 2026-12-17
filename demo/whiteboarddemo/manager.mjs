import { randomBytes, timingSafeEqual } from 'node:crypto';
import { normalizeLocale, t } from './i18n.mjs';

const IDLE_TTL_MS = 30 * 60 * 1000;
const REAP_INTERVAL_MS = 60 * 1000;
const MAX_SESSIONS = 32;

function randomId(bytes = 6) {
  return randomBytes(bytes).toString('hex');
}

function safeEqual(a, b) {
  const left = Buffer.from(String(a || ''));
  const right = Buffer.from(String(b || ''));
  if (left.length !== right.length || left.length === 0) return false;
  return timingSafeEqual(left, right);
}

function decodeBase64JSON(raw) {
  if (!raw || typeof raw !== 'string') return {};
  try {
    return JSON.parse(Buffer.from(raw, 'base64').toString('utf8'));
  } catch {
    return { raw: String(raw) };
  }
}

export class WhiteboardManager {
  constructor({ apiUrl, wsUrl = '' }) {
    this.apiUrl = apiUrl.replace(/\/+$/, '');
    this.wsUrl = wsUrl;
    this.sessions = new Map();
    this.reapTimer = setInterval(() => this.reapExpired(), REAP_INTERVAL_MS);
    this.reapTimer.unref();
  }

  async apiJSON(path, opts = {}) {
    const res = await fetch(`${this.apiUrl}${path}`, {
      method: opts.method || 'GET',
      headers: opts.body !== undefined ? { 'Content-Type': 'application/json' } : {},
      body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
      signal: AbortSignal.timeout(opts.timeoutMs || 8000),
    });
    const text = await res.text();
    let data = {};
    if (text) {
      try {
        data = JSON.parse(text);
      } catch {
        data = { raw: text };
      }
    }
    if (!res.ok) {
      const err = new Error(`WuKongIM ${path} HTTP ${res.status}: ${data.msg || data.code || data.raw || res.statusText}`);
      err.status = res.status;
      throw err;
    }
    return data;
  }

  async checkReady() {
    try {
      const data = await this.apiJSON('/readyz', { timeoutMs: 2500 });
      return data.ready === true;
    } catch {
      return false;
    }
  }

  async discoverWsUrl(uid, lang = 'en') {
    if (this.wsUrl) return this.wsUrl;
    const route = await this.apiJSON(`/route?uid=${encodeURIComponent(uid)}`);
    const raw = String(route.ws_addr || '');
    if (!raw) throw new Error(t(lang, 'errRouteMissingWsAddr'));
    return raw.startsWith('ws://') || raw.startsWith('wss://') ? raw : `ws://${raw}`;
  }

  async registerToken({ uid, token, deviceFlag, deviceId }) {
    await this.apiJSON('/user/token', {
      method: 'POST',
      body: {
        uid,
        token,
        device_flag: deviceFlag,
        device_level: 1,
        device_id: deviceId,
      },
    });
  }

  setSessionLang(session, lang) {
    const normalized = normalizeLocale(lang);
    if (!session || !normalized) return session?.lang || 'en';
    session.lang = normalized;
    session.alice.label = t(normalized, 'aliceLabel');
    session.bob.label = t(normalized, 'bobLabel');
    return normalized;
  }

  async createSession(lang = 'en') {
    const sessionLang = normalizeLocale(lang) || 'en';
    this.reapExpired();
    if (this.sessions.size >= MAX_SESSIONS) {
      const oldest = [...this.sessions.values()].sort((a, b) => a.lastUsedAt - b.lastUsedAt)[0];
      if (oldest) this.sessions.delete(oldest.id);
    }

    const id = randomId(5);
    const sessionToken = randomId(16);
    const channelId = `wb-room-${id}`;
    const alice = {
      uid: `wb-alice-${id}`,
      label: t(sessionLang, 'aliceLabel'),
      color: '#14533c',
      deviceId: `wb-dev-alice-${id}`,
      deviceFlag: 1,
      token: `tok-wb-alice-${randomId(10)}`,
    };
    const bob = {
      uid: `wb-bob-${id}`,
      label: t(sessionLang, 'bobLabel'),
      color: '#1d4ed8',
      deviceId: `wb-dev-bob-${id}`,
      deviceFlag: 1,
      token: `tok-wb-bob-${randomId(10)}`,
    };

    await Promise.all([
      this.registerToken(alice),
      this.registerToken(bob),
    ]);

    await this.apiJSON('/channel', {
      method: 'POST',
      body: {
        channel_id: channelId,
        channel_type: 2,
        subscribers: [alice.uid, bob.uid],
      },
    });

    const wsUrl = await this.discoverWsUrl(alice.uid, sessionLang);
    const session = {
      id,
      lang: sessionLang,
      sessionToken,
      wsUrl,
      channelId,
      channelType: 2,
      alice,
      bob,
      createdAt: Date.now(),
      lastUsedAt: Date.now(),
    };
    this.sessions.set(id, session);
    return {
      sessionId: session.id,
      sessionToken: session.sessionToken,
      wsUrl: session.wsUrl,
      channelId: session.channelId,
      channelType: session.channelType,
      alice: session.alice,
      bob: session.bob,
    };
  }

  getAuthorizedSession(sessionId, sessionToken, { lang = 'en', explicitLang = null } = {}) {
    const requestedLang = normalizeLocale(explicitLang);
    const fallbackLang = requestedLang || normalizeLocale(lang) || 'en';
    const s = this.sessions.get(sessionId);
    if (!s) {
      const err = new Error(t(fallbackLang, 'errSessionNotFound'));
      err.status = 404;
      throw err;
    }
    if (!safeEqual(s.sessionToken, sessionToken)) {
      const err = new Error(t(requestedLang || s.lang || fallbackLang, 'errUnauthorized'));
      err.status = 401;
      throw err;
    }
    if (requestedLang) {
      this.setSessionLang(s, requestedLang);
    }
    s.lastUsedAt = Date.now();
    return s;
  }

  async syncOps(sessionId, sessionToken, { loginRole = 'bob', startSeq = 0, limit = 200, lang = 'en', explicitLang = null } = {}) {
    const s = this.getAuthorizedSession(sessionId, sessionToken, { lang, explicitLang });
    const loginUid = loginRole === 'alice' ? s.alice.uid : s.bob.uid;
    const boundedLimit = Math.min(200, Math.max(1, Number(limit || 200)));
    const raw = await this.apiJSON('/channel/messagesync', {
      method: 'POST',
      body: {
        login_uid: loginUid,
        channel_id: s.channelId,
        channel_type: s.channelType,
        start_message_seq: Math.max(0, Number(startSeq || 0)),
        end_message_seq: 0,
        limit: boundedLimit,
        pull_mode: 1,
      },
    });
    const list = Array.isArray(raw.messages) ? raw.messages : [];
    const ops = list.map((m) => ({
      messageId: String(m.message_id || ''),
      messageSeq: Number(m.message_seq || 0),
      clientMsgNo: String(m.client_msg_no || ''),
      fromUid: String(m.from_uid || ''),
      timestamp: Number(m.timestamp || 0),
      payload: decodeBase64JSON(m.payload),
    }));
    const maxSeq = ops.reduce((acc, item) => Math.max(acc, item.messageSeq), Number(startSeq || 0));
    return {
      loginUid,
      channelId: s.channelId,
      count: ops.length,
      maxSeq,
      ops,
    };
  }

  async sendOp(sessionId, sessionToken, { actor = 'alice', noPersist = false, payload, lang = 'en', explicitLang = null } = {}) {
    const s = this.getAuthorizedSession(sessionId, sessionToken, { lang, explicitLang });
    if (!payload || typeof payload !== 'object') {
      const err = new Error(t(s.lang, 'errPayloadMustBeObject'));
      err.status = 400;
      throw err;
    }
    const sender = actor === 'bob' ? s.bob : s.alice;
    const clientMsgNo = `wb-http-${randomId(6)}`;
    const encoded = Buffer.from(JSON.stringify(payload), 'utf8').toString('base64');
    const resp = await this.apiJSON('/message/send', {
      method: 'POST',
      body: {
        from_uid: sender.uid,
        channel_id: s.channelId,
        channel_type: s.channelType,
        client_msg_no: clientMsgNo,
        payload: encoded,
        header: {
          no_persist: noPersist ? 1 : 0,
          red_dot: 0,
          sync_once: 0,
        },
        no_persist: noPersist ? 1 : 0,
      },
    });
    return {
      actor,
      fromUid: sender.uid,
      noPersist: Boolean(noPersist),
      clientMsgNo,
      messageId: String(resp.message_id || ''),
      messageSeq: Number(resp.message_seq || 0),
      reason: Number(resp.reason ?? 1),
    };
  }

  reapExpired() {
    const now = Date.now();
    for (const [id, s] of this.sessions.entries()) {
      if (now - s.lastUsedAt > IDLE_TTL_MS) {
        this.sessions.delete(id);
      }
    }
  }

  close() {
    clearInterval(this.reapTimer);
    this.sessions.clear();
  }
}
