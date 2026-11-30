import { useEffect, useState } from 'react'
import type { Route } from '../../app/routes.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import { AgentMark, Icon } from '../common/Icon.tsx'
import { Sidebar } from './Sidebar.tsx'

/** Persistent sidebar + main workspace. Below 900px the sidebar becomes a drawer. */
export function AppShell({ route, children }: { route: Route; children: React.ReactNode }): React.JSX.Element {
  const { t } = useI18n()
  const [open, setOpen] = useState(false)

  useEffect(() => { setOpen(false) }, [route])
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    globalThis.addEventListener('keydown', onKey)
    return () => globalThis.removeEventListener('keydown', onKey)
  }, [open])

  return (
    <div className={`shell${open ? ' drawer-open' : ''}`}>
      <a className="skip-link" href="#main">Skip to content</a>
      <header className="topbar">
        <button type="button" className="icon-btn" onClick={() => setOpen(true)} aria-label={t('nav.openMenu')} aria-expanded={open} aria-controls="sidebar">
          <Icon name="menu" />
        </button>
        <span className="topbar-brand"><AgentMark size={24} /> {t('app.name')}</span>
      </header>
      <aside className="sidebar" id="sidebar" aria-label={t('nav.primary')}>
        <button type="button" className="icon-btn drawer-close" onClick={() => setOpen(false)} aria-label={t('nav.closeMenu')}>
          <Icon name="close" />
        </button>
        <Sidebar route={route} onNavigate={() => setOpen(false)} />
      </aside>
      {open ? <div className="scrim" onClick={() => setOpen(false)} aria-hidden="true" /> : null}
      <main className="main" id="main" tabIndex={-1}>
        {children}
      </main>
    </div>
  )
}
