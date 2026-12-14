import { randomBytes, randomUUID, timingSafeEqual } from 'node:crypto';

const MAX_SESSIONS = 16;
const IDLE_TTL_MS = 60 * 60 * 1000;

const DEVICE_BLUEPRINTS = [
  {
    key: 'app1',
    label: '手机 A · iPhone',
    platform: 'APP',
    deviceFlag: 0,
    deviceLevel: 1,
    roleNote: 'APP 主设备 (Master=1) · 同类单活互斥',
    defaultConnect: true,
    idPrefix: 'app-iphone',
  },
  {
    key: 'app2',
    label: '新手机 B · Pixel',
    platform: 'APP',
    deviceFlag: 0,
    deviceLevel: 1,
    roleNote: 'APP 主设备 (Master=1) · 登录后立即顶掉手机 A',
    defaultConnect: false,
    idPrefix: 'app-pixel',
  },
  {
    key: 'pc1',
    label: '桌面端 · MacBook',
    platform: 'PC',
    deviceFlag: 2,
    deviceLevel: 1,
    roleNote: 'PC 主设备 (Master=1) · 与手机/网页跨平台共存',
    defaultConnect: true,
    idPrefix: 'pc-macbook',
  },
  {
    key: 'web1',
    label: '网页端 · 标签 1',
    platform: 'WEB',
    deviceFlag: 1,
    deviceLevel: 0,
    roleNote: 'WEB 从设备 (Slave=0) · 同类多标签共存',
    defaultConnect: true,
    idPrefix: 'web-chrome',
  },
  {
    key: 'web2',
    label: '网页端 · 标签 2',
    platform: 'WEB',
    deviceFlag: 1,
    deviceLevel: 0,
    roleNote: 'WEB 从设备 (Slave=0) · 与标签 1 共存不互踢',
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

  async resolveWsUrl(uid) {
    const route = await this.apiJSON(`/route?uid=${encodeURIComponent(uid)}`, { method: 'GET' });
    const wsUrl = route?.wss_addr || route?.ws_addr || '';
    if (!wsUrl) throw new Error('WuKongIM /route 未返回可用的 ws_addr 或 wss_addr');
    return wsUrl;
  }

  async registerDeviceToken({ uid, token, deviceFlag, deviceLevel, deviceId }) {
    await this.apiJSON('/user/token', {
      method: 'POST',
      body: {
        uid,
        token,
        device_flag: deviceFlag,
        device_level: deviceLevel,
        device_id: deviceId,
      },
    });
  }

  async createSession() {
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

    const wsUrl = await this.resolveWsUrl(aliceUid);

    const devices = DEVICE_BLUEPRINTS.map((bp) => ({
      key: bp.key,
      label: bp.label,
      platform: bp.platform,
      deviceFlag: bp.deviceFlag,
      deviceLevel: bp.deviceLevel,
      roleNote: bp.roleNote,
      defaultConnect: bp.defaultConnect,
      deviceId: `${bp.idPrefix}-${short}`,
      token: freshToken(bp.key),
      revoked: false,
    }));

    const peer = {
      uid: peerUid,
      label: '好友 Bob',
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
      });
    }
    await this.registerDeviceToken({
      uid: peer.uid,
      token: peer.token,
      deviceFlag: peer.deviceFlag,
      deviceLevel: peer.deviceLevel,
      deviceId: peer.deviceId,
    });

    const session = {
      id,
      sessionToken,
      aliceUid,
      peer,
      devices,
      wsUrl,
      createdAt: Date.now(),
      lastUsedAt: Date.now(),
    };
    this.sessions.set(id, session);
    return this.publicBootstrap(session);
  }

  publicBootstrap(session) {
    return {
      sessionId: session.id,
      sessionToken: session.sessionToken,
      aliceUid: session.aliceUid,
      wsUrl: session.wsUrl,
      peer: { ...session.peer },
      devices: session.devices.map((d) => ({ ...d })),
    };
  }

  getAuthorizedSession(sessionId, authHeader) {
    const session = this.sessions.get(sessionId);
    if (!session) {
      const err = new Error('session_not_found');
      err.status = 404;
      throw err;
    }
    const raw = String(authHeader || '');
    const token = raw.startsWith('Bearer ') ? raw.slice(7).trim() : '';
    if (!safeEqual(token, session.sessionToken)) {
      const err = new Error('unauthorized');
      err.status = 401;
      throw err;
    }
    session.lastUsedAt = Date.now();
    return session;
  }

  async getStatus(session) {
    const [onlineRaw, convRaw, banRaw] = await Promise.all([
      this.apiJSON('/user/onlinestatus', { method: 'POST', body: [session.aliceUid] }),
      this.apiJSON('/conversation/list', { method: 'POST', body: { uid: session.aliceUid, limit: 20 } }).catch(() => ({ conversations: [] })),
      this.apiJSON(`/user/send_ban?uid=${encodeURIComponent(session.aliceUid)}`, { method: 'GET' }).catch(() => ({ data: { send_ban: 0, send_ban_version: '0' } })),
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
      devices: session.devices.map((d) => ({
        key: d.key,
        label: d.label,
        platform: d.platform,
        deviceFlag: d.deviceFlag,
        deviceLevel: d.deviceLevel,
        deviceId: d.deviceId,
        revoked: d.revoked,
      })),
    };
  }

  async clearUnread(session) {
    await this.apiJSON('/conversations/clearUnread', {
      method: 'POST',
      body: {
        uid: session.aliceUid,
        channel_id: session.peer.uid,
        channel_type: 1,
      },
    });
    return this.getStatus(session);
  }

  async getHistory(session) {
    const res = await this.apiJSON('/channel/messagesync', {
      method: 'POST',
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

  async kick(session, input) {
    const mode = String(input?.mode || '');
    const reason = String(input?.reason || '').trim().slice(0, 512);
    let reasonCode = Number(input?.reasonCode ?? 12);
    if (!Number.isInteger(reasonCode) || reasonCode < 0 || reasonCode > 255) {
      const err = new Error('reasonCode 必须在 0 到 255 之间');
      err.status = 400;
      throw err;
    }

    if (mode === 'session') {
      const sessionId = String(input?.sessionId || '').trim();
      if (!/^\d+$/.test(sessionId) || sessionId === '0') {
        const err = new Error('需要有效的 sessionId');
        err.status = 400;
        throw err;
      }
      await this.apiJSON('/user/device_quit', {
        method: 'POST',
        body: {
          uid: session.aliceUid,
          session_id: sessionId,
          reason_code: reasonCode,
          reason: reason || '管理员断开单次会话（凭据保留）',
        },
      });
      return { ok: true, mode, sessionId, reasonCode, reason: reason || '管理员断开单次会话（凭据保留）' };
    }

    if (mode === 'device') {
      const deviceKey = String(input?.deviceKey || '').trim();
      const dev = session.devices.find((d) => d.key === deviceKey);
      if (!dev) {
        const err = new Error('未知设备 key');
        err.status = 400;
        throw err;
      }
      await this.apiJSON('/user/device_quit', {
        method: 'POST',
        body: {
          uid: session.aliceUid,
          device_flag: dev.deviceFlag,
          device_id: dev.deviceId,
          reason_code: reasonCode,
          reason: reason || '该设备凭据已被远程吊销',
        },
      });
      dev.revoked = true;
      return { ok: true, mode, deviceKey: dev.key, deviceId: dev.deviceId, reasonCode, reason: reason || '该设备凭据已被远程吊销' };
    }

    if (mode === 'all') {
      await this.apiJSON('/user/device_quit', {
        method: 'POST',
        body: {
          uid: session.aliceUid,
          device_flag: -1,
          reason_code: reasonCode,
          reason: reason || '账号全端强制退出（已清空全部凭据）',
        },
      });
      for (const dev of session.devices) dev.revoked = true;
      return { ok: true, mode, reasonCode, reason: reason || '账号全端强制退出（已清空全部凭据）' };
    }

    const err = new Error('不支持的踢下线模式，应为 session | device | all');
    err.status = 400;
    throw err;
  }

  async reissue(session, input) {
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
        });
        dev.revoked = false;
      }
      return { ok: true, devices: session.devices.map((d) => ({ ...d })) };
    }

    const dev = session.devices.find((d) => d.key === deviceKey);
    if (!dev) {
      const err = new Error('未知设备 key');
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
    });
    dev.revoked = false;
    return { ok: true, device: { ...dev } };
  }

  async setSendBan(session, input) {
    const sendBan = Number(input?.sendBan);
    if (sendBan !== 0 && sendBan !== 1) {
      const err = new Error('sendBan 必须为 0 或 1');
      err.status = 400;
      throw err;
    }
    const res = await this.apiJSON('/user/send_ban', {
      method: 'POST',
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

  deleteSession(sessionId, authHeader) {
    const session = this.getAuthorizedSession(sessionId, authHeader);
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
