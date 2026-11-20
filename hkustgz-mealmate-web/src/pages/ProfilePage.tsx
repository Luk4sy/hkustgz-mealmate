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

interface ProfilePageProps {
  profile: Profile
  api: Api
  token: string
  username: string
  storage: StorageLike | null
  onSaved: (profile: Profile) => void
  onUnauthorized: () => void
  onOpenChat: () => void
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

  return (
    <div className="page narrow-page">
      <div className="page-heading">
        <div>
          <p className="eyebrow">账号 {username}</p>
          <h1>你的用餐偏好</h1>
          <p className="muted">
            资料会用于推荐和忌口判断。请如实填写；没有忌口也要明确写「无忌口」。
          </p>
        </div>
        {savedLocally ? <span className="status-chip success">资料已保存</span> : <span className="status-chip">首次填写</span>}
      </div>

      {draftNotice ? <p className="notice-inline" role="status">{draftNotice}</p> : null}

      <form className="card stack" onSubmit={handleSubmit} noValidate>
        <label className="field">
          <span>口味偏好</span>
          <textarea
            name="preferences"
            rows={5}
            value={preferences}
            onChange={(event) => setPreferences(event.target.value)}
            aria-invalid={fieldErrors.preferences ? true : undefined}
            aria-describedby="preferences-help preferences-error"
            placeholder="例如：喜欢面食和清淡口味，不太能吃辣，预算 15–25 元。"
          />
          <span className="field-help" id="preferences-help">
            1–2000 个字符。{preferenceCount > 1800 ? `已输入 ${preferenceCount} 个字符。` : null}
          </span>
          {fieldErrors.preferences ? <span className="field-error" id="preferences-error">{fieldErrors.preferences}</span> : null}
        </label>

        <label className="field">
          <span>忌口与不能吃的食材</span>
          <textarea
            name="restrictions"
            rows={5}
            value={restrictions}
            onChange={(event) => setRestrictions(event.target.value)}
            aria-invalid={fieldErrors.restrictions ? true : undefined}
            aria-describedby="restrictions-help restrictions-error"
            placeholder="例如：花生过敏，不吃香菜。没有忌口请填写「无忌口」。"
          />
          <span className="field-help" id="restrictions-help">
            1–2000 个字符。没有忌口请明确填写「无忌口」。{restrictionCount > 1800 ? `已输入 ${restrictionCount} 个字符。` : null}
          </span>
          {fieldErrors.restrictions ? <span className="field-error" id="restrictions-error">{fieldErrors.restrictions}</span> : null}
        </label>

        {error ? <p className="form-error" role="alert">保存失败：{error} 输入已保留，可以重试。</p> : null}

        <div className="button-row">
          <button type="submit" className="button primary" disabled={saving}>
            {saving ? '正在保存…' : '保存资料'}
          </button>
          {savedLocally ? (
            <button type="button" className="button ghost" onClick={onOpenChat}>前往对话</button>
          ) : null}
        </div>
      </form>
    </div>
  )
}
