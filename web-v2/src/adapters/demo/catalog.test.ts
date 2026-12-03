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

test('catalog search filters by text, category, campus and opening status', async () => {
  const catalog = createDemoCatalog(0)
  const noodles = await catalog.searchDishes({ text: '面' }, null)
  assert.ok(noodles.items.length > 0 && noodles.items.every(d => /面/.test(d.name + d.tags.join())))
  const dumplings = await catalog.searchDishes({ category: '饺子' }, null)
  assert.ok(dumplings.items.every(d => d.category === '饺子'))
  const open = await catalog.searchRestaurants({ openOnly: true }, null)
  assert.ok(open.items.every(r => r.openingStatus === 'open'))
  const unmarked = await catalog.searchRestaurants({ campus: 'unknown' }, null)
  assert.deepEqual(unmarked.items.map(r => r.id), ['r-bbq'])
  const serving = await catalog.searchRestaurants({ category: '饮品' }, null)
  assert.deepEqual(serving.items.map(r => r.id).sort(), ['r-cantonese', 'r-light'])
})

test('demo search pages with an opaque cursor and rejects a bad one', async () => {
  const catalog = createDemoCatalog(0)
  const first = await catalog.searchDishes({}, null)
  assert.equal(first.items.length, 20)
  assert.equal(first.total, DEMO_DISHES.length)
  assert.ok(first.nextCursor)
  const second = await catalog.searchDishes({}, first.nextCursor)
  assert.equal(second.nextCursor, null)
  assert.equal(first.items.length + second.items.length, DEMO_DISHES.length)
  await assert.rejects(catalog.searchDishes({}, 'garbage'), { name: 'InvalidCursorError' })
})

test('details return the restaurant menu and the dish with its restaurant', async () => {
  const catalog = createDemoCatalog(0)
  const restaurant = await catalog.getRestaurant('r-noodle', null)
  assert.equal(restaurant.id, 'r-noodle')
  const menu = await catalog.getMenu('r-noodle', null)
  assert.ok(menu.items.length > 0 && menu.items.every(d => d.restaurantId === 'r-noodle'))
  assert.equal(menu.total, restaurant.dishCount)
  await assert.rejects(catalog.getRestaurant('nope', null), { name: 'NotFoundError' })
  await assert.rejects(catalog.getMenu('nope', null), { name: 'NotFoundError' })
  const dish = await catalog.getDish('d-wonton')
  assert.equal(dish.restaurant?.id, 'r-cantonese')
  await assert.rejects(catalog.getDish('nope'), { name: 'NotFoundError' })
})
