import { randomUUID, timingSafeEqual } from 'node:crypto';
import { setTimeout as pause } from 'node:timers/promises';
import { WKIM, WKIMEvent } from 'easyjssdk';
import { completionURL, streamCompletion } from './.runtime/model.js';
import {
  noticeForStatus,
  resolveExplicitLocale,
  resolveLocale,
  simulatedSupportAnswer,
  t,
  visitorNameForKey,
} from './i18n.mjs';

class PublicError extends Error {
  constructor(status, message) { super(message); this.status = status; }
}
const reject = (status, message) => { throw new PublicError(status, message); };
const decodePayload = payload => {
  if (typeof payload !== 'string') return payload || {};
  try { return JSON.parse(Buffer.from(payload, 'base64')); } catch { return {}; }
};
const roomView = room => {
  const lang = room.work.lang || 'en';
  const visitorName = room.visitor.key ? visitorNameForKey(room.visitor.key, lang) : room.visitor.name;
  const preview = room.hasPreview ? room.preview : t(lang, 'previewNewConsultation');
  const error = room.errorKey ? t(lang, room.errorKey) : room.error;
  return {
    id: room.id,
    channelId: room.channelId,
    visitorId: room.visitor.id,
    visitorName,
    status: room.status,
    revision: room.revision,
    generating: !!room.generation || !!room.pendingQuestion,
    unconfirmed: !!room.unconfirmed,
    error,
    preview,
    updatedAt: room.updatedAt,
  };
};

