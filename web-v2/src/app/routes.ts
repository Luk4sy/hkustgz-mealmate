/**
 * Hash routes. Hash routing keeps the app servable by `vite preview` and any
 * static host without server rewrites, and adds no dependency.
 */
import type { CampusScope } from '../contracts/domain.ts'

export type ExploreTab = 'restaurants' | 'dishes'

/**
 * Explore query state. It lives in the URL so that refresh, Back from a detail
 * page and shared links all restore the same list. Restaurant filters
 * (`campus`, `openOnly`) and the dish filter (`maxPrice`) are kept across tab
 * switches but only apply to their own tab.
 */
export interface ExploreQuery {
  tab: ExploreTab
  q: string
  category: string | null
  campus: CampusScope | null
  openOnly: boolean
  /** Yuan. */
  maxPrice: number | null
}

export const CAMPUS_SCOPES: readonly CampusScope[] = ['on_campus', 'off_campus', 'unknown']

/** An Explore route with every filter unset unless overridden. */
export function exploreRoute(overrides: Partial<ExploreQuery> = {}): Route {
  return { name: 'explore', tab: 'restaurants', q: '', category: null, campus: null, openOnly: false, maxPrice: null, ...overrides }
}

function campusParam(value: string | null): CampusScope | null {
  return CAMPUS_SCOPES.find(c => c === value) ?? null
}

/** A positive yuan amount with at most two decimals; anything else means "no limit". */
function priceParam(value: string | null): number | null {
  if (value === null || !/^\d{1,5}(\.\d{1,2})?$/.test(value)) return null
  const n = Number(value)
  return n > 0 ? n : null
}

export type Route =
  | { name: 'home' }
  | { name: 'agent'; conversationId: string | null }
  | ({ name: 'explore' } & ExploreQuery)
  | { name: 'restaurant'; id: string }
  /** `variantId` preselects a specification when it still exists in the current detail. */
  | { name: 'dish'; id: string; variantId?: string }
  | { name: 'profile' }
  | { name: 'notFound' }

export function parseRoute(hash: string): Route {
  const raw = hash.replace(/^#/, '') || '/'
  const [path, search = ''] = raw.split('?')
  const parts = path.split('/').filter(Boolean).map(part => {
    try { return decodeURIComponent(part) } catch { return part }
  })
  const params = new URLSearchParams(search)
  if (parts.length === 0) return { name: 'home' }
  const [head, id, ...rest] = parts
  if (rest.length > 0) return { name: 'notFound' }
  switch (head) {
    case 'agent':
      return { name: 'agent', conversationId: id ?? null }
    case 'explore': {
      if (id) return { name: 'notFound' }
      const tab = params.get('tab') === 'dishes' ? 'dishes' : 'restaurants'
      return exploreRoute({
        tab,
        q: params.get('q') ?? '',
        category: params.get('category') || null,
        campus: campusParam(params.get('campus')),
        openOnly: params.get('open') === '1',
        maxPrice: priceParam(params.get('max')),
      })
    }
    case 'restaurants':
      return id ? { name: 'restaurant', id } : { name: 'notFound' }
    case 'dishes':
      if (!id) return { name: 'notFound' }
      return params.get('variant') ? { name: 'dish', id, variantId: params.get('variant') as string } : { name: 'dish', id }
    case 'profile':
      return id ? { name: 'notFound' } : { name: 'profile' }
    default:
      return { name: 'notFound' }
  }
}

export function href(route: Route): string {
  switch (route.name) {
    case 'home':
      return '#/'
    case 'agent':
      return route.conversationId ? `#/agent/${encodeURIComponent(route.conversationId)}` : '#/agent'
    case 'explore': {
      const params = new URLSearchParams()
      if (route.tab !== 'restaurants') params.set('tab', route.tab)
      if (route.q) params.set('q', route.q)
      if (route.category) params.set('category', route.category)
      if (route.campus) params.set('campus', route.campus)
      if (route.openOnly) params.set('open', '1')
      if (route.maxPrice !== null) params.set('max', String(route.maxPrice))
      const query = params.toString()
      return `#/explore${query ? `?${query}` : ''}`
    }
    case 'restaurant':
      return `#/restaurants/${encodeURIComponent(route.id)}`
    case 'dish':
      return `#/dishes/${encodeURIComponent(route.id)}${route.variantId ? `?${new URLSearchParams({ variant: route.variantId })}` : ''}`
    case 'profile':
      return '#/profile'
    case 'notFound':
      return '#/'
  }
}

/** Fired after `navigate(…, { replace: true })`; `replaceState` itself fires no hashchange. */
export const REPLACE_EVENT = 'mealmate:replace'

export function navigate(route: Route, options: { replace?: boolean } = {}): void {
  const next = href(route)
  if (!options.replace) {
    globalThis.location.hash = next
    return
  }
  if (globalThis.location.hash === next) return
  // Keep the entry's state (its history depth) while changing its URL.
  globalThis.history.replaceState(globalThis.history.state, '', next)
  globalThis.dispatchEvent(new Event(REPLACE_EVENT))
}
