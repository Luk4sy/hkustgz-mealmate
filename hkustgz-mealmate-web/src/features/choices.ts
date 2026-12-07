import { ApiError, UnauthorizedError } from '../services/http.ts'
import type { ListedChoice, MealChoice } from '../types/api.ts'
import type { StorageLike } from './storage.ts'
import { StorageError } from './storage.ts'

/** What the page shows for a choice; a local snapshot, never sent to the server. */
export interface ChoiceLabel {
  foodName: string
  variantName: string | null
  priceYuan: number | null
  restaurantName: string | null
}

export type PendingChoiceStatus = 'pending' | 'unconfirmed' | 'conflict'

export interface PendingChoice {
  clientChoiceId: string
  foodId: string
  variantId: string
  createdAt: string
  localStatus: PendingChoiceStatus
  error: string | null
  label: ChoiceLabel
}

export interface ConfirmedChoice {
  choiceId: string
  clientChoiceId: string
  foodId: string
  variantId: string
  createdAt: string
  label: ChoiceLabel
  /** Set when a DELETE was sent but its result is unknown; retry reuses choiceId. */
  undoUnconfirmed?: boolean
}

export interface ChoiceBook {
  pending: PendingChoice[]
  confirmed: ConfirmedChoice[]
}

export function choiceKey(username: string): string {
  return `mealmate.v1.account.${encodeURIComponent(username)}.mealChoices`
}

function str(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0
}

function readLabel(value: unknown): ChoiceLabel | null {
  if (typeof value !== 'object' || value === null) return null
  const obj = value as Record<string, unknown>
  if (!str(obj.foodName)) return null
  return {
    foodName: obj.foodName,
    variantName: typeof obj.variantName === 'string' ? obj.variantName : null,
    priceYuan: typeof obj.priceYuan === 'number' && Number.isFinite(obj.priceYuan) ? obj.priceYuan : null,
    restaurantName: typeof obj.restaurantName === 'string' ? obj.restaurantName : null,
  }
}

function readPending(value: unknown): PendingChoice | null {
  if (typeof value !== 'object' || value === null) return null
  const obj = value as Record<string, unknown>
  const label = readLabel(obj.label)
  if (!str(obj.clientChoiceId) || !str(obj.foodId) || !str(obj.variantId) || !str(obj.createdAt) || !label) return null
  const status = obj.localStatus === 'unconfirmed' || obj.localStatus === 'conflict' ? obj.localStatus : 'pending'
  return {
    clientChoiceId: obj.clientChoiceId,
    foodId: obj.foodId,
    variantId: obj.variantId,
    createdAt: obj.createdAt,
    // A pending record found on load means the page lost track of its POST.
    localStatus: status === 'pending' ? 'unconfirmed' : status,
    error: typeof obj.error === 'string' ? obj.error : null,
    label,
  }
}

function readConfirmed(value: unknown): ConfirmedChoice | null {
  if (typeof value !== 'object' || value === null) return null
  const obj = value as Record<string, unknown>
  const label = readLabel(obj.label)
  if (!str(obj.choiceId) || !str(obj.clientChoiceId) || !str(obj.foodId) || !str(obj.variantId) || !str(obj.createdAt) || !label) return null
  return {
    choiceId: obj.choiceId,
    clientChoiceId: obj.clientChoiceId,
    foodId: obj.foodId,
    variantId: obj.variantId,
    createdAt: obj.createdAt,
    label,
    undoUnconfirmed: obj.undoUnconfirmed === true ? true : undefined,
  }
}

export function loadChoiceBook(storage: StorageLike, username: string): ChoiceBook {
  let raw: string | null = null
  try {
    raw = storage.getItem(choiceKey(username))
  } catch {
    return { pending: [], confirmed: [] }
  }
  if (!raw) return { pending: [], confirmed: [] }
  let parsed: unknown
  try {
    parsed = JSON.parse(raw)
  } catch {
    return { pending: [], confirmed: [] }
  }
  const obj = (typeof parsed === 'object' && parsed !== null ? parsed : {}) as Record<string, unknown>
  const pending = Array.isArray(obj.pending) ? obj.pending.map(readPending).filter((v): v is PendingChoice => v !== null) : []
  const confirmed = Array.isArray(obj.confirmed) ? obj.confirmed.map(readConfirmed).filter((v): v is ConfirmedChoice => v !== null) : []
  return { pending, confirmed }
}

export function saveChoiceBook(storage: StorageLike, username: string, book: ChoiceBook): void {
  try {
    storage.setItem(choiceKey(username), JSON.stringify(book))
  } catch {
    throw new StorageError('无法在本机保存用餐选择记录')
  }
}

