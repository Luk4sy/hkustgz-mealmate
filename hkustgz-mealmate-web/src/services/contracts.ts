import { ProtocolError } from './http.ts'
import type {
  AuthResponse,
  Card,
  CardRef,
  RestaurantCard,
  ChatError,
  ChatResult,
  Conversation,
  ConversationPage,
  FeedbackValue,
  FoodDetail,
  FoodFeedback,
  FoodSearchPage,
  FoodVariant,
  MealChoice,
  ChoicePage,
  Message,
  MessagePage,
  Profile,
  Source,
  Turn,
} from '../types/api.ts'

type JSONRecord = Record<string, unknown>

function fail(label: string): never {
  throw new ProtocolError(`${label}格式不正确`)
}

function record(value: unknown, label: string): JSONRecord {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) fail(label)
  return value as JSONRecord
}

function stringField(obj: JSONRecord, key: string, label: string): string {
  const value = obj[key]
  if (typeof value !== 'string') fail(`${label}的 ${key} `)
  return value
}

function nullableStringField(obj: JSONRecord, key: string, label: string): string | null {
  const value = obj[key]
  if (value === null) return null
  if (typeof value !== 'string') fail(`${label}的 ${key} `)
  return value
}

function booleanField(obj: JSONRecord, key: string, label: string): boolean {
  const value = obj[key]
  if (typeof value !== 'boolean') fail(`${label}的 ${key} `)
  return value
}

function arrayField(obj: JSONRecord, key: string, label: string): unknown[] {
  const value = obj[key]
  if (!Array.isArray(value)) fail(`${label}的 ${key} `)
  return value
}

function stringArrayField(obj: JSONRecord, key: string, label: string): string[] {
  const value = arrayField(obj, key, label)
  if (!value.every((item) => typeof item === 'string')) fail(`${label}的 ${key} `)
  return value as string[]
}

function nullableObjectField(obj: JSONRecord, key: string, label: string): JSONRecord | null {
  const value = obj[key]
  if (value === null) return null
  return record(value, `${label}的 ${key} `)
}

export function parseAuthResponse(value: unknown): AuthResponse {
  const obj = record(value, '登录响应')
  const tokenType = stringField(obj, 'token_type', '登录响应')
  if (tokenType !== 'Bearer') fail('登录响应的 token_type ')
  return {
    access_token: stringField(obj, 'access_token', '登录响应'),
    token_type: 'Bearer',
    expires_at: stringField(obj, 'expires_at', '登录响应'),
  }
}

export function parseProfile(value: unknown): Profile {
  const obj = record(value, '资料响应')
  return {
    preferences_text: nullableStringField(obj, 'preferences_text', '资料响应'),
    restrictions_text: nullableStringField(obj, 'restrictions_text', '资料响应'),
    profile_complete: booleanField(obj, 'profile_complete', '资料响应'),
    updated_at: nullableStringField(obj, 'updated_at', '资料响应'),
  }
}

export function parseConversation(value: unknown): Conversation {
  const obj = record(value, '会话响应')
  return {
    conversation_id: stringField(obj, 'conversation_id', '会话响应'),
    created_at: stringField(obj, 'created_at', '会话响应'),
    updated_at: stringField(obj, 'updated_at', '会话响应'),
  }
}

export function parseConversationPage(value: unknown): ConversationPage {
  const obj = record(value, '会话列表')
  const items = arrayField(obj, 'items', '会话列表').map((item) => parseConversation(item))
  return {
    items,
    next_cursor: nullableStringField(obj, 'next_cursor', '会话列表'),
  }
}

export function parseChatError(value: unknown): ChatError {
  const obj = record(value, '错误响应')
  return {
    code: stringField(obj, 'code', '错误响应'),
    message: stringField(obj, 'message', '错误响应'),
    retryable: booleanField(obj, 'retryable', '错误响应'),
  }
}

