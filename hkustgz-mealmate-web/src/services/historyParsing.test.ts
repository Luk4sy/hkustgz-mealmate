import test from 'node:test'
import assert from 'node:assert/strict'
import { parseMessagePage, parseTurn } from './contracts.ts'
import { ProtocolError } from './http.ts'

// F-04: one message the client cannot read must not hide the rest of the
// conversation. Envelope order and message IDs stay exactly as the server sent.

function user(id: string, text: string): Record<string, unknown> {
  return {
    message_id: id, role: 'user', created_at: '2026-11-26T12:00:00+08:00', status: 'completed',
    text, request_id: `req-${id}`, client_message_id: `cm-${id}`, result: null, error: null,
  }
}

function assistant(id: string, result: unknown): Record<string, unknown> {
  return {
    message_id: id, role: 'assistant', created_at: '2026-11-26T12:00:01+08:00', status: 'completed',
    text: '原文正文', request_id: `req-${id}`, client_message_id: `cm-${id}`, result, error: null,
  }
}

const okResult = {
  kind: 'answer', text: '好的', cards: [], alternatives: [], partial: false, warnings: [], sources: [],
}

test('optional result fields sent as null are treated as absent', () => {
  const page = parseMessagePage({
    items: [user('u1', '你好'), assistant('a1', { ...okResult, choice: null, restaurant_cards: null })],
    next_cursor: null,
  })
  assert.deepEqual(page.items.map((m) => m.message_id), ['u1', 'a1'])
  const result = page.items[1].result
  assert.ok(result)
  assert.equal('choice' in result, false)
  assert.equal('restaurant_cards' in result, false)
  assert.equal(page.items[1].unreadable, undefined)
})

test('null lists become empty lists and null text stays readable', () => {
  const page = parseMessagePage({
    items: [assistant('a1', { ...okResult, text: null, cards: null, alternatives: null, warnings: null, sources: null })],
    next_cursor: null,
  })
  const result = page.items[0].result
  assert.ok(result)
  assert.equal(result.text, '')
  assert.deepEqual([result.cards, result.alternatives, result.warnings, result.sources], [[], [], [], []])
})

test('one malformed restaurant card or choice receipt does not drop the whole result', () => {
  const good = { restaurant_id: 'r1', restaurant_name: '一号档', opening_status: 'open', location: null, closes_at: null, categories: [], preview: [], sources: [] }
  const page = parseMessagePage({
    items: [assistant('a1', { ...okResult, restaurant_cards: [good, { restaurant_name: '缺编号' }], choice: { choice_id: 'c1' } })],
    next_cursor: null,
  })
  const result = page.items[0].result
  assert.ok(result)
  assert.deepEqual(result.restaurant_cards?.map((r) => r.restaurant_id), ['r1'])
  assert.equal(result.choice, undefined)
})

test('a message with an unreadable result keeps its place, ID and text', () => {
  const page = parseMessagePage({
    items: [user('u1', '晚饭12元'), assistant('a1', { kind: 7, cards: 'x' }), user('u2', '换一批')],
    next_cursor: 'u2',
  })
  assert.deepEqual(page.items.map((m) => m.message_id), ['u1', 'a1', 'u2'])
  assert.equal(page.items[1].result, null)
  assert.equal(page.items[1].unreadable, true)
  assert.equal(page.items[1].text, '原文正文')
  assert.equal(page.items[1].request_id, 'req-a1')
  assert.equal(page.next_cursor, 'u2')
  assert.equal(page.dropped, 0)
})

test('a message with a broken envelope but a usable ID becomes a placeholder', () => {
  const page = parseMessagePage({
    items: [user('u1', 'a'), { ...user('x1', 'b'), role: 'system', status: 'weird', created_at: 3 }, user('u2', 'c')],
    next_cursor: null,
  })
  assert.deepEqual(page.items.map((m) => m.message_id), ['u1', 'x1', 'u2'])
  const placeholder = page.items[1]
  assert.equal(placeholder.unreadable, true)
  assert.equal(placeholder.result, null)
  assert.equal(placeholder.error, null)
})

test('items without a message ID are dropped and counted; neighbours survive', () => {
  const page = parseMessagePage({
    items: [user('u1', 'a'), { role: 'user', text: '没有编号' }, 'garbage', user('u2', 'b')],
    next_cursor: null,
  })
  assert.deepEqual(page.items.map((m) => m.message_id), ['u1', 'u2'])
  assert.equal(page.dropped, 2)
})

test('a page whose envelope is not a list still fails as a protocol error', () => {
  assert.throws(() => parseMessagePage({ items: null, next_cursor: null }), ProtocolError)
  assert.throws(() => parseMessagePage({ items: [], next_cursor: 5 }), ProtocolError)
})

test('request lookup stays strict about a malformed completed result', () => {
  assert.throws(() => parseTurn({
    client_message_id: 'cm', request_id: 'r', user_message_id: 'u', assistant_message_id: 'a',
    status: 'completed', result: { kind: 7 }, error: null,
  }), ProtocolError)
})
