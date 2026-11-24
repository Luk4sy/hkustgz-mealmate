import { useEffect, useState } from 'react'
import type { Api } from '../services/api.ts'
import { ApiError } from '../services/http.ts'
import type { FoodDetail as FoodDetailData, Source } from '../types/api.ts'
import { describeError } from '../features/errors.ts'
import { formatPrice, sourceLink, sourceScopeLabel, sourceTypeLabel, usableImageUrl } from '../features/format.ts'
import type { CardSnapshot } from '../features/useFoodActions.ts'
import { ChoiceControl, FeedbackControl } from './FoodControls.tsx'

type LoadState =
  | { status: 'loading' }
  | { status: 'ready'; detail: FoodDetailData }
  | { status: 'missing' }
  | { status: 'failed'; message: string }

function SourceList({ sources }: { sources: Source[] }): React.JSX.Element {
  return (
    <ul className="sources">
      {sources.map((source) => {
        const link = sourceLink(source)
        const meta = [sourceTypeLabel(source), sourceScopeLabel(source) ? `适用：${sourceScopeLabel(source)}` : null,
          source.collected_at ? `采集 ${source.collected_at}` : '采集时间未记录'].filter(Boolean).join(' · ')
        return (
          <li key={source.source_id}>
            <p className="source-name">
              {link ? <a href={link} target="_blank" rel="noreferrer noopener">{source.name ?? link}</a> : (source.name ?? '未命名来源')}
            </p>
            <p className="source-meta">{meta}</p>
            {source.evidence_ref ? <p className="source-ref">证据：{source.evidence_ref}</p> : null}
          </li>
        )
      })}
    </ul>
  )
}

/** Compares the history card with the latest menu without rewriting the card. */
function SnapshotCompare({ snapshot, detail }: { snapshot: CardSnapshot; detail: FoodDetailData }): React.JSX.Element {
  const { card } = snapshot
  const current = detail.variants.find((variant) => variant.variant_id === card.variant_id)
  const notes: string[] = []
  if (!current) notes.push('推荐时的规格当前不在有效规格中。')
  else if (current.price_yuan !== card.price_yuan) {
    notes.push(`价格有变化：推荐时 ${formatPrice(card.price_yuan, card.currency)}，当前 ${formatPrice(current.price_yuan, detail.currency)}。`)
  }
  if (card.location !== detail.location) notes.push(`位置记录有变化，当前为：${detail.location ?? '未记录'}。`)
  if (card.food_name !== detail.food_name) notes.push(`菜名当前为「${detail.food_name}」。`)
  return (
    <section className="detail-block snapshot" aria-labelledby="snapshot-title">
      <h3 id="snapshot-title" className="section-label">推荐时的记录</h3>
      <dl className="facts">
        <div><dt>规格</dt><dd>{card.variant_name ?? '默认规格'}</dd></div>
        <div><dt>价格</dt><dd className="num">{formatPrice(card.price_yuan, card.currency)}</dd></div>
        <div><dt>位置</dt><dd>{card.location ?? '未记录'}</dd></div>
      </dl>
      {notes.length > 0 ? (
        <ul className="change-notes">{notes.map((note) => <li key={note}>{note}</li>)}</ul>
      ) : <p className="muted small">与当前菜单一致。</p>}
    </section>
  )
}

