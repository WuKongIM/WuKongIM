import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { extname, isAbsolute, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { explicitLocale, resolveLocale, t } from './i18n.mjs';
import { CollabManager } from './manager.mjs';

const port = Number(process.env.WK_DEMO_PORT || 5184);
const publicApiUrl = (process.env.WK_DEMO_API_URL || 'http://127.0.0.1:5001').replace(/\/+$/, '');
const apiUrl = (process.env.WK_DEMO_INTERNAL_API_URL || publicApiUrl).replace(/\/+$/, '');
const publicOrigin = (() => { try { return new URL(publicApiUrl).origin; } catch { return ''; } })();
const homeUrl = (process.env.WK_DEMO_HOME_URL || `${publicApiUrl}/demos/`).trim();
const wsUrl = (process.env.WK_DEMO_WS_URL || '').trim();
const distDir = fileURLToPath(new URL('../../internal/access/api/demoui/collabdist', import.meta.url));
const maxBodyBytes = 64 * 1024;
const mimeTypes = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.json': 'application/json; charset=utf-8',
};

const manager = new CollabManager({ apiUrl, wsUrl });

function isLoopbackHost(hostname) {
  return hostname === '127.0.0.1' || hostname === 'localhost' || hostname === '[::1]';
}

function originAllowed(req) {
  const origin = req.headers.origin;
  if (!origin) return true;
  try {
    const parsed = new URL(origin);
    if (publicOrigin && parsed.origin === publicOrigin) return true;
    if (req.headers.host && parsed.host === req.headers.host) return true;
    return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && isLoopbackHost(parsed.hostname);
  } catch {
    return false;
  }
}

function applyCORS(req, res) {
  const origin = req.headers.origin;
  if (!origin) return;
  res.setHeader('Access-Control-Allow-Origin', origin);
  res.setHeader('Vary', 'Origin');
  res.setHeader('Access-Control-Allow-Methods', 'GET, POST, DELETE, OPTIONS');
  res.setHeader('Access-Control-Allow-Headers', 'Authorization, Content-Type, X-WK-Demo-Lang, Accept-Language');
}

function writeJSON(res, status, data) {
  res.writeHead(status, {
    'Content-Type': 'application/json; charset=utf-8',
    'Cache-Control': 'no-store',
  });
  res.end(JSON.stringify(data));
}

function readJSON(req, lang = 'en') {
  return new Promise((resolveBody, rejectBody) => {
    let size = 0;
    const chunks = [];
    req.on('data', (chunk) => {
      size += chunk.length;
      if (size > maxBodyBytes) {
        const err = new Error(t(lang, 'err_request_too_large'));
        err.status = 413;
        err.code = 'request_too_large';
        rejectBody(err);
        req.destroy();
        return;
      }
      chunks.push(chunk);
    });
    req.on('end', () => {
      const raw = Buffer.concat(chunks).toString('utf8').trim();
      if (!raw) return resolveBody({});
      try {
        resolveBody(JSON.parse(raw));
      } catch {
        const err = new Error(t(lang, 'err_invalid_json'));
        err.status = 400;
        err.code = 'invalid_json';
        rejectBody(err);
      }
    });
    req.on('error', rejectBody);
  });
}

