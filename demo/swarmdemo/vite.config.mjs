import { defineConfig } from 'vite';
import { fileURLToPath } from 'node:url';

export default defineConfig({
  base: '/swarmdemo/',
  build: {
    outDir: fileURLToPath(new URL('../../internal/access/api/demoui/swarmdist', import.meta.url)),
    emptyOutDir: true,
  },
});
