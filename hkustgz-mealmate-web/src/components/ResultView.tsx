import { useEffect, useState } from 'react'
import { parseCards, parseSources } from '../services/contracts.ts'
import type { Api } from '../services/api.ts'
import { RestaurantMenu, type AskCard } from './RestaurantMenu.tsx'
import type { Card, ChatResult, Source, RestaurantCard } from '../types/api.ts'
import { distinctWarnings, formatPrice, usableImageUrl } from '../features/format.ts'
import { useFoodActionsContext } from '../features/useFoodActions.ts'
import { ChoiceControl, FeedbackControl } from './FoodControls.tsx'
import { Icon } from './Icon.tsx'

export function FoodCard({ card, index, sources, messageId, onAsk, muted = false }: {
  card: Card
  index: number
  sources: Source[]
  messageId: string | null
  onAsk?: AskCard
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
  const canAsk = Boolean(onAsk && messageId && card.restaurant_id)

  return (
    <li className={`dish-card${muted ? ' is-alt' : ''}${showPhoto ? ' has-photo' : ''}`} aria-labelledby={`${detailId}-name`}>
      {showPhoto ? (
        <div className="dish-media">
          <img
            src={photo}
            alt={card.food_name}
            loading="lazy"
            decoding="async"
            referrerPolicy="no-referrer"
            onError={() => setPhotoFailed(true)}
          />
        </div>
      ) : null}
      <div className="dish-body">
        <div className="dish-top">
          <span className="dish-rank" aria-hidden="true">{String(index + 1).padStart(2, '0')}</span>
          {card.variant_name ? <span className="dish-variant">{card.variant_name}</span> : null}
          {card.quantity && card.quantity > 1 ? <span className="dish-variant">{card.quantity} 份</span> : null}
        </div>
        <div className="dish-head">
          <h3 className="dish-name" id={`${detailId}-name`}>
            <span className="sr-only">第 {index + 1} 道：</span>{card.food_name}
          </h3>
          <span className={card.price_yuan === null ? 'dish-price unknown' : 'dish-price'}>
            {formatPrice(card.price_yuan, card.currency)}
          </span>
        </div>
        <p className="dish-place">
          <Icon name="store" size={15} />
          <span>
            <span className="dish-restaurant">{card.restaurant_name ?? '餐厅未知'}</span>
            <span className={card.location ? 'dish-location' : 'dish-location unknown'}>{card.location ?? '位置未记录'}</span>
          </span>
        </p>
        {card.reason ? <p className="dish-reason">{card.reason}</p> : null}
        {card.annotations.length > 0 ? (
          <ul className="dish-notes" aria-label="推断与估算">
            {card.annotations.map((note, i) => <li key={i}>{note.startsWith('推断') ? note : `推断 · ${note}`}</li>)}
          </ul>
        ) : null}
      </div>
      <div className="dish-footer">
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
        <div className="dish-tools">
          {canAsk ? (
            <button
              className="tool-button"
              type="button"
              onClick={() => onAsk!({ message_id: messageId!, restaurant_id: card.restaurant_id!, food_id: card.food_id, variant_id: card.variant_id }, card.food_name)}
            >
              <Icon name="chat" size={16} /> 问问这道菜
            </button>
          ) : null}
          <FeedbackControl foodId={card.food_id} foodName={card.food_name} />
          <button
            type="button"
            className="tool-button detail-link"
            onClick={() => actions.openDetail({ foodId: card.food_id, snapshot: { card, sources: cardSources, messageId } })}
            aria-label={`查看「${card.food_name}」的详情与来源${cardSources.length > 0 ? `（${cardSources.length} 条来源）` : ''}`}
          >
            详情{missingSources > 0 ? `（${missingSources} 条来源缺失）` : ''}<Icon name="chevron" size={14} />
          </button>
        </div>
      </div>
    </li>
  )
}

const KIND_LABEL: Record<string, string> = {
  recommendation: '推荐',
  clarification: '需要你补充',
  answer: '回答',
  no_results: '没有找到',
}

const OPENING: Record<RestaurantCard['opening_status'], string> = {
  open: '营业中',
  closed: '已打烊',
  unknown: '营业状态未知',
}

function RestaurantResult({ restaurant, sources, messageId, onAsk, onOpenMenu }: {
  restaurant: RestaurantCard
  sources: Source[]
  messageId: string | null
  onAsk: AskCard
  onOpenMenu: () => void
}): React.JSX.Element {
  const r = restaurant
  return (
    <section className="restaurant-card" aria-labelledby={`restaurant-${messageId ?? 'x'}-${r.restaurant_id}`}>
      <header className="restaurant-head">
        <span className="restaurant-icon" aria-hidden="true"><Icon name="store" size={20} /></span>
        <div className="restaurant-title">
          <h3 id={`restaurant-${messageId ?? 'x'}-${r.restaurant_id}`}>{r.restaurant_name}</h3>
          <p className={r.location ? 'muted small' : 'small warn-text'}>{r.location ?? '位置未记录'}</p>
        </div>
        <span className={`status-badge status-${r.opening_status}`}>
          {OPENING[r.opening_status]}{r.closes_at && r.opening_status === 'open' ? ` · ${r.closes_at} 打烊` : ''}
        </span>
      </header>
      {r.categories.length > 0 ? (
        <ul className="tag-row" aria-label="主要品类">{r.categories.map((category) => <li key={category}>{category}</li>)}</ul>
      ) : null}
      {r.preview.length > 0 ? (
        <ol className="dish-grid" aria-label={`${r.restaurant_name} 的部分菜品`}>
          {r.preview.map((card, i) => <FoodCard key={card.card_id} card={card} index={i} sources={sources} messageId={messageId} onAsk={onAsk} />)}
        </ol>
      ) : null}
      <button type="button" className="button secondary small" onClick={onOpenMenu}>
        查看完整菜单 <Icon name="chevron" size={14} />
      </button>
    </section>
  )
}

export function ResultView({ api, onAsk, result, messageId, quickActions }: {
  api: Api
  onAsk: AskCard
  result: ChatResult
  messageId: string | null
  quickActions?: React.ReactNode
}): React.JSX.Element {
  const [menu, setMenu] = useState<RestaurantCard | null>(null)
  const actions = useFoodActionsContext()
  const refreshChoices = actions.refreshChoices
  const receiptId = result.choice?.choice_id
  useEffect(() => { if (receiptId) refreshChoices() }, [refreshChoices, receiptId])
  const saved = receiptId && actions.book.confirmed.find(item => item.choiceId === receiptId)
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
        <ol className={`dish-grid count-${Math.min(cards.length, 3)}`} aria-label={`本批 ${cards.length} 道菜`}>
          {cards.map((card, i) => (
            <FoodCard key={card.card_id} card={card} index={i} sources={sources} messageId={messageId} onAsk={onAsk} />
          ))}
        </ol>
      ) : null}
      {dropped > 0 ? <p className="micro-status warn">有 {dropped} 张卡片缺少编号，无法显示。</p> : null}
      {alternatives.length > 0 ? (
        <section className="alternatives" aria-label="最接近的备选">
          <h3 className="section-label">最接近的备选 · 不完全符合条件</h3>
          <ol className="dish-grid">
            {alternatives.map((card, i) => (
              <FoodCard key={card.card_id} card={card} index={i} sources={sources} messageId={messageId} onAsk={onAsk} muted />
            ))}
          </ol>
        </section>
      ) : null}
      {result.restaurant_cards?.map((restaurant) => (
        <RestaurantResult
          key={restaurant.restaurant_id}
          restaurant={restaurant}
          sources={sources}
          messageId={messageId}
          onAsk={onAsk}
          onOpenMenu={() => setMenu(restaurant)}
        />
      ))}
      {menu && <RestaurantMenu api={api} restaurant={menu} messageId={messageId} onAsk={onAsk} close={() => setMenu(null)} />}
      {saved ? (
        <p className="receipt" role="status">
          <Icon name="check" size={16} /> 已记录这次选择
          <button type="button" className="text-button" disabled={!actions.canPersist || actions.busyChoice.has(saved.foodId)} onClick={() => actions.undo(saved)}>撤销这条选择</button>
        </p>
      ) : null}
      {quickActions}
    </div>
  )
}
