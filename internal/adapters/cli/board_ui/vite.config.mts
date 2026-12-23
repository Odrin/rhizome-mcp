import { defineConfig } from 'vite';
import vue from '@vitejs/plugin-vue';

export default defineConfig({
  plugins: [vue()],
  define: {
    'process.env.NODE_ENV': JSON.stringify('production'),
  },
  build: {
    target: 'es2022',
    cssCodeSplit: false,
    sourcemap: false,
    lib: {
      entry: 'src/main.ts',
      name: 'RhizomeBoard',
      formats: ['iife'],
      fileName: () => 'board.js',
      cssFileName: 'board',
    },
    rollupOptions: {
      output: { inlineDynamicImports: true },
    },
  },
});
