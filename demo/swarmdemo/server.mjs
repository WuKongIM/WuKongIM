import http from 'node:http';
import { readFile, stat } from 'node:fs/promises';
import { extname, join, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { SwarmManager } from './swarm.mjs';

const port = Number(process.env.WK_DEMO_PORT || 5181);
const apiUrl = new URL(process.env.WK_DEMO_API_URL || 'http://127.0.0.1:5001');
const distRoot = resolve(fileURLToPath(new URL('../../internal/access/api/demoui/swarmdist', import.meta.url)));

const MAX_BODY_BYTES = 32 * 1024;
const MIME = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.json': 'application/json; charset=utf-8',
  '.png': 'image/png',
  '.ico': 'image/x-icon',
};

const manager = new SwarmManager({ apiUrl: apiUrl.origin });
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
  let rel = pathname.slice('/swarmdemo/'.length);
  if (rel === '') {
    const html = await readFile(join(distRoot, 'index.html'), 'utf8');
    const injected = html.replace(
      '</head>',
      `<meta name="wk-swarm-backend" content="same-origin"><meta name="wk-demo-home" content="${escapeAttr(apiUrl.origin)}/demos/"></head>`,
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
    sendJSON(res, 400, { error: 'malformed_path' });
    return;
  }
  const filename = resolve(distRoot, decoded);
  if (!filename.startsWith(distRoot + sep)) {
    sendJSON(res, 403, { error: 'path_forbidden' });
    return;
  }
  let info;
  try {
    info = await stat(filename);
  } catch {
    sendJSON(res, 404, { error: 'not_found' });
    return;
  }
  if (!info.isFile()) {
    sendJSON(res, 404, { error: 'not_found' });
    return;
  }
  const data = await readFile(filename);
  const isAsset = decoded.startsWith('assets/');
  res.writeHead(200, {
    'Content-Type': MIME[extname(filename)] || 'application/octet-stream',
    'X-Content-Type-Options': 'nosniff',
    'Cache-Control': isAsset ? 'public, max-age=31536000, immutable' : 'no-store',
    'Content-Length': String(data.length),
  });
  if (req.method === 'HEAD') res.end();
  else res.end(data);
}

async function handleAPI(req, res, pathname) {
  if (pathname === '/swarmdemo/api/health' && req.method === 'GET') {
    if (shuttingDown) {
      sendJSON(res, 503, { ready: false });
      return;
    }
    sendJSON(res, 200, { ready: true });
    return;
  }

  if (pathname === '/swarmdemo/api/sessions' && req.method === 'POST') {
    const out = await manager.createSession();
    sendJSON(res, 200, out);
    return;
  }

  const m = pathname.match(/^\/swarmdemo\/api\/sessions\/([a-zA-Z0-9_-]+)(?:\/([a-z-]+))?$/);
  if (!m) {
    sendJSON(res, 404, { error: 'not_found' });
    return;
  }
  const [, sessionId, action = ''] = m;

  if (!action && req.method === 'DELETE') {
    manager.deleteSession(sessionId);
    sendJSON(res, 200, { ok: true });
    return;
  }
  if (action === 'telemetry' && req.method === 'GET') {
    manager.attachTelemetrySSE(sessionId, res);
    return;
  }
  if (action === 'state' && req.method === 'GET') {
    const state = await manager.getState(sessionId);
    sendJSON(res, 200, state);
    return;
  }
  if (action === 'member-attributes' && req.method === 'POST') {
    const body = await readJSONBody(req);
    const out = await manager.updateMemberAttributes(sessionId, body.updates || []);
    sendJSON(res, 200, out || { ok: true });
    return;
  }
  if (action === 'policy' && req.method === 'POST') {
    const body = await readJSONBody(req);
    const out = await manager.updatePolicy(sessionId, body.agent_group_policy || body);
    sendJSON(res, 200, out || { ok: true });
    return;
  }
  if (action === 'sync' && req.method === 'POST') {
    const body = await readJSONBody(req);
    const out = await manager.syncMessages(sessionId, {
      channelId: body.channel_id,
      channelType: body.channel_type,
      limit: body.limit,
    });
    sendJSON(res, 200, out || { messages: [] });
    return;
  }
  if (action === 'test-readonly' && req.method === 'POST') {
    const out = await manager.testReadOnlySend(sessionId);
    sendJSON(res, 200, out);
    return;
  }

  sendJSON(res, 405, { error: 'method_not_allowed' });
}

const server = http.createServer(async (req, res) => {
  const hostUrl = isLoopbackHost(req.headers.host);
  if (!hostUrl) {
    sendJSON(res, 403, { error: 'loopback_only' });
    return;
  }

  const reqUrl = new URL(req.url || '/', hostUrl);
  const { pathname, search } = reqUrl;

  if (req.method === 'OPTIONS') {
    if (!applyOriginGuard(req, res, hostUrl)) return;
    res.writeHead(204, {
      'Access-Control-Allow-Methods': 'GET, POST, DELETE, OPTIONS',
      'Access-Control-Allow-Headers': 'Content-Type',
      'Access-Control-Max-Age': '600',
    });
    res.end();
    return;
  }

  if (pathname === '/' || pathname === '/swarmdemo') {
    res.writeHead(302, { Location: `/swarmdemo/${search}` });
    res.end();
    return;
  }

  if (pathname.startsWith('/swarmdemo/api/')) {
    if (!applyOriginGuard(req, res, hostUrl)) return;
    if (pathname !== '/swarmdemo/api/health' && !pathname.endsWith('/telemetry')) {
      if (activeRequests >= 16) {
        sendJSON(res, 429, { error: 'busy' });
        return;
      }
      activeRequests++;
    }
    try {
      await handleAPI(req, res, pathname);
    } catch (err) {
      const status = Number(err?.status) || 500;
      if (!res.headersSent) {
        sendJSON(res, status, { error: err?.message || 'internal_error', ...(err?.payload ? { detail: err.payload } : {}) });
      }
    } finally {
      if (pathname !== '/swarmdemo/api/health' && !pathname.endsWith('/telemetry')) {
        activeRequests = Math.max(0, activeRequests - 1);
      }
    }
    return;
  }

  if (pathname.startsWith('/swarmdemo/') && (req.method === 'GET' || req.method === 'HEAD')) {
    try {
      await serveStatic(req, res, pathname);
    } catch (err) {
      if (!res.headersSent) sendJSON(res, 500, { error: err?.message || 'static_error' });
    }
    return;
  }

  sendJSON(res, 404, { error: 'not_found' });
});

server.requestTimeout = 15000;
server.headersTimeout = 10000;

async function shutdown() {
  if (shuttingDown) return;
  shuttingDown = true;
  const hard = setTimeout(() => process.exit(0), 4500);
  if (typeof hard.unref === 'function') hard.unref();
  await manager.closeAll();
  server.close(() => process.exit(0));
}

process.on('SIGTERM', () => { void shutdown(); });
process.on('SIGINT', () => { void shutdown(); });

server.listen(port, '127.0.0.1', () => {
  console.log(`WuKongIM Swarm Demo listening on http://127.0.0.1:${port}/swarmdemo/`);
});