function parseRestaurant(value: unknown): RestaurantCard {
  const r = record(value, '餐厅卡')
  const status = r.opening_status
  return {
    restaurant_id: stringField(r, 'restaurant_id', '餐厅卡'),
    restaurant_name: stringField(r, 'restaurant_name', '餐厅卡'),
    opening_status: status === 'open' || status === 'closed' ? status : 'unknown',
    location: optionalText(r.location),
    closes_at: optionalText(r.closes_at),
    categories: textList(r.categories),
    preview: parseCards(Array.isArray(r.preview) ? r.preview : []),
    sources: parseSources(Array.isArray(r.sources) ? r.sources : []),
  }
}

/** A list the shared spec sends as []; null is read as an empty list (§3). */
function listOrNull(obj: JSONRecord, key: string, label: string): unknown[] {
  return obj[key] === null ? [] : arrayField(obj, key, label)
}

/** Additive restaurant cards: null means absent and an unreadable card is skipped. */
function optionalRestaurants(value: unknown): RestaurantCard[] | undefined {
  if (!Array.isArray(value)) return undefined
  const cards: RestaurantCard[] = []
  for (const item of value) {
    try {
      cards.push(parseRestaurant(item))
    } catch {
      // Keep the rest of the reply readable.
    }
  }
  return cards
}

/** Additive choice receipt: null or an incomplete receipt is treated as absent. */
function optionalChoice(value: unknown): MealChoice | undefined {
  if (value === null || value === undefined) return undefined
  try {
    return parseMealChoice(value)
  } catch {
    return undefined
  }
}

export function parseChatResult(value: unknown): ChatResult {
  const obj = record(value, '聊天结果')
  const kind = stringField(obj, 'kind', '聊天结果')
  if (!kind) fail('聊天结果的 kind ')
  const restaurants = optionalRestaurants(obj.restaurant_cards)
  const choice = optionalChoice(obj.choice)
  return {
    kind,
    ...(restaurants !== undefined ? { restaurant_cards: restaurants } : {}),
    ...(choice !== undefined ? { choice } : {}),
    text: obj.text === null ? '' : stringField(obj, 'text', '聊天结果'),
    cards: listOrNull(obj, 'cards', '聊天结果'),
    alternatives: listOrNull(obj, 'alternatives', '聊天结果'),
    partial: booleanField(obj, 'partial', '聊天结果'),
    warnings: obj.warnings === null ? [] : stringArrayField(obj, 'warnings', '聊天结果'),
    sources: listOrNull(obj, 'sources', '聊天结果'),
  }
}

function parseHistoryCardRef(value: unknown): CardRef {
  const label = '历史卡片引用'
  const obj = record(value, label)
  const id = (key: string): string => {
    const v = stringField(obj, key, label)
    if (!v.trim()) fail(`${label}的 ${key} `)
    return v
  }
  const ref: CardRef = { message_id: id('message_id'), restaurant_id: id('restaurant_id') }
  if (Object.hasOwn(obj, 'food_id')) ref.food_id = id('food_id')
  if (Object.hasOwn(obj, 'variant_id')) {
    if (ref.food_id === undefined) fail(label)
    ref.variant_id = id('variant_id')
  }
  return ref
}

/**
 * §5.2 / AF-R04: user messages sent with a reference carry card_ref; the Go
 * history omits the field otherwise. null is off-contract: the message stays
 * readable but is flagged so a retry cannot silently drop its reference.
 * A malformed object still rejects the message (F-04 turns it into a placeholder).
 */
function historyReference(role: string, obj: JSONRecord): Pick<Message, 'card_ref' | 'card_ref_unknown'> {
  if (role !== 'user' || !Object.hasOwn(obj, 'card_ref')) return {}
  if (obj.card_ref === null) return { card_ref_unknown: true }
  return { card_ref: parseHistoryCardRef(obj.card_ref) }
}

export function parseMessage(value: unknown): Message {
  const obj = record(value, '消息')
  const role = stringField(obj, 'role', '消息')
  if (role !== 'user' && role !== 'assistant') fail('消息的 role ')
  const status = stringField(obj, 'status', '消息')
  if (status !== 'pending' && status !== 'completed' && status !== 'failed') fail('消息的 status ')
  const result = nullableObjectField(obj, 'result', '消息')
  const error = nullableObjectField(obj, 'error', '消息')
  return {
    message_id: stringField(obj, 'message_id', '消息'),
    role,
    created_at: stringField(obj, 'created_at', '消息'),
    status,
    text: stringField(obj, 'text', '消息'),
    request_id: nullableStringField(obj, 'request_id', '消息'),
    client_message_id: nullableStringField(obj, 'client_message_id', '消息'),
    ...historyReference(role, obj),
    result: result ? parseChatResult(result) : null,
    error: error ? parseChatError(error) : null,
  }
}

