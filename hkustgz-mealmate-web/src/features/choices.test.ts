import test from 'node:test'
import assert from 'node:assert/strict'
import { ApiError, NetworkError, UnauthorizedError } from '../services/http.ts'
import type { MealChoice } from '../types/api.ts'
import type { StorageLike } from './storage.ts'
import { applyChoiceList, choiceKey, discardPending, loadChoiceBook, reconcileChoices, startChoice, submitChoice, undoChoice } from './choices.ts'
import type { ChoiceBook, ChoiceDeps, ChoiceTarget } from './choices.ts'

class MemoryStorage implements StorageLike {
  map = new Map<string, string>()
  failWrites = false
  getItem(key: string): string | null { return this.map.get(key) ?? null }
  setItem(key: string, value: string): void {
    if (this.failWrites) throw new Error('quota')
    this.map.set(key, value)
  }
  removeItem(key: string): void { this.map.delete(key) }
}

/** A tiny server model: idempotent by client_choice_id, delete is sticky. */
class FakeServer {
  records = new Map<string, MealChoice & { deleted: boolean }>()
  posts = 0
  dropNextResponse = false
  create = async (body: { client_choice_id: string; food_id: string; variant_id: string }): Promise<MealChoice> => {
    this.posts += 1
    const found = this.records.get(body.client_choice_id)
    let record: MealChoice & { deleted: boolean }
    if (found) {
      if (found.deleted) throw new ApiError(409, 'choice_deleted', '选择已删除')
      if (found.food_id !== body.food_id || found.variant_id !== body.variant_id) throw new ApiError(409, 'idempotency_conflict', '冲突')
      record = found
    } else {
      record = { ...body, choice_id: `ch_${this.records.size + 1}`, created_at: '2026-11-23T10:00:00Z', deleted: false }
      this.records.set(body.client_choice_id, record)
    }
    if (this.dropNextResponse) {
      this.dropNextResponse = false
      throw new NetworkError()
    }
    const { deleted: _deleted, ...out } = record
    return out
  }
  remove = async (choiceId: string): Promise<void> => {
    for (const record of this.records.values()) {
      if (record.choice_id === choiceId) {
        record.deleted = true
        return
      }
    }
    throw new ApiError(404, 'choice_not_found', '未找到')
  }
  live(): number { return [...this.records.values()].filter((item) => !item.deleted).length }
}

const target: ChoiceTarget = {
  foodId: 'SX_066',
  variantId: 'SX_066:base',
  label: { foodName: '蛋炒粉-面-饭', variantName: null, priceYuan: 10, restaurantName: '沙县小吃' },
}

function deps(storage: MemoryStorage, server: FakeServer, username = 'alice'): ChoiceDeps {
  let n = 0
  return {
    storage,
    username,
    create: server.create,
    remove: server.remove,
    newId: () => `cc_${username}_${++n}`,
    now: () => new Date('2026-11-23T10:00:00Z'),
  }
}

test('a confirmed choice is stored under the account and the pending record cleared', async () => {
  const storage = new MemoryStorage()
  const server = new FakeServer()
  const outcome = await startChoice(deps(storage, server), target)
  assert.equal(outcome.kind, 'confirmed')
  const book = loadChoiceBook(storage, 'alice')
  assert.equal(book.pending.length, 0)
  assert.equal(book.confirmed[0].choiceId, 'ch_1')
  assert.deepEqual(loadChoiceBook(storage, 'bob'), { pending: [], confirmed: [] })
  assert.ok(storage.map.has(choiceKey('alice')))
})

