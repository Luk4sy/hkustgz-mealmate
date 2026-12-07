import test from 'node:test'
import assert from 'node:assert/strict'
import {
  parseMessage,
  parseChatResult,
  parseProfile,
  parseTurn,
} from './contracts.ts'
import { ProtocolError } from './http.ts'

test('parseProfile accepts the untouched profile shape', () => {
  assert.deepEqual(parseProfile({
    preferences_text: null,
    restrictions_text: null,
    profile_complete: false,
    updated_at: null,
  }), {
    preferences_text: null,
    restrictions_text: null,
    profile_complete: false,
    updated_at: null,
  })
})

test('parseMessage rejects an unknown role', () => {
  assert.throws(() => parseMessage({
    message_id: 'm1',
    role: 'system',
    created_at: '2026-01-01T00:00:00Z',
    status: 'completed',
    text: 'hi',
    request_id: null,
    client_message_id: null,
    result: null,
    error: null,
  }), ProtocolError)
})

test('parseTurn parses nested result and error shapes', () => {
  const turn = parseTurn({
    client_message_id: 'cm_1',
    request_id: 'req-1',
    user_message_id: 'm1',
    assistant_message_id: 'm2',
    status: 'completed',
    result: {
      kind: 'answer',
      text: '测试回复：你的消息已保存。',
      cards: [],
      alternatives: [],
      partial: false,
      warnings: [],
      sources: [],
    },
    error: null,
  })
  assert.equal(turn.status, 'completed')
  assert.equal(turn.result?.kind, 'answer')
})

test('parseTurn rejects a completed turn with a malformed result', () => {
  assert.throws(() => parseTurn({
    client_message_id: 'cm_1',
    request_id: 'req-1',
    user_message_id: 'm1',
    assistant_message_id: 'm2',
    status: 'completed',
    result: { kind: 'answer' },
    error: null,
  }), ProtocolError)
})

test('parseCards keeps server order and null unknowns, and drops cards without IDs', async () => {
  const { parseCards } = await import('./contracts.ts')
  const cards = parseCards([
    { card_id: 'B:base', food_id: 'B', variant_id: 'B:base', food_name: '乙', price_yuan: null, location: null, image_url: null, source_ids: ['s1'] },
    { card_id: 'x', food_name: '缺编号' },
    { card_id: 'A:base', food_id: 'A', variant_id: 'A:base', food_name: '甲', price_yuan: 0, annotations: ['推断：微辣'] },
  ])
  assert.deepEqual(cards.map((card) => card.food_id), ['B', 'A'])
  assert.equal(cards[0].price_yuan, null)
  assert.equal(cards[0].location, null)
  assert.deepEqual(cards[0].source_ids, ['s1'])
  assert.equal(cards[1].price_yuan, 0)
  assert.deepEqual(cards[1].annotations, ['推断：微辣'])
})

test('parseFoodDetail reads inactive dishes and variant names', async () => {
  const { parseFoodDetail } = await import('./contracts.ts')
  const detail = parseFoodDetail({
    food_id: 'F', food_name: '菜', restaurant_id: 'R', restaurant_name: '店', location: null,
    category: null, image_url: '商品图在小程序中可见，未导出', currency: 'CNY',
    active: false, restaurant_active: true, review_hold: false,
    variants: [{ variant_id: 'F:base', name: null, price_yuan: 13, active: true }],
    tags: ['米饭'], sources: [{ source_id: 's', type: 'workbook', name: '工作簿', evidence_ref: 'r', collected_at: null, scope: 'food' }],
  })
  assert.equal(detail.active, false)
  assert.equal(detail.variants[0].price_yuan, 13)
  assert.equal(detail.sources[0].url, null)
  assert.throws(() => parseFoodDetail({ food_id: 'F' }))
})

test('parseFoodFeedback rejects unknown values', async () => {
  const { parseFoodFeedback } = await import('./contracts.ts')
  assert.equal(parseFoodFeedback({ food_id: 'F', value: null, updated_at: null }).value, null)
  assert.throws(() => parseFoodFeedback({ food_id: 'F', value: 'love', updated_at: null }))
})

test('foodSearchPath encodes keyword, budget and timezone offset', async () => {
  const { foodSearchPath } = await import('./api.ts')
  const path = foodSearchPath({ budgetYuan: '12', q: ' 饭', at: '2026-11-23T18:00:00+08:00' })
  const params = new URL(path, 'http://x').searchParams
  assert.equal(params.get('budget_yuan'), '12')
  assert.equal(params.get('q'), ' 饭')
  assert.equal(params.get('at'), '2026-11-23T18:00:00+08:00')
  assert.equal(new URL(foodSearchPath({ budgetYuan: '5' }), 'http://x').searchParams.has('q'), false)
})

test('chat preserves restaurant previews and a committed choice receipt', () => {
  const choice = { choice_id: 'c', client_choice_id: 'chat-1', food_id: 'f', variant_id: 'v', created_at: 'today' }
  const restaurant = { restaurant_id: 'r', restaurant_name: '面馆', opening_status: 'closed', location: null, closes_at: null, categories: ['面'], preview: [], sources: [] }
  const result = parseChatResult({kind:'answer',text:'已选择',partial:false,cards:[],alternatives:[],warnings:[],sources:[],restaurant_cards:[restaurant],choice})
  assert.deepEqual(result.choice, choice)
  assert.deepEqual(result.restaurant_cards, [restaurant])
})

test('history reads the original reference and rejects a malformed reference', () => {
  const item = {
    message_id: 'user-1', role: 'user', created_at: '2026-11-26T12:00:00Z',
    status: 'completed', text: '这个多少钱？', request_id: 'req-1',
    client_message_id: 'old-1', result: null, error: null,
  }
  const ref = { message_id: 'old-assistant', restaurant_id: 'old-store', food_id: 'food-1', variant_id: 'small' }
  assert.deepEqual(parseMessage({ ...item, card_ref: ref }).card_ref, ref)
  assert.equal(Object.hasOwn(parseMessage(item), 'card_ref'), false)
  assert.throws(() => parseMessage({ ...item, card_ref: { ...ref, food_id: undefined } }), ProtocolError)
  assert.throws(() => parseMessage({ ...item, card_ref: { ...ref, restaurant_id: ' ' } }), ProtocolError)
  // Go omits the field (omitempty). null is off-contract: keep the message
  // readable, record that its reference is unknown, and never invent one.
  const offContract = parseMessage({ ...item, card_ref: null })
  assert.equal(Object.hasOwn(offContract, 'card_ref'), false)
  assert.equal(offContract.card_ref_unknown, true)
  assert.equal(parseMessage(item).card_ref_unknown, undefined)
  assert.equal(parseMessage({ ...item, role: 'assistant', card_ref: null }).card_ref_unknown, undefined)
})
