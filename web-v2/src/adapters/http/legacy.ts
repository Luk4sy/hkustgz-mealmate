/**
 * Mapping from the existing (V1) public payloads to the V2 UI contract.
 *
 * These are pure functions with unit tests. They are the intended starting
 * point for a Backend V2 adapter, which the Technical Design says keeps the
 * React-readable SSE events (accepted, progress, text_delta, result, error,
 * done). They are NOT wired to a running backend in this branch.
 */
import type { RunEvent } from '../../contracts/agent.ts'
import type { Dish, DishRecommendation, MatchInfo, ResultBlock } from '../../contracts/domain.ts'
import type { Card, ChatResult, FoodDetail } from '../../types/api.ts'
import { parseCards, parseChatError, parseChatResult } from '../../services/contracts.ts'

export function mapFoodDetail(food: FoodDetail): Dish {
  return {
    id: food.food_id,
    name: food.food_name,
    restaurantId: food.restaurant_id,
    restaurantName: food.restaurant_name,
    area: food.location,
    category: food.category,
    imageUrl: food.image_url,
    tags: food.tags,
    description: null,
    variants: food.variants.map(v => ({ id: v.variant_id, name: v.name, priceYuan: v.price_yuan, available: v.active })),
    demo: false,
  }
}

export function mapCard(card: Card): DishRecommendation {
  const matches: MatchInfo[] = card.annotations.map(label => ({ label, status: 'unknown' }))
  return {
    dish: {
      id: card.food_id,
      name: card.food_name,
      restaurantId: card.restaurant_id ?? '',
      restaurantName: card.restaurant_name,
      area: card.location,
      category: null,
      imageUrl: card.image_url,
      tags: [],
      demo: false,
    },
    variant: { id: card.variant_id, name: card.variant_name, priceYuan: card.price_yuan },
    reason: card.reason,
    matches,
  }
}

export function mapLegacyResult(result: ChatResult, batch: number): ResultBlock[] {
  const blocks: ResultBlock[] = []
  const cards = parseCards(result.cards)
  if (cards.length) blocks.push({ type: 'dishes', batch, items: cards.map(mapCard) })
  const alternatives = parseCards(result.alternatives)
  if (alternatives.length) blocks.push({ type: 'dishes', batch, items: alternatives.map(mapCard) })
  for (const r of result.restaurant_cards ?? []) {
    blocks.push({
      type: 'restaurants',
      items: [{
        restaurant: {
          id: r.restaurant_id, name: r.restaurant_name, area: r.location, address: null, categories: r.categories,
          openingStatus: r.opening_status, hours: r.closes_at ? `– ${r.closes_at}` : null, demo: false,
        },
        reason: null,
        highlights: r.preview.map(c => ({ dishId: c.food_id, name: c.food_name, priceYuan: c.price_yuan })),
        matches: [],
      }],
    })
  }
  for (const warning of result.warnings) blocks.push({ type: 'notice', tone: 'warning', text: warning })
  return blocks
}

/** Maps one V1 SSE event (already JSON-parsed) to V2 run events. */
export function mapLegacyEvent(name: string, data: unknown, batch: number): RunEvent[] {
  const obj = (typeof data === 'object' && data !== null ? data : {}) as Record<string, unknown>
  switch (name) {
    case 'accepted':
      return [{
        type: 'run.accepted',
        runId: String(obj.request_id),
        userMessageId: String(obj.user_message_id),
        assistantMessageId: String(obj.assistant_message_id),
      }]
    case 'progress':
      // V1 progress is free text. Show it as a safe activity summary, never as reasoning.
      return [{ type: 'tool.started', activity: { id: `p:${String(obj.text)}`, label: String(obj.text), status: 'running', detail: null } }]
    case 'text_delta':
      return [{ type: 'text.delta', text: String(obj.text ?? '') }]
    case 'result':
      return mapLegacyResult(parseChatResult(data), batch).map(block => ({ type: 'block', block }))
    case 'error': {
      const error = parseChatError(data)
      return [{ type: 'run.failed', error: { code: error.code, message: error.message, retryable: error.retryable } }]
    }
    case 'done':
      return obj.status === 'completed' ? [{ type: 'run.completed' }] : []
    default:
      return []
  }
}
