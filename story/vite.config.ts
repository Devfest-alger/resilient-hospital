import react from '@vitejs/plugin-react'
import { defineConfig } from 'vite'

// The story (#164): a static page with no backend, so it can run from any
// folder or web server. It shares the screens' design system by importing
// tokens and assets from ../web, so the dev server may read that folder too.
export default defineConfig({
  base: './',
  plugins: [react()],
  build: { outDir: 'dist', emptyOutDir: true, assetsInlineLimit: 0 },
  server: { port: 5174, fs: { allow: ['..'] } },
})
