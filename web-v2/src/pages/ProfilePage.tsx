import { useEffect, useState } from 'react'
import { href } from '../app/routes.ts'
import type { ProfileSettings } from '../adapters/types.ts'
import type { Locale } from '../contracts/domain.ts'
import { useI18n } from '../i18n/I18n.tsx'
import { useAgent } from '../state/AgentProvider.tsx'
import { errorText, useLoad } from '../state/useLoad.ts'
import { DemoBadge, ErrorState, LoadingState, relativeTime } from '../components/common/Bits.tsx'
import { Icon } from '../components/common/Icon.tsx'

export function ProfilePage(): React.JSX.Element {
  const { t, locale, setLocale } = useI18n()
  const { adapter, state, actions } = useAgent()
  const load = useLoad(async (signal) => {
    const [account, settings] = await Promise.all([adapter.profile.getAccount(signal), adapter.profile.getSettings(signal)])
    return { account, settings }
  }, 'profile')
  const [form, setForm] = useState<ProfileSettings | null>(null)
  const [save, setSave] = useState<{ status: 'idle' | 'saving' | 'saved' | 'error'; error?: string }>({ status: 'idle' })

  useEffect(() => { if (load.data && !form) setForm({ ...load.data.settings, locale }) }, [load.data, form, locale])

  if (load.status === 'loading' && !load.data) return <div className="page profile-page"><LoadingState label={t('detail.loading')} /></div>
  if (load.status === 'error' && !load.data) return <div className="page profile-page"><ErrorState message={t('profile.loadFailed', { error: errorText(load.error) })} onRetry={load.reload} /></div>
  const { account } = load.data!
  const current = form ?? { ...load.data!.settings, locale }

  async function submit(e: React.FormEvent): Promise<void> {
    e.preventDefault()
    setSave({ status: 'saving' })
    try {
      const saved = await adapter.profile.saveSettings(current)
      setForm(saved)
      setLocale(saved.locale)
      setSave({ status: 'saved' })
    } catch (error) {
      setSave({ status: 'error', error: errorText(error) })
    }
  }

  const edit = (patch: Partial<ProfileSettings>) => { setForm({ ...current, ...patch }); setSave({ status: 'idle' }) }

  return (
    <div className="page profile-page">
      <header className="page-header">
        <h1 className="page-title">{t('profile.title')}</h1>
      </header>

      <section className="panel" aria-labelledby="account-title">
        <h2 id="account-title" className="panel-title">{t('profile.account')}</h2>
        <div className="account">
          <span className="avatar" aria-hidden="true">{[...account.displayName][0]}</span>
          <div>
            <p className="account-name">{account.displayName} <DemoBadge show={adapter.mode === 'demo'} /></p>
            <p className="muted small">{t('profile.username')} · {account.username}</p>
          </div>
        </div>
      </section>

      <form className="panel" onSubmit={(e) => { void submit(e) }} aria-labelledby="prefs-title">
        <h2 id="prefs-title" className="panel-title">{t('profile.preferences')}</h2>
        <label className="field">
          <span className="field-label">{t('profile.preferences')}</span>
          <textarea rows={2} value={current.preferences} onChange={e => edit({ preferences: e.target.value })} maxLength={500} />
          <span className="field-hint">{t('profile.preferencesHint')}</span>
        </label>
        <label className="field">
          <span className="field-label">{t('profile.restrictions')}</span>
          <textarea rows={2} value={current.restrictions} onChange={e => edit({ restrictions: e.target.value })} maxLength={500} />
          <span className="field-hint">{t('profile.restrictionsHint')}</span>
        </label>
        <fieldset className="field">
          <legend className="field-label">{t('profile.language')}</legend>
          <div className="segmented">
            {(['zh', 'en'] as Locale[]).map(l => (
              <label key={l} className={current.locale === l ? 'is-on' : ''}>
                <input type="radio" name="locale" value={l} checked={current.locale === l} onChange={() => edit({ locale: l })} />
                <Icon name="globe" size={14} /> {t(`lang.${l}`)}
              </label>
            ))}
          </div>
        </fieldset>
        <div className="form-foot">
          <button type="submit" className="btn btn-primary" disabled={save.status === 'saving'}>
            {save.status === 'saving' ? t('profile.saving') : t('profile.save')}
          </button>
          <span className="form-status" role="status">
            {save.status === 'saved' ? <><Icon name="check" size={14} /> {t('profile.saved')}</> : null}
          </span>
          {save.status === 'error' ? <ErrorState message={t('profile.saveFailed', { error: save.error ?? '' })} /> : null}
        </div>
      </form>

      <section className="panel" aria-labelledby="history-title">
        <h2 id="history-title" className="panel-title">{t('profile.history')}</h2>
        {state.summaries.length === 0 ? <p className="muted">{t('profile.historyEmpty')}</p> : (
          <ul className="history">
            {state.summaries.map(s => (
              <li key={s.id} className="history-row">
                <a href={href({ name: 'agent', conversationId: s.id })} className="history-link">
                  <span className="history-title">{s.title || t('nav.untitled')}</span>
                  <span className="history-preview">{s.preview ?? ''}</span>
                </a>
                {s.updatedAt ? <span className="history-time">{relativeTime(t, s.updatedAt)}</span> : null}
                <button
                  type="button"
                  className="icon-btn"
                  aria-label={`${t('profile.delete')} · ${s.title || t('nav.untitled')}`}
                  onClick={() => {
                    if (globalThis.confirm(t('profile.deleteConfirm', { title: s.title || t('nav.untitled') }))) void actions.remove(s.id)
                  }}
                >
                  <Icon name="trash" size={15} />
                </button>
              </li>
            ))}
          </ul>
        )}
      </section>
    </div>
  )
}
