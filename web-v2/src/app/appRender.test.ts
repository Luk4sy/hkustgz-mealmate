import test from 'node:test'
import assert from 'node:assert/strict'
import { createElement } from 'react'
import { renderToString } from 'react-dom/server'
import { createServer } from 'vite'
import { createDemoAdapter } from '../adapters/demo/index.ts'
import { memoryStore } from '../adapters/demo/agent.ts'

test('the app renders Home with the demo banner and no backend', async (t) => {
  // Load the real TSX entry through Vite without starting a server socket.
  const vite = await createServer({
    configFile: false,
    server: { middlewareMode: true, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
    esbuild: { jsx: 'automatic' },
  })
  t.after(() => vite.close())
  const { App } = await vite.ssrLoadModule('/src/app/App.tsx')
  const adapter = createDemoAdapter({ locale: () => 'zh', store: memoryStore(), speed: 0 })
  const html = renderToString(createElement(App, { adapter }))
  assert.match(html, /今天吃什么，交给我来想。|Let(&#x27;|')s figure out what to eat\./)
  assert.match(html, /演示数据|Demo data|餐厅、菜品和价格均为虚构示例|Restaurants, dishes and prices are fictional/)
})
