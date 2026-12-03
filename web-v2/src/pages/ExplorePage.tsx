import { useEffect, useMemo, useState } from 'react'
import { href, navigate } from '../app/routes.ts'
import type { ExploreTab } from '../app/routes.ts'
import type { CampusScope, Dish, Restaurant } from '../contracts/domain.ts'
import { lowestKnownPriceOf } from '../features/catalogFormat.ts'
import { useI18n } from '../i18n/I18n.tsx'
import { useAgent } from '../state/AgentProvider.tsx'
import { useLoad } from '../state/useLoad.ts'
import { usePagedList } from '../state/usePagedList.ts'
import { catalogErrorText, DemoBadge, DishThumb, EmptyState, ErrorState, OpeningBadge, Price, SkeletonRows, Spinner } from '../components/common/Bits.tsx'
import { Icon } from '../components/common/Icon.tsx'
import { AddToChatButton } from '../components/recommendation/DishCard.tsx'

const PRICE_STEPS = [15, 20, 30]
const CAMPUS: CampusScope[] = ['on_campus', 'off_campus', 'unknown']

/** Where a restaurant is: the recorded area, else its campus scope. */
export function useLocationText(): (r: Pick<Restaurant, 'area' | 'campus'>) => string | null {
  const { t } = useI18n()
  return r => r.area ?? (r.campus ? t(`campus.${r.campus}`) : null)
}

function Dot(): React.JSX.Element {
  return <span className="dot" aria-hidden="true">·</span>
}

function RestaurantResult({ r, scheduled }: { r: Restaurant; scheduled: boolean }): React.JSX.Element {
  const { t } = useI18n()
  const location = useLocationText()(r)
  return (
    <li className="result-row">
      <a className="result-link" href={href({ name: 'restaurant', id: r.id })}>
        <span className="result-icon"><Icon name="store" size={18} /></span>
        <span className="result-main">
          <span className="result-title">{r.name} <DemoBadge show={r.demo} /></span>
          <span className="result-meta">
            <span className={location && r.campus !== 'unknown' ? '' : 'is-unknown'}>{location ?? t('card.areaUnknown')}</span>
            {r.area === null ? <><Dot /><span className={r.address ? 'result-address' : 'is-unknown'}>{r.address ?? t('restaurant.addressUnknown')}</span></> : null}
            {r.categories.length ? <><Dot /><span>{r.categories.join(' / ')}</span></> : null}
            <Dot />
            <span>{t('restaurant.dishCount', { count: r.dishCount })}</span>
          </span>
        </span>
        <span className="result-side">
          <OpeningBadge status={r.openingStatus} scheduled={scheduled} />
          {r.priceRange ? <span className="result-price">{t('restaurant.priceRange', { min: r.priceRange.min, max: r.priceRange.max })}</span> : null}
        </span>
      </a>
      <AddToChatButton entity={{ kind: 'restaurant', id: r.id, name: r.name }} compact />
    </li>
  )
}

function DishResult({ d }: { d: Dish }): React.JSX.Element {
  const { t } = useI18n()
  return (
    <li className="result-row">
      <a className="result-link" href={href({ name: 'dish', id: d.id })}>
        <DishThumb name={d.name} imageUrl={d.imageUrl} size="sm" />
        <span className="result-main">
          <span className="result-title">{d.name} <DemoBadge show={d.demo} /></span>
          <span className="result-meta">
            <span>{d.restaurantName ?? t('card.restaurantUnknown')}</span>
            {d.area ? <><Dot /><span>{d.area}</span></> : null}
            {d.variants.length > 1 ? <><Dot /><span>{d.variants.length} {t('detail.spec')}</span></> : null}
          </span>
        </span>
        <span className="result-side">
          {d.price !== undefined
            ? <Price value={d.price?.yuan ?? null} basis={d.price?.basis ?? null} />
            : <Price value={lowestKnownPriceOf(d)} />}
          {d.category ? <span className="result-tag">{d.category}</span> : null}
        </span>
      </a>
      <AddToChatButton entity={{ kind: 'dish', id: d.id, name: d.name, restaurantId: d.restaurantId }} compact />
    </li>
  )
}

interface Filters {
  text: string
  category: string | null
  campus: CampusScope | null
  openOnly: boolean
  maxPrice: number | null
}

const idOf = (item: Restaurant | Dish) => item.id

