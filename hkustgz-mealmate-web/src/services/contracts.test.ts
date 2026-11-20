import test from 'node:test'
import assert from 'node:assert/strict'
import {
  parseMessage,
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