test('W18: a lost POST response survives reload and resume returns the original record once', async () => {
  const storage = new MemoryStorage()
  const server = new FakeServer()
  server.dropNextResponse = true
  const first = await startChoice(deps(storage, server), target)
  assert.equal(first.kind, 'unconfirmed')
  // "Reload": read from storage only.
  const reloaded = loadChoiceBook(storage, 'alice')
  assert.equal(reloaded.pending.length, 1)
  assert.equal(reloaded.pending[0].localStatus, 'unconfirmed')
  // Clicking the same dish again leads to the existing request, not a new ID.
  const again = await startChoice(deps(storage, server), target)
  assert.equal(again.kind, 'existing_pending')
  assert.equal(server.posts, 1)
  const resumed = await submitChoice(deps(storage, server), reloaded.pending[0])
  assert.equal(resumed.kind, 'confirmed')
  assert.equal(server.live(), 1)
  assert.equal(resumed.kind === 'confirmed' && resumed.choice.choiceId, 'ch_1')
  assert.equal(loadChoiceBook(storage, 'alice').pending.length, 0)
})

test('W19: storage failure before sending means nothing is posted', async () => {
  const storage = new MemoryStorage()
  storage.failWrites = true
  const server = new FakeServer()
  const outcome = await startChoice(deps(storage, server), target)
  assert.equal(outcome.kind, 'storage_failed')
  assert.equal(server.posts, 0)
})

test('W19: failing to store the confirmation keeps the original request for later', async () => {
  const storage = new MemoryStorage()
  const server = new FakeServer()
  const d = deps(storage, server)
  // Save the pending record, then break storage before the response is stored.
  const realCreate = server.create
  d.create = async (body) => {
    const result = await realCreate(body)
    storage.failWrites = true
    return result
  }
  const outcome = await startChoice(d, target)
  assert.equal(outcome.kind, 'confirmed_unsaved')
  storage.failWrites = false
  const book = loadChoiceBook(storage, 'alice')
  assert.equal(book.pending.length, 1)
  const resumed = await submitChoice(deps(storage, server), book.pending[0])
  assert.equal(resumed.kind, 'confirmed')
  assert.equal(server.live(), 1)
})

test('W19: choice_deleted clears the pending record and does not revive it', async () => {
  const storage = new MemoryStorage()
  const server = new FakeServer()
  server.dropNextResponse = true
  await startChoice(deps(storage, server), target)
  const pending = loadChoiceBook(storage, 'alice').pending[0]
  await server.remove('ch_1')
  const outcome = await submitChoice(deps(storage, server), pending)
  assert.equal(outcome.kind, 'deleted')
  assert.equal(loadChoiceBook(storage, 'alice').pending.length, 0)
  assert.equal(server.live(), 0)
})

test('W19: idempotency_conflict stops and marks the record', async () => {
  const storage = new MemoryStorage()
  const server = new FakeServer()
  server.records.set('cc_alice_1', { choice_id: 'ch_9', client_choice_id: 'cc_alice_1', food_id: 'OTHER', variant_id: 'OTHER:base', created_at: 'x', deleted: false })
  const outcome = await startChoice(deps(storage, server), target)
  assert.equal(outcome.kind, 'conflict')
  assert.equal(loadChoiceBook(storage, 'alice').pending[0].localStatus, 'conflict')
})

test('W19: 401 during resume propagates and keeps the pending request', async () => {
  const storage = new MemoryStorage()
  const server = new FakeServer()
  server.dropNextResponse = true
  await startChoice(deps(storage, server), target)
  const pending = loadChoiceBook(storage, 'alice').pending[0]
  const d = deps(storage, server)
  d.create = async () => { throw new UnauthorizedError() }
  await assert.rejects(submitChoice(d, pending), UnauthorizedError)
  assert.equal(loadChoiceBook(storage, 'alice').pending.length, 1)
  // Another account never sees it.
  assert.equal(loadChoiceBook(storage, 'bob').pending.length, 0)
})

test('undo: lost DELETE response can be retried with the same choice_id', async () => {
  const storage = new MemoryStorage()
  const server = new FakeServer()
  const created = await startChoice(deps(storage, server), target)
  assert.equal(created.kind, 'confirmed')
  const choice = loadChoiceBook(storage, 'alice').confirmed[0]
  const d = deps(storage, server)
  d.remove = async (id) => { await server.remove(id); throw new NetworkError() }
  const lost = await undoChoice(d, choice)
  assert.equal(lost.kind, 'unconfirmed')
  assert.equal(loadChoiceBook(storage, 'alice').confirmed[0].undoUnconfirmed, true)
  // Retry: the fake answers like the real server's repeat DELETE (204).
  const retry = await undoChoice({ ...deps(storage, server), remove: async () => {} }, choice)
  assert.equal(retry.kind, 'undone')
  assert.equal(loadChoiceBook(storage, 'alice').confirmed.length, 0)
})

