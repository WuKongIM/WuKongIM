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
    const text = Buffer.from(raw, 'base64').toString('utf8');
    return JSON.parse(text);
  } catch {
    return { raw: String(raw) };
  }
}

export class CmdSyncManager {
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
      const detail = String(data.msg || data.code || data.raw || res.statusText || '');
      const err = new Error(t(opts.lang || 'en', 'errUpstreamHttp', { path, status: res.status, detail }));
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
    const route = await this.apiJSON(`/route?uid=${encodeURIComponent(uid)}`, { lang });
    const raw = String(route.ws_addr || '');
    if (!raw) throw new Error(t(lang, 'errRouteMissingWsAddr'));
    return raw.startsWith('ws://') || raw.startsWith('wss://') ? raw : `ws://${raw}`;
  }

  async registerToken({ uid, token, deviceFlag, deviceId }, lang = 'en') {
    await this.apiJSON('/user/token', {
      method: 'POST',
      lang,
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
    if (normalized) {
      session.lang = normalized;
      session.user.label = t(normalized, 'userLabel');
      session.friend.label = t(normalized, 'friendLabel');
    }
    return session.lang;
  }

  async createSession(lang = 'en') {
    const resolvedLang = normalizeLocale(lang) || 'en';
    this.reapExpired();
    if (this.sessions.size >= MAX_SESSIONS) {
      const oldest = [...this.sessions.values()].sort((a, b) => a.lastUsedAt - b.lastUsedAt)[0];
      if (oldest) this.sessions.delete(oldest.id);
    }

    const id = randomId(5);
    const sessionToken = randomId(16);
    const sysUid = `cmddemo-sys-${id}`;
    const cmdChannelId = `cmddemo-cmd-${id}`;
    const user = {
      uid: `cmddemo-user-${id}`,
      label: t(resolvedLang, 'userLabel'),
      deviceId: `cmd-user-${id}`,
      deviceFlag: 0,
      token: `tok-cmd-user-${randomId(10)}`,
    };
    const friend = {
      uid: `cmddemo-friend-${id}`,
      label: t(resolvedLang, 'friendLabel'),
      deviceId: `cmd-friend-${id}`,
      deviceFlag: 1,
      token: `tok-cmd-friend-${randomId(10)}`,
    };

    // Register System UID, user tokens, command group channel, and explicit CMD binding.
    await this.apiJSON('/user/systemuids_add', {
      method: 'POST',
      lang: resolvedLang,
      body: { uids: [sysUid] },
    });
    await Promise.all([
      this.registerToken(user, resolvedLang),
      this.registerToken(friend, resolvedLang),
    ]);
    await this.apiJSON('/channel', {
      method: 'POST',
      lang: resolvedLang,
      body: {
        channel_id: cmdChannelId,
        channel_type: 2,
        reset: 1,
        subscribers: [sysUid, user.uid],
      },
    });
    await this.apiJSON('/message/cmd/bind', {
      method: 'POST',
      lang: resolvedLang,
      body: {
        uid: user.uid,
        channel_id: cmdChannelId,
        channel_type: 2,
      },
    });

    const wsUrl = await this.discoverWsUrl(user.uid, resolvedLang);
    const session = {
      id,
      lang: resolvedLang,
      sessionToken,
      sysUid,
      cmdChannelId,
      wsUrl,
      user,
      friend,
      ackedSeq: 0,
      totalCmdSent: 0,
      totalTransientSent: 0,
      totalChatSent: 0,
      createdAt: Date.now(),
      lastUsedAt: Date.now(),
    };
    this.sessions.set(id, session);

    return {
      sessionId: id,
      sessionToken,
      sysUid,
      cmdChannelId,
      wsUrl,
      user,
      friend,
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
    const token = raw.startsWith('Bearer ') ? raw.slice(7).trim() : raw.trim();
    if (!safeEqual(token, session.sessionToken)) {
      const err = new Error(t(lang, 'errUnauthorized'));
      err.status = 401;
      throw err;
    }
    session.lastUsedAt = Date.now();
    return session;
  }

  async pushCmd(session, input, explicitLang) {
    if (explicitLang) this.setSessionLang(session, explicitLang);
    const cmdType = String(input?.cmdType || 'order_progress').trim();
    const title = String(input?.title || '').trim();
    const detail = String(input?.detail || '').trim();
    const step = input?.step !== undefined ? Number(input.step) : undefined;
    const theme = input?.theme !== undefined ? String(input.theme) : undefined;

    const payloadObj = {
      kind: 'cmd',
      cmdType,
      title: title || t(session.lang, 'defaultCmdTitle'),
      detail,
      ...(step !== undefined ? { step } : {}),
      ...(theme !== undefined ? { theme } : {}),
      issuedAt: Date.now(),
    };
    const clientMsgNo = `cmd-${randomId(6)}`;
    const res = await this.apiJSON('/message/send', {
      method: 'POST',
      lang: session.lang,
      body: {
        from_uid: session.sysUid,
        channel_id: session.cmdChannelId,
        channel_type: 2,
        client_msg_no: clientMsgNo,
        sync_once: 1,
        header: { sync_once: 1, no_persist: 0, red_dot: 0 },
        payload: Buffer.from(JSON.stringify(payloadObj), 'utf8').toString('base64'),
      },
    });
    session.totalCmdSent += 1;
    return {
      ok: Number(res.reason) === 1,
      reason: Number(res.reason || 0),
      messageId: String(res.message_id || ''),
      messageSeq: Number(res.message_seq || 0),
      clientMsgNo: String(res.client_msg_no || clientMsgNo),
      payload: payloadObj,
    };
  }

  async pushTransient(session, input, explicitLang) {
    if (explicitLang) this.setSessionLang(session, explicitLang);
    const text = String(input?.text || t(session.lang, 'defaultTransientText')).trim();
    const payloadObj = {
      kind: 'transient_pulse',
      text,
      issuedAt: Date.now(),
    };
    const clientMsgNo = `np-${randomId(6)}`;
    const res = await this.apiJSON('/message/send', {
      method: 'POST',
      lang: session.lang,
      body: {
        from_uid: session.sysUid,
        channel_id: session.cmdChannelId,
        channel_type: 2,
        client_msg_no: clientMsgNo,
        no_persist: 1,
        header: { sync_once: 0, no_persist: 1, red_dot: 0 },
        payload: Buffer.from(JSON.stringify(payloadObj), 'utf8').toString('base64'),
      },
    });
    session.totalTransientSent += 1;
    return {
      ok: Number(res.reason) === 1,
      reason: Number(res.reason || 0),
      clientMsgNo: String(res.client_msg_no || clientMsgNo),
      payload: payloadObj,
    };
  }

  async pushChat(session, input, explicitLang) {
    if (explicitLang) this.setSessionLang(session, explicitLang);
    const text = String(input?.text || t(session.lang, 'defaultChatText')).trim();
    const clientMsgNo = `chat-${randomId(6)}`;
    const res = await this.apiJSON('/message/send', {
      method: 'POST',
      lang: session.lang,
      body: {
        from_uid: session.friend.uid,
        channel_id: session.user.uid,
        channel_type: 1,
        client_msg_no: clientMsgNo,
        header: { sync_once: 0, no_persist: 0, red_dot: 1 },
        payload: Buffer.from(JSON.stringify({ type: 1, content: text }), 'utf8').toString('base64'),
      },
    });
    session.totalChatSent += 1;
    return {
      ok: Number(res.reason) === 1,
      reason: Number(res.reason || 0),
      messageId: String(res.message_id || ''),
      messageSeq: Number(res.message_seq || 0),
      clientMsgNo: String(res.client_msg_no || clientMsgNo),
      text,
    };
  }

  async syncCmd(session, explicitLang) {
    if (explicitLang) this.setSessionLang(session, explicitLang);
    const raw = await this.apiJSON('/message/sync', {
      method: 'POST',
      lang: session.lang,
      body: {
        uid: session.user.uid,
        message_seq: 0,
        limit: 50,
      },
    });
    const list = Array.isArray(raw) ? raw : [];
    const commands = list.map((m) => ({
      messageId: String(m.message_idstr || m.message_id || ''),
      messageSeq: Number(m.message_seq || 0),
      clientMsgNo: String(m.client_msg_no || ''),
      fromUid: String(m.from_uid || ''),
      channelId: String(m.channel_id || ''),
      channelType: Number(m.channel_type || 2),
      syncOnce: Number(m.header?.sync_once ?? 1),
      payload: decodeBase64JSON(m.payload),
    })).sort((a, b) => a.messageSeq - b.messageSeq);
    const maxSeq = commands.reduce((mx, c) => Math.max(mx, c.messageSeq), 0);
    return { count: commands.length, maxSeq, commands };
  }

  async ackCmd(session, input, explicitLang) {
    if (explicitLang) this.setSessionLang(session, explicitLang);
    const lastMessageSeq = Number(input?.lastMessageSeq || 0);
    if (!Number.isInteger(lastMessageSeq) || lastMessageSeq <= 0) {
      const err = new Error(t(session.lang, 'errInvalidLastMessageSeq'));
      err.status = 400;
      throw err;
    }
    await this.apiJSON('/message/syncack', {
      method: 'POST',
      lang: session.lang,
      body: {
        uid: session.user.uid,
        last_message_seq: lastMessageSeq,
      },
    });
    session.ackedSeq = Math.max(session.ackedSeq, lastMessageSeq);
    return { ok: true, ackedSeq: session.ackedSeq };
  }

  async clearChatUnread(session, explicitLang) {
    if (explicitLang) this.setSessionLang(session, explicitLang);
    await this.apiJSON('/conversations/clearUnread', {
      method: 'POST',
      lang: session.lang,
      body: {
        uid: session.user.uid,
        channel_id: session.friend.uid,
        channel_type: 1,
      },
    });
    return { ok: true };
  }

  async inspect(session, explicitLang) {
    if (explicitLang) this.setSessionLang(session, explicitLang);
    const [convRaw, cmdSync, chatHistRaw] = await Promise.all([
      this.apiJSON('/conversation/list', {
        method: 'POST',
        lang: session.lang,
        body: { uid: session.user.uid, limit: 20 },
      }).catch(() => ({ conversations: [] })),
      this.syncCmd(session).catch(() => ({ count: 0, maxSeq: 0, commands: [] })),
      this.apiJSON('/channel/messagesync', {
        method: 'POST',
        lang: session.lang,
        body: {
          login_uid: session.user.uid,
          channel_id: session.friend.uid,
          channel_type: 1,
          start_message_seq: 0,
          limit: 50,
          pull_mode: 0,
        },
      }).catch(() => ({ messages: [] })),
    ]);

    const conversations = Array.isArray(convRaw?.conversations) ? convRaw.conversations : [];
    const cmdPollutedCount = conversations.filter((c) => {
      const cid = String(c.channel_id || '');
      return cid === session.cmdChannelId || cid.includes('____cmd');
    }).length;
    const chatUnreadCount = conversations.reduce((sum, c) => sum + Number(c.unread || 0), 0);
    const chatHistory = (Array.isArray(chatHistRaw?.messages) ? chatHistRaw.messages : []).map((m) => {
      const decoded = decodeBase64JSON(m.payload);
      return {
        messageId: String(m.message_idstr || m.message_id || ''),
        messageSeq: Number(m.message_seq || 0),
        clientMsgNo: String(m.client_msg_no || ''),
        fromUid: String(m.from_uid || ''),
        content: typeof decoded.content === 'string' ? decoded.content : String(decoded.raw || ''),
      };
    }).sort((a, b) => a.messageSeq - b.messageSeq);

    return {
      sysUid: session.sysUid,
      cmdChannelId: session.cmdChannelId,
      ackedSeq: session.ackedSeq,
      pendingCommands: cmdSync.commands,
      pendingCount: cmdSync.count,
      pendingMaxSeq: cmdSync.maxSeq,
      conversations: conversations.map((c) => ({
        channelId: String(c.channel_id || ''),
        channelType: Number(c.channel_type || 0),
        unread: Number(c.unread || 0),
      })),
      cmdPollutedCount,
      chatUnreadCount,
      chatHistory,
      stats: {
        cmdSent: session.totalCmdSent,
        transientSent: session.totalTransientSent,
        chatSent: session.totalChatSent,
      },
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
