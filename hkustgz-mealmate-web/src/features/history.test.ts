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

const retryError = { code: 'agent_unavailable', message: '稍后再试', retryable: true }
const oldCard = { message_id: 'old-assistant', restaurant_id: 'old-store', food_id: 'old-food', variant_id: 'old-variant' }

test('failed history matches the original user message across pages by request id', async () => {
  const { findRetrySource } = await import('./history.ts')
  const original = { ...message('original', '这个多少钱？'), request_id: 'req-old', client_message_id: 'cm-old', card_ref: oldCard }
  const unrelated = { ...message('nearby', '另一个多少钱？'), request_id: 'req-other', client_message_id: 'cm-other' }
  const failed: Message = { ...message('failed', ''), request_id: 'req-old', client_message_id: 'cm-old', role: 'assistant', status: 'failed', error: retryError }
  assert.equal(findRetrySource([unrelated, failed], failed), undefined)
  assert.deepEqual(findRetrySource(mergeMessages([original], [unrelated, failed]), failed), original)
  assert.equal(findRetrySource([{ ...original, unreadable: true }, unrelated, failed], failed), undefined)
  const { card_ref: _dropped, ...withoutRef } = original
  assert.equal(findRetrySource([{ ...withoutRef, card_ref_unknown: true }, unrelated, failed], failed), undefined)
})

test('legacy retries allow one old client id but reject a conflicting or ambiguous match', async () => {
  const { findRetrySource } = await import('./history.ts')
  const original = { ...message('old', '老消息没有引用'), client_message_id: 'cm-legacy' }
  const failed: Message = {
    ...message('failed', ''), client_message_id: 'cm-legacy', request_id: 'req-legacy',
    role: 'assistant', status: 'failed', error: retryError,
  }
  assert.deepEqual(findRetrySource([original, failed], failed), original)
  assert.equal(findRetrySource([{ ...original, request_id: 'req-other' }, failed], failed), undefined)
  assert.equal(findRetrySource([original, { ...original, message_id: 'duplicate' }, failed], failed), undefined)
  assert.equal(findRetrySource([original, failed], { ...failed, error: { ...retryError, retryable: false } }), undefined)
})
