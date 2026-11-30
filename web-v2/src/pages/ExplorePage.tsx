import { useEffect, useState } from 'react'
import { href, navigate } from '../app/routes.ts'
import type { ExploreTab } from '../app/routes.ts'
import type { Dish, Restaurant } from '../contracts/domain.ts'
import { lowestKnownPriceOf } from '../features/catalogFormat.ts'
import { useI18n } from '../i18n/I18n.tsx'
import { useAgent } from '../state/AgentProvider.tsx'
import { errorText, useLoad } from '../state/useLoad.ts'
import { DemoBadge, DishThumb, EmptyState, ErrorState, OpeningBadge, Price, SkeletonRows } from '../components/common/Bits.tsx'
import { Icon } from '../components/common/Icon.tsx'
import { AddToChatButton } from '../components/recommendation/DishCard.tsx'

const PRICE_STEPS = [15, 20, 30]

function RestaurantResult({ r }: { r: Restaurant }): React.JSX.Element {
  const { t } = useI18n()
  return (
    <li className="result-row">
      <a className="result-link" href={href({ name: 'restaurant', id: r.id })}>
        <span className="result-icon"><Icon name="store" size={18} /></span>
        <span className="result-main">
          <span className="result-title">{r.name} <DemoBadge show={r.demo} /></span>
          <span className="result-meta">
            <span className={r.area ? '' : 'is-unknown'}>{r.area ?? t('card.areaUnknown')}</span>
            <span className="dot" aria-hidden="true">·</span>
            <span>{r.categories.join(' / ')}</span>
            <span className="dot" aria-hidden="true">·</span>
            <span>{t('restaurant.dishCount', { count: r.dishCount })}</span>
          </span>
        </span>
        <span className="result-side">
          <OpeningBadge status={r.openingStatus} />
          <span className="result-price">
            {r.priceRange ? t('restaurant.priceRange', { min: r.priceRange.min, max: r.priceRange.max }) : t('restaurant.priceRangeUnknown')}
          </span>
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
            <span className="dot" aria-hidden="true">·</span>
            <span className={d.area ? '' : 'is-unknown'}>{d.area ?? t('card.areaUnknown')}</span>
            {d.variants.length > 1 ? <><span className="dot" aria-hidden="true">·</span><span>{d.variants.length} {t('detail.spec')}</span></> : null}
          </span>
        </span>
        <span className="result-side">
          <Price value={lowestKnownPriceOf(d)} />
          {d.category ? <span className="result-tag">{d.category}</span> : null}
        </span>
      </a>
      <AddToChatButton entity={{ kind: 'dish', id: d.id, name: d.name, restaurantId: d.restaurantId }} compact />
    </li>
  )
}

function ExploreResults({ tab, query, openNow, maxPrice, filtered, onClear }: {
  tab: ExploreTab
  query: { text: string; category?: string; area?: string }
  openNow: boolean
  maxPrice: number | null
  filtered: boolean
  onClear: () => void
}): React.JSX.Element {
  const { t } = useI18n()
  const { adapter } = useAgent()
  const key = JSON.stringify([query, openNow, maxPrice])
  const results = useLoad<Array<Restaurant | Dish>>((signal) => tab === 'restaurants'
    ? adapter.catalog.searchRestaurants({ ...query, openNow }, signal)
    : adapter.catalog.searchDishes({ ...query, maxPriceYuan: maxPrice ?? undefined }, signal), key)
  const items = results.data ?? []
  return (
    <section className="results-section" aria-label={t('explore.results', { count: items.length })}>
      <p className="result-count" aria-live="polite">{results.status === 'ready' ? t('explore.results', { count: items.length }) : '\u00a0'}</p>
      {results.status === 'error' ? <ErrorState message={t('explore.failed', { error: errorText(results.error) })} onRetry={results.reload} /> : null}
      {results.status === 'loading' && !results.data ? <SkeletonRows count={5} /> : null}
      {results.status === 'ready' && items.length === 0 ? (
        <EmptyState title={t('explore.empty')}>
          {filtered ? <button type="button" className="btn btn-ghost btn-sm" onClick={onClear}>{t('explore.clear')}</button> : null}
        </EmptyState>
      ) : null}
      {items.length > 0 ? (
        <ul className={`results${results.status === 'loading' ? ' is-stale' : ''}`} aria-busy={results.status === 'loading'}>
          {tab === 'restaurants'
            ? (items as Restaurant[]).map(r => <RestaurantResult key={r.id} r={r} />)
            : (items as Dish[]).map(d => <DishResult key={d.id} d={d} />)}
        </ul>
      ) : null}
    </section>
  )
}

export function ExplorePage({ tab, q, category }: { tab: ExploreTab; q: string; category: string | null }): React.JSX.Element {
  const { t } = useI18n()
  const { adapter, state } = useAgent()
  const [text, setText] = useState(q)
  const [area, setArea] = useState('')
  const [openNow, setOpenNow] = useState(false)
  const [maxPrice, setMaxPrice] = useState<number | null>(null)
  useEffect(() => { setText(q) }, [q])

  const facets = useLoad(async (signal) => {
    const [categories, areas] = await Promise.all([adapter.catalog.listCategories(signal), adapter.catalog.listAreas(signal)])
    return { categories, areas }
  }, 'facets')

  const go = (next: Partial<{ tab: ExploreTab; q: string; category: string | null }>) =>
    navigate({ name: 'explore', tab, q, category, ...next }, { replace: true })
  const filtered = Boolean(q || category || area || openNow || maxPrice !== null)
  const clear = () => { setArea(''); setOpenNow(false); setMaxPrice(null); setText(''); go({ q: '', category: null }) }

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
        <div className="filter-group" role="group" aria-label={t('explore.category')}>
          <button type="button" className={`chip${category === null ? ' is-on' : ''}`} aria-pressed={category === null} onClick={() => go({ category: null })}>{t('explore.all')}</button>
          {(facets.data?.categories ?? []).map(c => (
            <button key={c} type="button" className={`chip${category === c ? ' is-on' : ''}`} aria-pressed={category === c} onClick={() => go({ category: category === c ? null : c })}>{c}</button>
          ))}
        </div>
        <div className="filter-row">
          <label className="select">
            <span className="sr-only">{t('explore.area')}</span>
            <Icon name="pin" size={14} />
            <select value={area} onChange={e => setArea(e.target.value)}>
              <option value="">{t('explore.anyArea')}</option>
              {(facets.data?.areas ?? []).map(a => <option key={a} value={a}>{a}</option>)}
            </select>
          </label>
          {tab === 'restaurants' ? (
            <label className="toggle">
              <input type="checkbox" checked={openNow} onChange={e => setOpenNow(e.target.checked)} />
              <span>{t('explore.openNow')}</span>
            </label>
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
      </div>

      <ExploreResults key={tab} tab={tab} query={{ text: q, category: category ?? undefined, area: area || undefined }} openNow={openNow} maxPrice={maxPrice} filtered={filtered} onClear={clear} />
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
