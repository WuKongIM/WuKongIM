import { randomBytes, timingSafeEqual } from 'node:crypto';
import { normalizeLocale, t } from './i18n.mjs';

const IDLE_TTL_MS = 30 * 60 * 1000;
const REAP_INTERVAL_MS = 60 * 1000;
const MAX_SESSIONS = 32;

function randomId(bytes = 6) {
  return randomBytes(bytes).toString('hex');
}

function generateTraceId() {
  // WuKongIM tracectx.ValidateHeaderTraceID requires a 32-char hexadecimal trace id (16 bytes).
  return randomBytes(16).toString('hex');
}

function safeEqual(a, b) {
  const left = Buffer.from(String(a || ''));
  const right = Buffer.from(String(b || ''));
  if (left.length !== right.length || left.length === 0) return false;
  return timingSafeEqual(left, right);
}

const REASON_NAMES = {
  0: 'ReasonUnknown',
  1: 'ReasonSuccess',
  2: 'ReasonAuthFail',
  3: 'ReasonSubscriberNotExist',
  4: 'ReasonInBlacklist',
  5: 'ReasonChannelNotExist',
  13: 'ReasonNotInWhitelist',
  19: 'ReasonBan',
  25: 'ReasonSendBan',
};

function pause(ms) {
  return new Promise((r) => setTimeout(r, ms));
}

export class TraceXRayManager {
  constructor({ apiUrl, wsUrl = '' }) {
    this.apiUrl = apiUrl.replace(/\/+$/, '');
    this.wsUrl = wsUrl;
    this.sessions = new Map();
    this.reapTimer = setInterval(() => this.reapExpired(), REAP_INTERVAL_MS);
    this.reapTimer.unref();
  }

