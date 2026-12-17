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

function decodeBase64Payload(raw) {
  if (!raw || typeof raw !== 'string') return '';
  try {
    const text = Buffer.from(raw, 'base64').toString('utf8');
    const parsed = JSON.parse(text);
    if (parsed && typeof parsed === 'object' && typeof parsed.content === 'string') {
      return parsed.content;
    }
    return text;
  } catch {
    return String(raw);
  }
}

export class GroupGuardManager {
  constructor({ apiUrl, wsUrl = '' }) {
    this.apiUrl = apiUrl.replace(/\/+$/, '');
    this.wsUrl = wsUrl;
    this.sessions = new Map();
    this.reapTimer = setInterval(() => this.reapExpired(), REAP_INTERVAL_MS);
    this.reapTimer.unref();
  }

  async apiFetchRaw(path, opts = {}) {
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
    return { res, data };
  }

  async apiJSON(path, opts = {}) {
    const lang = normalizeLocale(opts.lang) || 'en';
    const { res, data } = await this.apiFetchRaw(path, opts);
    if (!res.ok) {
      const detail = String(data.msg || data.code || data.raw || res.statusText || '');
      const err = new Error(t(lang, 'err_upstream_http', { path, status: res.status, detail }));
      err.status = res.status;
      err.code = data.code || '';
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
    if (!raw) throw new Error(t(lang, 'err_route_missing_ws'));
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

  setSessionLang(session, nextLang) {
    const normalized = normalizeLocale(nextLang);
    if (!normalized) return session.lang;
    session.lang = normalized;
    session.actors.alice.label = t(normalized, 'actor_alice');
    session.actors.bob.label = t(normalized, 'actor_bob');
    session.actors.charlie.label = t(normalized, 'actor_charlie');
    return normalized;
  }

  async createSession(rawLang = 'en') {
    const lang = normalizeLocale(rawLang) || 'en';
    this.reapExpired();
    if (this.sessions.size >= MAX_SESSIONS) {
      const oldest = [...this.sessions.values()].sort((a, b) => a.lastUsedAt - b.lastUsedAt)[0];
      if (oldest) this.sessions.delete(oldest.id);
    }

    const id = randomId(5);
    const sessionToken = randomId(16);
    const channelId = `ggdemo-${id}`;

    const alice = {
      key: 'alice',
      uid: `ggdemo-alice-${id}`,
      label: t(lang, 'actor_alice'),
      deviceId: `gg-alice-${id}`,
      deviceFlag: 1,
      token: `tok-gg-alice-${randomId(10)}`,
    };
    const bob = {
      key: 'bob',
      uid: `ggdemo-bob-${id}`,
      label: t(lang, 'actor_bob'),
      deviceId: `gg-bob-${id}`,
      deviceFlag: 1,
      token: `tok-gg-bob-${randomId(10)}`,
    };
    const charlie = {
      key: 'charlie',
      uid: `ggdemo-charlie-${id}`,
      label: t(lang, 'actor_charlie'),
      deviceId: `gg-charlie-${id}`,
      deviceFlag: 1,
      token: `tok-gg-charlie-${randomId(10)}`,
    };

    await Promise.all([
      this.registerToken(alice, lang),
      this.registerToken(bob, lang),
      this.registerToken(charlie, lang),
    ]);

    // Initially create group with ONLY Alice + Bob so Charlie demonstrates real JoinSeq visibility floor upon joining!
    await this.apiJSON('/channel', {
      method: 'POST',
      lang,
      body: {
        channel_id: channelId,
        channel_type: 2,
        reset: 1,
        subscribers: [alice.uid, bob.uid],
      },
    });

    const wsUrl = await this.discoverWsUrl(alice.uid, lang);
    const session = {
      id,
      lang,
      sessionToken,
      channelId,
      channelType: 2,
      wsUrl,
      actors: { alice, bob, charlie },
      members: new Set([alice.uid, bob.uid]),
      blacklist: new Set(),
      channelBan: 0,
      disbanded: 0,
      createdAt: Date.now(),
      lastUsedAt: Date.now(),
    };
    this.sessions.set(id, session);

    return {
      sessionId: id,
      sessionToken,
      channelId,
      channelType: 2,
      wsUrl,
      alice,
      bob,
      charlie,
    };
  }

  getAuthorizedSession(sessionId, authHeader, rawLang = 'en') {
    const reqLang = normalizeLocale(rawLang) || 'en';
    const session = this.sessions.get(sessionId);
    if (!session) {
      const err = new Error(t(reqLang, 'err_session_not_found'));
      err.status = 404;
      err.code = 'session_not_found';
      throw err;
    }
    const raw = String(authHeader || '');
    const token = raw.startsWith('Bearer ') ? raw.slice(7).trim() : raw.trim();
    if (!safeEqual(token, session.sessionToken)) {
      const err = new Error(t(reqLang, 'err_unauthorized'));
      err.status = 401;
      err.code = 'unauthorized';
      throw err;
    }
    session.lastUsedAt = Date.now();
    return session;
  }

  resolveActor(session, keyOrUid) {
    if (keyOrUid === 'bob' || keyOrUid === session.actors.bob.uid) return session.actors.bob;
    if (keyOrUid === 'charlie' || keyOrUid === session.actors.charlie.uid) return session.actors.charlie;
    return session.actors.alice;
  }

  async getStatus(session) {
    const [sendBanRaw, whitelistRaw] = await Promise.all([
      this.apiJSON(`/channel/send_ban?channel_id=${encodeURIComponent(session.channelId)}&channel_type=2`).catch(() => ({ data: {} })),
      this.apiJSON(`/channel/whitelist?channel_id=${encodeURIComponent(session.channelId)}&channel_type=2`).catch(() => []),
    ]);
    const sendBanData = sendBanRaw?.data || {};
    const whitelist = Array.isArray(whitelistRaw)
      ? whitelistRaw.map((x) => String(x))
      : Array.isArray(whitelistRaw?.uids)
        ? whitelistRaw.uids.map((x) => String(x))
        : [];
    return {
      channelId: session.channelId,
      sendBan: Number(sendBanData.send_ban ?? 0),
      sendBanVersion: String(sendBanData.send_ban_version ?? '0'),
      channelBan: session.channelBan,
      disbanded: session.disbanded,
      announcementMode: whitelist.length > 0,
      whitelist,
      blacklist: [...session.blacklist],
      members: [...session.members],
      bobJoined: session.members.has(session.actors.bob.uid),
      charlieJoined: session.members.has(session.actors.charlie.uid),
    };
  }

  async getHistory(session, actorKey, rawLang) {
    const lang = normalizeLocale(rawLang) || session.lang || 'en';
    const actor = this.resolveActor(session, actorKey);
    const { res, data } = await this.apiFetchRaw('/channel/messagesync', {
      method: 'POST',
      body: {
        login_uid: actor.uid,
        channel_id: session.channelId,
        channel_type: 2,
        start_message_seq: 0,
        limit: 100,
        pull_mode: 0,
      },
    });
    if (!res.ok) {
      return {
        actor: actor.key,
        uid: actor.uid,
        blocked: true,
        status: res.status,
        reason: String(data.msg || data.code || res.statusText || t(lang, 'err_no_permission')),
        count: 0,
        messages: [],
      };
    }
    const list = Array.isArray(data?.messages) ? data.messages : [];
    const messages = list.map((m) => ({
      messageId: String(m.message_idstr || m.message_id || ''),
      messageSeq: Number(m.message_seq || 0),
      clientMsgNo: String(m.client_msg_no || ''),
      fromUid: String(m.from_uid || ''),
      timestamp: Number(m.timestamp || 0),
      content: decodeBase64Payload(m.payload),
    })).sort((a, b) => a.messageSeq - b.messageSeq);
    return {
      actor: actor.key,
      uid: actor.uid,
      blocked: false,
      count: messages.length,
      messages,
    };
  }

  async mutateMember(session, input, rawLang) {
    const lang = normalizeLocale(rawLang) || session.lang || 'en';
    const actor = this.resolveActor(session, input?.actor || 'charlie');
    const action = String(input?.action || '');
    if (action === 'add') {
      await this.apiJSON('/channel/subscriber_add', {
        method: 'POST',
        lang,
        body: {
          channel_id: session.channelId,
          channel_type: 2,
          subscribers: [actor.uid],
        },
      });
      session.members.add(actor.uid);
    } else if (action === 'remove') {
      await this.apiJSON('/channel/subscriber_remove', {
        method: 'POST',
        lang,
        body: {
          channel_id: session.channelId,
          channel_type: 2,
          subscribers: [actor.uid],
        },
      });
      session.members.delete(actor.uid);
    } else {
      const err = new Error(t(lang, 'err_invalid_member_action'));
      err.status = 400;
      throw err;
    }
    return {
      ok: true,
      actor: actor.key,
      action,
      audit: t(lang, action === 'add' ? 'audit_member_added' : 'audit_member_removed', { actor: actor.label }),
      status: await this.getStatus(session),
    };
  }

  async setAnnouncementMode(session, input, rawLang) {
    const lang = normalizeLocale(rawLang) || session.lang || 'en';
    const enabled = Boolean(input?.enabled);
    if (enabled) {
      await this.apiJSON('/channel/whitelist_add', {
        method: 'POST',
        lang,
        body: {
          channel_id: session.channelId,
          channel_type: 2,
          uids: [session.actors.alice.uid],
        },
      });
    } else {
      await this.apiJSON('/channel/whitelist_remove_all', {
        method: 'POST',
        lang,
        body: {
          channel_id: session.channelId,
          channel_type: 2,
        },
      });
    }
    return {
      ok: true,
      enabled,
      audit: enabled
        ? t(lang, 'audit_announcement_on', { actor: session.actors.alice.label })
        : t(lang, 'audit_announcement_off'),
      status: await this.getStatus(session),
    };
  }

  async setSendBan(session, input, rawLang) {
    const lang = normalizeLocale(rawLang) || session.lang || 'en';
    const sendBan = Number(input?.sendBan);
    if (sendBan !== 0 && sendBan !== 1) {
      const err = new Error(t(lang, 'err_invalid_send_ban'));
      err.status = 400;
      throw err;
    }
    await this.apiJSON('/channel/send_ban', {
      method: 'POST',
      lang,
      body: {
        channel_id: session.channelId,
        channel_type: 2,
        send_ban: sendBan,
      },
    });
    return {
      ok: true,
      sendBan,
      audit: t(lang, sendBan === 1 ? 'audit_send_ban_on' : 'audit_send_ban_off'),
      status: await this.getStatus(session),
    };
  }

  async setBlacklist(session, input, rawLang) {
    const lang = normalizeLocale(rawLang) || session.lang || 'en';
    const actor = this.resolveActor(session, input?.actor || 'bob');
    const blocked = Boolean(input?.blocked);
    if (blocked) {
      await this.apiJSON('/channel/blacklist_add', {
        method: 'POST',
        lang,
        body: {
          channel_id: session.channelId,
          channel_type: 2,
          uids: [actor.uid],
        },
      });
      session.blacklist.add(actor.uid);
    } else {
      await this.apiJSON('/channel/blacklist_remove', {
        method: 'POST',
        lang,
        body: {
          channel_id: session.channelId,
          channel_type: 2,
          uids: [actor.uid],
        },
      });
      session.blacklist.delete(actor.uid);
    }
    return {
      ok: true,
      actor: actor.key,
      blocked,
      audit: t(lang, blocked ? 'audit_blacklist_added' : 'audit_blacklist_removed', { actor: actor.label }),
      status: await this.getStatus(session),
    };
  }

  async clearMemberHistory(session, input, rawLang) {
    const lang = normalizeLocale(rawLang) || session.lang || 'en';
    const actor = this.resolveActor(session, input?.actor || 'bob');
    await this.apiJSON('/conversations/delete', {
      method: 'POST',
      lang,
      body: {
        uid: actor.uid,
        channel_id: session.channelId,
        channel_type: 2,
      },
    });
    return {
      ok: true,
      actor: actor.key,
      audit: t(lang, 'audit_history_cleared', { actor: actor.label }),
    };
  }

  async setChannelState(session, input, rawLang) {
    const lang = normalizeLocale(rawLang) || session.lang || 'en';
    const nextBan = input?.ban !== undefined ? (Number(input.ban) ? 1 : 0) : session.channelBan;
    const nextDisband = input?.disband !== undefined ? (Number(input.disband) ? 1 : 0) : session.disbanded;
    await this.apiJSON('/channel/info', {
      method: 'POST',
      lang,
      body: {
        channel_id: session.channelId,
        channel_type: 2,
        ban: nextBan,
        disband: nextDisband,
      },
    });
    session.channelBan = nextBan;
    session.disbanded = nextDisband;
    return {
      ok: true,
      audit: t(lang, 'audit_channel_state_updated', { ban: nextBan, disband: nextDisband }),
      status: await this.getStatus(session),
    };
  }

  deleteSession(sessionId, authHeader, rawLang = 'en') {
    const session = this.getAuthorizedSession(sessionId, authHeader, rawLang);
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
