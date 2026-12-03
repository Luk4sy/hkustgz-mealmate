import { useMemo } from 'react'
import { canGoBackInApp, lastExploreRoute } from '../app/history.ts'
import { href } from '../app/routes.ts'
import type { Dish, Locale, Restaurant } from '../contracts/domain.ts'
import { scheduleText } from '../features/schedule.ts'
import { NotFoundError } from '../adapters/types.ts'
import { useI18n } from '../i18n/I18n.tsx'
import { useAgent } from '../state/AgentProvider.tsx'
import { useLoad } from '../state/useLoad.ts'
import { usePagedList, type PagedLoad } from '../state/usePagedList.ts'
import { catalogErrorText, DemoBadge, EmptyState, ErrorState, LoadingState, OpeningBadge, Price, SkeletonRows } from '../components/common/Bits.tsx'
import { locationText, PagerFooter } from '../components/catalog/CatalogBits.tsx'
import { RestaurantLogo } from '../components/catalog/RestaurantLogo.tsx'
import { Icon } from '../components/common/Icon.tsx'
import { EntityActions } from '../components/catalog/EntityActions.tsx'
import { AddToChatButton } from '../components/recommendation/DishCard.tsx'

export function BackLink(): React.JSX.Element {
  const { t } = useI18n()
  return (
    <a className="back-link" href={href(lastExploreRoute())} onClick={(e) => {
      // Back to the page the user came from (list, filters and scroll intact);
      // opened directly, fall back to the last Explore list of this session.
      if (canGoBackInApp()) { e.preventDefault(); globalThis.history.back() }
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

function MenuSection({ restaurant, menu }: { restaurant: Restaurant; menu: PagedLoad<Dish> }): React.JSX.Element {
  const { t } = useI18n()
  const list = menu.list
  const items = list?.items ?? []
  // Rows arrive sorted by category; group on the accumulated list so pages merge into their group.
  const groups = new Map<string, Dish[]>()
  for (const dish of items) {
    const key = dish.category ?? t('detail.uncategorized')
    groups.set(key, [...(groups.get(key) ?? []), dish])
  }
  const count = list?.total ?? restaurant.dishCount

  return (
    <section className="detail-menu" aria-labelledby="menu-title">
      <h2 id="menu-title" className="section-title">{t('detail.menu')} <span className="muted">· {t('restaurant.dishCount', { count })}</span></h2>
      {menu.status === 'loading' && !list ? <SkeletonRows count={4} /> : null}
      {menu.status === 'error' ? <ErrorState message={t('detail.menuFailed', { error: catalogErrorText(t, menu.error) })} onRetry={menu.reload} /> : null}
      {menu.status === 'ready' && items.length === 0 ? <EmptyState title={t('detail.menuEmpty')} /> : null}
      {Array.from(groups, ([category, dishes]) => (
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
                  {d.variants.length === 0 ? <li><Price value={null} /></li> : d.variants.map(v => (
                    <li key={v.id} className={v.available === false ? 'is-off' : ''}>
                      <span>{v.name ?? t('card.defaultSpec')}</span>
                      <Price value={v.priceYuan} basis={v.priceBasis} />
                      {v.available === false ? <span className="off-tag">{t('card.unavailable')}</span> : null}
                    </li>
                  ))}
                </ul>
                <AddToChatButton entity={{ kind: 'dish', id: d.id, name: d.name, restaurantId: d.restaurantId }} compact />
              </li>
            ))}
          </ul>
        </section>
      ))}
      {list && items.length > 0 ? (
        <PagerFooter shown={items.length} total={list.total} hasMore={list.nextCursor !== null} more={menu.more} moreError={menu.moreError} onMore={menu.loadMore} />
      ) : null}
    </section>
  )
}

const dishId = (d: Dish) => d.id

/** Recorded hours as text: the stored string, else the formatted weekly schedule. */
export function hoursText(r: Restaurant, locale: Locale): string | null {
  return r.hours ?? (r.schedule ? scheduleText(r.schedule, r.closedWeekdays ?? [], locale) : null)
}

export function RestaurantPage({ id }: { id: string }): React.JSX.Element {
  const { t, locale } = useI18n()
  const { adapter } = useAgent()
  // Detail and the first menu page load in parallel. The schedule is evaluated at page load.
  const at = useMemo(() => new Date().toISOString(), [id])
  const load = useLoad(signal => adapter.catalog.getRestaurant(id, at, signal), id)
  const menu = usePagedList<Dish>((cursor, signal) => adapter.catalog.getMenu(id, cursor, signal), id, dishId)
  const scheduled = adapter.mode === 'http'

  if (load.status === 'loading' && !load.data) return <div className="page detail-page"><BackLink /><LoadingState label={t('detail.loading')} /></div>
  if (load.status === 'error' && !load.data) {
    return (
      <div className="page detail-page">
        <BackLink />
        {load.error instanceof NotFoundError
          ? <EmptyState title={t('detail.notFound')} />
          : <ErrorState message={t('detail.failed', { error: catalogErrorText(t, load.error) })} onRetry={load.reload} />}
      </div>
    )
  }
  const r = load.data!
  const location = locationText(t, r)
  const hours = hoursText(r, locale)

  return (
    <div className="page detail-page">
      <BackLink />
      <header className="detail-header">
        <RestaurantLogo restaurantId={r.id} size="lg" />
        <div className="detail-heading">
          <p className="eyebrow-plain">{r.categories.length ? r.categories.join(' / ') : (location ?? t('card.areaUnknown'))}</p>
          <h1 className="detail-title">{r.name} <DemoBadge show={r.demo} /></h1>
          <div className="detail-sub">
            <OpeningBadge status={r.openingStatus} hours={scheduled ? null : r.hours} scheduled={scheduled} />
            <span className={location && r.campus !== 'unknown' ? '' : 'is-unknown'}><Icon name="pin" size={13} /> {location ?? t('card.areaUnknown')}</span>
          </div>
          {r.description ? <p className="detail-lead">{r.description}</p> : null}
        </div>
        <EntityActions entity={{ kind: 'restaurant', id: r.id, name: r.name }} askPrompt={t('detail.askRestaurantPrompt')} askLabel={t('detail.askAboutRestaurant')} />
      </header>

      <div className="detail-layout">
        <MenuSection restaurant={r} menu={menu} />

        <aside className="detail-aside" aria-labelledby="info-title">
          <h2 id="info-title" className="section-title">{t('detail.info')}</h2>
          <dl className="facts">
            <Fact label={t('detail.area')} value={location} />
            <Fact label={t('detail.address')} value={r.address} />
            <Fact label={t('detail.hours')} value={hours} />
            <Fact label={t('detail.dishCount')} value={String(r.dishCount)} />
            {r.categories.length ? <Fact label={t('detail.categories')} value={r.categories.join(' / ')} /> : null}
            {r.priceRange ? <Fact label={t('detail.price')} value={t('restaurant.priceRange', { min: r.priceRange.min, max: r.priceRange.max })} /> : null}
          </dl>
          {scheduled ? <p className="aside-note"><Icon name="info" size={13} /> {t('explore.scheduleNote')}</p> : null}
          {r.demo ? <p className="aside-note"><span className="demo-badge">{t('demo.badge')}</span> {t('demo.bannerDetail')}</p> : null}
        </aside>
      </div>
    </div>
  )
}