function ExploreResults({ tab, filters, filtered, onClear }: {
  tab: ExploreTab
  filters: Filters
  filtered: boolean
  onClear: () => void
}): React.JSX.Element {
  const { t } = useI18n()
  const { adapter } = useAgent()
  const key = JSON.stringify(filters)
  // One reference time per query, so every page evaluates the same schedule.
  const at = useMemo(() => new Date().toISOString(), [key])
  const results = usePagedList<Restaurant | Dish>((cursor, signal) => tab === 'restaurants'
    ? adapter.catalog.searchRestaurants({
      text: filters.text, category: filters.category ?? undefined, campus: filters.campus ?? undefined, at, openOnly: filters.openOnly,
    }, cursor, signal)
    : adapter.catalog.searchDishes({
      text: filters.text, category: filters.category ?? undefined, maxPriceYuan: filters.maxPrice ?? undefined,
    }, cursor, signal), key, idOf)
  const list = results.list
  const items = list?.items ?? []
  const ready = results.status === 'ready' && list !== null
  const scheduled = adapter.mode === 'http'
  return (
    <section className="results-section" aria-label={t('explore.title')}>
      <p className="result-count" aria-live="polite">{ready ? t('explore.total', { total: list.total }) : '\u00a0'}</p>
      {results.status === 'error' ? <ErrorState message={t('explore.failed', { error: catalogErrorText(t, results.error) })} onRetry={results.reload} /> : null}
      {results.status === 'loading' && !list ? <SkeletonRows count={5} /> : null}
      {ready && items.length === 0 ? (
        <EmptyState title={t('explore.empty')}>
          {filtered ? <button type="button" className="btn btn-ghost btn-sm" onClick={onClear}>{t('explore.clear')}</button> : null}
        </EmptyState>
      ) : null}
      {items.length > 0 ? (
        <ul className={`results${results.stale ? ' is-stale' : ''}`} aria-busy={results.status === 'loading'}>
          {tab === 'restaurants'
            ? (items as Restaurant[]).map(r => <RestaurantResult key={r.id} r={r} scheduled={scheduled} />)
            : (items as Dish[]).map(d => <DishResult key={d.id} d={d} />)}
        </ul>
      ) : null}
      {ready && items.length > 0 ? (
        <PagerFooter shown={items.length} total={list.total} hasMore={list.nextCursor !== null} more={results.more} moreError={results.moreError} onMore={results.loadMore} />
      ) : null}
    </section>
  )
}

export function PagerFooter({ shown, total, hasMore, more, moreError, onMore }: {
  shown: number
  total: number
  hasMore: boolean
  more: 'idle' | 'loading' | 'error'
  moreError: unknown
  onMore: () => void
}): React.JSX.Element {
  const { t } = useI18n()
  return (
    <div className="pager">
      <span className="pager-count">{t('explore.shown', { shown, total })}</span>
      {more === 'error' ? <ErrorState message={t('explore.moreFailed', { error: catalogErrorText(t, moreError) })} onRetry={onMore} /> : null}
      {hasMore && more !== 'error' ? (
        <button type="button" className="btn btn-ghost btn-sm" disabled={more === 'loading'} onClick={onMore}>
          {more === 'loading' ? <Spinner /> : null} {t('explore.loadMore')}
        </button>
      ) : null}
      {!hasMore ? <span className="pager-end">{t('explore.end')}</span> : null}
    </div>
  )
}

