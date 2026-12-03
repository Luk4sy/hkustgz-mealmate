/**
 * Backend V2 Catalog (Phase 3) → UI domain mapping.
 *
 * Contract: docs/adapter-contract.md §6 and the backend's Phase 3 API
 * Contract. Public read-only GETs under /api/v2/catalog; prices are integer
 * fen; lists are cursor-paginated. Nothing here calls the LLM.
 */
import { ApiError, HttpClient, ProtocolError } from '../../services/http.ts'
import type { CampusScope, Dish, DishDetail, DishVariant, MenuLabel, OpeningStatus, PriceBasis, PriceSummary, Restaurant, ScheduleEntry } from '../../contracts/domain.ts'
import { InvalidCursorError, NotFoundError } from '../types.ts'
import type { CatalogAdapter, DishQuery, Page, RestaurantQuery } from '../types.ts'
import { asArray, asObject, nullableString, requiredString, type JsonObject } from './v2Results.ts'

const base = '/api/v2/catalog'
/** One opaque ID as one percent-encoded path segment. */
const segment = (id: string) => encodeURIComponent(id)

function nullableFen(value: unknown): number | null {
  if (value === null) return null
  if (typeof value === 'number' && Number.isSafeInteger(value) && value >= 0) return value
  throw new ProtocolError()
}

function count(value: unknown): number {
  if (typeof value === 'number' && Number.isSafeInteger(value) && value >= 0) return value
  throw new ProtocolError()
}

function priceBasis(value: unknown): PriceBasis | null {
  if (value === null) return null
  if (value === 'listed' || value === 'starting_at' || value === 'reference') return value
  throw new ProtocolError()
}

function campus(value: unknown): CampusScope {
  if (value === 'on_campus' || value === 'off_campus' || value === 'unknown') return value
  throw new ProtocolError()
}

function hoursState(value: unknown): OpeningStatus {
  if (value === null) return 'unknown'
  if (value === 'open' || value === 'closed' || value === 'unknown') return value
  throw new ProtocolError()
}

/** Fen → yuan. A price without a recorded basis is not exact: treat it as a reference. */
function variantOf(value: unknown): DishVariant {
  const v = asObject(value)
  const fen = nullableFen(v.price_fen)
  const basis = priceBasis(v.price_basis)
  return {
    id: requiredString(v.variant_id),
    name: nullableString(v.variant_label),
    priceYuan: fen === null ? null : fen / 100,
    priceBasis: fen === null ? null : basis ?? 'reference',
    // The Catalog records menus, not live stock.
    available: null,
  }
}

/** Summary price fields come from one spec; all three must be present together. */
function summaryOf(d: JsonObject): PriceSummary | null {
  const fen = nullableFen(d.price_fen)
  const basis = priceBasis(d.price_basis)
  const variantId = d.price_variant_id === null ? null : requiredString(d.price_variant_id)
  return fen !== null && basis !== null && variantId !== null ? { yuan: fen / 100, basis, variantId } : null
}

export function mapCatalogDish(value: unknown): Dish {
  const d = asObject(value)
  return {
    id: requiredString(d.food_id),
    name: requiredString(d.name),
    restaurantId: requiredString(d.restaurant_id),
    restaurantName: requiredString(d.restaurant_name),
    area: null,
    category: nullableString(d.category),
    imageUrl: nullableString(d.image_url),
    tags: [],
    description: nullableString(d.description),
    variants: asArray(d.variants).map(variantOf),
    price: summaryOf(d),
    demo: false,
  }
}

function nullableInt(value: unknown): number | null {
  if (value === null) return null
  if (typeof value === 'number' && Number.isSafeInteger(value)) return value
  throw new ProtocolError()
}

function weekdays(value: unknown): number[] {
  return asArray(value).map((day) => {
    if (typeof day === 'number' && Number.isSafeInteger(day)) return day
    throw new ProtocolError()
  })
}

function scheduleEntry(value: unknown): ScheduleEntry {
  const row = asObject(value)
  if (typeof row.parse_status !== 'string') throw new ProtocolError()
  return {
    weekdays: weekdays(row.weekdays),
    startMinute: nullableInt(row.start_minute),
    endMinute: nullableInt(row.end_minute),
    daypart: nullableString(row.daypart),
    parseStatus: row.parse_status,
  }
}

function menuLabel(value: unknown): MenuLabel {
  const label = asObject(value)
  if (label.status === 'recorded') return { status: 'recorded', value: requiredString(label.value) }
  if ((label.status === 'unknown' || label.status === 'not_applicable') && label.value === null) return { status: label.status, value: null }
  throw new ProtocolError()
}

