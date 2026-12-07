import test from 'node:test'
import assert from 'node:assert/strict'
import { ApiError, ProtocolError } from '../services/http.ts'
import type { Message, MessagePage } from '../types/api.ts'
import {
  HISTORY_PAGE_SIZE,
  HistoryTooLongError,
  loadHistory,
  loadNewer,
  refreshAnchor,
} from './historyLoader.ts'

/**
 * Mirrors conversation.History on the Go side: oldest first, `seq > cursor`,
 * limit+1 to detect another page, next_cursor = last item's message_id,
 * unknown cursor → 400 invalid_cursor.
 */
class FakeHistory {
  messages: Message[] = []
  calls: Array<{ cursor: string | null; limit: number }> = []

  addTurn(n: number, status: 'completed' | 'pending' | 'failed' = 'completed'): void {
    const base = { created_at: '2026-11-26T12:00:00+08:00', request_id: `req-${n}`, client_message_id: `cm-${n}`, error: null }
    this.messages.push({ ...base, message_id: `u${n}`, role: 'user', status: 'completed', text: `问题 ${n}`, result: null })
    this.messages.push({ ...base, message_id: `a${n}`, role: 'assistant', status, text: status === 'pending' ? '' : `回答 ${n}`, result: null })
  }

  complete(n: number): void {
    const index = this.messages.findIndex((m) => m.message_id === `a${n}`)
    this.messages[index] = { ...this.messages[index], status: 'completed', text: `回答 ${n}` }
  }

  fetch = async (cursor: string | null, limit: number): Promise<MessagePage> => {
    this.calls.push({ cursor, limit })
    let start = 0
    if (cursor !== null) {
      const index = this.messages.findIndex((m) => m.message_id === cursor)
      if (index === -1) throw new ApiError(400, 'invalid_cursor', '游标无效')
      start = index + 1
    }
    const rows = this.messages.slice(start, start + limit + 1)
    const items = rows.slice(0, limit)
    return { items, next_cursor: rows.length > limit ? items[items.length - 1].message_id : null, dropped: 0 }
  }
}

function ids(messages: Message[]): string[] {
  return messages.map((m) => m.message_id)
}

test('before the fix: the first page of this protocol is the OLDEST, not the latest', async () => {
  const server = new FakeHistory()
  for (let n = 1; n <= 30; n += 1) server.addTurn(n)
  const firstPage = await server.fetch(null, 50)
  assert.equal(firstPage.items[0].message_id, 'u1')
  assert.equal(firstPage.items.at(-1)?.message_id, 'a25')
  assert.notEqual(firstPage.next_cursor, null) // turns 26–30 are not on the page the old code showed
})

test('a long session (260 messages) loads completely, in server order, without duplicates', async () => {
  const server = new FakeHistory()
  for (let n = 1; n <= 130; n += 1) server.addTurn(n)
  const progress: number[] = []
  const loaded = await loadHistory(server.fetch, { onProgress: (count) => progress.push(count) })
  assert.deepEqual(ids(loaded.items), ids(server.messages))
  assert.equal(new Set(ids(loaded.items)).size, 260)
  assert.equal(loaded.items.at(-1)?.message_id, 'a130')
  assert.deepEqual(server.calls.map((c) => c.cursor), [null, 'a50', 'a100'])
  assert.ok(server.calls.every((c) => c.limit === HISTORY_PAGE_SIZE))
  assert.deepEqual(progress, [100, 200, 260])
})

test('an empty or short conversation needs a single request', async () => {
  const server = new FakeHistory()
  assert.deepEqual((await loadHistory(server.fetch)).items, [])
  server.addTurn(1)
  assert.deepEqual(ids((await loadHistory(server.fetch)).items), ['u1', 'a1'])
  assert.equal(server.calls.length, 2)
})

