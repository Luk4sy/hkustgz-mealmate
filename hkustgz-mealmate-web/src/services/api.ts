import { HttpClient } from './http.ts'
import {
  parseAuthResponse,
  parseConversation,
  parseConversationPage,
  parseFoodDetail,
  parseFoodFeedback,
  parseFoodSearchPage,
  parseMealChoice,
  parseChoicePage,
  parseMessagePage,
  parseProfile,
  parseTurn,
} from './contracts.ts'
import type {
  AuthResponse,
  Conversation,
  ConversationPage,
  FeedbackValue,
  FoodDetail,
  FoodFeedback,
  FoodSearchPage,
  MealChoice,
  ChoicePage,
  MessagePage,
  Profile,
  Turn,
} from '../types/api.ts'

export interface ListOptions {
  limit?: number
  cursor?: string | null
}

function queryString(options: ListOptions = {}): string {
  const params = new URLSearchParams()
  if (options.limit !== undefined) params.set('limit', String(options.limit))
  if (options.cursor) params.set('cursor', options.cursor)
  const text = params.toString()
  return text ? `?${text}` : ''
}

export interface Api {
  login(username: string, password: string, signal?: AbortSignal): Promise<AuthResponse>
  getProfile(token: string, signal?: AbortSignal): Promise<Profile>
  saveProfile(token: string, preferencesText: string, restrictionsText: string, signal?: AbortSignal): Promise<Profile>
  listConversations(token: string, options?: ListOptions, signal?: AbortSignal): Promise<ConversationPage>
  createConversation(token: string, signal?: AbortSignal): Promise<Conversation>
  listMessages(token: string, conversationId: string, options?: ListOptions, signal?: AbortSignal): Promise<MessagePage>
  getTurn(token: string, conversationId: string, clientMessageId: string, signal?: AbortSignal): Promise<Turn>
  postMessage(
    token: string,
    conversationId: string,
    body: { client_message_id: string; text: string },
    signal?: AbortSignal,
  ): Promise<Response>
  checkHealth(signal?: AbortSignal): Promise<Response>
  searchFoods(query: FoodSearchQuery, signal?: AbortSignal): Promise<FoodSearchPage>
  getRestaurantMenu(id: string, signal?: AbortSignal): Promise<FoodDetail[]>
  getFood(foodId: string, signal?: AbortSignal): Promise<FoodDetail>
  getFeedback(token: string, foodId: string, signal?: AbortSignal): Promise<FoodFeedback>
  putFeedback(token: string, foodId: string, value: FeedbackValue, signal?: AbortSignal): Promise<FoodFeedback>
  createMealChoice(
    token: string,
    body: { client_choice_id: string; food_id: string; variant_id: string },
    signal?: AbortSignal,
  ): Promise<MealChoice>
  listMealChoices(token: string, options?: ListOptions, signal?: AbortSignal): Promise<ChoicePage>
  getMealChoice(token: string, choiceId: string, signal?: AbortSignal): Promise<MealChoice>
  deleteMealChoice(token: string, choiceId: string, signal?: AbortSignal): Promise<void>
}

export interface FoodSearchQuery {
  /** Decimal yuan exactly as the user typed it, e.g. "12" or "12.5". */
  budgetYuan: string
  q?: string
  /** RFC3339 with offset; omitted means server time. */
  at?: string
}

export function foodSearchPath(query: FoodSearchQuery): string {
  const params = new URLSearchParams()
  params.set('budget_yuan', query.budgetYuan)
  if (query.q !== undefined && query.q !== '') params.set('q', query.q)
  if (query.at) params.set('at', query.at)
  return `/api/v1/foods?${params.toString()}`
}

export function createApi(http: HttpClient): Api {
  return {
    login(username, password, signal) {
      return http.json('/api/v1/auth/login', {
        method: 'POST',
        body: { username, password },
        signal,
      }, parseAuthResponse)
    },

    getProfile(token, signal) {
      return http.json('/api/v1/me/profile', {
        token,
        signal,
      }, parseProfile)
    },

    saveProfile(token, preferencesText, restrictionsText, signal) {
      return http.json('/api/v1/me/profile', {
        method: 'PUT',
        token,
        body: {
          preferences_text: preferencesText,
          restrictions_text: restrictionsText,
        },
        signal,
      }, parseProfile)
    },

    listConversations(token, options, signal) {
      return http.json(`/api/v1/conversations${queryString(options)}`, {
        token,
        signal,
      }, parseConversationPage)
    },

    createConversation(token, signal) {
      return http.json('/api/v1/conversations', {
        method: 'POST',
        token,
        body: {},
        signal,
      }, parseConversation)
    },

    listMessages(token, conversationId, options, signal) {
      return http.json(
        `/api/v1/conversations/${encodeURIComponent(conversationId)}/messages${queryString(options)}`,
        { token, signal },
        parseMessagePage,
      )
    },

    getTurn(token, conversationId, clientMessageId, signal) {
      return http.json(
        `/api/v1/conversations/${encodeURIComponent(conversationId)}/requests/${encodeURIComponent(clientMessageId)}`,
        { token, signal },
        parseTurn,
      )
    },

    postMessage(token, conversationId, body, signal) {
      return http.request(
        `/api/v1/conversations/${encodeURIComponent(conversationId)}/messages`,
        {
          method: 'POST',
          token,
          body,
          signal,
          accept: 'text/event-stream, application/json',
        },
      )
    },

    checkHealth(signal) {
      return http.request('/healthz', { signal })
    },

    searchFoods(query, signal) {
      return http.json(foodSearchPath(query), { signal }, parseFoodSearchPage)
    },

    getRestaurantMenu(id, signal) {
      return http.json(`/api/v1/restaurants/${encodeURIComponent(id)}/menu`, { signal }, value => {
        const { items } = parseFoodSearchPage(value)
        if ((value as {restaurant_id?: unknown}).restaurant_id !== id || items.some(food => food.restaurant_id !== id)) {
          throw new Error('返回的菜单与所选餐厅不一致')
        }
        return items
      })
    },

    getFood(foodId, signal) {
      return http.json(`/api/v1/foods/${encodeURIComponent(foodId)}`, { signal }, parseFoodDetail)
    },

    getFeedback(token, foodId, signal) {
      const params = new URLSearchParams({ food_id: foodId })
      return http.json(`/api/v1/me/food-feedback?${params.toString()}`, { token, signal }, parseFoodFeedback)
    },

    putFeedback(token, foodId, value, signal) {
      return http.json(`/api/v1/me/food-feedback/${encodeURIComponent(foodId)}`, {
        method: 'PUT',
        token,
        body: { value },
        signal,
      }, parseFoodFeedback)
    },

    createMealChoice(token, body, signal) {
      return http.json('/api/v1/me/meal-choices', { method: 'POST', token, body, signal }, parseMealChoice)
    },

    listMealChoices(token, options = {}, signal) {
      return http.json(`/api/v1/me/meal-choices${queryString(options)}`, { token, signal }, parseChoicePage)
    },

    getMealChoice(token, choiceId, signal) {
      return http.json(`/api/v1/me/meal-choices/${encodeURIComponent(choiceId)}`, { token, signal }, parseMealChoice)
    },

    async deleteMealChoice(token, choiceId, signal) {
      await http.request(`/api/v1/me/meal-choices/${encodeURIComponent(choiceId)}`, {
        method: 'DELETE',
        token,
        signal,
      })
    },
  }
}
