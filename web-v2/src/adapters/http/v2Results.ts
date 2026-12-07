import { ProtocolError } from '../../services/http.ts'
import type { DishRecommendation, MatchInfo, RestaurantRecommendation, ResultBlock } from '../../contracts/domain.ts'

export type JsonObject = Record<string, unknown>

export function asObject(value: unknown): JsonObject {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) throw new ProtocolError()
  return value as JsonObject
}

export function asArray(value: unknown): unknown[] {
  if (!Array.isArray(value)) throw new ProtocolError()
  return value
}

export function nullableString(value: unknown): string | null {
  return typeof value === 'string' && value.trim() ? value : null
}

export function requiredString(value: unknown): string {
  const parsed = nullableString(value)
  if (!parsed) throw new ProtocolError()
  return parsed
}

function priceYuan(item: JsonObject): number | null {
  const cents = item.price_fen
  return item.price_basis === 'listed' && typeof cents === 'number' && Number.isSafeInteger(cents) && cents >= 0
    ? cents / 100
    : null
}

function unmetMatches(item: JsonObject): MatchInfo[] {
  return Array.isArray(item.unmet) ? item.unmet.flatMap(value => {
    const label = nullableString(value)
    return label ? [{ label, status: 'unmet' }] : []
  }) : []
}

function dishRecommendation(item: JsonObject): DishRecommendation {
  const variantId = nullableString(item.variant_id)
  return {
    dish: {
      id: requiredString(item.food_id),
      name: requiredString(item.name),
      restaurantId: requiredString(item.restaurant_id),
      restaurantName: nullableString(item.restaurant_name),
      area: nullableString(item.address),
      category: nullableString(item.category),
      imageUrl: nullableString(item.image_url),
      tags: [],
      demo: false,
    },
    variant: variantId ? { id: variantId, name: nullableString(item.variant_label), priceYuan: priceYuan(item) } : null,
    reason: null,
    matches: unmetMatches(item),
  }
}

function restaurantRecommendation(item: JsonObject): RestaurantRecommendation {
  const representativeItems = Array.isArray(item.representatives) ? item.representatives.map(asObject) : []
  return {
    restaurant: {
      id: requiredString(item.restaurant_id),
      name: requiredString(item.name),
      area: null,
      address: nullableString(item.address),
      categories: [],
      openingStatus: item.hours_state === 'open' || item.hours_state === 'closed' ? item.hours_state : 'unknown',
      hours: null,
      demo: false,
    },
    reason: null,
    highlights: representativeItems.map(dish => ({
      dishId: requiredString(dish.food_id),
      name: requiredString(dish.name),
      priceYuan: priceYuan(dish),
    })),
    matches: unmetMatches(item),
  }
}

function itemBlocks(items: unknown[], alternative: boolean): ResultBlock[] {
  const blocks: ResultBlock[] = []
  for (const value of items) {
    const item = asObject(value)
    const last = blocks.at(-1)
    if (item.type === 'dish') {
      const dish = dishRecommendation(item)
      if (last?.type === 'dishes') last.items.push(dish)
      else blocks.push({ type: 'dishes', batch: 1, items: [dish], ...(alternative && { alternative: true }) })
    } else if (item.type === 'restaurant') {
      const restaurant = restaurantRecommendation(item)
      if (last?.type === 'restaurants') last.items.push(restaurant)
      else blocks.push({ type: 'restaurants', items: [restaurant], ...(alternative && { alternative: true }) })
    } else {
      throw new ProtocolError()
    }
  }
  return blocks
}

/** One parser for the flattened result event and the saved snapshot/history payload. */
export function readRecommendation(value: unknown): { text: string; blocks: ResultBlock[] } {
  const result = asObject(value)
  if (result.schema_version !== 1 || !/^[a-f0-9]{64}$/i.test(requiredString(result.catalog_sha256))) throw new ProtocolError()
  return {
    text: requiredString(result.text),
    blocks: [
      ...itemBlocks(asArray(result.items), false),
      ...itemBlocks(asArray(result.alternatives), true),
    ],
  }
}
