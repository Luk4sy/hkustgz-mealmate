import test from 'node:test'
import assert from 'node:assert/strict'
import { recoverTurn } from './recovery.ts'
import { ApiError, UnauthorizedError, isAbortError } from '../services/http.ts'
import type { Turn } from '../types/api.ts'

function makeTurn(status: Turn['status']): Turn {
  return {
    client_message_id: 'cm_1',
    request_id: 'req-1',
    user_message_id: 'm1',
    assistant_message_id: 'm2',
    status,
    result: status === 'completed' ? {
      kind: 'answer',
      text: 'ok',
      cards: [],
      alternatives: [],
      partial: false,
      warnings: [],
      sources: [],
    } : null,
    error: status === 'failed' ? { code: 'agent_error', message: '失败', retryable: true } : null,
  }
}

function fakeClock(start = 0): {
  now: () => number
  sleep: (milliseconds: number) => Promise<void>
  get time(): number
} {
  let time = start
  return {
    now: () => time,
    sleep: async (milliseconds: number) => {
      time += milliseconds
    },
    get time() {
      return time
    },
  }
}

test('recoverTurn returns immediately for a completed turn', async () => {
  const clock = fakeClock()
  let queries = 0
  const outcome = await recoverTurn({
    now: clock.now,
    sleep: clock.sleep,
    locate: async () => {
      queries += 1
      return makeTurn('completed')
    },
  })
  assert.equal(outcome.status, 'completed')
  assert.equal(outcome.queries, 1)
  assert.equal(queries, 1)
})

test('recoverTurn polls pending turns every two seconds and stops when completed', async () => {
  const clock = fakeClock()
  const statuses: Turn['status'][] = ['pending', 'pending', 'completed']
  const sleeps: number[] = []
  const outcome = await recoverTurn({
    now: clock.now,
    sleep: async (milliseconds) => {
      sleeps.push(milliseconds)
      clock.sleep(milliseconds)
    },
    locate: async () => makeTurn(statuses.shift() ?? 'completed'),
  }, { intervalMs: 2000 })
  assert.equal(outcome.status, 'completed')
  assert.equal(outcome.queries, 3)
  assert.deepEqual(sleeps, [2000, 2000])
  assert.equal(clock.time, 4000)
})

test('recoverTurn stops at the query cap and reports unconfirmed', async () => {
  const clock = fakeClock()
  const outcome = await recoverTurn({
    now: clock.now,
    sleep: clock.sleep,
    locate: async () => makeTurn('pending'),
  }, { maxQueries: 3 })
  assert.equal(outcome.status, 'unconfirmed')
  assert.equal(outcome.reason, 'timeout')
  assert.equal(outcome.queries, 3)
  assert.equal(outcome.turn?.status, 'pending')
})

test('recoverTurn stops at thirty seconds even under the query cap', async () => {
  const clock = fakeClock()
  const outcome = await recoverTurn({
    now: clock.now,
    sleep: clock.sleep,
    locate: async () => makeTurn('pending'),
  }, { maxQueries: 100, intervalMs: 2000, maxDurationMs: 30_000 })
  assert.equal(outcome.status, 'unconfirmed')
  assert.equal(outcome.reason, 'timeout')
  assert.equal(outcome.queries, 15)
  assert.equal(clock.time, 30_000)
})

test('a 404 locate result reports not_found', async () => {
  const clock = fakeClock()
  const outcome = await recoverTurn({
    now: clock.now,
    sleep: clock.sleep,
    locate: async () => {
      throw new ApiError(404, 'not_found', 'not found')
    },
  })
  assert.equal(outcome.status, 'unconfirmed')
  assert.equal(outcome.reason, 'not_found')
})

test('a temporary locate failure reports query_failed without claiming the send failed', async () => {
  const clock = fakeClock()
  const outcome = await recoverTurn({
    now: clock.now,
    sleep: clock.sleep,
    locate: async () => {
      throw new ApiError(503, 'conversation_unavailable', '稍后重试')
    },
  })
  assert.equal(outcome.status, 'unconfirmed')
  assert.equal(outcome.reason, 'query_failed')
})

test('recoverTurn rethrows UnauthorizedError so the page can restore identity', async () => {
  const clock = fakeClock()
  await assert.rejects(() => recoverTurn({
    now: clock.now,
    sleep: clock.sleep,
    locate: async () => {
      throw new UnauthorizedError()
    },
  }), (error: unknown) => error instanceof UnauthorizedError)
})

test('recoverTurn stops when aborted', async () => {
  const clock = fakeClock()
  const controller = new AbortController()
  controller.abort()
  await assert.rejects(() => recoverTurn({
    now: clock.now,
    sleep: clock.sleep,
    locate: async () => makeTurn('pending'),
  }, { signal: controller.signal }), (error: unknown) => isAbortError(error))
})