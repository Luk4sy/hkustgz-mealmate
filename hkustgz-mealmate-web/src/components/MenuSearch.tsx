import { useRef, useState } from 'react'
import type { FormEvent } from 'react'
import type { Api } from '../services/api.ts'
import type { FoodDetail } from '../types/api.ts'
import { describeError } from '../features/errors.ts'
import { checkBudget, formatPrice, mealSlotTime } from '../features/format.ts'
import type { MealSlot } from '../features/format.ts'
import { useFoodActionsContext } from '../features/useFoodActions.ts'

type SearchState =
  | { status: 'idle' }
  | { status: 'loading' }
  | { status: 'done'; items: FoodDetail[]; summary: string }
  | { status: 'failed'; message: string }

const SLOTS: { value: MealSlot; label: string }[] = [
  { value: 'now', label: '现在' },
  { value: 'breakfast', label: '早餐' },
  { value: 'lunch', label: '午餐' },
  { value: 'dinner', label: '晚餐' },
]

export function MenuSearch({ api, onClose }: { api: Api; onClose: () => void }): React.JSX.Element {
  const actions = useFoodActionsContext()
  const [budget, setBudget] = useState('15')
  const [keyword, setKeyword] = useState('')
  const [slot, setSlot] = useState<MealSlot>('now')
  const [budgetError, setBudgetError] = useState<string | null>(null)
  const [state, setState] = useState<SearchState>({ status: 'idle' })
  const seq = useRef(0)

  async function handleSubmit(event: FormEvent<HTMLFormElement>): Promise<void> {
    event.preventDefault()
    const check = checkBudget(budget)
    if (!check.ok) {
      setBudgetError(check.message)
      return
    }
    setBudgetError(null)
    const id = ++seq.current
    setState({ status: 'loading' })
    try {
      const page = await api.searchFoods({ budgetYuan: check.value, q: keyword, at: mealSlotTime(slot, new Date()) })
      if (id !== seq.current) return
      const slotLabel = SLOTS.find((item) => item.value === slot)?.label ?? ''
      setState({
        status: 'done',
        items: page.items,
        summary: `${slotLabel} · ¥${check.value} 以内${keyword ? ` · “${keyword}”` : ''}`,
      })
    } catch (error) {
      if (id !== seq.current) return
      setState({ status: 'failed', message: describeError(error) })
    }
  }

  return (
    <section className="search">
      <header className="sheet-header">
        <div>
          <p className="eyebrow">公开菜单</p>
          <h2 id="search-title" className="detail-title">搜菜单</h2>
        </div>
        <button type="button" className="icon-button" onClick={onClose} aria-label="关闭搜菜单">
          <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18" stroke="currentColor" strokeWidth="2" strokeLinecap="round" /></svg>
        </button>
      </header>
      <p className="muted small">按营业时段和预算列出当时可点的规格，没有按你的忌口和反馈筛选。需要按个人条件核对的推荐，请在对话里问。</p>

      <form className="search-form" onSubmit={(event) => void handleSubmit(event)} noValidate>
        <label className="field">
          <span>预算上限（元）</span>
          <input
            inputMode="decimal"
            value={budget}
            onChange={(event) => setBudget(event.target.value)}
            aria-invalid={budgetError ? true : undefined}
            aria-describedby={budgetError ? 'budget-error' : undefined}
          />
          {budgetError ? <span className="field-error" id="budget-error">{budgetError}</span> : null}
        </label>
        <label className="field">
          <span>关键词（可选）</span>
          <input value={keyword} onChange={(event) => setKeyword(event.target.value)} placeholder="如 饭、面" />
        </label>
        <fieldset className="field slot-field">
          <legend>时段</legend>
          <div className="segmented">
            {SLOTS.map((item) => (
              <label key={item.value} className={slot === item.value ? 'seg is-on' : 'seg'}>
                <input type="radio" name="slot" value={item.value} checked={slot === item.value} onChange={() => setSlot(item.value)} />
                {item.label}
              </label>
            ))}
          </div>
        </fieldset>
        <button type="submit" className="button primary" disabled={state.status === 'loading'}>
          {state.status === 'loading' ? '查询中…' : '查询'}
        </button>
      </form>

      {state.status === 'failed' ? <p className="alert" role="alert">查询失败：{state.message}</p> : null}
      {state.status === 'done' ? (
        <div className="search-results" aria-live="polite">
          <p className="section-label">{state.summary} · {state.items.length} 道</p>
          {state.items.length === 0 ? (
            <p className="muted">没有符合条件的菜。可以提高预算、换个关键词或时段再查。</p>
          ) : (
            <ul className="menu compact">
              {state.items.map((item) => (
                <li key={item.food_id} className="dish compact">
                  <div className="dish-main">
                    <div className="dish-head">
                      <h3 className="dish-name">{item.food_name}</h3>
                      <span className="dish-leader" aria-hidden="true" />
                      <span className="dish-price">
                        {item.variants.map((variant) => formatPrice(variant.price_yuan, item.currency)).join(' / ') || '价格未知'}
                      </span>
                    </div>
                    <p className="dish-where">
                      <span className="dish-restaurant">{item.restaurant_name ?? '餐厅未知'}</span>
                      {item.category ? <span className="dish-variant">{item.category}</span> : null}
                    </p>
                    <button
                      type="button"
                      className="text-button detail-link"
                      onClick={() => actions.openDetail({ foodId: item.food_id, snapshot: null })}
                    >
                      详情与来源
                    </button>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </div>
      ) : null}
    </section>
  )
}