/** Dish detail: the search row shape plus verified menu labels. */
export function mapCatalogDishDetail(value: unknown): Dish {
  const labels = asObject(asObject(value).menu_labels)
  return {
    ...mapCatalogDish(value),
    labels: { cuisine: menuLabel(labels.cuisine), ingredients: menuLabel(labels.ingredients), spiceLevel: menuLabel(labels.spice_level) },
  }
}

export function mapCatalogRestaurant(value: unknown): Restaurant {
  const r = asObject(value)
  return {
    id: requiredString(r.restaurant_id),
    name: requiredString(r.name),
    area: null,
    address: nullableString(r.address),
    categories: [],
    openingStatus: hoursState(r.hours_state),
    hours: null,
    campus: campus(r.area),
    schedule: asArray(r.opening_hours).map(scheduleEntry),
    closedWeekdays: weekdays(r.closed_weekdays),
    description: null,
    dishCount: count(r.menu_count),
    priceRange: null,
    demo: false,
  }
}

export function mapPage<T>(value: unknown, item: (value: unknown) => T): Page<T> {
  const page = asObject(value)
  const snapshot = requiredString(page.catalog_sha256)
  if (!/^[0-9a-f]{64}$/.test(snapshot)) throw new ProtocolError()
  const next = page.next_cursor === null ? null : requiredString(page.next_cursor)
  return { items: asArray(page.items).map(item), nextCursor: next, total: count(page.total), snapshot }
}

function text(value: string | undefined): string | null {
  const trimmed = value?.trim()
  return trimmed ? trimmed : null
}

/** Only supplied, non-empty parameters are sent: the backend rejects empty filters. */
function search(params: Array<[string, string | null | undefined]>, cursor: string | null): string {
  const query = new URLSearchParams()
  for (const [key, value] of params) if (value !== null && value !== undefined) query.set(key, value)
  if (cursor !== null) query.set('cursor', cursor)
  const encoded = query.toString()
  return encoded ? `?${encoded}` : ''
}

export function restaurantSearchPath(q: RestaurantQuery, cursor: string | null): string {
  if (q.openOnly && !q.at) throw new Error('openOnly requires a reference time')
  return `${base}/restaurants${search([
    ['q', text(q.text)],
    ['menu_category', text(q.category)],
    ['area', q.campus],
    ['at', q.at],
    ['open_status', q.openOnly ? 'open' : null],
  ], cursor)}`
}

export function dishSearchPath(q: DishQuery, cursor: string | null): string {
  const max = q.maxPriceYuan
  if (max !== undefined && !(Number.isFinite(max) && max >= 0)) throw new Error('invalid price bound')
  return `${base}/dishes${search([
    ['q', text(q.text)],
    ['category', text(q.category)],
    ['max_price_fen', max === undefined ? null : String(Math.round(max * 100))],
  ], cursor)}`
}

/** Translate Catalog error codes into the adapter's error classes. */
async function read<T>(work: () => Promise<T>): Promise<T> {
  try {
    return await work()
  } catch (error) {
    if (error instanceof ApiError && error.code === 'invalid_cursor') throw new InvalidCursorError()
    if (error instanceof ApiError && error.status === 404) throw new NotFoundError(error.message)
    throw error
  }
}

export function restaurantPath(id: string, at: string | null): string {
  return `${base}/restaurants/${segment(id)}${search([['at', at]], null)}`
}

export function menuPath(restaurantId: string, cursor: string | null): string {
  return `${base}/restaurants/${segment(restaurantId)}/menu${search([], cursor)}`
}

export function dishPath(id: string): string {
  return `${base}/dishes/${segment(id)}`
}

export function createV2Catalog(client: HttpClient): CatalogAdapter {
  const getRestaurant: CatalogAdapter['getRestaurant'] = (id, at, signal) => read(() =>
    client.json(restaurantPath(id, at), { signal }, mapCatalogRestaurant))
  return {
    /**
     * Exact food_id detail, then its parent restaurant for location and hours.
     * The restaurant is supplementary: if it fails the dish still renders.
     */
    async getDish(id, signal): Promise<DishDetail> {
      const dish = await read(() => client.json(dishPath(id), { signal }, mapCatalogDishDetail))
      let restaurant: Restaurant | null = null
      try {
        restaurant = await getRestaurant(dish.restaurantId, new Date().toISOString(), signal)
      } catch (error) {
        if (signal?.aborted) throw error
      }
      return { dish, restaurant }
    },
    getRestaurant,
    getMenu: (restaurantId, cursor, signal) => read(() =>
      client.json(menuPath(restaurantId, cursor), { signal }, v => mapPage(v, mapCatalogDish))),
    searchRestaurants: (query, cursor, signal) => read(() =>
      client.json(restaurantSearchPath(query, cursor), { signal }, v => mapPage(v, mapCatalogRestaurant))),
    searchDishes: (query, cursor, signal) => read(() =>
      client.json(dishSearchPath(query, cursor), { signal }, v => mapPage(v, mapCatalogDish))),
  }
}
