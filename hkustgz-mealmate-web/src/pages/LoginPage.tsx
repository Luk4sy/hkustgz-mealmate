import { useEffect, useState } from 'react'
import type { FormEvent } from 'react'
import type { Api } from '../services/api.ts'
import type { HttpClient } from '../services/http.ts'
import { checkHealth } from '../services/health.ts'
import type { AuthSession } from '../features/localState.ts'
import { describeError } from '../features/errors.ts'
import { BrandMark, Icon } from '../components/Icon.tsx'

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
    <div className="login">
      <div className="login-card">
      <section className="login-intro" aria-labelledby="login-title">
        <div>
          <div className="brand">
            <BrandMark size={40} />
            <div className="brand-text">
              <span className="brand-name">MealMate</span>
              <span className="brand-sub">港科广 · AI 用餐助手</span>
            </div>
          </div>
          <h1 id="login-title" className="login-title">今天在港科广，<br />吃哪一道？</h1>
          <p className="lead">像跟朋友商量一样说出时段、预算和口味。MealMate 会查校园真实菜单，挑几道给你：菜名、价格、在哪，一眼看清；还能接着追问。</p>
        </div>
        <ul className="login-points">
          <li><Icon name="store" size={18} /> 只推荐真实收录的校园菜品与价格</li>
          <li><Icon name="shield" size={18} /> 忌口信息不确定时，不会当作安全</li>
          <li><Icon name="chat" size={18} /> 多轮追问：第二道在哪、换一批、问问这道菜</li>
        </ul>
      </section>

      <section className="login-panel" aria-labelledby="login-form-title">
        <div>
          <h2 id="login-form-title" className="panel-title">欢迎回来</h2>
          <p className="muted small">登录后继续上次的会话；首次使用会先请你填写口味与忌口。</p>
        </div>
        {notice ? <p className="banner" role="status">{notice}</p> : null}
        <form onSubmit={handleSubmit} className="login-form" noValidate>
          <label className="field">
            <span>账号</span>
            <input
              name="username"
              autoComplete="username"
              value={username}
              onChange={(event) => setUsername(event.target.value)}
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
          {error ? <p className="alert" role="alert">{error}</p> : null}
          <button type="submit" className="button primary block" disabled={submitting}>
            {submitting ? '正在登录…' : '登录'}
          </button>
        </form>
        <p className={`health health-${health}`} role="status">
          <span className="health-dot" aria-hidden="true" />
          {health === 'checking' ? '正在检查服务…' : null}
          {health === 'online' ? '服务可用' : null}
          {health === 'offline' ? (
            <>
              服务暂时不可用
              <button type="button" className="text-button" onClick={() => setHealthAttempt((value) => value + 1)}>重试</button>
            </>
          ) : null}
        </p>
        <p className="muted small">使用团队分配的测试账号。</p>
      </section>
      </div>
    </div>
  )
}
