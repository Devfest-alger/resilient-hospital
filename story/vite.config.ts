import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// The simulation (#164, #121): a static page, so it can run from any folder
// or web server; the simulator serves it with its API for the Live tab. It
// shares the screens' design system by importing tokens and assets from
// ../web, so the dev server may read that folder too.
//
// In development, /api goes to the simulator on this computer. The simulator
// refuses another origin, so the proxy presents itself as the simulator and
// drops the browser's Origin header: the same request the built page makes.
const simulator = process.env.WASL_SIMULATOR ?? 'http://127.0.0.1:18900'

export default defineConfig({
  base: './',
  plugins: [react()],
  build: { outDir: 'dist', emptyOutDir: true, assetsInlineLimit: 0 },
  server: {
    port: 5174,
    fs: { allow: ['..'] },
    proxy: {
      '/api': {
        target: simulator,
        changeOrigin: true,
        configure: (proxy) => proxy.on('proxyReq', (req) => req.removeHeader('origin')),
      },
    },
  },
})