function injectMeta(html) {
  const escapedHome = homeUrl.replace(/"/g, '&quot;');
  const tags = `<meta name="wk-collab-backend" content="same-origin"><meta name="wk-demo-home" content="${escapedHome}">`;
  return html.includes('</head>') ? html.replace('</head>', `  ${tags}\n</head>`) : `${tags}${html}`;
}

async function serveStatic(res, pathname) {
  const prefix = '/collabdemo';
  const tail = pathname.startsWith(prefix) ? pathname.slice(prefix.length) : pathname;
  let relPath = tail === '' || tail === '/' ? 'index.html' : tail.replace(/^\/+/, '');
  try {
    relPath = decodeURIComponent(relPath);
  } catch {
    res.writeHead(400, { 'Content-Type': 'text/plain; charset=utf-8' });
    res.end('invalid path');
    return;
  }
  const target = resolve(distDir, relPath);
  const rel = relative(distDir, target);
  if (rel.startsWith('..') || isAbsolute(rel)) {
    res.writeHead(403, { 'Content-Type': 'text/plain; charset=utf-8' });
    res.end('forbidden');
    return;
  }
  try {
    const content = await readFile(target);
    const ext = extname(target).toLowerCase();
    if (rel === 'index.html') {
      res.writeHead(200, {
        'Content-Type': 'text/html; charset=utf-8',
        'Cache-Control': 'no-cache',
      });
      res.end(injectMeta(content.toString('utf8')));
      return;
    }
    res.writeHead(200, {
      'Content-Type': mimeTypes[ext] || 'application/octet-stream',
      'Cache-Control': rel.startsWith('assets/') ? 'public, max-age=31536000, immutable' : 'no-cache',
    });
    res.end(content);
  } catch {
    res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
    res.end('not found');
  }
}

const server = createServer(async (req, res) => {
  const url = new URL(req.url || '/', `http://${req.headers.host || '127.0.0.1'}`);
  const { pathname } = url;

  if (pathname === '/collabdemo/api/health') {
    if (originAllowed(req)) applyCORS(req, res);
    if (req.method === 'OPTIONS') {
      if (!originAllowed(req)) {
        writeJSON(res, 403, { code: 'cross_origin_forbidden', error: t(resolveLocale(req, url), 'err_cross_origin_forbidden') });
        return;
      }
      res.writeHead(204, { 'Access-Control-Max-Age': '600' });
      res.end();
      return;
    }
    const ready = await manager.checkReady();
    writeJSON(res, ready ? 200 : 503, { ready, demo: 'collabdemo' });
    return;
  }

  if (pathname.startsWith('/collabdemo/api/')) {
    const reqLang = resolveLocale(req, url);
    if (!originAllowed(req)) {
      writeJSON(res, 403, { code: 'cross_origin_forbidden', error: t(reqLang, 'err_cross_origin_forbidden') });
      return;
    }
    applyCORS(req, res);
    if (req.method === 'OPTIONS') {
      res.writeHead(204, { 'Access-Control-Max-Age': '600' });
      res.end();
      return;
    }
    try {
      if (req.method === 'POST' && pathname === '/collabdemo/api/sessions') {
        const body = await readJSON(req, reqLang);
        const sessionLang = resolveLocale(req, url, body);
        const created = await manager.createSession(sessionLang);
        writeJSON(res, 201, created);
        return;
      }

      const m = pathname.match(/^\/collabdemo\/api\/sessions\/([a-f0-9]+)(?:\/([a-z-]+))?$/);
      if (!m) {
        writeJSON(res, 404, { code: 'not_found', error: t(reqLang, 'err_not_found') });
        return;
      }
      const [, sid, action] = m;
      const auth = req.headers.authorization || '';

      if (req.method === 'DELETE' && !action) {
        writeJSON(res, 200, manager.deleteSession(sid, auth, reqLang));
        return;
      }

      const session = manager.getAuthorizedSession(sid, auth, reqLang);
      const syncLang = (body = undefined) => {
        const explicit = explicitLocale(req, url, body);
        if (explicit) manager.setSessionLang(session, explicit);
        return explicit || session.lang || resolveLocale(req, url, body);
      };

      if (req.method === 'GET' && action === 'history') {
        syncLang();
        const actor = url.searchParams.get('actor') || 'alice';
        writeJSON(res, 200, await manager.getHistory(session, actor));
        return;
      }
      if (req.method === 'POST' && action === 'update') {
        const body = await readJSON(req, reqLang);
        const lang = syncLang(body);
        const result = await manager.updateMessage(session, body, lang);
        writeJSON(res, result.status === 409 ? 409 : 200, result);
        return;
      }
      if (req.method === 'POST' && action === 'updates') {
        const body = await readJSON(req, reqLang);
        syncLang(body);
        writeJSON(res, 200, await manager.listUpdates(session, body));
        return;
      }
      if (req.method === 'POST' && action === 'event-card') {
        const body = await readJSON(req, reqLang);
        const lang = syncLang(body);
        writeJSON(res, 200, await manager.sendEventCard(session, body, lang));
        return;
      }
      if (req.method === 'POST' && action === 'reaction') {
        const body = await readJSON(req, reqLang);
        const lang = syncLang(body);
        writeJSON(res, 200, await manager.toggleReaction(session, body, lang));
        return;
      }
      if (req.method === 'POST' && action === 'approval') {
        const body = await readJSON(req, reqLang);
        const lang = syncLang(body);
        writeJSON(res, 200, await manager.setApproval(session, body, lang));
        return;
      }
      if (req.method === 'POST' && action === 'thread-send') {
        const body = await readJSON(req, reqLang);
        const lang = syncLang(body);
        writeJSON(res, 200, await manager.sendThreadReply(session, body, lang));
        return;
      }
      if (req.method === 'POST' && action === 'thread-summaries') {
        const body = await readJSON(req, reqLang);
        syncLang(body);
        writeJSON(res, 200, await manager.listThreadSummaries(session, body));
        return;
      }
      if (req.method === 'GET' && action === 'thread-history') {
        const lang = syncLang();
        const actor = url.searchParams.get('actor') || 'alice';
        const threadChannelId = url.searchParams.get('threadChannelId') || '';
        writeJSON(res, 200, await manager.getThreadHistory(session, { actor, threadChannelId }, lang));
        return;
      }

      writeJSON(res, 405, { code: 'method_not_allowed', error: t(syncLang(), 'err_method_not_allowed') });
    } catch (err) {
      writeJSON(res, Number(err?.status) || 500, {
        error: err instanceof Error ? err.message : String(err),
        code: err?.code || undefined,
      });
    }
    return;
  }

  if (pathname === '/' || pathname === '/collabdemo') {
    res.writeHead(302, { Location: `/collabdemo/${url.search}` });
    res.end();
    return;
  }
  if (req.method !== 'GET' && req.method !== 'HEAD') {
    res.writeHead(405, { 'Content-Type': 'text/plain; charset=utf-8' });
    res.end('method not allowed');
    return;
  }
  await serveStatic(res, pathname);
});

server.listen(port, '127.0.0.1', () => {
  console.log(`collabdemo listening on http://127.0.0.1:${port}/collabdemo/ (api=${apiUrl})`);
});

function shutdown() {
  manager.close();
  server.close(() => process.exit(0));
  setTimeout(() => process.exit(0), 2000).unref();
}

process.on('SIGTERM', shutdown);
process.on('SIGINT', shutdown);
