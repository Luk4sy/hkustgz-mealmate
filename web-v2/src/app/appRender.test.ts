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
  // Sidebar: the full logo (web-size copy); mobile top bar: the character icon.
  assert.equal(html.match(/<img[^>]*\/brand\/mealmate-logo-sm\.png/g)?.length, 1)
  assert.match(html, /<a class="topbar-brand" href="#\/"><span class="agent-mark"[^>]*><img[^>]*\/brand\/mealmate-icon\.png/)
  assert.match(html, /<a class="brand" href="#\/"><img[^>]*alt="MealMate"/)
})

test('HTTP restaurant cards label Catalog evaluations as scheduled hours', async (t) => {
  const vite = await createServer({
    configFile: false,
    server: { middlewareMode: true, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
    esbuild: { jsx: 'automatic' },
  })
  t.after(() => vite.close())
  const { OpeningBadge } = await vite.ssrLoadModule('/src/components/common/Bits.tsx')
  const { I18nProvider } = await vite.ssrLoadModule('/src/i18n/I18n.tsx')
  function label(initial: 'zh' | 'en', status: 'open' | 'closed' | 'unknown', scheduled: boolean) {
    return renderToString(createElement(I18nProvider, { initial },
      createElement(OpeningBadge, { status, scheduled })))
  }
  assert.match(label('zh', 'open', true), /按收录时段营业/)
  assert.match(label('en', 'closed', true), /Closed per recorded schedule/)
  assert.match(label('zh', 'unknown', true), /营业状态未知/)
  assert.match(label('zh', 'open', false), /营业中/)

  const { RestaurantRow } = await vite.ssrLoadModule('/src/components/recommendation/RestaurantList.tsx')
  const { AgentProvider } = await vite.ssrLoadModule('/src/state/AgentProvider.tsx')
  const { createHttpAdapter } = await vite.ssrLoadModule('/src/adapters/http/index.ts')
  const row = createElement(RestaurantRow, { rank: 1, item: {
    restaurant: { id: 'r1', name: '北面馆', area: null, address: '东区一楼', categories: [], openingStatus: 'unknown', hours: null, demo: false },
    reason: null, highlights: [], matches: [],
  } })
  const html = renderToString(createElement(I18nProvider, { initial: 'zh' },
    createElement(AgentProvider, { adapter: createHttpAdapter({ storage: null }) }, row)))
  assert.match(html, /营业状态未知/)
  assert.doesNotMatch(html, /营业时间未收录/)
})

test('restaurant results render the logo for the stable restaurant ID only', async (t) => {
  const vite = await createServer({
    configFile: false,
    server: { middlewareMode: true, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
    esbuild: { jsx: 'automatic' },
  })
  t.after(() => vite.close())
  const { RestaurantRow } = await vite.ssrLoadModule('/src/components/recommendation/RestaurantList.tsx')
  const { AgentProvider } = await vite.ssrLoadModule('/src/state/AgentProvider.tsx')
  const { I18nProvider } = await vite.ssrLoadModule('/src/i18n/I18n.tsx')
  const { createHttpAdapter } = await vite.ssrLoadModule('/src/adapters/http/index.ts')
  const adapter = createHttpAdapter({ storage: null })

  function result(id: string, name: string): string {
    const row = createElement(RestaurantRow, { rank: 1, item: {
      restaurant: { id, name, area: null, address: null, categories: [], openingStatus: 'unknown', hours: null, demo: false },
      reason: null, highlights: [], matches: [],
    } })
    return renderToString(createElement(I18nProvider, { initial: 'zh' }, createElement(AgentProvider, { adapter }, row)))
  }

  const known = result('REST_XLJ_001', '小栗家饮品店')
  assert.match(known, /<img[^>]*restaurant-logos\/REST_XLJ_001\.jpg[^>]*alt=""/)
  const lanzhou = result('REST_LZLM_001', '香港科技大学兰州拉面（1B）')
  assert.match(lanzhou, /<img[^>]*restaurant-logos\/REST_LZLM_001\.png[^>]*alt=""/)
  const unknown = result('REST_UNLISTED_001', '小栗家饮品屋')
  assert.match(unknown, /class="restaurant-logo[^>]*><svg/)
  assert.doesNotMatch(unknown, /<img/)
})
