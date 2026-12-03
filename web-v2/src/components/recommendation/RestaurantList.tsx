import { useId } from 'react'
import { href } from '../../app/routes.ts'
import type { RestaurantRecommendation } from '../../contracts/domain.ts'
import { useAgent } from '../../state/AgentProvider.tsx'
import { useI18n } from '../../i18n/I18n.tsx'
import { DemoBadge, OpeningBadge, Price } from '../common/Bits.tsx'
import { Icon } from '../common/Icon.tsx'
import { RestaurantLogo } from '../catalog/RestaurantLogo.tsx'
import { AddToChatButton, MatchList } from './DishCard.tsx'

export function RestaurantRow({ item, rank }: { item: RestaurantRecommendation; rank: number }): React.JSX.Element {
  const { t } = useI18n()
  const r = item.restaurant
  const titleId = useId()
  const { adapter } = useAgent()
  const scheduled = adapter.mode === 'http'
  return (
    <li className="restaurant-row" aria-labelledby={titleId}>
      <span className="restaurant-rank" aria-hidden="true">{rank}</span>
      <div className="restaurant-main">
        <header className="restaurant-head">
          <RestaurantLogo restaurantId={r.id} size="sm" />
          <h3 id={titleId} className="restaurant-name">{adapter.mode === 'demo' ? <a href={href({ name: 'restaurant', id: r.id })}>{r.name}</a> : r.name}</h3>
          <DemoBadge show={r.demo} />
          <OpeningBadge status={r.openingStatus} hours={r.hours} scheduled={scheduled} />
        </header>
        <p className="restaurant-meta">
          <Icon name="pin" size={13} />
          <span className={r.area ? '' : 'is-unknown'}>{r.area ?? r.address ?? t('card.areaUnknown')}</span>
          {r.categories.length ? <><span className="dot" aria-hidden="true">·</span><span>{r.categories.join(' / ')}</span></> : null}
          {!r.hours && !scheduled ? <><span className="dot" aria-hidden="true">·</span><span className="is-unknown">{t('restaurant.hoursUnknown')}</span></> : null}
        </p>
        {item.reason ? <p className="restaurant-reason">{item.reason}</p> : null}
        <div className="restaurant-highlights">
          <p className="mini-label">{t('restaurant.highlights')}</p>
          {item.highlights.length ? (
            <ul>
              {item.highlights.map(h => (
                <li key={h.dishId}>
                  {adapter.mode === 'demo' ? <a href={href({ name: 'dish', id: h.dishId })}>{h.name}</a> : h.name}
                  <Price value={h.priceYuan} />
                </li>
              ))}
            </ul>
          ) : <p className="muted small">{t('restaurant.noHighlights')}</p>}
        </div>
        <MatchList matches={item.matches} />
      </div>
      {adapter.mode === 'demo' ? <div className="restaurant-actions">
        <a className="btn btn-ghost btn-sm" href={href({ name: 'restaurant', id: r.id })}>{t('restaurant.menu')}</a>
        <AddToChatButton entity={{ kind: 'restaurant', id: r.id, name: r.name }} />
      </div> : null}
    </li>
  )
}

export function RestaurantList({ items, alternative }: { items: RestaurantRecommendation[]; alternative?: true }): React.JSX.Element {
  const { t } = useI18n()
  return (
    <section className="block block-restaurants">
      {alternative ? <p className="block-label">{t('card.alternatives')}</p> : null}
      <ol className="restaurant-list">
        {items.map((item, i) => <RestaurantRow key={item.restaurant.id} item={item} rank={i + 1} />)}
      </ol>
    </section>
  )
}
