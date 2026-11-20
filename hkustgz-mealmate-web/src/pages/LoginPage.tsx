import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import type { Api } from '../services/api.ts'
import type { HttpClient } from '../services/http.ts'
import { checkHealth } from '../services/health.ts'
import type { AuthSession } from '../features/localState.ts'
import { describeError } from '../features/errors.ts'

interface LoginPageProps {
  api: Api
  http: HttpClient
  onAuthenticated: (session: AuthSession) => void
  notice: string | null
}

type HealthState = 'checking' | 'online' | 'offline'

export function LoginPage({ api, http, onAuthenticated, notice }: LoginPageProps): React.JSX.Element {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [health, setHealth] = useState<HealthState>('checking')
  const [healthAttempt, setHealthAttempt] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    setHealth('checking')
    checkHealth(http, controller.signal)
      .then(() => setHealth('online'))
      .catch(() => {
        if (!controller.signal.aborted) setHealth('offline')
      })
    return () => controller.abort()
  }, [http, healthAttempt])

  async function handleSubmit(event: FormEvent<HTMLFormElement>): Promise<void> {
    event.preventDefault()
    if (submitting) return
    if (!username.trim() || !password) {
      setError('请输入账号和密码。')
      return
    }
    setSubmitting(true)
    setError(null)
    try {
      const response = await api.login(username.trim(), password)
      onAuthenticated({
        username: username.trim(),
        token: response.access_token,
        expiresAt: response.expires_at,
      })
    } catch (caught) {
      if (caught instanceof Error && caught.name === 'UnauthorizedError') {
        setError('账号或密码不正确，请重新输入。')
      } else {
        setError(describeError(caught))
      }
      setSubmitting(false)
    }
  }

  return (
    <div className="login-layout">
      <section className="login-hero" aria-labelledby="login-title">
        <div className="hero-badge">HKUST(GZ) MealMate</div>
        <h1 id="login-title">今天在食堂，<br />吃点合适的。</h1>
        <p>按你的口味和忌口，找到港科广校园里可吃的一餐。登录后先完善资料，再开始对话。</p>
        <ul className="hero-points">
          <li>真实菜品与来源，不猜价格</li>
          <li>忌口判断有疑问时会向你确认</li>
          <li>手机和桌面浏览器都能使用</li>
        </ul>
      </section>

      <section className="login-card" aria-labelledby="login-card-title">
        <h2 id="login-card-title">登录</h2>
        <p className="muted">使用团队提供的测试账号。</p>
        {notice ? <p className="notice-inline" role="status">{notice}</p> : null}
        <form onSubmit={handleSubmit} className="stack" noValidate>
          <label className="field">
            <span>账号</span>
            <input
              name="username"
              autoComplete="username"
              value={username}
              onChange={(event) => setUsername(event.target.value)}
              placeholder="例如 admin1"
              autoCapitalize="none"
              spellCheck={false}
              required
            />
          </label>
          <label className="field">
            <span>密码</span>
            <input
              name="password"
              type="password"
              autoComplete="current-password"
              value={password}
              onChange={(event) => setPassword(event.target.value)}
              required
            />
          </label>
          {error ? <p className="form-error" role="alert">{error}</p> : null}
          <button type="submit" className="button primary wide" disabled={submitting}>
            {submitting ? '正在登录…' : '登录'}
          </button>
        </form>
        <div className={`health health-${health}`} role="status">
          <span className="health-dot" aria-hidden="true" />
          {health === 'checking' ? '正在检查服务…' : null}
          {health === 'online' ? '服务可用' : null}
          {health === 'offline' ? (
            <>
              服务暂时不可用
              <button type="button" className="link-button" onClick={() => setHealthAttempt((value) => value + 1)}>
                重试
              </button>
            </>
          ) : null}
        </div>
      </section>
    </div>
  )
}
