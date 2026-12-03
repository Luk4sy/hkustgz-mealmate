import { useEffect, useMemo, useState } from 'react'
import { rememberExplore } from '../app/history.ts'
import { CAMPUS_SCOPES, exploreRoute, href, navigate } from '../app/routes.ts'
import type { ExploreQuery, ExploreTab } from '../app/routes.ts'
import type { Dish, Restaurant } from '../contracts/domain.ts'
import { lowestKnownPriceOf } from '../features/catalogFormat.ts'
import { createListCache } from '../features/listCache.ts'
import type { PagedList } from '../features/paging.ts'
import { useI18n } from '../i18n/I18n.tsx'
import type { Translate } from '../i18n/I18n.tsx'
import { useAgent } from '../state/AgentProvider.tsx'
import { useLoad } from '../state/useLoad.ts'
import { usePagedList } from '../state/usePagedList.ts'
import { catalogErrorText, DemoBadge, DishThumb, EmptyState, ErrorState, OpeningBadge, Price } from '../components/common/Bits.tsx'
import { locationText, PagerFooter } from '../components/catalog/CatalogBits.tsx'
import { RestaurantLogo } from '../components/catalog/RestaurantLogo.tsx'
import { Icon } from '../components/common/Icon.tsx'
import { AddToChatButton } from '../components/recommendation/DishCard.tsx'

const PRICE_STEPS = [15, 20, 30]

type Item = Restaurant | Dish

/**
 * Lists already loaded in this session, per query, with the reference time
 * their pages were evaluated at. Returning to a list shows the same pages.
 */
const listCache = createListCache<{ list: PagedList<Item>; at: string }>({ ttlMs: 10 * 60_000, max: 12 })

function RestaurantCard({ r, scheduled }: { r: Restaurant; scheduled: boolean }): React.JSX.Element {
  const { t } = useI18n()
  const location = locationText(t, r)
  return (
    <li className="r-card">
      <a className="r-card-link" href={href({ name: 'restaurant', id: r.id })}>
        <span className="r-card-head">
          <RestaurantLogo restaurantId={r.id} />
          <span className="r-card-title">{r.name} <DemoBadge show={r.demo} /></span>
        </span>
        <span className="r-card-place">
          <Icon name="pin" size={14} />
          <span className={location && r.campus !== 'unknown' ? 'r-card-campus' : 'is-unknown'}>{location ?? t('card.areaUnknown')}</span>
          {r.area === null ? (
            <span className={r.address ? 'r-card-address' : 'is-unknown'} title={r.address ?? undefined}>{r.address ?? t('restaurant.addressUnknown')}</span>
          ) : null}
        </span>
        {r.categories.length ? <span className="r-card-cats">{r.categories.join(' / ')}</span> : null}
        <span className="r-card-foot">
          <OpeningBadge status={r.openingStatus} scheduled={scheduled} />
          <span className="r-card-count">{t('restaurant.dishCount', { count: r.dishCount })}</span>
          {r.priceRange ? <span className="r-card-range">{t('restaurant.priceRange', { min: r.priceRange.min, max: r.priceRange.max })}</span> : null}
        </span>
      </a>
      <span className="card-action"><AddToChatButton entity={{ kind: 'restaurant', id: r.id, name: r.name }} compact /></span>
    </li>
  )
}

function DishCardTile({ d }: { d: Dish }): React.JSX.Element {
  const { t } = useI18n()
  const specs = d.variants.length
  return (
    <li className="d-card">
      <a className="d-card-link" href={href({ name: 'dish', id: d.id })}>
        <span className="d-card-media"><DishThumb name={d.name} imageUrl={d.imageUrl} size="card" /></span>
        <span className="d-card-body">
          <span className="d-card-title">{d.name} <DemoBadge show={d.demo} /></span>
          <span className="d-card-rest">{d.restaurantName ?? t('card.restaurantUnknown')}{d.area ? ` · ${d.area}` : ''}</span>
          <span className="d-card-foot">
            {d.price !== undefined
              ? <Price value={d.price?.yuan ?? null} basis={d.price?.basis ?? null} className="d-card-price" />
              : <Price value={lowestKnownPriceOf(d)} className="d-card-price" />}
            <span className="d-card-tags">
              {specs > 1 ? <span>{t('explore.specCount', { count: specs })}</span> : null}
              {d.category ? <span>{d.category}</span> : null}
            </span>
          </span>
        </span>
      </a>
      <span className="card-action"><AddToChatButton entity={{ kind: 'dish', id: d.id, name: d.name, restaurantId: d.restaurantId }} compact /></span>
    </li>
  )
}

