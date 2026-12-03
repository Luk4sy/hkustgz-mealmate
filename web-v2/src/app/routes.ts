/**
 * Hash routes. Hash routing keeps the app servable by `vite preview` and any
 * static host without server rewrites, and adds no dependency.
 */
export type ExploreTab = 'restaurants' | 'dishes'

export type Route =
  | { name: 'home' }
  | { name: 'agent'; conversationId: string | null }
  | { name: 'explore'; tab: ExploreTab; q: string; category: string | null }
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
      return { name: 'explore', tab, q: params.get('q') ?? '', category: params.get('category') || null }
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

export function navigate(route: Route, options: { replace?: boolean } = {}): void {
  const next = href(route)
  if (options.replace) globalThis.location.replace(next)
  else globalThis.location.hash = next
}
