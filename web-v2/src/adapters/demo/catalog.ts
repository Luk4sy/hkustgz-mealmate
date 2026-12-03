import type { Dish, Restaurant } from '../../contracts/domain.ts'
import { InvalidCursorError, NotFoundError } from '../types.ts'
import type { CatalogAdapter, DishQuery, Page, RestaurantQuery } from '../types.ts'
import { DEMO_DISHES, DEMO_RESTAURANTS } from './data.ts'
import { wait } from './wait.ts'
import { lowestKnownPriceOf } from '../../features/catalogFormat.ts'

function includesText(haystack: Array<string | null>, needle: string | undefined): boolean {
  const q = needle?.trim().toLowerCase()
  if (!q) return true
  return haystack.some(value => value !== null && value.toLowerCase().includes(q))
}

export const lowestKnownPrice = lowestKnownPriceOf

export function filterRestaurants(items: Restaurant[], dishes: Dish[], query: RestaurantQuery): Restaurant[] {
  return items.filter((r) => {
    if (query.campus && (r.campus ?? 'unknown') !== query.campus) return false
    if (query.openOnly && r.openingStatus !== 'open') return false
    if (query.category && !dishes.some(d => d.restaurantId === r.id && d.category === query.category)) return false
    return includesText([r.name], query.text)
  })
}

/**
 * A price ceiling only keeps dishes whose exact price is known and within the
 * limit. Unknown prices never pass a budget filter.
 */
export function filterDishes(items: Dish[], query: DishQuery): Dish[] {
  return items.filter((d) => {
    if (query.category && d.category !== query.category) return false
    if (query.maxPriceYuan !== undefined) {
      const price = lowestKnownPrice(d)
      if (price === null || price > query.maxPriceYuan) return false
    }
    return includesText([d.name, ...d.tags], query.text)
  })
}

export const DEMO_PAGE_SIZE = 20

/** Offset cursor over an in-memory list; mirrors the backend's page shape. */
export function paginate<T>(items: T[], cursor: string | null, size = DEMO_PAGE_SIZE): Page<T> {
  const offset = cursor === null ? 0 : Number(cursor)
  if (!Number.isSafeInteger(offset) || offset < 0 || offset > items.length) throw new InvalidCursorError()
  const end = offset + size
  return { items: items.slice(offset, end), nextCursor: end < items.length ? String(end) : null, total: items.length, snapshot: 'demo' }
}

export function createDemoCatalog(latencyMs = 180): CatalogAdapter {
  return {
    async listCategories(signal) {
      await wait(latencyMs / 2, signal)
      return [...new Set(DEMO_DISHES.map(d => d.category).filter((c): c is string => c !== null))]
    },
    async searchRestaurants(query, cursor, signal) {
      await wait(latencyMs, signal)
      return paginate(filterRestaurants(DEMO_RESTAURANTS, DEMO_DISHES, query), cursor)
    },
    async searchDishes(query, cursor, signal) {
      await wait(latencyMs, signal)
      return paginate(filterDishes(DEMO_DISHES, query), cursor)
    },
    async getRestaurant(id, _at, signal) {
      await wait(latencyMs, signal)
      const restaurant = DEMO_RESTAURANTS.find(r => r.id === id)
      if (!restaurant) throw new NotFoundError(`restaurant ${id}`)
      return restaurant
    },
    async getMenu(restaurantId, cursor, signal) {
      await wait(latencyMs, signal)
      if (!DEMO_RESTAURANTS.some(r => r.id === restaurantId)) throw new NotFoundError(`restaurant ${restaurantId}`)
      return paginate(DEMO_DISHES.filter(d => d.restaurantId === restaurantId), cursor)
    },
    async getDish(id, signal) {
      await wait(latencyMs, signal)
      const dish = DEMO_DISHES.find(d => d.id === id)
      if (!dish) throw new NotFoundError(`dish ${id}`)
      return { dish, restaurant: DEMO_RESTAURANTS.find(r => r.id === dish.restaurantId) ?? null }
    },
  }
}