function SkeletonCards({ tab, count }: { tab: ExploreTab; count: number }): React.JSX.Element {
  return (
    <ul className={tab === 'dishes' ? 'd-grid' : 'r-grid'} aria-hidden="true">
      {Array.from({ length: count }, (_, i) => (
        <li key={i} className={`${tab === 'dishes' ? 'd-card' : 'r-card'} is-skeleton`}>
          {tab === 'dishes' ? <span className="sk sk-media" /> : null}
          <span className="sk sk-line" />
          <span className="sk sk-line is-short" />
        </li>
      ))}
    </ul>
  )
}

/** The filters that apply to the current tab; the others stay in the URL for when the user switches back. */
function effective(query: ExploreQuery): ExploreQuery {
  return query.tab === 'restaurants'
    ? { ...query, maxPrice: null }
    : { ...query, campus: null, openOnly: false }
}

const idOf = (item: Item) => item.id

function ExploreResults({ query, go, onClear }: {
  query: ExploreQuery
  go: (next: Partial<ExploreQuery>) => void
  onClear: () => void
}): React.JSX.Element {
  const { t } = useI18n()
  const { adapter } = useAgent()
  const tab = query.tab
  const key = `${adapter.mode}|${JSON.stringify(effective(query))}`
  // One reference time per query, so every page evaluates the same schedule;
  // a restored list keeps the time its pages were loaded with.
  const at = useMemo(() => listCache.get(key)?.at ?? new Date().toISOString(), [key])
  const results = usePagedList<Item>((cursor, signal) => tab === 'restaurants'
    ? adapter.catalog.searchRestaurants({
      text: query.q, category: query.category ?? undefined, campus: query.campus ?? undefined, at, openOnly: query.openOnly,
    }, cursor, signal)
    : adapter.catalog.searchDishes({
      text: query.q, category: query.category ?? undefined, maxPriceYuan: query.maxPrice ?? undefined,
    }, cursor, signal), key, idOf, {
    restore: k => listCache.get(k)?.list ?? null,
    onChange: (k, list) => listCache.set(k, { list, at }),
  })
  const list = results.list
  const items = list?.items ?? []
  const ready = results.status === 'ready' && list !== null
  const scheduled = adapter.mode === 'http'
  const filtered = isFiltered(query)
  return (
    <>
      <div className="results-head">
        <p className="results-count" aria-live="polite">
          {ready ? t(tab === 'restaurants' ? 'explore.totalRestaurants' : 'explore.totalDishes', { total: list.total }) : '\u00a0'}
        </p>
        <ActiveFilters query={query} scheduled={scheduled} go={go} onClear={onClear} />
      </div>
      {results.status === 'error' ? <ErrorState message={t('explore.failed', { error: catalogErrorText(t, results.error) })} onRetry={results.reload} /> : null}
      {results.status === 'loading' && !list ? <SkeletonCards tab={tab} count={tab === 'dishes' ? 8 : 6} /> : null}
      {ready && items.length === 0 ? (
        <EmptyState title={t('explore.empty')}>
          {filtered ? <button type="button" className="btn btn-ghost btn-sm" onClick={onClear}>{t('explore.clear')}</button> : null}
        </EmptyState>
      ) : null}
      {items.length > 0 ? (
        <ul className={`${tab === 'dishes' ? 'd-grid' : 'r-grid'}${results.stale ? ' is-stale' : ''}`} aria-busy={results.status === 'loading'}>
          {tab === 'restaurants'
            ? (items as Restaurant[]).map(r => <RestaurantCard key={r.id} r={r} scheduled={scheduled} />)
            : (items as Dish[]).map(d => <DishCardTile key={d.id} d={d} />)}
        </ul>
      ) : null}
      {ready && items.length > 0 ? (
        <PagerFooter shown={items.length} total={list.total} hasMore={list.nextCursor !== null} more={results.more} moreError={results.moreError} onMore={results.loadMore} />
      ) : null}
    </>
  )
}

