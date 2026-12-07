import test from 'node:test'
import assert from 'node:assert/strict'
import { parseMessagePage } from '../services/contracts.ts'
import { HttpClient } from '../services/http.ts'
import { submitChatMessage } from '../services/chat.ts'
import type { Message } from '../types/api.ts'
import { findRetrySource } from './history.ts'
import { loadHistory, loadNewer } from './historyLoader.ts'
import { createClientMessageId } from './ids.ts'

// Integration of F-01 (complete history via the oldest-first cursor), F-04
// (per-item parsing) and S-T15 (history card_ref + failed-turn retry).
// Raw items mirror conversation.History: card_ref only on user messages that
// had one, `omitempty` otherwise; food_id / variant_id omitted when empty.

type Raw = Record<string, unknown>
const at = '2026-11-26T12:00:00+08:00'
const retryable = { code: 'agent_unavailable', message: '暂时无法回答，请稍后再试', retryable: true }

function turn(n: number, options: { ref?: Raw; text?: string; failed?: boolean; extra?: Raw } = {}): Raw[] {
  const ids = { request_id: `req-${n}`, client_message_id: `cm-${n}` }
  const userItem: Raw = { message_id: `u${n}`, role: 'user', created_at: at, status: 'completed', text: options.text ?? `问题 ${n}`, ...ids, result: null, error: null, ...options.extra }
  if (options.ref) userItem.card_ref = options.ref
  const reply: Raw = options.failed
    ? { message_id: `a${n}`, role: 'assistant', created_at: at, status: 'failed', text: '', ...ids, result: null, error: retryable }
    : { message_id: `a${n}`, role: 'assistant', created_at: at, status: 'completed', text: `回答 ${n}`, ...ids, error: null,
      result: { kind: 'answer', text: `回答 ${n}`, cards: [], alternatives: [], partial: false, warnings: [], sources: [] } }
  return [userItem, reply]
}

/** Oldest-first pages, `seq > cursor`, limit+1 probe, raw JSON through the real parser. */
function server(items: Raw[]) {
  const calls: Array<string | null> = []
  return {
    items,
    calls,
    fetch: async (cursor: string | null, limit: number) => {
      calls.push(cursor)
      const start = cursor === null ? 0 : items.findIndex((m) => m.message_id === cursor) + 1
      const rows = items.slice(start, start + limit + 1)
      const page = rows.slice(0, limit)
      return parseMessagePage({ items: page, next_cursor: rows.length > limit ? page.at(-1)?.message_id : null })
    },
  }
}

function byId(items: Message[], id: string): Message {
  const found = items.find((m) => m.message_id === id)
  assert.ok(found, id)
  return found
}

/** Posts the retry exactly as ChatPage does and returns the request body. */
async function postRetry(source: Message): Promise<Raw> {
  let body: Raw | null = null
  const http = new HttpClient({
    fetchImpl: async (_input, init) => {
      body = JSON.parse(String(init?.body)) as Raw
      return Response.json({ client_message_id: body.client_message_id, request_id: 'req-new', user_message_id: 'un', assistant_message_id: 'an', status: 'pending', result: null, error: null })
    },
  })
  await submitChatMessage({ http, token: 't', conversationId: 'c', clientMessageId: createClientMessageId(), text: source.text, cardRef: source.card_ref })
  assert.ok(body)
  return body
}

const firstStore = { message_id: 'a10', restaurant_id: 'store-1', food_id: 'beef-noodle-1', variant_id: 'small-1' }
const secondStore = { message_id: 'a10', restaurant_id: 'store-2', food_id: 'beef-noodle-2', variant_id: 'small-2' }

