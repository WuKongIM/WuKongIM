import { randomUUID } from 'node:crypto';

const MAX_SESSIONS = 8;
const IDLE_TTL_MS = 60 * 60 * 1000;
const CHANNEL_TYPE_AGENT_GROUP = 12;
const CHANNEL_TYPE_THREAD = 13;
const REASON_SUCCESS = 1;
const REASON_NOT_ALLOW_SEND = 11;
const REASON_AGENT_LOOP_LIMIT_EXCEEDED = 31;

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

function encodeBase64JSON(obj) {
  return Buffer.from(JSON.stringify(obj), 'utf8').toString('base64');
}

function decodePayload(raw) {
  if (raw && typeof raw === 'object') {
    return {
      text: typeof raw.content === 'string' ? raw.content : JSON.stringify(raw),
      json: raw,
    };
  }
  if (typeof raw === 'string') {
    try {
      const decoded = Buffer.from(raw, 'base64').toString('utf8');
      const obj = JSON.parse(decoded);
      if (obj && typeof obj === 'object') {
        return {
          text: typeof obj.content === 'string' ? obj.content : decoded,
          json: obj,
        };
      }
      return { text: decoded, json: null };
    } catch {
      return { text: raw, json: null };
    }
  }
  return { text: '', json: null };
}

class AgentWSClient {
  constructor({ wsUrl, uid, token, deviceId, onRecv, onEvent }) {
    this.wsUrl = wsUrl;
    this.uid = uid;
    this.token = token;
    this.deviceId = deviceId;
    this.onRecv = onRecv;
    this.onEvent = onEvent;
    this.ws = null;
    this.seq = 0;
    this.pending = new Map();
    this.connected = false;
    this.closed = false;
    this.pingTimer = null;
  }

  async connect() {
    if (this.closed) throw new Error('ws client closed');
    await new Promise((resolve, reject) => {
      const ws = new WebSocket(this.wsUrl);
      this.ws = ws;
      const timer = setTimeout(() => {
        try { ws.close(); } catch {}
        reject(new Error(`ws open timeout for ${this.uid}`));
      }, 6000);

      ws.addEventListener('open', () => {
        clearTimeout(timer);
        resolve();
      });
      ws.addEventListener('error', () => {
        clearTimeout(timer);
        reject(new Error(`ws connect error for ${this.uid}`));
      });
      ws.addEventListener('message', (ev) => this.#handleRaw(ev.data));
      ws.addEventListener('close', () => {
        this.connected = false;
        this.#failPending(new Error('ws closed'));
        if (this.pingTimer) {
          clearInterval(this.pingTimer);
          this.pingTimer = null;
        }
      });
    });

    const rep = await this.#call('connect', {
      uid: this.uid,
      token: this.token,
      deviceId: this.deviceId,
      deviceFlag: 1,
      clientTimestamp: Date.now(),
    });
    if (rep.error) {
      throw new Error(`ws auth rejected for ${this.uid}: ${rep.error.code} ${rep.error.message}`);
    }
    this.connected = true;
    this.pingTimer = setInterval(() => {
      if (this.connected && !this.closed) {
        this.#call('ping', {}).catch(() => {});
      }
    }, 25000);
    if (typeof this.pingTimer.unref === 'function') this.pingTimer.unref();
  }

  async send({ channelId, channelType, clientMsgNo, payload, agentRouting }) {
    const params = {
      channelId,
      channelType,
      clientMsgNo: clientMsgNo || `sw-${randomUUID().slice(0, 12)}`,
      payload,
    };
    if (agentRouting) {
      params.agentRouting = agentRouting;
    }
    const rep = await this.#call('send', params);
    if (rep.error) {
      return {
        accepted: false,
        reasonCode: Number(rep.error.code || 0),
        reasonText: String(rep.error.message || 'error'),
        clientMsgNo: params.clientMsgNo,
      };
    }
    const result = rep.result || {};
    const rc = Number(result.reasonCode ?? REASON_SUCCESS);
    return {
      accepted: rc === REASON_SUCCESS,
      reasonCode: rc,
      reasonText: rc === REASON_SUCCESS ? 'ReasonSuccess' : `Reason(${rc})`,
      messageId: String(result.messageId || ''),
      messageSeq: Number(result.messageSeq || 0),
      clientMsgNo: params.clientMsgNo,
    };
  }

  close() {
    this.closed = true;
    this.connected = false;
    if (this.pingTimer) {
      clearInterval(this.pingTimer);
      this.pingTimer = null;
    }
    this.#failPending(new Error('ws client closed'));
    if (this.ws) {
      try { this.ws.close(); } catch {}
      this.ws = null;
    }
  }

  #call(method, params) {
    if (!this.ws || this.ws.readyState !== WebSocket.OPEN) {
      return Promise.reject(new Error(`ws not open for ${this.uid}`));
    }
    const id = `${this.uid}-${++this.seq}`;
    const body = JSON.stringify({ jsonrpc: '2.0', id, method, params });
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new Error(`ws ${method} timeout for ${this.uid}`));
      }, 10000);
      this.pending.set(id, {
        resolve: (v) => { clearTimeout(timer); resolve(v); },
        reject: (e) => { clearTimeout(timer); reject(e); },
      });
      try {
        this.ws.send(body);
      } catch (err) {
        clearTimeout(timer);
        this.pending.delete(id);
        reject(err);
      }
    });
  }

  #failPending(err) {
    for (const [id, entry] of this.pending.entries()) {
      this.pending.delete(id);
      entry.reject(err);
    }
  }

  #handleRaw(rawData) {
    let msg;
    try {
      msg = JSON.parse(typeof rawData === 'string' ? rawData : String(rawData));
    } catch {
      return;
    }
    if (msg.id !== undefined && msg.id !== null && !msg.method) {
      const key = String(msg.id);
      const entry = this.pending.get(key);
      if (entry) {
        this.pending.delete(key);
        entry.resolve(msg);
      }
      return;
    }
    if (msg.method === 'recv' && msg.params) {
      const p = msg.params;
      if (this.ws && this.ws.readyState === WebSocket.OPEN) {
        try {
          this.ws.send(JSON.stringify({
            jsonrpc: '2.0',
            method: 'recvack',
            params: {
              messageId: String(p.messageId || ''),
              messageSeq: Number(p.messageSeq || 0),
              ...(p.header ? { header: p.header } : {}),
            },
          }));
        } catch {}
      }
      if (this.onRecv) this.onRecv(p);
      return;
    }
    if (msg.method === 'event' && msg.params) {
      if (this.onEvent) this.onEvent(msg.params);
    }
  }
}

