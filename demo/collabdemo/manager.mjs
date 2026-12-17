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

export class CollabManager {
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
    return { res, data, headers: res.headers, rawText: text };
  }

  async apiJSON(path, opts = {}) {
    const { res, data } = await this.apiFetchRaw(path, opts);
    if (!res.ok) {
      const err = new Error(`WuKongIM ${path} HTTP ${res.status}: ${data.msg || data.code || data.raw || res.statusText}`);
      err.status = res.status;
      err.code = data.code || '';
      err.data = data;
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
    if (!raw) throw new Error(t(lang, 'err_route_missing_ws'));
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

  async createSession(lang = 'en') {
    this.reapExpired();
    if (this.sessions.size >= MAX_SESSIONS) {
      const oldest = [...this.sessions.values()].sort((a, b) => a.lastUsedAt - b.lastUsedAt)[0];
      if (oldest) this.sessions.delete(oldest.id);
    }

    const sessionLang = normalizeLocale(lang) || 'en';
    const id = randomId(5);
    const sessionToken = randomId(16);
    const channelId = `cldemo-${id}`;
    const alice = {
      uid: `cldemo-alice-${id}`,
      label: t(sessionLang, 'actor_alice_label'),
      shortLabel: 'Alice',
      deviceId: `cl-alice-${id}`,
      deviceFlag: 1,
      token: `tok-cl-alice-${randomId(10)}`,
    };
    const bob = {
      uid: `cldemo-bob-${id}`,
      label: t(sessionLang, 'actor_bob_label'),
      shortLabel: 'Bob',
      deviceId: `cl-bob-${id}`,
      deviceFlag: 1,
      token: `tok-cl-bob-${randomId(10)}`,
    };

    await this.registerToken(alice);
    await this.registerToken(bob);
    await this.apiJSON('/channel', {
      method: 'POST',
      body: {
        channel_id: channelId,
        channel_type: 2,
        reset: 1,
        subscribers: [alice.uid, bob.uid],
      },
    });

    const wsUrl = await this.discoverWsUrl(alice.uid, sessionLang);
    const session = {
      id,
      sessionToken,
      channelId,
      channelType: 2,
      wsUrl,
      lang: sessionLang,
      alice,
      bob,
      contentEpoch: '0',
      // Track message-scoped reaction/approval state cleanly per clientMsgNo for idempotent toggle calculations.
      reactionsByMsg: new Map(),
      approvalByMsg: new Map(),
      eventCardFromUid: new Map(),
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
      lang: sessionLang,
      alice,
      bob,
    };
  }

  setSessionLang(session, lang) {
    const normalized = normalizeLocale(lang);
    if (!session || !normalized) return;
    session.lang = normalized;
    session.alice.label = t(normalized, 'actor_alice_label');
    session.bob.label = t(normalized, 'actor_bob_label');
  }

  getAuthorizedSession(sessionId, authHeader, lang = 'en') {
    const session = this.sessions.get(sessionId);
    if (!session) {
      const err = new Error(t(lang, 'err_session_not_found'));
      err.status = 404;
      err.code = 'session_not_found';
      throw err;
    }
    const raw = String(authHeader || '');
    const token = raw.startsWith('Bearer ') ? raw.slice(7).trim() : raw.trim();
    if (!safeEqual(token, session.sessionToken)) {
      const err = new Error(t(lang, 'err_unauthorized'));
      err.status = 401;
      err.code = 'unauthorized';
      throw err;
    }
    session.lastUsedAt = Date.now();
    return session;
  }

  resolveActor(session, actorKey) {
    if (actorKey === 'bob' || actorKey === session.bob.uid) return session.bob;
    return session.alice;
  }

  async getHistory(session, actorKey = 'alice') {
    const actor = this.resolveActor(session, actorKey);
    const { res, data, headers } = await this.apiFetchRaw('/channel/messagesync', {
      method: 'POST',
      body: {
        login_uid: actor.uid,
        channel_id: session.channelId,
        channel_type: 2,
        start_message_seq: 0,
        limit: 100,
        pull_mode: 0,
        include_event_meta: 1,
        event_summary_mode: 'full',
      },
    });
    if (!res.ok) {
      const err = new Error(`messagesync HTTP ${res.status}: ${data.msg || data.code || res.statusText}`);
      err.status = res.status;
      throw err;
    }
    const epochHeader = headers.get('x-wk-content-epoch');
    if (epochHeader !== null && /^\d+$/.test(epochHeader.trim())) {
      session.contentEpoch = epochHeader.trim();
    }
    const list = Array.isArray(data?.messages) ? data.messages : [];
    const messages = list.map((m) => {
      const events = Array.isArray(m.event_meta?.events) ? m.event_meta.events : [];
      const reactionLane = events.find((e) => e.event_key === 'reactions');
      const approvalLane = events.find((e) => e.event_key === 'approval');
      return {
        messageId: String(m.message_idstr || m.message_id || ''),
        messageSeq: Number(m.message_seq || 0),
        clientMsgNo: String(m.client_msg_no || ''),
        fromUid: String(m.from_uid || ''),
        timestamp: Number(m.timestamp || 0),
        setting: Number(m.setting || 0),
        isEventCard: (Number(m.setting || 0) & 2) !== 0,
        version: Number(m.version || 0),
        updatedAtMs: Number(m.updated_at_ms || 0),
        content: decodeBase64Payload(m.payload),
        reactions: reactionLane?.snapshot?.counts || {},
        reactionsByUser: reactionLane?.snapshot?.byUser || {},
        approval: approvalLane?.snapshot || null,
      };
    }).sort((a, b) => a.messageSeq - b.messageSeq);

    return {
      channelId: session.channelId,
      contentEpoch: session.contentEpoch,
      count: messages.length,
      messages,
    };
  }

  async updateMessage(session, input, lang) {
    const effLang = normalizeLocale(lang) || session.lang || 'en';
    const actor = this.resolveActor(session, input?.actor || 'alice');
    const messageId = String(input?.messageId || '').trim();
    const content = String(input?.content || '').trim();
    if (!/^\d+$/.test(messageId) || messageId === '0') {
      const err = new Error(t(effLang, 'err_invalid_message_id'));
      err.status = 400;
      throw err;
    }
    if (!content) {
      const err = new Error(t(effLang, 'err_empty_edit_content'));
      err.status = 400;
      throw err;
    }
    const expectedVersion = String(input?.expectedVersion ?? '0').trim();
    const expectedContentEpoch = String(input?.expectedContentEpoch ?? session.contentEpoch ?? '0').trim();
    const requestId = String(input?.requestId || `upd-${randomId(6)}`).trim();
    const payloadBase64 = Buffer.from(JSON.stringify({ type: 1, content }), 'utf8').toString('base64');

    const { res, data } = await this.apiFetchRaw('/message/update', {
      method: 'POST',
      body: {
        login_uid: actor.uid,
        channel_id: session.channelId,
        channel_type: 2,
        message_id: messageId,
        expected_content_epoch: expectedContentEpoch,
        expected_version: expectedVersion,
        request_id: requestId,
        payload: payloadBase64,
      },
    });
    if (res.status === 409) {
      return {
        ok: false,
        status: 409,
        code: String(data.code || 'version_conflict'),
        expectedVersion,
        message: t(effLang, 'err_version_conflict'),
      };
    }
    if (!res.ok) {
      const err = new Error(`message/update HTTP ${res.status}: ${data.code || data.msg || res.statusText}`);
      err.status = res.status;
      throw err;
    }
    return {
      ok: true,
      status: 200,
      data: data.data || {},
      content,
      actor: actor.shortLabel,
      requestId,
    };
  }

  async listUpdates(session, input) {
    const actor = this.resolveActor(session, input?.actor || 'bob');
    const updateCursor = String(input?.updateCursor || '');
    const { res, data, headers } = await this.apiFetchRaw('/channel/messageupdates', {
      method: 'POST',
      body: {
        login_uid: actor.uid,
        channel_id: session.channelId,
        channel_type: 2,
        update_cursor: updateCursor,
        limit: 50,
      },
    });
    if (!res.ok) {
      const err = new Error(`channel/messageupdates HTTP ${res.status}: ${data.code || data.msg || res.statusText}`);
      err.status = res.status;
      throw err;
    }
    const epochHeader = headers.get('x-wk-content-epoch');
    if (epochHeader !== null && /^\d+$/.test(epochHeader.trim())) {
      session.contentEpoch = epochHeader.trim();
    }
    const updates = (Array.isArray(data?.updates) ? data.updates : []).map((u) => ({
      messageId: String(u.message_id || u.message_idstr || ''),
      messageSeq: Number(u.message_seq || 0),
      clientMsgNo: String(u.client_msg_no || ''),
      fromUid: String(u.from_uid || ''),
      version: Number(u.version || 0),
      updatedAtMs: Number(u.updated_at_ms || 0),
      content: decodeBase64Payload(u.payload),
    }));
    return {
      contentEpoch: session.contentEpoch,
      updates,
      nextUpdateCursor: String(data?.next_update_cursor || ''),
      more: Boolean(data?.more),
      resetRequired: Boolean(data?.reset_required),
    };
  }

  async sendEventCard(session, input, lang) {
    const effLang = normalizeLocale(lang) || session.lang || 'en';
    const actor = this.resolveActor(session, input?.actor || 'alice');
    const content = String(input?.content || t(effLang, 'default_event_card_content')).trim();
    const clientMsgNo = `evcard-${randomId(6)}`;
    const payloadBase64 = Buffer.from(JSON.stringify({ type: 1, content, cardKind: 'event_lane' }), 'utf8').toString('base64');
    // setting=2 (legacySettingStream) enables real-time /message/event Event Lanes on this message.
    const { res, data, rawText } = await this.apiFetchRaw('/message/send', {
      method: 'POST',
      body: {
        from_uid: actor.uid,
        channel_id: session.channelId,
        channel_type: 2,
        client_msg_no: clientMsgNo,
        setting: 2,
        header: { red_dot: 1, no_persist: 0, sync_once: 0 },
        payload: payloadBase64,
      },
    });
    if (!res.ok) {
      const err = new Error(`WuKongIM /message/send HTTP ${res.status}: ${data.msg || data.code || res.statusText}`);
      err.status = res.status;
      throw err;
    }
    const exactMsgId = rawText.match(/"message_id"\s*:\s*(\d+)/)?.[1] || String(data.message_id || '');
    const finalMsgNo = String(data.client_msg_no || clientMsgNo);
    session.eventCardFromUid.set(finalMsgNo, actor.uid);
    return {
      ok: Number(data.reason) === 1,
      reason: Number(data.reason || 0),
      messageId: exactMsgId,
      messageSeq: Number(data.message_seq || 0),
      clientMsgNo: finalMsgNo,
      fromUid: actor.uid,
      content,
      setting: 2,
      isEventCard: true,
    };
  }

  async toggleReaction(session, input, lang) {
    const effLang = normalizeLocale(lang) || session.lang || 'en';
    const actor = this.resolveActor(session, input?.actor || 'bob');
    const clientMsgNo = String(input?.clientMsgNo || '').trim();
    const emoji = String(input?.emoji || '👍').trim();
    if (!clientMsgNo) {
      const err = new Error(t(effLang, 'err_missing_client_msg_no'));
      err.status = 400;
      throw err;
    }
    const byUser = session.reactionsByMsg.get(clientMsgNo) || {};
    const current = new Set(byUser[actor.shortLabel] || []);
    if (current.has(emoji)) current.delete(emoji);
    else current.add(emoji);
    byUser[actor.shortLabel] = [...current];
    session.reactionsByMsg.set(clientMsgNo, byUser);

    const counts = {};
    for (const list of Object.values(byUser)) {
      for (const em of list) {
        counts[em] = (counts[em] || 0) + 1;
      }
    }
    const snapshot = { kind: 'reactions', counts, byUser };
    const eventId = `rx-${randomId(6)}`;
    const baseFromUid = session.eventCardFromUid.get(clientMsgNo) || session.alice.uid;
    const body = {
      channel_id: session.channelId,
      channel_type: 2,
      from_uid: baseFromUid,
      client_msg_no: clientMsgNo,
      event_id: eventId,
      event_key: 'reactions',
      event_type: 'stream.snapshot',
      visibility: 'public',
      payload: snapshot,
    };
    const res = await this.apiJSON('/message/event', { method: 'POST', body });
    return { ok: true, event: res.data || {}, snapshot };
  }

  async setApproval(session, input, lang) {
    const effLang = normalizeLocale(lang) || session.lang || 'en';
    const actor = this.resolveActor(session, input?.actor || 'bob');
    const clientMsgNo = String(input?.clientMsgNo || '').trim();
    const status = String(input?.status || 'approved').trim();
    if (!clientMsgNo) {
      const err = new Error(t(effLang, 'err_missing_client_msg_no'));
      err.status = 400;
      throw err;
    }
    const snapshot = {
      kind: 'approval',
      status: status === 'pending' ? 'pending' : 'approved',
      by: actor.shortLabel,
      at: Date.now(),
    };
    session.approvalByMsg.set(clientMsgNo, snapshot);
    const eventId = `ap-${randomId(6)}`;
    const baseFromUid = session.eventCardFromUid.get(clientMsgNo) || session.alice.uid;
    const res = await this.apiJSON('/message/event', {
      method: 'POST',
      body: {
        channel_id: session.channelId,
        channel_type: 2,
        from_uid: baseFromUid,
        client_msg_no: clientMsgNo,
        event_id: eventId,
        event_key: 'approval',
        event_type: 'stream.snapshot',
        visibility: 'public',
        payload: snapshot,
      },
    });
    return { ok: true, event: res.data || {}, snapshot };
  }

  async sendThreadReply(session, input, lang) {
    const effLang = normalizeLocale(lang) || session.lang || 'en';
    const actor = this.resolveActor(session, input?.actor || 'bob');
    const rootMessageId = String(input?.rootMessageId || '').trim();
    const content = String(input?.content || '').trim();
    if (!/^\d+$/.test(rootMessageId) || rootMessageId === '0') {
      const err = new Error(t(effLang, 'err_invalid_root_message_id'));
      err.status = 400;
      throw err;
    }
    if (!content) {
      const err = new Error(t(effLang, 'err_empty_thread_reply'));
      err.status = 400;
      throw err;
    }
    const clientMsgNo = `th-${actor.shortLabel.toLowerCase()}-${randomId(6)}`;
    const payloadBase64 = Buffer.from(JSON.stringify({ type: 1, content }), 'utf8').toString('base64');
    const { res, data, rawText } = await this.apiFetchRaw('/message/send', {
      method: 'POST',
      body: {
        from_uid: actor.uid,
        channel_id: session.channelId,
        channel_type: 2,
        thread_root_message_id: rootMessageId,
        client_msg_no: clientMsgNo,
        header: { red_dot: 1, no_persist: 0, sync_once: 0 },
        payload: payloadBase64,
      },
    });
    if (!res.ok) {
      const err = new Error(`WuKongIM /message/send HTTP ${res.status}: ${data.msg || data.code || res.statusText}`);
      err.status = res.status;
      throw err;
    }
    const exactMsgId = rawText.match(/"message_id"\s*:\s*(\d+)/)?.[1] || String(data.message_id || '');
    return {
      ok: Number(data.reason) === 1,
      reason: Number(data.reason || 0),
      messageId: exactMsgId,
      messageSeq: Number(data.message_seq || 0),
      clientMsgNo: String(data.client_msg_no || clientMsgNo),
      threadChannelId: String(data.thread_channel_id || ''),
      threadChannelType: Number(data.thread_channel_type || 13),
      fromUid: actor.uid,
      content,
    };
  }

  async listThreadSummaries(session, input) {
    const actor = this.resolveActor(session, input?.actor || 'alice');
    const rootMessageIds = Array.isArray(input?.rootMessageIds)
      ? input.rootMessageIds.map((x) => String(x || '').trim()).filter((x) => /^\d+$/.test(x) && x !== '0')
      : [];
    if (rootMessageIds.length === 0) return { summaries: [] };
    const data = await this.apiJSON('/channel/thread/summaries', {
      method: 'POST',
      body: {
        login_uid: actor.uid,
        channel_id: session.channelId,
        channel_type: 2,
        root_message_ids: rootMessageIds,
        include_last_reply: 1,
      },
    });
    const summaries = (Array.isArray(data?.summaries) ? data.summaries : []).map((s) => ({
      rootMessageId: String(s.root_message_id || ''),
      threadChannelId: String(s.thread_channel_id || ''),
      threadChannelType: Number(s.thread_channel_type || 13),
      replyCount: Number(s.reply_count || 0),
      lastReplySeq: Number(s.last_reply_seq || 0),
      lastReplyContent: s.last_reply?.payload ? decodeBase64Payload(s.last_reply.payload) : '',
      lastReplyFromUid: String(s.last_reply?.from_uid || ''),
    }));
    return { summaries };
  }

  async getThreadHistory(session, { actor: actorKey = 'alice', threadChannelId }, lang) {
    const effLang = normalizeLocale(lang) || session.lang || 'en';
    const actor = this.resolveActor(session, actorKey);
    const tid = String(threadChannelId || '').trim();
    if (!tid.startsWith('t1/2/')) {
      const err = new Error(t(effLang, 'err_invalid_thread_channel_id'));
      err.status = 400;
      throw err;
    }
    const data = await this.apiJSON('/channel/messagesync', {
      method: 'POST',
      body: {
        login_uid: actor.uid,
        channel_id: tid,
        channel_type: 13,
        start_message_seq: 0,
        limit: 100,
        pull_mode: 0,
      },
    });
    const messages = (Array.isArray(data?.messages) ? data.messages : []).map((m) => ({
      messageId: String(m.message_idstr || m.message_id || ''),
      messageSeq: Number(m.message_seq || 0),
      clientMsgNo: String(m.client_msg_no || ''),
      fromUid: String(m.from_uid || ''),
      timestamp: Number(m.timestamp || 0),
      content: decodeBase64Payload(m.payload),
    })).sort((a, b) => a.messageSeq - b.messageSeq);
    return { threadChannelId: tid, count: messages.length, messages };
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