export interface ChoiceDeps {
  storage: StorageLike
  username: string
  create(body: { client_choice_id: string; food_id: string; variant_id: string }): Promise<MealChoice>
  remove(choiceId: string): Promise<void>
  newId(): string
  now(): Date
}

export interface ChoiceTarget {
  foodId: string
  variantId: string
  label: ChoiceLabel
}

export type ChoiceOutcome =
  | { kind: 'confirmed'; book: ChoiceBook; choice: ConfirmedChoice }
  | { kind: 'confirmed_unsaved'; book: ChoiceBook; message: string }
  | { kind: 'existing_pending'; book: ChoiceBook; pending: PendingChoice }
  | { kind: 'storage_failed'; book: ChoiceBook; message: string }
  | { kind: 'unconfirmed'; book: ChoiceBook; message: string }
  | { kind: 'conflict'; book: ChoiceBook; message: string }
  | { kind: 'deleted'; book: ChoiceBook; message: string }
  | { kind: 'rejected'; book: ChoiceBook; message: string }

function withPending(book: ChoiceBook, pending: PendingChoice): ChoiceBook {
  const rest = book.pending.filter((item) => item.clientChoiceId !== pending.clientChoiceId)
  return { ...book, pending: [...rest, pending] }
}

function withoutPending(book: ChoiceBook, clientChoiceId: string): ChoiceBook {
  return { ...book, pending: book.pending.filter((item) => item.clientChoiceId !== clientChoiceId) }
}

function persistQuietly(deps: ChoiceDeps, book: ChoiceBook): void {
  try {
    saveChoiceBook(deps.storage, deps.username, book)
  } catch {
    // The in-memory book still reflects the server; the next save retries.
  }
}

/**
 * Starts a new "就吃这个". An unconfirmed request for the same dish must be
 * resumed with its original ID rather than replaced, so it is returned instead.
 * The pending record is stored before any POST; if that fails nothing is sent.
 */
export async function startChoice(deps: ChoiceDeps, target: ChoiceTarget): Promise<ChoiceOutcome> {
  const book = loadChoiceBook(deps.storage, deps.username)
  const existing = book.pending.find((item) => item.foodId === target.foodId)
  if (existing) return { kind: 'existing_pending', book, pending: existing }
  const pending: PendingChoice = {
    clientChoiceId: deps.newId(),
    foodId: target.foodId,
    variantId: target.variantId,
    createdAt: deps.now().toISOString(),
    localStatus: 'pending',
    error: null,
    label: target.label,
  }
  const next = withPending(book, pending)
  try {
    saveChoiceBook(deps.storage, deps.username, next)
  } catch (error) {
    return { kind: 'storage_failed', book, message: error instanceof Error ? error.message : '无法保存本地记录' }
  }
  return submitChoice(deps, pending)
}

/** Sends (or re-sends) a pending choice with its original ID and content. */
export async function submitChoice(deps: ChoiceDeps, pending: PendingChoice): Promise<ChoiceOutcome> {
  let created: MealChoice
  try {
    created = await deps.create({
      client_choice_id: pending.clientChoiceId,
      food_id: pending.foodId,
      variant_id: pending.variantId,
    })
  } catch (error) {
    if (error instanceof UnauthorizedError) throw error
    const book = loadChoiceBook(deps.storage, deps.username)
    if (error instanceof ApiError && error.code === 'choice_deleted') {
      const next = withoutPending(book, pending.clientChoiceId)
      persistQuietly(deps, next)
      return { kind: 'deleted', book: next, message: '这条选择已在服务器撤销，本地待确认记录已清除。' }
    }
    if (error instanceof ApiError && error.code === 'idempotency_conflict') {
      const message = '服务器上同一编号的记录内容不同，已停止重试。'
      const next = withPending(book, { ...pending, localStatus: 'conflict', error: message })
      persistQuietly(deps, next)
      return { kind: 'conflict', book: next, message }
    }
    if (error instanceof ApiError && error.status >= 400 && error.status < 500) {
      const next = withoutPending(book, pending.clientChoiceId)
      persistQuietly(deps, next)
      return { kind: 'rejected', book: next, message: error.message }
    }
    const message = '没有收到服务器确认，选择可能已记录。可稍后用原编号确认。'
    const next = withPending(book, { ...pending, localStatus: 'unconfirmed', error: message })
    persistQuietly(deps, next)
    return { kind: 'unconfirmed', book: next, message }
  }

  const confirmed: ConfirmedChoice = {
    choiceId: created.choice_id,
    clientChoiceId: created.client_choice_id,
    foodId: created.food_id,
    variantId: created.variant_id,
    createdAt: created.created_at,
    label: pending.label,
  }
  const book = loadChoiceBook(deps.storage, deps.username)
  const next: ChoiceBook = {
    pending: book.pending.filter((item) => item.clientChoiceId !== pending.clientChoiceId),
    confirmed: [...book.confirmed.filter((item) => item.choiceId !== confirmed.choiceId), confirmed],
  }
  try {
    saveChoiceBook(deps.storage, deps.username, next)
  } catch {
    // Keep the pending request so a later resume can confirm and store it again.
    const kept = withPending(book, { ...pending, localStatus: 'unconfirmed', error: '服务器已记录，但本机未能保存结果。' })
    return { kind: 'confirmed_unsaved', book: { ...kept, confirmed: next.confirmed }, message: '服务器已记录这次选择，但本机未能保存；稍后点“确认”可再次核对。' }
  }
  return { kind: 'confirmed', book: next, choice: confirmed }
}

