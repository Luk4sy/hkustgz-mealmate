import test from 'node:test'
import assert from 'node:assert/strict'
import { HttpClient, UnauthorizedError } from './http.ts'
import { submitChatMessage } from './chat.ts'
import type { Turn } from '../types/api.ts'

const encoder = new TextEncoder()

function streamedResponse(text: string, options: { failAfter?: boolean; byteSize?: number } = {}): Response {
  const bytes = encoder.encode(text)
  const size = options.byteSize ?? bytes.length
  let offset = 0
  const body = new ReadableStream<Uint8Array>({
    pull(controller) {
      if (offset < bytes.length) {
        controller.enqueue(bytes.slice(offset, offset + size))
        offset += size
        return
      }
      if (options.failAfter) controller.error(new Error('socket hang up'))
      else controller.close()
    },
  })
  return new Response(body, {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream; charset=utf-8' },
  })
}

function sseText(events: Array<{ event: string; data: unknown }>): string {
  return events.map((event) => `event: ${event.event}\ndata: ${JSON.stringify(event.data)}\n\n`).join('')
}

function httpWith(response: Response | (() => Promise<Response>)): HttpClient {
  const fetchImpl = (async () => (typeof response === 'function' ? response() : response)) as typeof fetch
  return new HttpClient({ fetchImpl })
}

const accepted = {
  request_id: 'req-1',
  user_message_id: 'm1',
  assistant_message_id: 'm2',
}

const result = {
  kind: 'answer',
  text: '测试回复：你的消息已保存。',
  cards: [],
  alternatives: [],
  partial: false,
  warnings: [],
  sources: [],
}

const turn: Turn = {
  client_message_id: 'cm_1',
  request_id: 'req-1',
  user_message_id: 'm1',
  assistant_message_id: 'm2',
  status: 'completed',
  result,
  error: null,
}

test('submitChatMessage parses SSE in order and only reports the result once', async () => {
  const text = sseText([
    { event: 'accepted', data: accepted },
    { event: 'progress', data: { text: '正在查找' } },
    { event: 'progress', data: { text: '核对忌口' } },
    { event: 'text_delta', data: { text: '第一段：' } },
    { event: 'text_delta', data: { text: '推荐\n第二段' } },
    { event: 'result', data: result },
    { event: 'result', data: result },
    { event: 'done', data: { status: 'completed' } },
  ])
  const calls: string[] = []
  let draft = ''
  const outcome = await submitChatMessage({
    http: httpWith(streamedResponse(text, { byteSize: 3 })),
    token: 'tok',
    conversationId: 'c1',
    clientMessageId: 'cm_1',
    text: '你好',
    handlers: {
      onAccepted: () => calls.push('accepted'),
      onProgress: (value) => calls.push(`progress:${value}`),
      onTextDelta: (value) => {
        draft += value
        calls.push(`delta:${value}`)
      },
      onResult: (value) => calls.push(`result:${value.text}`),
      onDone: () => calls.push('done'),
    },
  })
  assert.equal(outcome.transport, 'sse')
  if (outcome.transport !== 'sse') return
  assert.equal(outcome.accepted?.request_id, 'req-1')
  assert.equal(outcome.result?.text, '测试回复：你的消息已保存。')
  assert.equal(outcome.doneStatus, 'completed')
  assert.equal(outcome.needsRecovery, false)
  assert.equal(draft, '第一段：推荐\n第二段')
  assert.deepEqual(calls, [
    'accepted',
    'progress:正在查找',
    'progress:核对忌口',
    'delta:第一段：',
    'delta:推荐\n第二段',
    'result:测试回复：你的消息已保存。',
    'done',
  ])
})

test('submitChatMessage treats JSON content type as an idempotent replay', async () => {
  const http = httpWith(new Response(JSON.stringify(turn), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  }))
  const outcome = await submitChatMessage({
    http,
    token: 'tok',
    conversationId: 'c1',
    clientMessageId: 'cm_1',
    text: '你好',
  })
  assert.equal(outcome.transport, 'json')
  if (outcome.transport !== 'json') return
  assert.equal(outcome.turn.status, 'completed')
  assert.equal(outcome.turn.client_message_id, 'cm_1')
})

test('a completed SSE stream without result requires recovery', async () => {
  const text = sseText([
    { event: 'accepted', data: accepted },
    { event: 'done', data: { status: 'completed' } },
  ])
  const outcome = await submitChatMessage({
    http: httpWith(streamedResponse(text)),
    token: 'tok',
    conversationId: 'c1',
    clientMessageId: 'cm_1',
    text: '你好',
  })
  assert.equal(outcome.transport, 'sse')
  if (outcome.transport !== 'sse') return
  assert.equal(outcome.result, null)
  assert.equal(outcome.needsRecovery, true)
  assert.match(outcome.protocolIssue ?? '', /缺少结果/)
})

