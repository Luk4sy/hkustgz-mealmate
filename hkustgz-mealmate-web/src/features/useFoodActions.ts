import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import type { Api } from '../services/api.ts'
import { UnauthorizedError } from '../services/http.ts'
import type { Card, FeedbackValue, ListedChoice, Source } from '../types/api.ts'
import type { StorageLike } from './storage.ts'
import { FeedbackStore } from './feedback.ts'
import type { FeedbackEntry } from './feedback.ts'
import {
  applyChoiceList,
  createClientChoiceId,
  discardPending,
  loadChoiceBook,
  startChoice,
  submitChoice,
  undoChoice,
} from './choices.ts'
import type { ChoiceBook, ChoiceDeps, ChoiceTarget, ConfirmedChoice, PendingChoice } from './choices.ts'
import { describeError } from './errors.ts'

/** A card as it was shown in a message; kept so details can compare with the latest menu. */
export interface CardSnapshot {
  card: Card
  sources: Source[]
  messageId: string | null
}

export interface DetailRequest {
  foodId: string
  snapshot: CardSnapshot | null
}

export interface FoodActions {
  feedback: ReadonlyMap<string, FeedbackEntry>
  ensureFeedback(foodId: string): void
  setFeedback(foodId: string, value: FeedbackValue): void
  recheckFeedback(foodId: string): void
  book: ChoiceBook
  listNotice: string | null
  refreshChoices(): void
  busyChoice: ReadonlySet<string>
  choiceMessage: Record<string, string>
  choose(target: ChoiceTarget): void
  resume(pending: PendingChoice): void
  undo(choice: ConfirmedChoice): void
  discard(pending: PendingChoice): void
  canPersist: boolean
  detail: DetailRequest | null
  openDetail(request: DetailRequest): void
  closeDetail(): void
}

export const FoodActionsContext = createContext<FoodActions | null>(null)

export function useFoodActionsContext(): FoodActions {
  const value = useContext(FoodActionsContext)
  if (!value) throw new Error('FoodActionsContext 未提供')
  return value
}

const EMPTY_BOOK: ChoiceBook = { pending: [], confirmed: [] }

/**
 * Feedback and meal-choice state for one signed-in account. The caller keys the
 * component on the username, so switching accounts discards all of it.
 */
