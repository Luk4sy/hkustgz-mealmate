import type { Restaurant } from '../../contracts/domain.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import type { Translate } from '../../i18n/I18n.tsx'
import { catalogErrorText, ErrorState, Spinner } from '../common/Bits.tsx'

/** Where a restaurant is: the recorded area, else its recorded campus scope. */
export function locationText(t: Translate, r: Pick<Restaurant, 'area' | 'campus'>): string | null {
  return r.area ?? (r.campus ? t(`campus.${r.campus}`) : null)
}

/** "Showing n of total" with a load-more button for cursor-paginated lists. */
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
