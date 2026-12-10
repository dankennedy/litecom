/// <reference types="vitest/config" />
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

// In development the Vite server proxies the API and WebSocket to a local litecomd on :8080.
export default defineConfig({
  plugins: [vue()],
  server: {
    proxy: {
      '/v1': { target: 'http://localhost:8080', ws: true },
      '/hooks': 'http://localhost:8080',
      '/version': 'http://localhost:8080',
    },
  },
  build: {
    target: 'es2022',
    sourcemap: false,
  },
  test: {
    environment: 'jsdom',
    globalSetup: ['./test/server.ts'],
  },
})
