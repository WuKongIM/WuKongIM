import { randomBytes, randomUUID, timingSafeEqual } from 'node:crypto';
import { getDeviceCopy, getPeerLabel, normalizeLocale, t } from './i18n.mjs';

const MAX_SESSIONS = 16;
const IDLE_TTL_MS = 60 * 60 * 1000;

const DEVICE_BLUEPRINTS = [
  {
    key: 'app1',
    platform: 'APP',
    deviceFlag: 0,
    deviceLevel: 1,
    defaultConnect: true,
    idPrefix: 'app-iphone',
  },
  {
    key: 'app2',
    platform: 'APP',
    deviceFlag: 0,
    deviceLevel: 1,
    defaultConnect: false,
    idPrefix: 'app-pixel',
  },
  {
    key: 'pc1',
    platform: 'PC',
    deviceFlag: 2,
    deviceLevel: 1,
    defaultConnect: true,
    idPrefix: 'pc-macbook',
  },
  {
    key: 'web1',
    platform: 'WEB',
    deviceFlag: 1,
    deviceLevel: 0,
    defaultConnect: true,
    idPrefix: 'web-chrome',
  },
  {
    key: 'web2',
    platform: 'WEB',
    deviceFlag: 1,
    deviceLevel: 0,
    defaultConnect: true,
    idPrefix: 'web-safari',
  },
];

function freshToken(prefix) {
  return `${prefix}-${randomBytes(12).toString('hex')}`;
}

function safeEqual(a, b) {
  if (typeof a !== 'string' || typeof b !== 'string' || !a || a.length !== b.length) return false;
  return timingSafeEqual(Buffer.from(a), Buffer.from(b));
}

function decodeBase64Payload(b64) {
  if (typeof b64 !== 'string' || !b64) return '';
  try {
    const text = Buffer.from(b64, 'base64').toString('utf8');
    try {
      const parsed = JSON.parse(text);
      if (parsed && typeof parsed === 'object' && typeof parsed.content === 'string') {
        return parsed.content;
      }
    } catch {}
    return text;
  } catch {
    return b64;
  }
}

export class MultiDeviceManager {
  constructor({ apiUrl }) {
    this.apiUrl = apiUrl.replace(/\/+$/, '');
    this.sessions = new Map();
    this.reapTimer = setInterval(() => this.reapExpired(), 60_000);
    this.reapTimer.unref();
  }

