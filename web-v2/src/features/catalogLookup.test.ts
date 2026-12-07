import test from 'node:test'
import assert from 'node:assert/strict'
import type { CatalogAdapter } from '../adapters/types.ts'
import type { Restaurant } from '../contracts/domain.ts'
import { catalogRestaurant } from './catalogLookup.ts'

const restaurant = (id: string): Restaurant => ({
  id, name: id, area: null, address: null, categories: [], openingStatus: 'unknown', hours: null, demo: false,
  description: null, dishCount: 0, priceRange: null,
})

function fakeCatalog(fail: () => boolean) {
  const calls: Array<{ id: string; at: string | null }> = []
  const catalog = {
    getRestaurant: async (id: string, at: string | null) => {
      calls.push({ id, at })
      if (fail()) throw new Error('offline')
      return restaurant(id)
    },
  } as unknown as CatalogAdapter
  return { catalog, calls }
}

test('cards of the same restaurant share one request without a reference time', async () => {
  const { catalog, calls } = fakeCatalog(() => false)
  const [a, b] = await Promise.all([catalogRestaurant(catalog, 'REST_GT_001'), catalogRestaurant(catalog, 'REST_GT_001')])
  await catalogRestaurant(catalog, 'REST_SX_001')
  assert.equal(a, b)
  assert.deepEqual(calls, [{ id: 'REST_GT_001', at: null }, { id: 'REST_SX_001', at: null }])
})

test('a failed lookup is retried by the next card', async () => {
  let failing = true
  const { catalog, calls } = fakeCatalog(() => failing)
  await assert.rejects(catalogRestaurant(catalog, 'REST_GT_001'))
  failing = false
  assert.equal((await catalogRestaurant(catalog, 'REST_GT_001')).id, 'REST_GT_001')
  assert.equal(calls.length, 2)
})

test('lookups are kept per adapter', async () => {
  const first = fakeCatalog(() => false)
  const second = fakeCatalog(() => false)
  await catalogRestaurant(first.catalog, 'REST_GT_001')
  await catalogRestaurant(second.catalog, 'REST_GT_001')
  assert.equal(first.calls.length + second.calls.length, 2)
})
