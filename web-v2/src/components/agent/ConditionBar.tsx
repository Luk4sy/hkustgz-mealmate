import { useState } from 'react'
import type { Condition } from '../../contracts/domain.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import type { Translate } from '../../i18n/I18n.tsx'
import { tasteLabel } from '../../i18n/messages.ts'
import type { Locale } from '../../contracts/domain.ts'
import { Icon } from '../common/Icon.tsx'
import type { IconName } from '../common/Icon.tsx'

const ICONS: Record<Condition['key'], IconName> = { meal: 'clock', budget: 'wallet', taste: 'leaf', avoid: 'ban', area: 'pin' }
const MEALS = ['breakfast', 'lunch', 'dinner', 'late'] as const
const BUDGETS = [15, 20, 30]

export function conditionLabel(t: Translate, c: Condition, locale: Locale = 'zh'): string {
  switch (c.key) {
    case 'meal':
      return (MEALS as readonly string[]).includes(c.value) ? t(`cond.meal.${c.value as typeof MEALS[number]}`) : c.value
    case 'budget':
      return t('cond.budget', { n: c.value })
    case 'avoid':
      return t('cond.avoid', { value: tasteLabel(c.value, locale) })
    default:
      return tasteLabel(c.value, locale)
  }
}

/** What the user could say to change one condition. Each option is a plain message. */
function optionsFor(t: Translate, c: Condition, locale: Locale): string[] {
  switch (c.key) {
    case 'budget':
      return BUDGETS.filter(n => String(n) !== c.value).map(n => t('cond.changeBudget', { n }))
    case 'meal':
      return MEALS.filter(m => m !== c.value).map(m => t('cond.changeMeal', { meal: t(`cond.meal.${m}`) }))
    case 'taste':
      return [t('cond.clearTaste', { value: tasteLabel(c.value, locale) })]
    case 'avoid':
      return [t('cond.clearAvoid', { value: tasteLabel(c.value, locale) })]
    case 'area':
      return []
  }
}

/**
 * The conditions the assistant is working with. Changing one sends a normal
 * follow-up message; there is no hidden form state.
 */
export function ConditionBar({ conditions, disabled, onSay }: {
  conditions: Condition[]
  disabled: boolean
  onSay: (text: string) => void
}): React.JSX.Element {
  const { t, locale } = useI18n()
  const [open, setOpen] = useState<string | null>(null)
  const openCondition = conditions.find(c => `${c.key}:${c.value}` === open)
  const options = openCondition ? optionsFor(t, openCondition, locale) : []

  return (
    <div className="conditions">
      <span className="conditions-label">{t('agent.conditions')}</span>
      {conditions.length === 0 ? <span className="conditions-empty">{t('agent.noConditions')}</span> : (
        <ul className="condition-list">
          {conditions.map(c => {
            const key = `${c.key}:${c.value}`
            const hasOptions = optionsFor(t, c, locale).length > 0
            return (
              <li key={key}>
                <button
                  type="button"
                  className={`condition kind-${c.key}${open === key ? ' is-open' : ''}`}
                  disabled={disabled || !hasOptions}
                  aria-expanded={hasOptions ? open === key : undefined}
                  onClick={() => setOpen(v => v === key ? null : key)}
                >
                  <Icon name={ICONS[c.key]} size={13} />
                  <span>{conditionLabel(t, c, locale)}</span>
                </button>
              </li>
            )
          })}
        </ul>
      )}
      {openCondition && options.length > 0 ? (
        <div className="condition-options" role="group" aria-label={t('cond.options')}>
          {options.map(text => (
            <button key={text} type="button" className="suggestion" disabled={disabled} onClick={() => { setOpen(null); onSay(text) }}>{text}</button>
          ))}
        </div>
      ) : null}
    </div>
  )
}
