import type { CatalogAdapter } from '../adapters/types.ts'
import type { Restaurant } from '../contracts/domain.ts'

const lookups = new WeakMap<CatalogAdapter, Map<string, Promise<Restaurant>>>()

/**
 * The current Catalog record of a restaurant, requested once per adapter and
 * restaurant ID however many chat cards show it. The request is shared, so it
 * takes no abort signal. A failed lookup is forgotten so a later card can try
 * again; a successful one is kept for the page's lifetime.
 */
export function catalogRestaurant(catalog: CatalogAdapter, id: string): Promise<Restaurant> {
  let byId = lookups.get(catalog)
  if (!byId) {
    byId = new Map()
    lookups.set(catalog, byId)
  }
  const known = byId.get(id)
  if (known) return known
  const table = byId
  // No reference time: only the recorded schedule is needed, not a computed state.
  const request = catalog.getRestaurant(id, null).catch((error: unknown) => {
    table.delete(id)
    throw error
  })
  table.set(id, request)
  return request
}