test('dropped items are summed across pages', async () => {
  let call = 0
  const loaded = await loadHistory(async () => {
    call += 1
    return call === 1
      ? { items: [], next_cursor: 'x', dropped: 2 }
      : { items: [], next_cursor: null, dropped: 1 }
  })
  assert.equal(loaded.dropped, 3)
})

test('a repeated cursor is a protocol error instead of an endless loop', async () => {
  const fetchPage = async (): Promise<MessagePage> => ({ items: [], next_cursor: 'same', dropped: 0 })
  await assert.rejects(loadHistory(fetchPage), ProtocolError)
})

test('a conversation beyond the safety cap fails loudly rather than showing a wrong slice', async () => {
  const server = new FakeHistory()
  for (let n = 1; n <= 150; n += 1) server.addTurn(n)
  await assert.rejects(loadHistory(server.fetch, { maxPages: 2 }), HistoryTooLongError)
})

test('refreshAnchor: last message when settled, the message before the first pending one otherwise', () => {
  const server = new FakeHistory()
  assert.equal(refreshAnchor([]), null)
  server.addTurn(1)
  server.addTurn(2)
  assert.equal(refreshAnchor(server.messages), 'a2')
  server.addTurn(3, 'pending')
  server.addTurn(4, 'pending')
  assert.equal(refreshAnchor(server.messages), 'u3')
  const onlyPending = new FakeHistory()
  onlyPending.addTurn(1, 'pending')
  assert.equal(refreshAnchor(onlyPending.messages), 'u1')
  assert.equal(refreshAnchor([onlyPending.messages[1]]), null)
})

test('after a terminal state only newer messages are read and merged in order', async () => {
  const server = new FakeHistory()
  for (let n = 1; n <= 120; n += 1) server.addTurn(n)
  const shown = (await loadHistory(server.fetch)).items
  server.addTurn(121)
  server.calls = []
  const update = await loadNewer(server.fetch, shown)
  assert.equal(update.mode, 'append')
  assert.deepEqual(server.calls.map((c) => c.cursor), ['a120'])
  assert.deepEqual(ids(update.items), ['u121', 'a121'])
  assert.deepEqual(ids(update.apply(shown)), ids(server.messages))
})

test('a pending reply in the shown history is re-read and replaced, not duplicated', async () => {
  const server = new FakeHistory()
  for (let n = 1; n <= 60; n += 1) server.addTurn(n)
  server.addTurn(61, 'pending')
  const shown = (await loadHistory(server.fetch)).items
  server.complete(61)
  server.addTurn(62)
  const update = await loadNewer(server.fetch, shown)
  const merged = update.apply(shown)
  assert.deepEqual(ids(merged), ids(server.messages))
  assert.equal(merged.find((m) => m.message_id === 'a61')?.status, 'completed')
  assert.equal(new Set(ids(merged)).size, merged.length)
})

test('an invalid anchor cursor falls back to a full reload that replaces the list', async () => {
  const server = new FakeHistory()
  server.addTurn(1)
  const stale: Message[] = [{ ...server.messages[0], message_id: 'gone' }]
  const update = await loadNewer(server.fetch, stale)
  assert.equal(update.mode, 'replace')
  assert.deepEqual(ids(update.apply(stale)), ['u1', 'a1'])
})

test('with nothing shown yet, refresh is a full load', async () => {
  const server = new FakeHistory()
  server.addTurn(1)
  const update = await loadNewer(server.fetch, [])
  assert.equal(update.mode, 'replace')
  assert.deepEqual(server.calls.map((c) => c.cursor), [null])
})

test('other errors from the incremental read are not swallowed', async () => {
  const fetchPage = async (cursor: string | null): Promise<MessagePage> => {
    if (cursor) throw new ApiError(503, 'unavailable', '服务不可用')
    return { items: [], next_cursor: null, dropped: 0 }
  }
  const server = new FakeHistory()
  server.addTurn(1)
  await assert.rejects(loadNewer(fetchPage, server.messages), (error: unknown) => error instanceof ApiError && error.status === 503)
})
