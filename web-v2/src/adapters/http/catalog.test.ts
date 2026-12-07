import assert from 'node:assert/strict'
import { test } from 'node:test'
import { createHttpAdapter } from './index.ts'
import { dishPath, dishSearchPath, mapCatalogDish, mapCatalogDishDetail, mapCatalogRestaurant, mapPage, menuPath, restaurantPath, restaurantSearchPath } from './catalog.ts'

const sha = '59f769b0c8591426d04bcfcd8b032f948260e1ae7d71a75799d08d3435dd706a'

/** Shapes copied from the Phase 3 API Contract examples. */
const restaurant = {
  restaurant_id: 'REST_SX_001',
  name: '沙县小吃（香港科技大学店）',
  address: '港科广校园外南沙区越秀·天悦云啟北1门东南50米',
  area: 'off_campus',
  menu_count: 135,
  hours_state: null,
  opening_hours: [{ weekdays: [1, 2, 3, 4, 5, 6, 7], start_minute: 480, end_minute: 1260, daypart: null, parse_status: 'parsed' }],
  closed_weekdays: [],
}
const dish = {
  food_id: 'F_GT_014', name: '泰式打抛肉饭', restaurant_id: 'REST_GT_001', restaurant_name: '光塔餐厅',
  category: '泰式料理', meal_role: 'main_meal', item_type: 'standalone', serving_scope: 'unknown',
  image_url: '/api/v2/catalog/dishes/F_GT_014/image', description: null,
  price_fen: 2280, price_basis: 'listed', price_variant_id: 'F_GT_014:base',
  variants: [{ variant_id: 'F_GT_014:base', variant_label: null, price_fen: 2280, price_basis: 'listed' }],
}

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

function recordingFetch(respond: (url: string) => Response) {
  const urls: string[] = []
  const fetchImpl = (async (input: RequestInfo | URL) => {
    const url = String(input)
    urls.push(url)
    return respond(url)
  }) as typeof fetch
  return { urls, fetchImpl }
}

test('restaurant rows keep campus scope, address, menu count and unevaluated hours', () => {
  const r = mapCatalogRestaurant(restaurant)
  assert.equal(r.id, 'REST_SX_001')
  assert.equal(r.campus, 'off_campus')
  assert.equal(r.area, null)
  assert.equal(r.address, restaurant.address)
  assert.equal(r.dishCount, 135)
  assert.equal(r.openingStatus, 'unknown')
  assert.equal(r.priceRange, null)
  assert.equal(r.demo, false)
})

test('dish rows convert fen to yuan and keep the summary price with its spec and basis', () => {
  const d = mapCatalogDish(dish)
  assert.deepEqual(d.price, { yuan: 22.8, basis: 'listed', variantId: 'F_GT_014:base' })
  assert.deepEqual(d.variants, [{ id: 'F_GT_014:base', name: null, priceYuan: 22.8, priceBasis: 'listed', available: null }])
  assert.equal(d.imageUrl, '/api/v2/catalog/dishes/F_GT_014/image')
  assert.equal(d.demo, false)
})

test('zero stays zero, null stays unknown, and non-listed prices keep their basis', () => {
  const d = mapCatalogDish({
    ...dish, price_fen: 0, price_basis: 'listed', price_variant_id: 'a',
    variants: [
      { variant_id: 'a', variant_label: '小', price_fen: 0, price_basis: 'listed' },
      { variant_id: 'b', variant_label: '大', price_fen: null, price_basis: null },
      { variant_id: 'c', variant_label: '套餐', price_fen: 1500, price_basis: 'starting_at' },
      { variant_id: 'd', variant_label: '时价', price_fen: 900, price_basis: null },
    ],
  })
  assert.deepEqual(d.price, { yuan: 0, basis: 'listed', variantId: 'a' })
  assert.deepEqual(d.variants.map(v => [v.priceYuan, v.priceBasis]), [[0, 'listed'], [null, null], [15, 'starting_at'], [9, 'reference']])
  const unpriced = mapCatalogDish({ ...dish, price_fen: null, price_basis: null, price_variant_id: null, variants: [] })
  assert.equal(unpriced.price, null)
  assert.deepEqual(unpriced.variants, [])
})

