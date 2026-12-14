import { defineConfig } from 'vite';
import { fileURLToPath } from 'node:url';

export default defineConfig({
  base: '/webhookdemo/',
  build: {
    outDir: fileURLToPath(new URL('../../internal/access/api/demoui/webhookdist', import.meta.url)),
    emptyOutDir: true,
  },
});
