import { defineConfig } from 'vite';

export default defineConfig({
  base: './',
  build: {
    outDir: '../../internal/access/api/demoui/tracedist',
    emptyOutDir: true,
    target: 'es2022',
  },
});