test('malformed rows and pages are rejected instead of guessed', () => {
  assert.throws(() => mapCatalogDish({ ...dish, price_fen: 12.5 }), { name: 'ProtocolError' })
  assert.throws(() => mapCatalogDish({ ...dish, price_fen: -1 }), { name: 'ProtocolError' })
  assert.throws(() => mapCatalogRestaurant({ ...restaurant, area: 'campus' }), { name: 'ProtocolError' })
  assert.throws(() => mapPage({ items: [], next_cursor: null, total: 0, catalog_sha256: 'x' }, mapCatalogDish), { name: 'ProtocolError' })
  assert.throws(() => mapPage({ items: [], next_cursor: '', total: 0, catalog_sha256: sha }, mapCatalogDish), { name: 'ProtocolError' })
})

test('search paths send only supplied filters and convert yuan to integer fen', () => {
  assert.equal(restaurantSearchPath({}, null), '/api/v2/catalog/restaurants')
  assert.equal(restaurantSearchPath({ text: '  ', category: '' }, null), '/api/v2/catalog/restaurants')
  assert.equal(
    restaurantSearchPath({ text: '沙县', campus: 'on_campus', category: '面食', at: '2026-12-03T04:00:00.000Z', openOnly: true }, 'c1'),
    '/api/v2/catalog/restaurants?q=%E6%B2%99%E5%8E%BF&menu_category=%E9%9D%A2%E9%A3%9F&area=on_campus&at=2026-12-03T04%3A00%3A00.000Z&open_status=open&cursor=c1',
  )
  assert.throws(() => restaurantSearchPath({ openOnly: true }, null))
  assert.equal(dishSearchPath({ maxPriceYuan: 12 }, null), '/api/v2/catalog/dishes?max_price_fen=1200')
  assert.equal(dishSearchPath({ maxPriceYuan: 0 }, null), '/api/v2/catalog/dishes?max_price_fen=0')
  assert.equal(dishSearchPath({ maxPriceYuan: 19.99 }, null), '/api/v2/catalog/dishes?max_price_fen=1999')
  assert.equal(dishSearchPath({ text: '饭', category: '泰式料理' }, null), '/api/v2/catalog/dishes?q=%E9%A5%AD&category=%E6%B3%B0%E5%BC%8F%E6%96%99%E7%90%86')
})

test('the HTTP adapter pages dish search with the opaque cursor and the same query', async () => {
  const { urls, fetchImpl } = recordingFetch(url => url.includes('cursor=')
    ? jsonResponse(200, { items: [{ ...dish, food_id: 'F2' }], next_cursor: null, total: 2, catalog_sha256: sha })
    : jsonResponse(200, { items: [dish], next_cursor: 'opaque/+=', total: 2, catalog_sha256: sha }))
  const catalog = createHttpAdapter({ fetchImpl, storage: null }).catalog
  const one = await catalog.searchDishes({ text: '饭', maxPriceYuan: 30 }, null)
  assert.deepEqual([one.items.map(d => d.id), one.nextCursor, one.total, one.snapshot], [['F_GT_014'], 'opaque/+=', 2, sha])
  const two = await catalog.searchDishes({ text: '饭', maxPriceYuan: 30 }, one.nextCursor)
  assert.equal(two.nextCursor, null)
  assert.deepEqual(urls, [
    '/api/v2/catalog/dishes?q=%E9%A5%AD&max_price_fen=3000',
    '/api/v2/catalog/dishes?q=%E9%A5%AD&max_price_fen=3000&cursor=opaque%2F%2B%3D',
  ])
})

