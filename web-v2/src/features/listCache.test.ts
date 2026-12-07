import test from 'node:test'
import assert from 'node:assert/strict'
import { createListCache } from './listCache.ts'

test('list cache expires entries and keeps only the newest ones', () => {
  let clock = 0
  const cache = createListCache<string>({ ttlMs: 100, max: 2, now: () => clock })
  cache.set('a', 'A')
  assert.equal(cache.get('a'), 'A')
  clock = 101
  assert.equal(cache.get('a'), null, 'expired')

  cache.set('a', 'A')
  cache.set('b', 'B')
  cache.set('a', 'A2') // refreshes a
  cache.set('c', 'C') // evicts b, the oldest
  assert.equal(cache.get('b'), null)
  assert.equal(cache.get('a'), 'A2')
  assert.equal(cache.get('c'), 'C')
})
