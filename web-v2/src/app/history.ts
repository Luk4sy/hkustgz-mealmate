/**
 * In-app history bookkeeping for hash routes, with no router dependency.
 *
 * - Every history entry the app visits is stamped with its depth, so the UI
 *   can tell whether "Back" stays inside the app and whether a route change
 *   was a new navigation (scroll to top) or a Back/Forward (restore scroll).
 * - The last Explore URL is remembered for the session, so the sidebar and
 *   detail pages lead back to the same list and filters.
 */
import { exploreRoute, href, parseRoute, type Route } from './routes.ts'

const DEPTH = 'mealmateDepth'
const LAST_EXPLORE = 'mealmate.v2.lastExplore'

let depth = 0

function stampedDepth(): number | null {
  const state: unknown = globalThis.history?.state
  if (state && typeof state === 'object' && typeof (state as Record<string, unknown>)[DEPTH] === 'number') {
    return (state as Record<string, number>)[DEPTH]
  }
  return null
}

function stamp(value: number): void {
  const state: unknown = globalThis.history.state
  globalThis.history.replaceState({ ...(state && typeof state === 'object' ? state : {}), [DEPTH]: value }, '')
}

/** Call once at startup: the first entry is depth 0 unless a reload kept its stamp. */
export function initHistory(): void {
  if (!globalThis.history) return
  const known = stampedDepth()
  depth = known ?? 0
  if (known === null) stamp(depth)
}

export type HistoryMove = 'push' | 'traverse' | 'replace'

/**
 * Call on every hashchange. An unstamped entry is a new navigation one level
 * deeper; a stamped one was reached with Back/Forward.
 */
export function recordHashChange(replaced: boolean): HistoryMove {
  if (!globalThis.history) return 'push'
  if (replaced) return 'replace'
  const known = stampedDepth()
  if (known !== null) {
    depth = known
    return 'traverse'
  }
  depth += 1
  stamp(depth)
  return 'push'
}

/** True when the previous history entry is a page of this app. */
export function canGoBackInApp(): boolean {
  return depth > 0
}

/** Identifies the current history entry for scroll memory. */
export function entryKey(): string {
  return `${depth}|${globalThis.location?.hash ?? ''}`
}

export function rememberExplore(route: Route): void {
  if (route.name !== 'explore') return
  try { globalThis.sessionStorage?.setItem(LAST_EXPLORE, href(route)) } catch { /* storage may be unavailable */ }
}

/** The Explore list the user last saw in this session, else the default list. */
export function lastExploreRoute(): Route {
  try {
    const saved = globalThis.sessionStorage?.getItem(LAST_EXPLORE)
    if (saved) {
      const route = parseRoute(saved)
      if (route.name === 'explore') return route
    }
  } catch { /* storage may be unavailable */ }
  return exploreRoute()
}
