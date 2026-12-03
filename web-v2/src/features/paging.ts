import type { Page } from '../adapters/types.ts'

/** Accumulated pages of one query. */
export interface PagedList<T> {
  items: T[]
  total: number
  nextCursor: string | null
  snapshot: string | null
}

export function firstPage<T>(page: Page<T>, idOf: (item: T) => string): PagedList<T> {
  return appendPage({ items: [], total: 0, nextCursor: null, snapshot: page.snapshot }, page, idOf) as PagedList<T>
}

/**
 * Appends the next page. Returns `'restart'` when the Catalog snapshot changed
 * between pages: earlier items are stale and the list must reload from page one.
 * Items already shown are not repeated (a client-side precaution).
 */
export function appendPage<T>(list: PagedList<T>, page: Page<T>, idOf: (item: T) => string): PagedList<T> | 'restart' {
  if (list.snapshot !== null && page.snapshot !== null && list.snapshot !== page.snapshot) return 'restart'
  const seen = new Set(list.items.map(idOf))
  const fresh = page.items.filter((item) => {
    const id = idOf(item)
    if (seen.has(id)) return false
    seen.add(id)
    return true
  })
  return { items: [...list.items, ...fresh], total: page.total, nextCursor: page.nextCursor, snapshot: page.snapshot }
}