  async apiJSON(path, opts = {}) {
    const headers = { ...(opts.headers || {}) };
    if (opts.body !== undefined) headers['Content-Type'] = 'application/json';
    const res = await fetch(`${this.apiUrl}${path}`, {
      method: opts.method || 'GET',
      headers,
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
      const err = new Error(`WuKongIM ${path} HTTP ${res.status}: ${data.msg || data.error || data.code || data.raw || res.statusText}`);
      err.status = res.status;
      err.payload = data;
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

  async fetchClusterSafe(lang = 'en') {
    try {
      const data = await this.apiJSON('/debug/cluster', { timeoutMs: 3000 });
      return { available: true, ...data };
    } catch (err) {
      return { available: false, error: err?.message || t(lang, 'errClusterUnavailable'), slots: [] };
    }
  }

  async fetchTopSafe(lang = 'en') {
    try {
      const data = await this.apiJSON('/top/v1/snapshot?view=all&window=2s', { timeoutMs: 3000 });
      return { available: true, ...data };
    } catch (err) {
      return { available: false, warmingUp: err?.status === 503, error: err?.message || t(lang, 'errTopUnavailable') };
    }
  }

  async fetchTraceWithRetry(traceId, expectEvents = true, lang = 'en') {
    let latest = null;
    const attempts = expectEvents ? 6 : 2;
    for (let i = 0; i < attempts; i++) {
      try {
        latest = await this.apiJSON(`/debug/diagnostics/trace/${encodeURIComponent(traceId)}?limit=100`, { timeoutMs: 4000 });
        if (!expectEvents || (Array.isArray(latest.events) && latest.events.length > 0)) {
          return { available: true, ...latest };
        }
      } catch (err) {
        if (err?.status === 404) {
          return { available: false, status: 'unavailable', events: [], error: t(lang, 'errDebugApiDisabled') };
        }
        latest = { available: false, status: 'error', events: [], error: err?.message || t(lang, 'errTraceQueryFailed') };
      }
      await pause(60);
    }
    return { available: true, ...(latest || { status: 'not_found', events: [] }) };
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
    const channelId = `trace-grp-${id}`;
    const alice = {
      uid: `trace-alice-${id}`,
      label: t(sessionLang, 'aliceLabel'),
      deviceId: `trace-dev-alice-${id}`,
      deviceFlag: 1,
      token: `tok-trace-alice-${randomId(10)}`,
    };
    const bob = {
      uid: `trace-bob-${id}`,
      label: t(sessionLang, 'bobLabel'),
      deviceId: `trace-dev-bob-${id}`,
      deviceFlag: 1,
      token: `tok-trace-bob-${randomId(10)}`,
    };

    await Promise.all([this.registerToken(alice), this.registerToken(bob)]);
    await this.apiJSON('/channel', {
      method: 'POST',
      body: {
        channel_id: channelId,
        channel_type: 2,
        subscribers: [alice.uid, bob.uid],
      },
    });

    const [wsUrl, routeBatch, cluster, top] = await Promise.all([
      this.discoverWsUrl(bob.uid, sessionLang),
      this.apiJSON('/route/batch', { method: 'POST', body: [alice.uid, bob.uid] }),
      this.fetchClusterSafe(sessionLang),
      this.fetchTopSafe(sessionLang),
    ]);

    const session = {
      id,
      sessionToken,
      lang: sessionLang,
      wsUrl,
      channelId,
      channelType: 2,
      alice,
      bob,
      allowedTraceIds: new Set(),
      allowedClientMsgNos: new Set(),
      knownChannelKey: '',
      createdAt: Date.now(),
      lastUsedAt: Date.now(),
    };
    this.sessions.set(id, session);

    return {
      sessionId: id,
      sessionToken,
      wsUrl,
      channelId,
      channelType: 2,
      alice,
      bob,
      routeBatch,
      cluster,
      top,
    };
  }

  getAuthorizedSession(sessionId, sessionToken, { lang = 'en', explicitLang = null } = {}) {
    const reqLang = explicitLang || normalizeLocale(lang) || 'en';
    const s = this.sessions.get(sessionId);
    if (!s) {
      const err = new Error(t(reqLang, 'errSessionNotFound'));
      err.status = 404;
      throw err;
    }
    if (!safeEqual(s.sessionToken, sessionToken)) {
      const err = new Error(t(explicitLang || normalizeLocale(lang) || s.lang || 'en', 'errInvalidToken'));
      err.status = 401;
      throw err;
    }
    if (explicitLang) {
      s.lang = explicitLang;
      s.alice.label = t(s.lang, 'aliceLabel');
      s.bob.label = t(s.lang, 'bobLabel');
    }
    s.lastUsedAt = Date.now();
    return s;
  }

  diffSlotCommits(beforeCluster, afterCluster) {
    const beforeMap = new Map();
    for (const sl of beforeCluster?.slots || []) {
      beforeMap.set(Number(sl.slot_id), Number(sl.commit_index || 0));
    }
    const changed = [];
    for (const sl of afterCluster?.slots || []) {
      const sid = Number(sl.slot_id);
      const prev = beforeMap.get(sid);
      const curr = Number(sl.commit_index || 0);
      if (prev !== undefined && curr > prev) {
        changed.push({ slotId: sid, delta: curr - prev, commitIndex: curr });
      }
    }
    return changed;
  }

  async sendTracedMessage(sessionId, token, { content, mode = 'normal', lang = 'en', explicitLang = null } = {}) {
    const s = this.getAuthorizedSession(sessionId, token, { lang, explicitLang });
    const activeLang = s.lang || normalizeLocale(lang) || 'en';
    const cleanText = String(content || t(activeLang, 'defaultSampleMessage')).slice(0, 240);
    const traceId = generateTraceId();
    const clientMsgNo = `xray-${randomId(6)}`;
    s.allowedTraceIds.add(traceId);
    s.allowedClientMsgNos.add(clientMsgNo);

    const beforeCluster = await this.fetchClusterSafe(activeLang);
    let blockedSetup = false;

    try {
      if (mode === 'denylist') {
        await this.apiJSON('/channel/blacklist_add', {
          method: 'POST',
          body: { channel_id: s.channelId, channel_type: s.channelType, uids: [s.alice.uid] },
        });
        blockedSetup = true;
      }

      const encoded = Buffer.from(JSON.stringify({ type: 1, content: cleanText, traceId, mode }), 'utf8').toString('base64');
      const sendStarted = performance.now();
      const sendResp = await this.apiJSON('/message/send', {
        method: 'POST',
        headers: { 'X-WK-Trace-ID': traceId },
        body: {
          from_uid: s.alice.uid,
          channel_id: s.channelId,
          channel_type: s.channelType,
          client_msg_no: clientMsgNo,
          payload: encoded,
        },
      });
      const rttMs = Math.round((performance.now() - sendStarted) * 100) / 100;
      const reason = Number(sendResp.reason ?? 1);
      const accepted = reason === 1;

      const [trace, afterCluster, top] = await Promise.all([
        this.fetchTraceWithRetry(traceId, accepted, activeLang),
        this.fetchClusterSafe(activeLang),
        this.fetchTopSafe(activeLang),
      ]);

      if (trace.channel_key) {
        s.knownChannelKey = String(trace.channel_key);
      }

      return {
        traceId,
        mode,
        content: cleanText,
        clientMsgNo: String(sendResp.client_msg_no || clientMsgNo),
        messageId: String(sendResp.message_id || '0'),
        messageSeq: Number(sendResp.message_seq || 0),
        reason,
        reasonName: REASON_NAMES[reason] || `Reason(${reason})`,
        accepted,
        rttMs,
        trace,
        changedSlots: this.diffSlotCommits(beforeCluster, afterCluster),
        cluster: afterCluster,
        top,
      };
    } finally {
      if (blockedSetup) {
        await this.apiJSON('/channel/blacklist_remove', {
          method: 'POST',
          body: { channel_id: s.channelId, channel_type: s.channelType, uids: [s.alice.uid] },
        }).catch(() => {});
      }
    }
  }

  async sendBurstTraced(sessionId, token, { count = 5, prefix, lang = 'en', explicitLang = null } = {}) {
    const s = this.getAuthorizedSession(sessionId, token, { lang, explicitLang });
    const activeLang = s.lang || normalizeLocale(lang) || 'en';
    const effectivePrefix = String(prefix || t(activeLang, 'defaultBurstPrefix'));
    const n = Math.min(8, Math.max(2, Number(count || 5)));
    const beforeCluster = await this.fetchClusterSafe(activeLang);

    const items = Array.from({ length: n }, (_, idx) => {
      const traceId = generateTraceId();
      const clientMsgNo = `xray-burst-${randomId(5)}-${idx + 1}`;
      s.allowedTraceIds.add(traceId);
      s.allowedClientMsgNos.add(clientMsgNo);
      return { idx: idx + 1, traceId, clientMsgNo, text: `${effectivePrefix} #${idx + 1}` };
    });

    const t0 = performance.now();
    const sendResults = await Promise.all(
      items.map(async (item) => {
        const start = performance.now();
        const encoded = Buffer.from(JSON.stringify({ type: 1, content: item.text, traceId: item.traceId, mode: 'burst' }), 'utf8').toString('base64');
        const resp = await this.apiJSON('/message/send', {
          method: 'POST',
          headers: { 'X-WK-Trace-ID': item.traceId },
          body: {
            from_uid: s.alice.uid,
            channel_id: s.channelId,
            channel_type: s.channelType,
            client_msg_no: item.clientMsgNo,
            payload: encoded,
          },
        });
        return {
          ...item,
          rttMs: Math.round((performance.now() - start) * 100) / 100,
          messageId: String(resp.message_id || '0'),
          messageSeq: Number(resp.message_seq || 0),
          reason: Number(resp.reason ?? 1),
        };
      }),
    );
    const totalMs = Math.round((performance.now() - t0) * 100) / 100;

    const traces = await Promise.all(sendResults.map((r) => this.fetchTraceWithRetry(r.traceId, r.reason === 1, activeLang)));
    const [afterCluster, top] = await Promise.all([this.fetchClusterSafe(activeLang), this.fetchTopSafe(activeLang)]);

    const combined = sendResults.map((r, i) => {
      if (traces[i]?.channel_key) s.knownChannelKey = String(traces[i].channel_key);
      return {
        traceId: r.traceId,
        mode: 'burst',
        content: r.text,
        clientMsgNo: r.clientMsgNo,
        messageId: r.messageId,
        messageSeq: r.messageSeq,
        reason: r.reason,
        reasonName: REASON_NAMES[r.reason] || `Reason(${r.reason})`,
        accepted: r.reason === 1,
        rttMs: r.rttMs,
        trace: traces[i],
      };
    });

    const maxRecordCount = combined.reduce((acc, item) => {
      const evs = Array.isArray(item.trace?.events) ? item.trace.events : [];
      return Math.max(acc, ...evs.map((e) => Number(e.record_count || 0)));
    }, 1);

    return {
      count: n,
      totalMs,
      maxRecordCount,
      items: combined,
      changedSlots: this.diffSlotCommits(beforeCluster, afterCluster),
      cluster: afterCluster,
      top,
    };
  }

  async lookupMessage(sessionId, token, { clientMsgNo = '', channelKey = '', messageSeq = 0, lang = 'en', explicitLang = null } = {}) {
    const s = this.getAuthorizedSession(sessionId, token, { lang, explicitLang });
    const activeLang = s.lang || normalizeLocale(lang) || 'en';
    const cmn = String(clientMsgNo || '').trim();
    const ck = String(channelKey || '').trim();
    const seq = Number(messageSeq || 0);

    if (cmn) {
      if (!s.allowedClientMsgNos.has(cmn)) {
        const err = new Error(t(activeLang, 'errLookupForeignClientMsgNo'));
        err.status = 403;
        throw err;
      }
      const res = await this.apiJSON(`/debug/diagnostics/message?client_msg_no=${encodeURIComponent(cmn)}&limit=100`);
      return { selector: `client_msg_no=${cmn}`, result: res };
    }

    if (ck && seq > 0) {
      if (!s.knownChannelKey || ck !== s.knownChannelKey) {
        const err = new Error(t(activeLang, 'errLookupForeignChannelKey'));
        err.status = 403;
        throw err;
      }
      const res = await this.apiJSON(`/debug/diagnostics/message?channel_key=${encodeURIComponent(ck)}&message_seq=${seq}&limit=100`);
      return { selector: `channel_key=${ck}&message_seq=${seq}`, result: res };
    }

    const err = new Error(t(activeLang, 'errLookupMissingSelector'));
    err.status = 400;
    throw err;
  }

  async telemetry(sessionId, token, { lang = 'en', explicitLang = null } = {}) {
    const s = this.getAuthorizedSession(sessionId, token, { lang, explicitLang });
    const activeLang = s.lang || normalizeLocale(lang) || 'en';
    const [routeBatch, cluster, top] = await Promise.all([
      this.apiJSON('/route/batch', { method: 'POST', body: [s.alice.uid, s.bob.uid] }),
      this.fetchClusterSafe(activeLang),
      this.fetchTopSafe(activeLang),
    ]);
    return { routeBatch, cluster, top };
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
