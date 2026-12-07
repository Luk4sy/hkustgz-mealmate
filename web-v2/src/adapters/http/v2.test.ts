import assert from 'node:assert/strict'
import { test } from 'node:test'
import type { RunEvent } from '../../contracts/agent.ts'
import { createHttpAdapter } from './index.ts'

const paths = {
  conversations: '/api/v2/conversations',
  detail: '/api/v2/conversations/conversation-a',
  messages: '/api/v2/conversations/conversation-a/messages',
  start: '/api/v2/conversations/conversation-a/runs',
  locate: '/api/v2/conversations/conversation-a/requests/client-a',
  run: '/api/v2/runs/run-a',
  events: '/api/v2/runs/run-a/events',
  cancel: '/api/v2/runs/run-a/cancel',
}
const summary = { id: 'conversation-a', title: '15 元以内的晚餐', latest_run_id: 'run-a', latest_run_status: 'completed' }
const item = {
  type: 'dish', restaurant_id: 'r1', restaurant_name: '校园餐厅', food_id: 'f1', variant_id: 'v1',
  name: '校园鸡肉饭', variant_label: '标准', price_fen: 1250, price_basis: 'listed',
}
const result = {
  schema_version: 1, catalog_sha256: 'a'.repeat(64), kind: 'recommend', text: '找到了 1 个选项。',
  items: [item], alternatives: [{ ...item, food_id: 'f2', variant_id: 'v2', price_fen: null, price_basis: null, unmet: ['price_unknown'] }],
}
const expectedBlocks = [
  {
    type: 'dishes', batch: 1, items: [
      {
        dish: { id: 'f1', name: '校园鸡肉饭', restaurantId: 'r1', restaurantName: '校园餐厅', area: null, category: null, imageUrl: null, tags: [], demo: false },
        variant: { id: 'v1', name: '标准', priceYuan: 12.5 },
        reason: null, matches: [],
      },
    ],
  },
  { type: 'dishes', batch: 1, alternative: true, items: [
    {
      dish: { id: 'f2', name: '校园鸡肉饭', restaurantId: 'r1', restaurantName: '校园餐厅', area: null, category: null, imageUrl: null, tags: [], demo: false },
      variant: { id: 'v2', name: '标准', priceYuan: null },
      reason: null, matches: [{ label: 'price_unknown', status: 'unmet' }],
    },
  ] },
]
const sendInput = { conversationId: summary.id, clientMessageId: 'client-a', text: summary.title, context: [] }
const history = { messages: [
  { run_id: 'run-a', id: 'run-a-1', role: 'user', text: summary.title, input_seq: 1, delivery_state: 'response_received' },
  { run_id: 'run-a', id: 'message-a', role: 'assistant', text: result.text, recommendation_result: result },
] }
const snapshot = {
  run_id: 'run-a', conversation_id: summary.id, status: 'completed', text: result.text,
  message_id: 'message-a', recommendation_result: result,
}
type Responder = (init: RequestInit | undefined) => Response
const adapterFor = (answers: Record<string, Response | Responder>) => createHttpAdapter({
  fetchImpl: async (url, init) => {
    const answer = answers[String(url)]
    assert.ok(answer, `unexpected ${init?.method} ${String(url)}`)
    assert.equal(new Headers(init?.headers).has('Authorization'), false)
    return typeof answer === 'function' ? answer(init) : answer
  },
})

function sse(frames: [number, string, Record<string, unknown>][]): Response {
  return new Response(frames.map(([seq, event, data]) => `id: ${seq}\nevent: ${event}\ndata: ${JSON.stringify({ run_id: 'run-a', conversation_id: summary.id, seq, ...data })}\n\n`).join(''), {
    headers: { 'content-type': 'text/event-stream' },
  })
}
const streams = {
  accepted: [1, 'accepted', { input_seq: 1, delivery_state: 'accepted' }] as [number, string, Record<string, unknown>],
  result: [2, 'result', { ...result, message_id: 'message-a' }] as [number, string, Record<string, unknown>],
  done: [3, 'done', { status: 'completed' }] as [number, string, Record<string, unknown>],
}

test('lists and creates real conversations without fabricating server dates', async () => {
  const adapter = adapterFor({
    [paths.conversations]: init => init?.method === 'POST' ? Response.json({ id: summary.id }, { status: 201 }) : Response.json({ conversations: [summary] }),
  })
  assert.deepEqual(await adapter.agent.listConversations(), [
    { id: summary.id, title: summary.title, createdAt: null, updatedAt: null, preview: null, demo: false },
  ])
  assert.equal((await adapter.agent.createConversation()).id, summary.id)
})

