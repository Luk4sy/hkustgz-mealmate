import { useEffect, useRef } from 'react'
import { entityKey } from '../../contracts/domain.ts'
import type { EntityRef } from '../../contracts/domain.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import { MAX_MESSAGE_LENGTH } from '../../state/AgentProvider.tsx'
import { Icon } from '../common/Icon.tsx'
import { ContextChip } from './ContextChip.tsx'

export function Composer({
  value, onChange, onSubmit, placeholder, context = [], onRemoveContext, running = false, onStop,
  variant = 'dock', autoFocus = false, disabled = false, inputRef,
}: {
  value: string
  onChange: (value: string) => void
  onSubmit: () => void
  placeholder: string
  context?: EntityRef[]
  onRemoveContext?: (key: string) => void
  running?: boolean
  onStop?: () => void
  variant?: 'hero' | 'dock'
  autoFocus?: boolean
  disabled?: boolean
  inputRef?: React.MutableRefObject<HTMLTextAreaElement | null>
}): React.JSX.Element {
  const { t } = useI18n()
  const localRef = useRef<HTMLTextAreaElement | null>(null)
  const ref = inputRef ?? localRef
  const tooLong = value.length > MAX_MESSAGE_LENGTH
  const canSend = !disabled && !running && value.trim() !== '' && !tooLong

  useEffect(() => {
    const el = ref.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(el.scrollHeight, variant === 'hero' ? 220 : 180)}px`
  }, [value, ref, variant])

  useEffect(() => { if (autoFocus) ref.current?.focus() }, [autoFocus, ref])

  function submit(e?: React.FormEvent): void {
    e?.preventDefault()
    if (canSend) onSubmit()
  }

  return (
    <form className={`composer composer-${variant}${running ? ' is-running' : ''}`} onSubmit={submit}>
      {context.length > 0 ? (
        <ul className="composer-context" aria-label={t('agent.context')}>
          {context.map(ref => (
            <li key={entityKey(ref)}>
              <ContextChip entity={ref} onRemove={onRemoveContext ? () => onRemoveContext(entityKey(ref)) : undefined} />
            </li>
          ))}
        </ul>
      ) : null}
      <div className="composer-row">
        <textarea
          ref={ref}
          className="composer-input"
          rows={variant === 'hero' ? 2 : 1}
          value={value}
          placeholder={placeholder}
          aria-label={t('composer.label')}
          aria-invalid={tooLong || undefined}
          disabled={disabled}
          onChange={e => onChange(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault()
              submit()
            }
          }}
        />
        {running && onStop ? (
          <button type="button" className="send-btn is-stop" onClick={onStop} aria-label={t('composer.stop')} title={t('composer.stop')}>
            <Icon name="stop" size={16} />
          </button>
        ) : (
          <button type="submit" className="send-btn" disabled={!canSend} aria-label={t('composer.send')} title={t('composer.send')}>
            <Icon name="arrowUp" size={18} />
          </button>
        )}
      </div>
      <p className={`composer-hint${tooLong ? ' is-error' : ''}`} aria-live="polite">
        {tooLong ? t('composer.tooLong', { max: MAX_MESSAGE_LENGTH }) : running ? t('composer.busy') : t('composer.hint')}
      </p>
    </form>
  )
}
