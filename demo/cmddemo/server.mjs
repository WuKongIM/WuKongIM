import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { extname, isAbsolute, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { CmdSyncManager } from './manager.mjs';
import { explicitLocale, resolveLocale, t } from './i18n.mjs';

const port = Number(process.env.WK_DEMO_PORT || 5186);
const publicApiUrl = (process.env.WK_DEMO_API_URL || 'http://127.0.0.1:5001').replace(/\/+$/, '');
const apiUrl = (process.env.WK_DEMO_INTERNAL_API_URL || publicApiUrl).replace(/\/+$/, '');
const publicOrigin = (() => { try { return new URL(publicApiUrl).origin; } catch { return ''; } })();
const homeUrl = (process.env.WK_DEMO_HOME_URL || `${publicApiUrl}/demos/`).trim();
const wsUrl = (process.env.WK_DEMO_WS_URL || '').trim();
const distDir = fileURLToPath(new URL('../../internal/access/api/demoui/cmddist', import.meta.url));
const maxBodyBytes = 64 * 1024;
const mimeTypes = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.json': 'application/json; charset=utf-8',
};

const manager = new CmdSyncManager({ apiUrl, wsUrl });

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

function applyCors(req, res) {
  const origin = req.headers.origin;
  if (!origin) return;
  res.setHeader('Access-Control-Allow-Origin', origin);
  res.setHeader('Vary', 'Origin');
  res.setHeader('Access-Control-Allow-Methods', 'GET, POST, DELETE, OPTIONS');
  res.setHeader('Access-Control-Allow-Headers', 'Content-Type, Authorization, X-WK-Demo-Lang, Accept-Language');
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
        const err = new Error(t(lang, 'errRequestTooLarge'));
        err.status = 413;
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
        const err = new Error(t(lang, 'errInvalidJson'));
        err.status = 400;
        rejectBody(err);
      }
    });
    req.on('error', rejectBody);
  });
}

function injectMeta(html) {
  const escapedHome = homeUrl.replace(/"/g, '&quot;');
  const tags = `<meta name="wk-cmd-backend" content="same-origin"><meta name="wk-demo-home" content="${escapedHome}">`;
  return html.includes('</head>') ? html.replace('</head>', `  ${tags}\n</head>`) : `${tags}${html}`;
}

async function serveStatic(res, pathname) {
  const prefix = '/cmddemo';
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
  const reqLang = resolveLocale(req, url);

  if (pathname === '/cmddemo/api/health') {
    if (originAllowed(req)) applyCors(req, res);
    const ready = await manager.checkReady();
    writeJSON(res, ready ? 200 : 503, { ready, demo: 'cmddemo' });
    return;
  }

  if (pathname.startsWith('/cmddemo/api/')) {
    if (!originAllowed(req)) {
      writeJSON(res, 403, { error: t(reqLang, 'errCrossOriginForbidden') });
      return;
    }
    applyCors(req, res);
    if (req.method === 'OPTIONS') {
      res.writeHead(204);
      res.end();
      return;
    }
    try {
      if (req.method === 'POST' && pathname === '/cmddemo/api/sessions') {
        const body = await readJSON(req, reqLang);
        const lang = resolveLocale(req, url, body);
        const created = await manager.createSession(lang);
        writeJSON(res, 201, created);
        return;
      }

      const m = pathname.match(/^\/cmddemo\/api\/sessions\/([a-f0-9]+)(?:\/([a-z-]+))?$/);
      if (!m) {
        writeJSON(res, 404, { error: t(reqLang, 'errNotFound') });
        return;
      }
      const [, sid, action] = m;
      const auth = req.headers.authorization || '';

      if (req.method === 'DELETE' && !action) {
        writeJSON(res, 200, manager.deleteSession(sid, auth, reqLang));
        return;
      }

      const session = manager.getAuthorizedSession(sid, auth, reqLang);
      const urlExplicit = explicitLocale(req, url);

      if (req.method === 'GET' && action === 'inspect') {
        writeJSON(res, 200, await manager.inspect(session, urlExplicit));
        return;
      }
      if (req.method === 'POST' && action === 'push-cmd') {
        const body = await readJSON(req, urlExplicit || session.lang || reqLang);
        const explicit = explicitLocale(req, url, body);
        writeJSON(res, 200, await manager.pushCmd(session, body, explicit));
        return;
      }
      if (req.method === 'POST' && action === 'push-transient') {
        const body = await readJSON(req, urlExplicit || session.lang || reqLang);
        const explicit = explicitLocale(req, url, body);
        writeJSON(res, 200, await manager.pushTransient(session, body, explicit));
        return;
      }
      if (req.method === 'POST' && action === 'push-chat') {
        const body = await readJSON(req, urlExplicit || session.lang || reqLang);
        const explicit = explicitLocale(req, url, body);
        writeJSON(res, 200, await manager.pushChat(session, body, explicit));
        return;
      }
      if (req.method === 'POST' && action === 'sync-cmd') {
        const body = await readJSON(req, urlExplicit || session.lang || reqLang);
        const explicit = explicitLocale(req, url, body);
        writeJSON(res, 200, await manager.syncCmd(session, explicit));
        return;
      }
      if (req.method === 'POST' && action === 'ack-cmd') {
        const body = await readJSON(req, urlExplicit || session.lang || reqLang);
        const explicit = explicitLocale(req, url, body);
        writeJSON(res, 200, await manager.ackCmd(session, body, explicit));
        return;
      }
      if (req.method === 'POST' && action === 'clear-unread') {
        const body = await readJSON(req, urlExplicit || session.lang || reqLang);
        const explicit = explicitLocale(req, url, body);
        writeJSON(res, 200, await manager.clearChatUnread(session, explicit));
        return;
      }

      writeJSON(res, 405, { error: t(urlExplicit || session.lang || reqLang, 'errMethodNotAllowed') });
    } catch (err) {
      writeJSON(res, Number(err?.status) || 500, {
        error: err instanceof Error ? err.message : String(err),
      });
    }
    return;
  }

  if (pathname === '/' || pathname === '/cmddemo') {
    res.writeHead(302, { Location: `/cmddemo/${url.search}` });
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
  console.log(`cmddemo listening on http://127.0.0.1:${port}/cmddemo/ (api=${apiUrl})`);
});

function shutdown() {
  manager.close();
  server.close(() => process.exit(0));
  setTimeout(() => process.exit(0), 2000).unref();
}

process.on('SIGTERM', shutdown);
process.on('SIGINT', shutdown);
