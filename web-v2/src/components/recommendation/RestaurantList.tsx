import { useEffect, useId, useState } from 'react'
import { href } from '../../app/routes.ts'
import type { Restaurant, RestaurantRecommendation, RestaurantSummary } from '../../contracts/domain.ts'
import { catalogRestaurant } from '../../features/catalogLookup.ts'
import { hoursText } from '../../features/schedule.ts'
import { useAgent } from '../../state/AgentProvider.tsx'
import { useI18n } from '../../i18n/I18n.tsx'
import { DemoBadge, OpeningBadge, Price } from '../common/Bits.tsx'
import { Icon } from '../common/Icon.tsx'
import { RestaurantLogo } from '../catalog/RestaurantLogo.tsx'
import { AddToChatButton, MatchList } from './DishCard.tsx'

/**
 * Chat results carry at most a computed `hours_state`. The recorded weekly
 * hours come from the restaurant's current Catalog record, looked up by its
 * stable ID. A failed lookup leaves the card as it was.
 */
function useRecordedHours(r: RestaurantSummary): string | null {
  const { adapter } = useAgent()
  const { locale } = useI18n()
  const [record, setRecord] = useState<Restaurant | null>(null)
  const needed = r.hours === null
  useEffect(() => {
    if (!needed) return
    let live = true
    catalogRestaurant(adapter.catalog, r.id).then(found => { if (live) setRecord(found) }, () => { /* keep the card as returned */ })
    return () => { live = false }
  }, [adapter.catalog, r.id, needed])
  return record?.id === r.id ? hoursText(record, locale) : null
}

export function RestaurantRow({ item, rank, historical = false }: { item: RestaurantRecommendation; rank: number; historical?: boolean }): React.JSX.Element {
  const { t } = useI18n()
  const r = item.restaurant
  const titleId = useId()
  const { adapter } = useAgent()
  const scheduled = adapter.mode === 'http'
  const recorded = useRecordedHours(r)
  return (
    <li className="restaurant-row" aria-labelledby={titleId}>
      <span className="restaurant-rank" aria-hidden="true">{rank}</span>
      <div className="restaurant-main">
        <header className="restaurant-head">
          <RestaurantLogo restaurantId={r.id} size="sm" />
          <h3 id={titleId} className="restaurant-name"><a href={href({ name: 'restaurant', id: r.id })}>{r.name}</a></h3>
          <DemoBadge show={r.demo} />
          {/* Without a computed state, the recorded hours below speak for themselves. */}
          {r.openingStatus === 'unknown' && recorded ? null : <OpeningBadge status={r.openingStatus} hours={r.hours} scheduled={scheduled} />}
        </header>
        <p className="restaurant-meta">
          <Icon name="pin" size={13} />
          <span className={r.area ? '' : 'is-unknown'}>{r.area ?? r.address ?? t('card.areaUnknown')}</span>
          {r.categories.length ? <><span className="dot" aria-hidden="true">·</span><span>{r.categories.join(' / ')}</span></> : null}
          {!r.hours && !scheduled ? <><span className="dot" aria-hidden="true">·</span><span className="is-unknown">{t('restaurant.hoursUnknown')}</span></> : null}
        </p>
        {recorded ? (
          <p className="restaurant-hours" title={t('restaurant.recordedHoursNote')}>
            <Icon name="clock" size={13} />
            <span className="restaurant-hours-label">{t('restaurant.recordedHours')}</span>
            <span>{recorded}</span>
            {historical ? <span className="restaurant-hours-source">{t('restaurant.currentCatalog')}</span> : null}
          </p>
        ) : null}
        {item.reason ? <p className="restaurant-reason">{item.reason}</p> : null}
        <div className="restaurant-highlights">
          <p className="mini-label">{t('restaurant.highlights')}</p>
          {item.highlights.length ? (
            <ul>
              {item.highlights.map(h => (
                <li key={h.dishId}>
                  <a href={href({ name: 'dish', id: h.dishId })}>{h.name}</a>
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

export function RestaurantList({ items, alternative, historical }: { items: RestaurantRecommendation[]; alternative?: true; historical?: boolean }): React.JSX.Element {
  const { t } = useI18n()
  return (
    <section className="block block-restaurants">
      {alternative ? <p className="block-label">{t('card.alternatives')}</p> : null}
      <ol className="restaurant-list">
        {items.map((item, i) => <RestaurantRow key={item.restaurant.id} item={item} rank={i + 1} historical={historical} />)}
      </ol>
    </section>
  )
}
