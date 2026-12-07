import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { entryKey } from '../../app/history.ts'
import type { RouteState } from '../../app/useRoute.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import { AgentMark, Icon } from '../common/Icon.tsx'
import { Sidebar } from './Sidebar.tsx'

/** Scroll offsets per history entry, for Back/Forward. Session memory only. */
const scrollMemory = new Map<string, number>()

/**
 * Persistent sidebar + main workspace. Below 900px the sidebar becomes a drawer.
 *
 * Scrolling: a new navigation starts at the top; Back/Forward restores the
 * entry's offset; replacing the URL (filter changes) leaves it alone.
 */
export function AppShell({ routeState, children }: { routeState: RouteState; children: React.ReactNode }): React.JSX.Element {
  const { t } = useI18n()
  const { route, move } = routeState
  const [open, setOpen] = useState(false)
  const main = useRef<HTMLElement>(null)

  useEffect(() => {
    const el = main.current
    if (!el) return
    const save = () => { scrollMemory.set(entryKey(), el.scrollTop || globalThis.scrollY || 0) }
    el.addEventListener('scroll', save, { passive: true })
    globalThis.addEventListener('scroll', save, { passive: true })
    return () => {
      el.removeEventListener('scroll', save)
      globalThis.removeEventListener('scroll', save)
    }
  }, [])

  // Layout effect: runs after the new page's DOM exists and before paint.
  useLayoutEffect(() => {
    const el = main.current
    if (!el || move === 'initial' || move === 'replace') return
    const top = move === 'traverse' ? scrollMemory.get(entryKey()) ?? 0 : 0
    el.scrollTop = top
    globalThis.scrollTo?.(0, top)
  }, [routeState, move])

  useEffect(() => { setOpen(false) }, [route])
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') setOpen(false) }
    globalThis.addEventListener('keydown', onKey)
    return () => globalThis.removeEventListener('keydown', onKey)
  }, [open])

  return (
    <div className={`shell${open ? ' drawer-open' : ''}`}>
      {/* With hash routing, following "#main" would change the route; move focus instead. */}
      <a className="skip-link" href="#main" onClick={(e) => { e.preventDefault(); main.current?.focus() }}>{t('nav.skip')}</a>
      <header className="topbar">
        <button type="button" className="icon-btn" onClick={() => setOpen(true)} aria-label={t('nav.openMenu')} aria-expanded={open} aria-controls="sidebar">
          <Icon name="menu" />
        </button>
        <a className="topbar-brand" href="#/"><AgentMark size={30} /> {t('app.name')}</a>
      </header>
      <aside className="sidebar" id="sidebar" aria-label={t('nav.primary')}>
        <button type="button" className="icon-btn drawer-close" onClick={() => setOpen(false)} aria-label={t('nav.closeMenu')}>
          <Icon name="close" />
        </button>
        <Sidebar route={route} onNavigate={() => setOpen(false)} />
      </aside>
      {open ? <div className="scrim" onClick={() => setOpen(false)} aria-hidden="true" /> : null}
      <main className="main" id="main" tabIndex={-1} ref={main}>
        {children}
      </main>
    </div>
  )
}