export type UndoOutcome =
  | { kind: 'undone'; book: ChoiceBook }
  | { kind: 'unconfirmed'; book: ChoiceBook; message: string }
  | { kind: 'failed'; book: ChoiceBook; message: string }

/** Deletes a confirmed choice. 204 and 404 both mean it no longer exists for this user. */
export async function undoChoice(deps: ChoiceDeps, choice: ConfirmedChoice): Promise<UndoOutcome> {
  try {
    await deps.remove(choice.choiceId)
  } catch (error) {
    if (error instanceof UnauthorizedError) throw error
    const book = loadChoiceBook(deps.storage, deps.username)
    if (error instanceof ApiError && error.status === 404) {
      const next = { ...book, confirmed: book.confirmed.filter((item) => item.choiceId !== choice.choiceId) }
      persistQuietly(deps, next)
      return { kind: 'undone', book: next }
    }
    if (error instanceof ApiError && error.status >= 400 && error.status < 500) {
      return { kind: 'failed', book, message: error.message }
    }
    const next = {
      ...book,
      confirmed: book.confirmed.map((item) => (item.choiceId === choice.choiceId ? { ...item, undoUnconfirmed: true } : item)),
    }
    persistQuietly(deps, next)
    return { kind: 'unconfirmed', book: next, message: '撤销结果未确认，可再次撤销（会使用同一条记录）。' }
  }
  const book = loadChoiceBook(deps.storage, deps.username)
  const next = { ...book, confirmed: book.confirmed.filter((item) => item.choiceId !== choice.choiceId) }
  persistQuietly(deps, next)
  return { kind: 'undone', book: next }
}

/** User-confirmed removal of a local pending record. It does not touch the server. */
export function discardPending(storage: StorageLike, username: string, clientChoiceId: string): ChoiceBook {
  const book = loadChoiceBook(storage, username)
  const next = withoutPending(book, clientChoiceId)
  saveChoiceBook(storage, username, next)
  return next
}

export function createClientChoiceId(): string {
  const cryptoObject = globalThis.crypto
  if (cryptoObject && typeof cryptoObject.randomUUID === 'function') return `cc_${cryptoObject.randomUUID()}`
  return `cc_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 12)}`
}

// Reconcile only after the complete account list has loaded. Pending writes
// retain their original ID until explicitly resumed by their owner.
export function reconcileChoices(book: ChoiceBook, latest: ListedChoice[]): ChoiceBook {
  const pendingIds = new Set(book.pending.map(item => item.clientChoiceId))
  const cached = new Map(book.confirmed.map(item => [item.choiceId, item]))
  const confirmed = latest.filter(row => !pendingIds.has(row.client_choice_id)).map(row => {
    const local = cached.get(row.choice_id)
    return {
      choiceId: row.choice_id,
      clientChoiceId: row.client_choice_id,
      foodId: row.food_id,
      variantId: row.variant_id,
      createdAt: row.created_at,
      undoUnconfirmed: local?.undoUnconfirmed,
      label: {
        foodName: row.food_name,
        restaurantName: row.restaurant_name,
        variantName: row.variant_name,
        priceYuan: local?.label.priceYuan ?? null,
      },
    }
  })
  // The existing choice book appends new confirmations to the end.
  return { pending: book.pending, confirmed: confirmed.reverse() }
}

/** Publish a complete server list even when this browser cannot cache it. */
export function applyChoiceList(
  rows: ListedChoice[],
  storage: StorageLike | null,
  username: string,
  showBook: (book: ChoiceBook) => void,
): string | null {
  const current = storage ? loadChoiceBook(storage, username) : { pending: [], confirmed: [] }
  const updated = reconcileChoices(current, rows)
  showBook(updated)
  if (storage) {
    try {
      saveChoiceBook(storage, username, updated)
    } catch {
      return '已显示最新选择，但未能保存到本机。'
    }
  }
  return null
}
