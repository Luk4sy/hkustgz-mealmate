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
        if (!value.profile_complete) setPage('profile')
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
    setNotice('资料已保存。')
    setPage('chat')
  }

  const content = (() => {
    if (auth && profileLoading) {
      return (
        <div className="splash" role="status">
          <div className="spinner" aria-hidden="true" />
          <p>正在读取账号资料…</p>
        </div>
      )
    }
    if (auth && profileError) {
      return (
        <div className="splash">
          <h1>无法读取资料</h1>
          <p className="form-error" role="alert">{profileError}</p>
          <div className="button-row">
            <button type="button" className="button primary" onClick={() => setProfileAttempt((value) => value + 1)}>
              重试
            </button>
            <button type="button" className="button ghost" onClick={handleLogout}>退出登录</button>
          </div>
        </div>
      )
    }
    if (!auth) {
      return <LoginPage api={api} http={http} onAuthenticated={handleAuthenticated} notice={notice} />
    }
    if (!profile) {
      return (
        <div className="splash" role="status">
          <div className="spinner" aria-hidden="true" />
          <p>正在读取账号资料…</p>
        </div>
      )
    }
    if (page === 'profile' || !profile.profile_complete) {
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
        />
      )
    }
    return (
      <ChatPage
        api={api}
        http={http}
        token={auth.token}
        username={auth.username}
        storage={storage}
        onUnauthorized={() => expireSession()}
      />
    )
  })()

  return (
    <div className="app-shell">
      {auth && profile ? (
        <header className="app-header">
          <div className="brand">
            <span className="brand-mark" aria-hidden="true">🥢</span>
            <div>
              <strong>MealMate</strong>
              <span>港科广校园用餐推荐</span>
            </div>
          </div>
          <nav className="app-nav" aria-label="主导航">
            <button
              type="button"
              className={page === 'profile' || !profile.profile_complete ? 'nav-button active' : 'nav-button'}
              onClick={() => setPage('profile')}
            >
              我的资料
            </button>
            <button
              type="button"
              className={page === 'chat' && profile.profile_complete ? 'nav-button active' : 'nav-button'}
              onClick={() => setPage('chat')}
              disabled={!profile.profile_complete}
              title={profile.profile_complete ? undefined : '请先保存资料'}
            >
              对话
            </button>
            <span className="account-name" title={auth.username}>{auth.username}</span>
            <button type="button" className="nav-button quiet" onClick={handleLogout}>退出</button>
          </nav>
        </header>
      ) : null}

      {storage === null ? (
        <div className="storage-banner" role="status">
          浏览器本地存储不可用：资料草稿和未确认消息无法持久化，聊天发送已禁用。
        </div>
      ) : null}

      {notice && auth && profile ? (
        <div className="notice-banner" role="status">
          <span>{notice}</span>
          <button type="button" className="link-button" onClick={() => setNotice(null)}>关闭</button>
        </div>
      ) : null}

      <main className="app-main">{content}</main>
    </div>
  )
}
