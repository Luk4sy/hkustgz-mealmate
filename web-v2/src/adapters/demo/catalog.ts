import type { Dish, Restaurant } from '../../contracts/domain.ts'
import { NotFoundError } from '../types.ts'
import type { CatalogAdapter, DishQuery, RestaurantQuery } from '../types.ts'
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
    if (query.area && r.area !== query.area) return false
    if (query.openNow && r.openingStatus !== 'open') return false
    const menu = dishes.filter(d => d.restaurantId === r.id)
    if (query.category && !r.categories.includes(query.category) && !menu.some(d => d.category === query.category)) return false
    return includesText([r.name, r.area, ...r.categories, ...menu.map(d => d.name)], query.text)
  })
}

/**
 * A price ceiling only keeps dishes whose price is known and within the limit.
 * Unknown prices never pass a budget filter.
 */
export function filterDishes(items: Dish[], query: DishQuery): Dish[] {
  return items.filter((d) => {
    if (query.area && d.area !== query.area) return false
    if (query.category && d.category !== query.category) return false
    if (query.maxPriceYuan !== undefined) {
      const price = lowestKnownPrice(d)
      if (price === null || price > query.maxPriceYuan) return false
    }
    return includesText([d.name, d.restaurantName, d.category, ...d.tags], query.text)
  })
}

export function createDemoCatalog(latencyMs = 180): CatalogAdapter {
  return {
    async listCategories(signal) {
      await wait(latencyMs / 2, signal)
      return [...new Set(DEMO_DISHES.map(d => d.category).filter((c): c is string => c !== null))]
    },
    async listAreas(signal) {
      await wait(latencyMs / 2, signal)
      return [...new Set(DEMO_RESTAURANTS.map(r => r.area).filter((a): a is string => a !== null))]
    },
    async searchRestaurants(query, signal) {
      await wait(latencyMs, signal)
      return filterRestaurants(DEMO_RESTAURANTS, DEMO_DISHES, query)
    },
    async searchDishes(query, signal) {
      await wait(latencyMs, signal)
      return filterDishes(DEMO_DISHES, query)
    },
    async getRestaurant(id, signal) {
      await wait(latencyMs, signal)
      const restaurant = DEMO_RESTAURANTS.find(r => r.id === id)
      if (!restaurant) throw new NotFoundError(`restaurant ${id}`)
      return { restaurant, menu: DEMO_DISHES.filter(d => d.restaurantId === id) }
    },
    async getDish(id, signal) {
      await wait(latencyMs, signal)
      const dish = DEMO_DISHES.find(d => d.id === id)
      if (!dish) throw new NotFoundError(`dish ${id}`)
      return { dish, restaurant: DEMO_RESTAURANTS.find(r => r.id === dish.restaurantId) ?? null }
    },
  }
}