export function ExplorePage({ tab, q, category }: { tab: ExploreTab; q: string; category: string | null }): React.JSX.Element {
  const { t } = useI18n()
  const { adapter, state } = useAgent()
  const [text, setText] = useState(q)
  const [campus, setCampus] = useState<CampusScope | null>(null)
  const [openOnly, setOpenOnly] = useState(false)
  const [maxPrice, setMaxPrice] = useState<number | null>(null)
  useEffect(() => { setText(q) }, [q])

  // Backend V2 has no facet endpoint; quick category chips exist only when the adapter offers them.
  const listCategories = adapter.catalog.listCategories?.bind(adapter.catalog)
  const facets = useLoad(signal => listCategories ? listCategories(signal) : Promise.resolve([]), 'facets')
  const categories = facets.data ?? []

  const go = (next: Partial<{ tab: ExploreTab; q: string; category: string | null }>) =>
    navigate({ name: 'explore', tab, q, category, ...next }, { replace: true })
  const filters: Filters = tab === 'restaurants'
    ? { text: q, category, campus, openOnly, maxPrice: null }
    : { text: q, category, campus: null, openOnly: false, maxPrice }
  const filtered = Boolean(q || category || filters.campus || filters.openOnly || filters.maxPrice !== null)
  const clear = () => { setCampus(null); setOpenOnly(false); setMaxPrice(null); setText(''); go({ q: '', category: null }) }
  const scheduled = adapter.mode === 'http'

  return (
    <div className="page explore-page">
      <header className="page-header">
        <h1 className="page-title">{t('explore.title')}</h1>
        <p className="page-lead">{t('explore.lead')}</p>
      </header>

      <div className="tabs" role="tablist" aria-label={t('explore.title')}>
        {(['restaurants', 'dishes'] as const).map(name => (
          <button key={name} type="button" role="tab" aria-selected={tab === name} className={`tab${tab === name ? ' is-active' : ''}`} onClick={() => go({ tab: name })}>
            {name === 'restaurants' ? t('explore.tabRestaurants') : t('explore.tabDishes')}
          </button>
        ))}
      </div>

      <form className="search" role="search" onSubmit={(e) => { e.preventDefault(); go({ q: text.trim() }) }}>
        <Icon name="search" />
        <input
          type="search"
          value={text}
          onChange={e => setText(e.target.value)}
          placeholder={tab === 'restaurants' ? t('explore.searchRestaurants') : t('explore.searchDishes')}
          aria-label={tab === 'restaurants' ? t('explore.searchRestaurants') : t('explore.searchDishes')}
        />
        {text ? <button type="button" className="icon-btn" aria-label={t('common.close')} onClick={() => { setText(''); go({ q: '' }) }}><Icon name="close" size={15} /></button> : null}
      </form>

      <div className="filters">
        {categories.length > 0 || category ? (
          <div className="filter-group" role="group" aria-label={t('explore.category')}>
            {categories.length > 0 ? <button type="button" className={`chip${category === null ? ' is-on' : ''}`} aria-pressed={category === null} onClick={() => go({ category: null })}>{t('explore.all')}</button> : null}
            {categories.map(c => (
              <button key={c} type="button" className={`chip${category === c ? ' is-on' : ''}`} aria-pressed={category === c} onClick={() => go({ category: category === c ? null : c })}>
                {tab === 'restaurants' ? t('explore.menuCategory', { value: c }) : c}
              </button>
            ))}
            {category && !categories.includes(category) ? (
              <button type="button" className="chip is-on" aria-label={t('explore.removeFilter', { value: category })} onClick={() => go({ category: null })}>
                {tab === 'restaurants' ? t('explore.menuCategory', { value: category }) : category} <Icon name="close" size={12} />
              </button>
            ) : null}
          </div>
        ) : null}
        <div className="filter-row">
          {tab === 'restaurants' ? (
            <>
              <label className="select">
                <span className="sr-only">{t('explore.area')}</span>
                <Icon name="pin" size={14} />
                <select value={campus ?? ''} onChange={e => setCampus((e.target.value || null) as CampusScope | null)}>
                  <option value="">{t('explore.anyCampus')}</option>
                  {CAMPUS.map(c => <option key={c} value={c}>{t(`campus.${c}`)}</option>)}
                </select>
              </label>
              <label className="toggle">
                <input type="checkbox" checked={openOnly} onChange={e => setOpenOnly(e.target.checked)} />
                <span>{scheduled ? t('explore.openScheduled') : t('explore.openNow')}</span>
              </label>
            </>
          ) : (
            <label className="select">
              <span className="sr-only">{t('explore.maxPrice')}</span>
              <Icon name="wallet" size={14} />
              <select value={maxPrice ?? ''} onChange={e => setMaxPrice(e.target.value ? Number(e.target.value) : null)}>
                <option value="">{t('explore.maxPrice')} · {t('explore.anyPrice')}</option>
                {PRICE_STEPS.map(n => <option key={n} value={n}>{t('explore.priceUnder', { n })}</option>)}
              </select>
            </label>
          )}
          {filtered ? (
            <button type="button" className="btn btn-link btn-sm" onClick={clear}>
              {t('explore.clear')}
            </button>
          ) : null}
        </div>
        {tab === 'dishes' && maxPrice !== null ? <p className="filter-note"><Icon name="info" size={13} /> {t('explore.priceNote')}</p> : null}
        {tab === 'restaurants' && scheduled ? <p className="filter-note"><Icon name="info" size={13} /> {t('explore.scheduleNote')}</p> : null}
      </div>

      <ExploreResults key={tab} tab={tab} filters={filters} filtered={filtered} onClear={clear} />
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
