import react from '@vitejs/plugin-react'
import { defineConfig, loadEnv, type Plugin, type ProxyOptions } from 'vite'

const DEFAULT_TARGET = 'http://127.0.0.1:8080'
const V2_ROUTE = '^/api/v2(?:/|\\?|$)'
const V2_PATH = new RegExp(V2_ROUTE)

function localV2Boundary(): Plugin {
  return {
    name: 'mealmate-local-v2-boundary',
    configureServer({ middlewares }) {
      middlewares.use((req, res, next) => {
        if (!V2_PATH.test(req.url ?? '')) return next()

        const host = req.headers.host ?? ''
        const origin = req.headers.origin
        const site = req.headers['sec-fetch-site']
        const read = req.method === 'GET' || req.method === 'HEAD'
        if (/^127\.0\.0\.1(?::\d+)?$/.test(host) &&
          (site === undefined || site === 'same-origin' || (read && site === 'none')) &&
          (origin === `http://${host}` || (read && origin === undefined))) return next()

        res.statusCode = 403
        res.setHeader('Content-Type', 'application/json')
        res.end(JSON.stringify({ code: 'origin_forbidden' }))
      })
    },
  }
}

export default defineConfig(({ mode, command }) => {
  const target = process.env.MEALMATE_PROXY_TARGET
    || loadEnv(mode, process.cwd(), '').MEALMATE_PROXY_TARGET
    || DEFAULT_TARGET
  const proxy: Record<string, ProxyOptions> = {
    '/api/v1': { target, changeOrigin: false },
    '/healthz': { target, changeOrigin: false },
  }
  const plugins = [...react()]
  const v2Target = process.env.MEALMATE_V2_PROXY_TARGET
  if (command === 'serve' && v2Target) {
    const token = process.env.MEALMATE_V2_DEV_TOKEN
    if (!/^http:\/\/127\.0\.0\.1:\d+$/.test(v2Target) || !token || token.length < 16) {
      throw new Error('V2 dev proxy requires a numeric loopback target and a server-side development token')
    }
    plugins.push(localV2Boundary())
    proxy[V2_ROUTE] = {
      target: v2Target,
      configure(server) {
        server.on('proxyReq', request => {
          request.setHeader('Authorization', `Bearer ${token}`)
        })
      },
    }
  }
  return {
    plugins,
    server: { host: '127.0.0.1', port: 5174, strictPort: true, proxy },
    preview: {
      host: '127.0.0.1', port: 4174, strictPort: true,
      proxy: { '/api/v1': proxy['/api/v1'], '/healthz': proxy['/healthz'] },
    },
    build: { outDir: 'dist', emptyOutDir: true, sourcemap: false },
  }
})