function isFiltered(query: ExploreQuery): boolean {
  const q = effective(query)
  return Boolean(q.q || q.category || q.campus || q.openOnly || q.maxPrice !== null)
}

function priceLabel(t: Translate, n: number): string {
  return t('explore.priceUnder', { n: Number.isInteger(n) ? n : n.toFixed(2) })
}

/** The conditions now applied to the list, each removable on its own. */
function ActiveFilters({ query, scheduled, go, onClear }: {
  query: ExploreQuery
  scheduled: boolean
  go: (next: Partial<ExploreQuery>) => void
  onClear: () => void
}): React.JSX.Element | null {
  const { t } = useI18n()
  const q = effective(query)
  const chips: Array<{ label: string; remove: Partial<ExploreQuery> }> = []
  if (q.q) chips.push({ label: t('explore.keyword', { value: q.q }), remove: { q: '' } })
  if (q.category) chips.push({ label: q.tab === 'restaurants' ? t('explore.menuCategory', { value: q.category }) : q.category, remove: { category: null } })
  if (q.campus) chips.push({ label: t(`campus.${q.campus}`), remove: { campus: null } })
  if (q.openOnly) chips.push({ label: scheduled ? t('explore.openScheduled') : t('explore.openNow'), remove: { openOnly: false } })
  if (q.maxPrice !== null) chips.push({ label: priceLabel(t, q.maxPrice), remove: { maxPrice: null } })
  if (chips.length === 0) return null
  return (
    <div className="active-filters" role="group" aria-label={t('explore.activeFilters')}>
      <span className="active-filters-label">{t('explore.activeFilters')}</span>
      {chips.map(chip => (
        <button key={chip.label} type="button" className="active-chip" onClick={() => go(chip.remove)} aria-label={t('explore.removeFilter', { value: chip.label })}>
          {chip.label} <Icon name="close" size={12} />
        </button>
      ))}
      <button type="button" className="btn btn-link btn-sm" onClick={onClear}>{t('explore.clearAll')}</button>
    </div>
  )
}

