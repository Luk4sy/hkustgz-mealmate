import { href } from '../app/routes.ts'
import { NotFoundError } from '../adapters/types.ts'
import { useI18n } from '../i18n/I18n.tsx'
import { useAgent } from '../state/AgentProvider.tsx'
import { errorText, useLoad } from '../state/useLoad.ts'
import { DemoBadge, DishThumb, EmptyState, ErrorState, LoadingState, OpeningBadge, Price } from '../components/common/Bits.tsx'
import { Icon } from '../components/common/Icon.tsx'
import { EntityActions } from '../components/catalog/EntityActions.tsx'
import { BackLink, Fact } from './RestaurantPage.tsx'

export function DishPage({ id }: { id: string }): React.JSX.Element {
  const { t } = useI18n()
  const { adapter } = useAgent()
  const load = useLoad(signal => adapter.catalog.getDish(id, signal), id)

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
  const { dish: d, restaurant: r } = load.data!

  return (
    <div className="page detail-page">
      <BackLink />
      <header className="detail-header has-media">
        <DishThumb name={d.name} imageUrl={d.imageUrl} size="lg" />
        <div className="detail-heading">
          <p className="eyebrow-plain"><Icon name="bowl" size={14} /> {d.category ?? t('detail.none')}</p>
          <h1 className="detail-title">{d.name} <DemoBadge show={d.demo} /></h1>
          <div className="detail-sub">
            {r ? <a href={href({ name: 'restaurant', id: r.id })}><Icon name="store" size={13} /> {r.name}</a> : <span className="is-unknown">{t('card.restaurantUnknown')}</span>}
            <span className={d.area ? '' : 'is-unknown'}><Icon name="pin" size={13} /> {d.area ?? t('card.areaUnknown')}</span>
            {r ? <OpeningBadge status={r.openingStatus} hours={r.hours} /> : null}
          </div>
          {d.description ? <p className="detail-lead">{d.description}</p> : null}
        </div>
        <EntityActions
          entity={{ kind: 'dish', id: d.id, name: d.name, restaurantId: d.restaurantId }}
          askPrompt={t('detail.askDishPrompt')}
          askLabel={t('detail.askAboutDish')}
        />
      </header>

      <div className="detail-layout">
        <section aria-labelledby="specs-title">
          <h2 id="specs-title" className="section-title">{t('detail.specs')}</h2>
          <table className="spec-table">
            <thead>
              <tr><th scope="col">{t('detail.spec')}</th><th scope="col">{t('detail.priceCol')}</th><th scope="col">{t('detail.availability')}</th></tr>
            </thead>
            <tbody>
              {d.variants.map(v => (
                <tr key={v.id} className={v.available ? '' : 'is-off'}>
                  <th scope="row">{v.name ?? t('card.defaultSpec')}</th>
                  <td><Price value={v.priceYuan} /></td>
                  <td>{v.available ? t('detail.available') : t('card.unavailable')}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </section>
        <aside className="detail-aside" aria-labelledby="dish-info-title">
          <h2 id="dish-info-title" className="section-title">{t('detail.info')}</h2>
          <dl className="facts">
            <Fact label={t('detail.restaurant')} value={r ? <a href={href({ name: 'restaurant', id: r.id })}>{r.name}</a> : null} />
            <Fact label={t('detail.hours')} value={r?.hours ?? null} />
            <Fact label={t('detail.category')} value={d.category} />
            <Fact label={t('detail.tags')} value={d.tags.length ? d.tags.join(' · ') : null} />
          </dl>
          {d.demo ? <p className="aside-note"><span className="demo-badge">{t('demo.badge')}</span> {t('demo.bannerDetail')}</p> : null}
        </aside>
      </div>
    </div>
  )
}
