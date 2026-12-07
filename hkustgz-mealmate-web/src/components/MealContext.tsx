import { useState } from 'react'
import { BUDGET_STEPS, MEAL_WORDS, campusClock, mealWordAt, preview } from '../features/dining.ts'
import type { MealConditions, MealWord } from '../features/dining.ts'
import { Icon } from './Icon.tsx'

type Panel = 'meal' | 'budget' | null

/**
 * The dining context above the thread. It reads, in order: what the user is
 * about to add, what they said last in this conversation, then the campus
 * clock. Choosing a value only drafts words for the next message; it never
 * changes server state, and the composer shows exactly what will be sent.
 */
export function MealContext({ draft, applied, preferences, disabled, onChange, onOpenProfile }: {
  draft: MealConditions
  applied: MealConditions
  preferences: string | null
  disabled: boolean
  onChange: (next: MealConditions) => void
  onOpenProfile: () => void
}): React.JSX.Element {
  const [panel, setPanel] = useState<Panel>(null)
  const now = new Date()
  const autoMeal = mealWordAt(now)

  const meal = draft.meal ?? applied.meal ?? autoMeal
  const mealNote = draft.meal ? '随下一条发送' : applied.meal ? '你刚才说的' : `校园时间 ${campusClock(now)}`
  const budget = draft.budgetYuan ?? applied.budgetYuan
  const budgetNote = draft.budgetYuan !== undefined ? '随下一条发送' : applied.budgetYuan !== undefined ? '你刚才说的' : '点选或直接说'
  const taste = preview(preferences)

  function toggle(next: Panel): void {
    setPanel((current) => (current === next ? null : next))
  }

  function pickMeal(word: MealWord | undefined): void {
    onChange({ ...draft, meal: word })
    setPanel(null)
  }

  function pickBudget(value: number | undefined): void {
    onChange({ ...draft, budgetYuan: value })
    setPanel(null)
  }

  return (
    <div className="context" role="group" aria-label="这一餐的条件">
      <div className="context-row">
        <button
          type="button"
          className={`context-pill${draft.meal ? ' is-draft' : ''}`}
          aria-expanded={panel === 'meal'}
          aria-controls="context-panel"
          disabled={disabled}
          onClick={() => toggle('meal')}
        >
          <Icon name="clock" size={16} />
          <span className="context-text">
            <span className="context-value">{meal}</span>
            <span className="context-note">{mealNote}</span>
          </span>
        </button>
        <button
          type="button"
          className={`context-pill${draft.budgetYuan !== undefined ? ' is-draft' : ''}${budget === undefined ? ' is-empty' : ''}`}
          aria-expanded={panel === 'budget'}
          aria-controls="context-panel"
          disabled={disabled}
          onClick={() => toggle('budget')}
        >
          <Icon name="wallet" size={16} />
          <span className="context-text">
            <span className="context-value">{budget === undefined ? '预算未说' : `${budget} 元以内`}</span>
            <span className="context-note">{budgetNote}</span>
          </span>
        </button>
        <button type="button" className={`context-pill${taste ? '' : ' is-empty'}`} onClick={onOpenProfile}>
          <Icon name="leaf" size={16} />
          <span className="context-text">
            <span className="context-value">{taste ?? '口味未填写'}</span>
            <span className="context-note">资料里的口味 · 去修改</span>
          </span>
        </button>
      </div>

      {panel ? (
        <div className="context-panel" id="context-panel">
          <p className="context-panel-title">
            {panel === 'meal' ? '这一餐是' : '每道最多花'}
            <span className="muted"> · 会加进下一条消息，发送前可以看到</span>
          </p>
          <div className="chip-row">
            {panel === 'meal' ? (
              <>
                {MEAL_WORDS.map((word) => (
                  <button key={word} type="button" className="chip-button" aria-pressed={draft.meal === word} onClick={() => pickMeal(word)}>
                    {word}{word === autoMeal ? <span className="chip-hint">现在</span> : null}
                  </button>
                ))}
                {draft.meal ? <button type="button" className="chip-button quiet" onClick={() => pickMeal(undefined)}>不加</button> : null}
              </>
            ) : (
              <>
                {BUDGET_STEPS.map((value) => (
                  <button key={value} type="button" className="chip-button" aria-pressed={draft.budgetYuan === value} onClick={() => pickBudget(value)}>
                    ¥{value} 以内
                  </button>
                ))}
                {draft.budgetYuan !== undefined ? <button type="button" className="chip-button quiet" onClick={() => pickBudget(undefined)}>不加</button> : null}
              </>
            )}
          </div>
        </div>
      ) : null}
    </div>
  )
}