/**
 * Reads one history item without letting it break the page. A message whose
 * result is unreadable keeps its envelope and text; a broken envelope with a
 * usable ID becomes a placeholder in place. Returns null only without an ID.
 */
function parseHistoryItem(value: unknown): Message | null {
  try {
    return parseMessage(value)
  } catch {
    // Fall through to a placeholder that keeps the server's order and ID.
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return null
  const obj = value as JSONRecord
  if (typeof obj.message_id !== 'string' || !obj.message_id) return null
  const role = obj.role === 'user' ? 'user' : 'assistant'
  const status = obj.status === 'pending' || obj.status === 'failed' ? obj.status : 'completed'
  return {
    message_id: obj.message_id,
    role,
    created_at: typeof obj.created_at === 'string' ? obj.created_at : '',
    status,
    text: typeof obj.text === 'string' ? obj.text : '',
    request_id: typeof obj.request_id === 'string' ? obj.request_id : null,
    client_message_id: typeof obj.client_message_id === 'string' ? obj.client_message_id : null,
    result: null,
    error: null,
    unreadable: true,
  }
}

export function parseMessagePage(value: unknown): MessagePage {
  const obj = record(value, '消息列表')
  const raw = arrayField(obj, 'items', '消息列表')
  const nextCursor = nullableStringField(obj, 'next_cursor', '消息列表')
  const items: Message[] = []
  let dropped = 0
  for (const item of raw) {
    const message = parseHistoryItem(item)
    if (message) items.push(message)
    else dropped += 1
  }
  return { items, next_cursor: nextCursor, dropped }
}

export function parseTurn(value: unknown): Turn {
  const obj = record(value, '轮次响应')
  const status = stringField(obj, 'status', '轮次响应')
  if (status !== 'pending' && status !== 'completed' && status !== 'failed') fail('轮次响应的 status ')
  const result = nullableObjectField(obj, 'result', '轮次响应')
  const error = nullableObjectField(obj, 'error', '轮次响应')
  return {
    client_message_id: stringField(obj, 'client_message_id', '轮次响应'),
    request_id: stringField(obj, 'request_id', '轮次响应'),
    user_message_id: stringField(obj, 'user_message_id', '轮次响应'),
    assistant_message_id: stringField(obj, 'assistant_message_id', '轮次响应'),
    status,
    result: result ? parseChatResult(result) : null,
    error: error ? parseChatError(error) : null,
  }
}

function optionalText(value: unknown): string | null {
  return typeof value === 'string' ? value : null
}

function optionalPrice(value: unknown): number | null {
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

function textList(value: unknown): string[] {
  return Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string') : []
}

/**
 * Cards arrive inside result.cards as unknown JSON. A card without its stable
 * IDs or a name cannot be shown or acted on, so it is dropped instead of being
 * rendered with invented values. Every optional field keeps null as unknown.
 */
export function parseCard(value: unknown): Card | null {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return null
  const obj = value as JSONRecord
  const cardId = optionalText(obj.card_id)
  const foodId = optionalText(obj.food_id)
  const variantId = optionalText(obj.variant_id)
  const foodName = optionalText(obj.food_name)
  if (!cardId || !foodId || !variantId || !foodName) return null
  return {
    card_id: cardId,
    ...(typeof obj.quantity === 'number' && Number.isSafeInteger(obj.quantity) && obj.quantity > 0 ? {quantity: obj.quantity} : {}),
    food_id: foodId,
    variant_id: variantId,
    restaurant_id: optionalText(obj.restaurant_id),
    food_name: foodName,
    variant_name: optionalText(obj.variant_name),
    price_yuan: optionalPrice(obj.price_yuan),
    currency: optionalText(obj.currency),
    restaurant_name: optionalText(obj.restaurant_name),
    location: optionalText(obj.location),
    image_url: optionalText(obj.image_url),
    reason: optionalText(obj.reason),
    annotations: textList(obj.annotations),
    source_ids: textList(obj.source_ids),
  }
}

export function parseCards(values: unknown[]): Card[] {
  return values.map(parseCard).filter((card): card is Card => card !== null)
}

export function parseSource(value: unknown): Source | null {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return null
  const obj = value as JSONRecord
  const sourceId = optionalText(obj.source_id)
  if (!sourceId) return null
  return {
    source_id: sourceId,
    type: optionalText(obj.type),
    name: optionalText(obj.name),
    url: optionalText(obj.url),
    evidence_ref: optionalText(obj.evidence_ref),
    collected_at: optionalText(obj.collected_at),
    scope: optionalText(obj.scope),
  }
}

export function parseSources(values: unknown): Source[] {
  if (!Array.isArray(values)) return []
  return values.map(parseSource).filter((source): source is Source => source !== null)
}

function parseVariant(value: unknown): FoodVariant {
  const obj = record(value, '菜品规格')
  return {
    variant_id: stringField(obj, 'variant_id', '菜品规格'),
    name: optionalText(obj.name),
    price_yuan: optionalPrice(obj.price_yuan),
    active: obj.active !== false,
  }
}

export function parseFoodDetail(value: unknown): FoodDetail {
  const obj = record(value, '菜品详情')
  return {
    food_id: stringField(obj, 'food_id', '菜品详情'),
    food_name: stringField(obj, 'food_name', '菜品详情'),
    restaurant_id: stringField(obj, 'restaurant_id', '菜品详情'),
    restaurant_name: optionalText(obj.restaurant_name),
    location: optionalText(obj.location),
    category: optionalText(obj.category),
    image_url: optionalText(obj.image_url),
    currency: optionalText(obj.currency),
    active: booleanField(obj, 'active', '菜品详情'),
    restaurant_active: booleanField(obj, 'restaurant_active', '菜品详情'),
    review_hold: booleanField(obj, 'review_hold', '菜品详情'),
    variants: arrayField(obj, 'variants', '菜品详情').map(parseVariant),
    tags: textList(obj.tags),
    sources: parseSources(obj.sources),
  }
}

export function parseFoodSearchPage(value: unknown): FoodSearchPage {
  const obj = record(value, '菜单搜索结果')
  return { items: arrayField(obj, 'items', '菜单搜索结果').map(parseFoodDetail) }
}

function parseFeedbackValue(value: unknown): FeedbackValue {
  if (value === null || value === 'liked' || value === 'disliked') return value
  fail('反馈的 value ')
}

export function parseFoodFeedback(value: unknown): FoodFeedback {
  const obj = record(value, '反馈响应')
  return {
    food_id: stringField(obj, 'food_id', '反馈响应'),
    value: parseFeedbackValue(obj.value),
    updated_at: nullableStringField(obj, 'updated_at', '反馈响应'),
  }
}

export function parseMealChoice(value: unknown): MealChoice {
  const obj = record(value, '用餐选择')
  return {
    choice_id: stringField(obj, 'choice_id', '用餐选择'),
    client_choice_id: stringField(obj, 'client_choice_id', '用餐选择'),
    food_id: stringField(obj, 'food_id', '用餐选择'),
    variant_id: stringField(obj, 'variant_id', '用餐选择'),
    created_at: stringField(obj, 'created_at', '用餐选择'),
  }
}

export function parseChoicePage(value: unknown): ChoicePage {
  const obj = record(value, '用餐选择列表')
  const items = arrayField(obj, 'items', '用餐选择列表').map((raw) => {
    const row = record(raw, '选择')
    return {
      ...parseMealChoice(row),
      food_name: stringField(row, 'food_name', '选择'),
      restaurant_name: stringField(row, 'restaurant_name', '选择'),
      variant_name: nullableStringField(row, 'variant_name', '选择'),
    }
  })
  return { items, next_cursor: nullableStringField(obj, 'next_cursor', '用餐选择列表') }
}
