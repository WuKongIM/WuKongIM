import { existsSync, readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { dirname, extname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { WuKongBackendClient } from '../../../ai-stream-backend-ts/src/index.mjs';
import { MAX_BODY_BYTES, createAiChatBff } from './bff.mjs';

const HERE = dirname(fileURLToPath(import.meta.url));
const APP_ROOT = resolve(HERE, '..', '..');
const PUBLIC_DIR = join(APP_ROOT, 'public');
const CLIENT_DIR = join(APP_ROOT, 'src', 'client');

const MIME_TYPES = {
  '.html': 'text/html; charset=utf-8',
  '.mjs': 'text/javascript; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
};

function formatHostForUrl(bindHost) {
  return bindHost.includes(':') && !bindHost.startsWith('[') ? `[${bindHost}]` : bindHost;
}

function resolveEasySdkEntry() {
  const candidates = [
    join(APP_ROOT, 'node_modules', 'easyjssdk', 'dist', 'esm', 'index.js'),
    join(APP_ROOT, 'node_modules', 'easyjssdk', 'dist', 'index.esm.js'),
    join(APP_ROOT, 'node_modules', 'easyjssdk', 'dist', 'index.mjs'),
  ];
  for (const candidate of candidates) {
    if (existsSync(candidate)) return candidate;
  }
  const pkgPath = join(APP_ROOT, 'node_modules', 'easyjssdk', 'package.json');
  if (existsSync(pkgPath)) {
    const pkg = JSON.parse(readFileSync(pkgPath, 'utf8'));
    const entry = pkg.module || pkg.exports?.['.']?.import || pkg.main;
    if (typeof entry === 'string') {
      const resolved = resolve(dirname(pkgPath), entry);
      if (existsSync(resolved)) return resolved;
    }
  }
  return null;
}

async function readBoundedStream(req, limitBytes) {
  const chunks = [];
  let total = 0;
  for await (const chunk of req) {
    const buf = typeof chunk === 'string' ? Buffer.from(chunk, 'utf8') : chunk;
    total += buf.length;
    if (total > limitBytes) {
      return null;
    }
    chunks.push(buf);
  }
  return Buffer.concat(chunks);
}

const host = process.env.HOST ?? '127.0.0.1';
if (host !== '127.0.0.1' && host !== 'localhost' && host !== '::1') {
  throw new Error(`Refusing to bind development BFF to non-loopback host: ${host}`);
}
const port = Number(process.env.PORT ?? 4173);
const wkApiUrl = process.env.WK_API_URL ?? 'http://127.0.0.1:5001';
const urlHost = formatHostForUrl(host);

const backend = new WuKongBackendClient({ apiUrl: wkApiUrl });
const bff = createAiChatBff({
  backend,
  onRunError: (err) => console.error('[ai-streaming-bff] stream error:', err),
});

const server = createServer(async (req, res) => {
  try {
    const reqUrl = new URL(req.url ?? '/', `http://${req.headers.host || `${urlHost}:${port}`}`);

    if (reqUrl.pathname.startsWith('/api/')) {
      const bodyBuf =
        req.method === 'GET' || req.method === 'HEAD'
          ? undefined
          : await readBoundedStream(req, MAX_BODY_BYTES);
      if (bodyBuf === null) {
        res.writeHead(413, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
        res.end(JSON.stringify({ error: 'request body too large' }));
        return;
      }
      const webReq = new Request(reqUrl.toString(), {
        method: req.method,
        headers: req.headers,
        body: bodyBuf,
      });
      const webRes = await bff.handleRequest(webReq);
      res.writeHead(webRes.status, Object.fromEntries(webRes.headers.entries()));
      res.end(Buffer.from(await webRes.arrayBuffer()));
      return;
    }

    if (req.method !== 'GET') {
      res.writeHead(405).end('Method Not Allowed');
      return;
    }

    let filePath = null;
    if (reqUrl.pathname === '/' || reqUrl.pathname === '/index.html') {
      filePath = join(PUBLIC_DIR, 'index.html');
    } else if (reqUrl.pathname === '/app.mjs') {
      filePath = join(PUBLIC_DIR, 'app.mjs');
    } else if (reqUrl.pathname === '/client/stream-state.mjs') {
      filePath = join(CLIENT_DIR, 'stream-state.mjs');
    } else if (reqUrl.pathname === '/vendor/easyjssdk.mjs') {
      filePath = resolveEasySdkEntry();
      if (!filePath) {
        res.writeHead(500, { 'Content-Type': 'text/plain; charset=utf-8' });
        res.end('easyjssdk not installed yet. Run `npm install` in docs-site/examples/ai-streaming-web-quickstart.');
        return;
      }
    }

    if (!filePath || !existsSync(filePath)) {
      res.writeHead(404).end('Not Found');
      return;
    }
    const contentType = MIME_TYPES[extname(filePath)] ?? 'application/octet-stream';
    res.writeHead(200, { 'Content-Type': contentType, 'Cache-Control': 'no-store' });
    res.end(readFileSync(filePath));
  } catch (err) {
    console.error('[ai-streaming-bff] request error:', err);
    if (!res.headersSent) {
      res.writeHead(500, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
      res.end(JSON.stringify({ error: 'internal server error' }));
    }
  }
});

server.listen(port, host, () => {
  console.log(`AI streaming starter running at http://${urlHost}:${port} (WuKongIM API: ${wkApiUrl})`);
  console.log(
    process.env.OPENAI_API_KEY
      ? `Model mode: OpenAI-compatible (${process.env.OPENAI_MODEL ?? 'gpt-4o-mini'})`
      : 'Model mode: built-in simulator (set OPENAI_API_KEY to use a live LLM)',
  );
});
