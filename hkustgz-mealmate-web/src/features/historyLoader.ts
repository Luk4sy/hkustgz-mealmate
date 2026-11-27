import { ApiError, ProtocolError } from '../services/http.ts'
import type { Message, MessagePage } from '../types/api.ts'
import { mergeMessages } from './history.ts'

/**
 * History pages come oldest first (shared spec §5.1: `cursor` is the last
 * message_id of the previous page). The newest messages are therefore only
 * reachable by following the cursor to the end; these helpers do that without
 * changing the public API.
 */

/** The spec's upper bound for `limit`. */
export const HISTORY_PAGE_SIZE = 100
/** Safety cap: 50 × 100 messages. Beyond it the page reports an error instead of a wrong slice. */
export const HISTORY_MAX_PAGES = 50

export class HistoryTooLongError extends Error {
  constructor(message = '这个会话太长，暂时无法完整加载。') {
    super(message)
    this.name = 'HistoryTooLongError'
  }
}

export type PageFetcher = (cursor: string | null, limit: number) => Promise<MessagePage>

export interface LoadedHistory {
  items: Message[]
  dropped: number
}

export interface HistoryUpdate extends LoadedHistory {
  /** replace: items are the whole conversation; append: items follow the anchor. */
  mode: 'append' | 'replace'
  apply(current: Message[]): Message[]
}

/** Reads every page after `startCursor` (null = from the beginning), in server order. */
export async function loadHistory(
  fetchPage: PageFetcher,
  options: { startCursor?: string | null; maxPages?: number; onProgress?: (loaded: number) => void } = {},
): Promise<LoadedHistory> {
  const maxPages = options.maxPages ?? HISTORY_MAX_PAGES
  const seen = new Set<string>()
  let cursor = options.startCursor ?? null
  if (cursor) seen.add(cursor)
  let items: Message[] = []
  let dropped = 0
  for (let page = 0; ; page += 1) {
    if (page >= maxPages) throw new HistoryTooLongError()
    const result = await fetchPage(cursor, HISTORY_PAGE_SIZE)
    items = mergeMessages(items, result.items)
    dropped += result.dropped ?? 0
    options.onProgress?.(items.length)
    if (result.next_cursor === null) return { items, dropped }
    if (seen.has(result.next_cursor)) throw new ProtocolError('历史分页位置重复')
    seen.add(result.next_cursor)
    cursor = result.next_cursor
  }
}

/**
 * Where an incremental refresh starts reading. Messages up to the anchor are
 * final; a pending message may still change, so reading restarts just before
 * the first one. null means there is no safe anchor and a full load is needed.
 */
export function refreshAnchor(messages: Message[]): string | null {
  const firstPending = messages.findIndex((message) => message.status === 'pending')
  if (firstPending === -1) return messages.at(-1)?.message_id ?? null
  return firstPending === 0 ? null : messages[firstPending - 1].message_id
}

function replaceWith(loaded: LoadedHistory): HistoryUpdate {
  return { ...loaded, mode: 'replace', apply: () => loaded.items }
}

/** Reads what changed after the shown history; falls back to a full load if the anchor is unknown. */
export async function loadNewer(fetchPage: PageFetcher, shown: Message[]): Promise<HistoryUpdate> {
  const anchor = refreshAnchor(shown)
  if (anchor === null) return replaceWith(await loadHistory(fetchPage))
  let loaded: LoadedHistory
  try {
    loaded = await loadHistory(fetchPage, { startCursor: anchor })
  } catch (error) {
    if (error instanceof ApiError && error.status === 400 && error.code === 'invalid_cursor') {
      return replaceWith(await loadHistory(fetchPage))
    }
    throw error
  }
  return { ...loaded, mode: 'append', apply: (current) => mergeMessages(current, loaded.items) }
}
