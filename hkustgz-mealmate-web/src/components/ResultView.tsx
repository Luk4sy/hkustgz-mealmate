import { useState } from 'react'
import { parseCards, parseSources } from '../services/contracts.ts'
import type { Card, ChatResult, Source } from '../types/api.ts'
import { distinctWarnings, formatPrice, usableImageUrl } from '../features/format.ts'
import { useFoodActionsContext } from '../features/useFoodActions.ts'
import { ChoiceControl, FeedbackControl } from './FoodControls.tsx'

export function FoodCard({ card, index, sources, messageId, muted = false }: {
  card: Card
  index: number
  sources: Source[]
  messageId: string | null
  muted?: boolean
}): React.JSX.Element {
  const actions = useFoodActionsContext()
  const photo = usableImageUrl(card.image_url)
  const [photoFailed, setPhotoFailed] = useState(false)
  const showPhoto = photo !== null && !photoFailed
  const cardSources = card.source_ids
    .map((id) => sources.find((source) => source.source_id === id))
    .filter((source): source is Source => source !== undefined)
  const missingSources = card.source_ids.length - cardSources.length
  const detailId = `${messageId ?? 'card'}-${card.card_id}`

  return (
    <li className={`dish${muted ? ' is-alt' : ''}${showPhoto ? ' has-photo' : ''}`} aria-labelledby={`${detailId}-name`}>
      <span className="dish-index" aria-hidden="true">{String(index + 1).padStart(2, '0')}</span>
      <div className="dish-main">
        <div className="dish-head">
          <h3 className="dish-name" id={`${detailId}-name`}>
            <span className="sr-only">第 {index + 1} 道：</span>{card.food_name}
          </h3>
          <span className="dish-leader" aria-hidden="true" />
          <span className={card.price_yuan === null ? 'dish-price unknown' : 'dish-price'}>
            {formatPrice(card.price_yuan, card.currency)}
          </span>
        </div>
        <p className="dish-where">
          {card.variant_name ? <span className="dish-variant">{card.variant_name}</span> : null}
          <span className="dish-restaurant">{card.restaurant_name ?? '餐厅未知'}</span>
        </p>
        <p className={card.location ? 'dish-location' : 'dish-location unknown'}>
          {card.location ?? '位置未记录'}
        </p>
        {card.reason ? <p className="dish-reason">{card.reason}</p> : null}
        {card.annotations.length > 0 ? (
          <ul className="dish-notes" aria-label="推断与估算">
            {card.annotations.map((note, i) => <li key={i}>{note}</li>)}
          </ul>
        ) : null}
        <div className="dish-actions">
          <ChoiceControl
            foodId={card.food_id}
            variantId={card.variant_id}
            label={{
              foodName: card.food_name,
              variantName: card.variant_name,
              priceYuan: card.price_yuan,
              restaurantName: card.restaurant_name,
            }}
          />
          <FeedbackControl foodId={card.food_id} foodName={card.food_name} />
          <button
            type="button"
            className="text-button detail-link"
            onClick={() => actions.openDetail({ foodId: card.food_id, snapshot: { card, sources: cardSources, messageId } })}
            aria-label={`查看「${card.food_name}」的详情与来源${cardSources.length > 0 ? `（${cardSources.length} 条来源）` : ''}`}
          >
            详情{missingSources > 0 ? `（${missingSources} 条来源缺失）` : ''}<span aria-hidden="true"> ›</span>
          </button>
        </div>
      </div>
      {showPhoto ? (
        <img
          className="dish-photo"
          src={photo}
          alt={card.food_name}
          loading="lazy"
          decoding="async"
          referrerPolicy="no-referrer"
          onError={() => setPhotoFailed(true)}
        />
      ) : null}
    </li>
  )
}

const KIND_LABEL: Record<string, string> = {
  recommendation: '推荐',
  clarification: '需要你补充',
  answer: '回答',
  no_results: '没有找到',
}

export function ResultView({ result, messageId, quickActions }: {
  result: ChatResult
  messageId: string | null
  quickActions?: React.ReactNode
}): React.JSX.Element {
  const cards = parseCards(result.cards)
  const alternatives = parseCards(result.alternatives)
  const sources = parseSources(result.sources)
  const warnings = distinctWarnings(result.text, result.warnings)
  const dropped = result.cards.length - cards.length

  return (
    <div className={`result kind-${result.kind}`}>
      {result.kind !== 'answer' && result.kind !== 'recommendation' ? (
        <p className="kind-label">{KIND_LABEL[result.kind] ?? result.kind}</p>
      ) : null}
      {result.text ? <p className="reply-text">{result.text}</p> : null}
      {result.partial ? (
        <p className="partial-note">部分结果：只找到 {cards.length} 道，未达到目标数量。</p>
      ) : null}
      {warnings.length > 0 ? (
        <ul className="warnings">
          {warnings.map((warning, i) => <li key={i}>{warning}</li>)}
        </ul>
      ) : null}
      {cards.length > 0 ? (
        <ol className="menu" aria-label={`本批 ${cards.length} 道菜`}>
          {cards.map((card, i) => (
            <FoodCard key={card.card_id} card={card} index={i} sources={sources} messageId={messageId} />
          ))}
        </ol>
      ) : null}
      {dropped > 0 ? <p className="micro-status warn">有 {dropped} 张卡片缺少编号，无法显示。</p> : null}
      {alternatives.length > 0 ? (
        <section className="alternatives" aria-label="最接近的备选">
          <h3 className="section-label">最接近的备选 · 不完全符合条件</h3>
          <ol className="menu">
            {alternatives.map((card, i) => (
              <FoodCard key={card.card_id} card={card} index={i} sources={sources} messageId={messageId} muted />
            ))}
          </ol>
        </section>
      ) : null}
      {quickActions}
    </div>
  )
}