  async apiJSON(path, { method = 'POST', body, lang = 'en' } = {}) {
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
      const err = new Error(t(lang, 'errUpstreamFailed', { method, path, detail }));
      err.status = res.status;
      throw err;
    }
    return parsed;
  }

  async resolveWsUrl(uid, lang = 'en') {
    const route = await this.apiJSON(`/route?uid=${encodeURIComponent(uid)}`, { method: 'GET', lang });
    const wsUrl = route?.wss_addr || route?.ws_addr || '';
    if (!wsUrl) throw new Error(t(lang, 'errRouteMissingWs'));
    return wsUrl;
  }

  async registerDeviceToken({ uid, token, deviceFlag, deviceLevel, deviceId, lang = 'en' }) {
    await this.apiJSON('/user/token', {
      method: 'POST',
      lang,
      body: {
        uid,
        token,
        device_flag: deviceFlag,
        device_level: deviceLevel,
        device_id: deviceId,
      },
    });
  }

  decorateDevice(dev, lang) {
    const copy = getDeviceCopy(lang, dev.key);
    return {
      ...dev,
      label: copy.label,
      roleNote: copy.roleNote,
    };
  }

  decoratePeer(peer, lang) {
    return {
      ...peer,
      label: getPeerLabel(lang),
    };
  }

  updateSessionLocale(session, explicitLang) {
    const normalized = normalizeLocale(explicitLang);
    if (normalized) {
      session.lang = normalized;
    }
    return session.lang || 'en';
  }

  async createSession(lang = 'en') {
    const locale = normalizeLocale(lang) || 'en';
    this.reapExpired();
    if (this.sessions.size >= MAX_SESSIONS) {
      const oldest = [...this.sessions.values()].sort((a, b) => a.lastUsedAt - b.lastUsedAt)[0];
      if (oldest) this.sessions.delete(oldest.id);
    }

    const short = randomUUID().slice(0, 8);
    const id = `md-${short}`;
    const sessionToken = freshToken('mds');
    const aliceUid = `md-alice-${short}`;
    const peerUid = `md-bob-${short}`;

    const wsUrl = await this.resolveWsUrl(aliceUid, locale);

    const devices = DEVICE_BLUEPRINTS.map((bp) => ({
      key: bp.key,
      platform: bp.platform,
      deviceFlag: bp.deviceFlag,
      deviceLevel: bp.deviceLevel,
      defaultConnect: bp.defaultConnect,
      deviceId: `${bp.idPrefix}-${short}`,
      token: freshToken(bp.key),
      revoked: false,
    }));

    const peer = {
      uid: peerUid,
      deviceFlag: 1,
      deviceLevel: 0,
      deviceId: `bob-web-${short}`,
      token: freshToken('bob'),
    };

    // Provision all per-device credentials BEFORE clients connect so Master credentials
    // do not schedule delayed update-token kicks during initial setup.
    for (const dev of devices) {
      await this.registerDeviceToken({
        uid: aliceUid,
        token: dev.token,
        deviceFlag: dev.deviceFlag,
        deviceLevel: dev.deviceLevel,
        deviceId: dev.deviceId,
        lang: locale,
      });
    }
    await this.registerDeviceToken({
      uid: peer.uid,
      token: peer.token,
      deviceFlag: peer.deviceFlag,
      deviceLevel: peer.deviceLevel,
      deviceId: peer.deviceId,
      lang: locale,
    });

    const session = {
      id,
      sessionToken,
      aliceUid,
      peer,
      devices,
      wsUrl,
      lang: locale,
      createdAt: Date.now(),
      lastUsedAt: Date.now(),
    };
    this.sessions.set(id, session);
    return this.publicBootstrap(session);
  }

  publicBootstrap(session) {
    const locale = session.lang || 'en';
    return {
      sessionId: session.id,
      sessionToken: session.sessionToken,
      aliceUid: session.aliceUid,
      wsUrl: session.wsUrl,
      peer: this.decoratePeer(session.peer, locale),
      devices: session.devices.map((d) => this.decorateDevice(d, locale)),
    };
  }

  getAuthorizedSession(sessionId, authHeader, lang = 'en') {
    const session = this.sessions.get(sessionId);
    if (!session) {
      const err = new Error(t(lang, 'errSessionNotFound'));
      err.status = 404;
      throw err;
    }
    const raw = String(authHeader || '');
    const token = raw.startsWith('Bearer ') ? raw.slice(7).trim() : '';
    if (!safeEqual(token, session.sessionToken)) {
      const err = new Error(t(lang, 'errUnauthorized'));
      err.status = 401;
      throw err;
    }
    session.lastUsedAt = Date.now();
    return session;
  }

  async getStatus(session, explicitLang) {
    const locale = this.updateSessionLocale(session, explicitLang);
    const [onlineRaw, convRaw, banRaw] = await Promise.all([
      this.apiJSON('/user/onlinestatus', { method: 'POST', body: [session.aliceUid], lang: locale }),
      this.apiJSON('/conversation/list', { method: 'POST', body: { uid: session.aliceUid, limit: 20 }, lang: locale }).catch(() => ({ conversations: [] })),
      this.apiJSON(`/user/send_ban?uid=${encodeURIComponent(session.aliceUid)}`, { method: 'GET', lang: locale }).catch(() => ({ data: { send_ban: 0, send_ban_version: '0' } })),
    ]);

    const online = Array.isArray(onlineRaw)
      ? onlineRaw.map((row) => ({
          uid: String(row.uid || ''),
          device_flag: Number(row.device_flag ?? 0),
          device_id: String(row.device_id || ''),
          session_id: String(row.session_id ?? ''),
          online: Number(row.online ?? 1),
        }))
      : [];

    const conversations = Array.isArray(convRaw?.conversations) ? convRaw.conversations : [];
    const peerConv = conversations.find((c) => c.channel_id === session.peer.uid && Number(c.channel_type) === 1);
    const unreadCount = Number(peerConv?.unread ?? 0);
    const readSeq = Number(peerConv?.read_seq ?? 0);

    const banData = banRaw?.data || {};
    return {
      aliceUid: session.aliceUid,
      online,
      unreadCount,
      readSeq,
      sendBan: Number(banData.send_ban ?? 0),
      sendBanVersion: String(banData.send_ban_version ?? '0'),
      devices: session.devices.map((d) => {
        const copy = getDeviceCopy(locale, d.key);
        return {
          key: d.key,
          label: copy.label,
          platform: d.platform,
          deviceFlag: d.deviceFlag,
          deviceLevel: d.deviceLevel,
          deviceId: d.deviceId,
          revoked: d.revoked,
        };
      }),
    };
  }

  async clearUnread(session, explicitLang) {
    const locale = this.updateSessionLocale(session, explicitLang);
    await this.apiJSON('/conversations/clearUnread', {
      method: 'POST',
      lang: locale,
      body: {
        uid: session.aliceUid,
        channel_id: session.peer.uid,
        channel_type: 1,
      },
    });
    return this.getStatus(session, locale);
  }

  async getHistory(session, explicitLang) {
    const locale = this.updateSessionLocale(session, explicitLang);
    const res = await this.apiJSON('/channel/messagesync', {
      method: 'POST',
      lang: locale,
      body: {
        login_uid: session.aliceUid,
        channel_id: session.peer.uid,
        channel_type: 1,
        start_message_seq: 0,
        limit: 100,
        pull_mode: 0,
      },
    });
    const list = Array.isArray(res?.messages) ? res.messages : [];
    const messages = list.map((m) => ({
      messageId: String(m.message_idstr || m.message_id || ''),
      messageSeq: Number(m.message_seq || 0),
      clientMsgNo: String(m.client_msg_no || ''),
      fromUid: String(m.from_uid || ''),
      timestamp: Number(m.timestamp || 0),
      content: decodeBase64Payload(m.payload),
    })).sort((a, b) => a.messageSeq - b.messageSeq);
    return { aliceUid: session.aliceUid, peerUid: session.peer.uid, count: messages.length, messages };
  }

  async kick(session, input, explicitLang) {
    const locale = this.updateSessionLocale(session, explicitLang);
    const mode = String(input?.mode || '');
    const reason = String(input?.reason || '').trim().slice(0, 512);
    let reasonCode = Number(input?.reasonCode ?? 12);
    if (!Number.isInteger(reasonCode) || reasonCode < 0 || reasonCode > 255) {
      const err = new Error(t(locale, 'errReasonCodeRange'));
      err.status = 400;
      throw err;
    }

    if (mode === 'session') {
      const sessionId = String(input?.sessionId || '').trim();
      if (!/^\d+$/.test(sessionId) || sessionId === '0') {
        const err = new Error(t(locale, 'errInvalidSessionId'));
        err.status = 400;
        throw err;
      }
      const effectiveReason = reason || t(locale, 'kickReasonSession');
      await this.apiJSON('/user/device_quit', {
        method: 'POST',
        lang: locale,
        body: {
          uid: session.aliceUid,
          session_id: sessionId,
          reason_code: reasonCode,
          reason: effectiveReason,
        },
      });
      return { ok: true, mode, sessionId, reasonCode, reason: effectiveReason };
    }

    if (mode === 'device') {
      const deviceKey = String(input?.deviceKey || '').trim();
      const dev = session.devices.find((d) => d.key === deviceKey);
      if (!dev) {
        const err = new Error(t(locale, 'errUnknownDeviceKey'));
        err.status = 400;
        throw err;
      }
      const effectiveReason = reason || t(locale, 'kickReasonDevice');
      await this.apiJSON('/user/device_quit', {
        method: 'POST',
        lang: locale,
        body: {
          uid: session.aliceUid,
          device_flag: dev.deviceFlag,
          device_id: dev.deviceId,
          reason_code: reasonCode,
          reason: effectiveReason,
        },
      });
      dev.revoked = true;
      return { ok: true, mode, deviceKey: dev.key, deviceId: dev.deviceId, reasonCode, reason: effectiveReason };
    }

    if (mode === 'all') {
      const effectiveReason = reason || t(locale, 'kickReasonAll');
      await this.apiJSON('/user/device_quit', {
        method: 'POST',
        lang: locale,
        body: {
          uid: session.aliceUid,
          device_flag: -1,
          reason_code: reasonCode,
          reason: effectiveReason,
        },
      });
      for (const dev of session.devices) dev.revoked = true;
      return { ok: true, mode, reasonCode, reason: effectiveReason };
    }

    const err = new Error(t(locale, 'errUnsupportedKickMode'));
    err.status = 400;
    throw err;
  }

  async reissue(session, input, explicitLang) {
    const locale = this.updateSessionLocale(session, explicitLang);
    const deviceKey = String(input?.deviceKey || '').trim();
    if (deviceKey === 'all') {
      for (const dev of session.devices) {
        dev.token = freshToken(dev.key);
        await this.registerDeviceToken({
          uid: session.aliceUid,
          token: dev.token,
          deviceFlag: dev.deviceFlag,
          deviceLevel: dev.deviceLevel,
          deviceId: dev.deviceId,
          lang: locale,
        });
        dev.revoked = false;
      }
      return { ok: true, devices: session.devices.map((d) => this.decorateDevice(d, locale)) };
    }

    const dev = session.devices.find((d) => d.key === deviceKey);
    if (!dev) {
      const err = new Error(t(locale, 'errUnknownDeviceKey'));
      err.status = 400;
      throw err;
    }
    dev.token = freshToken(dev.key);
    await this.registerDeviceToken({
      uid: session.aliceUid,
      token: dev.token,
      deviceFlag: dev.deviceFlag,
      deviceLevel: dev.deviceLevel,
      deviceId: dev.deviceId,
      lang: locale,
    });
    dev.revoked = false;
    return { ok: true, device: this.decorateDevice(dev, locale) };
  }

  async setSendBan(session, input, explicitLang) {
    const locale = this.updateSessionLocale(session, explicitLang);
    const sendBan = Number(input?.sendBan);
    if (sendBan !== 0 && sendBan !== 1) {
      const err = new Error(t(locale, 'errInvalidSendBan'));
      err.status = 400;
      throw err;
    }
    const res = await this.apiJSON('/user/send_ban', {
      method: 'POST',
      lang: locale,
      body: {
        uid: session.aliceUid,
        send_ban: sendBan,
      },
    });
    const data = res?.data || {};
    return {
      ok: true,
      sendBan: Number(data.send_ban ?? sendBan),
      sendBanVersion: String(data.send_ban_version ?? '0'),
    };
  }

  deleteSession(sessionId, authHeader, lang = 'en') {
    const session = this.getAuthorizedSession(sessionId, authHeader, lang);
    this.sessions.delete(session.id);
    return { ok: true };
  }

  reapExpired() {
    const now = Date.now();
    for (const [id, session] of this.sessions.entries()) {
      if (now - session.lastUsedAt > IDLE_TTL_MS) {
        this.sessions.delete(id);
      }
    }
  }

  close() {
    clearInterval(this.reapTimer);
    this.sessions.clear();
  }
}