test('catalog errors map to cursor restart, not-found and retryable failures', async () => {
  const errors: Record<string, Response> = {
    cursor: jsonResponse(400, { code: 'invalid_cursor', message: 'bad cursor', retryable: false }),
    input: jsonResponse(400, { code: 'invalid_input', message: 'bad', retryable: false }),
    down: jsonResponse(503, { code: 'catalog_unavailable', message: 'down', retryable: true }),
  }
  let next: keyof typeof errors = 'cursor'
  const { fetchImpl } = recordingFetch(() => errors[next])
  const catalog = createHttpAdapter({ fetchImpl, storage: null }).catalog
  await assert.rejects(catalog.searchRestaurants({}, 'stale'), { name: 'InvalidCursorError' })
  next = 'input'
  await assert.rejects(catalog.searchRestaurants({}, null), { name: 'ApiError', code: 'invalid_input' })
  next = 'down'
  await assert.rejects(catalog.searchDishes({}, null), { name: 'ApiError', code: 'catalog_unavailable', status: 503 })
})

test('an empty result is a valid page', async () => {
  const { fetchImpl } = recordingFetch(() => jsonResponse(200, { items: [], next_cursor: null, total: 0, catalog_sha256: sha }))
  const page = await createHttpAdapter({ fetchImpl, storage: null }).catalog.searchRestaurants({}, null)
  assert.deepEqual(page, { items: [], nextCursor: null, total: 0, snapshot: sha })
})

test('restaurant detail keeps recorded schedule rows as stored', () => {
  const r = mapCatalogRestaurant({
    ...restaurant,
    opening_hours: [...restaurant.opening_hours, { weekdays: [], start_minute: null, end_minute: null, daypart: '午市', parse_status: 'unparsed' }],
    closed_weekdays: [3],
  })
  assert.deepEqual(r.schedule, [
    { weekdays: [1, 2, 3, 4, 5, 6, 7], startMinute: 480, endMinute: 1260, daypart: null, parseStatus: 'parsed' },
    { weekdays: [], startMinute: null, endMinute: null, daypart: '午市', parseStatus: 'unparsed' },
  ])
  assert.deepEqual(r.closedWeekdays, [3])
  assert.equal(mapCatalogRestaurant({ ...restaurant, hours_state: 'closed' }).openingStatus, 'closed')
  assert.throws(() => mapCatalogRestaurant({ ...restaurant, opening_hours: [{ weekdays: ['mon'] }] }), { name: 'ProtocolError' })
})

test('detail and menu paths encode the ID as one segment and send only supported params', () => {
  assert.equal(restaurantPath('REST_SX_001', null), '/api/v2/catalog/restaurants/REST_SX_001')
  assert.equal(restaurantPath('a/b c', '2026-12-03T04:00:00.000Z'), '/api/v2/catalog/restaurants/a%2Fb%20c?at=2026-12-03T04%3A00%3A00.000Z')
  assert.equal(menuPath('REST_SX_001', null), '/api/v2/catalog/restaurants/REST_SX_001/menu')
  assert.equal(menuPath('REST_SX_001', 'c/1'), '/api/v2/catalog/restaurants/REST_SX_001/menu?cursor=c%2F1')
})

test('restaurant detail and menu load independently; a missing restaurant is NotFound', async () => {
  const { urls, fetchImpl } = recordingFetch((url) => {
    if (url.endsWith('/menu')) return jsonResponse(200, { items: [{ ...dish, restaurant_id: 'REST_SX_001', variants: [] , price_fen: null, price_basis: null, price_variant_id: null }], next_cursor: null, total: 1, catalog_sha256: sha })
    if (url.includes('/restaurants/GONE')) return jsonResponse(404, { code: 'not_found', message: 'Catalog resource not found', retryable: false })
    return jsonResponse(200, restaurant)
  })
  const catalog = createHttpAdapter({ fetchImpl, storage: null }).catalog
  const [r, menu] = await Promise.all([catalog.getRestaurant('REST_SX_001', null), catalog.getMenu('REST_SX_001', null)])
  assert.equal(r.dishCount, 135)
  assert.equal(menu.items[0].variants.length, 0)
  assert.equal(menu.items[0].price, null)
  await assert.rejects(catalog.getRestaurant('GONE', null), { name: 'NotFoundError' })
  assert.deepEqual(urls.slice(0, 2).sort(), ['/api/v2/catalog/restaurants/REST_SX_001', '/api/v2/catalog/restaurants/REST_SX_001/menu'])
})

