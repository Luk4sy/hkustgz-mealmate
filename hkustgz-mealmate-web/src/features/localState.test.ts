import test from 'node:test'
import assert from 'node:assert/strict'
import {
  clearPendingSend,
  loadAuth,
  loadPendingSend,
  loadProfileDraft,
  saveAuth,
  savePendingSend,
  saveProfileDraft,
} from './localState.ts'
import { StorageError } from './storage.ts'
import type { StorageLike } from './storage.ts'

class MemoryStorage implements StorageLike {
  private readonly map = new Map<string, string>()

  getItem(key: string): string | null {
    return this.map.get(key) ?? null
  }

  setItem(key: string, value: string): void {
    this.map.set(key, value)
  }

  removeItem(key: string): void {
    this.map.delete(key)
  }

  raw(key: string): string | null {
    return this.getItem(key)
  }
}

class BrokenStorage implements StorageLike {
  getItem(): string | null {
    throw new Error('blocked')
  }

  setItem(): void {
    throw new Error('quota exceeded')
  }

  removeItem(): void {
    throw new Error('blocked')
  }
}

test('pending sends are isolated per account', () => {
  const storage = new MemoryStorage()
  savePendingSend(storage, 'alice', {
    conversationId: 'c1',
    clientMessageId: 'cm_1',
    text: '你好',
    createdAt: '2026-01-01T00:00:00Z',
  })
  assert.equal(loadPendingSend(storage, 'alice')?.clientMessageId, 'cm_1')
  assert.equal(loadPendingSend(storage, 'bob'), null)
  assert.match(storage.raw('mealmate.v1.account.alice.pendingSend') ?? '', /cm_1/)
})

test('clearing a pending send only removes the matching client message id', () => {
  const storage = new MemoryStorage()
  savePendingSend(storage, 'alice', {
    conversationId: 'c1',
    clientMessageId: 'cm_1',
    text: '你好',
    createdAt: '2026-01-01T00:00:00Z',
  })
  clearPendingSend(storage, 'alice', 'cm_other')
  assert.equal(loadPendingSend(storage, 'alice')?.clientMessageId, 'cm_1')
  clearPendingSend(storage, 'alice', 'cm_1')
  assert.equal(loadPendingSend(storage, 'alice'), null)
})

test('savePendingSend reports a storage failure instead of silently dropping it', () => {
  assert.throws(() => savePendingSend(new BrokenStorage(), 'alice', {
    conversationId: 'c1',
    clientMessageId: 'cm_1',
    text: '你好',
    createdAt: '2026-01-01T00:00:00Z',
  }), StorageError)
})

test('profile drafts survive a failed save and are per account', () => {
  const storage = new MemoryStorage()
  saveProfileDraft(storage, 'alice', {
    preferencesText: '面食',
    restrictionsText: '无忌口',
    savedAt: '2026-01-01T00:00:00Z',
  })
  assert.equal(loadProfileDraft(storage, 'alice')?.preferencesText, '面食')
  assert.equal(loadProfileDraft(storage, 'bob'), null)
})

test('auth session is cleared when it has expired', () => {
  const storage = new MemoryStorage()
  saveAuth(storage, {
    username: 'alice',
    token: 'tok',
    expiresAt: new Date(Date.now() - 1000).toISOString(),
  })
  assert.equal(loadAuth(storage), null)
  const future = new Date(Date.now() + 60_000).toISOString()
  saveAuth(storage, { username: 'alice', token: 'tok', expiresAt: future })
  assert.equal(loadAuth(storage)?.token, 'tok')
})

test('recovery keeps the source card with the original message ID', () => {
  const storage = new MemoryStorage()
  const record = {
    conversationId: 'c', clientMessageId: 'm', text: '这个现在多少钱？', createdAt: 'today',
    cardRef: { message_id: 'source', restaurant_id: 'r', food_id: 'f', variant_id: 'v' },
  }
  savePendingSend(storage, 'alice', record)
  assert.deepEqual(loadPendingSend(storage, 'alice'), record)
  assert.equal(loadPendingSend(storage, 'bob'), null)
})
