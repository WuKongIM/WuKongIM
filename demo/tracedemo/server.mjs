import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { extname, isAbsolute, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { TraceXRayManager } from './manager.mjs';
import { explicitLocale, resolveLocale, t } from './i18n.mjs';

const port = Number(process.env.WK_DEMO_PORT || 5189);
const publicApiUrl = (process.env.WK_DEMO_API_URL || 'http://127.0.0.1:5001').replace(/\/+$/, '');
const apiUrl = (process.env.WK_DEMO_INTERNAL_API_URL || publicApiUrl).replace(/\/+$/, '');
const publicOrigin = (() => { try { return new URL(publicApiUrl).origin; } catch { return ''; } })();
const homeUrl = (process.env.WK_DEMO_HOME_URL || `${publicApiUrl}/demos/`).trim();
const wsUrl = (process.env.WK_DEMO_WS_URL || '').trim();
const distDir = fileURLToPath(new URL('../../internal/access/api/demoui/tracedist', import.meta.url));
const maxBodyBytes = 64 * 1024;
const mimeTypes = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.svg': 'image/svg+xml',
  '.json': 'application/json; charset=utf-8',
};

const manager = new TraceXRayManager({ apiUrl, wsUrl });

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
  res.setHeader('Access-Control-Allow-Methods', 'GET, POST, OPTIONS');
  res.setHeader('Access-Control-Allow-Headers', 'Content-Type, X-WK-Demo-Token, X-WK-Demo-Lang, Accept-Language');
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
  const tags = `<meta name="wk-trace-backend" content="same-origin"><meta name="wk-demo-home" content="${escapedHome}">`;
  return html.includes('</head>') ? html.replace('</head>', `  ${tags}\n</head>`) : `${tags}${html}`;
}

async function serveStatic(res, pathname) {
  const prefix = '/tracedemo';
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
  const pathname = url.pathname;

  if (pathname === '/' || pathname === '/tracedemo') {
    res.writeHead(302, { Location: `/tracedemo/${url.search || ''}` });
    res.end();
    return;
  }

  if (pathname.startsWith('/tracedemo/api/')) {
    const reqLang = resolveLocale(req, url);
    if (!originAllowed(req)) {
      writeJSON(res, 403, { error: t(reqLang, 'errOriginNotAllowed') });
      return;
    }
    applyCors(req, res);
    if (req.method === 'OPTIONS') {
      res.writeHead(204);
      res.end();
      return;
    }
    try {
      if (req.method === 'GET' && pathname === '/tracedemo/api/health') {
        const ready = await manager.checkReady();
        writeJSON(res, ready ? 200 : 503, { ready, demo: 'trace' });
        return;
      }

      if (req.method === 'POST' && pathname === '/tracedemo/api/session') {
        const body = await readJSON(req, reqLang);
        const lang = resolveLocale(req, url, body);
        writeJSON(res, 200, await manager.createSession(lang));
        return;
      }

      const token = String(req.headers['x-wk-demo-token'] || '');
      const body = req.method === 'POST' ? await readJSON(req, reqLang) : {};
      const lang = resolveLocale(req, url, body);
      const explicitLang = explicitLocale(req, url, body);
      const sessionId = String(body.sessionId || '');

      if (req.method === 'POST' && pathname === '/tracedemo/api/trace/send') {
        writeJSON(res, 200, await manager.sendTracedMessage(sessionId, token, {
          content: body.content,
          mode: body.mode === 'denylist' ? 'denylist' : 'normal',
          lang,
          explicitLang,
        }));
        return;
      }
      if (req.method === 'POST' && pathname === '/tracedemo/api/trace/burst') {
        writeJSON(res, 200, await manager.sendBurstTraced(sessionId, token, {
          count: body.count,
          prefix: body.prefix,
          lang,
          explicitLang,
        }));
        return;
      }
      if (req.method === 'POST' && pathname === '/tracedemo/api/trace/lookup') {
        writeJSON(res, 200, await manager.lookupMessage(sessionId, token, {
          clientMsgNo: body.clientMsgNo,
          channelKey: body.channelKey,
          messageSeq: body.messageSeq,
          lang,
          explicitLang,
        }));
        return;
      }
      if (req.method === 'POST' && pathname === '/tracedemo/api/telemetry') {
        writeJSON(res, 200, await manager.telemetry(sessionId, token, { lang, explicitLang }));
        return;
      }

      writeJSON(res, 404, { error: t(reqLang, 'errNotFound') });
    } catch (err) {
      writeJSON(res, err?.status || 500, { error: err?.message || t(reqLang, 'errInternal') });
    }
    return;
  }

  if (req.method === 'GET' && pathname.startsWith('/tracedemo/')) {
    await serveStatic(res, pathname);
    return;
  }

  res.writeHead(404, { 'Content-Type': 'text/plain; charset=utf-8' });
  res.end('not found');
});

server.listen(port, '127.0.0.1', () => {
  console.log(`WuKongIM Trace X-Ray Demo listening on http://127.0.0.1:${port}/tracedemo/`);
});

for (const sig of ['SIGINT', 'SIGTERM']) {
  process.once(sig, () => {
    manager.close();
    server.close(() => process.exit(0));
  });
}
