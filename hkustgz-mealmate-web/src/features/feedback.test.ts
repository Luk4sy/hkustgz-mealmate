import test from 'node:test'
import assert from 'node:assert/strict'
import { ApiError, NetworkError } from '../services/http.ts'
import type { FeedbackValue, FoodFeedback } from '../types/api.ts'
import { FeedbackStore } from './feedback.ts'

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

function fb(value: FeedbackValue): FoodFeedback {
  return { food_id: 'F', value, updated_at: value ? '2026-11-23T00:00:00Z' : null }
}

const tick = () => new Promise((resolve) => setImmediate(resolve))

test('liked → disliked → cleared follows server responses', async () => {
  let server: FeedbackValue = null
  const store = new FeedbackStore({
    get: async () => fb(server),
    put: async (_id, value) => { server = value; return fb(value) },
    onUnauthorized: () => {},
  })
  store.ensure('F'); await tick()
  assert.equal(store.get('F')?.value, null)
  await store.set('F', 'liked')
  assert.equal(store.get('F')?.value, 'liked')
  await store.set('F', 'disliked')
  assert.equal(store.get('F')?.value, 'disliked')
  await store.set('F', null)
  assert.deepEqual(store.get('F'), { value: null, status: 'confirmed', target: undefined, message: null })
})

test('a second click while saving is ignored (one PUT in flight)', async () => {
  const pending = deferred<FoodFeedback>()
  let puts = 0
  const store = new FeedbackStore({
    get: async () => fb(null),
    put: () => { puts += 1; return pending.promise },
    onUnauthorized: () => {},
  })
  const first = store.set('F', 'liked')
  await store.set('F', 'disliked')
  assert.equal(puts, 1)
  assert.equal(store.get('F')?.status, 'saving')
  pending.resolve(fb('liked'))
  await first
  assert.equal(store.get('F')?.value, 'liked')
})

test('W17: lost PUT response → unconfirmed, then GET shows the current server value', async () => {
  let server: FeedbackValue = null
  const store = new FeedbackStore({
    get: async () => fb(server),
    put: async (_id, value) => { server = value; throw new NetworkError() },
    onUnauthorized: () => {},
  })
  await store.set('F', 'liked')
  const entry = store.get('F')
  assert.equal(entry?.status, 'confirmed')
  assert.equal(entry?.value, 'liked')
  assert.match(entry?.message ?? '', /服务器当前状态/)
})

test('W17: GET failing after a lost PUT stays unconfirmed and can be re-checked', async () => {
  let getFails = true
  let server: FeedbackValue = null
  const store = new FeedbackStore({
    get: async () => { if (getFails) throw new NetworkError(); return fb(server) },
    put: async (_id, value) => { server = value; throw new NetworkError() },
    onUnauthorized: () => {},
  })
  await store.set('F', 'disliked')
  assert.equal(store.get('F')?.status, 'unconfirmed')
  assert.notEqual(store.get('F')?.status, 'saving')
  getFails = false
  await store.recheck('F')
  assert.equal(store.get('F')?.value, 'disliked')
  assert.equal(store.get('F')?.status, 'confirmed')
})

test('W17: a late read from an older action does not overwrite a newer write', async () => {
  const slowGet = deferred<FoodFeedback>()
  let calls = 0
  const store = new FeedbackStore({
    get: () => { calls += 1; return calls === 1 ? slowGet.promise : Promise.resolve(fb('liked')) },
    put: async (_id, value) => fb(value),
    onUnauthorized: () => {},
  })
  store.ensure('F')
  await store.set('F', 'liked')
  slowGet.resolve(fb(null))
  await tick()
  assert.equal(store.get('F')?.value, 'liked')
})

test('a 404 rejection keeps the last confirmed value and explains why', async () => {
  const store = new FeedbackStore({
    get: async () => fb('liked'),
    put: async () => { throw new ApiError(404, 'food_not_found', '未找到这道菜') },
    onUnauthorized: () => {},
  })
  store.ensure('F'); await tick()
  await store.set('F', null)
  assert.equal(store.get('F')?.value, 'liked')
  assert.match(store.get('F')?.message ?? '', /未找到这道菜/)
})
