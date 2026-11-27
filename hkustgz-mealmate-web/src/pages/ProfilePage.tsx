import { useEffect, useRef, useState } from 'react'
import type { Api } from '../services/api.ts'
import type { Profile } from '../types/api.ts'
import type { StorageLike } from '../features/storage.ts'
import {
  clearProfileDraft,
  loadProfileDraft,
  saveProfileDraft,
} from '../features/localState.ts'
import { describeError } from '../features/errors.ts'
import { BrandMark, Icon } from '../components/Icon.tsx'

/** Phrasings appended to the free text; the saved value stays the user's own words. */
const TASTE_IDEAS = ['口味清淡', '能吃辣', '喜欢米饭', '喜欢面食', '想多吃蔬菜', '少油少盐']

function appendIdea(text: string, idea: string): string {
  const body = text.trimEnd()
  if (!body) return idea
  if (body.includes(idea)) return text
  return /[，,。；;、\n]$/.test(body) ? `${body}${idea}` : `${body}，${idea}`
}

interface ProfilePageProps {
  profile: Profile
  api: Api
  token: string
  username: string
  storage: StorageLike | null
  onSaved: (profile: Profile) => void
  onUnauthorized: () => void
  onOpenChat: () => void
  onLogout: () => void
}

function codepointCount(text: string): number {
  return Array.from(text).length
}

