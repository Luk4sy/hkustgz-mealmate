import test from 'node:test'
import assert from 'node:assert/strict'
import { createElement } from 'react'
import { renderToString } from 'react-dom/server'
import { createServer } from 'vite'
import { AUTH_KEY } from './localState.ts'

test('App restores an existing session when browser storage is readable but full', async (t) => {
  // Load the actual TSX entry component without a dev server or a listening socket.
  const vite = await createServer({
    configFile: false,
    server: { middlewareMode: true, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
    esbuild: { jsx: 'automatic' },
  })
  t.after(() => vite.close())
  const { App } = await vite.ssrLoadModule('/src/App.tsx')
  const auth = JSON.stringify({
    username: 'alice', token: 'test-session', expiresAt: new Date(Date.now() + 60_000).toISOString(),
  })
  const localStorage = {
    getItem: (key: string) => key === AUTH_KEY ? auth : null,
    setItem() { throw new DOMException('Quota exceeded', 'QuotaExceededError') },
  }
  Object.defineProperty(globalThis, 'window', { configurable: true, value: { localStorage } })
  t.after(() => { Reflect.deleteProperty(globalThis, 'window') })

  assert.match(renderToString(createElement(App)), /正在读取账号资料/)
})
