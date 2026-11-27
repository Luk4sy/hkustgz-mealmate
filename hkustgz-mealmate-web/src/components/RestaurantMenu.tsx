import { useEffect, useState } from 'react'
import type { Api } from '../services/api.ts'
import type { CardRef, FoodDetail, RestaurantCard } from '../types/api.ts'
import { formatPrice } from '../features/format.ts'
import { describeError } from '../features/errors.ts'
import { Sheet } from './Sheet.tsx'
import { Icon } from './Icon.tsx'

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
    <article className="detail full-menu">
      <header className="sheet-header">
        <div>
          <p className="eyebrow">完整菜单 · 当前收录</p>
          <h2 id="full-menu-title" className="detail-title">{restaurant.restaurant_name}</h2>
          <p className="muted small">{restaurant.location ?? '位置未记录'}</p>
        </div>
        <button type="button" className="icon-button" onClick={close} aria-label="关闭菜单"><Icon name="close" /></button>
      </header>
      {error ? (
        <div className="alert" role="alert">
          <p>{error}</p>
          <button type="button" className="button secondary small" onClick={() => setAttempt(n => n + 1)}>重试</button>
        </div>
      ) : items === null ? <p className="muted" role="status">正在读取菜单…</p> : !items.length ? <p className="muted">这家店暂未收录菜品。</p> : null}
      {Array.from(groups, ([category, foods]) => (
        <section key={category} className="menu-group" aria-label={category}>
          <h3 className="section-label">{category} · {foods.length}</h3>
          <ul className="menu-list">
            {foods.map(food => (
              <li key={food.food_id} className="menu-item">
                <p className="menu-item-name">{food.food_name}</p>
                <ul className="menu-variants">
                  {food.variants.map(v => (
                    <li key={v.variant_id} className="menu-variant">
                      <span className="menu-variant-name">{v.name ?? '默认规格'}</span>
                      <span className={v.price_yuan === null ? 'dish-price unknown' : 'dish-price'}>{formatPrice(v.price_yuan, food.currency)}</span>
                      {messageId ? (
                        <button className="tool-button" type="button" onClick={() => {
                          close()
                          onAsk({ message_id: messageId, restaurant_id: food.restaurant_id, food_id: food.food_id, variant_id: v.variant_id }, food.food_name)
                        }}><Icon name="chat" size={15} /> 问问这道菜</button>
                      ) : null}
                    </li>
                  ))}
                </ul>
              </li>
            ))}
          </ul>
        </section>
      ))}
    </article>
  </Sheet>
}