export function ExplorePage({ query }: { query: ExploreQuery }): React.JSX.Element {
  const { t } = useI18n()
  const { adapter, state } = useAgent()
  const { tab, q, category, campus, openOnly, maxPrice } = query
  const [text, setText] = useState(q)
  useEffect(() => { setText(q) }, [q])
  useEffect(() => { rememberExplore({ name: 'explore', ...query }) }, [query])

  // Backend V2 has no facet endpoint; quick category chips exist only when the adapter offers them.
  const listCategories = adapter.catalog.listCategories?.bind(adapter.catalog)
  const facets = useLoad(signal => listCategories ? listCategories(signal) : Promise.resolve([]), 'facets')
  const categories = facets.data ?? []

  // Filter changes replace the history entry: Back leaves Explore instead of undoing filters.
  const go = (next: Partial<ExploreQuery>) => navigate(exploreRoute({ ...query, ...next }), { replace: true })
  const submit = () => go({ q: text.trim() })
  const clear = () => {
    setText('')
    go(tab === 'restaurants'
      ? { q: '', category: null, campus: null, openOnly: false }
      : { q: '', category: null, maxPrice: null })
  }
  const scheduled = adapter.mode === 'http'
  const searchLabel = tab === 'restaurants' ? t('explore.searchRestaurants') : t('explore.searchDishes')
  const customPrice = maxPrice !== null && !PRICE_STEPS.includes(maxPrice)

  return (
    <div className="page page-wide explore-page">
      <header className="page-header">
        <h1 className="page-title">{t('explore.title')}</h1>
        <p className="page-lead">{t('explore.lead')}</p>
      </header>

      <section className="search-panel" aria-label={t('explore.searchPanel')}>
        <div className="search-panel-row">
          <div className="tabs" role="tablist" aria-label={t('explore.title')}>
            {(['restaurants', 'dishes'] as const).map(name => (
              <button key={name} type="button" role="tab" aria-selected={tab === name} className={`tab${tab === name ? ' is-active' : ''}`} onClick={() => go({ tab: name })}>
                <Icon name={name === 'restaurants' ? 'store' : 'bowl'} size={16} />
                {name === 'restaurants' ? t('explore.tabRestaurants') : t('explore.tabDishes')}
              </button>
            ))}
          </div>
          <form className="search search-lg" role="search" onSubmit={(e) => { e.preventDefault(); submit() }}>
            <Icon name="search" />
            <input type="search" value={text} onChange={e => setText(e.target.value)} placeholder={searchLabel} aria-label={searchLabel} enterKeyHint="search" />
            {text ? (
              <button type="button" className="icon-btn" aria-label={t('explore.clearText')} onClick={() => { setText(''); if (q) go({ q: '' }) }}>
                <Icon name="close" size={15} />
              </button>
            ) : null}
            <button type="submit" className="btn btn-primary search-submit">{t('explore.submit')}</button>
          </form>
        </div>

        <div className="filter-bar">
          {tab === 'restaurants' ? (
            <>
              <div className="filter-field" role="group" aria-labelledby="filter-campus">
                <span className="filter-label" id="filter-campus">{t('explore.area')}</span>
                <div className="seg">
                  <button type="button" className={`seg-item${campus === null ? ' is-on' : ''}`} aria-pressed={campus === null} onClick={() => go({ campus: null })}>{t('explore.all')}</button>
                  {CAMPUS_SCOPES.map(c => (
                    <button key={c} type="button" className={`seg-item${campus === c ? ' is-on' : ''}`} aria-pressed={campus === c} onClick={() => go({ campus: c })}>{t(`campus.${c}`)}</button>
                  ))}
                </div>
              </div>
              <div className="filter-field">
                <span className="filter-label">{t('explore.hours')}</span>
                <button type="button" className={`toggle-chip${openOnly ? ' is-on' : ''}`} aria-pressed={openOnly} onClick={() => go({ openOnly: !openOnly })}>
                  <Icon name={openOnly ? 'check' : 'clock'} size={14} />
                  {scheduled ? t('explore.openScheduled') : t('explore.openNow')}
                </button>
              </div>
            </>
          ) : (
            <div className="filter-field" role="group" aria-labelledby="filter-price">
              <span className="filter-label" id="filter-price">{t('explore.maxPrice')}</span>
              <div className="seg">
                <button type="button" className={`seg-item${maxPrice === null ? ' is-on' : ''}`} aria-pressed={maxPrice === null} onClick={() => go({ maxPrice: null })}>{t('explore.anyPrice')}</button>
                {PRICE_STEPS.map(n => (
                  <button key={n} type="button" className={`seg-item${maxPrice === n ? ' is-on' : ''}`} aria-pressed={maxPrice === n} onClick={() => go({ maxPrice: n })}>{priceLabel(t, n)}</button>
                ))}
                {customPrice ? <button type="button" className="seg-item is-on" aria-pressed="true">{priceLabel(t, maxPrice)}</button> : null}
              </div>
            </div>
          )}
          {categories.length > 0 ? (
            <div className="filter-field filter-field-wide" role="group" aria-labelledby="filter-category">
              <span className="filter-label" id="filter-category">{t('explore.category')}</span>
              <div className="chip-row">
                <button type="button" className={`chip${category === null ? ' is-on' : ''}`} aria-pressed={category === null} onClick={() => go({ category: null })}>{t('explore.all')}</button>
                {categories.map(c => (
                  <button key={c} type="button" className={`chip${category === c ? ' is-on' : ''}`} aria-pressed={category === c} onClick={() => go({ category: category === c ? null : c })}>
                    {tab === 'restaurants' ? t('explore.menuCategory', { value: c }) : c}
                  </button>
                ))}
              </div>
            </div>
          ) : null}
        </div>
        {tab === 'dishes' && maxPrice !== null ? <p className="filter-note"><Icon name="info" size={13} /> {t('explore.priceNote')}</p> : null}
        {tab === 'restaurants' && scheduled ? <p className="filter-note"><Icon name="info" size={13} /> {t('explore.scheduleNote')}</p> : null}
      </section>

      <section className="results-section" aria-label={t('explore.resultsLabel')}>
        <ExploreResults key={tab} query={query} go={go} onClear={clear} />
      </section>

      {state.draftContext.length > 0 ? (
        <a className="context-tray" href={href({ name: 'agent', conversationId: state.summaries[0]?.id ?? null })}>
          <Icon name="chat" size={16} />
          <span>{state.draftContext.map(r => r.name).join('、')}</span>
          <span className="context-tray-go">{t('nav.agent')} <Icon name="chevron" size={14} /></span>
        </a>
      ) : null}
    </div>
  )
}
