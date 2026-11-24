import { ApiError, UnauthorizedError } from '../services/http.ts'
import type { FeedbackValue, FoodFeedback } from '../types/api.ts'

export type FeedbackStatus = 'loading' | 'confirmed' | 'saving' | 'unconfirmed' | 'error'

export interface FeedbackEntry {
  /** Last value the server confirmed; undefined while never read. */
  value: FeedbackValue | undefined
  status: FeedbackStatus
  /** Value being written while status is saving. */
  target: FeedbackValue | undefined
  message: string | null
}

export interface FeedbackDeps {
  get(foodId: string): Promise<FoodFeedback>
  put(foodId: string, value: FeedbackValue): Promise<FoodFeedback>
  onUnauthorized(): void
}

/**
 * Per-dish feedback state for one account. Writes for one dish are serial; a
 * request generation drops callbacks that arrive after a newer action. A lost
 * PUT response becomes "unconfirmed" and triggers a read of the current value;
 * that read is a snapshot and does not prove the earlier PUT has finished.
 */
export class FeedbackStore {
  private entries = new Map<string, FeedbackEntry>()
  private generation = new Map<string, number>()
  private listeners = new Set<() => void>()
  private snapshot: ReadonlyMap<string, FeedbackEntry> = new Map()
  private readonly deps: FeedbackDeps

  constructor(deps: FeedbackDeps) {
    this.deps = deps
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener)
    return () => this.listeners.delete(listener)
  }

  getSnapshot = (): ReadonlyMap<string, FeedbackEntry> => this.snapshot

  get(foodId: string): FeedbackEntry | undefined {
    return this.entries.get(foodId)
  }

  private write(foodId: string, entry: FeedbackEntry): void {
    this.entries.set(foodId, entry)
    this.snapshot = new Map(this.entries)
    for (const listener of this.listeners) listener()
  }

  private bump(foodId: string): number {
    const next = (this.generation.get(foodId) ?? 0) + 1
    this.generation.set(foodId, next)
    return next
  }

  private current(foodId: string, gen: number): boolean {
    return this.generation.get(foodId) === gen
  }

  /** Reads the value once for a dish shown on screen. */
  ensure(foodId: string): void {
    if (this.entries.has(foodId)) return
    void this.read(foodId, 'loading', null)
  }

  /** Manual re-check, e.g. after an unconfirmed write. */
  recheck(foodId: string): Promise<void> {
    const entry = this.entries.get(foodId)
    if (entry?.status === 'saving') return Promise.resolve()
    return this.read(foodId, entry?.status === 'unconfirmed' ? 'unconfirmed' : 'loading', entry?.message ?? null)
  }

  private async read(foodId: string, status: FeedbackStatus, message: string | null): Promise<void> {
    const gen = this.bump(foodId)
    const before = this.entries.get(foodId)
    this.write(foodId, { value: before?.value, status, target: undefined, message })
    try {
      const result = await this.deps.get(foodId)
      if (!this.current(foodId, gen)) return
      this.write(foodId, {
        value: result.value,
        status: 'confirmed',
        target: undefined,
        message: status === 'unconfirmed' ? '已显示服务器当前状态。' : null,
      })
    } catch (error) {
      if (!this.current(foodId, gen)) return
      if (error instanceof UnauthorizedError) {
        this.deps.onUnauthorized()
        return
      }
      const failed = this.entries.get(foodId)
      this.write(foodId, {
        value: failed?.value,
        status: status === 'unconfirmed' ? 'unconfirmed' : 'error',
        target: undefined,
        message: status === 'unconfirmed' ? '状态待确认：暂时读不到服务器当前值，可重新查询。' : '暂时读不到反馈状态。',
      })
    }
  }

  /** Sets liked/disliked/null. Ignored while another write for this dish is in flight. */
  async set(foodId: string, value: FeedbackValue): Promise<void> {
    const before = this.entries.get(foodId)
    if (before?.status === 'saving') return
    const gen = this.bump(foodId)
    this.write(foodId, { value: before?.value, status: 'saving', target: value, message: null })
    try {
      const result = await this.deps.put(foodId, value)
      if (!this.current(foodId, gen)) return
      this.write(foodId, { value: result.value, status: 'confirmed', target: undefined, message: null })
    } catch (error) {
      if (!this.current(foodId, gen)) return
      if (error instanceof UnauthorizedError) {
        this.write(foodId, { value: before?.value, status: before?.value === undefined ? 'error' : 'confirmed', target: undefined, message: null })
        this.deps.onUnauthorized()
        return
      }
      if (error instanceof ApiError && error.status < 500) {
        this.write(foodId, {
          value: before?.value,
          status: before?.value === undefined ? 'error' : 'confirmed',
          target: undefined,
          message: `未保存：${error.message}`,
        })
        return
      }
      // Network loss, protocol trouble or 5xx: the PUT may still have committed.
      this.write(foodId, { value: before?.value, status: 'unconfirmed', target: undefined, message: '状态待确认，正在读取服务器当前值…' })
      await this.read(foodId, 'unconfirmed', '状态待确认，正在读取服务器当前值…')
    }
  }
}
