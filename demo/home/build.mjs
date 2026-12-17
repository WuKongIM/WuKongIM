import { createHash } from 'node:crypto';
import { mkdir, readFile, rm, writeFile } from 'node:fs/promises';

// Produce a dependency-free embedded catalog with content-addressed stylesheet and script assets.
const root = new URL('./', import.meta.url);
const output = new URL('../../internal/access/api/demoui/homedist/', root);
const style = await readFile(new URL('style.css', root));
const script = await readFile(new URL('i18n.js', root));
const cssAsset = `home-${createHash('sha256').update(style).digest('hex').slice(0, 12)}.css`;
const jsAsset = `home-${createHash('sha256').update(script).digest('hex').slice(0, 12)}.js`;
const sourceHtml = await readFile(new URL('index.html', root), 'utf8');
if (!sourceHtml.includes('/demos/assets/home.css') || !sourceHtml.includes('/demos/assets/home.js')) {
  throw new Error('demo/home/index.html must reference /demos/assets/home.css and /demos/assets/home.js');
}
const html = sourceHtml
  .replace('/demos/assets/home.css', `/demos/assets/${cssAsset}`)
  .replace('/demos/assets/home.js', `/demos/assets/${jsAsset}`);
await rm(output, { recursive: true, force: true });
await mkdir(new URL('assets/', output), { recursive: true });
await writeFile(new URL(`assets/${cssAsset}`, output), style);
await writeFile(new URL(`assets/${jsAsset}`, output), script);
await writeFile(new URL('index.html', output), html);
console.log(`Demo catalog built: ${cssAsset}, ${jsAsset}`);
