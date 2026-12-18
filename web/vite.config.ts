import { defineConfig } from 'vitest/config'
import react from '@vitejs/plugin-react'

export default defineConfig({
  plugins: [react()],
  build: {
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (id.endsWith('/check-v2.js')) return 'batch-contract'
          if (id.endsWith('/check-v1.js')) return 'small-contract'
        },
      },
    },
  },
  test: { environment: 'jsdom', restoreMocks: true },
  server: {
    proxy: { '^/v[12]/': process.env.READYREC_DEV_SERVER ?? 'http://127.0.0.1:8080' },
  },
})
