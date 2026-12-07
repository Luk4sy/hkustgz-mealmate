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

test('HTTP chat cards link to detail pages by stable ID and keep the recommended spec', async (t) => {
  const vite = await createServer({
    configFile: false,
    server: { middlewareMode: true, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
    esbuild: { jsx: 'automatic' },
  })
  t.after(() => vite.close())
  const { DishCard } = await vite.ssrLoadModule('/src/components/recommendation/DishCard.tsx')
  const { RestaurantRow } = await vite.ssrLoadModule('/src/components/recommendation/RestaurantList.tsx')
  const { AgentProvider } = await vite.ssrLoadModule('/src/state/AgentProvider.tsx')
  const { I18nProvider } = await vite.ssrLoadModule('/src/i18n/I18n.tsx')
  const { createHttpAdapter } = await vite.ssrLoadModule('/src/adapters/http/index.ts')
  const adapter = createHttpAdapter({ storage: null })
  const render = (node: React.ReactNode) => renderToString(createElement(I18nProvider, { initial: 'zh' }, createElement(AgentProvider, { adapter }, node)))

  const dish = (variant: unknown) => render(createElement(DishCard, { rank: 1, item: {
    dish: { id: 'F_GT_014', name: '泰式打抛肉饭', restaurantId: 'REST_GT_001', restaurantName: '光塔餐厅', area: null, category: null, imageUrl: null, tags: [], demo: false },
    variant, reason: null, matches: [],
  } }))
  const withSpec = dish({ id: 'F_GT_014:base', name: null, priceYuan: 22.8 })
  // Name (focusable) and photo (pointer only) open the dish with its spec; the restaurant name opens the restaurant.
  assert.equal(withSpec.match(/href="#\/dishes\/F_GT_014\?variant=F_GT_014%3Abase"/g)?.length, 2)
  assert.match(withSpec, /<a class="dish-card-media" href="#\/dishes\/F_GT_014\?variant=F_GT_014%3Abase" tabindex="-1" aria-hidden="true">/)
  assert.match(withSpec, /<h3[^>]*><a href="#\/dishes\/F_GT_014\?variant=F_GT_014%3Abase">泰式打抛肉饭<\/a>/)
  assert.match(withSpec, /href="#\/restaurants\/REST_GT_001">光塔餐厅<\/a>/)
  assert.match(withSpec, /暂无图片/)
  assert.doesNotMatch(dish(null), /variant=/)

  const row = render(createElement(RestaurantRow, { rank: 1, item: {
    restaurant: { id: 'REST_GT_001', name: '光塔餐厅', area: null, address: null, categories: [], openingStatus: 'unknown', hours: null, demo: false },
    reason: null, highlights: [{ dishId: 'F_GT_014', name: '泰式打抛肉饭', priceYuan: 22.8 }], matches: [],
  } }))
  assert.match(row, /<h3[^>]*><a href="#\/restaurants\/REST_GT_001">光塔餐厅<\/a>/)
  assert.match(row, /<a href="#\/dishes\/F_GT_014">泰式打抛肉饭<\/a>/)
})