test('discardPending only removes the local record', async () => {
  const storage = new MemoryStorage()
  const server = new FakeServer()
  server.dropNextResponse = true
  await startChoice(deps(storage, server), target)
  const pending = loadChoiceBook(storage, 'alice').pending[0]
  discardPending(storage, 'alice', pending.clientChoiceId)
  assert.equal(loadChoiceBook(storage, 'alice').pending.length, 0)
  assert.equal(server.live(), 1)
})

test('remote choices replace revoked confirmations and preserve pending requests until resumed', async () => {
  const storage = new MemoryStorage()
  const server = new FakeServer()
  const actions = deps(storage, server)
  await startChoice(actions, target)
  server.dropNextResponse = true
  await startChoice(actions, { ...target, foodId: 'rice', variantId: 'rice:base' })
  const book = loadChoiceBook(storage, 'alice')
  assert.equal(book.confirmed.length, 1)
  assert.equal(book.pending.length, 1)
  const newRow = {
    choice_id: 'remote', client_choice_id: 'other-device', food_id: 'f', variant_id: 'f:base',
    created_at: '2026-11-24T08:00:00Z', food_name: '牛肉面', restaurant_name: '食堂', variant_name: null,
  }
  const pendingRow = {
    ...newRow, choice_id: 'ch_2', client_choice_id: book.pending[0].clientChoiceId,
    food_id: 'rice', variant_id: 'rice:base',
  }
  const synced = reconcileChoices(book, [newRow, pendingRow])
  assert.deepEqual(synced.pending, book.pending)
  assert.deepEqual(synced.confirmed.map(item => item.choiceId), ['remote'])
  assert.equal(synced.confirmed[0].label.foodName, '牛肉面')
  assert.equal(synced.confirmed[0].label.priceYuan, null)
  assert.deepEqual(reconcileChoices(synced, []).pending, book.pending)
})

test('a cached choice uses current menu names and clears a removed variant name', () => {
  const row = {
    choice_id: 'ch_1', client_choice_id: 'cc_1', food_id: 'f', variant_id: 'v',
    created_at: '2026-11-24T10:00:00Z', food_name: '新菜名', restaurant_name: '新餐厅', variant_name: null,
  }
  const old = {
    choiceId: 'ch_1', clientChoiceId: 'cc_1', foodId: 'f', variantId: 'v', createdAt: row.created_at,
    undoUnconfirmed: true, label: { foodName: '旧菜名', restaurantName: '旧餐厅', variantName: '旧规格', priceYuan: 0 },
  }
  const updated = reconcileChoices({ pending: [], confirmed: [old] }, [row]).confirmed[0]
  assert.deepEqual(updated.label, { foodName: '新菜名', restaurantName: '新餐厅', variantName: null, priceYuan: 0 })
  assert.equal(updated.undoUnconfirmed, true)
})

test('a remote revocation updates the visible list even when the local choice cache is full', async () => {
  const storage = new MemoryStorage()
  await startChoice(deps(storage, new FakeServer()), target)
  let visible: ChoiceBook = loadChoiceBook(storage, 'alice')
  assert.equal(visible.confirmed.length, 1)
  const display = (book: ChoiceBook) => { visible = book }
  storage.failWrites = true
  const notice = applyChoiceList([], storage, 'alice', display)
  assert.deepEqual(visible.confirmed, [])
  assert.match(notice ?? '', /本机/)
  assert.equal(loadChoiceBook(storage, 'alice').confirmed.length, 1)

  storage.failWrites = false
  assert.equal(applyChoiceList([], storage, 'alice', display), null)
  assert.deepEqual(loadChoiceBook(storage, 'alice').confirmed, [])
})
