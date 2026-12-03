import test from 'node:test'
import assert from 'node:assert/strict'
import { href, parseRoute } from './routes.ts'
import type { Route } from './routes.ts'

test('routes parse from the hash', () => {
  assert.deepEqual(parseRoute(''), { name: 'home' })
  assert.deepEqual(parseRoute('#/'), { name: 'home' })
  assert.deepEqual(parseRoute('#/agent'), { name: 'agent', conversationId: null })
  assert.deepEqual(parseRoute('#/agent/conv_1'), { name: 'agent', conversationId: 'conv_1' })
  assert.deepEqual(parseRoute('#/explore?tab=dishes&q=%E9%9D%A2&category=%E9%A5%BA%E5%AD%90'), { name: 'explore', tab: 'dishes', q: '面', category: '饺子' })
  assert.deepEqual(parseRoute('#/restaurants/r-1'), { name: 'restaurant', id: 'r-1' })
  assert.deepEqual(parseRoute('#/dishes/d-1'), { name: 'dish', id: 'd-1' })
  assert.deepEqual(parseRoute('#/dishes/F_GT_014?variant=F_GT_014%3Abase'), { name: 'dish', id: 'F_GT_014', variantId: 'F_GT_014:base' })
  assert.deepEqual(parseRoute('#/profile'), { name: 'profile' })
  assert.deepEqual(parseRoute('#/restaurants'), { name: 'notFound' })
  assert.deepEqual(parseRoute('#/nope'), { name: 'notFound' })
  assert.deepEqual(parseRoute('#/agent/a/b'), { name: 'notFound' })
})

test('href and parseRoute round-trip', () => {
  const routes: Route[] = [
    { name: 'home' },
    { name: 'agent', conversationId: null },
    { name: 'agent', conversationId: 'c 1/2' },
    { name: 'explore', tab: 'restaurants', q: '', category: null },
    { name: 'explore', tab: 'dishes', q: '牛肉 面', category: '汤面' },
    { name: 'restaurant', id: 'r-noodle' },
    { name: 'dish', id: 'd-wonton' },
    { name: 'dish', id: 'F 1/2', variantId: 'F 1/2:base&x' },
    { name: 'profile' },
  ]
  for (const route of routes) assert.deepEqual(parseRoute(href(route)), route)
})
