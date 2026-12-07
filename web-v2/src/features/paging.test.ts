import test from 'node:test'
import assert from 'node:assert/strict'
import { appendPage, firstPage } from './paging.ts'

const id = (x: { id: string }) => x.id
const page = (ids: string[], next: string | null, snapshot = 'a') => ({ items: ids.map(i => ({ id: i })), nextCursor: next, total: 5, snapshot })

test('pages accumulate in order and keep the server total and cursor', () => {
  const one = firstPage(page(['1', '2'], 'c1'), id)
  const two = appendPage(one, page(['3', '4'], 'c2'), id)
  assert.notEqual(two, 'restart')
  if (two === 'restart') return
  assert.deepEqual(two.items.map(id), ['1', '2', '3', '4'])
  assert.equal(two.total, 5)
  assert.equal(two.nextCursor, 'c2')
})

test('an item repeated across pages is shown once', () => {
  const next = appendPage(firstPage(page(['1', '2'], 'c1'), id), page(['2', '3'], null), id)
  assert.ok(next !== 'restart')
  assert.deepEqual(next.items.map(id), ['1', '2', '3'])
  assert.equal(next.nextCursor, null)
})

test('a changed catalog snapshot asks for a restart from page one', () => {
  assert.equal(appendPage(firstPage(page(['1'], 'c1', 'a'), id), page(['2'], null, 'b'), id), 'restart')
})
