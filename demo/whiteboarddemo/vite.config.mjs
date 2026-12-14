import { defineConfig } from 'vite';

export default defineConfig({
  base: './',
  build: {
    outDir: '../../internal/access/api/demoui/whiteboarddist',
    emptyOutDir: true,
    target: 'es2022',
  },
});