export class SwarmManager {
  constructor({ apiUrl }) {
    this.apiUrl = apiUrl.replace(/\/+$/, '');
    this.sessions = new Map();
    this.gcTimer = setInterval(() => this.#gcIdle(), 5 * 60 * 1000);
    if (typeof this.gcTimer.unref === 'function') this.gcTimer.unref();
  }

  async closeAll() {
    clearInterval(this.gcTimer);
    for (const session of this.sessions.values()) {
      this.#disposeSession(session);
    }
    this.sessions.clear();
  }

  #gcIdle() {
    const now = Date.now();
    for (const [id, s] of this.sessions.entries()) {
      if (now - s.lastActiveAt > IDLE_TTL_MS) {
        this.#disposeSession(s);
        this.sessions.delete(id);
      }
    }
  }

  #disposeSession(session) {
    session.closed = true;
    for (const client of session.agents.values()) {
      client.close();
    }
    session.agents.clear();
    for (const res of session.sseClients) {
      try { res.end(); } catch {}
    }
    session.sseClients.clear();
  }

  async #api(method, path, body) {
    const res = await fetch(this.apiUrl + path, {
      method,
      headers: body !== undefined ? { 'Content-Type': 'application/json' } : undefined,
      body: body !== undefined ? JSON.stringify(body) : undefined,
      signal: AbortSignal.timeout(10000),
    });
    const text = await res.text();
    let json = null;
    try { json = text ? JSON.parse(text) : null; } catch {}
    if (!res.ok) {
      const err = new Error(`WuKongIM ${method} ${path} failed (${res.status}): ${text}`);
      err.status = res.status;
      err.payload = json;
      throw err;
    }
    return json;
  }

  async createSession() {
    this.#gcIdle();
    if (this.sessions.size >= MAX_SESSIONS) {
      const oldest = [...this.sessions.values()].sort((a, b) => a.lastActiveAt - b.lastActiveAt)[0];
      if (oldest) {
        this.#disposeSession(oldest);
        this.sessions.delete(oldest.id);
      }
    }

    const short = randomUUID().replace(/-/g, '').slice(0, 8);
    const sessionId = `sw-${short}`;
    const channelId = `swarm-${short}`;
    const prefix = `sw_${short}`;
    const members = [
      { key: 'human', uid: `${prefix}_human`, label: '人类负责人 (You)', role: 'human', actor_kind: 'human', wake_mode: 'always', read_only: false },
      { key: 'coord', uid: `${prefix}_coord`, label: 'Coordinator (调度官)', role: 'coordinator', actor_kind: 'agent', wake_mode: 'always', read_only: false },
      { key: 'coder', uid: `${prefix}_coder`, label: 'Coder (诊断工程师)', role: 'agent', actor_kind: 'agent', wake_mode: 'targeted', read_only: false },
      { key: 'reviewer', uid: `${prefix}_reviewer`, label: 'Reviewer (安全评审)', role: 'agent', actor_kind: 'agent', wake_mode: 'targeted', read_only: false },
      { key: 'audit', uid: `${prefix}_audit`, label: 'Auditor (只读合规)', role: '', actor_kind: 'agent', wake_mode: 'always', read_only: true },
    ];

    const route = await this.#api('GET', `/route?uid=${encodeURIComponent(members[0].uid)}`);
    const wsUrl = this.#normalizeWSUrl(route?.ws_addr || route?.wss_addr);
    if (!wsUrl) throw new Error('WuKongIM /route returned no ws_addr');

    const tokens = {};
    for (const m of members) {
      const tok = `tok-${short}-${m.key}`;
      tokens[m.uid] = tok;
      await this.#api('POST', '/user/token', {
        uid: m.uid,
        token: tok,
        device_flag: 1,
        device_level: 1,
      });
    }

    await this.#api('POST', '/channel', {
      channel_id: channelId,
      channel_type: CHANNEL_TYPE_AGENT_GROUP,
      reset: 1,
      agent_group_policy: {
        max_consecutive_agent_turns: 4,
        max_hop_depth: 6,
      },
      member_specs: members.map((m) => (
        m.role
          ? { uid: m.uid, role: m.role }
          : { uid: m.uid, actor_kind: m.actor_kind, wake_mode: m.wake_mode, read_only: m.read_only }
      )),
    });

    const session = {
      id: sessionId,
      channelId,
      channelType: CHANNEL_TYPE_AGENT_GROUP,
      wsUrl,
      humanUid: members[0].uid,
      humanToken: tokens[members[0].uid],
      uids: {
        human: members[0].uid,
        coord: members[1].uid,
        coder: members[2].uid,
        reviewer: members[3].uid,
        audit: members[4].uid,
      },
      labels: Object.fromEntries(members.map((m) => [m.uid, m.label])),
      keysByUid: Object.fromEntries(members.map((m) => [m.uid, m.key])),
      agents: new Map(),
      telemetry: Object.fromEntries(members.map((m) => [m.uid, {
        uid: m.uid,
        key: m.key,
        label: m.label,
        connected: m.key === 'human',
        recvCount: 0,
        streamEventCount: 0,
        lastHopDepth: 0,
        lastTraceId: '',
        lastWokenAt: 0,
      }])),
      auditLog: [],
      threadRoots: new Set(),
      loopFrozen: null,
      seenInbound: new Set(),
      sseClients: new Set(),
      lastActiveAt: Date.now(),
      closed: false,
    };

    try {
      for (const m of members.slice(1)) {
        const client = new AgentWSClient({
          wsUrl,
          uid: m.uid,
          token: tokens[m.uid],
          deviceId: `swarm-${m.key}-${short}`,
          onRecv: (p) => this.#onAgentRecv(session, m.key, m.uid, p),
          onEvent: (p) => this.#onAgentEvent(session, m.key, m.uid, p),
        });
        await client.connect();
        session.agents.set(m.key, client);
        session.telemetry[m.uid].connected = true;
      }
    } catch (err) {
      this.#disposeSession(session);
      throw err;
    }

    this.sessions.set(sessionId, session);
    this.#pushAudit(session, 'system', `已创建 AgentGroup (${channelId})，4 个 Agent 已通过真实 JSON-RPC WebSocket 上线`);
    return {
      session_id: session.id,
      channel_id: session.channelId,
      channel_type: CHANNEL_TYPE_AGENT_GROUP,
      ws_url: session.wsUrl,
      human_uid: session.humanUid,
      human_token: session.humanToken,
      uids: session.uids,
      labels: session.labels,
    };
  }

  getSession(sessionId) {
    const s = this.sessions.get(sessionId);
    if (!s || s.closed) {
      const err = new Error('session not found');
      err.status = 404;
      throw err;
    }
    s.lastActiveAt = Date.now();
    return s;
  }

  deleteSession(sessionId) {
    const s = this.sessions.get(sessionId);
    if (!s) return false;
    this.#disposeSession(s);
    this.sessions.delete(sessionId);
    return true;
  }

  attachTelemetrySSE(sessionId, res) {
    const s = this.getSession(sessionId);
    if (s.sseClients.size >= 16) {
      res.writeHead(429, { 'Content-Type': 'application/json; charset=utf-8' });
      res.end(JSON.stringify({ error: 'too many telemetry streams for this session' }));
      return;
    }
    res.writeHead(200, {
      'Content-Type': 'text/event-stream; charset=utf-8',
      'Cache-Control': 'no-cache, no-transform',
      Connection: 'keep-alive',
    });
    s.sseClients.add(res);
    this.#sendSSE(res, 'snapshot', this.#telemetrySnapshot(s));
    const keepalive = setInterval(() => {
      try { res.write(': ping\n\n'); } catch {}
    }, 20000);
    if (typeof keepalive.unref === 'function') keepalive.unref();
    res.on('close', () => {
      clearInterval(keepalive);
      s.sseClients.delete(res);
    });
  }

  async getState(sessionId) {
    const s = this.getSession(sessionId);
    const membersResp = await this.#api(
      'GET',
      `/channel/members?channel_id=${encodeURIComponent(s.channelId)}&channel_type=${CHANNEL_TYPE_AGENT_GROUP}&limit=64`,
    );
    let summaries = [];
    if (s.threadRoots.size > 0) {
      try {
        const sumResp = await this.#api('POST', '/channel/thread/summaries', {
          login_uid: s.humanUid,
          channel_id: s.channelId,
          channel_type: CHANNEL_TYPE_AGENT_GROUP,
          root_message_ids: [...s.threadRoots],
          include_last_reply: 1,
        });
        summaries = Array.isArray(sumResp?.summaries) ? sumResp.summaries : [];
      } catch {}
    }
    return {
      session_id: s.id,
      channel_id: s.channelId,
      channel_type: CHANNEL_TYPE_AGENT_GROUP,
      policy: membersResp?.agent_group_policy || { max_consecutive_agent_turns: 4, max_hop_depth: 6 },
      members: (membersResp?.members || []).map((m) => ({
        ...m,
        key: s.keysByUid[m.uid] || '',
        label: s.labels[m.uid] || m.uid,
        telemetry: s.telemetry[m.uid] || null,
      })),
      loop_frozen: s.loopFrozen,
      audit_log: s.auditLog.slice(-40),
      thread_summaries: summaries,
    };
  }

  async updateMemberAttributes(sessionId, updates) {
    const s = this.getSession(sessionId);
    const res = await this.#api('POST', '/channel/member_attributes', {
      channel_id: s.channelId,
      channel_type: CHANNEL_TYPE_AGENT_GROUP,
      updates,
    });
    this.#pushAudit(s, 'policy', `原地更新成员属性：${updates.map((u) => `${s.keysByUid[u.uid] || u.uid}`).join(', ')}`);
    this.#broadcastTelemetry(s);
    return res;
  }

  async updatePolicy(sessionId, policy) {
    const s = this.getSession(sessionId);
    const res = await this.#api('POST', '/channel/info', {
      channel_id: s.channelId,
      channel_type: CHANNEL_TYPE_AGENT_GROUP,
      agent_group_policy: policy,
    });
    this.#pushAudit(s, 'policy', `更新反循环策略：max_turns=${policy.max_consecutive_agent_turns}, max_hop=${policy.max_hop_depth}`);
    this.#broadcastTelemetry(s);
    return res;
  }

  async syncMessages(sessionId, { channelId, channelType, limit = 50 }) {
    const s = this.getSession(sessionId);
    const targetId = channelId ? String(channelId).trim() : s.channelId;
    const targetType = Number(channelType || CHANNEL_TYPE_AGENT_GROUP);
    const expectedEncodedParent = Buffer.from(s.channelId, 'utf8').toString('base64url');
    const isMainRoom = targetType === CHANNEL_TYPE_AGENT_GROUP && targetId === s.channelId;
    const isOwnThread =
      targetType === CHANNEL_TYPE_THREAD &&
      targetId.startsWith('t1/12/') &&
      targetId.endsWith(`/${expectedEncodedParent}`);
    if (!isMainRoom && !isOwnThread) {
      const err = new Error('sync channel must match this session AgentGroup or one of its derived threads');
      err.status = 400;
      throw err;
    }
    return this.#api('POST', '/channel/messagesync', {
      login_uid: s.humanUid,
      channel_id: targetId,
      channel_type: targetType,
      limit: Math.min(Math.max(Number(limit) || 50, 1), 100),
      pull_mode: 1,
      include_event_meta: 1,
      event_summary_mode: 'full',
    });
  }

  async testReadOnlySend(sessionId) {
    const s = this.getSession(sessionId);
    const auditClient = s.agents.get('audit');
    if (!auditClient) throw new Error('audit agent not connected');
    const ack = await auditClient.send({
      channelId: s.channelId,
      channelType: CHANNEL_TYPE_AGENT_GROUP,
      payload: { type: 1, content: '尝试以只读身份发信（应被内核拦截）' },
    });
    this.#pushAudit(
      s,
      ack.accepted ? 'warn' : 'guard',
      `Auditor(read_only=true) 尝试发信 → reasonCode=${ack.reasonCode} (${ack.reasonCode === REASON_NOT_ALLOW_SEND ? '内核已拦截 NotAllowSend' : ack.reasonText})`,
    );
    this.#broadcastTelemetry(s);
    return ack;
  }

  #normalizeWSUrl(raw) {
    if (!raw || typeof raw !== 'string') return '';
    const trimmed = raw.trim();
    if (trimmed.startsWith('ws://') || trimmed.startsWith('wss://')) return trimmed;
    return `ws://${trimmed}`;
  }

  #telemetrySnapshot(s) {
    return {
      telemetry: Object.values(s.telemetry),
      loop_frozen: s.loopFrozen,
      audit_log: s.auditLog.slice(-40),
      thread_roots: [...s.threadRoots],
    };
  }

  #broadcastTelemetry(s) {
    if (s.closed) return;
    const snap = this.#telemetrySnapshot(s);
    for (const res of s.sseClients) {
      this.#sendSSE(res, 'snapshot', snap);
    }
  }

  #sendSSE(res, event, data) {
    try {
      res.write(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`);
    } catch {}
  }

  #pushAudit(s, kind, text, meta = null) {
    s.auditLog.push({
      id: randomUUID().slice(0, 8),
      ts: Date.now(),
      kind,
      text,
      ...(meta ? { meta } : {}),
    });
    if (s.auditLog.length > 80) {
      s.auditLog.splice(0, s.auditLog.length - 80);
    }
  }

  #onAgentRecv(session, key, uid, p) {
    if (session.closed) return;
    const dedupKey = `recv:${uid}:${p.messageId}:${p.channelId}`;
    if (session.seenInbound.has(dedupKey)) return;
    session.seenInbound.add(dedupKey);
    if (session.seenInbound.size > 500) {
      const first = session.seenInbound.values().next().value;
      session.seenInbound.delete(first);
    }

    const t = session.telemetry[uid];
    t.recvCount += 1;
    t.lastWokenAt = Date.now();
    if (p.agentRouting) {
      if (typeof p.agentRouting.hopDepth === 'number') t.lastHopDepth = p.agentRouting.hopDepth;
      if (p.agentRouting.traceId) t.lastTraceId = p.agentRouting.traceId;
    }

    const fromKey = session.keysByUid[p.fromUid] || p.fromUid;
    const { text } = decodePayload(p.payload);
    const isThread = Number(p.channelType) === CHANNEL_TYPE_THREAD;
    if (isThread && p.channelId) {
      const parts = String(p.channelId).split('/');
      if (parts.length >= 3 && /^\d+$/.test(parts[2])) {
        if (!session.threadRoots.has(parts[2]) && session.threadRoots.size >= 100) {
          const oldest = session.threadRoots.values().next().value;
          session.threadRoots.delete(oldest);
        }
        session.threadRoots.add(parts[2]);
      }
    }

    // Main-room human durable message clears loopFrozen indicator (Threads have independent Chain Guards).
    if (!isThread && p.fromUid === session.humanUid && session.loopFrozen) {
      session.loopFrozen = null;
      this.#pushAudit(session, 'reset', `人类消息到达 (seq=${p.messageSeq})，内核反循环计数已归零，群组恢复协作`);
    }

    if (key === 'audit') {
      const hop = p.agentRouting && typeof p.agentRouting.hopDepth === 'number' ? p.agentRouting.hopDepth : 0;
      const wake = p.agentRouting?.wakeUids?.map((u) => session.keysByUid[u] || u).join(', ') || (p.agentRouting?.wakeAll ? 'ALL' : '默认');
      this.#pushAudit(session, 'audit', `Auditor 观察到 ${fromKey} 在 ${isThread ? 'Thread' : '主群'} 发言 (hop=${hop}, wake=[${wake}])`);
      this.#broadcastTelemetry(session);
      return;
    }

    this.#pushAudit(session, 'wake', `${key} 收到真实 WS 唤醒 (from=${fromKey}, ${isThread ? 'Thread' : '主群'}, hop=${t.lastHopDepth})`);
    this.#broadcastTelemetry(session);

    // Ignore self-sent messages or empty stream base messages.
    if (p.fromUid === uid || !text.trim()) return;

    const runTurn = (label, promise) => {
      void promise.catch((err) => {
        if (!session.closed) {
          this.#pushAudit(session, 'warn', `${label} 异步处理失败：${err?.message || err}`);
          this.#broadcastTelemetry(session);
        }
      });
    };
    if (key === 'coord') {
      runTurn('coord', this.#handleCoordTurn(session, p, text, isThread));
    } else if (key === 'coder') {
      runTurn('coder', this.#handleCoderTurn(session, p, text, isThread));
    } else if (key === 'reviewer') {
      runTurn('reviewer', this.#handleReviewerTurn(session, p, text, isThread));
    }
  }

  #onAgentEvent(session, key, uid, p) {
    if (session.closed) return;
    let data = null;
    try { data = typeof p.data === 'string' ? JSON.parse(p.data) : p.data; } catch {}
    const eventType = data?.event_type || p.type || '';
    const eventId = data?.event_id || p.id || '';
    const dedupKey = `evt:${uid}:${eventId}:${eventType}`;
    if (eventId && session.seenInbound.has(dedupKey)) return;
    if (eventId) {
      session.seenInbound.add(dedupKey);
      if (session.seenInbound.size > 500) {
        const first = session.seenInbound.values().next().value;
        session.seenInbound.delete(first);
      }
    }

    const t = session.telemetry[uid];
    t.streamEventCount += 1;
    t.lastWokenAt = Date.now();
    if (data?.agent_routing?.trace_id) t.lastTraceId = data.agent_routing.trace_id;

    if (key === 'audit' && eventType === 'stream.finish') {
      this.#pushAudit(session, 'audit', `Auditor 观察到流式终态 stream.finish (clientMsgNo=${data?.client_msg_no || ''})`);
    }
    if (key !== 'audit' && eventType === 'stream.finish') {
      this.#pushAudit(session, 'handoff', `${key} 收到延迟流式交接 stream.finish（此前 stream.delta 全程静默）`);
    }
    this.#broadcastTelemetry(session);

    if (key === 'reviewer' && eventType === 'stream.finish' && data?.from_uid !== uid) {
      void this.#handleReviewerAfterStreamFinish(session, data).catch((err) => {
        if (!session.closed) {
          this.#pushAudit(session, 'warn', `reviewer stream.finish 异步处理失败：${err?.message || err}`);
          this.#broadcastTelemetry(session);
        }
      });
    }
  }

  async #handleCoordTurn(session, p, text, isThread) {
    if (session.closed || isThread) return;
    if (p.fromUid !== session.humanUid) return;

    await sleep(220);
    if (session.closed) return;
    const coord = session.agents.get('coord');
    if (!coord) return;

    const traceId = p.agentRouting?.traceId || `tr-${randomUUID().slice(0, 8)}`;
    const causationMsgId = String(p.messageId || '');

    // Scenario 3: Anti-loop drill.
    if (text.includes('#loop') || text.includes('反循环') || text.includes('死循环')) {
      const ack = await coord.send({
        channelId: session.channelId,
        channelType: CHANNEL_TYPE_AGENT_GROUP,
        payload: { type: 1, content: '[调度官] 启动反循环压力演练：委派 Coder 与 Reviewer 交替互评，直至触发内核 Chain Guard 熔断。' },
        agentRouting: {
          wakeUids: [session.uids.coder],
          traceId: `tr-loop-${randomUUID().slice(0, 6)}`,
          ...(causationMsgId ? { causationMsgId } : {}),
        },
      });
      this.#recordAckGuard(session, 'coord', ack, 'tr-loop');
      return;
    }

    // Direct @reviewer mention: wake only reviewer (coder stays untouched!).
    if (text.includes('@reviewer') && !text.includes('@coder')) {
      const ack = await coord.send({
        channelId: session.channelId,
        channelType: CHANNEL_TYPE_AGENT_GROUP,
        payload: { type: 1, content: '[调度官] 收到安全评审请求，仅定向唤醒 Reviewer（Coder 保持静默不消耗上下文）。' },
        agentRouting: {
          wakeUids: [session.uids.reviewer],
          traceId,
          ...(causationMsgId ? { causationMsgId } : {}),
        },
      });
      this.#recordAckGuard(session, 'coord', ack, traceId);
      return;
    }

    // Default Scenario 1: Coordinated stream handoff (coord -> coder [stream] -> reviewer [stream.finish]).
    const ack = await coord.send({
      channelId: session.channelId,
      channelType: CHANNEL_TYPE_AGENT_GROUP,
      payload: {
        type: 1,
        content: `[调度官] 已拆解任务「${text.slice(0, 40)}」→ 定向唤醒 Coder 流式分析并生成补丁，完成后通过 stream.finish 交接给 Reviewer。`,
      },
      agentRouting: {
        wakeUids: [session.uids.coder],
        traceId,
        ...(causationMsgId ? { causationMsgId } : {}),
      },
    });
    this.#recordAckGuard(session, 'coord', ack, traceId);
  }

  async #handleCoderTurn(session, p, text, isThread) {
    if (session.closed) return;
    await sleep(240);
    if (session.closed) return;
    const coder = session.agents.get('coder');
    if (!coder) return;

    const traceId = p.agentRouting?.traceId || `tr-${randomUUID().slice(0, 8)}`;
    const causationMsgId = String(p.messageId || '');

    // Thread collaboration: reply in thread waking reviewer (coord stays silent in Thread!).
    if (isThread) {
      const ack = await coder.send({
        channelId: p.channelId,
        channelType: CHANNEL_TYPE_THREAD,
        payload: {
          type: 1,
          content: `[Coder·Thread] 已在子话题定位细节：针对「${text.slice(0, 36)}」，建议在 Slot 写批次中先校验版本号再提交。请 Reviewer 复核。`,
        },
        agentRouting: {
          wakeUids: [session.uids.reviewer],
          traceId,
          ...(causationMsgId ? { causationMsgId } : {}),
        },
      });
      this.#recordAckGuard(session, 'coder', ack, traceId);
      return;
    }

    // Anti-loop drill ping-pong.
    if (traceId.startsWith('tr-loop') || text.includes('反循环') || text.includes('#loop')) {
      const hop = (p.agentRouting?.hopDepth || 0) + 1;
      const ack = await coder.send({
        channelId: session.channelId,
        channelType: CHANNEL_TYPE_AGENT_GROUP,
        payload: { type: 1, content: `[Coder·循环演练 #${hop}] 已调整方案，请 Reviewer 再次复审…` },
        agentRouting: {
          wakeUids: [session.uids.reviewer],
          traceId,
          ...(causationMsgId ? { causationMsgId } : {}),
        },
      });
      this.#recordAckGuard(session, 'coder', ack, traceId);
      return;
    }

    // Stream handoff: send stream base (setting=2) -> 4x stream.delta (reviewer silent!) -> stream.finish(wake_uids=[reviewer]).
    const clientMsgNo = `sw-stream-${randomUUID().slice(0, 10)}`;
    const baseResp = await this.#api('POST', '/message/send', {
      from_uid: session.uids.coder,
      channel_id: session.channelId,
      channel_type: CHANNEL_TYPE_AGENT_GROUP,
      client_msg_no: clientMsgNo,
      setting: 2,
      payload: encodeBase64JSON({ type: 1, content: '' }),
      agent_routing: {
        trace_id: traceId,
        ...(causationMsgId ? { causation_msg_id: causationMsgId } : {}),
      },
    });
    if (Number(baseResp?.reason) !== REASON_SUCCESS) {
      this.#recordAckGuard(session, 'coder', {
        accepted: false,
        reasonCode: Number(baseResp?.reason || 0),
        reasonText: `Reason(${baseResp?.reason})`,
      }, traceId);
      return;
    }

    const chunks = [
      '[Coder·流式诊断] 1/3 根因定位：缓存键未绑定最新策略版本号，并发更新时读取到旧快照。\n',
      '2/3 修复补丁：在 Slot FSM 原子批次中强制递增 SubscriberMutationVersion，确保远端 Writer 立即失效缓存。\n',
      '3/3 回归验证：已覆盖单节点与三节点 256-Hash-Slot 切换场景。正在通过 stream.finish 交接给 Reviewer 终审…',
    ];
    for (let i = 0; i < chunks.length; i++) {
      if (session.closed) return;
      await sleep(160);
      await this.#api('POST', '/message/event', {
        channel_id: session.channelId,
        channel_type: CHANNEL_TYPE_AGENT_GROUP,
        from_uid: session.uids.coder,
        client_msg_no: clientMsgNo,
        event_id: `${clientMsgNo}-d-${i + 1}`,
        event_type: 'stream.delta',
        visibility: 'public',
        payload: { kind: 'text', delta: chunks[i] },
      });
    }
    if (session.closed) return;
    await sleep(140);
    await this.#api('POST', '/message/event', {
      channel_id: session.channelId,
      channel_type: CHANNEL_TYPE_AGENT_GROUP,
      from_uid: session.uids.coder,
      client_msg_no: clientMsgNo,
      event_id: `${clientMsgNo}-finish`,
      event_type: 'stream.finish',
      visibility: 'public',
      payload: { snapshot: { kind: 'text', text: chunks.join('') } },
      wake_uids: [session.uids.reviewer],
    });
  }

  async #handleReviewerTurn(session, p, text, isThread) {
    if (session.closed) return;
    await sleep(240);
    if (session.closed) return;
    const reviewer = session.agents.get('reviewer');
    if (!reviewer) return;

    const traceId = p.agentRouting?.traceId || `tr-${randomUUID().slice(0, 8)}`;
    const causationMsgId = String(p.messageId || '');

    if (isThread) {
      const ack = await reviewer.send({
        channelId: p.channelId,
        channelType: CHANNEL_TYPE_THREAD,
        payload: {
          type: 1,
          content: '[Reviewer·Thread] 复核通过 ✓ 原子批次校验与回滚边界清晰，无需再唤醒调度官，结论已留存本 Thread。',
        },
        agentRouting: {
          traceId,
          ...(causationMsgId ? { causationMsgId } : {}),
        },
      });
      this.#recordAckGuard(session, 'reviewer', ack, traceId);
      return;
    }

    if (traceId.startsWith('tr-loop') || text.includes('循环演练') || text.includes('#loop')) {
      const hop = (p.agentRouting?.hopDepth || 0) + 1;
      const ack = await reviewer.send({
        channelId: session.channelId,
        channelType: CHANNEL_TYPE_AGENT_GROUP,
        payload: { type: 1, content: `[Reviewer·循环演练 #${hop}] 仍有边界待确认，退回 Coder 继续修改…` },
        agentRouting: {
          wakeUids: [session.uids.coder],
          traceId,
          ...(causationMsgId ? { causationMsgId } : {}),
        },
      });
      this.#recordAckGuard(session, 'reviewer', ack, traceId);
      return;
    }

    const ack = await reviewer.send({
      channelId: session.channelId,
      channelType: CHANNEL_TYPE_AGENT_GROUP,
      payload: {
        type: 1,
        content: `[Reviewer] 定向安全评审完成 ✓（本次调用未唤醒 Coder）：针对「${text.slice(0, 36)}」未发现权限越界或高基数标签风险。`,
      },
      agentRouting: {
        traceId,
        ...(causationMsgId ? { causationMsgId } : {}),
      },
    });
    this.#recordAckGuard(session, 'reviewer', ack, traceId);
  }

  async #handleReviewerAfterStreamFinish(session, data) {
    if (session.closed) return;
    await sleep(220);
    if (session.closed) return;
    const reviewer = session.agents.get('reviewer');
    if (!reviewer) return;

    const traceId = data?.agent_routing?.trace_id || `tr-${randomUUID().slice(0, 8)}`;
    const causationMsgId = data?.message_id ? String(data.message_id) : '';
    const ack = await reviewer.send({
      channelId: data?.channel_id || session.channelId,
      channelType: Number(data?.channel_type || CHANNEL_TYPE_AGENT_GROUP),
      payload: {
        type: 1,
        content: '[Reviewer·流式交接评审] 已收到 Coder 的完整 stream.finish 快照（流式生成期间本节点全程静默）。补丁审查通过 ✓ 建议合入。',
      },
      agentRouting: {
        traceId,
        ...(causationMsgId ? { causationMsgId } : {}),
      },
    });
    this.#recordAckGuard(session, 'reviewer', ack, traceId);
  }

  #recordAckGuard(session, agentKey, ack, traceId) {
    if (ack.accepted) return;
    if (ack.reasonCode === REASON_AGENT_LOOP_LIMIT_EXCEEDED) {
      session.loopFrozen = {
        rejectedBy: agentKey,
        reasonCode: REASON_AGENT_LOOP_LIMIT_EXCEEDED,
        traceId,
        at: Date.now(),
      };
      this.#pushAudit(
        session,
        'guard',
        `⛔ 内核 Chain Guard 触发熔断！${agentKey} 发送被同步拒绝 (reasonCode=31 ReasonAgentLoopLimitExceeded)，等待人类发言重置`,
        session.loopFrozen,
      );
      this.#broadcastTelemetry(session);
      return;
    }
    this.#pushAudit(session, 'warn', `${agentKey} 发送被拒绝：reasonCode=${ack.reasonCode} (${ack.reasonText})`);
    this.#broadcastTelemetry(session);
  }
}
