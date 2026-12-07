import { useEffect, useMemo, useState } from 'react'
import { createApi } from './services/api.ts'
import type { Api } from './services/api.ts'
import { HttpClient } from './services/http.ts'
import type { AuthSession } from './features/localState.ts'
import type { StorageLike } from './features/storage.ts'
import {
  clearAuth,
  loadAuth,
  saveAuth,
} from './features/localState.ts'
import { getBrowserStorage } from './features/storage.ts'
import type { Profile } from './types/api.ts'
import { LoginPage } from './pages/LoginPage.tsx'
import { ProfilePage } from './pages/ProfilePage.tsx'
import { ChatPage } from './pages/ChatPage.tsx'
import { describeError } from './features/errors.ts'
import { BrandMark } from './components/Icon.tsx'

type Page = 'profile' | 'chat'

export function App(): React.JSX.Element {
  const storage = useMemo<StorageLike | null>(() => getBrowserStorage(), [])
  const http = useMemo(() => new HttpClient(), [])
  const api = useMemo<Api>(() => createApi(http), [http])
  const [auth, setAuth] = useState<AuthSession | null>(() => (storage ? loadAuth(storage) : null))
  const [profile, setProfile] = useState<Profile | null>(null)
  const [profileLoading, setProfileLoading] = useState(auth !== null)
  const [profileError, setProfileError] = useState<string | null>(null)
  const [profileAttempt, setProfileAttempt] = useState(0)
  const [page, setPage] = useState<Page>('chat')
  const [notice, setNotice] = useState<string | null>(null)

  function expireSession(message = '登录已过期，请重新登录。'): void {
    if (storage) clearAuth(storage)
    setAuth(null)
    setProfile(null)
    setProfileLoading(false)
    setProfileError(null)
    setPage('chat')
    setNotice(message)
  }

  useEffect(() => {
    if (!auth) {
      setProfileLoading(false)
      return
    }
    const controller = new AbortController()
    setProfileLoading(true)
    setProfileError(null)
    api.getProfile(auth.token, controller.signal)
      .then((value) => {
        if (controller.signal.aborted) return
        setProfile(value)
        setProfileLoading(false)
      })
      .catch((error: unknown) => {
        if (controller.signal.aborted) return
        if (error instanceof Error && error.name === 'UnauthorizedError') {
          expireSession()
          return
        }
        setProfileError(describeError(error))
        setProfileLoading(false)
      })
    return () => controller.abort()
  }, [api, auth, profileAttempt])

  function handleAuthenticated(session: AuthSession): void {
    if (storage) {
      try {
        saveAuth(storage, session)
      } catch (error) {
        setNotice(`登录成功，但无法保存登录状态：${describeError(error)}`)
      }
    }
    setNotice(null)
    setAuth(session)
    setPage('chat')
    setProfileAttempt((value) => value + 1)
  }

  function handleLogout(): void {
    if (storage) clearAuth(storage)
    setAuth(null)
    setProfile(null)
    setProfileLoading(false)
    setProfileError(null)
    setPage('chat')
    setNotice('已退出登录。')
  }

  function handleProfileSaved(saved: Profile): void {
    setProfile(saved)
    setNotice(null)
    setPage('chat')
  }

  if (auth && (profileLoading || (!profile && !profileError))) {
    return (
      <main className="splash" role="status">
        <BrandMark size={52} />
        <p className="brand-name">MealMate</p>
        <p className="muted">正在读取账号资料…</p>
      </main>
    )
  }
  if (auth && profileError) {
    return (
      <main className="splash">
        <h1 className="brand-name">无法读取资料</h1>
        <p className="alert" role="alert">{profileError}</p>
        <div className="row">
          <button type="button" className="button primary" onClick={() => setProfileAttempt((value) => value + 1)}>重试</button>
          <button type="button" className="button secondary" onClick={handleLogout}>退出登录</button>
        </div>
      </main>
    )
  }
  if (!auth || !profile) {
    return <LoginPage api={api} http={http} onAuthenticated={handleAuthenticated} notice={notice} />
  }
  if (page === 'profile') {
    return (
      <ProfilePage
        key={`${auth.username}:${profile.updated_at ?? 'new'}`}
        profile={profile}
        api={api}
        token={auth.token}
        username={auth.username}
        storage={storage}
        onSaved={handleProfileSaved}
        onUnauthorized={() => expireSession()}
        onOpenChat={() => setPage('chat')}
        onLogout={handleLogout}
      />
    )
  }
  return (
    <ChatPage
      key={auth.username}
      api={api}
      http={http}
      token={auth.token}
      username={auth.username}
      profile={profile}
      storage={storage}
      onUnauthorized={() => expireSession()}
      onOpenProfile={() => setPage('profile')}
      onLogout={handleLogout}
    />
  )
}
