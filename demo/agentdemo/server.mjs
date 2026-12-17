import { createServer } from 'node:http';
import { readFile } from 'node:fs/promises';
import { resolve, extname, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import { createAgent } from './agent.mjs';
import { resolveLocale, t } from './i18n.mjs';

// Demo configuration belongs to this loopback business process, not WuKongIM.
const port = Number(process.env.WK_DEMO_PORT || 5178);
const api = new URL(process.env.WK_DEMO_API_URL || 'http://127.0.0.1:5001');
if (!Number.isInteger(port) || port < 1 || port > 65535 || !['http:', 'https:'].includes(api.protocol) || api.username || api.password) {
  throw Error('Invalid Demo configuration');
}
const root = resolve(fileURLToPath(new URL('../../internal/access/api/demoui/agentdist/', import.meta.url)));
const runtime = createAgent(api);
let active = 0;

const server = createServer((req, res) => {
  void serve(req, res).catch(() => {
    if (res.destroyed) return;
    if (res.headersSent) { res.destroy(); return; }
    const locale = resolveLocale(req);
    res.writeHead(503, { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' });
    res.end(JSON.stringify({ error: t(locale, 'serverRequestFailed') }));
  });
});

async function serve(req, res) {
  res.setHeader('X-Content-Type-Options', 'nosniff');
  let locale = resolveLocale(req);
  const json = (status, value) => {
    if (!res.destroyed) {
      res.writeHead(status, { 'content-type': 'application/json; charset=utf-8', 'cache-control': 'no-store' });
      res.end(JSON.stringify(value));
    }
  };
  let url;
  try {
    url = new URL(req.url, `http://127.0.0.1:${port}`);
  } catch {
    return json(400, { error: t(locale, 'serverInvalidUrl') });
  }
  if (url.pathname.startsWith('/agentdemo/api/')) {
    let host;
    try {
      host = new URL(`http://${req.headers.host}`);
    } catch {
      return json(403, { error: t(locale, 'serverLoopbackOnly') });
    }
    if (!['127.0.0.1', 'localhost', '[::1]'].includes(host.hostname)) {
      return json(403, { error: t(locale, 'serverLoopbackOnly') });
    }
    const allowed = new Set([`http://${req.headers.host}`, `https://${req.headers.host}`, api.origin]);
    if (req.headers.origin ? !allowed.has(req.headers.origin) : req.headers['sec-fetch-site'] === 'cross-site') {
      return json(403, { error: t(locale, 'serverDemoOriginOnly') });
    }
    if (req.headers.origin) {
      res.setHeader('Access-Control-Allow-Origin', req.headers.origin);
      res.setHeader('Vary', 'Origin');
    }
    if (req.method === 'OPTIONS') {
      res.writeHead(204, {
        'Access-Control-Allow-Headers': 'Content-Type, Authorization, X-WK-Demo-Lang, Accept-Language',
        'Access-Control-Allow-Methods': 'GET,POST,OPTIONS',
      });
      res.end();
      return;
    }
    if (!['GET', 'POST'].includes(req.method)) return json(405, { error: t(locale, 'serverInvalidMethod') });
    if (active >= 32) return json(503, { error: t(locale, 'serverBusy') });
    active++;
    const timer = setTimeout(() => {
      json(408, { error: t(locale, 'serverBodyTimeout') });
      req.destroy();
    }, 15000);
    try {
      let input = {};
      if (req.method === 'POST') {
        if (!req.headers['content-type']?.startsWith('application/json')) {
          return json(415, { error: t(locale, 'serverJsonRequired') });
        }
        const chunks = [];
        let bytes = 0;
        for await (const chunk of req) {
          bytes += chunk.length;
          if (bytes > 65536) return json(413, { error: t(locale, 'serverPayloadTooLarge') });
          chunks.push(chunk);
        }
        try {
          input = JSON.parse(Buffer.concat(chunks));
          if (!input || Array.isArray(input) || typeof input !== 'object') throw Error();
        } catch {
          return json(400, { error: t(locale, 'serverInvalidJson') });
        }
        locale = resolveLocale(req, input);
      }
      clearTimeout(timer);
      const result = await runtime.handle(req, res, url.pathname.slice('/agentdemo/api'.length), input, locale);
      json(result.status, result.body);
    } finally {
      clearTimeout(timer);
      active--;
    }
    return;
  }
  if (!['GET', 'HEAD'].includes(req.method)) { res.writeHead(405); res.end(); return; }
  if (url.pathname === '/' || url.pathname === '/agentdemo') { res.writeHead(302, { Location: '/agentdemo/' }); res.end(); return; }
  let file;
  try {
    file = url.pathname === '/agentdemo/'
      ? 'index.html'
      : url.pathname.startsWith('/agentdemo/assets/')
        ? decodeURIComponent(url.pathname.slice('/agentdemo/'.length))
        : '';
  } catch {
    return json(400, { error: t(locale, 'serverInvalidAssetUrl') });
  }
  const filename = resolve(root, file);
  if (!file || !filename.startsWith(root + sep)) { res.writeHead(404); res.end(); return; }
  try {
    let body = await readFile(filename);
    if (file === 'index.html') {
      body = Buffer.from(body.toString().replace(
        '</head>',
        `<meta name="wk-agent-backend" content="same-origin"><meta name="wk-demo-home" content="${api.origin.replaceAll('&', '&amp;').replaceAll('"', '&quot;')}/demos/"></head>`,
      ));
    }
    res.writeHead(200, {
      'content-type': { '.html': 'text/html; charset=utf-8', '.js': 'text/javascript; charset=utf-8', '.css': 'text/css; charset=utf-8' }[extname(filename)] || 'application/octet-stream',
      'cache-control': file === 'index.html' ? 'no-store' : 'public, max-age=31536000, immutable',
    });
    res.end(req.method === 'HEAD' ? undefined : body);
  } catch {
    res.writeHead(404);
    res.end(t(locale, 'serverBuildFirst'));
  }
}

server.listen(port, '127.0.0.1', () => console.log(`Agent demo: http://127.0.0.1:${port}/agentdemo/`));
for (const signal of ['SIGTERM', 'SIGINT']) {
  process.once(signal, async () => {
    server.close();
    await runtime.close();
    server.closeAllConnections();
  });
}
