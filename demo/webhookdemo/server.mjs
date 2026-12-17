import http from 'node:http';
import { readFile, stat } from 'node:fs/promises';
import { extname, join, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { WebhookDemoManager } from './manager.mjs';
import { explicitLocale, resolveLocale, t } from './i18n.mjs';

const port = Number(process.env.WK_DEMO_PORT || 5183);
const apiUrl = new URL(process.env.WK_DEMO_API_URL || 'http://127.0.0.1:5001');
const internalApiUrl = (process.env.WK_DEMO_INTERNAL_API_URL || apiUrl.origin).replace(/\/+$/, '');
const webhookSecret = process.env.WK_DEMO_WEBHOOK_SECRET || '';
const distRoot = resolve(fileURLToPath(new URL('../../internal/access/api/demoui/webhookdist', import.meta.url)));

const MAX_API_BODY_BYTES = 32 * 1024;
const MAX_HOOK_BODY_BYTES = 512 * 1024;
const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.json': 'application/json; charset=utf-8',
  '.png': 'image/png',
  '.ico': 'image/x-icon',
};

const manager = new WebhookDemoManager({ apiUrl: internalApiUrl, webhookSecret });
let shuttingDown = false;
let activeRequests = 0;

function escapeAttr(value) {
  return String(value).replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}

function isLoopbackHost(hostHeader) {
  if (!hostHeader || typeof hostHeader !== 'string') return null;
  let parsed;
  try {
    parsed = new URL(`http://${hostHeader}`);
  } catch {
    return null;
  }
  if (!['127.0.0.1', 'localhost', '[::1]'].includes(parsed.hostname)) return null;
  if (Number(parsed.port || 80) !== port) return null;
  if (parsed.username || parsed.password || parsed.pathname !== '/' || parsed.search || parsed.hash) return null;
  return parsed;
}

function applyOriginGuard(req, res, hostUrl, locale = 'en') {
  const allowedOrigins = new Set([hostUrl.origin, `https://${hostUrl.host}`, apiUrl.origin]);
  const origin = req.headers.origin;
  if (origin) {
    if (!allowedOrigins.has(origin)) {
      sendJSON(res, 403, { error: t(locale, 'errOriginNotAllowed') });
      return false;
    }
    res.setHeader('Access-Control-Allow-Origin', origin);
    res.setHeader('Vary', 'Origin');
  } else if (req.headers['sec-fetch-site'] === 'cross-site') {
    sendJSON(res, 403, { error: t(locale, 'errCrossSiteBlocked') });
    return false;
  }
  return true;
}

function sendJSON(res, status, payload) {
  const body = JSON.stringify(payload);
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'X-Content-Type-Options': 'nosniff',
    'Cache-Control': 'no-store',
  });
  res.end(body);
}

