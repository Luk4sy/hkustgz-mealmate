import react from '@vitejs/plugin-react'
import { defineConfig, loadEnv, type ProxyOptions } from 'vite'

const DEFAULT_TARGET = 'http://127.0.0.1:8080'

export default defineConfig(({ mode }) => {
  const target = process.env.MEALMATE_PROXY_TARGET
    || loadEnv(mode, process.cwd(), '').MEALMATE_PROXY_TARGET
    || DEFAULT_TARGET
  const proxy: Record<string, ProxyOptions> = {
    '/api/v1': { target, changeOrigin: false },
    '/healthz': { target, changeOrigin: false },
  }
  return {
    plugins: [react()],
    server: { host: '127.0.0.1', port: 5173, strictPort: true, proxy },
    preview: { host: '127.0.0.1', port: 4173, strictPort: true, proxy },
    build: { outDir: 'dist', emptyOutDir: true, sourcemap: false },
  }
})
