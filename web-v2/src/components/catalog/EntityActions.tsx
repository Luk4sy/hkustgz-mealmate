import { useEffect, useRef, useState } from 'react'
import { navigate } from '../../app/routes.ts'
import type { EntityRef } from '../../contracts/domain.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import { useAgent } from '../../state/AgentProvider.tsx'
import { Icon } from '../common/Icon.tsx'

/**
 * Detail-page actions: ask the assistant about this entity in a new
 * conversation, or attach it to an existing conversation as context.
 */
export function EntityActions({ entity, askPrompt, askLabel }: { entity: EntityRef; askPrompt: string; askLabel: string }): React.JSX.Element {
  const { t } = useI18n()
  const { state, actions } = useAgent()
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const menuRef = useRef<HTMLDivElement | null>(null)
  const latest = state.summaries[0]

  useEffect(() => {
    if (!open) return
    const onDown = (e: MouseEvent) => { if (!menuRef.current?.contains(e.target as Node)) setOpen(false) }
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    document.addEventListener('mousedown', onDown)
    document.addEventListener('keydown', onKey)
    return () => { document.removeEventListener('mousedown', onDown); document.removeEventListener('keydown', onKey) }
  }, [open])

  async function ask(): Promise<void> {
    setBusy(true)
    try {
      const id = await actions.startConversation(askPrompt, [entity])
      navigate({ name: 'agent', conversationId: id })
    } finally {
      setBusy(false)
    }
  }

  function attach(conversationId: string | null): void {
    actions.addContext(entity)
    setOpen(false)
    navigate({ name: 'agent', conversationId })
  }

  return (
    <div className="entity-actions">
      <button type="button" className="btn btn-primary" disabled={busy} onClick={() => { void ask() }}>
        <Icon name="sparkle" size={15} /> {askLabel}
      </button>
      <div className="menu-anchor" ref={menuRef}>
        <button type="button" className="btn btn-ghost" aria-haspopup="menu" aria-expanded={open} onClick={() => setOpen(v => !v)}>
          <Icon name="plus" size={15} /> {t('detail.addTo')} <Icon name="chevronDown" size={14} />
        </button>
        {open ? (
          <div className="menu" role="menu">
            {latest ? (
              <button type="button" role="menuitem" className="menu-item" onClick={() => attach(latest.id)}>
                <Icon name="chat" size={15} /> {t('detail.addToCurrent', { title: latest.title || t('nav.untitled') })}
              </button>
            ) : null}
            <button type="button" role="menuitem" className="menu-item" onClick={() => attach(null)}>
              <Icon name="plus" size={15} /> {t('detail.addToNew')}
            </button>
          </div>
        ) : null}
      </div>
    </div>
  )
}
