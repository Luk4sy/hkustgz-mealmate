import { useEffect, useState } from 'react'
import { exploreRoute, href, navigate } from '../app/routes.ts'
import { useI18n } from '../i18n/I18n.tsx'
import { useAgent } from '../state/AgentProvider.tsx'
import { ErrorState } from '../components/common/Bits.tsx'
import { Mascot, Sparkle } from '../components/common/BrandArt.tsx'
import { Icon } from '../components/common/Icon.tsx'
import { Composer } from '../components/agent/Composer.tsx'

const SUGGESTIONS = ['home.s1', 'home.s2', 'home.s3'] as const

export function HomePage(): React.JSX.Element {
  const { t } = useI18n()
  const { adapter, state, actions } = useAgent()
  const [draft, setDraft] = useState('')
  const [starting, setStarting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [categories, setCategories] = useState<string[]>([])

  useEffect(() => {
    const controller = new AbortController()
    // Optional: Backend V2 has no category facet endpoint.
    adapter.catalog.listCategories?.(controller.signal).then(setCategories).catch(() => setCategories([]))
    return () => controller.abort()
  }, [adapter])

  async function start(text: string): Promise<void> {
    const message = text.trim()
    if (!message || starting) return
    setStarting(true)
    setError(null)
    try {
      const id = await actions.startConversation(message, state.draftContext)
      actions.clearContext()
      navigate({ name: 'agent', conversationId: id })
    } catch (e) {
      setError(t('home.startFailed', { error: e instanceof Error ? e.message : String(e) }))
      setStarting(false)
    }
  }

  return (
    <div className="page home-page">
      <section className="hero" aria-labelledby="home-title">
        <div className="hero-art" aria-hidden="true"><Mascot width={280} /></div>
        <div className="hero-copy">
          <p className="eyebrow"><Sparkle size={16} /> {t('home.eyebrow')}</p>
          <h1 id="home-title" className="hero-title">{t('home.title')}</h1>
          <p className="hero-lead">{t('home.lead')}</p>
          <div className="hero-composer">
            <Composer
              variant="hero"
              value={draft}
              onChange={setDraft}
              onSubmit={() => { void start(draft) }}
              placeholder={t('home.placeholder')}
              context={state.draftContext}
              onRemoveContext={actions.removeContext}
              disabled={starting}
              autoFocus
            />
            {starting ? <p className="hero-status" role="status">{t('home.starting')}</p> : null}
            {error ? <ErrorState message={error} /> : null}
          </div>
          <div className="hero-try">
            <span className="mini-label">{t('home.try')}</span>
            <div className="suggestions">
              {SUGGESTIONS.map(key => (
                <button key={key} type="button" className="suggestion" disabled={starting} onClick={() => { void start(t(key)) }}>
                  {t(key)}
                </button>
              ))}
            </div>
          </div>
        </div>
      </section>

      <section className="discover" aria-labelledby="discover-title">
        <h2 id="discover-title" className="section-title">{t('home.browse')}</h2>
        <div className="discover-grid">
          <a className="discover-card" href={href(exploreRoute())}>
            <Icon name="store" size={20} />
            <span className="discover-text">
              <span className="discover-name">{t('home.browseRestaurants')}</span>
              <span className="discover-hint">{t('home.browseRestaurantsHint')}</span>
            </span>
            <Icon name="chevron" size={16} className="discover-arrow" />
          </a>
          <a className="discover-card" href={href(exploreRoute({ tab: 'dishes' }))}>
            <Icon name="bowl" size={20} />
            <span className="discover-text">
              <span className="discover-name">{t('home.browseDishes')}</span>
              <span className="discover-hint">{t('home.browseDishesHint')}</span>
            </span>
            <Icon name="chevron" size={16} className="discover-arrow" />
          </a>
        </div>
        {categories.length > 0 ? (
          <div className="category-row">
            <span className="mini-label">{t('home.categories')}</span>
            <ul className="category-list">
              {categories.slice(0, 10).map(c => (
                <li key={c}><a className="category" href={href(exploreRoute({ tab: 'dishes', category: c }))}>{c}</a></li>
              ))}
            </ul>
          </div>
        ) : null}
      </section>
    </div>
  )
}
