import type { OpeningStatus } from '../../contracts/domain.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import type { Translate } from '../../i18n/I18n.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from './Icon.tsx'

/** Two-decimal yuan. `null` is unknown and is never shown as zero. */
export function priceText(t: Translate, price: number | null): string {
  if (price === null || !Number.isFinite(price)) return t('card.priceUnknown')
  return `¥${price.toFixed(2)}`
}

export function Price({ value, className = '' }: { value: number | null; className?: string }): React.JSX.Element {
  const { t } = useI18n()
  return <span className={`price${value === null ? ' is-unknown' : ''} ${className}`.trim()}>{priceText(t, value)}</span>
}

export function DemoBadge({ show = true }: { show?: boolean }): React.JSX.Element | null {
  const { t } = useI18n()
  if (!show) return null
  return <span className="demo-badge" title={t('demo.bannerDetail')}>{t('demo.badge')}</span>
}

export function OpeningBadge({ status, hours, scheduled = false }: {
  status: OpeningStatus
  hours?: string | null
  scheduled?: boolean
}): React.JSX.Element {
  const { t } = useI18n()
  const label: MessageKey = scheduled && status !== 'unknown'
    ? (status === 'open' ? 'restaurant.scheduledOpen' : 'restaurant.scheduledClosed')
    : `restaurant.${status}`
  return (
    <span className={`status status-${status}`}>
      <span className="status-dot" aria-hidden="true" />
      {t(label)}
      {hours && status !== 'unknown' ? <span className="status-hours">{hours}</span> : null}
    </span>
  )
}

const TINTS = ['#efe9e1', '#e7ece6', '#e9e8ef', '#efe6e6', '#e5ebee', '#eeebe0']

function tintFor(seed: string): string {
  let hash = 0
  for (const ch of seed) hash = (hash * 31 + ch.charCodeAt(0)) >>> 0
  return TINTS[hash % TINTS.length]
}

/** Dish image, or a quiet typographic placeholder when no usable image exists. */
export function DishThumb({ name, imageUrl, size = 'md' }: { name: string; imageUrl: string | null; size?: 'sm' | 'md' | 'lg' }): React.JSX.Element {
  const { t } = useI18n()
  const usable = imageUrl && /^https?:\/\//.test(imageUrl) ? imageUrl : null
  if (usable) {
    return <span className={`thumb thumb-${size}`}><img src={usable} alt={name} loading="lazy" referrerPolicy="no-referrer" /></span>
  }
  return (
    <span className={`thumb thumb-${size} is-placeholder`} style={{ background: tintFor(name) }} role="img" aria-label={`${name} · ${t('card.photoMissing')}`}>
      <span className="thumb-glyph" aria-hidden="true">{[...name][0] ?? '·'}</span>
    </span>
  )
}

export function Spinner({ label }: { label?: string }): React.JSX.Element {
  return <span className="spinner" role={label ? 'status' : undefined} aria-label={label} />
}

export function LoadingState({ label }: { label: string }): React.JSX.Element {
  return (
    <div className="state state-loading" role="status">
      <Spinner />
      <span>{label}</span>
    </div>
  )
}

export function ErrorState({ message, onRetry }: { message: string; onRetry?: () => void }): React.JSX.Element {
  const { t } = useI18n()
  return (
    <div className="state state-error" role="alert">
      <Icon name="alert" />
      <span>{message}</span>
      {onRetry ? <button type="button" className="btn btn-ghost btn-sm" onClick={onRetry}>{t('common.retry')}</button> : null}
    </div>
  )
}

export function EmptyState({ title, children }: { title: string; children?: React.ReactNode }): React.JSX.Element {
  return (
    <div className="state state-empty">
      <p className="state-title">{title}</p>
      {children}
    </div>
  )
}

export function SkeletonRows({ count = 3 }: { count?: number }): React.JSX.Element {
  return (
    <div className="skeleton-list" aria-hidden="true">
      {Array.from({ length: count }, (_, i) => <div key={i} className="skeleton-row"><span /><span /></div>)}
    </div>
  )
}

export function relativeTime(t: Translate, iso: string, now = Date.now()): string {
  const diff = Math.max(0, now - Date.parse(iso))
  const minutes = Math.floor(diff / 60000)
  if (minutes < 1) return t('time.justNow')
  if (minutes < 60) return t('time.minutes', { n: minutes })
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return t('time.hours', { n: hours })
  return t('time.days', { n: Math.floor(hours / 24) })
}
