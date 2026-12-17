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

export class CallSignalingManager {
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

  async registerToken({ uid, token, deviceFlag, deviceId, deviceLevel = 1 }) {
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

  async createSession(lang = 'en') {
    this.reapExpired();
    if (this.sessions.size >= MAX_SESSIONS) {
      const oldest = [...this.sessions.values()].sort((a, b) => a.lastUsedAt - b.lastUsedAt)[0];
      if (oldest) this.sessions.delete(oldest.id);
    }

    const locale = normalizeLocale(lang) || 'en';
    const id = randomId(5);
    const sessionToken = randomId(16);
    const sysUid = `calldemo-sys-${id}`;
    const cmdChannelId = `calldemo-cmd-${id}`;
    const alice = {
      uid: `calldemo-alice-${id}`,
      label: t(locale, 'aliceLabel'),
      deviceId: `call-alice-app-${id}`,
      deviceFlag: 0,
      token: `tok-call-alice-${randomId(10)}`,
    };
    const bobUid = `calldemo-bob-${id}`;
    const bobPhone = {
      uid: bobUid,
      label: t(locale, 'bobPhoneLabel'),
      deviceId: `call-bob-phone-${id}`,
      deviceFlag: 0,
      token: `tok-call-bob-phone-${randomId(10)}`,
    };
    const bobPc = {
      uid: bobUid,
      label: t(locale, 'bobPcLabel'),
      deviceId: `call-bob-pc-${id}`,
      deviceFlag: 2,
      token: `tok-call-bob-pc-${randomId(10)}`,
    };

    await this.apiJSON('/user/systemuids_add', {
      method: 'POST',
      body: { uids: [sysUid] },
    });
    await Promise.all([
      this.registerToken(alice),
      this.registerToken(bobPhone),
      this.registerToken(bobPc),
    ]);
    await this.apiJSON('/channel', {
      method: 'POST',
      body: {
        channel_id: cmdChannelId,
        channel_type: 2,
        reset: 1,
        subscribers: [sysUid, bobUid],
      },
    });
    await this.apiJSON('/message/cmd/bind', {
      method: 'POST',
      body: {
        uid: bobUid,
        channel_id: cmdChannelId,
        channel_type: 2,
      },
    });

    const wsUrl = await this.discoverWsUrl(alice.uid, locale);
    const session = {
      id,
      sessionToken,
      lang: locale,
      sysUid,
      cmdChannelId,
      wsUrl,
      alice,
      bobUid,
      bobPhone,
      bobPc,
      activeCall: null,
      ackedCmdSeq: 0,
      createdAt: Date.now(),
      lastUsedAt: Date.now(),
    };
    this.sessions.set(id, session);
    return {
      sessionId: id,
      sessionToken,
      wsUrl,
      sysUid,
      cmdChannelId,
      alice,
      bobUid,
      bobPhone,
      bobPc,
    };
  }

  applySessionLocale(s, explicitLang) {
    const next = normalizeLocale(explicitLang);
    if (next && next !== s.lang) {
      s.lang = next;
      s.alice.label = t(next, 'aliceLabel');
      s.bobPhone.label = t(next, 'bobPhoneLabel');
      s.bobPc.label = t(next, 'bobPcLabel');
    }
    return s.lang || 'en';
  }

  getAuthorizedSession(sessionId, sessionToken, lang = 'en', explicitLang = null) {
    const errLang = normalizeLocale(explicitLang || lang) || 'en';
    const s = this.sessions.get(sessionId);
    if (!s) {
      const err = new Error(t(errLang, 'errSessionNotFound'));
      err.status = 404;
      throw err;
    }
    if (!safeEqual(s.sessionToken, sessionToken)) {
      const err = new Error(t(errLang, 'errInvalidToken'));
      err.status = 401;
      throw err;
    }
    this.applySessionLocale(s, explicitLang);
    s.lastUsedAt = Date.now();
    return s;
  }

  async sendMessage({ fromUid, channelId, channelType, payload, noPersist = false, syncOnce = false, redDot = false }) {
    const clientMsgNo = `call-${randomId(6)}`;
    const encoded = Buffer.from(JSON.stringify(payload), 'utf8').toString('base64');
    const resp = await this.apiJSON('/message/send', {
      method: 'POST',
      body: {
        from_uid: fromUid,
        channel_id: channelId,
        channel_type: channelType,
        client_msg_no: clientMsgNo,
        payload: encoded,
        header: {
          no_persist: noPersist ? 1 : 0,
          sync_once: syncOnce ? 1 : 0,
          red_dot: redDot ? 1 : 0,
        },
        no_persist: noPersist ? 1 : 0,
        sync_once: syncOnce ? 1 : 0,
      },
    });
    return {
      clientMsgNo,
      messageId: String(resp.message_id || ''),
      messageSeq: Number(resp.message_seq || 0),
      reason: Number(resp.reason ?? 1),
    };
  }

  async checkBobOnline(s) {
    const rows = await this.apiJSON('/user/onlinestatus', {
      method: 'POST',
      body: [s.bobUid],
    });
    const list = Array.isArray(rows) ? rows : [];
    const bobRow = list.find((r) => r.uid === s.bobUid) || { uid: s.bobUid, online: 0 };
    return {
      uid: s.bobUid,
      online: Number(bobRow.online || 0) === 1,
      raw: bobRow,
    };
  }

  async writeCallRecord(s, { callId, mode, outcome, durationSec = 0, handledLabel = '', summary }) {
    const payload = {
      type: 1,
      kind: 'call.record',
      callId,
      mode,
      outcome,
      durationSec,
      handledLabel,
      content: summary,
      createdAt: Date.now(),
    };
    const res = await this.sendMessage({
      fromUid: s.alice.uid,
      channelId: s.bobUid,
      channelType: 1,
      payload,
      noPersist: false,
      syncOnce: false,
      redDot: true,
    });
    return { ...res, payload };
  }

  async invite(sessionId, token, { mode = 'voice', lang, explicitLang } = {}) {
    const s = this.getAuthorizedSession(sessionId, token, lang, explicitLang);
    const locale = s.lang || 'en';
    const callMode = mode === 'video' ? 'video' : 'voice';
    const callId = `call-${randomId(4)}`;
    const presence = await this.checkBobOnline(s);

    if (!presence.online) {
      const modeLabel = t(locale, callMode === 'video' ? 'modeVideoCall' : 'modeVoiceCall');
      const record = await this.writeCallRecord(s, {
        callId,
        mode: callMode,
        outcome: 'missed_offline',
        summary: t(locale, 'recordMissedOffline', { mode: modeLabel }),
      });
      s.activeCall = null;
      return {
        callId,
        mode: callMode,
        online: false,
        presence,
        record,
      };
    }

    const invitePayload = {
      type: 101,
      kind: 'call.invite',
      callId,
      mode: callMode,
      callerUid: s.alice.uid,
      callerLabel: 'Alice',
      ts: Date.now(),
    };
    const signal = await this.sendMessage({
      fromUid: s.alice.uid,
      channelId: s.bobUid,
      channelType: 1,
      payload: invitePayload,
      noPersist: true,
    });

    s.activeCall = {
      callId,
      mode: callMode,
      state: 'ringing',
      startedAt: Date.now(),
      answeredAt: 0,
      answeredBy: '',
    };
    return {
      callId,
      mode: callMode,
      online: true,
      presence,
      signal,
    };
  }

  async answer(sessionId, token, { callId, device = 'phone', lang, explicitLang } = {}) {
    const s = this.getAuthorizedSession(sessionId, token, lang, explicitLang);
    const locale = s.lang || 'en';
    const dev = device === 'pc' ? 'pc' : 'phone';
    const devLabel = t(locale, dev === 'pc' ? 'devicePc' : 'devicePhone');
    const cid = String(callId || s.activeCall?.callId || `call-${randomId(4)}`);
    const mode = s.activeCall?.mode || 'voice';

    const acceptSignal = await this.sendMessage({
      fromUid: s.bobUid,
      channelId: s.alice.uid,
      channelType: 1,
      payload: {
        type: 102,
        kind: 'call.accept',
        callId: cid,
        mode,
        answeredBy: dev,
        answeredLabel: devLabel,
        ts: Date.now(),
      },
      noPersist: true,
    });

    const stopRingCmd = await this.sendMessage({
      fromUid: s.sysUid,
      channelId: s.cmdChannelId,
      channelType: 2,
      payload: {
        type: 201,
        kind: 'call.stop_ring',
        callId: cid,
        action: 'answered',
        handledBy: dev,
        handledLabel: devLabel,
        ts: Date.now(),
      },
      syncOnce: true,
    });

    s.activeCall = {
      callId: cid,
      mode,
      state: 'connected',
      startedAt: s.activeCall?.startedAt || Date.now(),
      answeredAt: Date.now(),
      answeredBy: dev,
    };

    return {
      callId: cid,
      device: dev,
      deviceLabel: devLabel,
      acceptSignal,
      stopRingCmd,
    };
  }

  async reject(sessionId, token, { callId, device = 'phone', lang, explicitLang } = {}) {
    const s = this.getAuthorizedSession(sessionId, token, lang, explicitLang);
    const locale = s.lang || 'en';
    const dev = device === 'pc' ? 'pc' : 'phone';
    const devLabel = t(locale, dev === 'pc' ? 'devicePc' : 'devicePhone');
    const cid = String(callId || s.activeCall?.callId || `call-${randomId(4)}`);
    const mode = s.activeCall?.mode || 'voice';
    const modeLabel = t(locale, mode === 'video' ? 'modeVideoCall' : 'modeVoiceCall');

    const rejectSignal = await this.sendMessage({
      fromUid: s.bobUid,
      channelId: s.alice.uid,
      channelType: 1,
      payload: {
        type: 103,
        kind: 'call.reject',
        callId: cid,
        rejectedBy: dev,
        rejectedLabel: devLabel,
        ts: Date.now(),
      },
      noPersist: true,
    });

    const stopRingCmd = await this.sendMessage({
      fromUid: s.sysUid,
      channelId: s.cmdChannelId,
      channelType: 2,
      payload: {
        type: 201,
        kind: 'call.stop_ring',
        callId: cid,
        action: 'rejected',
        handledBy: dev,
        handledLabel: devLabel,
        ts: Date.now(),
      },
      syncOnce: true,
    });

    const record = await this.writeCallRecord(s, {
      callId: cid,
      mode,
      outcome: 'rejected',
      handledLabel: devLabel,
      summary: t(locale, 'recordRejected', { mode: modeLabel, device: devLabel }),
    });

    s.activeCall = null;
    return { callId: cid, device: dev, rejectSignal, stopRingCmd, record };
  }

  async pulseIce(sessionId, token, { callId, actor = 'alice', candidate = 'srflx 192.0.2.10:54321 udp', lang, explicitLang } = {}) {
    const s = this.getAuthorizedSession(sessionId, token, lang, explicitLang);
    const cid = String(callId || s.activeCall?.callId || '');
    const fromUid = actor === 'bob' ? s.bobUid : s.alice.uid;
    const targetChannel = actor === 'bob' ? s.alice.uid : s.bobUid;
    const signal = await this.sendMessage({
      fromUid,
      channelId: targetChannel,
      channelType: 1,
      payload: {
        type: 105,
        kind: 'call.ice',
        callId: cid,
        candidate,
        ts: Date.now(),
      },
      noPersist: true,
    });
    return { callId: cid, actor, signal };
  }

  async hangup(sessionId, token, { callId, actor = 'alice', durationSec, lang, explicitLang } = {}) {
    const s = this.getAuthorizedSession(sessionId, token, lang, explicitLang);
    const locale = s.lang || 'en';
    const cid = String(callId || s.activeCall?.callId || `call-${randomId(4)}`);
    const mode = s.activeCall?.mode || 'voice';
    const modeLabel = t(locale, mode === 'video' ? 'modeVideoCall' : 'modeVoiceCall');
    const wasConnected = s.activeCall?.state === 'connected';
    const computedSec = durationSec !== undefined
      ? Math.max(0, Math.round(Number(durationSec)))
      : (wasConnected && s.activeCall?.answeredAt ? Math.max(1, Math.round((Date.now() - s.activeCall.answeredAt) / 1000)) : 0);

    const fromUid = actor === 'bob' ? s.bobUid : s.alice.uid;
    const targetChannel = actor === 'bob' ? s.alice.uid : s.bobUid;

    const hangupSignal = await this.sendMessage({
      fromUid,
      channelId: targetChannel,
      channelType: 1,
      payload: {
        type: 104,
        kind: 'call.hangup',
        callId: cid,
        actor,
        durationSec: computedSec,
        ts: Date.now(),
      },
      noPersist: true,
    });

    const stopRingCmd = await this.sendMessage({
      fromUid: s.sysUid,
      channelId: s.cmdChannelId,
      channelType: 2,
      payload: {
        type: 201,
        kind: 'call.stop_ring',
        callId: cid,
        action: wasConnected ? 'ended' : 'cancelled',
        handledBy: actor,
        handledLabel: actor === 'alice' ? t(locale, 'aliceLabel') : 'Bob',
        ts: Date.now(),
      },
      syncOnce: true,
    });

    const mm = String(Math.floor(computedSec / 60)).padStart(2, '0');
    const ss = String(computedSec % 60).padStart(2, '0');
    const summary = wasConnected
      ? t(locale, 'recordCompleted', { mode: modeLabel, duration: `${mm}:${ss}` })
      : t(locale, 'recordCancelled', { mode: modeLabel });
    const record = await this.writeCallRecord(s, {
      callId: cid,
      mode,
      outcome: wasConnected ? 'completed' : 'cancelled',
      durationSec: computedSec,
      summary,
    });

    s.activeCall = null;
    return { callId: cid, wasConnected, durationSec: computedSec, hangupSignal, stopRingCmd, record };
  }

  async syncHistory(sessionId, token, { role = 'bob', lang, explicitLang } = {}) {
    const s = this.getAuthorizedSession(sessionId, token, lang, explicitLang);
    const loginUid = role === 'alice' ? s.alice.uid : s.bobUid;
    const peerChannel = role === 'alice' ? s.bobUid : s.alice.uid;
    const raw = await this.apiJSON('/channel/messagesync', {
      method: 'POST',
      body: {
        login_uid: loginUid,
        channel_id: peerChannel,
        channel_type: 1,
        start_message_seq: 0,
        end_message_seq: 0,
        limit: 50,
        pull_mode: 1,
      },
    });
    const list = Array.isArray(raw.messages) ? raw.messages : [];
    const records = list.map((m) => ({
      messageId: String(m.message_id || ''),
      messageSeq: Number(m.message_seq || 0),
      fromUid: String(m.from_uid || ''),
      timestamp: Number(m.timestamp || 0),
      payload: decodeBase64JSON(m.payload),
    }));
    return { loginUid, peerChannel, count: records.length, records };
  }

  async drainCmdAndCheckConversations(sessionId, token, { lang, explicitLang } = {}) {
    const s = this.getAuthorizedSession(sessionId, token, lang, explicitLang);
    const syncRaw = await this.apiJSON('/message/sync', {
      method: 'POST',
      body: {
        uid: s.bobUid,
        message_seq: s.ackedCmdSeq,
        limit: 50,
      },
    });
    const cmds = Array.isArray(syncRaw) ? syncRaw : [];
    let maxSeq = s.ackedCmdSeq;
    for (const item of cmds) {
      maxSeq = Math.max(maxSeq, Number(item.message_seq || 0));
    }
    if (maxSeq > s.ackedCmdSeq) {
      await this.apiJSON('/message/syncack', {
        method: 'POST',
        body: {
          uid: s.bobUid,
          last_message_seq: maxSeq,
        },
      });
      s.ackedCmdSeq = maxSeq;
    }
    const convsRaw = await this.apiJSON('/conversation/list', {
      method: 'POST',
      body: { uid: s.bobUid, limit: 20 },
    });
    const convs = Array.isArray(convsRaw.conversations) ? convsRaw.conversations : [];
    const cmdPolluted = convs.some((c) => String(c.channel_id || '').includes('____cmd') || c.channel_id === s.cmdChannelId);
    return {
      drained: cmds.length,
      ackedCmdSeq: s.ackedCmdSeq,
      conversationCount: convs.length,
      cmdPolluted,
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
