import http from 'node:http';
import { readFile, stat } from 'node:fs/promises';
import { extname, join, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { MultiDeviceManager } from './manager.mjs';

const port = Number(process.env.WK_DEMO_PORT || 5182);
const apiUrl = new URL(process.env.WK_DEMO_API_URL || 'http://127.0.0.1:5001');
const internalApiUrl = (process.env.WK_DEMO_INTERNAL_API_URL || apiUrl.origin).replace(/\/+$/, '');
const distRoot = resolve(fileURLToPath(new URL('../../internal/access/api/demoui/multidevicedist', import.meta.url)));

const MAX_BODY_BYTES = 16 * 1024;
const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.json': 'application/json; charset=utf-8',
  '.png': 'image/png',
  '.ico': 'image/x-icon',
};

const manager = new MultiDeviceManager({ apiUrl: internalApiUrl });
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

function applyOriginGuard(req, res, hostUrl) {
  const allowedOrigins = new Set([hostUrl.origin, `https://${hostUrl.host}`, apiUrl.origin]);
  const origin = req.headers.origin;
  if (origin) {
    if (!allowedOrigins.has(origin)) {
      sendJSON(res, 403, { error: 'origin_not_allowed' });
      return false;
    }
    res.setHeader('Access-Control-Allow-Origin', origin);
    res.setHeader('Vary', 'Origin');
  } else if (req.headers['sec-fetch-site'] === 'cross-site') {
    sendJSON(res, 403, { error: 'cross_site_blocked' });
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

async function readJSONBody(req) {
  const ct = String(req.headers['content-type'] || '');
  if (!/^application\/json(?:\s*;|$)/i.test(ct)) {
    const err = new Error('content_type_must_be_json');
    err.status = 415;
    throw err;
  }
  const chunks = [];
  let total = 0;
  for await (const chunk of req) {
    total += chunk.length;
    if (total > MAX_BODY_BYTES) {
      const err = new Error('body_too_large');
      err.status = 413;
      throw err;
    }
    chunks.push(chunk);
  }
  const text = Buffer.concat(chunks).toString('utf8');
  if (!text.trim()) return {};
  try {
    return JSON.parse(text);
  } catch {
    const err = new Error('invalid_json');
    err.status = 400;
    throw err;
  }
}

async function serveStatic(req, res, pathname) {
  let rel = pathname.slice('/multidevicedemo/'.length);
  if (rel === '') {
    const html = await readFile(join(distRoot, 'index.html'), 'utf8');
    const injected = html.replace(
      '</head>',
      `<meta name="wk-multidevice-backend" content="same-origin"><meta name="wk-demo-home" content="${escapeAttr(apiUrl.origin)}/demos/"></head>`,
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
  if (shuttingDown) {
    sendJSON(res, 503, { error: 'shutting_down' });
    return;
  }
  const hostUrl = isLoopbackHost(req.headers.host);
  if (!hostUrl) {
    sendJSON(res, 403, { error: 'host_not_allowed' });
    return;
  }

  let url;
  try {
    url = new URL(req.url || '/', hostUrl.origin);
  } catch {
    sendJSON(res, 400, { error: 'invalid_url' });
    return;
  }
  const pathname = url.pathname;

  if (req.method === 'OPTIONS') {
    if (!applyOriginGuard(req, res, hostUrl)) return;
    res.setHeader('Access-Control-Allow-Methods', 'GET, POST, DELETE, OPTIONS');
    res.setHeader('Access-Control-Allow-Headers', 'Content-Type, Authorization');
    res.writeHead(204);
    res.end();
    return;
  }

  if (pathname === '/' || pathname === '/multidevicedemo') {
    res.writeHead(302, { Location: `/multidevicedemo/${url.search}` });
    res.end();
    return;
  }

  if (pathname === '/multidevicedemo/api/health' && req.method === 'GET') {
    sendJSON(res, 200, { ready: true });
    return;
  }

  if (pathname.startsWith('/multidevicedemo/api/')) {
    if (!applyOriginGuard(req, res, hostUrl)) return;
    if (activeRequests >= 24) {
      sendJSON(res, 429, { error: 'too_many_requests' });
      return;
    }
    activeRequests += 1;
    try {
      if (pathname === '/multidevicedemo/api/sessions' && req.method === 'POST') {
        await readJSONBody(req);
        const created = await manager.createSession();
        sendJSON(res, 201, created);
        return;
      }

      const m = pathname.match(/^\/multidevicedemo\/api\/sessions\/([^/]+)(?:\/(status|history|clear-unread|kick|reissue|send-ban))?$/);
      if (!m) {
        sendJSON(res, 404, { error: 'not_found' });
        return;
      }
      const sid = decodeURIComponent(m[1]);
      const action = m[2] || '';

      if (action === '' && req.method === 'DELETE') {
        sendJSON(res, 200, manager.deleteSession(sid, req.headers.authorization));
        return;
      }
      const session = manager.getAuthorizedSession(sid, req.headers.authorization);

      if (action === 'status' && req.method === 'GET') {
        sendJSON(res, 200, await manager.getStatus(session));
        return;
      }
      if (action === 'history' && req.method === 'GET') {
        sendJSON(res, 200, await manager.getHistory(session));
        return;
      }
      if (action === 'clear-unread' && req.method === 'POST') {
        await readJSONBody(req);
        sendJSON(res, 200, await manager.clearUnread(session));
        return;
      }
      if (action === 'kick' && req.method === 'POST') {
        const body = await readJSONBody(req);
        sendJSON(res, 200, await manager.kick(session, body));
        return;
      }
      if (action === 'reissue' && req.method === 'POST') {
        const body = await readJSONBody(req);
        sendJSON(res, 200, await manager.reissue(session, body));
        return;
      }
      if (action === 'send-ban' && req.method === 'POST') {
        const body = await readJSONBody(req);
        sendJSON(res, 200, await manager.setSendBan(session, body));
        return;
      }
      sendJSON(res, 405, { error: 'method_not_allowed' });
      return;
    } catch (err) {
      sendJSON(res, err.status || 500, { error: err.message || 'internal_error' });
      return;
    } finally {
      activeRequests -= 1;
    }
  }

  if (pathname.startsWith('/multidevicedemo/') && ['GET', 'HEAD'].includes(req.method || '')) {
    await serveStatic(req, res, pathname);
    return;
  }

  sendJSON(res, 404, { error: 'not_found' });
}

const server = http.createServer((req, res) => {
  void handleRequest(req, res).catch((err) => {
    if (!res.headersSent) sendJSON(res, 500, { error: err.message || 'internal_error' });
  });
});

server.listen(port, '127.0.0.1', () => {
  console.log(`WuKongIM Multi-Device Demo listening at http://127.0.0.1:${port}/multidevicedemo/`);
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