test('normalizes and deduplicates SSE cards identically to stored history cards', async () => {
  const adapter = adapterFor({
    [paths.start]: init => {
      assert.equal(init?.method, 'POST')
      assert.deepEqual(JSON.parse(String(init?.body)), { client_message_id: 'client-a', text: summary.title })
      return Response.json({ run_id: 'run-a', status: 'running', events_url: paths.events }, { status: 202 })
    },
    [paths.events]: sse([streams.accepted, streams.result, streams.result, streams.done]),
    [paths.detail]: Response.json(summary),
    [paths.messages]: Response.json(history),
  })
  const events: RunEvent[] = []
  await adapter.agent.sendMessage(sendInput, event => events.push(event))
  const liveResult = events.find(e => e.type === 'run.result')
  assert.ok(liveResult)
  assert.equal(events.filter(e => e.type === 'run.result').length, 1)
  assert.deepEqual(liveResult.blocks, expectedBlocks)
  assert.equal(liveResult.messageId, 'message-a')
  assert.equal(events.at(-1)?.type, 'run.completed')

  const conversation = await adapter.agent.getConversation(summary.id)
  const assistant = conversation.messages.at(-1)
  assert.equal(assistant?.role, 'assistant')
  assert.deepEqual(assistant.blocks, expectedBlocks)
  assert.equal(assistant.id, liveResult.messageId)
  assert.equal(assistant.text, liveResult.text)
})

test('recovers an uncertain admission by client ID and settles from its persisted snapshot', async () => {
  const adapter = adapterFor({
    [paths.start]: () => { throw new TypeError('connection lost') },
    [paths.locate]: Response.json(snapshot),
  })
  const events: RunEvent[] = []
  await adapter.agent.sendMessage(sendInput, event => events.push(event))
  assert.ok(events.some(e => e.type === 'run.result' && e.blocks.length === 2))
  assert.equal(events.at(-1)?.type, 'run.completed')
})

test('replays a dropped stream with the last processed cursor and ignores a replayed result', async () => {
  const adapter = adapterFor({
    [paths.start]: Response.json({ run_id: 'run-a', status: 'running', events_url: paths.events }, { status: 202 }),
    [paths.events]: init => {
      const cursor = new Headers(init?.headers).get('Last-Event-ID')
      return cursor === '2'
        ? sse([streams.result, streams.done])
        : sse([streams.accepted, streams.result])
    },
    [paths.run]: Response.json({ run_id: 'run-a', conversation_id: summary.id, status: 'running' }),
  })
  const events: RunEvent[] = []
  await adapter.agent.sendMessage(sendInput, event => events.push(event))
  assert.equal(events.filter(e => e.type === 'run.result').length, 1)
  assert.equal(events.at(-1)?.type, 'run.completed')
})

test('reads terminal cards after history and summary raced with settlement', async () => {
  const adapter = adapterFor({
    [paths.detail]: Response.json(summary),
    [paths.messages]: Response.json({ messages: history.messages.slice(0, 1) }),
    [paths.run]: Response.json(snapshot),
  })
  const conversation = await adapter.agent.getConversation(summary.id)
  const last = conversation.messages.at(-1)
  assert.equal(last?.role, 'assistant')
  assert.deepEqual(last.blocks, expectedBlocks)
})

test('cancels explicitly through the run endpoint', async () => {
  const adapter = adapterFor({
    [paths.cancel]: init => {
      assert.equal(init?.method, 'POST')
      assert.deepEqual(JSON.parse(String(init?.body)), {})
      return Response.json({ run_id: 'run-a', conversation_id: summary.id, status: 'cancelled' })
    },
  })
  await adapter.agent.cancelRun(summary.id, 'run-a')
})

test('reload keeps an unconfirmed submission and checks its original ID without sending again', async () => {
  const entries = new Map<string, string>()
  const storage = {
    getItem: (key: string) => entries.get(key) ?? null,
    setItem: (key: string, value: string) => { entries.set(key, value) },
    removeItem: (key: string) => { entries.delete(key) },
  }
  let postCount = 0
  const fetchImpl: typeof fetch = async (url, init) => {
    switch (String(url)) {
      case paths.start:
        postCount++
        assert.deepEqual(JSON.parse(String(init?.body)), { client_message_id: 'client-a', text: summary.title })
        throw new TypeError('connection lost')
      case paths.locate: return Response.json({ code: 'not_found' }, { status: 404 })
      case paths.detail: return Response.json({ ...summary, latest_run_id: null, latest_run_status: null })
      case paths.messages: return Response.json({ messages: [] })
    }
    throw new Error('Unexpected request: ' + String(url))
  }
  const beforeReload = createHttpAdapter({ fetchImpl, storage })
  await assert.rejects(beforeReload.agent.sendMessage(sendInput, () => {}))
  const afterReload = createHttpAdapter({ fetchImpl, storage })
  const recovered = await afterReload.agent.getConversation(summary.id)
  assert.equal(postCount, 1)
  assert.equal(recovered.messages[0]?.role, 'user')
  assert.equal(recovered.messages[0].clientMessageId, 'client-a')
  assert.equal(recovered.messages[0].text, summary.title)
  assert.equal(recovered.messages[1]?.role, 'assistant')
  assert.equal(recovered.messages[1].run.status, 'interrupted')
})