// This loopback Demo owns support business state. WuKongIM still owns all message
// persistence, cluster routing, SDK delivery and offline stream projections.
export function createSupport(api) {
  const workspaces = new Map();
  let activeModels = 0, creating = 0, closing = false;
  const record = (work, kind, room, detail = '') => {
    work.logs.push({time: new Date().toISOString(), kind, roomId: room?.id, detail});
    if (work.logs.length > 160) work.logs.shift();
  };
  async function product(route, body, lang = 'en') {
    let response, value;
    try {
      response = await fetch(new URL(route, api), {method: body === undefined ? 'GET' : 'POST', headers: {'content-type': 'application/json'}, body: body === undefined ? undefined : JSON.stringify(body), signal: AbortSignal.timeout(10000), redirect: 'error'});
      value = await response.json();
    } catch { reject(503, t(lang, 'errImUnavailable')); }
    if (!response.ok || value.status && value.status !== 200) reject(503, t(lang, 'errImUnconfirmed'));
    return value;
  }
  // One bounded lane per conversation orders writes and handoff fences.
  function serial(room, fn, lang = room.work.lang || 'en') {
    if (room.queued >= 24) return Promise.reject(new PublicError(429, t(lang, 'errRoomBusy')));
    room.queued++;
    const next = room.lane.then(fn);
    room.lane = next.catch(() => {}).finally(() => { room.queued--; });
    return next;
  }
  async function send(client, room, payload, key = randomUUID(), stream = false, lang = room.work.lang || 'en') {
    let ack;
    try { ack = await client.send(room.channelId, 2, payload, {clientMsgNo: key, setting: {stream}}); }
    catch { reject(503, t(lang, 'errSendUnconfirmed')); }
    if (ack.reasonCode !== 1) reject(503, t(lang, 'errMessageRejected'));
    return ack;
  }
  // State changes are ordinary persisted SDK messages, so separate windows see
  // the same ownership transition and history can restore the system timeline.
  async function publish(room, status = room.status) {
    const lang = room.work.lang || 'en';
    const next = {...roomView(room), status, revision: room.revision + 1, updatedAt: Date.now()};
    await send(room.work.agent.client, room, {type: 2001, support: next, notice: noticeForStatus(status, lang)}, randomUUID(), false, lang);
    room.status = status; room.revision = next.revision; room.updatedAt = next.updatedAt;
    record(room.work, t(lang, 'logRoomStatus'), room, status);
  }
  const projection = work => {
    const lang = work.lang || 'en';
    return {
      id: work.id,
      wsUrl: work.wsUrl,
      agent: {uid: work.agent.uid, token: work.agent.token},
      visitors: work.visitors.map(v => ({id: v.id, uid: v.uid, token: v.token, name: v.key ? visitorNameForKey(v.key, lang) : v.name})),
      rooms: [...work.rooms.values()].map(roomView),
      config: {mode: work.config.mode, url: work.config.url, model: work.config.model, keyConfigured: !!work.config.apiKey, interval: work.config.interval, text: work.config.text},
      logs: work.logs,
    };
  };
  async function connectIdentity(work, suffix, name, key = '') {
    const lang = work.lang || 'en';
    const identity = {id: randomUUID(), uid: `support-${work.id.slice(0, 8)}-${suffix}`, token: randomUUID(), name, key};
    for (const flag of [1, 2]) await product('/user/token', {uid: identity.uid, token: identity.token, device_flag: flag, device_level: 0}, lang);
    const client = WKIM.init(work.wsUrl, {uid: identity.uid, token: identity.token, deviceFlag: 2}, {singleton: false});
    identity.client = client; work.clients.push(client);
    const timer = setTimeout(() => client.disconnect(), 10000);
    try { await client.connect(); } catch { reject(503, t(lang, 'errIdentityConnectFailed')); } finally { clearTimeout(timer); }
    return identity;
  }
  async function createRoom(work, visitor) {
    const lang = work.lang || 'en';
    if (work.rooms.size + (work.creatingRooms || 0) >= 16) reject(429, t(lang, 'errMaxRooms'));
    work.creatingRooms = (work.creatingRooms || 0) + 1;
    try {
      const id = randomUUID();
      const room = {id, channelId: `support-${id}`, visitor, work, status: 'ai', revision: 0, ownership: 0, lane: Promise.resolve(), queued: 0, context: [], questions: new Map(), generation: undefined, pendingQuestion: '', error: '', errorKey: '', preview: t(lang, 'previewNewConsultation'), hasPreview: false, updatedAt: Date.now()};
      await product('/channel', {channel_id: room.channelId, channel_type: 2, subscribers: [visitor.uid, work.agent.uid, work.bot.uid]}, lang);
      work.rooms.set(id, room);
      await publish(room);
      await send(work.bot.client, room, {type: 1, content: t(lang, 'welcomeMessage')}, randomUUID(), false, lang);
      return room;
    } finally { work.creatingRooms--; }
  }
  async function* simulated(text, interval, signal) {
    const chars = Array.from(text);
    for (let i = 0; i < chars.length; i += 4) {
      if (signal.aborted) return;
      yield chars.slice(i, i + 4).join('');
      await pause(interval, undefined, {signal});
    }
  }
  async function modelConfig(work, signal) {
    const config = work.config;
    if (config.model) return config;
    const url = new URL(config.url); url.pathname = url.pathname.replace(/\/chat\/completions$/, '/models');
    const response = await fetch(url, {headers: config.apiKey ? {Authorization: `Bearer ${config.apiKey}`} : {}, signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]), redirect: 'error'});
    if (!response.ok || !response.body) throw Error('model catalog failed');
    let bytes = 0; const chunks = [];
    for await (const chunk of response.body) { bytes += chunk.byteLength; if (bytes > 65536) throw Error('catalog too large'); chunks.push(Buffer.from(chunk)); }
    const ids = JSON.parse(Buffer.concat(chunks)).data?.map(item => item.id).filter(id => typeof id === 'string' && id.length <= 256 && !/[\r\n]/.test(id) && !/embedding|tts|whisper|image|dall-e|moderation|transcrib|realtime|audio/i.test(id)) || [];
    config.model = ids.find(id => /chat/i.test(id)) || ids[0];
    if (!config.model) throw Error('model missing');
    return config;
  }
  // A generation lease is checked inside the same lane as each accepted delta.
  // Handoff revokes it before aborting, then joins terminal snapshot writes.
  async function generate(room, gen) {
    const work = room.work;
    const append = async (type, payload) => {
      const lang = work.lang || 'en';
      const body = {channel_id: room.channelId, channel_type: 2, from_uid: work.bot.uid, client_msg_no: gen.key, event_id: `${gen.key}:${++gen.index}`, event_key: 'main', event_type: type, payload};
      await product('/message/event', body, lang); record(work, type, room);
    };
    let opened = false;
    try {
      await serial(room, async () => {
        if (room.status !== 'ai' || room.ownership !== gen.ownership || gen.stop) return;
        await send(work.bot.client, room, {type: 1, content: ''}, gen.key, true, work.lang);
        opened = true; await append('stream.open', {kind: 'text'});
      });
      if (!opened) return;
      const cfg = work.config;
      const lang = work.lang || 'en';
      const context = room.context.slice(-39).filter(m => m.content.length <= 12000);
      while (context.reduce((n, m) => n + m.content.length, 0) > 24000) context.shift();
      const deltas = cfg.mode === 'model'
        ? streamCompletion(await modelConfig(work, gen.controller.signal), [{role: 'system', content: t(lang, 'systemPrompt')}, ...context], gen.controller.signal, () => {}, lang)
        : simulated(cfg.text || simulatedSupportAnswer(context.at(-1)?.content || '', lang), cfg.interval, gen.controller.signal);
      for await (const delta of deltas) {
        const accepted = await serial(room, async () => {
          if (gen.stop || room.status !== 'ai' || room.ownership !== gen.ownership || room.generation !== gen) return false;
          await append('stream.delta', {kind: 'text', delta}); gen.text += delta; room.preview = gen.text.slice(-100); room.hasPreview = true; return true;
        });
        if (!accepted) break;
      }
    } catch {
      if (!gen.stop) {
        const lang = work.lang || 'en';
        gen.stop = 'error'; room.errorKey = 'errAiReplyFailed'; room.error = t(lang, 'errAiReplyFailed');
        record(work, t(lang, 'logAiFailed'), room, t(lang, 'logPartialSaved'));
      }
    } finally {
      gen.controller.abort();
      try {
        if (opened) await serial(room, async () => {
          const lang = work.lang || 'en';
          const snapshot = {kind: 'text', text: gen.text};
          if (gen.stop) await append(`stream.${gen.stop}`, {snapshot, error: gen.stop === 'error' ? t(lang, 'errAiStreamError') : undefined});
          await append('stream.finish', {snapshot});
        });
        gen.confirmed = true;
      } catch {
        const lang = work.lang || 'en';
        gen.confirmed = false; room.errorKey = 'errReplyUnconfirmed'; room.error = t(lang, 'errReplyUnconfirmed');
      }
      await serial(room, async () => {
        if (!gen.stop && gen.text) { room.context.push({role: 'assistant', content: gen.text}); room.context = room.context.slice(-39); }
        room.generation = undefined; activeModels--;
        if (!gen.confirmed) room.unconfirmed = true;
        await publish(room).catch(() => {
          const lang = work.lang || 'en';
          room.errorKey = 'errRoomStatusUnconfirmed'; room.error = t(lang, 'errRoomStatusUnconfirmed');
        });
      });
    }
  }
  async function receiveQuestion(work, message) {
    const room = [...work.rooms.values()].find(r => r.channelId === message.channelId);
    if (!room || message.fromUid !== room.visitor.uid) return;
    const key = message.clientMsgNo;
    await serial(room, async () => {
      if (!room.questions.has(key) || room.pendingQuestion !== key) return;
      room.pendingQuestion = '';
      const content = decodePayload(message.payload).content;
      if (typeof content !== 'string') return;
      room.context.push({role: 'user', content}); room.context = room.context.slice(-39);
      if (room.status !== 'ai' || room.generation || room.unconfirmed) return;
      const gen = {key: randomUUID(), ownership: room.ownership, index: 0, text: '', stop: '', controller: new AbortController(), confirmed: false};
      room.generation = gen; activeModels++;
      gen.done = generate(room, gen).catch(() => {
        const lang = work.lang || 'en';
        room.errorKey = 'errAiStatusUnconfirmed'; room.error = t(lang, 'errAiStatusUnconfirmed');
      });
    });
  }
  // Retries share one result and one message key; changed bodies cannot reuse it.
  function operation(work, route, input, fn) {
    const lang = work.lang || 'en';
    const id = input.requestId;
    if (typeof id !== 'string' || !id || id.length > 80 || /[\r\n]/.test(id)) reject(400, t(lang, 'errInvalidRequestId'));
    const fingerprint = JSON.stringify(Object.fromEntries(Object.entries({...input, route}).sort(([a], [b]) => a.localeCompare(b))));
    const existing = work.operations.get(id);
    if (existing) { if (existing.fingerprint !== fingerprint) reject(409, t(lang, 'errRequestConflict')); return existing.promise; }
    if (work.operations.size >= 256) {
      const old = [...work.operations].find(([, entry]) => entry.settled);
      if (!old) reject(429, t(lang, 'errTooManyRequests'));
      work.operations.delete(old[0]);
    }
    const entry = {fingerprint, settled: false};
    entry.promise = Promise.resolve().then(fn).finally(() => { entry.settled = true; });
    work.operations.set(id, entry); return entry.promise;
  }
  function authorize(req, lang) {
    const supplied = req.headers.authorization?.replace(/^Bearer /, '') || '';
    for (const work of workspaces.values()) {
      const a = Buffer.from(supplied), b = Buffer.from(work.token);
      if (a.length === b.length && timingSafeEqual(a, b)) { work.lastActive = Date.now(); return work; }
    }
    reject(401, t(lang, 'errSessionExpired'));
  }
  function findRoom(work, id) {
    const room = work.rooms.get(id);
    if (!room) reject(404, t(work.lang || 'en', 'errRoomNotFound'));
    return room;
  }
  async function dispatch(req, route, input) {
    const reqLang = resolveLocale(req, input);
    const explicitLang = resolveExplicitLocale(req, input);
    if (closing) reject(503, t(reqLang, 'errClosing'));
    if (route === '/health' && req.method === 'GET') return {ready: true};
    if (route === '/session' && req.method === 'POST') {
      if (workspaces.size + creating >= 8) reject(429, t(reqLang, 'errMaxSessions'));
      creating++;
      const work = {id: randomUUID(), token: randomUUID(), lang: reqLang, visitors: [], rooms: new Map(), clients: [], operations: new Map(), logs: [], lastActive: Date.now(), config: {mode: 'simulation', url: '', apiKey: '', model: '', interval: 90, text: ''}};
      try {
        const routeInfo = await product('/route?uid=support-' + work.id.slice(0, 8), undefined, work.lang);
        work.wsUrl = routeInfo.wss_addr || routeInfo.ws_addr;
        if (!work.wsUrl) reject(503, t(work.lang, 'errMissingWsUrl'));
        work.agent = await connectIdentity(work, 'agent', t(work.lang, 'agentName'));
        work.bot = await connectIdentity(work, 'bot', t(work.lang, 'botName'));
        work.bot.client.on(WKIMEvent.Message, m => { void receiveQuestion(work, m).catch(() => record(work, t(work.lang, 'logProcessFailed'), undefined, t(work.lang, 'logPleaseResync'))); });
        for (const suffix of ['lin', 'chen']) {
          const visitor = await connectIdentity(work, suffix, visitorNameForKey(suffix, work.lang), suffix);
          work.visitors.push(visitor);
          await createRoom(work, visitor);
        }
        workspaces.set(work.id, work); return {...projection(work), token: work.token};
      } catch (error) { for (const client of work.clients) client.destroy(); throw error; }
      finally { creating--; }
    }
    const work = authorize(req, reqLang);
    if (explicitLang) work.lang = explicitLang;
    else if (!work.lang) work.lang = reqLang;
    const lang = work.lang;
    if (route === '/state' && req.method === 'GET') return projection(work);
    if (req.method !== 'POST') reject(405, t(lang, 'errMethodNotAllowed'));
    if (route === '/config') {
      if ([...work.rooms.values()].some(room => room.generation || room.pendingQuestion)) reject(409, t(lang, 'errConfigWhileGenerating'));
      if (!['simulation', 'model'].includes(input.mode)) reject(400, t(lang, 'errInvalidMode'));
      const apiKey = input.apiKey === undefined ? work.config.apiKey : input.apiKey;
      if (typeof apiKey !== 'string' || apiKey.length > 16384 || /[\r\n]/.test(apiKey)) reject(400, t(lang, 'errInvalidApiKey'));
      if (typeof (input.model || '') !== 'string' || (input.model || '').length > 256 || /[\r\n]/.test(input.model || '')) reject(400, t(lang, 'errInvalidModelName'));
      if (typeof (input.text || '') !== 'string' || (input.text || '').length > 4096) reject(400, t(lang, 'errSimTextTooLong'));
      let url = input.url || work.config.url;
      if (input.mode === 'model') { try { url = completionURL(url, lang); } catch { reject(400, t(lang, 'errInvalidModelUrl')); } }
      work.config = {mode: input.mode, url, apiKey, model: input.model?.trim() || '', interval: Math.max(40, Math.min(1000, Number(input.interval) || 90)), text: input.text || ''};
      record(work, t(lang, 'logConfigUpdated'), undefined, input.mode); return projection(work);
    }
    if (route === '/history') {
      const room = findRoom(work, input.roomId);
      if (!['customer', 'agent'].includes(input.actor)) reject(400, t(lang, 'errInvalidActor'));
      return product('/channel/messagesync', {login_uid: input.actor === 'agent' ? work.agent.uid : room.visitor.uid, channel_id: room.channelId, channel_type: 2, limit: 100, event_summary_mode: 'full'}, lang);
    }
    if (route === '/new') return operation(work, route, input, async () => {
      const visitor = work.visitors.find(v => v.id === input.visitorId);
      if (!visitor) reject(404, t(work.lang, 'errVisitorNotFound'));
      const previous = [...work.rooms.values()].filter(r => r.visitor === visitor).at(-1);
      await serial(previous, async () => {
        const latest = [...work.rooms.values()].filter(r => r.visitor === visitor).at(-1);
        if (latest !== previous || latest.status !== 'closed') reject(409, t(work.lang, 'errCloseRoomFirst'));
        await createRoom(work, visitor);
      }); return projection(work);
    });
    const room = findRoom(work, input.roomId);
    if (route === '/send') return operation(work, route, input, async () => {
      await serial(room, async () => {
        const activeLang = work.lang || 'en';
        if (!['customer', 'agent'].includes(input.actor)) reject(400, t(activeLang, 'errInvalidActor'));
        if (room.status === 'closed' || room.unconfirmed) reject(409, t(activeLang, 'errRoomCannotSend'));
        if (input.actor === 'agent' && room.status !== 'human') reject(409, t(activeLang, 'errAcceptRoomFirst'));
        if (typeof input.content !== 'string' || !input.content.trim() || input.content.length > 1000) reject(400, t(activeLang, 'errInvalidMessageLength'));
        if (input.actor === 'customer' && room.status === 'ai' && (room.generation || room.pendingQuestion)) reject(409, t(activeLang, 'errAiBusy'));
        const pendingModels = [...workspaces.values()].reduce((total, w) => total + [...w.rooms.values()].filter(r => r.status === 'ai' && r.pendingQuestion).length, 0);
        if (input.actor === 'customer' && room.status === 'ai' && activeModels + pendingModels >= 4) reject(503, t(activeLang, 'errAiCapacity'));
        room.error = ''; room.errorKey = ''; room.preview = input.content.trim(); room.hasPreview = true; room.updatedAt = Date.now();
        const visitorSend = input.actor === 'customer';
        if (visitorSend) { room.pendingQuestion = input.requestId; room.questions.set(input.requestId, true); if (room.questions.size > 128) room.questions.delete(room.questions.keys().next().value); }
        try { await send(visitorSend ? room.visitor.client : work.agent.client, room, {type: 1, content: input.content.trim()}, input.requestId, false, activeLang); }
        catch (error) { room.pendingQuestion = ''; room.unconfirmed = true; room.errorKey = 'errSendPaused'; room.error = t(activeLang, 'errSendPaused'); throw error; }
        if (visitorSend && room.status !== 'ai') room.pendingQuestion = '';
        record(work, t(activeLang, 'logMessageSent'), room, input.actor);
      });
      return projection(work);
    });
    if (route === '/handoff') return operation(work, route, input, async () => {
      let gen;
      await serial(room, async () => {
        const activeLang = work.lang || 'en';
        if (!['ai', 'handoff'].includes(room.status) || room.unconfirmed) reject(409, t(activeLang, 'errCannotHandoff'));
        room.ownership++; room.status = 'handoff'; room.pendingQuestion = '';
        gen = room.generation;
        if (gen) { gen.stop = 'cancel'; gen.controller.abort(); }
        record(work, t(activeLang, 'logHandoff'), room, t(activeLang, 'logAiWriteClosed'));
      });
      if (gen) await gen.done;
      await serial(room, async () => {
        const activeLang = work.lang || 'en';
        if (room.unconfirmed || gen && !gen.confirmed) reject(503, t(activeLang, 'errAiFinalUnconfirmed'));
        await publish(room, 'waiting');
      });
      return projection(work);
    });
    if (route === '/accept' || route === '/end') return operation(work, route, input, async () => {
      await serial(room, async () => {
        const activeLang = work.lang || 'en';
        if (room.unconfirmed || room.generation || room.status !== (route === '/accept' ? 'waiting' : 'human')) reject(409, t(activeLang, 'errRoomStateChanged'));
        room.ownership++; await publish(room, route === '/accept' ? 'human' : 'closed');
      }); return projection(work);
    });
    reject(404, t(lang, 'errEndpointNotFound'));
  }
  const sweep = setInterval(() => {
    for (const [id, work] of workspaces) if (Date.now() - work.lastActive > 3600000 && ![...work.rooms.values()].some(room => room.generation)) {
      for (const client of work.clients) client.destroy(); work.config.apiKey = ''; workspaces.delete(id);
    }
  }, 60000); sweep.unref();
  return {
    async handle(req, res, route, input) {
      try { return {status: 200, body: await dispatch(req, route, input)}; }
      catch (error) {
        const lang = resolveLocale(req, input);
        return {status: error instanceof PublicError ? error.status : 503, body: {error: error instanceof PublicError ? error.message : t(lang, 'errServiceUnavailable')}};
      }
    },
    async close() {
      closing = true; clearInterval(sweep);
      const generations = [];
      for (const work of workspaces.values()) for (const room of work.rooms.values()) if (room.generation) { room.generation.stop = 'cancel'; room.generation.controller.abort(); generations.push(room.generation.done); }
      await Promise.allSettled(generations);
      for (const work of workspaces.values()) { work.config.apiKey = ''; for (const client of work.clients) client.destroy(); }
      workspaces.clear();
    },
  };
}
