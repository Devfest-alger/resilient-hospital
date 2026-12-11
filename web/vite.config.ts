import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

const node = process.env.WASL_NODE ?? 'http://127.0.0.1:8080'

export default defineConfig({
  base: '/web/',
  plugins: [react()],
  // The node's CSP is default-src 'self': no data: URLs, so no inlined assets.
  build: { outDir: 'dist', emptyOutDir: true, assetsInlineLimit: 0 },
  server: {
    proxy: { '/api': { target: node, secure: false, changeOrigin: true } },
  },
})