async function readRawBody(req, maxBytes, locale = 'en') {
  const chunks = [];
  let total = 0;
  for await (const chunk of req) {
    total += chunk.length;
    if (total > maxBytes) {
      const err = new Error(t(locale, 'errBodyTooLarge'));
      err.status = 413;
      throw err;
    }
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}

async function readJSONBody(req, locale = 'en') {
  const ct = String(req.headers['content-type'] || '');
  if (!/^application\/json(?:\s*;|$)/i.test(ct)) {
    const err = new Error(t(locale, 'errContentTypeJson'));
    err.status = 415;
    throw err;
  }
  const raw = await readRawBody(req, MAX_API_BODY_BYTES, locale);
  const text = raw.toString('utf8');
  if (!text.trim()) return {};
  try {
    return JSON.parse(text);
  } catch {
    const err = new Error(t(locale, 'errInvalidJson'));
    err.status = 400;
    throw err;
  }
}

async function serveStatic(req, res, pathname) {
  let rel = pathname.slice('/webhookdemo/'.length);
  if (rel === '') {
    const html = await readFile(join(distRoot, 'index.html'), 'utf8');
    const injected = html.replace(
      '</head>',
      `<meta name="wk-webhook-backend" content="same-origin"><meta name="wk-demo-home" content="${escapeAttr(apiUrl.origin)}/demos/"></head>`,
    );
    res.writeHead(200, {
      'Content-Type': 'text/html; charset=utf-8',
      'X-Content-Type-Options': 'nosniff',
      'Cache-Control': 'no-store',
    });
    if (req.method === 'HEAD') res.end();
    else res.end(injected);
    return;
  }

  let decoded;
  try {
    decoded = decodeURIComponent(rel);
  } catch {
    res.writeHead(400, { 'Content-Type': 'text/plain; charset=utf-8' });
    res.end('malformed path');
    return;
  }
  const abs = resolve(distRoot, decoded);
  if (!abs.startsWith(distRoot + sep)) {
    res.writeHead(404);
    res.end();
    return;
  }
  let st;
  try {
    st = await stat(abs);
  } catch {
    res.writeHead(404);
    res.end();
    return;
  }
  if (!st.isFile()) {
    res.writeHead(404);
    res.end();
    return;
  }
  const data = await readFile(abs);
  const ext = extname(abs);
  res.writeHead(200, {
    'Content-Type': MIME[ext] || 'application/octet-stream',
    'X-Content-Type-Options': 'nosniff',
    'Cache-Control': decoded.startsWith('assets/') ? 'public, max-age=31536000, immutable' : 'no-cache',
    'Content-Length': data.length,
  });
  if (req.method === 'HEAD') res.end();
  else res.end(data);
}

async function handleRequest(req, res) {
  const headerLocale = resolveLocale(req, null);
  if (shuttingDown) {
    sendJSON(res, 503, { error: t(headerLocale, 'errShuttingDown') });
    return;
  }
  const hostUrl = isLoopbackHost(req.headers.host);
  if (!hostUrl) {
    sendJSON(res, 403, { error: t(headerLocale, 'errHostNotAllowed') });
    return;
  }

  let url;
  try {
    url = new URL(req.url || '/', hostUrl.origin);
  } catch {
    sendJSON(res, 400, { error: t(headerLocale, 'errInvalidUrl') });
    return;
  }
  const pathname = url.pathname;
  const reqLocale = resolveLocale(req, null, url);

  // Internal loopback Webhook callback endpoints called directly by WuKongIM cluster.
  if (pathname === '/webhookdemo/before-send' && req.method === 'POST') {
    try {
      const raw = await readRawBody(req, MAX_HOOK_BODY_BYTES, reqLocale);
      const decision = await manager.handleBeforeSend(raw, req.headers);
      sendJSON(res, 200, decision);
    } catch (err) {
      sendJSON(res, err.status || 500, { error: err.message || 'before_send_error' });
    }
    return;
  }

  if (pathname === '/webhookdemo/hook' && req.method === 'POST') {
    try {
      const eventName = url.searchParams.get('event') || '';
      const raw = await readRawBody(req, MAX_HOOK_BODY_BYTES, reqLocale);
      const out = manager.handleAsyncWebhook(eventName, raw, req.headers);
      sendJSON(res, 200, out);
    } catch (err) {
      sendJSON(res, err.status || 500, { error: err.message || 'webhook_error' });
    }
    return;
  }

  if (req.method === 'OPTIONS') {
    if (!applyOriginGuard(req, res, hostUrl, reqLocale)) return;
    res.setHeader('Access-Control-Allow-Methods', 'GET, POST, DELETE, OPTIONS');
    res.setHeader('Access-Control-Allow-Headers', 'Content-Type, Authorization, X-WK-Demo-Lang, Accept-Language');
    res.writeHead(204);
    res.end();
    return;
  }

  if (pathname === '/' || pathname === '/webhookdemo') {
    res.writeHead(302, { Location: `/webhookdemo/${url.search}` });
    res.end();
    return;
  }

  if (pathname === '/webhookdemo/api/health' && req.method === 'GET') {
    sendJSON(res, 200, { ready: true, hmacEnabled: Boolean(webhookSecret) });
    return;
  }

  if (pathname.startsWith('/webhookdemo/api/')) {
    if (!applyOriginGuard(req, res, hostUrl, reqLocale)) return;

    const streamMatch = pathname.match(/^\/webhookdemo\/api\/sessions\/([^/]+)\/stream$/);
    if (streamMatch && req.method === 'GET') {
      try {
        const sid = decodeURIComponent(streamMatch[1]);
        const token = req.headers.authorization || url.searchParams.get('token') || '';
        const session = manager.getAuthorizedSession(sid, token, reqLocale);
        const explicit = explicitLocale(req, null, url);
        if (explicit) manager.setSessionLocale(session, explicit);
        manager.subscribeSSE(session, res);
      } catch (err) {
        sendJSON(res, err.status || 401, { error: err.message || t(reqLocale, 'errUnauthorized') });
      }
      return;
    }

    if (activeRequests >= 24) {
      sendJSON(res, 429, { error: t(reqLocale, 'errTooManyRequests') });
      return;
    }
    activeRequests += 1;
    try {
      if (pathname === '/webhookdemo/api/sessions' && req.method === 'POST') {
        const body = await readJSONBody(req, reqLocale);
        const locale = resolveLocale(req, body, url);
        const created = await manager.createSession(locale);
        sendJSON(res, 201, created);
        return;
      }

      const m = pathname.match(/^\/webhookdemo\/api\/sessions\/([^/]+)(?:\/(state|rules|history|outbox-ack))?$/);
      if (!m) {
        sendJSON(res, 404, { error: t(reqLocale, 'errNotFound') });
        return;
      }
      const sid = decodeURIComponent(m[1]);
      const action = m[2] || '';

      if (action === '' && req.method === 'DELETE') {
        sendJSON(res, 200, manager.deleteSession(sid, req.headers.authorization, reqLocale));
        return;
      }

      const session = manager.getAuthorizedSession(sid, req.headers.authorization, reqLocale);
      const reqExplicit = explicitLocale(req, null, url);
      if (reqExplicit) manager.setSessionLocale(session, reqExplicit);

      if (action === 'state' && req.method === 'GET') {
        sendJSON(res, 200, manager.getState(session));
        return;
      }
      if (action === 'history' && req.method === 'GET') {
        sendJSON(res, 200, await manager.getHistory(session));
        return;
      }
      if (action === 'rules' && req.method === 'POST') {
        const body = await readJSONBody(req, reqLocale);
        const bodyExplicit = explicitLocale(req, body, url);
        if (bodyExplicit) manager.setSessionLocale(session, bodyExplicit);
        const locale = resolveLocale(req, body, url);
        sendJSON(res, 200, manager.updateRules(session, body, locale));
        return;
      }
      if (action === 'outbox-ack' && req.method === 'POST') {
        const body = await readJSONBody(req, reqLocale);
        const bodyExplicit = explicitLocale(req, body, url);
        if (bodyExplicit) manager.setSessionLocale(session, bodyExplicit);
        sendJSON(res, 200, manager.ackOutbox(session, String(body?.outboxId || '')));
        return;
      }
      sendJSON(res, 405, { error: t(reqLocale, 'errMethodNotAllowed') });
      return;
    } catch (err) {
      sendJSON(res, err.status || 500, { error: err.message || t(reqLocale, 'errInternal') });
      return;
    } finally {
      activeRequests -= 1;
    }
  }

  if (pathname.startsWith('/webhookdemo/') && ['GET', 'HEAD'].includes(req.method || '')) {
    await serveStatic(req, res, pathname);
    return;
  }

  sendJSON(res, 404, { error: t(reqLocale, 'errNotFound') });
}

const server = http.createServer((req, res) => {
  void handleRequest(req, res).catch((err) => {
    if (!res.headersSent) sendJSON(res, 500, { error: err.message || t(resolveLocale(req, null), 'errInternal') });
  });
});

server.listen(port, '127.0.0.1', () => {
  console.log(`WuKongIM Webhook Demo listening at http://127.0.0.1:${port}/webhookdemo/`);
});

function shutdown() {
  if (shuttingDown) return;
  shuttingDown = true;
  manager.close();
  server.close(() => process.exit(0));
  server.closeAllConnections?.();
  setTimeout(() => process.exit(0), 2500).unref();
}

process.once('SIGINT', shutdown);
process.once('SIGTERM', shutdown);
