import { ApiError, UnauthorizedError, abortError, isAbortError } from '../services/http.ts'
import type { Turn } from '../types/api.ts'

export type RecoveryReason = 'not_found' | 'query_failed' | 'timeout'

export interface RecoveryDeps {
  locate(signal?: AbortSignal): Promise<Turn>
  sleep(milliseconds: number, signal?: AbortSignal): Promise<void>
  now(): number
}

export interface RecoveryOptions {
  maxQueries?: number
  intervalMs?: number
  maxDurationMs?: number
  signal?: AbortSignal
  onPending?: (turn: Turn) => void
}

export interface RecoveryOutcome {
  status: 'completed' | 'failed' | 'unconfirmed'
  turn: Turn | null
  reason: RecoveryReason | null
  queries: number
}

export async function recoverTurn(
  deps: RecoveryDeps,
  options: RecoveryOptions = {},
): Promise<RecoveryOutcome> {
  const maxQueries = options.maxQueries ?? 15
  const intervalMs = options.intervalMs ?? 2000
  const maxDurationMs = options.maxDurationMs ?? 30_000
  const signal = options.signal
  const start = deps.now()
  let queries = 0
  let lastPending: Turn | null = null

  while (true) {
    if (signal?.aborted) throw abortError()
    const elapsed = deps.now() - start
    if (queries >= maxQueries || elapsed >= maxDurationMs) {
      return { status: 'unconfirmed', turn: lastPending, reason: 'timeout', queries }
    }

    queries += 1
    let turn: Turn
    try {
      turn = await deps.locate(signal)
    } catch (error) {
      if (isAbortError(error) || error instanceof UnauthorizedError) throw error
      if (error instanceof ApiError && error.status === 404) {
        return { status: 'unconfirmed', turn: lastPending, reason: 'not_found', queries }
      }
      return { status: 'unconfirmed', turn: lastPending, reason: 'query_failed', queries }
    }

    if (turn.status === 'completed') {
      return { status: 'completed', turn, reason: null, queries }
    }
    if (turn.status === 'failed') {
      return { status: 'failed', turn, reason: null, queries }
    }

    lastPending = turn
    options.onPending?.(turn)
    if (queries >= maxQueries) {
      return { status: 'unconfirmed', turn: lastPending, reason: 'timeout', queries }
    }

    const afterQuery = deps.now() - start
    if (afterQuery >= maxDurationMs) {
      return { status: 'unconfirmed', turn: lastPending, reason: 'timeout', queries }
    }
    const remaining = maxDurationMs - afterQuery
    await deps.sleep(Math.min(intervalMs, remaining), signal)
  }
}