test('a long history split at the failed turn still retries with the original reference', async () => {
  // One unreadable envelope (kept as an F-04 placeholder) + 49 turns puts the
  // referenced question at #100 (end of page 1) and its failed reply at #101.
  const items: Raw[] = [{ message_id: 'x0', role: 'system', created_at: at, status: 'completed', text: '' }]
  for (let n = 1; n <= 49; n += 1) items.push(...turn(n, n === 49 ? { ref: secondStore, text: '这个多少钱？' } : {}))
  items.push(turn(50, { ref: firstStore, text: '这个多少钱？', failed: true })[0])
  items.push(...[turn(50, { failed: true })[1]])
  for (let n = 51; n <= 130; n += 1) items.push(...turn(n))
  const s = server(items)
  const loaded = await loadHistory(s.fetch)
  assert.deepEqual(s.calls, [null, 'u50', 'u100']) // u50 ends page 1, a50 starts page 2
  assert.equal(loaded.items.length, 261)
  assert.equal(byId(loaded.items, 'x0').unreadable, true)
  assert.equal(byId(loaded.items, 'u50').unreadable, undefined)

  const source = findRetrySource(loaded.items, byId(loaded.items, 'a50'))
  assert.equal(source?.message_id, 'u50') // not the nearby question about the other store
  const body = await postRetry(source!)
  assert.notEqual(body.client_message_id, 'cm-50')
  assert.equal(body.text, '这个多少钱？')
  assert.deepEqual(body.card_ref, firstStore)
})

test('a failed referenced turn arriving through the incremental refresh is retryable', async () => {
  const items: Raw[] = []
  for (let n = 1; n <= 60; n += 1) items.push(...turn(n))
  const s = server(items)
  const shown = (await loadHistory(s.fetch)).items
  items.push(...turn(61, { ref: firstStore, text: '还有大份吗？', failed: true }))
  const update = await loadNewer(s.fetch, shown)
  assert.equal(update.mode, 'append')
  const merged = update.apply(shown)
  const source = findRetrySource(merged, byId(merged, 'a61'))
  assert.deepEqual(source?.card_ref, firstStore)
  assert.deepEqual((await postRetry(source!)).card_ref, firstStore)
})

test('a legacy question without card_ref retries without inventing one', async () => {
  const s = server([...turn(1, { failed: true })])
  const { items } = await loadHistory(s.fetch)
  const source = findRetrySource(items, byId(items, 'a1'))
  assert.ok(source)
  assert.equal(Object.hasOwn(source, 'card_ref'), false)
  const body = await postRetry(source)
  assert.equal(Object.hasOwn(body, 'card_ref'), false)
})

test('a restaurant-only reference (no food or variant) is kept as sent', async () => {
  const ref = { message_id: 'a3', restaurant_id: 'store-1' }
  const s = server([...turn(1, { ref, failed: true })])
  const { items } = await loadHistory(s.fetch)
  assert.deepEqual((await postRetry(findRetrySource(items, byId(items, 'a1'))!)).card_ref, ref)
})

test('card_ref:null is off-contract: the message stays readable but cannot be retried', async () => {
  const s = server([...turn(1), ...turn(2, { extra: { card_ref: null }, failed: true }), ...turn(3)])
  const { items } = await loadHistory(s.fetch)
  assert.deepEqual(items.map((m) => m.message_id), ['u1', 'a1', 'u2', 'a2', 'u3', 'a3'])
  const question = byId(items, 'u2')
  assert.equal(question.unreadable, undefined)
  assert.equal(question.text, '问题 2')
  assert.equal(Object.hasOwn(question, 'card_ref'), false)
  assert.equal(findRetrySource(items, byId(items, 'a2')), undefined)
})

test('a malformed reference never degrades into a retry without it', async () => {
  const s = server([
    ...turn(1, { ref: { message_id: 'a0', restaurant_id: 'store-1', variant_id: 'v-without-food' }, failed: true }),
    ...turn(2),
  ])
  const { items } = await loadHistory(s.fetch)
  assert.equal(byId(items, 'u1').unreadable, true)
  assert.equal(byId(items, 'a2').unreadable, undefined)
  assert.equal(findRetrySource(items, byId(items, 'a1')), undefined)
})
