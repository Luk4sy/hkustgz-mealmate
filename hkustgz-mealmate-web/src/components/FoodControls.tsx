import { useEffect } from 'react'
import { formatPrice } from '../features/format.ts'
import type { ChoiceLabel } from '../features/choices.ts'
import { useFoodActionsContext } from '../features/useFoodActions.ts'
import { Icon } from './Icon.tsx'

export function FeedbackControl({ foodId, foodName }: { foodId: string; foodName: string }): React.JSX.Element {
  const actions = useFoodActionsContext()
  const entry = actions.feedback.get(foodId)
  useEffect(() => { actions.ensureFeedback(foodId) }, [actions, foodId])

  const saving = entry?.status === 'saving'
  const shown = saving ? entry?.target : entry?.value
  const liked = shown === 'liked'
  const disliked = shown === 'disliked'

  return (
    <div className="feedback" role="group" aria-label={`对「${foodName}」的反馈`}>
      <button
        type="button"
        className={liked ? 'chip-button feedback-chip is-on liked' : 'chip-button feedback-chip'}
        aria-pressed={liked}
        disabled={saving}
        onClick={() => actions.setFeedback(foodId, liked ? null : 'liked')}
        title={liked ? '再点一次取消喜欢' : undefined}
      >
        <Icon name="heart" size={15} /> 喜欢
      </button>
      <button
        type="button"
        className={disliked ? 'chip-button feedback-chip is-on disliked' : 'chip-button feedback-chip'}
        aria-pressed={disliked}
        disabled={saving}
        onClick={() => actions.setFeedback(foodId, disliked ? null : 'disliked')}
        title={disliked ? '再点一次取消不喜欢' : undefined}
      >
        <Icon name="thumbDown" size={15} /> 不喜欢
      </button>
      {saving ? <span className="micro-status" role="status">保存中…</span> : null}
      {entry?.status === 'unconfirmed' ? (
        <span className="micro-status warn" role="status">
          {entry.message ?? '状态待确认'}
          <button type="button" className="text-button" onClick={() => actions.recheckFeedback(foodId)}>重新查询</button>
        </span>
      ) : null}
      {entry?.status === 'error' ? (
        <span className="micro-status warn" role="status">
          {entry.message ?? '读取失败'}
          <button type="button" className="text-button" onClick={() => actions.recheckFeedback(foodId)}>重试</button>
        </span>
      ) : null}
      {entry?.status === 'confirmed' && entry.message ? (
        <span className="micro-status" role="status">{entry.message}</span>
      ) : null}
    </div>
  )
}

/** "就吃这个" bound to one variant, with resume/undo states from the account's choice book. */
export function ChoiceControl({ foodId, variantId, label, compact = false }: {
  foodId: string
  variantId: string
  label: ChoiceLabel
  compact?: boolean
}): React.JSX.Element {
  const actions = useFoodActionsContext()
  const busy = actions.busyChoice.has(foodId)
  const confirmed = actions.book.confirmed.find((item) => item.foodId === foodId && item.variantId === variantId)
  const pending = actions.book.pending.find((item) => item.foodId === foodId)
  const message = actions.choiceMessage[foodId]

  let body: React.JSX.Element
  if (busy) {
    body = <button type="button" className="choose-button" disabled>记录中…</button>
  } else if (confirmed) {
    body = (
      <span className="chosen" role="status">
        <span className="chosen-mark">{confirmed.undoUnconfirmed ? '撤销待确认' : <><Icon name="check" size={16} /> 已选这道</>}</span>
        <button type="button" className="text-button" onClick={() => actions.undo(confirmed)}>
          {confirmed.undoUnconfirmed ? '再次撤销' : '撤销'}
        </button>
      </span>
    )
  } else if (pending) {
    body = (
      <span className="chosen pending" role="status">
        <span className="chosen-mark">{pending.localStatus === 'conflict' ? '记录冲突' : '选择待确认'}</span>
        {pending.localStatus !== 'conflict' ? (
          <button type="button" className="text-button" onClick={() => actions.resume(pending)}>确认</button>
        ) : null}
      </span>
    )
  } else {
    body = (
      <button
        type="button"
        className={compact ? 'choose-button compact' : 'choose-button'}
        disabled={!actions.canPersist}
        title={actions.canPersist ? undefined : '浏览器本地存储不可用，无法安全记录选择'}
        onClick={() => actions.choose({ foodId, variantId, label })}
      >
        就吃这个
      </button>
    )
  }
  return (
    <div className="choice">
      {body}
      {message ? <p className="micro-status warn choice-message" role="status">{message}</p> : null}
    </div>
  )
}

export function choiceLabelText(label: ChoiceLabel): string {
  const parts = [label.foodName]
  if (label.variantName) parts.push(label.variantName)
  parts.push(formatPrice(label.priceYuan))
  return parts.join(' · ')
}
