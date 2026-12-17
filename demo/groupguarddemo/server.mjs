import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { extname, isAbsolute, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { explicitLocale, resolveLocale, t } from './i18n.mjs';
import { GroupGuardManager } from './manager.mjs';

const port = Number(process.env.WK_DEMO_PORT || 5185);
const publicApiUrl = (process.env.WK_DEMO_API_URL || 'http://127.0.0.1:5001').replace(/\/+$/, '');
const apiUrl = (process.env.WK_DEMO_INTERNAL_API_URL || publicApiUrl).replace(/\/+$/, '');
const publicOrigin = (() => { try { return new URL(publicApiUrl).origin; } catch { return ''; } })();
const homeUrl = (process.env.WK_DEMO_HOME_URL || `${publicApiUrl}/demos/`).trim();
const wsUrl = (process.env.WK_DEMO_WS_URL || '').trim();
const distDir = fileURLToPath(new URL('../../internal/access/api/demoui/groupguarddist', import.meta.url));
const maxBodyBytes = 64 * 1024;
const mimeTypes = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.json': 'application/json; charset=utf-8',
};

const manager = new GroupGuardManager({ apiUrl, wsUrl });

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

function applyCorsHeaders(req, res) {
  const origin = req.headers.origin;
  if (origin) {
    res.setHeader('Access-Control-Allow-Origin', origin);
    res.setHeader('Vary', 'Origin');
  }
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
  const tags = `<meta name="wk-groupguard-backend" content="same-origin"><meta name="wk-demo-home" content="${escapedHome}">`;
  return html.includes('</head>') ? html.replace('</head>', `  ${tags}\n</head>`) : `${tags}${html}`;
}

async function serveStatic(res, pathname, lang = 'en') {
  const prefix = '/groupguarddemo';
  const tail = pathname.startsWith(prefix) ? pathname.slice(prefix.length) : pathname;
  let relPath = tail === '' || tail === '/' ? 'index.html' : tail.replace(/^\/+/, '');
  try {
    relPath = decodeURIComponent(relPath);
  } catch {
    res.writeHead(400, { 'Content-Type': 'text/plain; charset=utf-8' });
    res.end(t(lang, 'err_invalid_path'));
    return;
  }
  const target = resolve(distDir, relPath);
  const rel = relative(distDir, target);
  if (rel.startsWith('..') || isAbsolute(rel)) {
    res.writeHead(403, { 'Content-Type': 'text/plain; charset=utf-8' });
    res.end(t(lang, 'err_forbidden'));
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
    res.end(t(lang, 'err_not_found'));
  }
}

