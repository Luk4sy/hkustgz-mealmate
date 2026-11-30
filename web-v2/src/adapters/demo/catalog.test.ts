import test from 'node:test'
import assert from 'node:assert/strict'
import { createDemoCatalog, filterDishes, lowestKnownPrice } from './catalog.ts'
import { DEMO_DISHES, DEMO_RESTAURANTS } from './data.ts'

test('every demo record is marked as demo data', () => {
  assert.ok(DEMO_RESTAURANTS.every(r => r.demo))
  assert.ok(DEMO_DISHES.every(d => d.demo))
})

test('a price ceiling hides dishes without a known price', () => {
  const results = filterDishes(DEMO_DISHES, { maxPriceYuan: 1000 })
  assert.ok(results.length < DEMO_DISHES.length)
  assert.ok(results.every(d => lowestKnownPrice(d) !== null))
})

test('unavailable variants do not count as the lowest price', () => {
  const cold = DEMO_DISHES.find(d => d.id === 'd-cold-noodle')
  assert.ok(cold)
  assert.equal(lowestKnownPrice(cold), null)
})

test('catalog search filters by text, category, area and opening status', async () => {
  const catalog = createDemoCatalog(0)
  const noodles = await catalog.searchDishes({ text: '面' })
  assert.ok(noodles.length > 0 && noodles.every(d => /面/.test(d.name + d.tags.join() + (d.category ?? '') + d.restaurantName)))
  const dumplings = await catalog.searchDishes({ category: '饺子' })
  assert.ok(dumplings.every(d => d.category === '饺子'))
  const open = await catalog.searchRestaurants({ openNow: true })
  assert.ok(open.every(r => r.openingStatus === 'open'))
  const south = await catalog.searchRestaurants({ area: '南区餐厅' })
  assert.ok(south.length > 0 && south.every(r => r.area === '南区餐厅'))
  const byDish = await catalog.searchRestaurants({ text: '云吞' })
  assert.deepEqual(byDish.map(r => r.id), ['r-cantonese'])
})

test('details return the restaurant menu and the dish with its restaurant', async () => {
  const catalog = createDemoCatalog(0)
  const detail = await catalog.getRestaurant('r-noodle')
  assert.ok(detail.menu.length > 0 && detail.menu.every(d => d.restaurantId === 'r-noodle'))
  const dish = await catalog.getDish('d-wonton')
  assert.equal(dish.restaurant?.id, 'r-cantonese')
  await assert.rejects(catalog.getDish('nope'), { name: 'NotFoundError' })
})