const detail = {
  ...dish,
  menu_labels: {
    cuisine: { status: 'recorded', value: '泰式料理' },
    ingredients: { status: 'recorded', value: '猪肉、打抛叶、米饭' },
    spice_level: { status: 'recorded', value: '辣' },
  },
}

test('dish detail keeps verified labels and their unknown / not-applicable states', () => {
  assert.deepEqual(mapCatalogDishDetail(detail).labels, {
    cuisine: { status: 'recorded', value: '泰式料理' },
    ingredients: { status: 'recorded', value: '猪肉、打抛叶、米饭' },
    spiceLevel: { status: 'recorded', value: '辣' },
  })
  const unknown = mapCatalogDishDetail({ ...detail, menu_labels: {
    cuisine: { status: 'unknown', value: null }, ingredients: { status: 'unknown', value: null }, spice_level: { status: 'not_applicable', value: null },
  } })
  assert.deepEqual(unknown.labels?.spiceLevel, { status: 'not_applicable', value: null })
  assert.deepEqual(unknown.labels?.ingredients, { status: 'unknown', value: null })
  assert.throws(() => mapCatalogDishDetail({ ...detail, menu_labels: { ...detail.menu_labels, cuisine: { status: 'unknown', value: '泰式' } } }), { name: 'ProtocolError' })
  assert.throws(() => mapCatalogDishDetail({ ...detail, menu_labels: { ...detail.menu_labels, cuisine: { status: 'recorded', value: '' } } }), { name: 'ProtocolError' })
  assert.throws(() => mapCatalogDishDetail(dish), { name: 'ProtocolError' })
})

test('dish detail uses the exact food_id, then its restaurant; a failed restaurant does not hide the dish', async () => {
  let restaurantStatus = 200
  const { urls, fetchImpl } = recordingFetch((url) => {
    if (url.startsWith('/api/v2/catalog/dishes/F_GT_014')) return jsonResponse(200, detail)
    if (url.startsWith('/api/v2/catalog/restaurants/REST_GT_001')) {
      return restaurantStatus === 200 ? jsonResponse(200, { ...restaurant, restaurant_id: 'REST_GT_001', name: '光塔餐厅', hours_state: 'open' })
        : jsonResponse(503, { code: 'catalog_unavailable', message: 'down', retryable: true })
    }
    return jsonResponse(404, { code: 'not_found', message: 'Catalog resource not found', retryable: false })
  })
  const catalog = createHttpAdapter({ fetchImpl, storage: null }).catalog
  const found = await catalog.getDish('F_GT_014')
  assert.equal(found.dish.id, 'F_GT_014')
  assert.equal(found.restaurant?.openingStatus, 'open')
  assert.equal(urls[0], '/api/v2/catalog/dishes/F_GT_014')
  assert.match(urls[1], /^\/api\/v2\/catalog\/restaurants\/REST_GT_001\?at=/)
  restaurantStatus = 503
  const partial = await catalog.getDish('F_GT_014')
  assert.equal(partial.restaurant, null)
  assert.equal(partial.dish.name, '泰式打抛肉饭')
  await assert.rejects(catalog.getDish('F_HELD'), { name: 'NotFoundError' })
  assert.equal(dishPath('F 1/2'), '/api/v2/catalog/dishes/F%201%2F2')
})
