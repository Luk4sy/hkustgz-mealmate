import { href } from '../app/routes.ts'
import type { Dish } from '../contracts/domain.ts'
import { NotFoundError } from '../adapters/types.ts'
import { useI18n } from '../i18n/I18n.tsx'
import { useAgent } from '../state/AgentProvider.tsx'
import { errorText, useLoad } from '../state/useLoad.ts'
import { DemoBadge, EmptyState, ErrorState, LoadingState, OpeningBadge, Price } from '../components/common/Bits.tsx'
import { Icon } from '../components/common/Icon.tsx'
import { EntityActions } from '../components/catalog/EntityActions.tsx'
import { AddToChatButton } from '../components/recommendation/DishCard.tsx'

export function BackLink(): React.JSX.Element {
  const { t } = useI18n()
  return (
    <a className="back-link" href={href({ name: 'explore', tab: 'restaurants', q: '', category: null })} onClick={(e) => {
      if (globalThis.history.length > 1) { e.preventDefault(); globalThis.history.back() }
    }}>
      <Icon name="back" size={15} /> {t('detail.back')}
    </a>
  )
}

export function Fact({ label, value }: { label: string; value: React.ReactNode | null }): React.JSX.Element {
  const { t } = useI18n()
  return (
    <div className="fact">
      <dt>{label}</dt>
      <dd className={value === null ? 'is-unknown' : ''}>{value ?? t('detail.none')}</dd>
    </div>
  )
}

export function RestaurantPage({ id }: { id: string }): React.JSX.Element {
  const { t } = useI18n()
  const { adapter } = useAgent()
  const load = useLoad(signal => adapter.catalog.getRestaurant(id, signal), id)

  if (load.status === 'loading' && !load.data) return <div className="page detail-page"><BackLink /><LoadingState label={t('detail.loading')} /></div>
  if (load.status === 'error' && !load.data) {
    return (
      <div className="page detail-page">
        <BackLink />
        {load.error instanceof NotFoundError
          ? <EmptyState title={t('detail.notFound')} />
          : <ErrorState message={t('detail.failed', { error: errorText(load.error) })} onRetry={load.reload} />}
      </div>
    )
  }
  const { restaurant: r, menu } = load.data!
  const groups = new Map<string, Dish[]>()
  for (const dish of menu) {
    const key = dish.category ?? t('detail.none')
    groups.set(key, [...(groups.get(key) ?? []), dish])
  }

  return (
    <div className="page detail-page">
      <BackLink />
      <header className="detail-header">
        <div className="detail-heading">
          <p className="eyebrow-plain"><Icon name="store" size={14} /> {r.categories.join(' / ')}</p>
          <h1 className="detail-title">{r.name} <DemoBadge show={r.demo} /></h1>
          <div className="detail-sub">
            <OpeningBadge status={r.openingStatus} hours={r.hours} />
            <span className={r.area ? '' : 'is-unknown'}><Icon name="pin" size={13} /> {r.area ?? t('card.areaUnknown')}</span>
          </div>
          {r.description ? <p className="detail-lead">{r.description}</p> : null}
        </div>
        <EntityActions entity={{ kind: 'restaurant', id: r.id, name: r.name }} askPrompt={t('detail.askRestaurantPrompt')} askLabel={t('detail.askAboutRestaurant')} />
      </header>

      <div className="detail-layout">
        <section className="detail-menu" aria-labelledby="menu-title">
          <h2 id="menu-title" className="section-title">{t('detail.menu')} <span className="muted">· {t('restaurant.dishCount', { count: menu.length })}</span></h2>
          {menu.length === 0 ? <EmptyState title={t('detail.menuEmpty')} /> : Array.from(groups, ([category, dishes]) => (
            <section key={category} className="menu-group" aria-label={category}>
              <h3 className="menu-group-title">{category}</h3>
              <ul className="menu-items">
                {dishes.map(d => (
                  <li key={d.id} className="menu-item-row">
                    <div className="menu-item-main">
                      <a className="menu-item-name" href={href({ name: 'dish', id: d.id })}>{d.name}</a>
                      {d.tags.length ? <span className="menu-item-tags">{d.tags.join(' · ')}</span> : null}
                    </div>
                    <ul className="variant-list">
                      {d.variants.map(v => (
                        <li key={v.id} className={v.available ? '' : 'is-off'}>
                          <span>{v.name ?? t('card.defaultSpec')}</span>
                          <Price value={v.priceYuan} />
                          {!v.available ? <span className="off-tag">{t('card.unavailable')}</span> : null}
                        </li>
                      ))}
                    </ul>
                    <AddToChatButton entity={{ kind: 'dish', id: d.id, name: d.name, restaurantId: d.restaurantId }} compact />
                  </li>
                ))}
              </ul>
            </section>
          ))}
        </section>

        <aside className="detail-aside" aria-labelledby="info-title">
          <h2 id="info-title" className="section-title">{t('detail.info')}</h2>
          <dl className="facts">
            <Fact label={t('detail.area')} value={r.area} />
            <Fact label={t('detail.address')} value={r.address} />
            <Fact label={t('detail.hours')} value={r.hours} />
            <Fact label={t('detail.categories')} value={r.categories.length ? r.categories.join(' / ') : null} />
            <Fact label={t('detail.price')} value={r.priceRange ? t('restaurant.priceRange', { min: r.priceRange.min, max: r.priceRange.max }) : null} />
          </dl>
          {r.demo ? <p className="aside-note"><span className="demo-badge">{t('demo.badge')}</span> {t('demo.bannerDetail')}</p> : null}
        </aside>
      </div>
    </div>
  )
}
