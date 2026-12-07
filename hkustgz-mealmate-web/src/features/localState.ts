import type { StorageLike } from './storage.ts'
import { StorageError, removeItemQuietly, setItemOrThrow } from './storage.ts'

export interface AuthSession {
  username: string
  token: string
  expiresAt: string
}

export interface PendingSend {
  cardRef?: import('../types/api.ts').CardRef
  conversationId: string
  clientMessageId: string
  text: string
  createdAt: string
}

export interface ProfileDraft {
  preferencesText: string
  restrictionsText: string
  savedAt: string
}

export const AUTH_KEY = 'mealmate.v1.auth'

function accountKey(username: string, suffix: string): string {
  return `mealmate.v1.account.${encodeURIComponent(username)}.${suffix}`
}

function parseObject(raw: string | null): Record<string, unknown> | null {
  if (!raw) return null
  try {
    const value = JSON.parse(raw) as unknown
    if (typeof value !== 'object' || value === null || Array.isArray(value)) return null
    return value as Record<string, unknown>
  } catch {
    return null
  }
}

function readJSON(storage: StorageLike, key: string): Record<string, unknown> | null {
  try {
    return parseObject(storage.getItem(key))
  } catch {
    return null
  }
}

export function loadAuth(storage: StorageLike): AuthSession | null {
  const obj = readJSON(storage, AUTH_KEY)
  if (!obj) return null
  if (typeof obj.username !== 'string'
    || typeof obj.token !== 'string'
    || typeof obj.expiresAt !== 'string') {
    removeItemQuietly(storage, AUTH_KEY)
    return null
  }
  const expiry = Date.parse(obj.expiresAt)
  if (Number.isFinite(expiry) && expiry <= Date.now()) {
    removeItemQuietly(storage, AUTH_KEY)
    return null
  }
  return {
    username: obj.username,
    token: obj.token,
    expiresAt: obj.expiresAt,
  }
}

export function saveAuth(storage: StorageLike, session: AuthSession): void {
  setItemOrThrow(storage, AUTH_KEY, JSON.stringify(session))
}

export function clearAuth(storage: StorageLike): void {
  removeItemQuietly(storage, AUTH_KEY)
}

export function loadPendingSend(storage: StorageLike, username: string): PendingSend | null {
  const key = accountKey(username, 'pendingSend')
  const obj = readJSON(storage, key)
  if (!obj) return null
  if (typeof obj.conversationId !== 'string'
    || typeof obj.clientMessageId !== 'string'
    || typeof obj.text !== 'string'
    || typeof obj.createdAt !== 'string'
    || !obj.conversationId
    || !obj.clientMessageId
    || !obj.text) {
    removeItemQuietly(storage, key)
    return null
  }
  const ref = obj.cardRef
  if (ref !== undefined && (typeof ref !== 'object' || ref === null
    || !('message_id' in ref) || typeof ref.message_id !== 'string' || !ref.message_id
    || !('restaurant_id' in ref) || typeof ref.restaurant_id !== 'string' || !ref.restaurant_id
    || ('food_id' in ref && typeof ref.food_id !== 'string')
    || ('variant_id' in ref && typeof ref.variant_id !== 'string'))) return null
  return {
    ...(ref ? { cardRef: ref as PendingSend['cardRef'] } : {}),
    conversationId: obj.conversationId,
    clientMessageId: obj.clientMessageId,
    text: obj.text,
    createdAt: obj.createdAt,
  }
}

export function savePendingSend(storage: StorageLike, username: string, pending: PendingSend): void {
  setItemOrThrow(storage, accountKey(username, 'pendingSend'), JSON.stringify(pending))
}

export function clearPendingSend(storage: StorageLike, username: string, clientMessageId: string): void {
  const key = accountKey(username, 'pendingSend')
  const current = loadPendingSend(storage, username)
  if (current && current.clientMessageId === clientMessageId) {
    removeItemQuietly(storage, key)
  }
}

export function loadConversationId(storage: StorageLike, username: string): string | null {
  const obj = readJSON(storage, accountKey(username, 'conversation'))
  return obj && typeof obj.conversationId === 'string' && obj.conversationId
    ? obj.conversationId
    : null
}

export function saveConversationId(storage: StorageLike, username: string, conversationId: string): void {
  try {
    storage.setItem(accountKey(username, 'conversation'), JSON.stringify({ conversationId }))
  } catch {
    // Conversation selection is a convenience; a pending send still carries its conversation ID.
  }
}

export function clearConversationId(storage: StorageLike, username: string): void {
  removeItemQuietly(storage, accountKey(username, 'conversation'))
}

export function loadProfileDraft(storage: StorageLike, username: string): ProfileDraft | null {
  const key = accountKey(username, 'profileDraft')
  const obj = readJSON(storage, key)
  if (!obj) return null
  if (typeof obj.preferencesText !== 'string'
    || typeof obj.restrictionsText !== 'string'
    || typeof obj.savedAt !== 'string') {
    removeItemQuietly(storage, key)
    return null
  }
  return {
    preferencesText: obj.preferencesText,
    restrictionsText: obj.restrictionsText,
    savedAt: obj.savedAt,
  }
}

export function saveProfileDraft(storage: StorageLike, username: string, draft: ProfileDraft): void {
  try {
    storage.setItem(accountKey(username, 'profileDraft'), JSON.stringify(draft))
  } catch {
    throw new StorageError('草稿未能保存到本地')
  }
}

export function clearProfileDraft(storage: StorageLike, username: string): void {
  removeItemQuietly(storage, accountKey(username, 'profileDraft'))
}
