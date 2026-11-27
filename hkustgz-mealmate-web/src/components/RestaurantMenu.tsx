import { useEffect, useState } from 'react'
import type { Api } from '../services/api.ts'
import type { CardRef, FoodDetail, RestaurantCard } from '../types/api.ts'
import { formatPrice } from '../features/format.ts'
import { describeError } from '../features/errors.ts'
import { Sheet } from './Sheet.tsx'

export type AskCard = (ref: CardRef, name: string) => void

export function RestaurantMenu({ api, restaurant, messageId, onAsk, close }: {
  api: Api
  restaurant: RestaurantCard
  messageId: string | null
  onAsk: AskCard
  close: () => void
}) {
  const [items, setItems] = useState<FoodDetail[] | null>(null)
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    setError('')
    api.getRestaurantMenu(restaurant.restaurant_id, controller.signal).then(rows => {
      if (!controller.signal.aborted) setItems(rows)
    }).catch(e => { if (!controller.signal.aborted) setError(describeError(e)) })
    return () => controller.abort()
  }, [api, restaurant.restaurant_id, attempt])

  const groups = new Map<string, FoodDetail[]>()
  for (const item of items ?? []) {
    const category = item.category || '未分类'
    const group = groups.get(category) ?? []
    group.push(item)
    groups.set(category, group)
  }
  return <Sheet open labelledBy="full-menu-title" onClose={close}>
    <h2 id="full-menu-title">{restaurant.restaurant_name} · 完整菜单</h2>
    <button type="button" className="text-button" onClick={close}>关闭菜单</button>
    {error ? <p role="alert">{error} <button type="button" onClick={() => setAttempt(n => n+1)}>重试</button></p>
      : items === null ? <p role="status">正在读取菜单…</p> : !items.length && <p>这家店暂未收录菜品。</p>}
    {Array.from(groups, ([category, foods]) => <section key={category}>
      <h3>{category}</h3>
      <ul>{foods.map(food => <li key={food.food_id}><strong>{food.food_name}</strong>
        {food.variants.map(v => <div key={v.variant_id}>{v.name} {formatPrice(v.price_yuan, food.currency)}{' '}
          {messageId && <button className="text-button" type="button" onClick={() => {
            close()
            onAsk({message_id: messageId, restaurant_id: food.restaurant_id, food_id: food.food_id, variant_id: v.variant_id}, food.food_name)
          }}>问问这道菜</button>}
        </div>)}
      </li>)}</ul>
    </section>)}
  </Sheet>
}
