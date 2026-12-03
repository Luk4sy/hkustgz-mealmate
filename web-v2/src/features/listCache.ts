/**
 * Short-lived in-memory cache of result lists, so that returning to a list
 * (Back from a detail page, the sidebar link) shows the pages already loaded
 * instead of starting over. Memory only: a reload fetches fresh data.
 */
export interface ListCache<V> {
  get(key: string): V | null
  set(key: string, value: V): void
}

export function createListCache<V>({ ttlMs, max, now = Date.now }: { ttlMs: number; max: number; now?: () => number }): ListCache<V> {
  const entries = new Map<string, { value: V; at: number }>()
  return {
    get(key) {
      const entry = entries.get(key)
      if (!entry) return null
      if (now() - entry.at > ttlMs) {
        entries.delete(key)
        return null
      }
      return entry.value
    },
    set(key, value) {
      entries.delete(key)
      entries.set(key, { value, at: now() })
      while (entries.size > max) entries.delete(entries.keys().next().value as string)
    },
  }
}
