import type { Conversation, ConversationSummary, RunEvent, SendMessageInput } from '../contracts/agent.ts'
import type { CampusScope, Dish, DishDetail, Locale, Restaurant } from '../contracts/domain.ts'

/**
 * The single boundary between UI and backend. Pages and components only talk
 * to this interface, so the demo adapter can be replaced by a Backend V2
 * adapter without rewriting the UI.
 */
export interface MealMateAdapter {
  /** `demo` renders a visible demo-data banner. */
  readonly mode: 'demo' | 'http'
  readonly agent: AgentAdapter
  readonly catalog: CatalogAdapter
  readonly profile: ProfileAdapter
}

export interface AgentAdapter {
  listConversations(signal?: AbortSignal): Promise<ConversationSummary[]>
  getConversation(id: string, signal?: AbortSignal): Promise<Conversation>
  createConversation(signal?: AbortSignal): Promise<ConversationSummary>
  deleteConversation(id: string): Promise<void>
  /**
   * Starts one run and streams its events. Resolves after a terminal event
   * (`run.completed`, `run.failed`, `run.cancelled`) or rejects on transport
   * failure. Aborting `signal` only stops this subscription; it does not
   * cancel the run on the server. Use `cancelRun` for that.
   */
  sendMessage(input: SendMessageInput, onEvent: (event: RunEvent) => void, signal?: AbortSignal): Promise<void>
  cancelRun(conversationId: string, runId: string): Promise<void>
  resumeRun?(conversationId: string, runId: string, onEvent: (event: RunEvent) => void, signal?: AbortSignal): Promise<void>
}

export interface RestaurantQuery {
  /** Substring of the restaurant name. */
  text?: string
  /** Exact raw category of a dish on the restaurant's menu. */
  category?: string
  campus?: CampusScope
  /**
   * Reference time (RFC 3339) for the recorded weekly schedule. Fix it once per
   * query: every page of one result list must use the same value.
   */
  at?: string
  /** Only restaurants scheduled open at `at`. Requires `at`. */
  openOnly?: boolean
}

export interface DishQuery {
  /** Substring of the dish name or alias. */
  text?: string
  /** Exact raw dish category. */
  category?: string
  /** Only dishes with a known exact price at or below this value. */
  maxPriceYuan?: number
}

/** One page of a cursor-paginated list. */
export interface Page<T> {
  items: T[]
  /** Opaque; pass back unchanged with the same query. `null` = last page. */
  nextCursor: string | null
  /** Matches across all pages. */
  total: number
  /** Catalog snapshot identity. A change means earlier pages are stale. */
  snapshot: string | null
}

/** Plain catalog search. Implementations must not call the LLM. */
export interface CatalogAdapter {
  /**
   * Dish categories for quick filters. Optional: Backend V2 has no facet
   * endpoint, so the UI hides category shortcuts when this is absent.
   */
  listCategories?(signal?: AbortSignal): Promise<string[]>
  searchRestaurants(query: RestaurantQuery, cursor: string | null, signal?: AbortSignal): Promise<Page<Restaurant>>
  searchDishes(query: DishQuery, cursor: string | null, signal?: AbortSignal): Promise<Page<Dish>>
  /** `at` (RFC 3339) evaluates the recorded schedule into `openingStatus`; `null` leaves it unknown. */
  getRestaurant(id: string, at: string | null, signal?: AbortSignal): Promise<Restaurant>
  /** Menu of one restaurant at the dish level, cursor-paginated. */
  getMenu(restaurantId: string, cursor: string | null, signal?: AbortSignal): Promise<Page<Dish>>
  getDish(id: string, signal?: AbortSignal): Promise<DishDetail>
}

export interface Account {
  username: string
  displayName: string
}

export interface ProfileSettings {
  preferences: string
  restrictions: string
  locale: Locale
}

export interface ProfileAdapter {
  getAccount(signal?: AbortSignal): Promise<Account>
  getSettings(signal?: AbortSignal): Promise<ProfileSettings>
  saveSettings(settings: ProfileSettings, signal?: AbortSignal): Promise<ProfileSettings>
}

export class NotFoundError extends Error {
  constructor(message = 'Not found') {
    super(message)
    this.name = 'NotFoundError'
  }
}

export class NotConnectedError extends Error {
  constructor(feature: string) {
    super(`${feature} is not connected to Backend V2 yet`)
    this.name = 'NotConnectedError'
  }
}

/** The cursor no longer matches the query or Catalog. Restart from page one. */
export class InvalidCursorError extends Error {
  constructor() {
    super('The list cursor expired')
    this.name = 'InvalidCursorError'
  }
}
