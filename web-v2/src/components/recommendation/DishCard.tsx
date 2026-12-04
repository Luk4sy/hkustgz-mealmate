import { useId } from 'react'
import { href } from '../../app/routes.ts'
import { entityKey } from '../../contracts/domain.ts'
import type { DishRecommendation, EntityRef, MatchInfo } from '../../contracts/domain.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import { useAgent } from '../../state/AgentProvider.tsx'
import { DemoBadge, DishThumb, Price } from '../common/Bits.tsx'
import { Icon } from '../common/Icon.tsx'

export function MatchList({ matches }: { matches: MatchInfo[] }): React.JSX.Element | null {
  const { t } = useI18n()
  if (matches.length === 0) return null
  return (
    <ul className="matches" aria-label={t('card.matches')}>
      {matches.map((m, i) => (
        <li key={`${m.label}-${i}`} className={`match is-${m.status}`}>
          <Icon name={m.status === 'met' ? 'check' : m.status === 'unmet' ? 'close' : 'question'} size={12} />
          <span>{m.label}</span>
          <span className="sr-only">（{t(`card.match.${m.status}`)}）</span>
        </li>
      ))}
    </ul>
  )
}

/** Adds an entity to the composer of the current conversation. */
export function AddToChatButton({ entity, compact = false }: { entity: EntityRef; compact?: boolean }): React.JSX.Element {
  const { t } = useI18n()
  const { state, actions } = useAgent()
  const added = state.draftContext.some(r => entityKey(r) === entityKey(entity))
  return (
    <button
      type="button"
      className={`btn btn-quiet btn-sm${added ? ' is-added' : ''}`}
      aria-pressed={added}
      onClick={() => added ? actions.removeContext(entityKey(entity)) : actions.addContext(entity)}
    >
      <Icon name={added ? 'check' : 'plus'} size={14} />
      {compact ? <span className="sr-only">{added ? t('card.added') : t('card.addToChat')}</span> : <span>{added ? t('card.added') : t('card.addToChat')}</span>}
    </button>
  )
}

export function DishCard({ item, rank }: { item: DishRecommendation; rank?: number }): React.JSX.Element {
  const { t } = useI18n()
  const { adapter } = useAgent()
  const { dish, variant } = item
  const ref: EntityRef = { kind: 'dish', id: dish.id, name: dish.name, restaurantId: dish.restaurantId, variantId: variant?.id }
  const titleId = useId()
  // Stable IDs only: the recommended specification is preselected on the detail page.
  const detail = href({ name: 'dish', id: dish.id, ...(variant && { variantId: variant.id }) })
  return (
    <article className="dish-card" aria-labelledby={titleId} data-food-id={dish.id} data-variant-id={variant?.id}>
      {/* The photo repeats the name link for pointer users; keyboard and screen readers use the name. */}
      <a className="dish-card-media" href={detail} tabIndex={-1} aria-hidden="true">
        <DishThumb name={dish.name} imageUrl={dish.imageUrl} size="chat" />
        {rank !== undefined ? <span className="dish-rank">{rank}</span> : null}
      </a>
      <div className="dish-card-body">
        <header className="dish-card-head">
          <h3 id={titleId} className="dish-name">
            <a href={detail}>{dish.name}</a>
          </h3>
          <DemoBadge show={dish.demo} />
        </header>
        <p className="dish-place">
          {dish.restaurantName
            ? <a className="dish-place-link" href={href({ name: 'restaurant', id: dish.restaurantId })}>{dish.restaurantName}</a>
            : <span>{t('card.restaurantUnknown')}</span>}
          <span className="dot" aria-hidden="true">·</span>
          <span className={dish.area ? '' : 'is-unknown'}>{dish.area ?? t('card.areaUnknown')}</span>
        </p>
        <div className="dish-spec">
          <span className="spec">{variant ? (variant.name ?? t('card.defaultSpec')) : t('card.defaultSpec')}</span>
          <Price value={variant?.priceYuan ?? null} />
        </div>
        {item.reason ? <p className="dish-reason">{item.reason}</p> : null}
        <MatchList matches={item.matches} />
      </div>
      {adapter.mode === 'demo' ? <footer className="dish-card-foot">
        <AddToChatButton entity={ref} />
        <a className="btn btn-link btn-sm" href={detail}>
          {t('card.details')} <Icon name="chevron" size={13} />
        </a>
      </footer> : null}
    </article>
  )
}

export function DishBatch({ items, batch, alternative }: { items: DishRecommendation[]; batch: number; alternative?: true }): React.JSX.Element {
  const { t } = useI18n()
  const count = t('card.dishes', { count: items.length })
  const label = alternative ? t('card.alternatives')
    : items.some(item => item.dish.demo) ? `${t('card.batch', { n: batch })} · ${count}` : count
  return (
    <section className="block block-dishes" aria-label={label}>
      <p className="block-label">{label}</p>
      <div className={`dish-grid n-${Math.min(items.length, 3)}`}>
        {items.map((item, i) => <DishCard key={`${item.dish.id}:${item.variant?.id ?? ''}`} item={item} rank={i + 1} />)}
      </div>
    </section>
  )
}
