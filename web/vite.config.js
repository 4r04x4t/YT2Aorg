import { svelte } from '@sveltejs/vite-plugin-svelte';
import { defineConfig } from 'vite';
import { fakeApi } from './fake/plugin.js';

export default defineConfig({
  plugins: [svelte(), fakeApi()],
  // Unit tests run in Node, but the state modules must be the ones a browser gets.
  resolve: process.env.VITEST ? { conditions: ['browser'] } : {},
  server: { host: '127.0.0.1', port: 5173, strictPort: true, fs: { allow: ['..'] } },
  build: {
    outDir: '../internal/adapters/web/dist',
    emptyOutDir: true,
    // The policy of the server allows no data: address, so every file stays a file.
    assetsInlineLimit: 0,
    sourcemap: false,
    modulePreload: { polyfill: false },
    target: ['chrome111', 'firefox114', 'safari16.4'],
    license: { fileName: 'licenses.txt' }
  },
  test: {
    include: ['tests/unit/**/*.test.js'],
    environment: 'node',
    setupFiles: ['tests/unit/setup.js'],
    restoreMocks: true
  }
});
