/**
 * MealMate V2 frontend domain contract.
 *
 * These types describe what the UI renders. They are deliberately independent
 * of any transport: the demo adapter produces them from local demo data, and a
 * Backend V2 adapter must map its HTTP/SSE payloads into the same shapes.
 *
 * Rules carried over from the shared spec:
 * - Unknown facts stay `null` and are rendered as unknown. A price of `null`
 *   is never shown as zero and never satisfies a budget.
 * - `demo: true` marks every record produced from demo data so the UI can
 *   label it. A real adapter must set it to `false`.
 */

export type Locale = 'zh' | 'en'

export type OpeningStatus = 'open' | 'closed' | 'unknown'

/**
 * How a recorded price should be read. `listed` is an exact menu price,
 * `starting_at` is a "from" price and `reference` is indicative only.
 * Absent (demo data) means `listed`.
 */
export type PriceBasis = 'listed' | 'starting_at' | 'reference'

/** Recorded campus membership of a restaurant address. `unknown` = not marked. */
export type CampusScope = 'on_campus' | 'off_campus' | 'unknown'

export interface DishVariant {
  id: string
  /** `null` means the dish has a single, unnamed specification. */
  name: string | null
  priceYuan: number | null
  priceBasis?: PriceBasis | null
  /** `null` means stock is not verified (the real Catalog never verifies it). */
  available: boolean | null
}

/** A summary price taken from one specification, kept together with its basis. */
export interface PriceSummary {
  yuan: number
  basis: PriceBasis
  variantId: string
}

export interface DishSummary {
  id: string
  name: string
  restaurantId: string
  restaurantName: string | null
  area: string | null
  category: string | null
  imageUrl: string | null
  tags: string[]
  demo: boolean
}

export interface Dish extends DishSummary {
  description: string | null
  variants: DishVariant[]
  /** Server-chosen summary price. When absent the UI derives the lowest listed price. */
  price?: PriceSummary | null
  /** Verified menu labels (Backend V2 dish detail only). */
  labels?: MenuLabels
}

/**
 * A recorded label, or why there is none. `unknown` never means "absent":
 * missing ingredient data cannot show that an ingredient or allergen is absent.
 */
export type MenuLabel =
  | { status: 'recorded'; value: string }
  | { status: 'unknown' | 'not_applicable'; value: null }

export interface MenuLabels {
  cuisine: MenuLabel
  /** Main ingredients only; incomplete evidence for ingredients and allergens. */
  ingredients: MenuLabel
  spiceLevel: MenuLabel
}

export interface RestaurantSummary {
  id: string
  name: string
  area: string | null
  address: string | null
  categories: string[]
  openingStatus: OpeningStatus
  /** Human readable hours as recorded, e.g. "10:30–20:30". */
  hours: string | null
  /** Recorded campus membership; absent for data that does not carry it. */
  campus?: CampusScope
  /** Recorded weekly schedule (Backend V2). Not live status. */
  schedule?: ScheduleEntry[]
  /** Recorded closing weekdays, Monday 1 … Sunday 7. */
  closedWeekdays?: number[]
  demo: boolean
}

/** One recorded weekly opening row, kept as stored. Minutes are local minutes since midnight. */
export interface ScheduleEntry {
  weekdays: number[]
  startMinute: number | null
  endMinute: number | null
  daypart: string | null
  /** Only `parsed` rows are an established schedule. */
  parseStatus: string
}

export interface Restaurant extends RestaurantSummary {
  description: string | null
  dishCount: number
  /** Lowest and highest recorded variant price; `null` when no price is known. */
  priceRange: { min: number; max: number } | null
}

export interface DishDetail {
  dish: Dish
  restaurant: Restaurant | null
}

/** One reusable fact about how a recommendation matches the request. */
export interface MatchInfo {
  label: string
  /** `unknown` must be used when the data cannot prove the condition. */
  status: 'met' | 'unknown' | 'unmet'
}

export interface DishRecommendation {
  dish: DishSummary
  variant: Pick<DishVariant, 'id' | 'name' | 'priceYuan'> | null
  reason: string | null
  matches: MatchInfo[]
}

export interface RestaurantRecommendation {
  restaurant: RestaurantSummary
  reason: string | null
  highlights: Array<{ dishId: string; name: string; priceYuan: number | null }>
  matches: MatchInfo[]
}

export interface ComparisonSubject {
  ref: EntityRef
  label: string
  sublabel: string | null
}

export interface ComparisonRow {
  label: string
  /** One value per subject, in subject order. `null` renders as unknown. */
  values: Array<string | null>
  /** Index of the subject this row favours, if any. */
  best: number | null
  differs: boolean
}

export interface Comparison {
  title: string
  subjects: ComparisonSubject[]
  rows: ComparisonRow[]
  /** Personalised recommendation summary. */
  summary: string | null
  /** Index of the subject the assistant suggests, if any. */
  pick: number | null
}

export type ResultBlock =
  | { type: 'dishes'; batch: number; items: DishRecommendation[]; alternative?: true }
  | { type: 'restaurants'; items: RestaurantRecommendation[]; alternative?: true }
  | { type: 'comparison'; comparison: Comparison }
  | { type: 'notice'; tone: 'info' | 'warning'; text: string }

export type EntityRef =
  | { kind: 'restaurant'; id: string; name: string }
  | { kind: 'dish'; id: string; name: string; restaurantId: string; variantId?: string }

export function entityKey(ref: EntityRef): string {
  return `${ref.kind}:${ref.id}`
}

/** Conditions the assistant is currently working with, shown in the header. */
export interface Condition {
  key: 'meal' | 'budget' | 'taste' | 'avoid' | 'area'
  value: string
}
