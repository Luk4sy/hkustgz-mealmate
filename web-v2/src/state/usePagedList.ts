import { useCallback, useEffect, useRef, useState } from 'react'
import { InvalidCursorError, type Page } from '../adapters/types.ts'
import { appendPage, firstPage, type PagedList } from '../features/paging.ts'
import { isAbortError } from '../services/http.ts'

export interface PagedLoad<T> {
  /** First page of the current query. */
  status: 'loading' | 'ready' | 'error'
  /** Items of the current query; while a new query loads, the previous items (stale). */
  list: PagedList<T> | null
  stale: boolean
  error: unknown
  /** Next page. Independent of the first-page status. */
  more: 'idle' | 'loading' | 'error'
  moreError: unknown
  loadMore: () => void
  reload: () => void
}

/**
 * Cursor pagination for one query identified by `key`.
 *
 * - A new key starts at page one; responses for an older key are dropped.
 * - The next page reuses the same query (the caller's `fetchPage` closes over it).
 * - An expired cursor or a changed Catalog snapshot reloads page one once.
 * - `options.restore` may return a list kept from an earlier visit (all pages
 *   loaded so far); it is shown without a request. `reload` and restarts
 *   always fetch. `options.onChange` receives every list the hook settles on.
 */
export interface PagedListOptions<T> {
  restore?: (key: string) => PagedList<T> | null
  onChange?: (key: string, list: PagedList<T>) => void
}

export function usePagedList<T>(
  fetchPage: (cursor: string | null, signal: AbortSignal) => Promise<Page<T>>,
  key: string,
  idOf: (item: T) => string,
  options: PagedListOptions<T> = {},
): PagedLoad<T> {
  const optionsRef = useRef(options)
  optionsRef.current = options
  const [state, setState] = useState<Omit<PagedLoad<T>, 'loadMore' | 'reload'>>(() => {
    const kept = options.restore?.(key) ?? null
    return kept
      ? { status: 'ready', list: kept, stale: false, error: null, more: 'idle', moreError: null }
      : { status: 'loading', list: null, stale: false, error: null, more: 'idle', moreError: null }
  })
  const [attempt, setAttempt] = useState(0)
  const seenAttempt = useRef(0)
  const generation = useRef(0)
  const controller = useRef<AbortController | null>(null)
  const listRef = useRef<PagedList<T> | null>(null)
  const restarted = useRef(false)
  const busy = useRef(false)
  const fetchRef = useRef(fetchPage)
  fetchRef.current = fetchPage
  const keyRef = useRef(key)
  keyRef.current = key

  useEffect(() => {
    const gen = ++generation.current
    busy.current = false
    controller.current?.abort()
    const ctl = new AbortController()
    controller.current = ctl
    const forced = attempt !== seenAttempt.current
    seenAttempt.current = attempt
    const kept = forced ? null : optionsRef.current.restore?.(key) ?? null
    if (kept) {
      listRef.current = kept
      setState({ status: 'ready', list: kept, stale: false, error: null, more: 'idle', moreError: null })
      return () => ctl.abort()
    }
    setState(s => ({ status: 'loading', list: s.list, stale: s.list !== null, error: null, more: 'idle', moreError: null }))
    fetchRef.current(null, ctl.signal)
      .then((page) => {
        if (gen !== generation.current) return
        const list = firstPage(page, idOf)
        listRef.current = list
        optionsRef.current.onChange?.(key, list)
        setState({ status: 'ready', list, stale: false, error: null, more: 'idle', moreError: null })
      })
      .catch((error: unknown) => {
        if (gen !== generation.current || isAbortError(error)) return
        listRef.current = null
        setState({ status: 'error', list: null, stale: false, error, more: 'idle', moreError: null })
      })
    return () => ctl.abort()
    // `fetchPage` and `idOf` are recreated each render; `key` captures the query.
  }, [key, attempt])

  useEffect(() => { restarted.current = false }, [key])

  const reload = useCallback(() => setAttempt(n => n + 1), [])

  const loadMore = useCallback(() => {
    const list = listRef.current
    if (!list?.nextCursor || controller.current === null || busy.current) return
    busy.current = true
    const gen = generation.current
    const queryKey = keyRef.current
    const signal = controller.current.signal
    setState(s => ({ ...s, more: 'loading', moreError: null }))
    const restart = () => {
      if (restarted.current) return false
      restarted.current = true
      setAttempt(n => n + 1)
      return true
    }
    fetchRef.current(list.nextCursor, signal)
      .then((page) => {
        if (gen !== generation.current) return
        busy.current = false
        const next = appendPage(list, page, idOf)
        if (next === 'restart') {
          if (!restart()) setState(s => ({ ...s, more: 'error', moreError: new InvalidCursorError() }))
          return
        }
        listRef.current = next
        optionsRef.current.onChange?.(queryKey, next)
        setState(s => ({ ...s, list: next, more: 'idle' }))
      })
      .catch((error: unknown) => {
        if (gen !== generation.current || isAbortError(error)) return
        busy.current = false
        if (error instanceof InvalidCursorError && restart()) return
        setState(s => ({ ...s, more: 'error', moreError: error }))
      })
  }, [idOf])

  return { ...state, loadMore, reload }
}
