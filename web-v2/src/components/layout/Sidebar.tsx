import { lastExploreRoute } from '../../app/history.ts'
import { href } from '../../app/routes.ts'
import type { Route } from '../../app/routes.ts'
import { useI18n } from '../../i18n/I18n.tsx'
import { useAgent } from '../../state/AgentProvider.tsx'
import { AgentMark, Icon } from '../common/Icon.tsx'
import type { IconName } from '../common/Icon.tsx'

function NavLink({ to, icon, label, active, onNavigate }: {
  to: Route
  icon: IconName
  label: string
  active: boolean
  onNavigate: () => void
}): React.JSX.Element {
  return (
    <a className={`nav-link${active ? ' is-active' : ''}`} href={href(to)} aria-current={active ? 'page' : undefined} onClick={onNavigate}>
      <Icon name={icon} />
      <span>{label}</span>
    </a>
  )
}

export function Sidebar({ route, onNavigate }: { route: Route; onNavigate: () => void }): React.JSX.Element {
  const { t } = useI18n()
  const { adapter, state } = useAgent()
  const activeId = route.name === 'agent' ? route.conversationId : null
  const recent = state.summaries.slice(0, 12)

  return (
    <div className="sidebar-inner">
      <a className="brand" href={href({ name: 'home' })} onClick={onNavigate}>
        <AgentMark size={30} />
        <span className="brand-text">
          <span className="brand-name">{t('app.name')}</span>
          <span className="brand-tagline">{t('app.tagline')}</span>
        </span>
      </a>

      <a className="new-chat" href={href({ name: 'agent', conversationId: null })} onClick={onNavigate}>
        <Icon name="plus" />
        <span>{t('nav.newChat')}</span>
      </a>

      <nav className="nav" aria-label={t('nav.primary')}>
        <NavLink to={{ name: 'home' }} icon="home" label={t('nav.home')} active={route.name === 'home'} onNavigate={onNavigate} />
        <NavLink to={{ name: 'agent', conversationId: activeId }} icon="sparkle" label={t('nav.agent')} active={route.name === 'agent'} onNavigate={onNavigate} />
        <NavLink
          to={lastExploreRoute()}
          icon="compass"
          label={t('nav.explore')}
          active={route.name === 'explore' || route.name === 'restaurant' || route.name === 'dish'}
          onNavigate={onNavigate}
        />
      </nav>

      <section className="recent" aria-labelledby="recent-title">
        <h2 id="recent-title" className="recent-title">{t('nav.recent')}</h2>
        {recent.length === 0 ? (
          <p className="recent-empty">{state.listStatus === 'loading' ? t('app.loading') : t('nav.noRecent')}</p>
        ) : (
          <ul className="recent-list">
            {recent.map(item => (
              <li key={item.id}>
                <a
                  className={`recent-item${item.id === activeId ? ' is-active' : ''}`}
                  href={href({ name: 'agent', conversationId: item.id })}
                  aria-current={item.id === activeId ? 'page' : undefined}
                  onClick={onNavigate}
                >
                  <span className="recent-name">{item.title || t('nav.untitled')}</span>
                  {state.activeRuns[item.id] ? <span className="recent-live" aria-label={t('run.running')} /> : null}
                </a>
              </li>
            ))}
          </ul>
        )}
      </section>

      <div className="sidebar-foot">
        {adapter.mode === 'demo' ? (
          <p className="demo-note">
            <span className="demo-badge">{t('demo.badge')}</span>
            <span>{t('demo.bannerDetail')}</span>
          </p>
        ) : null}
        <NavLink to={{ name: 'profile' }} icon="user" label={t('nav.profile')} active={route.name === 'profile'} onNavigate={onNavigate} />
      </div>
    </div>
  )
}
