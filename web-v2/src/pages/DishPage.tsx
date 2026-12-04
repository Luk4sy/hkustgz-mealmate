import { href } from '../app/routes.ts'
import type { Dish, DishVariant, MenuLabel } from '../contracts/domain.ts'
import { NotFoundError } from '../adapters/types.ts'
import { lowestKnownPriceOf } from '../features/catalogFormat.ts'
import { useI18n } from '../i18n/I18n.tsx'
import type { Translate } from '../i18n/I18n.tsx'
import { useAgent } from '../state/AgentProvider.tsx'
import { useLoad } from '../state/useLoad.ts'
import { catalogErrorText, DemoBadge, DishThumb, EmptyState, ErrorState, LoadingState, OpeningBadge, Price } from '../components/common/Bits.tsx'
import { Icon } from '../components/common/Icon.tsx'
import { EntityActions } from '../components/catalog/EntityActions.tsx'
import { locationText } from '../components/catalog/CatalogBits.tsx'
import { hoursText } from '../features/schedule.ts'
import { BackLink, Fact } from './RestaurantPage.tsx'

function labelText(t: Translate, label: MenuLabel): string | null {
  if (label.status === 'recorded') return label.value
  return label.status === 'not_applicable' ? t('detail.labelNotApplicable') : null
}

/** The headline price: the preselected spec's own price, else the summary price. */
function HeadlinePrice({ dish, selected }: { dish: Dish; selected: DishVariant | null }): React.JSX.Element {
  if (selected) return <Price className="detail-price" value={selected.priceYuan} basis={selected.priceBasis} />
  if (dish.price !== undefined) return <Price className="detail-price" value={dish.price?.yuan ?? null} basis={dish.price?.basis ?? null} />
  return <Price className="detail-price" value={lowestKnownPriceOf(dish)} />
}

export function DishPage({ id, variantId = null }: { id: string; variantId?: string | null }): React.JSX.Element {
  const { t, locale } = useI18n()
  const { adapter } = useAgent()
  const load = useLoad(signal => adapter.catalog.getDish(id, signal), id)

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
  const { dish: d, restaurant: r } = load.data!
  // A spec from a chat card is preselected only if it still exists in the current Catalog.
  const selected = variantId ? d.variants.find(v => v.id === variantId) ?? null : null
  const stockKnown = d.variants.some(v => v.available !== null)
  const scheduled = adapter.mode === 'http'
  const location = r ? locationText(t, r) : d.area
  const restaurantLink = d.restaurantName
    ? <a href={href({ name: 'restaurant', id: d.restaurantId })}>{d.restaurantName}</a>
    : null

  return (
    <div className="page detail-page">
      <BackLink />
      <header className="detail-header has-media">
        <DishThumb name={d.name} imageUrl={d.imageUrl} size="lg" />
        <div className="detail-heading">
          <p className="eyebrow-plain"><Icon name="bowl" size={14} /> {d.category ?? t('detail.none')}</p>
          <h1 className="detail-title">{d.name} <DemoBadge show={d.demo} /></h1>
          <div className="detail-sub">
            {restaurantLink ? <span><Icon name="store" size={13} /> {restaurantLink}</span> : <span className="is-unknown">{t('card.restaurantUnknown')}</span>}
            <span className={location ? '' : 'is-unknown'}><Icon name="pin" size={13} /> {location ?? t('card.areaUnknown')}</span>
            {r ? <OpeningBadge status={r.openingStatus} hours={scheduled ? null : r.hours} scheduled={scheduled} /> : null}
          </div>
          <p className="detail-price-line">
            <HeadlinePrice dish={d} selected={selected} />
            {selected ? <span className="muted"> · {t('detail.selectedSpec', { name: selected.name ?? t('card.defaultSpec') })}</span> : null}
          </p>
          {d.description ? <p className="detail-lead">{d.description}</p> : null}
        </div>
        <EntityActions
          entity={{ kind: 'dish', id: d.id, name: d.name, restaurantId: d.restaurantId, ...(selected && { variantId: selected.id }) }}
          askPrompt={t('detail.askDishPrompt')}
          askLabel={t('detail.askAboutDish')}
        />
      </header>

      <div className="detail-layout">
        <section aria-labelledby="specs-title">
          <h2 id="specs-title" className="section-title">{t('detail.specs')}</h2>
          {d.variants.length === 0 ? <EmptyState title={t('card.priceUnknown')} /> : (
            <table className="spec-table">
              <thead>
                <tr>
                  <th scope="col">{t('detail.spec')}</th>
                  <th scope="col">{t('detail.priceCol')}</th>
                  {stockKnown ? <th scope="col">{t('detail.availability')}</th> : null}
                </tr>
              </thead>
              <tbody>
                {d.variants.map(v => (
                  <tr key={v.id} className={`${v.available === false ? 'is-off' : ''}${v === selected ? ' is-selected' : ''}`.trim()} aria-current={v === selected ? 'true' : undefined}>
                    <th scope="row">
                      {v.name ?? t('card.defaultSpec')}
                      {v === selected ? <span className="spec-selected">{t('detail.selected')}</span> : null}
                    </th>
                    <td><Price value={v.priceYuan} basis={v.priceBasis} /></td>
                    {stockKnown ? <td>{v.available === false ? t('card.unavailable') : v.available ? t('detail.available') : t('detail.none')}</td> : null}
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          {!stockKnown && !d.demo ? <p className="filter-note"><Icon name="info" size={13} /> {t('detail.stockNote')}</p> : null}
        </section>
        <aside className="detail-aside" aria-labelledby="dish-info-title">
          <h2 id="dish-info-title" className="section-title">{t('detail.info')}</h2>
          <dl className="facts">
            <Fact label={t('detail.restaurant')} value={restaurantLink} />
            <Fact label={t('detail.address')} value={r?.address ?? null} />
            <Fact label={t('detail.hours')} value={r ? hoursText(r, locale) : null} />
            <Fact label={t('detail.category')} value={d.category} />
            {d.labels ? (
              <>
                <Fact label={t('detail.cuisine')} value={labelText(t, d.labels.cuisine)} />
                <Fact label={t('detail.spice')} value={labelText(t, d.labels.spiceLevel)} />
                <Fact label={t('detail.ingredients')} value={labelText(t, d.labels.ingredients)} />
              </>
            ) : null}
            {d.tags.length ? <Fact label={t('detail.tags')} value={d.tags.join(' · ')} /> : null}
          </dl>
          {d.labels ? <p className="aside-note"><Icon name="info" size={13} /> {t('detail.ingredientsNote')}</p> : null}
          {d.demo ? <p className="aside-note"><span className="demo-badge">{t('demo.badge')}</span> {t('demo.bannerDetail')}</p> : null}
        </aside>
      </div>
    </div>
  )
}
