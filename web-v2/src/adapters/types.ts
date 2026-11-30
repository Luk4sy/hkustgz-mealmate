import type { Conversation, ConversationSummary, RunEvent, SendMessageInput } from '../contracts/agent.ts'
import type { Dish, DishDetail, Locale, Restaurant, RestaurantDetail } from '../contracts/domain.ts'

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
  text?: string
  category?: string
  area?: string
  openNow?: boolean
}

export interface DishQuery {
  text?: string
  category?: string
  area?: string
  /** Only dishes with a known price at or below this value. */
  maxPriceYuan?: number
}

/** Plain catalog search. Implementations must not call the LLM. */
export interface CatalogAdapter {
  listCategories(signal?: AbortSignal): Promise<string[]>
  listAreas(signal?: AbortSignal): Promise<string[]>
  searchRestaurants(query: RestaurantQuery, signal?: AbortSignal): Promise<Restaurant[]>
  searchDishes(query: DishQuery, signal?: AbortSignal): Promise<Dish[]>
  getRestaurant(id: string, signal?: AbortSignal): Promise<RestaurantDetail>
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
