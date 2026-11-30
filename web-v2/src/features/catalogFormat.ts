import type { Dish } from '../contracts/domain.ts'

/** Lowest price among available variants with a known price; `null` if none. */
export function lowestKnownPriceOf(dish: Pick<Dish, 'variants'>): number | null {
  const prices = dish.variants.filter(v => v.available && v.priceYuan !== null).map(v => v.priceYuan as number)
  return prices.length ? Math.min(...prices) : null
}
