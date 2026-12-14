import { defineConfig } from 'vite';
import { fileURLToPath } from 'node:url';

export default defineConfig({
  base: '/multidevicedemo/',
  build: {
    outDir: fileURLToPath(new URL('../../internal/access/api/demoui/multidevicedist', import.meta.url)),
    emptyOutDir: true,
  },
});
