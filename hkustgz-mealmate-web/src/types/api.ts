export type MessageRole = 'user' | 'assistant'
export type MessageStatus = 'pending' | 'completed' | 'failed'
export type TurnStatus = 'pending' | 'completed' | 'failed'
export type ResultKind = 'recommendation' | 'clarification' | 'answer' | 'no_results' | (string & {})

export interface ApiErrorBody {
  error: {
    code: string
    message: string
  }
  request_id?: string
}

export interface AuthResponse {
  access_token: string
  token_type: 'Bearer'
  expires_at: string
}

export interface Profile {
  preferences_text: string | null
  restrictions_text: string | null
  profile_complete: boolean
  updated_at: string | null
}

export interface Conversation {
  conversation_id: string
  created_at: string
  updated_at: string
}

export interface ConversationPage {
  items: Conversation[]
  next_cursor: string | null
}

export interface ChatError {
  code: string
  message: string
  retryable: boolean
}

export interface CardRef {
  message_id: string
  restaurant_id: string
  food_id?: string
  variant_id?: string
}

export interface RestaurantCard {
  restaurant_id: string
  restaurant_name: string
  location: string | null
  opening_status: 'open' | 'closed' | 'unknown'
  closes_at: string | null
  categories: string[]
  preview: Card[]
  sources: Source[]
}

export interface ChatResult {
  restaurant_cards?: RestaurantCard[]
  choice?: MealChoice
  kind: ResultKind
  text: string
  cards: unknown[]
  alternatives: unknown[]
  partial: boolean
  warnings: string[]
  sources: unknown[]
}

export interface Message {
  message_id: string
  role: MessageRole
  created_at: string
  status: MessageStatus
  text: string
  request_id: string | null
  client_message_id: string | null
  result: ChatResult | null
  error: ChatError | null
  /** Present only on user messages that were sent with a reference (Go: omitempty). */
  card_ref?: CardRef
  /** Client-side only: card_ref arrived as null (off-contract), so the original reference is unknown. */
  card_ref_unknown?: true
  /** Client-side only: the server sent this message in a shape the page cannot read. */
  unreadable?: true
}

export interface MessagePage {
  items: Message[]
  next_cursor: string | null
  /** Client-side only: items skipped because they had no usable message_id. */
  dropped?: number
}

export interface Turn {
  client_message_id: string
  request_id: string
  user_message_id: string
  assistant_message_id: string
  status: TurnStatus
  result: ChatResult | null
  error: ChatError | null
}

export interface Health {
  status: 'ok'
  service: 'mealmate-server'
}

export interface Card {
  quantity?: number
  card_id: string
  food_id: string
  variant_id: string
  restaurant_id: string | null
  food_name: string
  variant_name: string | null
  price_yuan: number | null
  currency: string | null
  restaurant_name: string | null
  location: string | null
  image_url: string | null
  reason: string | null
  annotations: string[]
  source_ids: string[]
}

export interface Source {
  source_id: string
  type: string | null
  name: string | null
  url: string | null
  evidence_ref: string | null
  collected_at: string | null
  scope: string | null
}

export interface FoodVariant {
  variant_id: string
  name: string | null
  price_yuan: number | null
  active: boolean
}

export interface FoodDetail {
  food_id: string
  food_name: string
  restaurant_id: string
  restaurant_name: string | null
  location: string | null
  category: string | null
  image_url: string | null
  currency: string | null
  active: boolean
  restaurant_active: boolean
  review_hold: boolean
  variants: FoodVariant[]
  tags: string[]
  sources: Source[]
}

export interface FoodSearchPage {
  items: FoodDetail[]
}

export type FeedbackValue = 'liked' | 'disliked' | null

export interface FoodFeedback {
  food_id: string
  value: FeedbackValue
  updated_at: string | null
}

export interface MealChoice {
  choice_id: string
  client_choice_id: string
  food_id: string
  variant_id: string
  created_at: string
}

export interface ListedChoice extends MealChoice {
  food_name: string
  restaurant_name: string
  variant_name: string | null
}

export interface ChoicePage {
  items: ListedChoice[]
  next_cursor: string | null
}
