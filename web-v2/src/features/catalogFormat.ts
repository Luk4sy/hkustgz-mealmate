import type { Dish } from '../contracts/domain.ts'

/**
 * Lowest exact (listed) price among variants not known to be unavailable;
 * `null` if none. Starting and reference prices are not exact and never count.
 */
export function lowestKnownPriceOf(dish: Pick<Dish, 'variants'>): number | null {
  const prices = dish.variants
    .filter(v => v.available !== false && v.priceYuan !== null && (v.priceBasis ?? 'listed') === 'listed')
    .map(v => v.priceYuan as number)
  return prices.length ? Math.min(...prices) : null
}