test('a broken SSE connection after accepted is marked interrupted and recoverable', async () => {
  const text = sseText([{ event: 'accepted', data: accepted }])
  const outcome = await submitChatMessage({
    http: httpWith(streamedResponse(text, { failAfter: true })),
    token: 'tok',
    conversationId: 'c1',
    clientMessageId: 'cm_1',
    text: '你好',
  })
  assert.equal(outcome.transport, 'sse')
  if (outcome.transport !== 'sse') return
  assert.equal(outcome.interrupted, true)
  assert.equal(outcome.needsRecovery, true)
  assert.equal(outcome.accepted?.user_message_id, 'm1')
})

test('failed SSE keeps the structured error and does not need recovery', async () => {
  const text = sseText([
    { event: 'accepted', data: accepted },
    { event: 'error', data: { code: 'agent_error', message: '暂时不可用', retryable: true } },
    { event: 'done', data: { status: 'failed' } },
  ])
  const outcome = await submitChatMessage({
    http: httpWith(streamedResponse(text)),
    token: 'tok',
    conversationId: 'c1',
    clientMessageId: 'cm_1',
    text: '你好',
  })
  assert.equal(outcome.transport, 'sse')
  if (outcome.transport !== 'sse') return
  assert.equal(outcome.doneStatus, 'failed')
  assert.equal(outcome.error?.code, 'agent_error')
  assert.equal(outcome.needsRecovery, false)
})

test('submitChatMessage propagates 401 so the page can restore identity first', async () => {
  const http = httpWith(new Response(JSON.stringify({
    error: { code: 'unauthorized', message: '请重新登录' },
    request_id: 'req-1',
  }), {
    status: 401,
    headers: { 'Content-Type': 'application/json' },
  }))
  await assert.rejects(() => submitChatMessage({
    http,
    token: 'expired',
    conversationId: 'c1',
    clientMessageId: 'cm_1',
    text: '你好',
  }), (error: unknown) => error instanceof UnauthorizedError)
})

test('a contextual question sends the source message and serving together', async () => {
  const cardRef = {message_id:'old', restaurant_id:'r', food_id:'f', variant_id:'v'}
  const http = new HttpClient({fetchImpl: async (_url, init) => {
    assert.deepEqual(JSON.parse(String(init?.body)), {
      client_message_id:'cm_1', text:'这个现在多少钱？', card_ref:cardRef,
    })
    return Response.json(turn)
  }})
  const response = await submitChatMessage({http, token:'tok', conversationId:'c', clientMessageId:'cm_1', text:'这个现在多少钱？', cardRef})
  assert.equal(response.transport,'json')
})

test('history retry posts the original reference and text under a new client id', async () => {
  const { parseMessagePage } = await import('./contracts.ts')
  const { findRetrySource } = await import('../features/history.ts')
  const { createClientMessageId } = await import('../features/ids.ts')
  const common = { created_at: '2026-11-26T12:00:00Z', result: null }
  const oldRef = { message_id: 'old-card-message', restaurant_id: 'first-store', food_id: 'first-food', variant_id: 'first-small' }
  const { items } = parseMessagePage({
    items: [
      { ...common, message_id: 'old-user', role: 'user', status: 'completed', text: '这个多少钱？', request_id: 'r1', client_message_id: 'old-id', card_ref: oldRef, error: null },
      { ...common, message_id: 'nearby-user', role: 'user', status: 'completed', text: '新卡', request_id: 'r2', client_message_id: 'other-id', error: null },
      { ...common, message_id: 'old-assistant', role: 'assistant', status: 'failed', text: '', request_id: 'r1', client_message_id: 'old-id', error: { code: 'agent_unavailable', message: '稍后重试', retryable: true } },
    ],
    next_cursor: null,
  })
  const source = findRetrySource(items, items[2])
  assert.ok(source)
  const clientMessageId = createClientMessageId()
  assert.notEqual(clientMessageId, 'old-id')
  let sent = 0
  const http = new HttpClient({ fetchImpl: async (_input, init) => {
    sent++
    assert.deepEqual(JSON.parse(String(init?.body)), { client_message_id: clientMessageId, text: '这个多少钱？', card_ref: oldRef })
    return new Response(JSON.stringify({ ...turn, client_message_id: clientMessageId }), {
      headers: { 'Content-Type': 'application/json' },
    })
  } })
  await submitChatMessage({ http, token: 'tok', conversationId: 'c1', clientMessageId, text: source.text, cardRef: source.card_ref })
  assert.equal(sent, 1)
})
