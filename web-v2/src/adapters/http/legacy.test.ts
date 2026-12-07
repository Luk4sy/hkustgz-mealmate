import test from 'node:test'
import assert from 'node:assert/strict'
import { mapFoodDetail, mapLegacyEvent, mapLegacyResult } from './legacy.ts'
import { createHttpAdapter } from './index.ts'

const card = {
  card_id: 'k1', food_id: 'f1', variant_id: 'v1', restaurant_id: 'r1', food_name: '牛肉面', variant_name: '大份',
  price_yuan: 18, currency: 'CNY', restaurant_name: '面馆', location: '一楼', image_url: null, reason: '热乎',
  annotations: ['推断 · 微辣'], source_ids: [],
}

test('V1 cards map to dish recommendations without inventing facts', () => {
  const blocks = mapLegacyResult({
    kind: 'recommendation', text: 'x', cards: [card, { broken: true }], alternatives: [], partial: false, warnings: ['部分价格未知'], sources: [],
  }, 1)
  assert.equal(blocks.length, 2)
  const dishes = blocks[0]
  assert.ok(dishes.type === 'dishes')
  assert.equal(dishes.items.length, 1)
  const item = dishes.items[0]
  assert.equal(item.variant?.priceYuan, 18)
  assert.equal(item.dish.demo, false)
  assert.deepEqual(item.matches, [{ label: '推断 · 微辣', status: 'unknown' }])
  assert.deepEqual(blocks[1], { type: 'notice', tone: 'warning', text: '部分价格未知' })
})

test('V1 SSE events map onto the V2 run events', () => {
  assert.deepEqual(mapLegacyEvent('accepted', { request_id: 'q', user_message_id: 'u', assistant_message_id: 'a' }, 0), [
    { type: 'run.accepted', runId: 'q', userMessageId: 'u', assistantMessageId: 'a' },
  ])
  assert.deepEqual(mapLegacyEvent('text_delta', { text: '你' }, 0), [{ type: 'text.delta', text: '你' }])
  assert.deepEqual(mapLegacyEvent('done', { status: 'completed' }, 0), [{ type: 'run.completed' }])
  assert.deepEqual(mapLegacyEvent('done', { status: 'failed' }, 0), [])
  assert.deepEqual(mapLegacyEvent('error', { code: 'x', message: 'm', retryable: true }, 0), [
    { type: 'run.failed', error: { code: 'x', message: 'm', retryable: true } },
  ])
})

test('V1 food detail keeps null prices and inactive variants', () => {
  const dish = mapFoodDetail({
    food_id: 'f', food_name: 'n', restaurant_id: 'r', restaurant_name: null, location: null, category: null, image_url: null,
    currency: 'CNY', active: true, restaurant_active: true, review_hold: false, tags: [], sources: [],
    variants: [{ variant_id: 'v', name: null, price_yuan: null, active: false }],
  })
  assert.deepEqual(dish.variants, [{ id: 'v', name: null, priceYuan: null, available: false }])
})

test('the live HTTP adapter rejects operations that have no Backend V2 endpoint', async () => {
  const adapter = createHttpAdapter()
  await assert.rejects(adapter.profile.getAccount(), { name: 'NotConnectedError' })
})