export function ProfilePage({
  profile,
  api,
  token,
  username,
  storage,
  onSaved,
  onUnauthorized,
  onOpenChat,
  onLogout,
}: ProfilePageProps): React.JSX.Element {
  const savedPreferences = profile.preferences_text ?? ''
  const savedRestrictions = profile.restrictions_text ?? ''
  const [restoredDraft] = useState(() => {
    if (!storage) return null
    const draft = loadProfileDraft(storage, username)
    if (!draft) return null
    if (draft.preferencesText === savedPreferences && draft.restrictionsText === savedRestrictions) return null
    return draft
  })
  const [preferences, setPreferences] = useState(restoredDraft?.preferencesText ?? savedPreferences)
  const [restrictions, setRestrictions] = useState(restoredDraft?.restrictionsText ?? savedRestrictions)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [draftNotice, setDraftNotice] = useState<string | null>(
    restoredDraft ? '已恢复上次未保存的草稿。' : null,
  )
  const [fieldErrors, setFieldErrors] = useState<{ preferences?: string; restrictions?: string }>({})
  const [savedLocally, setSavedLocally] = useState(profile.profile_complete)
  const submittingRef = useRef(false)

  useEffect(() => {
    if (!storage || submittingRef.current) return
    const timer = window.setTimeout(() => {
      if (preferences === savedPreferences && restrictions === savedRestrictions) {
        clearProfileDraft(storage, username)
        return
      }
      try {
        saveProfileDraft(storage, username, {
          preferencesText: preferences,
          restrictionsText: restrictions,
          savedAt: new Date().toISOString(),
        })
      } catch (caught) {
        setDraftNotice(describeError(caught))
      }
    }, 300)
    return () => window.clearTimeout(timer)
  }, [preferences, restrictions, savedPreferences, savedRestrictions, storage, username])

  function validate(): boolean {
    const next: { preferences?: string; restrictions?: string } = {}
    if (!preferences.trim()) next.preferences = '请填写口味偏好；如果没有特别偏好，也请明确说明。'
    else if (codepointCount(preferences) > 2000) next.preferences = '口味偏好不能超过 2000 个字符。'
    if (!restrictions.trim()) next.restrictions = '请填写忌口；没有忌口请填写「无忌口」。'
    else if (codepointCount(restrictions) > 2000) next.restrictions = '忌口不能超过 2000 个字符。'
    setFieldErrors(next)
    return Object.keys(next).length === 0
  }

  async function handleSubmit(event: React.FormEvent<HTMLFormElement>): Promise<void> {
    event.preventDefault()
    if (saving || !validate()) return
    submittingRef.current = true
    setSaving(true)
    setError(null)
    if (storage) {
      try {
        saveProfileDraft(storage, username, {
          preferencesText: preferences,
          restrictionsText: restrictions,
          savedAt: new Date().toISOString(),
        })
      } catch {
        // The in-memory form still holds the draft; the save request continues.
      }
    }
    try {
      const saved = await api.saveProfile(token, preferences, restrictions)
      if (storage) clearProfileDraft(storage, username)
      setSavedLocally(saved.profile_complete)
      setDraftNotice(null)
      onSaved(saved)
    } catch (caught) {
      if (caught instanceof Error && caught.name === 'UnauthorizedError') {
        onUnauthorized()
        return
      }
      setError(describeError(caught))
    } finally {
      submittingRef.current = false
      setSaving(false)
    }
  }

  const preferenceCount = codepointCount(preferences)
  const restrictionCount = codepointCount(restrictions)

  const dirty = preferences !== savedPreferences || restrictions !== savedRestrictions
  let saveStatus: string
  if (saving) saveStatus = '正在保存…'
  else if (error) saveStatus = ''
  else if (!savedLocally) saveStatus = '可保存喜好和忌口，供之后选餐时使用'
  else if (dirty) saveStatus = '有未保存的修改'
  else saveStatus = `已保存${profile.updated_at ? ` · ${new Date(profile.updated_at).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })}` : ''}`

  return (
    <div className="plain-page">
      <header className="plain-bar">
        <button type="button" className="button ghost small" onClick={onOpenChat}>
          <Icon name="back" size={16} /> 返回对话
        </button>
        <div className="brand">
          <BrandMark size={30} />
          <span className="brand-name">MealMate</span>
        </div>
        <button type="button" className="text-button quiet" onClick={onLogout}>退出 {username}</button>
      </header>

      <main className="profile">
        <div>
          <p className="eyebrow">个人资料</p>
          <h1 className="page-title">口味与忌口</h1>
        </div>
        <p className="lead">推荐会按这两项核对。写你的原话就好，下面的短语只是帮你快速补充。</p>
        {draftNotice ? <p className="banner" role="status">{draftNotice}</p> : null}

        <form className="profile-form" onSubmit={handleSubmit} noValidate>
          <section className="profile-field">
            <div className="profile-field-head">
              <span className="profile-field-icon" aria-hidden="true"><Icon name="leaf" /></span>
              <div>
                <label htmlFor="preferences" className="field-title">喜好</label>
                <p className="field-help" id="preferences-help">喜欢吃什么、口味轻重、常去的餐厅。没有特别偏好也写一句。</p>
              </div>
            </div>
            <textarea
              id="preferences"
              name="preferences"
              rows={4}
              value={preferences}
              onChange={(event) => setPreferences(event.target.value)}
              aria-invalid={fieldErrors.preferences ? true : undefined}
              aria-describedby={`preferences-help${fieldErrors.preferences ? ' preferences-error' : ''}`}
              placeholder="例如：喜欢米饭和面，口味清淡一点。"
            />
            <div className="chip-row" role="group" aria-label="快速补充口味">
              {TASTE_IDEAS.map((idea) => (
                <button
                  key={idea}
                  type="button"
                  className="chip-button"
                  disabled={preferences.includes(idea)}
                  onClick={() => setPreferences((current) => appendIdea(current, idea))}
                >
                  <Icon name="plus" size={14} /> {idea}
                </button>
              ))}
            </div>
            <p className="field-meta">
              {fieldErrors.preferences ? <span className="field-error" id="preferences-error">{fieldErrors.preferences}</span> : <span />}
              <span className={preferenceCount > 2000 ? 'count over' : 'count'}>{preferenceCount}/2000</span>
            </p>
          </section>

          <section className="profile-field is-safety">
            <div className="profile-field-head">
              <span className="profile-field-icon" aria-hidden="true"><Icon name="shield" /></span>
              <div>
                <label htmlFor="restrictions" className="field-title">忌口</label>
                <p className="field-help" id="restrictions-help">过敏、宗教或不吃的食材。没有就写「无忌口」，不要留空。</p>
              </div>
            </div>
            <textarea
              id="restrictions"
              name="restrictions"
              rows={3}
              value={restrictions}
              onChange={(event) => setRestrictions(event.target.value)}
              aria-invalid={fieldErrors.restrictions ? true : undefined}
              aria-describedby={`restrictions-help${fieldErrors.restrictions ? ' restrictions-error' : ''}`}
              placeholder="例如：花生过敏，不吃香菜。"
            />
            <p className="field-meta">
              <span className="field-meta-start">
                <button type="button" className="chip-button" onClick={() => setRestrictions('无忌口')} disabled={restrictions === '无忌口'}>
                  填入「无忌口」
                </button>
                {fieldErrors.restrictions ? <span className="field-error" id="restrictions-error">{fieldErrors.restrictions}</span> : null}
              </span>
              <span className={restrictionCount > 2000 ? 'count over' : 'count'}>{restrictionCount}/2000</span>
            </p>
          </section>

          <p className="safety-note">
            <Icon name="shield" size={16} />
            <span>菜品配料或过敏原信息缺失、不确定时，不会当作符合你的忌口。严重过敏请在窗口再确认一次。</span>
          </p>

          <div className="save-bar">
            <button type="submit" className="button primary" disabled={saving}>
              {saving ? '正在保存…' : '保存'}
            </button>
            <span className="save-status" role="status">{saveStatus}</span>
          </div>
          {error ? <p className="alert" role="alert">保存失败：{error} 输入已保留，可以重试。</p> : null}
        </form>
      </main>
    </div>
  )
}