export function FoodDetail({ api, foodId, snapshot, onClose }: {
  api: Api
  foodId: string
  snapshot: CardSnapshot | null
  onClose: () => void
}): React.JSX.Element {
  const [state, setState] = useState<LoadState>({ status: 'loading' })
  const [attempt, setAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    setState({ status: 'loading' })
    api.getFood(foodId, controller.signal)
      .then((detail) => { if (!controller.signal.aborted) setState({ status: 'ready', detail }) })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return
        if (error instanceof ApiError && error.status === 404) setState({ status: 'missing' })
        else setState({ status: 'failed', message: describeError(error) })
      })
    return () => controller.abort()
  }, [api, foodId, attempt])

  const title = state.status === 'ready' ? state.detail.food_name : snapshot?.card.food_name ?? '菜品详情'
  const extraSources = snapshot && state.status === 'ready'
    ? snapshot.sources.filter((source) => !state.detail.sources.some((item) => item.source_id === source.source_id))
    : snapshot?.sources ?? []

  return (
    <article className="detail">
      <header className="sheet-header">
        <div>
          <p className="eyebrow">当前菜单</p>
          <h2 id="detail-title" className="detail-title">{title}</h2>
        </div>
        <button type="button" className="icon-button" onClick={onClose} aria-label="关闭详情">
          <svg viewBox="0 0 24 24" width="20" height="20" aria-hidden="true"><path d="M6 6l12 12M18 6L6 18" stroke="currentColor" strokeWidth="2" strokeLinecap="round" /></svg>
        </button>
      </header>

      {state.status === 'loading' ? <p className="muted" role="status">正在读取最新菜单…</p> : null}
      {state.status === 'missing' ? (
        <p className="alert" role="alert">菜单中已找不到这道菜。{snapshot ? '下方保留推荐时的记录。' : ''}</p>
      ) : null}
      {state.status === 'failed' ? (
        <div className="alert" role="alert">
          <p>读取详情失败：{state.message}</p>
          <button type="button" className="button secondary small" onClick={() => setAttempt((n) => n + 1)}>重试</button>
        </div>
      ) : null}

      {state.status === 'ready' ? (() => {
        const detail = state.detail
        const image = usableImageUrl(detail.image_url)
        const flags = [
          !detail.active ? '已下架' : null,
          !detail.restaurant_active ? '餐厅暂停营业' : null,
          detail.review_hold ? '信息待复核' : null,
        ].filter((flag): flag is string => flag !== null)
        return (
          <>
            {flags.length > 0 ? (
              <p className="flags" role="status">{flags.map((flag) => <span key={flag} className="flag">{flag}</span>)}</p>
            ) : null}
            {image ? <img className="detail-photo" src={image} alt={detail.food_name} referrerPolicy="no-referrer" /> : null}
            <dl className="facts">
              <div><dt>餐厅</dt><dd>{detail.restaurant_name ?? '未记录'}</dd></div>
              <div><dt>位置</dt><dd>{detail.location ?? '未记录'}</dd></div>
              {detail.category ? <div><dt>分类</dt><dd>{detail.category}</dd></div> : null}
              {detail.tags.length > 0 ? <div><dt>标签</dt><dd>{detail.tags.join('、')}</dd></div> : null}
            </dl>

            <section className="detail-block" aria-labelledby="variants-title">
              <h3 id="variants-title" className="section-label">当前规格与价格</h3>
              {detail.variants.length === 0 ? <p className="muted">当前没有有效规格。</p> : (
                <ul className="variants">
                  {detail.variants.map((variant) => (
                    <li key={variant.variant_id} className="variant">
                      <span className="variant-name">{variant.name ?? '默认规格'}</span>
                      <span className="dish-leader" aria-hidden="true" />
                      <span className={variant.price_yuan === null ? 'dish-price unknown' : 'dish-price'}>
                        {formatPrice(variant.price_yuan, detail.currency)}
                      </span>
                      <ChoiceControl
                        compact
                        foodId={detail.food_id}
                        variantId={variant.variant_id}
                        label={{ foodName: detail.food_name, variantName: variant.name, priceYuan: variant.price_yuan, restaurantName: detail.restaurant_name }}
                      />
                    </li>
                  ))}
                </ul>
              )}
              <p className="muted small">“就吃这个”只记录你的选择，不会下单。</p>
            </section>

            <section className="detail-block" aria-label="反馈">
              <FeedbackControl foodId={detail.food_id} foodName={detail.food_name} />
            </section>
          </>
        )
      })() : null}

      {snapshot && state.status === 'ready' ? <SnapshotCompare snapshot={snapshot} detail={state.detail} /> : null}
      {snapshot && state.status === 'missing' ? (
        <SnapshotCompare snapshot={snapshot} detail={{
          food_id: snapshot.card.food_id, food_name: snapshot.card.food_name, restaurant_id: '', restaurant_name: null,
          location: snapshot.card.location, category: null, image_url: null, currency: null, active: false,
          restaurant_active: false, review_hold: false, variants: [], tags: [], sources: [],
        }} />
      ) : null}

      {state.status === 'ready' ? (
        <section className="detail-block" aria-labelledby="sources-title">
          <h3 id="sources-title" className="section-label">来源</h3>
          {state.detail.sources.length > 0 ? <SourceList sources={state.detail.sources} /> : <p className="muted">菜单没有记录来源。</p>}
        </section>
      ) : null}
      {extraSources.length > 0 ? (
        <section className="detail-block" aria-labelledby="card-sources-title">
          <h3 id="card-sources-title" className="section-label">推荐时引用的其他来源</h3>
          <SourceList sources={extraSources} />
        </section>
      ) : null}
    </article>
  )
}