const server = createServer(async (req, res) => {
  const url = new URL(req.url || '/', `http://${req.headers.host || '127.0.0.1'}`);
  const { pathname, search } = url;
  const reqLang = resolveLocale(req, url);

  if (pathname === '/groupguarddemo/api/health') {
    if (!originAllowed(req)) {
      writeJSON(res, 403, { code: 'cross_origin_forbidden', error: t(reqLang, 'err_cross_origin_forbidden') });
      return;
    }
    applyCorsHeaders(req, res);
    if (req.method === 'OPTIONS') {
      res.writeHead(204, {
        'Access-Control-Allow-Methods': 'GET, POST, DELETE, OPTIONS',
        'Access-Control-Allow-Headers': 'Content-Type, Authorization, X-WK-Demo-Lang, Accept-Language',
        'Access-Control-Max-Age': '600',
      });
      res.end();
      return;
    }
    const ready = await manager.checkReady();
    writeJSON(res, ready ? 200 : 503, { ready, demo: 'groupguarddemo' });
    return;
  }

  if (pathname.startsWith('/groupguarddemo/api/')) {
    if (!originAllowed(req)) {
      writeJSON(res, 403, { code: 'cross_origin_forbidden', error: t(reqLang, 'err_cross_origin_forbidden') });
      return;
    }
    applyCorsHeaders(req, res);
    if (req.method === 'OPTIONS') {
      res.writeHead(204, {
        'Access-Control-Allow-Methods': 'GET, POST, DELETE, OPTIONS',
        'Access-Control-Allow-Headers': 'Content-Type, Authorization, X-WK-Demo-Lang, Accept-Language',
        'Access-Control-Max-Age': '600',
      });
      res.end();
      return;
    }
    try {
      if (req.method === 'POST' && pathname === '/groupguarddemo/api/sessions') {
        const body = await readJSON(req, reqLang);
        const sessionLang = resolveLocale(req, url, body);
        const created = await manager.createSession(sessionLang);
        writeJSON(res, 201, created);
        return;
      }

      const m = pathname.match(/^\/groupguarddemo\/api\/sessions\/([a-f0-9]+)(?:\/([a-z-]+))?$/);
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
      const headerOrQueryLang = explicitLocale(req, url);
      if (headerOrQueryLang) {
        manager.setSessionLang(session, headerOrQueryLang);
      }

      if (req.method === 'GET' && action === 'status') {
        writeJSON(res, 200, await manager.getStatus(session));
        return;
      }
      if (req.method === 'GET' && action === 'history') {
        const actor = url.searchParams.get('actor') || 'alice';
        const effectiveLang = headerOrQueryLang || session.lang || reqLang;
        writeJSON(res, 200, await manager.getHistory(session, actor, effectiveLang));
        return;
      }

      const applyBodyLang = (body) => {
        const explicit = explicitLocale(req, url, body);
        if (explicit) return manager.setSessionLang(session, explicit);
        return session.lang || resolveLocale(req, url, body);
      };

      if (req.method === 'POST' && action === 'member') {
        const body = await readJSON(req, session.lang || reqLang);
        const effectiveLang = applyBodyLang(body);
        writeJSON(res, 200, await manager.mutateMember(session, body, effectiveLang));
        return;
      }
      if (req.method === 'POST' && action === 'announcement') {
        const body = await readJSON(req, session.lang || reqLang);
        const effectiveLang = applyBodyLang(body);
        writeJSON(res, 200, await manager.setAnnouncementMode(session, body, effectiveLang));
        return;
      }
      if (req.method === 'POST' && action === 'send-ban') {
        const body = await readJSON(req, session.lang || reqLang);
        const effectiveLang = applyBodyLang(body);
        writeJSON(res, 200, await manager.setSendBan(session, body, effectiveLang));
        return;
      }
      if (req.method === 'POST' && action === 'blacklist') {
        const body = await readJSON(req, session.lang || reqLang);
        const effectiveLang = applyBodyLang(body);
        writeJSON(res, 200, await manager.setBlacklist(session, body, effectiveLang));
        return;
      }
      if (req.method === 'POST' && action === 'clear-history') {
        const body = await readJSON(req, session.lang || reqLang);
        const effectiveLang = applyBodyLang(body);
        writeJSON(res, 200, await manager.clearMemberHistory(session, body, effectiveLang));
        return;
      }
      if (req.method === 'POST' && action === 'channel-state') {
        const body = await readJSON(req, session.lang || reqLang);
        const effectiveLang = applyBodyLang(body);
        writeJSON(res, 200, await manager.setChannelState(session, body, effectiveLang));
        return;
      }

      writeJSON(res, 405, { code: 'method_not_allowed', error: t(session.lang || reqLang, 'err_method_not_allowed') });
    } catch (err) {
      writeJSON(res, Number(err?.status) || 500, {
        ...(err?.code ? { code: err.code } : {}),
        error: err instanceof Error ? err.message : t(reqLang, 'err_internal'),
      });
    }
    return;
  }

  if (pathname === '/' || pathname === '/groupguarddemo') {
    res.writeHead(302, { Location: `/groupguarddemo/${search}` });
    res.end();
    return;
  }
  if (req.method !== 'GET' && req.method !== 'HEAD') {
    res.writeHead(405, { 'Content-Type': 'text/plain; charset=utf-8' });
    res.end(t(reqLang, 'err_method_not_allowed'));
    return;
  }
  await serveStatic(res, pathname, reqLang);
});

server.listen(port, '127.0.0.1', () => {
  console.log(`groupguarddemo listening on http://127.0.0.1:${port}/groupguarddemo/ (api=${apiUrl})`);
});

function shutdown() {
  manager.close();
  server.close(() => process.exit(0));
  setTimeout(() => process.exit(0), 2000).unref();
}

process.on('SIGTERM', shutdown);
process.on('SIGINT', shutdown);
