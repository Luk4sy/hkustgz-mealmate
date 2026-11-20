import test from 'node:test'
import assert from 'node:assert/strict'
import { hasLiveTurn, mergeMessages } from './history.ts'
import type { Message } from '../types/api.ts'

function message(id: string, text: string): Message {
  return {
    message_id: id,
    role: 'user',
    created_at: '2026-01-01T00:00:00Z',
    status: 'completed',
    text,
    request_id: null,
    client_message_id: id,
    result: null,
    error: null,
  }
}

test('mergeMessages keeps order and de-duplicates by message_id', () => {
  const merged = mergeMessages(
    [message('m1', '旧'), message('m2', '回答')],
    [message('m2', '回答更新'), message('m3', '新')],
  )
  assert.deepEqual(merged.map((item) => item.message_id), ['m1', 'm2', 'm3'])
  assert.equal(merged[1].text, '回答更新')
})

test('hasLiveTurn finds a client message id already present in history', () => {
  assert.equal(hasLiveTurn([message('m1', 'a')], 'm1'), true)
  assert.equal(hasLiveTurn([message('m1', 'a')], 'cm_x'), false)
})