export function useFoodActions(options: {
  api: Api
  token: string
  username: string
  storage: StorageLike | null
  onUnauthorized: () => void
}): FoodActions {
  const { api, token, username, storage } = options
  const onUnauthorizedRef = useRef(options.onUnauthorized)
  onUnauthorizedRef.current = options.onUnauthorized

  const store = useMemo(() => new FeedbackStore({
    get: (foodId) => api.getFeedback(token, foodId),
    put: (foodId, value) => api.putFeedback(token, foodId, value),
    onUnauthorized: () => onUnauthorizedRef.current(),
  }), [api, token])
  const feedback = useSyncExternalStore(store.subscribe, store.getSnapshot)

  const [book, setBook] = useState<ChoiceBook>(() => (storage ? loadChoiceBook(storage, username) : EMPTY_BOOK))
  const [busyChoice, setBusyChoice] = useState<ReadonlySet<string>>(new Set())
  const [choiceMessage, setChoiceMessage] = useState<Record<string, string>>({})
  const [detail, setDetail] = useState<DetailRequest | null>(null)
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])

  const deps = useMemo<ChoiceDeps | null>(() => (storage ? {
    storage,
    username,
    create: (body) => api.createMealChoice(token, body),
    remove: (choiceId) => api.deleteMealChoice(token, choiceId),
    newId: createClientChoiceId,
    now: () => new Date(),
  } : null), [api, storage, token, username])

  const [listAttempt, setListAttempt] = useState(0)
  const [listNotice, setListNotice] = useState<string | null>(null)
  const listRequest = useRef<AbortController | null>(null)
  const refreshChoices = useCallback(() => setListAttempt(i => i + 1), [])
  useEffect(() => {
    if (busyChoice.size > 0) return
    const controller = new AbortController()
    listRequest.current = controller
    async function sync() {
      const rows: ListedChoice[] = []
      const cursors = new Set<string>()
      let cursor: string | null = null
      do {
        const page = await api.listMealChoices(token, { limit: 100, cursor }, controller.signal)
        if (controller.signal.aborted) return
        rows.push(...page.items)
        cursor = page.next_cursor
        if (cursor && cursors.has(cursor)) throw new Error('选择列表分页位置重复')
        if (cursor) cursors.add(cursor)
      } while (cursor)
      setListNotice(applyChoiceList(rows, storage, username, setBook))
    }
    sync().catch((error: unknown) => {
      if (controller.signal.aborted) return
      if (error instanceof UnauthorizedError) onUnauthorizedRef.current()
      else setListNotice('我的选择同步失败，可刷新重试。')
    })
    return () => controller.abort()
  }, [api, token, username, storage, listAttempt, busyChoice.size])

  const setBusy = useCallback((foodId: string, busy: boolean) => {
    setBusyChoice((current) => {
      const next = new Set(current)
      if (busy) next.add(foodId)
      else next.delete(foodId)
      return next
    })
  }, [])

  const say = useCallback((foodId: string, message: string | null) => {
    setChoiceMessage((current) => {
      const next = { ...current }
      if (message) next[foodId] = message
      else delete next[foodId]
      return next
    })
  }, [])

  const run = useCallback(async (foodId: string, task: () => Promise<{ book: ChoiceBook; message?: string | null }>) => {
    if (busyChoice.has(foodId)) return
    listRequest.current?.abort()
    setBusy(foodId, true)
    say(foodId, null)
    try {
      const result = await task()
      if (!mounted.current) return
      setBook(result.book)
      say(foodId, result.message ?? null)
    } catch (error) {
      if (!mounted.current) return
      if (error instanceof UnauthorizedError) {
        onUnauthorizedRef.current()
        return
      }
      say(foodId, describeError(error))
    } finally {
      if (mounted.current) {
        setBusy(foodId, false)
        refreshChoices()
      }
    }
  }, [busyChoice, say, setBusy, refreshChoices])

  const choose = useCallback((target: ChoiceTarget) => {
    if (!deps) return
    void run(target.foodId, async () => {
      const outcome = await startChoice(deps, target)
      switch (outcome.kind) {
        case 'confirmed': return { book: outcome.book, message: null }
        case 'existing_pending': return { book: outcome.book, message: '这道菜有一条待确认的选择，请先确认它。' }
        default: return { book: outcome.book, message: outcome.message }
      }
    })
  }, [deps, run])

  const resume = useCallback((pending: PendingChoice) => {
    if (!deps) return
    void run(pending.foodId, async () => {
      const outcome = await submitChoice(deps, pending)
      return { book: outcome.book, message: outcome.kind === 'confirmed' ? null : 'message' in outcome ? outcome.message : null }
    })
  }, [deps, run])

  const undo = useCallback((choice: ConfirmedChoice) => {
    if (!deps) return
    void run(choice.foodId, async () => {
      const outcome = await undoChoice(deps, choice)
      return { book: outcome.book, message: outcome.kind === 'undone' ? null : outcome.message }
    })
  }, [deps, run])

  const discard = useCallback((pending: PendingChoice) => {
    if (!storage) return
    try {
      setBook(discardPending(storage, username, pending.clientChoiceId))
      say(pending.foodId, null)
    } catch (error) {
      say(pending.foodId, describeError(error))
    }
  }, [say, storage, username])

  return {
    feedback,
    ensureFeedback: useCallback((foodId: string) => store.ensure(foodId), [store]),
    setFeedback: useCallback((foodId: string, value: FeedbackValue) => { void store.set(foodId, value) }, [store]),
    recheckFeedback: useCallback((foodId: string) => { void store.recheck(foodId) }, [store]),
    book,
    listNotice,
    refreshChoices,
    busyChoice,
    choiceMessage,
    choose,
    resume,
    undo,
    discard,
    canPersist: storage !== null,
    detail,
    openDetail: useCallback((request: DetailRequest) => setDetail(request), []),
    closeDetail: useCallback(() => setDetail(null), []),
  }
}
