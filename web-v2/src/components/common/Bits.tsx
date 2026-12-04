import { useState } from 'react'
import type { OpeningStatus, PriceBasis } from '../../contracts/domain.ts'
import { InvalidCursorError } from '../../adapters/types.ts'
import { ApiError, NetworkError, ProtocolError } from '../../services/http.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import type { Translate } from '../../i18n/I18n.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { SproutBowl } from './BrandArt.tsx'
import { Icon } from './Icon.tsx'

/** Two-decimal yuan. `null` is unknown and is never shown as zero. */
export function priceText(t: Translate, price: number | null): string {
  if (price === null || !Number.isFinite(price)) return t('card.priceUnknown')
  return `¥${price.toFixed(2)}`
}

/** Price with its basis: a starting price reads "起", a reference price "参考价". */
export function basisPriceText(t: Translate, price: number | null, basis: PriceBasis | null | undefined): string {
  if (price === null || !Number.isFinite(price)) return t('card.priceUnknown')
  const n = price.toFixed(2)
  if (basis === 'starting_at') return t('price.from', { n })
  if (basis === 'reference' || basis === null) return t('price.reference', { n })
  return `¥${n}`
}

export function Price({ value, basis, className = '' }: { value: number | null; basis?: PriceBasis | null; className?: string }): React.JSX.Element {
  const { t } = useI18n()
  const inexact = value !== null && basis !== undefined && basis !== 'listed'
  return (
    <span className={`price${value === null ? ' is-unknown' : ''}${inexact ? ' is-inexact' : ''} ${className}`.trim()}>
      {basis === undefined ? priceText(t, value) : basisPriceText(t, value, basis)}
    </span>
  )
}

/** User-facing text for catalog failures; falls back to the error message. */
export function catalogErrorText(t: Translate, error: unknown): string {
  if (error instanceof NetworkError) return t('catalog.network')
  if (error instanceof ProtocolError) return t('catalog.protocol')
  if (error instanceof InvalidCursorError) return t('catalog.cursorExpired')
  if (error instanceof ApiError && error.code === 'catalog_unavailable') return t('catalog.unavailable')
  if (error instanceof ApiError && error.code === 'invalid_input') return t('catalog.invalidInput')
  return error instanceof Error && error.message ? error.message : String(error)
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

// Warm placeholder tints from the brand palette (cream, leaf, gold, coral).
const TINTS = ['#f7ecdc', '#eff2df', '#fbf0d6', '#fbe6df', '#f3eadf', '#f1efe0']

function tintFor(seed: string): string {
  let hash = 0
  for (const ch of seed) hash = (hash * 31 + ch.charCodeAt(0)) >>> 0
  return TINTS[hash % TINTS.length]
}

/**
 * Image URLs the UI will load: absolute HTTP(S) URLs recorded in the Catalog,
 * or same-origin Backend V2 image paths. Anything else uses the placeholder.
 */
export function usableImageUrl(imageUrl: string | null): string | null {
  if (!imageUrl) return null
  if (/^https?:\/\//i.test(imageUrl)) return imageUrl
  const local = /^\/api\/v2\/catalog\/dishes\/([^/?#]+)\/image$/.exec(imageUrl)
  if (!local) return null
  let id: string
  try { id = decodeURIComponent(local[1]) } catch { return null }
  return id === '.' || id === '..' ? null : imageUrl
}

/** Dish image, or a quiet typographic placeholder when no usable image exists or it fails to load. */
export function DishThumb({ name, imageUrl, size = 'md' }: { name: string; imageUrl: string | null; size?: 'sm' | 'md' | 'lg' | 'card' | 'chat' }): React.JSX.Element {
  const { t } = useI18n()
  const [failed, setFailed] = useState<string | null>(null)
  const usable = usableImageUrl(imageUrl)
  if (usable && failed !== usable) {
    return (
      <span className={`thumb thumb-${size}`}>
        <img src={usable} alt={name} loading="lazy" referrerPolicy="no-referrer" onError={() => setFailed(usable)} />
      </span>
    )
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
      <SproutBowl size={56} />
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
