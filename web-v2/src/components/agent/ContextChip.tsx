import type { EntityRef } from '../../contracts/domain.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import { Icon } from '../common/Icon.tsx'

/** A restaurant or dish attached to a message as explicit context. */
export function ContextChip({ entity, onRemove }: { entity: EntityRef; onRemove?: () => void }): React.JSX.Element {
  const { t } = useI18n()
  return (
    <span className={`context-chip kind-${entity.kind}`}>
      <Icon name={entity.kind === 'restaurant' ? 'store' : 'bowl'} size={14} />
      <span className="context-chip-name">{entity.name}</span>
      {onRemove ? (
        <button type="button" className="context-chip-remove" onClick={onRemove} aria-label={t('composer.removeContext', { name: entity.name })}>
          <Icon name="close" size={12} />
        </button>
      ) : null}
    </span>
  )
}
